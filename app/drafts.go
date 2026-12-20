package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/richtext"
	"github.com/godwit-email/godwit/internal/theme"
)

// draftsView lists the account's local drafts in the inbox's row layout. A
// click chooses one for the pane beside; a double click, Enter or 继续编辑
// opens it in a compose window; its menu deletes it.
func (p *mailPage) draftsView() {
	c := ui.Current()
	t := theme.Of()
	th := ui.Untrack(c.Theme)
	title := func() string {
		title, _ := p.Title()
		if acc, ok := draftsOf(p.folders, p.view); ok {
			if email := p.accountEmail(acc); email != "" {
				title = i18n.Tf("mail.draft.heading", email)
			}
		}
		return title
	}
	kit.Text(live.F(title), t.Text.Xs).Style(style.FontWeight(500), style.TextColor(t.Muted), style.Padding(th.Space(3), th.Space(4), th.Space(2), th.Space(4)))
	drafts := ui.NewMemoFunc(live.F(func() []core.Draft { return slices.Clone(p.drafts) }), sameKeys(func(d core.Draft) int64 { return d.ID }))
	// The empty state goes over the list, not in it, as the mail list's: in an
	// empty list it collapses to nothing once the list's items change (#1160).
	ui.Column().Style(style.Grow(1), style.MinHeight(0)).Children(func() {
		live.On(func() bool { return len(p.serverDrafts) > 0 }, func(hasServer bool) {
			if !hasServer {
				kit.List(drafts, func(d core.Draft) int64 { return d.ID }, func(d core.Draft, r ui.ListRow) {
					// made anew as the draft or what is worked out of it changes
					live.On(func() string { return fmt.Sprint(p.draftByID(d.ID), p.draftView[d.ID]) }, func(string) {
						d := p.draftByID(d.ID)
						p.draftRow(d)
						r.Element().ContextMenu(func(m *ui.Menu) {
							m.Item(i18n.T("mail.draft.delete")).OnClick(func() {
								defer live.Bump()
								p.deleteDraft(d.ID)
							})
						})
					})
				}).Select(live.Sig(&p.draftSel)).OnActivate(func(d core.Draft) { defer live.Bump(); p.a.OpenDraft(d.ID) }).
					RowStyle(style.Padding(th.Space(2.5), th.Space(2))).
					Style(style.Grow(1), style.Padding(0, th.Space(2)))
				return
			}
			ui.ScrollView().Style(style.Grow(1), style.MinHeight(0)).Children(func() {
				ui.Column().Style(style.Width(style.Fill), style.Padding(0, th.Space(2))).Children(func() {
					live.Show(func() bool { return len(p.drafts) > 0 }, func() {
						kit.List(drafts, func(d core.Draft) int64 { return d.ID }, func(d core.Draft, r ui.ListRow) {
							live.On(func() string { return fmt.Sprint(p.draftByID(d.ID), p.draftView[d.ID]) }, func(string) {
								d := p.draftByID(d.ID)
								p.draftRow(d)
								r.Element().OnClick(func() {
									if p.serverDraftSel != 0 {
										p.serverDraftSel = 0
										p.a.route.ThreadID, p.a.route.MessageID = 0, 0
										p.reader.sync(false)
										live.Bump()
									}
								}).ContextMenu(func(m *ui.Menu) {
									m.Item(i18n.T("mail.draft.delete")).OnClick(func() {
										defer live.Bump()
										p.deleteDraft(d.ID)
									})
								})
							})
						}).Select(live.Sig(&p.draftSel)).OnActivate(func(d core.Draft) { defer live.Bump(); p.a.OpenDraft(d.ID) }).
							RowStyle(style.Padding(th.Space(2.5), th.Space(2)))
					})
					kit.Text(i18n.T("mail.draft.on_server"), t.Text.Xs).Style(style.FontWeight(500), style.TextColor(t.Muted), style.Padding(th.Space(3), th.Space(2), th.Space(1.5), th.Space(2)))
					live.On(func() string { return fmt.Sprint(p.serverDrafts, p.serverDraftSel) }, func(string) {
						for _, m := range p.serverDrafts {
							m := m
							row := kit.Pressable(kit.PressableOpts{
								Selected: p.serverDraftSel == m.ID,
								OnClick: func() {
									defer live.Bump()
									p.selectServerDraft(m)
								},
							}).Style(style.Width(style.Fill), style.Padding(th.Space(2.5), th.Space(2)))
							row.ContextMenu(func(menu *ui.Menu) {
								menu.Item(i18n.T("reader.edit_draft")).OnClick(func() {
									defer live.Bump()
									p.a.openServerDraft(m.ID)
								})
							})
							row.Children(func() {
								p.serverDraftRow(m)
							})
						}
					})
				})
			})
		})
		live.Show(func() bool { return len(p.drafts) == 0 && len(p.serverDrafts) == 0 && !p.list.loading }, func() {
			listEmpty(kit.EmptyOpts{Icon: "file-pen", Title: i18n.T("mail.empty")})
		})
	})
}

// draftByID is the loaded draft id, or a zero one.
func (p *mailPage) draftByID(id int64) core.Draft {
	for _, d := range p.drafts {
		if d.ID == id {
			return d
		}
	}
	return core.Draft{ID: id}
}

// draftInfo is what a draft's row and pane show, worked out once per load.
type draftInfo struct {
	preview string
	doc     richtext.Doc
	editing bool // a compose window has it
	cut     bool // doc is not all of the draft: too long to show, so not to approve here
}

// setDrafts parses the loaded drafts, asks the platform which are being
// edited, and drops a choice whose draft is gone.
func (p *mailPage) setDrafts() {
	p.draftView = make(map[int64]draftInfo, len(p.drafts))
	found := false
	for _, d := range p.drafts {
		doc, cut := richtext.FromComposeHTMLCut(d.HTML)
		p.draftView[d.ID] = draftInfo{strings.Join(strings.Fields(doc.PlainText()), " "), doc, p.a.plat.ComposeOpen(d.ID), cut}
		found = found || d.ID == p.draftSel
	}
	if !found {
		p.draftSel = 0
	}
	if p.serverDraftSel != 0 && !slices.ContainsFunc(p.serverDrafts, func(m core.MessageSummary) bool { return m.ID == p.serverDraftSel }) {
		p.serverDraftSel = 0
		p.a.route.ThreadID, p.a.route.MessageID = 0, 0
		p.reader.sync(false)
	}
}

// selectServerDraft opens an un-adopted foreign server draft in the reader,
// where 编辑草稿 turns it into a Godwit draft.
func (p *mailPage) selectServerDraft(m core.MessageSummary) {
	p.draftSel = 0
	p.serverDraftSel = m.ID
	p.a.route.ThreadID, p.a.route.MessageID = m.ThreadID, m.ID
	p.reader.sync(false)
}

// serverDraftRow shows an un-adopted draft stored in the account's server
// Drafts folder using the same compact layout as draftRow.
func (p *mailPage) serverDraftRow(m core.MessageSummary) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	lead := cmp.Or(recipients(m.To), m.FromName, displayName(m.From))
	var img ui.ImageSource
	if len(m.To) > 0 {
		img = p.addrAvatar(m.To[0], 0)
	} else if m.From != "" {
		img = p.addrAvatar(m.From, 0)
	}
	withAvatar(lead, img, func() {
		ui.Row().Style(style.Gap(th.Space(1.5))).Children(func() {
			ui.Text(cmp.Or(lead, i18n.T("mail.no_recipient"))).Style(style.FontWeight(500), style.SingleLine(true), style.Grow(1), style.Shrink(1))
			kit.Text(listTime(p.a.clock.Now(), m.Date), t.Text.Xs).Style(style.TextColor(t.Muted))
		})
		ui.Text(cmp.Or(m.Subject, i18n.T("mail.no_subject"))).Style(style.SingleLine(true))
		if m.Snippet != "" {
			kit.Text(m.Snippet, t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.SingleLine(true))
		}
	})
}

// accountByID is the loaded account with id.
func (a *App) accountByID(id int64) (core.Account, bool) {
	for _, acc := range a.accounts {
		if acc.ID == id {
			return acc, true
		}
	}
	return core.Account{}, false
}

func (p *mailPage) accountEmail(id int64) string {
	acc, _ := p.a.accountByID(id)
	return acc.Email
}

// draftRow is the inbox row's lines, beside the avatar of who it goes to
// (names only; "?" for none): who and when, the subject, the start of the
// text, and 编辑中 while a compose window has it.
func (p *mailPage) draftRow(d core.Draft) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	to := recipients(d.To)
	var img ui.ImageSource
	if len(d.To) > 0 {
		img = p.addrAvatar(d.To[0], 0)
	}
	withAvatar(to, img, func() {
		ui.Row().Style(style.Gap(th.Space(1.5))).Children(func() {
			ui.Text(cmp.Or(to, i18n.T("mail.no_recipient"))).Style(style.FontWeight(500), style.SingleLine(true), style.Grow(1), style.Shrink(1)) // the lead line, as a list row's
			kit.Text(listTime(p.a.clock.Now(), d.UpdatedAt), t.Text.Xs).Style(style.TextColor(t.Muted))
		})
		ui.Text(cmp.Or(d.Subject, i18n.T("mail.no_subject"))).Style(style.SingleLine(true))
		if text := p.draftView[d.ID].preview; text != "" {
			kit.Text(text, t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.SingleLine(true))
		}
		if editing := p.draftView[d.ID].editing; editing || d.FromProgram {
			ui.Row().Style(style.Gap(th.Space(1)), style.Margin(th.Space(0.5), 0, 0, 0)).Children(func() {
				if editing {
					draftChip(i18n.T("mail.draft.chip"))
				}
				if d.FromProgram {
					draftChip(i18n.T("mail.draft.from_program"))
				}
			})
		}
	})
}

// draftChip is a small bordered label on a draft: 编辑中, 来自程序的草稿.
func draftChip(text string) {
	kit.BadgeWith(text, kit.BadgeOpts{Tone: kit.BadgeOutline}).Style(style.AlignSelf(style.Start))
}

// recipients are the display names of addresses, joined.
func recipients(to []string) string {
	names := make([]string, len(to))
	for i, a := range to {
		names[i] = displayName(a)
	}
	return strings.Join(names, i18n.T("mail.list_sep"))
}

// draftPane is the reading pane of the drafts folder: the chosen draft as
// last saved (a compose window editing it saves behind this, unseen until
// it closes), or the watermark. A draft gone from the list is not chosen.
func (p *mailPage) draftPane() {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	col := ui.Column().Style(style.Grow(1), style.Shrink(1))
	i := slices.IndexFunc(p.drafts, func(d core.Draft) bool { return d.ID == p.draftSel })
	if i < 0 {
		col.Style(style.Align(style.Center), style.Justify(style.Center)).Children(func() {
			ui.Icon(icons.Bird).Style(style.Width(theme.Watermark), style.Height(theme.Watermark)).Style(style.TextColor(t.Border))
		})
		return
	}
	d := p.drafts[i]
	info := p.draftView[d.ID]
	col.Children(func() {
		p.draftBar(d, info)
		p.draftScroll.Track(ui.ScrollView().Style(style.Grow(1)), d.ID).Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.Padding(th.Space(5), th.Space(7))).Children(func() {
				ui.Column().Style(style.Width(style.Fill), style.MaxWidth(p.a.readerMaxWidth()), style.AlignSelf(style.Center), style.Gap(th.Space(4))).Children(func() { // the reader's column
					kit.Text(cmp.Or(d.Subject, i18n.T("mail.no_subject")), t.Text.Xl).Style(style.FontWeight(600))
					p.draftFields(d)
					ui.Column().Style(style.Padding(th.Space(4), 0, 0, 0), style.BorderColor(t.Border), style.BorderWidth(theme.Hairline, 0, 0, 0)).Children(func() {
						richtext.Render(info.doc, richtext.RenderOptions{OnLink: p.a.openLink})
					})
					draftAttachments(d.Attachments, func(att core.DraftAttachment) { p.a.openDraftAttachment(d.ID, att.ID) })
				})
			})
		})
	})
}

// draftBar heads the pane as the design's notice bar: the sidebar's fill over
// a hairline. A program's draft (ADR 0043) says so beside an icon, with what
// to check; every draft says when it was saved, and that a compose window
// has it, or that it is too long to show whole, so it is checked and sent
// from the compose window instead. 继续编辑 and the send are at its end, the
// send named by why it cannot be pressed when it cannot.
func (p *mailPage) draftBar(d core.Draft, info draftInfo) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	editing, cut := info.editing, d.FromProgram && info.cut // an approval would send text the pane does not show
	send := i18n.T("compose.send")
	if d.FromProgram {
		send = i18n.T("mail.draft.approve")
	}
	sendTip := send
	if cut {
		sendTip = i18n.T("mail.draft.too_long")
	}
	if editing {
		sendTip = i18n.T("mail.draft.send_disabled")
	}
	saved := i18n.FormatTime(d.UpdatedAt.In(p.a.clock.Now().Location()))
	status := i18n.Tf("mail.draft.saved", saved)
	if editing {
		status = i18n.Tf("mail.draft.saved_editing", saved)
	}
	ui.Row().Style(style.Align(style.Center), style.Gap(th.Space(3)), style.Padding(th.Space(2.5), th.Space(4)), style.Background(t.Sidebar), style.BorderColor(t.Border), style.BorderWidth(0, 0, theme.Hairline, 0)).Children(func() {
		if d.FromProgram {
			ui.Icon(icons.Get("info")).Style(style.Width(theme.Icon), style.Height(theme.Icon)).Style(style.NoShrink(true), style.TextColor(t.Muted))
		}
		ui.Column().Style(style.Grow(1), style.Shrink(1), style.MinWidth(0), style.Gap(th.Space(0.5))).Children(func() {
			if d.FromProgram {
				ui.Text(i18n.T("mail.draft.from_program")).Style(style.FontWeight(500))
				status = i18n.T("mail.draft.from_program_help") + " · " + status
			}
			kit.Text(status, t.Text.Xs).Style(style.TextColor(t.Muted))
			if editing {
				kit.Text(i18n.T("mail.draft.notice"), t.Text.Xs).Style(style.TextColor(t.Muted))
			}
			if cut {
				kit.Text(i18n.T("mail.draft.too_long"), t.Text.Xs).Style(style.FontWeight(500))
			}
		})
		kit.Button(i18n.T("mail.draft.edit"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm, Icon: "square-pen"}).Style(style.NoShrink(true)).OnClick(func() { defer live.Bump(); p.a.OpenDraft(d.ID) })
		sendBtn := kit.Button(send, kit.ButtonOpts{Size: kit.SizeSm, Icon: "send", Disabled: editing || cut || p.sending.busy}).Label(sendTip).Style(style.NoShrink(true)).OnClick(func() { defer live.Bump(); p.sendDraft(d) })
		kit.TooltipLabelled(sendBtn, sendTip)
		kit.IconButton("trash-2", i18n.T("mail.draft.delete"), kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeSm}).Style(style.NoShrink(true)).OnClick(func() { defer live.Bump(); p.deleteDraft(d.ID) })
	})
}

// draftFields are the draft's headers: every address it goes to (Cc and Bcc
// when it has them: approving sends to all of them), its subject and sender.
func (p *mailPage) draftFields(d core.Draft) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	fields := [][2]string{{i18n.T("compose.to"), cmp.Or(strings.Join(d.To, ", "), i18n.T("mail.no_recipient"))}}
	if len(d.Cc) > 0 {
		fields = append(fields, [2]string{i18n.T("compose.cc"), strings.Join(d.Cc, ", ")})
	}
	if len(d.Bcc) > 0 {
		fields = append(fields, [2]string{i18n.T("compose.bcc"), strings.Join(d.Bcc, ", ")})
	}
	fields = append(fields, [2]string{i18n.T("compose.subject"), cmp.Or(d.Subject, i18n.T("mail.no_subject"))},
		[2]string{i18n.T("compose.from"), p.accountEmail(d.AccountID)})
	ui.Column().Style(style.Gap(th.Space(2))).Children(func() {
		for _, f := range fields {
			ui.Row().Style(style.Gap(th.Space(3))).Children(func() {
				ui.Text(f[0]).Style(style.TextColor(t.Muted), style.MinWidth(th.Space(14)), style.NoShrink(true))
				ui.Text(f[1]).Style(style.Grow(1), style.Shrink(1))
			})
		}
	})
}

// draftAttachments are the draft's attachments as the reader's chips; a
// click on one opens it (open).
func draftAttachments(atts []core.DraftAttachment, open func(core.DraftAttachment)) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	ui.Row().Style(style.Wrap(true), style.Gap(th.Space(2))).Children(func() {
		for _, att := range atts {
			kit.Block(ui.Row(), kit.ToneOutline).Style(style.Width(theme.DraftAttachmentWidth)).Style(style.Padding(th.Space(2), th.Space(3))).Children(func() {
				kit.Pressable(kit.PressableOpts{OnClick: func() { defer live.Bump(); open(att) }}).Style(style.Grow(1)).Style(style.Shrink(1)).Style(style.Gap(th.Space(3))).Children(func() {
					kit.Tile(th.Space(7), th.Space(8.5), kit.ToneTint).Children(func() {
						kit.Text(fileKind(core.AttachmentInfo{Filename: att.Filename, ContentType: att.ContentType}), t.Text.Xs).Style(style.TextColor(t.Muted))
					})
					ui.Column().Style(style.Shrink(1)).Children(func() {
						ui.Text(att.Filename).Style(style.SingleLine(true))
						kit.Text(byteSize(att.Size), t.Text.Xs).Style(style.TextColor(t.Muted))
					})
				})
			})
		}
	})
}

// openDraftAttachment opens attachment id of draft draftID with its
// application, as openAttachment does a received one. UI thread.
func (a *App) openDraftAttachment(draftID, id int64) {
	a.do(func(ctx context.Context) error { return a.OpenDraftAttachment(ctx, draftID, id) }, a.toastErr)
}

// OpenDraftAttachment copies attachment id of draft draftID, under its own
// name, to a new directory in the platform's temporary one, and opens it with
// its application: the draft's file has no extension to choose one by. Close
// removes the copies. Safe off the UI thread.
func (a *App) OpenDraftAttachment(ctx context.Context, draftID, id int64) error {
	files, err := a.svc.DraftAttachmentFiles(ctx, draftID, []int64{id})
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return fmt.Errorf("attachment %d not found in draft %d", id, draftID)
	}
	dir, err := a.tempDir(a.plat.TempDir())
	if err != nil {
		return err
	}
	f := files[0]
	dst := filepath.Join(dir, core.AttachmentInfo{Filename: f.Filename, ContentType: f.ContentType}.Name()) // as the reader names it: a forwarded message gets .eml (#942)
	if err := cloneFile(f.Path, dst); err != nil {
		return err
	}
	return a.plat.OpenPath(dst)
}

func (p *mailPage) deleteDraft(id int64) {
	a := p.a
	a.writes.Chain(fmt.Sprintf("draft:%d", id), func(ctx context.Context) error { return a.svc.DeleteDraft(ctx, id) }, func(err error) {
		if err != nil {
			a.toastErr(err)
		} else {
			a.plat.DraftDeleted(id)
		}
		p.reload()
	})
}

// draftSend is the pane's send: busy while a call is out, and the warnings a
// plugin raised for revision rev of draft id, shown until sent or cancelled.
type draftSend struct {
	busy     bool
	ask      bool
	id, rev  int64
	warnings core.SendCheck
}

// sendDraft queues the draft as last saved, a program's through ApproveDraft
// (批准并发送): either way only the revision shown. A compose window opened
// since the pane was drawn owns the draft, so it is refused here, not at render.
func (p *mailPage) sendDraft(d core.Draft) {
	p.doSend(d.ID, d.Revision, func(ctx context.Context) error {
		if d.FromProgram {
			return p.a.svc.ApproveDraft(ctx, d.ID, d.Revision)
		}
		return p.a.svc.SendRevision(ctx, d.ID, d.Revision)
	})
}

func (p *mailPage) doSend(id, rev int64, call func(context.Context) error) {
	a := p.a
	if p.sending.busy {
		return
	}
	if a.plat.ComposeOpen(id) {
		a.toast(i18n.T("mail.draft.send_disabled"))
		p.reload() // refresh the chip and the disabled button
		return
	}
	p.sending.busy = true
	a.writes.Chain(fmt.Sprintf("draft:%d", id), call, func(err error) {
		p.sending.busy = false
		var warn *core.SendWarningsError
		switch {
		case err == nil:
			a.plat.DraftDeleted(id)
			p.draftSel = 0
		case errors.As(err, &warn):
			p.sending.ask, p.sending.id, p.sending.rev, p.sending.warnings = true, id, rev, warn.Check
			return
		default:
			a.toastErr(err) // blocked, stale and the rest read from humanize
		}
		p.reload()
	})
}

// sendDialog lists the plugins' warnings; 仍然发送 sends with their digest.
func (p *mailPage) sendDialog() {
	if !p.sending.ask {
		return
	}
	s := p.sending
	warningsDialog(&p.sending.ask, s.warnings, func() {
		p.doSend(s.id, s.rev, func(ctx context.Context) error {
			return p.a.svc.SendAcknowledgedRevision(ctx, s.id, s.rev, s.warnings.Digest)
		})
	})
}

// warningsDialog lists check's warnings while *ask; 仍然发送 closes it and
// calls anyway, so it sends once.
func warningsDialog(ask *bool, check core.SendCheck, anyway func()) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	kit.Dialog(live.Sig(ask), i18n.T("compose.send"), kit.DialogOpts{Close: i18n.T("common.close")}, func() {
		ui.Column().Style(style.Gap(th.Space(3))).Children(func() {
			for _, w := range check.Warnings {
				ui.Column().Children(func() {
					ui.Text(i18n.Tf("compose.warn", w.Message))
					kit.Text(i18n.Tf("compose.warn.from", w.Plugin), t.Text.Xs).Style(style.TextColor(t.Muted))
				})
			}
		})
	}, func() {
		kit.Button(i18n.T("common.cancel"), kit.ButtonOpts{Variant: kit.Outline}).OnClick(func() {
			defer live.Bump()
			*ask = false
		})
		kit.Button(i18n.T("compose.send_anyway"), kit.ButtonOpts{}).OnClick(func() {
			defer live.Bump()
			*ask = false
			anyway()
		})
	})
}
