package app

import (
	"context"
	"net/url"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	gomail "github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// openLink handles a link activated in mail content: mailto: starts a
// draft to its addresses; http(s) asks first, showing the whole address;
// any other scheme is ignored.
func (a *App) openLink(link string) {
	defer live.Bump() // also the handler of the links rich text and Markdown show (OnLink)
	u, err := url.Parse(link)
	if err != nil {
		return
	}
	switch strings.ToLower(u.Scheme) {
	case "mailto":
		a.mailto(link, a.mail.reader.account())
	case "http", "https":
		a.link, a.linkOpen = link, true
	}
}

// OpenLink handles a link a page shows (the Wit page's answers) as one in
// mail content, but its mailto drafts from the default account: no message
// is shown there, whatever the reader last showed.
func (a *App) OpenLink(link string) {
	defer live.Bump() // called from the platform, outside the view's handlers
	if u, err := url.Parse(link); err == nil && strings.EqualFold(u.Scheme, "mailto") {
		a.mailto(link, 0)
		return
	}
	a.openLink(link)
}

// IsMailto reports whether link is a mailto: link (RFC 6068).
func IsMailto(link string) bool {
	_, err := gomail.ParseMailto(link)
	return err == nil
}

// mailto starts a new draft from account acc (0: the default one) as the
// link fills it (core.NewMailtoDraft), and opens it in a compose window.
func (a *App) mailto(link string, acc int64) {
	a.mailtoWith(link, acc, false)
}

func (a *App) mailtoWith(link string, acc int64, fromProgram bool) {
	if acc == 0 {
		acc = a.defaultAccount()
	}
	var id int64
	a.do(func(ctx context.Context) error {
		var d core.Draft
		var err error
		if fromProgram {
			d, err = a.svc.NewProgramMailtoDraft(ctx, acc, link)
		} else {
			d, err = a.svc.NewMailtoDraft(ctx, acc, link)
		}
		id = d.ID
		return err
	}, func(err error) {
		if err != nil {
			if fromProgram {
				a.plat.ShowWindow()
			}
			a.toastErr(err)
			return
		}
		a.plat.OpenCompose(id)
	})
}

// composeTo starts a new draft from the default account to addr, a parsed
// address (a contact's), and opens it. It skips mailto: links: one would
// split a quoted local part at a comma, and its key lacks the quotes.
func (a *App) composeTo(addr string) {
	acc := a.defaultAccount()
	var id int64
	a.do(func(ctx context.Context) error {
		d, err := a.svc.NewDraft(ctx, acc, "new", 0)
		if err != nil {
			return err
		}
		d.To = []string{gomail.FormatAddress("", addr)} // "a b"@x, quoted as a header needs
		d, err = a.svc.SaveDraft(ctx, d)
		id = d.ID
		return err
	}, func(err error) {
		if err != nil {
			a.toastErr(err)
			return
		}
		a.plat.OpenCompose(id)
	})
}

// defaultAccount is the default account's ID, else the first's that sends; 0 for none.
func (a *App) defaultAccount() int64 {
	for _, acc := range a.accounts {
		if acc.IsDefault {
			return acc.ID
		}
	}
	for _, acc := range a.accounts {
		if !isArchive(acc) { // sends no mail
			return acc.ID
		}
	}
	return 0
}

// linkDialog asks before a link opens: the real address in full, its host
// in bold; Open, Copy link or Cancel (Escape).
func (a *App) linkDialog() {
	c := ui.Current()
	if !a.linkOpen {
		return
	}
	link := a.link
	kit.Dialog(live.Sig(&a.linkOpen), i18n.T("link.title"), kit.DialogOpts{Size: kit.DialogSm, Alert: true, Close: i18n.T("common.close")}, func() {
		ui.Spans(linkSpans(link))
	}, func() {
		kit.Button(i18n.T("common.cancel"), kit.ButtonOpts{Variant: kit.Outline}).OnClick(func() {
			defer live.Bump()
			a.linkOpen = false
		})
		kit.Button(i18n.T("link.copy"), kit.ButtonOpts{Variant: kit.Outline}).OnClick(func() {
			defer live.Bump()
			c.WriteClipboard(link)
			a.linkOpen = false
			a.toast(i18n.T("link.copied"))
		})
		kit.Button(i18n.T("link.open"), kit.ButtonOpts{}).AutoFocus().OnClick(func() {
			defer live.Bump()
			a.linkOpen = false
			a.do(func(context.Context) error { return a.plat.OpenURL(link) }, a.toastErr)
		})
	})
}

// linkSpans are the address with its host in bold.
func linkSpans(link string) []ui.Span {
	u, err := url.Parse(link)
	if err != nil || u.Host == "" {
		return []ui.Span{{Text: link}}
	}
	i := strings.Index(link, u.Host)
	if i < 0 {
		return []ui.Span{{Text: link}}
	}
	j := i + len(u.Host)
	return []ui.Span{{Text: link[:i]}, {Text: gomail.ASCIIHost(u.Host), Style: s.FontWeight(theme.BoldWeight)}, {Text: link[j:]}}
}
