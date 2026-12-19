package main

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"log"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	mygoi18n "github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/plugins/updater"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/app"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/theme"
	"github.com/godwit-email/godwit/ownerlock"
	"github.com/godwit-email/godwit/uiclient"
	"github.com/godwit-email/godwit/webui"
)

// trafficLightSize is the height of macOS's window buttons; trafficLightInset
// is how far the close button sits from the window's left edge.
const trafficLightSize, trafficLightInset = 14, 16

// micaBuild is the first Windows build with DWM system backdrops (Windows 11
// 22H2), MyGo's own test for drawing a window's Mica. Before it, a window
// asked for Mica shows none, so what the view leaves transparent (the window
// fill in the dark, the pages' ?material tint) shows white: ask for none, and
// the views draw the opaque window color as on Linux.
const micaBuild = 22621

// windowOptions is the main window on goos, Windows' build number build.
func windowOptions(goos string, build uint32) mygo.WindowOptions {
	o := mygo.WindowOptions{Title: "Godwit", Width: 1280, Height: 820, MinWidth: 960, MinHeight: 600, StateKey: "main",
		TitleBarStyle: mygo.TitleBarHiddenInset}
	switch goos {
	case "darwin":
		// Not hiddenInset: its toolbar makes the title bar as tall as AppKit's
		// (66 on macOS 26). Center the traffic lights in our own top bar.
		o.Vibrancy, o.TitleBarStyle = mygo.VibrancySidebar, mygo.TitleBarHidden
		o.Transparent = true
		o.TrafficLightPosition = &mygo.Point{X: trafficLightInset, Y: (theme.TopBarHeight - trafficLightSize) / 2}
	case "windows":
		o.TitleBarHeight = 40
		if build >= micaBuild {
			o.Vibrancy = mygo.VibrancyMica
		}
	}
	return o
}

// uiLocale keeps Godwit's Chinese fallback where MyGo distinguishes scripts.
func uiLocale(preference, system string) string {
	if preference == "" && strings.HasPrefix(system, "zh") && mygoi18n.Match([]string{system}, i18n.Catalog.Languages()) == "" {
		// shortcut: this fallback follows system changes on restart; remove when MyGo supports custom matching.
		return "zh-Hans"
	}
	return preference
}

// logOutput is where the backend's log goes: RecentLog, for an error report
// (Service.RecentLog redacts it), and stderr. A Windows release is a GUI program (-H windowsgui) without a
// stderr, so writing it fails; that must not stop io.MultiWriter before
// RecentLog, so RecentLog comes first and stderr's failures are dropped.
func logOutput(stderr io.Writer) io.Writer {
	return io.MultiWriter(app.RecentLog, bestEffort{stderr})
}

// backendLost says the backend went away and offers to report it, with the
// log the backend left on disk (core.LogFile): its own is gone with it.
func backendLost(dataDir string) {
	r, err := mygo.Dialog.Message(mygo.MessageOptions{Type: mygo.MessageError, // as Dialog.Error lays it out
		Message: "Godwit", Detail: i18n.T("app.backend_lost"), Buttons: []string{i18n.T("common.close"), i18n.T("error.report")},
		DefaultButton: 0, CancelButton: 0})
	if err == nil && r.Button == 1 {
		_ = mygo.Shell.OpenExternal(app.ReportURL(i18n.T("app.backend_lost"), core.ReadLogTail(dataDir, core.RecentLogMax)))
	}
}

// bestEffort writes to w and reports success whatever w says.
type bestEffort struct{ w io.Writer }

func (b bestEffort) Write(p []byte) (int, error) {
	_, _ = b.w.Write(p) // a missing stderr is not the log failing
	return len(p), nil
}

// gui runs the desktop app on dataDir until it quits or ctx ends. On the
// default directory a second interface hands the first what it opens (openArg). It
// opens open first (App.Open). It is a client of dataDir's backend (ADR
// 0038), which it starts when none runs (connectBackend) and stops as it
// quits unless the user started it, or the quit is closing its window while
// Godwit keeps running in the background (mainCloseAction); when the backend
// cannot start it says why in an error dialog, exiting 2 if another process
// owns dataDir, and when the backend goes away it says so and exits.
func gui(ctx context.Context, dataDir, open string) int {
	// And slog, while its default is unset. An error report carries the
	// backend's recent lines, redacted there; this process knows no secret to
	// redact its own by, so it keeps none for one.
	log.SetOutput(bestEffort{os.Stderr})
	mygo.App.SetName("Godwit")
	if !packaged() { // the Microsoft Store updates the MSIX
		mygo.Use(updater.Plugin) // checks GitHub releases daily; a no-op in dev builds
	}
	if singleInstance(dataDir) && !mygo.App.RequestSingleInstanceLock() {
		return 0 // the first Godwit shows its window
	}
	type connected struct {
		c   *uiclient.Client
		err error
	}
	backendc := make(chan connected, 1)
	// mygo generate runs this only to write the TypeScript client: a backend
	// it started would inherit MYGO_GENERATE and overwrite that client.
	if os.Getenv("MYGO_GENERATE") == "" {
		go func() { // while the native app launches: the two start-ups overlap
			c, err := connectBackend(dataDir, backendWait)
			backendc <- connected{c, err}
		}()
	}
	bench := newBenchProbe(os.Getenv("GODWIT_BENCH_LOG"))
	bench.initApp(dataDir)
	defer bench.close()
	defer context.AfterFunc(ctx, mygo.App.Quit)() // SIGINT / SIGTERM quit as the menu does
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	code := 0
	var client *uiclient.Client
	var quitting atomic.Bool     // the backend's going is ours, not a crash
	var leaveBackend atomic.Bool // the quit under way is closeExit's: the backend stays
	var plat *platform
	var a *app.App
	var setup sync.WaitGroup // the wait for the backend, which WhenReady starts
	quitStarted := false     // OnQuit ran: the backend that answers later is stopped
	var clicked []string     // notification clicks before the App exists, as the one that launched it
	var launched []string    // what second instances asked to open before the App existed
	mygo.App.OnSecondInstance(func(args []string, _ string) {
		if a == nil {
			launched = append(launched, openArg(args))
			return
		}
		a.Open(openArg(args))
	})
	// A mailto: or godwit: link the system hands Godwit (ADR 0070): macOS
	// sends it, Windows and Linux pass it as an argument, at launch or to the
	// first Godwit (urlSchemes). Before Run, to get the one that launched it.
	mygo.App.OnOpenURL(func(link string) {
		if !app.IsOpenURL(link) {
			return
		}
		if a == nil {
			launched = append(launched, link)
			return
		}
		a.Open(link)
	})
	mygo.App.OnNotificationClick(func(id string) { // before Run, to get that one
		if a == nil {
			clicked = append(clicked, id)
			return
		}
		a.NotificationClicked(id) // it shows the window
	})
	// Compose pages reach only their own window's draft; bound before Run.
	pages := webui.NewCompose()
	// Embedded pages and their roles, by their *mygo.Page.
	roles := webui.NewPages(func(ctx context.Context) any { return mygo.CallerPage(ctx) })
	var windows *webui.Windows
	emit := func(t webui.Target, ev webui.WitEvent) {
		var err error
		if t.Page != 0 {
			if p, ok := roles.Key(t.Page); ok {
				err = webui.WitStream.EmitPage(p.(*mygo.Page), ev)
			}
		} else if w := mygo.WindowByID(t.Window); w != nil {
			err = webui.WitStream.Emit(w, ev)
		}
		if err != nil {
			log.Printf("wit event to %+v: %v", t, err)
		}
	}
	openCompose := func(id int64) { windows.Open(id) } // set below, before any page runs
	// Callbacks into the App run on its UI thread.
	onApp := func(f func(*app.App)) {
		if a != nil {
			a.OnUI(func() { f(a) }) // dropped once the App closed
		}
	}
	var frames composeFrames // the compose windows' native layers
	var keys composeKeys     // the compose window whose body editor has the keys (Format menu); main thread
	mygo.Bind(webui.NewComposePage(pages, webui.PageDeps{
		WinOf: func(ctx context.Context) (int, bool) {
			if w := mygo.CallerWindow(ctx); w != nil {
				return w.ID(), true
			}
			return 0, false
		},
		PickFiles: pickFiles,
		PopupMenu: func(winID int, entries []webui.MenuEntry, x, y int) string {
			f := frames.get(winID)
			if f == nil {
				return ""
			}
			ox, oy := f.Origin() // the page sits under the native title bar
			return witPopupMenu(mygo.WindowByID(winID), entries, ox+x, oy+y)
		},
		SendLater: func(winID int, at int64) int64 {
			if f := frames.get(winID); f != nil {
				return f.SendLater(at)
			}
			return 0
		},
		Toast: func(winID int, kind, text string) {
			if f := frames.get(winID); f != nil {
				f.Toast(kind, text)
			}
		},
		Editing: func(winID int, on bool) { mygo.RunOnMain(func() { keys.edit(winID, on) }) },
		TitleBar: func(winID int, title, status string) {
			if f := frames.get(winID); f != nil {
				f.SetTitleBar(title, status)
			}
			if w := mygo.WindowByID(winID); w != nil {
				w.SetTitle(title) // the Dock's, the Window menu's and the taskbar's: a page in a view titles nothing
			}
		},
		Emit:        emit,
		OpenURL:     mygo.Shell.OpenExternal,
		OpenCompose: openCompose,
		OpenModels:  func() { onApp((*app.App).OpenModels) },
		OpenMessage: func(id int64) { onApp(func(a *app.App) { a.OpenMessage(id) }) },
		OpenAttachment: func(ctx context.Context, draftID, id int64) error {
			if a == nil { // read as onApp reads it
				return webui.ErrNotReady
			}
			return a.OpenDraftAttachment(ctx, draftID, id) // safe off the UI thread
		},
	}))
	// The Wit page, embedded in the main window: its callbacks run on the
	// App's UI thread; its events go to its page only.
	var witView *mygo.WebView
	var witOrigin func() (int, int) // where the Wit page's view is in its window
	toWit := func(what string, emit func(*mygo.Page) error) {
		if witView == nil {
			return
		}
		if err := emit(witView.Page()); err != nil {
			log.Printf("%s to the Wit page: %v", what, err)
		}
	}
	wit := webui.NewWit(roles, webui.WitPageDeps{
		Emit: emit,
		Open: func(m webui.WitOpenMsg) {
			toWit("witOpen", func(p *mygo.Page) error { return webui.WitOpen.EmitPage(p, m) })
		},
		Ask: func(q string) {
			toWit("witAsk", func(p *mygo.Page) error { return webui.WitAsk.EmitPage(p, q) })
		},
		State: func(st webui.WitPageState) {
			toWit("witState", func(p *mygo.Page) error { return webui.WitState.EmitPage(p, st) })
		},
		OpenMessage:     func(id int64) { onApp(func(a *app.App) { a.OpenMessage(id) }) },
		OpenModels:      func() { onApp((*app.App).OpenModels) },
		Navigate:        func(dir int) { onApp(func(a *app.App) { a.Navigate(dir) }) },
		Search:          func() { onApp((*app.App).Search) },
		NewConversation: func() { onApp((*app.App).NewConversation) },
		PopupMenu: func(entries []webui.MenuEntry, x, y int) string {
			if witView == nil || witOrigin == nil {
				return ""
			}
			ox, oy := witOrigin()
			return witPopupMenu(witView.Window(), entries, ox+x, oy+y)
		},
		ConversationCreated: func(id, v int64) { onApp(func(a *app.App) { a.ConversationCreated(id, v) }) },
		OnLink:              func(u string) { onApp(func(a *app.App) { a.OpenLink(u) }) },
		OpenCompose:         func(id int64) { onApp(func(a *app.App) { a.OpenDraft(id) }) }, // a draft Wit made may be in the outbox
		EditRule: func(r core.Rule, conv, approval int64, ask string) {
			onApp(func(a *app.App) { a.EditRule(r, conv, approval, ask) })
		},
		Toast: func(kind, text string) { onApp(func(a *app.App) { a.WitToast(kind, text) }) },
	})
	mygo.Bind(webui.NewWitPage(wit))
	reader := webui.NewReader(roles, readerDeps(roles, onApp, func(id int) *bodyView { return plat.bodies[id] }))
	mygo.Bind(webui.NewReaderPage(reader))
	// The image proxy: remote images of a body load from godwit-img: URLs.
	if err := mygo.Protocol.Handle(webui.ImageScheme, reader.ImageHandler()); err != nil {
		log.Printf("image proxy: %v", err)
	}
	// The signature page, embedded in the account settings
	// (platform.NewSignatureView).
	sig := webui.NewSignature(roles, pickImage)
	sig.OnHTML = func() { onApp((*app.App).SignatureHTML) }
	sig.OnLink = func(current string, answer func(webui.SignatureLinkAnswer)) {
		onApp(func(a *app.App) {
			a.SignatureLink(current, func(url string, ok bool) { answer(webui.SignatureLinkAnswer{URL: url, OK: ok}) })
		})
	}
	mygo.Bind(webui.NewSignaturePage(sig))
	var cas cascade
	composeView := func(f *app.ComposeFrame) func() {
		return func() {
			if a != nil { // a compose window opens from the App, which is there by then
				a.ComposeView(f)()
			}
		}
	}
	windows = webui.NewWindows(pages, func(int64) webui.Window { return newComposeWindow(windows, pages, &cas, &frames, &keys, composeView) }, askUnsaved)
	mygo.App.WhenReady(func() {
		lang := "en"
		if preferred := mygo.App.PreferredLanguages(); len(preferred) > 0 {
			lang = preferred[0]
		}
		// Off the main thread, so the app stays responsive while the backend
		// starts; a quit meanwhile still stops the backend it started.
		setup.Add(1)
		go func() {
			defer setup.Done()
			r := <-backendc
			var st core.Settings
			var stErr error
			if r.err == nil {
				st, stErr = r.c.GetSettings(ctx)
			}
			adopted := false
			defer func() {
				if !adopted && r.c != nil {
					stopBackend(r.c)
				}
			}()
			mygo.RunOnMain(func() { // dropped after the quit, or run while mygo shuts down
				if quitStarted {
					return
				}
				adopted = true
				var err error
				client, err = r.c, r.err
				if err != nil {
					log.Printf("starting the backend: %v", err)
					i18n.SetLanguage(lang)
					var msg string
					msg, code = startupFailure(err)
					mygo.Dialog.Error("Godwit", msg)
					mygo.App.Quit()
					return
				}
				watchBackend(client, &quitting, func() {
					mygo.RunOnMain(func() {
						backendLost(dataDir)
						os.Exit(1) // nothing left to save to; the next start starts a backend again
					})
				})
				pages.SetService(client)
				wit.SetService(client)
				reader.SetService(client)
				sig.SetService(client)
				uiLang := "" // keep the database preference authoritative over MyGo's saved locale
				err = stErr
				// hidden: the window starts closed, as its close leaves it
				// (启动时收起到菜单栏, or the backend's login item on macOS).
				start := func(hidden bool) {
					if err != nil {
						log.Printf("reading settings: %v; the menus use the system language", err)
						st.ShowTrayIcon = true // the default: an unreadable preference must not take the icon away
					} else {
						uiLang = st.UILanguage
						// Before the window opens: its material and controls follow this, not the system's.
						mygo.Theme.SetSource(mygo.ThemeSource(st.Theme))
						syncUpdateChecks(st.UpdateChecks)
					}
					setLanguage := func(tag string) {
						if os.Getenv("MYGO_LOCALE") == "" {
							mygo.App.SetLocale(uiLocale(tag, lang))
						}
					}
					setLanguage(uiLang)
					i18n.SetLanguage(mygo.App.Locale())
					i18n.SetRegion(mygo.App.Region())

					opts := windowOptions(runtime.GOOS, windowsBuild())
					opts.Hidden = hidden
					bench.configureWindow(&opts)
					quitAsked := false // a quit closes the compose windows: their going is not the window's close
					var mc *mainClose  // set below, before any compose window opens
					plat = &platform{
						dataDir: dataDir,
						svc:     client,
						windows: windows,
						wit:     wit,
						roles:   roles,
						reader:  reader,
						sig:     sig,
					}
					var win *mygo.Window
					a = app.New(app.Deps{Svc: client, Platform: plat, Settings: st, Post: func(f func()) { win.Update(f) },
						SystemLanguage: lang, SetLanguage: setLanguage, Quit: mygo.App.Quit, ExternalAlways: !client.RPC().Hello().UIStarted,
						Vibrancy: opts.Vibrancy != mygo.VibrancyNone, Dev: mygo.IsDev()})
					var composeMu sync.Mutex
					reportCompose := func() error { // the backend's 直接发送 leaves these drafts alone
						composeMu.Lock()
						defer composeMu.Unlock()
						rctx, cancel := context.WithTimeout(ctx, 2*time.Second)
						defer cancel()
						err := client.SetComposeOpen(rctx, windows.OpenDrafts())
						if err != nil {
							log.Printf("reporting the compose windows: %v", err)
						}
						return err
					}
					// A report that failed is tried again until one lands (the window opens
					// meanwhile: it cannot wait for a backend that does not answer).
					var retrying atomic.Bool
					reportOrRetry := func() {
						if reportCompose() == nil || !retrying.CompareAndSwap(false, true) {
							return
						}
						go func() {
							defer retrying.Store(false)
							for range 30 {
								time.Sleep(time.Second)
								if ctx.Err() != nil || reportCompose() == nil {
									return
								}
							}
						}()
					}
					// Before the editor exists, so no send slips in while it opens.
					windows.OnOpening = reportOrRetry
					windows.OnChange = func() { // no window is open yet
						a.OnUI(a.ComposeWindowsChanged)
						a.OnUI(func() {
							if mc.closed && !quitAsked && windows.Count() == 0 {
								mc.close() // decided again, now that none is open
							} else if windows.Count() > 0 {
								mc.redock() // a compose window opened from the tray needs its Dock tile
							}
						})
						go reportOrRetry()
					}
					opts.Content = bench.view(a)
					win = mygo.NewWindow(opts)
					plat.win, plat.makeBody = win, plat.newReaderShell
					// The Wit page is registered before it loads (loadAfterSetup):
					// its first call finds its role.
					if v, err := win.NewWebView(pageViewOptions(runtime.GOOS)); err != nil {
						log.Printf("the Wit page: %v", err) // the Ask page shows no content
					} else if err := loadAfterSetup(func() {
						lockPage(v.Page())
						roles.Register(v.Page(), "wit")
					}, func() error { return v.Page().LoadURL(witURL(opts.Vibrancy != mygo.VibrancyNone)) }, func() {
						roles.Unregister(v.Page())
						v.Destroy()
					}); err != nil {
						log.Printf("the Wit page: %v", err)
					} else {
						witView, witOrigin = v, a.WitOrigin
						a.SetWitPage(v, wit.SetConversation, wit.SetCreated)
						a.SetWitAsk(wit.Handoff)
					}
					mc = &mainClose{
						action: func(expired bool) closeAction {
							return mainCloseAction(a.KeepInBackground(), expired, windows.Count(), runtime.GOOS, a.TrayIconShown())
						},
						do: func(act closeAction) {
							switch act {
							case closeExit:
								win.Hide()
								leaveBackend.Store(true)
								mygo.App.Quit()
							case closeHide:
								win.Hide()
							case closeMinimize:
								win.Minimize()
							case closeQuit:
								mygo.App.Quit()
							}
						},
						hidden: func() bool { return !win.IsVisible() || win.IsMinimized() },
						busy:   a.Busy,
						offDock: func() bool {
							return hidesDock(runtime.GOOS, a.TrayIconShown(), windows.Count())
						},
						dock: plat.showInDock,
						onAway: func(away bool) { // the main window hid (a close, ⌘Q to the menu bar) or is back
							a.SetOffScreen(away)
							if away {
								plat.dropIdleBody()
							}
						},
						after: func(d time.Duration, f func()) func() bool {
							return time.AfterFunc(d, func() { a.OnUI(f) }).Stop
						},
					}
					win.OnFocus(func() {
						mc.shown() // every way back (tray, Dock, notification, App.Open) shows and focuses it
						if !quitAsked {
							// A quit the user kept (a failed save asked) is over. The focus a
							// quit's own question brings (BeforeClose shows the window) is not.
							leaveBackend.Store(false)
						}
						quitAsked = false
						a.SetForeground(true)
					})
					win.OnBlur(func() { a.SetForeground(false) })
					mygo.App.OnActivate(func(visible bool) {
						if !visible && bench == nil {
							plat.ShowWindow()
						}
					})

					compose := func(*mygo.MenuItem, *mygo.Window) { a.Compose() }
					// 按 ⌘Q 保留在菜单栏: the app menu's Quit entry holds the quit back (quitmenu.go).
					quitsToBar := app.QuitsToMenuBar(st)
					var quitWhileToBar atomic.Bool // set by every quit; quitToMenuBar clears it
					menuQuitClick := menuQuit(a.QuitToMenuBar, func() { quitToMenuBar(windows, &quitWhileToBar, a.OnUI, mc.close) }, mygo.App.Quit)
					mail := &mailMenus{focused: win.IsFocused()}
					runMenu := func(cmd app.MenuCommand) { a.OnUI(func() { a.RunMenuCommand(cmd) }) }
					if runtime.GOOS == "darwin" { // only the macOS menu bar follows the windows
						a.OnMenuState(mail.update)
						win.OnFocus(func() { mail.focus(true) })
						win.OnBlur(func() { mail.focus(false) })
						keys.on = mail.setFormat
						mail.setFormat(keys.target())
					}
					format := func(id int, cmd string) {
						if w := mygo.WindowByID(id); w != nil {
							if err := webui.Format.Emit(w, cmd); err != nil {
								log.Printf("format in compose window %d: %v", id, err)
							}
						}
					}
					move := func(folder int64) { a.OnUI(func() { a.RunMenuMove(folder) }) }
					var updateMenu func()
					updateMenu = func() {
						openSettings := func(*mygo.MenuItem, *mygo.Window) { plat.ShowWindow(); a.OpenSettings() }
						shortcuts := &mygo.MenuItem{Label: i18n.T("settings.shortcuts"), Click: func(*mygo.MenuItem, *mygo.Window) { plat.ShowWindow(); a.OpenShortcuts() }}
						if runtime.GOOS == "darwin" {
							// The commands that act on the main window follow what it shows
							// (mailMenus); Compose and Close act anywhere.
							mail.menu, mail.cmds, mail.shown, mail.rebuild = nil, nil, nil, nil
							fileMenu := append([]*mygo.MenuItem{{Label: i18n.T("mail.compose"), Accelerator: "CmdOrCtrl+N", Click: compose}},
								mail.items(fileCmds, runMenu)...)
							fileMenu = append(fileMenu, mygo.Separator(), &mygo.MenuItem{Role: mygo.RoleClose})
							mailboxMenu := append([]*mygo.MenuItem{{Label: i18n.T("shell.sync.all"), Accelerator: "CmdOrCtrl+Shift+N", Click: func(*mygo.MenuItem, *mygo.Window) { a.SyncAll() }},
								mygo.Separator()}, mail.items(mailboxCmds, runMenu)...)
							appMenu := []*mygo.MenuItem{
								{Role: mygo.RoleAbout},
								mygo.Separator(),
								{Label: i18n.T("shell.nav.settings") + "…", Accelerator: "CmdOrCtrl+,", Click: openSettings},
								mygo.Separator(),
								{Role: mygo.RoleServices},
								mygo.Separator(),
								{Role: mygo.RoleHide},
								{Role: mygo.RoleHideOthers},
								{Role: mygo.RoleUnhide},
								mygo.Separator(),
							}
							appMenu = append(appMenu, quitMenuItems(quitsToBar, menuQuitClick, mygo.App.Quit)...)
							if !packaged() { // the Store updates the MSIX
								appMenu = slices.Insert(appMenu, 3, updater.MenuItem())
							}
							viewMenu := append(mail.items(viewCmds, runMenu), mygo.Separator(), &mygo.MenuItem{Role: mygo.RoleToggleFullScreen})
							bar := mygo.NewMenu([]*mygo.MenuItem{
								{Label: "Godwit", Submenu: appMenu}, // the first menu is the app's, named by the bundle
								{Label: i18n.T("menu.file"), Submenu: fileMenu},
								{Role: mygo.RoleEditMenu},
								{Label: i18n.T("menu.view"), Submenu: viewMenu},
								{Label: i18n.T("menu.mailbox"), Submenu: mailboxMenu},
								{Label: i18n.T("menu.message"), Submenu: slices.Insert(mail.items(messageCmds, runMenu), moveAt(messageCmds), mail.moveItem(move))},
								{Label: i18n.T("menu.format"), Submenu: mail.formatItems(format)},
								{Label: i18n.T("menu.go"), Submenu: mail.items(goCmds, runMenu)},
								{Role: mygo.RoleWindowMenu, Submenu: windowMenu(plat.ShowWindow)},
								{Role: mygo.RoleHelp, Submenu: []*mygo.MenuItem{shortcuts}}, // AppKit adds its search field
							})
							mail.menu, mail.rebuild = bar, updateMenu
							mygo.App.SetMenu(bar)
						} else {
							// Windows and Linux (invoked via Alt / F10): standard File / Edit / View / Godwit menu.
							fileMenu := []*mygo.MenuItem{
								{Label: i18n.T("mail.compose"), Accelerator: "CmdOrCtrl+N", Click: compose},
								{Label: i18n.T("shell.sync.all"), Click: func(*mygo.MenuItem, *mygo.Window) { a.SyncAll() }},
								mygo.Separator(),
								{Label: i18n.T("shell.nav.settings") + "…", Accelerator: "CmdOrCtrl+,", Click: openSettings},
								mygo.Separator(),
								{Role: mygo.RoleClose},
								{Role: mygo.RoleQuit},
							}
							viewMenu := []*mygo.MenuItem{
								{Label: i18n.T("shell.sidebar.collapse"), Click: func(*mygo.MenuItem, *mygo.Window) { plat.ShowWindow(); a.ToggleSidebar() }},
								mygo.Separator(),
								{Role: mygo.RoleToggleFullScreen},
							}
							aboutMenu := []*mygo.MenuItem{
								shortcuts,
								{Label: i18n.T("settings.about"), Click: func(*mygo.MenuItem, *mygo.Window) { plat.ShowWindow(); a.OpenAbout() }},
							}
							if !packaged() {
								aboutMenu = append([]*mygo.MenuItem{updater.MenuItem(), mygo.Separator()}, aboutMenu...)
							}
							mygo.App.SetMenu(mygo.NewMenu([]*mygo.MenuItem{
								{Role: mygo.RoleFileMenu, Submenu: fileMenu},
								{Role: mygo.RoleEditMenu},
								{Role: mygo.RoleViewMenu, Submenu: viewMenu},
								{Label: "Godwit", Submenu: aboutMenu},
							}))
						}
						mygo.App.Dock.SetMenu(mygo.NewMenu([]*mygo.MenuItem{ // no-op off macOS
							{Label: i18n.T("tray.sync_all"), Click: func(*mygo.MenuItem, *mygo.Window) { a.SyncAll() }},
							{Label: i18n.T("mail.compose"), Click: compose},
						}))
					}
					updateMenu() // the tray is the backend's

					plat.onSettings = func(st core.Settings) { // the menu's Quit entry follows the setting
						if on := app.QuitsToMenuBar(st); on != quitsToBar {
							quitsToBar = on
							updateMenu()
						}
					}
					mygo.App.OnLocaleChanged(func(locale string) {
						i18n.SetLanguage(locale)
						updateMenu()
					})
					mygo.App.OnRegionChanged(i18n.SetRegion) // before the frame it redraws

					// Closing the window while the App keeps running in the background
					// hides it; hidden for hiddenExitAfter, the interface exits, the
					// backend staying, once no compose window is open (not on macOS:
					// exitsHidden); otherwise closing quits (mainCloseAction, mainClose).
					// Every quit goes through quitHook: first the compose windows close,
					// each flushing its page, then nq waits for the main window's writes
					// (a failed or slow one asks first) and quits again. Hiding needs no
					// save.
					closeApp := func() { // the App drops events from here on: the backend starts another interface for its requests
						rctx, cancel := context.WithTimeout(ctx, time.Second)
						defer cancel()
						_ = client.SetUIReady(rctx, false)
						plat.closeBodyViews()
						a.Close()
					}
					nq := &nativeQuit{beforeClose: a.BeforeClose, close: closeApp, quit: func() { go quitAgain() }} // mygo's calls are goroutine-safe
					win.OnClose(func(e *mygo.CloseEvent) {
						if nq.flushed {
							return // the quit's last step closes it
						}
						e.PreventDefault()
						mc.close()
					})
					hook := quitHook(windows, nq.onQuit, nq.reset, func() { a.OnUI(func() { quitAsked = false; a.QuitCancelled() }) })
					mygo.App.OnBeforeQuit(func(e *mygo.QuitEvent) {
						quitAsked = true
						quitWhileToBar.Store(true)
						if e.SessionEnding { // no second, flushed quit when the OS ends the session
							plat.closeBodyViews()
						}
						hook(e)
					})
					a.Start(ctx)
					a.SetForeground(win.IsFocused())
					if hidden {
						if a.KeepInBackground() {
							mc.close() // off the Dock with the tray icon, which opens it (mainClose)
						} else {
							plat.ShowWindow() // a close would quit: nothing to start hidden for
						}
					}
					bench.bindWindow(win, a)
					if open != app.OpenWindow { // the window shows already
						a.Open(open)
					}
					for _, id := range clicked { // the App takes them once it has loaded; the last one wins
						a.NotificationClicked(id)
					}
					clicked = nil
					for _, what := range launched {
						a.Open(what)
					}
					launched = nil
					go func() { // the backend's tray and notification clicks may come here now
						rctx, cancel := context.WithTimeout(ctx, 2*time.Second)
						defer cancel()
						if err := client.SetUIReady(rctx, true); err != nil {
							log.Printf("telling the backend the interface is ready: %v", err)
						}
					}()
				}
				switch atLoginStart(runtime.GOOS, wasOpenedAtLogin(), st, err) {
				case loginQuit:
					// The backend stays under 一直继续 (StopUIBackend refuses), with its
					// tray; unless the user opened Godwit while this one started. Their
					// launch is queued on the main thread: decided behind it.
					go mygo.RunOnMain(func() {
						if len(launched) == 0 {
							mygo.App.Quit()
							return
						}
						start(false)
					})
					return
				case loginHidden:
					go mygo.RunOnMain(func() { start(len(launched) == 0) }) // the user's own launch opens the window
					return
				}
				start(false)
			})
		}()
	})
	// After BeforeClose saved the App's writes; before a relaunch starts the
	// next Godwit, whose backend needs dataDir's lock.
	mygo.App.OnQuit(func() {
		quitStarted = true
		if client != nil {
			quitting.Store(true)
			if leaveBackend.Load() {
				client.Close()
			} else {
				stopBackend(client)
			}
		}
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
	cancel()
	setup.Wait() // a quit before the backend answered: it stops once it does
	return code
}

// readerDeps dispatches reader calls through the assignment that made them.
func readerDeps(roles *webui.Pages, onApp func(func(*app.App)), current func(int) *bodyView) webui.ReaderDeps {
	// Resolve the registration on the UI thread, not when the callback is posted:
	// its shell may since have been assigned even to the same message again.
	onBody := func(id int, f func(*app.App, ui.NativeWebView)) {
		onApp(func(a *app.App) {
			if v := current(id); v != nil {
				f(a, v)
			}
		})
	}
	return webui.ReaderDeps{
		Emit: func(id int, b webui.ReaderBody) {
			if k, ok := roles.Key(id); ok {
				if err := webui.ReaderReload.EmitPage(k.(*mygo.Page), b); err != nil {
					log.Printf("a body to its reader page: %v", err)
				}
			}
		},
		OnHeight: func(id int, m int64, px int) {
			onBody(id, func(a *app.App, v ui.NativeWebView) { a.BodyHeight(v, m, px) })
		},
		OnPainted: func(id int, m int64) {
			onBody(id, func(a *app.App, v ui.NativeWebView) { a.BodyPainted(v, m) })
		},
		OnLink: func(id int, u string) { onBody(id, func(a *app.App, v ui.NativeWebView) { a.BodyLink(v, u) }) },
		OnNavigate: func(id, dir int) {
			onBody(id, func(a *app.App, v ui.NativeWebView) { a.BodyNavigate(v, dir) })
		},
		OnSearch: func(id int) { onBody(id, func(a *app.App, v ui.NativeWebView) { a.BodySearch(v) }) },
		OnSave:   func(id int) { onBody(id, func(a *app.App, v ui.NativeWebView) { a.BodySave(v) }) },
		OnPrint:  func(id int) { onBody(id, func(a *app.App, v ui.NativeWebView) { a.BodyPrint(v) }) },
		OnBuilt: func(id int, b webui.ReaderBody) {
			onBody(id, func(a *app.App, v ui.NativeWebView) { a.BodyBuilt(v, b.Message, b.Cut, b.Remote) })
		},
		OnFailed: func(id int, m int64, err error) {
			onBody(id, func(a *app.App, v ui.NativeWebView) { a.BodyFailed(v, m, err) })
		},
		OnImagesFailed: func(id int, m int64, n int) {
			onBody(id, func(a *app.App, v ui.NativeWebView) { a.BodyImagesFailed(v, m, n) })
		},
	}
}

// loginStart is what an interface the system started at login does.
type loginStart int

const (
	loginShow   loginStart = iota // the window opens
	loginHidden                   // the window starts closed, as its close leaves it (mainClose)
	loginQuit                     // the interface quits before its window opens, the backend staying
)

// atLoginStart is what an interface started at login (atLogin) does under st.
// With 开机时自动启动 the window opens, or starts closed under
// 启动时收起到菜单栏 (app.StartsHidden, macOS). A login item there only for
// the backend (一直继续), or one nothing wants any more, quits; on macOS the
// backend's stays instead, closed: an interface that quit would leave the
// backend marked "Running in Background" on the Dock (exitsHidden). Settings
// it could not read keep the window.
func atLoginStart(goos string, atLogin bool, st core.Settings, err error) loginStart {
	switch {
	case !atLogin || err != nil:
		return loginShow
	case !st.LaunchAtLogin && st.BackgroundReceive == core.BackgroundReceiveAlways && !exitsHidden(goos):
		return loginHidden
	case !st.LaunchAtLogin:
		return loginQuit
	case app.StartsHidden(goos, st):
		return loginHidden
	}
	return loginShow
}

// quitApp quits again once the compose windows closed; tests swap it.
var quitApp = quitAgain

// relaunching is whether the quit under way came from mygo.App.Relaunch, as
// the updater's "Relaunch Now" does; quitHook records it.
var relaunching atomic.Bool

// quitAgain repeats the quit quitHook prevented: mygo forgets a prevented
// Relaunch, so a plain Quit would leave an updated Godwit closed.
func quitAgain() {
	if relaunching.Load() {
		mygo.App.Relaunch()
	} else {
		mygo.App.Quit()
	}
}

// calledByRelaunch reports whether mygo.App.Relaunch is on the stack.
// shortcut: mygo tells quit listeners nothing of a relaunch, so this matches its
// function name; use its flag once QuitEvent has one.
func calledByRelaunch() bool {
	pc := make([]uintptr, 64)
	frames := runtime.CallersFrames(pc[:runtime.Callers(2, pc)])
	for {
		f, more := frames.Next()
		if strings.HasPrefix(f.Function, "github.com/egoist/mygo.(*Application).Relaunch") {
			return true
		}
		if !more {
			return false
		}
	}
}

// quitHook is the one OnBeforeQuit listener: mygo runs every listener even
// after one prevented the quit. With compose windows open it prevents the
// quit, calls reset (the native flush must run after them, again if it ran)
// and closes them, each flushing its page; once all have gone it quits
// again, or calls kept when the user kept one. With none it runs native.
func quitHook(windows interface {
	Count() int
	CloseAll(func(bool))
}, native func(e *mygo.QuitEvent), reset, kept func()) func(*mygo.QuitEvent) {
	return func(e *mygo.QuitEvent) {
		relaunching.Store(calledByRelaunch()) // each quit, ours repeated too, says again
		if windows.Count() == 0 {
			native(e)
			return
		}
		e.PreventDefault()
		reset()
		windows.CloseAll(func(ok bool) {
			if ok {
				quitApp()
			} else if kept != nil {
				kept()
			}
		})
	}
}

// nativeQuit is the main window's part of a quit: it waits for the main
// window's writes (beforeClose), then quits again; that pass closes the App.
// flushed holds for the current quit attempt only: reset forgets it and
// starts a new attempt (gen), so a flush still running from an earlier
// attempt neither marks this one flushed nor quits. Used on the UI thread only.
type nativeQuit struct {
	beforeClose func(proceed func()) // App.BeforeClose
	close       func()               // App.Close
	quit        func()
	flushed     bool
	gen         int
}

// onQuit prevents a quit not flushed yet and flushes; a flushed one closes
// the App and goes on.
func (n *nativeQuit) onQuit(e *mygo.QuitEvent) {
	if n.flushed {
		n.close()
		return
	}
	e.PreventDefault()
	gen := n.gen
	n.beforeClose(func() {
		if gen != n.gen {
			return // reset since: a later quit owns the outcome
		}
		n.flushed = true
		n.quit()
	})
}

// reset makes the next quit flush again and voids flushes still running.
func (n *nativeQuit) reset() { n.flushed = false; n.gen++ }

// openFailure is what the GUI tells the user when core.New fails: a class
// of reason, never err's text.
func openFailure(err error) string {
	reason := "app.open_failed.other"
	if errors.Is(err, fs.ErrPermission) {
		reason = "app.open_failed.permission"
	}
	return i18n.Tf("app.open_failed", i18n.T(reason))
}

// lockFailure is what the GUI tells the user when it cannot own the data
// directory, and its exit code. The message never carries err's text.
func lockFailure(err error) (msg string, code int) {
	if errors.Is(err, ownerlock.ErrAnotherOwner) {
		return i18n.T("app.another_owner"), 2
	}
	return i18n.T("app.lock_failed"), 1
}

// witURL is the Wit page; over the window's material, ?material tells it to
// tint it as the native root does rather than show it bare around its cards.
func witURL(material bool) string {
	if material {
		return "/wit.html?material"
	}
	return "/wit.html"
}
