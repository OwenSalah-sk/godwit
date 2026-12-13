package core

// Mail from a SimpleLogin alias (docs/adr/0053-simplelogin.md). The draft
// shows what the user means: From the alias, To the people it is for. What
// leaves is what SimpleLogin needs: From the account's own address (one of
// the alias's mailboxes), each recipient replaced by its reverse alias.
// SimpleLogin then writes the alias in From and the real recipients in
// To and Cc. A recipient with no reverse alias is never sent to as it is:
// it would get the mail from the mailbox's own address.

import (
	"context"
	"fmt"
	netmail "net/mail"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/store"
)

// simpleLoginDraft sets d.SimpleLoginAlias and, for a draft sent from an
// alias, d.From to the alias (its name, else the account's), as GetDraft
// returns it.
func (s *Service) simpleLoginDraft(ctx context.Context, d *Draft) error {
	rows, err := s.db.Query(ctx, `SELECT sd.alias, COALESCE(NULLIF(sa.name, ''), a.name, '')
		FROM simplelogin_drafts sd JOIN drafts d ON d.id = sd.draft_id LEFT JOIN accounts a ON a.id = d.account_id
		LEFT JOIN simplelogin_aliases sa ON sa.email = sd.alias WHERE sd.draft_id = ?`, d.ID)
	if err != nil || len(rows.Values) == 0 {
		return err
	}
	d.SimpleLoginAlias = store.Str(rows.Values[0][0])
	d.From = (&netmail.Address{Name: store.Str(rows.Values[0][1]), Address: d.SimpleLoginAlias}).String()
	return nil
}

// SetDraftSimpleLoginAlias sends the draft from the cached alias aliasID (0:
// from its account again, as SetDraftFrom set it). The draft's account must
// be one whose address is a mailbox of the alias (ErrSimpleLoginMailbox):
// mail from an alias leaves through that mailbox. Nothing is asked of
// SimpleLogin until the draft is sent. The revision grows by one; revision
// must be the stored one (ErrStaleDraft).
func (s *Service) SetDraftSimpleLoginAlias(ctx context.Context, draftID, aliasID, revision int64) (Draft, error) {
	if err := s.auditMCPDraft(ctx, "SetDraftSimpleLoginAlias", draftID, s.draftFound(ctx), draftID); err != nil {
		return Draft{}, err
	}
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return Draft{}, err
	}
	defer end()
	return s.setDraftSimpleLoginAlias(ctx, draftID, aliasID, revision)
}

// SetDraftFromSimpleLoginAlias sends the draft from the cached alias
// aliasID through accountID, as the From menu picks an alias (ADR 0053):
// a draft on another account, or sent as one of its 发件身份, first moves
// to accountID's own address as SetDraftFrom(accountID, 0) does, and the
// move and the alias are one write. Either both are stored or neither is:
// the draft is never left on the new account's own address with no alias
// (#1080). The account's address must be a mailbox of the alias
// (ErrSimpleLoginMailbox). The revision grows by one; revision must be
// the stored one (ErrStaleDraft).
func (s *Service) SetDraftFromSimpleLoginAlias(ctx context.Context, draftID, accountID, aliasID, revision int64) (Draft, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return Draft{}, err
	}
	defer end()
	alias, err := s.enabledSimpleLoginAlias(ctx, aliasID)
	if err != nil {
		return Draft{}, err
	}
	acc, err := s.account(ctx, accountID)
	if err != nil {
		return Draft{}, err
	}
	if !alias.hasMailbox(acc.Email) {
		return Draft{}, ErrSimpleLoginMailbox
	}
	d, err := s.GetDraft(ctx, draftID)
	if err != nil {
		return Draft{}, err
	}
	if d.Revision != revision {
		return Draft{}, ErrStaleDraft
	}
	if d.AccountID == accountID && d.IdentityID == 0 { // already there: its signature stays
		return s.setDraftSimpleLoginAlias(ctx, draftID, aliasID, revision)
	}
	return s.moveDraft(ctx, draftID, accountID, 0, alias.Email, revision)
}

// enabledSimpleLoginAlias is the cached alias id, with the integration on
// (ErrSimpleLoginOff).
func (s *Service) enabledSimpleLoginAlias(ctx context.Context, id int64) (SimpleLoginAlias, error) {
	r, err := s.simpleLoginRow(ctx)
	if err != nil {
		return SimpleLoginAlias{}, err
	}
	if !r.Enabled {
		return SimpleLoginAlias{}, ErrSimpleLoginOff
	}
	return s.simpleLoginAlias(ctx, "id = ?", id)
}

// setDraftSimpleLoginAlias is SetDraftSimpleLoginAlias, unaudited, in a call begun.
func (s *Service) setDraftSimpleLoginAlias(ctx context.Context, draftID, aliasID, revision int64) (Draft, error) {
	var alias SimpleLoginAlias
	if aliasID != 0 {
		var err error
		if alias, err = s.enabledSimpleLoginAlias(ctx, aliasID); err != nil {
			return Draft{}, err
		}
	}
	s.editMu.Lock()
	defer s.editMu.Unlock()
	d, err := s.GetDraft(ctx, draftID)
	if err != nil {
		return Draft{}, err
	}
	if err := s.checkWritable(ctx, draftID); err != nil {
		return Draft{}, err
	}
	if d.Revision != revision {
		return Draft{}, ErrStaleDraft
	}
	bind := sqlite.Statement{SQL: "DELETE FROM simplelogin_drafts WHERE draft_id = ?", Args: []any{draftID}}
	if aliasID != 0 {
		acc, err := s.account(ctx, d.AccountID)
		if err != nil {
			return Draft{}, err
		}
		if !alias.hasMailbox(acc.Email) {
			return Draft{}, ErrSimpleLoginMailbox
		}
		bind = sqlite.Statement{SQL: "INSERT OR REPLACE INTO simplelogin_drafts(draft_id, alias) VALUES (?, ?)", Args: []any{draftID, alias.Email}}
	}
	res, err := s.db.Transaction(ctx, []sqlite.Statement{{
		SQL: `UPDATE drafts SET updated_at = ?, revision = revision + 1, from_program = MAX(from_program, ?)
			WHERE id = ? AND revision = ?`,
		Args: []any{time.Now().Unix(), fromProgram(ctx), draftID, revision},
	}, bind, { // an alias ends a reply through an Apple relay alias (ADR 0058)
		SQL:  "DELETE FROM apple_relay_drafts WHERE draft_id = ? AND ? != 0 AND EXISTS (SELECT 1 FROM drafts WHERE id = ? AND revision = ?)",
		Args: []any{draftID, aliasID, draftID, revision + 1},
	}})
	if err != nil {
		return Draft{}, err
	}
	if res[0].Changes == 0 {
		return Draft{}, fmt.Errorf("draft %d changed or was deleted meanwhile", draftID)
	}
	s.programChanged(ctx, nil)
	return s.GetDraft(ctx, draftID)
}

// adoptSimpleLoginReply sends a new reply or forward from the alias the
// mail it answers came through: SimpleLogin forwarded it (and Godwit
// believes so), or, for a reply, its recipients are reverse aliases of one
// alias (a follow-up to mail sent from one). The alias itself leaves the
// recipients: it is the user. With the integration off, or no such alias,
// the draft stays as it is.
func (s *Service) adoptSimpleLoginReply(ctx context.Context, draftID, sourceID int64) error {
	r, err := s.simpleLoginRow(ctx)
	if err != nil || !r.Enabled {
		return err
	}
	f, err := s.simpleLoginForward(ctx, sourceID)
	if err != nil {
		return err
	}
	d, err := s.GetDraft(ctx, draftID)
	if err != nil {
		return err
	}
	alias := ""
	if f.Trusted {
		alias = f.Alias
	} else if d.Mode == "forward" {
		return nil // a forward goes to new people: only the forward's own alias carries over
	} else if alias, err = s.simpleLoginAliasOfReverse(ctx, append(append([]string{}, d.To...), d.Cc...)); err != nil {
		return err
	}
	if alias == "" {
		return nil
	}
	drop := func(l []string) []string {
		out := []string{}
		for _, a := range l {
			if mail.AddrKey(a) != alias {
				out = append(out, a)
			}
		}
		return out
	}
	_, err = s.db.Transaction(ctx, []sqlite.Statement{
		{SQL: "INSERT OR REPLACE INTO simplelogin_drafts(draft_id, alias) VALUES (?, ?)", Args: []any{draftID, alias}},
		{SQL: "UPDATE drafts SET to_addrs = ?, cc_addrs = ? WHERE id = ?", Args: []any{encodeList(drop(d.To)), encodeList(drop(d.Cc)), draftID}},
	})
	return err
}

// simpleLoginAliasOfReverse is the one alias the addresses among addrs that
// are known reverse aliases belong to; "" when none is, or they belong to
// several.
func (s *Service) simpleLoginAliasOfReverse(ctx context.Context, addrs []string) (string, error) {
	domains, err := s.simpleLoginDomains(ctx)
	if err != nil {
		return "", err
	}
	var keys []any
	for _, a := range addrs {
		if k := mail.AddrKey(a); domains[addrDomain(k)] {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return "", nil
	}
	in := strings.Repeat("?, ", len(keys)-1) + "?"
	rows, err := s.db.Query(ctx, `SELECT a.email FROM simplelogin_contacts c JOIN simplelogin_aliases a ON a.id = c.alias_id
		WHERE c.reverse_alias_address IN (`+in+`)
		UNION SELECT f.alias FROM simplelogin_mail f JOIN simplelogin_aliases a ON a.email = f.alias WHERE f.reverse_alias IN (`+in+`) AND NOT `+slAuthFailed("f"),
		append(append([]any{}, keys...), keys...)...)
	if err != nil || len(rows.Values) != 1 {
		return "", err
	}
	return store.Str(rows.Values[0][0]), nil
}

// simpleLoginPlan is how a draft from an alias is sent: through acc, each
// recipient (by AddrKey) to the address in to; missing are the recipients
// with no reverse alias yet.
type simpleLoginPlan struct {
	alias   SimpleLoginAlias
	acc     Account
	to      map[string]string
	missing []*netmail.Address
}

// planSimpleLogin is the plan for d, a draft from an alias (expanded: the
// addresses are the ones sent to). It reads only stored data.
func (s *Service) planSimpleLogin(ctx context.Context, d Draft) (*simpleLoginPlan, error) {
	r, err := s.simpleLoginRow(ctx)
	if err != nil {
		return nil, err
	}
	if !r.Enabled {
		return nil, ErrSimpleLoginOff
	}
	alias, err := s.simpleLoginAlias(ctx, "email = ?", d.SimpleLoginAlias)
	if err != nil {
		return nil, err
	}
	acc, err := s.account(ctx, d.AccountID)
	if err != nil {
		return nil, err
	}
	if !alias.hasMailbox(acc.Email) {
		return nil, ErrSimpleLoginMailbox
	}
	p := &simpleLoginPlan{alias: alias, acc: acc, to: map[string]string{}}
	rows, err := s.db.Query(ctx, "SELECT contact, name, reverse_alias_address FROM simplelogin_contacts WHERE alias_id = ?", alias.ID)
	if err != nil {
		return nil, err
	}
	contacts := map[string]string{}
	reverse := map[string]bool{}
	for _, c := range rows.Values {
		contacts[store.Str(c[0])] = mail.FormatAddress(store.Str(c[1]), store.Str(c[2]))
		reverse[store.Str(c[2])] = true
	}
	var known map[string]bool // reverse aliases of the alias seen in mail it forwarded, read once if needed
	missing := map[string]bool{}
	for _, l := range [][]string{d.To, d.Cc, d.Bcc} {
		for _, raw := range l {
			a, err := netmail.ParseAddress(raw)
			if err != nil {
				return nil, fmt.Errorf("invalid address %q", raw)
			}
			k := strings.ToLower(a.Address)
			if _, done := p.to[k]; done || k == alias.Email {
				continue
			}
			if reverse[k] {
				p.to[k] = raw
				continue
			}
			if c, ok := contacts[k]; ok {
				p.to[k] = c
				continue
			}
			if known == nil {
				if known, err = s.simpleLoginReverseSeen(ctx, alias.Email); err != nil {
					return nil, err
				}
			}
			if known[k] {
				p.to[k] = raw
				continue
			}
			if !missing[k] {
				missing[k] = true
				p.missing = append(p.missing, a)
			}
		}
	}
	return p, nil
}

// simpleLoginReverseSeen are the reverse aliases of alias that mail it
// forwarded names: SimpleLogin rewrites every address in a forwarded mail's
// From, Reply-To, To and Cc but the alias into a reverse alias of the alias,
// at the domain of its From. Only mail whose From is at a domain the user's
// SimpleLogin uses counts.
func (s *Service) simpleLoginReverseSeen(ctx context.Context, alias string) (map[string]bool, error) {
	domains, err := s.simpleLoginDomains(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query(ctx, `SELECT m.from_addr, m.reply_to, m.to_addrs, m.cc_addrs FROM simplelogin_mail f
		JOIN messages m ON m.id = f.message_id WHERE f.alias = ? AND NOT `+slAuthFailed("f"), alias)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, r := range rows.Values {
		d := addrDomain(store.Str(r[0]))
		if !domains[d] {
			continue
		}
		for _, a := range append(append([]string{store.Str(r[0]), store.Str(r[1])}, jsonList(store.Str(r[2]))...), jsonList(store.Str(r[3]))...) {
			if k := mail.AddrKey(a); k != alias && addrDomain(k) == d {
				out[k] = true
			}
		}
	}
	return out, nil
}

// prepareSimpleLoginSend makes the SimpleLogin contacts a draft from an
// alias still needs, before the send takes its locks: the only network a
// send from an alias adds, to the integration's host. A draft from no alias
// needs nothing. A draft no longer at revision rev (any, if rev < 0) is
// errSendChanged before anything reaches SimpleLogin: a stale send never
// hands it the recipients of a later revision. enqueue checks the revision
// again under its locks, for an edit made while the contacts were made.
func (s *Service) prepareSimpleLoginSend(ctx context.Context, draftID, rev int64) error {
	d, err := s.GetDraft(ctx, draftID)
	if err != nil {
		return err
	}
	if rev >= 0 && d.Revision != rev {
		return errSendChanged
	}
	if d.SimpleLoginAlias == "" {
		return nil
	}
	if err := s.expandDraft(ctx, &d); err != nil {
		return err
	}
	p, err := s.planSimpleLogin(ctx, d)
	if err != nil {
		return err
	}
	if len(p.missing) > 0 {
		// Its recipients' names and addresses go to SimpleLogin: audited
		// first, like every Local API call that reaches it (Send, or an mcp
		// client's RequestMCPSend), and not sent if the row cannot be written.
		r, err := s.simpleLoginRow(ctx)
		if err != nil {
			return err
		}
		if err := s.auditAPI(ctx, "SimpleLoginContacts", draftID, simpleLoginHost(r.BaseURL)); err != nil {
			return err
		}
	}
	for _, a := range p.missing {
		if _, err := s.createSimpleLoginContact(ctx, p.alias, a); err != nil {
			return fmt.Errorf("%w: %s: %w", ErrSimpleLoginRecipient, a.Address, err)
		}
	}
	return nil
}

// simpleLoginOutgoing turns d, an expanded draft from an alias, into what
// leaves: From the account's own address, every recipient its reverse
// alias, the alias itself dropped. Reply-To and the read receipt go, as
// SimpleLogin strips them from relayed mail. A recipient with no known
// reverse alias is ErrSimpleLoginRecipient: nothing is sent. A draft from
// no alias is left as it is. The statement it returns records, with the
// outbox item, that the alias was used to send (the From menu lists the
// aliases used last).
func (s *Service) simpleLoginOutgoing(ctx context.Context, d *Draft) ([]sqlite.Statement, error) {
	if d.SimpleLoginAlias == "" {
		return nil, nil
	}
	p, err := s.planSimpleLogin(ctx, *d)
	if err != nil {
		return nil, err
	}
	if len(p.missing) > 0 {
		return nil, fmt.Errorf("%w: %s", ErrSimpleLoginRecipient, p.missing[0].Address)
	}
	conv := func(l []string) []string {
		var out []string
		for _, raw := range l {
			if to, ok := p.to[mail.AddrKey(raw)]; ok && !containsAddr(out, to) {
				out = append(out, to)
			}
		}
		return out
	}
	d.To, d.Cc, d.Bcc = conv(d.To), conv(d.Cc), conv(d.Bcc)
	d.From = fromHeader(p.acc.Name, p.acc.Email, "", "")
	d.ReplyTo = ""
	return []sqlite.Statement{{SQL: `INSERT INTO simplelogin_sent(alias, at) VALUES (?, ?)
		ON CONFLICT(alias) DO UPDATE SET at = excluded.at`, Args: []any{p.alias.Email, s.clk().Now().Unix()}}}, nil
}

func containsAddr(l []string, a string) bool {
	k := mail.AddrKey(a)
	for _, x := range l {
		if mail.AddrKey(x) == k {
			return true
		}
	}
	return false
}
