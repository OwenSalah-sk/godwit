package app

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/sysproxy"
	"github.com/godwit-email/godwit/internal/theme"
)

// avatarSettingsChanged reports whether a settings change can affect whether
// or how remote sender avatars load (remote-image policy, their sources or proxy).
func avatarSettingsChanged(old, st core.Settings) bool {
	return st.RemoteImages != old.RemoteImages ||
		st.Gravatar != old.Gravatar || st.Favicons != old.Favicons || st.BIMI != old.BIMI ||
		st.ProxyMode != old.ProxyMode ||
		st.ProxyURL != old.ProxyURL ||
		!slices.Equal(st.ProxyBypass, old.ProxyBypass) ||
		st.ProxyUser != old.ProxyUser ||
		st.ProxyPassword != old.ProxyPassword ||
		st.ProxyPasswordSet != old.ProxyPasswordSet
}

// changeSettings shows st at once and saves it as a full snapshot; a save
// still waiting is replaced. A failure of the newest save reverts to the
// last confirmed settings.
func (a *App) changeSettings(st core.Settings) {
	old := a.settings
	a.settings = st
	a.settingsGen++
	a.settingsVer++
	ver := a.settingsVer
	if avatarSettingsChanged(old, st) {
		a.avatarPolicyVer++
	}
	pVer := a.avatarPolicyVer
	a.settingsEffects(old, st, false)
	save := a.saveSettings
	var saved core.Settings
	a.writes.Submit("settings", a.settingsGen, func(ctx context.Context) (err error) {
		saved, err = save(ctx, st)
		return err
	}, func(gen uint64, err error) {
		a.refreshTasks() // saved or not, ask again: it may name other models
		settledPolicy := false
		if err == nil {
			a.settingsOK, a.settingsSavedVer = saved, ver
			if pVer > a.avatarPolicySavedVer {
				a.avatarPolicySavedVer = pVer
				settledPolicy = true
			}
		}
		if gen != a.settingsGen {
			return
		}
		if err != nil {
			cur := a.settings
			a.settings = a.settingsOK
			a.settingsVer++
			a.settingsSavedVer = a.settingsVer
			needSettle := a.avatarPolicyVer != a.avatarPolicySavedVer || avatarSettingsChanged(cur, a.settings)
			if needSettle {
				a.avatarPolicyVer++
				a.avatarPolicySavedVer = a.avatarPolicyVer
			}
			a.settingsEffects(cur, a.settings, false)
			if needSettle {
				a.mail.reader.avatarsChanged(settingsSettled)
			}
			a.toastErr(err)
			return
		}
		a.settings = saved
		if settledPolicy {
			a.mail.reader.avatarsChanged(settingsSettled)
		}
	})
}

// settingsEffects tells the platform and the catalog what changed from old to st.
// On initial load, automatic update checks wait for watchLatest (latestFirst).
func (a *App) settingsEffects(old, st core.Settings, initial bool) {
	if st.RemoteImages != old.RemoteImages {
		a.mail.reader.avatarsChanged(trustChanged)
		a.contacts().avatars = nil
	} else if avatarSettingsChanged(old, st) {
		a.mail.reader.avatarsChanged(settingsChanged)
		a.contacts().avatars = nil
	}
	if st.Theme != old.Theme {
		a.plat.SetThemeSource(st.Theme)
	}
	if !initial && st.UpdateChecks && !old.UpdateChecks {
		a.readLatest() // what was skipped while they were off
	}
	if on := opensAtLogin(st); on != opensAtLogin(old) {
		plat := a.plat
		a.writes.Chain("open-at-login", func(context.Context) error { return plat.SetOpenAtLogin(on) }, a.toastErr)
		a.checkLoginItem()
	}
	if st.UILanguage != old.UILanguage {
		a.setLanguage(st.UILanguage)
	}
	a.plat.SettingsChanged(st)
	if old.ShowTrayIcon && !st.ShowTrayIcon && a.offScreen {
		// The way back from the menu bar went (the tray's own Hide menu bar
		// icon): the window comes back, and with it the Dock tile.
		a.plat.ShowWindow()
	}
	if st.UnreadOnAppIcon != old.UnreadOnAppIcon {
		a.showUnread(a.inboxUnread)
	}
}

// unreadOnAppIconHelp says the badge goes with the Dock tile, which macOS
// leaves while the main window is closed if the tray icon is on (#898).
func unreadOnAppIconHelp(tray bool) string {
	if goos != "darwin" || !tray {
		return ""
	}
	return i18n.T("settings.unread_on_app_icon.help")
}

// opensAtLogin reports whether st wants Godwit's one login item: for the
// interface (开机时自动启动) or for the backend (一直继续), which Linux
// leaves to the user's own service (README: Receive mail from login on Linux).
func opensAtLogin(st core.Settings) bool {
	return st.LaunchAtLogin || st.BackgroundReceive == core.BackgroundReceiveAlways && goos != "linux"
}

// checkLoginItem asks the system, after the open-at-login requests before
// it, whether the login item runs: one the user turned off there shows as
// off under the settings, and Godwit does not turn it on again by itself.
func (a *App) checkLoginItem() {
	plat, want, on := a.plat, opensAtLogin(a.settings), false
	a.writes.Chain("open-at-login", func(context.Context) error { on = want && plat.OpenAtLogin(); return nil },
		func(error) { a.loginItemOff = want && !on })
}

func sameSettings(x, y core.Settings) bool {
	if !slices.Equal(x.NoTranslate, y.NoTranslate) {
		return false
	}
	x.NoTranslate, y.NoTranslate = nil, nil
	return reflect.DeepEqual(x, y)
}

// syncSettings saves what the controls changed since the last look, and
// then binds them to the App's settings again.
func (p *settingsPage) syncSettings() {
	if !sameSettings(p.st, p.shown) {
		st := p.st
		st.NoTranslate = slices.Clone(st.NoTranslate)
		p.a.changeSettings(st)
	}
	p.st = p.a.settings
	p.st.NoTranslate = slices.Clone(p.st.NoTranslate)
	p.shown = p.st
	p.shown.NoTranslate = slices.Clone(p.st.NoTranslate)
}

// languages are offered by their own names, for the UI, reading and
// no-translation settings alike, in the order of their tags.
var languages = []struct{ tag, name string }{
	{"de", "Deutsch"}, {"en", "English"}, {"es", "Español"}, {"fr", "Français"}, {"it", "Italiano"},
	{"ja", "日本語"}, {"ko", "한국어"}, {"nl", "Nederlands"}, {"pl", "Polski"}, {"pt", "Português"},
	{"ru", "Русский"}, {"tr", "Türkçe"}, {"vi", "Tiếng Việt"}, {"zh-Hans", "简体中文"}, {"zh-Hant", "繁體中文"},
}

func isZhTW(tag string) bool {
	t, _, _ := strings.Cut(strings.ToLower(strings.ReplaceAll(tag, "_", "-")), ".")
	return strings.HasPrefix(t, "zh-") && (t == "zh-tw" || strings.HasSuffix(t, "-tw"))
}

func (p *settingsPage) langLabel(l struct{ tag, name string }) string {
	if l.tag == "zh-Hant" && isZhTW(p.a.sysLang) {
		return "正體中文"
	}
	return l.name
}

func langName(tag string) string {
	if isZhTW(tag) {
		return "正體中文"
	}
	switch t := strings.ToLower(tag); {
	case strings.HasPrefix(t, "de"):
		return "Deutsch"
	case strings.HasPrefix(t, "zh-hant"), strings.HasPrefix(t, "zh-hk"), strings.HasPrefix(t, "zh-mo"):
		return "繁體中文"
	case strings.HasPrefix(t, "zh"):
		return "简体中文"
	case strings.HasPrefix(t, "ja"):
		return "日本語"
	case strings.HasPrefix(t, "ko"):
		return "한국어"
	case strings.HasPrefix(t, "fr"):
		return "Français"
	case strings.HasPrefix(t, "es"):
		return "Español"
	case strings.HasPrefix(t, "pt"):
		return "Português"
	case strings.HasPrefix(t, "it"):
		return "Italiano"
	case strings.HasPrefix(t, "ru"):
		return "Русский"
	case strings.HasPrefix(t, "nl"):
		return "Nederlands"
	case strings.HasPrefix(t, "pl"):
		return "Polski"
	case strings.HasPrefix(t, "tr"):
		return "Türkçe"
	case strings.HasPrefix(t, "vi"):
		return "Tiếng Việt"
	}
	return "English"
}

func sizeOptions(sizes []int, def, cur int) []kit.Option[int] {
	if !slices.Contains(sizes, cur) {
		sizes = append(slices.Clone(sizes), cur)
		slices.Sort(sizes)
	}
	opts := make([]kit.Option[int], len(sizes))
	for i, n := range sizes {
		key := "settings.px"
		if n == def {
			key = "settings.px_default"
		}
		opts[i] = kit.Option[int]{Value: n, Label: i18n.Tf(key, n)}
	}
	return opts
}

func (p *settingsPage) generalView() {
	c := ui.Current()
	live.Prepare(func() { p.syncProxy(); p.syncSettings() }) // what the controls change
	st := &p.st
	sel := func(label, desc string, control func() ui.Element) func() {
		return func() { settingRow(label, desc, control) }
	}
	sw := func(on *bool, label, help string) func() {
		return func() { kit.FieldWith(kit.FieldOpts{Horizontal: true, Switch: live.Sig(on)}, label, help, "", nil) }
	}
	pageHeading(i18n.T("settings.general"), i18n.T("settings.general.sub"))
	settingsSection(i18n.T("settings.appearance"), "",
		func() {
			settingRow(i18n.T("settings.theme"), i18n.T("settings.theme.help"), func() ui.Element {
				return ui.Row().Style(s.Gap(theme.ThemeTileGap)).Children(func() {
					for _, th := range []string{"system", "light", "dark"} {
						p.themeTile(th)
					}
				})
			})
		},
		func() {
			settingRow(i18n.T("settings.dark_theme"), i18n.T("settings.dark_theme.help"), func() ui.Element {
				return ui.Row().Style(s.Gap(theme.ThemeTileGap)).Children(func() {
					for _, name := range core.DarkThemes {
						p.darkTile(name)
					}
				})
			})
		},
		sel(i18n.T("settings.density"), "", func() ui.Element {
			l := i18n.T("settings.density")
			return settingSelect(l, &st.Density, []kit.Option[string]{
				{Value: "standard", Label: i18n.T("settings.density.standard")},
				{Value: "comfortable", Label: i18n.T("settings.density.comfortable")},
			})
		}),
		sel(i18n.T("settings.font_size"), "", func() ui.Element {
			return settingSelect(i18n.T("settings.font_size"), &st.FontSize, sizeOptions([]int{13, 14, 15, 16}, 14, st.FontSize))
		}),
		sel(i18n.T("settings.body_font_size"), i18n.T("settings.body_font_size.help"), func() ui.Element {
			opts := append([]kit.Option[int]{{Value: 0, Label: i18n.T("settings.body_font_size.ui")}}, sizeOptions([]int{16, 18}, 0, cmp.Or(st.BodyFontSize, 16))...)
			return settingSelect(i18n.T("settings.body_font_size"), &st.BodyFontSize, opts)
		}),
		sel(i18n.T("settings.list_order"), i18n.T("settings.list_order.help"), func() ui.Element {
			cur := cmp.Or(st.ListRowOrder, core.ListRowSender)
			return settingPick(i18n.T("settings.list_order"), &cur, []kit.Option[string]{
				{Value: core.ListRowSender, Label: i18n.T("settings.list_order.sender")},
				{Value: core.ListRowSubject, Label: i18n.T("settings.list_order.subject")},
			}, func() { st.ListRowOrder = cur })
		}),
		sel(i18n.T("settings.reader_width"), i18n.T("settings.reader_width.help"), func() ui.Element {
			cur := cmp.Or(st.ReaderWidth, core.ReaderWidthNormal)
			return settingPick(i18n.T("settings.reader_width"), &cur, []kit.Option[string]{
				{Value: core.ReaderWidthNormal, Label: i18n.T("settings.reader_width.normal")},
				{Value: core.ReaderWidthWide, Label: i18n.T("settings.reader_width.wide")},
				{Value: core.ReaderWidthFull, Label: i18n.T("settings.reader_width.full")},
			}, func() { st.ReaderWidth = cur })
		}))
	settingsSection(i18n.T("settings.language"), "",
		sel(i18n.T("settings.ui_language"), "", func() ui.Element {
			opts := []kit.Option[string]{
				{Value: "", Label: i18n.Tf("settings.ui_language.system", langName(cmp.Or(p.a.sysLang, i18n.Language())))},
			}
			for _, l := range languages {
				opts = append(opts, kit.Option[string]{Value: l.tag, Label: p.langLabel(l)})
			}
			return settingSelect(i18n.T("settings.ui_language"), &st.UILanguage, opts)
		}))
	loginHelp := func(key string, wants bool) string { // the system's login item turned off says so where it is asked for
		if wants && p.a.loginItemOff {
			return i18n.T("settings.login_item_off")
		}
		return i18n.T(key)
	}
	startup := []func(){
		sw(&st.LaunchAtLogin, i18n.T("settings.launch_at_login"), loginHelp("settings.launch_at_login.help", st.LaunchAtLogin)),
	}
	if st.LaunchAtLogin && menuBarHolds(*st) { // the tray icon opens the window it keeps closed
		startup = append(startup, sw(&st.StartHidden, i18n.T("settings.start_hidden"), i18n.T("settings.start_hidden.help")))
	}
	startup = append(startup,
		sel(i18n.T("settings.background_receive"), loginHelp("settings.background_receive.help", st.BackgroundReceive == core.BackgroundReceiveAlways), func() ui.Element {
			cur := cmp.Or(st.BackgroundReceive, core.BackgroundReceiveUntilQuit)
			return settingPick(i18n.T("settings.background_receive"), &cur, []kit.Option[string]{
				{Value: core.BackgroundReceiveStopOnClose, Label: i18n.T("settings.background_receive.stop_on_close")},
				{Value: core.BackgroundReceiveUntilQuit, Label: i18n.T("settings.background_receive.until_quit")},
				{Value: core.BackgroundReceiveAlways, Label: i18n.T("settings.background_receive.always")},
			}, func() { st.BackgroundReceive = cur })
		}),
		sel(i18n.T("settings.background_sync"), i18n.T("settings.background_sync.help"), func() ui.Element {
			cur := cmp.Or(st.BackgroundSync, core.BackgroundSyncInbox)
			return settingPick(i18n.T("settings.background_sync"), &cur, []kit.Option[string]{
				{Value: core.BackgroundSyncInbox, Label: i18n.T("settings.background_sync.inbox")},
				{Value: core.BackgroundSyncAll, Label: i18n.T("settings.background_sync.all")},
			}, func() { st.BackgroundSync = cur })
		}),
		sw(&st.UnreadOnAppIcon, i18n.T("settings.unread_on_app_icon"), unreadOnAppIconHelp(st.ShowTrayIcon)),
		sw(&st.ShowTrayIcon, i18n.T("settings.show_tray_icon"), i18n.T("settings.show_tray_icon.help")),
	)
	if st.ShowTrayIcon && goos == "linux" {
		startup = append(startup, sel(i18n.T("settings.tray_appearance"), "", func() ui.Element {
			return settingSelect(i18n.T("settings.tray_appearance"), &st.TrayIconAppearance, []kit.Option[string]{
				{Value: "", Label: i18n.T("settings.remote_images.auto")},
				{Value: "light", Label: i18n.T("settings.theme.light")},
				{Value: "dark", Label: i18n.T("settings.theme.dark")},
				{Value: "color", Label: i18n.T("settings.tray_color")},
			})
		}))
	}
	if st.ShowTrayIcon {
		startup = append(startup, sw(&st.UnreadInMenuBar, i18n.T("settings.unread_in_menu_bar"), ""))
	}
	if menuBarHolds(*st) { // the tray icon is the way back, and the backend must go on
		startup = append(startup, sw(&st.QuitToMenuBar, i18n.T("settings.quit_to_menu_bar"), i18n.T("settings.quit_to_menu_bar.help")))
	}
	settingsSection(i18n.T("settings.startup"), "", startup...)
	settingsSection(i18n.T("settings.notifications"), "",
		sw(&st.NotifyNewMail, i18n.T("settings.notify_new_mail"), ""),
		sw(&st.NotifyPreview, i18n.T("settings.notify_preview"), i18n.T("settings.notify_preview.help")))
	settingsSection(i18n.T("settings.mail"), "",
		sw(&st.ThreadView, i18n.T("settings.thread_view"), i18n.T("settings.thread_view.help")),
		sw(&st.ThreadCollapse, i18n.T("settings.thread_collapse"), i18n.T("settings.thread_collapse.help")),
		sw(&st.CollapseQuotes, i18n.T("settings.collapse_quotes"), i18n.T("settings.collapse_quotes.help")),
		func() {
			if !st.ThreadCollapse {
				return
			}
			t, th := theme.Of(), ui.Untrack(c.Theme)
			settingRow(i18n.T("settings.thread_collapse_threshold"), i18n.T("settings.thread_collapse_threshold.help"), func() ui.Element {
				n := float64(st.ThreadCollapseThreshold)
				var slider ui.Element
				ui.Row().Style(s.Width(theme.SettingsControlWidth), s.Gap(th.Space(3)), s.Align(s.Center)).Children(func() {
					slider = ui.Slider(live.SigTyped(&n), core.MinThreadCollapse, core.MaxThreadCollapse).Step(1).Style(s.Grow(1), s.Shrink(1)).Label(i18n.T("settings.thread_collapse_threshold"))
					kit.KeepFocus(slider, "thread collapse threshold") // its saves make the page anew
					slider.OnChange(func() {
						live.Sync()
						defer live.Typed() // the page stays, and the slider its focus for the next key
						st.ThreadCollapseThreshold = int(math.Round(n))
					})
					kit.Text(live.F(func() string { return strconv.Itoa(st.ThreadCollapseThreshold) }), t.Text.Xs).Style(s.Width(th.Space(10))).Style(s.TextAlign(s.End)).Style(s.TextColor(t.Muted))
				})
				return slider
			})
		})
	p.proxySection()
}

// labsView is 实验室: the features still on trial, each a switch.
func (p *settingsPage) labsView() {
	live.Prepare(p.syncSettings) // what the controls change
	st := &p.st
	pageHeading(i18n.T("settings.labs"), i18n.T("settings.labs.sub"))
	settingsCard(func() {
		kit.FieldWith(kit.FieldOpts{Horizontal: true, Switch: live.Sig(&st.ExperimentalJMAP)}, i18n.T("settings.experimental_jmap"), i18n.T("settings.experimental_jmap.help"), "", nil)
		kit.FieldWith(kit.FieldOpts{Horizontal: true, Switch: live.Sig(&st.ExperimentalEWS)}, i18n.T("settings.experimental_ews"), i18n.T("settings.experimental_ews.help"), "", nil)
		kit.FieldWith(kit.FieldOpts{Horizontal: true, Switch: live.Sig(&st.ExperimentalPOP3)}, i18n.T("settings.experimental_pop3"), i18n.T("settings.experimental_pop3.help"), "", nil)
		kit.FieldWith(kit.FieldOpts{Horizontal: true, Switch: live.Sig(&st.ExperimentalGmailAPI)}, i18n.T("settings.experimental_gmailapi"), i18n.T("settings.experimental_gmailapi.help"), "", nil)
	})
}

// proxyDraft is 网络代理 as shown: the custom address saves once it is
// usable, so 自定义 waits for one, and it outlasts other modes.
type proxyDraft struct {
	mode, addr         string // addr is scheme://host:port
	bypass             string // 不使用代理的主机, comma-separated
	addrErr, bypassErr string // why the fields can't be saved yet
	from               string // the settings the draft last matched (proxyKey)
	pass, sent         string // the password typed, never the stored one; and what of it went to the settings
}

func (p *settingsPage) proxySection() {
	c := ui.Current()
	st, d := &p.st, &p.proxy
	source := "" // where 跟随系统 finds the proxy
	if d.mode == core.ProxySystem {
		source = i18n.T("settings.proxy.system.settings")
		if sysproxy.FromEnvironment() {
			source = i18n.T("settings.proxy.system.env")
		}
	}
	input := func(label, help string, errText *string, v *string, opts kit.InputOpts) func() {
		return func() {
			kit.LabelledRow(label, help, live.F(func() string { return *errText }), func() ui.Element {
				return kit.Input(live.Sig(v), opts).Style(s.Width(theme.SettingsControlWidth)).Label(label)
			})
		}
	}
	rows := []func(){func() {
		settingRow(i18n.T("settings.proxy.mode"), source, func() ui.Element {
			return settingSelect(i18n.T("settings.proxy.mode"), &d.mode, []kit.Option[string]{
				{Value: core.ProxySystem, Label: i18n.T("settings.proxy.system")},
				{Value: core.ProxyCustom, Label: i18n.T("settings.proxy.custom")},
				{Value: core.ProxyOff, Label: i18n.T("settings.proxy.off")},
			})
		})
	}}
	if d.mode == core.ProxyCustom {
		rows = append(rows,
			input(i18n.T("settings.proxy.url"), i18n.T("settings.proxy.url.help"), &d.addrErr, &d.addr,
				kit.InputOpts{InvalidIf: live.F(func() bool { return d.addrErr != "" }), Placeholder: "socks5://127.0.0.1:1080"}),
			input(i18n.T("settings.proxy.bypass"), "", &d.bypassErr, &d.bypass,
				kit.InputOpts{InvalidIf: live.F(func() bool { return d.bypassErr != "" }), Placeholder: "localhost, 127.0.0.1, *.corp.example"}),
			input(i18n.T("settings.proxy.user"), "", new(string), &st.ProxyUser, kit.InputOpts{Placeholder: i18n.T("settings.proxy.optional")}),
			func() {
				ph := i18n.T("settings.proxy.optional")
				if st.ProxyPasswordSet {
					ph = i18n.T("settings.proxy.password.kept")
				}
				settingRow(i18n.T("settings.proxy.password"), "", func() ui.Element {
					var field ui.Element
					ui.Row().Style(s.Gap(ui.Untrack(c.Theme).Space(3)), s.Align(s.Center)).Children(func() {
						field = kit.Input(live.Sig(&d.pass), kit.InputOpts{Password: true, Placeholder: ph}).Style(s.Width(theme.SettingsControlWidth)).Label(i18n.T("settings.proxy.password"))
						if st.ProxyPasswordSet && d.pass == "" { // a saved one shows only as the placeholder, so erasing can't reach it
							rowButton(i18n.T("settings.proxy.password.clear"), kit.Outline, false).OnClick(func() { defer live.Bump(); st.ProxyPasswordSet = false })
						}
					})
					return field
				})
			})
	}
	settingsSection(i18n.T("settings.proxy"), i18n.T("settings.proxy.foot"), rows...)
}

// syncProxy follows the settings with the draft where they changed, and
// puts in them what the controls changed, once it can be saved.
func (p *settingsPage) syncProxy() {
	st, d := &p.st, &p.proxy
	if key := proxyKey(st); key != d.from {
		d.from, d.mode, d.addr = key, cmp.Or(st.ProxyMode, core.ProxySystem), st.ProxyURL
		d.bypass = strings.Join(st.ProxyBypass, ", ")
	}
	// a typed password saves; erasing it removes the stored one
	if d.pass != d.sent {
		st.ProxyPassword, st.ProxyPasswordSet, d.sent = d.pass, d.pass != "", d.pass
	}
	d.addrErr, d.bypassErr = "", ""
	bypass := strings.FieldsFunc(d.bypass, func(r rune) bool { return r == ',' || unicode.IsSpace(r) })
	if len(bypass) == 0 {
		bypass = nil // as an empty list loads
	}
	addr := strings.TrimSuffix(strings.TrimSpace(d.addr), "/")
	u, err := core.ParseProxyURL(addr)
	switch {
	case d.mode != core.ProxyCustom:
		if d.mode != cmp.Or(st.ProxyMode, core.ProxySystem) {
			st.ProxyMode = d.mode
		}
	case addr == "": // nothing to save yet; the help says what goes here
	case err != nil:
		d.addrErr = i18n.T("settings.proxy.url.invalid")
	case len(bypass) > core.MaxProxyBypass:
		d.bypassErr = i18n.Tf("settings.proxy.bypass.too_many", core.MaxProxyBypass)
	default:
		st.ProxyMode, st.ProxyURL, st.ProxyBypass = core.ProxyCustom, u.String(), bypass
	}
	d.from = proxyKey(st)
}

// proxyKey is what of st proxyDraft follows (proxyDraft.from).
func proxyKey(st *core.Settings) string {
	return st.ProxyMode + " " + st.ProxyURL + " " + strings.Join(st.ProxyBypass, ",")
}

// aiFeaturesView is the AI 功能 page: the reader's AI features, and
// the languages and translation they use.
func (p *settingsPage) aiFeaturesView() {
	c := ui.Current()
	live.Prepare(p.syncSettings) // what the controls change
	st := &p.st
	sel := func(label, desc string, control func() ui.Element) func() {
		return func() { settingRow(label, desc, control) }
	}
	sw := func(on *bool, label, help string) func() {
		return func() { kit.FieldWith(kit.FieldOpts{Horizontal: true, Switch: live.Sig(on)}, label, help, "", nil) }
	}
	settingsSection("", "",
		func() { p.summaryLevel(st) },
		sw(&st.QuickReplies, i18n.T("settings.quick_replies"), i18n.T("settings.quick_replies.help")),
		sw(&st.RuleAI, i18n.T("settings.rule_ai"), i18n.T("settings.rule_ai.help")), func() {
			settingRow(i18n.T("settings.app_deadlines"), i18n.T("settings.app_deadlines.help"), func() ui.Element {
				n := "…"
				if p.appDates >= 0 {
					n = strconv.Itoa(p.appDates)
				}
				ui.Row().Style(s.Gap(ui.Untrack(c.Theme).Space(3)), s.Align(s.Center)).Children(func() {
					ui.Text(n).Style(s.TextColor(theme.Of().Muted))
					rowButton(i18n.T("settings.app_deadlines.remove"), kit.Outline, p.appDates <= 0).OnClick(func() {
						defer live.Bump()
						p.removeAppDates()
					})
				})
				return ui.Element{}
			})
		})
	settingsSection(i18n.T("settings.language"), "",
		sel(i18n.T("settings.reading_language"), i18n.T("settings.reading_language.help"), func() ui.Element {
			opts := []kit.Option[string]{{Value: "", Label: i18n.T("settings.reading_language.ui")}}
			for _, l := range languages {
				opts = append(opts, kit.Option[string]{Value: l.tag, Label: p.langLabel(l)})
			}
			return settingSelect(i18n.T("settings.reading_language"), &st.ReadingLanguage, opts)
		}),
		sel(i18n.T("settings.reply_language"), i18n.T("settings.reply_language.help"), func() ui.Element {
			return settingSelect(i18n.T("settings.reply_language"), &st.ReplyLanguage, []kit.Option[string]{
				{Value: "match", Label: i18n.T("settings.reply_language.match")},
				{Value: "reading", Label: i18n.T("settings.reply_language.reading")},
			})
		}),
		sel(i18n.T("settings.translator"), i18n.T("settings.translator.help"), func() ui.Element {
			return settingSelect(i18n.T("settings.translator"), &st.Translator, p.translatorOptions(st.Translator))
		}),
		func() {
			settingRow(i18n.T("settings.no_translate"), i18n.T("settings.no_translate.help"), func() ui.Element { return p.noTranslate() })
		})
}

// summaryLevels are 邮件总结's levels: 收到就总结 only while core.SummaryOnArrival offers it.
func summaryLevels() []kit.Option[string] {
	opts := []kit.Option[string]{{Value: core.SummaryOff, Label: i18n.T("settings.summary.off")}, {Value: core.SummaryOpen, Label: i18n.T("settings.summary.open")}}
	if core.SummaryOnArrival {
		opts = append(opts, kit.Option[string]{Value: core.SummaryArrive, Label: i18n.T("settings.summary.arrive")})
	}
	return opts
}

// summaryLevel is 邮件总结's row, its levels in segments, and, under 收到就
// 总结, its pause for a new model service and its run over the last 30
// days' mail.
func (p *settingsPage) summaryLevel(st *core.Settings) {
	a := p.a
	var desc string
	switch st.SummaryMode {
	case core.SummaryArrive:
		desc = i18n.Tf("settings.summary.arrive.help", a.arrival.Current)
	case core.SummaryOff:
		desc = i18n.T("settings.summary.off.help")
	default:
		desc = i18n.T("settings.summary.open.help")
	}
	if st.SummaryMode != core.SummaryArrive && a.arrival.Service != "" { // chosen before: what it found stays
		desc = i18n.Tf("settings.summary.help_stopped", desc, i18n.T("settings.summary.arrive.stopped"))
	}
	settingRow(i18n.T("settings.summary"), desc, func() ui.Element {
		levels := summaryLevels()
		var labels []string
		for _, o := range levels {
			labels = append(labels, o.Label)
		}
		sel := max(0, slices.IndexFunc(levels, func(o kit.Option[string]) bool { return o.Value == st.SummaryMode }))
		return kit.Tabs(live.SigChoice(&sel), kit.TabsOpts{}, kit.TabLabels(labels...)).Label(i18n.T("settings.summary")).OnChange(func() {
			live.Sync()
			defer live.Bump()
			if v := levels[sel].Value; v == core.SummaryArrive && st.SummaryMode != core.SummaryArrive {
				p.arriveAsk = true // mail leaves unattended from now on: the user agrees to where first (ADR 0003)
			} else {
				st.SummaryMode = v
			}
		})
	})
	kit.Dialog(live.Sig(&p.arriveAsk), i18n.T("settings.summary.arrive.title"),
		kit.DialogOpts{Size: kit.DialogSm, Desc: i18n.Tf("settings.summary.arrive.help", a.arrival.Current), Close: i18n.T("common.close")}, nil, func() {
			kit.Button(i18n.T("common.cancel"), kit.ButtonOpts{Variant: kit.Outline}).OnClick(func() { defer live.Bump(); p.arriveAsk = false })
			kit.Button(i18n.T("settings.summary.arrive.confirm"), kit.ButtonOpts{Disabled: a.arrival.Current == ""}).OnClick(func() {
				defer live.Bump()
				p.arriveAsk = false
				st.SummaryMode = core.SummaryArrive
			})
		})
	if st.SummaryMode != core.SummaryArrive {
		return
	}
	if a.arrival.Paused {
		settingRow(i18n.Tf("settings.summary.paused", a.arrival.Current), "", func() ui.Element {
			rowButton(i18n.T("settings.summary.paused.go"), kit.Outline, false).OnClick(func() {
				defer live.Bump()
				a.do(a.svc.ConfirmSummaryService, func(err error) {
					if err != nil {
						a.toastErr(err)
					}
					a.refreshTasks()
				})
			})
			return ui.Element{}
		})
	}
	settingRow(i18n.T("settings.summary.backfill"), i18n.T("settings.summary.backfill.help"), func() ui.Element {
		rowButton(i18n.T("settings.summary.backfill.go"), kit.Outline, false).OnClick(func() {
			defer live.Bump()
			var n int
			a.query(func(ctx context.Context) (err error) { n, err = a.svc.CountUnrepliedToSummarize(ctx); return err }, func(err error) {
				switch {
				case err != nil:
					a.toastErr(err)
				case n == 0:
					a.toast(i18n.T("settings.summary.backfill.none"))
				default:
					p.backfillN, p.backfillAsk = n, true
				}
			})
		})
		return ui.Element{}
	})
	kit.Dialog(live.Sig(&p.backfillAsk), i18n.T("settings.summary.backfill.title"),
		kit.DialogOpts{Size: kit.DialogSm, Desc: i18n.Tf("settings.summary.backfill.ask", p.backfillN, a.arrival.Current), Close: i18n.T("common.close")}, nil, func() {
			kit.Button(i18n.T("common.cancel"), kit.ButtonOpts{Variant: kit.Outline}).OnClick(func() { defer live.Bump(); p.backfillAsk = false })
			kit.Button(i18n.T("settings.summary.backfill.start"), kit.ButtonOpts{}).OnClick(func() {
				defer live.Bump()
				p.backfillAsk = false
				a.do(func(ctx context.Context) error { _, err := a.svc.SummarizeUnreplied(ctx); return err }, func(err error) {
					if err != nil {
						a.toastErr(err)
					}
				})
			})
		})
}

// readAppDates reads how many reply dates other apps and Wit set, for AI 功能.
func (p *settingsPage) readAppDates() {
	a := p.a
	var n int
	a.query(func(ctx context.Context) (err error) { n, err = a.svc.CountAppAndWitDeadlines(ctx); return err }, func(err error) {
		if err == nil {
			p.appDates = n
		}
	})
}

// removeAppDates is 全部去掉: every reply date other apps and Wit set goes,
// in effect or not, with a toast to put them back that counts as the row did.
func (p *settingsPage) removeAppDates() {
	a, shown := p.a, p.appDates
	var removed []core.RemovedDeadline
	a.do(func(ctx context.Context) (err error) { removed, err = a.svc.RemoveAppAndWitDeadlines(ctx); return err }, func(err error) {
		a.mailWritten() // the views that wait on reply dates count again
		p.readAppDates()
		if err != nil {
			a.toastErr(err)
			return
		}
		if len(removed) == 0 {
			return
		}
		now := a.clock.Now()
		a.addToast(ui.Toast{ID: fmt.Sprintf("app-dates-%d", now.UnixNano()), Title: i18n.Tf("settings.app_deadlines.removed", shown),
			Action: i18n.T("compose.undo"), Timeout: viewUndoWindow, OnAction: func() {
				defer live.Bump()
				a.do(func(ctx context.Context) error { return a.svc.UndoRemoveAppAndWitDeadlines(ctx, removed) }, func(err error) {
					a.mailWritten()
					if err != nil {
						a.toastErr(err)
					}
					p.readAppDates()
				})
			}}, now.Add(viewUndoWindow))
	})
}

// themeTile is a small picture of the window in a theme: rail, sidebar and
// content; "system" is the light window on its left half and the dark one,
// in the chosen dark palette, on its right. Its name sits under it, in the
// foreground once chosen.
func (p *settingsPage) themeTile(th string) {
	light, dark := theme.Light(), theme.DarkOf(p.st.DarkTheme)
	if th == "dark" {
		light = dark
	}
	p.tile(i18n.T("settings.theme."+th), p.st.Theme == th, light, dark, th == "system", func() { p.st.Theme = th })
}

// darkTile is a themeTile of one of the dark palettes (core.DarkThemes), drawn
// in its own colors whatever the appearance is.
func (p *settingsPage) darkTile(name string) {
	dark := theme.DarkOf(name)
	p.tile(i18n.T("settings.dark_theme."+name), theme.DarkOf(p.st.DarkTheme).Variant == name, dark, dark, false, func() { p.st.DarkTheme = name })
}

// tile is a picture with its name under it: the muted name, the foreground
// once on. pick is its click.
func (p *settingsPage) tile(label string, on bool, light, dark theme.Tokens, split bool, pick func()) {
	c := ui.Current()
	t := theme.Of()
	color := t.Muted
	if on {
		color = t.Foreground
	}
	ui.Column().Style(s.Align(s.Center), s.Gap(ui.Untrack(c.Theme).Space(1.5))).Children(func() {
		p.tilePicture(label, on, light, dark, split, pick)
		kit.Text(label, t.Text.Xs).Style(s.TextColor(color))
	})
}

// tilePicture draws the window in light, or with split in light on its left
// half and in dark on its right, each part cut where the middle crosses it.
func (p *settingsPage) tilePicture(label string, on bool, light, dark theme.Tokens, split bool, pick func()) {
	t := theme.Of()
	// fill paints a part spanning x0 to x0+w of the picture.
	fill := func(e ui.Element, x0, w float32, l, d s.Color) ui.Element {
		f := (theme.ThemeTileWidth/2 - x0) / w
		switch {
		case !split || f >= 1:
			return e.Style(s.Background(l))
		case f <= 0:
			return e.Style(s.Background(d))
		}
		return e.Style(ui.GradientFill(ui.LinearGradient{From: l, To: d, Angle: 90, Start: f, End: f}))
	}
	b := kit.Pressable(kit.PressableOpts{Bare: true, OnClick: func() { defer live.Bump(); pick() }}).Label(label).Role(ui.RoleRadio).Checked(on).
		Style(s.Width(theme.ThemeTileWidth), s.Height(theme.ThemeTileHeight)).Style(s.Radius(t.Radius.Md)).Style(s.Overflow(s.Clip)).Style(s.BorderWidth(theme.Stroke), s.BorderColor(t.Border))
	fill(b, 0, theme.ThemeTileWidth, light.Window, dark.Window)
	if on {
		b.Style(s.BorderWidth(theme.SelectedBorder), s.BorderColor(t.Primary))
	}
	const content = theme.TileRail + theme.TileSide                  // the content's left edge
	const inner = theme.ThemeTileWidth - content - 2*theme.TileInset // its lines' full width
	b.Style(s.Align(s.Stretch)).Children(func() {
		ui.Box().Style(s.Width(theme.TileRail), s.NoShrink(true))
		fill(ui.Box().Style(s.Width(theme.TileSide), s.NoShrink(true), s.Margin(theme.TileInset, 0, 0, 0), s.Radius(t.Radius.Md, 0, 0, 0)), theme.TileRail, theme.TileSide, light.Sidebar, dark.Sidebar)
		col := ui.Column().Style(s.Grow(1), s.Margin(theme.TileInset, 0, 0, 0), s.Padding(theme.TileInset), s.Gap(theme.TileGap))
		fill(col, content, theme.ThemeTileWidth-content, light.Background, dark.Background).Children(func() {
			for _, pct := range []float32{70, 45} {
				fill(ui.Box().Style(s.Height(theme.TileLine), s.Width(s.Percent(pct)), s.Radius(t.Radius.Xs)), content+theme.TileInset, inner*pct/100, light.Border, dark.Border)
			}
		})
	})
}

// noTranslate picks the languages that need no translation; it returns the
// select button.
func (p *settingsPage) noTranslate() ui.Element {
	c := ui.Current()
	th := ui.Untrack(c.Theme)
	var names []string
	for _, l := range languages {
		if slices.Contains(p.st.NoTranslate, l.tag) {
			names = append(names, p.langLabel(l))
		}
	}
	label := strings.Join(names, i18n.T("mail.list_sep"))
	if label == "" {
		label = i18n.T("settings.no_translate.none")
	}
	anchor := kit.SelectButton(label, kit.SelectOpts{Flat: true, MinWidth: theme.SettingsControlWidth, MaxWidth: theme.SettingsSelectMax}).
		Label(i18n.T("settings.no_translate")).OnClick(func() { defer live.Bump(); p.noTrans = !p.noTrans })
	kit.Popover(anchor, live.Sig(&p.noTrans), func() {
		ui.Column().Style(s.Gap(th.Space(2))).Children(func() {
			for _, l := range languages {
				on := slices.Contains(p.st.NoTranslate, l.tag)
				kit.Checkbox(live.Sig(&on), p.langLabel(l)).OnChange(func() {
					live.Sync()
					defer live.Bump()
					if i := slices.Index(p.st.NoTranslate, l.tag); i >= 0 {
						p.st.NoTranslate = slices.Delete(p.st.NoTranslate, i, i+1)
					} else {
						p.st.NoTranslate = append(p.st.NoTranslate, l.tag)
					}
				})
			}
		})
	})
	return anchor
}

// translatorOptions are the 翻译方式 choices: the model, then each plugin
// that can translate (marked when off), and the chosen one if it is gone.
func (p *settingsPage) translatorOptions(cur string) []kit.Option[string] {
	opts := []kit.Option[string]{{Value: "", Label: i18n.T("settings.translator.model")}}
	found := cur == ""
	for _, tr := range p.translators {
		if tr.ID == "" {
			continue
		}
		label := tr.Name
		if tr.Builtin {
			label = tr.Title.For(i18n.Language())
		}
		for _, en := range p.ext.reg.Entries {
			if en.Name == tr.Name {
				label = entryTitle(en)
				break
			}
		}
		if !tr.Running {
			label = i18n.Tf("settings.translator.off", label)
		}
		opts = append(opts, kit.Option[string]{Value: tr.ID, Label: label})
		found = found || tr.ID == cur
	}
	if !found {
		opts = append(opts, kit.Option[string]{Value: cur, Label: i18n.Tf("settings.translator.gone", strings.TrimPrefix(cur, "plugin/"))})
	}
	return opts
}
