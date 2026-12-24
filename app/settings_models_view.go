package app

import (
	"cmp"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/ai"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// empty is whether there is nothing to list: no service, and no plugin
// with models (a plugin's are enough).
func (m *modelsView) empty() bool {
	return m.loaded && len(m.services) == 0 && !slices.ContainsFunc(m.plugins, func(p core.PluginModels) bool { return len(p.Models) > 0 })
}

// view is the 模型 page, under its heading (modelsPage).
func (m *modelsView) view() {
	if m.empty() {
		emptyCard(kit.EmptyOpts{Icon: "cpu", Title: i18n.T("settings.models.empty.title"), Desc: i18n.T("settings.models.empty.desc"), Actions: func() {
			kit.EmptyAction(i18n.T("settings.models.add"), kit.ButtonOpts{Icon: "plus"}).OnClick(live.H(m.add))
			kit.EmptyAction(i18n.T("settings.models.local"), kit.ButtonOpts{Variant: kit.Outline}).OnClick(live.H(m.addLocal))
		}})
	}
	if st := m.a.settings; len(m.services) > 0 || len(m.plugins) > 0 || isPluginRef(st.DefaultModel) || isPluginRef(st.SmallModel) || isPluginRef(st.JudgeService) {
		u := deriveUsage(m.a.settings, m.services, m.plugins, m.pluginStatus)
		m.usage(u)
		m.list()
	}
	m.localSection()
}

// close drops the form with its dialog: its pending results are ignored.
func (m *modelsView) close() {
	m.cancelForm()
	m.open, m.form = false, nil
}

// svcMark is a service's avatar: its provider's glyph, else the favicon of
// the site it talks to, else its initial, as a sender's in mail; a gateway on
// this Mac without a favicon is a router, as the design's 本地网关.
func (m *modelsView) svcMark(s core.ModelService) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	glyph := icons.BrandIcon(s.Provider)
	if glyph == nil {
		m.loadAvatar(s)
		if u, err := url.Parse(s.BaseURL); m.avatars[s.BaseURL] == nil && err == nil && (u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback()) {
			glyph = icons.Get("router")
		}
	}
	if glyph != nil {
		kit.Tile(th.Space(8), th.Space(8), kit.ToneTint).Label(s.Name).Children(func() {
			ui.Icon(glyph).Style(style.Width(theme.Icon), style.Height(theme.Icon)).Style(style.TextColor(t.Foreground))
		})
		return
	}
	kit.AvatarImage(s.Name, m.avatars[s.BaseURL])
}

// svcLine is a service's second line: where it talks to and what it does.
func svcLine(s core.ModelService) string {
	parts := []string{svcSubtitle(s)}
	if u, err := url.Parse(s.BaseURL); err == nil && u.Host != "" && core.ModelProviderLogin(s.Provider) != "oauth" {
		parts[0] = u.Host
	}
	if s.Kind != "" && len(s.Models) > 0 {
		parts = append(parts, i18n.Plural("settings.models.gen", len(s.Models)))
	}
	if s.JudgeFormat != "" && s.JudgeModel != "" {
		parts = append(parts, i18n.Tf("settings.models.judge_chip", s.JudgeModel))
	}
	return strings.Join(parts, " · ")
}

// list is the services, one card row each: its mark, name and line, how its
// last test went, and a chevron to its form.
func (m *modelsView) list() {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	var rows []func()
	for _, s := range m.services {
		rows = append(rows, func() {
			edit := func() { m.openEdit(s) }
			if s.ManagedBy != "" { // its gateway's file is where it changes (ADR 0041)
				edit = nil
			}
			listRow(0, false, edit, func() {
				m.svcMark(s)
				ui.Column().Style(style.Grow(1), style.Shrink(1), style.Gap(th.Space(1))).Children(func() {
					ui.Row().Style(style.Gap(th.Space(2)), style.Align(style.Center)).Children(func() {
						ui.Text(s.Name).Style(style.SingleLine(true), style.Shrink(1))
						if s.ManagedBy != "" {
							kit.BadgeWith(i18n.Tf("settings.managed_by", s.ManagedBy), kit.BadgeOpts{Tone: kit.BadgeSurface, Muted: true}).Style(style.NoShrink(true))
						}
					})
					kit.Text(svcLine(s), t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.SingleLine(true))
				})
				l, label := svcLook(s)
				statusLine(line{label, l})
				if edit != nil {
					ui.Icon(icons.Get("chevron-right")).Style(style.Width(theme.Icon), style.Height(theme.Icon)).Style(style.TextColor(t.Muted), style.NoShrink(true))
				} else {
					ui.Box().Style(style.Width(theme.Icon), style.Height(theme.Icon)).Style(style.NoShrink(true))
				}
			}).Style(style.Align(style.Center), style.Padding(th.Space(2), th.Space(4))).ContextMenu(func(menu *ui.Menu) {
				menu.Item(i18n.T("settings.models.test")).OnClick(func() {
					defer live.Bump()
					m.testRow(s)
				})
			})
		})
	}
	if i := slices.IndexFunc(m.plugins, func(p core.PluginModels) bool { return p.Plugin == core.AppleIntelligencePlugin }); i >= 0 {
		p := m.plugins[i]
		rows = append(rows, func() {
			// The system runs it, with nothing to edit: no chevron, just its menu's test.
			iconRowGap(1, func() {
				ui.Icon(icons.BrandIcon("apple")).Style(style.Width(theme.Icon), style.Height(theme.Icon)).Style(style.TextColor(t.Foreground))
			}, "Apple Intelligence", strings.Join([]string{i18n.T("settings.models.apple_intelligence.sub"), i18n.T("settings.models.cap.gen"), i18n.T("settings.models.cap.judge")}, " · "), func() {
				statusLine(pluginLook(p, m.pluginStatus))
				ui.Box().Style(style.Width(theme.Icon), style.Height(theme.Icon)).Style(style.NoShrink(true))
			}).ContextMenu(func(menu *ui.Menu) {
				menu.Item(i18n.T("settings.models.test")).OnClick(func() {
					defer live.Bump()
					m.testPluginRow(p)
				})
			})
		})
	}
	settingsSection(i18n.T("settings.models.services"), "", rows...)
}

// statusLine is a dot and a text in the look's colors.
func statusLine(l line) ui.Element {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	dot, fg := l.look.status(t)
	return ui.Row().Style(style.Gap(th.Space(1.5)), style.Align(style.Center), style.NoShrink(true)).Children(func() {
		kit.StatusDot(dot)
		kit.Text(l.text, t.Text.Xs).Style(style.TextColor(fg))
	})
}

// usage is the 用途 card: the generate, small-task and judge defaults with
// their last tests, an alert when the generator is broken, and a hint when
// generation answers the judge.
func (m *modelsView) usage(u usage) {
	c := ui.Current()
	a := m.a
	t, th := theme.Of(), ui.Untrack(c.Theme)
	defer func() {
		m.defModel, m.smallModel, m.judge = a.settings.DefaultModel, a.settings.SmallModel, a.settings.JudgeService
	}() // what the next frame shows
	sel := func(label string, v *string, opts []kit.Option[string], set func(*core.Settings, string), managed bool) {
		s := kit.SelectWith(kit.SelectOpts{Flat: true}, live.SigChoice(v), opts).Style(style.Width(theme.SettingsControlWidth)).Label(label).Disabled(u.disabled || managed)
		s.OnChange(func() {
			live.Sync()
			defer live.Bump()
			val := *v
			m.setModel(func(st *core.Settings) { set(st, val) })
		})
	}
	gen, small, judge := i18n.T("settings.models.use.gen"), i18n.T("settings.models.use.small"), i18n.T("settings.models.use.judge")
	ui.Column().Style(style.Gap(theme.SectionGap)).Children(func() {
		sectionTitle(i18n.T("settings.models.usage"))
		if u.alert != "" {
			svc := *u.genSvc
			kit.Alert(kit.ToneDanger, u.alert, func() {
				kit.Button(i18n.T("settings.models.use.fix"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm, Tone: kit.ToneDanger}).Style(style.NoShrink(true)).OnClick(func() { defer live.Bump(); m.openEdit(svc) })
			})
		}
		settingsCard(
			func() {
				desc, by := strings.TrimRight(i18n.T("settings.models.use.gen.desc"), "。."), a.settings.DefaultModelBy
				if by != "" { // its file chooses the default: changed there (ADR 0041)
					desc += " · " + i18n.Tf("settings.managed_by", by)
				}
				usageRow(gen, desc, &u.gen, func() {
					sel(gen, &m.defModel, u.genOpts, func(st *core.Settings, v string) { st.DefaultModel = v }, by != "")
				})
			},
			func() {
				usageRow(small, i18n.T("settings.models.use.small.desc"), &u.small, func() {
					sel(small, &m.smallModel, u.smallOpts, func(st *core.Settings, v string) { st.SmallModel = v }, false)
				})
			},
			func() {
				usageRow(judge, strings.TrimRight(i18n.T("settings.models.use.judge.desc"), "。."), &u.judge, func() {
					sel(judge, &m.judge, u.judgeOpts, func(st *core.Settings, v string) { st.JudgeService = v }, false)
				})
			},
			func() {
				help := i18n.T("settings.models.threshold.help")
				if u.judgeSvc == nil && !u.pluginJudge {
					help += " " + i18n.T("settings.models.threshold.binary")
				}
				settingRow(i18n.T("settings.models.threshold"), help, func() ui.Element {
					threshold := a.settings.JudgeThreshold
					var slider ui.Element
					ui.Row().Style(style.Width(theme.SettingsControlWidth), style.Gap(th.Space(3)), style.Align(style.Center)).Children(func() {
						slider = ui.Slider(live.SigTyped(&threshold), core.MinJudgeThreshold, core.MaxJudgeThreshold).Step(0.01).Style(style.Grow(1), style.Shrink(1)).Label(i18n.T("settings.models.threshold"))
						kit.KeepFocus(slider, "judge threshold") // its saves make the page anew
						slider.OnChange(func() {
							live.Sync()
							defer live.Typed() // the page stays, and the slider its focus for the next key
							m.setModel(func(st *core.Settings) { st.JudgeThreshold = threshold })
						})
						kit.Text(live.F(func() string { return fmt.Sprintf("%.0f%%", threshold*100) }), t.Text.Xs).Style(style.Width(th.Space(10))).Style(style.TextAlign(style.End)).Style(style.TextColor(t.Muted))
					})
					return slider
				})
			})
	})
	if u.suggest {
		ui.Row().Style(style.Wrap(true), style.Align(style.Center)).Children(func() {
			kit.Text(i18n.T("settings.models.use.suggest"), t.Text.Xs).Style(style.TextColor(t.Muted))
			kit.Button(i18n.T("settings.models.add"), kit.ButtonOpts{Variant: kit.Link, Size: kit.SizeXs}).OnClick(live.H(m.add))
		})
	}
}

// usageRow is a row of the 用途 card: label, description and, when its last
// test found something, a status line on the left, the select on the right.
func usageRow(label, desc string, l *line, control func()) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	ui.Row().Style(style.Width(style.Fill), style.Gap(th.Space(6)), style.Padding(th.Space(2), th.Space(4)), style.Align(style.Center)).Children(func() {
		ui.Column().Style(style.Grow(1), style.Shrink(1), style.Gap(th.Space(0.5))).Children(func() {
			kit.Text(label, t.Text.Sm)
			kit.Text(desc, t.Text.Xs).Style(style.TextColor(t.Muted))
			if l != nil && l.look != lookOK && l.look != lookNone { // a passed test is the services' row to show
				statusLine(*l).Style(style.Margin(th.Space(1), 0, 0, 0))
			}
		})
		control()
	})
}

// Keep the panel outside the page rebuilds: mounting it again replays its entrance.
func (m *modelsView) dialog(ext *extView) {
	live.Prepare(func() { // as the fields are typed too
		if f := m.form; f != nil {
			if !m.open { // Escape or a click outside
				m.close()
				return
			}
			f.follow()
			f.edited()
		}
	})
	type header struct {
		title, desc string
		danger      bool
	}
	live.PageOn(func() header {
		f := m.form
		if f == nil {
			return header{}
		}
		if f.id == 0 {
			return header{i18n.T("settings.models.dialog.add"), i18n.T("settings.models.dialog.desc"), false}
		}
		return header{i18n.Tf("settings.models.edit", f.name), svcProvider(f.provider) + " · " + cmp.Or(f.email, f.baseURL), f.confirmDel}
	}, func(h header) {
		if h.title == "" {
			return
		}
		opts := kit.DialogOpts{Size: kit.DialogLg, Desc: h.desc, Danger: h.danger, Close: i18n.T("common.close"), Top: true}
		opts.KeepOnOutside = m.form.id == 0
		kit.Dialog(live.Sig(&m.open), h.title, opts, func() {
			live.Page(func() {
				if m.form != nil {
					m.formView(m.form, ext)
				}
			})
		}, func() {
			live.On(func() *modelForm { return m.form }, func(f *modelForm) {
				if f != nil {
					m.footer(f)
				}
			})
		})
	})
	live.Page(func() {
		if f := m.form; f != nil && f.setup != nil {
			if ext.detail == antigravityPlugin {
				ext.installDialog()
			}
			if ext.plugin == antigravityPlugin && (ext.confirm == "login" || ext.confirm == "plugin") {
				ext.confirmView()
			}
			if ext.loginFlow == antigravityPlugin {
				ext.loginPageView()
			}
		}
	})
}

func (m *modelsView) footer(f *modelForm) {
	if f.provider == antigravityPlugin {
		footButton(i18n.T("common.close"), kit.Outline, false).OnClick(live.H(m.close))
		return
	}
	// Made anew as what it shows changes, typing in the form included.
	live.On(func() string {
		return fmt.Sprint(f.confirmDel, f.id, f.busy, f.name, f.hint(), f.testing(), f.cantTest(), f.blocked())
	}, func(string) { m.footerView(f) })
}

func (m *modelsView) footerView(f *modelForm) {
	c := ui.Current()
	t := theme.Of()
	if f.confirmDel {
		ui.Row().Style(style.Grow(1), style.Gap(ui.Untrack(c.Theme).Space(2)), style.Align(style.Center)).Label(i18n.T("settings.models.del_title")).Children(func() {
			ui.Text(i18n.Tf("settings.models.del_confirm", f.name)).Style(style.TextColor(t.DangerText), style.Grow(1), style.Shrink(1))
			footButton(i18n.T("common.cancel"), kit.Outline, false).OnClick(func() { defer live.Bump(); f.confirmDel = false })
			kit.Button(i18n.T("common.delete"), kit.ButtonOpts{Variant: kit.Ghost, Tone: kit.ToneDanger, Disabled: f.busy}).OnClick(func() { defer live.Bump(); m.remove(f) })
		})
		return
	}
	if f.id != 0 {
		kit.Button(i18n.T("settings.models.remove"), kit.ButtonOpts{Variant: kit.Ghost, Tone: kit.ToneDanger, Disabled: f.busy}).OnClick(func() { defer live.Bump(); f.confirmDel = true })
	}
	kit.Text(f.hint(), t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.Grow(1)).Style(style.Shrink(1))
	label := i18n.T("settings.models.test")
	if f.testing() {
		label = i18n.T("settings.models.test.busy")
	}
	// Blocked buttons are disabled in the design's blocked colors, which mygo then paints at half opacity.
	test := footButton(label, kit.Outline, f.cantTest()).OnClick(func() { defer live.Bump(); m.test(f) })
	if f.cantTest() {
		test.Style(style.TextColor(t.Idle)).Style(style.Background(t.Background))
	}
	footButton(i18n.T("common.cancel"), kit.Outline, false).OnClick(live.H(m.close))
	save := i18n.T("common.save")
	if f.id == 0 {
		save = i18n.T("settings.models.confirm_add")
	}
	b := footButton(save, kit.Default, f.busy || f.blocked()).Style(style.Padding(0, ui.Untrack(c.Theme).Space(4), 0, ui.Untrack(c.Theme).Space(4))).Description(f.hint()).OnClick(func() { defer live.Bump(); m.save(f) })
	if f.blocked() {
		b.Style(style.Background(t.Hover)).Style(style.TextColor(t.Muted))
	}
}

// footButton is a dialog footer's button: 12 across, flat.
func footButton(label string, v kit.Variant, disabled bool) ui.Element {
	return kit.Button(label, kit.ButtonOpts{Variant: v, Disabled: disabled, Flat: true})
}

// formRow is a label in its own 96 px column beside the control; the label
// focuses the control it returns.
func formRow(label string, control func() ui.Element, extra func()) {
	c := ui.Current()
	th := ui.Untrack(c.Theme)
	ui.Row().Style(style.Align(style.Start), style.Gap(th.Space(4))).Children(func() {
		var in ui.Element
		// 4 down: where the design's 32 px line box (Geist's metrics) puts the glyphs, a little above center
		l := ui.Text(label).Style(style.Width(theme.FormLabelWidth), style.NoShrink(true), style.Margin(th.Space(1), 0, 0, 0))
		ui.Column().Style(style.Grow(1), style.Shrink(1), style.MinWidth(0), style.Gap(th.Space(1.5))).Children(func() {
			in = control().Label(label)
			if extra != nil {
				extra()
			}
		})
		l.OnClick(func() {
			defer live.Bump()
			in.Focus()
		})
	})
}

func (m *modelsView) formView(f *modelForm, ext *extView) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	if f.id == 0 {
		access := i18n.T("settings.models.access.api")
		if m.group == 0 {
			access = i18n.T("settings.models.access.sub")
		}
		ui.Column().Style(style.Gap(th.Space(3))).Children(func() {
			formRow(i18n.T("settings.models.access"), func() ui.Element {
				return ui.Row().Children(func() { // a row, so the tabs hug their labels instead of stretching
					kit.Tabs(live.SigChoice(&m.group), kit.TabsOpts{}, kit.TabLabels(i18n.T("settings.models.group.sub"), i18n.T("settings.models.group.api"))).OnChange(func() {
						live.Sync()
						defer live.Bump()
						if m.form != nil && providerGroup(m.form.provider) != m.group { // another group starts the form over on its first tile
							m.cancelForm()
							m.form = newForm(providerGroups[m.group][0])
						}
					})
				})
			}, func() { kit.Text(access, t.Text.Xs).Style(style.TextColor(t.Muted)) })
			formRow(i18n.T("settings.models.provider"), func() ui.Element { return m.tiles(f) }, nil)
		})
	}
	if f.provider == antigravityPlugin {
		f.antigravityView(ext)
		return
	}
	ui.Column().Style(style.Gap(th.Space(3))).Children(func() {
		formRow(i18n.T("settings.models.name"), func() ui.Element {
			return kit.Input(live.Sig(&f.name), kit.InputOpts{Placeholder: i18n.T("settings.models.name.ph"), Flat: true}).Element
		}, nil)
		if f.oauth() {
			m.accountRow(f)
		} else {
			urlErr := live.F(func() string { // the error follows the address as it is typed
				if f.urlErr != "" && f.baseURL == f.urlBad {
					return f.urlErr
				}
				return ""
			})
			formRow(i18n.T("settings.models.base_url"), func() ui.Element {
				var in ui.Element
				ui.Row().Style(style.Gap(th.Space(2)), style.Align(style.Center)).Children(func() {
					in = kit.Input(live.Sig(&f.baseURL), kit.InputOpts{Mono: true, InvalidIf: func() bool { return urlErr() != "" }, Placeholder: i18n.T("settings.models.url.ph"), Flat: true}).Style(style.Grow(1)).Style(style.Shrink(1))
					// The address typed, made canonical as the focus leaves: the field
					// follows it, the page stays (the focus is on its way elsewhere).
					kit.OnBlur(in, &f.baseURL, func() { live.Sync(); defer live.Typed(); f.normalize() })
					live.Show(f.canResetURL, func() {
						kit.Button(i18n.T("settings.models.reset_url"), kit.ButtonOpts{Variant: kit.Ghost}).Style(style.TextColor(t.Muted)).
							OnClick(func() { defer live.Bump(); f.baseURL = providerURL[f.provider] })
					})
				})
				return in
			}, func() {
				if f.custom() {
					m.gatewayChips(f)
				}
				live.Show(func() bool { return urlErr() != "" }, func() {
					kit.Text(urlErr, t.Text.Xs).Style(style.TextColor(t.Danger))
				})
			})
			m.keyField(f)
		}
	})
	kit.Separator(false)
	ui.Column().Style(style.Gap(th.Space(4))).Children(func() {
		ui.Row().Style(style.Align(style.Center), style.Gap(th.Space(3))).Children(func() {
			caps := i18n.T("settings.models.caps")
			if core.ModelProviderLogin(f.provider) != "oauth" { // a subscription has no key, and no judge to share it with
				caps += " · " + i18n.T("settings.models.caps.note")
			}
			kit.Text(caps, t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.Grow(1)).Style(style.Shrink(1))
			m.refreshButton(f)
		})
		genWarn, judgeWarn := offWarns(f, m.a.settings, m.services)
		gen, judge := core.ProviderFormats(f.provider)
		capCard(i18n.T("settings.models.use.gen"), i18n.T("settings.models.use.gen.desc"), i18n.Tf("settings.models.gen.unsupported", svcProvider(f.provider)),
			i18n.T("settings.models.gen.switch"), len(gen) > 0, &f.genOn, genWarn, func() {
				formatSegments(i18n.T("settings.models.gen.formats"), gen, &f.kind, nil)
				reqLine(gen, f.kind, func() string { return core.ModelEndpoint(f.kind, f.url()) })
				live.On(func() uint64 { return f.connEdits }, func(uint64) { m.modelPicker(f, f.genPicker()) })
				m.capStatus(f.gen)
			})
		capCard(i18n.T("settings.models.use.judge"), i18n.T("settings.models.judge.desc"), i18n.Tf("settings.models.judge.unsupported", svcProvider(f.provider)),
			i18n.T("settings.models.judge.switch"), len(judge) > 0, &f.judgeOn, judgeWarn, func() {
				formatSegments(i18n.T("settings.models.judge.formats"), judge, &f.judgeFormat, func() {
					f.setJudgeFormat()
					if f.custom() || f.anyKey() { // the other format's models
						m.fetch(f)
					}
				})
				reqLine(judge, f.judgeFormat, func() string { return ai.JudgeURL(ai.JudgeFormat(f.judgeFormat), f.url()) })
				live.On(func() uint64 { return f.connEdits }, func(uint64) { m.modelPicker(f, f.judgePicker()) })
				m.capStatus(f.judge)
			})
	})
}

func (m *modelsView) accountRow(f *modelForm) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	formRow(i18n.T("settings.models.account"), func() ui.Element {
		return ui.Row().Style(style.Wrap(true), style.Gap(th.Space(2)), style.Align(style.Center), style.MinHeight(th.Space(8))).Children(func() {
			switch {
			case f.signIn.waiting():
				kit.Spinner()
				kit.Text(i18n.T("settings.models.login.opened"), t.Text.Xs).Style(style.TextColor(t.Muted))
				if u := f.signIn.url; u != "" {
					kit.Button(i18n.T("settings.models.login.reopen"), kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeSm}).
						OnClick(func() { defer live.Bump(); m.openURL(u) })
				}
				kit.Button(i18n.T("common.cancel"), kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeSm}).
					OnClick(m.cancelForm)
			case f.email != "":
				kit.StatusDot(kit.OK).Style(style.NoShrink(true))
				kit.Text(f.email, t.Text.Xs).Style(style.Font(theme.Mono))
				kit.Button(i18n.T("settings.models.login.again"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm, Flat: true}).
					OnClick(func() { defer live.Bump(); m.login(f) })
			default:
				kit.Button(i18n.T("settings.models.login."+f.provider), kit.ButtonOpts{Variant: kit.Outline, Flat: true}).
					OnClick(func() { defer live.Bump(); m.login(f) })
			}
		})
	}, func() {
		if f.loginErr != "" {
			kit.Text(f.loginErr, t.Text.Xs).Style(style.TextColor(t.Danger))
		}
	})
}

// capCard is a capability as a form row: its name in the label column, then
// its switch (or 不支持) beside what it does, and while on, body; warn says
// what turning it off does to the defaults.
func capCard(title, desc, unsupported, switchLabel string, supported bool, on *bool, warn string, body func()) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	ui.Row().Style(style.Align(style.Start), style.Gap(th.Space(4))).Children(func() {
		ui.Text(title).Style(style.Width(theme.FormLabelWidth), style.NoShrink(true), style.Margin(th.Space(1), 0, 0, 0))
		ui.Column().Style(style.Grow(1), style.Shrink(1), style.MinWidth(0), style.Gap(th.Space(1.5))).Children(func() {
			ui.Row().Style(style.Gap(th.Space(2)), style.Align(style.Center)).Children(func() {
				if supported {
					kit.Switch(live.Sig(on)).Label(switchLabel).Style(style.NoShrink(true))
				} else {
					kit.BadgeWith(i18n.T("settings.models.unsupported"), kit.BadgeOpts{Muted: true}).Style(style.NoShrink(true))
					desc = unsupported
				}
				kit.Text(desc, t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.Grow(1)).Style(style.Shrink(1))
			})
			if supported && *on {
				body()
			}
			if warn != "" {
				kit.Alert(kit.ToneWarning, warn, nil)
			}
		})
	})
}

// formatSegments chooses *sel among list, when there is more than one;
// changed, if any, hears a choice.
func formatSegments(label string, list []string, sel *string, changed func()) {
	if len(list) < 2 {
		return
	}
	labels := make([]string, len(list))
	for i, id := range list {
		labels[i] = formats[id].label
	}
	i := max(0, slices.Index(list, *sel))
	kit.Tabs(live.SigChoice(&i), kit.TabsOpts{}, kit.TabLabels(labels...)).Label(label).Style(style.AlignSelf(style.Start)).OnChange(func() {
		live.Sync()
		defer live.Bump()
		if list[i] != *sel {
			*sel = list[i]
			if changed != nil {
				changed()
			}
		}
	})
}

// reqLine is where requests go; a single format is named before it.
func reqLine(list []string, format string, url func() string) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	text := i18n.T("settings.models.req")
	if len(list) == 1 {
		text = formats[format].label + " · " + text
	}
	ui.Row().Style(style.Wrap(true), style.Align(style.Center), style.Gap(th.Space(1))).Children(func() { // the gap is the design's space before the address
		kit.Text(text, t.Text.Xs).Style(style.TextColor(t.Muted))
		kit.Text(live.F(url), t.Text.Xs).Style(style.Font(theme.Mono)).Style(style.TextColor(t.Muted)) // as the address is typed
	})
}

// capStatus is a capability test's line: testing grey, ok green, failed red.
func (m *modelsView) capStatus(r capTest) {
	c := ui.Current()
	if r.state == "" {
		return
	}
	t, th := theme.Of(), ui.Untrack(c.Theme)
	dot, fg, text := kit.Idle, t.Muted, i18n.T("settings.models.testing")
	switch r.state {
	case "ok":
		dot, text = kit.OK, r.text
	case "fail":
		dot, fg, text = kit.Error, t.DangerText, cmp.Or(r.text, i18n.T("settings.models.fail.error"))
	}
	ui.Row().Style(style.Wrap(true), style.Gap(th.Space(1.5)), style.Align(style.Center)).Children(func() {
		kit.StatusDot(dot)
		kit.Text(text, t.Text.Xs).Style(style.LineHeight(theme.LineProse)).Style(style.TextColor(fg)) // CJK beside Latin digits: the design's line is that tall
		if r.usage {
			kit.Button(i18n.T("settings.models.manage_usage"), kit.ButtonOpts{Variant: kit.Link, Size: kit.SizeXs}).OnClick(func() { defer live.Bump(); m.openURL(chatGPTUsageURL) })
		}
	})
}

// tiles are the providers, with what each can do.
func (m *modelsView) tiles(f *modelForm) ui.Element {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	return ui.RadioGroup(func() {
		for _, p := range providerGroups[m.group] {
			sub := i18n.T("settings.models.tile." + p)
			if m.group != 0 {
				gen, judge := core.ProviderFormats(p)
				var caps []string
				if len(gen) > 0 {
					caps = append(caps, i18n.T("settings.models.cap.gen"))
				}
				if len(judge) > 0 {
					caps = append(caps, i18n.T("settings.models.cap.judge"))
				}
				sub = strings.Join(caps, " · ")
			}
			name := svcProvider(p)
			b := kit.ChoiceCard(ui.RadioBase(live.SigChoice(&f.provider), p).Key(p).Label(name).Style(style.Grow(1), style.Basis(0), style.MinWidth(0), style.Radius(t.Radius.Xl), style.Padding(th.Space(2.5), th.Space(3))), kit.ChoiceCardOpts{Selected: f.provider == p}, func() {
				ui.Column().Style(style.Gap(th.Space(0.5))).Children(func() {
					ui.Text(name).Style(style.FontWeight(500), style.SingleLine(true)) // the row's CJK caption sets its line
					kit.Text(sub, t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.SingleLine(true))
				})
			})
			b.OnChange(func() {
				live.Sync()
				defer live.Bump()
				m.cancelForm()
				m.form = newForm(p)
			})
		}
	}).Style(style.Direction(style.Horizontal), style.Gap(th.Space(2)))
}

// The risk notice precedes even a previously authenticated installation.
// Reuse the directory's native-code consent, login notice and browser host
// confirmation. Plugin model changes refresh the usage selectors as usual.
func (f *modelForm) antigravityView(e *extView) {
	if f.setup == nil {
		kit.Alert(kit.ToneWarning, i18n.T("settings.models.antigravity.help"), nil)
		kit.Button(i18n.T("settings.models.antigravity.accept"), kit.ButtonOpts{Variant: kit.Outline}).Style(style.AlignSelf(style.Start)).OnClick(func() {
			defer live.Bump()
			f.setup = e
			if _, ok := e.entry(antigravityPlugin); !ok && e.a.settings.PluginRegistry {
				e.refreshRegistry()
			}
		})
		return
	}
	en, ok := e.entry(antigravityPlugin)
	for _, p := range e.plugins {
		if p.Name == antigravityPlugin && p.Native && p.Trust == "listed" {
			if st, known := e.logins[p.Name]; signsIn(p) && known && st.SignedIn {
				kit.Text(i18n.Tf("settings.ext.signed_in", st.Account), theme.Of().Text.Sm)
			}
			e.pluginRow(p)
			return
		}
	}
	if !ok {
		kit.Text(i18n.T("settings.ext.directory.offline"), theme.Of().Text.Sm)
		kit.Button(i18n.T("settings.ext.directory.update"), kit.ButtonOpts{Variant: kit.Outline}).OnClick(live.H(e.refreshRegistry))
		return
	}
	e.entryAction(en)
}

// gatewayChips are the usual compatible services, to fill the address (and
// while it follows the address, the name) of 其他服务.
func (m *modelsView) gatewayChips(f *modelForm) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	ui.Row().Style(style.Wrap(true), style.Gap(th.Space(1)), style.Align(style.Center)).Children(func() {
		kit.Text(i18n.T("settings.models.common"), t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.Margin(0, th.Space(0.5), 0, 0))
		for _, g := range gateways {
			name := cmp.Or(g.name, i18n.T("settings.models.local.name"))
			on := f.baseURL == g.url
			kit.ToggleChip(name, on, kit.ChoiceDefault).Label(name + " " + i18n.T("settings.models.common")).
				OnClick(func() { defer live.Bump(); f.pickGateway(name, g.url) })
		}
	})
}

// picker is one capability's models: generate ticks any number, judge chooses one.
type picker struct {
	offered  []string
	on       func(id string) bool
	pick     func(id string) // a chip was clicked
	manual   *string         // the ID being typed
	add      func()          // adds what manual holds
	list     listing         // how the fetch went
	hint     bool            // nothing fetched yet: say where the models will come from
	unlisted bool            // the format has no list: the offered are its usual IDs
	view     *pickerView     // the filter, once there are many
	cap      string          // the capability its chips' menu tests
}

// pickerView is what a picker with many models shows: those matching query,
// by ID or name, and only the chosen ones while onlyOn.
type pickerView struct {
	query  string
	onlyOn bool
}

func (v *pickerView) filter(ids []string, names map[string]string, on func(string) bool) []string {
	q := strings.ToLower(strings.TrimSpace(v.query))
	var out []string
	for _, id := range ids {
		if v.onlyOn && !on(id) {
			continue
		}
		if q == "" || strings.Contains(strings.ToLower(id), q) || strings.Contains(strings.ToLower(names[id]), q) {
			out = append(out, id)
		}
	}
	return out
}

func (f *modelForm) genPicker() picker {
	return picker{offered: f.offered, manual: &f.manual, add: f.addManual, list: f.list, hint: len(f.offered) == 0, view: &f.genView, cap: core.CapGen,
		on: func(id string) bool { return slices.Contains(f.models, id) },
		pick: func(id string) {
			if id == f.autoModel {
				f.autoModel = ""
			}
			if slices.Contains(f.models, id) {
				f.models = slices.DeleteFunc(f.models, func(s string) bool { return s == id })
			} else {
				f.models = append(f.models, id)
			}
		}}
}

func (f *modelForm) judgePicker() picker {
	return picker{offered: f.decList(), manual: &f.judgeManual, add: f.addJudgeManual, list: f.judgeList, view: &f.judgeView, cap: core.CapJudge,
		hint: f.id == 0 && len(f.judgeModels) == 0, unlisted: !ai.JudgeFormat(f.judgeFormat).Lists(f.url()),
		on: func(id string) bool { return id == f.judgeModel }, pick: func(id string) { f.judgeModel, f.autoJudge = id, false }}
}

// manyModels is how many offered models bring the filter and its toggle.
const manyModels = 12

// modelPicker is p's models as chips in a box that scrolls past six rows,
// filtered once there are many, an inline field for a model ID by hand, and
// where the models came from with a way to fetch them again.
func (m *modelsView) modelPicker(f *modelForm, p picker) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	many := len(p.offered) > manyModels
	manual := func() {
		ui.Row().Style(style.Gap(th.Space(1)), style.Align(style.Center)).Children(func() {
			kit.Input(live.Sig(p.manual), kit.InputOpts{Mono: true, Placeholder: i18n.T("settings.models.manual"), Flat: true, Size: kit.SizeSm}).OnSubmit(func() { live.Sync(); defer live.Bump(); p.add() }).
				Label(i18n.T("settings.models.manual")).Style(style.Width(theme.ModelIDInputWidth))
			kit.IconButton("plus", i18n.T("settings.models.manual.add"), kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeSm}).OnClick(live.H(p.add))
		})
	}
	if many { // the filter, its toggle and the hand-typed ID stay above the scrolling chips
		ui.Row().Style(style.Wrap(true), style.Gap(th.Space(1.5)), style.Align(style.Center)).Children(func() {
			ph := i18n.Tf("settings.models.filter", len(p.offered))
			kit.Input(live.Sig(&p.view.query), kit.InputOpts{Placeholder: ph, Flat: true, Size: kit.SizeSm}).Label(ph).Style(style.Grow(1)).Style(style.MinWidth(theme.ModelIDInputWidth))
			label := i18n.T("settings.models.only_on")
			kit.ToggleChip(label, p.view.onlyOn, kit.ChoiceDefault).OnClick(func() { defer live.Bump(); p.view.onlyOn = !p.view.onlyOn })
			manual()
		})
	}
	chips := func(shown []string) {
		ui.Row().Style(style.Wrap(true), style.Gap(th.Space(1.5)), style.Align(style.Center)).Children(func() {
			for _, name := range shown {
				on := p.on(name)
				label, font := name, theme.Mono
				if n := f.names[name]; n != "" {
					label, font = n, "" // a display name reads as prose, an ID as code
				}
				b := kit.ToggleChipFrame(on, kit.ChoiceDefault).Label(label) // offered, plain until it is chosen: then tinted in a primary outline
				r := f.modelTests[p.cap+"\n"+name]
				b.Children(func() {
					if r.state != "" { // its test from the menu
						dot := kit.Idle
						switch r.state {
						case "ok":
							dot = kit.OK
						case "fail":
							dot = kit.Error
						}
						kit.StatusDot(dot)
					}
					tx := ui.Text(label)
					if font != "" {
						tx.Style(style.Font(font))
					}
				})
				b.ContextMenu(func(menu *ui.Menu) {
					menu.Item(i18n.T("settings.models.test_model")).Icon(menuIcon("play")).Disabled(f.cantTest()).OnClick(func() {
						defer live.Bump()
						m.testModel(f, p.cap, name)
					})
				})
				b.OnClick(func() {
					defer live.Bump()
					p.pick(name)
				})
			}
			if !many {
				manual()
			}
		})
	}
	if many {
		ui.Column().Style(style.Width(style.Fill), style.MaxHeight(th.Space(50)), style.Overflow(style.Clip)).Children(func() { // six rows of chips
			ui.ScrollView().Style(style.Shrink(1)).Children(func() {
				// The filter's typing only Types, which remakes no Page: the chips follow the query here.
				shown := func() []string { return p.view.filter(p.offered, f.names, p.on) }
				live.On(func() string { return strings.Join(shown(), "\n") }, func(string) {
					shown := shown()
					if len(shown) == 0 {
						kit.Text(i18n.T("settings.models.filter.none"), t.Text.Xs).Style(style.TextColor(t.Muted))
					}
					chips(shown)
				})
			})
		})
	} else {
		chips(p.offered)
	}
	if id := f.lastModel[p.cap]; id != "" { // the last chip menu test, named
		r := f.modelTests[p.cap+"\n"+id]
		if r.state != "testing" {
			r.text = cmp.Or(f.names[id], id) + " · " + cmp.Or(r.text, i18n.T("settings.models.fail.error"))
		}
		m.capStatus(r)
	}
	if p.unlisted {
		kit.Text(i18n.T("settings.models.suggested"), t.Text.Xs).Style(style.TextColor(t.Muted))
		return
	}
	if f.probing {
		ui.Row().Style(style.Gap(th.Space(2)), style.Align(style.Center)).Children(func() {
			kit.Spinner()
			kit.Text(i18n.T("settings.models.fetching"), t.Text.Xs).Style(style.TextColor(t.Muted))
		})
		return
	}
	var msg string
	fg, fail := t.Muted, p.list.state == "fail"
	if fail {
		fg = t.WarningText
	}
	switch {
	case fail && p.list.err != "":
		msg = i18n.Tf("settings.models.fetch_failed", p.list.err)
	case fail:
		msg = i18n.T("settings.models.no_list")
	case p.list.state == "ok":
		msg = i18n.Tf("settings.models.fetched", p.list.n)
	case p.hint && f.oauth():
		msg = i18n.T("settings.models.hint.sub")
	case p.hint:
		msg = i18n.T("settings.models.hint")
	}
	if msg != "" {
		kit.Text(msg, t.Text.Xs).Style(style.TextColor(fg))
	}
}

// refreshButton lists both capabilities' models again: one fetch serves both.
func (m *modelsView) refreshButton(f *modelForm) {
	t := theme.Of()
	if !f.anyCap() || !f.custom() && !f.anyKey() {
		return
	}
	label := i18n.T("settings.models.refresh")
	kit.Button(label, kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeXs, Flat: true}).Style(style.TextColor(t.Muted)).OnClick(func() { defer live.Bump(); m.fetch(f) })
}

// keyField is the API key and the decision a stored key needs once the
// address or format changes. Entering it, or leaving it, lists the models.
func (m *modelsView) keyField(f *modelForm) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	label, ph := i18n.T("settings.models.api_key"), i18n.T("settings.models.key.ph."+f.provider)
	if f.hasKey {
		ph = i18n.T("settings.secret_kept")
	}
	formRow(label, func() ui.Element {
		in := kit.Input(live.Sig(&f.key), kit.InputOpts{Flat: true, Placeholder: ph,
			// only what was typed this session: a stored key is never read into the form
			Trailing: func() {
				live.On(func() bool { return f.showKey }, func(shown bool) {
					icon, tip := "eye", i18n.T("settings.models.key.show")
					if shown {
						icon, tip = "eye-off", i18n.T("settings.models.key.hide")
					}
					kit.IconButton(icon, tip, kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeXs}).OnClick(func() { defer live.Bump(); f.showKey = !f.showKey })
				})
			},
		})
		in.Password(live.F(func() bool { return !f.showKey }))
		in.OnSubmit(func() { live.Sync(); defer live.Bump(); m.fetch(f) })
		kit.OnBlur(in.Element, &f.key, func() { live.Sync(); defer live.Bump(); m.fetch(f) }) // a key typed, then the focus gone: try it
		// shortcut: the field's red edge for a bad key (InputOpts.Invalid) is not followed yet
		return in.Element
	}, func() {
		if f.keyErr != "" {
			kit.Text(f.keyErr, t.Text.Xs).Style(style.TextColor(t.Danger))
		} else {
			kit.Text(i18n.T("settings.models.api_key.help"), t.Text.Xs).Style(style.TextColor(t.Muted))
		}
		// As the address or the key is typed.
		live.Show(func() bool { return f.hasKey && f.key == "" && f.moved() }, func() {
			ui.Column().Style(style.Gap(th.Space(2))).Children(func() {
				live.Show(func() bool { return !f.noKey }, func() {
					kit.Alert(kit.ToneWarning, i18n.T("settings.models.key_moved"), nil)
				})
				kit.Checkbox(live.Sig(&f.noKey), i18n.T("settings.models.no_key"))
			})
		})
	})
}
