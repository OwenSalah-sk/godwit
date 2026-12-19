package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/ai"
	gomail "github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/richtext"
	"github.com/godwit-email/godwit/internal/theme"
)

// The AI of the reader, per message: every expanded message gets its
// summary and plugin cards and can be translated; the header's Summary,
// Translate and skill menu act on the newest one, which alone gets quick
// replies. ponytail: r.ai keeps every message read this session; evict the
// oldest if memory ever matters.

// aiRun is a skill's or action's output, streamed in on the UI thread, with
// the model and target language it ran with.
type aiRun struct {
	text, model, lang string
	doc               richtext.Doc // a plugin action's HTML output
	markdown          *markdown.Options
	translations      map[string]string
	subject           string
	err               error
	running, done     bool
	target            core.Target // what it ran on
}

// fetch is a read for the reader: done once it succeeded; a failure keeps
// err for a retry. at is the session of the last attempt, by its visit:
// the fetch outlives sessions, so it must not hold one.
type fetch[T any] struct {
	latest // only the newest read lands
	v      T
	done   bool
	err    error
	at     uint64
}

// fetchInto reads into f unless it is read, being read, or (without force)
// was tried during this visit. failed, if set, hears a failure.
// restart forgets what was read and drops a read in flight, so the next
// fetchInto reads afresh.
func (f *fetch[T]) restart() {
	f.Stop()
	f.done = false
}

func fetchInto[T any](r *reader, f *fetch[T], force bool, get func(context.Context) (T, error), failed func(error)) {
	if f.done || f.loading && f.at == r.visit || !force && f.at == r.visit {
		return
	}
	s, ctx := r.session, r.aiContext() // stopAI cancels it; a restart does not
	f.at, f.err = s.visit, nil

	var v T
	f.Run(r.p.a, func(context.Context) (err error) {
		v, err = get(ctx)
		return err
	}, func(err error) {
		if !r.has(s) {
			return
		}
		if err != nil {
			f.err = err
			if failed != nil {
				failed(err)
			}
			return
		}
		f.v, f.done = v, true
	})
}

// msgAI is the AI state of one message.
type msgAI struct {
	summary     *aiRun
	sumShown    *bool // the Summary action's choice; nil follows Settings.SummaryMode
	translation *aiRun
	showTr      bool // the translation was asked to show
	result      *aiResult
	cards       fetch[[]core.Card]
	tags        fetch[[]core.Tag]
	quick       fetch[[]core.QuickReply]
	gist        fetch[string]
}

// aiResult is the closable card of a skill or action run from the menu.
type aiResult struct {
	title string
	run   *aiRun
}

// egressAsk is an action whose plugin wants to send data out.
type egressAsk struct {
	id, title string
	msgID     int64
	plugin    string
	hosts     []string
}

func (r *reader) state(id int64) *msgAI {
	s := r.ai[id]
	if s == nil {
		s = &msgAI{}
		r.ai[id] = s
	}
	return s
}

// aiReady reports whether a default model is set: the skill menu's skills need it.
func (r *reader) aiReady() bool { return r.p.a.settings.DefaultModel != "" }

// taskReady reports whether core resolves a model for the reader task:
// "summarize", "translate" or "" for quick replies (App.taskModels).
func (r *reader) taskReady(task string) bool { return r.p.a.taskModels[task] }

// modelOf is a model reference (service/model) without its service.
func modelOf(ref string) string {
	if _, m, ok := strings.Cut(ref, "/"); ok {
		return m
	}
	return ref
}

// modelLabel drops the empty model slot that ends a label until the run
// reports its model.
func modelLabel(s string) string { return strings.TrimSuffix(s, " · ") }

// readingLang is the language mail is translated into.
func (r *reader) readingLang() string {
	st := r.p.a.settings
	return cmp.Or(st.ReadingLanguage, st.UILanguage, r.p.a.sysLang, "en")
}

// shortLang names a reading language in the UI's language, briefly: 中文, not 简体中文.
func shortLang(tag string) string {
	base, _, _ := strings.Cut(strings.ToLower(tag), "-")
	switch base {
	case "de", "en", "es", "fr", "it", "ja", "ko", "nl", "pl", "pt", "ru", "tr", "vi", "zh":
		return i18n.T("reader.lang." + base)
	}
	return i18n.T("reader.lang.en")
}

// summaryShown reports whether a message's summary shows: with a model,
// as the Summary action chose, else as Settings.SummaryMode says.
func (r *reader) summaryShown(st *msgAI) bool {
	if !r.taskReady("summarize") {
		return false
	}
	if st.sumShown != nil {
		return *st.sumShown
	}
	return !r.noAutoSummary && summaryOnOpen(r.p.a.settings)
}

// summaryOnOpen is whether 邮件总结 summarizes mail as it opens: any level but 关.
func summaryOnOpen(st core.Settings) bool {
	return st.SummaryMode == core.SummaryOpen || st.SummaryMode == core.SummaryArrive
}

// trShown reports whether a message shows its translation: asked for, and
// into the current reading language.
func (r *reader) trShown(st *msgAI) bool {
	return st.showTr && st.translation != nil && st.translation.lang == r.readingLang()
}

// translatedSubject is the subject translation of the newest message shown
// in the header, when the translation run supplied one.
func (r *reader) translatedSubject() string {
	m, ok := r.last()
	if !ok {
		return ""
	}
	st := r.ai[m.ID]
	if st == nil || !r.trShown(st) || st.translation == nil {
		return ""
	}
	return st.translation.subject
}

// aiContext is the context of the session's AI work.
func (r *reader) aiContext() context.Context {
	if r.aiCtx == nil {
		r.aiCtx, r.aiStop = context.WithCancel(r.p.a.ctx)
	}
	return r.aiCtx
}

// stopAI cancels the session's AI work, as it goes, and forgets unfinished
// runs, so coming back starts them again; the menu is read again then too.
// What the session still starts runs cancelled.
func (r *reader) stopAI() {
	if r.aiStop == nil {
		r.aiCtx, r.aiStop = context.WithCancel(r.p.a.ctx)
	}
	r.aiStop()
	for _, s := range r.ai {
		if s.summary != nil && s.summary.running {
			s.summary, s.sumShown = nil, nil // the next Summary click runs it again
		}
		if s.translation != nil && s.translation.running {
			s.translation, s.showTr = nil, false
		}
		if s.result != nil && s.result.run.running {
			s.result = nil
		}
	}
	r.skills.done, r.actions.done = false, false
}

// startFor starts what an expanded message shows by itself: its summary
// (Settings.SummaryMode with a model; the newest only, the one a thread shows)
// and its plugin cards. Each runs once.
func (r *reader) startFor(id int64) {
	st := r.state(id)
	if last, _ := r.last(); id == last.ID && r.taskReady("summarize") && !r.noAutoSummary && summaryOnOpen(r.p.a.settings) && st.summary == nil {
		st.summary = r.summarize(id)
	}
	r.loadCards(id, false)
	r.loadTags(id, false)
}

func (r *reader) loadCards(id int64, force bool) {
	get := r.cardsFn
	fetchInto(r, &r.state(id).cards, force, func(ctx context.Context) ([]core.Card, error) { return get(ctx, id) }, nil)
}

func (r *reader) loadTags(id int64, force bool) {
	get := r.tagsFn
	fetchInto(r, &r.state(id).tags, force, func(ctx context.Context) ([]core.Tag, error) { return get(ctx, id) }, nil)
}

// reloadPluginParts reads the open messages' cards and tags again, as a
// plugin was switched, installed or removed.
func (r *reader) reloadPluginParts() {
	ids := maps.Clone(r.open)
	if m, ok := r.last(); ok {
		ids[m.ID] = true // its tags follow the subject even while it is folded
	}
	for id := range ids {
		if st := r.ai[id]; st != nil {
			st.cards.restart()
			st.tags.restart()
		}
		r.loadCards(id, true)
		r.loadTags(id, true)
	}
}

// gist is a folded message's one-line gist, asked for as its row shows (the
// small model, under Settings.SummaryMode): "" until it comes, and when it
// fails or there is no model, so the row keeps the start of its text.
func (r *reader) gist(id int64) string {
	if !r.taskReady("") || r.noAutoSummary || !summaryOnOpen(r.p.a.settings) {
		return ""
	}
	st, get := r.state(id), r.gistFn
	fetchInto(r, &st.gist, false, func(ctx context.Context) (string, error) { return get(ctx, id) }, nil)
	return st.gist.v
}

func (r *reader) loadQuick(id int64, force bool) {
	get := r.quickFn
	fetchInto(r, &r.state(id).quick, force, func(ctx context.Context) ([]core.QuickReply, error) { return get(ctx, id) }, nil)
}

// startAI, once the thread is read, starts the AI of the expanded messages,
// the reply target's quick replies, and reads the skill menu's two sources.
func (r *reader) startAI() {
	m, ok := r.last()
	if !ok {
		return
	}
	// A summary kept from the message read alone is not its thread's, nor the
	// other way round: it runs again on what the reader shows now.
	if st := r.ai[m.ID]; st != nil && st.summary != nil && st.summary.target != r.summaryTarget(m.ID) {
		st.summary = nil
	}
	for id := range r.open {
		r.startFor(id)
	}
	if target, ok := r.replyTarget(); ok && r.taskReady("") && !r.noAutoSummary && r.p.a.settings.QuickReplies {
		r.loadQuick(target.ID, false)
	}
	r.loadSkills(false)
	a, actions := r.p.a, r.actionsFn
	fetchInto(r, &r.actions, false, func(ctx context.Context) ([]core.ActionInfo, error) {
		return actions(ctx, "message")
	}, a.toastErr)
}

func (r *reader) loadSkills(force bool) {
	skills := r.skillsFn
	fetchInto(r, &r.skills, force, func(ctx context.Context) ([]core.SkillInfo, error) {
		sks, err := skills(ctx)
		return slices.DeleteFunc(sks, func(s core.SkillInfo) bool {
			return !s.Enabled || !slices.Contains(s.On, "message") || s.Name == "summarize" || s.Name == "translate"
		}), err
	}, r.p.a.toastErr)
}

// stream runs skill on a message; its text streams into the run returned,
// labelled with the model the run reports in its context event.
func (r *reader) stream(id int64, skill string) *aiRun {
	return r.streamOn(core.Target{Kind: "message", ID: id, PreserveHTML: skill == "translate"}, skill)
}

// summarize runs the summary the newest message id shows (summaryTarget).
func (r *reader) summarize(id int64) *aiRun { return r.streamOn(r.summaryTarget(id), "summarize") }

// summaryTarget is what the newest message id's summary is of: in a thread of
// more than one, the thread (its digest, ParseThreadDigest), else the message.
func (r *reader) summaryTarget(id int64) core.Target {
	if len(r.msgs) > 1 {
		return core.Target{Kind: "thread", ID: r.key[0]}
	}
	return core.Target{Kind: "message", ID: id}
}

// streamOn runs skill on t, its output streaming into the run it returns.
func (r *reader) streamOn(t core.Target, skill string) *aiRun {
	a, ctx, start := r.p.a, r.aiContext(), r.runSkill
	run := &aiRun{running: true, lang: r.readingLang(), markdown: &markdown.Options{OnLink: a.openLink}, target: t}
	if skill == "translate" {
		run.markdown = nil
	}
	a.do(func(context.Context) error {
		ch, err := start(ctx, skill, t)
		if err != nil {
			return err
		}
		for ev := range ch {
			switch ev.Kind {
			case "context":
				model := modelOf(ev.Model)
				a.onUI(func() { run.model = model })
			case "text":
				s := ev.Text
				translations := ev.Translations
				a.post(func() {
					if a.ctx.Err() != nil {
						return
					}
					// The first text changes the panel's shape (a Page remakes it); the
					// rest only reaches the bindings, or each chunk would remake the
					// message's head and the body under it would jump.
					first := run.text == ""
					run.text += s
					if translations != nil {
						run.translations = translations
					}
					if ev.Subject != "" {
						run.subject = ev.Subject
					}
					if first {
						live.Bump()
					} else {
						live.Typed()
					}
				})
			case "error":
				if ev.Err != nil {
					return ev.Err
				}
				return errors.New(skill + " failed")
			}
		}
		return ctx.Err()
	}, func(err error) {
		run.running, run.err, run.done = false, err, err == nil
	})
	return run
}

// toggleSummary shows or hides the newest message's summary, running it
// when it has none.
func (r *reader) toggleSummary() {
	m, ok := r.last()
	if !ok {
		return
	}
	st := r.state(m.ID)
	on := !r.summaryShown(st)
	st.sumShown = &on
	if on && (st.summary == nil || st.summary.err != nil) {
		st.summary = r.summarize(m.ID)
	}
}

// toggleTranslate shows a message translated into the reading language
// (translating it again when that changed), or its original again.
func (r *reader) toggleTranslate(id int64) {
	st := r.state(id)
	if r.trShown(st) {
		st.showTr = false
		return
	}
	st.showTr = true
	if tr := st.translation; tr == nil || tr.err != nil || tr.lang != r.readingLang() {
		st.translation = r.stream(id, "translate")
	}
}

// 菜单中的 Skill 按声明的输出方式交给 Wit，或在阅读器内显示。
func (r *reader) runMenuSkill(sk core.SkillInfo) {
	if m, ok := r.last(); ok {
		if sk.Output == "wit" {
			r.p.a.askWit("/"+sk.Name, m)
			return
		}
		r.state(m.ID).result = &aiResult{title: sk.Label(), run: r.stream(m.ID, sk.Name)}
	}
}

// runAction runs a plugin action on a message. A plugin that may send data
// out asks first; its result shows in the result card. A draft it returns
// opens in a compose window even when the reader has moved on since: an
// action is a command, so switching mail does not cancel it as it does the
// reader's AI work.
func (r *reader) runAction(id, title string, msgID int64, approve bool) {
	a, s, ctx := r.p.a, r.session, r.p.a.ctx
	st := r.state(msgID)
	res := &aiResult{title: title, run: &aiRun{running: true}}
	st.result = res
	var out core.ActionResult
	var doc richtext.Doc
	a.do(func(context.Context) (err error) {
		out, err = a.svc.RunAction(ctx, id, core.Target{Kind: "message", ID: msgID}, core.RunActionOptions{ApproveEgress: approve})
		if err == nil && out.HTML != "" {
			doc, _ = richtext.FromMailHTML(out.HTML, richtext.DefaultLimits) // the Service sanitized it
		}
		return err
	}, func(err error) {
		a.mailWritten() // an action may flag or move mail
		run := res.run
		run.running = false
		current := r.has(s) && st.result == res

		if err == nil && out.DraftID != 0 {
			if current {
				st.result = nil
			}
			a.plat.OpenCompose(out.DraftID)
			return
		}
		if !current {
			return
		}
		var ask *core.EgressApprovalRequired
		switch {
		case errors.As(err, &ask):
			st.result = nil
			r.egress, r.egressDlg = egressAsk{id: id, title: title, msgID: msgID, plugin: ask.Plugin, hosts: ask.Hosts}, true
		case err != nil:
			run.err = err
		case out.Text == "" && out.HTML == "":
			st.result = nil
		default:
			run.text, run.doc, run.done = out.Text, doc, true
		}
	})
}

// quickReply opens a reply draft starting with q in a compose window, even
// when the reader has moved on since.
func (r *reader) quickReply(msgID int64, q core.QuickReply) {
	a := r.p.a
	var id int64
	a.do(func(ctx context.Context) error {
		d, err := a.svc.DraftFromQuickReply(ctx, msgID, q)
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

// aiTools are the header's Summary, Translate and skill menu, for the newest
// message.
func (r *reader) aiTools() {
	out := kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeSm}
	m, _ := r.last()
	st := r.state(m.ID)
	t := theme.Of()
	// aiButton is a small ghost; on, it keeps the hover fill. It shows icon
	// before label; a menu's shows a chevron after it.
	aiButton := func(icon, label string, on, menu bool) ui.Element {
		b := kit.ButtonFrame(out).Label(label)
		if on {
			b.Style(style.Background(t.HoverTint))
		}
		return b.Children(func() {
			if icon != "" {
				ui.Icon(icons.Get(icon)).Style(style.Width(theme.IconSm), style.Height(theme.IconSm))
			}
			ui.Text(label)
			if menu {
				ui.Icon(icons.Get("chevron-down")).Style(style.Width(theme.IconSm), style.Height(theme.IconSm)).Style(style.TextColor(t.Muted))
			}
		})
	}
	if r.taskReady("summarize") {
		aiButton("file-text", i18n.T("reader.ai.summarize"), r.summaryShown(st) && st.summary != nil, false).OnClick(live.H(r.toggleSummary))
	}
	if r.taskReady("translate") {
		aiButton("languages", i18n.T("reader.ai.translate"), r.trShown(st), false).OnClick(func() { defer live.Bump(); r.toggleTranslate(m.ID) })
	}
	var skills []core.SkillInfo
	if r.aiReady() {
		skills = r.skills.v
	}
	actions := r.actions.v
	if len(skills) == 0 && len(actions) == 0 {
		return
	}
	aiButton("", i18n.T("reader.ai.more_skills"), false, true).Menu(func(menu *ui.Menu) {
		for _, sk := range skills {
			menu.Item(sk.Label()).Icon(menuIcon(cmp.Or(sk.Icon, "sparkles"))).OnClick(func() {
				defer live.Bump()
				r.runMenuSkill(sk)
			})
		}
		if len(skills) > 0 && len(actions) > 0 {
			menu.Separator()
		}
		for _, act := range actions {
			label := cmp.Or(act.Label.For(i18n.Language()), act.ID)
			menu.Item(label).OnClick(func() {
				defer live.Bump()
				r.runAction(act.ID, label, m.ID, false)
			})
		}
	})
}

// aiArea shows above a message's body: its summary, the menu's result and
// the translation's notice.
func (r *reader) aiArea(m core.MessageSummary) {
	c := ui.Current()
	st := r.ai[m.ID]
	if st == nil {
		return
	}
	t, th := theme.Of(), ui.Untrack(c.Theme)
	if len(r.msgs) == 1 { // a thread's shows under its subject (summaryPanel)
		r.summaryPanel(m)
	}
	if res := st.result; res != nil {
		hasContent := strings.TrimSpace(res.run.text) != "" || (res.run.done && len(res.run.doc.Blocks) > 0)
		r.panel(res.title, res.run, hasContent, func() { st.result = nil }, func() {
			r.output(res.run)
			r.aiBodyState(res.run, hasContent, nil)
		})
	}
	if tr := st.translation; r.trShown(st) && !(tr.done && strings.TrimSpace(tr.text) == "") {
		ui.Row().Style(style.Wrap(true), style.Gap(th.Space(2)), style.Align(style.Center)).Children(func() {
			ui.Icon(icons.Get("languages")).Style(style.Width(theme.IconSm), style.Height(theme.IconSm)).Style(style.TextColor(t.Muted))
			kit.Text(modelLabel(i18n.Tf("reader.ai.translated", shortLang(tr.lang), tr.model)), t.Text.Xs).Style(style.TextColor(t.Muted))
			kit.Button(i18n.T("reader.ai.show_original"), kit.ButtonOpts{Variant: kit.Link, Size: kit.SizeXs}).OnClick(func() { defer live.Bump(); r.toggleTranslate(m.ID) })
		})
	}
}

// summaryOn reports whether a message's summary panel shows.
func (r *reader) summaryOn(st *msgAI) bool {
	return st != nil && st.summary != nil && r.summaryShown(st)
}

// summaryPanel is m's summary while shown: under the sender of a message
// read alone, under the subject of a thread (which summarizes its newest).
func (r *reader) summaryPanel(m core.MessageSummary) {
	c := ui.Current()
	st := r.ai[m.ID]
	if st == nil {
		return
	}
	if sum := st.summary; r.summaryOn(st) {
		t, th := theme.Of(), ui.Untrack(c.Theme)
		meta := sum.model
		if len(r.msgs) > 1 {
			meta = strings.Join(slices.DeleteFunc([]string{meta, i18n.Tf("reader.ai.based_on", i18n.Tf("reader.thread.count", len(r.msgs)))},
				func(s string) bool { return s == "" }), " · ")
		}
		hasContent := len(r.msgs) < 2 && (strings.TrimSpace(sum.text) != "" || (sum.done && len(sum.doc.Blocks) > 0))
		kit.Block(ui.Column(), kit.ToneCard).Style(style.Radius(t.Radius.Xl)).Style(style.Width(style.Fill)).
			Style(style.Padding(th.Space(3), th.Space(4))).Style(style.Gap(th.Space(1.5))).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Gap(th.Space(1.5)), style.Align(style.Center)).Children(func() {
				r.aiIcon(sum.running)
				kit.Text(cmp.Or(meta, i18n.T("reader.ai.summary")), t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.SingleLine(true)).Style(style.Shrink(1))
				if status := r.aiStatus(sum, hasContent); status != "" {
					kit.Text("·", t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.NoShrink(true))
					kit.Text(status, t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.SingleLine(true)).Style(style.NoShrink(true))
				}
			})
			ui.Column().Style(style.Width(style.Fill), style.Gap(th.Space(2))).Children(func() {
				digested := false // a digest carries the 回复日期 in its own 等你处理 line
				switch {
				case len(r.msgs) < 2:
					r.output(sum)
				case sum.done: // a digest, else (unreadable) its text as written
					var d core.ThreadDigest
					if d, digested = core.ParseThreadDigest(sum.text, r.threadIDs); digested {
						r.digest(d)
					} else {
						r.output(sum)
					}
				}
				r.aiBodyState(sum, hasContent, func() { st.summary = r.summarize(m.ID) })
				if r.todoShown() && !digested {
					r.todoRow(true, func() { r.replyDate(false) })
				}
			})
		})
	}
}

// digest is a thread's summary: its steps, numbered, citing their messages,
// and below a hairline what waits on the user.
func (r *reader) digest(d core.ThreadDigest) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	if len(d.Progress) > 0 {
		ui.Column().Style(style.Width(style.Fill), style.Gap(th.Space(1.5))).Role(ui.RoleList).Children(func() {
			for i, step := range d.Progress {
				ui.Row().Key(i).Style(style.Gap(th.Space(2)), style.Align(style.Start)).Role(ui.RoleListItem).Children(func() {
					// the step's own size and line, and one width for every number: steps start in line
					ui.Text(strconv.Itoa(i+1)+".").Style(style.LineHeight(theme.LineReading), style.TextColor(t.Muted), style.MinWidth(th.Space(4)), style.NoShrink(true))
					r.digestLine(step)
				})
			}
		})
	}
	if d.Todo != nil || r.todoShown() {
		todo := d.Todo != nil && !r.dated() // a 回复日期 says what waits in the to-do's place
		r.todoRow(len(d.Progress) > 0, func() {
			if todo {
				r.digestLine(d.Todo)
			}
			r.replyDate(todo)
		})
	}
}

// todoRow is the 等你处理 line: what waits on the user, under a hairline when
// rule (something is above it), and at its right end the dateButton.
func (r *reader) todoRow(rule bool, body func()) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	row := ui.Row().Style(style.Width(style.Fill), style.Gap(th.Space(3)), style.Align(style.Start))
	if rule {
		row.Style(style.Margin(th.Space(0.5), 0, 0, 0)).Style(style.Padding(th.Space(3), 0, 0, 0)).
			Style(style.BorderWidth(theme.Hairline, 0, 0, 0)).Style(style.BorderColor(t.Border))
	}
	row.Children(func() {
		kit.Badge(i18n.T("reader.ai.todo")).Style(style.NoShrink(true)).Style(style.Margin(th.Space(0.5), 0, 0, 0))
		ui.Column().Style(style.Grow(1), style.Shrink(1), style.Gap(th.Space(1))).Children(body)
		r.dateButton()
	})
}

// digestLine is a line of a digest, its cites inline as Wit's answers show
// theirs: a chip with the message's place in the thread, which shows the
// message's card on hover and opens it.
//
// A chip is an element standing in the line among the words, its number on
// the text's baseline.
func (r *reader) digestLine(l core.DigestLine) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	ui.RichText(func() {
		cited := false // the run before was a cite
		for _, run := range l {
			n := slices.IndexFunc(r.msgs, func(m core.MessageSummary) bool { return m.ID == run.Message })
			if run.Message == 0 || n < 0 {
				ui.Text(run.Text)
				cited = false
				continue
			}
			m := r.msgs[n]
			// a gap, half after a cite; word joiners keep the line from breaking
			// around it: a cite stays with what it cites
			gap := th.Space(1)
			if cited {
				gap = th.Space(0.5)
			}
			ui.Text("\u2060")
			ui.Box().Style(style.Width(gap), style.Height(theme.Stroke))
			ui.Text("\u2060")
			cited = true
			// a link without Link's hover underline, which would run under the chip;
			// a step darker than the summary's Card fill
			link := ui.Row().Style(style.MinWidth(theme.CiteChip), style.Height(theme.CiteChip), style.PaddingX(th.Space(1)), style.Radius(t.Radius.Sm),
				style.Align(style.Center), style.Justify(style.Center), style.Background(t.Border), style.TextColor(t.Muted),
				style.FontSize(t.Text.Xs), style.FontWeight(500), style.FontFeatures("tnum"), style.LineHeight(theme.LineTight), style.Cursor(style.CursorPointer),
				style.Hover(style.Background(t.DividerHover), style.TextColor(t.Foreground))).
				Role(ui.RoleLink).Label(r.sourceLabel(m)).Focusable().Children(func() {
				ui.Text(strconv.Itoa(n + 1)).Role(ui.RoleNone)
			})
			r.citeCard(link, m)
			link.OnClick(func() {
				defer live.Bump()
				r.reveal(m.ID)
			})
		}
	}).Style(style.LineHeight(theme.LineReading), style.TextColor(t.Foreground), style.Shrink(1))
}

// citeCard shows message m by anchor on hover, as Wit's cites show theirs:
// its sender, when, and the start of its text.
func (r *reader) citeCard(anchor ui.Element, m core.MessageSummary) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	name, addr := senderOf(m)
	kit.HoverCard(anchor, r.sourceLabel(m), theme.CiteCardWidth, func() {
		ui.Row().Style(style.Gap(th.Space(2.5)), style.Align(style.Center)).Children(func() {
			kit.AvatarImage(name, r.shownAvatar(m))
			ui.Column().Style(style.Grow(1), style.Shrink(1)).Children(func() {
				ui.Row().Style(style.Gap(th.Space(2)), style.Align(style.Center)).Children(func() { // when, on the name's line
					ui.Text(name).Style(style.FontWeight(500), style.SingleLine(true), style.Grow(1), style.Shrink(1))
					kit.Text(senderDate(r.p.a.clock.Now(), m.SentAt), t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.NoShrink(true))
				})
				if addr != "" && addr != name {
					kit.Text(addr, t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.SingleLine(true))
				}
			})
		})
		if m.Snippet != "" {
			kit.Text(m.Snippet, t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.MaxLines(3))
		}
	})
}

func (r *reader) replyName(m core.MessageSummary) string {
	orig := &gomail.Parsed{From: m.From, To: m.To}
	if body := r.bodies[m.ID]; body != nil && body.ready {
		orig.ReplyTo = body.msg.ReplyTo
	}
	var more []string // the account's identities are the user's too
	if f, ok := r.p.folder(m.FolderID); ok {
		more = r.p.a.identityAddresses(f.AccountID)
	}
	if to, _ := gomail.ReplyRecipients(orig, r.accountOf(m), false, more...); len(to) > 0 {
		name, _ := sender(to[0])
		return name
	}
	name, _ := senderOf(m)
	return name
}

// sourceLabel names a message a digest cites: its day and its
// sender (the user's sidebar name, else "我").
func (r *reader) sourceLabel(m core.MessageSummary) string {
	who, addr := senderOf(m)
	for _, acc := range r.p.a.accounts {
		if strings.EqualFold(acc.Email, addr) {
			who = cmp.Or(acc.Alias, i18n.T("reader.me"))
			break
		}
	}
	return listTime(r.p.a.clock.Now(), m.SentAt) + " · " + who
}

// reveal opens message id, from the history if it is there, and scrolls to it.
func (r *reader) reveal(id int64) {
	r.historyShown = true
	if !r.open[id] {
		r.toggle(id)
	}
	r.revealID = id
}

// translationState keeps the original body visible while translating or on failure.
func (r *reader) translationState(m core.MessageSummary) {
	st := r.ai[m.ID]
	b := r.bodies[m.ID]
	var shown *aiRun
	if st != nil && r.trShown(st) && st.translation.done && len(st.translation.translations) > 0 {
		shown = st.translation
	}
	if b != nil && b.view != nil && b.translation != shown {
		var texts map[string]string
		if shown != nil {
			texts = shown.translations
		}
		b.translation = shown
		r.p.a.plat.TranslateBody(m.ID, texts)
	}
	if st == nil || !r.trShown(st) {
		return
	}
	tr := st.translation
	if tr.done && strings.TrimSpace(tr.text) == "" { // it is in the reading language already
		kit.Text(i18n.Tf("reader.ai.no_translation", shortLang(tr.lang)), theme.Of().Text.Xs).Style(style.TextColor(theme.Of().Muted))
		return
	}
	r.runState(tr, func() { st.translation = r.stream(m.ID, "translate") })
}

// output renders skills as Markdown and keeps plugin action HTML and text.
func (r *reader) output(run *aiRun) {
	text := live.F(func() string { return run.text })
	live.On(func() int {
		switch {
		case run.done && len(run.doc.Blocks) > 0:
			return 1
		case run.markdown != nil && run.text != "":
			return 2
		case run.text != "" && run.running:
			return 3
		case run.text != "":
			return 4
		}
		return 0
	}, func(k int) {
		switch k {
		case 1:
			richtext.Render(run.doc, richtext.RenderOptions{OnLink: r.p.a.openLink})
		case 2:
			run.markdown.Theme = &markdown.Theme{FontSize: theme.Of().BodyFontSize, CodeFont: theme.Mono, LineHeight: theme.LineReading}
			run.markdown.Block = r.streamCursor(run)
			markdown.Stream(text, live.F(func() bool { return !run.running }), run.markdown)
		case 3:
			r.renderWithStreamCursor(text, theme.Of().BodyFontSize)
		case 4:
			ui.Text(text).Style(style.LineHeight(theme.LineReading))
		}
	})
}

// cursorTeX is the math that stands for the typing cursor at the end of the
// block being written (streamCursor).
const cursorTeX = `\godwitcursor`

// textMiddle is the middle of lowercase letters above the baseline, in ems:
// the cursor's middle.
const textMiddle = 0.36

// streamCursor makes, while run streams, its last prose block as a view of
// that block's Markdown alone followed by a pulsing cursor, which the view
// lays out as a math object after the last word. The view asks again as
// the block grows, and the rest of the document stays the view's own.
func (r *reader) streamCursor(run *aiRun) func(d *parser.Document, i int) bool {
	return func(d *parser.Document, i int) bool {
		if !run.running || i != lastStreamBlock(d) {
			return false
		}
		c := ui.Current()
		t, th := theme.Of(), ui.Untrack(c.Theme)
		b := d.Block(i)
		src := strings.TrimRight(d.Lines(i), "\n")
		if b.Kind == parser.Heading {
			src = strings.Repeat("#", b.Level) + " " + src
		}
		mt := *run.markdown.Theme
		for p := b.Parent; p > 0; p = d.Block(p).Parent {
			if d.Block(p).Kind == parser.Quote {
				mt.Text = markdown.DefaultTheme(th).QuoteText
				break
			}
		}
		blink := ui.Loop(theme.CursorBlink, ui.Bounce(ui.EaseInOut))
		still := ui.Untrack(c.Preferences).ReduceMotion
		// A stream, as the block is still being written: its half-written
		// syntax shows as it will most likely end, as in the view around it,
		// which paces the words; this one shows them at once.
		view := markdown.Stream(src+"⁠\\("+cursorTeX+"\\)", false, &markdown.Options{Theme: &mt, OnLink: run.markdown.OnLink, ShareSelection: true,
			Reveal: &markdown.Reveal{Unit: markdown.AtOnce},
			InlineMath: func(tex string, size float32) (markdown.InlineObject, bool) {
				if tex != cursorTeX {
					return markdown.InlineObject{}, false
				}
				gap, w, h, mid := th.Space(0.75), size*0.48, size*1.02, textMiddle*size
				return markdown.InlineObject{Width: gap + w, Height: h/2 + mid, Depth: max(0, h/2-mid), Draw: func(p *ui.Painter, box ui.Rect) {
					alpha := float32(0.75)
					if !still {
						alpha = 0.25 + 0.65*blink.Peek()
					}
					p.Fill(ui.Rect{X: box.X + gap, Y: box.Y, W: w, H: box.H}, t.Foreground.Alpha(alpha), t.Radius.Xs)
				}}, true
			}})
		if !still {
			ui.Watch(blink.Get, func(float32, float32) { view.Repaint() })
		}
		return true
	}
}

// lastStreamBlock returns the index of the last non-empty prose leaf block
// eligible for an inline streaming typing cursor, or -1 if the document ends
// in a non-prose block (e.g. a code fence or table).
func lastStreamBlock(d *parser.Document) int {
	for i := d.Len() - 1; i >= 1; i-- {
		b := d.Block(i)
		switch b.Kind {
		case parser.Root, parser.List, parser.Item, parser.Quote:
			continue
		case parser.Paragraph:
			if d.LineCount(i) == 0 {
				continue
			}
			in := d.Inlines(i)
			if len(in) == 0 || isImagesOnly(in) {
				return -1
			}
			return i
		case parser.Heading:
			return i
		default:
			return -1
		}
	}
	return -1
}

func isImagesOnly(in []parser.Inline) bool {
	hasImg := false
	for k := 0; k < len(in); k = in[k].Next {
		switch in[k].Kind {
		case parser.Image:
			hasImg = true
		case parser.SoftBreak, parser.LineBreak:
		case parser.Text:
			if strings.TrimSpace(in[k].Text) != "" {
				return false
			}
		default:
			return false
		}
	}
	return hasImg
}

// renderWithStreamCursor builds a RichText paragraph with a pulsing rounded
// block cursor inline right after the last glyph.
func (r *reader) renderWithStreamCursor(text func() string, size float32) ui.Element {
	c := ui.Current()
	t, th := theme.Of(), c.Theme()
	blink := ui.Loop(theme.CursorBlink, ui.Bounce(ui.EaseInOut))
	return ui.RichText(func() {
		ui.Text(text).Style(style.FontSize(size))
		// Word joiners keep the cursor glued to the final glyph; tiny spacer gives breathing room.
		ui.Text("\u2060")
		ui.Box().Style(style.Width(th.Space(0.75)), style.Height(theme.Stroke))
		ui.Text("\u2060")
		curW, curH := size*0.48, size*1.02
		ui.Box().Style(style.Width(curW), style.Height(curH), style.Radius(t.Radius.Xs), style.Background(t.Foreground),
			style.BaselineShift(-size*0.2), // its middle on the text's
			style.Opacity(func() float32 {
				if c.Preferences().ReduceMotion {
					return 0.75
				}
				return 0.25 + 0.65*blink.Get()
			}))
	}).Style(style.LineHeight(theme.LineReading))
}

const chatGPTUsageURL = "https://chatgpt.com/settings/usage"

func isChatGPTUsage(err error) bool {
	var aiErr *ai.Error
	return errors.As(err, &aiErr) && aiErr.Detail == ai.DetailChatGPTUsage
}

// aiIcon draws the sparkles mark, softly pulsing while an AI run is active.
func (r *reader) aiIcon(running bool) {
	c := ui.Current()
	t := theme.Of()
	ic := ui.Icon(icons.Get("sparkles")).Style(style.Width(theme.IconSm), style.Height(theme.IconSm), style.TextColor(t.Foreground))
	if running && !ui.Untrack(c.Preferences).ReduceMotion { // as the run starts
		pulse := ui.Loop(theme.ThinkingPulse, ui.Bounce(ui.EaseInOut))
		ic.Style(style.Opacity(func() float32 { return 0.35 + 0.65*pulse.Get() }))
	}
}

// aiStatus names the active phase of an AI run: thinking before visible output,
// generating while streaming, and empty once finished.
func (r *reader) aiStatus(run *aiRun, hasContent bool) string {
	if run == nil || !run.running {
		return ""
	}
	if hasContent {
		return i18n.T("reader.ai.generating")
	}
	return i18n.T("reader.ai.thinking")
}

// aiBodyState shows pulsing dots while waiting for visible output, nothing
// while text is already streaming (so completion causes zero vertical shift),
// and an error alert with Retry when failed.
func (r *reader) aiBodyState(run *aiRun, hasContent bool, retry func()) {
	switch {
	case run.running:
		if !hasContent {
			kit.ThinkingDots().Label(i18n.T("reader.ai.thinking"))
		}
	case run.err != nil:
		r.runError(run.err, retry)
	}
}

// runState shows a spinner while run runs, its error with Retry when it failed.
func (r *reader) runState(run *aiRun, retry func()) {
	switch {
	case run.running:
		kit.Spinner()
	case run.err != nil:
		r.runError(run.err, retry)
	}
}

func (r *reader) runError(err error, retry func()) {
	kit.Alert(kit.ToneDanger, humanize(err), func() {
		if isChatGPTUsage(err) {
			a := r.p.a
			kit.Button(i18n.T("settings.models.manage_usage"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm, Tone: kit.ToneDanger}).Style(style.NoShrink(true)).
				OnClick(func() {
					defer live.Bump()
					a.do(func(context.Context) error { return a.plat.OpenURL(chatGPTUsageURL) }, a.toastErr)
				})
		}
		if retry != nil {
			kit.Button(i18n.T("common.retry"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm, Tone: kit.ToneDanger}).Style(style.NoShrink(true)).OnClick(live.H(retry))
		}
		r.p.a.reportButton(err, kit.ToneDanger)
	})
}

// fetchErr shows a failed read with Retry.
func (r *reader) fetchErr(err error, loading bool, retry func()) {
	if msg := humanize(err); msg != "" && !loading {
		kit.Alert(kit.ToneDanger, msg, func() {
			if isChatGPTUsage(err) {
				a := r.p.a
				kit.Button(i18n.T("settings.models.manage_usage"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm, Tone: kit.ToneDanger}).Style(style.NoShrink(true)).
					OnClick(func() {
						defer live.Bump()
						a.do(func(context.Context) error { return a.plat.OpenURL(chatGPTUsageURL) }, a.toastErr)
					})
			}
			kit.Button(i18n.T("common.retry"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm, Tone: kit.ToneDanger}).Style(style.NoShrink(true)).OnClick(live.H(retry))
			r.p.a.reportButton(err, kit.ToneDanger)
		})
	}
}

// panel is the AI's box: a sparkle (pulsing while active), a title, active
// phase status, an optional close button, and the body.
func (r *reader) panel(title string, run *aiRun, hasContent bool, close func(), body func()) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	p := ui.Column().Style(style.Gap(th.Space(2)), style.Padding(th.Space(3), th.Space(3.5)), style.Radius(t.Radius.Xl), style.Overflow(style.Clip), style.Background(t.GlassBg), style.BorderWidth(theme.Hairline), style.BorderColor(t.GlassBorder))
	kit.Elevate(p, theme.ShadowSm).Children(func() {
		ui.Row().Style(style.Gap(th.Space(2)), style.Align(style.Center)).Children(func() {
			r.aiIcon(run != nil && run.running)
			ui.Text(title).Style(style.FontWeight(500), style.SingleLine(true), style.Shrink(1))
			if status := r.aiStatus(run, hasContent); status != "" {
				kit.Text(status, t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.SingleLine(true)).Style(style.NoShrink(true))
			}
			ui.Spacer()
			if close != nil {
				kit.IconButton("x", i18n.T("reader.ai.close_result"), kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeSm}).OnClick(live.H(close))
			}
		})
		body()
	})
}

// cards are the plugins' cards on a message; a failure to read them shows
// with Retry.
func (r *reader) cards(m core.MessageSummary) {
	c := ui.Current()
	st := r.ai[m.ID]
	if st == nil {
		return
	}
	t, th := theme.Of(), ui.Untrack(c.Theme)
	r.fetchErr(st.cards.err, st.cards.loading, func() { r.loadCards(m.ID, true) })
	for _, card := range st.cards.v {
		row := ui.Row().Style(style.Gap(th.Space(4)), style.Align(style.Center), style.Padding(th.Space(3), th.Space(3.5)), style.Radius(t.Radius.Xl), style.Overflow(style.Clip), style.Background(t.GlassBg), style.BorderWidth(theme.Hairline), style.BorderColor(t.GlassBorder))
		kit.Elevate(row, theme.ShadowXs)
		row.Children(func() {
			ui.Column().Style(style.Grow(1), style.Shrink(1), style.Gap(th.Space(0.5))).Children(func() {
				kit.Text(i18n.Tf("reader.ai.card_from", card.Title, card.Plugin), t.Text.Xs).Style(style.TextColor(t.Muted))
				if len(card.Fields) == 0 {
					return
				}
				ui.Text(card.Fields[0].Value).Style(style.Shrink(1), style.Font(theme.Mono), style.FontSize(t.Text.Xl), style.LetterSpacing(theme.CardTracking))
				if hint := cardHint(card.Fields[1:]); hint != "" {
					kit.Text(hint, t.Text.Xs).Style(style.TextColor(t.Muted))
				}
			})
			if len(card.Buttons) == 0 {
				return
			}
			ui.Row().Style(style.Wrap(true), style.Gap(th.Space(2)), style.NoShrink(true)).Children(func() {
				for i, b := range card.Buttons {
					o := kit.ButtonOpts{Variant: kit.Outline} // one height for all; the first stands out by colour
					if i == 0 {
						o = kit.ButtonOpts{Variant: kit.Default}
					}
					key := fmt.Sprintf("%d/%s/%d", m.ID, card.Plugin, i)
					label := b.Label
					if b.Kind == "copy" && r.copiedCard == key { // the click shows on the button itself, stepping back to secondary
						label, o.Icon, o.Variant = i18n.T("codes.copied"), "check", kit.Secondary
					}
					var alts []string // a copy button turns into Copied; size it for both
					if b.Kind == "copy" {
						alts = append(alts, i18n.T("codes.copied"))
					}
					kit.SwapButton(label, o, alts...).OnClick(func() {
						defer live.Bump()
						switch b.Kind {
						case "copy":
							c.WriteClipboard(b.Value)
							r.copiedCard = key
							r.p.a.after(1500*time.Millisecond, func() {
								if r.copiedCard == key {
									r.copiedCard = ""
								}
							})
						case "open-url":
							r.p.a.openLink(b.Value)
						case "run-action":
							r.runAction(b.Value, b.Label, m.ID, false)
						}
					})
				}
			})
		})
	}
}

// hasTags reports whether the newest message has plugin tags to show.
func (r *reader) hasTags() bool {
	m, ok := r.last()
	st := r.ai[m.ID]
	return ok && st != nil && len(st.tags.v) > 0
}

// tagChips are the plugins' tags for the newest message, as small buttons
// after the subject: a copy tag shows its text and turns into Copied in
// place; a link tag names what it opens and where, and asks first, as a
// link in the body does.
func (r *reader) tagChips() {
	c := ui.Current()
	m, ok := r.last()
	st := r.ai[m.ID]
	if !ok || st == nil {
		return
	}
	t := theme.Of()
	a := r.p.a
	for i, tag := range st.tags.v {
		key := fmt.Sprintf("tag/%d/%s/%d", m.ID, tag.Plugin, i)
		switch tag.Kind {
		case "copy":
			label, o := tag.Text, kit.ButtonOpts{Variant: kit.Secondary, Size: kit.SizeXs, Icon: "copy"}
			if r.copiedCard == key {
				label, o.Icon = i18n.T("codes.copied"), "check"
			}
			e := kit.SwapButton(label, o, tag.Text, i18n.T("codes.copied")).Style(style.NoShrink(true))
			if r.copiedCard != key {
				e.Style(style.Font(theme.Mono))
			}
			e.OnClick(func() {
				defer live.Bump()
				c.WriteClipboard(tag.Value)
				r.copiedCard = key
				a.after(1500*time.Millisecond, func() {
					if r.copiedCard == key {
						r.copiedCard = ""
					}
				})
			})
		case "open-url":
			name, link := tag.Label, tag.Value
			if tag.Builtin {
				name = i18n.T("codes.card." + tag.Label)
			}
			e := kit.ButtonFrame(kit.ButtonOpts{Variant: kit.Secondary, Size: kit.SizeXs}).Style(style.NoShrink(true)).Label(name).Children(func() {
				ui.Icon(icons.Get("external-link")).Style(style.Width(theme.IconXs), style.Height(theme.IconXs))
				ui.Text(name)
				ui.Text(tag.Text).Style(style.TextColor(t.Muted)) // where it goes, before it opens
			})
			e.OnClick(func() {
				defer live.Bump()
				a.openLink(link)
			})
		}
	}
}

// replyBar floats as a card at the reading pane's foot: an optional program
// draft strip, the Wit reply input, quick replies underneath, and a circular
// primary send button anchored at the bottom-right corner.
func (r *reader) replyBar() ui.Element {
	c := ui.Current()
	th := ui.Untrack(c.Theme)
	bar := ui.Column().Style(style.Padding(0, th.Space(7), th.Space(4)))
	return bar.Children(func() {
		card := kit.FloatCard(r.column()).Style(style.Padding(th.Space(1.5), th.Space(2), th.Space(2), th.Space(3)), style.Gap(th.Space(1)))
		quickShown := func() bool {
			target, _ := r.replyTarget()
			st := r.ai[target.ID]
			quickEnabled := st != nil && r.taskReady("") && r.p.a.settings.QuickReplies
			return quickEnabled && (len(st.quick.v) > 0 || (st.quick.err != nil && !st.quick.loading))
		}
		card.Children(func() {
			live.Page(r.programReplyRow)
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center),
				style.PaddingRight(live.F(func() float32 {
					if quickShown() {
						return 0
					}
					return th.Space(9) // keep single-row text clear of the circular send button
				}))).Children(func() {
				placeholder := live.F(func() string { target, _ := r.replyTarget(); return i18n.Tf("reader.reply_wit", r.replyName(target)) })
				in := kit.Input(live.Sig(&r.replyAsk), kit.InputOpts{Bare: true}).Placeholder(placeholder)
				in.OnSubmit(func() {
					live.Sync()
					defer live.Bump()
					r.askReply()
				})
				in.Style(style.Grow(1), style.Shrink(1), style.MinWidth(0)).Label(i18n.T("reader.ask_wit"))
			})
			live.Page(r.quickReplies)
			kit.IconButton("arrow-up", i18n.T("reader.ask_wit"), kit.ButtonOpts{Variant: kit.Default, Size: kit.SizeSm, Round: true}).
				Style(style.Position(style.Absolute), style.Right(th.Space(2)), style.Bottom(th.Space(2))).OnClick(live.H(r.askReply))
		})
		r.replyRadius = theme.Of().Radius.X2l
		cardSize := card.Size() // once: each call watches anew
		ui.Effect(func() {      // where the card is, for the body pages' glass
			cardSize.Get()
			if r.scroll != nil {
				r.scroll.Y()
			}
			r.replyCard = card.Bounds()
		})
	})
}

// quickReplies are the reply bar's quick replies to the message replied to,
// or why they could not be had.
func (r *reader) quickReplies() {
	c := ui.Current()
	th := ui.Untrack(c.Theme)
	target, _ := r.replyTarget()
	st := r.ai[target.ID]
	if st == nil || !r.taskReady("") || !r.p.a.settings.QuickReplies {
		return
	}
	if st.quick.err != nil && !st.quick.loading {
		ui.Column().Style(style.Width(style.Fill), style.Padding(0, th.Space(9), 0, 0)).Children(func() {
			r.fetchErr(st.quick.err, st.quick.loading, func() { r.loadQuick(target.ID, true) })
		})
	}
	if len(st.quick.v) == 0 {
		return
	}
	availW := r.p.a.readerMaxWidth()
	if r.pane.W > 0 {
		availW = min(r.p.a.readerMaxWidth(), r.pane.W-2*th.Space(7))
	}
	availW -= th.Space(3) + th.Space(2) + th.Space(9) // card horizontal padding + send button clearance
	labels := fitQuickLabels(st.quick.v, availW)
	ui.Row().Style(style.Width(style.Fill), style.Padding(0, th.Space(9), 0, 0), style.Gap(th.Space(1)), style.Align(style.Center)).
		Role(ui.RoleGroup).Label(i18n.T("reader.ai.quick")).Children(func() {
		for i, q := range st.quick.v {
			lbl := labels[i]
			chip := kit.ButtonFrame(kit.ButtonOpts{Variant: kit.Secondary, Size: kit.SizeXs}).Style(style.Shrink(1), style.MinWidth(0)).Label(q.Preview).
				OnClick(func() { defer live.Bump(); r.quickReply(target.ID, q) })
			chip.Children(func() { ui.Text(lbl).Style(style.SingleLine(true), style.Shrink(1)) })
			kit.TooltipLabelled(chip, q.Preview)
		}
	})
}

// quickLabel is a quick reply's short label: the model's, else the extracted
// core clause from its preview text.
func quickLabel(q core.QuickReply) string {
	if q.Label != "" && len([]rune(q.Label)) <= core.QuickLabelMaxRunes && q.Label != q.Preview {
		return q.Label
	}
	return core.ExtractQuickLabel(q.Preview)
}

// fitQuickLabels finds the optimal per-reply cap allocation such that all quick reply
// chips fit into availWidth in a single row without wrapping.
// If all replies fit naturally, none are truncated. When space is constrained, each reply's
// cap is adjusted individually (independent water-filling) rather than forcing a single
// global uniform cap. This ensures that when space changes, replies expand or shrink
// independently, utilizing every available pixel without holding other replies back.
func fitQuickLabels(replies []core.QuickReply, availWidth float32) []string {
	c := ui.Current()
	if len(replies) == 0 {
		return nil
	}
	t, th := theme.Of(), ui.Untrack(c.Theme)
	f := style.FontSize(t.Text.Xs)

	textW := func(s string) float32 { return ui.ShapeText(s, f, 0).Width }

	n := len(replies)
	baseLabels := make([]string, n)
	baseLengths := make([]int, n)
	caps := make([]int, n)
	for i, q := range replies {
		l := quickLabel(q)
		baseLabels[i] = l
		baseLengths[i] = len([]rune(l))
		caps[i] = baseLengths[i]
	}

	// Each chip has PaddingX(th.Space(2)) on left and right, plus gap th.Space(1) between chips.
	overhead := float32(n)*2*th.Space(2) + float32(max(0, n-1))*th.Space(1)
	netW := availWidth - overhead
	if netW <= 0 {
		netW = 200
	}

	// Precompute lookup table for each reply and cap k in [minK, baseLength]
	type entry struct {
		label string
		width float32
	}
	table := make([]map[int]entry, n)
	for i := range baseLabels {
		table[i] = make(map[int]entry)
		minK := min(4, baseLengths[i])
		for k := minK; k <= baseLengths[i]; k++ {
			lbl := applyQuickLabelCap(baseLabels[i], k)
			table[i][k] = entry{label: lbl, width: textW(lbl)}
		}
	}

	calcTotalW := func() float32 {
		var sum float32
		for i := 0; i < n; i++ {
			sum += table[i][caps[i]].width
		}
		return sum
	}

	// Check if all fit at full length without any truncation
	if calcTotalW() <= netW {
		res := make([]string, n)
		for i := 0; i < n; i++ {
			res[i] = baseLabels[i]
		}
		return res
	}

	// Individually decrement caps starting from the current longest reply.
	// On ties, shrink from right to left, allowing left-hand replies to expand/stay full first.
	for calcTotalW() > netW {
		maxCap := -1
		bestIdx := -1
		for i := 0; i < n; i++ {
			minK := min(4, baseLengths[i])
			if caps[i] > minK {
				if caps[i] >= maxCap {
					maxCap = caps[i]
					bestIdx = i
				}
			}
		}
		if bestIdx == -1 {
			break
		}
		caps[bestIdx]--
	}

	res := make([]string, n)
	for i := 0; i < n; i++ {
		res[i] = table[i][caps[i]].label
	}
	return res
}

func applyQuickLabelCap(s string, k int) string {
	runes := []rune(s)
	if len(runes) <= k {
		return s
	}
	if k <= 1 {
		return "…"
	}
	cut := k - 1
	sub := string(runes[:cut])
	if lastSpace := strings.LastIndex(sub, " "); lastSpace >= 3 {
		sub = sub[:lastSpace]
	}
	sub = strings.TrimRight(sub, ",-—:;.")
	return sub + "…"
}

// askReply hands the reply bar's question to Wit, quoting the reply target.
func (r *reader) askReply() {
	q := strings.TrimSpace(r.replyAsk)
	m, ok := r.replyTarget()
	if q == "" || !ok {
		return
	}
	r.replyAsk = ""
	r.p.a.askWit(q, m)
}

// egressDialog asks before an action's plugin sends data out: the plugin
// and its hosts; Allow once runs it approved.
func (r *reader) egressDialog() {
	c := ui.Current()
	if !r.egressDlg {
		return
	}
	ask := r.egress
	t, th := theme.Of(), ui.Untrack(c.Theme)
	opts := kit.DialogOpts{Size: kit.DialogSm, Alert: true, Desc: i18n.Tf("reader.egress.body", ask.plugin), Close: i18n.T("common.close")}
	kit.Dialog(live.Sig(&r.egressDlg), i18n.T("reader.egress.title"), opts, func() {
		ui.Column().Style(style.Gap(th.Space(1))).Children(func() {
			for _, h := range ask.hosts {
				kit.Text(h, t.Text.Xs).Style(style.Font(theme.Mono))
			}
		})
	}, func() {
		kit.Button(i18n.T("common.cancel"), kit.ButtonOpts{Variant: kit.Outline}).OnClick(func() {
			defer live.Bump()
			r.egressDlg = false
		})
		kit.Button(i18n.T("reader.egress.allow"), kit.ButtonOpts{}).OnClick(func() {
			defer live.Bump()
			r.egressDlg = false
			r.runAction(ask.id, ask.title, ask.msgID, true)
		})
	})
}

// cardHint is a card's fields after the first on one line: "label value"
// (the value alone without a label), joined by " · ".
func cardHint(fs []core.CardField) string {
	var out []string
	for _, f := range fs {
		out = append(out, strings.TrimSpace(f.Label+" "+f.Value))
	}
	return strings.Join(out, " · ")
}
