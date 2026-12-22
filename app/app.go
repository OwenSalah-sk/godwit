// Package app is Godwit's desktop interface: one App whose view is rebuilt
// every frame from state that only the UI thread changes.
package app

import (
	"cmp"
	"context"
	"errors"
	"log"
	"maps"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/mcpclients"
)

// BodyGlassRect is a frosted surface's visible overlap inside a body page, in
// CSS pixels, rounded by R.
type BodyGlassRect struct {
	X, Y, W, H, R int
}

// Platform is what the App needs from the operating system. OpenFiles,
// OpenDirectory and SaveFile block: call them only off the UI thread.
type Platform interface {
	OpenURL(url string) error
	OpenPath(path string) error
	OpenFiles(multiple bool) ([]string, error)
	OpenImage() (string, error)
	OpenDirectory() (string, error)
	SaveFile(defaultName string) (string, error)
	Notify(n Notification) error
	NotificationsSupported() bool
	SetOpenAtLogin(on bool) error
	// OpenAtLogin reports whether the login item runs: false once the user
	// turned it off in the system. Blocks: call it off the UI thread.
	OpenAtLogin() bool
	SetAppUnread(n int) // the inboxes' unread total on the app icon; 0 clears it
	ShowWindow()        // shows the window, in front
	SetThemeSource(theme string)
	TempDir() string
	// TypeIcon is the icon the file manager shows for files with extension
	// ext (no dot), as a size by size pixel PNG. Blocks: call it off the UI
	// thread.
	TypeIcon(ext string, size int) ([]byte, error)
	// DataDir is the data directory; custom: it is not the default one.
	DataDir() (dir string, custom bool)
	// OpenCompose shows draftID in a compose window of its own.
	OpenCompose(draftID int64)
	// ComposeOpen reports whether draftID's compose window is open or opening.
	// The platform tells the App when that changes: ComposeWindowsChanged.
	ComposeOpen(draftID int64) bool
	// DraftDeleted is told draft id was deleted here: its compose window,
	// if one is open, closes.
	DraftDeleted(id int64)
	// DraftChanged is told draft id's content changed outside its compose
	// window: one open on it reloads, unless it holds unsaved input.
	DraftChanged(id int64)
	// SettingsChanged is told the settings after every change.
	SettingsChanged(st core.Settings)
	// NewBodyView binds a reader page to message. initial, when non-nil, is the
	// fresh sanitized read with remote images blocked. Release revokes the
	// binding; reuse lets the platform keep the empty shell. UI thread only.
	NewBodyView(message int64, initial *core.Message) (view ui.NativeWebView, release func(reuse bool), err error)
	// ReloadImages retries the bound body's images under the current policy.
	// Only manual (加载图片 for this message) may override that policy.
	ReloadImages(message int64, manual bool)
	// BodyGlass tells a body's page what the reader's frosted surfaces cover of
	// it, in CSS pixels: top for the collapsing sticky header and bottom for the
	// floating reply card. Used when system native glass is unavailable. UI thread only.
	BodyGlass(view ui.NativeWebView, top, bottom BodyGlassRect)
	// BodyPan scrolls what a body's page shows at x, y sideways by dx, in CSS
	// pixels: the page gets no wheel of its own. UI thread only.
	BodyPan(view ui.NativeWebView, x, y, dx int)
	// TranslateBody replaces only the body's text nodes; nil shows the original.
	TranslateBody(message int64, texts map[string]string)
	// Print prints the message's body page. UI thread only.
	Print(message int64)
	// NewSignatureView makes the signature page (a signature's rich-text
	// editor, in Settings › Signatures) in the main window; the App makes
	// one and closes it (unregistered and destroyed) as it closes. show
	// switches it to signature id: the page saves the shown one's edit as
	// that one first. flush asks the page to save now; done hears whether
	// it did, on the UI thread, at most once. UI thread only.
	NewSignatureView() (view ui.NativeWebView, show func(id int64), flush func(done func(ok bool)), close func(), err error)
	// NewBirdView makes the About page's 3D bird in the main window; close
	// destroys it. UI thread only.
	NewBirdView() (view ui.NativeWebView, close func(), err error)
	// CheckForUpdates checks now; the updater's own window shows the result
	// and installs a newer version. The Store's package opens its Store page.
	CheckForUpdates()
	// LatestVersion asks the update feed (the Store's catalog for the
	// Store's package) for a version newer than this one, without a
	// window: "" when up to date. Blocks: call off the UI thread.
	LatestVersion(ctx context.Context) (string, error)
	// UpdatesInstallThemselves says whether a newer version installs without
	// asking (the updater's automatic downloads): it waits for a relaunch.
	// It may read a file: call off the UI thread.
	UpdatesInstallThemselves() bool
	// RepoStarred asks the GitHub CLI whether the user starred Godwit's
	// repository: ok is false without gh signed in. Blocks.
	RepoStarred(ctx context.Context) (starred, ok bool)
	// StarRepo stars it with the GitHub CLI. Blocks.
	StarRepo(ctx context.Context) error
}

// Notification is a system notification about a message.
type Notification struct {
	ID, Title, Subtitle, Body string
	MessageID                 int64
	Sender                    string // only set when preview is enabled
	ThreadID                  int64
}

// OAuthFlow signs in with an OAuth provider; the default wraps the Service.
type OAuthFlow interface {
	Begin(ctx context.Context, provider, loginHint string, client core.OAuthClient) (flowID, authURL string, err error)
	Await(ctx context.Context, flowID string) (email string, err error)
	Cancel(flowID string)
}

type serviceOAuth struct{ svc Service }

func (o serviceOAuth) Begin(ctx context.Context, provider, loginHint string, client core.OAuthClient) (string, string, error) {
	return o.svc.BeginOAuth(ctx, provider, loginHint, client)
}
func (o serviceOAuth) Await(ctx context.Context, flowID string) (string, error) {
	return o.svc.AwaitOAuth(ctx, flowID)
}
func (o serviceOAuth) Cancel(flowID string) { o.svc.CancelOAuth(flowID) }

// Deps are the App's collaborators. Post runs a function on the UI thread
// (win.Update in production). Clock and OAuth default to the real ones.
type Deps struct {
	Svc      Service
	Settings core.Settings
	Platform Platform
	Post     func(func())
	Clock    Clock
	OAuth    OAuthFlow

	// SystemLanguage is the system's language tag; the interface uses it
	// while Settings.UILanguage is "".
	SystemLanguage string
	// SetLanguage applies the UI preference; an empty tag follows the system.
	// By default only the catalog changes; the desktop also updates MyGo.
	SetLanguage func(string)

	// Vibrancy: the window has a material, which shows around the panel.
	Vibrancy bool

	// Logf logs what fails out of the user's sight (log.Printf by default).
	// Lines carry no secrets and no mail content.
	Logf func(format string, args ...any)

	// Dev: the build is a development one: the rail offers the Kit gallery.
	Dev bool

	// ExternalAlways: the backend is the user's own godwit --headless, which
	// serves external clients whatever Settings.LocalAPI says.
	ExternalAlways bool

	// Quit quits the app as its own Quit does; the backend's tray asks for it
	// (events.QuitRequested). nil ignores that.
	Quit func()
}

// Page is a top-level screen.
type Page int

const (
	PageMail Page = iota
	PageWit
	PageSettings
	PageOnboarding
	PageKit // dev builds only
	PageContacts
)

// Route is where the App is.
type Route struct {
	Page                                Page
	View                                core.View
	ThreadID, MessageID, ConversationID int64
	Settings                            string
	Contact                             string // the contact the contacts page shows, by address
}

// loadSnap is what a load read that the mail list reads too: a reload in
// the same refresh takes it instead of asking the Service again.
type loadSnap struct {
	accounts []core.Account
	settings core.Settings
	folders  map[int64][]core.Folder // by account
}

// syncBatch is a Sync All in flight: it counts as a sync only once every account finished without failing.
type syncBatch struct {
	pending map[int64]bool // accounts whose SyncNow has not returned
	failed  map[int64]bool // accounts whose SyncNow failed
}

// App is the interface's state. Every field is read and written on the UI thread.
type App struct {
	svc           Service
	plat          Platform
	post          func(func())
	postNoBump    func(func())
	clock         Clock
	oauth         OAuthFlow
	pendingDrafts map[draftRequest]bool

	ctx      context.Context // cancelled by Close or Start's ctx
	cancel   context.CancelFunc
	pumpDone chan struct{} // closed when the event pump has stopped and unsubscribed

	route Route
	gen   uint64 // bumped on every navigation; async results from an older gen are dropped

	fetch         func(ctx context.Context) (core.Settings, []core.Account, error) // what load reads; tests swap it
	loads         latest                                                           // load's reads: one at a time
	loadAgain     bool                                                             // a load asked for while one was in flight: it runs once that lands
	fresh         *loadSnap                                                        // what the load landing now read; nil outside its done
	loaded        bool
	loadErr       error // the newest load's error; nil once a load succeeds
	loadFailing   bool  // loads have failed since the last success: toast once per streak
	accounts      []core.Account
	labels        []core.Label           // in the user's order, as the last load read them
	accountLabels map[int64][]core.Label // labels with counts scoped to each account
	signatures    []core.Signature       // oldest first, as the last load read them
	identities    []core.Identity        // every account's 发件身份, as the last load read them
	sl            simpleLoginUI          // the SimpleLogin integration (ADR 0053), as the last load read it
	appleRelay    core.AppleRelayState   // how Apple's relayed mail shows (ADR 0058), as the last load read it
	addressBooks  []core.AddressBook     // in priority order, as the last load read them
	trusted       []string               // the senders whose remote images load at once, as the last load read them
	blocked       []string               // the blocked senders, as the last load read them or a block changed them
	blockedVer    int                    // counts the blocks and unblocks made here: a load that began before one read the list without it
	settings      core.Settings          // what the interface shows: the newest edit while one saves
	mcpScope      core.MCPScope          // the mcp role's access scope (ADR 0045), as the last load read it or the newest edit set it
	mcpHTTP       mcpHTTPState           // MCP over HTTP (ADR 0057), as the Local API page last read it
	scopeVer      uint64                 // bumped per local scope change
	scopeSavedVer uint64                 // the scopeVer whose save finished
	taskModels    map[string]bool        // the reader's tasks ("summarize", "translate", "" quick replies) core has a model for, and "labels"
	tasks         latest                 // refreshTasks' reads; only the newest answer counts
	pendingDo     atomic.Int32           // in-flight App.do calls whose done callback has not finished

	settingsOK           core.Settings                                                      // the last settings the Service confirmed; a failed save reverts to them
	settingsGen          uint64                                                             // bumped per settings save; only the newest one's result counts
	settingsVer          uint64                                                             // bumped per local settings change
	settingsSavedVer     uint64                                                             // the settingsVer whose save the Service confirmed (or reverted to)
	avatarPolicyVer      uint64                                                             // bumped per local settings change affecting remote avatars (RemoteImages, Proxy)
	avatarPolicySavedVer uint64                                                             // the avatarPolicyVer whose save the Service confirmed (or reverted to)
	saveSettings         func(ctx context.Context, st core.Settings) (core.Settings, error) // tests swap it
	mcpEnv               func() (mcpclients.Env, error)                                     // where 接入 AI 应用 looks for the AI apps; tests swap it
	setLanguage          func(string)
	sysLang              string // Deps.SystemLanguage
	accountsGen          uint64 // the loads.Gen that read a.accounts
	accountsVer          uint64 // bumped per mergeAccount: a load that read before it keeps the merged copies

	externalAlways bool // Deps.ExternalAlways

	loginItemOff bool // the settings want the login item, but the user turned it off in the system (checkLoginItem)

	foreground bool
	vibrancy   bool   // Deps.Vibrancy
	quit       func() // Deps.Quit

	logf        func(format string, args ...any)
	noteRoute   func(ctx context.Context, id string) (Route, bool, error) // where a notification leads; tests wrap it
	note        latest                                                    // where a notification click leads; only the newest navigates
	noteFirst   string                                                    // a click, or OpenCompose, that came before the first load
	noteSeen    map[string]time.Time                                      // when each click was taken: one given to both processes counts once
	inboxUnread int                                                       // the inboxes' unread total
	appUnread   int                                                       // what the app icon shows; -1 before the first update

	history, ahead []Route // navigation: routes behind and, after back, ahead
	dev            bool
	pages          map[Page]pageView
	sidebarHidden  bool
	// sidebarPull is how far a drag has gone past the sidebar's least width,
	// and sidebarDragFrom the width the drag started from (0: no drag).
	sidebarPull, sidebarDragFrom float32
	sidebarW                     float32        // the sidebars' width as dragged, shared by every page; 0 until the first panel
	slide                        func() float32 // how much of the sidebar shows as it folds and opens (slideWidth)
	listW                        float32        // the mail list's width as dragged; 0 until the mail page shows
	sidebarSave                  func()         // stops the pending save of a dragged width
	latest                       string         // a newer version the update feed offers (watchLatest); "" none
	latestInstalls               bool           // it installs itself and waits for a relaunch

	dirty             []events.Event // events since the last refresh
	refreshStop       func()         // the pending throttled refresh; nil when none
	events, refreshes int            // counted for tests: refreshes stay far fewer than events

	// The counts (accounts, folders' and views' unread, starred, outbox)
	// are read at most once per countsEvery while mail events keep coming
	// (countsLater); the list is read at every refresh.
	countsAt      time.Time // when the last refresh that read them ran; zero before one
	countsOwed    bool      // a refresh since then left them as they were: countsTimer reads them
	countsTimer   func()    // stops the trailing refresh that reads them; nil when none
	countsTimerAt time.Time // when countsTimer fires
	countsNow     bool      // mail written here landed: the next refresh reads them, at once

	sideScroll kit.ScrollKeeper    // where the page's sidebar list is scrolled to (sidebarScroll), made anew as the sidebar is
	syncBatch  *syncBatch          // the Sync All in flight; nil when none
	syncing    map[int64]bool      // accounts syncing now
	syncAsked  map[int64]bool      // accounts whose SyncNow, asked for here, has not returned
	syncErr    map[int64]syncFail  // each account's failing sync, until it syncs
	syncTopic  *live.Topic         // what the sync status reads of syncing, syncErr, syncedAt (syncChanged)
	minute     *ui.Signal[int]     // the window's minute, for the ages the sync status shows (minuteTick)
	syncOpen   bool                // the sync status's account list shows
	syncedAt   time.Time           // the last successful sync; zero before one
	syncedAtBy map[int64]time.Time // each account's last successful sync since launch
	ticking    bool                // a minute tick redraws the sync age
	offScreen  bool                // the main window is out of sight (SetOffScreen): hidden to the menu bar, or minimized

	syncProgress map[int64]events.Progress // latest snapshot of each active round

	addAccount *onboarding // the add-account sheet; nil when closed
	mail       *mailPage   // the Mail section
	palette    palette     // the ⌘K search panel
	menu       menuBar     // the menu bar's commands and state
	writes     *writeQueue // writes to the Service, ordered per resource

	closeAsk    bool   // a write failed or is slow as the window closes: ask
	closeErr    error  // why
	closeAnyway func() // closes after all

	witView    ui.NativeWebView                                  // the Wit page; nil before SetWitPage
	witOpen    func(conv int64) (version int64)                  // tells the Wit page the route's conversation
	witCreated func(conv int64) (version int64)                  // the same, for the conversation its Ask made
	witAsk     func(query string, quoted ...core.MessageSummary) // hands a question, quoting mail, to the Wit page, which asks it
	arrival    core.SummaryArrival                               // 收到就总结's state, read with the tasks (refreshTasks)

	link     string // the link waiting for confirmation
	linkOpen bool   // the link dialog shows

	dateAsk replyDateAsk // 选日期…'s dialog (deadline.go)

	mcpSend mcpSendState         // godwit mcp's send request waiting for the user (mcpsend.go)
	cleanup cleanupAsk           // a cleanup list to confirm (cleanup.go)
	quotas  map[int64]core.Quota // the mailboxes' quotas, by account, for 邮箱快满了 (quota_alert.go)
	quotaAt time.Time            // when they were last read

	customIcons map[int64]accountImage    // by account id: its uploaded icon (accountImage)
	typeIcons   map[string]ui.ImageSource // by extension: the file manager's icon (typeIcon)

	downloads []*download // attachment downloads, the running one first (downloads.go)
	// staged is each cached attachment's copy under its own name, by ID, in a
	// tempDir: a chip drags it out (stageCached). UI thread.
	staged map[int64]string

	tempMu   sync.Mutex
	tempDirs []string // made by tempDir; Close removes them

	unread         map[int64]int           // per account, summed over its folders
	accountFolders map[int64][]core.Folder // per account, as the last load read them: the scope page's folder trees
	toasts         []ui.Toast              // shown on the next frame
	closeToasts    []string                // the IDs of toasts to close on the next frame

	undoToasts map[int64]bool // outbox items offered undo send: true while the toast shows
	undoList   latest         // offerUndo's listing; only the newest counts
}

// New builds an App; Start brings it up.
// A text field on a page made anew keeps the focus (live.Page).
func init() { kit.FieldOf = live.FieldOf }

func New(d Deps) *App {
	a := &App{settings: d.Settings, settingsOK: d.Settings, setLanguage: d.SetLanguage, svc: d.Svc, plat: d.Platform, post: live.Post(d.Post), postNoBump: d.Post, clock: d.Clock, oauth: d.OAuth, sysLang: d.SystemLanguage, vibrancy: d.Vibrancy, externalAlways: d.ExternalAlways, appUnread: -1, mcpEnv: mcpclients.Local}
	kit.Glass = d.Vibrancy // dialogs frost their panels over a window on a material
	if a.setLanguage == nil {
		a.setLanguage = func(tag string) { i18n.SetLanguage(cmp.Or(tag, a.sysLang)) }
	}
	if a.clock == nil {
		a.clock = realClock{}
	}
	if a.logf = d.Logf; a.logf == nil {
		a.logf = log.Printf
	}
	a.noteRoute = a.notificationRoute
	if a.oauth == nil {
		a.oauth = serviceOAuth{d.Svc}
	}
	a.fetch = func(ctx context.Context) (core.Settings, []core.Account, error) {
		accs, err := a.svc.ListAccounts(ctx)
		if err != nil {
			return core.Settings{}, nil, err
		}
		st, err := a.svc.GetSettings(ctx)
		return st, accs, err
	}
	a.saveSettings = a.svc.SetSettings
	a.writes = newWriteQueue(a)
	a.mail = newMailPage(a)
	a.pages = map[Page]pageView{PageMail: a.mail, PageWit: newAskPage(a), PageSettings: newSettingsPage(a), PageContacts: newContactsPage(a)}
	a.pages[PageOnboarding] = newOnboarding(a, false)
	a.pages[PageKit] = &kitPage{}
	a.dev = d.Dev
	a.syncing, a.syncAsked, a.syncErr, a.syncedAtBy = map[int64]bool{}, map[int64]bool{}, map[int64]syncFail{}, map[int64]time.Time{}
	a.syncProgress = map[int64]events.Progress{}
	a.undoToasts = map[int64]bool{}
	a.syncTopic = live.NewTopic()
	a.ctx, a.cancel = context.WithCancel(context.Background())
	a.quit = d.Quit
	a.pumpDone = make(chan struct{})
	return a
}

// Start loads accounts and settings and starts the event pump. Cancelling
// ctx closes the App's work as Close does.
func (a *App) Start(ctx context.Context) {
	context.AfterFunc(ctx, a.cancel)
	ch, unsub := a.svc.Subscribe()
	go func() {
		defer close(a.pumpDone)
		defer unsub()
		for {
			select {
			case <-a.ctx.Done():
				return
			case ev, ok := <-ch:
				if !ok {
					return
				}
				a.postEvent(ev)
			}
		}
	}()
	a.load()
	a.checkLoginItem()
	a.after(latestFirst, a.watchLatest)
}

func (a *App) postEvent(ev events.Event) {
	if ev.Type != events.MessagesChanged {
		a.onUI(func() { a.onEvent(ev) })
		return
	}
	// Invalidate prefetch and queue the refresh now. Only the refresh
	// changes visible state, and its timer already bumps the UI.
	a.postNoBump(func() {
		if a.ctx.Err() == nil {
			a.onEvent(ev)
		}
	})
}

// latestFirst leaves the updater's own check at launch, which may start
// installing, its head start; latestEvery spaces the checks after it.
const latestFirst, latestEvery = time.Minute, 6 * time.Hour

// watchLatest reads the newer version now and every latestEvery after.
func (a *App) watchLatest() {
	a.readLatest()
	a.after(latestEvery, a.watchLatest)
}

// readLatest asks the update feed for a newer version, for the sidebar's
// update card and About's button; not while automatic update checks are
// off (Settings.UpdateChecks), when only Check for Updates asks.
func (a *App) readLatest() {
	if !a.settings.UpdateChecks {
		return
	}
	var v string
	var auto bool
	a.do(func(ctx context.Context) (err error) {
		v, err = a.plat.LatestVersion(ctx)
		auto = a.plat.UpdatesInstallThemselves()
		return err
	}, func(err error) {
		if err == nil && a.settings.UpdateChecks {
			a.latest, a.latestInstalls = v, auto
		} // a dev build, offline: Check for Updates says why
	})
}

// load re-reads accounts, settings and unread counts. One load reads at a
// time: one asked for meanwhile runs once it lands, so a burst of events
// costs at most two. The first load picks the start route. A mail list
// refresh waiting for the load (mailPage.waitLoad) reads with what it read.
func (a *App) load() {
	if a.loads.loading {
		a.loadAgain = true
		return
	}
	a.loadAgain = false
	var accs []core.Account
	var st core.Settings
	var unread map[int64]int
	var folders map[int64][]core.Folder
	var labels []core.Label
	var accLabels map[int64][]core.Label
	var sigs []core.Signature
	var idents []core.Identity
	identsRead := false
	var slState core.SimpleLoginState
	var arState core.AppleRelayState
	arRead := false
	var slAliases []core.SimpleLoginAlias
	slRead := false
	var addressBooks []core.AddressBook
	booksRead := false
	var trusted, blocked []string
	listsRead := false
	inbox := 0
	fetch, ver, blockedVer, accountsVer := a.fetch, a.settingsVer, a.blockedVer, a.accountsVer
	settled := ver == a.settingsSavedVer // no local change waits for its save
	var scope core.MCPScope
	scopeRead, scopeVer := false, a.scopeVer
	scopeSettled := scopeVer == a.scopeSavedVer
	a.loads.Run(a, func(ctx context.Context) error {
		var err error
		if st, accs, err = fetch(ctx); err != nil {
			return err
		}
		if sc, err := a.svc.MCPScope(ctx); err == nil { // the settings pages' only: a failure keeps the last one
			scope, scopeRead = sc, true
		}
		labels, _ = a.svc.ListLabels(ctx) // chips only: a failure keeps the last ones
		accLabels, _ = a.svc.AllAccountLabels(ctx)
		sigs, _ = a.svc.ListSignatures(ctx) // likewise
		if ids, err := a.svc.ListIdentities(ctx, 0); err == nil {
			idents, identsRead = ids, true
		}
		slState, slAliases, slRead = loadSimpleLogin(ctx, a.svc)
		if st, err := a.svc.AppleRelay(ctx); err == nil {
			arState, arRead = st, true
		}
		if ab, abErr := a.svc.ListAddressBooks(ctx); abErr == nil {
			addressBooks, booksRead = ab, true
		}
		// The sender lists too: listsRead says whether to take them.
		trusted, err = a.svc.TrustedImageSenders(ctx)
		if err == nil {
			blocked, err = a.svc.BlockedSenders(ctx)
		}
		listsRead = err == nil
		unread, folders = map[int64]int{}, map[int64][]core.Folder{}
		for _, acc := range accs {
			fs, err := a.svc.ListFolders(ctx, acc.ID)
			if err != nil {
				return err
			}
			folders[acc.ID] = fs
			unread[acc.ID] = 0 // every account has a key, folders or not
			for _, f := range fs {
				if f.Role == "junk" || f.Role == "trash" { // as the sidebar's folder rows count
					continue
				}
				unread[acc.ID] += f.Unread + f.MailboxUnread // an only identity's mail counts too (ADR 0052)
				if f.Role == "inbox" {
					inbox += f.Unread + f.MailboxUnread
				}
			}
		}
		return nil
	}, func(err error) {
		if err == nil {
			if accountsVer != a.accountsVer { // a save landed after this read: its copy stays until the load it asked for
				for i, acc := range accs {
					if j := slices.IndexFunc(a.accounts, func(m core.Account) bool { return m.ID == acc.ID }); j >= 0 {
						accs[i] = a.accounts[j]
					}
				}
			}
			a.fresh = &loadSnap{accounts: accs, settings: st, folders: folders}
		}
		defer a.loadLanded()
		a.loadErr = err
		if err != nil {
			if a.loaded && !a.loadFailing { // the first load's error shows in place of the shell
				a.toastErr(err)
			}
			a.loadFailing = true
			return
		}
		a.loadFailing = false
		first := !a.loaded
		avatars := settingsSettled
		for _, old := range a.accounts {
			if !slices.ContainsFunc(accs, func(acc core.Account) bool { return acc.ID == old.ID }) {
				avatars = trustChanged
				break
			}
		}
		a.accounts, a.accountsGen, a.unread, a.accountFolders, a.loaded = accs, a.loads.Gen(), unread, folders, true
		a.readQuotas()
		if b := a.syncBatch; b != nil { // a removed account no longer holds up or fails the batch
			for id := range b.pending {
				if !slices.ContainsFunc(accs, func(acc core.Account) bool { return acc.ID == id }) {
					delete(b.pending, id)
				}
			}
			for id := range b.failed {
				if !slices.ContainsFunc(accs, func(acc core.Account) bool { return acc.ID == id }) {
					delete(b.failed, id)
				}
			}
			a.finishBatch()
		}
		if listsRead {
			if !slices.Equal(a.trusted, trusted) {
				avatars = trustChanged
			}
			a.trusted = trusted
			if blockedVer == a.blockedVer { // else the read may predate a block made here, and would take its badge back off
				a.blocked = blocked
			}
		}
		if sigs != nil {
			a.signatures = sigs
		}
		if identsRead {
			a.identities = idents
			a.identitiesLoaded()
		}
		if slRead {
			a.sl.state, a.sl.aliases = slState, slAliases
		}
		if arRead {
			a.appleRelay = arState
		}
		if booksRead {
			a.addressBooks = addressBooks
		}
		if labels != nil {
			a.labels = labels
			if a.mail != nil {
				a.mail.labelsLoaded()
			}
		}
		if accLabels != nil {
			a.accountLabels = accLabels
		}
		if scopeRead && scopeSettled && scopeVer == a.scopeVer && scopeVer == a.scopeSavedVer { // else it may predate a local change
			a.mcpScope = scope
		}
		if settled && ver == a.settingsVer && ver == a.settingsSavedVer { // else st may predate a local change
			old := a.settings
			a.settings, a.settingsOK = st, st
			if !sameSettings(old, st) {
				a.settingsEffects(old, st, first)
			}
		}
		if avatars == trustChanged {
			a.contacts().avatars = nil
		}
		a.mail.reader.avatarsChanged(avatars) // with the settings above: loadAvatar holds them while a local policy change is unsaved
		a.refreshTasks()                      // skills or services may have changed too
		a.inboxUnread = inbox
		a.showUnread(inbox)
		if first {
			a.setLanguage(st.UILanguage)
			a.loadMCPSends() // asked while no interface was open: no event of them reached this one
		}
		gone := func(id int64, _ bool) bool { _, ok := unread[id]; return !ok } // a removed account
		maps.DeleteFunc(a.syncing, gone)
		maps.DeleteFunc(a.syncProgress, func(id int64, _ events.Progress) bool { return gone(id, false) })
		maps.DeleteFunc(a.syncErr, func(id int64, _ syncFail) bool { return gone(id, false) })
		switch {
		case len(accs) == 0 && a.route.Page != PageOnboarding:
			a.history, a.ahead = nil, nil
			a.setRoute(Route{Page: PageOnboarding})
		case len(accs) > 0 && first:
			a.setRoute(Route{Page: PageMail, View: core.View{Unified: "inbox"}})
		}
		if id := a.noteFirst; first && id != "" {
			a.noteFirst = ""
			a.Open(id)
		}
	})
}

// loadLanded follows a load's done: the mail list's reload that waited for
// it reads with what it read (a.fresh, cleared here), then the load asked
// for meanwhile runs, if any. A refresh that came during this load asked
// for that one: the list reads again once it lands too. So a steady stream
// of events still moves the list on, once per load.
func (a *App) loadLanded() {
	again := a.loadAgain
	if p := a.mail; p.waitLoad {
		p.waitLoad = false
		p.reloadList(true) // reloadLater marked the views if they need it
		p.waitLoad = p.waitLoad || again
	}
	a.fresh = nil
	if again {
		a.load()
	}
}

// Busy reports whether work the user started runs in this process and ends
// with it: a model's or 识别模型's download, a local archive's import, an
// attachment's download. UI thread.
func (a *App) Busy() bool {
	p := a.pages[PageSettings].(*settingsPage)
	return len(p.models.downloads) > 0 || p.recognition.download != nil || len(a.mail.imports) > 0 || len(a.downloads) > 0
}

// MailReady reports whether the initial load has settled on onboarding or
// on the mail list: the route's list has landed since its view was set. A
// reread after it (a refresh, the views' counts) does not take it back. UI
// thread.
func (a *App) MailReady() bool {
	if !a.loaded {
		return false
	}
	p := a.mail
	return a.route.Page == PageOnboarding || (a.route.Page == PageMail && p.view == a.route.View && p.listLanded)
}

// Close cancels all work in flight, attachment downloads included, whose
// done callbacks never run, closes
// the reader's body pages and removes the temporary copies of opened
// attachments. UI thread.
func (a *App) Close() {
	a.cancel() // the event pump unsubscribes as it stops
	a.mail.reader.closeViews()
	a.pages[PageSettings].(*settingsPage).closeSignature()
	a.pages[PageSettings].(*settingsPage).closeBird()
	a.tempMu.Lock()
	defer a.tempMu.Unlock()
	for _, d := range a.tempDirs {
		os.RemoveAll(d)
	}
	a.tempDirs = nil
}

// tempDir makes a new directory in parent ("" for the system's) that Close
// removes. Safe off the UI thread.
func (a *App) tempDir(parent string) (string, error) {
	a.tempMu.Lock()
	defer a.tempMu.Unlock()
	if err := a.ctx.Err(); err != nil {
		return "", err
	}
	d, err := os.MkdirTemp(parent, "godwit-")
	if err == nil {
		a.tempDirs = append(a.tempDirs, d)
	}
	return d, err
}

// flushWait is how long BeforeClose waits for the writes before it asks.
const flushWait = 3 * time.Second

// errFlushSlow is why BeforeClose asks when the writes take longer than flushWait.
var errFlushSlow = errors.New("still saving")

// errViewUnsaved is why BeforeClose asks while the view editor has changes.
var errViewUnsaved = errors.New("the view was not saved")

// BeforeClose saves the signature page's edit and the settings' account
// fields, waits for every write in
// flight, then calls proceed: before the window closes or the App quits
// (compose windows have flushed their drafts by then, on their own). When
// a write fails, or they have not finished within flushWait, the window
// shows and asks whether to close anyway; writes that finish while it asks
// close after all.
func (a *App) BeforeClose(proceed func()) {
	defer live.Bump() // called from the platform, outside the view's handlers
	if a.mail.viewUnsaved() {
		a.closeErr, a.closeAsk = errViewUnsaved, true
		a.closeAnyway = func() {
			a.mail.closeViewEditor()
			a.BeforeClose(proceed)
		}
		a.plat.ShowWindow()
		return
	}
	settled := false
	ask := func(err error) {
		settled = true
		a.closeErr, a.closeAnyway, a.closeAsk = err, proceed, true
		a.plat.ShowWindow()
	}
	stop := a.after(flushWait, func() {
		if !settled {
			ask(errFlushSlow)
		}
	})
	settle := func(err error) {
		stop()
		switch {
		case err == nil && (!settled || a.closeAsk && (errors.Is(a.closeErr, errFlushSlow) || a.closeErr == errSignatureUnsaved)):
			settled, a.closeAsk = true, false
			proceed()
		case !settled:
			ask(err)
		}
	}
	mark := a.writes.Mark() // every write failing from here on counts
	p := a.pages[PageSettings].(*settingsPage)
	p.flushSignature(func(sigErr error) {
		p.commitEdits()
		a.writes.Idle(func() {
			err := errors.Join(a.writes.ErrorsSince(mark)...)
			if err == nil {
				err = sigErr // alone, so a late save can settle it
			} else if sigErr != nil {
				err = errors.Join(err, sigErr)
			}
			settle(err)
		})
	})
}

// SetForeground records whether the window is in front, and tells the
// backend, which notifies new mail and narrows background syncs by it.
func (a *App) SetForeground(on bool) {
	defer live.Bump() // called from the platform, outside the view's handlers
	if a.foreground && !on {
		a.mail.reader.pausePaint()
	}
	a.foreground = on
	if on {
		a.checkLoginItem() // the user may come back from the system's login items
	}
	a.writes.Chain("ui-foreground", func(ctx context.Context) error { return a.svc.SetUIForeground(ctx, on) }, a.toastErr)
}

// OnUI posts f to the UI thread unless the App has closed by then, for
// callbacks from elsewhere (the Wit page's).
func (a *App) OnUI(f func()) { a.onUI(f) }

// ComposeWindowsChanged is told a compose window opened or went (on the UI
// thread): the drafts list is read again, and the pane follows its draft.
func (a *App) ComposeWindowsChanged() {
	defer live.Bump() // called from the platform, outside the view's handlers
	if _, ok := draftsOf(a.mail.folders, a.mail.view); ok {
		a.mail.reload()
	}
}

// onUI posts f to the UI thread unless the App has closed by then. The
// post Bumps after f (live.Post): a Bump here too would make every Page
// anew twice.
func (a *App) onUI(f func()) {
	a.post(func() {
		if a.ctx.Err() == nil {
			f()
		}
	})
}

// do runs fn on a goroutine and then done on the UI thread, unless Close
// cancelled fn's context first.
func (a *App) do(fn func(ctx context.Context) error, done func(err error)) {
	ctx := a.ctx
	if done != nil {
		a.pendingDo.Add(1)
	}
	go func() {
		err := fn(ctx)
		if done != nil {
			a.onUI(func() {
				defer a.pendingDo.Add(-1)
				done(err)
			})
		}
	}()
}

// refreshTasks asks core which of the reader's tasks resolve a model, and
// 收到就总结's state, after a load, a settings save and a model service change. Without a model they
// are hidden; any other error shows them, so their run reports it.
func (a *App) refreshTasks() {
	got := map[string]bool{}
	var arrival core.SummaryArrival
	a.tasks.Run(a, func(ctx context.Context) error {
		for _, task := range []string{"summarize", "translate", ""} {
			_, err := a.svc.TaskModel(ctx, task)
			got[task] = !errors.Is(err, core.ErrAINotConfigured) && !errors.Is(err, core.ErrModelServiceNotFound) && !errors.Is(err, core.ErrModelNotFound)
		}
		got["labels"] = a.svc.LabelModelReady(ctx)
		arrival, _ = a.svc.SummaryArrivalState(ctx) // shortcut: a failed read shows 收到就总结 as never chosen until the next refresh
		return nil
	}, func(error) {
		a.arrival = arrival
		if maps.Equal(a.taskModels, got) {
			return
		}
		a.taskModels = got
		if a.route.Page == PageMail {
			a.mail.reader.startAI() // what became available starts; each part runs once
		}
	})
}

// query is do for a read whose result belongs to the current route: done is
// dropped if the App navigated meanwhile.
func (a *App) query(fn func(ctx context.Context) error, done func(err error)) {
	a.do(fn, a.here(done))
}

// here is done for a read whose result belongs to the current route: it is
// dropped if the App navigated meanwhile.
func (a *App) here(done func(err error)) func(err error) {
	gen := a.gen
	return func(err error) {
		if gen == a.gen {
			done(err)
		}
	}
}

// after runs f on the UI thread once d has passed, unless stop was called
// before f ran.
func (a *App) after(d time.Duration, f func()) (stop func()) {
	stopped := false // UI thread only
	cancel := a.clock.AfterFunc(d, func() {
		a.onUI(func() {
			if !stopped {
				f()
			} else {
				live.Unchanged()
			}
		})
	})
	return func() { stopped = true; cancel() }
}
