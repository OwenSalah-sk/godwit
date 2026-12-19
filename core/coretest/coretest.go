// Package coretest is a real core.Service for tests outside core: a mocked
// keychain, fake IMAP / SMTP servers per account, a fake model service, a fake
// MCP server and fixture plugins, all on this machine.
package coretest

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"mime"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/godwit-email/godwit/backend/conn"
	"github.com/godwit-email/godwit/backend/ews"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/ai/mask"
	"github.com/godwit-email/godwit/core/internal/testclock"
	"github.com/godwit-email/godwit/core/internal/testllm"
	"github.com/godwit-email/godwit/core/internal/testmail"
	"github.com/godwit-email/godwit/core/plugins"
	"github.com/godwit-email/godwit/internal/imagefetch"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/zalando/go-keyring"
)

type (
	IMAP           = testmail.IMAP
	JMAP           = testmail.JMAP
	EWS            = testmail.EWS
	Autodiscover   = testmail.Autodiscover
	POP3           = testmail.POP3
	CardDAV        = testmail.CardDAV
	CardDAVRequest = testmail.CardDAVRequest
	SMTP           = testmail.Inbox
	Scale          = testmail.Scale
	Turn           = testllm.Turn
	Call           = testllm.Call
	Request        = testllm.Request
)

// The SMTP stages SMTP.Reply answers at.
const (
	AtRcpt      = testmail.AtRcpt
	AtData      = testmail.AtData
	DefaultSeed = testmail.DefaultSeed
)

var (
	ScaleSmall  = testmail.ScaleSmall
	ScaleMedium = testmail.ScaleMedium
	ScaleLarge  = testmail.ScaleLarge
)

// PopulateMailbox seeds im with extra project folders up to folders (>= 4)
// and messages deterministic RFC 5322 messages driven by seed.
func PopulateMailbox(tb testing.TB, im *IMAP, email string, seed int64, folders, messages int) {
	tb.Helper()
	testmail.PopulateMailbox(tb, im, email, seed, folders, messages)
}

// EgressHost is the host fixture plugins fetch from, as http://egress.godwit.test:80/
// (the port written out, as declared); it reaches the Env's local server,
// whose every answer is "pong".
const EgressHost = "egress.godwit.test"

// Env is a running Service with the fake servers behind it.
type Env struct {
	Svc     *core.Service
	DataDir string

	mu      sync.Mutex
	servers map[int64]*mailServers
	started map[string]*mailServers // StartServers' servers by IMAP address, until an account adopts them
	egress  atomic.Int64
	clock   *testclock.Clock
	imap    []testmail.Option             // every account's IMAP server's
	ad      *atomic.Pointer[Autodiscover] // the network Autodiscover reaches: StartEWSAutodiscover's
	auto    bool                          // the Service syncs in the background (not WithoutAutoSync)
}

type mailServers struct {
	imap      *IMAP
	jmap      *JMAP // a JMAP account's, instead of imap
	ews       *EWS  // an EWS account's, instead of imap and smtp
	pop3      *POP3 // a POP3 account's, instead of imap
	smtp      *SMTP
	smtpAddr  string
	delivered bool // Deliver synced the account before its first append
}

type config struct {
	autoSync         bool
	registry         *core.RegistrySource
	sys              core.SystemTranslator
	confirm          bool
	notifyMCP        bool
	unsub            *http.Client
	model            mask.Recognizer
	recognitionModel []string
	imap             []testmail.Option
	showUI           func(what string) error
}

// WithRecognitionModelSources has the Service download 识别模型's files from urls
// (core.Options.RecognitionModelSources), as httptest servers'.
func WithRecognitionModelSources(urls ...string) Option {
	return func(c *config) { c.recognitionModel = urls }
}

type Option func(*config)

// WithRegistry gives the Service a plugin registry, as from NewRegistryServer.
func WithRegistry(src *core.RegistrySource) Option { return func(c *config) { c.registry = src } }

// WithSystemTranslator gives the Service the system's translation.
func WithSystemTranslator(t core.SystemTranslator) Option { return func(c *config) { c.sys = t } }

// WithConfirmWindow is the GUI's Service: a ui client is connected for the
// whole test (core.WithUISession), so a window can confirm godwit mcp's sends.
// Without it 每次确认 refuses them, as headless with no notification.
func WithConfirmWindow() Option { return func(c *config) { c.confirm = true } }

// WithMCPSendNotify is the backend's Service: with no ui client connected, a
// 每次确认 request posts a notification (core.Options.NotifyMCPSend) and waits.
func WithMCPSendNotify() Option { return func(c *config) { c.notifyMCP = true } }

// WithShowUI is a backend that can show Godwit's window: OpenDraft and
// OpenMessage hand what to open to show (core.Options.ShowUI). Without it
// they fail with core.ErrNoWindow, as a backend with no desktop session.
func WithShowUI(show func(what string) error) Option { return func(c *config) { c.showUI = show } }

// WithUnsubscribeClient sends one-click unsubscribes with c, as one reaching an httptest server.
func WithUnsubscribeClient(c *http.Client) Option { return func(cfg *config) { cfg.unsub = c } }

// WithRecognizer reads for 识别模型 with r (core.Options.Recognizer).
func WithRecognizer(r mask.Recognizer) Option { return func(c *config) { c.model = r } }

// WithoutUIDPlus gives every account an IMAP server without UIDPLUS: it
// cannot delete permanently.
func WithoutUIDPlus() Option {
	return func(c *config) { c.imap = append(c.imap, testmail.WithoutUIDPlus()) }
}

// WithoutIdle gives every account an IMAP server without IDLE: the worker polls instead.
func WithoutIdle() Option {
	return func(c *config) { c.imap = append(c.imap, testmail.WithoutIdle()) }
}

// WithGmail makes every account's IMAP server behave as Gmail (testmail.Gmail).
func WithGmail() Option { return func(c *config) { c.imap = append(c.imap, testmail.Gmail()) } }

// WithoutAutoSync starts no background sync; Deliver still syncs.
func WithoutAutoSync() Option { return func(c *config) { c.autoSync = false } }

// New starts a Service in a temporary directory, closed when the test ends.
func New(t testing.TB, opts ...Option) *Env {
	t.Helper()
	cfg := config{autoSync: true}
	for _, o := range opts {
		o(&cfg)
	}
	clock := testclock.New(time.Now())
	core.SerializeKeyringForTest() // workers read credentials while tests write them
	claimEnv(t, clock)             // MockInit empties the keychain of any Env still running
	keyring.MockInit()
	dir := t.TempDir()
	roots := testmail.CardDAVRoots()
	prevRoots := conn.TLSRoots
	conn.TLSRoots = roots
	t.Cleanup(func() { conn.TLSRoots = prevRoots })
	imageClient := imagefetch.NewClient(true)
	imageClient.Transport.(*imagefetch.Transport).DialContext = netOptions("").Dial
	imageClient.Transport.(*imagefetch.Transport).TLSClientConfig = &tls.Config{RootCAs: roots}
	ad := new(atomic.Pointer[Autodiscover])
	ewsNet := ews.Net{RootCAs: roots,
		Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if a := ad.Load(); a != nil {
				return a.Dial(ctx, network, addr)
			}
			return nil, &net.DNSError{Err: "coretest: no Autodiscover started", Name: addr, IsNotFound: true}
		},
		LookupSRV: func(ctx context.Context, service, proto, name string) (string, []*net.SRV, error) {
			if a := ad.Load(); a != nil {
				return a.LookupSRV(ctx, service, proto, name)
			}
			return "", nil, &net.DNSError{Err: "coretest: no Autodiscover started", Name: name, IsNotFound: true}
		}}
	var notifyMCP func(int64) bool
	if cfg.notifyMCP {
		notifyMCP = func(int64) bool { return true }
	}
	svc, err := core.New(context.Background(), core.Options{NotifyMCPSend: notifyMCP, ShowUI: cfg.showUI, EWSNet: ewsNet, DataDir: dir, AutoSync: cfg.autoSync, SystemLanguage: "zh-CN", ImageClient: imageClient,
		Registry: cfg.registry, AppVersion: "1.2.0", SystemTranslator: cfg.sys, UnsubscribeClient: cfg.unsub, Recognizer: cfg.model,
		RecognitionModelSources: cfg.recognitionModel, RecognitionModelClient: &http.Client{Transport: imageClient.Transport}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Close() })
	if cfg.confirm {
		core.WithUISession(t.Context(), svc)
	}
	e := &Env{Svc: svc, DataDir: dir, servers: map[int64]*mailServers{}, started: map[string]*mailServers{}, clock: clock, imap: cfg.imap, ad: ad, auto: cfg.autoSync}
	svc.SetClockForTest(e.clock)

	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.egress.Add(1)
		fmt.Fprint(w, "pong")
	}))
	t.Cleanup(api.Close)
	svc.SetPluginNetForTest(netOptions(api.Listener.Addr().String()))
	svc.SetNativeHostForTest(NativeChildEnv + "=1")
	return e
}

// AdvanceClock moves the Service's clock forward by d, firing the waits that
// come due.
func (e *Env) AdvanceClock(d time.Duration) { e.clock.Advance(d) }

var live atomic.Pointer[testclock.Clock] // the running Env's clock

// claimEnv fails tb if another Env is still running, else marks c running
// until tb ends.
func claimEnv(tb testing.TB, c *testclock.Clock) {
	tb.Helper()
	if !live.CompareAndSwap(nil, c) {
		tb.Fatalf("coretest: another Env is still alive; use one Env per test")
		return
	}
	tb.Cleanup(func() { live.Store(nil) })
}

// netOptions is the plugins' network: EgressHost reaches egressAddr; besides
// it only loopback names and addresses resolve and dial, never the internet.
func netOptions(egressAddr string) plugins.NetOptions {
	d := &net.Dialer{Timeout: 10 * time.Second}
	return plugins.NetOptions{Resolver: loopbackDNS{}, AllowHTTP: true, AllowLoopback: true,
		Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, _, err := net.SplitHostPort(addr)
			if ip := net.ParseIP(host); err != nil || ip == nil || !ip.IsLoopback() {
				return nil, fmt.Errorf("coretest: refusing to dial %s: only loopback is reachable", addr)
			}
			if addr == "127.0.0.1:80" { // EgressHost
				addr = egressAddr
			}
			return d.DialContext(ctx, network, addr)
		}}
}

type loopbackDNS struct{}

func (loopbackDNS) LookupIPAddr(_ context.Context, host string) ([]net.IPAddr, error) {
	switch h := strings.ToLower(host); {
	case h == EgressHost || h == "localhost":
		return []net.IPAddr{{IP: net.IPv4(127, 0, 0, 1)}}, nil
	case net.ParseIP(h) != nil && net.ParseIP(h).IsLoopback():
		return []net.IPAddr{{IP: net.ParseIP(h)}}, nil
	}
	return nil, &net.DNSError{Err: "coretest: only loopback names resolve", Name: host, IsNotFound: true}
}

// EgressHits is how many requests reached EgressHost.
func (e *Env) EgressHits() int { return int(e.egress.Load()) }

func splitHostPort(t testing.TB, addr string) (string, int) {
	t.Helper()
	h, p, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	n, err := strconv.Atoi(p)
	if err != nil {
		t.Fatal(err)
	}
	return h, n
}

// AccountOption changes how AddAccount adds an account.
type AccountOption func(*accountConfig)

type accountConfig struct {
	jmap, pop3  bool
	seed        int64
	seedFolders int
	seedMsgs    int
}

// Seeded pre-populates the account's IMAP server before AddAccount connects,
// so the first sync imports the messages as existing mail rather than new arrivals.
func Seeded(scale Scale, seed int64) AccountOption {
	return func(c *accountConfig) {
		c.seed = seed
		c.seedFolders = scale.Folders
		c.seedMsgs = scale.Messages
	}
}

// ViaJMAP adds the account over JMAP, on a fake JMAP server (Env.JMAP), with
// the JMAP experiment turned on. It receives and sends over JMAP, saving the
// sent copy on the server.
func ViaJMAP() AccountOption { return func(c *accountConfig) { c.jmap = true } }

// ViaPOP3 adds the account over POP3, on a fake POP3 server (Env.POP3), with
// the POP3 experiment turned on. It sends through its own SMTP server,
// which saves no sent copy.
func ViaPOP3() AccountOption { return func(c *accountConfig) { c.pop3 = true } }

// AddAccount adds email with its own fake IMAP and SMTP servers (the SMTP one
// files sent mail into the IMAP Sent folder). The first account is the default.
func (e *Env) AddAccount(t testing.TB, email string, opts ...AccountOption) core.Account {
	t.Helper()
	var cfg accountConfig
	for _, o := range opts {
		o(&cfg)
	}
	e.mu.Lock()
	first := len(e.servers) == 0
	e.mu.Unlock()
	var in core.AccountInput
	var servers *mailServers
	if cfg.jmap {
		in, servers = e.startJMAP(t, email)
		st, err := e.Svc.GetSettings(context.Background())
		if err == nil && !st.ExperimentalJMAP {
			st.ExperimentalJMAP = true
			_, err = e.Svc.SetSettings(context.Background(), st)
		}
		if err != nil {
			t.Fatal(err)
		}
	} else if cfg.pop3 {
		in, servers = e.startPOP3(t, email)
		st, err := e.Svc.GetSettings(context.Background())
		if err == nil && !st.ExperimentalPOP3 {
			st.ExperimentalPOP3 = true
			_, err = e.Svc.SetSettings(context.Background(), st)
		}
		if err != nil {
			t.Fatal(err)
		}
	} else {
		im := testmail.StartIMAP(t, e.imap...)
		addr, inbox := testmail.StartSMTP(t, testmail.SaveToSent(im))
		if cfg.seedFolders > 0 {
			PopulateMailbox(t, im, email, cfg.seed, cfg.seedFolders, cfg.seedMsgs)
		}
		ih, ip := splitHostPort(t, im.Addr)
		sh, sp := splitHostPort(t, addr)
		in = core.AccountInput{Email: email, Username: "alice", Password: "secret",
			Receiving: core.Server{Host: ih, Port: ip, Security: core.SecurityNone},
			Sending:   core.Server{Host: sh, Port: sp, Security: core.SecurityNone}}
		servers = &mailServers{imap: im, smtp: inbox, smtpAddr: addr}
	}
	in.Name, _, _ = strings.Cut(email, "@")
	in.IsDefault = first
	acc, err := e.Svc.AddAccount(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	e.servers[acc.ID] = servers
	e.mu.Unlock()
	return acc
}

// StartJMAPServers starts a fake JMAP server for email, not added yet, and
// returns the account's input: the session is found through /.well-known/jmap
// on the JMAP server's host, and mail goes out over JMAP without an SMTP
// server. Once the account is added, Deliver, JMAP and Sent work for it as for
// AddAccount's.
func (e *Env) StartJMAPServers(t *testing.T, email string) core.AccountInput {
	t.Helper()
	in, servers := e.startJMAP(t, email)
	e.mu.Lock()
	e.started[net.JoinHostPort(in.Receiving.Host, strconv.Itoa(in.Receiving.Port))] = servers
	e.mu.Unlock()
	return in
}

func (e *Env) startJMAP(t testing.TB, email string) (core.AccountInput, *mailServers) {
	t.Helper()
	jm := testmail.StartJMAP(t)
	u, err := url.Parse(jm.URL())
	if err != nil {
		t.Fatal(err)
	}
	jh, jp := splitHostPort(t, u.Host)
	slot := core.Server{Protocol: "jmap", Host: jh, Port: jp, Security: core.SecurityNone}
	return core.AccountInput{Email: email, Username: "alice", Password: "secret",
		Receiving: slot, Sending: slot}, &mailServers{jmap: jm}
}

// StartEWSServers starts a fake EWS server for email, not added yet, and
// returns the account's input, with the EWS URL typed in, and the server.
// Once the account is added, Deliver and EWS work for it as for AddAccount's.
func (e *Env) StartEWSServers(t *testing.T, email string) (core.AccountInput, *EWS) {
	t.Helper()
	s := testmail.StartEWS(t)
	u, err := url.Parse(s.URL())
	if err != nil {
		t.Fatal(err)
	}
	h, p := splitHostPort(t, u.Host)
	slot := core.Server{Protocol: "ews", Host: h, Port: p, Security: core.SecurityNone, Path: u.Path}
	e.mu.Lock()
	e.started[u.Host] = &mailServers{ews: s}
	e.mu.Unlock()
	return core.AccountInput{Email: email, Username: "alice", Password: "secret", Receiving: slot, Sending: slot}, s
}

// StartEWSAutodiscover starts a fake EWS server for email, as
// StartEWSServers does, and Autodiscover in front of it, which answers as no
// host until told to. The account's input has no EWS URL: the check finds it.
func (e *Env) StartEWSAutodiscover(t *testing.T, email string) (core.AccountInput, *EWS, *Autodiscover) {
	t.Helper()
	in, s := e.StartEWSServers(t, email)
	a := s.StartAutodiscover()
	e.ad.Store(a)
	in.Receiving = core.Server{Protocol: "ews"}
	in.Sending = in.Receiving
	return in, s, a
}

// StartPOP3Servers starts a fake POP3 server and an SMTP server for email,
// not added yet, and returns the account's input. Once the account is added,
// Deliver (to INBOX), POP3, SMTP and Sent work for it as for AddAccount's.
func (e *Env) StartPOP3Servers(t *testing.T, email string) core.AccountInput {
	t.Helper()
	in, servers := e.startPOP3(t, email)
	e.mu.Lock()
	e.started[net.JoinHostPort(in.Receiving.Host, strconv.Itoa(in.Receiving.Port))] = servers
	e.mu.Unlock()
	return in
}

func (e *Env) startPOP3(t testing.TB, email string) (core.AccountInput, *mailServers) {
	t.Helper()
	p := testmail.StartPOP3(t)
	addr, inbox := testmail.StartSMTP(t)
	ph, pp := splitHostPort(t, p.Addr)
	sh, sp := splitHostPort(t, addr)
	return core.AccountInput{Email: email, Username: "alice", Password: "secret",
		Receiving: core.Server{Protocol: "pop3", Host: ph, Port: pp, Security: core.SecurityNone},
		Sending:   core.Server{Host: sh, Port: sp, Security: core.SecurityNone}}, &mailServers{pop3: p, smtp: inbox, smtpAddr: addr}
}

// StartCardDAV starts a fake HTTPS CardDAV server with default Basic credentials
// alice / secret, trusted by both the Service's CardDAV client and image fetcher.
func (e *Env) StartCardDAV(t *testing.T) *CardDAV {
	t.Helper()
	return testmail.StartCardDAV(t)
}

// StartServers starts fake IMAP and SMTP servers for an account not added
// yet, as the onboarding form takes them, with the user and password they
// accept. Once an account is added with them, Deliver, IMAP, SMTP and Sent
// work for it as for AddAccount's.
func (e *Env) StartServers(t testing.TB) (imapHost string, imapPort int, smtpHost string, smtpPort int, user, password string) {
	t.Helper()
	im := testmail.StartIMAP(t, e.imap...)
	addr, in := testmail.StartSMTP(t, testmail.SaveToSent(im))
	imapHost, imapPort = splitHostPort(t, im.Addr)
	smtpHost, smtpPort = splitHostPort(t, addr)
	e.mu.Lock()
	e.started[im.Addr] = &mailServers{imap: im, smtp: in, smtpAddr: addr}
	e.mu.Unlock()
	return imapHost, imapPort, smtpHost, smtpPort, "alice", "secret"
}

func (e *Env) mail(accountID int64) *mailServers {
	e.mu.Lock()
	m := e.servers[accountID]
	e.mu.Unlock()
	if m != nil {
		return m
	}
	accs, _ := e.Svc.ListAccounts(context.Background()) // added with StartServers' servers?
	for _, a := range accs {
		addr := net.JoinHostPort(a.Receiving.Host, strconv.Itoa(a.Receiving.Port))
		e.mu.Lock()
		if s := e.started[addr]; a.ID == accountID && s != nil {
			e.servers[accountID], m = s, s
		}
		e.mu.Unlock()
	}
	if m == nil {
		panic(fmt.Sprintf("coretest: no account %d", accountID))
	}
	return m
}

// IMAP is the account's fake IMAP server, for fault injection.
func (e *Env) IMAP(accountID int64) *IMAP { return e.mail(accountID).imap }

// EWS is the fake EWS server of an account added with StartEWSServers' input.
func (e *Env) EWS(accountID int64) *EWS { return e.mail(accountID).ews }

// JMAP is a ViaJMAP account's fake JMAP server.
func (e *Env) JMAP(accountID int64) *JMAP { return e.mail(accountID).jmap }

// POP3 is a ViaPOP3 account's fake POP3 server.
func (e *Env) POP3(accountID int64) *POP3 { return e.mail(accountID).pop3 }

// SMTP is the account's fake SMTP server, for fault injection.
func (e *Env) SMTP(accountID int64) *SMTP { return e.mail(accountID).smtp }

// Endpoints are the account's servers, as a manual server form takes them.
func (e *Env) Endpoints(accountID int64) (imapHost string, imapPort int, smtpHost string, smtpPort int) {
	m := e.mail(accountID)
	h, p, _ := net.SplitHostPort(m.imap.Addr)
	imapPort, _ = strconv.Atoi(p)
	sh, sp, _ := net.SplitHostPort(m.smtpAddr)
	smtpPort, _ = strconv.Atoi(sp)
	return h, imapPort, sh, smtpPort
}

// Deliver appends raw to the account's folder on its IMAP or JMAP server
// (a POP3 server has only INBOX) and syncs: raw is new mail. (Append to
// IMAP().User or deliver on JMAP() or POP3() for mail already there.)
func (e *Env) Deliver(t testing.TB, accountID int64, folder string, raw []byte) {
	t.Helper()
	m := e.mail(accountID)
	e.mu.Lock()
	first := !m.delivered
	m.delivered = true
	e.mu.Unlock()
	// A folder's first sync imports what is there as existing mail, not new
	// arrivals (ADR 0034): finish it first, which the background sync may not have.
	if first {
		if err := e.Svc.SyncNow(context.Background(), accountID); err != nil {
			t.Fatal(err)
		}
	}
	if m.jmap != nil {
		m.jmap.Deliver(folder, raw)
	} else if m.ews != nil {
		m.ews.Deliver(folder, raw)
	} else if m.pop3 != nil {
		if folder != "INBOX" {
			t.Fatalf("coretest: a POP3 server has no folder %q", folder)
		}
		m.pop3.Deliver(raw)
	} else if _, err := m.imap.User.Append(folder, bytes.NewReader(raw), &imap.AppendOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := e.Svc.SyncNow(context.Background(), accountID); err != nil {
		t.Fatal(err)
	}
}

// AutoSync reports whether the Service syncs in the background, as it does
// unless WithoutAutoSync.
func (e *Env) AutoSync() bool { return e.auto }

// Sent is every message the account's sending server accepted, as sent.
func (e *Env) Sent(accountID int64) [][]byte {
	m := e.mail(accountID)
	if m.jmap != nil {
		var out [][]byte
		for _, sub := range m.jmap.Submissions() {
			out = append(out, sub.Raw)
		}
		return out
	}
	var out [][]byte
	for _, msg := range e.SMTP(accountID).Messages() {
		out = append(out, msg.Data)
	}
	return out
}

type msgConfig struct {
	received                   time.Time // zero: date
	inReplyTo, messageID, html string
	date                       time.Time
	atts                       []attachment
	header                     []string
}

type attachment struct {
	name, ctype, cid string
	data             []byte
}

type MsgOption func(*msgConfig)

func InReplyTo(id string) MsgOption { return func(c *msgConfig) { c.inReplyTo = id } }
func MessageID(id string) MsgOption { return func(c *msgConfig) { c.messageID = id } }

// Received sets when the receiving server took the message, its topmost
// Received header: mail delayed on the way. Without it, that is its Date.
func Received(t time.Time) MsgOption { return func(c *msgConfig) { c.received = t } }

// HTML adds an HTML alternative to the text body.
func HTML(html string) MsgOption { return func(c *msgConfig) { c.html = html } }
func Date(d time.Time) MsgOption { return func(c *msgConfig) { c.date = d } }

// Header adds a header line, as "List-Id: <news.example>".
func Header(line string) MsgOption { return func(c *msgConfig) { c.header = append(c.header, line) } }
func Attachment(name, ctype string, data []byte) MsgOption {
	return func(c *msgConfig) { c.atts = append(c.atts, attachment{name: name, ctype: ctype, data: data}) }
}
func Inline(cid, ctype string, data []byte) MsgOption {
	return func(c *msgConfig) { c.atts = append(c.atts, attachment{ctype: ctype, cid: cid, data: data}) }
}

// leaf is a base64 body part: base64 never contains the "--coretest-" boundaries.
func leaf(header string, data []byte) string {
	return header + "Content-Transfer-Encoding: base64\r\n\r\n" + base64.StdEncoding.EncodeToString(data) + "\r\n"
}

func multipart(kind, boundary string, parts ...string) string {
	s := "Content-Type: multipart/" + kind + "; boundary=" + boundary + "\r\n\r\n"
	for _, p := range parts {
		s += "--" + boundary + "\r\n" + p
	}
	return s + "--" + boundary + "--\r\n"
}

// Msg builds a raw message. Without MessageID it gets a random one; without
// Date, the running Env's time (or the current time).
func Msg(from, to, subject, body string, opts ...MsgOption) []byte {
	now := time.Now()
	if clk := live.Load(); clk != nil {
		now = clk.Now()
	}
	c := msgConfig{messageID: rand.Text() + "@coretest", date: now}
	for _, o := range opts {
		o(&c)
	}
	if c.received.IsZero() {
		c.received = c.date
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Received: from mail.example.com by mx.example.com with ESMTPS id coretest; %s\r\n", c.received.Format(time.RFC1123Z))
	fmt.Fprintf(&b, "Message-ID: <%s>\r\nFrom: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMIME-Version: 1.0\r\n",
		c.messageID, from, to, mime.QEncoding.Encode("utf-8", subject), c.date.Format(time.RFC1123Z))
	if c.inReplyTo != "" {
		fmt.Fprintf(&b, "In-Reply-To: <%s>\r\nReferences: <%s>\r\n", c.inReplyTo, c.inReplyTo)
	}
	for _, l := range c.header {
		b.WriteString(l + "\r\n")
	}
	part := leaf("Content-Type: text/plain; charset=utf-8\r\n", []byte(body))
	if c.html != "" {
		part = multipart("alternative", "coretest-alt", part, leaf("Content-Type: text/html; charset=utf-8\r\n", []byte(c.html)))
	}
	if len(c.atts) > 0 {
		parts := []string{part}
		for _, a := range c.atts {
			if a.cid != "" {
				parts = append(parts, leaf(fmt.Sprintf("Content-Type: %s\r\nContent-ID: <%s>\r\nContent-Disposition: inline\r\n", a.ctype, a.cid), a.data))
				continue
			}
			parts = append(parts, leaf(fmt.Sprintf("Content-Type: %s\r\nContent-Disposition: attachment; filename=%q\r\n", a.ctype, a.name), a.data))
		}
		part = multipart("mixed", "coretest-mixed", parts...)
	}
	b.WriteString(part)
	return []byte(b.String())
}

// LLM is a fake OpenAI-compatible model service.
type LLM struct{ srv *testllm.Server }

// LLM registers a fake model service "test" with model "m1" and makes
// "test/m1" the default model.
func (e *Env) LLM(t *testing.T) *LLM {
	t.Helper()
	l := e.LLMService(t, "test", "openai")
	ctx := context.Background()
	st, err := e.Svc.GetSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	st.DefaultModel = "test/m1"
	if _, err := e.Svc.SetSettings(ctx, st); err != nil {
		t.Fatal(err)
	}
	return l
}

// LLMService registers a fake model service name of kind ("openai",
// "openai-responses" or "anthropic") with model "m1": "<name>/m1" picks it.
func (e *Env) LLMService(t *testing.T, name, kind string) *LLM {
	t.Helper()
	srv := testllm.Start(t, kind)
	srv.SetModels("m1")
	in := core.ModelServiceInput{Name: name, Kind: kind, BaseURL: srv.URL, APIKey: "test-key", Models: []string{"m1"}}
	if _, err := e.Svc.AddModelService(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	return &LLM{srv}
}

// Script appends model turns; once they run out every request gets "ok".
func (l *LLM) Script(turns ...Turn) { l.srv.Script(turns...) }

// Requests is how many chat requests the service got.
func (l *LLM) Requests() int { return len(l.srv.Requests()) }

// RequestLog returns every chat request the service got, raw.
func (l *LLM) RequestLog() []Request { return l.srv.Requests() }

// Release lets hanging turns finish.
func (l *LLM) Release() { l.srv.Release() }

// Rearm makes turns hang again after a Release: a test that releases one run
// can hold the next.
func (l *LLM) Rearm() { l.srv.Rearm() }

// PluginFixture copies the fixture plugin name into a temporary directory and
// returns it. Fixtures are looked up in core/coretest/testdata,
// core/plugins/testdata and core/testdata, in that order.
func PluginFixture(t *testing.T, name string) string {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	here := filepath.Dir(file)
	for _, root := range []string{filepath.Join(here, "testdata"), filepath.Join(here, "..", "plugins", "testdata"), filepath.Join(here, "..", "testdata")} {
		src := filepath.Join(root, name)
		if _, err := os.Stat(src); err != nil {
			continue
		}
		dst := filepath.Join(t.TempDir(), name)
		if err := os.CopyFS(dst, os.DirFS(src)); err != nil {
			t.Fatal(err)
		}
		return dst
	}
	t.Fatalf("coretest: no fixture plugin %q", name)
	return ""
}

// InstallPlugin installs the fixture plugin name, grants its permissions and enables it.
func (e *Env) InstallPlugin(t *testing.T, name string) {
	t.Helper()
	ctx := context.Background()
	info, err := e.Svc.InstallPlugin(ctx, PluginFixture(t, name))
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Svc.GrantPermission(ctx, info.Name); err != nil {
		t.Fatal(err)
	}
	if err := e.Svc.SetPluginEnabled(ctx, info.Name, true); err != nil {
		t.Fatal(err)
	}
}

// NativeChildEnv makes the test binary a fake plugin-host (ServeNativeIfChild);
// a Service gets it with SetNativeHostForTest(NativeChildEnv + "=1").
const NativeChildEnv = "GODWIT_CORETEST_NATIVE"

// ServeNativeIfChild serves as a native plugin's process when the test binary
// was started as one: it never loads a library (plugins.FakeNativeOpener). A
// TestMain whose tests run native plugins calls it first.
func ServeNativeIfChild() {
	if os.Getenv(NativeChildEnv) == "" || len(os.Args) < 2 || os.Args[1] != "plugin-host" {
		return
	}
	os.Exit(plugins.ServeNativeWith(os.Args[2:], os.Stdin, os.Stdout, os.Stderr, plugins.FakeNativeOpener(os.Stderr)))
}

// NativePluginFixture writes a native plugin source directory: a manifest
// (capabilities translate; a text setting endpoint with a default and a
// secret token) and a fake library (see plugins.FakeNativeOpener) whose
// describe matches the manifest unless describe is given; extra is merged
// into the fake library's JSON (record, initFail, echoStderr).
func NativePluginFixture(t *testing.T, name, version string, describe, extra map[string]any) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "src-"+name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	m := fmt.Sprintf(`{"name":%q,"version":%q,"description":"A native test plugin","native":{"abi":1},"capabilities":["translate"],
		"config":[{"key":"endpoint","type":"text","label":"Endpoint","default":"https://default.example"},{"key":"token","type":"secret","label":"Token"}]}`, name, version)
	if describe == nil {
		describe = map[string]any{"name": name, "version": version, "abi": 1, "capabilities": []string{"translate"}}
	}
	lib := map[string]any{"describe": describe}
	for k, v := range extra {
		lib[k] = v
	}
	b, err := json.Marshal(lib)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(m), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, plugins.LibraryName()), b, 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// mcpChildEnv makes the test binary serve MCP over stdio (ServeMCPIfChild).
const mcpChildEnv = "GODWIT_CORETEST_MCP"

// ServeMCPIfChild, called first in TestMain, turns a test binary started by
// MCPCommand into a stdio MCP server with one read-only tool, lookup, and
// exits when the client goes away. Otherwise it returns at once.
func ServeMCPIfChild() {
	if os.Getenv(mcpChildEnv) == "" {
		return
	}
	srv := mcp.NewServer(&mcp.Implementation{Name: "coretest", Version: "1"}, nil)
	srv.AddTool(&mcp.Tool{Name: "lookup", Description: "Looks things up.", InputSchema: map[string]any{"type": "object"},
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}},
		func(_ context.Context, r *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "found " + string(r.Params.Arguments)}}}, nil
		})
	if err := srv.Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		fmt.Fprintln(os.Stderr, "coretest MCP server:", err)
		os.Exit(1)
	}
	os.Exit(0)
}

// MCPCommand is a stdio MCP server command: the test binary itself, whose
// TestMain must call ServeMCPIfChild.
func MCPCommand(t *testing.T) (cmd string, args []string, env map[string]string) {
	t.Helper()
	return os.Args[0], nil, map[string]string{mcpChildEnv: "serve-lookup"}
}

// RegistryServer is a plugin registry over https with its own signing key.
type RegistryServer struct {
	Src       *core.RegistrySource
	srv       *httptest.Server
	key       ed25519.PrivateKey
	mu        sync.Mutex
	docs      map[string][]byte
	intercept func(w http.ResponseWriter, req *http.Request, body []byte) bool
}

// Intercept lets fn answer a request first (body is what the path serves,
// nil if none); returning false serves it as usual. nil removes it.
func (r *RegistryServer) Intercept(fn func(w http.ResponseWriter, req *http.Request, body []byte) bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.intercept = fn
}

// NewRegistryServer starts an empty registry; Publish puts one up.
func NewRegistryServer(t *testing.T) *RegistryServer {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	r := &RegistryServer{key: key, docs: map[string][]byte{}}
	r.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		b, ok := r.docs[req.URL.Path]
		fn := r.intercept
		r.mu.Unlock()
		if fn != nil && fn(w, req, b) {
			return
		}
		if !ok {
			http.NotFound(w, req)
			return
		}
		http.ServeContent(w, req, "", time.Time{}, bytes.NewReader(b)) // with Range, for resumed downloads
	}))
	t.Cleanup(r.srv.Close)
	r.Src = &core.RegistrySource{URL: r.srv.URL + "/registry.json", PublicKey: pub, Client: r.srv.Client()}
	return r
}

// URL is the server's address for path.
func (r *RegistryServer) URL(path string) string { return r.srv.URL + path }

// Serve puts body at path (an artifact), or removes it when body is nil.
func (r *RegistryServer) Serve(path string, body []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if body == nil {
		delete(r.docs, path)
		return
	}
	r.docs[path] = body
}

// Publish signs and serves reg as /registry.json with /registry.json.sig.
func (r *RegistryServer) Publish(t *testing.T, reg map[string]any) {
	t.Helper()
	b, err := json.Marshal(reg)
	if err != nil {
		t.Fatal(err)
	}
	r.Serve("/registry.json", b)
	r.Serve("/registry.json.sig", []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(r.key, b))+"\n"))
}

// Tamper changes the published registry without signing it again.
func (r *RegistryServer) Tamper(fn func([]byte) []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.docs["/registry.json"] = fn(r.docs["/registry.json"])
}

// NativeRelease is a registry release of the NativePluginFixture plugin
// name at version for this platform, its library served from r.
func (r *RegistryServer) NativeRelease(t *testing.T, name, version string, extra map[string]any) map[string]any {
	t.Helper()
	src := NativePluginFixture(t, name, version, nil, extra)
	manifest, err := os.ReadFile(filepath.Join(src, "plugin.json"))
	if err != nil {
		t.Fatal(err)
	}
	lib, err := os.ReadFile(filepath.Join(src, plugins.LibraryName()))
	if err != nil {
		t.Fatal(err)
	}
	return r.release(name, version, plugins.PlatformKey(), manifest, lib)
}

// NativeModelsRelease is a registry release of a native plugin offering
// models (the fake library's "models" list), recording each models.* request
// to record + "." + method.
func (r *RegistryServer) NativeModelsRelease(t *testing.T, name, version, record string, models []any) map[string]any {
	t.Helper()
	manifest := fmt.Sprintf(`{"name":%q,"version":%q,"native":{"abi":1},"capabilities":["models"]}`, name, version)
	lib, err := json.Marshal(map[string]any{"record": record, "models": map[string]any{"models": models},
		"describe": map[string]any{"name": name, "version": version, "abi": 1, "capabilities": []string{"models"}}})
	if err != nil {
		t.Fatal(err)
	}
	return r.release(name, version, plugins.PlatformKey(), []byte(manifest), lib)
}

// ScriptRelease is a registry release of a one-file script plugin.
func (r *RegistryServer) ScriptRelease(name, version, perms, code string) map[string]any {
	manifest := fmt.Sprintf(`{"name":%q,"version":%q,"main":"index.js","permissions":%s}`, name, version, perms)
	return r.release(name, version, plugins.AnyPlatform, []byte(manifest), []byte(code))
}

func (r *RegistryServer) release(name, version, key string, manifest, file []byte) map[string]any {
	path := "/files/" + name + "-" + version + "-" + key
	r.Serve(path, file)
	sum := sha256.Sum256(file)
	return map[string]any{"version": version, "manifest": json.RawMessage(manifest),
		"artifacts": map[string]any{key: map[string]any{"url": r.URL(path), "sha256": hex.EncodeToString(sum[:]), "size": len(file)}}}
}

// Registry is a registry document updated at updated with plugins, each
// {"name", "title", "summary", "releases"} (see NativeRelease, ScriptRelease).
func Registry(updated time.Time, plugins ...map[string]any) map[string]any {
	return map[string]any{"schema": 1, "updated": updated.UTC().Format(time.RFC3339), "plugins": plugins}
}
