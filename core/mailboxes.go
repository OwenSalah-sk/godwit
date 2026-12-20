package core

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	gomail "github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/mailsync"
	"github.com/godwit-email/godwit/core/store"
)

// This file holds a 发件身份 shown as a mailbox of its account (ADR 0052),
// and the rule that tells the user's own mail from mail a list sent through
// one of their addresses.

// An identity's Mailbox (ADR 0052): whether the sidebar shows its mail as a
// mailbox of its account.
const (
	// MailboxOff shows no row: its mail stays in the inbox. The default.
	MailboxOff = "off"
	// MailboxAlso shows a row of its own, and its mail stays in the inbox too.
	MailboxAlso = "also"
	// MailboxOnly leaves a conversation out of the account's inbox unless
	// another matching mailbox is MailboxAlso. The unified inbox keeps it.
	MailboxOnly = "only"
)

// cleanMailbox is m as stored: "" is MailboxOff; another value is
// ErrIdentityInvalid.
func cleanMailbox(m string) (string, error) {
	switch m = strings.ToLower(strings.TrimSpace(m)); m {
	case "":
		return MailboxOff, nil
	case MailboxOff, MailboxAlso, MailboxOnly:
		return m, nil
	}
	return "", fmt.Errorf("%w: mailbox %q is not off, also or only", ErrIdentityInvalid, m)
}

// IdentityView is the view of identity id's mailbox: the conversations of
// its account in the inbox that some message of, in the inbox too, was
// sent to the identity's address (To or Cc) or through the mailing list
// of that address (List-ID, as Google Groups names it).
func IdentityView(id int64) View { return View{Unified: "identity:" + strconv.FormatInt(id, 10)} }

// identityViewOf is the identity whose mailbox v is.
func identityViewOf(v View) (int64, bool) {
	s, ok := strings.CutPrefix(v.Unified, "identity:")
	if !ok || v.FolderID != 0 || v.LabelID != 0 {
		return 0, false
	}
	id, err := strconv.ParseInt(s, 10, 64)
	return id, err == nil && id > 0
}

// listKey is the List-ID a mailing list at addr has, as Google Groups
// names a group: the address with its "@" as a dot (contact@example.com:
// contact.example.com).
func listKey(addr string) string {
	local, domain, ok := strings.Cut(gomail.AddrKey(addr), "@")
	if !ok || local == "" || domain == "" {
		return ""
	}
	return local + "." + domain
}

// listIDOf is the list a List-ID header names, lowercased: the part in
// angle brackets ("Contact <contact.example.com>": contact.example.com),
// else the whole value.
func listIDOf(h string) string {
	id := strings.ToLower(strings.TrimSpace(h))
	if i := strings.LastIndexByte(id, '<'); i >= 0 {
		id = strings.TrimSuffix(id[i+1:], ">")
	}
	return strings.TrimSpace(id)
}

// jsonText is s as encoding/json writes it inside a JSON string, without
// the quotes: <, > and & as \u003c, \u003e and \u0026.
func jsonText(s string) string {
	b, _ := json.Marshal(s)
	return string(b[1 : len(b)-1])
}

func addressDisjunction(conditions []string) string {
	if len(conditions) <= 8 {
		return strings.Join(conditions, " OR ")
	}
	middle := len(conditions) / 2
	return "(" + addressDisjunction(conditions[:middle]) + " OR " + addressDisjunction(conditions[middle:]) + ")"
}

// mailboxMatch is the condition that messages alias a was sent to one of
// addrs, in To or Cc, or through its mailing list (List-ID): never NULL.
// to_addrs and cc_addrs are JSON lists of header addresses, so the address
// is one whole element ("a@b") or ends one in angle brackets (written
// \u003ca@b\u003e by encoding/json, then the element's closing quote):
// an address in a display name ("Accounts <a@b>" <c@d>) is neither, and
// a@b is not xa@b. The List-ID must end with the list's id in brackets, or
// be it. mailboxKeys is the same test in Go.
func mailboxMatch(a string, addrs []string) (string, []any) {
	var parts []string
	var args []any
	for _, addr := range addrs {
		k := gomail.AddrKey(addr)
		if k == "" {
			continue
		}
		header := gomail.FormatAddress("", k)
		bare := `"` + jsonText(header) + `"`
		named := jsonText("<"+header+">") + `"`
		raw := strings.TrimPrefix(strconv.Quote("<"+header+">"), `"`)
		for _, col := range []string{"to_addrs", "cc_addrs"} {
			parts = append(parts, "instr(lower("+a+"."+col+"), ?) > 0", "instr(lower("+a+"."+col+"), ?) > 0", "instr(lower("+a+"."+col+"), ?) > 0")
			args = append(args, bare, named, raw)
		}
		if l := listKey(k); l != "" {
			parts = append(parts, "lower(trim("+a+".list_id)) = ?", "substr(lower(trim("+a+".list_id)), ?) = ?")
			args = append(args, l, -len("<"+l+">"), "<"+l+">")
		}
	}
	if len(parts) == 0 {
		return "0", nil
	}
	return "COALESCE(" + addressDisjunction(parts) + ", 0)", args
}

// mailboxKeys are the AddrKeys of a message's To and Cc (JSON lists) and
// the list its List-ID names: what mailboxMatch tests, parsed.
func mailboxKeys(to, cc, listID string) (map[string]bool, string) {
	keys := map[string]bool{}
	for _, h := range append(jsonList(to), jsonList(cc)...) {
		if k := gomail.AddrKey(h); k != "" {
			keys[k] = true
		}
	}
	return keys, listIDOf(listID)
}

// inMailbox is whether a message with mailboxKeys keys and list belongs to
// the mailbox of identity address addr.
func inMailbox(keys map[string]bool, list, addr string) bool {
	k := gomail.AddrKey(addr)
	return k != "" && keys[k] || list != "" && list == listKey(k)
}

func mailboxLocation(inboxes string) string {
	return "EXISTS (SELECT 1 FROM message_locations l WHERE l.message_id = mb.id AND l.shown AND l.folder_id IN " + inboxes + " AND NOT " + locPurgeWaits + `) AND instr(mb.flags, '\Deleted') = 0`
}

// mailboxThreads selects the conversations of the mailbox of addrs: those
// with a message shown in inboxes that matches mailboxMatch. It is not
// correlated, so a statement reads the inbox's locations for it once,
// however many conversations or messages it then tests.
func mailboxThreads(inboxes string, addrs []string) (string, []any) {
	match, args := mailboxMatch("mb", addrs)
	return "SELECT mb.thread_id FROM message_locations l JOIN messages mb ON mb.id = l.message_id WHERE l.folder_id IN " + inboxes +
		" AND l.shown AND mb.thread_id IS NOT NULL AND " + match + " AND NOT " + locPurgeWaits + ` AND instr(mb.flags, '\Deleted') = 0`, args
}

// mailboxThread is the condition that the conversation of messages alias m
// belongs to the mailbox of addrs, m standing alone when it has none: never
// NULL. m is in inboxes already. It is for a statement's top level, where
// SQLite reads mailboxThreads once; inside a correlated subquery it would
// read it again for each outer row, so mailboxThreadOf is the one there.
func mailboxThread(inboxes string, addrs []string) (string, []any) {
	self, args := mailboxMatch("m", addrs)
	threads, targs := mailboxThreads(inboxes, addrs)
	return "(" + self + " OR COALESCE(m.thread_id IN (" + threads + "), 0))", append(args, targs...)
}

// mailboxThreadOf is mailboxThread as a correlated test of m's own
// conversation: m, or another of its messages shown in inboxes, matches.
// It reads m's conversation only, so it suits a test made for each of
// many rows (a folder view's candidates).
func mailboxThreadOf(inboxes string, addrs []string) (string, []any) {
	self, args := mailboxMatch("m", addrs)
	other, oargs := mailboxMatch("mb", addrs)
	return "(" + self + " OR EXISTS (SELECT 1 FROM messages mb WHERE mb.thread_id = m.thread_id AND mb.id != m.id AND " +
		other + " AND " + mailboxLocation(inboxes) + "))", append(args, oargs...)
}

// idList is ids as a parenthesized SQL list; (-1) matches no folder.
func idList(ids []int64) string {
	if len(ids) == 0 {
		return "(-1)"
	}
	s := make([]string, len(ids))
	for i, id := range ids {
		s[i] = strconv.FormatInt(id, 10)
	}
	return "(" + strings.Join(s, ",") + ")"
}

// inboxFolders are the account's inbox folders, as the unified inbox
// finds them (role inbox).
func (s *Service) inboxFolders(ctx context.Context, accountID int64) ([]int64, error) {
	rows, err := s.db.Query(ctx, "SELECT id FROM folders WHERE account_id = ? AND role = 'inbox' ORDER BY id", accountID)
	if err != nil {
		return nil, err
	}
	out := make([]int64, len(rows.Values))
	for i, r := range rows.Values {
		out[i] = store.Int(r[0])
	}
	return out, nil
}

type mailboxRules struct {
	identities  []Identity
	simpleLogin string
	domains     []string
	apple       string
}

func (s *Service) inboxRules(ctx context.Context, accountID int64) (mailboxRules, error) {
	identities, err := s.ListIdentities(ctx, accountID)
	if err != nil {
		return mailboxRules{}, err
	}
	mode, domains, err := s.simpleLoginBox(ctx)
	if err != nil {
		return mailboxRules{}, err
	}
	apple, err := s.appleRelayMode(ctx)
	return mailboxRules{
		identities:  slices.DeleteFunc(identities, func(identity Identity) bool { return identity.Mailbox == MailboxOff }),
		simpleLogin: mode, domains: domains, apple: apple,
	}, err
}

func (rules mailboxRules) hasOnly() bool {
	return rules.simpleLogin == MailboxOnly || rules.apple == MailboxOnly ||
		slices.ContainsFunc(rules.identities, func(identity Identity) bool { return identity.Mailbox == MailboxOnly })
}

// listQuery is what a view lists: cond on messages alias m (with args),
// and threads, "" or a condition on threads alias t (with threadArgs) that
// ListThreads starts from instead of walking every conversation; with it,
// inThread (inArgs) is what a message of such a conversation must meet to
// list it, cond without what threads already holds.
// inbox, when not 0, is the one inbox folder all of the view's mail is in:
// ListMessages pages by its locations.
type listQuery struct {
	cond, threads, inThread  string
	args, threadArgs, inArgs []any
	inbox                    int64
}

// identityViewCond is the listQuery of identity id's mailbox (IdentityView),
// without notPurgedCond: its account's conversations in mailboxThreads.
func (s *Service) identityViewCond(ctx context.Context, id int64) (listQuery, error) {
	i, err := s.identity(ctx, id, 0)
	if err != nil {
		return listQuery{}, err
	}
	inboxes, err := s.inboxFolders(ctx, i.AccountID)
	if err != nil {
		return listQuery{}, err
	}
	in := idList(inboxes)
	thread, args := mailboxThread(in, []string{i.Email})
	threads, targs := mailboxThreads(in, []string{i.Email})
	var inbox int64
	if len(inboxes) == 1 {
		inbox = inboxes[0]
	}
	return listQuery{
		cond: "m.account_id = ? AND " + shownIn(in) + " AND " + thread, args: append([]any{i.AccountID}, args...),
		threads: "t.account_id = ? AND t.id IN (" + threads + ")", threadArgs: append([]any{i.AccountID}, targs...),
		inThread: "m.account_id = ? AND " + shownIn(in), inArgs: []any{i.AccountID},
		inbox: inbox,
	}, nil
}

// folderCond is what a folder's view leaves out beyond its locations, ""
// for nothing: the inbox, the conversations inboxHidden excludes; Sent, the mail a
// list sent through one of the account's addresses that is in the inbox
// too (Gmail files mail From a send-as address in Sent).
func (s *Service) folderCond(ctx context.Context, folderID int64) (string, []any, error) {
	if folderID == 0 {
		return "", nil, nil
	}
	rows, err := s.db.Query(ctx, "SELECT account_id, role FROM folders WHERE id = ?", folderID)
	if err != nil || len(rows.Values) == 0 {
		return "", nil, err
	}
	acc, role := store.Int(rows.Values[0][0]), store.Str(rows.Values[0][1])
	if role == "inbox" {
		hidden, args, err := s.inboxHidden(ctx, acc)
		if err != nil || hidden == "" {
			return "", nil, err
		}
		return "NOT " + hidden, args, nil
	}
	sent, _, err := mailsync.RoleFolder(ctx, s.db, acc, "sent")
	if err != nil || sent != folderID {
		return "", nil, err
	}
	addrs, err := s.accountAddresses(ctx, acc)
	if err != nil {
		return "", nil, err
	}
	inboxes, err := s.inboxFolders(ctx, acc)
	if err != nil {
		return "", nil, err
	}
	rewritten, args := rewrittenSQL("m", addrs)
	return "NOT (" + rewritten + " AND " + shownIn(idList(inboxes)) + ")", args, nil
}

// inboxHidden excludes a conversation matching any only mailbox unless it
// also matches a mailbox that keeps it in the account's inbox.
func (s *Service) inboxHidden(ctx context.Context, acc int64) (string, []any, error) {
	rules, err := s.inboxRules(ctx, acc)
	if err != nil || !rules.hasOnly() {
		return "", nil, err
	}
	inboxes, err := s.inboxFolders(ctx, acc)
	if err != nil {
		return "", nil, err
	}
	in := idList(inboxes)
	only, args := rules.threadMatch(in, MailboxOnly)
	also, keepArgs := rules.threadMatch(in, MailboxAlso)
	if also == "" {
		return only, args, nil
	}
	return "(" + only + " AND NOT " + also + ")", append(args, keepArgs...), nil
}

func (rules mailboxRules) threadMatch(inboxes, mode string) (string, []any) {
	var addresses []string
	for _, identity := range rules.identities {
		if identity.Mailbox == mode {
			addresses = append(addresses, identity.Email)
		}
	}
	var parts []string
	var args []any
	add := func(thread string, params []any) {
		parts, args = append(parts, thread), append(args, params...)
	}
	if len(addresses) > 0 {
		add(mailboxThreadOf(inboxes, addresses))
	}
	if rules.simpleLogin == mode {
		add(slThreadOf(inboxes, rules.domains))
	}
	if rules.apple == mode {
		add(arThreadOf(inboxes))
	}
	if len(parts) == 0 {
		return "", nil
	}
	return "(" + strings.Join(parts, " OR ") + ")", args
}

// listCond is the listQuery of view v: viewCond, plus a folder's
// folderCond, an identity's mailbox (IdentityView) or the SimpleLogin
// mailbox (SimpleLoginView, ADR 0053).
func (s *Service) listCond(ctx context.Context, v View) (listQuery, error) {
	if acc, alias, ok := simpleLoginViewOf(v); ok {
		q, err := s.simpleLoginViewCond(ctx, acc, alias)
		q.cond += " AND " + notPurgedCond
		q.inThread += " AND " + notPurgedCond
		return q, err
	}
	if acc, alias, ok := appleRelayViewOf(v); ok { // ADR 0058
		q, err := s.appleRelayViewCond(ctx, acc, alias)
		q.cond += " AND " + notPurgedCond
		q.inThread += " AND " + notPurgedCond
		return q, err
	}
	if id, ok := identityViewOf(v); ok {
		q, err := s.identityViewCond(ctx, id)
		q.cond += " AND " + notPurgedCond
		q.inThread += " AND " + notPurgedCond
		return q, err
	}
	cond, args, err := viewCond(v)
	if err != nil {
		return listQuery{}, err
	}
	extra, eargs, err := s.folderCond(ctx, v.FolderID)
	if err != nil {
		return listQuery{}, err
	}
	if extra != "" {
		cond, args = cond+" AND "+extra, append(args, eargs...)
	}
	return listQuery{cond: cond, args: args}, nil
}

// mailboxCount holds each mailbox's unread mail and what each inbox hides.
// As in SimpleLoginView and AppleRelayView, alias "" is the whole mailbox.
type mailboxCount struct {
	perID     map[int64]int
	perFolder map[int64]int
	perAlias  map[string]int
	perRelay  map[string]int
}

type mailboxConversation struct {
	unread     int
	folders    []int64
	identities map[int64]bool
	aliases    map[string]bool
	relays     map[string]bool
	only, also bool
}

func (conv *mailboxConversation) match(mode string) {
	conv.only = conv.only || mode == MailboxOnly
	conv.also = conv.also || mode == MailboxAlso
}

func (conv *mailboxConversation) addAlias(aliases *map[string]bool, alias any, mode string) {
	if alias == nil {
		return
	}
	if *aliases == nil {
		*aliases = map[string]bool{"": true}
		conv.match(mode)
	}
	(*aliases)[store.Str(alias)] = true
}

func (conv *mailboxConversation) include(rules mailboxRules, row []any) {
	if len(rules.identities) > 0 {
		keys, list := mailboxKeys(store.Str(row[0]), store.Str(row[1]), store.Str(row[2]))
		for _, identity := range rules.identities {
			if inMailbox(keys, list, identity.Email) {
				if conv.identities == nil {
					conv.identities = map[int64]bool{}
				}
				conv.identities[identity.ID] = true
				conv.match(identity.Mailbox)
			}
		}
	}
	conv.addAlias(&conv.aliases, row[3], rules.simpleLogin)
	conv.addAlias(&conv.relays, row[4], rules.apple)
}

func (counts mailboxCount) add(conv *mailboxConversation) {
	for id := range conv.identities {
		counts.perID[id] += conv.unread
	}
	for alias := range conv.aliases {
		counts.perAlias[alias] += conv.unread
	}
	for alias := range conv.relays {
		counts.perRelay[alias] += conv.unread
	}
	if conv.only && !conv.also {
		for _, folder := range conv.folders {
			counts.perFolder[folder]++
		}
	}
}

// mailboxCounts reads the account's unread inbox mail, then the read inbox
// mail of those conversations in one batch. A message without a conversation
// stands alone. Each matching mailbox counts the conversation once.
func (s *Service) mailboxCounts(ctx context.Context, accountID int64, rules mailboxRules) (mailboxCount, error) {
	out := mailboxCount{perID: map[int64]int{}, perFolder: map[int64]int{}, perAlias: map[string]int{}, perRelay: map[string]int{}}
	inboxes, err := s.inboxFolders(ctx, accountID)
	if err != nil || len(inboxes) == 0 {
		return out, err
	}
	in := idList(inboxes)
	recipients, slCol, arCol, locations := "NULL, NULL, NULL", "NULL", "NULL", "NULL"
	var args []any
	if len(rules.identities) > 0 {
		recipients = "m.to_addrs, m.cc_addrs, m.list_id"
	}
	if rules.simpleLogin == MailboxOnly || rules.simpleLogin == MailboxAlso {
		trust, params := slTrusted("f", rules.domains)
		slCol, args = "(SELECT f.alias FROM simplelogin_mail f WHERE f.message_id = m.id AND "+trust+")", params
	}
	if rules.apple == MailboxOnly || rules.apple == MailboxAlso {
		arCol = arAliasCol
	}
	if rules.hasOnly() {
		locations = "CASE WHEN members.unread THEN (SELECT group_concat(l.folder_id) FROM message_locations l WHERE l.message_id = m.id AND l.shown AND l.folder_id IN " + in + ") END"
	}
	columns := recipients + ", " + slCol + ", " + arCol
	visible := shownIn(in) + " AND " + notPurgedCond
	rows, err := s.db.Query(ctx, "SELECT m.thread_id, members.unread, "+locations+", "+columns+`
		FROM (
			WITH unread AS MATERIALIZED (
				SELECT m.id, m.thread_id FROM messages m
				WHERE m.account_id = ? AND instr(m.flags, '\Seen') = 0 AND `+visible+`
			)
			SELECT id, 1 AS unread FROM unread
			UNION ALL
			SELECT m.id, 0 FROM messages m WHERE m.thread_id IN (SELECT thread_id FROM unread)
				AND instr(m.flags, '\Seen') != 0 AND `+visible+`
		) members JOIN messages m ON m.id = members.id`, append(args, accountID)...)
	if err != nil {
		return out, err
	}
	byThread := map[int64]*mailboxConversation{}
	for _, row := range rows.Values {
		thread := store.Int(row[0])
		conv := byThread[thread]
		if conv == nil {
			conv = &mailboxConversation{}
			if thread != 0 {
				byThread[thread] = conv
			}
		}
		if store.Int(row[1]) != 0 {
			conv.unread++
			if row[2] != nil {
				conv.folders = append(conv.folders, scanFolderIDs(row[2])...)
			}
		}
		conv.include(rules, row[3:])
		if thread == 0 {
			out.add(conv)
		}
	}
	for _, conv := range byThread {
		out.add(conv)
	}
	return out, nil
}

// hideMailboxUnread moves the unread mail excluded by inboxHidden from
// Unread to MailboxUnread. It reads no mail without an only mailbox.
func (s *Service) hideMailboxUnread(ctx context.Context, accountID int64, fs []Folder) error {
	rules, err := s.inboxRules(ctx, accountID)
	if err != nil || !rules.hasOnly() {
		return err
	}
	c, err := s.mailboxCounts(ctx, accountID, rules)
	if err != nil {
		return err
	}
	for i := range fs {
		if fs[i].Role == "inbox" {
			n := min(c.perFolder[fs[i].ID], fs[i].Unread)
			fs[i].Unread, fs[i].MailboxUnread = fs[i].Unread-n, n
		}
	}
	return nil
}

// hideListMailFromSent takes out of the account's Sent count in fs the
// unread mail a list sent through one of its addresses that is in the
// inbox too: Sent does not list it (folderCond). Only an account with
// identities can have such mail; it reads its unread mail only.
func (s *Service) hideListMailFromSent(ctx context.Context, accountID int64, fs []Folder) error {
	sent, _, err := mailsync.RoleFolder(ctx, s.db, accountID, "sent")
	if err != nil || sent == 0 {
		return err
	}
	i := slices.IndexFunc(fs, func(f Folder) bool { return f.ID == sent })
	if i < 0 || fs[i].Unread == 0 {
		return nil
	}
	addrs, err := s.accountAddresses(ctx, accountID)
	if err != nil || len(addrs) < 2 { // the account's own address alone: no identity
		return err
	}
	inboxes, err := s.inboxFolders(ctx, accountID)
	if err != nil {
		return err
	}
	rewritten, args := rewrittenSQL("m", addrs)
	rows, err := s.db.Query(ctx, `SELECT count(*) FROM messages m WHERE m.account_id = ? AND instr(m.flags, '\Seen') = 0 AND `+
		shownIn(idList([]int64{sent}))+" AND "+shownIn(idList(inboxes))+" AND "+notPurgedCond+" AND "+rewritten, append([]any{accountID}, args...)...)
	if err != nil {
		return err
	}
	fs[i].Unread = max(fs[i].Unread-int(store.Int(rows.Values[0][0])), 0)
	return nil
}

// MailboxUnread is the unread mail of each identity shown as a mailbox
// (Identity.Mailbox also or only), by identity ID: what its sidebar row
// counts. An identity with Mailbox off has no entry.
func (s *Service) MailboxUnread(ctx context.Context) (map[int64]int, error) {
	ids, err := s.ListIdentities(ctx, 0)
	if err != nil {
		return nil, err
	}
	out := map[int64]int{}
	byAccount := map[int64][]Identity{}
	for _, identity := range ids {
		if identity.Mailbox != MailboxOff {
			byAccount[identity.AccountID] = append(byAccount[identity.AccountID], identity)
		}
	}
	for account, identities := range byAccount {
		counts, err := s.mailboxCounts(ctx, account, mailboxRules{identities: identities})
		if err != nil {
			return nil, err
		}
		for _, identity := range identities {
			out[identity.ID] = counts.perID[identity.ID]
		}
	}
	return out, nil
}

// ownAddrSQL is the condition that column col of messages alias a holds
// one of addrs: a bare address, or one in angle brackets. Never NULL.
func ownAddrSQL(a, col string, addrs []string) (string, []any) {
	var parts []string
	var args []any
	for _, addr := range addrs {
		if k := gomail.AddrKey(addr); k != "" {
			parts = append(parts, "instr(lower("+a+"."+col+"), ?) > 0", "lower(trim("+a+"."+col+")) = ?")
			args = append(args, "<"+k+">", k)
		}
	}
	if len(parts) == 0 {
		return "0", nil
	}
	return "COALESCE(" + addressDisjunction(parts) + ", 0)", args
}

// rewrittenSQL is the condition that messages alias a is From one of
// addrs but has a List-ID and a Reply-To that is none of them: mail a list
// sent through the user's address (fromSelf's rewritten), never NULL.
func rewrittenSQL(a string, addrs []string) (string, []any) {
	from, args := ownAddrSQL(a, "from_addr", addrs)
	reply, rargs := ownAddrSQL(a, "reply_to", addrs)
	return "(" + from + " AND COALESCE(trim(" + a + ".reply_to), '') != '' AND " + listRewroteSQL(a) + " AND NOT " + reply + ")", append(args, rargs...)
}

// listRewroteSQL is mail.ListRewrote on messages alias a: a List-ID, and a
// Reply-To that is not the list's own address. Never NULL.
func listRewroteSQL(a string) string {
	l := "lower(trim(COALESCE(" + a + ".list_id, '')))"
	id := "trim(rtrim(CASE WHEN instr(" + l + ", '<') > 0 THEN substr(" + l + ", instr(" + l + ", '<') + 1) ELSE " + l + " END, '>'))"
	return "(" + id + " != '' AND replace(lower(" + bareAddr("COALESCE("+a+".reply_to, '')") + "), '@', '.') != " + id + ")"
}

// fromSelf reports whether mail from from with Reply-To replyTo and
// List-ID listID ("" none) is the user's own at the addresses whose
// AddrKeys are keys: From one of them. rewritten is such mail that a list
// (Google Groups rewriting the sender for DMARC) sent through the user's
// address: it has a List-ID and a Reply-To someone else's, the real sender,
// so it is the other person's mail, though Gmail files it in Sent. Without
// a List-ID a Reply-To elsewhere is the user's choice (an identity's, or
// one typed in compose), and the mail stays theirs.
func fromSelf(keys map[string]bool, from, replyTo, listID string) (own, rewritten bool) {
	if !keys[gomail.AddrKey(from)] {
		return false, false
	}
	if !gomail.ListRewrote(replyTo, listID) || strings.TrimSpace(replyTo) == "" || keys[gomail.AddrKey(replyTo)] {
		return true, false
	}
	return false, true
}

// addrKeys is the AddrKeys of addrs, as fromSelf takes them.
func addrKeys(addrs []string) map[string]bool {
	out := make(map[string]bool, len(addrs))
	for _, a := range addrs {
		if k := gomail.AddrKey(a); k != "" {
			out[k] = true
		}
	}
	return out
}

// isReply is whether a draft of mode answers a message.
func isReply(mode string) bool { return mode == "reply" || mode == "reply_all" }

// groupCc is the Cc of a reply sent as id (nil: as the account's own
// address): cc with the identity's address added when the identity is shown
// as a mailbox, so the others who read its group see the answer (ADR 0052),
// unless to or cc has it already. added is the address it put there, ""
// for none: the draft records it (drafts.group_cc), so a From switch takes
// out only what it added.
func groupCc(to, cc []string, id *Identity) (out []string, added string) {
	if id == nil || id.Mailbox == MailboxOff || isOneOf(id.Email, to) || isOneOf(id.Email, cc) {
		return cc, ""
	}
	return append(slices.Clone(cc), id.Email), id.Email
}

// switchGroupCc is a reply's Cc when it is sent as now (nil: the account's
// own address), auto being the address groupCc put in it before ("":
// none): auto leaves Cc unless now still asks for it, and now's comes in
// (groupCc). A Cc the user typed stays.
func switchGroupCc(to, cc []string, auto string, now *Identity) (out []string, added string) {
	k := gomail.AddrKey(auto)
	if k != "" {
		if now != nil && now.Mailbox != MailboxOff && gomail.AddrKey(now.Email) == k && isOneOf(auto, cc) {
			return cc, auto // still the group's: it stays, still recorded
		}
		cc = slices.DeleteFunc(slices.Clone(cc), func(a string) bool { return gomail.AddrKey(a) == k })
	}
	return groupCc(to, cc, now)
}
