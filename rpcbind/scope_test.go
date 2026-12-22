package rpcbind_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/core/store"
	"github.com/godwit-email/godwit/rpc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The mcp role's access scope over the Local API (ADR 0045): with only
// account A in it, no mcp method returns anything of account B, and each
// call with B's IDs answers exactly as with IDs that never existed, writing
// nothing; full and ui still see B, and so does mcp once the scope is lifted.
func TestMCPScopeHidesOtherAccounts(t *testing.T) {
	var shown []string // what OpenDraft and OpenMessage put on screen
	e := coretest.New(t, coretest.WithoutAutoSync(), coretest.WithShowUI(func(what string) error { shown = append(shown, what); return nil }))
	ctx := t.Context()
	a := e.AddAccount(t, "alice@example.com")
	b := e.AddAccount(t, "bert@leak.example")
	e.Deliver(t, a.ID, "INBOX", coretest.Msg("carol@example.com", "alice@example.com", "Hello", "Plain text."))
	e.Deliver(t, b.ID, "INBOX", coretest.Msg("Zq7 Sender <zq7@leak.example>", "bert@leak.example", "Zq7 subject", "Zq7 body, please reply by Friday.",
		coretest.MessageID("zq7-b@leak.example"), coretest.Attachment("zq7.txt", "text/plain", []byte("zq7"))))
	inbox := func(acc int64) core.MessageSummary {
		for _, f := range must(t)(e.Svc.ListFolders(ctx, acc)).([]core.Folder) {
			if f.Role == "inbox" {
				page := must(t)(e.Svc.ListMessages(ctx, core.View{FolderID: f.ID}, "", 0)).(core.MessagePage)
				require.Len(t, page.Items, 1)
				return page.Items[0]
			}
		}
		t.Fatalf("no inbox in account %d", acc)
		return core.MessageSummary{}
	}
	aMsg, bMsg := inbox(a.ID), inbox(b.ID)
	bDraft := must(t)(e.Svc.NewDraft(ctx, b.ID, "new", 0)).(core.Draft)
	bDraft.To, bDraft.Subject = []string{"zq7@leak.example"}, "Zq7 draft"
	bDraft = must(t)(e.Svc.SaveDraft(ctx, bDraft)).(core.Draft)
	bIdentity := must(t)(e.Svc.AddIdentity(ctx, b.ID, core.IdentityInput{Name: "Zq7 Alias", Email: "zq7i@leak.example"})).(core.Identity)
	aDraft := must(t)(e.Svc.NewDraft(ctx, a.ID, "new", 0)).(core.Draft)
	// One book bound to B, one standalone that names A's bare sender.
	for acc, card := range map[int64][2]string{b.ID: {"Zq7 Bound", "zq7b@leak.example"}, 0: {"Zq7 Carol", "carol@example.com"}} {
		srv := e.StartCardDAV(t)
		srv.PutCollection("c", "C")
		srv.PutCard("c", "x", "BEGIN:VCARD\r\nVERSION:3.0\r\nFN:"+card[0]+"\r\nEMAIL:"+card[1]+"\r\nEND:VCARD\r\n")
		ab, err := e.Svc.AddAddressBook(ctx, core.AddressBookInput{Preset: "custom", URL: srv.URL(), Username: "alice", Password: "secret"})
		require.NoError(t, err)
		if acc != 0 { // bound as a provider's linked book would be, which the fake server cannot be
			db, err := store.Open(ctx, filepath.Join(e.DataDir, "godwit.db"))
			require.NoError(t, err)
			_, err = db.Execute(ctx, "UPDATE address_books SET account_id = ? WHERE id = ?", acc, ab.ID)
			require.NoError(t, err)
			db.Close()
		}
	}
	// C is given as its INBOX and a label: its other folders, the mail with
	// another label and the drafts that are not of its chosen mail carry the marker.
	c := e.AddAccount(t, "cora@example.com")
	e.Deliver(t, c.ID, "INBOX", coretest.Msg("dave@example.com", "cora@example.com", "Cora plan", "Shown.", coretest.MessageID("cora-plan@x")))
	e.Deliver(t, c.ID, "Archive", coretest.Msg("Zq7 Reply <zq7r@leak.example>", "cora@example.com", "Re: Cora plan", "Zq7 reply body.", coretest.InReplyTo("cora-plan@x")))
	e.Deliver(t, c.ID, "Archive", coretest.Msg("Zq7 Archived <zq7a@leak.example>", "cora@example.com", "Zq7 archived", "Zq7 archived body, please reply by Friday."))
	var cInbox, cArchive int64
	for _, f := range must(t)(e.Svc.ListFolders(ctx, c.ID)).([]core.Folder) {
		switch f.Name {
		case "INBOX":
			cInbox = f.ID
		case "Archive":
			cArchive = f.ID
		}
	}
	archived := must(t)(e.Svc.ListMessages(ctx, core.View{FolderID: cArchive}, "", 0)).(core.MessagePage).Items
	require.Len(t, archived, 2)
	cReply, cArchived := archived[1], archived[0] // newest first
	// A conversation C's INBOX holds one message of: begun (so named) and last
	// answered in Projects, which C does not give, the answer asking for a reply date.
	require.NoError(t, e.IMAP(c.ID).User.Create("Projects", nil))
	now := time.Now()
	e.Deliver(t, c.ID, "Projects", coretest.Msg("Zq7 Lead <zq7l@leak.example>", "cora@example.com", "Zq7 kickoff", "Zq7 kickoff body.",
		coretest.MessageID("zq7-kick@x"), coretest.Date(now.Add(-3*time.Hour))))
	e.Deliver(t, c.ID, "INBOX", coretest.Msg("dave@example.com", "cora@example.com", "Cora status", "Status.",
		coretest.MessageID("cora-status@x"), coretest.InReplyTo("zq7-kick@x"), coretest.Date(now.Add(-2*time.Hour))))
	e.Deliver(t, c.ID, "Projects", coretest.Msg("Zq7 Lead <zq7l@leak.example>", "cora@example.com", "Re: Cora status", "Zq7 asks: reply by Friday.",
		coretest.InReplyTo("cora-status@x"), coretest.Date(now.Add(-time.Hour))))
	var cStatus, cAsk core.MessageSummary
	for _, m := range must(t)(e.Svc.Search(ctx, c.ID, "Cora status", 50)).([]core.MessageSummary) {
		switch m.Subject {
		case "Cora status":
			cStatus = m
		case "Re: Cora status":
			cAsk = m
		}
	}
	require.NotZero(t, cAsk.ID)
	require.Equal(t, cStatus.ThreadID, cAsk.ThreadID)
	chosen := must(t)(e.Svc.CreateLabel(ctx, core.LabelInput{Name: "Chosen", Color: "gray", Icon: "folder-3"})).(core.Label)
	other := must(t)(e.Svc.CreateLabel(ctx, core.LabelInput{Name: "Other", Color: "gray", Icon: "folder-3"})).(core.Label)
	require.NoError(t, e.Svc.SetLabel(ctx, []int64{cArchived.ID}, other.ID, true))
	cDraft := must(t)(e.Svc.NewDraft(ctx, c.ID, "new", 0)).(core.Draft) // the user's own
	cDraft.To, cDraft.Subject = []string{"zq7@leak.example"}, "Zq7 draft"
	cDraft = must(t)(e.Svc.SaveDraft(ctx, cDraft)).(core.Draft)
	cReplyDraft := must(t)(e.Svc.NewDraft(ctx, c.ID, "reply", cArchived.ID)).(core.Draft)
	viewID := must(t)(e.Svc.SaveView(ctx, core.SavedView{Name: "All", Icon: "team", Doc: core.SavedViewDoc{Match: core.MatchAll}})).(int64)
	// Cleanup (ADR 0071), done by the user in Godwit: a batch of B's old mail,
	// one of B's and C's chosen mail, and cleanup lists of B's mail and of B's
	// and C's.
	old := coretest.Date(time.Now().AddDate(-1, 0, 0))
	e.Deliver(t, b.ID, "INBOX", coretest.Msg("Zq7 Old <zq7o@leak.example>", "bert@leak.example", "Zq7 old one", "Zq7 old.", old))
	e.Deliver(t, b.ID, "INBOX", coretest.Msg("Zq7 Old <zq7o@leak.example>", "bert@leak.example", "Zq7 old two", "Zq7 old.", old))
	e.Deliver(t, c.ID, "INBOX", coretest.Msg("dave@example.com", "cora@example.com", "Cora old", "Old.", old))
	idOf := func(folder int64, subject string) int64 {
		for _, m := range must(t)(e.Svc.ListMessages(ctx, core.View{FolderID: folder}, "", 0)).(core.MessagePage).Items {
			if m.Subject == subject {
				return m.ID
			}
		}
		t.Fatalf("no %q", subject)
		return 0
	}
	bBatch := must(t)(e.Svc.DeleteMail(ctx, core.DeleteRequest{IDs: []int64{idOf(bMsg.FolderID, "Zq7 old one")}})).(core.DeleteReceipt)
	cOld := idOf(cInbox, "Cora old")
	// Held, the mail leaves the chosen INBOX for Trash: the record still
	// counts it by the folder it was deleted from.
	mixedBatch := must(t)(e.Svc.DeleteMail(ctx, core.DeleteRequest{IDs: []int64{idOf(bMsg.FolderID, "Zq7 old two"), cOld}})).(core.DeleteReceipt)
	require.Equal(t, 1, bBatch.Messages)
	require.Equal(t, 2, mixedBatch.Messages)
	bList := must(t)(e.Svc.ProposeCleanup(ctx, core.ProposeRequest{IDs: []int64{bMsg.ID}})).(core.CleanupList)
	mixedList := must(t)(e.Svc.ProposeCleanup(ctx, core.ProposeRequest{IDs: []int64{bMsg.ID, cStatus.ID}})).(core.CleanupList)
	img := filepath.Join(t.TempDir(), "dot.png")
	require.NoError(t, os.WriteFile(img, pngDot(), 0o600))
	dir := listen(t, e.Svc)
	mcp, full, ui := dial(t, dir, rpc.RoleMCP), dial(t, dir, rpc.RoleFull), dial(t, dir, rpc.RoleUI)
	// The user's own 期限 on B's thread, which outranks a program's.
	require.NoError(t, ui.Call(ctx, "SetThreadDeadline", nil, bMsg.ThreadID, core.Deadline{Date: time.Now().AddDate(0, 0, 3).Format(time.DateOnly)}))
	// A program's, quoting the answer C does not give.
	require.NoError(t, full.Call(ctx, "SetThreadDeadline", nil, cAsk.ThreadID,
		core.Deadline{Date: time.Now().AddDate(0, 0, 2).Format(time.DateOnly), MessageID: cAsk.ID, Quote: "Zq7 asks: reply by Friday."}))

	const gone = 987654 // an ID nothing ever had
	pick := func(withB bool, id int64) int64 {
		if withB {
			return id
		}
		return gone
	}
	pickMID := func(withB bool, mid string) string {
		if withB {
			return mid
		}
		return "gone@example.com"
	}
	revOf := func(id int64) int64 { return must(t)(e.Svc.GetDraft(ctx, id)).(core.Draft).Revision }
	rev := func() int64 { return revOf(bDraft.ID) }
	tomorrow := time.Now().AddDate(0, 0, 1).Format(time.DateOnly)
	// Each call is made with B's IDs (true) and with gone in their place.
	cases := map[string][]func(withB bool) []any{
		"ListAccounts": {func(bool) []any { return nil }},
		"ListFolders":  {func(w bool) []any { return []any{pick(w, b.ID)} }, func(bool) []any { return []any{c.ID} }},
		"ListThreads": {
			func(w bool) []any { return []any{core.View{FolderID: pick(w, bMsg.FolderID)}, "", 50} },
			func(w bool) []any {
				return []any{core.View{Unified: "starred:" + strconv.FormatInt(pick(w, b.ID), 10)}, "", 50}
			},
			func(bool) []any { return []any{core.View{Unified: "inbox"}, "", 50} },
			func(w bool) []any { return []any{core.View{FolderID: pick(w, cArchive)}, "", 50} },
			func(w bool) []any { return []any{core.View{LabelID: pick(w, other.ID)}, "", 50} },
		},
		"ListMessages": {
			func(w bool) []any { return []any{core.View{FolderID: pick(w, bMsg.FolderID)}, "", 50} },
			func(bool) []any { return []any{core.View{Unified: "inbox"}, "", 50} },
			func(w bool) []any { return []any{core.View{FolderID: pick(w, cArchive)}, "", 50} },
		},
		"GetThread": {
			func(w bool) []any { return []any{pick(w, bMsg.ThreadID)} },
			func(bool) []any { return []any{aMsg.ThreadID} },
			func(w bool) []any { return []any{pick(w, cArchived.ThreadID)} },
			func(bool) []any { return []any{cReply.ThreadID} },
			func(bool) []any { return []any{cStatus.ThreadID} },
		},
		"GetMessageText": {
			func(w bool) []any { return []any{pick(w, bMsg.ID)} },
			func(w bool) []any { return []any{pick(w, cArchived.ID)} },
			func(w bool) []any { return []any{pick(w, cReply.ID)} },
		},
		"Search": {
			func(w bool) []any { return []any{pick(w, b.ID), "zq7", 50} },
			func(bool) []any { return []any{0, "zq7", 50} },
			func(bool) []any { return []any{0, "Hello", 50} },
			func(bool) []any { return []any{c.ID, "zq7", 50} },
		},
		"FindMessagesByMessageID": {
			func(w bool) []any { return []any{pickMID(w, "<zq7-b@leak.example>")} },
			func(w bool) []any { return []any{pickMID(w, "zq7-kick@x")} },
			func(bool) []any { return []any{"cora-plan@x"} },
		},
		"SearchContacts": {func(bool) []any { return []any{"zq7", 50} }, func(bool) []any { return []any{"", 50} }},
		"ListDrafts":     {func(w bool) []any { return []any{pick(w, b.ID)} }, func(bool) []any { return []any{c.ID} }},
		"ListDraftsPage": {func(w bool) []any { return []any{pick(w, b.ID), "", 0} }, func(bool) []any { return []any{c.ID, "", 0} }},
		"GetDraft": {
			func(w bool) []any { return []any{pick(w, bDraft.ID)} },
			func(w bool) []any { return []any{pick(w, cDraft.ID)} },
			func(w bool) []any { return []any{pick(w, cReplyDraft.ID)} },
		},
		"NewDraft": {
			func(w bool) []any { return []any{pick(w, b.ID), "new", 0} },
			func(w bool) []any { return []any{a.ID, "reply", pick(w, bMsg.ID)} },
			func(w bool) []any { return []any{c.ID, "reply", pick(w, cArchived.ID)} },
		},
		"SaveDraft": {
			func(w bool) []any {
				return []any{core.Draft{ID: pick(w, bDraft.ID), Revision: rev(), Subject: "edited"}}
			},
			func(w bool) []any { return []any{core.Draft{ID: pick(w, bDraft.ID), Subject: "edited"}} },
			func(w bool) []any { return []any{core.Draft{AccountID: pick(w, b.ID), Mode: "new", Subject: "edited"}} },
			func(w bool) []any { return []any{core.Draft{ID: pick(w, cDraft.ID), Subject: "edited"}} },
			// A new draft answering mail outside the scope would carry its headers.
			func(w bool) []any {
				return []any{core.Draft{AccountID: c.ID, Mode: "reply", SourceMessageID: pick(w, cArchived.ID), Subject: "edited"}}
			},
		},
		"OpenDraft": {
			func(w bool) []any { return []any{pick(w, bDraft.ID)} },
			func(w bool) []any { return []any{pick(w, cDraft.ID)} },
		},
		"OpenMessage": {
			func(w bool) []any { return []any{pick(w, bMsg.ID)} },
			func(w bool) []any { return []any{pick(w, cArchived.ID)} },
		},
		"ListIdentities": {func(w bool) []any { return []any{pick(w, b.ID)} }, func(bool) []any { return []any{0} }},
		"SetDraftFrom": {
			func(w bool) []any { return []any{pick(w, bDraft.ID), pick(w, b.ID), pick(w, bIdentity.ID), rev()} },
			// A's own draft sent as B's identity would show its address.
			func(w bool) []any { return []any{aDraft.ID, a.ID, pick(w, bIdentity.ID), revOf(aDraft.ID)} },
		},
		"AddAttachmentAt": {
			func(w bool) []any { return []any{pick(w, bDraft.ID), rev(), img, true} },
			func(w bool) []any { return []any{pick(w, cDraft.ID), revOf(cDraft.ID), img, true} },
		},
		"RequestMCPSend": {
			func(w bool) []any { return []any{pick(w, bDraft.ID), rev()} },
			func(w bool) []any { return []any{pick(w, cDraft.ID), revOf(cDraft.ID)} },
		},
		"SetDraftOpenPGP": {
			func(w bool) []any {
				return []any{pick(w, bDraft.ID), rev(), core.DraftOpenPGP{Sign: true, Encrypt: core.OpenPGPEncryptOff}}
			},
			func(w bool) []any {
				return []any{pick(w, cDraft.ID), revOf(cDraft.ID), core.DraftOpenPGP{Sign: true, Encrypt: core.OpenPGPEncryptOff}}
			},
		},
		"SetThreadDeadline": {
			func(w bool) []any {
				return []any{pick(w, bMsg.ThreadID), core.Deadline{Date: tomorrow, MessageID: pick(w, bMsg.ID)}}
			},
			func(w bool) []any {
				return []any{aMsg.ThreadID, core.Deadline{Date: tomorrow, MessageID: pick(w, bMsg.ID)}}
			},
			func(w bool) []any {
				return []any{pick(w, cArchived.ThreadID), core.Deadline{Date: tomorrow, MessageID: pick(w, cArchived.ID)}}
			},
			func(w bool) []any {
				return []any{cReply.ThreadID, core.Deadline{Date: tomorrow, MessageID: pick(w, cReply.ID)}}
			},
		},
		// SimpleLogin is off here: these answer as for a draft or account that does not exist.
		"ListSimpleLoginAliases": {func(w bool) []any { return []any{pick(w, b.ID)} }, func(bool) []any { return []any{0} }},
		"SetDraftSimpleLoginAlias": {
			func(w bool) []any { return []any{pick(w, bDraft.ID), 0, rev()} },
			func(w bool) []any { return []any{pick(w, cDraft.ID), 1, revOf(cDraft.ID)} },
		},
		// An account given in part counts the scope's mail and has no quota.
		"StorageUsage": {func(w bool) []any { return []any{pick(w, b.ID)} }, func(bool) []any { return []any{c.ID} }},
		// B's mail is not deleted, listed or restored, and B's batches and lists answer as missing;
		// one with C's chosen mail too shows only that.
		"DeleteMail": {
			func(w bool) []any { return []any{core.DeleteRequest{IDs: []int64{pick(w, bMsg.ID)}}} },
			func(w bool) []any {
				return []any{core.DeleteRequest{Filter: &core.MailFilter{AccountID: pick(w, b.ID)}}}
			},
			func(w bool) []any {
				return []any{core.DeleteRequest{Filter: &core.MailFilter{FolderID: pick(w, cArchive)}}}
			},
		},
		"ProposeCleanup": {
			func(w bool) []any { return []any{core.ProposeRequest{IDs: []int64{pick(w, bMsg.ID)}}} },
			func(w bool) []any { return []any{core.ProposeRequest{Maybe: []int64{pick(w, cArchived.ID)}}} },
		},
		"GetCleanupList": {func(w bool) []any { return []any{pick(w, bList.ID)} }, func(bool) []any { return []any{mixedList.ID} }},
		"OpenCleanup":    {func(w bool) []any { return []any{pick(w, bList.ID), []int64{bMsg.ID}} }},
		"UndoCleanup":    {func(w bool) []any { return []any{pick(w, bBatch.BatchID), []int64(nil)} }},
		"CleanupRecord":  {func(w bool) []any { return []any{pick(w, bBatch.BatchID)} }, func(bool) []any { return []any{mixedBatch.BatchID} }},
		"CleanupBatches": {func(bool) []any { return nil }},
		"SavedViews":     {func(bool) []any { return nil }},
		"ViewContents":   {func(bool) []any { return []any{viewID, 50} }},
		"ViewGroupPage":  {func(bool) []any { return []any{viewID, core.ViewGroupOther, "", 50} }},
	}
	params := []json.RawMessage{json.RawMessage(`1`), json.RawMessage(`"new"`), json.RawMessage(`0`), json.RawMessage(`true`)} // NewDraft's and AddAttachmentAt's allowed forms
	var allowed, covered []string
	for m := range reflect.TypeFor[*core.Service]().Methods() {
		if rpc.MCPAllowed(m.Name, params) {
			allowed = append(allowed, m.Name)
		}
	}
	for m := range cases {
		covered = append(covered, m)
	}
	require.ElementsMatch(t, allowed, covered, "every mcp method needs a case here: say what it does under a scope")

	call := func(c *rpc.Client, method string, args []any) string {
		var raw json.RawMessage
		err := c.Call(ctx, method, &raw, args...)
		if we := (*rpc.WireError)(nil); errors.As(err, &we) {
			b, _ := json.Marshal(we)
			return string(b)
		}
		require.NoError(t, err, method)
		return string(raw)
	}
	digits := regexp.MustCompile(`[0-9]+`)
	same := func(withB, without string) bool { // the IDs aside, which differ by construction
		return digits.ReplaceAllString(withB, "N") == digits.ReplaceAllString(without, "N")
	}
	leaked := func(out string) bool {
		l := strings.ToLower(out)
		return strings.Contains(l, "zq7") || strings.Contains(l, "leak.example")
	}
	sees := func(c *rpc.Client) bool {
		saw := false
		for method, calls := range cases {
			for _, args := range calls {
				saw = leaked(call(c, method, args(true))) || saw
			}
		}
		return saw
	}

	require.NoError(t, e.Svc.SetMCPScope(ctx, core.MCPScope{Scoped: true, Accounts: []core.MCPScopeAccount{
		{AccountID: a.ID, Whole: true}, {AccountID: c.ID, FolderIDs: []int64{cInbox}, LabelIDs: []int64{chosen.ID}}}}))
	drafts := func() string {
		return call(full, "GetDraft", []any{bDraft.ID}) + call(full, "GetDraft", []any{cDraft.ID}) + call(full, "ListDrafts", []any{c.ID})
	}
	before, audited := drafts(), auditRows(t, e.DataDir)
	for method, calls := range cases {
		for i, args := range calls {
			withB, without := call(mcp, method, args(true)), call(mcp, method, args(false))
			assert.False(t, leaked(withB), "%s #%d: %s", method, i, withB)
			assert.True(t, same(withB, without), "%s #%d: B's IDs must answer as missing ones:\n%s\n%s", method, i, withB, without)
		}
	}
	settings := must(t)(e.Svc.GetSettings(ctx)).(core.Settings)
	settings.MCPSend = core.MCPSendDirect
	must(t)(e.Svc.SetSettings(ctx, settings))
	withB, without := call(mcp, "RequestMCPSend", []any{bDraft.ID, rev()}), call(mcp, "RequestMCPSend", []any{gone, rev()})
	assert.True(t, same(withB, without), "sent at once, B's draft is missing all the same:\n%s\n%s", withB, without)
	withB = call(mcp, "RequestMCPSend", []any{cDraft.ID, revOf(cDraft.ID)})
	assert.True(t, same(withB, without), "sent at once, C's own draft is missing all the same:\n%s\n%s", withB, without)
	settings.MCPSend = core.MCPSendConfirm
	must(t)(e.Svc.SetSettings(ctx, settings))
	assert.Equal(t, before, drafts(), "nothing written to B's and C's drafts")
	assert.Empty(t, e.Sent(b.ID))
	assert.Empty(t, e.Sent(c.ID))
	assert.Empty(t, must(t)(e.Svc.PendingMCPSends(ctx)), "no send of B's or C's draft asked for")
	assert.Equal(t, audited, auditRows(t, e.DataDir), "a call outside the scope, as one on nothing, is not audited")
	assert.Empty(t, shown, "nothing outside the scope put on screen")

	var accs []core.Account
	require.NoError(t, mcp.Call(ctx, "ListAccounts", &accs))
	require.Len(t, accs, 2)
	assert.Equal(t, []int64{a.ID, c.ID}, []int64{accs[0].ID, accs[1].ID}, "C, given in part, is listed")
	var folders []core.Folder
	require.NoError(t, mcp.Call(ctx, "ListFolders", &folders, c.ID))
	require.Len(t, folders, 1)
	assert.Equal(t, cInbox, folders[0].ID, "only C's chosen folder")
	var th core.Thread
	require.NoError(t, mcp.Call(ctx, "GetThread", &th, cReply.ThreadID))
	require.Len(t, th.Messages, 1, "the reply in C's Archive is left out")
	// Replacing the program's 期限 that quotes C's unchosen mail hands back none of it.
	var removed core.RemovedDeadline
	require.NoError(t, mcp.Call(ctx, "SetThreadDeadline", &removed, cAsk.ThreadID,
		core.Deadline{Date: tomorrow, MessageID: cStatus.ID, Quote: "Status."}))
	assert.Equal(t, core.RemovedDeadline{ThreadID: cAsk.ThreadID}, removed)
	// Of a batch and a list with C's chosen mail and B's, mcp gets C's part, and undoes only it.
	var rec core.CleanupBatch
	require.NoError(t, mcp.Call(ctx, "CleanupRecord", &rec, mixedBatch.BatchID))
	assert.Equal(t, 1, rec.Messages)
	require.Len(t, rec.Items, 1)
	assert.Equal(t, cOld, rec.Items[0].MessageID)
	var batches []core.CleanupBatch
	require.NoError(t, mcp.Call(ctx, "CleanupBatches", &batches))
	require.Len(t, batches, 1, "B's own batch is left out")
	assert.Equal(t, mixedBatch.BatchID, batches[0].ID)
	assert.Equal(t, []string{"dave@example.com"}, batches[0].Senders)
	var list core.CleanupList
	require.NoError(t, mcp.Call(ctx, "GetCleanupList", &list, mixedList.ID))
	assert.Equal(t, 1, list.Messages)
	var undone core.UndoReceipt
	require.NoError(t, mcp.Call(ctx, "UndoCleanup", &undone, mixedBatch.BatchID, []int64(nil)))
	assert.Equal(t, core.UndoReceipt{Restored: 1}, undone)
	require.NoError(t, full.Call(ctx, "CleanupRecord", &rec, mixedBatch.BatchID))
	assert.Equal(t, 1, rec.Held, "B's mail is still held")
	assert.True(t, sees(full), "full is not scoped")
	assert.True(t, sees(ui), "ui is not scoped")
	require.NoError(t, e.Svc.SetMCPScope(ctx, core.MCPScope{}))
	assert.True(t, sees(mcp), "unscoped, mcp reads every account")
}

// pngDot is a 1×1 PNG.
func pngDot() []byte {
	var buf bytes.Buffer
	png.Encode(&buf, image.NewGray(image.Rect(0, 0, 1, 1)))
	return buf.Bytes()
}
