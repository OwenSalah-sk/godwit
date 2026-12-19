package core

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	netmail "net/mail"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/core/ai"
	"github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/store"
)

// maxListedDrafts is how many drafts list_drafts returns, newest first.
const maxListedDrafts = 30

// registerDraftTools offers Ask the user's drafts: list_drafts and get_draft
// read them (drafts are local, never in search_mail), edit_draft proposes a
// change the user approves.
func (s *Service) registerDraftTools() {
	s.mustRegister(toolDesc{Spec: ai.ToolSpec{Name: "list_drafts",
		Description: "List the user's drafts, newest first: draft_id, account, recipients and subject. Drafts are not in search_mail. " +
			"Drafts queued to send are not listed. account_id narrows to one account.",
		Schema: object(map[string]any{"account_id": intProp}),
		Run:    s.listDraftsTool}})
	s.mustRegister(toolDesc{Spec: ai.ToolSpec{Name: "get_draft",
		Description: "Read a draft by its draft_id: recipients, subject, attachments (names and sizes), and the editable part of its body as HTML " +
			"(the quoted email and the signature are not shown, and edit_draft keeps them).",
		Schema: object(map[string]any{"draft_id": intProp}, "draft_id"),
		Run:    s.getDraftTool}})
	s.mustRegister(toolDesc{Spec: ai.ToolSpec{Name: "edit_draft",
		Description: "Propose changes to an existing draft: its subject, its To and Cc recipients (each replaced as a whole list), " +
			"and the editable part of its body as HTML (the whole of it, as get_draft shows it). Leave out what stays. " +
			"Give recipients as plain addresses, one per item. " +
			"The quoted email, the signature, Bcc, the sender and the attachments stay as they are. " +
			"The user approves the change before it is saved, and sends the draft themselves.",
		Schema: object(map[string]any{
			"draft_id": intProp,
			"subject":  stringProp,
			"to":       listProp,
			"cc":       listProp,
			"html":     map[string]any{"type": "string", "description": "The new editable body as HTML (paragraphs in <p>, line breaks with <br>)."},
		}, "draft_id")},
		Write: true, Exec: &executor{Prepare: s.prepareEditDraft, Apply: s.applyEditDraft}})
}

// draftQueued says whether draft id is in the outbox: read-only.
func (s *Service) draftQueued(ctx context.Context, id int64) (bool, error) {
	rows, err := s.db.Query(ctx, "SELECT 1 FROM outbox WHERE draft_id = ?", id)
	return err == nil && len(rows.Values) > 0, err
}

// untrustedDraft wraps a draft's text for the model: a draft may hold what a
// program, a reply's subject or a forward brought in.
func untrustedDraft(id int64, part, text string) string {
	return ai.Untrusted(fmt.Sprintf("draft:%d:%s", id, part), text, ai.SuspectInjection(text))
}

// learnRecipients teaches the masker the display names of ds's recipients:
// listed one an item, they are in no header line it reads (as a contact's
// name in search_contacts).
func (s *Service) learnRecipients(ds ...Draft) error {
	var names []string
	for _, d := range ds {
		for _, a := range slices.Concat(d.To, d.Cc) {
			if p, err := netmail.ParseAddress(a); err == nil && p.Name != "" {
				names = append(names, p.Name)
			}
		}
	}
	if len(names) == 0 {
		return nil
	}
	mk, err := s.masker()
	if err != nil {
		return err
	}
	return mk.LearnNames(names)
}

// untrustedList is untrustedDraft for a list of addresses, one a header line
// ("To: …", "Cc: …"; "" for none): a reply's recipients are the sender's
// headers, display names and all. As header lines, the masker learns their
// names again from a stored result (after a restart its names are gone).
func untrustedList(id int64, part string, l []string) string {
	if len(l) == 0 {
		return ""
	}
	head := strings.ToUpper(part[:1]) + part[1:] + ": "
	return untrustedDraft(id, part, head+strings.Join(l, "\n"+head))
}

func (s *Service) listDraftsTool(ctx context.Context, args json.RawMessage) (any, error) {
	var in struct {
		AccountID int64 `json:"account_id"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return nil, err
	}
	q := `SELECT id FROM drafts WHERE ` + s.accessScope(ctx).drafts("drafts") + `
		AND id NOT IN (SELECT draft_id FROM outbox WHERE draft_id IS NOT NULL)`
	var qa []any
	if in.AccountID != 0 {
		q += " AND account_id = ?"
		qa = append(qa, in.AccountID)
	}
	rows, err := s.db.Query(ctx, q+" ORDER BY updated_at DESC, id DESC LIMIT ?", append(qa, maxListedDrafts)...)
	if err != nil {
		return nil, err
	}
	runOf(ctx).scope.MarkReadMail()
	ds := make([]Draft, 0, len(rows.Values))
	for _, r := range rows.Values {
		d, err := s.GetDraft(ctx, store.Int(r[0]))
		if err != nil {
			return nil, err
		}
		ds = append(ds, d)
	}
	if err := s.learnRecipients(ds...); err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(ds))
	for _, d := range ds {
		out = append(out, map[string]any{"draft_id": d.ID, "account_id": d.AccountID, "mode": d.Mode,
			"to": untrustedList(d.ID, "to", d.To), "cc": untrustedList(d.ID, "cc", d.Cc),
			"subject": untrustedDraft(d.ID, "subject", d.Subject),
			"updated": d.UpdatedAt.Format(time.DateTime)})
	}
	return map[string]any{"drafts": out}, nil
}

func (s *Service) getDraftTool(ctx context.Context, args json.RawMessage) (any, error) {
	var in struct {
		DraftID int64 `json:"draft_id"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return nil, err
	}
	d, err := s.GetDraft(ctx, in.DraftID)
	if err != nil {
		return nil, fmt.Errorf("draft %d not found", in.DraftID)
	}
	queued, err := s.draftQueued(ctx, d.ID)
	if err != nil {
		return nil, err
	}
	runOf(ctx).scope.MarkReadMail()
	if err := s.learnRecipients(d); err != nil {
		return nil, err
	}
	editable, _, _ := mail.SplitDraft(d.HTML)
	atts := make([]map[string]any, 0, len(d.Attachments))
	for _, a := range d.Attachments {
		atts = append(atts, map[string]any{
			"filename":     untrustedDraft(d.ID, "attachment", a.Filename),
			"content_type": untrustedDraft(d.ID, "attachment_type", a.ContentType),
			"size":         a.Size,
		})
	}
	return map[string]any{"draft_id": d.ID, "account_id": d.AccountID, "mode": d.Mode,
		"to": untrustedList(d.ID, "to", d.To), "cc": untrustedList(d.ID, "cc", d.Cc),
		"subject": untrustedDraft(d.ID, "subject", d.Subject), "html": untrustedDraft(d.ID, "body", editable),
		"attachments": atts, "queued_to_send": queued}, nil
}

// editDraftArgs are edit_draft's recorded arguments: each field that changes,
// with what it was (old_*), so the card shows both; a field left out stays.
type editDraftArgs struct {
	DraftID    int64     `json:"draft_id"`
	Subject    *string   `json:"subject,omitempty"`
	OldSubject string    `json:"old_subject"` // always: the card names the draft by it
	To         *[]string `json:"to,omitempty"`
	OldTo      []string  `json:"old_to,omitempty"`
	Cc         *[]string `json:"cc,omitempty"`
	OldCc      []string  `json:"old_cc,omitempty"`
	HTML       *string   `json:"html,omitempty"`
	Old        string    `json:"old,omitempty"` // the editable body it replaces
}

// addresses checks each address of field.
func addresses(field string, l []string) ([]string, error) {
	out := make([]string, 0, len(l))
	for _, a := range l {
		a = strings.TrimSpace(a)
		if _, err := netmail.ParseAddress(a); err != nil {
			return nil, fmt.Errorf("invalid %s address %q", field, a)
		}
		out = append(out, a)
	}
	return out, nil
}

// prepareEditDraft binds the change to the draft's current revision (execute
// refuses it as stale if the draft changes, or goes to the outbox, before
// the user approves) and records only the fields that change.
func (s *Service) prepareEditDraft(ctx context.Context, _ Conversation, raw json.RawMessage) (prepared, error) {
	var in struct {
		DraftID int64     `json:"draft_id"`
		Subject *string   `json:"subject"`
		To      *[]string `json:"to"`
		Cc      *[]string `json:"cc"`
		HTML    *string   `json:"html"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return prepared{}, err
	}
	d, err := s.GetDraft(ctx, in.DraftID)
	if err != nil {
		return prepared{}, fmt.Errorf("draft %d not found", in.DraftID)
	}
	switch queued, err := s.draftQueued(ctx, d.ID); {
	case err != nil:
		return prepared{}, err
	case queued:
		return prepared{}, fmt.Errorf("draft %d is queued to send and cannot be edited", d.ID)
	}
	out := editDraftArgs{DraftID: d.ID, OldSubject: d.Subject}
	if in.Subject != nil {
		subject := strings.TrimSpace(*in.Subject)
		if subject == "" {
			return prepared{}, errors.New("subject cannot be empty: leave it out to keep it")
		}
		if subject != d.Subject {
			out.Subject = &subject
		}
	}
	if in.To != nil {
		to, err := addresses("to", *in.To)
		if err != nil {
			return prepared{}, err
		}
		if len(to) == 0 {
			return prepared{}, errors.New("to needs at least one recipient")
		}
		if !slices.Equal(to, d.To) {
			out.To, out.OldTo = &to, d.To
		}
	}
	if in.Cc != nil {
		cc, err := addresses("cc", *in.Cc)
		if err != nil {
			return prepared{}, err
		}
		if !slices.Equal(cc, d.Cc) {
			out.Cc, out.OldCc = &cc, d.Cc
		}
	}
	if in.HTML != nil {
		clean, err := s.cleanDraft(ctx, d.ID) // keeps the draft's own inline images
		if err != nil {
			return prepared{}, err
		}
		old, _, _ := mail.SplitDraft(d.HTML)
		if h := clean(ensureHTML(*in.HTML)); h != clean(old) {
			out.HTML, out.Old = &h, old
		}
	}
	if out.Subject == nil && out.To == nil && out.Cc == nil && out.HTML == nil {
		return prepared{}, fmt.Errorf("nothing to change: draft %d already is as asked", d.ID)
	}
	b, err := json.Marshal(out)
	if err != nil {
		return prepared{}, err
	}
	return prepared{Args: b, Summary: "Edit draft: " + cmp.Or(d.Subject, "(no subject)"),
		TargetKind: "draft", TargetID: d.ID, TargetVersion: d.Revision}, nil
}

// applyEditDraft writes the approved fields; the rest, and the body's quote
// and signature, are the bound revision's (execute's revision check fails the
// write if the draft changed since). Bcc, the identity, group_cc and the
// attachments stay.
func (s *Service) applyEditDraft(ctx context.Context, a Approval) ([]sqlite.Statement, any, any, error) {
	var in editDraftArgs
	if err := json.Unmarshal(a.Args, &in); err != nil {
		return nil, nil, nil, err
	}
	d, err := s.GetDraft(ctx, in.DraftID)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("draft %d: %w", in.DraftID, ErrDraftGone)
	}
	subject, to, cc, body := d.Subject, d.To, d.Cc, d.HTML
	if in.Subject != nil {
		subject = *in.Subject
	}
	if in.To != nil {
		to = *in.To
	}
	if in.Cc != nil {
		cc = *in.Cc
	}
	if in.HTML != nil {
		_, q, sig := mail.SplitDraft(d.HTML)
		body = mail.JoinDraft(*in.HTML, q, sig)
	}
	return []sqlite.Statement{{SQL: `UPDATE drafts SET subject = ?, to_addrs = ?, cc_addrs = ?, body_html = ?, updated_at = ?,
			revision = revision + 1, from_program = 1 WHERE id = ?`,
			Args: []any{subject, encodeList(to), encodeList(cc), body, time.Now().Unix(), d.ID}}},
		map[string]any{"edited": true, "draft_id": d.ID}, nil, nil
}
