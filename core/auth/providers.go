// Package auth holds the provider table and account auto-detection.
package auth

import (
	"strings"

	"github.com/godwit-email/godwit/backend/conn"
)

type Server struct {
	Host     string
	Port     int
	Security conn.Security
}

// OAuthConfig describes a provider's OAuth 2.0 endpoints (flow lives elsewhere).
type OAuthConfig struct {
	ClientID, AuthURL, TokenURL string
	ClientSecret                string // a user's own client only (Google's desktop clients need one); never log it
	Scopes                      []string
	RedirectHost, RedirectPath  string            // "" = "localhost", "/callback"
	RedirectPort                int               // 0 = any free port; a client registered with one fixed port needs it
	AuthParams, TokenParams     map[string]string // extra authorize / token & refresh parameters
	DynamicClient               bool              // callback carries client_id; use it afterwards
	NoPrompt                    bool              // omit prompt=select_account
	Nonce                       bool              // send a random nonce on authorize
	RequireScope                string            // non-empty: token response scope must include it
	DeviceURL                   string            // non-empty: device-code flow
	Public                      *PublicClient     // with no ClientID: another app's verified client, offered beside the user's own
	// GraphSend non-empty: the Microsoft Graph scope that sends mail, also in Scopes;
	// a mailbox whose SMTP AUTH is disabled sends through Graph with a token for it.
	GraphSend string
	// GraphRead non-empty: the Microsoft Graph scope that reads and writes mail, also in Scopes;
	// a Graph receiving account syncs with a token for it.
	GraphRead string
}

// PublicClient is a desktop client another app registered and the provider
// verified, whose ID and secret that app publishes; signing in with it, the
// consent page names that app, not Godwit.
type PublicClient struct{ ID, Secret string }

// Protocols of a provider's entries and of an account's server slots.
const (
	IMAP = "imap"
	SMTP = "smtp"
	JMAP = "jmap"
	POP3 = "pop3"
	// EWS is both slots of an on-premises Exchange account (Exchange Web
	// Services); no provider has an entry for it.
	EWS = "ews"
	// Graph is both slots of a Microsoft Graph account, or the sending slot of
	// an account whose SMTP AUTH is disabled (OAuthConfig.GraphSend).
	Graph = "graph"
	// GmailAPI is both slots of a Gmail account using the Gmail REST API.
	GmailAPI = "gmailapi"
)

// Entry is one way to a provider's mail: a protocol, its server and the
// sign-in it takes.
type Entry struct {
	Protocol string
	Server
	Login string // app_password | authorization_code | client_password | password | oauth | api_token
}

// Provider is a known mail service. Entries lists its protocols in order of
// preference, one each; HelpURL is about the sign-in of its IMAP and SMTP.
type Provider struct {
	ID, Name string
	Domains  []string
	Entries  []Entry
	HelpURL  string
	Username string // when the servers want something other than the address
	OAuth    *OAuthConfig
}

// Entry returns p's entry for protocol, the zero Entry if it has none.
func (p Provider) Entry(protocol string) Entry {
	for _, e := range p.Entries {
		if e.Protocol == protocol {
			return e
		}
	}
	return Entry{}
}

// IMAPSMTP is the IMAP and SMTP entries of a provider, both signing in with login.
func IMAPSMTP(imap, smtp Server, login string) []Entry {
	return []Entry{{IMAP, imap, login}, {SMTP, smtp, login}}
}

// GraphMailSend and GraphMailReadWrite are Microsoft Graph's delegated
// permissions to send mail and to read and write mail as the user.
const (
	GraphMailSend      = "https://graph.microsoft.com/Mail.Send"
	GraphMailReadWrite = "https://graph.microsoft.com/Mail.ReadWrite"
)

const outlookScopes = "openid email offline_access https://outlook.office.com/IMAP.AccessAsUser.All https://outlook.office.com/SMTP.Send"

// MicrosoftClientID is Godwit's public client in Microsoft Entra (no secret;
// PKCE with a loopback redirect). It is read when the outlook provider is built.
var MicrosoftClientID = "13d71f3b-e47d-4cf4-a28d-25f01bae45d4"

const neteaseHelp = "https://help.mail.163.com/" // the 163 FAQ article URL answers 400; homepage instead

func tls(h string) Server   { return Server{h, 993, conn.TLS} }
func smtps(h string) Server { return Server{h, 465, conn.TLS} }

func table() []Provider {
	return []Provider{
		{ID: "gmail", Name: "Gmail", Domains: []string{"gmail.com", "googlemail.com"},
			Entries: IMAPSMTP(tls("imap.gmail.com"), smtps("smtp.gmail.com"), "app_password"),
			HelpURL: "https://support.google.com/accounts/answer/185833",
			// No client of Godwit's (mail.google.com is a restricted scope): the user's own
			// client signs in, for those who cannot or will not use app passwords.
			OAuth: &OAuthConfig{
				AuthURL:  "https://accounts.google.com/o/oauth2/v2/auth",
				TokenURL: "https://oauth2.googleapis.com/token",
				Scopes:   []string{"openid", "email", "https://mail.google.com/"},
				// offline: a refresh token; consent: one again on every sign-in, not only the first
				AuthParams: map[string]string{"access_type": "offline", "prompt": "select_account consent"},
				// Mozilla's for Thunderbird (comm-central's OAuth2Providers.sys.mjs), verified for mail.google.com.
				Public: &PublicClient{ID: "406964657835-aq8lmia8j95dhl1a2bvharmfk3t1hgqj.apps.googleusercontent.com", Secret: "kSmqreRr0qwBWJgbf5Y-PjSU"},
			}},
		{ID: "outlook", Name: "Outlook", Domains: []string{"outlook.com", "hotmail.com", "live.com", "live.cn", "msn.com", "hotmail.co.uk", "outlook.jp"},
			Entries: append(IMAPSMTP(tls("outlook.office365.com"), Server{"smtp-mail.outlook.com", 587, conn.StartTLS}, "oauth"),
				Entry{Graph, Server{"graph.microsoft.com", 443, conn.TLS}, "oauth"}),
			// Keep personal accounts on consumers: common rejects them for this unverified client.
			// Work and school accounts use organizations and may require admin consent.
			OAuth: &OAuthConfig{
				ClientID: MicrosoftClientID,
				AuthURL:  "https://login.microsoftonline.com/consumers/oauth2/v2.0/authorize",
				TokenURL: "https://login.microsoftonline.com/consumers/oauth2/v2.0/token",
				// Graph's Mail.Send and Mail.ReadWrite are consented with the rest; the code
				// is redeemed for outlook.office.com alone (one resource per token), and a
				// Graph token comes from the refresh token when needed (GraphSend, GraphRead).
				Scopes:      append(strings.Fields(outlookScopes), GraphMailSend, GraphMailReadWrite),
				TokenParams: map[string]string{"scope": outlookScopes},
				GraphSend:   GraphMailSend,
				GraphRead:   GraphMailReadWrite,
			}},
		{ID: "microsoft365", Name: "Microsoft 365",
			Entries: []Entry{{Graph, Server{"graph.microsoft.com", 443, conn.TLS}, "oauth"}},
			OAuth: &OAuthConfig{
				ClientID:  MicrosoftClientID,
				AuthURL:   "https://login.microsoftonline.com/organizations/oauth2/v2.0/authorize",
				TokenURL:  "https://login.microsoftonline.com/organizations/oauth2/v2.0/token",
				Scopes:    []string{"openid", "email", "offline_access", GraphMailReadWrite, GraphMailSend},
				GraphSend: GraphMailSend,
				GraphRead: GraphMailReadWrite,
			}},
		{ID: "netease163", Name: "163 Mail", Domains: []string{"163.com"},
			Entries: IMAPSMTP(tls("imap.163.com"), smtps("smtp.163.com"), "authorization_code"), HelpURL: neteaseHelp},
		{ID: "netease126", Name: "126 Mail", Domains: []string{"126.com", "yeah.net"},
			Entries: IMAPSMTP(tls("imap.126.com"), smtps("smtp.126.com"), "authorization_code"), HelpURL: neteaseHelp},
		{ID: "qq", Name: "QQ Mail", Domains: []string{"qq.com", "foxmail.com", "vip.qq.com"},
			Entries: IMAPSMTP(tls("imap.qq.com"), smtps("smtp.qq.com"), "authorization_code"),
			HelpURL: "https://service.mail.qq.com/detail/0/75"},
		{ID: "exmail", Name: "Tencent Exmail",
			Entries: IMAPSMTP(tls("imap.exmail.qq.com"), smtps("smtp.exmail.qq.com"), "client_password"),
			HelpURL: "https://open.work.weixin.qq.com/help2/pc/19886"},
		// Feishu, Lark and DingTalk Mail are on company domains, found by MX.
		// Feishu's servers and its 专用密码 are from its help article; an admin
		// enables third-party clients first.
		{ID: "feishu", Name: "Feishu Mail",
			Entries: IMAPSMTP(tls("imap.feishu.cn"), smtps("smtp.feishu.cn"), "app_password"),
			HelpURL: "https://www.feishu.cn/hc/zh-CN/articles/902478147400"},
		// Lark is Feishu outside China: the same product on its own servers and
		// tenants, so a Lark mailbox is not on imap.feishu.cn.
		{ID: "lark", Name: "Lark Mail",
			Entries: IMAPSMTP(tls("imap.larksuite.com"), smtps("smtp.larksuite.com"), "app_password"),
			HelpURL: "https://www.larksuite.com/hc/en-US/articles/378111206512-log-in-to-lark-mail-through-a-third-party-email-client"},
		// DingTalk Mail runs on Alibaba Mail; its client hosts are the em.dingtalk.com
		// names its certificate carries (no official page lists them). A client
		// takes the password, or the 三方客户端安全密码 when one is set; the help
		// is Alibaba Mail's.
		{ID: "dingtalk", Name: "DingTalk Mail",
			Entries: IMAPSMTP(tls("imap.em.dingtalk.com"), smtps("smtp.em.dingtalk.com"), "client_password"),
			HelpURL: "https://help.aliyun.com/zh/document_detail/36576.html"}, // Alibaba Mail's client settings and 安全密码
		{ID: "icloud", Name: "iCloud Mail", Domains: []string{"icloud.com", "me.com", "mac.com"},
			Entries: IMAPSMTP(tls("imap.mail.me.com"), Server{"smtp.mail.me.com", 587, conn.StartTLS}, "app_password"),
			HelpURL: "https://support.apple.com/102654"},
		{ID: "yahoo", Name: "Yahoo Mail", Domains: []string{"yahoo.com", "ymail.com", "rocketmail.com"},
			Entries: IMAPSMTP(tls("imap.mail.yahoo.com"), smtps("smtp.mail.yahoo.com"), "app_password"),
			HelpURL: "https://help.yahoo.com/kb/SLN4075.html"},
		{ID: "aol", Name: "AOL Mail", Domains: []string{"aol.com", "aim.com"},
			Entries: IMAPSMTP(tls("imap.aol.com"), smtps("smtp.aol.com"), "app_password"),
			HelpURL: "https://help.aol.com/articles/how-do-i-use-other-email-applications-to-send-and-receive-my-aol-mail"},
		// JMAP signs in with an API token, IMAP and SMTP with an app password.
		{ID: "fastmail", Name: "Fastmail", Domains: []string{"fastmail.com", "fastmail.fm"},
			Entries: append([]Entry{{JMAP, Server{"api.fastmail.com", 443, conn.TLS}, "api_token"}},
				IMAPSMTP(tls("imap.fastmail.com"), smtps("smtp.fastmail.com"), "app_password")...),
			HelpURL: "https://www.fastmail.help/hc/en-us/articles/360058752854"},
	}
}

// ListProviders returns the known providers in display order (no "other").
func ListProviders() []Provider { return table() }

func ByID(id string) (Provider, bool) {
	for _, p := range table() {
		if p.ID == id {
			return p, true
		}
	}
	return Provider{}, false
}

// GoogleCardDAVOAuth returns the OAuth 2.0 configuration for Google's standard
// CardDAV endpoint (kept out of ListProviders, which lists mail providers only).
func GoogleCardDAVOAuth() OAuthConfig {
	p, _ := ByID("gmail")
	var pub *PublicClient
	if p.OAuth != nil && p.OAuth.Public != nil {
		cp := *p.OAuth.Public
		pub = &cp
	}
	return OAuthConfig{
		AuthURL:    "https://accounts.google.com/o/oauth2/v2/auth",
		TokenURL:   "https://oauth2.googleapis.com/token",
		Scopes:     []string{"openid", "email", "https://www.googleapis.com/auth/carddav"},
		AuthParams: map[string]string{"access_type": "offline", "prompt": "select_account consent"},
		Public:     pub,
	}
}
