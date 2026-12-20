// Package live bridges Godwit's state, plain fields that only the UI thread
// changes, to MyGo 1.0's views, which run once: one revision that every
// change bumps (Bump) and every binding of such state reads (F, Show, On,
// Style), so a binding runs again after any change, as the whole view did in
// each frame before 1.0.
//
// shortcut: one revision for all state wakes every binding on any change;
// move a hot path's state into its own signals when it shows in a profile.
package live

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var (
	// win is the window a view last made bindings in: what Bump runs in when
	// called outside one. UI thread only.
	win *ui.Context
	rev = ui.NewSignal(uint64(0))
	// shape is the revision Page follows: every Bump but Typed's.
	shape = ui.NewSignal(uint64(0))
	typed bool
	// typings counts Typed and Unchanged calls: a posted function that
	// called either has had its Bump, or needs none (Post).
	typings uint64
	// bumped counts Bump calls: a posted function that already Bumped
	// needs no bumpSoon after it (Post).
	bumped uint64
	// soons tracks a pending bumpSoon per window, so one window hiding
	// before its frame runs cannot block another window from bumping.
	soons = map[*ui.Context]*soonState{}
	// winRefs counts live madeIn registrations per window so closed windows
	// are removed from soons.
	winRefs = map[*ui.Context]int{}
)

type soonState struct {
	pending bool
	loop    *ui.FrameLoop
}

// Rev reads the revision: a binding that calls it runs again after Bump.
func Rev() uint64 { return rev.Get() }

// Bump tells the bindings that state changed. Call it where state changes:
// in handlers and in functions posted to the UI thread, never in a binding.
// It runs the Prepare functions first.
func Bump() {
	if preparing {
		return // a Prepare function changed state: its Bump is this one
	}
	if win != nil && !inWindow() {
		// Called outside the window's handlers (a test's own code): the
		// bindings run again in it, where they read its theme.
		if typed {
			win.Post(Typed)
		} else {
			win.Post(Bump)
		}
		return
	}
	bumped++
	preparing = true
	for _, p := range prepares {
		p.fn()
	}
	preparing = false
	rev.Set(rev.Peek() + 1)
	if !typed {
		for _, st := range soons {
			st.pending = false
		}
		shape.Set(shape.Peek() + 1)
	}
}

// bumpSoon is Bump in the window's next frame, before it lays out: the
// results of a burst of reads (a mail opened, a refresh) that land in one
// frame make the Pages anew once, not once each. Outside the window, or
// while it is hidden and draws no frames, it is Bump.
func bumpSoon() {
	// Checked before pending: a window hidden since it asked for the frame
	// draws none until it shows, which would leave pending set till then.
	if win == nil || !inWindow() || ui.Current().WindowHidden().Peek() {
		Bump()
		return
	}
	c := ui.Current()
	st := soons[c]
	if st != nil && st.pending {
		return
	}
	if st == nil {
		st = &soonState{}
		soons[c] = st
	}
	st.pending = true
	if st.loop != nil {
		if st.loop.Start(); st.loop.Running() {
			return
		}
	}
	// The first time in this window, or its loop went with the component
	// that made it.
	st.loop = ui.OnFrame(func(ui.Frame) bool {
		if st.pending {
			Bump()
		}
		return false
	})
}

// Unchanged tells Post that the posted function running changed no state
// a binding reads: no Bump follows it. For a function that only notes
// what a refresh will read later, or found what it read as it was.
func Unchanged() { typings++ }

// Typed is Bump for state that typing changed: the bindings follow it, but
// a Page is not made anew, which would take the focus from the field typed in.
func Typed() {
	typings++
	typed = true
	defer func() { typed = false }()
	Bump()
}

// Page makes fn's elements, and makes them anew after every Bump but
// Typed's: a part of a view written as before 1.0, plain if and for over
// the state, which is made again as the state changes, as the whole view
// was each frame. What fn makes loses its focus and its own state as it is
// made anew; text typed in it reaches the state through Sig, which Types.
//
// shortcut: a whole page made anew on each change; break a page into On,
// Show and F where a remake shows (a lost focus ring, an animation
// replaying) or costs.
func Page(fn func()) {
	madeIn(ui.Current())
	ui.DynamicOn(shape.Get, func(uint64) { fn() })
}

// PageOn is Page made anew only as key's value changes: key is read after
// every Bump but Typed's, as a Page is made, and fn makes the elements for
// its value. For a part whose remake costs, keyed by a cheap sum of all it
// reads as it is made, or one that must keep its elements (a dialog keeping
// its panel); text typed elsewhere reads no key.
func PageOn[K comparable](key func() K, fn func(K)) {
	madeIn(ui.Current())
	ui.DynamicOn(func() K {
		shape.Get()
		return key()
	}, fn)
}

// madeIn notes c as the window bindings are made in, until what is made
// goes: a window gone holds nothing past it.
func madeIn(c *ui.Context) {
	win = c
	winRefs[c]++
	ui.OnCleanup(func() {
		if win == c {
			win = nil
		}
		if winRefs[c]--; winRefs[c] <= 0 {
			delete(winRefs, c)
			if st := soons[c]; st != nil {
				st.pending = false
				delete(soons, c)
			}
		}
	})
}

// inWindow reports whether the window's context is current: in a view
// being made, a handler, or what it posted.
func inWindow() (in bool) {
	defer func() {
		if recover() != nil {
			in = false
		}
	}()
	ui.Current()
	return true
}

// prepares are the Prepare functions of the components that last, in the
// order they were made. UI thread only.
var (
	prepares  []*prepared
	preparing bool
)

type prepared struct{ fn func() }

// Prepare runs fn now and in every Bump before the bindings read the state,
// for as long as the component calling it lasts: for what the view worked
// out of the state in each frame before 1.0, as a list's rows, which its
// bindings then read. fn changes plain state only, never signals.
func Prepare(fn func()) {
	p := &prepared{fn}
	prepares = append(prepares, p)
	ui.OnCleanup(func() {
		for i, q := range prepares {
			if q == p {
				prepares = append(prepares[:i], prepares[i+1:]...)
				return
			}
		}
	})
	fn()
}

// F is fn as a binding of the state: it runs again after each Bump.
func F[T any](fn func() T) func() T {
	return func() T {
		rev.Get()
		return fn()
	}
}

// Show is ui.Show over state: then while cond holds, otherwise while not;
// a branch is made anew only when cond turns.
func Show(cond func() bool, then func(), otherwise ...func()) {
	ui.Show(F(cond), then, otherwise...)
}

// On makes fn's elements for key's value and makes them anew only when it
// changes (ui.DynamicOn over state): the form of a switch over state.
func On[K comparable](key func() K, fn func(K)) {
	madeIn(ui.Current())
	ui.DynamicOn(F(key), fn)
}

// Dynamic makes fn's elements anew after every Bump: for small parts that
// read state as they are made and hold nothing (no input, scroll or open
// overlay) that a remake would lose.
func Dynamic(fn func()) {
	ui.Dynamic(func() {
		rev.Get()
		fn()
	})
}

// Style is a style of the state, given again after each Bump.
func Style(fn func() style.Attr) style.Attr {
	return style.Dynamic(func() style.Attr {
		rev.Get()
		return fn()
	})
}

// Sig is a signal kept equal to *p both ways, for a control that edits a
// field: what the control sets goes into *p (and Bumps), what the state
// sets in *p shows in the control after the next Bump. The control's own
// handlers (OnChange, OnSubmit) run before the signal's value reaches *p:
// call Sync first in them.
func Sig[T comparable](p *T) *ui.Signal[T] {
	_, text := any(*p).(string)
	return sig(p, text)
}

// SigChoice is Sig whose changes Bump even for text: for a control that
// chooses (a select, a radio, a tab) rather than one typed in.
func SigChoice[T comparable](p *T) *ui.Signal[T] { return sig(p, false) }

// SigTyped is Sig whose changes Type rather than Bump, as text's do: for a
// control the keys move through a run of values (a slider), which a Page
// made anew would take the focus from.
func SigTyped[T comparable](p *T) *ui.Signal[T] { return sig(p, true) }

func sig[T comparable](p *T, text bool) *ui.Signal[T] {
	e := &synced[T]{sg: ui.NewSignal(*p), p: p, last: *p}
	syncs[e] = struct{}{}
	fields[e.sg] = p
	ui.OnCleanup(func() {
		delete(syncs, e)
		delete(fields, e.sg)
	})
	ui.Watch(F(func() T { return *p }), func(v, _ T) {
		e.last = v
		e.sg.Set(v)
	})
	ui.Watch(e.sg.Get, func(_, _ T) {
		e.sync()
		if e.moved { // here, or by a handler's Sync before this ran
			e.moved = false
			if text {
				Typed()
			} else {
				Bump()
			}
		}
	})
	return e.sg
}

// fields are the fields of the Sigs of the components that last, by signal.
var fields = map[any]any{}

// FieldOf is the field a signal Sig made edits, nil for another signal:
// the same for the Sigs a Page made anew makes of it.
func FieldOf(sig any) any { return fields[sig] }

// syncer is a Sig's link to its field.
type syncer interface{ sync() bool }

// syncs are the Sigs of the components that last. UI thread only.
var syncs = map[syncer]struct{}{}

type synced[T comparable] struct {
	sg    *ui.Signal[T]
	p     *T
	last  T    // the value the field and the signal last agreed on
	moved bool // the control's value reached the field and was not Bumped yet
}

// sync copies the signal into the field if the control changed it since
// they last agreed, reporting whether it did.
func (e *synced[T]) sync() bool {
	v := e.sg.Peek()
	if v == e.last {
		return false
	}
	e.last = v
	*e.p = v
	e.moved = true
	return true
}

// Sync copies into their fields what controls set in Sigs and has not
// reached them yet: call it first in a control's handler that reads the
// field it edits.
func Sync() {
	for e := range syncs {
		e.sync()
	}
}

// Post is post, the UI thread's queue, with a Bump after each function,
// unless it Typed (text streaming in reaches the bindings without a Page
// made anew per piece) or was Unchanged. The Bump comes in the next frame,
// one for all the functions that ran before it (bumpSoon).
func Post(post func(func())) func(func()) {
	return func(fn func()) {
		post(func() {
			n, b := typings, bumped
			fn()
			if typings == n && bumped == b {
				bumpSoon()
			}
		})
	}
}

// Topic is a revision of its own, for state that changes often and that
// few bindings read (a sync's status): a binding that reads it with Get
// runs again after its Bump, and no Page is made anew.
type Topic struct{ rev *ui.Signal[uint64] }

// NewTopic returns a Topic.
func NewTopic() *Topic { return &Topic{rev: ui.NewSignal(uint64(0))} }

// Get reads the topic's revision: a binding that calls it runs again after
// the topic's Bump.
func (t *Topic) Get() uint64 { return t.rev.Get() }

// Bump tells the topic's bindings that its state changed. Outside the
// window it runs in the window, as Bump does.
func (t *Topic) Bump() {
	if win != nil && !inWindow() {
		win.Post(t.Bump)
		return
	}
	t.rev.Set(t.rev.Peek() + 1)
}

// H is fn as a handler that changed state: it Bumps after fn runs. A nil
// fn gives nil, for an optional handler.
func H(fn func()) func() {
	if fn == nil {
		return nil
	}
	return func() {
		defer Bump()
		fn()
	}
}
