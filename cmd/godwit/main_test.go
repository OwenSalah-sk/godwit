package main

import (
	"bytes"
	"context"
	"errors"
	"github.com/godwit-email/godwit/internal/theme"
	"image/png"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/godwit-email/godwit/app"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/events"
)

func TestAtLoginStart(t *testing.T) {
	always := core.Settings{BackgroundReceive: core.BackgroundReceiveAlways}
	both := core.Settings{LaunchAtLogin: true, BackgroundReceive: core.BackgroundReceiveAlways}
	login := core.Settings{LaunchAtLogin: true, BackgroundReceive: core.BackgroundReceiveUntilQuit, ShowTrayIcon: true}
	hidden := login
	hidden.StartHidden = true
	noTray := hidden
	noTray.ShowTrayIcon = false
	stops := hidden
	stops.BackgroundReceive = core.BackgroundReceiveStopOnClose
	for _, tc := range []struct {
		name    string
		goos    string
		atLogin bool
		st      core.Settings
		err     error
		want    loginStart
	}{
		{"一直继续 at login: the backend alone", "windows", true, always, nil, loginQuit},
		{"一直继续 at login on macOS: closed, not quit (Running in Background)", "darwin", true, always, nil, loginHidden},
		{"both at login: the window, one backend", "darwin", true, both, nil, loginShow},
		{"开机时自动启动 at login", "darwin", true, login, nil, loginShow},
		{"开机时自动启动 at login", "windows", true, core.Settings{LaunchAtLogin: true}, nil, loginShow},
		{"启动时收起到菜单栏 at login", "darwin", true, hidden, nil, loginHidden},
		{"启动时收起到菜单栏 without the tray icon: the window", "darwin", true, noTray, nil, loginShow},
		{"启动时收起到菜单栏 under 关窗后停止: the window", "darwin", true, stops, nil, loginShow},
		{"启动时收起到菜单栏 on Windows: the window", "windows", true, hidden, nil, loginShow},
		{"启动时收起到菜单栏, opened by the user", "darwin", false, hidden, nil, loginShow},
		{"a login item nothing wants", "windows", true, core.Settings{}, nil, loginQuit},
		{"a login item nothing wants, on macOS", "darwin", true, core.Settings{}, nil, loginQuit},
		{"unreadable settings keep the window", "darwin", true, always, errors.New("x"), loginShow},
		{"opened by the user", "darwin", false, always, nil, loginShow},
	} {
		if got := atLoginStart(tc.goos, tc.atLogin, tc.st, tc.err); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestWindowOptionsPerOS(t *testing.T) {
	for _, tc := range []struct {
		goos     string
		build    uint32
		vibrancy mygo.Vibrancy
		style    mygo.TitleBarStyle
		barH     int
	}{
		{"darwin", 0, mygo.VibrancySidebar, mygo.TitleBarHidden, 0},
		{"windows", 22621, mygo.VibrancyMica, mygo.TitleBarHiddenInset, 40},
		{"windows", 26100, mygo.VibrancyMica, mygo.TitleBarHiddenInset, 40},
		// Windows 10 and 11 21H2 draw no Mica: a transparent dark fill showed white (#979).
		{"windows", 19045, mygo.VibrancyNone, mygo.TitleBarHiddenInset, 40},
		{"windows", 22000, mygo.VibrancyNone, mygo.TitleBarHiddenInset, 40},
		{"linux", 0, mygo.VibrancyNone, mygo.TitleBarHiddenInset, 0},
	} {
		o := windowOptions(tc.goos, tc.build)
		if o.Width != 1280 || o.Height != 820 || o.MinWidth != 960 || o.MinHeight != 600 || o.StateKey != "main" || o.Title != "Godwit" {
			t.Errorf("%s: size %+v", tc.goos, o)
		}
		if o.TitleBarStyle != tc.style || o.Vibrancy != tc.vibrancy || o.TitleBarHeight != tc.barH {
			t.Errorf("%s %d: title bar %v %q %d", tc.goos, tc.build, o.TitleBarStyle, o.Vibrancy, o.TitleBarHeight)
		}
		if p := o.TrafficLightPosition; (tc.goos == "darwin") != (p != nil) || p != nil && 2*p.Y+trafficLightSize != theme.TopBarHeight {
			t.Errorf("%s: traffic lights %+v", tc.goos, p)
		}
	}
}

func TestUILocale(t *testing.T) {
	for _, tc := range []struct{ preference, system, want string }{
		{"", "zh-TW", ""},
		{"", "zh-HK", ""},
		{"", "zh-Hant", ""},
		{"", "zh-Latn", "zh-Hans"},
		{"", "zh-CN", ""},
		{"", "zh-Hans", ""},
		{"", "en-US", ""},
		{"", "fr-FR", ""},
		{"en", "zh-TW", "en"},
		{"zh-CN", "en-US", "zh-CN"},
		{"en-XA", "zh-TW", "en-XA"},
	} {
		if got := uiLocale(tc.preference, tc.system); got != tc.want {
			t.Errorf("uiLocale(%q, %q) = %q, want %q", tc.preference, tc.system, got, tc.want)
		}
	}
}

func TestCloseMinimizes(t *testing.T) {
	for _, tc := range []struct {
		goos     string
		hasTray  bool
		minimize bool
	}{
		{"darwin", true, false},
		{"darwin", false, false}, // the Dock reopens it
		{"windows", true, false},
		{"windows", false, true},
		{"linux", false, true},
	} {
		if got := closeMinimizes(tc.goos, tc.hasTray); got != tc.minimize {
			t.Errorf("closeMinimizes(%q, %v) = %v", tc.goos, tc.hasTray, got)
		}
	}
}

// Closing the main window while Godwit keeps running in the background hides
// it; once it stayed hidden long enough (expired) the interface exits, but not
// while a compose window is open; with 后台收信 at 关窗后停止 it quits,
// stopping the backend.
func TestMainCloseAction(t *testing.T) {
	for _, tc := range []struct {
		keep, expired bool
		compose       int
		goos          string
		hasTray       bool
		want          closeAction
	}{
		{false, false, 0, "darwin", true, closeQuit},
		{false, false, 2, "windows", true, closeQuit}, // the quit closes the compose windows, each saving
		{true, false, 0, "darwin", true, closeHide},
		{true, false, 0, "windows", false, closeMinimize}, // its taskbar entry is the way back meanwhile
		{true, true, 0, "darwin", true, closeHide},        // stays, off the Dock (exitsHidden)
		{true, true, 0, "darwin", false, closeHide},
		{true, true, 0, "windows", true, closeExit},
		{true, true, 0, "windows", false, closeExit}, // relaunching it is the way back, as with the tray
		{true, true, 1, "darwin", true, closeHide},   // decided again once the last one closes
	} {
		if got := mainCloseAction(tc.keep, tc.expired, tc.compose, tc.goos, tc.hasTray); got != tc.want {
			t.Errorf("mainCloseAction(%v, %v, %d, %q, %v) = %d, want %d", tc.keep, tc.expired, tc.compose, tc.goos, tc.hasTray, got, tc.want)
		}
	}
}

// fakeTimer is mainClose's timer: fire runs what is pending.
type fakeTimer struct {
	d       time.Duration
	f       func()
	started int
}

func (ft *fakeTimer) after(d time.Duration, f func()) func() bool {
	ft.d, ft.f = d, f
	ft.started++
	return func() bool { stopped := ft.f != nil; ft.f = nil; return stopped }
}

func (ft *fakeTimer) fire() {
	if f := ft.f; f != nil {
		ft.f = nil
		f()
	}
}

// mainCloseHarness is the GUI around a mainClose: the main window, its
// compose windows and the actions closing it took.
type mainCloseHarness struct {
	goos    string // "darwin" unless a test says otherwise
	keep    bool
	compose int
	visible bool
	noTray  bool
	did     []closeAction
	docked  []bool // the Dock tile's changes, shown or removed
	timer   fakeTimer
	m       *mainClose
}

func newMainCloseHarness(keep bool) *mainCloseHarness {
	h := &mainCloseHarness{goos: "darwin", keep: keep, visible: true}
	h.m = &mainClose{
		action: func(expired bool) closeAction {
			return mainCloseAction(h.keep, expired, h.compose, h.goos, !h.noTray)
		},
		do: func(act closeAction) {
			h.did = append(h.did, act)
			if act == closeHide {
				h.visible = false
			}
		},
		hidden:  func() bool { return !h.visible },
		after:   h.timer.after,
		offDock: func() bool { return hidesDock(h.goos, !h.noTray, h.compose) },
		dock:    func(show bool) { h.docked = append(h.docked, show) },
	}
	return h
}

func (h *mainCloseHarness) last() closeAction { return h.did[len(h.did)-1] }

// Closing the main window under 一直继续 hides it, the interface staying for
// hiddenExitAfter; then it exits, the backend staying to notify (#738).
func TestMainCloseHidesThenExits(t *testing.T) {
	h := newMainCloseHarness(true)
	h.goos = "windows" // exits; macOS stays (TestMainCloseStaysOnMacOS)
	h.m.close()
	if h.last() != closeHide || h.timer.f == nil || h.timer.d != hiddenExitAfter {
		t.Fatalf("close: did %v, timer %v; want a hide and a %v timer", h.did, h.timer.d, hiddenExitAfter)
	}
	if hiddenExitAfter != 5*time.Minute {
		t.Errorf("hiddenExitAfter = %v; the maintainer chose 5 minutes", hiddenExitAfter)
	}
	h.timer.fire()
	if h.last() != closeExit { // closeExit leaves the backend running (gui's leaveBackend)
		t.Errorf("timer fired: did %v, want the interface's exit", h.did)
	}
}

// A download or import the interface runs keeps it hidden a round more each
// time the timer fires, then it exits once that work is done.
func TestMainCloseWaitsForBusy(t *testing.T) {
	h := newMainCloseHarness(true)
	h.goos = "windows" // exits; macOS stays (TestMainCloseStaysOnMacOS)
	busy := true
	h.m.busy = func() bool { return busy }
	h.m.close()
	h.timer.fire()
	if h.last() != closeHide || h.timer.f == nil || h.timer.started != 2 {
		t.Fatalf("timer fired while busy: did %v, timers %d; want a hide and a new wait", h.did, h.timer.started)
	}
	busy = false
	h.timer.fire()
	if h.last() != closeExit {
		t.Errorf("timer fired once idle: did %v, want the interface's exit", h.did)
	}
}

// Showing the window again before the timer fires cancels it: the same
// interface stays, and a later close starts a fresh wait.
func TestMainCloseReopenCancels(t *testing.T) {
	h := newMainCloseHarness(true)
	h.goos = "windows" // exits; macOS stays (TestMainCloseStaysOnMacOS)
	h.m.close()
	h.visible = true
	h.m.shown()
	if h.timer.f != nil {
		t.Fatal("shown left the timer running")
	}
	h.m.close()
	if h.timer.started != 2 || h.last() != closeHide {
		t.Fatalf("second close: %d timers, did %v; want a fresh wait", h.timer.started, h.did)
	}
	h.timer.fire()
	if h.last() != closeExit {
		t.Errorf("did %v, want the exit after the second wait", h.did)
	}
}

// A show the window's events missed still keeps the interface: the timer
// exits only a window still hidden.
func TestMainCloseVisibleWindowStays(t *testing.T) {
	h := newMainCloseHarness(true)
	h.m.close()
	h.visible = true // shown without a focus event
	h.timer.fire()
	if h.last() != closeHide {
		t.Errorf("did %v; a visible window must not exit", h.did)
	}
	h.visible = false
	h.m.close() // its next close waits afresh
	if h.timer.started != 2 {
		t.Errorf("%d timers, want a fresh wait", h.timer.started)
	}
}

// With a compose window open when the timer fires, the interface exits once
// the last one closes (gui calls close again then).
func TestMainCloseComposeDelaysExit(t *testing.T) {
	h := newMainCloseHarness(true)
	h.goos = "windows" // exits; macOS stays (TestMainCloseStaysOnMacOS)
	h.m.close()
	h.compose = 1
	h.timer.fire()
	if h.last() == closeExit {
		t.Fatal("exited with a compose window open")
	}
	h.compose = 0
	h.m.close()
	if h.last() != closeExit {
		t.Errorf("did %v, want the exit once the compose window closed", h.did)
	}
}

// With 后台收信 at 关窗后停止 closing quits at once, starting no timer.
func TestMainCloseQuitsWithoutKeep(t *testing.T) {
	h := newMainCloseHarness(false)
	h.m.close()
	if h.last() != closeQuit || h.timer.started != 0 {
		t.Errorf("did %v with %d timers, want the quit and none", h.did, h.timer.started)
	}
}

func TestHidesDock(t *testing.T) {
	for _, tc := range []struct {
		goos    string
		hasTray bool
		compose int
		want    bool
	}{
		{"darwin", true, 0, true},
		{"darwin", false, 0, false}, // the Dock tile is the only way back
		{"darwin", true, 1, false},  // the compose window stays findable
		{"windows", true, 0, false},
		{"linux", true, 0, false},
	} {
		if got := hidesDock(tc.goos, tc.hasTray, tc.compose); got != tc.want {
			t.Errorf("hidesDock(%q, %v, %d) = %v", tc.goos, tc.hasTray, tc.compose, got)
		}
	}
}

// On macOS with the tray, closing the main window takes Godwit off the Dock
// at once, and showing it again brings the tile back, once (#898).
func TestMainCloseLeavesDock(t *testing.T) {
	h := newMainCloseHarness(true)
	h.m.close()
	if !slices.Equal(h.docked, []bool{false}) {
		t.Fatalf("close: Dock %v, want the tile removed", h.docked)
	}
	h.m.close() // decided again while closed
	if len(h.docked) != 1 {
		t.Errorf("second close: Dock %v, want no change", h.docked)
	}
	h.visible = true
	h.m.shown()
	h.m.shown() // every focus calls it
	if !slices.Equal(h.docked, []bool{false, true}) {
		t.Errorf("shown: Dock %v, want the tile back once", h.docked)
	}
}

// Without the tray the Dock tile is the way back: closing keeps it.
func TestMainCloseKeepsDockWithoutTray(t *testing.T) {
	h := newMainCloseHarness(true)
	h.noTray = true
	h.m.close()
	h.m.shown()
	if h.last() != closeHide || len(h.docked) != 0 {
		t.Errorf("did %v, Dock %v; want a hide and the tile kept", h.did, h.docked)
	}
}

// A compose window keeps the tile while it is open; once the last closes,
// the window's close is decided again and the tile goes. One opening while
// the window is closed brings the tile back.
func TestMainCloseDockWaitsForCompose(t *testing.T) {
	h := newMainCloseHarness(true)
	h.compose = 1
	h.m.close()
	if len(h.docked) != 0 {
		t.Fatalf("close with a compose window: Dock %v, want the tile kept", h.docked)
	}
	h.compose = 0
	h.m.close()
	if !slices.Equal(h.docked, []bool{false}) {
		t.Fatalf("last compose window closed: Dock %v, want the tile removed", h.docked)
	}
	h.compose = 1
	h.m.redock()
	if !slices.Equal(h.docked, []bool{false, true}) {
		t.Errorf("compose opened: Dock %v, want the tile back", h.docked)
	}
}

// Closing that quits leaves the Dock alone: the process ends.
func TestMainCloseQuitKeepsDock(t *testing.T) {
	h := newMainCloseHarness(false)
	h.m.close()
	if len(h.docked) != 0 {
		t.Errorf("Dock %v, want no change", h.docked)
	}
}

// A second launch's arguments, handed to the running interface, say what it opens.
func TestOpenArg(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{nil, app.OpenWindow}, // the user launching it again
		{[]string{"-psn_0_123"}, app.OpenWindow},
		{[]string{"--data-dir", "/d", "--open", "message:3"}, "message:3"},
		{[]string{"--open=compose"}, app.OpenCompose},
		{[]string{"-open", "account:2"}, "account:2"},
		{[]string{"--open"}, app.OpenWindow},
		{[]string{"--data-dir", "/d", "--open=godwit://draft/4"}, "godwit://draft/4"},
		{[]string{"mailto:lena@example.com?subject=Hi"}, app.OpenWindow},     // OnOpenURL drafts it
		{[]string{"--data-dir", "/d", "godwit://message/3"}, app.OpenWindow}, // and opens this
		{[]string{"godwit://message/3", "--open", "compose"}, app.OpenCompose},
	} {
		if got := openArg(tc.args); got != tc.want {
			t.Errorf("openArg(%q) = %q, want %q", tc.args, got, tc.want)
		}
	}
}

func TestTrayIcon(t *testing.T) {
	for _, goos := range []string{"darwin", "windows"} {
		t.Run(goos, func(t *testing.T) { checkTrayIcon(t, trayBoxFor(goos)) })
	}
}

func checkTrayIcon(t *testing.T, box trayBox) {
	b, err := trayIcon(box)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(b))
	if err != nil || img.Bounds().Dx() != int(box.w) || img.Bounds().Dy() != int(box.h) {
		t.Fatalf("tray icon %v, %v", img.Bounds(), err)
	}
	if _, _, _, a := img.At(0, 0).RGBA(); a != 0 {
		t.Fatal("the corner is not transparent")
	}
	trayW, trayH, trayInkW := int(box.w), int(box.h), int(box.inkW)
	ink := false // the mark is black: a template image
	x0, y0, x1, y1 := trayW, trayH, 0, 0
	for y := range trayH {
		for x := range trayW {
			r, g, bl, a := img.At(x, y).RGBA()
			if a == 0xffff && r|g|bl == 0 {
				ink = true
			}
			if a > 0x1000 {
				x0, y0, x1, y1 = min(x0, x), min(y0, y), max(x1, x), max(y1, y)
			}
		}
	}
	if !ink {
		t.Fatal("no black mark")
	}
	// The bird fills the width, box.inkW of it, centred both ways: within 2 px
	// (1 point), as the renderer snaps the picture's fractional edge.
	if w := x1 - x0 + 1; w < trayInkW-2 || w > trayInkW+1 {
		t.Errorf("mark %d px wide, want %d", w, trayInkW)
	}
	if l, r := x0, trayW-1-x1; l-r < -2 || l-r > 2 {
		t.Errorf("mark off centre across: %d px left, %d right", l, r)
	}
	if top, bot := y0, trayH-1-y1; top-bot < -2 || top-bot > 2 {
		t.Errorf("mark off centre down: %d px above, %d below", top, bot)
	}
}

// What showUI asks a connected interface for.
func TestOpenEvent(t *testing.T) {
	for what, want := range map[string]events.Event{
		app.OpenWindow:     {Type: events.OpenRequested},
		app.OpenCompose:    {Type: events.ComposeRequested},
		"draft:3":          {Type: events.OpenRequested, Open: "draft:3"},
		"mailto:a@example": {Type: events.OpenRequested, Open: "mailto:a@example"},
		"godwit://draft/3": {Type: events.OpenRequested, Open: "godwit://draft/3"},
		"message:3":        {Type: events.NotificationClicked, Notification: "message:3"},
		"mcp_send:1":       {Type: events.NotificationClicked, Notification: "mcp_send:1"},
	} {
		if got := openEvent(what); !reflect.DeepEqual(got, want) {
			t.Errorf("openEvent(%q) = %+v, want %+v", what, got, want)
		}
	}
}

// godwit open hands its target to an interface it starts (uiCmd), which
// passes it on to the running one; a target Godwit does not open is a usage
// error.
func TestOpenCmd(t *testing.T) {
	l := launchesUIs(t)
	dir := shortDir(t)
	var stdout, stderr bytes.Buffer
	for _, target := range []string{"draft:4", "mailto:bob@example.com?subject=Hi"} {
		if code := run(context.Background(), []string{"open", "--data-dir", dir, target}, nil, &stdout, &stderr); code != 0 {
			t.Fatalf("godwit open %s: exit %d: %s", target, code, stderr.String())
		}
	}
	want := [][]string{{"--data-dir", dir, "--open=draft:4"}, {"--data-dir", dir, "--open=mailto:bob@example.com?subject=Hi"}}
	if got := l.all(); !slices.EqualFunc(got, want, slices.Equal) {
		t.Fatalf("interfaces started with %q, want %q", got, want)
	}
	for _, args := range [][]string{{"open"}, {"open", "https://example.com"}, {"open", "draft:x"}, {"open", "draft:1", "draft:2"}} {
		stderr.Reset()
		if code := run(context.Background(), args, nil, &stdout, &stderr); code != 2 {
			t.Errorf("%q: exit %d, want 2", args, code)
		}
	}
	if n := len(l.all()); n != 2 {
		t.Fatalf("%d interfaces started for bad targets", n-2)
	}
}

// On macOS the interface never exits while hidden: macOS 27 marks the Dock
// tile of an app whose process quit while a process it started (the
// backend) runs on, "Running in Background", even with that process's menu
// bar icon. Staying as an accessory app (off the Dock) is what Apple's
// "Managing ongoing background processes" leaves unmarked.
func TestMainCloseStaysOnMacOS(t *testing.T) {
	h := newMainCloseHarness(true)
	h.m.close()
	h.timer.fire()
	if slices.Contains(h.did, closeExit) {
		t.Fatalf("did %v: the interface exited on macOS", h.did)
	}
	if !slices.Equal(h.docked, []bool{false}) {
		t.Fatalf("Dock changes %v, want it gone once and kept gone", h.docked)
	}
	h.noTray = true // without the tray the Dock tile stays the way back; still no exit
	h.m.shown()
	h.visible = true
	h.m.close()
	h.timer.fire()
	if slices.Contains(h.did, closeExit) {
		t.Fatalf("did %v: the interface exited on macOS without the tray", h.did)
	}
}
