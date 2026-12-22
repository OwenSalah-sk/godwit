package core

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/backend/gmailapi"
	"github.com/godwit-email/godwit/core/auth"
	"github.com/godwit-email/godwit/core/events"
	gomail "github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/mailsync"
	"github.com/godwit-email/godwit/core/store"
	"github.com/godwit-email/godwit/internal/i18n"
)

// MessageSummary is a message as listed. FolderIDs are every folder it shows
// in (several on Gmail); FolderID is one of them: the view's folder in a
// folder's list, else the inbox, another folder, All Mail, in that order.
type MessageSummary struct {
	ID, ThreadID, FolderID  int64
	FolderIDs               []int64
	Subject, From, FromName string
	Snippet                 string
	To, Cc                  []string
	Date                    time.Time // when it arrived: what lists sort by and show
	SentAt                  time.Time // its Date header: what the message itself shows
	Flags                   []string
	HasAttachments          bool
	AuthResults             string
	Security                gomail.SecurityReport
	// ListMail is a list's mail sent through one of the user's addresses
	// with someone else's Reply-To (ADR 0052): Gmail files it in Sent, but
	// Sent does not show it while it is in the inbox too. GetThread sets it.
	ListMail bool
	// Via is set on mail SimpleLogin forwarded, as Godwit believes it (ADR
	// 0053): the alias and the real sender; From stays the reverse alias.
	Via *SimpleLoginVia `json:",omitempty"`
	// HasUnsubscribe is true when the message is not in junk or a local archive
	// and its stored List-Unsubscribe header holds a valid https, http, or mailto URI.
	HasUnsubscribe bool `json:",omitempty"`
}

// MessagePage is one page of a flat message list.
type MessagePage struct {
	Items      []MessageSummary
	NextCursor string
}

// Message is a fully loaded message. HTML is always sanitized. Truncated means
// HTML and Text hold only the start of the body; GetRawMessage has all of it.
type Message struct {
	MessageSummary
	ReplyTo             string
	HTML, Text          string
	Truncated           bool
	RemoteImagesBlocked int
	// TrackersBlocked counts the tracking pixels dropped from HTML, whatever
	// the remote images setting or the sender's trust.
	TrackersBlocked int
	// InJunk: one of the folders it shows in is junk, detected or given (even
	// where another folder holds the role), so its sender's images are never trusted.
	InJunk      bool
	Attachments []AttachmentInfo
	AuthResults string
	Security    gomail.SecurityReport
}

// AttachmentInfo describes one attachment; its bytes are fetched lazily.
type AttachmentInfo struct {
	ID                    int64
	Filename, ContentType string
	Size                  int
	Inline                bool
}

// Name is the file name the attachment is saved and opened under: its own,
// made safe by FileName, or "attachment" when the sender gave none. A
// forwarded message (message/rfc822) gets an .eml extension when its name
// lacks one, as senders often leave it unnamed or name it after the subject
// alone, and without one the system has no application to open it with (#942).
func (a AttachmentInfo) Name() string {
	switch strings.ToLower(a.ContentType) {
	case "message/rfc822", "message/global":
		name := FileName(a.Filename, "attachment")
		if !strings.HasSuffix(strings.ToLower(name), ".eml") {
			name += ".eml"
		}
		return name
	}
	return FileName(a.Filename, "attachment")
}

const msgCols = `m.id, m.thread_id, ` + shownFolder + `, m.subject, m.from_addr, m.snippet, m.to_addrs, m.cc_addrs, m.date, m.flags, m.has_attachments, m.auth_results, m.security_status, m.security_reason, m.security_scanned_at, ` + shownFolders + `, ` + listUnsubscribeCol + `, m.sent_at`

var msgColCount = strings.Count(msgCols, ",") + 1

func explicitHeaderName(from string) string {
	a, err := gomail.ParseAddress(from)
	if err != nil {
		return ""
	}
	name := strings.TrimSpace(a.Name)
	if name != "" && !strings.EqualFold(name, a.Address) {
		return name
	}
	return ""
}

func scanSummary(r []any) MessageSummary {
	from := store.Str(r[4])
	authRes := store.Str(r[11])
	secStatus := store.Str(r[12])
	secReason := store.Str(r[13])
	secScanned := store.Int(r[14])
	var sec gomail.SecurityReport
	if secStatus != "" {
		sec = gomail.DBToSecurityReport(from, authRes, secStatus, secReason)
	} else if secScanned > 0 {
		sec = gomail.EvaluateSecurity(from, authRes)
	}
	hasUnsub := false
	if raw := store.Str(r[16]); raw != "" {
		hasUnsub = unsubscribeOf(raw, "", "").Method != ""
	}
	date := store.Int(r[8])
	sent := date // mail stored before sent_at: its date is the Date header's
	if r[17] != nil {
		sent = store.Int(r[17])
	}
	return MessageSummary{ID: store.Int(r[0]), ThreadID: store.Int(r[1]), FolderID: store.Int(r[2]),
		Subject: store.Str(r[3]), From: from, FromName: explicitHeaderName(from), Snippet: gomail.Snippet(store.Str(r[5])), // clean of what an older sync kept
		To: jsonList(store.Str(r[6])), Cc: jsonList(store.Str(r[7])), Date: time.Unix(date, 0), SentAt: time.Unix(sent, 0),
		Flags: strings.Fields(store.Str(r[9])), HasAttachments: store.Int(r[10]) != 0,
		AuthResults: authRes, Security: sec, FolderIDs: scanFolderIDs(r[15]), HasUnsubscribe: hasUnsub}
}

func (s *Service) addressBookNames(ctx context.Context, keys []string) (map[string]string, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	out := map[string]string{}
	for c := range slices.Chunk(keys, 200) {
		args := make([]any, len(c))
		for i, k := range c {
			args[i] = k
		}
		rows, err := s.db.Query(ctx, `SELECT e.addr_key, c.fn
			FROM address_book_emails e
			JOIN address_book_cards c ON c.id = e.card_id
			JOIN address_book_collections col ON col.id = c.collection_id AND col.enabled = 1
			JOIN address_books ab ON ab.id = col.address_book_id
			WHERE e.addr_key IN (`+placeholders(len(c))+`) AND c.fn <> '' AND `+s.accessScope(ctx).books("ab")+`
			ORDER BY `+abPriority+`, col.id ASC, c.href ASC`, args...)
		if err != nil {
			return nil, err
		}
		for _, r := range rows.Values {
			k := store.Str(r[0])
			if out[k] == "" {
				out[k] = store.Str(r[1])
			}
		}
	}
	return out, nil
}

func (s *Service) fillFromNames(ctx context.Context, items []MessageSummary) error {
	if err := s.clearBlockedUnsubscribe(ctx, items); err != nil {
		return err
	}
	if err := s.decorateSimpleLogin(ctx, items); err != nil { // SimpleLogin's reverse aliases as the people (ADR 0053)
		return err
	}
	if err := s.decorateAppleRelay(ctx, items); err != nil { // and Apple's relay addresses (ADR 0058)
		return err
	}
	var keys []string
	for i := range items {
		if items[i].FromName != "" {
			continue
		}
		if k := gomail.AddrKey(items[i].From); k != "" && !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	names, err := s.addressBookNames(ctx, keys)
	if err != nil {
		return err
	}
	for i := range items {
		if items[i].FromName == "" {
			items[i].FromName = names[gomail.AddrKey(items[i].From)]
		}
	}
	return nil
}

// scanFolderIDs reads a shownFolders column.
func scanFolderIDs(v any) []int64 {
	var out []int64
	for _, f := range strings.Split(store.Str(v), ",") {
		if id, err := strconv.ParseInt(f, 10, 64); err == nil {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out
}

func jsonList(s string) []string {
	var out []string
	_ = json.Unmarshal([]byte(s), &out)
	return out
}

func clampLimit(n int) int {
	if n <= 0 {
		return 50
	}
	return min(n, 200)
}

func encodeCursor(date, id int64) string {
	return base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf("%d:%d", date, id)))
}

// encodeViewCursor is a view page's cursor after p, by viewOrder's key.
func encodeViewCursor(p placedThread) string {
	return base64.RawURLEncoding.EncodeToString(fmt.Appendf(nil, "%d:%d:%d", p.due, p.date, p.id))
}

func decodeViewCursor(c string) (placedThread, error) {
	var p placedThread
	b, err := base64.RawURLEncoding.DecodeString(c)
	if err == nil {
		_, err = fmt.Sscanf(string(b), "%d:%d:%d", &p.due, &p.date, &p.id)
	}
	if err != nil {
		return p, fmt.Errorf("invalid cursor: %w", err)
	}
	return p, nil
}

func decodeCursor(c string) (date, id int64, err error) {
	b, err := base64.RawURLEncoding.DecodeString(c)
	if err == nil {
		d, i, ok := strings.Cut(string(b), ":")
		if ok {
			if date, err = strconv.ParseInt(d, 10, 64); err == nil {
				id, err = strconv.ParseInt(i, 10, 64)
			}
		} else {
			err = errors.New("no separator")
		}
	}
	if err != nil {
		return 0, 0, fmt.Errorf("invalid cursor: %w", err)
	}
	return date, id, nil
}

// notDeleted checks \Deleted through the messages_deleted partial index so
// queries filtering by notPurgedCond keep covering indexes on m without reading
// message rows (SQLite otherwise prefers dm's rowid lookup).
const notDeleted = `NOT EXISTS (SELECT 1 FROM messages dm INDEXED BY messages_deleted WHERE dm.account_id = m.account_id AND dm.id = m.id AND instr(dm.flags, '\Deleted') > 0)`

// notPurgedCond is the condition on messages alias m that no permanent delete
// of it waits (in its undo window or for the push) and it is not marked
// \Deleted on the server (unexpunged by another IMAP client): lists, searches
// and counts leave those out at once, before the server expunges them. They
// leave out a draft's server copy too (notServerDraft): the draft itself
// shows instead.
const notPurgedCond = "NOT " + mailsync.PurgeWaits + " AND " + notDeleted + " AND " + notServerDraft

// shownFolder is the one folder message alias m is reported in (ADR 0034) of
// those it shows in: the inbox, else another (lowest id), else All Mail. A
// folder condition asks shownIn, not this. Without a comma: msgColCount
// counts them.
const shownFolder = `(SELECT sl.folder_id FROM message_locations sl JOIN folders sf ON sf.id = sl.folder_id WHERE sl.message_id = m.id AND sl.shown
	ORDER BY (CASE sf.role WHEN 'inbox' THEN 0 WHEN 'all' THEN 2 ELSE 1 END << 40) + sl.folder_id LIMIT 1)`

// shownFolders is every folder message alias m shows in, as scanFolderIDs
// reads it. Without a comma, as shownFolder.
const shownFolders = `(SELECT group_concat(sl.folder_id) FROM message_locations sl WHERE sl.message_id = m.id AND sl.shown)`

// messageWithServerLocation returns the message even without a server location.
// On Gmail any of its folders serves a read (ADR 0034). Bind the ID on both
// sides: SQLite otherwise materializes the join for every message.
const messageWithServerLocation = `FROM messages m
	LEFT JOIN (message_locations l JOIN folders f ON f.id = l.folder_id)
		ON l.message_id = ?1 AND l.server_ref IS NOT NULL
	WHERE m.id = ?1`

// shownIn is the condition that message alias m shows in one of folders, a
// parenthesized SQL list or subquery of folder IDs.
func shownIn(folders string) string {
	return "EXISTS (SELECT 1 FROM message_locations l WHERE l.message_id = m.id AND l.shown AND l.folder_id IN " + folders + ")"
}

// viewCond returns a SQL condition on messages alias m selecting the view.
func viewCond(v View) (string, []any, error) {
	cond, args, err := viewOnlyCond(v)
	if err != nil {
		return "", nil, err
	}
	return cond + " AND " + notPurgedCond, args, nil
}

// viewOnlyCond is viewCond counting mail being purged too.
func viewOnlyCond(v View) (string, []any, error) {
	set := 0
	for _, on := range []bool{v.FolderID != 0, v.Unified != "", v.LabelID != 0} {
		if on {
			set++
		}
	}
	switch {
	case set != 1:
	case v.LabelID != 0:
		if v.AccountID != 0 {
			return `m.account_id = ? AND ` + labelViewCond, []any{v.AccountID, v.LabelID}, nil
		}
		return labelViewCond, []any{v.LabelID}, nil
	case v.Unified == "inbox" && v.FolderID == 0:
		return shownIn("(SELECT id FROM folders WHERE role = 'inbox')"), nil, nil
	case v.Unified == "starred" && v.FolderID == 0:
		return `instr(m.flags, '\Flagged') > 0`, nil, nil
	case strings.HasPrefix(v.Unified, "starred:") && v.FolderID == 0:
		accID, err := strconv.ParseInt(strings.TrimPrefix(v.Unified, "starred:"), 10, 64)
		if err != nil {
			return "", nil, fmt.Errorf("invalid starred account view: %w", err)
		}
		return `m.account_id = ? AND instr(m.flags, '\Flagged') > 0`, []any{accID}, nil
	case strings.HasPrefix(v.Unified, "label:") && v.FolderID == 0:
		parts := strings.Split(strings.TrimPrefix(v.Unified, "label:"), ":")
		if len(parts) == 2 {
			accID, err1 := strconv.ParseInt(parts[0], 10, 64)
			labelID, err2 := strconv.ParseInt(parts[1], 10, 64)
			if err1 == nil && err2 == nil {
				return `m.account_id = ? AND ` + labelViewCond, []any{accID, labelID}, nil
			}
		}
		return "", nil, errors.New("invalid account label view")
	case v.Unified == "" && v.FolderID != 0:
		return shownIn("(?)"), []any{v.FolderID}, nil
	}
	return "", nil, errors.New("view needs exactly one of FolderID, Unified (inbox, starred) or LabelID")
}

// ListMessages lists the view's messages as flat rows, newest first.
func (s *Service) ListMessages(ctx context.Context, v View, cursor string, limit int) (MessagePage, error) {
	q, err := s.listCond(ctx, v)
	if err != nil {
		return MessagePage{}, err
	}
	cond, args := q.cond, q.args
	from, date, id := "messages m", "m.date", "m.id"
	if v.FolderID != 0 { // a folder pages by its locations' date, through their index
		from, date, id = "message_locations l JOIN messages m ON m.id = l.message_id", "l.date", "l.message_id"
		cond, args = "l.folder_id = ? AND l.shown = 1 AND "+notPurgedCond, []any{v.FolderID}
		extra, eargs, err := s.folderCond(ctx, v.FolderID)
		if err != nil {
			return MessagePage{}, err
		}
		if extra != "" {
			cond, args = cond+" AND "+extra, append(args, eargs...)
		}
	}
	if q.inbox != 0 { // an identity's mailbox pages by its inbox's locations, as the inbox does
		from, date, id = "message_locations l JOIN messages m ON m.id = l.message_id", "l.date", "l.message_id"
		cond, args = "l.folder_id = ? AND l.shown = 1 AND "+cond, append([]any{q.inbox}, args...)
	}
	sc := s.accessScope(ctx)
	cond += " AND " + sc.messages("m") + " AND " + sc.folder(v.FolderID)
	if cursor != "" {
		d, i, err := decodeCursor(cursor)
		if err != nil {
			return MessagePage{}, err
		}
		cond += " AND (" + date + " < ? OR (" + date + " = ? AND " + id + " < ?))"
		args = append(args, d, d, i)
	}
	limit = clampLimit(limit)
	rows, err := s.db.Query(ctx, "SELECT "+msgCols+" FROM "+from+" WHERE "+cond+" ORDER BY "+date+" DESC, "+id+" DESC LIMIT ?", append(args, limit+1)...)
	if err != nil {
		return MessagePage{}, err
	}
	var page MessagePage
	for _, r := range rows.Values {
		m := scanSummary(r)
		if v.FolderID != 0 {
			m.FolderID = v.FolderID
		}
		page.Items = append(page.Items, m)
	}
	if len(page.Items) > limit {
		page.Items = page.Items[:limit]
		last := page.Items[limit-1]
		page.NextCursor = encodeCursor(last.Date.Unix(), last.ID)
	}
	if err := s.fillFromNames(ctx, page.Items); err != nil {
		return MessagePage{}, err
	}
	return page, nil
}

// SearchQuery is a search: free text ANDed with the filters set. Zero
// fields filter nothing; AccountID 0 is every account.
type SearchQuery struct {
	AccountID      int64
	Text           string
	From           string    // a substring of the From header, any case
	FromAddr       string    // the From header's address exactly, any case: one contact's mail
	Since, Until   time.Time // the date from Since, before Until
	HasAttachments bool
	LabelID        int64 // mail with this label on
	Unread         *bool // true for unread (\Seen absent), false for read (\Seen present)
	Starred        *bool // true for starred (\Flagged present), false for unstarred
	// MessageID is the RFC 5322 Message-ID, exactly, with or without its
	// angle brackets (NormalizeMessageID): one message, in each account
	// that has it.
	MessageID string

	fromHeaders []string // the stored From headers of FromAddr (withSenders)
}

// Filtered reports whether a filter beyond the account is set: such a query
// needs no text.
func (q SearchQuery) Filtered() bool {
	return strings.TrimSpace(q.From) != "" || strings.TrimSpace(q.FromAddr) != "" || !q.Since.IsZero() || !q.Until.IsZero() || q.HasAttachments || q.LabelID != 0 || q.Unread != nil || q.Starred != nil || NormalizeMessageID(q.MessageID) != ""
}

// Search finds synced messages; accountID 0 searches every account.
func (s *Service) Search(ctx context.Context, accountID int64, query string, limit int) ([]MessageSummary, error) {
	return s.SearchWith(ctx, SearchQuery{AccountID: accountID, Text: query}, limit)
}

// likeArg is a LIKE pattern matching s anywhere, its wildcards literal.
func likeArg(s string) string {
	return "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(s) + "%"
}

// SearchWith finds synced messages matching q, newest first. A query with
// neither text nor a filter finds nothing.
//
// Text that is one Message-ID in angle brackets, as a header shows it
// (<id@host>), finds that message (MessageID) instead: there is no search
// syntax, but a pasted Message-ID is never meant as words.
func (s *Service) SearchWith(ctx context.Context, q SearchQuery, limit int) ([]MessageSummary, error) {
	if mid, ok := bracketedMessageID(q.Text); ok && q.MessageID == "" {
		q.Text, q.MessageID = "", mid
	}
	if strings.TrimSpace(q.Text) == "" && !q.Filtered() {
		return nil, nil
	}
	q, err := s.withSenders(ctx, q)
	if err != nil {
		return nil, err
	}
	cond, args := searchText(q.Text)
	fcond, fargs := searchFilter(q)
	return s.searchMessages(ctx, cond+" AND "+fcond, append(args, fargs...), limit)
}

// fromHeadersSQL lists the stored From headers matching the condition
// that follows it, on from_addr only. A LIKE '%…%' has no index range, so it
// scans messages_from rather than the message rows.
const fromHeadersSQL = "SELECT DISTINCT from_addr FROM messages WHERE "

// withSenders resolves q.FromAddr to the From headers stored for it, as
// AddrKey reads them: SQLite folds only ASCII case, and a header may quote
// its local part ("a b"@x) or wrap it in a display name.
func (s *Service) withSenders(ctx context.Context, q SearchQuery) (SearchQuery, error) {
	key := strings.ToLower(strings.TrimSpace(q.FromAddr))
	if key == "" {
		return q, nil
	}
	cond, args := "1", []any(nil)
	if at := strings.LastIndexByte(key, '@'); at >= 0 && strings.IndexFunc(key[at:], func(r rune) bool { return r >= utf8.RuneSelf }) < 0 {
		cond, args = `from_addr LIKE ? ESCAPE '\'`, []any{likeArg(key[at:])} // narrowed by an ASCII domain, which LIKE folds
	}
	rows, err := s.db.Query(ctx, fromHeadersSQL+cond, args...)
	if err != nil {
		return q, err
	}
	q.fromHeaders = []string{}
	for _, r := range rows.Values {
		if h := store.Str(r[0]); gomail.AddrKey(h) == key {
			q.fromHeaders = append(q.fromHeaders, h)
		}
	}
	return q, nil
}

// searchMessages lists the messages (alias m) matching cond, newest first.
func (s *Service) searchMessages(ctx context.Context, cond string, args []any, limit int) ([]MessageSummary, error) {
	rows, err := s.db.Query(ctx, "SELECT "+msgCols+" FROM messages m WHERE ("+cond+") AND "+s.accessScope(ctx).messages("m")+" ORDER BY m.date DESC, m.id DESC LIMIT ?",
		append(args, clampLimit(limit))...)
	if err != nil {
		return nil, err
	}
	out := make([]MessageSummary, 0, len(rows.Values))
	for _, r := range rows.Values {
		out = append(out, scanSummary(r))
	}
	if err := s.fillFromNames(ctx, out); err != nil {
		return nil, err
	}
	return out, nil
}

// searchText is the condition on messages alias m that text matches: "1"
// for blank text.
func searchText(text string) (string, []any) {
	query := strings.TrimSpace(text)
	cond, args := "1", []any(nil)
	switch {
	case query == "":
	case utf8.RuneCountInString(query) < 3:
		// ponytail: full scan; use a bigram index when mailboxes get large.
		like := likeArg(query)
		cond = `(m.subject LIKE ? ESCAPE '\' OR m.from_addr LIKE ? ESCAPE '\' OR ` + bodyText("m") + ` LIKE ? ESCAPE '\' OR m.id IN (SELECT ml.message_id FROM message_labels ml JOIN labels l ON l.id = ml.label_id WHERE ml.active = 1 AND (l.name LIKE ? ESCAPE '\' OR l.slug LIKE ? ESCAPE '\')))`
		args = []any{like, like, like, like, like}
	default:
		like := likeArg(query)
		cond = `(m.id IN (SELECT rowid FROM messages_fts WHERE messages_fts MATCH ?) OR m.id IN (SELECT ml.message_id FROM message_labels ml JOIN labels l ON l.id = ml.label_id WHERE ml.active = 1 AND (l.name LIKE ? ESCAPE '\' OR l.slug LIKE ? ESCAPE '\')))`
		args = []any{`"` + strings.ReplaceAll(query, `"`, `""`) + `"`, like, like}
	}
	return cond, args
}

// searchFilter is the condition on messages alias m for q's account and
// filters, its text aside; mail being purged is left out.
func searchFilter(q SearchQuery) (string, []any) {
	cond, args := notPurgedCond, []any(nil)
	if q.AccountID != 0 {
		cond += " AND m.account_id = ?"
		args = append(args, q.AccountID)
	}
	// shortcut: all-accounts filters without text scan every message (no (date) index); add one if 100k-mail stores get slow.
	if from := strings.TrimSpace(q.From); from != "" {
		cond += ` AND m.from_addr LIKE ? ESCAPE '\'`
		args = append(args, likeArg(from))
	}
	if strings.TrimSpace(q.FromAddr) != "" { // resolved by withSenders: none stored matches nothing
		cond += " AND m.from_addr IN (SELECT value FROM json_each(?))"
		b, _ := json.Marshal(q.fromHeaders)
		args = append(args, string(b))
	}
	if !q.Since.IsZero() {
		cond += " AND m.date >= ?"
		args = append(args, q.Since.Unix())
	}
	if !q.Until.IsZero() {
		cond += " AND m.date < ?"
		args = append(args, q.Until.Unix())
	}
	if q.HasAttachments {
		cond += " AND m.has_attachments = 1" // as the list's paperclip: inline parts count
	}
	if q.LabelID != 0 {
		cond += " AND " + labelCond
		args = append(args, q.LabelID)
	}
	if q.Unread != nil {
		if *q.Unread {
			cond += ` AND instr(m.flags, '\Seen') = 0`
		} else {
			cond += ` AND instr(m.flags, '\Seen') > 0`
		}
	}
	if mid := NormalizeMessageID(q.MessageID); mid != "" {
		cond += " AND " + messageIDCond
		args = append(args, mid)
	}
	if q.Starred != nil {
		if *q.Starred {
			cond += ` AND instr(m.flags, '\Flagged') > 0`
		} else {
			cond += ` AND instr(m.flags, '\Flagged') = 0`
		}
	}
	return cond, args
}

// RebuildSearchIndex recreates the full-text index from the messages table in
// one transaction, repairing an index that drifted or was damaged.
func (s *Service) RebuildSearchIndex(ctx context.Context) error {
	_, err := s.db.Transaction(ctx, []sqlite.Statement{
		{SQL: "DELETE FROM messages_fts"},
		{SQL: "INSERT INTO messages_fts(rowid, subject, from_addr, body) SELECT id, subject, from_addr, " + bodyText("messages") + " FROM messages"},
	})
	return err
}

// MessageExists says whether message id is still stored: a row lookup, nothing loaded.
func (s *Service) MessageExists(ctx context.Context, id int64) (bool, error) {
	id, err := s.resolveID(ctx, id)
	if err != nil {
		return false, err
	}
	rows, err := s.db.Query(ctx, "SELECT 1 FROM messages WHERE id = ?", id)
	if err != nil {
		return false, err
	}
	return len(rows.Values) > 0, nil
}

// StoredHTML is message id's HTML body as synced, unsanitized; "" when it
// has none. It needs no connection, unlike GetRawMessage.
func (s *Service) StoredHTML(ctx context.Context, id int64) (string, error) {
	id, err := s.resolveID(ctx, id)
	if err != nil {
		return "", err
	}
	rows, err := s.db.Query(ctx, "SELECT "+bodyHTML("messages")+" FROM messages WHERE id = ?", id)
	if err != nil {
		return "", err
	}
	if len(rows.Values) == 0 {
		return "", fmt.Errorf("message %d not found", id)
	}
	return store.BodyString(rows.Values[0][0]), nil
}

// GetMessage returns the message with sanitized HTML. Inline images are
// downloaded first if needed and embedded.
func (s *Service) GetMessage(ctx context.Context, id int64, loadRemoteImages bool) (Message, error) {
	return s.readMessage(ctx, id, loadRemoteImages, false)
}

// GetMessageLazyImages is GetMessage without touching the network: an inline
// image keeps its src as cid:<id>, for InlineImages to fill in, so the reader
// shows the body before its images have downloaded.
func (s *Service) GetMessageLazyImages(ctx context.Context, id int64, loadRemoteImages bool) (Message, error) {
	return s.readMessage(ctx, id, loadRemoteImages, true)
}

// InlineImage is a message body's inline image cached on disk.
type InlineImage struct {
	CID         string
	Path        string
	ContentType string
	Err         error `json:"-"`
}

// StreamError returns the mid-stream failure, if any.
func (i InlineImage) StreamError() error { return i.Err }

type inlineImageRef struct {
	attID       int64
	cid         string
	contentType string
}

func (s *Service) inlineImageRefs(ctx context.Context, id int64) ([]inlineImageRef, error) {
	id, err := s.resolveID(ctx, id)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query(ctx, "SELECT "+bodyHTML("messages")+" FROM messages WHERE id = ?", id)
	if err != nil {
		return nil, err
	}
	if len(rows.Values) == 0 {
		return nil, fmt.Errorf("message %d not found", id)
	}
	raw := store.BodyString(rows.Values[0][0])
	ar, err := s.db.Query(ctx, "SELECT id, content_type, content_id, filename FROM attachments WHERE message_id = ? ORDER BY id", id)
	if err != nil {
		return nil, err
	}
	ids := map[string]bool{}
	for _, a := range ar.Values {
		ids[store.Str(a[2])] = true
	}
	refs := sync.OnceValue(func() []string { return gomail.CIDs(raw) })
	var out []inlineImageRef
	for _, a := range ar.Values {
		contentType := inlineImageType(store.Str(a[1]), store.Str(a[3]))
		if cid := inlineCID(raw, store.Str(a[2]), contentType, refs, ids); cid != "" {
			out = append(out, inlineImageRef{attID: store.Int(a[0]), cid: cid, contentType: contentType})
		}
	}
	return out, nil
}

// InlineImages calls each with the inline images message id's body shows,
// downloading the missing ones in turn over one connection: the
// InlineImagesStream the interface reads over the Local API, its files read
// in process. One that cannot be had is left out, so its image stays
// blocked; the error is for the database or an ended ctx.
func (s *Service) InlineImages(ctx context.Context, id int64, each func(cid string, a gomail.Attachment)) error {
	ch, err := s.InlineImagesStream(ctx, id)
	if err != nil {
		return err
	}
	for it := range ch {
		if it.Err != nil {
			return it.Err
		}
		if data, err := os.ReadFile(it.Path); err == nil {
			each(it.CID, gomail.Attachment{Data: data, ContentType: it.ContentType})
		}
	}
	return ctx.Err()
}

// InlineImagesStream streams the cached disk paths of message id's inline body
// images over one connection. Images that cannot be downloaded are skipped;
// database or context failures fail the call or stream.
func (s *Service) InlineImagesStream(ctx context.Context, id int64) (<-chan InlineImage, error) {
	fctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return nil, err
	}
	items, err := s.inlineImageRefs(fctx, id)
	if err != nil {
		end()
		return nil, err
	}
	ch := make(chan InlineImage, 16)
	fetcher := &attachmentFetcher{s: s, ctx: fctx, end: end}
	go func() {
		defer close(ch)
		defer fetcher.close()
		for _, it := range items {
			path, _, err := fetcher.get(it.attID)
			if err != nil {
				if fctx.Err() != nil {
					if ctx.Err() != nil {
						sendStreamFinal(fctx, ch, InlineImage{Err: ctx.Err()})
					}
					return
				}
				continue
			}
			if _, err := os.Stat(path); err == nil {
				if !sendStream(fctx, ch, InlineImage{CID: it.cid, Path: path, ContentType: it.contentType}) {
					return
				}
			}
		}
	}()
	return ch, nil
}

// inlineImageType is the image type an attachment of contentType and filename
// shows as inline: contentType itself, or for application/octet-stream with a
// raster image filename the type the name gives. Alibaba Mail's web client sends
// pasted screenshots that way (#1194). The bytes are checked when the image
// shows (imagefetch.Config), so a misnamed file still shows nothing.
func inlineImageType(contentType, filename string) string {
	if !strings.EqualFold(contentType, "application/octet-stream") {
		return contentType
	}
	switch strings.ToLower(path.Ext(filename)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	}
	return contentType
}

// inlineCID returns cid as the body raw spells it when raw shows that attachment
// as an inline image, else "". Case is ignored: DavMail upper-cases the
// Content-ID in BODYSTRUCTURE, so only the body keeps its real spelling. The
// case-blind match looks only at refs, the body's cid: image references
// (gomail.CIDs). ids holds every Content-ID of the message: a spelling one of
// them matches exactly is that attachment's, never another's by case.
func inlineCID(raw, cid, contentType string, refs func() []string, ids map[string]bool) string {
	if raw == "" || cid == "" || !strings.HasPrefix(contentType, "image/") {
		return ""
	}
	if strings.Contains(raw, cid) {
		return cid
	}
	for _, r := range refs() {
		if strings.EqualFold(r, cid) && !ids[r] {
			return r
		}
	}
	return ""
}

func (s *Service) readMessage(ctx context.Context, id int64, loadRemoteImages, lazy bool) (Message, error) {
	id, err := s.resolveID(ctx, id)
	if err != nil {
		return Message{}, err
	}
	rows, err := s.db.Query(ctx, "SELECT "+msgCols+", m.reply_to, "+bodyText("m")+", "+bodyHTML("m")+", m.body_truncated, "+msgInJunk+" FROM messages m WHERE m.id = ?", id)
	if err != nil {
		return Message{}, err
	}
	if len(rows.Values) == 0 {
		return Message{}, fmt.Errorf("message %d not found", id)
	}
	r := rows.Values[0]
	summaries := []MessageSummary{scanSummary(r)}
	if err := s.fillFromNames(ctx, summaries); err != nil {
		return Message{}, err
	}
	summary := summaries[0]
	msg := Message{MessageSummary: summary, ReplyTo: store.Str(r[msgColCount]), Text: store.BodyString(r[msgColCount+1]), Truncated: store.Int(r[msgColCount+3]) != 0, InJunk: store.Int(r[msgColCount+4]) != 0, AuthResults: summary.AuthResults, Security: summary.Security}
	raw := store.BodyString(r[msgColCount+2])
	ar, err := s.db.Query(ctx, "SELECT id, filename, content_type, size, inline, content_id FROM attachments WHERE message_id = ? ORDER BY id", id)
	if err != nil {
		return Message{}, err
	}
	inline := map[string]gomail.Attachment{}
	refs := sync.OnceValue(func() []string { return gomail.CIDs(raw) })
	for _, a := range ar.Values {
		info := AttachmentInfo{ID: store.Int(a[0]), Filename: store.Str(a[1]), ContentType: store.Str(a[2]),
			Size: int(store.Int(a[3])), Inline: store.Int(a[4]) != 0}
		msg.Attachments = append(msg.Attachments, info)
		// nil ids: this only notes which cids show, so a case match landing on another's is harmless
		if cid := inlineCID(raw, store.Str(a[5]), inlineImageType(info.ContentType, info.Filename), refs, nil); lazy && cid != "" {
			inline[cid] = gomail.Attachment{}
		}
	}
	if lazy {
		if raw != "" {
			msg.HTML, msg.RemoteImagesBlocked, msg.TrackersBlocked = gomail.SanitizeLazy(raw, inline, loadRemoteImages)
		}
		return msg, nil
	}
	if err := s.InlineImages(ctx, id, func(cid string, a gomail.Attachment) { inline[cid] = a }); err != nil {
		return Message{}, err
	}
	if raw != "" {
		msg.HTML, msg.RemoteImagesBlocked, msg.TrackersBlocked = gomail.Sanitize(raw, inline, loadRemoteImages)
	}
	return msg, nil
}

// displayName is the From's name, or its address when it has none.
func displayName(from string) string {
	a, err := gomail.ParseAddress(from)
	switch {
	case err != nil:
		return from
	case a.Name != "":
		return a.Name
	}
	return a.Address
}

// Op is a queued local change that has not reached the server yet, or could not.
type Op struct {
	ID          int64
	Kind, State string // Kind: flags, move or purge. State: pending, awaiting_claim, conflict or failed
	Attempts    int
	LastError   string
}

// PendingOps lists the account's ops that are not done (or cancelled), oldest first.
func (s *Service) PendingOps(ctx context.Context, accountID int64) ([]Op, error) {
	ops, err := mailsync.ListOps(ctx, s.db, accountID)
	if err != nil {
		return nil, err
	}
	out := make([]Op, len(ops))
	for i, o := range ops {
		out[i] = Op(o)
	}
	return out, nil
}

type target struct {
	id, thread, folder int64
	flags              string
	from               string
	in                 []shownAt // where it shows, in shownFolder's order
}

// shownAt is a folder a message shows in and its rank in shownFolder's order:
// 0 the inbox, 1 another folder, 2 All Mail.
type shownAt struct {
	folder int64
	rank   int
}

// shownAts is the column of message alias m that scanShownAts reads.
const shownAts = `(SELECT group_concat(sl.folder_id || ':' || CASE sf.role WHEN 'inbox' THEN 0 WHEN 'all' THEN 2 ELSE 1 END, ' ')
	FROM message_locations sl JOIN folders sf ON sf.id = sl.folder_id WHERE sl.message_id = m.id AND sl.shown)`

func scanShownAts(v any) []shownAt {
	var out []shownAt
	for _, f := range strings.Fields(store.Str(v)) {
		id, rank, _ := strings.Cut(f, ":")
		folder, _ := strconv.ParseInt(id, 10, 64)
		r, _ := strconv.Atoi(rank)
		out = append(out, shownAt{folder, r})
	}
	slices.SortFunc(out, func(a, b shownAt) int { return cmp.Or(a.rank-b.rank, cmp.Compare(a.folder, b.folder)) })
	return out
}

// leaves is the folders a move of m to folder to takes it out of (ADR 0034),
// none when it stays where it is: for Trash or Junk (binned) every folder it
// shows in; else from, the folder of the view the move came from, when it
// shows there; else the inbox when it shows there; else every folder but All
// Mail, or All Mail when it shows nowhere else and not in to.
func (m target) leaves(from, to int64, binned bool) []int64 {
	var out []int64
	pick := func(keep func(shownAt) bool) {
		for _, l := range m.in {
			if l.folder != to && keep(l) {
				out = append(out, l.folder)
			}
		}
	}
	shows := func(keep func(shownAt) bool) bool { return slices.ContainsFunc(m.in, keep) }
	switch {
	case binned:
		pick(func(shownAt) bool { return true })
	case from != 0 && shows(func(l shownAt) bool { return l.folder == from }):
		pick(func(l shownAt) bool { return l.folder == from })
	case shows(func(l shownAt) bool { return l.rank == 0 }):
		pick(func(l shownAt) bool { return l.rank == 0 })
	default:
		pick(func(l shownAt) bool { return l.rank != 2 })
		if len(out) == 0 && !shows(func(l shownAt) bool { return l.folder == to }) {
			pick(func(shownAt) bool { return true })
		}
	}
	return out
}

// targets loads the messages, which must all exist and belong to one account.
func (s *Service) targets(ctx context.Context, ids []int64) (int64, []target, error) {
	ids, err := s.resolve(ctx, ids)
	if err != nil {
		return 0, nil, err
	}
	ids = slices.Compact(slices.Sorted(slices.Values(ids)))
	if len(ids) == 0 {
		return 0, nil, nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := s.db.Query(ctx, "SELECT m.id, m.account_id, m.thread_id, "+shownFolder+", m.flags, "+shownAts+" FROM messages m WHERE m.id IN ("+
		strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")+")", args...)
	if err != nil {
		return 0, nil, err
	}
	if len(rows.Values) != len(ids) {
		return 0, nil, errors.New("some of the messages do not exist")
	}
	acc := store.Int(rows.Values[0][1])
	out := make([]target, 0, len(ids))
	for _, r := range rows.Values {
		if store.Int(r[1]) != acc {
			return 0, nil, errors.New("the messages belong to different accounts")
		}
		out = append(out, target{id: store.Int(r[0]), thread: store.Int(r[2]), folder: store.Int(r[3]), flags: store.Str(r[4]), in: scanShownAts(r[5])})
	}
	return acc, out, nil
}

// apply commits a local change of ts and announces it.
func (s *Service) apply(ctx context.Context, accountID int64, ts []target, stmts []sqlite.Statement) error {
	if len(stmts) == 0 {
		return nil
	}
	if _, err := s.db.Transaction(ctx, stmts); err != nil {
		return err
	}
	var ids, tids []int64
	for _, m := range ts {
		ids = append(ids, m.id)
		if m.thread != 0 {
			tids = append(tids, m.thread)
		}
	}
	s.bus.Publish(events.Event{Type: events.MessagesChanged, AccountID: accountID, MessageIDs: ids,
		ThreadIDs: slices.Compact(slices.Sorted(slices.Values(tids)))})
	s.wakeForOps(ctx, accountID, s.clk().Now())
	s.wakeWorker(accountID)
	return nil
}

// checkFlag accepts IMAP flag atoms the user may set. \Deleted is refused: an
// expunge only goes through a purge op (DeleteForever, the purge policies).
func checkFlag(f string) error {
	atom := strings.TrimPrefix(f, `\`)
	if atom == "" || strings.EqualFold(f, `\Deleted`) || strings.EqualFold(f, `\Recent`) ||
		strings.ContainsFunc(atom, func(r rune) bool { return r <= ' ' || r >= 0x7f || strings.ContainsRune(`(){%*"\]`, r) }) {
		return fmt.Errorf("invalid flag %q", f)
	}
	return nil
}

// systemFlags maps lower-cased IMAP system flags to their canonical spelling.
var systemFlags = map[string]string{`\seen`: `\Seen`, `\answered`: `\Answered`, `\flagged`: `\Flagged`,
	`\deleted`: `\Deleted`, `\draft`: `\Draft`}

// flagSet canonicalises system flags and drops case-insensitive duplicates
// (IMAP flags are case-insensitive), keeping the first spelling.
func flagSet(fl []string) []string {
	var out []string
	for _, f := range fl {
		if c, ok := systemFlags[strings.ToLower(f)]; ok {
			f = c
		}
		if !slices.ContainsFunc(out, func(g string) bool { return strings.EqualFold(f, g) }) {
			out = append(out, f)
		}
	}
	return out
}

// SetMessageSecurity sets the user's classification of the messages: reason is
// manual_safe, manual_suspicious or manual_warning, stored under the status
// gomail.ManualSecurityStatus maps it to and kept from later scans; "" drops it
// and queues the messages for a fresh scan.
func (s *Service) SetMessageSecurity(ctx context.Context, messageIDs []int64, reason string) error {
	if len(messageIDs) == 0 {
		return nil
	}
	status, ok := gomail.ManualSecurityStatus(reason)
	if !ok && reason != "" {
		return fmt.Errorf("set message security: unknown classification %q", reason)
	}
	messageIDs, err := s.resolve(ctx, messageIDs)
	if err != nil {
		return err
	}
	for _, id := range messageIDs {
		var err error
		if reason == "" {
			_, err = s.db.Execute(ctx, "UPDATE messages SET security_status = NULL, security_reason = NULL, security_scanned_at = 0 WHERE id = ?", id)
		} else {
			_, err = s.db.Execute(ctx, "UPDATE messages SET security_status = ?, security_reason = ?, security_scanned_at = ? WHERE id = ?", status, reason, time.Now().Unix(), id)
		}
		if err != nil {
			return fmt.Errorf("set message security %d: %w", id, err)
		}
	}
	s.bus.Publish(events.Event{Type: events.MessagesChanged})
	return nil
}

// SetFlags adds then removes flags on the messages locally and queues the change
// for the server.
func (s *Service) SetFlags(ctx context.Context, ids []int64, add, remove []string) error {
	for _, f := range slices.Concat(add, remove) {
		if err := checkFlag(f); err != nil {
			return err
		}
	}
	add, remove = flagSet(add), flagSet(remove)
	if len(add)+len(remove) == 0 {
		return nil
	}
	s.editMu.Lock()
	defer s.editMu.Unlock()
	acc, ts, err := s.targets(ctx, ids)
	if err != nil {
		return err
	}
	stmts, err := flagWrites(acc, ts, add, remove)
	if err != nil {
		return err
	}
	return s.apply(ctx, acc, ts, stmts)
}

// flagWrites adds then removes the (canonical) flags on ts and queues the change.
func flagWrites(acc int64, ts []target, add, remove []string) ([]sqlite.Statement, error) {
	var stmts []sqlite.Statement
	for _, m := range ts {
		set := slices.DeleteFunc(flagSet(append(strings.Fields(m.flags), add...)), func(f string) bool {
			return slices.ContainsFunc(remove, func(r string) bool { return strings.EqualFold(f, r) })
		})
		slices.Sort(set)
		stmts = append(stmts,
			sqlite.Statement{SQL: "UPDATE messages SET flags = ? WHERE id = ?", Args: []any{strings.Join(set, " "), m.id}},
			mailsync.QueueFlags(acc, m.id, add, remove))
	}
	return stmts, nil
}

// Move moves the messages to folderID, which must belong to their account, as
// MoveFrom does from a view with no single folder. The local message IDs stay
// the same.
func (s *Service) Move(ctx context.Context, ids []int64, folderID int64) error {
	return s.MoveFrom(ctx, ids, 0, folderID)
}

// MoveFrom moves the messages to folderID, which must belong to their
// account, out of from, the folder of the view the move came from (0 for a
// view with no single folder). A message in several folders (Gmail) leaves
// only from; one not shown there leaves the inbox, else every folder but All
// Mail. A move to Trash or Junk takes it out of every folder. The local
// message IDs stay the same.
func (s *Service) MoveFrom(ctx context.Context, ids []int64, from, folderID int64) error {
	s.editMu.Lock()
	defer s.editMu.Unlock()
	rows, err := s.db.Query(ctx, "SELECT account_id FROM folders WHERE id = ?", folderID)
	if err != nil {
		return err
	}
	if len(rows.Values) == 0 {
		return fmt.Errorf("folder %d not found", folderID)
	}
	acc, ts, err := s.targets(ctx, ids)
	if err != nil {
		return err
	}
	if len(ts) > 0 && acc != store.Int(rows.Values[0][0]) {
		return errors.New("the folder belongs to another account")
	}
	return s.move(ctx, acc, ts, from, folderID)
}

// Delete moves the messages to their account's Trash; ones already there stay.
func (s *Service) Delete(ctx context.Context, ids []int64) error {
	return s.MoveToRole(ctx, ids, "trash")
}

// UndoPurgeWindow is how long a permanent delete waits before it is pushed, so
// that UndoPurge can take it back.
const UndoPurgeWindow = 10 * time.Second

// ErrPurgeTooLate is UndoPurge finding none of the messages still waiting:
// they are deleted for good, or being deleted.
var ErrPurgeTooLate = errors.New("cannot undo: messages already permanently deleted")

// DeleteForever queues a permanent delete of the messages in their account's
// Trash or Junk; ones elsewhere stay. They leave lists and counts at once, and
// the push waits UndoPurgeWindow for an UndoPurge. A move out of Trash/Junk
// before the push cancels it, and the fetch after the push drops the rows.
// In a local archive they and their originals are deleted at once, with no
// undo (ADR 0036). Called by a program (the full role) on other accounts, it
// is DeleteMail: held, protected mail kept (ADR 0071).
func (s *Service) DeleteForever(ctx context.Context, ids []int64) error {
	holds := false
	if byProgram(ctx) && len(ids) > 0 {
		var err error
		if ids, err = s.resolve(ctx, ids); err != nil { // a merged message's old ID
			return err
		}
		r, err := s.db.Query(ctx, "SELECT DISTINCT account_id FROM messages WHERE id IN ("+sqlList(ids)+")")
		if err != nil {
			return err
		}
		if len(r.Values) > 1 { // as targets refuses them, before choosing the hold by one of them
			return errors.New("the messages belong to different accounts")
		}
		if len(r.Values) > 0 {
			if holds, err = s.programHolds(ctx, store.Int(r.Values[0][0])); err != nil {
				return err
			}
		}
	}
	if holds { // as for the user, only mail in Trash or Junk
		r, err := s.db.Query(ctx, "SELECT DISTINCT l.message_id FROM message_locations l JOIN folders f ON f.id = l.folder_id WHERE l.shown = 1 AND f.role IN ('trash', 'junk') AND l.message_id IN ("+sqlList(ids)+")")
		if err != nil {
			return err
		}
		binned := make([]int64, len(r.Values))
		for i, v := range r.Values {
			binned[i] = store.Int(v[0])
		}
		if len(binned) == 0 {
			return nil
		}
		return s.programDelete(ctx, binned, "DeleteForever")
	}
	s.editMu.Lock()
	defer s.editMu.Unlock()
	acc, ts, err := s.targets(ctx, ids)
	if err != nil || len(ts) == 0 {
		return err
	}
	trash, _ := s.roleFolder(ctx, acc, "trash")
	junk, _ := s.roleFolder(ctx, acc, "junk")
	if trash == 0 && junk == 0 {
		return &ErrNoRoleFolder{Role: "trash"}
	}
	now := s.clk().Now()
	due := now.Add(UndoPurgeWindow)
	var purged []target
	var stmts []sqlite.Statement
	for _, m := range ts {
		role := ""
		if trash != 0 && m.folder == trash {
			role = "trash"
		} else if junk != 0 && m.folder == junk {
			role = "junk"
		} else {
			continue
		}
		purged = append(purged, m)
		stmts = append(stmts, mailsync.QueuePurgeNow(acc, m.id, m.folder, role, due))
	}
	local, err := s.localArchive(ctx, acc)
	if err != nil {
		return err
	}
	if local { // no server keeps a copy: deleted now, with no undo (ADR 0036)
		return s.deleteLocal(ctx, acc, purged)
	}
	if err := s.apply(ctx, acc, purged, stmts); err != nil {
		return err
	}
	s.wakeForOps(ctx, acc, now)
	return nil
}

// EmptyFolder permanently deletes every message in a trash or junk folder, as
// DeleteForever, and returns the IDs it queued for an UndoPurge; mail already
// being deleted is left to its own purge. On an error it returns those queued
// before it. A local archive's Trash is emptied at once, as DeleteForever
// does there, and the IDs are nil: nothing is left to undo. Called by a
// program on another account, its mail is held as DeleteMail holds it, and
// the IDs are nil: UndoCleanup takes it back.
func (s *Service) EmptyFolder(ctx context.Context, folderID int64) ([]int64, error) {
	if byProgram(ctx) {
		r, err := s.db.Query(ctx, "SELECT role, account_id FROM folders WHERE id = ?", folderID)
		if err != nil {
			return nil, err
		}
		if len(r.Values) == 0 {
			return nil, fmt.Errorf("folder %d not found", folderID)
		}
		if role := store.Str(r.Values[0][0]); role != "trash" && role != "junk" {
			return nil, fmt.Errorf("cannot empty folder with role %q", role)
		}
		holds, err := s.programHolds(ctx, store.Int(r.Values[0][1]))
		if err != nil {
			return nil, err
		}
		if holds { // mail held there keeps its date: shortening it would let a program skip the hold
			cs, err := s.pickMail(ctx, nil, &MailFilter{FolderID: folderID})
			if err != nil {
				return nil, err
			}
			ids := make([]int64, len(cs))
			for i, c := range cs {
				ids[i] = c.id
			}
			return nil, s.programDelete(ctx, ids, "EmptyFolder")
		}
	}
	s.editMu.Lock()
	defer s.editMu.Unlock()
	rows, err := s.db.Query(ctx, "SELECT account_id, role FROM folders WHERE id = ?", folderID)
	if err != nil {
		return nil, err
	}
	if len(rows.Values) == 0 {
		return nil, fmt.Errorf("folder %d not found", folderID)
	}
	acc := store.Int(rows.Values[0][0])
	role := store.Str(rows.Values[0][1])
	if role != "trash" && role != "junk" {
		return nil, fmt.Errorf("cannot empty folder with role %q", role)
	}
	now := s.clk().Now()
	due := now.Add(UndoPurgeWindow)
	// Mail held there (待删除, ADR 0071) goes with it, as soon as the rest.
	held, err := s.db.Execute(ctx, `UPDATE ops SET payload = json_set(payload, '$.due_at', ?) WHERE kind = 'purge' AND state = 'pending'
		AND account_id = ? AND src_folder_id = ? AND json_extract(payload, '$.due_at') > ?`, due.UnixMilli(), acc, folderID, due.UnixMilli())
	if err != nil {
		return nil, err
	}
	if held.Changes > 0 {
		defer s.wakeForOps(ctx, acc, now)
	}
	msgRows, err := s.db.Query(ctx, "SELECT m.id, m.thread_id FROM messages m WHERE "+shownIn("(?)")+" AND "+notPurgedCond, folderID)
	if err != nil || len(msgRows.Values) == 0 {
		return nil, err
	}
	ids := make([]int64, len(msgRows.Values))
	ts := make([]target, len(msgRows.Values))
	stmts := make([]sqlite.Statement, len(msgRows.Values))
	for i, r := range msgRows.Values {
		ids[i] = store.Int(r[0])
		ts[i] = target{id: ids[i], thread: store.Int(r[1]), folder: folderID}
		stmts[i] = mailsync.QueuePurgeNow(acc, ids[i], folderID, role, due)
	}
	if local, err := s.localArchive(ctx, acc); err != nil || local {
		if err == nil {
			err = s.deleteLocal(ctx, acc, ts)
		}
		return nil, err // nothing left to undo
	}
	defer s.wakeForOps(ctx, acc, now)
	const chunk = 200
	for i := 0; i < len(ts); i += chunk {
		end := min(i+chunk, len(ts))
		if err := s.apply(ctx, acc, ts[i:end], stmts[i:end]); err != nil {
			return ids[:i], err
		}
	}
	return ids, nil
}

// UndoPurge takes back DeleteForever and EmptyFolder for the messages: their
// permanent deletes still waiting are cancelled and they show again. gone counts
// those already deleted for good; when none was restored the error is
// ErrPurgeTooLate. A purge whose UID EXPUNGE is under way still completes, as
// with a rescue.
func (s *Service) UndoPurge(ctx context.Context, ids []int64) (gone int, err error) {
	s.editMu.Lock()
	defer s.editMu.Unlock()
	ids, err = s.resolve(ctx, ids)
	if err != nil {
		return 0, err
	}
	ids = slices.Compact(slices.Sorted(slices.Values(ids)))
	if len(ids) == 0 {
		return 0, nil
	}
	marks := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	cancel := mailsync.CancelPurges(ids...)
	res, err := s.db.Execute(ctx, cancel.SQL, cancel.Args...)
	if err != nil {
		return 0, err
	}
	if res.Changes == 0 {
		return 0, ErrPurgeTooLate
	}
	// What is left: rows the fetch has not dropped, of messages not expunged.
	rows, err := s.db.Query(ctx, `SELECT m.id, m.account_id, m.thread_id FROM messages m WHERE m.id IN (`+marks+`)
		AND NOT `+mailsync.Purged, args...)
	if err != nil {
		return 0, err
	}
	byAcc := map[int64]*events.Event{}
	for _, r := range rows.Values {
		acc := store.Int(r[1])
		ev := byAcc[acc]
		if ev == nil {
			ev = &events.Event{Type: events.MessagesChanged, AccountID: acc}
			byAcc[acc] = ev
		}
		ev.MessageIDs = append(ev.MessageIDs, store.Int(r[0]))
		if tid := store.Int(r[2]); tid != 0 {
			ev.ThreadIDs = append(ev.ThreadIDs, tid)
		}
	}
	for _, ev := range byAcc {
		ev.ThreadIDs = slices.Compact(slices.Sorted(slices.Values(ev.ThreadIDs)))
		s.bus.Publish(*ev)
	}
	return len(ids) - len(rows.Values), nil
}

// wakeForOps rearms the existing worker timer for the next durable undo deadline.
func (s *Service) wakeForOps(ctx context.Context, accountID int64, t time.Time) {
	next, err := mailsync.NextOpDue(ctx, s.db, accountID, t)
	if err != nil {
		return
	}
	s.wakeWorkerAt(accountID, wakeOps, next)
}

// MarkAllAsRead marks every unread message in view v as read. Returns the number of messages marked.
func (s *Service) MarkAllAsRead(ctx context.Context, v View) (int, error) {
	q, err := s.listCond(ctx, v)
	if err != nil {
		return 0, err
	}
	cond, args := q.cond, q.args
	rows, err := s.db.Query(ctx, "SELECT m.id, m.account_id FROM messages m WHERE "+cond+" AND instr(m.flags, '\\Seen') = 0", args...)
	if err != nil {
		return 0, err
	}
	if len(rows.Values) == 0 {
		return 0, nil
	}
	byAcc := map[int64][]int64{}
	for _, r := range rows.Values {
		id, acc := store.Int(r[0]), store.Int(r[1])
		byAcc[acc] = append(byAcc[acc], id)
	}
	total := 0
	const chunk = 200
	for _, ids := range byAcc {
		for i := 0; i < len(ids); i += chunk {
			end := min(i+chunk, len(ids))
			if err := s.SetFlags(ctx, ids[i:end], []string{`\Seen`}, nil); err != nil {
				return total, err
			}
			total += end - i
		}
	}
	return total, nil
}

// ErrNoRoleFolder is MoveToRole's error for an account without a folder of Role.
type ErrNoRoleFolder struct{ Role string }

func (e *ErrNoRoleFolder) Error() string { return "the account has no " + e.Role + " folder" }

// MoveToRole moves the messages to their account's folder of role (inbox,
// trash, junk or archive), as Move; ones already there stay. Archiving a
// message in the inbox takes it out of the inbox only, and marks the
// conversations as ArchiveMessages does.
func (s *Service) MoveToRole(ctx context.Context, ids []int64, role string) error {
	if role != "trash" && role != "junk" && role != "archive" && role != "inbox" {
		return fmt.Errorf("invalid role %q", role)
	}
	s.editMu.Lock()
	defer s.editMu.Unlock()
	acc, ts, err := s.targets(ctx, ids)
	if err != nil || len(ts) == 0 {
		return err
	}
	var folder int64
	moving := ts
	if role == "archive" {
		moving, folder, err = s.archiveTargets(ctx, acc, ts, 0)
		if err == nil {
			_, err = s.markNewestArchived(ctx, ts) // as ArchiveMessages; no undo to return them to
		}
	} else {
		folder, err = s.roleFolder(ctx, acc, role)
	}
	if err != nil {
		return err
	}
	return s.move(ctx, acc, moving, 0, folder)
}

// archiveTargets gives every archive entry point Gmail's remove-INBOX intent.
func (s *Service) archiveTargets(ctx context.Context, acc int64, ts []target, folder int64) ([]target, int64, error) {
	gmail, err := s.gmailAccount(ctx, acc)
	if err != nil {
		return nil, 0, err
	}
	if gmail {
		ts = slices.DeleteFunc(slices.Clone(ts), func(m target) bool {
			return !slices.ContainsFunc(m.in, func(l shownAt) bool { return l.rank == 0 })
		})
		// All Mail is only a MOVE shortcut; archive never adds a user label.
		folder, _, err = mailsync.RoleFolder(ctx, s.db, acc, "all")
		return ts, folder, err
	}
	if folder == 0 {
		folder, err = s.roleFolder(ctx, acc, "archive")
	}
	return ts, folder, err
}

func (s *Service) gmailAccount(ctx context.Context, acc int64) (bool, error) {
	if acc == 0 {
		return false, nil
	}
	r, err := s.db.Query(ctx, `SELECT features, provider = 'gmail' AND lower(recv_host) IN ('imap.gmail.com', 'imap.googlemail.com')
		AND recv_port = 993 AND recv_security = 'tls' FROM accounts WHERE id = ?`, acc)
	if err != nil {
		return false, err
	}
	if len(r.Values) == 0 {
		return false, ErrAccountNotFound
	}
	if d, ok := decodeFeatures(r.Values[0][0]); ok {
		return allMail(d), nil
	}
	if store.Int(r.Values[0][1]) != 0 { // the next sign-in records the rest
		_, err := s.execAccount(ctx, acc, "UPDATE accounts SET features = ? WHERE id = ?", encodeFeatures(backend.Description{Identity: backend.IdentityStable}), acc)
		return true, err
	}
	// Gmail always lists its [Gmail] or [Google Mail] system folders; a synced
	// account without one is plain IMAP and needs no login to archive.
	g, err := s.db.Query(ctx, `SELECT EXISTS (SELECT 1 FROM folders WHERE account_id = ? AND (name LIKE '[Gmail]%' OR name LIKE '[Google Mail]%')),
		EXISTS (SELECT 1 FROM folders WHERE account_id = ?)`, acc, acc)
	if err != nil {
		return false, err
	}
	if store.Int(g.Values[0][0]) == 0 && store.Int(g.Values[0][1]) != 0 {
		return false, nil
	}
	// An unknown legacy server must be identified before choosing archive semantics.
	recv, release, err := s.dialAccount(ctx, acc)
	if err != nil {
		return false, err
	}
	defer release()
	d, err := recv.Describe(ctx)
	return allMail(d), err
}

// allMail reports that archiving takes a message out of the inbox only
// (backend.FeatureAllMail). An account migrated from Gmail IMAP kept only
// its identity until its next sign-in.
func allMail(d backend.Description) bool {
	if d.Features == nil {
		return d.Identity == backend.IdentityStable
	}
	return d.Features[backend.FeatureAllMail].Level == backend.LevelSupported
}

// archiveUndoWrites restores Gmail's INBOX label without removing a user label.
func (s *Service) archiveUndoWrites(ctx context.Context, acc int64, ts []target, from, to int64) ([]sqlite.Statement, error) {
	gmail, err := s.gmailAccount(ctx, acc)
	if err != nil {
		return nil, err
	}
	if !gmail {
		binned, err := s.binned(ctx, acc, to)
		if err != nil {
			return nil, err
		}
		_, stmts := moveWrites(acc, ts, from, to, binned, s.clk().Now())
		return stmts, nil
	}
	var stmts []sqlite.Statement
	for _, m := range ts {
		restore, err := mailsync.QueueRestore(ctx, s.db, acc, m.id, to, from == 0)
		if err != nil {
			return nil, err
		}
		stmts = append(append(stmts, mailsync.ShowIn(m.id, to, []int64{})...), restore...)
	}
	return stmts, nil
}

// roleFolder is the account's folder of role (mailsync.RoleFolder).
func (s *Service) roleFolder(ctx context.Context, acc int64, role string) (int64, error) {
	id, _, err := mailsync.RoleFolder(ctx, s.db, acc, role)
	if err == nil && id == 0 {
		err = &ErrNoRoleFolder{Role: role}
	}
	return id, err
}

// move sets the desired folders of the messages and queues the moves out of
// the folders they leave (target.leaves, from the view's folder from); their
// server locations change only when the moves are pushed.
func (s *Service) move(ctx context.Context, accountID int64, ts []target, from, folderID int64) error {
	binned, err := s.binned(ctx, accountID, folderID)
	if err != nil {
		return err
	}
	if err := s.checkMoveSupported(ctx, accountID, ts, from, folderID, binned); err != nil {
		return err
	}
	moved, stmts := moveWrites(accountID, ts, from, folderID, binned, s.clk().Now())
	return s.apply(ctx, accountID, moved, stmts)
}

func (s *Service) checkMoveSupported(ctx context.Context, accountID int64, ts []target, from, folderID int64, binned bool) error {
	if accountID == 0 {
		return nil
	}
	r, err := s.db.Query(ctx, "SELECT recv_protocol FROM accounts WHERE id = ?", accountID)
	if err != nil || len(r.Values) == 0 || store.Str(r.Values[0][0]) != auth.GmailAPI {
		return err
	}
	fixed, err := s.db.Query(ctx, "SELECT id FROM folders WHERE account_id = ? AND server_ref IN ('SENT', 'DRAFT')", accountID)
	if err != nil || len(fixed.Values) == 0 {
		return err
	}
	isFixed := func(id int64) bool {
		return slices.ContainsFunc(fixed.Values, func(v []any) bool { return store.Int(v[0]) == id })
	}
	if isFixed(folderID) {
		return fmt.Errorf("unsupported: %s", i18n.TIn("en", "feature.reason."+gmailapi.ReasonSystemLabelsFixed))
	}
	if !binned {
		for _, m := range ts {
			if slices.ContainsFunc(m.leaves(from, folderID, false), isFixed) {
				return fmt.Errorf("unsupported: %s", i18n.TIn("en", "feature.reason."+gmailapi.ReasonSystemLabelsFixed))
			}
		}
	}
	return nil
}

// binned reports whether folder is the account's Trash or Junk.
func (s *Service) binned(ctx context.Context, accountID, folder int64) (bool, error) {
	if folder == 0 { // Gmail archive with All Mail hidden, not a missing Trash or Junk
		return false, nil
	}
	for _, role := range []string{"trash", "junk"} {
		id, _, err := mailsync.RoleFolder(ctx, s.db, accountID, role)
		if err != nil || id == folder {
			return err == nil, err
		}
	}
	return false, nil
}

// UndoArchiveWindow is the existing archive toast's undo window. Removing the
// last visible Gmail location waits this long so an undo still has a server UID.
const UndoArchiveWindow = 10 * time.Second

// moveWrites are move's statements and the messages they move. A move to
// Trash or Junk (binned) is one MOVE from the preferred folder. On an
// account with only an inbox the move is local: the inbox keeps its server
// location, hidden, so the next sync does not bring the message back.
func moveWrites(accountID int64, ts []target, from, folderID int64, binned bool, now time.Time) ([]target, []sqlite.Statement) {
	var moved []target
	var stmts []sqlite.Statement
	for _, m := range ts {
		out := m.leaves(from, folderID, binned)
		if len(out) == 0 {
			continue
		}
		moved = append(moved, m)
		hide := out
		if binned {
			hide, out = nil, out[:1]
		}
		stmts = append(append(stmts, mailsync.ShowIn(m.id, folderID, hide)...),
			// A rescue beats a purge queued before it (the move would otherwise wait for it).
			mailsync.CancelPurges(m.id))
		var due time.Time
		if folderID == 0 && len(m.in) == 1 && m.in[0].rank == 0 {
			due = now.Add(UndoArchiveWindow)
		}
		for _, src := range out {
			stmts = append(stmts, mailsync.QueueMove(accountID, m.id, src, folderID, due))
		}
	}
	return moved, stmts
}
