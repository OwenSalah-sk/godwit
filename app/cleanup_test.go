package app

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/internal/live"
)

// mcpCtx is a call as from an AI tool over MCP.
var mcpCtx = core.WithExternalSource(context.Background(), core.AuditMCP)

// withCleanupMail is an account with old newsletters to clean up (three
// from one sender, two from another) and a recent mail, which is protected.
func withCleanupMail(t *testing.T) (*harness, core.Account) {
	h, acc := withAccount(t)
	old := time.Now().AddDate(0, 0, -60)
	for i := range 3 {
		h.env.Deliver(t, acc.ID, "INBOX", coretest.Msg("Shop News <news@shop.example>", acc.Email, fmt.Sprintf("Sale %d", i), strings.Repeat("big sale ", 200), coretest.Date(old)))
	}
	for i := range 2 {
		h.env.Deliver(t, acc.ID, "INBOX", coretest.Msg("Daily Deals <deals@deals.example>", acc.Email, fmt.Sprintf("Deal %d", i), "deal", coretest.Date(old)))
	}
	h.env.Deliver(t, acc.ID, "INBOX", coretest.Msg("Bob <bob@example.com>", acc.Email, "Lunch", "lunch?"))
	h.syncNow(acc)
	return h, acc
}

// propose makes a cleanup list of the account's mail, as an AI tool would.
func propose(t *testing.T, h *harness, acc core.Account) core.CleanupList {
	t.Helper()
	l, err := h.env.Svc.ProposeCleanup(mcpCtx, core.ProposeRequest{Filter: &core.MailFilter{AccountID: acc.ID}, Reason: "清理两年前的订阅邮件"})
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// The cleanup:<id> target opens the confirm window over the page, with a
// notification that carries no mail; 删除 deletes the mail checked, and
// the toast's 撤销 takes it back.
func TestCleanupConfirm(t *testing.T) {
	h, acc := withCleanupMail(t)
	h.plat.mu.Lock()
	h.plat.supported = true
	h.plat.mu.Unlock()
	l := propose(t, h, acc)
	target := core.OpenTarget(core.OpenCleanupPrefix, l.ID)
	h.app.NotificationClicked(target)
	h.see("删除这些邮件？")
	h.see("AI 工具通过 MCP 列了一张清理清单。勾上的会立即从服务器永久删除，不能撤销。")
	h.see("AI 给的理由")
	h.see("清理两年前的订阅邮件")
	h.see("alice@example.com")
	h.see("建议删除")
	h.see("受保护的邮件")
	h.see("立即永久删除，不能撤销")
	if h.tt.HasText("30 天内收到的") {
		t.Fatal("the protected mail shows before it is opened")
	}
	h.until("the list's notification", func() bool {
		return slices.ContainsFunc(h.plat.Notes(), func(n Notification) bool {
			return n.ID == target && n.Body == "AI 列了一份清理清单，等你确认" && n.Subtitle == ""
		})
	})

	h.click("Daily Deals") // unchecks the sender's two
	h.see("删除 3 封邮件")
	h.click("删除 3 封邮件")
	var batch core.CleanupBatch
	h.until("the list confirmed", func() bool {
		bs, err := h.env.Svc.CleanupBatches(context.Background())
		if err != nil || len(bs) != 1 {
			return false
		}
		batch = bs[0]
		return true
	})
	if !batch.Confirmed || batch.Messages != 3 {
		t.Fatalf("batch %+v, want the three of Shop News confirmed", batch)
	}
	h.until("the window closes after 删除", func() bool { return !h.tt.HasText("删除这些邮件？") })
	h.see("已永久删除 3 封邮件")
	h.click("撤销")
	h.see("已撤销 3 封邮件")
	r, err := h.env.Svc.CleanupRecord(context.Background(), batch.ID)
	if err != nil || r.Undone != 3 {
		t.Fatalf("record %+v, %v: want the three undone", r, err)
	}

	h.app.NotificationClicked(target) // the list again: it says it was confirmed
	h.see("这张清理清单已经确认过了。")
	h.click("查看清理记录")
	h.until("the record opens", func() bool { return h.app.route == Route{Page: PageSettings, Settings: "cleanup"} })
	if n := len(slices.DeleteFunc(h.plat.Notes(), func(n Notification) bool { return n.ID != target })); n != 1 {
		t.Fatalf("%d notifications of the list, want one", n)
	}
}

// A list past its day says so in place of its mail.
func TestCleanupNote(t *testing.T) {
	l := core.CleanupList{Groups: []core.CleanupGroup{{Kind: "suggested"}}}
	if got := cleanupNoteOf(l, false); got != "" {
		t.Fatalf("a fresh list: %q", got)
	}
	if got := cleanupNoteOf(l, true); !strings.Contains(got, "过期") {
		t.Fatalf("an expired list: %q", got)
	}
	if got := cleanupNoteOf(core.CleanupList{}, false); got == "" {
		t.Fatal("an empty list shows nothing to delete")
	}
}

// 空间占用 shows the held mail and 清理's settings; 清理记录 lists the batch
// by who made it, and opens it to undo it.
func TestSettingsCleanup(t *testing.T) {
	h, acc := withCleanupMail(t)
	h.resize(1440, 1400)
	r, err := h.env.Svc.DeleteMail(mcpCtx, core.DeleteRequest{Filter: &core.MailFilter{AccountID: acc.ID, From: "news@shop.example"}, Reason: "旧的促销邮件"})
	if err != nil || r.Messages != 3 || r.List != nil {
		t.Fatalf("receipt %+v, %v: want three held", r, err)
	}
	h.openSettings("storage")
	h.see("清理")
	h.see("AI 删除邮件")
	h.see("待删除期")
	h.see("清理记录")
	h.see("1 批待删除，共 " + formatBytes(r.Bytes))
	h.see(formatBytes(r.Bytes) + " 待删除")

	h.click("允许，到期后最终删除")
	h.click("只在我确认后删除")
	h.until("AI 删除邮件 saved", func() bool {
		st, err := h.env.Svc.GetSettings(context.Background())
		return err == nil && st.AIDelete == core.AIDeleteConfirm
	})
	h.click("7 天")
	h.click("30 天")
	h.until("待删除期 saved", func() bool {
		st, err := h.env.Svc.GetSettings(context.Background())
		return err == nil && st.HoldDays == 30
	})

	h.click("查看")
	h.until("the record opens", func() bool { return h.app.route.Settings == "cleanup" })
	h.see("空间占用")
	h.see("最近 30 天")
	h.see("AI 工具 · 通过 MCP")
	if h.tt.HasText("旧的促销邮件") {
		t.Fatal("a closed batch shows its reason")
	}
	h.click("AI 工具 · 通过 MCP · 待删除")
	h.see("旧的促销邮件")
	h.see("Shop News")
	h.click("选择邮件撤销…")
	h.see("选择邮件撤销")
	h.click("Sale 1")
	h.click("撤销 1 封邮件")
	h.see("已撤销 1 封邮件")
	h.until("one undone", func() bool {
		b, err := h.env.Svc.CleanupRecord(context.Background(), r.BatchID)
		return err == nil && b.Undone == 1 && b.Held == 2
	})
	h.click("撤销全部")
	h.see("已撤销 2 封邮件")
	h.see("已撤销")
	b, err := h.env.Svc.CleanupRecord(context.Background(), r.BatchID)
	if err != nil || b.Held != 0 || b.Undone != 3 {
		t.Fatalf("record %+v, %v: want it undone", b, err)
	}
}

// 立即释放… asks, then deletes the held mail for good.
func TestSettingsCleanupRelease(t *testing.T) {
	h, acc := withCleanupMail(t)
	h.resize(1440, 1400)
	r, err := h.env.Svc.DeleteMail(mcpCtx, core.DeleteRequest{Filter: &core.MailFilter{AccountID: acc.ID, From: "deals.example"}})
	if err != nil || r.Messages != 2 {
		t.Fatalf("receipt %+v, %v", r, err)
	}
	h.openSettings("storage")
	h.see(formatBytes(r.Bytes) + " 待删除")
	h.click("立即释放…")
	h.see("立即释放 " + formatBytes(r.Bytes) + "？")
	h.click("立即释放")
	h.see("正在从服务器上最终删除")
	h.until("nothing held", func() bool {
		b, err := h.env.Svc.CleanupRecord(context.Background(), r.BatchID)
		return err == nil && !slices.ContainsFunc(b.Items, func(e core.CleanupEntry) bool { return e.State == "held" })
	})
}

// A batch held by an AI tool is notified once, with who, how much and when,
// and no mail; clicking it opens the cleanup record.
func TestCleanupNotifier(t *testing.T) {
	h, acc := withCleanupMail(t)
	sink := &fakeNotifySink{supported: true}
	n := NewCleanupNotifier(h.env.Svc, sink, h.clock, func() string { return "zh-Hans" }, t.Logf)
	r, err := h.env.Svc.DeleteMail(mcpCtx, core.DeleteRequest{Filter: &core.MailFilter{AccountID: acc.ID, From: "news@shop.example"}})
	if err != nil {
		t.Fatal(err)
	}
	n.HandleEvent(events.Event{Type: events.CleanupChanged})
	h.until("the notification", func() bool { return len(sink.Notes()) == 1 })
	note := sink.Notes()[0]
	if want := "AI 工具 删除了 3 封邮件（" + formatBytes(r.Bytes) + "），"; !strings.HasPrefix(note.Body, want) || !strings.HasSuffix(note.Body, "最终删除") || note.Subtitle != "" {
		t.Fatalf("notification %+v, want it to start %q", note, want)
	}
	n.HandleEvent(events.Event{Type: events.CleanupChanged})
	time.Sleep(50 * time.Millisecond)
	h.until("read again", func() bool { n.mu.Lock(); defer n.mu.Unlock(); return !n.running })
	if len(sink.Notes()) != 1 {
		t.Fatalf("notified again: %+v", sink.Notes())
	}
	h.app.NotificationClicked(note.ID)
	h.until("the record opens", func() bool { return h.app.route == Route{Page: PageSettings, Settings: "cleanup"} })
}

// A large batch is notified again a day before it is deleted for good.
func TestCleanupNotifierReminds(t *testing.T) {
	was := remindMessages
	remindMessages = 3
	t.Cleanup(func() { remindMessages = was })
	h, acc := withCleanupMail(t)
	sink := &fakeNotifySink{supported: true}
	n := NewCleanupNotifier(h.env.Svc, sink, h.clock, func() string { return "zh-Hans" }, t.Logf)
	r, err := h.env.Svc.DeleteMail(mcpCtx, core.DeleteRequest{Filter: &core.MailFilter{AccountID: acc.ID, From: "news@shop.example"}})
	if err != nil {
		t.Fatal(err)
	}
	n.HandleEvent(events.Event{Type: events.CleanupChanged})
	h.until("the notification", func() bool { return len(sink.Notes()) == 1 })
	h.until("read", func() bool { n.mu.Lock(); defer n.mu.Unlock(); return !n.running })
	h.advance(r.Due.Add(-23 * time.Hour).Sub(h.clock.Now()))
	h.until("the reminder", func() bool { return len(sink.Notes()) == 2 })
	if note := sink.Notes()[1]; note.ID != sink.Notes()[0].ID || !strings.HasPrefix(note.Body, "AI 工具 删除的 3 封邮件") {
		t.Fatalf("reminder %+v", note)
	}
}

// 邮箱快满了 shows over the list of a mailbox at 90% of its quota, with its
// 空间占用 and Wit asked to clean it up.
func TestQuotaAlert(t *testing.T) {
	h, acc := withAccount(t)
	h.until("the quotas read", func() bool { h.drain(); return !h.app.quotaAt.IsZero() && h.app.quotas != nil })
	if h.tt.HasText("邮箱快满了") {
		t.Fatal("the alert shows without a quota")
	}
	h.app.quotas = map[int64]core.Quota{acc.ID: {Used: 14_500_000_000, Limit: 15_000_000_000}}
	live.Bump()
	h.see("邮箱快满了")
	h.see("alice@example.com 已用 " + quotaText(14_500_000_000, 15_000_000_000) + "，满了会收不到信。")
	h.see("让 Wit 清理")
	h.click("空间占用")
	h.until("its 空间占用 opens", func() bool { return h.app.route.Settings == storageRoute(acc.ID) })
	h.app.quotas[acc.ID] = core.Quota{Used: 1, Limit: 15_000_000_000}
	h.navigate(Route{Page: PageMail})
	h.drain()
	h.tt.Frame()
	if h.tt.HasText("邮箱快满了") {
		t.Fatal("the alert shows with room left")
	}
}
