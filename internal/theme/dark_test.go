package theme

import (
	"math"
	"reflect"
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/godwit-email/godwit/core"
	p "github.com/godwit-email/godwit/internal/palette"
)

// useDark makes name the palette Dark gives for the test, then puts back the one before.
func useDark(t *testing.T, name string) {
	t.Helper()
	prev := ActiveDark()
	SetDark(name)
	t.Cleanup(func() { SetDark(prev) })
}

// legacyDark is Dark as it was before the dark palettes: Midnight must stay it, token for token.
func legacyDark() Tokens {
	return status(Tokens{
		Dark:   true,
		Window: p.Mid(p.Neutral900, p.Neutral800).Color(), Sidebar: p.Neutral900.Color(),
		Background: p.Neutral950.Color(), Foreground: p.Neutral50.Color(), Subdued: p.Neutral300.Color(), Muted: p.Neutral400.Color(),
		Border: p.White.Color().Alpha(0.1), Input: p.White.Color().Alpha(0.15), Ring: p.Neutral500.Color(), Idle: p.Neutral500.Color(), Outline: p.White.Color().Alpha(0.05), DividerHover: p.Neutral700.Color(), MarkTile: p.White.Color(), OnSolid: p.White.Color(), FloatInset: p.White.Color().Alpha(0.2), Raised: p.Neutral900.Color(), Card: p.Neutral900.Color(), Scrim: p.Black.Color().Alpha(0.2), AlertScrim: p.Neutral900.Color().Alpha(0.6),
		Primary: p.Neutral200.Color(), PrimaryText: p.Neutral900.Color(),
		HoverTint: p.White.Color().Alpha(0.08),
		Hover:     p.Neutral800.Color(),
		GlassBg:   p.Neutral900.Color().Alpha(0.70), GlassBorder: p.White.Color().Alpha(0.15), GlassHover: p.Neutral800.Color().Alpha(0.80),
		MaterialPopover: p.MacMaterialDark.Color().Alpha(0.8), MaterialDialog: p.Neutral900.Color().Alpha(0.8), MaterialBar: p.Neutral950.Color().Alpha(0.85),
	})
}

func TestMidnightIsTheDarkAppearanceAsItWas(t *testing.T) {
	want := legacyDark()
	want.Variant, want.WindowMaterial = core.DarkMidnight, style.Transparent // what the palettes added
	if got := DarkOf(core.DarkMidnight); got != want {
		t.Errorf("Midnight = %+v, want %+v", got, want)
	}
}

// opaque is c over base, in sRGB.
func opaque(c, base style.Color) style.Color { return c.SRGB().Over(base.SRGB()).SRGB() }

func wcagLuminance(c style.Color) float64 {
	lin := func(v uint8) float64 {
		s := float64(v) / 255
		if s <= 0.04045 {
			return s / 12.92
		}
		return math.Pow((s+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(c.R) + 0.7152*lin(c.G) + 0.0722*lin(c.B)
}

// wcagContrast is WCAG's ratio of fg, over bg when it is translucent, to bg.
func wcagContrast(fg, bg style.Color) float64 {
	a, b := wcagLuminance(opaque(fg, bg)), wcagLuminance(bg.SRGB())
	return (math.Max(a, b) + 0.05) / (math.Min(a, b) + 0.05)
}

// TestDarkVariantsSetEveryToken: no palette leaves a color, a size or a label color unset.
func TestDarkVariantsSetEveryToken(t *testing.T) {
	for _, name := range core.DarkThemes {
		d := DarkOf(name)
		if !d.Dark || d.Variant != name {
			t.Errorf("%s: Dark %v, Variant %q", name, d.Dark, d.Variant)
		}
		v := reflect.ValueOf(d)
		for i := range v.NumField() {
			f, field := v.Field(i), v.Type().Field(i)
			switch c := f.Interface().(type) {
			case style.Color:
				if !c.IsSet() {
					t.Errorf("%s: %s is not set", name, field.Name)
				}
			case float32, string, bool:
				if f.IsZero() && field.Name != "Variant" && field.Name != "Dark" {
					t.Errorf("%s: %s is zero", name, field.Name)
				}
			}
		}
		for i, l := range d.Labels {
			if !l.Dot.IsSet() || !l.Fill.IsSet() || !l.Edge.IsSet() || !l.Text.IsSet() {
				t.Errorf("%s: label %s has an unset color", name, LabelNames[i])
			}
		}
	}
}

// TestDarkVariantsDiffer: each palette has its own surfaces, and Light has none of a variant.
func TestDarkVariantsDiffer(t *testing.T) {
	seen := map[style.Color]string{}
	for _, name := range core.DarkThemes {
		bg := DarkOf(name).Background
		if prev, dup := seen[bg]; dup {
			t.Errorf("%s and %s share a Background %v", name, prev, bg)
		}
		seen[bg] = name
	}
	if Light().Variant != "" {
		t.Errorf("Light().Variant = %q", Light().Variant)
	}
	for name, want := range map[string]string{"": core.DefaultDarkTheme, "nonsense": core.DefaultDarkTheme, core.DarkSlate: core.DarkSlate} {
		if got := DarkOf(name).Variant; got != want {
			t.Errorf("DarkOf(%q) is %q, want %q", name, got, want)
		}
	}
}

// TestDarkContrast: each palette's texts are readable on the surfaces they sit on: body text,
// the seen-mail text, and secondary text at WCAG AA's 4.5:1 on every surface including Hover
// and Popover; unread indicators at 3:1 on Background and Hover.
func TestDarkContrast(t *testing.T) {
	for _, name := range core.DarkThemes {
		d := DarkOf(name)
		surfaces := map[string]style.Color{"Window": d.Window, "Sidebar": d.Sidebar, "Background": d.Background, "Card": d.Card, "Raised": d.Raised, "Hover": d.Hover, "Popover": d.MaterialPopover}
		for sn, bg := range surfaces {
			for tn, fg := range map[string]style.Color{"Foreground": d.Foreground, "Subdued": d.Subdued, "Muted": d.Muted} {
				if got := wcagContrast(fg, bg); got < 4.5 {
					t.Errorf("%s: %s on %s is %.2f:1, want at least 4.5", name, tn, sn, got)
				}
			}
		}
		pairs := map[string][3]any{
			"PrimaryText on Primary": {d.PrimaryText, d.Primary, 4.5},
			"Idle on Background":     {d.Idle, d.Background, 3.0},
			"Idle on Card":           {d.Idle, d.Card, 3.0},
			"Ring on Background":     {d.Ring, d.Background, 3.0},
			"Unread on Background":   {d.Unread, d.Background, 3.0},
			"Unread on Hover":        {d.Unread, d.Hover, 3.0},
			"Primary on Background":  {d.Primary, d.Background, 4.5},
			"WarningText":            {d.WarningText, d.WarningBg, 4.5},
			"DangerText":             {d.DangerText, d.DangerBg, 4.5},
			"SuccessText":            {d.SuccessText, d.SuccessBg, 4.5},
			"InfoText":               {d.InfoText, d.InfoBg, 4.5},
			"InsText":                {d.InsText, d.InsBg, 4.5},
			"DelText":                {d.DelText, d.DelBg, 4.5},
			"HighlightText":          {d.HighlightText, d.Highlight, 4.5},
		}
		for n, c := range pairs {
			if got := wcagContrast(c[0].(style.Color), c[1].(style.Color)); got < c[2].(float64) {
				t.Errorf("%s: %s is %.2f:1, want at least %.1f", name, n, got, c[2])
			}
		}
		for i, l := range d.Labels {
			if got := wcagContrast(l.Text, l.Fill); got < 4.5 {
				t.Errorf("%s: label %s text on its fill is %.2f:1", name, LabelNames[i], got)
			}
			if got := wcagContrast(l.Text, d.Background); got < 4.5 {
				t.Errorf("%s: label %s text on Background is %.2f:1", name, LabelNames[i], got)
			}
		}
	}
}

// TestDarkSurfacesStep: Card, Raised and Window stand off Background and a Hover off the surfaces it
// lights, and a border shows without shouting.
func TestDarkSurfacesStep(t *testing.T) {
	for _, name := range core.DarkThemes {
		d := DarkOf(name)
		for n, c := range map[string][3]style.Color{
			"Window over Background": {d.Window, d.Background}, "Card over Background": {d.Card, d.Background},
			"Raised over Background": {d.Raised, d.Background}, "Hover over Card": {d.Hover, d.Card}, "Hover over Raised": {d.Hover, d.Raised},
		} {
			if got := wcagContrast(c[0], c[1]); got < 1.05 {
				t.Errorf("%s: %s is %.3f:1, want a step of at least 1.05", name, n, got)
			}
		}
		for _, surface := range []style.Color{d.Background, d.Card, d.Raised} {
			bg, in := wcagContrast(opaque(d.Border, surface), surface), wcagContrast(opaque(d.Input, surface), surface)
			if bg < 1.2 || bg > 2.2 {
				t.Errorf("%s: a border on %v is %.2f:1, want visible (1.2) but quiet (2.2)", name, surface, bg)
			}
			if in < bg {
				t.Errorf("%s: an input edge (%.2f:1) is weaker than a border (%.2f:1) on %v", name, in, bg, surface)
			}
		}
		// The frosted materials keep the palette's own surfaces, the window tint the Window's color.
		if m := d.MaterialBar; (m.R != d.Background.SRGB().R || m.G != d.Background.SRGB().G || m.B != d.Background.SRGB().B) && !m.Themed() {
			t.Errorf("%s: MaterialBar %v is not Background", name, m)
		}
		if name == core.DarkMidnight {
			if d.WindowMaterial != style.Transparent {
				t.Errorf("Midnight leaves the window material clear, has %v", d.WindowMaterial)
			}
		} else if w := d.WindowMaterial; w.A == 0 || w.A == 255 {
			t.Errorf("%s: WindowMaterial %v is not a translucent tint", name, w)
		}
	}
	if w := Light().WindowMaterial; w != p.Neutral50.Color().Alpha(MaterialTint) {
		t.Errorf("Light WindowMaterial %v", w)
	}
}

func TestFromSettingsPicksDarkTheme(t *testing.T) {
	for _, name := range core.DarkThemes {
		st := core.Settings{Theme: "dark", DarkTheme: name}
		if got := FromSettings(st, false); got != DarkOf(name) {
			t.Errorf("Theme dark, DarkTheme %s: Variant %q", name, got.Variant)
		}
		st.Theme = "system"
		if got := FromSettings(st, true); got != DarkOf(name) {
			t.Errorf("Theme system over a dark system, DarkTheme %s: Variant %q", name, got.Variant)
		}
		if got := FromSettings(st, false); got != Light() && got.Dark {
			t.Errorf("Theme system over a light system is dark in %s", name)
		}
		st.Theme = "light"
		if got := FromSettings(st, true); got.Dark || got.Variant != "" {
			t.Errorf("Theme light is dark (%q) in %s", got.Variant, name)
		}
	}
	if got := FromSettings(core.Settings{Theme: "dark"}, false).Variant; got != core.DefaultDarkTheme {
		t.Errorf("no DarkTheme is %q, want the default %q", got, core.DefaultDarkTheme)
	}
}

// TestSetDarkGivesDark: Dark is the palette last set, core.DefaultDarkTheme before any.
func TestSetDarkGivesDark(t *testing.T) {
	for _, name := range core.DarkThemes {
		useDark(t, name)
		if got := Dark(); got != DarkOf(name) || ActiveDark() != name {
			t.Errorf("after SetDark(%q) Dark is %q", name, got.Variant)
		}
	}
	useDark(t, "")
	if ActiveDark() != core.DefaultDarkTheme {
		t.Errorf("SetDark(\"\") is %q, want the default", ActiveDark())
	}
}
