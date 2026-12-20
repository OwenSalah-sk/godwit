package core

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/backend/conn"
	"github.com/godwit-email/godwit/core/auth"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/core/store"
)

// Background sync timing; tests lower the backoff.
var (
	idleMax = 5 * time.Minute // longest IDLE on INBOX before a sync of every folder
	// watchMaxAge caps how long a Watch session (or a cached ErrUnsupported
	// poll fallback) lives before re-dialing, so OS/PAC/VPN proxy changes take
	// effect promptly and transient push refusals (e.g. EWS subscription
	// quota) can recover without restarting.
	watchMaxAge = 5 * time.Minute
	backoffMin  = 2 * time.Second // first wait after a failure, doubled per failure
	backoffMax  = 5 * time.Minute
	// chatterWithin: a server update that ends IDLE sooner than this after it
	// began is chatter. A run of chatter waits between rounds as failures do, so a
	// server that keeps reporting changes (or one the sync itself sets off) cannot
	// spin the worker through back-to-back full syncs (#453).
	chatterWithin = 10 * time.Second
	// oauthRefusedRetry: how long a worker parked on a refused OAuth token waits before signing in again.
	oauthRefusedRetry = 15 * time.Minute
	// focusCatchUp: the window coming to the front syncs every folder of an
	// account whose last full sync is at least this old; one that synced them
	// since goes on with its rounds as they come.
	focusCatchUp = 10 * time.Minute
)

// SetFocusCatchUpForTest replaces focusCatchUp until t ends. Tests only:
// zero has every focus catch up.
func SetFocusCatchUpForTest(t interface{ Cleanup(func()) }, d time.Duration) {
	old := focusCatchUp
	focusCatchUp = d
	t.Cleanup(func() { focusCatchUp = old })
}

// SetChatterWithinForTest replaces chatterWithin until t ends. Tests only.
func SetChatterWithinForTest(t interface{ Cleanup(func()) }, d time.Duration) {
	old := chatterWithin
	chatterWithin = d
	t.Cleanup(func() { chatterWithin = old })
}

// Test hooks, nil in production: beforeWorkerExit runs as a worker exits (tests
// make exits slow), onParked each time a worker parks on reauth_required.
var (
	beforeWorkerExit func()
	onParked         func(id int64)
	// afterWorkerSync 报告成功后台同步的请求范围，供测试等待模式切换完成。
	afterWorkerSync func(id int64, only []backend.FolderRef)
)

// wakeSource is what a time set with wakeWorkerAt is for. Each source keeps its
// own time, so one does not drop another's.
type wakeSource int

const (
	wakeOutbox       wakeSource = iota // the next queued outbox item comes due
	wakeOps                            // the next purge or archive undo window ends
	wakeServerDrafts                   // a changed draft's server copy comes due (ADR 0050)
	wakeSources
)

// worker is one account's background sync goroutine.
type worker struct {
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
	wake   chan struct{} // buffered 1: a local change asks for a sync
	send   chan struct{} // deadlines and enqueue wake the independent sender
	full   atomic.Bool   // 全量请求不随普通唤醒被节流消费而丢失。
	redial atomic.Bool   // server, protocol, or credentials changed: tear down Watch and re-dial
	fullAt atomic.Int64  // when a sync of every folder last ended, Unix nanoseconds; 0 for none yet
	// due is when each source wants a sync, zero for none; stopTimer stops the
	// timer set for the earliest, nil if none. Under workersMu.
	due       [wakeSources]time.Time
	stopTimer func() bool
}

// startWorker starts the account's worker if AutoSync is on, the service is open
// and the account has none yet.
func (s *Service) startWorker(id int64) {
	if !s.opts.AutoSync {
		return
	}
	s.workersMu.Lock()
	defer s.workersMu.Unlock()
	if s.closed || s.workers[id] != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	w := &worker{ctx: ctx, cancel: cancel, done: make(chan struct{}), wake: make(chan struct{}, 1), send: make(chan struct{}, 1)}
	if s.workers == nil {
		s.workers = map[int64]*worker{}
	}
	s.workers[id] = w
	go func() {
		defer close(w.done)
		senderDone := make(chan struct{})
		go func() {
			defer close(senderDone)
			s.runSender(ctx, id, w)
		}()
		s.runWorker(ctx, id, w)
		cancel()
		<-senderDone
		s.workersMu.Lock()
		if w.stopTimer != nil {
			w.stopTimer() // ctx is done: none is set again
		}
		s.workersMu.Unlock()
		if beforeWorkerExit != nil {
			beforeWorkerExit()
		}
	}()
}

// runSender submits queued Graph/SMTP mail independently of the receive
// connection. The regular sync still reconciles uncertain items and files SMTP
// copies. Both routes use the same outbox lock and durable state transitions.
func (s *Service) runSender(ctx context.Context, id int64, w *worker) {
	for ctx.Err() == nil {
		// OutboxChanged and smtp_reauth describe send failures. SyncFailed
		// would incorrectly end the UI's progress for a concurrent receive.
		if err := s.processOutbox(ctx, nil, id, false); err != nil && ctx.Err() == nil {
			slog.Warn("outbox processing failed", "account", id, "kind", conn.Classify(err))
		}
		select {
		case <-ctx.Done():
			return
		case <-w.send:
		}
	}
}

func (s *Service) wakeSender(id int64) {
	s.workersMu.Lock()
	defer s.workersMu.Unlock()
	if w := s.workers[id]; w != nil {
		select {
		case w.send <- struct{}{}:
		default:
		}
	}
}

// stopWorker stops the account's worker, if any, and waits for it to exit. The
// worker stays registered until then, so a concurrent Close waits for it too.
func (s *Service) stopWorker(id int64) {
	s.workersMu.Lock()
	w := s.workers[id]
	s.workersMu.Unlock()
	if w == nil {
		return
	}
	w.cancel()
	<-w.done
	s.workersMu.Lock()
	if s.workers[id] == w {
		delete(s.workers, id)
	}
	s.workersMu.Unlock()
}

// wakeWorker asks the account's worker for a sync now.
func (s *Service) wakeWorker(id int64) {
	s.workersMu.Lock()
	w := s.workers[id]
	s.workersMu.Unlock()
	if w != nil {
		select {
		case w.wake <- struct{}{}:
		default: // one is already pending
		}
	}
}

// redialWorker asks the account's worker to drop any open Watch session and
// dial again (e.g. after server, protocol, or credential changes).
func (s *Service) redialWorker(id int64) {
	s.workersMu.Lock()
	w := s.workers[id]
	s.workersMu.Unlock()
	if w != nil {
		w.redial.Store(true)
		select {
		case w.wake <- struct{}{}:
		default:
		}
	}
}

// redialAllWorkers asks every running worker to drop any open Watch session and
// dial again (e.g. when proxy settings change).
func (s *Service) redialAllWorkers() {
	s.workersMu.Lock()
	for _, w := range s.workers {
		w.redial.Store(true)
		select {
		case w.wake <- struct{}{}:
		default:
		}
	}
	s.workersMu.Unlock()
}

// fullSynced notes that a sync of every folder of the account just ended.
func (s *Service) fullSynced(id int64) {
	s.workersMu.Lock()
	w := s.workers[id]
	s.workersMu.Unlock()
	if w != nil {
		w.fullAt.Store(time.Now().UnixNano())
	}
}

// wakeWorkerAt has the account's worker sync at t (on the Service's clock) for
// src, in place of the time src set before; a zero t sets none. The worker
// wakes at the earliest time of any source.
func (s *Service) wakeWorkerAt(id int64, src wakeSource, t time.Time) {
	s.workersMu.Lock()
	defer s.workersMu.Unlock()
	w := s.workers[id]
	if w == nil || w.ctx.Err() != nil {
		return
	}
	w.due[src] = t
	s.armWorker(id, w)
}

// armWorker sets w's timer for the earliest time a source wants. When it fires,
// the times it reached are spent, the timer is set for the rest and the worker
// syncs. Under workersMu.
func (s *Service) armWorker(id int64, w *worker) {
	if w.stopTimer != nil {
		w.stopTimer()
		w.stopTimer = nil
	}
	var next time.Time
	for _, t := range w.due {
		if !t.IsZero() && (next.IsZero() || t.Before(next)) {
			next = t
		}
	}
	if next.IsZero() {
		return
	}
	c := s.clk()
	w.stopTimer = c.AfterFunc(next.Sub(c.Now()), func() {
		s.workersMu.Lock()
		if w.ctx.Err() == nil {
			now := c.Now()
			if due := w.due[wakeOutbox]; !due.IsZero() && !due.After(now) {
				select {
				case w.send <- struct{}{}:
				default:
				}
			}
			for i, t := range w.due {
				if !t.After(now) {
					w.due[i] = time.Time{}
				}
			}
			s.armWorker(id, w)
		}
		s.workersMu.Unlock()
		s.wakeWorker(id)
	})
}

func (s *Service) runWorker(ctx context.Context, id int64, w *worker) {
	wake := w.wake
	var aw accountWatch
	defer aw.close()
	var delay, pace time.Duration
	var only []backend.FolderRef // what the last server change touched; nil for a full round
	var fullBy time.Time         // the next full round is due; rounds of only some folders keep it
	for {
		if !s.awaitCredentials(ctx, id, &aw, wake) {
			return
		}
		// Consume any wake queued alongside an IDLE update before reading
		// redial/full/inboxRounds, widening a partial IDLE round to a full
		// round so a local wake (e.g. a Sync window change) is never delayed
		// while avoiding a redundant back-to-back round.
		select {
		case <-wake:
			only = nil
		default:
		}
		if w.redial.Swap(false) {
			aw.reset()
			only = nil
			fullBy = time.Time{}
		}
		full := w.full.Swap(false)
		if full || !time.Now().Before(fullBy) {
			only = nil
		}
		if only == nil {
			fullBy = time.Now().Add(idleMax)
		}
		if s.inboxRounds.Load() && !full {
			if refs := s.inboxOnly(ctx, id); len(refs) > 0 {
				only = refs
				fullBy = time.Now().Add(idleMax) // a full round waits for the window
			}
		}
		poll := s.imapPollInterval(ctx, id)
		var chatter bool
		var changed []backend.FolderRef
		var err error
		if poll == 0 {
			chatter, changed, err = s.syncRound(ctx, id, &aw, wake, only, fullBy)
		} else {
			aw.reset() // polling needs only the sync connection, not a separate IDLE session
			err = s.syncNow(ctx, id, false, only)
			if err == nil && afterWorkerSync != nil {
				afterWorkerSync(id, only)
			}
		}
		only = changed
		if err != nil && full {
			w.full.Store(true)
		}
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			delay = 0
			if poll > 0 && !waitOrWake(ctx, poll, wake) {
				return
			}
			if !chatter {
				pace = 0
				continue
			}
			// The first chatter goes on at once (it may be real mail); a run of it
			// waits 2 s, 4 s, ... up to backoffMax. A local change cuts the wait short.
			p := pace
			pace = min(max(2*pace, backoffMin), backoffMax)
			if p > 0 && !waitOrWake(ctx, p, wake) {
				return
			}
			continue
		}
		aw.reset()
		delay = syncRetryDelay(delay, poll)
		if !waitOrWake(ctx, delay, nil) { // a wake stays pending until the backoff is over
			return
		}
	}
}

func checkIMAPPollMinutes(protocol string, minutes int) error {
	if minutes == 0 {
		return nil
	}
	if protocol != auth.IMAP {
		return errors.New("polling interval can only be set for IMAP accounts")
	}
	switch minutes {
	case 1, 5, 15:
		return nil
	default:
		return errors.New("IMAP polling interval must be 1, 5, or 15 minutes")
	}
}

// imapPollInterval leaves other receiving backends on their original schedule.
func (s *Service) imapPollInterval(ctx context.Context, accountID int64) time.Duration {
	rows, err := s.db.Query(ctx, "SELECT imap_poll_minutes FROM accounts WHERE id = ? AND recv_protocol = ?", accountID, auth.IMAP)
	if err != nil || len(rows.Values) == 0 {
		return 0
	}
	return time.Duration(store.Int(rows.Values[0][0])) * time.Minute
}

// syncRetryDelay preserves push behavior. Polling retries no sooner than its
// regular interval and doubles the wait after consecutive failures.
func syncRetryDelay(previous, poll time.Duration) time.Duration {
	ceiling := backoffMax
	if poll > 0 {
		ceiling = 30 * time.Minute
	}
	return min(max(2*previous, backoffMin, poll), ceiling)
}

// inboxOnly 返回支持文件夹限定的账户的收件箱；没有引用时保持完整同步。
// JMAP 使用账户级游标，必须保留实际完整同步所需的本地收尾。
func (s *Service) inboxOnly(ctx context.Context, accountID int64) []backend.FolderRef {
	rows, err := s.db.Query(ctx, `SELECT f.server_ref FROM folders f JOIN accounts a ON a.id = f.account_id
		WHERE f.account_id = ? AND f.role = 'inbox' AND f.server_ref IS NOT NULL AND a.recv_protocol = 'imap'`, accountID)
	if err != nil || len(rows.Values) == 0 {
		return nil
	}
	refs := make([]backend.FolderRef, 0, len(rows.Values))
	for _, v := range rows.Values {
		refs = append(refs, backend.FolderRef(store.Str(v[0])))
	}
	return refs
}

// waitOrWake waits d, or until wake fires (a nil wake never does). It reports
// false when ctx ends.
func waitOrWake(ctx context.Context, d time.Duration, wake <-chan struct{}) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-wake:
	case <-ctx.Done():
		return false
	}
	return true
}

// awaitCredentials parks the worker while IMAP refuses the password or the
// keychain has none (status reauth_required; SMTP refusing it only pauses the
// outbox, and an unavailable keychain, status error, backs off instead), so it
// makes no login attempts. Any LOGIN that succeeds, as SyncNow's, clears the
// status and wakes it; so does any local change, which only re-reads the status.
// An IMAP server refusing an OAuth token the provider just issued (auth_rejected) is
// often passing, as Outlook's "User is authenticated but not connected" (#981),
// so that parking ends after oauthRefusedRetry and the worker tries again. It
// reports false when ctx ends.
func (s *Service) awaitCredentials(ctx context.Context, id int64, aw *accountWatch, wake chan struct{}) bool {
	var t *time.Timer // set once, so local changes do not push the retry back
	defer func() {
		if t != nil {
			t.Stop()
		}
	}()
	for {
		r, err := s.db.Query(ctx, "SELECT status, status_detail = 'auth_rejected' AND recv_auth = ? AND recv_protocol = ? FROM accounts WHERE id = ?", AuthOAuth, auth.IMAP, id) // IMAP's; SMTP's never parks
		if err != nil || len(r.Values) == 0 || store.Str(r.Values[0][0]) != "reauth_required" {
			return ctx.Err() == nil // on a read error the round reports it
		}
		// Drop any open Watch session before parking on reauth_required.
		aw.reset()
		var retry <-chan time.Time // nil once the reason is another, as a revoked grant; Graph's is a missing consent
		if store.Int(r.Values[0][1]) != 0 {
			if t == nil {
				t = time.NewTimer(oauthRefusedRetry)
			}
			retry = t.C
		}
		if onParked != nil {
			onParked(id)
		}
		select {
		case <-wake:
		case <-retry:
			return true
		case <-ctx.Done():
			return false
		}
	}
}

// accountWatch holds a worker's persistent Watch session across sync rounds so
// IDLE / SSE / EWS streaming wakes do not tear down and re-dial Watch on every
// arrival. Both an active Watch and a cached ErrUnsupported poll fallback
// expire after watchMaxAge so unhookable proxy changes take effect and
// transient push refusals (such as EWS subscription quotas) can recover.
type accountWatch struct {
	release  func()
	stop     context.CancelFunc
	updates  chan struct{}
	watched  chan error
	mu       sync.Mutex
	seen     []backend.FolderRef
	anywhere bool
	active   bool
	poll     time.Duration
	expires  time.Time
}

func (aw *accountWatch) reset() {
	aw.close()
	aw.poll = 0
	aw.expires = time.Time{}
}

func (aw *accountWatch) close() {
	if !aw.active {
		return
	}
	aw.stop()
	aw.release()
	<-aw.watched
	aw.detach()
}

// detach clears an active Watch whose goroutine has already exited.
func (aw *accountWatch) detach() {
	aw.active = false
	if aw.stop != nil {
		aw.stop()
	}
	if aw.release != nil {
		aw.release()
	}
	aw.release, aw.stop = nil, nil
	aw.updates, aw.watched = nil, nil
	aw.seen, aw.anywhere = nil, false
	aw.expires = time.Time{}
}

// touched returns where changes since the last call landed, nil for anywhere.
func (aw *accountWatch) touched() []backend.FolderRef {
	aw.mu.Lock()
	defer aw.mu.Unlock()
	out := aw.seen
	if aw.anywhere {
		out = nil
	}
	aw.anywhere, aw.seen = false, nil
	select { // a token sent after the caller took one: out already has what it marks
	case <-aw.updates:
	default:
	}
	return out
}

// start ensures either an active Watch session (returning poll == 0) or a poll
// duration for this round. When fullBy is earlier than now+watchMaxAge, the
// Watch expiry aligns with fullBy so a periodic full round recycles Watch in
// the same round instead of triggering an immediate back-to-back sync.
func (aw *accountWatch) start(ctx context.Context, s *Service, id int64, fullBy time.Time) (time.Duration, error) {
	now := time.Now()
	if aw.active {
		if !aw.expires.IsZero() && !now.Before(aw.expires) {
			aw.close()
		} else {
			select {
			case err := <-aw.watched:
				aw.detach()
				return 0, s.workerFailed(ctx, id, err)
			default:
				return 0, nil
			}
		}
	}
	if aw.poll > 0 {
		if !aw.expires.IsZero() && !now.Before(aw.expires) {
			aw.poll = 0
			aw.expires = time.Time{}
		} else {
			return aw.poll, nil
		}
	}
	recv, release, err := s.dialAccount(ctx, id)
	if err != nil {
		return 0, s.workerFailed(ctx, id, err)
	}
	updates := make(chan struct{}, 1)
	watched := make(chan error, 1)
	wctx, stop := context.WithCancel(ctx)
	aw.release, aw.stop, aw.updates, aw.watched = release, stop, updates, watched
	aw.seen, aw.anywhere = nil, false
	go func() {
		watched <- recv.Watch(wctx, func(fs []backend.FolderRef) {
			aw.mu.Lock()
			aw.anywhere = aw.anywhere || len(fs) == 0
			for _, f := range fs {
				if !slices.Contains(aw.seen, f) {
					aw.seen = append(aw.seen, f)
				}
			}
			select { // under mu, so touched drains it with what it marks
			case updates <- struct{}{}:
			default:
			}
			aw.mu.Unlock()
		})
	}()
	// Watch wakes once as it starts watching; one that cannot push, or fails
	// before it starts, returns, and the account is polled as often as its
	// backend declares. A refused sign-in is the round's failure.
	select {
	case <-updates:
		aw.touched() // the first wake is for what changed before: this round syncs it
		aw.active = true
		exp := time.Now().Add(watchMaxAge)
		if !fullBy.IsZero() && fullBy.Before(exp) {
			exp = fullBy
		}
		aw.expires = exp
		return 0, nil
	case err := <-watched:
		stop()
		aw.release, aw.stop, aw.updates, aw.watched = nil, nil, nil, nil
		if errors.Is(err, backend.ErrAuthFailed) || ctx.Err() != nil {
			release()
			return 0, s.workerFailed(ctx, id, err)
		}
		if !errors.Is(err, backend.ErrUnsupported) {
			// It cannot watch this round (a proxy that drops the event stream, say):
			// still sync, and poll as for a server that cannot push.
			slog.Default().Warn("could not watch the server for changes; polling instead", "account", id, "err", err)
		}
		d, derr := recv.Describe(ctx)
		release()
		if derr != nil {
			return 0, s.workerFailed(ctx, id, derr)
		}
		if errors.Is(err, backend.ErrUnsupported) {
			aw.poll = d.PollInterval // the backend contract holds it above 0
			aw.expires = time.Now().Add(watchMaxAge)
		}
		return d.PollInterval, nil
	case <-ctx.Done():
		stop()
		release()
		<-watched
		aw.release, aw.stop, aw.updates, aw.watched = nil, nil, nil, nil
		return 0, ctx.Err()
	}
}

// syncRound runs SyncNow, fetching only the folders in only (nil: all), and
// then waits for a reason to sync again, at the latest until fullBy. A second session Watches the server,
// kept open across rounds, so a change that lands during or after the sync
// ends the wait that follows; changed is where it landed, nil for anywhere or
// when no server change ended the wait. chatter reports that a server change
// ended the wait within chatterWithin of its start.
func (s *Service) syncRound(ctx context.Context, id int64, aw *accountWatch, wake chan struct{}, only []backend.FolderRef, fullBy time.Time) (chatter bool, changed []backend.FolderRef, err error) {
	poll, err := aw.start(ctx, s, id, fullBy)
	if err != nil {
		return false, nil, err
	}
	// Drain any Watch update buffered while waiting between rounds (e.g. during
	// chatter backoff) and fold its folders into this sync so we do not trigger
	// an extra round for changes this sync is already about to fetch.
	if aw.active {
		select {
		case <-aw.updates:
			extra := aw.touched()
			if only != nil {
				if extra == nil {
					only = nil
				} else {
					for _, f := range extra {
						if !slices.Contains(only, f) {
							only = append(only, f)
						}
					}
				}
			}
		default:
		}
	}
	if err := s.syncNow(ctx, id, false, only); err != nil {
		return false, nil, err // syncNow announced it
	}
	if afterWorkerSync != nil {
		afterWorkerSync(id, only)
	}
	if poll == 0 {
		start := time.Now()
		waitUntil := fullBy
		if aw.active && !aw.expires.IsZero() && aw.expires.Before(waitUntil) {
			waitUntil = aw.expires
		}
		t := time.NewTimer(time.Until(waitUntil))
		defer t.Stop()
		select {
		case <-aw.updates:
			return time.Since(start) < chatterWithin, aw.touched(), nil
		case err := <-aw.watched:
			aw.detach()
			return false, nil, s.workerFailed(ctx, id, err)
		case <-wake:
		case <-t.C:
		case <-ctx.Done():
			return false, nil, ctx.Err()
		}
		return false, nil, nil
	}
	t := time.NewTimer(poll)
	defer t.Stop()
	select {
	case <-t.C:
	case <-wake:
	case <-ctx.Done():
	}
	return false, nil, nil
}

// workerFailed announces a failure outside SyncNow, unless the worker is stopping.
func (s *Service) workerFailed(ctx context.Context, id int64, err error) error {
	if ctx.Err() == nil {
		s.bus.Publish(events.Event{Type: events.SyncFailed, AccountID: id, Error: err.Error(), Kind: string(conn.Classify(err))})
	}
	return err
}
