package imapbackend

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/godwit-email/godwit/backend"
)

// pageSize is how many messages one page fetches when SyncRequest.PageSize is 0.
const pageSize = 1000

// folder is a folder in a sync round: its name (its FolderRef) and the state
// its cursor encodes.
type folder struct {
	name           string
	role           backend.Role
	cursor         backend.Cursor
	validity, last uint32
	modseq         uint64
	uidnext, count uint32
	synced         bool
	filled         time.Time
	snapshotNeeded bool
	status         *imap.StatusData // from LIST-STATUS when supported
}

func newFolder(name string, role backend.Role, st backend.FolderState) *folder {
	c := decodeFolderCursor(string(st.Cursor))
	return &folder{
		name: name, role: role, cursor: st.Cursor,
		validity: c.validity, last: c.last, modseq: c.modseq, uidnext: c.uidnext, count: c.count,
		synced: st.Synced, filled: st.Filled, snapshotNeeded: st.SnapshotNeeded,
	}
}

func (f *folder) fref() backend.FolderRef { return backend.FolderRef(f.name) }

func (f *folder) ref(uid uint32) backend.MessageRef {
	return backend.MessageRef(Encode(f.validity, uid))
}

func (f *folder) state() backend.FolderState {
	return backend.FolderState{
		Cursor: backend.Cursor(encodeFolderCursor(folderCursor{
			validity: f.validity, last: f.last, modseq: f.modseq, uidnext: f.uidnext, count: f.count,
		})),
		Synced:         f.synced,
		Filled:         f.filled,
		SnapshotNeeded: f.snapshotNeeded,
	}
}

// syncer is one Sync call.
type syncer struct {
	c          *imapclient.Client
	req        backend.SyncRequest
	commit     func(backend.Page) error
	gmail      bool
	condstore  bool
	listStatus bool
	specialUse bool
	section    *imap.FetchItemBodySection
	page       int
	budget     int // range backfill pages left this round
	more       bool
}

// heldLocal is a sync's backend.Local, each call local work for its watchdog.
type heldLocal struct {
	backend.Local
	wd *watchdog
}

func (l heldLocal) KnownIDs(ctx context.Context, ids []string) (map[string]bool, error) {
	defer l.wd.hold()()
	return l.Local.KnownIDs(ctx, ids)
}

func (l heldLocal) HeldRefs(ctx context.Context, folder backend.FolderRef, refs []backend.MessageRef) (map[backend.MessageRef]bool, error) {
	defer l.wd.hold()()
	return l.Local.HeldRefs(ctx, folder, refs)
}

func (l heldLocal) Held(ctx context.Context, folder backend.FolderRef) (map[backend.MessageRef]string, error) {
	defer l.wd.hold()()
	return l.Local.Held(ctx, folder)
}

func (l heldLocal) Lost(ctx context.Context) ([]string, error) {
	defer l.wd.hold()()
	return l.Local.Lost(ctx)
}

// Sync runs one sync round: the folder list, then each folder's new mail,
// backfill and flags reconciliation (RoleInbox first on non-Gmail accounts,
// then the rest in LIST order). When the server advertises CONDSTORE,
// unchanged folders are skipped via LIST-STATUS or STATUS and flag-only
// changes use CHANGEDSINCE instead of a full FolderSnapshot (unless
// FolderState.SnapshotNeeded requests one). A folder the server refuses is
// skipped, so it cannot hold back the others' arrivals round after round; its
// refusal comes back as a backend.FolderError, and a broken connection still
// stops the round.
func (r *Receiver) Sync(ctx context.Context, req backend.SyncRequest, commit func(backend.Page) error) (_ bool, err error) {
	defer r.trace(&err)
	c, wd, err := r.guarded(ctx)
	if err != nil {
		return false, err
	}
	defer wd.stop(&err)
	// Local storage's work owes the server nothing: the watchdog waits it out.
	if req.Local != nil {
		req.Local = heldLocal{req.Local, wd}
	}
	caps := c.Caps()
	s := &syncer{
		c: c, req: req, commit: func(p backend.Page) error { defer wd.hold()(); return commit(p) },
		gmail:      caps.Has(GmailFeature),
		condstore:  caps.Has(imap.CapCondStore),
		listStatus: caps.Has(imap.CapListStatus) || caps.Has(imap.CapIMAP4rev2),
		specialUse: caps.Has(imap.CapSpecialUse),
		page:       cmp.Or(req.PageSize, pageSize), budget: math.MaxInt,
		section: &imap.FetchItemBodySection{Specifier: imap.PartSpecifierHeader, HeaderFields: req.HeaderFields, Peek: true},
	}
	if req.Pages > 0 {
		s.budget = req.Pages
	}
	if req.Older > 0 {
		return s.older(ctx)
	}
	var folders []*folder
	if req.Only != nil && !s.gmail && allKnown(req.Only, req.Folders) {
		folders = make([]*folder, 0, len(req.Only))
		seen := make(map[backend.FolderRef]bool, len(req.Only))
		for _, ref := range req.Only {
			if seen[ref] {
				continue
			}
			seen[ref] = true
			var role backend.Role
			if strings.EqualFold(string(ref), "INBOX") {
				role = backend.RoleInbox
			}
			folders = append(folders, newFolder(string(ref), role, req.Folders[ref]))
		}
	} else {
		// If an earlier Apply left a mailbox selected on this connection, unselect
		// it before LIST-STATUS / STATUS so every folder gets fresh status data
		// (RFC 3501 §6.3.10, RFC 5819 §4).
		if s.condstore && req.Only == nil && c.Mailbox() != nil && (caps.Has(imap.CapUnselect) || caps.Has(imap.CapIMAP4rev2)) {
			if err := c.Unselect().Wait(); err != nil {
				var no *imap.Error
				if !errors.As(err, &no) || ctx.Err() != nil {
					return false, err
				}
			}
		}
		folders, err = s.folders(ctx)
		if err != nil {
			return false, err
		}
	}
	if s.gmail {
		if err := s.identify(ctx, folders); err != nil {
			return false, err
		}
	} else {
		// Sync the inbox before other folders so new inbox arrivals appear
		// immediately instead of waiting behind every other folder.
		slices.SortStableFunc(folders, func(a, b *folder) int {
			ai, bi := a.role == backend.RoleInbox, b.role == backend.RoleInbox
			if ai == bi {
				return 0
			}
			if ai {
				return -1
			}
			return 1
		})
	}
	var refused error
	if req.Only != nil {
		folders = slices.DeleteFunc(folders, func(f *folder) bool { return !slices.Contains(req.Only, f.fref()) })
	}
	for i, f := range folders {
		if req.FolderProgress != nil {
			req.FolderProgress(f.fref(), i, len(folders))
		}
		if err := s.folder(ctx, f); err != nil {
			err = fmt.Errorf("sync %q: %w", f.name, err)
			var no *imap.Error
			if !errors.As(err, &no) || ctx.Err() != nil {
				return s.more, err
			}
			refused = errors.Join(refused, &backend.FolderError{Folder: f.fref(), Err: err})
		}
	}
	if refused != nil { // a skipped folder may yet hold a message reported lost
		return s.more, refused
	}
	if s.gmail && req.Only == nil {
		return s.more, s.keepInAllMail(ctx, folders)
	}
	return s.more, nil
}

func allKnown(only []backend.FolderRef, known map[backend.FolderRef]backend.FolderState) bool {
	if len(only) == 0 {
		return false
	}
	for _, ref := range only {
		if _, ok := known[ref]; !ok {
			return false
		}
	}
	return true
}

// folders reports the server's selectable folders and those gone, in one
// page, and returns them in LIST order. An empty LIST reports nothing.
func (s *syncer) folders(ctx context.Context) ([]*folder, error) {
	var opts *imap.ListOptions
	if s.condstore && s.listStatus && s.req.Only == nil {
		// An extended LIST need not show SPECIAL-USE attributes unless asked
		// (RFC 6154 §2), and Gmail's does not: its [Gmail]/Bin, All Mail,
		// Sent Mail and Starred would lose their roles.
		opts = &imap.ListOptions{ReturnStatus: statusItems(), ReturnSpecialUse: s.specialUse}
	}
	list, err := s.c.List("", "*", opts).Collect()
	if err != nil && opts != nil {
		var no *imap.Error
		if errors.As(err, &no) && ctx.Err() == nil {
			s.listStatus = false
			opts = nil
			list, err = s.c.List("", "*", nil).Collect()
		}
	}
	if err != nil {
		return nil, err
	}
	// RFC 5819 §2 requires servers to mark a LIST-STATUS item \NoSelect when
	// its STATUS fails (e.g. temporary ACL/permission loss). Confirm with a
	// plain LIST before treating any previously known folder as gone so a
	// temporary refusal stays a FolderError instead of deleting cached mail.
	if opts != nil && len(s.req.Folders) > 0 {
		seen := make(map[backend.FolderRef]bool, len(list))
		for _, d := range list {
			if Selectable(d) {
				seen[backend.FolderRef(d.Mailbox)] = true
			}
		}
		needConfirm := false
		for ref := range s.req.Folders {
			if !seen[ref] {
				needConfirm = true
				break
			}
		}
		if needConfirm {
			plain, err := s.c.List("", "*", nil).Collect()
			if err != nil {
				return nil, err
			}
			statuses := make(map[string]*imap.StatusData, len(list))
			for _, d := range list {
				if Selectable(d) && d.Status != nil {
					statuses[d.Mailbox] = d.Status
				}
			}
			for _, d := range plain {
				if st := statuses[d.Mailbox]; st != nil {
					d.Status = st
				}
			}
			list = plain
		}
	}
	var page backend.Page
	var out []*folder
	listed := map[backend.FolderRef]bool{}
	rs := Roles(list)
	for i, d := range list {
		if !Selectable(d) {
			continue
		}
		f := folderOf(d, rs[i])
		listed[f.Ref] = true
		page.Changes = append(page.Changes, backend.FolderUpdated{Folder: f})
		nf := newFolder(d.Mailbox, rs[i], s.req.Folders[f.Ref])
		nf.status = d.Status
		out = append(out, nf)
	}
	if len(out) == 0 {
		return nil, nil
	}
	for _, ref := range slices.Sorted(func(yield func(backend.FolderRef) bool) {
		for ref := range s.req.Folders {
			if !listed[ref] && !yield(ref) {
				return
			}
		}
	}) {
		page.Changes = append(page.Changes, backend.FolderGone{Ref: ref})
	}
	return out, s.commit(page)
}

func statusItems() *imap.StatusOptions {
	return &imap.StatusOptions{
		NumMessages:   true,
		UIDNext:       true,
		UIDValidity:   true,
		HighestModSeq: true,
	}
}

func (s *syncer) folder(ctx context.Context, f *folder) error {
	selected := s.c.Mailbox()
	if !f.snapshotNeeded && s.condstore && s.req.Only == nil && f.synced && f.validity != 0 && f.modseq != 0 && f.uidnext != 0 && (selected == nil || selected.Name != f.name) {
		st := f.status
		if st == nil && !s.listStatus {
			var err error
			st, err = s.c.Status(f.name, statusItems()).Wait()
			if err != nil {
				var no *imap.Error
				if !errors.As(err, &no) || ctx.Err() != nil {
					return err
				}
				st = nil
			}
		}
		if skip, err := s.unchangedByStatus(ctx, f, st); err != nil {
			return err
		} else if skip {
			return nil
		}
	}
	sel, err := s.c.Select(f.name, &imap.SelectOptions{ReadOnly: true, CondStore: s.condstore}).Wait()
	if err != nil {
		return err
	}
	prevValidity, prevModseq, prevUIDNext, prevCount, prevSynced := f.validity, f.modseq, f.uidnext, f.count, f.synced
	if f.validity != sel.UIDValidity {
		reset := f.cursor != "" // a folder new to local storage has nothing to void
		f.validity, f.last, f.modseq, f.uidnext, f.count, f.synced, f.filled, f.snapshotNeeded = sel.UIDValidity, 0, 0, 0, 0, false, time.Time{}, false
		if reset {
			if err := s.commit(backend.Page{Changes: []backend.Change{backend.FolderReset{Ref: f.fref()}},
				Folders: map[backend.FolderRef]backend.FolderState{f.fref(): f.state()}}); err != nil {
				return err
			}
		}
	}
	// A NOMODSEQ mailbox has lost its baseline. Forget it even if a later
	// command fails, so a resumed server cannot match stale STATUS data.
	if f.modseq != 0 && (!s.condstore || sel.HighestModSeq == 0 || sel.UIDNext == 0) {
		f.modseq, f.uidnext, f.count = 0, 0, 0
		if err := s.put(f, nil, true); err != nil {
			return err
		}
	}
	added, err := s.fetchNew(ctx, f, sel)
	if err != nil {
		return err
	}
	if err := s.backfill(ctx, f, sel.NumMessages); err != nil {
		return err
	}
	if !f.snapshotNeeded && s.condstore && prevSynced && f.validity == prevValidity && prevModseq != 0 && sel.HighestModSeq >= prevModseq && added == 0 && uint32(sel.UIDNext) == prevUIDNext && sel.NumMessages == prevCount {
		if sel.HighestModSeq == prevModseq {
			return s.saveCondStore(f, sel)
		}
		return s.changedSince(ctx, f, prevModseq, sel)
	}
	return s.snapshot(ctx, f, sel)
}

func (s *syncer) unchangedByStatus(ctx context.Context, f *folder, st *imap.StatusData) (bool, error) {
	if st == nil || st.NumMessages == nil || st.HighestModSeq == 0 || st.UIDNext == 0 {
		return false, nil
	}
	if st.UIDValidity != f.validity || st.HighestModSeq != f.modseq || uint32(st.UIDNext) != f.uidnext || *st.NumMessages != f.count {
		return false, nil
	}
	need, err := s.needsBackfill(ctx, f, *st.NumMessages)
	return !need, err
}

func (s *syncer) needsBackfill(ctx context.Context, f *folder, n uint32) (bool, error) {
	if f.last == 0 {
		return false, nil
	}
	limit := s.req.Window.Newest
	if limit <= 0 {
		mark := time.Unix(0, 0)
		if !s.req.Window.Since.IsZero() {
			mark = s.req.Window.Since
		}
		return f.filled.IsZero() || f.filled.After(mark), nil
	}
	held, err := s.held(ctx, f)
	if err != nil {
		return false, err
	}
	have, below := len(held), f.last+1
	for ref := range held {
		_, uid := Decode(string(ref))
		below = min(below, uid)
	}
	return have < limit && have < int(n) && below > 1, nil
}

func (s *syncer) setCondStore(f *folder, sel *imap.SelectData) bool {
	if !s.condstore || sel.HighestModSeq == 0 || sel.UIDNext == 0 || f.last >= uint32(sel.UIDNext) {
		return false
	}
	if f.modseq == sel.HighestModSeq && f.uidnext == uint32(sel.UIDNext) && f.count == sel.NumMessages {
		return false
	}
	f.modseq, f.uidnext, f.count = sel.HighestModSeq, uint32(sel.UIDNext), sel.NumMessages
	return true
}

func (s *syncer) saveCondStore(f *folder, sel *imap.SelectData) error {
	if !s.setCondStore(f, sel) {
		return nil
	}
	return s.put(f, nil, true)
}

// put commits changes and, when not nil, the folder's state.
func (s *syncer) put(f *folder, changes []backend.Change, state bool) error {
	p := backend.Page{Changes: changes}
	if state {
		p.Folders = map[backend.FolderRef]backend.FolderState{f.fref(): f.state()}
	}
	return s.commit(p)
}

// fetchNew reports messages above the cursor's last UID; the first sync of a
// count window takes only the newest Window.Newest (n is the mailbox's
// message count), and that of a months or all window only notes the top UID,
// leaving the mail to the backfill. What it reports in a folder whose first
// sync completed is new mail, whatever its date (a folder synced empty
// included); completing one marks it synced.
func (s *syncer) fetchNew(ctx context.Context, f *folder, sel *imap.SelectData) (int, error) {
	n := sel.NumMessages
	limit := s.req.Window.Newest
	if n == 0 {
		return 0, s.advance(f, f.last, nil)
	}
	if !f.synced && limit <= 0 { // a folder synced empty gets its mail as new below
		top, err := s.c.Fetch(imap.SeqSetNum(n), &imap.FetchOptions{UID: true}).Collect()
		if err != nil {
			return 0, err
		}
		if len(top) == 0 {
			return 0, fmt.Errorf("no message %d", n)
		}
		return 0, s.advance(f, uint32(top[0].UID), nil)
	}
	// A first sync, or the reimport after a UIDVALIDITY reset (which clears
	// synced), is not new mail, even if an earlier attempt stopped partway.
	backfill := !f.synced
	if f.last == 0 && limit > 0 {
		start := uint32(1)
		if n > uint32(limit) {
			start = n - uint32(limit) + 1
		}
		var set imap.SeqSet
		set.AddRange(start, 0)
		return int(n - start + 1), s.importAbove(ctx, f, set, backfill, true)
	}
	if s.condstore && sel.HighestModSeq > 0 && f.synced && sel.UIDNext > 0 && uint32(sel.UIDNext) <= f.last+1 {
		return 0, nil
	}
	// A page at a time: a folder that gains 50,000 messages at once (a bulk
	// move in webmail) never sits in memory whole, and a dropped connection
	// keeps the pages already reported.
	var above imap.UIDSet
	above.AddRange(imap.UID(f.last+1), 0)
	found, err := s.c.UIDSearch(&imap.SearchCriteria{UID: []imap.UIDSet{above}}, nil).Wait()
	if err != nil {
		return 0, err
	}
	uids := slices.DeleteFunc(found.AllUIDs(), func(u imap.UID) bool { return uint32(u) <= f.last }) // "n:*" includes n when nothing is new
	slices.Sort(uids)
	for page := range slices.Chunk(uids, s.page) {
		if err := s.importAbove(ctx, f, imap.UIDSetNum(page...), backfill, false); err != nil {
			return len(uids), err
		}
	}
	return len(uids), s.advance(f, f.last, nil)
}

// advance records a completed fetchNew, with changes: the cursor and synced in one page.
func (s *syncer) advance(f *folder, last uint32, changes []backend.Change) error {
	if last == f.last && f.synced && len(changes) == 0 {
		return nil
	}
	if last != f.last {
		f.modseq, f.uidnext, f.count = 0, 0, 0
	}
	f.last, f.synced = last, true
	return s.put(f, changes, true)
}

// importAbove reports the messages of set above the last UID that local
// storage lacks, in UID order, and moves the cursor to the highest UID set
// has; done also marks the folder synced.
func (s *syncer) importAbove(ctx context.Context, f *folder, set imap.NumSet, backfill, done bool) error {
	msgs, top, located, err := s.fetchImport(ctx, f, set, backfill)
	if err != nil {
		return err
	}
	var refs []backend.MessageRef
	for _, m := range msgs {
		refs = append(refs, f.ref(uint32(m.UID)))
	}
	held, err := s.heldRefs(ctx, f, refs)
	if err != nil {
		return err
	}
	todo := msgs[:0]
	for _, m := range msgs {
		if uint32(m.UID) > f.last && !held[f.ref(uint32(m.UID))] {
			todo = append(todo, m)
		}
	}
	slices.SortFunc(todo, byUID)
	last := max(f.last, top)
	return s.appear(f, todo, backfill, located, func() {
		if last != f.last {
			f.modseq, f.uidnext, f.count = 0, 0, 0
		}
		f.last = last
		f.synced = f.synced || done
	})
}

func (s *syncer) heldRefs(ctx context.Context, f *folder, refs []backend.MessageRef) (map[backend.MessageRef]bool, error) {
	if s.req.Local == nil || len(refs) == 0 {
		return map[backend.MessageRef]bool{}, nil
	}
	return s.req.Local.HeldRefs(ctx, f.fref(), refs)
}

func (s *syncer) held(ctx context.Context, f *folder) (map[backend.MessageRef]string, error) {
	if s.req.Local == nil {
		return map[backend.MessageRef]string{}, nil
	}
	return s.req.Local.Held(ctx, f.fref())
}

// importItems is what a sync fetches of each message before its text parts,
// with X-GM-MSGID only from a Gmail server: others refuse the item.
func (s *syncer) importItems() *imap.FetchOptions {
	return &imap.FetchOptions{UID: true, Flags: true, RFC822Size: true, InternalDate: true, GmailMsgID: s.gmail,
		BodyStructure: &imap.FetchItemBodyStructure{Extended: true}, BodySection: []*imap.FetchItemBodySection{s.section}}
}

// fetchImport fetches the messages of set to report in f, and the highest UID
// in set. From Gmail it first fetches only UID, FLAGS and X-GM-MSGID: a
// message local storage holds already, from another folder, is reported in f
// without content (located), and only the others are fetched whole (ADR 0034).
// syncFlags converts IMAP flags for local storage. On Gmail, \Deleted is
// per-label while a message shares one flags row across all labels, so drop
// \Deleted there to prevent a deleted copy in one label from hiding the
// message in Inbox or All Mail when auto-expunge is off.
func (s *syncer) syncFlags(fl []imap.Flag) backend.Flags {
	out := flagsOf(fl)
	if s.gmail {
		out.Keywords = slices.DeleteFunc(out.Keywords, func(k string) bool {
			return k == string(imap.FlagDeleted)
		})
	}
	return out
}

func (s *syncer) fetchImport(ctx context.Context, f *folder, set imap.NumSet, backfill bool) (msgs []*imapclient.FetchMessageBuffer, top uint32, located []backend.Change, err error) {
	opts := s.importItems()
	if s.gmail {
		opts = &imap.FetchOptions{UID: true, Flags: true, GmailMsgID: true}
	}
	if msgs, err = s.c.Fetch(set, opts).Collect(); err != nil {
		return nil, 0, nil, err
	}
	for _, m := range msgs {
		top = max(top, uint32(m.UID))
	}
	msgs = slices.DeleteFunc(msgs, func(m *imapclient.FetchMessageBuffer) bool {
		return isDeleted(m.Flags)
	})
	if !s.gmail {
		return msgs, top, nil, nil
	}
	var refs []backend.MessageRef
	var ids []string
	for _, m := range msgs {
		refs = append(refs, f.ref(uint32(m.UID)))
	}
	held, err := s.heldRefs(ctx, f, refs)
	if err != nil {
		return nil, 0, nil, err
	}
	for _, m := range msgs {
		if m.GmailMsgID != 0 && !held[f.ref(uint32(m.UID))] {
			ids = append(ids, gmailID(m))
		}
	}
	known := map[string]bool{}
	if s.req.Local != nil && len(ids) > 0 {
		if known, err = s.req.Local.KnownIDs(ctx, ids); err != nil {
			return nil, 0, nil, err
		}
	}
	var rest []imap.UID
	for _, m := range msgs {
		switch {
		case held[f.ref(uint32(m.UID))]:
		case m.GmailMsgID != 0 && known[gmailID(m)]:
			located = append(located, backend.MessageAppeared{Location: backend.Location{Folder: f.fref(), Ref: f.ref(uint32(m.UID)), ServerID: gmailID(m)},
				Flags: s.syncFlags(m.Flags), Backfill: backfill})
		default:
			rest = append(rest, m.UID)
		}
	}
	if len(rest) == 0 {
		return nil, top, located, nil
	}
	msgs, err = s.c.Fetch(imap.UIDSetNum(rest...), s.importItems()).Collect()
	return msgs, top, located, err
}

// gmailID is m's X-GM-MSGID as a ServerID: decimal text, "" when not fetched.
func gmailID(m *imapclient.FetchMessageBuffer) string {
	if m.GmailMsgID == 0 {
		return ""
	}
	return strconv.FormatUint(m.GmailMsgID, 10)
}

// appear reports located and msgs, in the order given, with the text parts the
// request picks, a page per text batch. advance, if not nil, moves f's state
// before the last page, which carries it.
func (s *syncer) appear(f *folder, msgs []*imapclient.FetchMessageBuffer, backfill bool, located []backend.Change, advance func()) error {
	if err := fillStructures(s.c, msgs); err != nil {
		return err
	}
	limit := s.req.TextBytes
	all := make([]fetched, len(msgs))
	for i, m := range msgs {
		all[i] = fetched{m: m, part: partOf(m.BodyStructure)}
		if all[i].part != nil && s.req.TextParts != nil {
			all[i].texts = s.req.TextParts(all[i].part)
			sz := map[backend.PartRef]int64{}
			sizes(all[i].part, sz)
			for _, p := range all[i].texts {
				all[i].cost += partCost(sz[p], limit)
			}
		}
	}
	batches := textBatches(all)
	if len(batches) == 0 {
		batches = [][]fetched{nil}
	}
	for i, batch := range batches {
		texts, err := fetchTexts(s.c, batch, limit)
		if err != nil {
			return err
		}
		changes := located
		located = nil
		for _, m := range batch {
			changes = append(changes, backend.MessageAppeared{
				Location: backend.Location{Folder: f.fref(), Ref: f.ref(uint32(m.m.UID)), ServerID: gmailID(m.m)},
				Flags:    s.syncFlags(m.m.Flags), Backfill: backfill,
				Content: &backend.Content{Size: m.m.RFC822Size, Date: m.m.InternalDate, Header: m.m.FindBodySection(s.section),
					Structure: m.part, Text: texts[m.m.UID]},
			})
		}
		last := i == len(batches)-1 && advance != nil
		if last {
			advance()
		}
		if len(changes) > 0 || last {
			if err := s.put(f, changes, last); err != nil {
				return err
			}
		}
	}
	return nil
}

func byUID(x, y *imapclient.FetchMessageBuffer) int { return cmp.Compare(x.UID, y.UID) }

// backfill reports older messages a lower Window.Newest left out: while the
// folder holds fewer than it, the newest server UIDs below the oldest one
// held, up to the shortfall (n is the mailbox's message count). A narrower
// window never deletes mail. A count pages only below the oldest held UID:
// the snapshot checks for holes above that UID, including omitted imports.
func (s *syncer) backfill(ctx context.Context, f *folder, n uint32) error {
	limit := s.req.Window.Newest
	if f.last == 0 {
		return nil
	}
	if limit <= 0 {
		return s.backfillRange(ctx, f)
	}
	held, err := s.held(ctx, f)
	if err != nil {
		return err
	}
	have, below := len(held), f.last+1
	for ref := range held {
		_, uid := Decode(string(ref))
		below = min(below, uid)
	}
	if have >= limit || have >= int(n) || below <= 1 {
		return nil
	}
	var older imap.UIDSet
	older.AddRange(1, imap.UID(below-1))
	found, err := s.c.UIDSearch(&imap.SearchCriteria{UID: []imap.UIDSet{older}, NotFlag: []imap.Flag{imap.FlagDeleted}}, nil).Wait()
	if err != nil {
		return err
	}
	uids := found.AllUIDs()
	slices.Sort(uids)
	uids = uids[max(len(uids)-(limit-have), 0):]
	if len(uids) == 0 {
		return nil
	}
	msgs, _, located, err := s.fetchImport(ctx, f, imap.UIDSetNum(uids...), true)
	if err != nil {
		return err
	}
	if s.condstore && len(msgs)+len(located) < len(uids) && !f.snapshotNeeded {
		// Persist SnapshotNeeded before importing the partial page so a crash
		// between message inserts and a later cursor commit still recovers the
		// omitted UIDs on restart.
		f.snapshotNeeded = true
		if err := s.put(f, nil, true); err != nil {
			return err
		}
	}
	// Newest first: if this stops partway, the oldest held UID still bounds
	// what is missing and the next round resumes below it.
	slices.SortFunc(msgs, func(x, y *imapclient.FetchMessageBuffer) int { return byUID(y, x) })
	return s.appear(f, msgs, true, located, nil)
}

// backfillRange reports the messages up to the last UID that a months window
// (or all) covers and the folder lacks: UID SEARCH SINCE the cutoff, less what
// is held, newest first in pages. UIDs and INTERNALDATE are not monotonic, so
// it diffs the whole window rather than paging below the oldest held UID. A
// window filled once is not searched again until it grows (Filled).
func (s *syncer) backfillRange(ctx context.Context, f *folder) error {
	since := s.req.Window.Since
	mark := time.Unix(0, 0)
	if !since.IsZero() {
		mark = since
	}
	if !f.filled.IsZero() && !f.filled.After(mark) {
		return nil
	}
	if s.budget <= 0 {
		s.more = true // this round's pages are spent
		return nil
	}
	var upto imap.UIDSet
	upto.AddRange(1, imap.UID(f.last))
	found, err := s.c.UIDSearch(&imap.SearchCriteria{UID: []imap.UIDSet{upto}, Since: since, NotFlag: []imap.Flag{imap.FlagDeleted}}, nil).Wait()
	if err != nil {
		return err
	}
	held, err := s.held(ctx, f)
	if err != nil {
		return err
	}
	uids := slices.DeleteFunc(found.AllUIDs(), func(u imap.UID) bool { _, ok := held[f.ref(uint32(u))]; return ok })
	slices.SortFunc(uids, func(x, y imap.UID) int { return cmp.Compare(y, x) })
	for page := range slices.Chunk(uids, s.page) {
		if s.budget <= 0 {
			s.more = true // Filled stays: the next round searches again
			return nil
		}
		s.budget--
		msgs, _, located, err := s.fetchImport(ctx, f, imap.UIDSetNum(page...), true)
		if err != nil {
			return err
		}
		slices.SortFunc(msgs, func(x, y *imapclient.FetchMessageBuffer) int { return byUID(y, x) })
		if err := s.appear(f, msgs, true, located, nil); err != nil {
			return err
		}
	}
	// Persist the snapshot requirement with Filled. A crash between this
	// page and fillGaps must not turn a short import into a completed sync.
	f.filled = mark
	if s.condstore {
		f.snapshotNeeded = true
	}
	return s.put(f, nil, true)
}

// changedSince reports only the messages in 1:last whose flags changed since
// prevModseq (CONDSTORE), avoiding a full FolderSnapshot when no messages were
// added or expunged.
func (s *syncer) changedSince(ctx context.Context, f *folder, prevModseq uint64, sel *imap.SelectData) error {
	if f.last == 0 {
		return s.saveCondStore(f, sel)
	}
	if prevModseq == math.MaxUint64 {
		return s.snapshot(ctx, f, sel)
	}
	var set imap.UIDSet
	set.AddRange(1, imap.UID(f.last))
	// Validate the incremental delta against UID SEARCH MODSEQ (RFC 7162 §3.1.5)
	// so a gateway that omits a changed/replaced UID from FETCH (ADR 0065) cannot
	// hide the message behind an advanced HIGHESTMODSEQ.
	found, err := s.c.UIDSearch(&imap.SearchCriteria{
		UID:    []imap.UIDSet{set},
		ModSeq: &imap.SearchCriteriaModSeq{ModSeq: prevModseq + 1},
	}, nil).Wait()
	if err != nil {
		var no *imap.Error
		if errors.As(err, &no) && ctx.Err() == nil {
			return s.snapshot(ctx, f, sel)
		}
		return err
	}
	want := found.AllUIDs()
	if len(want) == 0 {
		// HIGHESTMODSEQ advanced with no matching UIDs in 1:last (e.g. omitted
		// change or metadata-only bump): reconcile via full snapshot.
		return s.snapshot(ctx, f, sel)
	}
	bufs, err := s.c.Fetch(set, &imap.FetchOptions{UID: true, Flags: true, ChangedSince: prevModseq}).Collect()
	if err != nil {
		return err
	}
	got := make(map[imap.UID]bool, len(bufs))
	refs := make([]backend.MessageRef, len(bufs))
	for i, b := range bufs {
		got[b.UID] = true
		refs[i] = f.ref(uint32(b.UID))
	}
	for _, u := range want {
		if uint32(u) <= f.last && !got[u] {
			return s.snapshot(ctx, f, sel)
		}
	}
	// An out-of-order arrival paired with an expunge can leave both EXISTS
	// and UIDNEXT unchanged. An unknown UID needs membership reconciliation,
	// since FlagsChanged only updates existing locations.
	held, err := s.heldRefs(ctx, f, refs)
	if err != nil {
		return err
	}
	changes := make([]backend.Change, 0, len(bufs))
	for i, b := range bufs {
		if s.req.Local != nil && !held[refs[i]] {
			if isDeleted(b.Flags) {
				continue
			}
			return s.snapshot(ctx, f, sel)
		}
		changes = append(changes, backend.FlagsChanged{
			Location: backend.Location{Folder: f.fref(), Ref: refs[i]},
			Flags:    s.syncFlags(b.Flags),
		})
	}
	save := s.setCondStore(f, sel)
	if len(changes) == 0 && !save {
		return nil
	}
	return s.put(f, changes, save)
}

// snapshot reports the flags of 1:last UID, which local storage diffs for
// changed flags and expunged locations. Nothing unless the FETCH completed:
// a missing UID might only mean a dropped connection. A UID the FETCH
// returned that local storage lacks is imported (fillGaps).
func (s *syncer) snapshot(ctx context.Context, f *folder, sel *imap.SelectData) error {
	if f.last == 0 {
		if sel.NumMessages != 0 {
			// A FETCH that omitted the entire first page is not an empty folder.
			return s.retrySnapshot(f)
		}
		save := s.setCondStore(f, sel) || f.snapshotNeeded
		f.snapshotNeeded = false
		if !save {
			return nil
		}
		return s.put(f, nil, true)
	}
	var set imap.UIDSet
	set.AddRange(1, imap.UID(f.last))
	bufs, err := s.c.Fetch(set, &imap.FetchOptions{UID: true, Flags: true}).Collect()
	if err != nil {
		return err
	}
	snap := backend.FolderSnapshot{Folder: f.fref(), Messages: make(map[backend.MessageRef]backend.Flags, len(bufs))}
	for _, b := range bufs {
		snap.Messages[f.ref(uint32(b.UID))] = s.syncFlags(b.Flags)
	}
	// Missing UIDs in a short response do not prove an expunge. A real
	// concurrent expunge will be confirmed by the next selection's EXISTS.
	short := uint32(len(snap.Messages)) < sel.NumMessages
	if short {
		// Still refresh flags we actually received, even if a gateway
		// repeatedly omits some other UID.
		changes := make([]backend.Change, 0, len(snap.Messages))
		for ref, flags := range snap.Messages {
			changes = append(changes, backend.FlagsChanged{
				Location: backend.Location{Folder: snap.Folder, Ref: ref}, Flags: flags,
			})
		}
		if len(changes) > 0 {
			if err := s.put(f, changes, false); err != nil {
				return err
			}
		}
	} else if err := s.put(f, []backend.Change{snap}, false); err != nil {
		return err
	}
	var on []imap.UID
	for _, b := range bufs {
		if !isDeleted(b.Flags) {
			on = append(on, b.UID)
		}
	}
	incomplete, err := s.fillGaps(ctx, f, on)
	if err != nil {
		return err
	}
	if incomplete || short {
		return s.retrySnapshot(f)
	}
	save := s.setCondStore(f, sel) || f.snapshotNeeded
	f.snapshotNeeded = false
	if !save {
		return nil
	}
	return s.put(f, nil, true)
}

// Do not advance the baseline after an omitted UID or an exhausted gap budget.
func (s *syncer) retrySnapshot(f *folder) error {
	if !s.condstore || f.snapshotNeeded {
		return nil
	}
	f.snapshotNeeded = true
	return s.put(f, nil, true)
}

// identify gives Gmail X-GM-MSGIDs to the locations local storage holds
// without one, stored before a sync fetched them (ADR 0034), folder by
// folder, before any folder syncs. A folder recreated since is left to its
// reset.
func (s *syncer) identify(ctx context.Context, folders []*folder) error {
	for _, f := range folders {
		held, err := s.held(ctx, f)
		if err != nil {
			return err
		}
		var uids []imap.UID
		for ref, id := range held {
			if v, uid := Decode(string(ref)); id == "" && v == f.validity && f.cursor != "" {
				uids = append(uids, imap.UID(uid))
			}
		}
		if len(uids) == 0 {
			continue
		}
		sel, err := s.c.Select(f.name, &imap.SelectOptions{ReadOnly: true}).Wait()
		if err != nil {
			return err
		}
		if sel.UIDValidity != f.validity {
			continue
		}
		msgs, err := s.c.Fetch(imap.UIDSetNum(uids...), &imap.FetchOptions{UID: true, Flags: true, GmailMsgID: true}).Collect()
		if err != nil {
			return err
		}
		var changes []backend.Change
		for _, m := range msgs {
			if m.GmailMsgID != 0 {
				changes = append(changes, backend.MessageAppeared{Location: backend.Location{Folder: f.fref(), Ref: f.ref(uint32(m.UID)), ServerID: gmailID(m)},
					Flags: s.syncFlags(m.Flags), Backfill: true})
			}
		}
		if len(changes) > 0 {
			if err := s.commit(backend.Page{Changes: changes}); err != nil {
				return err
			}
		}
	}
	return nil
}

// keepInAllMail reports the lost messages Gmail's All Mail still has: a
// count window may never have cached their UID there, so a complete round
// alone does not prove a message is gone.
func (s *syncer) keepInAllMail(ctx context.Context, folders []*folder) error {
	i := slices.IndexFunc(folders, func(f *folder) bool { return f.role == backend.RoleAll })
	if i < 0 || s.req.Local == nil {
		return nil
	}
	lost, err := s.req.Local.Lost(ctx)
	if err != nil || len(lost) == 0 {
		return err
	}
	all := folders[i]
	sel, err := s.c.Select(all.name, nil).Wait()
	if err != nil {
		return err
	}
	var uids []imap.UID
	ids := map[imap.UID]string{}
	for _, id := range lost {
		gid, _ := strconv.ParseUint(id, 10, 64)
		found, err := s.c.UIDSearch(&imap.SearchCriteria{GmailMsgID: []uint64{gid}}, nil).Wait()
		if err != nil {
			return err
		}
		if uid := single(found.All); uid != 0 {
			uids, ids[imap.UID(uid)] = append(uids, imap.UID(uid)), id
		}
	}
	if len(uids) == 0 {
		return nil
	}
	msgs, err := s.c.Fetch(imap.UIDSetNum(uids...), &imap.FetchOptions{UID: true, Flags: true}).Collect()
	if err != nil {
		return err
	}
	var changes []backend.Change
	for _, m := range msgs {
		if isDeleted(m.Flags) {
			continue
		}
		changes = append(changes, backend.MessageAppeared{Location: backend.Location{Folder: all.fref(),
			Ref: backend.MessageRef(Encode(sel.UIDValidity, uint32(m.UID))), ServerID: ids[m.UID]}, Flags: s.syncFlags(m.Flags), Backfill: true})
	}
	if len(changes) == 0 {
		return nil
	}
	return s.commit(backend.Page{Changes: changes})
}

// single returns the only UID of s, or 0.
func single(s imap.NumSet) uint32 {
	u, _ := s.(imap.UIDSet)
	if n, ok := u.Nums(); ok && len(n) == 1 {
		return uint32(n[0])
	}
	return 0
}

// older reports one page of each Only folder's mail that the window left out:
// the newest server UIDs up to the last UID that local storage lacks.
func (s *syncer) older(ctx context.Context) (more bool, err error) {
	for _, ref := range s.req.Only {
		f := newFolder(string(ref), "", s.req.Folders[ref])
		m, err := s.olderIn(ctx, f)
		if err != nil {
			return false, err
		}
		more = more || m
	}
	return more, nil
}

func (s *syncer) olderIn(ctx context.Context, f *folder) (bool, error) {
	sel, err := s.c.Select(f.name, &imap.SelectOptions{ReadOnly: true}).Wait()
	if err != nil {
		return false, err
	}
	if !f.synced || f.validity != sel.UIDValidity {
		return false, backend.ErrNotSynced
	}
	if f.last == 0 { // synced empty: nothing older
		return false, nil
	}
	held, err := s.held(ctx, f)
	if err != nil {
		return false, err
	}
	known := map[imap.UID]bool{}
	for ref := range held {
		_, uid := Decode(string(ref))
		known[imap.UID(uid)] = true
	}
	// Down from the newest by sequence number, a window of UIDs at a time,
	// until a page (and one more, for more) the folder lacks: no UID SEARCH
	// of the whole folder per page.
	var uids []imap.UID
	window := uint32(5 * s.req.Older)
	for hi := sel.NumMessages; hi > 0 && len(uids) <= s.req.Older; {
		lo := max(1, int64(hi)-int64(window)+1)
		var seq imap.SeqSet
		seq.AddRange(uint32(lo), hi)
		got, err := s.c.Fetch(seq, &imap.FetchOptions{UID: true, Flags: true}).Collect()
		if err != nil {
			return false, err
		}
		slices.SortFunc(got, func(x, y *imapclient.FetchMessageBuffer) int { return byUID(y, x) })
		for _, m := range got {
			if m.UID <= imap.UID(f.last) && !known[m.UID] && !isDeleted(m.Flags) {
				known[m.UID] = true // once, should an expunge shift a window
				uids = append(uids, m.UID)
			}
		}
		hi = uint32(lo) - 1
	}
	if len(uids) == 0 {
		return false, nil
	}
	msgs, _, located, err := s.fetchImport(ctx, f, imap.UIDSetNum(uids[:min(len(uids), s.req.Older)]...), true)
	if err != nil {
		return false, err
	}
	slices.SortFunc(msgs, func(x, y *imapclient.FetchMessageBuffer) int { return byUID(y, x) })
	return len(uids) > s.req.Older, s.appear(f, msgs, true, located, nil)
}
