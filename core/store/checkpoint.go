package store

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

// Keeping the WAL small beside the readers (ADR 0054).
//
// A checkpoint copies WAL frames back into the database up to the oldest
// snapshot a reader holds, and the WAL restarts from its start only after
// a checkpoint copied every frame. With readers that run statements of
// seconds back to back, some reader always holds an old snapshot and the
// WAL grows without bound (1.2 GB in 27 s in an early try). Here every connection is
// in this process, so the store coordinates:
//
//   - W keeps wal_autocheckpoint = 1000 and gets journal_size_limit =
//     32 MiB, which cuts the file back after a restart.
//   - After commits (at most once per checkpointEvery), a PASSIVE
//     checkpoint on W, at Background priority: it waits for the clicks
//     in flight like any Background statement (backgroundYield).
//   - When it could not copy every frame and the WAL holds more than
//     walHoldAt, B and U are held for one statement each (the coordinator
//     takes them at the front of their queues), and PASSIVE is tried
//     again a few times while the interactive readers' short statements
//     end. Writes go on.
//   - Writes that never pause still keep every reader's snapshot a little
//     behind the WAL's end, so PASSIVE cannot finish beside a reader that
//     loops, whatever its lane. Above walSoftRestartAt, W is held instead
//     (after at most softRestartWait for its statement in flight) for at
//     most softRestartFor and RESTART is tried: with no commit, a
//     statement that starts reads up to the WAL's last frame, and one
//     that starts after the copy reads the database file alone, so
//     RESTART succeeds as soon as the statements already running end,
//     and the next write starts the WAL from its beginning. A statement
//     longer than that (a scan of seconds) lets the WAL grow until it
//     ends: when a reader's statement has already run softRestartWait,
//     or a RESTART failed in the last softRestartPause, the coordinator
//     does not hold the writes for nothing. It lets go of W as soon as
//     an interactive statement waits for a connection.
//   - Above walRestartAt (a safety net that should not fire), the same
//     with restartFor.
//   - So the WAL's size still depends on the longest reader statement
//     (a large mailbox has scans of 20 to 30 s) times the write rate.
//     While the last checkpoint could not copy every frame, Background
//     writes slow down: each waits walPauseShort past walSoftRestartAt,
//     and past walPauseLongAt until the WAL is unstuck, at most
//     walPauseMax (writePause). Clicks and the interface's writes never
//     wait for it.
//   - After idleAfter with no statement, and at Close, TRUNCATE empties the
//     file. At idle it takes every connection only if each is free, so it
//     never makes a reader wait.
//   - The coordinator ticks while commits come. A tick that finds none puts
//     it to sleep, and a commit wakes it (its checkpoint then comes a tick
//     later, as while it ticked), so an idle store has no timer of its own
//     running once the TRUNCATE is done.

const (
	checkpointEvery  = time.Second
	walHoldAt        = 16 << 20
	walSoftRestartAt = 48 << 20
	walRestartAt     = 256 << 20
	holdTries        = 5
	holdPause        = 20 * time.Millisecond
	holdWait         = 2 * time.Second
	softRestartWait  = 100 * time.Millisecond
	softRestartFor   = 250 * time.Millisecond
	softRestartPause = 5 * time.Second
	walPauseLongAt   = 80 << 20
	walPauseShort    = 50 * time.Millisecond
	walPauseMax      = time.Second
	restartPause     = 10 * time.Millisecond
	restartFor       = 2 * time.Second
	idleAfter        = 30 * time.Second
)

// checkpointer is the coordinator's goroutine and its settings (tests
// shorten them).
type checkpointer struct {
	every, idle   time.Duration
	holdAt        int64
	softRestartAt int64
	restartAt     int64
	pageSize      int64
	softAfter     time.Time    // no soft RESTART before (after one failed)
	turns         atomic.Int64 // turns of its loop, for tests

	stop chan struct{}
	done chan struct{}
	once sync.Once
}

// ckResult is one wal_checkpoint's row: busy, frames in the WAL, frames
// copied back (-1, -1 when not in WAL mode).
type ckResult struct{ busy, log, copied int64 }

func (r ckResult) complete() bool { return r.busy == 0 && r.log >= 0 && r.copied >= r.log }

// startCheckpointer starts the coordinator. Only for a WAL database: a
// database in another journal mode has no WAL to keep small.
func (l *lanes) startCheckpointer(pageSize int64) {
	if pageSize <= 0 {
		pageSize = 4096
	}
	ck := &checkpointer{every: checkpointEvery, idle: idleAfter, holdAt: walHoldAt, softRestartAt: walSoftRestartAt,
		restartAt: walRestartAt, pageSize: pageSize, stop: make(chan struct{}), done: make(chan struct{})}
	l.ck = ck
	go l.checkpointLoop(ck)
}

// stopCheckpointer stops the coordinator and waits for it.
func (l *lanes) stopCheckpointer() {
	ck := l.ck
	if ck == nil {
		return
	}
	ck.once.Do(func() { close(ck.stop) })
	<-ck.done
}

// checkpointLoop ticks every ck.every while W commits. A tick that finds
// no commit puts it to sleep: a commit wakes it (onW), and its checkpoint
// comes a tick later, as while it ticked; until the idle TRUNCATE is done
// it also wakes for that, at the last statement's time plus ck.idle.
func (l *lanes) checkpointLoop(ck *checkpointer) {
	defer close(ck.done)
	tick := time.NewTicker(ck.every)
	defer tick.Stop()
	nap := time.NewTimer(ck.idle) // asleep: the idle TRUNCATE's time
	nap.Stop()
	defer nap.Stop()
	var wake <-chan struct{} // l.wake while asleep, nil while ticking
	var seen uint64
	truncated := false
	for {
		select {
		case <-ck.stop:
			return
		case <-tick.C:
		case <-nap.C:
		case <-wake:
			wake = nil
			nap.Stop()
			tick.Reset(ck.every)
			continue
		}
		ck.turns.Add(1)
		// A commit counted below needs no wake; one after it sends another.
		select {
		case <-l.wake:
		default:
		}
		if n := l.commits.Load(); n != seen {
			seen = n
			truncated = false
			if wake != nil { // the nap's turn: tick again
				wake = nil
				nap.Stop()
				tick.Reset(ck.every)
			}
			l.checkpointAfterCommits(ck)
			continue
		}
		if !truncated && time.Since(time.Unix(0, l.active.Load())) >= ck.idle {
			// Once per idle spell, done or not: the next commit allows
			// another. A connection still held (one statement can outlast
			// the idle time) means a try a tick later.
			truncated, _ = l.truncateIdle()
		}
		if wake == nil {
			tick.Stop()
			wake = l.wake
		}
		if !truncated {
			wait := ck.idle - time.Since(time.Unix(0, l.active.Load()))
			if wait <= 0 {
				wait = ck.every
			}
			nap.Reset(wait)
		}
	}
}

// checkpoint runs PRAGMA wal_checkpoint(mode) on W: with holdingW, as the
// caller already holds W's admission; else after W's admission at
// Background, yielding to the clicks in flight first (the routine PASSIVE).
func (l *lanes) checkpoint(ctx context.Context, mode string, holdingW bool) (ckResult, error) {
	sql := "PRAGMA wal_checkpoint(" + mode + ")"
	run := func() (ckResult, error) {
		rows, err := l.w.db.Query(ctx, sql)
		if isCode(err, sqliteBusy) {
			return ckResult{busy: 1}, nil
		}
		if err != nil {
			return ckResult{}, err
		}
		if len(rows.Values) != 1 || len(rows.Values[0]) < 3 {
			return ckResult{}, fmt.Errorf("store: unexpected wal_checkpoint result")
		}
		v := rows.Values[0]
		return ckResult{busy: Int(v[0]), log: Int(v[1]), copied: Int(v[2])}, nil
	}
	if holdingW {
		return run()
	}
	yieldToUI(ctx)
	c, err := l.wq.acquire(ctx, Background, anyConn)
	if err != nil {
		return ckResult{}, err
	}
	defer l.wq.release(c)
	return run()
}

// checkpointAfterCommits is the coordinator's step after W committed.
func (l *lanes) checkpointAfterCommits(ck *checkpointer) {
	ctx := context.Background()
	var r ckResult
	var err error
	defer func() {
		if err != nil || r.complete() || r.log < 0 {
			l.walStuck.Store(0)
		} else {
			l.walStuck.Store(r.log * ck.pageSize)
		}
	}()
	r, err = l.checkpoint(ctx, "PASSIVE", false)
	if err != nil || r.complete() || r.log*ck.pageSize <= ck.holdAt {
		return
	}
	if r.log*ck.pageSize <= ck.softRestartAt {
		if r, err = l.holdReaders(ctx, ck, r); err != nil || r.complete() {
			return
		}
	}
	// Still behind: hold the writes for a moment and restart the WAL.
	switch wal := r.log * ck.pageSize; {
	case wal > ck.restartAt:
		r = l.restart(ctx, holdWait, restartFor, false)
		slog.Default().Warn("the WAL passed its hard limit; checkpoint RESTART with the writes held",
			"wal_mb", wal>>20, "done", r.complete(), "lanes", l.busySummary())
	case wal > ck.softRestartAt:
		var rr ckResult
		// Futile beside a statement that already ran longer than the
		// RESTART may wait (a scan of seconds): the WAL grows until it
		// ends, and the writes need not wait meanwhile.
		if time.Now().Before(ck.softAfter) || l.oldestRead() > softRestartWait {
			return
		}
		if rr = l.restart(ctx, softRestartWait, softRestartFor, true); rr.complete() {
			r = rr
		} else {
			ck.softAfter = time.Now().Add(softRestartPause)
		}
	}
}

// writePause is a Background write's wait while the WAL cannot restart
// (walStuck), by the WAL file's size now: none below walSoftRestartAt,
// walPauseShort below walPauseLongAt, and past it until the coordinator
// unsticks the WAL, at most walPauseMax. A sync transaction can write
// megabytes (a security pass rewrites whole rows), so past walPauseLongAt
// the sync nearly stops until the long reader statement ends.
func (l *lanes) writePause(ctx context.Context) {
	if l.walStuck.Load() == 0 {
		return
	}
	size := l.walFileSize()
	if size <= walSoftRestartAt {
		return
	}
	d := walPauseShort
	if size > walPauseLongAt {
		d = walPauseMax
	}
	deadline := time.Now().Add(d)
	for l.walStuck.Load() != 0 {
		left := time.Until(deadline)
		if left <= 0 {
			return
		}
		t := time.NewTimer(min(left, walPauseShort))
		select {
		case <-t.C:
		case <-ctx.Done():
			t.Stop()
			return
		}
	}
}

// walFileSize is the WAL file's size in bytes (0 when it cannot tell).
func (l *lanes) walFileSize() int64 {
	fi, err := os.Stat(l.path + "-wal")
	if err != nil {
		return 0
	}
	return fi.Size()
}

// holdReaders holds B and U for one statement each (the coordinator goes
// first in their queues and waits, at most holdWait, for the statements
// running there), and tries PASSIVE a few times while the interactive
// readers' statements end. Writes go on; once the WAL passes
// ck.softRestartAt it stops, for the caller's RESTART. The whole hold
// lasts at most holdWait twice over; when it gets nothing done it returns
// last, the caller's PASSIVE result.
func (l *lanes) holdReaders(ctx context.Context, ck *checkpointer, last ckResult) (ckResult, error) {
	rs := l.readers.Load()
	if rs == nil {
		return last, nil
	}
	hctx, cancel := context.WithTimeout(ctx, holdWait)
	uc := make(chan *conn, 1)
	go func() {
		u, _ := rs.acquire(hctx, laneHold, func(c *conn) bool { return c == rs.u })
		uc <- u
	}()
	b, _ := rs.acquire(hctx, laneHold, func(c *conn) bool { return c == rs.b })
	u := <-uc
	cancel()
	var held []*conn
	for _, c := range []*conn{b, u} {
		if c != nil {
			held = append(held, c)
		}
	}
	if len(held) == 0 {
		return last, nil
	}
	defer func() {
		for _, c := range held {
			rs.release(c)
		}
	}()
	// Bounded: each try waits for W at Background, behind the sync's
	// transactions, while U and B stay held.
	tctx, tcancel := context.WithTimeout(ctx, holdWait)
	defer tcancel()
	r := last
	for i := 0; i < holdTries; i++ {
		got, err := l.checkpoint(tctx, "PASSIVE", false)
		if err != nil {
			if tctx.Err() != nil && ctx.Err() == nil {
				return r, nil // out of time: the WAL is as the last try left it
			}
			return got, err
		}
		if r = got; r.complete() || r.log*ck.pageSize > ck.softRestartAt {
			break
		}
		time.Sleep(holdPause)
	}
	return r, nil
}

// restart holds W, so no write appends meanwhile, and tries RESTART for up
// to d, until the statements running on the readers have ended. It waits
// up to wait for W's statement in flight. With yield it gives up as soon
// as an interactive statement waits for a connection.
func (l *lanes) restart(ctx context.Context, wait, d time.Duration, yield bool) ckResult {
	hctx, cancel := context.WithTimeout(ctx, wait)
	w, err := l.wq.acquire(hctx, laneHold, anyConn)
	cancel()
	if err != nil {
		return ckResult{busy: 1}
	}
	defer l.wq.release(w)
	start := time.Now()
	var r ckResult
	for {
		if r, err = l.checkpoint(ctx, "RESTART", true); err != nil || r.complete() || time.Since(start)+restartPause > d {
			return r
		}
		if yield && uiWaiting.Load() > 0 {
			return r
		}
		time.Sleep(restartPause)
	}
}

// truncateIdle empties the WAL file when nothing has run for a while: it
// takes every connection, only if each is free (a statement may still run
// past the idle time: the coordinator never makes a caller wait for it),
// and runs TRUNCATE. tried is false when a connection was held; ok
// reports whether the file was emptied.
func (l *lanes) truncateIdle() (tried, ok bool) {
	var held []*conn
	rs := l.readers.Load()
	defer func() {
		for _, h := range held {
			rs.release(h)
		}
	}()
	if rs != nil {
		for _, c := range rs.conns {
			got := rs.tryAcquire(func(x *conn) bool { return x == c })
			if got == nil {
				return false, false
			}
			held = append(held, got)
		}
	}
	w := l.wq.tryAcquire(anyConn)
	if w == nil {
		return false, false
	}
	defer l.wq.release(w)
	r, err := l.checkpoint(context.Background(), "TRUNCATE", true)
	if err == nil && r.complete() {
		l.walStuck.Store(0)
	}
	return true, err == nil && r.complete()
}

// oldestRead is how long the oldest statement running on a reader has
// run (0 with none).
func (l *lanes) oldestRead() time.Duration {
	rs := l.readers.Load()
	if rs == nil {
		return 0
	}
	var d time.Duration
	for _, c := range rs.conns {
		if t := c.since.Load(); t != 0 {
			d = max(d, time.Since(time.Unix(0, t)))
		}
	}
	return d
}

// busySummary is each connection's run time and busy-handler counters
// since Open, for the safety net's warning.
func (l *lanes) busySummary() string {
	s := ""
	cs := []*conn{l.w}
	if rs := l.readers.Load(); rs != nil {
		cs = append(cs, rs.conns...)
	}
	for _, c := range cs {
		s += fmt.Sprintf("%s ran %s, met SQLITE_BUSY %d times (%s); ", c.name, time.Duration(c.execNanos.Load()).Round(time.Millisecond),
			c.busyWaits.Load(), time.Duration(c.busyNanos.Load()).Round(time.Millisecond))
	}
	return s
}
