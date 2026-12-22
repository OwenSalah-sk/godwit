package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/godwit-email/godwit/app"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/ai"
	"github.com/godwit-email/godwit/core/events"
	gomail "github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/perftrace"
	"github.com/godwit-email/godwit/internal/syslang"
	"github.com/godwit-email/godwit/ownerlock"
	"github.com/godwit-email/godwit/rpc"
	"github.com/godwit-email/godwit/rpcbind"
)

// inMain is true only when main() entered on the process's main OS thread;
// in-process tests calling run on spawned goroutines stay off mygo.App.Run.
var inMain bool

type headlessPlatform interface {
	app.NotificationSink
	BindTray(trayActions)
	SetTrayAppearance(string)
	SetTrayVisible(visible bool)
	SetTrayQuitStop(on bool)
	SetTrayUnread(n int)
	SetSignInCodes(codes []core.SignInCode)
	ShowSignInCode(code *core.SignInCode)
	SetThemeSource(theme string)
	SetLanguage(uiLang, sysLang string)
}

type headlessDesktop struct {
	translator  func() core.SystemTranslator
	openURL     func(string) error
	printPDF    func(context.Context, string) ([]byte, error)
	post        func(func())
	clock       app.Clock
	newPlatform func(dataDir string, svc *core.Service) headlessPlatform
	run         func(ctx context.Context, ready func(stop func())) (started bool, err error)
	// quitEvent is the backend's answer to a quit of its loop (OnBeforeQuit):
	// whether to hold it back (PreventDefault). ending: the system ends the
	// session, which is never held. headless sets it before run.
	quitEvent func(ending bool) (hold bool)
}

var chooseHeadlessDesktop = defaultHeadlessDesktop

func defaultHeadlessDesktop() *headlessDesktop {
	if !inMain || os.Getenv("GODWIT_HEADLESS_DESKTOP") == "0" || !hasGraphicalSession() {
		return nil
	}
	return mygoHeadlessDesktop()
}

func linuxHasDisplay(getenv func(string) string) bool {
	return getenv("DISPLAY") != "" || getenv("WAYLAND_DISPLAY") != ""
}

// mygoHeadlessDesktop runs the native event loop as an accessory process (no
// Dock or switcher entry, no single-instance lock, no persistent window) so
// the tray, notifications, system translation, link opening and temporary
// hidden PDF pages work as they do in the interface.
func mygoHeadlessDesktop() *headlessDesktop {
	var plat *platform
	var svc *core.Service // main thread, as the clicks
	var dataDir string
	var d *headlessDesktop
	d = &headlessDesktop{
		translator: systemTranslator,
		openURL:    mygo.Shell.OpenExternal,
		printPDF:   printPDF,
		post:       mygo.RunOnMain,
		newPlatform: func(dir string, s *core.Service) headlessPlatform {
			svc, dataDir = s, dir
			plat = &platform{dataDir: dir, svc: s}
			return plat
		},
		run: func(ctx context.Context, ready func(stop func())) (bool, error) {
			mygo.App.SetName("Godwit")
			mygo.App.SetActivationPolicy(mygo.ActivationPolicyAccessory)
			disableAutomaticTermination()
			offClosed := mygo.App.OnWindowAllClosed(func() {}) // temporary PDF or banner windows close without quitting
			defer offClosed()
			offLocale := mygo.App.OnLocaleChanged(func(locale string) {
				i18n.SetLanguage(locale)
				if plat != nil && plat.updateTray != nil {
					plat.updateTray()
				}
			})
			defer offLocale()
			offClick := mygo.App.OnNotificationClick(func(id string) {
				if svc != nil {
					_ = showUI(svc, dataDir, id) // logged there
				}
			})
			defer offClick()
			// A mailto: or godwit: link the system handed this process, the
			// same bundle as the interface (ADR 0070): the interface opens it.
			offURL := mygo.App.OnOpenURL(func(u string) {
				if svc != nil && app.IsOpenURL(u) {
					_ = showUI(svc, dataDir, u) // logged there
				}
			})
			defer offURL()
			// Godwit opened again (Dock, Finder) while only this backend runs:
			// the system may hand the reopen to it, the same bundle.
			offActivate := mygo.App.OnActivate(func(visible bool) {
				backendReopened(visible, func() {
					mygo.App.SetActivationPolicy(mygo.ActivationPolicyAccessory)
				}, func() {
					if svc != nil {
						_ = showUI(svc, dataDir, app.OpenWindow) // logged there
					}
				})
			})
			defer offActivate()
			// A quit the backend did not ask for itself: a quit Apple Event
			// (AppleScript, a launcher, the Dock), or the session ending, which
			// macOS sends as the same event (quitEndsSession tells it by its
			// reason) and MyGo reports as SessionEnding elsewhere. Held, it
			// answers the sender "canceled": never for the session's end, whose
			// logout that answer would stop.
			offQuit := mygo.App.OnBeforeQuit(func(e *mygo.QuitEvent) {
				ending := e.SessionEnding || quitEndsSession()
				if d.quitEvent != nil && d.quitEvent(ending) && !ending {
					e.PreventDefault()
				}
			})
			defer offQuit()
			defer context.AfterFunc(ctx, mygo.App.Quit)()
			started := false
			mygo.App.WhenReady(func() {
				started = true
				if ctx.Err() != nil {
					mygo.App.Quit()
					return
				}
				ready(mygo.App.Quit)
			})
			err := mygo.App.Run()
			return started, err
		},
	}
	return d
}

// backendReopened handles Godwit opened again while only the backend runs.
// macOS brings the running process to the front for the open, and on
// current versions makes it a regular app with its own Dock tile and menu
// bar, the accessory policy set at start notwithstanding: the backend leaves
// the Dock again (accessory) before it hands the open to an interface, which
// would otherwise show a second Godwit in the Dock (#793). show starts or
// shows the interface, when no window of the backend shows.
func backendReopened(visible bool, accessory, show func()) {
	accessory()
	if !visible {
		show()
	}
}

// headless owns dataDir and serves the Local API until ctx ends, then closes
// the server, the notifier, the Service and the lock, in that order. Logs go
// to stderr through Service.Redact. uiStarted: the interface started it, so
// external access follows Settings.LocalAPI and the interface's quit stops it
// (StopUIBackend), and under mygo dev its going in any way (StopWithUI); a
// user's --headless serves external clients always and outlives any
// interface. A failed start exits with the code the interface
// tells the user by (exitAnotherOwner, exitLockFailed, exitOpenDenied, else 1).
func headless(ctx context.Context, dataDir string, stderr io.Writer, uiStarted bool) int {
	ignoreSIGPIPE()
	detect := sync.OnceValue(syslang.Detect) // macOS asks a subprocess: meanwhile the lock is taken
	go detect()
	release, err := ownerlock.Acquire(dataDir)
	// The interface's backend waits a little for one still quitting (a
	// version replacement, a quit just before) before it exits for the
	// interface to start another (connectBackend, up to ownerWait).
	for wait := time.Now().Add(ownerRetry); uiStarted && errors.Is(err, ownerlock.ErrAnotherOwner) && time.Now().Before(wait) && ctx.Err() == nil; {
		time.Sleep(100 * time.Millisecond)
		release, err = ownerlock.Acquire(dataDir)
	}
	lang := detect()
	perftrace.Mark("lock_and_language")
	if errors.Is(err, ownerlock.ErrAnotherOwner) {
		i18n.SetLanguage(lang)
		fmt.Fprintln(stderr, i18n.T("app.another_owner"))
		return exitAnotherOwner
	}
	if err != nil {
		fmt.Fprintln(stderr, "godwit:", err)
		return exitLockFailed
	}
	defer release()
	reg, err := registrySource()
	if err != nil {
		fmt.Fprintln(stderr, "godwit:", err)
		return 1
	}
	if d := chooseHeadlessDesktop(); d != nil && d.run != nil {
		var shutdown func() int
		var quitEvent atomic.Pointer[func(ending bool) bool] // the server's, once it serves
		d.quitEvent = func(ending bool) bool {
			f := quitEvent.Load()
			return f != nil && (*f)(ending)
		}
		code := 0
		started, err := d.run(ctx, func(stop func()) {
			var answer func(ending bool) bool
			shutdown, answer, code = startHeadlessServer(ctx, dataDir, stderr, lang, reg, d, stop, uiStarted)
			if shutdown == nil {
				stop()
				return
			}
			quitEvent.Store(&answer)
		})
		if started {
			if shutdown != nil {
				code = shutdown()
			}
			if err != nil && code == 0 {
				fmt.Fprintln(stderr, "godwit:", err)
				return 1
			}
			return code
		}
		if ctx.Err() != nil {
			return 0
		}
	}
	waitCtx, stopWait := context.WithCancel(ctx)
	defer stopWait()
	shutdown, _, code := startHeadlessServer(ctx, dataDir, stderr, lang, reg, perfTrayDesktop(), stopWait, uiStarted)
	if shutdown == nil {
		return code
	}
	<-waitCtx.Done()
	return shutdown()
}

// startHeadlessServer opens the Service and serves the Local API on dataDir;
// onStop is the backend's usual close path, run when it is asked to stop.
// It returns the shutdown, which says what code to exit with, and the
// answer to a quit of the desktop loop the backend did not ask for itself
// (headlessDesktop.quitEvent); a nil shutdown failed to start, with its code.
func startHeadlessServer(ctx context.Context, dataDir string, stderr io.Writer, lang string, reg *core.RegistrySource, d *headlessDesktop, onStop func(), uiStarted bool) (func() int, func(ending bool) bool, int) {
	// stopping: the backend asked its own stop (a quit it held, the tray, an
	// interface's StopUIBackend): the quit of the loop that follows is not
	// held again.
	var stopping atomic.Bool
	if stop := onStop; stop != nil {
		onStop = func() { stopping.Store(true); stop() }
	}
	opts := core.Options{
		DataDir:           dataDir,
		AutoSync:          true,
		LabelMail:         true,
		SecurityMail:      true,
		SummarizeMail:     true,
		SystemLanguage:    lang,
		Registry:          reg,
		ModelsDev:         ai.ModelsDevURL,
		AppVersion:        app.Version,
		AppleIntelligence: appleIntelligence(),
		GuardCoreML:       guardCoreML(),
		ExternalDir:       externalDir(dataDir),
	}
	if d != nil {
		if d.translator != nil {
			opts.SystemTranslator = d.translator()
		}
		opts.OpenURL = d.openURL
		opts.PrintPDF = d.printPDF
	}
	var trayShown func() bool // set with the platform, before the Local API serves
	if uiStarted {
		opts.StopUIBackend = onStop
		opts.StopWithUI = os.Getenv("MYGO_ENV") == "development" // mygo dev runs the interface so; we inherit it
	}
	opts.TrayShown = func() bool { return trayShown != nil && trayShown() }
	var show func(what string) error // set with the Service, before the Local API serves
	if d != nil {                    // a desktop session: a window can be shown, or the interface started
		opts.ShowUI = func(what string) error { return show(what) }
	}
	mcpHTTP := newBackendMCPHTTP(dataDir, !uiStarted)
	opts.MCPHTTPStatus = mcpHTTP.Status
	var notifyMCP func(id int64) bool // set with the platform, before the Local API serves
	if d != nil && d.newPlatform != nil {
		opts.NotifyMCPSend = func(id int64) bool { return notifyMCP != nil && notifyMCP(id) }
	}
	kr, err := keyringFromEnv()
	if err != nil {
		fmt.Fprintln(stderr, "godwit:", err)
		return nil, nil, 1
	}
	opts.Keyring = kr
	// The log on disk too, for a report after this process is gone; a report
	// reads it, so its lines from before a restart go along.
	logFile, logFileErr := core.OpenLogFile(dataDir)
	if logFileErr == nil {
		opts.RecentLog = func() string { return core.ReadLogTail(dataDir, core.RecentLogMax) }
	}
	perftrace.Mark("headless.prep")
	svc, err := core.New(ctx, opts)
	perftrace.Mark("core.New")
	if err != nil {
		if logFile != nil {
			_ = logFile.Close()
		}
		fmt.Fprintln(stderr, "godwit:", err)
		if errors.Is(err, fs.ErrPermission) {
			return nil, nil, exitOpenDenied
		}
		return nil, nil, 1
	}
	show = func(what string) error { return showUI(svc, dataDir, what) }
	old := slog.Default() // the log package follows slog's default
	out := logOutput(stderr)
	if logFileErr == nil {
		out = io.MultiWriter(out, bestEffort{logFile})
	}
	slog.SetDefault(slog.New(newLogHandler(out, svc.Redact)))
	if logFileErr != nil {
		slog.Warn("opening the log file", "err", logFileErr)
	}
	closeSvc := func() {
		svc.Close() // still logging through Redact
		slog.SetDefault(old)
		if logFile != nil {
			_ = logFile.Close()
		}
	}

	// No interface is in front yet: a backend the interface started follows
	// 后台同步 until one reports foreground (a login start under 一直继续 may
	// never get one). The user's --headless has no window to be behind.
	st, stErr := svc.GetSettings(ctx)
	if stErr == nil && uiStarted {
		svc.SetInboxOnly(st.BackgroundSync != core.BackgroundSyncAll)
	}
	external := true
	if uiStarted {
		external = stErr == nil && st.LocalAPI
	}
	srv, err := rpcbind.ListenWith(dataDir, svc, rpcbind.ListenOptions{Version: app.Version, External: external, UIStarted: uiStarted})
	perftrace.Mark("listen")
	if err != nil {
		slog.Error("listen", "err", err)
		closeSvc()
		return nil, nil, 1
	}

	var sink app.NotificationSink = noNotifySink{}
	var post func(func())
	var clock app.Clock
	var tray *backendTray
	logWarn := func(format string, args ...any) { slog.Warn(fmt.Sprintf(format, args...)) }
	if d != nil {
		clock = d.clock
		post = d.post
		if post == nil {
			var postMu sync.Mutex
			post = func(fn func()) {
				postMu.Lock()
				defer postMu.Unlock()
				fn()
			}
		}
		if d.newPlatform != nil {
			if plat := d.newPlatform(dataDir, svc); plat != nil {
				sink = plat
				notifyMCP = func(id int64) bool { return notifyMCPSend(plat, id) }
				if ts, ok := plat.(interface{ TrayShown() bool }); ok {
					trayShown = ts.TrayShown
				}
				tray = newBackendTray(svc, plat, lang, post, clock, logWarn, func(what string) { _ = showUI(svc, dataDir, what) },
					func() { quitFromTray(svc, onStop) })
			}
		}
	}
	claims := new(app.NotificationClaims)
	var handOff func(int64)
	if tray != nil {
		tray.claimAlert = claims.Claim
		handOff = tray.recheckCode
	}
	notifier := app.NewMailNotifier(app.MailNotifierDeps{
		ClaimAlert: claims.Claim,
		HandOff:    handOff,
		ReleaseAlert: func(id int64) {
			claims.Release(id)
			if tray != nil {
				tray.recheckCode(id)
			}
		},
		Svc:        svc,
		Sink:       sink,
		Clock:      clock,
		Foreground: svc.UIForeground,
		Language:   func() string { return lang },
		Post:       post,
		Logf:       logWarn,
		Gather:     runtime.GOOS == "windows",
	})
	cleanups := app.NewCleanupNotifier(svc, sink, clock, func() string { return lang }, logWarn)
	ch, unsub := svc.Subscribe()
	if tray != nil {
		post(tray.Start)
	}
	pumpDone := make(chan struct{})
	go func() {
		defer close(pumpDone)
		for ev := range ch {
			if uiStarted && ev.Type == events.SettingsChanged {
				go followLocalAPI(ctx, svc, srv) // it may wait for dropped clients' calls: not on the pump
			}
			if ev.Type == events.SettingsChanged {
				go mcpHTTP.follow(ctx, svc) // it may wait for a moved listener's requests
			}
			notifier.HandleEvent(ev)
			cleanups.HandleEvent(ev)
			if tray != nil {
				tray.HandleEvent(ev)
			}
		}
	}()

	slog.Info("serving the Local API", "socket", srv.Path())
	go mcpHTTP.follow(ctx, svc)
	serveCtx, stopServe := context.WithCancel(ctx)
	serveDone := make(chan error, 1)
	go func() {
		err := srv.Serve(serveCtx) // Serve closes srv once serveCtx ends
		if err != nil {
			srv.Close()
		}
		serveDone <- err
		if onStop != nil {
			onStop()
		}
	}()

	// The connected interface hears that the backend goes on purpose, so it
	// quits too rather than say its backend was lost; the interfaces still in
	// use get up to stopNoticeWait to save their edits first (they close:
	// SetUIReady off). Once per process.
	var announce sync.Once
	announceStop := func() {
		announce.Do(func() {
			if !svc.UIConnected() {
				return
			}
			svc.Publish(events.Event{Type: events.BackendStopping})
			for deadline := time.Now().Add(stopNoticeWait); svc.UIReady() && time.Now().Before(deadline); {
				time.Sleep(20 * time.Millisecond)
			}
		})
	}
	quitEvent := func(ending bool) bool {
		if ending { // now: on Windows the process may end before shutdown runs
			announceStop()
			return false
		}
		if stopping.Load() || ctx.Err() != nil || onStop == nil || !svc.UIConnected() {
			return false
		}
		go trayQuit(ctx, svc, func() { quitFromTray(svc, onStop) })
		return true
	}

	return func() int {
		announceStop()
		mcpHTTP.Close()
		stopServe()
		err := <-serveDone
		unsub()
		<-pumpDone
		notifier.Close()
		if tray != nil {
			tray.Close()
		}
		if err != nil {
			slog.Error("serve", "err", err)
		}
		closeSvc()
		if err != nil {
			return 1
		}
		return 0
	}, quitEvent, 0
}

// stopNoticeWait bounds how long a stopping backend waits for the interfaces
// it told (events.BackendStopping) to save and close: as long as an
// interface's quit waits on its writes before it asks (app's flushWait).
// A logout must not be held up for longer.
const stopNoticeWait = 3 * time.Second

// notifyMCPSend posts send request id's notification on sink, naming no mail
// content; its click opens the request's confirmation (app.App.Open).
func notifyMCPSend(sink app.NotificationSink, id int64) bool {
	if !sink.NotificationsSupported() {
		return false
	}
	err := sink.Notify(app.Notification{ID: "mcp_send:" + strconv.FormatInt(id, 10), Title: "Godwit", Body: i18n.McpSendWaiting()})
	if err != nil {
		slog.Warn("notify: MCP send", "err", err)
	}
	return err == nil
}

// followMu keeps followLocalAPI's turns in order.
var followMu sync.Mutex

// followLocalAPI turns external access on srv on or off as Settings.LocalAPI
// now says (接入 AI 应用), for a backend the interface started.
func followLocalAPI(ctx context.Context, svc *core.Service, srv *rpc.Server) {
	followMu.Lock()
	defer followMu.Unlock()
	st, err := svc.GetSettings(ctx)
	if err == nil {
		err = srv.SetExternal(st.LocalAPI)
		if err != nil && st.LocalAPI { // say so where it was asked for: the switch goes back off
			st.LocalAPI = false
			if _, serr := svc.SetSettings(ctx, st); serr != nil {
				err = errors.Join(err, serr)
			}
		}
	}
	if err != nil && ctx.Err() == nil {
		slog.Warn("local API: following the setting", "err", err)
	}
}

// quitFromTray is the tray's 退出并停止收信: with an interface connected, it
// asks it to quit first (QuitRequested), so it saves what it holds, and the
// backend stops once it has quit (Service.StopWhenUIQuits); stop is the
// backend's usual close path. An interface that cancels its quit (unsaved
// edits kept) comes back to the front and the backend keeps running:
// stopping it would end that interface and lose the edits.
func quitFromTray(svc *core.Service, stop func()) {
	if stop == nil {
		return
	}
	if !svc.UIConnected() {
		stop()
		return
	}
	svc.StopWhenUIQuits(stop)
	svc.Publish(events.Event{Type: events.QuitRequested})
}

// uiCmd is the interface the backend (or `godwit open`) starts on dataDir
// to open what: this executable, not headless, outliving its starter
// (detachBackend). Tests swap it. --open=what is one argument: mygo takes a
// separate argument that is a link of Godwit's schemes for one more link to
// open (OnOpenURL), which would open it twice.
var uiCmd = func(dataDir, what string) (*exec.Cmd, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil { // godwit linked onto PATH: the bundle's executable
		exe = real
	}
	argv := uiArgv(runtime.GOOS, exe, "--data-dir", dataDir, "--open="+what)
	cmd := exec.Command(argv[0], argv[1:]...)
	detachBackend(cmd)
	return cmd, nil
}

// uiArgv runs exe with args: on macOS, from inside a .app, through
// LaunchServices (open -n -a), so the interface's window comes to the front.
func uiArgv(goos, exe string, args ...string) []string {
	macOS := path.Dir(exe) // a darwin path: slash-separated whatever OS the test runs on
	if bundle := path.Dir(path.Dir(macOS)); goos == "darwin" && path.Base(macOS) == "MacOS" && strings.HasSuffix(bundle, ".app") {
		return append([]string{"/usr/bin/open", "-n", "-a", bundle, "--args"}, args...)
	}
	return append([]string{exe}, args...)
}

// showUI opens what in the interface (app.App.Open: app.OpenWindow,
// app.OpenCompose, a notification id, a program's draft or message
// (core.Options.ShowUI), or a link the system handed the backend), for the
// tray's Open and Compose, a click on one of the backend's notifications,
// core.OpenDraft and OpenMessage, and links: a connected interface is asked
// on its events, else one is started (uiCmd). The interface dedupes clicks
// and links, as macOS may hand one to it as well; a second interface started
// meanwhile hands its --open to the first (OnSecondInstance). An interface
// that cannot be started is logged and returned.
func showUI(svc *core.Service, dataDir, what string) error {
	if svc.UIReady() { // one starting or quitting would drop the request: another is started, and hands it on
		svc.Publish(openEvent(what))
		return nil
	}
	cmd, err := uiCmd(dataDir, what)
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		slog.Warn("starting the interface", "err", err)
		return fmt.Errorf("starting Godwit's window: %w", err)
	}
	go func() { _ = cmd.Wait() }() // reaps it; its exit is its own
	return nil
}

// openEvent is the event that asks a connected interface to open what:
// the tray's Open and Compose, a draft or a link with Open set (including
// OpenMessage's godwit://message/<id>), and else a notification id
// (message:<id>).
func openEvent(what string) events.Event {
	_, draft := core.ParseOpenTarget(what, core.OpenDraftPrefix)
	switch {
	case what == app.OpenWindow:
		return events.Event{Type: events.OpenRequested}
	case what == app.OpenCompose:
		return events.Event{Type: events.ComposeRequested}
	case draft || app.IsOpenURL(what):
		return events.Event{Type: events.OpenRequested, Open: what}
	}
	return events.Event{Type: events.NotificationClicked, Notification: what}
}

type systemClock struct{}

func (systemClock) Now() time.Time                                  { return time.Now() }
func (systemClock) AfterFunc(d time.Duration, f func()) func() bool { return time.AfterFunc(d, f).Stop }

// traySnapshot is what one of the tray's reads found. Each part is read only
// when the tray owes it (trayDirty): settings, the inbox unread count of some
// accounts, the recent sign-in codes.
type traySnapshot struct {
	st      core.Settings
	stRead  bool
	inbox   map[int64]int // inbox unread by account, for the accounts read
	all     bool          // inbox holds every account: the others are gone
	read    bool          // the accounts were listed: inbox and all are set
	codes   []core.SignInCode
	codesOK bool // codes were read
}

// trayService is what the tray asks of core.
type trayService interface {
	GetSettings(ctx context.Context) (core.Settings, error)
	SetSettings(ctx context.Context, st core.Settings) (core.Settings, error)
	ListAccounts(ctx context.Context) ([]core.Account, error)
	ListFolders(ctx context.Context, accountID int64) ([]core.Folder, error)
	RecentSignInCodes(ctx context.Context, now time.Time) ([]core.SignInCode, error)
	GetMessage(ctx context.Context, id int64, loadRemoteImages bool) (core.Message, error)
	SyncNow(ctx context.Context, accountID int64) error
	Publish(ev events.Event)
	UIConnected() bool
	UIForeground() bool
}

type backendTray struct {
	svc     trayService
	plat    headlessPlatform
	sysLang string
	post    func(func())
	clock   app.Clock
	logf    func(string, ...any)
	show    func(what string) // showUI
	onQuit  func()

	// loadClock spaces the reads (trayLoadEvery). It is the real clock even
	// when clock is a test's: the codes' expiry tests step clock alone.
	loadClock app.Clock

	ctx    context.Context
	cancel context.CancelFunc

	syncMu     sync.Mutex
	syncingAll bool

	timerMu   sync.Mutex
	codesStop func() bool

	loadPosted atomic.Bool // a requestLoad is posted and has not run yet

	dirtyMu sync.Mutex
	dirty   trayDirty // owed by the next read; events add to it off the main thread

	settings      core.Settings
	inbox         map[int64]int // inbox unread by account, as last read
	trayUnread    int
	codesStarted  time.Time
	codes         []core.SignInCode
	codesReady    bool
	claimAlert    func(int64) bool
	bannerAccount int64
	loading       bool
	again         bool
	closed        bool
	lastLoad      time.Time   // the last read's start, by loadClock
	lastFull      time.Time   // the start of the last read of every account, by loadClock
	lastMail      time.Time   // when a read last owed new mail (trayDirty.received), by clock
	loadWait      func() bool // stops the timer of a read held back by trayLoadEvery
}

func newBackendTray(svc trayService, plat headlessPlatform, sysLang string, post func(func()), clock app.Clock, logf func(string, ...any), show func(string), onQuit func()) *backendTray {
	if clock == nil {
		clock = systemClock{}
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &backendTray{
		svc:        svc,
		plat:       plat,
		sysLang:    sysLang,
		post:       post,
		clock:      clock,
		loadClock:  systemClock{},
		logf:       logf,
		show:       show,
		onQuit:     onQuit,
		ctx:        ctx,
		cancel:     cancel,
		trayUnread: -1,
	}
}

func (t *backendTray) Start() {
	t.codesStarted = t.clock.Now().Truncate(time.Second)
	t.plat.BindTray(trayActions{
		open:     func() { t.show(app.OpenWindow) },
		compose:  func() { t.show(app.OpenCompose) },
		syncAll:  t.syncAll,
		hide:     t.hideTrayIcon,
		quit:     t.quit,
		quitStop: t.onQuit,
	})
	t.lastLoad = t.loadClock.Now()
	t.lastFull = t.lastLoad
	snap, err := t.readSnapshot(t.ctx, t.clock.Now(), trayDirty{settings: true, all: true, codes: true})
	if err != nil {
		t.logf("tray: reading initial state: %v", err)
		snap.st.ShowTrayIcon = true
		t.owe(trayDirty{settings: true, all: true, codes: true}) // read again with the first request
	}
	t.settings = snap.st
	t.dirtyMu.Lock()
	t.inbox = snap.inbox
	t.dirtyMu.Unlock()
	t.plat.SetThemeSource(snap.st.Theme)
	t.plat.SetLanguage(snap.st.UILanguage, t.sysLang)
	t.plat.SetTrayAppearance(snap.st.TrayIconAppearance)
	t.plat.SetTrayVisible(snap.st.ShowTrayIcon)
	t.plat.SetTrayQuitStop(snap.st.BackgroundReceive == core.BackgroundReceiveAlways)
	t.updateUnread(t.inboxUnread())
	if err == nil {
		t.applyCodes(snap.codes)
	}
	t.scheduleCodesTimer()
}

// quit is the tray's Quit: under 一直继续 (BackgroundReceiveAlways) with an
// interface connected it only asks the interface to quit, receiving going on;
// otherwise (nothing else to quit) it is onQuit, as 退出并停止收信 is.
func (t *backendTray) quit() { go trayQuit(t.ctx, t.svc, t.onQuit) }

// trayQuit is the tray's Quit (backendTray.quit), and a quit Apple Event's
// while an interface is connected; onQuit is 退出并停止收信 (quitFromTray).
func trayQuit(ctx context.Context, svc trayService, onQuit func()) {
	st, err := svc.GetSettings(ctx)
	if err == nil && st.BackgroundReceive == core.BackgroundReceiveAlways && svc.UIConnected() {
		svc.Publish(events.Event{Type: events.QuitRequested})
		return
	}
	onQuit()
}

func (t *backendTray) syncAll() {
	t.syncMu.Lock()
	if t.syncingAll || t.ctx.Err() != nil {
		t.syncMu.Unlock()
		return
	}
	t.syncingAll = true
	ctx := t.ctx
	t.syncMu.Unlock()
	go func() {
		defer func() {
			t.syncMu.Lock()
			t.syncingAll = false
			t.syncMu.Unlock()
		}()
		accs, err := t.svc.ListAccounts(ctx)
		if err != nil {
			if ctx.Err() == nil {
				t.logf("tray: listing accounts: %v", err)
			}
			return
		}
		var wg sync.WaitGroup
		for _, acc := range accs {
			if acc.Kind == core.KindLocalArchive {
				continue
			}
			id := acc.ID
			wg.Go(func() {
				if err := t.svc.SyncNow(ctx, id); err != nil && !errors.Is(err, context.Canceled) && ctx.Err() == nil {
					t.logf("tray: syncing account %d: %v", id, err)
				}
			})
		}
		wg.Wait()
	}()
}

func (t *backendTray) hideTrayIcon() {
	ctx := t.ctx
	go func() {
		st, err := t.svc.GetSettings(ctx)
		if err != nil {
			if ctx.Err() == nil {
				t.logf("tray: reading settings: %v", err)
			}
			return
		}
		if !st.ShowTrayIcon {
			return
		}
		st.ShowTrayIcon = false
		if _, err := t.svc.SetSettings(ctx, st); err != nil {
			if ctx.Err() == nil {
				t.logf("tray: hiding tray icon: %v", err)
			}
			return
		}
		t.owe(trayDirty{settings: true})
		t.post(t.requestLoad)
	}()
}

func (t *backendTray) HandleEvent(ev events.Event) {
	switch ev.Type {
	case events.SignInCodePreview:
		if mygo.IsDev() && len(ev.MessageIDs) == 1 {
			go t.previewCode(ev.MessageIDs[0], ev.Kind == "link")
		}
		return
	}
	d := trayEventDirty(ev)
	if d.empty() {
		return
	}
	t.owe(d)
	// Coalesced, and off the pump: post waits for the main thread, and the
	// pump's subscription drops what waits too long.
	if t.loadPosted.CompareAndSwap(false, true) {
		go t.post(func() { t.loadPosted.Store(false); t.requestLoad() })
	}
}

// previewCode shows messageID's sign-in code card (link: its sign-in link
// card) for a development build's interface (SignInCodePreview), with a
// made-up code or link when the message has none. Off the main thread.
func (t *backendTray) previewCode(messageID int64, link bool) {
	m, err := t.svc.GetMessage(t.ctx, messageID, false)
	if err != nil {
		t.logf("preview sign-in code: %v", err)
		return
	}
	code := core.SignInCode{MessageID: messageID, From: m.From, ReceivedAt: t.clock.Now()}
	if link {
		code.Link, code.LinkKind = gomail.ActionLink(m.Subject, m.Text, m.HTML)
		if code.Link == "" {
			code.Link, code.LinkKind = "https://example.com/magic-link", gomail.LinkSignIn
		}
	} else {
		code.Code = cmp.Or(gomail.SignInCode(m.Subject, m.Text, m.HTML), "482913")
	}
	t.post(func() { t.plat.ShowSignInCode(&code) })
}

// owe adds d to what the next read reads. Any goroutine.
func (t *backendTray) owe(d trayDirty) {
	t.dirtyMu.Lock()
	t.dirty.add(d)
	t.dirtyMu.Unlock()
}

// owed takes what the next read reads.
func (t *backendTray) owed() trayDirty {
	t.dirtyMu.Lock()
	defer t.dirtyMu.Unlock()
	d := t.dirty
	t.dirty = trayDirty{}
	return d
}

func (t *backendTray) Close() {
	t.cancel()
	t.stopCodesTimer()
	t.post(func() {
		t.closed = true
		if t.loadWait != nil {
			t.loadWait()
			t.loadWait = nil
		}
		t.plat.ShowSignInCode(nil)
	})
}

func (t *backendTray) stopCodesTimer() {
	t.timerMu.Lock()
	stop := t.codesStop
	t.codesStop = nil
	t.timerMu.Unlock()
	if stop != nil {
		stop()
	}
}

func (t *backendTray) scheduleCodesTimer() {
	t.stopCodesTimer()
	if t.closed || t.ctx.Err() != nil {
		return
	}
	if len(t.codes) == 0 {
		return // new codes come with new mail, an event; the timer only ages shown ones out
	}
	wait := 30 * time.Second
	now := t.clock.Now()
	for _, code := range t.codes {
		wait = min(wait, max(time.Second, code.ReceivedAt.Add(15*time.Minute).Sub(now)))
	}
	t.timerMu.Lock()
	if t.ctx.Err() == nil {
		t.codesStop = t.clock.AfterFunc(wait, func() {
			t.owe(trayDirty{codes: true})
			t.post(t.requestLoad)
		})
	}
	t.timerMu.Unlock()
}

// requestLoad reads what the tray owes, at most once per trayLoadEvery: a
// request sooner waits for the interval's end, and the requests meanwhile
// make that one read. Main thread.
func (t *backendTray) requestLoad() {
	if t.closed || t.ctx.Err() != nil {
		return
	}
	if t.loading {
		t.again = true
		return
	}
	if t.loadWait != nil {
		return // a read is already due at the interval's end
	}
	if wait := t.lastLoad.Add(trayLoadEvery).Sub(t.loadClock.Now()); wait > 0 {
		t.loadWait = t.loadClock.AfterFunc(wait, func() {
			t.post(func() {
				t.loadWait = nil
				t.requestLoad()
			})
		})
		return
	}
	d := t.owed()
	if d.received {
		t.lastMail = t.clock.Now()
	}
	if d.codesMaybe && (len(t.codes) > 0 || !t.lastMail.IsZero() && t.clock.Now().Sub(t.lastMail) < signInCodeAge) {
		d.codes = true // a code may have come under Codes, or left the inbox
	}
	if !d.reads() {
		return
	}
	t.stopCodesTimer()
	t.loading = true
	t.lastLoad = t.loadClock.Now()
	if (d.all || len(d.accounts) > 0) && t.lastLoad.Sub(t.lastFull) >= trayFullEvery {
		d.all = true // a count an event the bus dropped left stale
	}
	if d.all {
		t.lastFull = t.lastLoad
	}
	ctx := t.ctx
	now := t.clock.Now()
	go func() {
		snap, err := t.readSnapshot(ctx, now, d)
		t.post(func() { t.applySnapshot(snap, d, err) })
	}()
}

// readSnapshot reads what d owes: the settings, the inbox unread count of the
// accounts named (of all, and of any account not read before), the codes.
func (t *backendTray) readSnapshot(ctx context.Context, now time.Time, d trayDirty) (traySnapshot, error) {
	var snap traySnapshot
	var err error
	if d.settings {
		if snap.st, err = t.svc.GetSettings(ctx); err != nil {
			return traySnapshot{}, err
		}
		snap.stRead = true
	}
	if d.all || len(d.accounts) > 0 {
		accs, err := t.svc.ListAccounts(ctx)
		if err != nil {
			return traySnapshot{}, err
		}
		snap.read, snap.all, snap.inbox = true, d.all, map[int64]int{}
		known := t.knownAccounts()
		for _, acc := range accs {
			if !d.all && !d.accounts[acc.ID] && known[acc.ID] {
				continue
			}
			fs, err := t.svc.ListFolders(ctx, acc.ID)
			if err != nil {
				return traySnapshot{}, err
			}
			n := 0
			for _, f := range fs {
				if f.Role == "inbox" {
					n += f.Unread + f.MailboxUnread // as the unified inbox counts it (ADR 0052)
				}
			}
			snap.inbox[acc.ID] = n
		}
		if !snap.all { // an account gone: keep only those listed
			listed := map[int64]bool{}
			for _, acc := range accs {
				listed[acc.ID] = true
			}
			for id := range known {
				if !listed[id] {
					snap.inbox[id] = -1
				}
			}
		}
	}
	if d.codes {
		if snap.codes, err = t.svc.RecentSignInCodes(ctx, now); err != nil {
			return traySnapshot{}, err
		}
		snap.codesOK = true
	}
	return snap, nil
}

// knownAccounts are the accounts whose inbox count the tray holds. The map
// is read off the main thread while only the main thread writes it: a copy.
func (t *backendTray) knownAccounts() map[int64]bool {
	t.dirtyMu.Lock()
	defer t.dirtyMu.Unlock()
	out := make(map[int64]bool, len(t.inbox))
	for id := range t.inbox {
		out[id] = true
	}
	return out
}

// inboxUnread is the inbox unread count of every account.
func (t *backendTray) inboxUnread() int {
	n := 0
	for _, u := range t.inbox {
		n += u
	}
	return n
}

func (t *backendTray) applySnapshot(snap traySnapshot, d trayDirty, err error) {
	t.loading = false
	if t.closed || t.ctx.Err() != nil {
		return
	}
	if err != nil {
		t.logf("tray: refreshing state: %v", err)
		t.owe(d) // read again with the next request
	} else {
		if snap.stRead {
			if snap.st.Theme != t.settings.Theme {
				t.plat.SetThemeSource(snap.st.Theme)
			}
			if snap.st.UILanguage != t.settings.UILanguage {
				t.plat.SetLanguage(snap.st.UILanguage, t.sysLang)
			}
			if snap.st.TrayIconAppearance != t.settings.TrayIconAppearance {
				t.plat.SetTrayAppearance(snap.st.TrayIconAppearance)
			}
			if snap.st.ShowTrayIcon != t.settings.ShowTrayIcon {
				t.plat.SetTrayVisible(snap.st.ShowTrayIcon)
			}
			if snap.st.BackgroundReceive != t.settings.BackgroundReceive {
				t.plat.SetTrayQuitStop(snap.st.BackgroundReceive == core.BackgroundReceiveAlways)
			}
			t.settings = snap.st
		}
		if snap.read {
			t.dirtyMu.Lock()
			if snap.all || t.inbox == nil {
				t.inbox = map[int64]int{}
			}
			for id, n := range snap.inbox {
				if n < 0 {
					delete(t.inbox, id)
				} else {
					t.inbox[id] = n
				}
			}
			t.dirtyMu.Unlock()
		}
		t.updateUnread(t.inboxUnread())
		switch {
		case snap.codesOK:
			t.applyCodes(snap.codes)
		case snap.stRead: // the banner follows the notification settings
			t.applyCodes(t.codes)
		}
	}
	if t.again {
		t.again = false
		t.requestLoad()
		return
	}
	t.scheduleCodesTimer()
}

// recheckCode lets a code the tray has already seen take the banner: one the
// notifier handed off or failed to notify, which the tray may have passed over
// while its account was muted. Only the platform thread may read codes or show a banner.
func (t *backendTray) recheckCode(id int64) {
	t.post(func() {
		codes := t.codes
		t.codes = slices.DeleteFunc(slices.Clone(codes), func(c core.SignInCode) bool { return c.MessageID == id })
		t.applyCodes(codes)
	})
}

func (t *backendTray) applyCodes(codes []core.SignInCode) {
	fg := t.svc.UIForeground()
	var candidate *core.SignInCode
	for i := range codes {
		if !t.settings.NotifyNewMailDisabledAccounts[codes[i].AccountID] {
			candidate = &codes[i]
			break
		}
	}
	// A code is offered once, when first seen: turning alerts back on must not replay it.
	if candidate != nil && (t.codesReady || !candidate.ReceivedAt.Before(t.codesStarted)) && !fg &&
		t.settings.NotifyNewMail && t.settings.NotifyPreview && t.plat.SignInCodeBannerSupported() &&
		!slices.ContainsFunc(t.codes, func(old core.SignInCode) bool { return old.MessageID == candidate.MessageID }) &&
		(t.claimAlert == nil || t.claimAlert(candidate.MessageID)) {
		t.plat.ShowSignInCode(candidate)
		t.bannerAccount = candidate.AccountID
	}
	t.codes, t.codesReady = codes, true
	t.plat.SetSignInCodes(codes)
	if !t.settings.NotifyNewMail || !t.settings.NotifyPreview || candidate == nil || fg || t.settings.NotifyNewMailDisabledAccounts[t.bannerAccount] {
		t.plat.ShowSignInCode(nil)
		t.bannerAccount = 0
	}
}

func (t *backendTray) updateUnread(inbox int) {
	badge := inbox
	if !t.settings.UnreadInMenuBar || !t.settings.ShowTrayIcon {
		badge = 0
	}
	if badge != t.trayUnread {
		t.trayUnread = badge
		t.plat.SetTrayUnread(badge)
	}
}

// newLogHandler is a text handler on w that redacts the message and every
// attribute (keys, string and other values, groups) before it formats them,
// so escaping cannot hide a secret from redact.
func newLogHandler(w io.Writer, redact func(string) string) slog.Handler {
	return redactHandler{slog.NewTextHandler(w, nil), redact}
}

type redactHandler struct {
	slog.Handler
	redact func(string) string
}

func (h redactHandler) Handle(ctx context.Context, r slog.Record) error {
	out := slog.NewRecord(r.Time, r.Level, h.redact(r.Message), r.PC)
	r.Attrs(func(a slog.Attr) bool { out.AddAttrs(h.attr(a)); return true })
	return h.Handler.Handle(ctx, out)
}

func (h redactHandler) WithAttrs(as []slog.Attr) slog.Handler {
	clean := make([]slog.Attr, len(as))
	for i, a := range as {
		clean[i] = h.attr(a)
	}
	return redactHandler{h.Handler.WithAttrs(clean), h.redact}
}

func (h redactHandler) WithGroup(name string) slog.Handler {
	return redactHandler{h.Handler.WithGroup(h.redact(name)), h.redact}
}

func (h redactHandler) attr(a slog.Attr) slog.Attr {
	v := a.Value.Resolve()
	switch v.Kind() {
	case slog.KindGroup:
		g := v.Group()
		clean := make([]slog.Attr, len(g))
		for i, ga := range g {
			clean[i] = h.attr(ga)
		}
		v = slog.GroupValue(clean...)
	case slog.KindString, slog.KindAny:
		v = slog.StringValue(h.redact(v.String()))
	}
	return slog.Attr{Key: h.redact(a.Key), Value: v}
}
