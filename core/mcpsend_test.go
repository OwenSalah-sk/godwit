package core

import (
	"bytes"
	"context"
	netmail "net/mail"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/core/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mcpSendEnv is newSyncEnv (no background sync: a queued mail stays in the
// outbox) with a draft to bob and 通过 MCP 发送 at level; window says whether
// a window can confirm (false: --headless).
func mcpSendEnv(t *testing.T, level string, window bool) (*syncEnv, Draft) {
	t.Helper()
	e := newSyncEnv(t)
	if window {
		WithUISession(t.Context(), e.s)
	}
	st, err := e.s.GetSettings(bg)
	require.NoError(t, err)
	st.MCPSend = level
	_, err = e.s.SetSettings(bg, st)
	require.NoError(t, err)
	d, err := e.s.NewDraft(bg, e.acc.ID, "new", 0)
	require.NoError(t, err)
	d.To, d.Subject, d.HTML = []string{"bob@example.com"}, "hello", "<p>hi</p>"
	d, err = e.s.SaveDraft(bg, d)
	require.NoError(t, err)
	return e, d
}

func (e *syncEnv) outboxLen(t *testing.T) int {
	t.Helper()
	out, err := e.s.ListOutbox(bg, e.acc.ID)
	require.NoError(t, err)
	return len(out)
}

func (e *syncEnv) pendingSends(t *testing.T) []MCPSend {
	t.Helper()
	ps, err := e.s.PendingMCPSends(bg)
	require.NoError(t, err)
	return ps
}

func TestMCPSendOff(t *testing.T) {
	for _, c := range []struct {
		name   string
		level  string
		window bool
		want   error
	}{{"off", MCPSendOff, true, ErrMCPSendOff}, {"headless confirm", MCPSendConfirm, false, ErrMCPSendNoUI}} {
		t.Run(c.name, func(t *testing.T) {
			e, d := mcpSendEnv(t, c.level, c.window)
			_, err := e.s.RequestMCPSend(bg, d.ID, d.Revision)
			require.ErrorIs(t, err, c.want)
			assert.Empty(t, e.pendingSends(t))
			assert.Zero(t, e.outboxLen(t))
		})
	}
}

// A backend without a window of its own offers 每次确认 while a ui client
// is connected to confirm it, and refuses again once none is (ADR 0038).
func TestMCPSendConfirmWhileUIConnected(t *testing.T) {
	e, d := mcpSendEnv(t, MCPSendConfirm, false)
	ctx, disconnect := context.WithCancel(bg)
	WithUISession(ctx, e.s)
	sent, err := e.s.RequestMCPSend(bg, d.ID, d.Revision)
	require.NoError(t, err)
	assert.False(t, sent)
	assert.Len(t, e.pendingSends(t), 1)

	disconnect()
	require.Eventually(t, func() bool { return !e.s.UIConnected() }, time.Second, time.Millisecond)
	_, err = e.s.RequestMCPSend(bg, d.ID, d.Revision)
	require.ErrorIs(t, err, ErrMCPSendNoUI)
}

// With no ui client connected, a backend that can post notifications keeps
// 每次确认's request waiting and notifies the user of it (ADR 0038); one that
// cannot post refuses it, as with no notifications at all. A connected ui
// client shows the request itself: nothing is notified.
func TestMCPSendConfirmNotifiesWithoutUI(t *testing.T) {
	e, d := mcpSendEnv(t, MCPSendConfirm, false)
	var notified []int64
	posts := true
	e.s.opts.NotifyMCPSend = func(id int64) bool {
		notified = append(notified, id)
		return posts
	}
	sent, err := e.s.RequestMCPSend(bg, d.ID, d.Revision)
	require.NoError(t, err)
	assert.False(t, sent)
	ps := e.pendingSends(t)
	require.Len(t, ps, 1)
	assert.Equal(t, []int64{ps[0].ID}, notified)
	assert.Zero(t, e.outboxLen(t))

	_, err = e.s.RequestMCPSend(bg, d.ID, d.Revision) // asked already: no second notification
	require.NoError(t, err)
	assert.Len(t, notified, 1)

	ctx, disconnect := context.WithCancel(bg)
	defer disconnect()
	WithUISession(ctx, e.s)
	d.Subject = "changed"
	d, err = e.s.SaveDraft(bg, d)
	require.NoError(t, err)
	_, err = e.s.RequestMCPSend(bg, d.ID, d.Revision)
	require.NoError(t, err)
	assert.Len(t, notified, 1, "a connected interface shows it")
	disconnect()
	require.Eventually(t, func() bool { return !e.s.UIConnected() }, time.Second, time.Millisecond)

	require.NoError(t, e.s.ResolveMCPSend(bg, e.pendingSends(t)[0].ID, false))
	posts = false
	_, err = e.s.RequestMCPSend(bg, d.ID, d.Revision)
	require.ErrorIs(t, err, ErrMCPSendNoUI)
	assert.Empty(t, e.pendingSends(t))
	assert.Zero(t, e.outboxLen(t))
}

func TestMCPSendConfirm(t *testing.T) {
	e, d := mcpSendEnv(t, MCPSendConfirm, true)
	evs, stop := e.s.bus.Subscribe()
	defer stop()
	sent, err := e.s.RequestMCPSend(bg, d.ID, d.Revision)
	require.NoError(t, err)
	assert.False(t, sent)
	assert.Equal(t, events.MCPSendsChanged, (<-evs).Type)
	_, err = e.s.RequestMCPSend(bg, d.ID, d.Revision) // the card's button clicked twice
	require.NoError(t, err)
	ps := e.pendingSends(t)
	require.Len(t, ps, 1)
	assert.Equal(t, d.ID, ps[0].Draft.ID)
	assert.Equal(t, "hello", ps[0].Draft.Subject)
	assert.Equal(t, "alice@example.com", ps[0].From)
	assert.Equal(t, []string{"bob@example.com"}, ps[0].FirstTime)
	assert.Zero(t, e.outboxLen(t))

	require.NoError(t, e.s.ResolveMCPSend(bg, ps[0].ID, true))
	assert.Equal(t, 1, e.outboxLen(t))
	assert.ErrorIs(t, e.s.ResolveMCPSend(bg, ps[0].ID, true), ErrInvalidState)
	assert.Equal(t, 1, e.outboxLen(t))
	assert.Empty(t, e.pendingSends(t))
	assert.Equal(t, [][]any{{"local_mcp", "send_draft", d.ID, "executed"}},
		e.rows(t, "SELECT source, tool, target_id, decision FROM audit_log WHERE source = 'local_mcp'"))
}

// Only the addresses the account never wrote to are marked first-time; one
// that wrote to the account is still new.
func TestMCPSendFirstTime(t *testing.T) {
	e, d := mcpSendEnv(t, MCPSendConfirm, true)
	day := "Mon, 05 Oct 2026 10:00:00 +0000"
	e.put(t, "Sent", eml("a@x", "alice@example.com", "Bob <BOB@example.com>", "earlier", day, "hi"))
	e.put(t, "INBOX", eml("b@x", "carol@example.com", "alice@example.com", "from carol", day, "hi"))
	e.sync(t)
	d.To, d.Cc = []string{"bob@example.com"}, []string{"Carol <carol@example.com>", "dave@example.com"}
	d, err := e.s.SaveDraft(bg, d)
	require.NoError(t, err)
	_, err = e.s.RequestMCPSend(bg, d.ID, d.Revision)
	require.NoError(t, err)
	assert.Equal(t, []string{"carol@example.com", "dave@example.com"}, e.pendingSends(t)[0].FirstTime)
}

// The confirmation shows Godwit's interface what accepting it mails, a
// program's placeholders restored as in the draft list (ADR 0043), while a
// program reading the request or the draft back still gets the placeholders
// and a notification shows only the subject as the program wrote it (#1084).
func TestMCPSendShownRestored(t *testing.T) {
	const card = "4111 1111 1111 1111"
	e, _ := mcpSendEnv(t, MCPSendConfirm, true)
	m, err := e.s.masker()
	require.NoError(t, err)
	p, err := m.Text(card)
	require.NoError(t, err)
	addr, err := m.Text("erin@example.com")
	require.NoError(t, err)
	api := WithExternalSource(bg, AuditMCP)
	d, err := e.s.NewDraft(api, e.acc.ID, "new", 0)
	require.NoError(t, err)
	d.To, d.Subject, d.HTML = []string{addr}, "Card "+p, "<p>Card "+p+"</p>"
	d, err = e.s.SaveDraft(api, d)
	require.NoError(t, err)
	_, err = e.s.RequestMCPSend(api, d.ID, d.Revision)
	require.NoError(t, err)

	ui := WithUISession(bg, e.s)
	ps, err := e.s.PendingMCPSends(ui)
	require.NoError(t, err)
	require.Len(t, ps, 1)
	list, err := e.s.ListDrafts(ui, e.acc.ID)
	require.NoError(t, err)
	shown := slices.DeleteFunc(list, func(x Draft) bool { return x.ID != d.ID })
	require.Len(t, shown, 1)
	assert.Equal(t, "Card "+card, ps[0].Draft.Subject)
	assert.Contains(t, ps[0].Draft.HTML, "Card "+card)
	assert.Equal(t, []string{"erin@example.com"}, ps[0].Draft.To)
	assert.Equal(t, []string{"erin@example.com"}, ps[0].FirstTime)
	assert.Equal(t, shown[0].Subject, ps[0].Draft.Subject, "the confirmation shows what the draft list shows")
	assert.Equal(t, shown[0].HTML, ps[0].Draft.HTML)
	assert.Equal(t, "Card "+p, ps[0].Subject, "a notification never shows the restored subject")

	back, err := e.s.PendingMCPSends(api)
	require.NoError(t, err)
	require.Len(t, back, 1)
	assert.Equal(t, "Card "+p, back[0].Draft.Subject, "a program never gets the value back")
	assert.Equal(t, []string{addr}, back[0].Draft.To)
	assert.Equal(t, []string{addr}, back[0].FirstTime)
	again, err := e.s.GetDraft(api, d.ID)
	require.NoError(t, err)
	assert.Equal(t, "Card "+p, again.Subject)

	require.NoError(t, e.s.ResolveMCPSend(ui, ps[0].ID, true))
	assert.Equal(t, ps[0].Draft.Subject, store.Str(e.rows(t, "SELECT subject FROM outbox")[0][0]), "what was confirmed is what is sent")
	assert.Equal(t, `["erin@example.com"]`, store.Str(e.rows(t, "SELECT rcpts FROM outbox")[0][0]))
}

// A draft whose placeholder cannot be restored is never sent, so it is never
// put to the user to confirm.
func TestMCPSendUnrestorableRefused(t *testing.T) {
	e, _ := mcpSendEnv(t, MCPSendConfirm, true)
	api := WithExternalSource(bg, AuditMCP)
	d, err := e.s.NewDraft(api, e.acc.ID, "new", 0)
	require.NoError(t, err)
	d.To, d.Subject = []string{"bob@example.com"}, "Card {{BANK_CARD_aaaaaaaaaaaa}}"
	d, err = e.s.SaveDraft(api, d)
	require.NoError(t, err)
	_, err = e.s.RequestMCPSend(api, d.ID, d.Revision)
	require.ErrorIs(t, err, ErrPlaceholder)
	assert.Empty(t, e.pendingSends(t))
}

func TestMCPSendReject(t *testing.T) {
	e, d := mcpSendEnv(t, MCPSendConfirm, true)
	_, err := e.s.RequestMCPSend(bg, d.ID, d.Revision)
	require.NoError(t, err)
	id := e.pendingSends(t)[0].ID
	require.NoError(t, e.s.ResolveMCPSend(bg, id, false))
	assert.ErrorIs(t, e.s.ResolveMCPSend(bg, id, true), ErrInvalidState)
	assert.Zero(t, e.outboxLen(t))
	_, err = e.s.GetDraft(bg, d.ID)
	assert.NoError(t, err, "the draft stays")
}

// A request goes stale when its draft changes or after ten minutes; then
// confirming it sends nothing.
func TestMCPSendStale(t *testing.T) {
	t.Run("draft changed", func(t *testing.T) {
		e, d := mcpSendEnv(t, MCPSendConfirm, true)
		_, err := e.s.RequestMCPSend(bg, d.ID, d.Revision)
		require.NoError(t, err)
		id := e.pendingSends(t)[0].ID
		d.Subject = "changed"
		_, err = e.s.SaveDraft(bg, d)
		require.NoError(t, err)
		assert.ErrorIs(t, e.s.ResolveMCPSend(bg, id, true), ErrStaleDraft)
		assert.Zero(t, e.outboxLen(t))
		assert.Empty(t, e.pendingSends(t))
	})
	t.Run("listed after the change", func(t *testing.T) {
		e, d := mcpSendEnv(t, MCPSendConfirm, true)
		_, err := e.s.RequestMCPSend(bg, d.ID, d.Revision)
		require.NoError(t, err)
		id := e.pendingSends(t)[0].ID
		d.Subject = "changed"
		_, err = e.s.SaveDraft(bg, d)
		require.NoError(t, err)
		assert.Empty(t, e.pendingSends(t))
		assert.ErrorIs(t, e.s.ResolveMCPSend(bg, id, true), ErrInvalidState)
		assert.Zero(t, e.outboxLen(t))
	})
	t.Run("ten minutes", func(t *testing.T) {
		e, d := mcpSendEnv(t, MCPSendConfirm, true)
		_, err := e.s.RequestMCPSend(bg, d.ID, d.Revision)
		require.NoError(t, err)
		id := e.pendingSends(t)[0].ID
		e.s.sendReqs[id].created = time.Now().Add(-mcpSendTTL)
		assert.ErrorIs(t, e.s.ResolveMCPSend(bg, id, true), ErrStaleDraft)
		assert.Zero(t, e.outboxLen(t))
		assert.Equal(t, [][]any{{"stale"}}, e.rows(t, "SELECT decision FROM audit_log WHERE source = 'local_mcp'"))
	})
}

func TestMCPSendWrongRevision(t *testing.T) {
	for _, level := range []string{MCPSendConfirm, MCPSendDirect} {
		t.Run(level, func(t *testing.T) {
			e, d := mcpSendEnv(t, level, true)
			for _, rev := range []int64{d.Revision - 1, d.Revision + 1, -1} {
				_, err := e.s.RequestMCPSend(bg, d.ID, rev)
				assert.ErrorIs(t, err, ErrStaleDraft, "revision %d", rev)
			}
			assert.Empty(t, e.pendingSends(t))
			assert.Zero(t, e.outboxLen(t))
		})
	}
}

func TestMCPSendDirect(t *testing.T) {
	e, d := mcpSendEnv(t, MCPSendDirect, false) // headless too
	evs, stop := e.s.bus.Subscribe()
	defer stop()
	sent, err := e.s.RequestMCPSend(bg, d.ID, d.Revision)
	require.NoError(t, err)
	assert.True(t, sent)
	assert.Equal(t, 1, e.outboxLen(t))
	assert.Empty(t, e.pendingSends(t))
	for len(evs) > 0 {
		assert.NotEqual(t, events.MCPSendsChanged, (<-evs).Type, "no approval")
	}
	assert.Equal(t, [][]any{{"local_mcp", "send_draft", d.ID, "direct"}},
		e.rows(t, "SELECT source, tool, target_id, decision FROM audit_log WHERE source = 'local_mcp'"))
}

// 直接发送 leaves a draft open in a compose window alone, as the draft
// list's Send and the confirmation do: its window may hold edits not saved yet.
func TestMCPSendDirectComposing(t *testing.T) {
	e, d := mcpSendEnv(t, MCPSendDirect, true)
	ui, cancel := context.WithCancel(bg)
	defer cancel()
	ui = WithUISession(ui, e.s) // the interface's connection
	require.NoError(t, e.s.SetComposeOpen(ui, []int64{d.ID}))
	sent, err := e.s.RequestMCPSend(bg, d.ID, d.Revision)
	require.ErrorIs(t, err, ErrMCPSendComposing)
	assert.False(t, sent)
	assert.Zero(t, e.outboxLen(t))

	// The interface gone, its windows go with it.
	cancel()
	require.Eventually(t, func() bool { return !e.s.IsComposeOpen(d.ID) }, 5*time.Second, 10*time.Millisecond)
}

// A direct send whose audit fails is still sent: the mail is queued.
func TestMCPSendDirectAuditFails(t *testing.T) {
	e, d := mcpSendEnv(t, MCPSendDirect, true)
	_, err := e.s.db.Execute(bg, `CREATE TRIGGER no_audit BEFORE INSERT ON audit_log BEGIN SELECT RAISE(ABORT, 'audit broken'); END`)
	require.NoError(t, err)
	sent, err := e.s.RequestMCPSend(bg, d.ID, d.Revision)
	require.NoError(t, err)
	assert.True(t, sent)
	assert.Equal(t, 1, e.outboxLen(t))
}

// A confirmed send whose audit fails is still sent: the mail is queued.
func TestMCPSendConfirmAuditFails(t *testing.T) {
	e, d := mcpSendEnv(t, MCPSendConfirm, true)
	_, err := e.s.RequestMCPSend(bg, d.ID, d.Revision)
	require.NoError(t, err)
	id := e.pendingSends(t)[0].ID
	_, err = e.s.db.Execute(bg, `CREATE TRIGGER no_audit BEFORE INSERT ON audit_log BEGIN SELECT RAISE(ABORT, 'audit broken'); END`)
	require.NoError(t, err)
	require.NoError(t, e.s.ResolveMCPSend(bg, id, true))
	assert.Equal(t, 1, e.outboxLen(t))
}

// A draft has one request at most: a newer revision's replaces the older.
func TestMCPSendReplaced(t *testing.T) {
	e, d := mcpSendEnv(t, MCPSendConfirm, true)
	_, err := e.s.RequestMCPSend(bg, d.ID, d.Revision)
	require.NoError(t, err)
	d.Subject = "changed"
	d, err = e.s.SaveDraft(bg, d)
	require.NoError(t, err)
	_, err = e.s.RequestMCPSend(bg, d.ID, d.Revision)
	require.NoError(t, err)
	e.s.sendReqMu.Lock()
	n := len(e.s.sendReqs)
	e.s.sendReqMu.Unlock()
	assert.Equal(t, 1, n)
	ps := e.pendingSends(t)
	require.Len(t, ps, 1)
	assert.Equal(t, d.Revision, ps[0].Draft.Revision)
}

// Past maxMCPSends waiting requests, another draft's is refused.
func TestMCPSendBusy(t *testing.T) {
	e, d := mcpSendEnv(t, MCPSendConfirm, true)
	_, err := e.s.RequestMCPSend(bg, d.ID, d.Revision)
	require.NoError(t, err)
	for i := 1; i <= maxMCPSends; i++ {
		o, err := e.s.NewDraft(bg, e.acc.ID, "new", 0)
		require.NoError(t, err)
		o.To = []string{"bob@example.com"}
		o, err = e.s.SaveDraft(bg, o)
		require.NoError(t, err)
		_, err = e.s.RequestMCPSend(bg, o.ID, o.Revision)
		if i < maxMCPSends {
			require.NoError(t, err)
		} else {
			require.ErrorIs(t, err, ErrMCPSendBusy)
		}
	}
	assert.Len(t, e.pendingSends(t), maxMCPSends)
	_, err = e.s.RequestMCPSend(bg, d.ID, d.Revision) // the same request again still waits
	assert.NoError(t, err)
}

// Requests that waited mcpSendTTL free their places, with no listing first.
func TestMCPSendBusyExpired(t *testing.T) {
	e, _ := mcpSendEnv(t, MCPSendConfirm, true)
	draft := func() Draft {
		o, err := e.s.NewDraft(bg, e.acc.ID, "new", 0)
		require.NoError(t, err)
		o.To = []string{"bob@example.com"}
		o, err = e.s.SaveDraft(bg, o)
		require.NoError(t, err)
		return o
	}
	for range maxMCPSends {
		o := draft()
		_, err := e.s.RequestMCPSend(bg, o.ID, o.Revision)
		require.NoError(t, err)
	}
	for _, r := range e.s.sendReqs {
		r.created = time.Now().Add(-mcpSendTTL)
	}
	o := draft()
	_, err := e.s.RequestMCPSend(bg, o.ID, o.Revision)
	require.NoError(t, err)
	assert.Len(t, e.s.sendReqs, 1)
	assert.Len(t, e.rows(t, "SELECT 1 FROM audit_log WHERE source = 'local_mcp' AND decision = 'stale'"), maxMCPSends)
}

// A draft that cannot be read for another reason than being gone keeps its request.
func TestMCPSendReadFails(t *testing.T) {
	e, d := mcpSendEnv(t, MCPSendConfirm, true)
	_, err := e.s.RequestMCPSend(bg, d.ID, d.Revision)
	require.NoError(t, err)
	_, err = e.s.db.Execute(bg, "ALTER TABLE draft_attachments RENAME TO draft_attachments_away")
	require.NoError(t, err)
	_, err = e.s.PendingMCPSends(bg)
	require.Error(t, err)
	_, err = e.s.db.Execute(bg, "ALTER TABLE draft_attachments_away RENAME TO draft_attachments")
	require.NoError(t, err)
	assert.Len(t, e.pendingSends(t), 1)
	assert.Empty(t, e.rows(t, "SELECT decision FROM audit_log WHERE source = 'local_mcp'"))
}

// First-time recipients are found once, when the request is made.
func TestMCPSendFirstTimeOnce(t *testing.T) {
	e, d := mcpSendEnv(t, MCPSendConfirm, true)
	_, err := e.s.RequestMCPSend(bg, d.ID, d.Revision)
	require.NoError(t, err)
	e.put(t, "Sent", eml("a@x", "alice@example.com", "bob@example.com", "earlier", "Mon, 05 Oct 2026 10:00:00 +0000", "hi"))
	e.sync(t)
	assert.Equal(t, []string{"bob@example.com"}, e.pendingSends(t)[0].FirstTime)
}

// A gone draft's request goes stale.
func TestMCPSendDraftGone(t *testing.T) {
	e, d := mcpSendEnv(t, MCPSendConfirm, true)
	_, err := e.s.RequestMCPSend(bg, d.ID, d.Revision)
	require.NoError(t, err)
	require.NoError(t, e.s.DeleteDraft(bg, d.ID))
	assert.Empty(t, e.pendingSends(t))
	assert.Equal(t, [][]any{{"stale"}}, e.rows(t, "SELECT decision FROM audit_log WHERE source = 'local_mcp'"))
}

// mcpSendWarned is a request whose 发送 a plugin warned about: it stays
// claimed until the user answers the warnings.
func mcpSendWarned(t *testing.T) (*syncEnv, Draft, int64, SendCheck) {
	t.Helper()
	e, d := mcpSendEnv(t, MCPSendConfirm, true)
	startTestPlugin(t, e.s, "warner", sendPerms, checker(`d => ({ warn: "check " + d.subject })`))
	_, err := e.s.RequestMCPSend(bg, d.ID, d.Revision)
	require.NoError(t, err)
	id := e.pendingSends(t)[0].ID
	var we *SendWarningsError
	require.ErrorAs(t, e.s.ResolveMCPSend(bg, id, true), &we)
	assert.Zero(t, e.outboxLen(t))
	assert.Empty(t, e.pendingSends(t))
	assert.Empty(t, e.rows(t, "SELECT decision FROM audit_log WHERE source = 'local_mcp'"), "not ended yet")
	return e, d, id, we.Check
}

func TestMCPSendWarnedAcknowledged(t *testing.T) {
	e, d, id, c := mcpSendWarned(t)
	require.NoError(t, e.s.ResolveMCPSendAcknowledged(bg, id, c.Digest, true))
	assert.Equal(t, 1, e.outboxLen(t))
	assert.ErrorIs(t, e.s.ResolveMCPSendAcknowledged(bg, id, c.Digest, true), ErrInvalidState)
	assert.Equal(t, 1, e.outboxLen(t))
	assert.Equal(t, [][]any{{d.ID, "executed"}}, e.rows(t, "SELECT target_id, decision FROM audit_log WHERE source = 'local_mcp'"))
}

func TestMCPSendWarnedDeclined(t *testing.T) {
	e, _, id, c := mcpSendWarned(t)
	require.NoError(t, e.s.ResolveMCPSendAcknowledged(bg, id, c.Digest, false))
	assert.ErrorIs(t, e.s.ResolveMCPSendAcknowledged(bg, id, c.Digest, true), ErrInvalidState)
	assert.Zero(t, e.outboxLen(t))
	assert.Equal(t, [][]any{{"rejected"}}, e.rows(t, "SELECT decision FROM audit_log WHERE source = 'local_mcp'"))
}

// Warnings never answered: the request still goes stale after ten minutes.
func TestMCPSendWarnedExpires(t *testing.T) {
	e, _, id, c := mcpSendWarned(t)
	e.s.sendReqs[id].created = time.Now().Add(-mcpSendTTL)
	assert.Empty(t, e.pendingSends(t))
	assert.Empty(t, e.s.sendReqs)
	assert.Equal(t, [][]any{{"stale"}}, e.rows(t, "SELECT decision FROM audit_log WHERE source = 'local_mcp'"))
	assert.ErrorIs(t, e.s.ResolveMCPSendAcknowledged(bg, id, c.Digest, true), ErrInvalidState)
	assert.Zero(t, e.outboxLen(t))
}

// A request is bound to the sender it showed: removing the draft's identity,
// or changing its address, leaves the draft at its revision yet sends it as
// another address, so the request goes stale, listed or not, and nothing is
// queued (#1082). With the identity as it was, it sends as confirmed.
func TestMCPSendSenderChanged(t *testing.T) {
	withIdentity := func(t *testing.T) (*syncEnv, Identity, int64, Draft) {
		e, d := mcpSendEnv(t, MCPSendConfirm, true)
		ident, err := e.s.AddIdentity(bg, e.acc.ID, IdentityInput{Name: "Team", Email: "team@example.org"})
		require.NoError(t, err)
		d, err = e.s.SetDraftFrom(bg, d.ID, e.acc.ID, ident.ID, d.Revision)
		require.NoError(t, err)
		_, err = e.s.RequestMCPSend(bg, d.ID, d.Revision)
		require.NoError(t, err)
		ps := e.pendingSends(t)
		require.Len(t, ps, 1)
		require.Equal(t, "team@example.org", ps[0].From)
		return e, ident, ps[0].ID, d
	}
	queuedFrom := func(t *testing.T, e *syncEnv) string {
		rows := e.rows(t, "SELECT raw_path FROM outbox")
		require.Len(t, rows, 1)
		raw, err := os.ReadFile(rows[0][0].(string))
		require.NoError(t, err)
		m, err := netmail.ReadMessage(bytes.NewReader(raw))
		require.NoError(t, err)
		from, err := m.Header.AddressList("From")
		require.NoError(t, err)
		return from[0].Address
	}
	changes := map[string]func(t *testing.T, e *syncEnv, ident Identity){
		"identity removed": func(t *testing.T, e *syncEnv, ident Identity) {
			require.NoError(t, e.s.RemoveIdentity(bg, ident.ID))
		},
		"address changed": func(t *testing.T, e *syncEnv, ident Identity) {
			addr := "sales@example.org"
			_, err := e.s.UpdateIdentity(bg, ident.ID, IdentityPatch{Email: &addr})
			require.NoError(t, err)
		},
	}
	for name, change := range changes {
		t.Run(name+", confirmed unlisted", func(t *testing.T) {
			e, ident, id, _ := withIdentity(t)
			change(t, e, ident)
			assert.ErrorIs(t, e.s.ResolveMCPSend(bg, id, true), ErrStaleDraft)
			assert.Zero(t, e.outboxLen(t))
			assert.Empty(t, e.pendingSends(t))
			assert.Equal(t, [][]any{{"stale"}}, e.rows(t, "SELECT decision FROM audit_log WHERE source = 'local_mcp'"))
		})
		t.Run(name+", listed", func(t *testing.T) {
			e, ident, id, _ := withIdentity(t)
			change(t, e, ident)
			assert.Empty(t, e.pendingSends(t))
			assert.ErrorIs(t, e.s.ResolveMCPSend(bg, id, true), ErrInvalidState)
			assert.Zero(t, e.outboxLen(t))
		})
	}
	t.Run("unchanged", func(t *testing.T) {
		e, _, id, _ := withIdentity(t)
		require.NoError(t, e.s.ResolveMCPSend(bg, id, true))
		assert.Equal(t, "team@example.org", queuedFrom(t, e))
	})
	t.Run("asked again after the change", func(t *testing.T) {
		e, ident, _, d := withIdentity(t)
		require.NoError(t, e.s.RemoveIdentity(bg, ident.ID))
		assert.Empty(t, e.pendingSends(t))
		// The change moved the draft to a new revision: asking with the old one is stale.
		_, err := e.s.RequestMCPSend(bg, d.ID, d.Revision)
		require.ErrorIs(t, err, ErrStaleDraft)
		d, err = e.s.GetDraft(bg, d.ID)
		require.NoError(t, err)
		_, err = e.s.RequestMCPSend(bg, d.ID, d.Revision)
		require.NoError(t, err)
		ps := e.pendingSends(t)
		require.Len(t, ps, 1)
		assert.Equal(t, "alice@example.com", ps[0].From, "the account's own address, shown before it is sent")
		require.NoError(t, e.s.ResolveMCPSend(bg, ps[0].ID, true))
		assert.Equal(t, "alice@example.com", queuedFrom(t, e))
	})
}
