package app

import (
	"cmp"
	"context"
	"errors"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/auth"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// addressBooksView is the read-only CardDAV address books in Settings'
// accounts (ADR 0040): a mail account page's 通讯录 section, and the page of
// an address book with no mail account (addressbook:<id>).
type addressBooksView struct {
	a *App

	syncing map[int64]bool
	reauth  map[int64]bool
	linking map[int64]bool // by mail account: its address book is being added

	renameID int64 // the address book the name field is for
	rename   string

	dialog     string // "add", "password", "remove"; "" none
	open       bool
	busy       bool
	dlgErr     error
	dlgID      int64
	dlgGen     uint64
	preset     string
	name       string
	serverURL  string
	setup      int    // setupAuto, setupManual or setupAdvanced: the custom dialog's 账户类型
	serverPath string // 高级's
	serverPort string // 高级's; "" the scheme's
	username   string
	password   string
	showSecret bool
	client     clientForm
	signIn     browserLogin // Google's add

	add        func(context.Context, core.AddressBookInput) (core.AddressBook, error)
	updateAuth func(ctx context.Context, id int64, password, oauthFlowID string, client core.OAuthClient) (core.AddressBook, error)
}

func newAddressBooksView(a *App) *addressBooksView {
	return &addressBooksView{
		a:          a,
		syncing:    map[int64]bool{},
		reauth:     map[int64]bool{},
		linking:    map[int64]bool{},
		add:        a.svc.AddAddressBook,
		updateAuth: a.svc.UpdateAddressBookAuth,
	}
}

func addressBookRoute(id int64) string { return "addressbook:" + strconv.FormatInt(id, 10) }

// linkedBook is the address book of mail account id, if it has one.
func (a *App) linkedBook(id int64) (core.AddressBook, bool) {
	i := slices.IndexFunc(a.addressBooks, func(ab core.AddressBook) bool { return ab.Account == id })
	if i < 0 {
		return core.AddressBook{}, false
	}
	return a.addressBooks[i], true
}

// standaloneBook is the address book id with no mail account, if there is one.
func (a *App) standaloneBook(id int64) (core.AddressBook, bool) {
	i := slices.IndexFunc(a.addressBooks, func(ab core.AddressBook) bool { return ab.ID == id && ab.Account == 0 })
	if i < 0 {
		return core.AddressBook{}, false
	}
	return a.addressBooks[i], true
}

// abTrouble says whether an address book needs the user (action) or failed
// its last sync and tries again (retrying), for its row's badge.
func abTrouble(ab core.AddressBook) (action, retrying bool) {
	return ab.Status == "reauth_required", ab.Status != "" && ab.Status != "ok" && ab.Status != "reauth_required"
}

// entryRow is a row of Settings' accounts list: the mark with its status
// badge, the name, and what it syncs under it.
func (p *settingsPage) entryRow(e accountEntry, selected bool, route string, press func(bool)) {
	c := ui.Current()
	a := p.a
	t, th := theme.Of(), ui.Untrack(c.Theme)
	name, kind := "", ""
	var mark func()
	var action, retrying bool
	if acc := e.acc; acc != nil {
		name, kind = accountName(*acc), i18n.T("settings.accounts.kind.mail")
		if isArchive(*acc) {
			kind = i18n.T("mail.archive.kind")
		}
		level := a.syncHealth(*acc).level
		action, retrying = level == syncAction, level == syncRetrying
		if ab, ok := a.linkedBook(acc.ID); ok {
			kind += " · " + i18n.T("settings.addressbooks")
			abAction, abRetrying := abTrouble(ab)
			action, retrying = action || abAction, retrying || abRetrying
		}
		mark = func() { a.accountIcon(*acc, theme.MarkSm) }
	} else {
		name, kind = e.ab.Name, abKind(*e.ab)
		action, retrying = abTrouble(*e.ab)
		mark = func() { presetMark(e.ab.Preset, theme.MarkSm) }
	}
	kit.SidebarItem(kit.SidebarItemOpts{Selected: selected, OnClick: func() { defer live.Bump(); a.navigate(Route{Page: PageSettings, Settings: route}) }}).
		OnPress(press).Style(style.Height(th.Space(11))).Children(func() {
		badgedMark(mark, action, retrying)
		ui.Column().Style(style.Grow(1), style.Shrink(1), style.MinWidth(0)).Children(func() {
			ui.Text(name).Style(style.SingleLine(true))
			kit.Text(kind, t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.SingleLine(true))
		})
	})
}

func (v *addressBooksView) close() {
	v.dlgGen++
	v.signIn.Stop()
	v.dialog, v.open, v.busy, v.dlgErr = "", false, false, nil
	v.password, v.showSecret = "", false
}

// openAdd opens the add dialog for an address book with no mail account, on
// preset, the username and password filled in.
func (v *addressBooksView) openAdd(preset, username, password string) {
	v.close()
	pub := auth.GoogleCardDAVOAuth().Public
	v.dialog, v.open = "add", true
	v.preset = preset
	v.name, v.serverURL, v.username, v.password = "", "", username, password
	v.setup, v.serverPath, v.serverPort = setupAuto, "", ""
	v.client = clientForm{manual: true, public: pub != nil}
}

func (v *addressBooksView) openPassword(ab core.AddressBook) {
	v.close()
	v.dialog, v.open, v.dlgID = "password", true, ab.ID
}

func (v *addressBooksView) openRemove(ab core.AddressBook) {
	v.close()
	v.dialog, v.open, v.dlgID = "remove", true, ab.ID
}

// accountSection is a mail account page's 通讯录: a switch that links the
// address book its credentials reach, then its collections and sync.
func (v *addressBooksView) accountSection(acc core.Account) {
	preset := core.LinkedAddressBookPreset(acc)
	if preset == "" || isArchive(acc) {
		return
	}
	a := v.a
	ab, linked := a.linkedBook(acc.ID)
	brand := presetPlaceholderName(preset)
	desc := i18n.Tf("settings.addressbooks.link.help", brand)
	if linked && len(ab.Collections) == 1 {
		desc = i18n.Plural("settings.addressbooks.cards", ab.Collections[0].CardCount) + " · " + desc
	}
	rows := []func(){func() {
		on := linked || v.linking[acc.ID]
		kit.FieldWith(kit.FieldOpts{Horizontal: true, Switch: live.Sig(&on), Disabled: v.linking[acc.ID]}, i18n.Tf("settings.addressbooks.link", brand), desc, "", nil).OnChange(func() {
			live.Sync()
			defer live.Bump()
			if on {
				v.link(acc)
			} else {
				v.unlink(ab)
			}
		})
	}}
	if linked {
		rows = append(rows, v.bookRows(ab)...)
	}
	settingsSection(i18n.T("settings.addressbooks"), i18n.T("settings.addressbooks.foot"), rows...)
}

// bookRows are an address book's rows: its reauth, its collections when the
// server has more than one, and its sync. With one collection there is no
// list: its count goes on the switch row (a linked one's) or the sync row.
func (v *addressBooksView) bookRows(ab core.AddressBook) []func() {
	var rows []func()
	if ab.Status == "reauth_required" {
		rows = append(rows, func() {
			settingRow(i18n.T("settings.addressbooks.status.reauth"), abDetailText(ab), func() ui.Element { v.authAction(ab); return ui.Element{} })
		})
	}
	syncDesc := v.syncText(ab)
	// A sole collection the user turned off keeps its switch: nothing else turns it back on.
	list := len(ab.Collections) > 1 || len(ab.Collections) == 1 && !ab.Collections[0].Enabled
	if ab.Account == 0 && len(ab.Collections) == 1 && !list {
		syncDesc = i18n.Plural("settings.addressbooks.cards", ab.Collections[0].CardCount) + " · " + syncDesc
	}
	if list {
		for _, col := range ab.Collections {
			rows = append(rows, func() {
				on := col.Enabled
				kit.FieldWith(kit.FieldOpts{Horizontal: true, Switch: live.Sig(&on)}, col.Name, i18n.Plural("settings.addressbooks.cards", col.CardCount), "", nil).
					Label(i18n.Tf("settings.addressbooks.collection.toggle", col.Name)).OnChange(func() {
					live.Sync()
					defer live.Bump()
					v.toggleCollection(ab.ID, col.ID, on)
				})
			})
		}
	}
	return append(rows, func() {
		settingRow(i18n.T("settings.addressbooks.sync"), syncDesc, func() ui.Element {
			rowButton(i18n.T("settings.account.sync_now"), kit.Outline, v.syncing[ab.ID]).
				Label(i18n.Tf("settings.addressbooks.sync.aria", ab.Name)).OnClick(func() { defer live.Bump(); v.syncNow(ab.ID) })
			return ui.Element{}
		})
	})
}

// syncText is the sync row's description: the last sync, or what went wrong.
func (v *addressBooksView) syncText(ab core.AddressBook) string {
	switch {
	case v.syncing[ab.ID]:
		return i18n.T("shell.sync.syncing")
	case ab.Status == "error":
		return abDetailText(ab)
	case !ab.LastSyncedAt.IsZero():
		return i18n.Tf("settings.addressbooks.sync.last", v.a.ago(ab.LastSyncedAt))
	}
	return i18n.T("settings.addressbooks.sync.every")
}

// page is an address book with no mail account: its name, collections,
// sign-in and removal, as an account's page.
func (v *addressBooksView) page(ab core.AddressBook) {
	a := v.a
	t := theme.Of()
	if v.renameID != ab.ID {
		v.renameID, v.rename = ab.ID, ab.Name
	}
	ui.Column().Style(style.Gap(theme.HeadingGap)).Children(func() {
		pageHeading(ab.Name, "")
		ui.Text(abKind(ab)).Style(style.TextColor(t.Muted))
	})
	settingsSection(i18n.T("settings.account.basic"), "", func() {
		settingRow(i18n.T("settings.account.alias"), "", func() ui.Element {
			field := kit.Input(live.Sig(&v.rename), kit.InputOpts{}).Style(style.Width(theme.SettingsControlWidth)).Label(i18n.T("settings.account.alias"))
			field.OnChange(func() {
				live.Sync()
				defer live.Typed() // typing: the page stays, and the field its focus
				if name, id := strings.TrimSpace(v.rename), ab.ID; name != "" {
					a.writes.Chain("addressbooks", func(ctx context.Context) error { return a.svc.RenameAddressBook(ctx, id, name) }, func(err error) {
						if err != nil {
							a.toastErr(err)
						}
						a.load()
					})
				}
			})
			return field
		})
	})
	foot := ""
	if len(ab.Collections) > 1 {
		foot = i18n.T("settings.addressbooks.collections.foot")
	}
	settingsSection(i18n.T("settings.addressbooks"), foot, v.bookRows(ab)...)
	settingsSection(i18n.T("settings.account.login"), "",
		func() {
			settingRow(i18n.T("settings.account.login.method"), abAuthText(ab), func() ui.Element { v.authAction(ab); return ui.Element{} })
		},
		func() {
			settingRow("CardDAV", "", func() ui.Element {
				kit.Text(ab.URL, t.Text.Xs).Style(style.Font(theme.Mono)).Style(style.TextColor(t.Muted)).Style(style.Shrink(1))
				return ui.Element{}
			})
		})
	settingsSection(i18n.T("settings.account.remove"), "", func() {
		settingRow(i18n.T("settings.addressbooks.remove.row"), strings.TrimRight(i18n.T("settings.addressbooks.remove.desc"), "。."), func() ui.Element {
			kit.Button(i18n.T("settings.account.remove.button"), kit.ButtonOpts{Size: kit.SizeSm, Variant: kit.Outline, Tone: kit.ToneDanger}).
				Label(i18n.Tf("settings.addressbooks.remove.aria", ab.Name)).OnClick(func() { defer live.Bump(); v.openRemove(ab) })
			return ui.Element{}
		})
	})
}

// abHost is the host of the address book's server.
func abHost(ab core.AddressBook) string {
	if u, err := url.Parse(ab.URL); err == nil && u.Hostname() != "" {
		return u.Hostname()
	}
	return ab.URL
}

// abKind is an address book's second line in the sidebar and under its page's title.
func abKind(ab core.AddressBook) string {
	return strings.Join(slices.DeleteFunc([]string{i18n.T("settings.addressbooks"), abHost(ab)}, func(s string) bool { return s == "" }), " · ")
}

// abAuthText says how the address book signs in.
func abAuthText(ab core.AddressBook) string {
	if ab.AuthType == "oauth" {
		return i18n.T("settings.account.login.oauth")
	}
	return i18n.Tf("settings.account.login.secret", presetSecretName(ab.Preset))
}

func (v *addressBooksView) authAction(ab core.AddressBook) {
	aria := i18n.Tf("settings.addressbooks.auth.aria", ab.Name)
	variant := kit.Outline
	if ab.Status == "reauth_required" {
		variant = kit.Default
	}
	if ab.AuthType == "oauth" {
		label, disabled := i18n.T("onboarding.relogin"), false
		if v.reauth[ab.ID] {
			label, disabled = i18n.T("settings.account.reauth.waiting"), true
		}
		kit.Button(label, kit.ButtonOpts{Variant: variant, Size: kit.SizeSm, Disabled: disabled}).
			Label(aria).OnClick(func() { defer live.Bump(); v.reauthorize(ab) })
		return
	}
	label := i18n.Tf("settings.account.login.update", presetSecretName(ab.Preset))
	kit.Button(label, kit.ButtonOpts{Variant: variant, Size: kit.SizeSm}).
		Label(aria).OnClick(func() { defer live.Bump(); v.openPassword(ab) })
}

// link adds the address book acc's credentials reach (the switch turned on).
func (v *addressBooksView) link(acc core.Account) {
	a := v.a
	id, preset, email := acc.ID, core.LinkedAddressBookPreset(acc), acc.Email
	v.linking[id] = true
	a.do(func(ctx context.Context) error { return a.linkAddressBook(ctx, id, preset, email) }, func(err error) {
		delete(v.linking, id)
		if preset == core.PresetGoogle && !errors.Is(err, context.Canceled) {
			a.plat.ShowWindow()
		}
		if err != nil && !errors.Is(err, context.Canceled) {
			a.toastErr(err)
		}
		a.load()
	})
}

// linkAddressBook adds mail account id's address book: Google's after a
// sign-in in the browser for its contacts, the others with the account's password.
func (a *App) linkAddressBook(ctx context.Context, id int64, preset, email string) error {
	in := core.AddressBookInput{Account: id, Preset: preset, SyncLater: true}
	if preset == core.PresetGoogle {
		// The mail account's own OAuth client first (a Workspace admin may allow only it); none falls back to the public one.
		s, err := signInBrowser(ctx, a.oauth, a.plat.OpenURL, signInRequest{Provider: core.ProviderGoogleCardDAV, Hint: email,
			Client: core.OAuthClient{Account: id}, Public: auth.GoogleCardDAVOAuth().Public}, nil)
		if err != nil {
			return err
		}
		in.OAuthFlowID = s.Flow
		if s.Client.Account == 0 { // the public one
			in.Client = s.Client
		}
	}
	_, err := a.svc.AddAddressBook(ctx, in)
	return err
}

// unlink removes a mail account's address book (the switch turned off): its
// cache goes; turning it on again syncs it anew.
func (v *addressBooksView) unlink(ab core.AddressBook) {
	a := v.a
	a.writes.Chain("addressbooks", func(ctx context.Context) error { return a.svc.RemoveAddressBook(ctx, ab.ID) }, func(err error) {
		if err != nil {
			a.toastErr(err)
		}
		a.load()
	})
}

func (v *addressBooksView) syncNow(id int64) {
	if v.syncing[id] {
		return
	}
	a := v.a
	v.syncing[id] = true
	a.do(func(ctx context.Context) error {
		return a.svc.SyncAddressBook(ctx, id)
	}, func(err error) {
		delete(v.syncing, id)
		if err != nil {
			a.toastErr(err)
		}
		a.load()
	})
}

func (v *addressBooksView) toggleCollection(abID, colID int64, on bool) {
	a := v.a
	// Apply optimistically so the switch responds on the same frame.
	books := slices.Clone(a.addressBooks)
	for i := range books {
		if books[i].ID != abID {
			continue
		}
		cols := slices.Clone(books[i].Collections)
		for j := range cols {
			if cols[j].ID == colID {
				cols[j].Enabled = on
				if !on {
					cols[j].CardCount = 0
				}
			}
		}
		books[i].Collections = cols
	}
	a.addressBooks = books
	a.writes.Chain("addressbooks", func(ctx context.Context) error {
		return a.svc.SetAddressBookCollectionEnabled(ctx, colID, on)
	}, func(err error) {
		if err != nil {
			a.toastErr(err)
		}
		a.load()
	})
}

func (v *addressBooksView) reauthorize(ab core.AddressBook) {
	if v.reauth[ab.ID] {
		return
	}
	a, id, updateAuth := v.a, ab.ID, v.updateAuth
	v.reauth[id] = true // its button is disabled meanwhile: nothing supersedes this sign-in, which lands off the page too
	req := signInRequest{Provider: core.ProviderGoogleCardDAV, Hint: ab.Username, Client: core.OAuthClient{AddressBook: id}, Public: auth.GoogleCardDAVOAuth().Public}
	new(browserLogin).Start(a, req, func(s signIn, err error) {
		if err != nil {
			delete(v.reauth, id)
			a.toastErr(err)
			return
		}
		var passClient core.OAuthClient
		if s.Client.AddressBook == 0 { // the public one
			passClient = s.Client
		}
		a.writes.Chain("addressbooks", func(ctx context.Context) error {
			_, err := updateAuth(ctx, id, "", s.Flow, passClient)
			return err
		}, func(err error) {
			delete(v.reauth, id)
			if err != nil {
				a.toastErr(err)
			} else {
				a.toastAs(kit.ToastSuccess, i18n.T("settings.account.reauth.done"))
			}
			a.load()
		})
	})
}

func (v *addressBooksView) byID(id int64) (core.AddressBook, bool) {
	for _, ab := range v.a.addressBooks {
		if ab.ID == id {
			return ab, true
		}
	}
	return core.AddressBook{}, false
}

func (v *addressBooksView) dialogView() {
	if v.dialog == "" {
		return
	}
	if !v.open {
		v.close()
		return
	}
	a := v.a
	switch v.dialog {
	case "add":
		v.addDialogView()
	case "password":
		ab, ok := v.byID(v.dlgID)
		if !ok {
			v.close()
			return
		}
		secretLabel := presetSecretName(ab.Preset)
		title := i18n.Tf("settings.account.login.update", secretLabel)
		body := func() {
			ui.Field(secretLabel, func() { secretInput(&v.password, &v.showSecret) }).
				Description(i18n.T("onboarding.secret.help"))
			secretWhitespaceHint(&v.password)
			if v.dlgErr != nil {
				kit.Alert(kit.ToneDanger, humanize(v.dlgErr), nil)
			}
		}
		id, updateAuth, gen := ab.ID, v.updateAuth, v.dlgGen
		kit.Dialog(live.Sig(&v.open), title, kit.DialogOpts{Size: kit.DialogSm, Close: i18n.T("common.close")}, body, func() {
			kit.Button(i18n.T("common.cancel"), kit.ButtonOpts{Variant: kit.Outline}).OnClick(live.H(v.close))
			kit.Button(i18n.T("common.save"), kit.ButtonOpts{}).Disabled(live.F(func() bool { return v.busy || v.password == "" })).OnClick(func() {
				live.Sync()
				defer live.Bump()
				pw := v.password // as typed: the dialog is not made anew by typing
				v.busy, v.dlgErr = true, nil
				a.writes.Chain("addressbooks", func(ctx context.Context) error {
					_, err := updateAuth(ctx, id, pw, "", core.OAuthClient{})
					return err
				}, func(err error) {
					if gen == v.dlgGen && v.dialog == "password" {
						v.busy, v.dlgErr = false, err
						if err == nil {
							v.close()
							a.toastAs(kit.ToastSuccess, i18n.Tf("settings.account.password.updated", secretLabel))
						}
					}
					a.load()
				})
			})
		})
	case "remove":
		ab, ok := v.byID(v.dlgID)
		if !ok {
			v.close()
			return
		}
		id, gen := ab.ID, v.dlgGen
		kit.Dialog(live.Sig(&v.open), i18n.Tf("settings.addressbooks.remove.title", ab.Name),
			kit.DialogOpts{Size: kit.DialogSm, Alert: true, Desc: i18n.T("settings.addressbooks.remove.desc"), Close: i18n.T("common.close")},
			func() {
				if v.dlgErr != nil {
					kit.Alert(kit.ToneDanger, humanize(v.dlgErr), nil)
				}
			}, func() {
				kit.Button(i18n.T("common.cancel"), kit.ButtonOpts{Variant: kit.Outline}).OnClick(live.H(v.close))
				kit.Button(i18n.T("common.delete"), kit.ButtonOpts{Variant: kit.Ghost, Tone: kit.ToneDanger, Disabled: v.busy}).OnClick(func() {
					defer live.Bump()
					v.busy, v.dlgErr = true, nil
					a.writes.Chain("addressbooks", func(ctx context.Context) error {
						return a.svc.RemoveAddressBook(ctx, id)
					}, func(err error) {
						if gen == v.dlgGen && v.dialog == "remove" {
							v.busy, v.dlgErr = false, err
							if err == nil {
								v.close()
								if a.route.Page == PageSettings && a.route.Settings == addressBookRoute(id) {
									a.navigate(Route{Page: PageSettings}) // the first account's page
								}
							}
						}
						a.load()
					})
				})
			})
	}
}

func (v *addressBooksView) addDialogView() {
	// Its body and buttons follow the state: the kind and the setup chosen show their fields.
	kit.Dialog(live.Sig(&v.open), i18n.T("settings.addressbooks.add"),
		kit.DialogOpts{Size: kit.DialogMd, Top: true, Desc: i18n.T("settings.addressbooks.dialog.sub"), Close: i18n.T("common.close")},
		func() { live.Page(func() { body, _ := v.addDialogParts(); body() }) },
		func() { live.Page(func() { _, footer := v.addDialogParts(); footer() }) })
}

// addDialogParts are the add dialog's body and buttons as the state has them.
func (v *addressBooksView) addDialogParts() (body, footer func()) {
	c := ui.Current()
	a := v.a
	t, th := theme.Of(), ui.Untrack(c.Theme)
	pub := auth.GoogleCardDAVOAuth().Public
	// The kind comes from where the dialog was opened (添加账户: CardDAV 通讯录, or a
	// provider with 邮件 unticked): iCloud, Fastmail and Gmail are chosen there.
	var curPreset core.AddressBookPreset
	for _, pr := range a.svc.ListAddressBookPresets() {
		if pr.ID == v.preset {
			curPreset = pr
		}
	}

	body = func() {
		if v.preset == core.PresetGoogle {
			ui.Field(i18n.T("settings.addressbooks.name.optional"), func() {
				kit.Input(live.Sig(&v.name), kit.InputOpts{Placeholder: "Google"})
			})
			v.client.choice(pub)
			v.client.view(a, i18n.T("settings.account.client.secret_help"), pub)
			if v.signIn.waiting() {
				ui.Row().Style(style.Gap(th.Space(2)), style.Align(style.Center)).Children(func() {
					kit.Spinner()
					kit.Text(i18n.T("onboarding.oauth.opened"), t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.Grow(1)).Style(style.Shrink(1))
					if v.signIn.url != "" {
						u := v.signIn.url
						kit.Button(i18n.T("onboarding.oauth.reopen"), kit.ButtonOpts{Variant: kit.Link, Size: kit.SizeSm}).
							OnClick(func() { defer live.Bump(); a.do(func(context.Context) error { return a.plat.OpenURL(u) }, a.toastErr) })
					}
				})
			}
		} else {
			if hint := presetHint(v.preset); hint != "" {
				kit.Block(ui.Column(), kit.ToneCard).Style(style.Gap(th.Space(1))).Style(style.Padding(th.Space(3))).Children(func() {
					kit.Text(hint, t.Text.Xs).Style(style.TextColor(t.Muted))
					if curPreset.HelpURL != "" {
						u := curPreset.HelpURL
						kit.Button(i18n.T("settings.addressbooks.help.link"), kit.ButtonOpts{Variant: kit.Link, Size: kit.SizeSm}).
							Style(style.AlignSelf(style.Start)).OnClick(func() { defer live.Bump(); a.do(func(context.Context) error { return a.plat.OpenURL(u) }, a.toastErr) })
					}
				})
			}
			custom := v.preset == core.PresetCustom
			if custom { // 账户类型, as macOS Contacts' CardDAV account: 自动, 手动, 高级
				setups := []kit.Option[int]{
					{Value: setupAuto, Label: i18n.T("settings.addressbooks.setup.auto")},
					{Value: setupManual, Label: i18n.T("settings.addressbooks.setup.manual")},
					{Value: setupAdvanced, Label: i18n.T("settings.addressbooks.setup.advanced")},
				}
				f := ui.Field(i18n.T("settings.addressbooks.setup"), func() {
					kit.Select(live.SigChoice(&v.setup), setups).Label(i18n.T("settings.addressbooks.setup"))
				})
				if v.setup == setupAuto {
					f.Description(i18n.T("settings.addressbooks.setup.auto.help"))
				}
			}
			userPlaceholder := "alice@example.com"
			switch v.preset {
			case core.PresetICloud:
				userPlaceholder = "you@icloud.com"
			case core.PresetFastmail:
				userPlaceholder = "you@fastmail.com"
			}
			ui.Field(i18n.T("onboarding.username"), func() {
				kit.Input(live.Sig(&v.username), kit.InputOpts{Placeholder: userPlaceholder})
			})
			secLabel := presetSecretName(v.preset)
			ui.Field(secLabel, func() { secretInput(&v.password, &v.showSecret) })
			secretWhitespaceHint(&v.password)
			if custom && v.setup != setupAuto {
				f := ui.Field(i18n.T("settings.addressbooks.server"), func() {
					kit.Input(live.Sig(&v.serverURL), kit.InputOpts{Placeholder: "dav.example.com", Mono: true})
				})
				if v.setup == setupManual {
					f.Description(i18n.T("settings.addressbooks.server.help"))
				}
			}
			if custom && v.setup == setupAdvanced {
				ui.Row().Style(style.Gap(th.Space(2)), style.Align(style.Start)).Children(func() {
					ui.Field(i18n.T("settings.addressbooks.path"), func() {
						kit.Input(live.Sig(&v.serverPath), kit.InputOpts{Placeholder: "/principals/users/alice/", Mono: true})
					}).Style(style.Grow(1))
					ui.Field(i18n.T("onboarding.port"), func() {
						kit.Input(live.Sig(&v.serverPort), kit.InputOpts{Placeholder: i18n.T("settings.addressbooks.port.auto")})
					}).Style(style.Width(theme.PortWidth))
				})
				kit.Text(i18n.T("settings.addressbooks.ssl"), t.Text.Xs).Style(style.TextColor(t.Muted))
			}
			ui.Field(i18n.T("settings.addressbooks.name.optional"), func() {
				kit.Input(live.Sig(&v.name), kit.InputOpts{Placeholder: presetPlaceholderName(v.preset)})
			})
		}

		if v.dlgErr != nil {
			kit.Alert(kit.ToneDanger, humanize(v.dlgErr), nil)
		}
	}

	footer = func() {
		kit.Button(i18n.T("common.cancel"), kit.ButtonOpts{Variant: kit.Outline}).OnClick(live.H(v.close))
		if v.preset == core.PresetGoogle {
			blocked := live.F(func() bool { // typing the client in does not make the dialog anew
				client := v.client.client(pub)
				return v.busy || v.signIn.waiting() || client.ID == "" || client.Secret == ""
			})
			kit.Button(i18n.T("onboarding.own_client.signin"), kit.ButtonOpts{}).Disabled(blocked).OnClick(func() {
				live.Sync()
				defer live.Bump()
				v.submitGoogleAdd(v.client.client(pub)) // as typed now
			})
			return
		}
		incomplete := live.F(func() bool { // typing does not make the dialog anew
			_, urlOK := v.startURL()
			return strings.TrimSpace(v.username) == "" || v.password == "" || !urlOK
		})
		label := i18n.T("onboarding.connect")
		if v.busy { // discovery takes a while: the spinner in the button, as the contacts page's refresh
			connecting := i18n.T("onboarding.check.connecting")
			kit.ButtonFrame(kit.ButtonOpts{Disabled: true}).Label(connecting).Children(func() {
				kit.Spinner().Style(style.Width(theme.Icon), style.Height(theme.Icon))
				ui.Text(connecting)
			})
			return
		}
		kit.Button(label, kit.ButtonOpts{}).Disabled(incomplete).OnClick(live.H(v.submitPasswordAdd))
	}

	return body, footer
}

// The custom dialog's 账户类型, as macOS Contacts: 自动 finds the server from
// the username's domain, 手动 takes a server, 高级 a server, path and port.
// There is no SSL switch: CardDAV off this computer is always HTTPS.
const (
	setupAuto = iota
	setupManual
	setupAdvanced
)

// startURL is where discovery starts for the dialog's fields ("" for a preset,
// which has its own), and whether they name one.
func (v *addressBooksView) startURL() (string, bool) {
	if v.preset != core.PresetCustom {
		return "", true
	}
	server := strings.TrimSpace(v.serverURL)
	switch v.setup {
	case setupAuto:
		_, domain, ok := strings.Cut(strings.TrimSpace(v.username), "@")
		if !ok || domain == "" || strings.ContainsAny(domain, "/:@ ") {
			return "", false
		}
		return domain, true
	case setupAdvanced:
		if server == "" {
			return "", false
		}
		u, err := url.Parse(server)
		if err != nil || u.Host == "" {
			u = &url.URL{Scheme: "https", Host: server}
		}
		if port := strings.TrimSpace(v.serverPort); port != "" {
			if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
				return "", false
			}
			u.Host = net.JoinHostPort(u.Hostname(), port)
		}
		if p := strings.TrimSpace(v.serverPath); p != "" {
			u.Path = "/" + strings.TrimPrefix(p, "/")
		}
		return u.String(), true
	}
	return server, server != ""
}

// added closes the add dialog onto the new address book's page.
func (v *addressBooksView) added(gen uint64, ab core.AddressBook, err error) {
	a := v.a
	if gen == v.dlgGen && v.dialog == "add" {
		v.busy, v.dlgErr = false, err
		if err == nil {
			v.close()
			a.navigate(Route{Page: PageSettings, Settings: addressBookRoute(ab.ID)})
		}
	}
	a.load()
}

func (v *addressBooksView) submitPasswordAdd() {
	if v.busy {
		return
	}
	a := v.a
	v.busy, v.dlgErr = true, nil
	gen, add := v.dlgGen, v.add
	rawURL, _ := v.startURL()
	in := core.AddressBookInput{
		Preset:    v.preset,
		Name:      strings.TrimSpace(v.name),
		URL:       rawURL,
		Username:  strings.TrimSpace(v.username),
		Password:  v.password,
		SyncLater: true, // the dialog closes once saved; a server with many cards syncs after
	}
	var ab core.AddressBook
	a.writes.Chain("addressbooks", func(ctx context.Context) (err error) {
		ab, err = add(ctx, in)
		return err
	}, func(err error) { v.added(gen, ab, err) })
}

func (v *addressBooksView) submitGoogleAdd(client core.OAuthClient) {
	if v.busy || v.signIn.waiting() {
		return
	}
	a, add := v.a, v.add
	name := strings.TrimSpace(v.name)
	v.dlgGen++
	gen := v.dlgGen
	v.dlgErr = nil
	v.signIn.Start(a, signInRequest{Provider: core.ProviderGoogleCardDAV, Client: client}, func(s signIn, err error) {
		if gen != v.dlgGen || v.dialog != "add" {
			return
		}
		if err != nil {
			if !errors.Is(err, context.Canceled) {
				v.dlgErr = err
			}
			return
		}
		v.busy = true
		in := core.AddressBookInput{
			Preset:      core.PresetGoogle,
			Name:        name,
			Username:    s.Email,
			OAuthFlowID: s.Flow,
			Client:      client,
			SyncLater:   true,
		}
		var ab core.AddressBook
		a.writes.Chain("addressbooks", func(ctx context.Context) (err error) {
			ab, err = add(ctx, in)
			return err
		}, func(err error) { v.added(gen, ab, err) })
	})
}

func presetMark(preset string, size float32) {
	brandID := ""
	switch preset {
	case core.PresetICloud:
		brandID = "icloud"
	case core.PresetFastmail:
		brandID = "fastmail"
	case core.PresetGoogle:
		brandID = "gmail"
	}
	if brandID != "" {
		if b := icons.Brand(brandID); b != nil {
			markTile(b, size)
			return
		}
	}
	iconMark("contacts", size)
}

// iconMark is icon on a mark's tile, for an entry with no logo of its own.
func iconMark(icon string, size float32) {
	t := theme.Of()
	r := t.Radius.Md
	if size <= theme.MarkSm {
		r = t.Radius.Sm
	}
	iconSz := float32(theme.Icon)
	if size <= theme.MarkSm {
		iconSz = theme.IconSm
	}
	fill, border := t.Hover, float32(theme.Hairline)
	if size > theme.MarkMd { // the window's larger tile: the hover tint, no outline
		r, fill, border = t.Radius.Lg, t.HoverTint, 0
	}
	tile := ui.Box().Style(style.Width(size), style.Height(size)).Style(style.NoShrink(true), style.Radius(r), style.Background(fill), style.BorderWidth(border), style.BorderColor(t.Border), style.Align(style.Center), style.Justify(style.Center))
	tile.Children(func() {
		ui.Icon(icons.Get(icon)).Style(style.Width(iconSz), style.Height(iconSz)).Style(style.TextColor(t.Foreground))
	})
}

func presetPlaceholderName(preset string) string {
	switch preset {
	case core.PresetICloud:
		return "iCloud"
	case core.PresetFastmail:
		return "Fastmail"
	case core.PresetGoogle:
		return "Google"
	default:
		return "CardDAV"
	}
}

func presetSecretName(preset string) string {
	if preset == core.PresetICloud || preset == core.PresetFastmail {
		return i18n.T("onboarding.login.app_password")
	}
	return i18n.T("onboarding.login.password")
}

func presetHint(preset string) string {
	switch preset {
	case core.PresetICloud:
		return i18n.T("settings.addressbooks.icloud.hint")
	case core.PresetFastmail:
		return i18n.T("settings.addressbooks.fastmail.hint")
	default:
		return ""
	}
}

func abDetailText(ab core.AddressBook) string {
	if ab.StatusDetail != "" {
		if s := tr("settings.addressbooks.detail." + ab.StatusDetail); s != "" {
			return s
		}
	}
	if ab.Status == "reauth_required" {
		return i18n.T("settings.addressbooks.detail.auth_rejected")
	}
	return i18n.T("settings.addressbooks.detail.sync_failed")
}

// accountEntry is a row of Settings' accounts list: a mail account or an
// address book with none.
type accountEntry struct {
	acc *core.Account
	ab  *core.AddressBook
}

// name is what the entry is called: the account's address, the book's name.
func (e accountEntry) name() string {
	if e.acc != nil {
		return accountName(*e.acc)
	}
	return e.ab.Name
}

func (e accountEntry) key() core.AccountEntry {
	if e.acc != nil {
		return core.AccountEntry{Account: e.acc.ID}
	}
	return core.AccountEntry{AddressBook: e.ab.ID}
}

// accountEntries are the mail accounts and standalone address books in their
// shared order, which is also the address books' priority.
func (a *App) accountEntries() []accountEntry {
	var es []accountEntry
	for i := range a.accounts {
		es = append(es, accountEntry{acc: &a.accounts[i]})
	}
	for i := range a.addressBooks {
		if a.addressBooks[i].Account == 0 {
			es = append(es, accountEntry{ab: &a.addressBooks[i]})
		}
	}
	slices.SortStableFunc(es, func(x, y accountEntry) int { // as core's abPriority: the account first on a tie
		px, py := 0, 0
		if x.acc != nil {
			px = x.acc.Position
		} else {
			px = x.ab.SortOrder
		}
		if y.acc != nil {
			py = y.acc.Position
		} else {
			py = y.ab.SortOrder
		}
		return cmp.Or(cmp.Compare(px, py), cmp.Compare(boolInt(x.acc == nil), boolInt(y.acc == nil)))
	})
	return es
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// moveEntry puts the accounts list's row i before the one at to (len for the
// end): at once here, then saved. A failed save reloads the order saved.
func (p *settingsPage) moveEntry(i, to int) {
	a := p.a
	if to > i {
		to-- // i is taken out first
	}
	if to == i {
		return
	}
	es := a.accountEntries()
	e := es[i]
	es = slices.Insert(slices.Delete(es, i, i+1), to, e)
	order := make([]core.AccountEntry, len(es))
	pos := map[core.AccountEntry]int{}
	for k, e := range es {
		order[k], pos[e.key()] = e.key(), k
	}
	accs := slices.Clone(a.accounts)
	for k := range accs {
		accs[k].Position = pos[core.AccountEntry{Account: accs[k].ID}]
	}
	slices.SortStableFunc(accs, func(x, y core.Account) int { return cmp.Compare(x.Position, y.Position) })
	books := slices.Clone(a.addressBooks)
	for k := range books {
		if books[k].Account != 0 {
			books[k].SortOrder = pos[core.AccountEntry{Account: books[k].Account}]
		} else {
			books[k].SortOrder = pos[core.AccountEntry{AddressBook: books[k].ID}]
		}
	}
	slices.SortStableFunc(books, func(x, y core.AddressBook) int { return cmp.Compare(x.SortOrder, y.SortOrder) })
	a.accounts, a.addressBooks = accs, books
	a.writes.Chain("accounts", func(ctx context.Context) error { return a.svc.ReorderAccountEntries(ctx, order) }, func(err error) {
		if err != nil {
			a.toastErr(err)
			a.load()
		}
	})
}
