package mailsync

import (
	"sync"
	"time"

	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/core/events"
)

// A ticker keeps the elapsed time live even during a slow network read. Only
// the sync goroutine reads folders; the ticker takes a copy of the snapshot.
type roundProgress struct {
	mu    sync.Mutex
	value events.Progress
}

func (p *roundProgress) folder(name string, visited, total int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.value.Folder, p.value.FoldersDone, p.value.FoldersTotal = name, visited, total
}

func (p *roundProgress) stored(page backend.Page) {
	var n int
	var size int64
	for _, c := range page.Changes {
		if m, ok := c.(backend.MessageAppeared); ok && m.Content != nil {
			n++
			size += max(0, m.Content.Size)
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.value.Messages += n
	p.value.Bytes += size
}

func (p *roundProgress) snapshot(elapsed time.Duration) events.Progress {
	p.mu.Lock()
	defer p.mu.Unlock()
	v := p.value
	v.Elapsed = elapsed
	return v
}

func (p *roundProgress) start(bus *events.Bus, id int64) func() {
	start := time.Now()
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case now := <-ticker.C:
				if now.Sub(start) < 3*time.Second { // leave short background rounds quiet
					continue
				}
				v := p.snapshot(now.Sub(start))
				bus.Publish(events.Event{Type: events.SyncProgress, AccountID: id, Progress: &v})
			}
		}
	}()
	return func() {
		close(stop)
		<-done // no progress after SyncFinished or SyncFailed
	}
}
