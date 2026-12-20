package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"maps"
	"math"
	"net/mail"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/ai"
	gomail "github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// reader shows the thread the route names, or only its message when the
// route names one: older read messages fold to a line, unread ones and the
// newest open. It is the pane, which stays, and the session it shows,
// which a switch replaces whole (on). All its state lives on the UI thread.
type reader struct {
	*readerPane
	*session
}

// readerPane is what the reading pane keeps whichever thread it shows.
type readerPane struct {
	p *mailPage

	read latest // the thread's read: the one shown again, or the one to switch to
	// next is the thread being read to replace the one shown (switching):
	// what shows stays until it is read, rather than a blank pane between
	// (#667). Zero while none is.
	next [2]int64
	// prev is the thread shown before the switch, still drawn while the
	// new one's newest body builds unseen under it, until its first frame.
	prev   *session
	visits uint64 // the sessions it has shown, numbering each (session.visit)

	ai        map[int64]*msgAI         // by message; kept across switches so a summary runs once
	skills    fetch[[]core.SkillInfo]  // the skill menu: skills on messages but summarize and translate
	actions   fetch[[]core.ActionInfo] // and plugin actions on messages
	barBottom float32                  // the floating reply bar's height as the last frame laid it out: the messages end above it
	pane      ui.Rect                  // the messages' scroll box as the last frame laid it out, in the window: the bars float at its top and bottom

	getThread  func(ctx context.Context, id int64) (core.Thread, error)                       // tests wrap it
	getMessage func(ctx context.Context, id int64, remote bool) (core.Message, error)         // tests wrap it
	getAvatar  func(context.Context, int64, bool) (core.Avatar, error)                        // tests wrap it
	runSkill   func(ctx context.Context, name string, t core.Target) (<-chan ai.Event, error) // tests wrap it
	cardsFn    func(ctx context.Context, messageID int64) ([]core.Card, error)                // tests wrap it
	tagsFn     func(ctx context.Context, messageID int64) ([]core.Tag, error)
	quickFn    func(ctx context.Context, messageID int64) ([]core.QuickReply, error) // tests wrap it
	gistFn     func(ctx context.Context, messageID int64) (string, error)            // tests wrap it
	skillsFn   func(ctx context.Context) ([]core.SkillInfo, error)                   // tests wrap it
	actionsFn  func(ctx context.Context, kind string) ([]core.ActionInfo, error)     // tests wrap it

	openThread func(ctx context.Context, threadID, messageID int64) (core.OpenedThread, error) // tests wrap it
	deadlineFn func(ctx context.Context, threadID int64) (core.ReaderDeadline, error)          // tests wrap it
	// seed is the body an open read with its thread (OpenThread), for
	// loadBody to take instead of reading it again; set only while the
	// open's result is applied.
	seed *core.OpenedThread
	pre  prefetchState // the next and previous rows' opens, read ahead (reader_prefetch.go)
	// suppressSummary is the [ThreadID, MessageID] of the next session opened
	// programmatically (core.OpenMessage / godwit://message) so automatic AI
	// summaries and quick replies do not run on initial display.
	suppressSummary [2]int64
}

// session is the thread, or message, the pane shows: from the route naming
// it until another replaces it. Dropping it drops all of it, and what was
// started for it lands nowhere once it is closed or no longer the one shown
// (reader.has).
type session struct {
	closed bool   // replaced or gone: its pages are closed
	visit  uint64 // its number in the pane: what outlives it tells it by this, not holding it

	key [2]int64        // the route's ThreadID and MessageID shown
	why core.ViewReason // why it is in the view shown
	// noAutoSummary suppresses automatic AI summaries, gists and quick replies
	// on initial display when opened programmatically (OpenMessage / godwit://message).
	noAutoSummary bool

	deadline  *core.Deadline // its 回复日期 in effect, nil for none
	unreplied bool           // its 回复状态 is 未回复: with no date, the 等你处理 line offers 设回复日期
	awaited   bool           // its 回复状态 is 等待回复, for waitDays since the user's mail
	waitDays  int

	// entered is whether the thread's parts were drawn: a part that comes
	// after enters with its motion; the thread itself comes at once (#667).
	entered bool
	loaded  bool
	loadErr error // a thread that could not be opened shows Retry instead of a blank pane
	subject string
	msgs    []core.MessageSummary // oldest first
	// threadIDs are every message of the thread, msgs or not (a route to one
	// message shows only it, and a message in several folders shows once):
	// what label changes apply to.
	threadIDs    []int64
	thread       core.Thread         // as last read: its copies read with what shows
	programReply programReply        // the newest reply a program drafted for it, for the reply bar
	labels       []core.AppliedLabel // the thread's
	open         map[int64]bool      // messages shown in full
	focus        int64               // the message last expanded, or whose page took ⌘S/⌘P: what save and print act on while it is open
	historyShown bool                // the thread's history (its messages before the newest it keeps in sight) shown: a history card clicked
	historyOpen  map[int64]bool      // folded messages shown though the history is collapsed: ones the reader folded
	revealID     int64               // a message to scroll to once it is laid out (a digest's source); 0 for none
	bodies       map[int64]*msgBody
	scroll       *ui.ScrollState // the messages' scrolling: the wheel and touchpad over a body's page scroll it (ScrollToContainer); nil until drawn
	headerH      float32         // the expanded top header's height (at scroll 0): the scroll keeps a compensating spacer so collapsing never jitters
	barTop       float32         // the collapsing top header's current height (headerH down to 44)
	replyCard    ui.Rect         // the floating reply card's bounds in the window, for BodyGlass
	replyRadius  float32         // the floating reply card's corner radius (Radius.X2l)

	aiCtx          context.Context    // its AI work; nil until some starts, cancelled as it goes (stopAI)
	aiStop         context.CancelFunc // cancels aiCtx
	egress         egressAsk          // the action waiting for egress approval
	egressDlg      bool               // its dialog shows
	unsubAsk       int64              // the message whose one-click unsubscribe waits to be confirmed
	unsubDlg       bool               // its dialog shows
	attConflict    attConflictAsk     // batch attachment save waiting on same-name conflict choice
	attConflictDlg bool               // its dialog shows
	detailsOpen    bool               // the recipients' details popover shows
	detailsID      int64              // which message's details popover is open
	replyAsk       string             // the reply bar's question to Wit, until it is asked
	copiedCard     string             // the card button that just copied (message/plugin/button), shown as Copied for a moment
}

// newSession starts the session of thread k.
func (p *readerPane) newSession(k [2]int64) *session {
	p.visits++
	noAuto := k[0] != 0 && p.suppressSummary == k
	if k[0] != 0 {
		p.suppressSummary = [2]int64{}
	}
	return &session{visit: p.visits, key: k, noAutoSummary: noAuto, open: map[int64]bool{}, historyOpen: map[int64]bool{}, bodies: map[int64]*msgBody{}}
}

// close closes the session's pages and drops what it has under way.
func (s *session) close() {
	s.closed = true
	for _, b := range s.bodies {
		b.drop()
	}
}

// on is a reader of r's pane showing s: the thread kept from before a
// switch, for its drawing and its pages' calls.
func (r *reader) on(s *session) *reader { return &reader{r.readerPane, s} }

// has reports whether s is the session r shows and is still open: what was
// started for it lands only then.
func (r *reader) has(s *session) bool { return r.session == s && !s.closed }

// msgBody is a message read in full, for its header, notices and
// attachments; its body shows in a page of its own (Platform.NewBodyView)
// while the message is expanded.
type msgBody struct {
	msg   core.Message
	cut   bool   // the page's body is only the start (ReaderBody.Cut, told by BodyBuilt)
	read  latest // reading it; a read again (a same-message folder move) drops the one before
	ready bool
	err   error // the last read, or making the page, failed; a retry reads again

	view         ui.NativeWebView // bound to this body until release
	close        func(reuse bool)
	height       int       // CSS px; -1 until the page reports (an empty body can be 0)
	painted      bool      // this binding's document has had a paint opportunity
	staged       bool      // a previous native frame placed this binding at a measured body size
	printPending bool      // print this binding only after its own document is ready
	stopPaint    func()    // cancels the unresponsive page watchdog
	glass        bodyGlass // what the frosted header and floating reply card cover of the page, as last told it (BodyGlass)
	glassSet     bool      // whether glass has been sent since the page last reported its height
	pan          float32   // the part of a pixel of sideways scrolling the page has yet to get (panBody)
	translation  *aiRun    // the translated text currently displayed by the page

	manualImages  bool  // only the user's 加载 choice for this message, kept across rebinds
	trusted       bool  // core permits automatic loading (ImagesAllowed), never a manual grant
	remote        bool  // the page's last built body includes remote images
	imagesLoading bool  // a reload has been requested for the bound page
	imageErr      error // the requested reload failed; offer a retry with the same policy
	// imgFailed counts failed image loads; offer a retry when no remote image is blocked.
	imgFailed int

	timing bodyTiming // how long the body took to show (GODWIT_READER_TIMING)

	// shown: the page painted (or failed, or the wait for it ended) since
	// the body was read; onPaint are the calls that wait for that
	// (whenPainted), so they never queue before the body's read.
	shown     bool
	onPaint   []func()
	paintWait func() // stops sideCallsWait's timer
	// allowed is ImagesAllowed as read with the body; allowedFresh while
	// no avatar read has used it yet: the avatar then asks no second time.
	allowed, allowedFresh bool

	openpgp openpgpState // what the user's gpg said of it (reader_openpgp.go)

	unsub     core.Unsubscribe // how it unsubscribes, by its headers; none until asked
	unsubbing bool             // its unsubscribe is under way
	attSel    map[int64]bool   // selected attachment IDs for batch save

	senderAvatar
}

func newReader(p *mailPage) *reader {
	r := &reader{readerPane: &readerPane{p: p, ai: map[int64]*msgAI{},
		getThread: p.a.svc.GetThread, openThread: p.a.svc.OpenThread, deadlineFn: p.a.svc.ThreadDeadline, getMessage: p.a.svc.GetMessageLazyImages, getAvatar: p.a.svc.SenderAvatar, runSkill: p.a.svc.RunSkill,
		cardsFn: p.a.svc.PluginCards, tagsFn: p.a.svc.PluginTags, quickFn: p.a.svc.QuickReplies, gistFn: p.a.svc.MessageGist, skillsFn: p.a.svc.ListSkills, actionsFn: p.a.svc.ListActions}}
	r.session = r.newSession([2]int64{})
	return r
}

func isSeen(m core.MessageSummary) bool { return slices.Contains(m.Flags, `\Seen`) }

// sync follows the route: another thread or message is read afresh; with
// reread the one shown is read again (new messages, flags), keeping what
// is open.
func (r *reader) sync(reread bool) {
	a := r.p.a
	k := [2]int64{a.route.ThreadID, a.route.MessageID}
	if a.route.Page != PageMail {
		k = [2]int64{}
	}
	if k[0] == 0 {
		r.dropPrefetched() // the user left the reader: its neighbours' opens are not wanted
	}
	switch {
	case r.prev != nil && k == r.prev.key:
		// Back to the thread still on screen: abandon only the unseen work.
		r.next = [2]int64{}
		r.read.Stop()
		r.stopAI()
		r.session.close()
		r.session, r.prev = r.prev, nil
		if k[0] != 0 && r.suppressSummary == k {
			r.session.noAutoSummary = true
		}
		if k[0] != 0 {
			r.suppressSummary = [2]int64{}
		}
		r.visits++
		r.visit, r.aiCtx, r.aiStop = r.visits, nil, nil // the previous visit's fetches were cancelled
		for id := range r.open {
			r.expand(id)
		}
	case k == r.key && r.next != [2]int64{}: // back to the one shown before the switch was read
		r.next = [2]int64{}
		r.read.Stop() // drops the switch's read
		if !reread {
			return
		}
	case k != r.key && (k[0] == 0 || len(r.msgs) == 0):
		r.next = [2]int64{}
		r.dropPrev()
		r.reset(k)
	case k != r.key:
		// Another thread: the one shown stays until it is read, and is
		// replaced at once then (load). A switch while one is under way
		// replaces it: its read is dropped.
		if k != r.next || reread {
			if k != r.next {
				r.read.Stop() // do not finish querying an intermediate selection
			}
			r.next = k
			r.load(k)
		}
		return
	case !reread:
		return
	}
	if k[0] != 0 {
		r.load(k)
	}
	if r.loaded || k[0] == 0 { // a thread opening reads why once its body shows (load)
		r.loadWhy()
	}
}

// reset closes the session shown and starts thread k's, at its top.
func (r *reader) reset(k [2]int64) {
	r.stopAI()
	r.session.close()
	r.session = r.newSession(k)
}

// retire keeps the last visible thread, not an intermediate selection.
func (r *reader) retire(k [2]int64) {
	if r.prev == nil {
		r.stopAI()
		r.prev, r.session = r.session, r.newSession(k)
	} else {
		r.reset(k)
	}
}

// dropPrev closes the thread kept from before a switch, if any.
func (r *reader) dropPrev() {
	if r.prev != nil {
		r.prev.close()
		r.prev = nil
	}
}

func (r *reader) waiting() bool {
	if r.next != [2]int64{} { // a newer selection is still being read
		return true
	}
	m, ok := r.last()
	if !ok || !r.open[m.ID] {
		return false
	}
	b := r.bodies[m.ID]
	return b != nil && b.err == nil && (!b.painted || !b.staged)
}

// load reads thread k: the one shown again, or the one to switch to
// (r.next), which replaces what shows once read. A thread opening (a switch,
// or a session not yet loaded) is read in one call, its newest or routed
// message's body with it (OpenThread), or taken from the prefetched opens;
// what shows beside the body is read once the body has painted. A thread
// read again (an event) reads only the thread and its labels.
func (r *reader) load(k [2]int64) {
	a, s, get := r.p.a, r.session, r.getThread
	route := k
	opening := r.next == k || !r.loaded
	// Only two routes into the same thread can transfer a live page.
	checkTransfer := r.next == k && (r.key[0] == k[0] || r.prev != nil && r.prev.key[0] == k[0])
	var transferID int64
	var transferTrusted bool
	var th core.Thread
	var labels map[int64][]core.AppliedLabel
	var opened *core.OpenedThread
	read := func(ctx context.Context) (err error) {
		if th, err = get(ctx, k[0]); err != nil {
			return err
		}
		if k[1] != 0 && !slices.ContainsFunc(th.Messages, func(m core.MessageSummary) bool { return m.ID == k[1] }) {
			m, err := a.svc.GetMessageLazyImages(ctx, k[1], false)
			if err != nil {
				return err
			}
			k[1] = m.ID // merged into another message since the route was set (ADR 0034)
		}
		if checkTransfer && len(th.Messages) > 0 {
			id := cmp.Or(k[1], th.Messages[len(th.Messages)-1].ID)
			if allowed, err := a.svc.ImagesAllowed(ctx, id); err == nil {
				transferID, transferTrusted = id, allowed
			}
		}
		labels, err = a.svc.ThreadLabels(ctx, []int64{k[0]})
		return err
	}
	if opening {
		pre := r.takePrefetched(k)
		open, apart := r.openThread, read
		read = func(ctx context.Context) error {
			var ot core.OpenedThread
			if pre != nil {
				ot = *pre
			} else {
				var err error
				if ot, err = open(ctx, k[0], k[1]); err != nil {
					if ctx.Err() != nil {
						return err
					}
					// Read apart: a thread that reads while its body does
					// not shows, with the body's own error and Retry.
					return apart(ctx)
				}
			}
			opened, th, labels = &ot, ot.Thread, map[int64][]core.AppliedLabel{k[0]: ot.Labels}
			if k[1] != 0 && ot.MessageID != 0 {
				k[1] = ot.MessageID // the routed message, or the one it merged into (ADR 0034)
			}
			if checkTransfer && ot.MessageID != 0 && ot.MessageID == cmp.Or(k[1], th.Messages[len(th.Messages)-1].ID) {
				transferID, transferTrusted = ot.MessageID, ot.ImagesAllowed
			}
			return nil
		}
	}
	r.read.Run(a, read, func(err error) {
		if !r.has(s) {
			return
		}
		switching := r.next == route
		if switching { // what showed stays drawn till this one's body is sized
			r.next = [2]int64{}
			r.retire(route)
		}
		if err != nil {
			if r.loaded {
				a.toastErr(err) // a refresh failed; keep the readable thread
			} else {
				r.loadErr = err
			}
			if opening {
				r.loadWhy()
			}
			return
		}
		r.loadErr = nil
		if opened != nil && opened.Deadline != nil {
			r.setDeadline(*opened.Deadline) // the band in the thread's first layout, not after its paint
		}
		r.threadIDs, r.labels, r.thread, r.programReply = nil, labels[k[0]], th, newProgramReply(th.Drafts)
		for _, m := range th.Messages {
			r.threadIDs = append(r.threadIDs, m.ID)
		}
		msgs := th.Messages
		if k[1] != 0 {
			msgs = slices.DeleteFunc(slices.Clone(msgs), func(m core.MessageSummary) bool { return m.ID != k[1] })
		}
		type prevState struct {
			folder int64
			sec    gomail.SecurityStatus
		}
		known := map[int64]prevState{} // messages shown before keep their state
		for _, m := range r.msgs {
			known[m.ID] = prevState{folder: m.FolderID, sec: m.Security.Status}
		}
		r.loaded, r.subject, r.msgs = true, th.Subject, msgs
		for id, b := range r.bodies { // gone from the thread: its page goes too
			if !slices.ContainsFunc(msgs, func(m core.MessageSummary) bool { return m.ID == id }) {
				b.drop()
				delete(r.open, id)
				delete(r.bodies, id)
			}
		}
		var unread []core.MessageSummary
		var opens *msgBody // the body this open shows: what is read beside it waits for its paint
		r.seed = opened
		for i, m := range msgs {
			if prev, ok := known[m.ID]; ok {
				if b := r.bodies[m.ID]; b != nil {
					b.msg.FromName = m.FromName
					if prev.folder != m.FolderID {
						b.closeView(true) // a move to Junk revokes the old folder's automatic image grant
						b.msg.MessageSummary = m
						b.trusted = false
						if !b.avatarAllow || b.avatarSource == "carddav" {
							b.forgetAvatar(true) // read again with the body
						}
						b.read.Stop()
						r.loadBody(m.ID)
					} else if prev.sec != m.Security.Status {
						b.msg.Security = m.Security
						r.loadAvatar(m.ID, b.avatarAllow)
					}
				}
				continue
			}
			if !isSeen(m) {
				unread = append(unread, m)
			}
			if i == len(msgs)-1 { // the newest alone opens; unread older ones fold, read as the thread opens
				if prev := r.prev; prev != nil && m.ID == transferID {
					if b := prev.bodies[m.ID]; b != nil && b.view != nil && b.drawable() && b.trusted == transferTrusted &&
						b.msg.FolderID == m.FolderID && b.msg.Security.Status == m.Security.Status {
						b.msg.MessageSummary = m
						delete(prev.bodies, m.ID)
						r.bodies[m.ID] = b
						r.dropPrev()
					}
				}
				r.expand(m.ID)
				if opening {
					opens = r.bodies[m.ID]
				}
			}
		}
		r.seed = nil
		s := r.session
		after := func(f func()) {
			run := func() {
				if r.has(s) {
					f()
				}
			}
			r.whenPainted(opens, run)
		}
		r.markRead(unread) // at once, as before: a move before the paint still marks it read
		after(func() {
			r.startAI()
			if opening {
				r.loadWhy()
				r.prefetchSoon()
			}
		})
	})
}

// markRead flags msgs \Seen: one call per account, chained after the
// account's earlier writes.
func (r *reader) markRead(msgs []core.MessageSummary) {
	a := r.p.a
	byAcc := map[int64][]int64{}
	for _, m := range msgs {
		acc := r.p.accountOf(m.FolderID)
		byAcc[acc] = append(byAcc[acc], m.ID)
	}
	for _, acc := range slices.Sorted(maps.Keys(byAcc)) {
		ids := byAcc[acc]
		a.writes.Chain(fmt.Sprintf("account:%d", acc), func(ctx context.Context) error {
			return a.svc.SetFlags(ctx, ids, []string{`\Seen`}, nil)
		}, a.toastErr)
	}
	for i, m := range r.msgs {
		if !isSeen(m) && slices.ContainsFunc(msgs, func(u core.MessageSummary) bool { return u.ID == m.ID }) {
			r.msgs[i].Flags = append(slices.Clone(m.Flags), `\Seen`)
		}
	}
}

// expand shows a message in full, reading it unless it was read already
// (then its page is made again), and starts its AI.
func (r *reader) expand(id int64) {
	r.open[id] = true
	if b := r.bodies[id]; b == nil || !b.ready || b.err != nil {
		r.loadBody(id)
		s := r.session
		r.whenPainted(r.bodies[id], func() { // its cards and summary wait for its body
			if r.has(s) {
				r.startFor(id)
			}
		})
	} else {
		r.startFor(id)
		if b.avatarPending() {
			r.loadAvatar(id, b.avatarAllow)
		}
		r.openView(id, nil)
	}
}

// toggle folds or expands a message; expanding an unread one marks it read.
// Folding closes its page.
func (r *reader) toggle(id int64) {
	if r.open[id] {
		delete(r.open, id)
		r.historyOpen[id] = true // folded in sight: not into the history beside it
		if b := r.bodies[id]; b != nil {
			b.closeView(true)
		}
		return
	}
	r.expand(id)
	r.focus = id
	for _, m := range r.msgs {
		if m.ID == id && !isSeen(m) {
			r.markRead([]core.MessageSummary{m})
		}
	}
}

// loadBody reads the message off the UI thread (remote images blocked:
// its page asks for them itself), then makes its page. The body an open read
// with its thread (seed) is taken as read. What shows beside the body (the
// avatar, how it unsubscribes, the attachments' cache) is read once
// its page has painted.
func (r *reader) loadBody(id int64) {
	a, s, get := r.p.a, r.session, r.getMessage
	b := r.bodies[id]
	if b == nil {
		b = &msgBody{}
		r.bodies[id] = b
	}
	if sd := r.seed; sd != nil && sd.MessageID == id && sd.Message.ID == id {
		b.read.Stop()
		b.err, b.shown = nil, false
		b.timing.begin()
		r.bodyRead(b, id, sd.Message, sd.ImagesAllowed)
		return
	}
	if b.read.loading {
		return
	}
	b.err, b.shown = nil, false
	b.timing.begin()
	var m core.Message
	var trusted bool
	b.read.Run(a, func(ctx context.Context) (err error) {
		if m, err = get(ctx, id, false); err != nil {
			return err
		}
		trusted, err = a.svc.ImagesAllowed(ctx, id)
		return err
	}, func(err error) {
		if !r.has(s) {
			return
		}
		if err != nil {
			b.stopAwaitingPaint()
			b.err = err
			b.flushPainted()
			return
		}
		r.bodyRead(b, id, m, trusted)
	})
}

// bodyRead shows message id, read as m with its images allowed or not:
// its page now, what shows beside it once the page has painted.
func (r *reader) bodyRead(b *msgBody, id int64, m core.Message, trusted bool) {
	a, s := r.p.a, r.session
	b.msg, b.ready, b.trusted = m, true, trusted
	b.allowed, b.allowedFresh = trusted, true
	b.timing.readDone()
	b.avatarBlocked = !trusted
	r.openView(id, &m)
	r.whenPainted(b, func() {
		if !r.has(s) || r.bodies[id] != b {
			return
		}
		r.loadAvatar(id, b.avatarAllow)
		r.loadUnsubscribe(id)
		r.loadOpenPGP(id)
		a.stageCached(b.msg.Attachments)
	})
}

// sideCallsWait is how long what shows beside a body waits for the body's
// page to paint at most: a page in a background window may never paint.
const sideCallsWait = time.Second

// whenPainted runs f once b's page has painted since b was read, or the
// read or the page failed, or sideCallsWait has passed: at once when that
// is so already, or when there is no body to wait for. What the reader
// reads beside a body so never queues before the body's read on the way to
// its first paint.
func (r *reader) whenPainted(b *msgBody, f func()) {
	if b == nil || b.shown || b.err != nil {
		f()
		return
	}
	b.onPaint = append(b.onPaint, f)
	if b.paintWait == nil {
		b.paintWait = r.p.a.after(sideCallsWait, func() {
			b.paintWait = nil
			b.flushPainted()
		})
	}
}

// flushPainted marks b's page painted (or given up on) and runs what waited
// for it.
func (b *msgBody) flushPainted() {
	b.shown = true
	if b.paintWait != nil {
		b.paintWait()
		b.paintWait = nil
	}
	fs := b.onPaint
	b.onPaint = nil
	for _, f := range fs {
		f()
	}
}

// loadUnsubscribe asks how message id unsubscribes after its body shows:
// an older message's headers may be fetched from its server first. Until
// it answers, or when it fails, there is no 退订.
func (r *reader) loadUnsubscribe(id int64) {
	a, b := r.p.a, r.bodies[id]
	if b == nil { // opening its page may already have switched the reader away
		return
	}
	var u core.Unsubscribe
	b.read.Also(a, func(ctx context.Context) (err error) { // dropped with the body's read
		u, err = a.svc.UnsubscribeMethod(ctx, id)
		return err
	}, func(err error) {
		if err == nil { // tied to b.read, even if this body moved to a new session
			b.unsub = u
		}
	})
}

// openView makes message id's page, if at this moment its body is read,
// of the thread shown, expanded, and without one. NewBodyView may run the
// event loop, so the reader may have moved on by its return: then the page
// is closed at once. A page of a message whose images the user allowed is
// told so.
func (r *reader) openView(id int64, initial *core.Message) {
	b := r.bodies[id]
	if b == nil || !b.ready || b.err != nil || !r.open[id] || b.view != nil {
		return
	}
	if pb := r.prev; pb != nil && pb.bodies[id] != nil && pb.bodies[id].view != nil {
		r.dropPrev() // a message has one page: a second would share, and outlive, the first's grants
	}
	s, made := r.session, time.Now()
	v, closeView, err := r.p.a.plat.NewBodyView(id, initial)
	if !r.has(s) || r.bodies[id] != b || !r.open[id] || b.view != nil || r.p.a.ctx.Err() != nil {
		if err == nil {
			closeView(r.p.a.ctx.Err() == nil)
		}
		return
	}
	if err != nil {
		b.stopAwaitingPaint()
		b.err = err
		b.flushPainted()
		return
	}
	b.view, b.close, b.height = v, closeView, -1
	b.timing.viewMade(made)
	if b.manualImages {
		b.imagesLoading = true
		r.p.a.plat.ReloadImages(id, true)
	}
}

// drop closes b's page and drops its reads: it leaves the session.
func (b *msgBody) drop() {
	b.onPaint = nil // the session it was read for is gone
	if b.paintWait != nil {
		b.paintWait()
		b.paintWait = nil
	}
	b.read.Stop()
	b.stopAvatar()
	b.closeView(true)
}

// Unbinding forgets everything the page reported, but not the user's 加载图片 choice.
func (b *msgBody) closeView(reuse bool) {
	b.stopAwaitingPaint()
	if b.close != nil {
		b.close(reuse)
	}
	b.view, b.close, b.remote, b.imageErr = nil, nil, false, nil
	b.imagesLoading = false
	b.printPending = false
	b.painted, b.staged, b.glassSet = false, false, false
	b.cut, b.imgFailed, b.height = false, 0, -1
	b.translation = nil
}

func (b *msgBody) drawable() bool { return b.painted && b.height >= 0 }

func (b *msgBody) stopAwaitingPaint() {
	if b.stopPaint != nil {
		b.stopPaint()
		b.stopPaint = nil
	}
}

// A hung body gets the native Retry action, never an empty page or a stuck old thread.
const bodyPaintTimeout = 15 * time.Second

func (b *msgBody) awaitPaint(a *App) {
	if b.stopPaint == nil && !b.drawable() && a.foreground {
		b.stopPaint = a.after(bodyPaintTimeout, func() {
			b.stopPaint = nil
			if !b.drawable() && a.foreground && a.route.Page == PageMail { // background renderers may be suspended
				b.read.Stop()
				b.closeView(false) // retry with a fresh renderer, not the unresponsive one
				b.err = context.DeadlineExceeded
				b.flushPainted()
			}
		})
	}
}

// Background or hidden WebViews may suspend animation frames. Restart their
// timeout from the first foreground placement, not the original click.
func (r *reader) pausePaint() {
	for _, s := range []*session{r.prev, r.session} {
		if s != nil {
			for _, b := range s.bodies {
				b.stopAwaitingPaint()
			}
		}
	}
}

// closeViews closes every page (the App closing).
func (r *reader) closeViews() {
	r.forgetAvatars(true)
	r.dropPrev()
	for _, b := range r.bodies {
		b.closeView(false)
	}
}

// shown is the body whose page is v, if v is message's current page.
func (r *reader) shown(v ui.NativeWebView, message int64) *msgBody {
	if b := r.bodies[message]; b != nil && b.view != nil && b.view == v {
		return b
	}
	return nil
}

// focusView makes the message whose page is v, if shown, the one save and
// print act on, and reports whether it was.
func (r *reader) focusView(v ui.NativeWebView) bool {
	for id, b := range r.bodies {
		if b.view != nil && b.view == v && r.open[id] {
			r.focus = id
			return true
		}
	}
	return false
}

// current reports whether v is the page of a body shown.
func (r *reader) current(v ui.NativeWebView) bool {
	for id, b := range r.bodies {
		if b.view != nil && b.view == v {
			return r.open[id]
		}
	}
	return false
}

// accountOf is the account of a folder; 0 when the folder is unknown.
func (p *mailPage) accountOf(folderID int64) int64 {
	f, _ := p.folder(folderID)
	return f.AccountID
}

// folderAccount looks up the account of a folder in the Service.
func folderAccount(ctx context.Context, svc Service, folderID int64) (int64, error) {
	accs, err := svc.ListAccounts(ctx)
	if err != nil {
		return 0, err
	}
	for _, acc := range accs {
		fs, err := svc.ListFolders(ctx, acc.ID)
		if err != nil {
			return 0, err
		}
		if slices.ContainsFunc(fs, func(f core.Folder) bool { return f.ID == folderID }) {
			return acc.ID, nil
		}
	}
	return 0, fmt.Errorf("folder %d not found", folderID)
}

// last is the newest message shown: the one the AI buttons act on.
func (r *reader) last() (core.MessageSummary, bool) {
	if len(r.msgs) == 0 {
		return core.MessageSummary{}, false
	}
	return r.msgs[len(r.msgs)-1], true
}

// replyTarget is the message shown that replies act on: the thread's, or the
// newest when that one is not shown, as for a message read alone.
func (r *reader) replyTarget() (core.MessageSummary, bool) {
	return replyTarget(r.msgs, r.thread.ReplyTarget)
}

// replyTarget is the message with the ID target among msgs, else the newest.
func replyTarget(msgs []core.MessageSummary, target int64) (core.MessageSummary, bool) {
	if len(msgs) == 0 {
		return core.MessageSummary{}, false
	}
	if i := slices.IndexFunc(msgs, func(m core.MessageSummary) bool { return m.ID == target }); i >= 0 {
		return msgs[i], true
	}
	return msgs[len(msgs)-1], true
}

// target is the message save and print act on: the focused one while it is
// expanded, else the newest expanded, else the newest.
func (r *reader) target() (core.MessageSummary, bool) {
	var open []core.MessageSummary
	for _, m := range r.msgs {
		if r.focus == m.ID && r.open[m.ID] {
			return m, true
		}
		if r.open[m.ID] {
			open = append(open, m)
		}
	}
	if len(open) > 0 {
		return open[len(open)-1], true
	}
	return r.last()
}

// account is the account of the message shown; 0 when none is.
func (r *reader) account() int64 {
	m, ok := r.last()
	if !ok {
		return 0
	}
	return r.p.accountOf(m.FolderID)
}

// items are what the title bar's actions apply to: the thread, or the message.
func (r *reader) items() []mailItem {
	if r.key[1] != 0 {
		if m, ok := r.last(); ok {
			return []mailItem{messageItem(m)}
		}
		return nil
	}
	return []mailItem{{ID: r.key[0], Thread: true, Count: len(r.msgs)}}
}

func (r *reader) act(op string) {
	r.p.doAct(op, r.items())
}

// draft starts a reply, reply-all or forward (see draftSource) and opens it
// in a compose window, even when the reader has moved on since: the window
// does not cover it.
func (r *reader) draft(mode string) {
	if m, ok := draftSource(r.msgs, r.thread.ReplyTarget, mode); ok {
		r.p.a.draft(m, r.account(), mode)
	}
}

// draftSource is the message of a thread a draft of mode starts from: a reply
// answers target; a forward takes the newest, so forwarding the user's own
// forward again keeps the note and attachments added to it.
func draftSource(msgs []core.MessageSummary, target int64, mode string) (core.MessageSummary, bool) {
	if mode == "forward" {
		target = 0
	}
	return replyTarget(msgs, target)
}

type draftRequest struct {
	message int64
	mode    string
}

// draft starts a reply, reply-all or forward of m from account acc (0 to
// look it up by m's folder) and opens it in a compose window. A local
// archive's mail is answered from the default account that sends (core picks
// it): the compose window's From picks another.
func (a *App) draft(m core.MessageSummary, acc int64, mode string) {
	key := draftRequest{m.ID, mode}
	if a.pendingDrafts[key] {
		return
	}
	if a.pendingDrafts == nil {
		a.pendingDrafts = make(map[draftRequest]bool)
	}
	a.pendingDrafts[key] = true
	var id int64
	a.do(func(ctx context.Context) (err error) {
		if acc == 0 { // the folders have not loaded yet
			if acc, err = folderAccount(ctx, a.svc, m.FolderID); err != nil {
				return err
			}
		}
		d, err := a.svc.NewDraft(ctx, acc, mode, m.ID)
		id = d.ID
		return err
	}, func(err error) {
		delete(a.pendingDrafts, key)
		if err != nil {
			a.toastErr(err)
			return
		}
		a.plat.OpenCompose(id)
	})
}

// inServerDrafts reports whether m is in a Drafts folder on its server: a
// draft another app saved, which 编辑草稿 makes a Godwit draft (ADR 0050).
func (r *reader) inServerDrafts(m core.MessageSummary) bool {
	return slices.ContainsFunc(m.FolderIDs, func(id int64) bool {
		f, ok := r.p.folder(id)
		return ok && f.Role == "drafts"
	})
}

// openServerDraft makes message id, another app's draft, a Godwit draft and
// opens it in a compose window; the message then leaves the lists.
func (a *App) openServerDraft(id int64) {
	var draftID int64
	a.do(func(ctx context.Context) (err error) {
		draftID, err = a.svc.OpenServerDraft(ctx, id)
		return err
	}, func(err error) {
		if err != nil {
			a.toastErr(err)
			return
		}
		a.OpenDraft(draftID)
	})
}

// cspHead keeps a page from loading anything remote or running scripts.
const cspHead = `<!doctype html><html><head><meta charset="utf-8">` +
	`<meta http-equiv="Content-Security-Policy" content="default-src 'none'; img-src data:; style-src 'unsafe-inline'">`

// viewInBrowser writes the message's sanitized HTML (remote images blocked)
// to a temporary file under a CSP and opens it in the browser. Close removes it.
func (r *reader) viewInBrowser(id int64) {
	a := r.p.a
	plat := a.plat
	a.do(func(ctx context.Context) error {
		m, err := a.svc.GetMessage(ctx, id, false)
		if err != nil {
			return err
		}
		body := m.HTML
		if body == "" {
			body = "<pre>" + html.EscapeString(m.Text) + "</pre>"
		}
		dir, err := a.tempDir(plat.TempDir())
		if err != nil {
			return err
		}
		f, err := os.CreateTemp(dir, "godwit-*.html")
		if err != nil {
			return err
		}
		_, err = io.WriteString(f, cspHead+"<title>"+html.EscapeString(m.Subject)+"</title></head><body>"+body+"</body></html>")
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
		return plat.OpenURL(fileURL(f.Name()))
	}, a.toastErr)
}

// fileURL is a file: URL of an absolute path.
func fileURL(path string) string {
	p := filepath.ToSlash(path)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p // C:/… on Windows
	}
	return (&url.URL{Scheme: "file", Path: p}).String()
}

// openAttachment copies the attachment, under its own name, to a new
// directory in the platform's temporary one, and opens it with its
// application: the cache's file has no extension to choose one by. Close
// removes the copies.
func (a *App) openAttachment(att core.AttachmentInfo) {
	plat := a.plat
	a.download(downloadOpen, nil, []core.AttachmentInfo{att}, func(ctx context.Context) error {
		var dst string
		err := a.svc.FetchAttachments(ctx, []int64{att.ID}, func(src string, _ core.AttachmentInfo) error {
			dir, err := a.tempDir(plat.TempDir())
			if err != nil {
				return err
			}
			dst = filepath.Join(dir, att.Name())
			return copyFile(src, dst)
		})
		if err != nil {
			return err
		}
		return plat.OpenPath(dst)
	}, a.toastErr)
}

// saveAttachment copies the attachment where the user chooses.
func (a *App) saveAttachment(att core.AttachmentInfo) {
	plat := a.plat
	var dst string
	a.do(func(context.Context) (err error) {
		dst, err = plat.SaveFile(att.Name())
		return err
	}, func(err error) {
		if err != nil || dst == "" {
			a.toastErr(err)
			return
		}
		a.download(downloadSave, dst, []core.AttachmentInfo{att}, func(ctx context.Context) error {
			return a.svc.FetchAttachments(ctx, []int64{att.ID}, func(src string, _ core.AttachmentInfo) error { return saveFile(src, dst) })
		}, a.toastErr)
	})
}

// copyFile copies an attachment out of the cache, marked as from the internet.
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	_ = markFromInternet(dst) // best effort, as browsers do: a volume without the mark (FAT) still gets the file
	return nil
}

// saveFile copies an attachment to the path the user chose. A new file is
// created exclusively and removed if the copy fails; an existing one goes
// through replaceFile, so a failed copy leaves it as it was.
func saveFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
	if errors.Is(err, fs.ErrExist) {
		return replaceFile(src, dst)
	}
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(dst)
		return err
	}
	_ = markFromInternet(dst)
	return nil
}

type attConflictMode int

const (
	attConflictKeepBoth attConflictMode = iota
	attConflictReplace
	attConflictSkip
)

type attConflictAsk struct {
	msgID     int64
	dir       string
	items     []core.AttachmentInfo
	conflicts []string
	existing  map[string]bool
}

const maxAttachmentNumbered = 1000

// copyFileNew copies src into dir under name (or "name (n)" past taken names),
// never replacing an existing file (O_EXCL). When skipIfExists is true and name
// itself is already taken on disk, it skips rather than numbering.
func copyFileNew(src, dir, name string, skipIfExists bool) (string, error) {
	in, err := os.Open(src)
	if err != nil {
		return "", err
	}
	defer in.Close()
	for n := 1; n <= maxAttachmentNumbered; n++ {
		dst := filepath.Join(dir, core.NumberedName(name, n))
		out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
		if errors.Is(err, fs.ErrExist) {
			if n == 1 && skipIfExists {
				return "", nil
			}
			continue
		}
		if err != nil {
			return "", err
		}
		_, err = io.Copy(out, in)
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			os.Remove(dst)
			return "", err
		}
		_ = markFromInternet(dst)
		return dst, nil
	}
	return "", fmt.Errorf("%s: no free name", name)
}

// replaceFile writes src to a temporary file in dst's directory and renames it
// over dst only after the copy succeeds, so a failed write leaves dst intact
// and a symlink or read-only file at dst is replaced rather than followed.
func replaceFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.CreateTemp(filepath.Dir(dst), ".godwit-*")
	if err != nil {
		return err
	}
	tmp := out.Name()
	_, err = io.Copy(out, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	if st, lerr := os.Lstat(dst); lerr == nil {
		if st.Mode().IsRegular() {
			_ = os.Chmod(tmp, st.Mode().Perm()|0o600)
		}
		if runtime.GOOS == "windows" && !st.IsDir() {
			_ = os.Chmod(dst, 0o666)
		}
	}
	if err := os.Rename(tmp, dst); err != nil {
		os.Remove(tmp)
		return err
	}
	_ = markFromInternet(dst)
	return nil
}

func (a *App) writeAttachmentsToDir(ctx context.Context, dir string, items []core.AttachmentInfo, mode attConflictMode, existing map[string]bool) (int, error) {
	var ids []int64
	for _, att := range items {
		name := att.Name()
		if mode == attConflictSkip && existing[name] {
			continue
		}
		ids = append(ids, att.ID)
	}
	if len(ids) == 0 {
		return 0, nil
	}
	saved := 0
	var written []os.FileInfo
	sameWritten := func(name string) bool {
		st, err := os.Lstat(filepath.Join(dir, name))
		return err == nil && slices.ContainsFunc(written, func(w os.FileInfo) bool { return os.SameFile(w, st) })
	}
	recordWritten := func(dst string) {
		if st, err := os.Lstat(dst); err == nil {
			written = append(written, st)
		}
	}
	err := a.svc.FetchAttachments(ctx, ids, func(src string, info core.AttachmentInfo) error {
		if err := ctx.Err(); err != nil { // the stream still hands over what it had buffered: a cancel stops at the file in hand
			return err
		}
		name := info.Name()
		if mode == attConflictReplace && existing[name] && !sameWritten(name) {
			dst := filepath.Join(dir, name)
			if err := replaceFile(src, dst); err != nil {
				return err
			}
			recordWritten(dst)
			saved++
			return nil
		}
		dst, err := copyFileNew(src, dir, name, mode == attConflictSkip && !sameWritten(name))
		if err != nil {
			return err
		}
		if dst != "" {
			recordWritten(dst)
			saved++
		}
		return nil
	})
	return saved, err
}

func (r *reader) finishAttachmentsSaved(msgID int64, saved int, err error) {
	a := r.p.a
	cancelled := errors.Is(err, context.Canceled) // a chip's cancel stops the whole batch: say what it had saved
	if err != nil && !cancelled {
		a.toastErr(err)
		return
	}
	if b := r.bodies[msgID]; b != nil && !cancelled {
		clear(b.attSel)
	}
	if saved > 0 {
		a.toastAs(kit.ToastSuccess, i18n.Plural("reader.attachments.saved", saved))
	}
}

// saveAttachments asks for a target directory and writes items there, prompting
// first when any target filename already exists in that directory.
func (r *reader) saveAttachments(msgID int64, items []core.AttachmentInfo) {
	if len(items) == 0 {
		return
	}
	items = slices.Clone(items)
	a, plat, s := r.p.a, r.p.a.plat, r.session
	var (
		dir       string
		conflicts []string
		existing  map[string]bool
	)
	a.do(func(context.Context) error {
		var err error
		dir, err = plat.OpenDirectory()
		if err != nil || dir == "" {
			return err
		}
		existing = map[string]bool{}
		var conflictFiles []os.FileInfo
		for _, att := range items {
			name := att.Name()
			st, err := os.Lstat(filepath.Join(dir, name))
			if err != nil {
				continue
			}
			existing[name] = true
			if !slices.ContainsFunc(conflictFiles, func(f os.FileInfo) bool { return os.SameFile(f, st) }) {
				conflictFiles = append(conflictFiles, st)
				conflicts = append(conflicts, name)
			}
		}
		return nil
	}, func(err error) {
		if err != nil {
			a.toastErr(err)
			return
		}
		if dir == "" {
			return
		}
		if len(conflicts) > 0 {
			if !r.has(s) {
				return
			}
			r.attConflict = attConflictAsk{
				msgID:     msgID,
				dir:       dir,
				items:     items,
				conflicts: conflicts,
				existing:  existing,
			}
			r.attConflictDlg = true
			return
		}
		r.saveToFolder(msgID, dir, items, attConflictKeepBoth, nil)
	})
}

func (r *reader) resolveAttachmentConflict(mode attConflictMode) {
	ask := r.attConflict
	r.attConflict, r.attConflictDlg = attConflictAsk{}, false
	if len(ask.items) == 0 || ask.dir == "" {
		return
	}
	r.saveToFolder(ask.msgID, ask.dir, ask.items, mode, ask.existing)
}

// saveToFolder queues the download of items into dir.
func (r *reader) saveToFolder(msgID int64, dir string, items []core.AttachmentInfo, mode attConflictMode, existing map[string]bool) {
	a := r.p.a
	var saved int
	type folder struct {
		dir  string
		mode attConflictMode
	}
	a.download(downloadFolder, folder{dir, mode}, items, func(ctx context.Context) (err error) {
		saved, err = a.writeAttachmentsToDir(ctx, dir, items, mode, existing)
		return err
	}, func(err error) {
		r.finishAttachmentsSaved(msgID, saved, err)
	})
}

// saveMail saves the target message to an .eml file.
func (r *reader) saveMail() {
	m, ok := r.target()
	if !ok {
		return
	}
	a := r.p.a
	plat := a.plat
	saved := false
	a.do(func(ctx context.Context) error {
		stem := []rune(m.Subject)
		stem = stem[:min(len(stem), 100)] // file systems cap names near 255 bytes
		dst, err := plat.SaveFile(core.FileName(string(stem), "email") + ".eml")
		if err != nil || dst == "" {
			return err
		}
		// Only the original is a faithful copy. A rebuild from what is stored
		// would lose a plain-text body and every attachment (#1085), so a
		// failed read saves nothing and leaves dst as it was.
		raw, err := rawMessage(ctx, a.svc, m.ID)
		if err != nil {
			return &saveMailError{err}
		}
		if err := os.WriteFile(dst, raw, 0o644); err != nil {
			return err
		}
		saved = true
		return nil
	}, func(err error) {
		var se *saveMailError
		switch {
		case errors.As(err, &se):
			a.toastAs(kit.ToastError, se.message())
		case err != nil:
			a.toastErr(err)
		case saved:
			a.toast(i18n.T("reader.saved"))
		}
	})
}

// saveMailError is saveMail failing to read the message's original, so it
// saved nothing.
type saveMailError struct{ err error }

func (e *saveMailError) Error() string { return "read original message: " + e.err.Error() }
func (e *saveMailError) Unwrap() error { return e.err }

// message says that nothing was saved, and why.
func (e *saveMailError) message() string {
	if errors.Is(e.err, core.ErrTooLarge) {
		return i18n.T("reader.save_too_large")
	}
	why := e.err.Error()
	if !reportable(e.err) {
		why = humanize(e.err)
	}
	return i18n.Tf("reader.save_unavailable", why)
}

// printMail prints the target message's body page.
func (r *reader) printMail() {
	if m, ok := r.target(); ok {
		if b := r.bodies[m.ID]; b != nil && b.view != nil {
			if b.drawable() {
				r.p.a.plat.Print(m.ID)
			} else {
				b.printPending = true // a reused shell may still contain the previous document
			}
		}
	}
}

// view is the reading pane: the subject and the messages under the reply bar;
// while a switch's body builds, the thread before it, the new body under.
func (r *reader) view() {
	live.Prepare(func() {
		if r.prev != nil && !r.waiting() {
			r.dropPrev()
		}
	})
	live.On(func() [2]*session { return [2]*session{r.prev, r.session} }, func(k [2]*session) {
		if k[0] != nil {
			r.on(k[0]).draw(k[1])
			return
		}
		r.draw(nil)
	})
}

// unseenBody keeps the rendering surface live at its eventual size. Never use
// the modal snapshot here: a still cannot lay out or paint the new document.
func (r *reader) unseenBody(s *session) {
	c := ui.Current()
	live.On(func() ui.NativeWebView {
		if len(s.msgs) == 0 {
			return nil
		}
		if b := s.bodies[s.msgs[len(s.msgs)-1].ID]; b != nil && b.err == nil {
			b.awaitPaint(r.p.a)
			return b.view
		}
		return nil
	}, func(v ui.NativeWebView) {
		if v == nil {
			return
		}
		b := s.bodies[s.msgs[len(s.msgs)-1].ID]
		page := kit.PreparingWebView(v).Style(style.Height(live.F(func() float32 { return max(float32(b.height), c.Theme().Space(6)) })))
		// Only the measured slot's bounds prove it was placed (not its 24 px placeholder).
		pageSize := page.Size()
		ui.Watch(live.F(func() bool { // placed, and its height reported, whichever comes last
			sz := pageSize.Get()
			return sz.Width > 0 && sz.Height > 0 && b.height >= 0
		}), func(placed, _ bool) {
			if placed && !b.staged {
				b.staged = true
				live.Bump()
			}
		})
	})
}

// draw is view's pane of r, under it next's unseen body when not nil.
func (r *reader) draw(next *session) {
	t := theme.Of()
	col := ui.Column().Style(style.Grow(1), style.Shrink(1))
	col.Children(func() {
		live.On(func() int {
			switch {
			case r.key[0] == 0:
				return 0
			case r.loadErr != nil:
				return 1
			case !r.loaded || len(r.msgs) == 0:
				return 2
			}
			return 3
		}, func(state int) {
			switch state {
			case 0: // nothing chosen: the bird
				ui.Column().Style(style.Grow(1), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
					ui.Icon(icons.Bird).Style(style.Width(theme.Watermark), style.Height(theme.Watermark), style.TextColor(t.Border))
				})
			case 1:
				live.Page(func() {
					kit.Alert(kit.ToneDanger, humanize(r.loadErr), func() {
						kit.Button(i18n.T("common.retry"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm}).OnClick(func() { defer live.Bump(); r.sync(true) })
						r.p.a.reportButton(r.loadErr, kit.ToneDanger)
					})
				})
			case 3:
				r.threadPane(next)
			}
		})
	})
}

// threadPane is the subject and the messages under the reply bar.
func (r *reader) threadPane(next *session) {
	c := ui.Current()
	th := ui.Untrack(c.Theme)
	wrap := ui.Column().Style(style.Grow(1), style.Shrink(1))
	if next != nil {
		// Kept on screen only while next's body builds: what it would start
		// (a dialog, a read) would outlive it. Its pages still take clicks
		// (readerOf).
		wrap.IgnoreInput(true)
	} else {
		ui.Shortcut(ui.Cmd, ui.KeyS, func() {
			defer live.Bump()
			r.saveMail()
		})
		ui.Shortcut(ui.Cmd, ui.KeyP, func() {
			defer live.Bump()
			r.printMail()
		})
	}
	// The reply bar floats over the messages, which scroll under it: one
	// sheet, the bar frosted over it.
	wrap.Children(func() {
		// next's unseen body, placed first so it stacks under r's pages.
		ui.Column().Style(style.Position(style.Absolute), style.Left(th.Space(7)), style.Right(th.Space(7)), style.Top(0)).Children(func() {
			if next != nil {
				r.column().Style(style.Padding(0, th.Space(3))).Children(func() { r.unseenBody(next) }) // inside a message's paper
			}
		})
		scroll := ui.NewScrollState()
		r.scroll = scroll
		headerH, bottom := ui.NewSignal(float32(0)), ui.NewSignal(float32(0))
		slimH := th.Space(11)
		// p is the continuous scroll-linked collapse progress in [0, 1] as the
		// user scrolls from 0 down to headerH - slimH.
		p := func() float32 {
			h, y := headerH.Get(), scroll.Y()
			if h <= slimH || y <= 0 {
				return 0
			}
			return min(1, y/(h-slimH))
		}
		curH := func() float32 {
			h := headerH.Get()
			if k := p(); k > 0 && h > slimH {
				return h + (slimH-h)*k
			}
			return h
		}
		pane := ui.ScrollView().Style(style.Grow(1)).TrackScroll(scroll)
		ui.Watch(func() [2]float32 { return [2]float32{curH(), bottom.Get()} }, func(v, _ [2]float32) {
			pane.ScrollbarInsets(style.Pad(v[0], 0, v[1], 0))
		})
		paneSize := pane.Size()
		ui.Effect(func() {
			paneSize.Get()
			scroll.Y()
			r.pane, r.barTop = pane.Bounds(), curH()
		})
		pane.Children(func() {
			ui.Column().Style(style.Width(style.Fill)).Children(func() {
				head := r.readerHeader(p, curH).Style(style.Position(style.Sticky), style.Top(0))
				headSize := head.Size()
				ui.Watch(func() float32 { return headSize.Get().Height }, func(h, _ float32) {
					if ui.Untrack(p) == 0 && math.Abs(float64(h-headerH.Peek())) >= 0.5 { // rounding flips a height by 1e-5
						headerH.Set(h)
						r.headerH = h
					}
				})
				// Compensate for the shrunk sticky header so total scroll height
				// stays constant across p ∈ [0, 1] with zero clamp oscillation.
				ui.Box().Style(style.Width(style.Fill), style.Height(func() float32 { return max(0, headerH.Get()-curH()) }))
				ui.Column().Style(style.Width(style.Fill)).Children(func() {
					live.Page(func() {
						hasSum := r.hasThreadSummary()
						// a message alone has it here too, unless its summary under the sender carries it
						if !hasSum && (len(r.msgs) > 1 || len(r.msgs) == 1 && !r.summaryOn(r.ai[r.msgs[0].ID])) && r.todoShown() {
							ui.Column().Style(style.Width(style.Fill), style.Padding(th.Space(4), th.Space(7), 0)).Children(func() {
								r.column().Children(func() { r.deadlineCard() }) // in the summary's place
							})
						}
						if hasSum {
							if m, ok := r.last(); ok {
								// Thread summary scrolls with the content below the header's
								// full-width hairline as a 720px ToneCard flush with message cards.
								ui.Column().Style(style.Width(style.Fill), style.Padding(th.Space(4), th.Space(7), 0)).Children(func() {
									r.column().Children(func() { r.summaryPanel(m) })
								})
							}
						}
					})
				})
				ui.Column().Style(style.Width(style.Fill), style.Gap(th.Space(2)), style.PaddingTop(th.Space(4)), style.PaddingX(th.Space(7)),
					style.PaddingBottom(func() float32 { return bottom.Get() + th.Space(8) })).Children(func() {
					live.Page(r.viewBand) // a view's status heads the conversation below the header hairline
					ui.Column().Style(style.Width(style.Fill), style.Gap(th.Space(2))).Children(func() { r.renderMessages() })
					live.Page(r.viewWhyLine)
				})
			})
		})
		bar := r.replyBar().Style(style.Position(style.Absolute), style.Left(0), style.Right(0), style.Bottom(0), style.ZIndex(2))
		barSize := bar.Size()
		ui.Watch(func() float32 { return barSize.Get().Height }, func(h, _ float32) {
			if math.Abs(float64(h-bottom.Peek())) >= 0.5 {
				bottom.Set(h)
				r.barBottom = h
			}
		})
	})
}

// hasThreadSummary reports whether the thread-level AI summary currently renders
// under the header (multi-message threads with an active summary).
func (r *reader) hasThreadSummary() bool {
	if len(r.msgs) <= 1 {
		return false
	}
	m, ok := r.last()
	if !ok {
		return false
	}
	return r.summaryOn(r.ai[m.ID])
}

// readerHeader is the scroll-linked collapsing header pinned at the reading
// pane's top: at p=0 it shows the full 20 px subject (wrapping naturally across
// lines when long), tags and label/AI row; as p goes 0→1 with scrolling, the
// first line smoothly GPU-scales 20→14 px (zero text re-shaping, zero blank
// frames, zero double-vision), any wrapped continuation fades out below and
// rejoins inline at the end of line 1 as horizontal room opens up, and the
// thread count fades in beside it in a 44 px frosted slim bar. p and curH
// are followed: the header's parts move by bindings as the pane scrolls.
func (r *reader) readerHeader(p, curH func() float32) ui.Element {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	slimH := th.Space(11)
	padTopFull := th.Space(6.5)
	padTopSlim := max(0, (slimH-t.Text.Sm*theme.LineUI)/2)
	padBotFull := th.Space(3.5)
	pr := panelRadius()
	collapsing := func() bool { return p() > 0 && r.headerH > slimH }
	// Keep padding and child layout constant across p ∈ [0, 1] and animate the
	// header via height clip + GPU transforms and opacity so scrolling never
	// re-shapes glyphs, snaps font weight, or triggers layout jitter.
	bar := ui.Column().Style(style.Width(style.Fill), style.BorderColor(t.Border), style.BorderWidth(0, 0, theme.Hairline, 0), style.Padding(padTopFull, th.Space(7), padBotFull),
		style.Background(t.Background), style.When(collapsing, style.Radius(pr, pr, 0, 0), style.Overflow(style.Clip)),
		style.Height(func() style.Length {
			if collapsing() {
				return style.Px(curH())
			}
			return style.Auto
		}))
	bar.MaterialFunc(func() ui.Material {
		if collapsing() {
			return kit.BarMix(t.Background, t.MaterialBar, p())
		}
		return nil
	})
	titleFont := style.Of(style.Font(th.Font), style.FontSize(t.Text.Xl), style.FontWeight(600), style.LineHeight(theme.LineUI))
	// title is the subject as the header's width shapes it: its single-line
	// width, and when it wraps, its first line and the rest.
	type title struct {
		subject, line1, rest string
		w, line1W            float32
		avail                float32
	}
	width := bar.Size()
	shaped := ui.NewMemo(func() title {
		// The subject is plain reader state. Keep the cached shaping result in
		// sync with streamed translation updates, including Typed revisions that
		// intentionally preserve the surrounding page.
		live.Rev()
		subject := live.F(func() string {
			return cmp.Or(r.translatedSubject(), r.subject, i18n.T("mail.no_subject"))
		})()
		barW := width.Get().Width
		if barW <= 0 {
			barW = r.pane.W
		}
		colW := min(max(0, barW-2*th.Space(7)), r.p.a.readerMaxWidth())
		tt := title{subject: subject, avail: max(0, colW-2*th.Space(3))}
		tt.w = ui.ShapeText(subject, titleFont, 0).Width
		if tt.avail > 0 {
			if lines := ui.ShapeText(subject, titleFont, tt.avail).Lines; len(lines) > 1 {
				runes := []rune(subject)
				if split := lines[0].End; split > 0 && split < len(runes) {
					tt.line1 = string(runes[:split])
					tt.rest = strings.TrimLeft(string(runes[split:]), "\r\n")
					tt.line1W = lines[0].Width
				}
			}
		}
		return tt
	})
	minScale := t.Text.Sm / t.Text.Xl // 14 / 20 = 0.7
	scale := func() float32 { return 1 + (minScale-1)*p() }
	dy := func() float32 { return (padTopSlim - padTopFull) * p() }
	lineH := t.Text.Xl * theme.LineUI
	fade := func(until float32) func() float32 { // 1 down to 0 as p goes to until, eased
		return func() float32 { f := max(0, 1-p()/until); return f * f }
	}
	rise := func(from, span float32) func() float32 { // 0 up to 1 as p goes from from on span, eased
		return func() float32 {
			if p() <= from {
				return 0
			}
			u := min(1, (p()-from)/span)
			return u * u * (3 - 2*u)
		}
	}
	scaled := func(k float32) style.Attr { // scaled by the collapse about the top left, then moved up by k of dy
		return style.Of(style.Origin(0, 0), style.Dynamic(func() style.Attr {
			sc := scale()
			return ui.Transforms([]style.Transform{{ScaleX: sc, ScaleY: sc}, {Y: dy() * k}})
		}))
	}
	countText := live.F(func() string { return i18n.Tf("reader.thread.count", len(r.msgs)) })
	countW := func() float32 {
		if len(r.msgs) <= 1 {
			return 0
		}
		return ui.ShapeText(countText(), style.Of(style.Font(th.Font), style.FontSize(t.Text.Xs)), 0).Width
	}
	slimAvail := func() float32 {
		a := shaped.Get().avail
		if w := countW(); w > 0 {
			return max(0, a-w-th.Space(2.5))
		}
		return a
	}
	type shape struct {
		multi, moving, tags, thread bool
		subject, line1              string
		// line1 is the collapsed split, which the pane's width moves.
	}
	return bar.Children(func() {
		r.column().Style(style.Padding(0, th.Space(3)), style.Gap(th.Space(2))).Children(func() {
			live.On(func() shape {
				tt := shaped.Get()
				k := shape{multi: tt.line1 != "" && tt.rest != "", moving: p() > 0, tags: r.hasTags(), thread: len(r.msgs) > 1, subject: tt.subject}
				if k.multi && k.moving { // expanded, the title wraps by itself: keep it, and its selection, across resizes
					k.line1 = tt.line1
				}
				return k
			}, func(k shape) {
				tt := shaped.Peek()
				row := ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(th.Space(1.5)))
				if k.tags || (k.multi && !k.moving) {
					row.Style(style.Wrap(true))
				}
				row.Children(func() {
					if k.multi && k.moving {
						// Multi-line collapse: line 1 stays 100% opaque and GPU-scales smoothly
						// 20→14 px just like single-line titles; lines 2+ fade out cleanly below
						// while the inline continuation joins right at the end of line 1 as space opens.
						ui.Column().Style(style.Width(style.Fill)).Children(func() {
							kit.Text(tt.line1, t.Text.Xl).Style(style.FontWeight(600), style.SingleLine(true), scaled(1)).Selectable()
							kit.Text(tt.rest, t.Text.Xl).Style(style.FontWeight(600), style.Width(style.Fill), style.Opacity(fade(0.45)), style.Y(func() float32 { return dy() * 0.45 })).IgnoreInput(true)
						})
						// Same 20 px weight 600 scaled: identical weight, size & baseline as line 1.
						tailAvail := func() float32 { return slimAvail() - tt.line1W*scale() }
						kit.Text(tt.rest, t.Text.Xl).Style(style.FontWeight(600), style.SingleLine(true), style.Position(style.Absolute),
							style.Left(func() float32 { return tt.line1W * scale() }), style.Top(0), style.Width(func() float32 { return max(0, tailAvail()) / scale() }),
							style.Opacity(func() float32 {
								if tailAvail() <= th.Space(2) {
									return 0
								}
								return rise(0.35, 0.45)()
							}), scaled(1)).IgnoreInput(true)
						if tt.w*minScale > ui.Untrack(slimAvail) { // as tt is shaped
							tipHit := ui.Box().Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Width(slimAvail), style.Height(lineH),
								style.Y(dy)).IgnoreInput(func() bool { return p() <= 0.70 })
							kit.Tooltip(tipHit, tt.subject)
						}
					} else {
						// Expanded view (p==0) or single-line subject: never SingleLine at p==0 so
						// long titles wrap naturally; single-line titles GPU-scale smoothly for p>0.
						tx := kit.Text(tt.subject, t.Text.Xl).Style(style.FontWeight(600), style.Shrink(1), scaled(1)).Selectable()
						if !k.tags {
							// shortcut: MyGo measures large semibold text too narrow in a row, so it wraps early; with nothing following it, take the row.
							tx.Style(style.Grow(1))
						}
					}
					if k.tags {
						ui.Row().Style(style.Wrap(true), style.Gap(th.Space(1.5)), style.Align(style.Center), style.Opacity(fade(0.5)), style.Y(func() float32 { return dy() * 0.6 })).
							IgnoreInput(func() bool { return p() > 0.2 }).Children(func() { live.Page(r.tagChips) })
					}
					if k.thread {
						countLeft := func() float32 { return min(tt.w*scale(), slimAvail()) + th.Space(2.5) }
						countDY := func() float32 { return dy() - lineH*(1-scale())/2 }
						ui.Row().Style(style.Position(style.Absolute), style.Left(countLeft), style.Top(0), style.Height(lineH), style.Align(style.Center),
							style.Opacity(rise(0.55, 0.45)), style.Y(countDY)).Children(func() {
							kit.Text(countText, t.Text.Xs).Style(style.TextColor(t.Muted), style.SingleLine(true), style.NoShrink(true))
						})
					}
				})
			})
			meta := fade(0.55)
			ui.Show(func() bool { return meta() > 0 }, func() { // faded out, gone: from the keys and screen readers too
				ui.Column().Style(style.Width(style.Fill), style.Opacity(meta), style.Y(func() float32 { return dy() * 0.5 })).
					IgnoreInput(func() bool { return p() > 0.2 }).Children(func() { live.Page(r.headerRow) })
			})
		})
	})
}

type bodyGlass struct {
	top, bottom BodyGlassRect
}

// glass tells b's page what the frosted header and floating reply card visibly
// cover of it, box being where it shows this frame: used as the fallback when
// system native glass (NSGlassEffectView) is unavailable.
func (r *reader) glass(b *msgBody, box ui.Rect) {
	var top BodyGlassRect
	if r.scroll != nil && r.scroll.Y() > 0 && r.barTop > 0 {
		y0 := max(float32(0), r.pane.Y-box.Y)
		y1 := min(box.H, r.pane.Y+r.barTop-box.Y)
		if y1 > y0 {
			top = BodyGlassRect{
				X: 0,
				Y: int(math.Floor(float64(y0))),
				W: int(math.Ceil(float64(box.W))),
				H: int(math.Ceil(float64(y1 - y0))),
			}
		}
	}
	var bot BodyGlassRect
	if card := r.replyCard; card.W > 0 && card.H > 0 && card.Y < box.Y+box.H && card.Y+card.H > box.Y {
		bot = BodyGlassRect{
			X: int(math.Floor(float64(card.X - box.X))),
			Y: int(math.Floor(float64(card.Y - box.Y))),
			W: int(math.Ceil(float64(card.W))),
			H: int(math.Ceil(float64(card.H))),
			R: int(math.Round(float64(r.replyRadius))),
		}
	}
	g := bodyGlass{top: top, bottom: bot}
	if (!b.glassSet || g != b.glass) && b.view != nil {
		b.glass, b.glassSet = g, true
		r.p.a.plat.BodyGlass(b.view, g.top, g.bottom)
	}
}

// clearGlass drops any WebView-side blur overlays when native glass (or Reduce
// Transparency) takes over, avoiding unnecessary IPC during scrolling.
func (r *reader) clearGlass(b *msgBody) {
	if b.glassSet && b.glass != (bodyGlass{}) && b.view != nil {
		b.glass = bodyGlass{}
		r.p.a.plat.BodyGlass(b.view, BodyGlassRect{}, BodyGlassRect{})
	}
}

// panBody gives b's page a wheel or touchpad move that goes mostly sideways, for a mail wider than
// the column; any other is left to scroll the reader. The page gets whole pixels: what is left of
// one adds to the next move.
func (r *reader) panBody(b *msgBody, ev ui.ScrollEvent) bool {
	if b.view == nil {
		return false
	}
	dx, dy := ev.DX, ev.DY
	if dx == 0 && ev.Mods&ui.Shift != 0 { // Shift turns a wheel sideways, as the scroll containers have it
		dx, dy = dy, 0
	}
	if math.Abs(float64(dx)) <= math.Abs(float64(dy)) {
		return false
	}
	b.pan += dx
	if whole := math.Trunc(float64(b.pan)); whole != 0 {
		b.pan -= float32(whole)
		r.p.a.plat.BodyPan(b.view, int(ev.X), int(ev.Y), int(whole))
	}
	return true
}

// openReader is the reader whose message the title bar's actions act on: the
// thread shown (the one before it while a switch builds), when there is one.
// None when the list is empty, a draft or the outbox shows, or a view is edited.
func (p *mailPage) openReader() (*reader, bool) {
	if p.viewEdit != nil || p.view.Unified == "outbox" || p.view.Unified == "scheduled" {
		return nil, false
	}
	if _, drafts := draftsOf(p.folders, p.view); drafts {
		return nil, false
	}
	r := p.reader
	if r.prev != nil {
		r = r.on(r.prev)
	}
	if r.key[0] == 0 || !r.loaded || len(r.msgs) == 0 {
		return nil, false
	}
	return r, true
}

// titleActions are the mail page's actions at the title bar's right end: the
// reply group and the archive group as icon buttons, and a menu of the rarer
// save and print. Neither group shows while no message is open.
func (p *mailPage) titleActions() {
	// ⌘R and ⇧⌘R are the reply group's first two buttons; a held key drafts once.
	reply := func(mode string) func() {
		return func() {
			r, ok := p.openReader()
			if !ok || p.reader.prev != nil || ui.Current().ShortcutRepeated() {
				return
			}
			defer live.Bump()
			r.draft(mode)
		}
	}
	ui.Shortcut(ui.Cmd, ui.KeyR, reply("reply"))
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyR, reply("reply_all"))
	// Keep the pressed button through unrelated refreshes. A different
	// session or a changed action must still cancel the press.
	type buttons struct {
		target           *session
		blocked, starred bool
		role, language   string
		disabled         [5]string
	}
	live.PageOn(func() buttons {
		r, ok := p.openReader()
		if !ok {
			return buttons{}
		}
		b := buttons{target: r.session, blocked: p.reader.prev != nil, starred: r.starred(), role: p.currentFolderRole(), language: i18n.Language()}
		rows := r.items()
		for i, act := range [...]string{"toggle_star", "inbox", "archive", "junk", "delete"} {
			b.disabled[i] = p.cannot(rows, act)
		}
		return b
	}, func(buttons) { p.titleButtons() })
}

// titleButtons are the title bar's actions on the open thread.
func (p *mailPage) titleButtons() {
	c := ui.Current()
	r, ok := p.openReader()
	if !ok {
		return
	}
	t, th := theme.Of(), ui.Untrack(c.Theme)
	// While a switch builds, the pane keeps the thread before it and ignores input; so do its actions.
	ui.Row().Style(style.NoShrink(true), style.Align(style.Center)).IgnoreInput(p.reader.prev != nil).Children(func() {
		kit.ButtonGroup(
			kit.GroupItem{Icon: "reply", Tip: i18n.T("reader.reply"), OnClick: func() { defer live.Bump(); r.draft("reply") }},
			kit.GroupItem{Icon: "reply-all", Tip: i18n.T("reader.reply_all"), OnClick: func() { defer live.Bump(); r.draft("reply_all") }},
			kit.GroupItem{Icon: "forward", Tip: i18n.T("reader.forward"), OnClick: func() { defer live.Bump(); r.draft("forward") }},
		)
		starIcon, starTip := "star", i18n.T("mail.action.star")
		if r.starred() {
			starIcon, starTip = "star-fill", i18n.T("mail.action.unstar")
		}
		// item is act's button, greyed out with the reason as its tip when the server cannot.
		item := func(icon, tip, act string) kit.GroupItem {
			if why := r.p.cannot(r.items(), act); why != "" {
				return kit.GroupItem{Icon: icon, Tip: why, Disabled: true}
			}
			return kit.GroupItem{Icon: icon, Tip: tip, OnClick: func() { defer live.Bump(); r.act(act) }}
		}
		file := []kit.GroupItem{item(starIcon, starTip, "toggle_star")}
		role := r.p.currentFolderRole()
		if role != "inbox" {
			file = append(file, item("inbox", i18n.T("mail.action.inbox"), "inbox"))
		}
		if role != "archive" {
			file = append(file, item("archive", i18n.T("mail.action.archive"), "archive"))
		}
		if role != "junk" {
			file = append(file, item("spam", i18n.T("mail.action.junk"), "junk"))
		}
		file = append(file, item("trash-2", i18n.T("mail.action.delete"), "delete"))
		kit.GroupDivider().Style(style.Margin(0, th.Space(1.5)))
		ui.Row().Style(style.Gap(th.Space(0.5)), style.Align(style.Center)).Children(func() {
			kit.ButtonGroup(file...)
			kit.IconButton("sparkles", i18n.T("reader.agents"), kit.ButtonOpts{Variant: kit.Ghost}).Style(style.TextColor(t.Foreground)).Menu(func(m *ui.Menu) {
				if len(r.msgs) == 0 {
					return
				}
				msg := r.msgs[len(r.msgs)-1]
				open := func(link string) {
					a := r.p.a
					a.do(func(context.Context) error { return a.plat.OpenURL(link) }, a.toastErr)
				}
				m.Item(i18n.T("reader.agents.claude")).Icon(menuIcon("sparkles")).OnClick(func() { defer live.Bump(); open(claudeLink(msg)) })
				m.Item(i18n.T("reader.agents.codex")).Icon(menuIcon("sparkles")).OnClick(func() { defer live.Bump(); open(codexLink(msg)) })
			})
			kit.IconButton("ellipsis", i18n.T("reader.more"), kit.ButtonOpts{Variant: kit.Ghost}).Style(style.TextColor(t.Foreground)).Menu(func(m *ui.Menu) {
				m.Item(i18n.T("reader.save")).Icon(menuIcon("save")).OnClick(func() {
					defer live.Bump()
					r.saveMail()
				})
				m.Item(i18n.T("reader.print")).Icon(menuIcon("printer")).OnClick(func() {
					defer live.Bump()
					r.printMail()
				})
			})
		})
	})
}

// headerRow is the label row under the subject with the AI buttons at its
// right end; they wrap under it when the pane is narrow.
func (r *reader) headerRow() {
	c := ui.Current()
	th := ui.Untrack(c.Theme)
	ui.Row().Style(style.Width(style.Fill), style.Wrap(true), style.Align(style.Center), style.Gap(th.Space(2))).Children(func() {
		ui.Column().Style(style.Grow(1), style.MinWidth(0)).Children(func() { r.labelRow() })
		ui.Row().Style(style.Wrap(true), style.Gap(th.Space(1)), style.Align(style.Center)).Children(func() { r.aiTools() })
	})
}

// starred reports whether all the title bar's actions act on is starred:
// toggle_star unstars only then, else it stars the rest.
func (r *reader) starred() bool {
	msgs := r.msgs
	if r.key[1] != 0 && len(msgs) > 0 { // a message's reader acts on it alone
		msgs = msgs[len(msgs)-1:]
	}
	return len(msgs) > 0 && !slices.ContainsFunc(msgs, func(m core.MessageSummary) bool {
		return !slices.Contains(m.Flags, `\Flagged`)
	})
}

// renderMessages renders a thread's messages, each a paper of its own. A thread of more than
// Settings.ThreadCollapseThreshold messages keeps its newest that many in
// sight; of its history before them, the open ones show and each run of two
// or more folded collapses into a card. A card shows the whole history,
// under one card that collapses it again, open ones and all. A message the
// reader folds stays in sight (historyOpen), not taken into the history.
func (r *reader) renderMessages() {
	c := ui.Current()
	th := ui.Untrack(c.Theme)
	type piece struct {
		history bool // a history card: of msgs[i:j], or, when j is 0, the one that collapses the history
		open    bool // msgs[i] open
		i, j    int
		id      int64 // msgs[i]'s
	}
	// layout is the thread's parts in order, and how many messages before
	// the newest are its history.
	layout := func() ([]piece, int) {
		st := r.p.a.settings
		history := 0 // the messages before the newest kept in sight
		if st.ThreadCollapse {
			history = max(0, len(r.msgs)-st.ThreadCollapseThreshold)
		}
		hidden := func(i int) bool { return i < history && !r.historyShown && !r.historyOpen[r.msgs[i].ID] }
		var out []piece
		if history > 0 && r.historyShown {
			out = append(out, piece{history: true, i: 0, j: 0})
		}
		for i := 0; i < len(r.msgs); {
			m := r.msgs[i]
			if r.open[m.ID] {
				out = append(out, piece{open: true, i: i, id: m.ID})
				i++
				continue
			}
			j := i + 1
			for hidden(i) && j < len(r.msgs) && !r.open[r.msgs[j].ID] && hidden(j) {
				j++
			}
			if j-i >= 2 {
				out = append(out, piece{history: true, i: i, j: j, id: m.ID})
			} else { // in sight, or alone in the history: a card would hide no line
				out = append(out, piece{i: i, id: m.ID})
			}
			i = j
		}
		return out, history
	}
	keyOf := func(p piece) any {
		if p.history {
			return threadHistory{p.id} // 0: the card that collapses the history
		}
		return threadPart{p.id}
	}
	keys := live.F(func() []any {
		pieces, _ := layout()
		ks := make([]any, len(pieces))
		for i, p := range pieces {
			ks[i] = keyOf(p)
		}
		return ks
	})
	entered := false // the parts the thread opens with come at once (#667)
	motion := ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: theme.MotionBase}, Height: true})
	// Each part is kept by its key, a message's open or folded alike, so it
	// grows and shrinks as the message opens, folds or its body reports. A
	// part that comes after the thread opened grows in, and one that goes
	// shrinks away, but an open message's, whose copy of the last frame
	// cannot hold its body's native page. Clipped, a little larger than its
	// content for the hovers that reach past it (the sender's); stretched,
	// not filling the width: its negative margins widen it, keeping its
	// content where the subject is.
	ui.For(keys, func(k any) any { return k }, func(k any) {
		at := func() (piece, int, bool) {
			pieces, history := layout()
			for _, p := range pieces {
				if keyOf(p) == k {
					return p, history, true
				}
			}
			return piece{}, history, false
		}
		open := false
		part := ui.Column().Style(style.AlignSelf(style.Stretch), style.Margin(-th.Space(1), -th.Space(2)), style.Padding(th.Space(1), th.Space(2)), style.Overflow(style.Clip), motion,
			style.When(live.F(func() bool {
				if p, _, ok := at(); ok { // gone, it stays as it was: an open message leaves at once
					open = p.open
				}
				return !open
			}), style.Exit(style.Height(0))))
		if entered {
			part.Style(style.Enter(style.Height(0)))
		}
		part.Children(func() {
			type shown struct {
				p       piece
				history int
			}
			live.On(func() shown { p, history, _ := at(); return shown{p, history} }, func(s shown) {
				p := s.p
				if p.id == 0 && !p.history || p.i >= len(r.msgs) {
					return // gone: the part leaves
				}
				m := r.msgs[p.i]
				switch {
				case p.history && p.j == 0:
					live.Page(func() { r.historyToggle(nil, s.history) })
				case p.history:
					live.Page(func() { r.historyToggle(r.msgs[p.i:p.j], s.history) })
				case p.open:
					r.revealAt(m.ID, part)
					r.message(m)
				default:
					r.folded(m)
				}
			})
		})
	})
	entered = true
}

// revealAt scrolls the messages to message id's top, at the pane's top, once
// e, its part, has been laid out, when it is the one to reveal.
func (r *reader) revealAt(id int64, e ui.Element) {
	c := ui.Current()
	th := ui.Untrack(c.Theme)
	size := e.Size()
	ui.Watch(func() bool { return size.Get().Height > 0 && live.F(func() bool { return r.revealID == id })() }, func(ready, _ bool) {
		if !ready || r.scroll == nil {
			return
		}
		b := e.LayoutBounds()
		slimH := th.Space(11)
		r.scroll.ScrollTo(0, max(0, r.scroll.Y()+b.Y-(r.pane.Y+slimH+th.Space(2))))
		r.revealID = 0
	})
}

// The keys of a thread's parts (renderMessages): a message, open or folded
// (one element, so it resizes rather than one form going as the other
// comes), a history card (by the first message of its run; 0 the one that
// collapses the history).
type (
	threadPart    struct{ id int64 }
	threadHistory struct{ first int64 }
)

// historyToggle is a history card: when hidden is non-empty, a stacked-paper
// card summarizing those hidden messages (up to three participant avatars,
// count, date range and Expand); when hidden is empty, a single paper card
// that collapses the history (its first history messages), folding open ones too.
func (r *reader) historyToggle(hidden []core.MessageSummary, history int) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	if len(hidden) == 0 {
		paperButton(func() {
			r.historyShown = false
			clear(r.historyOpen)
			for _, m := range r.msgs[:history] {
				if r.open[m.ID] {
					delete(r.open, m.ID)
					if b := r.bodies[m.ID]; b != nil {
						b.closeView(true)
					}
				}
			}
		}).Style(style.Width(style.Fill), style.MaxWidth(r.p.a.readerMaxWidth()), style.AlignSelf(style.Center), style.Height(th.Space(11)), style.Gap(th.Space(2.5)), style.Padding(th.Space(2), th.Space(3)), style.Justify(style.Center)).Children(func() {
			foldArrow(180)
			kit.Text(i18n.T("reader.thread.collapse"), t.Text.Xs).Style(style.FontWeight(500)).Style(style.TextColor(t.Foreground))
		})
		return
	}
	avatars := r.historyAvatars(hidden)
	span := historyDateRange(r.p.a.clock.Now(), hidden)
	r.column().Style(style.Padding(0, 0, th.Space(2), 0)).Children(func() {
		kit.Card(ui.Box().Style(style.Position(style.Absolute), style.Left(th.Space(6)), style.Right(th.Space(6)), style.Top(th.Space(2)), style.Height(th.Space(11)), style.ZIndex(-2)).PassThrough(true), kit.ToneOutline)
		kit.Card(ui.Box().Style(style.Position(style.Absolute), style.Left(th.Space(3)), style.Right(th.Space(3)), style.Top(th.Space(1)), style.Height(th.Space(11)), style.ZIndex(-1)).PassThrough(true), kit.ToneOutline)
		paperButton(func() { r.historyShown = true }).Style(style.ZIndex(1), style.AlignSelf(style.Stretch), style.Height(th.Space(11)), style.Gap(th.Space(2.5)), style.Padding(0, th.Space(3))).Children(func() {
			kit.AvatarStack(avatars, th.Space(6))
			kit.Text(i18n.Plural("reader.thread.earlier", len(hidden)), t.Text.Sm).Style(style.FontWeight(500)).Style(style.TextColor(t.Foreground)).Style(style.SingleLine(true)).Style(style.NoShrink(true))
			kit.Text(span, t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.SingleLine(true)).Style(style.Grow(1)).Style(style.Shrink(1))
			kit.Text(i18n.T("reader.thread.expand_action"), t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.SingleLine(true)).Style(style.NoShrink(true))
			foldArrow(0)
		})
	})
}

// historyAvatars collects up to three distinct senders from hidden, in order.
func (r *reader) historyAvatars(hidden []core.MessageSummary) []kit.AvatarStackItem {
	seen := map[string]bool{}
	var out []kit.AvatarStackItem
	for _, m := range hidden {
		name, addr := senderOf(m)
		key := strings.ToLower(cmp.Or(addr, name))
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, kit.AvatarStackItem{Name: name, Image: r.shownAvatar(m)})
		if len(out) == 3 {
			break
		}
	}
	return out
}

// historyDateRange formats the date range covered by hidden (oldest first).
func historyDateRange(now time.Time, hidden []core.MessageSummary) string {
	if len(hidden) == 0 {
		return ""
	}
	first := i18n.FormatDate(hidden[0].SentAt, now)
	last := i18n.FormatDate(hidden[len(hidden)-1].SentAt, now)
	if first == last {
		return first
	}
	return first + " – " + last
}

// paperButton is a paper that clicks: the tint of a hover over its hairline box.
func paperButton(onClick func()) ui.Element {
	b := kit.Card(kit.Pressable(kit.PressableOpts{OnClick: live.H(onClick)}), kit.ToneOutline)
	return b.Style(style.Align(style.Center), style.Hover(style.Background(theme.Of().HoverTint)))
}

// foldArrow is the chevron in the slot a folded row gives it, as wide as an
// open message's fold button: the chevrons line up.
func foldArrow(rot float32) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	ui.Box().Style(style.Width(th.Space(7)), style.Height(th.Space(7))).Style(style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true)).Children(func() {
		ui.Icon(icons.Get("chevron-down")).Style(style.Width(theme.IconSm), style.Height(theme.IconSm)).Style(style.TextColor(t.Muted)).Style(style.Rotate(rot))
	})
}

type badgeState struct {
	report gomail.SecurityReport
	shown  bool
}

func (r *reader) badgeState(sec gomail.SecurityReport) badgeState {
	return badgeState{sec, showSecurity(r.p.a.settings, sec.Status)}
}

// folded is a message as one line on a paper: avatar, sender, the start of
// its text, time, and the chevron that expands it.
func (r *reader) folded(m core.MessageSummary) {
	type row struct {
		from, name, snippet, gist, date string
		avatar                          ui.ImageSource
		blocked                         bool
		badge                           badgeState
		width                           float32
	}
	live.On(func() row {
		n := r.now(m)
		return row{n.From, n.FromName, n.Snippet, r.gist(n.ID), listTime(r.p.a.clock.Now(), n.Date), r.shownAvatar(n), r.isBlocked(n.From), r.badgeState(n.Security), r.p.a.readerMaxWidth()}
	}, func(row) { r.foldedRow(r.now(m)) })
}

func (r *reader) foldedRow(m core.MessageSummary) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	name, _ := senderOf(m)
	avatar := r.shownAvatar(m) // else its initial
	r.column().Children(func() {
		// 44 high from its content: the paper's 2 and the avatar's 4 above it, as an open message's header has them, so its avatar stays exactly where it was.
		paperButton(func() { r.toggle(m.ID) }).Style(style.AlignSelf(style.Stretch), style.Gap(th.Space(2.5)), style.Padding(th.Space(0.5), th.Space(3))).Children(func() {
			kit.AvatarImage(name, avatar).Style(style.Margin(th.Space(1), 0))
			ui.Text(name).Style(style.FontWeight(500), style.SingleLine(true), style.NoShrink(true))
			if r.isBlocked(m.From) {
				kit.Badge(i18n.T("reader.blocked_badge"))
			}
			r.securityBadge(m.ID, m.Security)
			if g := r.gist(m.ID); g != "" { // a step darker than the text it stands for, and marked the AI's
				ui.Row().Style(style.Grow(1), style.Shrink(1), style.Gap(th.Space(1)), style.Align(style.Center)).Children(func() {
					ui.Text(g).Style(style.TextColor(t.Subdued), style.SingleLine(true), style.Shrink(1))
					mark := ui.Box().Style(style.NoShrink(true)).Label(i18n.T("reader.gist")).Children(func() {
						ui.Icon(icons.Get("sparkles")).Style(style.Width(theme.IconXs), style.Height(theme.IconXs)).Style(style.TextColor(t.Idle))
					})
					kit.TooltipLabelled(mark, i18n.T("reader.gist"))
				})
			} else {
				ui.Text(m.Snippet).Style(style.TextColor(t.Muted), style.SingleLine(true), style.Grow(1), style.Shrink(1))
			}
			kit.Text(listTime(r.p.a.clock.Now(), m.SentAt), t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.NoShrink(true))
			foldArrow(0)
		})
	})
}

func (r *reader) inJunk(m core.MessageSummary) bool {
	if r.p == nil || r.p.a == nil || r.p.a.mail == nil {
		return false
	}
	if f, ok := findFolder(r.p.a.mail.folders, m.FolderID); ok && f.Role == "junk" {
		return true
	}
	for _, fid := range m.FolderIDs {
		if f, ok := findFolder(r.p.a.mail.folders, fid); ok && f.Role == "junk" {
			return true
		}
	}
	return false
}

// shownAvatar is an avatar the thread already shows for m's sender: m's,
// read when it was open, else one of the sender's other messages'. Only
// those: an avatar loads as its message allows (loadAvatar).
func (r *reader) shownAvatar(m core.MessageSummary) ui.ImageSource {
	if r.inJunk(m) {
		return nil
	}
	fraud := m.Security.Status == gomail.SecurityFraud
	if b := r.bodies[m.ID]; b != nil && b.avatar != nil {
		if fraud && (b.avatarSource == "carddav" || !b.avatarAllow) {
			return nil
		}
		return b.avatar
	}
	_, addr := sender(m.From)
	if addr == "" {
		return nil
	}
	for _, b := range r.bodies {
		if _, from := sender(b.msg.From); b.avatar != nil && !b.msg.InJunk && strings.EqualFold(from, addr) {
			if fraud && (b.avatarSource == "carddav" || !b.avatarAllow) {
				continue
			}
			return b.avatar
		}
	}
	return nil
}

// sender splits a From into a name to show and the address.
func sender(from string) (name, addr string) {
	if a, err := mail.ParseAddress(from); err == nil {
		return cmp.Or(a.Name, a.Address), a.Address
	}
	return from, ""
}

// senderOf returns m's display name (falling back to m.FromName when From is a
// bare address) and parsed address without mutating m.From.
func senderOf(m core.MessageSummary) (name, addr string) {
	name, addr = sender(m.From)
	return cmp.Or(m.FromName, name), addr
}

// recipients is the header's line of who a message went to: the user's
// address that got it (its sidebar name, else "me") and how
// many others, To and Cc together; when the user is only Cc'd, To's first and
// the user under Cc; when neither (Bcc, a list), To's first; with no To or Cc,
// the account.
func (r *reader) recipients(m core.MessageSummary) string {
	mine := r.p.a.ownAddress         // an account's address or one of its identities
	me := func(addr string) string { // which address got it shows in the expanded recipients
		return cmp.Or(r.alias(addr), i18n.T("reader.me"))
	}
	type who struct{ name, addr string }
	parse := func(list []string) []who {
		var out []who
		for _, s := range list {
			name, addr := sender(s)
			out = append(out, who{name, addr})
		}
		return out
	}
	to, cc := parse(m.To), parse(m.Cc)
	more := func(first string, others int) string {
		if others == 0 {
			return first
		}
		return i18n.Tf("reader.recipients_more", first, others)
	}
	isMine := func(w who) bool { return mine(w.addr) }
	if i := slices.IndexFunc(to, isMine); i >= 0 {
		return i18n.Tf("reader.to", more(me(to[i].addr), len(to)+len(cc)-1))
	}
	if i := slices.IndexFunc(cc, isMine); i >= 0 {
		line := i18n.Tf("reader.cc", more(me(cc[i].addr), len(cc)-1))
		if len(to) > 0 {
			line = i18n.Tf("reader.to", more(to[0].name, len(to)-1)) + " · " + line
		}
		return line
	}
	switch {
	case len(to) > 0:
		return i18n.Tf("reader.to", more(to[0].name, len(to)+len(cc)-1))
	case len(cc) > 0:
		return i18n.Tf("reader.cc", more(cc[0].name, len(cc)-1))
	}
	return i18n.Tf("reader.to", me(r.accountOf(m)))
}

// alias is the sidebar name of the user's account at addr; "" when unset or not the user's.
func (r *reader) alias(addr string) string {
	for _, acc := range r.p.a.accounts {
		if strings.EqualFold(acc.Email, addr) {
			return acc.Alias
		}
	}
	return ""
}

// accountOf is the address of the account message m is in.
func (r *reader) accountOf(m core.MessageSummary) string {
	if f, ok := r.p.folder(m.FolderID); ok {
		for _, acc := range r.p.a.accounts {
			if acc.ID == f.AccountID {
				return acc.Email
			}
		}
	}
	return ""
}

// recipientsLine is recipients, which opens the message's details: every
// address, its date and the account it is in.
func (r *reader) recipientsLine(m core.MessageSummary, b *msgBody) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	text := r.recipients(m)
	open := r.detailsOpen && r.detailsID == m.ID
	// Its hover clears the text by its padding; the margin keeps the text where it was.
	e := kit.Pressable(kit.PressableOpts{OnClick: func() { defer live.Bump(); r.detailsOpen, r.detailsID = !open, m.ID }}).
		Style(style.Gap(th.Space(0.5))).Style(style.Align(style.Center)).Style(style.Padding(0, th.Space(1))).Style(style.Margin(0, -th.Space(1))).Style(style.Radius(t.Radius.Sm)).
		Label(text).Expanded(open).Style(style.Shrink(1))
	fg := t.Muted
	if open {
		e.Style(style.Background(t.Hover))
		fg = t.Foreground
	}
	e.Children(func() {
		kit.Text(text, t.Text.Xs).Style(style.TextColor(fg)).Style(style.Shrink(1))
		chev := ui.Icon(icons.Get("chevron-down")).Style(style.Width(theme.IconXs), style.Height(theme.IconXs)).Style(style.TextColor(t.Muted), style.NoShrink(true))
		if open {
			chev.Style(style.Rotate(180))
		}
	})
	if open {
		r.details(e, m, b)
	}
}

// details lists who sent message m and to whom, its reply-to, date and,
// with more than one account, the account; the values select to copy.
func (r *reader) details(anchor ui.Element, m core.MessageSummary, b *msgBody) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	now := r.p.a.clock.Now()
	var replyTo []string
	if b != nil && b.msg.ReplyTo != "" {
		replyTo = splitAddresses(b.msg.ReplyTo)
	}
	date := m.SentAt.In(now.Location())
	kit.PopoverPanel(anchor, live.Sig(&r.detailsOpen), kit.Below(style.Start), func(panel ui.Element) {
		// The overlay is outside the reader's scroll tree. Forward vertical
		// motion without making the selectable addresses click-through.
		panel.OnScroll(func(ev ui.ScrollEvent) bool {
			s := r.scroll
			if s == nil || ev.DY == 0 {
				return false
			}
			s.ScrollTo(s.X(), s.Y()+ev.DY)
			return true
		})
		cut := map[string]bool{} // values cut to fit, by their text
		// A value cut to fit copies whole: a selection there holds only what shows.
		copyWhole := func(parts []ui.SelectedText) transfer.Data {
			var out []string
			for _, p := range parts {
				if cut[p.Text] {
					out = append(out, p.Text)
				} else {
					out = append(out, string([]rune(p.Text)[p.Start:p.End]))
				}
			}
			return transfer.TextData(strings.Join(out, "\n"))
		}
		ui.Column().Style(style.Width(theme.DetailsWidth), style.Gap(th.Space(2))).Label(i18n.T("reader.details")).Selectable().CopyData(copyWhole).Children(func() {
			row := func(key int, label, fallbackName string, values []string) {
				if len(values) == 0 {
					return
				}
				ui.Row().Key(key).Style(style.Gap(th.Space(3)), style.Align(style.Start)).Children(func() {
					kit.Text(label, t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.Width(theme.DetailsLabel)).Style(style.NoShrink(true)).Unselectable()
					ui.Column().Style(style.Grow(1), style.Shrink(1), style.Gap(th.Space(1))).Children(func() {
						for _, v := range values {
							r.detailsValue(v, fallbackName, cut)
						}
					})
				})
			}
			row(0, i18n.T("reader.details.from"), m.FromName, []string{m.From})
			row(1, i18n.T("reader.details.to"), "", m.To)
			row(2, i18n.T("reader.details.cc"), "", m.Cc)
			row(3, i18n.T("reader.details.reply_to"), "", replyTo)
			row(4, i18n.T("reader.details.date"), "", []string{i18n.FullDate(date) + " " + i18n.T(fmt.Sprintf("mail.weekday.%d", date.Weekday())) + " " + i18n.FormatTime(date)})
			if acc := r.accountOf(m); acc != "" && len(r.p.a.accounts) > 1 {
				row(5, i18n.T("reader.details.account"), "", []string{acc})
			}
		})
	})
}

// detailsValue is a value of details: an address as Name <address>, the
// address quieter, anything else (the date) as it is. One line, cut to fit
// (noted in cut), whole on hover.
func (r *reader) detailsValue(raw, fallbackName string, cut map[string]bool) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	name, addr := sender(raw)
	if fallbackName != "" {
		name = fallbackName
	}
	spans := []ui.Span{{Text: name}}
	if addr != "" && addr != name {
		spans = append(spans, ui.Span{Text: " <" + addr + ">", Style: style.TextColor(t.Muted)})
	}
	e := ui.Spans(spans).Style(style.FontSize(t.Text.Xs), style.SingleLine(true))
	text := ui.ShapeRichText(spans, style.FontSize(t.Text.Xs), 0)
	if text.Width > theme.DetailsWidth-theme.DetailsLabel-th.Space(3) {
		var b strings.Builder
		for _, sp := range spans {
			b.WriteString(sp.Text)
		}
		cut[b.String()] = true
		kit.Tooltip(e, b.String())
	}
}

// splitAddresses is a header's list of addresses, or the header as one when
// it does not parse.
func splitAddresses(header string) []string {
	list, err := mail.ParseAddressList(header)
	if err != nil {
		return []string{header}
	}
	out := make([]string, len(list))
	for i, a := range list {
		out[i] = a.String()
	}
	return out
}

// message is a message in full: who, to whom (with the remote images that
// wait) and when, the fold button when the thread has others, the AI area
// and plugin cards, the body (or its translation) and the attachments.
func (r *reader) message(m core.MessageSummary) {
	c := ui.Current()
	th := ui.Untrack(c.Theme)
	// An expanded message sits directly on the reading sheet (no outer card border),
	// indented 12 each side so its avatar lines up with the subject and folded rows.
	r.column().Style(style.Padding(th.Space(2), th.Space(3), th.Space(2.5)), style.Gap(th.Space(3.5))).Children(func() {
		// the header, 14 above what follows; the AI parts, alerts and body in a column of their own 10 apart
		ui.Column().Style(style.Width(style.Fill), style.Gap(th.Space(2.5))).Children(func() {
			r.messageHead(m)
			live.Page(func() { r.messageNotices(r.now(m)) })
			r.messageBody(m)
		})
		live.Page(func() { r.messageFoot(r.now(m)) })
	})
}

// now is m as the thread has it now: a part stays while its message's
// flags or security change, so what its Pages show reads them here.
func (r *reader) now(m core.MessageSummary) core.MessageSummary {
	for _, x := range r.msgs {
		if x.ID == m.ID {
			return x
		}
	}
	return m
}

// messageSecurity is what m's sender checks say: the body's once read, the
// listed warning before.
func (r *reader) messageSecurity(m core.MessageSummary) gomail.SecurityReport {
	b := r.bodies[m.ID]
	var sec gomail.SecurityReport
	if b != nil && b.ready {
		sec = b.msg.Security
	} else {
		sec = gomail.EvaluateSecurity(m.From, "")
	}
	if gomail.SecurityRank(m.Security.Status) > gomail.SecurityRank(sec.Status) { // the listed warning, before the body loads
		sec = m.Security
	}
	return sec
}

// Keep the recipient popover and its text selection alive while other parts
// of the message (avatar, security, images, AI cards) finish loading.
func (r *reader) messageHead(m core.MessageSummary) {
	type header struct {
		from, name  string
		via         core.SimpleLoginVia
		relay, fold bool
	}
	live.On(func() header {
		n := r.now(m)
		k := header{from: n.From, name: n.FromName, relay: n.Via != nil, fold: len(r.msgs) > 1}
		if n.Via != nil {
			k.via = *n.Via
		}
		return k
	}, func(header) { r.senderRow(r.now(m)) })
}

func (r *reader) senderRow(m core.MessageSummary) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	name, addr := senderOf(m)
	// The sender, its avatar or name, opens its actions (block, copy,
	// mail from them); it no longer folds.
	target := cmp.Or(addr, m.From)
	senderActions := func(e ui.Element) {
		if target != "" {
			e.Menu(func(menu *ui.Menu) { r.senderMenu(menu, addr, target, m.ID, r.messageSecurity(r.now(m))) })
		}
	}
	ui.Row().Style(style.Gap(th.Space(2.5)), style.Align(style.Center), style.Margin(0, 0, th.Space(1.5), 0)).Children(func() {
		// At its folded row's place (the paper's padding and this margin), so it stays still as the message opens.
		avatar := kit.Pressable(kit.PressableOpts{}).Style(style.NoShrink(true)).Style(style.Radius(t.Radius.Lg)).Label(target).
			Style(style.AlignSelf(style.Start)).Style(style.Margin(th.Space(1), 0, 0, 0))
		senderActions(avatar)
		avatar.Children(func() {
			live.Page(func() {
				b := r.bodies[m.ID]
				// Until the avatar is fetched or refused, a pulse, or in a thread what
				// its folded row showed (no grey flash as it opens); then the image or
				// the initial.
				switch loading := b == nil || b.err == nil && !b.ready || b.avatarRun.loading; {
				case loading && len(r.msgs) == 1:
					kit.Skeleton(th.Space(8), th.Space(8)).Style(style.Radius(t.Radius.Lg)).Style(style.NoShrink(true)).Label(name)
				case loading:
					kit.AvatarImage(name, r.shownAvatar(m))
				default:
					kit.AvatarImage(name, b.avatar)
				}
			})
		})
		// The name's line tops the avatar, whose margin keeps it where its folded row had it.
		ui.Column().Style(style.Shrink(1), style.Gap(th.Space(0.5)), style.AlignSelf(style.Start), style.Margin(th.Space(1), 0, 0, 0)).Children(func() {
			ui.Row().Style(style.Wrap(true), style.Gap(th.Space(1.5)), style.Align(style.Center)).Children(func() {
				// Its hover clears the text by its padding; the margin keeps the text where it was.
				who := kit.Pressable(kit.PressableOpts{}).Style(style.Gap(th.Space(1))).Style(style.Align(style.Center)).Label(target).
					Style(style.Padding(th.Space(0.5), th.Space(1.5))).Style(style.Margin(-th.Space(0.5), -th.Space(1.5))).Style(style.Radius(t.Radius.Md))
				senderActions(who)
				who.Children(func() {
					ui.Text(name).Style(style.FontWeight(500), style.SingleLine(true))
					shown := addr
					if m.Via != nil && m.Via.SenderEmail != "" { // SimpleLogin's real sender; From stays its reverse alias (ADR 0053)
						shown = m.Via.SenderEmail
					}
					if shown != "" && shown != name { // Name <address>, the address quieter
						kit.Text("<"+shown+">", t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.SingleLine(true)).Style(style.Shrink(1))
					}
					ui.Icon(icons.Get("chevron-down")).Style(style.Width(theme.IconXs), style.Height(theme.IconXs)).Style(style.TextColor(t.Muted))
				})
				live.Show(func() bool { return r.isBlocked(m.From) }, func() {
					badge := kit.Pressable(kit.PressableOpts{})
					senderActions(badge)
					badge.Children(func() {
						kit.Badge(i18n.T("reader.blocked_badge"))
					})
				})
				switch {
				case m.Via != nil && m.Via.Relay == core.RelayApple: // Apple's private relay (ADR 0058)
					text := i18n.T("reader.applerelay.via")
					if m.Via.Alias != "" {
						text = i18n.Tf("reader.simplelogin.via", m.Via.Alias)
					}
					via := kit.Badge(text)
					kit.TooltipLabelled(via, i18n.Tf("reader.applerelay.via.help", addr))
				case m.Via != nil:
					via := kit.Badge(i18n.Tf("reader.simplelogin.via", m.Via.Alias))
					kit.TooltipLabelled(via, i18n.Tf("reader.simplelogin.via.help", m.Via.Alias, addr))
				}
				live.On(func() badgeState { return r.badgeState(r.messageSecurity(r.now(m))) }, func(s badgeState) { r.securityBadge(m.ID, s.report) })
				live.On(func() [2]bool { return [2]bool{m.ID == r.unsubMessage(), r.isUnsubscribing(m.ID, r.bodies[m.ID])} }, func([2]bool) { r.unsubInline(m.ID, r.bodies[m.ID]) })
			})
			ui.Row().Style(style.Wrap(true), style.Gap(th.Space(1.5)), style.Align(style.Center)).Children(func() {
				type recipientsKey struct {
					text, to, cc, replyTo, account string
					date                           time.Time
					open                           bool
				}
				live.On(func() recipientsKey {
					n := r.now(m)
					k := recipientsKey{text: r.recipients(n), date: n.Date, open: r.detailsOpen && r.detailsID == m.ID}
					if k.open {
						k.to, k.cc = strings.Join(n.To, "\x00"), strings.Join(n.Cc, "\x00")
						if b := r.bodies[m.ID]; b != nil {
							k.replyTo = b.msg.ReplyTo
						}
						if len(r.p.a.accounts) > 1 {
							k.account = r.accountOf(n)
						}
					}
					return k
				}, func(recipientsKey) { r.recipientsLine(r.now(m), r.bodies[m.ID]) })
				live.Page(func() {
					b := r.bodies[m.ID]
					r.trackersNote(b)
					r.openpgpNote(b)
					r.imagesNote(r.now(m), b, addr)
				})
			})
		})
		ui.Spacer()
		if r.inServerDrafts(m) {
			kit.Button(i18n.T("reader.edit_draft"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm, Icon: "square-pen"}).
				Style(style.NoShrink(true), style.AlignSelf(style.Start)).OnClick(func() { defer live.Bump(); r.p.a.openServerDraft(m.ID) })
		}
		// on the name's line: its middle, a smaller text's and the chevron's
		kit.Text(live.F(func() string { return senderDate(r.p.a.clock.Now(), r.now(m).SentAt) }), t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.NoShrink(true)).Style(style.AlignSelf(style.Start)).Style(style.Margin(th.Space(1.5), 0, 0, 0))
		if len(r.msgs) > 1 { // only a thread of more than one message folds
			fold := kit.Pressable(kit.PressableOpts{OnClick: func() { defer live.Bump(); r.toggle(m.ID) }}).
				Style(style.Width(th.Space(7)), style.Height(th.Space(7))).Style(style.Radius(t.Radius.Md)).Style(style.Align(style.Center), style.Justify(style.Center)).Style(style.NoShrink(true)).Label(i18n.T("reader.fold")).
				Style(style.AlignSelf(style.Start))
			fold.Children(func() {
				ui.Icon(icons.Get("chevron-down")).Style(style.Width(theme.IconSm), style.Height(theme.IconSm), style.TextColor(t.Muted), style.Rotate(180))
			})
			kit.TooltipLabelled(fold, i18n.T("reader.fold"))
		}
	})
}

func (r *reader) messageNotices(m core.MessageSummary) {
	b := r.bodies[m.ID]
	r.aiArea(m)
	r.cards(m)
	switch {
	case b != nil && b.err != nil && !b.read.loading:
		kit.Alert(kit.ToneDanger, humanize(b.err), func() {
			kit.Button(i18n.T("common.retry"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm, Tone: kit.ToneDanger}).Style(style.NoShrink(true)).OnClick(func() { defer live.Bump(); r.loadBody(m.ID) })
			r.p.a.reportButton(b.err, kit.ToneDanger)
		})
		return
	case b == nil || !b.ready:
		kit.Spinner()
		return
	}
	bodyBlocked := b.msg.RemoteImagesBlocked > 0 && !b.remote && !b.trusted
	if b.imageErr != nil {
		kit.Alert(kit.ToneDanger, humanize(b.imageErr), func() {
			kit.Button(i18n.T("common.retry"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm, Tone: kit.ToneDanger}).Style(style.NoShrink(true)).OnClick(func() { defer live.Bump(); r.loadImages(m.ID, false) })
		})
	}
	if b.imgFailed > 0 && !bodyBlocked {
		kit.Alert(kit.ToneWarning, i18n.Tf("reader.images_failed", b.imgFailed), func() {
			kit.Button(i18n.T("common.retry"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm, Tone: kit.ToneWarning}).Style(style.NoShrink(true)).OnClick(func() {
				defer live.Bump()
				b.imgFailed = 0
				r.p.a.plat.ReloadImages(m.ID, false)
			})
		})
	}
	r.translationState(m)
}

// messageBody is an open message's body page, once read: laid out unseen
// until it paints, then shown. It is made anew only as the page or its
// readiness changes, not with what is around it.
func (r *reader) messageBody(m core.MessageSummary) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	type state struct {
		view     ui.NativeWebView
		drawable bool
	}
	live.On(func() state {
		if b := r.bodies[m.ID]; b != nil && b.ready && b.err == nil && b.view != nil {
			return state{b.view, b.drawable()}
		}
		return state{}
	}, func(st state) {
		if st.view == nil {
			return
		}
		b := r.bodies[m.ID]
		// a line until the page reports; rounded, so a mail filled edge to edge
		// with its own color sits as a card. On Linux, GTK3's X11 shape-mask
		// clipping leaves stair-stepped corner fringes, so Body.tsx rounds the
		// iframe with CSS instead.
		var wv ui.Element
		if !st.drawable {
			wv = kit.PreparingWebView(st.view)
			size := wv.Size()
			// it paints once it is in sight
			ui.Watch(func() bool {
				size.Get()
				if r.scroll != nil {
					r.scroll.Y()
				}
				box := wv.Bounds()
				return box.W > 0 && box.H > 0 && r.pane.H > 0 && box.Y < r.pane.Y+r.pane.H && box.Y+box.H > r.pane.Y
			}, func(seen, _ bool) {
				if seen {
					b.awaitPaint(r.p.a)
				} else {
					b.stopAwaitingPaint()
				}
			})
		} else {
			wv = kit.WebView(st.view)
		}
		wv.Style(style.Height(live.F(func() float32 { // the body read now: a session's switch gives it anew
			if b := r.bodies[m.ID]; b != nil {
				return max(float32(b.height), th.Space(6))
			}
			return th.Space(6)
		})))
		wv.OnScroll(func(ev ui.ScrollEvent) bool { return r.panBody(b, ev) })
		if goos != "linux" {
			wv.Style(style.Radius(t.Radius.Xl), style.Overflow(style.Clip))
		}
		// Where native glass draws (or Reduce Transparency), the page needs no
		// blur of its own; elsewhere it is told what the bars cover of it as
		// the pane scrolls.
		native := ui.NewSignal(false)
		wv.Draw(func(p *ui.Painter, _ ui.Rect) {
			if on := p.NativeGlassSupported() || p.Preferences().ReduceTransparency; on != native.Peek() {
				c.Post(func() { native.Set(on) })
			}
		})
		wvSize := wv.Size()
		ui.Effect(func() {
			wvSize.Get()
			if r.scroll != nil {
				r.scroll.Y()
			}
			live.Rev() // the reply card moves
			if native.Get() {
				r.clearGlass(b)
				return
			}
			r.glass(b, wv.Bounds())
		})
	})
}

// messageFoot is what follows an open message's body: a note that it was cut,
// and its attachments.
func (r *reader) messageFoot(m core.MessageSummary) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	b := r.bodies[m.ID]
	if b == nil || !b.ready || b.err != nil {
		return
	}
	ui.Column().Style(style.Width(style.Fill), style.Gap(th.Space(3.5))).Children(func() {
		if b.cut {
			ui.Row().Style(style.Wrap(true), style.Gap(th.Space(3))).Children(func() {
				kit.Text(i18n.T("reader.truncated"), t.Text.Xs).Style(style.TextColor(t.Muted))
				kit.Button(i18n.T("reader.open_in_browser"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm}).
					OnClick(func() { defer live.Bump(); r.viewInBrowser(m.ID) })
			})
		}
		r.attachments(b)
	})
}

// imagesNote follows the recipients while remote images wait (the body's,
// or the sender's avatar): how many, then 加载 and 信任发件人. A failed
// load is an alert under the header instead.
// unsubInline shows 退订 beside the sender on the thread's newest open
// message whose headers allow unsubscribing, matching the link grammar of
// imagesNote and keeping the top header row dedicated to labels and AI tools.
func (r *reader) unsubInline(id int64, b *msgBody) {
	if id != r.unsubMessage() || b == nil {
		return
	}
	if r.isUnsubscribing(id, b) {
		kit.Spinner()
		return
	}
	kit.Button(i18n.T("reader.unsubscribe"), kit.ButtonOpts{Variant: kit.Link, Size: kit.SizeXs}).
		OnClick(func() { defer live.Bump(); r.unsubscribe(id) })
}

// trackersNote is, in the header's second line, the tracking pixels the
// body's page left out: always, trusted sender or not, so it offers nothing.
func (r *reader) trackersNote(b *msgBody) {
	c := ui.Current()
	if b == nil || !b.ready || b.msg.TrackersBlocked == 0 {
		return
	}
	t, th := theme.Of(), ui.Untrack(c.Theme)
	kit.Text("·", t.Text.Xs).Style(style.TextColor(t.Muted))
	note := ui.Row().Style(style.Gap(th.Space(1)), style.Align(style.Center), style.TextColor(t.Muted)).Children(func() {
		ui.Icon(icons.Get("shield")).Style(style.Width(theme.IconXs), style.Height(theme.IconXs))
		kit.Text(i18n.Tf("reader.trackers_blocked", b.msg.TrackersBlocked), t.Text.Xs)
	})
	kit.Tooltip(note, i18n.T("reader.trackers_tip"))
}

func (r *reader) imagesNote(m core.MessageSummary, b *msgBody, addr string) {
	if b == nil || !b.ready || b.imageErr != nil {
		return
	}
	t := theme.Of()
	bodyBlocked := b.msg.RemoteImagesBlocked > 0 && !b.remote && !b.trusted
	avatarBlocked := addr != "" && b.avatarBlocked && !b.avatarAllow
	if !bodyBlocked && !avatarBlocked {
		return
	}
	n, tip := b.msg.RemoteImagesBlocked, i18n.Tf("reader.remote_blocked", b.msg.RemoteImagesBlocked)
	if !bodyBlocked { // only the avatar waits
		n, tip = 1, i18n.T("reader.avatar_blocked")
	}
	kit.Text("·", t.Text.Xs).Style(style.TextColor(t.Muted))
	kit.Tooltip(kit.Text(i18n.Tf("reader.images_not_loaded", n), t.Text.Xs).Style(style.TextColor(t.Muted)), tip)
	if bodyBlocked && b.imagesLoading {
		kit.Spinner()
		return
	}
	kit.Button(i18n.T("reader.load"), kit.ButtonOpts{Variant: kit.Link, Size: kit.SizeXs}).OnClick(func() { defer live.Bump(); r.loadImages(m.ID, true) })
	if addr != "" && !b.read.loading && !b.msg.InJunk && r.p.a.settings.RemoteImages != "ask" { // core never trusts junk, and "ask" ignores trust
		kit.Button(i18n.T("reader.trust"), kit.ButtonOpts{Variant: kit.Link, Size: kit.SizeXs}).OnClick(func() { defer live.Bump(); r.trustSender(b.msg.From, addr) })
	}
}

// column is the reading pane's centred column for all but a message's
// body: the subject, its tags and labels, the sender, the AI's parts and
// what follows the body, never wider than ReaderMaxWidth.
func (r *reader) column() ui.Element {
	return ui.Column().Style(style.Width(style.Fill), style.MaxWidth(r.p.a.readerMaxWidth()), style.AlignSelf(style.Center))
}

// attachments lists the files attached: a click opens one, Save as copies it;
// when several files are attached, they can be selected and saved together.
func (r *reader) attachments(b *msgBody) {
	c := ui.Current()
	var files []core.AttachmentInfo
	for _, att := range b.msg.Attachments {
		if !att.Inline {
			files = append(files, att)
		}
	}
	if len(files) == 0 {
		return
	}
	t, th := theme.Of(), ui.Untrack(c.Theme)
	multi := len(files) >= 2
	ui.Column().Style(style.Width(style.Fill), style.Gap(th.Space(2))).Children(func() {
		if multi {
			var selCount, selSize, totalSize int
			var selected []core.AttachmentInfo
			for _, att := range files {
				totalSize += att.Size
				if b.attSel[att.ID] {
					selCount++
					selSize += att.Size
					selected = append(selected, att)
				}
			}
			ui.Row().Style(style.Width(style.Fill), style.Gap(th.Space(3)), style.Align(style.Center)).Children(func() {
				all := selCount == len(files)
				kit.Checkbox(live.Sig(&all), i18n.T("reader.attachments.select_all")).OnChange(func() {
					live.Sync()
					defer live.Bump()
					if all {
						if b.attSel == nil {
							b.attSel = map[int64]bool{}
						}
						for _, att := range files {
							b.attSel[att.ID] = true
						}
					} else {
						clear(b.attSel)
					}
				})
				summary := i18n.Plural("reader.attachments.count", len(files)) + " · " + byteSize(totalSize)
				if selCount > 0 {
					summary = i18n.Tf("reader.attachments.selected", selCount, len(files)) + " · " + byteSize(selSize)
				}
				kit.Text(summary, t.Text.Xs).Style(style.TextColor(t.Muted))
				ui.Spacer()
				if selCount > 0 {
					kit.Button(i18n.T("reader.attachments.save_selected"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm, Icon: "download"}).
						OnClick(func() { defer live.Bump(); r.saveAttachments(b.msg.ID, selected) })
				} else {
					kit.Button(i18n.T("reader.attachments.save_all"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm, Icon: "download"}).
						OnClick(func() { defer live.Bump(); r.saveAttachments(b.msg.ID, files) })
				}
			})
		}
		ui.Row().Style(style.Width(style.Fill), style.Wrap(true), style.Gap(th.Space(2))).Children(func() {
			for _, att := range files {
				name := att.Name()
				checked := multi && b.attSel[att.ID]
				chip := ui.Row().Group().Style(style.Width(theme.AttachmentWidth), style.Gap(th.Space(1.5)), style.Padding(th.Space(2), th.Space(2.5)), style.Radius(t.Radius.Lg), style.Align(style.Center))
				dragged := false
				// shortcut: a copy the system removed still drags (a dead file URL), as DragDataFrom cannot decline a drag; stat at drag start once mygo can.
				if path, ok := r.p.a.staged[att.ID]; ok { // dragging it out hands over its copy
					if data, err := transfer.FileData(path); err == nil {
						chip.DragData(data, transfer.DragOptions{Operations: transfer.Copy})
						dragged = true
					}
				}
				if !dragged && r.p.a.downloadState(att.ID) == downloadNone {
					kit.Tooltip(chip, i18n.T("reader.attachments.drag_hint"))
				}
				kit.ChoiceCard(chip, kit.ChoiceCardOpts{Selected: checked}, func() {
					if multi {
						kit.Checkbox(live.Sig(&checked), "").Style(style.NoShrink(true)).Label(i18n.Tf("reader.attachments.select_item", name)).OnChange(func() {
							live.Sync()
							defer live.Bump()
							if checked {
								if b.attSel == nil {
									b.attSel = map[int64]bool{}
								}
								b.attSel[att.ID] = true
							} else {
								delete(b.attSel, att.ID)
							}
						})
					}
					kit.Pressable(kit.PressableOpts{OnClick: func() { defer live.Bump(); r.p.a.openAttachment(att) }}).Style(style.Grow(1)).Style(style.Shrink(1)).Style(style.Gap(th.Space(2.5))).Children(func() {
						if img := r.p.a.typeIcon(iconExt(name)); img != nil {
							ui.Image(func() ui.ImageSource { return img }).Fit(ui.Contain).Style(style.Width(th.Space(8.5)), style.Height(th.Space(8.5))).Style(style.NoShrink(true))
						} else {
							kit.Tile(th.Space(7), th.Space(8.5), kit.ToneTint).Children(func() {
								kit.Text(fileKind(att), t.Text.Xs).Style(style.TextColor(t.Muted))
							})
						}
						ui.Column().Style(style.Shrink(1)).Children(func() {
							ui.Text(name).Style(style.SingleLine(true)) // the name it opens and saves under
							kit.Text(byteSize(att.Size), t.Text.Xs).Style(style.TextColor(t.Muted))
						})
					})
					if r.p.a.downloadState(att.ID) == downloadNone {
						kit.IconButton("download", i18n.T("reader.save_as"), kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeSm}).
							OnClick(func() { defer live.Bump(); r.p.a.saveAttachment(att) })
						return
					}
					// Queued or downloading: a spinner that turns into the cancel under the pointer or keyboard focus.
					ui.Box().Style(style.NoShrink(true)).Children(func() {
						cancel := kit.IconButton("x", i18n.Tf("reader.attachments.cancel_download", name), kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeSm}).
							OnClick(func() { defer live.Bump(); r.p.a.cancelDownload(att.ID) })
						// the cancel shows as the chip is hovered or the cancel has the keyboard's focus; the spinner otherwise
						cancel.Style(style.Opacity(0), style.GroupHover(style.Opacity(1)), style.FocusVisible(style.Opacity(1)))
						ui.Box().Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Align(style.Center), style.Justify(style.Center),
							style.GroupHover(style.Opacity(0))).PassThrough(true).Children(func() {
							kit.Spinner().Style(style.Width(theme.IconSm), style.Height(theme.IconSm)).Label(i18n.Tf("reader.attachments.downloading", name))
						})
					})
				})
			}
		})
	})
}

// fileKind is a short type for an attachment's icon: its extension, else
// its media subtype when that fits the tile, else "FILE".
func fileKind(att core.AttachmentInfo) string {
	if ext := strings.TrimPrefix(filepath.Ext(att.Name()), "."); ext != "" && len(ext) <= 4 {
		return strings.ToUpper(ext)
	}
	// A subtype as long as "octet-stream" overflows the tile (#942).
	if _, sub, _ := strings.Cut(att.ContentType, "/"); sub != "" && len(sub) <= 4 {
		return strings.ToUpper(sub)
	}
	return "FILE"
}

// typeIconPx is the size typeIcon asks for: sharp at up to 4x for the
// attachment tile, as ui does not say the display's scale.
const typeIconPx = 136

// typeIcon is the file manager's icon for files with extension ext, nil
// while it loads, for no ext, or when the platform has none.
func (a *App) typeIcon(ext string) ui.ImageSource {
	if ext == "" {
		return nil
	}
	if img, ok := a.typeIcons[ext]; ok {
		return img
	}
	if a.typeIcons == nil {
		a.typeIcons = map[string]ui.ImageSource{}
	}
	a.typeIcons[ext] = nil
	plat := a.plat
	var img ui.ImageSource
	a.do(func(context.Context) error {
		png, err := plat.TypeIcon(ext, typeIconPx)
		if err == nil {
			img = decodeIcon("image/png", png)
		}
		return nil // without one the tile keeps fileKind's label
	}, func(error) { a.typeIcons[ext] = img })
	return nil
}

// iconExt is name's extension for typeIcon, lower case without the dot:
// "" unless it is 1 to 10 ASCII letters and digits, as it names a file the
// platform writes.
func iconExt(name string) string {
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(name), "."))
	if len(ext) > 10 || strings.ContainsFunc(ext, func(r rune) bool { return (r < 'a' || r > 'z') && (r < '0' || r > '9') }) {
		return ""
	}
	return ext
}

// byteSize is a size in B, KB or MB.
func byteSize(n int) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%d KB", (n+512)/1024)
	}
	return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
}

// Only the per-message 加载 button sets manual. Trust changes and retries
// refresh the page under its existing permission, never creating an exception.
func (r *reader) loadImages(id int64, manual bool) {
	b := r.bodies[id]
	if b == nil {
		return
	}
	b.manualImages = b.manualImages || manual
	b.imageErr = nil
	r.loadAvatar(id, b.avatarAllow || manual)
	if b.view != nil {
		b.imagesLoading = true
		r.p.a.plat.ReloadImages(id, manual)
	}
}

// trustSender trusts addr's remote images from now on (始终信任此发件人)
// and loads them in its messages shown. Core gets the From as sent: a quoted
// local part parses there, its bare address does not.
func (r *reader) trustSender(from, addr string) {
	a, s := r.p.a, r.session
	a.do(func(ctx context.Context) error { return a.svc.TrustImageSender(ctx, from) }, func(err error) {
		if err != nil {
			a.toastErr(err)
			return
		}
		if !r.has(s) {
			return
		}
		for id, b := range r.bodies {
			if _, from := sender(b.msg.From); strings.EqualFold(from, addr) && !b.read.loading && !b.msg.InJunk { // as core: never junk
				r.loadImages(id, false)
			}
		}
	})
}

// The calls of a body's page (view), on the UI thread. Each acts only
// while view is still a page the reader shows: one queued before its
// page was closed, or replaced, is dropped.

// readerOf is the reader whose bodies hold page v: the one shown, or the
// thread kept on screen while a switch's body builds (#667).
func (a *App) readerOf(v ui.NativeWebView) *reader {
	r := a.mail.reader
	if p := r.prev; p != nil {
		for _, b := range p.bodies {
			if b.view != nil && b.view == v {
				return r.on(p)
			}
		}
	}
	return r
}

// BodyHeight is told the height, in CSS pixels, of message's body as its
// page laid it out: its element takes it.
func (a *App) BodyHeight(view ui.NativeWebView, message int64, px int) {
	if b := a.readerOf(view).shown(view, message); b != nil {
		b.height = px
		b.glassSet = false // the page listens now: what it was told before it loaded was dropped
		a.bodyDrawable(b, message)
	}
}

// BodyPainted follows layout and a browser paint opportunity for this binding.
func (a *App) BodyPainted(view ui.NativeWebView, message int64) {
	if b := a.readerOf(view).shown(view, message); b != nil {
		b.painted = true
		a.bodyDrawable(b, message)
	}
}

func (a *App) bodyDrawable(b *msgBody, id int64) {
	if !b.drawable() {
		return
	}
	b.stopAwaitingPaint()
	logBodyTiming(&b.timing, id)
	b.flushPainted()
	if b.printPending {
		b.printPending = false
		r := a.mail.reader
		if a.route.Page == PageMail && r.bodies[id] == b && r.next == [2]int64{} {
			a.plat.Print(id)
		}
	}
}

// BodyLink opens a link of a body's page as one of the native reader's:
// http(s) after the confirmation, mailto in a compose window.
func (a *App) BodyLink(view ui.NativeWebView, link string) {
	if a.readerOf(view).current(view) {
		a.openLink(link)
	}
}

// BodyNavigate goes back or forward for a body's page (⌘[ and ⌘]).
func (a *App) BodyNavigate(view ui.NativeWebView, dir int) {
	if a.readerOf(view).current(view) {
		a.Navigate(dir)
	}
}

// BodySearch opens the search palette for a body's page (⌘F, ⌘K).
func (a *App) BodySearch(view ui.NativeWebView) {
	if a.readerOf(view).current(view) {
		a.openPalette()
	}
}

// BodySave saves the message of a body's page (⌘S).
func (a *App) BodySave(view ui.NativeWebView) {
	if r := a.readerOf(view); r.focusView(view) {
		r.saveMail()
	}
}

// BodyPrint prints the message of a body's page (⌘P).
func (a *App) BodyPrint(view ui.NativeWebView) {
	if r := a.readerOf(view); r.focusView(view) {
		r.printMail()
	}
}

// BodyBuilt is told message's body as its page got it: whether it is only
// the start (ReaderBody.Cut), for the truncated notice, and has the remote
// images (Remote), which hides their notice.
func (a *App) BodyBuilt(view ui.NativeWebView, message int64, cut, remote bool) {
	if b := a.readerOf(view).shown(view, message); b != nil {
		b.cut, b.remote = cut, remote
		b.timing.builtDone()
		if !b.manualImages {
			b.trusted = remote // this build followed core's automatic policy
		}
		if remote || !b.manualImages {
			b.imagesLoading, b.imageErr = false, nil
		}
	}
}

// BodyImagesFailed is told n of message's images could not load:
// the notice offers a retry.
func (a *App) BodyImagesFailed(view ui.NativeWebView, message int64, n int) {
	if b := a.readerOf(view).shown(view, message); b != nil {
		b.imgFailed = n
	}
}

// BodyFailed is told reading message's body with its remote images
// failed: the notice offers a retry.
func (a *App) BodyFailed(view ui.NativeWebView, message int64, err error) {
	if b := a.readerOf(view).shown(view, message); b != nil {
		b.imagesLoading, b.imageErr = false, err
	}
}

// senderDate is a message's time in the sender line: its date as the list
// and its folded row give it (today, yesterday, the weekday this week, else
// the locale's numeric date), with the hour.
func senderDate(now, t time.Time) string {
	clock := i18n.FormatTime(t.In(now.Location()))
	if day := listTime(now, t); day != clock {
		return day + " " + clock
	}
	return i18n.T("reader.today") + " " + clock
}

// unsubMessage is the message the thread's 退订 acts on (unsubInline): the
// newest open one whose headers allow it, as its list's mail in a thread
// all would.
func (r *reader) unsubMessage() int64 {
	for i := len(r.msgs) - 1; i >= 0; i-- {
		if id := r.msgs[i].ID; r.open[id] {
			if b := r.bodies[id]; b != nil && b.unsub.Method != "" {
				return id
			}
		}
	}
	return 0
}

func (r *reader) isUnsubscribing(id int64, b *msgBody) bool {
	return (b != nil && b.unsubbing) || (r.p != nil && r.p.unsubbing[id])
}

// unsubscribe is a message's 退订, by its headers: one-click asks first, a
// web page opens after the link confirmation, a mailto drafts.
func (r *reader) unsubscribe(id int64) {
	b := r.bodies[id]
	if b == nil || r.isUnsubscribing(id, b) {
		return
	}
	switch b.unsub.Method {
	case core.UnsubscribeOneClick:
		r.unsubAsk, r.unsubDlg = id, true
	case core.UnsubscribeWeb:
		r.p.a.openLink(b.unsub.URL)
	case core.UnsubscribeMail:
		r.sendUnsubscribe(id)
	}
}

// sendUnsubscribe has core unsubscribe from message id: a one-click result
// toasts (a failure offers the page in the browser), a draft opens in a
// compose window, never sent.
func (r *reader) sendUnsubscribe(id int64) {
	a, b := r.p.a, r.bodies[id]
	if b == nil || r.isUnsubscribing(id, b) {
		return
	}
	b.unsubbing = true
	u := b.unsub
	var res core.UnsubscribeResult
	a.do(func(ctx context.Context) (err error) {
		res, err = a.svc.Unsubscribe(ctx, id)
		return err
	}, func(err error) {
		b.unsubbing = false
		a.unsubscribed(u, res, err)
	})
}

// unsubscribed tells what core's Unsubscribe by u did: a one-click result
// toasts (a failure offers the page in the browser), a draft opens in a
// compose window, never sent.
func (a *App) unsubscribed(u core.Unsubscribe, res core.UnsubscribeResult, err error) {
	a.mailWritten() // a mailto: unsubscribe leaves a draft
	switch {
	case err != nil:
		a.toastErr(err)
	case res.DraftID != 0:
		a.plat.OpenCompose(res.DraftID)
	case res.Failure == "":
		a.toastAs(kit.ToastSuccess, i18n.Tf("reader.unsubscribe.sent", res.Host))
	default:
		msg := i18n.Tf("reader.unsubscribe.failed."+res.Failure, res.Host, strconv.Itoa(res.Status))
		a.toasts = append(a.toasts, ui.Toast{ID: msg, Title: msg, Type: kit.ToastError,
			Action: i18n.T("reader.unsubscribe.open"), OnAction: func() { defer live.Bump(); a.openLink(u.URL) }})
	}
}

// unsubscribeDialog confirms a one-click unsubscribe: the host the request
// goes to in bold, and the list's name; 退订 sends it.
func (r *reader) unsubscribeDialog() {
	if !r.unsubDlg {
		return
	}
	id, b := r.unsubAsk, r.bodies[r.unsubAsk]
	unsubscribeDialog(&r.unsubDlg, b.unsub, func() { r.sendUnsubscribe(id) })
}

// unsubAsked is whether the one-click unsubscribe dialog shows: asked, for a
// body that offers it.
func (r *reader) unsubAsked() bool {
	b := r.bodies[r.unsubAsk]
	return r.unsubDlg && b != nil && b.unsub.Method == core.UnsubscribeOneClick
}

// attachmentConflictDialog asks what to do when batch-saving attachments into
// a directory that already holds files of the same name.
// It is made as it opens; the ask is forgotten as it closes.
func (r *reader) attachmentConflictDialog() {
	ui.Watch(live.F(func() bool { return r.attConflictDlg }), func(on, was bool) {
		if was && !on {
			r.attConflict = attConflictAsk{}
		}
	})
	live.Show(func() bool { return r.attConflictDlg && len(r.attConflict.conflicts) > 0 }, r.attachmentConflictView)
}

func (r *reader) attachmentConflictView() {
	c := ui.Current()
	th := ui.Untrack(c.Theme)
	opts := kit.DialogOpts{
		Alert: true,
		Desc:  i18n.Plural("reader.attachments.conflict_desc", len(r.attConflict.conflicts)),
		Close: i18n.T("common.close"),
	}
	kit.Dialog(live.Sig(&r.attConflictDlg), i18n.T("reader.attachments.conflict_title"), opts, func() {
		ui.Column().Style(style.Gap(th.Space(1))).Children(func() {
			for _, name := range r.attConflict.conflicts {
				ui.Text(name).Style(style.FontWeight(500), style.SingleLine(true))
			}
		})
	}, func() { // the design's three choices; Esc and the close button cancel
		kit.Button(i18n.T("reader.attachments.conflict_skip"), kit.ButtonOpts{Variant: kit.Outline}).OnClick(func() {
			defer live.Bump()
			r.resolveAttachmentConflict(attConflictSkip)
		})
		kit.Button(i18n.T("reader.attachments.conflict_replace"), kit.ButtonOpts{Variant: kit.Outline, Tone: kit.ToneDanger}).OnClick(func() {
			defer live.Bump()
			r.resolveAttachmentConflict(attConflictReplace)
		})
		kit.Button(i18n.T("reader.attachments.conflict_keep_both"), kit.ButtonOpts{}).AutoFocus().OnClick(func() {
			defer live.Bump()
			r.resolveAttachmentConflict(attConflictKeepBoth)
		})
	})
}

// unsubscribeDialog confirms a one-click unsubscribe by u while open: the
// host the request goes to in bold, and the list's name; 退订 runs send.
func unsubscribeDialog(open *bool, u core.Unsubscribe, send func()) {
	t := theme.Of()
	opts := kit.DialogOpts{Size: kit.DialogSm, Alert: true, Desc: i18n.T("reader.unsubscribe.desc"), Close: i18n.T("common.close")}
	kit.Dialog(live.Sig(open), i18n.T("reader.unsubscribe.title"), opts, func() {
		ui.Text(u.Host).Style(style.FontWeight(500))
		if u.List != "" {
			kit.Text(i18n.Tf("reader.unsubscribe.list", u.List), t.Text.Xs).Style(style.TextColor(t.Muted))
		}
	}, func() {
		kit.Button(i18n.T("common.cancel"), kit.ButtonOpts{Variant: kit.Outline}).OnClick(func() {
			defer live.Bump()
			*open = false
		})
		kit.Button(i18n.T("reader.unsubscribe"), kit.ButtonOpts{}).AutoFocus().OnClick(func() {
			defer live.Bump()
			*open = false
			send()
		})
	})
}

// isBlocked is whether from (a From header or its address) is a blocked sender.
func (r *reader) isBlocked(from string) bool {
	return slices.Contains(r.p.a.blocked, gomail.AddrKey(from))
}

// setBlocked blocks or unblocks from's address, in core and then in the
// list shown, so the badge and lists change at once; done follows success.
func (a *App) setBlocked(from string, block bool, done func()) {
	a.do(func(ctx context.Context) error {
		if block {
			return a.svc.BlockSender(ctx, from)
		}
		return a.svc.UnblockSender(ctx, from)
	}, func(err error) {
		a.mailWritten() // the sender's mail leaves or comes back to the counts
		if err != nil {
			a.toastErr(err)
			return
		}
		key := gomail.AddrKey(from)
		l := slices.DeleteFunc(slices.Clone(a.blocked), func(s string) bool { return s == key })
		if block {
			l = append(l, key)
		}
		a.blocked, a.blockedVer = l, a.blockedVer+1
		if done != nil {
			done()
		}
	})
}

// replyItems puts Reply, Reply all and Forward of message msgID at the top of
// its sender's menu. They answer that message, where the title bar answers the
// conversation's newest; none in Junk or Trash, as canReply decides.
func (r *reader) replyItems(m *ui.Menu, msgID int64) {
	i := slices.IndexFunc(r.msgs, func(s core.MessageSummary) bool { return s.ID == msgID })
	if i < 0 || !r.p.canReply(messageItem(r.msgs[i])) {
		return
	}
	msg := r.msgs[i]
	for _, mode := range []string{"reply", "reply_all", "forward"} {
		m.Item(i18n.T("reader." + mode)).Icon(menuIcon(mailActionIcons[mode])).OnClick(func() {
			defer live.Bump()
			r.p.a.draft(msg, r.p.accountOf(msg.FolderID), mode)
		})
	}
	m.Separator()
}

// senderMenu is the sender's actions: reply to, reply to all of or forward
// this message, view them in contacts, copy the address, block or unblock the
// sender, edit labels, or adjust security classification.
func (r *reader) senderMenu(m *ui.Menu, addr, target string, msgID int64, sec gomail.SecurityReport) {
	c := ui.Current()
	r.replyItems(m, msgID)
	if addr != "" {
		m.Item(i18n.T("reader.view_contact")).Icon(menuIcon("contacts")).OnClick(func() {
			defer live.Bump()
			r.p.a.openContact(addr)
		})
	}
	m.Item(i18n.T("reader.copy_address")).Icon(menuIcon("copy")).OnClick(func() {
		defer live.Bump()
		c.WriteClipboard(target)
		r.p.a.toast(i18n.T("reader.address_copied"))
	})
	if b := r.bodies[msgID]; b != nil && b.unsub.Method != "" && !r.isUnsubscribing(msgID, b) {
		m.Item(i18n.T("reader.unsubscribe")).Icon(menuIcon("mail-forbid")).OnClick(func() {
			defer live.Bump()
			r.unsubscribe(msgID)
		})
	}
	if r.isBlocked(target) {
		m.Item(i18n.T("reader.unblock_sender")).Icon(menuIcon("shield")).OnClick(func() {
			defer live.Bump()
			r.p.a.setBlocked(target, false, func() { r.p.a.toast(i18n.T("reader.sender_unblocked")) })
		})
	} else {
		m.Item(i18n.T("reader.block_sender")).Icon(menuIcon("spam")).OnClick(func() {
			defer live.Bump()
			r.p.a.setBlocked(target, true, func() { r.p.a.toast(i18n.T("reader.sender_blocked")) })
		})
	}
	m.Separator()
	labelSubmenu(m, theme.Of(), r.p.a.labels, r.labelState, r.setLabel)
	securitySubmenu(m, r.securityChecked(sec), func(reason string) { r.applySecurity(msgID, reason) })
}

func secWarningText(sec gomail.SecurityReport) string {
	switch sec.WarningKind {
	case gomail.WarnDisplaySpoof:
		return i18n.T("reader.security.spoof_brand")
	case gomail.WarnEmailInName:
		return i18n.T("reader.security.spoof_email")
	case gomail.WarnAuthFailed:
		return i18n.T("reader.security.auth_failed")
	case gomail.WarnAIFraud:
		return i18n.T("reader.security.ai_fraud")
	default:
		return i18n.T("reader.security.warning_generic")
	}
}

func (r *reader) secExplanation(sec gomail.SecurityReport) string {
	switch sec.Reason {
	case "manual_safe":
		return i18n.T("reader.security.manual_safe_desc")
	case "manual_suspicious":
		return i18n.T("reader.security.manual_suspicious_desc")
	case "manual_warning":
		return i18n.T("reader.security.manual_warning_desc")
	}
	switch sec.Status {
	case gomail.SecurityCertifiedBrand:
		return i18n.T("reader.security.certified_desc")
	case gomail.SecurityVerifiedDomain:
		return i18n.T("reader.security.verified_desc")
	case gomail.SecurityNeedsReview:
		if sec.ActualDomain != "" && (sec.DMARCPass || sec.DKIMPass) {
			return i18n.Tf("reader.security.review_authenticated_desc", sec.ActualDomain)
		}
		return i18n.T("reader.security.review_desc")
	case gomail.SecurityFraud:
		return secWarningText(sec)
	case gomail.SecurityNeutral:
		return i18n.T("reader.security.unverified_desc")
	default:
		return ""
	}
}

// applySecurity updates the security classification for a message.
func (r *reader) applySecurity(msgID int64, reason string) {
	a := r.p.a
	// Optimistically update the message's security in the reader for instant feedback
	status, _ := gomail.ManualSecurityStatus(reason)
	sec := gomail.DBToSecurityReport("", "", status, reason)
	for i := range r.msgs {
		if r.msgs[i].ID == msgID {
			r.msgs[i].Security = sec
		}
	}
	if b, ok := r.bodies[msgID]; ok && b != nil {
		b.msg.Security = sec
	}
	ids := []int64{msgID}
	a.writes.Chain("security", func(ctx context.Context) error {
		return a.svc.SetMessageSecurity(ctx, ids, reason)
	}, func(err error) {
		if err != nil {
			a.toastErr(err)
		} else {
			if b, ok := r.bodies[msgID]; ok && b != nil {
				r.loadAvatar(msgID, b.avatarAllow)
			}
			a.toast(i18n.T("reader.security.updated"))
		}
	})
}

// securityItems are the classifications mail can be set to, in the reader's
// menus and a mail row's; checked says which one it has.
func securityItems(m *ui.Menu, checked func(reason string) bool, apply func(reason string)) {
	item := func(label, icon, reason string) {
		m.Item(i18n.T(label)).Icon(menuIcon(icon)).Checked(checked(reason)).OnClick(func() {
			defer live.Bump()
			apply(reason)
		})
	}
	item("mail.security.mark_safe", "circle-check", "manual_safe")
	item("mail.security.mark_suspicious", "triangle-alert", "manual_suspicious")
	item("mail.security.mark_warning", "skull", "manual_warning")
	m.Separator()
	item("mail.security.reset", "refresh-cw", "")
}

// securitySubmenu is securityItems as a menu's submenu.
func securitySubmenu(m *ui.Menu, checked func(reason string) bool, apply func(reason string)) {
	m.Submenu(i18n.T("mail.menu.security"), func(sm *ui.Menu) { securityItems(sm, checked, apply) }).Icon(menuIcon("shield"))
}

func (r *reader) securityChecked(sec gomail.SecurityReport) func(string) bool {
	return func(reason string) bool { return sec.Reason == reason }
}

// securityBadge is the sender's verdict as an icon by the name; hovering it
// explains the verdict, and clicking it opens a menu to adjust the classification.
func (r *reader) securityBadge(msgID int64, sec gomail.SecurityReport) {
	c := ui.Current()
	isManual := gomail.IsManualSecurity(sec.Reason)
	if !isManual && !showSecurity(r.p.a.settings, sec.Status) {
		return
	}
	t, th := theme.Of(), ui.Untrack(c.Theme)
	iconName, label, color := secVisual(t, sec)
	mark := kit.Pressable(kit.PressableOpts{}).Style(style.NoShrink(true)).Label(label).Style(style.Radius(t.Radius.Sm)).Style(style.Padding(th.Space(0.5), th.Space(1)))
	mark.Menu(func(m *ui.Menu) {
		securityItems(m, r.securityChecked(sec), func(reason string) { r.applySecurity(msgID, reason) })
	})
	mark.Children(func() {
		ui.Icon(icons.Fill(iconName)).Style(style.Width(theme.IconXs), style.Height(theme.IconXs)).Style(style.TextColor(color))
	})
	kit.HoverCard(mark, label, theme.SecurityCardWidth, func() {
		ui.Row().Style(style.Gap(th.Space(1.5)), style.Align(style.Center)).Children(func() {
			ui.Icon(icons.Fill(iconName)).Style(style.Width(theme.Icon), style.Height(theme.Icon)).Style(style.TextColor(color))
			kit.Text(label, t.Text.Sm).Style(style.FontWeight(500)).Style(style.TextColor(color))
		})
		kit.Text(r.secExplanation(sec), t.Text.Xs).Style(style.TextColor(t.Foreground))
		kit.Separator(false)
		kit.Text(i18n.T("reader.security.click_to_edit"), t.Text.Xs).Style(style.TextColor(t.Muted))
	})
}

// securityIcon is a mail list row's warning, after the sender's name. Verified
// senders show theirs in the reader only: most rows would carry one.
func securityIcon(st core.Settings, sec gomail.SecurityReport) {
	status := sec.Status
	isManual := sec.Reason == "manual_warning" || sec.Reason == "manual_suspicious"
	if !isManual && (status != gomail.SecurityFraud && status != gomail.SecurityNeedsReview || !showSecurity(st, status)) {
		return
	}
	iconName, label, color := secVisual(theme.Of(), sec)
	ui.Icon(icons.Fill(iconName)).Style(style.Width(theme.IconXs), style.Height(theme.IconXs)).Style(style.NoShrink(true), style.TextColor(color)).Label(label)
}

// showSecurity reports whether the settings show a sender verdict: warnings
// and badges come from the native checks, so neither depends on SecurityAI.
func showSecurity(st core.Settings, status gomail.SecurityStatus) bool {
	switch status {
	case gomail.SecurityFraud, gomail.SecurityNeedsReview:
		return st.SecurityWarnings
	case gomail.SecurityCertifiedBrand, gomail.SecurityVerifiedDomain:
		return st.VerifiedBadge
	}
	return false // neutral is also the zero value of mail not yet checked: no badge
}

// secVisual returns the icon, translated label, and theme color for a security status or manual classification.
func secVisual(t theme.Tokens, sec gomail.SecurityReport) (iconName string, label string, color style.Color) {
	switch sec.Reason {
	case "manual_safe":
		return "circle-check-fill", i18n.T("reader.security.manual_safe_badge"), t.Muted
	case "manual_suspicious":
		return "triangle-alert-fill", i18n.T("reader.security.manual_suspicious_badge"), t.WarningText
	case "manual_warning":
		return "skull-fill", i18n.T("reader.security.manual_warning_badge"), t.DangerText
	}
	switch sec.Status {
	case gomail.SecurityCertifiedBrand:
		return "vip-diamond-fill", i18n.T("reader.security.certified_badge"), t.Unread
	case gomail.SecurityVerifiedDomain:
		return "shield-check-fill", i18n.T("reader.security.verified_badge"), t.SuccessText
	case gomail.SecurityNeedsReview:
		return "triangle-alert-fill", i18n.T("reader.security.review_badge"), t.WarningText
	case gomail.SecurityFraud:
		return "skull-fill", i18n.T("reader.security.fraud_badge"), t.DangerText
	case gomail.SecurityNeutral:
		return "question-fill", i18n.T("reader.security.unverified_badge"), t.Muted
	default:
		return "question-fill", i18n.T("reader.security.unverified_badge"), t.Muted
	}
}

// rawMessage is the message's original, read from the file the backend writes
// it to (RawMessageFile) and removed: a large original does not cross the
// Local API whole.
func rawMessage(ctx context.Context, svc Service, id int64) ([]byte, error) {
	path, err := svc.RawMessageFile(ctx, id)
	if err != nil {
		return nil, err
	}
	defer os.Remove(path)
	return os.ReadFile(path)
}
