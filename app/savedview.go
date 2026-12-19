package app

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/events"
	gomail "github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// viewUndoWindow is how long the toast after an archive or 移出 offers to undo it.
const viewUndoWindow = core.UndoArchiveWindow

// viewRefreshEvery rereads an open view with nothing else changing,
// so that 等待回复 shows on time.
const viewRefreshEvery = time.Hour

// savedRoute is the mail page's view of a view.
func savedRoute(id int64) core.View {
	return core.View{Unified: "view:" + strconv.FormatInt(id, 10)}
}

// savedViewOf returns the view v lists.
func savedViewOf(v core.View) (int64, bool) {
	if id, ok := strings.CutPrefix(v.Unified, "view:"); ok {
		n, err := strconv.ParseInt(id, 10, 64)
		return n, err == nil
	}
	return 0, false
}

// savedViewID is the view the list shows, 0 for none.
func (p *mailPage) savedViewID() int64 {
	id, _ := savedViewOf(p.view)
	return id
}

func (p *mailPage) savedView(id int64) (core.SavedView, bool) {
	i := slices.IndexFunc(p.views, func(b core.SavedView) bool { return b.ID == id })
	if i < 0 {
		return core.SavedView{}, false
	}
	return p.views[i], true
}

// viewGrouped is whether the list shows a view's groups under their
// headings; without groups it is a flat list, under date headings like any other.
func (p *mailPage) viewGrouped() bool {
	if p.searched {
		return false
	}
	b, ok := p.savedView(p.savedViewID())
	return ok && len(b.Doc.Groups) > 0
}

// goneView reports a route to a view that no longer exists.
func (a *App) goneView(r Route) bool {
	id, ok := savedViewOf(r.View)
	if !ok || r.Page != PageMail || !a.mail.viewsKnown {
		return false
	}
	_, ok = a.mail.savedView(id)
	return !ok
}

// viewsLoaded leaves a view that was deleted, as labelsLoaded does a label.
func (p *mailPage) viewsLoaded() {
	a := p.a
	a.history, a.ahead = slices.DeleteFunc(a.history, a.goneView), slices.DeleteFunc(a.ahead, a.goneView)
	if a.goneView(a.route) {
		a.setRoute(a.route) // to the inbox
	}
}

// viewGroupState is a group of the list: how far it has loaded.
type viewGroupState struct {
	id, name string
	total    int
	cursor   string
}

// viewItem is a view's conversation as a row of group.
func viewItem(r core.ViewRow, group string) mailItem {
	it := threadItem(r.ThreadSummary)
	it.Group, it.Status, it.NewReply, it.WaitingDays, it.Manual, it.Deadline = group, r.Status, r.NewReply, r.WaitingDays, r.Manual, r.Deadline
	return it
}

// fetchView reads a view's groups, each up to the rows want has for it.
func fetchView(ctx context.Context, svc Service, id int64, want map[string]int) ([]mailItem, []viewGroupState, error) {
	cs, err := svc.ViewContents(ctx, id, pageSize)
	if err != nil {
		return nil, nil, err
	}
	var items []mailItem
	groups := make([]viewGroupState, 0, len(cs.Groups))
	for _, g := range cs.Groups {
		rows, cursor := g.Items, g.NextCursor
		for cursor != "" && len(rows) < want[g.ID] {
			next, err := svc.ViewGroupPage(ctx, id, g.ID, cursor, pageSize)
			if err != nil {
				return nil, nil, err
			}
			rows, cursor = append(rows, next.Items...), next.NextCursor
		}
		for _, r := range rows {
			items = append(items, viewItem(r, g.ID))
		}
		groups = append(groups, viewGroupState{id: g.ID, name: g.Name, total: g.Total, cursor: cursor})
	}
	return items, groups, withLabels(ctx, svc, items)
}

// viewsKnownCounts is how many rows each group has loaded, for a reread to keep.
func (p *mailPage) viewsKnownCounts() map[string]int {
	out := map[string]int{}
	for _, it := range p.items {
		out[it.Group]++
	}
	return out
}

// viewMore loads the next page of group, unless a page is loading already, and
// reports whether it started a read.
func (p *mailPage) viewMore(group string) bool {
	i := slices.IndexFunc(p.viewGroups, func(g viewGroupState) bool { return g.id == group })
	if i < 0 || p.viewGroups[i].cursor == "" || p.list.loading || p.stalled {
		return false
	}
	a := p.a
	id, cursor := p.savedViewID(), p.viewGroups[i].cursor
	var page core.ViewGroupPage
	var got []mailItem
	p.list.Run(a, func(ctx context.Context) (err error) {
		if page, err = a.svc.ViewGroupPage(ctx, id, group, cursor, pageSize); err != nil {
			return err
		}
		for _, r := range page.Items {
			got = append(got, viewItem(r, group))
		}
		return withLabels(ctx, a.svc, got)
	}, func(err error) {
		defer p.listDone()
		if err != nil {
			p.stalled = true
			a.toastErr(err)
			return
		}
		at, have := 0, map[int64]bool{}
		for j, it := range p.items {
			have[it.ID] = true
			if it.Group == group {
				at = j + 1
			}
		}
		got = slices.DeleteFunc(got, func(it mailItem) bool { return have[it.ID] })
		p.items = slices.Insert(p.items, at, got...)
		if j := slices.IndexFunc(p.viewGroups, func(g viewGroupState) bool { return g.id == group }); j >= 0 {
			p.viewGroups[j].cursor = page.NextCursor
		}
	})
	return true
}

// viewLoadVisible loads more of a group whose last loaded row is in or near
// view, reporting whether it started a read.
func (p *mailPage) viewLoadVisible(rows []mailItem, es []listEntry, first, last int) bool {
	for i := max(first, 0); i <= min(last+5, len(es)-1); i++ {
		if es[i].head != "" {
			continue
		}
		g := rows[es[i].row].Group
		next := slices.IndexFunc(es[i+1:], func(e listEntry) bool { return e.head == "" })
		if next >= 0 && rows[es[i+1+next].row].Group == g {
			continue
		}
		if j := slices.IndexFunc(p.viewGroups, func(s viewGroupState) bool { return s.id == g }); j >= 0 && p.viewGroups[j].cursor != "" {
			return p.viewMore(g)
		}
	}
	return false
}

// viewEntries are the list's lines of a view with groups: each group under
// its heading and count.
func (p *mailPage) viewEntries(rows []mailItem) []listEntry {
	var hidden map[string]int
	if len(p.leaving) > 0 {
		hidden = map[string]int{}
		for _, it := range p.items {
			if p.leaving[it.key()] != nil {
				hidden[it.Group]++
			}
		}
	}
	var out []listEntry
	for _, g := range p.viewGroups {
		var grp []int
		for i, it := range rows {
			if it.Group == g.id {
				grp = append(grp, i)
			}
		}
		if len(grp) == 0 && hidden[g.id] > 0 && g.total <= hidden[g.id] {
			continue
		}
		out = append(out, listEntry{head: cmp.Or(g.name, i18n.T("view.other")), group: g.id, count: max(0, g.total-hidden[g.id])})
		for _, i := range grp {
			out = append(out, listEntry{row: i})
		}
	}
	return out
}

// viewHeading is a group's heading in the list, pinned as a date heading is.
func viewHeading(e listEntry) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(th.Space(2)), style.Padding(th.Space(2.5), th.Space(2.5), th.Space(1), th.Space(2)), style.Background(t.Background)).Children(func() {
		kit.Text(e.head, t.Text.Xs).Style(style.FontWeight(500)).Style(style.TextColor(t.Muted)).Style(style.SingleLine(true)).Style(style.Grow(1)).Style(style.Shrink(1))
		kit.Text(strconv.Itoa(e.count), t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.NoShrink(true))
	})
}

// viewDaysAgo is how many calendar days t is before now, negative after.
func viewDaysAgo(now, t time.Time) int {
	day := func(x time.Time) time.Time {
		y, m, d := x.In(now.Location()).Date()
		return time.Date(y, m, d, 12, 0, 0, 0, now.Location()) // noon: a DST change stays under half a day
	}
	return int(math.Round(day(now).Sub(day(t)).Hours() / 24))
}

// viewLine is a row's status for its third line, "" for none: the row shows
// its preview instead. Only a view's rows have one. An unreplied row's says
// nothing of when it came: the row's time says that.
func viewLine(it mailItem) (icon, text string) {
	switch {
	case it.Status == core.ReplyStatusUnreplied && it.NewReply:
		return "reply", i18n.T("view.status.new_reply")
	case it.Status == core.ReplyStatusUnreplied:
		return "reply", i18n.T("view.status.unreplied")
	case it.Status == core.ReplyStatusWaiting:
		return "time", i18n.Tf("view.status.waiting", it.WaitingDays)
	case it.Manual:
		return "plus", i18n.T("view.status.manual")
	}
	return "", ""
}

// viewEmpty is an empty view's list.
func (p *mailPage) viewEmpty() {
	listEmpty(kit.EmptyOpts{Icon: p.viewIcon(), Title: i18n.T("view.empty"), Desc: i18n.T("view.empty.desc")})
}

// viewNav is the sidebar's 视图: each view with its icon, name, unread
// count and menu; its header's menu makes one (viewsMenu). It returns the header.
func (p *mailPage) viewNav() ui.Element {
	head := kit.SidebarItem(kit.SidebarItemOpts{Muted: true, Open: live.Sig(&p.viewsOpen),
		Title: func() { ui.Text(i18n.T("view.title")).Style(style.SingleLine(true), style.Shrink(1)) },
		Group: func() {
			for _, b := range p.views {
				p.viewRow(b)
			}
		}})
	return head
}

// viewsMenu is the views header's own menu item: make a view.
func (p *mailPage) viewsMenu(m *ui.Menu) {
	m.Item(i18n.T("view.new")).Icon(menuIcon("plus")).OnClick(func() {
		defer live.Bump()
		p.openViewEditor(newViewEditor(p))
	})
}

func (p *mailPage) viewRow(b core.SavedView) {
	t := theme.Of()
	v := savedRoute(b.ID)
	on := p.viewShown(v)
	item := kit.SidebarItem(kit.SidebarItemOpts{Selected: on, Covered: p.viewEdit != nil, OnClick: func() { defer live.Bump(); p.a.navigate(Route{Page: PageMail, View: v}) }}).Label(b.Name)
	p.sideStop(item, v)
	item.Children(func() {
		ui.Icon(icons.Get(labelIcon(b.Icon))).Style(style.Width(theme.Icon), style.Height(theme.Icon)).Style(style.NoShrink(true), style.TextColor(t.Muted))
		ui.Text(b.Name).Style(style.SingleLine(true), style.Grow(1), style.Shrink(1))
		if b.Unread > 0 {
			kit.Text(strconv.Itoa(b.Unread), t.Text.Xs).Style(style.TextColor(t.Muted))
		}
	})
	item.ContextMenu(func(m *ui.Menu) { p.savedViewMenu(m, b) })
}

// savedViewMenu is a view's own menu, from the sidebar or the title bar.
func (p *mailPage) savedViewMenu(m *ui.Menu, b core.SavedView) {
	m.Item(i18n.T("view.menu.edit")).Icon(menuIcon("pen-line")).OnClick(func() {
		defer live.Bump()
		p.editView(b)
	})
	m.Item(i18n.T("mail.mark_all_read")).Disabled(b.Unread == 0).OnClick(func() {
		defer live.Bump()
		p.markViewAsRead(savedRoute(b.ID))
	})
	m.Separator()
	m.Item(i18n.T("view.menu.delete")).Icon(menuIcon("trash-2")).OnClick(func() {
		defer live.Bump()
		p.viewDelete = &b
	})
}

// titleMenu is the view's menu beside its name in the title bar.
func (p *mailPage) titleMenu() {
	live.On(func() string {
		b, ok := p.savedView(p.savedViewID())
		if !ok || p.a.route.Page != PageMail || p.viewEdit != nil {
			return ""
		}
		return fmt.Sprint(b)
	}, func(key string) {
		if key != "" {
			p.titleMenuButton()
		}
	})
}

func (p *mailPage) titleMenuButton() {
	b, _ := p.savedView(p.savedViewID())
	kit.IconButton("ellipsis", i18n.T("view.menu"), kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeXs}).
		Style(style.TextColor(theme.Of().Muted)).Menu(func(m *ui.Menu) { p.savedViewMenu(m, b) })
}

// viewDeleteDialog asks before deleting a view.
func (p *mailPage) viewDeleteDialog() {
	a, b := p.a, core.SavedView{}
	if p.viewDelete != nil {
		b = *p.viewDelete
	}
	p.viewDeleteOpen = true // made while it is asked
	ui.Watch(live.F(func() bool { return p.viewDeleteOpen }), func(on, _ bool) {
		if !on { // closed: no longer asked
			p.viewDelete = nil
			live.Bump()
		}
	})
	kit.Dialog(live.Sig(&p.viewDeleteOpen), i18n.Tf("view.delete.title", b.Name), kit.DialogOpts{Size: kit.DialogSm, Alert: true, Desc: i18n.T("view.delete.desc"), Close: i18n.T("common.close")}, nil, func() {
		kit.Button(i18n.T("common.cancel"), kit.ButtonOpts{Variant: kit.Outline}).OnClick(func() { defer live.Bump(); p.viewDelete = nil })
		kit.Button(i18n.T("common.delete"), kit.ButtonOpts{Variant: kit.Ghost, Tone: kit.ToneDanger}).OnClick(func() {
			defer live.Bump()
			p.viewDelete = nil
			if p.viewEdit != nil && p.viewEdit.box.ID == b.ID {
				p.closeViewEditor()
			}
			a.writes.Chain("saved", func(ctx context.Context) error { return a.svc.DeleteView(ctx, b.ID) }, a.toastErr)
		})
	})
}

// threadOf is the conversation a row belongs to: exceptions and archiving go by it.
func threadOf(it mailItem) int64 {
	if it.Thread {
		return it.ID
	}
	return it.Msg.ThreadID
}

// viewMenu is a row's view entries: 移出, 添加到视图 and 存为视图.
func (p *mailPage) viewMenu(m *ui.Menu, on []mailItem) {
	id := p.savedViewID()
	if b, ok := p.savedView(id); ok && !p.searched {
		m.Item(i18n.T("view.remove")).Icon(menuIcon("x")).OnClick(func() {
			defer live.Bump()
			p.removeFromView(b, on)
		})
	}
	into := slices.DeleteFunc(slices.Clone(p.views), func(b core.SavedView) bool { return b.ID == id })
	if len(into) > 0 {
		m.Submenu(i18n.T("view.add_to"), func(sm *ui.Menu) {
			for _, b := range into {
				sm.Item(b.Name).Icon(menuIcon(labelIcon(b.Icon))).OnClick(func() {
					defer live.Bump()
					p.addToView(b, on)
				})
			}
		}).Icon(menuIcon("plus"))
	}
	if len(on) == 1 {
		m.Item(i18n.T("view.save_as")).Icon(menuIcon("square-pen")).OnClick(func() {
			defer live.Bump()
			p.viewFromMail(on[0])
		})
	}
}

// setViewExceptions sets kind on conversations of view id, then done.
func (p *mailPage) setViewExceptions(id int64, threads []int64, kind string, done func()) {
	a := p.a
	a.writes.Chain("saved", func(ctx context.Context) error {
		for _, t := range threads {
			if err := a.svc.SetViewException(ctx, id, t, kind); err != nil {
				return err
			}
		}
		return nil
	}, func(err error) {
		if err != nil {
			a.toastErr(err)
		} else if done != nil {
			done()
		}
	})
}

func threadsOf(rows []mailItem) []int64 {
	out := make([]int64, len(rows))
	for i, it := range rows {
		out[i] = threadOf(it)
	}
	return out
}

func (p *mailPage) addToView(b core.SavedView, rows []mailItem) {
	p.setViewExceptions(b.ID, threadsOf(rows), core.ViewExceptionAdded, func() { p.a.toast(i18n.Tf("view.added", b.Name)) })
}

// removeFromView takes conversations out of b, with a toast to take that back.
func (p *mailPage) removeFromView(b core.SavedView, rows []mailItem) {
	a, threads := p.a, threadsOf(rows)
	p.setViewExceptions(b.ID, threads, core.ViewExceptionRemoved, func() {
		a.addToast(ui.Toast{ID: fmt.Sprintf("view-out-%d-%d", b.ID, threads[0]), Title: i18n.Tf("view.removed", b.Name),
			Action: i18n.T("compose.undo"), Timeout: viewUndoWindow, OnAction: func() { defer live.Bump(); p.setViewExceptions(b.ID, threads, "", nil) }}, a.clock.Now().Add(viewUndoWindow)) // a pointer holding the toast does not hold the undo
	})
}

// archiveThreads archives conversations whole, as a view does, with a
// toast to undo it.
func (p *mailPage) archiveThreads(rows []mailItem) {
	p.ls().deselect(rows)
	a := p.a
	threads := threadsOf(rows)
	start := a.clock.Now()
	var undo core.ArchiveUndo
	a.writes.Chain("mail:expand", func(ctx context.Context) (err error) {
		undo, err = a.svc.ArchiveThreads(ctx, threads)
		return err
	}, func(err error) {
		if err != nil {
			a.toastErr(err)
			return
		}
		p.offerUndoArchiveOf(len(threads), []core.ArchiveUndo{undo}, start)
	})
}

// offerUndoArchive is the toast after archiving messages: it says how many
// moved, and takes it back. Those are the messages the user chose that moved,
// not the conversations' other copies.
func (p *mailPage) offerUndoArchive(undos []core.ArchiveUndo, start time.Time) {
	moved := map[int64]bool{}
	marked := map[int64]bool{}
	for _, u := range undos {
		for _, m := range u.Moved {
			moved[m.ID] = true
		}
		for _, m := range u.Marks {
			marked[m.ThreadID] = true
		}
	}
	p.offerUndoArchiveOf(max(len(moved), len(marked)), undos, start)
}

// offerUndoArchiveOf is offerUndoArchive titled with n, how many the user
// archived: the conversations of ArchiveThreads, whose Moved holds every inbox
// copy of each.
func (p *mailPage) offerUndoArchiveOf(n int, undos []core.ArchiveUndo, start time.Time) {
	a := p.a
	var all core.ArchiveUndo
	for _, u := range undos {
		all.Moved, all.Marks = append(all.Moved, u.Moved...), append(all.Marks, u.Marks...)
	}
	if len(all.Moved) == 0 && len(all.Marks) == 0 {
		return
	}
	title := i18n.Tf("view.archived_n", n)
	// Start before the Service call so the toast cannot outlive its durable deadline.
	left := start.Add(core.UndoArchiveWindow).Sub(a.clock.Now())
	if left <= 0 {
		a.toast(title)
		return
	}
	a.addToast(ui.Toast{ID: fmt.Sprintf("archive-%d", a.clock.Now().UnixNano()), Title: title,
		Action: i18n.T("compose.undo"), Timeout: left, OnAction: func() {
			defer live.Bump()
			a.writes.Chain("mail:expand", func(ctx context.Context) error { return a.svc.UndoArchiveThreads(ctx, all) }, a.toastErr)
		}}, start.Add(core.UndoArchiveWindow))
}

// viewFromMail opens the editor on a new view for mail like it: from the
// newest message's sender that isn't the user, else to the first's recipient.
func (p *mailPage) viewFromMail(it mailItem) {
	a := p.a
	own := map[string]bool{}
	for _, acc := range a.accounts {
		own[gomail.AddrKey(acc.Email)] = true
	}
	for _, i := range a.identities {
		own[gomail.AddrKey(i.Email)] = true
	}
	var addr string
	a.do(func(ctx context.Context) error {
		th, err := a.svc.GetThread(ctx, threadOf(it))
		if err != nil {
			return err
		}
		ms := th.Messages
		for i := len(ms) - 1; i >= 0 && addr == ""; i-- {
			if k := gomail.AddrKey(ms[i].From); !own[k] {
				addr = ms[i].From
			}
		}
		if addr == "" && len(ms) > 0 && len(ms[0].To) > 0 {
			addr = ms[0].To[0]
		}
		return nil
	}, func(err error) {
		if err != nil {
			a.toastErr(err)
			return
		}
		e := newViewEditor(p)
		if k := gomail.AddrKey(addr); k != "" {
			e.box.Name = displayName(addr)
			e.box.Doc.Conditions = []core.RuleCondition{{Field: core.FieldFrom, Op: core.OpContains, Value: k}}
			e.note = i18n.T("view.editor.from_mail")
		}
		p.openViewEditor(e)
	})
}

// viewlessSpan is the search span with no date condition: this year.
const viewlessSpan = 4

// savableSearch is whether a search can be a view with the same results: 未读
// is the conversation's, where a search's is the message's.
func (p *mailPage) savableSearch() bool {
	return p.searched && p.sf.span != viewlessSpan && !p.sf.unread
}

// viewFromSearch opens the editor on a new view for the search shown.
func (p *mailPage) viewFromSearch() {
	sq := p.searchQuery()
	e := newViewEditor(p)
	e.box.Doc.Account = sq.AccountID
	var conds []core.RuleCondition
	if sq.Text != "" {
		conds = append(conds, core.RuleCondition{Field: core.FieldAny, Op: core.OpContains, Value: sq.Text})
	}
	if sq.From != "" {
		conds = append(conds, core.RuleCondition{Field: core.FieldFrom, Op: core.OpContains, Value: sq.From})
	}
	if sq.FromAddr != "" {
		conds = append(conds, core.RuleCondition{Field: core.FieldFrom, Op: core.OpIs, Value: sq.FromAddr})
	}
	if l, ok := p.a.label(sq.LabelID); ok && sq.LabelID != 0 {
		conds = append(conds, core.RuleCondition{Field: core.FieldLabel, Op: core.OpIs, Value: l.Slug})
	}
	if sq.HasAttachments {
		conds = append(conds, core.RuleCondition{Field: core.FieldAttachments, Op: core.OpIs, Value: core.RuleYes})
	}
	if d := map[int]string{1: core.ViewDateToday, 2: "7", 3: "30"}[p.sf.span]; d != "" {
		conds = append(conds, core.RuleCondition{Field: core.FieldDate, Op: core.OpIs, Value: d})
	}
	if p.sf.starred {
		conds = append(conds, core.RuleCondition{Field: core.FieldStarred, Op: core.OpIs, Value: core.RuleYes})
	}
	e.box.Doc.Conditions = conds
	e.box.Name = cmp.Or(sq.Text, sq.From, sq.FromAddr)
	e.note = i18n.T("view.editor.from_search")
	p.openViewEditor(e)
}

// viewCondText says a condition of a view or group.
func (a *App) viewCondText(cd core.RuleCondition) string {
	switch cd.Field {
	case core.FieldReply:
		if cd.Op == core.OpOlderThan {
			n, _ := strconv.Atoi(cd.Value)
			return i18n.Tf("view.cond.waiting", n)
		}
		return i18n.T("view.cond.unreplied")
	case core.FieldRead:
		return i18n.T("view.cond." + cd.Value)
	case core.FieldStarred:
		return i18n.T("view.starred." + cd.Value)
	case core.FieldWrote:
		return i18n.T("view.wrote." + cd.Value)
	case core.FieldDeadline:
		if n, err := strconv.Atoi(cd.Value); err == nil {
			return i18n.Tf("view.cond.deadline_days", n)
		}
		if cd.Value == core.ViewDeadlineOverdue {
			return i18n.T("view.cond.deadline_overdue")
		}
		return i18n.T("view.deadline." + cd.Value)
	case core.FieldDate:
		op, val := i18n.T("settings.rules.op.is"), ""
		if cd.Op == core.OpNotContains {
			op = i18n.T("view.op.not")
		}
		if n, err := strconv.Atoi(cd.Value); err == nil {
			val = i18n.Tf("view.date.last", n)
		} else {
			val = i18n.T("view.date." + cd.Value)
		}
		return i18n.Tf("settings.rules.cond", i18n.T("settings.rules.field.date"), op, val)
	}
	return a.pages[PageSettings].(*settingsPage).rules.condText(cd)
}

// loadWhy reads why the open conversation is in the view shown, and its 回复日期.
func (r *reader) loadWhy() {
	a, k := r.p.a, r.key
	if k[0] != 0 {
		var d core.ReaderDeadline
		get := r.deadlineFn
		a.query(func(ctx context.Context) (err error) {
			d, err = get(ctx, k[0])
			return err
		}, func(err error) {
			if err == nil && r.key == k {
				r.setDeadline(d)
			}
		})
	}
	id, ok := savedViewOf(a.route.View)
	if !ok || k[0] == 0 {
		r.why = core.ViewReason{}
		return
	}
	var why core.ViewReason
	a.query(func(ctx context.Context) (err error) {
		why, err = a.svc.ViewWhy(ctx, id, k[0])
		return err
	}, func(err error) {
		if err == nil && r.key == k {
			r.why = why
		}
	})
}

// setDeadline shows d, the thread's reply status and date, in its band.
func (r *reader) setDeadline(d core.ReaderDeadline) {
	r.deadline, r.unreplied, r.awaited, r.waitDays = d.Deadline, d.Unreplied, d.Waiting, d.WaitingDays
}

// unrepliedText says the conversation waits on the user's reply, and how long.
func (r *reader) unrepliedText() string {
	if r.why.NewReply {
		return i18n.T("view.band.new_reply")
	}
	if m, ok := r.last(); ok {
		if n := viewDaysAgo(r.p.a.clock.Now(), m.Date); n > 1 {
			return i18n.Tf("view.band.unreplied.days", n)
		}
	}
	return i18n.T("view.band.unreplied")
}

// viewBand is the status above the conversation, in a view, with 写催促信
// while it waits on someone, and then under it the 回复日期 with 改日期;
// outside a view, it shows only for that date.
func (r *reader) viewBand() {
	c := ui.Current()
	w := r.why
	var icon, text string
	waiting := false
	switch {
	case w.Member && w.Status == core.ReplyStatusUnreplied && r.todoShown():
		return // the 等你处理 line says it, in the summary's place
	case w.Member && w.Status == core.ReplyStatusUnreplied:
		icon, text = "reply", r.unrepliedText()
	case w.Member && w.Status == core.ReplyStatusWaiting:
		icon, text, waiting = "time", i18n.Tf("view.band.waiting", w.Days), true
	case r.dateInBand(): // outside a view, or in one not about 回复状态: for the date's sake
		icon, text, waiting = "time", i18n.Tf("view.band.waiting", r.waitDays), true
	default:
		return
	}
	t, th := theme.Of(), ui.Untrack(c.Theme)
	r.column().Children(func() {
		kit.Block(ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(th.Space(2)), style.Padding(th.Space(4), th.Space(6))), kit.ToneTint).Children(func() {
			ui.Icon(icons.Get(icon)).Style(style.Width(theme.Icon), style.Height(theme.Icon)).Style(style.NoShrink(true), style.TextColor(t.Muted))
			ui.Column().Style(style.Grow(1), style.Shrink(1), style.Gap(th.Space(1))).Children(func() {
				kit.Text(text, t.Text.Sm)
				if r.dateInBand() {
					ui.Row().Style(style.Width(style.Fill), style.Gap(th.Space(3)), style.Align(style.Start)).Children(func() {
						ui.Column().Style(style.Grow(1), style.Shrink(1)).Children(func() { r.deadlineLine("") })
						r.dateMenuButton()
					})
				}
			})
			if waiting {
				kit.Button(i18n.T("view.follow_up"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm}).Style(style.NoShrink(true)).OnClick(func() { defer live.Bump(); r.draft("reply") })
			}
		})
	})
}

// viewWhyLine says, under the messages, which view and group the
// conversation is in and which condition put it there.
func (r *reader) viewWhyLine() {
	c := ui.Current()
	p, w := r.p, r.why
	b, ok := p.savedView(p.savedViewID())
	if !w.Member || !ok {
		return
	}
	t, th := theme.Of(), ui.Untrack(c.Theme)
	place := b.Name
	if w.GroupName != "" {
		place = i18n.Tf("view.why.group", b.Name, w.GroupName)
	}
	text := place // no condition to name: it is there because all mail is
	switch {
	case w.Condition.Field != "":
		text = i18n.Tf("view.why", place, p.a.viewCondText(w.Condition))
	case w.Manual:
		text = i18n.Tf("view.why", place, i18n.T("view.status.manual"))
	}
	thread := []mailItem{{ID: r.key[0], Thread: true}}
	r.column().Children(func() {
		kit.Separator(false)
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(th.Space(3)), style.Padding(th.Space(2), 0, 0, 0)).Children(func() {
			kit.Text(text, t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.Grow(1)).Style(style.Shrink(1))
			if w.Manual {
				kit.Button(i18n.T("compose.undo"), kit.ButtonOpts{Variant: kit.Link, Size: kit.SizeXs}).Style(style.NoShrink(true)).OnClick(func() { defer live.Bump(); p.setViewExceptions(b.ID, []int64{r.key[0]}, "", nil) })
			} else {
				kit.Button(i18n.T("view.remove"), kit.ButtonOpts{Variant: kit.Link, Size: kit.SizeXs}).Style(style.NoShrink(true)).OnClick(func() { defer live.Bump(); p.removeFromView(b, thread) })
			}
		})
	})
}

// notMail are the events after which nothing a view shows has changed.
var notMail = []string{events.SyncStarted, events.SyncFailed, events.SettingsChanged, events.ApprovalsChanged, events.RunsChanged,
	events.PluginsChanged, events.MCPChanged, events.SignaturesChanged, events.ModelsChanged, events.MCPSendsChanged, events.SkillsChanged}

// viewUnchanged reports whether dirty leaves what the views show as
// it was: their counts stay cached, as reading them walks every view.
func viewUnchanged(dirty []events.Event) bool {
	return len(dirty) > 0 && !slices.ContainsFunc(dirty, func(ev events.Event) bool { return !slices.Contains(notMail, ev.Type) })
}
