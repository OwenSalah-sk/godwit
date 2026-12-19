package main

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/godwit-email/godwit/app"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/internal/syslang"
	"github.com/godwit-email/godwit/rpc"
	"github.com/godwit-email/godwit/rpcbind"
	"github.com/godwit-email/godwit/uiclient"
)

type recordingSink struct {
	mu              sync.Mutex
	supported       bool
	bannerSupported bool
	trayVisible     bool
	visibility      []bool
	unread          []int
	codesHistory    [][]core.SignInCode
	banners         []*core.SignInCode
	actions         trayActions
	quitStop        bool
	notes           []app.Notification
}

func (s *recordingSink) SetTrayAppearance(string) {}

func (s *recordingSink) SetTrayQuitStop(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.quitStop = on
}

func (s *recordingSink) QuitStop() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.quitStop
}

func (s *recordingSink) NotificationsSupported() bool { return s.supported }
func (s *recordingSink) SignInCodeBannerSupported() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bannerSupported && s.trayVisible
}

func (s *recordingSink) BindTray(act trayActions) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.actions = act
}

func (s *recordingSink) SetTrayVisible(visible bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.trayVisible = visible
	s.visibility = append(s.visibility, visible)
}

func (s *recordingSink) SetTrayUnread(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.unread = append(s.unread, n)
}

func (s *recordingSink) SetSignInCodes(codes []core.SignInCode) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.codesHistory = append(s.codesHistory, slices.Clone(codes))
}

func (s *recordingSink) ShowSignInCode(code *core.SignInCode) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if code == nil {
		s.banners = append(s.banners, nil)
		return
	}
	cp := *code
	s.banners = append(s.banners, &cp)
}

func (s *recordingSink) SetThemeSource(string)      {}
func (s *recordingSink) SetLanguage(string, string) {}

func (s *recordingSink) Notify(n app.Notification) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.notes = append(s.notes, n)
	return nil
}

func (s *recordingSink) Notes() []app.Notification {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.notes)
}

func (s *recordingSink) Visibility() []bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.visibility)
}

func (s *recordingSink) Unread() []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.unread)
}

func (s *recordingSink) LastUnread() (int, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.unread) == 0 {
		return 0, false
	}
	return s.unread[len(s.unread)-1], true
}

func (s *recordingSink) Actions() trayActions {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.actions
}

func (s *recordingSink) LastCodes() ([]core.SignInCode, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.codesHistory) == 0 {
		return nil, false
	}
	return slices.Clone(s.codesHistory[len(s.codesHistory)-1]), true
}

func (s *recordingSink) Banners() []*core.SignInCode {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*core.SignInCode, len(s.banners))
	for i, b := range s.banners {
		if b != nil {
			cp := *b
			out[i] = &cp
		}
	}
	return out
}

type stepTimer struct {
	at      time.Time
	fn      func()
	stopped bool
}

type stepClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*stepTimer
}

func newStepClock(now time.Time) *stepClock {
	return &stepClock{now: now}
}

func (c *stepClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *stepClock) AfterFunc(d time.Duration, fn func()) func() bool {
	c.mu.Lock()
	t := &stepTimer{at: c.now.Add(d), fn: fn}
	c.timers = append(c.timers, t)
	c.mu.Unlock()
	return func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		if t.stopped {
			return false
		}
		t.stopped = true
		return true
	}
}

// armed reports whether Advance(d) would fire a timer.
func (c *stepClock) armed(d time.Duration) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, t := range c.timers {
		if !t.stopped && !t.at.After(c.now.Add(d)) {
			return true
		}
	}
	return false
}

func (c *stepClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	var due []func()
	for _, t := range c.timers {
		if !t.stopped && !t.at.After(c.now) {
			t.stopped = true
			due = append(due, t.fn)
		}
	}
	c.mu.Unlock()
	for _, fn := range due {
		go fn()
	}
}

func withHeadlessDesktop(t *testing.T, fn func() *headlessDesktop) {
	t.Helper()
	prev := chooseHeadlessDesktop
	chooseHeadlessDesktop = fn
	t.Cleanup(func() { chooseHeadlessDesktop = prev })
}

func addTestAccount(t *testing.T, env *coretest.Env, c *rpc.Client) (acc core.Account, deliver func(raw string)) {
	t.Helper()
	ref := env.AddAccount(t, "alice@example.com")
	im := env.IMAP(ref.ID)
	if err := im.User.Create("Junk", nil); err != nil {
		t.Fatalf("create Junk: %v", err)
	}
	ih, ip, sh, sp := env.Endpoints(ref.ID)
	ctx := context.Background()
	in := core.AccountInput{
		Name:      "test",
		Email:     "alice@example.com",
		Username:  "alice",
		Password:  "secret",
		Receiving: core.Server{Host: ih, Port: ip, Security: core.SecurityNone},
		Sending:   core.Server{Host: sh, Port: sp, Security: core.SecurityNone},
		IsDefault: true,
	}
	if err := c.Call(ctx, "AddAccount", &acc, in); err != nil {
		t.Fatalf("AddAccount: %v", err)
	}
	if err := c.Call(ctx, "SyncNow", nil, acc.ID); err != nil {
		t.Fatalf("initial SyncNow: %v", err)
	}
	return acc, func(raw string) {
		t.Helper()
		if _, err := im.User.Append("INBOX", bytes.NewReader([]byte(raw)), &imap.AppendOptions{}); err != nil {
			t.Fatalf("append INBOX: %v", err)
		}
		if err := c.Call(ctx, "SyncNow", nil, acc.ID); err != nil {
			t.Fatalf("SyncNow: %v", err)
		}
	}
}

func TestHeadlessGraphicalNotifies(t *testing.T) {
	env := coretest.New(t, coretest.WithoutAutoSync())
	sink := &recordingSink{supported: true}
	withHeadlessDesktop(t, func() *headlessDesktop {
		return &headlessDesktop{
			newPlatform: func(string, *core.Service) headlessPlatform { return sink },
			run: func(ctx context.Context, ready func(stop func())) (bool, error) {
				loopCtx, stop := context.WithCancel(ctx)
				defer stop()
				ready(stop)
				<-loopCtx.Done()
				return true, nil
			},
		}
	})

	dir := shortDir(t)
	c, stderr, stop := startHeadless(t, dir)
	_, deliver := addTestAccount(t, env, c)
	deliver("From: Sender <sender@example.com>\r\nTo: alice@example.com\r\nSubject: Lunch\r\nMessage-ID: <m1@example.com>\r\n\r\nSee you at noon.\r\n")

	deadline := time.Now().Add(10 * time.Second)
	for len(sink.Notes()) == 0 {
		if time.Now().After(deadline) {
			t.Fatalf("no notification arrived; stderr %q", stderr.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	got := sink.Notes()
	if len(got) != 1 {
		t.Fatalf("got %d notifications: %+v", len(got), got)
	}
	n := got[0]
	if n.Title != "Sender" || n.Subtitle != "Lunch" || !strings.Contains(n.Body, "See you at noon.") || n.Sender != "Sender <sender@example.com>" || !strings.HasPrefix(n.ID, "message:") {
		t.Fatalf("unexpected notification: %+v", n)
	}
	if code := stop(); code != 0 {
		t.Fatalf("exit code %d; stderr %q", code, stderr.String())
	}
}

type fakeTranslator struct{}

func (fakeTranslator) Version() string              { return "test-1" }
func (fakeTranslator) InstalledLanguages() []string { return []string{"en", "zh-Hans"} }
func (fakeTranslator) Translate(_ context.Context, texts []string, _, _ string) ([]string, string, error) {
	return texts, "en", nil
}

func TestHeadlessGraphicalEngineOptions(t *testing.T) {
	env := coretest.New(t, coretest.WithoutAutoSync())
	llm := env.LLMService(t, "local", "openai")
	envModels, err := env.Svc.ListModelServices(context.Background())
	if err != nil || len(envModels) == 0 {
		t.Fatalf("ListModelServices: %v, %v", envModels, err)
	}
	llmURL := envModels[0].BaseURL

	var pdfCalls atomic.Int32
	var openedURL atomic.Pointer[string]
	sink := &recordingSink{supported: true}
	withHeadlessDesktop(t, func() *headlessDesktop {
		return &headlessDesktop{
			translator: func() core.SystemTranslator { return fakeTranslator{} },
			openURL: func(u string) error {
				openedURL.Store(&u)
				return nil
			},
			printPDF: func(_ context.Context, html string) ([]byte, error) {
				if !strings.Contains(html, "Invoice #42") {
					t.Errorf("unexpected PDF HTML: %q", html)
				}
				pdfCalls.Add(1)
				return []byte("%PDF-1.4\nfake\n"), nil
			},
			newPlatform: func(string, *core.Service) headlessPlatform { return sink },
			run: func(ctx context.Context, ready func(stop func())) (bool, error) {
				loopCtx, stop := context.WithCancel(ctx)
				defer stop()
				ready(stop)
				<-loopCtx.Done()
				return true, nil
			},
		}
	})

	dir := shortDir(t)
	c, stderr, stop := startHeadless(t, dir)
	ctx := context.Background()
	// Auto-labeling off before any mail arrives: else the labeler, woken by a
	// sync, may judge the invoice once step 5 sets a model, taking the Wit
	// run's scripted turn (no approval follows).
	var st core.Settings
	if err := c.Call(ctx, "GetSettings", &st); err != nil {
		t.Fatalf("GetSettings: %v", err)
	}
	st.AutoLabel = false
	if err := c.Call(ctx, "SetSettings", &st, st); err != nil {
		t.Fatalf("SetSettings: %v", err)
	}

	// 1. SystemLanguage matches syslang.Detect().
	var gotLang string
	if err := c.Call(ctx, "SystemLanguage", &gotLang); err != nil {
		t.Fatalf("SystemLanguage: %v", err)
	}
	if want := syslang.Detect(); gotLang != want || gotLang == "" {
		t.Fatalf("SystemLanguage = %q, want %q", gotLang, want)
	}

	// 2. SystemTranslator exposes the built-in system-translation plugin.
	var plugins []core.PluginInfo
	if err := c.Call(ctx, "ListPlugins", &plugins); err != nil {
		t.Fatalf("ListPlugins: %v", err)
	}
	if !slices.ContainsFunc(plugins, func(p core.PluginInfo) bool { return p.Name == "system-translation" }) {
		t.Fatalf("system-translation missing from plugins: %+v", plugins)
	}

	// 3. PrintPDF exports rule PDFs via the provided PrintPDF function.
	acc, deliver := addTestAccount(t, env, c)
	deliver("From: billing@example.com\r\nTo: alice@example.com\r\nSubject: Invoice #42\r\nMessage-ID: <inv42@example.com>\r\n\r\nInvoice #42 body.\r\n")
	pdfDir := t.TempDir()
	var ruleID int64
	err = c.Call(ctx, "SaveRule", &ruleID, core.Rule{
		Enabled: true,
		Doc: core.RuleDoc{
			Version: core.RuleVersion,
			Name:    "Export invoices",
			Trigger: core.TriggerReceive,
			Match:   core.MatchAll,
			Actions: []core.RuleAction{{Kind: core.ActionPDF, Dir: pdfDir, Naming: "{date} {subject}"}},
		},
	})
	if err != nil {
		t.Fatalf("SaveRule: %v", err)
	}
	var ran int
	if err := c.Call(ctx, "RunRuleOnExisting", &ran, ruleID); err != nil || ran != 1 {
		t.Fatalf("RunRuleOnExisting = %d, %v", ran, err)
	}
	var hits []core.RuleHit
	if err := c.Call(ctx, "RuleHits", &hits, ruleID); err != nil || len(hits) != 1 || len(hits[0].Actions) != 1 {
		t.Fatalf("RuleHits = %+v, %v", hits, err)
	}
	act := hits[0].Actions[0]
	if act.State != core.RuleActionDone || len(act.Paths) != 1 || pdfCalls.Load() != 1 {
		t.Fatalf("PDF rule action = %+v, pdfCalls = %d", act, pdfCalls.Load())
	}
	if data, err := os.ReadFile(act.Paths[0]); err != nil || string(data) != "%PDF-1.4\nfake\n" {
		t.Fatalf("written PDF = %q, %v", data, err)
	}

	// 4. RequestMCPSend under 每次确认 (default) with no interface connected
	// waits for the user behind a notification that names no mail content.
	var draft core.Draft
	if err := c.Call(ctx, "NewDraft", &draft, acc.ID, "new", int64(0)); err != nil {
		t.Fatalf("NewDraft: %v", err)
	}
	draft.To = []string{"bob@example.com"}
	draft.Subject = "Quarterly plan"
	draft.HTML = "<p>the plan body</p>"
	if err := c.Call(ctx, "SaveDraft", &draft, draft); err != nil {
		t.Fatalf("SaveDraft: %v", err)
	}
	var sent bool
	if err := c.Call(ctx, "RequestMCPSend", &sent, draft.ID, draft.Revision); err != nil || sent {
		t.Fatalf("RequestMCPSend = (%v, %v), want waiting", sent, err)
	}
	var pending []core.MCPSend
	if err := c.Call(ctx, "PendingMCPSends", &pending); err != nil || len(pending) != 1 {
		t.Fatalf("PendingMCPSends = %+v, %v", pending, err)
	}
	notes := slices.DeleteFunc(sink.Notes(), func(n app.Notification) bool { return !strings.HasPrefix(n.ID, "mcp_send:") })
	if len(notes) != 1 || notes[0].ID != "mcp_send:"+strconv.FormatInt(pending[0].ID, 10) || notes[0].Body == "" ||
		strings.Contains(notes[0].Body+notes[0].Title+notes[0].Subtitle, "plan") {
		t.Fatalf("notifications %+v", notes)
	}

	// 5. OpenURL opens approved Wit links; a Wit run waits on approvals, so it
	// needs an interface connected.
	uic, err := rpc.Dial(dir, rpc.RoleUI, "ui-test", rpcbind.NewCodec())
	if err != nil {
		t.Fatalf("Dial RoleUI: %v", err)
	}
	defer uic.Close()
	var ms core.ModelService
	err = c.Call(ctx, "AddModelService", &ms, core.ModelServiceInput{
		Name: "local", Kind: "openai", BaseURL: llmURL, APIKey: "test-key", Models: []string{"m1"},
	})
	if err != nil {
		t.Fatalf("AddModelService: %v", err)
	}
	if err := c.Call(ctx, "GetSettings", &st); err != nil {
		t.Fatalf("GetSettings: %v", err)
	}
	st.DefaultModel = "local/m1"
	if err := c.Call(ctx, "SetSettings", nil, st); err != nil {
		t.Fatalf("SetSettings: %v", err)
	}
	llm.Script(
		coretest.Turn{Calls: []coretest.Call{{Name: "open_link_in_browser", Args: `{"url":"https://example.com/hello"}`}}},
		coretest.Turn{Text: []string{"opened"}},
	)
	var conv core.Conversation
	if err := c.Call(ctx, "NewConversation", &conv, "ask", int64(0)); err != nil {
		t.Fatalf("NewConversation: %v", err)
	}
	stream, cancelStream, err := c.Stream(ctx, "Ask", conv.ID, "open example.com")
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}
	var rawEvents []string
	for ev := range stream {
		rawEvents = append(rawEvents, string(ev))
	}
	if err := c.StreamErr(stream); err != nil {
		t.Fatalf("Ask stream err: %v", err)
	}
	cancelStream()
	var approvals []core.Approval
	if err := c.Call(ctx, "ListApprovals", &approvals, conv.ID); err != nil || len(approvals) != 1 {
		t.Fatalf("ListApprovals = %+v, %v; events = %v; model requests = %d", approvals, err, rawEvents, llm.Requests())
	}
	if err := c.Call(ctx, "ResolveApproval", nil, approvals[0].ID, true); err != nil {
		t.Fatalf("ResolveApproval: %v", err)
	}
	if got := openedURL.Load(); got == nil || *got != "https://example.com/hello" {
		t.Fatalf("OpenURL got %v", got)
	}

	if code := stop(); code != 0 {
		t.Fatalf("exit code %d; stderr %q", code, stderr.String())
	}
}

func TestHeadlessWithoutGraphicalSession(t *testing.T) {
	t.Setenv("DISPLAY", "")
	t.Setenv("WAYLAND_DISPLAY", "")
	t.Setenv("GODWIT_HEADLESS_DESKTOP", "0")

	env := coretest.New(t, coretest.WithoutAutoSync())
	dir := shortDir(t)
	c, stderr, stop := startHeadless(t, dir)
	ctx := context.Background()

	var gotLang string
	if err := c.Call(ctx, "SystemLanguage", &gotLang); err != nil || gotLang != syslang.Detect() {
		t.Fatalf("SystemLanguage = %q, %v; want %q", gotLang, err, syslang.Detect())
	}

	var plugins []core.PluginInfo
	if err := c.Call(ctx, "ListPlugins", &plugins); err != nil {
		t.Fatalf("ListPlugins: %v", err)
	}
	if slices.ContainsFunc(plugins, func(p core.PluginInfo) bool { return p.Name == "system-translation" }) {
		t.Fatalf("system-translation unexpectedly present without graphical session: %+v", plugins)
	}

	acc, deliver := addTestAccount(t, env, c)
	if err := c.Call(ctx, "BlockSender", nil, "spam@example.com"); err != nil {
		t.Fatalf("BlockSender: %v", err)
	}
	deliver("From: spam@example.com\r\nTo: alice@example.com\r\nSubject: Promo\r\nMessage-ID: <s1@example.com>\r\n\r\nBuy now.\r\n")
	deliver("From: friend@example.com\r\nTo: alice@example.com\r\nSubject: Hi\r\nMessage-ID: <f1@example.com>\r\n\r\nHello there.\r\n")

	var folders []core.Folder
	if err := c.Call(ctx, "ListFolders", &folders, acc.ID); err != nil {
		t.Fatalf("ListFolders: %v", err)
	}
	var inboxID, junkID int64
	for _, f := range folders {
		switch f.Role {
		case "inbox":
			inboxID = f.ID
		case "junk":
			junkID = f.ID
		}
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		var junkPage core.ThreadPage
		if err := c.Call(ctx, "ListThreads", &junkPage, core.View{FolderID: junkID}, "", 10); err != nil {
			t.Fatalf("ListThreads junk: %v", err)
		}
		if len(junkPage.Items) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("blocked sender was not moved to junk; stderr %q", stderr.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	var inboxPage core.ThreadPage
	if err := c.Call(ctx, "ListThreads", &inboxPage, core.View{FolderID: inboxID}, "", 10); err != nil || len(inboxPage.Items) != 1 {
		t.Fatalf("ListThreads inbox = %+v, %v", inboxPage, err)
	}

	// PDF export rule records no_pdf when running without a graphical session.
	var ruleID int64
	err := c.Call(ctx, "SaveRule", &ruleID, core.Rule{
		Enabled: true,
		Doc: core.RuleDoc{
			Version:    core.RuleVersion,
			Name:       "Export PDF",
			Trigger:    core.TriggerReceive,
			Match:      core.MatchAll,
			Conditions: []core.RuleCondition{{Field: core.FieldFolder, Op: core.OpIs, Value: "inbox"}},
			Actions:    []core.RuleAction{{Kind: core.ActionPDF, Dir: t.TempDir(), Naming: "{date} {subject}"}},
		},
	})
	if err != nil {
		t.Fatalf("SaveRule: %v", err)
	}
	var ran int
	if err := c.Call(ctx, "RunRuleOnExisting", &ran, ruleID); err != nil || ran != 1 {
		t.Fatalf("RunRuleOnExisting = %d, %v", ran, err)
	}
	var hits []core.RuleHit
	if err := c.Call(ctx, "RuleHits", &hits, ruleID); err != nil || len(hits) != 1 || len(hits[0].Actions) != 1 {
		t.Fatalf("RuleHits = %+v, %v", hits, err)
	}
	if act := hits[0].Actions[0]; act.State != core.RuleActionFailed || act.Failure != core.RuleFailNoPDF {
		t.Fatalf("PDF rule action without graphical session = %+v, want failed/%s", act, core.RuleFailNoPDF)
	}

	// RequestMCPSend under 每次确认 rejects with ErrMCPSendNoUI: nothing can ask the user.
	var draft core.Draft
	if err := c.Call(ctx, "NewDraft", &draft, acc.ID, "new", int64(0)); err != nil {
		t.Fatalf("NewDraft: %v", err)
	}
	draft.To = []string{"bob@example.com"}
	draft.Subject = "Hello"
	draft.HTML = "<p>Hi</p>"
	if err := c.Call(ctx, "SaveDraft", &draft, draft); err != nil {
		t.Fatalf("SaveDraft: %v", err)
	}
	var sent bool
	err = c.Call(ctx, "RequestMCPSend", &sent, draft.ID, draft.Revision)
	if !errors.Is(err, core.ErrMCPSendNoUI) || sent {
		t.Fatalf("RequestMCPSend = (%v, %v), want ErrMCPSendNoUI", sent, err)
	}

	// Toggling tray settings and receiving a sign-in code without a graphical session produces no tray or errors.
	var st core.Settings
	if err := c.Call(ctx, "GetSettings", &st); err != nil {
		t.Fatalf("GetSettings: %v", err)
	}
	st.ShowTrayIcon = false
	st.UnreadInMenuBar = true
	if err := c.Call(ctx, "SetSettings", nil, st); err != nil {
		t.Fatalf("SetSettings: %v", err)
	}
	deliver("From: login@example.com\r\nTo: alice@example.com\r\nSubject: Verification code: 102938\r\nMessage-ID: <ng1@example.com>\r\n\r\nCode 102938.\r\n")

	if code := stop(); code != 0 {
		t.Fatalf("exit code %d; stderr %q", code, stderr.String())
	}
	if strings.Contains(stderr.String(), "notify:") || strings.Contains(stderr.String(), "tray:") || strings.Contains(stderr.String(), "level=ERROR") {
		t.Fatalf("unexpected error in stderr: %q", stderr.String())
	}
}

func TestHeadlessDesktopSelectionAndFallback(t *testing.T) {
	for _, tc := range []struct {
		display, wayland string
		want             bool
	}{
		{"", "", false},
		{":0", "", true},
		{"", "wayland-0", true},
		{":0", "wayland-0", true},
	} {
		got := linuxHasDisplay(func(k string) string {
			switch k {
			case "DISPLAY":
				return tc.display
			case "WAYLAND_DISPLAY":
				return tc.wayland
			}
			return ""
		})
		if got != tc.want {
			t.Errorf("linuxHasDisplay(%q, %q) = %v, want %v", tc.display, tc.wayland, got, tc.want)
		}
	}

	// Off the main entry (as in-process tests run), defaultHeadlessDesktop is nil.
	if d := defaultHeadlessDesktop(); d != nil {
		t.Fatalf("defaultHeadlessDesktop() off main = %+v, want nil", d)
	}

	prevMain := inMain
	inMain = true
	defer func() { inMain = prevMain }()

	t.Setenv("GODWIT_HEADLESS_DESKTOP", "0")
	if d := defaultHeadlessDesktop(); d != nil {
		t.Fatalf("defaultHeadlessDesktop() with GODWIT_HEADLESS_DESKTOP=0 = %+v, want nil", d)
	}

	t.Setenv("GODWIT_HEADLESS_DESKTOP", "")
	if got, want := defaultHeadlessDesktop() != nil, hasGraphicalSession(); got != want {
		t.Fatalf("defaultHeadlessDesktop() != nil is %v, hasGraphicalSession() is %v", got, want)
	}
	inMain = prevMain

	// When a desktop runner fails to initialize before ready, headless falls back cleanly without creating a tray.
	fallbackSink := &recordingSink{supported: true}
	withHeadlessDesktop(t, func() *headlessDesktop {
		return &headlessDesktop{
			translator:  func() core.SystemTranslator { return fakeTranslator{} },
			newPlatform: func(string, *core.Service) headlessPlatform { return fallbackSink },
			run: func(context.Context, func(func())) (bool, error) {
				return false, errors.New("mygo: cannot open display")
			},
		}
	})
	dir := shortDir(t)
	c, stderr, stop := startHeadless(t, dir)
	var plugins []core.PluginInfo
	if err := c.Call(context.Background(), "ListPlugins", &plugins); err != nil {
		t.Fatalf("ListPlugins: %v", err)
	}
	if slices.ContainsFunc(plugins, func(p core.PluginInfo) bool { return p.Name == "system-translation" }) {
		t.Fatalf("fallback kept desktop SystemTranslator: %+v", plugins)
	}
	if got := fallbackSink.Visibility(); len(got) != 0 {
		t.Fatalf("fallback created tray: %v", got)
	}
	if code := stop(); code != 0 {
		t.Fatalf("exit code %d; stderr %q", code, stderr.String())
	}
}

func TestSigintShutdownNoDesktop(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no SIGINT to another process on Windows")
	}
	dir := shortDir(t)
	cmd := exec.Command(os.Args[0], "--headless", "--data-dir", dir)
	cmd.Env = append(os.Environ(), "GODWIT_TEST_MAIN=1", "GODWIT_HEADLESS_DESKTOP=0", "DISPLAY=", "WAYLAND_DISPLAY=")
	var stderr syncBuf
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill() })
	c := dialWait(t, dir)
	if err := c.Call(context.Background(), "ListAccounts", nil); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Process.Signal(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("exit: %v; stderr %q", err, stderr.String())
	}
	if _, err := os.Stat(filepath.Join(dir, rpc.SocketName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("socket left behind: %v", err)
	}
}

func waitCond(t *testing.T, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", desc)
		}
		time.Sleep(15 * time.Millisecond)
	}
}

func TestHeadlessTrayVisibilityAndUnread(t *testing.T) {
	env := coretest.New(t, coretest.WithoutAutoSync())
	var currentSink atomic.Pointer[recordingSink]
	withHeadlessDesktop(t, func() *headlessDesktop {
		return &headlessDesktop{
			newPlatform: func(string, *core.Service) headlessPlatform { return currentSink.Load() },
			run: func(ctx context.Context, ready func(stop func())) (bool, error) {
				loopCtx, stop := context.WithCancel(ctx)
				defer stop()
				ready(stop)
				<-loopCtx.Done()
				return true, nil
			},
		}
	})

	sink1 := &recordingSink{supported: true, bannerSupported: true}
	currentSink.Store(sink1)

	dir := shortDir(t)
	c, stderr, stop := startHeadless(t, dir)
	ctx := context.Background()

	// Initial startup sets tray visible and clears badge (0).
	if got := sink1.Visibility(); !slices.Equal(got, []bool{true}) {
		t.Fatalf("initial visibility = %v, want [true]", got)
	}
	if n, ok := sink1.LastUnread(); !ok || n != 0 {
		t.Fatalf("initial unread = (%d, %v), want (0, true)", n, ok)
	}

	acc, deliver := addTestAccount(t, env, c)
	deliver("From: a@example.com\r\nTo: alice@example.com\r\nSubject: One\r\nMessage-ID: <u1@example.com>\r\n\r\nFirst.\r\n")
	// UnreadInMenuBar defaults to false: badge stays 0 until enabled.
	var st core.Settings
	if err := c.Call(ctx, "GetSettings", &st); err != nil {
		t.Fatalf("GetSettings: %v", err)
	}
	st.UnreadInMenuBar = true
	if err := c.Call(ctx, "SetSettings", nil, st); err != nil {
		t.Fatalf("SetSettings UnreadInMenuBar=true: %v", err)
	}
	waitCond(t, "unread=1", func() bool { n, ok := sink1.LastUnread(); return ok && n == 1 })

	deliver("From: b@example.com\r\nTo: alice@example.com\r\nSubject: Two\r\nMessage-ID: <u2@example.com>\r\n\r\nSecond.\r\n")
	waitCond(t, "unread=2", func() bool { n, ok := sink1.LastUnread(); return ok && n == 2 })

	// Mark one message read -> unread=1.
	var folders []core.Folder
	if err := c.Call(ctx, "ListFolders", &folders, acc.ID); err != nil {
		t.Fatalf("ListFolders: %v", err)
	}
	inboxIdx := slices.IndexFunc(folders, func(f core.Folder) bool { return f.Role == "inbox" })
	var page core.MessagePage
	if err := c.Call(ctx, "ListMessages", &page, core.View{FolderID: folders[inboxIdx].ID}, "", 10); err != nil || len(page.Items) != 2 {
		t.Fatalf("ListMessages = %+v, %v", page, err)
	}
	if err := c.Call(ctx, "SetFlags", nil, []int64{page.Items[0].ID}, []string{`\Seen`}, []string(nil)); err != nil {
		t.Fatalf("SetFlags: %v", err)
	}
	waitCond(t, "unread=1 after SetFlags", func() bool { n, ok := sink1.LastUnread(); return ok && n == 1 })

	// Turn off UnreadInMenuBar -> badge clears to 0 while tray remains visible.
	st.UnreadInMenuBar = false
	if err := c.Call(ctx, "SetSettings", nil, st); err != nil {
		t.Fatalf("SetSettings UnreadInMenuBar=false: %v", err)
	}
	waitCond(t, "unread=0 when UnreadInMenuBar=false", func() bool { n, ok := sink1.LastUnread(); return ok && n == 0 })
	if got := sink1.Visibility(); !slices.Equal(got, []bool{true}) {
		t.Fatalf("visibility changed unexpectedly: %v", got)
	}

	// Re-enable UnreadInMenuBar -> badge restores to 1.
	st.UnreadInMenuBar = true
	if err := c.Call(ctx, "SetSettings", nil, st); err != nil {
		t.Fatalf("SetSettings UnreadInMenuBar=true: %v", err)
	}
	waitCond(t, "unread=1 when UnreadInMenuBar=true", func() bool { n, ok := sink1.LastUnread(); return ok && n == 1 })

	// Hide tray via ShowTrayIcon=false -> SetTrayVisible(false) and badge clears to 0.
	st.ShowTrayIcon = false
	if err := c.Call(ctx, "SetSettings", nil, st); err != nil {
		t.Fatalf("SetSettings ShowTrayIcon=false: %v", err)
	}
	waitCond(t, "tray hidden", func() bool { return slices.Equal(sink1.Visibility(), []bool{true, false}) })
	waitCond(t, "unread=0 when ShowTrayIcon=false", func() bool { n, ok := sink1.LastUnread(); return ok && n == 0 })

	// Re-show tray -> SetTrayVisible(true) and badge restores to 1.
	st.ShowTrayIcon = true
	if err := c.Call(ctx, "SetSettings", nil, st); err != nil {
		t.Fatalf("SetSettings ShowTrayIcon=true: %v", err)
	}
	waitCond(t, "tray re-shown", func() bool { return slices.Equal(sink1.Visibility(), []bool{true, false, true}) })
	waitCond(t, "unread=1 restored", func() bool { n, ok := sink1.LastUnread(); return ok && n == 1 })

	// Persist ShowTrayIcon=false and restart backend on the same dataDir -> starts hidden with badge 0.
	st.ShowTrayIcon = false
	if err := c.Call(ctx, "SetSettings", nil, st); err != nil {
		t.Fatalf("SetSettings ShowTrayIcon=false before restart: %v", err)
	}
	waitCond(t, "tray hidden before restart", func() bool { return slices.Equal(sink1.Visibility(), []bool{true, false, true, false}) })
	_ = c.Close()
	if code := stop(); code != 0 {
		t.Fatalf("first exit code %d; stderr %q", code, stderr.String())
	}

	sink2 := &recordingSink{supported: true, bannerSupported: true}
	currentSink.Store(sink2)
	_, stderr2, stop2 := startHeadless(t, dir)
	if got := sink2.Visibility(); !slices.Equal(got, []bool{false}) {
		t.Fatalf("restarted visibility = %v, want [false]", got)
	}
	if n, ok := sink2.LastUnread(); !ok || n != 0 {
		t.Fatalf("restarted unread = (%d, %v), want (0, true)", n, ok)
	}
	if code := stop2(); code != 0 {
		t.Fatalf("second exit code %d; stderr %q", code, stderr2.String())
	}
}

func TestHeadlessTrayActions(t *testing.T) {
	env := coretest.New(t, coretest.WithoutAutoSync())
	sink := &recordingSink{supported: true, bannerSupported: true}
	withHeadlessDesktop(t, func() *headlessDesktop {
		return &headlessDesktop{
			newPlatform: func(string, *core.Service) headlessPlatform { return sink },
			run: func(ctx context.Context, ready func(stop func())) (bool, error) {
				loopCtx, stop := context.WithCancel(ctx)
				defer stop()
				ready(stop)
				<-loopCtx.Done()
				return true, nil
			},
		}
	})

	dir := shortDir(t)
	runCtx, cancelRun := context.WithCancel(context.Background())
	defer cancelRun()
	stderr := &syncBuf{}
	done := make(chan int, 1)
	go func() { done <- run(runCtx, []string{"--headless", "--data-dir", dir}, nil, &syncBuf{}, stderr) }()
	c := dialWait(t, dir)
	ctx := context.Background()

	// Add an IMAP account (which already has Archive) plus a Local Archive account.
	ref := env.AddAccount(t, "alice@example.com")
	im := env.IMAP(ref.ID)
	ih, ip, sh, sp := env.Endpoints(ref.ID)
	var acc core.Account
	err := c.Call(ctx, "AddAccount", &acc, core.AccountInput{
		Name:      "work",
		Email:     "alice@example.com",
		Username:  "alice",
		Password:  "secret",
		Receiving: core.Server{Host: ih, Port: ip, Security: core.SecurityNone},
		Sending:   core.Server{Host: sh, Port: sp, Security: core.SecurityNone},
		IsDefault: true,
	})
	if err != nil {
		t.Fatalf("AddAccount: %v", err)
	}
	if err := c.Call(ctx, "SyncNow", nil, acc.ID); err != nil {
		t.Fatalf("initial SyncNow: %v", err)
	}
	var localAcc core.Account
	if err := c.Call(ctx, "AddLocalArchive", &localAcc, "Old Mail"); err != nil {
		t.Fatalf("AddLocalArchive: %v", err)
	}

	var folders []core.Folder
	if err := c.Call(ctx, "ListFolders", &folders, acc.ID); err != nil {
		t.Fatalf("ListFolders: %v", err)
	}
	archiveIdx := slices.IndexFunc(folders, func(f core.Folder) bool { return f.Name == "Archive" })
	if archiveIdx < 0 {
		t.Fatalf("Archive folder not synced: %+v", folders)
	}
	archiveFolderID := folders[archiveIdx].ID

	// Set UI foreground=false so background rounds stay inbox-only, and let the
	// initial AddAccount worker round settle before appending to Archive.
	uiClient, err := rpc.Dial(dir, rpc.RoleUI, "ui-test", rpcbind.NewCodec())
	if err != nil {
		t.Fatalf("Dial RoleUI: %v", err)
	}
	defer uiClient.Close()
	if err := uiClient.Call(ctx, "SetUIForeground", nil, false); err != nil {
		t.Fatalf("SetUIForeground: %v", err)
	}
	time.Sleep(150 * time.Millisecond)

	// Append directly to Archive on the IMAP server: background worker is resting
	// on INBOX IDLE and inbox-only, so only tray Sync All (SyncNow) fetches Archive.
	raw := "From: colleague@example.com\r\nTo: alice@example.com\r\nSubject: Archived Note\r\nMessage-ID: <arc1@example.com>\r\n\r\nBody.\r\n"
	if _, err := im.User.Append("Archive", bytes.NewReader([]byte(raw)), &imap.AppendOptions{}); err != nil {
		t.Fatalf("append Archive: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	var beforePage core.MessagePage
	if err := c.Call(ctx, "ListMessages", &beforePage, core.View{FolderID: archiveFolderID}, "", 10); err != nil || len(beforePage.Items) != 0 {
		t.Fatalf("Archive fetched before Sync All: %+v, %v", beforePage, err)
	}

	sink.Actions().syncAll()
	waitCond(t, "Sync All fetches Archive message", func() bool {
		var p core.MessagePage
		return c.Call(ctx, "ListMessages", &p, core.View{FolderID: archiveFolderID}, "", 10) == nil && len(p.Items) == 1
	})

	// Hide Tray Icon updates Settings.ShowTrayIcon=false and hides tray.
	sink.Actions().hide()
	waitCond(t, "Hide Tray Icon hides tray", func() bool {
		return slices.Equal(sink.Visibility(), []bool{true, false})
	})
	var st core.Settings
	if err := c.Call(ctx, "GetSettings", &st); err != nil || st.ShowTrayIcon {
		t.Fatalf("GetSettings after Hide Tray Icon = %+v, %v", st, err)
	}

	// With no interface connected, Open and Compose start one (TestBackendShowsUI).
	_ = c.Close()
	_ = uiClient.Close()
	launched := launchesUIs(t)
	opened := func(what string) func() bool {
		return func() bool {
			return slices.ContainsFunc(launched.all(), func(args []string) bool { return slices.Contains(args, "--open="+what) })
		}
	}
	waitCond(t, "Open starts the interface", func() bool { sink.Actions().open(); return opened(app.OpenWindow)() })
	sink.Actions().compose()
	waitCond(t, "Compose starts the interface", opened(app.OpenCompose))

	// Quit cleanly shuts down the backend without cancelling runCtx; with no
	// interface connected it waits for none (TestTrayQuitAsksInterfaceFirst).
	sink.Actions().quit()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("Quit exit code %d; stderr %q", code, stderr.String())
		}
	case <-time.After(15 * time.Second):
		t.Fatalf("backend did not exit after tray Quit; stderr %q", stderr.String())
	}
	if _, err := os.Stat(filepath.Join(dir, rpc.SocketName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("socket left behind after Quit: %v", err)
	}
	if strings.Contains(stderr.String(), "tray:") || strings.Contains(stderr.String(), "level=ERROR") {
		t.Fatalf("unexpected tray warning/error in stderr: %q", stderr.String())
	}
}

// Under 一直继续 the tray offers 退出并停止收信 and its plain Quit asks the
// interface to quit, the backend staying; with no interface connected, plain
// Quit has nothing else to quit and stops the backend as 退出并停止收信 does.
// The setting takes effect at once.
func TestHeadlessTrayQuitUnderAlways(t *testing.T) {
	sink := &recordingSink{supported: true}
	withHeadlessDesktop(t, func() *headlessDesktop {
		return &headlessDesktop{
			newPlatform: func(string, *core.Service) headlessPlatform { return sink },
			run: func(ctx context.Context, ready func(stop func())) (bool, error) {
				loopCtx, stop := context.WithCancel(ctx)
				defer stop()
				ready(stop)
				<-loopCtx.Done()
				return true, nil
			},
		}
	})
	dir := shortDir(t)
	runCtx, cancelRun := context.WithCancel(context.Background())
	defer cancelRun()
	stderr := &syncBuf{}
	done := make(chan int, 1)
	go func() { done <- run(runCtx, []string{"--headless", "--data-dir", dir}, nil, &syncBuf{}, stderr) }()
	c := dialWait(t, dir)
	ctx := context.Background()
	if sink.QuitStop() {
		t.Fatal("退出并停止收信 shown under the default")
	}
	setReceive := func(mode string) {
		t.Helper()
		var st core.Settings
		if err := c.Call(ctx, "GetSettings", &st); err != nil {
			t.Fatal(err)
		}
		st.BackgroundReceive = mode
		if err := c.Call(ctx, "SetSettings", nil, st); err != nil {
			t.Fatal(err)
		}
	}
	setReceive(core.BackgroundReceiveAlways)
	waitCond(t, "退出并停止收信 shown", sink.QuitStop)

	ui, err := uiclient.Dial(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	evs, unsub := ui.Subscribe()
	defer unsub()
	sink.Actions().quit()
	for ev := range evs {
		if ev.Type == events.QuitRequested {
			break
		}
	}
	ui.Close()
	time.Sleep(200 * time.Millisecond)
	select {
	case code := <-done:
		t.Fatalf("Quit stopped the backend under 一直继续 (code %d)", code)
	default:
	}
	if err := c.Call(ctx, "GetSettings", new(core.Settings)); err != nil {
		t.Fatalf("backend gone after Quit: %v", err)
	}

	setReceive(core.BackgroundReceiveUntilQuit)
	waitCond(t, "退出并停止收信 hidden", func() bool { return !sink.QuitStop() })
	setReceive(core.BackgroundReceiveAlways)
	waitCond(t, "退出并停止收信 shown again", sink.QuitStop)
	sink.Actions().quit() // the interface closed above
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("exit code %d; stderr %q", code, stderr.String())
		}
	case <-time.After(15 * time.Second):
		t.Fatal("Quit with no interface connected left the backend running")
	}
}

func TestAccountNotificationBannerUnmuteBeforeBatch(t *testing.T) {
	env := coretest.New(t, coretest.WithoutAutoSync())
	sink := &recordingSink{supported: true, bannerSupported: true, trayVisible: true}
	tray := &backendTray{svc: env.Svc, plat: sink, codesReady: true, settings: core.Settings{NotifyNewMail: true, NotifyPreview: true, NotifyNewMailDisabledAccounts: map[int64]bool{1: true}}, post: func(f func()) { f() }}
	claims := new(app.NotificationClaims)
	tray.claimAlert = claims.Claim
	codes := []core.SignInCode{{MessageID: 1, AccountID: 1}}
	tray.applyCodes(codes) // arrival while muted
	delete(tray.settings.NotifyNewMailDisabledAccounts, 1)
	tray.applyCodes(codes) // unmuted before the ordinary notification batch flushes
	tray.recheckCode(1)    // the batch hands the code to the banner
	tray.applyCodes(codes)
	var shown int
	for _, b := range sink.Banners() {
		if b != nil && b.MessageID == 1 {
			shown++
		}
	}
	if shown != 1 {
		t.Fatalf("banner shown %d times, want once after unmute", shown)
	}
	if claims.Claim(1) {
		t.Fatal("ordinary notification could duplicate the banner")
	}
}

func TestAccountNotificationOrdinaryBeforeBanner(t *testing.T) {
	env := coretest.New(t, coretest.WithoutAutoSync())
	sink := &recordingSink{supported: true, bannerSupported: true, trayVisible: true}
	claims := new(app.NotificationClaims)
	tray := &backendTray{svc: env.Svc, plat: sink, codesReady: true, claimAlert: claims.Claim, settings: core.Settings{NotifyNewMail: true, NotifyPreview: true, NotifyNewMailDisabledAccounts: map[int64]bool{1: true}}}
	codes := []core.SignInCode{{MessageID: 1, AccountID: 1}}
	tray.applyCodes(codes)
	delete(tray.settings.NotifyNewMailDisabledAccounts, 1)
	if !claims.Claim(1) {
		t.Fatal("muted tray claimed an alert it did not show")
	}
	tray.applyCodes(codes)
	for _, b := range sink.Banners() {
		if b != nil {
			t.Fatal("banner duplicated an ordinary notification")
		}
	}
}

func TestAccountNotificationStartupDoesNotReplay(t *testing.T) {
	env := coretest.New(t, coretest.WithoutAutoSync())
	sink := &recordingSink{supported: true, bannerSupported: true, trayVisible: true}
	claims := new(app.NotificationClaims)
	now := time.Now()
	tray := &backendTray{svc: env.Svc, plat: sink, claimAlert: claims.Claim, codesStarted: now, settings: core.Settings{NotifyNewMail: true, NotifyPreview: true}}
	codes := []core.SignInCode{{MessageID: 1, AccountID: 1, ReceivedAt: now.Add(-time.Minute)}}
	tray.applyCodes(codes)
	tray.applyCodes(codes) // a settings refresh after startup
	for _, b := range sink.Banners() {
		if b != nil {
			t.Fatal("settings refresh replayed a pre-startup code")
		}
	}
}

func TestAccountNotificationSettingsOnDoesNotReplay(t *testing.T) {
	env := coretest.New(t, coretest.WithoutAutoSync())
	sink := &recordingSink{supported: true, bannerSupported: true, trayVisible: true}
	claims := new(app.NotificationClaims)
	tray := &backendTray{svc: env.Svc, plat: sink, codesReady: true, claimAlert: claims.Claim, settings: core.Settings{NotifyPreview: true, NotifyNewMailDisabledAccounts: map[int64]bool{2: true}}}
	codes := []core.SignInCode{{MessageID: 7, AccountID: 2}}
	tray.applyCodes(codes) // arrival while new-mail alerts are off
	tray.settings.NotifyNewMail = true
	tray.applyCodes(codes)
	delete(tray.settings.NotifyNewMailDisabledAccounts, 2)
	tray.applyCodes(codes)
	for _, b := range sink.Banners() {
		if b != nil {
			t.Fatal("turning alerts back on replayed an old code's banner")
		}
	}
}

func TestAccountNotificationFailureRetriesBanner(t *testing.T) {
	env := coretest.New(t, coretest.WithoutAutoSync())
	sink := &recordingSink{supported: true, bannerSupported: true, trayVisible: true}
	claims := new(app.NotificationClaims)
	var pending []func()
	tray := &backendTray{svc: env.Svc, plat: sink, codesReady: true, claimAlert: claims.Claim, settings: core.Settings{NotifyNewMail: true, NotifyPreview: true}, post: func(f func()) { pending = append(pending, f) }}
	if !claims.Claim(1) {
		t.Fatal("ordinary notification could not start")
	}
	tray.applyCodes([]core.SignInCode{{MessageID: 1, AccountID: 1}}) // loses to in-flight Notify
	claims.Release(1)                                                // Notify fails
	tray.recheckCode(1)
	for _, f := range pending {
		f()
	}
	var shown int
	for _, b := range sink.Banners() {
		if b != nil {
			shown++
		}
	}
	if shown != 1 {
		t.Fatalf("fallback banners = %d, want 1 without another event or timer", shown)
	}
}

func TestAccountNotificationBanner(t *testing.T) {
	env := coretest.New(t, coretest.WithoutAutoSync())
	sink := &recordingSink{supported: true, bannerSupported: true, trayVisible: true}
	tray := &backendTray{svc: env.Svc, plat: sink, codesReady: true, settings: core.Settings{NotifyNewMail: true, NotifyPreview: true, NotifyNewMailDisabledAccounts: map[int64]bool{1: true}}}
	codes := []core.SignInCode{{MessageID: 1, AccountID: 1}, {MessageID: 2, AccountID: 2}}
	tray.applyCodes(codes)
	banners := sink.Banners()
	if len(banners) == 0 || banners[len(banners)-1] == nil || banners[len(banners)-1].MessageID != 2 {
		t.Fatalf("banner = %+v", banners)
	}
	tray.settings.NotifyNewMailDisabledAccounts[2] = true
	tray.applyCodes(codes)
	banners = sink.Banners()
	if banners[len(banners)-1] != nil {
		t.Fatalf("muted banner remains: %+v", banners)
	}
	if got, _ := sink.LastCodes(); len(got) != 2 {
		t.Fatalf("tray codes = %+v", got)
	}
}

func TestHeadlessTraySignInCodesAndBanner(t *testing.T) {
	env := coretest.New(t, coretest.WithoutAutoSync())
	clk := newStepClock(time.Now())
	sink := &recordingSink{supported: true, bannerSupported: true}
	withHeadlessDesktop(t, func() *headlessDesktop {
		return &headlessDesktop{
			clock:       clk,
			newPlatform: func(string, *core.Service) headlessPlatform { return sink },
			run: func(ctx context.Context, ready func(stop func())) (bool, error) {
				loopCtx, stop := context.WithCancel(ctx)
				defer stop()
				ready(stop)
				<-loopCtx.Done()
				return true, nil
			},
		}
	})

	dir := shortDir(t)
	c, stderr, stop := startHeadless(t, dir)
	ctx := context.Background()

	if codes, ok := sink.LastCodes(); !ok || len(codes) != 0 {
		t.Fatalf("initial sign-in codes = (%+v, %v), want empty", codes, ok)
	}

	_, deliver := addTestAccount(t, env, c)

	// 1. Background arrival with NotifyNewMail && NotifyPreview && bannerSupported:
	// updates tray recent codes, shows floating banner, suppresses duplicate notification.
	deliver("From: Login <login@example.com>\r\nTo: alice@example.com\r\nSubject: Verification code: 482913\r\nMessage-ID: <code1@example.com>\r\n\r\nYour verification code is 482913.\r\n")
	waitCond(t, "sign-in code 482913 in tray", func() bool {
		codes, ok := sink.LastCodes()
		return ok && len(codes) == 1 && codes[0].Code == "482913"
	})
	waitCond(t, "banner shown for 482913", func() bool {
		bs := sink.Banners()
		return slices.ContainsFunc(bs, func(b *core.SignInCode) bool { return b != nil && b.Code == "482913" })
	})
	clk.Advance(app.NotifyWait)
	time.Sleep(80 * time.Millisecond)
	if notes := sink.Notes(); len(notes) != 0 {
		t.Fatalf("duplicate notification sent when banner shown: %+v", notes)
	}

	// 2. UI in foreground suppresses banner (and notifications) while still updating tray submenu.
	uiClient, err := rpc.Dial(dir, rpc.RoleUI, "ui-test", rpcbind.NewCodec())
	if err != nil {
		t.Fatalf("Dial RoleUI: %v", err)
	}
	defer uiClient.Close()
	if err := uiClient.Call(ctx, "SetUIForeground", nil, true); err != nil {
		t.Fatalf("SetUIForeground(true): %v", err)
	}
	bannersBefore := len(sink.Banners())
	deliver("From: Login <login@example.com>\r\nTo: alice@example.com\r\nSubject: Verification code: 739104\r\nMessage-ID: <code2@example.com>\r\n\r\nYour verification code is 739104.\r\n")
	waitCond(t, "sign-in code 739104 in tray", func() bool {
		codes, ok := sink.LastCodes()
		return ok && len(codes) == 2 && codes[0].Code == "739104"
	})
	for _, b := range sink.Banners()[bannersBefore:] {
		if b != nil {
			t.Fatalf("banner shown while UIForeground()=true: %+v", b)
		}
	}
	clk.Advance(app.NotifyWait)
	time.Sleep(80 * time.Millisecond)
	if notes := sink.Notes(); len(notes) != 0 {
		t.Fatalf("notification sent while UIForeground()=true: %+v", notes)
	}

	// 3. With NotifyPreview=false (and !UIForeground()), recent codes still populate tray submenu,
	// no banner is shown, and an ordinary generic notification is sent instead.
	if err := uiClient.Call(ctx, "SetUIForeground", nil, false); err != nil {
		t.Fatalf("SetUIForeground(false): %v", err)
	}
	var st core.Settings
	if err := c.Call(ctx, "GetSettings", &st); err != nil {
		t.Fatalf("GetSettings: %v", err)
	}
	st.NotifyPreview = false
	if err := c.Call(ctx, "SetSettings", nil, st); err != nil {
		t.Fatalf("SetSettings NotifyPreview=false: %v", err)
	}
	waitCond(t, "banner dismissed when NotifyPreview=false", func() bool {
		bs := sink.Banners()
		return len(bs) > 0 && bs[len(bs)-1] == nil
	})
	bannersBefore = len(sink.Banners())
	deliver("From: Login <login@example.com>\r\nTo: alice@example.com\r\nSubject: Verification code: 918273\r\nMessage-ID: <code3@example.com>\r\n\r\nYour verification code is 918273.\r\n")
	waitCond(t, "sign-in code 918273 in tray", func() bool {
		codes, ok := sink.LastCodes()
		return ok && len(codes) == 3 && codes[0].Code == "918273"
	})
	for _, b := range sink.Banners()[bannersBefore:] {
		if b != nil {
			t.Fatalf("banner shown when NotifyPreview=false: %+v", b)
		}
	}
	clk.Advance(app.NotifyWait)
	waitCond(t, "generic notification when NotifyPreview=false", func() bool {
		return len(sink.Notes()) == 1
	})
	if n := sink.Notes()[0]; n.Title != "Godwit" {
		t.Fatalf("expected generic notification, got %+v", n)
	}

	// 4. Advancing past the 15-minute expiry window fires the expiry timer and clears codes + banner.
	for range 32 {
		clk.Advance(30 * time.Second)
		codes, ok := sink.LastCodes()
		if ok && len(codes) == 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	waitCond(t, "expired sign-in codes cleared", func() bool {
		codes, ok := sink.LastCodes()
		return ok && len(codes) == 0
	})
	if bs := sink.Banners(); len(bs) == 0 || bs[len(bs)-1] != nil {
		t.Fatalf("expected final banner call to dismiss (nil), got %+v", bs)
	}

	if code := stop(); code != 0 {
		t.Fatalf("exit code %d; stderr %q", code, stderr.String())
	}
}

// On macOS the backend starts an interface inside a .app through LaunchServices,
// so its window comes to the front; elsewhere, and outside a bundle, it runs exe.
func TestUIArgv(t *testing.T) {
	args := []string{"--data-dir", "/d", "--open", "window"}
	for _, c := range []struct {
		goos, exe string
		want      []string
	}{
		{"darwin", "/Applications/Godwit.app/Contents/MacOS/Godwit",
			[]string{"/usr/bin/open", "-n", "-a", "/Applications/Godwit.app", "--args", "--data-dir", "/d", "--open", "window"}},
		{"darwin", "/usr/local/bin/godwit", []string{"/usr/local/bin/godwit", "--data-dir", "/d", "--open", "window"}},
		{"linux", "/opt/Godwit.app/Contents/MacOS/Godwit", []string{"/opt/Godwit.app/Contents/MacOS/Godwit", "--data-dir", "/d", "--open", "window"}},
	} {
		if got := uiArgv(c.goos, c.exe, args...); !slices.Equal(got, c.want) {
			t.Errorf("uiArgv(%q, %q) = %q, want %q", c.goos, c.exe, got, c.want)
		}
	}
}

// A development build's interface previews the sign-in code card, which is
// the backend tray's: the backend shows it, even with the interface in front.
func TestHeadlessTrayPreviewsSignInCode(t *testing.T) {
	env := coretest.New(t, coretest.WithoutAutoSync())
	sink := &recordingSink{supported: true, bannerSupported: true}
	withHeadlessDesktop(t, func() *headlessDesktop {
		return &headlessDesktop{
			clock:       newStepClock(time.Now()),
			newPlatform: func(string, *core.Service) headlessPlatform { return sink },
			run: func(ctx context.Context, ready func(stop func())) (bool, error) {
				loopCtx, stop := context.WithCancel(ctx)
				defer stop()
				ready(stop)
				<-loopCtx.Done()
				return true, nil
			},
		}
	})
	dir := shortDir(t)
	c, _, _ := startHeadless(t, dir)
	ctx := context.Background()
	ui, err := rpc.Dial(dir, rpc.RoleUI, "ui-test", rpcbind.NewCodec())
	if err != nil {
		t.Fatal(err)
	}
	defer ui.Close()
	if err := ui.Call(ctx, "SetUIForeground", nil, true); err != nil {
		t.Fatal(err)
	}
	_, deliver := addTestAccount(t, env, c)
	deliver("From: Login <login@example.com>\r\nTo: alice@example.com\r\nSubject: Verification code: 615204\r\nMessage-ID: <p@example.com>\r\n\r\nYour verification code is 615204.\r\n")
	var id int64
	waitCond(t, "the code in the tray", func() bool {
		codes, ok := sink.LastCodes()
		if ok && len(codes) == 1 {
			id = codes[0].MessageID
		}
		return id != 0
	})
	for _, link := range []bool{false, true} {
		before := len(sink.Banners())
		if err := ui.Call(ctx, "DevPreviewSignInCode", nil, id, link); err != nil {
			t.Fatal(err)
		}
		waitCond(t, "the preview card", func() bool {
			return slices.ContainsFunc(sink.Banners()[before:], func(b *core.SignInCode) bool {
				return b != nil && b.MessageID == id && (link && b.Link != "" || !link && b.Code == "615204")
			})
		})
	}
}

// The backend's tray shows a code's banner once, and none while new-mail
// notifications are off, while it has no tray to hang the banner from, or
// while the sign-in codes plugin is off: the mail notifies as ordinary
// mail there, and the plugin off empties the tray's recent codes too.
func TestHeadlessTraySignInCodeSurfaces(t *testing.T) {
	env := coretest.New(t, coretest.WithoutAutoSync())
	clk := newStepClock(time.Now())
	sink := &recordingSink{supported: true, bannerSupported: true}
	withHeadlessDesktop(t, func() *headlessDesktop {
		return &headlessDesktop{
			clock:       clk,
			newPlatform: func(string, *core.Service) headlessPlatform { return sink },
			run: func(ctx context.Context, ready func(stop func())) (bool, error) {
				loopCtx, stop := context.WithCancel(ctx)
				defer stop()
				ready(stop)
				<-loopCtx.Done()
				return true, nil
			},
		}
	})
	dir := shortDir(t)
	c, stderr, stop := startHeadless(t, dir)
	ctx := context.Background()
	_, deliver := addTestAccount(t, env, c)
	codeMail := func(n int, code string) {
		t.Helper()
		deliver("From: Login <login@example.com>\r\nTo: alice@example.com\r\nSubject: Verification code: " + code +
			"\r\nMessage-ID: <surface" + strconv.Itoa(n) + "@example.com>\r\n\r\nYour verification code is " + code + ".\r\n")
	}
	bannersOf := func(code string) int {
		n := 0
		for _, b := range sink.Banners() {
			if b != nil && b.Code == code {
				n++
			}
		}
		return n
	}
	codeLists := func() int { sink.mu.Lock(); defer sink.mu.Unlock(); return len(sink.codesHistory) }
	newestCode := func(code string) func() bool {
		return func() bool { codes, ok := sink.LastCodes(); return ok && len(codes) > 0 && codes[0].Code == code }
	}
	setSettings := func(edit func(*core.Settings)) {
		t.Helper()
		var st core.Settings
		if err := c.Call(ctx, "GetSettings", &st); err != nil {
			t.Fatal(err)
		}
		edit(&st)
		if err := c.Call(ctx, "SetSettings", nil, st); err != nil {
			t.Fatal(err)
		}
	}
	notified := func(desc string, want int) {
		t.Helper()
		// The notifier starts its timer when the arrival reaches it: a clock moved before that never fires it.
		waitCond(t, desc+": its timer", func() bool { return clk.armed(app.NotifyWait) })
		clk.Advance(app.NotifyWait)
		waitCond(t, desc, func() bool { return len(sink.Notes()) >= want })
		if notes := sink.Notes(); len(notes) != want {
			t.Fatalf("%s: notifications %+v", desc, notes)
		}
	}

	// Shown once: reloading with the same newest code does not show it again.
	codeMail(1, "100001")
	waitCond(t, "banner for 100001", func() bool { return bannersOf("100001") == 1 })
	clk.Advance(app.NotifyWait)
	time.Sleep(80 * time.Millisecond)
	before := codeLists()
	clk.Advance(30 * time.Second) // the expiry timer reloads the codes
	waitCond(t, "codes reloaded", func() bool { return codeLists() > before })
	if n := bannersOf("100001"); n != 1 {
		t.Fatalf("banner for 100001 shown %d times", n)
	}
	if notes := sink.Notes(); len(notes) != 0 {
		t.Fatalf("notified beside the banner: %+v", notes)
	}

	// No tray, so no banner: the code mail notifies as ordinary mail.
	setSettings(func(st *core.Settings) { st.ShowTrayIcon = false })
	waitCond(t, "tray hidden", func() bool { v := sink.Visibility(); return len(v) > 0 && !v[len(v)-1] })
	codeMail(2, "200002")
	waitCond(t, "200002 in the tray's list", newestCode("200002"))
	notified("ordinary notification without a tray", 1)
	if n := bannersOf("200002"); n != 0 {
		t.Fatal("banner shown without a tray")
	}
	setSettings(func(st *core.Settings) { st.ShowTrayIcon = true })
	waitCond(t, "tray shown", func() bool { v := sink.Visibility(); return len(v) > 0 && v[len(v)-1] })

	// The plugin off: no recent codes, no banner, an ordinary notification;
	// on again, the codes come back.
	if err := c.Call(ctx, "SetPluginEnabled", nil, core.SignInCodesPlugin, false); err != nil {
		t.Fatal(err)
	}
	waitCond(t, "tray codes cleared", func() bool { codes, ok := sink.LastCodes(); return ok && len(codes) == 0 })
	codeMail(3, "300003")
	notified("ordinary notification with the plugin off", 2)
	if codes, _ := sink.LastCodes(); len(codes) != 0 || bannersOf("300003") != 0 {
		t.Fatalf("tray %+v, banners %d with the plugin off", codes, bannersOf("300003"))
	}
	if err := c.Call(ctx, "SetPluginEnabled", nil, core.SignInCodesPlugin, true); err != nil {
		t.Fatal(err)
	}
	waitCond(t, "codes back with the plugin on", newestCode("300003"))

	// New-mail notifications off: the tray lists the code, no banner.
	setSettings(func(st *core.Settings) { st.NotifyNewMail = false })
	codeMail(4, "400004")
	waitCond(t, "400004 in the tray", newestCode("400004"))
	if n := bannersOf("400004"); n != 0 {
		t.Fatal("banner shown with new-mail notifications off")
	}

	if code := stop(); code != 0 {
		t.Fatalf("exit code %d; stderr %q", code, stderr.String())
	}
}

// Opened again while only the backend runs, the backend leaves the Dock
// again, whatever the system made of it, before handing the open on: one
// Godwit in the Dock, the interface's (#793).
func TestBackendReopenedStaysAccessory(t *testing.T) {
	for _, visible := range []bool{false, true} {
		var calls []string
		backendReopened(visible, func() { calls = append(calls, "accessory") }, func() { calls = append(calls, "show") })
		want := []string{"accessory", "show"}
		if visible {
			want = want[:1] // a window of the backend's own (a sign-in code) shows: nothing to start
		}
		if !slices.Equal(calls, want) {
			t.Fatalf("visible=%v: %v, want %v", visible, calls, want)
		}
	}
}

// The backend keeps its log on disk too, for a report made after it is gone
// (the interface's 后台进程意外退出 dialog reads it).
func TestHeadlessWritesLogFile(t *testing.T) {
	t.Setenv("GODWIT_HEADLESS_DESKTOP", "0")
	dir := shortDir(t)
	startHeadless(t, dir)
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(core.ReadLogTail(dir, core.RecentLogMax), `msg="serving the Local API"`) {
		if time.Now().After(deadline) {
			t.Fatalf("log file: %q", core.ReadLogTail(dir, core.RecentLogMax))
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// countingTraySvc is the tray's core with its reads counted.
type countingTraySvc struct {
	*core.Service
	mu      sync.Mutex
	folders map[int64]int // ListFolders by account
	codes   int           // RecentSignInCodes
}

func (s *countingTraySvc) ListFolders(ctx context.Context, accountID int64) ([]core.Folder, error) {
	s.mu.Lock()
	if s.folders == nil {
		s.folders = map[int64]int{}
	}
	s.folders[accountID]++
	s.mu.Unlock()
	return s.Service.ListFolders(ctx, accountID)
}

func (s *countingTraySvc) RecentSignInCodes(ctx context.Context, now time.Time) ([]core.SignInCode, error) {
	s.mu.Lock()
	s.codes++
	s.mu.Unlock()
	return s.Service.RecentSignInCodes(ctx, now)
}

// trayIdle reports whether tray has no read running, posted, held back
// to its interval's end or owed: every read so far is counted. A step that
// waits only for the unread count can end between a burst's first read
// and the one at the interval's end.
func trayIdle(tray *backendTray, post func(func())) bool {
	idle := false
	post(func() { idle = !tray.loading && !tray.again && tray.loadWait == nil })
	tray.dirtyMu.Lock()
	owed := !tray.dirty.empty()
	tray.dirtyMu.Unlock()
	return idle && !owed && !tray.loadPosted.Load()
}

func (s *countingTraySvc) counts() (map[int64]int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.folders), s.codes
}

// oldTrayUnread is the tray's unread total as it read it before: every
// account's inbox folders.
func oldTrayUnread(t *testing.T, svc *core.Service) int {
	t.Helper()
	ctx := context.Background()
	accs, err := svc.ListAccounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, acc := range accs {
		fs, err := svc.ListFolders(ctx, acc.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range fs {
			if f.Role == "inbox" {
				n += f.Unread
			}
		}
	}
	return n
}

// The tray reads at most once per trayLoadEvery whatever the burst of
// events, only for mail and its own settings, only the inbox count of the
// account an event names, and the sign-in codes only after new mail or on
// their timer; its unread total stays the old sum over every account.
func TestBackendTrayCoalescesReads(t *testing.T) {
	env := coretest.New(t, coretest.WithoutAutoSync())
	a := env.AddAccount(t, "alice@example.com")
	b := env.AddAccount(t, "bob@example.com")
	env.Deliver(t, a.ID, "INBOX", coretest.Msg("x@example.com", a.Email, "one", "1"))
	env.Deliver(t, b.ID, "INBOX", coretest.Msg("y@example.com", b.Email, "two", "2"))
	st, err := env.Svc.GetSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	st.UnreadInMenuBar = true
	if _, err := env.Svc.SetSettings(context.Background(), st); err != nil {
		t.Fatal(err)
	}

	var postMu sync.Mutex
	post := func(fn func()) { postMu.Lock(); defer postMu.Unlock(); fn() }
	svc := &countingTraySvc{Service: env.Svc}
	sink := &recordingSink{supported: true}
	tray := newBackendTray(svc, sink, "en", post, newStepClock(time.Now()), t.Logf, func(string) {}, func() {})
	load := newStepClock(time.Now())
	tray.loadClock = load
	t.Cleanup(tray.Close)
	post(tray.Start)
	if n, ok := sink.LastUnread(); !ok || n != 2 || n != oldTrayUnread(t, env.Svc) {
		t.Fatalf("initial unread = (%d, %v), want 2", n, ok)
	}
	folders, codes := svc.counts()
	if folders[a.ID] != 1 || folders[b.ID] != 1 || codes != 1 {
		t.Fatalf("initial reads: folders %v, codes %d", folders, codes)
	}

	// Events that change nothing the tray shows read nothing.
	for _, typ := range []string{events.LabelsChanged, events.SyncStarted, events.DraftsChanged, events.AddressBooksChanged, events.OutboxChanged} {
		tray.HandleEvent(events.Event{Type: typ, AccountID: a.ID})
	}
	load.Advance(trayLoadEvery)
	time.Sleep(50 * time.Millisecond)
	if f, c := svc.counts(); !maps.Equal(f, folders) || c != codes {
		t.Fatalf("events outside mail read: folders %v, codes %d", f, c)
	}

	post(func() { tray.lastFull = load.Now() }) // no full read due in this step: the steps advance load
	// A burst of one account's mail events within the interval: one read, of
	// that account only, after the interval.
	if err := env.Svc.SetFlags(context.Background(), firstMessage(t, env.Svc, a.ID), []string{`\Seen`}, nil); err != nil {
		t.Fatal(err)
	}
	for range 50 {
		tray.HandleEvent(events.Event{Type: events.MessagesChanged, AccountID: a.ID})
	}
	waitCond(t, "unread=1 after the burst", func() bool {
		load.Advance(trayLoadEvery)
		n, ok := sink.LastUnread()
		return ok && n == 1 && trayIdle(tray, post)
	})
	// At most a read at once and one at the interval's end.
	f, c := svc.counts()
	if f[a.ID] < 2 || f[a.ID] > 3 || f[b.ID] != 1 || c != codes {
		t.Fatalf("a burst on account %d read folders %v, codes %d", a.ID, f, c)
	}
	before := f
	if n, _ := sink.LastUnread(); n != oldTrayUnread(t, env.Svc) {
		t.Fatalf("unread %d, old sum %d", n, oldTrayUnread(t, env.Svc))
	}

	post(func() { tray.lastFull = load.Now() }) // no full read due in this step: the steps advance load
	// New mail reads the codes and its account's count; an event naming no
	// account (a security rescan request) reads nothing.
	env.Deliver(t, b.ID, "INBOX", coretest.Msg("z@example.com", b.Email, "three", "3"))
	tray.HandleEvent(events.Event{Type: events.MessageReceived, AccountID: b.ID})
	tray.HandleEvent(events.Event{Type: events.MessagesChanged})
	waitCond(t, "unread=2 after new mail", func() bool {
		load.Advance(trayLoadEvery)
		n, ok := sink.LastUnread()
		return ok && n == 2 && trayIdle(tray, post)
	})
	f, c = svc.counts()
	if f[a.ID] != before[a.ID] || f[b.ID] == before[b.ID] || f[b.ID] > before[b.ID]+2 || c == codes || c > codes+2 {
		t.Fatalf("new mail and an unnamed change read folders %v, codes %d", f, c)
	}
	if n, _ := sink.LastUnread(); n != oldTrayUnread(t, env.Svc) {
		t.Fatalf("unread %d, old sum %d", n, oldTrayUnread(t, env.Svc))
	}

	// A label change soon after new mail reads the codes again (the
	// classifier may have put the new mail under Codes), and no count.
	before, codes = svc.counts()
	tray.HandleEvent(events.Event{Type: events.LabelsChanged})
	waitCond(t, "codes read after a label change", func() bool {
		load.Advance(trayLoadEvery)
		_, c := svc.counts()
		return c > codes
	})
	if f, c := svc.counts(); !maps.Equal(f, before) || c != codes+1 {
		t.Fatalf("a label change read folders %v, codes %d (was %d)", f, c, codes)
	}

	// Events naming no account alone read nothing.
	before, codes = svc.counts()
	tray.HandleEvent(events.Event{Type: events.MessagesChanged})
	tray.HandleEvent(events.Event{Type: events.MessagesChanged, ThreadIDs: []int64{1}})
	load.Advance(trayLoadEvery)
	time.Sleep(50 * time.Millisecond)
	if f, c := svc.counts(); !maps.Equal(f, before) || c != codes {
		t.Fatalf("unnamed events read: folders %v, codes %d", f, c)
	}

	// A change whose event the bus dropped: once trayFullEvery has passed,
	// the next read reads every account, and the count is right again.
	if err := env.Svc.SetFlags(context.Background(), firstMessage(t, env.Svc, b.ID), []string{`\Seen`}, nil); err != nil {
		t.Fatal(err)
	}
	load.Advance(trayFullEvery)
	tray.HandleEvent(events.Event{Type: events.MessagesChanged, AccountID: a.ID})
	waitCond(t, "unread=1 after a full read", func() bool {
		load.Advance(trayLoadEvery)
		n, ok := sink.LastUnread()
		return ok && n == 1 && trayIdle(tray, post)
	})
	if f, _ := svc.counts(); f[b.ID] == before[b.ID] {
		t.Fatalf("the full read skipped account %d: folders %v", b.ID, f)
	}
	if n, _ := sink.LastUnread(); n != oldTrayUnread(t, env.Svc) {
		t.Fatalf("unread %d, old sum %d", n, oldTrayUnread(t, env.Svc))
	}

	// An account removed: a read of another account drops its count.
	if err := env.Svc.RemoveAccount(context.Background(), b.ID); err != nil {
		t.Fatal(err)
	}
	tray.HandleEvent(events.Event{Type: events.MessagesChanged, AccountID: a.ID})
	waitCond(t, "unread=0 without the removed account", func() bool {
		load.Advance(trayLoadEvery)
		n, ok := sink.LastUnread()
		return ok && n == 0 && trayIdle(tray, post)
	})
	if n := oldTrayUnread(t, env.Svc); n != 0 {
		t.Fatalf("old sum %d after the removal", n)
	}
	tray.dirtyMu.Lock()
	_, kept := tray.inbox[b.ID]
	tray.dirtyMu.Unlock()
	if kept {
		t.Fatalf("the removed account's count is kept: %v", tray.inbox)
	}

	// Its own settings: the badge follows UnreadInMenuBar.
	st.UnreadInMenuBar = false
	if _, err := env.Svc.SetSettings(context.Background(), st); err != nil {
		t.Fatal(err)
	}
	tray.HandleEvent(events.Event{Type: events.SettingsChanged})
	waitCond(t, "badge off", func() bool {
		load.Advance(trayLoadEvery)
		n, ok := sink.LastUnread()
		return ok && n == 0 && trayIdle(tray, post)
	})
}

func firstMessage(t *testing.T, svc *core.Service, accountID int64) []int64 {
	t.Helper()
	fs, err := svc.ListFolders(context.Background(), accountID)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range fs {
		if f.Role == "inbox" {
			p, err := svc.ListMessages(context.Background(), core.View{FolderID: f.ID}, "", 10)
			if err != nil || len(p.Items) == 0 {
				t.Fatalf("inbox of %d: %+v, %v", accountID, p, err)
			}
			return []int64{p.Items[0].ID}
		}
	}
	t.Fatalf("account %d has no inbox", accountID)
	return nil
}
