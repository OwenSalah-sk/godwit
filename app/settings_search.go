package app

import (
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// settingsIndex is the sidebar search's hand-kept index: the catalog keys of
// each page's titles and rows ("account" is every account page, a standalone
// address book's too), keyed by Route.Settings.
// TestSettingsIndexCoversRows fails when a row is missing.
var settingsIndex = map[string][]string{
	"account":     {"settings.accounts", "settings.compose.format", "settings.account.format.help", "settings.account.format.default", "settings.account.basic", "settings.notify_new_mail", "settings.account.name", "settings.account.name.help", "settings.account.alias", "settings.account.icon", "settings.account.icon.help", "settings.account.icon.choose", "settings.account.make_default", "settings.account.make_default.help", "settings.account.default", "settings.account.parent", "settings.account.parent.help", "settings.account.parent.none", "settings.account.parent.has_children", "settings.account.status.ok", "settings.account.signature", "settings.account.signature.default", "settings.account.signature.default.help", "settings.account.signature.none", "settings.account.signature.preview", "settings.account.signature.foot", "settings.account.signature.where", "settings.identity", "settings.identity.foot", "settings.identity.add.row", "settings.identity.add.help", "settings.identity.add", "settings.identity.default", "settings.identity.edit", "settings.identity.remove", "settings.account.ai", "settings.account.ai.help", "settings.account.sync", "settings.account.sync.status", "settings.account.sync_now", "settings.account.sync.range", "settings.imap_poll", "settings.imap_poll.help", "settings.imap_poll.push", "settings.imap_poll.minutes", "settings.account.sync.2000", "settings.account.label_keywords", "settings.account.label_keywords.help", "settings.account.server_drafts", "settings.account.server_drafts.help", "settings.account.openpgp.help", "settings.account.openpgp.gpg.missing", "settings.account.openpgp.gpg.choose", "settings.account.openpgp.gpg.reset", "settings.account.openpgp.key", "settings.account.openpgp.key.help", "settings.account.openpgp.key.none", "settings.account.openpgp.sign", "settings.account.openpgp.sign.help", "settings.account.openpgp.encrypt", "settings.account.openpgp.encrypt.help", "settings.account.usage", "settings.account.usage.help", "settings.account.clear_cache", "settings.account.mailbox", "settings.account.mailbox.help", "settings.account.mailbox.none", "settings.account.mailbox.drafts.help", "settings.account.mailbox.trash.help", "settings.account.mailbox.archive.help", "mail.folder.drafts", "mail.folder.sent", "mail.folder.junk", "mail.folder.trash", "mail.folder.archive", "settings.account.purge.0", "settings.account.purge.junk", "settings.account.purge.junk.help", "settings.account.purge.trash", "settings.account.purge.trash.help", "settings.ext.skill.on.draft", "settings.account.login", "settings.account.login.method", "settings.account.server", "settings.account.servers", "settings.account.servers.help", "settings.account.edit_servers", "settings.ext.mcp.edit", "settings.account.export", "settings.account.export.row", "settings.account.export.help", "settings.account.export.button", "settings.account.import.row", "settings.account.import.help", "settings.account.import.button", "settings.import_accounts", "settings.account.remove", "settings.account.remove.button", "settings.account.remove.row", "settings.accounts.kind.mail", "settings.addressbooks", "settings.addressbooks.foot", "settings.addressbooks.sync", "settings.addressbooks.sync.every", "settings.addressbooks.status.reauth", "settings.addressbooks.collections.foot", "settings.addressbooks.remove.row", "settings.addressbooks.preset.custom", "settings.account.mcp", "settings.account.mcp.allow", "settings.account.mcp.allow.all", "settings.account.mcp.allow.whole", "settings.account.mcp.allow.part", "settings.account.mcp.allow.off", "settings.account.mcp.range", "settings.account.mcp.range.help", "settings.account.mcp.folders", "settings.account.mcp.folders.help", "settings.account.mcp.foot", "settings.mcp_scope.whole"},
	"general":     {"settings.general", "settings.general.sub", "settings.appearance", "settings.theme", "settings.theme.help", "settings.theme.system", "settings.theme.light", "settings.theme.dark", "settings.dark_theme", "settings.dark_theme.help", "settings.dark_theme.midnight", "settings.dark_theme.dim", "settings.dark_theme.graphite", "settings.dark_theme.slate", "settings.density", "settings.density.standard", "settings.density.comfortable", "settings.font_size", "settings.body_font_size", "settings.body_font_size.help", "settings.body_font_size.ui", "settings.list_order", "settings.list_order.help", "settings.list_order.sender", "settings.list_order.subject", "settings.reader_width", "settings.reader_width.help", "settings.reader_width.normal", "settings.reader_width.wide", "settings.reader_width.full", "settings.language", "settings.ui_language", "settings.ui_language.system", "settings.startup", "settings.launch_at_login", "settings.launch_at_login.help", "settings.start_hidden", "settings.start_hidden.help", "settings.background_receive", "settings.background_receive.help", "settings.background_receive.stop_on_close", "settings.background_receive.until_quit", "settings.background_receive.always", "settings.background_sync", "settings.background_sync.help", "settings.background_sync.inbox", "settings.background_sync.all", "settings.unread_in_menu_bar", "settings.quit_to_menu_bar", "settings.quit_to_menu_bar.help", "settings.unread_on_app_icon", "settings.unread_on_app_icon.help", "settings.show_tray_icon", "settings.show_tray_icon.help", "settings.tray_appearance", "settings.tray_color", "settings.remote_images.auto", "settings.notifications", "settings.notify_new_mail", "settings.notify_preview", "settings.notify_preview.help", "settings.mail", "settings.thread_view", "settings.thread_view.help", "settings.thread_collapse", "settings.thread_collapse.help", "settings.thread_collapse_threshold", "settings.thread_collapse_threshold.help", "settings.collapse_quotes", "settings.collapse_quotes.help", "settings.proxy", "settings.proxy.foot", "settings.proxy.mode", "settings.proxy.system", "settings.proxy.off", "settings.proxy.system.settings", "settings.proxy.system.env", "settings.proxy.custom", "settings.proxy.url", "settings.proxy.url.help", "settings.proxy.bypass", "settings.proxy.user", "settings.proxy.password", "settings.proxy.password.clear"},
	"signatures":  {"settings.signatures", "settings.signatures.sub", "settings.signatures.new", "settings.signatures.foot", "settings.signatures.options", "settings.signatures.delimiter", "settings.signatures.delimiter.help", "settings.compose.format", "settings.compose.format.help", "settings.compose.format.html", "settings.compose.format.plain", "settings.compose.reply_in_kind", "settings.compose.reply_in_kind.help", "settings.signatures.empty.title", "settings.signatures.empty.desc", "settings.signatures.unused", "settings.account.basic", "settings.signature.name", "settings.signature.name.help", "settings.signature.content", "settings.account.signature.help", "settings.account.signature.html.help", "settings.signature.default", "settings.signature.default.foot", "settings.signature.using", "settings.signature.uses_none", "settings.signature.delete", "settings.signature.delete.row", "settings.signature.delete.unused"},
	"models":      {"settings.models", "settings.models.desc", "settings.models.add", "settings.models.usage", "settings.models.threshold", "settings.models.threshold.help", "settings.models.threshold.binary", "settings.models.use.gen", "settings.models.use.gen.desc", "settings.models.use.small", "settings.models.use.small.desc", "settings.models.use.judge", "settings.models.use.judge.desc", "settings.models.services", "settings.models.empty.title", "settings.models.empty.desc", "settings.models.local", "settings.models.files", "settings.models.files.foot", "settings.models.test", "settings.models.api_key", "settings.models.base_url", "settings.ai.tab.models"},
	"features":    {"settings.ai", "settings.ai.sub", "settings.summary", "settings.summary.off", "settings.summary.off.help", "settings.summary.open", "settings.summary.open.help", "settings.summary.arrive", "settings.summary.arrive.help", "settings.summary.backfill", "settings.summary.backfill.help", "settings.summary.backfill.go", "settings.quick_replies", "settings.quick_replies.help", "settings.rule_ai", "settings.rule_ai.help", "settings.app_deadlines", "settings.app_deadlines.help", "settings.app_deadlines.remove", "settings.language", "settings.reading_language", "settings.reading_language.help", "settings.reading_language.ui", "settings.reply_language", "settings.reply_language.help", "settings.reply_language.match", "settings.reply_language.reading", "settings.translator", "settings.translator.help", "settings.translator.model", "settings.no_translate", "settings.no_translate.help", "settings.no_translate.none"},
	"skills":      {"settings.extensions", "settings.ext.sec.skills", "settings.skills.sub", "settings.ext.builtin", "settings.ext.skill.wit_only"},
	"mcp":         {"settings.mcp", "settings.mcp.sub", "settings.ext.mcp.add", "settings.ext.mcp.empty"},
	"plugins":     {"settings.extensions", "settings.plugins", "settings.plugins.sub", "settings.ext.builtin", "settings.ext.install", "settings.ext.install.hint", "settings.ext.install.choose", "settings.ext.no_send", "settings.ext.browse", "settings.ext.browse.hint", "settings.ext.directory", "settings.ext.plugins.empty", "settings.ext.sec.installed", "settings.ext.sec.add"},
	"clients":     {"settings.ai.tab.apps", "settings.clients.sub", "settings.local_api", "settings.local_api.foot", "settings.local_api.connect", "settings.local_api.connect.help", "settings.local_api.path", "settings.local_api.on", "settings.local_api.help", "settings.local_api.send", "settings.local_api.send.help", "settings.local_api.send.off", "settings.local_api.send.confirm", "settings.local_api.send.direct", "settings.mcp_scope", "settings.mcp_scope.help", "settings.mcp_scope.sub", "settings.mcp_scope.all", "settings.mcp_scope.selected", "settings.mcp_scope.foot"},
	"labels":      {"settings.labels", "settings.labels.sub", "settings.labels.new", "settings.labels.list", "settings.labels.list.foot", "settings.labels.builtin", "settings.labels.no_desc", "settings.labels.display", "settings.labels.display.style", "settings.labels.display.style.help", "settings.labels.display.both", "settings.labels.display.icon", "settings.labels.display.text", "settings.labels.auto", "settings.labels.auto.on", "settings.labels.auto.on.help", "settings.labels.model", "settings.labels.model.help", "settings.labels.model.value", "settings.labels.model.go", "settings.labels.rescan", "settings.labels.rescan.sub", "settings.labels.rescan.range", "settings.labels.rescan.all_range", "settings.labels.rescan.mode", "settings.labels.rescan.missing", "settings.labels.rescan.missing.help", "settings.labels.rescan.redo", "settings.labels.rescan.redo.help", "settings.labels.rescan.start", "settings.labels.rescan.stop", "settings.labels.model.none", "settings.labels.rescan.no_model", "settings.notifications"},
	"rules":       {"settings.rules", "settings.rules.sub", "settings.rules.new", "settings.rules.empty", "settings.rules.empty.desc", "settings.rules.empty.wit", "settings.rules.list", "settings.rules.list.foot", "settings.rules.empty_trash", "settings.rules.templates", "settings.rules.templates.foot", "settings.rules.template.bill", "settings.rules.template.bill.desc", "settings.rules.template.newsletter", "settings.rules.template.newsletter.desc", "settings.rules.template.suspicious", "settings.rules.template.suspicious.desc", "settings.rules.template.forward", "settings.rules.template.forward.desc", "settings.rules.template.contract", "settings.rules.template.contract.desc", "settings.rules.template.reply", "settings.rules.template.reply.desc"},
	"storage":     {"settings.storage", "settings.storage.sub", "settings.storage.mailboxes", "settings.storage.mailboxes.foot", "settings.storage.computer", "settings.storage.computer.foot", "settings.storage.downloads", "settings.storage.downloads.help", "settings.storage.originals", "settings.storage.originals.help", "settings.storage.usage", "settings.storage.attachments", "settings.storage.folders", "settings.storage.senders", "settings.storage.largest", "settings.storage.analysis.start", "settings.storage.cleanup", "settings.ai_delete", "settings.ai_delete.help", "settings.ai_delete.off", "settings.ai_delete.confirm", "settings.ai_delete.allow", "settings.hold_days", "settings.hold_days.help", "settings.cleanup", "settings.cleanup.sub", "settings.cleanup.held", "settings.storage.held.view", "settings.cleanup.release", "settings.cleanup.row.none"},
	"masking":     {"settings.privacy", "settings.privacy.sub", "settings.keychain", "settings.keychain.checking", "settings.keychain.ok", "settings.masking", "settings.masking.on", "settings.masking.on.help", "settings.masking.foot", "settings.masking.recognition_model", "settings.masking.recognition_model.help", "settings.masking.recognition_model.missing", "settings.masking.cat.secrets", "settings.masking.cat.secrets.help", "settings.masking.cat.ids", "settings.masking.cat.ids.help", "settings.masking.cat.codes", "settings.masking.cat.codes.help", "settings.masking.cat.phones", "settings.masking.cat.phones.help", "settings.masking.cat.emails", "settings.masking.cat.emails.help", "settings.masking.cat.names", "settings.masking.cat.names.help", "settings.masking.cat.addresses", "settings.masking.cat.addresses.help", "settings.masking.cat.accounts", "settings.masking.cat.accounts.help", "settings.masking.action", "settings.masking.action.mask", "settings.masking.action.warn", "settings.masking.action.block", "settings.masking.custom", "settings.masking.custom.foot", "settings.masking.words", "settings.masking.words.help", "settings.masking.words.case", "settings.masking.words.whole", "settings.masking.words.whole.help", "settings.masking.rules", "settings.masking.rules.help", "settings.masking.allow", "settings.masking.allow.help", "settings.masking.save", "settings.masking.preview", "settings.masking.preview.help", "settings.masking.preview.source", "settings.masking.preview.sent", "settings.masking.log", "settings.masking.log.foot", "settings.masking.log.empty", "settings.masking.log.open"},
	"security":    {"settings.security", "settings.security.sub", "settings.security.warnings", "settings.security.warnings.help", "settings.security.verified", "settings.security.verified.help", "settings.security.ai", "settings.security.ai.help", "settings.security.rescan", "settings.security.rescan.sub", "settings.security.rescan.range", "settings.security.rescan.all_range", "settings.security.rescan.mode", "settings.security.rescan.missing", "settings.security.rescan.missing.help", "settings.security.rescan.redo", "settings.security.rescan.redo.help", "settings.security.rescan.start", "settings.security.rescan.busy", "settings.security.rescan.checking", "settings.security.rescan.stop"},
	"images":      {"settings.remote_images", "settings.remote_images.page.sub", "settings.remote_images.sub", "settings.remote_images.avatars", "settings.remote_images.mode", "settings.remote_images.mode.help", "settings.remote_images.auto", "settings.remote_images.trusted", "settings.remote_images.ask", "settings.remote_images.cache", "settings.remote_images.cache.help", "settings.remote_images.clear", "settings.remote_images.keep", "settings.remote_images.keep.help", "settings.remote_images.keep.forever", "settings.remote_images.keep.days", "settings.trusted", "settings.trusted.sub", "settings.trusted.none"},
	"simplelogin": {"settings.simplelogin", "settings.simplelogin.sub", "settings.simplelogin.enabled", "settings.simplelogin.enabled.help", "settings.simplelogin.key", "settings.simplelogin.key.help", "settings.simplelogin.key.kept", "settings.simplelogin.base_url", "settings.simplelogin.base_url.help", "settings.simplelogin.status", "settings.simplelogin.never", "settings.simplelogin.refreshed", "settings.simplelogin.refresh", "settings.simplelogin.foot", "settings.simplelogin.mailbox", "settings.simplelogin.mailbox.row", "settings.simplelogin.mailbox.help", "settings.simplelogin.mailbox.also", "settings.simplelogin.mailbox.only", "settings.simplelogin.mailbox.off", "settings.simplelogin.mailboxes", "settings.simplelogin.mailbox.account", "settings.simplelogin.mailbox.no_account", "settings.simplelogin.aliases", "settings.simplelogin.aliases.none", "settings.simplelogin.alias.counts", "settings.simplelogin.alias.switch", "settings.simplelogin.save", "settings.applerelay", "settings.applerelay.foot", "settings.applerelay.mailbox.help"},
	"network":     {"settings.network", "settings.network.sub", "settings.network.godwit", "settings.network.updates", "settings.network.updates.help", "settings.network.registry", "settings.network.registry.help", "settings.network.catalog", "settings.network.catalog.help", "settings.network.avatars", "settings.network.avatars.foot", "settings.network.gravatar", "settings.network.gravatar.help", "settings.network.favicons", "settings.network.favicons.help", "settings.network.bimi", "settings.network.bimi.help", "settings.network.elsewhere", "settings.network.foot", "settings.remote_images", "settings.remote_images.auto", "settings.remote_images.trusted", "settings.remote_images.ask", "settings.proxy", "settings.proxy.system", "settings.proxy.custom", "settings.proxy.off"},
	"blocked":     {"settings.blocked", "settings.blocked.sub", "settings.blocked.foot", "settings.blocked.none", "settings.blocked.remove"},
	"shortcuts":   {"settings.shortcuts", "settings.shortcuts.sub", "settings.shortcuts.list", "mail.action.archive", "settings.rules.action.archive", "mail.action.delete", "settings.shortcuts.toggle_read", "settings.shortcuts.toggle_star", "settings.shortcuts.move", "settings.shortcuts.extend", "settings.shortcuts.to_sidebar", "settings.shortcuts.sidebar", "settings.shortcuts.mailbox", "settings.shortcuts.to_list", "settings.shortcuts.message", "reader.reply", "reader.reply_all", "reader.save", "reader.print", "settings.shortcuts.window", "mail.compose", "mail.search", "shell.back", "shell.forward", "shell.nav.settings", "settings.heading", "settings.shortcuts.contacts_sync", "settings.shortcuts.search", "settings.shortcuts.search.move", "settings.shortcuts.search.open", "settings.shortcuts.search.actions", "settings.shortcuts.search.all", "settings.shortcuts.search.kind", "settings.shortcuts.search.ask", "settings.shortcuts.search.close"},
	"labs":        {"settings.labs", "settings.labs.sub", "settings.experimental_jmap", "settings.experimental_jmap.help", "settings.experimental_ews", "settings.experimental_ews.help", "settings.experimental_pop3", "settings.experimental_pop3.help", "settings.experimental_gmailapi", "settings.experimental_gmailapi.help"},
	"about":       {"settings.about", "settings.about.version", "settings.about.updates.check", "settings.about.upgrade", "settings.about.site", "settings.about.source", "settings.about.star", "settings.about.changelog", "settings.about.feedback", "settings.about.diagnostics", "settings.about.diagnostics.desc", "settings.about.diagnostics.copy", "settings.about.license"},
}

// searchHit is what the sidebar shows for a query: the app pages that match,
// and whether the accounts group does.
type searchHit struct {
	apps     []string
	accounts bool
	email    string // set when only accounts' emails matched: the sidebar lists those
}

func hasQuery(keys []string, q string) bool {
	for _, k := range keys {
		if strings.Contains(strings.ToLower(i18n.T(k)), q) {
			return true
		}
	}
	return false
}

// accountOptions are the labels of the account page's selects, formatted
// (最近 3 个月), which the index's keys cannot match.
func accountOptions() []string {
	var out []string
	for _, o := range rangeOptions() {
		out = append(out, o.Label)
	}
	for _, o := range purgeOptions() {
		out = append(out, o.Label)
	}
	return out
}

func (p *settingsPage) matching(query string) (m searchHit) {
	q := strings.ToLower(strings.TrimSpace(query))
	m.accounts = q == "" || hasQuery(settingsIndex["account"], q) ||
		slices.ContainsFunc(accountOptions(), func(l string) bool { return strings.Contains(strings.ToLower(l), q) })
	if !m.accounts && p.accountByEmail(q) != nil {
		m.accounts, m.email = true, q
	}
	for _, sec := range appSections {
		if q == "" || hasQuery(settingsIndex[sec], q) {
			m.apps = append(m.apps, sec)
		}
	}
	return
}

// accountByEmail is the first account whose email holds q, or nil.
func (p *settingsPage) accountByEmail(q string) *core.Account {
	if q == "" {
		return nil
	}
	for i, acc := range p.a.accounts {
		if accountMatches(acc, q) {
			return &p.a.accounts[i]
		}
	}
	return nil
}

// accountMatches reports whether a lowercased query is in the account's email or its sidebar name.
func accountMatches(acc core.Account, q string) bool {
	return strings.Contains(strings.ToLower(acc.Email), q) || strings.Contains(strings.ToLower(acc.Alias), q)
}

// searchField is the sidebar's 搜索设置 field; Enter opens the first match.
func (p *settingsPage) searchField() {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	var box ui.Element
	in := kit.Input(live.Sig(&p.query), kit.InputOpts{Placeholder: i18n.T("settings.search"), Flat: true, Leading: func() { kit.InputIcon("search") }, Box: &box})
	in.Label(i18n.T("settings.search"))
	bottom := th.Space(1.5)
	if splitChrome() {
		bottom = 0
	}
	box.Style(s.Width(s.Fill)).Style(s.Margin(0, 0, bottom, theme.RingWidth)).Style(s.Background(t.HoverTint))
	in.OnSubmit(func() {
		live.Sync()
		defer live.Bump()
		m := p.matching(p.query)
		switch {
		case m.accounts && len(p.a.accounts) > 0:
			acc := &p.a.accounts[0]
			if m.email != "" {
				acc = p.accountByEmail(m.email)
			}
			p.a.navigate(Route{Page: PageSettings, Settings: accountRoute(acc.ID)})
		case len(m.apps) > 0:
			p.a.navigate(Route{Page: PageSettings, Settings: m.apps[0]})
		}
	})
}
