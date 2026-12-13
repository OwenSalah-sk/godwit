package app

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// mcpSendState is the confirmation of godwit mcp's send requests (每次确认):
// the oldest waiting one in a dialog over the window, which comes to the
// front with a notification pointing to it. Only its 发送 sends; closing it
// drops the request. A plugin's warnings on 发送 show as the draft list's,
// with 仍然发送; closing them drops the request too.
type mcpSendState struct {
	open     bool
	req      core.MCPSend
	notified map[int64]bool // requests already brought to the front
	warned   bool           // the warnings dialog shows
	warnID   int64          // the request warned about
	warnings core.SendCheck
	sent     bool   // 发送 closed the dialog: closing it sends rather than drops
	anyway   bool   // 仍然发送 closed the warnings
	changed  bool   // the shown request was replaced: the dialog says so
	hold     bool   // 发送 waits mcpSendHold after a replacement, so what it sends was seen
	unhold   func() // stops the hold's timer
}

// mcpSendHold is how long 发送 stays off after the shown request changes.
const mcpSendHold = 2 * time.Second

// loadMCPSends reads the waiting requests after mcp_sends.changed, at the
// first load and on a click of the backend's notification of one.
func (a *App) loadMCPSends() {
	var ps []core.MCPSend
	a.do(func(ctx context.Context) (err error) {
		ps, err = a.svc.PendingMCPSends(ctx)
		return err
	}, func(err error) {
		if err != nil {
			a.toastErr(err)
			return
		}
		a.showMCPSends(ps)
	})
}

// showMCPSends shows the oldest of ps, unless one shows already; a new
// request brings the window to the front and is notified once, unless it
// replaces one the dialog shows.
func (a *App) showMCPSends(ps []core.MCPSend) {
	s := &a.mcpSend
	if s.open && slices.ContainsFunc(ps, func(p core.MCPSend) bool { return p.ID == s.req.ID }) {
		return
	}
	shown := s.open
	s.open = len(ps) > 0
	if !s.open {
		return
	}
	s.req = ps[0]
	if s.unhold != nil {
		s.unhold()
	}
	s.changed, s.hold, s.unhold = shown, shown, nil
	if shown {
		s.unhold = a.after(mcpSendHold, func() { s.hold = false })
	}
	if s.notified == nil {
		s.notified = map[int64]bool{}
	}
	fresh := !s.notified[s.req.ID] && !shown
	s.notified[s.req.ID] = true
	if !fresh {
		return
	}
	a.plat.ShowWindow()
	subject := s.req.Subject // as the program wrote it: a notification never shows what masking hid
	if subject == "" {
		subject = i18n.T("mail.no_subject")
	}
	n := Notification{ID: "mcp_send:" + strconv.FormatInt(s.req.ID, 10), Title: "Godwit", Body: i18n.Tf("mcp_send.notify", subject)}
	plat, logf := a.plat, a.logf
	a.do(func(context.Context) error {
		if plat.NotificationsSupported() {
			if err := plat.Notify(n); err != nil {
				logf("notify: MCP send: %v", err)
			}
		}
		return nil
	}, nil)
}

// mcpSendDialog asks about godwit mcp's send request (mcpSendView): 发送
// sends it, closing drops it. Plugins' warnings show in place of it, the
// request waiting behind them. Each dialog is made as it opens, and closing
// it resolves the request.
func (a *App) mcpSendDialog() {
	s := &a.mcpSend
	live.Show(func() bool { return s.warned }, func() {
		warningsDialog(&s.warned, s.warnings, func() { s.anyway = true })
	})
	ui.Watch(live.F(func() bool { return s.warned }), func(on, was bool) {
		if was && !on {
			a.mcpWarningsClosed()
		}
	})
	live.On(func() int64 {
		if !s.open || s.warned {
			return 0
		}
		return s.req.ID // a request replaced while it shows is shown anew
	}, func(id int64) {
		if id != 0 {
			a.mcpSendView()
		}
	})
	ui.Watch(live.F(func() bool { return s.open }), func(on, was bool) {
		if was && !on {
			a.mcpSendClosed()
		}
	})
}

// mcpWarningsClosed sends the request warned about, if 仍然发送 closed the
// warnings, or drops it.
func (a *App) mcpWarningsClosed() {
	s := &a.mcpSend
	w, id, anyway := s.warnings, s.warnID, s.anyway
	s.anyway = false
	a.do(func(ctx context.Context) error {
		return a.svc.ResolveMCPSendAcknowledged(ctx, id, w.Digest, anyway)
	}, func(err error) {
		var warn *core.SendWarningsError
		switch {
		case errors.As(err, &warn): // the checks changed: warned again
			s.warned, s.warnings = true, warn.Check
		case err != nil:
			a.toastErr(err)
		case anyway:
			a.plat.DraftDeleted(w.DraftID)
		}
	})
}

// mcpSendClosed sends the request shown, if 发送 closed it, or drops it.
func (a *App) mcpSendClosed() {
	s := &a.mcpSend
	id, draft, sent := s.req.ID, s.req.Draft.ID, s.sent
	s.sent = false
	a.do(func(ctx context.Context) error { return a.svc.ResolveMCPSend(ctx, id, sent) }, func(err error) {
		var warn *core.SendWarningsError
		switch {
		case errors.As(err, &warn):
			s.warned, s.warnID, s.warnings = true, id, warn.Check
		case err != nil:
			a.toastErr(err)
		case sent:
			a.plat.DraftDeleted(draft)
		}
	})
}

// mcpSendView is the request: its sending account, every recipient (a
// first-time one marked), subject, body and attachments.
func (a *App) mcpSendView() {
	c := ui.Current()
	s := &a.mcpSend
	t, th := theme.Of(), ui.Untrack(c.Theme)
	r, d := s.req, s.req.Draft
	kit.Dialog(live.Sig(&s.open), i18n.T("mcp_send.title"), kit.DialogOpts{Desc: i18n.T("mcp_send.desc"), Close: i18n.T("common.close")}, func() {
		field := func(label string, body func()) {
			ui.Row().Style(style.Gap(th.Space(3)), style.Align(style.Start)).Children(func() {
				kit.Text(label, t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.Width(th.Space(16))).Style(style.NoShrink(true))
				ui.Column().Style(style.Grow(1), style.Shrink(1), style.Gap(th.Space(1))).Children(body)
			})
		}
		if s.changed {
			kit.Text(i18n.T("mcp_send.changed"), t.Text.Xs).Style(style.TextColor(t.Muted))
		}
		field(i18n.T("compose.from"), func() { ui.Text(r.From).Selectable() })
		for _, l := range []struct {
			label string
			addrs []string
		}{{i18n.T("compose.to"), d.To}, {i18n.T("compose.cc"), d.Cc}, {i18n.T("compose.bcc"), d.Bcc}} {
			if len(l.addrs) == 0 {
				continue
			}
			field(l.label, func() {
				for _, addr := range l.addrs {
					ui.Row().Style(style.Gap(th.Space(2)), style.Align(style.Center)).Children(func() {
						ui.Text(addr).Style(style.FontWeight(500)).Selectable()
						if slices.ContainsFunc(r.FirstTime, func(f string) bool { return mail.AddrKey(f) == mail.AddrKey(addr) }) {
							kit.Badge(i18n.T("mcp_send.first"))
						}
					})
				}
			})
		}
		field(i18n.T("compose.subject"), func() { ui.Text(d.Subject).Selectable() })
		ui.Text(mail.HTMLToText(d.HTML)).Selectable().Style(style.Padding(th.Space(3), 0, 0, 0), style.BorderColor(t.Border), style.BorderWidth(theme.Hairline, 0, 0, 0))
		draftAttachments(d.Attachments, func(att core.DraftAttachment) { a.openDraftAttachment(d.ID, att.ID) })
	}, func() {
		kit.Button(i18n.T("common.cancel"), kit.ButtonOpts{Variant: kit.Outline}).OnClick(func() {
			defer live.Bump()
			s.open = false
		})
		kit.Button(i18n.T("compose.send"), kit.ButtonOpts{}).Disabled(live.F(func() bool { return s.hold })).OnClick(func() {
			defer live.Bump()
			if a.plat.ComposeOpen(d.ID) { // its window may hold edits not saved yet, as the draft list's Send knows
				a.toast(i18n.T("mail.draft.send_disabled"))
			} else {
				s.open, s.sent = false, true
			}
		})
	})
}
