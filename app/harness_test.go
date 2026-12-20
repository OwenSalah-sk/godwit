package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"weak"

	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/mcpclients"
	"github.com/godwit-email/godwit/ownerlock"
	"github.com/godwit-email/godwit/rpcbind"
	"github.com/godwit-email/godwit/uiclient"
)

// harness runs an App in a headless Tester as the ui client of a backend
// serving a real coretest Service. Posted
// callbacks queue up and run only on the test goroutine (until, advance, click,
// typeText), as they would on the UI thread.
type harness struct {
	t       *testing.T
	env     *coretest.Env
	app     *App
	tt      *ui.Tester
	mounted bool // tt shows app, not closed yet
	plat    *fakePlatform
	clock   *fakeClock
	stop    context.CancelFunc // cancels the ctx the App was started with
	size    [2]int             // the window's, once resize set it; else 1280×820
	home    string             // where 接入 AI 应用 looks for the AI apps: never this computer's
	dev     bool

	sock     string           // the backend's data directory
	ui       *uiclient.Client // the App's connection
	notifier *MailNotifier    // the backend's
	received atomic.Int64     // MessageReceived events the backend's notifier took
	quits    atomic.Int32     // Deps.Quit calls

	mu    sync.Mutex
	queue []func()
	logs  []string // what the App logged

	win *ui.Context // tt's window, for inWindow
	// inWindow posts what the App posts into the window, where the next
	// frame runs it with no Bump of drain's, as the app's window does
	// (win.Update): for counting the work as it is outside the tests.
	inWindow bool
}

func newHarness(t *testing.T, setup ...func(*coretest.Env)) *harness {
	t.Helper()
	return newHarnessWith(t, nil, setup...)
}

// newHarnessWith is newHarness on an Env started with opts, as
// coretest.WithoutAutoSync for tests that need every sync to be their own.
func newHarnessWith(t *testing.T, opts []coretest.Option, setup ...func(*coretest.Env)) *harness {
	t.Helper()
	return newHarnessDev(t, false, opts, setup...)
}

// newDevHarness is newHarness on a development build (Deps.Dev).
func newDevHarness(t *testing.T, setup ...func(*coretest.Env)) *harness {
	t.Helper()
	return newHarnessDev(t, true, nil, setup...)
}

func newHarnessDev(t *testing.T, dev bool, opts []coretest.Option, setup ...func(*coretest.Env)) *harness {
	t.Helper()
	h := &harness{t: t, env: coretest.New(t, opts...), plat: &fakePlatform{}, clock: newFakeClock(), dev: dev}
	h.plat.svc = h.env.Svc
	h.plat.paintBody = func(v *fakeBodyView) {
		h.post(func() {
			h.app.BodyHeight(v, v.message, 24)
			live.Bump()
			h.app.BodyPainted(v, v.message)
			live.Bump()
		})
	}
	for _, s := range setup {
		s(h.env)
	}
	h.home = t.TempDir()
	h.serve()
	h.connectUI()
	t.Cleanup(func() { // before the Env's cleanup closes the Service
		h.unmount()
		h.app.Close()
		h.stop()
		h.ui.Close()
		// Let the Tester go: since MyGo 0.9.1 each one owns a text system
		// (egoist/mygo#1730), and something still holds the harness after the
		// test, which kept every Tester's atlases and buffers alive.
		h.tt = nil
	})
	return h
}

// connectUI makes and starts the App, over a new ui connection.
func (h *harness) connectUI() {
	h.t.Helper()
	cl, err := uiclient.Dial(h.sock, "")
	if err != nil {
		h.t.Fatal(err)
	}
	h.ui = cl
	h.app = New(Deps{Svc: cl, Platform: h.plat, Post: h.post, Clock: h.clock, SystemLanguage: "zh-CN", Logf: h.logf, Dev: h.dev,
		Quit: func() { h.quits.Add(1) }})
	h.app.mcpEnv = func() (mcpclients.Env, error) {
		return mcpclients.Env{Home: h.home, OS: "darwin", Temp: h.home, Run: func(string, ...string) error { return nil }}, nil
	}
	h.mount()
	ctx, stop := context.WithCancel(context.Background())
	h.stop = stop
	h.app.Start(ctx)
}

// mount shows h.app in a new Tester, h.tt.
func (h *harness) mount() {
	h.tt = ui.NewTester(func() { h.win = ui.Current(); h.app.View() }, 1280, 820)
	h.mounted = true
}

// unmount closes the App's Tester: left open, the view's bindings of
// live's revision, which outlasts it, would be made anew in a window
// drawing no frames, its styles never freed, at every Bump of every test
// after; and it would keep the App.
func (h *harness) unmount() {
	if h.mounted {
		h.mounted = false
		h.tt.Close()
	}
}

// newTester is ui.NewTester for a test, closed as it ends, for the reason
// unmount says.
func newTester(t testing.TB, view func(), w, ht float32) *ui.Tester {
	tt := ui.NewTester(view, w, ht)
	t.Cleanup(tt.Close)
	return tt
}

// dropUI closes the App and its ui connection, as the UI process exiting;
// connectUI brings a new one.
func (h *harness) dropUI() {
	h.unmount()
	h.app.Close()
	h.stop()
	h.ui.Close()
}

// serve runs a backend on the Env: the Local API socket, in a short
// directory for the Unix socket path limit, and the backend's notifier,
// showing notifications on the fake platform.
func (h *harness) serve() {
	t := h.t
	dir, err := os.MkdirTemp("", "gw")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	release, err := ownerlock.Acquire(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { release() })
	srv, err := rpcbind.ListenWith(dir, h.env.Svc, rpcbind.ListenOptions{Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve(context.Background())
	t.Cleanup(func() { srv.Close() })

	n := NewMailNotifier(MailNotifierDeps{Svc: h.env.Svc, Sink: h.plat, Clock: h.clock, Foreground: h.env.Svc.UIForeground, Logf: h.logf})
	h.notifier = n
	ch, unsub := h.env.Svc.Subscribe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ev := range ch {
			n.HandleEvent(ev)
			if ev.Type == events.MessageReceived {
				h.received.Add(1)
			}
		}
	}()
	t.Cleanup(func() {
		unsub()
		<-done
		n.Close()
	})
	h.sock = dir
}

func (h *harness) logf(format string, args ...any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.logs = append(h.logs, fmt.Sprintf(format, args...))
}

func (h *harness) logged() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.logs)
}

func (h *harness) post(f func()) {
	h.mu.Lock()
	h.queue = append(h.queue, f)
	h.mu.Unlock()
}

// drain runs posted callbacks, including ones they post, and reports whether
// any ran. Each batch Bumps after it, as the app's own posts (live.Post) do:
// what a test posts itself changes state too.
func (h *harness) drain() bool {
	ran := false
	for {
		h.mu.Lock()
		q := h.queue
		h.queue = nil
		h.mu.Unlock()
		if len(q) == 0 {
			return ran
		}
		if h.inWindow {
			for _, f := range q {
				h.win.Post(f)
			}
			return true // they run in the next frame
		}
		for _, f := range q {
			f()
		}
		live.Bump()
		ran = true
	}
}

// until drains the queue and renders frames until cond holds, failing after 10 real seconds.
func (h *harness) until(desc string, cond func() bool) {
	h.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		h.drain()
		h.tt.Frame()
		h.tt.Advance(time.Second / 60)
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("timed out waiting for %s; texts %q", desc, h.tt.Texts())
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// queued waits until at least n callbacks are posted and not yet drained,
// failing after 10 real seconds.
func (h *harness) queued(desc string, n int) {
	h.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		h.mu.Lock()
		got := len(h.queue)
		h.mu.Unlock()
		if got >= n {
			return
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("timed out waiting for %s to be posted", desc)
		}
		time.Sleep(time.Millisecond)
	}
}

// advance moves the fake clock, fires due timers, then drains the queue.
func (h *harness) advance(d time.Duration) {
	h.clock.advance(d)
	h.drain()
	h.tt.Frame()
}

// doubleClick double-clicks the middle of the element showing label: the
// Tester counts no two clicks as a double one by their timing.
func (h *harness) doubleClick(label string) {
	h.t.Helper()
	h.until(fmt.Sprintf("an element %q", label), func() bool { _, ok := h.tt.Find(label); return ok })
	r, _ := h.tt.Find(label)
	for clicks := 1; clicks <= 2; clicks++ {
		h.tt.PressButton(r.Center(), 0, clicks)
		h.tt.ReleaseButton(r.Center(), 0)
	}
	h.drain()
	h.tt.Frame()
}

// navigate goes to r, as the app's own handlers do: the view follows.
func (h *harness) navigate(r Route) {
	h.app.navigate(r)
	live.Bump()
}

// pt is the point (x, y), for the Tester's pointer.
func pt(x, y float32) ui.Point { return ui.Point{X: x, Y: y} }

// standIns are the web views the tests' windows show, by their stand-in's
// label: the Tester places no fake web view, so kit shows a box for each.
var standIns sync.Map

func standIn(v ui.NativeWebView) ui.Element {
	label, mine := kit.StandInLabel(v), &standInOf{v}
	standIns.Store(label, mine)
	// A view gone keeps nothing of its test alive; the view shown again elsewhere stays.
	ui.OnCleanup(func() { standIns.CompareAndDelete(label, mine) })
	return kit.StandIn(v)
}

// standInOf is a stand-in's entry in standIns: its own, so the one it gave
// way to is not forgotten with it.
type standInOf struct{ v ui.NativeWebView }

// webViewAt is the web view tt shows at p, nil for none.
func webViewAt(tt *ui.Tester, p ui.Point) ui.NativeWebView {
	var got ui.NativeWebView
	standIns.Range(func(label, v any) bool {
		if r, ok := tt.Find(label.(string)); ok && r.Contains(p) {
			got = v.(*standInOf).v
			return false
		}
		return true
	})
	return got
}

// resize makes the window w×ht DIPs.
func (h *harness) resize(w, ht int) {
	h.size = [2]int{w, ht}
	h.tt.Resize(float32(w), float32(ht))
	h.tt.Frame()
}

func (h *harness) see(text string) {
	h.t.Helper()
	h.until(fmt.Sprintf("text %q", text), func() bool { return h.tt.HasText(text) })
}

// enabled is whether the element showing label is there and not disabled:
// a disabled button drops a click without tt.Click returning an error.
func (h *harness) enabled(label string) bool {
	r, ok := h.tt.Find(label)
	if !ok {
		return false
	}
	cx, cy := r.X+r.W/2, r.Y+r.H/2
	for _, a := range h.tt.AccessAll() {
		if a.Disabled && a.Name == label && a.Bounds.Contains(ui.Point{X: cx, Y: cy}) {
			return false
		}
	}
	return true
}

// clickEnabled is click on a control that stays disabled until a read lands
// (a dialog's confirm before what it names has loaded): it waits for it to
// be enabled, where click would send a click the control drops. click
// itself does not wait, so a test can click a disabled control on purpose.
func (h *harness) clickEnabled(label string) {
	h.t.Helper()
	h.until(fmt.Sprintf("an enabled element %q", label), func() bool { return h.enabled(label) })
	h.click(label)
}

// click waits for an element whose text or label is exactly label (see
// matches a part of a text, as "m1" in "test / m1"), scrolls it into the
// window, then clicks it.
func (h *harness) click(label string) {
	h.t.Helper()
	if slices.Contains(h.tt.Menu(), label) { // a select's options are the system menu's items
		if err := h.tt.ChooseMenuItem(label); err != nil {
			h.t.Fatal(err)
		}
		h.drain()
		h.tt.Frame()
		return
	}
	h.until(fmt.Sprintf("an element %q", label), func() bool { _, ok := h.tt.Find(label); return ok })
	// Out of the panel (inset 8 from the window's bottom), or clipped to nothing by a scroller: scroll it to the middle.
	if r, _ := h.tt.Find(label); r.Y < 0 || r.Y+r.H > 820-8 || r.H == 0 {
		h.tt.Scroll(ui.Point{X: 900, Y: 400}, 0, r.Y-400)
		h.tt.Frame()
	}
	// Something passing over it (a sheet or dialog still animating in or out)
	// can take the input for a few frames: retry until it is the target, so
	// only an element that stays covered fails.
	deadline := time.Now().Add(10 * time.Second)
	for tries := 0; ; tries++ {
		err := h.tt.Click(label)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			h.t.Fatal(err)
		}
		if tries == 30 { // still covered, as by a dialog's head over its scrolled body: scroll it to the middle
			if r, ok := h.tt.Find(label); ok {
				w, ht := h.windowSize()
				h.tt.Scroll(pt(w/2, ht/2), 0, r.Y-ht/2)
			}
		}
		h.drain()
		h.tt.Frame()
		h.tt.Advance(time.Second / 60)
		time.Sleep(2 * time.Millisecond)
	}
	h.drain()
	h.tt.Frame()
}

func (h *harness) typeText(s string) {
	h.tt.Type(s)
	h.drain()
	h.tt.Frame()
}

// fakeClock fires AfterFunc callbacks only from advance, in due order.
type fakeClock struct {
	mu      sync.Mutex
	now     time.Time
	timers  []*fakeTimer
	onAfter func(time.Duration)
}

type fakeTimer struct {
	at      time.Time
	f       func()
	stopped bool
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 10, 9, 9, 0, 0, 0, time.Local)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) AfterFunc(d time.Duration, f func()) func() bool {
	c.mu.Lock()
	tm := &fakeTimer{at: c.now.Add(d), f: f}
	c.timers = append(c.timers, tm)
	on := c.onAfter
	c.mu.Unlock()
	if on != nil {
		on(d)
	}
	return func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		was := !tm.stopped && slices.Contains(c.timers, tm)
		tm.stopped = true
		return was
	}
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	var due []*fakeTimer
	c.timers = slices.DeleteFunc(c.timers, func(tm *fakeTimer) bool {
		if tm.stopped || !tm.at.After(c.now) {
			if !tm.stopped {
				due = append(due, tm)
			}
			return true
		}
		return false
	})
	c.mu.Unlock()
	slices.SortStableFunc(due, func(a, b *fakeTimer) int { return a.at.Compare(b.at) })
	for _, tm := range due {
		tm.f()
	}
}

// fakePlatform records every call; dialogs return the preset answers.
type fakePlatform struct {
	mu           sync.Mutex
	calls        []string
	notes        []Notification
	noCodeBanner bool   // the mail notifier's sink has no sign-in code banner
	latest       string // LatestVersion's answer
	autoUpdates  bool   // UpdatesInstallThemselves' answer
	gh           bool   // the GitHub CLI is signed in
	starred      bool
	login        bool     // SetOpenAtLogin's last request
	loginOff     bool     // the user turned the login item off in the system
	loginErr     error    // SetOpenAtLogin's error
	files        []string // OpenFiles
	dir          string   // OpenDirectory
	savePath     string   // SaveFile
	supported    bool     // NotificationsSupported
	notifyErr    error    // Notify
	onNotify     func(Notification)
	tempDir      string
	openErr      error // OpenURL's

	dataDir   string // DataDir
	customDir bool

	views     map[int64]*fakeBodyView // the body pages open, by message
	onNewView func(message int64)     // runs inside NewBodyView, as the event loop may run there
	paintBody func(*fakeBodyView)     // switch tests can hold the page's first frame
	viewErr   error                   // NewBodyView's error

	composing map[int64]bool // the drafts whose compose window is open (ComposeOpen)

	svc *core.Service // what the fake signature page saves to
	sig *fakeSigView  // the signature page, once made
}

// fakeSigView stands for the signature page: the account it shows and
// its edit not saved yet (the page's debounce is the page's own test).
type fakeSigView struct {
	ui.NativeWebView
	shown int64
	dirty *string
	mute  bool       // flushes get no answer yet: held keeps the last one's
	held  func(bool) // the flush waiting while mute
	dead  bool       // the page never ran: flushes answer ok at once, as webui.Signature does
}

// NewSignatureView records "NewSignatureView" and makes the fake page;
// show records "ShowSignature <id>" and, as the page does, saves the
// shown signature's edit first; flush saves it and answers; close records
// "CloseSignatureView".
func (p *fakePlatform) NewSignatureView() (ui.NativeWebView, func(int64), func(func(bool)), func(), error) {
	p.record("NewSignatureView")
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.sig != nil {
		panic("a second signature page")
	}
	v := &fakeSigView{}
	p.sig = v
	save := func() bool {
		p.mu.Lock()
		id, d := v.shown, v.dirty
		v.dirty = nil
		p.mu.Unlock()
		if d == nil {
			return true
		}
		html := core.SignatureHTMLPrefix + *d
		_, err := p.svc.UpdateSignature(context.Background(), id, core.SignaturePatch{HTML: &html})
		return err == nil
	}
	return v, func(id int64) {
			p.record("ShowSignature", id)
			save()
			p.mu.Lock()
			v.shown = id
			p.mu.Unlock()
		}, func(done func(bool)) {
			p.record("FlushSignature")
			p.mu.Lock()
			mute, dead := v.mute, v.dead
			if mute && !dead {
				v.held = done
			}
			p.mu.Unlock()
			switch {
			case dead:
				done(true)
			case !mute:
				done(save())
			}
		}, func() { p.record("CloseSignatureView") }, nil
}

// sigAnswer answers the flush held while muted.
func (p *fakePlatform) sigAnswer(ok bool) {
	p.mu.Lock()
	done := p.sig.held
	p.mu.Unlock()
	done(ok)
}

// sigDead makes the signature page one that never ran.
func (p *fakePlatform) sigDead() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sig.dead = true
}

// sigType is the user typing html into the signature page.
func (p *fakePlatform) sigType(html string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sig.dirty = &html
}

// sigMute makes the signature page stop answering flushes.
func (p *fakePlatform) sigMute() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sig.mute = true
}

// sigShown is the signature the signature page shows; 0 for none.
func (p *fakePlatform) sigShown() int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.sig == nil {
		return 0
	}
	return p.sig.shown
}

// fakeBodyView stands for a reader page's *mygo.WebView, bound to message.
type fakeBodyView struct {
	ui.NativeWebView
	message      int64
	closed       bool
	discarded    bool // the physical renderer was not fit for reuse
	translations map[string]string
	glass        bodyGlass // the last BodyGlass
	pans         [][3]int  // each BodyPan's x, y, dx
}

// NewBodyView records "NewBodyView <message>" and makes a fake page;
// closing it records "CloseBodyView <message>". A second close fails the
// test, as would a second page for one message.
func (p *fakePlatform) NewBodyView(message int64, _ *core.Message) (ui.NativeWebView, func(bool), error) {
	p.record("NewBodyView", message)
	if f := p.onNewView; f != nil {
		f(message)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.viewErr != nil {
		return nil, nil, p.viewErr
	}
	if p.views == nil {
		p.views = map[int64]*fakeBodyView{}
	}
	if p.views[message] != nil {
		panic(fmt.Sprintf("a second body page for message %d", message))
	}
	v := &fakeBodyView{message: message}
	p.views[message] = v
	if p.paintBody != nil {
		p.paintBody(v)
	}
	return v, func(reuse bool) {
		v.discarded = !reuse
		p.record("CloseBodyView", message)
		p.mu.Lock()
		defer p.mu.Unlock()
		if v.closed {
			panic(fmt.Sprintf("message %d's body page closed twice", message))
		}
		v.closed = true
		delete(p.views, message)
	}, nil
}

func (p *fakePlatform) ReloadImages(message int64, manual bool) {
	p.record("ReloadImages", message, manual)
}

func (p *fakePlatform) BodyGlass(view ui.NativeWebView, top, bottom BodyGlassRect) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if v, ok := view.(*fakeBodyView); ok {
		v.glass = bodyGlass{top: top, bottom: bottom}
	}
}

func (p *fakePlatform) BodyPan(view ui.NativeWebView, x, y, dx int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if v, ok := view.(*fakeBodyView); ok {
		v.pans = append(v.pans, [3]int{x, y, dx})
	}
}

func (p *fakePlatform) TranslateBody(message int64, texts map[string]string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if v := p.views[message]; v != nil {
		v.translations = texts
	}
}

func (p *fakePlatform) Print(message int64) {
	p.record("Print", fmt.Sprint(message))
}

// view is message's open body page, or nil.
func (p *fakePlatform) view(message int64) *fakeBodyView {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.views[message]
}

// openViews is how many body pages are open.
func (p *fakePlatform) openViews() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.views)
}

func (p *fakePlatform) record(name string, args ...any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, strings.TrimSpace(fmt.Sprintln(append([]any{name}, args...)...)))
}

// Calls returns the recorded calls, e.g. "OpenURL https://x", "SetOpenAtLogin true".
func (p *fakePlatform) Calls() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.calls)
}

func (p *fakePlatform) OpenURL(url string) error {
	p.record("OpenURL", url)
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.openErr
}
func (p *fakePlatform) OpenPath(path string) error { p.record("OpenPath", path); return nil }
func (p *fakePlatform) TypeIcon(string, int) ([]byte, error) {
	return nil, errors.New("no type icons")
}
func (p *fakePlatform) OpenFiles(multiple bool) ([]string, error) {
	p.record("OpenFiles", multiple)
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.files), nil
}
func (p *fakePlatform) OpenImage() (string, error) {
	p.record("OpenImage")
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.files) > 0 {
		return p.files[0], nil
	}
	return "", nil
}
func (p *fakePlatform) OpenDirectory() (string, error) {
	p.record("OpenDirectory")
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.dir, nil
}
func (p *fakePlatform) SaveFile(defaultName string) (string, error) {
	p.record("SaveFile", defaultName)
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.savePath, nil
}
func (p *fakePlatform) Notify(n Notification) error {
	p.record("Notify", n.ID)
	p.mu.Lock()
	p.notes = append(p.notes, n)
	err, on := p.notifyErr, p.onNotify
	p.mu.Unlock()
	if on != nil {
		on(n)
	}
	return err
}
func (p *fakePlatform) SignInCodeBannerSupported() bool { return !p.noCodeBanner }
func (p *fakePlatform) NewBirdView() (ui.NativeWebView, func(), error) {
	p.record("NewBirdView")
	return nil, nil, errors.New("no web views here") // the About page shows the logo
}
func (p *fakePlatform) CheckForUpdates() { p.record("CheckForUpdates") }
func (p *fakePlatform) RepoStarred(context.Context) (bool, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.starred, p.gh
}
func (p *fakePlatform) StarRepo(context.Context) error {
	p.record("StarRepo")
	p.mu.Lock()
	defer p.mu.Unlock()
	p.starred = true
	return nil
}
func (p *fakePlatform) LatestVersion(context.Context) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.latest, nil
}
func (p *fakePlatform) UpdatesInstallThemselves() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.autoUpdates
}
func (p *fakePlatform) Notes() []Notification {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.notes)
}
func (p *fakePlatform) NotificationsSupported() bool {
	p.record("NotificationsSupported")
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.supported
}
func (p *fakePlatform) SetOpenAtLogin(on bool) error {
	p.record("SetOpenAtLogin", on)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.login = on
	return p.loginErr
}
func (p *fakePlatform) OpenAtLogin() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.login && !p.loginOff
}
func (p *fakePlatform) DataDir() (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.dataDir, p.customDir
}
func (p *fakePlatform) SetAppUnread(n int)          { p.record("SetAppUnread", n) }
func (p *fakePlatform) ShowWindow()                 { p.record("ShowWindow") }
func (p *fakePlatform) SetThemeSource(theme string) { p.record("SetThemeSource", theme) }
func (p *fakePlatform) TempDir() string {
	p.record("TempDir")
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.tempDir
}
func (p *fakePlatform) ComposeOpen(id int64) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.composing[id]
}
func (p *fakePlatform) setComposeOpen(id int64, on bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.composing == nil {
		p.composing = map[int64]bool{}
	}
	p.composing[id] = on
}
func (p *fakePlatform) OpenCompose(draftID int64)        { p.record("OpenCompose", draftID) }
func (p *fakePlatform) SettingsChanged(st core.Settings) { p.record("SettingsChanged", st.Theme) }
func (p *fakePlatform) DraftDeleted(id int64)            { p.record("DraftDeleted", id) }
func (p *fakePlatform) DraftChanged(id int64)            { p.record("DraftChanged", id) }

// TestHarnessReleasesApp: once a test is over nothing keeps its App, so a
// worker running hundreds of UI tests does not grow by every one of them.
// The last test's may stay until the next one: something of MyGo's holds
// it (not found; it does not grow).
func TestHarnessReleasesApp(t *testing.T) {
	var apps []weak.Pointer[App]
	for range 3 {
		t.Run("app", func(t *testing.T) {
			h, _ := withAccount(t)
			apps = append(apps, weak.Make(h.app))
		})
	}
	runtime.GC()
	runtime.GC()
	for i, w := range apps[:len(apps)-1] {
		if w.Value() != nil {
			t.Errorf("app %d is still alive after its test", i)
		}
	}
}
