package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/rpc"
)

// pickProps are delete_mail's and propose_cleanup's ways to pick mail: IDs,
// or a core.MailFilter, and the reason the user is shown.
const pickProps = `"message_ids":{"type":"array","items":{"type":"integer","minimum":1}},` +
	`"account_id":{"type":"integer","minimum":1},"folder_id":{"type":"integer","minimum":1},` +
	`"from":{"type":"string","minLength":1,"description":"a sender's address, or a domain such as example.com"},` +
	`"before":{"type":"string","description":"YYYY-MM-DD in the user's calendar: received before that day"},` +
	`"larger_than":{"type":"integer","minimum":1,"description":"bytes"},"has_attachments":{"type":"boolean"},` +
	`"reason":{"type":"string","minLength":1,"description":"why, in a sentence: shown to the user as your words"}`

// listExamples is how many messages a cleanup list's text names per group.
const listExamples = 3

// picked is the mail delete_mail or propose_cleanup picks.
type picked struct {
	IDs            []int64 `json:"message_ids"`
	AccountID      int64   `json:"account_id"`
	FolderID       int64   `json:"folder_id"`
	From           string  `json:"from"`
	Before         string  `json:"before"`
	LargerThan     int64   `json:"larger_than"`
	HasAttachments bool    `json:"has_attachments"`
	Reason         string  `json:"reason"`
}

// filter is p's filter, nil when it gives none.
func (p picked) filter() (*core.MailFilter, error) {
	f := core.MailFilter{AccountID: p.AccountID, FolderID: p.FolderID, From: p.From, LargerThan: p.LargerThan, HasAttachments: p.HasAttachments}
	if p.Before != "" {
		d, err := time.ParseInLocation(time.DateOnly, p.Before, time.Local)
		if err != nil {
			return nil, errors.New("invalid argument: before (expected YYYY-MM-DD)")
		}
		f.Before = d
	}
	if f == (core.MailFilter{}) {
		return nil, nil
	}
	return &f, nil
}

func deleteMail(ctx context.Context, c *rpc.Client, args json.RawMessage) (string, error) {
	var a picked
	if err := decode(args, &a); err != nil {
		return "", err
	}
	f, err := a.filter()
	if err != nil {
		return "", err
	}
	if len(a.IDs) == 0 && f == nil {
		return "", errors.New("give message_ids or a filter")
	}
	var r core.DeleteReceipt
	if err := c.Call(ctx, "DeleteMail", &r, core.DeleteRequest{IDs: a.IDs, Filter: f, Reason: a.Reason}); err != nil {
		return "", err
	}
	var b strings.Builder
	switch {
	case r.List != nil: // past the cap, or AI 删除邮件 is 只在我确认后删除; delete_mail has no card to confirm it on
		fmt.Fprintf(&b, "nothing deleted: the delete became cleanup list %d (%d messages, %s) for the user to confirm in Godwit; %s\n",
			r.List.ID, r.List.Messages, size(r.List.Bytes), openInGodwit(ctx, c, r.List.ID))
	case r.Messages == 0:
		b.WriteString("nothing deleted: no mail matched that may be deleted\n")
	default:
		fmt.Fprintf(&b, "batch %d · %d messages · %s · deleted for good on %s; until then undo_cleanup or the user takes it back\n",
			r.BatchID, r.Messages, size(r.Bytes), stamp(r.Due))
		untrusted(&b, fmt.Sprintf("batch-%d", r.BatchID), "senders", strings.Join(r.Senders, ", "))
		if r.TrashOnly > 0 {
			fmt.Fprintf(&b, "%d only moved to Trash: their server cannot delete mail for good\n", r.TrashOnly)
		}
	}
	skipped(&b, r.Skipped)
	return b.String(), nil
}

// skipped writes what a delete left alone, by reason.
func skipped(b *strings.Builder, by map[string]int) {
	if len(by) == 0 {
		return
	}
	var parts []string
	for _, k := range slices.Sorted(maps.Keys(by)) {
		parts = append(parts, fmt.Sprintf("%d %s", by[k], k))
	}
	fmt.Fprintf(b, "skipped, protected: %s\n", strings.Join(parts, ", "))
}

// openInGodwit raises Godwit's window on cleanup list id, as suggested, and
// says what the agent tells the user.
func openInGodwit(ctx context.Context, c *rpc.Client, id int64) string {
	if err := c.Call(ctx, "OpenCleanup", nil, id, nil); err != nil {
		return "Godwit could not show it (" + message(err) + "): ask the user to confirm it in Godwit"
	}
	return "Godwit's window shows it: ask the user to check it and confirm there"
}

func proposeCleanup(ctx context.Context, c *rpc.Client, args json.RawMessage) (string, error) {
	var a struct {
		picked
		Maybe []int64 `json:"maybe"`
	}
	if err := decode(args, &a); err != nil {
		return "", err
	}
	f, err := a.filter()
	if err != nil {
		return "", err
	}
	if len(a.IDs) == 0 && f == nil && len(a.Maybe) == 0 {
		return "", errors.New("give message_ids, a filter or maybe")
	}
	var l core.CleanupList
	if err := c.Call(ctx, "ProposeCleanup", &l, core.ProposeRequest{IDs: a.IDs, Filter: f, Maybe: a.Maybe, Reason: a.Reason}); err != nil {
		return "", err
	}
	if l.Messages == 0 {
		return "no mail matched: nothing to propose", nil
	}
	var b strings.Builder
	cleanupList(&b, l)
	if showsCards(ctx) {
		b.WriteString("nothing is deleted yet: the user checks the list on its card, whose button takes them to Godwit to confirm\n")
	} else {
		b.WriteString("nothing is deleted yet: " + openInGodwit(ctx, c, l.ID) + "\n")
	}
	return b.String(), nil
}

// cleanupList writes l: each group (a sender's suggested or maybe mail, or
// the protected mail of one reason), checked when all its mail is, with the
// IDs of its mail (open_cleanup takes them) and its biggest few. The
// propose_cleanup card reads this (web/src/mcp/cleanup.ts).
func cleanupList(b *strings.Builder, l core.CleanupList) {
	fmt.Fprintf(b, "cleanup list %d · %d messages · %s · expires %s\n", l.ID, l.Messages, size(l.Bytes), stamp(l.Expires))
	untrusted(b, fmt.Sprintf("list-%d", l.ID), "reason", l.Reason)
	for i, g := range l.Groups {
		kind := g.Kind
		if g.Protected != "" {
			kind += " · " + g.Protected
		}
		checked := "checked"
		ids := make([]string, len(g.Items))
		for j, it := range g.Items {
			ids[j] = strconv.FormatInt(it.ID, 10)
			if !it.Checked {
				checked = "unchecked"
			}
		}
		fmt.Fprintf(b, "group %d · %s · %s · %d messages · %s\n", i+1, kind, checked, g.Messages, size(g.Bytes))
		if g.Sender != "" {
			from := g.Sender
			if g.Name != "" {
				from = g.Name + " <" + g.Sender + ">"
			}
			untrusted(b, fmt.Sprintf("group-%d", i+1), "from", from)
		}
		fmt.Fprintf(b, "ids %s\n", strings.Join(ids, " "))
		for _, it := range g.Items[:min(len(g.Items), listExamples)] {
			fmt.Fprintf(b, "message %d · %s · %s\n", it.ID, size(it.Bytes), stamp(it.Date))
			id := fmt.Sprintf("message-%d", it.ID)
			if g.Sender == "" {
				untrusted(b, id, "from", it.From)
			}
			untrusted(b, id, "subject", it.Subject)
		}
	}
}

func openCleanup(ctx context.Context, c *rpc.Client, args json.RawMessage) (string, error) {
	var a struct {
		ListID int64   `json:"list_id"`
		IDs    []int64 `json:"message_ids"`
	}
	if err := decode(args, &a); err != nil {
		return "", err
	}
	if err := c.Call(ctx, "OpenCleanup", nil, a.ListID, a.IDs); err != nil {
		return "", err
	}
	return "opened in Godwit's window for the user to confirm; nothing is deleted until the user does", nil
}

func undoCleanup(ctx context.Context, c *rpc.Client, args json.RawMessage) (string, error) {
	var a struct {
		BatchID int64   `json:"batch_id"`
		IDs     []int64 `json:"message_ids"`
	}
	if err := decode(args, &a); err != nil {
		return "", err
	}
	var r core.UndoReceipt
	if err := c.Call(ctx, "UndoCleanup", &r, a.BatchID, a.IDs); err != nil {
		return "", err
	}
	return fmt.Sprintf("restored %d · left as the user changed them since %d · already deleted for good %d", r.Restored, r.Changed, r.Gone), nil
}

func cleanupRecord(ctx context.Context, c *rpc.Client, args json.RawMessage) (string, error) {
	var a struct {
		BatchID int64 `json:"batch_id"`
	}
	if err := decode(args, &a); err != nil {
		return "", err
	}
	var b strings.Builder
	if a.BatchID == 0 {
		var bs []core.CleanupBatch
		if err := c.Call(ctx, "CleanupBatches", &bs); err != nil {
			return "", err
		}
		for _, cb := range bs {
			batch(&b, cb)
		}
		return orNone(b.String(), "no cleanup batches"), nil
	}
	var cb core.CleanupBatch
	if err := c.Call(ctx, "CleanupRecord", &cb, a.BatchID); err != nil {
		return "", err
	}
	batch(&b, cb)
	for _, it := range cb.Items {
		fmt.Fprintf(&b, "message %d · %s · %s · %s\n", it.MessageID, it.State, size(it.Bytes), stamp(it.Date))
		id := fmt.Sprintf("message-%d", it.MessageID)
		untrusted(&b, id, "from", it.From)
		untrusted(&b, id, "subject", it.Subject)
	}
	return b.String(), nil
}

// batch writes a cleanup record's batch: who made it and why, what it did.
func batch(b *strings.Builder, cb core.CleanupBatch) {
	by := cb.Source
	if cb.Confirmed {
		by += ", confirmed by the user"
	}
	fmt.Fprintf(b, "batch %d · %s · by %s · %s · %d messages · %s", cb.ID, cb.Action, by, stamp(cb.Created), cb.Messages, size(cb.Bytes))
	if cb.Action == core.CleanupDelete {
		fmt.Fprintf(b, " · held %d, deleted %d, undone %d · deleted for good on %s", cb.Held, cb.Deleted, cb.Undone, stamp(cb.Due))
	} else if cb.Undone > 0 {
		fmt.Fprintf(b, " · undone %d", cb.Undone)
	}
	b.WriteByte('\n')
	id := fmt.Sprintf("batch-%d", cb.ID)
	untrusted(b, id, "reason", cb.Reason)
	untrusted(b, id, "senders", strings.Join(cb.Senders, ", "))
}
