package mailsync

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/godwit-email/godwit/backend"
)

// A body claiming UTF-8 but holding other bytes (GBK here) still parses to
// valid UTF-8, which SQLite requires of text (#151).
func TestToParsedInvalidUTF8(t *testing.T) {
	body := []byte("hi \xc4\xe3\xba\xc3 there")
	for _, sub := range []string{"plain", "html"} {
		p := toParsed(&backend.Content{
			Structure: &backend.Part{Ref: "1", ContentType: "text/" + sub, Params: map[string]string{"charset": "utf-8"}, Size: int64(len(body))},
			Text:      map[backend.PartRef][]byte{"1": body},
		})
		if !utf8.ValidString(p.Text) || !utf8.ValidString(p.HTML) {
			t.Fatalf("%s: invalid UTF-8 kept: text %q html %q", sub, p.Text, p.HTML)
		}
	}
}

// toParsed reads the envelope fields from the fetched headers, not ENVELOPE,
// which a server may send malformed and fail the whole FETCH.
func TestToParsedFromHeaders(t *testing.T) {
	raw := "Message-ID: <a@x>\r\nDate: Mon, 02 Jan 2006 15:04:05 +0000\r\n" +
		"Subject: =?gbk?B?xOO6ww==?=\r\nFrom: Ann <ann@x>\r\nTo: b@x, c@x\r\nCc: d@x\r\n\r\n"
	p := toParsed(&backend.Content{Size: 9, Header: []byte(raw)})
	if p.MessageID != "a@x" || p.Subject != "你好" || p.Date.Year() != 2006 || p.From != "Ann <ann@x>" ||
		len(p.To) != 2 || len(p.Cc) != 1 {
		t.Fatalf("got %+v", p)
	}
}

// A sender's HTML put in the text/plain part as well: the text is the HTML's
// text, not its tags.
func TestToParsedHTMLAsPlainText(t *testing.T) {
	markup := []byte("<p>Thanks for verifying.</p><p>See <a href=\"https://x.example/\">x</a>.</p>")
	p := toParsed(&backend.Content{
		Structure: &backend.Part{ContentType: "multipart/alternative", Children: []backend.Part{
			{Ref: "1", ContentType: "text/plain", Params: map[string]string{"charset": "utf-8"}, Size: int64(len(markup))},
			{Ref: "2", ContentType: "text/html", Params: map[string]string{"charset": "utf-8"}, Size: int64(len(markup))},
		}},
		Text: map[backend.PartRef][]byte{"1": markup, "2": markup},
	})
	if strings.Contains(p.Text, "<p>") || !strings.Contains(p.Text, "Thanks for verifying.") {
		t.Fatalf("text %q", p.Text)
	}
}

// A message arrived when its topmost Received header says, else when the
// backend does, else at its Date, which is kept as it is (#1161).
func TestToParsedArrival(t *testing.T) {
	date := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	received := time.Date(2026, 12, 18, 4, 24, 0, 0, time.UTC)
	backendDate := time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC)
	const dated, top = "Date: Tue, 15 Dec 2026 09:00:00 +0000\r\n",
		"Received: by 2002:a05:6a10 with SMTP id x;\r\n        Thu, 17 Dec 2026 20:24:00 -0800 (PST)\r\n"
	const earlier = "Received: from a by b; Tue, 15 Dec 2026 09:00:02 +0000\r\n"
	for _, c := range []struct {
		name, header  string
		backend       time.Time
		arrived, sent time.Time
	}{
		{"the topmost Received", top + earlier + dated, backendDate, received, date},
		{"no Received", dated, backendDate, backendDate, date},
		{"a Received with no date that parses", "Received: from a by b; soon\r\n" + earlier + dated, backendDate, backendDate, date},
		{"a Received with no date", "Received: from a by b\r\n" + dated, backendDate, backendDate, date},
		{"only Date", dated, time.Time{}, date, date},
		{"no Date", top, backendDate, received, backendDate},
		{"no Date, no backend date", top, time.Time{}, received, received},
	} {
		raw := []byte(c.header + "Subject: s\r\n\r\nbody")
		for kind, content := range map[string]*backend.Content{
			"header": {Header: raw, Date: c.backend, Structure: &backend.Part{Ref: "1", ContentType: "text/plain"}},
			"raw":    {Raw: raw, Date: c.backend},
		} {
			p := toParsed(content)
			if !p.ArrivedAt().Equal(c.arrived) || !p.Date.Equal(c.sent) {
				t.Errorf("%s, %s: arrived %v, sent %v, want %v, %v", c.name, kind, p.ArrivedAt(), p.Date, c.arrived, c.sent)
			}
		}
	}
}
