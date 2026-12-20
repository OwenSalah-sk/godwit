package kit

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/theme"
	"reflect"
)

// InputOpts style a text input. Size is its height on the control scale:
// SizeSm 28, the default 32 and SizeLg 36 (any other is the default), with
// a button's corner and 8, 10 and 12 at its sides. Leading and Trailing are
// slots before and after the text, drawn inside the frame: a search icon, a
// clear IconButton, a Kbd.
type InputOpts struct {
	Placeholder             string
	Size                    Size
	Password, Mono, Invalid bool
	InvalidIf               func() bool     // Invalid that changes, followed
	Flat                    bool            // no shadow
	Bare                    bool            // unframed text field (no border, fill, shadow or ring), for a floating composer
	Glass                   bool            // frosted glass appearance with hairline border (no blur)
	Tint                    bool            // the hover tint for the fill, as on the window material (not with Glass)
	Autocomplete            bool            // an Autocomplete, framed as a slotted input: Suggest are its options, none at times
	Suggest                 func() []string // what an Autocomplete offers as the user types, followed as it changes
	Leading, Trailing       func()
	Box                     *ui.Element // set to the frame an input with slots is drawn in
}

// inputSize is the height and side padding of an input of size s.
func inputSize(s Size) (h, padX float32) {
	c := ui.Current()
	th := ui.Untrack(c.Theme)
	switch s {
	case SizeSm:
		return th.Space(7), th.Space(2)
	case SizeLg:
		return th.Space(9), th.Space(3)
	}
	return th.Space(8), th.Space(2.5)
}

func inputFrame(e ui.Element, o InputOpts) ui.Element {
	t := theme.Of()
	borderWidth := float32(theme.Stroke)
	h, _ := inputSize(o.Size)
	e.Style(style.Radius(controlRadius(h)))
	var drop theme.Elevation
	border := t.Input
	if o.Glass {
		borderWidth, border, drop = theme.Hairline, t.GlassBorder, theme.ShadowXs
		e.Style(style.Overflow(style.Clip), style.Background(t.GlassBg))
	} else {
		e.Style(style.Background(t.Background))
		if o.Tint {
			e.Style(style.Background(t.HoverTint))
		}
		if !o.Flat {
			drop = theme.ShadowXs
		}
	}
	e.FocusRing(false)
	invalid := o.InvalidIf
	if invalid == nil {
		invalid = func() bool { return o.Invalid }
	}
	ring := func(c style.Color) style.Attr {
		return Shadow(drop, style.BoxShadow{Spread: theme.RingWidth, Color: c})
	}
	// Focus within draws the ring and the stronger border; disabled, it does not.
	rest := style.Of(style.BorderColor(border), ring(style.Palette.Focus.Alpha(0)))
	return e.Style(style.BorderWidth(borderWidth), rest,
		style.FocusWithin(style.BorderColor(t.Ring), ring(style.Palette.Focus)),
		style.Disabled(rest),
		style.When(invalid, style.BorderColor(t.Danger), style.FocusWithin(style.BorderColor(t.Danger), ring(style.Palette.Focus))),
		ui.Animate(&ui.Transition{Colors: true, Shadow: true, Animation: ui.Animation{Duration: theme.MotionFast, Ease: ui.EaseOut}}))
}

// InputIcon is the icon an Input's Leading slot shows: 16, muted.
func InputIcon(name string) ui.Element {
	return ui.Icon(icons.Get(name)).Style(style.Width(theme.Icon), style.Height(theme.Icon)).Style(style.TextColor(theme.Of().Muted))
}

func input(e *ui.TextInputElement, o InputOpts, framed bool) *ui.TextInputElement {
	t := theme.Of()
	e.Placeholder(o.Placeholder).Password(o.Password).FocusRing(false)
	if framed {
		_, padX := inputSize(o.Size)
		e.Style(style.PaddingX(padX))
		inputFrame(e.Element, o)
	}
	if o.Mono {
		e.Style(style.Font(theme.Mono), style.FontSize(t.Text.Xs))
	}
	return e
}

// InputButton is a press target that looks as an Input of o's size, for a
// field that opens something else (a palette) instead of taking text: it
// shows what the caller puts in it, left-aligned, as a placeholder and the
// keys that open it. Give it its Label, Gap and Children.
func InputButton(o InputOpts, onClick func()) ui.Element {
	h, padX := inputSize(o.Size)
	b := ui.ButtonBase().Style(style.Height(h), style.Padding(0, padX, 0, padX), style.Justify(style.Start), style.Align(style.Center)).OnClick(onClick)
	return inputFrame(b, o)
}

// Input is a single-line text input of value, 32 high unless o.Size says
// otherwise. With a Leading or Trailing slot it is the text field in a frame
// of the same height, and what it returns is the text field: its gap is 8,
// its text is cut where the right padding starts (4 when there is a
// Trailing slot).
func Input(value *ui.Signal[string], o InputOpts) *ui.TextInputElement {
	c := ui.Current()
	h, padX := inputSize(o.Size)
	field := func() *ui.TextInputElement {
		var in *ui.TextInputElement
		if o.Autocomplete {
			suggest := o.Suggest
			if suggest == nil {
				suggest = func() []string { return nil }
			}
			in = ui.Autocomplete(value, suggest)
		} else {
			in = ui.TextInputBase(value)
		}
		keepText(in.Element, value, caret{in.TextSelection, func(start, end int) { in.SetTextSelection(start, end) }})
		return in
	}
	if o.Bare {
		in := input(field(), o, false)
		in.Style(style.Height(h), style.Padding(0))
		return in
	}
	if o.Leading == nil && o.Trailing == nil && !o.Autocomplete {
		in := input(field(), o, true)
		in.Style(style.Height(h))
		return in
	}
	th := ui.Untrack(c.Theme)
	right := padX
	if o.Trailing != nil {
		right = th.Space(1)
	}
	box := inputFrame(ui.Row().Style(style.Height(h), style.Align(style.Center), style.Gap(th.Space(2)), style.Padding(0, right, 0, padX)), o)
	var in *ui.TextInputElement
	box.Children(func() {
		if o.Leading != nil {
			o.Leading()
		}
		in = input(field(), o, false)
		in.Style(style.Grow(1), style.Shrink(1), style.MinWidth(0), style.AlignSelf(style.Stretch), style.Padding(0))
		if o.Autocomplete {
			in.Style(style.BorderWidth(0), style.BorderColor(theme.Of().Input), style.Background(style.Transparent))
		}
		if o.Trailing != nil {
			o.Trailing()
		}
	})
	if o.Box != nil {
		*o.Box = box
	}
	return in
}

// TextArea is a multi-line text input of value.
func TextArea(value *ui.Signal[string], o InputOpts) *ui.TextAreaElement {
	c := ui.Current()
	t := theme.Of()
	e := ui.TextAreaBase(value).Placeholder(o.Placeholder)
	keepText(e.Element, value, caret{e.TextSelection, func(start, end int) { e.SetTextSelection(start, end) }})
	e.FocusRing(false)
	e.Style(style.PaddingY(ui.Untrack(c.Theme).Space(2)))
	_, padX := inputSize(o.Size)
	e.Style(style.PaddingX(padX))
	inputFrame(e.Element, o)
	if o.Mono {
		e.Style(style.Font(theme.Mono), style.FontSize(t.Text.Xs))
	}
	return e
}

// FieldOpts style a FieldWith. Horizontal with Switch makes it a switch row:
// label with help or error on the left, a switch on *Switch at the right
// (the row takes no control), and the whole row its target: one Tab stop, a
// click anywhere toggles it, the focus ring runs round the row. Disabled
// disables it and dims the switch only, the label and help staying readable
// as the design's. Horizontal without Switch does nothing: LabelledRow builds
// the other settings rows.
type FieldOpts struct {
	Horizontal, Disabled bool
	Switch               *ui.Signal[bool]
}

// Field is a labelled form control with help text, or an error in its
// place. errText is a string, or a function the error follows as it changes
// (with what is typed).
func Field[E ErrText](label, help string, errText E, control func()) ui.Element {
	return FieldWith(FieldOpts{}, label, help, errText, control)
}

// ErrText is a field's error: a string, or a function giving one.
type ErrText interface{ ~string | func() string }

// errOf is e as a function.
func errOf[E ErrText](e E) func() string {
	if fn, ok := any(e).(func() string); ok {
		return fn
	}
	s := reflect.ValueOf(e).String()
	return func() string { return s }
}

// FieldWith is Field laid out as o says: a column, or with a Switch a row.
func FieldWith[E ErrText](o FieldOpts, label, help string, errText E, control func()) ui.Element {
	c := ui.Current()
	th := ui.Untrack(c.Theme)
	message := fieldMessage(help, errText)
	if !o.Horizontal || o.Switch == nil {
		return ui.Column().Style(style.Gap(th.Space(1.5))).Children(func() {
			ui.Text(label).Style(style.FontWeight(500))
			control()
			message()
		})
	}
	return horizontalField(o, label, message, nil)
}

// fieldMessage draws errText in the danger color, or else help in the muted
// color: what sits under a field's label.
func fieldMessage[E ErrText](help string, errText E) func() {
	t := theme.Of()
	err := errOf(errText)
	return func() {
		ui.Show(func() bool { return err() != "" }, func() {
			Text(err, t.Text.Xs).Style(style.TextColor(t.Danger))
		}, func() {
			if help != "" {
				Text(help, t.Text.Xs).Style(style.TextColor(t.Muted))
			}
		})
	}
}

// LabelledRow is a settings row: label with help (or errText in its place)
// on the left, and at the right the element control returns, which a click
// on the label focuses, as a Field's label does. control returns ui.Element{}
// for a row that ends in a button, a link or plain text, which keeps its own
// label.
func LabelledRow[E ErrText](label, help string, errText E, control func() ui.Element) ui.Element {
	return horizontalField(FieldOpts{Horizontal: true}, label, fieldMessage(help, errText), control)
}

func horizontalField(o FieldOpts, label string, message func(), control func() ui.Element) ui.Element {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	row := ui.Row()
	if o.Switch != nil {
		row = ui.SwitchBase(o.Switch).Label(label).Disabled(o.Disabled).DimDisabled(false)
	}
	var name, ctrl ui.Element
	row = row.Style(style.Width(style.Fill), style.Gap(th.Space(6)), style.Padding(th.Space(2), th.Space(4)), style.MinHeight(th.Space(12)), style.Align(style.Center)).Children(func() {
		ui.Column().Style(style.Grow(1), style.Shrink(1), style.Gap(th.Space(0.5))).Children(func() {
			name = Text(label, t.Text.Sm)
			message()
		})
		if o.Switch != nil {
			ui.Box().Style(style.NoShrink(true)).Disabled(o.Disabled).Children(func() { switchTrack(o.Switch.Get) })
			return
		}
		ctrl = control()
	})
	ctrl.LabelledBy(name)
	return row
}

// FieldOf names the field a text control's value signal edits, nil for
// none (the app's: live.FieldOf), so that a control made anew, as a page is
// made again, takes the focus over from the one it replaces.
var FieldOf = func(value any) any { return nil }

// focused is the field whose text control has the focus; gen counts the
// controls that took it, so a blur followed by its successor keeps it.
// sel reads that control's selection, for a text control made anew in its
// place to take over (nil for a control with none). heir is the control
// made last for the field while it had the focus: the one the focus goes to
// as the control holding it goes (KeepFocus).
var focused struct {
	field any
	gen   int
	sel   func() (int, int)
	heir  *heir
}

// heir is a control made anew for the field that had the focus, with the
// selection it takes over from the control it replaces (had: both are text
// controls).
type heir struct {
	el         ui.Element
	cr         caret
	start, end int
	had        bool
}

// caret is a text control's selection, to read and to set: the same for
// a TextInputElement and a TextAreaElement.
type caret struct {
	get func() (int, int)
	set func(start, end int)
}

// keepFocus is KeepFocus for the field value's signal edits (FieldOf).
func keepFocus(el ui.Element, value any) { keepFocusAt(el, FieldOf(value), caret{}) }

// keepText is keepFocus for a text control, which takes the selection over
// with the focus: typing goes on where it was, not at the end.
func keepText(el ui.Element, value any, c caret) { keepFocusAt(el, FieldOf(value), c) }

// handover is how a control made anew takes the focus over: the focus was
// there already, so no scroll container moves to show it, as the user may have
// scrolled away from the control that has it.
var handover = ui.FocusOptions{PreventScroll: true}

// KeepFocus gives el the focus if the control that had it as el was made
// stood for the same field, and follows the focus from then on: a control
// made anew, as its page is, takes the focus over. field is any comparable
// name of what el edits; nil does nothing. UI thread only.
//
// The control made anew takes the focus, and the selection of a text
// control, as the one it replaces goes, in the same change: a key pressed
// before the next frame reaches it, and is not lost with the control that
// goes. One that had the focus and went before this one was made has
// handed it over to no one: it is given once this one is mounted.
func KeepFocus(el ui.Element, field any) { keepFocusAt(el, field, caret{}) }

func keepFocusAt(el ui.Element, field any, cr caret) {
	if field == nil {
		return
	}
	c := ui.Current()
	var mine *heir
	if focused.field == field {
		focused.gen++
		gen := focused.gen
		start, end, had := 0, 0, focused.sel != nil && cr.set != nil
		if had { // the one it replaces, read as this one is made
			start, end = focused.sel()
		}
		mine = &heir{el, cr, start, end, had}
		focused.heir = mine
		c.Post(func() { // once mounted: focusing while made moves the focus mid-build
			if focused.gen == gen { // no control took the focus meanwhile
				el.Focus(handover)
				if had {
					cr.set(start, end)
				}
			}
		})
	}
	el.OnFocus(func(in bool) {
		if in {
			focused.field = field
			focused.gen++
			focused.sel = cr.get
			return
		}
		// Gone with its page, or left: a successor made meanwhile keeps it.
		gen := focused.gen
		c.Post(func() {
			if focused.gen == gen && focused.field == field {
				focused.field, focused.sel = nil, nil
			}
		})
	})
	// Made anew with its page, el goes once the page's new controls are
	// made, while it still has the focus: the heir made for its field
	// takes the focus now, fully made, rather than from a function posted
	// for the next frame, which a key pressed meanwhile would come before.
	ui.OnCleanup(func() {
		if h := focused.heir; h != nil && h != mine && focused.field == field && h.el.Valid() && ui.Untrack(el.Focused) {
			h.el.Focus(handover)
			if h.had {
				h.cr.set(h.start, h.end)
			}
		}
		if focused.heir == mine {
			focused.heir = nil // holds no window past it
		}
	})
}

// OnBlur runs fn as the focus leaves el for good: not as el goes with its
// page and the control made for the same field in its place (KeepFocus)
// takes the focus over. field is what KeepFocus was given; nil runs fn
// on every leave.
func OnBlur(el ui.Element, field any, fn func()) {
	c := ui.Current()
	el.OnFocusLeave(func() {
		c.Post(func() { // once the control made anew, if any, took the focus
			if field == nil || focused.field != field {
				fn()
			}
		})
	})
}
