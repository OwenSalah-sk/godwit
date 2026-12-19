package core

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"

	"github.com/godwit-email/godwit/core/mail"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A new draft takes the account's format, else the settings', else HTML;
// unknown formats are refused everywhere.
func TestDraftFormatDefaults(t *testing.T) {
	e := newSendEnv(t, false)
	format := func() string {
		t.Helper()
		d, err := e.s.NewDraft(bg, e.acc.ID, "new", 0)
		require.NoError(t, err)
		saved, err := e.s.SaveDraft(bg, Draft{AccountID: e.acc.ID, Mode: "new", HTML: "<p>x</p>"})
		require.NoError(t, err)
		assert.Equal(t, d.Format, saved.Format, "SaveDraft of a new draft without a format takes the same default")
		return d.Format
	}
	st, err := e.s.GetSettings(bg)
	require.NoError(t, err)
	assert.Equal(t, "", st.ComposeFormat)
	assert.Equal(t, FormatHTML, format())

	st.ComposeFormat = FormatPlain
	st, err = e.s.SetSettings(bg, st)
	require.NoError(t, err)
	assert.Equal(t, FormatPlain, format())

	html := FormatHTML
	acc, err := e.s.UpdateAccount(bg, e.acc.ID, AccountPatch{ComposeFormat: &html})
	require.NoError(t, err)
	assert.Equal(t, FormatHTML, acc.ComposeFormat)
	assert.Equal(t, FormatHTML, format(), "the account's own default comes first")

	rtf := "rtf"
	_, err = e.s.UpdateAccount(bg, e.acc.ID, AccountPatch{ComposeFormat: &rtf})
	require.Error(t, err)
	st.ComposeFormat = rtf
	_, err = e.s.SetSettings(bg, st)
	require.Error(t, err)
	_, err = e.s.SaveDraft(bg, Draft{AccountID: e.acc.ID, Mode: "new", Format: rtf})
	require.Error(t, err)
}

// A plain draft keeps its editable part as text whoever writes it; saving it
// without a format keeps it plain, and as HTML keeps its paragraphs.
func TestPlainDraftSave(t *testing.T) {
	e := newSendEnv(t, false)
	plain := FormatPlain
	_, err := e.s.UpdateAccount(bg, e.acc.ID, AccountPatch{ComposeFormat: &plain})
	require.NoError(t, err)
	d, err := e.s.NewDraft(bg, e.acc.ID, "new", 0)
	require.NoError(t, err)
	require.Equal(t, FormatPlain, d.Format)
	_, _, sig := mail.SplitDraft(d.HTML)
	assert.Contains(t, sig, "Alice Liddell", "the signature block stays, sent as text")

	d.HTML = mail.JoinDraft(`<p><b>Hi</b> <a href="https://e.com">there</a></p><ul><li>one</li></ul>`, "", sig)
	d, err = e.s.SaveDraft(bg, Draft{ID: d.ID, To: []string{"bob@example.com"}, HTML: d.HTML})
	require.NoError(t, err)
	assert.Equal(t, FormatPlain, d.Format, "an update without a format keeps it")
	ed, _, _ := mail.SplitDraft(d.HTML)
	assert.Equal(t, mail.PlainHTML("Hi there (https://e.com)\n\n- one"), ed)

	d.Format = FormatHTML
	d, err = e.s.SaveDraft(bg, d)
	require.NoError(t, err)
	assert.Equal(t, FormatHTML, d.Format)
	ed, _, _ = mail.SplitDraft(d.HTML)
	assert.Equal(t, mail.PlainHTML("Hi there (https://e.com)\n\n- one"), ed, "the text's paragraphs, now HTML")
}

// With ReplyInKind, a reply takes the format of the mail it answers; a plain
// reply quotes the mail's own text. A forward keeps the default.
func TestReplyInKind(t *testing.T) {
	e := newSendEnv(t, false)
	e.put(t, "INBOX", eml("t@x", "Bob <bob@example.com>", "alice@example.com", "plan", day, "the  plan\r\n\r\n> older"))
	e.put(t, "INBOX", htmlOnly)
	e.sync(t)
	reply := func(mode, id string) Draft {
		t.Helper()
		d, err := e.s.NewDraft(bg, e.acc.ID, mode, e.idOf(t, id))
		require.NoError(t, err)
		return d
	}
	assert.Equal(t, FormatHTML, reply("reply", "t@x").Format, "off by default")

	st, err := e.s.GetSettings(bg)
	require.NoError(t, err)
	st.ReplyInKind = true
	_, err = e.s.SetSettings(bg, st)
	require.NoError(t, err)
	d := reply("reply", "t@x")
	assert.Equal(t, FormatPlain, d.Format)
	_, quote, _ := mail.SplitDraft(d.HTML)
	assert.Equal(t, "> the  plan\n>\n>> older", strings.SplitN(mail.PlainText(quote), "\n", 2)[1])
	assert.Equal(t, FormatHTML, reply("reply_all", "h@x").Format)
	assert.Equal(t, FormatHTML, reply("forward", "t@x").Format)
}

// A plain draft goes out as one text/plain, format=flowed part: new text,
// signature after "-- ", then the quote as "> " lines.
func TestSendPlainDraft(t *testing.T) {
	e := newSendEnv(t, false)
	st, err := e.s.GetSettings(bg)
	require.NoError(t, err)
	st.ComposeFormat, st.SignatureDelimiter = FormatPlain, true
	_, err = e.s.SetSettings(bg, st)
	require.NoError(t, err)
	e.put(t, "INBOX", eml("o@x", "Bob <bob@example.com>", "alice@example.com", "plan", day, "Can you send it?"))
	e.sync(t)
	d, err := e.s.NewDraft(bg, e.acc.ID, "reply", e.idOf(t, "o@x"))
	require.NoError(t, err)
	_, quote, sig := mail.SplitDraft(d.HTML)
	d.HTML = mail.JoinDraft(mail.PlainHTML("Thanks, will do.\n"+strings.Repeat("More words here. ", 8)), quote, sig)
	d, err = e.s.SaveDraft(bg, d)
	require.NoError(t, err)
	require.NoError(t, e.s.Send(bg, d.ID))
	e.clock.Advance(UndoSendWindow)
	e.sync(t)
	got := e.smtp.Messages()
	require.Len(t, got, 1)
	raw := string(got[0].Data)
	assert.Contains(t, raw, "Content-Type: text/plain; charset=utf-8; format=flowed")
	assert.NotContains(t, raw, "text/html")
	p, err := mail.Parse(got[0].Data)
	require.NoError(t, err)
	assert.Empty(t, p.HTML)
	text := strings.ReplaceAll(p.Text, "\r\n", "\n")
	assert.Contains(t, text, "Thanks, will do.\nMore words here. ")
	assert.Contains(t, text, "\n-- \nAlice Liddell\nGodwit\n\n")
	assert.Regexp(t, `(?m)^> Can you send it\?$`, text)
	assert.Equal(t, "o@x", p.InReplyTo)
}

// A plain body shows no image: switching a draft to plain turns the images
// in its body into its files, an image added to a plain draft is a file, and
// both are sent as attachments of the text/plain message.
func TestPlainDraftImagesBecomeFiles(t *testing.T) {
	e := newSendEnv(t, false)
	d, err := e.s.NewDraft(bg, e.acc.ID, "new", 0)
	require.NoError(t, err)
	shown, err := e.s.AddAttachment(bg, d.ID, imageFile(t, "shot.png", logo(t, 3)), true)
	require.NoError(t, err)
	require.NotEmpty(t, shown.ContentID)
	d, err = e.s.GetDraft(bg, d.ID)
	require.NoError(t, err)
	d.To = []string{"bob@example.com"}
	d.HTML = `<p>See:</p><img src="cid:` + shown.ContentID + `">` + d.HTML
	d, err = e.s.SaveDraft(bg, d)
	require.NoError(t, err)
	require.Equal(t, []string{shown.ContentID}, mail.CIDs(d.HTML))

	d.Format = FormatPlain
	d, err = e.s.SaveDraft(bg, d)
	require.NoError(t, err)
	assert.Empty(t, mail.CIDs(d.HTML))
	require.Len(t, d.Attachments, 1)
	assert.Empty(t, d.Attachments[0].ContentID, "now a file of the draft")

	added, err := e.s.AddAttachment(bg, d.ID, imageFile(t, "logo.png", logo(t, 4)), true)
	require.NoError(t, err)
	assert.Empty(t, added.ContentID, "a plain draft takes an image as a file")

	require.NoError(t, e.s.Send(bg, d.ID))
	e.clock.Advance(UndoSendWindow)
	e.sync(t)
	got := e.smtp.Messages()
	require.Len(t, got, 1)
	raw := string(got[0].Data)
	assert.NotContains(t, raw, "multipart/related")
	assert.NotContains(t, raw, "text/html")
	p, err := mail.Parse(got[0].Data)
	require.NoError(t, err)
	var names []string
	for _, at := range p.Attachments {
		assert.False(t, at.Inline)
		names = append(names, at.Filename)
	}
	assert.ElementsMatch(t, []string{"shot.png", "logo.png"}, names)
}

// A plain draft never sends signature images, so their size does not count
// toward attachLimit during enqueue.
func TestPlainDraftSignatureImageExcludedFromLimit(t *testing.T) {
	e := newSendEnv(t, false)
	pic := image.NewNRGBA(image.Rect(0, 0, 64, 64))
	for y := range 64 {
		for x := range 64 {
			pic.SetNRGBA(x, y, color.NRGBA{R: uint8(x * 4), G: uint8(y * 4), B: uint8((x ^ y) * 4), A: 255})
		}
	}
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, pic))
	img := buf.Bytes()
	_, err := setSignature(t, e.s, e.acc.ID, `<img src="`+dataURL("image/png", img)+`">`)
	require.NoError(t, err)
	plain := FormatPlain
	_, err = e.s.UpdateAccount(bg, e.acc.ID, AccountPatch{ComposeFormat: &plain})
	require.NoError(t, err)
	d, err := e.s.NewDraft(bg, e.acc.ID, "new", 0)
	require.NoError(t, err)
	d.To = []string{"bob@example.com"}
	d.HTML = mail.PlainHTML("hello") + d.HTML
	d, err = e.s.SaveDraft(bg, d)
	require.NoError(t, err)
	cids := mail.CIDs(d.HTML)
	require.NotEmpty(t, cids)

	// Measure the raw limit above the plain message size but below HTML + stored image.
	imgs, err := e.s.signatureImages(bg, cids, false)
	require.NoError(t, err)
	var imgSize int64
	for _, a := range imgs {
		imgSize += int64(a.Size)
	}
	raw, _, err := mail.Build(mail.Outgoing{From: d.From, To: d.To, HTML: d.HTML, Plain: true}, e.clock.Now())
	require.NoError(t, err)
	require.Less(t, int64(len(raw)), int64(len(d.HTML))+imgSize)

	old := attachLimit
	attachLimit = int64(len(raw)) + 64
	t.Cleanup(func() { attachLimit = old })
	// Sanity: if it were counted toward total, len(d.HTML)+imgSize would exceed attachLimit.
	require.Greater(t, int64(len(d.HTML))+imgSize, attachLimit)
	require.NoError(t, e.s.Send(bg, d.ID))
}

// A stale SaveDraft must not clear draft_attachments.cid.
func TestPlainDraftStaleSaveLeavesAttachments(t *testing.T) {
	e := newSendEnv(t, false)
	d, err := e.s.NewDraft(bg, e.acc.ID, "new", 0)
	require.NoError(t, err)
	shown, err := e.s.AddAttachment(bg, d.ID, imageFile(t, "shot.png", logo(t, 3)), true)
	require.NoError(t, err)
	require.NotEmpty(t, shown.ContentID)
	d, err = e.s.GetDraft(bg, d.ID)
	require.NoError(t, err)
	d.To = []string{"bob@example.com"}
	d.HTML = `<p>See:</p><img src="cid:` + shown.ContentID + `">` + d.HTML
	d, err = e.s.SaveDraft(bg, d)
	require.NoError(t, err)

	// Force the draft row to plain while an inline attachment cid is still set.
	_, err = e.s.db.Execute(bg, "UPDATE drafts SET format = ? WHERE id = ?", FormatPlain, d.ID)
	require.NoError(t, err)

	stale := d
	stale.Revision = d.Revision + 99
	stale.Format = FormatPlain
	_, err = e.s.SaveDraft(bg, stale)
	require.ErrorIs(t, err, ErrStaleDraft)
	got, err := e.s.GetDraft(bg, d.ID)
	require.NoError(t, err)
	require.Len(t, got.Attachments, 1)
	assert.Equal(t, shown.ContentID, got.Attachments[0].ContentID, "stale save must not touch attachments")

	fresh := got
	fresh.Format = FormatPlain
	fresh, err = e.s.SaveDraft(bg, fresh)
	require.NoError(t, err)
	require.Len(t, fresh.Attachments, 1)
	assert.Empty(t, fresh.Attachments[0].ContentID, "matching revision clears cid")
}
