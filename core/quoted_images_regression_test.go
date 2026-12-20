package core

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func quotedFixture(t *testing.T, html string, parts map[string][]byte) (*sendEnv, int64) {
	t.Helper()
	// Fixture images start uncached on disk; allow slow CI NTFS runners time
	// to download them over loopback IMAP without weakening the production cap.
	prev := replyImageTimeout
	replyImageTimeout = 15 * time.Second
	t.Cleanup(func() { replyImageTimeout = prev })
	e := newSendEnv(t, false)
	var raw strings.Builder
	raw.WriteString("From: a@example.org\r\nTo: alice@example.com\r\nMessage-ID: <image-fixture@example.org>\r\nSubject: X\r\nMIME-Version: 1.0\r\nContent-Type: multipart/related; boundary=b\r\n\r\n--b\r\nContent-Type: text/html\r\n\r\n" + html + "\r\n")
	for id, data := range parts {
		fmt.Fprintf(&raw, "--b\r\nContent-Type: image/png\r\nContent-ID: <%s>\r\nContent-Disposition: inline; filename=x.png\r\nContent-Transfer-Encoding: base64\r\n\r\n%s\r\n", id, base64.StdEncoding.EncodeToString(data))
	}
	raw.WriteString("--b--\r\n")
	e.put(t, "INBOX", raw.String())
	e.sync(t)
	return e, e.idOf(t, "image-fixture@example.org")
}

func TestQuoteOversizedHTMLWithImageQuotesWithoutImages(t *testing.T) {
	e, id := quotedFixture(t, `<img src="cid:x">`, map[string][]byte{"x": logo(t, 1)})
	_, err := e.s.db.Execute(bg, "UPDATE messages SET body_html = ? WHERE id = ?", strings.Repeat("x", 2<<20)+`<img src="cid:x">`, id)
	require.NoError(t, err)
	d, err := e.s.NewDraft(bg, e.acc.ID, "reply", id)
	require.NoError(t, err)
	assert.Empty(t, d.Attachments)
	assert.Empty(t, mail.CIDs(d.HTML))
	assert.Contains(t, d.HTML, "xxxx", "the text is still quoted")
	assert.Zero(t, e.count(t, "SELECT count(*) FROM draft_attachments"))
	entries, err := os.ReadDir(filepath.Join(e.dir, "drafts"))
	if !os.IsNotExist(err) {
		require.NoError(t, err)
		assert.Empty(t, entries)
	}
}

func TestQuoteOversizedPixelsIsDropped(t *testing.T) {
	image := logo(t, 1)
	binary.BigEndian.PutUint32(image[16:20], 100000)
	binary.BigEndian.PutUint32(image[20:24], 100000)
	binary.BigEndian.PutUint32(image[29:33], crc32.ChecksumIEEE(image[12:29]))
	requireQuoteDropsBad(t, `<img src="cid:x">`, image)
}

func TestQuoteDuplicateReferencesAndSharedBytes(t *testing.T) {
	image := logo(t, 1)
	e, id := quotedFixture(t, `<img src="cid:a"><img src="cid:a"><img src="cid:b">`, map[string][]byte{"a": image, "b": image})
	d, err := e.s.NewDraft(bg, e.acc.ID, "reply", id)
	require.NoError(t, err)
	ids := mail.CIDs(d.HTML)
	require.Len(t, ids, 3)
	assert.Equal(t, ids[0], ids[1])
	assert.Equal(t, ids[0], ids[2])
	require.Len(t, d.Attachments, 1)
	require.NoError(t, e.s.Send(bg, d.ID))
	e.clock.Advance(UndoSendWindow)
	e.sync(t)
	sent := e.smtp.Messages()
	require.Len(t, sent, 1)
	p, err := mail.Parse(sent[0].Data)
	require.NoError(t, err)
	require.Len(t, p.Attachments, 1)
	assert.True(t, p.Attachments[0].Inline)
	assert.Equal(t, image, p.Attachments[0].Data)
}

func TestQuoteExpiredFetchTimeoutStillCopiesCachedImages(t *testing.T) {
	cached := logo(t, 1)
	uncached := logo(t, 2)
	e, id := quotedFixture(t, `<img src="cid:cached"><img src="cid:uncached">`, map[string][]byte{"cached": cached, "uncached": uncached})
	path := filepath.Join(t.TempDir(), "cached.png")
	require.NoError(t, os.WriteFile(path, cached, 0600))
	res, err := e.s.db.Execute(bg, "UPDATE attachments SET cache_path = ?, size = ? WHERE message_id = ? AND trim(content_id, '<>') = 'cached'", path, len(cached), id)
	require.NoError(t, err)
	assert.Equal(t, int64(1), res.Changes)

	prev := replyImageTimeout
	replyImageTimeout = 0
	t.Cleanup(func() { replyImageTimeout = prev })

	// Hold the account lock so any attempt to fetch the uncached part would block.
	unlock, err := e.s.lockAccount(bg, e.acc.ID)
	require.NoError(t, err)
	defer unlock()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	d, err := e.s.NewDraft(ctx, e.acc.ID, "reply", id)
	require.NoError(t, err)
	require.Len(t, d.Attachments, 1, "the already-cached image is still copied")
	assert.Equal(t, []string{d.Attachments[0].ContentID}, mail.CIDs(d.HTML))
	assert.NotContains(t, d.HTML, "cid:uncached")
	assert.Zero(t, e.count(t, "SELECT count(*) FROM attachments WHERE message_id = ? AND trim(content_id, '<>') = 'uncached' AND cache_path IS NOT NULL", id), "uncached image was skipped")
}

func TestQuoteExpiredFetchTimeoutOriginalBackedDoesNotBlockOnLock(t *testing.T) {
	extracted := logo(t, 1)
	unextracted := logo(t, 2)
	e, id := quotedFixture(t, `<p>hi</p><img src="cid:extracted"><img src="cid:unextracted">`, map[string][]byte{
		"extracted":   extracted,
		"unextracted": unextracted,
	})
	const hash = "original-hash"
	_, err := e.s.db.Execute(bg, "UPDATE messages SET content_hash = ? WHERE id = ?", hash, id)
	require.NoError(t, err)
	rows, err := e.s.db.Query(bg, "SELECT part FROM attachments WHERE message_id = ? AND trim(content_id, '<>') = 'extracted'", id)
	require.NoError(t, err)
	require.Len(t, rows.Values, 1)
	partPath := filepath.Join(e.s.archivePartsDir(e.acc.ID, hash), store.Str(rows.Values[0][0]))
	require.NoError(t, os.MkdirAll(filepath.Dir(partPath), 0o700))
	require.NoError(t, os.WriteFile(partPath, extracted, 0o600))
	rows, err = e.s.db.Query(bg, "SELECT part FROM attachments WHERE message_id = ? AND trim(content_id, '<>') = 'unextracted'", id)
	require.NoError(t, err)
	require.Len(t, rows.Values, 1)
	unextractedPath := filepath.Join(e.s.archivePartsDir(e.acc.ID, hash), store.Str(rows.Values[0][0]))

	prev := replyImageTimeout
	replyImageTimeout = 50 * time.Millisecond
	t.Cleanup(func() { replyImageTimeout = prev })

	// Hold the account lock so any blocking lockAccount call on the parent
	// context stalls until the 5s deadline expires.
	unlock, err := e.s.lockAccount(bg, e.acc.ID)
	require.NoError(t, err)
	defer unlock()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	start := time.Now()
	d, err := e.s.NewDraft(ctx, e.acc.ID, "reply", id)
	elapsed := time.Since(start)
	require.NoError(t, err)
	assert.Less(t, elapsed, 2*time.Second, "fallback must not wait on the account lock after replyImageTimeout")
	require.Len(t, d.Attachments, 1, "the already-extracted original part is still copied")
	assert.Equal(t, []string{d.Attachments[0].ContentID}, mail.CIDs(d.HTML))
	assert.NotContains(t, d.HTML, "cid:unextracted")
	assert.Contains(t, d.HTML, "hi")
	_, err = os.Stat(unextractedPath)
	assert.True(t, os.IsNotExist(err), "unextracted part must not be written while account lock is held")
}
