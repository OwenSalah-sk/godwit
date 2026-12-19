package app

import (
	"cmp"
	"context"
	"regexp"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/plugins"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// directoryView is the plugin directory's subpage (ADR 0016, 0032): a card per
// plugin; a card opens its install dialog, or the row of what is installed.
func (e *extView) directoryView() {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	pageHeading(i18n.T("settings.ext.directory"), i18n.T("settings.ext.directory.sub"))
	ui.Column().Style(style.Gap(th.Space(3))).Children(func() { // the footnote hangs 12 under what it follows
		switch {
		case len(e.reg.Entries) == 0 && e.reg.Stale != "":
			kit.Block(ui.Row(), kit.ToneCard).Style(style.Width(style.Fill)).Style(style.Gap(th.Space(6))).Style(style.Padding(th.Space(3), th.Space(4))).Style(style.Align(style.Center)).Children(func() {
				ui.Column().Style(style.Grow(1), style.Shrink(1), style.Gap(th.Space(0.5))).Children(func() {
					kit.Text(i18n.T("settings.ext.directory.offline"), t.Text.Sm).Style(style.FontWeight(500))
					kit.Text(i18n.T("settings.ext.directory.offline.hint"), t.Text.Xs).Style(style.TextColor(t.Muted))
				})
				kit.Button(i18n.T("common.retry"), kit.ButtonOpts{Size: kit.SizeSm, Variant: kit.Outline}).OnClick(live.H(e.refreshRegistry))
			})
		case len(e.reg.Entries) == 0 && !e.a.settings.PluginRegistry: // never fetched: 网络隐私 keeps it from fetching by itself
			kit.Block(ui.Row(), kit.ToneCard).Style(style.Width(style.Fill)).Style(style.Gap(th.Space(6))).Style(style.Padding(th.Space(3), th.Space(4))).Style(style.Align(style.Center)).Children(func() {
				ui.Column().Style(style.Grow(1), style.Shrink(1), style.Gap(th.Space(0.5))).Children(func() {
					kit.Text(i18n.T("settings.ext.directory.paused"), t.Text.Sm).Style(style.FontWeight(500))
					kit.Text(i18n.T("settings.ext.directory.paused.hint"), t.Text.Xs).Style(style.TextColor(t.Muted))
				})
				kit.Button(i18n.T("settings.ext.directory.update"), kit.ButtonOpts{Size: kit.SizeSm, Variant: kit.Outline}).OnClick(live.H(e.refreshRegistry))
			})
		case len(e.reg.Entries) == 0:
			ui.Text(i18n.T("settings.ext.registry.empty")).Style(style.TextColor(t.Muted))
		default:
			ui.Column().Style(style.Width(style.Fill), style.Gap(th.Space(3))).Children(func() {
				for i := 0; i < len(e.reg.Entries); i += 2 {
					ui.Row().Key(i).Style(style.Width(style.Fill), style.Gap(th.Space(3)), style.Align(style.Stretch)).Children(func() {
						for _, en := range e.reg.Entries[i:min(i+2, len(e.reg.Entries))] {
							e.directoryCard(en)
						}
						if i+1 == len(e.reg.Entries) { // a lone last card keeps its column's width; the card's padding counts toward its basis, so the filler's must too
							ui.Box().Style(style.Grow(1), style.Shrink(1), style.Basis(0), style.MinWidth(0), style.Padding(th.Space(3)))
						}
					})
				}
			})
		}
		foot := i18n.T("settings.ext.no_send")
		switch {
		case e.reg.Stale != "" && len(e.reg.Entries) > 0:
			foot = i18n.T("settings.ext.registry.stale") + " " + foot
		case !e.a.settings.PluginRegistry && len(e.reg.Entries) > 0:
			foot = i18n.T("settings.ext.registry.paused") + " " + foot
		}
		kit.Text(foot, t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.PaddingX(th.Space(4)))
		if !e.a.settings.PluginRegistry && len(e.reg.Entries) > 0 {
			kit.Button(i18n.T("settings.ext.directory.update"), kit.ButtonOpts{Size: kit.SizeSm, Variant: kit.Outline}).Style(style.AlignSelf(style.Start)).Style(style.Margin(0, 0, 0, th.Space(4))).OnClick(live.H(e.refreshRegistry))
		}
	})
	live.Show(func() bool { return e.detail != "" }, e.installDialog)
}

func entryTitle(en core.RegistryEntry) string {
	if s := en.Title.For(i18n.Language()); s != "" {
		return s
	}
	return en.Name
}

func entryIcon(en core.RegistryEntry) string {
	switch en.Category {
	case plugins.CategoryTranslate:
		return "languages"
	case plugins.CategoryModels:
		return "brain-4"
	}
	return "puzzle"
}

func entryKind(en core.RegistryEntry) string {
	switch {
	case en.Native:
		return i18n.T("settings.ext.native")
	case en.Script:
		return i18n.T("settings.ext.script")
	}
	return ""
}

func flowLabel(flow string) string {
	switch flow {
	case plugins.DataFlowLocal:
		return i18n.T("settings.ext.flow.local")
	case plugins.DataFlowThirdParty:
		return i18n.T("settings.ext.flow.third")
	}
	return ""
}

// flowLine is where the plugin's data goes: amber to a third party, green kept here.
func flowLine(en core.RegistryEntry) {
	l := flowLabel(en.DataFlow)
	if l == "" {
		return
	}
	if en.DataFlow == plugins.DataFlowThirdParty {
		statusLine(line{l, lookUntested})
		return
	}
	statusLine(line{l, lookOK})
}

func entryIconBox(en core.RegistryEntry, tone kit.Tone) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	kit.Tile(th.Space(8), th.Space(8), tone).Style(style.TextColor(t.Foreground)).Children(func() {
		ui.Icon(icons.Get(entryIcon(en))).Style(style.Width(theme.Icon), style.Height(theme.Icon))
	})
}

func (e *extView) directoryCard(en core.RegistryEntry) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	title := entryTitle(en)
	kit.Block(ui.Row(), kit.ToneCard).Style(style.Grow(1)).Style(style.Shrink(1)).Style(style.Basis(0)).Style(style.MinWidth(0)).Style(style.Gap(th.Space(2))).Style(style.Padding(th.Space(3))).Style(style.Align(style.Start)).Children(func() {
		kit.Pressable(kit.PressableOpts{Bare: true, OnClick: func() { defer live.Bump(); e.openEntry(en) }}).Label(i18n.Tf("settings.ext.directory.view", title)).Style(style.Grow(1)).Style(style.Shrink(1)).Children(func() {
			ui.Column().Style(style.Grow(1), style.Shrink(1), style.Gap(th.Space(2))).Children(func() {
				ui.Row().Style(style.Gap(th.Space(3)), style.Align(style.Center)).Children(func() {
					entryIconBox(en, kit.ToneRaised)
					ui.Column().Style(style.Shrink(1), style.Gap(th.Space(0.5))).Children(func() {
						kit.Text(title, t.Text.Sm).Style(style.FontWeight(500))
						if en.Publisher != "" {
							kit.Text(en.Publisher, t.Text.Xs).Style(style.TextColor(t.Muted))
						}
					})
				})
				if s := en.Summary.For(i18n.Language()); s != "" {
					kit.Tooltip(kit.Text(s, t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.MaxLines(2)).Style(style.Shrink(1)), s)
				}
				ui.Row().Style(style.Gap(th.Space(3)), style.Align(style.Center), style.Wrap(true)).Children(func() {
					flowLine(en)
					if m := strings.TrimPrefix(strings.TrimSuffix(entryKind(en)+" · "+cmp.Or(en.Version, en.Installed), " · "), " · "); m != "" {
						kit.Text(m, t.Text.Xs).Style(style.TextColor(t.Muted))
					}
				})
			})
		})
		e.entryAction(en)
	})
}

// entryAction is a card's install, update or replace, or why it has none.
func (e *extView) entryAction(en core.RegistryEntry) {
	t := theme.Of()
	dialog := func(text string) {
		kit.Button(text, kit.ButtonOpts{Size: kit.SizeSm, Variant: kit.Outline, Disabled: e.installing != ""}).Label(i18n.Tf("settings.ext.registry.named", text, en.Name)).OnClick(func() { defer live.Bump(); e.openDialog(en.Name) })
	}
	switch {
	case e.installing == en.Name:
		e.installProgressView()
	case en.Version == "":
		kit.Text(unavailable(en.Unavailable), t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.Shrink(1))
	case en.Installed == "":
		dialog(i18n.T("settings.ext.registry.install"))
	case en.Update:
		e.updateButton(en)
	case en.InstalledTrust != "listed":
		dialog(i18n.T("settings.ext.registry.replace"))
	default:
		kit.Text(i18n.T("settings.ext.registry.installed"), t.Text.Xs).Style(style.TextColor(t.Muted))
	}
}

// updateButton: a newer reviewed release of what the user already allowed.
func (e *extView) updateButton(en core.RegistryEntry) {
	text := i18n.Tf("settings.ext.registry.update", en.Version)
	kit.Button(text, kit.ButtonOpts{Size: kit.SizeSm, Variant: kit.Outline, Disabled: e.installing != ""}).Label(i18n.Tf("settings.ext.registry.named", text, en.Name)).
		OnClick(func() { defer live.Bump(); e.installFromRegistry(en.Name, nil) })
}

func (e *extView) openEntry(en core.RegistryEntry) {
	switch {
	case en.Installed != "" && en.InstalledTrust == "listed":
		e.onDirectory, e.plugin = false, en.Name
	case en.Version != "":
		e.openDialog(en.Name)
	}
}

func (e *extView) openDialog(name string) {
	e.detail, e.detailOpen = name, true
	e.loadReadme(name)
}

// pluginReadme is a plugin's README as read for the install dialog.
type pluginReadme struct {
	loading bool
	blocks  []readmeBlock
}

// loadReadme reads it once per page visit's language; a failure just leaves
// the dialog without it, since what states the risk is the directory's.
func (e *extView) loadReadme(name string) {
	a := e.a
	lang := i18n.Language()
	key := name + "\x00" + lang
	if e.readmes[key] != nil {
		return
	}
	if e.readmes == nil {
		e.readmes = map[string]*pluginReadme{}
	}
	r := &pluginReadme{loading: true}
	e.readmes[key] = r
	var text string
	a.do(func(ctx context.Context) (err error) {
		text, err = a.svc.PluginReadme(ctx, name, lang)
		return err
	}, func(err error) {
		r.loading = false
		if err != nil {
			delete(e.readmes, key) // tried again the next time it opens
			return
		}
		r.blocks = parseReadme(text)
	})
}

// installDialog is what the user consents to: who publishes the plugin, where
// its data goes, what it can do and its README, with the hosts named (AGENTS.md).
func (e *extView) installDialog() {
	c := ui.Current()
	if e.detail == "" {
		return
	}
	en, ok := e.entry(e.detail)
	if !ok || !e.detailOpen {
		e.detail, e.detailOpen = "", false
		return
	}
	t, th := theme.Of(), ui.Untrack(c.Theme)
	desc := ""
	if en.Publisher != "" {
		desc = i18n.Tf("settings.ext.dialog.publisher", en.Publisher)
	}
	kit.Dialog(live.Sig(&e.detailOpen), entryTitle(en), kit.DialogOpts{Desc: desc, Close: i18n.T("common.close")}, func() {
		ui.Column().Style(style.Width(style.Fill), style.Gap(th.Space(4))).Children(func() {
			kit.Block(ui.Row().Style(style.Width(style.Fill), style.Gap(th.Space(6)), style.Padding(th.Space(2), th.Space(3))), kit.ToneCard).Children(func() {
				fact := func(label, value string) {
					ui.Column().Style(style.Grow(1), style.Basis(0), style.Gap(th.Space(0.5))).Children(func() {
						kit.Text(label, t.Text.Xs).Style(style.TextColor(t.Muted))
						kit.Text(value, t.Text.Sm)
					})
				}
				fact(i18n.T("settings.ext.dialog.version"), en.Version)
				fact(i18n.T("settings.ext.dialog.kind"), entryKind(en))
				fact(i18n.T("settings.ext.dialog.source"), i18n.T("settings.ext.dialog.source.listed"))
			})
			dataFlowCard(en)
			entryPermissions(en)
			if en.Installed != "" {
				kit.Alert(kit.ToneWarning, strings.TrimSpace(i18n.Tf("settings.ext.registry.confirm.replace", en.Name)), nil)
			}
			if en.Homepage != "" {
				kit.Button(i18n.T("settings.ext.dialog.home"), kit.ButtonOpts{Variant: kit.Link, Size: kit.SizeXs}).Style(style.AlignSelf(style.Start)).OnClick(func() {
					defer live.Bump()
					home, plat := en.Homepage, e.a.plat
					e.a.do(func(context.Context) error { return plat.OpenURL(home) }, e.a.toastErr)
				})
			}
			r := e.readmes[e.detail+"\x00"+i18n.Language()]
			switch {
			case r != nil && r.loading:
				kit.Text(i18n.T("settings.ext.dialog.readme.loading"), t.Text.Xs).Style(style.TextColor(t.Muted))
			case r != nil && len(r.blocks) > 0:
				kit.Text(i18n.T("settings.ext.dialog.readme.note"), t.Text.Xs).Style(style.TextColor(t.Muted))
				readmeView(r.blocks)
			}
		})
	}, func() {
		foot := i18n.T("settings.ext.dialog.foot.script")
		if en.Native {
			foot = i18n.T("settings.ext.dialog.foot.native")
		}
		kit.Text(foot, t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.Grow(1)).Style(style.Shrink(1))
		kit.Button(i18n.T("common.cancel"), kit.ButtonOpts{Variant: kit.Outline}).OnClick(func() { defer live.Bump(); e.detailOpen = false })
		// A script's config comes first when it has any: its row opens pending.
		enable := en.Script && !en.Configurable
		label := i18n.T("settings.ext.registry.confirm.ok")
		switch {
		case en.Native:
			label = i18n.T("settings.ext.dialog.install_enable")
		case enable:
			label = i18n.T("settings.ext.dialog.allow_install")
		}
		kit.Button(label, kit.ButtonOpts{Disabled: e.installing != ""}).OnClick(func() {
			defer live.Bump()
			e.detailOpen = false
			var approved *core.RegistryEntry
			if enable {
				approved = &en
			}
			e.installFromRegistry(en.Name, approved)
		})
	})
}

// dataFlowCard is the reviewers' statement of where the plugin's data goes.
func dataFlowCard(en core.RegistryEntry) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	kit.Block(ui.Column(), kit.ToneCard).Style(style.Width(style.Fill)).Style(style.Gap(th.Space(1))).Style(style.Padding(th.Space(3), th.Space(4))).Children(func() {
		ui.Row().Style(style.Gap(th.Space(2)), style.Align(style.Center)).Children(func() {
			kit.Text(i18n.T("settings.ext.dialog.flow"), t.Text.Sm).Style(style.FontWeight(500))
			flowLine(en)
		})
		if s := en.Summary.For(i18n.Language()); s != "" {
			kit.Text(s, t.Text.Sm)
		}
	})
}

// entryPermissions says what the release can do: a native plugin anything, a
// script all it declares, which is what the dialog's button grants.
func entryPermissions(en core.RegistryEntry) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	kit.Block(ui.Column(), kit.ToneCard).Style(style.Width(style.Fill)).Style(style.Gap(th.Space(1.5))).Style(style.Padding(th.Space(3), th.Space(4))).Children(func() {
		kit.Text(i18n.T("settings.ext.dialog.perm"), t.Text.Sm).Style(style.FontWeight(500))
		if en.Native {
			text := i18n.T("settings.ext.dialog.perm.native")
			kit.Text(text, t.Text.Sm)
			return
		}
		permissionList(en.Permissions, en.Capabilities)
	})
}

// readmeBlock is a README line reduced to plain text: untrusted text from
// outside the review, so no links to follow and no images to load.
type readmeBlock struct {
	kind       string // "h", "p", "li" or "code"
	mark, text string
}

var (
	readmeImage  = regexp.MustCompile(`!\[[^\]]*\]\([^)]*\)`)
	readmeLink   = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	readmeTag    = regexp.MustCompile(`</?[A-Za-z][^>]*>`)
	readmeMarks  = strings.NewReplacer("**", "", "__", "", "`", "")
	readmeHead   = regexp.MustCompile(`^#{1,6}\s+`)
	readmeBullet = regexp.MustCompile(`^\s*[-*+]\s+`)
	readmeNumber = regexp.MustCompile(`^\s*(\d+\.)\s+`)
)

// parseReadme keeps headings, paragraphs, list items and code. The first
// heading goes: the dialog's title already says it. So does a line that was
// only links (a language switcher, badges).
func parseReadme(md string) []readmeBlock {
	var out []readmeBlock
	var para []string
	flush := func() {
		if len(para) > 0 {
			out = append(out, readmeBlock{kind: "p", text: strings.Join(para, " ")})
			para = nil
		}
	}
	clean := func(s string) string {
		s = readmeImage.ReplaceAllString(s, "")
		s = readmeLink.ReplaceAllString(s, "$1")
		s = readmeTag.ReplaceAllString(s, "")
		return strings.TrimSpace(readmeMarks.Replace(s))
	}
	fence, titled := false, false
	for line := range strings.Lines(md) {
		line = strings.TrimRight(line, "\r\n")
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			flush()
			fence = !fence
			continue
		}
		if fence {
			out = append(out, readmeBlock{kind: "code", text: line})
			continue
		}
		switch {
		case trimmed == "" || trimmed == "---":
			flush()
		case readmeHead.MatchString(trimmed):
			flush()
			if !titled && len(out) == 0 {
				titled = true
				continue
			}
			out = append(out, readmeBlock{kind: "h", text: clean(readmeHead.ReplaceAllString(trimmed, ""))})
		case readmeBullet.MatchString(line):
			flush()
			out = append(out, readmeBlock{kind: "li", mark: "•", text: clean(readmeBullet.ReplaceAllString(line, ""))})
		case readmeNumber.MatchString(line):
			flush()
			m := readmeNumber.FindStringSubmatch(line)
			out = append(out, readmeBlock{kind: "li", mark: m[1], text: clean(readmeNumber.ReplaceAllString(line, ""))})
		default:
			s := readmeLink.ReplaceAllString(readmeImage.ReplaceAllString(trimmed, ""), "")
			if strings.Trim(s, " |·") == "" {
				continue
			}
			if s := clean(trimmed); s != "" {
				para = append(para, s)
			}
		}
	}
	flush()
	return out
}

func readmeView(blocks []readmeBlock) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	ui.Column().Style(style.Width(style.Fill), style.Gap(th.Space(2))).Children(func() {
		for _, b := range blocks {
			switch b.kind {
			case "h":
				kit.Text(b.text, t.Text.Sm).Style(style.FontWeight(500)).Style(style.Margin(th.Space(2), 0, 0, 0))
			case "li":
				ui.Row().Style(style.Width(style.Fill), style.Gap(th.Space(2))).Children(func() {
					kit.Text(b.mark, t.Text.Sm).Style(style.TextColor(t.Muted)).Style(style.NoShrink(true))
					kit.Text(b.text, t.Text.Sm).Style(style.Shrink(1))
				})
			case "code":
				kit.Text(b.text, t.Text.Xs).Style(style.Font(theme.Mono)).Style(style.TextColor(t.Muted))
			default:
				kit.Text(b.text, t.Text.Sm)
			}
		}
	})
}
