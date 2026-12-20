package core

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"mime"
	netmail "net/mail"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/core/gateway"
	"github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/store"
)

// Draft is an unsent message. Mode is new, reply, reply_all or forward.
type Draft struct {
	ID, AccountID          int64
	Mode                   string
	SourceMessageID        int64
	To, Cc, Bcc            []string
	ReplyTo, Subject, HTML string
	Attachments            []DraftAttachment
	UpdatedAt              time.Time
	// Revision grows by one on every update, an attachment added or removed
	// included (refetch it after one). SaveDraft with a non-zero Revision
	// fails with ErrStaleDraft unless it is still the stored one.
	Revision int64
	// FromProgram: a program (the Local API, godwit mcp, a plugin or Wit)
	// created or changed it, so the interface labels it and offers
	// ApproveDraft. Local only; the user's own edits keep it (ADR 0043).
	FromProgram bool
	// ScheduledFor is the original send time of a scheduled message taken back
	// from the outbox, or zero if none. SaveDraft ignores this field.
	ScheduledFor time.Time
	// OpenPGP is whether it is signed and encrypted when sent: its account's
	// defaults until SetDraftOpenPGP sets it. SaveDraft ignores this field.
	OpenPGP DraftOpenPGP
	// IdentityID is the account's 发件身份 the draft is sent as, 0 for the
	// account's own address (ADR 0047). SaveDraft takes it only when it
	// inserts a draft, as one of AccountID's identities; SetDraftFrom
	// changes it afterwards.
	IdentityID int64
	// From is the From header the draft is sent with, from its account and
	// identity. SaveDraft ignores this field.
	From string
	// SimpleLoginAlias is the SimpleLogin alias the draft is sent from (lower
	// case; "" for none), as SetDraftSimpleLoginAlias or a reply to mail
	// forwarded through it set it; From then shows the alias. It leaves from
	// the account's own address to the recipients' reverse aliases (ADR
	// 0053). SaveDraft ignores this field.
	SimpleLoginAlias string
	// AppleRelay: the draft is a reply through an Apple relay alias (ADR
	// 0058), made by replying to mail Apple's relay forwarded; AppleRelayAlias
	// is the alias (lower case, "" when that mail named none), and From then
	// shows it. It leaves from the account's own address, the one the alias
	// forwards to, to relay addresses only. A From picked by hand ends it.
	// SaveDraft ignores these fields.
	AppleRelay      bool   `json:",omitempty"`
	AppleRelayAlias string `json:",omitempty"`
	// groupCc is the Cc address buildDraft added for an identity shown as a
	// mailbox (ADR 0052), stored as drafts.group_cc by NewDraft.
	groupCc string
	// Format is how the draft is sent and edited: FormatHTML or FormatPlain.
	// A plain draft's editable part is stored one paragraph per line
	// (mail.PlainHTML); it is sent as text/plain, format=flowed, its quote as
	// "> " lines and its signature as text (mail.PlainBody). SaveDraft of a
	// new draft with "" takes the account's default (DraftFormat); an update
	// with "" keeps the stored format. Saving a draft as plain turns its
	// editable part into text (mail.PlainText), formatting dropped; saving
	// it as HTML keeps the lines as paragraphs.
	Format string
}

// A draft's format (Draft.Format), and the default one for new drafts
// (Account.ComposeFormat, Settings.ComposeFormat).
const (
	FormatHTML  = "html"  // multipart/alternative: the HTML and its text
	FormatPlain = "plain" // one text/plain part, format=flowed (RFC 3676)
)

var draftFormats = map[string]bool{FormatHTML: true, FormatPlain: true}

// DraftFormat is the format a new draft from acc starts in: the account's
// own default, else the settings', else FormatHTML.
func DraftFormat(acc Account, st Settings) string {
	return cmp.Or(acc.ComposeFormat, st.ComposeFormat, FormatHTML)
}

// plainDraft is a draft body with its editable part as the text a plain
// draft keeps (mail.PlainHTML of mail.PlainText); quote and signature stay.
func plainDraft(body string) string {
	ed, quote, sig := mail.SplitDraft(body)
	return mail.JoinDraft(mail.PlainHTML(mail.PlainText(ed)), quote, sig)
}

// DraftAttachment is a file copied into the draft's directory.
type DraftAttachment struct {
	ID                    int64
	Filename, ContentType string
	Size                  int
	// ContentID is set for an image added inline (AddAttachment's inline):
	// the body shows it as <img src="cid:ContentID">, and it is sent inline
	// in multipart/related only while the body does. "" for a file attached.
	ContentID string
}

// afterDraftLoad, when set, runs in Send right after the draft is read. Tests use
// it to edit the draft while Send is building the message.
var afterDraftLoad func()

// ErrStaleDraft means the draft changed since the revision the caller saved
// against, or it is in the outbox: read-only until it is taken back
// (CancelOutbox), or gone once the message may have gone out.
var ErrStaleDraft = errors.New("draft changed since it was loaded")

// checkWritable is ErrStaleDraft while an outbox item holds the draft. The
// caller holds editMu, so no Send queues the draft until it unlocks.
func (s *Service) checkWritable(ctx context.Context, draftID int64) error {
	rows, err := s.db.Query(ctx, "SELECT 1 FROM outbox WHERE draft_id = ? AND EXISTS (SELECT 1 FROM drafts d WHERE d.id = outbox.draft_id AND "+
		s.accessScope(ctx).drafts("d")+") LIMIT 1", draftID)
	if err != nil {
		return err
	}
	if len(rows.Values) > 0 {
		return ErrStaleDraft
	}
	return nil
}

// checkWitDraft is ErrStaleDraft for Wit on a draft in the outbox: a run or
// conversation there would outlive the draft once the message goes. A draftID
// of 0 is no draft. A caller that starts a run holds the run ledger, which Send holds
// from stopping the draft's runs until it is queued.
func (s *Service) checkWitDraft(ctx context.Context, draftID int64) error {
	if draftID == 0 {
		return nil
	}
	s.editMu.Lock() // the run ledger, if held, before editMu, as enqueue
	defer s.editMu.Unlock()
	return s.checkWritable(ctx, draftID)
}

var draftModes = map[string]bool{"new": true, "reply": true, "reply_all": true, "forward": true}

func encodeList(l []string) string {
	b, _ := json.Marshal(l)
	return string(b)
}

func nullID(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}

// NewDraft starts and saves a draft. reply and reply_all address the source's
// sender (and everyone, for reply_all) and quote it; forward quotes it and copies
// its non-inline attachments, downloading them if needed. The account signature
// ends the body.
func (s *Service) NewDraft(ctx context.Context, accountID int64, mode string, sourceMessageID int64) (Draft, error) {
	if mode == "new" { // a new draft has no source, so an unused ID must not decide its audit
		sourceMessageID = 0
	}
	sourceMessageID, err := s.resolveID(ctx, sourceMessageID)
	if err != nil {
		return Draft{}, err
	}
	if err := s.auditMCPDraft(ctx, "NewDraft", sourceMessageID, s.newDraftFound(ctx), accountID, sourceMessageID, sourceMessageID); err != nil {
		return Draft{}, err
	}
	// From reading the signature to storing the draft, no signature change
	// can clean up the images the draft is about to show.
	s.sigMu.Lock()
	d, err := s.buildDraft(ctx, accountID, mode, sourceMessageID)
	if err == nil {
		auto := d.groupCc
		if d, err = s.saveDraft(ctx, d); err == nil && auto != "" { // what a From switch may take out again (ADR 0052)
			_, err = s.db.Execute(ctx, "UPDATE drafts SET group_cc = ? WHERE id = ?", auto, d.ID)
		}
	}
	s.sigMu.Unlock()
	if err != nil {
		return Draft{}, err
	}
	if mode == "reply" || mode == "reply_all" || mode == "forward" {
		if _, err := s.copyQuoteImages(ctx, d, accountID); err != nil {
			return Draft{}, errors.Join(err, s.deleteDraft(context.WithoutCancel(ctx), d.ID))
		}
		if err := s.adoptSimpleLoginReply(ctx, d.ID, sourceMessageID); err != nil {
			return Draft{}, errors.Join(err, s.deleteDraft(context.WithoutCancel(ctx), d.ID))
		}
		if err := s.adoptAppleRelayReply(ctx, d.ID, sourceMessageID); err != nil { // ADR 0058
			return Draft{}, errors.Join(err, s.deleteDraft(context.WithoutCancel(ctx), d.ID))
		}
	}
	if mode == "forward" {
		if err := s.copyAttachments(ctx, d.ID, sourceMessageID); err != nil {
			return Draft{}, errors.Join(err, s.deleteDraft(context.WithoutCancel(ctx), d.ID))
		}
	}
	return s.GetDraft(ctx, d.ID)
}

// NewProgramDraft is NewDraft marked FromProgram (ADR 0043). The UI uses it
// for drafts created from external godwit: links so they stay distinguishable
// from user-authored drafts.
func (s *Service) NewProgramDraft(ctx context.Context, accountID int64, mode string, sourceMessageID int64) (Draft, error) {
	return s.NewDraft(withProgram(ctx), accountID, mode, sourceMessageID)
}

// buildDraft is NewDraft's draft before it is saved: addresses, subject,
// quote and signature, without attachments.
func (s *Service) buildDraft(ctx context.Context, accountID int64, mode string, sourceMessageID int64) (Draft, error) {
	if !draftModes[mode] {
		return Draft{}, fmt.Errorf("unknown draft mode %q", mode)
	}
	acc, err := s.account(ctx, accountID)
	if err != nil {
		return Draft{}, err
	}
	if acc.Kind == KindLocalArchive {
		if mode == "new" {
			return Draft{}, ErrLocalArchive
		}
		// Its mail is answered from the default account that sends (ADR 0036).
		if acc, err = s.draftAccount(ctx, 0); err != nil {
			return Draft{}, ErrLocalArchive
		}
	}
	self := acc.ID       // whose mail is answered: its own sent mail and addresses are the user's
	if acc.ReceiveOnly { // so is a receive-only account's, and its new mail
		if acc, err = s.draftAccount(ctx, 0); err != nil {
			return Draft{}, ErrReceiveOnly
		}
	}
	st, err := s.loadSettings(ctx)
	if err != nil {
		return Draft{}, err
	}
	d := Draft{AccountID: acc.ID, Mode: mode, Format: DraftFormat(acc, st)}
	ids, err := s.ListIdentities(ctx, acc.ID)
	if err != nil {
		return Draft{}, err
	}
	var from *Identity // new mail starts from the default identity (none: the account's address)
	for i := range ids {
		if ids[i].IsDefault {
			from = &ids[i]
		}
	}
	if mode != "new" {
		orig, err := s.sourceMessage(ctx, accountID, sourceMessageID)
		if err != nil {
			return Draft{}, err
		}
		if st.ReplyInKind && mode != "forward" { // a reply in the format of the mail it answers
			d.Format = FormatHTML
			if orig.HTML == "" {
				d.Format = FormatPlain
			}
		}
		if d.Format == FormatPlain && orig.Text != "" {
			text := *orig // a plain reply quotes the mail's own text, not its HTML made text
			text.HTML = ""
			orig = &text
		}
		from = replyIdentity(acc, ids, orig) // answered from the address it was sent to
		d.SourceMessageID = sourceMessageID
		if mode == "forward" {
			d.Subject = mail.ForwardSubject(orig.Subject)
		} else {
			selves, err := s.accountAddresses(ctx, self, acc.ID)
			if err != nil {
				return Draft{}, err
			}
			d.To, d.Cc = mail.ReplyRecipients(orig, selves[0], mode == "reply_all", selves[1:]...)
			d.Cc, d.groupCc = groupCc(d.To, d.Cc, from) // an identity shown as a mailbox keeps its group in the loop
			d.Subject = mail.ReplySubject(orig.Subject)
		}
		d.Subject = defuseRefs(d.Subject) // a reference planted in the mail would block sending the reply
		// The marker blockquote only marks the quote (attribution line included)
		// as read-only for Wit; it is styled away so the quote is not indented twice.
		lang := cmp.Or(st.ReadingLanguage, st.UILanguage, s.opts.SystemLanguage)
		d.HTML = `<p></p><blockquote data-godwit="quote" style="margin:0;padding:0;border:0">` + defuseRefs(mail.QuoteHTMLIn(orig, lang)) + "</blockquote>"
	}
	if from != nil {
		d.IdentityID, d.ReplyTo = from.ID, from.ReplyTo
	}
	cids, err := s.signatureCIDs(ctx)
	if err != nil {
		return Draft{}, err
	}
	sig, err := s.signatureOf(ctx, acc, from)
	if err != nil {
		return Draft{}, err
	}
	d.HTML = withSignature(d.HTML, sig, cids, st.SignatureDelimiter)
	if d.Format == FormatPlain {
		d.HTML = plainDraft(d.HTML)
	}
	return d, nil
}

// withSignature is body with the stored signature sig in place of its own,
// above the quote (mail.JoinDraft); NewDraft, SetDraftFrom and
// SetDraftSignature sign through it.
func withSignature(body, sig string, cids map[string]bool, delim bool) string {
	ed, quote, _ := mail.SplitDraft(body)
	return mail.JoinDraft(ed, quote, signatureHTML(sig, cids, delim))
}

// SignatureHTMLPrefix marks a stored signature as the settings editor's HTML;
// any other signature (the CLI's, the Local API's, an older one) is plain text.
const SignatureHTMLPrefix = "<!--godwit:html-->"

// SignatureEditorHTML is sig as safe compose HTML, without the draft marker
// or the "-- " delimiter: a marked one sanitized (user markers stripped, the
// images in cids kept), a plain one escaped into a paragraph; "" for none.
func SignatureEditorHTML(sig string, cids map[string]bool) string {
	if rest, ok := strings.CutPrefix(sig, SignatureHTMLPrefix); ok {
		return mail.SanitizeDraft(mail.StripMarkers(rest), cids)
	}
	if sig == "" {
		return ""
	}
	return "<p>" + escapeLines(sig) + "</p>"
}

func escapeLines(s string) string { return strings.ReplaceAll(html.EscapeString(s), "\n", "<br>") }

// signatureHTML is the marked signature block of a draft body, "" for
// none; cids are the stored signature images. delim puts the "-- " line
// before it (Settings.SignatureDelimiter); the text part follows the HTML.
func signatureHTML(sig string, cids map[string]bool, delim bool) string {
	if !strings.HasPrefix(sig, SignatureHTMLPrefix) {
		if sig == "" {
			return ""
		}
		if delim {
			return `<div data-godwit="signature"><p>-- <br>` + escapeLines(sig) + "</p></div>"
		}
		return `<div data-godwit="signature"><p>` + escapeLines(sig) + "</p></div>"
	}
	body := SignatureEditorHTML(sig, cids)
	switch {
	case body == "":
		return ""
	case delim:
		return `<div data-godwit="signature"><p>-- </p>` + body + "</div>" // the delimiter a plain one has; the body is blocks
	}
	return `<div data-godwit="signature">` + body + "</div>"
}

// sourceMessage rebuilds what replying and forwarding need from the stored message.
func (s *Service) sourceMessage(ctx context.Context, accountID, id int64) (*mail.Parsed, error) {
	rows, err := s.db.Query(ctx, `SELECT m.message_id, m.subject, m.from_addr, m.reply_to, m.to_addrs, m.cc_addrs, COALESCE(m.sent_at, m.date), `+bodyText("m")+`, `+bodyHTML("m")+`, COALESCE(m.list_id, '')
		FROM messages m WHERE id = ? AND (account_id = ? OR account_id IN (SELECT id FROM accounts WHERE kind = ?)) AND `+s.accessScope(ctx).messages("m"), id, accountID, KindLocalArchive) // a local archive's mail is answered from another account (ADR 0036)
	if err != nil {
		return nil, err
	}
	if len(rows.Values) == 0 {
		return nil, fmt.Errorf("message %d not found in account %d", id, accountID)
	}
	r := rows.Values[0]
	return &mail.Parsed{MessageID: store.Str(r[0]), Subject: store.Str(r[1]), From: store.Str(r[2]), ReplyTo: store.Str(r[3]),
		To: jsonList(store.Str(r[4])), Cc: jsonList(store.Str(r[5])), Date: time.Unix(store.Int(r[6]), 0),
		Text: store.BodyString(r[7]), HTML: store.BodyString(r[8]), ListID: store.Str(r[9])}, nil // ListID: the group it came through, for replyIdentity (ADR 0052)
}

type fetchedAttachment struct {
	filename, contentType, path string
}

func (s *Service) copyAttachments(ctx context.Context, draftID, messageID int64) error {
	ids, err := s.messageAttachmentIDs(ctx, messageID)
	if err != nil {
		return err
	}
	return s.copyAttachmentIDs(ctx, draftID, ids)
}

func (s *Service) messageAttachmentIDs(ctx context.Context, messageID int64) ([]int64, error) {
	rows, err := s.db.Query(ctx, "SELECT id FROM attachments WHERE message_id = ? AND inline = 0 ORDER BY id", messageID)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(rows.Values))
	for _, r := range rows.Values {
		ids = append(ids, store.Int(r[0]))
	}
	return ids, nil
}

// fetchDraftAttachments downloads (if needed) each attachment id into the
// local cache and checks attachLimit before any draft row is created. Files
// stay on disk until addFetchedAttachments copies them one at a time.
func (s *Service) fetchDraftAttachments(ctx context.Context, ids []int64) ([]fetchedAttachment, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	fetcher := s.newAttachmentFetcher(ctx)
	defer fetcher.close()
	out := make([]fetchedAttachment, 0, len(ids))
	for _, id := range ids {
		path, info, err := fetcher.get(id)
		if err != nil {
			return nil, err
		}
		st, err := os.Stat(path)
		if err != nil {
			return nil, err
		}
		if st.Size() > attachLimit {
			return nil, ErrTooLarge
		}
		out = append(out, fetchedAttachment{filename: info.Filename, contentType: info.ContentType, path: path})
	}
	return out, nil
}

// addFetchedAttachments copies already-fetched attachments into draftID one
// file at a time.
func (s *Service) addFetchedAttachments(ctx context.Context, draftID int64, files []fetchedAttachment) error {
	for _, f := range files {
		file, err := os.Open(f.path)
		if err != nil {
			return err
		}
		data, err := io.ReadAll(io.LimitReader(file, attachLimit+1))
		file.Close()
		if err != nil {
			return err
		}
		if int64(len(data)) > attachLimit {
			return ErrTooLarge
		}
		if _, _, err := s.addAttachment(ctx, draftID, -1, f.filename, f.contentType, "", data); err != nil {
			return err
		}
	}
	return nil
}

// copyAttachmentIDs fetches each attachment id (downloading from the mail server
// if not cached) and adds a copy to draftID.
func (s *Service) copyAttachmentIDs(ctx context.Context, draftID int64, ids []int64) error {
	files, err := s.fetchDraftAttachments(ctx, ids)
	if err != nil {
		return err
	}
	return s.addFetchedAttachments(ctx, draftID, files)
}

// SaveDraft inserts d (ID 0) or updates its addresses, subject, body and,
// unless "", Format. The HTML is sanitized for composing (no scripts,
// handlers or remote resources); a plain draft's editable part is kept as
// text (Draft.Format). Attachments are changed with AddAttachment and
// RemoveAttachment.
func (s *Service) SaveDraft(ctx context.Context, d Draft) (Draft, error) {
	found, args := s.draftFound(ctx), []any{d.ID}
	if d.ID == 0 {
		found, args = s.newDraftFound(ctx), []any{d.AccountID, d.SourceMessageID, d.SourceMessageID}
	}
	if err := s.auditMCPDraft(ctx, "SaveDraft", d.ID, found, args...); err != nil {
		return Draft{}, err
	}
	return s.saveDraft(ctx, d)
}

// auditMCPDraft audits godwit mcp's draft calls (the mcp role) before they
// run, once the query found finds what they write in the scope: a call on
// what is outside it, as on what does not exist, is not audited (ADR 0045).
// Drafts by the other roles and the engine are not audited.
func (s *Service) auditMCPDraft(ctx context.Context, action string, target int64, found string, args ...any) error {
	e, ok := apiAudit(ctx, action, target)
	if !ok || e.Source != AuditMCP {
		return nil
	}
	rows, err := s.db.Query(ctx, found, args...)
	if err != nil || len(rows.Values) == 0 {
		return err
	}
	return s.gateway().Record(ctx, e)
}

// draftFound finds draft ? in the scope.
func (s *Service) draftFound(ctx context.Context) string {
	return "SELECT 1 FROM drafts d WHERE d.id = ? AND " + s.accessScope(ctx).drafts("d")
}

// newDraftFound finds account ? in the scope, and the source message ? (0: none) too.
func (s *Service) newDraftFound(ctx context.Context) string {
	sc := s.accessScope(ctx)
	return "SELECT 1 FROM accounts a WHERE a.id = ? AND " + sc.accounts("a.id") +
		" AND (? = 0 OR EXISTS (SELECT 1 FROM messages m WHERE m.id = ? AND " + sc.messages("m") + "))"
}

type programKey struct{}

// withProgram marks ctx as a program's draft write that comes in through no
// Local API role: a plugin's or a Wit rule's (ADR 0043).
func withProgram(ctx context.Context) context.Context {
	return context.WithValue(ctx, programKey{}, true)
}

// fromProgram is 1 when ctx writes a draft for a program: the Local API's
// full or mcp role, or withProgram; 0 for the user's interface and the engine.
func fromProgram(ctx context.Context) int {
	if src, _ := ctx.Value(externalSourceKey{}).(string); (src != "" && uiSessionFromContext(ctx) == nil) || ctx.Value(programKey{}) != nil {
		return 1
	}
	return 0
}

// programChanged tells the interface a program's draft write succeeded
// (err nil), so an open thread shows the draft as it is now (GetThread).
func (s *Service) programChanged(ctx context.Context, err error) {
	if err == nil && fromProgram(ctx) == 1 {
		s.bus.Publish(events.Event{Type: events.DraftsChanged})
	}
}

// saveDraft is SaveDraft, unaudited.
func (s *Service) saveDraft(ctx context.Context, d Draft) (out Draft, err error) {
	defer func() {
		s.programChanged(ctx, err)
		if err == nil {
			s.draftChanged(ctx, out.ID)
		}
	}()
	// Draft changes and Send never interleave.
	s.editMu.Lock()
	defer s.editMu.Unlock()
	html, err := s.sanitizeDraft(ctx, d.ID, d.HTML) // stored safe, so every read of a draft is safe
	if err != nil {
		return Draft{}, err
	}
	d.HTML = html
	if d.Format != "" && !draftFormats[d.Format] {
		return Draft{}, fmt.Errorf("unknown draft format %q", d.Format)
	}
	now := time.Now().Unix()
	if d.ID == 0 {
		if !draftModes[d.Mode] {
			return Draft{}, fmt.Errorf("unknown draft mode %q", d.Mode)
		}
		if local, err := s.localArchive(ctx, d.AccountID); local || err != nil {
			return Draft{}, cmp.Or(err, ErrLocalArchive)
		}
		if d.SourceMessageID != 0 { // outside the mcp scope as missing (ADR 0045): a reply would carry its headers
			rows, err := s.db.Query(ctx, "SELECT 1 FROM messages m WHERE m.id = ? AND "+s.accessScope(ctx).messages("m"), d.SourceMessageID)
			if err != nil {
				return Draft{}, err
			}
			if len(rows.Values) == 0 {
				return Draft{}, fmt.Errorf("message %d not found", d.SourceMessageID)
			}
		}
		if d.Format == "" {
			if d.Format, err = s.defaultFormat(ctx, d.AccountID); err != nil {
				return Draft{}, err
			}
		}
		if d.Format == FormatPlain {
			d.HTML = plainDraft(d.HTML)
		}
		if d.IdentityID != 0 {
			if _, err := s.identity(ctx, d.IdentityID, d.AccountID); err != nil {
				return Draft{}, err
			}
		}
		r, err := s.db.Execute(ctx, `INSERT INTO drafts(account_id, mode, source_message_id, to_addrs, cc_addrs, bcc_addrs,
			reply_to, subject, body_html, updated_at, from_program, identity_id, format) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			d.AccountID, d.Mode, nullID(d.SourceMessageID), encodeList(d.To), encodeList(d.Cc), encodeList(d.Bcc),
			d.ReplyTo, d.Subject, d.HTML, now, fromProgram(ctx), nullID(d.IdentityID), d.Format)
		if err != nil {
			return Draft{}, err
		}
		s.bus.Publish(events.Event{Type: events.DraftsChanged}) // the sidebar counts drafts
		return s.GetDraft(ctx, r.LastInsertID)
	}
	if err := s.checkWritable(ctx, d.ID); err != nil {
		return Draft{}, err
	}
	inScope := s.accessScope(ctx).drafts("drafts")
	format := d.Format
	if format == "" { // kept: a plain draft's body still becomes text
		rows, err := s.db.Query(ctx, "SELECT format FROM drafts WHERE id = ? AND "+inScope, d.ID)
		if err != nil {
			return Draft{}, err
		}
		if len(rows.Values) > 0 {
			format = store.Str(rows.Values[0][0])
		}
	}
	if format == FormatPlain {
		d.HTML = plainDraft(d.HTML)
	}
	q, args := `UPDATE drafts SET to_addrs = ?, cc_addrs = ?, bcc_addrs = ?, reply_to = ?, subject = ?,
		body_html = ?, updated_at = ?, revision = revision + 1, from_program = MAX(from_program, ?),
		format = COALESCE(NULLIF(?, ''), format) WHERE id = ? AND `+inScope,
		[]any{encodeList(d.To), encodeList(d.Cc), encodeList(d.Bcc), d.ReplyTo, d.Subject, d.HTML, now, fromProgram(ctx), d.Format, d.ID}
	if d.Revision != 0 {
		q, args = q+" AND revision = ?", append(args, d.Revision)
	}
	// A plain body shows no image: the draft's images in the body become its
	// files, sent as attachments, not dropped with the <img> that showed them.
	rs, err := s.db.Transaction(ctx, []sqlite.Statement{{SQL: q, Args: args}, {SQL: `UPDATE draft_attachments SET cid = NULL
		WHERE draft_id = ? AND cid IS NOT NULL AND changes() > 0 AND EXISTS (SELECT 1 FROM drafts WHERE id = ? AND format = ?)`, Args: []any{d.ID, d.ID, FormatPlain}}})
	if err != nil {
		return Draft{}, err
	}
	r := rs[0]
	if r.Changes == 0 && d.Revision != 0 {
		rows, err := s.db.Query(ctx, "SELECT 1 FROM drafts WHERE id = ? AND "+inScope, d.ID)
		if err != nil {
			return Draft{}, err
		}
		if len(rows.Values) > 0 {
			return Draft{}, ErrStaleDraft
		}
	}
	if r.Changes == 0 {
		return Draft{}, fmt.Errorf("draft %d not found", d.ID)
	}
	return s.GetDraft(ctx, d.ID)
}

// defaultFormat is the format a new draft of the account starts in (DraftFormat).
func (s *Service) defaultFormat(ctx context.Context, accountID int64) (string, error) {
	acc, err := s.account(ctx, accountID)
	if err != nil {
		return "", err
	}
	st, err := s.loadSettings(ctx)
	if err != nil {
		return "", err
	}
	return DraftFormat(acc, st), nil
}

// ListDrafts returns the account's drafts, most recently saved first. Drafts
// in the outbox are not listed. Over the Local API, ListDraftsPage: this one
// result fails as too large once the drafts are big enough between them.
func (s *Service) ListDrafts(ctx context.Context, accountID int64) ([]Draft, error) {
	rows, err := s.db.Query(ctx, `SELECT id FROM drafts WHERE account_id = ? AND `+s.accessScope(ctx).drafts("drafts")+`
		AND id NOT IN (SELECT draft_id FROM outbox WHERE draft_id IS NOT NULL) ORDER BY updated_at DESC, id DESC`, accountID)
	if err != nil {
		return nil, err
	}
	out := make([]Draft, 0, len(rows.Values))
	for _, r := range rows.Values {
		d, err := s.GetDraft(ctx, store.Int(r[0]))
		if err != nil {
			return nil, err
		}
		out = append(out, s.approvalView(ctx, d))
	}
	return out, nil
}

// DraftPage is a page of ListDraftsPage. NextCursor is "" on the last page.
type DraftPage struct {
	Drafts     []Draft
	NextCursor string
}

// draftPageBytes caps a ListDraftsPage page's drafts, as JSON, well under a
// Local API result's limit (half the 32 MiB send queue): ListDrafts answers
// every draft in one result, which fails as too large once they hold more
// than that between them (#1088). A var for tests.
var draftPageBytes = 4 << 20

// ListDraftsPage is ListDrafts a page at a time, for the Local API: the
// drafts after cursor ("" for the first), in ListDrafts' order, at most limit
// of them (50 for 0, 200 at most) and no more than draftPageBytes of JSON
// past the first, so a page always holds one. Pages follow (updated_at, id),
// so none repeats or skips a draft unless one is saved meanwhile, which moves
// it to the front.
func (s *Service) ListDraftsPage(ctx context.Context, accountID int64, cursor string, limit int) (DraftPage, error) {
	limit = clampLimit(limit)
	q, args := `SELECT id, updated_at FROM drafts WHERE account_id = ? AND `+s.accessScope(ctx).drafts("drafts")+`
		AND id NOT IN (SELECT draft_id FROM outbox WHERE draft_id IS NOT NULL)`, []any{accountID}
	if cursor != "" {
		at, id, err := decodeCursor(cursor)
		if err != nil {
			return DraftPage{}, err
		}
		q, args = q+" AND (updated_at < ? OR (updated_at = ? AND id < ?))", append(args, at, at, id)
	}
	rows, err := s.db.Query(ctx, q+" ORDER BY updated_at DESC, id DESC LIMIT ?", append(args, limit+1)...)
	if err != nil {
		return DraftPage{}, err
	}
	var page DraftPage
	size := 0
	for i, r := range rows.Values {
		if i == limit {
			break
		}
		d, err := s.GetDraft(ctx, store.Int(r[0]))
		if err != nil {
			return DraftPage{}, err
		}
		d = s.approvalView(ctx, d)
		b, err := json.Marshal(d)
		if err != nil {
			return DraftPage{}, err
		}
		if size += len(b) + 1; size > draftPageBytes && len(page.Drafts) > 0 {
			break
		}
		page.Drafts = append(page.Drafts, d)
	}
	if n := len(page.Drafts); n < len(rows.Values) {
		r := rows.Values[n-1]
		page.NextCursor = encodeCursor(store.Int(r[1]), store.Int(r[0]))
	}
	return page, nil
}

// DraftCounts returns how many drafts ListDrafts lists, by account ID.
func (s *Service) DraftCounts(ctx context.Context) (map[int64]int, error) {
	rows, err := s.db.Query(ctx, `SELECT account_id, count(*) FROM drafts
		WHERE id NOT IN (SELECT draft_id FROM outbox WHERE draft_id IS NOT NULL) GROUP BY account_id`)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]int, len(rows.Values))
	for _, r := range rows.Values {
		out[store.Int(r[0])] = int(store.Int(r[1]))
	}
	return out, nil
}

// GetDraft returns the draft with its attachments. HTML is sanitized again on
// ErrDraftGone: an approval made no draft, or it was sent or deleted since.
var ErrDraftGone = errors.New("the draft is gone")

// errDraftNotFound: GetDraft found no draft of the ID ("draft N not found").
var errDraftNotFound = errors.New("not found")

// DraftForApproval is the draft approval approvalID made (a create_draft the
// user allowed) or changed (an edit_draft done), to open from where it was
// asked for.
func (s *Service) DraftForApproval(ctx context.Context, approvalID int64) (int64, error) {
	rows, err := s.db.Query(ctx, `SELECT id FROM drafts WHERE ai_approval_id = ? UNION ALL
		SELECT d.id FROM approvals a JOIN drafts d ON d.id = a.target_id WHERE a.id = ? AND a.tool = 'edit_draft' AND a.state = 'done'
		ORDER BY id DESC LIMIT 1`, approvalID, approvalID)
	if err != nil {
		return 0, err
	}
	if len(rows.Values) == 0 {
		return 0, fmt.Errorf("approval %d: %w", approvalID, ErrDraftGone)
	}
	return store.Int(rows.Values[0][0]), nil
}

// read, covering rows stored before SaveDraft sanitized.
func (s *Service) GetDraft(ctx context.Context, id int64) (Draft, error) {
	// An identity of another account (none should be) sends as the account itself.
	rows, err := s.db.Query(ctx, `SELECT d.account_id, d.mode, d.source_message_id, d.to_addrs, d.cc_addrs, d.bcc_addrs, d.reply_to,
		d.subject, d.body_html, d.updated_at, d.revision, d.from_program, d.scheduled_for, COALESCE(i.id, 0),
		COALESCE(a.name, ''), COALESCE(a.email, ''), COALESCE(i.name, ''), COALESCE(i.email, ''), d.format, d.openpgp_sign, d.openpgp_encrypt
		FROM drafts d LEFT JOIN accounts a ON a.id = d.account_id LEFT JOIN identities i ON i.id = d.identity_id AND i.account_id = d.account_id
		WHERE d.id = ? AND `+s.accessScope(ctx).drafts("d"), id)
	if err != nil {
		return Draft{}, err
	}
	if len(rows.Values) == 0 {
		return Draft{}, fmt.Errorf("draft %d %w", id, errDraftNotFound)
	}
	r := rows.Values[0]
	d := Draft{ID: id, AccountID: store.Int(r[0]), Mode: store.Str(r[1]), SourceMessageID: store.Int(r[2]),
		To: jsonList(store.Str(r[3])), Cc: jsonList(store.Str(r[4])), Bcc: jsonList(store.Str(r[5])),
		ReplyTo: store.Str(r[6]), Subject: store.Str(r[7]), UpdatedAt: time.Unix(store.Int(r[9]), 0), Revision: store.Int(r[10]),
		FromProgram: store.Int(r[11]) != 0, ScheduledFor: unixMilli(r[12]), IdentityID: store.Int(r[13]),
		From:   fromHeader(store.Str(r[14]), store.Str(r[15]), store.Str(r[16]), store.Str(r[17])),
		Format: cmp.Or(store.Str(r[18]), FormatHTML)}
	if d.HTML, err = s.sanitizeDraft(ctx, id, store.Str(r[8])); err != nil {
		return Draft{}, err
	}
	if err := s.simpleLoginDraft(ctx, &d); err != nil {
		return Draft{}, err
	}
	if err := s.appleRelayDraft(ctx, &d); err != nil {
		return Draft{}, err
	}
	if d.OpenPGP, err = s.draftOpenPGP(ctx, d.AccountID, r[19], r[20]); err != nil {
		return Draft{}, err
	}
	ar, err := s.db.Query(ctx, "SELECT id, filename, content_type, size, cid FROM draft_attachments WHERE draft_id = ? ORDER BY id", id)
	if err != nil {
		return Draft{}, err
	}
	for _, a := range ar.Values {
		d.Attachments = append(d.Attachments, DraftAttachment{ID: store.Int(a[0]), Filename: store.Str(a[1]),
			ContentType: store.Str(a[2]), Size: int(store.Int(a[3])), ContentID: store.Str(a[4])})
	}
	return d, nil
}

func (s *Service) draftDir(id int64) string {
	return filepath.Join(s.dataDir, "drafts", strconv.FormatInt(id, 10))
}

// AddAttachment copies the file at srcPath into the draft. With inline, it
// must be a png, jpeg, gif or webp image (by its content, else
// ErrInlineImage), which is stored without its metadata (EXIF with GPS,
// XMP, text) for the body to show as cid:<ContentID>: SaveDraft keeps such
// an <img> and the message sends it inline (multipart/related). Its size
// counts toward the message's limit like any attachment's. The same image
// added again is the attachment it already is.
func (s *Service) AddAttachment(ctx context.Context, draftID int64, srcPath string, inline bool) (DraftAttachment, error) {
	if err := s.auditMCPDraft(ctx, "AddAttachment", draftID, s.draftFound(ctx), draftID); err != nil {
		return DraftAttachment{}, err
	}
	a, _, err := s.addAttachmentFile(ctx, draftID, -1, srcPath, inline)
	return a, err
}

// addAttachmentFile is AddAttachment; a rev >= 0 adds only to that revision
// (else ErrStaleDraft). It returns the draft's revision after it.
func (s *Service) addAttachmentFile(ctx context.Context, draftID, rev int64, srcPath string, inline bool) (DraftAttachment, int64, error) {
	f, err := os.Open(srcPath)
	if err != nil {
		return DraftAttachment{}, 0, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return DraftAttachment{}, 0, err
	}
	if !st.Mode().IsRegular() { // a device or pipe has no size to check: /dev/zero never ends
		return DraftAttachment{}, 0, fmt.Errorf("%s is not a regular file", filepath.Base(srcPath))
	}
	// One read, capped: a file that grows after the size check cannot slip past it.
	data, err := io.ReadAll(io.LimitReader(f, attachLimit+1))
	if err != nil {
		return DraftAttachment{}, 0, err
	}
	if int64(len(data)) > attachLimit {
		return DraftAttachment{}, 0, ErrTooLarge
	}
	if inline {
		ct, clean, cid, err := inlineImage(data)
		if err != nil {
			return DraftAttachment{}, 0, err
		}
		return s.addAttachment(ctx, draftID, rev, filepath.Base(srcPath), ct, cid, clean)
	}
	ct := mime.TypeByExtension(filepath.Ext(srcPath))
	if ct == "" {
		ct = "application/octet-stream"
	}
	return s.addAttachment(ctx, draftID, rev, filepath.Base(srcPath), ct, "", data)
}

// addAttachment adds the file, to revision rev only if rev >= 0 (else
// ErrStaleDraft), and returns the draft's revision after it (0 if unchanged).
// A cid makes it an inline image; one the draft has already is returned as
// it is, the draft unchanged.
func (s *Service) addAttachment(ctx context.Context, draftID, rev int64, filename, contentType, cid string, data []byte) (DraftAttachment, int64, error) {
	if int64(len(data)) > attachLimit {
		return DraftAttachment{}, 0, ErrTooLarge
	}
	s.editMu.Lock()
	defer s.editMu.Unlock()
	if err := s.checkRevision(ctx, draftID, rev); err != nil {
		return DraftAttachment{}, 0, err
	}
	if cid != "" { // a plain body shows no image: it is attached as a file
		rows, err := s.db.Query(ctx, "SELECT 1 FROM drafts WHERE id = ? AND format = ?", draftID, FormatPlain)
		if err != nil {
			return DraftAttachment{}, 0, err
		}
		if len(rows.Values) > 0 {
			cid = ""
		}
	}
	if cid != "" {
		rows, err := s.db.Query(ctx, "SELECT id, filename, content_type, size FROM draft_attachments WHERE draft_id = ? AND cid = ?", draftID, cid)
		if err != nil {
			return DraftAttachment{}, 0, err
		}
		if len(rows.Values) > 0 {
			r := rows.Values[0]
			now, err := s.draftRevision(ctx, draftID)
			return DraftAttachment{ID: store.Int(r[0]), Filename: store.Str(r[1]), ContentType: store.Str(r[2]),
				Size: int(store.Int(r[3])), ContentID: cid}, now, err
		}
	}
	rs, err := s.db.Transaction(ctx, []sqlite.Statement{{SQL: "INSERT INTO draft_attachments(draft_id, filename, content_type, size, cid) VALUES (?, ?, ?, ?, ?)",
		Args: []any{draftID, filename, contentType, len(data), nullText([]byte(cid))}}, bumpRevision(ctx, draftID)})
	if err != nil {
		return DraftAttachment{}, 0, err
	}
	id := rs[0].LastInsertID
	path := filepath.Join(s.draftDir(draftID), strconv.FormatInt(id, 10))
	err = store.WriteFileAtomic(path, data)
	if err == nil {
		_, err = s.db.Execute(ctx, "UPDATE draft_attachments SET path = ? WHERE id = ?", path, id)
	}
	if err != nil {
		os.Remove(path)
		_, derr := s.db.Transaction(context.WithoutCancel(ctx), []sqlite.Statement{
			{SQL: "DELETE FROM draft_attachments WHERE id = ?", Args: []any{id}}, bumpRevision(ctx, draftID)})
		now, _ := s.draftRevision(context.WithoutCancel(ctx), draftID)
		return DraftAttachment{}, now, errors.Join(err, derr)
	}
	now, err := s.draftRevision(ctx, draftID)
	s.programChanged(ctx, err)
	s.draftChanged(ctx, draftID)
	return DraftAttachment{ID: id, Filename: filename, ContentType: contentType, Size: len(data), ContentID: cid}, now, err
}

// draftRevision is the draft's stored revision.
func (s *Service) draftRevision(ctx context.Context, draftID int64) (int64, error) {
	rows, err := s.db.Query(ctx, "SELECT revision FROM drafts WHERE id = ? AND "+s.accessScope(ctx).drafts("drafts"), draftID)
	if err != nil {
		return 0, err
	}
	if len(rows.Values) == 0 {
		return 0, fmt.Errorf("draft %d not found", draftID)
	}
	return store.Int(rows.Values[0][0]), nil
}

// checkRevision is ErrStaleDraft unless the draft is writable and rev < 0 or
// the draft is at rev. The caller holds editMu, so the draft stays there until
// it releases it.
func (s *Service) checkRevision(ctx context.Context, draftID, rev int64) error {
	if err := s.checkWritable(ctx, draftID); err != nil || rev < 0 {
		return err
	}
	now, err := s.draftRevision(ctx, draftID)
	if err != nil {
		return err
	}
	if now != rev {
		return ErrStaleDraft
	}
	return nil
}

// bumpRevision marks the draft changed: an attachment change makes the
// proposals and saves bound to its old revision stale, as a body change does.
// A program's change marks it FromProgram.
func bumpRevision(ctx context.Context, draftID int64) sqlite.Statement {
	return sqlite.Statement{SQL: "UPDATE drafts SET revision = revision + 1, updated_at = ?, from_program = MAX(from_program, ?) WHERE id = ?",
		Args: []any{time.Now().Unix(), fromProgram(ctx), draftID}}
}

// DraftFile is a draft attachment's stored file and the name and type it is sent under.
type DraftFile struct {
	ID          int64
	Filename    string
	ContentType string
	Path        string
}

// DraftAttachmentFiles returns the stored files of the requested attachments
// of this draft, in ID order; an ID not in the draft is left out. The native
// interface reads them locally to open them (ADR 0038).
func (s *Service) DraftAttachmentFiles(ctx context.Context, draftID int64, attachmentIDs []int64) ([]DraftFile, error) {
	ids, err := json.Marshal(attachmentIDs)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query(ctx, `SELECT id, filename, content_type, path FROM draft_attachments
		WHERE draft_id = ? AND path IS NOT NULL AND id IN (SELECT value FROM json_each(?)) ORDER BY id`, draftID, string(ids))
	if err != nil {
		return nil, err
	}
	out := make([]DraftFile, 0, len(rows.Values))
	for _, r := range rows.Values {
		out = append(out, DraftFile{ID: store.Int(r[0]), Filename: store.Str(r[1]), ContentType: store.Str(r[2]), Path: store.Str(r[3])})
	}
	return out, nil
}

// RemoveAttachment deletes the attachment from the draft and its file.
func (s *Service) RemoveAttachment(ctx context.Context, draftID, attachmentID int64) error {
	_, err := s.removeAttachment(ctx, draftID, attachmentID, -1)
	return err
}

// removeAttachment is RemoveAttachment; a rev >= 0 removes only from that
// revision (else ErrStaleDraft). It returns the draft's revision after it.
func (s *Service) removeAttachment(ctx context.Context, draftID, attachmentID, rev int64) (int64, error) {
	s.editMu.Lock()
	defer s.editMu.Unlock()
	if err := s.checkRevision(ctx, draftID, rev); err != nil {
		return 0, err
	}
	rows, err := s.db.Query(ctx, "SELECT path FROM draft_attachments WHERE id = ? AND draft_id = ?", attachmentID, draftID)
	if err != nil {
		return 0, err
	}
	if len(rows.Values) == 0 {
		return 0, fmt.Errorf("attachment %d not found in draft %d", attachmentID, draftID)
	}
	if _, err := s.db.DurableTransaction(ctx, []sqlite.Statement{
		{SQL: "DELETE FROM draft_attachments WHERE id = ?", Args: []any{attachmentID}}, bumpRevision(ctx, draftID)}); err != nil {
		return 0, err
	}
	s.programChanged(ctx, nil) // removed: the file left behind changes nothing shown
	s.draftChanged(ctx, draftID)
	if err := os.Remove(store.Str(rows.Values[0][0])); err != nil && !os.IsNotExist(err) {
		return 0, err
	}
	return s.draftRevision(ctx, draftID)
}

func (s *Service) deleteDraft(ctx context.Context, id int64) error {
	copies := s.serverDraftAccounts(ctx, id)
	r, err := s.db.DurableExecute(ctx, "DELETE FROM drafts WHERE id = ?", id) // attachments cascade; server copies are let go
	if err != nil {
		return err
	}
	if r.Changes == 0 {
		return fmt.Errorf("draft %d not found", id)
	}
	s.bus.Publish(events.Event{Type: events.DraftsChanged})
	s.serverDraftFlush.Delete(id)
	s.draftGone(copies)
	return os.RemoveAll(s.draftDir(id))
}

// threadHeaders sets o's In-Reply-To and References for a reply or forward
// draft d, as its message is sent, and returns the source's Message-ID ("" for
// none: a new draft, or a source gone or without one).
func (s *Service) threadHeaders(ctx context.Context, d Draft, o *mail.Outgoing) (string, error) {
	if d.SourceMessageID == 0 || d.Mode != "reply" && d.Mode != "reply_all" && d.Mode != "forward" {
		return "", nil
	}
	rows, err := s.db.Query(ctx, "SELECT message_id, refs FROM messages WHERE id = ?", d.SourceMessageID)
	if err != nil || len(rows.Values) == 0 || store.Str(rows.Values[0][0]) == "" {
		return "", err
	}
	id := store.Str(rows.Values[0][0])
	if d.Mode == "forward" {
		// A forward is not a reply (RFC 5322 3.6.4), and its recipient may be new
		// to the thread: the original's ID keeps it in the conversation without
		// listing the earlier mail's. GetThread recognizes a forward by this shape.
		o.References = []string{id}
	} else {
		o.InReplyTo = id
		o.References = append(strings.Fields(store.Str(rows.Values[0][1])), id)
	}
	return id, nil
}

// draftFiles reads the draft's files from its directory: its attachments,
// and its body images with ContentID set and Inline.
func (s *Service) draftFiles(ctx context.Context, draftID int64) ([]mail.Attachment, error) {
	atts, err := s.db.Query(ctx, "SELECT filename, content_type, path, cid FROM draft_attachments WHERE draft_id = ? ORDER BY id", draftID)
	if err != nil {
		return nil, err
	}
	var out []mail.Attachment
	for _, a := range atts.Values {
		data, err := os.ReadFile(store.Str(a[2]))
		if err != nil {
			return nil, err
		}
		part := mail.Attachment{Filename: store.Str(a[0]), ContentType: store.Str(a[1]), Data: data}
		if cid := store.Str(a[3]); cid != "" {
			part.ContentID, part.Inline = cid, true
		}
		out = append(out, part)
	}
	return out, nil
}

// recipients validates the draft's addresses and returns the bare envelope
// recipients, To, Cc and Bcc together without duplicates.
func recipients(d Draft) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, l := range [][]string{d.To, d.Cc, d.Bcc} {
		for _, a := range l {
			p, err := netmail.ParseAddress(a)
			if err != nil {
				return nil, fmt.Errorf("invalid address %q", a)
			}
			if k := strings.ToLower(p.Address); !seen[k] {
				seen[k] = true
				out = append(out, p.Address)
			}
		}
	}
	if len(out) == 0 {
		return nil, errors.New("the message has no recipients")
	}
	return out, nil
}

// errSendChanged: the draft or the checking plugins changed since the check.
var errSendChanged = errors.New("draft or send checks changed")

// Send moves the draft into the outbox; the next sync submits it. Nothing is
// sent and the draft stays when validation or building fails. Plugins'
// message.beforeSend handlers check it first (hooks.go): a block returns
// *SendBlockedError, warnings *SendWarningsError (see SendAcknowledged).
// A draft changed during the checks is checked again; changed twice in a
// row, Send returns ErrStaleDraft.
func (s *Service) Send(ctx context.Context, draftID int64) error {
	ctx, end, err := s.begin(ctx, 0) // Close cancels the checks and waits
	if err != nil {
		return err
	}
	defer end()
	return s.send(ctx, draftID, -1, apiSend(ctx, "Send", draftID, s.secrets.Redact))
}

// SendLater is SendRevision, or SendAcknowledgedRevision for a digest, that
// holds the message in the outbox until at (ADR 0042): until it is sent it is
// listed with its OutboxItem.SendAt and CancelOutbox takes it back. Only a
// running backend sends it, so one due while Godwit was closed goes when it
// starts (OutboxExpiry still counts from at). The send checks run now, on
// the draft that is sent. Only Godwit's interface can call it (rpcbind
// uiOnly); the audit row, written with the item, says when it is due.
func (s *Service) SendLater(ctx context.Context, draftID, revision int64, at time.Time, digest string) error {
	if at.IsZero() {
		return errors.New("send later: no time given")
	}
	e, ok := apiAudit(ctx, "SendLater", draftID)
	if !ok {
		e.Source = AuditUI // uiOnly: the caller is the interface's user, audited even in process
	}
	e.Reason = "scheduled for " + at.UTC().Format(time.RFC3339)
	rs := &ruleSend{at: at, stmts: []sqlite.Statement{gateway.Audit(e, s.secrets.Redact)}}
	if digest != "" {
		return s.sendAcknowledged(ctx, draftID, max(revision, 0), digest, rs)
	}
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return err
	}
	defer end()
	return s.send(ctx, draftID, max(revision, 0), rs)
}

func latest(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// apiSend is a send over the Local API: queued, the mail leaves unattended,
// so its audit row (apiAudit) goes in with the outbox item; nil for none.
func apiSend(ctx context.Context, action string, draftID int64, redact func(string) string) *ruleSend {
	if e, ok := apiAudit(ctx, action, draftID); ok {
		return &ruleSend{stmts: []sqlite.Statement{gateway.Audit(e, redact)}}
	}
	return nil
}

// send is Send inside a begun call. A want >= 0 sends only that revision:
// any other is ErrStaleDraft. rs is a rule's send, nil for the user's.
func (s *Service) send(ctx context.Context, draftID, want int64, rs *ruleSend) error {
	for changes := 0; ; {
		cs := s.sendCheckers()
		rev := want // no checks: the draft as it is when queued (want < 0), or that revision
		if len(cs) > 0 {
			s.editMu.Lock()
			d, err := s.GetDraft(ctx, draftID)
			if err == nil {
				err = s.checkWritable(ctx, draftID) // queued already: nothing to check
			}
			s.editMu.Unlock()
			if err != nil {
				return err
			}
			if want >= 0 && d.Revision != want {
				return ErrStaleDraft
			}
			if err := s.expandDraft(ctx, &d); err != nil {
				return err // the checks see what is sent
			}
			if _, err := recipients(d); err != nil {
				return err // not sendable: nothing to check
			}
			warns, err := s.runSendChecks(ctx, d, cs)
			if err != nil {
				return err
			}
			if len(warns) > 0 {
				c := SendCheck{DraftID: draftID, Revision: d.Revision, Plugins: checkerIDs(cs), Warnings: warns}
				c.Digest = sendDigest(c)
				s.keepSendCheck(c)
				return &SendWarningsError{Check: c.clone()}
			}
			rev = d.Revision
		}
		err := s.enqueue(ctx, draftID, rev, checkerIDs(cs), rs)
		if !errors.Is(err, errSendChanged) {
			return err
		}
		if changes++; changes == 2 {
			return ErrStaleDraft
		}
	}
}

// preparedSend is a draft rendered into RFC 5322 bytes, ready to be written
// to the outbox once its revision is checked under the edit lock.
type preparedSend struct {
	draft     Draft
	rcpts     []string
	slSent    []sqlite.Statement
	raw       []byte
	messageID string
}

// prepareOutgoing expands d, validates it (receive-only, recipient syntax,
// SimpleLogin/Apple Relay, size limit), seals it with OpenPGP when asked, and
// renders the message bytes. Running it outside enqueue's locks lets gpg wait
// for a passphrase without blocking edits, plugins or Wit.
func (s *Service) prepareOutgoing(ctx context.Context, draftID int64, d Draft, rs *ruleSend) (preparedSend, error) {
	from := d.From // before an alias rewrites it: the address the user picked
	if err := s.expandDraft(ctx, &d); err != nil {
		return preparedSend{}, err
	}
	// Keep the draft before SimpleLogin swaps recipients for reverse aliases:
	// OpenPGP encrypts to the recipients the user addressed (ADR 0046).
	pgpDraft := d
	slSent, err := s.simpleLoginOutgoing(ctx, &d) // from an alias: From and recipients as SimpleLogin needs them
	if err != nil {
		return preparedSend{}, err
	}
	if err := s.appleRelayOutgoing(ctx, &d); err != nil { // to Apple's relay: as it accepts it (ADR 0058)
		return preparedSend{}, err
	}
	rcpts, err := recipients(d) // the envelope has the restored addresses
	if err != nil {
		return preparedSend{}, err
	}
	cids := mail.CIDs(d.HTML)
	imgs := map[string]mail.Attachment{}
	if d.Format != FormatPlain {
		if imgs, err = s.signatureImages(ctx, cids, false); err != nil {
			return preparedSend{}, err
		}
	}
	atts, err := s.db.Query(ctx, `SELECT filename, content_type, path, cid, size FROM draft_attachments
		WHERE draft_id = ? AND (cid IS NULL OR cid IN (SELECT value FROM json_each(?))) ORDER BY id`, draftID, encodeList(cids))
	if err != nil {
		return preparedSend{}, err
	}
	total := int64(len(d.HTML))
	if d.Format != FormatPlain {
		for _, a := range imgs {
			total += int64(a.Size)
		}
	}
	for _, a := range atts.Values {
		total += store.Int(a[4])
	}
	if total > attachLimit {
		return preparedSend{}, ErrTooLarge
	}
	acc, err := s.account(ctx, d.AccountID)
	if err != nil {
		return preparedSend{}, err
	}
	if acc.ReceiveOnly {
		return preparedSend{}, ErrReceiveOnly
	}
	if rs != nil && rs.from != "" && !strings.EqualFold(sendAddress(acc, from), rs.from) {
		return preparedSend{}, ErrStaleDraft // confirmed as another sender (#1082)
	}
	// A rule's forward is never signed or encrypted: it goes unattended, with
	// no one there to give gpg-agent a passphrase (ADR 0046). Checked only
	// after receive-only and size limits so gpg is not invoked for rejected sends.
	var pgp *mail.OpenPGP
	if rs == nil || rs.ruleID == 0 {
		if pgp, err = s.outgoingOpenPGP(ctx, pgpDraft); err != nil {
			return preparedSend{}, err
		}
	}
	// From is the account's or its identity's (GetDraft); the envelope sender
	// stays the account's own address (sendItem).
	o := mail.Outgoing{From: d.From, ReplyTo: d.ReplyTo,
		To: d.To, Cc: d.Cc, Bcc: d.Bcc, Subject: d.Subject, HTML: d.HTML, Plain: d.Format == FormatPlain, OpenPGP: pgp}
	if rs != nil && rs.ruleID != 0 {
		o.Header = map[string]string{mail.RuleHeader: strconv.FormatInt(rs.ruleID, 10)}
	}
	if _, err := s.threadHeaders(ctx, d, &o); err != nil {
		return preparedSend{}, err
	}
	if len(imgs) > 0 {
		if imgs, err = s.signatureImages(ctx, cids, true); err != nil {
			return preparedSend{}, err
		}
	}
	for _, a := range atts.Values {
		data, err := os.ReadFile(store.Str(a[2]))
		if err != nil {
			return preparedSend{}, err
		}
		part := mail.Attachment{ContentType: store.Str(a[1]), Data: data}
		if cid := store.Str(a[3]); cid != "" {
			part.ContentID, part.Inline = cid, true
			imgs[cid] = part
		} else {
			part.Filename = store.Str(a[0])
			o.Attachments = append(o.Attachments, part)
		}
	}
	for _, cid := range cids {
		if part, ok := imgs[cid]; ok {
			o.Related = append(o.Related, part)
			delete(imgs, cid) // each once, in body order
		}
	}
	date := s.clk().Now()
	if rs != nil && !rs.at.IsZero() {
		// Dated when it is due, as it would be if sent then.
		date = latest(rs.at, date)
	}
	raw, messageID, err := mail.Build(o, date)
	if err != nil {
		return preparedSend{}, err
	}
	if int64(len(raw)) > attachLimit { // encoding, headers and the text part count too
		return preparedSend{}, ErrTooLarge
	}
	return preparedSend{draft: d, rcpts: rcpts, slSent: slSent, raw: raw, messageID: messageID}, nil
}

// enqueue queues the draft if it is still at revision rev (any, if rev < 0)
// and the checking plugins are still checked, else errSendChanged. Plugin
// changes wait from the comparison until the draft is queued. The item holds
// the draft, read-only, and is sent once UndoSendWindow has passed; a draft
// queued already is ErrStaleDraft. A rule's send (rs) carries its marker
// header and writes rs.stmts with the item, in one transaction.
func (s *Service) enqueue(ctx context.Context, draftID, rev int64, checked []string, rs *ruleSend) error {
	if err := s.prepareSimpleLoginSend(ctx, draftID, rev); err != nil { // its network before the locks
		return err
	}
	// OpenPGP key lookup and sealing (which may wait up to gpg.UserTimeout for
	// the user's passphrase) run outside editMu, pluginsMu and runLedger.hold:
	// snapshot under editMu, build outside all locks, then re-check under lock.
	var (
		pre     *preparedSend
		snapRev int64
		snapPGP AccountOpenPGP
	)
	if rs == nil || rs.ruleID == 0 {
		s.editMu.Lock()
		snap, snapErr := s.GetDraft(ctx, draftID)
		if snapErr == nil {
			snapErr = s.checkWritable(ctx, draftID)
		}
		if snapErr == nil && rev >= 0 && snap.Revision != rev {
			snapErr = errSendChanged
		}
		var pgpCfg AccountOpenPGP
		if snapErr == nil && (snap.OpenPGP.Sign || snap.OpenPGP.Encrypt != OpenPGPEncryptOff) {
			pgpCfg, snapErr = s.accountOpenPGP(ctx, snap.AccountID)
		}
		s.editMu.Unlock()
		if snapErr != nil {
			return snapErr
		}
		if snap.OpenPGP.Sign || snap.OpenPGP.Encrypt != OpenPGPEncryptOff {
			p, err := s.prepareOutgoing(ctx, draftID, snap, rs)
			if err != nil {
				return err
			}
			pre, snapRev, snapPGP = &p, snap.Revision, pgpCfg
		}
	}
	release, err := s.stopDraftRuns(ctx, draftID) // Wit proposes nothing for the queued draft
	if err != nil {
		return err
	}
	defer release()
	s.editMu.Lock() // enters the outbox once, with the draft as it is now
	defer s.editMu.Unlock()
	s.pluginsMu.RLock()
	defer s.pluginsMu.RUnlock()
	d, err := s.GetDraft(ctx, draftID)
	if err != nil {
		return err
	}
	if err := s.checkWritable(ctx, draftID); err != nil {
		return err
	}
	if (rev >= 0 && d.Revision != rev) || !slices.Equal(checkerIDs(s.sendCheckersLocked()), checked) {
		return errSendChanged
	}
	var p preparedSend
	if pre != nil {
		if d.Revision != snapRev {
			return errSendChanged
		}
		curPGP, err := s.accountOpenPGP(ctx, d.AccountID)
		if err != nil {
			return err
		}
		if curPGP != snapPGP {
			return errSendChanged
		}
		p = *pre
	}
	if afterDraftLoad != nil {
		afterDraftLoad()
	}
	if pre == nil {
		p, err = s.prepareOutgoing(ctx, draftID, d, rs)
		if err != nil {
			return err
		}
	}
	var stmts []sqlite.Statement
	if rs != nil {
		stmts = rs.stmts
	}
	stmts = append(slices.Clone(stmts), p.slSent...) // the alias was used to send, with the item
	now := s.clk().Now()
	sendAfter, sendAt := now.Add(UndoSendWindow), any(nil)
	if rs != nil && !rs.at.IsZero() {
		// Never before the undo window ends.
		sendAt, sendAfter = rs.at.UnixMilli(), latest(rs.at, sendAfter)
	}
	// A path of its own: an item taken back removes its file after the draft is
	// writable again, so it may be queued again first.
	rawPath := filepath.Join(s.dataDir, "outbox", strconv.FormatInt(draftID, 10)+"-"+rand.Text()+".eml")
	// Durable (file and directory entry) before the item is sent from it.
	if err := store.WriteFileAtomic(rawPath, p.raw); err != nil {
		return err
	}
	if p.draft.SourceMessageID != 0 && (p.draft.Mode == "reply" || p.draft.Mode == "reply_all") {
		// last_insert_rowid() here is the outbox item, inserted just before.
		stmts = append([]sqlite.Statement{{SQL: `INSERT INTO reply_records(thread_id, outbox_id, at)
			SELECT thread_id, last_insert_rowid(), max(?, COALESCE(date, 0)) FROM messages WHERE id = ? AND thread_id IS NOT NULL`,
			Args: []any{s.clk().Now().Unix(), p.draft.SourceMessageID}}}, stmts...)
	}
	if _, err := s.db.DurableTransaction(ctx, append([]sqlite.Statement{
		{SQL: "UPDATE drafts SET scheduled_for = NULL WHERE id = ? AND scheduled_for IS NOT NULL", Args: []any{draftID}},
		{SQL: `INSERT INTO outbox(account_id, message_id_hdr, raw_path, rcpts, state, subject, created_at,
		draft_id, send_after, send_at) VALUES (?, ?, ?, ?, 'queued', ?, ?, ?, ?, ?)`,
			Args: []any{p.draft.AccountID, p.messageID, rawPath, encodeList(p.rcpts), p.draft.Subject, now.Unix(), draftID,
				sendAfter.UnixMilli(), sendAt}}}, stmts...)); err != nil {
		os.Remove(rawPath)
		return err
	}
	s.bus.Publish(events.Event{Type: events.OutboxChanged, AccountID: p.draft.AccountID})
	s.wakeSender(p.draft.AccountID) // arm the deadline even during a long fetch
	s.wakeWorker(p.draft.AccountID)
	return nil
}
