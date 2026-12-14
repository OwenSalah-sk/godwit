package imapbackend

import (
	"context"
	"log/slog"
	"slices"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
)

// gapRecent is how recent a message found below the cursor must be to count
// as new mail (an arrival: notified, receive rules run); an older one is
// filled in quietly, as a backfill is.
var gapRecent = 24 * time.Hour

// fillGaps imports the messages at or below f's last UID that the server has
// (on, which leaves out messages marked \Deleted) and local storage does not,
// within the sync window. fetchNew finds only UIDs above the cursor, so
// without this a message would never come whose UID the server gave out below
// it (some Exchange gateways do not give UIDs out in arrival order) or that a
// FETCH left out while the cursor moved past it (ADR 0065). A count window
// fills only among the server's newest Newest UIDs, since below them is
// backfill's and Older's; a months window narrows the candidates with one UID
// SEARCH over their span. A folder whose first sync or range backfill is not
// done is left to them.
func (s *syncer) fillGaps(ctx context.Context, f *folder, on []imap.UID) (bool, error) {
	if s.req.Local == nil || !f.synced || f.last == 0 || !s.windowFilled(f) {
		return false, nil
	}
	slices.Sort(on)
	on = slices.Compact(on)
	// Not the oldest UID held: a location far below the window (Gmail's All
	// Mail copy of old mail, kept) would widen it to everything above.
	if n := s.req.Window.Newest; n > 0 && len(on) > n {
		on = on[len(on)-n:]
	}
	held, err := s.held(ctx, f)
	if err != nil {
		return false, err
	}
	var gaps []imap.UID
	for _, u := range on {
		if _, ok := held[f.ref(uint32(u))]; !ok && uint32(u) <= f.last {
			gaps = append(gaps, u)
		}
	}
	if len(gaps) == 0 {
		return false, nil
	}
	if since := s.req.Window.Since; s.req.Window.Newest <= 0 && !since.IsZero() {
		var span imap.UIDSet
		span.AddRange(gaps[0], gaps[len(gaps)-1])
		found, err := s.c.UIDSearch(&imap.SearchCriteria{UID: []imap.UIDSet{span}, Since: since, NotFlag: []imap.Flag{imap.FlagDeleted}}, nil).Wait()
		if err != nil {
			return false, err
		}
		keep := map[imap.UID]bool{}
		for _, u := range found.AllUIDs() {
			keep[u] = true
		}
		gaps = slices.DeleteFunc(gaps, func(u imap.UID) bool { return !keep[u] })
		if len(gaps) == 0 {
			return false, nil
		}
	}
	slog.Info("imap: importing messages the server has below the cursor", "folder", f.name, "count", len(gaps),
		"first", uint32(gaps[0]), "last", uint32(gaps[len(gaps)-1]))
	incomplete := false
	for page := range slices.Chunk(gaps, s.page) {
		if s.budget <= 0 {
			s.more = true // this round's pages are spent; the next round finds the rest
			return true, nil
		}
		s.budget--
		msgs, _, located, err := s.fetchImport(ctx, f, imap.UIDSetNum(page...), true)
		if err != nil {
			return false, err
		}
		if len(msgs)+len(located) < len(page) {
			incomplete = true
		}
		cutoff := time.Now().Add(-gapRecent)
		var fresh, old []*imapclient.FetchMessageBuffer
		for _, m := range msgs {
			if m.InternalDate.After(cutoff) {
				fresh = append(fresh, m)
			} else {
				old = append(old, m)
			}
		}
		slices.SortFunc(old, byUID)
		slices.SortFunc(fresh, byUID)
		if len(old)+len(located) > 0 {
			if err := s.appear(f, old, true, located, nil); err != nil {
				return false, err
			}
		}
		if len(fresh) > 0 {
			// With f's state, as fetchNew's last page: an inbox announces them now, not at the round's end.
			if err := s.appear(f, fresh, false, nil, func() {}); err != nil {
				return false, err
			}
		}
	}
	return incomplete, nil
}

// windowFilled says whether f's range backfill is done (always, for a count
// window): until then the backfill, in pages, is what imports the window.
func (s *syncer) windowFilled(f *folder) bool {
	if s.req.Window.Newest > 0 {
		return true
	}
	mark := time.Unix(0, 0)
	if !s.req.Window.Since.IsZero() {
		mark = s.req.Window.Since
	}
	return !f.filled.IsZero() && !f.filled.After(mark)
}
