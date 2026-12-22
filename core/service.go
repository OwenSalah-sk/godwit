// Package core is Godwit's mail engine.
package core

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/backend/conn"
	"github.com/godwit-email/godwit/backend/ews"
	"github.com/godwit-email/godwit/core/ai"
	"github.com/godwit-email/godwit/core/ai/mask"
	"github.com/godwit-email/godwit/core/ai/mask/guard"
	"github.com/godwit-email/godwit/core/auth"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/core/mailsync"
	"github.com/godwit-email/godwit/core/plugins"
	"github.com/godwit-email/godwit/core/store"
	"github.com/godwit-email/godwit/internal/avatar"
	"github.com/godwit-email/godwit/internal/imagecache"
	"github.com/godwit-email/godwit/internal/imagefetch"
	"github.com/godwit-email/godwit/internal/perftrace"
	"github.com/godwit-email/godwit/internal/sysproxy"
)

// ErrClosed is returned by calls made after Close.
var ErrClosed = errors.New("service is closed")

// Options configures a Service.
type Options struct {
	DataDir  string
	AutoSync bool // run a background sync worker per account
	// LabelMail runs the label classifier in the background (the apps set it;
	// tests call it by hand or leave it off so their scripted models stay theirs).
	LabelMail bool
	// SecurityMail runs the single background security worker. The apps enable
	// it; deterministic tests may drive scanSecurityBatch explicitly.
	SecurityMail bool
	// SummarizeMail runs 收到就总结's summarizer in the background (the apps
	// set it; tests call summarizeBatch by hand).
	SummarizeMail bool
	// SystemLanguage is the operating system language (BCP 47) the GUI passes in; empty means "en".
	SystemLanguage string
	// Keyring 存储凭据；进程内首次设置的非 nil 实现由所有 Service 共用。
	// nil 沿用当前实现，未设置时使用 go-keyring。iOS 等平台由外壳提供实现；
	// cmd/godwit 仅在用户设置 GODWIT_KEYRING_FILE 时传入加密文件实现。
	Keyring Keyring
	// ImageClient downloads remote mail images; nil is imagefetch.NewClient(false)
	// (public hosts only). Tests give one that reaches loopback.
	ImageClient *http.Client
	// LookupTXT finds sender logos (BIMI) in DNS; nil is the system resolver,
	// unless ImageClient is set, which keeps tests off real DNS.
	LookupTXT avatar.LookupTXT
	// UnsubscribeClient sends one-click unsubscribes; nil is one dialing as
	// ImageClient's default does (public hosts only). Core never lets it
	// follow a redirect or keep cookies. Tests give one that reaches loopback.
	UnsubscribeClient *http.Client
	// SystemProxy is the proxy the computer's settings give for a request to
	// u, nil for none; nil is sysproxy.For. Tests stand in for it.
	SystemProxy func(u *url.URL) *url.URL
	// EWSNet is how Autodiscover reaches the network when an EWS account is
	// added without its URL; zero is the system's. Tests point it at a fake.
	EWSNet ews.Net
	// Registry is where reviewed plugins are listed; nil turns the plugin
	// directory off (DefaultRegistry is Godwit's own). The apps set it.
	Registry *RegistrySource
	// AppVersion is this build's version, for a release's minGodwit; "" or "dev" takes any.
	AppVersion string
	// SystemTranslator is the system's on-device translation, offered as the
	// built-in system-translation plugin; nil leaves that plugin out.
	SystemTranslator SystemTranslator
	// AppleIntelligence is the system's on-device intelligence on macOS,
	// offered as the built-in apple-intelligence plugin; nil leaves that plugin out.
	AppleIntelligence AppleIntelligence
	// ModelsDev is models.dev's catalog (ai.ModelsDevURL), where models'
	// display names and context windows come from; "" fetches none (the apps set it).
	ModelsDev string
	// NotifyMCPSend posts a notification, with no mail content, pointing to
	// send request id that waits for the user (每次确认) while no ui client is
	// connected to show it; false: it cannot post one, and 每次确认 refuses the
	// send. nil: none is posted, as false.
	NotifyMCPSend func(id int64) bool
	// OpenURL opens an external URL in the user's default browser.
	OpenURL func(url string) error
	// Recognizer reads for 识别模型 while it is on; nil is AstrLink Guard
	// from its files in the cache (recognitionModelDir). Tests give a fake.
	Recognizer mask.Recognizer
	// GuardCoreML is the CoreML bridge AstrLink Guard reads with on a Mac
	// (libgodwit-guard-coreml.dylib); "" leaves it on the CPU.
	GuardCoreML string
	// RecognitionModelSources are where 识别模型's files are downloaded from, in
	// order, each a URL their paths follow; nil is Hugging Face, then its
	// mirror. Tests give httptest servers'.
	RecognitionModelSources []string
	// RecognitionModelClient downloads them; nil is one through the system proxy
	// (imagefetch.SystemProxy), to public hosts only. Tests give one that
	// reaches loopback.
	RecognitionModelClient *http.Client
	// PrintPDF lays out an HTML document as a PDF, for rules that export
	// one; the GUI sets it. nil fails those actions (RuleFailNoPDF).
	PrintPDF func(ctx context.Context, html string) ([]byte, error)
	// RecentLog reads the process's recent log lines for RecentLog(); nil reads
	// package-level RecentLog.
	RecentLog func() string
	// TrayShown reports whether the backend's tray shows Godwit's icon; nil:
	// it has none (no graphical session).
	TrayShown func() bool
	// ShowUI opens what (an OpenTarget) in Godwit's interface for OpenDraft
	// and OpenMessage: a connected interface is asked on its events, else
	// the backend starts one. nil: the backend can show no window (no
	// desktop session), and those return ErrNoWindow.
	ShowUI func(what string) error
	// MCPHTTPStatus reports the MCP endpoint over HTTP (ADR 0057) the
	// backend serves; nil: this process serves none (MCPHTTPUnavailable).
	MCPHTTPStatus func() MCPHTTPStatus
	// StopUIBackend shuts this backend down through its usual close path; set
	// when the interface started it (ADR 0038). nil: the user started it, and
	// the ui role's StopUIBackend is refused.
	StopUIBackend func()
	// ExternalDir is where an agent gateway such as magpie writes the model
	// services, MCP servers, skills and instructions Godwit mirrors (ADR 0041);
	// "" turns that off. The apps set ~/.godwit/external.
	ExternalDir string
	// StopWithUI runs StopUIBackend once the last interface's connection
	// ends, however it ended and whatever 后台收信 says: the backend of a
	// mygo dev session goes with its interface (ADR 0038).
	StopWithUI bool
}

// Service owns the database and event bus of one Godwit data directory.
type Service struct {
	skillsMu  sync.Mutex
	db        *store.DB
	bus       *events.Bus
	journal   *journal   // what each published event changed (Changes, ADR 0051)
	replies   replyCache // what 回复状态 reads from the mail, kept current from the journal
	dataDir   string
	opts      Options
	installID string // namespaces this data directory's keychain entries
	images    *imagecache.Cache

	locksMu sync.Mutex
	locks   map[int64]chan struct{} // per-account 1-slot semaphore: sync and op pushing never overlap
	kept    map[int64]*downloadConn // an attachmentFetcher's connection between two files
	cacheMu sync.Mutex              // a cached file and its row change together: evict holds no account lock

	settingsMu sync.Mutex                  // settings read then written (SetSettings, the trusted senders)
	settingsAt settingsReads               // what loadSettings read, while the store has not written since
	proxy      atomic.Pointer[proxyConfig] // the saved proxy (loadProxy, SetSettings), read by Proxy
	switches   atomic.Pointer[netSwitches] // 网络隐私's saved switches (loadNetSwitches, SetSettings)
	editMu     sync.Mutex                  // local changes (SetFlags, Move, Delete, drafts, Send) read then write
	ruleRunMu  sync.Mutex                  // one rule run at a time (runRule): the consumer, a retry, a run over existing mail

	outboxLocks sync.Map // account ID → 1-slot semaphore, independent of the receive lock
	workersMu   sync.Mutex
	workers     map[int64]*worker
	closed      bool
	inboxRounds atomic.Bool                   // background rounds cover the inbox only; the window's state (SetInboxOnly)
	timeZone    atomic.Pointer[time.Location] // the UI's current IANA time zone (SetTimeZone); nil is time.Local

	uiMu       sync.Mutex              // connected RoleUI sessions and in-process UI state
	uiSessions map[*uiSession]struct{} // live RoleUI connections (WithUISession)
	quitStop   func()                  // the tray's 退出并停止收信 waiting for the interface to quit (StopWhenUIQuits)

	callsMu     sync.Mutex
	extMu       sync.Mutex        // one syncExternal at a time, and extSeen
	extSeen     map[string]string // each external file's stamp at its last sync
	extBy       atomic.Pointer[string]
	extDirty    atomic.Bool                         // the user changed a service or server: a name an entry was skipped for may be free now
	extWake     chan struct{}                       // check the external folder now (wakeExternal)
	extByRead   bool                                // extBy holds what the external.by row says; under extMu
	extModels   atomic.Pointer[map[string]OwnModel] // managed services' models by base URL + "\n" + ID, for historyBudget
	modelMu     sync.RWMutex                        // writers: a model service's row and key change together; readers see both or neither (ponytail: global, per-id if contended)
	modelHTTP   *http.Client                        // model-service HTTP through the user's proxy (New); tests swap it
	aiMu        sync.Mutex
	ai          *ai.Engine         // created on first use; see aiEngine
	appleClient *http.Client       // cached client for Apple Intelligence on-device model
	secrets     secretSet          // extension secrets, redacted by the engine and extension output
	calls       map[*call]struct{} // explicit network calls in flight (SyncNow, downloads, ...)
	callsClosed bool
	removing    map[int64]bool // accounts RemoveAccount is deleting

	maskMu sync.Mutex
	mask   *mask.Masker // created on first use; see masker
	guard  *guardModel  // 识别模型 while it is on; see recognizer

	recognitionModelMu sync.Mutex       // held while 识别模型's files download (DownloadRecognitionModel)
	recognition        recognitionState // how 识别模型 last read

	openpgp openpgpCache // OpenPGPMessage's recent results, shared by the reader's header and body

	unsubMu   sync.Mutex
	unsubbing map[int64]bool // messages whose one-click unsubscribe is under way

	oauthMu sync.Mutex
	flows   map[string]oauthFlow  // OAuth flows begun and not yet awaited or cancelled
	grants  map[string]oauthGrant // finished flows' grants, kept for grantTTL

	tokMu      sync.Mutex
	tokens     map[int64]oauthToken    // OAuth accounts' access tokens; never stored
	refreshing map[int64]chan struct{} // per-account 1-slot semaphore around a token refresh

	modelTokMu      sync.Mutex
	modelTokens     map[int64]modelToken    // OAuth model services' access tokens; never stored
	modelRefreshing map[int64]chan struct{} // per-service 1-slot semaphore around a token refresh

	compacting sync.Map // conversation ID -> true while compactLater runs for it

	ledger *runLedger // runs' and approvals' states, runs in flight

	subsMu     sync.Mutex
	subs       map[int64]map[*witStream]bool // SubscribeConversation streams by conversation
	subsClosed bool
	streamsEnd chan struct{}  // closed by Close: every witStream stops delivering
	streams    sync.WaitGroup // witStream goroutines

	sendReqMu sync.Mutex
	sendReqs  map[int64]*mcpSend // godwit mcp's send requests not ended (mcpsend.go), by ID
	sendReqID int64              // the last send request ID handed out

	assistMu      sync.Mutex // finding or creating a draft's assist conversation
	sessionGrants sync.Map   // grantKey -> true: session grants (本次对话都允许)
	setAside      sync.Map   // run ID -> []grantKey: the grants a question asked again set aside till it replaces or not

	toolsMu sync.Mutex
	tools   map[string]toolDesc // tools Wit runs can offer, by name

	credMu  sync.Mutex
	credVer map[int64]uint64 // bumped when the user gives an account new credentials

	pluginsMu         sync.RWMutex               // writers: installs, updates, grants, enabling, uninstalls; readers: ListPlugins
	running           map[string]*runningPlugin  // started plugins by name
	assets            modelAssets                // plugin models' files (assets.go); nil is noModelAssets
	pluginGen         uint64                     // last runningPlugin.gen handed out
	hooksMu           sync.Mutex                 // cursor writes, events_log cleanup, hookWakes
	hookWakes         map[chan struct{}]struct{} // each running dispatcher's wake-up
	labelsMu          sync.Mutex                 // label writes: a name is checked and saved under it
	sigMu             sync.Mutex                 // signature writes (read, images stored, HTML saved, unused images cleaned), and a draft taking a signature; before editMu
	parentMu          sync.Mutex                 // attaching an account: the one-level check and the write (ADR 0066)
	identityMu        sync.Mutex                 // identity writes: the uniqueness check and the write
	labelWake         chan struct{}              // wakes the label classifier
	labelQuiet        quietSince                 // its last look found no work (pollWait)
	summaryWake       chan struct{}              // wakes 收到就总结's summarizer
	securityMu        sync.Mutex                 // scan admission and progress scope
	storage           storageState               // storage analyses running and quotas read (ADR 0071)
	securityRunning   bool
	securitySyncs     int
	securitySince     int64
	securityThrough   int64
	securityTotal     int
	securityWake      chan struct{} // wakes the security scanner
	securityQuiet     quietSince    // its last look found no work (pollWait)
	reclaimWake       chan struct{} // wakes the free-space reclaimer (reclaimSoon)
	labelJudge        func(context.Context) (ai.Judge, error)
	summaryBare       bool // summarize without replyByFormat: the reply-date eval's baseline
	securityJudge     func(context.Context) (ai.Judge, error)
	securityRaw       func(context.Context, int64) ([]byte, error)
	securityLookupTXT func(context.Context, string) ([]string, error)
	clockMu           sync.RWMutex
	clock             Clock              // outbox timing and Wit's time note; nil is the real clock
	hookClock         plugins.Clock      // hook backoff and polling; nil is the real clock
	pluginNet         plugins.NetOptions // ctx.net.fetch's network; tests inject a resolver and dialer
	pluginClock       plugins.Clock      // plugin VM call limits; nil is the real clock
	nativeCmd         []string           // a native plugin's process: this executable's plugin-host
	nativeEnv         []string           // and its whole environment
	registryMu        sync.Mutex         // registry cache writes; registryErr
	registryErr       string             // why the last registry refresh failed; "" it did not

	serverDraftMu    sync.Mutex  // server_drafts decisions: a sync's server drafts step, a take-over; before editMu
	deleteMu         sync.Mutex  // DeleteMail from its pick to its hold, and ConfirmCleanup: concurrent deletes neither hold the same mail twice nor pass the cap together; before editMu
	localHoldMu      sync.Mutex  // guards localHoldAt and localHoldStop
	localHoldAt      time.Time   // when the armed sweepLocalHolds runs
	localHoldStop    func() bool // stops it
	serverDraftFlush sync.Map    // draft IDs (int64) to store at the next round, without waiting ServerDraftIdle

	catalog     atomic.Pointer[ai.ModelCatalog] // models.dev's (modelcatalog.go); nil knows none
	catalogTry  atomic.Int64                    // when a fetch last started, Unix nanoseconds
	catalogBusy atomic.Bool                     // a fetch is running

	mcpMu   sync.Mutex          // MCP server changes and connecting, one at a time; before mcpStMu and toolsMu
	mcpStMu sync.Mutex          // guards mcpSt
	mcpSt   map[int64]*mcpState // MCP servers' connections, listed tools and errors

	checksMu   sync.Mutex
	sendChecks map[string]keptCheck // beforeSend checks with warnings, by digest, until they expire
	sendNow    func() time.Time     // stored checks' clock; nil is time.Now

	abWriteMu        sync.Mutex              // serializes address-book/collection writes vs sync commits
	abSync           sync.Map                // address book id -> *sync.Mutex: one discovery and reconciliation of it at a time
	abTokMu          sync.Mutex              // guards abTokens and abRefreshLocks
	abTokens         map[int64]auth.Grant    // cached OAuth access tokens by address book ID
	abRefreshLocks   map[int64]chan struct{} // per-address-book OAuth refresh semaphores
	abTimerMu        sync.Mutex              // guards abTimerStop and abTimerActive
	abTimerStop      func() bool             // stops the current 30-minute poll timer
	abTimerActive    bool                    // true once the background address-book loop armed a timer
	abWake           chan struct{}           // wakes the background address-book sync loop
	addressBooksHook func(context.Context)   // optional instance callback invoked on AddressBooksChanged

	sl simpleLoginState // the SimpleLogin integration (simplelogin.go)

	closeOnce sync.Once
	closeErr  error
}

var (
	proxyOwner atomic.Pointer[Service]
	proxyHooks sync.Once
)

func ownerProxy(u *url.URL) *url.URL { return proxyOwner.Load().Proxy(u) }

// modelTransport carries requests to model services (listing models, judges,
// runs) through the user's proxy, as mail goes (conn.HTTPTransport): a
// provider reachable only through the system or custom proxy would otherwise
// fail or answer from the wrong region, e.g. HTTP 451 (#1021).
// http.DefaultTransport follows *_PROXY only, which an app started from the
// Dock or Start menu does not have.
func modelTransport() *http.Transport { return conn.HTTPTransport() }

// New creates DataDir if needed and opens DataDir/godwit.db.
func New(ctx context.Context, opts Options) (*Service, error) {
	if opts.GuardCoreML != "" {
		guard.CoreMLLibrary = opts.GuardCoreML // before the model's first Load
	}
	if opts.Keyring != nil {
		setKeyring(opts.Keyring) // before anything reads a credential
	}
	if err := os.MkdirAll(opts.DataDir, 0o700); err != nil {
		return nil, err
	}
	db, err := store.Open(ctx, filepath.Join(opts.DataDir, "godwit.db"))
	if err != nil {
		return nil, err
	}
	perftrace.Mark("core.store.Open")
	install, err := loadInstallID(ctx, db)
	if err != nil {
		db.Close()
		return nil, err
	}
	s := &Service{db: db, bus: events.New(), dataDir: opts.DataDir, opts: opts, installID: install, streamsEnd: make(chan struct{}),
		clock: testClock, hookClock: testHookClock, pluginClock: testPluginClock, labelWake: make(chan struct{}, 1), summaryWake: make(chan struct{}, 1), securityWake: make(chan struct{}, 1), reclaimWake: make(chan struct{}, 1), abWake: make(chan struct{}, 1)}
	perftrace.Mark("core.install_id")
	s.extWake = make(chan struct{}, 1)
	s.journal = newServiceJournal()
	s.bus.Tap(s.journal.record)
	s.ledger = &runLedger{db: db, host: s}
	if err := s.recoverOutbox(ctx); err != nil {
		db.Close()
		return nil, err
	}
	perftrace.Mark("core.recover_outbox")
	s.labelJudge = s.defaultLabelJudge
	s.securityJudge = s.defaultSecurityJudge
	s.securityRaw = s.GetRawMessage
	_ = os.RemoveAll(s.rawOutDir()) // RawMessageFile's left by an interface that died
	s.assets = newModelAssets(s)
	if exe, err := os.Executable(); err == nil {
		s.nativeCmd = []string{exe, "plugin-host"}
	}
	s.nativeEnv = []string{"PATH=" + os.Getenv("PATH")}
	for _, kv := range os.Environ() { // a plugin reaching its service goes through the user's proxy
		k, _, _ := strings.Cut(kv, "=")
		switch strings.ToUpper(k) { // as set, once each: Windows names ignore case
		case "HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "ALL_PROXY":
			s.nativeEnv = append(s.nativeEnv, kv)
		}
	}
	if opts.SystemProxy == nil {
		s.opts.SystemProxy = sysproxy.For
	}
	if err := s.loadProxy(ctx); err != nil {
		// an unreadable settings row must not keep mail from starting; the default, 跟随系统, stands until a save
		slog.Warn("proxy settings unreadable, following the system proxy", "err", err)
		s.setProxy(defaultSettings(), "")
	}
	if err := s.loadNetSwitches(ctx); err != nil {
		slog.Warn("network privacy settings unreadable, using the defaults", "err", err)
		s.setNetSwitches(defaultSettings())
	}
	// the hooks are package-wide: the last Service started owns them; they are
	// set once and read the owner atomically, as an earlier Service's dial may still run
	proxyOwner.Store(s)
	proxyHooks.Do(func() { conn.SystemProxy, imagefetch.SystemProxy = ownerProxy, ownerProxy })
	s.modelHTTP = &http.Client{Transport: modelTransport(), CheckRedirect: ai.NoRedirectClient.CheckRedirect}
	if opts.ImageClient == nil {
		s.opts.ImageClient = imagefetch.NewClient(false)
		if opts.LookupTXT == nil {
			s.opts.LookupTXT = net.DefaultResolver.LookupTXT
		}
	}
	if opts.UnsubscribeClient == nil {
		s.opts.UnsubscribeClient = &http.Client{Transport: imagefetch.NewTransport(false), Timeout: imagefetch.Timeout}
	}
	if opts.RecognitionModelClient == nil {
		s.opts.RecognitionModelClient = &http.Client{Transport: imagefetch.NewTransport(false)} // no overall limit: downloadFile stops a stalled one
	}
	perftrace.Mark("core.proxy_and_clients")
	if err := s.openImageCache(); err != nil {
		db.Close()
		return nil, fmt.Errorf("image cache: %w", err)
	}
	perftrace.Mark("core.image_cache")
	s.registerAskTools()
	s.registerAssistTools()
	s.registerQuestionTool()
	perftrace.Mark("core.register_tools")
	if err := s.backfillHistories(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("conversation histories: %w", err)
	}
	perftrace.Mark("core.backfill_histories")
	if err := s.backfillPi(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("conversation histories: %w", err)
	}
	perftrace.Mark("core.backfill_pi")
	if err := s.backfillSlugs(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("model service slugs: %w", err)
	}
	perftrace.Mark("core.backfill_slugs")
	if err := s.captureAliases(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("model service aliases: %w", err)
	}
	perftrace.Mark("core.capture_aliases")
	if err := s.fixSignatureNames(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("signature names: %w", err)
	}
	perftrace.Mark("core.fix_signature_names")
	if err := s.seedLabels(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("labels: %w", err)
	}
	perftrace.Mark("core.seed_labels")
	if err := s.seedSavedViews(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("views: %w", err)
	}
	perftrace.Mark("core.seed_saved_views")
	if err := s.sweepModelKeys(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("model service keys: %w", err)
	}
	perftrace.Mark("core.sweep_model_keys")
	if err := s.cleanOrphans(ctx); err != nil {
		db.Close()
		return nil, err
	}
	perftrace.Mark("core.clean_orphans")
	if opts.Registry != nil {
		if err := s.applyCachedRegistry(ctx); err != nil {
			db.Close()
			return nil, fmt.Errorf("plugin registry: %w", err)
		}
	}
	perftrace.Mark("core.registry_cache")
	s.sweepAssets(ctx) // best effort: what is left is only disk space
	// 保留 30 天 holds with masking or the AI off since, when nothing reads or writes the log.
	perftrace.Mark("core.sweep_assets")
	if err := s.exec(ctx, pruneMaskLog()); err != nil {
		db.Close()
		return nil, fmt.Errorf("masking log: %w", err)
	}
	perftrace.Mark("core.prune_mask_log")
	if err := s.startPlugins(ctx); err != nil {
		s.Close() // stops dispatchers already started
		return nil, err
	}
	perftrace.Mark("core.start_plugins")
	if err := s.loadMCPSecrets(ctx); err != nil {
		s.Close()
		return nil, err
	}
	perftrace.Mark("core.mcp_secrets")
	s.startJanitor()
	s.startExternalSync()
	s.startReclaim()
	s.startBackfills()
	s.startImageRetention()
	if err := s.startRules(ctx); err != nil {
		s.Close()
		return nil, err
	}
	if opts.LabelMail {
		s.startLabeler()
	}
	if opts.SummarizeMail {
		s.startSummarizer()
	}
	if opts.SecurityMail {
		s.startSecurityScanner()
	}
	s.startImagePrefetch()
	if opts.Registry != nil {
		s.startRegistryRefresh()
	}
	if opts.ModelsDev != "" {
		s.loadCatalog()
		s.startCatalogRefresh()
	}
	perftrace.Mark("core.start_background")
	accs, err := s.ListAccounts(ctx)
	if err != nil {
		s.Close()
		return nil, err
	}
	for _, a := range accs {
		if a.Kind != KindLocalArchive {
			s.startWorker(a.ID)
		}
	}
	go s.sweepLocalHolds() // holds that ended while Godwit was closed (ADR 0071)
	perftrace.Mark("core.start_workers")
	s.startAddressBookSync()
	perftrace.Mark("core.address_books")
	s.startSimpleLogin()
	s.startAppleRelay()
	if err := s.ledger.recover(ctx); err != nil {
		s.Close()
		return nil, err
	}
	perftrace.Mark("core.ledger_recover")
	return s, nil
}

// Close refuses new calls with ErrClosed, cancels the explicit network calls and
// background workers, waits for them (each records its outcome) and releases the
// database. Concurrent and repeated calls all wait for the same shutdown.
func (s *Service) Close() error {
	s.closeOnce.Do(func() {
		s.callsMu.Lock()
		s.callsClosed = true
		s.callsMu.Unlock()
		s.stopCalls(func(int64) bool { return true })
		s.stopPlugins()
		s.localHoldMu.Lock()
		if s.localHoldStop != nil {
			s.localHoldStop()
		}
		s.localHoldMu.Unlock()
		s.stopMCP()    // after stopCalls: nothing connects any more
		s.endStreams() // every run, resumes included, has published its end
		s.closeOAuth()
		s.aiMu.Lock()
		if s.ai != nil {
			s.ai.Close() // every call using it has ended
		}
		s.aiMu.Unlock()
		s.workersMu.Lock()
		s.closed = true
		ws := slices.Collect(maps.Values(s.workers)) // includes workers a RemoveAccount is still stopping
		s.workersMu.Unlock()
		for _, w := range ws {
			w.cancel()
		}
		for _, w := range ws {
			<-w.done
		}
		s.workersMu.Lock()
		s.workers = nil
		s.workersMu.Unlock()
		s.images.Close() // no download outlives the Service
		s.closeErr = s.db.Close()
	})
	return s.closeErr
}

// call is an explicit network call in flight.
type call struct {
	accountID int64 // 0 before the account exists (AddAccount)
	cancel    context.CancelFunc
	done      chan struct{}
}

type callKey struct{}

// begin registers an explicit call on accountID (0 until bind names it) before it
// touches the database or network. Its context also ends when the Service closes
// or the account is removed, which then wait for end; end must be called once
// the call has recorded its outcome.
func (s *Service) begin(ctx context.Context, accountID int64) (context.Context, func(), error) {
	s.callsMu.Lock()
	defer s.callsMu.Unlock()
	if s.callsClosed {
		return nil, nil, ErrClosed
	}
	if s.removing[accountID] {
		return nil, nil, fmt.Errorf("account %d is being removed", accountID)
	}
	ctx, cancel := context.WithCancel(ctx)
	c := &call{accountID: accountID, cancel: cancel, done: make(chan struct{})}
	ctx = context.WithValue(ctx, callKey{}, c)
	if s.calls == nil {
		s.calls = map[*call]struct{}{}
	}
	s.calls[c] = struct{}{}
	return ctx, func() {
		cancel()
		s.callsMu.Lock()
		delete(s.calls, c)
		s.callsMu.Unlock()
		close(c.done)
	}, nil
}

// bind ties the call begun with ctx to accountID once the call has read it, so
// removing that account stops it.
func (s *Service) bind(ctx context.Context, accountID int64) error {
	s.callsMu.Lock()
	defer s.callsMu.Unlock()
	if s.removing[accountID] {
		return fmt.Errorf("account %d is being removed", accountID)
	}
	ctx.Value(callKey{}).(*call).accountID = accountID
	return nil
}

// stopCalls cancels the calls whose account matches and waits for them to end.
func (s *Service) stopCalls(match func(accountID int64) bool) {
	s.callsMu.Lock()
	var stop []*call
	for c := range s.calls {
		if match(c.accountID) {
			c.cancel()
			stop = append(stop, c)
		}
	}
	s.callsMu.Unlock()
	for _, c := range stop {
		<-c.done
	}
}

// cleanOrphans removes files under cache/, drafts/ and outbox/ that no row refers
// to: leftovers of crashes and failed removals. It runs before any worker starts.
func (s *Service) cleanOrphans(ctx context.Context) error {
	dataDir, err := filepath.Abs(s.dataDir)
	if err != nil {
		return err
	}
	keep := map[string]bool{}
	for _, q := range []string{
		"SELECT cache_path FROM attachments WHERE cache_path IS NOT NULL",
		"SELECT raw_path FROM outbox WHERE state != 'done'",
		"SELECT path FROM draft_attachments WHERE path IS NOT NULL",
	} {
		rows, err := s.db.Query(ctx, q)
		if err != nil {
			return err
		}
		for _, r := range rows.Values {
			p, err := filepath.Abs(store.Str(r[0]))
			if err != nil {
				continue
			}
			// Rows keep absolute paths: under another spelling of the data dir
			// (a symlink, a case, a moved home) every live file would look orphaned.
			if !strings.HasPrefix(p, dataDir+string(filepath.Separator)) {
				slog.Warn("orphan sweep skipped: a stored path is outside the data dir", "path", p, "dataDir", dataDir)
				return nil
			}
			keep[p] = true
		}
	}
	imagesDir, guardDir := filepath.Join(dataDir, "cache", "images"), filepath.Join(dataDir, "cache", "guard")
	for _, sub := range []string{"cache", "drafts", "outbox"} {
		err := store.CleanOrphans(filepath.Join(dataDir, sub), func(p string) bool {
			p, err := filepath.Abs(p)
			// the image cache and 识别模型 own their files
			return err != nil || keep[p] || strings.HasPrefix(p, imagesDir+string(filepath.Separator)) || strings.HasPrefix(p, guardDir+string(filepath.Separator))
		})
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// Subscribe returns UI notifications and a func that unsubscribes.
func (s *Service) Subscribe() (<-chan events.Event, func()) { return s.bus.Subscribe() }

// Publish announces ev to every Subscribe stream, the ui client's among them:
// the owner process's own events (a notification clicked, a quit from its
// tray). Not exposed over RPC.
func (s *Service) Publish(ev events.Event) { s.bus.Publish(ev) }

// StopUIBackend shuts down a backend the interface started (Options.StopUIBackend),
// as quitting Godwit does; it returns before the shutdown runs. A backend the
// user started (--headless), or one whose 后台收信 is BackgroundReceiveAlways,
// refuses and keeps running, unless the tray's 退出并停止收信 asked for it
// (StopWhenUIQuits). So does one another interface is still connected to;
// one that is quitting (SetUIReady off, or it asked here) does not count,
// though its connection may not have ended yet.
func (s *Service) StopUIBackend(ctx context.Context) error {
	s.uiMu.Lock()
	if sess := uiSessionFromContext(ctx); sess != nil {
		sess.quitting = true
	}
	s.uiMu.Unlock()
	if stop := s.takeQuitStop(); stop != nil {
		stop()
		return nil
	}
	if s.opts.StopUIBackend == nil {
		return errors.New("the user started this backend; it keeps running")
	}
	if st, err := s.GetSettings(ctx); err == nil && st.BackgroundReceive == BackgroundReceiveAlways {
		return errors.New("background receiving is always on; the backend keeps running")
	}
	s.uiMu.Lock()
	others := false
	for sess := range s.uiSessions {
		others = others || !sess.quitting
	}
	s.uiMu.Unlock()
	if others {
		return errors.New("another interface is connected; the backend keeps running")
	}
	s.opts.StopUIBackend()
	return nil
}

// TrayShown reports whether this backend's tray shows Godwit's icon, for the
// interface: closing its window hides it only where the tray can bring it back.
func (s *Service) TrayShown(ctx context.Context) (bool, error) {
	return s.opts.TrayShown != nil && s.opts.TrayShown(), nil
}

// ReplaceUIBackend shuts down a backend the interface started so that an
// interface of another version can start its own: like StopUIBackend, but
// even when 后台收信 is BackgroundReceiveAlways, since the new backend goes on
// receiving. A backend the user started (--headless) still refuses.
func (s *Service) ReplaceUIBackend(ctx context.Context) error {
	if s.opts.StopUIBackend == nil {
		return errors.New("the user started this backend; it keeps running")
	}
	s.opts.StopUIBackend()
	return nil
}

// lockAccount takes the account's sync lock, or gives up when ctx ends. It closes
// a connection kept for the next file, so the holder's is the account's only one.
func (s *Service) lockAccount(ctx context.Context, id int64) (unlock func(), err error) {
	unlock, err = s.acquireAccount(ctx, id)
	if err != nil {
		return nil, err
	}
	if k := s.takeKept(id, nil); k != nil {
		k.release()
	}
	return unlock, nil
}

func (s *Service) accountLock(id int64) chan struct{} {
	s.locksMu.Lock()
	defer s.locksMu.Unlock()
	if s.locks == nil {
		s.locks = map[int64]chan struct{}{}
	}
	if s.locks[id] == nil {
		s.locks[id] = make(chan struct{}, 1)
	}
	return s.locks[id]
}

// tryLockAccount takes the account's sync lock if free, leaving a kept
// connection untouched. It never waits or invokes beforeLockWait.
func (s *Service) tryLockAccount(id int64) (unlock func(), ok bool) {
	sem := s.accountLock(id)
	select {
	case sem <- struct{}{}:
		return func() { <-sem }, true
	default:
		return nil, false
	}
}

// acquireAccount is lockAccount leaving a kept connection to the caller.
func (s *Service) acquireAccount(ctx context.Context, id int64) (unlock func(), err error) {
	sem := s.accountLock(id)
	select {
	case sem <- struct{}{}:
		return func() { <-sem }, nil
	default:
	}
	if beforeLockWait != nil {
		beforeLockWait(id)
	}
	select {
	case sem <- struct{}{}:
		return func() { <-sem }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// takeKept removes and returns the account's kept connection, if it is owner's
// (any owner's when nil). Whoever gets it alone may use or close it.
func (s *Service) takeKept(id int64, owner *attachmentFetcher) *downloadConn {
	s.locksMu.Lock()
	defer s.locksMu.Unlock()
	k := s.kept[id]
	if k == nil || owner != nil && k.owner != owner {
		return nil
	}
	delete(s.kept, id)
	return k
}

// keepConn leaves k with the account for the lock's next holder. The caller holds
// the lock, having taken what was kept.
func (s *Service) keepConn(id int64, k *downloadConn) {
	if k == nil {
		return
	}
	s.locksMu.Lock()
	defer s.locksMu.Unlock()
	if s.kept == nil {
		s.kept = map[int64]*downloadConn{}
	}
	s.kept[id] = k
}

// SetInboxOnly narrows the workers' rounds to the inbox while on: the
// window is in the background, where only new mail needs to arrive for its
// notification, and every other folder would cost a round each. Turning it
// off wakes every worker so the folders catch up at once. SyncNow is never
// narrowed: a sync the user asks for is whole.
func (s *Service) SetInboxOnly(on bool) { s.setInboxOnly(on, 0) }

// setInboxOnly is SetInboxOnly whose catch-up leaves out an account whose
// last sync of every folder ended less than fresh ago: the window coming to
// the front (focusCatchUp), which happens far more often than its folders
// change. Their full rounds come when due, and SyncNow is never held back.
func (s *Service) setInboxOnly(on bool, fresh time.Duration) {
	if s.inboxRounds.Swap(on) == on || on {
		return // unchanged, or narrowed: the next rounds follow on their own
	}
	now := time.Now()
	s.workersMu.Lock()
	defer s.workersMu.Unlock()
	for _, w := range s.workers {
		if at := w.fullAt.Load(); fresh > 0 && at != 0 && now.Sub(time.Unix(0, at)) < fresh {
			continue
		}
		w.full.Store(true)
		select {
		case w.wake <- struct{}{}:
		default: // one is already pending
		}
	}
}

// InboxOnly reports whether background rounds cover the inbox only.
func (s *Service) InboxOnly() bool { return s.inboxRounds.Load() }

// SyncNow connects to the account's IMAP server, pushes queued local changes,
// sends and files the outbox, and fetches new mail. Calls for the same account
// run one at a time.
func (s *Service) SyncNow(ctx context.Context, accountID int64) error {
	ctx, end, err := s.begin(ctx, accountID)
	if err != nil {
		return err
	}
	defer end()
	if local, err := s.localArchive(ctx, accountID); local || err != nil {
		return err
	}
	return s.syncNow(ctx, accountID, true, nil)
}

// quietRound is how long a background round runs before it says so
// (SyncStarted): a routine round, as an IDLE wake's or a local change's,
// ends sooner and the sync status goes on showing when the account last
// synced. One that runs longer is fetching something the user may wait for,
// or the server is slow, and shows as syncing until it ends. Tests lower it.
var quietRound = 3 * time.Second

// syncNow is SyncNow for the worker (explicit false), fetching only the
// folders in only (nil: all). An explicit sync says SyncStarted once it has
// the account; a worker's round only past quietRound. Either ends with
// SyncFinished or SyncFailed, which come after any SyncStarted. A cancelled
// sync is a shutdown, not a failure.
func (s *Service) syncNow(ctx context.Context, accountID int64, explicit bool, only []backend.FolderRef) error {
	unlock, err := s.lockAccount(ctx, accountID)
	if err != nil {
		return err
	}
	defer unlock()
	s.securityMu.Lock()
	s.securitySyncs++
	s.securityMu.Unlock()
	defer func() { s.securityMu.Lock(); s.securitySyncs--; s.securityMu.Unlock() }()
	var mu sync.Mutex // the end waits for a SyncStarted being published
	ended := false
	started := func() {
		mu.Lock()
		defer mu.Unlock()
		if !ended {
			s.bus.Publish(events.Event{Type: events.SyncStarted, AccountID: accountID})
		}
	}
	end := func(ev events.Event) {
		mu.Lock()
		ended = true
		mu.Unlock()
		if ev.Type != "" {
			s.bus.Publish(ev)
		}
	}
	if explicit {
		started()
	} else {
		t := time.AfterFunc(quietRound, started)
		defer t.Stop()
	}
	if err := s.syncAccount(ctx, accountID, explicit, only); err != nil {
		var ev events.Event
		if ctx.Err() == nil {
			// Safe to show: conn never includes server text or the password in login errors.
			ev = events.Event{Type: events.SyncFailed, AccountID: accountID, Error: err.Error(), Kind: string(conn.Classify(err))}
		}
		end(ev)
		return err
	}
	if only == nil {
		s.fullSynced(accountID)
	}
	end(events.Event{Type: events.SyncFinished, AccountID: accountID})
	return nil
}

// Test hooks, nil in production: afterAccountRead runs in dialAccount after it read
// the account row, beforeLockWait when lockAccount finds the lock taken and is about to wait.
var (
	afterAccountRead func(id int64)
	beforeLockWait   func(id int64)
)

// dialAccount signs in to the account's receiving server and returns the
// session. A refused access token is refreshed and tried once more; a refused
// login also marks the account reauth_required. release closes the session
// and must be called; cancelling ctx aborts blocked reads.
func (s *Service) dialAccount(ctx context.Context, accountID int64) (recv backend.Receiver, release func(), err error) {
	acc, err := s.account(ctx, accountID)
	if err != nil {
		return nil, nil, err
	}
	if acc.Kind == KindLocalArchive {
		return nil, nil, ErrLocalArchive
	}
	if afterAccountRead != nil {
		afterAccountRead(accountID)
	}
	var ver uint64
	var rejected, tok string
	recv = newReceiver(acc.Receiving, acc.Email, func(ctx context.Context) (backend.Credentials, error) {
		cr, v, err := s.slotCredentials(ctx, acc, false, rejected)
		tok, ver = cr.Token, v
		return cr, err
	})
	d, err := recv.Describe(ctx) // signs in
	// A refused access token may just be stale: refresh it and try once more.
	if errors.Is(err, backend.ErrAuthFailed) && tok != "" && acc.AuthType == AuthOAuth {
		rejected = tok
		d, err = recv.Describe(ctx)
	}
	if err != nil {
		if errors.Is(err, backend.ErrAuthFailed) {
			if reply := conn.RefusalReply(err); reply != "" { // why, for an error report; the error drops it
				slog.Info("the server refused the login", "account", accountID, "host", acc.Receiving.Host, "reply", reply)
			}
			// Only while the account still receives as dialed: one that moved to
			// Graph meanwhile (SwitchToGraph) is not refused by its old server.
			err = errors.Join(err, s.ifCurrent(accountID, ver, func() error {
				_, err := s.execAccount(ctx, accountID, `UPDATE accounts SET status = 'reauth_required', status_detail = 'auth_rejected'
					WHERE id = ? AND recv_protocol = ? AND (status IS NOT 'reauth_required' OR status_detail IS NOT 'auth_rejected')`, accountID, acc.Receiving.Protocol)
				return err
			}))
		}
		return nil, nil, err
	}
	if err := s.ifCurrent(accountID, ver, func() error {
		// Each sign-in describes the same server: rewrite the row only when
		// that changed, not once per worker round.
		f := encodeFeatures(d)
		_, err := s.execAccount(ctx, accountID, "UPDATE accounts SET features = ? WHERE id = ? AND recv_protocol = ? AND features IS NOT ?", f, accountID, acc.Receiving.Protocol, f)
		return err
	}); err != nil {
		recv.Close()
		return nil, nil, err
	}
	// The credentials work: clear reauth_required as it is now, not as it was read
	// above, since another login may have failed meanwhile. A parked worker resumes.
	// SMTP's refusal (smtp_reauth) is separate and stays until checkSMTP clears it.
	r, err := s.execAccount(ctx, accountID, "UPDATE accounts SET status = 'ok', status_detail = '' WHERE id = ? AND status = 'reauth_required'", accountID)
	if err != nil {
		recv.Close()
		return nil, nil, err
	}
	if r.Changes > 0 {
		s.wakeWorker(accountID)
	}
	stop := context.AfterFunc(ctx, func() { recv.Close() })
	return recv, func() { stop(); recv.Close() }, nil
}

// TracePrefix 标记日志中已脱敏的 IMAP trace 行，供错误报告识别。
const TracePrefix = conn.TracePrefix

// syncAccount runs one sync, fetching only the folders in only (nil: all). An
// SMTP login failure skips the outbox but not the rest; it is returned at the
// end, so a worker round ends and parks.
func (s *Service) syncAccount(ctx context.Context, accountID int64, explicit bool, only []backend.FolderRef) (err error) {
	recv, release, err := s.dialAccount(ctx, accountID)
	if err != nil {
		return err
	}
	defer release()
	if s.quotaStale(accountID) { // on this session: no sign-in of its own
		s.readQuota(ctx, accountID, recv)
	}
	// Purge and archive undo deadlines wake the worker again.
	defer s.wakeForOps(ctx, accountID, s.clk().Now())
	// Queued first, so this round's push expunges and its fetch drops the rows.
	if err := mailsync.QueuePurge(ctx, s.db, recv, accountID); err != nil {
		return err
	}
	// The outbox before the push: a bulk change (thousands of ops) or a failing
	// op must not hold mail the user sent.
	useSMTP, smtpErr := s.checkSMTP(ctx, accountID, explicit)
	// Before a sync stored the folders, where the Sent folder is is not known:
	// the outbox runs once more after the fetch to file what it sent.
	sent, folders, err := mailsync.SentFolder(ctx, s.db, accountID)
	if err != nil {
		return err
	}
	if useSMTP {
		smtpErr = s.processOutbox(ctx, recv, accountID, explicit)
		if smtpErr != nil && !errors.Is(smtpErr, backend.ErrAuthFailed) {
			return smtpErr
		}
	}
	if err := s.pushOps(ctx, recv, accountID, mailsync.PushOps); err != nil {
		return err
	}
	if only != nil {
		// 未完成操作和已清除邮件的本地收尾都需要完整拉取，重启后也一样。
		full, err := mailsync.NeedsFullFetch(ctx, s.db, accountID)
		if err != nil {
			return err
		}
		if full {
			only = nil
		} else if sent != "" && !slices.Contains(only, sent) {
			uncertain, err := s.hasUncertainOutbox(ctx, accountID)
			if err != nil {
				return err
			}
			if uncertain {
				only = append(slices.Clone(only), sent)
			}
		}
	}
	more, err := mailsync.Fetch(ctx, s.db, recv, accountID, s.bus, only, originals{s, accountID})
	if err == nil {
		err = s.logDaily(ctx) // daily rules run after the day's first complete sync
	}
	s.notifyHooks() // rows committed before an error count too
	// Server keywords become labels.
	if ierr := s.importKeywordLabels(ctx, accountID); ierr != nil && ctx.Err() == nil {
		slog.Warn("keyword labels not imported", "account", accountID, "err", ierr)
	}
	s.wakeLabeler()
	s.wakeSummarizer()
	if more {
		if only == nil {
			s.workersMu.Lock()
			if w := s.workers[accountID]; w != nil {
				w.full.Store(true)
			}
			s.workersMu.Unlock()
		}
		// Let the next scheduled poll continue the backfill in paced IMAP mode.
		if s.imapPollInterval(ctx, accountID) == 0 {
			s.wakeWorker(accountID)
		}
	}
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	// Ops that waited for a move's claim can go now; ones already tried are not retried.
	if err := s.pushOps(ctx, recv, accountID, mailsync.PushNewOps); err != nil {
		return err
	}
	// After the fetch, which shows what other apps did in the Drafts folder.
	if err := s.syncServerDrafts(ctx, recv, accountID); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		slog.Warn("server drafts not synced", "account", accountID, "err", err)
	}
	if useSMTP && smtpErr == nil && !folders {
		smtpErr = s.processOutbox(ctx, recv, accountID, explicit)
	}
	return smtpErr
}

// checkSMTP reports whether the outbox may use SMTP: never for a
// receive-only account. After SMTP refused the
// password the outbox pauses: a worker sync skips it without logging in, and an
// explicit SyncNow tries one SMTP login (Graph or EWS for an account that
// sends through it), which on success clears smtp_reauth.
func (s *Service) checkSMTP(ctx context.Context, accountID int64, explicit bool) (bool, error) {
	rows, err := s.db.Query(ctx, "SELECT smtp_reauth, receive_only FROM accounts WHERE id = ?", accountID)
	if err != nil || len(rows.Values) == 0 {
		return err == nil, err
	}
	if store.Int(rows.Values[0][1]) != 0 { // a receive-only account never logs in to SMTP
		return false, nil
	}
	if store.Int(rows.Values[0][0]) == 0 {
		return true, nil
	}
	if !explicit {
		return false, nil
	}
	acc, err := s.account(ctx, accountID)
	if err != nil {
		return false, err
	}
	sa := &sendAuth{s: s, acc: acc}
	login := func() error {
		switch p := sa.acc.Sending.Protocol; {
		case p == auth.Graph:
			_, err := sa.credentials(ctx) // a Graph token in hand is the check
			return err
		case sendsViaReceiving(p): // it sends through the receiving server: sign in there, never to SMTP
			r := newReceiver(sa.acc.Receiving, sa.acc.Email, sa.credentials)
			defer r.Close()
			_, err := r.Check(ctx)
			return err
		}
		return smtpSender(sa.acc.Sending, sa.credentials).Check(ctx)
	}
	if err = login(); err != nil && sa.retry(ctx, err) {
		err = login()
	}
	if err != nil {
		return false, err
	}
	_, err = s.execAccount(ctx, accountID, "UPDATE accounts SET smtp_reauth = 0 WHERE id = ? AND smtp_reauth <> 0", accountID)
	return err == nil, err
}

// pushOps pushes queued local changes. Ops that became conflict or failed are
// announced with SyncFailed and the sync goes on.
func (s *Service) pushOps(ctx context.Context, recv backend.Receiver, accountID int64,
	push func(context.Context, *store.DB, backend.Receiver, int64, time.Time) error) error {
	err := push(ctx, s.db, recv, accountID, s.clk().Now())
	var problems *mailsync.OpsError
	if errors.As(err, &problems) {
		if len(problems.Changed) > 0 {
			s.announce(ctx, accountID, problems.Changed)
		}
		if err == error(problems) {
			s.bus.Publish(events.Event{Type: events.SyncFailed, AccountID: accountID, Error: problems.Error()})
			return nil
		}
	}
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// announce publishes MessagesChanged for messages changed outside a local edit.
func (s *Service) announce(ctx context.Context, accountID int64, ids []int64) {
	ev := events.Event{Type: events.MessagesChanged, AccountID: accountID, MessageIDs: ids}
	for _, id := range ids {
		if r, err := s.db.Query(ctx, "SELECT thread_id FROM messages WHERE id = ?", id); err == nil && len(r.Values) > 0 && r.Values[0][0] != nil {
			ev.ThreadIDs = append(ev.ThreadIDs, store.Int(r.Values[0][0]))
		}
	}
	ev.ThreadIDs = slices.Compact(slices.Sorted(slices.Values(ev.ThreadIDs)))
	s.bus.Publish(ev)
}

func (s *Service) setStatus(ctx context.Context, accountID int64, status, detail string) error {
	_, err := s.execAccount(ctx, accountID, "UPDATE accounts SET status = ?, status_detail = ? WHERE id = ? AND (status IS NOT ? OR status_detail IS NOT ?)",
		status, detail, accountID, status, detail)
	return err
}

// ListFolders returns the account's folders with their unread counts. Each role
// is on one folder at most, the one mailsync.RoleFolder resolves; inbox and
// Gmail's Starred (flagged) are detected only.
func (s *Service) ListFolders(ctx context.Context, accountID int64) ([]Folder, error) {
	sc := s.accessScope(ctx)
	// Roles resolve over every folder, as mailsync.RoleFolder does; the scope only hides rows (ADR 0045).
	rows, err := s.db.Query(ctx, `SELECT id, account_id, name, COALESCE(role, ''), role_override, delim, `+sc.folders("f")+`
		FROM folders f WHERE account_id = ? ORDER BY id`, accountID)
	if err != nil {
		return nil, err
	}
	if len(rows.Values) == 0 {
		return []Folder{}, nil
	}
	type counts struct{ unread, total int }
	byFolder := make(map[int64]counts, len(rows.Values))
	if sc == nil {
		// No scope: the counts read no message row they can do without.
		// The totals come from the locations alone and the unread counts
		// read the account's unread mail through messages_unseen, so both
		// scale with what they count, not with the account's mail.
		totals, err := s.db.Query(ctx, folderTotals, accountID)
		if err != nil {
			return nil, err
		}
		unread, err := s.db.Query(ctx, folderUnread, accountID)
		if err != nil {
			return nil, err
		}
		for _, r := range totals.Values {
			byFolder[store.Int(r[0])] = counts{total: int(store.Int(r[1]))}
		}
		for _, r := range unread.Values {
			c := byFolder[store.Int(r[0])]
			c.unread = int(store.Int(r[1]))
			byFolder[store.Int(r[0])] = c
		}
	} else {
		crows, err := s.db.Query(ctx, `SELECT l.folder_id,
			SUM(CASE WHEN instr(m.flags, '\Seen') = 0 THEN 1 ELSE 0 END),
			COUNT(*)
			FROM folders f
			JOIN message_locations l ON l.folder_id = f.id AND l.shown = 1
			JOIN messages m ON m.id = l.message_id
			WHERE f.account_id = ? AND `+notPurgedCond+` AND `+sc.messages("m")+`
			GROUP BY l.folder_id`, accountID)
		if err != nil {
			return nil, err
		}
		for _, r := range crows.Values {
			byFolder[store.Int(r[0])] = counts{unread: int(store.Int(r[1])), total: int(store.Int(r[2]))}
		}
	}
	// Resolve each overridable role with the same precedence as mailsync.RoleFolder:
	// role_override == role, else role_override == '' and role == role, else AltRole(role), lowest id first.
	roles := map[int64]string{}
	for _, role := range mailsync.Roles {
		alt := mailsync.AltRole(role)
		bestID, bestPri := int64(0), 0
		for _, r := range rows.Values {
			id, det, over := store.Int(r[0]), store.Str(r[3]), store.Str(r[4])
			pri := 0
			switch {
			case over == role && det == role:
				pri = 4
			case over == role:
				pri = 3
			case over == "" && det == role:
				pri = 2
			case over == "" && det == alt:
				pri = 1
			}
			if pri > bestPri {
				bestID, bestPri = id, pri
			}
		}
		if bestID != 0 {
			roles[bestID] = role
		}
	}
	out := make([]Folder, 0, len(rows.Values))
	for _, r := range rows.Values {
		if store.Int(r[6]) == 0 {
			continue
		}
		id := store.Int(r[0])
		det := store.Str(r[3])
		if det != "inbox" && det != "flagged" {
			det = ""
		}
		cnt := byFolder[id]
		out = append(out, Folder{ID: id, AccountID: store.Int(r[1]), Name: store.Str(r[2]),
			Role: cmp.Or(roles[id], det), Delim: store.Str(r[5]), Unread: cnt.unread, Total: cnt.total})
	}
	if err := s.hideMailboxUnread(ctx, accountID, out); err != nil { // an only identity's mail counts on its row
		return nil, err
	}
	if err := s.hideListMailFromSent(ctx, accountID, out); err != nil { // as Sent lists it (ADR 0052)
		return nil, err
	}
	return out, nil
}

// locPurgeWaits is mailsync.PurgeWaits on location alias l: a permanent
// delete of its message waits to be pushed. It needs no message row.
const locPurgeWaits = "EXISTS (SELECT 1 FROM ops o WHERE o.message_id = l.message_id AND o.kind = 'purge' AND o.state = 'pending')"

// locDeleted matches a location alias l whose message is marked \Deleted on
// the server (unexpunged by another IMAP client) for account ?1. Evaluated once
// per query from the messages_deleted covering partial index without reading
// message rows.
const locDeleted = `l.message_id IN (SELECT m.id FROM messages m WHERE m.account_id = ?1 AND instr(m.flags, '\Deleted') > 0)`

// folderTotals counts, per folder of account ?1, the shown locations whose
// message notPurgedCond keeps. It reads no message row.
const folderTotals = `SELECT l.folder_id, count(*)
	FROM folders f JOIN message_locations l ON l.folder_id = f.id AND l.shown = 1
	WHERE f.account_id = ?1 AND NOT ` + locPurgeWaits + ` AND NOT ` + locDeleted + ` GROUP BY l.folder_id`

// folderUnread counts, per folder, the shown locations of account ?'s
// unread messages that notPurgedCond keeps. A location's message is in its
// folder's account, so the account's unread mail is the folder's. The term
// instr(m.flags, '\Seen') = 0 is messages_unseen's condition as written, so
// the query reads unread mail only.
const folderUnread = `SELECT l.folder_id, count(*) FROM messages m JOIN message_locations l ON l.message_id = m.id AND l.shown = 1
	WHERE m.account_id = ? AND instr(m.flags, '\Seen') = 0 AND ` + notPurgedCond + ` GROUP BY l.folder_id`

// starredCountsSQL is StarredCounts' query. Its WHERE holds the term of the
// partial index messages_flagged as written, and the index holds every
// column the query reads, so it counts from the index alone;
// TestStarredPlans checks the plan.
const starredCountsSQL = `SELECT m.account_id, count(*) FROM messages m
	WHERE instr(m.flags, '\Seen') = 0 AND instr(m.flags, '\Flagged') > 0 AND ` + notPurgedCond + ` GROUP BY m.account_id`

// StarredCounts returns the unread count of starred messages by account ID, and total unread across all accounts.
func (s *Service) StarredCounts(ctx context.Context) (map[int64]int, int, error) {
	rows, err := s.db.Query(ctx, starredCountsSQL)
	if err != nil {
		return nil, 0, err
	}
	byAcc := map[int64]int{}
	total := 0
	for _, r := range rows.Values {
		acc, n := store.Int(r[0]), int(store.Int(r[1]))
		byAcc[acc] = n
		total += n
	}
	return byAcc, total, nil
}
