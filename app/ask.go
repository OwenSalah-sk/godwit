package app

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// askPage is the Wit section: the conversations in the sidebar and, in the
// content, the Wit page (an embedded web page) showing the route's one (0:
// a new one).
type askPage struct {
	a       *App
	convs   []core.Conversation
	list    latest                 // the conversations; only the newest read applies
	version int64                  // the Wit page's snapshot as of the last navigation here
	origin  atomic.Pointer[[2]int] // where the Wit page's view is in the window, as last laid out
}

func newAskPage(a *App) *askPage { return &askPage{a: a} }

// convKey is the write-queue key of a conversation's writes.
func convKey(id int64) string { return "conv:" + strconv.FormatInt(id, 10) }

// refresh reads the conversations; navigated to, it tells the Wit page the
// route's one.
func (p *askPage) refresh(hints []events.Event) {
	p.load()
	if hints == nil && p.a.witOpen != nil {
		p.version = p.a.witOpen(p.a.route.ConversationID)
	}
}

func (p *askPage) load() {
	a := p.a
	var cs []core.Conversation
	p.list.Run(a, func(ctx context.Context) (err error) {
		cs, err = a.svc.ListConversations(ctx, "ask")
		return err
	}, func(err error) {
		if err != nil {
			a.toastErr(err)
			return
		}
		p.convs = cs
	})
}

func (p *askPage) title(id int64) string {
	if i := slices.IndexFunc(p.convs, func(c core.Conversation) bool { return c.ID == id }); i >= 0 && p.convs[i].Title != "" {
		return p.convs[i].Title
	}
	return i18n.T("ask.untitled")
}

func (p *askPage) Title() (string, string) {
	conv := p.a.route.ConversationID
	if conv == 0 {
		return "", ""
	}
	return p.title(conv), i18n.T("ask.permissions")
}

// Sidebar: the page switch, New conversation, then the recent ones; a right click deletes one.
func (p *askPage) Sidebar() {
	p.a.sidebarHead()
	live.Page(p.sidebar)
}

func (p *askPage) sidebar() {
	c := ui.Current()
	a := p.a
	t, th := theme.Of(), ui.Untrack(c.Theme)
	newChat := kit.SidebarItem(kit.SidebarItemOpts{OnClick: func() { defer live.Bump(); a.navigate(Route{Page: PageWit}) }}).Style(s.Gap(th.Space(2.5))).Style(s.Margin(0, sidebarInset(), 0, 0))
	newChat.Children(func() {
		kit.SidebarIcon(newChat, "square-pen", false)
		ui.Text(i18n.T("ask.new"))
	})
	if len(p.convs) == 0 {
		return
	}
	kit.Text(i18n.T("ask.recent"), t.Text.Xs).Style(s.TextColor(t.Muted)).Style(s.Padding(th.Space(3.5), th.Space(2)+sidebarInset(), th.Space(1.5), th.Space(2)))
	a.sidebarScroll(func() {
		for _, conv := range p.convs {
			id := conv.ID
			on := id == a.route.ConversationID
			kit.SidebarItem(kit.SidebarItemOpts{Selected: on, OnClick: func() { defer live.Bump(); a.navigate(Route{Page: PageWit, ConversationID: id}) }}).
				Children(func() {
					ui.Text(p.title(id)).Style(s.SingleLine(true), s.Grow(1), s.Shrink(1))
					// seen from another conversation: one answering, one waiting on the user
					switch {
					case conv.Answering:
						kit.Spinner().Style(s.Width(th.Space(3.5)), s.Height(th.Space(3.5))).Style(s.NoShrink(true)).Label(i18n.T("wit.thinking"))
					case conv.Awaiting:
						kit.BadgeWith(i18n.T("wit.approval.pending"), kit.BadgeOpts{Tone: kit.BadgeWarning}).Style(s.NoShrink(true))
					}
				}).
				ContextMenu(func(m *ui.Menu) {
					m.Item(i18n.T("ask.delete")).OnClick(func() {
						defer live.Bump()
						p.a.deleteConversation(id)
					})
				})
		}
	})
}

// deleteConversation deletes a conversation; shown, a new one takes its
// place, and it leaves the history.
func (a *App) deleteConversation(id int64) {
	a.writes.Chain(convKey(id), func(ctx context.Context) error { return a.svc.DeleteConversation(ctx, id) }, func(err error) {
		if err != nil {
			a.toastErr(err)
			return
		}
		gone := func(r Route) bool { return r.Page == PageWit && r.ConversationID == id }
		a.history, a.ahead = slices.DeleteFunc(a.history, gone), slices.DeleteFunc(a.ahead, gone)
		if gone(a.route) {
			a.setRoute(Route{Page: PageWit})
			return
		}
		a.pages[PageWit].(*askPage).load()
	})
}

// Content is the Wit page; without a model, how to add one, on a panel.
func (p *askPage) Content() {
	type state struct {
		model bool
		view  ui.NativeWebView
	}
	live.On(func() state { return state{p.a.settings.DefaultModel != "", p.a.witView} }, func(st state) {
		if !st.model {
			kit.Panel(panelRadius()).Style(s.Grow(1)).Children(func() { p.noModel() })
			return
		}
		if st.view != nil {
			view := kit.WebView(st.view).Style(s.Grow(1)) // the page draws its own panels on the window fill (pageViewOptions)
			size := view.Size()
			ui.Effect(func() {
				size.Get()
				if b := view.Bounds(); b.W > 0 {
					p.origin.Store(&[2]int{int(b.X), int(b.Y)})
				}
			})
		}
	})
}

// WitToast shows text, which the Wit page asks for, as a toast of kind
// (kit.ToastSuccess, ToastWarning, ToastError or "") over the page (UI thread).
func (a *App) WitToast(kind, text string) {
	defer live.Bump()
	a.toastAs(kind, text)
}

func (p *askPage) noModel() {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(th.Space(3)), s.Padding(th.Space(6))).Children(func() {
		ui.Text(i18n.T("ask.no_model")).Style(s.TextColor(t.Muted), s.MaxWidth(theme.FormMaxWidth))
		kit.Button(i18n.T("ask.add_model"), kit.ButtonOpts{}).OnClick(live.H(p.a.OpenModels))
	})
}

// WitOrigin is where the Wit page's view is in the window, in DIPs from its
// top-left: the page's menus pop up at their own position plus it. Safe off
// the UI thread; zero before the view has been laid out.
func (a *App) WitOrigin() (x, y int) {
	if p, ok := a.pages[PageWit].(*askPage); ok {
		if o := p.origin.Load(); o != nil {
			return o[0], o[1]
		}
	}
	return 0, 0
}

// OpenMessage opens message id in the reader (a mail the Wit page cites).
func (a *App) OpenMessage(id int64) {
	defer live.Bump() // called from the platform, outside the view's handlers
	var m core.MessageText
	a.query(func(ctx context.Context) (err error) {
		m, err = a.svc.GetMessageText(ctx, id) // no inline image is downloaded for a route
		return err
	}, func(err error) {
		if err != nil {
			a.toastErr(err)
			return
		}
		a.navigate(Route{Page: PageMail, View: core.View{Unified: "inbox"}, ThreadID: m.ThreadID, MessageID: id})
	})
}

// OpenSettings opens the settings, as the app menu's Settings… does.
func (a *App) OpenSettings() {
	defer live.Bump()
	a.navigate(Route{Page: PageSettings})
}

// OpenModels opens the model settings (the Wit page's model chip).
func (a *App) OpenModels() {
	defer live.Bump()
	a.navigate(Route{Page: PageSettings, Settings: "models"})
}

// EditRule opens the rules editor on r, a rule Wit proposed in conversation
// conv as approval when the user asked ask (在编辑器里修改): nothing is
// saved until the user saves it there, which ends the proposal as saved.
func (a *App) EditRule(r core.Rule, conv, approval int64, ask string) {
	defer live.Bump() // called from the platform, outside the view's handlers
	p, ok := a.pages[PageSettings].(*settingsPage)
	if !ok {
		return
	}
	p.rules.witRule = &witProposal{rule: r, conv: conv, approval: approval, ask: ask}
	a.navigate(Route{Page: PageSettings, Settings: "rules"})
}

// NewConversation shows a new conversation, as the sidebar's 新对话 does.
func (a *App) NewConversation() {
	defer live.Bump()
	a.navigate(Route{Page: PageWit})
}

// Search opens the search palette, as ⌘K and ⌘F do: the Wit page forwards
// them, as native shortcuts miss keys it has.
func (a *App) Search() {
	defer live.Bump()
	a.openPalette()
}

// Navigate goes back (dir < 0) or forward (dir > 0), as ⌘[ and ⌘] do: the
// Wit page forwards them, as native shortcuts miss keys it has.
func (a *App) Navigate(dir int) {
	defer live.Bump() // called from the platform, outside the view's handlers
	switch {
	case dir < 0:
		a.back()
	case dir > 0:
		a.forward()
	}
}

// ConversationCreated is told the Wit page's first question made
// conversation id, under snapshot version: while the route still shows
// that version's new conversation it takes id in place (back and forward
// keep it), and the page is told it as a new version, so a page that
// reloaded meanwhile shows it too; the sidebar reads the conversations
// again either way.
func (a *App) ConversationCreated(id, version int64) {
	defer live.Bump() // called from the platform, outside the view's handlers
	p := a.pages[PageWit].(*askPage)
	if r := &a.route; r.Page == PageWit && r.ConversationID == 0 && version == p.version {
		r.ConversationID = id
		if a.witCreated != nil {
			p.version = a.witCreated(id)
		}
	}
	p.load()
}

// SetWitPage gives the App the Wit page's web view and open, which tells
// the page the route's conversation and returns its snapshot version;
// created does the same for a conversation the page's first question made.
// Call it before Start.
func (a *App) SetWitPage(view ui.NativeWebView, open, created func(conv int64) (version int64)) {
	a.witView, a.witOpen, a.witCreated = view, open, created
}

// SetWitAsk gives the App the hand-off of a question, quoting mail, to the
// Wit page (the page starts the run itself, so it follows it and Stop
// works). Call it before Start.
func (a *App) SetWitAsk(ask func(query string, quoted ...core.MessageSummary)) { a.witAsk = ask }

// askWit shows the Wit page with query asked in a new conversation, quoting
// quoted. Without a default model it only navigates: the page says how to
// add one.
func (a *App) askWit(query string, quoted ...core.MessageSummary) {
	a.navigate(Route{Page: PageWit})
	if a.settings.DefaultModel != "" && a.witAsk != nil && strings.TrimSpace(query) != "" {
		a.witAsk(query, quoted...)
	}
}
