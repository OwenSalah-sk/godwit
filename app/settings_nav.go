package app

import (
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// settingsNav is the Settings sidebar's page groups under the accounts, in
// order: each group's title (a catalog key; "" for the last, which has none)
// and its pages' Route.Settings keys.
var settingsNav = []struct {
	title string
	pages []string
}{
	{"settings.app", []string{"general", "signatures", "labels", "rules", "storage", "shortcuts"}},
	{"settings.group.ai", []string{"models", "features", "skills", "mcp", "plugins", "clients"}},
	{"settings.privacy", privacyPages},
	{"", []string{"labs", "about"}},
}

// privacyPages are the pages of 隐私与安全.
var privacyPages = []string{"masking", "security", "images", "simplelogin", "network", "blocked"}

func isPrivacyPage(sec string) bool { return slices.Contains(privacyPages, sec) }

// settingsPages are the pages' names (catalog keys) and sidebar icons, the
// line style of each; the selected row shows its fill style where it has one.
var settingsPages = map[string]struct{ title, icon string }{
	"general":     {"settings.general", "settings"},
	"signatures":  {"settings.signatures", "quill-pen"},
	"labels":      {"settings.labels", "tag"},
	"rules":       {"settings.rules", "filter"},
	"storage":     {"settings.storage", "pie-chart-2"},
	"shortcuts":   {"settings.shortcuts", "keyboard"},
	"models":      {"settings.ai.tab.models", "brain-4"},
	"features":    {"settings.ai", "sparkles"},
	"skills":      {"settings.ext.sec.skills", "file-pen"},
	"mcp":         {"settings.mcp", "cpu"},
	"plugins":     {"settings.plugins", "puzzle"},
	"clients":     {"settings.ai.tab.apps", "component"},
	"masking":     {"settings.masking", "eye-off"},
	"security":    {"settings.security", "shield-check"},
	"images":      {"settings.remote_images", "image-off"},
	"simplelogin": {"settings.simplelogin", "shield"},
	"network":     {"settings.network", "globe"},
	"blocked":     {"settings.blocked", "mail-forbid"},
	"labs":        {"settings.labs", "flask"},
	"about":       {"settings.about", "info"},
}

// appSections are the app pages' keys, in the sidebar's order.
var appSections = func() (all []string) {
	for _, g := range settingsNav {
		all = append(all, g.pages...)
	}
	return all
}()

// legacySettingsRoutes are the keys of pages that were split into several: a
// route saved or linked with one opens the first of its pages.
var legacySettingsRoutes = map[string]string{"extensions": "skills", "privacy": "masking"}

// pageName is the name of the app page sec, as its sidebar row and title show it.
func pageName(sec string) string {
	if pg, ok := settingsPages[sec]; ok {
		return i18n.T(pg.title)
	}
	return i18n.T("settings." + sec)
}

// settingsParent is the sidebar page that the page sec belongs to: a
// signature is a page of 签名, 脱敏记录 one of 隐私脱敏, AI 工具能访问的邮件
// one of 接入 AI 应用, an account's breakdown one of 空间占用.
func settingsParent(sec string) string {
	switch {
	case strings.HasPrefix(sec, "signature:"):
		return "signatures"
	case strings.HasPrefix(sec, "storage:"), sec == "cleanup":
		return "storage"
	case sec == "masklog":
		return "masking"
	case sec == "mcpscope":
		return "clients"
	}
	return sec
}

// showsSkills reports whether the page open lists the skills, which a skill
// event changes.
func (p *settingsPage) showsSkills() bool {
	sec, _ := p.section()
	return sec == "skills" || sec == "plugins"
}

// Breadcrumb names the sub-page open and the page it belongs to; ok is false
// on a page of the sidebar.
func (p *settingsPage) Breadcrumb() (parent, current string, ok bool) {
	sec, _ := p.section()
	switch {
	case sec == "masklog":
		return pageName("masking"), i18n.T("settings.masking.log"), true
	case sec == "mcpscope":
		return pageName("clients"), i18n.T("settings.mcp_scope"), true
	case sec == "plugins" && p.ext.onDirectory && p.ext.reg.On:
		return pageName("plugins"), i18n.T("settings.ext.directory"), true
	case sec == "rules" && p.rules.editing:
		return pageName("rules"), p.rules.editorTitle(), true
	}
	if sig, ok := p.shownSignature(sec); ok {
		return pageName("signatures"), sig.Name, true
	}
	if acc, ok := p.storage.account(sec); ok {
		return pageName("storage"), accountAddr(acc), true
	}
	if sec == "cleanup" {
		return pageName("storage"), pageName(sec), true
	}
	return "", "", false
}

// BreadcrumbUp is the breadcrumb's parent, clicked: up from the subpage open.
// A signature, 脱敏记录, AI 工具能访问的邮件 or an account's breakdown of
// 空间占用 is a route of its own, and the history knows no way to its parent
// (a signature opened from a link, say), so this goes there; the plugin
// directory and the rule editor close in place.
func (p *settingsPage) BreadcrumbUp() {
	sec, _ := p.section()
	switch sec {
	case "plugins":
		p.ext.onDirectory = false
	case "rules":
		p.rules.closeEditor()
	default:
		p.a.navigate(Route{Page: PageSettings, Settings: settingsParent(sec)})
	}
}

// pageIcon is a page row's icon: muted in the line style; selected, in the
// foreground's fill style (the line style where the icon has none).
func pageIcon(icon string, selected bool) {
	t := theme.Of()
	svg, color := icons.Get(icon), t.Muted
	if selected {
		svg, color = icons.FillOr(icon), t.Foreground
	}
	ui.Icon(svg).Style(s.Width(theme.Icon), s.Height(theme.Icon)).Style(s.TextColor(color))
}

// Sidebar: the accounts group (mail accounts and address books with no mail
// account, each with its mark, a status dot and what it syncs, and 添加账户
// in its title), then the pages, a group each. A search keeps the pages that
// match. Keep the search field and scroll view mounted, and don't replace
// a hovered or pressed page when a sync changes an account's badge.
func (p *settingsPage) Sidebar() {
	c := ui.Current()
	a := p.a
	t, th := theme.Of(), ui.Untrack(c.Theme)
	a.sidebarScroll(func() {
		if !splitChrome() {
			p.searchField()
		}
		type nav struct{ query, cur string }
		live.On(func() nav {
			sec, _ := p.section()
			return nav{p.query, settingsParent(sec)}
		}, func(n nav) {
			cur := n.cur
			sidebarRowsOn(func() uint64 {
				return p.accountsKey(n.query, cur)
			}, func(press func(bool)) {
				// An account rename can change which rows match the same query.
				if hit := p.matching(n.query); hit.accounts {
					p.accountsGroup(hit, cur, press)
				}
			})
			hit := p.matching(n.query)
			for _, g := range settingsNav {
				pages := slices.DeleteFunc(slices.Clone(g.pages), func(sec string) bool { return !slices.Contains(hit.apps, sec) })
				if len(pages) == 0 {
					continue
				}
				column := ui.Column().Style(s.Width(s.Fill), s.Gap(th.Space(0.5)))
				if g.title == "" {
					column.Style(s.Padding(th.Space(2), 0, 0, 0))
				}
				column.Children(func() {
					if g.title != "" {
						kit.Text(i18n.T(g.title), t.Text.Xs).Style(s.TextColor(t.Muted)).Style(s.Padding(th.Space(3), th.Space(2), th.Space(1), th.Space(2)))
					}
					for _, sec := range pages {
						b := kit.SidebarItem(kit.SidebarItemOpts{Selected: sec == cur, OnClick: func() { defer live.Bump(); a.navigate(Route{Page: PageSettings, Settings: sec}) }})
						b.Children(func() {
							pageIcon(settingsPages[sec].icon, sec == cur)
							ui.Text(pageName(sec))
						})
					}
				})
			}
		})
	})
}

// accountsGroup is the sidebar's accounts: a title with 添加账户 at its end,
// then a row per account or address book, dragged to reorder.
func (p *settingsPage) accountsGroup(hit searchHit, cur string, press func(bool)) {
	c := ui.Current()
	a := p.a
	t, th := theme.Of(), ui.Untrack(c.Theme)
	gap := th.Space(0.5) // the sidebar column's
	ui.Column().Style(s.Width(s.Fill), s.Gap(gap)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Padding(gap, 0, gap, th.Space(2))).Children(func() { // the button's height makes the title's
			kit.Text(i18n.T("settings.accounts"), t.Text.Xs).Style(s.TextColor(t.Muted)).Style(s.Grow(1))
			kit.IconButton("plus", i18n.T("settings.add_account"), kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeXs}).OnPress(press).OnClick(live.H(a.openAddAccount))
		})
		entries := a.accountEntries()
		entry := func(e accountEntry) {
			route := accountRoute(e.key().Account)
			if e.ab != nil {
				route = addressBookRoute(e.ab.ID)
			}
			p.entryRow(e, route == cur, route, press)
		}
		if n := len(entries); hit.email == "" && n > 1 { // dragged to reorder; not while a search hides some
			reorderList(a.accountEntries, accountEntry.key, accountEntry.name, p.moveEntry, func(e accountEntry, i, _ int) {
				ui.Column().Style(s.Width(s.Fill), s.Padding(0, 0, gap, 0)).Children(func() { entry(e) })
			}).RowHeight(th.Space(11) + gap).Style(s.Width(s.Fill))
			return
		}
		for _, e := range entries {
			if hit.email == "" || e.acc != nil && accountMatches(*e.acc, hit.email) || e.ab != nil && strings.Contains(strings.ToLower(e.ab.Name), hit.email) {
				entry(e)
			}
		}
	})
}

// accountsKey sums up what accountsGroup reads as it is made so unrelated Bumps
// leave the accounts list (and its scroll height) mounted.
func (p *settingsPage) accountsKey(query, cur string) uint64 {
	a := p.a
	var h sideSum
	h.reset()
	h.str(i18n.Language())
	hit := p.matching(query)
	h.bool(hit.accounts)
	h.str(hit.email)
	entries := a.accountEntries()
	h.int(int64(len(entries)))
	for _, e := range entries {
		k := e.key()
		h.int(k.Account)
		h.int(k.AddressBook)
		if acc := e.acc; acc != nil {
			h.bool(accountRoute(k.Account) == cur)
			h.str(accountName(*acc))
			h.bool(isArchive(*acc))
			h.str(acc.Icon)
			h.str(acc.Provider)
			h.str(acc.Kind)
			level := a.syncHealth(*acc).level
			h.bool(level == syncAction)
			h.bool(level == syncRetrying)
			icon, ok := a.customIcons[acc.ID]
			h.bool(ok && icon.key == acc.Icon && icon.img != nil)
			if ab, ok := a.linkedBook(acc.ID); ok {
				h.bool(true)
				h.int(ab.ID)
				abAction, abRetrying := abTrouble(ab)
				h.bool(abAction)
				h.bool(abRetrying)
			} else {
				h.bool(false)
			}
		} else {
			h.bool(addressBookRoute(k.AddressBook) == cur)
			h.str(e.ab.Name)
			h.str(abKind(*e.ab))
			h.str(e.ab.Preset)
			abAction, abRetrying := abTrouble(*e.ab)
			h.bool(abAction)
			h.bool(abRetrying)
		}
	}
	return h.sum()
}
