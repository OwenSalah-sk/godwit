package core

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/core/ai"
	"github.com/godwit-email/godwit/core/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// rawExec runs sql on s's database through a connection of its own: no
// store statement, so the store's write count (store.DB.Writes) stays.
func rawExec(t *testing.T, s *Service, sql string, args ...any) {
	t.Helper()
	path, err := s.db.Path(t.Context())
	require.NoError(t, err)
	raw, err := sqlite.Open(t.Context(), path, sqlite.OpenOptions{})
	require.NoError(t, err)
	defer raw.Close()
	_, err = raw.Execute(t.Context(), sql, args...)
	require.NoError(t, err)
}

// storeWrite is a write through the store that changes nothing.
func storeWrite(t *testing.T, s *Service) {
	t.Helper()
	_, err := s.db.Execute(t.Context(), "UPDATE meta SET value = value WHERE key = 'none'")
	require.NoError(t, err)
}

// After a look that found no work, a poll with nothing written through the
// store since looks no more: the rows are as they were. Work made behind
// the store's back (a raw connection) is found after the next write.
func TestLabelerPollLooksOnlyAfterAWrite(t *testing.T) {
	clock := &timerClock{}
	testHookClock = clock
	t.Cleanup(func() { testHookClock = nil })
	s := newLabelService(t, "", "zh-CN")
	j := &fakeJudge{}
	useLabelJudge(s, j)
	id := addMessage(t, s, "a", "a@x", "", "", time.Now().Unix())
	setLabeledAt(t, s, id, 100) // labeled: nothing to do
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { s.runLabeler(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	require.Eventually(t, func() bool { return s.labelQuiet.still(s.db) }, 5*time.Second, 5*time.Millisecond, "the first look")

	rawExec(t, s, "UPDATE messages SET labeled_at = 0 WHERE id = ?", id)
	clock.fire(hookPoll)
	time.Sleep(100 * time.Millisecond)
	assert.Zero(t, j.count(), "nothing written since: the poll did not look")

	storeWrite(t, s)
	clock.fire(hookPoll)
	require.Eventually(t, func() bool { return j.count() > 0 }, 5*time.Second, 5*time.Millisecond, "a poll after a write looks")
}

func TestSecurityScannerPollLooksOnlyAfterAWrite(t *testing.T) {
	clock := &timerClock{}
	testHookClock = clock
	t.Cleanup(func() { testHookClock = nil })
	s := newLabelService(t, "", "de")
	s.securityJudge = func(context.Context) (ai.Judge, error) { return &fakeJudge{p: map[string]float64{}}, nil }
	id := addMessage(t, s, "Hi", "bob@example.com", "hello", "", time.Now().Unix())
	scanned := func() int64 {
		rows, err := s.db.Query(t.Context(), "SELECT COALESCE(security_scanned_at, -1) FROM messages WHERE id = ?", id)
		require.NoError(t, err)
		return store.Int(rows.Values[0][0])
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { s.runSecurityScanner(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	// Its first look writes (requeueListMail's mark): the next finds none.
	require.Eventually(t, func() bool { clock.fire(hookPoll); return s.securityQuiet.still(s.db) }, 5*time.Second, 5*time.Millisecond, "a look with no work")

	rawExec(t, s, "UPDATE messages SET security_scanned_at = 0 WHERE id = ?", id) // queued
	clock.fire(hookPoll)
	time.Sleep(100 * time.Millisecond)
	assert.Zero(t, scanned(), "nothing written since: the poll did not look")

	storeWrite(t, s)
	clock.fire(hookPoll)
	require.Eventually(t, func() bool { return scanned() > 0 }, 5*time.Second, 5*time.Millisecond, "a poll after a write looks")
}

func TestHookPollLooksOnlyAfterAWrite(t *testing.T) {
	clock := useFakeClock(t)
	var idle atomic.Int64
	setPluginHook(t, func(stage, name string) error {
		if stage == "hook.idle" && name == "rec" {
			idle.Add(1)
		}
		return nil
	})
	s := newMailContextService(t)
	startTestPlugin(t, s, "rec", hookPerms, recorder)
	add := func(subject string) {
		_, err := s.db.Execute(bg, `INSERT INTO events_log(type, account_id, message_id, subject, created_at)
			VALUES ('message.received', 1, 1, ?, unixepoch())`, subject)
		require.NoError(t, err)
	}
	add("one")
	s.notifyHooks()
	waitLog(t, s, "rec", 1)
	// Wait for every consumer (rec and built-in rules) to finish "one", then
	// for rec to complete an empty look with no intervening store writes.
	require.Eventually(t, func() bool {
		rows, err := s.db.Query(bg, `SELECT (SELECT max(seq) FROM events_log),
			(SELECT min(seq) FROM (SELECT seq FROM plugin_cursors UNION ALL SELECT seq FROM event_cursors))`)
		require.NoError(t, err)
		return store.Int(rows.Values[0][0]) == store.Int(rows.Values[0][1])
	}, 5*time.Second, 5*time.Millisecond, "every cursor moved past one")
	// Invalidate any earlier idle mark so the next poll is guaranteed to run
	// an empty look after every consumer finished "one".
	seen := idle.Load()
	storeWrite(t, s)
	require.Eventually(t, func() bool {
		clock.tick()
		return idle.Load() > seen
	}, 5*time.Second, 5*time.Millisecond, "a look with no work")

	rawExec(t, s, `INSERT INTO events_log(type, account_id, message_id, subject, created_at)
		VALUES ('message.received', 1, 1, 'two', unixepoch())`)
	clock.tick()
	time.Sleep(100 * time.Millisecond)
	assert.Len(t, hookLog(t, s, "rec"), 1, "nothing written since: the poll did not look")

	storeWrite(t, s)
	clock.tick()
	assert.Equal(t, "two", waitLog(t, s, "rec", 2)[1].Subject, "a poll after a write looks")
}
