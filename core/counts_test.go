package core

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/godwit-email/godwit/core/mailsync"
	"github.com/godwit-email/godwit/core/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"
)

// The folder, unread and starred counts read through messages_unseen and
// message_locations only, and the unified lists walk threads_last_date.
// These tests hold them to the numbers and pages of the queries they
// replaced, on a store with every case those queries handle: read, unread
// and starred mail, a message in several folders (Gmail) and hidden from
// some, deletes waiting or done, Trash and Junk.

// Before messages_unseen: per folder, two correlated counts over every
// location's message row.
const oldFolderCounts = `SELECT f.id,
	(SELECT count(*) FROM messages m JOIN message_locations l ON l.message_id = m.id AND l.folder_id = f.id AND l.shown
		WHERE instr(m.flags, '\Seen') = 0 AND ` + notPurgedCond + `),
	(SELECT count(*) FROM messages m JOIN message_locations l ON l.message_id = m.id AND l.folder_id = f.id AND l.shown WHERE ` + notPurgedCond + `)
	FROM folders f WHERE f.account_id = ? ORDER BY f.id`

const oldStarredCounts = `SELECT account_id, count(*) FROM messages m
	WHERE instr(flags, '\Flagged') > 0 AND instr(flags, '\Seen') = 0 AND ` + notPurgedCond + ` GROUP BY account_id`

// countsStore is a service holding a random mailbox of three accounts,
// 1 Gmail-like (a message in up to three folders).
func countsStore(t *testing.T, seed uint64) *Service {
	t.Helper()
	keyring.MockInit()
	s, err := New(t.Context(), Options{DataDir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { s.Close() })
	r := rand.New(rand.NewPCG(seed, 7))
	exec := func(q string, args ...any) int64 {
		t.Helper()
		res, err := s.db.Execute(t.Context(), q, args...)
		require.NoError(t, err, q)
		return res.LastInsertID
	}
	exec(`INSERT INTO accounts(id, email) VALUES (1, 'a@x'), (2, 'b@x'), (3, 'c@x')`)
	roles := []string{"inbox", "sent", "drafts", "trash", "junk", "archive", "", "", ""}
	folders := map[int64][]int64{}
	for acc := int64(1); acc <= 3; acc++ {
		for i, role := range roles {
			id := exec(`INSERT INTO folders(account_id, name, role) VALUES (?, ?, ?)`, acc, fmt.Sprintf("F%d-%d", acc, i), role)
			folders[acc] = append(folders[acc], id)
		}
		if acc == 1 { // Gmail's Starred and All Mail
			folders[acc] = append(folders[acc],
				exec(`INSERT INTO folders(account_id, name, role) VALUES (1, '[Gmail]/Starred', 'flagged')`),
				exec(`INSERT INTO folders(account_id, name, role) VALUES (1, '[Gmail]/All Mail', 'all')`))
		}
		exec(`INSERT INTO folders(account_id, name, role) VALUES (?, 'Empty', '')`, acc)
	}
	flagSets := []string{"", `\Seen`, `\Flagged`, `\Seen \Flagged`, `\Answered`, `\Seen \Answered`, `\Flagged \Answered`}
	for acc := int64(1); acc <= 3; acc++ {
		var threads []int64
		for i := range 40 {
			var last any = 1_700_000_000 + r.Int64N(30)*3600 // ties on purpose
			if i == 0 {
				last = nil
			}
			threads = append(threads, exec(`INSERT INTO threads(account_id, subject, last_date) VALUES (?, ?, ?)`, acc, fmt.Sprint("t", i), last))
		}
		for i := range 160 {
			mid := fmt.Sprintf("<%d.%d@x>", acc, i)
			if r.IntN(10) == 0 {
				mid = "<shared@x>" // the same Message-ID in several messages and accounts
			}
			date := 1_700_000_000 + r.Int64N(30)*3600
			id := exec(`INSERT INTO messages(account_id, thread_id, message_id, subject, from_addr, date, flags, label_fp)
				VALUES (?, ?, ?, 's', 'p@x', ?, ?, ?)`, acc, threads[r.IntN(len(threads))], mid, date, flagSets[r.IntN(len(flagSets))], mid)
			n := 1
			if acc == 1 {
				n = 1 + r.IntN(3)
			}
			fs := folders[acc]
			for _, k := range r.Perm(len(fs))[:n] {
				shown := 1
				if r.IntN(5) == 0 {
					shown = 0
				}
				exec(`INSERT INTO message_locations(message_id, folder_id, shown, entered_at, date) VALUES (?, ?, ?, 0, ?)`, id, fs[k], shown, date)
			}
			switch r.IntN(12) {
			case 0:
				exec(`INSERT INTO ops(account_id, message_id, kind, state) VALUES (?, ?, 'purge', 'pending')`, acc, id)
			case 1:
				exec(`INSERT INTO ops(account_id, message_id, kind, state) VALUES (?, ?, 'purge', 'done')`, acc, id)
			case 2:
				exec(`INSERT INTO ops(account_id, message_id, kind, state) VALUES (?, ?, 'move', 'pending')`, acc, id)
			}
		}
	}
	return s
}

func TestFolderCountsMatchOldQueries(t *testing.T) {
	for seed := range uint64(6) {
		t.Run(fmt.Sprint("seed", seed), func(t *testing.T) {
			s := countsStore(t, seed)
			for acc := int64(1); acc <= 3; acc++ {
				old, err := s.db.Query(t.Context(), oldFolderCounts, acc)
				require.NoError(t, err)
				fs, err := s.ListFolders(t.Context(), acc)
				require.NoError(t, err)
				require.Len(t, fs, len(old.Values))
				nonzero := 0
				for i, f := range fs {
					want := old.Values[i]
					require.Equal(t, store.Int(want[0]), f.ID)
					assert.Equal(t, int(store.Int(want[1])), f.Unread, "account %d folder %d (%s) unread", acc, f.ID, f.Name)
					assert.Equal(t, int(store.Int(want[2])), f.Total, "account %d folder %d (%s) total", acc, f.ID, f.Name)
					nonzero += f.Unread
				}
				assert.Positive(t, nonzero, "account %d has unread mail", acc)
			}
			old, err := s.db.Query(t.Context(), oldStarredCounts)
			require.NoError(t, err)
			want, wantTotal := map[int64]int{}, 0
			for _, r := range old.Values {
				want[store.Int(r[0])] = int(store.Int(r[1]))
				wantTotal += int(store.Int(r[1]))
			}
			got, total, err := s.StarredCounts(t.Context())
			require.NoError(t, err)
			assert.Equal(t, want, got)
			assert.Equal(t, wantTotal, total)
			assert.Positive(t, total)
		})
	}
}

// A delete that waits leaves the counts at once, and a hidden location
// is not counted: the counts of one folder, by hand.
func TestFolderCountsLeaveOutPurges(t *testing.T) {
	keyring.MockInit()
	s, err := New(t.Context(), Options{DataDir: t.TempDir()})
	require.NoError(t, err)
	defer s.Close()
	for _, q := range []string{
		`INSERT INTO accounts(id, email) VALUES (1, 'a@x')`,
		`INSERT INTO folders(id, account_id, name, role) VALUES (10, 1, 'Drafts', 'drafts')`,
		`INSERT INTO threads(id, account_id, last_date) VALUES (1, 1, 1)`,
		`INSERT INTO messages(id, account_id, thread_id, message_id, flags) VALUES (1, 1, 1, '<a@x>', ''), (2, 1, 1, '<b@x>', ''),
			(3, 1, 1, '<c@x>', '\Seen'), (4, 1, 1, '<d@x>', ''), (5, 1, 1, '<e@x>', '')`,
		`INSERT INTO message_locations(message_id, folder_id, shown, entered_at) VALUES (1, 10, 1, 0), (2, 10, 1, 0), (3, 10, 1, 0), (4, 10, 1, 0), (5, 10, 0, 0)`,
		`INSERT INTO ops(account_id, message_id, kind, state) VALUES (1, 4, 'purge', 'pending')`,
	} {
		_, err := s.db.Execute(t.Context(), q)
		require.NoError(t, err, q)
	}
	fs, err := s.ListFolders(t.Context(), 1)
	require.NoError(t, err)
	require.Len(t, fs, 1)
	assert.Equal(t, 3, fs[0].Total, "messages 1 to 3: 4 waits for its delete, 5 is hidden")
	assert.Equal(t, 2, fs[0].Unread, "messages 1 and 2")
}

func TestLocPurgeWaitsIsPurgeWaits(t *testing.T) {
	assert.Equal(t, strings.Replace(mailsync.PurgeWaits, "o.message_id = m.id", "o.message_id = l.message_id", 1), locPurgeWaits)
}

// threadPages walks the view's pages of 7.
func threadPages(t *testing.T, s *Service, v View) []ThreadPage {
	t.Helper()
	var pages []ThreadPage
	cursor := ""
	for range 100 {
		p, err := s.ListThreads(t.Context(), v, cursor, 7)
		require.NoError(t, err)
		pages = append(pages, p)
		if p.NextCursor == "" {
			return pages
		}
		cursor = p.NextCursor
	}
	t.Fatal("no last page")
	return nil
}

func TestListThreadsSameWithoutDateIndex(t *testing.T) {
	s := countsStore(t, 3)
	views := []View{{Unified: "inbox"}, {Unified: "starred"}, {Unified: "starred:1"}, {FolderID: 1}}
	with := map[int][]ThreadPage{}
	for i, v := range views {
		with[i] = threadPages(t, s, v)
		require.NotEmpty(t, with[i][0].Items, "%+v", v)
	}
	assert.Greater(t, len(with[0]), 2, "the unified inbox spans pages")
	_, err := s.db.Execute(t.Context(), "DROP INDEX threads_last_date")
	require.NoError(t, err)
	for i, v := range views {
		assert.Equal(t, with[i], threadPages(t, s, v), "%+v", v)
	}
}

// plan is the query's EXPLAIN QUERY PLAN, one step per line.
func plan(t *testing.T, s *Service, q string, args ...any) string {
	t.Helper()
	rows, err := s.db.Query(t.Context(), "EXPLAIN QUERY PLAN "+q, args...)
	require.NoError(t, err)
	var lines []string
	for _, r := range rows.Values {
		lines = append(lines, store.Str(r[len(r)-1]))
	}
	return strings.Join(lines, "\n")
}

// The folder counts read unread mail through messages_unseen and the
// unified inbox walks threads_last_date. Without sqlite_stat1 the planner
// decides on the schema alone, so the plans here are the plans on a large
// store. TestStarredPlans holds the starred lists and counts.
func TestCountAndListPlans(t *testing.T) {
	s := countsStore(t, 1)
	p := plan(t, s, folderUnread, 1)
	t.Logf("ListFolders unread:\n%s", p)
	assert.Contains(t, p, "messages_unseen")
	p = plan(t, s, folderTotals, 1)
	t.Logf("ListFolders totals:\n%s", p)
	assert.Contains(t, p, "message_locations_list")
	assert.Contains(t, p, "messages_deleted")
	assert.NotRegexp(t, `SCAN m\b`, p, "no scan of messages")
	for _, v := range []View{{Unified: "inbox"}} {
		for _, cursor := range []string{"", encodeCursor(1_700_050_000, 99)} {
			q, args, err := listThreadsQuery(v, nil, cursor, 51)
			require.NoError(t, err)
			p := plan(t, s, q, args...)
			t.Logf("ListThreads %s, cursor %q:\n%s", v.Unified, cursor, p)
			assert.Contains(t, p, "threads_last_date")
			assert.NotContains(t, p, "TEMP B-TREE FOR ORDER BY")
		}
	}
}

// Messages already stored with \Deleted (unexpunged by another IMAP client) are
// hidden from folder/label/starred counts and message/thread lists without
// needing a new sync, and reappear as soon as \Deleted is cleared.
func TestDeletedFlagHiddenInViewsAndCounts(t *testing.T) {
	keyring.MockInit()
	s, err := New(t.Context(), Options{DataDir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { s.Close() })
	for _, q := range []string{
		`INSERT INTO accounts(id, email) VALUES (1, 'a@x')`,
		`INSERT INTO folders(id, account_id, name, role) VALUES (10, 1, 'INBOX', 'inbox')`,
		`INSERT INTO threads(id, account_id, subject, last_date) VALUES (1, 1, 'keep', 100), (2, 1, 'del', 200)`,
		`INSERT INTO messages(id, account_id, thread_id, message_id, subject, flags, date) VALUES
			(1, 1, 1, '<keep@x>', 'keep', '\Flagged', 100),
			(2, 1, 2, '<del@x>', 'del', '\Flagged \Deleted', 200)`,
		`INSERT INTO message_locations(message_id, folder_id, shown, entered_at, date) VALUES
			(1, 10, 1, 0, 100), (2, 10, 1, 0, 200)`,
	} {
		_, err := s.db.Execute(t.Context(), q)
		require.NoError(t, err, q)
	}
	lbl, err := s.CreateLabel(t.Context(), LabelInput{Name: "Work", Color: "blue", Icon: "bill"})
	require.NoError(t, err)
	_, err = s.db.Execute(t.Context(), `INSERT INTO message_labels(message_id, label_id, active, source) VALUES (1, ?, 1, 'user'), (2, ?, 1, 'user')`, lbl.ID, lbl.ID)
	require.NoError(t, err)

	fs, err := s.ListFolders(t.Context(), 1)
	require.NoError(t, err)
	require.Len(t, fs, 1)
	assert.Equal(t, 1, fs[0].Total)
	assert.Equal(t, 1, fs[0].Unread)

	byAcc, starredTotal, err := s.StarredCounts(t.Context())
	require.NoError(t, err)
	assert.Equal(t, 1, byAcc[1])
	assert.Equal(t, 1, starredTotal)

	msgs, err := s.ListMessages(t.Context(), View{FolderID: 10}, "", 10)
	require.NoError(t, err)
	require.Len(t, msgs.Items, 1)
	assert.Equal(t, int64(1), msgs.Items[0].ID)

	ths, err := s.ListThreads(t.Context(), View{FolderID: 10}, "", 10)
	require.NoError(t, err)
	require.Len(t, ths.Items, 1)
	assert.Equal(t, int64(1), ths.Items[0].ID)

	lbls, err := s.ListAccountLabels(t.Context(), 1)
	require.NoError(t, err)
	for _, l := range lbls {
		if l.ID == lbl.ID {
			assert.Equal(t, 1, l.Count)
			assert.Equal(t, 1, l.Unread)
		}
	}

	// Clearing \Deleted immediately restores message 2 in views and counts.
	_, err = s.db.Execute(t.Context(), `UPDATE messages SET flags = '\Flagged' WHERE id = 2`)
	require.NoError(t, err)
	fs, err = s.ListFolders(t.Context(), 1)
	require.NoError(t, err)
	assert.Equal(t, 2, fs[0].Total)
	assert.Equal(t, 2, fs[0].Unread)
	msgs, err = s.ListMessages(t.Context(), View{FolderID: 10}, "", 10)
	require.NoError(t, err)
	assert.Len(t, msgs.Items, 2)
}
