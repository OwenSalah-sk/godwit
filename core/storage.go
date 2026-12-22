package core

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/core/ai"
	"github.com/godwit-email/godwit/core/mailsync"
	"github.com/godwit-email/godwit/core/store"
)

// StorageReport is what takes an account's space on its server (ADR 0071),
// counted over the mail Godwit stores: until an analysis has imported all of
// it (Analysis.Done), the mail the sync range keeps.
type StorageReport struct {
	AccountID       int64
	Quota           *Quota // nil: the server reports none
	Messages        int
	Bytes           int64
	AttachmentBytes int64
	Folders         []FolderUsage     // in ListFolders' order
	Senders         []SenderUsage     // the most bytes first, at most storageTop
	Attachments     []AttachmentUsage // by kind, the most bytes first
	Largest         []LargeMessage    // at most storageTop
	Analysis        StorageAnalysis
	// HeldMessages and HeldBytes are the mail held to be deleted for good
	// (待删除, ADR 0071): still on the server, out of the counts above.
	HeldMessages int
	HeldBytes    int64
}

// Quota is the account's storage on its server, in bytes.
type Quota struct{ Used, Limit int64 }

// FolderUsage is one folder's mail, mail held to be deleted (in Trash) included.
// A Gmail message is in each of its labels.
type FolderUsage struct {
	FolderID        int64
	Name, Role      string
	Messages        int
	Bytes           int64
	AttachmentBytes int64
}

// SenderUsage is the mail from one address.
type SenderUsage struct {
	Address, Name string
	Messages      int
	Bytes         int64
}

// AttachmentUsage is the attachments of one kind: video, image, document,
// archive or other.
type AttachmentUsage struct {
	Kind            string
	Files, Messages int
	Bytes           int64
}

// LargeMessage is one of the account's largest messages.
type LargeMessage struct {
	ID          int64
	Subject     string
	From        string
	Date        time.Time
	Bytes       int64
	Attachments int
}

// StorageAnalysis is the import of all the account's mail: Running with the
// folder it is in and the messages imported so far, Done when one last
// completed (zero: never).
type StorageAnalysis struct {
	Running bool
	Folder  string
	Loaded  int
	Done    time.Time
}

const (
	storageTop        = 10
	storageQuotaFresh = 10 * time.Minute
)

// storageRun is one account's analysis in progress.
type storageRun struct {
	cancel context.CancelFunc
	folder string
	loaded int
}

type quotaRead struct {
	q  *Quota
	at time.Time
}

// storageState holds the analyses in progress and the quotas read lately.
type storageState struct {
	mu     sync.Mutex
	runs   map[int64]*storageRun
	quotas map[int64]quotaRead
}

// StorageUsage reports what takes the account's space. For the mcp role it
// counts only the mail in the access scope (ADR 0045) and gives no quota for
// an account given in part.
func (s *Service) StorageUsage(ctx context.Context, accountID int64) (StorageReport, error) {
	ctx, end, err := s.begin(ctx, accountID)
	if err != nil {
		return StorageReport{}, err
	}
	defer end()
	r := StorageReport{AccountID: accountID}
	// Before Done is read: an analysis ending meanwhile is still running here, never neither running nor done.
	s.storage.mu.Lock()
	if run := s.storage.runs[accountID]; run != nil {
		r.Analysis.Running, r.Analysis.Folder, r.Analysis.Loaded = true, run.folder, run.loaded
	}
	s.storage.mu.Unlock()
	sc := s.accessScope(ctx)
	rows, err := s.db.Query(ctx, "SELECT "+sc.in("id")+", storage_analyzed_at FROM accounts WHERE id = ? AND "+sc.accounts("id"), accountID)
	if err != nil {
		return StorageReport{}, err
	}
	if len(rows.Values) == 0 {
		return StorageReport{}, fmt.Errorf("account %d: %w", accountID, ErrAccountNotFound)
	}
	if t := store.Int(rows.Values[0][1]); t > 0 {
		r.Analysis.Done = time.Unix(t, 0)
	}
	whole := store.Int(rows.Values[0][0]) != 0
	inScope := notPurgedCond + " AND " + sc.messages("m") + " AND EXISTS (SELECT 1 FROM message_locations sl0 WHERE sl0.message_id = m.id AND sl0.shown = 1)"

	tot, err := s.db.Query(ctx, `SELECT count(*), COALESCE(sum(m.size), 0),
		COALESCE((SELECT sum(a.size) FROM attachments a JOIN messages m ON m.id = a.message_id WHERE m.account_id = ?1 AND `+inScope+`), 0)
		FROM messages m WHERE m.account_id = ?1 AND `+inScope, accountID)
	if err != nil {
		return StorageReport{}, err
	}
	r.Messages, r.Bytes, r.AttachmentBytes = int(store.Int(tot.Values[0][0])), store.Int(tot.Values[0][1]), store.Int(tot.Values[0][2])
	held, err := s.db.Query(ctx, "SELECT count(*), COALESCE(sum(m.size), 0) FROM messages m WHERE m.account_id = ? AND "+mailsync.PurgeWaits+" AND "+sc.messages("m"), accountID)
	if err != nil {
		return StorageReport{}, err
	}
	r.HeldMessages, r.HeldBytes = int(store.Int(held.Values[0][0])), store.Int(held.Values[0][1])

	folders, err := s.ListFolders(ctx, accountID)
	if err != nil {
		return StorageReport{}, err
	}
	frows, err := s.db.Query(ctx, `SELECT l.folder_id, count(*), COALESCE(sum(m.size), 0),
		COALESCE(sum((SELECT sum(a.size) FROM attachments a WHERE a.message_id = m.id)), 0)
		FROM message_locations l JOIN messages m ON m.id = l.message_id
		WHERE l.shown = 1 AND m.account_id = ? AND `+sc.messages("m")+` GROUP BY l.folder_id`, accountID) // held mail too: it is still in Trash on the server
	if err != nil {
		return StorageReport{}, err
	}
	byFolder := map[int64][]any{}
	for _, v := range frows.Values {
		byFolder[store.Int(v[0])] = v
	}
	for _, f := range folders {
		u := FolderUsage{FolderID: f.ID, Name: f.Name, Role: f.Role}
		if v := byFolder[f.ID]; v != nil {
			u.Messages, u.Bytes, u.AttachmentBytes = int(store.Int(v[1])), store.Int(v[2]), store.Int(v[3])
		}
		r.Folders = append(r.Folders, u)
	}

	srows, err := s.db.Query(ctx, `SELECT lower(`+bareAddr("m.from_addr")+`) AS addr, max(m.from_addr), count(*), COALESCE(sum(m.size), 0)
		FROM messages m WHERE m.account_id = ? AND COALESCE(m.from_addr, '') != '' AND `+inScope+`
		GROUP BY addr ORDER BY 4 DESC LIMIT ?`, accountID, storageTop)
	if err != nil {
		return StorageReport{}, err
	}
	for _, v := range srows.Values {
		name := displayName(store.Str(v[1]))
		if strings.EqualFold(name, store.Str(v[0])) {
			name = ""
		}
		r.Senders = append(r.Senders, SenderUsage{Address: store.Str(v[0]), Name: name, Messages: int(store.Int(v[2])), Bytes: store.Int(v[3])})
	}

	arows, err := s.db.Query(ctx, `SELECT lower(COALESCE(a.content_type, '')), lower(COALESCE(a.filename, '')), a.message_id, COALESCE(a.size, 0)
		FROM attachments a JOIN messages m ON m.id = a.message_id WHERE m.account_id = ? AND `+inScope, accountID)
	if err != nil {
		return StorageReport{}, err
	}
	kinds := map[string]*AttachmentUsage{}
	msgs := map[string]map[int64]bool{}
	for _, v := range arows.Values {
		k := attachmentKind(store.Str(v[0]), store.Str(v[1]))
		u := kinds[k]
		if u == nil {
			u, msgs[k] = &AttachmentUsage{Kind: k}, map[int64]bool{}
			kinds[k] = u
		}
		u.Files++
		u.Bytes += store.Int(v[3])
		msgs[k][store.Int(v[2])] = true
	}
	for _, k := range attachmentKinds {
		if u := kinds[k]; u != nil {
			u.Messages = len(msgs[k])
			r.Attachments = append(r.Attachments, *u)
		}
	}
	slices.SortStableFunc(r.Attachments, func(a, b AttachmentUsage) int { return cmp.Compare(b.Bytes, a.Bytes) })

	lrows, err := s.db.Query(ctx, `SELECT m.id, COALESCE(m.subject, ''), COALESCE(m.from_addr, ''), COALESCE(m.date, 0), COALESCE(m.size, 0),
		(SELECT count(*) FROM attachments a WHERE a.message_id = m.id AND NOT COALESCE(a.inline, 0))
		FROM messages m WHERE m.account_id = ? AND `+inScope+` ORDER BY m.size DESC, m.id LIMIT ?`, accountID, storageTop)
	if err != nil {
		return StorageReport{}, err
	}
	for _, v := range lrows.Values {
		r.Largest = append(r.Largest, LargeMessage{ID: store.Int(v[0]), Subject: store.Str(v[1]), From: displayName(store.Str(v[2])),
			Date: time.Unix(store.Int(v[3]), 0), Bytes: store.Int(v[4]), Attachments: int(store.Int(v[5]))})
	}

	if sc == nil || whole {
		r.Quota = s.storageQuota(ctx, accountID)
	}
	return r, nil
}

// storageQuota is the account's quota, read from its server at most every
// storageQuotaFresh; nil when the server reports none or cannot be reached.
func (s *Service) storageQuota(ctx context.Context, accountID int64) *Quota {
	s.storage.mu.Lock()
	read, ok := s.storage.quotas[accountID]
	s.storage.mu.Unlock()
	if ok && time.Since(read.at) < storageQuotaFresh {
		return read.q
	}
	recv, release, err := s.dialAccount(ctx, accountID)
	if err != nil {
		if errors.Is(err, ErrLocalArchive) {
			s.keepQuota(accountID, nil)
		}
		return nil // unreachable now: ask again next time
	}
	defer release()
	return s.readQuota(ctx, accountID, recv)
}

// readQuota reads the account's quota on recv, a session already signed
// in, and keeps it for storageQuota and Quotas.
func (s *Service) readQuota(ctx context.Context, accountID int64, recv backend.Receiver) *Quota {
	var q *Quota
	if qr, ok := recv.(backend.QuotaReader); ok {
		if got, err := qr.Quota(ctx); err == nil {
			q = &Quota{Used: got.Used, Limit: got.Limit}
		} else if !errors.Is(err, backend.ErrUnsupported) {
			slog.Info("could not read the account's quota", "account", accountID, "err", err)
		}
	}
	s.keepQuota(accountID, q)
	return q
}

func (s *Service) keepQuota(accountID int64, q *Quota) {
	s.storage.mu.Lock()
	defer s.storage.mu.Unlock()
	if s.storage.quotas == nil {
		s.storage.quotas = map[int64]quotaRead{}
	}
	s.storage.quotas[accountID] = quotaRead{q, time.Now()}
}

// quotaStale says whether the account's quota is due to be read again.
func (s *Service) quotaStale(accountID int64) bool {
	s.storage.mu.Lock()
	defer s.storage.mu.Unlock()
	read, ok := s.storage.quotas[accountID]
	return !ok || time.Since(read.at) >= storageQuotaFresh
}

// Quotas are the quotas of the accounts whose servers report one, as last
// read (a sync round reads them, at most every storageQuotaFresh): it asks
// no server, for 邮箱快满了 over the mail list. Godwit's own interface only.
func (s *Service) Quotas(ctx context.Context) (map[int64]Quota, error) {
	s.storage.mu.Lock()
	defer s.storage.mu.Unlock()
	out := map[int64]Quota{}
	for id, r := range s.storage.quotas {
		if r.q != nil && r.q.Limit > 0 {
			out[id] = *r.q
		}
	}
	return out, nil
}

// StartStorageAnalysis imports, in the background, all of the account's mail
// that the sync range left out, folder by folder as LoadOlder does, so the
// report counts every message on the server. A second start while one runs
// does nothing. StorageUsage reports its progress.
func (s *Service) StartStorageAnalysis(ctx context.Context, accountID int64) error {
	acc, err := s.account(ctx, accountID)
	if err != nil {
		return err
	}
	folders, err := s.ListFolders(ctx, accountID)
	if err != nil {
		return err
	}
	s.storage.mu.Lock()
	defer s.storage.mu.Unlock()
	if s.storage.runs[accountID] != nil {
		return nil
	}
	bg, end, err := s.begin(context.WithoutCancel(ctx), accountID)
	if err != nil {
		return err
	}
	bg, cancel := context.WithCancel(bg)
	run := &storageRun{cancel: cancel}
	if s.storage.runs == nil {
		s.storage.runs = map[int64]*storageRun{}
	}
	s.storage.runs[accountID] = run
	go func() {
		defer end()
		// Recorded before the run goes, so a report never shows it neither running nor done.
		if s.analyze(bg, acc, folders, run) {
			if _, err := s.execAccount(context.WithoutCancel(bg), accountID, "UPDATE accounts SET storage_analyzed_at = ? WHERE id = ?", time.Now().Unix(), accountID); err != nil {
				slog.Warn("could not record the storage analysis", "account", accountID, "err", err)
			}
		}
		s.storage.mu.Lock()
		delete(s.storage.runs, accountID)
		s.storage.mu.Unlock()
		cancel()
	}()
	return nil
}

// analyze loads every folder's older mail until the server has no more;
// false when it stopped first or a folder could not be loaded.
func (s *Service) analyze(ctx context.Context, acc Account, folders []Folder, run *storageRun) bool {
	if acc.Kind == KindLocalArchive || acc.Receiving.Protocol == "pop3" { // all their mail is here already
		return true
	}
	complete := true
	for _, f := range folders {
		s.storage.mu.Lock()
		run.folder = f.Name
		s.storage.mu.Unlock()
		for {
			before := s.storedCount(ctx, acc.ID)
			more, err := s.LoadOlder(ctx, f.ID)
			if ctx.Err() != nil {
				return false
			}
			if err != nil { // its older mail is not here: the analysis is not done, the next one tries again
				complete = false
				if !errors.Is(err, ErrNotSynced) {
					slog.Info("storage analysis: a folder could not be loaded", "account", acc.ID, "folder", f.ID, "err", err)
				}
				break
			}
			s.storage.mu.Lock()
			run.loaded += max(0, s.storedCount(ctx, acc.ID)-before)
			s.storage.mu.Unlock()
			if !more {
				break
			}
		}
	}
	return complete
}

func (s *Service) storedCount(ctx context.Context, accountID int64) int {
	rows, err := s.db.Query(ctx, "SELECT count(*) FROM messages WHERE account_id = ?", accountID)
	if err != nil || len(rows.Values) == 0 {
		return 0
	}
	return int(store.Int(rows.Values[0][0]))
}

// StopStorageAnalysis stops the account's analysis; what it imported stays.
func (s *Service) StopStorageAnalysis(ctx context.Context, accountID int64) error {
	s.storage.mu.Lock()
	run := s.storage.runs[accountID]
	s.storage.mu.Unlock()
	if run != nil {
		run.cancel()
	}
	return nil
}

var attachmentKinds = []string{"video", "image", "document", "archive", "other"}

// attachmentKind sorts an attachment by its content type, then its name's extension.
func attachmentKind(contentType, filename string) string {
	switch ext := strings.TrimPrefix(path.Ext(filename), "."); {
	case strings.HasPrefix(contentType, "video/"):
		return "video"
	case strings.HasPrefix(contentType, "image/"):
		return "image"
	case strings.Contains(contentType, "zip") || strings.Contains(contentType, "rar") || strings.Contains(contentType, "7z") ||
		strings.Contains(contentType, "tar") || strings.Contains(contentType, "gzip"):
		return "archive"
	case contentType == "application/pdf" || strings.HasPrefix(contentType, "text/") || strings.Contains(contentType, "officedocument") ||
		strings.Contains(contentType, "msword") || strings.Contains(contentType, "ms-excel") || strings.Contains(contentType, "ms-powerpoint") ||
		strings.Contains(contentType, "opendocument") || strings.Contains(contentType, "iwork"):
		return "document"
	case contentType == "application/octet-stream" || contentType == "":
		switch ext {
		case "mp4", "mov", "m4v", "avi", "mkv", "webm":
			return "video"
		case "jpg", "jpeg", "png", "gif", "heic", "webp", "tif", "tiff", "bmp":
			return "image"
		case "zip", "rar", "7z", "tar", "gz", "tgz":
			return "archive"
		case "pdf", "doc", "docx", "xls", "xlsx", "ppt", "pptx", "key", "pages", "numbers", "txt", "csv", "rtf":
			return "document"
		}
	}
	return "other"
}

// witStorageUsage is Wit's storage_usage: the report of one account, or of
// each when account_id is 0. Senders and the largest mail are mail the run
// reads: their text is untrusted, and the largest are cited as search_mail's.
func (s *Service) witStorageUsage(ctx context.Context, args json.RawMessage) (any, error) {
	var in struct {
		AccountID int64 `json:"account_id"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return nil, err
	}
	ids := []int64{in.AccountID}
	if in.AccountID == 0 {
		accs, err := s.ListAccounts(ctx)
		if err != nil {
			return nil, err
		}
		ids = ids[:0]
		for _, a := range accs {
			ids = append(ids, a.ID)
		}
	}
	var reports []StorageReport
	var largest []int64
	for _, id := range ids {
		r, err := s.StorageUsage(ctx, id)
		if err != nil {
			return nil, err
		}
		reports = append(reports, r)
		for _, m := range r.Largest {
			largest = append(largest, m.ID)
		}
	}
	list, err := s.searchMessages(ctx, "m.id IN ("+sqlList(largest)+")", nil, len(largest))
	if err != nil {
		return nil, err
	}
	items := s.summaryContext(runOf(ctx).scope, list) // marks the run as having read mail
	cited := map[int64]map[string]any{}
	for i, b := range blocks(items, s.cite(ctx, items)) {
		cited[items[i].MessageID] = b
	}
	out := make([]map[string]any, 0, len(reports))
	for _, r := range reports {
		folders := make([]map[string]any, 0, len(r.Folders))
		for _, f := range r.Folders {
			folders = append(folders, map[string]any{"folder_id": f.FolderID, "name": f.Name, "role": f.Role, "messages": f.Messages, "size": sizeText(f.Bytes), "attachments": sizeText(f.AttachmentBytes)})
		}
		kinds := make([]map[string]any, 0, len(r.Attachments))
		for _, a := range r.Attachments {
			kinds = append(kinds, map[string]any{"kind": a.Kind, "files": a.Files, "messages": a.Messages, "size": sizeText(a.Bytes)})
		}
		var senders strings.Builder
		for _, u := range r.Senders {
			fmt.Fprintf(&senders, "%s <%s>: %d messages, %s\n", u.Name, u.Address, u.Messages, sizeText(u.Bytes))
		}
		big := make([]map[string]any, 0, len(r.Largest))
		for _, m := range r.Largest {
			if b := cited[m.ID]; b != nil {
				big = append(big, map[string]any{"size": sizeText(m.Bytes), "attachments": m.Attachments, "mail": b})
			}
		}
		acc := map[string]any{
			"account_id": r.AccountID, "messages": r.Messages, "size": sizeText(r.Bytes), "attachments": sizeText(r.AttachmentBytes),
			"covers_all_mail": !r.Analysis.Done.IsZero(), "folders": folders, "attachment_kinds": kinds,
			"top_senders": ai.Untrusted("storage:senders", senders.String(), false), "largest": big,
		}
		if r.HeldMessages > 0 {
			acc["held_for_deletion"] = map[string]any{"messages": r.HeldMessages, "size": sizeText(r.HeldBytes)}
		}
		if r.Quota != nil {
			acc["quota"] = map[string]any{"used": sizeText(r.Quota.Used), "limit": sizeText(r.Quota.Limit)}
		}
		out = append(out, acc)
	}
	return map[string]any{"accounts": out}, nil
}

// sizeText is n bytes for a reader: 1.2 GB.
func sizeText(n int64) string {
	if n < 1024 {
		return strconv.FormatInt(n, 10) + " B"
	}
	v, unit := float64(n)/1024, 0
	for v >= 1024 && unit < 3 {
		v /= 1024
		unit++
	}
	return strconv.FormatFloat(v, 'f', 1, 64) + " " + string("KMGT"[unit]) + "B"
}
