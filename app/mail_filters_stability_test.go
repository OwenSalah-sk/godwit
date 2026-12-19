package app

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/internal/live"
)

func TestSearchFilterSenderAcrossRefresh(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	openListSearch(h)
	h.click("发件人")
	h.typeText("bobx")
	h.tt.Key(ui.Shift, ui.KeyLeft)
	h.app.onEvent(events.Event{Type: events.SyncStarted, AccountID: accs[0].ID})
	live.Bump()
	h.tt.Frame()
	h.typeText("@")
	if got := h.app.mail.sf.fromDraft; got != "bob@" {
		t.Fatalf("sender after replacing selection across refresh: got %q, want bob@", got)
	}
}

func TestSearchFilterTimeClickAcrossRefresh(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	h.tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	openListSearch(h)
	h.click("时间")
	r, ok := h.tt.Find("最近 30 天")
	if !ok {
		t.Fatal("missing time filter option")
	}
	pt := ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2}
	h.tt.MoveTo(pt)
	h.tt.Press(pt, 0)
	h.app.onEvent(events.Event{Type: events.SyncStarted, AccountID: accs[0].ID})
	live.Bump()
	h.tt.Frame()
	h.tt.Release(pt)
	if got := h.app.mail.sf.span; got != 3 {
		t.Fatalf("time filter after click across refresh: got %d, want 3", got)
	}
}
