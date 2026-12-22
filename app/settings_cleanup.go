package app

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	gomail "github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// The cleanup record (清理记录, ADR 0071) is a page of 空间占用 ("cleanup"):
// what AI and programs deleted or tidied, newest first, a batch at a time,
// with undo and 立即释放. 空间占用 shows what waits to be deleted (待删除),
// which still counts on the server, and how AI may delete.

// cleanupState is a batch's state on the record: held (待删除), deleted
// (已最终删除), done (a tidy-up, 已整理) or undone.
func cleanupState(b core.CleanupBatch) string {
	switch {
	case b.Held > 0:
		return "held"
	case b.Action != core.CleanupDelete && b.Undone < b.Messages:
		return "done"
	case b.Action == core.CleanupDelete && b.Deleted > 0:
		return "deleted"
	}
	return "undone"
}

// readCleanup reads the cleanup record, with the messages of the batches
// that hold mail (the 待删除 rows need their accounts) and of those open.
func (v *storageView) readCleanup() {
	a := v.a
	open := maps.Clone(v.opened)
	var bs []core.CleanupBatch
	recs := map[int64]core.CleanupBatch{}
	a.query(func(ctx context.Context) (err error) {
		if bs, err = a.svc.CleanupBatches(ctx); err != nil {
			return err
		}
		for _, b := range bs {
			if b.Held == 0 && !open[b.ID] {
				continue
			}
			r, err := a.svc.CleanupRecord(ctx, b.ID)
			if errors.Is(err, core.ErrCleanupNotFound) { // gone meanwhile
				continue
			}
			if err != nil {
				return err
			}
			recs[b.ID] = r
		}
		return nil
	}, func(err error) {
		if err != nil {
			a.toastErr(err)
			return
		}
		v.batches, v.records, v.cleanupRead = bs, recs, true
	})
}

// heldMail is the mail waiting to be deleted for good, of an account or all.
type heldMail struct {
	n       int
	bytes   int64
	batches []int64
	dues    []time.Time
	accs    map[int64]bool
}

// held is the mail of account acc (0: every account) waiting to be deleted.
func (v *storageView) held(acc int64) heldMail {
	h := heldMail{accs: map[int64]bool{}}
	for _, b := range v.batches {
		r, ok := v.records[b.ID]
		if !ok {
			continue
		}
		in := false
		for _, it := range r.Items {
			if it.State == "held" && (acc == 0 || it.AccountID == acc) {
				h.n, h.bytes, in = h.n+1, h.bytes+it.Bytes, true
				h.accs[it.AccountID] = true
			}
		}
		if in {
			h.batches, h.dues = append(h.batches, b.ID), append(h.dues, b.Due)
		}
	}
	return h
}

// dueText is when h's mail is freed: its dates, earliest first.
func (v *storageView) dueText(h heldMail) string {
	now := v.a.clock.Now()
	var days []string
	for _, d := range slices.SortedFunc(slices.Values(h.dues), time.Time.Compare) {
		if s := i18n.FormatDate(d, now); !slices.Contains(days, s) {
			days = append(days, s)
		}
	}
	return strings.Join(days, ", ")
}

// heldRow is 待删除 on 空间占用: its size, how many, when they are freed and
// that the quota counts them until then; 查看 opens the record, 立即释放…
// deletes them for good now, once asked.
func (v *storageView) heldRow(h heldMail, all bool) {
	desc := i18n.Tf("settings.storage.held.desc", i18n.Plural("mail.message_count", h.n), v.dueText(h))
	if all {
		var addrs []string
		for _, acc := range v.a.accounts {
			if h.accs[acc.ID] {
				addrs = append(addrs, accountAddr(acc))
			}
		}
		desc = i18n.Tf("settings.storage.held.desc.accounts", strings.Join(addrs, ", "), i18n.Plural("mail.message_count", h.n), v.dueText(h))
	}
	settingRow(i18n.Tf("settings.storage.held.title", formatBytes(h.bytes)), desc, func() ui.Element {
		c := ui.Current()
		ui.Row().Style(style.Gap(ui.Untrack(c.Theme).Space(2)), style.NoShrink(true)).Children(func() {
			rowButton(i18n.T("settings.storage.held.view"), kit.Outline, false).OnClick(func() {
				defer live.Bump()
				v.a.navigate(Route{Page: PageSettings, Settings: "cleanup"})
			})
			v.releaseButton(h.batches, h.n, h.bytes)
		})
		return ui.Element{}
	})
}

// releaseButton is 立即释放…: it asks before batches' n held messages of
// bytes are deleted for good.
func (v *storageView) releaseButton(batches []int64, n int, bytes int64) {
	kit.Button(i18n.T("settings.cleanup.release"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm, Tone: kit.ToneDanger}).OnClick(func() {
		defer live.Bump()
		v.release = cleanupRelease{ask: true, batches: batches, n: n, bytes: bytes}
	})
}

// cleanupRelease is 立即释放's question.
type cleanupRelease struct {
	ask     bool
	batches []int64
	n       int
	bytes   int64
}

// undoPick is 选择邮件撤销…: a batch's messages to check and undo.
type undoPick struct {
	open    bool
	batch   core.CleanupBatch
	checked map[int64]bool
}

// dialogs are 立即释放's question and 选择邮件撤销's list, over the window.
func (v *storageView) dialogs() {
	live.Show(func() bool { return v.release.ask }, func() {
		r := v.release
		kit.Dialog(live.Sig(&v.release.ask), i18n.Tf("settings.cleanup.release.title", formatBytes(r.bytes)),
			kit.DialogOpts{Size: kit.DialogSm, Alert: true, Desc: i18n.Tf("settings.cleanup.release.desc", i18n.Plural("mail.message_count", r.n)), Close: i18n.T("common.close")}, nil, func() {
				kit.Button(i18n.T("common.cancel"), kit.ButtonOpts{Variant: kit.Outline}).OnClick(func() {
					defer live.Bump()
					v.release.ask = false
				})
				kit.Button(i18n.T("settings.cleanup.release.ok"), kit.ButtonOpts{Variant: kit.Ghost, Tone: kit.ToneDanger}).OnClick(func() {
					defer live.Bump()
					v.release.ask = false
					v.finalize(r.batches)
				})
			})
	})
	live.Show(func() bool { return v.pick.open }, v.pickDialog)
}

// finalize deletes the held mail of batches for good now (FinalizeDelete).
func (v *storageView) finalize(batches []int64) {
	a := v.a
	a.do(func(ctx context.Context) error {
		for _, id := range batches {
			if err := a.svc.FinalizeDelete(ctx, id); err != nil {
				return err
			}
		}
		return nil
	}, func(err error) {
		if err != nil {
			a.toastErr(err)
			return
		}
		a.toast(i18n.T("settings.cleanup.released"))
	})
}

// pickDialog lists the batch's messages that can still be undone, to check
// and undo.
func (v *storageView) pickDialog() {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	b := v.pick.batch
	kit.Dialog(live.Sig(&v.pick.open), strings.TrimRight(i18n.T("settings.cleanup.undo_some"), "…."), kit.DialogOpts{Close: i18n.T("common.close")}, func() {
		live.Dynamic(func() {
			ui.Column().Style(style.Width(style.Fill), style.Gap(th.Space(1))).Children(func() {
				for _, it := range b.Items {
					if it.State != "held" && it.State != "done" {
						continue
					}
					on := v.pick.checked[it.MessageID]
					subject := cmp.Or(it.Subject, i18n.T("mail.no_subject"))
					ui.Row().Style(style.Width(style.Fill), style.Gap(th.Space(2)), style.Padding(th.Space(1.5), 0), style.Align(style.Center)).Children(func() {
						kit.Checkbox(live.Sig(&on), "").Style(style.NoShrink(true)).Label(subject).OnChange(func() {
							live.Sync()
							defer live.Bump()
							v.pick.checked[it.MessageID] = on
						})
						rowText(subject, displayName(it.From)+" · "+i18n.FullDate(it.Date))
						kit.Text(formatBytes(it.Bytes), t.Text.Xs).Style(style.TextColor(t.Muted), style.NoShrink(true))
					})
				}
			})
		})
	}, func() {
		live.Dynamic(func() {
			var ids []int64
			for _, id := range slices.Sorted(maps.Keys(v.pick.checked)) {
				if v.pick.checked[id] {
					ids = append(ids, id)
				}
			}
			kit.Button(i18n.T("common.cancel"), kit.ButtonOpts{Variant: kit.Outline}).OnClick(func() {
				defer live.Bump()
				v.pick.open = false
			})
			kit.Button(i18n.Tf("settings.cleanup.undo_n", i18n.Plural("mail.message_count", len(ids))), kit.ButtonOpts{}).Disabled(len(ids) == 0).OnClick(func() {
				defer live.Bump()
				v.pick.open = false
				v.a.undoCleanup(b.ID, ids, v.readCleanup)
			})
		})
	})
}

// cleanupSection is 空间占用's 清理: how AI may delete, the hold, and the
// record with what waits to be deleted.
func (p *settingsPage) cleanupSection() {
	v := p.storage
	live.Prepare(p.syncSettings) // what the selects change
	h := v.held(0)
	record := i18n.T("settings.cleanup.row.none")
	if h.n > 0 {
		record = i18n.Tf("settings.cleanup.row.held", i18n.Plural("settings.cleanup.batches", len(h.batches)), formatBytes(h.bytes))
	}
	settingsSection(i18n.T("settings.storage.cleanup"), "", func() {
		settingRow(i18n.T("settings.ai_delete"), i18n.T("settings.ai_delete.help"), func() ui.Element {
			level := cmp.Or(p.st.AIDelete, core.AIDeleteAllow)
			return settingPick(i18n.T("settings.ai_delete"), &level, []kit.Option[string]{
				{Value: core.AIDeleteOff, Label: i18n.T("settings.ai_delete.off")},
				{Value: core.AIDeleteConfirm, Label: i18n.T("settings.ai_delete.confirm")},
				{Value: core.AIDeleteAllow, Label: i18n.T("settings.ai_delete.allow")},
			}, func() { p.st.AIDelete = level })
		})
	}, func() {
		settingRow(i18n.T("settings.hold_days"), i18n.T("settings.hold_days.help"), func() ui.Element {
			days := p.st.HoldDays
			if !slices.Contains(core.HoldDayChoices, days) {
				days = core.DefaultHoldDays
			}
			opts := make([]kit.Option[int], len(core.HoldDayChoices))
			for i, d := range core.HoldDayChoices {
				opts[i] = kit.Option[int]{Value: d, Label: i18n.Plural("settings.hold_days.n", d)}
			}
			return settingPick(i18n.T("settings.hold_days"), &days, opts, func() { p.st.HoldDays = days })
		})
	}, func() {
		storageLink(pageName("cleanup"), func() { p.a.navigate(Route{Page: PageSettings, Settings: "cleanup"}) }, func() {
			rowText(pageName("cleanup"), record)
		})
	})
}

// cleanupPage is the cleanup record: tiles that sum it up and filter it,
// then the batches by day, each opening to the AI's reason, its senders and
// what can still be done.
func (v *storageView) cleanupPage() {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	pageHeading(pageName("cleanup"), i18n.T("settings.cleanup.sub"))
	if !v.cleanupRead {
		return
	}
	if len(v.batches) == 0 {
		emptyCard(kit.EmptyOpts{Icon: "pie-chart-2", Title: i18n.T("settings.cleanup.empty"), Desc: i18n.T("settings.cleanup.empty.desc")})
		return
	}
	h := v.held(0)
	count := map[string]int{}
	var doneN int
	var deletedBytes int64
	for _, b := range v.batches {
		st := cleanupState(b)
		count[st]++
		switch st {
		case "done":
			doneN += b.Messages
		case "deleted":
			deletedBytes += b.Bytes
		}
	}
	tiles := []struct {
		key, label, value, help string
		color                   style.Color
	}{
		{"", i18n.T("settings.cleanup.all"), i18n.Plural("settings.cleanup.batches", len(v.batches)), i18n.T("mail.search.month"), t.Foreground},
		{"held", i18n.T("settings.cleanup.held"), formatBytes(h.bytes), i18n.Tf("settings.cleanup.held.sub", i18n.Plural("settings.cleanup.batches", count["held"])), t.WarningText},
		{"done", i18n.T("settings.cleanup.triaged"), i18n.Plural("mail.message_count", doneN), i18n.Tf("settings.cleanup.held.sub", i18n.Plural("settings.cleanup.batches", count["done"])), t.Foreground},
		{"deleted", i18n.T("settings.cleanup.deleted"), formatBytes(deletedBytes), i18n.Tf("settings.cleanup.deleted.sub", i18n.Plural("settings.cleanup.batches", count["deleted"])), t.Foreground},
	}
	ui.Row().Style(style.Width(style.Fill), style.Gap(th.Space(2))).Children(func() {
		for _, tile := range tiles {
			kit.ChoiceCard(kit.Pressable(kit.PressableOpts{Bare: true, OnClick: func() { defer live.Bump(); v.filter = tile.key }}).
				Style(style.Grow(1), style.Shrink(1), style.Basis(0), style.Padding(th.Space(4)), style.Radius(t.Radius.Xl)).Label(tile.label),
				kit.ChoiceCardOpts{Selected: v.filter == tile.key, Look: kit.ChoiceOnCard}, func() {
					ui.Column().Style(style.Gap(th.Space(0.5))).Children(func() {
						kit.Text(tile.label, t.Text.Xs).Style(style.TextColor(t.Muted))
						color := tile.color
						if tile.key != "" && count[tile.key] == 0 {
							color = t.Muted
						}
						kit.Text(tile.value, t.Text.Xl).Style(style.FontWeight(600), style.TextColor(color))
						kit.Text(tile.help, t.Text.Xs).Style(style.TextColor(t.Muted))
					})
				})
		}
	})
	now := v.a.clock.Now()
	var day string
	var rows []func()
	flush := func() {
		if len(rows) > 0 {
			settingsSection(day, "", rows...)
		}
		rows = nil
	}
	shown := 0
	for _, b := range v.batches {
		if v.filter != "" && cleanupState(b) != v.filter {
			continue
		}
		if d := dayName(b.Created, now); d != day {
			flush()
			day = d
		}
		rows = append(rows, func() { v.batchRow(b) })
		shown++
	}
	flush()
	if shown == 0 {
		emptyCard(kit.EmptyOpts{Title: i18n.T("settings.cleanup.none")})
	}
	kit.Text(i18n.T("settings.cleanup.foot"), t.Text.Xs).Style(style.TextColor(t.Muted), style.PaddingX(th.Space(4)))
}

// dayName names the day of t as the mail list's groups do: 今天, 昨天, a date.
func dayName(t, now time.Time) string {
	y, m, d := now.Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	switch {
	case !t.Before(today):
		return i18n.T("mail.group.today")
	case !t.Before(today.AddDate(0, 0, -1)):
		return i18n.T("mail.group.yesterday")
	}
	return i18n.FormatDate(t, now)
}

// batchWho is who made batch b, as its row names it.
func batchWho(b core.CleanupBatch) string {
	switch b.Source {
	case core.CleanupWit:
		return i18n.T("cleanup.who.wit")
	case core.CleanupMCP:
		return i18n.T("settings.cleanup.who.mcp")
	case core.CleanupFull:
		return i18n.T("cleanup.who.full")
	}
	return i18n.T("settings.cleanup.who.ui")
}

var batchIcons = map[string]string{core.CleanupWit: "sparkles", core.CleanupMCP: "cpu", core.CleanupFull: "label-terminal-box"}

// batchMeta is b's line: its time, what it did and to how much, and when
// it is deleted for good or that it can be undone.
func (v *storageView) batchMeta(b core.CleanupBatch) string {
	n := i18n.Plural("mail.message_count", b.Messages)
	what := i18n.Tf("settings.cleanup.action."+b.Action, n)
	if b.Confirmed {
		what = i18n.Tf("settings.cleanup.action.confirmed", n)
	}
	parts := []string{i18n.FormatTime(b.Created)}
	if r, ok := v.records[b.ID]; ok { // its accounts, once its messages are read
		accs := map[int64]bool{}
		for _, it := range r.Items {
			accs[it.AccountID] = true
		}
		for _, acc := range v.a.accounts {
			if accs[acc.ID] {
				parts = append(parts, accountAddr(acc))
			}
		}
	}
	parts = append(parts, what)
	if b.Action == core.CleanupDelete {
		parts = append(parts, formatBytes(b.Bytes))
	}
	switch st := cleanupState(b); {
	case st == "held" && !b.Due.IsZero():
		parts = append(parts, i18n.Tf("settings.cleanup.due", i18n.FormatDate(b.Due, v.a.clock.Now())))
	case st == "done":
		parts = append(parts, i18n.T("settings.cleanup.undoable"))
	}
	return strings.Join(parts, " · ")
}

// batchRow is a batch: who made it, its line and its state; open, the AI's
// reason, its senders and undo or 立即释放.
func (v *storageView) batchRow(b core.CleanupBatch) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	st := cleanupState(b)
	label := map[string]string{"held": i18n.T("settings.cleanup.held"), "deleted": i18n.T("settings.cleanup.deleted"),
		"done": i18n.T("settings.cleanup.triaged"), "undone": i18n.T("settings.cleanup.undone")}[st]
	open := v.opened[b.ID]
	who := batchWho(b)
	ui.Column().Style(style.Width(style.Fill)).Children(func() {
		kit.Pressable(kit.PressableOpts{OnClick: func() { defer live.Bump(); v.toggle(b.ID) }}).
			Style(style.Width(style.Fill), style.MinHeight(th.Space(12)), style.Padding(th.Space(2), th.Space(4)), style.Gap(th.Space(3)), style.Align(style.Center), style.Radius(0)).
			Label(who + " · " + label).Children(func() {
			iconLabel(func() {
				ui.Icon(icons.Get(cmp.Or(batchIcons[b.Source], "sparkles"))).Style(style.Width(theme.Icon), style.Height(theme.Icon))
			}, who, v.batchMeta(b))
			ui.Row().Style(style.Gap(th.Space(1.5)), style.Align(style.Center), style.NoShrink(true)).Children(func() {
				dot := t.Idle
				if st == "held" {
					dot = t.Attention
				}
				kit.Dot(dot, theme.StatusDot)
				kit.Text(label, t.Text.Xs).Style(style.TextColor(t.Muted))
			})
			icon := "chevron-right"
			if open {
				icon = "chevron-down"
			}
			ui.Icon(icons.Get(icon)).Style(style.Width(theme.Icon), style.Height(theme.Icon), style.NoShrink(true), style.TextColor(t.Muted))
		})
		if !open {
			return
		}
		r, ok := v.records[b.ID]
		ui.Column().Style(style.Width(style.Fill), style.Gap(th.Space(2)), style.Padding(0, th.Space(4), th.Space(3), th.Space(15))).Children(func() {
			if b.Reason != "" {
				aiReason(b.Reason)
			}
			if !ok {
				kit.Spinner()
				return
			}
			for _, s := range batchSenders(r) {
				ui.Row().Style(style.Width(style.Fill), style.Gap(th.Space(2)), style.Align(style.Baseline)).Children(func() {
					kit.Text(s.name, t.Text.Sm).Style(style.Shrink(1), style.SingleLine(true))
					kit.Text(s.addr, t.Text.Xs).Style(style.TextColor(t.Muted), style.Grow(1), style.Shrink(1), style.SingleLine(true))
					kit.Text(i18n.Plural("mail.message_count", s.n)+" · "+formatBytes(s.bytes), t.Text.Xs).Style(style.TextColor(t.Muted), style.NoShrink(true))
				})
			}
			canUndo := st == "held" || st == "done"
			if !canUndo {
				return
			}
			ui.Row().Style(style.Width(style.Fill), style.Gap(th.Space(2)), style.Align(style.Center)).Children(func() {
				rowButton(i18n.T("settings.cleanup.undo_all"), kit.Outline, false).OnClick(func() {
					defer live.Bump()
					v.a.undoCleanup(b.ID, nil, v.readCleanup)
				})
				rowButton(i18n.T("settings.cleanup.undo_some"), kit.Outline, false).OnClick(func() {
					defer live.Bump()
					v.pick = undoPick{open: true, batch: r, checked: map[int64]bool{}}
				})
				ui.Spacer()
				if st == "held" {
					var n int
					var bytes int64
					for _, it := range r.Items {
						if it.State == "held" {
							n, bytes = n+1, bytes+it.Bytes
						}
					}
					v.releaseButton([]int64{b.ID}, n, bytes)
				}
			})
		})
	})
}

// toggle opens or closes batch id's row, reading its messages to open it.
func (v *storageView) toggle(id int64) {
	if v.opened[id] {
		delete(v.opened, id)
		return
	}
	v.opened[id] = true
	if _, ok := v.records[id]; ok {
		return
	}
	a := v.a
	var r core.CleanupBatch
	a.query(func(ctx context.Context) (err error) { r, err = a.svc.CleanupRecord(ctx, id); return err }, func(err error) {
		if err != nil {
			a.toastErr(err)
			return
		}
		v.records[id] = r
	})
}

// batchSender is the mail of one sender in a batch.
type batchSender struct {
	name, addr string
	n          int
	bytes      int64
}

// batchSenders are r's senders by bytes, the first three a row each and
// the rest as one.
func batchSenders(r core.CleanupBatch) []batchSender {
	by := map[string]*batchSender{}
	var order []string
	for _, it := range r.Items {
		addr := gomail.AddrKey(it.From)
		s := by[addr]
		if s == nil {
			s = &batchSender{name: displayName(it.From), addr: addr}
			if s.name == addr || s.name == it.From {
				s.name, s.addr = cmp.Or(addr, it.From), ""
			}
			by[addr] = s
			order = append(order, addr)
		}
		s.n, s.bytes = s.n+1, s.bytes+it.Bytes
	}
	out := make([]batchSender, len(order))
	for i, k := range order {
		out[i] = *by[k]
	}
	slices.SortStableFunc(out, func(a, b batchSender) int { return cmp.Compare(b.bytes, a.bytes) })
	if len(out) <= 4 {
		return out
	}
	rest := batchSender{name: i18n.Plural("settings.cleanup.others", len(out)-3)}
	for _, s := range out[3:] {
		rest.n, rest.bytes = rest.n+s.n, rest.bytes+s.bytes
	}
	return append(out[:3], rest)
}
