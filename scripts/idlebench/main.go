//go:build darwin || linux

// Command idlebench measures what a Godwit backend costs while it waits:
// three IMAP accounts on loopback servers that stay up (so IDLE runs, as
// against a real server), one of them with 1,500 messages. It starts the
// godwit binary given as --headless on a fresh data directory, adds the
// accounts over the Local API as the interface does, waits for their first
// sync, then samples for -idle: RSS, CPU, context switches and idle
// wakeups (top on macOS, /proc on Linux), the Go heap and goroutines
// (SIGUSR1, GODWIT_STARTUP_TRACE), SQL statements per minute
// (GODWIT_SQL_TRACE), and the events the interface would get. Then it
// delivers -arrivals messages, one at a time, and reports each one's cost.
//
// It runs on macOS too, unlike perfbench, and needs no fixture:
//
//	go build -o /tmp/godwit ./cmd/godwit
//	go run ./scripts/idlebench -godwit /tmp/godwit -idle 5m
//
// Nothing reaches the network or the user's keychain: credentials go to a
// file keyring in the work directory, and HOME points there too.
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"math"
	mrand "math/rand"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"
	"github.com/emersion/go-sasl"
	"github.com/emersion/go-smtp"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/uiclient"
)

const password = "idlebench-password"

func main() {
	bin := flag.String("godwit", "", "the godwit binary to measure (required)")
	work := flag.String("dir", "", "work directory (default: a new temporary one, removed at the end)")
	idle := flag.Duration("idle", 5*time.Minute, "how long to sample the idle backend")
	every := flag.Duration("sample", 10*time.Second, "sampling interval")
	settle := flag.Duration("settle", 30*time.Second, "wait after the first sync before sampling")
	arrivals := flag.Int("arrivals", 4, "messages delivered one at a time after the idle window")
	big := flag.Int("big", 1500, "messages in the largest account")
	out := flag.String("out", "", "write the report as JSON here")
	keep := flag.Bool("keep", false, "keep the work directory")
	flag.Parse()
	if *bin == "" {
		log.Fatal("idlebench: -godwit is required")
	}
	dir := *work
	if dir == "" {
		d, err := os.MkdirTemp("", "idlebench")
		if err != nil {
			log.Fatal(err)
		}
		dir = d
		if !*keep {
			defer os.RemoveAll(dir)
		}
	}
	rep, err := run(*bin, dir, *idle, *every, *settle, *arrivals, *big)
	if err != nil {
		log.Fatal(err)
	}
	rep.print(os.Stdout)
	if *out != "" {
		b, _ := json.MarshalIndent(rep, "", "  ")
		if err := os.WriteFile(*out, b, 0o644); err != nil {
			log.Fatal(err)
		}
	}
}

// sample is one reading of the backend.
type sample struct {
	At         float64 `json:"at_s"` // since sampling began
	RSSKB      int64   `json:"rss_kb"`
	CPUms      int64   `json:"cpu_ms"` // cumulative
	CSW        int64   `json:"csw"`    // cumulative context switches
	IdleWake   int64   `json:"idle_wakeups"`
	Threads    int64   `json:"threads"`
	HeapLive   int64   `json:"heap_live"`
	HeapObj    int64   `json:"heap_objects"`
	GoTotal    int64   `json:"go_total"`
	Released   int64   `json:"heap_released"`
	Goroutines int64   `json:"goroutines"`
	GCs        int64   `json:"gc_cycles"`
	Allocs     int64   `json:"alloc_bytes"` // cumulative
	AllocObjs  int64   `json:"alloc_objects"`
	SQL        int64   `json:"sql"`    // cumulative statements
	SQLBg      int64   `json:"sql_bg"` // of which background (no Local API call)
}

type arrival struct {
	Subject  string  `json:"subject"`
	PushMs   float64 `json:"push_ms"` // delivery to MessageReceived
	CPUms    int64   `json:"cpu_ms"`
	AllocKB  int64   `json:"alloc_kb"`
	Objects  int64   `json:"alloc_objects"`
	SQL      int64   `json:"sql"`
	Events   int     `json:"events"`
	RSSDelta int64   `json:"rss_delta_kb"`
}

type report struct {
	Binary     string         `json:"binary"`
	Accounts   []int          `json:"accounts"`
	SyncSecs   float64        `json:"first_sync_s"`
	Samples    []sample       `json:"samples"`
	Events     map[string]int `json:"idle_events"`
	SQLTop     []string       `json:"idle_sql_top"`
	Arrivals   []arrival      `json:"arrivals"`
	DBBytes    int64          `json:"db_bytes"`
	WALBytes   int64          `json:"wal_bytes"`
	GoVersion  string         `json:"go"`
	IdleMinute struct {
		CPUms    float64 `json:"cpu_ms"`
		CSW      float64 `json:"csw"`
		IdleWake float64 `json:"idle_wakeups"`
		SQL      float64 `json:"sql"`
		SQLBg    float64 `json:"sql_bg"`
		GCs      float64 `json:"gc_cycles"`
		AllocKB  float64 `json:"alloc_kb"`
	} `json:"idle_per_minute"`
}

func run(bin, dir string, idle, every, settle time.Duration, arrivals, big int) (*report, error) {
	rep := &report{Binary: bin, Events: map[string]int{}, GoVersion: runtime.Version()}
	plans := []struct {
		email string
		n     int
	}{{"big@idle.test", big}, {"work@idle.test", 300}, {"home@idle.test", 80}}
	var servers []*loopMail
	for i, p := range plans {
		m, err := startLoopMail(p.email, genMail(int64(i+1), p.email, p.n))
		if err != nil {
			return nil, err
		}
		defer m.Close()
		servers = append(servers, m)
		rep.Accounts = append(rep.Accounts, p.n)
	}
	data := filepath.Join(dir, "d") // short: the Local API's socket path has a limit of about 100 bytes
	home := filepath.Join(dir, "home")
	for _, d := range []string{data, home} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, err
		}
	}
	key := make([]byte, 32)
	rand.Read(key)
	keyFile := filepath.Join(dir, "keyring.key")
	if err := os.WriteFile(keyFile, []byte(hex.EncodeToString(key)+"\n"), 0o600); err != nil {
		return nil, err
	}
	trace, sqlPath, logPath := filepath.Join(dir, "trace.log"), filepath.Join(dir, "sql.log"), filepath.Join(dir, "backend.log")
	logf, err := os.Create(logPath)
	if err != nil {
		return nil, err
	}
	defer logf.Close()
	cmd := exec.Command(bin, "--headless", "--data-dir", data, "--ui-started")
	env := []string{}
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		switch k {
		case "HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "DISPLAY", "WAYLAND_DISPLAY", "GODEBUG", "GOGC", "GOMEMLIMIT", "MYGO_ENV":
			continue
		}
		env = append(env, kv)
	}
	cmd.Env = append(env, "HOME="+home, "GODWIT_HEADLESS_DESKTOP=0", "GODWIT_KEYRING_FILE="+filepath.Join(dir, "keyring.bin"),
		"GODWIT_KEYRING_KEY_FILE="+keyFile, "GODWIT_STARTUP_TRACE="+trace, "GODWIT_SQL_TRACE="+sqlPath, "GODEBUG=gctrace=1")
	cmd.Stdout, cmd.Stderr = logf, logf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	pid := cmd.Process.Pid
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	defer func() {
		cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-exited:
		case <-time.After(10 * time.Second):
			cmd.Process.Kill()
			<-exited
		}
	}()
	ctx := context.Background()
	var cl *uiclient.Client
	for deadline := time.Now().Add(30 * time.Second); ; {
		if cl, err = uiclient.Dial(data, "idlebench"); err == nil {
			break
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("the backend never served: %v (log %s)", err, logPath)
		}
		select {
		case err := <-exited:
			return nil, fmt.Errorf("the backend exited: %v (log %s)", err, logPath)
		case <-time.After(50 * time.Millisecond):
		}
	}
	defer cl.Close()
	evs, unsub := cl.Subscribe()
	defer unsub()
	var evMu sync.Mutex
	counted := map[string]int{}
	received := make(chan int64, 64)
	go func() {
		for ev := range evs {
			evMu.Lock()
			counted[string(ev.Type)]++
			evMu.Unlock()
			if ev.Type == events.MessageReceived {
				select {
				case received <- ev.AccountID:
				default:
				}
			}
		}
	}()
	t0 := time.Now()
	var accIDs []int64
	for i, p := range plans {
		m := servers[i]
		acc, err := cl.AddAccount(ctx, core.AccountInput{Email: p.email, Name: p.email, Username: p.email, Password: password,
			IsDefault: i == 0, Sync: &core.SyncRange{},
			Receiving: core.Server{Protocol: "imap", Host: "127.0.0.1", Port: m.imapPort, Security: core.SecurityNone},
			Sending:   core.Server{Protocol: "smtp", Host: "127.0.0.1", Port: m.smtpPort, Security: core.SecurityNone}})
		if err != nil {
			return nil, fmt.Errorf("add %s: %w", p.email, err)
		}
		accIDs = append(accIDs, acc.ID)
	}
	// The interface's launch: accounts, settings, folders, the unified inbox.
	for {
		total, want := 0, 0
		for i, id := range accIDs {
			fs, err := cl.ListFolders(ctx, id)
			if err != nil {
				return nil, err
			}
			for _, f := range fs {
				total += f.Total
			}
			want += plans[i].n
		}
		if total >= want {
			break
		}
		if time.Since(t0) > 10*time.Minute {
			return nil, fmt.Errorf("first sync: %d of %d messages after 10 minutes", total, want)
		}
		time.Sleep(500 * time.Millisecond)
	}
	rep.SyncSecs = time.Since(t0).Seconds()
	log.Printf("idlebench: first sync of %d messages in %.1fs; settling %s", big+380, rep.SyncSecs, settle)
	cl.ListAccounts(ctx)
	cl.GetSettings(ctx)
	cl.SavedViews(ctx)
	cl.ListMessages(ctx, core.View{Unified: "inbox"}, "", 50)
	time.Sleep(settle)
	evMu.Lock()
	clear(counted)
	evMu.Unlock()

	tp := newTop(pid)
	defer tp.stop()
	read := func(at time.Time, start time.Time) sample {
		s := sample{At: at.Sub(start).Seconds()}
		s.RSSKB, s.CPUms = psRead(pid)
		s.CSW, s.IdleWake, s.Threads = tp.read()
		m := goMem(pid, trace+".mem")
		s.HeapLive, s.HeapObj, s.GoTotal, s.Released = m["/gc/heap/live:bytes"], m["/memory/classes/heap/objects:bytes"], m["/memory/classes/total:bytes"], m["/memory/classes/heap/released:bytes"]
		s.Goroutines, s.GCs = m["/sched/goroutines:goroutines"], m["/gc/cycles/total:gc-cycles"]
		s.Allocs, s.AllocObjs = m["/gc/heap/allocs:bytes"], m["/gc/heap/allocs:objects"]
		s.SQL, s.SQLBg, _ = sqlCount(sqlPath, nil)
		return s
	}
	start := time.Now()
	sqlFrom := time.Now().UnixNano()
	for at := start; ; at = at.Add(every) {
		if d := time.Until(at); d > 0 {
			time.Sleep(d)
		}
		rep.Samples = append(rep.Samples, read(time.Now(), start))
		s := rep.Samples[len(rep.Samples)-1]
		log.Printf("idlebench: %5.0fs rss %6d KB cpu %6d ms csw %7d idlew %6d heap %6.1f MB goroutines %d sql %d", s.At, s.RSSKB, s.CPUms, s.CSW, s.IdleWake, float64(s.HeapLive)/1e6, s.Goroutines, s.SQL)
		if time.Since(start) >= idle {
			break
		}
	}
	evMu.Lock()
	maps := map[string]int{}
	for k, v := range counted {
		maps[k] = v
	}
	evMu.Unlock()
	rep.Events = maps
	_, _, top := sqlCount(sqlPath, &sqlFrom)
	rep.SQLTop = top
	first, last := rep.Samples[0], rep.Samples[len(rep.Samples)-1]
	if mins := (last.At - first.At) / 60; mins > 0 {
		im := &rep.IdleMinute
		im.CPUms = float64(last.CPUms-first.CPUms) / mins
		im.CSW = float64(last.CSW-first.CSW) / mins
		im.IdleWake = float64(last.IdleWake-first.IdleWake) / mins
		im.SQL = float64(last.SQL-first.SQL) / mins
		im.SQLBg = float64(last.SQLBg-first.SQLBg) / mins
		im.GCs = float64(last.GCs-first.GCs) / mins
		im.AllocKB = float64(last.Allocs-first.Allocs) / 1024 / mins
	}

	// New mail, one at a time, pushed by IDLE.
	for i := range arrivals {
		subj := fmt.Sprintf("idlebench arrival %d", i+1)
		for len(received) > 0 {
			<-received
		}
		evMu.Lock()
		evBefore := 0
		for _, v := range counted {
			evBefore += v
		}
		evMu.Unlock()
		b := read(time.Now(), start)
		at := time.Now()
		raw := personal(mrand.New(mrand.NewSource(int64(1000+i))), plans[0].email, "Bob Stone <bob@idle.test>", subj, time.Now(), "", "")
		if err := servers[0].deliver("INBOX", raw); err != nil {
			return nil, err
		}
		push := math.NaN()
		wait := time.After(2 * time.Minute)
	waiting:
		for {
			select {
			case got := <-received:
				if got == accIDs[0] {
					push = float64(time.Since(at).Microseconds()) / 1000
					break waiting
				}
			case <-wait:
				break waiting
			}
		}
		time.Sleep(10 * time.Second) // what follows the round: counts, rules, the notifier
		a := read(time.Now(), start)
		evMu.Lock()
		evAfter := 0
		for _, v := range counted {
			evAfter += v
		}
		evMu.Unlock()
		rep.Arrivals = append(rep.Arrivals, arrival{Subject: subj, PushMs: push, CPUms: a.CPUms - b.CPUms,
			AllocKB: (a.Allocs - b.Allocs) / 1024, Objects: a.AllocObjs - b.AllocObjs, SQL: a.SQL - b.SQL,
			Events: evAfter - evBefore, RSSDelta: a.RSSKB - b.RSSKB})
	}
	rep.DBBytes = fileSize(filepath.Join(data, "godwit.db"))
	rep.WALBytes = fileSize(filepath.Join(data, "godwit.db-wal"))
	return rep, nil
}

func fileSize(p string) int64 {
	fi, err := os.Stat(p)
	if err != nil {
		return 0
	}
	return fi.Size()
}

func (r *report) print(w io.Writer) {
	fmt.Fprintf(w, "accounts %v, first sync %.1fs, db %.1f MB, wal %.1f MB\n", r.Accounts, r.SyncSecs, float64(r.DBBytes)/1e6, float64(r.WALBytes)/1e6)
	if len(r.Samples) > 0 {
		f, l := r.Samples[0], r.Samples[len(r.Samples)-1]
		var maxRSS int64
		for _, s := range r.Samples {
			maxRSS = max(maxRSS, s.RSSKB)
		}
		fmt.Fprintf(w, "idle %.0fs: rss %.1f → %.1f MB (max %.1f), heap live %.1f → %.1f MB, go total %.1f MB, released %.1f MB, goroutines %d → %d, threads %d\n",
			l.At-f.At, float64(f.RSSKB)/1024, float64(l.RSSKB)/1024, float64(maxRSS)/1024, float64(f.HeapLive)/1e6, float64(l.HeapLive)/1e6,
			float64(l.GoTotal)/1e6, float64(l.Released)/1e6, f.Goroutines, l.Goroutines, l.Threads)
	}
	im := r.IdleMinute
	fmt.Fprintf(w, "per idle minute: cpu %.0f ms, context switches %.0f, idle wakeups %.0f, sql %.1f (background %.1f), gc %.1f, alloc %.0f KB\n",
		im.CPUms, im.CSW, im.IdleWake, im.SQL, im.SQLBg, im.GCs, im.AllocKB)
	fmt.Fprintf(w, "idle events: %v\n", r.Events)
	for _, s := range r.SQLTop {
		fmt.Fprintf(w, "  sql %s\n", s)
	}
	for _, a := range r.Arrivals {
		fmt.Fprintf(w, "arrival %q: push %.0f ms, cpu %d ms, alloc %d KB (%d objects), sql %d, events %d, rss %+d KB\n",
			a.Subject, a.PushMs, a.CPUms, a.AllocKB, a.Objects, a.SQL, a.Events, a.RSSDelta)
	}
}

// psRead is the process's RSS in KB and CPU time in ms.
func psRead(pid int) (rssKB, cpuMs int64) {
	out, err := exec.Command("ps", "-o", "rss=,time=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return 0, 0
	}
	f := strings.Fields(string(out))
	if len(f) < 2 {
		return 0, 0
	}
	rssKB, _ = strconv.ParseInt(f[0], 10, 64)
	return rssKB, parseCPU(f[1])
}

// parseCPU reads ps's [[dd-]hh:]mm:ss[.cc].
func parseCPU(s string) int64 {
	days := 0.0
	if d, rest, ok := strings.Cut(s, "-"); ok {
		days, _ = strconv.ParseFloat(d, 64)
		s = rest
	}
	secs := 0.0
	for _, p := range strings.Split(s, ":") {
		v, _ := strconv.ParseFloat(p, 64)
		secs = secs*60 + v
	}
	return int64((days*86400 + secs) * 1000)
}

// goMem asks the backend for its runtime metrics (SIGUSR1) and reads them.
func goMem(pid int, path string) map[string]int64 {
	os.Remove(path)
	syscall.Kill(pid, syscall.SIGUSR1)
	m := map[string]int64{}
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		b, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(b), "\n") {
			if k, v, ok := strings.Cut(line, " "); ok {
				m[k], _ = strconv.ParseInt(v, 10, 64)
			}
		}
		return m
	}
	return m
}

// sqlCount counts the statements in the SQL trace, all and background
// (no Local API call); with from, also the 12 most frequent statements
// since then.
func sqlCount(path string, from *int64) (all, bg int64, top []string) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0, nil
	}
	defer f.Close()
	by := map[string]int{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		parts := strings.SplitN(sc.Text(), "\t", 5)
		if len(parts) < 5 {
			continue
		}
		all++
		if parts[3] == "" {
			bg++
		}
		if from != nil {
			if st, _ := strconv.ParseInt(parts[0], 10, 64); st >= *from {
				tag := parts[3]
				if i := strings.IndexByte(tag, '#'); i >= 0 {
					tag = tag[:i]
				}
				stmt := parts[4]
				if len(stmt) > 90 {
					stmt = stmt[:90]
				}
				by[fmt.Sprintf("[%s] %s", cmpOr(tag, "background"), stmt)]++
			}
		}
	}
	keys := make([]string, 0, len(by))
	for k := range by {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return by[keys[i]] > by[keys[j]] })
	for i, k := range keys {
		if i == 12 {
			break
		}
		top = append(top, fmt.Sprintf("%5d× %s", by[k], k))
	}
	return all, bg, top
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// topReader reads cumulative context switches, idle wakeups and threads.
type topReader struct {
	pid  int
	mu   sync.Mutex
	cmd  *exec.Cmd
	last [3]int64
}

func newTop(pid int) *topReader {
	t := &topReader{pid: pid}
	if runtime.GOOS != "darwin" {
		return t
	}
	// top in logging mode, a sample a second: the counters are cumulative.
	t.cmd = exec.Command("top", "-l", "0", "-s", "1", "-pid", strconv.Itoa(pid), "-stats", "pid,csw,idlew,th")
	out, err := t.cmd.StdoutPipe()
	if err != nil || t.cmd.Start() != nil {
		t.cmd = nil
		return t
	}
	go func() {
		sc := bufio.NewScanner(out)
		for sc.Scan() {
			f := strings.Fields(sc.Text())
			if len(f) < 4 || f[0] != strconv.Itoa(pid) {
				continue
			}
			var v [3]int64
			for i := range 3 {
				v[i], _ = strconv.ParseInt(strings.TrimRight(f[i+1], "+-"), 10, 64)
			}
			t.mu.Lock()
			t.last = v
			t.mu.Unlock()
		}
	}()
	return t
}

func (t *topReader) read() (csw, idlew, threads int64) {
	if runtime.GOOS == "linux" {
		b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/status", t.pid))
		for _, line := range strings.Split(string(b), "\n") {
			k, v, _ := strings.Cut(line, ":")
			n, _ := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			switch k {
			case "voluntary_ctxt_switches", "nonvoluntary_ctxt_switches":
				csw += n
			case "Threads":
				threads = n
			}
		}
		return csw, 0, threads
	}
	time.Sleep(1100 * time.Millisecond) // a fresh line
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.last[0], t.last[1], t.last[2]
}

func (t *topReader) stop() {
	if t.cmd != nil && t.cmd.Process != nil {
		t.cmd.Process.Kill()
		t.cmd.Wait()
	}
}

// loopMail is an in-memory IMAP server (with IDLE) and a discarding SMTP
// server on loopback for one account.
type loopMail struct {
	user               *imapmemserver.User
	imapPort, smtpPort int
	imapLn, smtpLn     net.Listener
	imapSrv            *imapserver.Server
	smtpSrv            *smtp.Server
}

type quietLog struct{}

func (quietLog) Printf(string, ...any) {}

type smtpBackend struct{}

func (smtpBackend) NewSession(*smtp.Conn) (smtp.Session, error) { return &smtpSession{}, nil }

type smtpSession struct{}

func (*smtpSession) AuthMechanisms() []string { return []string{sasl.Plain} }
func (*smtpSession) Auth(string) (sasl.Server, error) {
	return sasl.NewPlainServer(func(_, _, pass string) error {
		if pass != password {
			return errors.New("invalid password")
		}
		return nil
	}), nil
}
func (*smtpSession) Mail(string, *smtp.MailOptions) error { return nil }
func (*smtpSession) Rcpt(string, *smtp.RcptOptions) error { return nil }
func (*smtpSession) Data(r io.Reader) error               { _, err := io.Copy(io.Discard, r); return err }
func (*smtpSession) Reset()                               {}
func (*smtpSession) Logout() error                        { return nil }

type genMsg struct {
	folder string
	raw    []byte
	date   time.Time
	seen   bool
}

func startLoopMail(email string, msgs []genMsg) (*loopMail, error) {
	mem := imapmemserver.New()
	u := imapmemserver.NewUser(email, password)
	for _, f := range []string{"INBOX", "Sent", "Archive", "Trash", "Junk", "Drafts", "Projects", "Receipts"} {
		if err := u.Create(f, &imap.CreateOptions{}); err != nil {
			return nil, err
		}
	}
	for _, m := range msgs {
		var flags []imap.Flag
		if m.seen {
			flags = append(flags, imap.FlagSeen)
		}
		if _, err := u.Append(m.folder, bytes.NewReader(m.raw), &imap.AppendOptions{Time: m.date, Flags: flags}); err != nil {
			return nil, err
		}
	}
	mem.AddUser(u)
	srv := imapserver.New(&imapserver.Options{
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return mem.NewSession(), nil, nil
		},
		Caps:         imap.CapSet{imap.CapIMAP4rev1: {}, imap.CapIdle: {}, imap.CapMove: {}, imap.CapUIDPlus: {}},
		InsecureAuth: true,
		Logger:       quietLog{},
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	go srv.Serve(ln)
	ss := smtp.NewServer(smtpBackend{})
	ss.AllowInsecureAuth = true
	sl, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		ln.Close()
		return nil, err
	}
	go ss.Serve(sl)
	m := &loopMail{user: u, imapLn: ln, imapSrv: srv, smtpLn: sl, smtpSrv: ss}
	m.imapPort = ln.Addr().(*net.TCPAddr).Port
	m.smtpPort = sl.Addr().(*net.TCPAddr).Port
	return m, nil
}

func (m *loopMail) deliver(folder string, raw []byte) error {
	_, err := m.user.Append(folder, bytes.NewReader(raw), &imap.AppendOptions{Time: time.Now()})
	return err
}

func (m *loopMail) Close() {
	m.imapLn.Close()
	m.imapSrv.Close()
	m.smtpLn.Close()
	m.smtpSrv.Close()
}

// genMail makes n messages for email over the last 90 days: 40%
// newsletters (HTML of 20 to 60 KB), 45% notifications (HTML of 4 to 15
// KB), 15% personal threads, in the folders a mailbox has.
func genMail(seed int64, email string, n int) []genMsg {
	rng := mrand.New(mrand.NewSource(seed))
	now := time.Now()
	var out []genMsg
	type thread struct{ subject, last, refs string }
	var threads []thread
	senders := []string{"Bob Stone <bob@idle.test>", "Carol Diaz <carol@idle.test>", "Dan Wu <dan@idle.test>", "Erin Park <erin@idle.test>"}
	lists := []string{"Weekly Digest <news@digest.idle.test>", "Product News <hello@product.idle.test>", "Travel Deals <deals@travel.idle.test>"}
	bots := []string{"GitHub <notifications@forge.idle.test>", "Bank <alerts@bank.idle.test>", "Shop <orders@shop.idle.test>"}
	for i := range n {
		date := now.Add(-time.Duration(float64(90*24*time.Hour) * math.Pow(float64(n-i)/float64(n), 1.5)))
		folder := "INBOX"
		switch r := rng.Intn(100); {
		case r < 12:
			folder = "Archive"
		case r < 16:
			folder = "Projects"
		case r < 19:
			folder = "Receipts"
		case r < 20:
			folder = "Trash"
		}
		seen := date.Before(now.Add(-48*time.Hour)) || rng.Intn(3) == 0
		var raw []byte
		switch r := rng.Intn(100); {
		case r < 40:
			raw = newsletter(rng, email, lists[rng.Intn(len(lists))], fmt.Sprintf("Issue %d: what's new this week", i), date)
		case r < 85:
			raw = notification(rng, email, bots[rng.Intn(len(bots))], fmt.Sprintf("[forge] Build %d finished", 1000+i), date)
		default:
			from := senders[rng.Intn(len(senders))]
			if len(threads) > 0 && rng.Intn(2) == 0 {
				t := &threads[rng.Intn(len(threads))]
				id := fmt.Sprintf("<idle-%d-%d@idle.test>", seed, i)
				raw = personal(rng, email, from, "Re: "+t.subject, date, t.last, t.refs+" "+t.last)
				t.refs, t.last = t.refs+" "+t.last, id
			} else {
				subj := fmt.Sprintf("Plans for project %d", i)
				id := fmt.Sprintf("<idle-%d-%d@idle.test>", seed, i)
				raw = personal(rng, email, from, subj, date, "", "")
				threads = append(threads, thread{subject: subj, last: id})
			}
			if rng.Intn(4) == 0 {
				folder = "Sent"
			}
		}
		out = append(out, genMsg{folder: folder, raw: raw, date: date, seen: seen})
	}
	return out
}

func words(rng *mrand.Rand, n int) string {
	vocab := strings.Fields("the release notes quarterly roadmap meeting design review build report invoice customer schedule migration update weekly team project travel offer order shipped account security alert team plan budget draft feedback launch")
	var b strings.Builder
	for i := range n {
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(vocab[rng.Intn(len(vocab))])
	}
	return b.String()
}

func header(to, from, subject string, date time.Time, extra string) string {
	return fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMessage-ID: <%d.%d@idle.test>\r\nMIME-Version: 1.0\r\n%s",
		from, to, subject, date.Format(time.RFC1123Z), date.UnixNano(), mrand.Int63(), extra)
}

func alternative(text, html string) string {
	return "Content-Type: multipart/alternative; boundary=\"b1\"\r\n\r\n--b1\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n" + text +
		"\r\n--b1\r\nContent-Type: text/html; charset=utf-8\r\n\r\n" + html + "\r\n--b1--\r\n"
}

func newsletter(rng *mrand.Rand, to, from, subject string, date time.Time) []byte {
	var html strings.Builder
	html.WriteString("<html><body><table width=\"600\" style=\"margin:0 auto\">")
	for range 20 + rng.Intn(60) {
		fmt.Fprintf(&html, "<tr><td style=\"padding:12px;font-family:Helvetica\"><h2>%s</h2><p>%s</p><a href=\"https://example.com/%d\">Read more</a></td></tr>", words(rng, 6), words(rng, 60), rng.Int())
	}
	html.WriteString("</table></body></html>")
	return []byte(header(to, from, subject, date, "List-Unsubscribe: <https://example.com/unsub>\r\n") + alternative(words(rng, 200), html.String()))
}

func notification(rng *mrand.Rand, to, from, subject string, date time.Time) []byte {
	var html strings.Builder
	html.WriteString("<html><body><div style=\"font-family:sans-serif\">")
	for range 5 + rng.Intn(15) {
		fmt.Fprintf(&html, "<p>%s</p>", words(rng, 40))
	}
	html.WriteString("</div></body></html>")
	return []byte(header(to, from, subject, date, "") + alternative(words(rng, 80), html.String()))
}

func personal(rng *mrand.Rand, to, from, subject string, date time.Time, inReplyTo, refs string) []byte {
	extra := ""
	if inReplyTo != "" {
		extra = "In-Reply-To: " + inReplyTo + "\r\nReferences: " + strings.TrimSpace(refs) + "\r\n"
	}
	return []byte(header(to, from, subject, date, extra) + "Content-Type: text/plain; charset=utf-8\r\n\r\n" + words(rng, 60+rng.Intn(300)) + "\r\n")
}
