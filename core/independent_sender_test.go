package core

import (
	"context"
	"testing"
	"time"

	"github.com/godwit-email/godwit/core/auth"
	"github.com/godwit-email/godwit/core/events"
	"github.com/stretchr/testify/require"
)

// Register the wake channels without a consumer so a missed wake cannot be
// hidden by the receive worker processing the same message.
func observeSenderWake(t *testing.T, e *sendEnv) *worker {
	t.Helper()
	w := &worker{ctx: bg, send: make(chan struct{}, 1), wake: make(chan struct{}, 1)}
	e.s.workers = map[int64]*worker{e.acc.ID: w}
	t.Cleanup(func() {
		if w.stopTimer != nil {
			w.stopTimer()
		}
		delete(e.s.workers, e.acc.ID)
	})
	return w
}

func TestIndependentSenderRetryDuringSync(t *testing.T) {
	for _, action := range []string{"retry_now", "resend"} {
		t.Run(action, func(t *testing.T) {
			e := newSendEnv(t, false)
			e.sendNew(t)
			item := e.onlyItem(t)
			if action == "resend" {
				_, err := e.s.db.Execute(bg, "UPDATE outbox SET state='failed' WHERE id=?", item.ID)
				require.NoError(t, err)
			} else {
				_, err := e.s.db.Execute(bg, "UPDATE outbox SET next_attempt_at=? WHERE id=?", e.clock.Now().Add(time.Hour).UnixMilli(), item.ID)
				require.NoError(t, err)
			}
			unlock, err := e.s.lockAccount(bg, e.acc.ID)
			require.NoError(t, err)
			defer unlock()
			w := observeSenderWake(t, e)
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			require.NoError(t, e.s.ResolveOutbox(ctx, item.ID, action))
			require.Len(t, w.send, 1)
			require.Len(t, w.wake, 1)
			require.NoError(t, e.s.processOutbox(ctx, nil, e.acc.ID, false))
			require.NoError(t, e.s.processOutbox(ctx, nil, e.acc.ID, false))
			require.Len(t, e.smtp.Messages(), 1)
		})
	}
}

func TestIndependentSenderRecheck(t *testing.T) {
	e := newReceiveOnlyEnv(t)
	w := observeSenderWake(t, e)
	e.smtp.RejectAuth(false)
	_, err := e.s.RecheckSending(t.Context(), e.acc.ID)
	require.NoError(t, err)
	require.Len(t, w.send, 1)
	require.Len(t, w.wake, 1)
}

func TestIndependentSenderLeavesReceiveDeadline(t *testing.T) {
	e := newSendEnv(t, false)
	e.sendNew(t)
	w := observeSenderWake(t, e)
	for _, tc := range []struct{ protocol, status string }{{auth.JMAP, "ok"}, {auth.EWS, "ok"}, {auth.GmailAPI, "ok"}, {auth.SMTP, "reauth_required"}} {
		_, err := e.s.db.Execute(bg, "UPDATE accounts SET send_protocol=?,status=? WHERE id=?", tc.protocol, tc.status, e.acc.ID)
		require.NoError(t, err)
		due := e.clock.Now()
		w.due[wakeOutbox] = due
		require.NoError(t, e.s.processOutbox(bg, nil, e.acc.ID, false))
		require.Equal(t, due, w.due[wakeOutbox], tc.protocol)
	}
	require.Empty(t, e.smtp.Messages())
}

func TestIndependentSenderAuthFailureIsNotSyncFailure(t *testing.T) {
	e := newSendEnv(t, false)
	e.sendNew(t)
	e.smtp.RejectAuth(true)
	ch, unsub := e.s.Subscribe()
	defer unsub()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	w := &worker{send: make(chan struct{})}
	done := make(chan struct{})
	go func() { defer close(done); e.s.runSender(ctx, e.acc.ID, w) }()
	// The unbuffered wake is accepted only after the first round has returned.
	select {
	case w.send <- struct{}{}:
	case <-time.After(5 * time.Second):
		t.Fatal("sender did not finish")
	}
	cancel()
	<-done
	ev := collect(ch)
	require.Empty(t, ofType(ev, events.SyncFailed))
	require.NotEmpty(t, ofType(ev, events.OutboxChanged))
	require.Equal(t, 1, e.count(t, "SELECT count(*) FROM accounts WHERE smtp_reauth=1"))
}
