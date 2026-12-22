package core

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/egoist/mygo/plugins/sqlite"

	"github.com/godwit-email/godwit/core/events"
)

// The change journal (ADR 0051) records what each published event says
// changed, so a client can ask for everything that changed since it last
// looked (Changes) instead of re-reading all. The Bus feeds it synchronously
// (events.Bus.Tap), so it sees every event in publish order and never loses
// one, unlike a subscriber's queue. It holds ids and flags only and never
// reads the database.
//
// A publisher publishes after the commit it reports. Then a client that read
// generation g has seen, in the data it re-read after that, every commit of
// an entry up to g; a commit published later gets a later generation.

// Delta is what changed after a generation: the union of the journal's
// entries since then. Each list is sorted and holds each id once.
type Delta struct {
	// Generation is the journal's newest generation: pass it to the next
	// Changes call.
	Generation uint64
	// Reset: the journal no longer holds every change since the asked
	// generation (it rolled over, or the generation is not one of this
	// backend's). The client re-reads everything; the other fields are empty.
	Reset bool
	// Accounts whose own rows changed (status, features, settings, order),
	// or that were added or removed. AllAccounts: a change named no account.
	Accounts    []int64
	AllAccounts bool
	// Mail lists accounts whose mail changed: their folders and counts may
	// differ. AllMail: a mail change named no account.
	Mail    []int64
	AllMail bool
	// Folders an event named, a hint inside Mail.
	Folders []int64
	// Threads whose messages, flags, labels or view state changed.
	// AllThreads: a change did not name all of its threads, so any thread,
	// list or count may differ.
	Threads    []int64
	AllThreads bool
	// Messages an event named, a hint: each one's thread is in Threads
	// unless AllThreads.
	Messages []int64
	// The flags: something of that kind changed. SenderLists come with
	// Settings, and Views with Labels, while one event serves both.
	Settings, SenderLists, Labels, Views, Signatures, AddressBooks          bool
	Outbox, Drafts, Models, Skills, Plugins, MCP, Approvals, Runs, MCPSends bool
}

// topic is one of Delta's flags, or a wildcard, as a bit.
type topic uint32

const (
	tReset topic = 1 << iota // an event of a type the journal does not know
	tAllAccounts
	tAllMail
	tAllThreads
	tSettings
	tSenderLists
	tLabels
	tViews
	tSignatures
	tAddressBooks
	tOutbox
	tDrafts
	tModels
	tSkills
	tPlugins
	tMCP
	tApprovals
	tRuns
	tMCPSends
	tSimpleLogin // with AllMail and AllThreads; replyChanges skips it
)

// Journal bounds: at most journalEntries entries and journalIDs ids in all,
// the oldest going first. An event that names more than journalEntryIDs
// threads or messages keeps none of them and says AllThreads instead (or
// drops its message hint), so one large sync round cannot push the rest out.
// Worst case: 4,096 entries of 80 bytes and 49,152 ids of 8 bytes, < 1 MiB.
const (
	journalEntries  = 4096
	journalIDs      = 48 * 1024
	journalEntryIDs = 1024
)

// journalEntry is one published event's change set.
type journalEntry struct {
	gen      uint64
	topics   topic
	account  int64 // the account whose row changed, or 0
	mail     int64 // the account whose mail changed, or 0
	folder   int64
	threads  []int64
	messages []int64
}

func (e *journalEntry) ids() int { return len(e.threads) + len(e.messages) }

// journal is the change journal: a ring of entries, newest last.
type journal struct {
	mu    sync.Mutex
	gen   uint64         // the newest entry's generation
	floor uint64         // every entry after floor is held
	buf   []journalEntry // ring, grown up to journalEntries
	head  int            // buf index of the oldest entry
	n     int            // entries held
	ids   int            // ids held in all
}

// newJournal starts a journal at base, which a client of an earlier
// backend cannot have seen: its generations are below base, so it gets
// Reset.
func newJournal(base uint64) *journal { return &journal{gen: base, floor: base} }

// newServiceJournal starts the Service's journal at the start time in
// nanoseconds, above the generations of any earlier backend on this machine.
func newServiceJournal() *journal { return newJournal(uint64(time.Now().UnixNano())) }

// record adds e's change set as the next generation. The Bus calls it
// under its lock, so generations follow publish order.
func (j *journal) record(e events.Event) {
	ent, ok := classify(e)
	if !ok {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.gen++
	ent.gen = j.gen
	for j.n > 0 && (j.n == journalEntries || j.ids+ent.ids() > journalIDs) {
		j.evict()
	}
	if j.n == len(j.buf) { // full below journalEntries: grow, oldest first
		buf := make([]journalEntry, min(max(2*len(j.buf), 64), journalEntries))
		for i := range j.n {
			buf[i] = j.buf[(j.head+i)%len(j.buf)]
		}
		j.buf, j.head = buf, 0
	}
	j.buf[(j.head+j.n)%len(j.buf)] = ent
	j.n++
	j.ids += ent.ids()
}

// evict drops the oldest entry.
func (j *journal) evict() {
	old := &j.buf[j.head]
	j.floor = old.gen
	j.ids -= old.ids()
	*old = journalEntry{}
	j.head = (j.head + 1) % len(j.buf)
	j.n--
}

// changes returns the union of the entries after since.
func (j *journal) changes(since uint64) Delta {
	j.mu.Lock()
	defer j.mu.Unlock()
	d := Delta{Generation: j.gen}
	if since < j.floor || since > j.gen {
		d.Reset = true
		return d
	}
	var topics topic
	accounts, mail, folders, threads, messages := idSet{}, idSet{}, idSet{}, idSet{}, idSet{}
	for i := j.n - 1; i >= 0; i-- {
		e := &j.buf[(j.head+i)%len(j.buf)]
		if e.gen <= since {
			break
		}
		topics |= e.topics
		accounts.add(e.account)
		mail.add(e.mail)
		folders.add(e.folder)
		threads.add(e.threads...)
		messages.add(e.messages...)
	}
	if topics&tReset != 0 {
		return Delta{Generation: j.gen, Reset: true}
	}
	d.Accounts, d.Mail, d.Folders, d.Threads, d.Messages = accounts.list(), mail.list(), folders.list(), threads.list(), messages.list()
	on := func(t topic) bool { return topics&t != 0 }
	d.AllAccounts, d.AllMail, d.AllThreads = on(tAllAccounts), on(tAllMail), on(tAllThreads)
	d.Settings, d.SenderLists, d.Labels, d.Views = on(tSettings), on(tSenderLists), on(tLabels), on(tViews)
	d.Signatures, d.AddressBooks = on(tSignatures), on(tAddressBooks)
	d.Outbox, d.Drafts, d.Models, d.Skills, d.Plugins = on(tOutbox), on(tDrafts), on(tModels), on(tSkills), on(tPlugins)
	d.MCP, d.Approvals, d.Runs, d.MCPSends = on(tMCP), on(tApprovals), on(tRuns), on(tMCPSends)
	return d
}

// idSet collects nonzero ids.
type idSet map[int64]struct{}

func (s idSet) add(ids ...int64) {
	for _, id := range ids {
		if id != 0 {
			s[id] = struct{}{}
		}
	}
}

func (s idSet) list() []int64 {
	if len(s) == 0 {
		return nil
	}
	out := make([]int64, 0, len(s))
	for id := range s {
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

// classify is what e says changed; ok false: e changes no stored state (a
// command, a progress or sync-start notice). A type it does not know is a
// Reset, so a new event type cannot be lost: TestJournalKnowsEveryEvent
// makes it get a case here.
func classify(e events.Event) (ent journalEntry, ok bool) {
	switch e.Type {
	case events.MessageReceived, events.MessagesChanged:
		mailEntry(&ent, e)
	case events.SyncFinished:
		// A round can add, rename or remove folders, which no other event
		// names, and the account's count of synced folders is in its row.
		ent.account, ent.mail = e.AccountID, e.AccountID
		if e.AccountID == 0 {
			ent.topics |= tAllAccounts | tAllMail
		}
	case events.FoldersChanged: // a role moves mail between the inbox, trash and views
		ent.mail, ent.folder = e.AccountID, e.FolderID
		ent.topics |= tAllThreads
		if e.AccountID == 0 {
			ent.topics |= tAllMail
		}
	case events.LabelsChanged:
		// With thread ids: labels went on or off those threads' messages,
		// and the labels' counts moved. Without: a label itself changed, or
		// one event stands for a view (savedview.go) or an unnamed set of
		// threads.
		ent.topics |= tLabels
		if len(e.ThreadIDs) == 0 {
			ent.topics |= tViews | tAllThreads
		} else {
			threadsEntry(&ent, e)
		}
	case events.AccountsChanged:
		ent.account = e.AccountID
		if e.AccountID == 0 {
			ent.topics |= tAllAccounts
		}
	case events.IdentitiesChanged:
		// The account's 发件身份 (ADR 0047), and which mail is the user's:
		// the From column and 回复状态 count every identity's address.
		ent.account = e.AccountID
		ent.topics |= tAllThreads
		if e.AccountID == 0 {
			ent.topics |= tAllAccounts
		}
	case events.SimpleLoginChanged:
		// Its settings and cached aliases (ADR 0053) move which mail shows
		// in the inbox and its counts, and the names a conversation shows.
		ent.topics |= tSimpleLogin | tAllMail | tAllThreads
	case events.SettingsChanged: // the sender lists announce settings.changed too
		ent.topics |= tSettings | tSenderLists
	case events.SignaturesChanged: // an account's default signature is in its row
		ent.topics |= tSignatures | tAllAccounts
	case events.AddressBooksChanged: // the sidebar order of address books and accounts is one list
		ent.topics |= tAddressBooks | tAllAccounts
	case events.OutboxChanged:
		ent.topics |= tOutbox
	case events.DraftsChanged:
		ent.topics |= tDrafts
	case events.ModelsChanged:
		ent.topics |= tModels
	case events.SkillsChanged:
		ent.topics |= tSkills
	case events.PluginsChanged:
		ent.topics |= tPlugins
	case events.MCPChanged:
		ent.topics |= tMCP
	case events.ApprovalsChanged:
		ent.topics |= tApprovals
	case events.RunsChanged:
		ent.topics |= tRuns
	case events.MCPSendsChanged:
		ent.topics |= tMCPSends
	case events.SyncStarted, events.SyncFailed, events.SyncProgress, events.ImportProgress, events.Dropped, events.MCPHTTPChanged, events.DraftConflict, events.CleanupChanged:
		// A sync start or failure is a notice: what a failure writes (an
		// account's status, a conflict) publishes its own event, as a server
		// draft's conflict does (drafts.changed). An
		// import's messages come as messages.changed. MCP over HTTP's
		// listener and token are nothing the journal's readers show. The
		// cleanup record is read again when its page opens; what a cleanup
		// does to mail comes as messages.changed.
		return journalEntry{}, false
	default:
		if events.Command(e.Type) {
			return journalEntry{}, false
		}
		ent.topics |= tReset
	}
	return ent, true
}

// mailEntry fills ent for a mail event.
func mailEntry(ent *journalEntry, e events.Event) {
	ent.mail, ent.folder = e.AccountID, e.FolderID
	if e.AccountID == 0 {
		ent.topics |= tAllMail
	}
	if len(e.ThreadIDs) == 0 {
		ent.topics |= tAllThreads
		return
	}
	threadsEntry(ent, e)
}

// threadsEntry copies e's thread and message ids into ent, or says
// AllThreads when they are too many to keep.
func threadsEntry(ent *journalEntry, e events.Event) {
	if len(e.ThreadIDs) > journalEntryIDs {
		ent.topics |= tAllThreads
		return
	}
	ent.threads = slices.Clone(e.ThreadIDs)
	if len(e.MessageIDs) <= journalEntryIDs {
		ent.messages = slices.Clone(e.MessageIDs)
	}
}

// Changes returns what changed after generation since, as the change journal
// recorded it (ADR 0051): ids and flags to re-read, and the generation to ask
// from next time. since 0 or a generation the journal no longer covers gives
// Reset: re-read everything. It reads no mail; the interface calls it after
// an event, or after an events.Dropped marker, to refresh only what changed.
func (s *Service) Changes(ctx context.Context, since uint64) (Delta, error) {
	if err := ctx.Err(); err != nil {
		return Delta{}, err
	}
	return s.journal.changes(since), nil
}

// accountsChanged announces that account id's row changed, or that the
// account was added or removed (0: some accounts), after the write committed.
func (s *Service) accountsChanged(id int64) {
	s.bus.Publish(events.Event{Type: events.AccountsChanged, AccountID: id})
}

// execAccount runs a write of account id's row and announces it when it
// changed a row. A guarded write (AND status IS NOT ...) that changes
// nothing announces nothing, so a worker round that rewrites the same value
// does not wake the interface.
func (s *Service) execAccount(ctx context.Context, id int64, sql string, args ...any) (sqlite.Result, error) {
	r, err := s.db.Execute(ctx, sql, args...)
	if err == nil && r.Changes > 0 {
		s.accountsChanged(id)
	}
	return r, err
}
