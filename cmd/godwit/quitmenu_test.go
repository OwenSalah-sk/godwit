package main

import (
	"slices"
	"sync/atomic"
	"testing"

	"github.com/egoist/mygo"
)

// quitCounts is what the app menu's quit entries did.
type quitCounts struct{ hid, quit int }

func (c *quitCounts) hide() { c.hid++ }
func (c *quitCounts) end()  { c.quit++ }

// click runs an item's Click as the menu does.
func click(it *mygo.MenuItem) { it.Click(it, nil) }

// With the setting off the app menu keeps the system's Quit, which is
// mygo.App.Quit; on, ⌘Q is Quit to Menu Bar and quitting for real moves to ⌥⌘Q.
func TestQuitMenuItems(t *testing.T) {
	var c quitCounts
	off := quitMenuItems(false, c.hide, c.end)
	if len(off) != 1 || off[0].Role != mygo.RoleQuit || off[0].Click != nil {
		t.Fatalf("off: %+v, want the system's Quit alone", off)
	}

	on := quitMenuItems(true, c.hide, c.end)
	if len(on) != 2 {
		t.Fatalf("on: %d items, want Quit to Menu Bar and Quit Completely", len(on))
	}
	if on[0].Accelerator != "CmdOrCtrl+Q" || on[0].Role != "" || on[0].Label == "" {
		t.Errorf("the first item: %+v, want a labelled ⌘Q that is no role", on[0])
	}
	if on[1].Accelerator != "Alt+CmdOrCtrl+Q" || on[1].Role != "" || on[1].Label == "" || on[1].Label == on[0].Label {
		t.Errorf("the second item: %+v, want a ⌥⌘Q of its own", on[1])
	}
	click(on[0])
	if c != (quitCounts{hid: 1}) {
		t.Errorf("⌘Q: %+v, want one hide and no quit", c)
	}
	click(on[1])
	if c != (quitCounts{hid: 1, quit: 1}) {
		t.Errorf("⌥⌘Q: %+v, want the quit", c)
	}
}

// ⌘Q hides while the menu bar can hold Godwit, and quits when it cannot any
// more (the tray icon went since the menu was built).
func TestMenuQuit(t *testing.T) {
	for _, tc := range []struct {
		toBar bool
		want  quitCounts
	}{
		{true, quitCounts{hid: 1}},
		{false, quitCounts{quit: 1}},
	} {
		var c quitCounts
		menuQuit(func() bool { return tc.toBar }, c.hide, c.end)()
		if c != tc.want {
			t.Errorf("toMenuBar=%v: %+v, want %+v", tc.toBar, c, tc.want)
		}
	}
}

// Quit to Menu Bar closes the compose windows first, each saving its draft; the
// main window closes once they have all gone, on the UI thread, and not at all
// when the user kept one.
func TestQuitToMenuBar(t *testing.T) {
	var log []string
	onUI := func(f func()) { log = append(log, "ui"); f() }
	closeMain := func() { log = append(log, "main") }

	quitToMenuBar(&fakeWindows{n: 0, ok: true}, new(atomic.Bool), onUI, closeMain)
	if !slices.Equal(log, []string{"ui", "main"}) {
		t.Errorf("no compose window: %v", log)
	}

	log = nil
	ws := &fakeWindows{n: 2, ok: true}
	quitToMenuBar(ws, new(atomic.Bool), onUI, closeMain)
	if ws.n != 0 || !slices.Equal(log, []string{"ui", "main"}) {
		t.Errorf("windows saved and closed: %d left, %v", ws.n, log)
	}

	log = nil
	ws = &fakeWindows{n: 2, ok: false} // a draft that would not save, and the user went back to it
	quitToMenuBar(ws, new(atomic.Bool), onUI, closeMain)
	if ws.n != 2 || len(log) != 0 {
		t.Errorf("a window kept: %d left, %v; Godwit must stay as it was", ws.n, log)
	}
}

// heldWindows is webui.Windows' CloseAll: it waits until finish, and a
// CloseAll while one waits joins it, its done never running.
type heldWindows struct{ done func(bool) }

func (w *heldWindows) Count() int { return 1 }
func (w *heldWindows) CloseAll(done func(bool)) {
	if w.done == nil {
		w.done = done
	}
}
func (w *heldWindows) finish(ok bool) { d := w.done; w.done = nil; d(ok) }

// A real quit (⌥⌘Q, the tray's Quit, a logout) that comes while Quit to Menu
// Bar waits for a compose window's draft still quits, whichever came first.
func TestQuitDuringQuitToMenuBar(t *testing.T) {
	quits := 0
	old := quitApp
	quitApp = func() { quits++ }
	t.Cleanup(func() { quitApp = old })
	for _, menuFirst := range []bool{true, false} {
		quits = 0
		hid := 0
		var asked atomic.Bool
		ws := &heldWindows{}
		toBar := func() { quitToMenuBar(ws, &asked, func(f func()) { f() }, func() { hid++ }) }
		quit := func() { // OnBeforeQuit
			asked.Store(true)
			quitHook(ws, func(*mygo.QuitEvent) {}, func() {}, func() {})(&mygo.QuitEvent{SessionEnding: true})
		}
		if menuFirst {
			toBar()
			quit()
		} else {
			quit()
			toBar()
		}
		ws.finish(true)
		if quits != 1 || hid != 0 {
			t.Errorf("menu first %v: quit %d, hid %d; want one quit, no hide", menuFirst, quits, hid)
		}
	}
}

// With the setting on, only the app menu's Quit is held back. Whatever else
// quits Godwit reaches the one OnBeforeQuit listener, which has no setting to
// consult, and goes on: the Dock's Quit and a logout's quit event (macOS sends
// both as the same Apple Event), the tray's Quit (QuitRequested), SIGINT and
// SIGTERM, an update's relaunch, and the session ending.
func TestOnlyTheMenuQuitIsHeldBack(t *testing.T) {
	var c quitCounts
	menu := quitMenuItems(true, c.hide, c.end)
	click(menu[0]) // ⌘Q, and the menu's Quit: the same entry
	if c != (quitCounts{hid: 1}) {
		t.Fatalf("⌘Q: %+v", c)
	}

	for _, e := range []*mygo.QuitEvent{
		{},                    // everything else that calls mygo.App.Quit
		{SessionEnding: true}, // logout, restart, shutdown
	} {
		natives := 0
		quitHook(&fakeWindows{}, func(*mygo.QuitEvent) { natives++ }, func() {}, nil)(e)
		if natives != 1 || e.DefaultPrevented() {
			t.Errorf("%+v: native quit ran %d times, prevented %v; want it to go on", *e, natives, e.DefaultPrevented())
		}
	}
	if c != (quitCounts{hid: 1}) {
		t.Errorf("a quit reached the menu's entry: %+v", c)
	}
}

// ⌘Q to the menu bar is the main window's close: hidden, off the Dock, the
// interface and the backend staying; and the window going out of sight, then
// coming back, is told once each.
func TestMenuBarHideAndRestore(t *testing.T) {
	h := newMainCloseHarness(true)
	var away []bool
	h.m.onAway = func(a bool) { away = append(away, a) }

	quitToMenuBar(&fakeWindows{ok: true}, new(atomic.Bool), func(f func()) { f() }, h.m.close)
	if h.last() != closeHide || !slices.Equal(h.docked, []bool{false}) || !slices.Equal(away, []bool{true}) {
		t.Fatalf("⌘Q: did %v, Dock %v, away %v; want a hide, the Dock tile gone, one away", h.did, h.docked, away)
	}

	h.m.close() // a second ⌘Q decides the same again
	if len(h.docked) != 1 || len(away) != 1 {
		t.Errorf("second ⌘Q: Dock %v, away %v; want no change", h.docked, away)
	}

	// The tray's Open Godwit, a notification click, a launch from Spotlight or
	// the Dock: each shows and focuses the window (platform.ShowWindow).
	h.visible = true
	h.m.shown()
	h.m.shown() // every focus calls it
	if !slices.Equal(h.docked, []bool{false, true}) || !slices.Equal(away, []bool{true, false}) {
		t.Errorf("shown: Dock %v, away %v; want the tile back and the window back, once", h.docked, away)
	}
	if h.timer.f != nil {
		t.Error("the hidden timer still runs")
	}
}

// The tray's Compose or a mailto: link while hidden to the menu bar: the
// compose window brings the Dock tile back, the main window stays hidden, and
// closing the compose window takes Godwit to the menu bar again.
func TestMenuBarComposeComesAndGoes(t *testing.T) {
	h := newMainCloseHarness(true)
	var away []bool
	h.m.onAway = func(a bool) { away = append(away, a) }
	h.m.close()

	h.compose = 1
	h.m.redock() // windows.OnChange, a compose window opened
	if !slices.Equal(h.docked, []bool{false, true}) {
		t.Fatalf("compose opened: Dock %v, want the tile back", h.docked)
	}
	if !slices.Equal(away, []bool{true}) {
		t.Errorf("compose opened: away %v; the main window is still hidden", away)
	}

	h.compose = 0
	h.m.close() // windows.OnChange, the last compose window closed
	if !slices.Equal(h.docked, []bool{false, true, false}) || !slices.Equal(away, []bool{true}) {
		t.Errorf("compose closed: Dock %v, away %v; want the tile gone again, one away", h.docked, away)
	}
}

// The interface's own exit, after hiddenExitAfter hidden, still quits where
// it exits (exitsHidden: not macOS, TestMainCloseStaysOnMacOS), with the
// backend staying, which gui's closeExit says; as does the quit that closing
// the window makes while 后台收信 stops with the window.
func TestMenuBarExitStillQuits(t *testing.T) {
	h := newMainCloseHarness(true)
	h.goos = "windows"
	h.m.close()
	h.timer.fire()
	if h.last() != closeExit {
		t.Errorf("after hiddenExitAfter: did %v, want the interface's exit", h.did)
	}

	h = newMainCloseHarness(false)
	h.m.close()
	if h.last() != closeQuit {
		t.Errorf("without background receiving: did %v, want the quit", h.did)
	}
}

// Minimizing (Windows and Linux without a tray) is out of sight too.
func TestMinimizeIsAway(t *testing.T) {
	h := newMainCloseHarness(true)
	var away []bool
	h.m.onAway = func(a bool) { away = append(away, a) }
	h.m.action = func(bool) closeAction { return closeMinimize }
	h.m.close()
	h.m.shown()
	if !slices.Equal(away, []bool{true, false}) {
		t.Errorf("away %v, want out of sight, then back", away)
	}
}
