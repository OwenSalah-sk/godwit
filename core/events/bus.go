// Package events is a lossy in-process event bus for UI notifications.
// It is not a reliable delivery channel; plugin hooks read the database cursor instead.
package events

import (
	"slices"
	"sync"
	"time"
)

// Progress is a snapshot for one account's current sync round. Bytes counts
// message sizes, not wire traffic. A zero folder total means unknown.
type Progress struct {
	Folder                    string
	Messages                  int
	Bytes                     int64
	Elapsed                   time.Duration
	FoldersDone, FoldersTotal int
}

const (
	MessageReceived     = "message.received"
	MessagesChanged     = "messages.changed"
	SyncStarted         = "sync.started"
	SyncProgress        = "sync.progress"
	SyncFinished        = "sync.finished"
	SyncFailed          = "sync.failed"
	OutboxChanged       = "outbox.changed"
	SettingsChanged     = "settings.changed"
	SkillsChanged       = "skills.changed"
	ApprovalsChanged    = "approvals.changed"
	RunsChanged         = "runs.changed" // a run of an ask conversation started or ended
	PluginsChanged      = "plugins.changed"
	MCPChanged          = "mcp.changed"
	LabelsChanged       = "labels.changed"
	SignaturesChanged   = "signatures.changed"
	ModelsChanged       = "models.changed"        // a plugin model's files were downloaded or removed
	MCPSendsChanged     = "mcp_sends.changed"     // godwit mcp's send requests waiting for the user changed
	ImportProgress      = "import.progress"       // an .eml import into AccountID handled Done of Total files
	AddressBooksChanged = "address_books.changed" // address books, collections, order or synced cards changed
	DraftsChanged       = "drafts.changed"        // a draft was created or deleted, or a program changed one (ADR 0043)
	IdentitiesChanged   = "identities.changed"    // an account's 发件身份 were added, changed or removed (ADR 0047)
	SimpleLoginChanged  = "simplelogin.changed"   // the SimpleLogin integration's settings, cached aliases or mailboxes changed (ADR 0053)
	MCPHTTPChanged      = "mcp_http.changed"      // the MCP endpoint over HTTP started, stopped or failed, or its token changed (ADR 0057)
	CleanupChanged      = "cleanup.changed"       // a cleanup list or batch of the cleanup record was made, undone or finalized (ADR 0071)
	// DraftConflict: a server draft of AccountID changed both here and in
	// another app, or another app removed it (ADR 0050); Kind says which:
	// server_newer, local_newer or server_gone.
	DraftConflict = "drafts.conflict"
	// NotificationClicked: the backend got a click on notification Notification
	// while a ui client is connected; the interface opens what it shows. With
	// none, the backend starts the interface for it instead.
	NotificationClicked = "notification.clicked"
	// QuitRequested: Quit was chosen in the backend's tray; the interface quits as its own Quit does.
	QuitRequested = "quit.requested"
	// BackendStopping: the backend is about to stop on purpose (a quit, the
	// session ending, an interface's stop). A connected interface quits too,
	// saving what it can meanwhile, and does not take the connection's end
	// for the backend lost.
	BackendStopping = "backend.stopping"
	// OpenRequested and ComposeRequested: Open or Compose was chosen in the
	// backend's tray while a ui client is connected; the interface shows its
	// main window, or a new compose window. An OpenRequested with Open set
	// asks for that instead, as `godwit --open` does: a draft or message a
	// program asked to show (core.OpenTarget), or a godwit: or mailto: URL
	// the system handed the backend.
	OpenRequested    = "open.requested"
	ComposeRequested = "compose.requested"
	// SignInCodePreview: a development build's interface asked to preview
	// MessageIDs[0]'s sign-in code card (Kind "link": its sign-in link card);
	// the backend's tray, which the card belongs to, shows it.
	SignInCodePreview = "signin_code.preview"
	// AccountsChanged: account AccountID's own row changed (its status,
	// features, settings or position), or the account was added or removed.
	AccountsChanged = "accounts.changed"
	// FoldersChanged: the user added, renamed or removed a folder of account
	// AccountID, or gave a folder a role. A sync round's folder changes come
	// with its sync.finished.
	FoldersChanged = "folders.changed"
	// Dropped: this subscriber's queue lost at least one event before this
	// one (Publish). The subscriber pulls core.Service.Changes, or re-reads
	// everything. The Bus makes it; nobody publishes it.
	Dropped = "events.dropped"
)

// Command reports whether an event of type t asks the interface to do
// something (a click, the tray's Open, Compose or Quit, the backend stopping) rather than telling it
// what changed: a reader that falls behind may lose the latter only.
func Command(t string) bool {
	return t == NotificationClicked || t == QuitRequested || t == BackendStopping || t == OpenRequested || t == ComposeRequested || t == SignInCodePreview
}

// kept reports whether a full queue keeps an event of type t: a command, or
// the Dropped marker, which stands for every event lost before it.
func kept(t string) bool { return Command(t) || t == Dropped }

// subscriberBuffer is the per-subscriber queue capacity.
const subscriberBuffer = 64

// Event describes something that happened. Only IDs are carried, never IMAP UIDs.
type Event struct {
	Type       string
	AccountID  int64
	FolderID   int64
	ThreadIDs  []int64
	MessageIDs []int64
	Error      string
	// Kind is a sync.failed's conn.FailureKind (dns, connect, timeout, tls,
	// auth, protocol), or empty when the connection was fine; a
	// drafts.conflict's kind of conflict.
	Kind string
	// ConversationID is set on approvals.changed and runs.changed.
	ConversationID int64
	// Done and Total are set on import.progress.
	Done, Total int
	// Notification is set on notification.clicked: the clicked notification's ID.
	Notification string
	// Open is set on an open.requested for something other than the main
	// window: what `godwit --open` would open.
	Open string
	// DraftID is set on a drafts.changed that changed one draft's content
	// outside its compose window (Wit's edit_draft): one open on it reloads.
	DraftID  int64
	Progress *Progress `json:",omitempty"`
}

// Bus fans events out to subscribers. Publish never blocks.
type Bus struct {
	mu   sync.Mutex
	next uint64
	subs map[uint64]*sub
	tap  func(Event)
}

// sub is one subscriber. Events go straight into out while it has room and
// nothing waits before them; past that they queue in q (under the Bus's
// lock), which the forwarder hands on in order.
type sub struct {
	out  chan Event    // buffered subscriberBuffer
	q    []Event       // waiting for room in out
	busy bool          // the forwarder holds q's head, sending it
	wake chan struct{} // q grew; buffered 1
	done chan struct{} // closed by unsubscribe
}

// New returns an empty Bus.
func New() *Bus {
	return &Bus{subs: make(map[uint64]*sub)}
}

// Subscribe returns a channel of events and a func that unsubscribes it.
// The unsubscribe func closes the channel and is safe to call more than once.
func (b *Bus) Subscribe() (<-chan Event, func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	id := b.next
	b.next++
	s := &sub{out: make(chan Event, subscriberBuffer), wake: make(chan struct{}, 1), done: make(chan struct{})}
	b.subs[id] = s
	go b.forward(s)
	return s.out, func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if _, ok := b.subs[id]; ok {
			delete(b.subs, id)
			close(s.done)
		}
	}
}

// Tap makes f see every event Publish gets, before any subscriber, in the
// order Publish took them. f runs under the Bus's lock, so it must be fast
// and must not publish. Core's change journal (ADR 0051) is the tap: unlike a
// subscriber, it never loses an event.
func (b *Bus) Tap(f func(Event)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.tap = f
}

// forward hands s's queue on to s.out, oldest first, until unsubscribed.
func (b *Bus) forward(s *sub) {
	defer close(s.out)
	for {
		b.mu.Lock()
		if len(s.q) == 0 {
			s.busy = false
			b.mu.Unlock()
			select {
			case <-s.wake:
				continue
			case <-s.done:
				return
			}
		}
		e := s.q[0]
		s.q = s.q[1:]
		s.busy = true // Publish must not pass e
		b.mu.Unlock()
		select {
		case s.out <- e:
		case <-s.done:
			return
		}
	}
}

// Publish delivers e to every subscriber without blocking. Past a full out,
// a subscriber's queue keeps at most subscriberBuffer events, losing its
// oldest that is not a Command (UI only, lossy by design; plugins read the
// database cursor): the tray's Open or Quit and clicks survive a burst. The
// first event lost becomes a Dropped marker in its place, so the subscriber
// learns of the loss in order; one marker stands for every loss before it.
// The tap (Tap) sees e first, in the same order for every publisher.
func (b *Bus) Publish(e Event) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.tap != nil {
		b.tap(e)
	}
	for _, s := range b.subs {
		if !s.busy && len(s.q) == 0 {
			select {
			case s.out <- e: // at once, as a reader polling right after expects
				continue
			default:
			}
		}
		s.q = append(s.q, e)
		if len(s.q) > subscriberBuffer {
			i := 0
			for i < len(s.q)-1 && kept(s.q[i].Type) {
				i++
			}
			// A marker can only sit in the kept head of the queue, before i.
			if slices.ContainsFunc(s.q[:i], func(e Event) bool { return e.Type == Dropped }) {
				s.q = slices.Delete(s.q, i, i+1)
			} else {
				// The marker takes the lost event's place, and the next
				// event that may go makes room for it, so the queue stays
				// within subscriberBuffer.
				s.q[i] = Event{Type: Dropped}
				j := i + 1
				for j < len(s.q)-1 && kept(s.q[j].Type) {
					j++
				}
				if j < len(s.q)-1 {
					s.q = slices.Delete(s.q, j, j+1)
				}
			}
		}
		select {
		case s.wake <- struct{}{}:
		default:
		}
	}
}
