package kit

import (
	"hash/fnv"
	"math"
	"runtime"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/theme"
)

// Text is text at a step of the text scale, on the interface's line
// (theme.LineUI, which every text inherits): a string, or a function,
// signal or memo of one, which it follows.
func Text[V ui.StringValue](s V, size float32) ui.Element {
	return ui.Text(s).Style(style.FontSize(size))
}

// BadgeTone is a badge's colors.
type BadgeTone uint8

const (
	BadgeNeutral BadgeTone = iota // the hover gray: a kind, a count, a tag
	BadgeOutline                  // a hairline and no fill: a state of the row it is in
	BadgeSurface                  // the background, for a badge on a card or a tinted row
	BadgeSuccess                  // the status tints: their -bg under their -text
	BadgeWarning
	BadgeDanger
)

// BadgeOpts style a BadgeWith: Icon is a 12 icon before the text, named
// IconLabel to assistive technology when it says what the text does not;
// Muted is its text in the muted color (the status tones keep theirs), Mono
// the monospace font.
type BadgeOpts struct {
	Tone            BadgeTone
	Icon, IconLabel string
	Muted, Mono     bool
}

// Badge is a small gray label.
func Badge(text string) ui.Element { return BadgeWith(text, BadgeOpts{}) }

// BadgeWith is a badge styled by o, the one small label of the interface: as
// high as a label chip (20), xs text, 6 at its sides, radius-sm. It names
// and does not act: one that is clicked is a BadgeButton.
func BadgeWith(text string, o BadgeOpts) ui.Element {
	return badge(ui.Row(), text, o)
}

// BadgeButton is a badge that acts, at a badge's size so that it sits in a
// row of them, as 标签 and 退订 beside a mail's label chips: neutral or
// outline, a step darker hovered and another pressed. Give it its OnClick or
// its Menu; elsewhere what acts is a Button.
func BadgeButton(text string, o BadgeOpts) ui.Element {
	t := theme.Of()
	b := badge(ui.ButtonBase().Label(text), text, o).Style(colors(theme.MotionFast))
	rest := float32(1) // an outline one has no fill at rest
	if o.Tone == BadgeOutline {
		rest = 0
	}
	return b.Style(style.Hover(style.Background(tint(t, rest+1))), style.Pressed(style.Background(tint(t, rest+2))))
}

// badge gives e a badge's box and content.
func badge(e ui.Element, text string, o BadgeOpts) ui.Element {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	b := e.Style(style.Align(style.Center)).Style(style.Gap(th.Space(1))).Style(style.Height(theme.LabelChip)).Style(style.PaddingX(th.Space(1.5))).Style(style.Radius(t.Radius.Sm)).Style(style.TextColor(t.Foreground))
	if o.Muted {
		b.Style(style.TextColor(t.Muted))
	}
	switch o.Tone {
	case BadgeNeutral:
		b.Style(style.Background(tint(t, 1)))
	case BadgeOutline:
		b.Style(style.BorderWidth(theme.Hairline), style.BorderColor(t.Border))
	case BadgeSurface:
		b.Style(style.Background(t.Background))
	case BadgeSuccess:
		b.Style(style.Background(t.SuccessBg)).Style(style.TextColor(t.SuccessText))
	case BadgeWarning:
		b.Style(style.Background(t.WarningBg)).Style(style.TextColor(t.WarningText))
	case BadgeDanger:
		b.Style(style.Background(t.DangerBg)).Style(style.TextColor(t.DangerText))
	}
	return b.Children(func() {
		if o.Icon != "" {
			if i := ui.Icon(icons.Get(o.Icon)).Style(style.Width(theme.IconXs), style.Height(theme.IconXs)); o.IconLabel != "" {
				i.Label(o.IconLabel)
			}
		}
		label := Text(text, t.Text.Xs).Style(style.LineHeight(theme.LineTight), style.SingleLine(true))
		if o.Mono {
			label.Style(style.Font(theme.Mono))
		}
	})
}

// Alert is the design's one colored message bar, with optional actions after
// the text: tone is ToneWarning, ToneDanger or ToneInfo. Its actions are
// small Outline buttons of the same tone.
func Alert(tone Tone, text string, actions func()) ui.Element {
	return TitledAlert(tone, "", text, actions)
}

// TitledAlert is the design's Alert: its tone's mark level with the first
// line, however tall the actions make the bar; title in medium weight over
// text (either may be ""); the actions at the end, centred.
func TitledAlert(tone Tone, title, text string, actions func()) ui.Element {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	mark := "circle-alert"
	if tone == ToneInfo {
		mark = "info"
	}
	return Block(ui.Row().Style(style.Align(style.Center), style.Gap(th.Space(3)), style.Padding(th.Space(3), th.Space(4))), tone).Style(style.Radius(t.Radius.Xl), style.FontSize(t.Text.Sm)).Children(func() {
		ui.Row().Style(style.Grow(1), style.Shrink(1), style.Gap(th.Space(3))).Children(func() { // the mark tops the text, not the bar
			ui.Icon(icons.Get(mark)).Style(style.Width(theme.IconSm), style.Height(theme.IconSm)).Style(style.NoShrink(true), style.Margin(th.Space(0.5), 0, 0, 0)).Role(ui.RoleNone)
			ui.Column().Style(style.Grow(1), style.Shrink(1), style.Gap(th.Space(0.5))).Children(func() { // the text wraps; the actions stay on its right
				if title != "" {
					ui.Text(title).Style(style.FontWeight(500)).Selectable() // what it names (an address, a host) can be copied
				}
				if text != "" {
					ui.Text(text).Selectable()
				}
			})
		})
		if actions != nil {
			actions()
		}
	})
}

// Status is what a StatusDot tells.
type Status int

const (
	OK Status = iota
	Attention
	Error
	Idle // nothing to report yet, as a test under way
)

// StatusDot is a 6×6 dot: green OK, amber Attention (clears by itself), red Error (needs the user), gray Idle.
func StatusDot(s Status) ui.Element {
	t := theme.Of()
	color := t.Success
	switch s {
	case Attention:
		color = t.Attention
	case Error:
		color = t.Danger
	case Idle:
		color = t.Idle
	}
	return Dot(color, theme.StatusDot)
}

// Dot is a round dot size across in color: a status's, a legend's key.
func Dot(color style.Color, size float32) ui.Element {
	return ui.Box().Style(style.Width(size), style.Height(size)).Style(style.NoShrink(true), style.Radius(theme.Of().Radius.Full), style.Background(color))
}

// Spinner shows that something is under way.
func Spinner() ui.Element {
	return ui.Spinner().Style(style.TextColor(theme.Of().Muted))
}

// ThinkingDots shows three horizontal dots pulsing in sequence while AI
// prepares its output, taking one reading line's height so the first line of
// streamed text arrives without a vertical jump. It stays still under
// ReduceMotion, which Loop does not honor itself.
func ThinkingDots() ui.Element {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	row := ui.Row().Style(style.Gap(th.Space(1.25)), style.Height(t.BodyFontSize*theme.LineReading), style.Align(style.Center))
	loop := ui.Loop(theme.ThinkingPulse, ui.Linear) // rests at 1 under ReduceMotion
	return row.Children(func() {
		for i := range 3 {
			opacity := func() float32 {
				if c.Preferences().ReduceMotion {
					return 0.5
				}
				p := loop.Get() - float32(i)*0.18
				if p < 0 {
					p += 1
				}
				if p < 0.6 {
					return 0.25 + 0.65*0.5*(1-float32(math.Cos(float64(p/0.6)*2*math.Pi)))
				}
				return 0.25
			}
			ui.Box().Style(style.Width(theme.ThinkingDot), style.Height(theme.ThinkingDot), style.NoShrink(true), style.Radius(t.Radius.Full), style.Background(t.Muted), style.Opacity(opacity))
		}
	})
}

// Kbd shows a key or shortcut, a keycap each key: ⇧⌘K is three, Esc one.
func Kbd(text string) ui.Element {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	return ui.Row().Style(style.Gap(th.Space(1)), style.Align(style.Center)).Children(func() {
		for _, k := range kbdKeys(text) {
			ui.Box().Style(style.Height(th.Space(5)), style.MinWidth(th.Space(5)), style.Padding(0, th.Space(1.5), 0, th.Space(1.5)), style.Radius(t.Radius.Sm), style.BorderWidth(theme.Hairline), style.BorderColor(t.Border), style.Background(t.Sidebar), style.Align(style.Center), style.Justify(style.Center)).Children(func() { // a badge's box
				ui.Text(k).Style(style.Font(theme.Mono), style.FontSize(t.Text.Xs), style.LineHeight(theme.LineTight), style.TextColor(t.Muted))
			})
		}
	})
}

// goos is a var so tests can pose as another platform.
var goos = runtime.GOOS

// kbdKeys splits a shortcut into its keys: each modifier and arrow is one,
// the rest of the text the last. On Windows and Linux, macOS modifier symbols
// are rendered as their platform names (Ctrl, Alt, Shift) with Ctrl first.
func kbdKeys(text string) []string {
	var keys []string
	rest := text
	for len(rest) > 0 {
		r, n := utf8.DecodeRuneInString(rest)
		if !strings.ContainsRune("⌘⇧⌥⌃←→↑↓", r) {
			break
		}
		k := string(r)
		if goos != "darwin" {
			switch r {
			case '⌘', '⌃':
				k = "Ctrl"
			case '⌥':
				k = "Alt"
			case '⇧':
				k = "Shift"
			}
		}
		keys, rest = append(keys, k), rest[n:]
	}
	if goos != "darwin" && len(keys) >= 2 && keys[0] == "Shift" && keys[1] == "Ctrl" {
		keys[0], keys[1] = keys[1], keys[0]
	}
	if rest != "" {
		keys = append(keys, rest)
	}
	return keys
}

// initial is name's first rune upper-cased, "?" when name is empty.
func initial(name string) string {
	r, _ := utf8.DecodeRuneInString(name)
	if name == "" {
		return "?"
	}
	return string(unicode.ToUpper(r))
}

// Avatar is a rounded square with the initial of name, labelled name, in a
// label color the name picks, so each sender keeps theirs.
func Avatar(name string) ui.Element {
	c := ui.Current()
	return AvatarSized(name, ui.Untrack(c.Theme).Space(8))
}

// AvatarSized is Avatar size wide, its initial grown in step (at least Text.Xs).
func AvatarSized(name string, size float32) ui.Element {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	col := avatarColor(t, name)
	return ui.Box().Style(style.Width(size), style.Height(size)).Style(style.NoShrink(true), style.Radius(t.Radius.Lg), style.Background(col.Fill), style.Align(style.Center), style.Justify(style.Center)).Label(name).Children(func() {
		ui.Text(initial(name)).Style(style.FontWeight(500), style.FontSize(max(t.Text.Xs, t.Text.Sm*size/th.Space(8))), style.LineHeight(theme.LineTight), style.TextColor(col.Text))
	})
}

// MenuAvatar is Avatar or AvatarImage for a native menu's small icon, which
// the theme doesn't reach: the sender's color solid, to sit on a menu of either
// appearance, and the initial large enough to read at half size.
func MenuAvatar(name string, image ui.ImageSource) ui.Element {
	c := ui.Current()
	if image != nil {
		return AvatarImage(name, image)
	}
	t, th := theme.Of(), c.Theme()
	return ui.Box().Style(style.Width(th.Space(8)), style.Height(th.Space(8))).Style(style.NoShrink(true), style.Radius(t.Radius.Lg), style.Background(avatarColor(t, name).Text), style.Align(style.Center), style.Justify(style.Center)).Label(name).Children(func() {
		ui.Text(initial(name)).Style(style.FontWeight(500), style.FontSize(t.Text.Sm), style.LineHeight(theme.LineTight), style.TextColor(t.Background))
	})
}

// avatarColor is one of the label colors, gray too, by a hash of name.
func avatarColor(t theme.Tokens, name string) theme.LabelColor {
	h := fnv.New32a()
	h.Write([]byte(name))
	return t.Labels[h.Sum32()%uint32(len(t.Labels))]
}

// AvatarImage shows an image in its own colors, with the same labelled
// square and size as the initial placeholder.
func AvatarImage(name string, image ui.ImageSource) ui.Element {
	c := ui.Current()
	return AvatarImageSized(name, image, ui.Untrack(c.Theme).Space(8))
}

// AvatarImageSized is AvatarImage at size × size.
func AvatarImageSized(name string, image ui.ImageSource, size float32) ui.Element {
	if image == nil {
		return AvatarSized(name, size)
	}
	t := theme.Of()
	// On the mark tile: a logo with a transparent background (a dark favicon, say)
	// would vanish on the dark theme.
	return ui.Box().Style(style.Width(size), style.Height(size)).Style(style.NoShrink(true), style.Radius(t.Radius.Lg), style.Overflow(style.Clip), style.Background(t.MarkTile)).Label(name).Children(func() {
		ui.Image(func() ui.ImageSource { return image }).Fit(ui.Cover).Style(style.Width(size), style.Height(size))
	})
}

// AvatarStackItem is one participant in an AvatarStack.
type AvatarStackItem struct {
	Name  string
	Image ui.ImageSource
}

// AvatarStack draws overlapping avatars of size, each ringed by Background
// so overlapping edges separate cleanly on paper cards.
func AvatarStack(items []AvatarStackItem, size float32) ui.Element {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	return ui.Row().Style(style.Align(style.Center), style.NoShrink(true)).Children(func() {
		for i, it := range items {
			av := AvatarImageSized(it.Name, it.Image, size).Style(style.BorderWidth(theme.SelectedBorder), style.BorderColor(t.Background))
			if i > 0 {
				av.Style(style.Margin(0, 0, 0, -th.Space(1)))
			}
		}
	})
}

// Separator is a hairline: horizontal across its parent, or a short vertical
// one. In a row, give it Grow(1). It takes a Stroke's room but draws one
// device pixel, as a border (a box that thin rounds away).
func Separator(vertical bool) ui.Element {
	b := ui.Box().Style(style.BorderColor(theme.Of().Border))
	if vertical {
		return b.Style(style.Width(theme.Stroke), style.Height(theme.TitleButtonHeight)).Style(style.BorderWidth(0, 0, 0, theme.Hairline))
	}
	return b.Style(style.Height(theme.Stroke)).Style(style.AlignSelf(style.Stretch)).Style(style.BorderWidth(theme.Hairline, 0, 0, 0))
}

// Skeleton is a pulsing placeholder w wide (0: the full width) and h high. It
// stays still under ReduceMotion, which Loop does not honor itself.
func Skeleton(w, h float32) ui.Element {
	t := theme.Of()
	b := ui.Box().Style(style.Height(h), style.Radius(t.Radius.Md), style.Background(tint(t, 1)))
	if w == 0 {
		b.Style(style.Width(style.Fill))
	} else {
		b.Style(style.Width(w))
	}
	pulse := ui.Loop(theme.SkeletonPulse, ui.Bounce(ui.EaseInOut)) // rests at 1 under ReduceMotion
	return b.Style(style.Opacity(func() float32 { return 0.5 + 0.5*pulse.Get() }))
}

// Progress is a bar of how far a job has come, done of total: 4 high, the
// primary filling a track of the border gray, named label.
func Progress(done, total float32, label string) ui.Element {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	return ui.Row().Style(style.Width(style.Fill), style.Height(th.Space(1)), style.Radius(t.Radius.Full), style.Background(t.Border), style.Align(style.Stretch), style.Overflow(style.Clip)).Label(label).Children(func() {
		ui.Box().Style(style.Grow(done), style.Background(t.Primary))
		ui.Box().Style(style.Grow(max(0, total-done)))
	})
}

// MeterPart is a part of a Meter: Value of its whole, drawn in Color.
type MeterPart struct {
	Value float32
	Color style.Color
}

// Meter is a bar of the parts of a whole, each as long as its share of total
// and parted from the next by a gap of the track, the border gray, which the
// rest of total leaves showing: 8 high (a Style height changes it), named label.
func Meter(parts []MeterPart, total float32, label string) ui.Element {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	return ui.Row().Style(style.Width(style.Fill), style.Height(th.Space(2)), style.Gap(th.Space(0.5)), style.Radius(t.Radius.Full), style.Background(t.Border), style.Align(style.Stretch), style.Overflow(style.Clip)).Label(label).Children(func() {
		rest := total
		for _, p := range parts {
			if p.Value > 0 {
				ui.Box().Style(style.Grow(p.Value), style.Background(p.Color))
				rest -= p.Value
			}
		}
		if rest > 0 {
			ui.Box().Style(style.Grow(rest))
		}
	})
}

// Tile is a box w by h holding a glyph or a few letters, centered: a
// service's mark, a file's kind, a template's icon. It rounds as a control
// of its shorter side and fills as tone; give it its Children.
func Tile(w, h float32, tone Tone) ui.Element {
	return toned(ui.Box().Style(style.Width(w), style.Height(h)).Style(style.NoShrink(true), style.Align(style.Center), style.Justify(style.Center), style.Radius(controlRadius(min(w, h)))), theme.Of(), tone, false)
}
