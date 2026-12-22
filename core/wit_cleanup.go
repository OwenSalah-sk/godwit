package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/godwit-email/godwit/core/ai"
	"github.com/godwit-email/godwit/core/store"
)

// Wit's cleanup tools (ADR 0071): delete_mail, propose_cleanup,
// undo_cleanup and cleanup_record, and the triage tools that change mail at
// once and record what undo_cleanup reverses.

// filterProp is a MailFilter as the model writes it.
var filterProp = object(map[string]any{
	"account_id":      intProp,
	"folder_id":       map[string]any{"type": "integer", "description": "a folder_id storage_usage gave"},
	"from":            map[string]any{"type": "string", "description": "a sender's address, or a domain (example.com)"},
	"before":          map[string]any{"type": "string", "description": "YYYY-MM-DD: mail received before this day"},
	"larger_than":     map[string]any{"type": "integer", "description": "bytes"},
	"has_attachments": map[string]any{"type": "boolean"},
})

type witFilter struct {
	AccountID      int64  `json:"account_id"`
	FolderID       int64  `json:"folder_id"`
	From           string `json:"from"`
	Before         string `json:"before"`
	LargerThan     int64  `json:"larger_than"`
	HasAttachments bool   `json:"has_attachments"`
}

func (f *witFilter) filter() (*MailFilter, error) {
	if f == nil {
		return nil, nil
	}
	out := &MailFilter{AccountID: f.AccountID, FolderID: f.FolderID, From: f.From, LargerThan: f.LargerThan, HasAttachments: f.HasAttachments}
	if f.Before != "" {
		t, err := time.ParseInLocation(time.DateOnly, f.Before, time.Local)
		if err != nil {
			return nil, fmt.Errorf("before: %w", err)
		}
		out.Before = t
	}
	return out, nil
}

// witIDs maps the mail ids the run's tools gave to message IDs.
func (s *Service) witIDs(ctx context.Context, cites []int) ([]int64, error) {
	out := make([]int64, 0, len(cites))
	for _, c := range cites {
		id, err := s.mailOf(ctx, runOf(ctx), c)
		if err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, nil
}

var witTriage = []struct {
	name, desc, action, feature string
	change                      func(s *Service, ctx context.Context, ids []int64) error
}{
	{"move_to_trash", "Move messages to the Trash folder by their ids, at once." + trashProtected, CleanupTrash, "delete",
		func(s *Service, ctx context.Context, ids []int64) error { return s.Delete(ctx, ids) }},
	{"archive_mail", "Archive messages by their ids, at once.", CleanupArchive, "archive",
		func(s *Service, ctx context.Context, ids []int64) error { return s.MoveToRole(ctx, ids, "archive") }},
	{"mark_as_spam", "Mark messages as spam (move them to Junk) by their ids, at once." + trashProtected, CleanupSpam, "junk",
		func(s *Service, ctx context.Context, ids []int64) error { return s.MoveToRole(ctx, ids, "junk") }},
	{"mark_as_read", "Mark messages as read by their ids, at once.", CleanupRead, "read",
		func(s *Service, ctx context.Context, ids []int64) error {
			return s.SetFlags(ctx, ids, []string{`\Seen`}, nil)
		}},
	{"mark_as_unread", "Mark messages as unread by their ids, at once.", CleanupUnread, "unread",
		func(s *Service, ctx context.Context, ids []int64) error {
			return s.SetFlags(ctx, ids, nil, []string{`\Seen`})
		}},
	{"star_mail", "Star (flag) messages by their ids, at once.", CleanupStar, "star",
		func(s *Service, ctx context.Context, ids []int64) error {
			return s.SetFlags(ctx, ids, []string{`\Flagged`}, nil)
		}},
}

const triageUndo = " It is recorded in the cleanup record: undo_cleanup with the batch_ids it returns puts the mail back as it was."

const trashProtected = " Trash and Junk may be emptied for good later, so protected mail (starred, answered, in conversations the user wrote in, from people the user wrote to) is left where it is, and it fails when the user does not let AI delete mail."

func (s *Service) registerCleanupTools() {
	read := func(name, desc string, schema map[string]any, run func(context.Context, json.RawMessage) (any, error)) {
		s.mustRegister(toolDesc{Spec: ai.ToolSpec{Name: name, Description: desc, Schema: schema, Run: run}})
	}
	for _, t := range witTriage {
		read(t.name, t.desc+triageUndo, object(map[string]any{"ids": map[string]any{"type": "array", "items": intProp, "minItems": 1}}, "ids"),
			func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in struct {
					IDs []int `json:"ids"`
				}
				if err := json.Unmarshal(raw, &in); err != nil {
					return nil, err
				}
				ids, err := s.witIDs(ctx, in.IDs)
				if err != nil {
					return nil, err
				}
				var skipped map[string]int
				if t.action == CleanupTrash || t.action == CleanupSpam {
					if ids, skipped, err = s.trashable(ctx, ids); err != nil {
						return nil, err
					}
				}
				byAcc, err := s.byAccount(ctx, ids)
				if err != nil {
					return nil, err
				}
				applied := 0
				var batches []int64
				var errs []error
				for acc, ids := range byAcc {
					if err := s.requireFeature(ctx, acc, ActionFeatures[t.feature]); err != nil {
						errs = append(errs, err)
						continue
					}
					b, err := s.triage(ctx, t.action, "", ids, func() error { return t.change(s, ctx, ids) })
					if err != nil {
						errs = append(errs, err)
						continue
					}
					applied, batches = applied+len(ids), append(batches, b)
				}
				if applied == 0 && len(errs) > 0 {
					return nil, errors.Join(errs...)
				}
				res := map[string]any{"applied": applied, "batch_ids": batches}
				if len(skipped) > 0 {
					res["skipped_protected"] = skipped
				}
				if len(errs) > 0 {
					res["failed"], res["error"] = len(ids)-applied, errors.Join(errs...).Error()
				}
				return res, nil
			})
	}
	read("delete_mail", "Delete mail for good, by ids or a filter (as storage_usage reports it), with a reason. "+
		"The mail leaves the user's lists now and is deleted for good when its hold ends (days, set by the user); until then the user, or you with undo_cleanup, can take it back. "+
		"Starred, answered and recent mail, mail in conversations the user wrote in and mail from people the user wrote to is never deleted: the receipt counts what was skipped and why. "+
		"When the user is here, prefer propose_cleanup, which lets them check the list first. "+
		"A large delete, or any when the user asked to confirm deletes, comes back as a cleanup list for them to confirm instead (cleanup_list). "+
		"Tell the user the receipt as it is: how many, how big, from whom, and the date it is deleted for good.",
		object(map[string]any{
			"ids":    map[string]any{"type": "array", "items": intProp},
			"filter": filterProp,
			"reason": stringProp,
		}, "reason"),
		func(ctx context.Context, raw json.RawMessage) (any, error) {
			var in struct {
				IDs    []int      `json:"ids"`
				Filter *witFilter `json:"filter"`
				Reason string     `json:"reason"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			ids, err := s.witIDs(ctx, in.IDs)
			if err != nil {
				return nil, err
			}
			f, err := in.Filter.filter()
			if err != nil {
				return nil, err
			}
			r, err := s.DeleteMail(ctx, DeleteRequest{IDs: ids, Filter: f, Reason: in.Reason})
			if err != nil && r.BatchID == 0 {
				return nil, err
			}
			if err != nil { // some accounts held their mail
				out := witReceipt(r)
				out["error"] = err.Error()
				return out, nil
			}
			if r.List != nil {
				return map[string]any{"cleanup_list": witList(*r.List), "skipped": r.Skipped,
					"note": "Nothing was deleted: the list is shown to the user, who confirms it."}, nil
			}
			return witReceipt(r), nil
		})
	read("propose_cleanup", "Show the user a cleanup list to confirm: the mail by ids or a filter, suggested for deletion and checked, "+
		"and maybe_ids, mail that may still be of use, unchecked. Protected mail (starred, answered, recent, from people the user wrote to) shows unchecked in a group of its own. "+
		"The user checks and confirms it on the card: what they confirm is deleted for good at once. Nothing is deleted until then.",
		object(map[string]any{
			"ids":       map[string]any{"type": "array", "items": intProp},
			"maybe_ids": map[string]any{"type": "array", "items": intProp},
			"filter":    filterProp,
			"reason":    stringProp,
		}, "reason"),
		func(ctx context.Context, raw json.RawMessage) (any, error) {
			var in struct {
				IDs    []int      `json:"ids"`
				Maybe  []int      `json:"maybe_ids"`
				Filter *witFilter `json:"filter"`
				Reason string     `json:"reason"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			ids, err := s.witIDs(ctx, in.IDs)
			if err != nil {
				return nil, err
			}
			maybe, err := s.witIDs(ctx, in.Maybe)
			if err != nil {
				return nil, err
			}
			f, err := in.Filter.filter()
			if err != nil {
				return nil, err
			}
			l, err := s.ProposeCleanup(ctx, ProposeRequest{IDs: ids, Maybe: maybe, Filter: f, Reason: in.Reason})
			if err != nil {
				return nil, err
			}
			return map[string]any{"cleanup_list": witList(l), "note": "The list is shown to the user on a card; nothing is deleted until they confirm it."}, nil
		})
	read("undo_cleanup", "Take back a batch of the cleanup record by its batch_id: a delete whose hold has not ended, or a triage change (trash, archive, spam, read, unread, star). "+
		"message_ids limits it to some of its messages. Mail the user changed since is left as it is.",
		object(map[string]any{"batch_id": intProp, "message_ids": map[string]any{"type": "array", "items": intProp}}, "batch_id"),
		func(ctx context.Context, raw json.RawMessage) (any, error) {
			var in struct {
				BatchID int64   `json:"batch_id"`
				IDs     []int64 `json:"message_ids"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			u, err := s.UndoCleanup(ctx, in.BatchID, in.IDs)
			if err != nil {
				return nil, err
			}
			return map[string]any{"restored": u.Restored, "changed_since": u.Changed, "already_deleted": u.Gone}, nil
		})
	read("cleanup_record", "What deletes and triage changes did, newest first: each batch's id, who made it, the reason given, how many messages and bytes, "+
		"how many are held, deleted for good or undone, and when it is deleted for good. batch_id reads one batch with its messages.",
		object(map[string]any{"batch_id": intProp}),
		func(ctx context.Context, raw json.RawMessage) (any, error) {
			var in struct {
				BatchID int64 `json:"batch_id"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			if in.BatchID != 0 {
				b, err := s.CleanupRecord(ctx, in.BatchID)
				if err != nil {
					return nil, err
				}
				var lines strings.Builder
				for _, it := range b.Items {
					fmt.Fprintf(&lines, "message %d · %s · %s · %s · %s · %s\n", it.MessageID, it.From, it.Subject, it.Date.Format(time.DateOnly), sizeText(it.Bytes), it.State)
				}
				out := witBatch(b)
				out["messages_list"] = ai.Untrusted(fmt.Sprintf("cleanup:%d", b.ID), lines.String(), false)
				return out, nil
			}
			bs, err := s.CleanupBatches(ctx)
			if err != nil {
				return nil, err
			}
			out := make([]map[string]any, len(bs))
			for i, b := range bs {
				out[i] = witBatch(b)
			}
			return map[string]any{"batches": out}, nil
		})
}

// byAccount groups message IDs by account.
func (s *Service) byAccount(ctx context.Context, ids []int64) (map[int64][]int64, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	r, err := s.db.Query(ctx, "SELECT id, account_id FROM messages WHERE id IN ("+sqlList(ids)+")")
	if err != nil {
		return nil, err
	}
	out := map[int64][]int64{}
	for _, v := range r.Values {
		acc := store.Int(v[1])
		out[acc] = append(out[acc], store.Int(v[0]))
	}
	return out, nil
}

func witReceipt(r DeleteReceipt) map[string]any {
	out := map[string]any{"batch_id": r.BatchID, "messages": r.Messages, "size": sizeText(r.Bytes),
		"senders": ai.Untrusted(fmt.Sprintf("cleanup-senders:%d", r.BatchID), strings.Join(r.Senders, ", "), false)}
	if r.Messages > 0 {
		out["deleted_for_good_on"] = r.Due.Format(time.DateOnly)
	}
	if len(r.Skipped) > 0 {
		out["skipped"] = r.Skipped
	}
	if r.TrashOnly > 0 {
		out["moved_to_trash_only"] = r.TrashOnly
		out["note"] = "Their server cannot delete mail for good: they stay in Trash."
	}
	return out
}

func witList(l CleanupList) map[string]any {
	var groups strings.Builder
	for _, g := range l.Groups {
		fmt.Fprintf(&groups, "%s · %s %s · %s · %d messages, %s\n", g.Kind, g.Name, g.Sender, g.Protected, g.Messages, sizeText(g.Bytes))
	}
	return map[string]any{"list_id": l.ID, "messages": l.Messages, "size": sizeText(l.Bytes),
		"groups": ai.Untrusted(fmt.Sprintf("cleanup-list:%d", l.ID), groups.String(), false)}
}

func witBatch(b CleanupBatch) map[string]any {
	out := map[string]any{"batch_id": b.ID, "source": b.Source, "action": b.Action, "confirmed_by_user": b.Confirmed,
		"created": b.Created.Format(time.DateTime), "messages": b.Messages, "size": sizeText(b.Bytes),
		"held": b.Held, "deleted": b.Deleted, "undone": b.Undone,
		"senders": ai.Untrusted(fmt.Sprintf("cleanup-senders:%d", b.ID), strings.Join(b.Senders, ", "), false)}
	if b.Reason != "" {
		out["reason_given"] = ai.Untrusted(fmt.Sprintf("cleanup-reason:%d", b.ID), b.Reason, false)
	}
	if !b.Due.IsZero() && b.Action == CleanupDelete {
		out["deleted_for_good_on"] = b.Due.Format(time.DateOnly)
	}
	return out
}
