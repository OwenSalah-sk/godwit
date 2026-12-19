package app

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/ai"
	"github.com/godwit-email/godwit/core/auth"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
	"github.com/godwit-email/godwit/ownerlock"
	"github.com/godwit-email/godwit/rpcbind"
	"github.com/godwit-email/godwit/uiclient"
)

// withAccount is a harness with one account, its initial load applied.
func withAccount(t *testing.T) (*harness, core.Account) {
	var acc core.Account
	h := newHarness(t, func(e *coretest.Env) { acc = e.AddAccount(t, "alice@example.com") })
	h.until("initial load", func() bool { return h.app.loaded })
	return h, acc
}

// settle waits until the App has received every event published so far:
// events arrive in order, so it publishes one more and waits for it.
func (h *harness) settle() {
	h.t.Helper()
	st, err := h.env.Svc.GetSettings(context.Background())
	if err == nil {
		_, err = h.env.Svc.SetSettings(context.Background(), st) // publishes settings.changed
	}
	if err != nil {
		h.t.Fatal(err)
	}
	h.until("events delivered", func() bool {
		return slices.ContainsFunc(h.app.dirty, func(ev events.Event) bool { return ev.Type == events.SettingsChanged })
	})
}

func TestFirstRunRoute(t *testing.T) {
	h := startedIdle(t)
	h.tt.Frame()
	if h.app.route.Page != PageOnboarding {
		t.Fatalf("route %+v", h.app.route)
	}
	if _, rail := h.tt.Find("邮件"); rail { // exact: the promises mention 邮件 too
		t.Fatalf("the rail shows on first run: %q", h.tt.Texts())
	}
}

func TestShellNavigation(t *testing.T) {
	h, _ := withAccount(t)
	h.see("邮件")
	if h.app.route.Page != PageMail {
		t.Fatalf("start route %+v", h.app.route)
	}
	want := func(step string, p Page) {
		t.Helper()
		if h.app.route.Page != p {
			t.Fatalf("after %s: page %d, want %d", step, h.app.route.Page, p)
		}
	}
	gen := h.app.gen
	h.click("Wit")
	want("Wit", PageWit)
	if h.app.gen == gen {
		t.Fatal("navigate did not bump gen")
	}
	h.click("后退")
	want("back", PageMail)
	h.click("前进")
	want("forward", PageWit)
	h.tt.Key(ui.Cmd, ui.KeyBracketLeft)
	h.drain()
	h.tt.Frame()
	want("Cmd+[", PageMail)
	h.tt.Key(ui.Cmd, ui.KeyBracketRight)
	h.drain()
	h.tt.Frame()
	want("Cmd+]", PageWit)
	h.app.Navigate(-1) // forwarded by the Wit page, which has the keyboard
	live.Bump()
	want("the page's Cmd+[", PageMail)
	h.app.Navigate(1)
	live.Bump()
	want("the page's Cmd+]", PageWit)
	h.click("后退")
	h.click("设置") // a new route clears the forward stack
	want("settings", PageSettings)
	h.app.forward()
	want("forward with an empty stack", PageSettings)
}

func TestSettingsClickDuringSync(t *testing.T) {
	var acc core.Account
	h := newHarnessWith(t, []coretest.Option{coretest.WithoutAutoSync()}, func(e *coretest.Env) { acc = e.AddAccount(t, "alice@example.com") })
	h.until("initial load", func() bool { return h.app.loaded })
	r, ok := h.tt.Find(i18n.T("shell.nav.settings"))
	if !ok {
		t.Fatal("settings button missing")
	}
	at := ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2}
	h.tt.MoveTo(at)
	h.tt.Press(at, 0)
	h.post(func() { h.app.onEvent(events.Event{Type: events.SyncStarted, AccountID: acc.ID}) })
	h.see(i18n.T("shell.sync.syncing"))
	h.tt.Release(at)
	if h.app.route.Page != PageSettings {
		t.Fatal("lost Settings click during sync")
	}
}

func TestSyncStatus(t *testing.T) {
	var acc core.Account // no background sync: a worker's sync would reset the age
	h := newHarnessWith(t, []coretest.Option{coretest.WithoutAutoSync()}, func(e *coretest.Env) { acc = e.AddAccount(t, "alice@example.com") })
	h.until("initial load", func() bool { return h.app.loaded })
	ctx := context.Background()
	if err := h.env.Svc.SyncNow(ctx, acc.ID); err != nil {
		t.Fatal(err)
	}
	h.settle()
	h.see("已同步 · 刚刚")
	h.advance(3 * time.Minute)
	h.see("3 分钟前")
	h.env.IMAP(acc.ID).SetPassword("x")
	if err := h.env.Svc.SyncNow(ctx, acc.ID); err == nil {
		t.Fatal("sync with a wrong password succeeded")
	}
	h.see("alice@example.com · 密码被拒绝") // the server refused it: named, red, not retried
}

func TestSyncRetryTurnsRed(t *testing.T) {
	var acc core.Account // no background sync: its result would replace the injected failures
	h := newHarnessWith(t, []coretest.Option{coretest.WithoutAutoSync()}, func(e *coretest.Env) { acc = e.AddAccount(t, "alice@example.com") })
	h.until("initial load", func() bool { return h.app.loaded })
	h.post(func() {
		h.app.onEvent(events.Event{Type: events.SyncFailed, AccountID: acc.ID, Error: "dial tcp: connection refused", Kind: "connect"})
		live.Bump()
	})
	h.see("alice@example.com · 自动重试中")
	h.click("alice@example.com · 自动重试中")
	h.see("自动重试中")
	h.see("会自动重试，一般不用处理")
	h.post(func() { // a later failure keeps when the failures began
		h.app.onEvent(events.Event{Type: events.SyncFailed, AccountID: acc.ID, Error: "dial tcp: connection refused", Kind: "connect"})
		live.Bump()
	})
	h.advance(syncGiveUp)
	h.see("alice@example.com · 同步失败")
	h.see("30 分钟前开始失败")
	h.post(func() { h.app.onEvent(events.Event{Type: events.SyncFinished, AccountID: acc.ID}) })
	h.see("已同步 · 刚刚")
}

func TestSyncWorstFirst(t *testing.T) {
	var a, b core.Account
	h := newHarnessWith(t, []coretest.Option{coretest.WithoutAutoSync()}, func(e *coretest.Env) {
		a, b = e.AddAccount(t, "alice@example.com"), e.AddAccount(t, "bob@example.com")
	})
	h.until("initial load", func() bool { return h.app.loaded })
	h.post(func() {
		h.app.onEvent(events.Event{Type: events.SyncFailed, AccountID: a.ID, Kind: "timeout"})
		live.Bump()
		h.app.onEvent(events.Event{Type: events.SyncFailed, AccountID: b.ID, Kind: "tls"})
		live.Bump()
		h.app.onEvent(events.Event{Type: events.SyncStarted, AccountID: a.ID}) // syncing does not hide a failure
		live.Bump()
	})
	h.see("bob@example.com · 证书有问题")
	if hs := h.app.syncHealths(); hs[0].acc.ID != b.ID || hs[0].level != syncAction || hs[1].level != syncRetrying {
		t.Fatalf("healths %+v", hs)
	}
}

func TestSyncProgressUpdatesOpenMenuWithoutRefresh(t *testing.T) {
	h, svc, accs := bootHarness(t, nil, "alice@example.com")
	h.until("settled", func() bool {
		return h.app.MailReady() && h.app.mail.viewsKnown && !h.app.mail.viewsPending() && !h.app.loads.loading
	})
	refreshes, lists := h.app.refreshes, svc.list.calls.Load()
	p := events.Progress{Folder: "Project Mercury", Messages: 42, Elapsed: 6 * time.Second, FoldersDone: 2, FoldersTotal: 7}
	show := func() {
		h.app.onEvent(events.Event{Type: events.SyncProgress, AccountID: accs[0].ID, Progress: &p})
		live.Bump()
	}
	show() // a missed start does not prevent showing progress
	h.see("↓ 42")
	if !h.tt.HasExactText("↓ 42") {
		t.Fatal("chip should only show the download count")
	}
	h.click(i18n.Tf("shell.sync.downloaded", 42))
	h.see(p.Folder)
	h.see("6s · " + i18n.Tf("shell.sync.rate", "7.0"))
	h.see(i18n.Tf("shell.sync.folders", 3, 7))
	if h.tt.HasText("0 B") {
		t.Fatal("unknown size shown as zero")
	}
	p.Bytes = 2048 // only the popover changes, not the chip
	show()
	h.see(i18n.Tf("shell.sync.downloaded", 42) + " · 2.0 KB")
	p.Folder = "Project Gemini"
	show()
	h.see(p.Folder)
	p.Messages, p.Bytes = 0, 0
	show()
	h.see(p.Folder)
	h.see(i18n.Tf("shell.sync.folders", 3, 7))
	if h.tt.HasText("↓ 0") || h.tt.HasText(i18n.Tf("shell.sync.rate", "0.0")) || h.tt.HasText(i18n.Tf("shell.sync.downloaded", 0)) {
		t.Fatal("an idle folder check was shown as a stalled download")
	}
	h.advance(2 * refreshEvery)
	if h.app.refreshes != refreshes || svc.list.calls.Load() != lists {
		t.Fatalf("progress triggered %d refreshes and %d list reads", h.app.refreshes-refreshes, svc.list.calls.Load()-lists)
	}
}

func TestSyncProgressKeepsMenuFocus(t *testing.T) {
	for _, hidden := range []bool{false, true} {
		t.Run(fmt.Sprintf("sidebarHidden=%t", hidden), func(t *testing.T) {
			h, _, accs := bootHarness(t, nil, "alice@example.com")
			h.until("initial load", func() bool { return h.app.loaded })
			before := i18n.Language()
			t.Cleanup(func() { i18n.SetLanguage(before) })
			i18n.SetLanguage("de")
			h.app.sidebarHidden = hidden
			id := accs[0].ID
			h.app.onEvent(events.Event{Type: events.SyncStarted, AccountID: id})
			live.Bump()
			h.see(i18n.T("shell.sync.syncing"))
			h.click(i18n.T("shell.sync.syncing"))
			all := i18n.T("shell.sync.all")
			h.see(all)
			if err := h.tt.Focus(all); err != nil {
				t.Fatal(err)
			}
			for _, done := range []int{0, 1, 31, 32} {
				p := events.Progress{Messages: 1000 + done, FoldersDone: done, FoldersTotal: 32}
				h.app.onEvent(events.Event{Type: events.SyncProgress, AccountID: id, Progress: &p})
				live.Bump()
				h.see(fmt.Sprintf("↓ %d", p.Messages))
				h.see(fmt.Sprintf("Ordner %d von 32", min(done+1, 32)))
				if !h.tt.Focused(all) {
					t.Fatal("progress remounted the open sync menu")
				}
			}
		})
	}
}

func TestSyncProgressClearsPerAccount(t *testing.T) {
	h, _, accs := bootHarness(t, nil, "alice@example.com", "bob@example.com")
	h.until("initial load", func() bool { return h.app.loaded })
	a, b := accs[0].ID, accs[1].ID
	for _, id := range []int64{a, b} {
		h.app.onEvent(events.Event{Type: events.SyncProgress, AccountID: id, Progress: &events.Progress{Messages: 8}})
	}
	live.Bump()
	h.see("↓ 16")
	h.app.onEvent(events.Event{Type: events.SyncFinished, AccountID: a})
	if len(h.app.syncProgress) != 1 || h.app.syncProgress[b].Messages != 8 {
		t.Fatalf("progress after finish: %+v", h.app.syncProgress)
	}
	h.app.onEvent(events.Event{Type: events.SyncFailed, AccountID: b, Kind: "timeout"})
	if len(h.app.syncProgress) != 0 {
		t.Fatalf("progress after failure: %+v", h.app.syncProgress)
	}
}

// A sync's end lost with other events (events.Dropped) does not leave its
// account syncing until its next round: the status goes back to its last sync.
func TestSyncingClearsOnDroppedEvents(t *testing.T) {
	var a core.Account
	h := newHarnessWith(t, []coretest.Option{coretest.WithoutAutoSync()}, func(e *coretest.Env) {
		a = e.AddAccount(t, "alice@example.com")
	})
	h.until("initial load", func() bool { return h.app.loaded })
	h.post(func() {
		h.app.onEvent(events.Event{Type: events.SyncStarted, AccountID: a.ID})
		live.Bump()
	})
	h.see("同步中")
	h.post(func() {
		h.app.onEvent(events.Event{Type: events.SyncProgress, AccountID: a.ID, Progress: &events.Progress{Messages: 23}})
		live.Bump()
	})
	h.see("↓ 23")
	h.post(func() {
		h.app.onEvent(events.Event{Type: events.Dropped})
		live.Bump()
	})
	h.until("syncing cleared", func() bool {
		return !h.app.syncBusy(a.ID) && len(h.app.syncProgress) == 0 && !h.tt.HasText("↓ 23")
	})
}

// TestSyncAllMultiAccountBatch: the status shows syncing until the last account
// of a Sync All returns, not when the first one does.
func TestSyncAllMultiAccountBatch(t *testing.T) {
	var a, b core.Account
	h := newHarnessWith(t, []coretest.Option{coretest.WithoutAutoSync()}, func(e *coretest.Env) {
		a, b = e.AddAccount(t, "alice@example.com"), e.AddAccount(t, "bob@example.com")
	})
	h.until("initial load", func() bool { return h.app.loaded })
	entered, releaseB := h.env.IMAP(b.ID).BlockLogin()
	defer releaseB()

	h.app.SyncAll()
	live.Bump()
	h.until("syncing shown", func() bool { return h.tt.HasText(i18n.T("shell.sync.syncing")) })
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("bob's login not held")
	}
	h.until("alice finished", func() bool { return !h.app.batchPending(a.ID) && h.app.batchPending(b.ID) })
	if !h.tt.HasText(i18n.T("shell.sync.syncing")) || !h.app.syncedAt.IsZero() {
		t.Fatalf("synced while bob pending; texts %q", h.tt.Texts())
	}

	releaseB()
	h.until("all finished", func() bool { return h.app.syncBatch == nil && h.tt.HasText(i18n.T("shell.sync.just_now")) })
}

// TestSyncAllPartialFailure: a Sync All with one account failing ends, shows that
// account, and keeps the other's sync time.
func TestSyncAllPartialFailure(t *testing.T) {
	var a, b core.Account
	h := newHarnessWith(t, []coretest.Option{coretest.WithoutAutoSync()}, func(e *coretest.Env) {
		a, b = e.AddAccount(t, "alice@example.com"), e.AddAccount(t, "bob@example.com")
	})
	h.until("initial load", func() bool { return h.app.loaded })
	h.env.IMAP(b.ID).SetPassword("wrong")

	h.app.SyncAll()
	live.Bump()
	h.until("bob's failure shown", func() bool { return h.app.syncBatch == nil && h.tt.HasText(b.Email) })
	// Alice's SyncFinished comes over the event bus, which may reach the UI after the batch's end.
	h.until("alice's sync time recorded", func() bool { return !h.app.syncedAtBy[a.ID].IsZero() })
}

// TestSyncAllFailureWhileOthersPending: an account failing early does not end
// the Sync All; once the rest return, the failure shows and the last sync time stays unset.
func TestSyncAllFailureWhileOthersPending(t *testing.T) {
	var a, b core.Account
	h := newHarnessWith(t, []coretest.Option{coretest.WithoutAutoSync()}, func(e *coretest.Env) {
		a, b = e.AddAccount(t, "alice@example.com"), e.AddAccount(t, "bob@example.com")
	})
	h.until("initial load", func() bool { return h.app.loaded })
	h.env.IMAP(a.ID).SetPassword("wrong")
	entered, releaseB := h.env.IMAP(b.ID).BlockLogin()
	defer releaseB()

	h.app.SyncAll()
	live.Bump()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("bob's login not held")
	}
	h.until("alice failed, bob pending", func() bool {
		return h.app.syncBatch != nil && h.app.syncBatch.failed[a.ID] && h.app.batchPending(b.ID)
	})
	if !h.tt.HasText(i18n.T("shell.sync.syncing")) {
		t.Fatalf("not syncing while bob pending; texts %q", h.tt.Texts())
	}

	releaseB()
	h.until("alice's failure shown", func() bool { return h.app.syncBatch == nil && h.tt.HasText(a.Email) })
	if h.tt.HasText(i18n.T("shell.sync.syncing")) {
		t.Fatalf("still syncing; texts %q", h.tt.Texts())
	}
	h.until("bob's sync time recorded", func() bool { return !h.app.syncedAtBy[b.ID].IsZero() }) // its event may come after the batch's end
}

// TestSyncAllWhileInFlight: clicking Sync All again before the batch ends starts
// no second SyncNow.
func TestSyncAllWhileInFlight(t *testing.T) {
	var a core.Account
	h := newHarnessWith(t, []coretest.Option{coretest.WithoutAutoSync()}, func(e *coretest.Env) {
		a = e.AddAccount(t, "alice@example.com")
	})
	h.until("initial load", func() bool { return h.app.loaded })
	logins := h.env.IMAP(a.ID).Logins()
	entered, release := h.env.IMAP(a.ID).BlockLogin()
	defer release()

	h.app.SyncAll()
	live.Bump()
	b := h.app.syncBatch
	h.app.SyncAll()
	live.Bump()
	if h.app.syncBatch != b {
		t.Fatal("a second Sync All replaced the batch in flight")
	}
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("login not held")
	}
	release()
	h.until("batch finished", func() bool { return h.app.syncBatch == nil })
	if n := h.env.IMAP(a.ID).Logins() - logins; n != 1 {
		t.Fatalf("%d logins, want 1", n)
	}
}

// TestSyncNowWhileRetrying: with the account failing and the worker waiting to
// retry, 立即同步 syncs at once. Until that sync returns the row says 同步中… in
// place of 自动重试中 and the button is off, so another click starts no second
// sync (#755: the button was sometimes grey, sometimes clickable to no effect).
func TestSyncNowWhileRetrying(t *testing.T) {
	var acc core.Account
	h := newHarnessWith(t, []coretest.Option{coretest.WithoutAutoSync()}, func(e *coretest.Env) { acc = e.AddAccount(t, "alice@example.com") })
	h.until("initial load", func() bool { return h.app.loaded })
	h.openSettings(accountRoute(acc.ID))
	h.post(func() {
		h.app.onEvent(events.Event{Type: events.SyncFailed, AccountID: acc.ID, Error: "imap connect imap.example.com:993: context deadline exceeded", Kind: "timeout"})
		live.Bump()
	})
	h.see("自动重试中")
	if h.app.syncBusy(acc.ID) {
		t.Fatal("busy while only waiting to retry: 立即同步 must be clickable")
	}
	logins := h.env.IMAP(acc.ID).Logins()
	entered, release := h.env.IMAP(acc.ID).BlockLogin()
	defer release()

	h.click("立即同步")
	if !h.app.syncBusy(acc.ID) { // before any event from the backend
		t.Fatal("not busy right after the click")
	}
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("login not held")
	}
	h.see("同步中…")
	if h.tt.HasText("自动重试中") {
		t.Fatalf("the row still says retrying while the sync runs; texts %q", h.tt.Texts())
	}
	if hs := h.app.syncHealths(); hs[0].level != syncRetrying || !hs[0].actions[0].disabled {
		t.Fatalf("the failure hidden, or 立即重试 left on: %+v", hs[0])
	}
	h.click("立即同步") // disabled: starts nothing

	release()
	h.see("已同步 · 刚刚")
	h.until("the click's sync returned", func() bool { return !h.app.syncBusy(acc.ID) })
	if n := h.env.IMAP(acc.ID).Logins() - logins; n != 1 {
		t.Fatalf("%d logins, want 1", n)
	}
}

// TestSyncAllAccountRemoved: an account removed mid-batch neither holds the Sync
// All open nor fails it.
func TestSyncAllAccountRemoved(t *testing.T) {
	var a, b core.Account
	h := newHarnessWith(t, []coretest.Option{coretest.WithoutAutoSync()}, func(e *coretest.Env) {
		a, b = e.AddAccount(t, "alice@example.com"), e.AddAccount(t, "bob@example.com")
	})
	h.until("initial load", func() bool { return h.app.loaded })
	entered, releaseB := h.env.IMAP(b.ID).BlockLogin()
	defer releaseB()

	h.app.SyncAll()
	live.Bump()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("bob's login not held")
	}
	h.until("alice finished", func() bool { return !h.app.batchPending(a.ID) })
	if err := h.env.Svc.RemoveAccount(t.Context(), b.ID); err != nil {
		t.Fatal(err)
	}
	h.app.load()
	live.Bump()
	h.until("batch finished", func() bool { return h.app.syncBatch == nil && len(h.app.accounts) == 1 })
	if h.app.syncedAt.IsZero() {
		t.Fatal("the removed account failed the batch")
	}
}

// TestSyncAllWithBackgroundSync: a Sync All racing the worker's own sync and new
// mail converges with the mail shown and the status synced.
func TestSyncAllWithBackgroundSync(t *testing.T) {
	var a core.Account
	h := newHarness(t, func(e *coretest.Env) { a = e.AddAccount(t, "alice@example.com") })
	h.until("initial load", func() bool { return h.app.loaded })

	h.app.SyncAll()
	live.Bump()
	h.app.onEvent(events.Event{Type: events.SyncStarted, AccountID: a.ID})
	live.Bump()
	h.app.SyncAll()
	live.Bump()
	h.env.Deliver(t, a.ID, "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "Subject", "Body"))
	h.waitMail("mail shown and synced", func() bool {
		return h.app.syncBatch == nil && h.tt.HasText(i18n.T("shell.sync.just_now")) && h.tt.HasText("Subject")
	})
	h.until("sync time recorded", func() bool { return !h.app.syncedAtBy[a.ID].IsZero() }) // its event may come after the batch's end
}

func TestReauthStatus(t *testing.T) {
	h, acc := withAccount(t)
	h.env.IMAP(acc.ID).SetPassword("x")
	_ = h.env.Svc.SyncNow(context.Background(), acc.ID) // marks the account reauth_required
	h.until("reauth shown", func() bool {
		h.advance(250 * time.Millisecond) // the throttled refresh reloads the accounts
		return h.tt.HasText("alice@example.com · 密码被拒绝")
	})
	h.click("alice@example.com · 密码被拒绝")
	h.click("更新密码")
	want := Route{Page: PageSettings, Settings: fmt.Sprintf("account:%d", acc.ID)}
	if h.app.route != want {
		t.Fatalf("route %+v, want %+v", h.app.route, want)
	}
}

// A token the provider just issued and the server refused has not expired:
// the status says the server refused it, not to sign in again.
func TestOAuthRefusedStatus(t *testing.T) {
	h, acc := withAccount(t)
	acc.AuthType, acc.Status, acc.StatusDetail = "oauth", "reauth_required", "auth_rejected"
	if got := h.app.syncHealth(acc); got.status != "服务器拒绝了登录" || !strings.Contains(got.reason, "IMAP") {
		t.Fatalf("refused: %q, %q", got.status, got.reason)
	}
	acc.SendRefused = true // a missing send consent: signing in again asks for it
	if got := h.app.syncHealth(acc).status; got != "需要重新登录" {
		t.Fatalf("sending refused: %q", got)
	}
	acc.SendRefused, acc.Receiving.Protocol = false, auth.Graph // Graph refuses a grant without Mail.ReadWrite: signing in again asks for it
	if got := h.app.syncHealth(acc).status; got != "需要重新登录" {
		t.Fatalf("graph refused: %q", got)
	}
	acc.Receiving.Protocol = auth.IMAP
	acc.SendRefused, acc.StatusDetail = false, "token_revoked"
	if got := h.app.syncHealth(acc).status; got != "需要重新登录" {
		t.Fatalf("revoked: %q", got)
	}
}

func TestEventBurstConverges(t *testing.T) {
	h, acc := withAccount(t)
	for i := range 30 {
		h.env.Deliver(t, acc.ID, "INBOX", coretest.Msg("bob@example.com", "alice@example.com", fmt.Sprintf("hi %d", i), "body"))
	}
	h.until("30 unread", func() bool {
		h.advance(250 * time.Millisecond)
		return h.app.unread[acc.ID] == 30
	})
	if h.app.events < 30 || h.app.refreshes*2 > h.app.events {
		t.Fatalf("%d refreshes for %d events", h.app.refreshes, h.app.events)
	}
}

// An account's unread count leaves out its Junk and Trash, as their rows do.
func TestAccountUnreadSkipsJunkAndTrash(t *testing.T) {
	h, acc := withAccount(t)
	if err := h.env.IMAP(acc.ID).User.Create("Junk", nil); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"INBOX", "Junk", "Trash"} {
		h.env.Deliver(t, acc.ID, f, coretest.Msg("bob@example.com", "alice@example.com", f, "body"))
	}
	_ = h.env.Svc.SyncNow(context.Background(), acc.ID)
	h.until("1 unread", func() bool {
		h.advance(250 * time.Millisecond)
		return h.app.unread[acc.ID] == 1
	})
}

func TestHumanizeErrors(t *testing.T) {
	wrap := func(err error) error { return fmt.Errorf("op: %w", err) }
	seen := map[string]bool{}
	for _, err := range []error{
		core.ErrStaleDraft, core.ErrInvalidState, core.ErrNoOutboxDraft, core.ErrRunActive, core.ErrSecurityScanBusy, core.ErrStaleApproval,
		core.ErrNeedsGrant, core.ErrAINotConfigured, core.ErrModelNotFound, core.ErrTooLarge,
		core.ErrKeychainUnavailable,
		fmt.Errorf("imap: %w", backend.ErrAuthFailed), // a sync the user started, after the sign-in expired (#538)
		&core.CheckError{Report: core.CheckReport{Steps: []core.CheckStep{{Name: "imap", Detail: "login refused"}}}},
		&ai.Error{Code: ai.CodeUnauthorized}, &ai.Error{Code: ai.CodeRateLimited}, &ai.Error{Code: ai.CodeUnavailable},
		&ai.Error{Code: ai.CodeBadResponse}, &ai.Error{Code: ai.CodeInternal}, &ai.Error{Code: ai.CodeStale},
		&ai.Error{Code: ai.CodeIncomplete},
		&core.SendBlockedError{Plugin: "guard", Message: "no attachment"},
	} {
		got := humanize(wrap(err))
		if got == "" || strings.Contains(got, "出错了") || strings.HasPrefix(got, "error.") {
			t.Errorf("humanize(%v) = %q, want its own text", err, got)
		}
		if seen[got] {
			t.Errorf("humanize(%v) = %q, shared with another error", err, got)
		}
		seen[got] = true
	}
	if got := humanize(&core.CheckError{Report: core.CheckReport{Steps: []core.CheckStep{{Name: "imap", Detail: "login refused"}}}}); !strings.Contains(got, "IMAP") || !strings.Contains(got, "login refused") {
		t.Errorf("check error: %q", got)
	}
	if got := humanize(&core.SendBlockedError{Plugin: "guard", Message: "no attachment"}); !strings.Contains(got, "guard") || !strings.Contains(got, "no attachment") {
		t.Errorf("send blocked: %q", got)
	}
	for _, err := range []error{context.Canceled, wrap(context.Canceled), &ai.Error{Code: ai.CodeCanceled}, nil} {
		if got := humanize(err); got != "" {
			t.Errorf("humanize(%v) = %q, want silence", err, got)
		}
	}
	if got := humanize(errors.New("disk on fire")); !strings.Contains(got, "出错了") || !strings.Contains(got, "disk on fire") {
		t.Errorf("unknown error: %q", got)
	}
}

func TestToasts(t *testing.T) {
	h, _ := withAccount(t)
	h.app.toast("已保存")
	live.Bump()
	h.app.toastErr(core.ErrTooLarge)
	live.Bump()
	h.app.toastErr(context.Canceled)
	live.Bump()
	h.tt.Frame()
	h.hoverOn(humanize(core.ErrTooLarge)) // the newest is in front; the older shows once the stack opens
	h.see("已保存")
	if _, ok := h.tt.Find("报告问题"); ok {
		t.Fatal("a known error offers a report")
	}
}

func TestReportUnknownError(t *testing.T) {
	h, _ := withAccount(t)
	home, _ := os.UserHomeDir()
	fmt.Fprintln(RecentLog, "sync bob@acme.io: EOF")
	h.app.toastErr(errors.New("dial tcp: lookup imap.acme.io: no such host for me@acme.io at " + home + "/x"))
	live.Bump()
	h.click("报告问题")
	u, err := url.Parse(h.callArg("OpenURL"))
	if err != nil || u.Host != "github.com" || u.Path != "/godwit-email/godwit/issues/new" {
		t.Fatalf("opened %v (%v)", u, err)
	}
	q := u.Query()
	if q.Get("template") != "bug_report.yml" || q.Get("version") != Version || q.Get("os") == "" {
		t.Fatalf("query %v", q)
	}
	what, logs := q.Get("what-happened"), q.Get("logs")
	if s := u.RawQuery; strings.Contains(s, "acme") || strings.Contains(what+logs, home) ||
		!strings.Contains(what, "lookup <host>: no such host for <email> at ~/x") ||
		!strings.Contains(logs, "sync <email>: EOF") {
		t.Fatalf("what-happened %q, logs %q", what, logs)
	}
	form, err := os.ReadFile("../.github/ISSUE_TEMPLATE/" + q.Get("template"))
	if err != nil {
		t.Fatal(err)
	}
	body := strings.ReplaceAll(string(form), "\r\n", "\n") // a Windows checkout keeps CRLF
	for key := range q {                                   // GitHub silently drops a value whose field id is gone
		if key != "template" && key != "title" && !strings.Contains(body, "id: "+key+"\n") {
			t.Errorf("the form has no field %q", key)
		}
	}
	log := strings.Repeat("旧", 3000) + "\n\nnewest" // dropping the oversized line leaves a blank one first
	long, _ := url.Parse(issueURL(strings.Repeat("错", 5000), log))
	if n := len(long.String()); n > issueURLMax || !strings.Contains(long.Query().Get("logs"), "newest") {
		t.Fatalf("link of %d bytes without the newest log line", n)
	}
}

func TestReportUnknownErrorOverSocket(t *testing.T) {
	h, _ := withAccount(t)
	const secretKey = "sk-report-socket-secret-7788"
	if _, err := h.env.Svc.AddModelService(t.Context(), core.ModelServiceInput{
		Name: "OpenAI", Kind: "openai", BaseURL: "https://example.com/v1", APIKey: secretKey, Models: []string{"m1"},
	}); err != nil {
		t.Fatal(err)
	}

	dir, err := os.MkdirTemp("", "gw")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	release, err := ownerlock.Acquire(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = release() })
	srv, err := rpcbind.Listen(dir, h.env.Svc, Version)
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve(context.Background())
	t.Cleanup(func() { _ = srv.Close() })
	cl, err := uiclient.Dial(dir, "app-report-test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cl.Close() })
	h.app.svc = cl
	live.Bump()

	fmt.Fprintf(RecentLog, "sync bob@example.com auth %s: EOF\n", secretKey)
	h.app.toastErr(errors.New("unexpected backend fault"))
	live.Bump()
	h.click("报告问题")
	u, err := url.Parse(h.callArg("OpenURL"))
	if err != nil {
		t.Fatal(err)
	}
	logs := u.Query().Get("logs")
	if strings.Contains(u.String(), secretKey) || !strings.Contains(logs, "sync <email> auth [redacted]: EOF") {
		t.Fatalf("unexpected report logs: %q", logs)
	}
}

func TestTitleBarInset(t *testing.T) {
	h, _ := withAccount(t)
	h.see("后退")
	h.tt.SetTitleBar(ui.TitleBar{Height: 28, Left: 78})
	r, ok := h.tt.Find("后退")
	if !ok || r.X < 78 {
		t.Fatalf("back button at %+v (found %v)", r, ok)
	}
}

func TestFirstLoadErrorRetry(t *testing.T) {
	h := newHarness(t, func(e *coretest.Env) { e.Svc.Close() })
	h.see("出错了") // the closed Service fails the read
	h.see("重试")
	h.app.fetch = func(context.Context) (core.Settings, []core.Account, error) {
		return core.Settings{Theme: "light"}, nil, nil
	}
	h.click("重试")
	h.until("the shell after a retry", func() bool { return h.app.loaded })
	h.tt.Frame()
	if h.tt.HasText("重试") || h.app.route.Page != PageOnboarding {
		t.Fatalf("route %+v texts %q", h.app.route, h.tt.Texts())
	}
}

func TestRefreshErrorToastsOnce(t *testing.T) {
	h, _ := withAccount(t)
	ok := h.app.fetch
	h.app.fetch = func(context.Context) (core.Settings, []core.Account, error) {
		return core.Settings{}, nil, errors.New("disk on fire")
	}
	h.app.refresh(nil)
	live.Bump()
	h.see("disk on fire")
	fail := func(msg string) {
		h.app.fetch = func(context.Context) (core.Settings, []core.Account, error) {
			return core.Settings{}, nil, errors.New(msg)
		}
		h.app.refresh(nil)
		live.Bump()
	}
	fail("disk on fire, again")
	h.until("the second failure", func() bool { return h.app.loadErr.Error() == "disk on fire, again" })
	if h.tt.HasText("disk on fire, again") {
		t.Fatal("a second toast in one failure streak")
	}
	h.app.fetch = ok
	live.Bump()
	h.app.refresh(nil)
	live.Bump()
	h.until("recovered", func() bool { return h.app.loadErr == nil })
	fail("disk melted")
	h.see("disk melted") // a new streak toasts again
}

func TestTitleBarHeight(t *testing.T) {
	h, _ := withAccount(t)
	for _, bar := range []ui.TitleBar{{Height: 28, Left: 78}, {Height: 40, Right: 138}} {
		h.tt.SetTitleBar(bar)
		barH, _ := chromeMetrics(bar.Height, theme.Light()) // 44 here, the strip's own height on Windows
		r, ok := h.tt.Find("后退")
		if !ok || r.Y+r.H/2 != barH/2 {
			t.Errorf("bar %+v: back button at %+v, want centered in a %v-high bar", bar, r, barH)
		}
	}
}

func TestCheckSettingsCopy(t *testing.T) {
	got := humanize(&core.CheckError{Report: core.CheckReport{Steps: []core.CheckStep{{Name: "settings", Detail: "password is empty"}}}})
	if got != "账户设置检查未通过：password is empty" {
		t.Fatalf("%q", got)
	}
}

func TestKitRailOnlyInDev(t *testing.T) {
	t.Run("production", func(t *testing.T) {
		if withAccountHarness(t, newHarness).tt.HasText("Kit") {
			t.Fatal("the Kit entry shows in a production build")
		}
	})
	t.Run("dev", func(t *testing.T) {
		d := withAccountHarness(t, newDevHarness)
		d.click("Kit")
		d.until("the gallery", func() bool { _, ok := d.tt.Find("section:Button"); return ok })
	})
}

// withAccountHarness is mk's harness with one account, its initial load applied (past onboarding).
func withAccountHarness(t *testing.T, mk func(*testing.T, ...func(*coretest.Env)) *harness) *harness {
	h := mk(t, func(e *coretest.Env) { e.AddAccount(t, "alice@example.com") })
	h.until("initial load", func() bool { return h.app.loaded })
	return h
}

// dragDivider drags the sidebars' divider by dx and lets the drag go.
func (h *harness) dragDivider(dx float32) {
	h.t.Helper()
	r, ok := h.tt.Find(i18n.T("shell.resize"))
	if !ok {
		h.t.Fatalf("no divider; texts %q", h.tt.Texts())
	}
	x, y := r.X+r.W/2, r.Y+r.H/2
	h.tt.Press(ui.Point{X: x, Y: y}, 0)
	h.tt.MoveTo(ui.Point{X: x + dx/2, Y: y})
	h.tt.MoveTo(ui.Point{X: x + dx, Y: y})
	h.tt.Release(ui.Point{X: x + dx, Y: y})
	h.drain()
	h.tt.Frame()
}

// TestSidebarWidthSharedAndSaved: a drag widens every page's sidebar, within
// 240 to 480, and the width is saved once the drag rests.
func TestSidebarWidthSharedAndSaved(t *testing.T) {
	h, _ := withAccount(t)
	h.see("全部收件箱")
	start, _ := h.tt.Find(i18n.T("shell.resize"))
	h.dragDivider(100)
	moved, _ := h.tt.Find(i18n.T("shell.resize"))
	if d := moved.X - start.X; d < 99 || d > 101 {
		t.Fatalf("divider moved %v, want 100", d)
	}
	h.openSettings("general")
	if r, _ := h.tt.Find(i18n.T("shell.resize")); r.X != moved.X {
		t.Errorf("settings' divider at %v, mail's at %v: want one width", r.X, moved.X)
	}
	h.advance(sidebarSaveDelay)
	h.until("the width saved", func() bool {
		st, _ := h.env.Svc.GetSettings(context.Background())
		return st.SidebarWidth == theme.SidebarWidth+100
	})

	h.dragDivider(1000)
	if h.app.sidebarW != theme.SidebarMaxWidth {
		t.Errorf("dragged far right: %v, want %v", h.app.sidebarW, float32(theme.SidebarMaxWidth))
	}
	h.dragDivider(-(theme.SidebarMaxWidth - theme.SidebarMinWidth + theme.SidebarCollapsePull/2))
	if h.app.sidebarW != theme.SidebarMinWidth || h.app.sidebarHidden {
		t.Errorf("dragged just past the least: %v (hidden %v), want %v shown", h.app.sidebarW, h.app.sidebarHidden, float32(theme.SidebarMinWidth))
	}
	h.dragDivider(-1000)
	if !h.app.sidebarHidden || h.app.sidebarW != theme.SidebarMinWidth {
		t.Errorf("dragged far left: hidden %v at %v, want folded away, back at the drag's start %v", h.app.sidebarHidden, h.app.sidebarW, float32(theme.SidebarMinWidth))
	}
	// Folded, the window's left edge has the same grip: a short pull is not
	// enough, a longer one brings the sidebar back.
	pull := func(dx float32) {
		r, ok := h.tt.Find(i18n.T("shell.resize")) // the edge grip comes before the list's
		if !ok {
			t.Fatal("no edge grip while the sidebar is folded")
		}
		x, y := r.X+r.W/2, r.Y+r.H/2
		h.tt.Press(ui.Point{X: x, Y: y}, 0)
		h.tt.MoveTo(ui.Point{X: x + dx/2, Y: y})
		h.tt.MoveTo(ui.Point{X: x + dx, Y: y})
		h.tt.Release(ui.Point{X: x + dx, Y: y})
		h.drain()
		h.tt.Frame()
	}
	pull(theme.SidebarCollapsePull / 2)
	if !h.app.sidebarHidden {
		t.Error("a short pull opened the sidebar")
	}
	pull(theme.SidebarCollapsePull * 2)
	if h.app.sidebarHidden {
		t.Error("a long pull left the sidebar folded")
	}
	h.app.sidebarHidden = true
	live.Bump()
	h.tt.Frame()
	h.tt.Advance(2 * theme.MotionBase)
	pull(0) // a click
	if h.app.sidebarHidden {
		t.Error("a click on the edge grip left the sidebar folded")
	}
}

type sidebarMotionPage struct{}

func (sidebarMotionPage) Title() (string, string) { return "", "" }
func (sidebarMotionPage) refresh([]events.Event)  {}
func (sidebarMotionPage) Sidebar()                { ui.Text("sidebar") }
func (sidebarMotionPage) Content() {
	ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill)).Label("content")
}

func TestSidebarToggleAnimates(t *testing.T) {
	for _, reduce := range []bool{false, true} {
		t.Run(fmt.Sprintf("reduce=%v", reduce), func(t *testing.T) {
			a := &App{route: Route{Page: PageSettings}, pages: map[Page]pageView{PageSettings: sidebarMotionPage{}}}
			tt := newTester(t, func() {
				theme.Apply(theme.Light())
				a.slide = slideWidth(a) // as view does
				a.titleBar(theme.TopBarHeight)
				a.body()
			}, 700, 200)
			tt.SetPreferences(ui.Preferences{ReduceMotion: reduce})
			left := func() float32 { r, _ := tt.Find("content"); return r.X }
			shown := left()
			for _, hidden := range []bool{true, false} {
				before := left()
				label := "shell.sidebar.collapse"
				if !hidden {
					label = "shell.sidebar.expand"
				}
				if err := tt.Click(i18n.T(label)); err != nil {
					t.Fatal(err)
				}
				first := left()
				tt.Advance(theme.MotionFast / 2)
				middle := left()
				tt.Advance(2 * theme.MotionBase)
				last := left()
				if (first == last) != reduce || before == last {
					t.Errorf("hidden=%v: content jumped or stayed still: before %v, first %v, last %v", hidden, before, first, last)
				}
				if !reduce && (middle <= min(before, last) || middle >= max(before, last)) {
					t.Errorf("hidden=%v: no intermediate layout: before %v, middle %v, last %v", hidden, before, middle, last)
				}
				if !hidden && last != shown {
					t.Errorf("expanded content at %v, want original %v", last, shown)
				}
			}
			if !reduce {
				tt.Click(i18n.T("shell.sidebar.collapse"))
				tt.Advance(theme.MotionFast / 2)
				tt.Click(i18n.T("shell.sidebar.expand"))
				if left() >= shown {
					t.Error("reversing the animation jumped to fully expanded")
				}
				tt.Advance(2 * theme.MotionBase)
				if left() != shown || a.sidebarWidth() != theme.SidebarWidth {
					t.Errorf("toggle changed the saved width: content %v, sidebar %v", left(), a.sidebarWidth())
				}
			}
		})
	}
}

func TestSidebarDragDuringCollapse(t *testing.T) {
	a := &App{route: Route{Page: PageSettings}, pages: map[Page]pageView{PageSettings: sidebarMotionPage{}}, clock: newFakeClock()}
	tt := newTester(t, func() {
		theme.Apply(theme.Light())
		a.slide = slideWidth(a) // as view does
		a.titleBar(theme.TopBarHeight)
		a.body()
	}, 700, 200)
	left := func() float32 { r, _ := tt.Find("content"); return r.X }
	shown, width := left(), a.sidebarWidth()
	if err := tt.Click(i18n.T("shell.sidebar.collapse")); err != nil {
		t.Fatal(err)
	}
	tt.Advance(theme.MotionFast / 2)
	if x := left(); x <= theme.GripWidth || x >= shown {
		t.Fatalf("not in the middle of collapsing: content at %v, shown %v", x, shown)
	}
	r, ok := tt.Find(i18n.T("shell.resize"))
	if !ok {
		t.Fatal("no grip during collapse")
	}
	x, y := r.X+r.W/2, r.Y+r.H/2
	tt.Press(ui.Point{X: x, Y: y}, 0)
	if left() >= shown || a.sidebarWidth() != width {
		t.Fatal("pressing the grip jumped or changed the saved width")
	}
	x += theme.SidebarCollapsePull * 2
	tt.MoveTo(ui.Point{X: x, Y: y})
	if a.sidebarHidden {
		t.Fatal("dragging during collapse did not reopen the sidebar")
	}
	tt.Release(ui.Point{X: x, Y: y})
	tt.Advance(2 * theme.MotionBase)
	if left() != shown || a.sidebarWidth() != width || a.sidebarSave != nil {
		t.Fatalf("reopening changed the width: content %v (want %v), width %v (want %v), save scheduled %v", left(), shown, a.sidebarWidth(), width, a.sidebarSave != nil)
	}
}

// TestSidebarScrollbarFlushWithContentBorder: the sidebar's scroll container
// reaches the content panel's left border so its scroll bar runs flush along
// that border rather than floating beside the sidebar items.
func TestSidebarScrollbarFlushWithContentBorder(t *testing.T) {
	h := newHarnessWith(t, []coretest.Option{coretest.WithoutAutoSync()}, func(e *coretest.Env) {
		for i := 1; i <= 14; i++ {
			e.AddAccount(t, fmt.Sprintf("account-%02d@example.com", i))
		}
	})
	h.until("initial load", func() bool { return h.app.loaded })
	h.resize(1280, 620)
	h.see(i18n.T("mail.compose"))
	compose, ok := h.tt.Find(i18n.T("mail.compose"))
	if !ok {
		t.Fatal("compose row not found")
	}
	h.tt.MoveTo(ui.Point{X: compose.X + compose.W/2, Y: compose.Y + compose.H/2})
	h.tt.Wheel(ui.Point{X: compose.X + compose.W/2, Y: compose.Y + compose.H/2}, 0, -40, false, 0)
	h.tt.Advance(60 * time.Millisecond)
	h.tt.Frame()

	img := h.tt.Image()
	bg := img.RGBAAt(2, int(compose.Y)) // sidebar background outside items
	y := int(compose.Y + compose.H/2)
	// Locate the white content panel's left border pixel on the same row.
	panelLeft := -1
	for x := int(compose.X + compose.W); x < img.Bounds().Dx(); x++ {
		if px := img.RGBAAt(x, y); px.R >= 254 && px.G >= 254 && px.B >= 254 {
			panelLeft = x
			break
		}
	}
	if panelLeft < 0 {
		t.Fatalf("content panel border not found at y=%d", y)
	}
	// Find the rightmost pixel of the scrollbar thumb to the left of the panel border.
	thumbRight := -1
	for x := panelLeft - 2; x >= int(compose.X+compose.W); x-- {
		px := img.RGBAAt(x, y)
		if int(bg.R)-int(px.R) > 30 {
			thumbRight = x
			break
		}
	}
	if thumbRight < 0 {
		t.Fatalf("sidebar scrollbar thumb not visible at y=%d between x=%v and panelLeft=%d", y, compose.X+compose.W, panelLeft)
	}
	if gap := panelLeft - thumbRight; gap > 5 {
		t.Errorf("sidebar scrollbar thumb ends at x=%d (%d px from panel border x=%d), want flush within 5 px", thumbRight, gap, panelLeft)
	}
}

// TestVibrancyShowsThroughTopBar: with the window's material on, the top
// bar is drawn over it as a tint of the window's color (the light one's, and
// the dark palettes' but Midnight's) or, in Midnight, not at all, with the
// sidebar beside the content.
func TestVibrancyShowsThroughTopBar(t *testing.T) {
	prev := theme.ActiveDark()
	t.Cleanup(func() { theme.SetDark(prev) })
	h, _ := withAccount(t)
	h.app.vibrancy = true
	live.Bump()
	h.see("全部收件箱")
	if _, ok := h.tt.Find(i18n.T("shell.resize")); !ok {
		t.Fatal("no sidebar divider: the mail page should split")
	}
	h.tt.Frame()
	img := h.tt.Image()
	tint := float32(theme.MaterialTint)
	// The top bar's middle, above its text: light, the Window tint over the
	// material, which still shows a little; dark, Midnight's material alone,
	// the other palettes' Window tint again.
	if px, want := img.RGBAAt(img.Bounds().Dx()/2, 4).A, uint8(255*tint); px < want-1 || px > want+1 {
		t.Errorf("top bar alpha %d: want %d, the material showing a little through the tint", px, want)
	}
	h.tt.SetDark(true)
	for _, c := range []struct {
		palette string
		want    uint8
	}{{core.DarkMidnight, 0}, {core.DarkDim, uint8(255 * tint)}, {core.DarkSlate, uint8(255 * tint)}} {
		st := h.app.settings
		st.DarkTheme = c.palette
		h.app.changeSettings(st)
		live.Bump()
		h.tt.Frame()
		img = h.tt.Image()
		if px := img.RGBAAt(img.Bounds().Dx()/2, 4); diff(px.A, c.want) > 1 {
			t.Errorf("dark top bar in %s: pixel %v, want alpha %d", c.palette, px, c.want)
		}
	}
}

func TestWindowsChromeRadius(t *testing.T) {
	tok := theme.Light()
	for _, tc := range []struct {
		goos   string
		barH   float32
		radius float32
	}{{"windows", 40, tok.Radius.Lg}, {"darwin", 44, tok.Radius.Xl}, {"linux", 44, tok.Radius.Xl}} {
		old := goos
		goos = tc.goos
		bar, r := chromeMetrics(40, tok)
		goos = old
		if bar != tc.barH || r != tc.radius {
			t.Errorf("%s: bar %v radius %v, want %v %v", tc.goos, bar, r, tc.barH, tc.radius)
		}
	}
}

func TestWindowsOnboardingOmitsDuplicateCaption(t *testing.T) {
	old := goos
	goos = "windows"
	t.Cleanup(func() { goos = old })
	h := newHarness(t)
	h.until("onboarding", func() bool { return h.app.loaded && h.app.route.Page == PageOnboarding })
	r, ok := h.tt.Find("Godwit")
	if !ok {
		t.Fatal("missing Godwit brand heading on onboarding")
	}
	if r.Y < theme.TopBarHeight {
		t.Fatalf("Godwit caption rendered inside title bar at %+v; onboarding already shows it in the left column", r)
	}
}

// TestSplitChromeLayout: Windows and Linux split the global title bar (brand
// menu, nav, centered search, clear right-side caption space) from the 40 px
// Mica context bar (page switch, list title + All/Unread filter, right-aligned
// mail actions). Settings keeps the global search in the title bar and moves
// its search field + breadcrumb into the context bar.
func TestSplitChromeLayout(t *testing.T) {
	for _, plat := range []string{"windows", "linux"} {
		t.Run(plat, func(t *testing.T) {
			old := goos
			goos = plat
			t.Cleanup(func() { goos = old })

			h, accs := mailHarness(t, nil, "alice@example.com")
			bar := ui.TitleBar{Height: 40, Right: 138}
			if plat == "linux" {
				bar = ui.TitleBar{Height: 44, Right: 206}
			}
			h.tt.SetTitleBar(bar)
			h.resize(1280, 820)
			m := h.deliverOne(accs[0], coretest.Msg("bob@example.com", accs[0].Email, "Plan", "body"))
			h.openThread(m.ThreadID)
			h.seeBody(m.ID)

			barH, _ := chromeMetrics(bar.Height, theme.Light())
			ctxBottom := barH + theme.ContextBarHeight

			// Global title bar holds brand menu, nav, and centered search (clear of right window controls).
			brand, ok := h.tt.Find("Godwit")
			if !ok || brand.Y+brand.H > barH {
				t.Fatalf("brand menu at %+v (found %v), want in title bar (y <= %v)", brand, ok, barH)
			}
			search, ok := h.tt.Find(i18n.T("mail.search"))
			if !ok || search.Y+search.H > barH {
				t.Fatalf("global search at %+v (found %v), want in title bar (y <= %v)", search, ok, barH)
			}
			if search.X <= brand.X+brand.W || search.X+search.W >= 1280-bar.Right {
				t.Errorf("global search at %+v is not centered clear of brand %+v and right controls %v", search, brand, bar.Right)
			}

			// Context bar holds page switch, All/Unread filter, and mail actions on one aligned row below the title bar.
			for _, label := range []string{i18n.T("shell.nav.mail"), i18n.T("mail.filter.unread"), i18n.T("reader.reply"), i18n.T("reader.more")} {
				r, ok := h.tt.Find(label)
				if !ok || r.Y < barH || r.Y+r.H > ctxBottom {
					t.Errorf("%q at %+v (found %v), want in context bar [%v, %v]", label, r, ok, barH, ctxBottom)
				}
			}

			// Clicking the Godwit brand button opens the compact app menu.
			h.click("Godwit")
			if err := h.tt.ChooseMenuItem(i18n.T("settings.about")); err != nil {
				t.Fatalf("brand menu choose About: %v; menu %q", err, h.tt.Menu())
			}
			h.drain()
			h.until("opened about from brand menu", func() bool {
				return h.app.route.Page == PageSettings && h.app.route.Settings == "about"
			})

			// Settings keeps global search in the title bar and puts Settings search in the context bar.
			sSearch, ok := h.tt.Find(i18n.T("mail.search"))
			if !ok || sSearch.Y+sSearch.H > barH {
				t.Errorf("settings global search at %+v (found %v), want in title bar", sSearch, ok)
			}
			cfgSearch, ok := h.tt.Find(i18n.T("settings.search"))
			if !ok || cfgSearch.Y < barH || cfgSearch.Y+cfgSearch.H > ctxBottom {
				t.Errorf("settings filter at %+v (found %v), want in context bar [%v, %v]", cfgSearch, ok, barH, ctxBottom)
			}

			// Settings sub-pages retain the "设置" root segment before parent › current, and parent clicks back up.
			h.openSettings("masklog")
			rootSeg, okRoot := h.tt.Find(i18n.T("settings.heading"))
			parentSeg, okParent := h.tt.Find(i18n.T("settings.masking"))
			curSeg, okCur := h.tt.Find(i18n.T("settings.masking.log"))
			if !okRoot || !okParent || !okCur ||
				rootSeg.Y < barH || rootSeg.Y+rootSeg.H > ctxBottom ||
				parentSeg.Y < barH || parentSeg.Y+parentSeg.H > ctxBottom ||
				curSeg.Y < barH || curSeg.Y+curSeg.H > ctxBottom ||
				!(rootSeg.X < parentSeg.X && parentSeg.X < curSeg.X) {
				t.Errorf("3-level breadcrumb misaligned: root=%+v(%v) parent=%+v(%v) cur=%+v(%v)", rootSeg, okRoot, parentSeg, okParent, curSeg, okCur)
			}
			h.click(i18n.T("settings.masking"))
			h.until("breadcrumb navigated up to masking", func() bool {
				return h.app.route.Page == PageSettings && h.app.route.Settings == "masking"
			})

			// Narrow 960x600 window keeps mail actions clear and unclipped in the context bar.
			h.post(func() { h.navigate(Route{Page: PageMail, View: core.View{Unified: "inbox"}}) })
			h.until("back in mail", func() bool { return h.app.route.Page == PageMail })
			h.resize(960, 600)
			h.openThread(m.ThreadID)
			h.seeBody(m.ID)
			var prev ui.Rect
			for _, label := range titleActionLabels() {
				r, ok := h.tt.Find(label)
				if !ok || r.Y < barH || r.Y+r.H > ctxBottom || r.X < prev.X+prev.W || r.X+r.W > 960 {
					t.Errorf("960x600 %q at %+v (found %v) clipped or misaligned vs prev %+v", label, r, ok, prev)
				}
				prev = r
			}
		})
	}
}

// TestDialogCoversMaterial: on a window material, the window paints itself
// opaque while a dialog shows, so that the backdrop's blur covers the
// sidebar's text, and lets the material show again once it closes.
func TestDialogCoversMaterial(t *testing.T) {
	h, _ := withAccount(t)
	h.app.vibrancy = true
	live.Bump()
	h.tt.SetVibrancy(true)
	h.tt.Frame()
	edge := func() uint8 { return h.tt.Image().RGBAAt(2, 400).A } // the window's left inset
	if a := edge(); a == 255 {
		t.Fatalf("material covered with no dialog: alpha %d", a)
	}
	h.app.link, h.app.linkOpen = "https://example.com/", true
	live.Bump()
	h.tt.Frame()
	if a := edge(); a != 255 {
		t.Errorf("material shows under the dialog: alpha %d", a)
	}
	h.tt.Key(0, ui.KeyEscape)
	h.tt.Frame()
	if a := edge(); a == 255 {
		t.Errorf("material still covered after closing: alpha %d", a)
	}
}

// 每行标记让日志环裁掉开头后仍能保留 trace 的原始字节。
func TestReportKeepsAMaskedTrace(t *testing.T) {
	fragment := "… (375 bytes cut) …822.SIZE " + strings.Repeat("x", 51)
	trace := `imap> * 14762 FETCH (UID 14773 RFC822.SIZE 25345 BODY[HEADER.FIELDS (MESSAGE-ID LIST-UNSUBSCRIBE)] {1161}
imap> xxxxxxxx. xxxx xxxx.xxxxxxx.xxx () xx
imap> ` + fragment + `
imap.acme.io`
	want := `* 14762 FETCH (UID 14773 RFC822.SIZE 25345 BODY[HEADER.FIELDS (MESSAGE-ID LIST-UNSUBSCRIBE)] {1161}
xxxxxxxx. xxxx xxxx.xxxxxxx.xxx () xx
` + fragment + `
<host>`
	for _, oldLines := range []int{0, recentLogMax} {
		var recent logRing
		recent.Write([]byte(strings.Repeat("old\n", oldLines) + trace))
		u, err := url.Parse(issueURL("unexpected protocol error", recent.String()))
		if err != nil {
			t.Fatal(err)
		}
		got := u.Query().Get("logs")
		if !strings.Contains(got, fragment) {
			t.Fatalf("trace 片段的字节发生变化：\n%s\nwant %s", got, fragment)
		}
		if !strings.HasSuffix(got, want) {
			t.Fatalf("masked\n%s\nwant suffix\n%s", got, want)
		}
	}
}

func TestReportMasksHostsOutsideTrace(t *testing.T) {
	for _, host := range []string{"x.xxx", "x0.xxx", "HEADER.FIELDS", "imap.acme.io"} {
		text := "dial tcp: lookup " + host + ": no such host"
		// 错误文本即使碰巧带有 trace 标记，也必须遮住主机。
		u, err := url.Parse(issueURL(text+"\nimap> "+host, text+"\nimap> xxxx.xxxx\n"+text))
		if err != nil {
			t.Fatal(err)
		}
		q := u.Query()
		want := "dial tcp: lookup <host>: no such host"
		if q.Get("title") != want || q.Get("what-happened") != "```\n"+want+"\nimap> <host>\n```" ||
			q.Get("logs") != want+"\nxxxx.xxxx\n"+want {
			t.Fatalf("主机 %q 的报告遮罩错误：%v", host, q)
		}
	}
}

// TestSyncTroubleWithSidebarFolded: with the sidebar folded, whose foot holds
// the sync status, the title bar shows it, its menu opening below.
func TestSyncTroubleWithSidebarFolded(t *testing.T) {
	asMac(t)
	var acc core.Account
	h := newHarnessWith(t, []coretest.Option{coretest.WithoutAutoSync()}, func(e *coretest.Env) { acc = e.AddAccount(t, "alice@example.com") })
	h.until("initial load", func() bool { return h.app.loaded })
	h.post(func() {
		h.app.sidebarHidden = true
		live.Bump()
		h.app.onEvent(events.Event{Type: events.SyncFailed, AccountID: acc.ID, Error: "dial tcp: connection refused", Kind: "connect"})
		live.Bump()
	})
	title := i18n.T("shell.sync.title")
	h.until("the sync chip in the title bar", func() bool {
		r, ok := h.tt.Find(title)
		return ok && r.Y+r.H <= theme.TopBarHeight
	})
	h.click(title)
	h.see("会自动重试，一般不用处理")
}

// TestSplitChromeFollowsLanguage: the title bar is made once and kept, so a
// language picked in Settings must remake it, not leave its search caption
// and buttons in the old language beside translated pages.
func TestSplitChromeFollowsLanguage(t *testing.T) {
	old := goos
	goos = "windows"
	t.Cleanup(func() { goos = old; i18n.SetLanguage("zh-CN") })
	h, _ := withAccount(t)
	h.openSettings("general")
	zh := i18n.T("mail.search")
	h.see(zh)
	h.click(i18n.Tf("settings.ui_language.system", langName(h.app.sysLang)))
	h.click("English")
	h.see("General")
	h.until("title bar in English", func() bool {
		h.tt.Frame()
		return h.tt.HasText("Search") && !h.tt.HasText(zh)
	})
}
