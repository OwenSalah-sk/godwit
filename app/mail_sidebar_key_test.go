package app

import (
	"slices"
	"testing"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/live"
)

// The sidebar is made anew as something it shows changes, not on every
// Bump: its rows outlive a Bump that changes nothing in it.
func TestSidebarMadeAnewOnlyAsItChanges(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "Invoice March", "pay"))
	h.syncNow(accs[0])
	h.waitMail("a thread", func() bool { return len(h.items()) == 1 })
	h.drain()
	h.tt.Frame()
	p := h.app.mail
	inbox := core.View{Unified: "inbox"}
	kept := 0
	for range 20 {
		row, key := p.side.rows[inbox], p.sidebarKey()
		live.Bump()
		h.tt.Frame()
		if p.sidebarKey() != key {
			continue // a load landed meanwhile and changed what it shows
		}
		if !row.Valid() {
			t.Fatal("a Bump that changed nothing in the sidebar made it anew")
		}
		if kept++; kept == 3 {
			break
		}
	}
	if kept < 3 {
		t.Fatalf("the sidebar's state kept changing: %d quiet Bumps", kept)
	}
	row := p.side.rows[inbox]
	p.draftCount = 7
	live.Bump()
	h.tt.Frame()
	if row.Valid() {
		t.Fatal("a change the sidebar shows left it as it was")
	}
	h.see("7")
}

// sidebarKey changes with each thing the sidebar reads as it is made, and
// with nothing it does not show.
func TestSidebarKeyFollowsWhatItShows(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com", "carol@example.com")
	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "Invoice March", "pay"))
	h.syncNow(accs[0])
	h.waitMail("a thread", func() bool { return len(h.items()) == 1 })
	h.drain()
	a, p := h.app, h.app.mail
	acc := accs[0].ID
	if len(p.folders[acc]) == 0 {
		t.Fatal("no folders loaded")
	}
	if a.syncErr == nil {
		a.syncErr = map[int64]syncFail{}
	}
	if a.syncing == nil {
		a.syncing = map[int64]bool{}
	}
	h.tt.Frame() // the folds made by the sidebar's first making
	set := func(f func()) func() { return f }
	for _, tc := range []struct {
		name   string
		change func() (undo func())
		shows  bool
	}{
		{"the view shown", func() func() {
			r := a.route
			a.route.View = core.View{Unified: "starred"}
			return set(func() { a.route = r })
		}, true},
		{"the page shown", func() func() { r := a.route; a.route.Page = PageContacts; return set(func() { a.route = r }) }, true},
		{"the view loaded", func() func() { v := p.view; p.view = core.SimpleLoginView(acc, ""); return set(func() { p.view = v }) }, true},
		{"search results", func() func() { p.searched = !p.searched; return set(func() { p.searched = !p.searched }) }, true},
		{"the view editor", func() func() { p.viewEdit = &viewEditor{}; return set(func() { p.viewEdit = nil }) }, true},
		{"a folder's unread", folderChange(p, acc, func(f *core.Folder) { f.Unread++ }), true},
		{"a folder's total", folderChange(p, acc, func(f *core.Folder) { f.Total++ }), true},
		{"a folder's name", folderChange(p, acc, func(f *core.Folder) { f.Name += "x" }), true},
		{"an inbox's mailbox unread", folderChange(p, acc, func(f *core.Folder) { f.MailboxUnread++ }), true},
		{"a new folder", func() func() {
			fs := p.folders[acc]
			p.folders[acc] = append(slices.Clone(fs), core.Folder{ID: 999, AccountID: acc, Name: "New"})
			return set(func() { p.folders[acc] = fs })
		}, true},
		{"drafts", func() func() { p.draftCount++; return set(func() { p.draftCount-- }) }, true},
		{"the outbox", func() func() {
			o := p.outbox
			p.outbox = append(slices.Clone(o), outboxEntry{})
			return set(func() { p.outbox = o })
		}, true},
		{"scheduled mail", func() func() {
			o := p.scheduled
			p.scheduled = append(slices.Clone(o), outboxEntry{})
			return set(func() { p.scheduled = o })
		}, true},
		{"the section order", func() func() {
			st := a.settings
			a.settings.SidebarOrder = "accounts,labels,views"
			return set(func() { a.settings = st })
		}, true},
		{"an account's saved fold", func() func() {
			st := a.settings
			a.settings.SidebarAccountsOpen = map[int64]bool{acc: false}
			return set(func() { a.settings = st })
		}, true},
		{"a folder's saved fold", func() func() {
			st := a.settings
			a.settings.SidebarFoldersClosed = map[int64][]string{acc: {"Work"}}
			return set(func() { a.settings = st })
		}, true},
		{"a label", func() func() {
			ls := a.labels
			a.labels = append(slices.Clone(ls), core.Label{ID: 99, Name: "Tax", Count: 1})
			return set(func() { a.labels = ls })
		}, true},
		{"an account's labels", func() func() {
			ls := a.accountLabels
			a.accountLabels = map[int64][]core.Label{acc: {{ID: 99, Name: "Tax", Count: 1}}}
			return set(func() { a.accountLabels = ls })
		}, true},
		{"a view", func() func() {
			vs := p.views
			p.views = append(slices.Clone(vs), core.SavedView{ID: 99, Name: "Mine"})
			return set(func() { p.views = vs })
		}, true},
		{"an identity's mailbox", func() func() {
			is := a.identities
			a.identities = append(slices.Clone(is), core.Identity{ID: 99, AccountID: acc, Email: "me@example.com", Mailbox: core.MailboxAlso})
			return set(func() { a.identities = is })
		}, true},
		{"the SimpleLogin mailbox", func() func() {
			sl := p.simpleLogin
			p.simpleLogin = append(slices.Clone(sl), core.SimpleLoginBox{AccountID: acc, Unread: 1})
			return set(func() { p.simpleLogin = sl })
		}, true},
		{"the Apple relay mailbox", func() func() {
			ar := p.appleRelay
			p.appleRelay = append(slices.Clone(ar), core.AppleRelayBox{AccountID: acc, Unread: 1})
			return set(func() { p.appleRelay = ar })
		}, true},
		{"the accounts' fold", func() func() {
			p.accountsOpen = !p.accountsOpen
			return set(func() { p.accountsOpen = !p.accountsOpen })
		}, true},
		{"the labels' fold", func() func() { p.labelsOpen = !p.labelsOpen; return set(func() { p.labelsOpen = !p.labelsOpen }) }, true},
		{"the views' fold", func() func() { p.viewsOpen = !p.viewsOpen; return set(func() { p.viewsOpen = !p.viewsOpen }) }, true},
		{"an account's fold", func() func() { o := p.accountOpen(acc); *o = !*o; return set(func() { *o = !*o }) }, true},
		{"a folder's fold", func() func() {
			k := folderKey{acc, "Work"}
			was, had := p.folderOpen[k]
			closed := false
			p.folderOpen[k] = &closed
			return set(func() {
				if had {
					p.folderOpen[k] = was
				} else {
					delete(p.folderOpen, k)
				}
			})
		}, true},
		{"an account's name", func() func() {
			as := a.accounts
			a.accounts = slices.Clone(as)
			a.accounts[0].Alias = "Work"
			return set(func() { a.accounts = as })
		}, true},
		{"an account's icon", func() func() {
			as := a.accounts
			a.accounts = slices.Clone(as)
			a.accounts[0].Icon = "label:star"
			return set(func() { a.accounts = as })
		}, true},
		{"an account's parent", func() func() {
			as := a.accounts
			a.accounts = slices.Clone(as)
			a.accounts[1].ParentID = acc
			return set(func() { a.accounts = as })
		}, true},
		{"a failing sync", func() func() {
			a.syncErr[acc] = syncFail{kind: "connect", since: a.clock.Now()}
			return set(func() { delete(a.syncErr, acc) })
		}, true},
		{"the language", func() func() { i18n.SetLanguage("en"); return set(func() { i18n.SetLanguage("zh-CN") }) }, true},
		{"a sync running", func() func() { a.syncing[acc] = true; return set(func() { delete(a.syncing, acc) }) }, false},
		{"the list's rows", func() func() { it := p.items; p.items = nil; return set(func() { p.items = it }) }, false},
	} {
		before := p.sidebarKey()
		undo := tc.change()
		changed := p.sidebarKey() != before
		undo()
		if changed != tc.shows {
			t.Errorf("%s: the key changed %v, want %v", tc.name, changed, tc.shows)
		}
		if p.sidebarKey() != before {
			t.Errorf("%s: the key did not come back", tc.name)
		}
	}
}

// folderChange changes the account's first folder, in a copy of its folders.
func folderChange(p *mailPage, acc int64, change func(*core.Folder)) func() func() {
	return func() func() {
		fs := p.folders[acc]
		next := slices.Clone(fs)
		change(&next[0])
		p.folders[acc] = next
		return func() { p.folders[acc] = fs }
	}
}

// A mailbox's unread count, which the sidebar shows beside the identity's
// row, is part of the key.
func TestSidebarKeyFollowsAMailboxsUnread(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	a, p := h.app, h.app.mail
	a.identities = []core.Identity{{ID: 99, AccountID: accs[0].ID, Email: "me@example.com", Mailbox: core.MailboxAlso}}
	p.mailboxUnread = map[int64]int{99: 1}
	key := p.sidebarKey()
	p.mailboxUnread = map[int64]int{99: 2}
	if p.sidebarKey() == key {
		t.Error("the key did not change with the mailbox's unread count")
	}
}
