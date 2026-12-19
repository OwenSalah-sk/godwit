package app

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/live"
)

func TestSettingsLabelsClickAcrossMailRefresh(t *testing.T) {
	h, acc := withAccount(t)
	h.labelsPage()
	r, ok := h.tt.Find(i18n.T("settings.labels.new"))
	if !ok {
		t.Fatal("no new label button")
	}
	pt := r.Center()
	h.tt.MoveTo(pt)
	h.tt.Press(pt, 0)
	h.app.onEvent(events.Event{Type: events.MessagesChanged, AccountID: acc.ID})
	live.Bump()
	h.tt.Frame()
	h.advance(refreshEvery)
	h.tt.Release(pt)
	h.tt.Frame()
	if !h.app.pages[PageSettings].(*settingsPage).labels.dlg {
		t.Fatal("mail refresh lost the new label click")
	}
}

func TestSettingsLabelsRefreshDuringDrag(t *testing.T) {
	h, _ := withAccount(t)
	h.labelsPage()
	h.click(i18n.T("settings.labels.new"))
	h.see(i18n.T("settings.labels.create"))
	x, y := h.colorCell("red")
	h.tt.Press(ui.Point{X: x, Y: y}, 0)
	h.see("· " + i18n.T("label.color.red"))
	live.Bump()
	h.tt.Frame()
	x, _ = h.colorCell("amber")
	h.tt.MoveTo(ui.Point{X: x, Y: y + 20})
	h.see("· " + i18n.T("label.color.amber"))
	h.tt.Release(ui.Point{X: x, Y: y})
}

func TestSettingsLabelsRefreshRowAndDeleteCount(t *testing.T) {
	h, _ := withAccount(t)
	h.labelsPage()
	l := &h.app.labels[0]
	l.Name, l.Description = "Family Mail", "Work"
	live.Bump()
	h.tt.Frame()
	h.see(i18n.Tf("settings.labels.edit", l.Name))
	l.Name, l.Description = "Family", "Mail Work"
	live.Bump()
	h.tt.Frame()
	h.click(i18n.Tf("settings.labels.edit", l.Name))
	v := h.app.pages[PageSettings].(*settingsPage).labels
	if v.name != l.Name || v.desc != l.Description {
		t.Fatalf("stale edit: %q, %q", v.name, v.desc)
	}
	h.click(i18n.T("settings.labels.delete"))
	h.see(i18n.Tf("settings.labels.delete.confirm.help", l.Count))
	l.Count++
	live.Bump()
	h.tt.Frame()
	h.see(i18n.Tf("settings.labels.delete.confirm.help", l.Count))
}
