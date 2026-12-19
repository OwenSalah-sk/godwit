package app

import (
	"cmp"
	"maps"
	"slices"

	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
)

// Sidebar arrow keys. ← in the mail list moves the keyboard focus to the
// sidebar row of the view shown; there ↓ and ↑ open the view of the row
// below or above at once, as Mail does, and → gives the focus back to the
// list. The rows that open a view are the stops, in the order the sidebar
// shows them: a folded group's rows are not built, so they are skipped.

// sideKeys is the mail page's state of the sidebar arrow keys.
type sideKeys struct {
	rows      map[core.View]ui.Element // the rows that show, by the view they open
	focusSide bool                     // give the focus to the row of the view shown
	focusList bool                     // give the focus back to the mail list
}

// sideBegin starts the sidebar: its rows register as they are made.
func (p *mailPage) sideBegin() {
	if p.side.rows == nil {
		p.side.rows = map[core.View]ui.Element{}
	}
}

// sideEnd ends the sidebar: a focus request lands on the row of the view
// shown; a view with no row (in a folded group, or a search) lands on the
// first stop.
func (p *mailPage) sideEnd() {
	c := ui.Current()
	ui.Watch(live.F(func() bool { return p.side.focusSide }), func(on, _ bool) {
		if !on {
			return
		}
		p.side.focusSide = false
		// After the change that asked is made: the sidebar may be made anew by it.
		c.Post(func() {
			if stops := p.sideStops(); len(stops) > 0 {
				p.side.rows[stops[max(0, slices.IndexFunc(stops, p.viewShown))]].Focus()
			}
		})
	})
}

// sideStops are the views of the rows that show, in the order the sidebar
// shows them: a folded group's rows are not made, so they are skipped.
func (p *mailPage) sideStops() []core.View {
	stops := slices.Collect(maps.Keys(p.side.rows))
	slices.SortFunc(stops, func(a, b core.View) int {
		return cmp.Compare(p.side.rows[a].Bounds().Y, p.side.rows[b].Bounds().Y)
	})
	return stops
}

// sideStop makes item, which opens v, a stop of the sidebar arrow keys.
func (p *mailPage) sideStop(item ui.Element, v core.View) {
	item.OnPress(p.sidePress)
	p.side.rows[v] = item
	kit.KeepFocus(item, sideRow{v}) // the sidebar is made anew as the view it opened loads
	ui.OnCleanup(func() {
		if p.side.rows[v] == item {
			delete(p.side.rows, v)
		}
	})
	step := func(d int) func() {
		return func() {
			defer live.Bump()
			if next, ok := sideStep(p.sideStops(), v, d); ok {
				p.a.navigate(Route{Page: PageMail, View: next})
			}
			p.side.focusSide = true
		}
	}
	item.OnShortcut(0, ui.KeyDown, step(1))
	item.OnShortcut(0, ui.KeyUp, step(-1))
	item.OnShortcut(0, ui.KeyRight, func() {
		defer live.Bump()
		p.side.focusList = true
	})
}

// sideRow and mailListFocus name a sidebar row and the mail list for
// kit.KeepFocus.
type (
	sideRow       struct{ v core.View }
	mailListFocus struct{}
)

// sideStep is the stop step rows away from v in stops; none past either end.
func sideStep(stops []core.View, v core.View, step int) (core.View, bool) {
	i := slices.Index(stops, v)
	if i < 0 || i+step < 0 || i+step >= len(stops) {
		return core.View{}, false
	}
	return stops[i+step], true
}

// listKeys handles the sidebar arrow keys on the mail list's side: ← moves
// the focus to the sidebar, and a → from there brings it back. Call it after
// building the list.
func (p *mailPage) listKeys(list ui.Element) {
	kit.KeepFocus(list, mailListFocus{}) // and a row's pending refocus gives way to it
	list.OnKey(func(ev ui.KeyEvent) bool {
		// no sidebar built to take the focus: leave ← alone, or the request
		// would wait and take the focus whenever the sidebar shows again
		if ev.Key != ui.KeyLeft || ev.Mods != 0 || p.a.sidebarHidden {
			return false
		}
		p.side.focusSide = true
		live.Bump()
		return true
	})
	ui.Watch(live.F(func() bool { return p.side.focusList }), func(on, _ bool) {
		if on {
			p.side.focusList = false
			list.Focus()
		}
	})
}
