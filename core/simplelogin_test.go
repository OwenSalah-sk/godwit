package core

import (
	"bytes"
	"errors"
	netmail "net/mail"
	"slices"
	"strings"
	"testing"

	"github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/simplelogin/simplelogintest"
	"github.com/godwit-email/godwit/core/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// simpleLoginEnv is a send environment (alice@example.com) with a fake
// SimpleLogin whose mailboxes are alice's address and another, and an
// alias shop.cat@sl.example forwarding to alice.
func simpleLoginEnv(t *testing.T) (*sendEnv, *simplelogintest.Server, int64) {
	t.Helper()
	e := newSendEnv(t, false)
	sl := simplelogintest.Start(t, "sl-key-0123456789", "alice@example.com", "other@example.com")
	shop := sl.AddAlias("shop.cat@sl.example", "Shop", "alice@example.com")
	return e, sl, shop
}

func (e *sendEnv) enableSimpleLogin(t *testing.T, sl *simplelogintest.Server) SimpleLoginState {
	t.Helper()
	st, err := e.s.SetSimpleLogin(bg, SimpleLoginSetup{Enabled: true, BaseURL: sl.URL, APIKey: sl.Key})
	require.NoError(t, err)
	return st
}

func countRequests(sl *simplelogintest.Server, prefix string) int {
	n := 0
	for _, r := range sl.Requests() {
		if strings.HasPrefix(r, prefix) {
			n++
		}
	}
	return n
}

func TestSimpleLoginSetup(t *testing.T) {
	e, sl, shop := simpleLoginEnv(t)
	_, err := e.s.ListSimpleLoginAliases(bg, 0)
	assert.ErrorIs(t, err, ErrSimpleLoginOff)

	for _, bad := range []string{"http://sl.example", "ftp://sl.example", "https://sl.example/api", "https://u:p@sl.example"} {
		_, err := e.s.SetSimpleLogin(bg, SimpleLoginSetup{Enabled: true, BaseURL: bad, APIKey: "k"})
		assert.ErrorIs(t, err, ErrSimpleLoginBaseURL, bad)
	}
	_, err = e.s.SetSimpleLogin(bg, SimpleLoginSetup{Enabled: true, BaseURL: sl.URL, APIKey: "wrong"})
	assert.ErrorIs(t, err, ErrSimpleLoginAuth)
	st, err := e.s.SimpleLogin(bg)
	require.NoError(t, err)
	assert.False(t, st.Enabled, "a refused key saves nothing")
	assert.False(t, st.KeySet)
	_, err = e.s.SetSimpleLogin(bg, SimpleLoginSetup{Enabled: true, BaseURL: sl.URL})
	assert.ErrorIs(t, err, ErrSimpleLoginOff, "no key to turn it on with")

	st = e.enableSimpleLogin(t, sl)
	assert.True(t, st.Enabled)
	assert.True(t, st.KeySet)
	assert.Equal(t, sl.URL, st.BaseURL)
	assert.False(t, st.RefreshedAt.IsZero())
	assert.Equal(t, []SimpleLoginMailbox{
		{ID: 1, Email: "alice@example.com", Default: true, Verified: true, AccountID: e.acc.ID},
		{ID: 2, Email: "other@example.com", Verified: true},
	}, st.Mailboxes)
	assert.NotContains(t, e.s.Redact("key is sl-key-0123456789"), "sl-key-0123456789", "the key is redacted")

	sl.AddAlias("elsewhere@sl.example", "", "other@example.com")
	_, err = e.s.RefreshSimpleLogin(bg)
	require.NoError(t, err)
	all, err := e.s.ListSimpleLoginAliases(bg, 0)
	require.NoError(t, err)
	require.Len(t, all, 2)
	mine, err := e.s.ListSimpleLoginAliases(bg, e.acc.ID)
	require.NoError(t, err)
	require.Len(t, mine, 1, "only the aliases alice's address is a mailbox of")
	assert.Equal(t, shop, mine[0].ID)
	assert.Equal(t, "shop.cat@sl.example", mine[0].Email)
	assert.Equal(t, "Shop", mine[0].Name)
	assert.Equal(t, []int64{e.acc.ID}, mine[0].AccountIDs)

	// Turning it off forgets the cache; the key stays until forgotten.
	st, err = e.s.SetSimpleLogin(bg, SimpleLoginSetup{BaseURL: sl.URL})
	require.NoError(t, err)
	assert.False(t, st.Enabled)
	assert.True(t, st.KeySet)
	assert.Empty(t, st.Mailboxes)
	assert.Zero(t, e.count(t, "SELECT count(*) FROM simplelogin_aliases"))
	st, err = e.s.SetSimpleLogin(bg, SimpleLoginSetup{BaseURL: sl.URL, ForgetKey: true})
	require.NoError(t, err)
	assert.False(t, st.KeySet)
	_, err = e.s.RefreshSimpleLogin(bg)
	assert.ErrorIs(t, err, ErrSimpleLoginOff)
}

func TestSimpleLoginAliases(t *testing.T) {
	e, sl, shop := simpleLoginEnv(t)
	e.enableSimpleLogin(t, sl)

	o, err := e.s.SimpleLoginAliasOptions(bg, "shop.example")
	require.NoError(t, err)
	assert.True(t, o.CanCreate)
	assert.Equal(t, "shop.example", o.PrefixSuggestion)
	require.Len(t, o.Suffixes, 1)

	custom, err := e.s.CreateSimpleLoginAlias(bg, SimpleLoginAliasInput{Prefix: "news", SignedSuffix: o.Suffixes[0].SignedSuffix, Note: "papers"})
	require.NoError(t, err)
	assert.Equal(t, "news.cat@sl.example", custom.Email)
	assert.Equal(t, []int64{e.acc.ID}, custom.AccountIDs, "the default mailbox when none is named")
	random, err := e.s.CreateSimpleLoginAlias(bg, SimpleLoginAliasInput{Random: true, Name: "Random", MailboxIDs: []int64{2}})
	require.NoError(t, err)
	assert.Equal(t, "Random", random.Name)
	assert.Equal(t, "other@example.com", random.Mailboxes[0].Email, "its mailboxes set after it was made")
	_, err = e.s.CreateSimpleLoginAlias(bg, SimpleLoginAliasInput{Prefix: "x"})
	assert.Error(t, err, "a custom alias needs its suffix")

	a, err := e.s.ToggleSimpleLoginAlias(bg, shop, false)
	require.NoError(t, err)
	assert.False(t, a.Enabled)
	got, _ := sl.Alias(shop)
	assert.False(t, got.Enabled)
	toggles := countRequests(sl, "POST /api/aliases/")
	a, err = e.s.ToggleSimpleLoginAlias(bg, shop, false)
	require.NoError(t, err)
	assert.False(t, a.Enabled)
	assert.Equal(t, toggles, countRequests(sl, "POST /api/aliases/"), "already off: no toggle")
	_, err = e.s.ToggleSimpleLoginAlias(bg, 9999, true)
	assert.ErrorIs(t, err, ErrSimpleLoginAliasNotFound)

	c, err := e.s.ReverseAliasFor(bg, shop, "Bob <bob@example.org>")
	require.NoError(t, err)
	assert.Equal(t, simplelogintest.ReverseAlias(shop, "bob@example.org"), c.ReverseAliasAddress)
	n := countRequests(sl, "POST /api/aliases/")
	again, err := e.s.ReverseAliasFor(bg, shop, "bob@example.org")
	require.NoError(t, err)
	assert.Equal(t, c.ReverseAliasAddress, again.ReverseAliasAddress)
	assert.Equal(t, n, countRequests(sl, "POST /api/aliases/"), "the cached contact")
	_, err = e.s.ReverseAliasFor(bg, shop, "premium@example.org")
	var slErr *SimpleLoginError
	require.ErrorAs(t, err, &slErr)
	assert.Equal(t, "Please upgrade to create a reverse-alias", slErr.Message)
}

const slForward = `"Bob Smith - bob at example.org" <bob_at_example_org_x1@` + simplelogintest.ReverseDomain + `>`

// Mail SimpleLogin forwarded is told by its headers; a reply goes from the
// alias, to the reverse aliases the mail came with, without asking
// SimpleLogin for anything.
func TestSimpleLoginReply(t *testing.T) {
	e, sl, _ := simpleLoginEnv(t)
	e.put(t, "INBOX", eml("fw@x", slForward, "shop.cat@sl.example", "Your order", day, "shipped",
		`Cc: "carol at example.org" <carol_at_example_org_x2@`+simplelogintest.ReverseDomain+`>`,
		"X-SimpleLogin-Type: Forward", "X-SimpleLogin-Envelope-To: shop.cat@sl.example"))
	// A sender that only claims to come through SimpleLogin.
	e.put(t, "INBOX", eml("forged@x", `"PayPal - service at paypal.com" <evil@attacker.example>`, "shop.cat@sl.example", "Pay", day, "pay",
		"X-SimpleLogin-Type: Forward", "X-SimpleLogin-Envelope-To: shop.cat@sl.example"))
	e.sync(t)
	fw, forged := e.idOf(t, "fw@x"), e.idOf(t, "forged@x")

	f, err := e.s.GetSimpleLoginForward(bg, fw)
	require.NoError(t, err)
	assert.Equal(t, "shop.cat@sl.example", f.Alias)
	assert.False(t, f.Trusted, "nothing is believed before the integration knows the user's aliases")
	e.enableSimpleLogin(t, sl)
	f, err = e.s.GetSimpleLoginForward(bg, fw)
	require.NoError(t, err)
	assert.True(t, f.Trusted)
	assert.Equal(t, "Bob Smith", f.SenderName)
	assert.Empty(t, f.SenderEmail, "no Original-From: the display name's address is the sender's claim")
	assert.Equal(t, "bob_at_example_org_x1@"+simplelogintest.ReverseDomain, f.ReverseAlias)
	f, err = e.s.GetSimpleLoginForward(bg, forged)
	require.NoError(t, err)
	assert.False(t, f.Trusted, "its From is at no domain the user's SimpleLogin forwards from")

	d, err := e.s.NewDraft(bg, e.acc.ID, "reply", forged)
	require.NoError(t, err)
	assert.Empty(t, d.SimpleLoginAlias, "a forged forward is answered as any mail")

	d, err = e.s.NewDraft(bg, e.acc.ID, "reply_all", fw)
	require.NoError(t, err)
	assert.Equal(t, "shop.cat@sl.example", d.SimpleLoginAlias)
	assertFrom(t, d.From, "Shop", "shop.cat@sl.example")
	require.Len(t, d.To, 1)
	assert.Equal(t, "bob_at_example_org_x1@"+simplelogintest.ReverseDomain, mail.AddrKey(d.To[0]))
	require.Len(t, d.Cc, 1, "the alias is the user: not a recipient")
	assert.Contains(t, d.Cc[0], "carol_at_example_org_x2@")

	contacts := countRequests(sl, "POST /api/aliases/")
	require.NoError(t, e.s.Send(bg, d.ID))
	e.clock.Advance(UndoSendWindow)
	e.sync(t)
	assert.Equal(t, contacts, countRequests(sl, "POST /api/aliases/"), "the reverse aliases came with the mail")
	got := e.smtp.Messages()
	require.Len(t, got, 1)
	assert.Equal(t, "alice@example.com", got[0].From)
	assert.ElementsMatch(t, []string{"bob_at_example_org_x1@" + simplelogintest.ReverseDomain, "carol_at_example_org_x2@" + simplelogintest.ReverseDomain}, got[0].To)
	m, err := netmail.ReadMessage(bytes.NewReader(got[0].Data))
	require.NoError(t, err)
	assertFrom(t, m.Header.Get("From"), "Alice", "alice@example.com")
}

// A new mail from an alias goes to each recipient's reverse alias, made by
// SimpleLogin at send time; the recipients' own addresses never leave in
// the envelope or the header.
func TestSimpleLoginNewMail(t *testing.T) {
	e, sl, shop := simpleLoginEnv(t)
	other := sl.AddAlias("elsewhere@sl.example", "", "other@example.com")
	e.enableSimpleLogin(t, sl)

	d, err := e.s.NewDraft(bg, e.acc.ID, "new", 0)
	require.NoError(t, err)
	d.To, d.Cc, d.Subject, d.HTML = []string{"Bob <bob@example.org>", "shop.cat@sl.example"}, []string{"dave@example.org"}, "hello", "<p>hi</p>"
	d, err = e.s.SaveDraft(bg, d)
	require.NoError(t, err)
	_, err = e.s.SetDraftSimpleLoginAlias(bg, d.ID, other, d.Revision)
	assert.ErrorIs(t, err, ErrSimpleLoginMailbox, "alice is no mailbox of that alias")
	d, err = e.s.SetDraftSimpleLoginAlias(bg, d.ID, shop, d.Revision)
	require.NoError(t, err)
	assert.Equal(t, "shop.cat@sl.example", d.SimpleLoginAlias)
	assertFrom(t, d.From, "Shop", "shop.cat@sl.example")

	// SetDraftFrom picks another From, and back.
	d, err = e.s.SetDraftFrom(bg, d.ID, e.acc.ID, 0, d.Revision)
	require.NoError(t, err)
	assert.Empty(t, d.SimpleLoginAlias)
	d, err = e.s.SetDraftSimpleLoginAlias(bg, d.ID, shop, d.Revision)
	require.NoError(t, err)

	require.NoError(t, e.s.Send(bg, d.ID))
	assert.Equal(t, 2, countRequests(sl, "POST /api/aliases/"), "one contact per recipient, none for the alias itself")
	used, err := e.s.ListSimpleLoginAliases(bg, e.acc.ID)
	require.NoError(t, err)
	for _, a := range used {
		assert.Equal(t, a.ID == shop, !a.LastSentAt.IsZero(), "%s: only the alias sent from counts as used", a.Email)
	}
	e.clock.Advance(UndoSendWindow)
	e.sync(t)
	got := e.smtp.Messages()
	require.Len(t, got, 1)
	assert.Equal(t, "alice@example.com", got[0].From)
	assert.ElementsMatch(t, []string{simplelogintest.ReverseAlias(shop, "bob@example.org"), simplelogintest.ReverseAlias(shop, "dave@example.org")}, got[0].To)
	head, _, _ := strings.Cut(string(got[0].Data), "\r\n\r\n")
	assert.NotContains(t, head, "bob@example.org")
	assert.NotContains(t, head, "dave@example.org")
	assert.NotContains(t, head, "shop.cat@sl.example", "SimpleLogin writes the alias")
	m, err := netmail.ReadMessage(bytes.NewReader(got[0].Data))
	require.NoError(t, err)
	to, err := m.Header.AddressList("To")
	require.NoError(t, err)
	require.Len(t, to, 1)
	assert.Equal(t, "Bob", to[0].Name)

	// A recipient SimpleLogin gives no reverse alias stops the send.
	d, err = e.s.NewDraft(bg, e.acc.ID, "new", 0)
	require.NoError(t, err)
	d.To, d.Subject = []string{"premium@example.org"}, "x"
	d, err = e.s.SaveDraft(bg, d)
	require.NoError(t, err)
	d, err = e.s.SetDraftSimpleLoginAlias(bg, d.ID, shop, d.Revision)
	require.NoError(t, err)
	err = e.s.Send(bg, d.ID)
	assert.ErrorIs(t, err, ErrSimpleLoginRecipient)
	var slErr *SimpleLoginError
	assert.True(t, errors.As(err, &slErr), "SimpleLogin's reason comes with it")
	assert.Zero(t, e.count(t, "SELECT count(*) FROM outbox WHERE draft_id = ?", d.ID), "nothing queued")

	// Off, a draft from an alias is not sent at all.
	_, err = e.s.SetSimpleLogin(bg, SimpleLoginSetup{BaseURL: sl.URL})
	require.NoError(t, err)
	d.To = []string{"bob@example.org"}
	d, err = e.s.SaveDraft(bg, d)
	require.NoError(t, err)
	assert.ErrorIs(t, e.s.Send(bg, d.ID), ErrSimpleLoginOff)
}

// Mail synced before Godwit fetched SimpleLogin's headers is told by its
// From (a reverse-alias domain) and its To (an alias) once the integration
// knows both.
func TestSimpleLoginBackfill(t *testing.T) {
	e, sl, _ := simpleLoginEnv(t)
	e.put(t, "INBOX", eml("old@x", `"Eve - eve at example.net" <eve_at_example_net_q@`+simplelogintest.ReverseDomain+`>`, "shop.cat@sl.example", "Old", day, "old"))
	e.put(t, "INBOX", eml("plain@x", "eve@example.net", "alice@example.com", "Plain", day, "plain"))
	e.sync(t)
	assert.Zero(t, e.count(t, "SELECT count(*) FROM simplelogin_mail"))
	e.enableSimpleLogin(t, sl)
	rows := e.rows(t, "SELECT message_id, alias, sender_name, sender_email FROM simplelogin_mail")
	require.Len(t, rows, 1)
	assert.Equal(t, []any{e.idOf(t, "old@x"), "shop.cat@sl.example", "Eve", ""},
		[]any{store.Int(rows[0][0]), store.Str(rows[0][1]), store.Str(rows[0][2]), store.Str(rows[0][3])})
	f, err := e.s.GetSimpleLoginForward(bg, e.idOf(t, "old@x"))
	require.NoError(t, err)
	assert.True(t, f.Trusted)
	assert.True(t, slices.ContainsFunc(sl.Requests(), func(r string) bool { return strings.HasPrefix(r, "GET /api/v2/aliases") }))
}

// The mail SimpleLogin forwarded shows as a mailbox of its account, whole
// and per alias, as an identity's does (ADR 0052): also by default, only
// takes it out of the inbox (the unified inbox keeps it), off hides it.
func TestSimpleLoginMailbox(t *testing.T) {
	e, sl, _ := simpleLoginEnv(t)
	e.put(t, "INBOX", eml("fw@x", slForward, "shop.cat@sl.example", "Your order", day, "shipped",
		"X-SimpleLogin-Type: Forward", "X-SimpleLogin-Envelope-To: shop.cat@sl.example"))
	e.put(t, "INBOX", eml("plain@x", "carol@example.org", "alice@example.com", "Hello", day, "hi"))
	e.sync(t)
	e.enableSimpleLogin(t, sl)
	inbox := e.folderID(t, "INBOX")
	fw, plain := e.threadOf(t, "fw@x"), e.threadOf(t, "plain@x")
	list := func(v View) []int64 {
		t.Helper()
		p, err := e.s.ListThreads(bg, v, "", 50)
		require.NoError(t, err)
		return threadIDs(t, p)
	}
	unread := func() (in, hidden int) {
		t.Helper()
		fs, err := e.s.ListFolders(bg, e.acc.ID)
		require.NoError(t, err)
		for _, f := range fs {
			if f.ID == inbox {
				return f.Unread, f.MailboxUnread
			}
		}
		return 0, 0
	}

	st, err := e.s.SimpleLogin(bg)
	require.NoError(t, err)
	assert.Equal(t, MailboxAlso, st.Mailbox, "the default")
	boxes, err := e.s.SimpleLoginMailboxes(bg)
	require.NoError(t, err)
	assert.Equal(t, []SimpleLoginBox{{AccountID: e.acc.ID, Unread: 1}, {AccountID: e.acc.ID, Alias: "shop.cat@sl.example", Name: "Shop", Unread: 1}}, boxes)
	assert.Equal(t, []int64{fw}, list(SimpleLoginView(e.acc.ID, "")))
	assert.Equal(t, []int64{fw}, list(SimpleLoginView(e.acc.ID, "shop.cat@sl.example")))
	assert.Empty(t, list(SimpleLoginView(e.acc.ID, "other@sl.example")))
	assert.ElementsMatch(t, []int64{fw, plain}, list(View{FolderID: inbox}), "also: the inbox keeps it")
	in, hidden := unread()
	assert.Equal(t, 2, in)
	assert.Zero(t, hidden)

	_, err = e.s.SetSimpleLoginMailbox(bg, MailboxOnly)
	require.NoError(t, err)
	assert.Equal(t, []int64{plain}, list(View{FolderID: inbox}), "only: it leaves the inbox")
	assert.ElementsMatch(t, []int64{fw, plain}, list(View{Unified: "inbox"}), "the unified inbox keeps it")
	in, hidden = unread()
	assert.Equal(t, 1, in)
	assert.Equal(t, 1, hidden, "counted for the unified inbox")
	n, err := e.s.MarkAllAsRead(bg, SimpleLoginView(e.acc.ID, "shop.cat@sl.example"))
	require.NoError(t, err)
	assert.Equal(t, 1, n)

	_, err = e.s.SetSimpleLoginMailbox(bg, MailboxOff)
	require.NoError(t, err)
	boxes, err = e.s.SimpleLoginMailboxes(bg)
	require.NoError(t, err)
	assert.Empty(t, boxes)
	assert.Empty(t, list(SimpleLoginView(e.acc.ID, "")))
	assert.ElementsMatch(t, []int64{fw, plain}, list(View{FolderID: inbox}))
	_, err = e.s.SetSimpleLoginMailbox(bg, "sometimes")
	assert.Error(t, err)
}

// Lists, conversations and messages show SimpleLogin's mail as the people
// in it: a forward's real sender and alias (its From stays the reverse
// alias, and it is never the user's own, even from the user's address),
// mail sent from an alias to the people its reverse aliases stand for.
func TestSimpleLoginShown(t *testing.T) {
	e := newSendEnv(t, true)
	sl := simplelogintest.Start(t, "sl-key-0123456789", "alice@example.com")
	shop := sl.AddAlias("shop.cat@sl.example", "Shop", "alice@example.com")
	e.put(t, "INBOX", eml("fw@x", slForward, "shop.cat@sl.example", "Your order", day, "shipped",
		"X-SimpleLogin-Type: Forward", "X-SimpleLogin-Envelope-To: shop.cat@sl.example"))
	// The user wrote to their own alias from their own address: SimpleLogin's forward is still received mail.
	e.put(t, "INBOX", eml("self@x", `"Alice - alice at example.com" <alice_at_example_com_q@`+simplelogintest.ReverseDomain+`>`, "shop.cat@sl.example", "Note to self", day, "me",
		"X-SimpleLogin-Type: Forward", "X-SimpleLogin-Envelope-To: shop.cat@sl.example"))
	e.sync(t)
	e.enableSimpleLogin(t, sl)

	msgs, err := e.s.ListMessages(bg, View{FolderID: e.folderID(t, "INBOX")}, "", 50)
	require.NoError(t, err)
	byID := map[int64]MessageSummary{}
	for _, m := range msgs.Items {
		byID[m.ID] = m
	}
	m := byID[e.idOf(t, "fw@x")]
	require.NotNil(t, m.Via)
	assert.Equal(t, SimpleLoginVia{Alias: "shop.cat@sl.example", SenderName: "Bob Smith"}, *m.Via)
	assert.Equal(t, "Bob Smith", m.FromName)
	assert.Equal(t, "bob_at_example_org_x1@"+simplelogintest.ReverseDomain, mail.AddrKey(m.From), "From stays the reverse alias")

	page, err := e.s.ListThreads(bg, View{Unified: "inbox"}, "", 50)
	require.NoError(t, err)
	for _, th := range page.Items {
		assert.NotEmpty(t, th.From, "a forward is not the user's own: %s", th.Subject)
		assert.Equal(t, 1, th.Unread, th.Subject)
		if th.ID == e.threadOf(t, "fw@x") {
			assert.Equal(t, []string{"Bob Smith"}, th.Participants)
		}
	}

	d, err := e.s.NewDraft(bg, e.acc.ID, "new", 0)
	require.NoError(t, err)
	d.To, d.Subject, d.HTML = []string{"Dave <dave@example.org>"}, "hello", "<p>hi</p>"
	d, err = e.s.SaveDraft(bg, d)
	require.NoError(t, err)
	d, err = e.s.SetDraftSimpleLoginAlias(bg, d.ID, shop, d.Revision)
	require.NoError(t, err)
	require.NoError(t, e.s.Send(bg, d.ID))
	e.clock.Advance(UndoSendWindow)
	e.sync(t)
	e.sync(t)
	sent, err := e.s.ListMessages(bg, View{FolderID: e.folderID(t, "Sent")}, "", 50)
	require.NoError(t, err)
	require.Len(t, sent.Items, 1)
	assert.Equal(t, []string{"Dave <dave@example.org>"}, sent.Items[0].To, "the reverse alias shows as the person")
	th, err := e.s.GetThread(bg, sent.Items[0].ThreadID)
	require.NoError(t, err)
	assert.Equal(t, []string{"Dave <dave@example.org>"}, th.Messages[0].To)
}

// An alias picked from another account's draft moves the draft and binds
// the alias in one write: when the alias cannot be bound, the draft stays on
// its account, never left on the other account's own address, from where a
// send would show the user's real address to the recipients (#1080).
func TestSimpleLoginAliasFromOtherAccount(t *testing.T) {
	e, sl, _ := simpleLoginEnv(t)
	other := e.addAccount(t, "other@example.com")
	elsewhere := sl.AddAlias("elsewhere@sl.example", "Elsewhere", "other@example.com")
	e.enableSimpleLogin(t, sl)

	d, err := e.s.NewDraft(bg, e.acc.ID, "new", 0)
	require.NoError(t, err)
	d.To, d.Subject, d.HTML = []string{"bob@example.org"}, "hello", "<p>hi</p>"
	d, err = e.s.SaveDraft(bg, d)
	require.NoError(t, err)
	unchanged := func(t *testing.T) {
		t.Helper()
		got, err := e.s.GetDraft(bg, d.ID)
		require.NoError(t, err)
		assert.Equal(t, e.acc.ID, got.AccountID, "still on its account")
		assert.Equal(t, d.Revision, got.Revision, "nothing written")
		assert.Empty(t, got.SimpleLoginAlias)
	}

	_, err = e.s.SetDraftFromSimpleLoginAlias(bg, d.ID, e.acc.ID, elsewhere, d.Revision)
	assert.ErrorIs(t, err, ErrSimpleLoginMailbox, "alice is no mailbox of that alias")
	unchanged(t)
	_, err = e.s.SetDraftFromSimpleLoginAlias(bg, d.ID, other.ID, elsewhere, d.Revision-1)
	assert.ErrorIs(t, err, ErrStaleDraft)
	unchanged(t)

	// The integration turned off before the alias is bound: the move does not happen either.
	_, err = e.s.SetSimpleLogin(bg, SimpleLoginSetup{BaseURL: sl.URL})
	require.NoError(t, err)
	_, err = e.s.SetDraftFromSimpleLoginAlias(bg, d.ID, other.ID, elsewhere, d.Revision)
	assert.ErrorIs(t, err, ErrSimpleLoginOff)
	unchanged(t)

	e.enableSimpleLogin(t, sl)
	got, err := e.s.SetDraftFromSimpleLoginAlias(bg, d.ID, other.ID, elsewhere, d.Revision)
	require.NoError(t, err)
	assert.Equal(t, other.ID, got.AccountID)
	assert.Equal(t, d.Revision+1, got.Revision, "one write")
	assert.Equal(t, "elsewhere@sl.example", got.SimpleLoginAlias)
	assertFrom(t, got.From, "Elsewhere", "elsewhere@sl.example")

	// Already on that account's own address: only the alias changes, the signature stays.
	got, err = e.s.SetDraftSimpleLoginAlias(bg, d.ID, 0, got.Revision)
	require.NoError(t, err)
	got, err = e.s.SetDraftSignature(bg, d.ID, 0, got.Revision)
	require.NoError(t, err)
	body := got.HTML
	got, err = e.s.SetDraftFromSimpleLoginAlias(bg, d.ID, other.ID, elsewhere, got.Revision)
	require.NoError(t, err)
	assert.Equal(t, "elsewhere@sl.example", got.SimpleLoginAlias)
	assert.Equal(t, body, got.HTML, "the account's signature is not put back")
}
