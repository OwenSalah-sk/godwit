package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func openLanesDB(t *testing.T) *DB {
	t.Helper()
	db, err := Open(t.Context(), filepath.Join(t.TempDir(), "godwit.db"))
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })
	_, err = db.Execute(t.Context(), "CREATE TABLE IF NOT EXISTS t(x INTEGER)")
	require.NoError(t, err)
	return db
}

func readersOf(t *testing.T, db *DB) *readerSet {
	t.Helper()
	rs := db.lanes.readerSet()
	require.NotNil(t, rs)
	return rs
}

// traceReaders records the statements that reach a reader until the test
// ends.
func traceReaders(t *testing.T, db *DB) func() []string {
	t.Helper()
	var mu sync.Mutex
	var seen []string
	db.lanes.onReader = func(conn, sql string) {
		mu.Lock()
		seen = append(seen, conn+" "+sql)
		mu.Unlock()
	}
	t.Cleanup(func() { db.lanes.onReader = nil })
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), seen...)
	}
}

func lane(ctx context.Context, l Lane) context.Context { return WithLane(ctx, l, "Test") }

func TestReadOnlySQL(t *testing.T) {
	for sql, want := range map[string]bool{
		"SELECT 1": true,
		"  \n\tselect id FROM messages WHERE id = ?":                               true,
		"-- note\nSELECT 1":                                                        true,
		"/* a */ /* b */SELECT 1":                                                  true,
		"SELECT (SELECT page_size FROM pragma_page_size)":                          true,
		"SELECT changes_at FROM t":                                                 true, // a column, not the function
		"SELECT x FROM t WHERE label = 'changes'":                                  true,
		"SELECT count(*) FROM (WITH RECURSIVE c(x) AS (SELECT 1) SELECT x FROM c)": true,
		"PRAGMA user_version":                                                      false,
		"PRAGMA synchronous = FULL":                                                false,
		"PRAGMA wal_checkpoint(PASSIVE)":                                           false,
		"PRAGMA incremental_vacuum(64)":                                            false,
		"WITH c AS (SELECT 1) SELECT * FROM c":                                     false,
		"WITH c AS (SELECT 1) DELETE FROM t":                                       false,
		"INSERT INTO t(x) VALUES (1) RETURNING x":                                  false,
		"UPDATE t SET x = 1 RETURNING x":                                           false,
		"DELETE FROM t RETURNING x":                                                false,
		"SELECT last_insert_rowid()":                                               false,
		"SELECT changes()":                                                         false,
		"SELECT total_changes ()":                                                  false,
		"select CHANGES ( )":                                                       false,
		"SELECTx":                                                                  false,
		"VALUES (1)":                                                               false,
		"-- only a comment":                                                        false,
		"/* unterminated SELECT 1":                                                 false,
		"":                                                                         false,
	} {
		assert.Equal(t, want, readOnlySQL(sql), sql)
	}
	for sql, want := range map[string]bool{
		"PRAGMA journal_mode = DELETE":   true,
		"pragma main.journal_mode=wal":   true,
		"PRAGMA journal_mode":            false,
		"SELECT 'journal_mode = DELETE'": false,
	} {
		assert.Equal(t, want, setsJournalMode(sql), sql)
	}
}

// Statements go where their text and their caller's lane say.
func TestRouting(t *testing.T) {
	db := openLanesDB(t)
	seen := traceReaders(t, db)
	ctx := t.Context()
	for _, tc := range []struct {
		ctx  context.Context
		sql  string
		conn string // "" = the writer
	}{
		{lane(ctx, Interactive), "SELECT count(*) FROM t", "I0"},
		{lane(ctx, UIBackground), "SELECT count(*) FROM t", "U"},
		{lane(ctx, Background), "SELECT count(*) FROM t", "B"},
		{ctx, "SELECT count(*) FROM t", "B"}, // no mark: Background
		{lane(ctx, Interactive), "PRAGMA user_version", ""},
		{lane(ctx, Interactive), "WITH c AS (SELECT 1) SELECT * FROM c", ""},
		{lane(ctx, Interactive), "SELECT last_insert_rowid()", ""},
		{lane(ctx, Interactive), "INSERT INTO t(x) VALUES (1) RETURNING x", ""},
	} {
		before := len(seen())
		_, err := db.Query(tc.ctx, tc.sql)
		require.NoError(t, err, tc.sql)
		got := seen()[before:]
		if tc.conn == "" {
			assert.Empty(t, got, tc.sql)
			continue
		}
		require.Len(t, got, 1, tc.sql)
		assert.Equal(t, tc.conn+" "+tc.sql, got[0])
	}
}

// The readers open read-only: a write that reaches one fails there.
func TestMisroutedWriteFails(t *testing.T) {
	db := openLanesDB(t)
	rs := readersOf(t, db)
	for _, c := range rs.conns {
		_, err := c.db.Execute(t.Context(), "INSERT INTO t(x) VALUES (1)")
		var se *sqlite.Error
		require.ErrorAs(t, err, &se, c.name)
		assert.Equal(t, sqliteReadOnly, se.Code, c.name)
	}
	rows, err := db.Query(t.Context(), "SELECT count(*) FROM t")
	require.NoError(t, err)
	assert.EqualValues(t, 0, Int(rows.Values[0][0]))
}

func TestReaderSettings(t *testing.T) {
	db := openLanesDB(t)
	for _, c := range readersOf(t, db).conns {
		rows, err := c.db.Query(t.Context(), "PRAGMA cache_size")
		require.NoError(t, err)
		want := readerCacheKiB
		if c.kind != connI {
			want = scanCacheKiB
		}
		assert.EqualValues(t, -want, Int(rows.Values[0][0]), c.name)
		rows, err = c.db.Query(t.Context(), "PRAGMA mmap_size")
		require.NoError(t, err)
		assert.EqualValues(t, 0, Int(rows.Values[0][0]), c.name)
	}
	rows, err := db.DB.Query(t.Context(), "PRAGMA journal_size_limit")
	require.NoError(t, err)
	assert.EqualValues(t, walSizeLimit, Int(rows.Values[0][0]))
}

// A write committed on the writer by another goroutine is seen by the next
// read on every connection.
func TestReadAfterWrite(t *testing.T) {
	db := openLanesDB(t)
	rs := readersOf(t, db)
	for i := range 20 {
		done := make(chan error)
		go func() {
			_, err := db.Execute(context.Background(), "INSERT INTO t(x) VALUES (?)", i)
			done <- err
		}()
		require.NoError(t, <-done)
		for _, c := range rs.conns {
			rows, err := c.db.Query(t.Context(), "SELECT count(*) FROM t")
			require.NoError(t, err)
			assert.EqualValues(t, i+1, Int(rows.Values[0][0]), c.name)
		}
		for _, l := range []Lane{Interactive, UIBackground, Background} {
			var wg sync.WaitGroup
			wg.Go(func() {
				rows, err := db.Query(lane(context.Background(), l), "SELECT count(*) FROM t")
				assert.NoError(t, err)
				assert.EqualValues(t, i+1, Int(rows.Values[0][0]), l.String())
			})
			wg.Wait()
		}
	}
}

func fakeConns(names ...string) (*sched, map[string]*conn) {
	s := &sched{}
	m := map[string]*conn{}
	for _, n := range names {
		k := connI
		switch n {
		case "U":
			k = connU
		case "B":
			k = connB
		}
		c := &conn{name: n, kind: k}
		s.conns = append(s.conns, c)
		m[n] = c
	}
	return s, m
}

// waitQueued waits until n callers are queued in s.
func waitQueued(t *testing.T, s *sched, n int) {
	t.Helper()
	require.Eventually(t, func() bool { return s.queued() == n }, 2*time.Second, time.Millisecond)
}

// B serves its waiters by lane, FIFO within one; Interactive borrows an
// idle B and never waits for it while I is free; Background never takes I.
func TestSchedPriorityAndBorrowing(t *testing.T) {
	ctx := t.Context()
	s, c := fakeConns("I0", "I1", "B")
	b, err := s.acquire(ctx, Background, wantFor(Background))
	require.NoError(t, err)
	require.Equal(t, c["B"], b)

	order := make(chan string, 8)
	var wg sync.WaitGroup
	queue := func(name string, l Lane) {
		wg.Go(func() {
			got, err := s.acquire(ctx, l, wantFor(l))
			assert.NoError(t, err)
			order <- name + ":" + got.name
			time.Sleep(5 * time.Millisecond)
			s.release(got)
		})
	}
	queue("bg1", Background)
	waitQueued(t, s, 1)
	queue("bg2", Background)
	waitQueued(t, s, 2)
	queue("ui1", UIBackground)
	waitQueued(t, s, 3)
	// Both I connections are free: Interactive takes them at once.
	i0, err := s.acquire(ctx, Interactive, wantFor(Interactive))
	require.NoError(t, err)
	i1, err := s.acquire(ctx, Interactive, wantFor(Interactive))
	require.NoError(t, err)
	assert.Equal(t, "I0 I1", i0.name+" "+i1.name)
	// Now an interactive waiter queues for any reader, ahead of B's queue.
	queue("int", Interactive)
	waitQueued(t, s, 4)
	s.release(b)
	wg.Wait()
	close(order)
	var got []string
	for o := range order {
		got = append(got, o)
	}
	assert.Equal(t, []string{"int:B", "ui1:B", "bg1:B", "bg2:B"}, got)
	s.release(i0)
	s.release(i1)

	// I idle and B busy: a Background statement still waits for B.
	b, err = s.acquire(ctx, Background, wantFor(Background))
	require.NoError(t, err)
	short, cancel := context.WithTimeout(ctx, 30*time.Millisecond)
	defer cancel()
	_, err = s.acquire(short, Background, wantFor(Background))
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	s.release(b)
}

// UIBackground takes U, else an idle B, and never I; Background never
// takes U; Interactive borrows U before B when both I are held.
func TestSchedUILane(t *testing.T) {
	ctx := t.Context()
	s, c := fakeConns("I0", "I1", "U", "B")
	take := func(l Lane) *conn {
		t.Helper()
		got, err := s.acquire(ctx, l, wantFor(l))
		require.NoError(t, err)
		return got
	}
	u := take(UIBackground)
	assert.Equal(t, c["U"], u)
	b := take(UIBackground)
	assert.Equal(t, c["B"], b, "U held: an idle B")
	s.release(b)
	assert.Equal(t, c["B"], take(Background))
	s.release(c["B"])
	s.release(u)

	// U held by a slow badge scan, B by the sync: a third reader of
	// either lane waits, while a click still takes I.
	u, b = take(UIBackground), take(Background)
	short, cancel := context.WithTimeout(ctx, 30*time.Millisecond)
	defer cancel()
	_, err := s.acquire(short, UIBackground, wantFor(UIBackground))
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	i0 := take(Interactive)
	assert.Equal(t, c["I0"], i0)
	s.release(b)
	s.release(u)

	// Both I held: Interactive borrows U first, then B.
	i1 := take(Interactive)
	assert.Equal(t, "U", take(Interactive).name)
	assert.Equal(t, "B", take(Interactive).name)
	// A Background waiter gets B back, never U.
	got := make(chan *conn, 1)
	go func() {
		g, err := s.acquire(ctx, Background, wantFor(Background))
		assert.NoError(t, err)
		got <- g
	}()
	waitQueued(t, s, 1)
	s.release(c["U"])
	assert.Equal(t, 1, s.queued(), "U freed: the Background waiter stays")
	s.release(c["B"])
	assert.Equal(t, c["B"], <-got)
	s.release(c["B"])
	s.release(i0)
	s.release(i1)
	assert.NotNil(t, s.tryAcquire(anyConn))
}

// A waiter whose ctx ends leaves the queue, and a connection handed to it
// as it ends goes to the next waiter.
func TestSchedCancelledWaiterLeaves(t *testing.T) {
	ctx := t.Context()
	s, _ := fakeConns("B")
	b, err := s.acquire(ctx, Background, anyConn)
	require.NoError(t, err)
	gone, cancel := context.WithCancel(ctx)
	errc := make(chan error, 1)
	go func() {
		_, err := s.acquire(gone, Interactive, anyConn)
		errc <- err
	}()
	waitQueued(t, s, 1)
	cancel()
	assert.ErrorIs(t, <-errc, context.Canceled)
	assert.Equal(t, 0, s.queued())
	s.release(b)
	b, err = s.acquire(ctx, Background, anyConn)
	require.NoError(t, err, "the connection is free again")

	// Races of release and cancel never lose the connection.
	for range 200 {
		gone, cancel := context.WithCancel(ctx)
		go func() {
			if c, err := s.acquire(gone, Interactive, anyConn); err == nil {
				s.release(c)
			}
		}()
		waitQueued(t, s, 1)
		go cancel()
		s.release(b)
		b, err = s.acquire(ctx, Background, anyConn)
		require.NoError(t, err)
		cancel()
	}
	s.release(b)
}

// A Background statement waits, at most backgroundYield, while an
// interactive call in flight asks the database for something; with no
// call in flight, or one busy elsewhere, it does not wait.
func TestYieldIsBounded(t *testing.T) {
	start := time.Now()
	yieldToUI(t.Context())
	assert.Less(t, time.Since(start), 10*time.Millisecond)

	call, end := context.WithCancel(t.Context())
	WithLane(call, Interactive, "GetThread")
	time.Sleep(backgroundYield + 10*time.Millisecond)
	start = time.Now()
	yieldToUI(t.Context())
	assert.Less(t, time.Since(start), 10*time.Millisecond, "a call that asks nothing of the database")

	// A statement of the call waits for its connection: the yield lasts
	// its bound, never more.
	got := uiAsk()
	start = time.Now()
	yieldToUI(t.Context())
	d := time.Since(start)
	assert.GreaterOrEqual(t, d, backgroundYield-5*time.Millisecond)
	assert.Less(t, d, backgroundYield+40*time.Millisecond, "the yield never passes its bound (plus timer slack)")
	got()

	// It got its connection a moment ago: the yield lasts until
	// backgroundYield after the ask at most, for the call's next statement.
	time.Sleep(backgroundYield + 10*time.Millisecond)
	uiAsk()()
	start = time.Now()
	yieldToUI(t.Context())
	d = time.Since(start)
	assert.Greater(t, d, backgroundYield/2)
	assert.Less(t, d, backgroundYield+40*time.Millisecond)

	uiAsk()()
	go func() { time.Sleep(10 * time.Millisecond); end() }()
	start = time.Now()
	yieldToUI(t.Context())
	assert.Less(t, time.Since(start), backgroundYield, "the call ended: the yield ends with it")

	// A detached copy of an ended call is Background.
	l, _ := LaneOf(context.WithoutCancel(WithLane(call, Interactive, "GetThread")))
	assert.Equal(t, Background, l)
}

func TestLaneOf(t *testing.T) {
	l, _ := LaneOf(t.Context())
	assert.Equal(t, Background, l)
	call, end := context.WithCancel(t.Context())
	ctx := WithLane(call, UIBackground, "SavedViews")
	l, m := LaneOf(context.WithoutCancel(ctx))
	assert.Equal(t, UIBackground, l, "detached work keeps the lane while the call runs")
	assert.Equal(t, "SavedViews", m)
	end()
	l, _ = LaneOf(context.WithoutCancel(ctx))
	assert.Equal(t, Background, l, "and drops to Background when it ends")
	for _, l := range []Lane{Background, UIBackground, Interactive} {
		got, ok := ParseLane(l.String())
		assert.True(t, ok)
		assert.Equal(t, l, got)
	}
	_, ok := ParseLane("hold")
	assert.False(t, ok)
}

// An interactive read is never queued behind a Background statement:
// while B and the writer run long background statements, a read on I
// answers at once.
func TestInteractiveSkipsBackground(t *testing.T) {
	db := openLanesDB(t)
	readersOf(t, db)
	hold := func(ctx context.Context, sql string, query bool) {
		t.Helper()
		ctx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			if query {
				db.Query(ctx, sql)
			} else {
				db.Execute(ctx, sql)
			}
		}()
		t.Cleanup(func() { cancel(); <-done })
	}
	const endless = "SELECT count(*) FROM (WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c) SELECT x FROM c)"
	hold(context.Background(), endless, true)
	hold(context.Background(), "INSERT INTO t(x) SELECT x FROM (WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c) SELECT x FROM c)", false)
	time.Sleep(50 * time.Millisecond)
	quick, cancel := context.WithTimeout(lane(t.Context(), Interactive), 2*time.Second)
	defer cancel()
	start := time.Now()
	_, err := db.Query(quick, "SELECT count(*) FROM t")
	require.NoError(t, err)
	assert.Less(t, time.Since(start), 500*time.Millisecond)
}

// PRAGMA synchronous (DurableTransaction's switch) runs on the writer only.
func TestSynchronousStaysOnWriter(t *testing.T) {
	db := openLanesDB(t)
	readersOf(t, db)
	seen := traceReaders(t, db)
	old := isTest
	isTest = func() bool { return false }
	t.Cleanup(func() { isTest = old })
	ctx := lane(t.Context(), Interactive)
	_, err := db.DurableExecute(ctx, "INSERT INTO t(x) VALUES (1)")
	require.NoError(t, err)
	_, err = db.DurableTransaction(ctx, []sqlite.Statement{{SQL: "INSERT INTO t(x) VALUES (2)"}})
	require.NoError(t, err)
	for _, s := range seen() {
		assert.NotContains(t, strings.ToLower(s), "pragma", s)
	}
	rows, err := db.DB.Query(t.Context(), "PRAGMA synchronous")
	require.NoError(t, err)
	assert.EqualValues(t, 1, Int(rows.Values[0][0]), "back to NORMAL")
}

// The dev copy leaves WAL (core/devsync.go): the readers close first, and
// every read after stays on the writer.
func TestJournalDeleteKeepsReadsOnWriter(t *testing.T) {
	db := openLanesDB(t)
	readersOf(t, db)
	seen := traceReaders(t, db)
	rows, err := db.Query(t.Context(), "PRAGMA journal_mode = DELETE")
	require.NoError(t, err)
	assert.Equal(t, "delete", Str(rows.Values[0][0]))
	for _, l := range []Lane{Interactive, UIBackground, Background} {
		_, err := db.Query(lane(t.Context(), l), "SELECT count(*) FROM t")
		require.NoError(t, err)
	}
	assert.Empty(t, seen())
	assert.Nil(t, db.lanes.readerSet())
}

// devsync's own path: no routed read before the switch, so no reader
// ever opens.
func TestNoReadersUntilARead(t *testing.T) {
	db := openLanesDB(t)
	_, err := db.Transaction(t.Context(), []sqlite.Statement{{SQL: "INSERT INTO t(x) VALUES (1)"}})
	require.NoError(t, err)
	assert.Nil(t, db.lanes.readers.Load())
	rows, err := db.DB.Query(t.Context(), "PRAGMA journal_mode = DELETE")
	require.NoError(t, err)
	assert.Equal(t, "delete", Str(rows.Values[0][0]))
}

// SQLITE_BUSY is retried with SQLite's pauses, counted, up to the
// connection's timeout, and stops at ctx's end.
func TestRetryBusy(t *testing.T) {
	l := newLanes("", nil)
	c := &conn{name: "B", busyTimeout: 200 * time.Millisecond}
	busy := &sqlite.Error{Code: sqliteBusy, ExtendedCode: sqliteBusy}
	n := 0
	waited, err := l.retryBusy(t.Context(), c, "SELECT 1", func() error {
		n++
		if n < 4 {
			return busy
		}
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, 4, n)
	assert.Positive(t, waited)
	assert.EqualValues(t, 1, c.busyWaits.Load())

	start := time.Now()
	_, err = l.retryBusy(t.Context(), c, "SELECT 1", func() error { return busy })
	assert.True(t, isCode(err, sqliteBusy))
	assert.Less(t, time.Since(start), 300*time.Millisecond)

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	c.busyTimeout = 5 * time.Second
	_, err = l.retryBusy(ctx, c, "SELECT 1", func() error { return busy })
	assert.ErrorIs(t, err, context.DeadlineExceeded)
}

// restartCheckpointer runs db's coordinator with shorter intervals.
func restartCheckpointer(db *DB, every, idle time.Duration) {
	db.lanes.stopCheckpointer()
	ck := &checkpointer{every: every, idle: idle, holdAt: walHoldAt, softRestartAt: walSoftRestartAt,
		restartAt: walRestartAt, pageSize: 4096, stop: make(chan struct{}), done: make(chan struct{})}
	db.lanes.ck = ck
	go db.lanes.checkpointLoop(ck)
}

func walSize(path string) int64 {
	fi, err := os.Stat(path + "-wal")
	if err != nil {
		return 0
	}
	return fi.Size()
}

// The WAL stays bounded while a reader loops ~50 ms statements and the
// writer commits without a pause, whatever the reader's lane: on B the
// coordinator holds B for one statement and the checkpoint completes; on
// I or U it holds W for a moment and RESTARTs (without the coordinator
// this test reaches 171 MB).
func TestWALBoundedBesideReader(t *testing.T) {
	for _, l := range []Lane{Background, UIBackground, Interactive} {
		t.Run(l.String(), func(t *testing.T) {
			// No Done channel: the reader does not count as a click in flight.
			walBesideReader(t, WithLane(context.Background(), l, "Test"))
		})
	}
}

func walBesideReader(t *testing.T, readCtx context.Context) {
	path := filepath.Join(t.TempDir(), "godwit.db")
	db, err := Open(t.Context(), path)
	require.NoError(t, err)
	defer db.Close()
	ctx := t.Context()
	_, err = db.Execute(ctx, "CREATE TABLE big(id INTEGER PRIMARY KEY, b BLOB)")
	require.NoError(t, err)
	// Enough rows that a scan of them takes tens of milliseconds.
	_, err = db.Execute(ctx, "INSERT INTO big(b) SELECT randomblob(2000) FROM (WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < 10000) SELECT x FROM c)")
	require.NoError(t, err)
	restartCheckpointer(db, 20*time.Millisecond, time.Hour)

	stop := make(chan struct{})
	var reads atomic.Int64
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			// One snapshot of big for all of it, back to back. Kept well under
			// softRestartWait: an Interactive reader is never held, so only
			// the soft RESTART keeps the WAL down beside it, and it skips a
			// reader past softRestartWait (ADR 0054). At 400000 the no-cgo
			// CI runner's reads took about 115 ms and the WAL reached 67 MB:
			// the runner's speed, not the cap. Long reads have their own
			// tests (TestSoftRestartBesideLongRead).
			if _, err := db.Query(readCtx, "SELECT (SELECT count(*) FROM big) + (SELECT count(*) FROM (WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < 100000) SELECT x FROM c))"); err != nil {
				t.Error(err)
				return
			}
			reads.Add(1)
		}
	})
	var peak int64
	written := int64(0)
	for written < 96<<20 {
		_, err := db.Execute(ctx, "INSERT INTO big(b) VALUES (randomblob(65536))")
		require.NoError(t, err)
		written += 65536
		_, err = db.Execute(ctx, "DELETE FROM big WHERE id = (SELECT max(id) FROM big)")
		require.NoError(t, err)
		peak = max(peak, walSize(path))
	}
	close(stop)
	wg.Wait()
	t.Logf("WAL peak %.1f MB after %d MB written, %d reader loops", float64(peak)/1e6, written>>20, reads.Load())
	assert.Positive(t, reads.Load())
	assert.Less(t, peak, int64(64<<20), "WAL peak")
}

// TRUNCATE empties the WAL after an idle spell and at Close.
func TestTruncateAtIdleAndClose(t *testing.T) {
	path := filepath.Join(t.TempDir(), "godwit.db")
	db, err := Open(t.Context(), path)
	require.NoError(t, err)
	restartCheckpointer(db, 10*time.Millisecond, 100*time.Millisecond)
	_, err = db.Execute(t.Context(), "CREATE TABLE t(x BLOB)")
	require.NoError(t, err)
	_, err = db.Execute(t.Context(), "INSERT INTO t(x) VALUES (randomblob(100000))")
	require.NoError(t, err)
	_, err = db.Query(lane(t.Context(), Interactive), "SELECT count(*) FROM t") // readers open
	require.NoError(t, err)
	require.Eventually(t, func() bool { return walSize(path) == 0 }, 3*time.Second, 10*time.Millisecond, "TRUNCATE at idle")

	_, err = db.Execute(t.Context(), "INSERT INTO t(x) VALUES (randomblob(100000))")
	require.NoError(t, err)
	require.Positive(t, walSize(path))
	// A raw reader keeps the WAL file from being deleted at close, so the
	// size seen is the TRUNCATE's.
	other, err := sqlite.Open(t.Context(), path, sqlite.OpenOptions{ReadOnly: true})
	require.NoError(t, err)
	defer other.Close()
	require.NoError(t, db.Close())
	assert.Zero(t, walSize(path), "TRUNCATE at close")
	require.NoError(t, db.Close(), "a second Close is harmless")
}

// Idle, the coordinator sleeps: once the WAL is truncated its loop turns no
// more until a commit, which it checkpoints as before, truncating again
// after the next idle spell.
func TestCheckpointerSleepsWhileIdle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "godwit.db")
	db, err := Open(t.Context(), path)
	require.NoError(t, err)
	defer db.Close()
	restartCheckpointer(db, 10*time.Millisecond, 100*time.Millisecond)
	ck := db.lanes.ck
	_, err = db.Execute(t.Context(), "CREATE TABLE t(x BLOB)")
	require.NoError(t, err)
	_, err = db.Execute(t.Context(), "INSERT INTO t(x) VALUES (randomblob(100000))")
	require.NoError(t, err)
	_, err = db.Query(lane(t.Context(), Interactive), "SELECT count(*) FROM t") // readers open
	require.NoError(t, err)
	require.Eventually(t, func() bool { return walSize(path) == 0 }, 3*time.Second, 10*time.Millisecond, "TRUNCATE at idle")

	turns := ck.turns.Load()
	time.Sleep(300 * time.Millisecond) // 30 ticks
	assert.LessOrEqual(t, ck.turns.Load()-turns, int64(1), "turns while idle")

	_, err = db.Execute(t.Context(), "INSERT INTO t(x) VALUES (randomblob(100000))")
	require.NoError(t, err)
	require.Positive(t, walSize(path))
	require.Eventually(t, func() bool { return walSize(path) == 0 }, 3*time.Second, 10*time.Millisecond, "TRUNCATE at the next idle spell")
}

// The soft RESTART does not hold the writes beside a reader statement that
// cannot end in time: it tries once while that statement is young, then
// waits softRestartPause; once the statement is old it does not try.
func TestSoftRestartBesideLongRead(t *testing.T) {
	db := openLanesDB(t)
	readersOf(t, db)
	db.lanes.stopCheckpointer()
	ck := &checkpointer{holdAt: 0, softRestartAt: 0, restartAt: 1 << 40, pageSize: 4096}
	_, err := db.Execute(t.Context(), "INSERT INTO t(x) VALUES (0)")
	require.NoError(t, err)
	long, cancel := context.WithCancel(WithLane(context.Background(), Interactive, "Long"))
	done := make(chan struct{})
	go func() {
		defer close(done)
		// It reads t first, so it holds a snapshot until it ends.
		db.Query(long, "SELECT (SELECT count(*) FROM t) + (SELECT count(*) FROM (WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c) SELECT x FROM c))")
	}()
	defer func() { cancel(); <-done }()
	require.Eventually(t, func() bool { return db.lanes.oldestRead() > 0 }, time.Second, time.Millisecond)
	time.Sleep(10 * time.Millisecond) // past its read of t
	// A frame past the reader's snapshot: PASSIVE cannot finish.
	_, err = db.Execute(t.Context(), "INSERT INTO t(x) VALUES (1)")
	require.NoError(t, err)

	start := time.Now()
	db.lanes.checkpointAfterCommits(ck)
	assert.GreaterOrEqual(t, time.Since(start), softRestartFor-20*time.Millisecond, "a young statement: one try")
	assert.True(t, ck.softAfter.After(time.Now()), "a failed RESTART pauses the next")
	start = time.Now()
	db.lanes.checkpointAfterCommits(ck)
	assert.Less(t, time.Since(start), softRestartWait, "paused")

	ck.softAfter = time.Time{}
	require.Eventually(t, func() bool { return db.lanes.oldestRead() > softRestartWait }, time.Second, time.Millisecond)
	start = time.Now()
	db.lanes.checkpointAfterCommits(ck)
	assert.Less(t, time.Since(start), softRestartWait, "an old statement: no try")
	assert.True(t, ck.softAfter.IsZero())
}

// holdReaders holds U and B at most holdWait while its PASSIVE waits for
// a busy W, then lets go and returns the caller's result.
func TestHoldReadersBounded(t *testing.T) {
	db := openLanesDB(t)
	rs := readersOf(t, db)
	db.lanes.stopCheckpointer()
	w, err := db.lanes.wq.acquire(t.Context(), Interactive, anyConn) // a long write on W
	require.NoError(t, err)
	defer db.lanes.wq.release(w)
	ck := &checkpointer{holdAt: 0, softRestartAt: 1 << 40, restartAt: 1 << 40, pageSize: 4096}
	last := ckResult{log: 7, copied: 3}
	start := time.Now()
	r, err := db.lanes.holdReaders(t.Context(), ck, last)
	require.NoError(t, err)
	assert.Equal(t, last, r, "nothing done: the caller's result")
	assert.Less(t, time.Since(start), holdWait+time.Second)
	for _, c := range []*conn{rs.u, rs.b} {
		got := rs.tryAcquire(func(x *conn) bool { return x == c })
		require.NotNil(t, got, "%s released", c.name)
		rs.release(got)
	}
}

// A click's write does not wait out the soft RESTART: the coordinator lets
// go of W as soon as an interactive statement waits for it.
func TestSoftRestartYieldsToClick(t *testing.T) {
	db := openLanesDB(t)
	readersOf(t, db)
	db.lanes.stopCheckpointer()
	ck := &checkpointer{holdAt: 0, softRestartAt: 0, restartAt: 1 << 40, pageSize: 4096}
	_, err := db.Execute(t.Context(), "INSERT INTO t(x) VALUES (0)")
	require.NoError(t, err)
	long, cancel := context.WithCancel(WithLane(context.Background(), Interactive, "Long"))
	done := make(chan struct{})
	go func() {
		defer close(done)
		db.Query(long, "SELECT (SELECT count(*) FROM t) + (SELECT count(*) FROM (WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c) SELECT x FROM c))")
	}()
	defer func() { cancel(); <-done }()
	require.Eventually(t, func() bool { return db.lanes.oldestRead() > 0 }, time.Second, time.Millisecond)
	time.Sleep(10 * time.Millisecond)
	_, err = db.Execute(t.Context(), "INSERT INTO t(x) VALUES (1)")
	require.NoError(t, err)

	click := make(chan time.Duration, 1)
	go func() {
		time.Sleep(40 * time.Millisecond) // the RESTART holds W by then
		start := time.Now()
		_, err := db.Execute(lane(context.Background(), Interactive), "INSERT INTO t(x) VALUES (2)")
		assert.NoError(t, err)
		click <- time.Since(start)
	}()
	start := time.Now()
	db.lanes.checkpointAfterCommits(ck)
	assert.Less(t, time.Since(start), softRestartFor, "the RESTART gave up early")
	assert.Less(t, <-click, 100*time.Millisecond, "the click's write")
}

// doneSpy notes a call to Done, which writePause makes only to wait.
type doneSpy struct {
	context.Context
	done atomic.Bool
}

func (c *doneSpy) Done() <-chan struct{} { c.done.Store(true); return c.Context.Done() }

// While the WAL cannot restart, Background writes wait before they start,
// by the WAL file's size: briefly past walSoftRestartAt, until the WAL is
// unstuck (at most walPauseMax) past walPauseLongAt. Background reads and
// the interface's writes never wait.
func TestWritePause(t *testing.T) {
	db := openLanesDB(t)
	readersOf(t, db)
	db.lanes.stopCheckpointer()
	_, err := db.Execute(t.Context(), "CREATE TABLE big(b BLOB)")
	require.NoError(t, err)
	// A long read holds its snapshot, so the WAL cannot restart and grows.
	long, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		db.Query(long, "SELECT (SELECT count(*) FROM t) + (SELECT count(*) FROM (WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c) SELECT x FROM c))")
	}()
	defer func() { cancel(); <-done }()
	require.Eventually(t, func() bool { return db.lanes.oldestRead() > 0 }, time.Second, time.Millisecond)
	time.Sleep(10 * time.Millisecond)
	grow := func(mb int) { // as clicks: they never wait
		t.Helper()
		for range mb {
			_, err := db.Execute(lane(t.Context(), Interactive), "INSERT INTO big(b) VALUES (randomblob(1048576))")
			require.NoError(t, err)
		}
	}
	timed := func(ctx context.Context, write bool) time.Duration {
		t.Helper()
		start := time.Now()
		var err error
		if write {
			_, err = db.Execute(ctx, "INSERT INTO t(x) VALUES (1)")
		} else {
			_, err = db.Query(ctx, "SELECT count(*) FROM t")
		}
		require.NoError(t, err)
		return time.Since(start)
	}
	pause := func() time.Duration {
		start := time.Now()
		db.lanes.writePause(context.Background())
		return time.Since(start)
	}
	// Whether it waited, not how long it took: a no-wait call ran 33 ms on a loaded Windows runner.
	waited := func() bool {
		ctx := &doneSpy{Context: context.Background()}
		db.lanes.writePause(ctx)
		return ctx.done.Load()
	}
	bg := context.Background()
	assert.False(t, waited(), "not stuck")
	db.lanes.walStuck.Store(1)
	assert.False(t, waited(), "a small WAL")
	grow(walSoftRestartAt>>20 + 4)
	assert.True(t, waited(), "past walSoftRestartAt")
	assert.GreaterOrEqual(t, pause(), walPauseShort-5*time.Millisecond)
	// The short pause, not the long one: one 50 ms timer ran 136 ms on a loaded Windows runner.
	assert.Less(t, pause(), walPauseMax/2, "below walPauseLongAt: the short pause")
	db.lanes.walStuck.Store(0)
	assert.False(t, waited(), "unstuck")

	db.lanes.walStuck.Store(1)
	grow((walPauseLongAt-walSoftRestartAt)>>20 + 4)
	require.Greater(t, db.lanes.walFileSize(), int64(walPauseLongAt))
	d := pause()
	assert.GreaterOrEqual(t, d, walPauseMax-10*time.Millisecond, "past walPauseLongAt: the bound")
	assert.Less(t, d, walPauseMax+300*time.Millisecond) // timer slack on slow CI runners (Windows: 1.11 s)
	// Through the store: a Background write waits, reads, clicks and the
	// interface's writes do not.
	assert.GreaterOrEqual(t, timed(bg, true), walPauseMax-10*time.Millisecond)
	assert.Less(t, timed(lane(bg, UIBackground), false), walPauseMax/2, "a read (B holds the long one)")
	assert.Less(t, timed(lane(bg, Interactive), true), walPauseMax/2, "a click")
	assert.Less(t, timed(lane(bg, UIBackground), true), walPauseMax/2, "the interface")
	go func() { time.Sleep(100 * time.Millisecond); db.lanes.walStuck.Store(0) }()
	assert.Less(t, pause(), walPauseMax/2, "unstuck meanwhile: the write goes")
	db.lanes.walStuck.Store(1)
	short, stop := context.WithTimeout(bg, 20*time.Millisecond)
	defer stop()
	start := time.Now()
	db.lanes.writePause(short)
	// Ignoring ctx would wait walPauseMax; a 20 ms timeout ran 75 ms under parallel load.
	assert.Less(t, time.Since(start), walPauseMax/2, "the pause ends with ctx")
}

// The idle TRUNCATE takes no connection a statement holds: while one
// statement outlasts the idle time, interactive reads answer at once
// (it used to take I0 and I1, then wait up to 2 s for the busy one).
func TestIdleTruncateNeverWaits(t *testing.T) {
	for _, l := range []Lane{Background, UIBackground, Interactive} {
		t.Run(l.String(), func(t *testing.T) {
			db := openLanesDB(t)
			readersOf(t, db)
			restartCheckpointer(db, 10*time.Millisecond, 100*time.Millisecond)
			long, cancel := context.WithCancel(WithLane(context.Background(), l, "Long"))
			done := make(chan struct{})
			go func() {
				defer close(done)
				db.Query(long, "SELECT count(*) FROM (WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c) SELECT x FROM c)")
			}()
			defer func() { cancel(); <-done }()
			time.Sleep(250 * time.Millisecond) // past the idle time: the coordinator tries each tick
			var worst time.Duration
			for range 20 {
				start := time.Now()
				_, err := db.Query(lane(t.Context(), Interactive), "SELECT count(*) FROM t")
				require.NoError(t, err)
				worst = max(worst, time.Since(start))
				time.Sleep(15 * time.Millisecond)
			}
			assert.Less(t, worst, 100*time.Millisecond, "worst interactive read")
			tried, _ := db.lanes.truncateIdle()
			assert.False(t, tried, "a connection is held")
		})
	}
}

// Close closes the readers before the writer, and a read after Close fails
// cleanly instead of hanging.
func TestCloseOrder(t *testing.T) {
	db, err := Open(t.Context(), filepath.Join(t.TempDir(), "godwit.db"))
	require.NoError(t, err)
	readersOf(t, db)
	require.NoError(t, db.Close())
	assert.Nil(t, db.lanes.readers.Load())
	_, err = db.Query(lane(t.Context(), Interactive), "SELECT 1")
	assert.True(t, errors.Is(err, sqlite.ErrClosed), "%v", err)
}
