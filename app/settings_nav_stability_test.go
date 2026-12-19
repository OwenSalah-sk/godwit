package app

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/internal/live"
)

func TestSettingsSidebarSearchAcrossRefresh(t *testing.T) {
	h, _ := withAccount(t)
	p := h.openSettings("general")
	h.click("搜索设置")
	h.tt.Type("team")
	h.tt.Frame()
	h.app.accounts[0].Alias = "Team inbox"
	live.Bump()
	h.tt.Frame()
	h.see("Team inbox")
	h.tt.Type("x")
	h.tt.Frame()
	if p.query != "teamx" || h.tt.HasText("Team inbox") {
		t.Fatalf("search after refresh: query %q, texts %q", p.query, h.tt.Texts())
	}
}

func TestSettingsSidebarClickAcrossRefresh(t *testing.T) {
	for _, target := range []string{"page", "account"} {
		t.Run(target, func(t *testing.T) {
			h, acc := withAccount(t)
			h.openSettings("general")
			label, want := pageName("signatures"), "signatures"
			if target == "account" {
				label, want = accountName(acc), accountRoute(acc.ID)
			}
			r, ok := h.tt.Find(label)
			if !ok {
				t.Fatalf("no %q", label)
			}
			pt := ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2}
			h.tt.MoveTo(pt)
			h.tt.Press(pt, 0)
			h.app.onEvent(events.Event{Type: events.SyncStarted, AccountID: acc.ID})
			live.Bump()
			h.tt.Frame()
			if target == "page" { // even a changed account row leaves the pages alone
				h.app.accounts[0].Alias = "Work"
				live.Bump()
				h.tt.Frame()
				h.see("Work")
			}
			h.tt.Release(pt)
			if got := h.app.route.Settings; got != want {
				t.Fatalf("click on %q opened %q, want %q", label, got, want)
			}
		})
	}
}
