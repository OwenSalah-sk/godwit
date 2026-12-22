package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/events"
	gomail "github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

const (
	pageSize = 50
	maxPage  = 200 // the Service's largest page
	// shortcut: core caps a search at 200 and the list has no paging past it ("200+"); page with a cursor if that bites.
	searchLimit = 200 // the most results a search reads, as many as the palette shows
)

// mailItem is a row of the list: a thread, or a message (flat view, search).
type mailItem struct {
	ID                     int64
	AccountID              int64 // owning account for thread rows (0 when unknown)
	Thread                 bool
	Who, Subject, Snippet  string
	Date                   time.Time
	Count, Unread, Flagged int
	Attach                 bool
	Msg                    core.MessageSummary // a message row's own summary
	Labels                 []core.AppliedLabel
	Security               gomail.SecurityReport
	UnsubMsgID             int64 // message carrying a valid List-Unsubscribe header (0 for none)

	// In a view: its group, and what ViewRow says of it.
	Group       string
	Status      string
	NewReply    bool
	WaitingDays int
	Manual      bool
	Deadline    *core.Deadline
}

func threadItem(t core.ThreadSummary) mailItem {
	return mailItem{ID: t.ID, AccountID: t.AccountID, Thread: true, Who: strings.Join(t.Participants, ", "), Subject: t.Subject, Snippet: t.Snippet,
		Date: t.LastDate, Count: t.Count, Unread: t.Unread, Flagged: t.Flagged, Attach: t.HasAttachments,
		Security: t.Security, UnsubMsgID: t.UnsubscribeMessageID, Msg: core.MessageSummary{From: t.From}}
}

func messageItem(m core.MessageSummary) mailItem {
	it := mailItem{ID: m.ID, Who: cmp.Or(m.FromName, displayName(m.From)), Subject: m.Subject, Snippet: m.Snippet, Date: m.Date,
		Count: 1, Attach: m.HasAttachments, Msg: m, Security: m.Security}
	if m.HasUnsubscribe {
		it.UnsubMsgID = m.ID
	}
	if !slices.Contains(m.Flags, `\Seen`) {
		it.Unread = 1
	}
	if slices.Contains(m.Flags, `\Flagged`) {
		it.Flagged = 1
	}
	return it
}

func displayName(from string) string {
	if a, err := gomail.ParseAddress(from); err == nil {
		if a.Name != "" {
			return a.Name
		}
		return a.Address
	}
	return from
}

// mailPage is the Mail section: the sidebar of views and folders, the list
// column, and (later) the reader.
type mailPage struct {
	a *App

	devPath string    // dev: the HTML file just written, to copy
	view    core.View // what the list shows
	threads bool      // items are threads (Settings.ThreadView when loaded)
	items   []mailItem
	cursor  string // where the next page starts; "" once all is loaded
	list    latest // a page or a refresh in flight: one at a time; a reload in another view drops the one before
	// listAgain: a reload came while the list was read in the same view; it
	// runs once the read lands, so a burst of refreshes reads the list at
	// most twice.
	listAgain bool
	// listLanded: the view's list has landed since the view was set
	// (MailReady); a trailing reload does not take it back.
	listLanded bool
	// waitLoad: a refresh waits for the App's load in flight, to reuse the
	// accounts, folders and settings it reads.
	waitLoad bool
	stalled  bool // the last page failed: no more pages until a refresh
	older    olderLoad
	// leaving are rows optimistically hidden while a removing write is in flight
	// (or waiting for its post-commit reload) so deletes/archives disappear at once
	// and rapid actions never move back to or flash a removed row.
	leaving    map[string]*leavingRow
	leavingGen uint64
	// advanced are rows advance already stepped off since the last reload, so
	// rapid actions in views that don't hide optimistically (e.g. search,
	// starred, saved-view archive) still skip them instead of bouncing back.
	advanced  map[string]bool
	reloadSeq uint64
	searchSeq uint64

	main   listSel // the list's choice and place
	found  listSel // the search results', apart: they are other rows
	filter int     // 0 all, 1 unread

	folders                  map[int64][]core.Folder // by account
	outbox                   []outboxEntry           // every account's
	scheduled                []outboxEntry           // every account's, sent later (isScheduled); not in outbox
	drafts                   []core.Draft            // the drafts folder's account's (every account's in allDrafts), when it shows
	serverDrafts             []core.MessageSummary   // un-adopted drafts in the account's server Drafts folder (#1042)
	draftCount               int                     // every account's but archives', for the sidebar
	draftSel                 int64                   // the draft the pane shows; 0 for none
	serverDraftSel           int64                   // the selected foreign server draft message ID; 0 for none
	draftView                map[int64]draftInfo     // by draft, made when the drafts load
	sending                  draftSend               // the pane's send in flight, or awaiting warnings' acknowledgement
	accOpen                  map[int64]*bool         // account groups unfolded in the sidebar, by account
	accOpenSeen              map[int64]bool          // what accOpen last was when it was saved, by account
	accLabelsOpen            map[int64]*bool         // account labels unfolded in the sidebar, by account
	folderOpen               map[folderKey]*bool     // user folders unfolded in the sidebar
	sidePress                func(bool)              // keep a pressed sidebar row until release
	side                     sideKeys                // the sidebar arrow keys (sidebar_keys.go)
	draftScroll              kit.ScrollKeeper        // the draft pane's scrolling, as the pane is made anew (by draft)
	outboxScroll             kit.ScrollKeeper        // the outbox's and Scheduled's, as theirs is (by which)
	labelsOpen, accountsOpen bool                    // the sidebar's groups unfolded
	spring                   sidebarSpring           // sidebar groups and folders spring-opened during a mail drag
	sideSum                  sideSum                 // sidebarKey's hash, kept for its buffer

	searchOpen, searched bool
	query                string
	results              []mailItem
	hlQuery              string // the query the results answer: what they highlight
	sf                   searchFilters
	searching            latest // left, its answer is dropped

	reader *reader // the thread or message the route names

	purgeAsk  bool       // Delete in Trash awaits its confirmation
	purgeRows []mailItem // what it deletes permanently

	unsub     core.Unsubscribe // a one-click unsubscribe from unsubID, waiting to be confirmed
	unsubID   int64
	unsubDlg  bool
	unsubbing map[int64]bool // messages whose list-menu unsubscribe is under way

	starredUnread      map[int64]int         // unread starred count by account
	starredUnreadTotal int                   // total unread starred across all accounts
	mailboxUnread      map[int64]int         // unread of each identity shown as a mailbox, by identity (ADR 0052)
	simpleLogin        []core.SimpleLoginBox // the SimpleLogin mailbox's rows, by account then alias (ADR 0053)
	appleRelay         []core.AppleRelayBox  // the Apple relay mailbox's rows, likewise (ADR 0058)

	emptyFolderAsk  bool
	emptyFolderID   int64
	emptyFolderRole string
	emptyFolderAcc  int64

	nameDlg nameDialog                   // asks a new archive's or folder's name
	imports map[int64]context.CancelFunc // the archives importing, and their cancel

	views      []core.SavedView // in sidebar order, with their unread counts
	viewsKnown bool
	viewsOpen  bool             // the sidebar's group unfolded
	viewGroups []viewGroupState // the view shown's groups; p.items holds their rows in order
	viewEdit   *viewEditor      // shown in place of the list and reader
	viewLeave  func()           // asking to give up viewEdit's changes, for this
	viewDelete *core.SavedView  // awaiting its confirmation
	// The dialogs' own: kit.Dialog times its fade by this address, so it must outlive the frame.
	viewLeaveOpen, viewDeleteOpen bool
	viewsCached                   bool   // the last refresh changed nothing they show
	viewRefresh                   func() // stops the timer that rereads an open view

	// The views' counts are read apart from the list, after it lands
	// (viewCounts), so the list never waits for every view to count. A
	// view's own route still reads them in its list run (listViews), before
	// its rows, to see whether it was deleted.
	viewCounts latest
	viewsStale bool // what they show may have changed since their last read started: read them again
	listViews  bool // the list run in flight reads them

	// The folders, outbox and starred counts are read by a list run when
	// countsDue says so; a refresh whose counts wait (App.countsLater) and
	// a view switch with nothing owed leave them, and the run reads the
	// list alone with what was read before.
	countsDue   bool
	countsKnown bool // a list run has read them
	listCounts  bool // the list run in flight reads them
	rowsDue     bool // a refresh whose counts wait: a view's rows are read without the views
	missed      bool // a refresh came while another page showed: the next switch here reads everything

	exec       func(ctx context.Context, op string, ids []int64, from, folder int64) (core.ArchiveUndo, error) // write; tests wrap it
	fetched    func()                                                                                          // tests: runs off the UI thread once a reload has read the list
	avatars    map[string]*listAvatar                                                                          // cached sender avatars for list rows, by normalized address
	avatarsVer uint64                                                                                          // matches a.avatarPolicySavedVer
	// avatarWant are the addresses the rows drawn asked for since the last
	// ContactAvatars call: one call after the frame reads them all.
	avatarWant []string
}

// listAvatar is a sender's avatar once read for the mail list; img is nil
// while it loads or when no image is permitted/available (leaves the initial).
type listAvatar struct {
	img ui.ImageSource
}

type leavingRow struct {
	inflight int    // removing writes currently in flight for this row
	doneAt   uint64 // activeSeq when the latest write finished
}

// restoreFor is how long a mail list made anew follows the row it shows
// again at its top (listSel.topKey).
const restoreFor = 2 * time.Second

// listSel is a list's choice, kept on its items by key.
type listSel struct {
	key *ui.Signal[string] // the row last chosen, "" for none: where Shift extends from
	sel *ui.Set[string]
	// kept is the row last opened: the unread filter still shows it, read
	// now, while it stays open, until another filter is chosen.
	kept string
	// list is the list showing them, for tests; scroll is its scroll, which
	// a list made anew (back from another page) takes up where it was.
	list   *ui.ListElement[mailLine, string]
	scroll *ui.ScrollState
	topKey string // the row at the top of the list that went, to show again
}

// reset chooses nothing. The list holds key and sel: they are made once and
// emptied after.
func (l *listSel) reset() {
	if l.key == nil {
		l.key, l.sel = ui.NewSignal(""), ui.NewSet[string]()
	}
	l.key.Set("")
	l.sel.Clear()
	l.kept = ""
	if l.scroll != nil {
		l.scroll.ScrollTo(0, 0) // another view starts at its top
	}
	l.topKey = ""
}

func (selection *listSel) deselect(rows []mailItem) {
	for _, row := range rows {
		key := row.key()
		selection.sel.Delete(key)
		if selection.key.Peek() == key {
			selection.key.Set("")
		}
	}
}

// key is the row's identity in the list and its choice: thread and message
// IDs are separate sequences.
// threadID is the conversation of the row.
func (it mailItem) threadID() int64 {
	if it.Thread {
		return it.ID
	}
	return it.Msg.ThreadID
}

func (it mailItem) key() string {
	if it.Thread {
		return "t:" + strconv.FormatInt(it.ID, 10)
	}
	return "m:" + strconv.FormatInt(it.ID, 10)
}

func newMailPage(a *App) *mailPage {
	p := &mailPage{a: a, folders: map[int64][]core.Folder{}, accOpen: map[int64]*bool{}, accOpenSeen: map[int64]bool{}, accLabelsOpen: map[int64]*bool{}, folderOpen: map[folderKey]*bool{}, imports: map[int64]context.CancelFunc{}, labelsOpen: true, accountsOpen: true, viewsOpen: true}
	p.main.reset()
	p.found.reset()
	p.exec = p.write
	p.reader = newReader(p)
	return p
}

// ls is the choice of the rows shown.
func (p *mailPage) ls() *listSel {
	if p.searched {
		return &p.found
	}
	return &p.main
}

// write is a batch's call for one account's messages: from is the folder of
// the view it came from (0 for none), folder where archive and inbox put them.
func (p *mailPage) write(ctx context.Context, op string, ids []int64, from, folder int64) (core.ArchiveUndo, error) {
	svc := p.a.svc
	switch op {
	case "read":
		return core.ArchiveUndo{}, svc.SetFlags(ctx, ids, []string{`\Seen`}, nil)
	case "unread":
		return core.ArchiveUndo{}, svc.SetFlags(ctx, ids, nil, []string{`\Seen`})
	case "star":
		return core.ArchiveUndo{}, svc.SetFlags(ctx, ids, []string{`\Flagged`}, nil)
	case "unstar":
		return core.ArchiveUndo{}, svc.SetFlags(ctx, ids, nil, []string{`\Flagged`})
	case "archive":
		return svc.ArchiveMessages(ctx, ids, folder)
	case "delete":
		return core.ArchiveUndo{}, svc.Delete(ctx, ids)
	case "junk":
		return core.ArchiveUndo{}, svc.MoveToRole(ctx, ids, "junk")
	case "inbox", "move":
		return core.ArchiveUndo{}, svc.MoveFrom(ctx, ids, from, folder)
	case "purge":
		return core.ArchiveUndo{}, svc.DeleteForever(ctx, ids)
	}
	return core.ArchiveUndo{}, fmt.Errorf("unknown mail action %q", op)
}

func (p *mailPage) refresh(dirty []events.Event) {
	cached := viewUnchanged(dirty)
	p.countsDue = true
	if a := p.a; (a.loads.loading || a.loadAgain) && p.shownView() == p.view {
		// App.refresh has just asked for a load: the list reads with what it
		// reads, once it lands (App.load). Another view does not wait.
		p.reloadLater(cached)
		p.waitLoad = true
	} else {
		p.viewsCached = cached
		p.reload()
	}
	p.reader.sync(true)
}

// shownView is the view the list is to show: the route's, or the one shown
// while a draft is open.
func (p *mailPage) shownView() core.View {
	if p.a.route.Page != PageMail {
		return p.view // a draft open: the list stays as it was
	}
	return p.a.route.View
}

// reload re-reads the folders, the outbox and the list. In the same view it
// re-queries the range already loaded (everything, when all was loaded);
// in a new one it starts again with the first page. The views' counts are
// read again after the list, unless the last refresh changed nothing they
// show.
func (p *mailPage) reload() {
	hint := p.viewsCached
	p.viewsCached = false
	p.countsDue = true
	p.reloadList(hint)
}

// refreshList is refresh for mail events whose counts wait (App.countsLater):
// the list is read again as at every refresh, a view's rows without the
// views; the views, folders, outbox and starred counts stay as they were.
func (p *mailPage) refreshList() {
	p.rowsDue = true // also for the reload that waits: a view's rows changed
	if !p.waitLoad { // else a reload waits for the load in flight, and reads the list
		p.reloadList(true)
	}
	p.reader.sync(true)
}

// switchView follows a route change. A saved view's switch reads the views
// at once (it may be gone; its counts show beside it), as does the outbox's,
// whose list is the outbox; another view reads its list alone when the
// counts are as new as the last mail change (none owed): they are the same
// in every view.
func (p *mailPage) switchView() {
	v := p.shownView()
	_, viewList := savedViewOf(v)
	_, known := p.folder(v.FolderID) // a folder the list has not read (one a sync made since): its role and counts come with the folders
	fresh := p.countsKnown && p.viewsKnown && !p.missed && !p.a.countsOwed && !viewList && v.Unified != "outbox" && v.Unified != "scheduled" && (v.FolderID == 0 || known)
	p.missed = false
	if !fresh {
		p.refresh(nil)
		return
	}
	p.reloadList(true)
	p.reader.sync(true)
}

// reloadLater notes a reload that waits for a read in flight: the views are
// marked to read again unless cached says the change leaves them as they
// are. A search reruns at once, as it did before the wait.
func (p *mailPage) reloadLater(cached bool) {
	if !cached || !p.viewsKnown && !p.viewsPending() {
		p.viewsStale = true
	}
	if p.searched {
		p.search()
	}
}

// viewsPending reports whether a read of the views is in flight or due.
func (p *mailPage) viewsPending() bool {
	return p.viewsStale || p.viewCounts.loading || p.listViews
}

// reloadList is reload; cached says the changes since the last read leave
// the views' counts as they were. In the same view it reads one list at a
// time: a reload while one is read runs once that lands.
func (p *mailPage) reloadList(cached bool) {
	a := p.a
	v := p.shownView()
	reset := v != p.view
	if !reset && p.list.loading {
		p.listAgain = true
		p.countsDue = p.countsDue || a.fresh != nil // a load just landed: the reload after reads what it read
		p.reloadLater(cached)
		return
	}
	p.listAgain = false
	if p.list.loading {
		// A switch: Run below drops the run in flight, so what it was to
		// read is owed again, or the counts and views stay as they were
		// before it with nothing left to read them.
		p.countsDue = p.countsDue || p.listCounts
		p.viewsStale = p.viewsStale || p.listViews
	}
	snap := a.fresh // what the App's load read in this refresh, if it just landed
	if snap == nil || !a.loadAgain {
		p.waitLoad = false // this read is as new as the refresh that waits
	}
	want, toEnd := len(p.items), p.cursor == "" && len(p.items) > 0
	savedViewID, viewList := savedViewOf(v)
	if !cached || reset && viewList || !p.viewsKnown && !p.viewsPending() {
		p.viewsStale = true
	}
	counts := p.countsDue || !p.countsKnown || snap != nil
	rows := viewList && p.rowsDue
	p.countsDue, p.rowsDue = false, false
	// What a run without the counts reads with.
	cachedFolders, st := maps.Clone(p.folders), a.settings
	var sendable []int64 // the accounts whose drafts count: archives send nothing
	for _, acc := range a.accounts {
		if !isArchive(acc) {
			sendable = append(sendable, acc.ID)
		}
	}
	readViews := viewList && p.viewsStale // a view's rows wait for the views: it may be gone
	if readViews {
		p.viewCounts.Stop()
		p.viewsStale = false
	}
	p.listViews, p.listCounts = readViews, counts
	var viewWant map[string]int
	if !reset {
		viewWant = p.viewsKnownCounts()
	}
	if reset {
		p.view, p.items, p.cursor, p.stalled = v, nil, "", false
		p.listLanded = false
		p.viewGroups = nil
		p.clearLeaving()
		p.stopOlder()
		p.main.reset()
		p.closeSearch()
		p.draftSel = 0
		p.serverDraftSel = 0
		p.sending.ask = false // a warnings dialog does not outlive its view
		want, toEnd = 0, false
	}
	if p.searched {
		p.search()
	}
	p.reloadSeq++
	seq := p.reloadSeq
	hook := p.fetched
	var (
		folders      = map[int64][]core.Folder{}
		starredByAcc = map[int64]int{}
		starredTotal int
		mailboxes    map[int64]int
		slBoxes      []core.SimpleLoginBox
		arBoxes      []core.AppleRelayBox
		outbox       []outboxEntry
		scheduled    []outboxEntry
		drafts       []core.Draft
		serverDrafts []core.MessageSummary
		draftCount   int
		items        []mailItem
		cursor       string
		threads      bool
		saved        []core.SavedView
		viewGroups   []viewGroupState
	)
	p.list.Run(a, func(ctx context.Context) error {
		var accs []core.Account
		var err error
		switch {
		case !counts:
			folders = cachedFolders
		case snap != nil:
			accs = snap.accounts
		default:
			if accs, err = a.svc.ListAccounts(ctx); err != nil {
				return err
			}
		}
		for _, acc := range accs {
			if snap != nil {
				folders[acc.ID] = snap.folders[acc.ID]
			} else if folders[acc.ID], err = a.svc.ListFolders(ctx, acc.ID); err != nil {
				return err
			}
			ob, err := a.svc.ListOutbox(ctx, acc.ID)
			if err != nil {
				return err
			}
			for _, it := range ob {
				if isScheduled(it) {
					scheduled = append(scheduled, outboxEntry{it, cmp.Or(acc.Alias, acc.Email)})
				} else {
					outbox = append(outbox, outboxEntry{it, cmp.Or(acc.Alias, acc.Email)})
				}
			}
		}
		if counts {
			if starredByAcc, starredTotal, err = a.svc.StarredCounts(ctx); err != nil {
				return err
			}
			byAcc, err := a.svc.DraftCounts(ctx)
			if err != nil {
				return err
			}
			sendable = nil // archives send nothing: their drafts are not counted
			for _, acc := range accs {
				if !isArchive(acc) {
					sendable = append(sendable, acc.ID)
					draftCount += byAcc[acc.ID]
				}
			}
			if snap != nil {
				st = snap.settings
			} else if st, err = a.svc.GetSettings(ctx); err != nil {
				return err
			}
			if mailboxes, err = a.svc.MailboxUnread(ctx); err != nil {
				return err
			}
			if slBoxes, err = a.svc.SimpleLoginMailboxes(ctx); err != nil {
				return err
			}
			if arBoxes, err = a.svc.AppleRelayMailboxes(ctx); err != nil {
				return err
			}
		}
		threads = st.ThreadView
		if readViews {
			if saved, err = a.svc.SavedViews(ctx); err != nil {
				return err
			}
		}
		draftsAcc, isDrafts := draftsOf(folders, v)
		switch {
		case v.Unified == "outbox" || v.Unified == "scheduled" || v == (core.View{}):
		case viewList && readViews && !slices.ContainsFunc(saved, func(b core.SavedView) bool { return b.ID == savedViewID }): // deleted: viewsLoaded leaves it
		case viewList && !readViews && !rows: // nothing a view shows changed: its rows stay
		case viewList:
			items, viewGroups, err = fetchView(ctx, a.svc, savedViewID, viewWant)
		case isDrafts:
			ids := []int64{draftsAcc}
			if v == allDrafts {
				ids = sendable
			}
			for _, id := range ids {
				if drafts, err = listDrafts(ctx, a.svc, id, drafts); err != nil {
					break
				}
			}
			slices.SortStableFunc(drafts, func(x, y core.Draft) int { // as ListDrafts orders one account's
				return cmp.Or(y.UpdatedAt.Compare(x.UpdatedAt), cmp.Compare(y.ID, x.ID))
			})
			for i := range drafts { // shown, never saved: signature images as data: (richtext's only kind)
				if err == nil {
					drafts[i].HTML, err = a.svc.InlineSignatureImages(ctx, drafts[i].HTML)
				}
			}
			for _, id := range ids {
				if err != nil {
					break
				}
				for _, f := range folders[id] {
					if f.Role == "drafts" && f.ID != 0 {
						page, perr := a.svc.ListMessages(ctx, core.View{FolderID: f.ID}, "", 200)
						if perr != nil {
							err = perr
							break
						}
						serverDrafts = append(serverDrafts, page.Items...)
						break
					}
				}
			}
			slices.SortStableFunc(serverDrafts, func(x, y core.MessageSummary) int {
				return cmp.Or(y.Date.Compare(x.Date), cmp.Compare(y.ID, x.ID))
			})
		default:
			items, cursor, err = fetchItems(ctx, a.svc, v, threads, "", want, toEnd)
		}
		if hook != nil {
			hook()
		}
		return err
	}, func(err error) {
		p.listViews, p.listCounts = false, false
		if err != nil {
			if readViews {
				p.viewsStale = true // the next reload reads them again
			}
			p.countsDue = p.countsDue || counts
			p.rowsDue = p.rowsDue || rows
			a.toastErr(err)
			p.listDone()
			return
		}
		if threads != p.threads {
			p.main.reset() // thread IDs and message IDs do not mix
			p.clearLeaving()
		}
		p.folders, p.drafts, p.serverDrafts, p.threads = folders, drafts, serverDrafts, threads
		if counts {
			p.outbox, p.scheduled = outbox, scheduled
			p.draftCount = draftCount
			p.starredUnread, p.starredUnreadTotal = starredByAcc, starredTotal
			p.mailboxUnread = mailboxes
			p.simpleLogin = slBoxes
			p.appleRelay = arBoxes
			p.countsKnown = true
		}
		if viewList && !readViews && !rows {
			items, viewGroups, cursor = p.items, p.viewGroups, ""
		}
		p.items, p.cursor, p.stalled = items, cursor, false
		if !p.searched && !(viewList && !readViews && !rows) {
			p.pruneLeaving(seq, p.items)
			p.advanced = nil
		}
		p.viewGroups = viewGroups
		p.listLanded = true
		if readViews {
			p.views, p.viewsKnown = saved, true
			p.viewsLoaded()
		}
		p.setDrafts()
		p.keepViewFresh()
		p.listDone()
	})
}

// listDone follows every list read that lands (a reload, a page): a reload
// that came meanwhile runs now, and the views' counts are read once the
// list shows.
func (p *mailPage) listDone() {
	if p.listAgain {
		p.listAgain = false
		if a := p.a; a.loads.loading || a.loadAgain {
			p.waitLoad = true // it reads with what the load in flight reads
		} else {
			p.reloadList(true) // reloadLater marked the views if they need it
		}
	}
	p.readViews()
}

// readViews reads the views with their counts, apart from the list and
// after it, when they may have changed: one read at a time, and one more
// if a change came while it read.
func (p *mailPage) readViews() {
	if !p.viewsStale || p.viewCounts.loading || p.listViews || !p.listLanded || p.waitLoad { // waitLoad: the waiting reload reads them with a view's rows
		return
	}
	a := p.a
	p.viewsStale = false
	var saved []core.SavedView
	p.viewCounts.Run(a, func(ctx context.Context) (err error) {
		saved, err = a.svc.SavedViews(ctx)
		return err
	}, func(err error) {
		if err != nil {
			p.viewsStale = true // the next list that lands reads them again
			a.toastErr(err)
			return
		}
		p.views, p.viewsKnown = saved, true
		p.viewsLoaded()
		p.readViews()
	})
}

// keepViewFresh rereads an open view in a while, if nothing does sooner:
// its 等待回复 changes with time alone.
func (p *mailPage) keepViewFresh() {
	if p.viewRefresh != nil {
		p.viewRefresh()
		p.viewRefresh = nil
	}
	if p.savedViewID() != 0 {
		now := p.a.clock.Now()
		y, m, d := now.Date()
		midnight := time.Date(y, m, d+1, 0, 0, 1, 0, now.Location()) // 今天 turns over
		p.viewRefresh = p.a.after(min(viewRefreshEvery, midnight.Sub(now)), func() {
			p.viewRefresh = nil
			if p.savedViewID() != 0 {
				p.reload()
			}
		})
	}
}

// fetchItems reads pages from cursor until it has want items, or to the end
// with toEnd; at least one page. Items are unique by ID.
func fetchItems(ctx context.Context, svc Service, v core.View, threads bool, cursor string, want int, toEnd bool) ([]mailItem, string, error) {
	var out []mailItem
	seen := map[int64]bool{}
	for {
		limit := maxPage
		if !toEnd {
			limit = min(maxPage, max(pageSize, want-len(out)))
		}
		var page []mailItem
		if threads {
			tp, err := svc.ListThreads(ctx, v, cursor, limit)
			if err != nil {
				return nil, "", err
			}
			for _, t := range tp.Items {
				page = append(page, threadItem(t))
			}
			cursor = tp.NextCursor
		} else {
			mp, err := svc.ListMessages(ctx, v, cursor, limit)
			if err != nil {
				return nil, "", err
			}
			for _, m := range mp.Items {
				page = append(page, messageItem(m))
			}
			cursor = mp.NextCursor
		}
		for _, it := range page {
			if !seen[it.ID] {
				seen[it.ID] = true
				out = append(out, it)
			}
		}
		if cursor == "" || !toEnd && len(out) >= want {
			return out, cursor, withLabels(ctx, svc, out)
		}
	}
}

// loadMore appends the next page, unless one is loading already, and reports
// whether it started a read.
func (p *mailPage) loadMore() bool {
	if p.savedViewID() != 0 {
		return false // each group loads on its own: viewLoadVisible
	}
	if p.list.loading || p.stalled || p.cursor == "" || p.searched {
		return false
	}
	a := p.a
	v, threads, cursor := p.view, p.threads, p.cursor
	var got []mailItem
	var next string
	p.list.Run(a, func(ctx context.Context) (err error) {
		got, next, err = fetchItems(ctx, a.svc, v, threads, cursor, pageSize, false)
		return err
	}, func(err error) {
		defer p.listDone()
		if err != nil {
			p.stalled = true
			a.toastErr(err)
			return
		}
		have := map[int64]bool{}
		for _, it := range p.items {
			have[it.ID] = true
		}
		for _, it := range got {
			if !have[it.ID] {
				p.items = append(p.items, it)
			}
		}
		p.cursor = next
	})
	return true
}

// visibleBase are the rows of the active list before hiding rows optimistically
// removed by in-flight writes.
func (p *mailPage) visibleBase() []mailItem {
	switch {
	case p.searched:
		return p.results
	case p.filter == 0 || p.savedViewID() != 0: // a view says what it is about in its groups
		return p.items
	}
	open := p.openKey()
	return slices.DeleteFunc(slices.Clone(p.items), func(it mailItem) bool {
		return it.Unread == 0 && (it.key() != open || it.key() != p.main.kept)
	})
}

// openKey is the key of the row the reader shows, "" for none.
func (p *mailPage) openKey() string {
	switch rt := p.a.route; {
	case rt.ThreadID == 0:
		return ""
	case rt.MessageID != 0:
		return mailItem{ID: rt.MessageID}.key()
	default:
		return mailItem{ID: rt.ThreadID, Thread: true}.key()
	}
}

// shown are the rows the list shows: the search's results, or the items,
// only unread ones under the unread filter, excluding rows optimistically hidden
// while a removing write is in flight.
func (p *mailPage) shown() []mailItem {
	rows := p.visibleBase()
	if len(p.leaving) == 0 {
		return rows
	}
	return slices.DeleteFunc(slices.Clone(rows), func(it mailItem) bool { return p.leaving[it.key()] != nil })
}

func (p *mailPage) clearLeaving() {
	p.leaving = nil
	p.advanced = nil
	p.leavingGen++
}

func (p *mailPage) activeSeq() uint64 {
	if p.searched {
		return p.searchSeq
	}
	return p.reloadSeq
}

func (p *mailPage) isAllMailAccount(accID int64) bool {
	acc, ok := p.a.accountByID(accID)
	if !ok {
		return false
	}
	if acc.Features != nil {
		return acc.Features[backend.FeatureAllMail].Level == backend.LevelSupported
	}
	return acc.Provider == "gmail"
}

// leavesView reports whether op removes acted rows from the currently shown view.
func (p *mailPage) leavesView(op string) bool {
	if op == "purge" {
		return true
	}
	if p.searched {
		return false
	}
	if p.view.FolderID != 0 {
		role := p.currentFolderRole()
		switch op {
		case "delete":
			return role != "trash"
		case "junk":
			return role != "junk"
		case "archive":
			if role == "archive" {
				return false
			}
			// On Gmail / All-Mail accounts, archiving only strips INBOX and leaves
			// messages in custom folders, Sent, Trash, and Junk.
			if role != "inbox" && p.isAllMailAccount(p.accountOf(p.view.FolderID)) {
				return false
			}
			return true
		case "inbox":
			return role != "inbox"
		}
		return false
	}
	if p.view.Unified == "inbox" {
		return op == "delete" || op == "junk" || op == "archive"
	}
	if p.view.LabelID != 0 || p.savedViewID() != 0 {
		return op == "delete" || op == "junk"
	}
	return false
}

func (p *mailPage) markLeaving(rows []mailItem) []string {
	if len(rows) == 0 {
		return nil
	}
	base := p.visibleBase()
	present := make(map[string]bool, len(base))
	for _, it := range base {
		present[it.key()] = true
	}
	var keys []string
	seen := map[string]bool{}
	for _, it := range rows {
		k := it.key()
		if !present[k] || seen[k] {
			continue
		}
		seen[k] = true
		keys = append(keys, k)
		if p.leaving == nil {
			p.leaving = map[string]*leavingRow{}
		}
		e := p.leaving[k]
		if e == nil {
			e = &leavingRow{}
			p.leaving[k] = e
		}
		e.inflight++
	}
	return keys
}

func (p *mailPage) finishLeaving(keys []string, ok bool, startSeq uint64) {
	if len(keys) == 0 {
		return
	}
	base := p.visibleBase()
	present := make(map[string]bool, len(base))
	for _, it := range base {
		present[it.key()] = true
	}
	seq := p.activeSeq()
	needsReload := false
	for _, k := range keys {
		e := p.leaving[k]
		if e == nil {
			continue
		}
		e.inflight--
		if !ok {
			if e.inflight <= 0 {
				delete(p.leaving, k)
				delete(p.advanced, k)
			}
			continue
		}
		if e.inflight <= 0 && !present[k] {
			delete(p.leaving, k)
			continue
		}
		if seq > e.doneAt {
			e.doneAt = seq
		}
		if e.inflight <= 0 && seq > startSeq {
			needsReload = true
		}
	}
	if needsReload {
		pendingMailRefresh := p.a.refreshStop != nil && p.a.route.Page == PageMail &&
			slices.ContainsFunc(p.a.dirty, func(ev events.Event) bool { return ev.Type == events.MessagesChanged })
		if !pendingMailRefresh {
			if p.searched {
				p.search()
			} else {
				p.reload()
			}
		}
	}
}

func (p *mailPage) pruneLeaving(seq uint64, rows []mailItem) {
	if len(p.leaving) == 0 {
		return
	}
	present := make(map[string]bool, len(rows))
	for _, it := range rows {
		present[it.key()] = true
	}
	for k, e := range p.leaving {
		if e.inflight <= 0 && (seq > e.doneAt || !present[k]) {
			delete(p.leaving, k)
		}
	}
}

// open shows rows[i] in the reader. Choosing a row is not navigation: the
// route changes in place.
func (p *mailPage) open(rows []mailItem, i int) {
	if i < 0 || i >= len(rows) {
		return
	}
	it, r := rows[i], &p.a.route
	p.main.kept = it.key()
	if it.Thread {
		r.ThreadID, r.MessageID = it.ID, 0
	} else {
		r.ThreadID, r.MessageID = it.Msg.ThreadID, it.ID
	}
	p.reader.sync(false)
}

// advance moves the reader off gone, rows leaving the view, when it shows one
// of them: to the row after them, else the one before, and it closes with no
// row left, or when what it shows is not in the list.
func (p *mailPage) advance(gone []mailItem) {
	rt := &p.a.route
	open := p.openKey()
	if open == "" || !slices.ContainsFunc(gone, func(g mailItem) bool { return g.key() == open }) {
		return
	}
	if p.advanced == nil {
		p.advanced = map[string]bool{}
	}
	for _, g := range gone {
		p.advanced[g.key()] = true
	}
	skip := func(it mailItem) bool {
		k := it.key()
		return p.advanced[k] || p.leaving[k] != nil
	}
	base := p.visibleBase()
	at := slices.IndexFunc(base, func(it mailItem) bool { return it.key() == open })
	next := -1
	for i := at + 1; at >= 0 && i < len(base) && next < 0; i++ {
		if !skip(base[i]) {
			next = i
		}
	}
	for i := at - 1; i >= 0 && next < 0; i-- {
		if !skip(base[i]) {
			next = i
		}
	}
	if next < 0 {
		rt.ThreadID, rt.MessageID = 0, 0
		p.reader.sync(false)
		return
	}
	nextKey := base[next].key()
	rows := p.shown()
	nextRow := slices.IndexFunc(rows, func(it mailItem) bool { return it.key() == nextKey }) // never -1: skip excludes leaving rows
	// Chosen as a click chooses it: the list keeps cur on a row its selection holds.
	l := p.ls()
	l.sel.Replace(nextKey)
	l.key.Set(nextKey)
	p.open(rows, nextRow)
}

// chosen are the rows chosen, or the one open when none is.
func (p *mailPage) chosen(rows []mailItem) []mailItem {
	l := p.ls()
	var out []mailItem
	for _, it := range rows {
		if l.sel.PeekHas(it.key()) {
			out = append(out, it)
		}
	}
	if i := rowIndex(rows, l.key.Peek()); len(out) == 0 && i >= 0 {
		out = append(out, rows[i])
	}
	return out
}

func (p *mailPage) folder(id int64) (core.Folder, bool) { return findFolder(p.folders, id) }

// currentFolderRole returns the role of the folder currently shown (inbox, archive, junk, trash), or "".
func (p *mailPage) currentFolderRole() string {
	if p.view.Unified == "inbox" {
		return "inbox"
	}
	if f, ok := p.folder(p.view.FolderID); ok {
		return f.Role
	}
	return ""
}

// doAct does a row action to target, as a menu item or a key asks.
func (p *mailPage) doAct(act string, target []mailItem) {
	p.batch(act, target)
	if removes(act) && !p.purgeAsk {
		p.advance(target)
	}
}

func removes(op string) bool {
	return op == "archive" || op == "delete" || op == "junk" || op == "inbox" || op == "move" || op == "purge"
}

// purgeDialog confirms Delete in Trash, which deletes permanently.
func (p *mailPage) purgeDialog() {
	if !p.purgeAsk {
		return
	}
	desc := i18n.T("mail.purge.desc")
	if slices.ContainsFunc(p.purgeRows, func(it mailItem) bool { return p.a.isArchiveID(p.accountOf(it.Msg.FolderID)) }) {
		desc = i18n.T("mail.archive.purge.desc") // no server copy, no undo
	}
	kit.Dialog(live.Sig(&p.purgeAsk), i18n.T("mail.purge.title"),
		kit.DialogOpts{Size: kit.DialogSm, Alert: true, Desc: desc, Close: i18n.T("common.close")}, nil, func() {
			kit.Button(i18n.T("common.cancel"), kit.ButtonOpts{Variant: kit.Outline}).OnClick(func() { defer live.Bump(); p.purgeAsk = false })
			kit.Button(i18n.T("mail.purge.confirm"), kit.ButtonOpts{Variant: kit.Ghost, Tone: kit.ToneDanger}).OnClick(func() {
				defer live.Bump()
				p.purgeAsk = false
				p.batch("purge", p.purgeRows)
				p.advance(p.purgeRows)
			})
		})
}

// unsubscribeDialog confirms a one-click unsubscribe started from the mail list menu.
func (p *mailPage) unsubscribeDialog() {
	if !p.unsubDlg {
		return
	}
	id, u := p.unsubID, p.unsub
	unsubscribeDialog(&p.unsubDlg, u, func() { p.sendUnsubscribe(id, u) })
}

// unsubscribeMsgID returns the message ID to unsubscribe from for row it, or 0
// when it has no usable List-Unsubscribe header or lives in Junk/Sent/Drafts/archive.
func (p *mailPage) unsubscribeMsgID(it mailItem) int64 {
	if !it.Thread {
		if f, ok := p.folder(it.Msg.FolderID); ok && (f.Role == "junk" || f.Role == "sent" || f.Role == "drafts") {
			return 0
		}
		for _, fid := range it.Msg.FolderIDs {
			if f, ok := p.folder(fid); ok && f.Role == "junk" {
				return 0
			}
		}
	}
	if !p.searched {
		if role := p.currentFolderRole(); role == "junk" || role == "sent" || role == "drafts" {
			return 0
		}
	}
	acc := it.AccountID
	if acc == 0 && it.Msg.FolderID != 0 {
		acc = p.accountOf(it.Msg.FolderID)
	}
	if acc != 0 && p.a.isArchiveID(acc) {
		return 0
	}
	id := it.UnsubMsgID
	if id == 0 && p.reader.loaded && p.reader.key[0] != 0 {
		if (it.Thread && p.reader.key[1] == 0 && it.ID == p.reader.key[0]) || (!it.Thread && it.ID == p.reader.key[1]) {
			id = p.reader.unsubMessage()
		}
	}
	return id
}

func (p *mailPage) isUnsubscribing(id int64) bool {
	if p.unsubbing[id] {
		return true
	}
	if b := p.reader.bodies[id]; b != nil && b.unsubbing {
		return true
	}
	return false
}

// unsubscribe unsubscribes from message id by its headers, matching the reader
// and contacts page: one-click asks first, a web page opens after link
// confirmation, and a mailto opens a draft.
func (p *mailPage) unsubscribe(id int64) {
	if id == 0 || p.isUnsubscribing(id) {
		return
	}
	if p.unsubbing == nil {
		p.unsubbing = map[int64]bool{}
	}
	p.unsubbing[id] = true
	a := p.a
	var u core.Unsubscribe
	a.do(func(ctx context.Context) (err error) {
		u, err = a.svc.UnsubscribeMethod(ctx, id)
		return err
	}, func(err error) {
		delete(p.unsubbing, id)
		switch {
		case err != nil:
			a.toastErr(err)
		case u.Method == core.UnsubscribeOneClick:
			p.unsub, p.unsubID, p.unsubDlg = u, id, true
		case u.Method == core.UnsubscribeWeb:
			a.openLink(u.URL)
		case u.Method == core.UnsubscribeMail:
			p.sendUnsubscribe(id, u)
		default:
			a.toastErr(core.ErrNoUnsubscribe)
		}
	})
}

func (p *mailPage) sendUnsubscribe(id int64, u core.Unsubscribe) {
	if p.isUnsubscribing(id) {
		return
	}
	if p.unsubbing == nil {
		p.unsubbing = map[int64]bool{}
	}
	p.unsubbing[id] = true
	a := p.a
	var res core.UnsubscribeResult
	a.do(func(ctx context.Context) (err error) {
		res, err = a.svc.Unsubscribe(ctx, id)
		return err
	}, func(err error) {
		delete(p.unsubbing, id)
		a.unsubscribed(u, res, err)
	})
}

// localDrafts is the drafts entry of an account whose server has no drafts
// folder: drafts are local, so every account has one.
func localDrafts(acc int64) core.View {
	return core.View{Unified: "drafts:" + strconv.FormatInt(acc, 10)}
}

// allDrafts lists the drafts of every account but archives, newest first.
var allDrafts = core.View{Unified: "drafts"}

// accountStarred is the starred view of an account.
func accountStarred(acc int64) core.View {
	return core.View{Unified: "starred:" + strconv.FormatInt(acc, 10)}
}

// sentHides is whether folder, by role, is a Sent folder that does not list
// m: a list's mail through the user's address that is in an inbox too
// (core.MessageSummary.ListMail, ADR 0052). An action from Sent leaves it.
func sentHides(m core.MessageSummary, folder int64, role map[int64]string) bool {
	return m.ListMail && role[folder] == "sent" && slices.ContainsFunc(m.FolderIDs, func(f int64) bool { return role[f] == "inbox" })
}

// identityOf returns the identity whose mailbox v lists (core.IdentityView).
func identityOf(v core.View) (int64, bool) {
	if id, ok := strings.CutPrefix(v.Unified, "identity:"); ok && v.FolderID == 0 && v.LabelID == 0 {
		n, err := strconv.ParseInt(id, 10, 64)
		return n, err == nil
	}
	return 0, false
}

// simpleLoginOf returns the account and alias ("" all) whose SimpleLogin
// mailbox v lists (core.SimpleLoginView).
func simpleLoginOf(v core.View) (int64, string, bool) {
	rest, ok := strings.CutPrefix(v.Unified, "simplelogin:")
	if !ok || v.FolderID != 0 || v.LabelID != 0 {
		return 0, "", false
	}
	acc, alias, _ := strings.Cut(rest, ":")
	n, err := strconv.ParseInt(acc, 10, 64)
	return n, alias, err == nil
}

// simpleLoginBox is the sidebar row of account's SimpleLogin mailbox
// (alias "" the whole).
func (p *mailPage) simpleLoginBox(account int64, alias string) (core.SimpleLoginBox, bool) {
	for _, b := range p.simpleLogin {
		if b.AccountID == account && b.Alias == alias {
			return b, true
		}
	}
	return core.SimpleLoginBox{}, false
}

// starredOf returns the account whose starred messages v lists.
func starredOf(v core.View) (int64, bool) {
	if id, ok := strings.CutPrefix(v.Unified, "starred:"); ok {
		n, err := strconv.ParseInt(id, 10, 64)
		return n, err == nil
	}
	return 0, false
}

// draftsOf returns the account whose drafts v lists: a drafts-role folder's,
// or a localDrafts entry's; 0 for allDrafts.
func draftsOf(folders map[int64][]core.Folder, v core.View) (int64, bool) {
	if v == allDrafts {
		return 0, true
	}
	if id, ok := strings.CutPrefix(v.Unified, "drafts:"); ok {
		n, err := strconv.ParseInt(id, 10, 64)
		return n, err == nil
	}
	f, ok := findFolder(folders, v.FolderID)
	return f.AccountID, ok && f.Role == "drafts"
}

// viewAccount is the account a view belongs to; 0 for a unified view.
func (p *mailPage) viewAccount(v core.View) int64 {
	if acc, ok := draftsOf(p.folders, v); ok {
		return acc
	}
	if acc, ok := starredOf(v); ok {
		return acc
	}
	if id, ok := identityOf(v); ok {
		i, _ := p.a.identity(id)
		return i.AccountID
	}
	if acc, _, ok := simpleLoginOf(v); ok {
		return acc
	}
	if acc, _, ok := appleRelayOf(v); ok {
		return acc
	}
	if v.AccountID != 0 {
		return v.AccountID
	}
	f, _ := p.folder(v.FolderID)
	return f.AccountID
}

func findFolder(folders map[int64][]core.Folder, id int64) (core.Folder, bool) {
	for _, fs := range folders {
		for _, f := range fs {
			if f.ID == id {
				return f, true
			}
		}
	}
	return core.Folder{}, false
}

// inboxCounts is the unified inbox's total and unread message counts across
// every account's inbox folder, including MailboxUnread (ADR 0052). ok is
// false when no inbox folder has loaded yet.
func (p *mailPage) inboxCounts() (total, unread int, ok bool) {
	for _, fs := range p.folders {
		for _, f := range fs {
			if f.Role == "inbox" {
				total += f.Total
				unread += f.Unread + f.MailboxUnread
				ok = true
			}
		}
	}
	return total, unread, ok
}

// inboxUnread is the unified inbox's unread: every inbox's, and the
// mailboxes of identities whose mail left their account's inbox (Mailbox
// only), which the unified inbox keeps (ADR 0052).
func (p *mailPage) inboxUnread() int {
	_, unread, _ := p.inboxCounts()
	return unread
}

// viewUnread is the unread mail a view counts: what 全部已读 would mark read.
// ok is false for a view that does not count mail that way: the outbox, a
// saved view or label no longer there, and a folder of drafts, sent mail, junk
// or trash, whose sidebar menus offer no 全部已读 either.
func (p *mailPage) viewUnread(v core.View) (n int, ok bool) {
	if id, saved := savedViewOf(v); saved {
		b, found := p.savedView(id)
		return b.Unread, found
	}
	if v.LabelID != 0 {
		if v.AccountID != 0 {
			return p.accountLabelUnread(v.AccountID, v.LabelID), true
		}
		l, found := p.a.label(v.LabelID)
		return l.Unread, found
	}
	if acc, ok := starredOf(v); ok {
		return p.starredUnread[acc], true
	}
	if id, ok := identityOf(v); ok {
		_, found := p.a.identity(id)
		return p.mailboxUnread[id], found
	}
	if acc, alias, ok := simpleLoginOf(v); ok {
		b, found := p.simpleLoginBox(acc, alias)
		return b.Unread, found
	}
	if acc, alias, ok := appleRelayOf(v); ok {
		b, found := p.appleRelayBox(acc, alias)
		return b.Unread, found
	}
	switch {
	case v.Unified == "inbox":
		return p.inboxUnread(), true
	case v.Unified == "starred":
		return p.starredUnreadTotal, true
	case v.Unified == "" && v.FolderID != 0:
		if f, found := p.folder(v.FolderID); found && !slices.Contains([]string{"drafts", "sent", "junk", "trash"}, f.Role) {
			return f.Unread, true
		}
	}
	return 0, false
}

// viewReadMenu is the view's 全部已读 entry, in the menu of the space that is
// no mail row: the list's own, and the day's heading above the rows.
func (p *mailPage) viewReadMenu(m *ui.Menu) {
	n, ok := p.viewUnread(p.view)
	if !ok {
		return
	}
	m.Item(i18n.T("mail.mark_all_read")).Icon(menuIcon("check")).Disabled(n == 0).OnClick(func() {
		defer live.Bump()
		p.markViewAsRead(p.view)
	})
}

func unreadSub(n int) string {
	if n == 0 {
		return ""
	}
	return i18n.Tf("mail.unread_count", n)
}

func mailSub(parts ...string) string {
	var out []string
	for _, s := range parts {
		if s != "" {
			out = append(out, s)
		}
	}
	return strings.Join(out, " · ")
}

func withSelected(base string, selected int) string {
	if selected < 2 {
		return base
	}
	return mailSub(base, i18n.Tf("mail.selected_count", selected))
}

func folderSub(total, unread, selected int) string {
	return withSelected(mailSub(i18n.Tf("mail.message_count", total), unreadSub(unread)), selected)
}

// selectedCount is the number of visible list rows currently multi-selected,
// or 0 when fewer than 2 rows are selected (a single open row is not shown).
// It reads ls().sel.Keys() so reactive title subtitles update on click changes.
func (p *mailPage) selectedCount() int {
	if p.viewEdit != nil || p.listPane() != "" {
		return 0
	}
	l := p.ls()
	if l.sel == nil || len(l.sel.Keys()) < 2 {
		return 0
	}
	n := 0
	for _, it := range p.shown() {
		if l.sel.PeekHas(it.key()) {
			n++
		}
	}
	if n < 2 {
		return 0
	}
	return n
}

// folderTotalExact reports whether Folder.Total matches the folder's list
// view. ListFolders counts all shown locations in O(1) without scanning read
// history (ADR 0052), so an account inbox with MailboxOnly rules or a Sent
// folder on an account with identities can hold hidden mail that Total counts.
func (p *mailPage) folderTotalExact(f core.Folder) bool {
	switch f.Role {
	case "inbox":
		if p.a.sl.state.Mailbox == core.MailboxOnly || p.a.appleRelay.Mailbox == core.MailboxOnly {
			return false
		}
		return !slices.ContainsFunc(p.a.identities, func(i core.Identity) bool {
			return i.AccountID == f.AccountID && i.Mailbox == core.MailboxOnly
		})
	case "sent":
		return !slices.ContainsFunc(p.a.identities, func(i core.Identity) bool {
			return i.AccountID == f.AccountID
		})
	default:
		return true
	}
}

// hasUnread reports whether the current view's metadata counts unread mail
// (matching the pre-total-count Title() subtitle semantics for pagingUnread).
func (p *mailPage) hasUnread() bool {
	v := p.a.route.View
	if id, ok := savedViewOf(v); ok {
		_, found := p.savedView(id)
		return found
	}
	if l, ok := p.a.label(v.LabelID); ok && v.LabelID != 0 {
		if v.AccountID != 0 {
			return p.accountLabelUnread(v.AccountID, v.LabelID) > 0
		}
		return l.Unread > 0
	}
	if id, ok := identityOf(v); ok {
		_, found := p.a.identity(id)
		return found && p.mailboxUnread[id] > 0
	}
	if acc, alias, ok := simpleLoginOf(v); ok {
		b, _ := p.simpleLoginBox(acc, alias)
		return b.Unread > 0
	}
	if acc, alias, ok := appleRelayOf(v); ok {
		b, _ := p.appleRelayBox(acc, alias)
		return b.Unread > 0
	}
	switch {
	case v.Unified == "inbox":
		return p.inboxUnread() > 0
	case v.Unified == "starred" || strings.HasPrefix(v.Unified, "starred:") || v.Unified == "outbox" || v.Unified == "scheduled":
		return false
	default:
		if _, ok := draftsOf(p.folders, v); ok {
			return false
		}
		if f, ok := p.folder(v.FolderID); ok {
			return f.Unread > 0
		}
	}
	return false
}

// Title names the view the route shows, with its message, unread, and
// multi-selection counts.
func (p *mailPage) Title() (string, string) {
	v := p.a.route.View
	sel := p.selectedCount()
	if id, ok := savedViewOf(v); ok {
		if b, ok := p.savedView(id); ok {
			total := 0
			for _, g := range p.viewGroups {
				total += g.total
			}
			return b.Name, withSelected(i18n.Tf("view.count", total), sel)
		}
		return "", ""
	}
	if l, ok := p.a.label(v.LabelID); ok && v.LabelID != 0 {
		count, unread := l.Count, l.Unread
		if v.AccountID != 0 {
			al, found := p.accountLabel(v.AccountID, v.LabelID)
			if !found {
				return l.Name, withSelected("", sel)
			}
			count, unread = al.Count, al.Unread
		}
		return l.Name, folderSub(count, unread, sel)
	}
	if id, ok := identityOf(v); ok {
		if i, found := p.a.identity(id); found {
			return mailboxName(i), withSelected(unreadSub(p.mailboxUnread[id]), sel)
		}
		return "", ""
	}
	if acc, alias, ok := simpleLoginOf(v); ok {
		b, _ := p.simpleLoginBox(acc, alias)
		return simpleLoginName(b), withSelected(unreadSub(b.Unread), sel)
	}
	if acc, alias, ok := appleRelayOf(v); ok {
		b, _ := p.appleRelayBox(acc, alias)
		return appleRelayName(b), withSelected(unreadSub(b.Unread), sel)
	}
	switch {
	case v.Unified == "inbox":
		if total, unread, ok := p.inboxCounts(); ok {
			return i18n.T("mail.unified.inbox"), folderSub(total, unread, sel)
		}
		return i18n.T("mail.unified.inbox"), withSelected("", sel)
	case v.Unified == "starred" || strings.HasPrefix(v.Unified, "starred:"):
		return i18n.T("mail.unified.starred"), withSelected("", sel)
	case v.Unified == "outbox":
		return i18n.T("mail.outbox"), ""
	case v.Unified == "scheduled":
		return i18n.T("mail.scheduled"), ""
	default:
		if _, ok := draftsOf(p.folders, v); ok {
			if f, found := p.folder(v.FolderID); found {
				return folderName(f), ""
			}
			return i18n.T("mail.folder.drafts"), ""
		}
		if f, ok := p.folder(v.FolderID); ok {
			unread := f.Unread
			if f.Role == "junk" || f.Role == "trash" {
				unread = 0
			}
			if !p.folderTotalExact(f) {
				return folderName(f), withSelected(unreadSub(unread), sel)
			}
			return folderName(f), folderSub(f.Total, unread, sel)
		}
	}
	return "", ""
}

func (p *mailPage) accountLabel(accID, labelID int64) (core.Label, bool) {
	for _, l := range p.a.AccountLabels(accID) {
		if l.ID == labelID {
			return l, true
		}
	}
	return core.Label{}, false
}

func (p *mailPage) accountLabelUnread(accID, labelID int64) int {
	l, _ := p.accountLabel(accID, labelID)
	return l.Unread
}

// listTime is a row's time: the clock today (i18n.FormatTime), then
// yesterday, a weekday within this calendar week (from Monday), else
// localized date.
func listTime(now, t time.Time) string {
	t = t.In(now.Location())
	y, m, d := now.Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	switch {
	case !t.Before(today):
		return i18n.FormatTime(t)
	case !t.Before(today.AddDate(0, 0, -1)):
		return i18n.T("mail.yesterday")
	case !t.Before(today.AddDate(0, 0, -(int(now.Weekday())+6)%7)): // this week, from Monday
		return i18n.T(fmt.Sprintf("mail.weekday.%d", t.Weekday()))
	}
	return i18n.FormatDate(t, now)
}

// Content is the list column and the reader beside it, each a panel, the
// gap between them a grip that sets the list's width.
func (p *mailPage) Content() {
	c := ui.Current()
	a, th, r := p.a, ui.Untrack(c.Theme), panelRadius()
	// The dialogs are made as they open, reading what they show then.
	live.Show(func() bool { return p.viewDelete != nil }, p.viewDeleteDialog)
	live.Show(func() bool { return p.viewLeave != nil }, p.viewLeaveDialog)
	live.Show(func() bool { return p.sending.ask }, p.sendDialog)
	live.On(func() *viewEditor { return p.viewEdit }, func(e *viewEditor) {
		if e != nil {
			kit.Panel(r).Style(style.Grow(1)).Children(func() { live.Page(e.view) })
			return
		}
		a.listW = a.listWidth()
		kit.Resizer(live.F(func() float32 { return a.listW }), kit.ResizerOpts{Gap: th.Space(2), Label: i18n.T("mail.resize_list"),
			OnMove: func(d float32) {
				a.listW = min(max(a.listW+d, theme.ListMinWidth), theme.ListMaxWidth)
				live.Bump()
			},
			OnEnd: a.saveWidths,
		}, func() {
			kit.Panel(r).Style(style.Grow(1)).Children(func() {
				live.On(p.listPane, func(pane string) {
					switch pane {
					case "outbox":
						live.Page(func() { p.outboxView(i18n.T("mail.outbox"), p.outbox, "") })
					case "scheduled":
						live.Page(func() { p.outboxView(i18n.T("mail.scheduled"), p.scheduled, i18n.T("scheduled.note")) })
					case "drafts":
						p.draftsView()
					default:
						p.listView()
					}
				})
			})
		}, func() {
			kit.Panel(r).Style(style.Grow(1)).Children(func() {
				live.On(func() string {
					switch {
					case p.isDraftsView() && p.serverDraftSel != 0:
						return "reader"
					case p.isDraftsView():
						return "draft"
					default:
						return "reader"
					}
				}, func(mode string) {
					if mode == "draft" {
						live.Page(p.draftPane)
					} else {
						p.reader.view()
					}
				})
			})
		})
	})
}

// listPane is what the list column shows: "outbox", "scheduled", "drafts"
// or the mail list ("").
func (p *mailPage) listPane() string {
	switch {
	case p.view.Unified == "outbox", p.view.Unified == "scheduled":
		return p.view.Unified
	case p.isDraftsView():
		return "drafts"
	}
	return ""
}

// listHeader is the search box, or the first date group's heading (the
// list carries the later ones) with the all/unread tabs.
func (p *mailPage) listHeader(head func() string) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	live.On(func() bool { return p.searchOpen }, func(open bool) {
		if open {
			p.searchHeader()
			return
		}
		ui.Shortcut(ui.Cmd, ui.KeyF, func() {
			defer live.Bump()
			p.a.openPalette()
		})
		saved := func() bool { return p.savedViewID() != 0 }
		headRow := func() ui.Element {
			return ui.Row().Style(style.Align(style.Center), style.Padding(th.Space(3), th.Space(4), th.Space(2), th.Space(4)), style.Gap(th.Space(2))).Children(func() {
				kit.Text(head, t.Text.Xs).Style(style.FontWeight(500), style.TextColor(t.Muted))
				if splitChrome() {
					return
				}
				ui.Spacer()
				live.Show(func() bool { return !saved() }, p.filterTabs)
				live.Show(func() bool { return p.a.sidebarHidden }, func() { // as the title bar's field, while the sidebar is folded
					kit.IconButton("search", i18n.T("mail.search"), kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeSm}).
						OnClick(live.H(p.a.openPalette))
				})
			}).ContextMenu(p.viewReadMenu) // the day's heading: the list's space above its rows
		}
		live.Show(func() bool {
			if splitChrome() {
				return head() != ""
			}
			return !(saved() && head() == "" && !p.a.sidebarHidden) // a view's groups' headings are the list's
		}, func() { headRow() })
	})
}

// searchHeader is the list's header while the search is open: the field,
// the filter chips, a hint, and the row asking Wit about the results.
func (p *mailPage) searchHeader() {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	ui.Column().Style(style.Padding(th.Space(3), th.Space(3), th.Space(2), th.Space(3)), style.Gap(th.Space(2))).Children(func() {
		in := kit.Input(live.Sig(&p.query), kit.InputOpts{Placeholder: i18n.T("mail.search.placeholder"), Glass: true,
			Leading: func() { kit.InputIcon("search") },
			Trailing: func() {
				live.Show(func() bool { return p.query != "" }, func() {
					kit.IconButton("x", i18n.T("mail.search.clear"), kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeXs}).OnClick(live.H(p.clearSearch))
				})
			},
		})
		in.AutoFocus()
		in.OnSubmit(func() {
			live.Sync()
			defer live.Bump()
			p.runSearch()
		})
		live.PageOn(p.filterChipsKey, func(string) { p.filterChips() })
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(th.Space(2))).Children(func() {
			kit.Text(live.F(p.searchHint), t.Text.Xs).Style(style.TextColor(t.Muted), style.Grow(1), style.Shrink(1))
			live.Show(p.savableSearch, func() {
				kit.Button(i18n.T("view.save_search"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm}).Style(style.NoShrink(true)).OnClick(live.H(p.viewFromSearch))
			})
		})
	})
	live.On(func() string {
		if p.searched && len(p.results) > 0 {
			return p.hlQuery
		}
		return ""
	}, func(q string) {
		if q == "" {
			return
		}
		kit.Block(kit.Pressable(kit.PressableOpts{Bare: true, OnClick: func() { defer live.Bump(); p.a.askWit(q) }}), kit.ToneCard).Label(i18n.Tf("mail.search.ask_wit_row", q)).
			Style(style.Margin(0, th.Space(2), th.Space(1), th.Space(2)), style.Padding(th.Space(2), th.Space(3)), style.Gap(th.Space(2))).Children(func() {
			ui.Icon(icons.Get("sparkles")).Style(style.Width(theme.IconSm), style.Height(theme.IconSm), style.TextColor(t.Muted))
			kit.Text(i18n.Tf("mail.search.ask_wit_row", q), t.Text.Xs).Style(style.SingleLine(true), style.Grow(1), style.Shrink(1))
		})
	})
	ui.Shortcut(0, ui.KeyEscape, func() {
		defer live.Bump()
		p.closeSearch()
	})
}

func (p *mailPage) isDraftsView() bool {
	_, ok := draftsOf(p.folders, p.view)
	return ok
}

// showsFilterTabs reports whether the current mail list supports the All/Unread
// filter switch (shown inside the list header on macOS, and in the aligned Mica
// context bar on Windows/Linux).
func (p *mailPage) showsFilterTabs() bool {
	return p.viewEdit == nil && !p.searchOpen &&
		p.view.Unified != "outbox" && p.view.Unified != "scheduled" &&
		p.savedViewID() == 0 && !p.isDraftsView()
}

func (p *mailPage) filterTabs() {
	kit.Tabs(live.SigChoice(&p.filter), kit.TabsOpts{}, kit.TabLabels(i18n.T("mail.filter.all"), i18n.T("mail.filter.unread"))).Style(style.NoShrink(true)).OnChange(func() {
		live.Sync()
		defer live.Bump()
		p.main.kept = "" // the filter chosen applies to the mail open too
	})
}

// searchHint is the line under the search box: what was found, in which
// accounts.
func (p *mailPage) searchHint() string {
	n := len(p.results)
	switch {
	case !p.searched:
		return i18n.T("mail.search.hint")
	case n == 0:
		return i18n.T("mail.search.none")
	}
	count := strconv.Itoa(n)
	if n >= searchLimit {
		count += "+"
	}
	scope := i18n.T("mail.search.all_accounts")
	if acc := p.searchAccount(); acc != 0 {
		if a, ok := p.a.accountByID(acc); ok {
			scope = a.Email
		}
	}
	return i18n.Tf("mail.search.found", count, scope)
}

// dateGroup names the heading a day's mail sits under: today, yesterday,
// this calendar week (from Monday) or earlier.
func dateGroup(now, t time.Time) string {
	t = t.In(now.Location())
	y, m, d := now.Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	switch {
	case !t.Before(today):
		return i18n.T("mail.group.today")
	case !t.Before(today.AddDate(0, 0, -1)):
		return i18n.T("mail.group.yesterday")
	case !t.Before(today.AddDate(0, 0, -(int(now.Weekday())+6)%7)):
		return i18n.T("mail.group.week")
	}
	return i18n.T("mail.group.older")
}

// hit is a piece of a text highlight splits, a match of the query or not.
type hit struct {
	Text  string
	Match bool
}

// highlight splits text into pieces, the matches of query (a plain substring,
// each rune compared case-insensitively) marked. No query gives none.
func highlight(text, query string) []hit {
	q := []rune(query)
	if len(q) == 0 {
		return nil
	}
	var out []hit
	start := 0
	for i := 0; i < len(text); {
		if n := matchAt(text[i:], q); n > 0 {
			if i > start {
				out = append(out, hit{Text: text[start:i]})
			}
			out = append(out, hit{Text: text[i : i+n], Match: true})
			i += n
			start = i
			continue
		}
		_, w := utf8.DecodeRuneInString(text[i:])
		i += w
	}
	if start < len(text) {
		out = append(out, hit{Text: text[start:]})
	}
	return out
}

// matchAt is the length in bytes of the start of s that equals q rune for
// rune, ignoring case; 0 for no match.
func matchAt(s string, q []rune) int {
	n := 0
	for _, want := range q {
		r, w := utf8.DecodeRuneInString(s[n:])
		if w == 0 || !foldEq(r, want) {
			return 0
		}
		n += w
	}
	return n
}

func foldEq(a, b rune) bool {
	for f := unicode.SimpleFold(a); ; f = unicode.SimpleFold(f) {
		if f == b {
			return true
		}
		if f == a {
			return a == b
		}
	}
}

// marked is s with the query's matches highlighted; plain text without one.
func marked(s, query string) ui.Element {
	hits := highlight(s, query)
	if hits == nil {
		return ui.Text(s)
	}
	t := theme.Of()
	sp := make([]ui.Span, len(hits))
	for i, h := range hits {
		sp[i].Text = h.Text
		if h.Match {
			sp[i].Style = style.Of(style.Background(t.Highlight), style.TextColor(t.HighlightText))
		}
	}
	return ui.Spans(sp)
}

// mailLine is a line of the mail list: an entry, and its row when it has one.
type mailLine struct {
	e   listEntry
	it  mailItem
	key string
}

// listData is what the list shows, as the state has it.
type listData struct {
	rows  []mailItem
	es    []listEntry
	lines []mailLine
	at    map[string]int // a line's index by its key
}

// listView is the mail list, or the search results: each keeps its own
// place and choice (ls), so it is made anew as the search starts or ends.
func (p *mailPage) listView() {
	live.On(func() bool { return p.searched }, func(bool) { p.mailList(p.ls()) })
}

func (p *mailPage) mailList(ls *listSel) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	live.Show(func() bool { return p.purgeAsk }, p.purgeDialog)
	data := ui.NewMemoFunc(live.F(func() listData {
		rows := p.shown()
		es := p.entries(rows)
		d := listData{rows: rows, es: es, lines: make([]mailLine, len(es)), at: make(map[string]int, len(es))}
		for i, e := range es {
			l := mailLine{e: e}
			switch {
			case e.group != "":
				l.key = "g:" + e.group // two groups may share a name
			case e.head != "":
				l.key = "h:" + e.head
			default:
				l.it = rows[e.row]
				l.key = l.it.key()
			}
			d.lines[i], d.at[l.key] = l, i
		}
		return d
	}), nil)
	// Only hand kit.List a new slice when its row keys or order change: each row
	// reads its own latest fields from data via live.On, so unrelated Bumps skip
	// setItems and avoid re-measuring the virtual list's row heights.
	lines := ui.NewMemoFunc(func() []mailLine { return data.Get().lines }, sameKeys(func(r mailLine) string { return r.key }))
	scroll := ls.scroll // the list made anew (back from another page) shows the rows it showed
	if scroll == nil {
		scroll = ui.NewScrollState()
	}
	var l *ui.ListElement[mailLine, string]
	// The header names the date group at the top of the list, as the list
	// scrolled; that group's own heading, pinned under it, is drawn clear so
	// the name shows once.
	head := func() string {
		scroll.Y()
		d := data.Get()
		if len(d.rows) == 0 || p.searched || p.viewGrouped() || l == nil {
			return ""
		}
		first, _ := l.Visible()
		return topGroup(p.a.clock.Now(), d.rows, d.es, first)
	}
	p.quotaAlert()
	p.listHeader(head)
	doAct := p.doAct
	padR := th.Space(2)
	if goos != "darwin" {
		padR = th.Space(3) // keep selected row pills clear of always-visible Windows/Linux scrollbars
	}
	// The list, and over it its empty state: rows such as a view's heading
	// may stand in a list with no mail, which hides a list's own children.
	frame := ui.Column().Style(style.Grow(1), style.MinHeight(0))
	frame.Children(func() {
		l = kit.List(lines, func(r mailLine) string { return r.key }, func(r mailLine, _ ui.ListRow) {
			if r.e.group != "" { // made anew as its count changes, as the view's mail comes and goes
				latest := func() listEntry {
					if i, ok := data.Peek().at[r.key]; ok {
						return data.Peek().lines[i].e
					}
					return r.e
				}
				live.On(func() string { data.Get(); e := latest(); return fmt.Sprint(e.head, e.count) }, func(string) { viewHeading(latest()) })
				return
			}
			if r.e.head != "" { // a date heading: no row, never chosen
				// left as the header's name: the list's own Space(2) and Space(2) more
				kit.Text(r.e.head, t.Text.Xs).Style(style.FontWeight(500), style.Padding(th.Space(2), th.Space(2.5), th.Space(0.5), th.Space(2)),
					style.TextColor(t.Muted), style.Background(t.Background),
					style.When(func() bool { return head() == r.e.head }, style.TextColor(style.Transparent), style.Background(style.Transparent))) // the header names it: clear, the same size
				return
			}
			// The row is made anew as its mail changes (read, starred, labelled)
			// or the query it highlights does.
			live.On(func() string {
				d := data.Get()
				if i, ok := d.at[r.key]; ok {
					it := d.lines[i].it
					return fmt.Sprint(it, p.hlQuery, p.a.settings.ListRowOrder, p.itemAvatar(it) != nil) // its avatar too, as it loads
				}
				return ""
			}, func(string) {
				it := r.it
				if i, ok := data.Peek().at[r.key]; ok {
					it = data.Peek().lines[i].it
				}
				p.item(it).ContextMenu(func(m *ui.Menu) { p.rowMenu(m, ls, it, data.Peek().rows, doAct) })
			})
		}).Style(style.Grow(1), style.Padding(0, padR, 0, th.Space(2)), style.Gap(theme.Stroke))
	}) // rows a hairline apart: two chosen ones stay two
	l.TrackScroll(scroll)
	ls.list, ls.scroll = l, scroll
	// Made anew (back from another page), the list shows the row it showed at
	// its top, by its key: mail may have come in above it meanwhile.
	// Made anew with a row to show again, it follows that row for a while,
	// as the mail loading on the way back may come in above it.
	restoring, key := ls.topKey != "", ls.topKey
	if restoring {
		stop := ui.Current().After(restoreFor, func() { restoring, ls.topKey = false, "" })
		ui.OnCleanup(func() { stop() })
	}
	ui.OnCleanup(func() {
		if restoring {
			return // not shown again yet: the key stays for the list made next
		}
		ls.topKey = ""
		// The row under the first the list counts, which may be the sliver of
		// the one above showing: put at the top again, it shows that sliver too.
		if first, _ := l.Visible(); scroll.Y() > 0.5 && first >= 0 && first+1 < len(data.Peek().lines) {
			ls.topKey = data.Peek().lines[first+1].key
		}
	})
	if restoring { // a Watch that reads nothing would never run again
		ui.Watch(func() int {
			if !restoring {
				return -1
			}
			return slices.IndexFunc(data.Get().lines, func(r mailLine) bool { return r.key == key })
		}, func(i, _ int) {
			if i < 0 {
				return
			}
			// After the scroll state has put back the place it kept, by row index.
			n := 0
			ui.OnFrame(func(ui.Frame) bool {
				if n++; n < 2 {
					return true
				}
				if i := slices.IndexFunc(data.Peek().lines, func(r mailLine) bool { return r.key == key }); i >= 0 && restoring {
					l.ScrollTo(i, style.Start)
				}
				return false
			})
		})
	}
	if !p.searched {
		l.Header(func(r mailLine) bool { return r.e.head != "" })
		// The list's own space, past its rows, and its date headings, which have no
		// menu of their own: the action the sidebar gives the view too.
		l.ContextMenu(p.viewReadMenu)
	}
	l.Select(ls.key).SelectMany(ls.sel)
	l.DragRows(func(idxs []int) any {
		d := data.Peek()
		var dragged []mailItem
		for _, idx := range idxs {
			if idx < 0 || idx >= len(d.lines) || d.lines[idx].e.head != "" || d.lines[idx].e.group != "" {
				continue
			}
			dragged = append(dragged, d.lines[idx].it)
		}
		if len(dragged) == 0 {
			return nil
		}
		return mailDrag{
			rows:     dragged,
			fromView: p.view,
			searched: p.searched,
			saved:    p.savedViewID() != 0 && !p.searched,
		}
	})
	// At the very top, new mail coming in above shows there, rather than the
	// list going along with the row that was first.
	l.KeepOffset(func() bool { return scroll.Y() <= 0.5 })
	// written off the UI thread; the clipboard needs the UI thread
	ui.Watch(live.F(func() string { return p.devPath }), func(path, _ string) {
		if path != "" {
			c.WriteClipboard(path)
			p.a.toast(path)
			p.devPath = ""
		}
	})
	frame.Children(func() {
		live.On(func() string {
			d := data.Get()
			// An empty folder still fetching older mail is loading, not empty: its placeholders, not 没有邮件 above a spinner.
			// The unread filter is not: its list is short or empty because the read mail is hidden, so its empty state stays put while the list reads.
			loading := (p.list.loading && !p.listLanded) || p.older.read.loading
			if len(d.rows) > 0 {
				return ""
			}
			switch {
			case len(p.leaving) == 0 && (loading && p.filter == 0 || p.pagingUnread()):
				return "placeholder" // the first load: placeholder rows
			case !p.searched && p.filter == 0 && len(p.leaving) == 0 && p.initialSyncing():
				return "syncing"
			case p.searched:
				return "results"
			case p.savedViewID() != 0:
				return "view"
			case p.filter != 0:
				return "unread"
			}
			return "empty"
		}, func(state string) {
			switch state {
			case "syncing":
				listEmpty(kit.EmptyOpts{Icon: "refresh-cw", Title: i18n.T("shell.sync.syncing")})
			case "placeholder":
				ui.Column().Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0)).Children(func() {
					for range 6 {
						p.skeletonRow()
					}
				})
			case "results":
				p.noResults()
			case "view":
				p.viewEmpty()
			case "unread":
				listEmpty(kit.EmptyOpts{Icon: p.viewIcon(), Title: i18n.T("mail.no_unread_messages")})
			case "empty":
				listEmpty(kit.EmptyOpts{Icon: p.viewIcon(), Title: i18n.T("mail.empty")})
			}
		})
	})
	l.OnChange(func() {
		defer live.Bump()
		d := data.Peek()
		p.open(d.rows, rowIndex(d.rows, ls.key.Peek()))
	})
	for _, k := range []struct {
		mods ui.Modifiers
		key  ui.Key
		act  string
	}{{0, ui.KeyE, "archive"}, {ui.Shift, ui.Key3, "delete"}, {0, ui.KeyBackspace, "delete"}, {0, ui.KeyDelete, "delete"}, {0, ui.KeyU, "toggle_read"}, {0, ui.KeyS, "toggle_star"}} {
		l.OnShortcut(k.mods, k.key, func() {
			defer live.Bump()
			doAct(k.act, p.chosen(data.Peek().rows))
		})
	}
	p.listKeys(l.Element)
	live.On(func() string { // made anew as it goes from fetching to failing
		switch {
		case p.older.read.loading && len(data.Get().rows) > 0:
			return "loading"
		case p.older.err != nil:
			return "failed: " + p.older.err.Error()
		}
		return ""
	}, func(state string) {
		if state != "" {
			p.olderRow()
		}
	})
	// Near the list's end, page more in. The list's end is the end of the
	// rows it shows, not of the mail: under the unread filter an empty list
	// means nothing unread is loaded, and paging the rest of the mail in would
	// flip this state on every page. Nor is one holding only the open mail,
	// kept there though read.
	// Judged by the rows the last frame showed, as the scroll changes, and
	// once the items changed are laid out: a first page that does not fill
	// the list leaves nothing to scroll.
	shown := func(first, last int) {
		d := data.Peek()
		var started bool
		if last >= len(d.es)-5 {
			if slices.ContainsFunc(d.rows, func(it mailItem) bool { return p.filter == 0 || it.Unread > 0 }) || p.pagingUnread() {
				started = p.loadMore()
			}
			if p.loadOlder() {
				started = true
			}
		}
		if p.savedViewID() != 0 && !p.searched && p.viewLoadVisible(d.rows, d.es, first, last) {
			started = true
		}
		if started {
			live.Bump()
		}
	}
	ui.Watch(func() [2]int {
		scroll.Y()
		first, last := l.Visible()
		return [2]int{first, last}
	}, func(v, _ [2]int) { shown(v[0], v[1]) })
	afterLayout(func() string { // and as a load ends: an empty list's end is its start
		return fmt.Sprint(p.view, p.searched, p.filter, len(data.Get().es), live.F(func() bool { return p.list.loading })())
	}, func() { shown(l.Visible()) })
}

// afterLayout runs fn in the second frame after key changes, before which
// the first laid out what changed: for what is judged by where things show.
func afterLayout[K comparable](key func() K, fn func()) {
	ui.Watch(key, func(K, K) {
		n := 0
		ui.OnFrame(func(ui.Frame) bool {
			if n++; n < 2 {
				return true
			}
			fn()
			return false
		})
	})
}

// initialSyncing reports whether the current folder (or any account, in the
// unified inbox) is still running a sync before its first completed sync.
func (p *mailPage) initialSyncing() bool {
	if p.view.FolderID != 0 {
		f, ok := p.folder(p.view.FolderID)
		return ok && p.a.syncBusy(f.AccountID) && p.a.syncedAtBy[f.AccountID].IsZero()
	}
	if p.view.Unified == "inbox" {
		return slices.ContainsFunc(p.a.accounts, func(acc core.Account) bool {
			return p.a.syncBusy(acc.ID) && p.a.syncedAtBy[acc.ID].IsZero()
		})
	}
	return false
}

// sameKeys reports whether a and b hold the same row keys in the same order.
func sameKeys[T any, K comparable](key func(T) K) func(a, b []T) bool {
	return func(a, b []T) bool {
		if len(a) != len(b) {
			return false
		}
		for i := range a {
			if key(a[i]) != key(b[i]) {
				return false
			}
		}
		return true
	}
}

// pagingUnread says the unread filter's view still counts unread mail
// beyond the loaded pages: then it pages on, behind placeholder rows.
func (p *mailPage) pagingUnread() bool {
	return p.filter != 0 && p.hasUnread() && p.cursor != "" && !p.stalled && !p.searched
}

// rowIndex is the index of the row of key in rows, -1 for none.
func rowIndex(rows []mailItem, key string) int {
	if key == "" {
		return -1
	}
	return slices.IndexFunc(rows, func(it mailItem) bool { return it.key() == key })
}

// rowMenu fills a row's context menu: it acts on the rows chosen when it is
// one of them, else on it alone.
func (p *mailPage) rowMenu(m *ui.Menu, ls *listSel, it mailItem, rows []mailItem, doAct func(string, []mailItem)) {
	on := []mailItem{it}
	if ls.sel.PeekHas(it.key()) {
		on = p.chosen(rows)
	}
	item := func(mi *ui.MenuItem, fn func()) {
		mi.OnClick(func() {
			defer live.Bump()
			fn()
		})
	}
	if len(on) == 1 && p.canReply(on[0]) {
		for _, mode := range []string{"reply", "reply_all", "forward"} {
			item(m.Item(i18n.T("reader."+mode)).Icon(menuIcon(mailActionIcons[mode])), func() { p.draft(on[0], mode) })
		}
		m.Separator()
	}
	// as S and U: read/star when any of them is unread/unstarred
	read, star := "unread", "unstar"
	if slices.ContainsFunc(on, func(r mailItem) bool { return r.Unread > 0 }) {
		read = "read"
	}
	if slices.ContainsFunc(on, func(r mailItem) bool { return r.Flagged < r.Count }) {
		star = "star"
	}
	for _, k := range []string{read, star} {
		why := p.cannot(on, k)
		item(m.Item(i18n.T("mail.action."+k)).Icon(menuIcon(mailActionIcons[k])).Disabled(why != "").Subtitle(why), func() { doAct(k, on) })
	}
	if len(on) == 1 && on[0].threadID() != 0 {
		item(m.Item(i18n.T("mail.menu.set_deadline")).Icon(menuIcon("calendar")), func() { p.a.pickReplyDate(on[0].threadID(), on[0].Deadline) })
		if on[0].Deadline != nil {
			item(m.Item(i18n.T("mail.menu.remove_deadline")).Icon(menuIcon("calendar-close")), func() { p.a.setReplyDate(on[0].threadID(), core.Deadline{}) })
		}
	}
	m.Separator()
	role := p.currentFolderRole()
	for _, k := range []string{"inbox", "archive", "junk", "delete"} {
		if k == "delete" && len(on) == 1 {
			if id := p.unsubscribeMsgID(on[0]); id != 0 {
				item(m.Item(i18n.T("reader.unsubscribe")).Icon(menuIcon("mail-forbid")).Disabled(p.isUnsubscribing(id)), func() { p.unsubscribe(id) })
			}
		}
		if k != "delete" && role == k {
			continue // never show current folder as target
		}
		why := p.cannot(on, k)
		item(m.Item(i18n.T("mail.action."+k)).Icon(menuIcon(mailActionIcons[k])).Disabled(why != "").Subtitle(why), func() { doAct(k, on) })
	}
	m.Separator()
	labelSubmenu(m, theme.Of(), p.a.labels, func(id int64) (has, auto bool) {
		for _, item := range on {
			if al, ok := appliedLabel(item.Labels, id); ok {
				has, auto = true, al.Auto && len(on) == 1
			}
		}
		return has, auto
	}, func(id int64, set bool) { p.toggleLabel(on, id, set) })
	securitySubmenu(m, func(reason string) bool { return len(on) == 1 && on[0].Security.Reason == reason }, func(reason string) { p.applySecurity(on, reason) })
	m.Separator()
	p.viewMenu(m, on)
	if len(on) == 1 { // for mail like this one: a rule, or blocking its sender
		if role := p.currentFolderRole(); role != "sent" && role != "drafts" {
			m.Separator()
			item(m.Item(i18n.T("mail.menu.rule")).Icon(menuIcon("filter")), func() { p.ruleFrom(on[0]) })
			if from := on[0].Msg.From; gomail.AddrKey(from) != "" && !p.a.ownAddress(gomail.AddrKey(from)) {
				if slices.Contains(p.a.blocked, gomail.AddrKey(from)) {
					item(m.Item(i18n.T("reader.unblock_sender")).Icon(menuIcon("shield")), func() {
						p.a.setBlocked(from, false, func() { p.a.toast(i18n.T("reader.sender_unblocked")) })
					})
				} else {
					item(m.Item(i18n.T("reader.block_sender")).Icon(menuIcon("spam")), func() {
						p.a.setBlocked(from, true, func() { p.a.toast(i18n.T("reader.sender_blocked")) })
					})
				}
			}
		}
	}
	if p.a.dev { // dev builds: the message's original HTML, for debugging the renderer
		m.Separator()
		item(m.Item("复制 HTML 路径（dev）"), func() { p.devHTML(it) })
		item(m.Item("预览验证码浮窗（dev）"), func() { p.devSignIn(it, false) })
		item(m.Item("预览登录链接浮窗（dev）"), func() { p.devSignIn(it, true) })
	}
}

// olderLoad is a folder list's fetch of the older mail past the sync range,
// once the list shows all it stores: one at a time, stopped when the view
// changes. The unified views and search don't fetch: their rows mix folders.
type olderLoad struct {
	read   latest // left, the fetch is cancelled
	folder int64
	err    error
	done   map[int64]bool // folders whose server has nothing older, this session
	notYet int64          // a folder whose first sync is under way: its next SyncFinished asks again
}

// olderFolder is the folder whose older mail the list may fetch, or 0.
func (p *mailPage) olderFolder() int64 {
	if _, drafts := draftsOf(p.folders, p.view); drafts || p.view.FolderID == 0 {
		return 0
	}
	return p.view.FolderID
}

// loadOlder fetches the next page of older mail from the server when the
// list reached its end locally, unless one is under way, failed (重试 asks
// again) or the server has nothing older. It reports whether it started a fetch.
func (p *mailPage) loadOlder() bool {
	f, o := p.olderFolder(), &p.older
	if f == 0 || p.list.loading || p.stalled || p.cursor != "" || p.searched || p.filter != 0 || o.read.loading || o.err != nil || o.done[f] || o.notYet == f {
		return false
	}
	a := p.a
	o.folder = f
	var more bool
	o.read.RunKeep(a, func(ctx context.Context) (err error) { // it stores what it fetched: let it finish
		more, err = a.svc.LoadOlder(ctx, f)
		return err
	}, func(err error) {
		switch {
		case errors.Is(err, core.ErrNotSynced): // not an error: the sync fills it first
			o.notYet = f
			return
		case err != nil:
			o.err = err
		case !more:
			if o.done == nil {
				o.done = map[int64]bool{}
			}
			o.done[f] = true
		}
		p.reload() // the list shows what came in
	})
	return true
}

// stopOlder cancels the fetch of older mail; leaving the folder drops its error.
func (p *mailPage) stopOlder() {
	p.older.read.Stop()
	p.older.err = nil
}

// olderRow is the row under the list while older mail loads, or the error
// with 重试.
func (p *mailPage) olderRow() {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	ui.Row().Style(style.Height(theme.OlderRowHeight), style.Padding(0, th.Space(4)), style.Gap(th.Space(2)), style.Justify(style.Center), style.Align(style.Center)).Children(func() {
		if p.older.read.loading {
			kit.Spinner()
			kit.Text(i18n.T("mail.older.loading"), t.Text.Xs).Style(style.TextColor(t.Muted))
			return
		}
		kit.Text(i18n.Tf("mail.older.failed", humanize(p.older.err)), t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.Shrink(1)).Style(style.SingleLine(true))
		kit.Button(i18n.T("common.retry"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm}).OnClick(func() {
			defer live.Bump()
			p.older.err = nil
			p.loadOlder()
		})
	})
}

// listEntry is a line of the list: a date heading (head), or the row
// rows[row].
type listEntry struct {
	head string
	row  int

	group string // a view group's heading: its id, and its total
	count int
}

// entries are the list's lines: each group of rows under its date heading
// (but the first, whose heading the list header shows), a search's results
// as they are. The list's own choice (cur) counts these.
func (p *mailPage) entries(rows []mailItem) []listEntry {
	if p.viewGrouped() {
		return p.viewEntries(rows)
	}
	var out []listEntry
	now, last := p.a.clock.Now(), ""
	for i, it := range rows {
		if !p.searched {
			if g := dateGroup(now, it.Date); g != last {
				if i > 0 {
					out = append(out, listEntry{head: g})
				}
				last = g
			}
		}
		out = append(out, listEntry{row: i})
	}
	return out
}

// topGroup is the date group of entry first, the list's top: its heading's,
// or its row's; the first row's when first is out of range.
func topGroup(now time.Time, rows []mailItem, es []listEntry, first int) string {
	e := listEntry{row: 0}
	if first > 0 && first < len(es) {
		e = es[first]
	}
	if e.head != "" {
		return e.head
	}
	return dateGroup(now, rows[e.row].Date)
}

// rowOf is the row entry cur is, -1 for none or a heading.
func rowOf(es []listEntry, cur int) int {
	if cur < 0 || cur >= len(es) || es[cur].head != "" {
		return -1
	}
	return es[cur].row
}

// item is a row of the list: a search result, or a thread or message.
func (p *mailPage) item(it mailItem) ui.Element {
	if p.searched {
		return p.resultRow(it)
	}
	return p.row(it, func() { p.batch("toggle_star", []mailItem{it}) })
}

// folderLine is "folder · account" of a result.
func (p *mailPage) folderLine(it mailItem) string {
	f, ok := p.folder(it.Msg.FolderID)
	if !ok {
		return ""
	}
	if acc, ok := p.a.accountByID(f.AccountID); ok {
		return folderName(f) + " · " + acc.Email
	}
	return folderName(f)
}

// resultWho is the sender of a result; of mail sent, who it went to.
func (p *mailPage) resultWho(it mailItem) string {
	if f, ok := p.folder(it.Msg.FolderID); ok && f.Role == "sent" && len(it.Msg.To) > 0 {
		return i18n.Tf("mail.search.sent_to", displayName(it.Msg.To[0]))
	}
	return it.Who
}

// resultRow is a search result: the subject and the start
// of the text with the matches marked, and the folder it is in.
func (p *mailPage) resultRow(it mailItem) ui.Element {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	q := p.hlQuery
	col := ui.Column().Group().Style(style.Padding(th.Space(2.5), th.Space(2)))
	return col.Children(func() {
		who := p.resultWho(it)
		withAvatarUnread(who, p.itemAvatar(it), it.Unread, func() {
			ui.Row().Style(style.Gap(th.Space(1.5)), style.Align(style.Center)).Children(func() {
				ui.Text(who).Style(style.FontWeight(it.rowWeight(500)), style.SingleLine(true), style.Shrink(1))
				securityIcon(p.a.settings, it.Security)
				ui.Spacer()
				p.star(it, func() { p.batch("toggle_star", []mailItem{it}) })
				if it.Attach {
					ui.Icon(icons.Get("paperclip")).Style(style.Width(theme.IconXs), style.Height(theme.IconXs)).Style(style.NoShrink(true), style.TextColor(t.Muted)).Label(i18n.T("mail.attachment"))
				}
				kit.Text(listTime(p.a.clock.Now(), it.Date), t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.SingleLine(true)).Style(style.NoShrink(true))
			})
			subject := it.Subject
			if subject == "" {
				subject = i18n.T("mail.no_subject")
			}
			marked(subject, q).Style(style.FontWeight(it.rowWeight(400)), style.SingleLine(true))
			if it.Snippet != "" {
				marked(it.Snippet, q).Style(style.FontSize(t.Text.Xs), style.TextColor(t.Muted), style.SingleLine(true))
			}
			if line := p.folderLine(it); line != "" {
				kit.Text(line, t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.SingleLine(true))
			}
			p.a.rowChips(it.Labels)
		})
	})
}

// openAccountSettings opens an account's settings (the first account's for
// a unified view).
func (a *App) openAccountSettings(acc int64) func() {
	return func() {
		if acc == 0 && len(a.accounts) > 0 {
			acc = a.accounts[0].ID
		}
		r := Route{Page: PageSettings}
		if acc != 0 {
			r.Settings = "account:" + strconv.FormatInt(acc, 10)
		}
		a.navigate(r)
	}
}

// listEmpty is a list with nothing in it: the kit's empty state above the
// list's middle, the space around it split by the golden ratio.
func listEmpty(o kit.EmptyOpts) {
	ui.Column().Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Align(style.Center)).Children(func() {
		ui.Box().Style(style.Grow(0.382))
		kit.Empty(o)
		ui.Box().Style(style.Grow(0.618))
	})
}

// viewIcon is the icon the sidebar gives the view the list shows.
func (p *mailPage) viewIcon() string {
	v := p.view
	if b, ok := p.savedView(p.savedViewID()); ok {
		return labelIcon(b.Icon)
	}
	if l, ok := p.a.label(v.LabelID); ok && v.LabelID != 0 {
		return labelIcon(l.Icon)
	}
	if strings.HasPrefix(v.Unified, "starred") {
		return "star"
	}
	if f, ok := p.folder(v.FolderID); ok {
		return cmp.Or(folderIcons[f.Role], "folder")
	}
	return "inbox"
}

// noResults is the list of a search that found nothing: it offers Wit and a
// wider sync.
func (p *mailPage) noResults() {
	q := p.hlQuery
	title := i18n.Tf("mail.search.empty_title", q)
	if q == "" { // filters alone: nothing to hand Wit
		title = i18n.T("mail.search.empty_filtered")
	}
	listEmpty(kit.EmptyOpts{Icon: "search", Title: title, Desc: p.searchedDesc(), Actions: func() {
		if q != "" {
			kit.EmptyAction(i18n.T("mail.search.ask_wit"), kit.ButtonOpts{}).OnClick(func() { defer live.Bump(); p.a.askWit(q) })
		}
		kit.EmptyAction(i18n.T("mail.search.expand"), kit.ButtonOpts{Variant: kit.Outline}).OnClick(p.a.openAccountSettings(p.searchAccount()))
	}})
}

// searchedDesc says what a search covered: the searched accounts' sync range
// when they share one that is not all mail.
func (p *mailPage) searchedDesc() string {
	acc, ranges := p.searchAccount(), map[core.SyncRange]bool{}
	for _, a := range p.a.accounts {
		if acc == 0 || a.ID == acc {
			ranges[a.Sync] = true
		}
	}
	if len(ranges) == 1 {
		for r := range ranges {
			if r != (core.SyncRange{}) {
				return i18n.Tf("mail.search.empty_desc_range", rangeLabel(r))
			}
		}
	}
	return i18n.T("mail.search.empty_desc")
}

// star is a row's star: a star/unstar button that runs toggle (as S, it
// unstars only a row all starred; an unstarred row's shows on hover or focus,
// always there for the keyboard and assistive technology), or with toggle nil
// (a preview's row) its state alone, shown only when starred.
func (p *mailPage) star(it mailItem, toggle func()) {
	t := theme.Of()
	if toggle == nil {
		if it.Flagged > 0 {
			ui.Icon(icons.Get("star-fill")).Style(style.Width(theme.IconXs), style.Height(theme.IconXs)).Style(style.NoShrink(true), style.TextColor(t.Attention)).Label(i18n.T("mail.unified.starred"))
		}
		return
	}
	starred := it.Flagged == it.Count
	icon, label := "star", i18n.T("mail.action.star")
	if starred {
		icon, label = "star-fill", i18n.T("mail.action.unstar")
	}
	b := kit.IconButton(icon, label, kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeMini}).Style(style.NoShrink(true))
	if it.Flagged > 0 {
		b.Style(style.TextColor(t.Attention))
	} else { // shows as the row is hovered or the star has the keyboard's focus
		b.Style(style.Opacity(0), style.GroupHover(style.Opacity(1)), style.FocusVisible(style.Opacity(1)))
	}
	b.OnClick(live.H(toggle))
}

// forgetListAvatars drops cached list avatars when policy, trust or address
// books change so visible rows re-read under the new rules.
func (p *mailPage) forgetListAvatars() {
	p.avatars = nil
}

func (p *mailPage) inJunkRow(it mailItem) bool {
	if p.view.FolderID != 0 {
		if f, ok := p.folder(p.view.FolderID); ok && f.Role == "junk" {
			return true
		}
	}
	if !it.Thread {
		if f, ok := p.folder(it.Msg.FolderID); ok && f.Role == "junk" {
			return true
		}
		for _, fid := range it.Msg.FolderIDs {
			if f, ok := p.folder(fid); ok && f.Role == "junk" {
				return true
			}
		}
	}
	return false
}

// itemAvatar returns it's sender avatar under the remote-image policy, or nil
// while loading, blocked, or unavailable (leaving the initial). Junk and Fraud
// rows never show sender images.
func (p *mailPage) itemAvatar(it mailItem) ui.ImageSource {
	if p.inJunkRow(it) || it.Security.Status == gomail.SecurityFraud {
		return nil
	}
	raw, msgID := it.Msg.From, int64(0)
	if !it.Thread {
		if f, ok := p.folder(it.Msg.FolderID); ok && f.Role == "sent" && len(it.Msg.To) > 0 {
			raw = it.Msg.To[0]
		} else {
			msgID = it.ID
		}
	}
	return p.addrAvatar(raw, msgID)
}

// addrAvatar loads and caches the avatar for raw's normalized email address.
// When msgID != 0, SenderAvatar reads that message directly; otherwise
// ContactAvatar checks enabled CardDAV PHOTO first, then SenderAvatar on the
// sender's newest received message.
func (p *mailPage) addrAvatar(raw string, msgID int64) ui.ImageSource {
	a := p.a
	addr := gomail.AddrKey(raw)
	if addr == "" || !strings.Contains(addr, "@") {
		return nil
	}
	if p.avatarsVer != a.avatarPolicySavedVer {
		p.avatars, p.avatarsVer = nil, a.avatarPolicySavedVer
	}
	if a.avatarPolicyVer != a.avatarPolicySavedVer {
		return nil // as the reader and contacts, hold fetches while a local policy change is unsaved
	}
	if av := p.avatars[addr]; av != nil {
		return av.img
	}
	if p.avatars == nil {
		p.avatars = map[string]*listAvatar{}
	}
	av := &listAvatar{}
	p.avatars[addr] = av
	if msgID == 0 {
		// Asked once the frame is drawn, with the other rows' senders.
		if len(p.avatarWant) == 0 {
			a.onUI(p.loadAvatars)
		}
		p.avatarWant = append(p.avatarWant, addr)
		return nil
	}
	var img ui.ImageSource
	a.do(func(ctx context.Context) error {
		got, err := a.svc.SenderAvatar(ctx, msgID, false)
		if err != nil || len(got.Data) == 0 {
			return err
		}
		img, err = avatarImage(got)
		return err
	}, func(error) {
		av.img = img
	})
	return nil
}

// loadAvatars reads the avatars the rows drawn asked for (avatarWant) in one
// ContactAvatars call, after the frame that drew them. Each lands in the
// entry its row made, unless the avatars were forgotten meanwhile.
func (p *mailPage) loadAvatars() {
	a, addrs := p.a, p.avatarWant
	p.avatarWant = nil
	if len(addrs) == 0 {
		return
	}
	want := make([]*listAvatar, len(addrs))
	for i, addr := range addrs {
		want[i] = p.avatars[addr]
	}
	imgs := make([]ui.ImageSource, len(addrs))
	a.do(func(ctx context.Context) error {
		got, err := a.svc.ContactAvatars(ctx, addrs)
		if err != nil {
			return err
		}
		for i, av := range got {
			if i < len(imgs) && len(av.Data) > 0 {
				imgs[i], _ = avatarImage(av) // one that fails to decode leaves its initial
			}
		}
		return nil
	}, func(error) {
		for i, av := range want {
			if av != nil && imgs[i] != nil {
				av.img = imgs[i]
			}
		}
	})
}

// withAvatar lays out lines in a column beside who's avatar: a row's body, the
// labels under its text. The avatar only decorates, as the sender is named in
// the first line: it has no label of its own.
func withAvatar(who string, img ui.ImageSource, lines func()) {
	withAvatarUnread(who, img, 0, lines)
}

// Distinguish unread mail by weight as well as color, in either row order.
func (it mailItem) rowWeight(read style.Weight) style.Weight {
	if it.Unread > 0 {
		return 700
	}
	return read
}

// withAvatarUnread is withAvatar with an unread badge pinned to the avatar's
// top-left corner when unread > 0, keeping avatars aligned to the list's 16 px axis.
func withAvatarUnread(who string, img ui.ImageSource, unread int, lines func()) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	ui.Row().Style(style.Gap(th.Space(2.5))).Children(func() {
		ui.Box().Style(style.AlignSelf(style.Start), style.NoShrink(true)).Children(func() {
			kit.AvatarImage(who, img).Label("").Role(ui.RoleNone)
			if unread > 0 {
				ui.Box().Style(style.Position(style.Absolute), style.Left(-th.Space(1.25)), style.Top(-th.Space(1.25)), style.Radius(th.Space(1.5)), style.Background(t.Unread), style.BorderWidth(th.Space(0.5)), style.BorderColor(t.Background)).Style(style.Width(th.Space(3)), style.Height(th.Space(3))).
					Label(i18n.Tf("mail.row.unread", unread))
			}
		})
		ui.Column().Style(style.Grow(1), style.Shrink(1), style.MinWidth(0), style.Gap(th.Space(0.5))).Children(lines)
	})
}

// row is one thread or message: who, when, the subject and the start of the
// text beside the sender's avatar; unread ones in the foreground, bold, with a
// corner dot on the avatar that says how many are unread to assistive technology.
// toggleStar is its star's action, nil for a row that only shows (star).
func (p *mailPage) row(it mailItem, toggleStar func()) ui.Element {
	c := ui.Current()
	t := theme.Of()
	th, small := ui.Untrack(c.Theme), t.Text.Xs
	ink := t.Subdued
	if it.Unread > 0 {
		ink = t.Foreground
	}
	col := ui.Column().Group().Style(style.Padding(th.Space(2.5), th.Space(2)))
	return col.Children(func() {
		withAvatarUnread(it.Who, p.itemAvatar(it), it.Unread, func() {
			subject := it.Subject
			if subject == "" {
				subject = i18n.T("mail.no_subject")
			}
			subjectFirst := p.a.settings.ListRowOrder == core.ListRowSubject
			// who is who the mail is with, its count and security mark: the line's lead, or its second line.
			who := func(weight style.Weight) {
				ui.Text(it.Who).Style(style.FontWeight(it.rowWeight(weight)), style.TextColor(ink), style.SingleLine(true), style.Shrink(1))
				if it.Thread && it.Count > 1 { // how many messages the conversation holds, a plain count as the sidebar's
					kit.Text(strconv.Itoa(it.Count), small).Style(style.TextColor(t.Muted)).Style(style.NoShrink(true)).Label(i18n.Tf("reader.thread_count", it.Count))
				}
				securityIcon(p.a.settings, it.Security)
			}
			ui.Row().Style(style.Gap(th.Space(1.5)), style.Align(style.Center)).Children(func() {
				if subjectFirst {
					ui.Text(subject).Style(style.FontWeight(it.rowWeight(500)), style.TextColor(ink), style.SingleLine(true), style.Shrink(1))
				} else {
					who(500)
				}
				ui.Spacer()
				p.star(it, toggleStar)
				if it.Attach {
					ui.Icon(icons.Get("paperclip")).Style(style.Width(theme.IconXs), style.Height(theme.IconXs)).Style(style.NoShrink(true), style.TextColor(t.Muted)).Label(i18n.T("mail.attachment"))
				}
				kit.Text(listTime(p.a.clock.Now(), it.Date), small).Style(style.TextColor(t.Muted)).Style(style.SingleLine(true)).Style(style.NoShrink(true)) // the sender gives way first
			})
			if subjectFirst {
				ui.Row().Style(style.Gap(th.Space(1.5)), style.Align(style.Center)).Children(func() { who(400) })
			} else {
				ui.Text(subject).Style(style.FontWeight(it.rowWeight(400)), style.TextColor(ink), style.SingleLine(true))
			}
			icon, line, due, overdue := rowStatus(p.a.clock.Now(), it)
			if line != "" || due != "" {
				ui.Row().Style(style.Gap(th.Space(1)), style.Align(style.Center), style.TextColor(t.Muted)).Children(func() {
					if icon != "" {
						ui.Icon(icons.Get(icon)).Style(style.Width(theme.IconXs), style.Height(theme.IconXs)).Style(style.NoShrink(true))
					}
					if line != "" {
						kit.Text(line, t.Text.Xs).Style(style.SingleLine(true)).Style(style.Shrink(1))
					}
					if due != "" {
						if line != "" {
							kit.Text("·", t.Text.Xs).Style(style.NoShrink(true))
						}
						date := kit.Text(due, t.Text.Xs).Style(style.SingleLine(true)).Style(style.NoShrink(true))
						if overdue {
							date.Style(style.TextColor(t.DangerText))
						}
					}
				})
			} else if it.Snippet != "" {
				kit.Text(it.Snippet, t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.SingleLine(true))
			}
			p.a.rowChips(it.Labels)
		})
	})
}

// skeletonRow stands in for a row while the list loads: row's padding and
// lines (who and time, subject, snippet), each a bar as tall as its text in a
// line as tall as row's.
func (p *mailPage) skeletonRow() {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	line := func(size float32, bars func(bar func(w float32))) {
		ui.Row().Style(style.Height(size*theme.LineUI), style.Align(style.Center)).Children(func() {
			bars(func(w float32) { kit.Skeleton(w, size) })
		})
	}
	ui.Row().Style(style.Gap(th.Space(2.5)), style.Padding(th.Space(2.5), th.Space(2))).Children(func() {
		kit.Skeleton(th.Space(8), th.Space(8)).Style(style.Radius(t.Radius.Lg)).Style(style.NoShrink(true))
		ui.Column().Style(style.Grow(1), style.Shrink(1), style.MinWidth(0), style.Gap(th.Space(0.5))).Children(func() {
			line(t.Text.Sm, func(bar func(float32)) {
				bar(theme.SkeletonShort * 0.75)
				ui.Spacer()
				bar(th.Space(8))
			})
			line(t.Text.Sm, func(bar func(float32)) { bar(theme.SkeletonShort * 1.5) })
			line(t.Text.Xs, func(bar func(float32)) { bar(0) })
		})
	})
}

// runSearch searches the synced mail of the view's account (every
// account's in a unified view) or the account chip's, with the filters.
func (p *mailPage) runSearch() {
	p.found.reset() // new results, a new choice
	p.clearLeaving()
	p.search()
}

// search runs the query; only the newest request's answer shows, and none
// once the search is left.
func (p *mailPage) search() {
	sq := p.searchQuery()
	if sq.Text == "" && !sq.Filtered() {
		p.searching.Stop()
		p.searched, p.results = false, nil
		p.clearLeaving()
		return
	}
	a := p.a
	q := sq.Text
	p.searchSeq++
	seq := p.searchSeq
	var found []core.MessageSummary
	labels := map[int64][]core.AppliedLabel{}
	p.searching.Run(a, func(ctx context.Context) (err error) {
		if found, err = a.svc.SearchWith(ctx, sq, searchLimit); err != nil {
			return err
		}
		items := make([]mailItem, len(found))
		for i, m := range found {
			items[i] = messageItem(m)
		}
		if err = withLabels(ctx, a.svc, items); err != nil {
			return err
		}
		for i := range found {
			labels[found[i].ID] = items[i].Labels
		}
		return nil
	}, func(err error) {
		if err != nil {
			a.toastErr(err)
			return
		}
		p.results, p.hlQuery = nil, q
		r := p.a.route
		for _, m := range found {
			it := messageItem(m)
			it.Labels = labels[m.ID]
			if p.found.key.Peek() == "" && (m.ID == r.MessageID || r.MessageID == 0 && m.ThreadID == r.ThreadID && r.ThreadID != 0) {
				p.found.key.Set(it.key()) // the mail open stays chosen among the results
				p.found.sel.Add(it.key())
			}
			p.results = append(p.results, it)
		}
		p.searched = true
		p.pruneLeaving(seq, p.results)
		p.advanced = nil
	})
}

// clearSearch empties the box; the search stays open, the filters set
// still apply.
func (p *mailPage) clearSearch() {
	p.query = ""
	p.runSearch()
}

func (p *mailPage) closeSearch() {
	p.searching.Stop()
	p.searchOpen, p.searched, p.query, p.results = false, false, "", nil
	p.sf = searchFilters{}
	p.found.reset()
	p.clearLeaving()
}

// canReply reports whether replying to it is sensible: never in junk or trash.
func (p *mailPage) canReply(it mailItem) bool {
	if role := p.currentFolderRole(); role == "junk" || role == "trash" {
		return false
	}
	if it.Msg.FolderID != 0 {
		if f, ok := p.folder(it.Msg.FolderID); ok && (f.Role == "junk" || f.Role == "trash") {
			return false
		}
	}
	return true
}

// draft starts a reply, reply-all or forward of it and opens it in a compose window.
// ruleFrom opens the rules editor on a rule for mail like it (a thread's
// first message).
func (p *mailPage) ruleFrom(it mailItem) {
	a := p.a
	open := func(m core.MessageSummary) {
		a.pages[PageSettings].(*settingsPage).rules.pending = &m
		a.navigate(Route{Page: PageSettings, Settings: "rules"})
	}
	if !it.Thread {
		open(it.Msg)
		return
	}
	var m core.MessageSummary
	a.do(func(ctx context.Context) error {
		th, err := a.svc.GetThread(ctx, it.ID)
		if err == nil && len(th.Messages) == 0 {
			err = fmt.Errorf("thread %d has no messages", it.ID)
		}
		if err == nil {
			m = th.Messages[0]
		}
		return err
	}, func(err error) {
		if err != nil {
			a.toastErr(err)
			return
		}
		open(m)
	})
}

func (p *mailPage) draft(it mailItem, mode string) {
	if !it.Thread {
		p.a.draft(it.Msg, p.accountOf(it.Msg.FolderID), mode)
		return
	}
	if p.reader.key[0] == it.ID && p.reader.key[1] == 0 && p.reader.loaded {
		if _, ok := p.reader.last(); ok {
			p.reader.draft(mode)
			return
		}
	}
	var id int64
	p.a.do(func(ctx context.Context) (err error) {
		th, err := p.a.svc.GetThread(ctx, it.ID)
		if err != nil {
			return err
		}
		m, ok := draftSource(th.Messages, th.ReplyTarget, mode)
		if !ok {
			return fmt.Errorf("thread %d has no messages", it.ID)
		}
		acc, err := folderAccount(ctx, p.a.svc, m.FolderID)
		if err != nil {
			return err
		}
		d, err := p.a.svc.NewDraft(ctx, acc, mode, m.ID)
		if err != nil {
			return err
		}
		id = d.ID
		return nil
	}, func(err error) {
		if err != nil {
			p.a.toastErr(err)
			return
		}
		p.a.plat.OpenCompose(id)
	})
}

// rowMessageIDs resolves rows into their underlying message IDs, expanding threads.
func (p *mailPage) rowMessageIDs(ctx context.Context, rows []mailItem) ([]int64, error) {
	var ids []int64
	for _, it := range rows {
		if !it.Thread {
			ids = append(ids, it.ID)
			continue
		}
		th, err := p.a.svc.GetThread(ctx, it.ID)
		if err != nil {
			return nil, err
		}
		for _, m := range th.Messages {
			ids = append(ids, m.ID)
		}
	}
	return ids, nil
}

// toggleLabel adds or removes a label on the given rows.
func (p *mailPage) toggleLabel(rows []mailItem, labelID int64, on bool) {
	if len(rows) == 0 {
		return
	}
	for i := range p.items {
		for _, it := range rows {
			if p.items[i].ID == it.ID && p.items[i].Thread == it.Thread {
				if on {
					if !slices.ContainsFunc(p.items[i].Labels, func(l core.AppliedLabel) bool { return l.LabelID == labelID }) {
						p.items[i].Labels = append(p.items[i].Labels, core.AppliedLabel{LabelID: labelID})
					}
				} else {
					p.items[i].Labels = slices.DeleteFunc(p.items[i].Labels, func(l core.AppliedLabel) bool { return l.LabelID == labelID })
				}
			}
		}
	}
	p.a.writes.Chain("labels", func(ctx context.Context) error {
		ids, err := p.rowMessageIDs(ctx, rows)
		if err != nil {
			return err
		}
		return p.a.svc.SetLabel(ctx, ids, labelID, on)
	}, p.a.toastErr)
}

// applySecurity sets or resets the manual security classification on the given rows.
func (p *mailPage) applySecurity(rows []mailItem, reason string) {
	if len(rows) == 0 {
		return
	}
	status, _ := gomail.ManualSecurityStatus(reason)
	sec := gomail.DBToSecurityReport("", "", status, reason)
	for i := range p.items {
		for _, it := range rows {
			if p.items[i].ID == it.ID && p.items[i].Thread == it.Thread {
				p.items[i].Security = sec
			}
		}
	}
	p.a.writes.Chain("security", func(ctx context.Context) error {
		ids, err := p.rowMessageIDs(ctx, rows)
		if err != nil {
			return err
		}
		return p.a.svc.SetMessageSecurity(ctx, ids, reason)
	}, func(err error) {
		if err != nil {
			p.a.toastErr(err)
		} else {
			p.a.toast(i18n.T("reader.security.updated"))
		}
	})
}

// batch applies act to rows: threads become their messages (GetThread),
// grouped by account, one call per account. Archiving and deleting take
// only the messages in the view; an account without an archive (junk)
// folder is skipped and named.
func (p *mailPage) batch(act string, rows []mailItem) {
	saved := p.savedViewID() != 0 && !p.searched // a view's rows are whole conversations, wherever their mail is
	if act == "archive" && saved {
		p.archiveThreads(rows)
		return
	}
	p.batchScoped(act, rows, p.searched || saved) // a search's results are in view wherever they are
}

// batchScoped is batch whatever the list shows: with anywhere every message
// counts as in view, as the palette's hits, which are in no view, need.
func (p *mailPage) batchScoped(act string, rows []mailItem, anywhere bool) {
	p.batchView(p.view, act, rows, anywhere, p.savedViewID() != 0, 0, removes(act))
}

// batchView runs act on rows from view v; targetFolder is the destination
// folder for "move" (or an explicit "archive" drop).
func (p *mailPage) batchView(v core.View, act string, rows []mailItem, anywhere, saved bool, targetFolder int64, clearSel bool) {
	if len(rows) == 0 {
		return
	}
	if act == "delete" && p.currentFolderRole() == "trash" {
		p.purgeAsk, p.purgeRows = true, rows
		return
	}
	if clearSel {
		p.ls().deselect(rows)
	}
	a := p.a
	acctOf, role, archive, inbox, junk := map[int64]int64{}, map[int64]string{}, map[int64]int64{}, map[int64]int64{}, map[int64]bool{}
	for acc, fs := range p.folders {
		for _, f := range fs {
			acctOf[f.ID], role[f.ID] = acc, f.Role
			if f.Role == "archive" && archive[acc] == 0 {
				archive[acc] = f.ID
			}
			if f.Role == "inbox" && inbox[acc] == 0 {
				inbox[acc] = f.ID
			}
			junk[acc] = junk[acc] || f.Role == "junk"
		}
	}
	targetAcc := acctOf[targetFolder]
	names := map[int64]string{}
	for _, acc := range a.accounts {
		names[acc.ID] = acc.Email
	}
	search := anywhere
	exec := p.exec
	startSeq, leavingGen := p.activeSeq(), p.leavingGen
	var leavingKeys []string
	leavingSet := map[string]bool{}
	if p.leavesView(act) {
		leavingKeys = p.markLeaving(rows)
		for _, k := range leavingKeys {
			leavingSet[k] = true
		}
	}
	var labeled map[int64][]core.AppliedLabel // a label view's messages' labels
	inView := func(m core.MessageSummary) bool {
		switch {
		case search:
			return true
		case v.LabelID != 0:
			if v.AccountID != 0 && acctOf[m.FolderID] != v.AccountID {
				return false
			}
			return slices.ContainsFunc(labeled[m.ID], func(l core.AppliedLabel) bool { return l.LabelID == v.LabelID })
		case v.Unified == "inbox":
			return slices.ContainsFunc(m.FolderIDs, func(f int64) bool { return role[f] == "inbox" })
		case v.Unified == "starred":
			return slices.Contains(m.Flags, `\Flagged`)
		case strings.HasPrefix(v.Unified, "starred:"):
			acc, ok := starredOf(v)
			return ok && acctOf[m.FolderID] == acc && slices.Contains(m.Flags, `\Flagged`)
		case strings.HasPrefix(v.Unified, "simplelogin:"): // its account's inbox, as for an identity's mailbox
			acc, _, _ := simpleLoginOf(v)
			return slices.ContainsFunc(m.FolderIDs, func(f int64) bool { return role[f] == "inbox" && acctOf[f] == acc })
		case strings.HasPrefix(v.Unified, "applerelay:"): // likewise (ADR 0058)
			acc, _, _ := appleRelayOf(v)
			return slices.ContainsFunc(m.FolderIDs, func(f int64) bool { return role[f] == "inbox" && acctOf[f] == acc })
		case strings.HasPrefix(v.Unified, "identity:"): // its account's inbox, as the conversation shows there
			id, _ := identityOf(v)
			i, _ := a.identity(id)
			return slices.ContainsFunc(m.FolderIDs, func(f int64) bool { return role[f] == "inbox" && acctOf[f] == i.AccountID })
		}
		return slices.Contains(m.FolderIDs, v.FolderID) && !sentHides(m, v.FolderID, role)
	}
	var op string
	failed, byAcc := 0, map[int64][]int64{}
	rowKeysByAcc, claimedKeys := map[int64][]string{}, map[string]bool{}
	start := a.clock.Now() // a purge's undo window starts after this
	// Expansions run in the order asked, so the writes they chain do too.
	a.writes.Chain("mail:expand", func(ctx context.Context) error {
		type expanded struct {
			msg        core.MessageSummary
			fromThread bool
			rowKey     string
		}
		var msgs []expanded
		for _, it := range rows {
			rk := it.key()
			if !it.Thread {
				msgs = append(msgs, expanded{msg: it.Msg, rowKey: rk})
				continue
			}
			th, err := a.svc.GetThread(ctx, it.ID)
			if err != nil {
				failed += it.Count
				continue
			}
			for _, m := range th.Messages {
				msgs = append(msgs, expanded{msg: m, fromThread: true, rowKey: rk})
			}
		}
		if v.LabelID != 0 && !search {
			ids := make([]int64, len(msgs))
			for i, e := range msgs {
				ids[i] = e.msg.ID
			}
			var err error
			if labeled, err = a.svc.MessageLabels(ctx, ids); err != nil {
				return err
			}
		}
		op = act
		switch act {
		case "toggle_read":
			op = "unread"
			if slices.ContainsFunc(msgs, func(e expanded) bool { return !slices.Contains(e.msg.Flags, `\Seen`) }) {
				op = "read"
			}
		case "toggle_star":
			op = "unstar"
			if slices.ContainsFunc(msgs, func(e expanded) bool { return !slices.Contains(e.msg.Flags, `\Flagged`) }) {
				op = "star"
			}
		}
		crossFolder := v.FolderID == 0 && !search
		for _, e := range msgs {
			m := e.msg
			if removes(op) && !inView(m) {
				continue
			}
			if e.fromThread && (saved || crossFolder) && (op == "junk" || op == "inbox" || (op == "move" && role[targetFolder] != "trash")) && role[m.FolderID] == "sent" {
				continue // a whole conversation moves, but what the user sent stays sent
			}
			if m.FolderID == 0 {
				continue // Gmail kept it with no visible label; nothing on the server to change
			}
			acc, ok := acctOf[m.FolderID]
			if !ok {
				failed++
				continue
			}
			if op == "move" && targetAcc != 0 && acc != targetAcc {
				continue
			}
			byAcc[acc] = append(byAcc[acc], m.ID)
			if leavingSet[e.rowKey] && !claimedKeys[e.rowKey] {
				claimedKeys[e.rowKey] = true
				rowKeysByAcc[acc] = append(rowKeysByAcc[acc], e.rowKey)
			}
		}
		return nil
	}, func(err error) {
		sameLeaving := func() bool { return p.leavingGen == leavingGen }
		if len(leavingKeys) > 0 && sameLeaving() {
			var unclaimed []string
			for _, k := range leavingKeys {
				if !claimedKeys[k] {
					unclaimed = append(unclaimed, k)
				}
			}
			p.finishLeaving(unclaimed, false, startSeq)
		}
		if err != nil {
			a.toastErr(err)
			return
		}
		var skipped []string
		pending := 0
		var purged []int64
		var archived []core.ArchiveUndo
		finish := func() {
			if failed > 0 {
				a.toastAs(kit.ToastError, i18n.Tf("mail.failed", failed))
			}
			if len(skipped) > 0 {
				a.toastAs(kit.ToastWarning, i18n.Tf("mail.no_"+op, strings.Join(skipped, i18n.T("mail.list_sep"))))
			}
			if op == "purge" && len(purged) > 0 {
				p.offerUndoPurge(i18n.Tf("mail.purge.toast", len(purged)), purged, start)
			}
			if op == "archive" {
				p.offerUndoArchive(archived, start)
			}
		}
		for _, acc := range slices.Sorted(maps.Keys(byAcc)) {
			ids := byAcc[acc]
			accKeys := rowKeysByAcc[acc]
			if op == "junk" && !junk[acc] {
				skipped = append(skipped, names[acc])
				if sameLeaving() {
					p.finishLeaving(accKeys, false, startSeq)
				}
				continue
			}
			if why := a.unsupported(acc, core.ActionFeatures[op]); why != "" {
				a.toastAs(kit.ToastWarning, names[acc]+": "+why)
				if sameLeaving() {
					p.finishLeaving(accKeys, false, startSeq)
				}
				continue
			}
			pending++
			folder, from := archive[acc], int64(0)
			switch op {
			case "inbox":
				folder = inbox[acc]
			case "move":
				folder = targetFolder
			case "archive":
				if targetFolder != 0 && targetAcc == acc {
					folder = targetFolder
				}
			}
			if !search {
				from = v.FolderID
			}
			var undo core.ArchiveUndo
			a.writes.Chain(fmt.Sprintf("account:%d", acc), func(ctx context.Context) (err error) {
				undo, err = exec(ctx, op, ids, from, folder)
				return err
			}, func(err error) {
				moved := err == nil && (op != "archive" || len(undo.Moved) > 0)
				if sameLeaving() {
					p.finishLeaving(accKeys, moved, startSeq)
				}
				if _, noFolder := errors.AsType[*core.ErrNoRoleFolder](err); noFolder && op == "archive" {
					skipped = append(skipped, names[acc])
				} else if err != nil {
					failed += len(ids)
				} else if op == "purge" && !a.isArchiveID(acc) { // an archive's are gone at once: no undo
					purged = append(purged, ids...)
				} else if op == "archive" {
					archived = append(archived, undo)
				}
				if pending--; pending == 0 {
					finish()
				}
			})
		}
		if pending == 0 {
			finish()
		}
	})
}

// offerUndoPurge follows a permanent delete of ids queued after start: the
// reader closes if it showed only them, and a toast titled title offers to undo
// it for what is left of its window.
func (p *mailPage) offerUndoPurge(title string, ids []int64, start time.Time) {
	a := p.a
	p.closeReaderOf(ids)
	left := start.Add(core.UndoPurgeWindow).Sub(a.clock.Now())
	if left <= 0 {
		a.toast(title)
		return
	}
	a.addToast(ui.Toast{ID: fmt.Sprintf("purge-%d-%d", start.UnixNano(), ids[0]), Title: title,
		Action: i18n.T("compose.undo"), OnAction: func() { defer live.Bump(); p.undoPurge(ids) }, Timeout: left}, start.Add(core.UndoPurgeWindow))
}

// closeReaderOf closes the reader when what it shows is all among ids: the
// message it opened, else every message of its thread.
func (p *mailPage) closeReaderOf(ids []int64) {
	a := p.a
	if a.route.Page != PageMail || a.route.ThreadID == 0 {
		return
	}
	shown := p.reader.threadIDs
	if a.route.MessageID != 0 {
		shown = []int64{a.route.MessageID}
	}
	if len(shown) == 0 || slices.ContainsFunc(shown, func(id int64) bool { return !slices.Contains(ids, id) }) {
		return
	}
	a.setRoute(Route{Page: PageMail, View: a.route.View}) // in place: back must not reopen it
}

// undoPurge takes back the permanent delete of ids.
func (p *mailPage) undoPurge(ids []int64) {
	a := p.a
	var gone int
	a.do(func(ctx context.Context) (err error) {
		gone, err = a.svc.UndoPurge(ctx, ids)
		return err
	}, func(err error) {
		a.mailWritten()
		switch {
		case errors.Is(err, core.ErrPurgeTooLate):
			a.toastAs(kit.ToastWarning, i18n.T("mail.purge.too_late"))
		case err != nil:
			a.toastErr(err)
		case gone > 0:
			a.toastAs(kit.ToastWarning, i18n.Tf("mail.purge.partly_undone", gone))
		default:
			a.toast(i18n.T("mail.purge.undone"))
		}
		p.reload()
	})
}

// devHTML writes the original HTML, as received and unsanitized, of it (a
// thread's newest message) to a temporary file, for the list to copy its path.
// devSignIn shows the sign-in banner for the message, with its own code or
// link when it has one, else a sample, so the banner can be seen without
// waiting for real sign-in mail. Dev builds only.
// devSignIn previews the sign-in code card of it's newest message (link: its
// sign-in link card): the card is the backend tray's, so the backend shows it.
func (p *mailPage) devSignIn(it mailItem, link bool) {
	a := p.a
	a.do(func(ctx context.Context) error {
		id := it.ID
		if it.Thread {
			t, err := a.svc.GetThread(ctx, it.ID)
			if err != nil || len(t.Messages) == 0 {
				return err
			}
			id = t.Messages[len(t.Messages)-1].ID
		}
		return a.svc.DevPreviewSignInCode(ctx, id, link)
	}, func(err error) {
		if err != nil {
			a.toastErr(err)
		}
	})
}

func (p *mailPage) devHTML(it mailItem) {
	a := p.a
	var path string
	a.do(func(ctx context.Context) error {
		id := it.ID
		if it.Thread {
			t, err := a.svc.GetThread(ctx, it.ID)
			if err != nil {
				return err
			}
			if len(t.Messages) == 0 {
				return nil
			}
			id = t.Messages[len(t.Messages)-1].ID
		}
		var html string
		// The original waits for the account's lock, which a long sync holds: the stored HTML after a while.
		rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		raw, err := rawMessage(rctx, a.svc, id)
		cancel()
		if err == nil {
			parsed, err := gomail.Parse(raw)
			if err != nil {
				return err
			}
			html = parsed.HTML
		} else if html, err = a.svc.StoredHTML(ctx, id); err != nil { // offline, or no credentials (a synced dev database)
			return err
		}
		dir, err := a.tempDir(a.plat.TempDir())
		if err != nil {
			return err
		}
		path = filepath.Join(dir, fmt.Sprintf("message-%d.html", id))
		return os.WriteFile(path, []byte(html), 0o600)
	}, func(err error) {
		if err != nil {
			a.toastErr(err)
			return
		}
		p.devPath = path
	})
}

// listDrafts appends the account's drafts to ds, a page at a time: in one
// Local API result, big drafts together fail as too large (#1088).
func listDrafts(ctx context.Context, svc Service, accountID int64, ds []core.Draft) ([]core.Draft, error) {
	cursor := ""
	for {
		page, err := svc.ListDraftsPage(ctx, accountID, cursor, 0)
		if err != nil {
			return ds, err
		}
		ds = append(ds, page.Drafts...)
		if cursor = page.NextCursor; cursor == "" {
			return ds, nil
		}
	}
}
