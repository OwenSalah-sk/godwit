package app

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/ai"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/core/events"
	gomail "github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/internal/i18n"
)

func TestParseOpenLink(t *testing.T) {
	for link, want := range map[string]openLink{
		"godwit://draft/45":  {kind: linkDraft, id: 45},
		"godwit:draft/45":    {kind: linkDraft, id: 45},
		"GODWIT://Draft/45/": {kind: linkDraft, id: 45},
		"godwit://message/7": {kind: linkMessage, id: 7},
		"godwit://message?message-id=%3Ca%40b%3E&account=me@x":      {kind: linkMessage, messageID: "a@b", account: "me@x"},
		"godwit://compose?mailto=mailto%3Abob%40x%3Fsubject%3DHi":   {kind: linkCompose, mailto: "mailto:bob@x?subject=Hi"},
		"godwit://compose?to=bob@x&subject=A+%26+B&account=2":       {kind: linkCompose, mailto: "mailto:?to=bob%40x&subject=A%20%26%20B", account: "2"},
		"godwit://reply?message-id=a@b&body=Yes%0Asure&all=1":       {kind: linkReply, messageID: "a@b", body: "Yes\nsure", all: true},
		"godwit://reply?message-id=<a@b>&all=0":                     {kind: linkReply, messageID: "a@b"},
		"godwit://message?message-id=<a+b@x>&account=me+tag@x":      {kind: linkMessage, messageID: "a+b@x", account: "me+tag@x"},
		"godwit://reply?message-id=<a+b@x>&account=me+1@x&body=a+b": {kind: linkReply, messageID: "a+b@x", account: "me+1@x", body: "a b"},
		"godwit://compose?to=bob+work@x&cc=c+1@x&bcc=d+2@x&subject=A+B&account=me+tag@x": {
			kind:    linkCompose,
			mailto:  "mailto:?to=bob%2Bwork%40x&cc=c%2B1%40x&bcc=d%2B2%40x&subject=A%20B",
			account: "me+tag@x",
		},
		"godwit://compose?mailto=mailto:bob+tag@x?subject=Hi": {kind: linkCompose, mailto: "mailto:bob+tag@x?subject=Hi"},
	} {
		got, err := parseOpenLink(link)
		if err != nil {
			t.Errorf("%s: %v", link, err)
			continue
		}
		if got != want {
			t.Errorf("%s: %+v, want %+v", link, got, want)
		}
	}
	for _, link := range []string{
		"godwit://link/example.com/x?m=1&h=0123456789abcdef", // a model's link reference, never one to open
		"godwit://draft/x", "godwit://draft/0", "godwit://draft", "godwit://message", "godwit://message?message-id=<>",
		"godwit://compose/1", "godwit://compose?mailto=https://x", "godwit://reply?body=x", "godwit://unknown/1",
		"mailto:bob@x", "https://godwit.email",
	} {
		if got, err := parseOpenLink(link); err == nil {
			t.Errorf("%s: %+v, want an error", link, got)
		}
	}
}

// A compose link's fields become a mailto: link core reads back as given.
func TestMailtoOfRoundTrip(t *testing.T) {
	q := url.Values{"to": {"bob@x", "carol@x"}, "cc": {"dan@x"}, "subject": {"A + B & C = 50%"}, "body": {"Line 1\nLine 2?"}}
	m, err := gomail.ParseMailto(mailtoOf(q))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(m.To, ",") != "bob@x,carol@x" || strings.Join(m.Cc, ",") != "dan@x" || m.Subject != "A + B & C = 50%" || m.Body != "Line 1\nLine 2?" {
		t.Fatalf("%+v", m)
	}
}

func TestValidOpenTarget(t *testing.T) {
	for _, what := range []string{OpenWindow, OpenCompose, "draft:3", "message:3", "account:2", "cleanup:4", "mailto:bob@x", "MAILTO:bob@x", "godwit://draft/3"} {
		if !ValidOpenTarget(what) {
			t.Errorf("%q not taken", what)
		}
	}
	for _, what := range []string{"", "draft:", "draft:x", "message:-1", "mcp_send:1", "cleanup:", "https://x", "file:///etc/passwd", "settings"} {
		if ValidOpenTarget(what) {
			t.Errorf("%q taken", what)
		}
	}
}

// Drafts and links reach the App by Open (a launch, a second launch, the
// system) or the backend's events (core.OpenDraft, a link the backend was
// handed): each opens a compose window or the message, or says why not.
func TestAppOpensDraftsAndLinks(t *testing.T) {
	h, acc := withAccount(t)
	ctx := context.Background()
	h.env.Deliver(t, acc.ID, "INBOX", coretest.Msg("Bob <bob@example.com>", acc.Email, "Lunch", "Lunch on Tuesday?", coretest.MessageID("lunch@example.com")))
	refs, err := h.env.Svc.FindMessagesByMessageID(ctx, "lunch@example.com")
	if err != nil || len(refs) != 1 {
		t.Fatalf("%v %v", refs, err)
	}

	d, err := h.env.Svc.NewDraft(ctx, acc.ID, "new", 0)
	if err != nil {
		t.Fatal(err)
	}
	h.app.Open(core.OpenTarget(core.OpenDraftPrefix, d.ID))
	if got := h.composeOpened(0); got != d.ID {
		t.Fatalf("opened draft %d, want %d", got, d.ID)
	}
	d2, err := h.env.Svc.NewDraft(ctx, acc.ID, "new", 0)
	if err != nil {
		t.Fatal(err)
	}
	h.env.Svc.Publish(events.Event{Type: events.OpenRequested, Open: "godwit://draft/" + strconv.FormatInt(d2.ID, 10)})
	if got := h.composeOpened(d.ID); got != d2.ID {
		t.Fatalf("opened draft %d, want %d", got, d2.ID)
	}

	h.app.Open("godwit://reply?message-id=%3Clunch%40example.com%3E&body=" + url.QueryEscape("Yes, godwit://link/x?m=1&h=0123456789abcdef"))
	reply := h.draft(h.composeOpened(d2.ID))
	if reply.Mode != "reply" || reply.SourceMessageID != refs[0].ID || !strings.Contains(reply.HTML, "Yes, ") {
		t.Fatalf("reply %+v", reply)
	}
	if !reply.FromProgram {
		t.Fatalf("godwit://reply draft must be marked FromProgram (ADR 0043): %+v", reply)
	}
	if strings.Contains(reply.HTML, "godwit://link/") {
		t.Fatalf("a link reference from outside stays one: %s", reply.HTML)
	}

	h.app.Open("mailto:carol@example.com?subject=Hello")
	mt := h.draft(h.composeOpened(reply.ID))
	if strings.Join(mt.To, ",") != "carol@example.com" || mt.Subject != "Hello" || mt.AccountID != acc.ID {
		t.Fatalf("mailto draft %+v", mt)
	}
	if mt.FromProgram {
		t.Fatalf("raw mailto draft should stay unmarked: %+v", mt)
	}
	n := len(h.plat.Calls())
	h.app.Open("mailto:carol@example.com?subject=Hello") // the system and a second launch both gave it
	h.app.Open("godwit://compose?to=dan@example.com&subject=Plan&account=ALICE@example.com")
	cd := h.draft(h.composeOpened(mt.ID))
	if strings.Join(cd.To, ",") != "dan@example.com" || cd.Subject != "Plan" {
		t.Fatalf("compose draft %+v", cd)
	}
	if !cd.FromProgram {
		t.Fatalf("godwit://compose draft must be marked FromProgram (ADR 0043): %+v", cd)
	}
	opened := 0
	for _, c := range h.plat.Calls()[n:] {
		if strings.HasPrefix(c, "OpenCompose ") {
			opened++
		}
	}
	if opened != 1 {
		t.Fatalf("%d compose windows, want 1: the repeated link was not dropped", opened)
	}

	h.app.Open("godwit://compose?to=x@example.com&account=nobody@example.com")
	h.see(i18n.Tf("open.no_account", "nobody@example.com"))
	h.app.Open("godwit://reply?message-id=missing@example.com")
	h.see(i18n.T("open.no_message"))
	h.app.Open("godwit://link/example.com?m=1&h=0123456789abcdef")
	h.see(i18n.T("open.bad_link"))

	h.app.Open("godwit://message?message-id=lunch@example.com")
	h.until("the message open", func() bool { return h.app.route.ThreadID == refs[0].ThreadID })
}

// Expired entries in noteSeen are pruned when opening a link, matching
// NotificationClicked.
func TestOpenTargetPrunesExpiredNoteSeen(t *testing.T) {
	h, _ := withAccount(t)
	h.app.noteSeen = map[string]time.Time{
		"godwit://draft/1": h.app.clock.Now().Add(-2 * noteDedupe),
		"godwit://draft/2": h.app.clock.Now(),
	}
	h.app.openTarget("godwit://link/example.com?m=1&h=0123456789abcdef")
	if _, ok := h.app.noteSeen["godwit://draft/1"]; ok {
		t.Fatal("expired noteSeen entry was not pruned")
	}
	if _, ok := h.app.noteSeen["godwit://draft/2"]; !ok {
		t.Fatal("fresh noteSeen entry was pruned")
	}
}

// Opening a message programmatically (OpenMessage's godwit://message/<id> or
// godwit://message?message-id=...) suppresses automatic AI summaries, gists
// and quick replies on initial display, even with SummaryOpen and QuickReplies
// enabled; a normal notification click still runs them.
func TestOpenMessageSuppressesAutoSummary(t *testing.T) {
	h, acc, _ := aiHarness(t, true, nil)
	ctx := context.Background()
	h.env.Deliver(t, acc.ID, "INBOX", coretest.Msg("Bob <bob@example.com>", acc.Email, "Lunch", "Lunch on Tuesday?", coretest.MessageID("lunch-ai@example.com")))
	refs, err := h.env.Svc.FindMessagesByMessageID(ctx, "lunch-ai@example.com")
	if err != nil || len(refs) != 1 {
		t.Fatalf("%v %v", refs, err)
	}
	r := h.app.mail.reader
	r.runSkill = func(context.Context, string, core.Target) (<-chan ai.Event, error) {
		t.Fatal("automatic summary ran on programmatic open")
		return nil, nil
	}
	r.quickFn = func(context.Context, int64) ([]core.QuickReply, error) {
		t.Fatal("automatic quick replies ran on programmatic open")
		return nil, nil
	}
	h.app.Open(core.OpenMessageURL(refs[0].ID))
	h.until("the message open", func() bool { return r.key[0] == refs[0].ThreadID && r.loaded })
	if !r.noAutoSummary {
		t.Fatal("programmatic open did not set noAutoSummary")
	}
	r.startAI()
	if r.summaryShown(r.state(refs[0].ID)) {
		t.Fatal("summaryShown should be false on programmatic open before user click")
	}

	// Leaving to another thread via a normal notification click clears the flag.
	var normalSumRan atomic.Bool
	r.runSkill = func(context.Context, string, core.Target) (<-chan ai.Event, error) {
		normalSumRan.Store(true)
		ch := make(chan ai.Event)
		close(ch)
		return ch, nil
	}
	r.quickFn = func(context.Context, int64) ([]core.QuickReply, error) { return nil, nil }
	h.env.Deliver(t, acc.ID, "INBOX", coretest.Msg("Carol <carol@example.com>", acc.Email, "Dinner", "Dinner on Friday?", coretest.MessageID("dinner-ai@example.com")))
	refs2, err := h.env.Svc.FindMessagesByMessageID(ctx, "dinner-ai@example.com")
	if err != nil || len(refs2) != 1 {
		t.Fatalf("%v %v", refs2, err)
	}
	h.app.NotificationClicked(core.OpenTarget(core.OpenMessagePrefix, refs2[0].ID))
	h.until("second message open", func() bool { return r.key[0] == refs2[0].ThreadID && r.loaded })
	if r.noAutoSummary {
		t.Fatal("notification click should not suppress auto summary")
	}
	if !r.summaryShown(r.state(refs2[0].ID)) {
		t.Fatal("summaryShown should be true on normal notification click")
	}
	r.startAI()
	h.until("normal notification click triggers auto summary", normalSumRan.Load)
}

// A link the interface is launched with waits for the first load: it needs
// the accounts to write from.
func TestAppOpenLinkBeforeLoad(t *testing.T) {
	h, _ := withAccount(t)
	h.dropUI()
	h.connectUI() // nothing loaded yet
	h.app.Open("mailto:carol@example.com")
	d := h.draft(h.composeOpened(0))
	if strings.Join(d.To, ",") != "carol@example.com" {
		t.Fatalf("draft %+v", d)
	}
}
