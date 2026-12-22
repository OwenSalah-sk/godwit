package core

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/godwit-email/godwit/core/internal/testllm"
)

// old is a date out of the 30 days that protect mail.
const old = "Mon, 05 Jan 2026 09:00:00 +0000"

func oldMsg(id, from string) string {
	return eml(id, from, "alice@example.com", "s "+id, old, "body "+id)
}

func asProgram() context.Context { return WithExternalSource(bg, AuditLocalAPI) }

// shown counts the message's rows the lists show.
func (e *syncEnv) shown(t *testing.T, mid string) int {
	t.Helper()
	return e.count(t, "SELECT count(*) FROM messages m WHERE m.message_id = ? AND "+notPurgedCond, mid)
}

// A delete holds the mail: gone from lists at once, in Trash on the server
// until its hold ends, then deleted for good. Protected mail stays, counted
// by reason, and the batch is audited.
func TestDeleteMailHolds(t *testing.T) {
	clock := useTestClock(t)
	e := newSyncEnv(t)
	e.put(t, "INBOX", oldMsg("gone@x", "news@shop.example"))
	e.putFlagged(t, "INBOX", oldMsg("starred@x", "news@shop.example"), imap.FlagFlagged)
	e.putFlagged(t, "INBOX", oldMsg("answered@x", "news@shop.example"), imap.FlagAnswered)
	e.put(t, "INBOX", eml("new@x", "news@shop.example", "alice@example.com", "new", clock.Now().Format(time.RFC1123Z), "b"))
	e.sync(t)

	r, err := e.s.DeleteMail(asProgram(), DeleteRequest{Filter: &MailFilter{From: "shop.example"}, Reason: "newsletters"})
	require.NoError(t, err)
	assert.Equal(t, 1, r.Messages)
	assert.Equal(t, map[string]int{ProtectStarred: 1, ProtectAnswered: 1, ProtectRecent: 1}, r.Skipped)
	assert.Equal(t, []string{"news@shop.example"}, r.Senders)
	assert.WithinDuration(t, clock.Now().AddDate(0, 0, DefaultHoldDays), r.Due, time.Second)
	assert.Zero(t, e.shown(t, "gone@x"), "out of the lists at once")
	assert.Equal(t, 1, e.count(t, "SELECT count(*) FROM audit_log WHERE tool = 'DeleteMail' AND source = ? AND target_id = ?", AuditLocalAPI, r.BatchID))

	e.sync(t)
	assert.Contains(t, e.onServer(t, "Trash"), "gone@x", "held in Trash")
	clock.Advance(DefaultHoldDays * 24 * time.Hour)
	e.sync(t)
	e.sync(t)
	assert.NotContains(t, e.onServer(t, "Trash"), "gone@x")
	b, err := e.s.CleanupRecord(bg, r.BatchID)
	require.NoError(t, err)
	assert.Equal(t, 1, b.Deleted)
	assert.Equal(t, "deleted", b.Items[0].State)
}

// Two deletes at once hold each message once.
func TestDeleteMailConcurrent(t *testing.T) {
	useTestClock(t)
	e := newSyncEnv(t)
	for i := range 5 {
		e.put(t, "INBOX", oldMsg(fmt.Sprintf("m%d@x", i), "news@shop.example"))
	}
	e.sync(t)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			_, err := e.s.DeleteMail(asProgram(), DeleteRequest{Filter: &MailFilter{From: "shop.example"}})
			assert.NoError(t, err)
		})
	}
	wg.Wait()
	assert.Equal(t, 5, e.count(t, "SELECT count(*) FROM cleanup_items"))
	assert.Equal(t, 5, e.count(t, "SELECT count(*) FROM ops WHERE kind = 'purge' AND state = 'pending'"))
}

// Mail from someone the user wrote to, or in a conversation the user wrote
// in, is protected.
func TestDeleteMailProtectsCorrespondence(t *testing.T) {
	useTestClock(t)
	e := newSyncEnv(t)
	e.put(t, "Sent", eml("out@x", "alice@example.com", "Carol <carol@example.com>", "hi", old, "hi"))
	e.put(t, "INBOX", oldMsg("carol@x", "Carol <carol@example.com>"))
	e.put(t, "INBOX", eml("thread@x", "dave@example.com", "alice@example.com", "Re: plan", old, "x", "In-Reply-To: <mine@x>"))
	e.put(t, "Sent", eml("mine@x", "alice@example.com", "erin@example.com", "plan", old, "x"))
	e.sync(t)
	r, err := e.s.DeleteMail(asProgram(), DeleteRequest{IDs: []int64{e.idOf(t, "carol@x"), e.idOf(t, "thread@x")}})
	require.NoError(t, err)
	assert.Zero(t, r.Messages)
	assert.Equal(t, map[string]int{ProtectContact: 1, ProtectReplied: 1}, r.Skipped)
}

// UndoCleanup cancels the permanent delete and moves the mail back.
func TestUndoCleanupRestores(t *testing.T) {
	clock := useTestClock(t)
	e := newSyncEnv(t)
	e.put(t, "INBOX", oldMsg("m@x", "news@shop.example"))
	e.sync(t)
	r, err := e.s.DeleteMail(asProgram(), DeleteRequest{IDs: []int64{e.idOf(t, "m@x")}})
	require.NoError(t, err)
	e.sync(t)
	u, err := e.s.UndoCleanup(WithExternalSource(bg, AuditMCP), r.BatchID, nil)
	require.NoError(t, err)
	assert.Equal(t, UndoReceipt{Restored: 1}, u)
	assert.Equal(t, 1, e.shown(t, "m@x"))
	clock.Advance(30 * 24 * time.Hour)
	e.sync(t)
	e.sync(t)
	assert.Equal(t, []string{"m@x"}, e.onServer(t, "INBOX"))
	b, err := e.s.CleanupRecord(bg, r.BatchID)
	require.NoError(t, err)
	assert.Equal(t, 1, b.Undone)
}

// Mail the user took out of Trash since is theirs: the undo leaves it.
func TestUndoCleanupSkipsMailMovedSince(t *testing.T) {
	useTestClock(t)
	e := newSyncEnv(t)
	e.put(t, "INBOX", oldMsg("m@x", "news@shop.example"))
	e.sync(t)
	id := e.idOf(t, "m@x")
	r, err := e.s.DeleteMail(asProgram(), DeleteRequest{IDs: []int64{id}})
	require.NoError(t, err)
	require.NoError(t, e.s.Move(bg, []int64{id}, e.folderID(t, "Archive")))
	u, err := e.s.UndoCleanup(bg, r.BatchID, nil)
	require.NoError(t, err)
	assert.Equal(t, UndoReceipt{Changed: 1}, u)
	e.sync(t)
	assert.Equal(t, []string{"m@x"}, e.onServer(t, "Archive"))
}

// Past the source's cap, the delete becomes a cleanup list; the user's
// confirmation deletes at once, protected mail included when checked.
func TestDeleteMailOverCapBecomesList(t *testing.T) {
	clock := useTestClock(t)
	setFor(t, &cleanupCapMessages, 1)
	e := newSyncEnv(t)
	e.put(t, "INBOX", oldMsg("a@x", "news@shop.example"))
	e.put(t, "INBOX", oldMsg("b@x", "news@shop.example"))
	e.putFlagged(t, "INBOX", oldMsg("c@x", "news@shop.example"), imap.FlagFlagged)
	e.sync(t)
	r, err := e.s.DeleteMail(asProgram(), DeleteRequest{Filter: &MailFilter{From: "@shop.example"}})
	require.NoError(t, err)
	require.NotNil(t, r.List)
	assert.Zero(t, r.BatchID)
	assert.Equal(t, 1, e.shown(t, "a@x"), "nothing held")
	l := *r.List
	require.Len(t, l.Groups, 2)
	assert.Equal(t, "suggested", l.Groups[0].Kind)
	assert.Equal(t, "news@shop.example", l.Groups[0].Sender)
	assert.Equal(t, 2, l.Groups[0].Messages)
	assert.True(t, l.Groups[0].Items[0].Checked)
	assert.Equal(t, CleanupGroup{Kind: "protected", Protected: ProtectStarred, Messages: 1, Bytes: l.Groups[1].Bytes, Items: l.Groups[1].Items}, l.Groups[1])
	assert.False(t, l.Groups[1].Items[0].Checked)

	c, err := e.s.ConfirmCleanup(bg, l.ID, []int64{e.idOf(t, "a@x"), e.idOf(t, "c@x")})
	require.NoError(t, err)
	assert.Equal(t, 2, c.Messages)
	assert.WithinDuration(t, clock.Now().Add(UndoPurgeWindow), c.Due, time.Second)
	assert.Equal(t, 1, e.count(t, "SELECT count(*) FROM audit_log WHERE tool = 'DeleteMail' AND source = ? AND target_id = ?", AuditUI, c.BatchID), "the user's confirmation")
	_, err = e.s.ConfirmCleanup(bg, l.ID, []int64{e.idOf(t, "b@x")})
	assert.Error(t, err, "confirmed once")
	clock.Advance(UndoPurgeWindow)
	e.sync(t)
	e.sync(t)
	assert.Equal(t, []string{"b@x"}, e.onServer(t, "INBOX"))
	assert.NotContains(t, e.onServer(t, "Trash"), "a@x")
	bs, err := e.s.CleanupBatches(bg)
	require.NoError(t, err)
	require.Len(t, bs, 1)
	assert.True(t, bs[0].Confirmed)
}

// AI 删除邮件 governs Wit and the mcp role, not the user's programs.
func TestAIDeleteSetting(t *testing.T) {
	useTestClock(t)
	e := newSyncEnv(t)
	e.put(t, "INBOX", oldMsg("a@x", "news@shop.example"))
	e.sync(t)
	set := func(level string) {
		st, err := e.s.GetSettings(bg)
		require.NoError(t, err)
		st.AIDelete = level
		_, err = e.s.SetSettings(bg, st)
		require.NoError(t, err)
	}
	mcp := WithExternalSource(bg, AuditMCP)
	req := DeleteRequest{IDs: []int64{e.idOf(t, "a@x")}}
	set(AIDeleteOff)
	_, err := e.s.DeleteMail(mcp, req)
	assert.ErrorIs(t, err, ErrAIDeleteOff)
	_, err = e.s.ProposeCleanup(mcp, ProposeRequest{IDs: req.IDs})
	assert.ErrorIs(t, err, ErrAIDeleteOff)
	set(AIDeleteConfirm)
	r, err := e.s.DeleteMail(mcp, req)
	require.NoError(t, err)
	assert.NotNil(t, r.List, "only on the user's confirmation")
	r, err = e.s.DeleteMail(asProgram(), req)
	require.NoError(t, err)
	assert.Equal(t, 1, r.Messages, "a program is the user's own")
}

// Trash's auto-purge leaves held mail to its hold.
func TestAutoPurgeYieldsToHold(t *testing.T) {
	useTestClock(t)
	e := newSyncEnv(t)
	e.put(t, "INBOX", oldMsg("m@x", "news@shop.example"))
	e.put(t, "Trash", oldMsg("control@x", "news@shop.example"))
	e.sync(t)
	require.NoError(t, e.s.SetPurge(bg, e.acc.ID, "trash", 1))
	_, err := e.s.DeleteMail(asProgram(), DeleteRequest{IDs: []int64{e.idOf(t, "m@x")}})
	require.NoError(t, err)
	e.sync(t)
	e.age(t, 3)
	e.sync(t)
	e.sync(t)
	assert.Equal(t, []string{"m@x"}, e.onServer(t, "Trash"), "the purge ran, and left the held mail")
}

// 立即释放 deletes the held mail now.
func TestFinalizeDelete(t *testing.T) {
	useTestClock(t)
	e := newSyncEnv(t)
	e.put(t, "INBOX", oldMsg("m@x", "news@shop.example"))
	e.sync(t)
	r, err := e.s.DeleteMail(asProgram(), DeleteRequest{IDs: []int64{e.idOf(t, "m@x")}})
	require.NoError(t, err)
	e.sync(t)
	require.NoError(t, e.s.FinalizeDelete(bg, r.BatchID))
	e.sync(t)
	e.sync(t)
	assert.NotContains(t, e.onServer(t, "Trash"), "m@x")
}

// A program's DeleteForever holds the mail too.
// A program's DeleteForever across accounts is refused, whichever comes first.
func TestProgramDeleteForeverMixedAccounts(t *testing.T) {
	useTestClock(t)
	e := newSyncEnv(t)
	e.put(t, "Trash", oldMsg("m@x", "news@shop.example"))
	e.sync(t)
	acc, err := e.s.AddLocalArchive(bg, "旧邮件")
	require.NoError(t, err)
	inbox := e.count(t, "SELECT id FROM folders WHERE account_id = ? AND role = 'inbox'", acc.ID)
	p := filepath.Join(t.TempDir(), "a.eml")
	require.NoError(t, os.WriteFile(p, []byte(oldMsg("a@x", "news@shop.example")), 0o644))
	_, err = e.s.ImportEML(bg, acc.ID, int64(inbox), []string{p})
	require.NoError(t, err)
	require.NoError(t, e.s.Delete(bg, []int64{e.idOf(t, "a@x")}))

	require.Error(t, e.s.DeleteForever(asProgram(), []int64{e.idOf(t, "m@x"), e.idOf(t, "a@x")}))
	assert.Equal(t, 1, e.count(t, "SELECT count(*) FROM messages WHERE id = ?", e.idOf(t, "a@x")))
	assert.Zero(t, e.count(t, "SELECT count(*) FROM cleanup_batches"))
}

func TestProgramDeleteForeverHolds(t *testing.T) {
	useTestClock(t)
	e := newSyncEnv(t)
	e.put(t, "Trash", oldMsg("m@x", "news@shop.example"))
	e.sync(t)
	_, err := e.s.db.Execute(bg, "INSERT INTO message_aliases(id, message_id) VALUES (?, ?)", 99999, e.idOf(t, "m@x"))
	require.NoError(t, err)
	require.NoError(t, e.s.DeleteForever(asProgram(), []int64{99999}), "by a merged message's old ID")
	bs, err := e.s.CleanupBatches(bg)
	require.NoError(t, err)
	require.Len(t, bs, 1)
	assert.Equal(t, CleanupFull, bs[0].Source)
	assert.Equal(t, 1, bs[0].Held)
}

// A triage change is recorded and undone; a flag the user changed since stays.
func TestTriageUndo(t *testing.T) {
	useTestClock(t)
	e := newSyncEnv(t)
	e.put(t, "INBOX", oldMsg("a@x", "news@shop.example"))
	e.put(t, "INBOX", oldMsg("b@x", "news@shop.example"))
	e.sync(t)
	a, b := e.idOf(t, "a@x"), e.idOf(t, "b@x")
	_, err := e.s.triage(bg, CleanupArchive, "", []int64{a}, func() error { return e.s.MoveToRole(bg, []int64{a}, "archive") })
	require.NoError(t, err)
	_, err = e.s.triage(bg, CleanupRead, "", []int64{a, b}, func() error { return e.s.SetFlags(bg, []int64{a, b}, []string{`\Seen`}, nil) })
	require.NoError(t, err)
	require.NoError(t, e.s.SetFlags(bg, []int64{b}, nil, []string{`\Seen`}))
	bs, err := e.s.CleanupBatches(bg)
	require.NoError(t, err)
	require.Len(t, bs, 2)
	u, err := e.s.UndoCleanup(bg, bs[0].ID, nil) // the read
	require.NoError(t, err)
	assert.Equal(t, UndoReceipt{Restored: 1, Changed: 1}, u)
	u, err = e.s.UndoCleanup(bg, bs[1].ID, nil) // the archive
	require.NoError(t, err)
	assert.Equal(t, UndoReceipt{Restored: 1}, u)
	e.sync(t)
	assert.ElementsMatch(t, []string{"a@x", "b@x"}, e.onServer(t, "INBOX"))
}

// Wit deletes through DeleteMail and takes it back with undo_cleanup; both
// read what the receipt says.
func TestWitDeleteMailAndUndo(t *testing.T) {
	e := newSkillEnv(t)
	_, err := e.s.db.Execute(bg, "INSERT INTO folders(account_id, name, role) VALUES (1, 'Trash', 'trash')")
	require.NoError(t, err)
	e.srv.Script(
		testllm.Turn{Calls: []testllm.Call{{Name: "search_mail", Args: `{"query":"harbour"}`}}},
		testllm.Turn{Calls: []testllm.Call{{Name: "delete_mail", Args: `{"ids":[1],"reason":"old plans"}`}}},
		testllm.Turn{Text: []string{"ok"}})
	evs := e.ask(t, e.askConv(t).ID, "Delete it")
	require.Equal(t, "done", evs[len(evs)-1].Kind, "%+v", evs[len(evs)-1].Err)
	rs := witResults(evs, "delete_mail")
	require.Len(t, rs, 1)
	var r struct {
		BatchID  int64 `json:"batch_id"`
		Messages int   `json:"messages"`
	}
	require.NoError(t, json.Unmarshal(rs[0].Result.Output, &r), "%s %s", rs[0].Result.Output, rs[0].Result.Error)
	assert.Equal(t, 1, r.Messages)
	bs, err := e.s.CleanupBatches(bg)
	require.NoError(t, err)
	require.Len(t, bs, 1)
	assert.Equal(t, CleanupWit, bs[0].Source)
	assert.Equal(t, "old plans", bs[0].Reason)

	e.srv.Script(
		testllm.Turn{Calls: []testllm.Call{{Name: "undo_cleanup", Args: fmt.Sprintf(`{"batch_id":%d}`, r.BatchID)}}},
		testllm.Turn{Text: []string{"ok"}})
	evs = e.ask(t, e.askConv(t).ID, "Undo it")
	require.Equal(t, "done", evs[len(evs)-1].Kind, "%+v", evs[len(evs)-1].Err)
	rs = witResults(evs, "undo_cleanup")
	require.Len(t, rs, 1)
	assert.JSONEq(t, `{"restored":1,"changed_since":0,"already_deleted":0}`, string(rs[0].Result.Output))
}

// A program's picks on OpenCleanup never check protected mail, nor a part
// of a sender's row: the window shows all that its 删除 deletes.
func TestOpenCleanupPicksOnlyWhatShows(t *testing.T) {
	useTestClock(t)
	e := newSyncEnv(t)
	e.put(t, "INBOX", oldMsg("a@x", "news@shop.example"))
	e.put(t, "INBOX", oldMsg("b@x", "news@shop.example"))
	e.put(t, "INBOX", oldMsg("c@x", "deals@deals.example"))
	e.putFlagged(t, "INBOX", oldMsg("starred@x", "bank@bank.example"), imap.FlagFlagged)
	e.sync(t)
	a, b, c, starred := e.idOf(t, "a@x"), e.idOf(t, "b@x"), e.idOf(t, "c@x"), e.idOf(t, "starred@x")
	mcp := WithExternalSource(bg, AuditMCP)
	l, err := e.s.ProposeCleanup(mcp, ProposeRequest{IDs: []int64{a, b, c, starred}, Reason: "old"})
	require.NoError(t, err)
	_ = e.s.OpenCleanup(mcp, l.ID, []int64{a, c, starred}) // no window in a test; the picks are kept
	got, err := e.s.GetCleanupList(bg, l.ID)
	require.NoError(t, err)
	checked := map[int64]bool{}
	for _, g := range got.Groups {
		for _, it := range g.Items {
			checked[it.ID] = it.Checked
		}
	}
	assert.Equal(t, map[int64]bool{a: false, b: false, c: true, starred: false}, checked, "half of shop.example's row and the starred mail stay unchecked")
}

// Wit's move to Trash leaves protected mail where it is, and fails when the
// user does not let AI delete mail: Trash may be emptied for good later.
func TestWitTrashKeepsProtectedMail(t *testing.T) {
	useTestClock(t)
	e := newSyncEnv(t)
	e.put(t, "INBOX", oldMsg("a@x", "news@shop.example"))
	e.put(t, "INBOX", eml("new@x", "news@shop.example", "alice@example.com", "s", time.Now().Format(time.RFC1123Z), "b"))
	e.putFlagged(t, "INBOX", oldMsg("starred@x", "bank@bank.example"), imap.FlagFlagged)
	e.sync(t)
	keep, skipped, err := e.s.trashable(bg, []int64{e.idOf(t, "a@x"), e.idOf(t, "new@x"), e.idOf(t, "starred@x")})
	require.NoError(t, err)
	assert.ElementsMatch(t, []int64{e.idOf(t, "a@x"), e.idOf(t, "new@x")}, keep, "recent mail can still go to Trash or Junk")
	assert.Equal(t, map[string]int{ProtectStarred: 1}, skipped)

	st, err := e.s.GetSettings(bg)
	require.NoError(t, err)
	st.AIDelete = AIDeleteOff
	_, err = e.s.SetSettings(bg, st)
	require.NoError(t, err)
	_, _, err = e.s.trashable(bg, []int64{e.idOf(t, "a@x")})
	assert.ErrorIs(t, err, ErrAIDeleteOff)
}

// A triage batch with a message deleted since still undoes the rest, and
// the record says the gone one is deleted.
func TestTriageUndoAfterOneIsGone(t *testing.T) {
	useTestClock(t)
	e := newSyncEnv(t)
	e.put(t, "INBOX", oldMsg("a@x", "news@shop.example"))
	e.put(t, "INBOX", oldMsg("b@x", "news@shop.example"))
	e.sync(t)
	a, b := e.idOf(t, "a@x"), e.idOf(t, "b@x")
	id, err := e.s.triage(bg, CleanupTrash, "", []int64{a, b}, func() error { return e.s.Delete(bg, []int64{a, b}) })
	require.NoError(t, err)
	e.sync(t)
	_, err = e.s.db.Execute(bg, "DELETE FROM messages WHERE id = ?", a)
	require.NoError(t, err)
	u, err := e.s.UndoCleanup(bg, id, nil)
	require.NoError(t, err)
	assert.Equal(t, UndoReceipt{Restored: 1, Gone: 1}, u)
}

// A program empties Trash or Junk only, as the user does; held mail goes
// when the user empties Trash.
func TestEmptyFolderRolesAndHeldMail(t *testing.T) {
	clock := useTestClock(t)
	e := newSyncEnv(t)
	e.put(t, "INBOX", oldMsg("in@x", "news@shop.example"))
	e.put(t, "INBOX", oldMsg("held@x", "news@shop.example"))
	e.sync(t)
	inbox, _ := e.s.roleFolder(bg, e.acc.ID, "inbox")
	_, err := e.s.EmptyFolder(asProgram(), inbox)
	require.ErrorContains(t, err, "cannot empty")
	require.NoError(t, e.s.DeleteForever(asProgram(), []int64{e.idOf(t, "in@x")}), "not in Trash: nothing to do")
	bs, err := e.s.CleanupBatches(bg)
	require.NoError(t, err)
	assert.Empty(t, bs)

	_, err = e.s.DeleteMail(asProgram(), DeleteRequest{IDs: []int64{e.idOf(t, "held@x")}})
	require.NoError(t, err)
	e.sync(t)
	trash, _ := e.s.roleFolder(bg, e.acc.ID, "trash")
	_, err = e.s.EmptyFolder(bg, trash)
	require.NoError(t, err)
	clock.Advance(UndoPurgeWindow + time.Second)
	e.sync(t)
	e.sync(t)
	assert.Empty(t, e.onServer(t, "Trash"), "the held mail went with the rest")
}

// A local archive has no server Trash: AI's delete hides its mail, undo
// shows it again, and the mail is deleted for good, original and all, when
// its hold ends.
func TestDeleteMailHoldsLocalArchive(t *testing.T) {
	clock := useTestClock(t)
	e := newSyncEnv(t)
	acc, err := e.s.AddLocalArchive(bg, "旧邮件")
	require.NoError(t, err)
	inbox := e.count(t, "SELECT id FROM folders WHERE account_id = ? AND role = 'inbox'", acc.ID)
	var paths []string
	for _, id := range []string{"a@x", "b@x"} {
		p := filepath.Join(t.TempDir(), id+".eml")
		require.NoError(t, os.WriteFile(p, []byte(oldMsg(id, "news@shop.example")), 0o644))
		paths = append(paths, p)
	}
	_, err = e.s.ImportEML(bg, acc.ID, int64(inbox), paths)
	require.NoError(t, err)
	a, b := e.idOf(t, "a@x"), e.idOf(t, "b@x")

	r, err := e.s.DeleteMail(WithExternalSource(bg, AuditMCP), DeleteRequest{IDs: []int64{a, b}})
	require.NoError(t, err)
	assert.Equal(t, 2, r.Messages)
	assert.Zero(t, e.shown(t, "a@x")+e.shown(t, "b@x"), "hidden at once")
	u, err := e.s.UndoCleanup(bg, r.BatchID, []int64{b})
	require.NoError(t, err)
	assert.Equal(t, 1, u.Restored)
	assert.Equal(t, 1, e.shown(t, "b@x"))

	clock.Advance(time.Until(r.Due) + time.Hour)
	require.Eventually(t, func() bool { return e.count(t, "SELECT count(*) FROM messages WHERE id = ?", a) == 0 }, 5*time.Second, 10*time.Millisecond)
	assert.Equal(t, 1, e.count(t, "SELECT count(*) FROM messages WHERE id = ?", b), "the undone one stays")
	assert.Zero(t, e.count(t, "SELECT count(*) FROM ops WHERE account_id = ? AND state = 'pending'", acc.ID))
	rec, err := e.s.CleanupRecord(bg, r.BatchID)
	require.NoError(t, err)
	assert.Equal(t, 1, rec.Deleted)
}
