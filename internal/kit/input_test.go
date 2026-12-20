package kit

import (
	"image/color"
	"math"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// An InputButton is as high as an Input of its size, and a click on it is its action's.
func TestInputButton(t *testing.T) {
	clicked := 0
	tt := ui.NewTester(themed(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(10)).Children(func() {
			InputButton(InputOpts{Size: SizeSm, Flat: true, Tint: true}, func() { clicked++ }).Label("search").Children(func() {
				ui.Text("search").Role(ui.RoleNone)
			})
		})
	}), 200, 100)
	r, ok := tt.Find("search")
	if !ok || r.H != 28 {
		t.Fatalf("the field at %+v (found %v), want 28 high", r, ok)
	}
	if err := tt.Click("search"); err != nil || clicked != 1 {
		t.Fatalf("click: %v, clicked %d times", err, clicked)
	}
}

func TestInputFocusFades(t *testing.T) {
	for _, reduce := range []bool{false, true} {
		for _, group := range []bool{false, true} {
			t.Run(map[bool]string{false: "input", true: "group"}[group]+map[bool]string{false: "/motion", true: "/reduced"}[reduce], func(t *testing.T) {
				var value string
				fading := false
				tt := ui.NewTester(themed(func() {
					ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(10), s.Background(theme.Of().Background)).Children(func() {
						var frame ui.Element
						if group {
							Input(live.Sig(&value), InputOpts{Flat: true, Leading: func() { InputIcon("search") }, Box: &frame}).Label("input")
							frame.Label("frame")
						} else {
							frame = Input(live.Sig(&value), InputOpts{Flat: true}).Label("input")
						}
						// Click may settle the whole fade before returning on a slow runner.
						moving := frame.Transitioning()
						ui.Effect(func() {
							if moving.Get() {
								fading = true
							}
						})
						Button("blur", ButtonOpts{})
					})
				}), 160, 100)
				tt.SetPreferences(ui.Preferences{ReduceMotion: reduce})
				label := "input"
				if group {
					label = "frame"
				}
				r, _ := tt.Find(label)
				pixel := func() color.RGBA { return tt.Image().RGBAAt(int(r.X)-2, int(r.Y+r.H/2)) }
				rest := pixel()
				if err := tt.Click("input"); err != nil {
					t.Fatal(err)
				}
				tt.Advance(2 * theme.MotionFast)
				focused := pixel()
				if !fading || focused == rest {
					t.Errorf("focus did not fade: fading %v, rest %v, focused %v", fading, rest, focused)
				}
				fading = false
				if err := tt.Click("blur"); err != nil {
					t.Fatal(err)
				}
				tt.Advance(2 * theme.MotionFast)
				if last := pixel(); !fading || last != rest {
					t.Errorf("blur did not fade: fading %v, last %v, want %v", fading, last, rest)
				}
			})
		}
	}
}

func TestDialogInputFocusIsNotClipped(t *testing.T) {
	for _, tc := range []struct {
		name   string
		dark   bool
		offset float32
	}{
		{"light", false, 0},
		{"dark", true, 0},
		{"light/fractional", false, 0.75},
		{"dark/fractional", true, 0.75},
	} {
		t.Run(tc.name, func(t *testing.T) {
			open, value := true, ""
			tt := ui.NewTester(themed(func() {
				c := ui.Current()
				c.DisableAnimations()
				Dialog(live.Sig(&open), "Account", DialogOpts{Desc: "Choose your provider", Close: "close"}, func() {
					Input(live.Sig(&value), InputOpts{}).Label("input").Style(s.Margin(tc.offset, 0, 0, 0))
				}, nil)
			}), 800, 500)
			tt.SetDark(tc.dark)
			tt.Advance(2 * theme.MotionBase)
			if err := tt.Click("input"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			r, _ := tt.Find("input")
			img := tt.Image()
			want := img.RGBAAt(int(r.X)-2, int(r.Y+r.H/2))
			// Sample inside the ring where the painter puts its top: edges round to
			// the nearest pixel (a Hairline border leaves r.Y a hair past one).
			top := int(math.Round(float64(r.Y)))
			for _, offset := range []int{1, 2, 3} {
				got := img.RGBAAt(int(r.X+r.W/2), top-offset)
				if max(diff(got.R, want.R), diff(got.G, want.G), diff(got.B, want.B)) > 3 {
					t.Errorf("top focus ring clipped at %d px: got %v, side %v", offset, got, want)
				}
			}
		})
	}
}

func TestInputFocusAppearance(t *testing.T) {
	for _, dark := range []bool{false, true} {
		for _, kind := range []string{"text", "password", "textarea", "invalid", "group", "autocomplete"} {
			t.Run(kind+map[bool]string{false: "/light", true: "/dark"}[dark], func(t *testing.T) {
				var value string
				tok := theme.Light()
				if dark {
					tok = theme.Dark()
				}
				tt := ui.NewTester(func() {
					theme.Apply(tok)
					ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(20), s.Gap(20), s.Background(tok.Background)).Children(func() {
						opts := InputOpts{Password: kind == "password", Invalid: kind == "invalid"}
						switch kind {
						case "group", "autocomplete":
							var box ui.Element
							slots := InputOpts{Box: &box}
							if kind == "group" {
								slots.Password, slots.Trailing = true, func() { IconButton("eye", "show", ButtonOpts{Variant: Ghost, Size: SizeXs}) }
							} else {
								slots.Autocomplete, slots.Suggest, slots.Leading = true, func() []string { return []string{"a"} }, func() { InputIcon("search") }
							}
							Input(live.Sig(&value), slots).Label("input")
							box.Label("frame")
						case "textarea":
							TextArea(live.Sig(&value), opts).Label("input")
						default:
							Input(live.Sig(&value), opts).Label("input")
						}
						Button("blur", ButtonOpts{})
						ui.Box().Label("reference").Style(s.Width(20), s.Height(20)).Style(s.Background(tok.Ring.Alpha(0.5)))
					})
				}, 300, 260)
				if err := tt.Click("input"); err != nil {
					t.Fatal(err)
				}
				tt.Advance(time.Second)
				r, _ := tt.Find("input")
				if kind == "group" || kind == "autocomplete" {
					r, _ = tt.Find("frame")
				}
				ref, _ := tt.Find("reference")
				img := tt.Image()
				want := img.RGBAAt(int(ref.X+ref.W/2), int(ref.Y+ref.H/2))
				for _, offset := range []int{1, 2, 3} {
					got := img.RGBAAt(int(r.X)-offset, int(r.Y+r.H/2))
					if max(diff(got.R, want.R), diff(got.G, want.G), diff(got.B, want.B)) > 3 {
						t.Errorf("ring at %d px: got %v, want %v", offset, got, want)
					}
				}
				border := tok.Ring
				if kind == "invalid" {
					border = tok.Danger
				}
				if got := img.RGBAAt(int(r.X), int(r.Y+r.H/2)); !near(got, border) {
					t.Errorf("focus border %v, want %v", got, border.SRGB())
				}
				if got := img.RGBAAt(int(r.X)-4, int(r.Y+r.H/2)); !near(got, tok.Background) {
					t.Errorf("ring exceeds 3 px: %v", got)
				}
				if err := tt.Click("blur"); err != nil {
					t.Fatal(err)
				}
				tt.Advance(time.Second)
				if got := tt.Image().RGBAAt(int(r.X)-2, int(r.Y+r.H/2)); !near(got, tok.Background) {
					t.Errorf("ring remained after blur: %v", got)
				}
				tt.Key(ui.Shift, ui.KeyTab)
				tt.Advance(time.Second)
				got := tt.Image().RGBAAt(int(r.X)-2, int(r.Y+r.H/2))
				if max(diff(got.R, want.R), diff(got.G, want.G), diff(got.B, want.B)) > 3 {
					t.Errorf("keyboard focus ring: got %v, want %v", got, want)
				}
			})
		}
	}
}

// An input with slots is the same height as one without, returns its text
// field, and the frame it is drawn in is the one it hands back.
func TestInputSlots(t *testing.T) {
	for _, size := range []Size{SizeSm, SizeDefault, SizeLg} {
		var plain, slotted, query string
		var box ui.Element
		clicks, submits := 0, 0
		tt := ui.NewTester(themed(func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(10), s.Gap(10)).Children(func() {
				Input(live.Sig(&plain), InputOpts{Size: size}).Label("plain")
				Input(live.Sig(&slotted), InputOpts{Size: size, Box: &box,
					Leading: func() { InputIcon("search") },
					Trailing: func() {
						IconButton("x", "clear", ButtonOpts{Variant: Ghost, Size: SizeXs}).OnClick(func() { clicks++ })
					},
				}).OnSubmit(func() { submits++ }).Label("slotted")
				box.Label("box")
				Input(live.Sig(&query), InputOpts{Size: size, Leading: func() { InputIcon("search") }}).Label("leading only")
			})
		}), 300, 300)
		plainRect, _ := tt.Find("plain")
		boxRect, ok := tt.Find("box")
		if !ok || boxRect.H != plainRect.H || boxRect.W != plainRect.W {
			t.Errorf("size %v: frame %+v, plain input %+v", size, boxRect, plainRect)
		}
		field, _ := tt.Find("slotted")
		if field.X <= boxRect.X+16 || field.X+field.W >= boxRect.X+boxRect.W-24 {
			t.Errorf("size %v: the field %+v does not sit between the slots of %+v", size, field, boxRect)
		}
		if err := tt.Click("clear"); err != nil || clicks != 1 {
			t.Fatalf("clear: %v, clicked %d times", err, clicks)
		}
		if err := tt.Click("slotted"); err != nil {
			t.Fatal(err)
		}
		tt.Type("hi")
		tt.Key(0, ui.KeyEnter)
		if slotted != "hi" || submits != 1 {
			t.Errorf("size %v: typed %q, submitted %d times", size, slotted, submits)
		}
		leading, _ := tt.Find("leading only")
		want := plainRect.X + plainRect.W - map[Size]float32{SizeSm: 8, SizeDefault: 10, SizeLg: 12}[size] - theme.Stroke
		if got := leading.X + leading.W; math.Abs(float64(got-want)) > 0.5 {
			t.Errorf("size %v: a leading-only field ends at %v, want %v: the text is cut at the side padding", size, got, want)
		}
	}
}

// An autocompleting input with a slot is one field whose suggestions come and
// go as the user types: it keeps its focus and text when the first one shows,
// and its frame rings the whole row, the slot included.
func TestInputAutocompleteWithSlotKeepsFocusAndRing(t *testing.T) {
	var value string
	var tok theme.Tokens
	var box ui.Element
	tt := ui.NewTester(themed(func() {
		tok = theme.Of()
		field := live.Sig(&value)
		suggestions := func() []string {
			if v := field.Get(); v != "" && v[len(v)-1] == '@' {
				return []string{v + "example.com"}
			}
			return nil
		}
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(10)).Children(func() {
			Input(field, InputOpts{Size: SizeLg, Autocomplete: true, Suggest: suggestions, Box: &box,
				Trailing: func() { Badge("Detected").Style(s.Margin(0, 8, 0, 0)) },
			}).Label("address")
			box.Label("box")
		})
	}), 400, 200)
	if err := tt.Click("address"); err != nil {
		t.Fatal(err)
	}
	tt.Type("me@")
	tt.Advance(time.Second)
	if !tt.HasText("me@example.com") {
		t.Fatalf("no suggestion for %q: %q", value, tt.Texts())
	}
	tt.Type("x")
	tt.Advance(time.Second)
	if value != "me@x" {
		t.Fatalf("typing went on as %q: the field lost its focus when suggestions appeared", value)
	}
	badge, _ := tt.Find("Detected")
	frame, _ := tt.Find("box")
	img, found := tt.Image(), false
	y := int(badge.Y + badge.H/2)
	for x := int(badge.X + badge.W); x < int(frame.X+frame.W)+2 && !found; x++ {
		found = near(img.RGBAAt(x, y), tok.Ring)
	}
	if !found {
		t.Error("no ring-coloured border right of the badge: the frame does not ring the whole row")
	}
	x := int(frame.X)
	found = false
	for ; x > int(frame.X)-4 && !found; x-- {
		found = near(img.RGBAAt(x, int(frame.Y+frame.H/2)), tok.Ring)
	}
	if !found {
		t.Error("no ring-coloured border left of the row")
	}
}

// A Select of any comparable type writes the option chosen from its menu.
func TestKitSelectWritesAnyComparable(t *testing.T) {
	type id int64
	sel, changed := id(0), 0
	opts := []Option[id]{{Value: 0, Label: "All"}, {Value: 7, Label: "Seven"}}
	tt := ui.NewTester(themed(func() {
		Select(live.Sig(&sel), opts).Label("Scope").OnChange(func() { changed++ })
	}), 300, 300)
	if err := tt.Click("Scope"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("Seven"); err != nil || sel != 7 {
		t.Fatalf("choose: %v, selected %d", err, sel)
	}
	tt.Frame()
	if changed != 1 || !tt.HasText("Seven") {
		t.Errorf("changed %d times, texts %q", changed, tt.Texts())
	}
}

// A key pressed as the page holding the focus is made anew, before the next
// frame, reaches the control made in place of the one that had the focus: a
// handler's change, or a function posted to the window, makes the page anew
// at once, and the key that follows comes before any frame.
func TestKeyReachesControlMadeAnew(t *testing.T) {
	rev := ui.NewSignal(0)
	keys := map[int]int{} // by the revision of the row that got them
	tt := ui.NewTester(themed(func() {
		ui.DynamicOn(rev.Get, func(r int) {
			row := ui.Box().Focusable().Label("row").Style(s.Width(100), s.Height(20)).OnKey(func(k ui.KeyEvent) bool {
				if k.Key != ui.KeyDown {
					return false
				}
				keys[r]++
				return true
			})
			KeepFocus(row, "the row")
		})
	}), 300, 200)
	if err := tt.Focus("row"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for r := 1; r <= 3; r++ {
		rev.Set(r)
		tt.Key(0, ui.KeyDown)
		if keys[r] != 1 {
			t.Fatalf("made anew %d times: the keys went to %v", r, keys)
		}
	}
}

// Text typed as the page holding a text field is made anew, before the next
// frame, lands in the field made in place of the one that had the focus.
func TestTypingReachesFieldMadeAnew(t *testing.T) {
	was := FieldOf
	FieldOf = func(any) any { return "the field" }
	t.Cleanup(func() { FieldOf = was })
	rev, value := ui.NewSignal(0), ui.NewSignal("")
	tt := ui.NewTester(themed(func() {
		ui.DynamicOn(rev.Get, func(int) {
			Input(value, InputOpts{}).Label("name")
		})
	}), 300, 200)
	if err := tt.Click("name"); err != nil {
		t.Fatal(err)
	}
	for r, want := range []string{"a", "ab", "abc"} {
		rev.Set(r + 1)
		tt.Type(want[len(want)-1:])
		if got := value.Peek(); got != want {
			t.Fatalf("made anew %d times: the field holds %q, want %q", r+1, got, want)
		}
	}
}

// Text typed as the page holding a text field is made anew, before the next
// frame, lands where the caret was in the field it replaces, and the frame that
// follows leaves the caret after it.
func TestTypingAtCaretReachesFieldMadeAnew(t *testing.T) {
	was := FieldOf
	FieldOf = func(any) any { return "the field" }
	t.Cleanup(func() { FieldOf = was })
	rev, value := ui.NewSignal(0), ui.NewSignal("hello world")
	var in *ui.TextInputElement
	tt := ui.NewTester(themed(func() {
		ui.DynamicOn(rev.Get, func(int) {
			in = Input(value, InputOpts{})
			in.Label("name")
		})
	}), 300, 200)
	if err := tt.Click("name"); err != nil {
		t.Fatal(err)
	}
	in.SetTextSelection(5, 5)
	rev.Set(1)
	tt.Type("X") // before any frame
	if got := value.Peek(); got != "helloX world" {
		t.Fatalf("typed as the field was made anew: %q", got)
	}
	tt.Frame()
	tt.Frame()
	tt.Type("Y")
	if got := value.Peek(); got != "helloXY world" {
		t.Fatalf("typed a frame after the field was made anew: %q", got)
	}
}

// A text field made anew, as its page is, takes the focus over from the one
// it replaces when both edit the same field.
func TestInputKeepsFocusWhenMadeAnew(t *testing.T) {
	was := FieldOf
	FieldOf = func(any) any { return "the field" }
	t.Cleanup(func() { FieldOf = was })
	rev := ui.NewSignal(0)
	tt := ui.NewTester(themed(func() {
		ui.DynamicOn(rev.Get, func(int) {
			Input(ui.NewSignal(""), InputOpts{}).Label("name")
		})
		Button("other", ButtonOpts{})
	}), 300, 200)
	if err := tt.Click("name"); err != nil {
		t.Fatal(err)
	}
	rev.Set(1)
	tt.Frame()
	tt.Frame()
	if !tt.Focused("name") {
		t.Fatal("the field made anew lost the focus")
	}
	if err := tt.Click("other"); err != nil {
		t.Fatal(err)
	}
	rev.Set(2)
	tt.Frame()
	tt.Frame()
	if tt.Focused("name") {
		t.Fatal("a field the focus had left took it back")
	}
}

// A text field made anew takes the caret over too, not only the focus:
// typing goes on where it was, not at the end.
func TestInputKeepsCaretWhenMadeAnew(t *testing.T) {
	was := FieldOf
	FieldOf = func(any) any { return "the field" }
	t.Cleanup(func() { FieldOf = was })
	rev := ui.NewSignal(0)
	value := ui.NewSignal("hello world")
	var in *ui.TextInputElement
	tt := ui.NewTester(themed(func() {
		ui.DynamicOn(rev.Get, func(int) {
			in = Input(value, InputOpts{})
			in.Label("name")
		})
	}), 300, 200)
	if err := tt.Click("name"); err != nil {
		t.Fatal(err)
	}
	in.SetTextSelection(5, 5)
	rev.Set(1)
	tt.Frame()
	tt.Frame()
	tt.Type("X")
	tt.Frame()
	if got := value.Peek(); got != "helloX world" {
		t.Fatalf("typed after the field was made anew: %q", got)
	}
}

// The control made in place of the one with the focus takes it over as its
// page is made anew without scrolling to it: the user scrolled away from the
// control, and a page made anew in the background must not bring them back.
func TestKeepFocusDoesNotScroll(t *testing.T) {
	rev := ui.NewSignal(0)
	tt := ui.NewTester(themed(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.DynamicOn(rev.Get, func(int) {
				ui.ScrollView().Style(s.Height(200)).Children(func() {
					ui.Text("first").Style(s.NoShrink(true))
					ui.Box().Style(s.Height(400), s.NoShrink(true))
					row := ui.Box().Focusable().Label("row").Style(s.Width(100), s.Height(20), s.NoShrink(true))
					KeepFocus(row, "the row")
					ui.Box().Style(s.Height(100), s.NoShrink(true))
				})
			})
		})
	}), 300, 220)
	if err := tt.Focus("row"); err != nil { // scrolls it into view
		t.Fatal(err)
	}
	tt.Frame()
	tt.Scroll(ui.Point{X: 100, Y: 100}, 0, -100000) // back to the top: the row is out of view
	tt.Frame()
	first, _ := tt.Find("first")
	for r := 1; r <= 3; r++ {
		rev.Set(r)
		tt.Frame()
		if got, _ := tt.Find("first"); got.Y != first.Y {
			t.Fatalf("made anew %d times: the page scrolled to its focused control, the top text moved from %v to %v", r, first.Y, got.Y)
		}
		if !tt.Focused("row") {
			t.Fatalf("made anew %d times: the row lost the focus", r)
		}
	}
}

// A text field made anew takes the caret over with the focus, and the page
// stays where the user scrolled it, away from the field: setting the caret
// scrolls no container around the field either.
func TestInputKeepsCaretWithoutScrolling(t *testing.T) {
	was := FieldOf
	FieldOf = func(any) any { return "the field" }
	t.Cleanup(func() { FieldOf = was })
	rev := ui.NewSignal(0)
	value := ui.NewSignal("hello world")
	var in *ui.TextInputElement
	tt := ui.NewTester(themed(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.DynamicOn(rev.Get, func(int) {
				ui.ScrollView().Style(s.Height(200)).Children(func() {
					ui.Text("first").Style(s.NoShrink(true))
					ui.Box().Style(s.Height(400), s.NoShrink(true))
					in = Input(value, InputOpts{})
					in.Label("name")
					ui.Box().Style(s.Height(100), s.NoShrink(true))
				})
			})
		})
	}), 300, 220)
	if err := tt.Focus("name"); err != nil { // scrolls it into view
		t.Fatal(err)
	}
	tt.Frame()
	in.SetTextSelection(5, 5)
	tt.Frame()
	tt.Scroll(ui.Point{X: 100, Y: 100}, 0, -100000) // back to the top: the field is out of view
	tt.Frame()
	first, _ := tt.Find("first")
	for r := 1; r <= 3; r++ {
		rev.Set(r)
		tt.Frame()
		tt.Frame()
		if got, _ := tt.Find("first"); got.Y != first.Y {
			t.Fatalf("made anew %d times: the page scrolled to its focused field, the top text moved from %v to %v", r, first.Y, got.Y)
		}
	}
	tt.Type("X")
	tt.Frame()
	if got := value.Peek(); got != "helloX world" {
		t.Fatalf("typed after the field was made anew: %q", got)
	}
}
