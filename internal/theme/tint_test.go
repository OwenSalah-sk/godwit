package theme

import (
	"testing"

	"github.com/egoist/mygo/style"
)

// Tint is HoverTint's step in both appearances, as the palettes give it, and
// is worked out once per step: views call it as they are made.
func TestTintIsKept(t *testing.T) {
	for _, n := range []float32{0.5, 1, 1.5, 2, 3} {
		want := style.LightDark(Light().HoverTint.Alpha(n), Dark().HoverTint.Alpha(n))
		for range 2 {
			if got := Tint(n); got != want {
				t.Errorf("Tint(%v) is %v, want %v", n, got, want)
			}
		}
	}
	// A step made once comes from the kept colors, not the palettes.
	const n = 2.5
	kept := style.Color{}.Alpha(0.123)
	Tint(n)
	tints.Lock()
	tints.m[n] = kept
	tints.Unlock()
	t.Cleanup(func() {
		tints.Lock()
		delete(tints.m, n)
		tints.Unlock()
	})
	if got := Tint(n); got != kept {
		t.Errorf("Tint(%v) worked its color out again: %v, want the kept %v", n, got, kept)
	}
}

func BenchmarkTint(b *testing.B) {
	for range b.N {
		Tint(1.5)
	}
}
