package app

import (
	"slices"
	"testing"

	"github.com/godwit-email/godwit/core/auth"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/live"
)

// Outlook offers Microsoft Graph and IMAP before opening the browser, Graph
// first (Outlook's IMAP refuses sessions now and then, #981), fixing both
// slots to auth.Graph; other providers do not offer it.
func TestOnboardingGraph(t *testing.T) {
	h := newHarness(t)
	fo := &fakeOAuth{flows: map[string]chan flowResult{}}
	h.app.oauth = fo
	live.Bump()
	o := h.firstRun()

	// Non-Outlook providers never offer Microsoft Graph.
	h.click("其他邮箱")
	if _, open := h.tt.Find("IMAP 服务器"); !open {
		h.click("手动设置服务器")
	}
	if h.tt.HasText("Microsoft Graph") {
		t.Fatal("Microsoft Graph offered on manual server form")
	}
	h.click("← 换一个邮箱")

	h.click("Outlook / Hotmail")
	if h.tt.HasText(i18n.T("onboarding.microsoft365.consent")) {
		t.Fatal("personal Outlook shows work account guidance")
	}
	h.see("Microsoft Graph")
	in := o.input()
	if in.Receiving.Protocol != auth.Graph || in.Sending.Protocol != auth.Graph || in.Receiving.Host != "graph.microsoft.com" {
		t.Fatalf("default Outlook input = %+v, want Graph", in)
	}
	if steps := o.checkSteps(); len(steps) != 2 || steps[1].Name != auth.Graph {
		t.Fatalf("Graph checkSteps = %+v, want [settings graph]", steps)
	}

	// IMAP stays a tab away.
	h.click("IMAP")
	if in := o.input(); in.Receiving.Protocol != "" {
		t.Fatalf("IMAP Outlook protocol = %q, want IMAP (\"\")", in.Receiving.Protocol)
	}
	h.click("Microsoft Graph")

	h.click("在浏览器中登录")
	h.see("已在浏览器中打开登录页")
	h.until("OpenURL of the sign-in page", func() bool {
		return slices.Contains(h.plat.Calls(), "OpenURL https://login.example/authorize?n=1")
	})
}

func TestMicrosoft365GraphOnly(t *testing.T) {
	h := newHarness(t)
	h.app.oauth = &fakeOAuth{flows: map[string]chan flowResult{}}
	live.Bump()
	o := h.firstRun()
	h.click("Microsoft 365")
	h.see(i18n.T("onboarding.microsoft365.consent"))
	if b := icons.Brand(o.prov.ID); b == nil || b != icons.Brand("outlook") || providerMark(o.prov) != "M" {
		t.Fatal("missing Microsoft 365 logo or fallback mark")
	}
	h.see("在浏览器中登录")
	if _, tab := h.tt.Find("IMAP"); tab || o.manual {
		t.Fatal("work accounts must use Graph only")
	}
	in := o.input()
	if in.Provider != "microsoft365" || in.Receiving.Protocol != auth.Graph || in.Sending.Protocol != auth.Graph {
		t.Fatalf("Microsoft 365 input = %+v", in)
	}
	h.click("在浏览器中登录")
	h.until("browser sign-in", func() bool {
		return slices.Contains(h.plat.Calls(), "OpenURL https://login.example/authorize?n=1")
	})
}

// Labs no longer lists Microsoft Graph: it is offered to every Outlook account.
func TestSettingsLabsHasNoGraph(t *testing.T) {
	h, _ := withAccount(t)
	h.openSettings("labs")
	h.see("JMAP 账户")
	if h.tt.HasText("Microsoft Graph") {
		t.Fatal("Labs still lists Microsoft Graph")
	}
}
