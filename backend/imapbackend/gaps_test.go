package imapbackend

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/backend/conn"
)

// gapServer is a scripted IMAP server with one INBOX whose UIDs need not
// follow arrival order, as some Exchange gateways' do. It answers UID SEARCH (UID, SINCE,
// UNDELETED) and UID FETCH of any UID set, whole messages included, and can
// leave a UID out of the next FETCHes that name it, as a gateway can while it
// fetches a message again from its backend.
type gapServer struct {
	mu       sync.Mutex
	msgs     map[uint32]gapMsg
	skip     map[uint32]int // FETCHes that still leave the UID out
	commands []string
}

type gapMsg struct {
	date  time.Time
	flags string
}

func (s *gapServer) uids() []uint32 {
	out := make([]uint32, 0, len(s.msgs))
	for u := range s.msgs {
		out = append(out, u)
	}
	slices.Sort(out)
	return out
}

// parseUIDs reads an IMAP UID set; * is the highest UID.
func parseUIDs(set string, highest uint32) func(uint32) bool {
	type span struct{ lo, hi uint32 }
	var spans []span
	num := func(s string) uint32 {
		if s == "*" {
			return highest
		}
		n, _ := strconv.ParseUint(s, 10, 32)
		return uint32(n)
	}
	for _, part := range strings.Split(set, ",") {
		lo, hi, ok := strings.Cut(part, ":")
		if !ok {
			hi = lo
		}
		a, b := num(lo), num(hi)
		spans = append(spans, span{min(a, b), max(a, b)})
	}
	return func(u uint32) bool {
		return slices.ContainsFunc(spans, func(s span) bool { return s.lo <= u && u <= s.hi })
	}
}

func searchFilter(rest []string, highest uint32) func(uint32, time.Time, string, uint64) bool {
	in := func(uint32) bool { return true }
	var since time.Time
	var minModSeq uint64
	undeleted := false
	for i := 0; i < len(rest); i++ {
		switch strings.ToUpper(rest[i]) {
		case "UID":
			i++
			in = parseUIDs(rest[i], highest)
		case "SINCE":
			i++
			since, _ = time.Parse("2-Jan-2006", strings.Trim(rest[i], `"`))
		case "UNDELETED":
			undeleted = true
		case "MODSEQ":
			i++
			minModSeq, _ = strconv.ParseUint(rest[i], 10, 64)
		}
	}
	return func(uid uint32, date time.Time, flags string, modseq uint64) bool {
		return in(uid) && !date.Before(since) && !(undeleted && strings.Contains(flags, `\Deleted`)) && modseq >= minModSeq
	}
}

func (s *gapServer) serve(t *testing.T) int {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go s.session(c)
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

func (s *gapServer) session(c net.Conn) {
	defer c.Close()
	const caps = "IMAP4rev1 UIDPLUS"
	fmt.Fprintf(c, "* OK [CAPABILITY %s] ready\r\n", caps)
	r := bufio.NewReader(c)
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		f := strings.Fields(strings.TrimRight(line, "\r\n"))
		if len(f) < 2 {
			return
		}
		tag, verb, rest := f[0], strings.ToUpper(f[1]), f[2:]
		if verb == "UID" && len(f) >= 3 {
			verb, rest = "UID "+strings.ToUpper(f[2]), f[3:]
		}
		s.mu.Lock()
		uids := s.uids()
		highest := uint32(0)
		if len(uids) > 0 {
			highest = uids[len(uids)-1]
		}
		switch verb {
		case "LOGIN":
			fmt.Fprintf(c, "%s OK [CAPABILITY %s] logged in\r\n", tag, caps)
		case "LIST":
			s.commands = append(s.commands, "LIST")
			fmt.Fprintf(c, "* LIST () \"/\" INBOX\r\n%s OK list done\r\n", tag)
		case "SELECT", "EXAMINE":
			fmt.Fprintf(c, "* %d EXISTS\r\n* OK [UIDVALIDITY 1] ok\r\n* OK [UIDNEXT %d] ok\r\n", len(uids), highest+1)
			fmt.Fprintf(c, "%s OK [READ-ONLY] selected\r\n", tag)
		case "UID SEARCH":
			s.commands = append(s.commands, "SEARCH "+strings.Join(rest, " "))
			match := searchFilter(rest, highest)
			out := "* SEARCH"
			for _, u := range uids {
				m := s.msgs[u]
				if match(u, m.date, m.flags, 0) {
					out += " " + strconv.Itoa(int(u))
				}
			}
			fmt.Fprintf(c, "%s\r\n%s OK search done\r\n", out, tag)
		case "UID FETCH":
			items := strings.ToUpper(strings.Join(rest[1:], " "))
			s.commands = append(s.commands, "FETCH "+strings.Join(rest, " "))
			in := parseUIDs(rest[0], highest)
			for i, u := range uids {
				if !in(u) {
					continue
				}
				if s.skip[u] > 0 {
					s.skip[u]--
					continue
				}
				m := s.msgs[u]
				if !strings.Contains(items, "BODYSTRUCTURE") {
					fmt.Fprintf(c, "* %d FETCH (UID %d FLAGS (%s))\r\n", i+1, u, m.flags)
					continue
				}
				hdr := fmt.Sprintf("Message-ID: <%d@example.com>\r\nSubject: message %d\r\n\r\n", u, u)
				fmt.Fprintf(c, "* %d FETCH (UID %d FLAGS (%s) RFC822.SIZE 100 INTERNALDATE \"%s\" "+
					"BODYSTRUCTURE (\"TEXT\" \"PLAIN\" (\"CHARSET\" \"utf-8\") NIL NIL \"7BIT\" 5 1 NIL NIL NIL NIL) BODY[HEADER] {%d}\r\n%s)\r\n",
					i+1, u, m.flags, m.date.Format("02-Jan-2006 15:04:05 -0700"), len(hdr), hdr)
			}
			fmt.Fprintf(c, "%s OK fetch done\r\n", tag)
		default:
			fmt.Fprintf(c, "%s OK done\r\n", tag)
		}
		s.mu.Unlock()
	}
}

func (s *gapServer) took() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.commands
	s.commands = nil
	return out
}

// gapRun is local storage across rounds: it holds what the rounds report,
// and keeps the folder state and account cursor they commit.
type gapRun struct {
	held     []uint32 // INBOX's UIDs
	state    backend.FolderState
	account  backend.Cursor
	appeared map[uint32]backend.MessageAppeared
	stated   map[uint32]bool // appeared in a page with INBOX's state
	only     []backend.FolderRef
}

func newGapRun(held []uint32, last uint32) *gapRun {
	return &gapRun{held: held, appeared: map[uint32]backend.MessageAppeared{}, stated: map[uint32]bool{},
		state: backend.FolderState{Cursor: backend.Cursor(Encode(1, last)), Synced: true, Filled: time.Unix(0, 0)}}
}

func (g *gapRun) KnownIDs(context.Context, []string) (map[string]bool, error) {
	return map[string]bool{}, nil
}

func (g *gapRun) HeldRefs(_ context.Context, _ backend.FolderRef, refs []backend.MessageRef) (map[backend.MessageRef]bool, error) {
	out := map[backend.MessageRef]bool{}
	for _, ref := range refs {
		_, uid := Decode(string(ref))
		out[ref] = slices.Contains(g.held, uid)
	}
	return out, nil
}

func (g *gapRun) Held(context.Context, backend.FolderRef) (map[backend.MessageRef]string, error) {
	out := map[backend.MessageRef]string{}
	for _, u := range g.held {
		out[backend.MessageRef(Encode(1, u))] = ""
	}
	return out, nil
}

func (g *gapRun) HeldCount(context.Context, backend.FolderRef) (int, error) { return len(g.held), nil }

func (g *gapRun) Lost(context.Context) ([]string, error) { return nil, nil }

func (g *gapRun) round(t *testing.T, r *Receiver, w backend.Window) {
	t.Helper()
	req := backend.SyncRequest{Folders: map[backend.FolderRef]backend.FolderState{"INBOX": g.state},
		Account: g.account, Window: w, Local: g, Only: g.only}
	if _, err := r.Sync(t.Context(), req, func(p backend.Page) error {
		st, stated := p.Folders["INBOX"]
		for _, c := range p.Changes {
			switch c := c.(type) {
			case backend.MessageAppeared:
				_, uid := Decode(string(c.Ref))
				if c.Content == nil {
					t.Fatalf("UID %d appeared without content", uid)
				}
				if _, again := g.appeared[uid]; again || slices.Contains(g.held, uid) {
					t.Fatalf("UID %d reported again", uid)
				}
				g.appeared[uid] = c
				g.stated[uid] = stated
				g.held = append(g.held, uid)
			case backend.MessageGone:
				_, uid := Decode(string(c.Ref))
				g.held = slices.DeleteFunc(g.held, func(u uint32) bool { return u == uid })
			}
		}
		if stated {
			g.state = st
		}
		if p.Account != "" {
			g.account = p.Account
		}
		return nil
	}); err != nil {
		t.Fatalf("Sync: %v", err)
	}
}

func (g *gapRun) got() []uint32 {
	out := make([]uint32, 0, len(g.appeared))
	for u := range g.appeared {
		out = append(out, u)
	}
	slices.Sort(out)
	return out
}

func gapReceiver(t *testing.T, s *gapServer) *Receiver {
	r := New(Config{Host: "127.0.0.1", Port: s.serve(t), Security: conn.None,
		Credentials: func(context.Context) (backend.Credentials, error) {
			return backend.Credentials{Username: "alice", Password: "secret"}, nil
		}})
	t.Cleanup(func() { r.Close() })
	return r
}

// A message the server shows at a UID below the cursor, after the cursor
// moved past it (the server gives UIDs out of arrival order), is imported: as
// new mail when it is recent, quietly when it is old. One marked \Deleted is
// not.
func TestSyncImportsUIDsBelowCursor(t *testing.T) {
	now := time.Now()
	s := &gapServer{msgs: map[uint32]gapMsg{
		1: {date: now.Add(-72 * time.Hour), flags: `\Seen`},
		2: {date: now.Add(-48 * time.Hour)},
		5: {date: now.Add(-time.Hour)},
	}}
	r := gapReceiver(t, s)
	g := newGapRun([]uint32{1, 2, 5}, 5)
	g.round(t, r, backend.Window{})
	if len(g.appeared) != 0 {
		t.Fatalf("quiet round imported %v", g.got())
	}

	s.mu.Lock()
	s.msgs[3] = gapMsg{date: now.Add(-50 * time.Hour)}          // old mail the server listed late
	s.msgs[4] = gapMsg{date: now.Add(-time.Minute)}             // new mail at a lower UID than 5
	s.msgs[6] = gapMsg{date: now, flags: `\Seen`}               // new mail above the cursor
	s.msgs[2] = gapMsg{date: s.msgs[2].date, flags: `\Deleted`} // unchanged: held
	s.mu.Unlock()
	s.took()
	g.round(t, r, backend.Window{})
	if got := g.got(); !slices.Equal(got, []uint32{3, 4, 6}) {
		t.Fatalf("imported %v, want 3, 4 and 6", got)
	}
	if !g.appeared[3].Backfill || g.appeared[4].Backfill || g.appeared[6].Backfill {
		t.Fatalf("backfill: 3 %v, 4 %v, 6 %v; want old 3 only", g.appeared[3].Backfill, g.appeared[4].Backfill, g.appeared[6].Backfill)
	}
	if !g.stated[4] {
		t.Fatal("UID 4, new mail, came without INBOX's state: its arrival waits for the round's end")
	}
	if _, uid := Decode(string(g.state.Cursor)); uid != 6 {
		t.Fatalf("cursor at %d, want 6", uid)
	}

	s.mu.Lock()
	s.msgs[7] = gapMsg{date: now, flags: `\Deleted`} // moved out without EXPUNGE yet
	s.msgs[8] = gapMsg{date: now}
	s.mu.Unlock()
	g.state.Cursor = backend.Cursor(Encode(1, 8)) // as if 8 came above the cursor and 7 later, below it
	g.held = append(g.held, 8)
	g.round(t, r, backend.Window{})
	if _, ok := g.appeared[7]; ok {
		t.Fatal("UID 7, marked \\Deleted, was imported")
	}

	// Nothing left to fill: a round asks the server nothing more.
	s.took()
	g.round(t, r, backend.Window{})
	for _, c := range s.took() {
		if strings.Contains(c, "BODYSTRUCTURE") {
			t.Fatalf("settled round fetched messages: %q", c)
		}
	}
}

// A targeted round (an IDLE wake) skips LIST for the known INBOX and still
// fills the gaps below its cursor.
func TestTargetedSyncFillsGapsWithoutList(t *testing.T) {
	now := time.Now()
	s := &gapServer{msgs: map[uint32]gapMsg{1: {date: now.Add(-time.Hour)}, 5: {date: now.Add(-time.Hour)}}}
	r := gapReceiver(t, s)
	g := newGapRun([]uint32{1, 5}, 5)
	g.only = []backend.FolderRef{"INBOX"}
	s.mu.Lock()
	s.msgs[4] = gapMsg{date: now.Add(-time.Minute)} // new mail at a lower UID than 5
	s.mu.Unlock()
	g.round(t, r, backend.Window{})
	if got := g.got(); !slices.Equal(got, []uint32{4}) {
		t.Fatalf("imported %v, want 4", got)
	}
	if slices.Contains(s.took(), "LIST") {
		t.Fatal("targeted round listed folders")
	}
}

// A UID that the new-mail FETCH leaves out while the cursor moves past it
// (a gateway refetching it from its backend) is imported by the same round once the
// server returns it, or by a later one.
func TestSyncImportsUIDSkippedByFetch(t *testing.T) {
	now := time.Now()
	s := &gapServer{msgs: map[uint32]gapMsg{1: {date: now}, 2: {date: now}, 3: {date: now}, 4: {date: now}, 5: {date: now}},
		skip: map[uint32]int{4: 2}} // the new-mail FETCH and the snapshot leave 4 out
	r := gapReceiver(t, s)
	g := newGapRun([]uint32{1, 2}, 2)
	g.round(t, r, backend.Window{})
	if got := g.got(); !slices.Equal(got, []uint32{3, 5}) {
		t.Fatalf("first round imported %v, want 3 and 5", got)
	}
	if _, uid := Decode(string(g.state.Cursor)); uid != 5 {
		t.Fatalf("cursor at %d, want 5", uid)
	}
	g.round(t, r, backend.Window{})
	if got := g.got(); !slices.Equal(got, []uint32{3, 4, 5}) {
		t.Fatalf("after the second round: %v, want 3, 4 and 5", got)
	}
	if g.appeared[4].Backfill {
		t.Fatal("UID 4, just arrived, imported as backfill")
	}

	s.mu.Lock()
	s.skip[6] = 1 // left out of the new-mail FETCH only, below 7: the snapshot fills it
	s.msgs[6], s.msgs[7] = gapMsg{date: now}, gapMsg{date: now}
	s.mu.Unlock()
	g.round(t, r, backend.Window{})
	if got := g.got(); !slices.Equal(got, []uint32{3, 4, 5, 6, 7}) {
		t.Fatalf("UID 6, left out of the new-mail FETCH, not imported in the same round: %v", got)
	}
}

// The gaps filled stay within the window: a months window fills nothing
// older than its date, a count window nothing below the server's newest.
func TestSyncGapsKeepToWindow(t *testing.T) {
	now := time.Now()
	t.Run("months", func(t *testing.T) {
		s := &gapServer{msgs: map[uint32]gapMsg{1: {date: now.AddDate(0, -3, 0)}, 2: {date: now.AddDate(0, 0, -10)},
			3: {date: now.AddDate(0, 0, -5)}, 4: {date: now}}}
		r := gapReceiver(t, s)
		since := now.AddDate(0, -1, 0)
		g := newGapRun([]uint32{2, 4}, 4)
		g.state.Filled = since
		g.round(t, r, backend.Window{Since: since})
		if got := g.got(); !slices.Equal(got, []uint32{3}) {
			t.Fatalf("imported %v, want 3 only", got)
		}
	})
	t.Run("count", func(t *testing.T) {
		s := &gapServer{msgs: map[uint32]gapMsg{}}
		for u := uint32(1); u <= 8; u++ {
			s.msgs[u] = gapMsg{date: now}
		}
		r := gapReceiver(t, s)
		g := newGapRun([]uint32{1, 6, 8}, 8) // 1 held far below the newest 3, as Gmail's All Mail keeps old mail
		g.round(t, r, backend.Window{Newest: 3})
		if got := g.got(); !slices.Equal(got, []uint32{7}) {
			t.Fatalf("imported %v, want 7 only", got)
		}
	})
}
