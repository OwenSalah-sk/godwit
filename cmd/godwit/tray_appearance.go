package main

import (
	"context"
	"log"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
)

func (p *platform) SetTrayAppearance(mode string) {
	p.trayAppearance = mode
	if p.tray == nil {
		return
	}
	icon, template, err := trayImage(mode)
	if err == nil {
		err = p.tray.SetIcon(icon, template)
	}
	if err != nil {
		log.Print(err)
	}
}

// XFCE permits a dark panel even when the desktop prefers light. Otherwise
// keep MyGo's native template tint, which also follows system theme changes.
func trayImage(mode string) ([]byte, bool, error) {
	if runtime.GOOS != "linux" {
		mode = ""
	} else if mode == "" && xfceDarkPanel() {
		mode = "light"
	}
	return renderTrayImage(trayBoxFor(runtime.GOOS), mode)
}

func xfceDarkPanel() bool {
	for _, desktop := range strings.Split(os.Getenv("XDG_CURRENT_DESKTOP"), ":") {
		if !strings.EqualFold(desktop, "xfce") {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer cancel()
		out, err := exec.CommandContext(ctx, "xfconf-query", "-c", "xfce4-panel", "-p", "/panels/dark-mode").Output()
		return err == nil && strings.TrimSpace(string(out)) == "true"
	}
	return false
}

func renderTrayImage(box trayBox, mode string) ([]byte, bool, error) {
	switch mode {
	case "color":
		b, err := trayMark(box, style.RGB(44, 149, 225))
		return b, false, err
	case "light":
		b, err := trayMark(box, style.RGB(255, 255, 255))
		return b, false, err
	default:
		b, err := trayIcon(box)
		return b, mode != "dark", err
	}
}
