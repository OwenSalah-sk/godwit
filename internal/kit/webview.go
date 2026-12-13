package kit

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// frostedIn counts, for each window, the overlays open in it whose panel
// frosts what is behind (Glass). Each window keeps its own, so one window's
// dialog stills no other's pages. UI thread only.
var frostedIn = map[*ui.Context]*ui.Signal[int]{}

func frostedOf(c *ui.Context) *ui.Signal[int] {
	n, ok := frostedIn[c]
	if !ok {
		n = ui.NewSignal(0)
		frostedIn[c] = n
	}
	return n
}

// countFrost counts open in the window's frosted overlays while Glass
// frosts them.
func countFrost(open *ui.Signal[bool]) {
	if Glass {
		countOpen(open, frostedOf(ui.Current()))
	}
}

// ShowWebView is how kit shows a web view: ui.WebView. Tests swap in
// StandIn, as the Tester places no web view without a native side.
var ShowWebView = func(v ui.NativeWebView) ui.Element { return ui.WebView(v) }

// StandIn is a box labeled StandInLabel(v) where v's web view would show.
func StandIn(v ui.NativeWebView) ui.Element {
	return ui.Box().Style(s.AlignSelf(s.Stretch)).Label(StandInLabel(v))
}

// StandInLabel is the label of v's StandIn, for Tester.Find.
func StandInLabel(v ui.NativeWebView) string { return fmt.Sprintf("web view %p", v) }

// decodeStill decodes a page's screenshot for the still that stands in for
// it, within MaxBitmapSide: a mail's page is as tall as the mail. A var
// for tests, which look at the bitmap.
var decodeStill = func(png []byte) (ui.ImageSource, error) { return DecodeBitmap(png, 0) }

// pageCapturer is a web view that screenshots its page (mygo.WebView).
type pageCapturer interface {
	CapturePage() ([]byte, error)
}

// WebView shows v as ui.WebView does, but while a frosted panel is up a
// screenshot of its page stands in for it: a web view is a native view under
// the window's surface, which a panel's blur cannot see. The page is modal
// behind the panel, so a still of it loses nothing. It is a box the page or
// its still fills: give it its size.
func WebView(v ui.NativeWebView) ui.Element {
	c := ui.Current()
	frosted := frostedOf(c)
	still := ui.NewSignal[ui.ImageSource](nil)
	cp, _ := v.(pageCapturer)
	gen := 0 // the capture in flight's; the UI thread's alone
	ui.Watch(func() bool { return frosted.Get() > 0 }, func(on, _ bool) {
		gen++
		g := gen
		// Forget the still as nothing frosts, so the next panel sees the page as it is then.
		still.Set(nil)
		if !on || cp == nil {
			return
		}
		go func() {
			b, err := cp.CapturePage() // waits on the main thread: never on the UI thread
			if err != nil {
				return // the page shows as it is
			}
			src, err := decodeStill(b)
			if err != nil {
				return
			}
			c.Post(func() {
				if g == gen {
					still.Set(src)
				}
			})
		}()
	})
	fill := s.Of(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0))
	return ui.Box().Style(s.AlignSelf(s.Stretch)).Children(func() {
		ui.Show(func() bool { return still.Get() != nil }, func() {
			ui.Image(still.Get).Fit(ui.Cover).Style(fill)
		}, func() {
			ShowWebView(v).Style(fill)
		})
	})
}

// PreparingWebView lays out a live page invisibly, even under a modal: a
// screenshot cannot render the first frame that the reader is waiting for.
func PreparingWebView(v ui.NativeWebView) ui.Element {
	return ShowWebView(v).Style(s.AlignSelf(s.Stretch), s.Opacity(unseenOpacity()))
}

// unseenOpacity hides a page that must still render. GTK 4 draws no widget
// at opacity 0, and WebKitGTK gives a page it does not draw no second
// animation frame, so the page would never report its paint and the reader
// would wait on it for good (#1112). On Linux the page gets the least opacity
// GTK keeps, one step of its 8 bits: too faint to see, but drawn.
func unseenOpacity() float32 {
	if goos == "linux" {
		return 1.0 / 255
	}
	return 0
}
