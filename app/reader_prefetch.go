package app

import (
	"context"
	"slices"
	"time"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/internal/live"
)

// prefetched is the open (OpenThread) of a row beside the one shown, read
// while the reader is idle, so that moving to it shows it with no read
// first, as keyboard navigation in a mail app should.
type prefetched struct {
	read latest
	ot   *core.OpenedThread // nil until read
	at   time.Time          // when it was read, by the App's clock
	// changed are the messages events named while it was read: its answer
	// is dropped if it holds one, as it may predate the change.
	changed []int64
}

// prefetchState is the reader's prefetch: the opens read ahead, and those
// still to read. One open is read at a time, so the prefetch never puts
// more than one call in the database's queue beside what the user waits
// for.
type prefetchState struct {
	opens map[[2]int64]*prefetched // by route key
	queue [][2]int64               // still to read: the row ahead, then the row behind
	from  time.Time                // when the shown body painted, by the App's clock
	reads int                      // reads started since from
	rest  func()                   // stops the wait before the row behind is read
	start func()                   // stops the wait before the prefetch starts (prefetchSoon)
	last  [2]int64                 // the thread prefetch last ran beside: which way the user goes
}

// prefetchKeep is how long a prefetched open may show: an event that
// touches its thread drops it sooner (prefetchEvent).
const prefetchKeep = time.Minute

// prefetchIdle is how long the reader rests on a mail before it reads the
// row behind it: the row ahead, the way the user goes, is read at once.
const prefetchIdle = time.Second

// prefetchAfterPaint is how long after a body painted the prefetch starts:
// the calls beside the body (its reply date, cards, avatar) reach the
// database first, so the prefetch does not hold up what shows now.
const prefetchAfterPaint = 100 * time.Millisecond

// prefetchSoon runs prefetch prefetchAfterPaint from now, unless the reader
// moves first. The wait holds the thread's key, not its session: a session
// switched away from is let go at once.
func (r *reader) prefetchSoon() {
	ps, k := &r.pre, r.key
	ps.stopStart()
	ps.start = r.p.a.after(prefetchAfterPaint, func() {
		ps.start = nil
		if r.key == k && r.loaded {
			r.prefetch()
		}
		live.Unchanged() // nothing shown reads the prefetch
	})
}

// stopStart stops the wait before the prefetch starts.
func (ps *prefetchState) stopStart() {
	if ps.start != nil {
		ps.start()
		ps.start = nil
	}
}

// rowRoute is the reader's key for a list row: a thread, or a message in its thread.
func rowRoute(it mailItem) [2]int64 {
	if it.Thread {
		return [2]int64{it.ID, 0}
	}
	return [2]int64{it.Msg.ThreadID, it.ID}
}

// prefetch reads the opens of the rows just after and before the one
// shown, at most two, and drops the others: first the row ahead (below,
// or above when the user came up), then, once that is read and the reader
// has rested prefetchIdle, the row behind. It runs prefetchAfterPaint
// after the shown thread's body has painted (prefetchSoon).
func (r *reader) prefetch() {
	p := r.p
	if p == nil || p.a.route.Page != PageMail || r.next != ([2]int64{}) || r.key[0] == 0 {
		return
	}
	ps := &r.pre
	ps.stopRest()
	ps.stopStart()
	ps.queue, ps.reads = nil, 0
	rows := p.shown()
	at := slices.IndexFunc(rows, func(it mailItem) bool { return rowRoute(it) == r.key })
	ahead, behind := at+1, at-1
	if prev := slices.IndexFunc(rows, func(it mailItem) bool { return rowRoute(it) == ps.last }); at >= 0 && prev > at {
		ahead, behind = at-1, at+1 // the user goes up
	}
	ps.last = r.key
	var want [][2]int64
	for _, i := range []int{ahead, behind} {
		if at >= 0 && i >= 0 && i < len(rows) {
			want = append(want, rowRoute(rows[i]))
		}
	}
	for k, pf := range ps.opens {
		if !slices.Contains(want, k) {
			pf.read.Stop()
			delete(ps.opens, k)
		}
	}
	for _, k := range want {
		if ps.opens[k] == nil {
			ps.queue = append(ps.queue, k)
		}
	}
	ps.from = p.a.clock.Now()
	r.prefetchNext()
}

// prefetchNext starts the next queued open, unless one is read already.
// The second read of a rest waits until prefetchIdle after the paint.
func (r *reader) prefetchNext() {
	ps, a := &r.pre, r.p.a
	if len(ps.queue) == 0 || ps.rest != nil {
		return
	}
	for _, pf := range ps.opens {
		if pf.ot == nil {
			return // its answer calls prefetchNext
		}
	}
	if wait := ps.from.Add(prefetchIdle).Sub(a.clock.Now()); ps.reads > 0 && wait > 0 {
		ps.rest = a.after(wait, func() {
			ps.rest = nil
			r.prefetchNext()
			live.Unchanged()
		})
		return
	}
	k := ps.queue[0]
	ps.queue = ps.queue[1:]
	ps.reads++
	if ps.opens == nil {
		ps.opens = map[[2]int64]*prefetched{}
	}
	pf, open := &prefetched{}, r.openThread
	ps.opens[k] = pf
	var ot core.OpenedThread
	pf.read.Run(a, func(ctx context.Context) (err error) {
		ot, err = open(ctx, k[0], k[1])
		return err
	}, func(err error) {
		if ps.opens[k] != pf {
			live.Unchanged()
			return
		}
		if err != nil || slices.ContainsFunc(ot.Thread.Messages, func(m core.MessageSummary) bool { return slices.Contains(pf.changed, m.ID) }) {
			delete(ps.opens, k)
		} else {
			pf.ot, pf.at, pf.changed = &ot, a.clock.Now(), nil
		}
		r.prefetchNext()
		live.Unchanged()
	})
}

// stopRest stops the wait before the row behind is read.
func (ps *prefetchState) stopRest() {
	if ps.rest != nil {
		ps.rest()
		ps.rest = nil
	}
}

// takePrefetched is k's prefetched open, if read and still fresh, taken out
// of the prefetched ones. A navigation stops the reads still under way and
// those still to start.
func (r *reader) takePrefetched(k [2]int64) *core.OpenedThread {
	ps := &r.pre
	var got *core.OpenedThread
	if pf := ps.opens[k]; pf != nil && pf.ot != nil && r.p.a.clock.Now().Sub(pf.at) < prefetchKeep {
		got = pf.ot
	} else if pf != nil {
		pf.read.Stop() // still reading: the open reads it itself
	}
	delete(ps.opens, k)
	for k, pf := range ps.opens {
		if pf.ot == nil {
			pf.read.Stop()
			delete(ps.opens, k)
		}
	}
	ps.stopRest()
	ps.stopStart()
	ps.queue = nil
	return got
}

// dropPrefetched drops every prefetched open and stops their reads.
func (r *reader) dropPrefetched() {
	ps := &r.pre
	for k, pf := range ps.opens {
		pf.read.Stop()
		delete(ps.opens, k)
	}
	ps.stopRest()
	ps.queue = nil
}

// prefetchEvent drops the prefetched opens ev may have changed: those of
// the threads it names or holding the messages it names, every one when
// it names none. A read under way is dropped when it lands holding one of
// the messages named meanwhile. A dropped open is not read again before
// the next paint: a sync's events would read it again and again.
func (r *reader) prefetchEvent(ev events.Event) {
	ps := &r.pre
	if len(ps.opens) == 0 {
		return
	}
	switch ev.Type {
	case events.SyncStarted, events.SyncFailed, events.RunsChanged, events.MCPSendsChanged, events.ImportProgress,
		events.OutboxChanged, events.SkillsChanged, events.ModelsChanged, events.MCPChanged:
		return // nothing an open reads
	}
	if len(ev.ThreadIDs) == 0 && len(ev.MessageIDs) == 0 {
		r.dropPrefetched()
		return
	}
	for k, pf := range ps.opens {
		switch {
		case slices.Contains(ev.ThreadIDs, k[0]):
			pf.read.Stop()
			delete(ps.opens, k)
		case pf.ot == nil:
			pf.changed = append(pf.changed, ev.MessageIDs...)
		case slices.ContainsFunc(pf.ot.Thread.Messages, func(m core.MessageSummary) bool { return slices.Contains(ev.MessageIDs, m.ID) }):
			pf.read.Stop()
			delete(ps.opens, k)
		}
	}
	r.prefetchNext() // the queue goes on if the read under way was dropped
}
