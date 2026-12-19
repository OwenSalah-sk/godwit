package app

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/internal/live"
)

func TestRecipientPopoverScrollsReader(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	m := h.deliverOne(accs[0], coretest.Msg("Bob <bob@example.com>", accs[0].Email, "Plan", "body"))
	h.openThread(m.ThreadID)
	v := h.seeBody(m.ID)
	h.app.BodyHeight(v, m.ID, 2400)
	live.Bump()
	h.click("发给 我")
	h.see("收件人")
	h.still()
	s := h.app.mail.reader.scroll
	if s.MaxY() < 100 {
		t.Fatal("reader is not scrollable")
	}
	for _, precise := range []bool{false, true} {
		for _, dy := range []float32{24, -24} {
			r, ok := h.tt.Find("收件人")
			if !ok {
				t.Fatal("missing recipient popup")
			}
			before := s.Y()
			h.tt.Wheel(r.Center(), 0, dy, precise, 0)
			h.tt.Frame()
			h.still()
			if (s.Y()-before)*dy <= 0 {
				t.Fatalf("precise=%t wheel=%v reader %v -> %v", precise, dy, before, s.Y())
			}
		}
	}
}

func TestRecipientSelectionSurvivesBackgroundUpdates(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	const reply = "review@example.org"
	m := h.deliverOne(accs[0], coretest.Msg("Bob <bob@example.com>", accs[0].Email, "Plan", "body", coretest.Header("Reply-To: "+reply)))
	h.openThread(m.ThreadID)
	h.seeBody(m.ID)
	h.click("发给 我")
	h.see(reply)
	h.still()
	r, ok := h.tt.Find(reply)
	if !ok {
		t.Fatal("missing reply address")
	}
	at := ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2}
	for clicks := 1; clicks <= 3; clicks++ {
		h.tt.PressButton(at, 0, clicks)
		h.tt.ReleaseButton(at, 0)
	}
	h.tt.Key(ui.Cmd, ui.KeyC)
	h.tt.Frame()
	if got := h.tt.Clipboard(); got != reply {
		t.Fatalf("initial selection: %q", got)
	}
	h.tt.SetClipboard("")
	for range 100 {
		live.Bump()
		h.tt.Frame()
	}
	h.tt.Key(ui.Cmd, ui.KeyC)
	h.tt.Frame()
	if got := h.tt.Clipboard(); got != reply {
		t.Fatalf("selection lost during background updates: %q", got)
	}
}
