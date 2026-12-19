package app

import (
	"cmp"
	"context"
	"errors"
	"net/mail"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/backend/ews"
	"github.com/godwit-email/godwit/backend/gmailapi"
	"github.com/godwit-email/godwit/backend/jmap"
	"github.com/godwit-email/godwit/backend/pop3"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/auth"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/sysproxy"
	"github.com/godwit-email/godwit/internal/theme"
)

// debounce is how long typing pauses before the provider is detected.
const debounce = 400 * time.Millisecond

var defaultSync = core.SyncRange{Limit: 2000}

type obStep int

const (
	stepPick obStep = iota
	stepPassword
	stepOAuth
	stepChecking
	stepDone
)

// testSecurity, set only by tests, replaces both servers' security: the fake
// servers on loopback speak plaintext, which the form never offers.
var testSecurity core.Security

// testGmailAPI, set only by tests, replaces a Gmail API slot with a fake server on loopback.
var testGmailAPI core.Server

var otherProvider = auth.Provider{ID: "other", Entries: auth.IMAPSMTP(auth.Server{}, auth.Server{}, "password")}

// imapOf, smtpOf and loginOf are p's IMAP and SMTP servers and how they sign in.
func imapOf(p auth.Provider) auth.Server { return p.Entry(auth.IMAP).Server }
func smtpOf(p auth.Provider) auth.Server { return p.Entry(auth.SMTP).Server }
func loginOf(p auth.Provider) string {
	if canGraph(p) && imapOf(p).Host == "" {
		return p.Entry(auth.Graph).Login
	}
	return p.Entry(auth.IMAP).Login
}

// onboarding adds an account: the first-run page (window) or the settings
// sheet. Steps: pick a provider, then a password or a browser sign-in, then
// the connection check, then the sender name and sync range.
type onboarding struct {
	a         *App
	sheet     bool // the settings sheet; else the first-run window
	open      bool // the sheet shows; Escape or a click outside clears it
	providers []auth.Provider

	step obStep
	gen  int // bumped as the step changes: async results of an older gen are dropped

	scroll kit.ScrollKeeper // the step's scrolling, as it is made anew; the next step starts at its top

	email, emailErr string
	detected        auth.Provider
	detectedSrc     auth.Source
	detectedFor     string // the address detected is for
	detectStop      func()

	prov                 auth.Provider
	askEmail             bool // the provider was picked before an address was typed
	focusEmail           bool // place the caret before a newly prefilled domain once
	secret, username     string
	foundUsername        string // the detected username in username, unless the user replaced it
	showSecret           bool
	tab                  int        // ownClientOffered's tabs: 0 the secret, 1 the browser with the user's own OAuth client
	client               clientForm // the browser tab's own OAuth client
	manual               bool
	imapHost, imapPort   string
	smtpHost, smtpPort   string
	smtpUsername         string // SMTP's own sign-in, "" the username and password
	smtpSecret           string
	showSMTPSecret       bool
	imapSec, smtpSec     core.Security
	proto                string              // the server form's receiving protocol: IMAP (""), auth.JMAP, auth.POP3 or auth.EWS (their Settings.Experimental*); auth.Graph for Outlook, its default
	jmapURL              string              // JMAP's session URL, in place of the IMAP server
	ewsURL               string              // the EWS URL, in place of the IMAP and SMTP servers; "" finds it by Autodiscover
	ewsAdvanced          bool                // the EWS URL field is shown: opened, or Autodiscover found nothing
	confirmed            map[string][]string // per lowercased email address: hosts outside its domain the user let Autodiscover send the password to
	jmapAuth             int                 // how JMAP signs in: 0 a password, 1 an API token
	flowID               string              // a finished sign-in, until the account takes it
	signIn               browserLogin
	oauthErr             error
	report               core.CheckReport
	checking, adding     bool
	receiveOnly          bool   // the user chose to add it though only SMTP failed
	mcpAllow             bool   // 允许 AI 工具访问这个账户, offered while the AI tools' scope is limited (ADR 0045)
	confetti             *burst // thrown as the check passes, dropped once it lands
	invalid, invalidNext string // the form's own settings-step failure, in words
	name                 string
	sync                 core.SyncRange
	again                bool  // finish starts over for another account
	addedID              int64 // the account added
	saveErr              error
	noMail, noContacts   bool // unticked 邮件 or 通讯录, for a provider whose sign-in reaches both (contactsPreset)

	// add saves the account: the Service's, swapped by tests.
	add func(context.Context, core.AccountInput) (core.Account, error)
}

func newOnboarding(a *App, sheet bool) *onboarding {
	return &onboarding{a: a, sheet: sheet, open: sheet, providers: append(a.svc.ListProviders(), otherProvider), sync: defaultSync,
		add: a.svc.AddAccount}
}

// openAddAccount shows the add-account sheet over the current page.
func (a *App) openAddAccount() { a.addAccount = newOnboarding(a, true) }

// closeAddAccount closes the sheet, cancelling its sign-in.
func (a *App) closeAddAccount() {
	if o := a.addAccount; o != nil {
		o.leave()
		a.addAccount = nil
	}
}

func (o *onboarding) Sidebar()                {}
func (o *onboarding) Title() (string, string) { return "", "" }
func (o *onboarding) refresh([]events.Event)  {}

// leave drops the step's work in flight and cancels its sign-in.
func (o *onboarding) leave() {
	o.gen++
	if o.detectStop != nil {
		o.detectStop()
		o.detectStop = nil
	}
	o.signIn.Stop()
	if o.flowID != "" {
		o.cancelFlow(o.flowID)
		o.flowID = ""
	}
}

func (o *onboarding) cancelFlow(id string) {
	oauth := o.a.oauth
	o.a.do(func(context.Context) error { oauth.Cancel(id); return nil }, nil)
}

func (o *onboarding) goTo(s obStep) {
	o.gen++
	o.step = s
	o.showSecret = false
}

func (o *onboarding) toPick() {
	o.leave()
	if o.askEmail && len(o.prov.Domains) > 0 && o.email == "@"+o.prov.Domains[0] {
		o.email = ""
	}
	o.step = stepPick
}

// reset starts over at the pick step, dropping what is in flight.
func (o *onboarding) reset() {
	o.leave()
	*o = onboarding{a: o.a, sheet: o.sheet, open: o.sheet, providers: o.providers, gen: o.gen, sync: defaultSync,
		add: o.add}
}

func validEmail(s string) bool {
	a, err := mail.ParseAddress(strings.TrimSpace(s))
	return err == nil && a.Name == ""
}

func providerName(p auth.Provider) string {
	if s := i18n.T("provider." + p.ID); s != "provider."+p.ID {
		return s
	}
	return p.Name
}

// listed reports whether p has its own tile: Lark (Feishu outside China)
// shares Feishu's, and the address's MX picks between them.
func listed(p auth.Provider) bool { return p.ID != "lark" }

// tileName is p's name on its tile: Feishu's is 飞书/Lark.
func tileName(p auth.Provider) string {
	if p.ID == "feishu" {
		return i18n.T("provider.feishu_lark")
	}
	return providerName(p)
}

// feishuOrLark reports whether p is behind the 飞书/Lark tile.
func feishuOrLark(p auth.Provider) bool { return p.ID == "feishu" || p.ID == "lark" }

// provName is the sign-in's provider name: 飞书/Lark from that tile until
// the address is found to be Feishu's.
func (o *onboarding) provName() string {
	if o.prov.ID == "feishu" && o.askEmail && !(o.detectedFor == o.email && o.detected.ID == "feishu") {
		return tileName(o.prov)
	}
	return providerName(o.prov)
}

func providerMark(p auth.Provider) string {
	if s := i18n.T("provider." + p.ID + ".mark"); s != "provider."+p.ID+".mark" {
		return s
	}
	return "@"
}

// secretName is what the provider's password is called: 授权码, 应用专用密码…,
// or API 令牌 when JMAP signs in with one.
func (o *onboarding) secretName() string {
	if o.apiToken() {
		return i18n.T("onboarding.login.api_token")
	}
	return i18n.T("onboarding.login." + loginOf(o.prov))
}

// apiToken: JMAP signs in with an API token.
func (o *onboarding) apiToken() bool { return o.jmap() && o.jmapAuth == 1 }

// scheduleDetect detects the provider of the address once typing pauses.
func (o *onboarding) scheduleDetect() {
	if o.detectStop != nil {
		o.detectStop()
	}
	email := o.email
	o.detectStop = o.a.after(debounce, func() {
		o.detectStop = nil
		o.detect(email, nil)
	})
}

// detect finds email's provider; then, if given, runs with it unless the
// step changed meanwhile.
func (o *onboarding) detect(email string, then func(auth.Provider)) {
	if !validEmail(email) {
		return
	}
	svc, gen := o.a.svc, o.gen
	var p auth.Provider
	var src auth.Source
	o.a.do(func(ctx context.Context) error {
		var err error
		p, src, err = svc.DetectProvider(ctx, strings.TrimSpace(email))
		return err
	}, func(err error) {
		if gen != o.gen || email != o.email {
			return
		}
		if err != nil {
			o.emailErr = humanize(err)
			return
		}
		o.detectedSrc = src
		o.found(p, email)
		if then != nil {
			then(p)
		}
	})
}

// found records p as email's provider. From the 飞书/Lark tile, it also says
// which of the two the sign-in is, unless the servers were edited; from the
// 其他邮箱 tile, a non-guess match fills in the servers unless edited.
func (o *onboarding) found(p auth.Provider, email string) {
	o.detected, o.detectedFor = p, email
	if o.step == stepPassword && feishuOrLark(o.prov) && feishuOrLark(p) && p.ID != o.prov.ID &&
		o.imapHost == imapOf(o.prov).Host && o.smtpHost == smtpOf(o.prov).Host {
		o.prov = p
		o.dropSMTPLogin(smtpOf(p).Host)
		o.imapHost, o.smtpHost = imapOf(p).Host, smtpOf(p).Host
	}
	if o.step == stepPassword && o.prov.ID == "other" && o.imapHost == imapOf(o.prov).Host && o.smtpHost == smtpOf(o.prov).Host {
		if o.detectedSrc == auth.SourceGuess {
			p = otherProvider // the servers found for the address typed before are not this one's
		}
		if imapOf(p) != imapOf(o.prov) || smtpOf(p) != smtpOf(o.prov) {
			o.prov.Entries = auth.IMAPSMTP(imapOf(p), smtpOf(p), loginOf(o.prov))
			o.setServers(p)
		}
		o.setUsername(p.Username)
	}
}

// setServers fills the server fields with p's, or the defaults if it has none.
func (o *onboarding) setServers(p auth.Provider) {
	o.dropSMTPLogin(smtpOf(p).Host)
	o.imapHost, o.imapPort, o.imapSec = imapOf(p).Host, strconv.Itoa(imapOf(p).Port), imapOf(p).Security
	o.smtpHost, o.smtpPort, o.smtpSec = smtpOf(p).Host, strconv.Itoa(smtpOf(p).Port), smtpOf(p).Security
	if imapOf(p).Host == "" {
		o.imapPort, o.imapSec, o.smtpPort, o.smtpSec = "993", core.SecurityTLS, "465", core.SecurityTLS
	}
}

// dropSMTPLogin clears the SMTP login typed for another sending server than host.
func (o *onboarding) dropSMTPLogin(host string) {
	if host != o.smtpHost {
		o.smtpUsername, o.smtpSecret, o.showSMTPSecret = "", "", false
	}
}

// setUsername fills the username with the detected one; what the user typed stays.
func (o *onboarding) setUsername(u string) {
	if o.username == o.foundUsername {
		o.username = u
	}
	o.foundUsername = u
}

// next goes on from the address to its provider's sign-in.
func (o *onboarding) next() {
	if !validEmail(o.email) {
		o.emailErr = i18n.T("onboarding.email.invalid")
		return
	}
	o.emailErr = ""
	if o.detectedFor == o.email {
		o.choose(o.detected)
		return
	}
	o.detect(o.email, o.choose)
}

// choose takes p's servers and goes to its sign-in.
func (o *onboarding) choose(p auth.Provider) {
	manualTile := imapOf(p).Host == "" && !canGraph(p)
	if feishuOrLark(p) && o.detectedFor == o.email && feishuOrLark(o.detected) {
		p = o.detected // the 飞书/Lark tile for an address already found
	}
	if manualTile && o.detectedFor == o.email && o.detectedSrc != auth.SourceGuess && imapOf(o.detected).Host != "" {
		p.Entries, p.Username = auth.IMAPSMTP(imapOf(o.detected), smtpOf(o.detected), loginOf(p)), o.detected.Username
	}
	if p.ID != o.prov.ID { // what was typed or imported is for the provider it was given to
		o.secret, o.client = "", clientForm{}
		if o.proto == auth.Graph {
			o.proto = ""
		}
		if canGraph(p) { // Outlook's IMAP refuses sessions now and then (#981); IMAP stays a tab away
			o.proto = auth.Graph
		}
	}
	o.prov, o.tab = p, 0
	o.setServers(p)
	o.setUsername(p.Username)
	o.manual = manualTile
	o.askEmail = !validEmail(o.email)
	o.focusEmail = false
	if loginOf(p) == "oauth" {
		if canGraph(p) {
			o.oauthErr = nil
			o.goTo(stepOAuth)
			return
		}
		o.startOAuth()
		return
	}
	if o.email == "" && len(p.Domains) > 0 {
		o.email = "@" + p.Domains[0]
		o.focusEmail = true
	}
	o.goTo(stepPassword)
}

// startOAuth signs in in the browser; a finished sign-in goes on to the check.
func (o *onboarding) startOAuth() {
	o.leave()
	o.step, o.oauthErr = stepOAuth, nil
	gen := o.gen
	var client core.OAuthClient
	if o.ownClient() {
		client = o.client.client(publicClient(o.prov))
	}
	o.signIn.Start(o.a, signInRequest{Provider: o.prov.ID, Hint: strings.TrimSpace(o.email), Client: client}, func(s signIn, err error) {
		switch {
		case gen != o.gen: // the step moved on without leave
			if err == nil {
				o.cancelFlow(s.Flow)
			}
		case err != nil:
			o.oauthErr = err
		default:
			o.email, o.flowID = s.Email, s.Flow
			o.connect()
		}
	})
}

func (o *onboarding) openURL(url string) {
	plat, a := o.a.plat, o.a
	a.do(func(context.Context) error { return plat.OpenURL(url) }, a.toastErr)
}

// jmap: the account is added over JMAP, its servers form says.
func (o *onboarding) jmap() bool { return o.proto == auth.JMAP && !o.oauth() }

// pop3: the account is added over POP3, its servers form says.
func (o *onboarding) pop3() bool { return o.proto == auth.POP3 && !o.oauth() }

// ews: the account is added over EWS, its servers form says.
func (o *onboarding) ews() bool { return o.proto == auth.EWS && !o.oauth() }

// canGraph: p offers Microsoft Graph (Outlook).
func canGraph(p auth.Provider) bool { return p.Entry(auth.Graph).Protocol == auth.Graph }

// graph: the account is added over Microsoft Graph.
func (o *onboarding) graph() bool {
	return o.proto == auth.Graph && o.prov.Entry(auth.Graph).Protocol == auth.Graph
}

// gmailAPI: the Gmail account is added over the Gmail REST API with the user's own OAuth client.
func (o *onboarding) gmailAPI() bool {
	return o.proto == auth.GmailAPI && o.prov.ID == "gmail" && o.ownClient()
}

// recvStep is the check's receiving step: imap, jmap, pop3, ews, graph or gmailapi.
func (o *onboarding) recvStep() string {
	switch {
	case o.jmap():
		return auth.JMAP
	case o.ews():
		return auth.EWS
	case o.pop3():
		return auth.POP3
	case o.graph():
		return auth.Graph
	case o.gmailAPI():
		return auth.GmailAPI
	}
	return auth.IMAP
}

// checkSteps are the check's steps before it reports: a JMAP account sends
// through its session (jmap_send), and an EWS, Graph or Gmail API one through
// the server it receives from, so it has no sending step.
func (o *onboarding) checkSteps() []core.CheckStep {
	steps := []core.CheckStep{{Name: "settings"}, {Name: o.recvStep()}, {Name: "smtp"}}
	switch {
	case o.jmap():
		steps[2].Name = "jmap_send"
	case o.ews(), o.graph(), o.gmailAPI():
		return steps[:2]
	}
	return steps
}

// ewsServer is the slot an EWS URL gives, as jmapServer reads it; the URL
// must name the endpoint's path.
func ewsServer(raw string) (core.Server, bool) {
	s, ok := jmapServer(raw)
	s.Protocol = auth.EWS
	return s, ok && s.Path != ""
}

// jmapServer is the receiving slot a JMAP session URL gives: https, or http
// to this computer; /.well-known/jmap is discovery, the slot's empty Path.
func jmapServer(raw string) (core.Server, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		u.Scheme != "https" && !(u.Scheme == "http" && sysproxy.OnThisComputer(u.Hostname())) {
		return core.Server{}, false
	}
	s := core.Server{Protocol: auth.JMAP, Host: u.Hostname(), Port: 443, Security: core.SecurityTLS, Path: u.EscapedPath()}
	if u.Scheme == "http" {
		s.Port, s.Security = 80, core.SecurityNone
	}
	if p := u.Port(); p != "" {
		if s.Port, err = strconv.Atoi(p); err != nil {
			return core.Server{}, false
		}
	}
	if s.Path == "/" || s.Path == "/.well-known/jmap" {
		s.Path = ""
	}
	return s, true
}

// defaultJMAPURL is where JMAP is discovered: the provider's JMAP server,
// else the address's domain.
func (o *onboarding) defaultJMAPURL() string {
	host := o.prov.Entry(auth.JMAP).Host
	if host == "" {
		_, host, _ = strings.Cut(strings.TrimSpace(o.email), "@")
	}
	return "https://" + host + "/.well-known/jmap"
}

func (o *onboarding) input() core.AccountInput {
	ip, _ := strconv.Atoi(strings.TrimSpace(o.imapPort))
	sp, _ := strconv.Atoi(strings.TrimSpace(o.smtpPort))
	in := core.AccountInput{Email: strings.TrimSpace(o.email), Name: strings.TrimSpace(o.name), Username: strings.TrimSpace(o.username),
		Receiving: core.Server{Host: strings.TrimSpace(o.imapHost), Port: ip, Security: o.imapSec},
		Sending:   core.Server{Host: strings.TrimSpace(o.smtpHost), Port: sp, Security: o.smtpSec}, Provider: o.prov.ID, ReceiveOnly: o.receiveOnly}
	if o.jmap() {
		in.Receiving, _ = jmapServer(o.jmapURL)
		in.Sending = in.Receiving
	}
	if o.ews() {
		in.Receiving = core.Server{Protocol: auth.EWS}                       // Autodiscover finds it
		if u := cmp.Or(strings.TrimSpace(o.ewsURL), o.report.URL); u != "" { // typed in, or found by the check
			in.Receiving, _ = ewsServer(u)
		}
		in.Sending, in.ConfirmedHosts = in.Receiving, o.confirmed[strings.ToLower(in.Email)]
	}
	if o.pop3() {
		in.Receiving.Protocol = auth.POP3
	}
	if o.graph() {
		g := o.prov.Entry(auth.Graph)
		in.Receiving = core.Server{Protocol: auth.Graph, Host: g.Host, Port: g.Port, Security: g.Security}
		in.Sending = in.Receiving
	}
	if o.gmailAPI() {
		in.Receiving = core.Server{Protocol: auth.GmailAPI, Host: "gmail.googleapis.com", Port: 443, Security: core.SecurityTLS}
		if testGmailAPI.Host != "" {
			in.Receiving = testGmailAPI
		}
		in.Sending = in.Receiving
	}
	if o.oauth() {
		in.OAuthFlowID = o.flowID
	} else {
		in.Password = o.secret
		if !o.jmap() && !o.ews() {
			in.SendUsername, in.SendPassword = strings.TrimSpace(o.smtpUsername), o.smtpSecret
		}
	}
	if o.apiToken() {
		in.Receiving.Auth, in.Sending.Auth = core.AuthAPIToken, core.AuthAPIToken
	}
	if testSecurity != "" && !o.ews() && !o.jmap() && !o.gmailAPI() && (!o.graph() || sysproxy.OnThisComputer(in.Receiving.Host)) { // a JMAP, EWS or Gmail API slot says its own
		in.Receiving.Security, in.Sending.Security = testSecurity, testSecurity
	}
	return in
}

// connect checks the account; a pass goes on to the done step, a failure
// stays to show which step failed.
func (o *onboarding) connect() {
	if (feishuOrLark(o.prov) || o.prov.ID == "other" && o.askEmail) && o.detectedFor != o.email && validEmail(o.email) {
		o.detect(o.email, func(auth.Provider) { o.connect() }) // Feishu or Lark, or this address's servers, first
		return
	}
	from := o.step
	o.goTo(stepChecking)
	o.checking, o.report, o.receiveOnly = true, core.CheckReport{}, false
	if o.invalid, o.invalidNext = o.validate(); o.invalid != "" {
		o.checking = false
		o.report.Steps = o.checkSteps()
		o.report.Steps[0].Kind = core.KindInvalid
		for i := range o.report.Steps[1:] {
			o.report.Steps[i+1].Skipped = true
		}
		return
	}
	gen, svc, in := o.gen, o.a.svc, o.input()
	var r core.CheckReport
	o.a.do(func(ctx context.Context) error {
		var err error
		r, err = svc.CheckAccount(ctx, in)
		return err
	}, func(err error) {
		if gen != o.gen {
			return
		}
		o.checking = false
		if err != nil {
			o.a.toastErr(err)
			o.goTo(from)
			return
		}
		o.report = r
		if o.ews() && len(r.Steps) > 1 && r.Steps[1].Detail == ews.ReasonNoAutodiscover {
			o.ewsAdvanced = true // the user types the URL in
		}
		if r.OK() {
			o.goTo(stepDone)
			b := newBurst()
			o.confetti = b
			o.a.after(confettiLife, func() {
				if o.confetti == b {
					o.confetti = nil
				}
			})
		}
	})
}

// validate checks the form as core's settings step does, saying what is
// wrong and what to do in the user's words: what core says is English.
func (o *onboarding) validate() (reason, next string) {
	if !validEmail(o.email) {
		return i18n.T("onboarding.invalid.email"), i18n.T("onboarding.next.email")
	}
	if o.oauth() {
		return "", ""
	}
	servers := []struct{ proto, host, port string }{{strings.ToUpper(o.recvStep()), o.imapHost, o.imapPort}, {"SMTP", o.smtpHost, o.smtpPort}}
	if o.jmap() {
		if _, ok := jmapServer(o.jmapURL); !ok {
			return i18n.T("onboarding.invalid.jmap_url"), i18n.T("onboarding.next.host")
		}
		servers = nil
	}
	if o.ews() {
		if _, ok := ewsServer(o.ewsURL); !ok && strings.TrimSpace(o.ewsURL) != "" {
			return i18n.T("onboarding.invalid.ews_url"), i18n.T("onboarding.next.host")
		}
		servers = nil
	}
	for _, sv := range servers {
		if strings.TrimSpace(sv.host) == "" {
			return i18n.Tf("onboarding.invalid.host", sv.proto), i18n.T("onboarding.next.host")
		}
		if p, err := strconv.Atoi(strings.TrimSpace(sv.port)); err != nil || p < 1 || p > 65535 {
			return i18n.Tf("onboarding.invalid.port", sv.proto, strings.TrimSpace(sv.port)), i18n.T("onboarding.next.port")
		}
	}
	if o.secret == "" {
		return i18n.Tf("onboarding.invalid.secret", o.secretName()), i18n.T("onboarding.next.secret")
	}
	return "", ""
}

// retry goes back to the sign-in after a failed check, keeping what was typed.
func (o *onboarding) retry(manual bool) {
	if o.oauth() {
		o.startOAuth()
		return
	}
	o.manual = o.manual || manual
	o.goTo(stepPassword)
}

// finish adds the account with the sync range chosen, in one write, so its
// first sync never runs with another range. again
// starts over for another account; else the window goes to the mail and
// the sheet closes onto the account's settings. The form is disabled while
// it saves, so what is saved is what shows.
func (o *onboarding) finish(again bool) {
	if o.adding {
		return
	}
	o.adding, o.again, o.saveErr = true, again, nil
	a, add, in, id := o.a, o.add, o.input(), o.addedID
	sync := o.sync
	in.Sync = &sync
	gen := o.gen
	link := o.contactsPreset()
	if !o.sheet || o.noContacts {
		link = ""
	}
	var linkErr error
	allow := o.mcpAllow && a.mcpScope.Scoped
	a.do(func(ctx context.Context) error {
		if id == 0 {
			acc, err := add(ctx, in)
			if err != nil {
				return err
			}
			id = acc.ID
			if link != "" { // the same sign-in, for its address book; the account stays without it
				linkErr = a.linkAddressBook(ctx, id, link, in.Email)
			}
		}
		return nil
	}, func(err error) {
		o.adding = false
		if id != 0 && o.addedID == 0 {
			o.addedID, o.flowID = id, "" // the account took the sign-in
			if allow {
				// Whole, saved as every scope change is: a failure shows, and the account stays out.
				a.setMCPScope(scopeWith(a.mcpScope, a.accounts, id, true))
			}
			a.load()
		}
		if link == core.PresetGoogle {
			a.plat.ShowWindow() // back from the browser
		}
		if linkErr != nil && !errors.Is(linkErr, context.Canceled) {
			a.toastErr(linkErr)
		}
		if gen != o.gen { // the sheet closed meanwhile
			return
		}
		if err != nil {
			o.saveErr = err
			return
		}
		switch {
		case again:
			o.reset()
		case o.sheet:
			a.addAccount = nil
			a.navigate(Route{Page: PageSettings, Settings: "account:" + strconv.FormatInt(id, 10)})
		default:
			o.reset()
			a.navigate(Route{Page: PageMail, View: core.View{Unified: "inbox"}})
			a.history = nil // not back to the onboarding
		}
	})
}

// Content is the first-run window: the privacy promises on the window's
// material on the left, the steps on a panel on the right.
func (o *onboarding) Content() { live.Page(o.content) }

func (o *onboarding) content() {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	ui.Row().Style(style.Grow(1), style.Align(style.Stretch), style.Gap(th.Space(2)), style.Margin(0, th.Space(2), th.Space(2), th.Space(2))).Children(func() {
		ui.Column().Style(style.Width(theme.AsideWidth), style.NoShrink(true), style.Padding(th.Space(12), th.Space(10)), style.Gap(th.Space(7))).Children(func() {
			ui.Row().Style(style.Gap(th.Space(2))).Children(func() {
				ui.Box().Style(style.Width(th.Space(11)), style.Height(th.Space(6.5))).Style(style.NoShrink(true), style.Align(style.Center), style.Justify(style.Center)).Children(func() { // the mark's box is square: its bird is the width of this one
					ui.Icon(logo).Style(style.Width(th.Space(12.5)), style.Height(th.Space(12.5))).Style(style.NoShrink(true))
				})
				kit.Text(i18n.T("onboarding.brand"), t.Text.Xl).Style(style.FontWeight(600))
			})
			ui.Column().Style(style.Gap(th.Space(2.5))).Children(func() {
				kit.Text(i18n.T("onboarding.headline"), t.Text.X3l).Style(style.FontWeight(600))
				lineText(i18n.T("onboarding.lede"), t.Text.Sm).Style(style.TextColor(t.Muted))
			})
			ui.Column().Style(style.Gap(th.Space(4))).Children(func() {
				for _, p := range []struct{ icon, key string }{{"lock", "keychain"}, {"monitor", "local"}, {"sparkles", "ai"}} {
					ui.Row().Style(style.Gap(th.Space(3)), style.Align(style.Start)).Children(func() {
						ui.Icon(icons.Get(p.icon)).Style(style.Width(theme.IconMd), style.Height(theme.IconMd)).Style(style.Margin(th.Space(0.5), 0, 0, 0), style.TextColor(t.Subdued))
						ui.Column().Style(style.Gap(th.Space(0.5)), style.Shrink(1)).Children(func() {
							lineText(i18n.T("onboarding.promise."+p.key), t.Text.Sm).Style(style.FontWeight(500))
							kit.Text(i18n.T("onboarding.promise."+p.key+".sub"), t.Text.Xs).Style(style.TextColor(t.Muted))
						})
					})
				}
			})
			ui.Spacer()
			lineText(i18n.T("onboarding.license"), t.Text.Xs).Style(style.TextColor(t.Muted))
		})
		kit.Panel(panelRadius()).Style(style.Grow(1)).Style(style.Shrink(1)).Children(func() { // Windows rounds 8, as the main window
			o.scroll.Track(ui.ScrollView().Style(style.Grow(1)), o.step).Children(func() {
				ui.Column().Style(style.Width(style.Fill), style.Align(style.Center)).Children(func() {
					ui.Column().Style(style.Width(style.Fill), style.MaxWidth(theme.FormMaxWidth), style.Padding(th.Space(12), th.Space(8)), style.Gap(th.Space(5))).Children(func() { o.body() })
				})
			})
		})
	})
}

// sheetView is the add-account dialog; closing it cancels the sign-in.
func (o *onboarding) sheetView() {
	c := ui.Current()
	desc := live.F(func() string {
		switch {
		case o.step == stepPick: // the dialog's header says what the pick step's heading would
			return i18n.T("onboarding.pick.sub")
		case o.step == stepPassword && o.hintInDesc():
			return strings.TrimSpace(o.email) + " · " + o.hintTitle()
		}
		return ""
	})
	kit.Dialog(live.Sig(&o.open), i18n.T("onboarding.sheet.title"), kit.DialogOpts{Close: i18n.T("common.close"), DescText: desc}, func() {
		ui.Column().Style(style.Gap(ui.Untrack(c.Theme).Space(4))).Children(func() { live.Page(o.body) })
	}, nil)
	ui.Watch(live.F(func() bool { return o.open }), func(open, _ bool) {
		if !open {
			o.a.closeAddAccount()
			live.Bump()
		}
	})
}

// hintTitle is the sign-in hint's headline for the provider, "" when it has none.
func (o *onboarding) hintTitle() string {
	if hint := tr("onboarding.hint." + o.prov.ID); hint != "" {
		return hint
	}
	if login := loginOf(o.prov); tr("onboarding.hint."+login) != "" {
		return i18n.Tf("onboarding.hint."+login, o.provName())
	}
	return ""
}

// hintInDesc: the sheet's header carries the address and the hint's headline,
// so the provider row is left out.
func (o *onboarding) hintInDesc() bool {
	return o.sheet && !o.askEmail && !o.ownClient() && strings.TrimSpace(o.email) != "" && o.hintTitle() != ""
}

func (o *onboarding) body() {
	c := ui.Current()
	th := ui.Untrack(c.Theme)
	gap := th.Space(5) // the window's; the sheet's body is one step tighter
	if o.sheet {
		gap = th.Space(4)
	}
	switch o.step {
	case stepPick:
		o.pickView()
	case stepPassword:
		ui.Column().Style(style.Gap(gap)).Children(func() { o.passwordView() })
	case stepOAuth:
		ui.Column().Style(style.Gap(gap)).Children(func() { o.oauthView() })
	case stepChecking:
		ui.Column().Style(style.Gap(gap)).Children(func() { o.checkView() })
	case stepDone:
		o.doneView()
	}
}

func heading(title, sub string) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	ui.Column().Style(style.Gap(th.Space(1.5))).Children(func() {
		lineText(title, t.Text.Xl).Style(style.FontWeight(600))
		if sub != "" {
			lineText(sub, t.Text.Sm).Style(style.TextColor(t.Muted))
		}
	})
}

// lineText is s at size with the design's normal line: taller with CJK in it.
func lineText(s string, size float32) ui.Element {
	return kit.Text(s, size)
}

// mark is a provider's mark: its logo (icons.Brand) on a white tile, else
// its letters on a transparent square.
func mark(p auth.Provider, size float32) {
	if b := icons.Brand(p.ID); b != nil {
		markTile(b, size)
		return
	}
	t := theme.Of()
	text := providerMark(p)
	if text == "@" { // no mark of its own (其他邮箱): a mail icon, as the CardDAV tile's
		iconMark("mail", size)
		return
	}
	fs := t.Text.Xs
	if size >= theme.MarkLg {
		fs = t.Text.Sm
	}
	ui.Box().Style(style.Width(size), style.Height(size)).Style(style.Align(style.Center), style.Justify(style.Center)).Children(func() {
		kit.Text(text, fs).Style(style.FontWeight(500)).Style(style.LineHeight(theme.LineTight)).Style(style.TextColor(t.Subdued))
	})
}

// markTile is img on a mark's white tile: a provider's logo or an account's
// uploaded icon, which covers the tile.
func markTile(img ui.ImageSource, size float32) {
	t := theme.Of()
	r := min(t.Radius.Lg, size/4) // a quarter of larger marks
	if size <= theme.MarkSm {
		r = t.Radius.Sm
	}
	if size >= theme.MarkXl {
		r = t.Radius.Xl
	}
	tile := ui.Box().Style(style.Width(size), style.Height(size)).Style(style.NoShrink(true), style.Radius(r), style.Overflow(style.Clip), style.Background(t.MarkTile))
	if size <= theme.MarkSm {
		// The logo fills the tile, at a size its levels halve to, sharp, under a one device pixel outline.
		kit.Elevate(tile, theme.ShadowXs).Children(func() {
			ui.Image(func() ui.ImageSource { return img }).Fit(ui.Cover).Style(style.Width(size), style.Height(size))
			ui.Box().Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Radius(r), style.BorderWidth(theme.Hairline), style.BorderColor(t.Outline)).Style(style.Width(size), style.Height(size))
		})
		return
	}
	tile.Style(style.BorderWidth(theme.Stroke), style.BorderColor(t.Outline))
	in := size - 2*theme.Stroke // inside the outline: a full-size logo would sit off centre, clipped
	kit.Elevate(tile, theme.ShadowXs).Children(func() {
		ui.Image(func() ui.ImageSource { return img }).Fit(ui.Cover).Style(style.Width(in), style.Height(in))
	})
}

// disabled is a bool, or a function the button follows (what is typed).
func primary[D ui.BoolValue](label string, disabled D) ui.Element {
	return kit.Button(label, kit.ButtonOpts{Size: kit.SizeLg}).Disabled(disabled).Style(style.Width(style.Fill))
}

func (o *onboarding) emailSuggestions() []string {
	local, domain, _ := strings.Cut(strings.TrimSpace(o.email), "@")
	if !validEmail(local + "@example.com") {
		return nil
	}
	var suggestions []string
	for _, p := range o.providers {
		for _, d := range p.Domains {
			if strings.HasPrefix(d, strings.ToLower(domain)) {
				suggestions = append(suggestions, local+"@"+d)
			}
		}
	}
	return suggestions
}

func (o *onboarding) pickView() {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	if !o.sheet {
		heading(i18n.T("onboarding.pick.title"), i18n.T("onboarding.pick.sub"))
	}
	ui.Column().Style(style.Gap(th.Space(1.5))).Children(func() {
		ui.Row().Style(style.Gap(th.Space(2)), style.Align(style.Start)).Children(func() {
			var box ui.Element
			var detected func()
			var leading func()
			if o.sheet { // the sheet names its field inside it
				leading = func() { // a click on the name focuses the field
					kit.Pressable(kit.PressableOpts{Bare: true, OnClick: func() { defer live.Bump(); o.focusEmail = true }}).Children(func() {
						kit.Text(i18n.T("onboarding.email"), t.Text.Sm).Style(style.TextColor(t.Muted))
					})
				}
			}
			if o.detectedFor == o.email && o.email != "" && o.detected.ID != "other" {
				detected = func() {
					kit.Badge(i18n.Tf("onboarding.detected", providerName(o.detected))).Style(style.Margin(0, th.Space(2), 0, 0))
				}
			}
			in := kit.Input(live.Sig(&o.email), kit.InputOpts{Placeholder: i18n.T("onboarding.email.placeholder"), Size: kit.SizeLg, InvalidIf: live.F(func() bool { return o.emailErr != "" }),
				Autocomplete: true, Suggest: live.F(o.emailSuggestions), Leading: leading, Trailing: detected, Box: &box})
			in.Label(i18n.T("onboarding.email"))
			box.Style(style.Grow(1)).Style(style.MinWidth(0))
			if o.focusEmail { // the caret before a prefilled domain: not where the platform puts it (the end, on Windows)
				in.Focus()
				in.SetTextSelection(0, 0)
				o.focusEmail = false
			}
			o.caretBeforeDomain(in)
			in.OnChange(func() {
				live.Sync()
				defer live.Typed() // typing: the page stays, and the field its focus
				o.emailErr = ""
				o.scheduleDetect()
			})
			in.OnSubmit(func() {
				live.Sync()
				defer live.Bump()
				o.next()
			})
			if !o.sheet {
				kit.Button(i18n.T("common.continue"), kit.ButtonOpts{Size: kit.SizeLg}).Disabled(live.F(func() bool { return strings.TrimSpace(o.email) == "" })).Style(style.NoShrink(true)).OnClick(live.H(o.next))
			}
		})
		if o.emailErr != "" {
			kit.Text(o.emailErr, t.Text.Xs).Style(style.TextColor(t.Danger))
		}
	})
	sp := o.a.pages[PageSettings].(*settingsPage)
	if o.sheet { // the sheet: a full-width continue, then the rule the providers hang under
		primary(i18n.T("common.continue"), live.F(func() bool { return strings.TrimSpace(o.email) == "" })).OnClick(live.H(o.next))
		ui.Row().Style(style.Gap(th.Space(3)), style.Align(style.Center)).Children(func() {
			kit.Separator(false).Style(style.Grow(1))
			lineText(i18n.T("onboarding.or_pick"), t.Text.Xs).Style(style.TextColor(t.Muted))
			kit.Separator(false).Style(style.Grow(1))
		})
	}
	ui.Column().Style(style.Gap(th.Space(2))).Children(func() {
		if !o.sheet { // the window's providers hang under their title and the import button
			ui.Row().Style(style.Align(style.Center)).Children(func() {
				lineText(i18n.T("onboarding.or_pick"), t.Text.Xs).Style(style.FontWeight(500), style.Grow(1))
				kit.Button(i18n.T("settings.import_accounts"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm, Disabled: sp.importing}).OnClick(live.H(sp.importAccounts))
			})
		}
		type tile struct {
			name, how string
			mark      func(size float32)
			click     func()
		}
		var tiles []tile
		for _, p := range o.providers {
			if !listed(p) {
				continue
			}
			how := i18n.T("onboarding.login." + loginOf(p))
			if p.ID == "other" {
				how = i18n.T("onboarding.login.manual")
			}
			tiles = append(tiles, tile{tileName(p), how, func(size float32) { mark(p, size) }, func() { o.choose(p) }})
		}
		if o.sheet { // an address book with no mail account: Nextcloud, Radicale and the like
			tiles = append(tiles, tile{i18n.T("onboarding.contacts_only"), i18n.T("onboarding.contacts_only.sub"),
				func(size float32) { presetMark(core.PresetCustom, size) }, func() { o.a.openAddressBook(core.PresetCustom, "", "") }})
		}
		for i := 0; i < len(tiles); i += 2 {
			ui.Row().Style(style.Gap(th.Space(2)), style.Align(style.Stretch)).Children(func() {
				for _, tl := range tiles[i:min(i+2, len(tiles))] {
					card := kit.Pressable(kit.PressableOpts{Bare: true, OnClick: live.H(tl.click)}).Label(tl.name).Style(style.Grow(1)).Style(style.Basis(0)).Style(style.Gap(th.Space(2.5)))
					markSize := float32(theme.MarkMd)
					if o.sheet { // the sheet's tiles are a fixed 48; the window's grow round a larger mark
						card.Style(style.Height(th.Space(12))).Style(style.PaddingX(th.Space(3)))
					} else {
						card.Style(style.Padding(th.Space(2)))
						markSize = th.Space(8)
					}
					kit.ChoiceCard(card, kit.ChoiceCardOpts{}, func() {
						tl.mark(markSize)
						ui.Column().Style(style.Shrink(1)).Children(func() {
							lineText(tl.name, t.Text.Sm).Style(style.SingleLine(true))
							lineText(tl.how, t.Text.Xs).Style(style.TextColor(t.Muted), style.SingleLine(true))
						})
					})
				}
			})
		}
	})
	if o.sheet {
		ui.Row().Style(style.Width(style.Fill), style.Justify(style.Center)).Children(func() {
			kit.Button(i18n.T("settings.import_accounts"), kit.ButtonOpts{Variant: kit.Link, Size: kit.SizeSm, Disabled: sp.importing}).OnClick(live.H(sp.importAccounts))
		})
	}
}

func (o *onboarding) backLink() {
	// The arrow is an icon; the accessible name keeps the catalog's "← …".
	kit.Button(strings.TrimPrefix(i18n.T("onboarding.change"), "← "), kit.ButtonOpts{Variant: kit.Link, Size: kit.SizeSm, Icon: "arrow-left"}).
		Label(i18n.T("onboarding.change")).Style(style.AlignSelf(style.Start)).OnClick(live.H(o.toPick))
}

func (o *onboarding) providerHeader(sub string) { o.titledHeader(o.provName(), sub) }

// titledHeader is the provider's mark beside title and the line under it.
func (o *onboarding) titledHeader(title, sub string) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	ui.Row().Style(style.Gap(th.Space(3)), style.Align(style.Center)).Children(func() {
		mark(o.prov, theme.MarkLg)
		ui.Column().Children(func() {
			lineText(title, t.Text.Xl).Style(style.FontWeight(600))
			if sub != "" {
				lineText(sub, t.Text.Sm).Style(style.TextColor(t.Muted))
			}
		})
	})
}

// tr is key's message, or "" when the catalog has none.
func tr(key string) string {
	if s := i18n.T(key); s != key {
		return s
	}
	return ""
}

func secretInput(secret *string, shown *bool) *ui.TextInputElement {
	in := kit.Input(live.Sig(secret), kit.InputOpts{Size: kit.SizeLg, Trailing: func() {
		live.On(func() bool { return *shown }, func(on bool) {
			icon, tip := "eye", i18n.T("onboarding.secret.show")
			if on {
				icon, tip = "eye-off", i18n.T("onboarding.secret.hide")
			}
			kit.IconButton(icon, tip, kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeSm}).OnClick(func() { defer live.Bump(); *shown = !*shown })
		})
	}})
	in.Password(live.F(func() bool { return !*shown }))
	return in
}

func secretWhitespaceHint(secret *string) {
	cleaned := func() string {
		return strings.Map(func(r rune) rune {
			if unicode.IsSpace(r) || r == '\u200b' || r == '\ufeff' {
				return -1
			}
			return r
		}, *secret)
	}
	// As the secret is typed or pasted.
	live.Show(func() bool { return cleaned() != *secret }, func() {
		kit.Alert(kit.ToneWarning, i18n.T("onboarding.secret.whitespace"), func() {
			kit.Button(i18n.T("onboarding.secret.clean"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm, Tone: kit.ToneWarning}).Style(style.NoShrink(true)).OnClick(func() {
				live.Sync()
				defer live.Bump()
				*secret = cleaned()
			})
		})
	})
}

// caretBeforeDomain puts in's caret before the provider's domain while
// nothing was typed, however the field gets the focus: given back as its
// page is made anew (a field made anew has it at the end), or late, as the
// step it is in comes in. Set again once it is mounted.
func (o *onboarding) caretBeforeDomain(in *ui.TextInputElement) {
	if len(o.prov.Domains) == 0 || o.email != "@"+o.prov.Domains[0] {
		return
	}
	pre := o.email
	in.SetTextSelection(0, 0)
	ui.Current().Post(func() {
		if o.email == pre {
			in.SetTextSelection(0, 0)
		}
	})
}

func (o *onboarding) passwordView() {
	o.backLink()
	sub := strings.TrimSpace(o.email)
	if o.askEmail {
		sub = ""
	}
	if !o.hintInDesc() {
		o.providerHeader(sub)
	}
	if o.askEmail {
		ui.Field(i18n.T("onboarding.email"), func() {
			placeholder := i18n.T("onboarding.email.placeholder")
			if len(o.prov.Domains) > 0 {
				placeholder = "you@" + o.prov.Domains[0]
			}
			in := kit.Input(live.Sig(&o.email), kit.InputOpts{Placeholder: placeholder, Size: kit.SizeLg})
			in.OnChange(func() {
				live.Sync()
				defer live.Typed() // typing: the page stays, and the field its focus
				if feishuOrLark(o.prov) || o.prov.ID == "other" {
					o.scheduleDetect()
				}
			})
			ui.Watch(live.F(func() bool { return o.focusEmail }), func(on, _ bool) {
				if on {
					o.focusEmail = false
					in.Focus()
					in.SetTextSelection(0, 0)
				}
			})
			o.caretBeforeDomain(in)
		})
	}
	if o.syncChoice() {
		return
	}
	if ownClientOffered(o.prov) {
		kit.Tabs(live.SigChoice(&o.tab), kit.TabsOpts{Fill: true}, kit.TabLabels(o.secretName(), i18n.T("onboarding.tab.browser"))).OnChange(func() {
			live.Sync()
			defer live.Bump()
			o.showSecret = false // back on the password tab, it is hidden again
		})
	}
	if o.ownClient() {
		o.ownClientView()
		return
	}
	name, login := o.provName(), loginOf(o.prov)
	hint := o.hintTitle()
	if hint != "" {
		steps := tr("onboarding.steps." + o.prov.ID)
		if steps == "" {
			steps = tr("onboarding.steps." + login)
		}
		o.hintBox(hint, steps, tr("onboarding.note."+o.prov.ID), i18n.Tf("onboarding.open_help", name), o.prov.HelpURL)
	}
	ui.Field(o.secretName(), func() {
		secretInput(&o.secret, &o.showSecret).OnSubmit(func() {
			live.Sync()
			defer live.Bump()
			if o.secret != "" {
				o.connect()
			}
		})
	}).Description(i18n.T("onboarding.secret.help")) // the label's line; the description's is the same
	secretWhitespaceHint(&o.secret)
	disabled := live.F(func() bool { return o.secret == "" || !validEmail(o.email) }) // typing does not make the page anew: follow it
	if o.sheet {
		primary(i18n.T("onboarding.connect"), false).Disabled(disabled).OnClick(live.H(o.connect))
		o.manualView()
		return
	}
	o.manualView()
	ui.Row().Style(style.Width(style.Fill), style.Justify(style.End)).Children(func() {
		kit.Button(i18n.T("onboarding.connect"), kit.ButtonOpts{Size: kit.SizeLg}).Disabled(disabled).OnClick(live.H(o.connect))
	})
}

// contactsPreset is the address book o.prov's sign-in also reaches, "" for none.
func (o *onboarding) contactsPreset() string {
	return core.LinkedAddressBookPreset(core.Account{Provider: o.prov.ID})
}

// syncChoice is the sheet's 邮件 and 通讯录 boxes for a provider whose one
// sign-in reaches both. With 邮件 unticked there is no mail account to sign
// in for: it shows only the way on to the address book alone (contactsOnly).
func (o *onboarding) syncChoice() (contactsOnly bool) {
	c := ui.Current()
	preset := o.contactsPreset()
	if !o.sheet || preset == "" {
		return false
	}
	t, th := theme.Of(), ui.Untrack(c.Theme)
	ui.Field(i18n.T("onboarding.sync.what"), func() {
		ui.Column().Style(style.Gap(th.Space(2))).Children(func() {
			for _, b := range []struct {
				off        *bool
				label, sub string
			}{{&o.noMail, i18n.T("settings.accounts.kind.mail"), i18n.T("onboarding.sync.mail.sub")},
				{&o.noContacts, i18n.T("settings.addressbooks"), i18n.Tf("onboarding.sync.contacts.sub", presetPlaceholderName(preset))}} {
				ui.Column().Style(style.Gap(th.Space(0.5))).Children(func() {
					on := !*b.off
					kit.Checkbox(live.Sig(&on), b.label).OnChange(func() {
						live.Sync()
						defer live.Bump()
						*b.off = !on
					})
					kit.Text(b.sub, t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.PaddingX(theme.Control + th.Space(2)))
				})
			}
		})
	}).Style(style.FontSize(t.Text.Xs), style.TextColor(t.Muted))
	if !o.noMail {
		return false
	}
	primary(i18n.T("common.continue"), o.noContacts).OnClick(func() {
		defer live.Bump()
		email := strings.TrimSpace(o.email)
		if !validEmail(email) {
			email = ""
		}
		o.a.openAddressBook(preset, email, o.secret)
	})
	return true
}

// openAddressBook closes the add-account sheet onto Settings' dialog that
// adds an address book with no mail account.
func (a *App) openAddressBook(preset, username, password string) {
	a.closeAddAccount()
	if a.route.Page != PageSettings {
		a.navigate(Route{Page: PageSettings})
	}
	a.pages[PageSettings].(*settingsPage).addressBooks.openAdd(preset, username, password)
}

// ownClientOffered: the provider has no OAuth client of Godwit's but signs in
// with the user's own (Gmail, for anyone who cannot or will not use an app password).
func ownClientOffered(p auth.Provider) bool { return p.OAuth != nil && p.OAuth.ClientID == "" }

// ownClient: the browser tab is chosen, for the user's own OAuth client.
func (o *onboarding) ownClient() bool { return ownClientOffered(o.prov) && o.tab == 1 }

// oauth: the sign-in is in the browser, with the provider's client or the user's own.
func (o *onboarding) oauth() bool { return loginOf(o.prov) == "oauth" || o.ownClient() }

// ownClientView asks for the user's own OAuth client in place of the password.
func (o *onboarding) ownClientView() {
	t := theme.Of()
	if o.prov.ID == "gmail" && (o.a.settings.ExperimentalGmailAPI || o.proto == auth.GmailAPI) {
		protos := []string{"", auth.GmailAPI}
		labels := []string{"IMAP", i18n.T("onboarding.protocol.gmailapi")}
		ui.Field(i18n.T("onboarding.protocol"), func() {
			sel := max(slices.Index(protos, o.proto), 0)
			kit.Tabs(live.SigChoice(&sel), kit.TabsOpts{Fill: true}, kit.TabLabels(labels...)).OnChange(func() {
				live.Sync()
				defer live.Bump()
				o.proto = protos[sel]
			})
		}).Style(style.FontSize(t.Text.Xs), style.TextColor(t.Muted))
	}
	pub := publicClient(o.prov)
	stepsKey := "onboarding.own_client.steps"
	if o.gmailAPI() {
		pub = nil
		o.client.public = false
		stepsKey = "onboarding.own_client.steps.gmailapi"
		kit.Text(i18n.T("onboarding.gmailapi.own_client_only"), t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.LineHeight(theme.LineProse))
	}
	o.client.choice(pub)
	if o.client.ownChosen(pub) {
		o.hintBox(i18n.T("onboarding.own_client.title"), i18n.T(stepsKey), i18n.T("onboarding.own_client.note"),
			i18n.T("onboarding.own_client.help"), ownClientHelpURL)
	}
	o.client.view(o.a, i18n.T("onboarding.secret.help"), pub)
	primary(i18n.T("onboarding.own_client.signin"), live.F(func() bool { cl := o.client.client(pub); return cl.ID == "" || cl.Secret == "" })).OnClick(live.H(o.startOAuth))
}

// ownClientHelpURL is Google's guide to creating an OAuth client ID.
const ownClientHelpURL = "https://developers.google.com/workspace/guides/create-credentials#oauth-client-id"

// hintBox is the sign-in hint: a headline, numbered steps (one per line), an
// optional note under them and a help link.
func (o *onboarding) hintBox(hint, steps, note, help, helpURL string) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	box := ui.Column()
	if o.sheet { // the window's hint sits bare on its panel
		box = kit.Block(box, kit.ToneTint).Style(style.Padding(th.Space(3)))
	}
	box.Style(style.Gap(th.Space(2.5))).Children(func() {
		lineText(hint, t.Text.Sm).Style(style.FontWeight(500))
		ui.Column().Style(style.Gap(th.Space(1)), style.Padding(0, 0, 0, th.Space(1.5))).Children(func() {
			for i, line := range strings.Split(steps, "\n") {
				lineText(strconv.Itoa(i+1)+". "+line, t.Text.Sm).Style(style.TextColor(t.Subdued))
			}
		})
		if note != "" {
			kit.Text(note, t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.LineHeight(theme.LineProse))
		}
		if helpURL != "" {
			kit.Button(help, kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm}).Style(style.AlignSelf(style.Start)).OnClick(func() { defer live.Bump(); o.openURL(helpURL) })
		}
	})
}

var securities = []kit.Option[core.Security]{
	{Value: core.SecurityTLS, Label: "onboarding.security.tls"},
	{Value: core.SecurityStartTLS, Label: "onboarding.security.starttls"},
}

// manualView is the collapsible server form: hosts, ports and TLS or STARTTLS.
func (o *onboarding) manualView() {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	ui.Column().Style(style.Gap(th.Space(3))).Children(func() {
		label := i18n.T("onboarding.manual")
		// Pulled left by its padding, so the chevron lines up with the fields.
		kit.Collapsible(live.Sig(&o.manual), func() { lineText(label, t.Text.Xs) }, func() { o.serversForm() }).Style(style.AlignSelf(style.Start)).Style(style.Margin(0, 0, 0, -th.Space(2)))
	})
}

// pop3Port is POP3's default port for each security.
var pop3Port = map[core.Security]string{core.SecurityTLS: "995", core.SecurityStartTLS: "110"}

// setProto switches the receiving protocol, filling what the new one needs:
// JMAP's session URL, POP3's default port in place of IMAP's and back.
func (o *onboarding) setProto(p string) {
	switch {
	case p == auth.JMAP && o.jmapURL == "":
		o.jmapURL = o.defaultJMAPURL()
		if o.prov.Entry(auth.JMAP).Login == "api_token" { // Fastmail's JMAP takes a token
			o.jmapAuth = 1
		}
	case p == auth.POP3:
		o.imapPort, o.imapSec = pop3Port[core.SecurityTLS], core.SecurityTLS
	case o.proto == auth.POP3:
		o.imapPort, o.imapSec = "993", core.SecurityTLS
	}
	o.proto = p
}

// serversForm is manualView's fields.
func (o *onboarding) serversForm() {
	c := ui.Current()
	th := ui.Untrack(c.Theme)
	opts := make([]kit.Option[core.Security], len(securities))
	for i, s := range securities {
		opts[i] = kit.Option[core.Security]{Value: s.Value, Label: i18n.T(s.Label)}
	}
	server := func(proto string, host, port *string, sec *core.Security) {
		ui.Row().Style(style.Gap(th.Space(2)), style.Align(style.Start)).Children(func() {
			ui.Field(i18n.T("onboarding."+proto+".host"), func() { kit.Input(live.Sig(host), kit.InputOpts{}) }).Style(style.Grow(1))
			ui.Field(i18n.T("onboarding.port"), func() { kit.Input(live.Sig(port), kit.InputOpts{}).Label(i18n.T("onboarding." + proto + ".port")) }).Style(style.Width(theme.PortWidth))
			ui.Field(i18n.T("onboarding."+proto+".security"), func() { kit.Select(live.SigChoice(sec), opts) })
		})
	}
	ui.Column().Style(style.Gap(th.Space(3))).Children(func() {
		protos, labels := []string{""}, []string{"IMAP"}
		if o.a.settings.ExperimentalJMAP || o.proto == auth.JMAP {
			protos, labels = append(protos, auth.JMAP), append(labels, i18n.T("onboarding.protocol.jmap"))
		}
		if o.a.settings.ExperimentalEWS || o.proto == auth.EWS {
			protos, labels = append(protos, auth.EWS), append(labels, i18n.T("onboarding.protocol.ews"))
		}
		if o.a.settings.ExperimentalPOP3 || o.proto == auth.POP3 {
			protos, labels = append(protos, auth.POP3), append(labels, i18n.T("onboarding.protocol.pop3"))
		}
		if len(protos) > 1 {
			ui.Field(i18n.T("onboarding.protocol"), func() {
				sel := max(slices.Index(protos, o.proto), 0)
				kit.Tabs(live.SigChoice(&sel), kit.TabsOpts{Fill: true}, kit.TabLabels(labels...)).OnChange(func() {
					live.Sync()
					defer live.Bump()
					if protos[sel] != o.proto {
						o.setProto(protos[sel])
					}
				})
			})
		}
		if o.ews() { // one server for both, found by Autodiscover unless typed in; a login name that may not be the address
			ui.Field(i18n.T("onboarding.ews.login"), func() {
				kit.Input(live.Sig(&o.username), kit.InputOpts{Placeholder: i18n.T("onboarding.username.placeholder")})
			}).Description(i18n.T("onboarding.ews.login.help"))
			if !o.ewsAdvanced && o.ewsURL == "" {
				kit.Button(i18n.T("onboarding.ews.advanced"), kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeSm}).OnClick(func() { defer live.Bump(); o.ewsAdvanced = true })
				return
			}
			ui.Field(i18n.T("onboarding.ews.url"), func() {
				kit.Input(live.Sig(&o.ewsURL), kit.InputOpts{Placeholder: "https://mail.example.com/EWS/Exchange.asmx"})
			}).Description(i18n.T("onboarding.ews.url.help"))
			return
		}
		if o.jmap() {
			ui.Field(i18n.T("onboarding.jmap.url"), func() {
				kit.Input(live.Sig(&o.jmapURL), kit.InputOpts{Placeholder: "https://example.com/.well-known/jmap"})
			}).
				Description(i18n.T("onboarding.jmap.url.help"))
			ui.Field(i18n.T("onboarding.jmap.login"), func() {
				kit.Tabs(live.SigChoice(&o.jmapAuth), kit.TabsOpts{Fill: true}, kit.TabLabels(i18n.T("onboarding.login.password"), i18n.T("onboarding.login.api_token")))
			})
		} else {
			if o.pop3() {
				server("pop3", &o.imapHost, &o.imapPort, &o.imapSec)
				sec := o.imapSec
				live.Prepare(func() { // the port follows the security while it is the default
					if o.imapSec != sec {
						if o.imapPort == pop3Port[sec] {
							o.imapPort = pop3Port[o.imapSec]
						}
						sec = o.imapSec
					}
				})
			} else {
				server("imap", &o.imapHost, &o.imapPort, &o.imapSec)
			}
			server("smtp", &o.smtpHost, &o.smtpPort, &o.smtpSec)
		}
		ui.Field(i18n.T("onboarding.username"), func() {
			kit.Input(live.Sig(&o.username), kit.InputOpts{Placeholder: i18n.T("onboarding.username.placeholder")})
		})
		if !o.jmap() {
			ui.Field(i18n.T("onboarding.smtp.username"), func() {
				kit.Input(live.Sig(&o.smtpUsername), kit.InputOpts{Placeholder: i18n.T("onboarding.smtp.username.placeholder")})
			})
			ui.Field(i18n.T("onboarding.smtp.password"), func() { secretInput(&o.smtpSecret, &o.showSMTPSecret) }).
				Description(i18n.T("onboarding.smtp.password.help"))
			secretWhitespaceHint(&o.smtpSecret)
		}
	})
}

func (o *onboarding) oauthView() {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	o.backLink()
	sub := tr("onboarding.oauth.sub." + o.prov.ID)
	if sub == "" {
		sub = i18n.T("onboarding.oauth.sub")
	}
	if o.prov.ID == "microsoft365" {
		o.providerHeader("")
		kit.Text(i18n.T("onboarding.microsoft365.consent"), t.Text.Sm).
			Style(style.TextColor(t.Muted), style.LineHeight(theme.LineProse), style.Width(style.Fill))
	} else {
		o.providerHeader(sub)
	}
	if canGraph(o.prov) && imapOf(o.prov).Host != "" {
		protos := []string{auth.Graph, ""}
		ui.Field(i18n.T("onboarding.protocol"), func() {
			sel := max(slices.Index(protos, o.proto), 0)
			kit.Tabs(live.SigChoice(&sel), kit.TabsOpts{Fill: true}, kit.TabLabels(i18n.T("onboarding.protocol.graph"), "IMAP")).OnChange(func() {
				live.Sync()
				defer live.Bump()
				o.proto = protos[sel]
			})
		}).Style(style.FontSize(t.Text.Xs), style.TextColor(t.Muted))
	}
	if canGraph(o.prov) && !o.signIn.waiting() && o.oauthErr == nil {
		primary(i18n.T("onboarding.own_client.signin"), false).OnClick(live.H(o.startOAuth))
		return
	}
	kit.Card(ui.Column(), kit.ToneOutline).Style(style.Gap(th.Space(3))).Style(style.Padding(th.Space(5))).Style(style.BorderStyle(style.Dashed)).Style(style.Align(style.Center)).Children(func() {
		if o.oauthErr != nil {
			kit.Alert(kit.ToneDanger, humanize(o.oauthErr), func() {
				kit.Button(i18n.T("common.retry"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm, Tone: kit.ToneDanger}).Style(style.NoShrink(true)).OnClick(live.H(o.startOAuth))
			})
			return
		}
		kit.Spinner().Style(style.Width(theme.IconMd), style.Height(theme.IconMd)).Label(i18n.T("settings.account.reauth.waiting"))
		title := i18n.T("onboarding.oauth.opening")
		if o.signIn.url != "" {
			title = i18n.T("onboarding.oauth.opened")
		}
		lineText(title, t.Text.Sm).Style(style.FontWeight(500))
		kit.Text(i18n.T("onboarding.oauth.body"), t.Text.Sm).Style(style.TextColor(t.Muted)).Style(style.TextAlign(style.Center)).Style(style.LineHeight(theme.LineProse))
		u := o.signIn.url
		kit.Button(i18n.T("onboarding.oauth.reopen"), kit.ButtonOpts{Variant: kit.Outline, Disabled: u == ""}).
			OnClick(func() { defer live.Bump(); o.openURL(u) })
	})
}

// checkRow says how one check step went: its text, the reason or next step
// below it, and its status (0 waiting, 1 passed, 2 failed).
func (o *onboarding) checkRow(st core.CheckStep) (text, detail string, status int) {
	k := "onboarding.check." + st.Name
	switch {
	case o.checking:
		return i18n.T(k + ".running"), "", 0
	case st.OK:
		if st.Name == "settings" {
			src := "builtin"
			if o.manual || o.prov.ID == "other" {
				src = "manual"
			}
			host, sendHost := o.imapHost, o.smtpHost
			if o.jmap() {
				s, _ := jmapServer(o.jmapURL)
				host, sendHost = s.Host, s.Host
			}
			if o.ews() {
				s, _ := ewsServer(cmp.Or(strings.TrimSpace(o.ewsURL), o.report.URL))
				host, sendHost = s.Host, s.Host
			}
			if o.graph() {
				g := o.prov.Entry(auth.Graph)
				host, sendHost = g.Host, g.Host
			}
			if o.gmailAPI() {
				host, sendHost = "gmail.googleapis.com", "gmail.googleapis.com"
			}
			detail = i18n.Tf("onboarding.check.settings."+src, host, sendHost)
		}
		if st.Name == auth.IMAP {
			detail = o.foldersText()
		}
		if st.Name == auth.JMAP || st.Name == auth.EWS || st.Name == auth.Graph || st.Name == auth.GmailAPI { // where the credentials went, which discovery may have moved
			detail = i18n.Tf(k+".host", o.report.Host)
			if f := o.foldersText(); f != "" {
				detail += " · " + f
			}
		}
		return i18n.T(k + ".ok"), detail, 1
	case st.Skipped:
		return i18n.T(k + ".waiting"), i18n.T("onboarding.check.waiting"), 0
	}
	reason, next := st.Detail, ""
	if st.Name == "settings" {
		return i18n.Tf(k+".failed", o.settingsReason(st)), o.settingsNext(), 2
	}
	if st.Detail == jmap.ReasonNoSubmission { // it signed in, but may not send: another token, or receive only
		return i18n.Tf(k+".failed", i18n.T("feature.reason."+st.Detail)), i18n.T("onboarding.next.jmap_submission"), 2
	}
	switch kind := string(st.Kind); kind {
	case string(core.KindConfirm): // Autodiscover waits for the user before the password leaves the domain
		return i18n.Tf(k+".confirm", o.report.Confirm), i18n.T("onboarding.next.confirm"), 2
	case "auth":
		switch login := loginOf(o.prov); {
		case o.oauth():
			reason, next = i18n.T("onboarding.reason.oauth"), i18n.T("onboarding.next.oauth")
		case login == "authorization_code" || login == "app_password":
			reason, next = i18n.Tf("onboarding.reason.auth", o.secretName()), i18n.Tf("onboarding.next.regenerate", providerName(o.prov))
		default:
			reason, next = i18n.Tf("onboarding.reason.auth", o.secretName()), i18n.T("onboarding.next.password")
		}
	case "dns", "connect", "timeout", "tls", "protocol":
		reason, next = i18n.T("onboarding.reason."+kind), i18n.T("onboarding.next.server")
		if st.Detail == ews.ReasonServerTooOld { // the server cannot be used at all, not merely misconfigured
			reason, next = i18n.T("feature.reason."+st.Detail), i18n.T("onboarding.next.davmail")
		}
		if st.Detail == ews.ReasonNoAutodiscover {
			reason, next = i18n.T("feature.reason."+st.Detail), i18n.T("onboarding.next.ews_url")
		}
		if st.Detail == ews.ReasonExtendedProtection { // the reason says to ask the administrator
			reason, next = i18n.T("feature.reason."+st.Detail), ""
		}
		if st.Detail == pop3.ReasonNoUIDL { // the server cannot be used at all, not merely misconfigured
			reason = i18n.T("feature.reason." + st.Detail)
		}
		if st.Detail == gmailapi.ReasonAPIDisabled {
			reason, next = i18n.T("feature.reason."+st.Detail), ""
		}
	case "proxy_unreachable", "proxy_refused", "proxy_auth":
		reason = i18n.T("onboarding.reason." + kind)
		// an HTTP proxy's refusal carries its status: "proxy refused the tunnel: 403 Forbidden"
		if _, status, ok := strings.Cut(st.Detail, sysproxy.ErrRefused.Error()+": "); ok && kind == "proxy_refused" {
			if code, _, _ := strings.Cut(status, " "); len(code) == 3 {
				reason = i18n.Tf("onboarding.reason.proxy_refused_status", code)
			}
		}
		// the connection failed, not the sign-in: the heading must not point at the mail password
		return i18n.Tf(k+".proxy", reason), i18n.T("onboarding.next.proxy"), 2
	}
	return i18n.Tf(k+".failed", reason), next, 2
}

// settingsReason words a failed settings step: the form's own check, or one
// of the sign-in errors core finds; never core's English.
func (o *onboarding) settingsReason(st core.CheckStep) string {
	switch st.Detail {
	case "":
		if o.invalid != "" {
			return o.invalid
		}
	case core.ErrUnknownFlow.Error():
		return i18n.T("onboarding.invalid.flow")
	case core.ErrWrongAccount.Error():
		return i18n.T("onboarding.invalid.wrong_account")
	case core.ErrProviderMismatch.Error():
		return i18n.T("onboarding.invalid.provider")
	}
	return i18n.T("onboarding.invalid.other")
}

// foldersText is "N 个文件夹" from the check, or "" when LIST found none.
func (o *onboarding) foldersText() string {
	if o.report.Folders == 0 {
		return ""
	}
	return i18n.Tf("settings.account.folders", o.report.Folders)
}

func (o *onboarding) settingsNext() string {
	switch {
	case o.invalid != "":
		return o.invalidNext
	case o.oauth():
		return i18n.T("onboarding.next.oauth")
	}
	return i18n.T("onboarding.next.server")
}

func (o *onboarding) checkView() {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	steps := o.report.Steps
	if o.checking || len(steps) == 0 {
		steps = o.checkSteps()
	}
	failed := !o.checking && !o.report.OK()
	title := i18n.T("onboarding.check.connecting")
	if failed {
		title = i18n.T("onboarding.check.failed")
		// OAuth's only action signs in again; without this the first-run window,
		// which has no sidebar or close, could not leave a provider that keeps failing.
		o.backLink()
	}
	o.titledHeader(title, strings.TrimSpace(o.email))
	kit.Card(ui.Column(), kit.ToneOutline).Style(style.Padding(th.Space(4))).Children(func() {
		for i, st := range steps {
			text, detail, status := o.checkRow(st)
			row := ui.Row().Style(style.Gap(th.Space(3)), style.Align(style.Start), style.Padding(th.Space(3), th.Space(3.5)))
			if i > 0 {
				row.Style(style.BorderWidth(theme.Hairline, 0, 0, 0)).Style(style.BorderColor(t.Hover))
			}
			row.Children(func() {
				dot := ui.Box().Style(style.Width(theme.StepDot), style.Height(theme.StepDot)).Style(style.Radius(t.Radius.Full), style.Align(style.Center), style.Justify(style.Center), style.FontSize(t.Text.Xs))
				// the design's text glyphs, taller than the check and x icons; "…" sits on the
				// baseline, so pending is the ellipsis icon, centered
				switch status {
				case 1:
					dot.Style(style.Background(t.SuccessBg)).Style(style.TextColor(t.SuccessText)).Children(func() { ui.Text("✓") })
				case 2:
					dot.Style(style.Background(t.DangerBg)).Style(style.TextColor(t.DangerText)).Children(func() { ui.Text("✕") })
				default:
					dot.Style(style.Background(t.Hover)).Style(style.TextColor(t.Muted)).Children(func() { ui.Icon(icons.Get("ellipsis")).Style(style.Width(theme.IconXs), style.Height(theme.IconXs)) })
				}
				ui.Column().Style(style.Gap(th.Space(0.5)), style.Grow(1), style.Shrink(1)).Children(func() {
					title := lineText(text, t.Text.Sm)
					if st.Skipped && !o.checking { // waiting for the step before it
						title.Style(style.TextColor(t.Muted))
					}
					if detail != "" {
						lineText(detail, t.Text.Xs).Style(style.TextColor(t.Muted))
					}
				})
			})
		}
		if failed {
			o.checkActions()
		}
	})
	if failed && o.report.Confirm != "" {
		host := o.report.Confirm
		kit.Button(i18n.Tf("onboarding.confirm_host", host), kit.ButtonOpts{Size: kit.SizeLg}).
			OnClick(func() {
				defer live.Bump()
				if o.confirmed == nil {
					o.confirmed = map[string][]string{}
				}
				addr := strings.ToLower(strings.TrimSpace(o.email))
				o.confirmed[addr] = append(o.confirmed[addr], host)
				o.connect()
			})
	}
}

// checkActions is the failed check's way on, at the foot of its card: add the
// account to receive only when just sending failed, change the servers, or
// sign in again.
func (o *onboarding) checkActions() {
	c := ui.Current()
	th := ui.Untrack(c.Theme)
	ui.Row().Style(style.Gap(th.Space(2)), style.Align(style.Center), style.Padding(th.Space(2), th.Space(3.5)), style.BorderColor(theme.Of().Hover), style.BorderWidth(theme.Hairline, 0, 0, 0)).Children(func() {
		if o.report.OnlySendingFailed() { // mail can still come in: the account just never sends
			kit.Button(i18n.T("onboarding.receive_only"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm}).
				OnClick(func() { defer live.Bump(); o.receiveOnly = true; o.goTo(stepDone) })
		}
		ui.Spacer()
		if o.oauth() {
			kit.Button(i18n.T("onboarding.relogin"), kit.ButtonOpts{Size: kit.SizeSm}).OnClick(func() { defer live.Bump(); o.retry(false) })
			return
		}
		kit.Button(i18n.T("onboarding.manual"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm}).OnClick(func() { defer live.Bump(); o.retry(true) })
		kit.Button(i18n.Tf("onboarding.retype", o.secretName()), kit.ButtonOpts{Size: kit.SizeSm}).OnClick(func() { defer live.Bump(); o.retry(false) })
	})
}

func (o *onboarding) doneView() {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	ui.Row().Style(style.Gap(th.Space(3)), style.Align(style.Center)).Children(func() {
		badge := ui.Box().Style(style.Width(theme.DoneBadge), style.Height(theme.DoneBadge)).Style(style.NoShrink(true), style.Radius(t.Radius.Full), style.Background(t.SuccessBg), style.TextColor(t.SuccessText), style.Align(style.Center), style.Justify(style.Center), style.FontSize(t.Text.Xl), style.FontWeight(600)).Children(func() {
			ui.Text("✓")
		})
		live.On(func() *burst {
			if c.Preferences().ReduceMotion {
				return nil
			}
			return o.confetti
		}, func(b *burst) {
			if b != nil { // from the badge's centre
				ui.Overlay(func() { b.build(badge) })
			}
		})
		ui.Column().Children(func() {
			lineText(i18n.T("onboarding.done.title"), t.Text.Xl).Style(style.FontWeight(600))
			line := strings.TrimSpace(o.email)
			if f := o.foldersText(); f != "" {
				line += " · " + f
			}
			lineText(line, t.Text.Sm).Style(style.TextColor(t.Muted))
		})
	})
	if o.receiveOnly {
		kit.Alert(kit.ToneWarning, i18n.T("onboarding.receive_only.note"), nil)
	}
	ui.Field(i18n.T("onboarding.name"), func() {
		kit.Input(live.Sig(&o.name), kit.InputOpts{Placeholder: i18n.T("onboarding.name.placeholder"), Size: kit.SizeLg}).Disabled(o.adding || o.addedID != 0) // the name saves with the account
	}).Description(i18n.T("onboarding.name.help"))
	opts := rangeOptions()
	opts[0].Label = i18n.T("onboarding.sync.2000") // （推荐） here only
	ui.Field(i18n.T("onboarding.sync"), func() {
		kit.SelectWith(kit.SelectOpts{Size: kit.SizeLg}, live.SigChoice(&o.sync), opts).Disabled(o.adding)
	}).
		Description(i18n.T("onboarding.sync.help"))
	if o.a.mcpScope.Scoped {
		ui.Column().Style(style.Gap(th.Space(1.5))).Children(func() {
			kit.Checkbox(live.Sig(&o.mcpAllow), i18n.T("onboarding.mcp_allow")).Disabled(o.adding || o.addedID != 0) // saved with the account
			kit.Text(i18n.T("onboarding.mcp_allow.help"), t.Text.Xs).Style(style.TextColor(t.Muted))
		})
	}
	if o.saveErr != nil {
		kit.Alert(kit.ToneDanger, humanize(o.saveErr), func() {
			kit.Button(i18n.T("common.retry"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm, Tone: kit.ToneDanger}).Style(style.NoShrink(true)).OnClick(func() { defer live.Bump(); o.finish(o.again) })
		})
	}
	ui.Row().Style(style.Width(style.Fill), style.Align(style.Center)).Children(func() {
		label := i18n.T("onboarding.start")
		if o.sheet {
			label = i18n.T("common.done")
		}
		kit.Button(i18n.T("onboarding.another"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeLg, Disabled: o.adding}).OnClick(func() { defer live.Bump(); o.finish(true) })
		ui.Spacer()
		kit.Button(label, kit.ButtonOpts{Size: kit.SizeLg, Disabled: o.adding}).OnClick(func() { defer live.Bump(); o.finish(false) })
	})
}
