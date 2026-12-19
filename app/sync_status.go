package app

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/auth"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// syncFail is an account's failing sync: the latest error, its kind (core/conn's
// FailureKind: dns, connect, timeout, tls, auth, protocol, proxy_*), and when the failures began.
type syncFail struct {
	err, kind string
	since     time.Time
}

// syncGiveUp is how long a failure that may clear by itself is retried
// before the status turns red and asks the user to look.
const syncGiveUp = 30 * time.Minute

// syncLevel orders accounts in the sync status: its row names the worst.
type syncLevel int

const (
	syncOK       syncLevel = iota
	syncBusy               // syncing now
	syncRetrying           // failing, retried on its own (amber)
	syncAction             // needs the user (red)
)

// syncHealth is what the sync status says of one account.
type syncHealth struct {
	acc     core.Account
	level   syncLevel
	status  string // 自动重试中, 需要重新登录…
	reason  string // what happened, in plain words
	err     string // the raw error, on hover over the reason
	actions []syncButton
}

type syncButton struct {
	label    string
	primary  bool
	disabled bool // a sync is running: another would only wait behind it
	do       func()
}

func (a *App) syncHealth(acc core.Account) syncHealth {
	h := syncHealth{acc: acc}
	f, failed := a.syncErr[acc.ID]
	h.err = f.err
	id, host := acc.ID, acc.Receiving.Host
	retry := syncButton{label: i18n.T("shell.sync.retry"), disabled: a.syncBusy(id), do: func() { a.syncNow(id) }}
	servers := syncButton{label: i18n.T("shell.sync.servers"), do: func() { a.navigate(Route{Page: PageSettings, Settings: accountRoute(id)}) }}
	switch {
	case acc.Status == "reauth_required" || failed && f.kind == "auth":
		h.level, h.actions = syncAction, []syncButton{a.signInButton(acc)}
		secret := secretName(accountProvider(a, acc))
		switch {
		case oauthRefused(acc):
			h.status, h.reason = i18n.T("settings.account.detail.auth_rejected"), i18n.T("shell.sync.refused.reason")
			if canSwitchGraph(acc, accountProvider(a, acc)) { // signing in again may not help; Graph may
				p := a.pages[PageSettings].(*settingsPage)
				h.actions = append(h.actions, syncButton{label: i18n.T("settings.account.graph.switch"), disabled: p.toGraph[id] || p.reauth[id],
					do: func() { p.switchToGraph(acc, false) }})
			}
		case acc.AuthType == "oauth":
			h.status, h.reason = i18n.T("shell.sync.reauth"), i18n.T("shell.sync.reauth.reason")
		case acc.StatusDetail == "credentials_missing":
			h.status, h.reason = i18n.Tf("shell.sync.missing", secret), i18n.Tf("shell.sync.missing.reason", secret)
		default:
			h.status, h.reason = i18n.Tf("shell.sync.rejected", secret), i18n.Tf("shell.sync.rejected.reason", secret)
		}
	case acc.Status != "ok": // the keychain is unavailable
		h.level, h.status, h.reason, h.actions = syncAction, i18n.T("shell.sync.keychain"), i18n.T("shell.sync.keychain.reason"), []syncButton{retry}
	case failed && f.kind == "tls": // a bad certificate does not fix itself
		h.level, h.status = syncAction, i18n.T("shell.sync.tls")
		h.reason, h.actions = i18n.Tf("shell.sync.tls.reason", host), []syncButton{retry, servers}
	case failed && a.clock.Now().Sub(f.since) >= syncGiveUp:
		h.level, h.status = syncAction, i18n.T("shell.sync.failed")
		h.reason, h.actions = i18n.Tf("shell.sync.stuck.reason", a.ago(f.since), failCause(f.kind, host)), []syncButton{retry, servers}
	case failed:
		h.level, h.status = syncRetrying, i18n.T("shell.sync.retrying")
		h.reason, h.actions = i18n.Tf("shell.sync.retrying.reason", failCause(f.kind, host)), []syncButton{retry}
	case a.syncBusy(id):
		h.level, h.status = syncBusy, i18n.T("shell.sync.syncing")
	default:
		if at, ok := a.syncedAtBy[id]; ok {
			h.status = i18n.Tf("shell.sync.synced", a.ago(at))
		}
	}
	return h
}

// oauthRefused reports that the receiving server refused a token the provider
// had just issued: the sign-in has not expired, and signing in again may not
// help. A sending-only refusal (a missing send consent) is fixed by signing in again,
// and so is Graph's, which refuses a grant without Mail.ReadWrite.
func oauthRefused(acc core.Account) bool {
	return acc.AuthType == "oauth" && acc.Status == "reauth_required" && acc.StatusDetail == "auth_rejected" && !acc.SendRefused &&
		acc.Receiving.Protocol != auth.Graph
}

// failCause says what a failure of kind was: 连不上 imap.example.com…
func failCause(kind, host string) string {
	switch kind {
	case "dns", "connect", "timeout", "proxy_unreachable", "proxy_refused", "proxy_auth":
		return i18n.Tf("shell.sync.cause."+kind, host)
	}
	return i18n.Tf("shell.sync.cause.other", host)
}

// signInButton signs in again in the browser (OAuth), or opens the account's
// password dialog.
func (a *App) signInButton(acc core.Account) syncButton {
	p := a.pages[PageSettings].(*settingsPage)
	if acc.AuthType == "oauth" {
		return syncButton{label: i18n.T("onboarding.relogin"), primary: true, disabled: p.reauth[acc.ID] || p.toGraph[acc.ID], do: func() { p.reauthorize(acc) }}
	}
	return syncButton{label: i18n.Tf("settings.account.login.update", secretName(accountProvider(a, acc))), primary: true, do: func() {
		a.navigate(Route{Page: PageSettings, Settings: accountRoute(acc.ID)})
		p.openDialog("password", acc) // after navigate, whose refresh closes dialogs
	}}
}

// syncHealths is every account's health, the worst first.
func (a *App) syncHealths() []syncHealth {
	hs := make([]syncHealth, len(a.accounts))
	for i, acc := range a.accounts {
		hs[i] = a.syncHealth(acc)
	}
	slices.SortStableFunc(hs, func(x, y syncHealth) int { return cmp.Compare(y.level, x.level) })
	return hs
}

// syncDot is the dot for a level; ok is false when it has none.
func syncDot(l syncLevel) (s kit.Status, ok bool) {
	switch l {
	case syncAction:
		return kit.Error, true
	case syncRetrying:
		return kit.Attention, true
	case syncOK:
		return kit.OK, true
	}
	return 0, false
}

func (a *App) hasSyncAlert(hs []syncHealth) bool {
	return len(hs) > 0 && a.syncBatch == nil && (hs[0].level == syncAction || hs[0].level == syncRetrying)
}

// syncAlertCard renders a full-width status card directly above the Settings
// row when one or more accounts are retrying or need user action, giving the
// full reason and account name room to read without truncating beside Settings.
func (a *App) syncAlertCard(hs []syncHealth) ui.Element {
	c := ui.Current()
	w := hs[0]
	t, th := theme.Of(), ui.Untrack(c.Theme)
	tone, fg, dot := kit.ToneWarning, t.WarningText, kit.Attention
	if w.level == syncAction {
		tone, fg, dot = kit.ToneDanger, t.DangerText, kit.Error
	}
	title, sub := w.status, accountName(w.acc)
	if w.level == syncAction {
		errCount := 0
		for _, h := range hs {
			if h.level == syncAction {
				errCount++
			}
		}
		if errCount > 1 {
			title = i18n.Tf("shell.sync.multi_error", errCount)
			sub = i18n.Tf("shell.sync.multi_accounts", accountName(w.acc), errCount)
		}
	}
	label := i18n.Tf("shell.sync.account", sub, title)
	card := kit.Block(kit.Pressable(kit.PressableOpts{Bare: true, OnClick: func() { defer live.Bump(); a.syncOpen = !a.syncOpen }}), tone).
		Style(style.Radius(t.Radius.Xl)).Style(style.Width(style.Fill)).Style(style.Padding(th.Space(2), th.Space(2.5))).Style(style.Gap(th.Space(2))).Style(style.Margin(0, 0, th.Space(1.5), 0)).
		Style(style.Align(style.Center)).Expanded(live.F(func() bool { return a.syncOpen })).Label(label).Group()
	card.Children(func() {
		kit.StatusDot(dot).Style(style.AlignSelf(style.Start)).Style(style.Margin(th.Space(1.5), 0, 0, 0))
		ui.Column().Style(style.Grow(1), style.Shrink(1), style.MinWidth(0), style.Gap(th.Space(0.5))).Children(func() {
			kit.Text(title, t.Text.Xs).Style(style.FontWeight(500)).Style(style.TextColor(fg)).Style(style.SingleLine(true)).Role(ui.RoleNone)
			kit.Text(sub, t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.SingleLine(true)).Role(ui.RoleNone)
		})
		ui.Icon(icons.Get("chevron-right")).Style(style.Width(theme.IconSm), style.Height(theme.IconSm)).Style(style.TextColor(fg.Alpha(0.75)), style.GroupHover(style.TextColor(fg)), style.NoShrink(true))
	})
	return card
}

// syncStatus sits on the right end of the sidebar's footer row beside Settings:
// syncing or how long ago the last sync finished, or a quiet trigger when
// syncAlertCard shows above it.
func (a *App) syncStatus(hs []syncHealth, hasAlert bool) (ui.Element, bool) {
	c := ui.Current()
	if len(hs) == 0 {
		return ui.Element{}, false
	}
	t, th := theme.Of(), ui.Untrack(c.Theme)
	w := hs[0]
	text := ""
	dotLevel := w.level
	showDot := true
	switch {
	case hasAlert:
		text, showDot = i18n.T("shell.sync.title"), false
	case a.syncBatch != nil: // a Sync All shows syncing until its last account returns
		text, dotLevel = i18n.T("shell.sync.syncing"), syncBusy
	case w.level == syncBusy:
		text = w.status
	case a.syncedAt.IsZero():
		if w.level != syncAction && w.level != syncRetrying {
			return ui.Element{}, false
		}
		text = i18n.T("shell.sync.title") // a trouble before any sync: its dot says which
	default:
		text = a.syncedAgo()
	}
	// Keep the chip and its popover mounted as snapshots arrive. Only the
	// message count needs to fit beside Settings; folder details live in the menu.
	caption := func(accessible bool) string {
		if dotLevel != syncBusy && !hasAlert {
			return text
		}
		messages, reporting := 0, false
		for _, h := range hs {
			if p, ok := a.syncProgress[h.acc.ID]; ok {
				messages += p.Messages
				reporting = true
			}
		}
		if !reporting || messages == 0 {
			return text
		}
		if accessible {
			return i18n.Tf("shell.sync.downloaded", messages)
		}
		return fmt.Sprintf("↓ %d", messages)
	}
	chip := kit.SidebarItem(kit.SidebarItemOpts{Small: true, OnClick: func() { defer live.Bump(); a.syncOpen = !a.syncOpen }}).
		Style(style.Padding(0, th.Space(1.5))).Style(style.Gap(th.Space(1.5))).Style(style.TextColor(t.Muted)).Expanded(live.F(func() bool { return a.syncOpen })).Label(live.F(func() string { return caption(true) })).Style(style.Shrink(1)).Style(style.MinWidth(0))
	chip.Children(func() {
		if showDot {
			if s, ok := syncDot(dotLevel); ok {
				kit.StatusDot(s)
			}
		}
		kit.Text(live.F(func() string { return caption(false) }), t.Text.Xs).Style(style.SingleLine(true)).Style(style.Shrink(1))
		ui.Icon(icons.Get("chevron-down")).Style(style.Width(theme.IconXs), style.Height(theme.IconXs)).Style(style.NoShrink(true))
	})
	return chip, true
}

// titleSync is the sync chip at the title bar's end while the sidebar, whose
// foot holds it, is folded: a failing account stays in sight, its menu below.
func (a *App) titleSync() {
	tick := minuteTick()
	live.On(func() string {
		if !a.sidebarHidden || a.route.Page == PageSettings {
			return "" // the sidebar's foot shows it
		}
		return a.syncKey(tick)
	}, func(key string) {
		if key == "" {
			return
		}
		hs := a.syncHealths()
		if chip, ok := a.syncStatus(hs, false); ok {
			kit.PopoverAt(chip, live.Sig(&a.syncOpen), kit.Below(style.End), func() { a.syncMenu(hs) })
		}
	})
}

// syncMenu lists each account: its state, why, and what to do about it.
func (a *App) syncMenu(hs []syncHealth) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	small := t.Text.Xs
	xs := t.Text.Xs
	indent := float32(theme.MarkSm) + th.Space(2) // under the account name, past its icon
	act := func(f func()) func() { return func() { defer live.Bump(); a.syncOpen = false; f() } }
	// No taller than the window below the title bar: the popover's offset and padding, and the window's bottom inset.
	size, bar := c.Size(), c.TitleBar()
	maxH := func() float32 {
		return size.Get().Height - bar.Get().Height - theme.PopupOffset - 2*th.Space(3) - th.Space(2)
	}
	ui.Column().Style(style.Width(theme.SyncMenuWidth), style.MaxHeight(maxH), style.Gap(th.Space(3))).Children(func() {
		ui.Row().Style(style.NoShrink(true), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(th.Space(2))).Children(func() {
			kit.Text(i18n.T("shell.sync.title"), small).Style(style.FontWeight(500)).Style(style.NoShrink(true))
			kit.Button(i18n.T("shell.sync.all"), kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeSm, Icon: "refresh-cw"}).
				Style(style.FontSize(xs)).Style(style.Height(th.Space(6))).Style(style.PaddingX(th.Space(2))).Style(style.NoShrink(true)).OnClick(act(a.SyncAll))
		})
		// Out into the popover's right padding, so the bar runs there rather than over the statuses.
		ui.ScrollView().Style(style.Shrink(1), style.Margin(0, -th.Space(3), 0, 0)).Children(func() {
			ui.Column().Style(style.Padding(0, th.Space(3), 0, 0), style.Gap(th.Space(3))).Children(func() { a.syncAccounts(hs, indent, act) })
		})
	})
}

// syncAccounts is syncMenu's scrolling list: each account under a separator.
func (a *App) syncAccounts(hs []syncHealth, indent float32, act func(func()) func()) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	small, xs := t.Text.Xs, t.Text.Xs
	for _, h := range hs {
		kit.Separator(false)
		ui.Column().Key(h.acc.ID).Style(style.Gap(th.Space(1))).Children(func() {
			ui.Row().Style(style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(th.Space(2))).Children(func() {
				ui.Row().Style(style.Align(style.Center), style.Gap(th.Space(2)), style.Shrink(1)).Children(func() {
					ui.Box().Style(style.Width(theme.MarkSm), style.Height(theme.MarkSm)).Style(style.NoShrink(true)).Children(func() {
						a.accountIcon(h.acc, theme.MarkSm)
					})
					kit.Text(accountName(h.acc), small).Style(style.FontWeight(500)).Style(style.SingleLine(true)).Style(style.Shrink(1))
				})
				ui.Row().Style(style.Align(style.Center), style.Gap(th.Space(1.5)), style.NoShrink(true)).Children(func() {
					if s, ok := syncDot(h.level); ok {
						kit.StatusDot(s)
					}
					color := t.Foreground
					switch h.level {
					case syncAction:
						color = t.DangerText
					case syncRetrying:
						color = t.WarningText
					}
					kit.Text(h.status, xs).Style(style.TextColor(color)).Style(style.SingleLine(true))
				})
			})
			type snapshot struct {
				progress events.Progress
				present  bool
			}
			live.On(func() snapshot {
				p, ok := a.syncProgress[h.acc.ID]
				return snapshot{p, ok}
			}, func(s snapshot) {
				if s.present {
					syncProgressDetails(s.progress, indent)
				}
			})
			if h.reason != "" {
				r := kit.Text(h.reason, xs).Style(style.TextColor(t.Muted)).Style(style.Padding(0, 0, 0, indent))
				if h.err != "" {
					kit.Tooltip(r, h.err)
				}
			}
			if len(h.actions) > 0 {
				ui.Row().Style(style.Gap(th.Space(2)), style.Padding(th.Space(1), 0, 0, indent)).Children(func() {
					for _, b := range h.actions {
						o := kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm, Disabled: b.disabled}
						if b.primary {
							o.Variant = kit.Default
						}
						kit.Button(b.label, o).Style(style.FontSize(xs)).OnClick(act(b.do))
					}
				})
			}
		})
	}
}

func syncProgressDetails(p events.Progress, indent float32) {
	t, th := theme.Of(), ui.Untrack(ui.Current().Theme)
	ui.Column().Style(style.Padding(0, 0, 0, indent), style.Gap(th.Space(1))).Children(func() {
		if p.Folder != "" {
			folder := kit.Text(p.Folder, t.Text.Xs).Style(style.SingleLine(true))
			kit.Tooltip(folder, p.Folder)
		}
		count := i18n.Tf("shell.sync.downloaded", p.Messages)
		if p.Bytes > 0 {
			count += " · " + formatBytes(p.Bytes)
		}
		if p.Messages > 0 {
			kit.Text(count, t.Text.Xs).Style(style.TextColor(t.Muted))
		}
		elapsed := p.Elapsed.Truncate(time.Second).String()
		if p.Elapsed > 0 && p.Messages > 0 {
			rate := fmt.Sprintf("%.1f", float64(p.Messages)/p.Elapsed.Seconds())
			elapsed += " · " + i18n.Tf("shell.sync.rate", rate)
		}
		kit.Text(elapsed, t.Text.Xs).Style(style.TextColor(t.Muted))
		if p.FoldersTotal > 0 {
			current := min(p.FoldersDone+1, p.FoldersTotal)
			folders := i18n.Tf("shell.sync.folders", current, p.FoldersTotal)
			kit.Text(folders, t.Text.Xs).Style(style.TextColor(t.Muted))
			kit.Progress(float32(p.FoldersDone), float32(p.FoldersTotal), folders)
		}
	})
}

// accountMark is the account's provider mark or custom icon, with a badge on its corner
// while its sync needs the user (red) or is retrying (amber), as the top
// bar's status says.
func (a *App) accountMark(acc core.Account) {
	level := a.syncHealth(acc).level
	badgedMark(func() { a.accountIcon(acc, theme.MarkSm) }, level == syncAction, level == syncRetrying)
}

// badgedMark is a small mark with a badge on its corner: red for action,
// else amber for retrying.
func badgedMark(mark func(), action, retrying bool) {
	t := theme.Of()
	ui.Box().Style(style.Width(theme.MarkSm), style.Height(theme.MarkSm)).Style(style.NoShrink(true)).Children(func() {
		mark()
		color, label := t.Danger, "settings.dot.action"
		switch {
		case action:
		case retrying:
			color, label = t.Attention, "settings.dot.retrying"
		default:
			return
		}
		at := float32(theme.MarkSm - theme.StatusBadge + theme.StatusBadgeRing) // over the corner by the ring
		ui.Box().Style(style.Position(style.Absolute), style.Left(at), style.Top(at), style.Radius(t.Radius.Full), style.Background(color), style.BorderWidth(theme.StatusBadgeRing), style.BorderColor(t.Background)).Style(style.Width(theme.StatusBadge), style.Height(theme.StatusBadge)).
			Label(i18n.T(label))
	})
}

// accountImage is the decoded image of an account whose Icon is image:<n>,
// nil while it loads or when it does not decode. One per account: an upload
// gets a new key, which replaces the last one.
func (a *App) accountImage(acc core.Account) ui.ImageSource {
	if e, ok := a.customIcons[acc.ID]; ok && e.key == acc.Icon {
		return e.img
	}
	if a.customIcons == nil {
		a.customIcons = map[int64]accountImage{}
	}
	a.customIcons[acc.ID] = accountImage{key: acc.Icon}
	var img ui.ImageSource
	a.do(func(ctx context.Context) error {
		icon, err := a.svc.AccountIcon(ctx, acc.ID)
		if err == nil {
			img = decodeIcon(icon.ContentType, icon.Data)
		}
		return err
	}, func(error) {
		if e := a.customIcons[acc.ID]; e.key == acc.Icon {
			a.customIcons[acc.ID] = accountImage{key: acc.Icon, img: img}
		}
	})
	return nil
}

type accountImage struct {
	key string // the account's Icon
	img ui.ImageSource
}

// decodeIcon is an icon image of type ct, nil when it does not decode.
func decodeIcon(ct string, data []byte) ui.ImageSource {
	if ct == "image/svg+xml" {
		if svg, err := ui.ParseSVG(data); err == nil {
			return svg
		}
		return nil
	}
	if bmp, err := kit.DecodeBitmap(data, kit.AvatarMaxSide); err == nil { // an upload may be any size
		return bmp
	}
	return nil
}

// accountIcon is an account's icon: its uploaded image, the label icon or
// provider logo it chose, or else its own provider's mark (a local
// archive's, an archive box).
func (a *App) accountIcon(acc core.Account, size float32) {
	if strings.HasPrefix(acc.Icon, "image:") {
		if img := a.accountImage(acc); img != nil {
			markTile(img, size)
			return
		}
	}
	if id, ok := strings.CutPrefix(acc.Icon, "brand:"); ok {
		if b := icons.Brand(id); b != nil {
			markTile(b, size)
			return
		}
	}
	if name, ok := strings.CutPrefix(acc.Icon, "label:"); ok && slices.Contains(core.LabelIcons, name) {
		t := theme.Of()
		iconSize := size * 0.8
		if size <= theme.MarkSm {
			iconSize = size
		}
		ui.Box().Style(style.Width(size), style.Height(size)).Style(style.NoShrink(true), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
			ui.Icon(icons.Get("label-"+name)).Style(style.Width(iconSize), style.Height(iconSize)).Style(style.TextColor(t.Foreground))
		})
		return
	}
	if isArchive(acc) { // a local archive has no mail provider: an archive box
		iconMark("archive", size)
		return
	}
	mark(accountProvider(a, acc), size)
}

// accountName is how the sidebar names an account.
func accountName(acc core.Account) string { return cmp.Or(acc.Alias, accountAddr(acc)) }

// accountAddr is the account's address; a local archive's name, its
// address being a placeholder.
func accountAddr(acc core.Account) string {
	if isArchive(acc) {
		return cmp.Or(acc.Name, acc.Email)
	}
	return acc.Email
}
