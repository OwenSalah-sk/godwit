package mailsync

import (
	"testing"
	"time"

	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/core/events"
	"github.com/stretchr/testify/require"
)

func TestSyncProgressCountsContentAcrossFolders(t *testing.T) {
	var p roundProgress
	p.folder("Inbox", 0, 3)
	p.stored(backend.Page{Changes: []backend.Change{
		backend.MessageAppeared{Content: &backend.Content{Size: 123}},
		backend.MessageAppeared{}, // already on disk; only its location changed
		backend.FlagsChanged{},
	}})
	first := p.snapshot(3 * time.Second)
	p.folder("Archive", 1, 3)
	p.stored(backend.Page{Changes: []backend.Change{backend.MessageAppeared{Content: &backend.Content{Size: 456}}}})
	require.Equal(t, events.Progress{Folder: "Inbox", Messages: 1, Bytes: 123, Elapsed: 3 * time.Second, FoldersTotal: 3}, first)
	require.Equal(t, events.Progress{Folder: "Archive", Messages: 2, Bytes: 579, Elapsed: 4 * time.Second, FoldersDone: 1, FoldersTotal: 3}, p.snapshot(4*time.Second))
}
