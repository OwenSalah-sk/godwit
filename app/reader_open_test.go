package app

import (
	"context"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/ai"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/live"
)

// openRecorder is the App's Service with the calls an open of a mail can
// make recorded by name, in order.
type openRecorder struct {
	Service
	mu    sync.Mutex
	calls []string
}

func (s *openRecorder) rec(m string) {
	s.mu.Lock()
	s.calls = append(s.calls, m)
	s.mu.Unlock()
}

// take returns the calls recorded since the last take.
func (s *openRecorder) take() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.calls
	s.calls = nil
	return out
}

func (s *openRecorder) seen() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.calls)
}

func (s *openRecorder) OpenThread(ctx context.Context, threadID, messageID int64) (core.OpenedThread, error) {
	s.rec("OpenThread")
	return s.Service.OpenThread(ctx, threadID, messageID)
}

func (s *openRecorder) GetThread(ctx context.Context, id int64) (core.Thread, error) {
	s.rec("GetThread")
	return s.Service.GetThread(ctx, id)
}

func (s *openRecorder) ThreadLabels(ctx context.Context, ids []int64) (map[int64][]core.AppliedLabel, error) {
	s.rec("ThreadLabels")
	return s.Service.ThreadLabels(ctx, ids)
}

func (s *openRecorder) GetMessageLazyImages(ctx context.Context, id int64, remote bool) (core.Message, error) {
	s.rec("GetMessageLazyImages")
	return s.Service.GetMessageLazyImages(ctx, id, remote)
}

func (s *openRecorder) ImagesAllowed(ctx context.Context, id int64) (bool, error) {
	s.rec("ImagesAllowed")
	return s.Service.ImagesAllowed(ctx, id)
}

func (s *openRecorder) SetFlags(ctx context.Context, ids []int64, add, remove []string) error {
	s.rec("SetFlags")
	return s.Service.SetFlags(ctx, ids, add, remove)
}

func (s *openRecorder) ThreadDeadline(ctx context.Context, id int64) (core.ReaderDeadline, error) {
	s.rec("ThreadDeadline")
	return s.Service.ThreadDeadline(ctx, id)
}

func (s *openRecorder) ViewWhy(ctx context.Context, id, threadID int64) (core.ViewReason, error) {
	s.rec("ViewWhy")
	return s.Service.ViewWhy(ctx, id, threadID)
}

func (s *openRecorder) UnsubscribeMethod(ctx context.Context, id int64) (core.Unsubscribe, error) {
	s.rec("UnsubscribeMethod")
	return s.Service.UnsubscribeMethod(ctx, id)
}

func (s *openRecorder) PluginCards(ctx context.Context, id int64) ([]core.Card, error) {
	s.rec("PluginCards")
	return s.Service.PluginCards(ctx, id)
}

func (s *openRecorder) PluginTags(ctx context.Context, id int64) ([]core.Tag, error) {
	s.rec("PluginTags")
	return s.Service.PluginTags(ctx, id)
}

func (s *openRecorder) ListSkills(ctx context.Context) ([]core.SkillInfo, error) {
	s.rec("ListSkills")
	return s.Service.ListSkills(ctx)
}

func (s *openRecorder) ListActions(ctx context.Context, kind string) ([]core.ActionInfo, error) {
	s.rec("ListActions")
	return s.Service.ListActions(ctx, kind)
}

func (s *openRecorder) CachedAttachments(ctx context.Context, ids []int64) (map[int64]string, error) {
	s.rec("CachedAttachments")
	return s.Service.CachedAttachments(ctx, ids)
}

func (s *openRecorder) SenderAvatar(ctx context.Context, id int64, remote bool) (core.Avatar, error) {
	s.rec("SenderAvatar")
	return s.Service.SenderAvatar(ctx, id, remote)
}

func (s *openRecorder) ListAddressBooks(ctx context.Context) ([]core.AddressBook, error) {
	s.rec("ListAddressBooks")
	return s.Service.ListAddressBooks(ctx)
}

func (s *openRecorder) QuickReplies(ctx context.Context, id int64) ([]core.QuickReply, error) {
	s.rec("QuickReplies")
	return s.Service.QuickReplies(ctx, id)
}

func (s *openRecorder) MessageGist(ctx context.Context, id int64) (string, error) {
	s.rec("MessageGist")
	return s.Service.MessageGist(ctx, id)
}

func (s *openRecorder) RunSkill(ctx context.Context, name string, t core.Target) (<-chan ai.Event, error) {
	s.rec("RunSkill")
	return s.Service.RunSkill(ctx, name, t)
}

func (s *openRecorder) ContactAvatars(ctx context.Context, addrs []string) ([]core.Avatar, error) {
	s.rec("ContactAvatars")
	return s.Service.ContactAvatars(ctx, addrs)
}

// recordOpens puts an openRecorder in front of the App's Service and the
// reader's reads.
func recordOpens(h *harness) *openRecorder {
	rec := &openRecorder{Service: h.app.svc}
	h.app.svc = rec
	live.Bump()
	r := h.app.mail.reader
	r.getThread, r.openThread, r.getMessage, r.getAvatar, r.runSkill = rec.GetThread, rec.OpenThread, rec.GetMessageLazyImages, rec.SenderAvatar, rec.RunSkill
	r.deadlineFn = rec.ThreadDeadline
	r.cardsFn, r.tagsFn, r.quickFn, r.gistFn, r.skillsFn, r.actionsFn = rec.PluginCards, rec.PluginTags, rec.QuickReplies, rec.MessageGist, rec.ListSkills, rec.ListActions
	return rec
}

// settleOpen lets the refreshes an open caused run out.
func (h *harness) settleOpen() {
	h.t.Helper()
	for range 8 {
		h.advance(refreshEvery)
		time.Sleep(5 * time.Millisecond)
	}
}

// Opening a mail makes one read before its body paints (OpenThread), then
// writes its read flag at once (SetFlags), as before; what shows beside
// the body (reply date, cards, tags, skills, avatar, unsubscribe) is read
// once it has painted, and ImagesAllowed is asked only within the open.
func TestReaderOpenOneCallBeforePaint(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	a := h.deliverOne(accs[0], coretest.Msg("bob@example.com", accs[0].Email, "First thread", "first body"))
	b := h.deliverOne(accs[0], coretest.Msg("carol@example.com", accs[0].Email, "Second thread", "second body"))
	r := h.app.mail.reader
	h.openThread(a.ThreadID)
	h.seeBody(a.ID)
	h.settleOpen()

	rec := recordOpens(h)
	switchTo(h, b.ThreadID)
	vb := unseenBody(h, b.ID)
	for range 10 {
		h.drain()
		h.tt.Frame()
		time.Sleep(2 * time.Millisecond)
	}
	h.until("the read flag written", func() bool { return slices.Contains(rec.seen(), "SetFlags") })
	if got := rec.take(); !slices.Equal(got, []string{"OpenThread", "SetFlags"}) {
		t.Fatalf("calls before the body painted: %v, want [OpenThread SetFlags]", got)
	}
	h.app.BodyHeight(vb, b.ID, 120)
	live.Bump()
	h.app.BodyPainted(vb, b.ID)
	live.Bump()
	want := []string{"ThreadDeadline", "PluginCards", "PluginTags", "ListSkills", "ListActions", "UnsubscribeMethod"}
	h.until("the calls beside the body", func() bool {
		got := rec.seen()
		return !slices.ContainsFunc(want, func(m string) bool { return !slices.Contains(got, m) }) &&
			(slices.Contains(got, "SenderAvatar") || slices.Contains(got, "ListAddressBooks"))
	})
	h.settleOpen()
	for _, m := range rec.seen() {
		switch m {
		case "ImagesAllowed", "GetMessageLazyImages": // OpenThread may come after: the next rows' prefetch
			t.Fatalf("%s after the open: %v", m, rec.seen())
		}
	}
	if r.key[0] != b.ThreadID || !slices.Contains(r.msgs[0].Flags, `\Seen`) {
		t.Fatalf("reader on %v, flags %v", r.key, r.msgs[0].Flags)
	}
}

// A page that never paints (a background window) does not hold what shows
// beside it for ever: it is read after sideCallsWait. The read flag does
// not wait for the paint.
func TestReaderOpenSideCallsWithoutPaint(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	a := h.deliverOne(accs[0], coretest.Msg("bob@example.com", accs[0].Email, "First thread", "first body"))
	rec := recordOpens(h)
	h.plat.paintBody = nil
	h.app.mail.open([]mailItem{{ID: a.ThreadID, Thread: true}}, 0)
	live.Bump()
	h.until("the body read", func() bool { b := h.app.mail.reader.bodies[a.ID]; return b != nil && b.ready })
	h.until("the read flag written", func() bool { return slices.Contains(rec.seen(), "SetFlags") })
	h.drain()
	if slices.Contains(rec.seen(), "ThreadDeadline") {
		t.Fatalf("reply date read before the paint: %v", rec.seen())
	}
	h.advance(sideCallsWait)
	h.until("the reply date read", func() bool { return slices.Contains(rec.seen(), "ThreadDeadline") })
}

// A mail the user leaves before its body paints (a fast keyboard move)
// is still marked read on the server, as the reader shows it read.
func TestReaderMoveBeforePaintMarksRead(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	a := h.deliverOne(accs[0], coretest.Msg("bob@example.com", accs[0].Email, "First thread", "first body"))
	b := h.deliverOne(accs[0], coretest.Msg("carol@example.com", accs[0].Email, "Second thread", "second body"))
	rec := recordOpens(h)
	h.plat.paintBody = nil
	h.app.mail.open([]mailItem{{ID: a.ThreadID, Thread: true}}, 0)
	live.Bump()
	h.until("the first body read", func() bool { bd := h.app.mail.reader.bodies[a.ID]; return bd != nil && bd.ready })
	switchTo(h, b.ThreadID)
	h.until("the second thread shown", func() bool { return h.app.mail.reader.key[0] == b.ThreadID && h.app.mail.reader.loaded })
	h.until("the first mail seen on the server", func() bool {
		m, err := h.app.svc.GetMessage(context.Background(), a.ID, false)
		return err == nil && slices.Contains(m.Flags, `\Seen`)
	})
	if n := slices.Index(rec.seen(), "SetFlags"); n < 0 {
		t.Fatalf("no read flag written: %v", rec.seen())
	}
}

// The next row's open is read while the reader is idle: moving to it shows
// its body with no call before the paint. The row ahead is read first,
// the row behind once the reader has rested prefetchIdle, one at a time.
// An event naming its thread drops it, as does any event naming nothing.
func TestReaderPrefetchedNextPaintsWithoutCall(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	for _, s := range []string{"One", "Two", "Three"} {
		h.deliverOne(accs[0], coretest.Msg("bob@example.com", accs[0].Email, s, s+" body"))
	}
	p, r := h.app.mail, h.app.mail.reader
	h.waitMail("three rows", func() bool { return len(p.shown()) == 3 })
	rows := p.shown()
	p.open(rows, 0)
	h.until("first open painted", func() bool { b := r.bodies[r.newestID()]; return b != nil && b.shown })
	h.settleOpen()
	h.post(r.prefetch) // again, should a refresh have dropped what the paint prefetched
	next := rowRoute(rows[1])
	h.until("the next row prefetched", func() bool { pf := r.pre.opens[next]; return pf != nil && pf.ot != nil })
	if len(r.pre.opens) != 1 { // the first row has no row before it
		t.Fatalf("prefetched %v", r.pre.opens)
	}

	rec := recordOpens(h)
	h.plat.paintBody = nil
	p.open(rows, 1)
	h.until("the next body made", func() bool { return r.key == next && r.loaded && h.plat.view(r.newestID()) != nil })
	if got := rec.take(); slices.ContainsFunc(got, func(m string) bool { return m != "SetFlags" }) {
		t.Fatalf("reads before a prefetched body painted: %v", got)
	}
	v := h.plat.view(r.newestID())
	h.app.BodyHeight(v, r.newestID(), 80)
	live.Bump()
	h.app.BodyPainted(v, r.newestID())
	live.Bump()
	h.until("the calls beside it", func() bool { return slices.Contains(rec.seen(), "ThreadDeadline") })

	// The row ahead (below: the user went down) is read once the calls
	// beside the body have gone first, alone.
	ahead, behind := rowRoute(rows[2]), rowRoute(rows[0])
	if len(r.pre.opens) != 0 {
		t.Fatalf("prefetched before the calls beside the body: %v", r.pre.opens)
	}
	h.advance(prefetchAfterPaint)
	h.until("the row ahead prefetched", func() bool { pf := r.pre.opens[ahead]; return pf != nil && pf.ot != nil })
	if r.pre.opens[behind] != nil {
		t.Fatalf("the row behind read before the reader rested: %v", r.pre.opens)
	}
	// The row behind once the reader has rested.
	h.advance(prefetchIdle)
	h.until("both neighbours prefetched", func() bool {
		return len(r.pre.opens) == 2 && r.pre.opens[behind] != nil && r.pre.opens[behind].ot != nil && r.pre.opens[ahead].ot != nil
	})
	// A security verdict names just the message, not its thread.
	pf := r.pre.opens[ahead]
	r.prefetchEvent(events.Event{Type: events.MessagesChanged, AccountID: accs[0].ID, MessageIDs: []int64{pf.ot.MessageID}})
	if r.pre.opens[ahead] != nil || r.pre.opens[behind] == nil {
		t.Fatalf("an event on one message left %v", r.pre.opens)
	}
	r.pre.opens[ahead] = pf
	r.prefetchEvent(events.Event{Type: events.MessagesChanged, ThreadIDs: []int64{ahead[0]}})
	if r.pre.opens[ahead] != nil || r.pre.opens[behind] == nil {
		t.Fatalf("an event on one thread left %v", r.pre.opens)
	}
	r.prefetchEvent(events.Event{Type: events.SyncStarted})
	if len(r.pre.opens) != 1 {
		t.Fatal("a sync's start dropped a prefetched open")
	}
	r.prefetchEvent(events.Event{Type: events.MessagesChanged})
	if len(r.pre.opens) != 0 {
		t.Fatalf("an event naming nothing left %v", r.pre.opens)
	}
}

// The prefetch's own steps (the wait before it, each read landing, the wait
// before the row behind) change nothing a binding reads: none of them Bumps,
// which would make every Page anew for state nothing shows.
func TestReaderPrefetchBumpsForNothing(t *testing.T) {
	h, accs := mailHarness(t, []coretest.Option{coretest.WithoutAutoSync()}, "alice@example.com")
	for _, s := range []string{"One", "Two", "Three"} {
		h.deliverOne(accs[0], coretest.Msg("bob@example.com", accs[0].Email, s, s+" body"))
	}
	p, r := h.app.mail, h.app.mail.reader
	h.waitMail("three rows", func() bool { return len(p.shown()) == 3 })
	rows := p.shown()
	p.open(rows, 1)
	h.until("the open painted", func() bool { b := r.bodies[r.newestID()]; return b != nil && b.shown })
	h.until("the open's writes idle", func() bool {
		return len(h.app.writes.keys) == 0 && len(h.app.writes.chains) == 0
	})
	h.settle()
	h.advance(NotifyWait) // the delivered mail's notification, whose timer Bumps
	h.until("the open's writes and loads idle", func() bool {
		if h.app.refreshStop != nil || h.app.countsTimer != nil {
			h.advance(refreshEvery)
		}
		if len(h.app.writes.keys) > 0 || len(h.app.writes.chains) > 0 {
			return false
		}
		if h.app.loads.loading || h.app.loadAgain || p.list.loading || p.listAgain || p.viewsPending() || r.read.loading {
			return false
		}
		if h.app.tasks.loading || h.app.pendingDo.Load() > 0 {
			return false
		}
		if h.app.refreshStop != nil || len(h.app.dirty) > 0 || h.app.countsOwed || h.app.countsTimer != nil {
			return false
		}
		h.mu.Lock()
		queued := len(h.queue)
		h.mu.Unlock()
		if queued > 0 || len(p.avatarWant) > 0 {
			return false
		}
		if (!r.skills.done && r.skills.at != r.visit) || r.skills.loading || (!r.actions.done && r.actions.at != r.visit) || r.actions.loading {
			return false
		}
		id := r.newestID()
		st, b := r.ai[id], r.bodies[id]
		if st == nil || b == nil {
			return false
		}
		return (st.cards.done || st.cards.at == r.visit) && !st.cards.loading &&
			(st.tags.done || st.tags.at == r.visit) && !st.tags.loading &&
			!b.read.loading && !b.avatarRun.loading
	})
	h.inWindow = true // as the app's window runs what the App posts
	ahead, behind := rowRoute(rows[2]), rowRoute(rows[0])
	h.app.onUI(func() { r.dropPrefetched(); r.prefetchSoon(); live.Unchanged() })
	h.drain()
	h.tt.Frame()
	h.tt.Advance(time.Second / 60)
	h.tt.Frame()
	bumps := live.Rev()
	h.advance(prefetchAfterPaint)
	h.until("the row ahead prefetched", func() bool { pf := r.pre.opens[ahead]; return pf != nil && pf.ot != nil })
	h.advance(prefetchIdle)
	h.until("both neighbours prefetched", func() bool { pf := r.pre.opens[behind]; return pf != nil && pf.ot != nil })
	if n := live.Rev() - bumps; n != 0 {
		t.Errorf("the prefetch Bumped %d times, want none", n)
	}
}

// newestID is the newest message the reader shows.
func (r *reader) newestID() int64 {
	if m, ok := r.last(); ok {
		return m.ID
	}
	return 0
}

// Leaving the reader (a view switch with no thread shown) stops the
// prefetch: what it read is dropped and the row behind is not read.
func TestReaderLeaveStopsPrefetch(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	for _, s := range []string{"One", "Two", "Three"} {
		h.deliverOne(accs[0], coretest.Msg("bob@example.com", accs[0].Email, s, s+" body"))
	}
	p, r := h.app.mail, h.app.mail.reader
	h.waitMail("three rows", func() bool { return len(p.shown()) == 3 })
	rows := p.shown()
	p.open(rows, 1)
	h.until("the open painted", func() bool { b := r.bodies[r.newestID()]; return b != nil && b.shown })
	h.settleOpen()
	h.advance(prefetchAfterPaint)
	h.until("the row ahead prefetched", func() bool { pf := r.pre.opens[rowRoute(rows[2])]; return pf != nil && pf.ot != nil })

	rec := recordOpens(h)
	h.post(func() { h.navigate(Route{Page: PageMail, View: core.View{Unified: "inbox"}}) })
	h.until("the reader closed", func() bool { return r.key == [2]int64{} })
	if len(r.pre.opens) != 0 {
		t.Fatalf("prefetched opens kept after leaving the reader: %v", r.pre.opens)
	}
	h.advance(prefetchIdle)
	h.drain()
	if slices.Contains(rec.seen(), "OpenThread") {
		t.Fatalf("prefetch read after leaving the reader: %v", rec.seen())
	}
}

// Opening the row whose prefetch still reads stops that read: the open
// reads the thread itself, so it is not read twice.
func TestTakePrefetchedStopsItsRead(t *testing.T) {
	h, _ := mailHarness(t, nil, "alice@example.com")
	r := h.app.mail.reader
	k := [2]int64{7, 0}
	stopped := false
	h.post(func() {
		r.pre.opens = map[[2]int64]*prefetched{k: {read: latest{loading: true, cancel: func() { stopped = true }}}}
		if got := r.takePrefetched(k); got != nil {
			t.Errorf("an unfinished prefetch taken: %v", got)
		}
	})
	h.drain()
	if !stopped || len(r.pre.opens) != 0 {
		t.Fatalf("stopped %v, opens %v", stopped, r.pre.opens)
	}
}

// The band above a thread (its reply status) comes with the open, so it is
// in the thread's first layout: a slow read of it after the paint does not
// push the header down once the body shows (a slow runner did by 64.5 px).
func TestReaderBandInFirstLayout(t *testing.T) {
	h, acc := avatarHarness(t, "ask", func(w http.ResponseWriter, req *http.Request) { w.Write(readerAvatarSVG) })
	// The reader's own read of the band, after the body paints, comes late.
	release, done := make(chan struct{}), &atomic.Int64{}
	r := h.app.mail.reader
	get := r.deadlineFn
	r.deadlineFn = func(ctx context.Context, threadID int64) (core.ReaderDeadline, error) {
		select {
		case <-release:
		case <-ctx.Done():
			return core.ReaderDeadline{}, ctx.Err()
		}
		defer done.Add(1)
		return get(ctx, threadID)
	}
	m := h.deliverOne(acc, coretest.Msg("Bob <bob@example.com>", acc.Email, "Band", "plain"))
	h.openThread(m.ThreadID)
	h.seeBody(m.ID)
	h.see("B")
	band := i18n.T("view.band.unreplied")
	if !h.tt.HasText(band) {
		t.Fatalf("no band %q in the first layout: %q", band, h.tt.Texts())
	}
	before, _ := h.tt.Find("Bob")
	close(release)
	h.until("the reader's own read of the band", func() bool { return done.Load() > 0 })
	h.drain()
	h.tt.Frame()
	if after, _ := h.tt.Find("Bob"); after != before {
		t.Fatalf("header moved %v -> %v", before, after)
	}
}
