package mcpserver

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"maps"
	netmail "net/mail"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/rpc"
)

// maxBody caps a message body returned by get_message.
const maxBody = 64 << 10

var tools = []tool{
	{"list_accounts", "List the mail accounts these tools can reach: ID, address, name and which one is the default, the other addresses (identities) each can send as, and the SimpleLogin aliases each can send from, those used last first.", true,
		`{"type":"object","additionalProperties":false}`, listAccounts},
	{"list_folders", "List an account's folders with their IDs, roles and unread counts.", true,
		`{"type":"object","properties":{"account_id":{"type":"integer","minimum":1}},"required":["account_id"],"additionalProperties":false}`, listFolders},
	{"storage_usage", "What takes an account's space on its mail server: the quota (when the server reports one), and the size of the mail Godwit stores by folder, attachment kind, top senders and largest messages. When covers all mail is no, only the mail synced to this device was counted: the user can count all of it in Godwit's Settings > Storage. It only reads.", true,
		`{"type":"object","properties":{"account_id":{"type":"integer","minimum":1}},"required":["account_id"],"additionalProperties":false}`, storageUsage},
	{"list_threads", "List conversations, newest first, in one folder (folder_id) or across every account's inbox or starred mail (unified); give exactly one. Pass next_cursor back as cursor for the next page.", true,
		`{"type":"object","properties":{"folder_id":{"type":"integer","minimum":1},"unified":{"type":"string","enum":["inbox","starred"]},"cursor":{"type":"string"},"limit":{"type":"integer","minimum":1,"maximum":50}},"additionalProperties":false}`, listThreads},
	{"list_views", "List the user's views (saved lists of the conversations that meet a view's conditions, such as the built-in To handle): each view's ID and name, its groups, and how many of its conversations have unread mail. Read one with list_view_threads.", true,
		`{"type":"object","additionalProperties":false}`, listViews},
	{"list_view_threads", "List the conversations in a view (view: its ID or name from list_views), group by group in the view's order, then Other (those in no group). In each, conversations with a reply date come first, soonest first (so overdue ones at the top), then the rest newest first; a reply date more than 7 days overdue is no longer lifted or listed. Each conversation says why it is there as Godwit's reader does: its group, and unreplied, new reply, waiting N days for a reply, or added by hand; and its reply date if it has one: the date (and time) by which the sender wants a reply, who set it, whether it is overdue, and the sender's words. It only reads; nothing is marked read or changed. For more of a group, pass its group ID and next_cursor back as group and cursor.", true,
		`{"type":"object","properties":{"view":{"type":"string","minLength":1},"group":{"type":"string","minLength":1},"cursor":{"type":"string"},"limit":{"type":"integer","minimum":1,"maximum":50}},"required":["view"],"additionalProperties":false}`, listViewThreads},
	{"get_thread", "Get a conversation's messages, oldest first, without their bodies (use get_message).", true,
		`{"type":"object","properties":{"thread_id":{"type":"integer","minimum":1}},"required":["thread_id"],"additionalProperties":false}`, getThread},
	{"get_message", "Get a message's plain-text body (up to 64 KB) and metadata; attachments are listed by name, type and size, never fetched.", true,
		`{"type":"object","properties":{"message_id":{"type":"integer","minimum":1}},"required":["message_id"],"additionalProperties":false}`, getMessage},
	{"search", "Search synced mail, in one account or (without account_id) in all of them.", true,
		`{"type":"object","properties":{"query":{"type":"string","minLength":1},"account_id":{"type":"integer","minimum":1},"limit":{"type":"integer","minimum":1,"maximum":50}},"required":["query"],"additionalProperties":false}`, search},
	{"search_contacts", "Search contacts from synced mail and enabled address books by name, organization, title or email address.", true,
		`{"type":"object","properties":{"query":{"type":"string"},"limit":{"type":"integer","minimum":1,"maximum":50}},"required":["query"],"additionalProperties":false}`, searchContacts},
	{"list_drafts", "List an account's drafts, most recently saved first.", true,
		`{"type":"object","properties":{"account_id":{"type":"integer","minimum":1}},"required":["account_id"],"additionalProperties":false}`, listDrafts},
	{"get_draft", "Get a draft: recipients, subject, its editable body, the quoted mail and the signature, and its revision (update_draft needs it).", true,
		draftArgs, getDraft},
	{"find_message_by_message_id", "Find a message by its RFC 5322 Message-ID header (with or without the angle brackets), in every account these tools reach: each match's message, thread, folder and account ID. The same message is listed once per account that has it.", true,
		`{"type":"object","properties":{"rfc822_message_id":{"type":"string","minLength":1}},"required":["rfc822_message_id"],"additionalProperties":false}`, findByMessageID},
	{"create_draft", "Create a draft for the user to review and send; it is not sent. For a reply give reply_to_message_id, or the replied message's Message-ID header as reply_to_rfc822_message_id (and reply_all to answer everyone): the draft is in that message's account, addressed and quoted for you, and to, cc and subject override only if given. A new draft needs to and subject and uses account_id or the default account. from picks the address the draft is sent as: the account's own, one of its identities, or one of its SimpleLogin aliases from list_accounts (a name and address, or just the address; from an alias, a new draft goes from an account the alias can send from, and its recipients get reverse aliases when it is sent); left out, a reply goes from the address the message was sent to (for mail SimpleLogin forwarded, the alias it came through) and a new draft from the account's default. body is plain text. format is how it is sent: html (HTML with a text version) or plain (text only); left out, the user's default for the account. open: true also opens the draft in a Godwit compose window on the user's screen, for the user to review and send.", false,
		`{"type":"object","properties":{"to":{"type":"array","items":{"type":"string"}},"cc":{"type":"array","items":{"type":"string"}},"subject":{"type":"string"},"body":{"type":"string"},"account_id":{"type":"integer","minimum":1},"from":{"type":"string","minLength":1},"reply_to_message_id":{"type":"integer","minimum":1},"reply_to_rfc822_message_id":{"type":"string","minLength":1},"reply_all":{"type":"boolean"},"format":` + formatArg + `,"open":{"type":"boolean"}},"required":["body"],"additionalProperties":false}`, createDraft},
	{"update_draft", "Change a draft's subject, to, cc, plain-text body or format (html or plain); fields left out stay as they are, and the quote and signature are kept, as are the images in the body (after the new text). revision is the draft's from get_draft: if the draft changed since, nothing is saved; read it again.", false,
		`{"type":"object","properties":{"draft_id":{"type":"integer","minimum":1},"revision":{"type":"integer","minimum":1},"subject":{"type":"string"},"to":{"type":"array","items":{"type":"string"}},"cc":{"type":"array","items":{"type":"string"}},"body":{"type":"string"},"format":` + formatArg + `},"required":["draft_id","revision"],"additionalProperties":false}`, updateDraft},
	{"add_draft_image", "Read an image file on this computer and put it in a draft's body, after the text and before the quote and signature, for the user to review; it is not sent. path is the file's path. Only a png, jpeg, gif or webp (by its content) is taken, stored without its metadata (location, camera, text); nothing is fetched from a URL. The image counts toward the message's size limit and is sent inline with the message; a plain-text draft gets it as an attached file instead. revision is the draft's from get_draft: if the draft changed since, nothing is added; read it again.", false,
		`{"type":"object","properties":{"draft_id":{"type":"integer","minimum":1},"revision":{"type":"integer","minimum":1},"path":{"type":"string","minLength":1}},"required":["draft_id","revision","path"],"additionalProperties":false}`, addDraftImage},
	{"open_draft", "Open a draft in a Godwit compose window on the user's screen and bring Godwit to the front, for the user to review, edit and send it themselves. It sends nothing and returns nothing of the draft (use get_draft). Call it only when the user wants to see or finish the draft in Godwit.", false,
		draftArgs, openDraft},
	{"open_message", "Open a message in Godwit's main window on the user's screen (its conversation, in the folder it shows in) and bring Godwit to the front. Showing it marks the message read and loads remote images only as the user's settings allow; automatic AI summaries and quick replies do not run on initial open. It returns nothing of the message (use get_message). Call it only when the user wants to see the message in Godwit.", false,
		`{"type":"object","properties":{"message_id":{"type":"integer","minimum":1}},"required":["message_id"],"additionalProperties":false}`, openMessage},
	{"send_draft", "Ask Godwit to send a draft as it is at revision (from get_draft). The user's Send through MCP setting decides: off fails; confirm (the default) returns at once while Godwit asks the user, who may decline; direct queues it in the outbox. If the draft changed since revision, nothing is sent; read it again.", false,
		`{"type":"object","properties":{"draft_id":{"type":"integer","minimum":1},"revision":{"type":"integer","minimum":1}},"required":["draft_id","revision"],"additionalProperties":false}`, sendDraft},
	{"set_draft_openpgp", "Choose how a draft is protected with OpenPGP when it is sent, through the user's own GnuPG: sign (with its account's key) and encrypt (off; auto: only when every recipient has a valid key in the user's keyring; on: sending fails until every recipient has one). Fields left out stay as they are. You can only turn protection on or up: turning signing or encryption off or down is refused, and only the user does it in Godwit. revision is the draft's from get_draft. It sends nothing and looks no key up.", false,
		`{"type":"object","properties":{"draft_id":{"type":"integer","minimum":1},"revision":{"type":"integer","minimum":1},"sign":{"type":"boolean"},"encrypt":{"type":"string","enum":["off","auto","on"]}},"required":["draft_id","revision"],"additionalProperties":false}`, setDraftOpenPGP},
	{"set_reply_deadline", "Sets or clears the date by which the sender wants your reply to a conversation that is waiting on you. Needs the message that asks for it; a quote must appear word for word in that message. Stored only on this device and shown with its source; it reorders the user's views and never sends, moves or changes mail. It cannot replace or clear a date the user set.", false,
		`{"type":"object","properties":{"thread_id":{"type":"integer","minimum":1},"message_id":{"type":"integer","minimum":1},"date":{"type":"string","description":"YYYY-MM-DD in the user's calendar; empty clears it"},"time":{"type":"string","description":"HH:MM, the user's local time; leave out for the end of the day"},"quote":{"type":"string","maxLength":` + strconv.Itoa(core.MaxDeadlineQuote) + `}},"required":["thread_id","message_id","date"],"additionalProperties":false}`, setReplyDeadline},
	{"delete_mail", "Delete mail for good, after a hold: it leaves the user's lists at once, moves to Trash on its own mail server, and is deleted permanently when the hold ends (7 days unless the user chose 3 or 30); until then undo_cleanup or the user can take it back. While the user is here, use propose_cleanup instead, so they choose what goes. Pick the mail by message_ids, or by a filter (account_id, folder_id, from, before, larger_than, has_attachments; every one given must hold); give both and it must meet both. reason says why, and the user sees it as your words. Protected mail is never deleted, even when named: starred, answered, in a conversation the user wrote in or with a reply date, drafts, from someone the user wrote to, or received in the last 30 days; the result counts what was skipped. Past what may be deleted this way in 24 hours (5 GB or 20,000 messages), or when the user's AI deletes mail setting asks for confirmation, nothing is deleted: the delete becomes a cleanup list Godwit's window shows the user to confirm. When that setting is off, it fails. Tell the user the result as it is.", false,
		`{"type":"object","properties":{` + pickProps + `},"required":["reason"],"additionalProperties":false}`, deleteMail},
	{"open_cleanup", "Open a cleanup list (list_id, from propose_cleanup) in Godwit's window on the user's screen and bring Godwit to the front, with message_ids checked (left out: as the list suggests), for the user to confirm there. It deletes nothing: only the user's click in Godwit does, and what they confirm is deleted for good at once.", false,
		`{"type":"object","properties":{"list_id":{"type":"integer","minimum":1},"message_ids":{"type":"array","items":{"type":"integer","minimum":1}}},"required":["list_id"],"additionalProperties":false}`, openCleanup},
	{"undo_cleanup", "Take back a cleanup batch (batch_id, from delete_mail or cleanup_record), or some of its messages (message_ids): mail waiting to be deleted for good goes back to the folder it was in, and a change Godwit's AI made to mail (trash, archive, spam, read, star) is reversed. Mail the user moved or changed since is left as it is, and mail already deleted for good is gone; the result counts each.", false,
		`{"type":"object","properties":{"batch_id":{"type":"integer","minimum":1},"message_ids":{"type":"array","items":{"type":"integer","minimum":1}}},"required":["batch_id"],"additionalProperties":false}`, undoCleanup},
	{"cleanup_record", "Read the cleanup record, what AI, programs and the user deleted or changed: without batch_id, the batches of the last 30 days, newest first (who made each, why, how many messages, and when held mail is deleted for good); with batch_id, that batch and each message's sender, subject and state (held, deleted, kept: taken out of Trash since, undone, done: a change made). It only reads.", true,
		`{"type":"object","properties":{"batch_id":{"type":"integer","minimum":1}},"additionalProperties":false}`, cleanupRecord},
}

var shows = []show{
	{tool{"show_draft", "Show the user a draft as a card they can review, where the host can display one; elsewhere it returns what get_draft does. Call it only when the user wants to see a draft, not to read one yourself (use get_draft).", true,
		draftArgs, getDraft}, "draft"},
	{tool{"show_mail", "Show the user a message (message_id) or a conversation (thread_id) as a card they can read, where the host can display one; give exactly one. Elsewhere it returns what get_message or get_thread does. Call it only when the user wants to see mail, not to read it yourself (use get_message or get_thread).", true,
		`{"type":"object","properties":{"message_id":{"type":"integer","minimum":1},"thread_id":{"type":"integer","minimum":1}},"additionalProperties":false}`, showMail}, "mail"},
	{tool{"propose_cleanup", "Propose mail to delete as a cleanup list the user checks and confirms in Godwit: call it only when the user wants to clean up mail with you, and use it rather than delete_mail while they are here. Nothing is deleted until the user confirms in Godwit, and then what they checked is deleted for good at once. Give the mail to suggest by message_ids or a filter, as delete_mail takes them, and maybe: message_ids you think may still be of use; reason says why, as your words. Godwit lists it by sender: suggested mail checked, maybe and protected mail (starred, answered, in a conversation the user wrote in or with a reply date, drafts, from someone the user wrote to, received in the last 30 days) unchecked, protected mail grouped by why. Where the host shows cards the user checks the list on one, whose button takes them to Godwit; elsewhere Godwit's window opens with it. The list expires in 24 hours. Tell the user to confirm it in Godwit.", false,
		`{"type":"object","properties":{` + pickProps + `,"maybe":{"type":"array","items":{"type":"integer","minimum":1}}},"required":["reason"],"additionalProperties":false}`, proposeCleanup}, "cleanup"},
}

const draftArgs = `{"type":"object","properties":{"draft_id":{"type":"integer","minimum":1}},"required":["draft_id"],"additionalProperties":false}`

// formatArg is a draft's format (core.Draft.Format) as a tool argument.
const formatArg = `{"type":"string","enum":["` + core.FormatHTML + `","` + core.FormatPlain + `"]}`

func listAccounts(ctx context.Context, c *rpc.Client, _ json.RawMessage) (string, error) {
	var accs []core.Account
	if err := c.Call(ctx, "ListAccounts", &accs); err != nil {
		return "", err
	}
	var ids []core.Identity
	if err := c.Call(ctx, "ListIdentities", &ids, 0); err != nil {
		return "", err
	}
	var aliases []core.SimpleLoginAlias
	_ = c.Call(ctx, "ListSimpleLoginAliases", &aliases, 0) // none while SimpleLogin is off
	// The aliases used last first, as the compose window's From menu offers them.
	slices.SortStableFunc(aliases, func(a, b core.SimpleLoginAlias) int { return b.LastSentAt.Compare(a.LastSentAt) })
	var b strings.Builder
	for _, a := range accs {
		fmt.Fprintf(&b, "account %d · %s · %s", a.ID, a.Email, a.Name)
		if a.IsDefault {
			b.WriteString(" · default")
		}
		b.WriteByte('\n')
		for _, i := range ids {
			if i.AccountID == a.ID {
				fmt.Fprintf(&b, "  also sends as %s", identityAddr(a, i))
				if i.IsDefault {
					b.WriteString(" · default for new mail")
				}
				b.WriteByte('\n')
			}
		}
		for _, al := range aliases {
			if slices.Contains(al.AccountIDs, a.ID) {
				fmt.Fprintf(&b, "  sends from SimpleLogin alias %s", al.Email)
				if !al.LastSentAt.IsZero() {
					fmt.Fprintf(&b, " · last sent %s", al.LastSentAt.UTC().Format("2006-01-02"))
				}
				if !al.Enabled {
					b.WriteString(" · off (forwards nothing)")
				}
				b.WriteByte('\n')
			}
		}
	}
	return orNone(b.String(), "no accounts"), nil
}

func listFolders(ctx context.Context, c *rpc.Client, args json.RawMessage) (string, error) {
	var a struct {
		AccountID int64 `json:"account_id"`
	}
	if err := decode(args, &a); err != nil {
		return "", err
	}
	var fs []core.Folder
	if err := c.Call(ctx, "ListFolders", &fs, a.AccountID); err != nil {
		return "", err
	}
	var b strings.Builder
	for _, f := range fs {
		fmt.Fprintf(&b, "folder %d · %q", f.ID, f.Name)
		if f.Role != "" {
			fmt.Fprintf(&b, " · role %s", f.Role)
		}
		fmt.Fprintf(&b, " · %d unread\n", f.Unread)
	}
	return orNone(b.String(), "no folders"), nil
}

func storageUsage(ctx context.Context, c *rpc.Client, args json.RawMessage) (string, error) {
	var a struct {
		AccountID int64 `json:"account_id"`
	}
	if err := decode(args, &a); err != nil {
		return "", err
	}
	var r core.StorageReport
	if err := c.Call(ctx, "StorageUsage", &r, a.AccountID); err != nil {
		return "", err
	}
	var b strings.Builder
	if r.Quota != nil {
		fmt.Fprintf(&b, "quota · %s of %s used\n", size(r.Quota.Used), size(r.Quota.Limit))
	}
	fmt.Fprintf(&b, "stored mail · %d messages · %s · attachments %s · covers all mail %s\n", r.Messages, size(r.Bytes), size(r.AttachmentBytes), yesNo(!r.Analysis.Done.IsZero()))
	for _, f := range r.Folders {
		fmt.Fprintf(&b, "folder %d · %q · %d messages · %s · attachments %s\n", f.FolderID, f.Name, f.Messages, size(f.Bytes), size(f.AttachmentBytes))
	}
	for _, k := range r.Attachments {
		fmt.Fprintf(&b, "attachments · %s · %d files in %d messages · %s\n", k.Kind, k.Files, k.Messages, size(k.Bytes))
	}
	for i, u := range r.Senders {
		fmt.Fprintf(&b, "sender %d · %d messages · %s\n", i+1, u.Messages, size(u.Bytes))
		untrusted(&b, fmt.Sprintf("sender-%d", i+1), "from", strings.TrimSpace(u.Name+" <"+u.Address+">"))
	}
	for _, m := range r.Largest {
		fmt.Fprintf(&b, "large message %d · %s · %d attachments · %s\n", m.ID, size(m.Bytes), m.Attachments, stamp(m.Date))
		id := fmt.Sprintf("message-%d", m.ID)
		untrusted(&b, id, "from", m.From)
		untrusted(&b, id, "subject", m.Subject)
	}
	return b.String(), nil
}

// size is n bytes for a reader: 1.2 GB.
func size(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	v, unit := float64(n)/1024, 0
	for v >= 1024 && unit < 3 {
		v /= 1024
		unit++
	}
	return fmt.Sprintf("%.1f %cB", v, "KMGT"[unit])
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

func listThreads(ctx context.Context, c *rpc.Client, args json.RawMessage) (string, error) {
	var a struct {
		FolderID int64  `json:"folder_id"`
		Unified  string `json:"unified"`
		Cursor   string `json:"cursor"`
		Limit    int    `json:"limit"`
	}
	if err := decode(args, &a); err != nil {
		return "", err
	}
	if (a.FolderID == 0) == (a.Unified == "") {
		return "", errors.New("give exactly one of folder_id and unified")
	}
	if a.Limit == 0 {
		a.Limit = 50
	}
	var page core.ThreadPage
	if err := c.Call(ctx, "ListThreads", &page, core.View{FolderID: a.FolderID, Unified: a.Unified}, a.Cursor, a.Limit); err != nil {
		return "", err
	}
	var b strings.Builder
	for _, t := range page.Items {
		fmt.Fprintf(&b, "thread %d · %d messages, %d unread · last %s", t.ID, t.Count, t.Unread, stamp(t.LastDate))
		if t.HasAttachments {
			b.WriteString(" · has attachments")
		}
		b.WriteByte('\n')
		id := fmt.Sprintf("thread-%d", t.ID)
		untrusted(&b, id, "subject", t.Subject)
		untrusted(&b, id, "participants", strings.Join(t.Participants, ", "))
		untrusted(&b, id, "snippet", t.Snippet)
		b.WriteByte('\n')
	}
	if page.NextCursor != "" {
		fmt.Fprintf(&b, "next_cursor: %s\n", page.NextCursor)
	}
	return orNone(b.String(), "no threads"), nil
}

func listViews(ctx context.Context, c *rpc.Client, _ json.RawMessage) (string, error) {
	var views []core.SavedView
	if err := c.Call(ctx, "SavedViews", &views); err != nil {
		return "", err
	}
	var b strings.Builder
	for _, v := range views {
		fmt.Fprintf(&b, "view %d · %q · %d with unread mail\n", v.ID, v.Name, v.Unread)
		for _, g := range v.Doc.Groups {
			fmt.Fprintf(&b, "  group %s · %q\n", g.ID, g.Name)
		}
	}
	return orNone(b.String(), "no views"), nil
}

func listViewThreads(ctx context.Context, c *rpc.Client, args json.RawMessage) (string, error) {
	var a struct {
		View   string `json:"view"`
		Group  string `json:"group"`
		Cursor string `json:"cursor"`
		Limit  int    `json:"limit"`
	}
	if err := decode(args, &a); err != nil {
		return "", err
	}
	if a.Cursor != "" && a.Group == "" {
		return "", errors.New("give group with cursor")
	}
	if a.Limit == 0 {
		a.Limit = 50
	}
	var views []core.SavedView
	if err := c.Call(ctx, "SavedViews", &views); err != nil {
		return "", err
	}
	// An ID first: a view may be named like another's ID.
	at := slices.IndexFunc(views, func(v core.SavedView) bool { return strconv.FormatInt(v.ID, 10) == a.View })
	if at < 0 {
		at = slices.IndexFunc(views, func(v core.SavedView) bool { return strings.EqualFold(v.Name, a.View) })
	}
	if at < 0 {
		return "", errors.New("no such view; list_views lists them")
	}
	v := views[at]
	var groups []core.ViewGroupPage
	if a.Group == "" {
		var contents core.ViewContents
		if err := c.Call(ctx, "ViewContents", &contents, v.ID, a.Limit); err != nil {
			return "", err
		}
		groups = contents.Groups
	} else {
		var g core.ViewGroupPage
		if err := c.Call(ctx, "ViewGroupPage", &g, v.ID, a.Group, a.Cursor, a.Limit); err != nil {
			return "", err
		}
		groups = []core.ViewGroupPage{g}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "view %d · %q\n", v.ID, v.Name)
	if len(groups) == 0 || len(groups) == 1 && len(groups[0].Items) == 0 {
		return b.String() + "no threads", nil
	}
	for _, g := range groups {
		fmt.Fprintf(&b, "\ngroup %s · %q · %d threads\n", g.ID, cmp.Or(g.Name, "Other"), g.Total)
		for _, r := range g.Items {
			fmt.Fprintf(&b, "thread %d · %d messages, %d unread · last %s", r.ID, r.Count, r.Unread, stamp(r.LastDate))
			if w := viewWhy(r); w != "" {
				b.WriteString(" · " + w)
			}
			b.WriteByte('\n')
			id := fmt.Sprintf("thread-%d", r.ID)
			untrusted(&b, id, "subject", r.Subject)
			untrusted(&b, id, "participants", strings.Join(r.Participants, ", "))
			untrusted(&b, id, "snippet", r.Snippet)
			if r.Deadline != nil {
				untrusted(&b, id, "reply_quote", r.Deadline.Quote)
			}
		}
		if g.NextCursor != "" {
			fmt.Fprintf(&b, "next_cursor: %s (pass with group %s)\n", g.NextCursor, g.ID)
		}
	}
	return b.String(), nil
}

// viewWhy is a view row's status as the reader's band above the messages
// says it (app/savedview.go viewBand), plus a hand-added mark.
func viewWhy(r core.ViewRow) string {
	var w []string
	switch r.Status {
	case core.ReplyStatusUnreplied:
		w = append(w, "unreplied")
		if r.NewReply {
			w = append(w, "new reply")
		}
	case core.ReplyStatusWaiting:
		w = append(w, fmt.Sprintf("waiting %d days for a reply", r.WaitingDays))
	}
	if r.Manual {
		w = append(w, "added by hand")
	}
	why := strings.Join(w, ", ")
	if d := r.Deadline; d != nil {
		reply := strings.TrimSpace("reply by "+d.Date+" "+d.Time) + ", " + deadlineSources[d.Source]
		if d.Overdue {
			reply += ", overdue"
		}
		why = strings.TrimPrefix(why+" · "+reply, " · ")
	}
	return why
}

// deadlineSources say who set a reply date.
var deadlineSources = map[string]string{core.DeadlineManual: "set by the user", core.DeadlineProgram: "set by an app",
	core.DeadlineWit: "set by Wit", core.DeadlineAI: "found by the mail summary"}

func setReplyDeadline(ctx context.Context, c *rpc.Client, args json.RawMessage) (string, error) {
	var a struct {
		ThreadID  int64  `json:"thread_id"`
		MessageID int64  `json:"message_id"`
		Date      string `json:"date"`
		Time      string `json:"time"`
		Quote     string `json:"quote"`
	}
	if err := decode(args, &a); err != nil {
		return "", err
	}
	if err := c.Call(ctx, "SetThreadDeadline", nil, a.ThreadID, core.Deadline{Date: a.Date, Time: a.Time, MessageID: a.MessageID, Quote: a.Quote}); err != nil {
		return "", err
	}
	if a.Date == "" {
		return "reply date cleared", nil
	}
	return "reply date set", nil
}

func getThread(ctx context.Context, c *rpc.Client, args json.RawMessage) (string, error) {
	var a struct {
		ThreadID int64 `json:"thread_id"`
	}
	if err := decode(args, &a); err != nil {
		return "", err
	}
	var t core.Thread
	if err := c.Call(ctx, "GetThread", &t, a.ThreadID); err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "thread %d · %d messages\n", t.ID, len(t.Messages))
	untrusted(&b, fmt.Sprintf("thread-%d", t.ID), "subject", t.Subject)
	for _, m := range t.Messages {
		b.WriteByte('\n')
		summary(&b, m)
	}
	return b.String(), nil
}

func getMessage(ctx context.Context, c *rpc.Client, args json.RawMessage) (string, error) {
	var a struct {
		MessageID int64 `json:"message_id"`
	}
	if err := decode(args, &a); err != nil {
		return "", err
	}
	var m core.MessageText
	if err := c.Call(ctx, "GetMessageText", &m, a.MessageID); err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "account %d\n", m.AccountID)
	summary(&b, m.MessageSummary)
	id := fmt.Sprintf("message-%d", m.ID)
	untrusted(&b, id, "reply_to", m.ReplyTo)
	for _, at := range m.Attachments {
		fmt.Fprintf(&b, "attachment %d · %d bytes", at.ID, at.Size)
		if at.Inline {
			b.WriteString(" · inline")
		}
		b.WriteByte('\n')
		untrusted(&b, id, "attachment_name", at.Filename)
		untrusted(&b, id, "attachment_type", at.ContentType)
	}
	body, cut := mail.CutUTF8(m.Text, maxBody)
	untrusted(&b, id, "body", body)
	if cut || m.Truncated {
		b.WriteString("(body truncated)\n")
	}
	return b.String(), nil
}

// showMail is get_message or get_thread, whichever ID is given.
func showMail(ctx context.Context, c *rpc.Client, args json.RawMessage) (string, error) {
	var a struct {
		MessageID int64 `json:"message_id"`
		ThreadID  int64 `json:"thread_id"`
	}
	if err := decode(args, &a); err != nil {
		return "", err
	}
	if (a.MessageID == 0) == (a.ThreadID == 0) {
		return "", errors.New("give exactly one of message_id and thread_id")
	}
	if a.MessageID != 0 {
		return getMessage(ctx, c, args)
	}
	return getThread(ctx, c, args)
}

func search(ctx context.Context, c *rpc.Client, args json.RawMessage) (string, error) {
	var a struct {
		Query     string `json:"query"`
		AccountID int64  `json:"account_id"`
		Limit     int    `json:"limit"`
	}
	if err := decode(args, &a); err != nil {
		return "", err
	}
	if a.Limit == 0 {
		a.Limit = 50
	}
	var ms []core.MessageSummary
	if err := c.Call(ctx, "Search", &ms, a.AccountID, a.Query, a.Limit); err != nil {
		return "", err
	}
	var b strings.Builder
	for _, m := range ms {
		summary(&b, m)
		b.WriteByte('\n')
	}
	return orNone(b.String(), "no messages found"), nil
}

func searchContacts(ctx context.Context, c *rpc.Client, args json.RawMessage) (string, error) {
	var a struct {
		Query string `json:"query"`
		Limit int    `json:"limit"`
	}
	if err := decode(args, &a); err != nil {
		return "", err
	}
	if a.Limit == 0 {
		a.Limit = 50
	}
	var cs []core.ContactMatch
	if err := c.Call(ctx, "SearchContacts", &cs, a.Query, a.Limit); err != nil {
		return "", err
	}
	var b strings.Builder
	for i, ct := range cs {
		if i > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "contact %d\n", i+1)
		id := fmt.Sprintf("contact-%d", i+1)
		untrusted(&b, id, "name", ct.Name)
		untrusted(&b, id, "subtitle", ct.Subtitle)
		untrusted(&b, id, "address", ct.Address)
		if len(ct.Addresses) > 1 {
			untrusted(&b, id, "addresses", strings.Join(ct.Addresses, ", "))
		}
	}
	return orNone(b.String(), "no contacts found"), nil
}

func listDrafts(ctx context.Context, c *rpc.Client, args json.RawMessage) (string, error) {
	var a struct {
		AccountID int64 `json:"account_id"`
	}
	if err := decode(args, &a); err != nil {
		return "", err
	}
	var b strings.Builder
	for cursor := ""; ; { // a page at a time: in one result, big drafts together fail as too large (#1088)
		var page core.DraftPage
		if err := c.Call(ctx, "ListDraftsPage", &page, a.AccountID, cursor, 0); err != nil {
			return "", err
		}
		for _, d := range page.Drafts {
			draft(&b, d, false)
			b.WriteByte('\n')
		}
		if cursor = page.NextCursor; cursor == "" {
			break
		}
	}
	return orNone(b.String(), "no drafts"), nil
}

func getDraft(ctx context.Context, c *rpc.Client, args json.RawMessage) (string, error) {
	var a struct {
		DraftID int64 `json:"draft_id"`
	}
	if err := decode(args, &a); err != nil {
		return "", err
	}
	var d core.Draft
	if err := c.Call(ctx, "GetDraft", &d, a.DraftID); err != nil {
		return "", err
	}
	var b strings.Builder
	draft(&b, d, true)
	return b.String(), nil
}

// edit is the draft fields create_draft and update_draft change; nil leaves
// one as it is.
type edit struct {
	To      *[]string `json:"to"`
	Cc      *[]string `json:"cc"`
	Subject *string   `json:"subject"`
	Body    *string   `json:"body"`
	Format  *string   `json:"format"`
}

// apply merges e into d. The body replaces the editable part only; the quote
// and signature stay. A plain draft keeps the body's text as it is.
func (e edit) apply(d *core.Draft) {
	if e.Format != nil {
		d.Format = *e.Format
	}
	if e.To != nil {
		d.To = *e.To
	}
	if e.Cc != nil {
		d.Cc = *e.Cc
	}
	if e.Subject != nil {
		d.Subject = *e.Subject
	}
	if e.Body != nil {
		ed, quote, sig := mail.SplitDraft(d.HTML)
		body := paragraphs(*e.Body)
		if d.Format == core.FormatPlain {
			body = mail.PlainHTML(*e.Body)
		}
		for _, id := range mail.CIDs(ed) { // add_draft_image's images stay, after the text
			body += image(id)
		}
		d.HTML = mail.JoinDraft(body, quote, sig)
	}
}

// image is the body's <img> of Content-ID id.
func image(id string) string { return `<img src="cid:` + html.EscapeString(id) + `">` }

// identityAddr is the From address mail from acc as i is sent with.
func identityAddr(acc core.Account, i core.Identity) string {
	return (&netmail.Address{Name: cmp.Or(i.Name, acc.Name), Address: i.Email}).String()
}

// simpleLoginAlias is the cached SimpleLogin alias whose address from is,
// nil for none (or SimpleLogin off).
func simpleLoginAlias(ctx context.Context, c *rpc.Client, from string) *core.SimpleLoginAlias {
	want, err := netmail.ParseAddress(from)
	if err != nil {
		return nil
	}
	var aliases []core.SimpleLoginAlias
	if c.Call(ctx, "ListSimpleLoginAliases", &aliases, 0) != nil {
		return nil
	}
	for i := range aliases {
		if mail.AddrKey(aliases[i].Email) == mail.AddrKey(want.Address) {
			return &aliases[i]
		}
	}
	return nil
}

// resolveFrom is the identity of account the address from names (0: the
// account's own address): a name with it must match too. Of several with
// the address, the default identity wins, then the account's own, then the
// first added. An address the account cannot send as is an error.
func resolveFrom(ctx context.Context, c *rpc.Client, account int64, from string) (int64, error) {
	want, err := netmail.ParseAddress(from)
	if err != nil {
		return 0, fmt.Errorf("from %q is not an email address", from)
	}
	var accs []core.Account
	if err := c.Call(ctx, "ListAccounts", &accs); err != nil {
		return 0, err
	}
	i := slices.IndexFunc(accs, func(a core.Account) bool { return a.ID == account })
	if i < 0 {
		return 0, fmt.Errorf("account %d not found", account)
	}
	acc := accs[i]
	var ids []core.Identity
	if err := c.Call(ctx, "ListIdentities", &ids, account); err != nil {
		return 0, err
	}
	key := mail.AddrKey(want.Address)
	fits := func(name, addr string) bool {
		return mail.AddrKey(addr) == key && (want.Name == "" || want.Name == name)
	}
	var match []core.Identity
	for _, id := range ids {
		if fits(cmp.Or(id.Name, acc.Name), id.Email) {
			match = append(match, id)
		}
	}
	if j := slices.IndexFunc(match, func(id core.Identity) bool { return id.IsDefault }); j >= 0 {
		return match[j].ID, nil
	}
	if fits(acc.Name, acc.Email) {
		return 0, nil
	}
	if len(match) > 0 {
		return match[0].ID, nil
	}
	addrs := []string{(&netmail.Address{Name: acc.Name, Address: acc.Email}).String()}
	for _, id := range ids {
		addrs = append(addrs, identityAddr(acc, id))
	}
	return 0, fmt.Errorf("account %d cannot send as %s; it sends as %s", account, from, strings.Join(addrs, ", "))
}

func createDraft(ctx context.Context, c *rpc.Client, args json.RawMessage) (string, error) {
	var a struct {
		edit
		AccountID     int64  `json:"account_id"`
		From          string `json:"from"`
		ReplyTo       int64  `json:"reply_to_message_id"`
		ReplyToRFC822 string `json:"reply_to_rfc822_message_id"`
		ReplyAll      bool   `json:"reply_all"`
		Open          bool   `json:"open"`
	}
	if err := decode(args, &a); err != nil {
		return "", err
	}
	if a.ReplyToRFC822 != "" {
		if a.ReplyTo != 0 {
			return "", errors.New("give one of reply_to_message_id and reply_to_rfc822_message_id")
		}
		id, err := replyTarget(ctx, c, a.ReplyToRFC822, a.AccountID)
		if err != nil {
			return "", err
		}
		a.ReplyTo = id
	}
	mode, account := "new", a.AccountID
	switch {
	case a.ReplyTo != 0:
		mode = "reply"
		if a.ReplyAll {
			mode = "reply_all"
		}
		var src core.MessageText
		if err := c.Call(ctx, "GetMessageText", &src, a.ReplyTo); err != nil {
			return "", err
		}
		if account != 0 && account != src.AccountID {
			return "", fmt.Errorf("message %d is in account %d, not account %d; leave account_id out to reply from the message's account", a.ReplyTo, src.AccountID, account)
		}
		account = src.AccountID
	case a.ReplyAll:
		return "", errors.New("reply_all needs reply_to_message_id or reply_to_rfc822_message_id")
	case a.To == nil || a.Subject == nil:
		return "", errors.New("a new draft needs to and subject")
	case account == 0:
		var accs []core.Account
		if err := c.Call(ctx, "ListAccounts", &accs); err != nil {
			return "", err
		}
		for _, acc := range accs {
			if acc.IsDefault {
				account = acc.ID
			}
		}
		if account == 0 {
			return "", errors.New("no default account; give account_id")
		}
	}
	identity := int64(-1) // as NewDraft picks it
	var alias *core.SimpleLoginAlias
	if a.From != "" {
		id, err := resolveFrom(ctx, c, account, a.From)
		if err != nil {
			al := simpleLoginAlias(ctx, c, a.From)
			if al == nil {
				return "", err // checked before a draft is made
			}
			if mode == "new" && a.AccountID == 0 && len(al.AccountIDs) > 0 && !slices.Contains(al.AccountIDs, account) {
				account = al.AccountIDs[0]
			}
			if !slices.Contains(al.AccountIDs, account) {
				return "", fmt.Errorf("account %d cannot send from SimpleLogin alias %s: its address is none of the alias's mailboxes", account, al.Email)
			}
			alias = al
		} else {
			identity = id
		}
	}
	var d core.Draft
	err := c.Call(ctx, "NewDraft", &d, account, mode, a.ReplyTo)
	if err != nil {
		return "", err
	}
	if identity >= 0 && d.AccountID != account { // a receive-only account's mail is answered from another
		if identity, err = resolveFrom(ctx, c, d.AccountID, a.From); err != nil {
			return "", fmt.Errorf("draft %d was made from account %d: %w", d.ID, d.AccountID, err)
		}
	}
	if identity >= 0 && identity != d.IdentityID {
		if err := c.Call(ctx, "SetDraftFrom", &d, d.ID, d.AccountID, identity, d.Revision); err != nil {
			return "", err
		}
	}
	if alias != nil && d.SimpleLoginAlias != alias.Email {
		if err := c.Call(ctx, "SetDraftSimpleLoginAlias", &d, d.ID, alias.ID, d.Revision); err != nil {
			return "", err
		}
	}
	text, err := save(ctx, c, d.ID, 0, a.edit)
	if err != nil || !a.Open {
		return text, err
	}
	if err := c.Call(ctx, "OpenDraft", nil, d.ID); err != nil {
		return text + "not opened in Godwit: " + message(err) + "\n", nil // the draft is saved all the same
	}
	return text + "opened in a Godwit compose window for the user\n", nil
}

// replyTarget is the message a reply by Message-ID answers: the one match,
// or account's when the message is in several accounts.
func replyTarget(ctx context.Context, c *rpc.Client, rfc822ID string, account int64) (int64, error) {
	var refs []core.MessageRef
	if err := c.Call(ctx, "FindMessagesByMessageID", &refs, rfc822ID); err != nil {
		return 0, err
	}
	if account != 0 {
		refs = slices.DeleteFunc(refs, func(r core.MessageRef) bool { return r.AccountID != account })
	}
	switch {
	case len(refs) == 0 && account != 0:
		return 0, fmt.Errorf("no message with that Message-ID in account %d", account)
	case len(refs) == 0:
		return 0, errors.New("no message with that Message-ID; find_message_by_message_id finds one, search finds others")
	}
	accounts := map[int64]bool{}
	for _, r := range refs {
		accounts[r.AccountID] = true
	}
	if len(accounts) > 1 {
		ids := slices.Sorted(maps.Keys(accounts))
		return 0, fmt.Errorf("the message is in accounts %s; give account_id to reply from one", joinIDs(ids))
	}
	return refs[0].ID, nil // newest first: a twin in the same account is the same mail
}

func joinIDs(ids []int64) string {
	s := make([]string, len(ids))
	for i, id := range ids {
		s[i] = strconv.FormatInt(id, 10)
	}
	return strings.Join(s, ", ")
}

func findByMessageID(ctx context.Context, c *rpc.Client, args json.RawMessage) (string, error) {
	var a struct {
		MessageID string `json:"rfc822_message_id"`
	}
	if err := decode(args, &a); err != nil {
		return "", err
	}
	var refs []core.MessageRef
	if err := c.Call(ctx, "FindMessagesByMessageID", &refs, a.MessageID); err != nil {
		return "", err
	}
	var b strings.Builder
	for _, r := range refs {
		fmt.Fprintf(&b, "account %d\n", r.AccountID)
		summary(&b, r.MessageSummary)
		b.WriteByte('\n')
	}
	return orNone(b.String(), "no message with that Message-ID"), nil
}

func openDraft(ctx context.Context, c *rpc.Client, args json.RawMessage) (string, error) {
	var a struct {
		DraftID int64 `json:"draft_id"`
	}
	if err := decode(args, &a); err != nil {
		return "", err
	}
	if err := c.Call(ctx, "OpenDraft", nil, a.DraftID); err != nil {
		return "", err
	}
	return "opened in a Godwit compose window for the user; it is not sent", nil
}

func openMessage(ctx context.Context, c *rpc.Client, args json.RawMessage) (string, error) {
	var a struct {
		MessageID int64 `json:"message_id"`
	}
	if err := decode(args, &a); err != nil {
		return "", err
	}
	if err := c.Call(ctx, "OpenMessage", nil, a.MessageID); err != nil {
		return "", err
	}
	return "opened in Godwit's window for the user", nil
}

func updateDraft(ctx context.Context, c *rpc.Client, args json.RawMessage) (string, error) {
	var a struct {
		edit
		DraftID  int64 `json:"draft_id"`
		Revision int64 `json:"revision"`
	}
	if err := decode(args, &a); err != nil {
		return "", err
	}
	if a.Revision <= 0 { // save treats 0 as "no check"
		return "", errors.New("invalid argument: revision (expected integer ≥ 1)")
	}
	return save(ctx, c, a.DraftID, a.Revision, a.edit)
}

// addDraftImage adds the image to the draft at revision (AddAttachmentAt,
// inline) and shows it at the end of the body's editable part.
func addDraftImage(ctx context.Context, c *rpc.Client, args json.RawMessage) (string, error) {
	var a struct {
		DraftID  int64  `json:"draft_id"`
		Revision int64  `json:"revision"`
		Path     string `json:"path"`
	}
	if err := decode(args, &a); err != nil {
		return "", err
	}
	path, err := filepath.Abs(a.Path) // relative to where godwit mcp runs, not Godwit
	if err != nil {
		return "", err
	}
	var raw []json.RawMessage
	if err := c.Call(ctx, "AddAttachmentAt", &raw, a.DraftID, a.Revision, path, true); err != nil {
		return "", err
	}
	var at core.DraftAttachment
	var rev int64
	if len(raw) != 2 || json.Unmarshal(raw[0], &at) != nil || json.Unmarshal(raw[1], &rev) != nil {
		return "", errors.New("unexpected reply to AddAttachmentAt")
	}
	var d core.Draft
	if err := c.Call(ctx, "GetDraft", &d, a.DraftID); err != nil {
		return "", err
	}
	if at.ContentID == "" { // a plain draft's body shows no image: Godwit attached it as a file
		if d.Format != core.FormatPlain {
			return "", errors.New("unexpected reply to AddAttachmentAt")
		}
		var b strings.Builder
		b.WriteString("the draft is plain text, so the image is attached as a file; it is not sent\n")
		draft(&b, d, true)
		return b.String(), nil
	}
	if d.Revision != rev { // changed since: the image is stored but not shown, so never sent
		return "", core.ErrStaleDraft
	}
	ed, quote, sig := mail.SplitDraft(d.HTML)
	if !slices.Contains(mail.CIDs(ed), at.ContentID) {
		ed += image(at.ContentID)
	}
	d.HTML = mail.JoinDraft(ed, quote, sig)
	if err := c.Call(ctx, "SaveDraft", &d, d); err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("image added to the body; it is not sent\n")
	draft(&b, d, true)
	return b.String(), nil
}

// setDraftOpenPGP merges the choices given into the draft's and sets them;
// core refuses a downgrade from this role.
func setDraftOpenPGP(ctx context.Context, c *rpc.Client, args json.RawMessage) (string, error) {
	var a struct {
		DraftID  int64   `json:"draft_id"`
		Revision int64   `json:"revision"`
		Sign     *bool   `json:"sign"`
		Encrypt  *string `json:"encrypt"`
	}
	if err := decode(args, &a); err != nil {
		return "", err
	}
	var d core.Draft
	if err := c.Call(ctx, "GetDraft", &d, a.DraftID); err != nil {
		return "", err
	}
	if d.Revision != a.Revision {
		return "", core.ErrStaleDraft
	}
	o := d.OpenPGP
	if a.Sign != nil {
		o.Sign = *a.Sign
	}
	if a.Encrypt != nil {
		o.Encrypt = *a.Encrypt
	}
	if err := c.Call(ctx, "SetDraftOpenPGP", &d, a.DraftID, a.Revision, o); err != nil {
		return "", err
	}
	return fmt.Sprintf("draft %d · revision %d · %s", d.ID, d.Revision, openpgpLine(d.OpenPGP)), nil
}

// openpgpLine says how a draft is protected when sent.
func openpgpLine(o core.DraftOpenPGP) string {
	sign := "not signed"
	if o.Sign {
		sign = "signed"
	}
	return "openpgp: " + sign + ", encrypt " + cmp.Or(o.Encrypt, core.OpenPGPEncryptOff)
}

// sendDraft relays the request; Godwit's core decides by the setting.
func sendDraft(ctx context.Context, c *rpc.Client, args json.RawMessage) (string, error) {
	var a struct {
		DraftID  int64 `json:"draft_id"`
		Revision int64 `json:"revision"`
	}
	if err := decode(args, &a); err != nil {
		return "", err
	}
	var sent bool
	if err := c.Call(ctx, "RequestMCPSend", &sent, a.DraftID, a.Revision); err != nil {
		return "", err
	}
	if sent {
		return textSent, nil
	}
	return textWaiting, nil
}

// save reads the draft back, merges e and saves it against the revision read
// (which must be revision, unless that is 0).
func save(ctx context.Context, c *rpc.Client, id, revision int64, e edit) (string, error) {
	var d core.Draft
	if err := c.Call(ctx, "GetDraft", &d, id); err != nil {
		return "", err
	}
	if revision != 0 && d.Revision != revision {
		return "", core.ErrStaleDraft
	}
	e.apply(&d)
	if err := c.Call(ctx, "SaveDraft", &d, d); err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("saved; it is not sent\n")
	draft(&b, d, true)
	return b.String(), nil
}

// decode decodes checked arguments into v; it fails only if they do not fit
// v, and then says so without repeating them.
func decode(args json.RawMessage, v any) error {
	if json.Unmarshal(args, v) != nil {
		return errors.New("invalid arguments")
	}
	return nil
}

// systemFlags are IMAP's system flags (matched without case) as summary
// names them; any other flag is a server's keyword, so mail-derived.
var systemFlags = map[string]string{`\seen`: `\Seen`, `\answered`: `\Answered`, `\flagged`: `\Flagged`,
	`\draft`: `\Draft`, `\deleted`: `\Deleted`}

// summary writes a message as listed.
func summary(b *strings.Builder, m core.MessageSummary) {
	fmt.Fprintf(b, "message %d · thread %d · folder %d · %s", m.ID, m.ThreadID, m.FolderID, stamp(m.Date))
	var flags, keywords []string
	for _, f := range m.Flags {
		if name, ok := systemFlags[strings.ToLower(f)]; ok {
			flags = append(flags, name)
		} else {
			keywords = append(keywords, f)
		}
	}
	if len(flags) > 0 {
		fmt.Fprintf(b, " · flags %s", strings.Join(flags, " "))
	}
	if m.HasAttachments {
		b.WriteString(" · has attachments")
	}
	b.WriteByte('\n')
	id := fmt.Sprintf("message-%d", m.ID)
	untrusted(b, id, "from", m.From)
	untrusted(b, id, "to", strings.Join(m.To, ", "))
	untrusted(b, id, "cc", strings.Join(m.Cc, ", "))
	untrusted(b, id, "subject", m.Subject)
	untrusted(b, id, "snippet", m.Snippet)
	untrusted(b, id, "keywords", strings.Join(keywords, " "))
}

// draft writes d; full adds its body, quote, signature and attachments. All
// of a draft's text is marked: replies take addresses, subject and quote
// from mail.
func draft(b *strings.Builder, d core.Draft, full bool) {
	fmt.Fprintf(b, "draft %d · account %d · %s", d.ID, d.AccountID, d.Mode)
	if d.SourceMessageID != 0 {
		fmt.Fprintf(b, " to message %d", d.SourceMessageID)
	}
	fmt.Fprintf(b, " · %s · revision %d · saved %s\n", d.Format, d.Revision, stamp(d.UpdatedAt))
	if d.From != "" { // the user's own account or identity
		fmt.Fprintf(b, "from %s\n", d.From)
	}
	if d.OpenPGP.Sign || (d.OpenPGP.Encrypt != "" && d.OpenPGP.Encrypt != core.OpenPGPEncryptOff) {
		b.WriteString(openpgpLine(d.OpenPGP) + "\n")
	}
	id := fmt.Sprintf("draft-%d", d.ID)
	untrusted(b, id, "to", strings.Join(d.To, ", "))
	untrusted(b, id, "cc", strings.Join(d.Cc, ", "))
	untrusted(b, id, "bcc", strings.Join(d.Bcc, ", "))
	untrusted(b, id, "subject", d.Subject)
	if !full {
		return
	}
	ed, quote, sig := mail.SplitDraft(d.HTML)
	text := mail.HTMLToText
	if d.Format == core.FormatPlain { // the text as it is sent
		text = mail.PlainText
	}
	untrusted(b, id, "body", text(ed))
	untrusted(b, id, "quote", text(quote))
	untrusted(b, id, "signature", text(sig))
	for _, at := range d.Attachments {
		fmt.Fprintf(b, "attachment %d · %d bytes", at.ID, at.Size)
		if at.ContentID != "" {
			b.WriteString(" · image in the body")
		}
		b.WriteByte('\n')
		untrusted(b, id, "attachment_name", at.Filename)
		untrusted(b, id, "attachment_type", at.ContentType)
	}
}

// paragraphs is plain text as HTML: blank lines separate paragraphs, line
// breaks stay.
func paragraphs(text string) string {
	var b strings.Builder
	for p := range strings.SplitSeq(strings.ReplaceAll(text, "\r\n", "\n"), "\n\n") {
		if p = strings.Trim(p, "\n"); p != "" {
			b.WriteString("<p>" + strings.ReplaceAll(html.EscapeString(p), "\n", "<br>") + "</p>")
		}
	}
	return b.String()
}

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func orNone(s, none string) string {
	if s == "" {
		return none
	}
	return s
}
