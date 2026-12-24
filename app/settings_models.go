package app

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/ai"
	"github.com/godwit-email/godwit/core/auth"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// modelsView is the Model services page: the services, and a form for the
// chosen one or a new one. All model service writes chain on "models".
type modelsView struct {
	a                    *App
	services             []core.ModelService
	plugins              []core.PluginModels // the running plugins' models
	listRead             latest              // the list's reads; only the newest applies
	form                 *modelForm          // nil until a service is chosen or added
	defModel, smallModel string              // the 用途 selects' values; follow a.settings between frames
	judge                string
	open                 bool                      // the add/edit dialog shows form
	group                int                       // the add dialog's provider group: index into providerGroups
	loaded               bool                      // the list has been read once
	avatars              map[string]ui.ImageSource // services' favicons by BaseURL; present once asked for
	downloads            map[string]*modelDownload // plugin models' files this page is downloading, by ref

	serviceAvatar func(ctx context.Context, id int64) (core.Avatar, error)

	checkService func(ctx context.Context, id int64, in core.ModelServiceInput) (core.ServiceCheck, error) // tests swap these
	testService  func(ctx context.Context, id int64, in core.ModelServiceInput, c string) (core.CapStatus, error)
	testPlugin   func(ctx context.Context, ref string) (core.CapStatus, error)
	saveService  func(ctx context.Context, id int64, in core.ModelServiceInput) (core.ModelService, error)

	pluginStatus map[string]core.CapStatus // plugin model ref → its last test from the list
}

// modelForm edits one service (id 0: a new one). A result for a form that
// has been replaced since leaves the new one alone.
type modelForm struct {
	setup                    *extView // only after accepting the risk notice for this form
	id                       int64
	title, slug              string // as saved
	savedKind, savedJudge    string // as saved: where a stored key may go
	savedURL                 string // as saved, normalized
	provider                 string // its tile; fixed once added
	email, flowID            string // this session's finished OAuth sign-in
	signIn                   browserLogin
	loginErr                 string
	confirmDel               bool    // the footer asks to confirm the removal
	list, judgeList          listing // how the key's /models fetch went, for generate and for judge
	probeConn                string  // conn() of the fetch under way
	showKey, refetch         bool    // the typed key is shown; the key or address changed during a fetch, which asks for another
	kind, name, baseURL, key string  // kind: the generate format, kept while generate is off
	genOn, judgeOn           bool
	judgeFormat, judgeModel  string             // kept while judge is off
	judgeModels              []string           // the judge models the last fetch listed
	judgeManual              string             // a judge model ID being typed
	genView, judgeView       pickerView         // each picker's filter
	modelTests               map[string]capTest // a model's test from its chip's menu, by cap+"\n"+ID; cleared with the other tests
	lastModel                map[string]string  // the model each capability's chip menu tested last
	hasKey, noKey            bool               // noKey: the user chose no key for a changed address
	nameAuto                 bool               // other: the name follows the address's host until the user types one
	autoName, autoURL        string             // the name nameAuto set last, and the address it set it for
	manual                   string             // a model ID being typed
	models, offered          []string
	autoModel                string            // generate ID chosen automatically from the listing
	autoJudge                bool              // judge is a suggestion, not a user selection
	names                    map[string]string // offered ID -> display name, when the service gave one
	busy, probing            bool
	gen, judge               capTest // the dialog's tests; cleared when conn() changes
	tests                    int     // bumped by each test: only the newest one's results show
	connEdits                uint64  // bumped by every change of conn() edited sees
	connSeen                 string
	listingSource            [4]string // endpoint, key action, key and login; formats share the endpoint's catalog
	keyErr                   string    // that service refused the key
	urlErr, urlBad           string    // why the address urlBad was refused when it lost focus
}

// listing is how a /models fetch went: state "ok" or "fail" once it is
// back, err why it failed (an HTTP status, or a reason), n how many it listed.
type listing struct {
	state, err string
	n          int
}

// listingOf is a fetch that listed n models, or none: status, when known, said so.
func listingOf(n, status int) listing {
	if n == 0 {
		l := listing{state: "fail"}
		if status > 0 {
			l.err = strconv.Itoa(status)
		}
		return l
	}
	return listing{state: "ok", n: n}
}

// capTest is a capability's test in the dialog: state "", "testing", "ok" or
// "fail". status is what core found (State "" for an input error), basis
// the form's capBasis when the test started.
type capTest struct {
	state, text string
	status      core.CapStatus
	basis       string
	usage       bool
}

// providerURL is each provider's address (the design's PROVIDERS).
var providerURL = map[string]string{core.ProviderOpenAI: "https://api.openai.com/v1", core.ProviderAnthropic: "https://api.anthropic.com/v1",
	core.ProviderTypeSafe: "https://api.typesafe.ai/v1", core.ProviderOther: "",
	core.ProviderChatGPT: core.ModelProviderURL(core.ProviderChatGPT), core.ProviderGrok: core.ModelProviderURL(core.ProviderGrok)}

// Antigravity is a shortcut to the signed directory plugin (ADR 0033).
// It never creates a model service or takes credentials.
const antigravityPlugin = "antigravity"

// providerGroups are the add dialog's tiles by group: subscriptions first, then API keys.
var providerGroups = [][]string{
	{core.ProviderChatGPT, core.ProviderGrok, antigravityPlugin},
	{core.ProviderOpenAI, core.ProviderAnthropic, core.ProviderTypeSafe, core.ProviderOther},
}

// providerGroup is the index of p's group in providerGroups.
func providerGroup(p string) int {
	return slices.IndexFunc(providerGroups, func(g []string) bool { return slices.Contains(g, p) })
}

func svcProvider(p string) string {
	switch p {
	case core.ProviderOpenAI:
		return "OpenAI"
	case core.ProviderAnthropic:
		return "Anthropic"
	case core.ProviderTypeSafe:
		return "TypeSafe"
	case core.ProviderChatGPT:
		return i18n.T("settings.models.preset.chatgpt")
	case antigravityPlugin:
		return "Antigravity"
	case core.ProviderGrok:
		return i18n.T("settings.models.preset.grok")
	}
	return i18n.T("settings.models.preset.custom")
}

// formats are the generate and judge formats' labels, and their API's name in an error.
var formats = map[string]struct{ label, api string }{
	ai.KindResponses: {"OpenAI Responses", "Responses"}, ai.KindOpenAI: {"Chat Completions", "Chat Completions"}, ai.KindAnthropic: {"Anthropic Messages", "Messages"},
	string(ai.FormatDecisions): {"OpenAI Decisions", "Decisions"}, string(ai.FormatSystemOne): {"TypeSafe System One", "System One"},
}

// localGateway is the 本地网关 preset: the port and path are the user's to type.
const localGateway = "http://127.0.0.1:"

// gateways are the 常用 presets of other; "" names the local gateway.
var gateways = []struct{ name, url string }{
	{"OpenRouter", "https://openrouter.ai/api/v1"}, {"Vercel AI Gateway", "https://ai-gateway.vercel.sh/v1"}, {"LiteLLM", "http://127.0.0.1:4000"}, {"", localGateway},
}

// hosts name an other service after its address (the design's HOSTS); "" is the local gateway.
var hosts = map[string]string{"openrouter.ai": "OpenRouter", "ai-gateway.vercel.sh": "Vercel AI Gateway", "127.0.0.1": "", "localhost": ""}

var hostOf = regexp.MustCompile(`(?i)^[a-z]+://([^/:]+)`)

// hostName is the name an other service at u gets: its host's, else the host.
func hostName(u string) string {
	m := hostOf.FindStringSubmatch(strings.TrimSpace(u))
	if m == nil {
		return ""
	}
	n, ok := hosts[m[1]]
	switch {
	case !ok:
		return m[1]
	case n == "":
		return i18n.T("settings.models.local.name")
	}
	return n
}

// newForm is a new service of provider p as the design's blank() makes it.
func newForm(p string) *modelForm {
	gen, judge := core.ProviderFormats(p)
	f := &modelForm{provider: p, baseURL: providerURL[p], nameAuto: true, genOn: len(gen) > 0, judgeOn: len(judge) > 0 && p != core.ProviderOther}
	if p != core.ProviderOther {
		f.name = svcProvider(p)
	}
	f.kind, f.judgeFormat = first(gen), first(judge)
	f.setJudgeFormat()
	return f
}

func first(s []string) string { return append(s, "")[0] }

// url is the address as it will be saved, or as typed when it is not valid.
func (f *modelForm) url() string {
	raw := strings.TrimSpace(f.baseURL)
	if u, err := core.NormalizeModelBaseURL(raw); err == nil {
		return u
	}
	return raw
}

func (f *modelForm) custom() bool { return f.provider == core.ProviderOther }
func (f *modelForm) oauth() bool  { return core.ModelProviderLogin(f.provider) == "oauth" }

// moved reports whether a saved service now points at another address or
// format, which core won't send the stored key to.
func (f *modelForm) moved() bool {
	switched := func(was, is string, on bool) bool { return was != "" && on && was != is }
	return f.id != 0 && (f.url() != f.savedURL || switched(f.savedKind, f.kind, f.genOn) || switched(f.savedJudge, f.judgeFormat, f.judgeOn))
}

// needsKeyDecision: the stored key may not follow a move, and the user has
// neither typed a key nor chosen none.
func (f *modelForm) needsKeyDecision() bool { return f.hasKey && f.key == "" && !f.noKey && f.moved() }

func (f *modelForm) keyAction() string {
	switch {
	case f.key != "":
		return core.KeyReplace
	case f.id == 0 || f.noKey && f.moved():
		return core.KeyClear
	}
	return core.KeyKeep
}

// conn is what a fetch or test depends on: the formats, address and key.
func (f *modelForm) conn() string {
	return strings.Join([]string{f.kind, f.judgeFormat, f.url(), f.keyAction(), f.key, f.flowID}, "\n")
}

// capBasis is what a test of capability c ran on: conn() and the model it asked.
func (f *modelForm) capBasis(c string) string {
	if c == core.CapGen {
		return f.conn() + "\n" + first(f.models)
	}
	return f.conn() + "\n" + f.judgeModel
}

// found is the dialog's finished tests that still describe the form: they
// become the saved service's status.
func (f *modelForm) found() map[string]core.CapStatus {
	out := map[string]core.CapStatus{}
	for c, t := range map[string]capTest{core.CapGen: f.gen, core.CapJudge: f.judge} {
		if on := c == core.CapGen && f.genOn || c == core.CapJudge && f.judgeOn; on && t.status.State != "" && t.basis == f.capBasis(c) {
			out[c] = t.status
		}
	}
	return out
}

// edited counts the changes of conn() it sees; each clears the tests, which
// said nothing about the new address, key or format.
func (f *modelForm) edited() {
	if c := f.conn(); c != f.connSeen {
		source := [4]string{f.url(), f.keyAction(), f.key, f.flowID}
		if f.connSeen != "" && f.listingSource != source {
			// Only explicit selections belong to the form across connections.
			f.setModels(nil, nil)
			f.judgeModels, f.list, f.judgeList = nil, listing{}, listing{}
			f.genView, f.judgeView = pickerView{}, pickerView{}
			if f.autoJudge {
				f.judgeModel = first(ai.JudgeFormat(f.judgeFormat).Models())
			}
		}
		f.listingSource = source
		f.connSeen, f.connEdits = c, f.connEdits+1
		f.gen, f.judge = capTest{}, capTest{}
		f.modelTests, f.lastModel = nil, nil
	}
}

// follow keeps an other service's name on its address's host until the
// user types a name.
func (f *modelForm) follow() {
	if f.name != f.autoName {
		f.nameAuto = false
	}
	if f.nameAuto && f.custom() && f.baseURL != f.autoURL {
		f.name = hostName(f.baseURL)
		f.autoName, f.autoURL = f.name, f.baseURL
	}
}

// pickGateway fills the address of a 常用 preset, and its name while the name follows the address.
func (f *modelForm) pickGateway(name, url string) {
	f.follow()
	f.baseURL = url
	if f.nameAuto {
		f.name, f.autoName, f.autoURL = name, name, url
	}
}

func (f *modelForm) anyCap() bool  { return f.genOn || f.judgeOn }
func (f *modelForm) anyKey() bool  { return f.key != "" || f.hasKey || f.flowID != "" }
func (f *modelForm) testing() bool { return f.gen.state == "testing" || f.judge.state == "testing" }
func (f *modelForm) needKey() bool {
	if f.oauth() {
		return f.id == 0 && f.flowID == ""
	}
	return f.id == 0 && !f.custom() && f.key == ""
}
func (f *modelForm) needModel() bool {
	return f.genOn && len(f.models) == 0 || f.judgeOn && f.judgeModel == ""
}
func (f *modelForm) noURL() bool  { return strings.TrimSpace(f.baseURL) == "" }
func (f *modelForm) noName() bool { return strings.TrimSpace(f.name) == "" }
func (f *modelForm) failed() bool { return f.gen.state == "fail" || f.judge.state == "fail" }
func (f *modelForm) canResetURL() bool {
	return !f.custom() && !defaultURL(f.provider, strings.TrimSpace(f.baseURL))
}

// defaultURL: u is provider p's address. Older Godwits stored Anthropic's without /v1.
func defaultURL(p, u string) bool {
	return u == providerURL[p] || p == core.ProviderAnthropic && u == "https://api.anthropic.com"
}

// blocked is the design's rule for the primary button, and a generator needs a model.
func (f *modelForm) blocked() bool {
	return f.noName() || f.noURL() || !f.anyCap() || f.needKey() || f.needModel()
}

// hint is what the footer says is missing, in the design's order.
func (f *modelForm) hint() string {
	switch {
	case !f.anyCap():
		return i18n.T("settings.models.need.cap")
	case f.noURL():
		return i18n.T("settings.models.need.url")
	case f.needKey() && f.oauth():
		return i18n.T("settings.models.need.login")
	case f.needKey():
		return i18n.T("settings.models.need.key")
	case f.noName():
		return i18n.T("settings.models.need.name")
	case f.needModel():
		return i18n.T("settings.models.need.model")
	case f.failed() && f.id == 0:
		return i18n.T("settings.models.need.failed_add")
	case f.failed():
		return i18n.T("settings.models.need.failed_save")
	}
	return ""
}

func (f *modelForm) cantTest() bool {
	return !f.anyCap() || !f.custom() && !f.anyKey() || f.noURL() || f.testing()
}

// decList is the judge models to offer: the listed ones, else the format's
// usual IDs as suggestions, with the chosen one first when neither has it.
func (f *modelForm) decList() []string {
	if f.judgeFormat == "" {
		return nil
	}
	list := slices.Clone(f.judgeModels)
	if len(list) == 0 {
		list = ai.JudgeFormat(f.judgeFormat).Models()
	}
	if f.judgeModel != "" && !slices.Contains(list, f.judgeModel) {
		list = append([]string{f.judgeModel}, list...)
	}
	return list
}

// setJudgeFormat switches the judge format: what the last fetch listed was
// for the other one.
func (f *modelForm) setJudgeFormat() {
	f.judgeModels, f.judgeList = nil, listing{}
	f.judgeModel, f.autoJudge = first(ai.JudgeFormat(f.judgeFormat).Models()), true
}

// input is the form as a service input, with an explicit key action. The
// models are kept while generate is off, for when it is turned on again.
func (f *modelForm) input() core.ModelServiceInput {
	in := core.ModelServiceInput{Name: strings.TrimSpace(f.name), BaseURL: strings.TrimSpace(f.baseURL), APIKey: f.key, KeyAction: f.keyAction(),
		Models: slices.Clone(f.models), Provider: f.provider}
	if f.oauth() {
		in.OAuthFlowID, in.APIKey, in.KeyAction = f.flowID, "", ""
	}
	if f.genOn {
		in.Kind = f.kind
	}
	if f.judgeOn {
		in.JudgeFormat, in.JudgeModel = f.judgeFormat, f.judgeModel
	}
	return in
}

// normalize rewrites the address as it will be saved, or says why it can't be.
func (f *modelForm) normalize() {
	raw := strings.TrimSpace(f.baseURL)
	if raw == "" {
		f.urlErr = ""
		return
	}
	u, err := core.NormalizeModelBaseURL(raw)
	if err != nil {
		f.urlErr, f.urlBad = humanize(err), f.baseURL
		return
	}
	f.baseURL, f.urlErr = u, ""
}

// setModels replaces the last listing. Keep chosen IDs even when unlisted,
// but let an automatic first choice follow the service's available models.
func (f *modelForm) setModels(ids []string, names map[string]string) {
	fresh := len(f.offered) == 0
	if f.autoModel != "" && !slices.Contains(ids, f.autoModel) {
		f.models = slices.DeleteFunc(f.models, func(id string) bool { return id == f.autoModel })
		f.autoModel, fresh = "", true
	}
	if fresh && len(f.models) == 0 && len(ids) > 0 {
		f.autoModel = ids[0]
		f.models = []string{f.autoModel}
	}
	f.offered, f.names = slices.Clone(f.models), names
	seen := make(map[string]bool, len(ids))
	for _, id := range f.models {
		seen[id] = true
	}
	for _, id := range ids {
		if !seen[id] {
			f.offered = append(f.offered, id)
			seen[id] = true
		}
	}
}

// addManual offers and ticks the model ID typed.
func (f *modelForm) addManual() {
	id := strings.TrimSpace(f.manual)
	if id == "" {
		return
	}
	if id == f.autoModel {
		f.autoModel = ""
	}
	if !slices.Contains(f.offered, id) {
		f.offered = append(f.offered, id)
	}
	if !slices.Contains(f.models, id) {
		f.models = append(f.models, id)
	}
	f.manual = ""
}

// addJudgeManual chooses the judge model ID typed.
func (f *modelForm) addJudgeManual() {
	if id := strings.TrimSpace(f.judgeManual); id != "" {
		f.judgeModel, f.judgeManual, f.autoJudge = id, "", false
	}
}

// offWarns are the warnings for turning off a capability of the saved
// service the defaults use: generate's names the service it moves to (alt).
func offWarns(f *modelForm, st core.Settings, services []core.ModelService) (gen, judge string) {
	if f.id == 0 {
		return
	}
	genF, judgeF := core.ProviderFormats(f.provider)
	if strings.HasPrefix(st.DefaultModel, f.slug+"/") && !f.genOn && len(genF) > 0 {
		gen = i18n.T("settings.models.off.gen.only")
		if alt := altGen(services, f.id); alt != nil {
			gen = i18n.Tf("settings.models.off.gen.alt", alt.Name+" / "+cmp.Or(alt.Names[alt.Models[0]], alt.Models[0]))
		}
	}
	if st.JudgeService == f.slug && !f.judgeOn && len(judgeF) > 0 {
		judge = i18n.T("settings.models.off.judge")
	}
	return gen, judge
}

// altGen is where the default generator moves when service id stops
// generating: the first other service that generates, at its first model.
func altGen(services []core.ModelService, id int64) *core.ModelService {
	for i, o := range services {
		if o.ID != id && o.Kind != "" && len(o.Models) > 0 {
			return &services[i]
		}
	}
	return nil
}

func (m *modelsView) load() {
	a := m.a
	m.defModel, m.smallModel, m.judge = a.settings.DefaultModel, a.settings.SmallModel, a.settings.JudgeService
	var list []core.ModelService
	var plugs []core.PluginModels
	m.listRead.Run(a, func(ctx context.Context) (err error) {
		if list, err = a.svc.ListModelServices(ctx); err != nil {
			return err
		}
		plugs, err = a.svc.ListPluginModels(ctx)
		return err
	}, a.here(func(err error) {
		if err != nil {
			a.toastErr(err)
			return
		}
		m.services, m.plugins, m.loaded = list, plugs, true
	}))
}

// testRow tests each capability service s has on, as saved, from its
// row's menu; core stores the statuses, which the list reads again.
func (m *modelsView) testRow(s core.ModelService) {
	a, gen, test := m.a, m.a.gen, m.testService
	for _, c := range svcCaps(s) {
		a.do(func(ctx context.Context) error {
			st, err := test(ctx, s.ID, s.Input(), c)
			if st.State != "" {
				return nil // the status line says how it failed
			}
			return err
		}, func(error) {
			if gen == a.gen {
				m.load()
			}
		})
	}
}

// testPluginRow tests each of plugin p's models from its row's menu: a plugin's
// model has no service to store a status on, so it stays in pluginStatus.
func (m *modelsView) testPluginRow(p core.PluginModels) {
	a, test := m.a, m.testPlugin
	for _, mod := range p.Models {
		ref := pluginRef(p.Plugin, mod.ID)
		var st core.CapStatus
		a.do(func(ctx context.Context) error {
			st, _ = test(ctx, ref)
			return nil
		}, func(error) {
			if m.pluginStatus == nil {
				m.pluginStatus = map[string]core.CapStatus{}
			}
			m.pluginStatus[ref] = st
		})
	}
}

func (m *modelsView) edit(s core.ModelService) {
	p := cmp.Or(s.Provider, core.ProviderOther)
	gen, judge := core.ProviderFormats(p)
	savedURL, _ := core.NormalizeModelBaseURL(s.BaseURL)
	f := &modelForm{id: s.ID, title: s.Name, slug: s.Slug, savedKind: s.Kind, savedJudge: s.JudgeFormat, savedURL: cmp.Or(savedURL, s.BaseURL), provider: p,
		email: s.Email, name: s.Name, baseURL: s.BaseURL, hasKey: s.HasKey, models: slices.Clone(s.Models), offered: slices.Clone(s.Models), names: maps.Clone(s.Names),
		kind: cmp.Or(s.Kind, first(gen)), genOn: s.Kind != "", judgeOn: s.JudgeFormat != "", judgeFormat: cmp.Or(s.JudgeFormat, first(judge)), judgeModel: s.JudgeModel}
	if f.judgeModel == "" {
		f.setJudgeFormat()
	}
	m.form = f
}

// svcSubtitle is the second line of a service card: the signed-in email for an OAuth provider, else its BaseURL.
func svcSubtitle(s core.ModelService) string {
	if core.ModelProviderLogin(s.Provider) == "oauth" {
		return s.Email
	}
	return s.BaseURL
}

func (m *modelsView) cancelFlow(id string) {
	if id == "" {
		return
	}
	oauth := m.a.oauth
	m.a.do(func(context.Context) error { oauth.Cancel(id); return nil }, nil)
}

func (m *modelsView) cancelForm() {
	if f := m.form; f != nil {
		if e := f.setup; e != nil {
			if e.loginFlow == antigravityPlugin {
				e.loginCancel()
			}
			if e.detail == antigravityPlugin {
				e.detail, e.detailOpen = "", false
			}
			if e.plugin == antigravityPlugin && (e.confirm == "login" || e.confirm == "plugin") {
				e.confirm, e.open = "", false
			}
			f.setup = nil
		}
		f.signIn.Stop()
		if f.flowID != "" {
			m.cancelFlow(f.flowID)
			f.flowID = ""
		}
	}
}

func (m *modelsView) openURL(url string) {
	plat, a := m.a.plat, m.a
	a.do(func(context.Context) error { return plat.OpenURL(url) }, a.toastErr)
}

func loginError(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return ""
	case errors.Is(err, auth.ErrAccessDenied):
		return i18n.T("settings.models.login.denied")
	case errors.Is(err, auth.ErrFlowExpired):
		return i18n.T("settings.models.login.timeout")
	}
	return humanize(err)
}

// login signs in for f in the browser and fetches the service's models once
// signed in.
func (m *modelsView) login(f *modelForm) {
	if f.flowID != "" {
		m.cancelFlow(f.flowID)
	}
	f.loginErr, f.flowID = "", ""
	f.signIn.Start(m.a, signInRequest{Provider: f.provider, Hint: strings.TrimSpace(f.email)}, func(s signIn, err error) {
		if m.form != f {
			return
		}
		if err != nil {
			f.loginErr = loginError(err)
			return
		}
		f.email, f.flowID = s.Email, s.Flow
		m.fetch(f)
	})
}

// openEdit shows the service in the dialog and quietly lists its models.
func (m *modelsView) openEdit(s core.ModelService) {
	m.edit(s)
	m.open = true
	m.fetchAs(m.form, true)
}

func (m *modelsView) add() { m.group, m.form, m.open = 0, newForm(providerGroups[0][0]), true }

// addLocal opens the dialog for a local gateway: 其他服务 with a loopback address to complete.
func (m *modelsView) addLocal() {
	f := newForm(core.ProviderOther)
	f.name, f.baseURL = i18n.T("settings.models.local.name"), localGateway
	f.autoName, f.autoURL = f.name, f.baseURL
	m.group, m.form, m.open = 1, f, true
}

// save writes the form; a failed test doesn't stop it.
func (m *modelsView) save(f *modelForm) {
	if f.busy || f.blocked() || f.needsKeyDecision() { // the form says what is missing
		return
	}
	m.submit(f)
}

// submit writes the form as it is now. On success an unedited form shows the
// saved service; one edited meanwhile keeps the edits and takes only the
// service's ID, name, address and key state. References to what it no
// longer offers are cleared, the default generator moving to altGen.
func (m *modelsView) submit(f *modelForm) {
	a := m.a
	snap := *f
	snap.models = slices.Clone(f.models)
	in, id, found, save := f.input(), f.id, f.found(), m.saveService
	f.busy = true
	var saved core.ModelService
	a.writes.Chain("models", func(ctx context.Context) (err error) {
		switch {
		case save != nil:
			saved, err = save(ctx, id, in)
		case id == 0:
			saved, err = a.svc.AddModelService(ctx, in)
		default:
			saved, err = a.svc.UpdateModelService(ctx, id, in)
		}
		if err != nil {
			return err
		}
		// shortcut: a test still running at save time isn't kept; the user tests again.
		for c, st := range found {
			if rerr := a.svc.RecordCapStatus(ctx, saved.ID, saved.Version, c, st); rerr != nil {
				slog.Warn("model service status", "service", saved.ID, "err", rerr)
			}
		}
		return nil
	}, func(err error) {
		f.busy = false
		a.refreshTasks()
		if err != nil {
			a.toastErr(err)
			m.load()
			return
		}
		switch {
		case m.form != f:
		case f.unchanged(snap):
			f.flowID = ""
			m.close()
		default:
			f.id, f.title, f.slug, f.hasKey, f.savedKind, f.savedJudge = saved.ID, saved.Name, saved.Slug, saved.HasKey, saved.Kind, saved.JudgeFormat
			f.email = cmp.Or(saved.Email, f.email)
			f.savedURL, _ = core.NormalizeModelBaseURL(saved.BaseURL)
			if f.key == snap.key {
				f.key = ""
			}
			if f.flowID == snap.flowID {
				f.flowID = ""
			}
		}
		noDefault := a.settings.DefaultModel == ""
		if id != 0 {
			m.dropRefs(saved)
		}
		fillGen := noDefault && saved.Kind != "" && len(saved.Models) > 0                              // this service's first model becomes it: Wit needs one
		fillJudge := a.settings.JudgeService == "" && saved.JudgeFormat != "" && snap.savedJudge == "" // judge just turned on answers the judge questions
		if fillGen || fillJudge {
			m.setModel(func(st *core.Settings) {
				if fillGen {
					st.DefaultModel = saved.Slug + "/" + saved.Models[0]
				}
				if fillJudge {
					st.JudgeService = saved.Slug
				}
			})
		}
		a.toastAs(kit.ToastSuccess, i18n.T("settings.saved"))
		m.load()
	})
}

func (f *modelForm) unchanged(snap modelForm) bool {
	return f.kind == snap.kind && f.name == snap.name && f.baseURL == snap.baseURL && f.key == snap.key && f.noKey == snap.noKey &&
		f.flowID == snap.flowID && f.manual == snap.manual && slices.Equal(f.models, snap.models) && f.genOn == snap.genOn && f.judgeOn == snap.judgeOn &&
		f.judgeFormat == snap.judgeFormat && f.judgeModel == snap.judgeModel
}

// dropRefs clears the model settings that point at what service svc no
// longer offers (a removed service: its ID and slug only). A rename keeps
// the slug, so references need no rewrite.
func (m *modelsView) dropRefs(svc core.ModelService) {
	if st, changed := dropRefs(m.a.settings, svc, m.services); changed {
		st.NoTranslate = slices.Clone(st.NoTranslate)
		m.a.changeSettings(st)
	}
}

// dropRefs clears st's references to models svc doesn't generate with (all
// of them with generate off) and to its judge when that is off. A
// DefaultModel cleared moves to altGen, as the dialog's warning promises.
func dropRefs(st core.Settings, svc core.ModelService, services []core.ModelService) (core.Settings, bool) {
	keep, changed := svc.Models, false
	if svc.Kind == "" {
		keep = nil
	}
	for _, ref := range []*string{&st.DefaultModel, &st.SmallModel} {
		if model, ok := strings.CutPrefix(*ref, svc.Slug+"/"); ok && !slices.Contains(keep, model) {
			*ref, changed = "", true
		}
	}
	if st.JudgeService == svc.Slug && svc.JudgeFormat == "" {
		st.JudgeService, changed = "", true
	}
	if alt := altGen(services, svc.ID); changed && st.DefaultModel == "" && alt != nil {
		st.DefaultModel = alt.Slug + "/" + alt.Models[0]
	}
	return st, changed
}

func (m *modelsView) remove(f *modelForm) {
	a, id, slug := m.a, f.id, f.slug
	f.busy = true
	a.writes.Chain("models", func(ctx context.Context) error { return a.svc.RemoveModelService(ctx, id) }, func(err error) {
		f.busy = false
		a.refreshTasks()
		a.toastErr(err)
		if err == nil {
			m.dropRefs(core.ModelService{ID: id, Slug: slug})
			if m.form == f {
				m.form, m.open = nil, false
			}
		}
		m.load()
	})
}

// fetch lists the models when the key is entered or loses focus. A result
// is dropped once the dialog has closed or the formats, address or key
// changed since it started; a key or address changed meanwhile asks again.
func (m *modelsView) fetch(f *modelForm) { m.fetchAs(f, false) }

// fetchAs is fetch; quiet (an edit dialog opening) offers what it lists
// without saying how the fetch went.
func (m *modelsView) fetchAs(f *modelForm, quiet bool) {
	if f.probing {
		f.refetch = f.conn() != f.probeConn
		return
	}
	if _, err := core.NormalizeModelBaseURL(strings.TrimSpace(f.baseURL)); err != nil || !f.anyCap() || f.needsKeyDecision() {
		return
	}
	f.edited()
	a, id, in, check, gen, conn, connEdits := m.a, f.id, f.input(), m.checkService, m.a.gen, f.conn(), f.connEdits
	in.Name = cmp.Or(in.Name, "-") // checked, never saved
	f.probing, f.keyErr, f.refetch, f.probeConn = true, "", false, conn
	if !quiet {
		f.list, f.judgeList = listing{}, listing{}
	}
	var res core.ServiceCheck
	a.do(func(ctx context.Context) (err error) {
		res, err = check(ctx, id, in)
		return err
	}, func(err error) {
		f.probing = false
		defer func() {
			if f.refetch && m.form == f && gen == a.gen {
				m.fetch(f)
			}
		}()
		if m.form != f || gen != a.gen || f.connEdits != connEdits {
			return
		}
		switch {
		case errors.Is(err, core.ErrModelAuth) && core.ModelProviderLogin(f.provider) == "oauth":
			f.loginErr = humanize(err) // no key field to show it under: the account row
			return
		case errors.Is(err, core.ErrModelAuth):
			f.keyErr = humanize(err)
			return
		case errors.Is(err, core.ErrModelReauth):
			f.loginErr = humanize(err)
			return
		case err != nil:
			if !quiet {
				f.list = listing{state: "fail", err: fetchFailure(err)}
				f.judgeList = f.list
			}
			return
		}
		if in.JudgeFormat != "" && (f.custom() || f.anyKey()) && ai.JudgeFormat(in.JudgeFormat).Lists(in.BaseURL) {
			f.judgeModels = nil
			if res.JudgeListed {
				f.judgeModels = res.JudgeModels
			}
			// Follow the listing or fall back to the format's suggestion.
			if f.autoJudge && !slices.Contains(f.judgeModels, f.judgeModel) {
				f.judgeModel = cmp.Or(first(f.judgeModels), first(ai.JudgeFormat(in.JudgeFormat).Models()))
			}
			if !quiet {
				f.judgeList = listingOf(len(f.judgeModels), res.JudgeNoListStatus)
			}
		}
		if in.Kind == "" {
			return
		}
		f.setModels(res.Models, res.Names)
		if !quiet {
			n := len(res.Models)
			if !res.ListSupported {
				n = 0
			}
			f.list = listingOf(n, res.NoListStatus)
		}
	})
}

// test tests each capability that is on, as the form has it, saved or not;
// core stores a saved service's status, which the list reads again. A result
// is dropped once conn() changed since it started.
func (m *modelsView) test(f *modelForm) {
	if f.cantTest() {
		return
	}
	f.edited()
	f.tests++
	a, id, in, test, gen, connEdits, run := m.a, f.id, f.input(), m.testService, m.a.gen, f.connEdits, f.tests
	for _, c := range []struct {
		cap, format string
		on          bool
		res         *capTest
	}{{core.CapGen, f.kind, f.genOn, &f.gen}, {core.CapJudge, f.judgeFormat, f.judgeOn, &f.judge}} {
		*c.res = capTest{}
		if !c.on {
			continue
		}
		*c.res = capTest{state: "testing"}
		basis := f.capBasis(c.cap)
		var st core.CapStatus
		a.do(func(ctx context.Context) (err error) {
			st, err = test(ctx, id, in, c.cap)
			return err
		}, func(err error) {
			if gen == a.gen {
				m.load()
			}
			switch {
			case m.form != f || f.tests != run: // a later test owns the lines
			case gen != a.gen || f.connEdits != connEdits:
				*c.res = capTest{}
			default:
				*c.res = capResult(c.format, st, err)
				c.res.status, c.res.basis = st, basis
			}
		})
	}
}

// testModel tests capability cap with model id alone, from its chip's menu,
// as the form has the rest. A result is dropped once conn() changed since.
func (m *modelsView) testModel(f *modelForm, cap, id string) {
	if f.cantTest() {
		return
	}
	f.edited()
	in, format := f.input(), f.kind
	if cap == core.CapGen {
		in.Models = []string{id}
	} else {
		in.JudgeModel, format = id, f.judgeFormat
	}
	if f.modelTests == nil {
		f.modelTests, f.lastModel = map[string]capTest{}, map[string]string{}
	}
	k := cap + "\n" + id
	f.modelTests[k], f.lastModel[cap] = capTest{state: "testing"}, id
	a, fid, test, gen, connEdits := m.a, f.id, m.testService, m.a.gen, f.connEdits
	var st core.CapStatus
	a.do(func(ctx context.Context) (err error) {
		st, err = test(ctx, fid, in, cap)
		return err
	}, func(err error) {
		if m.form != f || gen != a.gen || f.connEdits != connEdits || f.modelTests == nil {
			return
		}
		r := capResult(format, st, err)
		r.status = st
		f.modelTests[k] = r
	})
}

// capResult is a capability test's status line.
func capResult(format string, st core.CapStatus, err error) capTest {
	switch {
	case err == nil:
		return capTest{state: "ok", text: i18n.Tf("settings.models.test.ok", st.LatencyMs)}
	case isChatGPTUsage(err):
		return capTest{state: "fail", text: humanize(err), usage: true}
	case errors.Is(err, core.ErrModelReauth):
		return capTest{state: "fail", text: humanize(err)}
	case st.Code == "forbidden":
		return capTest{state: "fail", text: strconv.Itoa(st.HTTPStatus) + " · " + i18n.Tf("settings.models.fail.no_api", formats[format].api)}
	case st.State == "fail":
		return capTest{state: "fail", text: failReason(st)}
	}
	return capTest{state: "fail", text: humanize(err)}
}

// setModel saves a model setting through the settings write queue.
func (m *modelsView) setModel(set func(*core.Settings)) {
	st := m.a.settings
	st.NoTranslate = slices.Clone(st.NoTranslate)
	set(&st)
	m.a.changeSettings(st)
}

// look is a status line's dot and text color: what a test found.
type look int

const (
	lookNone     look = iota // nothing to test: grey
	lookOK                   // passed
	lookUntested             // not tested since it changed: amber
	lookFail                 // failed: red, red text
	lookSlow                 // the judge falls back to generation: amber
)

// colors are the look's dot and text colors.
func (l look) status(t theme.Tokens) (dot kit.Status, fg style.Color) {
	switch l {
	case lookOK:
		return kit.OK, t.Muted
	case lookUntested, lookSlow:
		return kit.Attention, t.Muted
	case lookFail:
		return kit.Error, t.DangerText
	}
	return kit.Idle, t.Muted
}

// line is a status line: a dot and its text.
type line struct {
	text string
	look look
}

// usage is the 用途 card as the settings and the services' tests make it.
type usage struct {
	genOpts, smallOpts, judgeOpts []kit.Option[string]
	disabled                      bool // no generate model: the selects say 先添加一个服务
	gen, small, judge             line
	genSvc, smallSvc, judgeSvc    *core.ModelService // the defaults that resolve; judgeSvc nil: generation answers, unless pluginJudge
	pluginJudge                   bool               // the judge setting names a plugin's model: generation never answers for it
	alert                         string             // the default generator failed its test
	suggest                       bool               // a judge service would be faster
}

// deriveUsage is the 用途 card for st, the services and the running plugins' models.
func deriveUsage(st core.Settings, services []core.ModelService, plugins []core.PluginModels, pluginStatus map[string]core.CapStatus) usage {
	u := usage{pluginJudge: isPluginRef(st.JudgeService)}
	var genModel, smallModel string          // the default and small models' labels
	var plugGen, plugJudge, plugSmall string // the defaults' labels when a plugin's model
	var genPlug, smallPlug, judgePlug []kit.Option[string]
	for _, p := range plugins {
		for _, mod := range p.Models {
			label := p.Plugin + " / " + mod.Name
			if p.Plugin == core.AppleIntelligencePlugin {
				label = "Apple Intelligence"
				if mod.Name != "" && mod.Name != "Apple Intelligence" {
					label = "Apple Intelligence (" + mod.Name + ")"
				}
			}
			o := kit.Option[string]{Value: pluginRef(p.Plugin, mod.ID), Label: label}
			switch {
			case mod.Judges():
				judgePlug = append(judgePlug, o)
				if o.Value == st.JudgeService {
					plugJudge = o.Label
				}
			case mod.Operation == "small":
				smallPlug = append(smallPlug, o)
				if o.Value == st.SmallModel {
					plugSmall = o.Label
				}
			default:
				genPlug = append(genPlug, o)
				if o.Value == st.DefaultModel {
					plugGen, genModel = o.Label, o.Label
				}
				if o.Value == st.SmallModel {
					plugSmall = o.Label
				}
			}
		}
	}
	for i, s := range services {
		if s.Kind != "" {
			for _, mod := range s.Models {
				ref := s.Slug + "/" + mod
				u.genOpts = append(u.genOpts, kit.Option[string]{Value: ref, Label: s.Name + " / " + cmp.Or(s.Names[mod], mod)})
				if ref == st.DefaultModel {
					u.genSvc, genModel = &services[i], u.genOpts[len(u.genOpts)-1].Label
				}
				if ref == st.SmallModel {
					u.smallSvc, smallModel = &services[i], u.genOpts[len(u.genOpts)-1].Label
				}
			}
		}
		if s.JudgeFormat != "" && s.Slug == st.JudgeService {
			u.judgeSvc = &services[i]
		}
	}
	u.genOpts = append(u.genOpts, genPlug...)
	none := []kit.Option[string]{{Value: "", Label: i18n.T("settings.models.use.add_first")}}
	if len(u.genOpts) == 0 && len(smallPlug) == 0 && len(judgePlug) == 0 {
		u.genOpts, u.smallOpts, u.judgeOpts, u.disabled = none, none, none, true
		u.gen = line{i18n.T("settings.models.use.gen.none"), lookNone}
		u.small = line{i18n.T("settings.models.use.gen.none"), lookNone}
		u.judge = line{i18n.T("settings.models.use.judge.none"), lookNone}
		if isPluginRef(st.DefaultModel) { // its plugin stopped: say so, not "none"
			u.gen = line{i18n.Tf("settings.models.plugin_unavailable", st.DefaultModel), lookFail}
		}
		if isPluginRef(st.SmallModel) && plugSmall == "" {
			u.small = line{i18n.Tf("settings.models.plugin_unavailable", st.SmallModel), lookFail}
		}
		if isPluginRef(st.JudgeService) && plugJudge == "" {
			u.judge = line{i18n.Tf("settings.models.plugin_unavailable", st.JudgeService), lookFail}
		}
		return u
	}
	u.smallOpts = append([]kit.Option[string]{{Value: "", Label: i18n.T("settings.models.small.same")}}, u.genOpts...)
	u.smallOpts = append(u.smallOpts, smallPlug...)
	u.judgeOpts = []kit.Option[string]{{Value: "", Label: i18n.T("settings.models.use.judge.by_gen")}}
	for _, s := range services {
		if s.JudgeFormat != "" {
			u.judgeOpts = append(u.judgeOpts, kit.Option[string]{Value: s.Slug, Label: s.Name + " / " + s.JudgeModel})
		}
	}
	u.judgeOpts = append(u.judgeOpts, judgePlug...)
	if len(u.genOpts) == 0 { // only a plugin's small or judge model: those stay choosable
		u.genOpts = none
	}
	// A setting naming what isn't offered shows as 未设置, as core falls back past it.
	u.smallOpts, u.judgeOpts = unset(u.smallOpts, st.SmallModel), unset(u.judgeOpts, st.JudgeService)
	smallLine := func() {
		switch {
		case st.SmallModel == "":
			u.small = u.gen
			u.smallSvc = u.genSvc
		case u.smallSvc != nil:
			u.small = capLine(u.smallSvc, core.CapGen)
		case plugSmall != "":
			u.small = plugLine(plugSmall, pluginStatus, st.SmallModel)
		case isPluginRef(st.SmallModel):
			u.small = line{i18n.Tf("settings.models.plugin_unavailable", st.SmallModel), lookFail}
		default:
			u.small = line{i18n.Tf("settings.models.default.missing", st.SmallModel), lookFail}
		}
	}
	judgeLine := func() {
		switch {
		case u.judgeSvc != nil:
			u.judge = capLine(u.judgeSvc, core.CapJudge)
		case plugJudge != "":
			u.judge = plugLine(plugJudge, pluginStatus, st.JudgeService)
		case isPluginRef(st.JudgeService):
			u.judge = line{i18n.Tf("settings.models.plugin_unavailable", st.JudgeService), lookFail}
		}
	}
	if u.genSvc == nil && plugGen == "" {
		u.genOpts = unset(u.genOpts, st.DefaultModel)
		u.gen, u.judge = line{i18n.T("settings.models.use.gen.none"), lookNone}, line{i18n.T("settings.models.use.judge.none"), lookNone}
		if isPluginRef(st.DefaultModel) {
			u.gen = line{i18n.Tf("settings.models.plugin_unavailable", st.DefaultModel), lookFail}
		} else if st.DefaultModel != "" {
			u.gen = line{i18n.Tf("settings.models.default.missing", st.DefaultModel), lookFail}
		}
		smallLine()
		judgeLine()
		return u
	}
	if u.genSvc != nil {
		u.gen = capLine(u.genSvc, core.CapGen)
	} else {
		u.gen = plugLine(plugGen, pluginStatus, st.DefaultModel)
	}
	smallLine()
	// With no judge, core asks the small model, else (unset or gone) the default.
	judgeBy := cmp.Or(smallModel, plugSmall, genModel)
	if judgeLine(); u.judgeSvc == nil && !u.pluginJudge {
		u.judge, u.suggest = line{i18n.Tf("settings.models.use.judge.slow", judgeBy), lookSlow}, true
	}
	if u.gen.look == lookFail && u.genSvc != nil { // a plugin's failed test says so on its line
		end := i18n.T("settings.models.use.alert.end")
		if u.judge.look == lookFail || u.judgeSvc == nil && !u.pluginJudge && judgeBy == genModel {
			end = i18n.T("settings.models.use.alert.judge_too")
		}
		u.alert = i18n.Tf("settings.models.use.alert", u.genSvc.Name, failReason(u.genSvc.Status[core.CapGen])) + end
	}
	return u
}

// isPluginRef reports whether ref names a plugin's model (core's "plugin/<name>/<id>").
// pluginLook is a running plugin's chip in the list: 连接失败 once a model of
// it failed its last test, its latency once one passed, else 正常: it runs.
func pluginLook(p core.PluginModels, status map[string]core.CapStatus) line {
	l := line{i18n.T("settings.models.status.ok"), lookOK}
	for _, mod := range p.Models {
		switch st, ok := status[pluginRef(p.Plugin, mod.ID)]; {
		case ok && st.State != "ok":
			return line{i18n.T("settings.models.fail.error"), lookFail}
		case ok && l.text == i18n.T("settings.models.status.ok"):
			l.text = i18n.Tf("settings.models.test.ok", st.LatencyMs)
		}
	}
	return l
}

// svcCaps is the capabilities service s has on.
func svcCaps(s core.ModelService) []string {
	var caps []string
	if s.Kind != "" {
		caps = append(caps, core.CapGen)
	}
	if s.JudgeFormat != "" {
		caps = append(caps, core.CapJudge)
	}
	return caps
}

// pluginRef is how settings name plugin's model id.
func pluginRef(plugin, id string) string { return "plugin/" + plugin + "/" + id }

func isPluginRef(ref string) bool {
	rest, ok := strings.CutPrefix(ref, "plugin/")
	return ok && strings.Contains(rest, "/")
}

// unset puts v first as 未设置 when opts doesn't offer it, or as unavailable
// when it names a plugin's model: core does not fall back past that.
func unset(opts []kit.Option[string], v string) []kit.Option[string] {
	if slices.ContainsFunc(opts, func(o kit.Option[string]) bool { return o.Value == v }) {
		return opts
	}
	label := i18n.T("settings.models.default.none")
	if isPluginRef(v) {
		label = i18n.Tf("settings.models.plugin_unavailable", v)
	}
	return append([]kit.Option[string]{{Value: v, Label: label}}, opts...)
}

// capLine is a default's status line: its last test of capability c.
func capLine(s *core.ModelService, c string) line {
	st, ok := s.Status[c]
	switch {
	case !ok:
		return line{s.Name + " · " + i18n.T("settings.models.status.untested"), lookUntested}
	case st.State == "ok":
		return line{s.Name + " · " + i18n.Tf("settings.models.test.ok", st.LatencyMs), lookOK}
	}
	return line{s.Name + " · " + failReason(st), lookFail}
}

// plugLine is the 用途 line of a plugin's model labelled label: its last
// test from the list, else just the label.
func plugLine(label string, status map[string]core.CapStatus, ref string) line {
	switch st, ok := status[ref]; {
	case !ok:
		return line{label, lookNone}
	case st.State == "ok":
		return line{label + " · " + i18n.Tf("settings.models.test.ok", st.LatencyMs), lookOK}
	default:
		return line{label + " · " + failReason(st), lookFail}
	}
}

// failReason is why a test failed: the HTTP status, when known, and the code.
func failReason(st core.CapStatus) string {
	r := cmpTr("settings.models.fail."+st.Code, i18n.T("settings.models.fail.error"))
	if st.HTTPStatus > 0 {
		return strconv.Itoa(st.HTTPStatus) + " · " + r
	}
	return r
}

// svcLook is a service's status chip: Key 失效 when a capability's key was
// refused, 连接失败 when one failed otherwise, 未测试 while one is untested.
func svcLook(s core.ModelService) (look, string) {
	caps := svcCaps(s)
	l := lookOK
	for _, c := range caps {
		st, ok := s.Status[c]
		switch {
		case ok && st.State != "ok" && st.Code == "auth":
			return lookFail, i18n.T("settings.models.status.bad")
		case ok && st.State != "ok":
			l = lookFail
		case !ok && l == lookOK:
			l = lookUntested
		}
	}
	switch l {
	case lookFail:
		return l, i18n.T("settings.models.fail.error")
	case lookUntested:
		return l, i18n.T("settings.models.status.untested")
	}
	for _, c := range caps {
		if st, ok := s.Status[c]; ok && st.State == "ok" && st.LatencyMs > 0 {
			return lookOK, i18n.Tf("settings.models.test.ok", st.LatencyMs)
		}
	}
	return l, i18n.T("settings.models.status.ok")
}

var httpStatus = regexp.MustCompile(`HTTP \d{3}`)

// fetchFailure is why a fetch failed: the status the service answered when the error carries one.
func fetchFailure(err error) string {
	if st := httpStatus.FindString(err.Error()); st != "" {
		return strings.TrimPrefix(st, "HTTP ")
	}
	return humanize(err)
}

// loadAvatar asks core once for the favicon of the site s talks to.
func (m *modelsView) loadAvatar(s core.ModelService) {
	if _, asked := m.avatars[s.BaseURL]; asked || icons.BrandIcon(s.Provider) != nil {
		return
	}
	if m.avatars == nil {
		m.avatars = map[string]ui.ImageSource{}
	}
	m.avatars[s.BaseURL] = nil
	var image ui.ImageSource
	m.a.do(func(ctx context.Context) error {
		av, err := m.serviceAvatar(ctx, s.ID)
		if err == nil && len(av.Data) > 0 {
			image, err = avatarImage(av)
		}
		return err
	}, func(err error) {
		if err == nil && image != nil {
			m.avatars[s.BaseURL] = image
		}
	})
}

// avatarImage decodes an avatar core returned, SVG or bitmap.
func avatarImage(av core.Avatar) (ui.ImageSource, error) {
	if av.Format == "svg" {
		return ui.ParseSVG(av.Data)
	}
	return kit.DecodeBitmap(av.Data, kit.AvatarMaxSide)
}

// listRow is a clickable row of a bordered list; i > 0 draws a divider above it.
// Selected (on), it does not click.
func listRow(i int, on bool, onClick func(), children func()) ui.Element {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	b := kit.Pressable(kit.PressableOpts{Selected: on, OnClick: live.H(onClick)}).Style(style.Radius(0)).Style(style.Gap(th.Space(3))).Style(style.Padding(th.Space(3), th.Space(4)))
	if i > 0 {
		b.Style(style.BorderWidth(theme.Hairline, 0, 0, 0)).Style(style.BorderColor(t.Border))
	}
	return b.Children(children)
}
