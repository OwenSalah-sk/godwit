package app

import (
	"strings"
	"testing"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// themeLooks are the appearances the renders cover: the light one, then each dark palette.
var themeLooks = []struct{ name, mode, dark string }{
	{"light", "light", core.DarkDim},
	{"midnight", "dark", core.DarkMidnight},
	{"dim", "dark", core.DarkDim},
	{"graphite", "dark", core.DarkGraphite},
	{"slate", "dark", core.DarkSlate},
}

// TestThemeVariantsRender draws the mail page (sidebar, list, reader) and the general settings page in the light appearance and in each dark palette,
// and checks that the panes are in the palette's colors: the sidebar on the window's, the list and the reader on the panel's.
// GODWIT_SHOTS=<dir> saves the pictures there.
func TestThemeVariantsRender(t *testing.T) {
	for _, c := range themeLooks {
		t.Run(c.name, func(t *testing.T) {
			prev := theme.ActiveDark()
			t.Cleanup(func() { theme.SetDark(prev) })
			var acc core.Account
			h := newHarness(t, func(e *coretest.Env) { acc = e.AddAccount(t, "alice@example.com") })
			h.until("initial load", func() bool { return h.app.loaded })
			h.env.Deliver(t, acc.ID, "INBOX", coretest.Msg("Carol <carol@example.com>", acc.Email, "Quarterly planning", "Can we move the planning call to Thursday?"))
			h.env.Deliver(t, acc.ID, "INBOX", coretest.Msg("Dave <dave@example.com>", acc.Email, "Invoice 2041", "The invoice is attached."))
			m := h.deliverOne(acc, coretest.Msg("Bob <bob@example.com>", acc.Email, "Lunch on Friday?", "Are you free for lunch on Friday? There is a new place near the office."))
			h.waitMail("the list", func() bool { return h.tt.HasText("Quarterly planning") && h.tt.HasText("Invoice 2041") })
			st := h.app.settings
			st.Theme, st.DarkTheme = c.mode, c.dark
			h.app.changeSettings(st)
			live.Bump()
			h.tt.Frame()
			h.openThread(m.ThreadID)
			h.seeBody(m.ID)
			h.tt.Frame()
			shoot(t, h.tt, "mail-"+c.name+".png")

			tok := theme.Light()
			if c.mode == "dark" {
				tok = theme.DarkOf(c.dark)
			}
			img := h.tt.Image()
			pane, ok := h.tt.Find("Lunch on Friday?")
			if !ok {
				t.Fatalf("no reader subject in %q", h.tt.Texts())
			}
			for name, at := range map[string]struct {
				x, y int
				want [3]uint8
			}{
				"the window beside the sidebar's rows": {8, 800, [3]uint8{tok.Window.SRGB().R, tok.Window.SRGB().G, tok.Window.SRGB().B}},
				"the list pane under its rows":         {430, 700, [3]uint8{tok.Background.SRGB().R, tok.Background.SRGB().G, tok.Background.SRGB().B}},
				"the reader pane":                      {int(pane.X) + 4, int(pane.Y) - 4, [3]uint8{tok.Background.SRGB().R, tok.Background.SRGB().G, tok.Background.SRGB().B}},
			} {
				got := img.RGBAAt(at.x, at.y)
				if d := max(diff(got.R, at.want[0]), diff(got.G, at.want[1]), diff(got.B, at.want[2])); d > 3 {
					t.Errorf("%s at (%d,%d) is %v, want %v", name, at.x, at.y, got, at.want)
				}
			}

			h.openSettings("general")
			h.see("深色主题")
			h.tt.Frame()
			shoot(t, h.tt, "settings-"+c.name+".png")
		})
	}
}

// TestDarkThemePickerAppliesLive: choosing a palette in Settings › General saves it and repaints the open
// window at once, with no restart; the picker marks the one in effect, and the system tile follows it.
func TestDarkThemePickerAppliesLive(t *testing.T) {
	prev := theme.ActiveDark()
	t.Cleanup(func() { theme.SetDark(prev) })
	h, _ := withAccount(t)
	st := h.app.settings
	st.Theme = "dark"
	h.app.changeSettings(st)
	live.Bump()
	h.openSettings("general")
	h.see(i18n.T("settings.dark_theme"))
	panel := func() [3]uint8 { c := h.tt.Image().RGBAAt(1200, 400); return [3]uint8{c.R, c.G, c.B} }
	rgb := func(c theme.Tokens) [3]uint8 { b := c.Background.SRGB(); return [3]uint8{b.R, b.G, b.B} }
	if got, want := panel(), rgb(theme.DarkOf(core.DefaultDarkTheme)); got != want {
		t.Fatalf("a new install's page is %v, want the default palette's %v", got, want)
	}
	for _, c := range []struct{ name, label string }{{core.DarkGraphite, "石墨"}, {core.DarkMidnight, "午夜"}, {core.DarkSlate, "板岩"}, {core.DarkDim, "柔灰"}} {
		h.click(c.label)
		h.until("the "+c.name+" palette shows", func() bool { return h.app.settings.DarkTheme == c.name && panel() == rgb(theme.DarkOf(c.name)) })
		h.until("the "+c.name+" palette is saved", func() bool {
			saved, err := h.env.Svc.GetSettings(t.Context())
			return err == nil && saved.DarkTheme == c.name
		})
		if got := theme.ActiveDark(); got != c.name {
			t.Errorf("after choosing %s the palette in effect is %s", c.name, got)
		}
	}
}

// TestNoUntrackedThemeReads: the mail and settings pages, made as in a window, read no signal of the theme
// outside a binding (MyGo reports one as a warning at startup: it is read once and never again). Of is
// called in every view's body, so one read there is thousands.
func TestNoUntrackedThemeReads(t *testing.T) {
	prev := theme.ActiveDark()
	t.Cleanup(func() { theme.SetDark(prev) })
	var acc core.Account
	h := newHarness(t, func(e *coretest.Env) { acc = e.AddAccount(t, "alice@example.com") })
	h.until("initial load", func() bool { return h.app.loaded })
	m := h.deliverOne(acc, coretest.Msg("Bob <bob@example.com>", acc.Email, "Lunch on Friday?", "Are you free for lunch?"))
	h.openThread(m.ThreadID)
	h.seeBody(m.ID)
	h.openSettings("general")
	h.tt.Frame()
	for _, at := range h.tt.Untracked() {
		if strings.Contains(at, "/internal/theme/") {
			t.Errorf("a signal is read outside a binding in the theme package: %s", at)
		}
	}
}
