package app

import (
	"fmt"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// searchFilters are the chips under the search box. The zero value filters
// nothing and searches the view's account.
type searchFilters struct {
	acc       int64 // the account chosen, once accSet; 0 is every account
	accSet    bool
	from      string // a substring of the sender; with fromExact, its address exactly
	fromExact bool   // from is a contact the palette opened, not a typed part
	span      int    // a searchSpans index; 0 is any time
	attach    bool
	labelID   int64  // a label the mail must have; 0 is any
	unread    bool   // unread mail only (the palette's filters)
	starred   bool   // starred mail only (the palette's filters)
	fromDraft string // the sender box while its menu is open

	accOpen, fromOpen, spanOpen, labelOpen bool
}

// searchSpans are the time chip's options, by i18n key. The design names
// the chip only: the options are ours.
var searchSpans = []string{"mail.search.any_time", "mail.search.today", "mail.search.week", "mail.search.month", "mail.search.year"}

// spanStart is when span starts, in now's local days; zero for any time.
func spanStart(now time.Time, span int) time.Time {
	y, m, d := now.Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	switch span {
	case 1:
		return today
	case 2:
		return today.AddDate(0, 0, -6)
	case 3:
		return today.AddDate(0, 0, -29)
	case 4:
		return time.Date(y, 1, 1, 0, 0, 0, 0, now.Location())
	}
	return time.Time{}
}

// searchAccount is the account searched: the chip's choice, else the view's.
func (p *mailPage) searchAccount() int64 {
	if p.sf.accSet {
		return p.sf.acc
	}
	return p.viewAccount(p.view)
}

// searchQuery is the box's text with the chips' filters.
func (p *mailPage) searchQuery() core.SearchQuery {
	return p.sf.query(p.a.clock.Now(), p.searchAccount(), p.query)
}

// query is text in account acc (0 for every one) with the filters, as of now.
func (f searchFilters) query(now time.Time, acc int64, text string) core.SearchQuery {
	q := core.SearchQuery{AccountID: acc, Text: strings.TrimSpace(text), From: strings.TrimSpace(f.from),
		Since: spanStart(now, f.span), HasAttachments: f.attach, LabelID: f.labelID}
	if f.fromExact {
		q.From, q.FromAddr = "", q.From
	}
	yes := true
	if f.unread {
		q.Unread = &yes
	}
	if f.starred {
		q.Starred = &yes
	}
	return q
}

// filterChipsKey follows the chips and menu options, not sync progress or
// label counts: rebuilding an open popover mid-press loses the click.
// Expanded and the sender draft have their own bindings.
func (p *mailPage) filterChipsKey() string {
	var key strings.Builder
	fmt.Fprintf(&key, "%q:%d:%q:%d:%t:%t:%t:%d", i18n.Language(), p.searchAccount(), p.sf.from, p.sf.span, p.sf.attach, p.sf.unread, p.sf.starred, p.sf.labelID)
	for _, a := range p.a.accounts {
		fmt.Fprintf(&key, ":account:%d:%q", a.ID, a.Email)
	}
	for _, l := range p.a.labels {
		fmt.Fprintf(&key, ":label:%d:%q:%q:%q", l.ID, l.Name, l.Icon, l.Color)
	}
	return key.String()
}

// filterChips is the row of filters under the search box; a change searches
// again.
func (p *mailPage) filterChips() {
	c := ui.Current()
	th := ui.Untrack(c.Theme)
	ui.Row().Style(s.Wrap(true), s.Gap(th.Space(1))).Role(ui.RoleGroup).Label(i18n.T("mail.search.filters")).Children(func() {
		scope := i18n.T("mail.search.all_accounts")
		if acc := p.searchAccount(); acc != 0 {
			if a, ok := p.a.accountByID(acc); ok {
				scope = a.Email
			}
		}
		acc := filterChip(scope, false, &p.sf.accOpen, nil)
		kit.Popover(acc, live.Sig(&p.sf.accOpen), func() {
			cur := p.searchAccount()
			filterItem(i18n.T("mail.search.all_accounts"), cur == 0, func() { p.setFilter(func(f *searchFilters) { f.acc, f.accSet = 0, true }) })
			for _, a := range p.a.accounts {
				id := a.ID
				filterItem(a.Email, cur == id, func() { p.setFilter(func(f *searchFilters) { f.acc, f.accSet = id, true }) })
			}
		})

		from := i18n.T("mail.search.from")
		if p.sf.from != "" {
			from = p.sf.from
		}
		sender := filterChip(from, p.sf.from != "", &p.sf.fromOpen, func() { p.sf.fromDraft = p.sf.from })
		kit.Popover(sender, live.Sig(&p.sf.fromOpen), func() {
			in := kit.Input(live.Sig(&p.sf.fromDraft), kit.InputOpts{Placeholder: i18n.T("mail.search.from_placeholder")})
			in.Style(s.Width(theme.FilterMenuMin)).AutoFocus().Label(i18n.T("mail.search.from"))
			in.OnSubmit(func() {
				live.Sync()
				defer live.Bump()
				d := strings.TrimSpace(p.sf.fromDraft)
				p.setFilter(func(f *searchFilters) { f.from, f.fromExact = d, false })
			})
			filterItem(i18n.T("mail.search.any_sender"), p.sf.from == "", func() { p.setFilter(func(f *searchFilters) { f.from, f.fromExact = "", false }) })
		})

		span := i18n.T("mail.search.time")
		if p.sf.span != 0 {
			span = i18n.T(searchSpans[p.sf.span])
		}
		when := filterChip(span, p.sf.span != 0, &p.sf.spanOpen, nil)
		kit.Popover(when, live.Sig(&p.sf.spanOpen), func() {
			for i, key := range searchSpans {
				filterItem(i18n.T(key), p.sf.span == i, func() { p.setFilter(func(f *searchFilters) { f.span = i }) })
			}
		})

		filterChip(i18n.T("mail.search.has_attachments"), p.sf.attach, nil, func() {
			p.setFilter(func(f *searchFilters) { f.attach = !f.attach })
		}).Checked(p.sf.attach)
		// The palette's filters, carried over by 查看全部: shown while set.
		for _, x := range []struct {
			on    *bool
			label string
		}{{&p.sf.unread, i18n.T("mail.filter.unread")}, {&p.sf.starred, i18n.T("palette.filter.starred")}} {
			if *x.on {
				filterChip(x.label, true, nil, func() { p.setFilter(func(*searchFilters) { *x.on = false }) }).
					Label(i18n.Tf("palette.filter.remove", x.label))
			}
		}
		p.labelFilter()
	})
}

// labelFilter is the label chip and its menu: any label, or one.
func (p *mailPage) labelFilter() {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	cur, set := p.a.label(p.sf.labelID)
	set = set && p.sf.labelID != 0
	b := kit.Pressable(kit.PressableOpts{Glass: true, OnClick: func() { defer live.Bump(); p.sf.labelOpen = !p.sf.labelOpen }}).
		Label(i18n.T("mail.filter.label.name")).Expanded(live.F(func() bool { return p.sf.labelOpen })).Style(s.Height(th.Space(6))).Style(s.PaddingX(th.Space(2))).Style(s.Gap(th.Space(1))).Style(s.Radius(t.Radius.Md))
	if set {
		b.Style(s.Background(t.Hover))
	}
	b.Children(func() {
		if set {
			ui.Icon(icons.Get("label-"+cur.Icon)).Style(s.Width(theme.IconXs), s.Height(theme.IconXs)).Style(s.TextColor(t.Label(cur.Color).Text))
			kit.Text(cur.Name, t.Text.Xs).Style(s.SingleLine(true))
		} else {
			kit.Text(i18n.T("mail.filter.label"), t.Text.Xs).Style(s.SingleLine(true))
		}
		ui.Icon(icons.Get("chevron-down")).Style(s.Width(theme.IconXs), s.Height(theme.IconXs)).Style(s.TextColor(t.Muted))
	})
	kit.Popover(b, live.Sig(&p.sf.labelOpen), func() {
		filterItem(i18n.T("mail.filter.label.any"), !set, func() { p.setFilter(func(f *searchFilters) { f.labelID = 0 }) })
		for _, l := range p.a.labels {
			id, on := l.ID, set && l.ID == cur.ID
			kit.Pressable(kit.PressableOpts{Selected: on, OnClick: func() { defer live.Bump(); p.setFilter(func(f *searchFilters) { f.labelID = id }) }}).
				Label(i18n.Tf("mail.filter.label.item", l.Name)).Checked(on).Style(s.MinWidth(theme.FilterMenuMin)).Style(s.Padding(th.Space(1.5), th.Space(2))).
				Style(s.Gap(th.Space(2))).Style(s.Align(s.Center)).Style(s.Radius(t.Radius.Md)).Children(func() {
				ui.Icon(icons.Get("label-"+l.Icon)).Style(s.Width(theme.IconXs), s.Height(theme.IconXs)).Style(s.TextColor(t.Label(l.Color).Text))
				kit.Text(l.Name, t.Text.Xs).Style(s.SingleLine(true))
			})
		}
	})
}

// labelsLoaded drops a label filter whose label is gone, and searches again:
// kept, it would filter by nothing the chip shows and find nothing.
func (p *mailPage) labelsLoaded() {
	a := p.a
	gone := func(r Route) bool { return a.goneLabel(r) }
	a.history, a.ahead = slices.DeleteFunc(a.history, gone), slices.DeleteFunc(a.ahead, gone)
	if a.goneLabel(a.route) {
		a.setRoute(a.route) // to the inbox
	}
	if _, ok := a.label(p.sf.labelID); ok || p.sf.labelID == 0 {
		return
	}
	p.sf.labelID = 0
	if p.searched {
		p.runSearch()
	}
}

// setFilter changes the filters, closes their menus and searches again.
func (p *mailPage) setFilter(change func(*searchFilters)) {
	change(&p.sf)
	p.sf.accOpen, p.sf.fromOpen, p.sf.spanOpen, p.sf.labelOpen = false, false, false, false
	p.runSearch()
}

// filterChip is a chip: a toggle when open is nil, else the button of the
// menu *open shows, its label the value chosen. on marks a filter set.
func filterChip(label string, on bool, open *bool, click func()) ui.Element {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	b := kit.Pressable(kit.PressableOpts{Glass: true, OnClick: func() {
		defer live.Bump()
		if open != nil {
			*open = !*open
		}
		if click != nil {
			click()
		}
	}}).Label(label).Style(s.Height(th.Space(6))).Style(s.PaddingX(th.Space(2))).Style(s.Gap(th.Space(1))).Style(s.Radius(t.Radius.Md))
	if on {
		b.Style(s.Background(t.Hover))
	}
	if open != nil {
		b.Expanded(live.F(func() bool { return *open }))
	}
	b.Children(func() {
		kit.Text(label, t.Text.Xs).Style(s.SingleLine(true))
		if open != nil {
			ui.Icon(icons.Get("chevron-down")).Style(s.Width(theme.IconXs), s.Height(theme.IconXs)).Style(s.TextColor(t.Muted))
		}
	})
	return b
}

// filterItem is an option in a chip's menu; the chosen one is marked.
func filterItem(label string, on bool, click func()) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	kit.Pressable(kit.PressableOpts{Selected: on, OnClick: live.H(click)}).Label(label).Checked(on).
		Style(s.MinWidth(theme.FilterMenuMin)).Style(s.Padding(th.Space(1.5), th.Space(2))).Style(s.Radius(t.Radius.Md)).Children(func() {
		kit.Text(label, t.Text.Xs).Style(s.SingleLine(true))
	})
}
