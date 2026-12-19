package main

import (
	"os"
	"sync"

	"github.com/godwit-email/godwit/app"
	"github.com/godwit-email/godwit/core"
)

// perfTrayDesktop is a desktop with no window system, for scripts/perfbench
// only: with GODWIT_PERF_TRAY=1 a headless backend runs its menu-bar tray
// (backendTray) with a platform that shows nothing, so the bench measures
// the tray's own reads on Linux, where there is no tray. Nil otherwise.
func perfTrayDesktop() *headlessDesktop {
	if os.Getenv("GODWIT_PERF_TRAY") != "1" {
		return nil
	}
	l := &perfLoop{}
	return &headlessDesktop{
		post:        l.post,
		newPlatform: func(string, *core.Service) headlessPlatform { return perfTrayPlatform{} },
	}
}

// perfLoop runs posted funcs one at a time, in order, as a main thread does.
// post never waits.
type perfLoop struct {
	mu      sync.Mutex
	q       []func()
	running bool
}

func (l *perfLoop) post(fn func()) {
	l.mu.Lock()
	l.q = append(l.q, fn)
	if l.running {
		l.mu.Unlock()
		return
	}
	l.running = true
	l.mu.Unlock()
	go l.run()
}

func (l *perfLoop) run() {
	for {
		l.mu.Lock()
		if len(l.q) == 0 {
			l.running = false
			l.mu.Unlock()
			return
		}
		fn := l.q[0]
		l.q = l.q[1:]
		l.mu.Unlock()
		fn()
	}
}

// perfTrayPlatform shows nothing: no notifications, no tray.
type perfTrayPlatform struct{}

func (perfTrayPlatform) NotificationsSupported() bool       { return false }
func (perfTrayPlatform) SignInCodeBannerSupported() bool    { return false }
func (perfTrayPlatform) Notify(app.Notification) error      { return nil }
func (perfTrayPlatform) BindTray(trayActions)               {}
func (perfTrayPlatform) SetTrayAppearance(string)           {}
func (perfTrayPlatform) SetTrayVisible(bool)                {}
func (perfTrayPlatform) SetTrayQuitStop(bool)               {}
func (perfTrayPlatform) SetTrayUnread(int)                  {}
func (perfTrayPlatform) SetSignInCodes([]core.SignInCode)   {}
func (perfTrayPlatform) ShowSignInCode(*core.SignInCode)    {}
func (perfTrayPlatform) SetThemeSource(string)              {}
func (perfTrayPlatform) SetLanguage(uiLang, sysLang string) {}
