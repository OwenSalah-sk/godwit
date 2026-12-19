package app

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/internal/live"
)

func TestPageSwitchClickAcrossRefresh(t *testing.T) {
	old := goos
	goos = "darwin" // The switch lives inside the sidebar on macOS.
	t.Cleanup(func() { goos = old })

	for _, tc := range []struct {
		from, target string
		want         Page
	}{
		{"联系人", "Wit", PageWit},
		{"Wit", "邮件", PageMail},
		{"邮件", "联系人", PageContacts},
	} {
		t.Run(tc.from, func(t *testing.T) {
			h, _ := withAccount(t)
			if tc.from != "邮件" {
				h.click(tc.from)
			}
			r, ok := h.tt.Find(tc.target)
			if !ok {
				t.Fatalf("no %q", tc.target)
			}
			pt := ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2}
			h.tt.MoveTo(pt)
			h.tt.Press(pt, 0)
			if tc.from == "邮件" {
				h.app.accounts[0].Alias = "Work" // invalidate the mail sidebar key
			}
			live.Bump()
			h.tt.Frame()
			h.tt.Release(pt)
			if got := h.app.route.Page; got != tc.want {
				t.Fatalf("click on %q opened page %d, want %d", tc.target, got, tc.want)
			}
		})
	}
}
