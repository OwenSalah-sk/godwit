package app

import (
	"cmp"
	"context"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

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

// storageView is 空间占用 (ADR 0071): what each mailbox takes on its server
// and what Godwit keeps on this computer ("storage"), and one account's
// breakdown by folder, attachment kind, sender and message ("storage:<id>"),
// with the analysis that imports the mail the sync range left out.
type storageView struct {
	a       *App
	reports map[int64]core.StorageReport                                           // by account; absent until read
	reads   map[int64]int                                                          // by account, the reads started: an older read's answer, arriving late, is dropped
	cache   int64                                                                  // the attachments downloaded, all accounts; -1 until read
	archive int64                                                                  // the local archives' and POP3 accounts' originals; -1 until read
	poll    func()                                                                 // stops the next read of an analysis under way
	busy    bool                                                                   // a start or stop of the analysis runs
	read    func(ctx context.Context, accountID int64) (core.StorageReport, error) // tests swap it

	// The cleanup record (settings_cleanup.go).
	batches     []core.CleanupBatch
	records     map[int64]core.CleanupBatch // by batch: its messages, of those holding mail or open
	cleanupRead bool
	opened      map[int64]bool // the batches open on the record
	filter      string         // the record's tile: "", held, done or deleted
	release     cleanupRelease
	pick        undoPick
}

func newStorageView(a *App) *storageView {
	return &storageView{a: a, reports: map[int64]core.StorageReport{}, reads: map[int64]int{}, cache: -1, archive: -1, read: a.svc.StorageUsage,
		records: map[int64]core.CleanupBatch{}, opened: map[int64]bool{}}
}

const (
	storagePollEvery  = 2 * time.Second // an analysis's progress: each read counts the stored mail anew
	storageFolderRows = 7               // the folders a row each; the rest share one
)

func storageRoute(id int64) string { return "storage:" + strconv.FormatInt(id, 10) }

// account is the account whose breakdown the page sec is.
func (v *storageView) account(sec string) (core.Account, bool) {
	rest, ok := strings.CutPrefix(sec, "storage:")
	if !ok {
		return core.Account{}, false
	}
	id, _ := strconv.ParseInt(rest, 10, 64)
	for _, acc := range v.a.accounts {
		if acc.ID == id {
			return acc, true
		}
	}
	return core.Account{}, false
}

// mailboxes are the accounts with a server: a local archive is only on this computer.
func (v *storageView) mailboxes() (out []core.Account) {
	for _, acc := range v.a.accounts {
		if !isArchive(acc) {
			out = append(out, acc)
		}
	}
	return out
}

// load reads what the page sec shows: every mailbox's report and this
// computer's files, or one account's report.
func (v *storageView) load(sec string) {
	v.readCleanup()
	if sec == "cleanup" {
		return
	}
	if acc, ok := v.account(sec); ok {
		v.readReport(acc.ID)
		return
	}
	a := v.a
	for _, acc := range v.mailboxes() {
		v.readReport(acc.ID)
	}
	ids := make([]int64, len(a.accounts))
	for i, acc := range a.accounts {
		ids[i] = acc.ID
	}
	var cache, archive int64
	a.query(func(ctx context.Context) error {
		for _, id := range ids {
			n, err := a.svc.AttachmentCacheUsage(ctx, id)
			if err != nil {
				return err
			}
			m, err := a.svc.ArchiveUsage(ctx, id)
			if err != nil {
				return err
			}
			cache, archive = cache+n, archive+m
		}
		return nil
	}, func(err error) {
		if err != nil {
			a.toastErr(err)
			return
		}
		v.cache, v.archive = cache, archive
	})
}

// readReport reads the account's report, and again every storagePollEvery
// while its analysis runs on its page.
func (v *storageView) readReport(id int64) {
	a := v.a
	var r core.StorageReport
	v.reads[id]++
	n := v.reads[id]
	a.query(func(ctx context.Context) (err error) { r, err = v.read(ctx, id); return err }, func(err error) {
		if n != v.reads[id] {
			return
		}
		if err != nil {
			a.toastErr(err)
			return
		}
		v.reports[id] = r
		if v.poll != nil {
			v.poll()
		}
		if !r.Analysis.Running {
			return
		}
		route := storageRoute(id)
		v.poll = a.after(storagePollEvery, func() {
			if a.route.Page == PageSettings && a.route.Settings == route {
				v.readReport(id)
			}
		})
	})
}

// analyze starts (on) or stops the account's analysis.
func (v *storageView) analyze(id int64, on bool) {
	if v.busy {
		return
	}
	a := v.a
	v.busy = true
	a.do(func(ctx context.Context) error {
		if on {
			return a.svc.StartStorageAnalysis(ctx, id)
		}
		return a.svc.StopStorageAnalysis(ctx, id)
	}, func(err error) {
		v.busy = false
		if err != nil {
			a.toastErr(err)
		}
		v.readReport(id)
	})
}

// page is the page sec: an account's breakdown, the cleanup record, or the
// overview, with cleanup, its 清理 section.
func (v *storageView) page(sec string, cleanup func()) {
	if acc, ok := v.account(sec); ok {
		v.accountPage(acc)
		return
	}
	if sec == "cleanup" {
		v.cleanupPage()
		return
	}
	v.overview(cleanup)
}

// overview is 空间占用: a row per mailbox with its quota, each opening its
// breakdown, and the mail waiting to be deleted; 清理 (cleanup); then what
// Godwit keeps on this computer.
func (v *storageView) overview(cleanup func()) {
	pageHeading(pageName("storage"), i18n.T("settings.storage.sub"))
	var rows []func()
	for _, acc := range v.mailboxes() {
		rows = append(rows, func() { v.mailboxRow(acc) })
	}
	if h := v.held(0); h.n > 0 {
		rows = append(rows, func() { v.heldRow(h, true) })
	}
	if len(rows) > 0 {
		settingsSection(i18n.T("settings.storage.mailboxes"), i18n.T("settings.storage.mailboxes.foot"), rows...)
	}
	cleanup()
	local := []func(){sizeRow(i18n.T("settings.storage.downloads"), i18n.T("settings.storage.downloads.help"), v.cache)}
	if v.archive > 0 {
		local = append(local, sizeRow(i18n.T("settings.storage.originals"), i18n.T("settings.storage.originals.help"), v.archive))
	}
	settingsSection(i18n.T("settings.storage.computer"), i18n.T("settings.storage.computer.foot"), local...)
}

// mailboxRow is a mailbox on the overview: its mark, address, provider and
// quota, which a short bar and used / limit show at its end (warning from
// 90 %), or the size of its mail when the server reports no quota.
func (v *storageView) mailboxRow(acc core.Account) {
	c := ui.Current()
	a := v.a
	t, th := theme.Of(), ui.Untrack(c.Theme)
	r, ok := v.reports[acc.ID]
	desc := providerName(accountProvider(a, acc))
	if ok {
		desc += " · " + quotaLine(r.Quota)
	}
	storageLink(accountAddr(acc)+" · "+pageName("storage"), func() { a.navigate(Route{Page: PageSettings, Settings: storageRoute(acc.ID)}) }, func() {
		iconLabel(func() { a.accountIcon(acc, theme.MarkSm) }, accountAddr(acc), desc)
		q := r.Quota
		switch {
		case !ok:
			kit.Text("…", t.Text.Sm).Style(style.TextColor(t.Muted))
		case q == nil || q.Limit <= 0:
			sizeText(r.Bytes)
		default:
			bar, text := t.Primary, t.Foreground
			if nearlyFull(q) {
				bar, text = t.Attention, t.WarningText
			}
			kit.Meter([]kit.MeterPart{{Value: float32(q.Used), Color: bar}}, float32(q.Limit), i18n.T("settings.storage.usage")).
				Style(style.Width(th.Space(30)), style.Height(th.Space(1)), style.NoShrink(true))
			kit.Text(quotaText(q.Used, q.Limit), t.Text.Sm).Style(style.TextColor(text), style.NoShrink(true))
		}
	})
}

// accountPage is an account's breakdown: a heading that sums it up, the
// quota by folder and the analysis, the attachments by kind, the folders,
// the senders and the messages that take the most.
func (v *storageView) accountPage(acc core.Account) {
	r, ok := v.reports[acc.ID]
	if !ok {
		pageHeading(accountAddr(acc), i18n.T("settings.storage.loading"))
		return
	}
	pageHeading(accountAddr(acc), storageSummary(r))
	v.usageSection(acc, r)
	if r.Messages == 0 {
		return
	}
	attachmentsSection(r)
	foldersSection(r)
	var senders []func()
	for _, u := range r.Senders {
		desc := i18n.Plural("mail.message_count", u.Messages)
		if u.Name != "" {
			desc = u.Address + " · " + desc
		}
		senders = append(senders, sizeRow(cmp.Or(u.Name, u.Address), desc, u.Bytes))
	}
	if len(senders) > 0 {
		settingsSection(i18n.T("settings.storage.senders"), "", senders...)
	}
	var largest []func()
	for _, m := range r.Largest {
		largest = append(largest, func() { v.largestRow(m) })
	}
	if len(largest) > 0 {
		settingsSection(i18n.T("settings.storage.largest"), "", largest...)
	}
}

// usageSection is 邮箱用量: the quota used (or, without one, the size of the
// mail), a bar of it by folder with its legend, and the analysis.
func (v *storageView) usageSection(acc core.Account, r core.StorageReport) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	parts := usageParts(r)
	var counted int64
	meter := make([]kit.MeterPart, len(parts))
	for i, p := range parts {
		counted += p.bytes
		meter[i] = kit.MeterPart{Value: float32(p.bytes), Color: p.color}
	}
	head, of, left, leftColor, total := formatBytes(r.Bytes), i18n.T("settings.storage.no_quota"), "", t.Muted, counted
	if q := r.Quota; q != nil && q.Limit > 0 {
		head, of = formatBytes(q.Used), i18n.Tf("settings.storage.quota.used", roundBytes(q.Limit))
		left, total = i18n.Tf("settings.storage.quota.left", formatBytes(max(0, q.Limit-q.Used))), max(q.Limit, counted)
		if nearlyFull(q) {
			leftColor = t.WarningText
		}
	}
	rows := []func(){func() {
		ui.Column().Style(style.Width(style.Fill), style.Gap(th.Space(3)), style.Padding(th.Space(4))).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Gap(th.Space(2)), style.Align(style.Baseline)).Children(func() {
				kit.Text(head, t.Text.Xl).Style(style.FontWeight(600))
				kit.Text(of, t.Text.Sm).Style(style.TextColor(t.Muted)).Style(style.Grow(1), style.Shrink(1))
				if left != "" {
					kit.Text(left, t.Text.Sm).Style(style.TextColor(leftColor))
				}
			})
			if total > 0 {
				kit.Meter(meter, float32(total), i18n.T("settings.storage.usage"))
			}
			ui.Row().Style(style.Wrap(true), style.Gap(th.Space(4))).Children(func() {
				for _, p := range parts {
					ui.Row().Style(style.Gap(th.Space(1.5)), style.Align(style.Center)).Children(func() {
						kit.Dot(p.color, theme.LegendDot)
						kit.Text(p.name, t.Text.Xs)
						kit.Text(formatBytes(p.bytes), t.Text.Xs).Style(style.TextColor(t.Muted))
					})
				}
			})
		})
	}}
	if h := v.held(acc.ID); h.n > 0 {
		rows = append(rows, func() { v.heldRow(h, false) })
	}
	if !isArchive(acc) && acc.Receiving.Protocol != auth.POP3 { // their mail is all on this computer
		rows = append(rows, func() { v.analysisRow(acc, r) })
	}
	settingsSection(i18n.T("settings.storage.usage"), "", rows...)
}

// analysisRow is the analysis of all the account's mail: that only the mail
// synced is counted, with 分析全部邮件; while it runs, the folder it is in
// and the mail imported, with 停止; done, when it finished.
func (v *storageView) analysisRow(acc core.Account, r core.StorageReport) {
	an := r.Analysis
	switch {
	case an.Running:
		label := i18n.T("settings.storage.analysis.starting")
		if an.Folder != "" {
			label = i18n.Tf("settings.storage.analysis.running", folderLabel(r.Folders, an.Folder), an.Loaded)
		}
		settingRow(label, i18n.T("settings.storage.analysis.running.help"), func() ui.Element {
			c := ui.Current()
			ui.Row().Style(style.Gap(ui.Untrack(c.Theme).Space(3)), style.Align(style.Center)).Children(func() {
				kit.Spinner()
				rowButton(i18n.T("settings.storage.analysis.stop"), kit.Outline, v.busy).OnClick(func() { defer live.Bump(); v.analyze(acc.ID, false) })
			})
			return ui.Element{}
		})
	case !an.Done.IsZero():
		settingRow(i18n.T("settings.storage.analysis.done"), i18n.Tf("settings.storage.analysis.updated", v.when(an.Done)), func() ui.Element { return ui.Element{} })
	default:
		settingRow(i18n.T("settings.storage.analysis.partial"), i18n.T("settings.storage.analysis.partial.help"), func() ui.Element {
			rowButton(i18n.T("settings.storage.analysis.start"), kit.Outline, v.busy).OnClick(func() { defer live.Bump(); v.analyze(acc.ID, true) })
			return ui.Element{}
		})
	}
}

// when is how long ago t was, within a day; its date before.
func (v *storageView) when(t time.Time) string {
	now := v.a.clock.Now()
	if now.Sub(t) < 24*time.Hour {
		return v.a.ago(t)
	}
	return i18n.FormatDate(t, now)
}

// largestRow is one of the largest messages, opening it in the reader.
func (v *storageView) largestRow(m core.LargeMessage) {
	subject := cmp.Or(m.Subject, i18n.T("mail.no_subject"))
	var meta []string
	if m.From != "" {
		meta = append(meta, m.From)
	}
	if m.Date.Unix() > 0 {
		meta = append(meta, i18n.FullDate(m.Date))
	}
	if m.Attachments > 0 {
		meta = append(meta, i18n.Plural("reader.attachments.count", m.Attachments))
	}
	storageLink(subject, func() { v.a.OpenMessage(m.ID) }, func() {
		rowText(subject, strings.Join(meta, " · "))
		sizeText(m.Bytes)
	})
}

// attachmentsSection is 附件: their total and share of the mail, then a row per kind.
func attachmentsSection(r core.StorageReport) {
	share := ""
	if r.Bytes > 0 {
		pct := min(100, int(math.Round(float64(r.AttachmentBytes)*100/float64(r.Bytes))))
		share = i18n.Tf("settings.storage.attachments.share", pct, formatBytes(max(0, r.Bytes-r.AttachmentBytes)))
	}
	rows := []func(){func() {
		settingRow(i18n.Tf("settings.storage.attachments.total", formatBytes(r.AttachmentBytes)), share, func() ui.Element { return ui.Element{} })
	}}
	for _, k := range r.Attachments {
		rows = append(rows, sizeRow(kindName(k.Kind), i18n.Tf("settings.storage.kind.count", k.Files, k.Messages), k.Bytes))
	}
	settingsSection(i18n.T("settings.storage.attachments"), i18n.T("settings.storage.attachments.foot"), rows...)
}

// foldersSection is 文件夹: the folders with mail in their order, the
// largest storageFolderRows a row each and the others in one.
func foldersSection(r core.StorageReport) {
	var full []core.FolderUsage
	for _, f := range r.Folders {
		if f.Messages > 0 {
			full = append(full, f)
		}
	}
	top := map[int64]bool{}
	if len(full) > storageFolderRows+1 { // one folder in a row of its own takes no more room than in the rest's
		big := slices.Clone(full)
		slices.SortStableFunc(big, func(a, b core.FolderUsage) int { return cmp.Compare(b.Bytes, a.Bytes) })
		for _, f := range big[:storageFolderRows] {
			top[f.FolderID] = true
		}
	}
	var rows []func()
	var rest core.FolderUsage
	restN := 0
	for _, f := range full {
		if len(top) > 0 && !top[f.FolderID] {
			rest.Messages, rest.Bytes, restN = rest.Messages+f.Messages, rest.Bytes+f.Bytes, restN+1
			continue
		}
		rows = append(rows, sizeRow(folderName(core.Folder{Name: f.Name, Role: f.Role}), i18n.Plural("mail.message_count", f.Messages), f.Bytes))
	}
	if restN > 0 {
		rows = append(rows, sizeRow(i18n.Plural("settings.storage.folders.rest", restN), i18n.Plural("mail.message_count", rest.Messages), rest.Bytes))
	}
	if len(rows) > 0 {
		settingsSection(i18n.T("settings.storage.folders"), "", rows...)
	}
}

// usagePart is a part of an account's mail on 邮箱用量's bar and legend.
type usagePart struct {
	name  string
	bytes int64
	color style.Color
}

// usageParts are the account's mail by where it is: 收件箱, 已发送, 归档,
// 废纸篓和垃圾邮件, and the rest as 其他 (Gmail's mail under its labels only
// too, each message once); then, under a quota, what the server counts and
// the stored mail does not (mail not imported yet, a Gmail account's Drive).
// Empty parts are left out.
func usageParts(r core.StorageReport) []usagePart {
	t := theme.Of()
	by := map[string]int64{}
	for _, f := range r.Folders {
		by[f.Role] += f.Bytes
	}
	bin := by["trash"] + by["junk"]
	named := by["inbox"] + by["sent"] + by["archive"] + bin
	parts := []usagePart{
		{i18n.T("mail.folder.inbox"), by["inbox"], t.Label("blue").Dot},
		{i18n.T("mail.folder.sent"), by["sent"], t.Label("violet").Dot},
		{i18n.T("mail.folder.archive"), by["archive"], t.Label("teal").Dot},
		{i18n.T("settings.storage.bin"), bin, t.Label("orange").Dot},
		{i18n.T("settings.storage.other"), r.Bytes - named, t.Muted},
	}
	if q := r.Quota; q != nil {
		parts = append(parts, usagePart{i18n.T("settings.storage.uncounted"), q.Used - max(named, r.Bytes), t.Idle})
	}
	return slices.DeleteFunc(parts, func(p usagePart) bool { return p.bytes <= 0 })
}

// storageSummary is an account's breakdown in a sentence: the attachment
// kinds that take the most when attachments are half the mail or more, else
// the folder that does.
func storageSummary(r core.StorageReport) string {
	att := r.Attachments
	switch {
	case r.Messages == 0:
		return i18n.T("settings.storage.sum.empty")
	case r.AttachmentBytes*2 >= r.Bytes && len(att) >= 2:
		return i18n.Tf("settings.storage.sum.attachments2", formatBytes(r.AttachmentBytes), kindName(att[0].Kind), formatBytes(att[0].Bytes), kindName(att[1].Kind), formatBytes(att[1].Bytes))
	case r.AttachmentBytes*2 >= r.Bytes && len(att) == 1:
		return i18n.Tf("settings.storage.sum.attachments1", formatBytes(r.AttachmentBytes), kindName(att[0].Kind), formatBytes(att[0].Bytes))
	}
	var most core.FolderUsage
	for _, f := range r.Folders {
		if f.Bytes > most.Bytes && f.Role != "all" && f.Role != "flagged" { // Gmail's All Mail and Starred hold mail of the others
			most = f
		}
	}
	return i18n.Tf("settings.storage.sum.folder", formatBytes(r.Bytes), folderName(core.Folder{Name: most.Name, Role: most.Role}), formatBytes(most.Bytes))
}

// kindKeys name the attachment kinds of core.AttachmentUsage.
var kindKeys = map[string]string{"video": "settings.storage.kind.video", "image": "settings.storage.kind.image",
	"document": "settings.storage.kind.document", "archive": "settings.storage.kind.archive", "other": "settings.storage.other"}

func kindName(kind string) string { return i18n.T(cmp.Or(kindKeys[kind], kindKeys["other"])) }

// folderLabel is the folder named name (the server's name) as the UI names it.
func folderLabel(fs []core.FolderUsage, name string) string {
	if i := slices.IndexFunc(fs, func(f core.FolderUsage) bool { return f.Name == name }); i >= 0 {
		return folderName(core.Folder{Name: name, Role: fs[i].Role})
	}
	return name
}

// quotaLine is a mailbox's quota in a few words: what is left, nearly full,
// or that the server reports none.
func quotaLine(q *core.Quota) string {
	switch {
	case q == nil || q.Limit <= 0:
		return i18n.T("settings.storage.no_quota")
	case nearlyFull(q):
		return i18n.Tf("settings.storage.quota.full", formatBytes(max(0, q.Limit-q.Used)))
	}
	return i18n.Tf("settings.storage.quota.left", formatBytes(q.Limit-q.Used))
}

func nearlyFull(q *core.Quota) bool { return q.Used*10 >= q.Limit*9 }

// quotaText is used of limit as the design writes it, 14.5 / 15 GB: the
// unit once when both have it.
func quotaText(used, limit int64) string {
	u, l := formatBytes(used), roundBytes(limit)
	if num, unit, ok := strings.Cut(u, " "); ok && strings.HasSuffix(l, " "+unit) {
		return num + " / " + l
	}
	return u + " / " + l
}

// roundBytes is formatBytes without a .0: a quota is a round number, 15 GB.
func roundBytes(n int64) string { return strings.Replace(formatBytes(n), ".0 ", " ", 1) }

// sizeRow is a card row of a label, a muted line under it and n bytes at
// its end ("…" for -1, not read yet).
func sizeRow(label, desc string, n int64) func() {
	return func() {
		settingRow(label, desc, func() ui.Element { sizeText(n); return ui.Element{} })
	}
}

// sizeText is n bytes at a row's end, "…" for -1.
func sizeText(n int64) {
	text := "…"
	if n >= 0 {
		text = formatBytes(n)
	}
	kit.Text(text, theme.Of().Text.Sm).Style(style.NoShrink(true))
}

// rowText is a row's label with a muted line under it, as settingRow's.
func rowText(label, desc string) {
	c := ui.Current()
	t := theme.Of()
	ui.Column().Style(style.Grow(1), style.Shrink(1), style.Gap(ui.Untrack(c.Theme).Space(0.5))).Children(func() {
		kit.Text(label, t.Text.Sm).Style(style.SingleLine(true))
		if desc != "" {
			kit.Text(desc, t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.SingleLine(true))
		}
	})
}

// storageLink is a card row named name that opens what it shows: body, then a chevron.
func storageLink(name string, open func(), body func()) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	kit.Pressable(kit.PressableOpts{OnClick: func() { defer live.Bump(); open() }}).
		Style(style.Width(style.Fill), style.MinHeight(th.Space(12)), style.Padding(th.Space(2), th.Space(4)), style.Gap(th.Space(3)), style.Align(style.Center), style.Radius(0)).
		Label(name).Children(func() {
		body()
		ui.Icon(icons.Get("chevron-right")).Style(style.Width(theme.Icon), style.Height(theme.Icon), style.NoShrink(true), style.TextColor(t.Muted))
	})
}
