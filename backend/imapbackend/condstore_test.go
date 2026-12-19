package imapbackend

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"

	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/backend/conn"
)

func TestFolderCursorEncodeDecode(t *testing.T) {
	legacy := folderCursor{validity: 7, last: 42}
	if got := encodeFolderCursor(legacy); got != "0000000007:0000000042" {
		t.Fatalf("legacy encode = %q", got)
	}
	if got := decodeFolderCursor("0000000007:0000000042"); got != legacy {
		t.Fatalf("legacy decode = %+v, want %+v", got, legacy)
	}

	full := folderCursor{validity: 7, last: 42, modseq: 999, uidnext: 43, count: 12}
	enc := encodeFolderCursor(full)
	if enc != "0000000007:0000000042:999:43:12" {
		t.Fatalf("full encode = %q", enc)
	}
	if got := decodeFolderCursor(enc); got != full {
		t.Fatalf("full decode = %+v, want %+v", got, full)
	}
	if got := decodeFolderCursor("0000000007:0000000042:bad:43:12"); got != legacy {
		t.Fatalf("corrupt modseq fallback = %+v, want %+v", got, legacy)
	}
	if got := decodeFolderCursor(""); got != (folderCursor{}) {
		t.Fatalf("empty decode = %+v", got)
	}
}

type mockMsg struct {
	uid    uint32
	flags  string
	modseq uint64
}

type mockFolder struct {
	validity uint32
	uidnext  uint32
	modseq   uint64
	msgs     []mockMsg
}

type condstoreServer struct {
	t                *testing.T
	ln               net.Listener
	caps             string
	mu               sync.Mutex
	folders          map[string]*mockFolder
	order            []string
	selects          []string
	statuses         []string
	searches         int
	fetches          []string
	listStatus       int
	plainLists       int
	rejectListStatus bool
	omitStatus       string
	attrs            map[string]string // a folder's SPECIAL-USE attribute, as LIST shows it
	skip             map[uint32]int
	skipBody         map[uint32]int
	onSearch         func()
}

func startCondStoreServer(t *testing.T, caps string, order []string, folders map[string]*mockFolder) *condstoreServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	s := &condstoreServer{t: t, ln: ln, caps: caps, folders: folders, order: order}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serve(c)
		}
	}()
	return s
}

func (s *condstoreServer) resetCounts() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.selects = nil
	s.statuses = nil
	s.searches = 0
	s.fetches = nil
	s.listStatus = 0
	s.plainLists = 0
}

func (s *condstoreServer) serve(c net.Conn) {
	defer c.Close()
	fmt.Fprintf(c, "* OK [CAPABILITY %s] ready\r\n", s.caps)
	r := bufio.NewReader(c)
	var cur string
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		fields := strings.Fields(line)
		if len(fields) < 2 {
			return
		}
		tag, verb := fields[0], strings.ToUpper(fields[1])
		if verb == "UID" && len(fields) >= 3 {
			verb = "UID " + strings.ToUpper(fields[2])
		}
		switch verb {
		case "LOGIN":
			fmt.Fprintf(c, "%s OK [CAPABILITY %s] logged in\r\n", tag, s.caps)
		case "LIST":
			// Like Gmail, an extended LIST shows SPECIAL-USE attributes only
			// when its RETURN options ask for them (RFC 6154 §2 allows it).
			ret := ""
			if i := strings.Index(strings.ToUpper(line), " RETURN ("); i >= 0 {
				ret = strings.ToUpper(line[i:])
			}
			wantStatus := strings.Contains(ret, "STATUS")
			specialUse := ret == "" || strings.Contains(ret, "SPECIAL-USE")
			s.mu.Lock()
			if wantStatus {
				s.listStatus++
				if s.rejectListStatus {
					s.mu.Unlock()
					fmt.Fprintf(c, "%s BAD unsupported RETURN\r\n", tag)
					continue
				}
			} else {
				s.plainLists++
			}
			for _, name := range s.order {
				mf := s.folders[name]
				attrs := ""
				if specialUse {
					attrs = s.attrs[name]
				}
				fmt.Fprintf(c, "* LIST (%s) \"/\" %q\r\n", attrs, name)
				if wantStatus && name != s.omitStatus {
					fmt.Fprintf(c, "* STATUS %q (MESSAGES %d UIDNEXT %d UIDVALIDITY %d HIGHESTMODSEQ %d)\r\n",
						name, len(mf.msgs), mf.uidnext, mf.validity, mf.modseq)
				}
			}
			s.mu.Unlock()
			fmt.Fprintf(c, "%s OK LIST done\r\n", tag)
		case "STATUS":
			name := strings.Trim(fields[2], "\"")
			s.mu.Lock()
			s.statuses = append(s.statuses, name)
			mf := s.folders[name]
			if mf != nil {
				fmt.Fprintf(c, "* STATUS %q (MESSAGES %d UIDNEXT %d UIDVALIDITY %d HIGHESTMODSEQ %d)\r\n",
					name, len(mf.msgs), mf.uidnext, mf.validity, mf.modseq)
			}
			s.mu.Unlock()
			fmt.Fprintf(c, "%s OK STATUS done\r\n", tag)
		case "SELECT", "EXAMINE":
			name := strings.Trim(fields[2], "\"")
			cur = name
			s.mu.Lock()
			s.selects = append(s.selects, name)
			mf := s.folders[name]
			fmt.Fprintf(c, "* %d EXISTS\r\n", len(mf.msgs))
			fmt.Fprintf(c, "* OK [UIDVALIDITY %d] ok\r\n", mf.validity)
			fmt.Fprintf(c, "* OK [UIDNEXT %d] ok\r\n", mf.uidnext)
			if mf.modseq > 0 && strings.Contains(s.caps, "CONDSTORE") {
				fmt.Fprintf(c, "* OK [HIGHESTMODSEQ %d] ok\r\n", mf.modseq)
			}
			s.mu.Unlock()
			fmt.Fprintf(c, "%s OK [READ-ONLY] selected\r\n", tag)
		case "UID SEARCH":
			s.mu.Lock()
			s.searches++
			if s.onSearch != nil {
				s.onSearch()
			}
			mf := s.folders[cur]
			var highest uint32
			for _, m := range mf.msgs {
				highest = max(highest, m.uid)
			}
			match := searchFilter(fields[3:], highest)
			var uids []string
			for _, m := range mf.msgs {
				if match(m.uid, time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC), m.flags, m.modseq) {
					uids = append(uids, fmt.Sprintf("%d", m.uid))
				}
			}
			s.mu.Unlock()
			if len(uids) > 0 {
				fmt.Fprintf(c, "* SEARCH %s\r\n", strings.Join(uids, " "))
			} else {
				fmt.Fprintf(c, "* SEARCH\r\n")
			}
			fmt.Fprintf(c, "%s OK search done\r\n", tag)
		case "UID FETCH", "FETCH":
			s.mu.Lock()
			s.fetches = append(s.fetches, cur+":"+line)
			mf := s.folders[cur]
			upper := strings.ToUpper(line)
			var since uint64
			if idx := strings.Index(upper, "CHANGEDSINCE "); idx >= 0 {
				fmt.Sscanf(upper[idx+len("CHANGEDSINCE "):], "%d", &since)
			}
			isUID := verb == "UID FETCH"
			var highest uint32
			for _, m := range mf.msgs {
				highest = max(highest, m.uid)
			}
			var in func(uint32) bool
			if isUID && len(fields) >= 4 {
				in = parseUIDs(fields[3], highest)
			} else if !isUID && len(fields) >= 3 {
				in = parseUIDs(fields[2], uint32(len(mf.msgs)))
			}
			isFlagsOnly := !strings.Contains(upper, "BODYSTRUCTURE") && !strings.Contains(upper, "BODY.PEEK")
			for i, m := range mf.msgs {
				num := uint32(i + 1)
				if isUID {
					num = m.uid
				}
				if in != nil && !in(num) {
					continue
				}
				if since > 0 && m.modseq <= since {
					continue
				}
				if s.skip[m.uid] > 0 {
					s.skip[m.uid]--
					continue
				}
				if !isFlagsOnly && s.skipBody[m.uid] > 0 {
					s.skipBody[m.uid]--
					continue
				}
				if isFlagsOnly {
					fmt.Fprintf(c, "* %d FETCH (UID %d FLAGS (%s))\r\n", i+1, m.uid, m.flags)
				} else {
					hdr := fmt.Sprintf("Message-ID: <m%d@x>\r\nSubject: s%d\r\n\r\n", m.uid, m.uid)
					fmt.Fprintf(c, "* %d FETCH (UID %d FLAGS (%s) RFC822.SIZE %d INTERNALDATE \"02-Jan-2026 15:04:05 +0000\" BODYSTRUCTURE (\"TEXT\" \"PLAIN\" (\"CHARSET\" \"UTF-8\") NIL NIL \"7BIT\" 4 1 NIL NIL NIL NIL) BODY[HEADER.FIELDS (MESSAGE-ID)] {%d}\r\n%s)\r\n",
						i+1, m.uid, m.flags, len(hdr), len(hdr), hdr)
				}
			}
			s.mu.Unlock()
			fmt.Fprintf(c, "%s OK fetch done\r\n", tag)
		case "LOGOUT":
			fmt.Fprintf(c, "* BYE bye\r\n%s OK logout\r\n", tag)
			return
		default:
			fmt.Fprintf(c, "%s OK done\r\n", tag)
		}
	}
}

type fakeLocal struct {
	held map[backend.FolderRef]map[backend.MessageRef]string
}

func (l *fakeLocal) KnownIDs(context.Context, []string) (map[string]bool, error) {
	return map[string]bool{}, nil
}
func (l *fakeLocal) HeldRefs(_ context.Context, f backend.FolderRef, refs []backend.MessageRef) (map[backend.MessageRef]bool, error) {
	out := map[backend.MessageRef]bool{}
	for _, r := range refs {
		if _, ok := l.held[f][r]; ok {
			out[r] = true
		}
	}
	return out, nil
}
func (l *fakeLocal) Held(_ context.Context, f backend.FolderRef) (map[backend.MessageRef]string, error) {
	if m := l.held[f]; m != nil {
		return m, nil
	}
	return map[backend.MessageRef]string{}, nil
}
func (l *fakeLocal) Lost(context.Context) ([]string, error) { return nil, nil }

func TestCondStoreListStatusSync(t *testing.T) {
	srv := startCondStoreServer(t, "IMAP4rev1 UIDPLUS UNSELECT CONDSTORE LIST-STATUS", []string{"INBOX", "Archive"}, map[string]*mockFolder{
		"INBOX":   {validity: 1, uidnext: 2, modseq: 5, msgs: []mockMsg{{uid: 1, flags: `\Seen`, modseq: 5}}},
		"Archive": {validity: 2, uidnext: 3, modseq: 10, msgs: []mockMsg{{uid: 1, flags: "", modseq: 9}, {uid: 2, flags: "", modseq: 10}}},
	})
	recv := New(Config{
		Host: "127.0.0.1", Port: srv.ln.Addr().(*net.TCPAddr).Port, Security: conn.None,
		Credentials: func(context.Context) (backend.Credentials, error) {
			return backend.Credentials{Username: "alice", Password: "secret"}, nil
		},
	})
	defer recv.Close()

	states := map[backend.FolderRef]backend.FolderState{}
	loc := &fakeLocal{held: map[backend.FolderRef]map[backend.MessageRef]string{}}
	runSync := func(window backend.Window) []backend.Change {
		t.Helper()
		var changes []backend.Change
		_, err := recv.Sync(context.Background(), backend.SyncRequest{
			Folders:      states,
			Window:       window,
			HeaderFields: []string{"MESSAGE-ID"},
			Local:        loc,
		}, func(p backend.Page) error {
			changes = append(changes, p.Changes...)
			for _, ch := range p.Changes {
				if ma, ok := ch.(backend.MessageAppeared); ok {
					if loc.held[ma.Folder] == nil {
						loc.held[ma.Folder] = map[backend.MessageRef]string{}
					}
					loc.held[ma.Folder][ma.Ref] = ""
				}
			}
			for ref, st := range p.Folders {
				states[ref] = st
			}
			return nil
		})
		if err != nil {
			t.Fatalf("Sync: %v", err)
		}
		return changes
	}

	win := backend.Window{Newest: 2000}

	// Round 1: initial sync populates cursors with CONDSTORE state.
	runSync(win)
	if c := decodeFolderCursor(string(states["Archive"].Cursor)); c.modseq != 10 || c.uidnext != 3 || c.count != 2 {
		t.Fatalf("round 1 Archive cursor = %+v", c)
	}

	// Round 2: nothing changed -> LIST-STATUS skips both folders with zero SELECT/SEARCH/FETCH.
	srv.resetCounts()
	runSync(win)
	if srv.listStatus != 1 || len(srv.selects) != 0 || srv.searches != 0 || len(srv.fetches) != 0 {
		t.Fatalf("round 2 expected skip: listStatus=%d selects=%v searches=%d fetches=%v", srv.listStatus, srv.selects, srv.searches, srv.fetches)
	}

	// Round 3: flag-only change on Archive UID 2 -> INBOX skipped, Archive uses CHANGEDSINCE (FlagsChanged, no snapshot).
	srv.mu.Lock()
	srv.folders["Archive"].msgs[1].flags = `\Seen \Flagged`
	srv.folders["Archive"].msgs[1].modseq = 11
	srv.folders["Archive"].modseq = 11
	srv.mu.Unlock()
	srv.resetCounts()
	changes := runSync(win)
	if len(srv.selects) != 1 || srv.selects[0] != "Archive" {
		t.Fatalf("round 3 selects = %v, want [Archive]", srv.selects)
	}
	if srv.searches != 1 {
		t.Fatalf("round 3 searches = %d, want 1 (UID SEARCH MODSEQ validation only)", srv.searches)
	}
	var gotFlags []backend.FlagsChanged
	for _, ch := range changes {
		if _, ok := ch.(backend.FolderSnapshot); ok {
			t.Fatalf("round 3 emitted FolderSnapshot instead of FlagsChanged")
		}
		if fc, ok := ch.(backend.FlagsChanged); ok {
			gotFlags = append(gotFlags, fc)
		}
	}
	if len(gotFlags) != 1 || gotFlags[0].Ref != backend.MessageRef(Encode(2, 2)) || !gotFlags[0].Flags.Flagged {
		t.Fatalf("round 3 FlagsChanged = %+v", gotFlags)
	}
	if c := decodeFolderCursor(string(states["Archive"].Cursor)); c.modseq != 11 {
		t.Fatalf("round 3 Archive modseq = %d, want 11", c.modseq)
	}

	// Round 4: message expunged from Archive -> NumMessages drops, falls back to FolderSnapshot.
	srv.mu.Lock()
	srv.folders["Archive"].msgs = srv.folders["Archive"].msgs[:1]
	srv.folders["Archive"].modseq = 12
	srv.mu.Unlock()
	srv.resetCounts()
	changes = runSync(win)
	var sawSnap bool
	for _, ch := range changes {
		if snap, ok := ch.(backend.FolderSnapshot); ok && snap.Folder == "Archive" && len(snap.Messages) == 1 {
			sawSnap = true
		}
	}
	if !sawSnap {
		t.Fatalf("round 4 did not emit FolderSnapshot for expunge: %+v", changes)
	}

	// Round 5: widening the sync window does NOT skip even when STATUS is unchanged.
	srv.resetCounts()
	runSync(backend.Window{Since: time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)})
	if len(srv.selects) != 2 {
		t.Fatalf("round 5 window growth selects = %v, want both folders", srv.selects)
	}

	// Round 6: SnapshotNeeded forces a full snapshot even when STATUS is unchanged,
	// and clears SnapshotNeeded upon completion.
	st := states["INBOX"]
	st.SnapshotNeeded = true
	states["INBOX"] = st
	srv.resetCounts()
	changes = runSync(backend.Window{Since: time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)})
	if len(srv.selects) != 1 || srv.selects[0] != "INBOX" {
		t.Fatalf("round 6 SnapshotNeeded selects = %v, want [INBOX]", srv.selects)
	}
	sawSnap = false
	for _, ch := range changes {
		if snap, ok := ch.(backend.FolderSnapshot); ok && snap.Folder == "INBOX" {
			sawSnap = true
		}
	}
	if !sawSnap {
		t.Fatalf("round 6 SnapshotNeeded did not emit FolderSnapshot: %+v", changes)
	}
	if states["INBOX"].SnapshotNeeded {
		t.Fatalf("round 6 did not clear SnapshotNeeded")
	}

	// Round 7: now that SnapshotNeeded is cleared, LIST-STATUS skips both folders again.
	srv.resetCounts()
	runSync(backend.Window{Since: time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)})
	if len(srv.selects) != 0 || srv.searches != 0 || len(srv.fetches) != 0 {
		t.Fatalf("round 7 expected skip: selects=%v searches=%d fetches=%v", srv.selects, srv.searches, srv.fetches)
	}

	// Missing STATUS for just one LIST item must not skip that folder.
	srv.mu.Lock()
	srv.omitStatus = "Archive"
	srv.mu.Unlock()
	srv.resetCounts()
	runSync(win)
	if len(srv.selects) != 1 || srv.selects[0] != "Archive" || len(srv.statuses) != 0 {
		t.Fatalf("missing LIST status: selects=%v statuses=%v", srv.selects, srv.statuses)
	}

	// A tagged rejection retries plain LIST once (even when a previously known
	// folder is gone, N5), then uses standalone STATUS for the remaining ones.
	srv.mu.Lock()
	srv.rejectListStatus = true
	srv.order = []string{"INBOX"} // Archive deleted on server
	srv.mu.Unlock()
	srv.resetCounts()
	changes = runSync(win)
	if srv.listStatus != 1 || srv.plainLists != 1 || strings.Join(srv.statuses, ",") != "INBOX" || len(srv.selects) != 0 {
		t.Fatalf("rejected LIST-STATUS: listStatus=%d plainLists=%d statuses=%v selects=%v", srv.listStatus, srv.plainLists, srv.statuses, srv.selects)
	}
	var sawGone bool
	for _, ch := range changes {
		if fg, ok := ch.(backend.FolderGone); ok && fg.Ref == "Archive" {
			sawGone = true
		}
	}
	if !sawGone {
		t.Fatalf("expected FolderGone for Archive after plain LIST fallback: %+v", changes)
	}
}

// A full round's LIST-STATUS asks for SPECIAL-USE attributes: Gmail leaves
// them out of an extended LIST otherwise, and its [Gmail]/Bin, whose name
// says nothing, lost the trash role, so deleting its mail failed.
func TestCondStoreListStatusKeepsSpecialUse(t *testing.T) {
	srv := startCondStoreServer(t, "IMAP4rev1 UIDPLUS UNSELECT CONDSTORE LIST-STATUS SPECIAL-USE", []string{"INBOX", "[Gmail]/Bin", "[Gmail]/Starred"}, map[string]*mockFolder{
		"INBOX":           {validity: 1, uidnext: 2, modseq: 5, msgs: []mockMsg{{uid: 1, modseq: 5}}},
		"[Gmail]/Bin":     {validity: 2, uidnext: 2, modseq: 5, msgs: []mockMsg{{uid: 1, modseq: 5}}},
		"[Gmail]/Starred": {validity: 3, uidnext: 2, modseq: 5, msgs: []mockMsg{{uid: 1, modseq: 5}}},
	})
	srv.attrs = map[string]string{"[Gmail]/Bin": `\Trash`, "[Gmail]/Starred": `\Flagged`}
	recv := New(Config{
		Host: "127.0.0.1", Port: srv.ln.Addr().(*net.TCPAddr).Port, Security: conn.None,
		Credentials: func(context.Context) (backend.Credentials, error) {
			return backend.Credentials{Username: "alice", Password: "secret"}, nil
		},
	})
	defer recv.Close()

	roles := map[backend.FolderRef]backend.Role{}
	_, err := recv.Sync(context.Background(), backend.SyncRequest{
		Folders:      map[backend.FolderRef]backend.FolderState{},
		Window:       backend.Window{Newest: 2000},
		HeaderFields: []string{"MESSAGE-ID"},
		Local:        &fakeLocal{held: map[backend.FolderRef]map[backend.MessageRef]string{}},
	}, func(p backend.Page) error {
		for _, ch := range p.Changes {
			if fu, ok := ch.(backend.FolderUpdated); ok {
				roles[fu.Ref] = fu.Role
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if srv.listStatus != 1 || srv.plainLists != 0 {
		t.Fatalf("want the roles from LIST-STATUS alone: listStatus=%d plainLists=%d", srv.listStatus, srv.plainLists)
	}
	if roles["[Gmail]/Bin"] != backend.RoleTrash || roles["[Gmail]/Starred"] != backend.RoleFlagged {
		t.Fatalf("roles = %v, want [Gmail]/Bin trash and [Gmail]/Starred flagged", roles)
	}
}
func TestCondStoreWithoutListStatusUsesStatus(t *testing.T) {
	srv := startCondStoreServer(t, "IMAP4rev1 UIDPLUS CONDSTORE", []string{"INBOX", "Archive"}, map[string]*mockFolder{
		"INBOX":   {validity: 1, uidnext: 2, modseq: 5, msgs: []mockMsg{{uid: 1, flags: "", modseq: 5}}},
		"Archive": {validity: 2, uidnext: 2, modseq: 7, msgs: []mockMsg{{uid: 1, flags: "", modseq: 7}}},
	})
	recv := New(Config{
		Host: "127.0.0.1", Port: srv.ln.Addr().(*net.TCPAddr).Port, Security: conn.None,
		Credentials: func(context.Context) (backend.Credentials, error) {
			return backend.Credentials{Username: "alice", Password: "secret"}, nil
		},
	})
	defer recv.Close()

	states := map[backend.FolderRef]backend.FolderState{}
	loc := &fakeLocal{held: map[backend.FolderRef]map[backend.MessageRef]string{}}
	syncOnce := func() {
		_, err := recv.Sync(context.Background(), backend.SyncRequest{
			Folders: states, Window: backend.Window{Newest: 2000}, HeaderFields: []string{"MESSAGE-ID"}, Local: loc,
		}, func(p backend.Page) error {
			for _, ch := range p.Changes {
				if ma, ok := ch.(backend.MessageAppeared); ok {
					if loc.held[ma.Folder] == nil {
						loc.held[ma.Folder] = map[backend.MessageRef]string{}
					}
					loc.held[ma.Folder][ma.Ref] = ""
				}
			}
			for ref, st := range p.Folders {
				states[ref] = st
			}
			return nil
		})
		if err != nil {
			t.Fatalf("Sync: %v", err)
		}
	}

	// Round 1 selects INBOX then Archive, leaving Archive selected (server lacks UNSELECT).
	syncOnce()
	srv.resetCounts()
	// Round 2 skips unselected INBOX via STATUS, and does not issue STATUS on
	// already-selected Archive (falls through to SELECT with 0 SEARCH/FETCH).
	syncOnce()
	if len(srv.statuses) != 1 || srv.statuses[0] != "INBOX" {
		t.Fatalf("expected STATUS only on unselected INBOX: statuses=%v", srv.statuses)
	}
	if len(srv.selects) != 1 || srv.selects[0] != "Archive" || srv.searches != 0 || len(srv.fetches) != 0 {
		t.Fatalf("expected Archive SELECT without SEARCH/FETCH: selects=%v searches=%d fetches=%v", srv.selects, srv.searches, srv.fetches)
	}
}

func TestPlainServerStillRunsUIDSearch(t *testing.T) {
	srv := startCondStoreServer(t, "IMAP4rev1 UIDPLUS", []string{"INBOX"}, map[string]*mockFolder{
		"INBOX": {validity: 1, uidnext: 2, modseq: 0, msgs: []mockMsg{{uid: 1, flags: ""}}},
	})
	recv := New(Config{
		Host: "127.0.0.1", Port: srv.ln.Addr().(*net.TCPAddr).Port, Security: conn.None,
		Credentials: func(context.Context) (backend.Credentials, error) {
			return backend.Credentials{Username: "alice", Password: "secret"}, nil
		},
	})
	defer recv.Close()

	states := map[backend.FolderRef]backend.FolderState{}
	loc := &fakeLocal{held: map[backend.FolderRef]map[backend.MessageRef]string{}}
	syncOnce := func() {
		_, err := recv.Sync(context.Background(), backend.SyncRequest{
			Folders: states, Window: backend.Window{Newest: 2000}, HeaderFields: []string{"MESSAGE-ID"}, Local: loc,
		}, func(p backend.Page) error {
			for _, ch := range p.Changes {
				if ma, ok := ch.(backend.MessageAppeared); ok {
					if loc.held[ma.Folder] == nil {
						loc.held[ma.Folder] = map[backend.MessageRef]string{}
					}
					loc.held[ma.Folder][ma.Ref] = ""
				}
			}
			for ref, st := range p.Folders {
				states[ref] = st
			}
			return nil
		})
		if err != nil {
			t.Fatalf("Sync: %v", err)
		}
	}

	syncOnce()
	srv.resetCounts()
	syncOnce()
	if srv.searches != 1 {
		t.Fatalf("non-CONDSTORE server should still run UID SEARCH: searches=%d, want 1", srv.searches)
	}
	if len(srv.selects) != 1 || len(srv.fetches) != 1 {
		t.Fatalf("plain server should still SELECT + snapshot: selects=%v fetches=%v", srv.selects, srv.fetches)
	}
}

func TestCondStoreRetriesOmittedUIDAndBudgetGaps(t *testing.T) {
	srv := startCondStoreServer(t, "IMAP4rev1 UIDPLUS UNSELECT CONDSTORE LIST-STATUS", []string{"INBOX"}, map[string]*mockFolder{
		"INBOX": {validity: 1, uidnext: 3, modseq: 5, msgs: []mockMsg{
			{uid: 1, flags: `\Seen`, modseq: 4},
			{uid: 2, flags: `\Seen`, modseq: 5},
		}},
	})
	srv.skip = map[uint32]int{}
	srv.skipBody = map[uint32]int{}
	recv := New(Config{
		Host: "127.0.0.1", Port: srv.ln.Addr().(*net.TCPAddr).Port, Security: conn.None,
		Credentials: func(context.Context) (backend.Credentials, error) {
			return backend.Credentials{Username: "alice", Password: "secret"}, nil
		},
	})
	defer recv.Close()

	states := map[backend.FolderRef]backend.FolderState{}
	loc := &fakeLocal{held: map[backend.FolderRef]map[backend.MessageRef]string{}}
	runSync := func(pages, pageSize int) (bool, []backend.Change) {
		t.Helper()
		var changes []backend.Change
		more, err := recv.Sync(context.Background(), backend.SyncRequest{
			Folders:      states,
			Window:       backend.Window{Newest: 2000},
			Pages:        pages,
			PageSize:     pageSize,
			HeaderFields: []string{"MESSAGE-ID"},
			Local:        loc,
		}, func(p backend.Page) error {
			changes = append(changes, p.Changes...)
			for _, ch := range p.Changes {
				if ma, ok := ch.(backend.MessageAppeared); ok {
					if loc.held[ma.Folder] == nil {
						loc.held[ma.Folder] = map[backend.MessageRef]string{}
					}
					loc.held[ma.Folder][ma.Ref] = ""
				}
			}
			for ref, st := range p.Folders {
				states[ref] = st
			}
			return nil
		})
		if err != nil {
			t.Fatalf("Sync: %v", err)
		}
		return more, changes
	}

	// Round 1: baseline sync of UIDs 1 and 2.
	runSync(0, 0)

	// Subcase A: gateway omits UID 4 from both fetchNew and Round 2's snapshot
	// FETCH (len(bufs) < sel.NumMessages), then returns it on Round 3.
	srv.mu.Lock()
	srv.folders["INBOX"].msgs = append(srv.folders["INBOX"].msgs,
		mockMsg{uid: 3, modseq: 6},
		mockMsg{uid: 4, modseq: 7},
		mockMsg{uid: 5, modseq: 8},
	)
	srv.folders["INBOX"].uidnext = 6
	srv.folders["INBOX"].modseq = 8
	srv.skip[4] = 2 // omitted from fetchNew and Round 2 snapshot
	srv.mu.Unlock()

	runSync(0, 0)
	if _, ok := loc.held["INBOX"][backend.MessageRef(Encode(1, 4))]; ok {
		t.Fatal("round 2 unexpectedly imported skipped UID 4")
	}
	if !states["INBOX"].SnapshotNeeded {
		t.Fatal("round 2 should set SnapshotNeeded when snapshot FETCH returns fewer messages than EXISTS")
	}

	// Round 3: server STATUS is unchanged, yet SnapshotNeeded forces a snapshot
	// that imports UID 4 and clears SnapshotNeeded.
	srv.resetCounts()
	runSync(0, 0)
	if _, ok := loc.held["INBOX"][backend.MessageRef(Encode(1, 4))]; !ok {
		t.Fatal("round 3 did not recover UID 4 via fillGaps")
	}
	if states["INBOX"].SnapshotNeeded {
		t.Fatal("round 3 should clear SnapshotNeeded once all messages are present")
	}

	// Subcase B: fillGaps sees UID 6 in FLAGS snapshot, but gateway omits UID 6
	// from fillGaps's body FETCH once; SnapshotNeeded must stay set so the next
	// round retries even with unchanged STATUS.
	srv.mu.Lock()
	srv.folders["INBOX"].msgs = append(srv.folders["INBOX"].msgs,
		mockMsg{uid: 6, modseq: 9},
		mockMsg{uid: 7, modseq: 10},
	)
	srv.folders["INBOX"].uidnext = 8
	srv.folders["INBOX"].modseq = 10
	srv.skipBody[6] = 2 // omitted from fetchNew and Round 4's fillGaps fetchImport
	srv.mu.Unlock()

	runSync(0, 0)
	if _, ok := loc.held["INBOX"][backend.MessageRef(Encode(1, 6))]; ok {
		t.Fatal("round 4 unexpectedly imported body-skipped UID 6")
	}
	if !states["INBOX"].SnapshotNeeded {
		t.Fatal("round 4 should set SnapshotNeeded when fillGaps fetchImport omits a UID")
	}

	runSync(0, 0)
	if _, ok := loc.held["INBOX"][backend.MessageRef(Encode(1, 6))]; !ok {
		t.Fatal("round 5 did not recover body-skipped UID 6")
	}
	if states["INBOX"].SnapshotNeeded {
		t.Fatal("round 5 should clear SnapshotNeeded after recovering UID 6")
	}

	// Subcase C: fillGaps hits page budget mid-folder -> keeps SnapshotNeeded
	// set and returns more=true; next round finishes remaining gap and clears it.
	srv.mu.Lock()
	// Insert two out-of-order UIDs below cursor 10 (UIDs 8 and 9 missing locally).
	srv.folders["INBOX"].msgs = append(srv.folders["INBOX"].msgs,
		mockMsg{uid: 8, modseq: 11},
		mockMsg{uid: 9, modseq: 12},
		mockMsg{uid: 10, modseq: 13},
	)
	srv.folders["INBOX"].uidnext = 11
	srv.folders["INBOX"].modseq = 13
	srv.skipBody[8] = 1 // skip during fetchNew so fillGaps must import 8 and 9
	srv.skipBody[9] = 1
	srv.mu.Unlock()

	more, _ := runSync(1, 1) // 1 page of 1 message per round
	if !more {
		t.Fatal("round 6 should report more=true when fillGaps exhausts page budget")
	}
	if !states["INBOX"].SnapshotNeeded {
		t.Fatal("round 6 should keep SnapshotNeeded set after fillGaps hits page budget")
	}
	if _, ok := loc.held["INBOX"][backend.MessageRef(Encode(1, 8))]; !ok {
		t.Fatal("round 6 should import first gap page (UID 8)")
	}
	if _, ok := loc.held["INBOX"][backend.MessageRef(Encode(1, 9))]; ok {
		t.Fatal("round 6 should defer second gap page (UID 9) past budget")
	}

	// Round 7: server STATUS is unchanged, yet SnapshotNeeded forces snapshot to
	// import UID 9 and clear SnapshotNeeded.
	more, _ = runSync(1, 1)
	if more {
		t.Fatal("round 7 should report more=false once all gaps are filled")
	}
	if _, ok := loc.held["INBOX"][backend.MessageRef(Encode(1, 9))]; !ok {
		t.Fatal("round 7 did not import remaining gap UID 9")
	}
	if states["INBOX"].SnapshotNeeded {
		t.Fatal("round 7 should clear SnapshotNeeded after finishing gaps")
	}

	// Round 8: unchanged folder is skipped via LIST-STATUS again.
	srv.resetCounts()
	runSync(0, 0)
	if len(srv.selects) != 0 || srv.searches != 0 || len(srv.fetches) != 0 {
		t.Fatalf("round 8 expected LIST-STATUS skip: selects=%v searches=%d fetches=%v", srv.selects, srv.searches, srv.fetches)
	}
}

func TestCondStoreUIDNextChangeForcesSnapshot(t *testing.T) {
	srv := startCondStoreServer(t, "IMAP4rev1 UIDPLUS UNSELECT CONDSTORE LIST-STATUS", []string{"INBOX"}, map[string]*mockFolder{
		"INBOX": {validity: 1, uidnext: 3, modseq: 5, msgs: []mockMsg{
			{uid: 1, flags: `\Seen`, modseq: 4},
			{uid: 2, flags: "", modseq: 5},
		}},
	})
	recv := New(Config{
		Host: "127.0.0.1", Port: srv.ln.Addr().(*net.TCPAddr).Port, Security: conn.None,
		Credentials: func(context.Context) (backend.Credentials, error) {
			return backend.Credentials{Username: "alice", Password: "secret"}, nil
		},
	})
	defer recv.Close()

	states := map[backend.FolderRef]backend.FolderState{}
	loc := &fakeLocal{held: map[backend.FolderRef]map[backend.MessageRef]string{}}
	runSync := func() []backend.Change {
		t.Helper()
		var changes []backend.Change
		_, err := recv.Sync(context.Background(), backend.SyncRequest{
			Folders:      states,
			Window:       backend.Window{Newest: 2000},
			HeaderFields: []string{"MESSAGE-ID"},
			Local:        loc,
		}, func(p backend.Page) error {
			changes = append(changes, p.Changes...)
			for _, ch := range p.Changes {
				if ma, ok := ch.(backend.MessageAppeared); ok {
					if loc.held[ma.Folder] == nil {
						loc.held[ma.Folder] = map[backend.MessageRef]string{}
					}
					loc.held[ma.Folder][ma.Ref] = ""
				}
			}
			for ref, st := range p.Folders {
				states[ref] = st
			}
			return nil
		})
		if err != nil {
			t.Fatalf("Sync: %v", err)
		}
		return changes
	}

	// Round 1: initial sync caches uidnext=3, count=2, modseq=5.
	runSync()

	// Between rounds, UID 2 is expunged and UID 3 arrives: EXISTS stays 2 while
	// UIDNEXT advances to 4. Before UID SEARCH runs, UID 3 is also expunged so
	// fetchNew returns added=0 while sel.NumMessages==prevCount==2.
	srv.mu.Lock()
	srv.folders["INBOX"].msgs = []mockMsg{
		{uid: 1, flags: `\Seen`, modseq: 4},
		{uid: 3, flags: "", modseq: 6},
	}
	srv.folders["INBOX"].uidnext = 4
	srv.folders["INBOX"].modseq = 6
	srv.onSearch = func() {
		srv.folders["INBOX"].msgs = srv.folders["INBOX"].msgs[:1] // UID 3 expunged before SEARCH
		srv.onSearch = nil
	}
	srv.mu.Unlock()

	// This response is shorter than EXAMINE's EXISTS. Require a second
	// selection to confirm the expunge before publishing a destructive diff.
	for _, ch := range runSync() {
		if _, ok := ch.(backend.FolderSnapshot); ok {
			t.Fatal("short FETCH was treated as a complete snapshot")
		}
	}
	if !states["INBOX"].SnapshotNeeded {
		t.Fatal("UIDNEXT change did not force reconciliation")
	}
	changes := runSync()
	var sawSnap bool
	for _, ch := range changes {
		if snap, ok := ch.(backend.FolderSnapshot); ok && snap.Folder == "INBOX" {
			sawSnap = true
			if _, stillThere := snap.Messages[backend.MessageRef(Encode(1, 2))]; stillThere {
				t.Fatalf("snapshot still contained expunged UID 2: %+v", snap.Messages)
			}
		}
	}
	if !sawSnap {
		t.Fatalf("expected FolderSnapshot after confirming the expunge: %+v", changes)
	}
}

func TestCondStoreInterruptedRangeBackfill(t *testing.T) {
	srv := startCondStoreServer(t, "IMAP4rev1 UNSELECT CONDSTORE LIST-STATUS", []string{"INBOX"}, map[string]*mockFolder{
		"INBOX": {validity: 1, uidnext: 4, modseq: 5, msgs: []mockMsg{{uid: 1}, {uid: 2}, {uid: 3}}},
	})
	recv := New(Config{
		Host: "127.0.0.1", Port: srv.ln.Addr().(*net.TCPAddr).Port, Security: conn.None,
		Credentials: func(context.Context) (backend.Credentials, error) {
			return backend.Credentials{Username: "alice", Password: "secret"}, nil
		},
	})
	defer recv.Close()
	// Widen a one-message window to include the first two UIDs. The server
	// omits UID 2 on the last page, then the round stops just after Filled.
	srv.skipBody = map[uint32]int{2: 1}
	held := map[backend.MessageRef]string{backend.MessageRef(Encode(1, 3)): ""}
	loc := &fakeLocal{held: map[backend.FolderRef]map[backend.MessageRef]string{"INBOX": held}}
	states := map[backend.FolderRef]backend.FolderState{
		"INBOX": {Synced: true, Cursor: backend.Cursor(encodeFolderCursor(folderCursor{validity: 1, last: 3, uidnext: 4, count: 3, modseq: 5}))},
	}
	req := backend.SyncRequest{Folders: states, Local: loc, Pages: 1, PageSize: 2, Window: backend.Window{Since: time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)}}
	interrupt := true
	commit := func(p backend.Page) error {
		for _, change := range p.Changes {
			if m, ok := change.(backend.MessageAppeared); ok {
				held[m.Ref] = ""
			}
		}
		for ref, st := range p.Folders {
			states[ref] = st
			if interrupt && !st.Filled.IsZero() {
				return context.Canceled
			}
		}
		return nil
	}
	if _, err := recv.Sync(t.Context(), req, commit); err == nil || !states["INBOX"].SnapshotNeeded || len(held) != 2 {
		t.Fatalf("interrupted backfill: state=%+v held=%v err=%v", states, held, err)
	}
	interrupt = false
	if _, err := recv.Sync(t.Context(), req, commit); err != nil || states["INBOX"].SnapshotNeeded || len(held) != 3 {
		t.Fatalf("resumed backfill: state=%+v held=%v err=%v", states, held, err)
	}
}

// Regression test for N1: a count-window folder whose oldest UID (1) is held
// and that contains an unexpunged \Deleted message (ignored by fillGaps) must
// still be skipped via LIST-STATUS instead of snapshotting on every round.
func TestCondStoreUnexpungedDeletedDoesNotLoopSnapshots(t *testing.T) {
	srv := startCondStoreServer(t, "IMAP4rev1 UIDPLUS UNSELECT CONDSTORE LIST-STATUS", []string{"INBOX"}, map[string]*mockFolder{
		"INBOX": {validity: 1, uidnext: 4, modseq: 6, msgs: []mockMsg{
			{uid: 1, flags: `\Seen`, modseq: 4},
			{uid: 2, flags: `\Deleted`, modseq: 5},
			{uid: 3, flags: "", modseq: 6},
		}},
	})
	recv := New(Config{
		Host: "127.0.0.1", Port: srv.ln.Addr().(*net.TCPAddr).Port, Security: conn.None,
		Credentials: func(context.Context) (backend.Credentials, error) {
			return backend.Credentials{Username: "alice", Password: "secret"}, nil
		},
	})
	defer recv.Close()

	// UIDs 1 and 3 are held; UID 2 is marked \Deleted on the server (unheld).
	held := map[backend.MessageRef]string{
		backend.MessageRef(Encode(1, 1)): "",
		backend.MessageRef(Encode(1, 3)): "",
	}
	loc := &fakeLocal{held: map[backend.FolderRef]map[backend.MessageRef]string{"INBOX": held}}
	states := map[backend.FolderRef]backend.FolderState{
		"INBOX": {Synced: true, Cursor: backend.Cursor(Encode(1, 3))},
	}
	syncOnce := func() {
		t.Helper()
		_, err := recv.Sync(t.Context(), backend.SyncRequest{
			Folders:      states,
			Window:       backend.Window{Newest: 2000},
			HeaderFields: []string{"MESSAGE-ID"},
			Local:        loc,
		}, func(p backend.Page) error {
			for _, ch := range p.Changes {
				if ma, ok := ch.(backend.MessageAppeared); ok {
					held[ma.Ref] = ""
				}
			}
			for ref, st := range p.Folders {
				states[ref] = st
			}
			return nil
		})
		if err != nil {
			t.Fatalf("Sync: %v", err)
		}
	}

	// Round 1: establishes CONDSTORE baseline; fillGaps ignores \Deleted UID 2.
	syncOnce()
	if len(held) != 2 {
		t.Fatalf("round 1 unexpectedly imported \\Deleted UID 2: held=%v", held)
	}
	if states["INBOX"].SnapshotNeeded {
		t.Fatal("round 1 left SnapshotNeeded set")
	}

	// Round 2: nothing changed on server -> LIST-STATUS must skip INBOX cleanly.
	srv.resetCounts()
	syncOnce()
	if len(srv.selects) != 0 || srv.searches != 0 || len(srv.fetches) != 0 {
		t.Fatalf("round 2 looped instead of skipping via LIST-STATUS: selects=%v searches=%d fetches=%v",
			srv.selects, srv.searches, srv.fetches)
	}
}

func TestFlagsPermanent(t *testing.T) {
	seen := []imap.Flag{imap.FlagSeen}
	for _, tc := range []struct {
		name string
		sel  imap.SelectData
		want bool
	}{
		{"no PERMANENTFLAGS: all permanent", imap.SelectData{}, true},
		{"read-only keeps nothing", imap.SelectData{ReadOnly: true}, false},
		{"listed", imap.SelectData{PermanentFlags: []imap.Flag{imap.FlagSeen}}, true},
		{"not listed", imap.SelectData{PermanentFlags: []imap.Flag{imap.FlagFlagged}}, false},
	} {
		if got := flagsPermanent(&tc.sel, seen); got != tc.want {
			t.Errorf("%s: flagsPermanent = %v, want %v", tc.name, got, tc.want)
		}
	}
}
