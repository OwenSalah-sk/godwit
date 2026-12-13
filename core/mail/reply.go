package mail

import (
	"cmp"
	"fmt"
	"html"
	"strings"

	"github.com/godwit-email/godwit/internal/i18n"
)

// AddrKey is the lowercased bare address of an address string ("Bob <b@x>" → "b@x").
func AddrKey(s string) string {
	if a, err := ParseAddress(s); err == nil {
		return strings.ToLower(a.Address)
	}
	return strings.ToLower(strings.TrimSpace(s))
}

// ReplyRecipients picks reply targets: Reply-To if set, else From. With all,
// the original To/Cc are added to cc. self, the user's other addresses
// (more: the account's 发件身份) and duplicates are dropped.
// A reply to the user's own mail (From is one of them, no other Reply-To)
// follows up with its recipients instead: the original To, plus Cc with all.
func ReplyRecipients(orig *Parsed, self string, all bool, more ...string) (to, cc []string) {
	selves := append([]string{self}, more...)
	seen := map[string]bool{}
	for _, a := range selves {
		seen[AddrKey(a)] = true
	}
	add := func(dst *[]string, in ...string) {
		for _, s := range in {
			if s = strings.TrimSpace(s); s != "" && !seen[AddrKey(s)] {
				seen[AddrKey(s)] = true
				*dst = append(*dst, s)
			}
		}
	}
	if FromSelf(orig.From, orig.ReplyTo, selves...) {
		add(&to, orig.To...)
		if all {
			add(&cc, orig.Cc...)
		}
		return
	}
	if orig.ReplyTo != "" {
		add(&to, orig.ReplyTo)
	} else {
		add(&to, orig.From)
	}
	if all {
		add(&cc, orig.To...)
		add(&cc, orig.Cc...)
	}
	return
}

// FromSelf reports whether a mail from from (with Reply-To replyTo, "" for
// none) is the user's own at one of the addresses self: a reply to it goes
// to its recipients.
func FromSelf(from, replyTo string, self ...string) bool {
	keys := map[string]bool{}
	for _, s := range self {
		if k := AddrKey(s); k != "" {
			keys[k] = true
		}
	}
	return keys[AddrKey(from)] && (replyTo == "" || keys[AddrKey(replyTo)])
}

// ListRewrote reports whether a list (List-ID listID) sent a mail whose
// Reply-To replyTo is someone else's, the real sender (Google Groups
// rewriting From for DMARC): it has a List-ID, and the Reply-To is not the
// list's own address, as a list that answers to itself (Mailman's
// reply_goes_to_list) sets on the poster's own mail. A list's address
// local@domain has the List-ID local.domain.
func ListRewrote(replyTo, listID string) bool {
	id := strings.ToLower(strings.TrimSpace(listID))
	if i := strings.LastIndexByte(id, '<'); i >= 0 {
		id = strings.TrimSuffix(id[i+1:], ">")
	}
	if id = strings.TrimSpace(id); id == "" {
		return false
	}
	local, domain, ok := strings.Cut(AddrKey(replyTo), "@")
	return !ok || local+"."+domain != id
}

// QuoteHTML returns the "on {date}, {from} wrote:" line plus the original in a blockquote.
func QuoteHTML(orig *Parsed) string { return QuoteHTMLIn(orig, "") }

// QuoteHTMLIn formats QuoteHTML with the attribution line in lang ("" or zh-Hans defaults to Simplified Chinese).
func QuoteHTMLIn(orig *Parsed, lang string) string {
	return QuoteHTMLInWithCIDs(orig, lang, nil)
}

// QuoteHTMLInWithCIDs keeps only the explicitly supplied, draft-owned images.
func QuoteHTMLInWithCIDs(orig *Parsed, lang string, cids map[string]bool) string {
	body := StripMarkers(SanitizeDraft(InlineStyles(orig.HTML), cids)) // the quoted mail's own markers are content
	if orig.HTML == "" {
		body = strings.ReplaceAll(html.EscapeString(strings.ReplaceAll(orig.Text, "\r\n", "\n")), "\n", "<br>")
	}
	date, from := i18n.FullDateIn(orig.Date, cmp.Or(lang, "zh-Hans"))+orig.Date.Format(" 15:04"), html.EscapeString(orig.From)
	return "<p>" + quoteLead(lang, date, from) + "</p><blockquote>" + body + "</blockquote>"
}

func quoteLead(lang, date, from string) string {
	t := strings.ToLower(strings.TrimSpace(lang))
	if strings.HasPrefix(t, "zh-tw") || strings.HasPrefix(t, "zh-hant") || strings.HasPrefix(t, "zh-hk") || strings.HasPrefix(t, "zh-mo") {
		return fmt.Sprintf("於 %s，%s 寫道：", date, from)
	}
	base, _, _ := strings.Cut(t, "-")
	switch base {
	case "", "zh":
		return fmt.Sprintf("于 %s，%s 写道：", date, from)
	case "ja":
		return fmt.Sprintf("%s、%s さんは書きました：", date, from)
	case "ko":
		return fmt.Sprintf("%s에 %s 님이 작성:", date, from)
	case "de":
		return fmt.Sprintf("Am %s schrieb %s:", date, from)
	case "fr":
		return fmt.Sprintf("Le %s, %s a écrit :", date, from)
	case "es":
		return fmt.Sprintf("El %s, %s escribió:", date, from)
	case "pt":
		return fmt.Sprintf("Em %s, %s escreveu:", date, from)
	case "it":
		return fmt.Sprintf("Il %s, %s ha scritto:", date, from)
	case "ru":
		return fmt.Sprintf("%s, %s пишет:", date, from)
	case "nl":
		return fmt.Sprintf("Op %s schreef %s:", date, from)
	case "pl":
		return fmt.Sprintf("%s, %s napisał(a):", date, from)
	case "tr":
		return fmt.Sprintf("%s tarihinde %s yazdı:", date, from)
	case "vi":
		return fmt.Sprintf("Vào %s, %s đã viết:", date, from)
	default:
		return fmt.Sprintf("On %s, %s wrote:", date, from)
	}
}

func hasPrefix(s string, prefixes ...string) bool {
	l := strings.ToLower(strings.TrimSpace(s))
	for _, p := range prefixes {
		if strings.HasPrefix(l, p+":") || strings.HasPrefix(l, p+"：") {
			return true
		}
	}
	return false
}

func ReplySubject(s string) string {
	if hasPrefix(s, "re", "aw", "res", "antw", "ynt", "odp", "回复", "答复", "回覆", "답장") {
		return s
	}
	return "Re: " + s
}

func ForwardSubject(s string) string {
	if IsForwardSubject(s) {
		return s
	}
	return "Fwd: " + s
}

// IsForwardSubject reports whether s starts with a forward prefix, as every
// subject from ForwardSubject does.
func IsForwardSubject(s string) bool {
	return hasPrefix(s, "fwd", "fw", "wg", "tr", "rv", "enc", "dr", "ilt", "pd", "转发", "轉寄", "轉發", "전달")
}
