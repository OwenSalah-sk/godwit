package app

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/internal/i18n"
)

// trayStub is the Service as the interface sees it, with the backend's tray
// shown or not.
type trayStub struct {
	Service
	shown bool
}

func (s trayStub) TrayShown(context.Context) (bool, error) { return s.shown, nil }

// ⌘Q keeps Godwit in the menu bar only where the menu bar can hold it: on
// macOS, with the setting on, the tray icon really showing (the user did not
// hide it, and the system has a tray) and the backend receiving on after the
// window closes. Every other case quits, as before the setting.
func TestQuitToMenuBarDecision(t *testing.T) {
	old := goos
	t.Cleanup(func() { goos = old })
	h := newHarness(t)
	h.until("settings loaded", func() bool { return h.app.loaded })
	for _, tc := range []struct {
		name      string
		goos      string
		set       func(*core.Settings)
		trayShown bool // what the backend says
		want      bool
	}{
		{"on", "darwin", func(st *core.Settings) {}, true, true},
		{"off", "darwin", func(st *core.Settings) { st.QuitToMenuBar = false }, true, false},
		{"always receiving", "darwin", func(st *core.Settings) { st.BackgroundReceive = core.BackgroundReceiveAlways }, true, true},
		{"stops as the window closes", "darwin", func(st *core.Settings) { st.BackgroundReceive = core.BackgroundReceiveStopOnClose }, true, false},
		{"tray icon turned off", "darwin", func(st *core.Settings) { st.ShowTrayIcon = false }, false, false},
		{"tray icon on, the system has no tray", "darwin", func(st *core.Settings) {}, false, false},
		{"Windows", "windows", func(st *core.Settings) {}, true, false},
		{"Linux", "linux", func(st *core.Settings) {}, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			goos = tc.goos
			st := core.Settings{QuitToMenuBar: true, ShowTrayIcon: true, BackgroundReceive: core.BackgroundReceiveUntilQuit}
			tc.set(&st)
			h.app.settings = st
			h.app.svc = trayStub{h.app.svc, tc.trayShown}
			t.Cleanup(func() { h.app.svc = h.app.svc.(trayStub).Service })
			if got := h.app.QuitToMenuBar(); got != tc.want {
				t.Errorf("QuitToMenuBar() = %v, want %v", got, tc.want)
			}
		})
	}
}

// The tray's Quit, as the backend asks the interface to (QuitRequested), quits
// for real with the setting on: only ⌘Q is held back.
func TestTrayQuitQuitsWithQuitToMenuBar(t *testing.T) {
	old := goos
	goos = "darwin"
	t.Cleanup(func() { goos = old })
	h := newHarness(t)
	h.until("settings loaded", func() bool { return h.app.loaded })
	h.setLayout(func(st *core.Settings) { st.QuitToMenuBar, st.ShowTrayIcon = true, true })
	h.until("the setting saved", func() bool {
		st, err := h.env.Svc.GetSettings(context.Background())
		return err == nil && st.QuitToMenuBar
	})
	if !QuitsToMenuBar(h.app.settings) {
		t.Fatal("the setting is not in force: the test would prove nothing")
	}
	h.env.Svc.Publish(events.Event{Type: events.QuitRequested})
	h.until("the App to quit", func() bool { return h.quits.Load() == 1 })
}

// Settings › General › Startup offers ⌘Q keeps Godwit in the menu bar on macOS
// while the tray icon shows and the backend keeps on after the window closes;
// the switch is saved.
func TestSettingsQuitToMenuBarRow(t *testing.T) {
	old := goos
	goos = "darwin"
	t.Cleanup(func() { goos = old })
	h, _ := withAccount(t)
	row := i18n.T("settings.quit_to_menu_bar")
	h.openSettings("general")
	h.see(i18n.T("settings.show_tray_icon"))
	h.see(row)
	h.see(i18n.T("settings.quit_to_menu_bar.help"))
	if h.app.settings.QuitToMenuBar {
		t.Fatal("on by default")
	}

	h.click(row)
	h.until("saved on", func() bool {
		st, err := h.env.Svc.GetSettings(context.Background())
		return err == nil && st.QuitToMenuBar
	})

	// Without the tray icon there is no way back from the menu bar: no row.
	h.click(i18n.T("settings.show_tray_icon"))
	h.until("the row gone with the icon", func() bool { return !h.tt.HasText(row) })
	h.click(i18n.T("settings.show_tray_icon"))
	h.see(row)

	// Nor where closing the window stops Godwit.
	h.setLayout(func(st *core.Settings) { st.BackgroundReceive = core.BackgroundReceiveStopOnClose })
	h.until("the row gone with background receiving", func() bool { return !h.tt.HasText(row) })
}

// ⌘Q is a macOS habit: the row is not on Windows or Linux, whose window close
// already goes to the tray.
func TestSettingsQuitToMenuBarRowOnlyOnMac(t *testing.T) {
	old := goos
	t.Cleanup(func() { goos = old })
	for _, system := range []string{"windows", "linux"} {
		t.Run(system, func(t *testing.T) {
			goos = system
			h, _ := withAccount(t)
			h.openSettings("general")
			h.see(i18n.T("settings.show_tray_icon"))
			if h.tt.HasText(i18n.T("settings.quit_to_menu_bar")) {
				t.Errorf("%s shows the ⌘Q row", system)
			}
		})
	}
}

// Out of sight, the main window's minute tick stops; back, it starts at once.
func TestOffScreenStopsTheMinuteTick(t *testing.T) {
	h := newHarness(t)
	h.until("settings loaded", func() bool { return h.app.loaded })
	a := h.app
	a.tick()
	if !a.ticking {
		t.Fatal("the tick did not start")
	}
	a.SetOffScreen(true)
	h.advance(time.Minute) // the one waiting fires, and does not start another
	if a.ticking {
		t.Fatal("the tick goes on while the window is out of sight")
	}
	a.tick() // a sync event asks for one
	if a.ticking {
		t.Fatal("a sync event started the tick while the window is out of sight")
	}
	a.SetOffScreen(false)
	if !a.ticking {
		t.Fatal("the tick did not come back with the window")
	}
}

// The way back from the menu bar is the tray icon: the tray's own Hide menu
// bar icon, chosen while the window is out of sight, brings the window (and
// the Dock tile) back; with the window in sight it changes nothing.
func TestHidingTheTrayIconBringsBackTheHiddenWindow(t *testing.T) {
	h := newHarness(t)
	h.until("settings loaded", func() bool { return h.app.loaded })
	shown := func() int {
		return len(slices.DeleteFunc(h.plat.Calls(), func(c string) bool { return c != "ShowWindow" }))
	}
	on, off := core.Settings{ShowTrayIcon: true}, core.Settings{}

	n := shown()
	h.app.settingsEffects(on, off, false)
	if shown() != n {
		t.Error("the window showed although it was in sight")
	}
	h.app.SetOffScreen(true)
	h.app.settingsEffects(on, on, false)
	if shown() != n {
		t.Error("the window showed with the icon still there")
	}
	h.app.settingsEffects(on, off, false)
	if shown() != n+1 {
		t.Errorf("hiding the icon: %d shows, want %d", shown(), n+1)
	}
}

// Settings › General › Startup offers 启动时收起到菜单栏 under 开机时自动启动
// on macOS, while the tray icon (the way to the window) shows and the backend
// keeps on after the window closes; the switch is saved and in force.
func TestSettingsStartHiddenRow(t *testing.T) {
	old := goos
	goos = "darwin"
	t.Cleanup(func() { goos = old })
	h, _ := withAccount(t)
	row := i18n.T("settings.start_hidden")
	h.openSettings("general")
	h.see(i18n.T("settings.show_tray_icon"))
	if h.tt.HasText(row) {
		t.Fatal("the row shows without 开机时自动启动")
	}
	h.setLayout(func(st *core.Settings) { st.LaunchAtLogin = true })
	h.see(row)
	h.see(i18n.T("settings.start_hidden.help"))
	if h.app.settings.StartHidden {
		t.Fatal("on by default")
	}

	h.click(row)
	h.until("saved on", func() bool {
		st, err := h.env.Svc.GetSettings(context.Background())
		return err == nil && st.StartHidden && StartsHidden("darwin", st)
	})

	h.click(i18n.T("settings.show_tray_icon"))
	h.until("the row gone with the icon", func() bool { return !h.tt.HasText(row) })
	if StartsHidden("darwin", h.app.settings) {
		t.Error("starts hidden without the tray icon")
	}
	h.click(i18n.T("settings.show_tray_icon"))
	h.see(row)
	h.setLayout(func(st *core.Settings) { st.BackgroundReceive = core.BackgroundReceiveStopOnClose })
	h.until("the row gone with background receiving", func() bool { return !h.tt.HasText(row) })
}
