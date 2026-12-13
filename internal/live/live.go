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
	// typings counts Typed calls: a posted function that Typed has had its
	// Bump (Post).
	typings uint64
)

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
	preparing = true
	for _, p := range prepares {
		p.fn()
	}
	preparing = false
	rev.Set(rev.Peek() + 1)
	if !typed {
		shape.Set(shape.Peek() + 1)
	}
}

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

// PageOn checks key on each page refresh but not while typing. Only a
// changed key rebuilds the elements, so a dialog can keep its panel.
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
	ui.OnCleanup(func() {
		if win == c {
			win = nil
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
// unless it Typed: text streaming in reaches the bindings without a Page
// made anew per piece.
func Post(post func(func())) func(func()) {
	return func(fn func()) {
		post(func() {
			n := typings
			fn()
			if typings == n {
				Bump()
			}
		})
	}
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
