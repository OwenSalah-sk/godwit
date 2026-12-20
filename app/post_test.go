package app

import (
	"testing"

	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/internal/live"
)

// A function posted through onUI Bumps once, as live.Post does after it, in
// the window's next frame. onUI used to Bump again itself, which ran the
// Prepare functions and made every Page anew twice.
func TestOnUIBumpsOnce(t *testing.T) {
	h, _ := mailHarness(t, []coretest.Option{coretest.WithoutAutoSync()}, "alice@example.com")
	h.inWindow = true // as the app's window runs what the App posts
	for range 3 {
		h.drain()
		h.tt.Frame()
	}
	// A backend event landing meanwhile Bumps too: one quiet round of ten is enough.
	var bumps []uint64
	for range 10 {
		before := live.Rev()
		h.app.onUI(func() {})
		h.drain()
		h.tt.Frame()
		n := live.Rev() - before
		if bumps = append(bumps, n); n == 1 {
			return
		}
	}
	t.Fatalf("a posted function Bumped %v times in ten rounds, want one in at least one", bumps)
}
