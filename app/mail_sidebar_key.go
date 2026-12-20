package app

import (
	"encoding/binary"
	"hash/maphash"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/internal/i18n"
)

// sidebarKey sums up everything the mail sidebar reads as it is made, so
// that it is made anew only as something it shows changes, not on every
// Bump (a sync's progress, a row selected, the minute tick): a remake was
// most of a Bump's work. What the sidebar reads in a binding, a handler or
// a menu as it opens needs no place here; what it reads as it is made does,
// and a change to the sidebar that reads more must add it. The theme and
// its sizes make the whole view anew (App.View).
func (p *mailPage) sidebarKey() uint64 {
	a, h := p.a, &p.sideSum
	h.reset()
	h.str(i18n.Language())
	h.int(int64(a.route.Page))
	h.view(a.route.View)
	h.view(p.view)
	h.bool(p.searched)
	h.bool(p.viewEdit != nil)
	h.int(int64(p.inboxUnread()))
	h.int(int64(p.draftCount))
	h.int(int64(len(p.outbox)))
	h.int(int64(len(p.scheduled)))
	h.str(a.settings.SidebarOrder)
	h.bool(p.accountsOpen)
	h.bool(p.labelsOpen)
	h.bool(p.viewsOpen)
	h.int(int64(len(a.accounts)))
	for _, acc := range a.accounts {
		h.int(acc.ID)
		h.int(acc.ParentID)
		h.str(acc.Kind)
		h.str(accountName(acc))
		h.str(acc.Icon)
		h.str(acc.Provider)
		// The mark's badge (accountMark): only a failure or a status not ok
		// gives one, so others need no syncHealth, nor a remake as a sync
		// starts and ends.
		level := syncOK
		if _, failed := a.syncErr[acc.ID]; failed || acc.Status != "ok" {
			level = a.syncHealth(acc).level
		}
		h.bool(level == syncAction)
		h.bool(level == syncRetrying)
		icon, ok := a.customIcons[acc.ID]
		h.bool(ok && icon.key == acc.Icon && icon.img != nil)
		open, ok := a.settings.SidebarAccountsOpen[acc.ID]
		h.bool(open)
		h.bool(ok)
		h.fold(p.accOpen[acc.ID])
		h.fold(p.accLabelsOpen[acc.ID])
		closed := a.settings.SidebarFoldersClosed[acc.ID]
		h.int(int64(len(closed)))
		for _, path := range closed {
			h.str(path)
		}
		fs := p.folders[acc.ID]
		h.int(int64(len(fs)))
		for _, f := range fs {
			h.int(f.ID)
			h.int(f.AccountID)
			h.str(f.Name)
			h.str(f.Role)
			h.str(f.Delim)
			h.int(int64(f.Unread))
			h.int(int64(f.Total))
			h.int(int64(f.MailboxUnread))
		}
		h.labels(a.AccountLabels(acc.ID))
	}
	h.int(int64(len(a.identities)))
	for _, i := range a.identities {
		h.int(i.ID)
		h.int(i.AccountID)
		h.str(i.Email)
		h.str(i.Mailbox)
		h.int(int64(p.mailboxUnread[i.ID]))
	}
	h.int(int64(len(p.simpleLogin)))
	for _, b := range p.simpleLogin {
		h.int(b.AccountID)
		h.str(b.Alias)
		h.str(b.Name)
		h.int(int64(b.Unread))
	}
	h.int(int64(len(p.appleRelay)))
	for _, b := range p.appleRelay {
		h.int(b.AccountID)
		h.str(b.Alias)
		h.int(int64(b.Unread))
	}
	h.labels(a.labels)
	h.int(int64(len(p.views)))
	for _, v := range p.views {
		h.int(v.ID)
		h.str(v.Name)
		h.str(v.Icon)
		h.int(int64(v.Unread))
	}
	// The folded folders, in no order: each one's own sum, added up.
	var folds uint64
	for k, open := range p.folderOpen {
		var e sideSum
		e.reset()
		e.int(k.acc)
		e.str(k.path)
		e.fold(open)
		folds += e.sum()
	}
	h.int(int64(folds))
	return h.sum()
}

// sideSum is sidebarKey's running hash. Each string goes with its length
// and each list with its count, so that two different runs of values never
// write the same bytes.
type sideSum struct {
	h maphash.Hash
	b [8]byte
}

// sideSeed is the seed of every sideSum: the sums of one run compare.
var sideSeed = maphash.MakeSeed()

func (s *sideSum) reset() {
	s.h.SetSeed(sideSeed)
}

func (s *sideSum) sum() uint64 { return s.h.Sum64() }

func (s *sideSum) int(n int64) {
	binary.LittleEndian.PutUint64(s.b[:], uint64(n))
	s.h.Write(s.b[:])
}

func (s *sideSum) str(v string) {
	s.int(int64(len(v)))
	s.h.WriteString(v)
}

func (s *sideSum) bool(v bool) {
	if v {
		s.h.WriteByte(1)
	} else {
		s.h.WriteByte(0)
	}
}

// fold writes a fold's state: none yet (the default applies), open or not.
func (s *sideSum) fold(open *bool) {
	switch {
	case open == nil:
		s.h.WriteByte(2)
	default:
		s.bool(*open)
	}
}

func (s *sideSum) view(v core.View) {
	s.int(v.FolderID)
	s.str(v.Unified)
	s.int(v.LabelID)
	s.int(v.AccountID)
}

func (s *sideSum) labels(ls []core.Label) {
	s.int(int64(len(ls)))
	for _, l := range ls {
		s.int(l.ID)
		s.str(l.Name)
		s.str(l.Icon)
		s.str(l.Color)
		s.int(int64(l.Count))
		s.int(int64(l.Unread))
	}
}
