package webui

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/core/simplelogin/simplelogintest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestComposeAliasFailureRequiresConfirmation(t *testing.T) {
	fixture := newFixture(t, coretest.WithoutAutoSync())
	ctx := fixture.ctx(1)
	service := fixture.e.Svc
	other := fixture.e.AddAccount(t, "other@example.com")
	_, err := service.UpdateAccount(ctx, other.ID, core.AccountPatch{Signature: ptr("Other signature")})
	require.NoError(t, err)
	server := simplelogintest.Start(t, "sl-key-0123456789", fixture.acc.Email)
	shop := server.AddAlias("shop.cat@sl.example", "Shop", fixture.acc.Email)
	_, err = service.SetSimpleLogin(ctx, core.SimpleLoginSetup{Enabled: true, BaseURL: server.URL, APIKey: server.Key})
	require.NoError(t, err)
	draft, err := service.NewDraft(ctx, other.ID, "new", 0)
	require.NoError(t, err)
	fixture.c.Attach(1, draft.ID)
	state, err := fixture.page.Load(ctx)
	require.NoError(t, err)
	require.Equal(t, other.Email, state.FromAddress)
	edit := ComposeEdit{Revision: state.Revision, Subject: "order", Body: "<p>first edit</p>", To: []string{"bob@example.com"},
		Cc: []string{"cc@example.org"}, ReplyTo: "me@example.org"}
	saved, err := fixture.page.Save(ctx, edit)
	require.NoError(t, err)
	before := fixture.stored(t, draft.ID)
	require.Equal(t, saved.Revision, before.Revision)
	require.Contains(t, before.HTML, "Other signature")
	_, err = service.SetSimpleLogin(ctx, core.SimpleLoginSetup{BaseURL: server.URL})
	require.NoError(t, err)
	_, err = fixture.page.SetAlias(ctx, fixture.acc.ID, shop, saved.Revision)
	require.ErrorIs(t, err, core.ErrSimpleLoginOff)
	assert.EqualError(t, err, "error.simplelogin_off")
	require.Equal(t, before, fixture.stored(t, draft.ID))
	current, err := fixture.page.Latest(ctx)
	require.NoError(t, err)
	assert.Equal(t, other.Email, current.FromAddress)
	assert.Equal(t, "error.simplelogin_off", current.FromError)
	assert.Contains(t, current.SignatureHTML, "Other signature")
	edit.Revision, edit.Body = saved.Revision, "<p>second edit</p>"
	next, err := fixture.page.Save(ctx, edit)
	require.NoError(t, err)
	require.False(t, next.Conflict)
	stored := fixture.stored(t, draft.ID)
	require.Contains(t, stored.HTML, "second edit")
	require.Contains(t, stored.HTML, "Other signature")
	require.Equal(t, other.ID, stored.AccountID)
	for _, attempt := range []struct {
		digest string
		at     int64
	}{{}, {"warning", 0}, {"", time.Now().Add(time.Hour).UnixMilli()}} {
		result, err := fixture.page.Send(ctx, next.Revision, attempt.digest, attempt.at)
		require.NoError(t, err)
		assert.False(t, result.Sent)
		assert.NotEmpty(t, result.FromError)
	}
	for _, bad := range []struct {
		revision int64
		address  string
	}{{saved.Revision, other.Email}, {next.Revision, fixture.acc.Email}} {
		confirmation, err := fixture.page.ConfirmFrom(ctx, bad.revision, bad.address)
		require.NoError(t, err)
		assert.True(t, confirmation.Conflict)
		result, err := fixture.page.Send(ctx, next.Revision, "", 0)
		require.NoError(t, err)
		assert.False(t, result.Sent)
		assert.NotEmpty(t, result.FromError)
	}
	confirmed, err := fixture.page.ConfirmFrom(ctx, next.Revision, other.Email)
	require.NoError(t, err)
	require.Equal(t, next, confirmed)
	assert.Equal(t, stored, fixture.stored(t, draft.ID))
	assert.False(t, fixture.queued(t, draft.ID))
	assert.Empty(t, fixture.done)
	sent, err := fixture.page.Send(ctx, confirmed.Revision, "", 0)
	require.NoError(t, err)
	require.True(t, sent.Sent)
	items, err := service.ListOutbox(ctx, other.ID)
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, draft.ID, items[0].DraftID)
	items, err = service.ListOutbox(ctx, fixture.acc.ID)
	require.NoError(t, err)
	assert.Empty(t, items)
}

func TestComposeAliasSwitchAfterConflict(t *testing.T) {
	fixture := newFixture(t, coretest.WithoutAutoSync())
	ctx := fixture.ctx(1)
	service := fixture.e.Svc
	other := fixture.e.AddAccount(t, "other@example.com")
	_, err := service.UpdateAccount(ctx, fixture.acc.ID, core.AccountPatch{Signature: ptr("Alice signature")})
	require.NoError(t, err)
	server := simplelogintest.Start(t, "sl-key-0123456789", fixture.acc.Email)
	shop := server.AddAlias("shop.cat@sl.example", "Shop", fixture.acc.Email)
	_, err = service.SetSimpleLogin(ctx, core.SimpleLoginSetup{Enabled: true, BaseURL: server.URL, APIKey: server.Key})
	require.NoError(t, err)
	draft, err := service.NewDraft(ctx, other.ID, "new", 0)
	require.NoError(t, err)
	fixture.c.Attach(1, draft.ID)
	state, err := fixture.page.Load(ctx)
	require.NoError(t, err)
	file := filepath.Join(t.TempDir(), "notes.txt")
	require.NoError(t, os.WriteFile(file, []byte("order"), 0o600))
	_, err = service.AddAttachment(ctx, draft.ID, file, false)
	require.NoError(t, err)
	before := fixture.stored(t, draft.ID)
	conflicted, err := fixture.page.SetAlias(ctx, fixture.acc.ID, shop, state.Revision)
	require.NoError(t, err)
	require.True(t, conflicted.Conflict)
	require.Equal(t, before, fixture.stored(t, draft.ID))
	blocked, err := fixture.page.Send(ctx, before.Revision, "", 0)
	require.NoError(t, err)
	assert.NotEmpty(t, blocked.FromError)
	assert.False(t, blocked.Sent)
	changed, err := fixture.page.SetAlias(ctx, fixture.acc.ID, shop, before.Revision)
	require.NoError(t, err)
	require.False(t, changed.Conflict)
	assert.Equal(t, before.Revision+1, changed.Revision)
	assert.Equal(t, "shop.cat@sl.example", changed.FromAddress)
	assert.Contains(t, changed.SignatureHTML, "Alice signature")
	after := fixture.stored(t, draft.ID)
	assert.Equal(t, before.Attachments, after.Attachments)
	assert.Equal(t, fixture.acc.ID, after.AccountID)
	assert.Equal(t, changed.FromAddress, after.SimpleLoginAlias)
	assert.Equal(t, changed.Revision, after.Revision)
	assert.False(t, after.FromProgram)
	saved, err := fixture.page.Save(ctx, ComposeEdit{Body: "<p>keep</p>", Revision: changed.Revision})
	require.NoError(t, err)
	require.False(t, saved.Conflict)
	assert.Contains(t, fixture.stored(t, draft.ID).HTML, "Alice signature")
	_, err = service.SetSimpleLogin(ctx, core.SimpleLoginSetup{BaseURL: server.URL})
	require.NoError(t, err)
	latest, err := fixture.page.Latest(ctx)
	require.NoError(t, err)
	assert.Empty(t, latest.FromError)
	assert.Equal(t, int64(-1), latest.Alias)
	assert.Equal(t, "shop.cat@sl.example", latest.FromAddress)
}

// A reply, reply-all or forward of mail SimpleLogin forwarded opens with
// the alias it came through as From, with no action in the window (ADR
// 0053); the window lists the account's aliases, with when each last sent.
func TestComposeSimpleLoginReplyDefaultsToAlias(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	sl := simplelogintest.Start(t, "sl-key-0123456789", "alice@example.com")
	shop := sl.AddAlias("shop.cat@sl.example", "Shop", "alice@example.com")
	news := sl.AddAlias("news.cat@sl.example", "", "alice@example.com")
	_, err := f.e.Svc.SetSimpleLogin(ctx, core.SimpleLoginSetup{Enabled: true, BaseURL: sl.URL, APIKey: sl.Key})
	require.NoError(t, err)
	f.e.Deliver(t, f.acc.ID, "INBOX", coretest.Msg(`"Bob - bob at example.org" <bob_at_example_org_x@`+simplelogintest.ReverseDomain+`>`,
		"shop.cat@sl.example", "order", "shipped",
		coretest.Header("X-SimpleLogin-Type: Forward"), coretest.Header("X-SimpleLogin-Envelope-To: shop.cat@sl.example")))
	page, err := f.e.Svc.ListMessages(ctx, core.View{Unified: "inbox"}, "", 10)
	require.NoError(t, err)
	require.Len(t, page.Items, 1)

	for i, mode := range []string{"reply", "reply_all", "forward"} {
		d := f.draft(t, mode, page.Items[0].ID)
		f.c.Attach(i+1, d.ID)
		st, err := f.page.Load(f.ctx(i + 1))
		require.NoError(t, err, mode)
		assert.Equal(t, shop, st.Alias, "%s starts from the alias the mail came through", mode)
		require.Len(t, st.Accounts, 1)
		assert.True(t, st.Accounts[0].SimpleLogin)
		var ids []int64
		for _, a := range st.Accounts[0].Aliases {
			ids = append(ids, a.ID)
		}
		assert.ElementsMatch(t, []int64{shop, news}, ids)
	}

	// A new draft starts from the account; the alias it is then sent from
	// counts as used last.
	d := f.draft(t, "new", 0)
	f.c.Attach(9, d.ID)
	st, err := f.page.Load(f.ctx(9))
	require.NoError(t, err)
	assert.Zero(t, st.Alias)
	for _, a := range st.Accounts[0].Aliases {
		assert.Zero(t, a.LastSent, a.Email)
	}
}
