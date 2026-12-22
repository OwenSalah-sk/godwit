package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/core/ai"
	"github.com/godwit-email/godwit/core/ai/mask"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/core/gateway"
	gomail "github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/skills"
	"github.com/godwit-email/godwit/core/store"
)

// Settings are the app-wide preferences, stored as one JSON row.
// ReplyLanguage is "match" (the mail's language) or "reading".
type Settings struct {
	Theme, Density string
	// DarkTheme is the dark palette drawn whenever the app is dark (Theme
	// "dark", or "system" while the system is): one of DarkThemes. Midnight is
	// the default (DefaultDarkTheme), "" too, the near-black palette the dark
	// appearance had before the choice existed. Light mode has one palette.
	DarkTheme                                    string
	FontSize, BodyFontSize                       int // BodyFontSize 0 follows FontSize
	UILanguage, ReadingLanguage, ReplyLanguage   string
	NoTranslate                                  []string
	LaunchAtLogin, ShowTrayIcon, UnreadInMenuBar bool
	UnreadOnAppIcon                              bool
	TrayIconAppearance                           string `json:",omitempty"` // empty: automatic; light, dark or color
	// QuitToMenuBar is ⌘Q keeps Godwit in the menu bar (macOS): ⌘Q and the app
	// menu's Quit hide every window and the Dock icon and leave Godwit running
	// in the menu bar, still receiving mail, rather than quit. It holds only
	// while the tray icon shows (the way back) and BackgroundReceive goes on
	// after the window closes; otherwise Quit quits. Off by default.
	QuitToMenuBar bool
	// StartHidden is 启动时收起到菜单栏 (macOS): an interface the system opens
	// at login (LaunchAtLogin) keeps its window closed, Godwit in the menu bar
	// until the tray icon opens it. It holds only where the menu bar can keep
	// Godwit (app.StartsHidden); a launch by the user opens the window. Off by
	// default.
	StartHidden bool
	// BackgroundReceive is 后台收信, how long the backend keeps receiving
	// once the interface goes: BackgroundReceiveStopOnClose,
	// BackgroundReceiveUntilQuit (the default) or BackgroundReceiveAlways.
	// Enabled background rules raise it to at least BackgroundReceiveUntilQuit.
	BackgroundReceive string
	// BackgroundSync is what syncs while the window is behind another app:
	// BackgroundSyncInbox (the default; "" too), whose other folders catch up
	// when the window comes back, once they have gone focusCatchUp without a
	// sync, or BackgroundSyncAll.
	BackgroundSync               string
	NotifyNewMail, NotifyPreview bool
	// NotifyNewMailDisabledAccounts contains accounts muted independently of the master switch.
	NotifyNewMailDisabledAccounts map[int64]bool `json:",omitempty"`
	QuickReplies, ThreadView      bool
	// SummaryMode is 邮件总结: SummaryOff (the default; "" too), SummaryOpen
	// (as mail opens) or SummaryArrive (收到就总结: new unreplied mail too, in
	// the background, while SummaryOnArrival lets it be chosen).
	SummaryMode              string
	ThreadCollapse           bool // collapse runs of folded messages into an expandable card
	ThreadCollapseThreshold  int  // a longer thread keeps its newest this many messages in sight and collapses the older; MinThreadCollapse to MaxThreadCollapse
	DefaultModel, SmallModel string
	// DefaultModelBy names the agent gateway whose file chooses DefaultModel
	// (ADR 0041); "" when it is the user's own. Read, never saved: the user's
	// own default stays stored beneath it and is the default again once the
	// gateway's file stops choosing.
	DefaultModelBy string
	// Translator is the reader's translation channel: "" the model, or
	// "plugin/<name>" a plugin declaring translate (ListTranslators).
	Translator string
	// JudgeService is the slug of the service whose judge answers typed
	// questions; "" (or one gone or with judge off): the DefaultModel does.
	JudgeService string
	// JudgeThreshold is the minimum predicate probability treated as yes by
	// app features, from MinJudgeThreshold to MaxJudgeThreshold. Raw judge
	// answers keep their probabilities.
	JudgeThreshold float64
	LocalAPI       bool // the GUI serves the Local API; off by default
	// ExperimentalJMAP (实验性 JMAP) offers JMAP when adding an account; off
	// by default. Off, JMAP accounts already added keep working.
	ExperimentalJMAP bool
	// ExperimentalEWS (实验性 EWS) offers Exchange (EWS) when adding an
	// account; off by default. Off, EWS accounts already added keep working.
	ExperimentalEWS bool
	// ExperimentalPOP3 (实验性 POP3) offers POP3 when adding an account; off
	// by default. Off, POP3 accounts already added keep working.
	ExperimentalPOP3 bool
	// ExperimentalGmailAPI (实验性 Gmail API) offers Gmail API when adding a
	// Gmail account with the user's own OAuth client; off by default. Off,
	// Gmail API accounts already added keep working.
	ExperimentalGmailAPI bool
	// MCPSend is what godwit mcp's send_draft does (通过 MCP 发送):
	// MCPSendOff, MCPSendConfirm (the default; "" too) or MCPSendDirect.
	MCPSend string
	// AIDelete is AI 删除邮件 (ADR 0071), what Wit's and godwit mcp's deletes
	// do: AIDeleteOff, AIDeleteConfirm or AIDeleteAllow (the default; "" too).
	AIDelete string `json:",omitempty"`
	// HoldDays is 待删除期, the days mail AI deleted waits before it is
	// deleted for good: one of HoldDayChoices; 0 is DefaultHoldDays.
	HoldDays int `json:",omitempty"`
	// MCPHTTP serves godwit mcp's tools over HTTP on 127.0.0.1:MCPHTTPPort
	// while the backend runs and the Local API is on (ADR 0057); off by
	// default. MCPHTTPPort 0 is DefaultMCPHTTPPort.
	MCPHTTP     bool
	MCPHTTPPort int
	// SignatureDelimiter puts the RFC 3676 "-- " line before a new draft's
	// signature, which clients such as Mutt and Thunderbird recognize and
	// fold; off by default.
	SignatureDelimiter bool
	// ComposeFormat is the format new drafts start in (Draft.Format):
	// FormatHTML (the default; "" too) or FormatPlain. An account's own
	// Account.ComposeFormat comes first.
	ComposeFormat string
	// ReplyInKind writes a reply in the format of the mail it answers: plain
	// text to a mail with no HTML, HTML to one with HTML, whatever
	// ComposeFormat says; off by default. Forwards keep the default.
	ReplyInKind bool
	// AutoLabel lets the classifier label new Inbox mail; on by default.
	// A rescan runs either way.
	AutoLabel bool
	// Masking is 脱敏 (docs/adr/0025-mask-at-cloud-egress.md): keys, ID and
	// card numbers go to a model off this device as placeholders. On by
	// default, for settings stored before it too.
	Masking bool
	// MaskCategories say which categories masking finds, and what is done
	// with each one's values.
	MaskCategories MaskCategories
	// MaskWords are the user's own words to mask (自定义词), as TERM: in either
	// letter case unless MaskWordsCase, inside longer words unless MaskWordsWhole.
	MaskWords                     []string
	MaskWordsCase, MaskWordsWhole bool
	// MaskRules are the user's patterns (自定义正则), each masking as its kind;
	// at most mask.MaxRules, checked as they are saved.
	MaskRules []mask.Rule
	// MaskAllow are the values never masked (白名单), whatever their letter case; at most mask.MaxAllow.
	MaskAllow []string
	// SecurityWarnings shows potential spoofing and authentication failure warnings
	// in the reader; on by default.
	SecurityWarnings bool
	// VerifiedBadge shows a verified badge for authenticated senders (DKIM/DMARC);
	// on by default.
	VerifiedBadge bool
	// SecurityAI analyzes unverified email contents with the configured judge
	// model, which may be remote, to detect fraud and phishing; off by default.
	SecurityAI bool
	// RuleAI lets rules take AI actions (让 Wit 起草回复, 让 Wit 提取要点),
	// which send the mail to the default model, masked, unattended
	// (docs/adr/0030-mail-rules.md); off by default (ADR 0010).
	RuleAI bool
	// RecognitionModel is 识别模型 (docs/adr/0028-recognition-model-for-masking.md): a
	// model on this device finds names, addresses, accounts, phone numbers,
	// email addresses, secrets and card numbers the rules can't. Off by default; it turns on only once its
	// files are here (ErrRecognitionModelMissing), and turns names on with it.
	RecognitionModel bool
	// LabelDisplay is how label chips show: LabelDisplayBoth (the default;
	// "" too), LabelDisplayIcon or LabelDisplayText.
	LabelDisplay string
	// CollapseQuotes folds the quoted text of a mail (what it replies to or forwards)
	// behind a button in the reader, leaving what its sender wrote.
	CollapseQuotes bool
	// ImageRetentionDays deletes a cached remote image that has gone unread this
	// many days: 0 keeps it until the cache is full, then evicts the least
	// recently used (MaxBytes). Attachments are not in that cache.
	ImageRetentionDays int
	// SidebarOrder is the mail sidebar's sections, top to bottom, as a comma-separated
	// permutation of SidebarSections ("" is the default, views, labels, accounts).
	SidebarOrder string
	// SidebarAccountsOpen is which accounts' folders the mail sidebar shows,
	// by account ID, as the user left them; an account not in it takes the
	// default (only the first is open).
	SidebarAccountsOpen map[int64]bool
	// SidebarFoldersClosed is which nested user folders are folded in the mail
	// sidebar, by account ID and folder path key (segments joined by "\x00");
	// folders not listed start open.
	SidebarFoldersClosed map[int64][]string `json:",omitempty"`
	// ListRowOrder is what leads a mail list row: ListRowSender (the default; "" too)
	// puts who it is with first, ListRowSubject the subject.
	ListRowOrder string
	// ReaderWidth is how wide the reading column may grow: ReaderWidthNormal (the
	// default; "" too), ReaderWidthWide or ReaderWidthFull.
	ReaderWidth string
	// SidebarWidth is the page sidebars' width in DIPs, the user's drag:
	// 0 for the default, else 240 to 480.
	SidebarWidth int
	// ListWidth is the mail list's width in DIPs, the user's drag: 0 for the
	// default, else 280 to 560.
	ListWidth int
	// RemoteImages is when a message's remote images and sender avatars load, through the image
	// proxy: "auto" (default, "" too) at once, "trusted" for the trusted
	// senders only, "ask" after 加载图片. Mail in Junk never loads them by itself.
	RemoteImages string
	// ProxyMode is what mail, remote images, unsubscribes and the update
	// check connect through (网络代理, Service.Proxy): ProxySystem (the
	// default; "" too), ProxyCustom or ProxyOff. Only the user sets it: a
	// proxy reroutes mail.
	ProxyMode string
	// ProxyURL is 自定义's proxy, http://host:port or socks5://host:port
	// (ParseProxyURL), with no credentials. Checked only in ProxyCustom: the
	// other modes keep it as it is, so switching back loses nothing.
	ProxyURL string
	// ProxyBypass is 自定义's 不使用代理的主机: names, *-patterns, .suffixes,
	// addresses and CIDR ranges (sysproxy.Bypassed), at most MaxProxyBypass.
	ProxyBypass []string
	// ProxyUser is 自定义's username, "" for none.
	ProxyUser string
	// ProxyPassword is write-only: a SetSettings with one puts it in the
	// keychain (proxyKeyringUser); it is never stored here nor handed back.
	// ProxyPasswordSet says the keychain has one; a save turning it off
	// deletes it, and an empty ProxyPassword keeps it as it is. So a client
	// must send back the ProxyPasswordSet it loaded: a zero one clears the
	// password.
	ProxyPassword    string `json:",omitempty"`
	ProxyPasswordSet bool
	// The connections Godwit makes by itself (网络隐私, Network privacy),
	// each a switch, on by default.
	//
	// ModelCatalog fetches models.dev's catalog of model names and context
	// windows (Options.ModelsDev): a day old, and when an unlisted model is
	// asked about. Off, the copy already fetched stays in use.
	ModelCatalog bool
	// PluginRegistry refreshes the signed plugin directory (ADR 0016) from
	// dl.godwit.email a minute after start, then daily, and as 插件 opens.
	// Off, only RefreshPluginRegistry fetches it, so a release the reviewers
	// withdraw keeps running until then (trust_revoked waits for it).
	PluginRegistry bool
	// Gravatar, Favicons and BIMI are the sources of sender avatars, each
	// asked only where RemoteImages lets the message's images load:
	// gravatar.com, by a SHA-256 of the sender's address; the icon of the
	// sender's site (and of a model service's, ModelServiceAvatar); the logo
	// the sender's domain publishes at default._bimi. BIMI off also skips
	// the security scan's mark certificate (VMC) fetch, so no mail is
	// marked a certified brand.
	Gravatar, Favicons, BIMI bool
	// UpdateChecks lets the app ask by itself whether a newer Godwit is out:
	// the mygo updater's automatic checks (its updater.json, which the app
	// keeps in step) and the update card's. Off, only Check for Updates asks.
	UpdateChecks bool
	// SettingsVersion is 2 once the default text grew from 13 to 14 px and a
	// stored FontSize was raised by one to keep its sizes; 3 once a stored
	// BodyFontSize of 14, the old default, became 0 (follow FontSize); 4 once
	// Chinese language tags name the script (zh-CN → zh-Hans, zh-TW → zh-Hant);
	// 5 once the LightBackground switch became BackgroundSync; 6 once the
	// KeepInBackground switch became BackgroundReceive; 7 once the default
	// Density "compact" was renamed "standard"; 8 once the Summary switch
	// became SummaryMode.
	SettingsVersion int
}

const settingsVersion = 8

// chineseScriptTag is the script tag a region-tagged Chinese setting became
// in settings version 4.
var chineseScriptTag = map[string]string{"zh-CN": "zh-Hans", "zh-TW": "zh-Hant"}

func scriptTag(tag string) string {
	if t, ok := chineseScriptTag[tag]; ok {
		return t
	}
	return tag
}

// MinJudgeThreshold and MaxJudgeThreshold bound the user-adjustable cutoff.
const (
	MinJudgeThreshold = 0.5
	MaxJudgeThreshold = 0.95
)

// Label chips' looks (Settings.LabelDisplay): icon and name, icon only, name only.
const (
	LabelDisplayBoth = "both"
	LabelDisplayIcon = "icon"
	LabelDisplayText = "text"
)

// MaxImageRetentionDays bounds Settings.ImageRetentionDays.
const MaxImageRetentionDays = 365

// SidebarSections are the mail sidebar's movable sections, in the default order.
var SidebarSections = []string{"views", "labels", "accounts"}

// SidebarOrder is st's sidebar sections in the order the user chose, or the
// default one when none was, or the choice is not a permutation of SidebarSections.
func SidebarOrder(st Settings) []string {
	if order, ok := parseSidebarOrder(st.SidebarOrder); ok && st.SidebarOrder != "" {
		return order
	}
	return slices.Clone(SidebarSections)
}

func parseSidebarOrder(s string) ([]string, bool) {
	order := strings.Split(s, ",")
	sorted := slices.Sorted(slices.Values(order))
	want := slices.Sorted(slices.Values(SidebarSections))
	return order, slices.Equal(sorted, want)
}

// The dark palettes (Settings.DarkTheme): Midnight is near-black, Dim a soft
// neutral gray, Graphite a warm gray, Slate a blue-gray. internal/theme
// draws them.
const (
	DarkMidnight = "midnight"
	DarkDim      = "dim"
	DarkGraphite = "graphite"
	DarkSlate    = "slate"
)

// DarkThemes are the dark palettes in the picker's order, from the darkest.
var DarkThemes = []string{DarkMidnight, DarkDim, DarkGraphite, DarkSlate}

// DefaultDarkTheme is the palette of a new install, of settings stored before
// the choice existed, and of an empty or unknown name. To make another the
// default, change this line, run UPDATE_PREVIEW_THEME=1 go test ./webui -run
// TestPreviewThemeInSync, and follow the .dark block of web/src/shared/styles.css
// (TestStylesDarkIsTheDefaultPalette says what differs).
const DefaultDarkTheme = DarkMidnight

// What leads a list row (Settings.ListRowOrder).
const (
	ListRowSender  = "sender"
	ListRowSubject = "subject"
)

// What syncs while the window is in the background (Settings.BackgroundSync).
const (
	BackgroundSyncInbox = "inbox"
	BackgroundSyncAll   = "all"
)

// How long the backend keeps receiving mail (Settings.BackgroundReceive):
// it stops as the window closes; it stays after the window closes and stops
// as Godwit quits; it stays even then, quitting closing only the interface.
const (
	BackgroundReceiveStopOnClose = "stop_on_close"
	BackgroundReceiveUntilQuit   = "until_quit"
	BackgroundReceiveAlways      = "always"
)

// How wide the reading column may grow (Settings.ReaderWidth).
const (
	ReaderWidthNormal = "normal"
	ReaderWidthWide   = "wide"
	ReaderWidthFull   = "full"
)

// MinThreadCollapse and MaxThreadCollapse bound ThreadCollapseThreshold.
const (
	MinThreadCollapse     = 2
	MaxThreadCollapse     = 100
	DefaultThreadCollapse = 5
)

func defaultSettings() Settings {
	return Settings{Theme: "system", Density: "standard", DarkTheme: DefaultDarkTheme, FontSize: 14, SettingsVersion: settingsVersion, ReplyLanguage: "match", RemoteImages: "auto",
		BackgroundReceive: BackgroundReceiveUntilQuit, ShowTrayIcon: true, UnreadOnAppIcon: true, NotifyNewMail: true, NotifyPreview: true, ThreadView: true, BackgroundSync: BackgroundSyncInbox,
		ThreadCollapse: true, ThreadCollapseThreshold: DefaultThreadCollapse, AutoLabel: true, LabelDisplay: LabelDisplayBoth, JudgeThreshold: 0.8,
		MCPSend: MCPSendConfirm, MCPHTTPPort: DefaultMCPHTTPPort, SummaryMode: SummaryOff, Masking: true, MaskCategories: defaultMaskCategories(),
		SecurityWarnings: true, VerifiedBadge: true, SecurityAI: false, ProxyMode: ProxySystem,
		ModelCatalog: true, PluginRegistry: true, Gravatar: true, Favicons: true, BIMI: true, UpdateChecks: true}
}

var langRE = regexp.MustCompile(`^[A-Za-z]{2,3}(-[A-Za-z0-9]{2,8})*$`)

// validate says what is wrong with st; a masking rule in kept, stored
// before, may keep a built-in kind (mask.Check).
func (st Settings) validate(kept []mask.Rule) error {
	in := func(v string, ok ...string) bool {
		for _, o := range ok {
			if v == o {
				return true
			}
		}
		return false
	}
	switch {
	case !in(st.TrayIconAppearance, "", "light", "dark", "color"):
		return fmt.Errorf("invalid tray icon appearance %q", st.TrayIconAppearance)
	case !in(st.Theme, "system", "light", "dark"):
		return fmt.Errorf("invalid theme %q", st.Theme)
	case !in(st.Density, "standard", "comfortable"):
		return fmt.Errorf("invalid density %q", st.Density)
	case st.DarkTheme != "" && !slices.Contains(DarkThemes, st.DarkTheme):
		return fmt.Errorf("invalid dark theme %q", st.DarkTheme)
	case !in(st.RemoteImages, "", "auto", "trusted", "ask"):
		return fmt.Errorf("invalid remote images mode %q", st.RemoteImages)
	case !in(st.MCPSend, "", MCPSendOff, MCPSendConfirm, MCPSendDirect):
		return fmt.Errorf("invalid MCP send level %q", st.MCPSend)
	case !in(st.AIDelete, "", AIDeleteOff, AIDeleteConfirm, AIDeleteAllow):
		return fmt.Errorf("invalid AI delete level %q", st.AIDelete)
	case st.HoldDays != 0 && !slices.Contains(HoldDayChoices, st.HoldDays):
		return fmt.Errorf("invalid hold of %d days", st.HoldDays)
	case st.MCPHTTPPort != 0 && (st.MCPHTTPPort < MinMCPHTTPPort || st.MCPHTTPPort > 65535):
		return fmt.Errorf("the MCP port must be between %d and 65535", MinMCPHTTPPort)
	case !in(st.ComposeFormat, "", FormatHTML, FormatPlain):
		return fmt.Errorf("invalid compose format %q", st.ComposeFormat)
	case summaryRank(st.SummaryMode) < 0:
		return fmt.Errorf("invalid summary level %q", st.SummaryMode)
	case !in(st.ProxyMode, "", ProxySystem, ProxyCustom, ProxyOff):
		return fmt.Errorf("invalid proxy mode %q", st.ProxyMode)
	case len(st.ProxyBypass) > MaxProxyBypass:
		return fmt.Errorf("at most %d hosts can skip the proxy", MaxProxyBypass)
	case len(st.ProxyUser) > 255 || len(st.ProxyPassword) > 255: // SOCKS5's limit (RFC 1929)
		return errors.New("proxy username and password must be at most 255 bytes")
	}
	if st.ProxyMode == ProxyCustom {
		if _, err := ParseProxyURL(st.ProxyURL); err != nil {
			return fmt.Errorf("invalid custom proxy: %w", err)
		}
	}
	switch {
	case !in(st.ReplyLanguage, "match", "reading"):
		return fmt.Errorf("invalid reply language mode %q", st.ReplyLanguage)
	case !in(st.LabelDisplay, "", LabelDisplayBoth, LabelDisplayIcon, LabelDisplayText):
		return fmt.Errorf("invalid label display %q", st.LabelDisplay)
	case st.ImageRetentionDays < 0 || st.ImageRetentionDays > MaxImageRetentionDays:
		return fmt.Errorf("image retention must be between 0 and %d days", MaxImageRetentionDays)
	case st.SidebarOrder != "" && !validSidebarOrder(st.SidebarOrder):
		return fmt.Errorf("invalid sidebar order %q", st.SidebarOrder)
	case !in(st.ListRowOrder, "", ListRowSender, ListRowSubject):
		return fmt.Errorf("invalid list row order %q", st.ListRowOrder)
	case !in(st.BackgroundSync, "", BackgroundSyncInbox, BackgroundSyncAll):
		return fmt.Errorf("invalid background sync %q", st.BackgroundSync)
	case !in(st.BackgroundReceive, "", BackgroundReceiveStopOnClose, BackgroundReceiveUntilQuit, BackgroundReceiveAlways):
		return fmt.Errorf("invalid background receive %q", st.BackgroundReceive)
	case !in(st.ReaderWidth, "", ReaderWidthNormal, ReaderWidthWide, ReaderWidthFull):
		return fmt.Errorf("invalid reader width %q", st.ReaderWidth)
	case st.FontSize < 10 || st.FontSize > 32, st.BodyFontSize != 0 && (st.BodyFontSize < 10 || st.BodyFontSize > 32):
		return fmt.Errorf("font size must be between 10 and 32")
	case st.SidebarWidth != 0 && (st.SidebarWidth < 240 || st.SidebarWidth > 480):
		return fmt.Errorf("sidebar width must be between 240 and 480")
	case st.ListWidth != 0 && (st.ListWidth < 280 || st.ListWidth > 560):
		return fmt.Errorf("list width must be between 280 and 560")
	case !(st.JudgeThreshold >= MinJudgeThreshold && st.JudgeThreshold <= MaxJudgeThreshold):
		return fmt.Errorf("judge threshold must be between %g and %g", MinJudgeThreshold, MaxJudgeThreshold)
	case st.ThreadCollapseThreshold < MinThreadCollapse || st.ThreadCollapseThreshold > MaxThreadCollapse:
		return fmt.Errorf("thread collapse threshold must be between %d and %d", MinThreadCollapse, MaxThreadCollapse)
	}
	if name, ok := strings.CutPrefix(st.Translator, translatorPrefix); st.Translator != "" && (!ok || !skills.ValidName(name)) {
		return fmt.Errorf("invalid translator %q", st.Translator)
	}
	for name, c := range st.MaskCategories.All() {
		if !in(c.Action, "", MaskMask, MaskWarn, MaskBlock) {
			return fmt.Errorf("invalid masking action %q for %s", c.Action, name)
		}
	}
	if err := mask.Check(st.maskConfig(), kept...); err != nil {
		return err
	}
	if strings.Contains(st.JudgeService, "/") && !isPluginRef(st.JudgeService) {
		return fmt.Errorf("invalid judge service %q", st.JudgeService)
	}
	for _, r := range []string{st.DefaultModel, st.SmallModel} {
		if _, err := ai.ParseModelRef(r); r != "" && err != nil {
			return err
		}
		if strings.HasPrefix(r, translatorPrefix) && !isPluginRef(r) {
			return fmt.Errorf("invalid plugin model reference %q", r)
		}
	}
	for _, l := range append([]string{st.UILanguage, st.ReadingLanguage}, st.NoTranslate...) {
		if l != "" && !langRE.MatchString(l) {
			return fmt.Errorf("invalid language tag %q", l)
		}
	}
	return nil
}

// GetSettings returns the stored settings, defaults for anything unset. Fields
// a newer build added are ignored.
func (s *Service) GetSettings(ctx context.Context) (Settings, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return Settings{}, err
	}
	defer end()
	return s.loadSettings(ctx)
}

// loadSettings is the settings in effect: the stored ones, with the default
// model a gateway's file chooses over the user's own (DefaultModelBy).
func (s *Service) loadSettings(ctx context.Context) (Settings, error) {
	st, err := s.storedSettings(ctx)
	if err != nil {
		return st, err
	}
	ref, by, err := s.gatewayDefault(ctx)
	if err != nil {
		return Settings{}, err
	}
	if ref != "" {
		st.DefaultModel, st.DefaultModelBy = ref, by
	}
	return st, nil
}

// storedSettings is the settings as saved, the user's own default model in them.
func (s *Service) storedSettings(ctx context.Context) (Settings, error) {
	st := defaultSettings()
	value, found, err := s.settingsRow(ctx)
	if err != nil || !found {
		return st, err
	}
	raw := []byte(value)
	var stored struct {
		FontSize, SettingsVersion int
		LightBackground           *bool // version 4's switch; off kept every folder syncing
		KeepInBackground          *bool // version 5's switch; off quit as the window closed
		Summary                   *bool // version 7's switch; on summarized as mail opened
	} // the defaults must not stand in for the stored version
	if err := json.Unmarshal(raw, &stored); err != nil {
		return Settings{}, fmt.Errorf("stored settings: %w", err)
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		return Settings{}, fmt.Errorf("stored settings: %w", err)
	}
	if stored.SettingsVersion < 2 && stored.FontSize > 0 { // an absent size keeps the new default
		st.FontSize = min(stored.FontSize+1, 32)
	}
	if stored.SettingsVersion < 3 && st.BodyFontSize == 14 {
		st.BodyFontSize = 0
	}
	if stored.SettingsVersion < 4 {
		st.UILanguage, st.ReadingLanguage = scriptTag(st.UILanguage), scriptTag(st.ReadingLanguage)
		for i, l := range st.NoTranslate {
			st.NoTranslate[i] = scriptTag(l)
		}
	}
	if stored.SettingsVersion < 5 && stored.LightBackground != nil && !*stored.LightBackground {
		st.BackgroundSync = BackgroundSyncAll
	}
	if stored.SettingsVersion < 6 && stored.KeepInBackground != nil && !*stored.KeepInBackground {
		st.BackgroundReceive = BackgroundReceiveStopOnClose
	}
	if stored.SettingsVersion < 7 && st.Density == "compact" {
		st.Density = "standard"
	}
	if stored.SettingsVersion < 8 && stored.Summary != nil && *stored.Summary {
		st.SummaryMode = SummaryOpen
	}
	if st.SummaryMode == SummaryArrive && !SummaryOnArrival { // chosen while it was offered: the level short of background reading
		st.SummaryMode = SummaryOpen
	}
	st.JudgeThreshold = max(MinJudgeThreshold, min(MaxJudgeThreshold, st.JudgeThreshold)) // older builds allowed 0..1
	st.ThreadCollapseThreshold = max(MinThreadCollapse, min(MaxThreadCollapse, st.ThreadCollapseThreshold))
	st.SettingsVersion = settingsVersion
	return st, nil
}

// settingsReads keeps the rows loadSettings reads, the settings row and the
// gateway's default model, each with the count of the store's writes it was
// read at (store.DB.Writes): while the count stays, the row is as read, for
// one process owns the database (ownerlock). The loops that wake to look
// for work read the settings each time, and the store mostly sits still
// between them.
type settingsReads struct {
	mu      sync.Mutex
	row, gw bool   // read, at rowAt and gwAt
	rowAt   uint64 // the count of writes the row was read at
	gwAt    uint64
	value   string // the settings row's value; found: there is a row
	found   bool
	ref, by string // gatewayDefault's
}

// settingsRow is the settings row's value, found false for none.
func (s *Service) settingsRow(ctx context.Context) (value string, found bool, err error) {
	c := &s.settingsAt
	at := s.db.Writes()
	c.mu.Lock()
	if c.row && c.rowAt == at {
		value, found = c.value, c.found
		c.mu.Unlock()
		return value, found, nil
	}
	c.mu.Unlock()
	rows, err := s.db.Query(ctx, "SELECT value FROM settings WHERE key = 'app'")
	if err != nil {
		return "", false, err
	}
	if found = len(rows.Values) > 0; found {
		value = store.Str(rows.Values[0][0])
	}
	c.mu.Lock()
	if !c.row || at >= c.rowAt { // a read at an older count keeps a newer one
		c.row, c.rowAt, c.value, c.found = true, at, value, found
	}
	c.mu.Unlock()
	return value, found, nil
}

// SetSettings validates and stores st, then announces settings.changed.
func (s *Service) SetSettings(ctx context.Context, st Settings) (Settings, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return Settings{}, err
	}
	defer end()
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	stored, err := s.storedSettings(ctx)
	if err != nil {
		return Settings{}, err
	}
	gw, gwBy, err := s.gatewayDefault(ctx)
	if err != nil {
		return Settings{}, err
	}
	// A gateway's file chooses the default now, or chose it when st was read
	// (a snapshot saved after the gateway went): changed there, never saved
	// over the user's own.
	if gw != "" || st.DefaultModelBy != "" {
		st.DefaultModel = stored.DefaultModel
	}
	st.DefaultModelBy = ""
	if err := st.validate(stored.MaskRules); err != nil { // an old rule under a built-in kind must not stop saving the rest
		return Settings{}, err
	}
	if st.RecognitionModel && !stored.RecognitionModel {
		if !s.RecognitionModelInstalled() {
			return Settings{}, ErrRecognitionModelMissing
		}
		st.MaskCategories.Names.On = true // the names it finds are why it is on; off, names stay as they are
	}
	password := st.ProxyPassword
	st.ProxyPassword, st.ProxyPasswordSet = "", password != "" || st.ProxyPasswordSet && stored.ProxyPasswordSet
	st.SettingsVersion = settingsVersion // a client's 0 must not make the next load raise FontSize again
	settingStmt := func(st Settings) (sqlite.Statement, error) {
		b, err := json.Marshal(st)
		return sqlite.Statement{SQL: `INSERT INTO settings(key, value) VALUES ('app', ?)
			ON CONFLICT(key) DO UPDATE SET value = excluded.value`, Args: []any{string(b)}}, err
	}
	stmt, err := settingStmt(st)
	if err != nil {
		return Settings{}, err
	}
	stmts := []sqlite.Statement{stmt}
	arrive := st.SummaryMode == SummaryArrive && stored.SummaryMode != SummaryArrive
	if arrive { // what it is chosen with, by the settings saved: mail from before stays, and a change of service pauses it
		eff := st
		if gw != "" {
			eff.DefaultModel = gw
		}
		c, err := s.arrivalChoiceNow(ctx, eff)
		if err != nil {
			return Settings{}, err
		}
		stmts = append(stmts, c)
	}
	if e, ok := apiAudit(ctx, "SetSettings", 0); ok && (mcpSendRank(st.MCPSend) > mcpSendRank(stored.MCPSend) || aiDeleteRank(st.AIDelete) > aiDeleteRank(stored.AIDelete) || holdDays(st) < holdDays(stored) || arrive || st.MCPHTTP && !stored.MCPHTTP) {
		stmts = append(stmts, gateway.Audit(e, s.secrets.Redact))
	}
	if _, err := s.db.Transaction(ctx, stmts); err != nil {
		return Settings{}, err
	}
	undo := func(err error) error { // the row goes back
		if prev, merr := settingStmt(stored); merr != nil {
			err = errors.Join(err, merr)
		} else if _, rerr := s.db.Execute(ctx, prev.SQL, prev.Args...); rerr != nil {
			err = errors.Join(err, rerr)
		}
		return err
	}
	// the keychain after the row, which goes back if it fails, so the two never disagree
	if err := s.saveProxyPassword(password, st, stored); err != nil {
		return Settings{}, undo(err)
	}
	var prevPassword string
	if prev := s.proxy.Load(); prev != nil {
		prevPassword = prev.password
	}
	if password == "" && st.ProxyPasswordSet {
		password = prevPassword // kept as it is
	}
	s.setProxy(st, password)
	s.setNetSwitches(st)
	s.netSwitched(stored, st)
	if proxyChanged(st, stored, password, prevPassword) {
		s.redialAllWorkers()
	}
	s.maskingChanged(st)
	if (st.BackgroundSync == BackgroundSyncAll) != (stored.BackgroundSync == BackgroundSyncAll) {
		s.applyUIBackgroundSync(st)
	}
	if securityOn(st) && (!securityOn(stored) || st.SecurityAI && !stored.SecurityAI) {
		s.wakeSecurityScanner()
	}
	if arrive {
		s.wakeSummarizer()
	}
	s.bus.Publish(events.Event{Type: events.SettingsChanged})
	if gw != "" {
		st.DefaultModel, st.DefaultModelBy = gw, gwBy
	}
	return st, nil
}

// aiDeleteRank orders AI 删除邮件 by how much it lets AI delete.
func aiDeleteRank(level string) int {
	switch level {
	case AIDeleteOff:
		return 0
	case AIDeleteConfirm:
		return 1
	}
	return 2
}

func mcpSendRank(level string) int {
	switch level {
	case MCPSendOff:
		return 0
	case "", MCPSendConfirm:
		return 1
	case MCPSendDirect:
		return 2
	default:
		return -1
	}
}

// SystemLanguage is the operating system language tag passed in Options.
func (s *Service) SystemLanguage() string { return s.opts.SystemLanguage }

// ReadingLanguage is the language Wit reads and writes in: the setting,
// else the UI language, else the system language, else "en".
func (s *Service) ReadingLanguage(ctx context.Context) string { return s.readingLanguage(ctx) }

// readingLanguage is ReadingLanguage, else UILanguage, else the system language, else "en".
func (s *Service) readingLanguage(ctx context.Context) string {
	st, _ := s.loadSettings(ctx)
	for _, l := range []string{st.ReadingLanguage, st.UILanguage, s.opts.SystemLanguage, "en"} {
		if l != "" {
			return l
		}
	}
	return "en"
}

const maxTrustedSenders = 1000

// TrustImageSender trusts the address of from (a From header) to load
// remote images; from must parse as an address.
func (s *Service) TrustImageSender(ctx context.Context, from string) error {
	a, err := mail.ParseAddress(from)
	if err != nil {
		return fmt.Errorf("invalid sender address: %w", err)
	}
	addr := strings.ToLower(a.Address)
	return s.editSenders(ctx, trustedSenders, func(l []string) ([]string, error) {
		if slices.Contains(l, addr) {
			return l, nil
		}
		if len(l) >= maxTrustedSenders {
			return nil, fmt.Errorf("at most %d trusted senders", maxTrustedSenders)
		}
		return append(l, addr), nil
	})
}

// UntrustImageSender stops trusting addr.
func (s *Service) UntrustImageSender(ctx context.Context, addr string) error {
	addr = strings.ToLower(strings.TrimSpace(addr))
	return s.editSenders(ctx, trustedSenders, func(l []string) ([]string, error) {
		return slices.DeleteFunc(l, func(a string) bool { return a == addr }), nil
	})
}

// The lists kept beside Settings, a settings row each holding a JSON array:
// only their own methods change them, so a page's stale Settings cannot
// undo a trust, a block or a plugin switch.
const (
	trustedSenders = "senders.trusted"
	blockedSenders = "senders.blocked"
	builtinsOff    = "builtins.disabled"
	skillsOff      = "skills.disabled"
)

// readList is the list stored under key; nil if none is.
func (s *Service) readList(ctx context.Context, key string) ([]string, error) {
	rows, err := s.db.Query(ctx, "SELECT value FROM settings WHERE key = ?", key)
	if err != nil || len(rows.Values) == 0 {
		return nil, err
	}
	var l []string
	return l, json.Unmarshal([]byte(store.Str(rows.Values[0][0])), &l)
}

func (s *Service) writeList(ctx context.Context, key string, l []string) error {
	stmt, err := listWrite(key, l)
	if err != nil {
		return err
	}
	return s.exec(ctx, stmt)
}

func listWrite(key string, list []string) (sqlite.Statement, error) {
	data, err := json.Marshal(list)
	return sqlite.Statement{SQL: `INSERT INTO settings(key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, Args: []any{key, string(data)}}, err
}

// TrustedImageSenders are the lower-cased From addresses whose remote
// images load at once (始终信任此发件人).
func (s *Service) TrustedImageSenders(ctx context.Context) ([]string, error) {
	return s.list(ctx, trustedSenders)
}

// BlockedSenders are the addresses the user blocked, keyed as gomail.AddrKey.
func (s *Service) BlockedSenders(ctx context.Context) ([]string, error) {
	return s.list(ctx, blockedSenders)
}

func (s *Service) list(ctx context.Context, key string) ([]string, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return nil, err
	}
	defer end()
	return s.readList(ctx, key)
}

// editSenders changes the sender list under key, under settingsMu, then
// announces settings.changed.
func (s *Service) editSenders(ctx context.Context, key string, edit func([]string) ([]string, error)) error {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return err
	}
	defer end()
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	l, err := s.readList(ctx, key)
	if err != nil {
		return err
	}
	if l, err = edit(l); err != nil {
		return err
	}
	stmt, err := listWrite(key, l)
	if err != nil {
		return err
	}
	stmts := []sqlite.Statement{stmt}
	if key == blockedSenders {
		stmts = append(stmts, sqlite.Statement{SQL: `UPDATE rule_action_results SET prior = json_set(prior, '$.had', json('true'))
			WHERE kind = ? AND state = ? AND json_extract(prior, '$.from_addr') NOT IN (SELECT value FROM json_each(?))`,
			Args: []any{ActionBlock, RuleActionDone, stmt.Args[1]}})
	}
	if _, err := s.db.Transaction(ctx, stmts); err != nil {
		return err
	}
	s.bus.Publish(events.Event{Type: events.SettingsChanged})
	return nil
}

const maxBlockedSenders = 1000

// BlockSender blocks the address of from (a From header), keyed as
// gomail.AddrKey so arrivals and the reader match it the same way.
func (s *Service) BlockSender(ctx context.Context, from string) error {
	addr := gomail.AddrKey(from)
	return s.editSenders(ctx, blockedSenders, func(list []string) ([]string, error) {
		return addBlockedSender(list, addr)
	})
}

func addBlockedSender(list []string, addr string) ([]string, error) {
	if addr == "" || !strings.Contains(addr, "@") {
		return nil, fmt.Errorf("invalid sender address: %q", addr)
	}
	if slices.Contains(list, addr) {
		return list, nil
	}
	if len(list) >= maxBlockedSenders {
		return nil, fmt.Errorf("at most %d blocked senders", maxBlockedSenders)
	}
	return append(list, addr), nil
}

// UnblockSender removes addr from the blocked senders list.
func (s *Service) UnblockSender(ctx context.Context, addr string) error {
	addr = gomail.AddrKey(addr)
	return s.editSenders(ctx, blockedSenders, func(l []string) ([]string, error) {
		return slices.DeleteFunc(l, func(a string) bool { return a == addr }), nil
	})
}

// inJunk is whether folder f is junk, detected or given by the user, even
// where another folder holds the role.
const inJunk = "'junk' IN (f.role, f.role_override)"

// msgInJunk is whether message alias m shows in a junk folder, even if it
// also shows in the inbox (a Gmail label): ImagesAllowed, SenderAvatar,
// Message.InJunk and unsubscribing agree.
const msgInJunk = "EXISTS (SELECT 1 FROM message_locations l JOIN folders f ON f.id = l.folder_id WHERE l.message_id = m.id AND l.shown AND " + inJunk + ")"

// ImagesAllowed is whether message's remote images load without asking, by
// the RemoteImages setting: never in a junk folder (From is unauthenticated);
// "auto" otherwise; "trusted" for the trusted From addresses; "ask" never.
func (s *Service) ImagesAllowed(ctx context.Context, message int64) (bool, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return false, err
	}
	defer end()
	message, err = s.resolveID(ctx, message)
	if err != nil {
		return false, err
	}
	rows, err := s.db.Query(ctx, "SELECT m.from_addr, "+msgInJunk+" FROM messages m WHERE m.id = ? AND "+shownFolder+" IS NOT NULL", message)
	if err != nil || len(rows.Values) == 0 || store.Int(rows.Values[0][1]) != 0 {
		return false, err
	}
	st, err := s.loadSettings(ctx)
	if err != nil {
		return false, err
	}
	switch st.RemoteImages {
	case "", "auto":
		return true, nil
	case "trusted":
		a, err := mail.ParseAddress(store.Str(rows.Values[0][0]))
		if err != nil {
			return false, nil
		}
		trusted, err := s.readList(ctx, trustedSenders)
		return slices.Contains(trusted, strings.ToLower(a.Address)), err
	}
	return false, nil
}

func validSidebarOrder(s string) bool {
	_, ok := parseSidebarOrder(s)
	return ok
}
