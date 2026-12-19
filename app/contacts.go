package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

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

// contactsPage lists everyone the user exchanged synced mail with, by
// category and filter, beside the chosen contact (Route.Contact): what they
// add up to, the ways to clean up after them, and all the mail between them
// and the user, a page at a time. Contacts are read only.
type contactsPage struct {
	a        *App
	all      []core.Contact
	detail   core.ContactDetail    // of detailOf, as the last load read it
	mail     []core.MessageSummary // the mail between detailOf and the user read so far, newest first
	cursor   string                // where mail's next page starts; "" once all is read
	more     bool                  // a next page is being read
	detailOf string                // the address detail and mail are of: until it is the route's, neither shows
	cat      int                   // contactCats index
	query    string
	cur      int    // the row chosen, as the list keeps it; -1 none
	read     latest // the contacts and the detail; a load drops the one before and its next page
	syncing  bool

	unsub    core.Unsubscribe // a one-click unsubscribe from unsubID, waiting to be confirmed
	unsubID  int64
	unsubDlg bool

	avatars    map[string]*contactAvatar // by primary address and newest message, as avatarPolicySavedVer was
	avatarsVer uint64
	avatarWant []avatarAsk // asked by the rows drawn since the last ContactAvatars call
}

// contactAvatar is a contact's sender avatar once read; nil while it is read,
// or when there is none.
type contactAvatar struct{ img ui.ImageSource }

// avatarAsk is a contact's avatar asked for: its address, and where it lands.
type avatarAsk struct {
	addr string
	av   *contactAvatar
}

func contactAddrs(c core.Contact) []core.ContactAddress {
	if len(c.Addresses) > 0 {
		return c.Addresses
	}
	if c.Address == "" {
		return nil
	}
	return []core.ContactAddress{{Address: c.Address, Blocked: c.Blocked}}
}

func contactAnyBlocked(a *App, c core.Contact) bool {
	return c.Blocked || slices.ContainsFunc(contactAddrs(c), func(ea core.ContactAddress) bool {
		return slices.Contains(a.blocked, ea.Address)
	})
}

func contactAllBlocked(a *App, c core.Contact) bool {
	addrs := contactAddrs(c)
	return len(addrs) > 0 && !slices.ContainsFunc(addrs, func(ea core.ContactAddress) bool {
		return !slices.Contains(a.blocked, ea.Address)
	})
}

func findContact(all []core.Contact, addr string) (core.Contact, int) {
	key := gomail.AddrKey(addr)
	if key == "" {
		return core.Contact{}, -1
	}
	for i, c := range all {
		if c.Address == key || slices.ContainsFunc(c.Addresses, func(ea core.ContactAddress) bool { return ea.Address == key }) {
			return c, i
		}
	}
	return core.Contact{}, -1
}

// contactCats are the sidebar's categories: every contact, those with mail,
// those from an address book, those with a List-Unsubscribe, those blocked.
var contactCats = []struct {
	key, icon string
	in        func(a *App, c core.Contact) bool
}{
	{"all", "label-team", func(*App, core.Contact) bool { return true }},
	{"people", "label-chat-3", func(_ *App, c core.Contact) bool { return c.Messages > 0 }},
	{"addressbook", "contacts", func(_ *App, c core.Contact) bool { return c.FromAddressBook }},
	{"subscriptions", "label-newspaper", func(_ *App, c core.Contact) bool { return c.ListMessage != 0 }},
	{"blocked", "spam", contactAnyBlocked},
}

var _ pageView = (*contactsPage)(nil)

func newContactsPage(a *App) *contactsPage {
	return &contactsPage{a: a, cur: -1}
}

// openContact shows addr (a From header or its address) on the contacts page.
func (a *App) openContact(addr string) {
	a.navigate(Route{Page: PageContacts, Contact: gomail.AddrKey(addr)})
}

func (p *contactsPage) Title() (string, string) {
	name := i18n.T("contacts.cat." + contactCats[p.cat].key)
	if len(p.all) == 0 {
		return name, ""
	}
	return name, i18n.Tf("contacts.count", len(p.shown()))
}

func (p *contactsPage) refresh(hints []events.Event) {
	if slices.ContainsFunc(hints, func(ev events.Event) bool {
		return ev.Type == events.AddressBooksChanged
	}) {
		p.avatars = nil
	}
	p.load()
}

func (p *contactsPage) syncAddressBooks() {
	if p.syncing {
		return
	}
	a := p.a
	p.syncing = true
	a.do(func(ctx context.Context) error {
		return a.svc.SyncAddressBook(ctx, 0)
	}, func(err error) {
		p.syncing = false
		if err != nil && !errors.Is(err, core.ErrNoAddressBooks) {
			a.toastErr(err)
		}
		p.avatars = nil
		p.load()
	})
}

// contactMailPage is how much of a contact's mail one read takes.
const contactMailPage = 50

// load reads the contacts and the route's contact's detail and mail, with
// none chosen the first contact's; for the contact shown, as much mail as
// was read before.
func (p *contactsPage) load() {
	a := p.a
	asked := a.route.Contact
	addr := asked
	want := 0
	if addr == p.detailOf {
		want = len(p.mail)
	} else if ct, idx := findContact(p.all, addr); idx >= 0 && ct.Address == p.detailOf {
		want = len(p.mail)
	}
	var (
		all    []core.Contact
		d      core.ContactDetail
		mail   []core.MessageSummary
		cursor string
	)
	p.read.Run(a, func(ctx context.Context) (err error) {
		if all, err = a.svc.Contacts(ctx); err != nil {
			return err
		}
		if addr != "" {
			if ct, idx := findContact(all, addr); idx >= 0 {
				addr = ct.Address
			}
		} else if len(all) > 0 {
			addr = all[0].Address
		}
		if addr == "" {
			return nil
		}
		if d, err = a.svc.ContactDetail(ctx, addr); err != nil {
			return err
		}
		for first := true; first || cursor != "" && len(mail) < want; first = false {
			page, err := a.svc.ContactMail(ctx, addr, cursor, contactMailPage)
			if err != nil {
				return err
			}
			mail, cursor = append(mail, page.Items...), page.NextCursor
		}
		return nil
	}, func(err error) {
		if err != nil {
			a.toastErr(err)
			return
		}
		if a.route.Page == PageContacts && a.route.Contact == asked {
			a.route.Contact = addr // first contact or secondary address resolved in place
		}
		p.all, p.detail, p.detailOf, p.mail, p.cursor, p.more = all, d, addr, mail, cursor, false
	})
}

// loadMore reads the next page of the contact's mail, one read at a time, and
// reports whether it started a read.
func (p *contactsPage) loadMore() bool {
	if p.more || p.cursor == "" || p.read.loading {
		return false
	}
	a := p.a
	addr, cursor := p.detailOf, p.cursor
	p.more = true
	var page core.MessagePage
	p.read.Also(a, func(ctx context.Context) (err error) {
		page, err = a.svc.ContactMail(ctx, addr, cursor, contactMailPage)
		return err
	}, func(err error) {
		p.more = false
		if err != nil {
			a.toastErr(err)
			p.cursor = "" // no more pages until a refresh
			return
		}
		p.mail, p.cursor = append(p.mail, page.Items...), page.NextCursor
	})
	return true
}

// choose shows addr beside the list, as a click on its row does.
func (p *contactsPage) choose(addr string) {
	if p.a.route.Contact != addr {
		p.a.route.Contact = addr
		p.load()
	}
}

// shown are the category's contacts matching the filter, the latest mail
// first and those with none last, as the list groups them by day.
func (p *contactsPage) shown() []core.Contact {
	q := strings.ToLower(strings.TrimSpace(p.query))
	rows := slices.DeleteFunc(slices.Clone(p.all), func(c core.Contact) bool {
		if !contactCats[p.cat].in(p.a, c) {
			return true
		}
		if q == "" {
			return false
		}
		return !strings.Contains(strings.ToLower(c.Address), q) &&
			!strings.Contains(strings.ToLower(c.Name), q) &&
			!strings.Contains(strings.ToLower(c.Subtitle), q) &&
			!slices.ContainsFunc(c.SearchTerms, func(s string) bool {
				return strings.Contains(strings.ToLower(s), q)
			}) &&
			!slices.ContainsFunc(c.Addresses, func(ea core.ContactAddress) bool {
				return strings.Contains(strings.ToLower(ea.Address), q)
			})
	})
	slices.SortStableFunc(rows, func(x, y core.Contact) int { return y.Last.Compare(x.Last) })
	return rows
}

// current is the route's contact, once loaded.
func (p *contactsPage) current() (core.Contact, bool) {
	ct, i := findContact(p.all, p.a.route.Contact)
	return ct, i >= 0
}

// Sidebar: the page switch, then the categories with their counts.
func (p *contactsPage) Sidebar() {
	p.a.sidebarHead()
	live.Page(p.sidebar)
}

func (p *contactsPage) sidebar() {
	t := theme.Of()
	p.a.sidebarScroll(func() {
		for i, cat := range contactCats {
			n := 0
			for _, ct := range p.all {
				if cat.in(p.a, ct) {
					n++
				}
			}
			on := p.cat == i
			item := kit.SidebarItem(kit.SidebarItemOpts{Selected: on, OnClick: func() { defer live.Bump(); p.cat = i }})
			item.Children(func() {
				kit.SidebarIcon(item, cat.icon, on)
				ui.Text(i18n.T("contacts.cat."+cat.key)).Style(style.SingleLine(true), style.Grow(1), style.Shrink(1))
				if n > 0 {
					kit.Text(strconv.Itoa(n), t.Text.Xs).Style(style.TextColor(t.Muted))
				}
			})
		}
	})
}

// Content is the list and the chosen contact, each a panel, as the mail page's.
func (p *contactsPage) Content() {
	c := ui.Current()
	a, th, r := p.a, ui.Untrack(c.Theme), panelRadius()
	ui.Shortcut(ui.Cmd, ui.KeyR, func() {
		if !a.palette.open && !p.unsubDlg {
			defer live.Bump()
			p.syncAddressBooks()
		}
	})
	a.listW = a.listWidth()
	kit.Resizer(live.F(func() float32 { return a.listW }), kit.ResizerOpts{Gap: th.Space(2), Label: i18n.T("mail.resize_list"),
		OnMove: func(d float32) {
			a.listW = min(max(a.listW+d, theme.ListMinWidth), theme.ListMaxWidth)
			live.Bump()
		},
		OnEnd: a.saveWidths,
	}, func() {
		kit.Panel(r).Style(style.Grow(1)).Children(func() { p.listView() })
	}, func() {
		kit.Panel(r).Style(style.Grow(1)).Children(func() { p.detailView() })
	})
	live.On(func() bool { return p.unsubDlg }, func(open bool) {
		if open {
			id, u := p.unsubID, p.unsub
			unsubscribeDialog(&p.unsubDlg, u, func() { p.sendUnsubscribe(id, u) })
		}
	})
}

// contactEntry is a line of the contacts list: a day heading (head), or the
// contact rows[row].
type contactEntry struct {
	head string
	row  int
}

// contactEntries are the lines of the list: each run of contacts under the
// heading of the day of their last mail, or of no mail yet.
func (p *contactsPage) contactEntries(rows []core.Contact) []contactEntry {
	var out []contactEntry
	now, last := p.a.clock.Now(), ""
	for i, ct := range rows {
		g := i18n.T("contacts.group_none")
		if !ct.Last.IsZero() {
			g = dateGroup(now, ct.Last)
		}
		if g != last {
			out = append(out, contactEntry{head: g, row: -1})
			last = g
		}
		out = append(out, contactEntry{row: i})
	}
	return out
}

// contactLine is a line of the contacts list: a day heading, or a contact.
type contactLine struct {
	head string
	ct   core.Contact
}

func (l contactLine) key() string {
	if l.head != "" {
		return "h:" + l.head
	}
	return l.ct.Address
}

// listView is the filter and the sync, then the contacts by day.
func (p *contactsPage) listView() {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	ui.Row().Style(style.Align(style.Center), style.Padding(th.Space(3), th.Space(3), th.Space(2), th.Space(3)), style.Gap(th.Space(2))).Children(func() {
		var box ui.Element
		kit.Input(live.Sig(&p.query), kit.InputOpts{Placeholder: i18n.T("contacts.filter"), Size: kit.SizeSm, Leading: func() { kit.InputIcon("search") }, Box: &box}).Label(i18n.T("contacts.filter"))
		box.Style(style.Grow(1))
		refreshLabel := i18n.T("contacts.refresh")
		live.On(func() bool { return p.syncing }, func(syncing bool) {
			if syncing {
				b := kit.ButtonFrame(kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeSm, Disabled: true}).
					Style(style.Width(th.Space(7))).Label(refreshLabel)
				kit.Tooltip(b, refreshLabel)
				b.Children(func() { kit.Spinner() })
				return
			}
			kit.IconButton("refresh-cw", refreshLabel, kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeSm}).OnClick(live.H(p.syncAddressBooks))
		})
	})
	lines := ui.NewMemoFunc(live.F(func() []contactLine {
		rows := p.shown()
		var out []contactLine
		for _, e := range p.contactEntries(rows) {
			if e.head != "" {
				out = append(out, contactLine{head: e.head})
			} else {
				out = append(out, contactLine{ct: rows[e.row]})
			}
		}
		return out
	}), nil)
	// the chosen row follows the route's contact
	sel := ui.NewSignal("")
	ui.Watch(live.F(func() string {
		ct, i := findContact(p.shown(), p.a.route.Contact)
		if i < 0 {
			return ""
		}
		return ct.Address
	}), func(addr, _ string) { sel.Set(addr) })
	byKey := func(ls []contactLine, k string) (contactLine, bool) {
		for _, l := range ls {
			if l.key() == k {
				return l, true
			}
		}
		return contactLine{}, false
	}
	listLines := ui.NewMemoFunc(lines.Get, sameKeys(contactLine.key))
	// The empty state goes over the list, not in it, as the mail list's: in an
	// empty list it collapses to nothing once the list's items change (#1160).
	var l *ui.ListElement[contactLine, string]
	ui.Column().Style(style.Grow(1), style.MinHeight(0)).Children(func() {
		l = kit.List(listLines, contactLine.key, func(cl contactLine, _ ui.ListRow) {
			if cl.head != "" {
				kit.Text(cl.head, t.Text.Xs).Style(style.FontWeight(500), style.TextColor(t.Muted), style.Background(t.Background),
					style.Padding(th.Space(2), th.Space(2.5), th.Space(0.5), th.Space(2)))
				return
			}
			k := cl.key()
			live.On(func() string {
				x, _ := byKey(lines.Get(), k)
				return fmt.Sprint(x.ct, contactAllBlocked(p.a, x.ct), p.avatar(x.ct) != nil)
			}, func(string) {
				if x, ok := byKey(lines.Peek(), k); ok { // made anew as the key changes
					p.row(x.ct)
				}
			})
		}).Header(func(cl contactLine) bool { return cl.head != "" }).Select(sel).
			Style(style.Grow(1), style.Padding(0, th.Space(2)), style.Gap(theme.Stroke))
		live.On(func() string {
			switch {
			case len(p.shown()) > 0 || p.read.loading:
				return ""
			case strings.TrimSpace(p.query) != "":
				return "no_match"
			}
			return "empty"
		}, func(state string) {
			if state == "" {
				return
			}
			icon, msg := "contacts", i18n.T("contacts.empty")
			if state == "no_match" {
				icon, msg = "search", i18n.T("contacts.no_match")
			}
			ui.Column().Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Align(style.Center)).Children(func() { kit.Empty(kit.EmptyOpts{Icon: icon, Title: msg}) })
		})
	})
	l.OnChange(func() {
		defer live.Bump()
		if addr := sel.Peek(); addr != "" && !strings.HasPrefix(addr, "h:") {
			p.choose(addr)
		}
	})
}

// row is a contact as the mail list shows a message: who and when, then the
// address and how much mail, then their subtitle; one with unread mail has
// the gutter's dot.
func (p *contactsPage) row(ct core.Contact) ui.Element {
	c := ui.Current()
	t := theme.Of()
	th, small := ui.Untrack(c.Theme), t.Text.Xs
	name := cmp.Or(ct.Name, ct.Address)
	return ui.Row().Style(style.Gap(th.Space(2.5)), style.Align(style.Center), style.Padding(th.Space(2.5), th.Space(2))).Children(func() {
		ui.Box().Style(style.NoShrink(true)).Children(func() {
			kit.AvatarImage(name, p.avatar(ct))
			if ct.Unread > 0 {
				ui.Box().Style(style.Position(style.Absolute), style.Left(-th.Space(1.25)), style.Top(-th.Space(1.25)), style.Radius(th.Space(1.5)), style.Background(t.Unread), style.BorderWidth(th.Space(0.5)), style.BorderColor(t.Background)).Style(style.Width(th.Space(3)), style.Height(th.Space(3))).
					Label(i18n.Tf("mail.row.unread", ct.Unread))
			}
		})
		ui.Column().Style(style.Grow(1), style.Shrink(1), style.MinWidth(0), style.Gap(th.Space(0.5))).Children(func() {
			ui.Row().Style(style.Gap(th.Space(1.5)), style.Align(style.Center)).Children(func() {
				ui.Text(name).Style(style.FontWeight(500), style.SingleLine(true), style.Shrink(1))
				if contactAllBlocked(p.a, ct) {
					kit.Badge(i18n.T("reader.blocked_badge"))
				}
				ui.Spacer()
				if !ct.Last.IsZero() {
					kit.Text(listTime(p.a.clock.Now(), ct.Last), small).Style(style.TextColor(t.Muted)).Style(style.SingleLine(true)).Style(style.NoShrink(true))
				}
			})
			ui.Row().Style(style.Gap(th.Space(2)), style.Align(style.Center)).Children(func() {
				kit.Text(ct.Address, small).Style(style.TextColor(t.Muted)).Style(style.SingleLine(true)).Style(style.Shrink(1))
				ui.Spacer()
				kit.Text(i18n.Tf("palette.contact.mails", ct.Messages), small).Style(style.TextColor(t.Muted)).Style(style.SingleLine(true)).Style(style.NoShrink(true)) // the name and address give way first
			})
			if ct.Subtitle != "" {
				kit.Text(ct.Subtitle, small).Style(style.TextColor(t.Muted)).Style(style.SingleLine(true))
			}
		})
	})
}

// ready reports whether the loaded detail is ct's, not another's while this
// one's loads, or failed to.
func (p *contactsPage) ready(ct core.Contact) bool {
	return p.detailOf != "" && (p.detailOf == ct.Address || slices.ContainsFunc(contactAddrs(ct), func(ea core.ContactAddress) bool {
		return ea.Address == p.detailOf
	}))
}

// titleActions are the chosen contact's actions at the title bar's right
// end, as the mail page's: write (a menu of the addresses with more than one)
// and unsubscribe, then archive and block, as icon buttons, all disabled
// while no contact is chosen. They are made anew as the state changes.
func (p *contactsPage) titleActions() { live.Page(p.titleButtons) }

func (p *contactsPage) titleButtons() {
	c := ui.Current()
	ct, ok := p.current()
	a := p.a
	t, th := theme.Of(), ui.Untrack(c.Theme)
	addrs, blocked := contactAddrs(ct), contactAllBlocked(a, ct)
	d := p.detail
	if !p.ready(ct) {
		d = core.ContactDetail{}
	}
	act := func(icon, label string, disabled bool) ui.Element {
		b := kit.IconButton(icon, label, kit.ButtonOpts{Variant: kit.Ghost, Disabled: disabled})
		if !disabled {
			b.Style(style.TextColor(t.Foreground))
		}
		return b
	}
	ui.Row().Style(style.NoShrink(true), style.Gap(th.Space(0.5)), style.Align(style.Center)).Children(func() {
		if ct.ListMessage != 0 {
			act("mail-forbid", i18n.T("reader.unsubscribe"), false).OnClick(func() { defer live.Bump(); p.unsubscribe(ct) })
		}
		if ct.ListMessage == 0 || ct.FromAddressBook {
			compose := act("square-pen", i18n.T("palette.action.compose"), !ok)
			if len(addrs) <= 1 {
				compose.OnClick(func() { defer live.Bump(); a.composeTo(ct.Address) })
			} else {
				compose.Menu(func(m *ui.Menu) {
					for _, ea := range addrs {
						addr := ea.Address
						m.Item(addr).OnClick(func() {
							defer live.Bump()
							a.composeTo(addr)
						})
					}
				})
			}
		}
		kit.GroupDivider().Style(style.Margin(0, th.Space(1.5)))
		act("archive", archiveLabel(d, p.ready(ct)), !ok || d.Archivable == 0).OnClick(func() { defer live.Bump(); p.archive(ct.Address) })
		label := i18n.T("reader.block_sender")
		if blocked {
			label = i18n.T("reader.unblock_sender")
		}
		block := act("spam", label, !ok || len(addrs) == 0)
		if ok && len(addrs) > 0 {
			block.OnClick(func() { defer live.Bump(); p.blockAll(addrs, !blocked) })
		}
		if blocked { // on: the tint a pressed toggle keeps
			block.Style(style.Background(t.HoverTint))
		}
	})
}

// detailView is the route's contact: who and what they add up to, then all
// their mail with the user, newest first, read on as it scrolls. The ways to
// clean up after them are the title bar's (titleActions).
func (p *contactsPage) detailView() {
	c := ui.Current()
	t := theme.Of()
	live.On(func() string {
		if ct, ok := p.current(); ok {
			return ct.Address
		}
		return ""
	}, func(addr string) {
		if addr == "" {
			live.Show(func() bool { return !p.read.loading }, func() {
				// nothing chosen: the bird, as the reader
				ui.Column().Style(style.Grow(1), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
					ui.Icon(icons.Bird).Style(style.Width(theme.Watermark), style.Height(theme.Watermark), style.TextColor(t.Border))
				})
			})
			return
		}
		live.Page(p.detailHead)
		p.detailMail()
	})
	_ = c
}

// detailMail is the contact's mail with the user, a card each, read on as
// the list nears its end.
func (p *contactsPage) detailMail() {
	c := ui.Current()
	th := ui.Untrack(c.Theme)
	column := func() ui.Element {
		return ui.Column().Style(style.Width(style.Fill), style.MaxWidth(theme.ReaderWideMaxWidth), style.AlignSelf(style.Center), style.Padding(0, th.Space(7)))
	}
	mail := live.F(func() []core.MessageSummary {
		if ct, ok := p.current(); ok && p.ready(ct) {
			return p.mail
		}
		return nil
	})
	at := func(id int64) (core.MessageSummary, bool) {
		for _, m := range mail() {
			if m.ID == id {
				return m, true
			}
		}
		return core.MessageSummary{}, false
	}
	mailLines := ui.NewMemoFunc(func() []core.MessageSummary { return slices.Clone(mail()) }, sameKeys(func(m core.MessageSummary) int64 { return m.ID }))
	scroll := ui.NewScrollState()
	l := kit.List(mailLines, func(m core.MessageSummary) int64 { return m.ID }, func(m core.MessageSummary, _ ui.ListRow) {
		id := m.ID
		live.On(func() string { // made anew as its mail changes, or the avatar comes
			x, _ := at(id)
			ct, _ := p.current()
			return fmt.Sprint(x, p.avatar(ct) != nil)
		}, func(string) {
			if x, ok := at(id); ok {
				ct, _ := p.current()
				column().Children(func() { p.mailRow(ct, x) })
			}
		})
	}).Style(style.Grow(1), style.Padding(th.Space(4), 0), style.Gap(th.Space(2)))
	l.TrackScroll(scroll)
	// Judged by the rows the last frame showed, as the scroll changes, and
	// once the mail changed is laid out.
	shown := func(_, last int) {
		if n := len(mail()); n > 0 && last >= n-5 && p.loadMore() {
			live.Bump()
		}
	}
	ui.Watch(func() int {
		scroll.Y()
		_, last := l.Visible()
		return last
	}, func(last, _ int) { shown(0, last) })
	afterLayout(func() int { return len(mail()) }, func() { shown(l.Visible()) })
}

// detailHead is the contact's head: who, on one row: the avatar, then the
// name and subtitle over the address and the counts.
func (p *contactsPage) detailHead() {
	c := ui.Current()
	a := p.a
	t, th := theme.Of(), ui.Untrack(c.Theme)
	ct, ok := p.current()
	if !ok {
		return
	}
	addrs := contactAddrs(ct)
	name := cmp.Or(ct.Name, ct.Address)
	blocked := contactAllBlocked(a, ct)
	column := func() ui.Element {
		return ui.Column().Style(style.Width(style.Fill), style.MaxWidth(theme.ReaderWideMaxWidth), style.AlignSelf(style.Center), style.Padding(0, th.Space(7)))
	}
	ui.Column().Style(style.Width(style.Fill), style.NoShrink(true), style.Padding(th.Space(5), 0), style.BorderColor(t.Border), style.BorderWidth(0, 0, theme.Hairline, 0)).Children(func() {
		column().Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(th.Space(4))).Children(func() {
				p.bigAvatar(ct, name)
				ui.Column().Style(style.Grow(1), style.Shrink(1), style.MinWidth(0), style.Gap(th.Space(1))).Children(func() {
					ui.Row().Style(style.Align(style.Center), style.Gap(th.Space(2.5))).Children(func() {
						kit.Text(name, t.Text.Xl).Style(style.FontWeight(600)).Style(style.SingleLine(true)).Style(style.Shrink(1))
						if ct.Subtitle != "" {
							kit.Text(ct.Subtitle, t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.SingleLine(true)).Style(style.Shrink(1))
						}
					})
					ui.Row().Style(style.Align(style.Center), style.Gap(th.Space(4))).Children(func() {
						ui.Row().Style(style.Align(style.Center), style.Gap(th.Space(1)), style.NoShrink(true)).Children(func() {
							kit.Text(i18n.Tf("contacts.exchanged", ct.Messages), t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.SingleLine(true))
							kit.Separator(true).Style(style.Height(th.Space(3))).Style(style.Margin(0, th.Space(1.5)))
							p.addressLine(addrs)
						})
						if ct.ListMessage != 0 {
							kit.Badge(i18n.T("contacts.subscription"))
						}
						if blocked {
							kit.Badge(i18n.T("reader.blocked_badge"))
						}
						ui.Spacer()
						lastStat := "—"
						if !ct.Last.IsZero() {
							lastStat = listTime(a.clock.Now(), ct.Last)
						}
						kit.Text(strings.Join([]string{
							i18n.T("contacts.stat.received") + " " + strconv.Itoa(ct.Received),
							i18n.T("contacts.stat.sent") + " " + strconv.Itoa(ct.Sent),
							i18n.T("mail.filter.unread") + " " + strconv.Itoa(ct.Unread),
							i18n.T("contacts.stat.last") + " " + lastStat,
						}, " · "), t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.SingleLine(true)).Style(style.Shrink(1))
					})
				})
			})
		})
	})
}

// addressLine is the contact's first address, a menu of what to do with it,
// and with more, +N: a native menu of them all, the blocked last, each a
// submenu of the same actions. One address or thirty, the head keeps one line.
func (p *contactsPage) addressLine(addrs []core.ContactAddress) {
	c := ui.Current()
	if len(addrs) == 0 {
		return
	}
	a := p.a
	t, th := theme.Of(), ui.Untrack(c.Theme)
	ui.Row().Style(style.Gap(th.Space(1)), style.Align(style.Center)).Children(func() {
		first := addrs[0].Address
		kit.Button(first, kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeSm, Trailing: "chevron-down"}).Style(style.TextColor(t.Muted)).
			Label(i18n.Tf("contacts.address_menu", first)).Menu(func(m *ui.Menu) { p.addressMenu(m, first, slices.Contains(a.blocked, first)) })
		if len(addrs) < 2 {
			return
		}
		more := len(addrs) - 1
		kit.BadgeButton("+"+strconv.Itoa(more), kit.BadgeOpts{}).Label(i18n.Tf("contacts.addresses.more", more)).Menu(func(m *ui.Menu) {
			var groups [2][]core.ContactAddress // the others, then the blocked
			for _, ea := range addrs {
				i := 0
				if slices.Contains(a.blocked, ea.Address) {
					i = 1
				}
				groups[i] = append(groups[i], ea)
			}
			for gi, g := range groups {
				if len(g) == 0 {
					continue
				}
				title := i18n.T("contacts.addresses")
				if gi == 1 {
					m.Separator()
					title = i18n.T("reader.blocked_badge")
				}
				m.Item(title + " · " + strconv.Itoa(len(g))).Disabled(true)
				for _, ea := range g {
					addr, blocked := ea.Address, gi == 1
					it := m.Submenu(addr, func(m *ui.Menu) { p.addressMenu(m, addr, blocked) })
					if ea.Pref {
						it.Trailing(i18n.T("contacts.preferred"))
					}
				}
			}
		})
	})
}

// addressMenu is what can be done with one address: write, copy, block.
func (p *contactsPage) addressMenu(m *ui.Menu, addr string, blocked bool) {
	c := ui.Current()
	a := p.a
	m.Item(i18n.T("palette.action.compose")).Icon(menuIcon("square-pen")).OnClick(func() {
		defer live.Bump()
		a.composeTo(addr)
	})
	m.Item(i18n.T("contacts.copy_address")).Icon(menuIcon("copy")).OnClick(func() {
		defer live.Bump()
		c.WriteClipboard(addr)
		a.toast(i18n.T("contacts.address_copied"))
	})
	m.Separator()
	blk, icon := i18n.T("reader.block_sender"), "spam"
	if blocked {
		blk, icon = i18n.T("reader.unblock_sender"), "shield" // as the mail list's menu
	}
	m.Item(blk).Icon(menuIcon(icon)).Danger().OnClick(func() {
		defer live.Bump()
		p.blockAddrs([]string{addr}, !blocked)
	})
}

// mailRow is a message between the contact and the user, a folded card as
// the reader's: its avatar (the user's, for mail sent), subject, the start of
// its text and its time; a click opens it in the reader.
func (p *contactsPage) mailRow(ct core.Contact, m core.MessageSummary) {
	c := ui.Current()
	a := p.a
	t, th := theme.Of(), ui.Untrack(c.Theme)
	id := m.ID
	who, avatar := cmp.Or(ct.Name, ct.Address), p.avatar(ct)
	f, inFolder := findFolder(a.mail.folders, m.FolderID)
	if inFolder && f.Role == "sent" {
		who, avatar = i18n.T("reader.me"), nil
	}
	// what the row shows beside its subject, also in its label (a button's
	// label is all a screen reader reads of it): unread, starred or replied, its folder
	unread := !slices.Contains(m.Flags, `\Seen`)
	state := ""
	switch {
	case slices.Contains(m.Flags, `\Flagged`):
		state = i18n.T("mail.unified.starred")
	case slices.Contains(m.Flags, `\Answered`):
		state = i18n.T("contacts.replied")
	}
	label := []string{cmp.Or(m.Subject, i18n.T("mail.no_subject"))}
	if unread {
		label = append(label, i18n.Tf("mail.row.unread", 1))
	}
	if state != "" {
		label = append(label, state)
	}
	if inFolder {
		label = append(label, folderName(f))
	}
	paperButton(func() { a.OpenMessage(id) }).Label(strings.Join(label, " · ")).Style(style.AlignSelf(style.Stretch), style.Gap(th.Space(2.5)), style.Padding(th.Space(0.5), th.Space(3))).Children(func() {
		ui.Box().Style(style.NoShrink(true), style.Margin(th.Space(1), 0)).Children(func() {
			kit.AvatarImage(who, avatar)
			if unread { // the mail list's corner dot
				ui.Box().Style(style.Position(style.Absolute), style.Left(-th.Space(1.25)), style.Top(-th.Space(1.25)), style.Radius(th.Space(1.5)), style.Background(t.Unread), style.BorderWidth(th.Space(0.5)), style.BorderColor(t.Background)).Style(style.Width(th.Space(3)), style.Height(th.Space(3)))
			}
		})
		subject := ui.Text(cmp.Or(m.Subject, i18n.T("mail.no_subject"))).Style(style.FontWeight(500), style.SingleLine(true), style.NoShrink(true))
		if !unread {
			subject.Style(style.TextColor(t.Muted))
		}
		ui.Text(m.Snippet).Style(style.TextColor(t.Muted), style.SingleLine(true), style.Grow(1), style.Shrink(1))
		if state != "" {
			kit.Text(state, t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.NoShrink(true))
		}
		if inFolder {
			kit.Badge(folderName(f)).Style(style.NoShrink(true))
		}
		kit.Text(listTime(a.clock.Now(), m.Date), t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.NoShrink(true))
		foldArrow(0)
	})
}

// archiveLabel names 全部归档 by what it does with the contact's inbox mail
// now: how many it moves and keeps, or why it moves none; while the detail
// is another's, just its name.
func archiveLabel(d core.ContactDetail, ready bool) string {
	all := i18n.T("contacts.archive_all")
	switch {
	case !ready:
		return all
	case d.Archivable > 0 && d.Kept > 0:
		return i18n.Tf("contacts.archive_n", d.Archivable) + " · " + i18n.Tf("contacts.archive.tip_kept", d.Kept)
	case d.Archivable > 0:
		return i18n.Tf("contacts.archive_n", d.Archivable) + " · " + i18n.T("contacts.archive.tip_undo")
	case d.Kept > 0:
		return all + " · " + i18n.Tf("contacts.archive.tip_all_kept", d.Kept)
	}
	return all + " · " + i18n.T("contacts.archive.tip_none")
}

// unsubscribe unsubscribes from the contact's newest list message by its
// headers, the reader's way: one-click asks first, a web page opens after
// the link confirmation, a mailto drafts.
func (p *contactsPage) unsubscribe(ct core.Contact) {
	a, id := p.a, ct.ListMessage
	var u core.Unsubscribe
	a.do(func(ctx context.Context) (err error) {
		u, err = a.svc.UnsubscribeMethod(ctx, id)
		return err
	}, func(err error) {
		switch {
		case err != nil:
			a.toastErr(err)
		case u.Method == core.UnsubscribeOneClick:
			p.unsub, p.unsubID, p.unsubDlg = u, id, true
		case u.Method == core.UnsubscribeWeb:
			a.openLink(u.URL)
		case u.Method == core.UnsubscribeMail:
			p.sendUnsubscribe(id, u)
		default:
			a.toastErr(core.ErrNoUnsubscribe)
		}
	})
}

// sendUnsubscribe has core unsubscribe from message id by u.
func (p *contactsPage) sendUnsubscribe(id int64, u core.Unsubscribe) {
	a := p.a
	var res core.UnsubscribeResult
	a.do(func(ctx context.Context) (err error) {
		res, err = a.svc.Unsubscribe(ctx, id)
		return err
	}, func(err error) { a.unsubscribed(u, res, err) })
}

// archive archives addr's inbox mail; its toast says how much moved and
// stayed, and offers to put back what moved, even when the move stopped
// part way.
func (p *contactsPage) archive(addr string) {
	a := p.a
	start := a.clock.Now()
	var res core.SenderArchive
	a.do(func(ctx context.Context) (err error) {
		res, err = a.svc.ArchiveSender(ctx, addr)
		return err
	}, func(err error) {
		a.mailWritten()
		if err != nil {
			a.toastErr(err)
		}
		if err != nil && len(res.Moved) == 0 {
			return
		}
		toast := ui.Toast{ID: "archive-contact:" + addr, Title: i18n.Tf("contacts.archived", len(res.Moved))}
		if res.Skipped > 0 {
			toast.Description = i18n.Tf("contacts.archive.skipped", res.Skipped)
		}
		left := start.Add(core.UndoArchiveWindow).Sub(a.clock.Now())
		if len(res.Moved) > 0 && left > 0 {
			toast.Timeout = left
			kit.ToastDeadline(toast.ID, start.Add(core.UndoArchiveWindow))
			toast.Action, toast.OnAction = i18n.T("compose.undo"), func() {
				a.do(func(ctx context.Context) error { return a.svc.UndoArchive(ctx, res) }, func(err error) {
					a.mailWritten()
					if err != nil {
						a.toastErr(err)
					}
				})
			}
		}
		a.toasts = append(a.toasts, toast)
	})
}

func (p *contactsPage) syncBlockedState() {
	for i := range p.all {
		all := len(p.all[i].Addresses) > 0
		for j := range p.all[i].Addresses {
			b := slices.Contains(p.a.blocked, p.all[i].Addresses[j].Address)
			p.all[i].Addresses[j].Blocked = b
			if !b {
				all = false
			}
		}
		if len(p.all[i].Addresses) == 0 {
			all = slices.Contains(p.a.blocked, p.all[i].Address)
		}
		p.all[i].Blocked = all
	}
}

func (p *contactsPage) blockAll(addrs []core.ContactAddress, on bool) {
	raw := make([]string, len(addrs))
	for i, ea := range addrs {
		raw[i] = ea.Address
	}
	p.blockAddrs(raw, on)
}

func (p *contactsPage) blockAddrs(addrs []string, on bool) {
	a := p.a
	a.do(func(ctx context.Context) error {
		for _, addr := range addrs {
			var err error
			if on {
				err = a.svc.BlockSender(ctx, addr)
			} else {
				err = a.svc.UnblockSender(ctx, addr)
			}
			if err != nil {
				return err
			}
		}
		return nil
	}, func(err error) {
		if err != nil {
			a.toastErr(err)
			return
		}
		l := slices.Clone(a.blocked)
		for _, addr := range addrs {
			key := gomail.AddrKey(addr)
			l = slices.DeleteFunc(l, func(s string) bool { return s == key })
			if on {
				l = append(l, key)
			}
		}
		a.blocked, a.blockedVer = l, a.blockedVer+1
		p.syncBlockedState()
		msg := i18n.T("reader.sender_unblocked")
		if on {
			msg = i18n.T("reader.sender_blocked")
		}
		a.toast(msg)
	})
}

// contacts is the contacts page.
func (a *App) contacts() *contactsPage { return a.pages[PageContacts].(*contactsPage) }

// avatar is ct's avatar: an enabled address-book card's cached PHOTO first
// (even with zero received mail), else SenderAvatar of their newest message
// under the remote-image setting.
func (p *contactsPage) avatar(ct core.Contact) ui.ImageSource {
	a, addr := p.a, ct.Address
	if addr == "" {
		return nil
	}
	if p.avatarsVer != a.avatarPolicySavedVer {
		p.avatars, p.avatarsVer = nil, a.avatarPolicySavedVer
	}
	// keyed by the newest message too: a sent-only contact's first received mail brings a sender avatar
	key := addr + "\x00" + strconv.FormatInt(ct.Latest, 10)
	if av := p.avatars[key]; av != nil {
		return av.img
	}
	if a.avatarPolicyVer != a.avatarPolicySavedVer {
		return nil // as the reader, none while avatar policy settings are unsaved
	}
	if p.avatars == nil {
		p.avatars = map[string]*contactAvatar{}
	}
	av := &contactAvatar{}
	p.avatars[key] = av
	if len(p.avatarWant) == 0 {
		a.onUI(p.loadAvatars) // once the frame is drawn, with the other rows' contacts
	}
	p.avatarWant = append(p.avatarWant, avatarAsk{addr, av})
	return nil
}

// loadAvatars reads the avatars the rows drawn asked for in one
// ContactAvatars call, after the frame that drew them.
func (p *contactsPage) loadAvatars() {
	a, asks := p.a, p.avatarWant
	p.avatarWant = nil
	if len(asks) == 0 {
		return
	}
	addrs := make([]string, len(asks))
	for i, ask := range asks {
		addrs[i] = ask.addr
	}
	imgs := make([]ui.ImageSource, len(asks))
	a.do(func(ctx context.Context) error {
		got, err := a.svc.ContactAvatars(ctx, addrs)
		if err != nil {
			return err
		}
		for i, av := range got {
			if i < len(imgs) && len(av.Data) > 0 {
				imgs[i], _ = avatarImage(av)
			}
		}
		return nil
	}, func(error) {
		// shortcut: a failed read leaves the initial until the setting changes; retry if users miss avatars.
		for i, ask := range asks {
			if imgs[i] != nil {
				ask.av.img = imgs[i]
			}
		}
	})
}

// bigAvatar is the detail's avatar: ct's image, else their initial, 72 px.
func (p *contactsPage) bigAvatar(ct core.Contact, name string) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	size := th.Space(18)
	if img := p.avatar(ct); img != nil {
		ui.Box().Style(style.Width(size), style.Height(size)).Style(style.NoShrink(true), style.Radius(t.Radius.X2l), style.Overflow(style.Clip), style.Background(t.MarkTile)).Label(name).Children(func() {
			ui.Image(func() ui.ImageSource { return img }).Fit(ui.Cover).Style(style.Width(size), style.Height(size))
		})
		return
	}
	kit.AvatarSized(name, size).Style(style.Radius(t.Radius.X2l))
}
