package mailsync_test

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/backend/conn"
	"github.com/godwit-email/godwit/backend/imapbackend"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/core/mailsync"
	"github.com/godwit-email/godwit/core/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type csMsg struct {
	uid    uint32
	gmID   uint64
	msgID  string
	flags  string
	modseq uint64
}

type csFolder struct {
	attrs        string
	definedFlags string // optional FLAGS (...) response on SELECT/EXAMINE
	permFlags    string // "" defaults to standard permanent flags; "NONE" sends ()
	aclDenied    bool   // LIST-STATUS marks \NoSelect (RFC 5819 §2); plain LIST keeps selectable; SELECT returns NO
	validity     uint32
	uidnext      uint32
	modseq       uint64
	msgs         []csMsg
}

// csIMAPServer is a minimal CONDSTORE/LIST-STATUS IMAP server for end-to-end
// mailsync tests (failed flag ops and Gmail lost-message re-location).
type csIMAPServer struct {
	ln          net.Listener
	caps        string
	refuseStore bool

	mu                  sync.Mutex
	order               []string
	folders             map[string]*csFolder
	selects             []string
	listStatus          int
	stores              int
	omitBody, omitFlags uint32 // omit this UID once from the indicated FETCH
	// zohoSearch answers a MODSEQ search that matches nothing as Zoho does,
	// with two SPs: "* SEARCH  (MODSEQ n)".
	zohoSearch bool
}

func startCSIMAPServer(t *testing.T, caps string, refuseStore bool, order []string, folders map[string]*csFolder) *csIMAPServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { ln.Close() })
	s := &csIMAPServer{ln: ln, caps: caps, refuseStore: refuseStore, order: order, folders: folders}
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

func (s *csIMAPServer) resetCounts() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.selects = nil
	s.listStatus = 0
	s.stores = 0
}

func (s *csIMAPServer) serve(c net.Conn) {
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
		case "UNSELECT":
			cur = ""
			fmt.Fprintf(c, "%s OK unselected\r\n", tag)
		case "LIST":
			wantStatus := strings.Contains(strings.ToUpper(line), "RETURN (STATUS")
			s.mu.Lock()
			if wantStatus {
				s.listStatus++
			}
			for _, name := range s.order {
				mf := s.folders[name]
				attrs := mf.attrs
				if wantStatus && mf.aclDenied {
					if attrs != "" {
						attrs += " "
					}
					attrs += `\NoSelect`
				}
				fmt.Fprintf(c, "* LIST (%s) \"/\" %q\r\n", attrs, name)
				if wantStatus && !mf.aclDenied {
					fmt.Fprintf(c, "* STATUS %q (MESSAGES %d UIDNEXT %d UIDVALIDITY %d HIGHESTMODSEQ %d)\r\n",
						name, len(mf.msgs), mf.uidnext, mf.validity, mf.modseq)
				}
			}
			s.mu.Unlock()
			fmt.Fprintf(c, "%s OK LIST done\r\n", tag)
		case "STATUS":
			name := parseIMAPQuoted(line, fields[1])
			s.mu.Lock()
			if mf := s.folders[name]; mf != nil {
				fmt.Fprintf(c, "* STATUS %q (MESSAGES %d UIDNEXT %d UIDVALIDITY %d HIGHESTMODSEQ %d)\r\n",
					name, len(mf.msgs), mf.uidnext, mf.validity, mf.modseq)
			}
			s.mu.Unlock()
			fmt.Fprintf(c, "%s OK STATUS done\r\n", tag)
		case "SELECT", "EXAMINE":
			name := parseIMAPQuoted(line, fields[1])
			s.mu.Lock()
			s.selects = append(s.selects, name)
			mf := s.folders[name]
			if mf == nil || mf.aclDenied {
				s.mu.Unlock()
				fmt.Fprintf(c, "%s NO [NOPERM] access denied\r\n", tag)
				continue
			}
			cur = name
			fmt.Fprintf(c, "* %d EXISTS\r\n", len(mf.msgs))
			if mf.definedFlags != "" {
				fmt.Fprintf(c, "* FLAGS (%s)\r\n", mf.definedFlags)
			}
			fmt.Fprintf(c, "* OK [UIDVALIDITY %d] ok\r\n", mf.validity)
			fmt.Fprintf(c, "* OK [UIDNEXT %d] ok\r\n", mf.uidnext)
			pf := mf.permFlags
			if pf == "" {
				pf = `\Seen \Flagged \Answered \Draft \Deleted \*`
			} else if pf == "NONE" {
				pf = ""
			}
			fmt.Fprintf(c, "* OK [PERMANENTFLAGS (%s)] ok\r\n", pf)
			if mf.modseq > 0 && strings.Contains(s.caps, "CONDSTORE") {
				fmt.Fprintf(c, "* OK [HIGHESTMODSEQ %d] ok\r\n", mf.modseq)
			} else if strings.Contains(s.caps, "CONDSTORE") {
				fmt.Fprintf(c, "* OK [NOMODSEQ] unavailable\r\n")
			}
			s.mu.Unlock()
			fmt.Fprintf(c, "%s OK [READ-WRITE] selected\r\n", tag)
		case "UID STORE":
			s.mu.Lock()
			s.stores++
			refuse := s.refuseStore
			if !refuse {
				mf := s.folders[cur]
				if mf != nil && len(fields) >= 6 {
					uid, _ := strconv.ParseUint(fields[3], 10, 32)
					pf := mf.permFlags
					if pf == "" {
						pf = `\Seen \Flagged \Answered \Draft \Deleted \*`
					} else if pf == "NONE" {
						pf = ""
					}
					permTokens := strings.Fields(pf)
					definedTokens := strings.Fields(mf.definedFlags)
					hasToken := func(list []string, want string) bool {
						for _, tok := range list {
							if strings.EqualFold(tok, want) {
								return true
							}
						}
						return false
					}
					opSpec := strings.ToUpper(fields[4])
					if idx := strings.IndexByte(line, '('); idx >= 0 {
						if end := strings.IndexByte(line[idx+1:], ')'); end >= 0 {
							reqFlags := strings.Fields(line[idx+1 : idx+1+end])
							for i := range mf.msgs {
								if mf.msgs[i].uid != uint32(uid) {
									continue
								}
								curList := strings.Fields(mf.msgs[i].flags)
								changed := false
								for _, fl := range reqFlags {
									permanent := hasToken(permTokens, fl) ||
										(hasToken(permTokens, `\*`) && !strings.HasPrefix(fl, `\`) && !hasToken(definedTokens, fl))
									if !permanent {
										continue // ignored non-permanent flag (RFC 3501 §7.1)
									}
									if strings.HasPrefix(opSpec, "+") && !hasToken(curList, fl) {
										curList = append(curList, fl)
										changed = true
									} else if strings.HasPrefix(opSpec, "-") && hasToken(curList, fl) {
										filtered := curList[:0]
										for _, existing := range curList {
											if !strings.EqualFold(existing, fl) {
												filtered = append(filtered, existing)
											}
										}
										curList = filtered
										changed = true
									}
								}
								if changed {
									mf.msgs[i].flags = strings.Join(curList, " ")
									mf.modseq++
									mf.msgs[i].modseq = mf.modseq
								}
							}
						}
					}
				}
			}
			s.mu.Unlock()
			if refuse {
				fmt.Fprintf(c, "%s NO [CANNOT] read-only mailbox\r\n", tag)
			} else {
				fmt.Fprintf(c, "%s OK store done\r\n", tag)
			}
		case "UID SEARCH":
			upper := strings.ToUpper(line)
			var wantGM uint64
			if idx := strings.Index(upper, "X-GM-MSGID "); idx >= 0 {
				fmt.Sscanf(upper[idx+len("X-GM-MSGID "):], "%d", &wantGM)
			}
			s.mu.Lock()
			mf := s.folders[cur]
			var uidSet string
			var since time.Time
			var minModSeq uint64
			for i := 3; i+1 < len(fields); i++ {
				switch strings.ToUpper(fields[i]) {
				case "UID":
					uidSet = fields[i+1]
				case "SINCE":
					since, _ = time.Parse("2-Jan-2006", strings.Trim(fields[i+1], `"`))
				case "MODSEQ":
					minModSeq, _ = strconv.ParseUint(fields[i+1], 10, 64)
				}
			}
			var uids []string
			for _, m := range mf.msgs {
				if uidSet != "" && !matchNumSet(uidSet, m.uid, mf.msgs[len(mf.msgs)-1].uid) {
					continue
				}
				if time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC).Before(since) ||
					(strings.Contains(upper, "UNDELETED") && strings.Contains(m.flags, `\Deleted`)) {
					continue
				}
				if m.modseq < minModSeq {
					continue
				}
				if wantGM != 0 && m.gmID != wantGM {
					continue
				}
				uids = append(uids, strconv.FormatUint(uint64(m.uid), 10))
			}
			zoho := s.zohoSearch && minModSeq > 0
			s.mu.Unlock()
			if len(uids) > 0 {
				fmt.Fprintf(c, "* SEARCH %s\r\n", strings.Join(uids, " "))
			} else if zoho {
				fmt.Fprintf(c, "* SEARCH  (MODSEQ %d)\r\n", mf.modseq)
			} else {
				fmt.Fprintf(c, "* SEARCH\r\n")
			}
			fmt.Fprintf(c, "%s OK search done\r\n", tag)
		case "UID FETCH", "FETCH":
			isUID := verb == "UID FETCH"
			setSpec := fields[2]
			if isUID {
				setSpec = fields[3]
			}
			upper := strings.ToUpper(line)
			var since uint64
			if idx := strings.Index(upper, "CHANGEDSINCE "); idx >= 0 {
				fmt.Sscanf(upper[idx+len("CHANGEDSINCE "):], "%d", &since)
			}
			wantHeader := strings.Contains(upper, "BODY.PEEK[HEADER")
			wantText := strings.Contains(upper, "BODY.PEEK[1]")
			wantStruct := strings.Contains(upper, "BODYSTRUCTURE")
			wantGM := strings.Contains(upper, "X-GM-MSGID")
			s.mu.Lock()
			mf := s.folders[cur]
			for i, m := range mf.msgs {
				seq := uint32(i + 1)
				num, highest := seq, uint32(len(mf.msgs))
				if isUID {
					num, highest = m.uid, mf.msgs[len(mf.msgs)-1].uid
				}
				if !matchNumSet(setSpec, num, highest) {
					continue
				}
				if since > 0 && m.modseq <= since {
					continue
				}
				if wantStruct && m.uid == s.omitBody {
					s.omitBody = 0
					continue
				}
				if !wantStruct && m.uid == s.omitFlags && strings.Contains(upper, "FLAGS") {
					s.omitFlags = 0
					continue
				}
				var parts []string
				parts = append(parts, fmt.Sprintf("UID %d", m.uid))
				parts = append(parts, fmt.Sprintf("FLAGS (%s)", m.flags))
				if wantGM && m.gmID != 0 {
					parts = append(parts, fmt.Sprintf("X-GM-MSGID %d", m.gmID))
				}
				body := fmt.Sprintf("body of %s\r\n", m.msgID)
				hdr := fmt.Sprintf("Message-ID: <%s>\r\nFrom: Sender <s@example.test>\r\nTo: me@example.test\r\nSubject: %s\r\nDate: Mon, 02 Jan 2026 15:04:05 +0000\r\n\r\n", m.msgID, m.msgID)
				if wantStruct {
					parts = append(parts, fmt.Sprintf("RFC822.SIZE %d INTERNALDATE \"02-Jan-2026 15:04:05 +0000\" BODYSTRUCTURE (\"TEXT\" \"PLAIN\" (\"CHARSET\" \"UTF-8\") NIL NIL \"7BIT\" %d 1 NIL NIL NIL NIL)", len(hdr)+len(body), len(body)))
				}
				if wantHeader {
					parts = append(parts, fmt.Sprintf("BODY[HEADER.FIELDS (MESSAGE-ID DATE SUBJECT FROM TO CC REFERENCES IN-REPLY-TO REPLY-TO LIST-UNSUBSCRIBE LIST-UNSUBSCRIBE-POST LIST-ID AUTO-SUBMITTED PRECEDENCE AUTHENTICATION-RESULTS DKIM-SIGNATURE RECEIVED MIME-VERSION CONTENT-TYPE X-GODWIT-RULE X-SIMPLELOGIN-TYPE X-SIMPLELOGIN-ENVELOPE-TO X-SIMPLELOGIN-ORIGINAL-FROM)] {%d}\r\n%s", len(hdr), hdr))
				}
				if wantText {
					parts = append(parts, fmt.Sprintf("BODY[1]<0> {%d}\r\n%s", len(body), body))
				}
				fmt.Fprintf(c, "* %d FETCH (%s)\r\n", seq, strings.Join(parts, " "))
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

func parseIMAPQuoted(line, afterVerb string) string {
	idx := strings.Index(strings.ToUpper(line), strings.ToUpper(afterVerb)+" ")
	if idx < 0 {
		return ""
	}
	rest := strings.TrimSpace(line[idx+len(afterVerb)+1:])
	if strings.HasPrefix(rest, "\"") {
		end := strings.Index(rest[1:], "\"")
		if end >= 0 {
			return rest[1 : 1+end]
		}
	}
	if sp := strings.IndexByte(rest, ' '); sp >= 0 {
		return rest[:sp]
	}
	return rest
}

func matchNumSet(spec string, num, maxNum uint32) bool {
	for part := range strings.SplitSeq(spec, ",") {
		loStr, hiStr, isRange := strings.Cut(part, ":")
		lo := parseNum(loStr, maxNum)
		if !isRange {
			if num == lo {
				return true
			}
			continue
		}
		hi := parseNum(hiStr, maxNum)
		if lo > hi {
			lo, hi = hi, lo
		}
		if num >= lo && num <= hi {
			return true
		}
	}
	return false
}

func parseNum(s string, maxNum uint32) uint32 {
	if s == "*" {
		return maxNum
	}
	v, _ := strconv.ParseUint(s, 10, 32)
	return uint32(v)
}

func newCondStoreEnv(t *testing.T, srv *csIMAPServer, syncLimit int) *env {
	t.Helper()
	ctx := t.Context()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "mail.db"))
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })
	_, err = db.Execute(ctx, "INSERT INTO accounts(id, email, recv_host, sync_limit) VALUES (?, 'me@example.test', '127.0.0.1', ?)", acct, syncLimit)
	require.NoError(t, err)
	recv := imapbackend.New(imapbackend.Config{
		Host: "127.0.0.1", Port: srv.ln.Addr().(*net.TCPAddr).Port, Security: conn.None,
		Credentials: func(context.Context) (backend.Credentials, error) {
			return backend.Credentials{Username: "alice", Password: "secret"}, nil
		},
	})
	t.Cleanup(func() { recv.Close() })
	bus := events.New()
	evs, stop := bus.Subscribe()
	t.Cleanup(stop)
	return &env{t: t, ctx: ctx, db: db, recv: recv, bus: bus, evs: evs}
}

// Regression test for C1: when a flags op fails after MaxAttempts against a
// CONDSTORE server (whose HIGHESTMODSEQ never changed because the STORE was
// refused), the next sync must force a full snapshot and restore the server's
// flags locally, then resume skipping the unchanged folder on subsequent rounds.
func TestCondStoreFailedFlagsOpRestoresServerFlags(t *testing.T) {
	srv := startCSIMAPServer(t, "IMAP4rev1 UIDPLUS UNSELECT CONDSTORE LIST-STATUS", true, []string{"INBOX"}, map[string]*csFolder{
		"INBOX": {validity: 1, uidnext: 2, modseq: 5, msgs: []csMsg{{uid: 1, msgID: "m1@x", flags: "", modseq: 5}}},
	})
	e := newCondStoreEnv(t, srv, 2000)

	// Round 1: initial sync imports m1@x unread and caches CONDSTORE state.
	e.sync()
	assert.Equal(t, "", e.flags("m1@x"))

	// Round 2: unchanged folder is skipped via LIST-STATUS.
	srv.resetCounts()
	e.sync()
	assert.Empty(t, srv.selects)
	assert.Equal(t, 1, srv.listStatus)

	// User marks m1@x read locally; server refuses UID STORE until MaxAttempts.
	opID := e.queueFlags("m1@x", `\Seen`, `\Seen`)
	assert.Equal(t, `\Seen`, e.flags("m1@x"))
	for i := range mailsync.MaxAttempts {
		err := e.push()
		if i < mailsync.MaxAttempts-1 {
			require.NoError(t, err)
		} else {
			require.Error(t, err)
		}
	}
	state, refusals, _ := e.op(opID)
	assert.Equal(t, "failed", state)
	assert.EqualValues(t, mailsync.MaxAttempts, refusals)
	assert.EqualValues(t, 1, store.Int(e.rows("SELECT snapshot_needed FROM folders WHERE id = ?", e.folder("INBOX"))[0][0]))

	// Round 3: server STATUS never changed, yet snapshot_needed forces a full
	// snapshot that restores the server's unread flag and clears snapshot_needed.
	srv.resetCounts()
	e.sync()
	assert.Equal(t, []string{"INBOX"}, srv.selects)
	assert.Equal(t, "", e.flags("m1@x"))
	assert.EqualValues(t, 0, store.Int(e.rows("SELECT snapshot_needed FROM folders WHERE id = ?", e.folder("INBOX"))[0][0]))

	// Round 4: LIST-STATUS skips INBOX again.
	srv.resetCounts()
	e.sync()
	assert.Empty(t, srv.selects)
	assert.Equal(t, 1, srv.listStatus)
}

// Regression test for C2: when a Gmail message outside All Mail's sync window
// is read and archived on the server, keepInAllMail re-locates it without
// applying flags; the next sync must snapshot All Mail even when All Mail's
// CONDSTORE STATUS is unchanged so the updated flags reach local storage.
func TestCondStoreGmailLostMessageRefreshesFlags(t *testing.T) {
	srv := startCSIMAPServer(t, "IMAP4rev1 UIDPLUS UNSELECT CONDSTORE LIST-STATUS X-GM-EXT-1", false,
		[]string{"INBOX", "[Gmail]/All Mail"}, map[string]*csFolder{
			"INBOX": {
				validity: 1, uidnext: 2, modseq: 5,
				msgs: []csMsg{{uid: 1, gmID: 1001, msgID: "m1@x", flags: "", modseq: 5}},
			},
			"[Gmail]/All Mail": {
				attrs: `\All`, validity: 2, uidnext: 3, modseq: 10,
				msgs: []csMsg{
					{uid: 1, gmID: 1001, msgID: "m1@x", flags: "", modseq: 5},
					{uid: 2, gmID: 1002, msgID: "m2@x", flags: `\Seen`, modseq: 10},
				},
			},
		})
	e := newCondStoreEnv(t, srv, 1)

	// Round 1: INBOX holds m1@x (unread); All Mail's count window (1) holds only m2@x.
	e.sync()
	assert.Equal(t, "", e.flags("m1@x"))
	assert.Equal(t, `\Seen`, e.flags("m2@x"))

	// On the server, the user reads and archives m1@x: INBOX loses it, All Mail
	// marks it \Seen and advances HIGHESTMODSEQ to 11.
	srv.mu.Lock()
	srv.folders["INBOX"].msgs = nil
	srv.folders["INBOX"].modseq = 6
	srv.folders["[Gmail]/All Mail"].msgs[0].flags = `\Seen`
	srv.folders["[Gmail]/All Mail"].msgs[0].modseq = 11
	srv.folders["[Gmail]/All Mail"].modseq = 11
	srv.mu.Unlock()

	// Round 2: INBOX drops m1@x; All Mail's CHANGEDSINCE runs before m1@x is
	// located there and saves modseq=11; keepInAllMail then re-locates m1@x
	// (intentionally keeping its old flags) and sets snapshot_needed on All Mail.
	e.sync()
	assert.Equal(t, "", e.flags("m1@x"), "locate intentionally defers lost message flags to the next snapshot")
	assert.EqualValues(t, 1, store.Int(e.rows("SELECT snapshot_needed FROM folders WHERE id = ?", e.folder("[Gmail]/All Mail"))[0][0]))

	// Round 3: server STATUS is unchanged, yet snapshot_needed forces a snapshot
	// of All Mail, refreshing m1@x to \Seen and clearing snapshot_needed.
	srv.resetCounts()
	e.sync()
	assert.Equal(t, []string{"[Gmail]/All Mail"}, srv.selects)
	assert.Equal(t, `\Seen`, e.flags("m1@x"))
	assert.EqualValues(t, 0, store.Int(e.rows("SELECT snapshot_needed FROM folders WHERE id = ?", e.folder("[Gmail]/All Mail"))[0][0]))

	// Round 4: both folders are now skipped via LIST-STATUS.
	srv.resetCounts()
	e.sync()
	assert.Empty(t, srv.selects)
	assert.Equal(t, 1, srv.listStatus)
}

// Regression test for F3: when unclaimable() conflicts a pending flags op on a
// surviving stable-identity message (e.g. Gmail message still located in All
// Mail), All Mail gets snapshot_needed=1 so the next sync restores the server's
// flags even when All Mail's CONDSTORE STATUS did not change.
func TestCondStoreUnclaimableFlagsOpRestoresServerFlags(t *testing.T) {
	srv := startCSIMAPServer(t, "IMAP4rev1 UIDPLUS UNSELECT CONDSTORE LIST-STATUS X-GM-EXT-1", false,
		[]string{"INBOX", "[Gmail]/All Mail", "Work"}, map[string]*csFolder{
			"INBOX": {
				validity: 1, uidnext: 2, modseq: 5,
				msgs: []csMsg{{uid: 1, gmID: 1001, msgID: "m1@x", flags: "", modseq: 5}},
			},
			"[Gmail]/All Mail": {
				attrs: `\All`, validity: 2, uidnext: 2, modseq: 10,
				msgs: []csMsg{{uid: 1, gmID: 1001, msgID: "m1@x", flags: "", modseq: 5}},
			},
			"Work": {
				validity: 3, uidnext: 1, modseq: 1,
			},
		})
	e := newCondStoreEnv(t, srv, 2000)

	// Round 1: initial sync imports m1@x unread in INBOX and All Mail.
	e.sync()
	assert.Equal(t, "", e.flags("m1@x"))

	// Simulate an unlocated move to Work awaiting claim, plus a dependent
	// pending flags op that already updated local flags to \Seen.
	msgID := store.Int(e.rows("SELECT id FROM messages WHERE message_id = ?", "m1@x")[0][0])
	inboxID := e.folder("INBOX")
	allID := e.folder("[Gmail]/All Mail")
	workID := e.folder("Work")
	res, err := e.db.Execute(e.ctx, `INSERT INTO ops(account_id, message_id, kind, src_folder_id, dst_folder_id, state, created_at)
		VALUES (?, ?, 'move', ?, ?, 'awaiting_claim', unixepoch())`, acct, msgID, inboxID, workID)
	require.NoError(t, err)
	moveOpID := res.LastInsertID
	_, err = e.db.Execute(e.ctx, `UPDATE messages SET flags = '\Seen' WHERE id = ?`, msgID)
	require.NoError(t, err)
	_, err = e.db.Execute(e.ctx, `INSERT INTO ops(account_id, message_id, kind, payload, depends_on, state, created_at)
		VALUES (?, ?, 'flags', '{"add":["\\Seen"]}', ?, 'pending', unixepoch())`, acct, msgID, moveOpID)
	require.NoError(t, err)

	// Round 2: full sync runs; Work has no matching arrival so unclaimable()
	// conflicts both ops while keeping m1@x (still located in All Mail and
	// INBOX) and marks snapshot_needed on its server folders.
	e.sync()
	assert.Equal(t, `\Seen`, e.flags("m1@x"))
	assert.EqualValues(t, 1, store.Int(e.rows("SELECT snapshot_needed FROM folders WHERE id = ?", allID)[0][0]))

	// Round 3: server STATUS is unchanged, yet snapshot_needed forces a snapshot
	// that restores the server's unread flag and clears snapshot_needed.
	srv.resetCounts()
	e.sync()
	assert.Contains(t, srv.selects, "[Gmail]/All Mail")
	assert.Equal(t, "", e.flags("m1@x"))
	assert.EqualValues(t, 0, store.Int(e.rows("SELECT snapshot_needed FROM folders WHERE id = ?", allID)[0][0]))

	// Round 4: unchanged folders are skipped via LIST-STATUS again.
	srv.resetCounts()
	e.sync()
	assert.Empty(t, srv.selects)
	assert.Equal(t, 1, srv.listStatus)
}

func condInbox(t *testing.T, limit int, msgs ...csMsg) (*env, *csIMAPServer, *csFolder) {
	t.Helper()
	f := &csFolder{validity: 1, uidnext: 4, modseq: 5, msgs: msgs}
	srv := startCSIMAPServer(t, "IMAP4rev1 UIDPLUS UNSELECT CONDSTORE LIST-STATUS", false,
		[]string{"INBOX"}, map[string]*csFolder{"INBOX": f})
	e := newCondStoreEnv(t, srv, limit)
	e.sync()
	return e, srv, f
}

func TestCondStoreReplacementBelowCursor(t *testing.T) {
	e, srv, f := condInbox(t, 3, csMsg{uid: 1, msgID: "a@x", modseq: 4}, csMsg{uid: 3, msgID: "c@x", modseq: 5})
	// An Exchange gateway replaces UID 1 with UID 2 without advancing UIDNEXT.
	srv.mu.Lock()
	f.msgs[0] = csMsg{uid: 2, msgID: "b@x", modseq: 6}
	f.modseq = 6
	srv.mu.Unlock()
	e.sync()
	require.Empty(t, e.rows("SELECT id FROM messages WHERE message_id='a@x'"))
	e.id("b@x")
	e.id("c@x")
	srv.resetCounts()
	e.sync()
	require.Empty(t, srv.selects)
}

func TestCondStoreBackfillOmission(t *testing.T) {
	for _, limit := range []int{0, 3} {
		t.Run(fmt.Sprint(limit), func(t *testing.T) {
			e, srv, _ := condInbox(t, 1, csMsg{uid: 1, msgID: "a@x", modseq: 3},
				csMsg{uid: 2, msgID: "b@x", modseq: 4}, csMsg{uid: 3, msgID: "c@x", modseq: 5})
			require.Len(t, e.where(), 1)
			_, err := e.db.Execute(e.ctx, "UPDATE accounts SET sync_limit=?", limit)
			require.NoError(t, err)
			srv.mu.Lock()
			srv.omitBody = 2
			srv.mu.Unlock()
			e.sync()
			e.sync()
			require.Len(t, e.where(), 3)
			e.id("b@x")
		})
	}
}

func TestCondStoreSuccessfulNoopFlagsRetry(t *testing.T) {
	e, srv, f := condInbox(t, 3, csMsg{uid: 3, msgID: "a@x", modseq: 5})
	srv.mu.Lock()
	srv.refuseStore = true
	srv.mu.Unlock()
	op := e.queueFlags("a@x", `\Seen`, `\Seen`)
	require.NoError(t, e.push())
	// Another client has already applied our change and added a star.
	srv.mu.Lock()
	srv.refuseStore = false
	f.msgs[0].flags = `\Seen \Flagged`
	f.msgs[0].modseq, f.modseq = 6, 6
	srv.mu.Unlock()
	e.sync()
	require.Equal(t, `\Seen`, e.flags("a@x"))
	require.NoError(t, e.push())
	state, _, _ := e.op(op)
	require.Equal(t, "done", state)
	e.sync()
	require.Contains(t, e.flags("a@x"), `\Flagged`)
	srv.resetCounts()
	e.sync()
	require.Empty(t, srv.selects)
}

func TestCondStoreForgetNoModSeq(t *testing.T) {
	e, srv, f := condInbox(t, 3, csMsg{uid: 3, msgID: "a@x", modseq: 5})
	srv.mu.Lock()
	f.modseq, f.msgs[0].flags = 0, `\Seen`
	srv.mu.Unlock()
	e.sync()
	require.Equal(t, `\Seen`, e.flags("a@x"))
	require.Equal(t, imapbackend.Encode(1, 3), store.Str(e.rows("SELECT cursor FROM folders WHERE id=?", e.folder("INBOX"))[0][0]))
	srv.mu.Lock()
	f.modseq, f.msgs[0].flags = 5, ""
	srv.mu.Unlock()
	e.sync()
	require.Empty(t, e.flags("a@x"))
}

func TestCondStoreShortSnapshotPreservesOlderMail(t *testing.T) {
	e, srv, f := condInbox(t, 3, csMsg{uid: 1, msgID: "a@x", modseq: 4}, csMsg{uid: 3, msgID: "c@x", modseq: 5})
	id := e.id("a@x")
	_, err := e.db.Execute(e.ctx, "UPDATE accounts SET sync_limit=1")
	require.NoError(t, err)
	srv.mu.Lock()
	f.modseq, f.uidnext, srv.omitFlags = 6, 5, 1
	f.msgs[1].flags = `\Seen`
	srv.mu.Unlock()
	e.sync()
	require.Equal(t, id, e.id("a@x"))
	require.Equal(t, `\Seen`, e.flags("c@x"))
	require.EqualValues(t, 1, store.Int(e.rows("SELECT snapshot_needed FROM folders WHERE id=?", e.folder("INBOX"))[0][0]))
	e.sync()
	require.Equal(t, id, e.id("a@x"))
	require.EqualValues(t, 0, store.Int(e.rows("SELECT snapshot_needed FROM folders WHERE id=?", e.folder("INBOX"))[0][0]))
}

// Regression test for N2: when LIST-STATUS marks a previously known folder
// \NoSelect because STATUS failed on temporary ACL loss (RFC 5819 §2), confirm
// with plain LIST before emitting FolderGone so cached mail and pending ops
// stay intact as a FolderError until access returns.
func TestCondStoreListStatusTemporaryACLLossKeepsMailAndOps(t *testing.T) {
	srv := startCSIMAPServer(t, "IMAP4rev1 UIDPLUS UNSELECT CONDSTORE LIST-STATUS", false,
		[]string{"INBOX", "Shared"}, map[string]*csFolder{
			"INBOX":  {validity: 1, uidnext: 2, modseq: 5, msgs: []csMsg{{uid: 1, msgID: "in@x", modseq: 5}}},
			"Shared": {validity: 2, uidnext: 2, modseq: 5, msgs: []csMsg{{uid: 1, msgID: "sh@x", flags: "", modseq: 5}}},
		})
	e := newCondStoreEnv(t, srv, 2000)

	// Round 1: initial sync imports Shared/sh@x.
	e.sync()
	origID := e.id("sh@x")
	opID := e.queueFlags("sh@x", `\Seen`, `\Seen`)

	// Temporary ACL loss on Shared: LIST-STATUS marks it \NoSelect (no STATUS),
	// plain LIST still lists it selectable, and SELECT returns NO.
	srv.mu.Lock()
	srv.folders["Shared"].aclDenied = true
	srv.mu.Unlock()

	_, err := mailsync.Sync(e.ctx, e.db, e.recv, acct, e.bus)
	var ferr *backend.FolderError
	require.ErrorAs(t, err, &ferr)
	assert.Equal(t, backend.FolderRef("Shared"), ferr.Folder)

	// Cached message and pending op remain intact with original message ID.
	assert.Equal(t, origID, e.id("sh@x"))
	assert.EqualValues(t, origID, store.Int(e.rows("SELECT message_id FROM ops WHERE id=?", opID)[0][0]))
	state, _, _ := e.op(opID)
	assert.Equal(t, "pending", state)

	// Access returns: queued flags op pushes cleanly and message keeps its ID.
	srv.mu.Lock()
	srv.folders["Shared"].aclDenied = false
	srv.mu.Unlock()

	require.NoError(t, e.push())
	state, _, _ = e.op(opID)
	assert.Equal(t, "done", state)
	e.sync()
	assert.Equal(t, origID, e.id("sh@x"))
	assert.Equal(t, `\Seen`, e.flags("sh@x"))
}

// Regression test for N3: when a gateway omits a changed/replaced UID from a
// CHANGEDSINCE FETCH (both empty delta and partial delta), UID SEARCH MODSEQ
// detects the omission and falls back to a full snapshot instead of advancing
// the baseline past the missing message or flag update.
func TestCondStoreChangedSinceOmissionReconciles(t *testing.T) {
	t.Run("empty_delta", func(t *testing.T) {
		e, srv, f := condInbox(t, 3,
			csMsg{uid: 1, msgID: "a@x", modseq: 4},
			csMsg{uid: 3, msgID: "c@x", modseq: 5},
		)
		srv.mu.Lock()
		f.msgs[0] = csMsg{uid: 2, msgID: "b@x", modseq: 6}
		f.modseq = 6
		srv.omitFlags = 2 // omitted from CHANGEDSINCE FETCH; returned in subsequent snapshot
		srv.mu.Unlock()

		e.sync()
		require.Empty(t, e.rows("SELECT id FROM messages WHERE message_id='a@x'"))
		e.id("b@x")
		e.id("c@x")
	})

	t.Run("partial_delta", func(t *testing.T) {
		e, srv, f := condInbox(t, 3,
			csMsg{uid: 1, msgID: "a@x", modseq: 4},
			csMsg{uid: 3, msgID: "c@x", modseq: 5},
		)
		srv.mu.Lock()
		f.msgs[0] = csMsg{uid: 2, msgID: "b@x", modseq: 6}
		f.msgs[1].flags = `\Seen`
		f.msgs[1].modseq = 6
		f.modseq = 6
		srv.omitFlags = 2 // UID 3 returned in CHANGEDSINCE, UID 2 omitted
		srv.mu.Unlock()

		e.sync()
		require.Empty(t, e.rows("SELECT id FROM messages WHERE message_id='a@x'"))
		e.id("b@x")
		assert.Equal(t, `\Seen`, e.flags("c@x"))
	})

	t.Run("flags_omission", func(t *testing.T) {
		e, srv, f := condInbox(t, 3,
			csMsg{uid: 1, msgID: "a@x", modseq: 4},
			csMsg{uid: 3, msgID: "c@x", modseq: 5},
		)
		srv.mu.Lock()
		f.msgs[1].flags = `\Seen`
		f.msgs[1].modseq = 6
		f.modseq = 6
		srv.omitFlags = 3 // omitted from CHANGEDSINCE FETCH
		srv.mu.Unlock()

		e.sync()
		assert.Equal(t, `\Seen`, e.flags("c@x"))
	})
}

// Regression test for N4: when a server acknowledges UID STORE OK for a flag
// outside PERMANENTFLAGS (leaving server flags and HIGHESTMODSEQ unchanged),
// local storage must reconcile on the next sync instead of keeping the stale
// optimistic flag. Ordinary writes within PERMANENTFLAGS do not force a snapshot.
func TestCondStoreNonPermanentFlagStoreReconciles(t *testing.T) {
	f := &csFolder{
		validity:  1,
		uidnext:   2,
		modseq:    5,
		permFlags: `\Seen`,
		msgs:      []csMsg{{uid: 1, msgID: "m1@x", flags: "", modseq: 5}},
	}
	srv := startCSIMAPServer(t, "IMAP4rev1 UIDPLUS UNSELECT CONDSTORE LIST-STATUS", false,
		[]string{"INBOX"}, map[string]*csFolder{"INBOX": f})
	e := newCondStoreEnv(t, srv, 2000)

	e.sync()
	assert.Equal(t, "", e.flags("m1@x"))

	// Write a non-permanent flag (\Flagged): server responds OK while ignoring
	// it (modseq unchanged). Push marks op done and sets snapshot_needed=1.
	op1 := e.queueFlags("m1@x", `\Flagged`, `\Flagged`)
	require.NoError(t, e.push())
	state, _, _ := e.op(op1)
	assert.Equal(t, "done", state)
	assert.EqualValues(t, 1, store.Int(e.rows("SELECT snapshot_needed FROM folders WHERE id=?", e.folder("INBOX"))[0][0]))

	// Next sync forces a snapshot despite unchanged STATUS and reverts \Flagged.
	srv.resetCounts()
	e.sync()
	assert.Equal(t, []string{"INBOX"}, srv.selects)
	assert.Equal(t, "", e.flags("m1@x"))
	assert.EqualValues(t, 0, store.Int(e.rows("SELECT snapshot_needed FROM folders WHERE id=?", e.folder("INBOX"))[0][0]))

	// Subsequent unchanged round skips via LIST-STATUS again.
	srv.resetCounts()
	e.sync()
	assert.Empty(t, srv.selects)

	// Write a permanent flag (\Seen): server persists it and bumps modseq;
	// Push does NOT set snapshot_needed=1.
	op2 := e.queueFlags("m1@x", `\Seen`, `\Seen`)
	require.NoError(t, e.push())
	state, _, _ = e.op(op2)
	assert.Equal(t, "done", state)
	assert.EqualValues(t, 0, store.Int(e.rows("SELECT snapshot_needed FROM folders WHERE id=?", e.folder("INBOX"))[0][0]))
	e.sync()
	assert.Equal(t, `\Seen`, e.flags("m1@x"))

	// Wildcard (\*) covers genuinely new keywords, NOT an existing keyword
	// advertised in FLAGS (Review) while excluded from PERMANENTFLAGS (RFC 3501 §7.1).
	srv.mu.Lock()
	f.definedFlags = `Review \Seen \Flagged`
	f.permFlags = `\Seen \Flagged \*`
	srv.mu.Unlock()

	// Mixed-case existing non-permanent keyword "review" must reconcile.
	op3 := e.queueFlags("m1@x", `\Seen review`, `review`)
	require.NoError(t, e.push())
	state, _, _ = e.op(op3)
	assert.Equal(t, "done", state)
	assert.EqualValues(t, 1, store.Int(e.rows("SELECT snapshot_needed FROM folders WHERE id=?", e.folder("INBOX"))[0][0]))

	srv.resetCounts()
	e.sync()
	assert.Equal(t, []string{"INBOX"}, srv.selects)
	assert.Equal(t, `\Seen`, e.flags("m1@x"))
	assert.EqualValues(t, 0, store.Int(e.rows("SELECT snapshot_needed FROM folders WHERE id=?", e.folder("INBOX"))[0][0]))

	// Genuinely new keyword "$fresh" (absent from FLAGS) is covered by \*, so
	// Push does NOT force reconciliation.
	op4 := e.queueFlags("m1@x", `\Seen $fresh`, `$fresh`)
	require.NoError(t, e.push())
	state, _, _ = e.op(op4)
	assert.Equal(t, "done", state)
	assert.EqualValues(t, 0, store.Int(e.rows("SELECT snapshot_needed FROM folders WHERE id=?", e.folder("INBOX"))[0][0]))
}

// Zoho answers a UID SEARCH MODSEQ that matches nothing with two SPs before
// the mod-sequence ("* SEARCH  (MODSEQ n)"); the folder must still sync
// (godwit#1178).
func TestCondStoreZohoEmptyModSeqSearch(t *testing.T) {
	e, srv, f := condInbox(t, 0,
		csMsg{uid: 1, msgID: "a@x", modseq: 4},
		csMsg{uid: 3, msgID: "c@x", modseq: 5},
	)
	srv.mu.Lock()
	srv.zohoSearch = true
	f.modseq = 6
	srv.mu.Unlock()

	e.sync()
	e.id("a@x")
	e.id("c@x")
}

// A message marked \Deleted by another IMAP client without EXPUNGE keeps its
// local row and location (with \Deleted normalized in messages.flags so core
// hides it from views and counts) instead of being deleted and re-imported on
// undelete. A newly arrived \Deleted message is not imported, and removing
// \Deleted flips flags in place without changing the message ID or logging a
// duplicate message.received event.
func TestDeletedFlagKeepsLocationAndNoDuplicateArrival(t *testing.T) {
	for _, tc := range []struct {
		name string
		caps string
		cs   bool
	}{
		{"condstore", "IMAP4rev1 UIDPLUS UNSELECT CONDSTORE LIST-STATUS", true},
		{"snapshot", "IMAP4rev1 UIDPLUS UNSELECT", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &csFolder{
				validity: 1,
				uidnext:  3,
				modseq:   5,
				msgs: []csMsg{
					{uid: 1, msgID: "m1@x", flags: `\Seen`, modseq: 5},
					{uid: 2, msgID: "m2@x", flags: `\Seen`, modseq: 5},
				},
			}
			srv := startCSIMAPServer(t, tc.caps, false, []string{"INBOX"}, map[string]*csFolder{"INBOX": f})
			e := newCondStoreEnv(t, srv, 2000)
			e.sync()
			assert.Equal(t, []string{"m1@x INBOX 0000000001:0000000001 shown", "m2@x INBOX 0000000001:0000000002 shown"}, e.where())
			id2 := store.Int(e.rows("SELECT id FROM messages WHERE message_id='m2@x'")[0][0])
			arrivalsBefore := store.Int(e.rows("SELECT count(*) FROM events_log WHERE type='message.received' AND message_id=?", id2)[0][0])

			// Another client marks UID 2 \Deleted (even non-canonical casing) without EXPUNGE.
			srv.mu.Lock()
			f.msgs[1].flags = `\Seen \deleted`
			f.modseq = 6
			f.msgs[1].modseq = 6
			srv.mu.Unlock()

			srv.resetCounts()
			e.sync()
			assert.Equal(t, []string{"m1@x INBOX 0000000001:0000000001 shown", "m2@x INBOX 0000000001:0000000002 shown"}, e.where())
			assert.Contains(t, store.Str(e.rows("SELECT flags FROM messages WHERE id=?", id2)[0][0]), `\Deleted`)
			assert.EqualValues(t, 0, store.Int(e.rows("SELECT snapshot_needed FROM folders WHERE id=?", e.folder("INBOX"))[0][0]))

			if tc.cs {
				// Next unchanged round skips INBOX even with the unexpunged \Deleted message still on server.
				srv.resetCounts()
				e.sync()
				assert.Empty(t, srv.selects)
			}

			// A brand-new message arriving already marked \Deleted is not imported.
			srv.mu.Lock()
			f.uidnext = 4
			f.modseq = 7
			f.msgs = append(f.msgs, csMsg{uid: 3, msgID: "m3@x", flags: `\Seen \Deleted`, modseq: 7})
			srv.mu.Unlock()
			e.sync()
			assert.Empty(t, e.rows("SELECT id FROM messages WHERE message_id='m3@x'"))

			// Removing \Deleted (undelete) flips flags in place: same local ID, no duplicate arrival.
			srv.mu.Lock()
			f.msgs[1].flags = `\Seen`
			f.modseq = 8
			f.msgs[1].modseq = 8
			srv.mu.Unlock()

			e.sync()
			assert.Equal(t, id2, store.Int(e.rows("SELECT id FROM messages WHERE message_id='m2@x'")[0][0]))
			assert.NotContains(t, store.Str(e.rows("SELECT flags FROM messages WHERE id=?", id2)[0][0]), `\Deleted`)
			assert.Equal(t, arrivalsBefore, store.Int(e.rows("SELECT count(*) FROM events_log WHERE type='message.received' AND message_id=?", id2)[0][0]))
		})
	}
}
