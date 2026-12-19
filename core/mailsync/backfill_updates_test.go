package mailsync

import (
	"testing"
	"time"

	"github.com/godwit-email/godwit/core/events"
	"github.com/stretchr/testify/require"
)

func TestBackfillUpdates(t *testing.T) {
	bus := events.New()
	ch, stop := bus.Subscribe()
	defer stop()
	now := time.Unix(100, 0)
	notify := backfillNotifier(bus, 7, func() time.Time { return now })
	notify(1, 21)
	require.Empty(t, ch)
	now = now.Add(2 * time.Second)
	notify(2, 22)
	notify(3, 23)
	require.Len(t, ch, 1)
	require.Equal(t, events.Event{Type: events.MessagesChanged, AccountID: 7, MessageIDs: []int64{1, 2}, ThreadIDs: []int64{21, 22}}, <-ch)
	now = now.Add(2 * time.Second)
	notify(4, 24)
	require.Len(t, ch, 1)
	require.Equal(t, []int64{3, 4}, (<-ch).MessageIDs)
}
