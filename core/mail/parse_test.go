package mail_test

import (
	"encoding/base64"
	"fmt"
	netmail "net/mail"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/core/mail"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func mustParse(t *testing.T, name string) *mail.Parsed {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	require.NoError(t, err)
	p, err := mail.Parse(raw)
	require.NoError(t, err)
	return p
}

func TestParseCharsets(t *testing.T) {
	assert.Equal(t, "报销单已通过", mustParse(t, "gbk.eml").Subject)
	assert.Contains(t, mustParse(t, "gbk.eml").Text, "请查收发票")
	assert.Equal(t, "報銷單已通過", mustParse(t, "big5.eml").Subject)
	assert.Contains(t, mustParse(t, "big5.eml").Text, "請查收發票")
	assert.Equal(t, "経費精算が承認されました", mustParse(t, "iso2022jp.eml").Subject)
	assert.Contains(t, mustParse(t, "iso2022jp.eml").Text, "請求書をご確認ください")
}

func TestParseAlternative(t *testing.T) {
	p := mustParse(t, "alternative.eml")
	assert.Equal(t, "Hello", p.Subject)
	assert.Contains(t, p.Text, "plain body")
	assert.Contains(t, p.HTML, "<b>body</b>")
	assert.Equal(t, "alt@example.com", p.MessageID)
	assert.Equal(t, time.Date(2026, 10, 8, 10, 0, 0, 0, time.UTC), p.Date.UTC())
	assert.Empty(t, p.Attachments)
}

// A Message-ID that is not a valid msg-id is kept as written, less its
// angle brackets, not dropped.
func TestParseMalformedMessageID(t *testing.T) {
	for field, want := range map[string]string{
		"<alt@example.com>":              "alt@example.com",
		"<4f2a1c$9e3d=7b1c@example.net>": "4f2a1c$9e3d=7b1c@example.net",
		"000000369":                      "000000369",
		" <000000369> ":                  "000000369",
		"<a b@example.com>":              "ab@example.com",
		"<a\rb@example.com>":             "ab@example.com", // a bare CR would fail a reply's header
		"(note) <a b>":                   "ab",
		"<>":                             "",
		"not an id":                      "",
	} {
		p, err := mail.Parse([]byte("Message-ID: " + field + "\r\nSubject: x\r\n\r\nbody\r\n"))
		require.NoError(t, err)
		assert.Equal(t, want, p.MessageID, "Message-ID: %s", field)
	}
}

// In-Reply-To and References keep a malformed identifier too, and the valid
// ones after it, so a reply to such a message threads with it.
func TestParseMalformedReferences(t *testing.T) {
	p, err := mail.Parse([]byte("In-Reply-To: 000000369\r\nReferences: <x@y> <000000369> <z@w>\r\n\r\nbody\r\n"))
	require.NoError(t, err)
	assert.Equal(t, "000000369", p.InReplyTo)
	assert.Equal(t, []string{"x@y", "000000369", "z@w"}, p.References)

	p, err = mail.Parse([]byte("In-Reply-To: Your message of Monday\r\n\r\nbody\r\n"))
	require.NoError(t, err)
	assert.Empty(t, p.InReplyTo, "a phrase is not an identifier")

	raw, _, err := mail.Build(mail.Outgoing{From: "me@x.com", To: []string{"a@y.com"},
		InReplyTo: "000000369", References: []string{"x@y", "000000369"}}, time.Now())
	require.NoError(t, err)
	p, err = mail.Parse(raw)
	require.NoError(t, err)
	assert.Equal(t, "000000369", p.InReplyTo)
	assert.Equal(t, []string{"x@y", "000000369"}, p.References)
}

func TestParseAttachment(t *testing.T) {
	p := mustParse(t, "attachment.eml")
	require.Len(t, p.Attachments, 1)
	a := p.Attachments[0]
	assert.False(t, a.Inline)
	assert.Equal(t, "invoice.pdf", a.Filename)
	assert.Equal(t, "2", a.Part)
	assert.Equal(t, "base64", a.Encoding)
	assert.Equal(t, "application/pdf", a.ContentType)
	assert.True(t, strings.HasPrefix(string(a.Data), "%PDF-1.4"))
	assert.Equal(t, len(a.Data), a.Size)

	enc := base64.StdEncoding.EncodeToString(a.Data)
	got, err := mail.DecodePart([]byte(enc), "base64", "")
	require.NoError(t, err)
	assert.Equal(t, a.Data, got)
}

func TestParseLimits(t *testing.T) {
	big := strings.Repeat("a", 3<<20)
	p, err := mail.Parse([]byte("Subject: x\r\nContent-Type: text/plain\r\n\r\n" + big))
	require.NoError(t, err)
	assert.LessOrEqual(t, len(p.Text), mail.MaxBodyBytes)
	assert.True(t, p.Truncated)

	var sb strings.Builder
	for i := 0; i < 30; i++ {
		fmt.Fprintf(&sb, "Content-Type: multipart/mixed; boundary=\"b%d\"\r\n\r\n--b%d\r\n", i, i)
	}
	sb.WriteString("Content-Type: text/plain\r\n\r\ndeep\r\n")
	_, err = mail.Parse([]byte("Subject: x\r\n" + sb.String()))
	assert.NoError(t, err)
}

func TestParseStructure(t *testing.T) {
	bs := &backend.Part{ContentType: "multipart/mixed", Children: []backend.Part{
		{ContentType: "multipart/alternative", Children: []backend.Part{
			{Ref: "1.1", ContentType: "text/plain", Encoding: "quoted-printable", Params: map[string]string{"charset": "gbk"}},
			{Ref: "1.2", ContentType: "text/html", Encoding: "base64"},
		}},
		{Ref: "2", ContentType: "application/pdf", Encoding: "base64", Size: 10,
			Disposition: "attachment", DispositionParams: map[string]string{"filename": "a.pdf"}},
	}}
	text, atts := mail.ParseStructure(bs)
	require.Len(t, text, 2)
	assert.Equal(t, "1.1", text[0].Part)
	assert.Equal(t, "gbk", text[0].Charset)
	assert.Equal(t, "1.2", text[1].Part)
	require.Len(t, atts, 1)
	assert.Equal(t, "2", atts[0].Part)
	assert.Equal(t, "a.pdf", atts[0].Filename)

	// a raw CP1252 byte from the server becomes U+FFFD, or SQLite rejects the row (#467)
	_, atts = mail.ParseStructure(&backend.Part{Ref: "1", ContentType: "image/jpeg", ContentID: "<1\x92021@example.net>",
		Params: map[string]string{"name": "logo\x92.jpg"}})
	require.Len(t, atts, 1)
	assert.Equal(t, "1\uFFFD021@example.net", atts[0].ContentID)
	assert.Equal(t, "logo\uFFFD.jpg", atts[0].Filename)

	// depth cap: no panic, keeps what was parsed
	deep := &backend.Part{Ref: "1", ContentType: "text/plain"}
	for i := 0; i < 30; i++ {
		deep = &backend.Part{ContentType: "multipart/mixed", Children: []backend.Part{*deep}}
	}
	text, _ = mail.ParseStructure(deep)
	assert.Empty(t, text)
}

func TestSnippet(t *testing.T) {
	assert.Equal(t, "a b c", mail.Snippet("  a \n\n b\t c "))
	// a preheader's padding is gone; an emoji's joiner stays
	assert.Equal(t, "您在 TikTok 上關注了他們。 more", mail.Snippet("您在 TikTok 上關注了他們。"+strings.Repeat("\u034f\u00a0\u200c ", 80)+"more"))
	assert.Equal(t, "\U0001F468\u200d\U0001F469", mail.Snippet("\u200b\U0001F468\u200d\U0001F469\ufeff"))
	// a control inside a word is no word break: a soft hyphen goes, a Persian non-joiner stays
	assert.Equal(t, "incredible", mail.Snippet("in\u00adcredible"))
	assert.Equal(t, "می\u200cخواهم", mail.Snippet("می\u200cخواهم"))
	assert.Len(t, []rune(mail.Snippet(strings.Repeat("好", 300))), 200)
	// HTML sent as the plain text (and a stored snippet of it, cut mid-markup): its text
	assert.Equal(t, "wang.baran, 感谢您进行Bitfinex身份认证。 提醒您，开通所需三十分钟。", mail.Snippet("<p>wang.baran, 感谢您进行Bitfinex身份认证。 </p><p>提醒您，开通所需三十分钟。 </p><a href=“https://cs."))
	assert.Equal(t, "if a < b then </p> stays", mail.Snippet("if a < b then </p> stays"), "text that only mentions a tag is not markup")
}

func TestParseTruncationRuneBoundary(t *testing.T) {
	hdr := "Subject: x\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n"
	// "好" is 3 bytes; 2<<20 is not a multiple of 3, so the limit falls mid-rune.
	for _, pad := range []int{0, 1, 2} {
		body := strings.Repeat("a", pad) + strings.Repeat("好", (3<<20)/3)
		p, err := mail.Parse([]byte(hdr + body))
		require.NoError(t, err)
		assert.True(t, utf8.ValidString(p.Text), "pad %d", pad)
		assert.True(t, p.Truncated)
		assert.LessOrEqual(t, len(p.Text), mail.MaxBodyBytes)
		assert.Greater(t, len(p.Text), mail.MaxBodyBytes-3)
		assert.True(t, strings.HasPrefix(body, p.Text))
	}
	// exactly at the limit: kept whole, not truncated
	body := strings.Repeat("a", mail.MaxBodyBytes-3) + "好"
	p, err := mail.Parse([]byte(hdr + body))
	require.NoError(t, err)
	assert.Equal(t, body, p.Text)
	assert.False(t, p.Truncated)
}

func TestParseDamagedBase64(t *testing.T) {
	p, err := mail.Parse([]byte("Subject: x\r\nContent-Type: multipart/mixed; boundary=b\r\n\r\n--b\r\nContent-Type: text/plain\r\n\r\nhello\r\n--b\r\nContent-Type: application/pdf; name=a.pdf\r\nContent-Transfer-Encoding: base64\r\n\r\nQUJD!!!!not-base64\r\n--b--\r\n"))
	require.NoError(t, err)
	assert.True(t, p.Damaged)
	assert.NotEmpty(t, p.Warnings)
	assert.Contains(t, p.Text, "hello")
	require.Len(t, p.Attachments, 1)
	assert.Equal(t, "a.pdf", p.Attachments[0].Filename)
}

func TestParseInvalidUTF8Headers(t *testing.T) {
	// unencoded GBK (#468), and a utf-8 encoded word with bad bytes
	p, err := mail.Parse([]byte("Subject: \xb1\xa8\xcf\xfa\r\nFrom: \"\xd5\xc5\xc8\xfd\" <a@example.com>\r\nTo: =?utf-8?B?/w==?= <b@example.com>\r\nMessage-ID: <\xff@example.com>\r\n\r\nbody\r\n"))
	require.NoError(t, err)
	for _, s := range append([]string{p.Subject, p.From, p.MessageID}, p.To...) {
		assert.True(t, utf8.ValidString(s), "%q", s)
	}
	assert.Contains(t, p.Subject, "\uFFFD")
	assert.Contains(t, p.From, "a@example.com")
	require.Len(t, p.To, 1)
	assert.Contains(t, p.To[0], "b@example.com")

	// the body keeps its declared charset
	p, err = mail.Parse([]byte("Subject: \xb1\xa8\r\nContent-Type: text/plain; charset=gbk\r\n\r\n\xb1\xa8\xcf\xfa\r\n"))
	require.NoError(t, err)
	assert.Contains(t, p.Text, "报销")
}

func TestParseSplitAndQuotedEncodedWords(t *testing.T) {
	// #882: a GBK character cut across two encoded words, in B and in Q, and
	// encoded words inside a quoted display name (Foxmail and others send it)
	p, err := mail.Parse([]byte("Subject: =?gb2312?B?sQ==?=\r\n =?GB2312?Q?=A8=CF=FA=B5=A5?=\r\n" +
		"From: =?GBK?B?1cXI?= =?gbk?B?/bfh?= <a@example.cn>\r\n" +
		"To: \"=?GBK?B?1cXI/Q==?=\" <b@example.cn>, \"=?UTF-8?B?5p2O5Zub?=\" <c@example.cn>\r\n" +
		"Cc: =?UTF-8?B?5p2O?= =?GBK?B?1cXI/Q==?= <d@example.cn>\r\n\r\nbody\r\n"))
	require.NoError(t, err)
	assert.Equal(t, "报销单", p.Subject)
	assert.Equal(t, "张三丰 <a@example.cn>", p.From)
	assert.Equal(t, []string{"张三 <b@example.cn>", "李四 <c@example.cn>"}, p.To)
	assert.Equal(t, []string{"李张三 <d@example.cn>"}, p.Cc, "words in different charsets are decoded one by one")

	// words that are not adjacent keep the text between them
	p, err = mail.Parse([]byte("Subject: =?GBK?B?1cXI/Q==?= x =?GBK?B?1cXI/Q==?=\r\n\r\nbody\r\n"))
	require.NoError(t, err)
	assert.Equal(t, "张三 x 张三", p.Subject)
}

func TestParseBrokenBoundary(t *testing.T) {
	// no closing boundary: the first part is recovered and the damage is reported
	p, err := mail.Parse([]byte("Subject: x\r\nContent-Type: multipart/mixed; boundary=b\r\n\r\n--b\r\nContent-Type: text/plain\r\n\r\nhello\r\n"))
	require.NoError(t, err)
	assert.True(t, p.Damaged)
	assert.Contains(t, p.Text, "hello")

	// clean messages are not flagged
	assert.False(t, mustParse(t, "alternative.eml").Damaged)
	assert.False(t, mustParse(t, "attachment.eml").Damaged)
}

func TestParseUnknownEncodingTopLevel(t *testing.T) {
	p, err := mail.Parse([]byte("Subject: x\r\nContent-Type: text/plain\r\nContent-Transfer-Encoding: x-weird\r\n\r\nraw body\r\n"))
	require.NoError(t, err)
	assert.True(t, p.Damaged)
	assert.NotEmpty(t, p.Warnings)
	assert.Equal(t, "x", p.Subject)
	assert.Contains(t, p.Text, "raw body")
}

func TestParseUnknownEncodingPartKeepsSiblings(t *testing.T) {
	p, err := mail.Parse([]byte("Subject: x\r\nContent-Type: multipart/mixed; boundary=b\r\n\r\n--b\r\nContent-Type: application/pdf; name=a.pdf\r\nContent-Transfer-Encoding: x-weird\r\n\r\nzzz\r\n--b\r\nContent-Type: text/plain\r\n\r\nsibling\r\n--b--\r\n"))
	require.NoError(t, err)
	assert.True(t, p.Damaged)
	assert.Contains(t, p.Text, "sibling")
	require.Len(t, p.Attachments, 1)
	assert.Equal(t, "1", p.Attachments[0].Part)
	assert.Equal(t, "x-weird", p.Attachments[0].Encoding)
}

func TestFormatAddressRoundTrips(t *testing.T) {
	for _, name := range []string{"", "Bob", "Doe, Jane", `Jane "JD" Doe`, `back\slash`, "张三", "Dr. Who", "(x) <y> @z; [q]:", " padded "} {
		s := mail.FormatAddress(name, "jane@example.com")
		a, err := netmail.ParseAddress(s)
		require.NoError(t, err, "%q -> %s", name, s)
		assert.Equal(t, strings.TrimSpace(name), strings.TrimSpace(a.Name), s)
		assert.Equal(t, "jane@example.com", a.Address, s)
	}
	assert.Equal(t, "Bob <b@x>", mail.FormatAddress("Bob", "b@x"), "plain names stay unquoted")
	assert.Equal(t, "张三 <z@x>", mail.FormatAddress("张三", "z@x"), "UTF-8 stays readable")
}

func TestParseQuotesDisplayNames(t *testing.T) {
	p, err := mail.Parse([]byte("From: \"Doe, Jane\" <jane@example.com>\r\nTo: \"a \\\"b\\\" \\\\ c\" <a@x>, plain@x\r\nReply-To: \"Ops, Team\" <ops@x>\r\n\r\nhi"))
	require.NoError(t, err)
	for _, s := range append([]string{p.From, p.ReplyTo}, p.To...) {
		_, err := netmail.ParseAddress(s)
		assert.NoError(t, err, s)
	}
	assert.Equal(t, `"Doe, Jane" <jane@example.com>`, p.From)
	assert.Equal(t, "plain@x", p.To[1])
}

func TestFormatAddressQuotesLocalPart(t *testing.T) {
	for _, addr := range []string{"a b@example.com", `we"ird@example.com`, "x..y@example.com", ".a@example.com", "plain.dot+tag@example.com"} {
		for _, name := range []string{"", "Name"} {
			s := mail.FormatAddress(name, addr)
			a, err := netmail.ParseAddress(s)
			require.NoError(t, err, s)
			assert.Equal(t, addr, a.Address, s)
		}
	}
	assert.Equal(t, `"a b"@example.com`, mail.FormatAddress("", "a b@example.com"))
	assert.Equal(t, "plain.dot+tag@example.com", mail.FormatAddress("", "plain.dot+tag@example.com"))
}

// A part whose bytes are not what its charset says still comes out as valid
// UTF-8: decoded by an HTML <meta charset> when MIME names none, otherwise
// never guessed into another script (#151).
func TestValidText(t *testing.T) {
	gbk := "\xc7\xeb\xb2\xe9\xca\xd5\xb7\xa2\xc6\xb1" // 请查收发票
	for _, tc := range []struct {
		name, in, cs string
		html         bool
		want         string
	}{
		{"valid kept", "café 你好", "utf-8", false, "café 你好"},
		{"meta charset", `<meta charset="gbk"><p>` + gbk, "", true, `<meta charset="gbk"><p>请查收发票`},
		{"http-equiv", `<meta http-equiv="Content-Type" content="text/html; charset=GB2312">` + gbk, "", true, `<meta http-equiv="Content-Type" content="text/html; charset=GB2312">请查收发票`},
		{"commented-out meta", "<!-- <meta charset=windows-1252> -->你好\xff", "", true, "<!-- <meta charset=windows-1252> -->你好\uFFFD"},
		{"latin-1 labelled utf-8", "caf\xe9 cr\xe8me", "utf-8", false, "caf\uFFFD cr\uFFFDme"},
	} {
		got := mail.ValidText([]byte(tc.in), tc.cs, tc.html)
		assert.Equal(t, tc.want, string(got), tc.name)
	}
	for name, in := range map[string]string{
		"gbk":       gbk,
		"euc-kr":    "\xbe\xc8\xb3\xe7\xc7\xcf\xbc\xbc\xbf\xe4", // 안녕하세요, not 救崇窍技夸
		"shift_jis": "\x82\xb1\x82\xf1\x82\xc9\x82\xbf\x82\xcd", // こんにちは, not 偙傫偵偪偼
	} {
		got := mail.ValidText([]byte(in), "utf-8", false)
		assert.True(t, utf8.Valid(got) && !strings.ContainsFunc(string(got), func(r rune) bool { return unicode.Is(unicode.Han, r) }), "%s labelled utf-8: %q", name, got)
	}
}

func TestCutUTF8(t *testing.T) {
	for _, tt := range []struct {
		s    string
		n    int
		want string
		cut  bool
	}{{"short", 10, "short", false}, {"日本語", 4, "日", true}, {"日本語", 2, "", true}, {"abc", -1, "", true}} {
		got, cut := mail.CutUTF8(tt.s, tt.n)
		assert.Equal(t, tt.want, got, "%q %d", tt.s, tt.n)
		assert.Equal(t, tt.cut, cut, "%q %d", tt.s, tt.n)
	}
}

// A quoted-printable part may carry a raw NUL (some servers append one after the
// final CRLF) or an "=00" escape. Both are dropped and the rest decodes.
func TestDecodePartQuotedPrintableDropsNUL(t *testing.T) {
	got, err := mail.DecodePart([]byte("=E9=AA=8C=E8=AF=81=E7=A0=81=0A\r\n\x00"), "quoted-printable", "UTF-8")
	require.NoError(t, err)
	assert.Equal(t, "验证码\n\r\n", string(got))

	// Written as the escape it decodes to the same byte, which must not reach the
	// text either: SQLite ends a TEXT value at its first NUL.
	got, err = mail.DecodePart([]byte("=E9=AA=8C=E8=AF=81=E7=A0=81=00"), "quoted-printable", "UTF-8")
	require.NoError(t, err)
	assert.Equal(t, "验证码", string(got))

	// In UTF-16 the zero bytes are half of each character and must survive
	// until the charset step.
	got, err = mail.DecodePart([]byte("h=00i=00"), "quoted-printable", "UTF-16LE")
	require.NoError(t, err)
	assert.Equal(t, "hi", string(got))
}

// Tencent Exmail returns a base64 part one byte longer than its data (#917):
// bytes outside the base64 alphabet are ignored (RFC 2045 §6.8), so a stray
// NUL or other junk no longer leaves the message showing raw base64.
func TestDecodePartBase64IgnoresStrayBytes(t *testing.T) {
	body := "5oiR5piv5rWL6K+V5YaF5a65CuaIkeaYr+a1i+ivleWGheWuuQrmiJHmmK/mtYvor5Xl\r\nhoXlrrk="
	want := "我是测试内容\n我是测试内容\n我是测试内容"
	for _, data := range []string{body, body + "\x00", body + "\r\n\x00", "\x00" + body, body + "\x1a"} {
		got, err := mail.DecodePart([]byte(data), "BASE64", "utf-8")
		require.NoError(t, err, "%q", data)
		assert.Equal(t, want, string(got), "%q", data)
	}
}

// An address whose name is in encoded words net/mail cannot decode still
// parses, with its name decoded (#1111).
func TestParseAddressDecodesAnyCharset(t *testing.T) {
	for in, want := range map[string][2]string{
		"=?gb18030?B?1tyzrA==?= <a@example.cn>":                  {"周超", "a@example.cn"},
		"=?UTF-8?B?5Y2O6LCK5bu66K6+LVNBUOmhueebrumDqA==?= <b@x>": {"华谊建设-SAP项目部", "b@x"},
		`"=?GBK?B?1tw=?= =?GBK?B?s6w=?=" <c@x>`:                  {"周超", "c@x"},
		"=?GBK?B?1tw=?= =?GBK?B?s6w=?= <d@x>":                    {"周超", "d@x"},
		"Bob <e@x>":                                              {"Bob", "e@x"},
	} {
		a, err := mail.ParseAddress(in)
		if err != nil {
			t.Errorf("%s: %v", in, err)
			continue
		}
		if a.Name != want[0] || a.Address != want[1] {
			t.Errorf("%s: %q <%s>, want %q <%s>", in, a.Name, a.Address, want[0], want[1])
		}
	}
	if got := mail.AddrKey("=?gb18030?B?1tyzrA==?= <A@Example.cn>"); got != "a@example.cn" {
		t.Errorf("AddrKey: %q", got)
	}
}
