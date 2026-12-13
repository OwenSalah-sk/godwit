package core

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	netmail "net/mail"
	"slices"
	"strings"
	"time"

	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/core/gateway"
	"github.com/godwit-email/godwit/core/mail"
)

// 通过 MCP 发送's levels (Settings.MCPSend).
const (
	MCPSendOff     = "off"
	MCPSendConfirm = "confirm"
	MCPSendDirect  = "direct"
)

// mcpSendTTL is how long a send request waits for the user before it goes stale.
const mcpSendTTL = 10 * time.Minute

// maxMCPSends is how many send requests may wait for the user at once.
const maxMCPSends = 5

var (
	// ErrMCPSendOff: 通过 MCP 发送 is 不允许.
	ErrMCPSendOff = errors.New("sending through MCP is off; the user can turn it on in Godwit under Settings › Intelligence › AI apps › Send through MCP")
	// ErrMCPSendComposing: 直接发送 of a draft open in a compose window,
	// which may hold edits not saved yet.
	ErrMCPSendComposing = errors.New("the draft is open in a compose window in Godwit; the user can send it there")
	// ErrMCPSendNoUI: 每次确认 with no window to confirm in and no
	// notification to open one (no interface, no graphical session): the
	// setting is on, so the agent must not tell the user to turn it on.
	ErrMCPSendNoUI = errors.New("Godwit cannot ask the user to confirm right now: no Godwit window is open and it cannot post a notification; ask again once the user has opened Godwit")
	// ErrMCPSendBusy: maxMCPSends requests wait for the user already.
	ErrMCPSendBusy = errors.New("too many sends are waiting for the user in Godwit; ask again once the user has answered them")
)

// MCPSend is a send request of godwit mcp waiting for the user, as the
// confirmation window shows it: the draft at the revision it is bound to,
// the sending account's address and the recipients that account had never
// written to when it was asked. For Godwit's own interface the draft and
// FirstTime are what sending it mails, masking placeholders and link
// references restored (approvalView, ADR 0043); a program gets them as it
// wrote them. Subject is the draft's subject as the program wrote it, for a
// system notification, which never shows what masking hid.
type MCPSend struct {
	ID        int64
	Draft     Draft
	From      string
	FirstTime []string
	Subject   string
}

// mcpSend is a send request's record, the approval of an MCP send. It is not
// bound to a Wit run, so it is not an Approval: it lives in memory, pending
// or executing, and ends audited (local_mcp) as done, failed, rejected or
// stale, the states an approval ends in. A restart drops it unsent.
type mcpSend struct {
	draftID, revision int64
	executing         bool
	warned            bool // executing, a plugin's warnings wait for the user (ResolveMCPSendAcknowledged)
	created           time.Time
	from              string
	firstTime         []string // restored, as sending mails them
	firstTimeStored   []string // the same, as the program wrote them
}

func (r *mcpSend) expired() bool { return time.Since(r.created) >= mcpSendTTL }

// RequestMCPSend is godwit mcp's send_draft: what it does follows
// Settings.MCPSend. 不允许 (or 每次确认 with no way to confirm it: neither a
// connected ui client nor a notification NotifyMCPSend posts) is ErrMCPSendNoUI. 每次确认 records a request bound to the draft's
// revision, one per draft (a newer revision's replaces the older), at most
// maxMCPSends (ErrMCPSendBusy), for the user to confirm (PendingMCPSends,
// ResolveMCPSend), notifies it while no ui client is connected, and
// announces mcp_sends.changed; sent is false. 直接发送 queues the draft as Send does,
// audited as an MCP send, unless a compose window has it
// (ErrMCPSendComposing); sent is true. A revision other than the draft's is
// ErrStaleDraft.
func (s *Service) RequestMCPSend(ctx context.Context, draftID, revision int64) (sent bool, err error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return false, err
	}
	defer end()
	st, err := s.loadSettings(ctx)
	if err != nil {
		return false, err
	}
	revision = max(revision, 0) // a negative one would mean any
	switch level := cmp.Or(st.MCPSend, MCPSendConfirm); {
	case level == MCPSendDirect:
		if _, err := s.GetDraft(ctx, draftID); err != nil { // out of the scope (ADR 0045), or gone: whether a window has it is no one's business
			return false, err
		}
		if s.IsComposeOpen(draftID) {
			return false, ErrMCPSendComposing
		}
		if err := s.send(ctx, draftID, revision, nil); err != nil {
			return false, err
		}
		if err := s.auditMCPSend(ctx, draftID, "direct"); err != nil { // the mail is queued: still sent
			slog.Default().Warn("could not audit an MCP send", "draft", draftID, "err", err)
		}
		return true, nil
	case level == MCPSendOff:
		return false, ErrMCPSendOff
	case !s.UIConnected() && s.opts.NotifyMCPSend == nil:
		return false, ErrMCPSendNoUI
	}
	s.editMu.Lock()
	d, err := s.GetDraft(ctx, draftID)
	if err == nil {
		err = s.checkWritable(ctx, draftID) // queued already
	}
	s.editMu.Unlock()
	if err != nil {
		return false, err
	}
	if d.Revision != revision {
		return false, ErrStaleDraft
	}
	x := d // as sending mails it: one that cannot be restored is never sent, so never asked about
	if err := s.expandDraft(ctx, &x); err != nil {
		return false, err
	}
	if _, err := recipients(x); err != nil {
		return false, err
	}
	acc, err := s.account(ctx, d.AccountID)
	if err != nil {
		return false, err
	}
	first, err := s.firstTime(ctx, acc, x)
	if err != nil {
		return false, err
	}
	firstStored := storedAddrs(d, x, first)
	s.expireWarnedMCPSends(ctx)
	s.sendReqMu.Lock()
	var older []int64 // the draft's requests this one replaces, and expired ones
	waiting := 0
	for id, r := range s.sendReqs {
		switch {
		case r.executing:
		case r.expired():
			older = append(older, id)
		case r.draftID != draftID:
			waiting++
		case r.revision == revision:
			s.sendReqMu.Unlock()
			return false, nil // asked already
		default:
			older = append(older, id)
		}
	}
	endOlder := func() {
		for _, id := range older {
			if err := s.endMCPSend(ctx, id, false, "stale"); err != nil && !errors.Is(err, ErrInvalidState) {
				slog.Default().Warn("could not audit an MCP send", "draft", draftID, "err", err)
			}
		}
	}
	if waiting >= maxMCPSends {
		s.sendReqMu.Unlock()
		endOlder()
		return false, ErrMCPSendBusy
	}
	if s.sendReqs == nil {
		s.sendReqs = map[int64]*mcpSend{}
	}
	s.sendReqID++
	id := s.sendReqID
	s.sendReqs[id] = &mcpSend{draftID: draftID, revision: revision, created: time.Now(), from: sendAddress(acc, d.From), firstTime: first, firstTimeStored: firstStored}
	s.sendReqMu.Unlock()
	if !s.UIConnected() && (s.opts.NotifyMCPSend == nil || !s.opts.NotifyMCPSend(id)) {
		s.sendReqMu.Lock()
		delete(s.sendReqs, id) // never offered to the user: the older ones stay
		s.sendReqMu.Unlock()
		return false, ErrMCPSendNoUI
	}
	endOlder()
	s.bus.Publish(events.Event{Type: events.MCPSendsChanged})
	return false, nil
}

// PendingMCPSends are the send requests waiting for the user, oldest first.
// One whose draft changed or went, whose sender changed (its identity
// removed or readdressed, which leaves the revision as it was), or that
// waited mcpSendTTL, goes stale instead. Godwit's own interface gets each
// draft as sending would mail it, as the draft list shows it (approvalView):
// what the user confirms is what is sent. A program gets it as stored.
func (s *Service) PendingMCPSends(ctx context.Context) ([]MCPSend, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return nil, err
	}
	defer end()
	s.expireWarnedMCPSends(ctx)
	s.sendReqMu.Lock()
	ids := make([]int64, 0, len(s.sendReqs))
	for id, r := range s.sendReqs {
		if !r.executing {
			ids = append(ids, id)
		}
	}
	s.sendReqMu.Unlock()
	slices.Sort(ids)
	var out []MCPSend
	for _, id := range ids {
		r := s.mcpSendRecord(id)
		if r == nil {
			continue
		}
		s.editMu.Lock()
		d, err := s.GetDraft(ctx, r.draftID)
		if err == nil {
			err = s.checkWritable(ctx, r.draftID) // queued meanwhile
		}
		s.editMu.Unlock()
		if err != nil && !errors.Is(err, errDraftNotFound) && !errors.Is(err, ErrStaleDraft) {
			return nil, err
		}
		if err == nil && d.Revision == r.revision && !r.expired() {
			acc, aerr := s.account(ctx, d.AccountID)
			if aerr != nil {
				return nil, aerr
			}
			if !strings.EqualFold(sendAddress(acc, d.From), r.from) {
				err = ErrStaleDraft // its identity went or changed address: confirm the new sender afresh (#1082)
			}
		}
		if r.expired() || err != nil || d.Revision != r.revision {
			if err := s.endMCPSend(ctx, id, false, "stale"); err != nil && !errors.Is(err, ErrInvalidState) {
				return nil, err
			}
			continue
		}
		p := MCPSend{ID: id, Draft: s.approvalView(ctx, d), From: r.from, FirstTime: r.firstTimeStored, Subject: d.Subject}
		if uiSessionFromContext(ctx) != nil {
			p.FirstTime = r.firstTime
		}
		out = append(out, p)
	}
	return out, nil
}

// ResolveMCPSend sends (accept) or drops the pending send request id, exactly
// once: another decision of it is ErrInvalidState. Accepted, it sends the
// revision the request is bound to, as SendRevision does, from the address
// the request showed; one changed since, another sender, or a request that
// waited mcpSendTTL, is stale (ErrStaleDraft) and sends nothing.
// A plugin's warnings (SendWarningsError) keep it executing until the user
// answers them (ResolveMCPSendAcknowledged) or it waited mcpSendTTL.
func (s *Service) ResolveMCPSend(ctx context.Context, id int64, accept bool) error {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return err
	}
	defer end()
	if !accept {
		return s.endMCPSend(ctx, id, false, "rejected")
	}
	r := s.claimMCPSend(id)
	if r == nil {
		return ErrInvalidState
	}
	return s.sendMCP(ctx, id, r, func() error { return s.send(ctx, r.draftID, r.revision, &ruleSend{from: r.from}) })
}

// ResolveMCPSendAcknowledged answers the warnings ResolveMCPSend returned for
// request id, exactly once: send sends the revision acknowledged with digest,
// as SendAcknowledgedRevision does, else drops the request. A request not
// waiting on warnings is ErrInvalidState.
func (s *Service) ResolveMCPSendAcknowledged(ctx context.Context, id int64, digest string, send bool) error {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return err
	}
	defer end()
	s.sendReqMu.Lock()
	r := s.sendReqs[id]
	if r == nil || !r.warned {
		s.sendReqMu.Unlock()
		return ErrInvalidState
	}
	r.warned = false
	s.sendReqMu.Unlock()
	if !send {
		return s.endMCPSend(ctx, id, true, "rejected")
	}
	return s.sendMCP(ctx, id, r, func() error { return s.sendAcknowledged(ctx, r.draftID, r.revision, digest, &ruleSend{from: r.from}) })
}

// sendMCP sends claimed request id with send and ends it audited by the
// outcome; warnings keep it, waiting for the user's answer.
func (s *Service) sendMCP(ctx context.Context, id int64, r *mcpSend, send func() error) error {
	if r.expired() {
		return errors.Join(ErrStaleDraft, s.endMCPSend(ctx, id, true, "stale"))
	}
	serr := send()
	if warn := (*SendWarningsError)(nil); errors.As(serr, &warn) {
		s.sendReqMu.Lock()
		r.warned = true
		s.sendReqMu.Unlock()
		return serr
	}
	decision := "executed"
	switch {
	case errors.Is(serr, ErrStaleDraft):
		decision = "stale"
	case serr != nil:
		decision = "failed"
	}
	aerr := s.endMCPSend(ctx, id, true, decision)
	if serr == nil && aerr != nil { // the mail is queued: still sent
		slog.Default().Warn("could not audit an MCP send", "draft", r.draftID, "err", aerr)
		return nil
	}
	return errors.Join(serr, aerr)
}

// expireWarnedMCPSends ends, stale, the requests whose warnings waited mcpSendTTL.
func (s *Service) expireWarnedMCPSends(ctx context.Context) {
	s.sendReqMu.Lock()
	var ids []int64
	for id, r := range s.sendReqs {
		if r.warned && r.expired() {
			r.warned = false // claimed from ResolveMCPSendAcknowledged
			ids = append(ids, id)
		}
	}
	s.sendReqMu.Unlock()
	for _, id := range ids {
		if err := s.endMCPSend(ctx, id, true, "stale"); err != nil {
			slog.Default().Warn("could not audit an MCP send", "request", id, "err", err)
		}
	}
}

func (s *Service) mcpSendRecord(id int64) *mcpSend {
	s.sendReqMu.Lock()
	defer s.sendReqMu.Unlock()
	return s.sendReqs[id]
}

// claimMCPSend moves pending request id to executing; nil if it is not pending.
func (s *Service) claimMCPSend(id int64) *mcpSend {
	s.sendReqMu.Lock()
	defer s.sendReqMu.Unlock()
	r := s.sendReqs[id]
	if r == nil || r.executing {
		return nil
	}
	r.executing = true
	return r
}

// endMCPSend ends request id, if it is executing (claimed) or else pending,
// with decision, which it audits; ErrInvalidState if it is not.
func (s *Service) endMCPSend(ctx context.Context, id int64, claimed bool, decision string) error {
	s.sendReqMu.Lock()
	r := s.sendReqs[id]
	if r == nil || r.executing != claimed {
		s.sendReqMu.Unlock()
		return ErrInvalidState
	}
	delete(s.sendReqs, id)
	s.sendReqMu.Unlock()
	s.bus.Publish(events.Event{Type: events.MCPSendsChanged})
	return s.auditMCPSend(ctx, r.draftID, decision)
}

// auditMCPSend records an MCP send of draftID decided as decision.
func (s *Service) auditMCPSend(ctx context.Context, draftID int64, decision string) error {
	return s.gateway().Record(ctx, gateway.Entry{Source: AuditMCP, Tool: "send_draft", TargetKind: "draft", TargetID: draftID, Decision: decision})
}

// storedAddrs are restored's addresses in first, a subset of recipients(restored),
// as stored, the draft restored was expanded from, writes them: what a program
// may read back. One that does not parse stored stays as stored.
func storedAddrs(stored, restored Draft, first []string) []string {
	want := map[string]bool{}
	for _, a := range first {
		want[mail.AddrKey(a)] = true
	}
	var out []string
	for i, l := range [][]string{restored.To, restored.Cc, restored.Bcc} {
		sl := [][]string{stored.To, stored.Cc, stored.Bcc}[i]
		for j, a := range l {
			p, err := netmail.ParseAddress(a)
			if err != nil || !want[mail.AddrKey(p.Address)] || j >= len(sl) {
				continue
			}
			delete(want, mail.AddrKey(p.Address))
			v := sl[j]
			if q, err := netmail.ParseAddress(v); err == nil {
				v = q.Address
			}
			out = append(out, v)
		}
	}
	return out
}

// sendAddress is the address a draft of acc with From header from is sent
// as: its identity's, or the account's own (ADR 0047).
func sendAddress(acc Account, from string) string {
	if a, err := netmail.ParseAddress(from); err == nil {
		return a.Address
	}
	return acc.Email
}

// firstTime are d's recipients the account has never written to: no message
// of the account from its address or one of its identities' has them in To
// or Cc.
func (s *Service) firstTime(ctx context.Context, acc Account, d Draft) ([]string, error) {
	rcpts, err := recipients(d)
	if err != nil {
		return nil, nil // not sendable: confirming fails anyway
	}
	selves, err := s.accountAddresses(ctx, acc.ID)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, a := range rcpts {
		k := mail.AddrKey(a)
		is := func(x string) bool { return mail.AddrKey(x) == k }
		ms, err := s.mailWith(ctx, acc.ID, k, 1, []string{"to_addrs", "cc_addrs"}, func(m MessageSummary) bool {
			return isOneOf(m.From, selves) && (slices.ContainsFunc(m.To, is) || slices.ContainsFunc(m.Cc, is))
		})
		if err != nil {
			return nil, err
		}
		if len(ms) == 0 {
			out = append(out, a)
		}
	}
	return out, nil
}
