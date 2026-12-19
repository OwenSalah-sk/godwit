package app

import (
	"cmp"
	"context"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/theme"
)

// palCard is what a mail's preview card loads: the sender's avatar, as the
// reader's, and the names of its attachments.
type palCard struct {
	avatar ui.ImageSource
	atts   []string
}

// preview builds the card of m: avatar, sender, full time, folder, subject,
// the start of the body with the query marked, and the attachments.
func (p *palette) preview(m core.MessageSummary) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	pc := p.card(m)
	name := cmp.Or(m.FromName, displayName(m.From))
	ui.Row().Style(s.Gap(th.Space(2.5)), s.Align(s.Center)).Children(func() {
		kit.AvatarImage(name, pc.avatar)
		ui.Column().Style(s.Shrink(1)).Children(func() {
			ui.Text(name).Style(s.FontWeight(500), s.SingleLine(true))
			kit.Text(senderDate(p.a.clock.Now(), m.SentAt), t.Text.Xs).Style(s.TextColor(t.Muted)).Style(s.SingleLine(true))
		})
	})
	if _, ok := p.a.mail.folder(m.FolderID); ok {
		kit.Text(p.a.mail.folderLine(messageItem(m)), t.Text.Xs).Style(s.TextColor(t.Muted)).Style(s.SingleLine(true))
	}
	marked(cmp.Or(m.Subject, i18n.T("mail.no_subject")), p.hl).Style(s.FontWeight(500), s.MaxLines(2))
	if m.Snippet != "" {
		marked(m.Snippet, p.hl).Style(s.FontSize(t.Text.Xs), s.TextColor(t.Muted), s.MaxLines(4))
	}
	for _, f := range pc.atts {
		ui.Row().Style(s.Gap(th.Space(1.5)), s.Align(s.Center)).Children(func() {
			ui.Icon(icons.Get("paperclip")).Style(s.Width(theme.IconSm), s.Height(theme.IconSm)).Style(s.TextColor(t.Muted))
			kit.Text(f, t.Text.Xs).Style(s.SingleLine(true)).Style(s.Shrink(1))
		})
	}
}

// card is m's palCard, loading it off the UI thread the first time. The
// avatar keeps to the remote-image setting, never this message's manual
// permission, and waits while settings are unsaved, as the reader's does.
func (p *palette) card(m core.MessageSummary) *palCard {
	if pc := p.cards[m.ID]; pc != nil {
		return pc
	}
	pc := &palCard{}
	if p.cards == nil {
		p.cards = map[int64]*palCard{}
	}
	p.cards[m.ID] = pc
	a, id, atts := p.a, m.ID, m.HasAttachments
	settled := a.avatarPolicyVer == a.avatarPolicySavedVer
	var img ui.ImageSource
	var names []string
	a.do(func(ctx context.Context) error {
		if atts {
			mt, err := a.svc.GetMessageText(ctx, id)
			if err != nil {
				return err
			}
			for _, at := range mt.Attachments {
				if !at.Inline {
					names = append(names, at.Filename)
				}
			}
		}
		if !settled {
			return nil
		}
		av, err := a.svc.SenderAvatar(ctx, id, false)
		if err != nil || len(av.Data) == 0 {
			return err
		}
		img, err = avatarImage(av)
		return err
	}, func(error) {
		// shortcut: a failed load leaves the initial and no attachments; show the error if users miss them.
		pc.avatar, pc.atts = img, names
	})
	return pc
}
