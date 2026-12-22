package app

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"runtime"
	"slices"
	"sync"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// pageView is a top-level page in the window's frame. refresh re-reads what
// the page shows; the events are hints only (their IDs never tell everything
// that changed), and nil when the page was just navigated to.
type pageView interface {
	Sidebar()
	Content()
	Title() (title, sub string)
	refresh(hints []events.Event)
}

// breadcrumber is a page whose title bar shows where it is (parent › current)
// in place of a title and the search: a settings sub-page. Clicking the
// parent calls BreadcrumbUp.
type breadcrumber interface {
	Breadcrumb() (parent, current string, ok bool)
	BreadcrumbUp()
}

// goos is a var so a test can pose as another platform.
var goos = runtime.GOOS

// splitChrome reports whether the platform splits the global title bar (logo
// menu, navigation, centered search, native window controls) from a Mica
// context bar aligned with the sidebar, list and reader below (Windows and
// Linux). macOS keeps its single-row unified title bar.
func splitChrome() bool { return goos != "darwin" }

// chromeMetrics is the top bar's height and the panels' corner radius. Windows
// draws the design's 40 px strip with 8 px corners; elsewhere the bar is at
// least TopBarHeight (the window controls only take room beside our bar).
func chromeMetrics(titleH float32, t theme.Tokens) (barH, radius float32) {
	if goos == "windows" && titleH > 0 {
		return titleH, t.Radius.Lg
	}
	return max(theme.TopBarHeight, titleH), t.Radius.Xl
}

const (
	refreshEvery = 250 * time.Millisecond
	// countsEvery is how often a stream of mail events (a sync) rereads the
	// counts: the accounts' and folders' unread, the views' and starred
	// counts, the outbox. Reading the views walks the mail once per view
	// (up to a second on a large mailbox, with the one connection held),
	// and a sync's events come every few seconds: rereading them at each
	// would hold the connection a fifth of the time. At 20 s it is a few
	// percent, and a badge lags the mail it counts by 20 s at most, during
	// a sync only.
	countsEvery = 20 * time.Second
	// writeCountsEvery is how often mail written here (mark read, move)
	// rereads the counts: the first write at once, the others of a run
	// together once it has passed.
	writeCountsEvery = 5 * time.Second
)

func (a *App) page() pageView { return a.pages[a.route.Page] }

// navigate goes to r, after the current route in the history; the routes
// ahead are dropped.
func (a *App) navigate(r Route) {
	if a.mail.askToLeave(func() { a.navigate(r) }) {
		return
	}
	if r == a.route {
		a.mail.closeViewEditor() // the editor covers this route's list
		return
	}
	a.history, a.ahead = append(a.history, a.route), nil
	a.setRoute(r)
}

func (a *App) back() {
	if a.mail.askToLeave(a.back) {
		return
	}
	if n := len(a.history); n > 0 {
		a.ahead = append(a.ahead, a.route)
		r := a.history[n-1]
		a.history = a.history[:n-1]
		a.setRoute(r)
	} else if a.route.Page == PageSettings { // settings opened with no history still has a way out
		a.navigate(a.leaveSettings())
	}
}

func (a *App) forward() {
	if a.mail.askToLeave(a.forward) {
		return
	}
	if n := len(a.ahead); n > 0 {
		a.history = append(a.history, a.route)
		r := a.ahead[n-1]
		a.ahead = a.ahead[:n-1]
		a.setRoute(r)
	}
}

// setRoute shows r: results of queries for the old route are dropped, and
// the page reads what it shows.
func (a *App) setRoute(r Route) {
	if a.goneLabel(r) || a.goneView(r) || a.goneMailbox(r) {
		r = Route{Page: PageMail, View: core.View{Unified: "inbox"}}
	}
	a.mail.closeViewEditor()
	if r.Page != PageMail {
		a.mail.stopOlder() // older mail is fetched only while the list shows
		a.mail.reader.pausePaint()
	}
	if r.Page != PageSettings || r.Settings != "about" {
		a.pages[PageSettings].(*settingsPage).closeBird() // its WebGL runs only while About shows
	}
	if r.Page != PageSettings {
		a.pages[PageSettings].(*settingsPage).scroll.Reset() // opened again, it starts at its top
	}
	a.route = r
	a.gen++
	if r.Page == PageMail {
		a.mail.switchView()
	} else {
		a.page().refresh(nil)
	}
}

// onEvent notes ev for the next refresh, at most one per refreshEvery; sync
// events also update the sync status at once.
func (a *App) onEvent(ev events.Event) {
	if ev.Type == events.MCPHTTPChanged { // only the Local API page shows it: nothing to refresh
		a.loadMCPHTTP()
		return
	}
	a.events++
	if ev.Type == events.DraftsChanged && ev.DraftID != 0 {
		a.plat.DraftChanged(ev.DraftID) // and the rest refreshes as for any drafts.changed
	}
	switch ev.Type {
	case events.RunsChanged: // only the Wit sidebar shows it: no refresh of the rest
		if p, ok := a.pages[PageWit].(*askPage); ok && a.route.Page == PageWit {
			p.load()
		}
		return
	case events.MCPSendsChanged: // only the confirmation dialog shows them
		a.loadMCPSends()
		return
	case events.ImportProgress: // only its toast shows it; MessagesChanged refreshes the rest
		a.mail.importProgress(ev)
		return
	case events.NotificationClicked: // the backend's notification
		a.NotificationClicked(ev.Notification)
		return
	case events.OpenRequested: // the backend's tray, a program's OpenDraft, a link the system handed the backend
		a.Open(cmp.Or(ev.Open, OpenWindow))
		return
	case events.ComposeRequested: // the backend's tray
		a.Open(OpenCompose)
		return
	case events.QuitRequested, events.BackendStopping: // the backend's tray, or the backend going (a quit sent to it, the session ending)
		if a.quit != nil {
			a.quit()
		}
		return
	case events.AddressBooksChanged:
		a.mail.reader.avatarsChanged(contactsChanged)
		a.contacts().avatars = nil
	case events.SyncStarted:
		delete(a.syncProgress, ev.AccountID)
		a.syncing[ev.AccountID] = true
		a.syncChanged()
		return
	case events.SyncProgress: // status only: mail changes have their own events
		if ev.Progress != nil {
			a.syncing[ev.AccountID] = true // the start may have been dropped
			a.syncProgress[ev.AccountID] = *ev.Progress
		}
		return
	case events.Dropped: // a sync's end may have been lost
		clear(a.syncProgress)
		clear(a.syncing)
	case events.SyncFinished:
		_, failed := a.syncErr[ev.AccountID]
		waiting := a.mail.older.notYet != 0
		delete(a.syncing, ev.AccountID)
		delete(a.syncProgress, ev.AccountID)
		delete(a.syncErr, ev.AccountID)
		now := a.clock.Now()
		if a.syncBatch == nil { // a Sync All sets it once all its accounts finish
			a.syncedAt = now
		}
		a.syncedAtBy[ev.AccountID] = now
		a.mail.older.notYet = 0
		a.tick()
		if !failed && !waiting && a.countsLaterFor(ev.AccountID) {
			// A round's mail changes come as their own events. What only its
			// end can change (the accounts, a new folder) waits for the
			// counts' next read: a worker's round ends every few seconds
			// across accounts, and each full refresh read the views.
			a.countsOwed = true
			a.trailCounts(countsEvery)
			// Nothing outside syncTopic changed on this early-return path.
			a.syncChanged()
			return
		}
	case events.SyncFailed:
		delete(a.syncing, ev.AccountID)
		delete(a.syncProgress, ev.AccountID)
		f := a.syncErr[ev.AccountID]
		f.err, f.kind = ev.Error, ev.Kind
		if f.since.IsZero() {
			f.since = a.clock.Now()
		}
		a.syncErr[ev.AccountID] = f
		a.tick() // a failure that lasts turns red
	case events.OutboxChanged:
		a.offerUndo()
	case events.DraftConflict: // a server draft changed in another app too (ADR 0050)
		a.toastAs(kit.ToastWarning, i18n.T("mail.draft.conflict."+ev.Kind))
	case events.PluginsChanged: // a card's plugin may have been switched
		a.mail.reader.reloadPluginParts()
	case events.SkillsChanged:
		r := a.mail.reader
		r.skills.restart()
		if r.loaded {
			r.loadSkills(true)
		}
	}
	a.mail.reader.prefetchEvent(ev) // at once: a refresh may come after the next open
	a.dirty = append(a.dirty, ev)
	a.refreshSoon()
}

// refreshSoon refreshes in refreshEvery, with the events noted meanwhile,
// unless a refresh is due already.
func (a *App) refreshSoon() {
	if a.refreshStop == nil {
		a.refreshStop = a.after(refreshEvery, func() {
			dirty := a.dirty
			a.dirty, a.refreshStop = nil, nil
			a.refresh(dirty)
		})
	}
}

// refresh re-reads the accounts, settings and unread counts, and what the
// page shows. While mail events keep coming, the counts wait (countsLater):
// the list alone is read, and the counts once countsEvery has passed.
func (a *App) refresh(dirty []events.Event) {
	a.refreshes++
	// Skills alone skip the rest, unless mail written here waits for this refresh (countsNow).
	if len(dirty) > 0 && !a.countsNow && !slices.ContainsFunc(dirty, func(ev events.Event) bool { return ev.Type != events.SkillsChanged }) {
		if a.route.Page == PageSettings && a.pages[PageSettings].(*settingsPage).showsSkills() {
			a.page().refresh(dirty)
		}
		return // onEvent 已刷新阅读器的 Skill，隐藏状态也包含在内。
	}
	if a.route.Page != PageMail {
		a.mail.missed = true // its list is not read: the way back reads it
	}
	if a.countsLater(dirty) {
		a.countsOwed = true
		a.trailCounts(countsEvery)
		if a.route.Page == PageMail {
			a.mail.refreshList()
		} else {
			a.page().refresh(dirty)
		}
		return
	}
	a.countsRead()
	a.load()
	a.page().refresh(dirty)
}

// countsLater reports whether a refresh for dirty leaves the counts as they
// are: dirty holds only mail events of accounts the App knows (a sync's),
// the counts were read less than countsEvery ago, and no mail written here
// has landed since.
func (a *App) countsLater(dirty []events.Event) bool {
	if len(dirty) == 0 {
		return false
	}
	return !slices.ContainsFunc(dirty, func(ev events.Event) bool {
		if ev.Type != events.MessagesChanged && ev.Type != events.MessageReceived {
			return true
		}
		return !a.countsLaterFor(ev.AccountID)
	})
}

// countsLaterFor is countsLater for one event of account id (0: none):
// the App knows it, the counts were read less than countsEvery ago, and no
// mail written here has landed since.
func (a *App) countsLaterFor(id int64) bool {
	if a.countsNow || !a.loaded || a.countsAt.IsZero() || a.clock.Now().Sub(a.countsAt) >= countsEvery {
		return false
	}
	return id == 0 || slices.ContainsFunc(a.accounts, func(acc core.Account) bool { return acc.ID == id })
}

// countsRead notes a refresh that reads the counts: the trailing one is no
// longer needed.
func (a *App) countsRead() {
	a.countsAt, a.countsOwed, a.countsNow = a.clock.Now(), false, false
	if a.countsTimer != nil {
		a.countsTimer()
		a.countsTimer = nil
	}
}

// trailCounts reads the counts a refresh left once every has passed since
// they were last read, so the last of a burst's changes shows. A trailing
// read already due sooner stays; a later one moves to this time.
func (a *App) trailCounts(every time.Duration) {
	at := a.countsAt.Add(every)
	if a.countsTimer != nil {
		if !at.Before(a.countsTimerAt) {
			return
		}
		a.countsTimer()
	}
	a.countsTimerAt = at
	a.countsTimer = a.after(at.Sub(a.clock.Now()), func() {
		a.countsTimer = nil
		if a.countsOwed {
			a.countsNow = true
			// SyncFinished: a page that rereads on it (the rules' folders) sees a sync that waited here.
			a.refresh([]events.Event{{Type: events.MessagesChanged}, {Type: events.SyncFinished}})
		}
	})
}

// mailWritten follows a write of mail made here (mark read, move, delete,
// archive): the counts are read at the next refresh, which comes at once,
// whether or not the write's own event has refreshed already. Within
// writeCountsEvery of their last read they wait until it has passed, so a
// run of writes (opening mail after mail marks each read) reads them once
// per writeCountsEvery, not once per write.
func (a *App) mailWritten() {
	if a.countsAt.IsZero() || a.clock.Now().Sub(a.countsAt) >= writeCountsEvery {
		a.countsNow = true
		a.refreshSoon()
		return
	}
	a.countsOwed = true
	a.trailCounts(writeCountsEvery)
}

// tick redraws once a minute, so the sync age stays current, unless the
// window is out of sight (SetOffScreen).
func (a *App) tick() {
	if a.ticking || a.offScreen {
		return
	}
	a.ticking = true
	a.after(time.Minute, func() {
		a.ticking = false
		a.tick()
	})
}

// SetOffScreen tells the App its main window went out of sight (closed to the
// menu bar or minimized) or came back. Out of sight, what only the screen
// shows stops: the minute tick, which would rebuild the pages of a hidden
// window every minute; back, the tick starts again at once. A reader's
// shell nothing shows is the platform's to drop. UI thread.
func (a *App) SetOffScreen(off bool) {
	defer live.Bump() // called from the platform, outside the view's handlers
	if a.offScreen == off {
		return
	}
	a.offScreen = off
	if !off {
		a.tick()
	}
}

// actionToastTime is how long a toast with an action shows unless it says,
// longer than a plain one so the user can reach the action.
const actionToastTime = 8 * time.Second

func (a *App) toast(msg string) { a.toastAs("", msg) }

// toastAs shows msg as a toast of a kind: kit.ToastSuccess, ToastWarning,
// ToastError, or "" for a plain one.
func (a *App) toastAs(kind, msg string) {
	a.toasts = append(a.toasts, ui.Toast{ID: msg, Title: msg, Type: kind})
}

// toastErr shows err in words; a cancellation shows nothing. A reportable
// error offers to report it as a GitHub issue, which the user reads and
// submits in the browser.
func (a *App) toastErr(err error) {
	msg := humanize(err)
	switch {
	case msg == "":
	case reportable(err):
		a.toasts = append(a.toasts, ui.Toast{ID: msg, Title: msg, Type: kit.ToastError,
			Action: i18n.T("error.report"), OnAction: a.report(err)})
	default:
		a.toastAs(kit.ToastError, msg)
	}
}

// report opens a GitHub issue reporting err with the recent log.
func (a *App) report(err error) func() {
	errText := err.Error()
	return func() {
		a.do(func(context.Context) error { return a.plat.OpenURL(issueURL(errText, a.svc.RecentLog())) }, a.toastErr)
	}
}

// reportButton offers, in an error's alert, to report a reportable err.
func (a *App) reportButton(err error, tone kit.Tone) {
	if reportable(err) {
		kit.Button(i18n.T("error.report"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm, Tone: tone}).Style(s.NoShrink(true)).OnClick(a.report(err))
	}
}

// View builds the window: the title bar, then the page's sidebar on the
// window material beside its content. First run shows only the onboarding
// page. It is made anew as the appearance's sizes, the window controls'
// room or the interface language change (theme.Of's sizes and i18n.T's
// strings are read as it is made).
func (a *App) View() {
	c := ui.Current()
	kit.ToastClock(a.clock.Now)
	a.minute = minuteTick() // before the sync status reads it
	type look struct {
		theme, darkTheme, density, lang string
		font, body                      int
		bar                             ui.TitleBar
	}
	live.On(func() look {
		st := a.settings
		return look{st.Theme, st.DarkTheme, st.Density, i18n.Language(), st.FontSize, st.BodyFontSize, c.TitleBar().Get()}
	}, func(look) {
		theme.ApplySettings(a.settings)
		a.view()
	})
	a.watchMenu(c)
	// Toasts asked for since the last change, added on the UI thread.
	ui.Watch(live.Rev, func(uint64, uint64) {
		for _, ts := range a.toasts {
			if ts.Action != "" {
				if ts.Timeout == 0 {
					ts.Timeout = actionToastTime
				}
				if ts.OnAction != nil {
					ts.OnAction = sync.OnceFunc(ts.OnAction)
				}
			}
			c.AddToast(ts)
		}
		for _, id := range a.closeToasts {
			c.CloseToast(id)
		}
		a.toasts, a.closeToasts = nil, nil
	})
}

// addToast shows ts on the next change; its action is valid until deadline.
func (a *App) addToast(ts ui.Toast, deadline time.Time) {
	kit.ToastDeadline(ts.ID, deadline)
	a.toasts = append(a.toasts, ts)
}

func (a *App) view() {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	a.slide = slideWidth(a)
	ui.Shortcut(ui.Cmd, ui.KeyBracketLeft, func() {
		defer live.Bump()
		a.back()
	})
	ui.Shortcut(ui.Cmd, ui.KeyBracketRight, func() {
		defer live.Bump()
		a.forward()
	})
	barH, _ := chromeMetrics(c.TitleBar().Peek().Height, t)
	live.On(func() int {
		switch {
		case !a.loaded:
			return 0
		case a.route.Page == PageOnboarding:
			return 1
		}
		return 2
	}, func(state int) {
		switch state {
		case 0:
			bareBar(barH, true)
			live.Show(func() bool { return a.loadErr != nil }, func() {
				ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(th.Space(3))).Children(func() {
					ui.Text(live.F(func() string { return humanize(a.loadErr) })).Style(s.TextColor(t.Muted))
					kit.Button(i18n.T("common.retry"), kit.ButtonOpts{Variant: kit.Outline}).OnClick(live.H(a.load))
				})
			})
		case 1:
			bareBar(barH, false) // onboarding draws the brand mark in its left column
			ui.Column().Style(s.Grow(1)).Children(func() { a.page().Content() })
		default:
			ui.Shortcut(ui.Cmd, ui.KeyK, func() {
				defer live.Bump()
				a.openPalette()
			})
			a.titleBar(barH)
			if splitChrome() {
				a.contextBar()
			}
			a.body()
			live.Show(func() bool { return a.palette.a != nil }, a.palette.view) // made once first opened
		}
	})
	live.On(func() *onboarding { return a.addAccount }, func(o *onboarding) {
		if o != nil {
			o.sheetView()
		}
	})
	// The dialogs are made as they open, reading what they show then.
	m, r := a.mail, a.mail.reader
	live.Show(func() bool { return a.linkOpen }, a.linkDialog)
	live.Show(func() bool { return a.closeAsk }, a.closeDialog)
	live.Show(func() bool { return m.emptyFolderAsk }, m.emptyFolderDialog)
	live.Show(func() bool { return m.nameDlg.open }, m.nameDialogView)
	live.Show(func() bool { return m.unsubDlg }, m.unsubscribeDialog)
	live.Show(func() bool { return r.egressDlg }, r.egressDialog)
	live.Show(r.unsubAsked, r.unsubscribeDialog)
	r.attachmentConflictDialog()
	a.mcpSendDialog()
	a.cleanupDialog()
	live.Show(func() bool { return a.dateAsk.open }, a.replyDateDialog)
	a.pages[PageSettings].(*settingsPage).importDialog()
	a.pages[PageSettings].(*settingsPage).storage.dialogs()
	kit.ToastHost(i18n.T("toast.close"))
	// A window on a transparent material paints itself opaque under a dialog:
	// the panel's frost covers only what is opaque.
	c.Root().Style(s.Background(live.F(func() s.Color {
		if a.route.Page == PageOnboarding || kit.DialogShown() {
			return t.Window
		}
		return a.windowFill(t)
	})))
}

// slideWidth is how much of the sidebar shows, gliding to 0 as it folds and
// back to its width as it opens, at once while a drag sets the width.
func slideWidth(a *App) func() float32 {
	target := func() float32 {
		if a.sidebarHidden {
			return 0
		}
		return a.sidebarWidth()
	}
	w := ui.NewAnimated(ui.Untrack(live.F(target)), ui.Animation{Duration: theme.MotionBase})
	type goal struct {
		w    float32
		jump bool
	}
	ui.Watch(live.F(func() goal { return goal{target(), !a.sidebarHidden && a.sidebarDragFrom != 0} }), func(g, _ goal) {
		if g.jump {
			w.Jump(g.w)
		} else {
			w.Animate(g.w, ui.Animation{Duration: theme.MotionBase})
		}
	})
	return w.Get
}

// titleKey is what decides the parts of the title bar: they are made anew
// as it changes.
type titleKey struct {
	page                 Page
	crumb                bool
	parent, current      string
	title, sub           string
	contacts, filterTabs bool
}

func (a *App) titleKey() titleKey {
	k := titleKey{page: a.route.Page}
	if b, ok := a.page().(breadcrumber); ok {
		k.parent, k.current, k.crumb = b.Breadcrumb()
	}
	title, sub := a.page().Title()
	k.title = title
	if k.page == PageSettings {
		k.sub = sub
	}
	_, k.contacts = a.page().(*contactsPage)
	k.filterTabs = a.route.Page == PageMail && a.mail.showsFilterTabs()
	return k
}

// titleSub returns the current page's reactive subtitle so count and selection
// changes update in place without rebuilding the title bar or filter tabs.
func (a *App) titleSub() func() string {
	return live.F(func() string {
		_, sub := a.page().Title()
		return sub
	})
}

// titleShrink makes the title give way first when the window is narrow: the
// search field and the actions keep their room until it is all gone.
const titleShrink = 100

// titleBar leaves the window controls their room (c.TitleBar) and drags the
// window: on macOS it is the single-row unified bar; on Windows and Linux it
// delegates to splitTitleBar, paired with contextBar below.
func (a *App) titleBar(h float32) {
	c := ui.Current()
	if splitChrome() {
		a.splitTitleBar(h)
		return
	}
	t, th := theme.Of(), ui.Untrack(c.Theme)
	bar := c.TitleBar().Peek()
	padL := bar.Left + th.Space(3)
	padR := bar.Right + th.Space(2)
	ui.Row().Style(s.Height(h), s.Width(s.Fill), s.Padding(0, padR, 0, padL)).DragWindow().Children(func() {
		// as wide as the sidebar shows, so the title starts over the content
		ui.Row().Style(s.Gap(th.Space(1)), s.MinWidth(func() float32 {
			full := max(0, a.contentLeft(th)-padL)
			w := ui.Untrack(live.F(a.sidebarWidth))
			switch {
			case w <= 0:
				return 0
			case a.slide == nil: // no sidebar motion (a title bar on its own)
				return full
			}
			return full * a.slide() / w
		})).Children(func() {
			a.navButtons()
		})
		live.On(live.F(a.titleKey), func(k titleKey) {
			if k.crumb {
				b := a.page().(breadcrumber)
				a.breadcrumbRow("", k.parent, k.current, b.BreadcrumbUp, th.Space(4))
				return
			}
			if k.page == PageSettings {
				return
			}
			searchable := k.page == PageMail || k.page == PageContacts || k.page == PageWit
			if k.title != "" || searchable { // the search field keeps its place without a title
				// the list's width and the gap to the reader, as the panels below
				ui.Row().Style(s.Align(s.Center), s.Gap(th.Space(2)), s.Width(live.F(func() float32 { return a.listWidth() + th.Space(2) })), s.MinWidth(0), s.Shrink(titleShrink), s.Padding(0, 0, 0, th.Space(4))).Children(func() {
					titleText(k.title, a.titleSub())
					a.mail.titleMenu()
				})
			}
			if searchable {
				a.titleSearch()
			}
			ui.Spacer()
			if k.contacts {
				a.page().(*contactsPage).titleActions()
			}
		})
		// An unread count change replaces the title, not a pressed action.
		live.Show(func() bool { return a.route.Page == PageMail }, a.mail.titleActions)
		a.titleSync()
	})
	_ = t
}

// titleText is a page's title and the muted subtitle after it.
func titleText(title string, sub func() string) {
	t := theme.Of()
	ui.Text(title).Style(s.FontWeight(500), s.SingleLine(true), s.MaxWidth(theme.TitleNameMax), s.Shrink(1))
	live.Show(func() bool { return sub() != "" }, func() {
		kit.Text(sub, t.Text.Xs).Style(s.TextColor(t.Muted), s.SingleLine(true), s.MaxWidth(theme.TitleSubMax), s.Shrink(4))
	})
}

// splitTitleBar is the Windows/Linux global title bar (Fluent 2 A1): the
// clickable Godwit brand menu + sidebar/history navigation at left (flush with
// the sidebar's 20 px left edge), the centered global search field with wide
// drag space on both sides, and clear room for native window controls on the right.
func (a *App) splitTitleBar(h float32) {
	c := ui.Current()
	th := ui.Untrack(c.Theme)
	bar := c.TitleBar().Peek()
	padL := bar.Left + th.Space(5) // align with sidebar content (8 + 12 = 20)
	padR := bar.Right + th.Space(2)
	ui.Row().Style(s.Height(h), s.Width(s.Fill), s.Align(s.Center), s.Padding(0, padR, 0, padL)).DragWindow().Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(th.Space(1)), s.NoShrink(true)).Children(func() {
			a.brandMenu()
			kit.GroupDivider().Style(s.Margin(0, th.Space(1)))
			a.navButtons()
		})
		ui.Spacer().Style(s.MinWidth(th.Space(3)))
		a.titleSearch()
		ui.Spacer().Style(s.MinWidth(th.Space(3)))
	})
}

// brandMenu is the Windows/Linux top-left Godwit mark: clicking it opens the
// compact application menu (Compose, Sync All, Settings, Check for Updates,
// About, Quit) without crowding the title bar with a permanent menu strip.
func (a *App) brandMenu() {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	b := kit.Pressable(kit.PressableOpts{}).Label("Godwit").
		Style(s.Align(s.Center)).Style(s.Gap(th.Space(2))).Style(s.Padding(th.Space(1), th.Space(2), th.Space(1), th.Space(1))).
		Menu(func(m *ui.Menu) {
			m.Item(i18n.T("mail.compose")).Icon(menuIcon("square-pen")).OnClick(func() {
				defer live.Bump()
				a.Compose()
			})
			m.Item(i18n.T("shell.sync.all")).Icon(menuIcon("refresh-cw")).OnClick(func() {
				defer live.Bump()
				a.SyncAll()
			})
			m.Separator()
			m.Item(i18n.T("shell.nav.settings")).Icon(menuIcon("settings")).OnClick(func() {
				defer live.Bump()
				a.OpenSettings()
			})
			if a.plat != nil {
				m.Item(i18n.T("settings.about.updates.check")).Icon(menuIcon("download")).OnClick(func() {
					defer live.Bump()
					a.plat.CheckForUpdates()
				})
			}
			m.Item(i18n.T("settings.about")).Icon(menuIcon("info")).OnClick(func() {
				defer live.Bump()
				a.OpenAbout()
			})
			if a.quit != nil {
				m.Separator()
				m.Item(i18n.T("tray.quit")).OnClick(func() {
					defer live.Bump()
					a.quit()
				})
			}
		})
	b.Children(func() {
		ui.Icon(logo).Style(s.Width(theme.Icon), s.Height(theme.Icon)).Style(s.TextColor(t.Foreground))
		kit.Text("Godwit", t.Text.Xs).Style(s.FontWeight(500)).Style(s.SingleLine(true)).Role(ui.RoleNone)
	})
}

func (a *App) navButtons() {
	ghost := kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeSm}
	label := live.F(func() string {
		if a.sidebarHidden {
			return i18n.T("shell.sidebar.expand")
		}
		return i18n.T("shell.sidebar.collapse")
	})
	toggle := kit.IconButton("panel-left", "", ghost).Label(label).OnClick(live.H(a.ToggleSidebar))
	kit.TooltipLabelled(toggle, ui.Untrack(label))
	kit.IconButton("arrow-left", i18n.T("shell.back"), ghost).Disabled(live.F(func() bool { return len(a.history) == 0 && a.route.Page != PageSettings })).OnClick(live.H(a.back))
	kit.IconButton("arrow-right", i18n.T("shell.forward"), ghost).Disabled(live.F(func() bool { return len(a.ahead) == 0 })).OnClick(live.H(a.forward))
}

func (a *App) breadcrumbRow(prefix, parent, current string, onUp func(), padL float32) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	ui.Row().Style(s.Align(s.Center), s.Gap(th.Space(1)), s.Padding(0, 0, 0, padL)).Children(func() {
		if prefix != "" {
			kit.Text(prefix, t.Text.Sm).Style(s.TextColor(t.Muted), s.SingleLine(true))
			ui.Icon(icons.Get("chevron-right")).Style(s.Width(theme.IconSm), s.Height(theme.IconSm), s.TextColor(t.Muted))
		}
		if onUp != nil {
			up := kit.Pressable(kit.PressableOpts{Bare: true, OnClick: live.H(onUp)}).Label(parent).Group()
			up.Children(func() {
				kit.Text(parent, t.Text.Sm).Style(s.TextColor(t.Muted), s.GroupHover(s.TextColor(t.Foreground)), s.SingleLine(true)).Role(ui.RoleNone)
			})
		} else {
			kit.Text(parent, t.Text.Sm).Style(s.TextColor(t.Muted), s.SingleLine(true))
		}
		ui.Icon(icons.Get("chevron-right")).Style(s.Width(theme.IconSm), s.Height(theme.IconSm), s.TextColor(t.Muted))
		kit.Text(current, t.Text.Sm).Style(s.FontWeight(500), s.SingleLine(true))
	})
}

// contextBar is the Windows/Linux 40 px Mica strip directly under the global
// title bar, aligned across all three columns with the sidebar, list and reader
// panels below so the white cards stay clean without internal header dividers.
func (a *App) contextBar() {
	c := ui.Current()
	th := ui.Untrack(c.Theme)
	gap := th.Space(2)
	ui.Row().Style(s.Height(theme.ContextBarHeight), s.Width(s.Fill), s.Align(s.Center), s.Padding(0, gap, 0, gap)).Children(func() {
		live.Show(func() bool { return a.slide() > 0 }, func() {
			ui.Row().Style(s.Width(func() float32 {
				if a.sidebarHidden {
					return a.slide()
				}
				return a.slide() + gap
			}), s.Height(s.Fill), s.NoShrink(true), s.Overflow(s.Clip), s.Align(s.Center)).Children(func() {
				ui.Row().Style(s.Width(live.F(func() float32 { return a.sidebarWidth() + gap })), s.NoShrink(true), s.Align(s.Center), s.Padding(0, sidebarInset(), 0, th.Space(3)),
					s.X(func() float32 { return a.slide() - ui.Untrack(live.F(a.sidebarWidth)) })).
					Disabled(live.F(func() bool { return a.sidebarHidden })).Children(func() {
					live.On(func() Page { return a.route.Page }, func(page Page) {
						switch page {
						case PageMail, PageContacts, PageWit:
							a.pageSwitch()
						case PageSettings:
							if sp, ok := a.pages[PageSettings].(*settingsPage); ok {
								sp.searchField()
							}
						}
					})
				})
			})
		})
		ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Align(s.Center)).Children(func() {
			live.On(live.F(a.titleKey), func(k titleKey) {
				if k.page == PageSettings {
					switch {
					case k.crumb:
						a.breadcrumbRow(i18n.T("settings.heading"), k.parent, k.current, a.page().(breadcrumber).BreadcrumbUp, th.Space(2))
					case k.sub != "":
						a.breadcrumbRow("", k.title, k.sub, nil, th.Space(2))
					}
					return
				}
				switch {
				case k.page == PageMail:
					ui.Row().Style(s.Align(s.Center), s.Gap(th.Space(2)), s.Width(live.F(func() float32 { return a.listWidth() + th.Space(2) })), s.MinWidth(0), s.Shrink(titleShrink), s.Padding(0, th.Space(2), 0, th.Space(1))).Children(func() {
						titleText(k.title, a.titleSub())
						a.mail.titleMenu()
						ui.Spacer()
						if k.filterTabs {
							a.mail.filterTabs()
						}
					})
					ui.Spacer()
				case k.contacts:
					ui.Row().Style(s.Align(s.Center), s.Gap(th.Space(2)), s.Width(live.F(func() float32 { return a.listWidth() + th.Space(2) })), s.MinWidth(0), s.Shrink(titleShrink), s.Padding(0, th.Space(2), 0, th.Space(1))).Children(func() {
						titleText(k.title, a.titleSub())
					})
					ui.Spacer()
					a.page().(*contactsPage).titleActions()
				case k.title != "":
					ui.Row().Style(s.Align(s.Center), s.Gap(th.Space(2)), s.Padding(0, 0, 0, th.Space(1))).Children(func() {
						titleText(k.title, a.titleSub())
					})
				}
			})
			live.Show(func() bool { return a.route.Page == PageMail }, a.mail.titleActions)
		})
		a.titleSync()
	})
}

// ToggleSidebar folds or expands the left navigation sidebar.
func (a *App) ToggleSidebar() {
	defer live.Bump()
	a.sidebarHidden = !a.sidebarHidden
}

// OpenAbout navigates to Settings › About.
func (a *App) OpenAbout() {
	defer live.Bump()
	a.navigate(Route{Page: PageSettings, Settings: "about"})
}

// titleSearch is the top bar's search field of the mail, contacts and Wit
// pages (and all pages in splitChrome): a small flat input that opens the
// palette (⌘K / Ctrl K) at a click.
func (a *App) titleSearch() {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	w := float32(theme.TitleSearchWidth)
	if splitChrome() {
		w = theme.SplitTitleSearchWidth
	}
	box := kit.InputButton(kit.InputOpts{Size: kit.SizeSm, Flat: true, Tint: true}, live.H(a.openPalette)).Label(i18n.T("mail.search")).
		Style(s.Width(w)).Style(s.MinWidth(0)).Style(s.Gap(th.Space(2)))
	if !splitChrome() {
		box.Style(s.Margin(0, th.Space(3), 0, 0))
	}
	box.Children(func() {
		ui.Icon(icons.Get("search")).Style(s.Width(theme.Icon), s.Height(theme.Icon)).Style(s.TextColor(t.Muted))
		ui.Text(i18n.T("mail.search")).Style(s.TextColor(t.Muted), s.SingleLine(true), s.Grow(1), s.Shrink(1)).Role(ui.RoleNone)
		kit.Kbd("⌘K").Style(s.NoShrink(true))
	})
}

// bareBar is the title bar of a window with no page chrome: it drags the
// window and, when caption is true on Windows, names it.
func bareBar(h float32, caption bool) {
	c := ui.Current()
	ui.Row().Style(s.Height(h), s.Width(s.Fill), s.Padding(0, 0, 0, c.TitleBar().Peek().Left+ui.Untrack(c.Theme).Space(2))).DragWindow().Children(func() {
		if caption {
			winCaption()
		}
	})
}

// winCaption is Windows' app icon and name at the title bar's start.
func winCaption() {
	c := ui.Current()
	if goos != "windows" {
		return
	}
	t, th := theme.Of(), ui.Untrack(c.Theme)
	ui.Row().Style(s.Gap(th.Space(2)), s.Padding(0, th.Space(2), 0, th.Space(1))).Children(func() {
		ui.Icon(logo).Style(s.Width(theme.Icon), s.Height(theme.Icon)).Style(s.TextColor(t.Foreground))
		kit.Text("Godwit", t.Text.Xs).Style(s.SingleLine(true))
	})
}

func (a *App) syncedAgo() string { return i18n.Tf("shell.sync.synced", a.ago(a.syncedAt)) }

// ago is how long before now t was: 刚刚, 5 分钟前, 3 小时前.
func (a *App) ago(t time.Time) string {
	switch d := a.clock.Now().Sub(t); {
	case d < time.Minute:
		return i18n.T("shell.sync.just_now")
	case d < time.Hour:
		return i18n.Plural("shell.sync.minutes_ago", int(d.Minutes()))
	default:
		return i18n.Plural("shell.sync.hours_ago", int(d.Hours()))
	}
}

// body is the page's sidebar, on the window material, beside its content,
// inset from the window's edges; the content draws its own panels. One grip
// rides the sidebar's edge: dragged, it sets the sidebar's width, folding it
// away past its least; with the sidebar folded it sits in the window's left
// inset, and a click, the right arrow or a pull SidebarCollapsePull to the
// right brings the sidebar back.
func (a *App) body() {
	c := ui.Current()
	th := ui.Untrack(c.Theme)
	gap := th.Space(2)
	padL := live.F(func() float32 {
		if a.sidebarHidden {
			return 0 // the edge grip takes the inset
		}
		return gap
	})
	ui.Row().Style(s.Grow(1), s.Align(s.Stretch), s.PaddingBottom(gap), s.PaddingRight(gap), s.PaddingLeft(padL)).Children(func() {
		sidebar := func() {
			live.Show(func() bool { return a.slide() > 0 }, func() {
				// Keep the sidebar's layout at its full width while it slides out of the clipped pane.
				// Include gap on the right so sidebarScroll reaches the content panel's border;
				// sidebarInset keeps every sidebar item clear of both the gap and the scroll bar.
				top := live.F(func() float32 {
					if a.route.Page == PageMail || a.route.Page == PageWit || a.route.Page == PageContacts || splitChrome() {
						return 0 // the page switch (or splitChrome's context bar) sits right above
					}
					return th.Space(3)
				})
				ui.Column().Style(s.Width(live.F(func() float32 { return a.sidebarWidth() + gap })), s.Height(s.Fill), s.NoShrink(true), s.PaddingTop(top), s.PaddingBottom(th.Space(3)), s.PaddingLeft(th.Space(3)), s.Gap(th.Space(0.5)),
					s.X(func() float32 { return a.slide() - ui.Untrack(live.F(a.sidebarWidth)) })).Disabled(live.F(func() bool { return a.sidebarHidden })).
					Children(func() {
						ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Gap(th.Space(0.5))).Children(func() {
							live.On(func() Page { return a.route.Page }, func(Page) { a.page().Sidebar() })
						})
						ui.Column().Style(s.Gap(th.Space(0.5)), s.Padding(th.Space(2), sidebarInset(), 0, 0)).Children(func() { a.sidebarFoot() })
					})
			})
		}
		content := func() {
			panel := ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill))
			kit.ToastAnchor(panel)
			panel.Children(func() {
				live.On(func() Page { return a.route.Page }, func(Page) { a.page().Content() })
			})
		}
		resized := false // the drag moved the sidebar's edge, not only reopened it
		grip := kit.ResizerOpts{Gap: th.Space(1), Over: true, Label: i18n.T("shell.resize"),
			OnClick: func() {
				if a.sidebarHidden {
					a.sidebarHidden = false
					live.Bump()
				}
			},
			OnMove: func(d float32) {
				defer live.Bump()
				if a.sidebarHidden {
					if a.sidebarPull = max(0, a.sidebarPull+d); a.sidebarPull >= theme.SidebarCollapsePull {
						a.sidebarHidden, a.sidebarPull = false, 0
					}
					return
				}
				width := a.sidebarWidth()
				resized = true
				a.sidebarW = width + d
				a.collapsePull(width, true)
				a.sidebarW = min(max(a.sidebarW, theme.SidebarMinWidth), theme.SidebarMaxWidth)
			},
			OnEnd: func() {
				defer live.Bump()
				if a.sidebarHidden {
					a.sidebarPull = 0
					return
				}
				a.collapsePull(0, false)
				if resized {
					resized = false
					a.saveWidths()
				}
			},
		}
		grip.OnStep = func(d float32) {
			if a.sidebarHidden { // folded, the right arrow brings it back
				if d > 0 {
					a.sidebarHidden = false
					live.Bump()
				}
				return
			}
			grip.OnMove(d)
			grip.OnEnd()
		}
		kit.Resizer(func() float32 { return a.slide() + gap }, grip, sidebar, content)
	})
}

// collapsePull folds the sidebar away when a drag goes on past its least
// width by SidebarCollapsePull, back at the width the drag started from
// (before is the width this move started with); dragging false ends the drag.
func (a *App) collapsePull(before float32, dragging bool) {
	if !dragging {
		a.sidebarPull, a.sidebarDragFrom = 0, 0
		return
	}
	if a.sidebarDragFrom == 0 {
		a.sidebarDragFrom = before
	}
	// Past the least width the sidebar stays at it while the pull grows; a
	// move back right takes the pull back first.
	if a.sidebarPull > 0 || a.sidebarW < theme.SidebarMinWidth {
		if pull := a.sidebarPull + theme.SidebarMinWidth - a.sidebarW; pull >= 0 {
			a.sidebarPull, a.sidebarW = pull, theme.SidebarMinWidth
		} else {
			a.sidebarPull, a.sidebarW = 0, theme.SidebarMinWidth-pull
		}
	}
	if a.sidebarPull >= theme.SidebarCollapsePull {
		a.sidebarHidden = true
		a.sidebarW, a.sidebarPull, a.sidebarDragFrom = a.sidebarDragFrom, 0, 0
	}
}

// contentLeft is where the content's panels start, from the window's left edge.
// th is the window's theme, read where the binding using it is made.
func (a *App) contentLeft(th *ui.Theme) float32 {
	return th.Space(2) + a.sidebarWidth() + th.Space(2)
}

// panelRadius is the corner radius of the content's panels (kit.Panel).
func panelRadius() float32 {
	c := ui.Current()
	_, r := chromeMetrics(c.TitleBar().Peek().Height, theme.Of())
	return r
}

// pageSwitch is the Mail / Contacts / Wit switch at the top of their sidebars.
func (a *App) pageSwitch() ui.Element {
	routes := []Route{{Page: PageMail, View: core.View{Unified: "inbox"}}, {Page: PageContacts}, {Page: PageWit}}
	index := func() int { return slices.IndexFunc(routes, func(r Route) bool { return r.Page == a.route.Page }) }
	sel := ui.NewSignal(ui.Untrack(live.F(index)))
	ui.Watch(live.F(index), func(i, _ int) { sel.Set(i) })
	return kit.Tabs(sel, kit.TabsOpts{}, []kit.TabItem{
		{Icon: "mail", Label: i18n.T("shell.nav.mail")},
		{Icon: "contacts", Label: i18n.T("shell.nav.contacts")},
		{Icon: "sparkles", Label: i18n.T("shell.nav.wit")},
	}).OnChange(func() { defer live.Bump(); a.navigate(routes[sel.Peek()]) })
}

// sidebarInset is the sidebar's right inset, including the gap to the content
// panel. The sidebar itself reaches the content panel's edge so sidebarScroll's
// scroll bar runs flush along the panel's border, clear of the items and counts.
func sidebarInset() float32 {
	th := ui.Untrack(ui.Current().Theme)
	return th.Space(3) + th.Space(2)
}

// sidebarRows refreshes like live.Page, except while a row is pressed.
func sidebarRows(rows func(press func(bool))) {
	var generation uint64
	sidebarRowsOn(func() uint64 {
		generation++
		return generation
	}, rows)
}

// sidebarRowsOn refreshes like live.PageOn, except while a row is pressed.
func sidebarRowsOn(key func() uint64, rows func(press func(bool))) {
	// Rebuilding a pressed row discards the click. Keep this sidebar until
	// release, including a release outside the row or a drag taking over.
	// OnPress(false) precedes OnClick, so catch up after the event.
	c := ui.Current()
	var held bool
	var last uint64
	hasLast := false
	released := ui.NewSignal(uint64(0))
	press := func(down bool) {
		held = down
		if !held {
			c.Post(func() { released.Set(released.Peek() + 1) })
		}
	}
	live.PageOn(func() uint64 {
		if held {
			released.Get() // only a deferred rebuild needs to observe the release
			if hasLast {
				return last
			}
		}
		last = key()
		hasLast = true
		return last
	}, func(uint64) { rows(press) })
}

// sidebarScroll scrolls a page's sidebar list (sidebarInset). The sidebar is
// made anew as what it shows changes (a new mail's count, a Bump), which keeps
// the list where it was scrolled to; another page's sidebar starts at its top.
func (a *App) sidebarScroll(children func()) {
	c := ui.Current()
	a.sideScroll.Track(ui.ScrollView().Style(s.Grow(1), s.MinHeight(0)), a.route.Page).Children(func() {
		ui.Column().Style(s.Gap(ui.Untrack(c.Theme).Space(0.5)), s.Padding(0, sidebarInset(), 0, 0)).Children(children)
	})
}

// sidebarFoot is pinned under the page's sidebar: the update card, and a single
// row holding Settings on the left and the sync status on the right (plus Kit
// above in dev builds); in settings, a hairline-separated back row in the same
// spot returns directly to the page settings was opened from.
func (a *App) sidebarFoot() {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	a.updateCard()
	live.On(func() bool { return a.route.Page == PageSettings }, func(settings bool) {
		if settings {
			live.On(a.leaveSettings, func(r Route) {
				name := i18n.T("shell.nav.mail")
				switch r.Page {
				case PageWit:
					name = i18n.T("shell.nav.wit")
				case PageContacts:
					name = i18n.T("shell.nav.contacts")
				}
				ui.Column().Style(s.Width(s.Fill), s.Padding(th.Space(2), 0, 0, 0), s.BorderColor(t.Border), s.BorderWidth(theme.Hairline, 0, 0, 0)).Children(func() {
					b := kit.SidebarItem(kit.SidebarItemOpts{Small: true, OnClick: func() { defer live.Bump(); a.navigate(r) }}).
						Style(s.Width(s.Fill), s.Gap(th.Space(2)))
					b.Children(func() {
						kit.SidebarIcon(b, "arrow-left", false)
						kit.Text(i18n.Tf("shell.nav.back_to", name), t.Text.Sm).Style(s.SingleLine(true))
					})
				})
			})
			return
		}
		if a.dev {
			b := kit.SidebarItem(kit.SidebarItemOpts{OnClick: func() { defer live.Bump(); a.navigate(Route{Page: PageKit}) }}).Style(s.Gap(th.Space(2.5)))
			b.Children(func() {
				kit.SidebarIcon(b, "component", false)
				ui.Text("Kit")
			})
		}
		// Settings must outlive a change to the status beside it.
		key := a.syncKey
		placement := ui.Placement{Side: ui.SideTop, Align: s.Start, Offset: theme.PopupOffset}
		live.On(key, func(string) {
			hs := a.syncHealths()
			if a.hasSyncAlert(hs) {
				card := a.syncAlertCard(hs)
				kit.PopoverAt(card, live.Sig(&a.syncOpen), placement, func() { a.syncMenu(hs) })
			}
		})
		foot := ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(th.Space(1)))
		foot.Children(func() {
			b := kit.SidebarItem(kit.SidebarItemOpts{Small: true, OnClick: func() { defer live.Bump(); a.navigate(Route{Page: PageSettings}) }}).
				Style(s.Gap(th.Space(2)), s.NoShrink(true))
			b.Children(func() {
				kit.SidebarIcon(b, "sliders-horizontal", false)
				kit.Text(i18n.T("shell.nav.settings"), t.Text.Sm).Style(s.SingleLine(true))
			})
			live.On(key, func(string) {
				hs := a.syncHealths()
				hasAlert := a.hasSyncAlert(hs)
				a.syncStatus(hs, hasAlert)
				if len(hs) > 0 && !hasAlert {
					kit.PopoverAt(foot, live.Sig(&a.syncOpen), placement, func() { a.syncMenu(hs) })
				}
			})
		})
	})
}

// syncKey sums up what the sync status shows, excluding progress snapshots so
// they never remount the popover. Call it in a binding: it follows the syncs
// (syncTopic) and the window's minute (a.minute), so "synced 5 minutes ago"
// moves on.
func (a *App) syncKey() string {
	a.syncTopic.Get()
	if a.minute != nil {
		a.minute.Get()
	}
	return fmt.Sprint(a.syncHealths(), a.syncBatch != nil, a.syncedAgo(), a.sidebarHidden, a.route.Page == PageSettings)
}

// syncChanged follows a sync starting, or ending as it was going: the
// sync status shows it (syncTopic), and outside Settings, whose pages
// show each account's sync, nothing else does, so no Page is made anew.
// A failure, or the end of one, changes the accounts' badges: Bump.
func (a *App) syncChanged() {
	a.syncTopic.Bump()
	if a.route.Page != PageSettings {
		live.Unchanged()
	}
}

// minuteTick is a signal that moves on every minute while the component
// making it lasts, waking only what reads it. While the window is hidden
// it stops, and it moves on as the window shows again.
func minuteTick() *ui.Signal[int] {
	c := ui.Current()
	n := ui.NewSignal(0)
	hidden := c.WindowHidden()
	var cancel func()
	var tick func()
	tick = func() {
		cancel = nil
		if hidden.Peek() {
			return // shown again, it ticks (below)
		}
		n.Set(n.Peek() + 1)
		cancel = c.After(time.Minute, tick)
	}
	cancel = c.After(time.Minute, tick)
	ui.Watch(hidden.Get, func(h, _ bool) {
		if !h && cancel == nil {
			n.Set(n.Peek() + 1)
			cancel = c.After(time.Minute, tick)
		}
	})
	ui.OnCleanup(func() {
		if cancel != nil {
			cancel()
		}
	})
	return n
}

// updateCard offers the newer version the update feed has, above Settings:
// 重启以更新 when it installed itself, else 有新版本. Either opens the
// updater's window (the Store's page), which relaunches or installs.
func (a *App) updateCard() {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	type update struct {
		version  string
		installs bool
	}
	live.On(func() update { return update{a.latest, a.latestInstalls} }, func(u update) {
		if u.version == "" {
			return
		}
		title := i18n.T("shell.update.available")
		if u.installs {
			title = i18n.T("shell.update.relaunch")
		}
		ver := "v" + u.version
		// In the dark, Background is darker than the window material: a step
		// lighter and a stronger edge, as a shadow would not show.
		b := kit.Pressable(kit.PressableOpts{Bare: true, OnClick: a.plat.CheckForUpdates}).Label(title+" "+ver).Group().
			Style(s.Padding(th.Space(2.5), th.Space(3)), s.Gap(th.Space(2)), s.Margin(0, 0, th.Space(1.5), 0), s.Radius(t.Radius.Xl), s.BorderWidth(theme.Hairline),
				s.BorderColor(s.LightDark(theme.Light().Border, theme.Dark().Input)), s.Background(s.LightDark(theme.Light().Background, theme.Dark().HoverTint)))
		kit.Elevate(b, theme.ShadowSm)
		b.Children(func() {
			ui.Icon(logo).Style(s.Width(theme.IconXl), s.Height(theme.IconXl), s.TextColor(t.Foreground)).Role(ui.RoleNone)
			ui.Column().Style(s.Grow(1), s.Shrink(1), s.MinWidth(0)).Children(func() {
				ui.Text(title).Style(s.FontWeight(500), s.SingleLine(true)).Role(ui.RoleNone)
				kit.Text(ver, t.Text.Xs).Style(s.TextColor(t.Muted)).Role(ui.RoleNone)
			})
			ui.Icon(icons.Get("arrow-right")).Style(s.Width(theme.Icon), s.Height(theme.Icon), s.TextColor(t.Muted), s.GroupHover(s.TextColor(t.Foreground)))
		})
	})
}

// leaveSettings is where settings' way back goes: the last page before
// settings in the history, else the inbox.
func (a *App) leaveSettings() Route {
	for i := len(a.history) - 1; i >= 0; i-- {
		if r := a.history[i]; r.Page == PageMail || r.Page == PageWit || r.Page == PageContacts {
			return r
		}
	}
	return Route{Page: PageMail, View: core.View{Unified: "inbox"}}
}

// sidebarWidth is the page sidebars' width: as dragged, else as saved, else
// the default. Every page's sidebar takes it, so a drag on one moves them all.
func (a *App) sidebarWidth() float32 {
	if a.sidebarW != 0 {
		return a.sidebarW
	}
	return float32(cmp.Or(a.settings.SidebarWidth, theme.SidebarWidth))
}

// listWidth is the mail list's width: as dragged, else as saved, else the default.
func (a *App) listWidth() float32 {
	if a.listW != 0 {
		return a.listW
	}
	return float32(cmp.Or(a.settings.ListWidth, theme.ListWidth))
}

// sidebarSaveDelay is how long a drag rests before its width is saved.
const sidebarSaveDelay = 400 * time.Millisecond

// saveWidths saves the dragged widths (the sidebars', the mail list's) once
// the drag rests, not every frame.
func (a *App) saveWidths() {
	if a.sidebarSave != nil {
		a.sidebarSave()
	}
	a.sidebarSave = a.after(sidebarSaveDelay, func() {
		a.sidebarSave = nil
		st := a.settings
		round := func(w float32, saved int) int {
			if w == 0 {
				return saved // not dragged yet
			}
			return int(math.Round(float64(w)))
		}
		st.SidebarWidth, st.ListWidth = round(a.sidebarW, st.SidebarWidth), round(a.listW, st.ListWidth)
		if st.SidebarWidth != a.settings.SidebarWidth || st.ListWidth != a.settings.ListWidth {
			a.changeSettings(st)
		}
	})
}

// closeDialog asks, when a draft could not be saved before closing, whether
// to close anyway and lose its last edits.
func (a *App) closeDialog() {
	kit.Dialog(live.Sig(&a.closeAsk), i18n.T("close.unsaved.title"), kit.DialogOpts{Size: kit.DialogSm, Alert: true, Desc: humanize(a.closeErr), Close: i18n.T("common.close")}, nil, func() {
		kit.Button(i18n.T("close.unsaved.back"), kit.ButtonOpts{Variant: kit.Outline}).OnClick(func() {
			defer live.Bump()
			a.closeAsk = false
			a.QuitCancelled()
		})
		kit.Button(i18n.T("close.unsaved.quit"), kit.ButtonOpts{Variant: kit.Ghost, Tone: kit.ToneDanger}).OnClick(func() {
			defer live.Bump()
			a.closeAsk = false
			a.closeAnyway()
		})
	})
}

// QuitCancelled tells the backend the user kept the interface open at a
// quit's prompt, so a quit the tray's 退出并停止收信 began does not stop it
// later (CancelTrayQuit). UI thread.
func (a *App) QuitCancelled() {
	defer live.Bump() // called from the platform, outside the view's handlers
	a.do(func(ctx context.Context) error { return a.svc.CancelTrayQuit(ctx) }, nil)
}
