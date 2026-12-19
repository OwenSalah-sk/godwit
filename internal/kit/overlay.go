package kit

import (
	"sync"
	"time"

	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/style"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"
	"github.com/godwit-email/godwit/internal/theme"
)

// DialogSize is a dialog's width: DialogMd for a form, DialogSm for a
// confirmation, DialogLg for a larger form.
type DialogSize uint8

const (
	DialogMd DialogSize = iota
	DialogSm
	DialogLg
)

// DialogOpts are a dialog's size, the muted line under its title, the label
// of its close button, and Danger, which tints the footer for a confirmation.
// Alert makes it one question (confirm, delete, open a link): the alert
// backdrop and no close button, Cancel, Escape or a click outside closing it.
// Top keeps it near the window's top instead of above centre, for a form
// whose height changes as it is used (steps, results): it grows down.
type DialogOpts struct {
	Size               DialogSize
	Desc, Close        string
	Danger, Alert, Top bool
	// KeepOnOutside makes the backdrop absorb clicks so a form survives a stray press.
	KeepOnOutside bool
	// DescText is a description that changes, followed, in place of Desc.
	DescText func() string
	// DescStyle restyles the description, as a readout that turns Danger.
	DescStyle func(ui.Element)
}

// Dialog is a modal panel anchored near the top: a header with the title, the
// description and a close button, a scrolling body, and a footer bar holding
// footer's buttons at the end. body and footer may be nil. Escape, a click
// outside and the close button close it.
func Dialog(open *ui.Signal[bool], title string, o DialogOpts, body, footer func()) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	width, maxH := float32(theme.SheetWidth), float32(theme.SheetMaxHeight)
	switch o.Size {
	case DialogSm:
		width = theme.DialogSmWidth
	case DialogLg:
		width, maxH = theme.DialogWideWidth, theme.DialogWideMax
	}
	scrim := t.Scrim
	if o.Alert {
		scrim = t.AlertScrim
	}
	countOpen(open, dialogs)
	countFrost(open)
	ui.DialogBase(open, func(backdrop, panel ui.Element) {
		backdrop.Style(s.Background(scrim), fade(theme.MotionBase))
		if o.KeepOnOutside {
			backdrop.OnClick(func() {})
		}
		if o.Top {
			backdrop.Style(s.Justify(s.Start), s.Padding(theme.DialogTop, 0, 0, 0))
		} else {
			aboveCentre(backdrop, panel)
		}
		panel.Style(rise(theme.MotionBase), s.LineHeight(theme.LineUI), s.Width(width), s.MaxHeight(maxH), s.Radius(t.Radius.X2l), s.Overflow(s.Clip), s.BorderWidth(theme.Hairline), s.BorderColor(t.GlassBorder))
		glassPanel(panel, open)
		Elevate(panel, theme.ShadowX2l)
		header := ui.Row().Style(s.NoShrink(true), s.Align(s.Start), s.Gap(th.Space(4)), s.Padding(th.Space(4)))
		if body != nil {
			header.Style(s.Padding(th.Space(4), th.Space(4), th.Space(4)-theme.RingWidth, th.Space(4)))
		}
		header.Children(func() {
			ui.Column().Style(s.Grow(1), s.Shrink(1), s.Gap(th.Space(1))).Children(func() {
				Text(title, t.Text.Base).Style(s.FontWeight(600))
				var d ui.Element
				switch {
				case o.DescText != nil:
					d = ui.Text(o.DescText)
				case o.Desc != "":
					d = ui.Text(o.Desc)
				}
				if d != (ui.Element{}) {
					d.Style(s.TextColor(t.Muted))
					if o.DescStyle != nil {
						o.DescStyle(d)
					}
				}
			})
			if !o.Alert {
				// Into the corner: the button's own padding keeps the glyph in line with the title.
				IconButton("x", o.Close, ButtonOpts{Variant: Ghost, Size: SizeSm}).Style(s.Margin(-th.Space(2), -th.Space(2), 0, 0)).OnClick(func() { open.Set(false) })
			}
		})
		if body != nil {
			ui.ScrollView().Style(s.Shrink(1)).Children(func() {
				// Keep the first field's outer ring inside the viewport, without moving the content.
				ui.Column().Style(s.Padding(theme.RingWidth, th.Space(4), th.Space(4), th.Space(4)), s.Gap(th.Space(4))).Children(body)
			})
		}
		if footer != nil {
			bar := ui.Row().Style(s.NoShrink(true), s.Gap(th.Space(2)), s.Align(s.Center), s.Justify(s.End), s.Padding(th.Space(3), th.Space(4)), s.BorderColor(t.Border), s.Background(t.Sidebar), s.BorderWidth(theme.Hairline, 0, 0, 0))
			if o.Danger {
				bar.Style(s.BorderColor(t.DangerBorder), s.Background(t.DangerBg))
			}
			bar.Children(footer)
		}
	})
}

// aboveCentre sets panel a little above the middle of backdrop: its centre
// at 40% of the window, yet at least 32 below the top. It follows the
// window's height and the panel's as they change.
func aboveCentre(backdrop, panel ui.Element) {
	size, ph := ui.Current().Size(), panel.Size()
	backdrop.Style(s.Dynamic(func() s.Attr {
		h, p := size.Get().Height, ph.Get().Height
		lift := max(0, min(h*theme.DialogLift, h-p-2*theme.DialogMinTop))
		return s.Padding(0, 0, lift, 0)
	}))
}

// dialogs counts the Dialogs open, in every window.
var dialogs = ui.NewSignal(0)

// countOpen counts open in each of counts while it is true, for as long as
// the component calling it lasts.
func countOpen(open *ui.Signal[bool], counts ...*ui.Signal[int]) {
	add := func(n int) {
		for _, k := range counts {
			k.Set(k.Peek() + n)
		}
	}
	counted := false // what this overlay added: an overlay closed as it goes may not hear its close
	ui.Watch(open.Get, func(on, _ bool) {
		if on != counted {
			counted = on
			add(map[bool]int{true: 1, false: -1}[on])
		}
	})
	ui.OnCleanup(func() {
		if counted {
			counted = false
			add(-1)
		}
	})
}

// DialogShown reports whether a Dialog is open, in any window; a binding
// reading it follows it. A window on a transparent material paints itself
// opaque under one: the panel's frost covers only what is opaque, and sharp
// text on the material would show through it.
func DialogShown() bool { return dialogs.Get() > 0 }

// BackdropBlur turns the frosted panels' blur on. Tests turn it off: the
// CPU renderer the Tester draws with blurs pixel by pixel, which under -race
// runs every dialog test many times slower.
var BackdropBlur = true

// Glass frosts the panels of dialogs and the search palette: set where the
// window sits on a material (Deps.Vibrancy); elsewhere they are opaque. The
// backdrop under them only tints the window.
var Glass bool

// glassPanel fills a dialog's panel: the dialog material under Glass, else opaque.
func glassPanel(panel ui.Element, open *ui.Signal[bool]) {
	t := theme.Of()
	if Glass {
		panel.Material(frostedMaterial(t.MaterialDialog))
	} else {
		panel.Style(s.Background(t.Raised))
	}
}

// scrim is what is behind blurred, then tinted: a frosted surface.
type scrim struct {
	blur   float32
	tint   style.Color
	native bool // back with the system's glass under the surface (macOS 26+) so live web views blur in sync
	// mixTo and mix tint it mix of the way to mixTo, each resolved for the
	// appearance as it paints (a mix of themed colors made ahead would make
	// a new pair of LightDark for every step).
	mixTo style.Color
	mix   float32
}

// NativeGlass backs a translucent Bar with AppKit's NSGlassEffectView under
// MyGo's surface (above any embedded WKWebView) on macOS 26+. Native UI stays
// opaque over it and keeps glass.Blur; a web view's hole shows the system's
// live-blurred glass through the bar's translucent tint on the same
// CoreAnimation frame, eliminating scroll-lag ghosting.
func (m scrim) NativeGlass() (ui.NativeGlassSpec, bool) {
	// shortcut: an Adaptive tint tells no alpha until the theme resolves it,
	// so it counts as translucent, as MaterialBar and its mixes are in both
	// appearances; check its sides if an opaque themed bar turns up.
	return ui.NativeGlassSpec{}, m.native && (m.tint.Themed() || m.tint.A < 255)
}

// windowBacking is the window's own color under a frosted panel, in the
// appearance's palette (the dark one is the user's choice, read as it paints).
func windowBacking(dark bool) style.Color {
	if dark {
		return theme.Dark().Window
	}
	return theme.Light().Window
}

type frostProg struct {
	sh            *shader.Shader
	backing, tint shader.Uniform
}

// frostShader composites the blurred backdrop over Backing before tinting and
// outputs opaque alpha: over a translucent vibrancy surface (the sidebar), plain
// glass.Blur keeps the backdrop's partial alpha so SrcOver leaves sharp text
// underneath showing through the blur.
var frostShader = sync.OnceValue(func() frostProg {
	sh := shader.MustCompile(`package main

var Backing vec4
var Tint vec4

func Fragment(dst vec4, pos vec2) vec4 {
	b := backdropSample(pos)
	c := b.rgb + Backing.rgb*(1-b.a)
	return vec4(mix(c, Tint.rgb, Tint.a), 1)
}
`)
	return frostProg{sh: sh, backing: sh.Uniform("Backing"), tint: sh.Uniform("Tint")}
})

func (m scrim) PaintMaterial(p *ui.Painter, box ui.Rect, radii [4]float32) {
	if box.W <= 0 || box.H <= 0 {
		return
	}
	s := m
	s.tint = p.Theme().Resolve(m.tint) // an Adaptive tint is the appearance's color only now
	if m.mix > 0 {
		s.tint = s.tint.Mix(p.Theme().Resolve(m.mixTo), m.mix)
	}
	if !BackdropBlur || s.tint.A >= 255 {
		fillRounded(p, box, s.tint, radii)
		return
	}
	if s.native {
		glass.Blur{Radius: s.blur}.PaintMaterial(p, box, radii)
		fillRounded(p, box, s.tint, radii)
		return
	}
	backing := windowBacking(p.Theme().Dark)
	if p.Preferences().ReduceTransparency {
		fillRounded(p, box, s.tint.Over(backing), radii) // Over keeps it opaque, as Reduce Transparency asks
		return
	}
	fp := frostShader()
	vals := fp.sh.NewValues().Color(fp.backing, backing).Color(fp.tint, s.tint)
	drawRounded(p, box, radii, func(r float32) {
		fp.sh.Draw(p, box, shader.Options{Values: vals, Radius: r, BackdropBlur: s.blur})
	})
}

// drawRounded draws into box rounded by radii (top-left, top-right, bottom-right,
// bottom-left), as a settings card's first or last row is. Painter rounds
// every corner alike, so a box round on one side only is drawn inside a
// clip that reaches past its other side by the radius.
// shortcut: takes the top pair and the bottom pair alike; a box with four
// different corners needs a path.
func drawRounded(p *ui.Painter, box ui.Rect, radii [4]float32, draw func(radius float32)) {
	top, bottom := radii[0], radii[2]
	switch {
	case top == bottom:
		draw(top)
	case bottom == 0:
		p.Clip(ui.Rect{X: box.X, Y: box.Y, W: box.W, H: box.H + top}, top, func() { draw(0) })
	case top == 0:
		p.Clip(ui.Rect{X: box.X, Y: box.Y - bottom, W: box.W, H: box.H + bottom}, bottom, func() { draw(0) })
	default:
		draw(min(top, bottom))
	}
}

func fillRounded(p *ui.Painter, box ui.Rect, c style.Color, radii [4]float32) {
	drawRounded(p, box, radii, func(r float32) { p.Fill(box, c, r) })
}

// frostedMaterial is one of the design's materials: what is behind blurred
// by theme.MaterialBlur, then tinted with tint (a theme.Tokens Material*).
// Call it while building the panel.
func frostedMaterial(tint style.Color) ui.Material {
	return scrim{blur: theme.MaterialBlur, tint: tint}
}

// popupLook gives a popover, menu or select popup the popover material, its
// edge and drop, rounded by radius.
func popupLook(panel ui.Element, radius float32) {
	popupFace(panel, radius, frostedMaterial(theme.Of().MaterialPopover))
}

// toastLook is popupLook for a toast, which is not modal: the page under it
// stays live, so its material does not turn web views into stills (WebView).
func toastLook(panel ui.Element, radius float32) {
	popupFace(panel, radius, scrim{blur: theme.MaterialBlur, tint: theme.Of().MaterialPopover})
}

func popupFace(panel ui.Element, radius float32, m ui.Material) {
	t := theme.Of()
	panel.Style(s.LineHeight(theme.LineUI), s.Radius(radius), s.Overflow(s.Clip), s.BorderWidth(theme.Hairline), s.BorderColor(t.GlassBorder)).Material(m)
	Elevate(panel, theme.ShadowPopover)
}

// popoverCard is popupLook for a card of content: 16 round, 16 of padding,
// its children 10 apart.
func popoverCard(panel ui.Element) {
	c := ui.Current()
	th := ui.Untrack(c.Theme)
	popupLook(panel, theme.Of().Radius.X2l)
	panel.Style(s.Padding(th.Space(4)), s.Gap(th.Space(2.5)))
}

// Frost fills a row with fill (the surface it sits on) over what is behind it
// blurred: plain at rest, frosted glass as a drag lifts the row over others.
// shortcut: its 0.7 tint has no design token, as it is a drag effect and not a material; give it one if the design names it.
func Frost(fill style.Color) ui.Material {
	return scrim{blur: theme.BackdropBlur * 2, tint: fill.Alpha(0.7)}
}

// Bar fills a bar the content scrolls under (the reader's sticky header and
// floating reply card) with tint, theme.Tokens.MaterialBar, over what is
// behind it blurred. On macOS 26+, it also backs the bar with AppKit's
// NSGlassEffectView under the surface so live web views blur in sync with
// CoreAnimation; elsewhere the web view blurs its covered strips itself
// (the reader's BodyGlass).
func Bar(tint style.Color) ui.Material {
	return scrim{blur: theme.MaterialBlur, tint: tint, native: true}
}

// BarMix is Bar of from mixed k of the way to to.
func BarMix(from, to style.Color, k float32) ui.Material {
	return scrim{blur: theme.MaterialBlur, tint: from, native: true, mixTo: to, mix: k}
}

// PopoverAt is a panel placed by anchor as place says while open; a press
// outside or Escape closes it.
func PopoverAt(anchor ui.Element, open *ui.Signal[bool], place ui.Placement, body func()) {
	PopoverPanel(anchor, open, place, func(ui.Element) { body() })
}

// PopoverPanel is PopoverAt with access to the whole panel, including its padding.
func PopoverPanel(anchor ui.Element, open *ui.Signal[bool], place ui.Placement, body func(ui.Element)) {
	countFrost(open)
	ui.PopoverBase(anchor, open, func(panel ui.Element) {
		panel.Style(rise(theme.MotionFast))
		popoverCard(panel)
		body(panel)
	}, place)
}

// MenuAt is a menu placed as PopoverAt: a tight panel of MenuItems,
// perhaps under a MenuLabel, labelled label.
func MenuAt(anchor ui.Element, open *ui.Signal[bool], place ui.Placement, label string, body func()) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	countFrost(open)
	ui.PopoverBase(anchor, open, func(panel ui.Element) {
		panel.Role(ui.RoleMenu).Label(label).Style(rise(theme.MotionFast), s.Padding(th.Space(1)))
		popupLook(panel, t.Radius.Lg)
		body()
	}, place)
}

// Below is the placement under an anchor, lined up by align (s.Start or
// s.End), PopupOffset from it.
func Below(align s.Alignment) ui.Placement {
	return ui.Placement{Side: ui.SideBottom, Align: align, Offset: theme.PopupOffset}
}

// MenuLabel is a muted heading over a menu's items.
func MenuLabel(text string) ui.Element {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	return Text(text, t.Text.Xs).Style(s.FontWeight(500), style.TextColor(t.Muted), style.SingleLine(true), style.Padding(th.Space(1), th.Space(1.5)))
}

// MenuItem is an item of a menu, tinted while selected (the keys' choice,
// followed; nil for none) or hovered; give it its Label and Children.
func MenuItem(selected func() bool) ui.Element {
	if selected == nil {
		selected = func() bool { return false }
	}
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	return ui.ButtonBase().Role(ui.RoleMenuItem).Selected(selected).Style(s.Justify(s.Start), s.Align(s.Center), s.Gap(th.Space(1.5)), s.Height(th.Space(7)), s.Padding(0, th.Space(1.5), 0, th.Space(1.5)), s.Radius(t.Radius.Md), s.TextColor(t.Foreground), // a tint, not the inverted text
		s.When(selected, s.Background(t.HoverTint)), s.Hover(s.Background(t.HoverTint)))
}

// Popover is a panel below anchor while open; a press outside or Escape closes it.
func Popover(anchor ui.Element, open *ui.Signal[bool], body func()) {
	PopoverAt(anchor, open, Below(s.Start), body)
}

// Tooltip shows text by anchor on keyboard focus at once and on hover after a
// pause, and describes anchor to assistive technology.
func Tooltip(anchor ui.Element, text string) { tooltip(anchor, text, true) }

// TooltipLabelled is Tooltip for an anchor whose Label already says text.
func TooltipLabelled(anchor ui.Element, text string) { tooltip(anchor, text, false) }

// tooltip is Tooltip; describe is false where anchor's Label already says text.
func tooltip(anchor ui.Element, text string, describe bool) { tooltipIf(anchor, text, describe, nil) }

// tooltipIf is tooltip shown only while show, unless show is nil.
func tooltipIf(anchor ui.Element, text string, describe bool, show func() bool) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	if describe {
		anchor.Description(text)
	}
	shown := func() string { // an empty text shows no tooltip
		if show != nil && !show() {
			return ""
		}
		return text
	}
	ui.TooltipBase(anchor, shown, func(tip ui.Element) {
		tip.Style(s.LineHeight(theme.LineUI), s.Padding(th.Space(1.5), th.Space(3)), s.Radius(t.Radius.Md), s.Background(t.Primary), s.TextColor(t.PrimaryText), s.FontSize(t.Text.Xs))
		tip.Children(func() { ui.Text(text) })
	})
}

// HoverCard shows a read-only popover card w wide below anchor, at its start,
// as Tooltip shows its text (after 600 ms of hover, at once on keyboard focus,
// the pointer passing through it): body fills it. label names it for
// assistive technology.
func HoverCard(anchor ui.Element, label string, w float32, body func()) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	ui.TooltipBase(anchor, label, func(tip ui.Element) {
		// popoverCard's padding on toastLook: not modal, so the page's web views stay live
		toastLook(tip, t.Radius.X2l)
		// shortcut: 0.x attached it below anchor at its start; 1.0's tooltip places it by anchor itself.
		tip.Style(s.Width(w), s.TextColor(t.Foreground), s.Padding(th.Space(4)), s.Gap(th.Space(2.5)))
		tip.Children(body)
	})
}

// fade fades an overlay's part in and out over d.
func fade(d time.Duration) s.Attr {
	return s.Of(s.Enter(s.Opacity(0)), s.Exit(s.Opacity(0)),
		ui.Animate(&ui.Transition{Opacity: true, Animation: ui.Animation{Duration: d}}))
}

// rise brings an overlay's panel in from MotionOffset below over d, fading
// in, and fades it out as it closes.
func rise(d time.Duration) s.Attr {
	return s.Of(s.Enter(s.Opacity(0), s.Y(theme.MotionOffset)), s.Exit(s.Opacity(0)),
		ui.Animate(&ui.Transition{Opacity: true, Pose: true, Animation: ui.Animation{Duration: d}}))
}
