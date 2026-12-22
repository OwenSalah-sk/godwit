package core

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/core/gateway"
	gomail "github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/mailsync"
	"github.com/godwit-email/godwit/core/store"
)

// AI 删除邮件 (ADR 0071): what Wit's and the mcp role's deletes do.
const (
	AIDeleteOff     = "off"     // 不允许
	AIDeleteConfirm = "confirm" // 只在我确认后删除: a delete becomes a cleanup list
	AIDeleteAllow   = "allow"   // 允许，到期后最终删除 (the default; "" too)
)

// HoldDayChoices are the 待删除期 the settings offer; DefaultHoldDays when unset.
var HoldDayChoices = []int{3, 7, 30}

const DefaultHoldDays = 7

// The sources of a cleanup batch: Wit, the Local API's mcp and full roles,
// and Godwit's interface (a cleanup list the user confirmed there).
const (
	CleanupWit  = "wit"
	CleanupMCP  = "mcp"
	CleanupFull = "full"
	CleanupUI   = "ui"
)

// What a cleanup batch did: deleted for good (after its hold), or the triage
// change a Wit tool made, which UndoCleanup reverses.
const (
	CleanupDelete  = "delete"
	CleanupTrash   = "trash"
	CleanupArchive = "archive"
	CleanupSpam    = "spam"
	CleanupRead    = "read"
	CleanupUnread  = "unread"
	CleanupStar    = "star"
)

// Why mail is protected: neither AI nor programs delete it, and a cleanup
// list leaves it unchecked.
const (
	ProtectStarred  = "starred"
	ProtectAnswered = "answered" // \Answered
	ProtectReplied  = "replied"  // its conversation has mail the user sent
	ProtectDeadline = "deadline" // its conversation has a 期限
	ProtectDraft    = "draft"
	ProtectContact  = "contact" // from someone the user wrote to
	ProtectRecent   = "recent"  // received in the last 30 days
	// skipped, not protected: mail only this computer keeps (a local
	// archive's) cannot be held yet.
)

// What one source may hold in 24 hours; vars for tests.
var (
	cleanupCapBytes    int64 = 5 << 30
	cleanupCapMessages       = 20000
)

const (
	cleanupListTTL = 24 * time.Hour
	cleanupKeep    = 30 * 24 * time.Hour // a batch kept after its mail is deleted for good
	protectRecent  = 30 * 24 * time.Hour
	receiptSenders = 5
)

// OpenCleanupPrefix is the OpenTarget of a cleanup list to confirm in Godwit.
const OpenCleanupPrefix = "cleanup:"

var (
	ErrAIDeleteOff = errors.New("deleting mail with AI is off; the user can turn it on in Godwit under Settings › 空间占用 › AI 删除邮件")
	// ErrCleanupNotFound: no cleanup list or batch of that id, or one outside the access scope.
	ErrCleanupNotFound = errors.New("cleanup not found")
	ErrCleanupExpired  = errors.New("the cleanup list expired: propose it again")
	errNoMailPicked    = errors.New("give ids or a filter")
)

// MailFilter picks mail by what 空间占用 shows; every field set must hold.
type MailFilter struct {
	AccountID, FolderID int64
	// From is a sender's address, or a domain (example.com or @example.com).
	From           string
	Before         time.Time // received before
	LargerThan     int64     // bytes
	HasAttachments bool
}

func (f *MailFilter) empty() bool {
	return f == nil || *f == MailFilter{}
}

// DeleteRequest is mail to delete, by IDs or a filter, and why.
type DeleteRequest struct {
	IDs    []int64
	Filter *MailFilter
	Reason string
}

// DeleteReceipt is what a delete did, for the AI to tell the user as it is.
type DeleteReceipt struct {
	BatchID  int64
	Messages int
	Bytes    int64
	Senders  []string       // the senders of the most mail, a few
	Skipped  map[string]int `json:",omitempty"` // by Protect*
	Due      time.Time      // when it is deleted for good
	// TrashOnly counts mail moved to Trash only: its server cannot delete for good.
	TrashOnly int `json:",omitempty"`
	// List is set when the delete became a cleanup list for the user to
	// confirm: over the source's cap, or AI 删除邮件 is 只在我确认后删除.
	List *CleanupList `json:",omitempty"`
}

// ProposeRequest is a cleanup list to propose: the mail by IDs or a filter,
// suggested for deletion, and Maybe, mail the AI thinks may still be of use.
type ProposeRequest struct {
	IDs    []int64
	Filter *MailFilter
	Maybe  []int64
	Reason string
}

// CleanupList is mail proposed for deletion, grouped for the user to check.
type CleanupList struct {
	ID       int64
	Source   string
	Reason   string // the AI's words
	Expires  time.Time
	Messages int
	Bytes    int64
	Groups   []CleanupGroup
	BatchID  int64 `json:",omitempty"` // once confirmed
}

// CleanupGroup is the list's mail of one sender in Kind suggested or maybe,
// or the protected mail of one reason (Kind protected, Sender empty).
type CleanupGroup struct {
	Kind      string // suggested, maybe, protected
	Sender    string // an address
	Name      string
	Protected string `json:",omitempty"`
	Messages  int
	Bytes     int64
	Items     []CleanupItem
}

// CleanupItem is one message of a cleanup list.
type CleanupItem struct {
	ID, AccountID int64
	Subject, From string
	Date          time.Time
	Bytes         int64
	Checked       bool
	Protected     string `json:",omitempty"`
}

// CleanupBatch is a cleanup record: what one delete or triage change did.
type CleanupBatch struct {
	ID                     int64
	Source, Client, Action string
	Reason                 string // the AI's words
	Confirmed              bool   // the user confirmed it on a cleanup list
	Created, Due           time.Time
	Messages               int
	Bytes                  int64
	Senders                []string
	Held, Deleted, Undone  int
	Items                  []CleanupEntry `json:",omitempty"` // CleanupRecord only
}

// CleanupEntry is one message of a cleanup record. State: held (to be
// deleted for good), deleted, kept (taken out of Trash since), undone, or
// done (a triage change).
type CleanupEntry struct {
	MessageID, AccountID, FolderID int64
	From, Subject                  string
	Date                           time.Time
	Bytes                          int64
	State                          string
}

// UndoReceipt is what UndoCleanup did: Restored messages, Changed ones the
// user changed since (left as they are), Gone ones already deleted for good.
type UndoReceipt struct{ Restored, Changed, Gone int }

// cleanupSource is who asks: Wit, the mcp or full role, or the interface.
func cleanupSource(ctx context.Context) (source, client string) {
	if r, ok := ctx.Value(runKey{}).(*runJob); ok && r != nil {
		return CleanupWit, strconv.FormatInt(r.conv.ID, 10)
	}
	if uiSessionFromContext(ctx) != nil {
		return CleanupUI, ""
	}
	switch src, _ := ctx.Value(externalSourceKey{}).(string); src {
	case AuditMCP:
		return CleanupMCP, ""
	case AuditLocalAPI:
		return CleanupFull, ""
	}
	return CleanupUI, "" // in process: Godwit's own
}

func auditSourceOf(source string) string {
	switch source {
	case CleanupMCP:
		return AuditMCP
	case CleanupFull:
		return AuditLocalAPI
	case CleanupUI:
		return AuditUI
	}
	return source
}

// aiDelete is the AI 删除邮件 level for source: full and the interface are the user's own.
func (s *Service) aiDelete(ctx context.Context, source string) (string, error) {
	if source != CleanupWit && source != CleanupMCP {
		return AIDeleteAllow, nil
	}
	st, err := s.GetSettings(ctx)
	if err != nil {
		return "", err
	}
	return cmp.Or(st.AIDelete, AIDeleteAllow), nil
}

func holdDays(st Settings) int {
	if slices.Contains(HoldDayChoices, st.HoldDays) {
		return st.HoldDays
	}
	return DefaultHoldDays
}

// ErrCleanupNeedsUser: a program's delete went past its cap and became a
// cleanup list Godwit shows the user to confirm.
var ErrCleanupNeedsUser = errors.New("the delete needs the user's confirmation in Godwit")

// byProgram says whether ctx is the full role's: a program of the user's,
// not Godwit's interface.
func byProgram(ctx context.Context) bool {
	src, _ := ctx.Value(externalSourceKey{}).(string)
	return src == AuditLocalAPI && uiSessionFromContext(ctx) == nil
}

// programHolds says whether a program's permanent delete of account acc's
// mail goes to the hold: not in a local archive, which has no server Trash
// to hold it in and deletes at once, as for the user (ADR 0036).
func (s *Service) programHolds(ctx context.Context, acc int64) (bool, error) {
	if !byProgram(ctx) {
		return false, nil
	}
	local, err := s.localArchive(ctx, acc)
	return !local, err
}

// programDelete is DeleteForever and EmptyFolder for a program: DeleteMail.
func (s *Service) programDelete(ctx context.Context, ids []int64, what string) error {
	if len(ids) == 0 {
		return nil
	}
	r, err := s.DeleteMail(ctx, DeleteRequest{IDs: ids, Reason: what})
	if err == nil && r.List != nil {
		err = fmt.Errorf("%w (cleanup list %d)", ErrCleanupNeedsUser, r.List.ID)
	}
	return err
}

// candidate is a message a delete or cleanup list picked.
type candidate struct {
	id, account, thread, size, date int64
	from, subject, flags            string
	drafts                          bool // shows in a drafts folder
	protected                       string
}

// pickMail is the mail of ids and filter that the caller may see: not
// deleted, not waiting to be.
func (s *Service) pickMail(ctx context.Context, ids []int64, f *MailFilter) ([]candidate, error) {
	if len(ids) == 0 && f.empty() {
		return nil, errNoMailPicked
	}
	var conds []string
	var args []any
	if len(ids) > 0 {
		ids, err := s.resolve(ctx, ids)
		if err != nil {
			return nil, err
		}
		if len(ids) == 0 {
			return nil, nil
		}
		conds = append(conds, "m.id IN ("+placeholders(len(ids))+")")
		for _, id := range ids {
			args = append(args, id)
		}
	}
	if !f.empty() {
		if f.AccountID != 0 {
			conds, args = append(conds, "m.account_id = ?"), append(args, f.AccountID)
		}
		if f.FolderID != 0 {
			conds, args = append(conds, shownIn("(?)")), append(args, f.FolderID)
		}
		if from := strings.ToLower(strings.TrimSpace(f.From)); from != "" {
			if dom, ok := strings.CutPrefix(from, "@"); ok || !strings.Contains(from, "@") {
				conds, args = append(conds, "lower("+bareAddr("m.from_addr")+") LIKE ?"), append(args, "%@"+cmp.Or(dom, from))
			} else {
				conds, args = append(conds, "lower("+bareAddr("m.from_addr")+") = ?"), append(args, from)
			}
		}
		if !f.Before.IsZero() {
			conds, args = append(conds, "m.date < ?"), append(args, f.Before.Unix())
		}
		if f.LargerThan > 0 {
			conds, args = append(conds, "m.size > ?"), append(args, f.LargerThan)
		}
		if f.HasAttachments {
			conds = append(conds, "EXISTS (SELECT 1 FROM attachments a WHERE a.message_id = m.id AND NOT a.inline)")
		}
	}
	rows, err := s.db.Query(ctx, `SELECT m.id, m.account_id, m.thread_id, m.size, m.date, m.from_addr, m.subject, m.flags,
		`+shownIn("(SELECT id FROM folders WHERE role = 'drafts')")+` FROM messages m WHERE `+strings.Join(conds, " AND ")+
		" AND "+notPurgedCond+" AND "+s.accessScope(ctx).messages("m")+" AND EXISTS (SELECT 1 FROM message_locations sl WHERE sl.message_id = m.id AND sl.shown)", args...)
	if err != nil {
		return nil, err
	}
	out := make([]candidate, len(rows.Values))
	for i, r := range rows.Values {
		out[i] = candidate{id: store.Int(r[0]), account: store.Int(r[1]), thread: store.Int(r[2]), size: store.Int(r[3]), date: store.Int(r[4]),
			from: store.Str(r[5]), subject: store.Str(r[6]), flags: store.Str(r[7]), drafts: store.Int(r[8]) != 0}
	}
	return out, nil
}

// protect sets each candidate's protected: the first reason that holds.
// It reads all of the user's mail, whatever the access scope: mail the
// user wrote outside it protects mail inside.
func (s *Service) protect(ctx context.Context, cs []candidate) error {
	if len(cs) == 0 {
		return nil
	}
	threads := map[int64]bool{}
	for _, c := range cs {
		if c.thread != 0 {
			threads[c.thread] = true
		}
	}
	tids := make([]any, 0, len(threads))
	for t := range threads {
		tids = append(tids, t)
	}
	sent, err := s.roleFolderIDs(ctx, "sent")
	if err != nil {
		return err
	}
	replied, deadline := map[int64]bool{}, map[int64]bool{}
	if len(tids) > 0 {
		if len(sent) > 0 {
			r, err := s.db.Query(ctx, "SELECT DISTINCT m.thread_id FROM messages m WHERE m.thread_id IN ("+placeholders(len(tids))+") AND "+
				shownIn("("+placeholders(len(sent))+")"), append(slices.Clone(tids), sent...)...)
			if err != nil {
				return err
			}
			for _, v := range r.Values {
				replied[store.Int(v[0])] = true
			}
		}
		r, err := s.db.Query(ctx, "SELECT thread_id FROM thread_deadlines WHERE due_date IS NOT NULL AND thread_id IN ("+placeholders(len(tids))+")", tids...)
		if err != nil {
			return err
		}
		for _, v := range r.Values {
			deadline[store.Int(v[0])] = true
		}
	}
	wrote := map[string]bool{}
	if len(sent) > 0 {
		r, err := s.db.Query(ctx, "SELECT m.to_addrs, m.cc_addrs FROM messages m WHERE "+shownIn("("+placeholders(len(sent))+")"), sent...)
		if err != nil {
			return err
		}
		for _, v := range r.Values {
			for _, a := range slices.Concat(jsonList(store.Str(v[0])), jsonList(store.Str(v[1]))) {
				wrote[gomail.AddrKey(a)] = true
			}
		}
	}
	recent := s.clk().Now().Add(-protectRecent).Unix()
	for i := range cs {
		c := &cs[i]
		switch {
		case hasFlag(c.flags, `\Flagged`):
			c.protected = ProtectStarred
		case hasFlag(c.flags, `\Answered`):
			c.protected = ProtectAnswered
		case replied[c.thread]:
			c.protected = ProtectReplied
		case deadline[c.thread]:
			c.protected = ProtectDeadline
		case c.drafts || hasFlag(c.flags, `\Draft`):
			c.protected = ProtectDraft
		case wrote[gomail.AddrKey(c.from)]:
			c.protected = ProtectContact
		case c.date > recent:
			c.protected = ProtectRecent
		}
	}
	return nil
}

// DeleteMail is the one way AI and programs delete mail (ADR 0071): Wit's
// delete_mail, the mcp role and the full role. The mail picked, less the
// protected, leaves lists and counts at once, moves to Trash and is deleted
// for good when its hold (待删除期) ends, until then UndoCleanup takes it
// back. Over the source's cap, or with AI 删除邮件 at 只在我确认后删除, the
// request becomes a cleanup list (the receipt's List) for the user to
// confirm instead; at 不允许 it fails with ErrAIDeleteOff.
func (s *Service) DeleteMail(ctx context.Context, req DeleteRequest) (DeleteReceipt, error) {
	source, client := cleanupSource(ctx)
	level, err := s.aiDelete(ctx, source)
	if err != nil {
		return DeleteReceipt{}, err
	}
	if level == AIDeleteOff {
		return DeleteReceipt{}, ErrAIDeleteOff
	}
	// From the pick to the hold: a second call must not pick the mail this one holds.
	s.deleteMu.Lock()
	defer s.deleteMu.Unlock()
	cs, err := s.pickMail(ctx, req.IDs, req.Filter)
	if err != nil {
		return DeleteReceipt{}, err
	}
	if err := s.protect(ctx, cs); err != nil {
		return DeleteReceipt{}, err
	}
	var held []candidate
	skipped := map[string]int{}
	var bytes int64
	for _, c := range cs {
		if c.protected != "" {
			skipped[c.protected]++
			continue
		}
		held, bytes = append(held, c), bytes+c.size
	}
	over, err := s.overCap(ctx, source, len(held), bytes)
	if err != nil {
		return DeleteReceipt{}, err
	}
	if level == AIDeleteConfirm || over {
		id, err := s.saveCleanupList(ctx, source, client, req.Reason, cs, nil)
		if err != nil {
			return DeleteReceipt{}, err
		}
		list, err := s.GetCleanupList(ctx, id)
		if err != nil {
			return DeleteReceipt{}, err
		}
		if source == CleanupFull { // no card to confirm it on: Godwit asks
			_ = s.showUI(OpenTarget(OpenCleanupPrefix, id))
		}
		return DeleteReceipt{List: &list, Skipped: nonZero(skipped)}, nil
	}
	st, err := s.GetSettings(ctx)
	if err != nil {
		return DeleteReceipt{}, err
	}
	r, err := s.hold(ctx, heldBatch{source: source, client: client, reason: req.Reason, due: s.clk().Now().AddDate(0, 0, holdDays(st))}, held)
	for k, n := range skipped {
		r.Skipped[k] += n
	}
	r.Skipped = nonZero(r.Skipped)
	return r, err // with an error, the receipt still says what some accounts held
}

func nonZero(m map[string]int) map[string]int {
	if len(m) == 0 {
		return nil
	}
	return m
}

// overCap says whether holding n more messages of bytes takes source past
// its cap of 24 hours. Mail the user confirmed does not count.
func (s *Service) overCap(ctx context.Context, source string, n int, bytes int64) (bool, error) {
	if n == 0 || source == CleanupUI {
		return false, nil
	}
	r, err := s.db.Query(ctx, `SELECT count(*), coalesce(sum(i.size), 0) FROM cleanup_items i JOIN cleanup_batches b ON b.id = i.batch_id
		WHERE b.source = ? AND NOT b.confirmed AND b.action = 'delete' AND b.created_at > ? AND NOT i.undone`,
		source, s.clk().Now().Add(-24*time.Hour).Unix())
	if err != nil {
		return false, err
	}
	used, usedBytes := int(store.Int(r.Values[0][0])), store.Int(r.Values[0][1])
	return used+n > cleanupCapMessages || usedBytes+bytes > cleanupCapBytes, nil
}

type heldBatch struct {
	source, client, reason string
	confirmed              bool
	due                    time.Time
}

// hold moves the mail to Trash (what is in Trash or Junk stays) and queues
// its permanent delete at b.due, recording the batch and auditing it.
func (s *Service) hold(ctx context.Context, b heldBatch, cs []candidate) (DeleteReceipt, error) {
	r := DeleteReceipt{Due: b.due, Skipped: map[string]int{}}
	if len(cs) == 0 {
		return r, nil
	}
	s.editMu.Lock()
	defer s.editMu.Unlock()
	now := s.clk().Now()
	res, err := s.db.Execute(ctx, "INSERT INTO cleanup_batches(source, client, confirmed, action, reason, created_at, due_at) VALUES (?, ?, ?, 'delete', ?, ?, ?)",
		b.source, b.client, b.confirmed, b.reason, now.Unix(), b.due.Unix())
	if err != nil {
		return r, err
	}
	r.BatchID = res.LastInsertID
	audited := false
	byAcc := map[int64][]candidate{}
	for _, c := range cs {
		byAcc[c.account] = append(byAcc[c.account], c)
	}
	accs := slices.Sorted(maps.Keys(byAcc))
	var errs []error
	for _, acc := range accs {
		n, bytes, trashOnly, stmts, ts, err := s.holdWrites(ctx, acc, r.BatchID, byAcc[acc], b.due, now)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if n == 0 {
			continue
		}
		if !audited {
			src := auditSourceOf(b.source)
			if b.confirmed { // the user's click in Godwit, whoever proposed it
				src = AuditUI
			}
			stmts = append(stmts, gateway.Audit(gateway.Entry{Source: src, Tool: "DeleteMail", TargetKind: "cleanup", TargetID: r.BatchID, Decision: "allow"}, s.secrets.Redact))
		}
		if err := s.apply(ctx, acc, ts, stmts); err != nil {
			errs = append(errs, err)
			continue
		}
		audited = true
		r.Messages, r.Bytes, r.TrashOnly = r.Messages+n, r.Bytes+bytes, r.TrashOnly+trashOnly
		s.wakeForOps(ctx, acc, now)
	}
	s.armLocalHolds(b.due)
	if r.Messages == 0 {
		_, derr := s.db.Execute(ctx, "DELETE FROM cleanup_batches WHERE id = ?", r.BatchID)
		r.BatchID = 0
		return r, errors.Join(append(errs, derr)...)
	}
	r.Senders, err = s.batchSenders(ctx, r.BatchID)
	if err != nil {
		errs = append(errs, err)
	}
	s.bus.Publish(events.Event{Type: events.CleanupChanged})
	if len(errs) > 0 { // some accounts held: the receipt says what was, the error what was not
		return r, errors.Join(errs...)
	}
	return r, nil
}

// holdWrites are the statements that hold an account's mail, and what they hold.
func (s *Service) holdWrites(ctx context.Context, acc, batch int64, cs []candidate, due, now time.Time) (n int, bytes int64, trashOnly int, stmts []sqlite.Statement, ts []target, err error) {
	ids := make([]int64, len(cs))
	info := map[int64]candidate{}
	for i, c := range cs {
		ids[i], info[c.id] = c.id, c
	}
	_, ts, err = s.targets(ctx, ids)
	if err != nil {
		return 0, 0, 0, nil, nil, err
	}
	record := func(m target, after int64) sqlite.Statement {
		c := info[m.id]
		n, bytes = n+1, bytes+c.size
		return sqlite.Statement{SQL: `INSERT INTO cleanup_items(batch_id, message_id, account_id, from_addr, subject, date, size, folder_id, flags, after_folder_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, Args: []any{batch, m.id, acc, c.from, c.subject, c.date, c.size, m.folder, m.flags, after}}
	}
	if local, err := s.localArchive(ctx, acc); err != nil || local {
		// No server Trash: the mail stays where it is, hidden by its purge,
		// which sweepLocalHolds carries out at due (no worker claims it).
		for _, m := range ts {
			stmts = append(stmts, record(m, m.folder), mailsync.QueuePurgeNow(acc, m.id, m.folder, "local", due))
		}
		return n, bytes, 0, stmts, ts, err
	}
	trash, err := s.roleFolder(ctx, acc, "trash")
	if err != nil {
		return 0, 0, 0, nil, nil, err
	}
	junk, _, err := mailsync.RoleFolder(ctx, s.db, acc, "junk")
	if err != nil {
		return 0, 0, 0, nil, nil, err
	}
	a, err := s.account(ctx, acc)
	if err != nil {
		return 0, 0, 0, nil, nil, err
	}
	canPurge := a.Unsupported(backend.FeaturePurge) == ""
	var move []target
	for _, m := range ts {
		folder, role := trash, "trash"
		switch {
		case slices.ContainsFunc(m.in, func(l shownAt) bool { return l.folder == trash }):
		case junk != 0 && slices.ContainsFunc(m.in, func(l shownAt) bool { return l.folder == junk }):
			folder, role = junk, "junk"
		default:
			move = append(move, m)
		}
		stmts = append(stmts, record(m, folder))
		if canPurge {
			stmts = append(stmts, mailsync.QueuePurgeNow(acc, m.id, folder, role, due))
		} else {
			trashOnly++
		}
	}
	_, moves := moveWrites(acc, move, 0, trash, true, now)
	// the moves first: a purge queued before its move would wait on nothing, and the move's CancelPurges would undo it
	return n, bytes, trashOnly, append(moves, stmts...), ts, nil
}

func (s *Service) batchSenders(ctx context.Context, batch int64) ([]string, error) {
	r, err := s.db.Query(ctx, "SELECT lower("+bareAddr("from_addr")+") a FROM cleanup_items WHERE batch_id = ? GROUP BY a ORDER BY count(*) DESC, sum(size) DESC LIMIT ?", batch, receiptSenders)
	if err != nil {
		return nil, err
	}
	out := make([]string, len(r.Values))
	for i, v := range r.Values {
		out[i] = store.Str(v[0])
	}
	return out, nil
}

// ProposeCleanup makes a cleanup list (ADR 0071): the mail picked, by
// sender, the suggested checked and Maybe and the protected not. Nothing is
// deleted until the user confirms it in Godwit (ConfirmCleanup).
func (s *Service) ProposeCleanup(ctx context.Context, req ProposeRequest) (CleanupList, error) {
	source, client := cleanupSource(ctx)
	if level, err := s.aiDelete(ctx, source); err != nil || level == AIDeleteOff {
		return CleanupList{}, cmp.Or(err, ErrAIDeleteOff)
	}
	var cs []candidate
	if len(req.IDs) > 0 || !req.Filter.empty() {
		var err error
		if cs, err = s.pickMail(ctx, req.IDs, req.Filter); err != nil {
			return CleanupList{}, err
		}
	}
	maybe := map[int64]bool{}
	if len(req.Maybe) > 0 {
		ms, err := s.pickMail(ctx, req.Maybe, nil)
		if err != nil {
			return CleanupList{}, err
		}
		for _, m := range ms {
			if !slices.ContainsFunc(cs, func(c candidate) bool { return c.id == m.id }) {
				cs = append(cs, m)
			}
			maybe[m.id] = true
		}
	}
	if len(cs) == 0 && len(req.IDs) == 0 && len(req.Maybe) == 0 && req.Filter.empty() {
		return CleanupList{}, errNoMailPicked
	}
	if err := s.protect(ctx, cs); err != nil {
		return CleanupList{}, err
	}
	id, err := s.saveCleanupList(ctx, source, client, req.Reason, cs, maybe)
	if err != nil {
		return CleanupList{}, err
	}
	return s.GetCleanupList(ctx, id)
}

func (s *Service) saveCleanupList(ctx context.Context, source, client, reason string, cs []candidate, maybe map[int64]bool) (int64, error) {
	res, err := s.db.Execute(ctx, "INSERT INTO cleanup_lists(source, client, reason, created_at) VALUES (?, ?, ?, ?)", source, client, reason, s.clk().Now().Unix())
	if err != nil {
		return 0, err
	}
	stmts := make([]sqlite.Statement, len(cs))
	for i, c := range cs {
		stmts[i] = sqlite.Statement{SQL: "INSERT OR IGNORE INTO cleanup_list_items(list_id, message_id, suggested, protected) VALUES (?, ?, ?, ?)",
			Args: []any{res.LastInsertID, c.id, c.protected == "" && !maybe[c.id], c.protected}}
	}
	if _, err := s.db.Transaction(ctx, stmts); err != nil {
		return 0, err
	}
	s.bus.Publish(events.Event{Type: events.CleanupChanged})
	return res.LastInsertID, nil
}

// GetCleanupList reads cleanup list id as the user would check it now: mail
// deleted since is left out; checked is what OpenCleanup picked, else what
// was suggested. A pick never checks protected mail, and checks a sender's
// row only whole, so the window shows all that its 删除 deletes.
func (s *Service) GetCleanupList(ctx context.Context, id int64) (CleanupList, error) {
	r, err := s.db.Query(ctx, "SELECT source, reason, created_at, batch_id, picked FROM cleanup_lists WHERE id = ?", id)
	if err != nil {
		return CleanupList{}, err
	}
	if len(r.Values) == 0 {
		return CleanupList{}, ErrCleanupNotFound
	}
	v := r.Values[0]
	l := CleanupList{ID: id, Source: store.Str(v[0]), Reason: store.Str(v[1]), Expires: time.Unix(store.Int(v[2]), 0).Add(cleanupListTTL), BatchID: store.Int(v[3])}
	var picked map[int64]bool
	if p := store.Str(v[4]); p != "" {
		var ids []int64
		if err := json.Unmarshal([]byte(p), &ids); err == nil {
			picked = map[int64]bool{}
			for _, id := range ids {
				picked[id] = true
			}
		}
	}
	rows, err := s.db.Query(ctx, `SELECT m.id, m.account_id, m.subject, m.from_addr, m.date, m.size, i.suggested, i.protected
		FROM cleanup_list_items i JOIN messages m ON m.id = i.message_id WHERE i.list_id = ? AND `+notPurgedCond+` AND `+s.accessScope(ctx).messages("m")+
		` ORDER BY m.size DESC, m.id`, id)
	if err != nil {
		return CleanupList{}, err
	}
	if len(rows.Values) == 0 && s.accessScope(ctx) != nil {
		if n, err := s.db.Query(ctx, "SELECT 1 FROM cleanup_list_items WHERE list_id = ? LIMIT 1", id); err != nil || len(n.Values) > 0 {
			return CleanupList{}, cmp.Or(err, ErrCleanupNotFound) // all of it outside the scope
		}
	}
	groups := map[string]*CleanupGroup{}
	var order []string
	for _, row := range rows.Values {
		it := CleanupItem{ID: store.Int(row[0]), AccountID: store.Int(row[1]), Subject: store.Str(row[2]), From: store.Str(row[3]),
			Date: time.Unix(store.Int(row[4]), 0), Bytes: store.Int(row[5]), Protected: store.Str(row[7])}
		suggested := store.Int(row[6]) != 0
		it.Checked = suggested
		if picked != nil {
			it.Checked = picked[it.ID] && it.Protected == ""
		}
		kind, sender := "maybe", strings.ToLower(gomail.AddrKey(it.From))
		switch {
		case it.Protected != "":
			kind, sender = "protected", ""
		case suggested:
			kind = "suggested"
		}
		key := kind + "\x00" + sender + "\x00" + it.Protected
		g := groups[key]
		if g == nil {
			g = &CleanupGroup{Kind: kind, Sender: sender, Protected: it.Protected}
			if kind != "protected" {
				g.Name = displayName(it.From)
			}
			groups[key] = g
			order = append(order, key)
		}
		g.Items = append(g.Items, it)
		g.Messages, g.Bytes = g.Messages+1, g.Bytes+it.Bytes
		l.Messages, l.Bytes = l.Messages+1, l.Bytes+it.Bytes
	}
	rank := map[string]int{"suggested": 0, "maybe": 1, "protected": 2}
	for _, k := range order {
		g := groups[k]
		if picked != nil && slices.ContainsFunc(g.Items, func(it CleanupItem) bool { return !it.Checked }) {
			for i := range g.Items {
				g.Items[i].Checked = false
			}
		}
		l.Groups = append(l.Groups, *g)
	}
	slices.SortStableFunc(l.Groups, func(a, b CleanupGroup) int {
		return cmp.Or(rank[a.Kind]-rank[b.Kind], cmp.Compare(b.Bytes, a.Bytes))
	})
	return l, nil
}

// OpenCleanup asks Godwit to show cleanup list id for the user to confirm,
// with ids checked (none: as suggested): the MCP card's 到 Godwit 确认. It
// deletes nothing.
func (s *Service) OpenCleanup(ctx context.Context, id int64, ids []int64) error {
	l, err := s.GetCleanupList(ctx, id)
	if err != nil {
		return err
	}
	if ids != nil {
		want := map[int64]bool{}
		for _, id := range ids {
			want[id] = true
		}
		mine := []int64{} // only the caller's own view of the list
		for _, g := range l.Groups {
			for _, it := range g.Items {
				if want[it.ID] {
					mine = append(mine, it.ID)
				}
			}
		}
		b, _ := json.Marshal(mine)
		if _, err := s.db.Execute(ctx, "UPDATE cleanup_lists SET picked = ? WHERE id = ?", string(b), id); err != nil {
			return err
		}
	}
	return s.showUI(OpenTarget(OpenCleanupPrefix, id))
}

// ConfirmCleanup deletes the mail ids of cleanup list id for good: the
// user checked them in Godwit (uiOnly). Protected mail checked is deleted
// too; mail deleted or held since is skipped. Like a permanent delete the
// user makes, UndoCleanup takes it back for UndoPurgeWindow.
func (s *Service) ConfirmCleanup(ctx context.Context, id int64, ids []int64) (DeleteReceipt, error) {
	s.deleteMu.Lock() // the list is confirmed once, and its mail held once
	defer s.deleteMu.Unlock()
	l, err := s.GetCleanupList(ctx, id)
	if err != nil {
		return DeleteReceipt{}, err
	}
	if l.BatchID != 0 {
		return DeleteReceipt{}, errors.New("the cleanup list was confirmed already")
	}
	if s.clk().Now().After(l.Expires) {
		return DeleteReceipt{}, ErrCleanupExpired
	}
	in := map[int64]bool{}
	for _, g := range l.Groups {
		for _, it := range g.Items {
			in[it.ID] = true
		}
	}
	ids = slices.DeleteFunc(slices.Clone(ids), func(id int64) bool { return !in[id] })
	if len(ids) == 0 {
		return DeleteReceipt{}, nil
	}
	cs, err := s.pickMail(ctx, ids, nil)
	if err != nil {
		return DeleteReceipt{}, err
	}
	r, err := s.hold(ctx, heldBatch{source: l.Source, reason: l.Reason, confirmed: true, due: s.clk().Now().Add(UndoPurgeWindow)}, cs)
	if r.BatchID != 0 {
		_, uerr := s.db.Execute(ctx, "UPDATE cleanup_lists SET batch_id = ? WHERE id = ?", r.BatchID, id)
		err = errors.Join(err, uerr)
	}
	r.Skipped = nonZero(r.Skipped)
	return r, err
}

// itemScope is the condition on cleanup_items alias i that the caller may
// see it: its message in the access scope, or the account or folder it was
// in when the batch was made (a held message has moved to Trash).
func (s *Service) itemScope(ctx context.Context) string {
	sc := s.accessScope(ctx)
	if sc == nil {
		return "1"
	}
	return "(EXISTS (SELECT 1 FROM messages m WHERE m.id = i.message_id AND " + sc.messages("m") + ") OR " +
		sc.orPart("i.account_id", func() string { return "i.folder_id IN (" + sc.chosen + ")" }) + ")"
}

// itemState is the SQL state of cleanup_items alias i (CleanupEntry.State).
const itemState = `CASE WHEN i.undone THEN 'undone'
	WHEN NOT EXISTS (SELECT 1 FROM messages m WHERE m.id = i.message_id) THEN 'deleted'
	WHEN b.action != 'delete' THEN 'done'
	WHEN EXISTS (SELECT 1 FROM ops o WHERE o.message_id = i.message_id AND o.kind = 'purge' AND o.state = 'done') THEN 'deleted'
	WHEN EXISTS (SELECT 1 FROM ops o WHERE o.message_id = i.message_id AND o.kind = 'purge' AND o.state IN ('pending', 'awaiting_claim')) THEN 'held'
	ELSE 'kept' END`

// CleanupBatches is the cleanup record, newest first: batches of the last
// 30 days after their mail is gone. For the mcp role only the mail in its
// access scope counts, and a batch with none is left out.
func (s *Service) CleanupBatches(ctx context.Context) ([]CleanupBatch, error) {
	now := s.clk().Now()
	if _, err := s.db.Execute(ctx, "DELETE FROM cleanup_batches WHERE max(created_at, due_at) < ?", now.Add(-cleanupKeep).Unix()); err != nil {
		return nil, err
	}
	if _, err := s.db.Execute(ctx, "DELETE FROM cleanup_lists WHERE created_at < ?", now.Add(-cleanupKeep).Unix()); err != nil {
		return nil, err
	}
	return s.batches(ctx, 0)
}

// CleanupRecord is batch id of the cleanup record with its messages.
func (s *Service) CleanupRecord(ctx context.Context, id int64) (CleanupBatch, error) {
	bs, err := s.batches(ctx, id)
	if err != nil {
		return CleanupBatch{}, err
	}
	if len(bs) == 0 {
		return CleanupBatch{}, ErrCleanupNotFound
	}
	b := bs[0]
	rows, err := s.db.Query(ctx, `SELECT i.message_id, i.account_id, i.folder_id, i.from_addr, i.subject, i.date, i.size, `+itemState+`
		FROM cleanup_items i JOIN cleanup_batches b ON b.id = i.batch_id WHERE i.batch_id = ? AND `+s.itemScope(ctx)+` ORDER BY i.size DESC, i.message_id`, id)
	if err != nil {
		return CleanupBatch{}, err
	}
	for _, v := range rows.Values {
		b.Items = append(b.Items, CleanupEntry{MessageID: store.Int(v[0]), AccountID: store.Int(v[1]), FolderID: store.Int(v[2]), From: store.Str(v[3]),
			Subject: store.Str(v[4]), Date: time.Unix(store.Int(v[5]), 0), Bytes: store.Int(v[6]), State: store.Str(v[7])})
	}
	return b, nil
}

func (s *Service) batches(ctx context.Context, id int64) ([]CleanupBatch, error) {
	where, args := "", []any{}
	if id != 0 {
		where, args = " AND b.id = ?", []any{id}
	}
	rows, err := s.db.Query(ctx, `SELECT b.id, b.source, b.client, b.action, b.reason, b.confirmed, b.created_at, b.due_at,
		count(*), sum(i.size), sum(st = 'held'), sum(st = 'deleted'), sum(st = 'undone')
		FROM cleanup_batches b JOIN (SELECT i.*, `+itemState+` st FROM cleanup_items i JOIN cleanup_batches b ON b.id = i.batch_id WHERE `+s.itemScope(ctx)+`) i ON i.batch_id = b.id
		WHERE 1`+where+` GROUP BY b.id ORDER BY b.created_at DESC, b.id DESC`, args...)
	if err != nil {
		return nil, err
	}
	out := make([]CleanupBatch, len(rows.Values))
	for i, v := range rows.Values {
		out[i] = CleanupBatch{ID: store.Int(v[0]), Source: store.Str(v[1]), Client: store.Str(v[2]), Action: store.Str(v[3]), Reason: store.Str(v[4]),
			Confirmed: store.Int(v[5]) != 0, Created: time.Unix(store.Int(v[6]), 0), Messages: int(store.Int(v[8])), Bytes: store.Int(v[9]),
			Held: int(store.Int(v[10])), Deleted: int(store.Int(v[11])), Undone: int(store.Int(v[12]))}
		if due := store.Int(v[7]); due > 0 {
			out[i].Due = time.Unix(due, 0)
		}
		sr, err := s.db.Query(ctx, "SELECT lower("+bareAddr("i.from_addr")+") a FROM cleanup_items i WHERE i.batch_id = ? AND "+s.itemScope(ctx)+
			" GROUP BY a ORDER BY count(*) DESC, sum(i.size) DESC LIMIT ?", out[i].ID, receiptSenders)
		if err != nil {
			return nil, err
		}
		for _, a := range sr.Values {
			out[i].Senders = append(out[i].Senders, store.Str(a[0]))
		}
	}
	return out, nil
}

// UndoCleanup takes back batch id of the cleanup record, or its messages
// ids (none: all): a delete's permanent delete still waiting is cancelled
// and the mail goes back to its folder; a triage change is reversed. Mail
// the user changed since is left as it is (Changed). Anyone may undo; the
// mcp role only mail in its access scope.
func (s *Service) UndoCleanup(ctx context.Context, id int64, ids []int64) (UndoReceipt, error) {
	b, err := s.CleanupRecord(ctx, id)
	if err != nil {
		return UndoReceipt{}, err
	}
	want := map[int64]bool{}
	for _, m := range ids {
		want[m] = true
	}
	var r UndoReceipt
	var items []CleanupEntry
	for _, it := range b.Items {
		if len(ids) > 0 && !want[it.MessageID] || it.State == "undone" {
			continue
		}
		switch it.State {
		case "deleted":
			r.Gone++
		case "kept":
			r.Changed++
		default:
			items = append(items, it)
		}
	}
	if len(items) == 0 {
		return r, nil
	}
	s.editMu.Lock()
	defer s.editMu.Unlock()
	after := map[int64][2]string{} // message -> after folder, after flags
	ar, err := s.db.Query(ctx, "SELECT message_id, after_folder_id, after_flags, flags FROM cleanup_items WHERE batch_id = ?", id)
	if err != nil {
		return r, err
	}
	before := map[int64]string{}
	for _, v := range ar.Values {
		after[store.Int(v[0])] = [2]string{strconv.FormatInt(store.Int(v[1]), 10), store.Str(v[2])}
		before[store.Int(v[0])] = store.Str(v[3])
	}
	byAcc := map[int64][]CleanupEntry{}
	for _, it := range items {
		byAcc[it.AccountID] = append(byAcc[it.AccountID], it)
	}
	var errs []error
	for acc, its := range byAcc {
		n, changed, err := s.undoAccount(ctx, b, acc, its, after, before)
		r.Restored, r.Changed = r.Restored+n, r.Changed+changed
		if err != nil {
			errs = append(errs, err)
		}
	}
	s.bus.Publish(events.Event{Type: events.CleanupChanged})
	return r, errors.Join(errs...)
}

func (s *Service) undoAccount(ctx context.Context, b CleanupBatch, acc int64, its []CleanupEntry, after map[int64][2]string, before map[int64]string) (restored, changed int, err error) {
	ids := make([]int64, len(its))
	orig := map[int64]int64{}
	for i, it := range its {
		ids[i], orig[it.MessageID] = it.MessageID, it.FolderID
	}
	_, ts, err := s.targets(ctx, ids)
	if err != nil {
		return 0, 0, err
	}
	var stmts []sqlite.Statement
	var done []target
	undone := func(m target) {
		done = append(done, m)
		stmts = append(stmts, sqlite.Statement{SQL: "UPDATE cleanup_items SET undone = 1 WHERE batch_id = ? AND message_id = ?", Args: []any{b.ID, m.id}})
	}
	now := s.clk().Now()
	switch b.Action {
	case CleanupDelete, CleanupTrash, CleanupArchive, CleanupSpam:
		for _, m := range ts {
			at, _ := strconv.ParseInt(after[m.id][0], 10, 64)
			to := orig[m.id]
			in := func(f int64) bool { return slices.ContainsFunc(m.in, func(l shownAt) bool { return l.folder == f }) }
			if at == 0 && in(to) || at != 0 && !in(at) { // at 0: archived out of every shown folder
				changed++ // moved since
				continue
			}
			if b.Action == CleanupDelete {
				stmts = append(stmts, mailsync.CancelPurges(m.id))
			}
			if b.Action == CleanupArchive && to != 0 && to != at { // Gmail's archive takes back a label, not a move
				ws, err := s.archiveUndoWrites(ctx, acc, []target{m}, at, to)
				if err != nil {
					return 0, 0, err
				}
				stmts = append(stmts, ws...)
			} else if to != 0 && to != at {
				binned, err := s.binned(ctx, acc, to)
				if err != nil {
					return 0, 0, err
				}
				_, moves := moveWrites(acc, []target{m}, at, to, binned, now)
				stmts = append(stmts, moves...)
			}
			undone(m)
		}
	case CleanupRead, CleanupUnread, CleanupStar:
		flag := map[string]string{CleanupRead: `\Seen`, CleanupUnread: `\Seen`, CleanupStar: `\Flagged`}[b.Action]
		var add, remove []int64
		for _, m := range ts {
			had, has, set := hasFlag(before[m.id], flag), hasFlag(m.flags, flag), hasFlag(after[m.id][1], flag)
			if has != set {
				changed++ // changed since
				continue
			}
			if had != has {
				if had {
					add = append(add, m.id)
				} else {
					remove = append(remove, m.id)
				}
			}
			undone(m)
		}
		for _, set := range []struct {
			ids []int64
			add bool
		}{{add, true}, {remove, false}} {
			if len(set.ids) == 0 {
				continue
			}
			of := slices.DeleteFunc(slices.Clone(ts), func(m target) bool { return !slices.Contains(set.ids, m.id) })
			var fs []sqlite.Statement
			if set.add {
				fs, err = flagWrites(acc, of, []string{flag}, nil)
			} else {
				fs, err = flagWrites(acc, of, nil, []string{flag})
			}
			if err != nil {
				return 0, 0, err
			}
			stmts = append(stmts, fs...)
		}
	default:
		return 0, 0, fmt.Errorf("cannot undo %q", b.Action)
	}
	if len(done) == 0 {
		return 0, changed, nil
	}
	if err := s.apply(ctx, acc, done, stmts); err != nil {
		return 0, changed, err
	}
	return len(done), changed, nil
}

// FinalizeDelete deletes batch id's held mail for good now: 立即释放, the
// user's alone (uiOnly). AI cannot end a hold early.
func (s *Service) FinalizeDelete(ctx context.Context, id int64) error {
	b, err := s.CleanupRecord(ctx, id)
	if err != nil {
		return err
	}
	if b.Action != CleanupDelete {
		return fmt.Errorf("batch %d deletes nothing", id)
	}
	now := s.clk().Now()
	res, err := s.db.Execute(ctx, `UPDATE ops SET payload = json_set(payload, '$.due_at', ?) WHERE kind = 'purge' AND state = 'pending'
		AND message_id IN (SELECT message_id FROM cleanup_items WHERE batch_id = ? AND NOT undone)`, now.UnixMilli(), id)
	if err != nil {
		return err
	}
	if _, err := s.db.Execute(ctx, "UPDATE cleanup_batches SET due_at = ? WHERE id = ?", now.Unix(), id); err != nil {
		return err
	}
	if res.Changes > 0 {
		accs := map[int64]bool{}
		for _, it := range b.Items {
			accs[it.AccountID] = true
		}
		for acc := range accs {
			s.wakeForOps(ctx, acc, now)
			s.wakeWorker(acc)
		}
		s.sweepLocalHolds() // a local archive's has no worker
	}
	s.bus.Publish(events.Event{Type: events.CleanupChanged})
	return nil
}

// trashable is ids less protected mail, for a Wit move to Trash or Junk:
// where Trash's purge would delete them for good, the setting and mail's
// protection hold as for DeleteMail (ADR 0071), but for recent mail.
func (s *Service) trashable(ctx context.Context, ids []int64) ([]int64, map[string]int, error) {
	level, err := s.aiDelete(ctx, CleanupWit)
	if err != nil {
		return nil, nil, err
	}
	if level == AIDeleteOff {
		return nil, nil, ErrAIDeleteOff
	}
	cs, err := s.pickMail(ctx, ids, nil)
	if err != nil {
		return nil, nil, err
	}
	if err := s.protect(ctx, cs); err != nil {
		return nil, nil, err
	}
	var keep []int64
	skipped := map[string]int{}
	for _, c := range cs {
		if c.protected != "" && c.protected != ProtectRecent { // today's spam is recent
			skipped[c.protected]++
			continue
		}
		keep = append(keep, c.id)
	}
	return keep, skipped, nil
}

// triage applies a Wit triage change (CleanupTrash … CleanupStar) to the
// messages and records it as a cleanup batch UndoCleanup reverses: each
// message's folder and flags before and after.
func (s *Service) triage(ctx context.Context, action, reason string, ids []int64, change func() error) (int64, error) {
	before, err := s.triageState(ctx, ids)
	if err != nil {
		return 0, err
	}
	if err := change(); err != nil {
		return 0, err
	}
	after, err := s.triageState(ctx, ids)
	if err != nil {
		return 0, err
	}
	source, client := cleanupSource(ctx)
	res, err := s.db.Execute(ctx, "INSERT INTO cleanup_batches(source, client, action, reason, created_at) VALUES (?, ?, ?, ?, ?)",
		source, client, action, reason, s.clk().Now().Unix())
	if err != nil {
		return 0, err
	}
	var stmts []sqlite.Statement
	for _, b := range before {
		a := after[b.id]
		stmts = append(stmts, sqlite.Statement{SQL: `INSERT INTO cleanup_items(batch_id, message_id, account_id, from_addr, subject, date, size, folder_id, flags, after_folder_id, after_flags)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, Args: []any{res.LastInsertID, b.id, b.account, b.from, b.subject, b.date, b.size, b.folder, b.flags, a.folder, a.flags}})
	}
	if _, err := s.db.Transaction(ctx, stmts); err != nil {
		return 0, err
	}
	s.bus.Publish(events.Event{Type: events.CleanupChanged})
	return res.LastInsertID, nil
}

type triageRow struct {
	id, account, date, size, folder int64
	from, subject, flags            string
}

// triageState reads the messages as triage records them, by id. A message
// moved to a folder that hides it (Gmail's archive, an inbox-only account's)
// keeps its folder 0.
func (s *Service) triageState(ctx context.Context, ids []int64) (map[int64]triageRow, error) {
	out := map[int64]triageRow{}
	if len(ids) == 0 {
		return out, nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	r, err := s.db.Query(ctx, "SELECT m.id, m.account_id, m.date, m.size, coalesce("+shownFolder+", 0), m.from_addr, m.subject, m.flags FROM messages m WHERE m.id IN ("+placeholders(len(ids))+")", args...)
	if err != nil {
		return nil, err
	}
	for _, v := range r.Values {
		out[store.Int(v[0])] = triageRow{id: store.Int(v[0]), account: store.Int(v[1]), date: store.Int(v[2]), size: store.Int(v[3]), folder: store.Int(v[4]),
			from: store.Str(v[5]), subject: store.Str(v[6]), flags: store.Str(v[7])}
	}
	return out, nil
}

// armLocalHolds makes sweepLocalHolds run at due, unless it runs sooner.
func (s *Service) armLocalHolds(due time.Time) {
	s.localHoldMu.Lock()
	defer s.localHoldMu.Unlock()
	if s.localHoldStop != nil && !s.localHoldAt.After(due) {
		return
	}
	if s.localHoldStop != nil {
		s.localHoldStop()
	}
	s.localHoldAt, s.localHoldStop = due, s.clk().AfterFunc(due.Sub(s.clk().Now()), s.sweepLocalHolds)
}

// sweepLocalHolds deletes local archives' held mail whose hold has ended
// (ADR 0071), as their emptied Trash is deleted (ADR 0036), and arms itself
// for the next hold to end.
func (s *Service) sweepLocalHolds() {
	ctx := context.Background()
	s.localHoldMu.Lock()
	if s.localHoldStop != nil {
		s.localHoldStop()
	}
	s.localHoldStop = nil
	s.localHoldMu.Unlock()
	s.editMu.Lock() // an undo cancels a purge under it; before the account lock, as DeleteForever takes them
	defer s.editMu.Unlock()
	now := s.clk().Now()
	r, err := s.db.Query(ctx, `SELECT o.account_id, o.message_id, json_extract(o.payload, '$.due_at') FROM ops o JOIN accounts a ON a.id = o.account_id
		WHERE a.kind = ? AND o.kind = 'purge' AND o.state = 'pending' AND o.message_id IS NOT NULL`, KindLocalArchive)
	if err != nil {
		slog.Warn("local holds", "err", err)
		return
	}
	due := map[int64][]target{}
	var next time.Time
	for _, v := range r.Values {
		at := time.UnixMilli(store.Int(v[2]))
		if at.After(now) {
			if next.IsZero() || at.Before(next) {
				next = at
			}
			continue
		}
		acc := store.Int(v[0])
		due[acc] = append(due[acc], target{id: store.Int(v[1])})
	}
	for acc, ts := range due {
		// The mail first: its purge, left without a message, goes after. A
		// failure keeps both, held, for the next sweep.
		err := s.deleteLocal(ctx, acc, ts)
		if err == nil {
			_, err = s.db.Execute(ctx, "DELETE FROM ops WHERE account_id = ? AND kind = 'purge' AND message_id IS NULL", acc)
		}
		if err != nil {
			slog.Warn("local holds", "account", acc, "err", err)
			if retry := now.Add(time.Minute); next.IsZero() || retry.Before(next) {
				next = retry
			}
		}
	}
	if len(due) > 0 {
		s.bus.Publish(events.Event{Type: events.CleanupChanged})
	}
	if !next.IsZero() {
		s.armLocalHolds(next)
	}
}
