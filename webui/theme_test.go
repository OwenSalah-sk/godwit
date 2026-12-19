package webui

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/internal/theme"
)

func TestThemeVars(t *testing.T) {
	l := theme.Light()
	v := ThemeVars(l)
	ink := func(t theme.Tokens) string { // shadows are in the appearance's ShadowInk, as kit.Elevate's
		c := t.ShadowInk()
		return fmt.Sprintf("rgb(%d %d %d / ", c.R, c.G, c.B)
	}
	lk := ink(l)
	want := map[string]string{
		"--background": css(l.Background), "--foreground": css(l.Foreground),
		"--card": css(l.Background), "--card-foreground": css(l.Foreground),
		"--popover": css(l.MaterialPopover), "--popover-foreground": css(l.Foreground),
		"--primary": css(l.Primary), "--primary-foreground": css(l.PrimaryText),
		"--secondary": css(l.Hover), "--secondary-foreground": css(l.Foreground),
		"--muted": css(l.Hover), "--muted-foreground": css(l.Muted),
		"--accent": css(l.Hover), "--accent-foreground": css(l.Foreground),
		"--destructive": css(l.Danger), "--destructive-foreground": css(l.OnSolid),
		"--border": css(l.Border), "--input": css(l.Input), "--ring": css(l.Ring),
		"--radius": "8px",
		"--ins-bg": css(l.InsBg), "--ins-text": css(l.InsText),
		"--del-bg": css(l.DelBg), "--del-text": css(l.DelText),
		"--sidebar":    css(l.Sidebar),
		"--warning-bg": css(l.WarningBg), "--warning-border": css(l.WarningBorder), "--warning-text": css(l.WarningText),
		"--info-bg": css(l.InfoBg), "--info-border": css(l.InfoBorder), "--info-text": css(l.InfoText),
		"--success-bg": css(l.SuccessBg), "--success-border": css(l.SuccessBorder), "--success-text": css(l.SuccessText),
		"--danger-bg": css(l.DangerBg), "--danger-border": css(l.DangerBorder), "--danger-text": css(l.DangerText),
		"--hover-tint": css(l.HoverTint), "--idle": css(l.Idle),
		"--shadow-float": "0 0px 0px 1px " + lk + "0.039), 0 2px 8px 0px " + lk + "0.039), 0 4px 80px 8px " + lk + "0.024)",
		"--window":       css(l.Window), "--shadow-xs": "0 1px 2px 0px " + lk + "0.050)",
		"--window-material": css(l.Window.Alpha(theme.MaterialTint)),
		"--glass-bg":        css(l.GlassBg),
		"--glass-border":    css(l.GlassBorder),
		"--glass-hover":     css(l.GlassHover),
		"--raised":          css(l.Raised),
		"--scrim":           "rgb(0 0 0 / 0.200)", "--alert-scrim": css(l.AlertScrim),
		"--shadow-dialog":    "0 25px 50px -12px " + lk + "0.250)",
		"--material-popover": css(l.MaterialPopover), "--material-dialog": css(l.MaterialDialog), "--material-bar": css(l.MaterialBar),
		"--material-blur": "25px", "--toast-width": "360px",
		"--shadow-popover": "0 8px 40px 0px " + lk + "0.160), 0 1px 3px 0px " + lk + "0.080)",
		"--dialog-sm":      "440px", "--dialog-md": "560px", "--dialog-lg": "640px",
		"--dialog-centre": "40vh", "--dialog-min-top": "32px",
	}
	for i, name := range theme.LabelNames {
		c := l.Labels[i]
		want["--label-"+name+"-dot"], want["--label-"+name+"-fill"] = css(c.Dot), css(c.Fill)
		want["--label-"+name+"-edge"], want["--label-"+name+"-text"] = css(c.Edge), css(c.Text)
	}
	for k, w := range want {
		if v[k] != w {
			t.Errorf("%s = %q, want %q", k, v[k], w)
		}
	}
	if got, want := ThemeVars(theme.Dark())["--shadow-float"], "inset 0 0 1px "+css(theme.Dark().FloatInset); got != want {
		t.Errorf("dark --shadow-float = %q, want %q", got, want)
	}
	if got, want := ThemeVars(theme.Dark())["--shadow-xs"], "0 1px 2px 0px "+ink(theme.Dark())+"0.050)"; got != want {
		t.Errorf("dark --shadow-xs = %q, want %q", got, want)
	}
	// Text on the red fill stays white in the dark, where PrimaryText is near-black.
	if got := ThemeVars(theme.Dark())["--destructive-foreground"]; got != v["--destructive-foreground"] {
		t.Errorf("dark --destructive-foreground = %q, want the light's %q", got, v["--destructive-foreground"])
	}
	// A byte alpha of 128 reads as 0.502.
	if got := css(s.RGBA(10, 20, 30, 128.0/255)); got != "rgb(10 20 30 / 0.502)" {
		t.Errorf("css = %q", got)
	}
	if got := css(s.RGB(1, 2, 3)); got != "rgb(1 2 3 / 1)" {
		t.Errorf("css opaque = %q", got)
	}
}

func TestThemeOf(t *testing.T) {
	st := core.Settings{}
	st.Theme, st.FontSize, st.BodyFontSize = "dark", 15, 17
	got := ThemeOf(st)
	if got.Mode != "dark" || got.FontSize != 15 || got.BodyFontSize != 17 {
		t.Errorf("mode/font/body = %q/%v/%v", got.Mode, got.FontSize, got.BodyFontSize)
	}
	if got.Light["--background"] == got.Dark["--background"] {
		t.Error("light and dark backgrounds are equal")
	}
}

// TestPreviewThemeInSync: the page preview's theme.json is ThemeOf's for the default settings at font
// size 14, as web/src/preview/README.md says. UPDATE_PREVIEW_THEME=1 writes it.
func TestPreviewThemeInSync(t *testing.T) {
	th := ThemeOf(core.Settings{Theme: "system", DarkTheme: core.DefaultDarkTheme, FontSize: 14, BodyFontSize: 14})
	want, err := json.MarshalIndent(map[string]any{"bodyFontSize": th.BodyFontSize, "dark": th.Dark, "fontSize": th.FontSize, "light": th.Light}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	want = append(want, '\n')
	const file = "../web/src/preview/theme.json"
	if os.Getenv("UPDATE_PREVIEW_THEME") != "" {
		if err := os.WriteFile(file, want, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if strings.ReplaceAll(string(got), "\r\n", "\n") != string(want) { // a Windows checkout has CRLF
		t.Errorf("%s is not ThemeOf's for the default settings: run UPDATE_PREVIEW_THEME=1 go test ./webui -run TestPreviewThemeInSync", file)
	}
}

// TestThemeOfDarkTheme: the dark variables are the chosen palette's, and the light ones do not change with it.
func TestThemeOfDarkTheme(t *testing.T) {
	st := core.Settings{Theme: "system", FontSize: 14}
	st.DarkTheme = core.DarkMidnight
	base := ThemeOf(st)
	seen := map[string]string{}
	for _, name := range core.DarkThemes {
		st.DarkTheme = name
		got, d := ThemeOf(st), theme.DarkOf(name)
		if got.Dark["--background"] != css(d.Background) || got.Dark["--window-material"] != windowMaterial(d) || got.Dark["--raised"] != css(d.Raised) {
			t.Errorf("%s: --background %s, --window-material %s, --raised %s", name, got.Dark["--background"], got.Dark["--window-material"], got.Dark["--raised"])
		}
		for k, v := range ThemeVars(d) {
			if got.Dark[k] != v {
				t.Errorf("%s: %s = %q, want %q", name, k, got.Dark[k], v)
			}
		}
		// applyTheme clears the keys of the theme it is given: a palette must set the very keys the last did.
		if len(got.Dark) != len(base.Dark) || len(got.Dark) != len(got.Light) {
			t.Errorf("%s sets %d dark variables, Midnight %d, light %d", name, len(got.Dark), len(base.Dark), len(got.Light))
		}
		for k := range base.Dark {
			if _, ok := got.Dark[k]; !ok {
				t.Errorf("%s does not set %s", name, k)
			}
		}
		for k, v := range base.Light {
			if got.Light[k] != v {
				t.Errorf("%s: light %s = %q changed from %q", name, k, got.Light[k], v)
			}
		}
		if prev, dup := seen[got.Dark["--background"]]; dup {
			t.Errorf("%s and %s share a --background", name, prev)
		}
		seen[got.Dark["--background"]] = name
	}
	if got := ThemeOf(core.Settings{Theme: "dark"}).Dark["--background"]; got != css(theme.DarkOf(core.DefaultDarkTheme).Background) {
		t.Errorf("no DarkTheme is %s, want the default's", got)
	}
	if got := ThemeVars(theme.DarkOf(core.DarkMidnight))["--window-material"]; got != "transparent" {
		t.Errorf("Midnight --window-material = %q, want transparent", got)
	}
	if got := ThemeVars(theme.DarkOf(core.DarkDim))["--window-material"]; got != css(theme.DarkOf(core.DarkDim).Window.Alpha(theme.MaterialTint)) {
		t.Errorf("Dim --window-material = %q", got)
	}
}

// TestStylesDarkIsTheDefaultPalette: the .dark block of web/src/shared/styles.css, what a page shows before
// applyTheme sets the user's palette, has the default dark theme's colors (the ones it writes as #rrggbb).
func TestStylesDarkIsTheDefaultPalette(t *testing.T) {
	css_, err := os.ReadFile("../web/src/shared/styles.css")
	if err != nil {
		t.Fatal(err)
	}
	block := regexp.MustCompile(`(?s)\n\.dark \{(.*?)\n\}`).FindSubmatch(css_)
	if block == nil {
		t.Fatal("no .dark block in styles.css")
	}
	vars := ThemeVars(theme.DarkOf(core.DefaultDarkTheme))
	n := 0
	for _, m := range regexp.MustCompile(`(--[a-z-]+): #([0-9a-f]{6});`).FindAllSubmatch(block[1], -1) {
		hex, _ := strconv.ParseUint(string(m[2]), 16, 32)
		got, ok := vars[string(m[1])]
		if !ok {
			continue // a variable only the stylesheet sets (the sidebar's)
		}
		want := fmt.Sprintf("rgb(%d %d %d / ", hex>>16, hex>>8&0xff, hex&0xff) // the channels: the palette may add a translucency (--popover's)
		if !strings.HasPrefix(got, want) {
			t.Errorf("styles.css .dark: %s is #%s, the %s palette's is %s: update styles.css", m[1], m[2], core.DefaultDarkTheme, got)
		}
		n++
	}
	if n < 8 {
		t.Errorf("only %d of the .dark block's hex colors are ThemeVars': did its form change?", n)
	}
}
