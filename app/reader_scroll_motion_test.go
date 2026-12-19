package app

import (
	"testing"

	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
	"github.com/stretchr/testify/require"
)

func TestReaderSenderScrollMotion(t *testing.T) {
	h, acc, _ := aiHarness(t, false, noAuto)
	msgs := h.thread2(acc)
	h.openThread(msgs[0].ThreadID)
	v := h.seeBody(msgs[1].ID)
	h.app.BodyHeight(v, msgs[1].ID, 2000)
	live.Bump()
	h.tt.Frame()
	h.tt.Advance(2 * theme.MotionBase)

	// Find returns the avatar, which shares the sender's label. Measure the
	// actual first row of ink of the Latin sender name just to its right.
	positions := func() [2]int {
		img := h.tt.Image()
		var ys [2]int
		for i, sender := range []string{"bob@example.com", "carol@example.com"} {
			avatar, ok := h.tt.Find(sender)
			require.True(t, ok, sender)
			for y := int(avatar.Y); y < int(avatar.Y+avatar.H) && ys[i] == 0; y++ {
				for x := int(avatar.X+avatar.W) + 6; x < int(avatar.X+avatar.W)+70; x++ {
					if img.RGBAAt(x, y).G < 128 {
						ys[i] = y
						break
					}
				}
			}
			require.NotZero(t, ys[i], sender)
		}
		return ys
	}
	before := positions()
	row, ok := h.tt.Find("first words")
	require.True(t, ok)
	// A new snippet arriving during scrolling must not start a name transition.
	for i := range 3 {
		h.app.mail.reader.msgs[0].Snippet = "first words" + string(rune('a'+i))
		live.Bump()
		h.tt.Scroll(row.Center(), 0, 4)
		h.tt.Frame()
	}
	after := positions()
	moved, ok := h.tt.Find("first wordsc")
	require.True(t, ok)
	t.Logf("sender ink Y (folded, open): %v -> %v; snippet moved %g", before, after, row.Y-moved.Y)
	require.InDelta(t, 12, row.Y-moved.Y, 1)
	for i, state := range []string{"folded", "open"} {
		require.InDelta(t, row.Y-moved.Y, before[i]-after[i], 1, state)
	}
}
