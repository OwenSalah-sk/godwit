package theme

import (
	"sync"
	"sync/atomic"

	"github.com/egoist/mygo/style"
	"github.com/godwit-email/godwit/core"
	p "github.com/godwit-email/godwit/internal/palette"
)

// darkSpec is what a dark palette chooses; darkTokens derives the rest.
// Surfaces step up from Background (the panels: list, reader, pages) through
// Card (a settings section) and Raised (a dialog's panel) to Hover (a row
// under the pointer); Window is the chrome around the panels. The texts step
// down from Foreground through Subdued (what has been seen) to Muted
// (secondary) and Idle (disabled), each readable on every surface.
type darkSpec struct {
	Window, Sidebar, Background, Card, Raised, Hover style.Color
	Foreground, Subdued, Muted, Idle, Ring           style.Color
	Primary, PrimaryText                             style.Color
	Border, Input, DividerHover                      style.Color
	Unread                                           style.Color // optional override of status's Blue500 for unread indicators on lighter dark surfaces
	Popover                                          style.Color // the gray of popovers, menus and toasts under their blur
	WindowTint                                       float32     // Window's opacity over the window material; 0 leaves the system's alone
}

// darkSpecs are the palettes by name. Midnight is the dark appearance as it
// was before there was a choice: shadcn neutral's dark values. The others
// are gray, from Dim (Google's dark: background #1f1f1f, surfaces #282a2c,
// text #e3e3e3) to Slate (GitHub's dimmed: #22272e, #2d333b, #444c56), and
// keep their texts at WCAG AA (4.5:1) on every surface they sit on.
var darkSpecs = map[string]darkSpec{
	core.DarkMidnight: {
		Window: p.Mid(p.Neutral900, p.Neutral800).Color(), Sidebar: p.Neutral900.Color(), Background: p.Neutral950.Color(),
		Card: p.Neutral900.Color(), Raised: p.Neutral900.Color(), Hover: p.Neutral800.Color(),
		Foreground: p.Neutral50.Color(), Subdued: p.Neutral300.Color(), Muted: p.Neutral400.Color(), Idle: p.Neutral500.Color(), Ring: p.Neutral500.Color(),
		Primary: p.Neutral200.Color(), PrimaryText: p.Neutral900.Color(),
		Border: p.White.Color().Alpha(0.1), Input: p.White.Color().Alpha(0.15), DividerHover: p.Neutral700.Color(),
		Popover: p.MacMaterialDark.Color(),
	},
	core.DarkDim: {
		Window: style.Hex("#282828"), Sidebar: style.Hex("#262626"), Background: style.Hex("#1f1f1f"),
		Card: style.Hex("#262626"), Raised: style.Hex("#2b2b2b"), Hover: style.Hex("#333333"),
		Foreground: style.Hex("#e3e3e3"), Subdued: style.Hex("#c7c7c7"), Muted: style.Hex("#9e9e9e"), Idle: style.Hex("#7a7a7a"), Ring: style.Hex("#8c8c8c"),
		Primary: style.Hex("#e3e3e3"), PrimaryText: style.Hex("#1f1f1f"),
		Border: p.White.Color().Alpha(0.13), Input: p.White.Color().Alpha(0.19), DividerHover: style.Hex("#4a4a4a"),
		Popover:    style.Hex("#2f2f2f"),
		WindowTint: MaterialTint,
	},
	core.DarkGraphite: {
		Window: style.Hex("#353432"), Sidebar: style.Hex("#323130"), Background: style.Hex("#2b2a29"),
		Card: style.Hex("#323130"), Raised: style.Hex("#383735"), Hover: style.Hex("#403f3d"),
		Foreground: style.Hex("#ebe9e6"), Subdued: style.Hex("#cdcbc8"), Muted: style.Hex("#acaaa6"), Idle: style.Hex("#8b8985"), Ring: style.Hex("#96948f"),
		Primary: style.Hex("#ebe9e6"), PrimaryText: style.Hex("#2b2a29"),
		Border: p.White.Color().Alpha(0.12), Input: p.White.Color().Alpha(0.18), DividerHover: style.Hex("#575553"),
		Unread:     style.Hex("#3e8bff"),
		Popover:    style.Hex("#3a3937"),
		WindowTint: MaterialTint,
	},
	core.DarkSlate: {
		Window: style.Hex("#2d333b"), Sidebar: style.Hex("#2b3138"), Background: style.Hex("#22272e"),
		Card: style.Hex("#2b3138"), Raised: style.Hex("#313841"), Hover: style.Hex("#39414b"),
		Foreground: style.Hex("#c9d4df"), Subdued: style.Hex("#adbac7"), Muted: style.Hex("#a0adbc"), Idle: style.Hex("#7f8c99"), Ring: style.Hex("#768390"),
		Primary: style.Hex("#c9d4df"), PrimaryText: style.Hex("#22272e"),
		Border: style.Hex("#adbac7").Alpha(0.25), Input: style.Hex("#adbac7").Alpha(0.33), DividerHover: style.Hex("#545d68"),
		Unread:     style.Hex("#3e8bff"),
		Popover:    style.Hex("#323943"),
		WindowTint: MaterialTint,
	},
}

// darkSet is each palette's tokens, made once: Dark is read as views paint.
var darkSet = sync.OnceValue(func() map[string]Tokens {
	set := make(map[string]Tokens, len(darkSpecs))
	for name, spec := range darkSpecs {
		set[name] = darkTokens(name, spec)
	}
	return set
})

// DarkOf is the dark appearance in the named palette (core.DarkThemes);
// "" and a name not known are the default one, core.DefaultDarkTheme.
func DarkOf(name string) Tokens {
	set := darkSet()
	if t, ok := set[name]; ok {
		return t
	}
	return set[core.DefaultDarkTheme]
}

// darkTokens is the dark appearance in spec's palette. Alphas are shared:
// the faint edges and tints are white at the same opacities over any gray,
// the frosted materials the surfaces they cover at the design's opacities.
func darkTokens(name string, v darkSpec) Tokens {
	white := p.White.Color()
	t := Tokens{
		Dark: true, Variant: name,
		Window: v.Window, Sidebar: v.Sidebar, Background: v.Background, Foreground: v.Foreground, Subdued: v.Subdued, Muted: v.Muted,
		Border: v.Border, Input: v.Input, Ring: v.Ring, Idle: v.Idle, Outline: white.Alpha(0.05), DividerHover: v.DividerHover,
		MarkTile: white, OnSolid: white, FloatInset: white.Alpha(0.2), Raised: v.Raised, Card: v.Card,
		Scrim: p.Black.Color().Alpha(0.2), AlertScrim: v.Raised.Alpha(0.6),
		Primary: v.Primary, PrimaryText: v.PrimaryText,
		HoverTint: white.Alpha(0.08), Hover: v.Hover,
		GlassBg: v.Card.Alpha(0.70), GlassBorder: white.Alpha(0.15), GlassHover: v.Hover.Alpha(0.80),
		MaterialPopover: v.Popover.Alpha(0.8), MaterialDialog: v.Raised.Alpha(0.8), MaterialBar: v.Background.Alpha(0.85),
		WindowMaterial: style.Transparent,
	}
	if v.WindowTint > 0 {
		t.WindowMaterial = v.Window.Alpha(v.WindowTint)
	}
	t = status(t)
	if v.Unread.IsSet() {
		t.Unread = v.Unread
	}
	return t
}

// activeDark is the palette Dark gives, by name: set from the settings by
// ApplySettings (every window shares them), and core.DefaultDarkTheme before any is.
var activeDark atomic.Value

// SetDark makes the named palette the one Dark gives, as ApplySettings does
// from the settings; "" is the default palette.
func SetDark(name string) {
	activeDark.Store(DarkOf(name).Variant)
}

// ActiveDark is the name of the palette Dark gives.
func ActiveDark() string {
	if name, ok := activeDark.Load().(string); ok {
		return name
	}
	return core.DefaultDarkTheme
}

// Dark is the dark appearance in the palette in effect: the user's choice
// once a window has applied the settings, core.DefaultDarkTheme until then.
// DarkOf names one.
func Dark() Tokens { return DarkOf(ActiveDark()) }
