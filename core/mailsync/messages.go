package mailsync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/store"
)

// importMessage claims the message for a local row awaiting it or inserts it,
// with its attachments and thread, in one transaction. twins is how many messages
// of this fetch share its Message-ID and size. An inserted arrival logs its
// pending receive event in that transaction; on location-identity accounts
// (!stable) inbox arrivals are published as soon as the inbox commits, while
// other arrivals wait for logArrivals after a complete round. A claim does not
// create an event.
func importMessage(ctx context.Context, db *store.DB, a *account, f *folder, m backend.MessageAppeared, p *mail.Parsed, twins int, arrival bool, r *result) error {
	size := m.Content.Size
	ref := string(m.Ref)
	if id, err := claim(ctx, db, a.id, f, ref, p.MessageID, size, twins, r); err != nil || id != 0 {
		if id != 0 {
			r.changed = append(r.changed, id)
		}
		return err
	}
	plan, err := planThread(ctx, db, a, p, r.core)
	if err != nil {
		return err
	}
	ids, _ := mail.ThreadKeys(p)
	rep := mail.EvaluateSecurity(p.From, p.AuthenticationResults)
	secStatus, secReason := mail.SecurityReportToDB(rep)
	verifyDKIM := mail.NeedsDKIMVerification(p.From, p.AuthenticationResults, p.DKIMSigned)
	var secScanned any = nil

	// The user's own mail is not checked; a list's mail sent through their
	// address, which Gmail files in Sent too (ADR 0052), is.
	if f.role == "sent" && !listMail(a.selves, p.From, p.ReplyTo, p.ListID) || f.role == "drafts" {
		secStatus = "neutral"
		secReason = "unverified"
		secScanned = time.Now().Unix()
		verifyDKIM = false
	} else if rep.Status == mail.SecurityVerifiedDomain && rep.DMARCPass {
		secScanned = 0 // The visible green verdict can be upgraded after asynchronous VMC validation.
	} else if rep.Status != mail.SecurityNeutral {
		secScanned = time.Now().Unix()
	} else if arrival || rep.SuspiciousMismatch || verifyDKIM {
		secScanned = 0
	}

	// An inbox-only account's original is kept: its server may delete it.
	// shortcut: a second message with the same bytes (unique content_hash)
	// keeps no original and is read from the server, so it is lost once the
	// server deletes it; share the file between them once a user reports an
	// unreadable POP3 duplicate.
	var hash any
	if r.originals != nil && m.Content.Raw != nil {
		sum := sha256.Sum256(m.Content.Raw)
		h := hex.EncodeToString(sum[:])
		if err := r.originals.Keep(h, m.Content.Raw); err != nil {
			return err
		}
		hash = h
	}
	args := append([]any{a.id}, plan.args...)
	args = append(args, nullable(p.MessageID), nullable(p.InReplyTo), nullable(strings.Join(p.References, " ")), p.Subject, p.From,
		jsonList(p.To), jsonList(p.Cc), nullable(p.ReplyTo), p.ArrivedAt().Unix(), p.Date.Unix(), flagString(m.Flags), size,
		mail.Snippet(p.Text), p.Truncated, len(p.Attachments) > 0, nullable(labelFP(p, size)),
		p.ListUnsubscribe, p.ListUnsubscribePost, p.ListID, p.AutoSubmitted, p.Precedence, p.AuthenticationResults, secStatus, secReason, secScanned, verifyDKIM, p.RuleSent, nullable(m.ServerID), a.id, hash, hash)
	// The body goes to its own table (ADR 0055), first: the message takes
	// its id, and messages_ai indexes it with the message. It runs before
	// plan.pre, whose thread insert plan.expr may read as last_insert_rowid().
	stmts := append([]sqlite.Statement{{SQL: store.InsertBodyFirst, Args: []any{p.Text, nullable(p.HTML)}}}, plan.pre...)
	stmts = append(stmts, sqlite.Statement{
		SQL: `INSERT INTO messages(id, account_id, thread_id,
			message_id, in_reply_to, refs, subject, from_addr, to_addrs, cc_addrs, reply_to, date, sent_at, flags, size,
			snippet, body_truncated, has_attachments, label_fp, list_unsubscribe, list_unsubscribe_post, list_id, auto_submitted, precedence, auth_results, security_status, security_reason, security_scanned_at, security_verify_dkim, rule_sent, server_id, content_hash)
			VALUES (` + store.NewMessageID + `, ?, ` + plan.expr + `, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?,
			CASE WHEN EXISTS (SELECT 1 FROM messages WHERE account_id = ? AND content_hash = ?) THEN NULL ELSE ? END)`,
		Args: args,
	}, sqlite.Statement{
		SQL: `INSERT INTO message_locations(message_id, folder_id, shown, server_ref, entered_at, date)
			VALUES (last_insert_rowid(), ?, 1, ?, unixepoch(), ?)`,
		Args: []any{f.id, ref, p.ArrivedAt().Unix()},
	})
	msgAt := len(stmts) - 2
	for _, at := range p.Attachments {
		stmts = append(stmts, sqlite.Statement{
			SQL: `INSERT INTO attachments(message_id, part, encoding, charset, filename, content_type, size, content_id, inline)
				VALUES ((SELECT message_id FROM message_locations WHERE folder_id = ? AND server_ref = ?), ?, ?, ?, ?, ?, ?, ?, ?)`,
			Args: []any{f.id, ref, at.Part, at.Encoding, at.Charset, at.Filename, at.ContentType, at.Size, at.ContentID, at.Inline},
		})
	}
	stmts = append(stmts, threadTail(a.id, f.id, ref, ids)...)
	if p.SimpleLoginAlias != "" {
		stmts = append(stmts, simpleLoginMail(f.id, ref, p))
	}
	if st, ok := appleRelayMail(f.id, ref, p); ok { // ADR 0058
		stmts = append(stmts, st)
	}
	verdict := ""
	if _, final := secScanned.(int64); final {
		verdict = secStatus
	}
	stmts = append(stmts, sqlite.Statement{
		SQL: `INSERT INTO message_imports(message_id, arrival, verdict)
   VALUES ((SELECT message_id FROM message_locations WHERE folder_id = ? AND server_ref = ?), ?, ?)`,
		Args: []any{f.id, ref, arrival, verdict},
	})
	res, err := db.Transaction(ctx, stmts)
	if err != nil {
		return err
	}
	tid := plan.target
	if tid == 0 {
		tid = res[1].LastInsertID // plan.pre's thread insert, after the body
	}
	if len(plan.others) > 0 {
		r.gone(plan.moved, nil)
		r.merged(tid, plan.others)
	}

	if !arrival { // older mail and backfills only change the list
		r.changed = append(r.changed, res[msgAt].LastInsertID)
		r.changedThreads = append(r.changedThreads, tid)
		if r.backfill != nil {
			r.backfill(res[msgAt].LastInsertID, tid)
		}
	} else if f.role == "inbox" {
		if r.inboxArrivals == nil {
			r.inboxArrivals = map[int64]bool{}
		}
		r.inboxArrivals[f.id] = true
	}
	return nil
}

// ownMail is the condition on messages (unaliased) that the message shows in
// Drafts, or in Sent and no inbox: the user's own, not received mail. Mail
// in Sent and an inbox may be a list's sent through the user's address
// (ADR 0052): the scanner decides it, as core's securityEligible says.
const ownMail = "(EXISTS (SELECT 1 FROM message_locations l JOIN folders f ON f.id = l.folder_id WHERE l.message_id = messages.id AND l.shown AND f.role = 'drafts')" +
	" OR EXISTS (SELECT 1 FROM message_locations l JOIN folders f ON f.id = l.folder_id WHERE l.message_id = messages.id AND l.shown AND f.role = 'sent')" +
	" AND NOT EXISTS (SELECT 1 FROM message_locations l JOIN folders f ON f.id = l.folder_id WHERE l.message_id = messages.id AND l.shown AND f.role = 'inbox'))"

// logArrivals publishes imports only after a complete folder round, and clears
// their durable markers in the same transaction. A stopped round leaves them
// for the next sync, whose folder discovery precedes receive rules and hooks.
// Inbox arrivals of a location-identity account may already be logged
// mid-round, by logFolderArrivals.
func (r *result) logArrivals(ctx context.Context, db *store.DB, accountID int64) error {
	return r.logArrivalsIn(ctx, db, accountID, 0)
}

// logFolderArrivals logs and clears arrival markers for messages already stored
// in folderID, so inbox arrivals can be announced before later folders finish.
func (r *result) logFolderArrivals(ctx context.Context, db *store.DB, accountID, folderID int64) error {
	return r.logArrivalsIn(ctx, db, accountID, folderID)
}

func (r *result) logArrivalsIn(ctx context.Context, db *store.DB, accountID, folderID int64) error {
	for {
		n, err := r.logArrivalBatch(ctx, db, accountID, folderID)
		if err != nil || n < arrivalBatch {
			return err
		}
	}
}

// arrivalBatch keeps logArrivals' bound id lists under SQLite's variable
// limit, and each of its transactions short: it rewrites up to that many
// message rows.
const arrivalBatch = deleteBatch

func (r *result) logArrivalBatch(ctx context.Context, db *store.DB, accountID, folderID int64) (int, error) {
	q := `SELECT m.id, m.thread_id, m.subject, m.from_addr, m.date, i.arrival, i.verdict
  FROM message_imports i JOIN messages m ON m.id = i.message_id WHERE m.account_id = ?`
	args := []any{accountID}
	if folderID != 0 {
		q += ` AND i.arrival != 0 AND EXISTS (SELECT 1 FROM message_locations l WHERE l.message_id = m.id AND l.folder_id = ?)`
		args = append(args, folderID)
	}
	q += ` ORDER BY m.id LIMIT ?`
	args = append(args, arrivalBatch)
	rows, err := db.Query(ctx, q, args...)
	if err != nil || len(rows.Values) == 0 {
		return 0, err
	}
	var ids, older []any
	var stmts []sqlite.Statement
	for _, n := range rows.Values {
		ids = append(ids, n[0])
		if store.Int(n[5]) == 0 {
			older = append(older, n[0])
			continue
		}
		stmts = append(stmts, sqlite.Statement{
			SQL: `INSERT INTO events_log(type, account_id, message_id, subject, from_addr, msg_date, created_at)
    SELECT 'message.received', ?, id, ?, ?, ?, unixepoch() FROM messages WHERE id = ?`,
			Args: []any{accountID, n[2], n[3], n[4], n[0]},
		})
		if store.Str(n[6]) != "" {
			stmts = append(stmts, sqlite.Statement{
				SQL: `INSERT INTO events_log(type, account_id, message_id, subject, from_addr, msg_date, detail, created_at)
     SELECT 'security.verdict', ?, id, ?, ?, ?, ?, unixepoch() FROM messages WHERE id = ? AND NOT ` + ownMail,
				Args: []any{accountID, n[2], n[3], n[4], n[6], n[0]},
			})
		}
	}
	stmts = append(stmts, sqlite.Statement{
		SQL: `UPDATE messages SET security_status = 'neutral', security_reason = 'unverified', security_scanned_at = unixepoch(), security_verify_dkim = 0
   WHERE id IN (` + marks(len(ids)) + `) AND security_reason IS NOT 'unverified' AND ` + ownMail,
		Args: ids,
	}, sqlite.Statement{SQL: "DELETE FROM message_imports WHERE message_id IN (" + marks(len(ids)) + ")", Args: ids})
	if len(older) > 0 {
		// Older mail is not new mail for auto-labeling (labeled_at NULL); only a
		// rescan the user starts classifies it.
		stmts = append(stmts, sqlite.Statement{
			SQL:  "UPDATE messages SET labeled_at = unixepoch() WHERE id IN (" + marks(len(older)) + ") AND labeled_at IS NULL",
			Args: older,
		})
	}
	if _, err := db.Transaction(ctx, stmts); err != nil {
		return 0, err
	}
	for _, n := range rows.Values {
		if store.Int(n[5]) != 0 {
			r.received = append(r.received, store.Int(n[0]))
			r.threads = append(r.threads, store.Int(n[1]))
		}
	}
	return len(rows.Values), nil
}

// claim gives a new UID in f to the local message whose MOVE finished without a
// COPYUID: exactly one awaiting_claim op targeting f whose message has the same
// non-empty Message-ID and size. It returns the claimed message id, or 0.
//
// When the arrival cannot be told apart from another copy (another local row
// waiting, another arrival, or a message already in f with the same Message-ID
// and size), nothing is merged: the ops become conflicts, the local rows waiting
// are deleted and every server copy is imported as a message of its own.
func claim(ctx context.Context, db *store.DB, accountID int64, f *folder, ref string, messageID string, size int64, twins int, r *result) (int64, error) {
	if messageID == "" {
		return 0, nil
	}
	rows, err := db.Query(ctx, `SELECT o.id, m.id FROM ops o JOIN messages m ON m.id = o.message_id
		WHERE o.account_id = ? AND o.state = 'awaiting_claim' AND o.dst_folder_id = ? AND m.message_id = ? AND m.size = ?`,
		accountID, f.id, messageID, size)
	if err != nil || len(rows.Values) == 0 {
		return 0, err
	}
	present, err := db.Query(ctx, "SELECT count(*) FROM messages WHERE "+serverIn+" AND message_id = ? AND size = ?", f.id, messageID, size)
	if err != nil {
		return 0, err
	}
	if len(rows.Values) == 1 && twins <= 1 && store.Int(present.Values[0][0]) == 0 {
		op, id := store.Int(rows.Values[0][0]), store.Int(rows.Values[0][1])
		_, err = db.Transaction(ctx, append(locate(id, f.id, ref),
			opsTo(opDone, fromAwaiting, "", "id = ?", op)))
		if err != nil {
			return 0, err
		}
		return id, nil
	}
	msg := fmt.Sprintf("a message moved to %q (Message-ID %s) could not be told apart from another copy there; the copies are kept as separate messages", f.name, messageID)
	var ops, msgs []any
	for _, v := range rows.Values {
		ops, msgs = append(ops, v[0]), append(msgs, v[1])
	}
	ids, tids, err := doomed(ctx, db, "id IN ("+marks(len(msgs))+")", msgs...)
	if err != nil {
		return 0, err
	}
	stmts := []sqlite.Statement{
		opsTo(opConflict, fromAwaiting, "last_error = ?", "id IN ("+marks(len(ops))+")", append([]any{msg}, ops...)...),
		{SQL: "DELETE FROM messages WHERE id IN (" + marks(len(msgs)) + ")", Args: msgs},
	}
	if _, err := db.Transaction(ctx, append(stmts, tidyThreads(accountID, tids)...)); err != nil {
		return 0, err
	}
	r.gone(ids, tids)
	r.conflicts = append(r.conflicts, msg)
	return 0, nil
}

// unclaimable ends moves still awaiting their claim after a complete Fetch: every
// arrival since the move was imported, so none matched (the message has no
// Message-ID, or the server changed it). The op and the message's other pending
// ops become conflicts and the local row, which has no server location, is
// deleted; the copy in the destination was imported as a message of its own.
// A Gmail message still in another folder stays, shown where the server has it.
func unclaimable(ctx context.Context, db *store.DB, accountID int64, r *result) error {
	rows, err := db.Query(ctx, `SELECT o.message_id, f.name FROM ops o LEFT JOIN folders f ON f.id = o.dst_folder_id
		WHERE o.account_id = ? AND o.state = 'awaiting_claim' AND o.message_id IS NOT NULL`, accountID)
	if err != nil || len(rows.Values) == 0 {
		return err
	}
	var msgs []any
	var names []string
	for _, v := range rows.Values {
		msgs, names = append(msgs, v[0]), append(names, fmt.Sprintf("%q", store.Str(v[1])))
	}
	msg := fmt.Sprintf("%d message(s) moved to %s could not be matched to the copy there; the copy is kept as a new message and changes queued for the original were not applied",
		len(msgs), strings.Join(slices.Compact(slices.Sorted(slices.Values(names))), ", "))
	// One transaction per deleteBatch messages: each message's ops, delete
	// and settle commit together, so a failed batch leaves the next round
	// its messages, still awaiting their claim. Each batch tidies its own
	// threads; the last also deletes every empty thread of the account, as
	// the single transaction did.
	done := 0
	defer func() {
		if done > 0 { // the committed batches' messages are in conflict now
			r.conflicts = append(r.conflicts, msg)
		}
	}()
	for batch := range slices.Chunk(msgs, deleteBatch) {
		ids, tids, err := doomed(ctx, db, unlocated+" AND id IN ("+marks(len(batch))+")", batch...)
		if err != nil {
			return err
		}
		tidy := tidyThreadsOf(tids)
		if done+len(batch) == len(msgs) {
			tidy = tidyThreads(accountID, tids)
		}
		stmts := []sqlite.Statement{
			// A surviving message (still located elsewhere, e.g. Gmail's All Mail)
			// whose pending flags op is conflicted here needs a snapshot to restore
			// server flags even if CONDSTORE sees no change.
			{SQL: `UPDATE folders SET snapshot_needed = 1 WHERE id IN (
				SELECT l.folder_id FROM message_locations l JOIN ops o ON o.message_id = l.message_id
				WHERE l.message_id IN (` + marks(len(batch)) + `) AND l.server_ref IS NOT NULL
				AND o.kind = 'flags' AND o.state = 'pending')`, Args: batch},
			opsTo(opConflict, fromUnfinished, "last_error = ?", "message_id IN ("+marks(len(batch))+")", append([]any{msg}, batch...)...),
			{SQL: "DELETE FROM messages WHERE " + unlocated + " AND id IN (" + marks(len(batch)) + ")", Args: batch},
		}
		for _, m := range batch {
			stmts = append(stmts, settle(store.Int(m))...)
		}
		if _, err := db.Transaction(ctx, append(stmts, tidy...)); err != nil {
			return err
		}
		done += len(batch)
		r.gone(ids, tids)
	}
	return nil
}

// pendingFlags is true for a messages row with a flags op not yet pushed.
const pendingFlags = "EXISTS (SELECT 1 FROM ops o WHERE o.message_id = messages.id AND o.kind = 'flags' AND o.state = 'pending')"

// applySnapshot refreshes the flags of f's locations from the folder's
// snapshot (except where a flags op is pending) and drops the locations it no
// longer has, and the messages then orphaned.
func applySnapshot(ctx context.Context, db *store.DB, stable bool, accountID int64, f *folder, snap map[backend.MessageRef]backend.Flags, r *result) error {
	return applyFlags(ctx, db, stable, accountID, f, snap, nil, r)
}

// applyFlags is applySnapshot for only the locations in refs, a change set's
// increments (MessageGone, FlagsChanged): those of refs missing from flags
// are gone. nil refs is the whole folder, as a snapshot.
func applyFlags(ctx context.Context, db *store.DB, stable bool, accountID int64, f *folder, snap map[backend.MessageRef]backend.Flags, refs []backend.MessageRef, r *result) error {
	// A flags change still queued wins over the server's flags until it is pushed.
	q := "SELECT messages.id, l.server_ref, flags, thread_id, " + pendingFlags +
		" FROM message_locations l JOIN messages ON messages.id = l.message_id WHERE l.folder_id = ? AND l.server_ref IS NOT NULL"
	var values [][]any
	if refs == nil { // the whole folder, in short statements
		err := refChunks(ctx, db, q, []any{f.id}, 1, false, func(rows [][]any) (bool, error) {
			values = append(values, rows...)
			return true, nil
		})
		if err != nil {
			return err
		}
	}
	for page := range slices.Chunk(refs, 500) {
		rows, err := db.Query(ctx, q+" AND l.server_ref IN ("+marks(len(page))+")", append([]any{f.id}, anys(page)...)...)
		if err != nil {
			return err
		}
		values = append(values, rows.Values...)
	}
	// One message's statements, and the ids its events and orphan check take.
	type change struct {
		stmts  []sqlite.Statement
		id     int64
		tids   []int64
		vanish bool
	}
	var changes []change
	for _, v := range values {
		id, flags := store.Int(v[0]), store.Str(v[2])
		remote, ok := snap[backend.MessageRef(store.Str(v[1]))]
		fl := flagString(remote)
		switch {
		case !ok && r.inboxOnly: // kept where it shows, with no server location
			changes = append(changes, change{stmts: unlocate(id, f.id), id: id, tids: []int64{store.Int(v[3])}})
		case !ok:
			changes = append(changes, change{stmts: []sqlite.Statement{{SQL: "DELETE FROM message_locations WHERE message_id = ? AND folder_id = ?", Args: []any{id, f.id}}},
				id: id, tids: []int64{store.Int(v[3])}, vanish: true})
		case fl != flags && store.Int(v[4]) == 0:
			// Checked again in the UPDATE: a local edit may commit between this read and the write.
			changes = append(changes, change{stmts: []sqlite.Statement{{SQL: "UPDATE messages SET flags = ? WHERE id = ? AND NOT " + pendingFlags, Args: []any{fl, id}}},
				id: id, tids: []int64{store.Int(v[3])}}) // a change names its thread (ADR 0051)
		}
	}
	if BeforeFlagsWrite != nil {
		BeforeFlagsWrite()
	}
	// Short transactions of at most deleteBatch messages each: a snapshot
	// can change thousands of rows, and one transaction would hold the
	// writer that the user's own writes wait for. Each message's statements
	// stay in one transaction. A batch that fails leaves the earlier ones
	// committed: their events go out, and their messages whose location
	// went are still orphan-checked below, even when ctx ended.
	var vanished []int64
	var werr error
	for batch := range slices.Chunk(changes, deleteBatch) {
		var stmts []sqlite.Statement
		var changed, tids, gone []int64
		for _, c := range batch {
			stmts = append(stmts, c.stmts...)
			changed, tids = append(changed, c.id), append(tids, c.tids...)
			if c.vanish {
				gone = append(gone, c.id)
			}
		}
		if _, werr = db.Transaction(ctx, stmts); werr != nil {
			break
		}
		vanished = append(vanished, gone...)
		r.gone(changed, tids)
	}
	if f.role == "trash" || f.role == "junk" { // Gmail keeps no other label on binned mail
		r.expunged = append(r.expunged, vanished...)
	}
	if werr != nil {
		// The next round cannot find these (their location row is gone) and
		// the stray check skips a message with a location of no server_ref.
		_ = r.orphan(context.WithoutCancel(ctx), db, stable, accountID, vanished)
		return werr
	}
	return r.orphan(ctx, db, stable, accountID, vanished)
}

// BeforeFlagsWrite, when set, runs between applySnapshot reading the local flags and
// writing the server's. Tests only.
var BeforeFlagsWrite func()

// labelFP identifies a message across its cached copies, for the labels set
// by hand to outlive them: a SHA-256 of its Message-ID, else of its headers,
// size and whole text. A hash, so the label stash keeps no mail content.
// With no Message-ID and only part of the content here (a cut body, or
// attachments, never fetched), "": no identity is better than a shared one.
func labelFP(p *mail.Parsed, size int64) string {
	key := "id\x00" + p.MessageID
	if p.MessageID == "" {
		if p.Truncated || len(p.Attachments) > 0 {
			return ""
		}
		key = strings.Join([]string{"mail", p.From, fmt.Sprint(p.Date.Unix()), p.Subject, fmt.Sprint(size), p.Text, p.HTML}, "\x00")
	}
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}
