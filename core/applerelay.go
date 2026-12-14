package core

// Apple's private email relay (docs/adr/0058-apple-private-relay.md): mail
// that "Sign in with Apple" addresses and iCloud's "Hide My Email" aliases
// forward to an account. Godwit believes a forward only when the account's
// server found Apple's signature on it (apple_relay_mail.verified), shows
// it as the real sender "via" the alias, lists it in a mailbox of the
// account as SimpleLogin's mail is (ADR 0053), and sends replies through the
// alias: from the account's own address, the one the alias forwards to, to
// Apple's relay addresses only. Apple relays nothing else, so no new mail
// is ever sent "from" an alias. Nothing here reaches the network.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	netmail "net/mail"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/store"
)

var (
	// ErrAppleRelayAccount refuses mail to an Apple relay address from an
	// account (or identity) that is not the address its alias forwards to:
	// Apple drops it.
	ErrAppleRelayAccount = errors.New("an Apple relay address only takes mail from the address its alias forwards to")
	// ErrAppleRelayRecipient refuses a reply through an Apple relay alias to
	// an address that is not Apple's relay: it would get the account's own
	// address.
	ErrAppleRelayRecipient = errors.New("a reply through an Apple relay alias can only go to Apple relay addresses")
)

// appleRelayFirst is how long after start the backfill of older mail waits.
var appleRelayFirst = 90 * time.Second

// AppleRelayState is how Godwit shows the mail Apple's relay forwarded.
type AppleRelayState struct {
	// Mailbox is how the sidebar shows it: MailboxAlso (the default),
	// MailboxOnly or MailboxOff (SetAppleRelayMailbox).
	Mailbox string
}

// AppleRelayForward is what Godwit knows of a mail Apple's relay forwarded.
type AppleRelayForward struct {
	MessageID int64
	AccountID int64
	// Relay is the relay address it came from (lower case): replies go there.
	Relay string
	// Alias is the user's relay alias it was sent to (lower case), "" when
	// the mail names none.
	Alias string
	// SenderName and SenderEmail are the real sender the relay address
	// spells out, with the display name the sender wrote.
	SenderName, SenderEmail string
	// Verified: the account's server found Apple's signature. Unverified,
	// the mail is shown and answered as any other.
	Verified bool
}

// AppleRelayBox is a row of the Apple relay mailbox in the sidebar: an
// account's whole mailbox (Alias "") or one alias of it that has mail in
// the inbox, with the unread mail of its conversations there.
type AppleRelayBox struct {
	AccountID int64
	Alias     string
	Unread    int
}

// appleRelayRow is the settings row (key 'apple_relay').
type appleRelayRow struct {
	Mailbox string // "" is MailboxAlso
}

func (r appleRelayRow) mailbox() string { return cmp.Or(r.Mailbox, MailboxAlso) }

func (s *Service) appleRelayRow(ctx context.Context) (appleRelayRow, error) {
	var r appleRelayRow
	rows, err := s.db.Query(ctx, "SELECT value FROM settings WHERE key = 'apple_relay'")
	if err != nil || len(rows.Values) == 0 {
		return r, err
	}
	if err := json.Unmarshal([]byte(store.Str(rows.Values[0][0])), &r); err != nil {
		return r, fmt.Errorf("apple relay settings: %w", err)
	}
	return r, nil
}

// AppleRelay is how Godwit shows the mail Apple's relay forwarded.
func (s *Service) AppleRelay(ctx context.Context) (AppleRelayState, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return AppleRelayState{}, err
	}
	defer end()
	r, err := s.appleRelayRow(ctx)
	return AppleRelayState{Mailbox: r.mailbox()}, err
}

// SetAppleRelayMailbox sets how the Apple relay mailbox shows: MailboxAlso
// (the default, "" too), MailboxOnly (as for an identity's mailbox) or
// MailboxOff. It reaches no server.
func (s *Service) SetAppleRelayMailbox(ctx context.Context, mode string) (AppleRelayState, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return AppleRelayState{}, err
	}
	defer end()
	m := MailboxAlso
	if strings.TrimSpace(mode) != "" {
		if m, err = cleanMailbox(mode); err != nil {
			return AppleRelayState{}, fmt.Errorf("apple relay mailbox %q is not off, also or only", mode)
		}
	}
	b, _ := json.Marshal(appleRelayRow{Mailbox: m})
	if err := s.exec(ctx, sqlite.Statement{SQL: `INSERT INTO settings(key, value) VALUES ('apple_relay', ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, Args: []any{string(b)}}); err != nil {
		return AppleRelayState{}, err
	}
	s.publishSimpleLogin() // the same reload: which mail the inboxes and the relay mailboxes show
	return AppleRelayState{Mailbox: m}, nil
}

// appleRelayMode is the mailbox mode the list and count queries use.
func (s *Service) appleRelayMode(ctx context.Context) (string, error) {
	r, err := s.appleRelayRow(ctx)
	return r.mailbox(), err
}

// GetAppleRelayForward returns what Godwit knows of the message as mail
// Apple's relay forwarded; Relay is "" for other mail. It reads only stored
// data.
func (s *Service) GetAppleRelayForward(ctx context.Context, messageID int64) (AppleRelayForward, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return AppleRelayForward{}, err
	}
	defer end()
	if messageID, err = s.resolveID(ctx, messageID); err != nil {
		return AppleRelayForward{}, err
	}
	return s.appleRelayForward(ctx, messageID)
}

func (s *Service) appleRelayForward(ctx context.Context, messageID int64) (AppleRelayForward, error) {
	rows, err := s.db.Query(ctx, `SELECT r.relay, r.alias, r.sender_name, r.sender_email, r.verified, m.account_id
		FROM apple_relay_mail r JOIN messages m ON m.id = r.message_id WHERE r.message_id = ?`, messageID)
	if err != nil || len(rows.Values) == 0 {
		return AppleRelayForward{}, err
	}
	r := rows.Values[0]
	return AppleRelayForward{MessageID: messageID, Relay: store.Str(r[0]), Alias: store.Str(r[1]), SenderName: store.Str(r[2]),
		SenderEmail: store.Str(r[3]), Verified: store.Int(r[4]) != 0, AccountID: store.Int(r[5])}, nil
}

// startAppleRelay records, a while after start, the relayed mail synced
// before Godwit knew Apple's relay (appleRelayBackfill). New mail is
// recorded as it is imported.
func (s *Service) startAppleRelay() {
	ctx, end, err := s.begin(context.Background(), 0)
	if err != nil {
		return
	}
	go func() {
		defer end()
		t := time.NewTimer(appleRelayFirst)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if err := s.appleRelayBackfill(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("apple relay: backfill failed", "err", err)
		}
	}()
}

// appleRelayBackfill records the mail from Apple's relay domain that has
// no row yet, found through the full-text index of senders, and decides
// again the rows not verified whose authentication results have arrived
// since. Both read the stored headers only.
func (s *Service) appleRelayBackfill(ctx context.Context) error {
	q := `"@` + mail.AppleRelayDomain + `"`
	found, err := s.db.Query(ctx, `SELECT m.id, m.from_addr, m.to_addrs, m.cc_addrs, COALESCE(m.auth_results, '') FROM messages m
		WHERE m.id IN (SELECT rowid FROM messages_fts WHERE messages_fts MATCH ?)
		AND NOT EXISTS (SELECT 1 FROM apple_relay_mail r WHERE r.message_id = m.id AND r.verified != 0)`, "from_addr : "+q)
	if err != nil {
		return err
	}
	var stmts []sqlite.Statement
	for _, m := range found.Values {
		from := store.Str(m[1])
		sender := mail.AppleRelaySender(from)
		if sender == "" {
			continue
		}
		name := ""
		if a, err := netmail.ParseAddress(from); err == nil {
			name = strings.TrimSpace(a.Name)
		}
		stmts = append(stmts, sqlite.Statement{SQL: `INSERT OR REPLACE INTO apple_relay_mail(message_id, relay, alias, sender_name, sender_email, verified)
			VALUES (?, ?, ?, ?, ?, ?)`, Args: []any{store.Int(m[0]), mail.AddrKey(from),
			mail.AppleRelayAlias(from, jsonList(store.Str(m[2])), jsonList(store.Str(m[3]))), name, sender,
			mail.AppleRelayVerified(from, store.Str(m[4]))}})
	}
	changed := len(stmts) > 0
	for len(stmts) > 0 {
		n := min(len(stmts), 500)
		if _, err := s.db.Transaction(ctx, stmts[:n]); err != nil {
			return err
		}
		stmts = stmts[n:]
	}
	if changed {
		s.publishSimpleLogin()
	}
	return nil
}

// AppleRelayView is the view of the Apple relay mailbox of account: the
// account's conversations in the inbox that a verified relayed mail, in the
// inbox too, belongs to; alias ("" all) keeps those of one alias.
func AppleRelayView(account int64, alias string) View {
	v := "applerelay:" + strconv.FormatInt(account, 10)
	if alias != "" {
		v += ":" + strings.ToLower(alias)
	}
	return View{Unified: v}
}

// appleRelayViewOf is the account and alias ("" all) whose Apple relay
// mailbox v is.
func appleRelayViewOf(v View) (int64, string, bool) {
	rest, ok := strings.CutPrefix(v.Unified, "applerelay:")
	if !ok || v.FolderID != 0 || v.LabelID != 0 {
		return 0, "", false
	}
	acc, alias, _ := strings.Cut(rest, ":")
	id, err := strconv.ParseInt(acc, 10, 64)
	return id, alias, err == nil && id > 0
}

// arMatch is the condition that messages alias a is a verified relayed
// mail (through alias, "" any).
func arMatch(a, alias string) (string, []any) {
	r := "r" + a
	cond := "EXISTS (SELECT 1 FROM apple_relay_mail " + r + " WHERE " + r + ".message_id = " + a + ".id AND " + r + ".verified != 0"
	if alias != "" {
		return cond + " AND " + r + ".alias = ?)", []any{alias}
	}
	return cond + ")", nil
}

// arThreads selects the conversations of the Apple relay mailbox (of
// alias, "" any): those with a verified relayed mail shown in inboxes. As
// slThreads, it starts from the table of relayed mail and is read once.
func arThreads(inboxes, alias string) (string, []any) {
	q := "SELECT mb.thread_id FROM apple_relay_mail r JOIN messages mb ON mb.id = r.message_id WHERE r.verified != 0" +
		" AND mb.thread_id IS NOT NULL AND " + mailboxLocation(inboxes)
	if alias != "" {
		return q + " AND r.alias = ?", []any{alias}
	}
	return q, nil
}

// arThread is the condition that the conversation of messages alias m
// belongs to the Apple relay mailbox (of alias), as slThread.
func arThread(inboxes, alias string) (string, []any) {
	self, args := arMatch("m", alias)
	threads, targs := arThreads(inboxes, alias)
	return "(" + self + " OR COALESCE(m.thread_id IN (" + threads + "), 0))", append(args, targs...)
}

// arThreadOf is arThread (any alias) as a correlated test of m's own
// conversation, as slThreadOf for the inbox view.
func arThreadOf(inboxes string) (string, []any) {
	self, args := arMatch("m", "")
	return "(" + self + " OR EXISTS (SELECT 1 FROM messages mb JOIN apple_relay_mail r ON r.message_id = mb.id WHERE mb.thread_id = m.thread_id AND mb.id != m.id AND r.verified != 0" +
		" AND " + mailboxLocation(inboxes) + "))", args
}

// arAliasCol is a column of messages alias m: the alias of its verified
// relayed mail, "" when it names none, NULL for other mail.
const arAliasCol = "(SELECT r.alias FROM apple_relay_mail r WHERE r.message_id = m.id AND r.verified != 0)"

// appleRelayViewCond is the listQuery of the Apple relay mailbox of
// account (AppleRelayView), without notPurgedCond. With the mailbox off it
// matches nothing.
func (s *Service) appleRelayViewCond(ctx context.Context, account int64, alias string) (listQuery, error) {
	mode, err := s.appleRelayMode(ctx)
	if err != nil {
		return listQuery{}, err
	}
	if mode == MailboxOff {
		return listQuery{cond: "0", inThread: "0", threads: "0"}, nil
	}
	inboxes, err := s.inboxFolders(ctx, account)
	if err != nil {
		return listQuery{}, err
	}
	in := idList(inboxes)
	thread, args := arThread(in, alias)
	threads, targs := arThreads(in, alias)
	var inbox int64
	if len(inboxes) == 1 {
		inbox = inboxes[0]
	}
	return listQuery{
		cond: "m.account_id = ? AND " + shownIn(in) + " AND " + thread, args: append([]any{account}, args...),
		threads: "t.account_id = ? AND t.id IN (" + threads + ")", threadArgs: append([]any{account}, targs...),
		inThread: "m.account_id = ? AND " + shownIn(in), inArgs: []any{account},
		inbox: inbox,
	}, nil
}

// AppleRelayMailboxes are the rows of the Apple relay mailbox, by account
// and then alias, each account's whole mailbox first. Only accounts with a
// verified relayed mail in their inbox have rows; none while the mailbox
// is off.
func (s *Service) AppleRelayMailboxes(ctx context.Context) ([]AppleRelayBox, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return nil, err
	}
	defer end()
	mode, err := s.appleRelayMode(ctx)
	if err != nil || mode == MailboxOff {
		return []AppleRelayBox{}, err
	}
	aliases, err := s.db.Query(ctx, `SELECT DISTINCT m.account_id, r.alias FROM apple_relay_mail r JOIN messages m ON m.id = r.message_id
		WHERE r.verified != 0 AND `+inboxCond+" AND "+notPurgedCond+" ORDER BY m.account_id, r.alias")
	if err != nil {
		return nil, err
	}
	out := []AppleRelayBox{}
	var account int64
	var counts mailboxCount
	for _, row := range aliases.Values {
		if id := store.Int(row[0]); id != account {
			account = id
			counts, err = s.mailboxCounts(ctx, account, mailboxRules{apple: mode})
			if err != nil {
				return nil, err
			}
			out = append(out, AppleRelayBox{AccountID: account, Unread: counts.perRelay[""]})
		}
		if alias := store.Str(row[1]); alias != "" {
			out = append(out, AppleRelayBox{AccountID: account, Alias: alias, Unread: counts.perRelay[alias]})
		}
	}
	return out, nil
}

// decorateAppleRelay shows Apple's relayed mail in ms as the people in it:
// a verified relayed mail gets Via (Relay "apple") and its real sender's
// name as FromName (From stays the relay address: replies, blocks and
// avatars keep using it), and the relay addresses in To and Cc (replies
// sent through an alias) become the people they stand for. Mail
// SimpleLogin forwarded keeps its own Via.
func (s *Service) decorateAppleRelay(ctx context.Context, ms []MessageSummary) error {
	var ids []any
	var addrs []string
	for _, m := range ms {
		if mail.IsAppleRelay(m.From) {
			ids = append(ids, m.ID)
		}
		addrs = append(append(addrs, m.To...), m.Cc...)
	}
	via := map[int64]SimpleLoginVia{}
	for len(ids) > 0 {
		n := min(len(ids), 400)
		rows, err := s.db.Query(ctx, "SELECT r.message_id, r.alias, r.sender_name, r.sender_email FROM apple_relay_mail r WHERE r.message_id IN ("+
			placeholders(n)+") AND r.verified != 0", ids[:n]...)
		if err != nil {
			return err
		}
		for _, r := range rows.Values {
			via[store.Int(r[0])] = SimpleLoginVia{Alias: store.Str(r[1]), SenderName: store.Str(r[2]), SenderEmail: store.Str(r[3]), Relay: RelayApple}
		}
		ids = ids[n:]
	}
	people, err := s.appleRelayPeople(ctx, addrs)
	if err != nil {
		return err
	}
	conv := func(l []string) []string {
		var out []string
		for _, a := range l {
			if p, ok := people[mail.AddrKey(a)]; ok {
				a = p.header()
			}
			out = append(out, a)
		}
		return out
	}
	for i := range ms {
		m := &ms[i]
		if v, ok := via[m.ID]; ok && m.Via == nil {
			m.Via = &v
			m.FromName = slPerson{name: v.SenderName, email: v.SenderEmail}.display()
		}
		if len(people) > 0 {
			m.To, m.Cc = conv(m.To), conv(m.Cc)
		}
	}
	return nil
}

// appleRelayPeople are the people the Apple relay addresses among addrs
// stand for, by address (lower case): the senders that verified relayed
// mail from them names.
func (s *Service) appleRelayPeople(ctx context.Context, addrs []string) (map[string]slPerson, error) {
	out := map[string]slPerson{}
	var keys []any
	seen := map[string]bool{}
	for _, a := range addrs {
		if k := mail.AddrKey(a); !seen[k] && mail.IsAppleRelayReverse(k) {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	for len(keys) > 0 {
		n := min(len(keys), 400)
		rows, err := s.db.Query(ctx, "SELECT relay, sender_name, sender_email FROM apple_relay_mail WHERE relay IN ("+placeholders(n)+") AND verified != 0", keys[:n]...)
		if err != nil {
			return nil, err
		}
		for _, r := range rows.Values {
			k := store.Str(r[0])
			have := out[k]
			out[k] = slPerson{name: cmp.Or(have.name, store.Str(r[1])), email: cmp.Or(have.email, store.Str(r[2]))}
		}
		keys = keys[n:]
	}
	return out, nil
}

// RelayApple is SimpleLoginVia.Relay on mail Apple's relay forwarded.
const RelayApple = "apple"

// appleRelayDraft sets d.AppleRelay and d.AppleRelayAlias and, for a reply
// through an alias, d.From to the alias, as GetDraft returns it.
func (s *Service) appleRelayDraft(ctx context.Context, d *Draft) error {
	rows, err := s.db.Query(ctx, `SELECT ad.alias, COALESCE(a.name, '') FROM apple_relay_drafts ad JOIN drafts d ON d.id = ad.draft_id
		LEFT JOIN accounts a ON a.id = d.account_id WHERE ad.draft_id = ?`, d.ID)
	if err != nil || len(rows.Values) == 0 {
		return err
	}
	d.AppleRelay, d.AppleRelayAlias = true, store.Str(rows.Values[0][0])
	if d.AppleRelayAlias != "" {
		d.From = (&netmail.Address{Name: store.Str(rows.Values[0][1]), Address: d.AppleRelayAlias}).String()
	}
	return nil
}

// adoptAppleRelayReply sends a new reply through the Apple relay alias the
// mail it answers came through: Apple's relay forwarded it (verified), or
// its recipients are all relay addresses the account received verified
// mail from (a follow-up to a reply sent through one). The alias leaves the
// recipients: it is the user. A forward goes to new people, whom Apple does
// not relay to, and stays as it is; so does a draft SimpleLogin took.
func (s *Service) adoptAppleRelayReply(ctx context.Context, draftID, sourceID int64) error {
	d, err := s.GetDraft(ctx, draftID)
	if err != nil || d.Mode == "forward" || d.SimpleLoginAlias != "" {
		return err
	}
	f, err := s.appleRelayForward(ctx, sourceID)
	if err != nil {
		return err
	}
	alias, bind := f.Alias, f.Verified && f.AccountID == d.AccountID
	if !bind {
		if alias, bind, err = s.appleRelayAliasOf(ctx, d.AccountID, append(append([]string{}, d.To...), d.Cc...)); err != nil || !bind {
			return err
		}
	}
	drop := func(l []string) []string {
		out := []string{}
		for _, a := range l {
			if k := mail.AddrKey(a); k != alias || alias == "" {
				out = append(out, a)
			}
		}
		return out
	}
	// It leaves from the account's own address: the identity replyIdentity
	// picked (the default one, as no identity is the alias) goes, with its
	// Reply-To and the group it put in Cc.
	auto, err := s.draftGroupCc(ctx, draftID)
	if err != nil {
		return err
	}
	cc, _ := switchGroupCc(d.To, d.Cc, auto, nil)
	_, err = s.db.Transaction(ctx, []sqlite.Statement{
		{SQL: "INSERT OR REPLACE INTO apple_relay_drafts(draft_id, alias) VALUES (?, ?)", Args: []any{draftID, alias}},
		{SQL: "UPDATE drafts SET to_addrs = ?, cc_addrs = ?, identity_id = NULL, reply_to = '', group_cc = '' WHERE id = ?",
			Args: []any{encodeList(drop(d.To)), encodeList(drop(cc)), draftID}},
	})
	return err
}

// appleRelayAliasOf reports whether addrs are all relay addresses the
// account received verified mail from (and at least one), and the one alias
// that mail went through ("" none or several).
func (s *Service) appleRelayAliasOf(ctx context.Context, account int64, addrs []string) (string, bool, error) {
	var keys []any
	for _, a := range addrs {
		k := mail.AddrKey(a)
		if !mail.IsAppleRelayReverse(k) {
			return "", false, nil
		}
		keys = append(keys, k)
	}
	if len(keys) == 0 {
		return "", false, nil
	}
	known, err := s.appleRelayKnown(ctx, account, keys, true)
	if err != nil || len(known) != countDistinct(keys) {
		return "", false, err
	}
	alias := ""
	for _, a := range known {
		if a != "" && alias != "" && a != alias {
			return "", true, nil
		}
		alias = cmp.Or(alias, a)
	}
	return alias, true, nil
}

// appleRelayKnown maps each of relays (lower case) that the account
// received mail from, verified mail only when verified, to the alias that
// mail last went through.
func (s *Service) appleRelayKnown(ctx context.Context, account int64, relays []any, verified bool) (map[string]string, error) {
	out := map[string]string{}
	for len(relays) > 0 {
		n := min(len(relays), 400)
		rows, err := s.db.Query(ctx, `SELECT r.relay, r.alias FROM apple_relay_mail r JOIN messages m ON m.id = r.message_id
			WHERE r.relay IN (`+placeholders(n)+`) AND (r.verified != 0 OR ? = 0) AND m.account_id = ? ORDER BY m.date`,
			append(append([]any{}, relays[:n]...), verified, account)...)
		if err != nil {
			return nil, err
		}
		for _, r := range rows.Values {
			out[store.Str(r[0])] = cmp.Or(store.Str(r[1]), out[store.Str(r[0])])
		}
		relays = relays[n:]
	}
	return out, nil
}

func countDistinct(l []any) int {
	seen := map[any]bool{}
	for _, x := range l {
		seen[x] = true
	}
	return len(seen)
}

// appleRelayOutgoing checks d, an expanded draft about to be queued,
// against what Apple's relay accepts, and turns a reply through an alias
// into what leaves:
//
//   - Mail to a relay address must leave from the account's own address
//     (no identity), and that account must have received mail from each
//     such address: Apple drops anything else (ErrAppleRelayAccount). Mail
//     not verified counts: a server that writes no Authentication-Results
//     verifies none, and its relayed mail is answered as any other.
//   - A reply through an alias goes to relay addresses only
//     (ErrAppleRelayRecipient); it leaves From the account's own address,
//     with no Reply-To, which would name that address.
//
// Mail from a SimpleLogin alias is SimpleLogin's to check.
func (s *Service) appleRelayOutgoing(ctx context.Context, d *Draft) error {
	if d.SimpleLoginAlias != "" {
		return nil
	}
	var relays []any
	all := append(append(append([]string{}, d.To...), d.Cc...), d.Bcc...)
	for _, a := range all {
		k := mail.AddrKey(a)
		if mail.IsAppleRelayReverse(k) {
			relays = append(relays, k)
		} else if d.AppleRelay {
			return fmt.Errorf("%w: %s", ErrAppleRelayRecipient, k)
		}
	}
	if !d.AppleRelay && len(relays) == 0 {
		return nil
	}
	if len(relays) > 0 {
		if d.IdentityID != 0 {
			return ErrAppleRelayAccount
		}
		known, err := s.appleRelayKnown(ctx, d.AccountID, relays, false)
		if err != nil {
			return err
		}
		for _, k := range relays {
			if _, ok := known[k.(string)]; !ok {
				return fmt.Errorf("%w: %s", ErrAppleRelayAccount, k)
			}
		}
	}
	if d.AppleRelay {
		acc, err := s.account(ctx, d.AccountID)
		if err != nil {
			return err
		}
		d.From = fromHeader(acc.Name, acc.Email, "", "")
		d.ReplyTo = ""
	}
	return nil
}
