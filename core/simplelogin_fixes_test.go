package core

import (
	"testing"

	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/simplelogin/simplelogintest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDraftFromAliasAtomic(t *testing.T) {
	env, server, shop := simpleLoginEnv(t)
	other := env.addAccount(t, "other@example.com")
	oldAlias := server.AddAlias("old@sl.example", "", other.Email)
	env.enableSimpleLogin(t, server)
	requests := len(server.Requests())
	draft, err := env.s.NewDraft(bg, other.ID, "new", 0)
	require.NoError(t, err)
	draft, err = env.s.SetDraftSimpleLoginAlias(bg, draft.ID, oldAlias, draft.Revision)
	require.NoError(t, err)
	draft.Subject, draft.HTML = "order", "<p>keep this</p>"
	draft.To, draft.Cc, draft.Bcc = []string{"shop@example.org"}, []string{"copy@example.org"}, []string{"bcc@example.org"}
	draft.ReplyTo = "replies@example.org"
	draft, err = env.s.SaveDraft(withProgram(bg), draft)
	require.NoError(t, err)
	unchanged := func() {
		t.Helper()
		got, err := env.s.GetDraft(bg, draft.ID)
		require.NoError(t, err)
		require.Equal(t, draft, got)
	}
	for _, bad := range []struct {
		account, alias, revision int64
		want                     error
	}{
		{other.ID, shop, draft.Revision, ErrSimpleLoginMailbox},
		{env.acc.ID, 0, draft.Revision, ErrSimpleLoginAliasNotFound},
		{env.acc.ID, 99999, draft.Revision, ErrSimpleLoginAliasNotFound},
		{env.acc.ID, shop, draft.Revision - 1, ErrStaleDraft},
	} {
		_, err := env.s.SetDraftFromSimpleLoginAlias(bg, draft.ID, bad.account, bad.alias, bad.revision)
		require.ErrorIs(t, err, bad.want)
		unchanged()
	}
	_, err = env.s.db.Execute(bg, `CREATE TRIGGER reject_alias BEFORE INSERT ON simplelogin_drafts BEGIN SELECT RAISE(ABORT, 'alias failed'); END`)
	require.NoError(t, err)
	_, err = env.s.SetDraftFromSimpleLoginAlias(bg, draft.ID, env.acc.ID, shop, draft.Revision)
	require.ErrorContains(t, err, "alias failed")
	unchanged()
	_, err = env.s.db.Execute(bg, "DROP TRIGGER reject_alias")
	require.NoError(t, err)
	got, err := env.s.SetDraftFromSimpleLoginAlias(bg, draft.ID, env.acc.ID, shop, draft.Revision)
	require.NoError(t, err)
	assert.Equal(t, draft.Revision+1, got.Revision)
	assert.True(t, got.FromProgram)
	assert.Equal(t, env.acc.ID, got.AccountID)
	assert.Zero(t, got.IdentityID)
	assert.Equal(t, "shop.cat@sl.example", got.SimpleLoginAlias)
	assertFrom(t, got.From, "Shop", got.SimpleLoginAlias)
	assert.Equal(t, draft.ReplyTo, got.ReplyTo)
	assert.Equal(t, draft.To, got.To)
	assert.Equal(t, draft.Cc, got.Cc)
	assert.Equal(t, draft.Bcc, got.Bcc)
	assert.Equal(t, draft.Subject, got.Subject)
	body, _, signature := mail.SplitDraft(got.HTML)
	assert.Equal(t, draft.HTML, body)
	assert.Contains(t, signature, "Godwit")
	assert.Len(t, server.Requests(), requests)
}

func TestDraftFromAliasReply(t *testing.T) {
	env, server, shop := simpleLoginEnv(t)
	env.enableSimpleLogin(t, server)
	signature, err := env.s.CreateSignature(bg, "Team")
	require.NoError(t, err)
	_, err = env.s.UpdateSignature(bg, signature.ID, SignaturePatch{HTML: new("Team signature")})
	require.NoError(t, err)
	group, err := env.s.AddIdentity(bg, env.acc.ID, IdentityInput{
		Email: "team@example.org", Mailbox: MailboxAlso, ReplyTo: "team-replies@example.org", SignatureID: signature.ID,
	})
	require.NoError(t, err)
	env.put(t, "INBOX", eml("alias-reply@x", "Pat <pat@example.org>", env.acc.Email, "order", day, "quote"))
	env.sync(t)
	for _, manual := range []bool{false, true} {
		draft, err := env.s.NewDraft(bg, env.acc.ID, "reply", env.idOf(t, "alias-reply@x"))
		require.NoError(t, err)
		draft.Cc = []string{"copy@example.org"}
		wantReply := ""
		if manual {
			draft.Cc = append(draft.Cc, group.Email)
			wantReply = "personal@example.org"
			draft.ReplyTo = wantReply
		}
		draft, err = env.s.SaveDraft(bg, draft)
		require.NoError(t, err)
		before, err := env.s.SetDraftFrom(bg, draft.ID, env.acc.ID, group.ID, draft.Revision)
		require.NoError(t, err)
		require.Contains(t, before.Cc, group.Email)
		require.NotEmpty(t, before.ReplyTo)
		require.Contains(t, before.HTML, "Team signature")
		_, err = env.s.SetDraftFromSimpleLoginAlias(bg, before.ID, env.acc.ID, 99999, before.Revision)
		require.ErrorIs(t, err, ErrSimpleLoginAliasNotFound)
		stored, err := env.s.GetDraft(bg, before.ID)
		require.NoError(t, err)
		require.Equal(t, before, stored)
		after, err := env.s.SetDraftFromSimpleLoginAlias(bg, before.ID, env.acc.ID, shop, before.Revision)
		require.NoError(t, err)
		assert.Equal(t, before.Revision+1, after.Revision)
		assert.Zero(t, after.IdentityID)
		assert.Equal(t, "shop.cat@sl.example", after.SimpleLoginAlias)
		assert.Equal(t, draft.Cc, after.Cc)
		assert.Equal(t, wantReply, after.ReplyTo)
		assert.Equal(t, draft.SourceMessageID, after.SourceMessageID)
		_, quote, sig := mail.SplitDraft(after.HTML)
		assert.Contains(t, quote, "quote")
		assert.Contains(t, sig, "Godwit")
		assert.NotContains(t, sig, "Team signature")
	}
}

func TestDraftFromAliasKeepsSignatureAndReplacesRelay(t *testing.T) {
	env, server, shop := simpleLoginEnv(t)
	env.enableSimpleLogin(t, server)
	draft, err := env.s.NewDraft(bg, env.acc.ID, "new", 0)
	require.NoError(t, err)
	draft, err = env.s.SetDraftSignature(bg, draft.ID, 0, draft.Revision)
	require.NoError(t, err)
	_, err = env.s.db.Execute(bg, "INSERT INTO apple_relay_drafts(draft_id, alias) VALUES (?, ?)", draft.ID, "relay@icloud.com")
	require.NoError(t, err)
	_, err = env.s.SetDraftFromSimpleLoginAlias(bg, draft.ID, env.acc.ID, shop, draft.Revision-1)
	require.ErrorIs(t, err, ErrStaleDraft)
	before, err := env.s.GetDraft(bg, draft.ID)
	require.NoError(t, err)
	require.True(t, before.AppleRelay)
	got, err := env.s.SetDraftFromSimpleLoginAlias(bg, draft.ID, env.acc.ID, shop, draft.Revision)
	require.NoError(t, err)
	assert.Equal(t, draft.HTML, got.HTML)
	assert.Equal(t, draft.Revision+1, got.Revision)
	assert.False(t, got.AppleRelay)
	assert.Equal(t, "shop.cat@sl.example", got.SimpleLoginAlias)
}

// Another signature keeps the draft's SimpleLogin alias: only a From picked
// elsewhere unbinds it (ADR 0053).
func TestSimpleLoginSignatureKeepsAlias(t *testing.T) {
	e, sl, shop := simpleLoginEnv(t)
	e.enableSimpleLogin(t, sl)
	sig, err := e.s.CreateSignature(bg, "Other")
	require.NoError(t, err)
	d, err := e.s.NewDraft(bg, e.acc.ID, "new", 0)
	require.NoError(t, err)
	d, err = e.s.SetDraftSimpleLoginAlias(bg, d.ID, shop, d.Revision)
	require.NoError(t, err)
	d, err = e.s.SetDraftSignature(bg, d.ID, sig.ID, d.Revision)
	require.NoError(t, err)
	assert.Equal(t, "shop.cat@sl.example", d.SimpleLoginAlias)
	_, err = e.s.SetDraftSignature(bg, d.ID, sig.ID, d.Revision-1)
	assert.ErrorIs(t, err, ErrStaleDraft)
	d, err = e.s.GetDraft(bg, d.ID)
	require.NoError(t, err)
	assert.Equal(t, "shop.cat@sl.example", d.SimpleLoginAlias, "a stale change binds nothing")
}

// The hourly refresh announces a change only when the cache changed, and
// an announced one leaves the reply cache's facts as they are: they read
// no SimpleLogin table.
func TestSimpleLoginRefreshQuietWhenUnchanged(t *testing.T) {
	e, sl, _ := simpleLoginEnv(t)
	e.enableSimpleLogin(t, sl)
	ch, unsub := e.s.Subscribe()
	defer unsub()
	require.NoError(t, e.s.refreshSimpleLogin(bg))
	assert.Empty(t, ofType(collect(ch), events.SimpleLoginChanged), "nothing changed")
	sl.AddAlias("new@sl.example", "", "alice@example.com")
	require.NoError(t, e.s.refreshSimpleLogin(bg))
	assert.Len(t, ofType(collect(ch), events.SimpleLoginChanged), 1, "a new alias")

	j := newJournal(1)
	since := j.gen
	j.record(events.Event{Type: events.SimpleLoginChanged})
	_, threads, full := j.replyChanges(since)
	assert.False(t, full, "no full read of the reply cache")
	assert.Empty(t, threads)
}

// The stored API key never goes to another host: a new address without a
// key is refused while on, and drops the stored key while off.
func TestSimpleLoginKeyStaysWithItsHost(t *testing.T) {
	e, sl, _ := simpleLoginEnv(t)
	e.enableSimpleLogin(t, sl)
	other := simplelogintest.Start(t, "other-key-0123456789", "alice@example.com")
	_, err := e.s.SetSimpleLogin(bg, SimpleLoginSetup{Enabled: true, BaseURL: other.URL})
	assert.ErrorIs(t, err, ErrSimpleLoginOff)
	assert.Empty(t, other.Requests(), "the key was not sent to the new host")
	st, err := e.s.SimpleLogin(bg)
	require.NoError(t, err)
	assert.True(t, st.Enabled && st.KeySet, "nothing changed")
	assert.Equal(t, sl.URL, st.BaseURL)

	st, err = e.s.SetSimpleLogin(bg, SimpleLoginSetup{BaseURL: other.URL})
	require.NoError(t, err)
	assert.False(t, st.KeySet, "off on a new address: the old key goes")
	_, err = e.s.SetSimpleLogin(bg, SimpleLoginSetup{Enabled: true, BaseURL: other.URL})
	assert.ErrorIs(t, err, ErrSimpleLoginOff)
	assert.Empty(t, other.Requests())
	st, err = e.s.SetSimpleLogin(bg, SimpleLoginSetup{Enabled: true, BaseURL: other.URL, APIKey: other.Key})
	require.NoError(t, err)
	assert.True(t, st.Enabled)
}

// A forward whose From at SimpleLogin's domain failed the receiver's
// authentication is not SimpleLogin's: its headers, Original-From included,
// are the sender's own, so it is not believed.
func TestSimpleLoginForgedForwardNotTrusted(t *testing.T) {
	e, sl, _ := simpleLoginEnv(t)
	from := `"x" <x_at_y_q@` + simplelogintest.ReverseDomain + `>`
	auth := "Authentication-Results: mx.receiver.test; dmarc=fail (p=quarantine) header.from=" + simplelogintest.ReverseDomain + "\r\n" +
		"Received: from attacker.invalid by mx.receiver.test; Thu, 29 Oct 2026 00:00:00 +0000\r\n"
	e.put(t, "INBOX", auth+eml("forged@x", from, "alice@example.com", "Wire", day, "pay now",
		"X-SimpleLogin-Type: Forward", "X-SimpleLogin-Envelope-To: shop.cat@sl.example", "X-SimpleLogin-Original-From: CEO <ceo@company.example>"))
	e.put(t, "INBOX", eml("real@x", from, "shop.cat@sl.example", "Order", day, "shipped",
		"X-SimpleLogin-Type: Forward", "X-SimpleLogin-Envelope-To: shop.cat@sl.example", "X-SimpleLogin-Original-From: Bob <bob@example.org>"))
	e.sync(t)
	e.enableSimpleLogin(t, sl)
	f, err := e.s.GetSimpleLoginForward(bg, e.idOf(t, "forged@x"))
	require.NoError(t, err)
	assert.False(t, f.Trusted, "authentication failed")
	require.NoError(t, e.s.SetMessageSecurity(bg, []int64{e.idOf(t, "forged@x")}, "manual_safe"))
	f, err = e.s.GetSimpleLoginForward(bg, e.idOf(t, "forged@x"))
	require.NoError(t, err)
	assert.False(t, f.Trusted, "the user's verdict on the mail does not make SimpleLogin its sender")
	f, err = e.s.GetSimpleLoginForward(bg, e.idOf(t, "real@x"))
	require.NoError(t, err)
	assert.True(t, f.Trusted, "no verdict against it")
	msgs, err := e.s.ListMessages(bg, View{FolderID: e.folderID(t, "INBOX")}, "", 50)
	require.NoError(t, err)
	for _, m := range msgs.Items {
		if m.ID == e.idOf(t, "forged@x") {
			assert.Nil(t, m.Via, "not shown as through an alias")
		}
	}
}

// A reverse alias shows as its person with the address SimpleLogin keeps
// for the contact and the name a forward gave, though the forward names no
// address (no Original-From).
func TestSimpleLoginPeopleMergesFields(t *testing.T) {
	e, sl, shop := simpleLoginEnv(t)
	e.enableSimpleLogin(t, sl)
	_, err := e.s.ReverseAliasFor(bg, shop, "bob@example.org")
	require.NoError(t, err)
	ra := simplelogintest.ReverseAlias(shop, "bob@example.org")
	e.put(t, "INBOX", eml("fw@x", `"Bob Smith" <`+ra+`>`, "shop.cat@sl.example", "Order", day, "shipped",
		"X-SimpleLogin-Type: Forward", "X-SimpleLogin-Envelope-To: shop.cat@sl.example"))
	e.sync(t)
	got, err := e.s.simpleLoginPeople(bg, []string{ra})
	require.NoError(t, err)
	assert.Equal(t, slPerson{name: "Bob Smith", email: "bob@example.org"}, got[ra])
}

// A send of a revision the draft has left behind makes no SimpleLogin
// contact for the later revision's recipients: it is ErrStaleDraft before
// anything reaches SimpleLogin (#1083).
func TestSimpleLoginStaleSendMakesNoContact(t *testing.T) {
	e, sl, shop := simpleLoginEnv(t)
	e.enableSimpleLogin(t, sl)

	d, err := e.s.NewDraft(bg, e.acc.ID, "new", 0)
	require.NoError(t, err)
	d.To, d.Subject, d.HTML = []string{"bob@example.org"}, "hello", "<p>hi</p>"
	d, err = e.s.SaveDraft(bg, d)
	require.NoError(t, err)
	d, err = e.s.SetDraftSimpleLoginAlias(bg, d.ID, shop, d.Revision)
	require.NoError(t, err)
	stale := d.Revision
	d.To = []string{"carol@example.org"}
	d, err = e.s.SaveDraft(bg, d)
	require.NoError(t, err)
	require.NotEqual(t, stale, d.Revision)

	before := countRequests(sl, "POST /api/aliases/")
	cached := e.count(t, "SELECT count(*) FROM simplelogin_contacts")
	assert.ErrorIs(t, e.s.SendRevision(bg, d.ID, stale), ErrStaleDraft)
	assert.Equal(t, before, countRequests(sl, "POST /api/aliases/"), "no contact for the later revision's recipient")
	assert.Equal(t, cached, e.count(t, "SELECT count(*) FROM simplelogin_contacts"), "nothing cached")
	assert.Zero(t, e.count(t, "SELECT count(*) FROM outbox WHERE draft_id = ?", d.ID), "nothing queued")

	// The current revision still makes its missing contact and is queued.
	require.NoError(t, e.s.SendRevision(bg, d.ID, d.Revision))
	assert.Equal(t, before+1, countRequests(sl, "POST /api/aliases/"))
	assert.Equal(t, 1, e.count(t, "SELECT count(*) FROM outbox WHERE draft_id = ?", d.ID))
}
