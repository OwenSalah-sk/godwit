package core

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/store"
)

// DeleteDraft deletes the draft and its attachment files, cancelling the
// Wit runs of its conversations first. A draft in the outbox stays
// (ErrStaleDraft).
func (s *Service) DeleteDraft(ctx context.Context, id int64) error {
	release, err := s.stopDraftRuns(ctx, id)
	if err != nil {
		return err
	}
	defer release()
	s.editMu.Lock() // never while Send queues it
	defer s.editMu.Unlock()
	if err := s.checkWritable(ctx, id); err != nil {
		return err
	}
	return s.deleteDraft(ctx, id)
}

// stopDraftRuns cancels the runs in flight of draftID's conversations and
// waits for them, and for their approvals executing outside the ledger's lock, to end, so
// none settles into a deleted draft. It returns holding the ledger
// (runLedger.hold), so none starts until the caller has deleted the draft and
// releases it.
func (s *Service) stopDraftRuns(ctx context.Context, draftID int64) (release func(), err error) {
	return s.ledger.hold(ctx, func() ([]int64, error) {
		rows, err := s.db.Query(ctx, "SELECT r.id FROM runs r JOIN conversations c ON c.id = r.conversation_id WHERE c.draft_id = ?", draftID)
		if err != nil {
			return nil, err
		}
		ids := make([]int64, 0, len(rows.Values))
		for _, r := range rows.Values {
			ids = append(ids, store.Int(r[0]))
		}
		return ids, nil
	})
}

// SetDraftAccount moves the draft to accountID: it is sent as the
// account's default 发件身份 (none: its own address), the body's signature
// becomes that identity's or the account's, attachments and the reply's
// source stay, and the revision grows by one. revision must be the stored
// one (ErrStaleDraft).
func (s *Service) SetDraftAccount(ctx context.Context, id, accountID, revision int64) (Draft, error) {
	def, err := s.defaultIdentity(ctx, accountID)
	if err != nil {
		return Draft{}, err
	}
	var identityID int64
	if def != nil {
		identityID = def.ID
	}
	return s.setDraftFrom(ctx, id, accountID, identityID, revision, nil)
}

// SetDraftFrom sends the draft from accountID as its identity identityID
// (0: as the account's own address; ErrIdentityNotFound if it is not one
// of the account's), as the compose window's From menu picks it (ADR
// 0047). The body's signature becomes the identity's, or the account's
// when the identity has none. The identity's Reply-To replaces the draft's
// when the draft had none or the previous identity's; one the user typed
// stays. On a reply, an identity shown as a mailbox puts its address in Cc,
// and the previous one's leaves it (ADR 0052). Attachments and the reply's
// source stay, and the revision grows by one. revision must be the stored
// one (ErrStaleDraft).
func (s *Service) SetDraftFrom(ctx context.Context, id, accountID, identityID, revision int64) (Draft, error) {
	if err := s.auditMCPDraft(ctx, "SetDraftFrom", id, s.draftMoveFound(ctx), id, accountID, identityID, identityID); err != nil {
		return Draft{}, err
	}
	return s.setDraftFrom(ctx, id, accountID, identityID, revision, nil)
}

// draftMoveFound finds draft ? and account ? in the scope, and the
// account's identity ? (0: none) too.
func (s *Service) draftMoveFound(ctx context.Context) string {
	sc := s.accessScope(ctx)
	return "SELECT 1 FROM drafts d, accounts a WHERE d.id = ? AND a.id = ? AND " + sc.drafts("d") + " AND " + sc.accounts("a.id") +
		" AND (? = 0 OR EXISTS (SELECT 1 FROM identities i WHERE i.id = ? AND i.account_id = a.id))"
}

// setDraftFrom is SetDraftFrom, unaudited.
func (s *Service) setDraftFrom(ctx context.Context, id, accountID, identityID, revision int64, alias *SimpleLoginAlias) (Draft, error) {
	s.sigMu.Lock() // the signature read stays the one stored, its images with it (NewDraft)
	defer s.sigMu.Unlock()
	acc, err := s.account(ctx, accountID)
	if err != nil {
		return Draft{}, err
	}
	if acc.Kind == KindLocalArchive {
		return Draft{}, ErrLocalArchive
	}
	if acc.ReceiveOnly {
		return Draft{}, ErrReceiveOnly
	}
	from := &draftSender{accountID: accountID}
	if alias != nil {
		if !alias.hasMailbox(acc.Email) {
			return Draft{}, ErrSimpleLoginMailbox
		}
		from.alias = alias.Email
	}
	if identityID != 0 {
		identity, err := s.identity(ctx, identityID, accountID)
		if err != nil {
			return Draft{}, err
		}
		from.identity = &identity
	}
	sig, err := s.signatureOf(ctx, acc, from.identity)
	if err != nil {
		return Draft{}, err
	}
	return s.resign(ctx, id, revision, sig, from)
}

// SetDraftSignature puts signature signatureID in the body in place of the
// one it has, whatever the account sends it: 0 leaves the draft without one.
// The account, its 发件身份 and the rest stay, and the revision grows by one.
// revision must be the stored one (ErrStaleDraft).
func (s *Service) SetDraftSignature(ctx context.Context, id, signatureID, revision int64) (Draft, error) {
	s.sigMu.Lock() // the signature read stays the one stored, its images with it (NewDraft)
	defer s.sigMu.Unlock()
	var sig Signature
	if signatureID != 0 {
		var err error
		if sig, err = s.signature(ctx, signatureID); err != nil {
			return Draft{}, err
		}
	}
	return s.resign(ctx, id, revision, sig.HTML, nil)
}

// draftSender is the account a draft moves to and the 发件身份 it sends as
// there (nil: the account's own address), and the SimpleLogin alias it is
// sent from through that address ("" for none).
type draftSender struct {
	accountID int64
	identity  *Identity
	alias     string
}

// resign stores draft id at revision signed with sig (as stored, "" for none)
// and, if from is not nil, sent from there: the identity's Reply-To replaces
// the draft's when the draft had none or the previous identity's. The caller
// holds sigMu.
func (s *Service) resign(ctx context.Context, id, revision int64, sig string, from *draftSender) (Draft, error) {
	s.editMu.Lock()
	defer s.editMu.Unlock()
	d, err := s.GetDraft(ctx, id)
	if err != nil {
		return Draft{}, err
	}
	if err := s.checkWritable(ctx, id); err != nil {
		return Draft{}, err
	}
	if d.Revision != revision {
		return Draft{}, ErrStaleDraft
	}
	// A non-full program (godwit mcp, a plugin, Wit) must not move a draft to
	// an account whose defaults or missing key lower its OpenPGP protection.
	if from != nil && from.accountID != d.AccountID && fromProgram(ctx) == 1 && !s.fullRole(ctx) {
		rows, err := s.db.Query(ctx, "SELECT openpgp_sign, openpgp_encrypt FROM drafts WHERE id = ?", id)
		if err != nil {
			return Draft{}, err
		}
		var signCol, encCol any
		if len(rows.Values) > 0 {
			signCol, encCol = rows.Values[0][0], rows.Values[0][1]
		}
		next, err := s.draftOpenPGP(ctx, from.accountID, signCol, encCol)
		if err != nil {
			return Draft{}, err
		}
		if (d.OpenPGP.Sign && !next.Sign) || encryptRank[next.Encrypt] < encryptRank[d.OpenPGP.Encrypt] {
			return Draft{}, ErrOpenPGPDowngrade
		}
		if d.OpenPGP.Sign || d.OpenPGP.Encrypt != OpenPGPEncryptOff {
			a, err := s.accountOpenPGP(ctx, from.accountID)
			if err != nil {
				return Draft{}, err
			}
			if a.Key == "" {
				return Draft{}, ErrOpenPGPDowngrade
			}
		}
	}
	if from != nil && from.alias != "" && from.accountID == d.AccountID && d.IdentityID == 0 {
		return s.bindDraftAlias(ctx, id, revision, from.alias)
	}
	cids, err := s.draftCIDs(ctx, id) // the draft's own images stay in its body
	if err != nil {
		return Draft{}, err
	}
	st, err := s.loadSettings(ctx)
	if err != nil {
		return Draft{}, err
	}
	body := mail.SanitizeDraft(withSignature(d.HTML, sig, cids, st.SignatureDelimiter), cids)
	q, args := `UPDATE drafts SET body_html = ?, updated_at = ?,
		revision = revision + 1, from_program = MAX(from_program, ?) WHERE id = ? AND revision = ?`,
		[]any{body, time.Now().Unix(), fromProgram(ctx), id, revision}
	if from != nil {
		replyTo, identityID := d.ReplyTo, int64(0)
		if was := s.identityReplyTo(ctx, d.IdentityID); replyTo == "" || mail.AddrKey(replyTo) == mail.AddrKey(was) {
			replyTo = ""
			if from.identity != nil {
				replyTo = from.identity.ReplyTo
			}
		}
		if from.identity != nil {
			identityID = from.identity.ID
		}
		// A reply keeps the group of an identity shown as a mailbox in Cc
		// (ADR 0052): the address the last From choice added goes, the new one's comes.
		cc := d.Cc
		auto, err := s.draftGroupCc(ctx, id)
		if err != nil {
			return Draft{}, err
		}
		if isReply(d.Mode) {
			cc, auto = switchGroupCc(d.To, d.Cc, auto, from.identity)
		}
		q = `UPDATE drafts SET account_id = ?, identity_id = ?, reply_to = ?, cc_addrs = ?, group_cc = ?, body_html = ?, updated_at = ?,
		revision = revision + 1, from_program = MAX(from_program, ?) WHERE id = ? AND revision = ?`
		args = append([]any{from.accountID, nullID(identityID), replyTo, encodeList(cc), auto}, args...)
	}
	stmts := []sqlite.Statement{{SQL: q, Args: args}}
	if from != nil {
		stmts = append(stmts, draftAliasStmt(id, from.alias))
		stmts = append(stmts, sqlite.Statement{SQL: "DELETE FROM apple_relay_drafts WHERE draft_id = ? AND EXISTS (SELECT 1 FROM drafts WHERE id = ? AND revision = ?)",
			Args: []any{id, id, revision + 1}})
	}
	res, err := s.db.Transaction(ctx, stmts)
	if err != nil {
		return Draft{}, err
	}
	if res[0].Changes == 0 {
		return Draft{}, fmt.Errorf("draft %d changed or was deleted meanwhile", id)
	}
	s.programChanged(ctx, nil)
	s.draftChanged(ctx, id)
	return s.GetDraft(ctx, id)
}

// draftGroupCc is the Cc address a From choice added to draft id (drafts.group_cc), "" for none.
func (s *Service) draftGroupCc(ctx context.Context, id int64) (string, error) {
	rows, err := s.db.Query(ctx, "SELECT group_cc FROM drafts WHERE id = ?", id)
	if err != nil || len(rows.Values) == 0 {
		return "", err
	}
	return store.Str(rows.Values[0][0]), nil
}

// identityReplyTo is identity id's Reply-To, "" for none or no identity.
func (s *Service) identityReplyTo(ctx context.Context, id int64) string {
	if id == 0 {
		return ""
	}
	i, err := s.identity(ctx, id, 0)
	if err != nil {
		return ""
	}
	return i.ReplyTo
}

// SendRevision is Send for exactly that revision of the draft: if the stored
// one differs, nothing is sent and the error is ErrStaleDraft.
func (s *Service) SendRevision(ctx context.Context, draftID, revision int64) error {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return err
	}
	defer end()
	return s.send(ctx, draftID, max(revision, 0), apiSend(ctx, "SendRevision", draftID, s.secrets.Redact)) // a negative one would mean any
}

// ErrNotProgramDraft: ApproveDraft was asked for a draft no program wrote.
// approvalView is a program's draft as 批准并发送 would send it: its masking
// placeholders and link references restored, so the user approves the real
// recipients and text (ADR 0043). Godwit's own interface only: a program never
// gets back what masking hid from it. A draft that cannot be restored stays as
// stored; sending it is refused anyway.
func (s *Service) approvalView(ctx context.Context, d Draft) Draft {
	if !d.FromProgram || uiSessionFromContext(ctx) == nil {
		return d
	}
	x := d
	if s.expandDraft(ctx, &x) != nil {
		return d
	}
	return x
}

var ErrNotProgramDraft = errors.New("no program wrote this draft")

// ApproveDraft is the user's 批准并发送 on a draft a program wrote
// (FromProgram, ADR 0043): Send for exactly the revision the interface
// showed, else ErrStaleDraft, so a program's change after the user looked
// voids it; any other draft is ErrNotProgramDraft. Plugins' message.beforeSend
// checks run as for Send (warnings: SendAcknowledgedRevision, same revision),
// and the send is audited with its outbox item. Only the interface may call
// it (uiOnly): the approval stands for the user's click.
func (s *Service) ApproveDraft(ctx context.Context, draftID, revision int64) error {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return err
	}
	defer end()
	d, err := s.GetDraft(ctx, draftID)
	if err != nil {
		return err
	}
	if !d.FromProgram { // never cleared, so it holds until the send below
		return ErrNotProgramDraft
	}
	return s.send(ctx, draftID, max(revision, 0), apiSend(ctx, "ApproveDraft", draftID, s.secrets.Redact))
}

// SendAcknowledgedRevision is SendAcknowledged for exactly that revision of
// the draft: if the stored one differs, nothing is sent and the error is
// ErrStaleDraft.
func (s *Service) SendAcknowledgedRevision(ctx context.Context, draftID, revision int64, digest string) error {
	return s.sendAcknowledged(ctx, draftID, max(revision, 0), digest, apiSend(ctx, "SendAcknowledgedRevision", draftID, s.secrets.Redact))
}

// DeleteDraftIfEmpty deletes the draft, as DeleteDraft, if it is still at
// revision and holds nothing the user added: no attachments (but the images
// its quote came with), no text
// outside the quote and the signature, and the addresses and subject a new
// draft of its mode starts with (none for a new one; a reply's own). A
// draft with a send time (taken back from the outbox) is never empty. A
// draft Wit is working on (an assist run active, or an approval pending) is
// in use, never empty; one in the outbox is ErrStaleDraft. deleted reports
// whether it went.
func (s *Service) DeleteDraftIfEmpty(ctx context.Context, id, revision int64) (deleted bool, err error) {
	release, err := s.ledger.hold(ctx, nil) // no run starts or approval appears until the delete
	if err != nil {
		return false, err
	}
	defer release()
	s.editMu.Lock()
	defer s.editMu.Unlock()
	d, err := s.GetDraft(ctx, id)
	if err != nil {
		return false, err
	}
	if err := s.checkWritable(ctx, id); err != nil {
		return false, err
	}
	busy, err := s.db.Query(ctx, `SELECT 1 FROM conversations c JOIN runs r ON r.conversation_id = c.id
		WHERE c.draft_id = ? AND (r.state IN ('running', 'interrupted', 'resuming')
		OR EXISTS (SELECT 1 FROM approvals a WHERE a.run_id = r.id AND a.state = 'pending')) LIMIT 1`, id)
	if err != nil {
		return false, err
	}
	if len(busy.Values) > 0 {
		return false, nil
	}
	ed, quote, _ := mail.SplitDraft(d.HTML)
	if d.Revision != revision || !d.ScheduledFor.IsZero() || strings.TrimSpace(mail.HTMLToText(ed)) != "" { // TrimSpace trims U+00A0 too
		return false, nil
	}
	quoted, written := mail.CIDs(quote), mail.CIDs(ed)
	for _, a := range d.Attachments {
		// An image only the read-only quote shows came with the reply (copyQuoteImages), not from the user.
		if a.ContentID == "" || !slices.Contains(quoted, a.ContentID) || slices.Contains(written, a.ContentID) {
			return false, nil
		}
	}
	from := d.AccountID
	if d.SourceMessageID != 0 { // a receive-only account's mail was answered from another (buildDraft): rebuild it the same way
		r, err := s.db.Query(ctx, "SELECT m.account_id FROM messages m JOIN accounts a ON a.id = m.account_id WHERE m.id = ? AND a.receive_only = 1", d.SourceMessageID)
		if err != nil {
			return false, err
		}
		if len(r.Values) > 0 {
			from = store.Int(r.Values[0][0])
		}
	}
	fresh, err := s.buildDraft(ctx, from, d.Mode, d.SourceMessageID)
	if err != nil { // e.g. the source is gone: keep it
		return false, nil
	}
	if !slices.Equal(d.To, fresh.To) || !slices.Equal(d.Cc, fresh.Cc) || !slices.Equal(d.Bcc, fresh.Bcc) ||
		d.ReplyTo != fresh.ReplyTo || d.Subject != fresh.Subject {
		return false, nil
	}
	err = s.deleteDraft(ctx, id)
	return err == nil, err
}

// AddAttachmentAt is AddAttachment for exactly that revision of the draft
// (else ErrStaleDraft, nothing added); it returns the new revision. With
// inline, it adds an image for the body to show (AddAttachment).
func (s *Service) AddAttachmentAt(ctx context.Context, draftID, revision int64, srcPath string, inline bool) (DraftAttachment, int64, error) {
	if err := s.auditMCPDraft(ctx, "AddAttachmentAt", draftID, s.draftFound(ctx), draftID); err != nil {
		return DraftAttachment{}, 0, err
	}
	return s.addAttachmentFile(ctx, draftID, max(revision, 0), srcPath, inline)
}

// RemoveAttachmentAt is RemoveAttachment for exactly that revision of the
// draft (else ErrStaleDraft, nothing removed); it returns the new revision.
func (s *Service) RemoveAttachmentAt(ctx context.Context, draftID, attachmentID, revision int64) (int64, error) {
	return s.removeAttachment(ctx, draftID, attachmentID, max(revision, 0))
}
