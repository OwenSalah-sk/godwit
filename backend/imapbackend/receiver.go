package imapbackend

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/backend/conn"
)

// PollInterval is how often an account syncs when the server cannot push.
// Tests lower it.
var PollInterval = 5 * time.Minute

const (
	// idleRestart ends and restarts a Watch's IDLE before servers drop it
	// (RFC 2177 asks for at least every 29 minutes).
	idleRestart = 25 * time.Minute
)

// Config is how to reach an account's IMAP server.
type Config struct {
	Host        string
	Port        int
	Security    conn.Security
	Credentials backend.CredentialsFunc
}

// Receiver is an IMAP account's backend.Receiver: one session, over one
// connection it dials on first use, signing in with Config.Credentials, and
// keeps until Close, reconnecting if a verb loses the connection. It is not
// safe for concurrent use, and Watch holds the connection while it runs.
type Receiver struct {
	cfg    Config
	mu     sync.Mutex // guards c, abort, caps and closed against a concurrent Close
	c      *imapclient.Client
	abort  func() // cuts the connection without waiting for a literal
	caps   imap.CapSet
	closed bool
	// updates is Watch's while it runs: the server reported a change.
	updates atomic.Pointer[chan struct{}]
}

var _ backend.Receiver = (*Receiver)(nil)

// New is a Receiver on the account cfg reaches.
func New(cfg Config) *Receiver { return &Receiver{cfg: cfg} }

func (r *Receiver) session(ctx context.Context) (*imapclient.Client, func(), imap.CapSet, error) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		if err := ctx.Err(); err != nil {
			return nil, nil, nil, err
		}
		return nil, nil, nil, net.ErrClosed
	}
	if r.c != nil && r.c.State() != imap.ConnStateLogout {
		c, abort, caps := r.c, r.abort, r.caps
		r.mu.Unlock()
		return c, abort, caps, nil
	}
	old := r.c
	r.c, r.abort = nil, nil
	r.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, nil, err
	}
	cr, err := r.cfg.Credentials(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	c, abort, err := conn.DialIMAPAbortable(ctx, conn.Endpoint{Host: r.cfg.Host, Port: r.cfg.Port, Security: r.cfg.Security,
		Username: cr.Username, Password: cr.Password, AccessToken: cr.Token}, &imapclient.UnilateralDataHandler{
		Expunge: func(uint32) { r.changed() },
		Mailbox: func(d *imapclient.UnilateralDataMailbox) {
			if d.NumMessages != nil { // FLAGS and PERMANENTFLAGS change no message
				r.changed()
			}
		},
		Fetch: func(*imapclient.FetchMessageData) { r.changed() },
	})
	if err != nil {
		return nil, nil, nil, err
	}
	caps := c.Caps()
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		_ = c.Close()
		if err := ctx.Err(); err != nil {
			return nil, nil, nil, err
		}
		return nil, nil, nil, net.ErrClosed
	}
	r.c, r.abort, r.caps = c, abort, caps
	r.mu.Unlock()
	return c, abort, caps, nil
}

// changed signals a running Watch.
func (r *Receiver) changed() {
	if u := r.updates.Load(); u != nil {
		select {
		case *u <- struct{}{}:
		default:
		}
	}
}

// trace logs the end of the session's traffic, masked, when *err is a server
// response go-imap could not parse (conn.LogTrace): the error report then
// shows what the server sent. Each verb defers it.
func (r *Receiver) trace(err *error) {
	r.mu.Lock()
	c := r.c
	r.mu.Unlock()
	conn.LogTrace(c, *err)
}

// Close closes the connection; a second Close is harmless.
func (r *Receiver) Close() error {
	r.mu.Lock()
	r.closed = true
	c := r.c
	r.mu.Unlock()
	if c == nil {
		return nil
	}
	return c.Close()
}

// Fetch streams the content req names. Closing the stream before its end cuts
// the connection, since IMAP has no way to stop a literal; the next call dials
// a fresh one.
// StreamsParts implements backend.PartStreamer: Fetch returns the literal as
// it is read off the connection.
func (*Receiver) StreamsParts() {}

func (r *Receiver) Fetch(ctx context.Context, req backend.ContentRequest) (_ io.ReadCloser, err error) {
	defer r.trace(&err)
	c, wd, err := r.guarded(ctx)
	if err != nil {
		return nil, err
	}
	defer wd.stop(&err) // the stream returned is the caller's to read
	validity, uid := Decode(string(req.Ref))
	sel, err := c.Select(string(req.Folder), &imap.SelectOptions{ReadOnly: true}).Wait()
	if err != nil {
		return nil, err
	}
	if sel.UIDValidity != validity { // recreated since the sync
		return nil, backend.ErrFolderReset
	}
	sec := &imap.FetchItemBodySection{Peek: true}
	switch {
	case req.HeaderFields != nil:
		sec.Specifier, sec.HeaderFields = imap.PartSpecifierHeader, req.HeaderFields
	case req.Part != "":
		sec.Part = partPath(req.Part)
	}
	cmd := c.Fetch(imap.UIDSetNum(imap.UID(uid)), &imap.FetchOptions{UID: true, BodySection: []*imap.FetchItemBodySection{sec}})
	for m := cmd.Next(); m != nil; m = cmd.Next() {
		for item := m.Next(); item != nil; item = m.Next() {
			if bs, ok := item.(imapclient.FetchItemDataBodySection); ok {
				if bs.Literal == nil { // IMAP allows NIL
					cmd.Close()
					return nil, errors.New("imap: the part is not available on the server")
				}
				return &literal{Reader: bs.Literal, cmd: cmd, abort: wd.abort}, nil
			}
		}
	}
	if err := cmd.Close(); err != nil {
		return nil, err
	}
	return nil, backend.ErrNotFound
}

// Headers reads the fields of refs in folder with one UID FETCH; refs of
// another UIDVALIDITY than the folder's are gone. A SELECT the server refuses
// is a backend.FolderError.
func (r *Receiver) Headers(ctx context.Context, folder backend.FolderRef, refs []backend.MessageRef, fields []string) (_ map[backend.MessageRef][]byte, err error) {
	defer r.trace(&err)
	c, wd, err := r.guarded(ctx)
	if err != nil {
		return nil, err
	}
	defer wd.stop(&err)
	sel, err := c.Select(string(folder), &imap.SelectOptions{ReadOnly: true}).Wait()
	if err != nil {
		var refused *imap.Error
		if errors.As(err, &refused) {
			return nil, &backend.FolderError{Folder: folder, Err: err}
		}
		return nil, err
	}
	var uids imap.UIDSet
	for _, ref := range refs {
		if v, uid := Decode(string(ref)); v == sel.UIDValidity && uid != 0 {
			uids.AddNum(imap.UID(uid))
		}
	}
	out := map[backend.MessageRef][]byte{}
	if len(uids) == 0 {
		return out, nil
	}
	sec := &imap.FetchItemBodySection{Specifier: imap.PartSpecifierHeader, HeaderFields: fields, Peek: true}
	msgs, err := c.Fetch(uids, &imap.FetchOptions{UID: true, BodySection: []*imap.FetchItemBodySection{sec}}).Collect()
	if err != nil {
		return nil, err
	}
	for _, m := range msgs {
		out[backend.MessageRef(Encode(sel.UIDValidity, uint32(m.UID)))] = m.FindBodySection(sec)
	}
	return out, nil
}

// noQuotaLimit is 1 PiB in QUOTA's units of 1024 bytes. A server that sends a
// STORAGE limit this large means the mailbox has none (Google Workspace sends
// 7 EiB, #1207), and in bytes it overflows int64 or the arithmetic on it.
const noQuotaLimit = 1 << 40

// Quota implements backend.QuotaReader: the STORAGE resource of INBOX's quota
// roots (RFC 9208), which counts in units of 1024 bytes.
func (r *Receiver) Quota(ctx context.Context) (_ backend.Quota, err error) {
	defer r.trace(&err)
	c, wd, err := r.guarded(ctx)
	if err != nil {
		return backend.Quota{}, err
	}
	defer wd.stop(&err)
	if !c.Caps().Has(imap.CapQuota) {
		return backend.Quota{}, backend.ErrUnsupported
	}
	roots, err := c.GetQuotaRoot("INBOX").Wait()
	if err != nil {
		return backend.Quota{}, err
	}
	for _, q := range roots {
		if res, ok := q.Resources[imap.QuotaResourceStorage]; ok && res.Limit > 0 && res.Limit < noQuotaLimit {
			return backend.Quota{Used: res.Usage * 1024, Limit: res.Limit * 1024}, nil
		}
	}
	return backend.Quota{}, backend.ErrUnsupported
}

// literal is a FETCH's body section being read.
type literal struct {
	io.Reader
	cmd   *imapclient.FetchCommand
	abort func()
	eof   bool
	done  bool
}

func (l *literal) Read(p []byte) (int, error) {
	n, err := l.Reader.Read(p)
	l.eof = l.eof || err == io.EOF
	return n, err
}

// Close ends the FETCH; a second Close does nothing.
func (l *literal) Close() error {
	if l.done {
		return nil
	}
	l.done = true
	if !l.eof {
		l.abort()     // the command would otherwise wait for the rest of the literal
		l.cmd.Close() // the dead connection ends it
		return nil
	}
	return l.cmd.Close()
}

// Watch selects INBOX and IDLEs on the session's connection, waking with
// INBOX at each change the server reports. It wakes once, with nil, as soon
// as INBOX is selected: a sync after that wake misses nothing. When ctx ends
// it returns with IDLE still running; Close ends it. Its commands are
// guarded as any verb's (StallTimeout); the wait in IDLE is not.
func (r *Receiver) Watch(ctx context.Context, wake func(folders []backend.FolderRef)) (err error) {
	defer r.trace(&err)
	c, wd, err := r.guarded(ctx)
	if err != nil {
		return err
	}
	defer wd.stop(&err)
	if !c.Caps().Has(imap.CapIdle) {
		return backend.ErrUnsupported
	}
	updates := make(chan struct{}, 1)
	r.updates.Store(&updates)
	defer r.updates.Store(nil)
	if _, err := c.Select("INBOX", nil).Wait(); err != nil {
		return err
	}
	wake(nil)
	inbox := []backend.FolderRef{"INBOX"}
	for {
		// A NOOP first collects what the server queued meanwhile.
		if err := c.Noop().Wait(); err != nil {
			return err
		}
		cmd, err := c.Idle()
		if err != nil {
			return err
		}
		idling := wd.hold() // the server owes nothing until a change
		t := time.NewTimer(idleRestart)
		select {
		case <-updates:
			idling()
			wake(inbox)
		case <-t.C:
			idling()
		case <-c.Closed():
			idling()
			return errors.New("imap: connection lost during IDLE")
		case <-ctx.Done():
			idling()
			t.Stop()
			return ctx.Err()
		}
		t.Stop()
		if err := cmd.Close(); err != nil {
			return err
		}
		if err := cmd.Wait(); err != nil {
			return err
		}
	}
}

// Check is the add-account check: a sign-in and the folders a sync would
// mirror. A failing LIST does not fail it; it reports no folders.
func (r *Receiver) Check(ctx context.Context) (_ backend.CheckResult, err error) {
	defer r.trace(&err)
	c, wd, err := r.guarded(ctx)
	if err != nil {
		return backend.CheckResult{}, err
	}
	defer wd.stop(&err)
	caps := c.Caps()
	stop := context.AfterFunc(ctx, wd.abort) // a stalled LIST ends with ctx
	defer stop()
	res := backend.CheckResult{Host: r.cfg.Host, Description: describe(caps)}
	list, _ := c.List("", "*", nil).Collect()
	for _, d := range list {
		if Selectable(d) {
			res.Folders++
		}
	}
	return res, nil
}

// Describe declares what the server's capabilities allow, as they were at
// sign-in.
func (r *Receiver) Describe(ctx context.Context) (backend.Description, error) {
	r.mu.Lock()
	caps := r.caps
	r.mu.Unlock()
	if caps == nil {
		var err error
		if _, _, caps, err = r.session(ctx); err != nil {
			return backend.Description{}, err
		}
	}
	return describe(caps), nil
}

func describe(caps imap.CapSet) backend.Description {
	yes := backend.Support{Level: backend.LevelSupported}
	no := func(reason string) backend.Support {
		return backend.Support{Level: backend.LevelUnsupported, Reason: reason}
	}
	either := func(ok bool, reason string) backend.Support {
		if ok {
			return yes
		}
		return no(reason)
	}
	gmail := caps.Has(GmailFeature)
	d := backend.Description{Identity: backend.IdentityLocation, PollInterval: PollInterval, Features: map[backend.Feature]backend.Support{
		// Without MOVE a move is COPY, \Deleted and UID EXPUNGE, which needs
		// UIDPLUS; on Gmail it is label writes.
		backend.FeatureMove:             either(caps.Has(imap.CapMove) || caps.Has(imap.CapUIDPlus) || gmail, "imap.no_move"),
		backend.FeatureCopy:             either(!gmail, "imap.gmail_copy_is_label"),
		backend.FeatureAddToFolder:      either(gmail, "imap.no_labels"),
		backend.FeatureRemoveFromFolder: either(gmail, "imap.no_labels"),
		backend.FeaturePurge:            either(caps.Has(imap.CapUIDPlus), "imap.no_uidplus"),
		backend.FeatureAppend:           yes,
		backend.FeatureSeen:             yes,
		backend.FeatureFlagged:          yes,
		backend.FeatureAnswered:         yes,
		backend.FeatureDraft:            yes,
		backend.FeatureKeywords:         yes,
		backend.FeatureFolderCreate:     yes,
		backend.FeatureFolderRename:     yes,
		backend.FeatureFolderDelete:     either(!gmail, "imap.gmail_folder_is_label"),
		backend.FeatureLabelDelete:      either(gmail, "imap.no_labels"),
		backend.FeatureSavesSent:        no("imap.client_saves_sent"),
		backend.FeaturePush:             either(caps.Has(imap.CapIdle), "imap.no_idle"),
		backend.FeatureAllMail:          either(gmail, "imap.no_labels"),
	}}
	if gmail {
		d.Identity = backend.IdentityStable
	}
	return d
}
