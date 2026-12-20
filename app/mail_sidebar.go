package app

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// roleOrder is the order of the role folders, above an account's own folders.
var roleOrder = []string{"inbox", "flagged", "drafts", "sent", "archive", "junk", "trash"}

// folderIcons are the icons of folder roles; another folder shows "folder".
var folderIcons = map[string]string{"inbox": "inbox", "flagged": "star", "drafts": "file-pen", "sent": "send", "archive": "archive", "junk": "spam", "trash": "trash-2"}

// folderName is a role folder's name in the UI's language, else the server's name.
func folderName(f core.Folder) string {
	if f.Role == "flagged" {
		return i18n.T("mail.unified.starred")
	}
	if slices.Contains(roleOrder, f.Role) {
		return i18n.T("mail.folder." + f.Role)
	}
	return f.Name
}

// sideFolder is a row of an account's folders in the sidebar.
type sideFolder struct {
	core.Folder        // ID 0 and no Role: a parent only named in its children's paths
	name        string // what the row shows
	key         string // a user folder's path segments joined by "\x00"; "" for a role folder
	depth       int    // 1 for role folders and top-level user folders
	kids        bool
	sum         int // unread in it and every folder under it
	totalSum    int // total messages in it and every folder under it
}

// sidebarFolders are an account's folder rows: its role folders in roleOrder
// (the local drafts for missing drafts), then its own folders as a tree split on the server's
// delimiter, each parent before its children and siblings by name, with a row
// for a parent only named in paths. Folders under a role folder (Courier's
// INBOX.Projects) show at the top, but keep the role folder in their key.
// Only folders that map onto a row are folded into it: Gmail's Starred into
// 已标星 at the top, its All Mail into 归档 when there is no archive. The rest
// show as they are.
func sidebarFolders(acc int64, fs []core.Folder) []sideFolder {
	byRole := map[string]core.Folder{}
	for _, f := range fs {
		if _, ok := byRole[f.Role]; f.Role != "" && !ok {
			byRole[f.Role] = f
		}
	}
	if byRole["flagged"].Role == "" {
		byRole["flagged"] = core.Folder{AccountID: acc, Role: "flagged"}
	}
	if byRole["drafts"].Role == "" {
		byRole["drafts"] = core.Folder{AccountID: acc, Role: "drafts"}
	}
	var out []sideFolder
	for _, r := range roleOrder {
		if f, ok := byRole[r]; ok {
			out = append(out, sideFolder{Folder: f, name: folderName(f), depth: 1, sum: f.Unread, totalSum: f.Total})
		}
	}
	nodes := map[string]*sideFolder{}
	for _, f := range fs {
		if f.Role != "" {
			continue
		}
		segs := []string{f.Name}
		if f.Delim != "" {
			segs = slices.DeleteFunc(strings.Split(f.Name, f.Delim), func(s string) bool { return s == "" })
		}
		top := 0 // segments of the role folder it is under, shown by no row
		for _, r := range fs {
			if p := r.Name + f.Delim; r.Role != "" && f.Delim != "" && strings.HasPrefix(f.Name, p) {
				top = max(top, min(len(strings.Split(r.Name, f.Delim)), len(segs)-1))
			}
		}
		for k := top + 1; k <= len(segs); k++ {
			key := strings.Join(segs[:k], "\x00")
			n := nodes[key]
			if n == nil {
				n = &sideFolder{Folder: core.Folder{AccountID: acc}, name: segs[k-1], key: key, depth: k - top}
				nodes[key] = n
			}
			n.sum += f.Unread
			n.totalSum += f.Total
			if k == len(segs) {
				n.Folder = f
			} else {
				n.kids = true
			}
		}
	}
	// "\x00" sorts before any other byte: a parent's subtree comes right after it.
	for _, k := range slices.Sorted(maps.Keys(nodes)) {
		out = append(out, *nodes[k])
	}
	return out
}

// Sidebar: the page switch; Compose; the unified views; the label and account
// groups, each foldable; every account's drafts, the outbox and Scheduled
// while they hold mail. It is made anew as what it shows changes
// (sidebarKey): what sidebar reads as it is made goes in sidebarKey.
// The page switch sits outside so a refresh never drops a click on it.
func (p *mailPage) Sidebar() {
	p.a.sidebarHead()
	sidebarRowsOn(p.sidebarKey, func(press func(bool)) {
		p.sidePress = press
		ui.OnCleanup(func() { p.sidePress = nil })
		p.sidebar()
	})
}

func (p *mailPage) sidebar() {
	c := ui.Current()
	a := p.a
	th := ui.Untrack(c.Theme)
	p.sideBegin()
	defer p.sideEnd()
	a.sidebarScroll(func() {
		compose := kit.SidebarItem(kit.SidebarItemOpts{OnClick: live.H(p.compose)}).Style(style.Gap(th.Space(2.5)))
		compose.OnPress(p.sidePress).Children(func() {
			kit.SidebarIcon(compose, "square-pen", false)
			ui.Text(i18n.T("mail.compose"))
		})
		ui.Box().Style(style.Height(th.Space(2)))
		p.navItem("inbox", i18n.T("mail.unified.inbox"), core.View{Unified: "inbox"}, p.inboxUnread())
		for _, acc := range topAccounts(a.accounts) {
			p.inboxRows(acc, 4)
			for _, child := range childAccounts(a.accounts, acc.ID) { // attached accounts, one step in (ADR 0066)
				p.inboxRows(child, 8)
			}
		}
		p.navItem("star", i18n.T("mail.unified.starred"), core.View{Unified: "starred"}, 0)
		if n := p.draftCount; n > 0 {
			p.navItem(folderIcons["drafts"], i18n.T("mail.folder.drafts"), allDrafts, n)
		}
		if n := len(p.outbox); n > 0 {
			p.navItem("outbox", i18n.T("mail.outbox"), core.View{Unified: "outbox"}, n)
		}
		if n := len(p.scheduled); n > 0 {
			p.navItem("time", i18n.T("mail.scheduled"), core.View{Unified: "scheduled"}, n)
		}
		ui.Box().Style(style.Height(th.Space(3.5)))
		order := core.SidebarOrder(a.settings)
		shown := 0
		for _, section := range order {
			if !p.sectionShown(section) {
				continue
			}
			if shown > 0 {
				ui.Box().Style(style.Height(th.Space(3.5)))
			}
			shown++
			var head ui.Element
			var items func(*ui.Menu)
			switch section {
			case "views":
				head, items = p.viewNav(), p.viewsMenu
			case "labels":
				head, items = p.labelNav(), p.labelsMenu
			case "accounts":
				head, items = p.accountsNav(), p.accountsMenu
			}
			p.sectionHead(head, order, section, items)
		}
	})
}

// sidebarSection is a section of core.SidebarSections, as its header drags it.
type sidebarSection string

// sectionHead lets a section's header be dragged onto another's to take its
// place, and its menu move it past the shown section above or below; either
// saves Settings.SidebarOrder. The menu starts with the section's own items, if any.
func (p *mailPage) sectionHead(head ui.Element, order []string, section string, items func(*ui.Menu)) {
	i := slices.Index(order, section)
	head.OnPress(p.sidePress).Drag(sidebarSection(section))
	dragging := ui.NewSignal(false)
	head.OnDragging(dragging.Set).Style(s.When(dragging, s.Opacity(0.4)))
	// where a header dragged over this one would go: under it from above, else over it
	lineAt := ui.NewSignal(0) // 0 none, 1 above, 2 below
	head.OnDragOver(func(v sidebarSection, over bool) {
		switch {
		case !over || string(v) == section:
			lineAt.Set(0)
		case slices.Index(order, string(v)) < i: // one from above lands under this header
			lineAt.Set(2)
		default:
			lineAt.Set(1)
		}
	})
	head.OnDrop(func(v sidebarSection, _ ui.Point) {
		lineAt.Set(0)
		defer live.Bump()
		p.moveSection(order, slices.Index(order, string(v)), i)
	})
	accent := style.Palette.Accent
	head.DrawOver(func(pt *ui.Painter, r ui.Rect) {
		at := lineAt.Peek()
		if at == 0 {
			return
		}
		y := r.Y
		if at == 2 {
			y += r.H
		}
		// As ui.List draws where dragged rows go: a dot, then the line.
		pt.Fill(ui.Rect{X: r.X + 4, Y: y - 1, W: r.W - 4, H: 2}, accent, 1)
		pt.Fill(ui.Rect{X: r.X, Y: y - 4, W: 8, H: 8}, accent, 4)
	})
	ui.Effect(func() { lineAt.Get(); head.Repaint() }) // Draw follows nothing
	up, down := -1, -1
	for k, s := range order {
		if s != section && p.sectionShown(s) {
			if k < i {
				up = k
			} else if down < 0 {
				down = k
			}
		}
	}
	head.ContextMenu(func(m *ui.Menu) {
		if items != nil {
			items(m)
			m.Separator()
		}
		m.Item(i18n.T("mail.section.up")).Disabled(up < 0).OnClick(func() {
			defer live.Bump()
			p.moveSection(order, i, up)
		})
		m.Item(i18n.T("mail.section.down")).Disabled(down < 0).OnClick(func() {
			defer live.Bump()
			p.moveSection(order, i, down)
		})
	})
}

// moveSection takes the section at i out of order and puts it at to of
// what is left, or after the one at to when that is below i, and saves it.
func (p *mailPage) moveSection(order []string, i, to int) {
	if i < 0 || to < 0 || i == to {
		return
	}
	next := slices.Clone(order)
	s := next[i]
	next = slices.Insert(slices.Delete(next, i, i+1), to, s)
	st := p.a.settings
	st.SidebarOrder = strings.Join(next, ",")
	p.a.changeSettings(st)
}

// sectionShown reports whether the sidebar shows the section: labels only
// while one is on some mail.
func (p *mailPage) sectionShown(s string) bool {
	return s != "labels" || slices.ContainsFunc(p.a.labels, func(l core.Label) bool { return l.Count > 0 })
}

// accountsNav is the sidebar's other-folders section; its header's menu adds an
// account or local archive (accountsMenu). It returns the header.
func (p *mailPage) accountsNav() ui.Element {
	c := ui.Current()
	a := p.a
	var head ui.Element
	wrap := ui.Column().Style(style.Width(style.Fill), style.Gap(ui.Untrack(c.Theme).Space(0.5)))
	wrap.Children(func() {
		head = kit.SidebarItem(kit.SidebarItemOpts{Muted: true, Open: live.Sig(&p.accountsOpen),
			Title: func() { ui.Text(i18n.T("mail.other_folders")).Style(style.SingleLine(true), style.Shrink(1)) },
			Group: func() {
				for _, acc := range topAccounts(a.accounts) {
					p.account(acc, 0)
				}
			}})
		p.dragTarget(head, mailTarget{
			keys: func(d mailDrag) []string {
				if p.canSpringOpenAccounts(d) {
					return []string{springAccountsSectionKey}
				}
				return nil
			},
			hover: func(d mailDrag) (string, springEntry) {
				if !p.accountsOpen && p.canSpringOpenAccounts(d) {
					return springAccountsSectionKey, springEntry{ptr: &p.accountsOpen}
				}
				return "", springEntry{}
			},
		})
	})
	return head
}

// inboxFolder returns accID's inbox folder, if loaded.
func (p *mailPage) inboxFolder(accID int64) (core.Folder, bool) {
	for _, f := range p.folders[accID] {
		if f.Role == "inbox" {
			return f, true
		}
	}
	return core.Folder{}, false
}

// topAccounts are the accounts attached to none (ADR 0066), or to one no
// longer there, in the accounts' order.
func topAccounts(accs []core.Account) []core.Account {
	var out []core.Account
	for _, acc := range accs {
		if acc.ParentID == 0 || !slices.ContainsFunc(accs, func(p core.Account) bool { return p.ID == acc.ParentID && p.ParentID == 0 }) {
			out = append(out, acc)
		}
	}
	return out
}

// childAccounts are the accounts the sidebar nests under account id, in
// the accounts' order (Account.Position): those attached to it, when it is
// top-level itself. A deeper chain, which UpdateAccount refuses but a
// database may hold, nests nothing, so topAccounts shows each account once.
func childAccounts(accs []core.Account, id int64) []core.Account {
	if !slices.ContainsFunc(accs, func(p core.Account) bool { return p.ID == id && p.ParentID == 0 }) {
		return nil
	}
	return attachedTo(accs, id)
}

// attachedTo are the accounts whose ParentID is id, however deep.
func attachedTo(accs []core.Account, id int64) []core.Account {
	var out []core.Account
	for _, acc := range accs {
		if acc.ParentID == id && acc.ID != id {
			out = append(out, acc)
		}
	}
	return out
}

// inboxRows are a mail account's inbox under All Inboxes, indent steps in,
// once its folders are loaded, and the mailboxes under that inbox one step
// further in.
func (p *mailPage) inboxRows(acc core.Account, indent float32) {
	if isArchive(acc) {
		return
	}
	f, ok := p.inboxFolder(acc.ID)
	if !ok {
		return
	}
	p.inboxAccountRow(acc, f, indent)
	for _, i := range p.a.mailboxIdentities(acc.ID) { // its identities' mailboxes (ADR 0052)
		p.mailboxRow(acc, i, indent+4)
	}
	p.simpleLoginRows(acc, indent+4)
	p.appleRelayRows(acc, indent+4) // Apple's private relay (ADR 0058)
}

// simpleLoginName is how the sidebar names a row of the SimpleLogin
// mailbox: "SimpleLogin" for the whole, an alias by its name or its
// address's local part.
func simpleLoginName(b core.SimpleLoginBox) string {
	if b.Alias == "" {
		return "SimpleLogin"
	}
	if b.Name != "" {
		return b.Name
	}
	local, _, _ := strings.Cut(b.Alias, "@")
	return local + "@"
}

// simpleLoginRows are the account's SimpleLogin mailbox (ADR 0053) under
// its inbox: one row for all of it, and while it or one of its aliases is
// shown, a row per alias that has mail there, one step further in.
func (p *mailPage) simpleLoginRows(acc core.Account, indent float32) {
	whole, ok := p.simpleLoginBox(acc.ID, "")
	if !ok {
		return
	}
	p.simpleLoginRow(acc, whole, indent)
	if a, _, ok := simpleLoginOf(p.view); !ok || a != acc.ID {
		return
	}
	for _, b := range p.simpleLogin {
		if b.AccountID == acc.ID && b.Alias != "" {
			p.simpleLoginRow(acc, b, indent+4)
		}
	}
}

// simpleLoginRow is a row of the SimpleLogin mailbox, with its unread count.
func (p *mailPage) simpleLoginRow(acc core.Account, b core.SimpleLoginBox, indent float32) {
	t := theme.Of()
	v := core.SimpleLoginView(acc.ID, b.Alias)
	on := p.viewShown(v)
	icon, label := "shield", i18n.Tf("mail.simplelogin.label", accountName(acc))
	if b.Alias != "" {
		icon, label = "at", i18n.Tf("mail.mailbox.label", b.Alias)
	}
	item := kit.SidebarItem(kit.SidebarItemOpts{
		Selected: on, Covered: p.viewEdit != nil, Muted: !on, Indent: indent,
		OnClick: func() { defer live.Bump(); p.a.navigate(Route{Page: PageMail, View: v}) },
	}).Label(label)
	p.sideStop(item, v)
	item.Children(func() {
		kit.SidebarIcon(item, icon, on)
		ui.Text(simpleLoginName(b)).Style(style.SingleLine(true), style.Grow(1), style.Shrink(1)).Role(ui.RoleNone)
		if b.Unread > 0 {
			kit.Text(strconv.Itoa(b.Unread), t.Text.Xs).Style(style.TextColor(t.Muted))
		}
	})
	item.ContextMenu(func(m *ui.Menu) {
		m.Item(i18n.T("mail.mark_all_read")).Disabled(b.Unread == 0).OnClick(func() {
			defer live.Bump()
			p.markViewAsRead(v)
		})
		if b.Alias == "" {
			m.Separator()
			for _, mode := range []struct{ mode, key string }{{core.MailboxAlso, "settings.simplelogin.mailbox.also"}, {core.MailboxOnly, "settings.simplelogin.mailbox.only"}, {core.MailboxOff, "settings.simplelogin.mailbox.off"}} {
				m.Item(i18n.T(mode.key)).Checked(p.a.sl.state.Mailbox == mode.mode).OnClick(func() {
					defer live.Bump()
					p.a.setSimpleLoginMailbox(mode.mode)
				})
			}
		}
		m.Separator()
		p.accountItems(m, acc, 0)
	})
}

// mailboxRow is an identity's mailbox (core.IdentityView) under its
// account's inbox, with its unread count.
func (p *mailPage) mailboxRow(acc core.Account, i core.Identity, indent float32) {
	t := theme.Of()
	v := core.IdentityView(i.ID)
	on := p.viewShown(v)
	name := mailboxName(i)
	unread := p.mailboxUnread[i.ID]
	item := kit.SidebarItem(kit.SidebarItemOpts{
		Selected: on, Covered: p.viewEdit != nil, Muted: !on, Indent: indent,
		OnClick: func() { defer live.Bump(); p.a.navigate(Route{Page: PageMail, View: v}) },
	}).Label(i18n.Tf("mail.mailbox.label", i.Email))
	p.sideStop(item, v)
	item.Children(func() {
		kit.SidebarIcon(item, "at", on)
		ui.Text(name).Style(style.SingleLine(true), style.Grow(1), style.Shrink(1)).Role(ui.RoleNone)
		if unread > 0 {
			kit.Text(strconv.Itoa(unread), t.Text.Xs).Style(style.TextColor(t.Muted))
		}
	})
	item.ContextMenu(func(m *ui.Menu) {
		m.Item(i18n.T("mail.mark_all_read")).Disabled(unread == 0).OnClick(func() {
			defer live.Bump()
			p.markViewAsRead(v)
		})
		m.Separator()
		p.accountItems(m, acc, 0)
	})
}

// inboxAccountRow is an account's inbox listed under All Inboxes, indent
// steps in.
func (p *mailPage) inboxAccountRow(acc core.Account, f core.Folder, indent float32) {
	t := theme.Of()
	name := accountName(acc)
	v := core.View{FolderID: f.ID}
	on := p.viewShown(v)
	item := kit.SidebarItem(kit.SidebarItemOpts{
		Selected: on, Covered: p.viewEdit != nil, Muted: !on, Indent: indent,
		OnClick: func() { defer live.Bump(); p.a.navigate(Route{Page: PageMail, View: v}) },
	}).Label(name + " · " + i18n.T("mail.folder.inbox"))
	p.folderDrop(item, sideFolder{Folder: f}, nil)
	p.sideStop(item, v)
	item.Children(func() {
		p.a.accountMark(acc)
		ui.Text(name).Style(style.SingleLine(true), style.Grow(1), style.Shrink(1)).Role(ui.RoleNone)
		if f.Unread > 0 {
			kit.Text(strconv.Itoa(f.Unread), t.Text.Xs).Style(style.TextColor(t.Muted))
		}
	})
	item.ContextMenu(func(m *ui.Menu) {
		m.Item(i18n.T("mail.mark_all_read")).Disabled(f.Unread == 0).OnClick(func() {
			defer live.Bump()
			p.markViewAsRead(v)
		})
		m.Separator()
		p.accountItems(m, acc, f.ID)
	})
}

// accountsMenu is the accounts header's own menu items: add an account, or a local archive.
func (p *mailPage) accountsMenu(m *ui.Menu) {
	m.Item(i18n.T("mail.add_account")).Icon(menuIcon("plus")).OnClick(func() {
		defer live.Bump()
		p.a.navigate(Route{Page: PageSettings})
		p.a.openAddAccount()
	})
	m.Item(i18n.T("mail.archive.new")).Icon(menuIcon("archive")).OnClick(func() {
		defer live.Bump()
		p.newArchive()
	})
}

// navItem is a view in the sidebar, with its icon and count.
func (p *mailPage) navItem(icon, label string, v core.View, count int) {
	t := theme.Of()
	on := p.viewShown(v)
	item := kit.SidebarItem(kit.SidebarItemOpts{Selected: on, Covered: p.viewEdit != nil, OnClick: func() { defer live.Bump(); p.a.navigate(Route{Page: PageMail, View: v}) }})
	if v.Unified == "inbox" {
		p.allInboxesDrop(item)
	}
	p.sideStop(item, v)
	item.Children(func() {
		kit.SidebarIcon(item, icon, on)
		ui.Text(label).Style(style.SingleLine(true), style.Grow(1), style.Shrink(1))
		if count > 0 {
			kit.Text(strconv.Itoa(count), t.Text.Xs).Style(style.TextColor(t.Muted))
		}
	})
	if v.Unified == "inbox" || v.Unified == "starred" {
		item.ContextMenu(func(m *ui.Menu) {
			switch v.Unified {
			case "inbox":
				m.Item(i18n.T("mail.mark_all_read")).Disabled(count == 0).OnClick(func() {
					defer live.Bump()
					p.markViewAsRead(v)
				})
			case "starred":
				m.Item(i18n.T("mail.mark_all_read")).Disabled(p.starredUnreadTotal == 0).OnClick(func() {
					defer live.Bump()
					p.markViewAsRead(v)
				})
			}
		})
	}
}

// viewShown is whether the mail page shows v; while results show, no view is.
func (p *mailPage) viewShown(v core.View) bool {
	return p.a.route.Page == PageMail && p.a.route.View == v && !p.searched
}

// account is an account's foldable row under Other folders, its provider's mark
// (badged while its sync is in trouble) and name over its folders (excluding
// inbox for mail accounts, whose inboxes sit directly under All Inboxes),
// indent steps in. The accounts attached to it (ADR 0066) follow its
// folders, each foldable the same way one step further in; folded, it
// counts their unread.
func (p *mailPage) account(acc core.Account, indent float32) {
	c := ui.Current()
	t := theme.Of()
	name := accountName(acc)
	_, hasInbox := p.inboxFolder(acc.ID)
	hideInbox := !isArchive(acc) && hasInbox
	var children []core.Account
	if indent == 0 {
		children = childAccounts(p.a.accounts, acc.ID)
	}
	open := p.accountOpen(acc.ID)
	count := ""
	if n := p.childrenUnread(children); !*open && n > 0 {
		count = strconv.Itoa(n)
	}
	accKey := springAccountKey(acc.ID)
	wrap := ui.Column().Style(style.Width(style.Fill), style.Gap(ui.Untrack(c.Theme).Space(0.5)))
	wrap.Children(func() {
		row := kit.SidebarItem(kit.SidebarItemOpts{Open: live.Sig(open), Indent: indent, Count: count,
			Title: func() {
				p.a.accountMark(acc) // as in the settings sidebar
				ui.Text(name).Style(style.SingleLine(true), style.Shrink(1), style.TextColor(t.Foreground))
			},
			Group: func() {
				hide := "" // the subtree of a folded folder
				for _, f := range sidebarFolders(acc.ID, p.folders[acc.ID]) {
					if hideInbox && f.Role == "inbox" {
						continue
					}
					if f.Role == "drafts" {
						p.accountLabelsNav(acc.ID, indent)
					}
					if hide != "" && strings.HasPrefix(f.key, hide) {
						continue
					}
					hide = ""
					fOpen := p.folderOpenState(acc.ID, f.key)
					if f.kids && !*fOpen {
						hide = f.key + "\x00"
					}
					f.depth += int(indent / 4)
					p.folderRow(f, fOpen)
				}
				for _, child := range children {
					p.account(child, indent+4)
				}
			}}).Label(name + " · " + i18n.T("mail.other_folders"))
		row.OnPress(p.sidePress)
		p.dragTarget(row, mailTarget{
			keys: func(d mailDrag) []string {
				var keys []string
				if p.canSpringOpenAccounts(d) {
					keys = append(keys, springAccountsSectionKey)
				}
				if p.canDragIntoAccount(d, acc.ID) {
					keys = append(keys, accKey)
				}
				return keys
			},
			hover: func(d mailDrag) (string, springEntry) {
				if !*open && p.canDragIntoAccount(d, acc.ID) {
					return accKey, springEntry{ptr: open, accID: acc.ID}
				}
				return "", springEntry{}
			},
		})
		row.ContextMenu(func(m *ui.Menu) { p.accountItems(m, acc, 0) })
	})
	p.saveAccountOpen(acc.ID)
}

// childrenUnread is the unread of attached accounts' folder rows, inboxes
// included, junk and trash aside. Folders with no row (Gmail's All Mail) and
// Starred hold mail the other rows count already, so they count nothing.
func (p *mailPage) childrenUnread(children []core.Account) int {
	n := 0
	for _, acc := range children {
		for _, f := range sidebarFolders(acc.ID, p.folders[acc.ID]) {
			if f.Role != "junk" && f.Role != "trash" && f.Role != "flagged" {
				n += f.Unread
			}
		}
	}
	return n
}

// accountItems are a sidebar menu's account entries: sync it now, or edit it
// in settings. A local archive's import into folderID instead of syncing.
func (p *mailPage) accountItems(m *ui.Menu, acc core.Account, folderID int64) {
	a, id, name := p.a, acc.ID, accountName(acc)
	if isArchive(acc) {
		p.archiveItems(m, acc, folderID)
	} else {
		m.Item(i18n.Tf("mail.account_sync", name)).Disabled(a.syncBusy(id)).OnClick(func() { defer live.Bump(); a.syncNow(id) })
	}
	m.Item(i18n.Tf("mail.account_edit", name)).OnClick(func() {
		defer live.Bump()
		a.navigate(Route{Page: PageSettings, Settings: accountRoute(id)})
	})
}

// folderKey names a user folder of an account by its path, folded or not.
type folderKey struct {
	acc  int64
	path string
}

// folderRow is a folder's row, indented a step per level; a parent's chevron
// folds it, and folded it counts the unread under it too. Junk and Trash show
// no count.
func (p *mailPage) folderRow(f sideFolder, open *bool) {
	t := theme.Of()
	v := core.View{FolderID: f.ID}
	if f.Role == "drafts" && f.ID == 0 {
		v = localDrafts(f.AccountID)
	}
	if f.Role == "flagged" {
		v = accountStarred(f.AccountID)
	}
	real := f.ID != 0 || f.Role != ""
	on := real && p.viewShown(v)
	toggle := func() {
		*open = !*open
		p.saveFolderOpen(f.AccountID, f.key, *open)
	}
	click := func() { p.a.navigate(Route{Page: PageMail, View: v}) }
	if !real {
		click = toggle
	}
	item := kit.SidebarItem(kit.SidebarItemOpts{Selected: on, Covered: p.viewEdit != nil, Muted: !on, Indent: 4 * float32(f.depth), OnClick: live.H(click)})
	p.folderDrop(item, f, open)
	if real {
		p.sideStop(item, v)
	} else {
		item.OnPress(p.sidePress)
	}
	item.Children(func() {
		kit.SidebarIcon(item, cmp.Or(folderIcons[f.Role], "folder"), on)
		ui.Text(f.name).Style(style.SingleLine(true), style.Grow(1), style.Shrink(1))
		n := f.Unread
		if f.kids && !*open {
			n = f.sum
		}
		if n > 0 && f.Role != "junk" && f.Role != "trash" {
			kit.Text(strconv.Itoa(n), t.Text.Xs).Style(style.TextColor(t.Muted))
		}
		if f.kids {
			ch, label := kit.Chevron(live.F(func() bool { return *open }), theme.IconXs), "mail.folder.expand"
			if *open {
				label = "mail.folder.collapse"
			}
			if real { // the row opens the folder; the chevron folds it
				ch.OnPress(p.sidePress).OnClick(live.H(toggle)).Label(i18n.Tf(label, f.name))
			}
		}
	})
	item.ContextMenu(func(m *ui.Menu) {
		if real && f.Role != "drafts" && f.Role != "sent" { // a path-only parent is no folder to act on
			switch f.Role {
			case "trash":
				total := f.Total
				if f.kids && !*open {
					total = f.totalSum
				}
				why := p.a.unsupported(f.AccountID, backend.FeaturePurge)
				m.Item(i18n.T("mail.empty_trash")).Disabled(total == 0 || why != "").Subtitle(why).OnClick(func() {
					defer live.Bump()
					p.confirmEmptyFolder(f.ID, "trash", f.AccountID)
				})
			case "junk":
				total := f.Total
				if f.kids && !*open {
					total = f.totalSum
				}
				why := p.a.unsupported(f.AccountID, backend.FeaturePurge)
				m.Item(i18n.T("mail.empty_spam")).Disabled(total == 0 || why != "").Subtitle(why).OnClick(func() {
					defer live.Bump()
					p.confirmEmptyFolder(f.ID, "junk", f.AccountID)
				})
			case "flagged":
				unread := p.starredUnread[f.AccountID]
				m.Item(i18n.T("mail.mark_all_read")).Disabled(unread == 0).OnClick(func() {
					defer live.Bump()
					p.markViewAsRead(core.View{Unified: fmt.Sprintf("starred:%d", f.AccountID)})
				})
			default:
				unread := f.Unread
				if f.kids && !*open {
					unread = f.sum
				}
				m.Item(i18n.T("mail.mark_all_read")).Disabled(unread == 0).OnClick(func() {
					defer live.Bump()
					p.markViewAsRead(core.View{FolderID: f.ID})
				})
			}
			if f.ID != 0 && f.Role == "" && p.a.isArchiveID(f.AccountID) {
				p.localFolderItems(m, f)
			}
			m.Separator()
		}
		if acc, ok := p.a.accountByID(f.AccountID); ok {
			target := int64(0) // an archive imports into the folder, else its inbox
			if f.Role == "" || f.Role == "inbox" {
				target = f.ID
			}
			p.accountItems(m, acc, target)
		}
	})
}

// folderOpenState is whether a user folder's children show in the sidebar:
// as the user left it (Settings.SidebarFoldersClosed), else open.
func (p *mailPage) folderOpenState(accID int64, path string) *bool {
	open := path == "" || !slices.Contains(p.a.settings.SidebarFoldersClosed[accID], path)
	return boolAt(p.folderOpen, folderKey{accID, path}, open)
}

// saveFolderOpen saves a user folder's fold in Settings.SidebarFoldersClosed;
// open is the default, so only folded paths are stored.
func (p *mailPage) saveFolderOpen(accID int64, path string, open bool) {
	if path == "" {
		return
	}
	cur := p.a.settings.SidebarFoldersClosed[accID]
	wasClosed := slices.Contains(cur, path)
	if wasClosed == !open {
		return
	}
	st := p.a.settings
	st.SidebarFoldersClosed = maps.Clone(st.SidebarFoldersClosed)
	if st.SidebarFoldersClosed == nil {
		st.SidebarFoldersClosed = map[int64][]string{}
	}
	next := slices.Clone(cur)
	if open {
		next = slices.DeleteFunc(next, func(s string) bool { return s == path })
	} else {
		next = append(next, path)
		slices.Sort(next)
	}
	if len(next) == 0 {
		delete(st.SidebarFoldersClosed, accID)
	} else {
		st.SidebarFoldersClosed[accID] = next
	}
	if len(st.SidebarFoldersClosed) == 0 {
		st.SidebarFoldersClosed = nil
	}
	p.a.changeSettings(st)
}

// accountOpen is whether an account's folders show in the sidebar: as the
// user left them (Settings.SidebarAccountsOpen), else only the first account's do.
func (p *mailPage) accountOpen(id int64) *bool {
	open, ok := p.a.settings.SidebarAccountsOpen[id]
	if !ok {
		open = len(p.a.accounts) > 0 && p.a.accounts[0].ID == id
	}
	return boolAt(p.accOpen, id, open)
}

// saveAccountOpen saves an account's fold once its row changes it; the
// row's first frame only notes what it starts as.
func (p *mailPage) saveAccountOpen(id int64) {
	open := *p.accOpen[id]
	seen, ok := p.accOpenSeen[id]
	p.accOpenSeen[id] = open
	if !ok || seen == open {
		return
	}
	st := p.a.settings
	st.SidebarAccountsOpen = maps.Clone(st.SidebarAccountsOpen)
	if st.SidebarAccountsOpen == nil {
		st.SidebarAccountsOpen = map[int64]bool{}
	}
	st.SidebarAccountsOpen[id] = open
	p.a.changeSettings(st)
}

// accountLabelsOpen is whether an account's labels show in the sidebar; default false.
func (p *mailPage) accountLabelsOpen(id int64) *bool {
	return boolAt(p.accLabelsOpen, id, false)
}

// accountLabelsNav is an account's foldable label group in the sidebar, placed
// between flagged and drafts.
func (p *mailPage) accountLabelsNav(accID int64, indent float32) {
	labels := p.a.AccountLabels(accID)
	hasLabels := slices.ContainsFunc(labels, func(l core.Label) bool { return l.Count > 0 })
	viewInAccount := p.a.route.Page == PageMail && p.a.route.View.AccountID == accID && p.a.route.View.LabelID != 0
	if !hasLabels && !viewInAccount {
		return
	}
	t := theme.Of()
	open := p.accountLabelsOpen(accID)
	totalUnread := 0
	for _, l := range labels {
		totalUnread += l.Unread
	}
	count := ""
	if !*open && totalUnread > 0 {
		count = strconv.Itoa(totalUnread)
	}
	kit.SidebarItem(kit.SidebarItemOpts{Open: live.Sig(open), Indent: 4 + indent, Count: count,
		Title: func() {
			ui.Icon(icons.Get("tag")).Style(style.Width(theme.Icon), style.Height(theme.Icon)).Style(style.NoShrink(true), style.TextColor(t.Muted))
			ui.Text(i18n.T("mail.labels")).Style(style.TextColor(t.Muted), style.SingleLine(true), style.Shrink(1))
		},
		Group: func() {
			for _, l := range labels {
				if l.Count == 0 {
					continue
				}
				v := core.View{AccountID: accID, LabelID: l.ID}
				on := p.viewShown(v)
				item := kit.SidebarItem(kit.SidebarItemOpts{Selected: on, Covered: p.viewEdit != nil, Muted: !on, Indent: 8 + indent, OnClick: func() { defer live.Bump(); p.a.navigate(Route{Page: PageMail, View: v}) }})
				p.sideStop(item, v)
				item.Children(func() {
					ui.Icon(icons.Get("label-"+l.Icon)).Style(style.Width(theme.Icon), style.Height(theme.Icon)).Style(style.TextColor(t.Label(l.Color).Text))
					ui.Text(l.Name).Style(style.SingleLine(true), style.Grow(1), style.Shrink(1))
					if l.Unread > 0 {
						kit.Text(strconv.Itoa(l.Unread), t.Text.Xs).Style(style.TextColor(t.Muted))
					}
				})
			}
		}}).OnPress(p.sidePress)
}

// mailDrag is one or more mail list rows being dragged onto a sidebar folder.
type mailDrag struct {
	rows     []mailItem
	fromView core.View
	searched bool
	saved    bool
}

// dragItemAccount is the owning account of a dragged row, or 0 when unknown.
func (p *mailPage) dragItemAccount(d mailDrag, it mailItem) int64 {
	if it.AccountID != 0 {
		return it.AccountID
	}
	if it.Msg.FolderID != 0 {
		return p.accountOf(it.Msg.FolderID)
	}
	if d.searched {
		return 0
	}
	return p.viewAccount(d.fromView)
}

func messageSolelyIn(it mailItem, folderID int64) bool {
	if it.Thread {
		return false
	}
	if len(it.Msg.FolderIDs) > 0 {
		return len(it.Msg.FolderIDs) == 1 && it.Msg.FolderIDs[0] == folderID
	}
	return it.Msg.FolderID == folderID
}

// folderDroppable reports whether f is a real folder that can receive moved mail.
func folderDroppable(f core.Folder) bool {
	return f.ID != 0 && f.Role != "drafts" && f.Role != "sent" && f.Role != "flagged"
}

// canDropOnFolder reports whether d may drop onto folder f: f must be a real
// writable folder of the same account, not already the view's folder, and the
// account must support moving mail.
func (p *mailPage) canDropOnFolder(d mailDrag, f core.Folder) bool {
	if len(d.rows) == 0 || !folderDroppable(f) {
		return false
	}
	if !d.searched && d.fromView.FolderID == f.ID {
		return false
	}
	if !d.searched && d.fromView.Unified == "inbox" && f.Role == "inbox" {
		return false
	}
	if p.a.unsupported(f.AccountID, backend.FeatureMove) != "" {
		return false
	}
	allAlreadyThere := true
	for _, it := range d.rows {
		if acc := p.dragItemAccount(d, it); acc != 0 && acc != f.AccountID {
			return false
		}
		if !messageSolelyIn(it, f.ID) {
			allAlreadyThere = false
		}
	}
	return !allAlreadyThere
}

// canDropOnAllInboxes reports whether d may drop onto the unified All Inboxes
// row, moving each item to its own account's Inbox.
func (p *mailPage) canDropOnAllInboxes(d mailDrag) bool {
	if len(d.rows) == 0 {
		return false
	}
	if !d.searched && d.fromView.Unified == "inbox" {
		return false
	}
	if !d.searched && d.fromView.FolderID != 0 {
		if cur, ok := p.folder(d.fromView.FolderID); ok && cur.Role == "inbox" {
			return false
		}
	}
	allAlreadyInInbox := true
	for _, it := range d.rows {
		acc := p.dragItemAccount(d, it)
		if acc == 0 {
			allAlreadyInInbox = false
			continue
		}
		inbox, ok := p.inboxFolder(acc)
		if !ok || p.a.unsupported(acc, backend.FeatureMove) != "" {
			return false
		}
		if !messageSolelyIn(it, inbox.ID) {
			allAlreadyInInbox = false
		}
	}
	return !allAlreadyInInbox
}

// dropLeavesView reports whether moving d to target removes its rows from d.fromView.
func (p *mailPage) dropLeavesView(d mailDrag, target core.Folder) bool {
	if d.searched {
		return false
	}
	if d.fromView.FolderID != 0 || d.fromView.Unified == "inbox" {
		return true
	}
	if d.saved {
		return target.Role == "archive" || target.Role == "trash" || target.Role == "junk"
	}
	return d.fromView.LabelID != 0 && (target.Role == "trash" || target.Role == "junk")
}

// dropOnFolder moves dragged rows d into folder f.
func (p *mailPage) dropOnFolder(d mailDrag, f core.Folder) {
	p.spring.closeAll(p)
	leaves := p.dropLeavesView(d, f)
	if f.Role == "archive" {
		// Only a folder view other than Inbox (a rescue from Trash, Junk or a
		// custom folder) moves plainly; every other view archives as Archive does.
		archiveIntent := d.saved || d.searched || d.fromView.FolderID == 0
		if !archiveIntent {
			if src, ok := p.folder(d.fromView.FolderID); ok && src.Role == "inbox" {
				archiveIntent = true
			}
		}
		if archiveIntent {
			if d.saved {
				p.archiveThreads(d.rows)
			} else {
				p.batchView(d.fromView, "archive", d.rows, d.searched || d.saved, d.saved, f.ID, leaves)
			}
			if leaves && d.fromView == p.view && d.searched == p.searched {
				p.advance(d.rows)
			}
			return
		}
	}
	p.batchView(d.fromView, "move", d.rows, d.searched || d.saved, d.saved, f.ID, leaves)
	if leaves && d.fromView == p.view && d.searched == p.searched {
		p.advance(d.rows)
	}
}

// dropOnAllInboxes moves dragged rows d to each message's own account Inbox.
func (p *mailPage) dropOnAllInboxes(d mailDrag) {
	p.spring.closeAll(p)
	leaves := p.dropLeavesView(d, core.Folder{Role: "inbox"})
	p.batchView(d.fromView, "inbox", d.rows, d.searched || d.saved, d.saved, 0, leaves)
	if leaves && d.fromView == p.view && d.searched == p.searched {
		p.advance(d.rows)
	}
}

// folderDrop makes a sidebar folder row accept dragged mail (when droppable),
// keep its spring-opened ancestors open while hovering, and spring itself open
// if it is a collapsed parent folder.
func (p *mailPage) folderDrop(item ui.Element, f sideFolder, open *bool) {
	droppable := folderDroppable(f.Folder)
	p.dragTarget(item, mailTarget{
		keys: func(d mailDrag) []string {
			if open == nil {
				return nil
			}
			var keys []string
			if p.canSpringOpenAccounts(d) {
				keys = append(keys, springAccountsSectionKey)
			}
			if p.canDragIntoAccount(d, f.AccountID) {
				keys = append(keys, folderSpringKeys(f)...)
			}
			return keys
		},
		hover: func(d mailDrag) (string, springEntry) {
			if open != nil && f.kids && !*open && p.canDragIntoAccount(d, f.AccountID) {
				return springFolderKey(f.AccountID, f.key), springEntry{ptr: open}
			}
			return "", springEntry{}
		},
		canDrop: func(d mailDrag) bool { return droppable && p.canDropOnFolder(d, f.Folder) },
		drop:    func(d mailDrag) { p.dropOnFolder(d, f.Folder) },
	})
}

// allInboxesDrop makes the unified All Inboxes row accept dragged mail.
func (p *mailPage) allInboxesDrop(item ui.Element) {
	p.dragTarget(item, mailTarget{canDrop: p.canDropOnAllInboxes, drop: p.dropOnAllInboxes})
}

const (
	springOpenDelay          = 500 * time.Millisecond
	springCloseDelay         = 250 * time.Millisecond
	springAccountsSectionKey = "section:accounts"
)

func springAccountKey(accID int64) string {
	return "acc:" + strconv.FormatInt(accID, 10)
}

func springFolderKey(accID int64, path string) string {
	return "folder:" + strconv.FormatInt(accID, 10) + ":" + path
}

type springEntry struct {
	ptr   *bool
	accID int64 // non-zero for an account row (keeps accOpenSeen in sync)
}

// sidebarSpring tracks sidebar groups and parent folders temporarily opened
// while a mail drag hovers over them, closing them again when the drag moves
// off them and their children or ends.
type sidebarSpring struct {
	opened     map[string]springEntry
	closeStops map[string]func()

	pendingKey string
	openStop   func()

	active map[string]int // the keys the rows a drag is over keep open, by how many rows
}

// enter is a drag coming over a row keeping keys open; hover, when not "",
// is the closed group the row springs open, entry its fold.
func (s *sidebarSpring) enter(p *mailPage, keys []string, hover string, entry springEntry) {
	if s.active == nil {
		s.active = map[string]int{}
	}
	for _, k := range keys {
		s.active[k]++
	}
	if hover != "" && hover != s.pendingKey {
		if s.openStop != nil {
			s.openStop()
		}
		s.pendingKey = hover
		s.openStop = p.a.after(springOpenDelay, func() {
			if s.pendingKey != hover {
				return
			}
			s.pendingKey, s.openStop = "", nil
			if *entry.ptr {
				return
			}
			*entry.ptr = true
			if entry.accID != 0 {
				p.accOpenSeen[entry.accID] = true
			}
			if s.opened == nil {
				s.opened = map[string]springEntry{}
			}
			s.opened[hover] = entry
			live.Bump()
		})
	}
	s.settle(p)
}

// leave is the drag leaving the row enter was told of.
func (s *sidebarSpring) leave(p *mailPage, keys []string, hover string) {
	for _, k := range keys {
		if s.active[k]--; s.active[k] <= 0 {
			delete(s.active, k)
		}
	}
	if hover != "" && hover == s.pendingKey {
		if s.openStop != nil {
			s.openStop()
			s.openStop = nil
		}
		s.pendingKey = ""
	}
	s.settle(p)
}

// settle closes, after springCloseDelay, what sprang open and no row the
// drag is over keeps open.
func (s *sidebarSpring) settle(p *mailPage) {
	for key, entry := range s.opened {
		if s.active[key] > 0 {
			if stop := s.closeStops[key]; stop != nil {
				stop()
				delete(s.closeStops, key)
			}
			continue
		}
		if s.closeStops[key] != nil {
			continue
		}
		if s.closeStops == nil {
			s.closeStops = map[string]func(){}
		}
		k, e := key, entry
		s.closeStops[k] = p.a.after(springCloseDelay, func() {
			delete(s.closeStops, k)
			if _, ok := s.opened[k]; !ok {
				return
			}
			delete(s.opened, k)
			*e.ptr = false
			if e.accID != 0 {
				p.accOpenSeen[e.accID] = false
			}
			live.Bump()
		})
	}
}

func (s *sidebarSpring) closeAll(p *mailPage) {
	if s.openStop != nil {
		s.openStop()
		s.openStop = nil
	}
	s.pendingKey = ""
	clear(s.active)
	for k, stop := range s.closeStops {
		stop()
		delete(s.closeStops, k)
	}
	for k, e := range s.opened {
		*e.ptr = false
		if e.accID != 0 {
			p.accOpenSeen[e.accID] = false
		}
		delete(s.opened, k)
	}
}

// mailTarget is what a sidebar row does with dragged mail: the spring keys
// it keeps open, the closed group it springs open (hover, entry; "" none),
// and whether it takes the mail and what dropping it does.
type mailTarget struct {
	keys    func(d mailDrag) []string
	hover   func(d mailDrag) (string, springEntry)
	canDrop func(d mailDrag) bool
	drop    func(d mailDrag)
}

// dragTarget makes row take dragged mail as t says: while it is over the
// row, the row shows the drop look where it takes it, else the spring look
// where it springs a group open.
func (p *mailPage) dragTarget(row ui.Element, t mailTarget) {
	look := ui.NewSignal(0) // 0 none, 1 spring, 2 drop
	var keys []string
	hover := ""
	row.OnDragOver(func(d mailDrag, over bool) {
		if keys != nil || hover != "" {
			p.spring.leave(p, keys, hover)
			keys, hover = nil, ""
		}
		if !over {
			look.Set(0)
			return
		}
		var entry springEntry
		if t.keys != nil {
			keys = t.keys(d)
		}
		if t.hover != nil {
			hover, entry = t.hover(d)
		}
		p.spring.enter(p, keys, hover, entry)
		switch {
		case t.canDrop != nil && t.canDrop(d):
			look.Set(2)
		case hover != "":
			look.Set(1)
		default:
			look.Set(0)
		}
	})
	// A row made anew under the drag (the sidebar is a Page) hears no leave:
	// its going lets go of its keys. The group it springs open keeps its
	// wait: the row in its place, under a pointer held still, hears no enter.
	ui.OnCleanup(func() {
		if keys != nil {
			p.spring.leave(p, keys, "")
			keys, hover = nil, ""
		}
	})
	row.OnDrop(func(d mailDrag, _ ui.Point) {
		look.Set(0)
		if t.canDrop != nil && t.canDrop(d) {
			defer live.Bump()
			t.drop(d)
		}
	})
	row.Style(s.When(func() bool { return look.Get() == 1 }, kit.SidebarSpringLook()), s.When(func() bool { return look.Get() == 2 }, kit.SidebarDropLook()))
}

// canDragIntoAccount reports// canDragIntoAccount reports whether d's items can move within account accID.
func (p *mailPage) canDragIntoAccount(d mailDrag, accID int64) bool {
	if len(d.rows) == 0 || p.a.unsupported(accID, backend.FeatureMove) != "" {
		return false
	}
	for _, it := range d.rows {
		if acc := p.dragItemAccount(d, it); acc != 0 && acc != accID {
			return false
		}
	}
	return true
}

// canSpringOpenAccounts reports whether Other folders holds any account d can move into.
func (p *mailPage) canSpringOpenAccounts(d mailDrag) bool {
	if len(d.rows) == 0 {
		return false
	}
	for _, acc := range p.a.accounts {
		if p.canDragIntoAccount(d, acc.ID) {
			return true
		}
	}
	return false
}

// folderSpringKeys are f's enclosing sidebar section, account, and parent
// folders, so none of them spring closed while dragging over f.
func folderSpringKeys(f sideFolder) []string {
	keys := []string{springAccountsSectionKey, springAccountKey(f.AccountID)}
	if f.key == "" {
		return keys
	}
	for i := 0; i < len(f.key); i++ {
		if f.key[i] == 0 {
			keys = append(keys, springFolderKey(f.AccountID, f.key[:i]))
		}
	}
	if f.kids {
		keys = append(keys, springFolderKey(f.AccountID, f.key))
	}
	return keys
}

// boolAt is m[k], first set to def: a pointer that outlives the frame, as kit.Collapsible needs.
func boolAt[K comparable](m map[K]*bool, k K, def bool) *bool {
	if m[k] == nil {
		m[k] = &def
	}
	return m[k]
}

// compose starts a new draft from the view's account, else the default
// one, and opens it in a compose window.
func (p *mailPage) compose() {
	p.newDraft(func(d core.Draft) { p.a.plat.OpenCompose(d.ID) })
}

// newDraft starts a new draft from the viewed account, else the default or
// first one, and hands it to then.
func (p *mailPage) newDraft(then func(core.Draft)) {
	a := p.a
	acc := p.viewAccount(a.route.View)
	if acc == 0 || a.isArchiveID(acc) {
		acc = a.defaultAccount()
	}
	if acc == 0 {
		return
	}
	var d core.Draft
	a.do(func(ctx context.Context) (err error) {
		d, err = a.svc.NewDraft(ctx, acc, "new", 0)
		return err
	}, func(err error) {
		if err != nil {
			a.toastErr(err)
			return
		}
		then(d)
	})
}

// Keep sidebarHead outside the list's live rebuild so a refresh between press
// and release preserves the page switch click. On splitChrome platforms
// (Windows/Linux), the switch lives in the context bar above the sidebar.
func (a *App) sidebarHead() {
	c := ui.Current()
	if splitChrome() {
		return
	}
	th := ui.Untrack(c.Theme)
	ui.Row().Style(style.Padding(0, sidebarInset(), th.Space(3), 0)).Children(func() { a.pageSwitch() })
}
