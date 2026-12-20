package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/auth"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// accountSaveDelay is how long typing must pause before an account's
// fields save.
const accountSaveDelay = 600 * time.Millisecond

// accountForm is an account's editable fields. A field with an unconfirmed
// edit keeps what the user typed; otherwise it follows the account, though
// not to a snapshot read before its last confirmed save.
type accountForm struct {
	name, alias, ai string
	sync, okSync    core.SyncRange // the sync range shown, and the account's
	ok              core.Account   // the values last confirmed
	okAt            uint64         // a.loads.Gen() when ok was confirmed; older loads are stale
	edits           [3]fieldEdit   // fieldName, fieldAlias, fieldAI
	syncBusy        int            // sync-range writes in flight
	pollMinutes     int
	pollBusy        int
}

// An account form's text fields: the indexes of its edits.
const (
	fieldName = iota
	fieldAlias
	fieldAI
)

// fieldEdit is one text field's debounce: typing restarts it, and only the
// newest edit's result counts.
type fieldEdit struct {
	gen     uint64
	pending bool
	stop    func()
}

func (f *accountForm) field(i int) *string { return [...]*string{&f.name, &f.alias, &f.ai}[i] }

func accountField(acc core.Account, i int) string {
	return [...]string{acc.Name, acc.Alias, acc.AIInstructions}[i]
}

func fieldPatch(i int, v string) core.AccountPatch {
	switch i {
	case fieldName:
		return core.AccountPatch{Name: &v}
	case fieldAlias:
		return core.AccountPatch{Alias: &v}
	}
	return core.AccountPatch{AIInstructions: &v}
}

// aiTooLong reports whether AI instructions are longer than core accepts.
func aiTooLong(s string) bool {
	return utf8.RuneCountInString(strings.TrimSpace(s)) > core.MaxAIInstructions
}

type serverForm struct {
	imapHost, imapPort, smtpHost, smtpPort, username string
	jmapURL                                          string // a JMAP account's session URL, or an EWS one's EWS URL, in place of IMAP and SMTP
	jmap, ews                                        bool   // jmapURL is a JMAP or EWS URL
	imapSec, smtpSec                                 core.Security
	sendLogin                                        bool   // SMTP signs in with a password: its own username and password may be set
	smtpUsername, smtpSecret                         string // smtpSecret "" keeps the stored one
}

func (p *settingsPage) form(acc core.Account) *accountForm {
	f := p.forms[acc.ID]
	if f == nil {
		f = &accountForm{ok: acc, name: acc.Name, alias: acc.Alias, ai: acc.AIInstructions, sync: acc.Sync, okSync: acc.Sync}
		p.forms[acc.ID] = f
	}
	if p.a.accountsGen > f.okAt {
		for i := range f.edits {
			if v := accountField(acc, i); !f.edits[i].pending && v != accountField(f.ok, i) {
				*f.field(i) = v
			}
		}
		f.ok = acc
	}
	if f.syncBusy == 0 && acc.Sync != f.okSync {
		f.sync, f.okSync = acc.Sync, acc.Sync
	}
	if f.pollBusy == 0 {
		f.pollMinutes = acc.IMAPPollMinutes
	}
	return f
}

// edited saves field i once typing in it pauses.
func (p *settingsPage) edited(id int64, f *accountForm, i int) {
	e := &f.edits[i]
	e.gen++
	e.pending = true
	if e.stop != nil {
		e.stop()
	}
	e.stop = p.a.after(accountSaveDelay, func() {
		e.stop = nil
		p.saveField(id, f, i)
	})
}

// cancelEdits drops the account's edits not yet saved.
func (f *accountForm) cancelEdits() {
	for i := range f.edits {
		if e := &f.edits[i]; e.stop != nil {
			e.stop()
			e.stop, e.pending = nil, false
		}
	}
}

// commitEdits saves at once every field still waiting for typing to pause.
func (p *settingsPage) commitEdits() {
	p.commitSignatureName()
	p.commitCode()
	for id, f := range p.forms {
		for i := range f.edits {
			if e := &f.edits[i]; e.stop != nil {
				e.stop()
				e.stop = nil
				p.saveField(id, f, i)
			}
		}
	}
}

// signatureFlushWait is how long closing waits for the signature page's save.
const signatureFlushWait = 2 * time.Second

// errSignatureUnsaved is why closing asks when the signature page did not save.
var errSignatureUnsaved = errors.New("the signature was not saved")

// signature has the signature page show signature id: made at the first
// one shown, switched outside the frame (making a web view may run the
// event loop).
func (p *settingsPage) signature(id int64) {
	if p.sigShown == id || p.sigPosted || p.sigErr != nil {
		return
	}
	p.sigPosted = true
	p.a.onUI(func() {
		p.sigPosted = false
		if p.sigView == nil {
			if p.sigView, p.sigShow, p.sigFlush, p.sigClose, p.sigErr = p.a.plat.NewSignatureView(); p.sigErr != nil {
				p.a.logf("the signature page: %v", p.sigErr)
				return
			}
		}
		p.sigShow(id)
		p.sigShown = id
	})
}

// SignatureHTML is told the signature page asked for the HTML mode, its
// edit saved: the native code editor takes its place.
func (a *App) SignatureHTML() {
	defer live.Bump() // called from the platform, outside the view's handlers
	a.pages[PageSettings].(*settingsPage).openCode()
}

// flushSignature has the signature page save its edit, then calls then
// with errSignatureUnsaved if it failed or did not answer within
// signatureFlushWait. A save that succeeds after that calls then(nil)
// again: a close that asked only for it goes on.
func (p *settingsPage) flushSignature(then func(error)) {
	if p.sigFlush == nil {
		then(nil)
		return
	}
	timedOut, answered := false, false
	stop := p.a.after(signatureFlushWait, func() {
		timedOut = true
		then(errSignatureUnsaved)
	})
	p.sigFlush(func(ok bool) {
		if answered {
			return
		}
		answered = true
		switch {
		case !timedOut:
			stop()
			if !ok {
				then(errSignatureUnsaved)
			} else {
				then(nil)
			}
		case ok:
			then(nil)
		}
	})
}

// closeSignature closes the signature page, if made (the App closing).
func (p *settingsPage) closeSignature() {
	if p.sigClose != nil {
		p.sigClose()
	}
	p.sigView, p.sigShow, p.sigFlush, p.sigClose = nil, nil, nil, nil
}

// saveField writes field i as it is now, after the account's earlier
// writes; a failure of its newest edit restores the last confirmed value.
func (p *settingsPage) saveField(id int64, f *accountForm, i int) {
	a, e := p.a, &f.edits[i]
	if i == fieldAI && aiTooLong(f.ai) {
		return // stays pending, so the text stays for the user to shorten
	}
	gen := e.gen
	p.write(id, fieldPatch(i, *f.field(i)), func(saved core.Account, err error) {
		if err == nil {
			f.ok, f.okAt = saved, a.loads.Gen()
		}
		if gen != e.gen {
			return
		}
		e.pending = false
		if err != nil {
			*f.field(i) = accountField(f.ok, i)
			a.toastErr(err)
		}
	})
}

// write runs UpdateAccount after the account's earlier writes. On success
// the returned account replaces the shown one at once; either way the
// accounts reload.
func (p *settingsPage) write(id int64, patch core.AccountPatch, done func(saved core.Account, err error)) {
	a, update := p.a, p.update
	var saved core.Account
	a.writes.Chain(accountRoute(id), func(ctx context.Context) (err error) {
		saved, err = update(ctx, id, patch)
		return err
	}, func(err error) {
		if err == nil {
			a.mergeAccount(saved)
		}
		if done != nil {
			done(saved, err)
		}
		a.load()
	})
}

// mergeAccount shows acc in place of the account's older copy.
func (a *App) mergeAccount(acc core.Account) {
	a.accountsVer++
	for i := range a.accounts {
		if a.accounts[i].ID == acc.ID {
			a.accounts[i] = acc
		} else if acc.IsDefault {
			a.accounts[i].IsDefault = false
		}
	}
}

// patch writes a command (default, sync range); a failure shows as a toast.
func (p *settingsPage) patch(id int64, patch core.AccountPatch, done func(err error)) {
	p.write(id, patch, func(_ core.Account, err error) {
		if done != nil {
			done(err)
		}
		p.a.toastErr(err)
	})
}

func (p *settingsPage) makeDefault(id int64) {
	for i := range p.a.accounts {
		p.a.accounts[i].IsDefault = p.a.accounts[i].ID == id
	}
	on := true
	p.patch(id, core.AccountPatch{IsDefault: &on}, nil)
}

func (p *settingsPage) setLabelKeywords(id int64, on bool) {
	for i := range p.a.accounts {
		if p.a.accounts[i].ID == id {
			p.a.accounts[i].LabelKeywords = on
		}
	}
	p.patch(id, core.AccountPatch{LabelKeywords: &on}, nil)
}

func (p *settingsPage) setServerDrafts(id int64, on bool) {
	for i := range p.a.accounts {
		if p.a.accounts[i].ID == id {
			p.a.accounts[i].ServerDrafts = on
		}
	}
	p.patch(id, core.AccountPatch{ServerDrafts: &on}, nil)
}

func (p *settingsPage) setSync(id int64, f *accountForm) {
	r := f.sync
	f.syncBusy++
	p.patch(id, core.AccountPatch{Sync: &r}, func(err error) {
		if f.syncBusy--; err != nil && f.syncBusy == 0 {
			f.sync = f.okSync
		}
	})
}

func (p *settingsPage) readUsage(id int64) {
	a := p.a
	archive := a.isArchiveID(id)
	var n int64
	a.query(func(ctx context.Context) (err error) {
		if archive {
			n, err = a.svc.ArchiveUsage(ctx, id)
		} else {
			n, err = a.svc.AttachmentCacheUsage(ctx, id)
		}
		return err
	}, func(err error) {
		if err != nil {
			a.toastErr(err)
			return
		}
		p.usage[id] = n
	})
}

// recheckSending checks a receive-only account's servers again: a pass makes
// it send, a failure says which step failed.
func (p *settingsPage) recheckSending(id int64) {
	a := p.a
	if p.rechecking[id] {
		return
	}
	p.rechecking[id] = true
	var r core.CheckReport
	a.do(func(ctx context.Context) error {
		var err error
		r, err = a.svc.RecheckSending(ctx, id)
		return err
	}, func(err error) {
		delete(p.rechecking, id)
		switch {
		case err != nil:
			a.toastErr(err)
		case r.OK():
			a.toastAs(kit.ToastSuccess, i18n.T("settings.account.receive_only.resumed"))
			a.load()
		default:
			a.toastAs(kit.ToastWarning, i18n.T("settings.account.receive_only.still"))
		}
	})
}

// reauthorize signs in again in the browser; with the user's own OAuth
// client, once they confirm it on the account's page.
func (p *settingsPage) reauthorize(acc core.Account) {
	if acc.OAuthClientID == "" {
		p.startReauth(acc, core.OAuthClient{Account: acc.ID})
		return
	}
	p.a.navigate(Route{Page: PageSettings, Settings: accountRoute(acc.ID)})
	p.openDialog("client", acc) // after navigate, whose refresh closes dialogs
}

// startReauth signs in again in the browser with client, then gives the
// account the new tokens after its earlier writes. The sign-in is the
// account's, not the page's: it lands though the user left the page.
// ponytail: the wait has no cancel button; closing the app cancels it.
func (p *settingsPage) startReauth(acc core.Account, client core.OAuthClient) {
	a, id := p.a, acc.ID
	p.reauth[id] = true // its button is disabled meanwhile: nothing supersedes this sign-in
	new(browserLogin).Start(a, signInRequest{Provider: acc.Provider, Hint: acc.Email, Client: client}, func(s signIn, err error) {
		if err != nil {
			delete(p.reauth, id)
			delete(p.toGraph, id)
			a.toastErr(err)
			return
		}
		a.writes.Chain(accountRoute(id), func(ctx context.Context) error { return a.svc.Reauthorize(ctx, id, s.Flow) }, func(err error) {
			delete(p.reauth, id)
			switch {
			case err != nil:
				delete(p.toGraph, id)
				a.toastErr(err)
			case p.toGraph[id]: // the switch asked for this sign-in
				p.switchToGraph(acc, true)
			default:
				a.toastAs(kit.ToastSuccess, i18n.T("settings.account.reauth.done"))
			}
			a.load()
		})
	})
}

// canSwitchGraph reports that the account may move to Microsoft Graph in
// place: an Outlook account receiving over IMAP with OAuth.
func canSwitchGraph(acc core.Account, prov auth.Provider) bool {
	return acc.AuthType == "oauth" && acc.Receiving.Protocol == auth.IMAP && canGraph(prov)
}

// switchToGraph moves the account to Microsoft Graph after its earlier
// writes. A sign-in that does not allow Graph signs in again in the browser,
// once, and then switches; signedIn is that second try.
func (p *settingsPage) switchToGraph(acc core.Account, signedIn bool) {
	a, id := p.a, acc.ID
	if p.toGraph[id] && !signedIn { // one already runs, or waits for its sign-in
		return
	}
	p.toGraph[id] = true // its buttons are disabled meanwhile, and signing in again
	a.writes.Chain(accountRoute(id), func(ctx context.Context) error {
		_, err := a.svc.SwitchToGraph(ctx, id)
		return err
	}, func(err error) {
		switch {
		case errors.Is(err, core.ErrGraphConsent) && !signedIn && acc.OAuthClientID == "":
			a.toastAs(kit.ToastWarning, i18n.T("settings.account.graph.consent"))
			p.startReauth(acc, core.OAuthClient{Account: id}) // toGraph stays: it switches once signed in
		case err != nil:
			delete(p.toGraph, id)
			a.toastErr(err)
		default:
			delete(p.toGraph, id)
			a.toastAs(kit.ToastSuccess, i18n.T("settings.account.graph.done"))
		}
		a.load()
	})
}

// graphButton offers switchToGraph; banner: in a warning's tone.
func (p *settingsPage) graphButton(acc core.Account, banner bool) {
	o := kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm, Disabled: p.toGraph[acc.ID] || p.reauth[acc.ID]}
	if banner && !o.Disabled {
		o.Tone = kit.ToneWarning
	}
	kit.Button(i18n.T("settings.account.graph.switch"), o).Style(style.NoShrink(true)).OnClick(func() { defer live.Bump(); p.switchToGraph(acc, false) })
}

// accountProvider is the account's provider, or "other IMAP".
func accountProvider(a *App, acc core.Account) auth.Provider {
	for _, pr := range auth.ListProviders() { // the same binary's table: no round trip while drawing
		if pr.ID == acc.Provider {
			return pr
		}
	}
	return otherProvider
}

// secretName is what the account's password is called: 授权码, 密码…
func secretName(pr auth.Provider) string {
	if s := tr("onboarding.login." + loginOf(pr)); s != "" && loginOf(pr) != "oauth" {
		return s
	}
	return i18n.T("onboarding.login.password")
}

func formatBytes(n int64) string {
	if n < 1024 {
		return strconv.FormatInt(n, 10) + " B"
	}
	v, unit := float64(n)/1024, 0
	for v >= 1024 && unit < 3 {
		v /= 1024
		unit++
	}
	return strconv.FormatFloat(v, 'f', 1, 64) + " " + string("KMGT"[unit]) + "B"
}

func (p *settingsPage) accountView(acc core.Account) {
	c := ui.Current()
	a := p.a
	t, th := theme.Of(), ui.Untrack(c.Theme)
	f := p.form(acc)
	prov := accountProvider(a, acc)

	ui.Column().Style(style.Gap(theme.HeadingGap)).Children(func() {
		pageHeading(accountAddr(acc), "")
		ui.Row().Style(style.Wrap(true), style.Gap(th.Space(2)), style.Align(style.Center)).Children(func() {
			meta := providerName(prov)
			if isArchive(acc) {
				meta = i18n.T("mail.archive.kind")
			}
			if acc.Folders > 0 { // 0 until the first sync
				meta += " · " + i18n.Tf("settings.account.folders", acc.Folders)
			}
			if acc.IsDefault {
				meta += " · " + i18n.T("settings.account.default")
			}
			if acc.StatusDetail != "" {
				meta += " · " + cmpTr("settings.account.detail."+acc.StatusDetail, acc.StatusDetail)
			}
			ui.Text(meta).Style(style.TextColor(t.Muted))
			if acc.ReceiveOnly {
				kit.Badge(i18n.T("settings.account.receive_only"))
			}
			if isArchive(acc) { // never syncs
				return
			}
			text, dot := cmpTr("settings.account.status."+acc.Status, acc.Status), kit.Attention
			if acc.Status == "ok" {
				dot = kit.OK
				if at, ok := a.syncedAtBy[acc.ID]; ok {
					text = i18n.Tf("shell.sync.synced", a.ago(at))
				}
			}
			ui.Text("·").Style(style.TextColor(t.Muted))
			ui.Row().Style(style.Gap(th.Space(1.5)), style.Align(style.Center)).Children(func() {
				kit.StatusDot(dot)
				ui.Text(text).Style(style.TextColor(t.Muted))
			})
		})
	})

	if acc.Status == "reauth_required" {
		title, msg := i18n.T("settings.account.reauth.title"), i18n.T("settings.account.reauth.unknown")
		// Imported, never signed in: no folder synced yet, but for a POP3
		// account's three local ones (Trash, Archive, Sent).
		if acc.StatusDetail == "credentials_missing" && (acc.Folders == 0 || acc.Receiving.Protocol == auth.POP3 && acc.Folders <= 3) {
			title, msg = "", i18n.T("settings.account.reauth.imported")
		} else if at, ok := a.syncedAtBy[acc.ID]; ok {
			msg = i18n.Tf("settings.account.reauth", a.ago(at))
		}
		if oauthRefused(acc) {
			title, msg = "", i18n.T("shell.sync.refused.reason")
		}
		kit.TitledAlert(kit.ToneWarning, title, msg, func() {
			if oauthRefused(acc) && canSwitchGraph(acc, prov) { // signing in again may not help; Graph may
				p.graphButton(acc, true)
			}
			p.authButton(acc, prov, true)
		})
	}

	row := func(label, desc string, control func() ui.Element) func() {
		return func() { settingRow(label, desc, control) }
	}
	input := func(label, desc string, v *string, i int, placeholder string) func() {
		return row(label, desc, func() ui.Element {
			field := kit.Input(live.Sig(v), kit.InputOpts{Placeholder: placeholder}).Style(style.Width(theme.SettingsControlWidth)).Label(label)
			field.OnChange(func() {
				live.Sync()
				defer live.Typed() // typing: the page stays, and the field its focus
				p.edited(acc.ID, f, i)
			})
			return field
		})
	}
	basic := []func(){
		input(i18n.T("settings.account.name"), i18n.T("settings.account.name.help"), &f.name, fieldName, ""),
		input(i18n.T("settings.account.alias"), "", &f.alias, fieldAlias, accountAddr(acc)), // the sidebar shows the address until a name is set
		row(i18n.T("settings.account.icon"), i18n.T("settings.account.icon.help"), func() ui.Element {
			ui.Row().Style(style.Gap(th.Space(3)), style.Align(style.Center)).Children(func() {
				ui.Box().Style(style.Width(theme.MarkMd), style.Height(theme.MarkMd)).Children(func() {
					a.accountIcon(acc, theme.MarkMd)
				})
				rowButton(i18n.T("settings.account.icon.choose"), kit.Outline, false).OnClick(func() {
					defer live.Bump()
					p.openDialog("icon", acc)
				})
				if acc.Icon != "" {
					rowButton(i18n.T("settings.account.icon.reset"), kit.Outline, false).OnClick(func() {
						defer live.Bump()
						empty := ""
						p.patch(acc.ID, core.AccountPatch{Icon: &empty}, nil)
					})
				}
			})
			return ui.Element{}
		}),
	}
	if !isArchive(acc) { // attached to another account's sidebar row (ADR 0066)
		basic = append(basic, func() { p.parentRow(acc) })
	}
	if !isArchive(acc) { // never the default
		basic = append(basic, func() {
			on := !a.settings.NotifyNewMailDisabledAccounts[acc.ID]
			kit.FieldWith(kit.FieldOpts{Horizontal: true, Switch: live.Sig(&on)}, i18n.T("settings.notify_new_mail"), "", "", nil).OnChange(func() {
				live.Sync()
				defer live.Bump()
				st := a.settings
				st.NotifyNewMailDisabledAccounts = maps.Clone(st.NotifyNewMailDisabledAccounts)
				if st.NotifyNewMailDisabledAccounts == nil {
					st.NotifyNewMailDisabledAccounts = map[int64]bool{}
				}
				if on {
					delete(st.NotifyNewMailDisabledAccounts, acc.ID)
				} else {
					st.NotifyNewMailDisabledAccounts[acc.ID] = true
				}
				a.changeSettings(st)
			})
		})
		basic = append(basic, func() {
			on := acc.IsDefault
			kit.FieldWith(kit.FieldOpts{Horizontal: true, Switch: live.Sig(&on), Disabled: acc.IsDefault || acc.ReceiveOnly}, i18n.T("settings.account.make_default"), i18n.T("settings.account.make_default.help"), "", nil).OnChange(func() {
				live.Sync()
				defer live.Bump()
				if !acc.IsDefault && !acc.ReceiveOnly {
					p.makeDefault(acc.ID)
				}
			})
		})
	}
	settingsSection(i18n.T("settings.account.basic"), "", basic...)
	p.addressBooks.accountSection(acc)
	p.accountScopeSection(acc)
	usage := "…"
	if n, ok := p.usage[acc.ID]; ok {
		usage = formatBytes(n)
	}
	removeHelp := i18n.T("settings.account.remove.help")
	if isArchive(acc) {
		removeHelp = i18n.T("settings.account.archive.remove.help")
	}
	removeRow := row(i18n.T("settings.account.remove.row"), strings.TrimRight(removeHelp, "。."), func() ui.Element {
		kit.Button(i18n.T("settings.account.remove.button"), kit.ButtonOpts{Size: kit.SizeSm, Variant: kit.Outline, Tone: kit.ToneDanger}).Label(i18n.Tf("settings.account.remove.aria", accountAddr(acc))).OnClick(func() { defer live.Bump(); p.openDialog("remove", acc) })
		return ui.Element{}
	})
	if isArchive(acc) { // no servers, sync, sending or mailbox roles: only its storage
		settingsSection(i18n.T("settings.account.archive.storage"), "",
			row(i18n.T("settings.account.usage"), i18n.T("settings.account.archive.usage.help"), func() ui.Element {
				ui.Text(usage).Style(style.TextColor(t.Muted))
				return ui.Element{}
			}))
		settingsSection(i18n.T("settings.account.remove"), "", removeRow)
		return
	}
	p.accountSignatureView(acc)
	p.identitiesSection(acc)
	p.openpgp.section(a, acc)
	// The text area is the section's body, with no card around it, as macOS shows a long text.
	ui.Column().Style(style.Gap(theme.SectionGap)).Children(func() {
		sectionTitle(i18n.T("settings.account.ai"))
		kit.TextArea(live.Sig(&f.ai), kit.InputOpts{Placeholder: i18n.T("settings.account.ai.placeholder"), InvalidIf: live.F(func() bool { return aiTooLong(f.ai) })}).
			Style(style.Height(th.Space(28)), style.Radius(t.Radius.Xl)).Label(i18n.T("settings.account.ai")).OnChange(func() { // a settings card's corners
			live.Sync()
			defer live.Typed() // typing: the page stays, and the field its focus
			p.edited(acc.ID, f, fieldAI)
		})
		live.Show(func() bool { return aiTooLong(f.ai) }, func() {
			kit.Text(i18n.Tf("settings.account.ai.long", core.MaxAIInstructions), t.Text.Xs).Style(style.TextColor(t.Danger)).Style(style.PaddingX(th.Space(4)))
		})
		kit.Text(i18n.T("settings.account.ai.help"), t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.PaddingX(th.Space(4)))
	})
	desc := p.syncState(acc)
	if acc.Status == "ok" {
		desc = strings.Join(slices.DeleteFunc([]string{desc, i18n.Tf("mail.unread_count", a.unread[acc.ID])}, func(s string) bool { return s == "" }), " · ")
	}
	settingsSection(i18n.T("settings.account.sync"), "",
		row(i18n.T("settings.account.sync.status"), desc, func() ui.Element {
			rowButton(i18n.T("settings.account.sync_now"), kit.Outline, a.syncBusy(acc.ID)).OnClick(func() { defer live.Bump(); a.syncNow(acc.ID) })
			return ui.Element{}
		}),
		func() {
			if acc.Receiving.Protocol != "imap" {
				return
			}
			row(i18n.T("settings.imap_poll"), i18n.T("settings.imap_poll.help"), func() ui.Element {
				sel := settingSelect(i18n.T("settings.imap_poll"), &f.pollMinutes, []kit.Option[int]{
					{Value: 0, Label: i18n.T("settings.imap_poll.push")},
					{Value: 1, Label: i18n.Tf("settings.imap_poll.minutes", 1)},
					{Value: 5, Label: i18n.Tf("settings.imap_poll.minutes", 5)},
					{Value: 15, Label: i18n.Tf("settings.imap_poll.minutes", 15)},
				})
				sel.OnChange(func() {
					live.Sync()
					defer live.Bump()
					n := f.pollMinutes
					f.pollBusy++
					p.patch(acc.ID, core.AccountPatch{IMAPPollMinutes: &n}, func(error) { f.pollBusy-- }) // form re-reads the saved value
				})
				return sel
			})()
		},
		row(i18n.T("settings.account.sync.range"), "", func() ui.Element {
			sel := settingSelect(i18n.T("settings.account.sync.range"), &f.sync, rangeOptions(f.sync))
			sel.OnChange(func() {
				live.Sync()
				defer live.Bump()
				p.setSync(acc.ID, f)
			})
			return sel
		}),
		func() {
			on := acc.LabelKeywords
			kit.FieldWith(kit.FieldOpts{Horizontal: true, Switch: live.Sig(&on)}, i18n.T("settings.account.label_keywords"), i18n.T("settings.account.label_keywords.help"), "", nil).OnChange(func() {
				live.Sync()
				defer live.Bump()
				p.setLabelKeywords(acc.ID, on)
			})
		},
		func() {
			if acc.Receiving.Protocol == auth.POP3 { // an inbox only: no Drafts folder to keep them in
				return
			}
			on := acc.ServerDrafts
			kit.FieldWith(kit.FieldOpts{Horizontal: true, Switch: live.Sig(&on)}, i18n.T("settings.account.server_drafts"), i18n.T("settings.account.server_drafts.help"), "", nil).OnChange(func() {
				live.Sync()
				defer live.Bump()
				p.setServerDrafts(acc.ID, on)
			})
		},
		row(i18n.T("settings.account.usage"), i18n.T("settings.account.usage.help"), func() ui.Element {
			ui.Row().Style(style.Gap(th.Space(3)), style.Align(style.Center)).Children(func() {
				ui.Text(usage).Style(style.TextColor(t.Muted))
				rowButton(i18n.T("settings.account.clear_cache"), kit.Outline, false).OnClick(func() { defer live.Bump(); p.openDialog("cache", acc) })
			})
			return ui.Element{}
		}))
	p.mailboxSection(acc.ID)
	endpoint := func(s core.Server) string {
		return s.Host + ":" + strconv.Itoa(s.Port) + " · " + cmpTr("onboarding.security."+string(s.Security), string(s.Security))
	}
	server := func(proto string, s core.Server, desc string) func() {
		return row(proto, desc, func() ui.Element {
			kit.Text(endpoint(s), t.Text.Xs).Style(style.Font(theme.Mono)).Style(style.TextColor(t.Muted))
			return ui.Element{}
		})
	}
	editServers := func() ui.Element {
		rowButton(i18n.T("settings.account.edit_servers"), kit.Outline, false).OnClick(func() { defer live.Bump(); p.openDialog("servers", acc) })
		return ui.Element{}
	}
	recv := server("IMAP", acc.Receiving, "")
	if pr := acc.Receiving.Protocol; pr == auth.JMAP || pr == auth.EWS {
		recv = row(strings.ToUpper(pr), "", func() ui.Element {
			kit.Text(sessionURL(acc.Receiving), t.Text.Xs).Style(style.Font(theme.Mono)).Style(style.TextColor(t.Muted))
			return ui.Element{}
		})
	} else if acc.Receiving.Protocol == auth.Graph {
		recv = server("Microsoft Graph", acc.Receiving, "")
	}
	if acc.Receiving.Protocol == auth.GmailAPI {
		recv = server("Gmail API", acc.Receiving, "")
	}
	login := []func(){row(i18n.T("settings.account.login.method"), p.authText(acc, prov), func() ui.Element { p.authButton(acc, prov, false); return ui.Element{} })}
	pr := acc.Sending.Protocol
	sendsByServer := pr != auth.EWS && pr != auth.JMAP && pr != auth.GmailAPI && acc.Receiving.Protocol != auth.Graph // EWS, JMAP, Graph and Gmail API send through the server they receive from
	_, hasBook := a.linkedBook(acc.ID)
	switch rp := acc.Receiving.Protocol; {
	case sendsByServer && rp != auth.JMAP && rp != auth.EWS && rp != auth.GmailAPI && !acc.ReceiveOnly && !hasBook:
		recvName := "IMAP"
		if rp == auth.POP3 {
			recvName = "POP3"
		}
		login = append(login, row(i18n.T("settings.account.server"), recvName+" · "+endpoint(acc.Receiving)+"\nSMTP · "+endpoint(acc.Sending), editServers))
	default:
		login = append(login, recv)
		if sendsByServer {
			login = append(login, server("SMTP", acc.Sending, receiveOnlyHelp(acc)))
		}
		if ab, ok := a.linkedBook(acc.ID); ok {
			login = append(login, row("CardDAV", "", func() ui.Element {
				kit.Text(abHost(ab), t.Text.Xs).Style(style.Font(theme.Mono)).Style(style.TextColor(t.Muted))
				return ui.Element{}
			}))
		}
		if acc.ReceiveOnly { // OAuth has no servers to change: it tries SMTP again as it is
			login = append(login, row(i18n.T("settings.account.receive_only"), "", func() ui.Element {
				rowButton(i18n.T("settings.account.receive_only.recheck"), kit.Outline, p.rechecking[acc.ID]).OnClick(func() { defer live.Bump(); p.recheckSending(acc.ID) })
				return ui.Element{}
			}))
		}
		if rp != auth.Graph && rp != auth.GmailAPI {
			login = append(login, row(i18n.T("settings.account.servers"), i18n.T("settings.account.servers.help"), editServers))
		}
	}
	if canSwitchGraph(acc, prov) {
		login = append(login, row("Microsoft Graph", i18n.T("settings.account.graph.help"), func() ui.Element { p.graphButton(acc, false); return ui.Element{} }))
	}
	settingsSection(i18n.T("settings.account.login"), "", login...)
	settingsSection(i18n.T("settings.account.export"), "",
		row(i18n.T("settings.account.export.row"), i18n.T("settings.account.export.help"), func() ui.Element {
			rowButton(i18n.T("settings.account.export.button"), kit.Outline, p.exporting).OnClick(live.H(p.exportAccounts))
			return ui.Element{}
		}),
		row(i18n.T("settings.account.import.row"), i18n.T("settings.account.import.help"), func() ui.Element {
			rowButton(i18n.T("settings.account.import.button"), kit.Outline, p.importing).OnClick(live.H(p.importAccounts))
			return ui.Element{}
		}),
		removeRow)
}

func (p *settingsPage) exportAccounts() {
	if p.exporting {
		return
	}
	a := p.a
	plat := a.plat
	p.exporting = true
	saved := false
	a.do(func(ctx context.Context) error {
		dst, err := plat.SaveFile("godwit-accounts.json")
		if err != nil || dst == "" {
			return err
		}
		src, err := a.svc.ExportAccountsFile(ctx) // a file: it can outgrow one Local API response
		if err != nil {
			return err
		}
		defer os.Remove(src)
		data, err := os.ReadFile(src)
		if err != nil {
			return err
		}
		if err := os.WriteFile(dst, data, 0o600); err != nil {
			return err
		}
		saved = true
		return nil
	}, func(err error) {
		p.exporting = false
		if err != nil {
			a.toastErr(err)
		} else if saved {
			a.toastAs(kit.ToastSuccess, i18n.T("settings.account.export.done"))
		}
	})
}

func (p *settingsPage) importAccounts() {
	if p.importing {
		return
	}
	a := p.a
	plat := a.plat
	p.importing = true
	var path string
	var preview core.AccountImportPreview
	a.do(func(ctx context.Context) error {
		paths, err := plat.OpenFiles(false)
		if err != nil || len(paths) == 0 {
			return err
		}
		// The backend reads it: an export can outgrow one Local API message.
		preview, err = a.svc.PreviewAccountImportFile(ctx, paths[0])
		if err != nil {
			return err
		}
		path = paths[0]
		return nil
	}, func(err error) {
		p.importing = false
		if err != nil {
			a.toastErr(err)
			return
		}
		if path == "" {
			return
		}
		if a.addAccount != nil {
			a.closeAddAccount()
		}
		p.importGen++
		p.importPath, p.importPreview = path, preview
		p.importOpen, p.importBusy, p.importErr = true, false, nil
	})
}

func (p *settingsPage) closeImportDialog() {
	p.importOpen, p.importBusy, p.importErr = false, false, nil
	p.importPath, p.importPreview = "", core.AccountImportPreview{}
}

func importServersLabel(e core.AccountImportEntry) string {
	recv := strings.ToUpper(e.ReceivingProtocol) + " " + net.JoinHostPort(e.ReceivingHost, strconv.Itoa(e.ReceivingPort))
	// A receive-only entry still shows its sending server: signing in checks it with the credential.
	if e.SendingProtocol == e.ReceivingProtocol && e.SendingHost == e.ReceivingHost && e.SendingPort == e.ReceivingPort {
		return recv
	}
	return recv + " · " + strings.ToUpper(e.SendingProtocol) + " " + net.JoinHostPort(e.SendingHost, strconv.Itoa(e.SendingPort))
}

// It is made as it opens, its body and buttons anew as the import goes, and
// the import is forgotten as it closes.
func (p *settingsPage) importDialog() {
	ui.Watch(live.F(func() bool { return p.importOpen }), func(on, was bool) {
		if was && !on {
			p.closeImportDialog()
			live.Bump()
		}
	})
	live.Show(func() bool { return p.importPath != "" && p.importOpen }, p.importView)
}

func (p *settingsPage) importView() {
	kit.Dialog(live.Sig(&p.importOpen), i18n.T("settings.account.import.title"),
		kit.DialogOpts{Size: kit.DialogMd, Desc: i18n.T("settings.account.import.desc"), Close: i18n.T("common.close")},
		func() { live.Page(p.importBody) }, func() { live.Page(p.importButtons) })
}

func (p *settingsPage) importBody() {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	if len(p.importPreview.Accounts) == 0 {
		kit.Text(i18n.T("settings.account.import.empty"), t.Text.Xs).Style(style.TextColor(t.Muted))
	} else {
		kit.Block(ui.Column(), kit.ToneOutline).Style(style.Overflow(style.Clip)).Children(func() {
			for i, entry := range p.importPreview.Accounts {
				if i > 0 {
					hairline()
				}
				ui.Column().Style(style.Width(style.Fill), style.Padding(th.Space(3), th.Space(3.5)), style.Gap(th.Space(1))).Children(func() {
					ui.Row().Style(style.Gap(th.Space(2)), style.Align(style.Center), style.Wrap(true)).Children(func() {
						kit.Text(entry.Email, t.Text.Sm)
						if entry.Name != "" {
							kit.Text(entry.Name, t.Text.Xs).Style(style.TextColor(t.Muted))
						}
						if entry.ReceiveOnly {
							kit.Badge(i18n.T("settings.account.receive_only"))
						}
						if entry.AIInstructions { // text Wit reads on every run of the account
							kit.Badge(i18n.T("settings.account.import.ai_instructions"))
						}
						if entry.Signature != "" { // added to every mail sent
							kit.Badge(i18n.Tf("settings.account.import.signature", entry.Signature))
						}
						if entry.ExistingProtocol != "" {
							kit.Badge(i18n.Tf("settings.account.import.protocol", strings.ToUpper(entry.ExistingProtocol)))
						} else if entry.Existing {
							kit.Badge(i18n.T("settings.account.import.existing"))
						}
					})
					if entry.Username != "" && entry.Username != entry.Email {
						kit.Text(i18n.Tf("settings.account.import.username", entry.Username), t.Text.Xs).Style(style.TextColor(t.Muted))
					}
					kit.Text(importServersLabel(entry), t.Text.Xs).Style(style.Font(theme.Mono)).Style(style.TextColor(t.Muted))
				})
			}
		})
	}
	if p.importErr != nil {
		kit.Alert(kit.ToneDanger, humanize(p.importErr), nil)
	}
}

func (p *settingsPage) importButtons() {
	kit.Button(i18n.T("common.cancel"), kit.ButtonOpts{Variant: kit.Outline, Disabled: p.importBusy}).OnClick(live.H(p.closeImportDialog))
	kit.Button(i18n.T("settings.account.import.confirm"), kit.ButtonOpts{
		Disabled: p.importBusy || len(p.importPreview.Accounts) == 0,
	}).OnClick(live.H(p.confirmAccountImport))
}

func (p *settingsPage) confirmAccountImport() {
	if p.importBusy {
		return
	}
	a := p.a
	p.importBusy, p.importErr = true, nil
	gen, path, digest := p.importGen, p.importPath, p.importPreview.Digest
	var res core.AccountImportResult
	a.do(func(ctx context.Context) (err error) {
		res, err = a.svc.ImportAccountsFile(ctx, path, digest)
		return err
	}, func(err error) {
		if gen != p.importGen || !p.importOpen {
			if err == nil {
				a.load() // dismissed meanwhile: the accounts were written all the same
			}
			return
		}
		p.importBusy = false
		if err != nil {
			p.importErr = err
			return
		}
		p.closeImportDialog()
		title := i18n.Tf("settings.account.import.done", len(res.Imported))
		if len(res.Skipped) > 0 {
			other := 0
			for _, s := range res.Skipped {
				if s.ExistingProtocol != "" {
					other++
				}
			}
			var desc []string
			if same := len(res.Skipped) - other; same > 0 {
				desc = append(desc, i18n.Tf("settings.account.import.skipped", same))
			}
			if other > 0 {
				desc = append(desc, i18n.Tf("settings.account.import.skipped_protocol", other))
			}
			a.toasts = append(a.toasts, ui.Toast{
				Title:       title,
				Description: strings.Join(desc, " · "),
				Type:        kit.ToastSuccess,
			})
		} else {
			a.toastAs(kit.ToastSuccess, title)
		}
		if len(res.Imported) > 0 {
			fromOnboarding := a.route.Page == PageOnboarding
			for _, acc := range res.Imported {
				if _, ok := a.accountByID(acc.ID); !ok {
					a.accounts = append(a.accounts, acc)
				}
				if a.unread != nil {
					a.unread[acc.ID] = 0
				}
			}
			a.navigate(Route{Page: PageSettings, Settings: accountRoute(res.Imported[0].ID)})
			if fromOnboarding {
				a.history = nil
			}
		}
		a.load()
	})
}

// receiveOnlyHelp says why a receive-only account does not send and how it can.
func receiveOnlyHelp(acc core.Account) string {
	if !acc.ReceiveOnly {
		return ""
	}
	return i18n.T("settings.account.receive_only.help")
}

// cmpTr is key's message, or fallback when the catalog has none.
func cmpTr(key, fallback string) string {
	if s := tr(key); s != "" {
		return s
	}
	return fallback
}

// syncRanges are the ranges offered: 2000 per folder, 3 months and all.
var syncRanges = []core.SyncRange{{Limit: 2000}, {Months: 3}, {}}

// rangeLabel names r as settings lists it (2000 without （推荐）).
func rangeLabel(r core.SyncRange) string {
	switch {
	case r.Limit == 2000:
		return i18n.T("settings.account.sync.2000")
	case r.Limit > 0: // set outside the app: shown as it is
		return i18n.Tf("settings.account.sync.limit", r.Limit)
	case r.Months > 0:
		return i18n.Tf("settings.account.sync.months", r.Months)
	}
	return i18n.T("settings.account.sync.all")
}

// rangeOptions are syncRanges, labelled as settings lists them, and also
// the range of cur when it is none of them.
func rangeOptions(cur ...core.SyncRange) []kit.Option[core.SyncRange] {
	var opts []kit.Option[core.SyncRange]
	for _, r := range slices.Concat(syncRanges, cur) {
		if slices.ContainsFunc(opts, func(o kit.Option[core.SyncRange]) bool { return o.Value == r }) {
			continue
		}
		opts = append(opts, kit.Option[core.SyncRange]{Value: r, Label: rangeLabel(r)})
	}
	return opts
}

func (p *settingsPage) syncState(acc core.Account) string {
	a := p.a
	if a.syncBusy(acc.ID) { // why 立即同步 is disabled, whatever failed before
		return i18n.T("shell.sync.syncing")
	}
	if acc.Status != "ok" {
		return i18n.T("settings.account.sync.stopped")
	}
	return a.syncHealth(acc).status
}

func (p *settingsPage) authText(acc core.Account, prov auth.Provider) string {
	switch {
	case acc.AuthType == "oauth" && acc.Status == "reauth_required" && !oauthRefused(acc):
		return i18n.T("settings.account.login.oauth_expired")
	case acc.AuthType == "oauth":
		return i18n.T("settings.account.login.oauth")
	}
	return i18n.Tf("settings.account.login.secret", accountSecretName(acc, prov))
}

// accountSecretName is what the account's receiving secret is called: an
// API token, else as secretName.
func accountSecretName(acc core.Account, pr auth.Provider) string {
	if acc.Receiving.Auth == core.AuthAPIToken {
		return i18n.T("onboarding.login.api_token")
	}
	return secretName(pr)
}

// authButton signs in again (OAuth) or updates the password.
func (p *settingsPage) authButton(acc core.Account, prov auth.Provider, banner bool) {
	o := kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm}
	if acc.AuthType != "oauth" {
		text, open := i18n.Tf("settings.account.login.update", accountSecretName(acc, prov)), func() { p.openDialog("password", acc) }
		if banner {
			kit.Button(text, kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm, Tone: kit.ToneWarning}).Style(style.NoShrink(true)).OnClick(live.H(open))
		} else {
			kit.Button(text, o).OnClick(live.H(open))
		}
		return
	}
	label := i18n.T("onboarding.relogin")
	if banner {
		label = i18n.T("settings.account.reauth.browser")
	}
	if p.reauth[acc.ID] {
		label, o.Disabled = i18n.T("settings.account.reauth.waiting"), true
	}
	o.Disabled = o.Disabled || p.toGraph[acc.ID] // the switch signs in again itself if it must
	if banner && !o.Disabled {
		kit.Button(label, kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm, Tone: kit.ToneWarning}).Style(style.NoShrink(true)).OnClick(func() { defer live.Bump(); p.reauthorize(acc) })
		return
	}
	kit.Button(label, o).OnClick(func() { defer live.Bump(); p.reauthorize(acc) })
}

func (p *settingsPage) openDialog(kind string, acc core.Account) {
	p.dialog, p.open, p.busy, p.dlgErr, p.dlgAcc = kind, true, false, nil, acc.ID
	p.dlgGen++
	p.secret = ""
	saved, pub := acc.OAuthClientID, publicClient(accountProvider(p.a, acc))
	public := pub != nil && saved == pub.ID
	if public {
		saved = "" // not the own client's to start from
	}
	p.client = clientForm{id: saved, savedID: saved, manual: true, public: public}
	p.showSecret = false
	p.iconSelected, p.iconUpload, p.iconPreview = acc.Icon, nil, nil
	p.servers = serverForm{imapHost: acc.Receiving.Host, imapPort: strconv.Itoa(acc.Receiving.Port), smtpHost: acc.Sending.Host,
		smtpPort: strconv.Itoa(acc.Sending.Port), username: acc.Username, imapSec: acc.Receiving.Security, smtpSec: acc.Sending.Security, smtpUsername: acc.SendUsername}
	if pr := acc.Receiving.Protocol; pr == auth.JMAP || pr == auth.EWS {
		p.servers.jmapURL, p.servers.jmap, p.servers.ews = sessionURL(acc.Receiving), pr == auth.JMAP, pr == auth.EWS
	}
	p.servers.sendLogin = acc.AuthType != core.AuthOAuth && !p.servers.jmap && !p.servers.ews
}

// sessionURL is a JMAP slot's session URL, or an EWS slot's EWS URL, as the user types it.
func sessionURL(s core.Server) string {
	u := url.URL{Scheme: "https", Host: net.JoinHostPort(s.Host, strconv.Itoa(s.Port)), Path: cmp.Or(s.Path, "/.well-known/jmap")}
	if p, err := url.PathUnescape(u.Path); err == nil { // a stored path is escaped (url.URL.EscapedPath)
		u.Path, u.RawPath = p, u.Path
	}
	if s.Security == core.SecurityNone {
		u.Scheme = "http"
	}
	return u.String()
}

func (p *settingsPage) closeDialog() {
	p.dialog, p.open, p.busy, p.dlgErr, p.secret = "", false, false, nil, ""
	p.showSecret = false
	p.iconSelected, p.iconUpload, p.iconPreview = "", nil, nil
}

// act runs the dialog's action after the account's earlier writes. Success
// closes the dialog and runs ok, failure shows in it, and the accounts
// reload either way; a dialog opened since (current false) is left alone.
func (p *settingsPage) act(id int64, fn func(ctx context.Context) error, ok func(current bool)) {
	a := p.a
	p.busy, p.dlgErr = true, nil
	gen := p.dlgGen
	a.writes.Chain(accountRoute(id), fn, func(err error) {
		current := gen == p.dlgGen && p.dialog != ""
		if current {
			p.busy, p.dlgErr = false, err
		}
		if err == nil {
			if current {
				p.closeDialog()
			}
			if ok != nil {
				ok(current)
			}
		}
		a.load()
	})
}

// dialogView is the account dialog open, if any: made as it opens, its body
// made anew as the state changes and its confirm reading the fields as they
// are then. Closed (Escape or a click outside), it is forgotten.
func (p *settingsPage) dialogView() {
	ui.Watch(live.F(func() bool { return p.open }), func(on, was bool) {
		if was && !on && p.dialog != "" {
			p.closeDialog()
			live.Bump()
		}
	})
	live.On(func() string {
		if _, ok := p.dialogParts(); !ok {
			return ""
		}
		return fmt.Sprint(p.dialog, p.dlgAcc, p.dlgGen)
	}, func(key string) {
		if key != "" {
			p.dialogShell()
		}
	})
}

func (p *settingsPage) dialogShell() {
	d, _ := p.dialogParts()
	confirmOnly := p.dialog == "remove" || p.dialog == "cache" || p.dialog == "identity_remove" // a question to answer, not a form to close
	kit.Dialog(live.Sig(&p.open), d.title, kit.DialogOpts{Size: d.size, Desc: d.desc, Close: i18n.T("common.close"), Alert: confirmOnly}, func() {
		live.Page(func() {
			if d, ok := p.dialogParts(); ok && d.body != nil {
				d.body()
			}
			if p.dlgErr != nil {
				kit.Alert(kit.ToneDanger, humanize(p.dlgErr), nil)
			}
		})
	}, func() {
		kit.Button(i18n.T("common.cancel"), kit.ButtonOpts{Variant: kit.Outline}).OnClick(live.H(p.closeDialog))
		kit.Button(d.label, d.opts).Disabled(live.F(func() bool {
			d, ok := p.dialogParts()
			return !ok || p.busy || d.incomplete // the fields as they are typed
		})).OnClick(func() {
			live.Sync()
			defer live.Bump()
			if d, ok := p.dialogParts(); ok {
				d.confirm()
			}
		})
	})
}

// accountDialog is what the account dialog shows and does now.
type accountDialog struct {
	title, desc   string
	size          kit.DialogSize
	label         string
	opts          kit.ButtonOpts
	body, confirm func()
	incomplete    bool // the confirm button waits for the fields
}

// dialogParts works the account dialog out of the state; ok is false with
// none open.
func (p *settingsPage) dialogParts() (d accountDialog, ok bool) {
	if p.dialog == "" || !p.open {
		return d, false
	}
	a := p.a
	acc, found := a.accountByID(p.dlgAcc)
	if !found {
		return d, false
	}
	id := acc.ID
	prov := accountProvider(a, acc)
	var title, desc string
	var body, confirm func()
	size := kit.DialogSm
	label, opts := i18n.T("common.save"), kit.ButtonOpts{}
	incomplete := false // the confirm button waits for the fields
	switch p.dialog {
	case "password":
		incomplete = p.secret == ""
		name, update := accountSecretName(acc, prov), a.svc.UpdatePassword
		title = i18n.Tf("settings.account.login.update", name)
		body = func() {
			formRow(name, func() ui.Element { return secretInput(&p.secret, &p.showSecret).Element }, func() {
				kit.Text(i18n.T("onboarding.secret.help"), theme.Of().Text.Xs).Style(style.TextColor(theme.Of().Muted))
			})
			secretWhitespaceHint(&p.secret)
		}
		secret := p.secret
		confirm = func() {
			p.act(id, func(ctx context.Context) error { return update(ctx, id, secret) },
				func(bool) {
					a.toastAs(kit.ToastSuccess, i18n.Tf("settings.account.password.updated", name))
				})
		}
	case "client":
		title, label = i18n.T("settings.account.client.title"), i18n.T("onboarding.own_client.signin")
		pub := publicClient(prov)
		if acc.Receiving.Protocol == auth.GmailAPI {
			pub = nil
			p.client.public = false
		}
		missing := acc.StatusDetail == "credentials_missing"
		secretHelp := i18n.T("settings.account.client.secret_help")
		if missing {
			secretHelp = i18n.T("onboarding.secret.help")
		}
		body = func() {
			p.client.choice(pub)
			p.client.view(a, secretHelp, pub)
		}
		client := p.client.client(pub)
		incomplete = client.ID == "" || client.Secret == "" && (missing || client.ID != acc.OAuthClientID) // a new or unstored client needs its secret
		if client.Secret == "" && !missing && client.ID == acc.OAuthClientID {
			client = core.OAuthClient{Account: id} // the saved secret
		}
		confirm = func() {
			p.closeDialog()
			p.startReauth(acc, client)
		}
	case "servers":
		title, size = i18n.T("settings.account.servers"), kit.DialogMd
		desc = i18n.T("settings.account.servers.help")
		body = func() { p.serversForm() }
		sf, update := p.servers, p.update
		confirm = func() {
			ip, _ := strconv.Atoi(strings.TrimSpace(sf.imapPort))
			sp, _ := strconv.Atoi(strings.TrimSpace(sf.smtpPort))
			ss := core.ServerSettings{Username: strings.TrimSpace(sf.username), Receiving: core.Server{Host: strings.TrimSpace(sf.imapHost), Port: ip, Security: sf.imapSec},
				Sending: core.Server{Host: strings.TrimSpace(sf.smtpHost), Port: sp, Security: sf.smtpSec}}
			if sf.sendLogin {
				ss.SendUsername, ss.SendPassword = new(strings.TrimSpace(sf.smtpUsername)), sf.smtpSecret
			}
			switch {
			case sf.ews:
				ss.Receiving, _ = ewsServer(sf.jmapURL) // invalid, its empty host fails the check
				ss.Sending = ss.Receiving
			case sf.jmap:
				ss.Receiving, _ = jmapServer(sf.jmapURL) // invalid, its empty host fails the check
				ss.Receiving.Protocol = auth.JMAP
				ss.Sending = ss.Receiving
			}
			var saved core.Account
			p.act(id, func(ctx context.Context) (err error) {
				saved, err = update(ctx, id, core.AccountPatch{Servers: &ss})
				return err
			}, func(bool) { a.mergeAccount(saved) })
		}
	case "remove":
		title = i18n.Tf("settings.account.remove.title", accountAddr(acc))
		desc = i18n.T("settings.account.remove.help")
		if isArchive(acc) {
			desc = i18n.T("settings.account.archive.remove.help")
		}
		label, opts = i18n.T("common.delete"), kit.ButtonOpts{Variant: kit.Ghost, Tone: kit.ToneDanger}
		confirm = func() {
			if f := p.forms[id]; f != nil {
				f.cancelEdits()
			}
			p.act(id, func(ctx context.Context) error { return a.svc.RemoveAccount(ctx, id) }, func(current bool) {
				delete(p.forms, id)
				delete(p.usage, id)
				if current {
					a.navigate(Route{Page: PageSettings})
				}
			})
		}
	case "identity", "identity_remove":
		title, desc, label, opts, body, confirm, incomplete = p.identityDialog(acc)
	case "cache":
		title = i18n.T("settings.account.clear_cache.title")
		desc = i18n.T("settings.account.clear_cache.body")
		label = i18n.T("settings.account.clear_cache.confirm")
		confirm = func() {
			p.act(id, func(ctx context.Context) error { return a.svc.ClearAttachmentCache(ctx, id) }, func(bool) { p.readUsage(id) })
		}
	case "icon":
		title, size = i18n.T("settings.account.icon.title"), kit.DialogMd
		desc = i18n.T("settings.account.icon.desc")
		body = func() {
			th := ui.Untrack(ui.Current().Theme) // the body is made in the window
			tempAcc := acc
			tempAcc.Icon = p.iconSelected
			kit.Block(ui.Row(), kit.ToneCard).Style(style.Gap(th.Space(4))).Style(style.Align(style.Center)).Style(style.Padding(th.Space(3))).Children(func() {
				if p.iconPreview != nil {
					markTile(p.iconPreview, theme.MarkLg)
				} else {
					a.accountIcon(tempAcc, theme.MarkLg)
				}
				ui.Column().Style(style.Gap(th.Space(1)), style.Grow(1)).Children(func() {
					ui.Row().Style(style.Gap(th.Space(2))).Children(func() {
						kit.Button(i18n.T("settings.account.icon.upload"), kit.ButtonOpts{Variant: kit.Outline}).OnClick(live.H(p.uploadAccountIcon))
						if p.iconSelected != "" || p.iconUpload != nil {
							kit.Button(i18n.T("settings.account.icon.default"), kit.ButtonOpts{Variant: kit.Outline}).OnClick(func() {
								defer live.Bump()
								p.pickIcon("")
							})
						}
					})
				})
			})
			var brands, symbols []iconChoice
			for _, id := range icons.Brands() {
				name := id
				if pr, ok := auth.ByID(id); ok {
					name = providerName(pr)
				}
				b := icons.Brand(id)
				brands = append(brands, iconChoice{"brand:" + id, name, func() { markTile(b, theme.MarkMd) }})
			}
			for _, name := range core.LabelIcons {
				symbols = append(symbols, iconChoice{"label:" + name, name, func() {
					ui.Icon(icons.Get("label-"+name)).Style(style.Width(theme.IconLg), style.Height(theme.IconLg))
				}})
			}
			kit.Field(i18n.T("settings.account.icon.brands"), "", "", func() { p.iconGrid(brands) })
			kit.Field(i18n.T("settings.account.icon.symbols"), "", "", func() { p.iconGrid(symbols) })
		}
		confirm = func() {
			patch := core.AccountPatch{IconImage: p.iconUpload}
			if p.iconUpload == nil {
				icon := p.iconSelected
				patch.Icon = &icon
			}
			p.act(id, func(ctx context.Context) error {
				_, err := a.svc.UpdateAccount(ctx, id, patch)
				return err
			}, nil)
		}
	}
	return accountDialog{title: title, desc: desc, size: size, label: label, opts: opts, body: body, confirm: confirm, incomplete: incomplete}, true
}

// iconChoice is an icon the icon dialog offers: key is an Account.Icon.
type iconChoice struct {
	key, name string
	draw      func()
}

// iconGrid is the icon dialog's choices, eight a row; a short last row keeps the cell width.
func (p *settingsPage) iconGrid(choices []iconChoice) {
	c := ui.Current()
	const perRow = 8
	t, th := theme.Of(), ui.Untrack(c.Theme)
	ui.Column().Style(style.Gap(th.Space(1))).Children(func() {
		for start := 0; start < len(choices); start += perRow {
			ui.Row().Key(start).Style(style.Gap(th.Space(1))).Children(func() {
				row := choices[start:min(start+perRow, len(choices))]
				for _, ch := range row {
					on := p.iconUpload == nil && p.iconSelected == ch.key
					cell := kit.Pressable(kit.PressableOpts{Bare: true, Selected: on, OnClick: func() { defer live.Bump(); p.pickIcon(ch.key) }}).
						Label(ch.name).Checked(on).Style(style.Height(theme.LabelIconCell)).Style(style.Grow(1)).Style(style.Basis(0)).Style(style.Radius(t.Radius.Lg)).Style(style.Justify(style.Center)).Style(style.Align(style.Center)).
						Style(style.TextColor(t.Foreground))
					if on {
						cell.Style(style.Background(t.Hover))
					}
					cell.Children(ch.draw)
				}
				for i := len(row); i < perRow; i++ {
					ui.Box().Key(i).Style(style.Height(theme.LabelIconCell), style.Grow(1), style.Basis(0))
				}
			})
		}
	})
}

// pickIcon selects icon (” or label:<name>) in the icon dialog, over an upload.
func (p *settingsPage) pickIcon(icon string) {
	p.iconSelected, p.iconUpload, p.iconPreview = icon, nil, nil
}

// uploadAccountIcon asks for an image off the UI thread and selects it in the
// icon dialog that asked, if it still shows.
func (p *settingsPage) uploadAccountIcon() {
	a, gen := p.a, p.dlgGen
	var data []byte
	var img ui.ImageSource
	a.do(func(context.Context) error {
		path, err := a.plat.OpenImage()
		if err != nil || path == "" {
			return err
		}
		if fi, err := os.Stat(path); err != nil {
			return err
		} else if fi.Size() > core.AccountIconMax {
			return core.ErrAccountIcon
		}
		if data, err = os.ReadFile(path); err != nil {
			return err
		}
		ct := "image/png" // any bitmap: decoding sniffs
		if strings.EqualFold(filepath.Ext(path), ".svg") {
			ct = "image/svg+xml"
		}
		if img = decodeIcon(ct, data); img == nil {
			return core.ErrAccountIcon
		}
		return nil
	}, func(err error) {
		if err != nil || img == nil || gen != p.dlgGen || p.dialog != "icon" {
			a.toastErr(err)
			return
		}
		p.iconUpload, p.iconPreview = data, img
	})
}

func (p *settingsPage) serversForm() {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	opts := make([]kit.Option[core.Security], len(securities))
	for i, s := range securities {
		opts[i] = kit.Option[core.Security]{Value: s.Value, Label: i18n.T(s.Label)}
	}
	row := func(label string, fields func()) {
		ui.Row().Style(style.Gap(th.Space(4)), style.Align(style.Center)).Children(func() {
			kit.Text(label, t.Text.Sm).Style(style.Width(theme.FormLabelWidth)).Style(style.NoShrink(true))
			ui.Row().Style(style.Grow(1), style.Shrink(1), style.MinWidth(0), style.Gap(th.Space(2))).Children(fields)
		})
	}
	server := func(proto string, host, port *string, sec *core.Security) {
		row(strings.ToUpper(proto), func() {
			kit.Input(live.Sig(host), kit.InputOpts{}).Style(style.Grow(1)).Style(style.Shrink(1)).Style(style.MinWidth(0)).Label(i18n.T("onboarding." + proto + ".host"))
			kit.Input(live.Sig(port), kit.InputOpts{}).Style(style.Width(theme.ServerPortWidth)).Style(style.NoShrink(true)).Label(i18n.T("onboarding." + proto + ".port"))
			kit.Select(live.SigChoice(sec), opts).Style(style.Width(theme.SelectMinWidth)).Style(style.NoShrink(true)).Label(i18n.T("onboarding." + proto + ".security"))
		})
	}
	sf := &p.servers
	switch {
	case sf.ews:
		row(i18n.T("onboarding.ews.url"), func() {
			kit.Input(live.Sig(&sf.jmapURL), kit.InputOpts{}).Style(style.Grow(1)).Label(i18n.T("onboarding.ews.url"))
		})
	case sf.jmap:
		row(i18n.T("onboarding.jmap.url"), func() {
			kit.Input(live.Sig(&sf.jmapURL), kit.InputOpts{}).Style(style.Grow(1)).Label(i18n.T("onboarding.jmap.url"))
		})
	default:
		ui.Row().Style(style.Gap(th.Space(4))).Children(func() { // the columns' names over the first row's fields
			ui.Box().Style(style.Width(theme.FormLabelWidth), style.NoShrink(true))
			ui.Row().Style(style.Grow(1), style.Shrink(1), style.Gap(th.Space(2))).Children(func() {
				kit.Text(i18n.T("settings.account.servers.host"), t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.Grow(1))
				kit.Text(i18n.T("settings.account.servers.port"), t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.Width(theme.ServerPortWidth)).Style(style.NoShrink(true))
				kit.Text(i18n.T("settings.account.servers.security"), t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.Width(theme.SelectMinWidth)).Style(style.NoShrink(true))
			})
		})
		server("imap", &sf.imapHost, &sf.imapPort, &sf.imapSec)
	}
	if !sf.ews && !sf.jmap { // EWS and JMAP send through the server they receive from
		server("smtp", &sf.smtpHost, &sf.smtpPort, &sf.smtpSec)
	}
	row(i18n.T("onboarding.username"), func() {
		kit.Input(live.Sig(&sf.username), kit.InputOpts{}).Style(style.Grow(1)).Label(i18n.T("onboarding.username"))
	})
	if sf.sendLogin {
		row(i18n.T("onboarding.smtp.username"), func() {
			kit.Input(live.Sig(&sf.smtpUsername), kit.InputOpts{Placeholder: i18n.T("onboarding.smtp.username.placeholder")}).Style(style.Grow(1)).Label(i18n.T("onboarding.smtp.username"))
		})
		row(i18n.T("onboarding.smtp.password"), func() {
			kit.Input(live.Sig(&sf.smtpSecret), kit.InputOpts{Password: true, Placeholder: i18n.T("settings.account.servers.smtp_password.help")}).Style(style.Grow(1)).Label(i18n.T("onboarding.smtp.password"))
		})
		secretWhitespaceHint(&sf.smtpSecret)
	}
}

// mailbox is an account's 邮箱行为 as read: its folders (roles resolved),
// and the selects' values, which follow them unless a write is in flight.
type mailbox struct {
	folders []core.Folder
	roles   [5]int64 // per mailboxRoles: the folder holding it, 0 none
	purge   [2]int   // per mailsync.PurgeRoles: days
	blocked [2]bool
	busy    int // writes in flight
}

// mailboxRoles are the role rows in the design's order.
var mailboxRoles = []string{"drafts", "sent", "junk", "trash", "archive"}

func (p *settingsPage) readMailbox(id int64) {
	a := p.a
	var fs []core.Folder
	var ps map[string]core.Purge
	a.query(func(ctx context.Context) (err error) {
		if fs, err = a.svc.ListFolders(ctx, id); err != nil {
			return err
		}
		ps, err = a.svc.Purges(ctx, id)
		return err
	}, func(err error) {
		if err != nil {
			a.toastErr(err)
			return
		}
		b := p.boxes[id]
		if b == nil {
			b = &mailbox{}
			p.boxes[id] = b
		}
		if b.busy > 0 {
			return // the write's own read follows
		}
		b.folders = fs
		for i, r := range mailboxRoles {
			b.roles[i] = 0
			if j := slices.IndexFunc(fs, func(f core.Folder) bool { return f.Role == r }); j >= 0 {
				b.roles[i] = fs[j].ID
			}
		}
		for i, r := range []string{"junk", "trash"} {
			b.purge[i], b.blocked[i] = ps[r].Days, ps[r].Blocked
		}
	})
}

// writeMailbox runs a 邮箱行为 change, then reads the section again; a
// failure shows as a toast and the selects return to what core has.
func (p *settingsPage) writeMailbox(id int64, b *mailbox, fn func(ctx context.Context) error) {
	a := p.a
	b.busy++
	a.do(fn, func(err error) {
		b.busy--
		a.toastErr(err)
		p.readMailbox(id)
	})
}

// roleOptions are the role's choices as the design lists them: the folder
// holding it first (or 不使用 when none does), then the other folders but
// INBOX and those holding another role, which core refuses (a folder holds
// one role); archive also offers 不使用 once it has a folder.
func roleOptions(b *mailbox, i int) []kit.Option[int64] {
	cur, role := b.roles[i], mailboxRoles[i]
	none := kit.Option[int64]{Value: 0, Label: i18n.T("settings.account.mailbox.none")}
	var opts []kit.Option[int64]
	if cur == 0 {
		opts = append(opts, none)
	}
	for _, f := range b.folders {
		if f.ID == cur {
			opts = slices.Insert(opts, 0, kit.Option[int64]{Value: f.ID, Label: f.Name})
			continue
		}
		if f.Role != "" && f.Role != role {
			continue
		}
		opts = append(opts, kit.Option[int64]{Value: f.ID, Label: f.Name})
	}
	if cur != 0 && role == "archive" {
		opts = append(opts, none)
	}
	return opts
}

func purgeOptions() []kit.Option[int] {
	var opts []kit.Option[int]
	for _, d := range core.PurgeDays {
		opts = append(opts, kit.Option[int]{Value: d, Label: i18n.T("settings.account.purge." + strconv.Itoa(d))})
	}
	return opts
}

// mailboxSection is 邮箱行为: a select per role, and the junk and trash purges
// under their roles.
func (p *settingsPage) mailboxSection(id int64) {
	b := p.boxes[id]
	if b == nil {
		b = &mailbox{}
	}
	role := func(i int) func() {
		r := mailboxRoles[i]
		label := i18n.T("mail.folder." + r)
		return func() {
			settingRow(label, cmpTr("settings.account.mailbox."+r+".help", ""), func() ui.Element {
				sel := settingSelect(label, &b.roles[i], roleOptions(b, i))
				sel.OnChange(func() {
					live.Sync()
					defer live.Bump()
					folder := b.roles[i]
					p.writeMailbox(id, b, func(ctx context.Context) error { return p.a.svc.SetRoleFolder(ctx, id, r, folder) })
				})
				return sel
			})
		}
	}
	purge := func(i int) func() {
		r := []string{"junk", "trash"}[i]
		label := i18n.T("settings.account.purge." + r)
		desc := i18n.T("settings.account.purge." + r + ".help")
		if b.blocked[i] && b.purge[i] > 0 {
			desc = i18n.T("settings.account.purge.blocked")
		}
		return func() {
			settingRow(label, desc, func() ui.Element {
				sel := settingSelect(label, &b.purge[i], purgeOptions())
				sel.OnChange(func() {
					live.Sync()
					defer live.Bump()
					days := b.purge[i]
					p.writeMailbox(id, b, func(ctx context.Context) error { return p.a.svc.SetPurge(ctx, id, r, days) })
				})
				return sel
			})
		}
	}
	rows := []func(){role(0), role(1), role(2), purge(0), role(3), purge(1), role(4)}
	if p.a.unsupported(id, backend.FeaturePurge) != "" { // the server cannot expunge: no purge at all
		rows = []func(){role(0), role(1), role(2), role(3), role(4)}
	}
	settingsSection(i18n.T("settings.account.mailbox"), i18n.T("settings.account.mailbox.help"), rows...)
}

// parentOptions are the accounts acc can be attached to (ADR 0066): none,
// or a top-level mail account other than itself; an account others are
// attached to stays top-level, so it has only none (and its own parent,
// should one be stored).
func parentOptions(accs []core.Account, acc core.Account) []kit.Option[int64] {
	opts := []kit.Option[int64]{{Value: 0, Label: i18n.T("settings.account.parent.none")}}
	hasChildren := len(attachedTo(accs, acc.ID)) > 0
	for _, o := range accs {
		if o.ID == acc.ID || isArchive(o) || (o.ParentID != 0 || hasChildren) && o.ID != acc.ParentID {
			continue
		}
		opts = append(opts, kit.Option[int64]{Value: o.ID, Label: accountName(o)})
	}
	return opts
}

// parentRow is the account's 附属于 setting: the account whose mailbox it
// is shown as in the sidebar.
func (p *settingsPage) parentRow(acc core.Account) {
	help := i18n.T("settings.account.parent.help")
	if len(attachedTo(p.a.accounts, acc.ID)) > 0 {
		help = i18n.T("settings.account.parent.has_children")
	}
	settingRow(i18n.T("settings.account.parent"), help, func() ui.Element {
		sel := acc.ParentID
		field := settingSelect(i18n.T("settings.account.parent"), &sel, parentOptions(p.a.accounts, acc))
		field.OnChange(func() {
			live.Sync()
			defer live.Bump()
			p.setParent(acc.ID, sel)
		})
		return field
	})
}

// setParent attaches the account to parent (0: detaches it).
func (p *settingsPage) setParent(id, parent int64) {
	for i := range p.a.accounts {
		if p.a.accounts[i].ID == id {
			p.a.accounts[i].ParentID = parent
		}
	}
	p.patch(id, core.AccountPatch{ParentID: &parent}, nil)
}
