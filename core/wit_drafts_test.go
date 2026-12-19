package core

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/godwit-email/godwit/core/ai/mask"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/core/internal/testllm"
	"github.com/godwit-email/godwit/core/mail"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// callOutput is the output the model got for its call callID in req.
func callOutput(t *testing.T, req testllm.Request, callID string) string {
	t.Helper()
	var msgs []map[string]any
	require.NoError(t, json.Unmarshal(req.Messages, &msgs))
	for _, m := range msgs {
		if m["tool_call_id"] == callID {
			s, _ := m["content"].(string)
			return s
		}
	}
	t.Fatalf("no result for %s", callID)
	return ""
}

// proposeEdit asks for an edit_draft with args and returns its interrupted event.
func (e skillEnv) proposeEdit(t *testing.T, args string) WitEvent {
	t.Helper()
	e.srv.Script(testllm.Turn{Calls: []testllm.Call{{Name: "edit_draft", Args: args}}}, testllm.Turn{Text: []string{"Edited."}})
	evs := e.ask(t, e.askConv(t).ID, "change my draft")
	last := evs[len(evs)-1]
	require.Equal(t, "interrupted", last.Kind, "%+v", last)
	require.Len(t, last.Approvals, 1)
	return last
}

// Approved, an edit_draft changes the subject, recipients and editable body
// it names, keeps the quote and signature, and is a program write the
// compose window hears of; its card can open the draft.
func TestEditDraftApproved(t *testing.T) {
	e := newAssistEnv(t)
	d := e.replyDraft(t, "<p>See you Friday.</p>")
	_, quote, sig := mail.SplitDraft(d.HTML)
	require.NotEmpty(t, quote)
	in := e.proposeEdit(t, fmt.Sprintf(`{"draft_id":%d,"subject":"Re: Friday","to":["carol@example.com"],"cc":[],"html":"<p>See you Saturday.</p>"}`, d.ID))
	a := in.Approvals[0]
	var args editDraftArgs
	require.NoError(t, json.Unmarshal(a.Args, &args))
	assert.Equal(t, d.Subject, args.OldSubject)
	assert.Equal(t, d.To, args.OldTo, "the card shows who it went to")
	assert.Contains(t, args.Old, "See you Friday.")
	assert.Nil(t, args.Cc, "an unchanged field is left out")
	assert.Contains(t, a.Summary, "Edit draft")
	assert.Equal(t, d.Revision, e.getDraft(t, d.ID).Revision, "nothing saved before approval")

	sub, unsub := e.s.Subscribe()
	defer unsub()
	require.NoError(t, e.s.ResolveApproval(t.Context(), a.ID, true))
	e.waitRunOf(t, in.RunID, "done")
	got := e.getDraft(t, d.ID)
	assert.Equal(t, "Re: Friday", got.Subject)
	assert.Equal(t, []string{"carol@example.com"}, got.To)
	editable, q, s := mail.SplitDraft(got.HTML)
	assert.Contains(t, editable, "See you Saturday.")
	assert.Equal(t, quote, q, "the quote stays")
	assert.Equal(t, sig, s, "the signature stays")
	assert.Equal(t, d.Revision+1, got.Revision)
	assert.True(t, got.FromProgram)
	id, err := e.s.DraftForApproval(t.Context(), a.ID)
	require.NoError(t, err)
	assert.Equal(t, d.ID, id)
	for heard := false; !heard; {
		select {
		case ev := <-sub:
			heard = ev.Type == events.DraftsChanged && ev.DraftID == d.ID // its compose window reloads
		case <-time.After(time.Second):
			t.Fatal("no drafts.changed")
		}
	}
}

// A draft changed after the edit was proposed is not overwritten.
func TestEditDraftStale(t *testing.T) {
	e := newAssistEnv(t)
	d := e.newDraft(t, "Plan", "<p>One</p>")
	in := e.proposeEdit(t, fmt.Sprintf(`{"draft_id":%d,"html":"<p>Two</p>"}`, d.ID))
	d.HTML = strings.Replace(d.HTML, "One", "Mine", 1)
	_, err := e.s.SaveDraft(t.Context(), d)
	require.NoError(t, err)
	require.ErrorIs(t, e.s.ResolveApproval(t.Context(), in.Approvals[0].ID, true), ErrStaleDraft)
	assert.Contains(t, e.getDraft(t, d.ID).HTML, "Mine")
}

// An edit_draft takes no edited arguments: they could name another draft,
// outside the revision and outbox check its approval is bound to.
func TestEditDraftNoEditedArgs(t *testing.T) {
	e := newAssistEnv(t)
	a := e.newDraft(t, "A", "<p>One</p>")
	b := e.newDraft(t, "B", "<p>Two</p>")
	in := e.proposeEdit(t, fmt.Sprintf(`{"draft_id":%d,"html":"<p>New</p>"}`, a.ID))
	err := e.s.ResolveApprovalWithArgs(t.Context(), in.Approvals[0].ID, true, json.RawMessage(fmt.Sprintf(`{"draft_id":%d,"html":"<p>x</p>"}`, b.ID)))
	require.ErrorContains(t, err, "takes no edited arguments")
	assert.Equal(t, b.Revision, e.getDraft(t, b.ID).Revision, "the other draft is untouched")
	assert.Equal(t, "pending", e.approvalState(t, in.Approvals[0].ID), "still to decide")
	require.NoError(t, e.s.ResolveApproval(t.Context(), in.Approvals[0].ID, true))
	assert.Contains(t, e.getDraft(t, a.ID).HTML, "New")
}

func (e skillEnv) approvalState(t *testing.T, id int64) string {
	t.Helper()
	return queryStr(t, e.s, "SELECT state FROM approvals WHERE id = ?", id)
}

// edit_draft refuses, as a tool error the model reads, a draft queued to
// send, a change that changes nothing, an empty To and a bad address.
func TestEditDraftRefused(t *testing.T) {
	e := newAssistEnv(t)
	d := e.newDraft(t, "Plan", "<p>One</p>")
	for _, c := range []struct{ args, want string }{
		{fmt.Sprintf(`{"draft_id":%d,"subject":"Plan","html":"<p>One</p>"}`, d.ID), "nothing to change"},
		{fmt.Sprintf(`{"draft_id":%d,"to":[]}`, d.ID), "at least one recipient"},
		{fmt.Sprintf(`{"draft_id":%d,"cc":["not an address"]}`, d.ID), "invalid cc address"},
		{fmt.Sprintf(`{"draft_id":%d,"subject":"  "}`, d.ID), "subject cannot be empty"},
		{`{"draft_id":999,"subject":"x"}`, "not found"},
	} {
		e.srv.Script(testllm.Turn{Calls: []testllm.Call{{ID: "c1", Name: "edit_draft", Args: c.args}}}, testllm.Turn{Text: []string{"ok"}})
		evs := e.ask(t, e.askConv(t).ID, "edit")
		require.Equal(t, "done", evs[len(evs)-1].Kind, c.args)
		reqs := e.srv.Requests()
		assert.Contains(t, callOutput(t, reqs[len(reqs)-1], "c1"), c.want, c.args)
	}
	_, err := e.s.db.Execute(t.Context(), "INSERT INTO outbox(account_id, state, draft_id) VALUES (1, 'failed', ?)", d.ID)
	require.NoError(t, err)
	e.srv.Script(testllm.Turn{Calls: []testllm.Call{{ID: "c1", Name: "edit_draft", Args: fmt.Sprintf(`{"draft_id":%d,"subject":"New"}`, d.ID)}}},
		testllm.Turn{Text: []string{"ok"}})
	e.ask(t, e.askConv(t).ID, "edit")
	reqs := e.srv.Requests()
	assert.Contains(t, callOutput(t, reqs[len(reqs)-1], "c1"), "queued to send")
	assert.Zero(t, e.count(t, "SELECT COUNT(*) FROM approvals WHERE tool = 'edit_draft'"))
}

// list_drafts and get_draft show the model the drafts it can edit; the
// body is only the editable part, the quote left out.
func TestListAndGetDraft(t *testing.T) {
	e := newAssistEnv(t)
	d := e.replyDraft(t, "<p>Draft text</p>")
	_, _, err := e.s.addAttachment(t.Context(), d.ID, -1, "policy.pdf", "application/pdf", "", []byte("pdf-bytes"))
	require.NoError(t, err)
	e.srv.Script(testllm.Turn{Calls: []testllm.Call{{ID: "l", Name: "list_drafts"}, {ID: "g", Name: "get_draft", Args: fmt.Sprintf(`{"draft_id":%d}`, d.ID)}}},
		testllm.Turn{Text: []string{"ok"}})
	e.ask(t, e.askConv(t).ID, "what drafts do I have")
	reqs := e.srv.Requests()
	list := callOutput(t, reqs[len(reqs)-1], "l")
	assert.Contains(t, list, fmt.Sprintf(`"draft_id":%d`, d.ID))
	got := callOutput(t, reqs[len(reqs)-1], "g")
	assert.Contains(t, got, "policy.pdf")
	assert.Contains(t, got, "application/pdf")
	assert.Contains(t, got, fmt.Sprintf("draft:%d:attachment_type", d.ID), "an attachment's content_type is untrusted")
	assert.Contains(t, got, "Draft text")
	assert.Contains(t, got, fmt.Sprintf("draft:%d:to", d.ID), "a reply's recipients are the sender's headers: untrusted")
	_, quote, _ := mail.SplitDraft(d.HTML)
	require.NotEmpty(t, quote)
	assert.NotContains(t, got, "godwit=\\\"quote", "the quote is not shown")
}

// A recipient's display name, in no header the masker reads, goes out of
// list_drafts and get_draft masked when names are masked.
func TestDraftRecipientNamesMasked(t *testing.T) {
	e := newAssistEnv(t)
	ctx := t.Context()
	st, err := e.s.GetSettings(ctx)
	require.NoError(t, err)
	st.MaskCategories.Names.On = true
	_, err = e.s.SetSettings(ctx, st)
	require.NoError(t, err)
	d := e.newDraft(t, "Plan", "<p>One</p>")
	d.To = []string{"Robert Smith <bob@example.com>"}
	d.Cc = []string{"Margaret Hale <margaret@example.com>"}
	_, err = e.s.SaveDraft(ctx, d)
	require.NoError(t, err)
	e.srv.Script(testllm.Turn{Calls: []testllm.Call{{ID: "l", Name: "list_drafts"}, {ID: "g", Name: "get_draft", Args: fmt.Sprintf(`{"draft_id":%d}`, d.ID)}}},
		testllm.Turn{Text: []string{"ok"}})
	e.ask(t, e.askConv(t).ID, "my drafts")
	reqs := e.srv.Requests()
	body := string(reqs[len(reqs)-1].Body)
	assert.Contains(t, body, "{{NAME_")
	assert.NotContains(t, body, "Robert Smith")
	assert.NotContains(t, body, "Margaret Hale")
}

// A stored list_drafts/get_draft result teaches a fresh masker (as after a
// restart, the conversation sent again) its recipients' names.
func TestDraftRecipientNamesRelearned(t *testing.T) {
	out := untrustedList(4, "to", []string{"Robert Smith <bob@example.com>", "Margaret Hale <margaret@example.com>"})
	b, err := json.Marshal(map[string]any{"messages": []map[string]any{{"role": "tool", "content": string(mustJSON(t, map[string]any{"to": out}))}}})
	require.NoError(t, err)
	m := mask.New([]byte("k"))
	m.SetNames(true)
	got, err := m.Body(string(b))
	require.NoError(t, err)
	assert.NotContains(t, got, "Robert Smith")
	assert.NotContains(t, got, "Margaret Hale")
	assert.Contains(t, got, "{{NAME_")
}

// create_draft tells the model the id of the draft it made, for edit_draft.
func TestCreateDraftReturnsID(t *testing.T) {
	e := newAssistEnv(t)
	conv := e.askConv(t)
	e.srv.Script(testllm.Turn{Calls: []testllm.Call{{ID: "c", Name: "create_draft", Args: `{"to":["carol@y"],"subject":"Hi","html":"<p>Hello</p>"}`}}},
		testllm.Turn{Text: []string{"Drafted."}})
	evs := e.ask(t, conv.ID, "draft")
	in := evs[len(evs)-1]
	require.NoError(t, e.s.ResolveApproval(t.Context(), in.Approvals[0].ID, true))
	e.waitRunOf(t, in.RunID, "done")
	id, err := e.s.DraftForApproval(t.Context(), in.Approvals[0].ID)
	require.NoError(t, err)
	reqs := e.srv.Requests()
	assert.Contains(t, callOutput(t, reqs[len(reqs)-1], "c"), fmt.Sprintf(`"draft_id":%d`, id))
}
