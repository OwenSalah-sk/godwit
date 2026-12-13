package core

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The janitor writes only to delete: with nothing past its time, a pass
// reads when each table's oldest row comes due and makes no query until
// then; rows past their time go at the first pass, and an event a cursor
// still holds is looked for at each pass, with no write.
func TestJanitorWritesOnlyToDelete(t *testing.T) {
	s := newLabelService(t, "", "zh-CN")
	ctx := t.Context()
	exec := func(sql string, args ...any) {
		t.Helper()
		_, err := s.db.Execute(ctx, sql, args...)
		require.NoError(t, err)
	}
	count := func(table string) int64 {
		t.Helper()
		rows, err := s.db.Query(ctx, "SELECT COUNT(*) FROM "+table)
		require.NoError(t, err)
		return rows.Values[0][0].(int64)
	}
	exec("DELETE FROM event_cursors")
	exec("DELETE FROM events_log")
	now := time.Now()
	exec("INSERT INTO events_log(type, created_at) VALUES ('x', ?)", now.Unix())
	exec("INSERT INTO ai_cache(key, account_id, output, created_at) VALUES ('k', 1, 'o', ?)", now.Add(-time.Hour).Unix())

	var j janitor
	w := s.db.Writes()
	s.janitorPass(ctx, &j)
	assert.Equal(t, w, s.db.Writes(), "nothing to delete, yet it wrote")
	assert.Equal(t, time.Unix(now.Unix(), 0).Add(eventsKeepFor), j.events)
	assert.Equal(t, time.Unix(now.Add(-time.Hour).Unix(), 0).Add(aiCacheKeepFor), j.aiCache)
	gone, cancel := context.WithCancel(ctx)
	cancel() // a query in it fails, and the pass would look again next time
	was := j
	s.janitorPass(gone, &j)
	assert.Equal(t, was, j, "queried before anything came due")

	// Past their time, as at a start after days off: deleted at the first pass.
	exec("INSERT INTO events_log(type, created_at) VALUES ('x', ?)", now.Add(-eventsKeepFor-time.Hour).Unix())
	exec("INSERT INTO ai_cache(key, account_id, output, created_at) VALUES ('old', 1, 'o', ?)", now.Add(-aiCacheKeepFor-time.Hour).Unix())
	j = janitor{}
	s.janitorPass(ctx, &j)
	assert.Equal(t, int64(1), count("events_log"))
	assert.Equal(t, int64(1), count("ai_cache"))
	s.janitorPass(ctx, &j)
	assert.Equal(t, was, j, "the next due, read after deleting")

	// An old event a cursor has not passed stays: read at each pass, never written.
	exec("INSERT INTO event_cursors(consumer, seq) VALUES ('slow', 0)")
	exec("INSERT INTO events_log(type, created_at) VALUES ('x', ?)", now.Add(-eventsKeepFor-time.Hour).Unix())
	j = janitor{}
	w = s.db.Writes()
	for range 3 {
		s.janitorPass(ctx, &j)
	}
	assert.Equal(t, w, s.db.Writes(), "deleted nothing, yet it wrote")
	assert.Equal(t, int64(2), count("events_log"))
	exec("UPDATE event_cursors SET seq = 1000000")
	s.janitorPass(ctx, &j)
	assert.Equal(t, int64(1), count("events_log"), "passed, the old event goes")
}
