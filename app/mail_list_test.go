package app

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/emersion/go-imap/v2"
	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/coretest"
	gomail "github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/live"
)

// mailHarness is a harness with an account per email, on the mail page.
func mailHarness(t *testing.T, opts []coretest.Option, emails ...string) (*harness, []core.Account) {
	t.Helper()
	var accs []core.Account
	h := newHarnessWith(t, opts, func(e *coretest.Env) {
		for _, em := range emails {
			acc := e.AddAccount(t, em)
			// The background sync's first round makes the folders: finish it before the App
			// starts, whose list would not read them again while the test holds its clock.
			if e.AutoSync() {
				if err := e.Svc.SyncNow(context.Background(), acc.ID); err != nil {
					t.Fatal(err)
				}
			}
			accs = append(accs, acc)
		}
	})
	h.until("the mail page", func() bool { return h.app.loaded && h.app.route.Page == PageMail && !h.app.mail.list.loading })
	return h, accs
}

// put appends raw to the account's folder on its server, without a sync.
func (h *harness) put(acc core.Account, folder string, raw []byte) {
	h.t.Helper()
	if _, err := h.env.IMAP(acc.ID).User.Append(folder, bytes.NewReader(raw), &imap.AppendOptions{}); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) syncNow(acc core.Account) {
	h.t.Helper()
	if err := h.env.Svc.SyncNow(context.Background(), acc.ID); err != nil {
		h.t.Fatal(err)
	}
}

// waitMail fires throttled refreshes until cond holds.
func (h *harness) waitMail(desc string, cond func() bool) {
	h.t.Helper()
	h.until(desc, func() bool {
		h.advance(refreshEvery)
		return cond()
	})
}

func (h *harness) folderOf(acc core.Account, role string) core.Folder {
	h.t.Helper()
	fs, err := h.env.Svc.ListFolders(context.Background(), acc.ID)
	if err != nil {
		h.t.Fatal(err)
	}
	for _, f := range fs {
		if f.Role == role {
			return f
		}
	}
	h.t.Fatalf("account %s has no %s folder", acc.Email, role)
	return core.Folder{}
}

func (h *harness) countIn(f core.Folder) int {
	h.t.Helper()
	page, err := h.env.Svc.ListMessages(context.Background(), core.View{FolderID: f.ID}, "", 200)
	if err != nil {
		h.t.Fatal(err)
	}
	return len(page.Items)
}

func at(base time.Time, hoursAgo int) coretest.MsgOption {
	return coretest.Date(base.Add(-time.Duration(hoursAgo) * time.Hour))
}

// putMany puts n messages "msg 000" (newest) … into the INBOX and syncs.
func (h *harness) putMany(acc core.Account, n int) {
	base := h.clock.Now()
	for i := range n {
		h.put(acc, "INBOX", coretest.Msg("bob@example.com", acc.Email, fmt.Sprintf("msg %03d", i), "body", at(base, i)))
	}
	h.syncNow(acc)
}

func (h *harness) items() []mailItem { return h.app.mail.items }

func noDuplicates(t *testing.T, items []mailItem) {
	t.Helper()
	seen := map[int64]bool{}
	for _, it := range items {
		if seen[it.ID] {
			t.Fatalf("item %d listed twice", it.ID)
		}
		seen[it.ID] = true
	}
}

// scrollLoad scrolls to the end until n items are loaded.
func (h *harness) scrollLoad(n int) {
	h.t.Helper()
	h.until(fmt.Sprintf("%d items", n), func() bool {
		h.app.mail.main.list.ScrollToEnd()
		h.tt.Frame()
		return len(h.items()) == n
	})
}

// A posted sync update can land between the two halves of one click.
func TestMailClickAcrossRefresh(t *testing.T) {
	for _, target := range []string{"sidebar", "list", "action"} {
		t.Run(target, func(t *testing.T) {
			h, accs := mailHarness(t, nil, "alice@example.com")
			h.putMany(accs[0], 2)
			h.waitMail("two messages", func() bool { return len(h.items()) == 2 })
			first, second := h.items()[0], h.items()[1]
			h.openThread(first.ID)
			p := h.app.mail
			h.until("reader ready", func() bool { return p.reader.loaded && !p.list.loading })
			label := map[string]string{
				"sidebar": i18n.T("mail.unified.starred"),
				"list":    second.Subject,
				"action":  i18n.T("mail.action.star"),
			}[target]
			r, ok := h.tt.Find(label)
			if !ok {
				t.Fatalf("no %q", label)
			}
			pt := ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2}
			h.tt.MoveTo(pt)
			h.tt.Press(pt, 0)
			seq := p.reloadSeq
			if target == "action" {
				// A changed unread count also rebuilds the title next to the button.
				// Two arrivals outnumber even a concurrent mark-read of the first thread.
				for i, subject := range []string{"more", "another"} {
					h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", accs[0].Email, subject, "body", at(h.clock.Now(), 2+i)))
				}
				h.syncNow(accs[0])
				h.post(p.reload)
			} else {
				h.post(p.refreshList)
			}
			h.until("refresh landed", func() bool { return p.reloadSeq > seq && !p.list.loading && !p.reader.read.loading })
			h.tt.Release(pt)
			switch target {
			case "sidebar":
				if h.app.route.View.Unified != "starred" {
					t.Fatalf("sidebar click lost: %+v", h.app.route)
				}
			case "list":
				if h.app.route.ThreadID != second.ID {
					t.Fatalf("list click lost: %+v", h.app.route)
				}
			case "action":
				h.waitMail("the open thread starred", p.reader.starred)
				if h.app.route.ThreadID != first.ID {
					t.Fatalf("star click lost: %+v", h.app.route)
				}
			}
		})
	}
}

func TestSidebarRefreshAfterCanceledClick(t *testing.T) {
	h, _ := mailHarness(t, nil, "alice@example.com")
	r := h.findSidebar(i18n.T("mail.unified.starred"))
	pt := ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2}
	h.tt.MoveTo(pt)
	h.tt.Press(pt, 0)
	h.app.accounts[0].Alias = "Renamed"
	live.Bump()
	h.tt.Frame()
	if h.tt.HasText("Renamed") {
		t.Fatal("sidebar replaced while pressed")
	}
	h.tt.Release(ui.Point{})
	h.tt.Frame()
	if !h.tt.HasText("Renamed") || h.app.route.View.Unified != "inbox" {
		t.Fatal("releasing outside should refresh the sidebar without navigating")
	}
}

func TestSidebarAccountsAndViews(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com", "carol@example.com")
	alias := "Work"
	if _, err := h.env.Svc.UpdateAccount(context.Background(), accs[0].ID, core.AccountPatch{Alias: &alias}); err != nil {
		t.Fatal(err)
	}
	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", accs[0].Email, "to alice", "x"))
	h.syncNow(accs[0])
	h.put(accs[1], "INBOX", coretest.Msg("bob@example.com", accs[1].Email, "to carol", "x"))
	h.syncNow(accs[1])
	h.waitMail("both accounts and their mail", func() bool {
		return h.tt.HasText("Work") && h.tt.HasText("carol@example.com") && h.app.mail.inboxUnread() == 2
	})
	for _, s := range []string{"写邮件", "全部收件箱", "已标星", "2"} {
		h.see(s)
	}
	// Per-account inboxes sit directly under All Inboxes; Other folders list
	// the remaining roles in order (flagged, drafts, sent, archive, trash).
	allIn, _ := h.tt.Find("全部收件箱")
	workIn, ok1 := h.tt.Find("Work · 收件箱")
	carolIn, ok2 := h.tt.Find("carol@example.com · 收件箱")
	if !ok1 || !ok2 || !(allIn.Y < workIn.Y && workIn.Y < carolIn.Y) {
		t.Fatalf("inbox rows under All Inboxes: all=%v work=%v(%v) carol=%v(%v)", allIn, workIn, ok1, carolIn, ok2)
	}
	h.click("carol@example.com · 收件箱")
	if v := h.app.route.View; v.FolderID != h.folderOf(accs[1], "inbox").ID {
		t.Fatalf("clicking carol's inbox sub-row navigated to %+v", v)
	}
	var ys []float32
	for _, name := range []string{"草稿", "已发送", "归档", "已删除"} {
		r, ok := h.tt.Find(name)
		if !ok {
			t.Fatalf("no folder %s: %q", name, h.tt.Texts())
		}
		ys = append(ys, r.Y)
	}
	if !slices.IsSorted(ys) {
		t.Fatalf("folders out of order: %v", ys)
	}
	count := func(s string) int {
		n := 0
		for _, x := range h.tt.Texts() {
			if x == s {
				n++
			}
		}
		return n
	}
	if n := count("已发送"); n != 1 {
		t.Fatalf("%d 已发送 folders, want only the first account's", n)
	}
	if n := count("已标星"); n != 2 {
		t.Fatalf("%d 已标星, want the unified one and the first account's", n)
	}
	other := i18n.T("mail.other_folders")
	h.click("carol@example.com · " + other) // unfolds the second account, animated: wait for its end
	h.until("both accounts' 已发送", func() bool { return count("已发送") == 2 })
	h.click("Work · " + other)
	h.until("one 已发送 folder after collapsing", func() bool { return count("已发送") == 1 })
	h.click("已标星")
	if v := h.app.route.View; v.Unified != "starred" {
		t.Fatalf("view %+v", v)
	}
	// carol's 已标星 sits right between her account row and local drafts
	carolRow, _ := h.tt.Find("carol@example.com · " + other)
	drafts, _ := h.tt.Find("草稿")
	h.tt.ClickAt(ui.Point{X: drafts.X + drafts.W/2, Y: (carolRow.Y + carolRow.H + drafts.Y) / 2})
	h.drain()
	h.tt.Frame()
	if v := h.app.route.View; v != accountStarred(accs[1].ID) {
		t.Fatalf("view %+v", v)
	}
	h.click("归档") // carol's: alice's group is collapsed
	if v := h.app.route.View; v.FolderID != h.folderOf(accs[1], "archive").ID {
		t.Fatalf("view %+v", v)
	}
	h.headerMenu(i18n.T("mail.other_folders"), "添加账户")
	if h.app.route.Page != PageSettings || h.app.addAccount == nil {
		t.Fatalf("route %+v, sheet %v", h.app.route, h.app.addAccount != nil)
	}
}

func TestThreadListShowsThreads(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	base := h.clock.Now()
	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "Plan", "one", coretest.MessageID("a@x"), at(base, 3)))
	h.put(accs[0], "INBOX", coretest.Msg("carol@example.com", "alice@example.com", "Re: Plan", "two", coretest.MessageID("b@x"), coretest.InReplyTo("a@x"), at(base, 2)))
	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "Re: Plan", "three", coretest.MessageID("c@x"), coretest.InReplyTo("b@x"), at(base, 1)))
	h.syncNow(accs[0])
	h.waitMail("one thread of three", func() bool {
		return len(h.items()) == 1 && h.items()[0].Count == 3
	})
	h.see("3")
	h.see("08:00")             // today: HH:mm
	h.see("alice@example.com") // a lone account is grouped too, as in the design
	h.see("收件箱")
	h.click("three")
	if h.app.route.ThreadID != h.items()[0].ID {
		t.Fatalf("route %+v", h.app.route)
	}
}

// TestTopGroup: the list header names the group at the top of the list, so
// scrolled past today's rows it reads 昨天, not 今天.
func TestTopGroup(t *testing.T) {
	now := time.Date(2026, 10, 9, 9, 0, 0, 0, time.Local)
	var rows []mailItem
	for _, d := range []time.Time{now.Add(-time.Hour), now.Add(-2 * time.Hour), now.Add(-20 * time.Hour), now.Add(-21 * time.Hour)} {
		var it mailItem
		it.Date = d
		rows = append(rows, it)
	}
	es := (&mailPage{a: &App{clock: newFakeClock()}}).entries(rows) // 今天 ×2, 昨天 heading, 昨天 ×2
	for _, c := range []struct {
		first int
		want  string
	}{{0, "今天"}, {1, "今天"}, {2, "昨天"}, {3, "昨天"}, {99, "今天"}} {
		if got := topGroup(now, rows, es, c.first); got != c.want {
			t.Errorf("topGroup(first %d) = %q, want %q", c.first, got, c.want)
		}
	}
}

func TestListTime(t *testing.T) {
	now := time.Date(2026, 10, 9, 9, 0, 0, 0, time.Local) // a Friday
	for _, c := range []struct {
		t    time.Time
		want string
	}{
		{now.Add(-time.Hour), "08:00"},
		{now.Add(-10 * time.Hour), "昨天"},
		{now.AddDate(0, 0, -4), "周一"},
		{now.AddDate(0, 0, -5), "10/04"}, // last week's Sunday
		{now.AddDate(0, 0, -7), "10/02"},
		{now.AddDate(0, 0, -11), "9/28"},
	} {
		if got := listTime(now, c.t); got != c.want {
			t.Errorf("listTime(%v) = %q, want %q", c.t, got, c.want)
		}
	}
	monday := time.Date(2026, 10, 12, 9, 0, 0, 0, time.Local)
	for _, c := range []struct {
		t    time.Time
		want string
	}{
		{monday.AddDate(0, 0, -1), "昨天"},
		{monday.AddDate(0, 0, -2), "10/10"}, // Saturday: the week before
	} {
		if got := listTime(monday, c.t); got != c.want {
			t.Errorf("on Monday listTime(%v) = %q, want %q", c.t, got, c.want)
		}
	}

	t.Cleanup(func() { i18n.SetLanguage("zh-CN") })
	i18n.SetLanguage("de")
	live.Bump()
	for _, c := range []struct {
		t    time.Time
		want string
	}{
		{now.Add(-time.Hour), "08:00"},
		{now.Add(-10 * time.Hour), "Gestern"},
		{now.AddDate(0, 0, -4), "Mo."},
		{now.AddDate(0, 0, -5), "04.10."},
		{now.AddDate(0, 0, -11), "28.09."},
		{now.AddDate(-1, 0, 0), "09.10.2025"},
	} {
		if got := listTime(now, c.t); got != c.want {
			t.Errorf("de listTime(%v) = %q, want %q", c.t, got, c.want)
		}
	}
}

func TestThreadViewOff(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "Plan", "one", coretest.MessageID("a@x")))
	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "Re: Plan", "two", coretest.MessageID("b@x"), coretest.InReplyTo("a@x")))
	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "Re: Plan", "three", coretest.MessageID("c@x"), coretest.InReplyTo("b@x")))
	h.syncNow(accs[0])
	h.waitMail("one thread", func() bool { return len(h.items()) == 1 })
	ctx := context.Background()
	st, err := h.env.Svc.GetSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	st.ThreadView = false
	if _, err := h.env.Svc.SetSettings(ctx, st); err != nil {
		t.Fatal(err)
	}
	h.waitMail("three messages", func() bool { return len(h.items()) == 3 && !h.app.mail.threads })
	h.click("two")
	if h.app.route.MessageID == 0 || h.app.route.ThreadID != h.items()[0].Msg.ThreadID {
		t.Fatalf("route %+v", h.app.route)
	}
}

func TestThreadListPagesOnScroll(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	h.putMany(accs[0], 120)
	h.waitMail("the first page", func() bool { return len(h.items()) >= 50 })
	for range 5 {
		h.advance(refreshEvery)
	}
	if n := len(h.items()); n != 50 {
		t.Fatalf("%d items before scrolling, want 50", n)
	}
	h.scrollLoad(100)
	h.scrollLoad(120)
	noDuplicates(t, h.items())
	h.app.mail.main.list.ScrollToEnd()
	h.see("msg 119")
}

func TestRefreshKeepsLoadedRange(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	h.putMany(accs[0], 120)
	h.waitMail("the first page", func() bool { return len(h.items()) == 50 })
	h.click("msg 000")
	first := h.items()[0]
	if h.app.route.ThreadID != first.ID {
		t.Fatalf("route %+v", h.app.route)
	}
	h.scrollLoad(100)
	h.scrollLoad(120)
	// the list counts date headings too: row 60 is the entry after its own
	es := h.app.mail.entries(h.items())
	at := slices.IndexFunc(es, func(e listEntry) bool { return e.head == "" && e.row == 60 })
	h.app.mail.main.list.ScrollTo(at, style.Start)
	h.until("row 60 on top", func() bool { top, _ := h.app.mail.main.list.Visible(); return top > at-4 && top <= at }) // the pinned heading may cover a line
	top0, _ := h.app.mail.main.list.Visible()
	anchor := h.items()[rowOf(es, top0)].ID

	// The next refresh stops once it has read the list, until the new mail is in.
	entered, release := make(chan struct{}), make(chan struct{})
	var held atomic.Bool
	h.app.mail.fetched = func() {
		if held.CompareAndSwap(false, true) { // only the first refresh waits
			close(entered)
			<-release
		}
	}
	target := h.items()[110] // on the third page
	th, err := h.env.Svc.GetThread(context.Background(), target.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.env.Svc.SetFlags(context.Background(), []int64{th.Messages[0].ID}, []string{`\Seen`}, nil); err != nil {
		t.Fatal(err)
	}
	h.until("a refresh in flight", func() bool {
		h.advance(refreshEvery)
		select {
		case <-entered:
			return true
		default:
			return false
		}
	})
	h.put(accs[0], "INBOX", coretest.Msg("dan@example.com", "alice@example.com", "newcomer", "x"))
	h.syncNow(accs[0])
	h.settle() // the new mail's events are in: the next refresh supersedes the one held
	close(release)
	h.waitMail("the new mail and the read row", func() bool {
		i := slices.IndexFunc(h.items(), func(it mailItem) bool { return it.ID == target.ID })
		return len(h.items()) == 121 && i >= 0 && h.items()[i].Unread == 0
	})
	for range 3 {
		h.advance(refreshEvery)
	}
	noDuplicates(t, h.items())
	if n := len(h.items()); n != 121 || h.items()[0].Subject != "newcomer" {
		t.Fatalf("%d items, first %q", n, h.items()[0].Subject)
	}
	if h.app.route.ThreadID != first.ID || !h.app.mail.main.sel.Has(first.key()) || h.app.mail.main.sel.Len() != 1 {
		t.Fatalf("the choice moved: route %+v", h.app.route)
	}
	top, _ := h.app.mail.main.list.Visible()
	if top = rowOf(h.app.mail.entries(h.items()), top); h.items()[top].ID != anchor {
		t.Fatalf("the anchor moved: row %d is %q", top, h.items()[top].Subject)
	}
}

func TestUnreadFilter(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	base := h.clock.Now()
	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "old news", "x", at(base, 2)))
	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "fresh", "x", at(base, 1)))
	h.syncNow(accs[0])
	h.waitMail("two threads", func() bool { return len(h.items()) == 2 })
	th, err := h.env.Svc.GetThread(context.Background(), h.items()[1].ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.env.Svc.SetFlags(context.Background(), []int64{th.Messages[0].ID}, []string{`\Seen`}, nil); err != nil {
		t.Fatal(err)
	}
	h.waitMail("one read", func() bool { return h.items()[1].Unread == 0 })
	h.click("未读")
	if h.tt.HasText("old news") || !h.tt.HasText("fresh") {
		t.Fatalf("unread filter shows %q", h.tt.Texts())
	}
	h.click("全部")
	h.see("old news")
}

// An all-read folder with more than one page shows the unread empty state when
// 未读 is picked, and does not keep paging through the rest of the folder.
func TestUnreadFilterAllReadMultiPage(t *testing.T) {
	h, accs := mailHarness(t, []coretest.Option{coretest.WithoutAutoSync()}, "alice@example.com")
	base := h.clock.Now()
	for i := range pageSize + 5 {
		h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", fmt.Sprintf("read-%02d", i), "x", at(base, i+1)))
	}
	h.syncNow(accs[0])
	h.waitMail("first page loaded with cursor", func() bool {
		return len(h.items()) == pageSize && h.app.mail.cursor != ""
	})
	inbox := h.folderOf(accs[0], "inbox").ID
	if _, err := h.env.Svc.MarkAllAsRead(context.Background(), core.View{FolderID: inbox}); err != nil {
		t.Fatal(err)
	}
	h.post(func() { h.app.mail.reload() })
	h.waitMail("all read with cursor", func() bool {
		f := h.folderOf(accs[0], "inbox")
		return f.Unread == 0 && len(h.items()) == pageSize && h.app.mail.cursor != ""
	})

	h.click("未读")
	h.see(i18n.T("mail.no_unread_messages"))
	if h.app.mail.pagingUnread() {
		t.Fatal("pagingUnread() = true on an all-read folder")
	}
	h.settle()
	if got := len(h.items()); got != pageSize {
		t.Fatalf("all-read unread filter loaded extra pages: len(items) = %d, want %d", got, pageSize)
	}
}

// The unread filter keeps the mail open in its list once the reader marks it
// read, through a refresh, until another mail opens or a filter is chosen.
func TestUnreadFilterKeepsOpenMail(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	base := h.clock.Now()
	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "first", "x", at(base, 1)))
	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "second", "x", at(base, 2)))
	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "old news", "x", at(base, 3)))
	h.syncNow(accs[0])
	h.waitMail("three threads", func() bool { return len(h.items()) == 3 })
	old, err := h.env.Svc.GetThread(context.Background(), h.items()[2].ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.env.Svc.SetFlags(context.Background(), []int64{old.Messages[0].ID}, []string{`\Seen`}, nil); err != nil {
		t.Fatal(err)
	}
	h.waitMail("old news read", func() bool { return h.items()[2].Unread == 0 })
	shown := func() []string {
		var out []string
		for _, it := range h.app.mail.shown() {
			out = append(out, it.Subject)
		}
		return out
	}
	want := func(desc string, subjects ...string) {
		t.Helper()
		h.waitMail(desc, func() bool { return slices.Equal(shown(), subjects) })
	}

	h.click("未读")
	want("the unread mail", "first", "second")
	h.click("first")
	h.waitMail("first read by the reader", func() bool { return h.items()[0].Unread == 0 })
	want("first kept while open", "first", "second")

	h.click("first") // the list has the focus again
	h.tt.Key(0, ui.KeyDown)
	h.waitMail("second read by the reader", func() bool { return h.items()[1].Unread == 0 })
	want("first gone, second kept", "second")

	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "newest", "x", at(base, 0)))
	h.syncNow(accs[0])
	want("second kept through new mail", "newest", "second")

	h.click("全部")
	want("all the mail", "newest", "first", "second", "old news")
	h.click("未读")
	want("the filter applies to the open mail", "newest")
}

// An empty unread list is an answer, not a request to page the rest of the
// mail in: it used to load a page per frame, which flipped the placeholder
// rows and 没有未读邮件 against each other for as long as the mail lasted.
func TestUnreadFilterEmptyDoesNotPage(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	h.putMany(accs[0], 120)
	h.waitMail("the first page", func() bool { return len(h.items()) == 50 })
	page, err := h.env.Svc.ListMessages(context.Background(), core.View{Unified: "inbox"}, "", 200)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]int64, 0, len(page.Items))
	for _, m := range page.Items {
		ids = append(ids, m.ID)
	}
	if err := h.env.Svc.SetFlags(context.Background(), ids, []string{`\Seen`}, nil); err != nil {
		t.Fatal(err)
	}
	h.waitMail("all read", func() bool { return h.items()[0].Unread == 0 })

	h.click("未读")
	h.see(i18n.T("mail.no_unread_messages"))
	h.until("the list idle", func() bool { return !h.app.mail.list.loading })
	items := len(h.items())
	for range 5 {
		h.tt.Frame()
		h.tt.Advance(time.Second / 60)
	}
	if n := len(h.items()); n != items {
		t.Fatalf("the empty unread list paged itself: %d -> %d items", items, n)
	}
	if !h.tt.HasText(i18n.T("mail.no_unread_messages")) {
		t.Fatalf("the empty unread list does not say so: %q", h.tt.Texts())
	}
}

// An unread mail past the loaded pages is still found: the title counts it, so
// the empty unread list pages on instead of saying 没有未读邮件.
func TestUnreadFilterPagesToUnread(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	h.putMany(accs[0], 120)
	h.waitMail("the first page", func() bool { return len(h.items()) == 50 })
	page, err := h.env.Svc.ListMessages(context.Background(), core.View{Unified: "inbox"}, "", 200)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]int64, 0, len(page.Items))
	for _, m := range page.Items[:len(page.Items)-1] { // the oldest stays unread
		ids = append(ids, m.ID)
	}
	if err := h.env.Svc.SetFlags(context.Background(), ids, []string{`\Seen`}, nil); err != nil {
		t.Fatal(err)
	}
	h.waitMail("all but one read", func() bool { return h.items()[0].Unread == 0 })

	h.click("未读")
	h.until("the unread mail", func() bool { return len(h.app.mail.shown()) == 1 })
	if h.tt.HasText(i18n.T("mail.no_unread_messages")) {
		t.Fatalf("the unread list says it is empty: %q", h.tt.Texts())
	}
}

func TestSearch(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "Invoice March", "pay"))
	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "Lunch", "eat"))
	h.syncNow(accs[0])
	h.waitMail("two threads", func() bool { return len(h.items()) == 2 })
	openListSearch(h)
	h.see("只搜索已同步到本机的邮件")
	h.typeText("Invoice")
	h.tt.Key(0, ui.KeyEnter)
	h.until("the search result", func() bool { return h.app.mail.searched && len(h.app.mail.results) == 1 })
	if h.tt.HasText("Lunch") || !h.tt.HasText("Invoice March") {
		t.Fatalf("search shows %q", h.tt.Texts())
	}
	h.tt.Key(0, ui.KeyEscape)
	h.see("Lunch")
	if h.app.mail.searched || h.tt.HasText("只搜索已同步到本机的邮件") {
		t.Fatal("Escape did not leave the search")
	}
	h.click("搜索") // the sidebar's button opens the palette
	h.until("the palette", func() bool { return paletteShown(h) })
}

// The empty search says which range was searched: the account's, the one
// all searched accounts share, else none; all mail needs no parenthesis.
func TestSearchedDescFollowsRange(t *testing.T) {
	p := &mailPage{a: &App{accounts: []core.Account{{ID: 1, Sync: core.SyncRange{Limit: 2000}}}}}
	if got := p.searchedDesc(); got != "只搜索了已同步到本机的邮件（每个文件夹最近 2000 封）。换个关键词，或者让 Wit 帮你找。" {
		t.Fatalf("2000: %q", got)
	}
	p.a.accounts = append(p.a.accounts, core.Account{ID: 2, Sync: core.SyncRange{Months: 3}})
	plain := "只搜索了已同步到本机的邮件。换个关键词，或者让 Wit 帮你找。"
	if got := p.searchedDesc(); got != plain {
		t.Fatalf("mixed: %q", got)
	}
	p.sf.accSet, p.sf.acc = true, 2
	if got := p.searchedDesc(); got != "只搜索了已同步到本机的邮件（最近 3 个月）。换个关键词，或者让 Wit 帮你找。" {
		t.Fatalf("months: %q", got)
	}
	p.a.accounts[1].Sync = core.SyncRange{}
	if got := p.searchedDesc(); got != plain {
		t.Fatalf("all: %q", got)
	}
}

func TestKeyboardArchiveDelete(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	base := h.clock.Now()
	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "first", "x", at(base, 1)))
	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "second", "x", at(base, 2)))
	h.syncNow(accs[0])
	h.waitMail("two threads", func() bool { return len(h.items()) == 2 })
	h.click("first")
	h.waitMail("first read by the reader", func() bool { return h.items()[0].Unread == 0 })
	h.click("first") // the list has the focus again
	h.tt.Key(0, ui.KeyU)
	h.waitMail("first unread", func() bool { return h.items()[0].Unread == 1 })
	h.tt.Key(0, ui.KeyS)
	h.until("first starred", func() bool {
		page, err := h.env.Svc.ListMessages(context.Background(), core.View{Unified: "starred"}, "", 10)
		return err == nil && len(page.Items) == 1
	})
	h.tt.Key(0, ui.KeyE)
	h.waitMail("first archived", func() bool { return len(h.items()) == 1 })
	if n := h.countIn(h.folderOf(accs[0], "archive")); n != 1 {
		t.Fatalf("%d in Archive", n)
	}
	h.click("second")
	h.tt.Key(ui.Shift, ui.Key3)
	h.waitMail("second deleted", func() bool { return len(h.items()) == 0 })
	if n := h.countIn(h.folderOf(accs[0], "trash")); n != 1 {
		t.Fatalf("%d in Trash", n)
	}
}

// Archiving the open mail moves the reader, and the list's choice, on to the
// row after it; with no row left the reader closes.
func TestArchiveAdvances(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	base := h.clock.Now()
	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "first", "x", at(base, 1)))
	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "second", "x", at(base, 2)))
	h.syncNow(accs[0])
	h.waitMail("two threads", func() bool { return len(h.items()) == 2 })
	second := h.items()[1].ID
	h.click("first")
	h.waitMail("first read by the reader", func() bool { return h.items()[0].Unread == 0 })
	h.click("first") // the list has the focus again
	h.tt.Key(0, ui.KeyE)
	if r := h.app.route; r.ThreadID != second {
		t.Fatalf("the reader shows %+v, want thread %d", r, second)
	}
	h.waitMail("first archived", func() bool { return len(h.items()) == 1 })
	h.tt.Frame()
	if got := h.app.mail.chosen(h.items()); len(got) != 1 || got[0].ID != second {
		t.Fatalf("the list chose %+v, want thread %d", got, second)
	}
	h.click("second")
	h.tt.Key(0, ui.KeyE)
	h.waitMail("second archived", func() bool { return len(h.items()) == 0 })
	if r := h.app.route; r.ThreadID != 0 || r.MessageID != 0 {
		t.Fatalf("the reader still shows %+v", r)
	}
}

// Two archives in a row, the second before the first leaves the list, close
// the reader instead of moving it back to the mail the first archived.
func TestArchiveTwiceAdvances(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	base := h.clock.Now()
	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "first", "x", at(base, 1)))
	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "second", "x", at(base, 2)))
	h.syncNow(accs[0])
	h.waitMail("two threads", func() bool { return len(h.items()) == 2 })
	h.click("first")
	h.click("first") // the list has the focus again
	h.tt.Key(0, ui.KeyE)
	h.tt.Key(0, ui.KeyE) // the first still listed
	if r := h.app.route; r.ThreadID != 0 || r.MessageID != 0 {
		t.Fatalf("the reader shows %+v, want none", r)
	}
	h.waitMail("both archived", func() bool { return len(h.items()) == 0 })
}

// Delete and forward delete trash the chosen rows, as # does: a selection
// across accounts in 全部收件箱, then the one open.
func TestKeyboardDeleteKeys(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com", "carol@example.com")
	base := h.clock.Now()
	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "first", "x", at(base, 1)))
	h.put(accs[1], "INBOX", coretest.Msg("bob@example.com", "carol@example.com", "second", "x", at(base, 2)))
	h.put(accs[1], "INBOX", coretest.Msg("bob@example.com", "carol@example.com", "third", "x", at(base, 3)))
	h.syncNow(accs[0])
	h.syncNow(accs[1])
	h.click("全部收件箱")
	h.waitMail("three threads", func() bool { return len(h.items()) == 3 })
	h.click("first")
	h.click("first") // the list has the focus again
	h.tt.Key(ui.Cmd, ui.KeyA)
	h.tt.Frame()
	if n := h.app.mail.main.sel.Len(); n != 3 {
		t.Fatalf("%d chosen", n)
	}
	h.tt.Key(0, ui.KeyBackspace)
	h.waitMail("all deleted", func() bool { return len(h.items()) == 0 })
	if n := h.countIn(h.folderOf(accs[0], "trash")) + h.countIn(h.folderOf(accs[1], "trash")); n != 3 {
		t.Fatalf("%d in Trash", n)
	}

	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "fourth", "x", at(base, 4)))
	h.syncNow(accs[0])
	h.waitMail("fourth", func() bool { return len(h.items()) == 1 })
	h.click("fourth")
	h.click("fourth")
	h.tt.Key(0, ui.KeyDelete)
	h.waitMail("fourth deleted", func() bool { return len(h.items()) == 0 })
}

// The row menu offers read or unread, star or unstar, by the row's state,
// as S and U toggle.
func TestRowMenuByState(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "first", "x", at(h.clock.Now(), 1)))
	h.syncNow(accs[0])
	h.waitMail("the thread", func() bool { return len(h.items()) == 1 })
	choose := func(want, not, item string) {
		t.Helper()
		if err := h.tt.RightClick("first"); err != nil {
			t.Fatal(err)
		}
		menu := strings.Join(h.tt.Menu(), "|")
		if !strings.Contains(menu, want) || strings.Contains(menu, not) {
			t.Fatalf("menu %q: want %q, not %q", menu, want, not)
		}
		if err := h.tt.ChooseMenuItem(item); err != nil {
			t.Fatal(err)
		}
		h.tt.Frame()
	}
	choose("标为已读|加星", "标为未读", "标为已读")
	h.waitMail("read", func() bool { return h.items()[0].Unread == 0 })
	choose("标为未读|加星", "取消星标", "加星")
	h.waitMail("starred", func() bool { return h.items()[0].Flagged == 1 })
	choose("取消星标", "加星", "取消星标")
	h.waitMail("unstarred", func() bool { return h.items()[0].Flagged == 0 })
	choose("标为未读", "标为已读", "标为未读")
	h.waitMail("unread", func() bool { return h.items()[0].Unread == 1 })
	// The context menu selected this row; leave it before reopening it to read.
	h.click("已标星")
	h.click("全部收件箱")
	h.click("first") // reads it; the list has the focus
	h.waitMail("read by the reader", func() bool { return h.items()[0].Unread == 0 })
	h.click("first")
	h.tt.Key(0, ui.KeyS)
	h.waitMail("starred by S", func() bool { return h.items()[0].Flagged == 1 })
	h.tt.Key(0, ui.KeyS)
	h.waitMail("unstarred by S", func() bool { return h.items()[0].Flagged == 0 })
	h.tt.Key(0, ui.KeyU)
	h.waitMail("unread by U", func() bool { return h.items()[0].Unread == 1 })
	// Click the star button directly on the row:
	h.click("加星")
	h.waitMail("starred by direct button", func() bool { return h.items()[0].Flagged == 1 })
	h.click("取消星标")
	h.waitMail("unstarred by direct button", func() bool { return h.items()[0].Flagged == 0 })
}

// TestContextMenuMoveRoleOptions verifies that right-clicking mail in any of
// Inbox, Archive, Junk, or Trash displays move options for the other 3 folders,
// never offers the current folder, and executes the move correctly.
func TestContextMenuMoveRoleOptions(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	if err := h.env.IMAP(accs[0].ID).User.Create("Junk", nil); err != nil {
		t.Fatal(err)
	}
	h.syncNow(accs[0])

	base := h.clock.Now()
	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "first", "x", at(base, 1)))
	h.syncNow(accs[0])
	h.waitMail("inbox mail", func() bool { return len(h.items()) == 1 })

	inboxAct := i18n.T("mail.action.inbox")
	archiveAct := i18n.T("mail.action.archive")
	junkAct := i18n.T("mail.action.junk")
	deleteAct := i18n.T("mail.action.delete")

	assertMenu := func(wantHave []string, wantNot []string) {
		t.Helper()
		if err := h.tt.RightClick("first"); err != nil {
			t.Fatal(err)
		}
		menu := h.tt.Menu()
		for _, w := range wantHave {
			if !slices.Contains(menu, w) {
				t.Fatalf("menu %v missing expected item %q", menu, w)
			}
		}
		for _, n := range wantNot {
			if slices.Contains(menu, n) {
				t.Fatalf("menu %v should not contain %q", menu, n)
			}
		}
	}

	// 1. In Inbox: should offer Archive, Junk, Delete; NOT Inbox
	assertMenu([]string{archiveAct, junkAct, deleteAct}, []string{inboxAct})
	if err := h.tt.ChooseMenuItem(archiveAct); err != nil {
		t.Fatal(err)
	}
	h.waitMail("inbox empty after archive", func() bool { return len(h.items()) == 0 })

	// 2. In Archive: navigate to Archive
	h.click(i18n.T("mail.folder.archive"))
	h.waitMail("in archive", func() bool { return len(h.items()) == 1 })
	assertMenu([]string{inboxAct, junkAct, deleteAct}, []string{archiveAct})
	if err := h.tt.ChooseMenuItem(junkAct); err != nil {
		t.Fatal(err)
	}
	h.waitMail("archive empty after junk", func() bool { return len(h.items()) == 0 })

	// 3. In Junk: navigate to Junk
	h.click(i18n.T("mail.folder.junk"))
	h.waitMail("in junk", func() bool { return len(h.items()) == 1 })
	assertMenu([]string{inboxAct, archiveAct, deleteAct}, []string{junkAct})
	if err := h.tt.ChooseMenuItem(deleteAct); err != nil {
		t.Fatal(err)
	}
	h.waitMail("junk empty after delete", func() bool { return len(h.items()) == 0 })

	// 4. In Trash: navigate to Trash
	h.click(i18n.T("mail.folder.trash"))
	h.waitMail("in trash", func() bool { return len(h.items()) == 1 })
	assertMenu([]string{inboxAct, archiveAct, junkAct, deleteAct}, nil)
	// Delete here is permanent: it asks first, and cancelling keeps the mail.
	if err := h.tt.ChooseMenuItem(deleteAct); err != nil {
		t.Fatal(err)
	}
	h.click(i18n.T("common.cancel"))
	h.until("the dialog closed", func() bool { return !h.app.mail.purgeAsk })
	if len(h.items()) != 1 || h.countIn(h.folderOf(accs[0], "trash")) != 1 {
		t.Fatal("cancelling the permanent delete changed the trash")
	}
	assertMenu([]string{inboxAct}, nil)
	if err := h.tt.ChooseMenuItem(inboxAct); err != nil {
		t.Fatal(err)
	}
	h.waitMail("trash empty after move to inbox", func() bool { return len(h.items()) == 0 })

	// 5. Back in Inbox
	h.click(i18n.T("mail.unified.inbox"))
	h.waitMail("back in inbox", func() bool { return len(h.items()) == 1 })
	assertMenu([]string{archiveAct, junkAct, deleteAct}, []string{inboxAct})

	// 6. Delete, then Delete again in Trash and confirm: gone for good.
	if err := h.tt.ChooseMenuItem(deleteAct); err != nil {
		t.Fatal(err)
	}
	h.waitMail("inbox empty after delete", func() bool { return len(h.items()) == 0 })
	h.click(i18n.T("mail.folder.trash"))
	h.waitMail("in trash again", func() bool { return len(h.items()) == 1 })
	assertMenu([]string{deleteAct}, nil)
	if err := h.tt.ChooseMenuItem(deleteAct); err != nil {
		t.Fatal(err)
	}
	h.until("the confirmation", func() bool { return h.app.mail.purgeAsk })
	// Closed, the reader's own Delete does not come before the dialog's.
	h.post(func() { h.navigate(Route{Page: PageMail, View: h.app.route.View}) })
	h.until("the reader closed", func() bool { return h.app.route.ThreadID == 0 && h.app.mail.purgeAsk })
	h.click(i18n.T("mail.purge.confirm"))
	trash := h.folderOf(accs[0], "trash")
	h.waitMail("trash empty at once", func() bool { return h.countIn(trash) == 0 && len(h.items()) == 0 })
	// Its undo window over, the push expunges it and the fetch after it sees it gone.
	h.env.AdvanceClock(core.UndoPurgeWindow)
	h.syncNow(accs[0])
	st, err := h.env.IMAP(accs[0].ID).User.Status("Trash", &imap.StatusOptions{NumMessages: true})
	if err != nil || *st.NumMessages != 0 {
		t.Fatalf("server Trash %+v, %v", st, err)
	}
}

func TestDeletePermanentlyOptimisticAndUndo(t *testing.T) {
	h, accs := mailHarness(t, []coretest.Option{coretest.WithoutAutoSync()}, "alice@example.com")
	base := h.clock.Now()
	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "to be purged", "content", at(base, 1)))
	h.syncNow(accs[0])
	h.waitMail("inbox mail", func() bool { return len(h.items()) == 1 })

	// Move to trash
	if err := h.tt.RightClick("to be purged"); err != nil {
		t.Fatal(err)
	}
	deleteAct := i18n.T("mail.action.delete")
	if err := h.tt.ChooseMenuItem(deleteAct); err != nil {
		t.Fatal(err)
	}
	h.waitMail("inbox empty after delete", func() bool { return len(h.items()) == 0 })
	h.click(i18n.T("mail.folder.trash"))
	h.waitMail("in trash", func() bool { return len(h.items()) == 1 })

	// Delete in trash -> opens purge dialog
	if err := h.tt.RightClick("to be purged"); err != nil {
		t.Fatal(err)
	}
	if err := h.tt.ChooseMenuItem(deleteAct); err != nil {
		t.Fatal(err)
	}
	h.until("the confirmation", func() bool { return h.app.mail.purgeAsk })
	h.post(func() { h.navigate(Route{Page: PageMail, View: h.app.route.View}) })
	h.until("the reader closed", func() bool { return h.app.route.ThreadID == 0 && h.app.mail.purgeAsk })
	h.click(i18n.T("mail.purge.confirm"))

	// Optimistic: message disappears immediately from the list without sync!
	h.waitMail("immediately hidden from trash without syncNow", func() bool {
		return len(h.items()) == 0
	})

	// Click undo on toast
	h.until("undo toast shown", func() bool { return h.tt.HasText(i18n.T("compose.undo")) })
	h.click(i18n.T("compose.undo"))
	h.waitMail("message restored to trash after undo", func() bool {
		return len(h.items()) == 1
	})
}

// A permanent delete closes the reader only when what it shows is deleted.
func TestDeletePermanentlyClosesOnlyItsReader(t *testing.T) {
	h, accs := mailHarness(t, []coretest.Option{coretest.WithoutAutoSync()}, "alice@example.com")
	base := h.clock.Now()
	h.put(accs[0], "Trash", coretest.Msg("bob@example.com", "alice@example.com", "open one", "body", at(base, 1)))
	h.put(accs[0], "Trash", coretest.Msg("carol@example.com", "alice@example.com", "other one", "body", at(base, 2)))
	h.syncNow(accs[0])
	trash := h.folderOf(accs[0], "trash")
	h.post(func() { h.navigate(Route{Page: PageMail, View: core.View{FolderID: trash.ID}}) })
	h.waitMail("the trash", func() bool { return len(h.items()) == 2 })
	h.click("open one")
	h.until("the reader", func() bool { return h.app.route.ThreadID != 0 && len(h.app.mail.reader.threadIDs) == 1 })
	open := h.app.route.ThreadID
	byText := func(s string) []mailItem {
		return slices.DeleteFunc(slices.Clone(h.items()), func(it mailItem) bool { return it.Subject != s })
	}

	h.post(func() { h.app.mail.batch("purge", byText("other one")) }) // the dialog's Delete
	h.waitMail("the other row gone", func() bool { return len(h.items()) == 1 })
	if h.app.route.ThreadID != open {
		t.Fatalf("route %+v: deleting another message closed the reader", h.app.route)
	}
	h.post(func() { h.app.mail.batch("purge", byText("open one")) })
	h.waitMail("the reader closed", func() bool { return h.app.route.ThreadID == 0 && len(h.items()) == 0 })
}

// TestContextMenuReplyForward verifies that right-clicking a single mail item in the list
// offers Reply, Reply all, and Forward, which open compose windows with the appropriate draft modes,
// and that multi-selection hides these single-message compose actions.
func TestContextMenuReplyForward(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	base := h.clock.Now()
	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "first subject", "first body", at(base, 1)))
	h.syncNow(accs[0])
	h.waitMail("inbox mail", func() bool { return len(h.items()) == 1 })

	replyAct := i18n.T("reader.reply")
	replyAllAct := i18n.T("reader.reply_all")
	forwardAct := i18n.T("reader.forward")

	// 1. Right click single email: Reply
	if err := h.tt.RightClick("first subject"); err != nil {
		t.Fatal(err)
	}
	menu := h.tt.Menu()
	for _, act := range []string{replyAct, replyAllAct, forwardAct} {
		if !slices.Contains(menu, act) {
			t.Fatalf("menu %v missing %q", menu, act)
		}
	}
	if err := h.tt.ChooseMenuItem(replyAct); err != nil {
		t.Fatal(err)
	}
	replyID := h.composeOpened(0)
	dReply := h.draft(replyID)
	if dReply.Mode != "reply" || dReply.Subject != "Re: first subject" {
		t.Fatalf("unexpected reply draft: %+v", dReply)
	}

	// 2. Right click single email: Reply All
	if err := h.tt.RightClick("first subject"); err != nil {
		t.Fatal(err)
	}
	if err := h.tt.ChooseMenuItem(replyAllAct); err != nil {
		t.Fatal(err)
	}
	replyAllID := h.composeOpened(replyID)
	dReplyAll := h.draft(replyAllID)
	if dReplyAll.Mode != "reply_all" || dReplyAll.Subject != "Re: first subject" {
		t.Fatalf("unexpected reply all draft: %+v", dReplyAll)
	}

	// 3. Right click single email: Forward
	if err := h.tt.RightClick("first subject"); err != nil {
		t.Fatal(err)
	}
	if err := h.tt.ChooseMenuItem(forwardAct); err != nil {
		t.Fatal(err)
	}
	forwardID := h.composeOpened(replyAllID)
	dForward := h.draft(forwardID)
	if dForward.Mode != "forward" || dForward.Subject != "Fwd: first subject" {
		t.Fatalf("unexpected forward draft: %+v", dForward)
	}

	// 4. Multi-selection: add a second email and select both with Cmd+A
	h.put(accs[0], "INBOX", coretest.Msg("carol@example.com", "alice@example.com", "second subject", "second body", at(base, 2)))
	h.syncNow(accs[0])
	h.waitMail("two items", func() bool { return len(h.items()) == 2 })

	h.click("first subject")
	h.tt.Key(ui.Cmd, ui.KeyA)
	h.tt.Frame()
	if n := h.app.mail.main.sel.Len(); n != 2 {
		t.Fatalf("selection count %d, want 2", n)
	}

	// When multiple are selected, Reply, Reply All, Forward must NOT be offered
	if err := h.tt.RightClick("first subject"); err != nil {
		t.Fatal(err)
	}
	multiMenu := h.tt.Menu()
	for _, act := range []string{replyAct, replyAllAct, forwardAct} {
		if slices.Contains(multiMenu, act) {
			t.Fatalf("multi-selection menu %v should not contain %q", multiMenu, act)
		}
	}

	// 5. In Trash and Junk, Reply, Reply All, Forward must NOT be offered
	if err := h.tt.ChooseMenuItem(i18n.T("mail.action.delete")); err != nil {
		t.Fatal(err)
	}
	h.click(i18n.T("mail.folder.trash"))
	h.waitMail("in trash", func() bool { return len(h.items()) >= 1 })
	if err := h.tt.RightClick("first subject"); err != nil {
		t.Fatal(err)
	}
	trashMenu := h.tt.Menu()
	for _, act := range []string{replyAct, replyAllAct, forwardAct} {
		if slices.Contains(trashMenu, act) {
			t.Fatalf("trash menu %v should not contain %q", trashMenu, act)
		}
	}
}

func TestBatchAcrossAccounts(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com", "carol@example.com", "dave@example.com")
	if err := h.env.IMAP(accs[2].ID).User.Delete("Archive"); err != nil {
		t.Fatal(err)
	}
	base := h.clock.Now()
	for i, acc := range accs {
		h.put(acc, "INBOX", coretest.Msg("bob@example.com", acc.Email, "hello "+acc.Email, "x", at(base, i+1)))
		h.syncNow(acc)
	}
	h.waitMail("three threads", func() bool { return len(h.items()) == 3 })
	h.click("hello alice@example.com")
	h.tt.Key(ui.Cmd, ui.KeyA)
	h.tt.Frame()
	if n := h.app.mail.main.sel.Len(); n != 3 {
		t.Fatalf("%d chosen, want 3", n)
	}
	if err := h.tt.RightClick("hello carol@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := h.tt.ChooseMenuItem("归档"); err != nil {
		t.Fatalf("%v; menu %q", err, h.tt.Menu())
	}
	h.tt.Frame()
	h.until("both archives filled", func() bool {
		return h.countIn(h.folderOf(accs[0], "archive")) == 1 && h.countIn(h.folderOf(accs[1], "archive")) == 1
	})
	h.hoverOn(i18n.T("compose.undo")) // the skip's toast is behind the undo's until the stack opens
	h.until("the skip told", func() bool {
		return slices.ContainsFunc(h.tt.Texts(), func(s string) bool {
			return strings.Contains(s, "dave@example.com") && strings.Contains(s, "归档")
		})
	})
	h.waitMail("dave's left", func() bool { return len(h.items()) == 1 })
}

func TestDraftsListRoute(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	if err := h.env.IMAP(accs[0].ID).User.Create("Drafts", nil); err != nil {
		t.Fatal(err)
	}
	h.syncNow(accs[0])
	ctx := context.Background()
	var keep core.Draft
	for _, subj := range []string{"Draft bye", "Draft hello"} {
		d, err := h.env.Svc.NewDraft(ctx, accs[0].ID, "new", 0)
		if err != nil {
			t.Fatal(err)
		}
		d.Subject, d.To = subj, []string{"bob@example.com"}
		if keep, err = h.env.Svc.SaveDraft(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	h.waitMail("the drafts counted", func() bool { return h.app.mail.draftCount == 2 })
	h.tt.Frame()
	if n := h.countTexts("草稿"); n != 2 {
		t.Fatalf("%d 草稿 entries, want every account's and the account's one: %q", n, h.tt.Texts())
	}
	h.navigate(Route{Page: PageMail, View: core.View{FolderID: h.folderOf(accs[0], "drafts").ID}})
	h.see("Draft hello")
	h.see("bob@example.com")
	if err := h.tt.RightClick("Draft bye"); err != nil {
		t.Fatal(err)
	}
	if err := h.tt.ChooseMenuItem("删除草稿"); err != nil {
		t.Fatalf("%v; menu %q", err, h.tt.Menu())
	}
	h.tt.Frame()
	h.until("the draft deleted", func() bool { return !h.tt.HasText("Draft bye") })
	h.click("Draft hello")
	h.click("继续编辑")
	if id := h.composeOpened(0); id != keep.ID {
		t.Fatalf("opened draft %d, want %d", id, keep.ID)
	}
	h.click("写邮件")
	if id := h.composeOpened(keep.ID); id <= keep.ID {
		t.Fatalf("写邮件 opened draft %d", id)
	}
}

func TestRowUnreadCount(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	base := h.clock.Now()
	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "Plan", "one", coretest.MessageID("a@x"), at(base, 3)))
	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "Re: Plan", "two", coretest.MessageID("b@x"), coretest.InReplyTo("a@x"), at(base, 2)))
	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "Re: Plan", "three", coretest.MessageID("c@x"), coretest.InReplyTo("b@x"), at(base, 1)))
	h.syncNow(accs[0])
	h.waitMail("one thread", func() bool { return len(h.items()) == 1 })
	th, err := h.env.Svc.GetThread(context.Background(), h.items()[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.env.Svc.SetFlags(context.Background(), []int64{th.Messages[0].ID}, []string{`\Seen`}, nil); err != nil {
		t.Fatal(err)
	}
	h.waitMail("two unread of three", func() bool { return h.items()[0].Unread == 2 })
	h.until("the dot labeled 2 unread", func() bool { _, ok := h.tt.Find("2 未读"); return ok })
	if n := h.items()[0].Count; n != 3 {
		t.Fatalf("the row holds %d messages, want 3", n)
	}
	// The row shows the thread's size, found by its label: a bare see("3") would match the sidebar's unread count.
	h.until("the count labeled 3 messages", func() bool { _, ok := h.tt.Find(i18n.Tf("reader.thread_count", 3)); return ok })
}

// A single message has no count: only a conversation shows its size.
func TestRowNoCountForOneMessage(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "Plan", "one", coretest.MessageID("a@x")))
	h.syncNow(accs[0])
	h.waitMail("one row", func() bool { return len(h.items()) == 1 })
	h.see("one")
	if _, ok := h.tt.Find(i18n.Tf("reader.thread_count", 1)); ok {
		t.Fatal("a lone message shows a count")
	}
}

func TestMailListSecurityIcons(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	acc := accs[0]
	// Deliver spoofed email claiming to be PayPal but sent from gmail.com
	h.deliverOne(acc, coretest.Msg("\"PayPal Support\" <phisher@gmail.com>", acc.Email, "Urgent Notice", "Verify your account"))
	h.waitMail("one thread", func() bool { return len(h.items()) == 1 })
	if got := h.items()[0].Security.Status; got != gomail.SecurityWarning {
		t.Fatalf("item security status = %v, want SecurityWarning", got)
	}
	if got := h.items()[0].Security.WarningKind; got != gomail.WarnDisplaySpoof {
		t.Fatalf("item warning kind = %v, want WarnDisplaySpoof", got)
	}
}

func TestThreadItemSender(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	acc := accs[0]
	h.deliverOne(acc, coretest.Msg("Spammer <spammer@example.com>", acc.Email, "Spam Title", "Buy now"))
	h.waitMail("one thread", func() bool { return len(h.items()) == 1 })
	item := h.items()[0]
	if !item.Thread {
		t.Fatal("expected item to be a thread")
	}
	if item.Msg.From != "Spammer <spammer@example.com>" {
		t.Fatalf("expected item.Msg.From to be %q, got %q", "Spammer <spammer@example.com>", item.Msg.From)
	}
}

func TestThreadMenuBlocksCorrespondentAfterOwnReply(t *testing.T) {
	h, accs := mailHarness(t, []coretest.Option{coretest.WithoutAutoSync()}, "alice@example.com")
	acc := accs[0]
	h.put(acc, "INBOX", coretest.Msg("bob@example.com", acc.Email, "Plan", "question",
		coretest.MessageID("a@x"), at(h.clock.Now(), 1)))
	h.put(acc, "Sent", coretest.Msg(acc.Email, "bob@example.com", "Re: Plan", "answer",
		coretest.InReplyTo("a@x"), at(h.clock.Now(), 2)))
	h.syncNow(acc)
	h.waitMail("one conversation", func() bool { return len(h.items()) == 1 && h.tt.HasText("Plan") })
	if err := h.tt.RightClick("Plan"); err != nil {
		t.Fatal(err)
	}
	if err := h.tt.ChooseMenuItem(i18n.T("reader.block_sender")); err != nil {
		t.Fatal(err)
	}
	h.until("correspondent blocked", func() bool { return slices.Contains(h.app.blocked, "bob@example.com") })
	if slices.Contains(h.app.blocked, acc.Email) {
		t.Fatal("blocked the user's account")
	}
}

func TestMessageMenuDoesNotBlockOwnAddress(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	acc := accs[0]
	st, err := h.env.Svc.GetSettings(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	st.ThreadView = false
	if _, err := h.env.Svc.SetSettings(t.Context(), st); err != nil {
		t.Fatal(err)
	}
	h.deliverOne(acc, coretest.Msg(acc.Email, acc.Email, "Note to self", "note"))
	h.waitMail("one message", func() bool { return len(h.items()) == 1 && !h.app.mail.threads })
	if err := h.tt.RightClick("Note to self"); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(h.tt.Menu(), i18n.T("reader.block_sender")) {
		t.Fatal("offered to block the user's account")
	}
}

// Mail From one of the user's 发件身份 is the user's too: no Block sender.
func TestMessageMenuDoesNotBlockIdentity(t *testing.T) {
	var acc core.Account
	h := newHarnessWith(t, nil, func(e *coretest.Env) { // the identity before the App loads
		acc = e.AddAccount(t, "alice@example.com")
		if err := e.Svc.SyncNow(context.Background(), acc.ID); err != nil {
			t.Fatal(err)
		}
		st, err := e.Svc.GetSettings(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		st.ThreadView = false
		if _, err := e.Svc.SetSettings(context.Background(), st); err != nil {
			t.Fatal(err)
		}
		if _, err := e.Svc.AddIdentity(context.Background(), acc.ID, core.IdentityInput{Name: "Team", Email: "team@example.com"}); err != nil {
			t.Fatal(err)
		}
	})
	h.deliverOne(acc, coretest.Msg("Team <team@example.com>", acc.Email, "From the team", "note"))
	h.waitMail("one message", func() bool { return len(h.items()) == 1 && !h.app.mail.threads })
	if err := h.tt.RightClick("From the team"); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(h.tt.Menu(), i18n.T("reader.block_sender")) {
		t.Fatal("offered to block the user's identity")
	}
}

func TestSearchDropsStaleResults(t *testing.T) {
	h, accs := mailHarness(t, []coretest.Option{coretest.WithoutAutoSync()}, "alice@example.com")
	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "Invoice March", "pay"))
	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "Lunch Plans", "eat"))
	h.syncNow(accs[0])
	h.waitMail("two threads", func() bool {
		return len(h.items()) == 2 && h.app.accountsGen == h.app.loads.Gen() && !h.app.mail.list.loading
	})
	h.settle() // nothing else is posted from here on
	p := h.app.mail
	openListSearch(h)
	h.tt.Frame()
	p.query = "Invoice"
	p.runSearch() // A
	h.queued("search A's answer", 1)
	p.query = "Lunch"
	p.runSearch() // B
	h.queued("search B's answer", 2)
	h.mu.Lock()
	slices.Reverse(h.queue) // B answers first, A late
	h.mu.Unlock()
	h.drain()
	h.tt.Frame()
	// The local API can post an event of its own meanwhile, which queued
	// counted in place of B's answer: then B lands after the reversal.
	h.until("search B's answer", func() bool { return p.searched })
	if !p.searched || len(p.results) != 1 || p.results[0].Subject != "Lunch Plans" {
		t.Fatalf("searched %v, results %+v", p.searched, p.results)
	}
	// A late answer after leaving the search, reopened before it lands.
	p.query = "Invoice"
	p.runSearch()
	h.queued("the late answer", 1)
	h.tt.Key(0, ui.KeyEscape)
	if p.searchOpen {
		t.Fatal("Escape did not leave the search")
	}
	p.searchOpen = true
	h.drain()
	h.tt.Frame()
	if p.searched || p.results != nil {
		t.Fatalf("a late answer showed: %+v", p.results)
	}
}

func TestSelectionKeepsToMode(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	base := h.clock.Now()
	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "note alpha", "x", at(base, 1)))
	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "note beta", "x", at(base, 2)))
	h.syncNow(accs[0])
	h.waitMail("two threads", func() bool { return len(h.items()) == 2 })
	p := h.app.mail
	h.click("note alpha")
	h.tt.Key(ui.Cmd, ui.KeyA)
	h.tt.Frame()
	if p.main.sel.Len() != 2 {
		t.Fatalf("%d chosen", p.main.sel.Len())
	}
	threads, msgs := map[int64]bool{}, map[int64]bool{}
	for _, it := range h.items() {
		threads[it.ID] = true
		th, err := h.env.Svc.GetThread(context.Background(), it.ID)
		if err != nil {
			t.Fatal(err)
		}
		msgs[th.Messages[0].ID] = true
	}
	overlap := false
	for id := range msgs {
		overlap = overlap || threads[id]
	}
	if !overlap {
		t.Fatalf("fixture: thread IDs %v and message IDs %v do not overlap", threads, msgs)
	}
	openListSearch(h)
	h.typeText("note")
	h.tt.Key(0, ui.KeyEnter)
	h.until("both found", func() bool { return p.searched && len(p.results) == 2 })
	// only the mail open stays chosen, by its own key, not the thread list's
	if got := p.chosen(p.shown()); len(got) != 1 || got[0].Subject != "note alpha" {
		t.Fatalf("search results chosen by the thread list's choice: %+v", got)
	}
	h.tt.Key(0, ui.KeyEscape)
	h.tt.Frame()
	if p.main.sel.Len() != 2 || len(p.chosen(p.shown())) != 2 {
		t.Fatalf("the thread list lost its choice: %d", p.main.sel.Len())
	}
}

func TestBatchWritesInOrder(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "toggle me", "x"))
	h.syncNow(accs[0])
	h.waitMail("one thread", func() bool { return len(h.items()) == 1 })
	p := h.app.mail
	exec := p.exec
	entered, release := make(chan struct{}), make(chan struct{})
	var calls, done atomic.Int32
	p.exec = func(ctx context.Context, op string, ids []int64, from, folder int64) (core.ArchiveUndo, error) {
		if calls.Add(1) == 1 {
			close(entered)
			<-release
		}
		defer done.Add(1)
		return exec(ctx, op, ids, from, folder)
	}
	rows := h.items()
	p.batch("read", rows)
	h.until("the first write blocked", func() bool {
		select {
		case <-entered:
			return true
		default:
			return false
		}
	})
	p.batch("unread", rows)
	wait := time.Now().Add(200 * time.Millisecond)
	h.until("the second write's chance to overtake", func() bool { return time.Now().After(wait) })
	close(release)
	h.until("both written", func() bool { return done.Load() == 2 })
	th, err := h.env.Svc.GetThread(context.Background(), rows[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(th.Messages[0].Flags, `\Seen`) {
		t.Fatalf("read after read then unread: %v", th.Messages[0].Flags)
	}
}

func TestLocalDraftsEntry(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com") // the fake server has no Drafts folder
	d, err := h.env.Svc.NewDraft(context.Background(), accs[0].ID, "new", 0)
	if err != nil {
		t.Fatal(err)
	}
	d.Subject = "local only"
	if _, err := h.env.Svc.SaveDraft(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	h.click("草稿")
	h.see("local only")
	h.click("local only")
	h.click("继续编辑")
	if id := h.composeOpened(0); id != d.ID {
		t.Fatalf("opened draft %d, want %d", id, d.ID)
	}
}

func TestAccountFoldPersists(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com", "carol@example.com")
	h.tt.SetPreferences(ui.Preferences{ReduceMotion: true}) // the fold opens and closes at once
	count := func() int { return h.countTexts("已发送") }
	h.waitMail("the first account's folders", func() bool { return count() == 1 })
	if *h.app.mail.accountOpen(accs[1].ID) {
		t.Fatal("the second account starts unfolded")
	}
	aliceFolders := "alice@example.com · " + i18n.T("mail.other_folders")
	h.click(aliceFolders)
	if n := count(); n != 0 || *h.app.mail.accountOpen(accs[0].ID) {
		t.Fatalf("%d 已发送 folders after folding alice, want 0", n)
	}
	h.navigate(Route{Page: PageSettings})
	h.tt.Frame()
	h.navigate(Route{Page: PageMail})
	h.tt.Frame()
	h.tt.Frame()
	if n := count(); n != 0 || *h.app.mail.accountOpen(accs[0].ID) {
		t.Fatalf("%d 已发送 folders back on the mail page, want alice's still folded", n)
	}
	h.click(aliceFolders)
	if n := count(); n != 1 {
		t.Fatalf("%d 已发送 folders after unfolding alice, want 1", n)
	}
}

// An empty folder, synced, has nothing older: no error row, and it is done.
func TestLoadOlderEmptyFolder(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	h.syncNow(accs[0])
	f := h.folderOf(accs[0], "trash")
	h.post(func() { h.navigate(Route{Page: PageMail, View: core.View{FolderID: f.ID}}) })
	h.until("the folder's end", func() bool { return h.app.mail.older.done[f.ID] || h.app.mail.older.err != nil })
	if err := h.app.mail.older.err; err != nil {
		t.Fatalf("older error %v in an empty folder", err)
	}
	h.advance(refreshEvery)
	if slices.ContainsFunc(h.tt.Texts(), func(s string) bool { return strings.HasPrefix(s, "没能加载") }) {
		t.Fatalf("an error row: %q", h.tt.Texts())
	}
}

// Leaving the Mail page cancels a fetch of older mail under way.
func TestLoadOlderCancelledLeavingMail(t *testing.T) {
	h, _ := mailHarness(t, nil, "alice@example.com")
	cancelled := false
	h.post(func() {
		o := &h.app.mail.older
		o.read.loading, o.read.cancel = true, func() { cancelled = true }
		live.Bump()
		h.navigate(Route{Page: PageSettings, Settings: "general"})
	})
	h.drain()
	if !cancelled || h.app.mail.older.read.loading {
		t.Fatalf("still fetching after leaving: cancelled %v, %+v", cancelled, h.app.mail.older)
	}
}

// A folder list at its local end fetches older mail past the sync range, with
// an inline error and 重试, and stops once the server has nothing older.
func TestLoadOlderInFolder(t *testing.T) {
	// Keep background sync from importing mail while the limited-range fixture is seeded.
	h, accs := mailHarness(t, []coretest.Option{coretest.WithoutAutoSync()}, "alice@example.com")
	acc := accs[0]
	r := core.SyncRange{Limit: 1}
	if _, err := h.env.Svc.UpdateAccount(context.Background(), acc.ID, core.AccountPatch{Sync: &r}); err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		h.put(acc, "Archive", coretest.Msg("bob@example.com", "alice@example.com", fmt.Sprintf("Old %d", i), "x"))
	}
	h.syncNow(acc)
	f := h.folderOf(acc, "archive")
	h.env.IMAP(acc.ID).SetPassword("x")
	h.post(func() { h.navigate(Route{Page: PageMail, View: core.View{FolderID: f.ID}}) })
	h.waitMail("the inline error", func() bool {
		return slices.ContainsFunc(h.tt.Texts(), func(s string) bool { return strings.HasPrefix(s, "没能加载更早的邮件") })
	})
	if len(h.items()) != 1 {
		t.Fatalf("items %d", len(h.items()))
	}
	h.env.IMAP(acc.ID).SetPassword("secret")
	h.click("重试")
	h.waitMail("the older mail", func() bool { return len(h.items()) == 3 })
	h.until("the folder's end", func() bool { return h.app.mail.older.done[f.ID] && !h.app.mail.older.read.loading })
	h.advance(refreshEvery)
	if h.tt.HasText("正在加载更早的邮件…") || slices.ContainsFunc(h.tt.Texts(), func(s string) bool { return strings.HasPrefix(s, "没能加载") }) {
		t.Fatalf("a row after the end: %q", h.tt.Texts())
	}

	// Another view drops a fetch under way; the unified inbox never fetches.
	h.post(func() { h.navigate(Route{Page: PageMail, View: core.View{Unified: "inbox"}}) })
	h.advance(refreshEvery)
	if h.app.mail.older.read.loading || h.app.mail.olderFolder() != 0 {
		t.Fatalf("unified inbox fetches: %+v", h.app.mail.older)
	}
}

// An empty folder fetching older mail is loading: placeholder rows, not
// 没有邮件 above the older-mail spinner.
func TestEmptyFolderLoadingOlder(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	h.syncNow(accs[0])
	f := h.folderOf(accs[0], "trash")
	h.post(func() { h.navigate(Route{Page: PageMail, View: core.View{FolderID: f.ID}}) })
	h.until("the folder", func() bool { return h.app.mail.view.FolderID == f.ID && !h.app.mail.list.loading })
	// its own fetch of older mail over first, or its end would take back the loading set below
	h.until("its fetch over", func() bool {
		o := &h.app.mail.older
		return !o.read.loading && (o.done[f.ID] || o.err != nil || o.notYet == f.ID)
	})
	h.post(func() { h.app.mail.list.loading = true })
	h.advance(refreshEvery)
	h.see(i18n.T("mail.empty")) // a background refresh keeps the settled empty state
	syncingTitle := i18n.T("shell.sync.syncing")
	countText := func(want string) int {
		n := 0
		for _, s := range h.tt.Texts() {
			if s == want {
				n++
			}
		}
		return n
	}
	h.post(func() {
		h.app.mail.list.loading = false
		h.app.syncing[accs[0].ID] = true
	})
	h.advance(refreshEvery)
	h.see(i18n.T("mail.empty")) // an already-synced empty folder stays empty during background sync
	bgSyncCount := countText(syncingTitle)
	h.post(func() {
		delete(h.app.syncedAtBy, accs[0].ID)
		h.app.mail.older.read.loading = true
	})
	h.advance(refreshEvery)
	for _, s := range h.tt.Texts() {
		if s == "没有邮件" || strings.HasPrefix(s, "正在加载更早") {
			t.Fatalf("%q while the empty folder loads: %q", s, h.tt.Texts())
		}
	}
	if got := countText(syncingTitle); got != bgSyncCount {
		t.Fatalf("empty folder showed syncing (%d vs %d) while loading older mail: %q", got, bgSyncCount, h.tt.Texts())
	}
	h.post(func() {
		h.app.mail.older.read.loading = false
	})
	h.advance(refreshEvery)
	if h.tt.HasText(i18n.T("mail.empty")) {
		t.Fatalf("expected syncing empty state before initial sync completes: %q", h.tt.Texts())
	}
	if got := countText(syncingTitle); got != bgSyncCount+1 {
		t.Fatalf("expected list syncing state (%d vs %d): %q", got, bgSyncCount+1, h.tt.Texts())
	}
}

func TestUnifiedInboxInitialSyncing(t *testing.T) {
	h, accs := mailHarness(t, []coretest.Option{coretest.WithoutAutoSync()}, "alice@example.com")
	h.post(func() { h.navigate(Route{Page: PageMail, View: core.View{Unified: "inbox"}}) })
	h.until("unified inbox loaded", func() bool {
		return h.app.mail.view == core.View{Unified: "inbox"} && !h.app.mail.list.loading && h.app.mail.listLanded
	})
	syncingTitle := i18n.T("shell.sync.syncing")
	countText := func(want string) int {
		n := 0
		for _, s := range h.tt.Texts() {
			if s == want {
				n++
			}
		}
		return n
	}
	h.post(func() {
		h.app.syncing[accs[0].ID] = true
		h.app.syncedAtBy[accs[0].ID] = h.clock.Now()
	})
	h.advance(refreshEvery)
	h.see(i18n.T("mail.empty")) // already synced: stays empty during background sync
	bgSyncCount := countText(syncingTitle)
	h.post(func() {
		delete(h.app.syncedAtBy, accs[0].ID)
	})
	h.advance(refreshEvery)
	if h.tt.HasText(i18n.T("mail.empty")) {
		t.Fatalf("expected unified inbox syncing state before initial sync completes: %q", h.tt.Texts())
	}
	if got := countText(syncingTitle); got != bgSyncCount+1 {
		t.Fatalf("expected unified inbox list syncing state (%d vs %d): %q", got, bgSyncCount+1, h.tt.Texts())
	}
}

// List row avatars align to the same 16 px left visual axis as the list header
// ("今天"), with the unread dot pinned as a badge on the avatar's top-left corner
// without shifting the avatar or text when marked read.
func TestMailListAvatarAlignsWithHeader(t *testing.T) {
	h, accs := mailHarness(t, []coretest.Option{coretest.WithoutAutoSync()}, "alice@example.com")
	base := h.clock.Now()
	h.put(accs[0], "INBOX", coretest.Msg("Kraken <support@kraken.com>", "alice@example.com", "Ready to trade", "verify identity", at(base, 1)))
	h.syncNow(accs[0])
	h.waitMail("inbox mail", func() bool { return len(h.items()) == 1 })
	h.tt.Frame()

	today, ok := h.tt.Find(i18n.T("mail.group.today"))
	if !ok {
		t.Fatalf("missing group heading: %q", h.tt.Texts())
	}
	who, ok := h.tt.Find("Kraken")
	if !ok {
		t.Fatalf("missing sender row: %q", h.tt.Texts())
	}
	label := i18n.Tf("mail.row.unread", 1)
	dot, ok := h.tt.Find(label)
	if !ok {
		t.Fatalf("missing unread dot: %q", h.tt.Texts())
	}
	// Avatar (32 px) + gap (10 px) sits directly to the left of the sender column.
	avatarX := who.X - 42
	if math.Abs(float64(avatarX-today.X)) > 1 {
		t.Fatalf("avatar left X = %.1f, group heading X = %.1f (who.X=%.1f): want aligned to 16 px axis", avatarX, today.X, who.X)
	}
	// Unread badge (12 px outer with 2 px ring) pins at (-5, -5) relative to avatar corner.
	if math.Abs(float64(dot.X-(avatarX-5))) > 1 {
		t.Fatalf("unread dot X = %.1f, want %.1f (corner badge on avatar at %.1f)", dot.X, avatarX-5, avatarX)
	}
	center := dot.Center()
	if px := h.tt.Image().RGBAAt(int(center.X), int(center.Y)); px.B <= px.R || px.B <= px.G {
		t.Fatalf("unread dot not visible: %v", px)
	}
	th, err := h.env.Svc.GetThread(t.Context(), h.items()[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.env.Svc.SetFlags(t.Context(), []int64{th.Messages[0].ID}, []string{`\Seen`}, nil); err != nil {
		t.Fatal(err)
	}
	h.waitMail("read without shifting sender", func() bool {
		_, marked := h.tt.Find(label)
		read, found := h.tt.Find("Kraken")
		return !marked && found && read.X == who.X && read.Y == who.Y
	})
}

// rightClickBelow right-clicks the list's own space, a row's height under the
// last of two rows shown, first and last.
func (h *harness) rightClickBelow(first, last string) {
	h.t.Helper()
	a, ok := h.tt.Find(first)
	if !ok {
		h.t.Fatalf("%q shows: %q", first, h.tt.Texts())
	}
	b, ok := h.tt.Find(last)
	if !ok {
		h.t.Fatalf("%q shows: %q", last, h.tt.Texts())
	}
	h.tt.RightClickAt(ui.Point{X: a.X + 20, Y: b.Y + (b.Y - a.Y) + 10})
}

// TestContextMenuBlankListMarkAllRead verifies that a right-click on the
// list's own space, past its rows, and on the day's heading above them, offers
// 全部已读 for the view shown: enabled while the view counts unread mail,
// disabled once it has none.
func TestContextMenuBlankListMarkAllRead(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	base := h.clock.Now()
	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "first", "body", at(base, 1)))
	h.put(accs[0], "INBOX", coretest.Msg("charlie@example.com", "alice@example.com", "second", "body", at(base, 2)))
	h.syncNow(accs[0])
	h.waitMail("two unread mails", func() bool { return len(h.items()) == 2 && h.app.mail.inboxUnread() == 2 })

	markRead := i18n.T("mail.mark_all_read")
	blank := func() { t.Helper(); h.rightClickBelow("first", "second") }

	blank()
	if menu := h.tt.Menu(); !slices.Contains(menu, markRead) {
		t.Fatalf("menu %v has no %q", menu, markRead)
	}
	if err := h.tt.ChooseMenuItem(markRead); err != nil {
		t.Fatal(err)
	}
	h.until("all marked read", func() bool { return h.app.mail.inboxUnread() == 0 })

	// Nothing unread: the item stays, disabled.
	blank()
	if err := h.tt.ChooseMenuItem(markRead); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("choosing with nothing unread: %v", err)
	}

	// The heading above the rows takes it too: 今天 in the inbox.
	byText := func(s string) []mailItem {
		return slices.DeleteFunc(slices.Clone(h.items()), func(it mailItem) bool { return it.Subject != s })
	}
	h.post(func() { h.app.mail.batch("toggle_read", byText("first")) })
	h.waitMail("unread again", func() bool { return h.app.mail.inboxUnread() == 1 })
	if err := h.tt.RightClick(i18n.T("mail.group.today")); err != nil {
		t.Fatal(err)
	}
	if menu := h.tt.Menu(); !slices.Contains(menu, markRead) {
		t.Fatalf("heading menu %v has no %q", menu, markRead)
	}
	if err := h.tt.ChooseMenuItem(markRead); err != nil {
		t.Fatal(err)
	}
	h.until("all marked read from the heading", func() bool { return h.app.mail.inboxUnread() == 0 })
}

// The date headings inside the list take the list's menu, and on Windows and
// Linux the heading above the rows has it too.
func TestContextMenuHeadingsMarkAllRead(t *testing.T) {
	for _, system := range []string{"darwin", "linux"} {
		t.Run(system, func(t *testing.T) {
			old := goos
			goos = system
			t.Cleanup(func() { goos = old })
			h, accs := mailHarness(t, nil, "alice@example.com")
			base := h.clock.Now()
			h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "today's", "body", at(base, 1)))
			h.put(accs[0], "INBOX", coretest.Msg("carol@example.com", "alice@example.com", "yesterday's", "body", at(base, 24)))
			h.syncNow(accs[0])
			h.waitMail("two unread mails", func() bool { return len(h.items()) == 2 && h.app.mail.inboxUnread() == 2 })
			markRead := i18n.T("mail.mark_all_read")

			for _, heading := range []string{i18n.T("mail.group.today"), i18n.T("mail.group.yesterday")} {
				if err := h.tt.RightClick(heading); err != nil {
					t.Fatal(err)
				}
				if menu := h.tt.Menu(); !slices.Contains(menu, markRead) {
					t.Fatalf("%s's menu %v has no %q", heading, menu, markRead)
				}
			}
			if err := h.tt.ChooseMenuItem(markRead); err != nil {
				t.Fatal(err)
			}
			h.until("all marked read from the heading", func() bool { return h.app.mail.inboxUnread() == 0 })
		})
	}
}

// Search results, sent mail and trash are no view to mark read: their list's
// own space offers no 全部已读.
func TestContextMenuBlankListNoMarkAllRead(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	base := h.clock.Now()
	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "invoice one", "body", at(base, 1)))
	h.put(accs[0], "INBOX", coretest.Msg("carol@example.com", "alice@example.com", "invoice two", "body", at(base, 2)))
	h.put(accs[0], "Sent", coretest.Msg("alice@example.com", "bob@example.com", "sent one", "body", at(base, 1)))
	h.put(accs[0], "Sent", coretest.Msg("alice@example.com", "carol@example.com", "sent two", "body", at(base, 2)))
	h.put(accs[0], "Trash", coretest.Msg("dave@example.com", "alice@example.com", "trashed one", "body", at(base, 1)))
	h.put(accs[0], "Trash", coretest.Msg("erin@example.com", "alice@example.com", "trashed two", "body", at(base, 2)))
	h.syncNow(accs[0])
	h.waitMail("two unread mails", func() bool { return len(h.items()) == 2 && h.app.mail.inboxUnread() == 2 })
	markRead := i18n.T("mail.mark_all_read")

	p := h.app.mail
	h.post(func() {
		p.searchOpen, p.query = true, "invoice"
		p.runSearch()
	})
	h.until("two results", func() bool { h.tt.Frame(); return p.searched && len(p.results) == 2 })
	h.rightClickBelow("invoice one", "invoice two")
	if menu := h.tt.Menu(); slices.Contains(menu, markRead) {
		t.Fatalf("search results' menu %v has %q", menu, markRead)
	}
	h.post(p.closeSearch)

	sent := h.folderOf(accs[0], "sent")
	h.post(func() { h.navigate(Route{Page: PageMail, View: core.View{FolderID: sent.ID}}) })
	h.waitMail("sent mail", func() bool { return len(h.items()) == 2 && h.tt.HasText("sent two") })
	h.rightClickBelow("sent one", "sent two")
	if menu := h.tt.Menu(); slices.Contains(menu, markRead) {
		t.Fatalf("sent folder's menu %v has %q", menu, markRead)
	}

	trash := h.folderOf(accs[0], "trash")
	h.post(func() { h.navigate(Route{Page: PageMail, View: core.View{FolderID: trash.ID}}) })
	h.waitMail("trashed mail", func() bool { return len(h.items()) == 2 && h.tt.HasText("trashed two") })
	h.rightClickBelow("trashed one", "trashed two")
	if menu := h.tt.Menu(); slices.Contains(menu, markRead) {
		t.Fatalf("trash's menu %v has %q", menu, markRead)
	}
}

func TestMailListStaysAtTopOnNewMail(t *testing.T) {
	h, accs := mailHarness(t, []coretest.Option{coretest.WithoutAutoSync()}, "alice@example.com")
	base := h.clock.Now()
	for i := range 30 {
		h.put(accs[0], "INBOX", coretest.Msg(
			"bob@example.com", "alice@example.com",
			fmt.Sprintf("msg %03d", i), "body",
			coretest.Date(base.Add(-time.Duration(i+10)*time.Minute)),
		))
	}
	h.syncNow(accs[0])
	h.waitMail("30 messages", func() bool { return len(h.items()) == 30 && h.tt.HasText("msg 000") })

	// Select the current top email so we also verify selection stays with it.
	h.click("msg 000")
	chosen := h.items()[0]
	if h.app.route.ThreadID != chosen.ID {
		t.Fatalf("route %+v, want thread %d", h.app.route, chosen.ID)
	}
	if y := h.app.mail.main.scroll.Y(); y != 0 {
		t.Fatalf("initial scroll.Y = %v, want 0", y)
	}
	msg0Before, ok := h.tt.Find("msg 000")
	if !ok {
		t.Fatal("msg 000 not visible before arrival")
	}

	// While scrolled to the very top, a new email should become the first visible
	// row and push msg 000 down without changing the user's selection.
	h.put(accs[0], "INBOX", coretest.Msg(
		"dan@example.com", "alice@example.com",
		"Fresh arrival", "new mail",
		coretest.Date(base.Add(-5*time.Minute)),
	))
	h.syncNow(accs[0])
	h.waitMail("fresh arrival at top", func() bool { return len(h.items()) == 31 && h.items()[0].Subject == "Fresh arrival" })
	h.tt.Frame()

	if y := h.app.mail.main.scroll.Y(); y > 0.5 {
		t.Fatalf("after arrival at top: scroll.Y = %v, want 0", y)
	}
	if first, _ := h.app.mail.main.list.Visible(); first != 0 {
		t.Fatalf("after arrival at top: first visible = %d, want 0", first)
	}
	freshRect, ok := h.tt.Find("Fresh arrival")
	if !ok {
		t.Fatal("Fresh arrival should be visible at the top")
	}
	msg0After, ok := h.tt.Find("msg 000")
	if !ok {
		t.Fatal("msg 000 should remain visible below Fresh arrival")
	}
	if freshRect.Y >= msg0After.Y || msg0After.Y <= msg0Before.Y {
		t.Fatalf("expected Fresh arrival (Y=%v) above pushed-down msg 000 (Y=%v, was %v)", freshRect.Y, msg0After.Y, msg0Before.Y)
	}
	if h.app.route.ThreadID != chosen.ID || !h.app.mail.main.sel.Has(chosen.key()) || h.app.mail.main.sel.Len() != 1 {
		t.Fatalf("selection moved: route %+v, sel %d", h.app.route, h.app.mail.main.sel.Len())
	}

	// Scroll down slightly (not even a full row): new mail must stay out of frame
	// above and leave the current viewport anchored.
	h.tt.Wheel(ui.Point{X: freshRect.X + freshRect.W/2, Y: freshRect.Y + freshRect.H/2}, 0, 20, false, 0)
	// The glide runs on the frame clock, not the App's: stepping h.advance moved
	// it 1/60s a step, and those full-frame steps passed 10s under -race.
	h.tt.Advance(time.Second)
	if y := h.app.mail.main.scroll.Y(); y < 19.9 {
		t.Fatalf("after the wheel glide: scroll.Y = %v, want 20", y)
	}
	scrolledY := h.app.mail.main.scroll.Y()
	freshScrolled, ok := h.tt.Find("Fresh arrival")
	if !ok {
		t.Fatal("Fresh arrival should still be partially visible after small scroll")
	}

	h.put(accs[0], "INBOX", coretest.Msg(
		"erin@example.com", "alice@example.com",
		"Second arrival", "another mail",
		coretest.Date(base.Add(-2*time.Minute)),
	))
	h.syncNow(accs[0])
	h.waitMail("second arrival while scrolled", func() bool { return len(h.items()) == 32 && h.items()[0].Subject == "Second arrival" })
	h.tt.Frame()

	if y := h.app.mail.main.scroll.Y(); y <= scrolledY+10 {
		t.Fatalf("expected scroll.Y to grow past %v to keep anchor, got %v", scrolledY, y)
	}
	freshStill, ok := h.tt.Find("Fresh arrival")
	if !ok {
		t.Fatal("Fresh arrival should stay anchored in view")
	}
	if diff := freshStill.Y - freshScrolled.Y; diff < -1 || diff > 1 {
		t.Fatalf("Fresh arrival shifted from Y=%v to Y=%v while scrolled", freshScrolled.Y, freshStill.Y)
	}

	// Scroll back to the very top: the next arrival should again appear at row 0.
	h.app.mail.main.list.ScrollTo(0, style.Start)
	h.until("back at top", func() bool {
		h.tt.Frame()
		return h.app.mail.main.scroll.Y() <= 0.5
	})
	h.put(accs[0], "INBOX", coretest.Msg(
		"frank@example.com", "alice@example.com",
		"Third arrival", "newest mail",
		coretest.Date(base),
	))
	h.syncNow(accs[0])
	h.waitMail("third arrival at top", func() bool { return len(h.items()) == 33 && h.items()[0].Subject == "Third arrival" })
	h.tt.Frame()

	if y := h.app.mail.main.scroll.Y(); y > 0.5 {
		t.Fatalf("after returning to top: scroll.Y = %v, want 0", y)
	}
	if first, _ := h.app.mail.main.list.Visible(); first != 0 {
		t.Fatalf("after returning to top: first visible = %d, want 0", first)
	}
	thirdRect, ok := h.tt.Find("Third arrival")
	if !ok {
		t.Fatal("Third arrival should be visible at the top")
	}
	secondRect, ok := h.tt.Find("Second arrival")
	if !ok {
		t.Fatal("Second arrival should be visible below Third arrival")
	}
	if thirdRect.Y >= secondRect.Y {
		t.Fatalf("expected Third arrival (Y=%v) above Second arrival (Y=%v)", thirdRect.Y, secondRect.Y)
	}
}

func TestMailListStayAtTopAcrossDateGroupAndSettings(t *testing.T) {
	h, accs := mailHarness(t, []coretest.Option{coretest.WithoutAutoSync()}, "alice@example.com")
	base := h.clock.Now()
	yesterday := base.Add(-24 * time.Hour)
	for i := range 25 {
		h.put(accs[0], "INBOX", coretest.Msg(
			"bob@example.com", "alice@example.com",
			fmt.Sprintf("old %02d", i), "body",
			coretest.Date(yesterday.Add(-time.Duration(i)*time.Minute)),
		))
	}
	h.syncNow(accs[0])
	h.waitMail("25 yesterday messages", func() bool { return len(h.items()) == 25 && h.tt.HasText("old 00") })

	// Leave Mail for Settings while at top, receive a Today message, then return.
	h.openSettings("general")
	h.put(accs[0], "INBOX", coretest.Msg(
		"dan@example.com", "alice@example.com",
		"Today arrival", "body",
		coretest.Date(base.Add(-2*time.Minute)),
	))
	h.syncNow(accs[0])
	h.post(func() { h.navigate(Route{Page: PageMail, View: core.View{Unified: "inbox"}}) })
	h.waitMail("today arrival after returning from settings", func() bool {
		return len(h.items()) == 26 && h.items()[0].Subject == "Today arrival"
	})
	h.tt.Frame()

	if y := h.app.mail.main.scroll.Y(); y > 0.5 {
		t.Fatalf("returning from settings at top: scroll.Y = %v, want 0", y)
	}
	if first, _ := h.app.mail.main.list.Visible(); first != 0 {
		t.Fatalf("returning from settings at top: first visible = %d, want 0", first)
	}
	if _, ok := h.tt.Find("Today arrival"); !ok {
		t.Fatal("Today arrival should be visible at the top")
	}

	// Scroll down, leave for Settings, receive another message, then return:
	// the scrolled row must remain anchored instead of being reset by TrackScroll.
	es := h.app.mail.entries(h.items())
	at := slices.IndexFunc(es, func(e listEntry) bool { return e.head == "" && e.row == 12 })
	h.app.mail.main.list.ScrollTo(at, style.Start)
	h.until("scrolled to row 12", func() bool {
		h.tt.Frame()
		first, _ := h.app.mail.main.list.Visible()
		return first > at-3 && first <= at && h.app.mail.main.scroll.Y() > 100
	})
	top0, _ := h.app.mail.main.list.Visible()
	anchorID := h.items()[rowOf(es, top0)].ID

	h.openSettings("general")
	h.put(accs[0], "INBOX", coretest.Msg(
		"erin@example.com", "alice@example.com",
		"Second today", "body",
		coretest.Date(base),
	))
	h.syncNow(accs[0])
	h.post(func() { h.navigate(Route{Page: PageMail, View: core.View{Unified: "inbox"}}) })
	h.waitMail("second today after returning from settings", func() bool {
		return len(h.items()) == 27 && h.items()[0].Subject == "Second today"
	})
	h.tt.Frame()

	top1, _ := h.app.mail.main.list.Visible()
	es1 := h.app.mail.entries(h.items())
	if got := h.items()[rowOf(es1, top1)].ID; got != anchorID {
		t.Fatalf("anchor moved across settings round-trip: top row is %q (id %d), want id %d", h.items()[rowOf(es1, top1)].Subject, got, anchorID)
	}
}

func TestOptimisticDeleteHidesImmediatelyAndSurvivesRapidDeletes(t *testing.T) {
	h, accs := mailHarness(t, []coretest.Option{coretest.WithoutAutoSync()}, "alice@example.com")
	base := h.clock.Now()
	for i, subj := range []string{"first", "second", "third", "fourth"} {
		h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", subj, "body "+subj, at(base, i+1)))
	}
	h.syncNow(accs[0])
	h.waitMail("four mails", func() bool { return len(h.items()) == 4 && h.tt.HasText("first") })

	p := h.app.mail
	origExec := p.exec
	gate1, gate2 := make(chan struct{}), make(chan struct{})
	closed1, closed2 := false, false
	defer func() {
		if !closed1 {
			close(gate1)
		}
		if !closed2 {
			close(gate2)
		}
	}()
	started1, started2 := make(chan struct{}), make(chan struct{})
	var call atomic.Int32
	p.exec = func(ctx context.Context, op string, ids []int64, from, folder int64) (core.ArchiveUndo, error) {
		switch call.Add(1) {
		case 1:
			close(started1)
			<-gate1
		case 2:
			close(started2)
			<-gate2
		}
		return origExec(ctx, op, ids, from, folder)
	}

	h.click("first")
	h.tt.Key(0, ui.KeyDelete)
	h.tt.Frame()

	// Before the first write finishes or refreshEvery elapses, "first" is already
	// hidden from the list and the reader has advanced to "second".
	if got := p.shown(); len(got) != 3 || got[0].Subject != "second" {
		t.Fatalf("after first delete while write blocked: shown len=%d first=%v", len(got), got)
	}
	if h.app.route.ThreadID != h.items()[1].ID {
		t.Fatalf("reader route %+v, want second thread %d", h.app.route, h.items()[1].ID)
	}
	h.until("reader switched to second while write 1 still blocked", func() bool {
		return !h.tt.HasText("first")
	})

	// Delete "second" immediately while the first delete is still blocked.
	h.tt.Key(0, ui.KeyDelete)
	h.tt.Frame()
	if got := p.shown(); len(got) != 2 || got[0].Subject != "third" {
		t.Fatalf("after rapid second delete: shown len=%d first=%v", len(got), got)
	}
	if h.app.route.ThreadID != h.items()[2].ID {
		t.Fatalf("reader route %+v, want third thread %d", h.app.route, h.items()[2].ID)
	}
	h.until("reader switched to third while writes still blocked", func() bool {
		return !h.tt.HasText("second")
	})

	// Let write #1 finish and its reload complete while write #2 is still blocked:
	// "second" must stay hidden and never flash back.
	h.until("write 1 started", func() bool {
		select {
		case <-started1:
			return true
		default:
			return false
		}
	})
	closed1 = true
	close(gate1)
	h.until("write 2 started", func() bool {
		select {
		case <-started2:
			return true
		default:
			return false
		}
	})
	h.waitMail("first reload after write 1", func() bool { return len(h.items()) == 3 })
	h.tt.Frame()
	if got := p.shown(); len(got) != 2 || got[0].Subject != "third" {
		t.Fatalf("during write 1 reload while write 2 in flight: shown len=%d first=%v", len(got), got)
	}
	if h.tt.HasText("second") {
		t.Fatal("second flashed back while its delete was still in flight")
	}

	// Let write #2 finish; once its reload completes, leaving is pruned clean.
	closed2 = true
	close(gate2)
	h.waitMail("second reload after write 2", func() bool {
		return len(h.items()) == 2 && len(p.leaving) == 0
	})
	if got := p.shown(); len(got) != 2 || got[0].Subject != "third" {
		t.Fatalf("final shown len=%d first=%v", len(got), got)
	}
}

func TestOptimisticDeleteNonOpenRowAndFailureRestores(t *testing.T) {
	h, accs := mailHarness(t, []coretest.Option{coretest.WithoutAutoSync()}, "alice@example.com")
	base := h.clock.Now()
	for i, subj := range []string{"keep open", "delete me", "fail me"} {
		h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", subj, "body "+subj, at(base, i+1)))
	}
	h.syncNow(accs[0])
	h.waitMail("three mails", func() bool { return len(h.items()) == 3 && h.tt.HasText("keep open") })

	p := h.app.mail
	origExec := p.exec
	gate := make(chan struct{})
	gateClosed := false
	defer func() {
		if !gateClosed {
			close(gate)
		}
	}()
	failWrite := false
	p.exec = func(ctx context.Context, op string, ids []int64, from, folder int64) (core.ArchiveUndo, error) {
		if failWrite {
			return core.ArchiveUndo{}, fmt.Errorf("boom")
		}
		<-gate
		return origExec(ctx, op, ids, from, folder)
	}

	h.click("keep open")
	keepID := h.app.route.ThreadID
	delRow := h.items()[1]
	if delRow.Subject != "delete me" {
		t.Fatalf("items[1] = %q, want delete me", delRow.Subject)
	}

	// Deleting a non-open row hides it immediately without disturbing the open reader.
	h.post(func() {
		p.batch("delete", []mailItem{delRow})
		p.advance([]mailItem{delRow})
	})
	h.drain()
	h.tt.Frame()
	if h.tt.HasText("delete me") {
		t.Fatal("non-open deleted row should hide immediately")
	}
	if h.app.route.ThreadID != keepID {
		t.Fatalf("deleting non-open row moved reader from %d to %d", keepID, h.app.route.ThreadID)
	}
	gateClosed = true
	close(gate)
	h.waitMail("delete me persisted", func() bool { return len(h.items()) == 2 && len(p.leaving) == 0 })

	// A failed context-menu delete hides immediately while in flight, then restores
	// the row once the write returns an error.
	failWrite = true
	if err := h.tt.RightClick("fail me"); err != nil {
		t.Fatal(err)
	}
	if err := h.tt.ChooseMenuItem(i18n.T("mail.action.delete")); err != nil {
		t.Fatal(err)
	}
	h.until("fail me restored after error", func() bool {
		h.tt.Frame()
		return len(p.leaving) == 0 && h.tt.HasText("fail me")
	})
}

func TestOptimisticDeleteSkipsNonRemovingViews(t *testing.T) {
	h, accs := mailHarness(t, []coretest.Option{coretest.WithoutAutoSync()}, "alice@example.com")
	base := h.clock.Now()
	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "starred item", "body", at(base, 1)))
	h.syncNow(accs[0])
	h.waitMail("one mail", func() bool { return len(h.items()) == 1 })

	p := h.app.mail
	h.post(func() { p.batch("star", h.items()) })
	h.waitMail("starred", func() bool { return h.items()[0].Flagged == 1 })
	h.click(i18n.T("mail.unified.starred"))
	h.waitMail("in starred view", func() bool { return h.app.route.View.Unified == "starred" && h.tt.HasText("starred item") })

	gate := make(chan struct{})
	defer close(gate)
	origExec := p.exec
	p.exec = func(ctx context.Context, op string, ids []int64, from, folder int64) (core.ArchiveUndo, error) {
		<-gate
		return origExec(ctx, op, ids, from, folder)
	}

	h.click("starred item")
	h.tt.Key(0, ui.KeyDelete)
	h.tt.Frame()
	if !h.tt.HasText("starred item") || len(p.leaving) != 0 {
		t.Fatalf("starred view should not optimistically hide on delete: leaving=%v", p.leaving)
	}
}

func TestOptimisticDeleteReconcilesAndPartialFailureKeepsSucceededHidden(t *testing.T) {
	// F1: if a reload already removed the row before exec's UI callback returns,
	// finishLeaving cleans p.leaving immediately without leaking entries; and a
	// no-op archive restores the row right away.
	t.Run("reload_before_callback_and_noop_archive", func(t *testing.T) {
		h, accs := mailHarness(t, []coretest.Option{coretest.WithoutAutoSync()}, "alice@example.com")
		base := h.clock.Now()
		h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "one", "body", at(base, 1)))
		h.put(accs[0], "INBOX", coretest.Msg("carol@example.com", "alice@example.com", "two", "body", at(base, 2)))
		h.syncNow(accs[0])
		h.waitMail("two mails", func() bool { return len(h.items()) == 2 })

		p := h.app.mail
		origExec := p.exec
		committed := make(chan struct{})
		release := make(chan struct{})
		released := false
		defer func() {
			if !released {
				close(release)
			}
		}()
		p.exec = func(ctx context.Context, op string, ids []int64, from, folder int64) (core.ArchiveUndo, error) {
			if op == "archive" {
				return core.ArchiveUndo{}, nil // no-op archive: Moved is empty, no MessagesChanged
			}
			undo, err := origExec(ctx, op, ids, from, folder)
			close(committed)
			<-release
			return undo, err
		}

		// Delete "one"; let the reload consume MessagesChanged and remove "one" from
		// p.items BEFORE exec returns to finishLeaving.
		h.click("one")
		h.tt.Key(0, ui.KeyDelete)
		h.until("delete committed", func() bool {
			select {
			case <-committed:
				return true
			default:
				return false
			}
		})
		h.waitMail("reload removed one before callback", func() bool { return len(h.items()) == 1 })
		released = true
		close(release)
		h.until("leaving pruned immediately on finish", func() bool { return len(p.leaving) == 0 })

		// No-op archive on "two" must restore it immediately rather than stranding it hidden.
		h.click("two")
		h.tt.Key(0, ui.KeyE)
		h.until("noop archive restored two", func() bool {
			h.tt.Frame()
			return len(p.leaving) == 0 && h.tt.HasText("two")
		})
	})

	// F2: on a Gmail / All-Mail account, archiving from a custom folder only strips
	// INBOX and does not remove the row from that folder.
	t.Run("gmail_custom_folder_archive_not_hidden", func(t *testing.T) {
		h, accs := mailHarness(t, []coretest.Option{coretest.WithoutAutoSync()}, "alice@example.com")
		if err := h.env.IMAP(accs[0].ID).User.Create("Work", nil); err != nil {
			t.Fatal(err)
		}
		base := h.clock.Now()
		h.put(accs[0], "Work", coretest.Msg("bob@example.com", "alice@example.com", "work item", "body", at(base, 1)))
		h.syncNow(accs[0])
		var work core.Folder
		h.waitMail("work folder", func() bool {
			for _, f := range h.app.mail.folders[accs[0].ID] {
				if f.Name == "Work" {
					work = f
					return true
				}
			}
			return false
		})
		h.post(func() { h.navigate(Route{Page: PageMail, View: core.View{FolderID: work.ID}}) })
		h.waitMail("in Work folder", func() bool { return h.app.mail.view.FolderID == work.ID && h.tt.HasText("work item") })

		p := h.app.mail
		gate := make(chan struct{})
		defer close(gate)
		origExec := p.exec
		p.exec = func(ctx context.Context, op string, ids []int64, from, folder int64) (core.ArchiveUndo, error) {
			<-gate
			return origExec(ctx, op, ids, from, folder)
		}
		h.click("work item")
		// Set after the last drain: an accounts load landing later would replace it.
		for i := range h.app.accounts {
			if h.app.accounts[i].ID == accs[0].ID {
				h.app.accounts[i].Features = map[backend.Feature]backend.Support{
					backend.FeatureAllMail: {Level: backend.LevelSupported},
				}
			}
		}
		h.tt.Key(0, ui.KeyE)
		h.tt.Frame()
		if !h.tt.HasText("work item") || len(p.leaving) != 0 {
			t.Fatalf("Gmail custom folder should not optimistically hide on archive: leaving=%v", p.leaving)
		}
	})

	// F3: in a multi-account batch where account A succeeds and account B fails,
	// only account B's row reappears while account A's row stays hidden.
	t.Run("partial_multi_account_failure", func(t *testing.T) {
		h, accs := mailHarness(t, []coretest.Option{coretest.WithoutAutoSync()}, "alice@example.com", "carol@example.com")
		base := h.clock.Now()
		h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "accA ok", "body", at(base, 1)))
		h.put(accs[1], "INBOX", coretest.Msg("dan@example.com", "carol@example.com", "accB fail", "body", at(base, 2)))
		h.syncNow(accs[0])
		h.syncNow(accs[1])
		h.waitMail("both mails", func() bool { return len(h.items()) == 2 })

		p := h.app.mail
		origExec := p.exec
		accAThread := h.items()[0]
		accBThread := h.items()[1]
		if accAThread.Subject != "accA ok" {
			accAThread, accBThread = accBThread, accAThread
		}
		thB, err := h.env.Svc.GetThread(context.Background(), accBThread.ID)
		if err != nil {
			t.Fatal(err)
		}
		msgBID := thB.Messages[0].ID
		var doneCount atomic.Int32
		p.exec = func(ctx context.Context, op string, ids []int64, from, folder int64) (core.ArchiveUndo, error) {
			defer doneCount.Add(1)
			if slices.Contains(ids, msgBID) {
				return core.ArchiveUndo{}, fmt.Errorf("account B failed")
			}
			return origExec(ctx, op, ids, from, folder)
		}

		h.post(func() { p.batch("delete", h.items()) })
		h.until("both account writes finished", func() bool { return doneCount.Load() == 2 })
		h.drain()
		h.tt.Frame()

		// Before refreshEvery triggers a reload, accB's failed row is back while
		// accA's succeeded row stays hidden without flashing back.
		if p.leaving[accBThread.key()] != nil {
			t.Fatal("failed account B row should be removed from leaving immediately")
		}
		if got := p.shown(); len(got) != 1 || got[0].Subject != "accB fail" {
			t.Fatalf("shown after partial failure = %v, want only accB fail", got)
		}
		h.waitMail("post-commit reload settled", func() bool { return len(h.items()) == 1 && len(p.leaving) == 0 })
	})
}

func TestOptimisticDeleteRapidAdvanceAndEmptyStates(t *testing.T) {
	// F4: rapid removing actions in views that don't optimistically hide rows
	// (saved-view archive and search delete) still advance without bouncing back.
	t.Run("rapid_advance_in_saved_view_and_search", func(t *testing.T) {
		h, accs := mailHarness(t, []coretest.Option{coretest.WithoutAutoSync()}, "alice@example.com")
		base := h.clock.Now()
		h.put(accs[0], "INBOX", coretest.Msg("anna@acme.example", "alice@example.com", "acme first", "body", at(base, 2)))
		h.put(accs[0], "INBOX", coretest.Msg("ben@acme.example", "alice@example.com", "acme second", "body", at(base, 1)))
		h.syncNow(accs[0])
		if _, err := h.env.Svc.SaveView(context.Background(), core.SavedView{Name: "Acme", Icon: "team", Doc: core.SavedViewDoc{Match: core.MatchAll,
			Conditions: []core.RuleCondition{{Field: core.FieldFrom, Op: core.OpContains, Value: "acme"}}}}); err != nil {
			t.Fatal(err)
		}
		h.savedViewNamed("Acme")
		h.click("Acme")
		h.waitMail("two threads in Acme", func() bool { return len(h.items()) == 2 })

		h.click("acme first")
		h.click("acme first") // list has focus
		h.tt.Key(0, ui.KeyE)
		h.tt.Key(0, ui.KeyE) // before reload lands
		if r := h.app.route; r.ThreadID != 0 || r.MessageID != 0 {
			t.Fatalf("rapid saved-view archive bounced back to %+v, want closed reader", r)
		}
		h.waitMail("both archived", func() bool { return h.folderOf(accs[0], "archive").Total == 2 })

		// Search results: rapid delete twice before search reloads closes reader.
		p := h.app.mail
		h.post(func() {
			p.searchOpen = true
			p.query = "acme"
			p.runSearch()
		})
		h.until("two search results", func() bool { return p.searched && len(p.results) == 2 })
		h.tt.Frame()
		h.click("acme first")
		h.click("acme first")
		h.tt.Key(0, ui.KeyDelete)
		h.tt.Key(0, ui.KeyDelete)
		if r := h.app.route; r.ThreadID != 0 || r.MessageID != 0 {
			t.Fatalf("rapid search delete bounced back to %+v, want closed reader", r)
		}
		h.waitMail("both trashed", func() bool { return h.folderOf(accs[0], "trash").Total == 2 })
	})

	// F5: deleting the last row in a folder stays on the empty state while the
	// post-commit reload is in flight instead of flashing skeleton placeholders.
	t.Run("deleting_last_row_shows_empty_not_skeleton_during_reload", func(t *testing.T) {
		h, accs := mailHarness(t, []coretest.Option{coretest.WithoutAutoSync()}, "alice@example.com")
		base := h.clock.Now()
		h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "only one", "body", at(base, 1)))
		h.syncNow(accs[0])
		h.waitMail("one mail", func() bool { return len(h.items()) == 1 })

		p := h.app.mail
		reloadStarted := make(chan struct{})
		reloadGate := make(chan struct{})
		var gated atomic.Bool
		p.fetched = func() {
			if gated.CompareAndSwap(false, true) {
				close(reloadStarted)
				<-reloadGate
			}
		}

		writeGate := make(chan struct{})
		origExec := p.exec
		p.exec = func(ctx context.Context, op string, ids []int64, from, folder int64) (core.ArchiveUndo, error) {
			<-writeGate
			return origExec(ctx, op, ids, from, folder)
		}

		h.click("only one")
		h.click("only one")
		h.tt.Key(0, ui.KeyDelete)
		h.tt.Frame()
		if len(p.shown()) != 0 || len(p.leaving) != 1 {
			t.Fatalf("expected optimistic empty list: shown=%d leaving=%d", len(p.shown()), len(p.leaving))
		}

		// The delete held in flight, a reload starts and is held too, so
		// p.list.loading == true while the list is optimistically empty.
		h.post(p.reload)
		h.until("reload started", func() bool {
			select {
			case <-reloadStarted:
				return true
			default:
				return false
			}
		})
		h.tt.Frame()
		if !p.list.loading {
			t.Fatal("expected reload to still be loading")
		}
		if !h.tt.HasText(i18n.T("mail.empty")) {
			t.Fatal("expected mail.empty instead of skeleton placeholder while post-delete reload is loading")
		}

		close(writeGate)
		close(reloadGate)
		h.waitMail("reload finished", func() bool { return !p.list.loading && len(p.items) == 0 && len(p.leaving) == 0 })
	})

	// F6: deleting rows in a grouped saved view decrements the group's visible
	// count and hides the group header once all of its rows are optimistically gone.
	t.Run("grouped_saved_view_hides_empty_group_header_and_decrements_count", func(t *testing.T) {
		h, accs := mailHarness(t, []coretest.Option{coretest.WithoutAutoSync()}, "alice@example.com")
		base := h.clock.Now()
		h.put(accs[0], "INBOX", coretest.Msg("anna@acme.example", "alice@example.com", "reply one", "body", at(base, 2)))
		h.put(accs[0], "INBOX", coretest.Msg("ben@acme.example", "alice@example.com", "reply two", "body", at(base, 1)))
		h.syncNow(accs[0])
		if _, err := h.env.Svc.SaveView(context.Background(), core.SavedView{Name: "Acme", Icon: "team", Doc: core.SavedViewDoc{Match: core.MatchAll,
			Conditions: []core.RuleCondition{{Field: core.FieldFrom, Op: core.OpContains, Value: "acme"}},
			Groups: []core.ViewGroup{{ID: "r", Name: "To reply", Match: core.MatchAll,
				Conditions: []core.RuleCondition{{Field: core.FieldSubject, Op: core.OpContains, Value: "reply"}}}}}}); err != nil {
			t.Fatal(err)
		}
		h.savedViewNamed("Acme")
		h.click("Acme")
		h.waitMail("two grouped rows", func() bool { return len(h.items()) == 2 })

		p := h.app.mail
		origExec := p.exec
		gate := make(chan struct{})
		p.exec = func(ctx context.Context, op string, ids []int64, from, folder int64) (core.ArchiveUndo, error) {
			<-gate
			return origExec(ctx, op, ids, from, folder)
		}

		h.click("reply one")
		h.click("reply one")
		h.tt.Key(0, ui.KeyDelete)
		h.tt.Frame()
		es := p.entries(p.shown())
		if len(es) != 2 || es[0].group != "r" || es[0].count != 1 {
			t.Fatalf("after deleting 1 of 2 grouped rows: entries=%+v, want 1 header (count=1) + 1 row", es)
		}

		h.tt.Key(0, ui.KeyDelete)
		h.tt.Frame()
		if es := p.entries(p.shown()); len(es) != 0 {
			t.Fatalf("after deleting all grouped rows: entries=%+v, want empty (no stale group header)", es)
		}
		if h.tt.HasText("To reply") {
			t.Fatal("stale group heading 'To reply' should not render above empty view")
		}
		if !h.tt.HasText(i18n.T("view.empty")) {
			t.Fatal("expected view.empty after deleting all rows in grouped saved view")
		}

		close(gate)
		h.waitMail("both deleted in saved view", func() bool { return len(p.items) == 0 && len(p.leaving) == 0 })
	})
}

func TestMailListContextMenuUnsubscribe(t *testing.T) {
	h, link, posts := unsubHarness(t, http.StatusOK)
	acc := h.app.accounts[0]
	base := h.clock.Now()
	oneClick := []coretest.MsgOption{
		coretest.Header("List-Unsubscribe: <" + link + ">"),
		coretest.Header("List-Unsubscribe-Post: List-Unsubscribe=One-Click"),
		coretest.Header("List-Id: Shop Deals <deals.shop.example>"),
	}
	webOnly := []coretest.MsgOption{
		coretest.Header("List-Unsubscribe: <https://news.example.com/unsub?id=42>"),
	}
	mailtoOnly := []coretest.MsgOption{
		coretest.Header("List-Unsubscribe: <mailto:leave@lists.example.com?subject=unsubscribe>"),
	}
	h.put(acc, "INBOX", coretest.Msg("Shop <news@shop.example>", acc.Email, "Deals", "Sale!", append([]coretest.MsgOption{at(base, 4)}, oneClick...)...))
	h.put(acc, "INBOX", coretest.Msg("Digest <digest@news.example.com>", acc.Email, "WebNews", "Read.", append([]coretest.MsgOption{at(base, 3)}, webOnly...)...))
	h.put(acc, "INBOX", coretest.Msg("List <list@lists.example.com>", acc.Email, "MailNews", "Notes.", append([]coretest.MsgOption{at(base, 2)}, mailtoOnly...)...))
	h.put(acc, "INBOX", coretest.Msg("Bob <bob@example.com>", acc.Email, "PlainMail", "Hi.", at(base, 1)))
	if err := h.env.IMAP(acc.ID).User.Create("Junk", nil); err != nil {
		t.Fatal(err)
	}
	h.put(acc, "Junk", coretest.Msg("Spam <spam@bad.example>", acc.Email, "SpamDeals", "Buy!", append([]coretest.MsgOption{at(base, 0)}, oneClick...)...))
	h.syncNow(acc)
	h.waitMail("all four inbox rows loaded", func() bool { return len(h.items()) == 4 })

	unsubLabel := i18n.T("reader.unsubscribe")
	junkLabel := i18n.T("mail.action.junk")
	delLabel := i18n.T("mail.action.delete")

	// 1. One-click newsletter: Unsubscribe appears directly under Move to Junk (before Delete),
	// opens confirmation dialog before POSTing, and POSTs once upon confirmation.
	if err := h.tt.RightClick("Deals"); err != nil {
		t.Fatal(err)
	}
	menu := h.tt.Menu()
	ji, uiIdx, di := slices.Index(menu, junkLabel), slices.Index(menu, unsubLabel), slices.Index(menu, delLabel)
	if ji < 0 || uiIdx != ji+1 || di != uiIdx+1 {
		t.Fatalf("expected %q right after %q and before %q; menu = %q", unsubLabel, junkLabel, delLabel, menu)
	}
	if err := h.tt.ChooseMenuItem(unsubLabel); err != nil {
		t.Fatal(err)
	}
	h.see("127.0.0.1")
	if posts.Load() != 0 {
		t.Fatal("posted before confirming one-click unsubscribe dialog")
	}
	h.tt.Key(0, ui.KeyEnter)
	h.see("已向 127.0.0.1 发送退订请求")
	if n := posts.Load(); n != 1 {
		t.Fatalf("expected 1 one-click POST, got %d", n)
	}

	// 2. Web-only newsletter: choosing Unsubscribe opens the link confirmation dialog.
	if err := h.tt.RightClick("WebNews"); err != nil {
		t.Fatal(err)
	}
	if err := h.tt.ChooseMenuItem(unsubLabel); err != nil {
		t.Fatal(err)
	}
	h.until("web unsubscribe link dialog shown", func() bool {
		h.tt.Frame()
		return h.app.linkOpen && h.app.link == "https://news.example.com/unsub?id=42"
	})
	h.tt.Key(0, ui.KeyEscape)
	h.tt.Frame()

	// 3. Mailto-only newsletter: choosing Unsubscribe opens a compose draft (never auto-sends).
	if err := h.tt.RightClick("MailNews"); err != nil {
		t.Fatal(err)
	}
	if err := h.tt.ChooseMenuItem(unsubLabel); err != nil {
		t.Fatal(err)
	}
	d := h.draft(h.composeOpened(0))
	if len(d.To) != 1 || d.To[0] != "leave@lists.example.com" {
		t.Fatalf("mailto unsubscribe draft To = %v, want [leave@lists.example.com]", d.To)
	}

	// 4. Plain email without List-Unsubscribe: menu omits Unsubscribe.
	if err := h.tt.RightClick("PlainMail"); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(h.tt.Menu(), unsubLabel) {
		t.Fatalf("plain email should not offer %q: %q", unsubLabel, h.tt.Menu())
	}
	h.tt.Key(0, ui.KeyEscape)
	h.tt.Frame()

	// 5. Multi-selection: menu omits Unsubscribe even when selected rows have the header.
	h.click("Deals")
	h.click("Deals")
	h.tt.Key(ui.Cmd, ui.KeyA)
	h.tt.Frame()
	if err := h.tt.RightClick("Deals"); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(h.tt.Menu(), unsubLabel) {
		t.Fatalf("multi-selection should not offer %q: %q", unsubLabel, h.tt.Menu())
	}
	h.tt.Key(0, ui.KeyEscape)
	h.tt.Frame()

	// 6. Junk folder: never offers Unsubscribe.
	h.click(i18n.T("mail.folder.junk"))
	h.waitMail("junk row loaded", func() bool { return len(h.items()) == 1 && h.tt.HasText("SpamDeals") })
	if err := h.tt.RightClick("SpamDeals"); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(h.tt.Menu(), unsubLabel) {
		t.Fatalf("junk folder should not offer %q: %q", unsubLabel, h.tt.Menu())
	}
	h.tt.Key(0, ui.KeyEscape)
	h.tt.Frame()

	// 6b (F1): searching while viewing Junk still offers Unsubscribe on Inbox hits,
	// while omitting it on Junk hits.
	p := h.app.mail
	h.post(func() {
		p.searchOpen = true
		p.query = "Deals"
		p.runSearch()
	})
	h.until("Deals search results loaded", func() bool {
		h.tt.Frame()
		return p.searched && h.tt.HasText("Deals") && h.tt.HasText("SpamDeals")
	})
	if err := h.tt.RightClick("Deals"); err != nil {
		t.Fatal(err)
	}
	searchMenu := h.tt.Menu()
	if uiIdx, di := slices.Index(searchMenu, unsubLabel), slices.Index(searchMenu, delLabel); uiIdx < 0 || di != uiIdx+1 {
		t.Fatalf("inbox search hit from Junk view should offer %q before %q; menu = %q", unsubLabel, delLabel, searchMenu)
	}
	h.tt.Key(0, ui.KeyEscape)
	h.tt.Frame()
	if err := h.tt.RightClick("SpamDeals"); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(h.tt.Menu(), unsubLabel) {
		t.Fatalf("junk search hit should not offer %q: %q", unsubLabel, h.tt.Menu())
	}
	h.tt.Key(0, ui.KeyEscape)
	h.post(func() { p.closeSearch() })
	h.drain()
	h.tt.Frame()

	// 7. Flat message mode (ThreadView = false): Inbox row still shows Unsubscribe under Move to Junk.
	h.click(i18n.T("mail.unified.inbox"))
	h.waitMail("back in inbox", func() bool { return len(h.items()) == 4 })
	st := h.app.settings
	st.ThreadView = false
	h.post(func() { h.app.changeSettings(st) })
	h.waitMail("flat message mode loaded", func() bool { return !h.app.mail.threads && len(h.items()) == 4 })
	if err := h.tt.RightClick("Deals"); err != nil {
		t.Fatal(err)
	}
	flatMenu := h.tt.Menu()
	if ji, uiIdx := slices.Index(flatMenu, junkLabel), slices.Index(flatMenu, unsubLabel); ji < 0 || uiIdx != ji+1 {
		t.Fatalf("flat mode expected %q right after %q; menu = %q", unsubLabel, junkLabel, flatMenu)
	}
	h.tt.Key(0, ui.KeyEscape)
	h.tt.Frame()

	// 8. In-flight list-menu unsubscribe syncs into the open reader's button state.
	h.click("Deals")
	h.until("reader loaded Deals unsubscribe header", func() bool {
		h.tt.Frame()
		return p.reader.unsubMessage() != 0
	})
	dealID := p.reader.unsubMessage()
	h.post(func() {
		h.app.closeToasts = append(h.app.closeToasts, i18n.Tf("reader.unsubscribe.sent", "127.0.0.1"))
		live.Bump()
		if p.unsubbing == nil {
			p.unsubbing = map[int64]bool{}
		}
		p.unsubbing[dealID] = true
		p.reader.unsubscribe(dealID)
	})
	h.drain()
	h.tt.Frame()
	if p.reader.unsubDlg {
		t.Fatal("reader opened unsubscribe dialog while list-menu unsubscribe was in flight")
	}
	if h.tt.HasText(unsubLabel) {
		t.Fatal("reader still showed clickable Unsubscribe button while list-menu unsubscribe was in flight")
	}
	h.post(func() { delete(p.unsubbing, dealID) })
	h.drain()
	h.tt.Frame()
	if !h.tt.HasText(unsubLabel) {
		t.Fatal("reader did not restore Unsubscribe button after list-menu unsubscribe finished")
	}
}

// Scrolled to its end, a folder's list scrolls up under the wheel. With
// MyGo before v1.0.0-beta.13 the list, whose date headings and rows differ in
// height, measured its offset afresh as its items ran again and put it back
// at the end, so each notch up snapped back down (#1124).
func TestMailListWheelUpLeavesTheBottom(t *testing.T) {
	h, accs := mailHarness(t, []coretest.Option{coretest.WithoutAutoSync()}, "alice@example.com")
	base := h.clock.Now()
	for i := range 60 {
		h.put(accs[0], "INBOX", coretest.Msg(
			"bob@example.com", "alice@example.com",
			fmt.Sprintf("msg %03d", i), "body",
			coretest.Date(base.Add(-time.Duration(i+10)*time.Minute)),
		))
	}
	h.syncNow(accs[0])
	inbox := h.folderOf(accs[0], "inbox")
	h.post(func() { h.navigate(Route{Page: PageMail, View: core.View{FolderID: inbox.ID}}) })
	h.waitMail("the account's inbox", func() bool {
		return h.app.route.View.FolderID == inbox.ID && len(h.items()) >= 40 && h.tt.HasText("msg 000")
	})
	r, ok := h.tt.Find("msg 000")
	if !ok {
		t.Fatal("msg 000 not shown")
	}
	at := ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2}
	for range 20 { // past the end: the wheel stops there
		h.tt.Wheel(at, 0, 400, false, 0)
		h.tt.Advance(time.Second)
	}
	bottom := h.app.mail.main.scroll.Y()
	if bottom < 1000 {
		t.Fatalf("scrolled down to %v only", bottom)
	}
	for i := range 3 {
		h.tt.Wheel(at, 0, -60, false, 0)
		h.tt.Advance(time.Second)
		h.tt.Frame()
		if y, want := h.app.mail.main.scroll.Y(), bottom-60*float32(i+1); y > want+1 {
			t.Fatalf("notch %d up from the end: scroll.Y = %v, want %v", i+1, y, want)
		}
	}
}

// Mail delayed on the way is listed where it arrived, with that time; the
// reader shows its Date header's (#1161).
func TestDelayedMailListedByArrival(t *testing.T) {
	h, accs := mailHarness(t, []coretest.Option{coretest.WithoutAutoSync()}, "alice@example.com")
	now := h.clock.Now()
	arrived, sent := now.Add(-time.Minute), now.AddDate(0, 0, -3)
	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "On time", "body", coretest.Date(now.AddDate(0, 0, -1))))
	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "Delayed", "body", coretest.Date(sent), coretest.Received(arrived)))
	h.syncNow(accs[0])
	h.waitMail("both", func() bool { return len(h.items()) == 2 })
	if it := h.items()[0]; it.Subject != "Delayed" || it.Date.Unix() != arrived.Unix() {
		t.Fatalf("first is %q at %v, want Delayed at %v", it.Subject, it.Date, arrived)
	}
	h.see(listTime(now, arrived))
	h.click("Delayed")
	h.see(senderDate(now, sent))
}
