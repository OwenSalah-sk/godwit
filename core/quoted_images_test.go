package core

import (
	"context"
	"github.com/godwit-email/godwit/core/mail"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

// requireQuoteDropsBad replies to a mail quoting a bad image x next to a good
// one: the reply is built with the good image only, and x is gone from the quote.
func requireQuoteDropsBad(t *testing.T, html string, bad []byte) {
	t.Helper()
	parts := map[string][]byte{"ok": logo(t, 9)}
	if bad != nil {
		parts["x"] = bad
	}
	e, id := quotedFixture(t, html+`<img src="cid:ok">`, parts)
	d, err := e.s.NewDraft(bg, e.acc.ID, "reply", id)
	require.NoError(t, err)
	require.Len(t, d.Attachments, 1, "only the good image is copied")
	assert.Equal(t, []string{d.Attachments[0].ContentID}, mail.CIDs(d.HTML))
	assert.NotContains(t, d.HTML, "cid:x")
	assert.Equal(t, 1, e.count(t, "SELECT count(*) FROM drafts"))
}

func TestReplyDuringSyncDoesNotWaitForInlineImage(t *testing.T) {
	prev := replyImageTimeout
	e, id := quotedFixture(t, `<p>question</p><img src="cid:x">`, map[string][]byte{"x": logo(t, 1)})
	replyImageTimeout = prev // keep the production 1.5s cap for this test
	unlock, err := e.s.lockAccount(bg, e.acc.ID)
	require.NoError(t, err)
	defer unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	d, err := e.s.NewDraft(ctx, e.acc.ID, "reply", id)
	require.NoError(t, err)
	require.Contains(t, d.HTML, "question")
	require.NotContains(t, d.HTML, "cid:x")
	require.Empty(t, d.Attachments)
}

func TestQuotedImagesMissingIsDropped(t *testing.T) {
	requireQuoteDropsBad(t, `<img src="cid:x">`, nil)
}

func TestQuotedImagesStorageFailureRollsBack(t *testing.T) {
	e, id := quotedFixture(t, `<img src="cid:x">`, map[string][]byte{"x": logo(t, 1)})
	_, err := e.s.db.Execute(bg, "CREATE TRIGGER fail_quote BEFORE INSERT ON draft_attachments BEGIN SELECT RAISE(ABORT, 'disk full'); END")
	require.NoError(t, err)
	_, err = e.s.NewDraft(bg, e.acc.ID, "reply", id)
	require.ErrorContains(t, err, "disk full")
	assert.Zero(t, e.count(t, "SELECT count(*) FROM drafts"))
	assert.Zero(t, e.count(t, "SELECT count(*) FROM draft_attachments"))
}

func TestQuotedImagesIgnoreHiddenReferences(t *testing.T) {
	e := newSendEnv(t, false)
	raw := "From: a@example.org\r\nTo: alice@example.com\r\nMessage-ID: <hidden-quote@example.org>\r\nSubject: X\r\nContent-Type: text/html\r\n\r\n<div style=\"display:none\"><img src=\"cid:missing\"></div><p>visible</p>"
	e.put(t, "INBOX", raw)
	e.sync(t)
	d, err := e.s.NewDraft(bg, e.acc.ID, "reply", e.idOf(t, "hidden-quote@example.org"))
	require.NoError(t, err)
	assert.Empty(t, d.Attachments)
	assert.Contains(t, d.HTML, "visible")
}

// Images only the read-only quote shows do not keep an untouched reply; one in the body does.
func TestQuotedImagesDoNotKeepUntouchedReply(t *testing.T) {
	e, id := quotedFixture(t, `<img src="cid:x">`, map[string][]byte{"x": logo(t, 1)})
	d, err := e.s.NewDraft(bg, e.acc.ID, "reply", id)
	require.NoError(t, err)
	require.Len(t, d.Attachments, 1)
	deleted, err := e.s.DeleteDraftIfEmpty(bg, d.ID, d.Revision)
	require.NoError(t, err)
	assert.True(t, deleted)

	d, err = e.s.NewDraft(bg, e.acc.ID, "reply", id)
	require.NoError(t, err)
	_, q, sig := mail.SplitDraft(d.HTML)
	d.HTML = mail.JoinDraft(`<p><img src="cid:`+d.Attachments[0].ContentID+`"></p>`, q, sig)
	d, err = e.s.SaveDraft(bg, d)
	require.NoError(t, err)
	deleted, err = e.s.DeleteDraftIfEmpty(bg, d.ID, d.Revision)
	require.NoError(t, err)
	assert.False(t, deleted, "an image the user put in the body is theirs")
}
