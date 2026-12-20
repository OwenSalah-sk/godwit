package app

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

func TestSideStep(t *testing.T) {
	a, b, c := core.View{Unified: "inbox"}, core.View{FolderID: 1}, core.View{FolderID: 2}
	stops := []core.View{a, b, c}
	for _, tc := range []struct {
		from core.View
		step int
		want core.View
		ok   bool
	}{
		{a, 1, b, true}, {b, 1, c, true}, {c, 1, core.View{}, false},
		{c, -1, b, true}, {a, -1, core.View{}, false}, {core.View{LabelID: 9}, 1, core.View{}, false},
	} {
		got, ok := sideStep(stops, tc.from, tc.step)
		if got != tc.want || ok != tc.ok {
			t.Errorf("sideStep(%v, %d) = %v, %v; want %v, %v", tc.from, tc.step, got, ok, tc.want, tc.ok)
		}
	}
}

// ← in the list moves the keys to the sidebar, ↓ and ↑ there open the
// next and previous views, → gives the keys back to the list.
func TestSidebarArrowKeys(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com", "carol@example.com")
	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "Invoice March", "pay"))
	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "Lunch", "eat"))
	h.syncNow(accs[0])
	h.waitMail("two threads", func() bool { return len(h.items()) == 2 })
	h.click("Lunch") // the list takes the keys
	h.drain()

	stops := h.app.mail.sideStops()
	if len(stops) < 3 {
		t.Fatalf("sidebar stops: %v", stops)
	}
	start := h.app.route.View
	i := -1
	for k, v := range stops {
		if v == start {
			i = k
		}
	}
	if i < 0 || i+2 >= len(stops) {
		t.Fatalf("view %v at %d of %v", start, i, stops)
	}

	// ← until the row of the view shown has the keys: a ↓ before it would be the list's.
	h.until("the sidebar has the keys", func() bool {
		h.tt.Key(0, ui.KeyLeft)
		h.drain()
		h.tt.Frame()
		row, ok := h.app.mail.side.rows[start]
		return ok && row.Focused()
	})
	h.tt.Key(0, ui.KeyDown)
	h.until("the next view", func() bool { return h.app.route.View == stops[i+1] })
	h.tt.Key(0, ui.KeyDown)
	h.until("the view after", func() bool { return h.app.route.View == stops[i+2] })
	h.tt.Key(0, ui.KeyUp)
	h.until("back one view", func() bool { return h.app.route.View == stops[i+1] })
	h.tt.Key(0, ui.KeyDown) // the focus stayed on the row ↑ opened, not the first stop
	h.until("down after up", func() bool { return h.app.route.View == stops[i+2] })
	h.tt.Key(0, ui.KeyUp)
	h.until("up again", func() bool { return h.app.route.View == stops[i+1] })

	h.tt.Key(0, ui.KeyRight)
	h.drain()
	if h.app.mail.side.focusList {
		t.Fatal("→ left the list focus request pending")
	}
	h.tt.Key(0, ui.KeyDown) // the list's now: the view stays
	h.drain()
	if h.app.route.View != stops[i+1] {
		t.Fatalf("↓ after → changed the view to %v", h.app.route.View)
	}
}

// A key pressed as the sidebar is made anew, before the next frame (as a
// function posted to the window or the key before makes it anew), reaches
// the row made in place of the one with the focus, which steps from its
// view as the row it replaced would: it was not laid out yet.
func TestSidebarArrowKeyAsMadeAnew(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com", "carol@example.com")
	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "Invoice March", "pay"))
	h.syncNow(accs[0])
	h.waitMail("a thread", func() bool { return len(h.items()) == 1 })
	h.click("Invoice March") // the list takes the keys
	h.drain()
	stops := h.app.mail.sideStops()
	i := slices.Index(stops, h.app.route.View)
	if i < 0 || i+3 >= len(stops) {
		t.Fatalf("view %v at %d of %v", h.app.route.View, i, stops)
	}
	h.tt.Key(0, ui.KeyLeft)
	h.drain()
	h.tt.Frame()
	for step := 1; step <= 3; step++ {
		h.app.mail.draftCount++ // what the sidebar shows, as a load changes it:
		live.Bump()             // it is made anew at once, its rows not laid out
		h.tt.Key(0, ui.KeyDown)
		if h.app.route.View != stops[i+step] {
			t.Fatalf("↓ %d as the sidebar was made anew went to %v, want %v", step, h.app.route.View, stops[i+step])
		}
	}
}

// ← with the sidebar hidden leaves no focus request to take the keys from
// the list when the sidebar shows again.
func TestSidebarArrowKeysHidden(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com", "carol@example.com")
	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "Invoice March", "pay"))
	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "Lunch", "eat"))
	h.syncNow(accs[0])
	h.waitMail("two threads", func() bool { return len(h.items()) == 2 })
	h.app.sidebarHidden = true
	live.Bump()
	h.tt.Frame()
	h.tt.Advance(2 * theme.MotionBase) // past the slide-out, when the sidebar is no longer built
	h.tt.Frame()
	h.click("Lunch") // the list takes the keys
	h.drain()

	h.tt.Key(0, ui.KeyLeft)
	h.tt.Frame()
	if h.app.mail.side.focusSide {
		t.Fatal("← with the sidebar hidden left a focus request")
	}
	start := h.app.route.View
	h.app.sidebarHidden = false
	live.Bump()
	h.tt.Frame()
	h.tt.Advance(2 * theme.MotionBase)
	h.tt.Frame()
	h.tt.Key(0, ui.KeyDown)
	h.drain()
	if h.app.route.View != start {
		t.Fatalf("↓ after showing the sidebar changed the view to %v", h.app.route.View)
	}
}
