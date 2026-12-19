package app

import (
	"context"
	"slices"
	"testing"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func accountIDs(accs []core.Account) []int64 {
	out := make([]int64, len(accs))
	for i, a := range accs {
		out[i] = a.ID
	}
	return out
}

// Attached accounts nest one level under their parent, in the accounts'
// order; one whose parent is gone or is itself attached shows at the top
// (ADR 0066).
func TestSidebarAccountTree(t *testing.T) {
	accs := []core.Account{
		{ID: 1, Email: "me@example.com"},
		{ID: 4, Email: "contact@example.com", ParentID: 1},
		{ID: 2, Email: "me@example.org"},
		{ID: 3, Email: "admin@example.com", ParentID: 1},
		{ID: 5, Email: "lost@example.net", ParentID: 99},
		{ID: 6, Email: "chain@example.net", ParentID: 4},
		{ID: 7, Email: "Old mail", Kind: core.KindLocalArchive},
	}
	assert.Equal(t, []int64{1, 2, 5, 6, 7}, accountIDs(topAccounts(accs)))
	assert.Equal(t, []int64{4, 3}, accountIDs(childAccounts(accs, 1)))
	assert.Empty(t, childAccounts(accs, 4), "an attached account nests nothing")
	assert.Empty(t, childAccounts(accs, 2))

	label := func(opts []kit.Option[int64]) []int64 {
		out := make([]int64, len(opts))
		for i, o := range opts {
			out[i] = o.Value
		}
		return out
	}
	assert.Equal(t, []int64{0, 1}, label(parentOptions(accs, accs[2])), "none or another top-level mail account")
	assert.Equal(t, []int64{0, 1, 2}, label(parentOptions(accs, accs[3])), "an attached one may move to another")
	assert.Equal(t, []int64{0, 1}, label(parentOptions(accs, accs[1])), "one with children (a stored chain) can only keep its parent or leave")
	assert.Equal(t, []int64{0}, label(parentOptions(accs, accs[0])), "a parent stays top-level")
}

// A chain UpdateAccount refuses (A←B←C←D, written by hand) still shows
// every account exactly once (ADR 0066).
func TestSidebarAccountChainShowsOnce(t *testing.T) {
	accs := []core.Account{{ID: 1}, {ID: 2, ParentID: 1}, {ID: 3, ParentID: 2}, {ID: 4, ParentID: 3}}
	seen := map[int64]int{}
	for _, top := range topAccounts(accs) {
		seen[top.ID]++
		for _, c := range childAccounts(accs, top.ID) {
			seen[c.ID]++
		}
	}
	assert.Equal(t, map[int64]int{1: 1, 2: 1, 3: 1, 4: 1}, seen)
}

// Under 全部收件箱 an attached account's inbox follows its parent's, one
// step further in, before the next top-level account (ADR 0066).
func TestSidebarNestsAttachedAccounts(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com", "shared@example.com", "bob@example.com")
	parent := accs[0].ID
	_, err := h.env.Svc.UpdateAccount(context.Background(), accs[2].ID, core.AccountPatch{ParentID: &parent})
	require.NoError(t, err)
	h.syncNow(accs[0])
	h.waitMail("the attached account under its parent", func() bool {
		ts := h.tt.Texts()
		a, b := slices.Index(ts, "alice@example.com"), slices.Index(ts, "bob@example.com")
		return a >= 0 && b > a && b < slices.Index(ts, "shared@example.com")
	})
	xa, _ := h.tt.Find("alice@example.com")
	xb, _ := h.tt.Find("bob@example.com")
	assert.Greater(t, xb.X, xa.X, "the attached account is one step in")
}

// A folded parent counts its attached accounts' unread once: Gmail's All
// Mail and Starred hold the inbox's mail again, so they add nothing.
func TestChildrenUnreadCountsMailOnce(t *testing.T) {
	p := &mailPage{folders: map[int64][]core.Folder{2: {
		{ID: 1, AccountID: 2, Name: "INBOX", Role: "inbox", Unread: 3},
		{ID: 2, AccountID: 2, Name: "[Gmail]/All Mail", Role: "all", Unread: 5},
		{ID: 3, AccountID: 2, Name: "[Gmail]/Starred", Role: "flagged", Unread: 1},
		{ID: 4, AccountID: 2, Name: "[Gmail]/Spam", Role: "junk", Unread: 7},
		{ID: 5, AccountID: 2, Name: "Work", Unread: 2},
	}}}
	assert.Equal(t, 5, p.childrenUnread([]core.Account{{ID: 2, ParentID: 1}}))
}

// Under 其他文件夹, an attached account's Labels group and label rows indent
// one step further in than its parent's (ADR 0066).
func TestSidebarAttachedAccountLabelsIndent(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com", "bob@example.com")
	parent, child := accs[0], accs[1]
	_, err := h.env.Svc.UpdateAccount(context.Background(), child.ID, core.AccountPatch{ParentID: &parent.ID})
	require.NoError(t, err)
	h.put(parent, "INBOX", coretest.Msg("s@example.com", parent.Email, "Parent mail", "body"))
	h.put(child, "INBOX", coretest.Msg("s@example.com", child.Email, "Child mail", "body"))
	h.syncNow(parent)
	h.syncNow(child)
	h.waitMail("both messages", func() bool {
		return h.tt.HasText("Parent mail") && h.tt.HasText("Child mail")
	})

	page, err := h.env.Svc.ListMessages(context.Background(), core.View{Unified: "inbox"}, "", 10)
	require.NoError(t, err)
	require.Len(t, page.Items, 2)
	var parentMsg, childMsg int64
	for _, m := range page.Items {
		if m.Subject == "Parent mail" {
			parentMsg = m.ID
		} else if m.Subject == "Child mail" {
			childMsg = m.ID
		}
	}
	require.NotZero(t, parentMsg)
	require.NotZero(t, childMsg)

	// Move 其他文件夹 above the top-level 标签 section so the first 标签 match is
	// inside 其他文件夹, and show an empty view so mail-row chips and the 草稿
	// title do not collide with sidebar labels. Wait for the settings save to
	// commit before autoLabel opens a second SQLite connection; otherwise a
	// failed save reverts SidebarOrder to the default order with 标签 on top.
	h.setLayout(func(st *core.Settings) { st.SidebarOrder = "accounts,views,labels" })
	h.until("sidebar order saved", func() bool {
		return h.app.writes.keys["settings"] == nil &&
			h.app.settingsOK.SidebarOrder == "accounts,views,labels" &&
			h.app.settings.SidebarOrder == "accounts,views,labels"
	})
	h.navigate(Route{Page: PageMail, View: core.View{Unified: "starred"}})

	// Label only the attached account first so its Labels header is the first
	// 标签 match under 其他文件夹.
	h.autoLabel(childMsg, "otp")
	h.waitMail("child account labels loaded", func() bool {
		return slices.ContainsFunc(h.app.AccountLabels(child.ID), func(l core.Label) bool { return l.Slug == "otp" && l.Count > 0 })
	})

	p := h.app.mail
	p.accountsOpen = true
	p.labelsOpen = false
	*p.accountOpen(parent.ID) = true
	*p.accountOpen(child.ID) = true
	*p.accountLabelsOpen(child.ID) = true
	live.Bump()

	otherHead := i18n.T("mail.other_folders")
	viewsHead := i18n.T("view.title")
	parentRow := parent.Email + " · " + otherHead
	childRow := child.Email + " · " + otherHead
	labelsHead := i18n.T("mail.labels")
	otpLabel := "验证码"
	draftsLabel := i18n.T("mail.folder.drafts")
	h.until("attached account's labels under 其他文件夹", func() bool {
		h.tt.Frame()
		ts := h.tt.Texts()
		oi := slices.Index(ts, otherHead)
		pa := slices.Index(ts, parentRow)
		ca := slices.Index(ts, childRow)
		vi := slices.Index(ts, viewsHead)
		return h.app.settings.SidebarOrder == "accounts,views,labels" &&
			oi >= 0 && pa > oi && ca > pa && vi > ca &&
			!slices.Contains(ts[:ca], labelsHead) && !slices.Contains(ts[:ca], otpLabel) &&
			slices.Contains(ts[ca:vi], labelsHead) && slices.Contains(ts[ca:vi], otpLabel)
	})
	parentRect, ok := h.tt.Find(parentRow)
	require.True(t, ok)
	childRect, ok := h.tt.Find(childRow)
	require.True(t, ok)
	viewsRect, ok := h.tt.Find(viewsHead)
	require.True(t, ok)
	parentDrafts, ok := h.tt.Find(draftsLabel)
	require.True(t, ok)
	childLabels, ok := h.tt.Find(labelsHead)
	require.True(t, ok)
	childOtp, ok := h.tt.Find(otpLabel)
	require.True(t, ok)
	require.Greater(t, parentDrafts.Y, parentRect.Y)
	require.Less(t, parentDrafts.Y, childRect.Y)
	require.Greater(t, childLabels.Y, childRect.Y)
	require.Less(t, childLabels.Y, viewsRect.Y)
	require.Greater(t, childOtp.Y, childLabels.Y)
	require.Less(t, childOtp.Y, viewsRect.Y)

	// Now label the parent too and fold the child's labels, so both first
	// matches are the parent's.
	h.autoLabel(parentMsg, "otp")
	h.waitMail("parent account labels loaded", func() bool {
		return slices.ContainsFunc(h.app.AccountLabels(parent.ID), func(l core.Label) bool { return l.Slug == "otp" && l.Count > 0 })
	})
	*p.accountLabelsOpen(parent.ID) = true
	*p.accountLabelsOpen(child.ID) = false
	live.Bump()

	h.until("parent account's labels under 其他文件夹", func() bool {
		h.tt.Frame()
		ts := h.tt.Texts()
		oi := slices.Index(ts, otherHead)
		pa := slices.Index(ts, parentRow)
		ca := slices.Index(ts, childRow)
		vi := slices.Index(ts, viewsHead)
		return h.app.settings.SidebarOrder == "accounts,views,labels" &&
			oi >= 0 && pa > oi && ca > pa && vi > ca &&
			!slices.Contains(ts[:pa], labelsHead) && !slices.Contains(ts[:pa], otpLabel) &&
			slices.Contains(ts[pa:ca], labelsHead) && slices.Contains(ts[pa:ca], otpLabel)
	})
	parentRect, ok = h.tt.Find(parentRow)
	require.True(t, ok)
	childRect, ok = h.tt.Find(childRow)
	require.True(t, ok)
	parentLabels, ok := h.tt.Find(labelsHead)
	require.True(t, ok)
	parentOtp, ok := h.tt.Find(otpLabel)
	require.True(t, ok)
	require.Greater(t, parentLabels.Y, parentRect.Y)
	require.Less(t, parentLabels.Y, childRect.Y)
	require.Greater(t, parentOtp.Y, parentLabels.Y)
	require.Less(t, parentOtp.Y, childRect.Y)

	assert.Equal(t, parentDrafts.X, parentLabels.X, "parent's Labels header aligns with its Drafts folder")
	assert.Greater(t, childLabels.X, parentLabels.X, "attached account's Labels header is indented past parent's")
	assert.Greater(t, childOtp.X, parentOtp.X, "attached account's label row is indented past parent's")
	assert.Greater(t, parentOtp.X, parentLabels.X, "parent's label row is indented past its Labels header")
	assert.Greater(t, childOtp.X, childLabels.X, "attached account's label row is indented past its Labels header")
	assert.Equal(t, childLabels.X-parentLabels.X, childOtp.X-parentOtp.X, "attached Labels header and label row shift by the same indent")
}
