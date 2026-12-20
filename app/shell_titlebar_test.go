package app

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// asMac poses as macOS for the test: its single-row title bar holds the page's
// actions, where Windows and Linux move them to the context bar below (splitChrome).
func asMac(t *testing.T) {
	old := goos
	goos = "darwin"
	t.Cleanup(func() { goos = old })
}

// titleActionLabels are the title bar's actions on the open message, as an inbox shows them.
func titleActionLabels() []string {
	return []string{i18n.T("reader.reply"), i18n.T("reader.reply_all"), i18n.T("reader.forward"),
		i18n.T("mail.action.star"), i18n.T("mail.action.archive"), i18n.T("mail.action.junk"), i18n.T("mail.action.delete"), i18n.T("reader.more")}
}

// TestTitleActionsNeedAnOpenMessage: the reply and organise groups are in the
// title bar while a message is open, and gone with none: an empty list, or
// the scheduled list, which shows no reader. The sidebar's own 归档 row is not one.
func TestTitleActionsNeedAnOpenMessage(t *testing.T) {
	asMac(t)
	shown := func(h *harness, want bool) {
		t.Helper()
		for _, label := range titleActionLabels() {
			r, ok := h.tt.Find(label)
			if ok = ok && r.Y+r.H <= theme.TopBarHeight; ok != want {
				t.Errorf("%q shown = %v, want %v", label, ok, want)
			}
		}
	}
	h, accs := mailHarness(t, nil, "alice@example.com")
	h.settle()
	shown(h, false)
	m := h.deliverOne(accs[0], coretest.Msg("bob@example.com", accs[0].Email, "Plan", "body"))
	h.openThread(m.ThreadID)
	h.seeBody(m.ID)
	shown(h, true)
	if r, _ := h.tt.Find(i18n.T("reader.reply")); r.Y+r.H > theme.TopBarHeight {
		t.Errorf("the reply button at %+v is not in the title bar", r)
	}
	h.post(func() { h.navigate(Route{Page: PageMail, View: core.View{Unified: "scheduled"}}) })
	h.until("the scheduled list", func() bool { return h.app.route.View.Unified == "scheduled" })
	h.tt.Frame()
	shown(h, false)
}

// TestTitleBarAt960x600: in the least window, with the sidebar open or folded,
// the search field and the actions fit it, and the actions can be pressed.
func TestTitleBarAt960x600(t *testing.T) {
	asMac(t)
	for _, folded := range []bool{false, true} {
		t.Run(fmt.Sprintf("folded=%v", folded), func(t *testing.T) {
			h, accs := mailHarness(t, nil, "alice@example.com")
			m := h.deliverOne(accs[0], coretest.Msg("bob@example.com", accs[0].Email, "Plan", "body"))
			h.resize(960, 600)
			h.post(func() { h.app.sidebarHidden = folded })
			h.openThread(m.ThreadID)
			h.seeBody(m.ID)
			h.tt.Advance(2 * theme.MotionBase)
			var prev ui.Rect
			for _, label := range titleActionLabels() {
				r, ok := h.tt.Find(label)
				if !ok {
					t.Fatalf("no %q", label)
				}
				if r.X < 0 || r.X+r.W > 960 || r.Y < 0 || r.Y+r.H > theme.TopBarHeight || r.X < prev.X+prev.W {
					t.Errorf("%q at %+v is clipped or overlaps %+v", label, r, prev)
				}
				prev = r
			}
			if r, ok := h.tt.Find(i18n.T("mail.search")); !ok || r.X+r.W > prev.X {
				t.Errorf("the search field at %+v (found %v) runs into the actions", r, ok)
			}
			h.click(i18n.T("reader.reply"))
			h.click(i18n.T("mail.action.archive"))
			h.until("archived", func() bool { return h.countIn(h.folderOf(accs[0], "archive")) == 1 })
		})
	}
}

// TestSyncStatusRowUnderSettings: healthy/syncing states stay compact beside
// Settings, while retrying and error states elevate to a full-width alert card
// directly above Settings so the full reason and account name fit cleanly.
func TestSyncStatusRowUnderSettings(t *testing.T) {
	failed := func(kind string) func(*App, core.Account) {
		return func(a *App, acc core.Account) {
			a.onEvent(events.Event{Type: events.SyncFailed, AccountID: acc.ID, Kind: kind, Error: "x"})
		}
	}
	for _, c := range []struct {
		name  string
		do    func(*App, core.Account)
		want  string
		alert bool
	}{
		{"ok", func(a *App, acc core.Account) { a.onEvent(events.Event{Type: events.SyncFinished, AccountID: acc.ID}) }, "已同步 · 刚刚", false},
		{"syncing", func(a *App, acc core.Account) { a.onEvent(events.Event{Type: events.SyncStarted, AccountID: acc.ID}) }, i18n.T("shell.sync.syncing"), false},
		{"retrying", failed("connect"), "alice@example.com · 自动重试中", true},
		{"error", failed("tls"), "alice@example.com · 证书有问题", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			var acc core.Account
			h := newHarnessWith(t, []coretest.Option{coretest.WithoutAutoSync()}, func(e *coretest.Env) { acc = e.AddAccount(t, "alice@example.com") })
			h.until("initial load", func() bool { return h.app.loaded })
			h.post(func() { c.do(h.app, acc) })
			h.click(c.want) // pressing it opens the sync status popover
			h.see(i18n.T("shell.sync.all"))
			settings, ok := h.tt.Find(i18n.T("shell.nav.settings"))
			row, found := h.tt.Find(c.want)
			if chip, ok := h.tt.AccessByRole(ui.RoleButton, c.want); ok && !c.alert {
				row = chip.Bounds // the chip, not the popover's line saying the same
			}
			if !ok || !found {
				t.Fatalf("settings found %v, row %q found %v", ok, c.want, found)
			}
			if c.alert {
				if row.Y+row.H > settings.Y || row.X+row.W > theme.SidebarWidth {
					t.Errorf("alert card at %+v should sit above Settings %+v within sidebar width %v", row, settings, theme.SidebarWidth)
				}
			} else {
				if midDiff := (row.Y + row.H/2) - (settings.Y + settings.H/2); midDiff < -1 || midDiff > 1 || row.X < settings.X+settings.W || row.H != 28 || row.X+row.W > theme.SidebarWidth {
					t.Errorf("the sync chip at %+v is not 28 high beside Settings %+v in the sidebar", row, settings)
				}
			}
			allBtn, _ := h.tt.Find(i18n.T("shell.sync.all"))
			if allBtn.Y+allBtn.H > row.Y {
				t.Errorf("the popover at %+v does not open above %+v", allBtn, row)
			}
		})
	}
}

// TestSyncAlertMultiAccountSummary: when multiple accounts need attention, the
// elevated card summarizes the count rather than hiding the others.
func TestSyncAlertMultiAccountSummary(t *testing.T) {
	var a, b core.Account
	h := newHarnessWith(t, []coretest.Option{coretest.WithoutAutoSync()}, func(e *coretest.Env) {
		a, b = e.AddAccount(t, "alice@example.com"), e.AddAccount(t, "bob@example.com")
	})
	h.until("initial load", func() bool { return h.app.loaded })
	h.post(func() {
		h.app.onEvent(events.Event{Type: events.SyncFailed, AccountID: a.ID, Kind: "tls", Error: "bad cert"})
		live.Bump()
		h.app.onEvent(events.Event{Type: events.SyncFailed, AccountID: b.ID, Kind: "auth", Error: "bad pass"})
		live.Bump()
	})
	want := i18n.Tf("shell.sync.account", i18n.Tf("shell.sync.multi_accounts", "alice@example.com", 2), i18n.Tf("shell.sync.multi_error", 2))
	h.see(want)
	h.click(want)
	h.see(i18n.T("shell.sync.all"))
}

type crumbPage struct {
	sidebarMotionPage
	parent, current string
	ok              bool
	ups             *int
}

func (p crumbPage) Breadcrumb() (string, string, bool) { return p.parent, p.current, p.ok }
func (p crumbPage) BreadcrumbUp()                      { *p.ups++ }

// TestBreadcrumb: a page that has one shows it from x = 280 in place of a
// title and the search, its parent taking the page up; a page that has none
// shows nothing.
func TestBreadcrumb(t *testing.T) {
	asMac(t)
	for _, ok := range []bool{true, false} {
		t.Run(fmt.Sprintf("ok=%v", ok), func(t *testing.T) {
			ups := 0
			a := &App{route: Route{Page: PageSettings}, pages: map[Page]pageView{PageSettings: crumbPage{parent: "Parent", current: "Current", ok: ok, ups: &ups}}}
			tt := newTester(t, func() {
				theme.Apply(theme.Light())
				a.titleBar(theme.TopBarHeight)
			}, 960, 100)
			tt.Frame()
			parent, shown := tt.Find("Parent")
			_, current := tt.Find("Current")
			if shown != ok || current != ok {
				t.Fatalf("breadcrumb shown = %v, %v; want %v", shown, current, ok)
			}
			if ok && !near(parent.X, 280) {
				t.Errorf("the breadcrumb starts at x = %v, want 280", parent.X)
			}
			if _, found := tt.Find(i18n.T("mail.search")); found {
				t.Error("settings shows the search field")
			}
			if ok {
				if err := tt.Click("Parent"); err != nil || ups != 1 {
					t.Errorf("clicking the parent: err %v, %d ups, want 1", err, ups)
				}
			}
		})
	}
}

// TestBackLeavesSettingsWithoutHistory: with no history (settings restored at
// launch) the title bar's back still leaves settings, for the inbox.
func TestBackLeavesSettingsWithoutHistory(t *testing.T) {
	h, _ := withAccount(t)
	h.openSettings("general")
	h.post(func() { h.app.history, h.app.ahead = nil, nil })
	h.click(i18n.T("shell.back"))
	h.until("back in mail", func() bool { return h.app.route.Page == PageMail })
}

// TestSettingsSidebarFooterLeavesInOneClick: after browsing multiple settings
// pages, the pinned footer row returns straight to the page settings was opened
// from in a single click, without stepping back through settings history.
func TestSettingsSidebarFooterLeavesInOneClick(t *testing.T) {
	h, _ := withAccount(t)
	h.openSettings("general")
	h.post(func() {
		h.navigate(Route{Page: PageSettings, Settings: "models"})
		h.navigate(Route{Page: PageSettings, Settings: "about"})
	})
	h.click(i18n.Tf("shell.nav.back_to", i18n.T("shell.nav.mail")))
	h.until("back in mail in one click", func() bool { return h.app.route.Page == PageMail })

	h.post(func() {
		h.navigate(Route{Page: PageContacts})
		h.navigate(Route{Page: PageSettings, Settings: "general"})
		h.navigate(Route{Page: PageSettings, Settings: "labels"})
	})
	h.click(i18n.Tf("shell.nav.back_to", i18n.T("shell.nav.contacts")))
	h.until("back in contacts in one click", func() bool { return h.app.route.Page == PageContacts })
}

// TestMailTitleCountsAndSelection: the mail list header shows total message
// count, unread count when > 0, and multi-selection count when 2+ rows are
// selected (updating reactively on list selection changes without a full
// live.Bump), while keeping Junk/Trash free of unread counts and Drafts clean.
func TestMailTitleCountsAndSelection(t *testing.T) {
	old := goos
	goos = "windows"
	t.Cleanup(func() { goos = old })

	h, accs := mailHarness(t, []coretest.Option{coretest.WithoutAutoSync()}, "alice@example.com", "bob@example.com")
	h.resize(1280, 820)
	h.settle()

	h.put(accs[0], "INBOX", coretest.Msg("c@example.com", accs[0].Email, "First", "body"))
	h.put(accs[0], "INBOX", coretest.Msg("d@example.com", accs[0].Email, "Second", "body"))
	h.put(accs[1], "INBOX", coretest.Msg("e@example.com", accs[1].Email, "Third", "body"))
	h.syncNow(accs[0])
	h.syncNow(accs[1])

	// Unified inbox sums both accounts: 3 messages, 3 unread.
	h.waitMail("unified inbox shows total and unread", func() bool {
		_, sub := h.app.mail.Title()
		return sub == folderSub(3, 3, 0) && h.tt.HasText(sub)
	})

	// Switch to alice's inbox: 2 messages, 2 unread.
	aliceInbox := h.folderOf(accs[0], "inbox").ID
	h.post(func() { h.navigate(Route{Page: PageMail, View: core.View{FolderID: aliceInbox}}) })
	h.waitMail("alice inbox 2 total 2 unread", func() bool {
		_, sub := h.app.mail.Title()
		return len(h.items()) == 2 && sub == folderSub(2, 2, 0) && h.tt.HasText(sub)
	})

	// Mark both messages read: total count stays visible even with 0 unread.
	page, err := h.env.Svc.ListMessages(t.Context(), core.View{FolderID: aliceInbox}, "", 10)
	if err != nil || len(page.Items) != 2 {
		t.Fatalf("alice inbox messages: %v (%d)", err, len(page.Items))
	}
	if err := h.env.Svc.SetFlags(t.Context(), []int64{page.Items[0].ID, page.Items[1].ID}, []string{`\Seen`}, nil); err != nil {
		t.Fatal(err)
	}
	h.post(func() { h.app.mail.reload() })
	h.waitMail("alice inbox 2 total 0 unread", func() bool {
		_, sub := h.app.mail.Title()
		return sub == folderSub(2, 0, 0) && h.tt.HasText(sub)
	})

	// Multi-select 2 rows without live.Bump: header reactively adds "2 selected"
	// without changing titleKey (so the title bar, tabs and search are not rebuilt).
	keyBefore := h.app.titleKey()
	items := h.items()
	ls := h.app.mail.ls()
	ls.sel.Clear()
	ls.sel.Add(items[0].key())
	ls.sel.Add(items[1].key())
	h.tt.Frame()
	if keyAfter := h.app.titleKey(); keyAfter != keyBefore {
		t.Fatalf("titleKey changed on selection: %+v -> %+v", keyBefore, keyAfter)
	}
	wantSel := folderSub(2, 0, 2)
	if _, sub := h.app.mail.Title(); sub != wantSel {
		t.Fatalf("multi-select subtitle = %q, want %q", sub, wantSel)
	}
	if !h.tt.HasText(wantSel) {
		t.Fatalf("header did not render multi-select subtitle %q", wantSel)
	}

	// Narrow 960x600 window keeps filter tabs unclipped inside the list column.
	h.resize(960, 600)
	h.tt.Frame()
	unreadTab, ok := h.tt.Find(i18n.T("mail.filter.unread"))
	if !ok || unreadTab.W <= 0 {
		t.Fatalf("unread filter tab missing or clipped at 960x600: %+v (%v)", unreadTab, ok)
	}
	if titleRect, ok := h.tt.Find(i18n.T("mail.folder.inbox")); ok {
		maxRight := titleRect.X + h.app.listWidth() + 8
		if unreadTab.X+unreadTab.W > maxRight {
			t.Fatalf("unread filter tab %+v overflows list column right edge %.1f at 960x600", unreadTab, maxRight)
		}
	}

	// Collapsing back to 1 selected row drops the selected count (still without live.Bump).
	ls.sel.Replace(items[0].key())
	h.tt.Frame()
	if _, sub := h.app.mail.Title(); sub != folderSub(2, 0, 0) {
		t.Fatalf("single-select subtitle = %q, want %q", sub, folderSub(2, 0, 0))
	}
	if !h.tt.HasText(folderSub(2, 0, 0)) {
		t.Fatalf("header did not return to %q after collapsing selection", folderSub(2, 0, 0))
	}

	// Trash shows total without unread count.
	h.put(accs[0], "Trash", coretest.Msg("f@example.com", accs[0].Email, "Binned", "body"))
	h.syncNow(accs[0])
	trash := h.folderOf(accs[0], "trash").ID
	h.post(func() { h.navigate(Route{Page: PageMail, View: core.View{FolderID: trash}}) })
	h.waitMail("trash shows total without unread", func() bool {
		_, sub := h.app.mail.Title()
		return sub == folderSub(1, 0, 0)
	})

	// Drafts keeps an empty subtitle (does not show IMAP folder total).
	h.post(func() { h.navigate(Route{Page: PageMail, View: localDrafts(accs[0].ID)}) })
	h.waitMail("local drafts has empty subtitle", func() bool {
		title, sub := h.app.mail.Title()
		return title == i18n.T("mail.folder.drafts") && sub == ""
	})

	// Missing per-account label returns an empty subtitle (not "0 messages").
	lbl, err := h.env.Svc.CreateLabel(t.Context(), core.LabelInput{Name: "Work", Color: "blue", Icon: "bill"})
	if err != nil {
		t.Fatal(err)
	}
	h.post(func() { h.app.load() })
	h.waitMail("label loaded", func() bool {
		_, ok := h.app.label(lbl.ID)
		return ok
	})
	h.post(func() { h.navigate(Route{Page: PageMail, View: core.View{AccountID: 999999, LabelID: lbl.ID}}) })
	h.waitMail("missing per-account label has empty subtitle", func() bool {
		title, sub := h.app.mail.Title()
		return title == "Work" && sub == ""
	})

	// Account with a MailboxOnly identity omits total on its own Inbox and Sent
	// (which hide mail per ADR 0052), while All Inboxes still shows the total.
	if _, err := h.env.Svc.AddIdentity(t.Context(), accs[0].ID, core.IdentityInput{
		Email:   "contact@example.com",
		Mailbox: core.MailboxOnly,
	}); err != nil {
		t.Fatal(err)
	}
	h.post(func() { h.app.load() })
	h.waitMail("identity loaded", func() bool { return len(h.app.identities) == 1 })
	h.post(func() { h.navigate(Route{Page: PageMail, View: core.View{FolderID: aliceInbox}}) })
	h.waitMail("mailbox-only inbox omits total", func() bool {
		_, sub := h.app.mail.Title()
		return sub == ""
	})
	if sent := h.folderOf(accs[0], "sent"); sent.ID != 0 {
		h.post(func() { h.navigate(Route{Page: PageMail, View: core.View{FolderID: sent.ID}}) })
		h.waitMail("identity account sent omits total", func() bool {
			_, sub := h.app.mail.Title()
			return sub == ""
		})
	}
	h.post(func() { h.navigate(Route{Page: PageMail, View: core.View{Unified: "inbox"}}) })
	h.waitMail("unified inbox keeps total with mailbox-only identity", func() bool {
		_, sub := h.app.mail.Title()
		return sub == folderSub(3, 1, 0)
	})
}

func TestFolderSubEnglishPlurals(t *testing.T) {
	t.Cleanup(func() { i18n.SetLanguage("zh-CN") })
	i18n.SetLanguage("en")
	cases := []struct {
		total, unread, sel int
		want               string
	}{
		{0, 0, 0, "0 messages"},
		{1, 0, 0, "1 message"},
		{39, 0, 0, "39 messages"},
		{39, 3, 0, "39 messages · 3 unread"},
		{39, 0, 2, "39 messages · 2 selected"},
		{39, 3, 2, "39 messages · 3 unread · 2 selected"},
		{39, 0, 1, "39 messages"},
	}
	for _, tc := range cases {
		if got := folderSub(tc.total, tc.unread, tc.sel); got != tc.want {
			t.Errorf("folderSub(%d, %d, %d) = %q, want %q", tc.total, tc.unread, tc.sel, got, tc.want)
		}
	}
}
