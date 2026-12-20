package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"strings"
	"testing"
	"time"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/internal/live"
)

// perfRow is one scenario of TestPerfReport, per operation.
type perfRow struct {
	Name     string  `json:"name"`
	Ops      int     `json:"ops"`
	Bindings float64 `json:"bindings"`
	Made     float64 `json:"made"`
	Measured float64 `json:"measured"`
	Shaped   float64 `json:"shaped"`
	Painted  float64 `json:"painted"`
	Restyled float64 `json:"restyled"`
	Allocs   float64 `json:"allocs"`
	AllocKB  float64 `json:"alloc_kb"`
	CPUus    float64 `json:"cpu_us"`
	WallUs   float64 `json:"wall_us"`
	Bumps    float64 `json:"bumps"`
}

// TestPerfReport measures what the interface does per change and at idle
// on a realistic mailbox: three accounts, one with 1,500 messages, the
// unified inbox listed and a conversation open. It runs only with
// GODWIT_PERF=1 and writes its numbers to GODWIT_PERF_OUT (JSON) when set;
// GODWIT_PERF_PROF=<dir> writes CPU and allocation profiles of the Bumps.
// Allocations and CPU are the process's: the backend serving the App's
// calls runs in it too. What the App posts runs in the window with no
// Bump of the harness's, as in the app (harness.inWindow). The Tester
// checks every read of the theme in a view's body (Untracked), which a
// window does not: its CPU is above an app's, its counts are the same.
func TestPerfReport(t *testing.T) {
	if os.Getenv("GODWIT_PERF") == "" {
		t.Skip("GODWIT_PERF=1 runs the interface's performance report")
	}
	var accs []core.Account
	h := newHarnessWith(t, nil, func(e *coretest.Env) {
		for i, spec := range []struct {
			email string
			scale coretest.Scale
		}{
			{"big@example.com", coretest.Scale{Name: "big", Accounts: 1, Folders: 8, Messages: 1500}},
			{"work@example.com", coretest.Scale{Name: "work", Accounts: 1, Folders: 6, Messages: 300}},
			{"home@example.com", coretest.Scale{Name: "home", Accounts: 1, Folders: 5, Messages: 80}},
		} {
			acc := e.AddAccount(t, spec.email, coretest.Seeded(spec.scale, coretest.DefaultSeed+int64(i)))
			if err := e.Svc.SyncNow(context.Background(), acc.ID); err != nil {
				t.Fatal(err)
			}
			accs = append(accs, acc)
		}
	})
	h.inWindow = true // what the App posts runs in the window, as in the app
	h.until("the mail page", func() bool { return h.app.loaded && h.app.route.Page == PageMail && !h.app.mail.list.loading })
	h.waitMail("the list", func() bool { return len(h.items()) >= 50 })
	p := h.app.mail
	first := h.items()[0]
	h.openThread(first.ID)
	h.until("the reader", func() bool { return p.reader.loaded && len(p.reader.msgs) > 0 })
	settle := func() {
		for range 5 {
			h.advance(time.Second)
			h.tt.Advance(time.Second)
		}
	}
	// A first sync status, so its age shows and ticks.
	for _, acc := range accs {
		id := acc.ID
		h.app.onUI(func() { h.app.onEvent(events.Event{Type: events.SyncStarted, AccountID: id}) })
		h.app.onUI(func() { h.app.onEvent(events.Event{Type: events.SyncFinished, AccountID: id}) })
	}
	settle()

	var rows []perfRow
	measure := func(name string, n int, op func(i int)) perfRow {
		runtime.GC()
		var m0, m1 runtime.MemStats
		runtime.ReadMemStats(&m0)
		s0, c0, w0, r0 := h.tt.Stats(), cpuNow(), time.Now(), live.Rev()
		for i := range n {
			op(i)
		}
		w1, c1 := time.Now(), cpuNow()
		s1 := h.tt.Stats()
		bumps := live.Rev() - r0
		runtime.ReadMemStats(&m1)
		f := float64(n)
		row := perfRow{Name: name, Ops: n,
			Bindings: float64(s1.Bindings-s0.Bindings) / f, Made: float64(s1.Made-s0.Made) / f,
			Measured: float64(s1.Measured-s0.Measured) / f, Shaped: float64(s1.Shaped-s0.Shaped) / f,
			Painted: float64(s1.Painted-s0.Painted) / f, Restyled: float64(s1.Restyled-s0.Restyled) / f,
			Allocs: float64(m1.Mallocs-m0.Mallocs) / f, AllocKB: float64(m1.TotalAlloc-m0.TotalAlloc) / 1024 / f,
			CPUus: float64((c1 - c0).Microseconds()) / f, WallUs: float64(w1.Sub(w0).Microseconds()) / f,
			Bumps: float64(bumps) / f}
		rows = append(rows, row)
		return row
	}

	// The cost of the global revision alone: what any posted function pays.
	prof := os.Getenv("GODWIT_PERF_PROF")
	var stopProf func()
	if prof != "" {
		os.MkdirAll(prof, 0o755)
		f, err := os.Create(filepath.Join(prof, "bump.cpu.pprof"))
		if err != nil {
			t.Fatal(err)
		}
		pprof.StartCPUProfile(f)
		if os.Getenv("GODWIT_PERF_MEMPROF") != "" {
			runtime.MemProfileRate = 4096
		}
		stopProf = func() {
			pprof.StopCPUProfile()
			f.Close()
			mf, _ := os.Create(filepath.Join(prof, "bump.mem.pprof"))
			pprof.Lookup("allocs").WriteTo(mf, 0)
			mf.Close()
			runtime.MemProfileRate = 512 * 1024
		}
	}
	measure("bump (empty, + frame)", 100, func(int) {
		live.Bump()
		h.tt.Frame()
	})
	if stopProf != nil {
		stopProf()
	}
	measure("posted no-op (onUI)", 100, func(int) {
		h.app.onUI(func() {})
		h.drain()
		h.tt.Frame()
	})
	// Sync status: an account starts and finishes a round with nothing new.
	big := accs[0].ID
	measure("sync start+finish", 20, func(int) {
		h.app.onUI(func() { h.app.onEvent(events.Event{Type: events.SyncStarted, AccountID: big}) })
		h.drain()
		h.tt.Frame()
		h.app.onUI(func() { h.app.onEvent(events.Event{Type: events.SyncFinished, AccountID: big}) })
		h.drain()
		h.tt.Frame()
	})
	// "synced 3 minutes ago": a minute on both clocks.
	measure("minute tick", 5, func(int) {
		h.clock.advance(time.Minute)
		h.drain()
		h.tt.Advance(time.Minute)
	})
	// New mail: delivered and synced in the backend, then the App's refresh.
	measure("new mail (sync to list)", 5, func(i int) {
		subj := fmt.Sprintf("perf arrival %d", i)
		h.env.Deliver(t, big, "INBOX", coretest.Msg("Bob <bob@example.org>", accs[0].Email, subj, "hello "+subj))
		h.waitMail(subj, func() bool {
			for _, it := range h.items() {
				if strings.Contains(it.Subject, subj) {
					return true
				}
			}
			return false
		})
		settle()
	})
	// Scrolling the list by a few rows.
	listAt, ok := h.tt.Find(h.items()[3].Subject)
	if !ok {
		t.Fatalf("no row %q", h.items()[3].Subject)
	}
	measure("scroll list 120 px", 20, func(i int) {
		dy := float32(120)
		if i%2 == 1 {
			dy = -120
		}
		h.tt.Scroll(listAt.Center(), 0, dy)
		h.tt.Frame()
	})
	// Opening the next message.
	measure("open message", 6, func(i int) {
		it := h.items()[1+i]
		h.openThread(it.ID)
		h.until("the reader", func() bool { return p.reader.loaded && len(p.reader.msgs) > 0 })
		settle()
	})
	// Typing in the list's search.
	openListSearch(h)
	h.tt.Frame()
	measure("type in search (per key)", 12, func(i int) {
		h.tt.Type(string(rune('a' + i)))
		h.drain()
		h.tt.Frame()
	})
	p.searchOpen, p.query = false, ""
	live.Bump()
	settle()

	// Idle: an hour on both clocks with nothing happening.
	measure("idle (per minute)", 60, func(int) {
		h.clock.advance(time.Minute)
		h.drain()
		h.tt.Advance(time.Minute)
	})

	var b strings.Builder
	fmt.Fprintf(&b, "\n%-26s %4s %9s %7s %8s %7s %8s %9s %9s %8s %8s %6s\n", "scenario", "ops", "bindings", "made", "measured", "shaped", "painted", "allocs", "alloc KB", "cpu µs", "wall µs", "bumps")
	for _, r := range rows {
		fmt.Fprintf(&b, "%-26s %4d %9.0f %7.0f %8.0f %7.0f %8.0f %9.0f %9.1f %8.0f %8.0f %6.2f\n", r.Name, r.Ops, r.Bindings, r.Made, r.Measured, r.Shaped, r.Painted, r.Allocs, r.AllocKB, r.CPUus, r.WallUs, r.Bumps)
	}
	h.clock.mu.Lock()
	var due []string
	for _, tm := range h.clock.timers {
		if !tm.stopped {
			due = append(due, tm.at.Sub(h.clock.now).Round(time.Second).String())
		}
	}
	h.clock.mu.Unlock()
	next, _ := h.tt.NextTimer()
	fmt.Fprintf(&b, "idle: window timers %d (next in %s), app timers %v, frame requested %v, animating %v\n",
		h.tt.Timers(), next, due, h.tt.FrameRequested(), h.tt.Animating())
	t.Log(b.String())
	if out := os.Getenv("GODWIT_PERF_OUT"); out != "" {
		data, _ := json.MarshalIndent(rows, "", "  ")
		if err := os.WriteFile(out, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
