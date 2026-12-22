package app

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/internal/live"
)

// noteDedupe is how long a taken click hides the same one given again.
const noteDedupe = 5 * time.Second

// NotificationClicked shows the window with what a notification was about:
// its message, the account's inbox for a gathered one, or the confirmation
// of godwit mcp's send requests (mcp_send:<id>). Only the newest
// click navigates, and only if the route has not changed meanwhile; a click
// before the first load waits for it. A click taken already is dropped: the
// backend and the interface may both be given it.
func (a *App) NotificationClicked(id string) {
	a.openNotification(id, false)
}

func (a *App) openNotification(id string, suppressAutoSummary bool) {
	defer live.Bump()                                      // called from the platform, outside the view's handlers
	if num, ok := strings.CutPrefix(id, "mcp_send:"); ok { // its card shows over the page, which stays
		a.plat.ShowWindow()
		if req, err := strconv.ParseInt(num, 10, 64); err == nil {
			if a.mcpSend.notified == nil {
				a.mcpSend.notified = map[int64]bool{}
			}
			a.mcpSend.notified[req] = true // the user came from its notification
		}
		a.loadMCPSends()
		return
	}
	if list, ok := core.ParseOpenTarget(id, core.OpenCleanupPrefix); ok { // its window shows over the page, which stays
		a.openCleanup(list)
		return
	}
	// One click may reach both processes, within moments; the same
	// notification opened again later is the user's.
	if at, ok := a.noteSeen[id]; ok && a.clock.Now().Sub(at) < noteDedupe {
		return
	}
	a.plat.ShowWindow()
	if !a.loaded {
		a.noteFirst = id
		return
	}
	if a.noteSeen == nil {
		a.noteSeen = map[string]time.Time{}
	}
	now := a.clock.Now()
	maps.DeleteFunc(a.noteSeen, func(_ string, at time.Time) bool { return now.Sub(at) >= noteDedupe })
	a.noteSeen[id] = now
	look := a.noteRoute
	var r Route
	var ok bool
	a.note.Run(a, func(ctx context.Context) (err error) {
		r, ok, err = look(ctx, id)
		return err
	}, a.here(func(err error) {
		switch {
		case err != nil:
			a.toastErr(err)
		case ok:
			if a.settings.ThreadView {
				r.MessageID = 0 // the whole thread, as the list opens it
			}
			if suppressAutoSummary && r != a.route {
				a.mail.reader.suppressSummary = [2]int64{r.ThreadID, r.MessageID}
			}
			a.navigate(r)
		}
	}))
}

// notificationRoute is where the notification id leads (MessageID set for a
// message); false for an id of no known kind or an account without an inbox.
func (a *App) notificationRoute(ctx context.Context, id string) (Route, bool, error) {
	kind, num, _ := strings.Cut(id, ":")
	n, err := strconv.ParseInt(num, 10, 64)
	if err != nil {
		return Route{}, false, nil
	}
	switch kind {
	case "message":
		m, err := a.svc.GetMessageText(ctx, n) // no inline image is downloaded for a route
		if err != nil {
			return Route{}, false, err
		}
		return Route{Page: PageMail, View: core.View{FolderID: m.FolderID}, ThreadID: m.ThreadID, MessageID: m.ID}, true, nil
	case strings.TrimSuffix(cleanupNote, ":"): // a held batch: the cleanup record
		return Route{Page: PageSettings, Settings: "cleanup"}, true, nil
	case "account":
		fs, err := a.svc.ListFolders(ctx, n)
		if err != nil {
			return Route{}, false, err
		}
		if i := slices.IndexFunc(fs, func(f core.Folder) bool { return f.Role == "inbox" }); i >= 0 {
			return Route{Page: PageMail, View: core.View{FolderID: fs[i].ID}}, true, nil
		}
	}
	return Route{}, false, nil
}

// showUnread updates the app icon according to its setting; the tray's
// count is the backend's (ADR 0038).
func (a *App) showUnread(inbox int) {
	if !a.settings.UnreadOnAppIcon {
		inbox = 0
	}
	if inbox != a.appUnread {
		a.appUnread = inbox
		a.plat.SetAppUnread(inbox)
	}
}

// What Open opens besides a notification's subject: the main window, or a
// new compose window.
const OpenWindow, OpenCompose = "window", "compose"

// Open shows what a launch (godwit --open, or a mailto: or godwit: link the
// system hands Godwit), the backend's tray or a program (core.OpenDraft,
// OpenMessage) asks for: OpenWindow, OpenCompose, a draft (draft:<id>) in
// its compose window, a mailto: or godwit: link (openTarget), or else a
// notification id such as message:<id> (NotificationClicked).
func (a *App) Open(what string) {
	defer live.Bump() // called from the platform, outside the view's handlers
	_, draft := core.ParseOpenTarget(what, core.OpenDraftPrefix)
	link := draft || IsOpenURL(what)
	switch {
	case what == OpenWindow:
		a.plat.ShowWindow()
	case !a.loaded && (what == OpenCompose || link): // no account to write from yet: after the first load, as a click waits
		a.plat.ShowWindow()
		a.noteFirst = what
	case what == OpenCompose:
		a.Compose()
	case link:
		a.openTarget(what)
	default:
		a.NotificationClicked(what)
	}
}

// Compose starts a new draft in a compose window, as the sidebar's button does.
func (a *App) Compose() {
	defer live.Bump()
	a.mail.compose()
}

// syncNow syncs the account now. Until it returns the account is busy
// (syncBusy), so the click shows at once, before the backend takes the
// account's lock and says SyncStarted, and a second click queues no second sync.
func (a *App) syncNow(id int64) {
	if a.syncAsked[id] {
		return
	}
	a.syncAsked[id] = true
	a.do(func(ctx context.Context) error { return a.svc.SyncNow(ctx, id) }, func(err error) {
		delete(a.syncAsked, id)
		a.toastErr(err)
	})
}

// syncBusy reports whether a sync of the account runs or is asked for: any
// the backend started, this window's own, or a Sync All's. The worker waiting
// to retry is not one: a click then syncs at once.
func (a *App) syncBusy(id int64) bool {
	return a.syncing[id] || a.syncAsked[id] || a.batchPending(id)
}

// SyncAll syncs every account now. The status shows syncing until the last one
// returns; a click while that batch is in flight starts nothing more.
func (a *App) SyncAll() {
	defer live.Bump() // called from the platform, outside the view's handlers
	if a.syncBatch != nil || len(a.accounts) == 0 {
		return
	}
	b := &syncBatch{pending: make(map[int64]bool, len(a.accounts)), failed: map[int64]bool{}}
	for _, acc := range a.accounts {
		b.pending[acc.ID] = true
	}
	a.syncBatch = b
	a.tick()
	for _, acc := range a.accounts {
		id := acc.ID
		a.do(func(ctx context.Context) error { return a.svc.SyncNow(ctx, id) }, func(err error) { a.onBatchDone(id, err) })
	}
}

// onBatchDone records one account's SyncNow returning. One no longer pending
// was removed meanwhile, so its error is not shown; nor is a cancelled one's, as
// removing the account cancels it.
func (a *App) onBatchDone(id int64, err error) {
	if !a.batchPending(id) {
		return
	}
	delete(a.syncBatch.pending, id)
	if err != nil && !errors.Is(err, context.Canceled) {
		a.syncBatch.failed[id] = true
		a.toastErr(err)
	}
	a.finishBatch()
}

// finishBatch ends the Sync All once no account is pending, setting the last
// sync time when none failed.
func (a *App) finishBatch() {
	if a.syncBatch == nil || len(a.syncBatch.pending) > 0 {
		return
	}
	if len(a.syncBatch.failed) == 0 {
		a.syncedAt = a.clock.Now()
	}
	a.syncBatch = nil
	a.tick()
}

// batchPending reports whether the Sync All in flight still waits on the account.
func (a *App) batchPending(id int64) bool { return a.syncBatch != nil && a.syncBatch.pending[id] }

// TrayIconShown reports whether the backend's tray shows Godwit's icon: the
// setting asks for it, but the system may have no tray. Asked as the window
// closes, on the UI thread: bounded, the setting standing in when it cannot.
func (a *App) TrayIconShown() bool {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if shown, err := a.svc.TrayShown(ctx); err == nil {
		return shown
	}
	return a.settings.ShowTrayIcon
}

// QuitsToMenuBar reports whether st asks ⌘Q to keep Godwit in the menu bar
// (QuitToMenuBar) and the menu bar can hold it: macOS, with the tray icon
// showing (the way back: a user who hid it did not ask to lose the app) and
// 后台收信 going on after the window closes. The app menu says so.
func QuitsToMenuBar(st core.Settings) bool { return st.QuitToMenuBar && menuBarHolds(st) }

// StartsHidden reports whether, on the named system, st asks an interface
// the system opened at login to keep its window closed (StartHidden, with
// LaunchAtLogin) and the menu bar can hold Godwit meanwhile (menuBarHoldsOn):
// the tray icon is the way to the window. The settings offer it only then.
func StartsHidden(system string, st core.Settings) bool {
	return st.StartHidden && st.LaunchAtLogin && menuBarHoldsOn(system, st)
}

// menuBarHolds reports whether the menu bar can keep Godwit under st, which
// is when 按 ⌘Q 保留在菜单栏 is offered: see QuitsToMenuBar.
func menuBarHolds(st core.Settings) bool { return menuBarHoldsOn(goos, st) }

// menuBarHoldsOn is menuBarHolds on the named system.
func menuBarHoldsOn(system string, st core.Settings) bool {
	return system == "darwin" && st.ShowTrayIcon && st.BackgroundReceive != core.BackgroundReceiveStopOnClose
}

// QuitToMenuBar reports whether ⌘Q and the app menu's Quit hide Godwit to
// the menu bar rather than quit: QuitsToMenuBar, with the tray icon really
// showing and the backend keeping on as the window closes (KeepInBackground,
// which an enabled rule can turn on under 关窗后停止). Asked as the key is
// pressed, on the UI thread: bounded, a backend that does not answer taken at
// the settings' word.
func (a *App) QuitToMenuBar() bool {
	return QuitsToMenuBar(a.settings) && a.TrayIconShown() && a.KeepInBackground()
}

// KeepInBackground reports whether the backend keeps receiving once the
// window closes: 后台收信 is past 关窗后停止, or an enabled rule runs in the
// background.
func (a *App) KeepInBackground() bool {
	if a.settings.BackgroundReceive != core.BackgroundReceiveStopOnClose {
		return true
	}
	// Asked as the window closes, on the UI thread: bounded, and a backend
	// that cannot say keeps the window's work rather than stopping a rule.
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	on, err := a.svc.RulesInBackground(ctx)
	return on || err != nil
}
