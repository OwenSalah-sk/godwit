package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// cleanupAsk is Godwit's confirm window of a cleanup list (ADR 0071): the
// list an AI tool over MCP or a program over its cap made, which core asks
// the interface to show (core.OpenCleanupPrefix). Only its 删除 deletes:
// the mail checked, for good at once, with UndoPurgeWindow to undo it.
type cleanupAsk struct {
	open     bool
	list     core.CleanupList
	checked  map[int64]bool
	note     string // why the list cannot be confirmed (expired, confirmed, empty), shown in its place
	busy     bool   // 删除 runs
	protOpen bool   // the protected mail shows
	notified map[int64]bool
}

// cleanupNote prefixes the ID of a held batch's notification, which opens
// the cleanup record (a list's, core.OpenCleanupPrefix, opens its window).
const cleanupNote = "cleanups:"

// openCleanup shows cleanup list id in the confirm window and brings the
// window to the front; the first time, a notification without mail content
// says a list waits (the MCP host may show no card, ADR 0071).
func (a *App) openCleanup(id int64) {
	s := &a.cleanup
	a.plat.ShowWindow()
	if s.open && s.list.ID == id {
		return
	}
	var l core.CleanupList
	a.do(func(ctx context.Context) (err error) { l, err = a.svc.GetCleanupList(ctx, id); return err }, func(err error) {
		if err != nil {
			a.toastErr(err)
			return
		}
		a.showCleanup(l)
		if s.notified == nil {
			s.notified = map[int64]bool{}
		}
		if s.notified[id] {
			return
		}
		s.notified[id] = true
		n := Notification{ID: core.OpenTarget(core.OpenCleanupPrefix, id), Title: "Godwit", Body: i18n.T("cleanup.notify.ask")}
		plat, logf := a.plat, a.logf
		a.do(func(context.Context) error {
			if plat.NotificationsSupported() {
				if err := plat.Notify(n); err != nil {
					logf("notify: cleanup list: %v", err)
				}
			}
			return nil
		}, nil)
	})
}

// showCleanup shows l, checked as core says, or why it cannot be confirmed.
func (a *App) showCleanup(l core.CleanupList) {
	s := &a.cleanup
	s.list, s.checked, s.protOpen, s.open = l, map[int64]bool{}, false, true
	for _, g := range l.Groups {
		for _, it := range g.Items {
			s.checked[it.ID] = it.Checked
		}
	}
	s.note = cleanupNoteOf(l, a.clock.Now().After(l.Expires))
}

// cleanupNoteOf says why l cannot be confirmed; "" when it can.
func cleanupNoteOf(l core.CleanupList, expired bool) string {
	switch {
	case l.BatchID != 0:
		return i18n.T("cleanup.confirmed")
	case expired:
		return i18n.T("cleanup.expired")
	case len(l.Groups) == 0:
		return i18n.T("cleanup.empty")
	}
	return ""
}

// cleanupDialog is the confirm window, made as a list opens.
func (a *App) cleanupDialog() {
	s := &a.cleanup
	live.On(func() int64 {
		if !s.open {
			return 0
		}
		return s.list.ID
	}, func(id int64) {
		if id != 0 {
			a.cleanupView()
		}
	})
}

func cleanupDesc(source string) string {
	switch source {
	case core.CleanupWit:
		return i18n.T("cleanup.desc.wit")
	case core.CleanupFull:
		return i18n.T("cleanup.desc.full")
	}
	return i18n.T("cleanup.desc.mcp")
}

// cleanupView is the list: the AI's reason marked as its words, the
// accounts, the groups by sender with the protected mail by reason, and
// 删除 with what it does next to it.
func (a *App) cleanupView() {
	c := ui.Current()
	s := &a.cleanup
	t, th := theme.Of(), ui.Untrack(c.Theme)
	kit.Dialog(live.Sig(&s.open), i18n.T("cleanup.title"), kit.DialogOpts{Desc: cleanupDesc(s.list.Source), Close: i18n.T("common.close")}, func() {
		live.Dynamic(func() {
			if s.note != "" {
				kit.Text(s.note, t.Text.Sm)
				if s.list.BatchID != 0 {
					kit.Button(i18n.T("cleanup.view_record"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm}).OnClick(func() {
						defer live.Bump()
						s.open = false
						a.navigate(Route{Page: PageSettings, Settings: "cleanup"})
					})
				}
				return
			}
			ui.Column().Style(style.Width(style.Fill), style.Gap(th.Space(3))).Children(func() {
				if s.list.Reason != "" {
					aiReason(s.list.Reason)
				}
				if accs := a.cleanupAccounts(s.list); accs != "" {
					ui.Row().Style(style.Gap(th.Space(3)), style.Align(style.Baseline)).Children(func() {
						kit.Text(i18n.T("cleanup.accounts"), t.Text.Xs).Style(style.TextColor(t.Muted), style.NoShrink(true))
						kit.Text(accs, t.Text.Sm)
					})
				}
				cleanupGroups(s.list, s.checked, &s.protOpen)
			})
		})
	}, func() {
		live.Dynamic(func() {
			n := 0
			for _, on := range s.checked {
				if on {
					n++
				}
			}
			if s.note == "" {
				kit.Text(i18n.T("cleanup.irreversible"), t.Text.Xs).Style(style.TextColor(t.Muted), style.Grow(1), style.Shrink(1))
			}
			kit.Button(i18n.T("common.cancel"), kit.ButtonOpts{Variant: kit.Outline}).OnClick(func() {
				defer live.Bump()
				s.open = false
			})
			if s.note == "" {
				kit.Button(i18n.Tf("cleanup.delete_n", i18n.Plural("mail.message_count", n)), kit.ButtonOpts{Variant: kit.Ghost, Tone: kit.ToneDanger}).
					Disabled(n == 0 || s.busy).OnClick(func() {
					defer live.Bump()
					a.confirmCleanup()
				})
			}
		})
	})
}

// aiReason is the AI's reason for a cleanup, marked as its words.
func aiReason(reason string) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	ui.Row().Style(style.Gap(th.Space(3)), style.Align(style.Baseline)).Children(func() {
		kit.Text(i18n.T("cleanup.reason"), t.Text.Xs).Style(style.TextColor(t.Muted), style.NoShrink(true))
		ui.Text(reason).Style(style.FontSize(t.Text.Sm), style.Shrink(1)).Selectable() // the model's words, as plain text
	})
}

// cleanupAccounts are the addresses of the accounts l's mail is in.
func (a *App) cleanupAccounts(l core.CleanupList) string {
	ids := map[int64]bool{}
	for _, g := range l.Groups {
		for _, it := range g.Items {
			ids[it.AccountID] = true
		}
	}
	var out []string
	for _, acc := range a.accounts {
		if !ids[acc.ID] {
			continue
		}
		s := accountAddr(acc)
		if q, ok := a.quotas[acc.ID]; ok && len(ids) == 1 { // how full it is, as the design shows
			s += " · " + quotaText(q.Used, q.Limit)
		}
		out = append(out, s)
	}
	return strings.Join(out, ", ")
}

// cleanupGroups are l's groups: 建议删除 and 可能还有用 a row per sender, then
// 受保护的邮件 a row per reason, folded until opened. A checkbox of a row or
// a group's header checks all its mail.
func cleanupGroups(l core.CleanupList, checked map[int64]bool, protOpen *bool) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	allOn := func(gs []core.CleanupGroup) bool {
		for _, g := range gs {
			for _, it := range g.Items {
				if !checked[it.ID] {
					return false
				}
			}
		}
		return true
	}
	set := func(gs []core.CleanupGroup, on bool) {
		for _, g := range gs {
			for _, it := range g.Items {
				checked[it.ID] = on
			}
		}
	}
	check := func(gs []core.CleanupGroup, label string) {
		on := allOn(gs)
		kit.Checkbox(live.Sig(&on), "").Style(style.NoShrink(true)).Label(label).OnChange(func() {
			live.Sync()
			defer live.Bump()
			set(gs, on)
		})
	}
	for _, kind := range []string{"suggested", "maybe", "protected"} {
		var gs []core.CleanupGroup
		var n int
		var bytes int64
		for _, g := range l.Groups {
			if g.Kind == kind {
				gs, n, bytes = append(gs, g), n+g.Messages, bytes+g.Bytes
			}
		}
		if len(gs) == 0 {
			continue
		}
		title := i18n.T("cleanup.group." + kind)
		sum := i18n.Plural("mail.message_count", n) + " · " + formatBytes(bytes)
		if kind != "protected" {
			sum = i18n.Plural("cleanup.senders", len(gs)) + " · " + sum
		}
		ui.Column().Style(style.Width(style.Fill), style.Gap(th.Space(1.5))).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Gap(th.Space(2)), style.Align(style.Center)).Children(func() {
				check(gs, title)
				kit.Text(title, t.Text.Sm).Style(style.FontWeight(500), style.Grow(1), style.Shrink(1))
				kit.Text(sum, t.Text.Xs).Style(style.TextColor(t.Muted), style.NoShrink(true))
				if kind == "protected" {
					icon := "chevron-right"
					if *protOpen {
						icon = "chevron-down"
					}
					kit.IconButton(icon, title, kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeSm}).OnClick(func() {
						defer live.Bump()
						*protOpen = !*protOpen
					})
				}
			})
			if kind == "protected" {
				kit.Text(i18n.T("cleanup.group.protected.note"), t.Text.Xs).Style(style.TextColor(t.Muted), style.PaddingX(th.Space(6)))
				if !*protOpen {
					return
				}
			}
			for _, g := range gs {
				label, desc := cmp.Or(g.Name, g.Sender), i18n.Plural("mail.message_count", g.Messages)+" · "+formatBytes(g.Bytes)
				if kind == "protected" {
					label = i18n.T("cleanup.protect." + g.Protected)
				} else if g.Name != "" {
					desc += " · " + g.Sender
				}
				on := allOn([]core.CleanupGroup{g})
				row := ui.Row().Style(style.Width(style.Fill), style.Gap(th.Space(2)), style.Padding(th.Space(2), th.Space(3)), style.Radius(t.Radius.Lg), style.Align(style.Center))
				if on {
					row.Style(style.Background(t.Hover))
				} else {
					row.Style(style.BorderWidth(theme.Hairline), style.BorderColor(t.Border))
				}
				row.Children(func() {
					check([]core.CleanupGroup{g}, label)
					rowText(label, desc)
				})
			}
		})
	}
}

// confirmCleanup deletes the mail checked, then offers to undo it while it can.
func (a *App) confirmCleanup() {
	s := &a.cleanup
	if s.busy {
		return
	}
	var ids []int64
	for _, id := range slices.Sorted(maps.Keys(s.checked)) {
		if s.checked[id] {
			ids = append(ids, id)
		}
	}
	id := s.list.ID
	s.busy = true
	start := a.clock.Now() // the undo window starts after this, on this clock
	var r core.DeleteReceipt
	a.do(func(ctx context.Context) (err error) { r, err = a.svc.ConfirmCleanup(ctx, id, ids); return err }, func(err error) {
		s.busy = false
		if err != nil {
			a.toastErr(err)
			if errors.Is(err, core.ErrCleanupExpired) {
				s.note = i18n.T("cleanup.expired")
			}
			return
		}
		s.open = false
		a.mailWritten()
		if r.Messages == 0 {
			return
		}
		title := i18n.Tf("cleanup.done", i18n.Plural("mail.message_count", r.Messages), formatBytes(r.Bytes))
		end := start.Add(core.UndoPurgeWindow)
		left := end.Sub(a.clock.Now())
		if left <= 0 {
			a.toast(title)
			return
		}
		batch := r.BatchID
		a.addToast(ui.Toast{ID: fmt.Sprintf("cleanup-%d", batch), Title: title,
			Action: i18n.T("compose.undo"), OnAction: func() { defer live.Bump(); a.undoCleanup(batch, nil, nil) }, Timeout: left}, end)
	})
}

// undoCleanup takes back batch, or its messages ids (none: all), saying
// what came back and what could not; then done.
func (a *App) undoCleanup(batch int64, ids []int64, done func()) {
	var u core.UndoReceipt
	a.do(func(ctx context.Context) (err error) { u, err = a.svc.UndoCleanup(ctx, batch, ids); return err }, func(err error) {
		if err != nil {
			a.toastErr(err)
			return
		}
		a.mailWritten()
		var parts []string
		if u.Restored > 0 || u.Gone+u.Changed == 0 {
			parts = append(parts, i18n.Tf("cleanup.undone", i18n.Plural("mail.message_count", u.Restored)))
		}
		if u.Gone > 0 {
			parts = append(parts, i18n.Tf("cleanup.undo.gone", i18n.Plural("mail.message_count", u.Gone)))
		}
		if u.Changed > 0 {
			parts = append(parts, i18n.Tf("cleanup.undo.changed", i18n.Plural("mail.message_count", u.Changed)))
		}
		kind := ""
		if u.Gone+u.Changed > 0 {
			kind = kit.ToastWarning
		}
		a.toastAs(kind, strings.Join(parts, " · "))
		if done != nil {
			done()
		}
	})
}
