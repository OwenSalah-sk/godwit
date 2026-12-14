package core

// SimpleLogin's mailbox (docs/adr/0053-simplelogin.md): the mail
// SimpleLogin forwarded into an account's inbox shown as a mailbox of the
// account, as an identity's mailbox is (ADR 0052), whole or per alias; and
// the reverse aliases in lists, conversations and messages shown as the
// people they stand for.

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	gomail "github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/store"
)

// SimpleLoginView is the view of the SimpleLogin mailbox of account: the
// account's conversations in the inbox that a believed forwarded mail, in
// the inbox too, belongs to; alias ("" all) keeps those of one alias.
func SimpleLoginView(account int64, alias string) View {
	v := "simplelogin:" + strconv.FormatInt(account, 10)
	if alias != "" {
		v += ":" + strings.ToLower(alias)
	}
	return View{Unified: v}
}

// simpleLoginViewOf is the account and alias ("" all) whose SimpleLogin
// mailbox v is.
func simpleLoginViewOf(v View) (int64, string, bool) {
	rest, ok := strings.CutPrefix(v.Unified, "simplelogin:")
	if !ok || v.FolderID != 0 || v.LabelID != 0 {
		return 0, "", false
	}
	acc, alias, _ := strings.Cut(rest, ":")
	id, err := strconv.ParseInt(acc, 10, 64)
	return id, alias, err == nil && id > 0
}

// SetSimpleLoginMailbox sets how the SimpleLogin mailbox shows (MailboxOff,
// MailboxAlso, the default, or MailboxOnly, as for an identity's mailbox).
// It reaches no server.
func (s *Service) SetSimpleLoginMailbox(ctx context.Context, mode string) (SimpleLoginState, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return SimpleLoginState{}, err
	}
	defer end()
	m, err := cleanMailbox(mode)
	if err != nil {
		return SimpleLoginState{}, fmt.Errorf("simplelogin mailbox %q is not off, also or only", mode)
	}
	if strings.TrimSpace(mode) == "" {
		m = MailboxAlso
	}
	s.sl.mu.Lock()
	r, err := s.simpleLoginRow(ctx)
	if err == nil {
		r.Mailbox = m
		err = s.exec(ctx, simpleLoginRowStmt(r))
	}
	s.sl.mu.Unlock()
	if err != nil {
		return SimpleLoginState{}, err
	}
	s.publishSimpleLogin()
	return s.simpleLoginState(ctx)
}

// simpleLoginBox is what the SimpleLogin mailbox queries need: its mode
// (MailboxOff while the integration is off or knows no reverse-alias
// domain) and the domains a believed forward comes from.
func (s *Service) simpleLoginBox(ctx context.Context) (string, []string, error) {
	r, err := s.simpleLoginRow(ctx)
	if err != nil || !r.Enabled {
		return MailboxOff, nil, err
	}
	d, err := s.simpleLoginDomains(ctx)
	if err != nil || len(d) == 0 {
		return MailboxOff, nil, err
	}
	domains := make([]string, 0, len(d))
	for k := range d {
		domains = append(domains, k)
	}
	slices.Sort(domains)
	return r.mailbox(), domains, nil
}

// slAuthFailed is the condition that the message of simplelogin_mail alias
// f failed the receiver's authentication (simplelogin_mail.auth_failed): a
// From at SimpleLogin's domain that SimpleLogin did not send, so its
// headers are the sender's own.
func slAuthFailed(f string) string { return "(" + f + ".auth_failed != 0)" }

// slTrusted is the condition that simplelogin_mail alias f is believed:
// its alias is cached, its reverse alias at one of domains, and its
// authentication did not fail (slAuthFailed).
func slTrusted(f string, domains []string) (string, []any) {
	if len(domains) == 0 {
		return "0", nil
	}
	args := make([]any, len(domains))
	for i, d := range domains {
		args[i] = d
	}
	return f + ".alias IN (SELECT email FROM simplelogin_aliases) AND lower(substr(" + f + ".reverse_alias, instr(" + f +
		".reverse_alias, '@') + 1)) IN (" + placeholders(len(domains)) + ") AND NOT " + slAuthFailed(f), args
}

// slMatch is the condition that messages alias a is a believed forward
// (through alias, "" any).
func slMatch(a, alias string, domains []string) (string, []any) {
	f := "f" + a
	trust, args := slTrusted(f, domains)
	cond := "EXISTS (SELECT 1 FROM simplelogin_mail " + f + " WHERE " + f + ".message_id = " + a + ".id AND " + trust
	if alias != "" {
		cond, args = cond+" AND "+f+".alias = ?", append(args, alias)
	}
	return cond + ")", args
}

// slThreads selects the conversations of the SimpleLogin mailbox (of
// alias, "" any): those with a believed forward shown in inboxes. It starts
// from simplelogin_mail, which holds forwards only, and is not correlated,
// so a statement reads it once (as mailboxThreads).
func slThreads(inboxes, alias string, domains []string) (string, []any) {
	trust, args := slTrusted("f", domains)
	q := "SELECT mb.thread_id FROM simplelogin_mail f JOIN messages mb ON mb.id = f.message_id WHERE " + trust +
		" AND mb.thread_id IS NOT NULL AND " + mailboxLocation(inboxes)
	if alias != "" {
		q, args = q+" AND f.alias = ?", append(args, alias)
	}
	return q, args
}

// slThread is the condition that the conversation of messages alias m
// belongs to the SimpleLogin mailbox (of alias), m standing alone when it
// has none: never NULL. m is in inboxes. It is for a statement's top level
// (mailboxThread's rule); slThreadOf is the correlated one.
func slThread(inboxes, alias string, domains []string) (string, []any) {
	self, args := slMatch("m", alias, domains)
	threads, targs := slThreads(inboxes, alias, domains)
	return "(" + self + " OR COALESCE(m.thread_id IN (" + threads + "), 0))", append(args, targs...)
}

// slThreadOf is slThread (any alias) as a correlated test of m's own
// conversation, for the inbox view (mailboxThreadOf's rule).
func slThreadOf(inboxes string, domains []string) (string, []any) {
	self, args := slMatch("m", "", domains)
	trust, targs := slTrusted("f", domains)
	return "(" + self + " OR EXISTS (SELECT 1 FROM messages mb JOIN simplelogin_mail f ON f.message_id = mb.id WHERE mb.thread_id = m.thread_id AND mb.id != m.id AND " +
		trust + " AND " + mailboxLocation(inboxes) + "))", append(args, targs...)
}

// simpleLoginViewCond is the listQuery of the SimpleLogin mailbox of
// account (SimpleLoginView), without notPurgedCond: its conversations in
// slThreads, as an identity's mailbox lists them. With the mailbox off it
// matches nothing.
func (s *Service) simpleLoginViewCond(ctx context.Context, account int64, alias string) (listQuery, error) {
	mode, domains, err := s.simpleLoginBox(ctx)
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
	thread, args := slThread(in, alias, domains)
	threads, targs := slThreads(in, alias, domains)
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

// SimpleLoginBox is a row of the SimpleLogin mailbox in the sidebar: an
// account's whole mailbox (Alias "") or one alias of it that has mail in
// the inbox, with the unread mail of its conversations there.
type SimpleLoginBox struct {
	AccountID int64
	Alias     string
	Name      string // the alias's name, "" none
	Unread    int
}

// SimpleLoginMailboxes are the rows of the SimpleLogin mailbox, by account
// and then alias, each account's whole mailbox first. Only accounts with a
// believed forward in their inbox have rows; none while the mailbox is off.
func (s *Service) SimpleLoginMailboxes(ctx context.Context) ([]SimpleLoginBox, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return nil, err
	}
	defer end()
	mode, domains, err := s.simpleLoginBox(ctx)
	if err != nil || mode == MailboxOff {
		return []SimpleLoginBox{}, err
	}
	names := map[string]string{}
	rows, err := s.db.Query(ctx, "SELECT email, name FROM simplelogin_aliases")
	if err != nil {
		return nil, err
	}
	for _, r := range rows.Values {
		names[store.Str(r[0])] = store.Str(r[1])
	}
	trust, args := slTrusted("f", domains)
	aliases, err := s.db.Query(ctx, `SELECT DISTINCT m.account_id, f.alias FROM simplelogin_mail f JOIN messages m ON m.id = f.message_id
		WHERE `+trust+" AND "+inboxCond+" AND "+notPurgedCond+" ORDER BY m.account_id, f.alias", args...)
	if err != nil {
		return nil, err
	}
	out := []SimpleLoginBox{}
	var account int64
	var counts mailboxCount
	for _, row := range aliases.Values {
		if id := store.Int(row[0]); id != account {
			account = id
			counts, err = s.mailboxCounts(ctx, account, mailboxRules{simpleLogin: mode, domains: domains})
			if err != nil {
				return nil, err
			}
			out = append(out, SimpleLoginBox{AccountID: account, Unread: counts.perAlias[""]})
		}
		alias := store.Str(row[1])
		out = append(out, SimpleLoginBox{AccountID: account, Alias: alias, Name: names[alias], Unread: counts.perAlias[alias]})
	}
	return out, nil
}

// SimpleLoginVia is the alias a mail SimpleLogin forwarded came through and
// the real sender it names (either may be ""), on a MessageSummary.
type SimpleLoginVia struct {
	Alias       string
	SenderName  string
	SenderEmail string
	// Relay is who forwarded it when not SimpleLogin: RelayApple for Apple's
	// private relay (ADR 0058), whose Alias may be "" (the mail named none).
	Relay string `json:",omitempty"`
}

// slPerson is the real person a reverse alias stands for.
type slPerson struct{ name, email string }

// header is the person as a header address ("Name <email>"), or the name
// alone with no address known.
func (p slPerson) header() string {
	if p.email == "" {
		return p.name
	}
	return gomail.FormatAddress(p.name, p.email)
}

// display is the name to show for the person.
func (p slPerson) display() string {
	if p.name != "" {
		return p.name
	}
	return p.email
}

// simpleLoginPeople are the people the reverse aliases among addrs stand
// for, by address: the cached contacts, and the senders believed forwards
// name, then the Apple relay addresses verified relayed mail came from (ADR
// 0058). SimpleLogin's part is empty while the integration is off.
func (s *Service) simpleLoginPeople(ctx context.Context, addrs []string) (map[string]slPerson, error) {
	out, err := s.appleRelayPeople(ctx, addrs)
	if err != nil {
		return nil, err
	}
	_, domains, err := s.simpleLoginBox(ctx)
	if err != nil || len(domains) == 0 {
		return out, err
	}
	var keys []any
	seen := map[string]bool{}
	for _, a := range addrs {
		k := gomail.AddrKey(a)
		if !seen[k] && slices.Contains(domains, addrDomain(k)) {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	for len(keys) > 0 {
		n := min(len(keys), 400)
		batch := keys[:n]
		keys = keys[n:]
		trust, targs := slTrusted("f", domains)
		rows, err := s.db.Query(ctx, `SELECT reverse_alias_address, name, contact FROM simplelogin_contacts WHERE reverse_alias_address IN (`+placeholders(n)+`)
			UNION ALL SELECT f.reverse_alias, f.sender_name, f.sender_email FROM simplelogin_mail f WHERE f.reverse_alias IN (`+placeholders(n)+`) AND `+trust,
			append(append(append([]any{}, batch...), batch...), targs...)...)
		if err != nil {
			return nil, err
		}
		for _, r := range rows.Values {
			p := slPerson{name: store.Str(r[1]), email: store.Str(r[2])}
			if p.name == "" && p.email == "" {
				continue
			}
			// Field by field: a contact gives the address SimpleLogin keeps,
			// a forward often only a name.
			k := store.Str(r[0])
			have := out[k]
			out[k] = slPerson{name: cmp.Or(have.name, p.name), email: cmp.Or(have.email, p.email)}
		}
	}
	return out, nil
}

// decorateSimpleLogin shows SimpleLogin's mail in ms as the people in it:
// a believed forward gets Via and its real sender's name as FromName (From
// stays the reverse alias: replies, blocks and avatars keep using it), and
// the reverse aliases in To and Cc (mail sent from an alias) become the
// people they stand for. Nothing changes while the integration is off.
func (s *Service) decorateSimpleLogin(ctx context.Context, ms []MessageSummary) error {
	if len(ms) == 0 {
		return nil
	}
	_, domains, err := s.simpleLoginBox(ctx)
	if err != nil || len(domains) == 0 {
		return err
	}
	ids := make([]any, 0, len(ms))
	var addrs []string
	for _, m := range ms {
		ids = append(ids, m.ID)
		addrs = append(addrs, m.To...)
		addrs = append(addrs, m.Cc...)
	}
	trust, targs := slTrusted("f", domains)
	via := map[int64]SimpleLoginVia{}
	for len(ids) > 0 {
		n := min(len(ids), 400)
		rows, err := s.db.Query(ctx, "SELECT f.message_id, f.alias, f.sender_name, f.sender_email FROM simplelogin_mail f WHERE f.message_id IN ("+
			placeholders(n)+") AND "+trust, append(append([]any{}, ids[:n]...), targs...)...)
		if err != nil {
			return err
		}
		for _, r := range rows.Values {
			via[store.Int(r[0])] = SimpleLoginVia{Alias: store.Str(r[1]), SenderName: store.Str(r[2]), SenderEmail: store.Str(r[3])}
		}
		ids = ids[n:]
	}
	people, err := s.simpleLoginPeople(ctx, addrs)
	if err != nil {
		return err
	}
	conv := func(l []string) []string {
		var out []string
		for _, a := range l {
			if p, ok := people[gomail.AddrKey(a)]; ok {
				a = p.header()
			}
			out = append(out, a)
		}
		return out
	}
	for i := range ms {
		m := &ms[i]
		if v, ok := via[m.ID]; ok {
			m.Via = &v
			if v.SenderName != "" || v.SenderEmail != "" {
				m.FromName = slPerson{name: v.SenderName, email: v.SenderEmail}.display()
			}
		}
		if len(people) > 0 {
			m.To, m.Cc = conv(m.To), conv(m.Cc)
		}
	}
	return nil
}

// simpleLoginName is the name to show for a reverse alias among people, ""
// when it is none.
func simpleLoginName(people map[string]slPerson, addr string) string {
	if p, ok := people[gomail.AddrKey(addr)]; ok {
		return p.display()
	}
	return ""
}
