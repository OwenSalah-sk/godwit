package app

import (
	"sync"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// ComposeFrame is a compose window's native layer around its page: the title
// bar with the draft's subject and save status, which drags the window clear
// of its controls; the page's web view under it; and, over both, the toasts
// the page asks for, in the window's corner. Its setters run on any goroutine and
// tell the window through post; App.ComposeView draws it on the UI thread.
type ComposeFrame struct {
	view ui.NativeWebView
	post func(func()) // runs a function on the window's UI thread
	rev  *ui.Signal[uint64]

	mu            sync.Mutex
	title, status string
	toasts        []ui.Toast
	origin        ui.Rect // where the view is in the window, as last laid out
	later         *laterAsk
	closed        bool // the window closed: send later answers 0
}

// laterAsk is send later as the page asked for it: the dialog's time, and
// where the page waits for the time chosen (0 when cancelled). UI thread
// only, once set.
type laterAsk struct {
	at              time.Time
	open, confirmed bool
	reply           chan int64
}

// NewComposeFrame is the frame of view; post runs a function on its
// window's UI thread (mygo's Window.Update).
func NewComposeFrame(view ui.NativeWebView, post func(func())) *ComposeFrame {
	return &ComposeFrame{view: view, post: post, rev: ui.NewSignal(uint64(0))}
}

func (f *ComposeFrame) set(fn func()) {
	f.mu.Lock()
	fn()
	f.mu.Unlock()
	f.post(func() { f.rev.Set(f.rev.Peek() + 1) })
}

// SetTitleBar shows title (the subject, or 新邮件) and status (the save
// state) in the title bar.
func (f *ComposeFrame) SetTitleBar(title, status string) {
	f.set(func() { f.title, f.status = title, status })
}

// Toast shows text as a toast of kind: kit.ToastSuccess, ToastWarning,
// ToastError, or "" for a plain one.
func (f *ComposeFrame) Toast(kind, text string) {
	f.set(func() { f.toasts = append(f.toasts, ui.Toast{ID: text, Title: text, Type: kind}) })
}

// SendLater opens send later at at, unix ms, and waits for the time chosen,
// 0 when cancelled or the window closes. An ask still open is cancelled.
func (f *ComposeFrame) SendLater(at int64) int64 {
	reply := make(chan int64, 1)
	f.set(func() {
		f.dropLater()
		if f.closed {
			reply <- 0
			return
		}
		f.later = &laterAsk{at: time.UnixMilli(at), open: true, reply: reply}
	})
	return <-reply
}

// Close tells f its window closed: a send later still open answers the
// page 0 and goes, and any asked after gets 0 at once.
func (f *ComposeFrame) Close() {
	f.set(func() {
		f.closed = true
		f.dropLater()
	})
}

// dropLater answers the open send later, if any, with 0 and forgets it; f.mu is held.
func (f *ComposeFrame) dropLater() {
	if f.later != nil {
		select {
		case f.later.reply <- 0:
		default:
		}
		f.later = nil
	}
}

// Origin is where the page's view is in the window: page coordinates (a
// menu's) plus it are the window's.
func (f *ComposeFrame) Origin() (x, y int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return int(f.origin.X), int(f.origin.Y)
}

// ComposeView draws f: a compose window's title bar on the window's
// material, its page under it, and its toasts over both.
func (a *App) ComposeView(f *ComposeFrame) func() {
	return func() {
		c := ui.Current()
		type look struct {
			theme, darkTheme, density string
			font                      int
			bar                       ui.TitleBar
		}
		live.On(func() look {
			return look{a.settings.Theme, a.settings.DarkTheme, a.settings.Density, a.settings.FontSize, c.TitleBar().Get()}
		}, func(look) {
			theme.ApplySettings(a.settings)
			a.composeFrame(f)
		})
		// The toasts and the send later ask the page made since the last change.
		ui.Watch(f.rev.Get, func(uint64, uint64) {
			f.mu.Lock()
			toasts := f.toasts
			f.toasts = nil
			f.mu.Unlock()
			for _, ts := range toasts {
				c.AddToast(ts)
			}
		})
		live.On(func() *laterAsk {
			f.rev.Get()
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.later
		}, func(l *laterAsk) {
			if l != nil {
				a.sendLater(f, l)
			}
		})
		kit.ToastHost(i18n.T("toast.close"))
	}
}

func (a *App) composeFrame(f *ComposeFrame) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	bar := c.TitleBar().Peek()
	barH, _ := chromeMetrics(bar.Height, t)
	read := func(fn func()) {
		f.rev.Get()
		f.mu.Lock()
		defer f.mu.Unlock()
		fn()
	}
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		ui.Row().Style(s.Height(barH), s.Width(s.Fill), s.NoShrink(true), s.Align(s.Center), s.Gap(th.Space(2)), s.Background(a.windowFill(t)), s.Padding(0, bar.Right+th.Space(4), 0, bar.Left+th.Space(5))).DragWindow().Children(func() {
			if splitChrome() {
				ui.Icon(logo).Style(s.Width(theme.Icon), s.Height(theme.Icon), s.TextColor(t.Foreground))
			}
			kit.Text(func() (v string) { read(func() { v = f.title }); return v }, t.Text.Sm).Style(s.FontWeight(500), s.SingleLine(true), s.Shrink(1))
			kit.Text(func() (v string) { read(func() { v = f.status }); return v }, t.Text.Xs).Style(s.TextColor(t.Muted), s.SingleLine(true), s.NoShrink(true))
		})
		view := kit.WebView(f.view).Style(s.Grow(1), s.Width(s.Fill))
		size := view.Size()
		ui.Effect(func() {
			size.Get()
			if b := view.Bounds(); b.W > 0 {
				f.mu.Lock()
				f.origin = b
				f.mu.Unlock()
			}
		})
	})
	root := a.windowFill(t)
	if a.vibrancy {
		root = s.Transparent // the page tints its own part of the material (compose.html?material)
	}
	c.Root().Style(s.Background(root))
}

// sendLater draws the send later dialog l over f's page, and answers the
// page as it closes: the time chosen, or 0. A time not in the future is
// refused; days before today cannot be chosen.
func (a *App) sendLater(f *ComposeFrame, l *laterAsk) {
	now, loc := a.clock.Now(), i18n.Locale() // the interface language, as the strings
	kit.DateTimeDialog(live.Sig(&l.open), live.Sig(&l.at), kit.DateTimeDialogOpts{
		DateTimeOpts: kit.DateTimeOpts{
			Min: now, Date: i18n.T("compose.send_later.date"), Time: i18n.T("compose.send_later.time"),
			PrevMonth: i18n.T("common.previous_month"), NextMonth: i18n.T("common.next_month"), Locale: loc,
		},
		Title: i18n.T("compose.send_later.title"), Note: i18n.T("compose.send_later.note"),
		Confirm: i18n.T("compose.send_later.schedule"), Cancel: i18n.T("common.cancel"), Close: i18n.T("common.close"),
		Readout: func(at time.Time) string { return kit.Readout(loc, at, now) },
		Check: func(at time.Time) string {
			if !at.After(a.clock.Now()) {
				return i18n.T("compose.send_later.past")
			}
			return ""
		},
	}, func() { live.Sync(); l.confirmed = true })
	ui.Watch(live.F(func() bool { return l.open }), func(open, _ bool) {
		if open {
			return
		}
		at := int64(0)
		if l.confirmed {
			at = l.at.UnixMilli()
		}
		select {
		case l.reply <- at:
		default: // answered already: a newer ask replaced it
		}
		f.set(func() {
			if f.later == l {
				f.later = nil
			}
		})
	})
}

// windowFill is a window's own color under its pages: over the material,
// the appearance's WindowMaterial (a tint of Window, the blur still showing;
// clear in Midnight).
func (a *App) windowFill(t theme.Tokens) s.Color {
	if !a.vibrancy {
		return t.Window
	}
	return t.WindowMaterial
}
