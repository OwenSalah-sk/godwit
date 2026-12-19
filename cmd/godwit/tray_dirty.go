package main

import (
	"time"

	"github.com/godwit-email/godwit/core/events"
)

// trayDirty is what the tray must read again, from the events since its
// last read: only mail and its own settings change what it shows.
type trayDirty struct {
	settings bool
	codes    bool           // new mail, or a shown code ages out
	all      bool           // every account's inbox count
	accounts map[int64]bool // these accounts' inbox counts
	received bool           // new mail came: a sign-in code may show for signInCodeAge
	// codesMaybe: a change that can show or take away a sign-in code (a
	// label, a move out of the inbox). It reads the codes only while one
	// shows or mail came less than signInCodeAge ago (requestLoad).
	codesMaybe bool
}

func (d *trayDirty) add(o trayDirty) {
	d.settings = d.settings || o.settings
	d.codes = d.codes || o.codes
	d.all = d.all || o.all
	d.received = d.received || o.received
	d.codesMaybe = d.codesMaybe || o.codesMaybe
	for id := range o.accounts {
		if d.accounts == nil {
			d.accounts = map[int64]bool{}
		}
		d.accounts[id] = true
	}
}

func (d trayDirty) empty() bool { return !d.codesMaybe && !d.reads() }

// reads is whether d reads anything once codesMaybe is decided.
func (d trayDirty) reads() bool { return d.settings || d.codes || d.all || len(d.accounts) > 0 }

// trayEventDirty is what event ev makes the tray read again; zero for an
// event that changes nothing it shows.
//
// The tray shows the inbox unread count. It depends on the messages'
// flags, their folders, the deletes waiting and the server copies of
// drafts (folderUnread in core), and every writer of those names its
// account in its messages.changed. A messages.changed that names no
// account comes from writes the count does not read: a security rescan
// request and the user's classification (security status), reply deadlines and a
// saved view's marks (thread ids only). It reads nothing. Where the bus
// dropped events it sends events.Dropped, which reads everything again.
//
// The sign-in codes are recent inbox mail, found in it or by its Codes
// label (RecentSignInCodes): new mail reads them; a label change or a
// change of an account's mail may show or take one away (codesMaybe).
func trayEventDirty(ev events.Event) trayDirty {
	mail := func() trayDirty {
		if ev.AccountID == 0 {
			return trayDirty{all: true, codesMaybe: true}
		}
		return trayDirty{accounts: map[int64]bool{ev.AccountID: true}, codesMaybe: true}
	}
	switch ev.Type {
	case events.MessageReceived:
		d := mail()
		d.codes, d.received = true, true
		return d
	case events.MessagesChanged:
		if ev.AccountID == 0 {
			return trayDirty{}
		}
		return mail()
	case events.SyncFinished: // a sync's end: a new account's folders and roles
		return mail()
	case events.SettingsChanged: // also folder roles and accounts: read everything again
		return trayDirty{settings: true, all: true, codesMaybe: true}
	case events.PluginsChanged: // the sign-in codes plugin switched
		return trayDirty{codes: true}
	case events.LabelsChanged: // the classifier put new mail under Codes
		return trayDirty{codesMaybe: true}
	case events.Dropped: // stands for any event lost before it: read everything, as for new mail
		return trayDirty{settings: true, all: true, codes: true, received: true}
	}
	return trayDirty{}
}

// signInCodeAge is how long after its mail came a sign-in code shows
// (RecentSignInCodes).
const signInCodeAge = 15 * time.Minute

// trayLoadEvery is the shortest time between the starts of two of the
// tray's reads: a sync's burst of events makes one read per interval, not
// one per event.
const trayLoadEvery = 2 * time.Second

// trayFullEvery is how often at most a read of the tray reads every
// account's inbox count, whatever the events named: an event the bus
// dropped leaves a count stale for no longer than this, once mail events
// come again.
const trayFullEvery = time.Minute
