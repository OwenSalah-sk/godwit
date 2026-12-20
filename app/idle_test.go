package app

import (
	"testing"
	"time"

	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/internal/i18n"
)

// A sync starting and ending as it was going changes the sync status
// alone: no Page (the sidebar, the reader's head) is made anew for it.
func TestSyncStatusMakesNoPageAnew(t *testing.T) {
	h, accs := mailHarness(t, []coretest.Option{coretest.WithoutAutoSync()}, "alice@example.com")
	h.inWindow = true // as the app's window runs what the App posts
	settle := func() {
		for range 3 {
			h.drain()
			h.tt.Frame()
		}
	}
	settle()
	// The saved views are read once the list lands (readViews): that read's
	// Bump is not the sync's.
	h.until("the saved views", func() bool { return h.app.mail.viewsKnown && !h.app.mail.viewCounts.loading })
	settle()
	id := accs[0].ID
	before := h.tt.Stats()
	h.app.onUI(func() { h.app.onEvent(events.Event{Type: events.SyncStarted, AccountID: id}) })
	settle()
	if !h.tt.HasText(i18n.T("shell.sync.syncing")) {
		t.Fatalf("no syncing status; texts %q", h.tt.Texts())
	}
	h.app.onUI(func() { h.app.onEvent(events.Event{Type: events.SyncFinished, AccountID: id}) })
	settle()
	if h.tt.HasText(i18n.T("shell.sync.syncing")) || !h.tt.HasText(h.app.syncedAgo()) {
		t.Fatalf("the status did not follow the sync's end; texts %q", h.tt.Texts())
	}
	// The sync status's chip is some 20 nodes; the sidebar alone is 200.
	if made := h.tt.Stats().Made - before.Made; made > 60 {
		t.Errorf("a sync's start and end made %d nodes, want at most 60", made)
	}
}

// While the window is hidden its minute signal, which moves the sync
// status's age on, stops, with no timer of the window's left for it; shown
// again, it moves on at once and ticks on.
func TestHiddenWindowStopsTheMinuteSignal(t *testing.T) {
	h, _ := mailHarness(t, []coretest.Option{coretest.WithoutAutoSync()}, "alice@example.com")
	h.inWindow = true
	for range 3 {
		h.drain()
		h.tt.Frame()
	}
	m := h.app.minute.Peek()
	h.tt.Advance(time.Minute)
	h.tt.Frame()
	if got := h.app.minute.Peek(); got != m+1 {
		t.Fatalf("shown, a minute moved the signal %d → %d, want one", m, got)
	}
	shownTimers := h.tt.Timers()
	h.tt.SetWindowHidden(true)
	h.tt.Frame()
	h.tt.Advance(time.Minute) // the tick due finds the window hidden
	h.tt.Frame()
	h.tt.Advance(3 * time.Minute)
	h.tt.Frame()
	if got := h.app.minute.Peek(); got != m+1 {
		t.Errorf("hidden, the signal moved %d → %d", m+1, got)
	}
	hiddenTimers := h.tt.Timers()
	if hiddenTimers >= shownTimers {
		t.Errorf("hidden, the window has %d timers, want fewer than the %d shown", hiddenTimers, shownTimers)
	}
	h.tt.SetWindowHidden(false)
	h.tt.Frame()
	if got := h.app.minute.Peek(); got != m+2 {
		t.Errorf("shown again, the signal is %d, want %d", got, m+2)
	}
	if got := h.tt.Timers(); got <= hiddenTimers {
		t.Errorf("shown again, the window has %d timers, want its minute's back", got)
	}
}
