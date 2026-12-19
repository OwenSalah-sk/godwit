package mailsync

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/store"
)

const subjectWindow = 7 * 24 * time.Hour

// threadPlan places a new message in a conversation: pre runs before the message
// INSERT, whose thread_id is the SQL expression expr with args.
type threadPlan struct {
	pre    []sqlite.Statement
	expr   string
	args   []any
	target int64   // existing thread, 0 when pre creates one
	others []int64 // threads merged into target
	moved  []int64 // messages moved from others to target
}

// core (nil: none) picks the 期限 a merge keeps.
func planThread(ctx context.Context, db *store.DB, acc *account, p *mail.Parsed, core Core) (threadPlan, error) {
	ids, key := mail.ThreadKeys(p)
	tids, err := refThreads(ctx, db, acc.id, ids)
	if err != nil {
		return threadPlan{}, err
	}
	// Subject threading needs the user's own address to leave out; a local
	// archive has none, so its mail threads by references only (ADR 0036).
	if len(tids) == 0 && !acc.noSelf && p.InReplyTo == "" && len(p.References) == 0 {
		tid, err := subjectThread(ctx, db, acc, p, key)
		if err != nil {
			return threadPlan{}, err
		}
		if tid != 0 {
			tids = []int64{tid}
		}
	}
	if len(tids) == 0 {
		return threadPlan{
			pre: []sqlite.Statement{{SQL: "INSERT INTO threads(account_id, subject, last_date) VALUES (?, ?, ?)",
				Args: []any{acc.id, p.Subject, p.ArrivedAt().Unix()}}},
			expr: "last_insert_rowid()",
		}, nil
	}
	target, others := tids[0], anys(tids[1:]) // tids are sorted: merge into the smallest
	plan := threadPlan{expr: "?", args: []any{target}, target: target, others: tids[1:]}
	if len(others) > 0 {
		in := "(" + marks(len(others)) + ")"
		if plan.moved, _, err = doomed(ctx, db, "thread_id IN "+in, others...); err != nil {
			return threadPlan{}, err
		}
		keep := target // shortcut: with no core (mailsync's own tests, which write no 期限), target's is kept
		if core != nil {
			if keep, err = core.MergedReplyDate(ctx, tids); err != nil {
				return threadPlan{}, err
			}
		}
		args := append([]any{target}, others...)
		plan.pre = []sqlite.Statement{
			{SQL: "UPDATE messages SET thread_id = ? WHERE thread_id IN " + in, Args: args},
			{SQL: "UPDATE thread_refs SET thread_id = ? WHERE thread_id IN " + in, Args: args},
		}
		plan.pre = append(append(plan.pre, mergeViewState(target, others, keep)...),
			sqlite.Statement{SQL: "DELETE FROM threads WHERE id IN " + in, Args: others}) // after the updates: it cascades
	}
	return plan, nil
}

// mergeViewState moves what is kept per conversation for 视图 to target:
// an exception (removed wins over added), the archive mark of the latest
// archive, the replies, and the 期限 of thread keep (Core.MergedReplyDate).
func mergeViewState(target int64, others []any, keep int64) []sqlite.Statement {
	all := append([]any{target}, others...)
	in, inAll := "("+marks(len(others))+")", "("+marks(len(all))+")"
	args := append([]any{target}, others...)
	return []sqlite.Statement{
		{SQL: `DELETE FROM saved_view_exceptions WHERE kind = 'added' AND thread_id IN ` + inAll + ` AND view_id IN
			(SELECT view_id FROM saved_view_exceptions WHERE kind = 'removed' AND thread_id IN ` + inAll + `)`, Args: append(slices.Clone(all), all...)},
		{SQL: "UPDATE OR IGNORE saved_view_exceptions SET thread_id = ? WHERE thread_id IN " + in, Args: args},
		// The kept mark's mail is the newest archived, its archive the latest: a manual 期限 set between two stays ended.
		{SQL: `UPDATE archive_marks SET archived_version = (SELECT max(archived_version) FROM archive_marks WHERE thread_id IN ` + inAll + `),
			archived_at = (SELECT max(archived_at) FROM archive_marks WHERE thread_id IN ` + inAll + `) WHERE thread_id IN ` + inAll,
			Args: append(append(slices.Clone(all), all...), all...)},
		{SQL: `DELETE FROM archive_marks WHERE thread_id IN ` + inAll + ` AND thread_id != (SELECT thread_id FROM archive_marks
			WHERE thread_id IN ` + inAll + ` ORDER BY date DESC, thread_id LIMIT 1)`, Args: append(slices.Clone(all), all...)},
		{SQL: "UPDATE archive_marks SET thread_id = ? WHERE thread_id IN " + in, Args: args},
		{SQL: "UPDATE reply_records SET thread_id = ? WHERE thread_id IN " + in, Args: args},
		{SQL: "DELETE FROM thread_deadlines WHERE thread_id IN " + inAll + " AND thread_id != ?", Args: append(slices.Clone(all), keep)},
		{SQL: "UPDATE thread_deadlines SET thread_id = ? WHERE thread_id IN " + in, Args: args},
	}
}

func refThreads(ctx context.Context, db *store.DB, accountID int64, ids []string) ([]int64, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := db.Query(ctx, "SELECT DISTINCT thread_id FROM thread_refs WHERE account_id = ? AND message_id_hdr IN ("+
		marks(len(ids))+") ORDER BY thread_id", append([]any{accountID}, anys(ids)...)...)
	if err != nil {
		return nil, err
	}
	var out []int64
	for _, r := range rows.Values {
		out = append(out, store.Int(r[0]))
	}
	return out, nil
}

// subjectThread finds the most recent conversation within subjectWindow with the
// same subject key and a shared participant other than the account itself.
// ponytail: scans the account's messages in the time window and compares in Go;
// store a subject_key column with an index if this shows up in profiles.
func subjectThread(ctx context.Context, db *store.DB, a *account, p *mail.Parsed, key string) (int64, error) {
	if key == "" {
		return 0, nil
	}
	mine := participants(a.selves, p.ReplyTo, p.ListID, append([]string{p.From}, append(p.To, p.Cc...)...))
	if len(mine) == 0 {
		return 0, nil
	}
	d := p.ArrivedAt().Unix()
	w := int64(subjectWindow / time.Second)
	rows, err := db.Query(ctx, `SELECT thread_id, subject, from_addr, to_addrs, cc_addrs, reply_to,
		CASE WHEN COALESCE(reply_to, '') != '' THEN COALESCE(list_id, '') ELSE '' END FROM messages
		WHERE account_id = ? AND thread_id IS NOT NULL AND date BETWEEN ? AND ? ORDER BY date DESC`, a.id, d-w, d+w)
	if err != nil {
		return 0, err
	}
	for _, r := range rows.Values {
		if _, k := mail.ThreadKeys(&mail.Parsed{Subject: store.Str(r[1])}); k != key {
			continue
		}
		var to, cc []string
		json.Unmarshal([]byte(store.Str(r[3])), &to)
		json.Unmarshal([]byte(store.Str(r[4])), &cc)
		for k := range participants(a.selves, store.Str(r[5]), store.Str(r[6]), append([]string{store.Str(r[2])}, append(to, cc...)...)) {
			if mine[k] {
				return store.Int(r[0]), nil
			}
		}
	}
	return 0, nil
}

// listMail is whether mail from from with Reply-To replyTo and List-ID
// listID is a list's sent through one of the user's addresses (self): From
// one of them, with a List-ID and a Reply-To that is none of them (Google
// Groups rewriting the sender for DMARC). core's fromSelf decides the same.
func listMail(self []string, from, replyTo, listID string) bool {
	k := mail.AddrKey(from)
	return k != "" && mail.ListRewrote(replyTo, listID) && slices.ContainsFunc(self, func(s string) bool { return mail.AddrKey(s) == k }) && !mail.FromSelf(from, replyTo, self...)
}

// participants are the AddrKeys of addrs but the user's own (self), the
// first of addrs being From. A list's mail through the user's address
// (From one of self, Reply-To someone else's: Google Groups rewriting the
// sender) has its Reply-To, the real sender, as a participant too.
func participants(self []string, replyTo, listID string, addrs []string) map[string]bool {
	own := map[string]bool{}
	for _, s := range self {
		own[mail.AddrKey(s)] = true
	}
	out := map[string]bool{}
	for _, s := range addrs {
		if k := mail.AddrKey(s); k != "" && !own[k] {
			out[k] = true
		}
	}
	if len(addrs) > 0 && listMail(self, addrs[0], replyTo, listID) {
		if k := mail.AddrKey(replyTo); k != "" {
			out[k] = true
		}
	}
	return out
}

// threadTail records every Message-ID of the message at (folderID, ref) under its
// thread (unreceived ones become placeholders) and refreshes the thread's last_date.
func threadTail(accountID, folderID int64, ref string, ids []string) []sqlite.Statement {
	return threadTailOf(accountID, "(SELECT message_id FROM message_locations WHERE folder_id = ? AND server_ref = ?)", []any{folderID, ref}, ids)
}

// threadTailOf is threadTail for the message that the SQL expression msg, with args, is.
func threadTailOf(accountID int64, msg string, args []any, ids []string) []sqlite.Statement {
	tid := "(SELECT thread_id FROM messages WHERE id = " + msg + ")"
	var out []sqlite.Statement
	for _, id := range ids {
		out = append(out, sqlite.Statement{
			SQL: "INSERT INTO thread_refs(account_id, message_id_hdr, thread_id) VALUES (?, ?, " + tid + `)
				ON CONFLICT(account_id, message_id_hdr) DO UPDATE SET thread_id = excluded.thread_id`,
			Args: append([]any{accountID, id}, args...),
		})
	}
	return append(out, sqlite.Statement{
		SQL:  "UPDATE threads SET last_date = (SELECT max(date) FROM messages WHERE thread_id = threads.id) WHERE id = " + tid,
		Args: args,
	})
}
