package app

import (
	"context"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// rescanPoll is how often a running rescan's progress is read.
const rescanPoll = 2 * time.Second

// rescanDays are the rescan range's choices; 0 is everything synced.
var rescanDays = []int{7, 30, 90, 0}

// labelsView is Settings › Labels: the labels, the edit dialog, auto-labeling
// and rescans.
type labelsView struct {
	a *App

	dlg, confirm            bool  // the edit dialog; the delete confirmation over it
	editID                  int64 // 0: a new label
	name, desc, color, icon string

	days    int // the rescan range, a rescanDays value
	mode    int // 0 unlabeled only, 1 judge all again
	started bool
	total   int // the running rescan's messages; pending of them left
	pending int
	poll    func() // stops the progress poll

	colorAt float64 // the dialog's color strip, a slider: color's index in core.LabelColors
}

func newLabelsView(a *App) *labelsView {
	return &labelsView{a: a, days: 30}
}

// The list already follows the labels in reorderList, and the fields and
// preview follow edits directly. Only include values read when building the
// page, including the selected icon and the name in the delete prompt.
type labelPageKey struct {
	theme                                 *ui.Theme
	locale, display, icon, deleting       string
	model, auto, started, dialog, confirm bool
	days, mode, total, pending            int
	editID                                int64
}

func (v *labelsView) pageKey(p *settingsPage, th *ui.Theme) labelPageKey {
	k := labelPageKey{
		theme: th, locale: i18n.Locale(), display: p.st.LabelDisplay,
		model: v.a.taskModels["labels"], auto: p.st.AutoLabel,
		days: v.days, mode: v.mode, started: v.started, total: v.total, pending: v.pending,
		dialog: v.dlg, confirm: v.confirm, editID: v.editID, icon: v.icon,
	}
	if v.confirm {
		l, _ := v.a.label(v.editID)
		k.deleting = l.Name
	}
	return k
}

func (v *labelsView) view(p *settingsPage) {
	live.Prepare(p.syncSettings) // what the controls change
	a := v.a
	pageHeading(i18n.T("settings.labels"), i18n.T("settings.labels.sub"), func() {
		// as 新建规则 and 新建签名
		kit.Button(i18n.T("settings.labels.new"), kit.ButtonOpts{Icon: "plus"}).OnClick(func() { defer live.Bump(); v.open(core.Label{Color: "gray", Icon: "folder-3"}) })
	})
	settingsSection(i18n.T("settings.labels.list"), i18n.T("settings.labels.list.foot"), func() { v.list() })

	display := p.st.LabelDisplay
	if display == "" {
		display = core.LabelDisplayBoth
	}
	settingsSection(i18n.T("settings.labels.display"), "",
		func() {
			settingRow(i18n.T("settings.labels.display.style"), i18n.T("settings.labels.display.style.help"), func() ui.Element {
				opts := []kit.Option[string]{
					{Value: core.LabelDisplayBoth, Label: i18n.T("settings.labels.display.both")},
					{Value: core.LabelDisplayIcon, Label: i18n.T("settings.labels.display.icon")},
					{Value: core.LabelDisplayText, Label: i18n.T("settings.labels.display.text")},
				}
				return settingPick(i18n.T("settings.labels.display.style"), &display, opts, func() { p.st.LabelDisplay = display })
			})
		})
	settingsSection(i18n.T("settings.labels.auto"), "",
		func() {
			kit.FieldWith(kit.FieldOpts{Horizontal: true, Switch: live.Sig(&p.st.AutoLabel)}, i18n.T("settings.labels.auto.on"), i18n.T("settings.labels.auto.on.help"), "", nil)
		},
		func() {
			settingRow(i18n.T("settings.labels.model"), i18n.T("settings.labels.model.help"), func() ui.Element {
				value := i18n.T("settings.labels.model.value")
				if !a.taskModels["labels"] {
					value = i18n.T("settings.labels.model.none")
				}
				kit.Text(value, theme.Of().Text.Sm).Style(s.TextColor(theme.Of().Muted))
				rowButton(i18n.T("settings.labels.model.go"), kit.Outline, false).OnClick(func() { defer live.Bump(); a.navigate(Route{Page: PageSettings, Settings: "models"}) })
				return ui.Element{}
			})
		})
	v.rescan()
	v.dialog()
}

// list is the labels, one row each, in a List: dragging a row shows where
// it would go and moves it there. The List is as tall as its rows, up to
// half the window, past which it scrolls itself: a drag scrolls only the
// list under it, never the page, so both its edges fit on screen to drag
// toward.
func (v *labelsView) list() {
	c := ui.Current()
	a := v.a
	size := c.Size()
	half := func() float32 { return size.Get().Height / 2 } // the list scrolls past half the window
	reorderList(func() []core.Label { return a.labels }, func(l core.Label) int64 { return l.ID }, func(l core.Label) string { return l.Name }, v.move,
		func(l core.Label, i, n int) { cardListRow(i, n, func() { v.row(l) }) }).
		Style(s.Width(s.Fill), s.MaxHeight(half))
}

// row is a label: grip, chip, description, built-in mark, count, edit.
func (v *labelsView) row(l core.Label) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	row := ui.Row().Style(s.Width(s.Fill), s.Gap(th.Space(3)), s.Padding(th.Space(2), th.Space(4)), s.Height(th.Space(12)), s.Align(s.Center))
	row.Children(func() {
		ui.Icon(icons.Get("grip")).Style(s.Width(theme.Icon), s.Height(theme.Icon)).Style(s.TextColor(t.Idle))
		ui.Row().Style(s.Width(th.Space(28))).Children(func() {
			kit.LabelChip(kit.LabelChipOpts{Text: l.Name, Icon: l.Icon, Color: t.Label(l.Color)})
		})
		desc, color := l.Description, t.Muted
		if desc == "" {
			desc, color = i18n.T("settings.labels.no_desc"), t.Idle
		}
		kit.Text(desc, t.Text.Xs).Style(s.TextColor(color)).Style(s.SingleLine(true)).Style(s.Grow(1)).Style(s.Shrink(1))
		if l.Builtin {
			kit.Badge(i18n.T("settings.labels.builtin")).Style(s.Background(t.Background))
		}
		kit.Text(i18n.Tf("settings.labels.count", l.Count), t.Text.Xs).Style(s.TextColor(t.Muted))
		kit.IconButton("pen-line", i18n.Tf("settings.labels.edit", l.Name), kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeSm}).
			OnClick(func() { defer live.Bump(); v.open(l) })
	})
}

// move puts the label at i before the one at to (len for the end), the
// others in order.
func (v *labelsView) move(i, to int) {
	a := v.a
	if to > i {
		to-- // i is taken out first
	}
	if to == i {
		return
	}
	ids := make([]int64, len(a.labels))
	for k, l := range a.labels {
		ids[k] = l.ID
	}
	id := ids[i]
	ids = slices.Insert(slices.Delete(ids, i, i+1), to, id)
	moved := slices.Clone(a.labels) // at once; the change event reads them again
	l := moved[i]
	a.labels = slices.Insert(slices.Delete(moved, i, i+1), to, l)
	a.writes.Chain("labels", func(ctx context.Context) error { return a.svc.ReorderLabels(ctx, ids) }, a.toastErr)
}

func (v *labelsView) open(l core.Label) {
	v.dlg, v.confirm, v.editID = true, false, l.ID
	v.name, v.desc, v.color, v.icon = l.Name, l.Description, l.Color, l.Icon
}

// taken reports whether another label has the name.
func (v *labelsView) taken(name string) bool {
	name = strings.TrimSpace(name)
	return slices.ContainsFunc(v.a.labels, func(l core.Label) bool { return l.ID != v.editID && strings.EqualFold(l.Name, name) })
}

// dialog edits a label or makes one: a preview, name, description, color, icon.
func (v *labelsView) dialog() {
	c := ui.Current()
	a := v.a
	t, th := theme.Of(), ui.Untrack(c.Theme)
	title, save := i18n.T("settings.labels.dialog.edit"), i18n.T("common.save")
	if v.editID == 0 {
		title, save = i18n.T("settings.labels.dialog.new"), i18n.T("settings.labels.create")
	}
	// What is typed is checked as it is typed.
	descErr := live.F(func() string {
		if utf8.RuneCountInString(strings.TrimSpace(v.desc)) > core.MaxLabelDescription {
			return i18n.Tf("settings.labels.desc.long", core.MaxLabelDescription)
		}
		return ""
	})
	nameErr := live.F(func() string {
		switch {
		case v.taken(v.name):
			return i18n.T("settings.labels.name.exists")
		case utf8.RuneCountInString(strings.TrimSpace(v.name)) > core.MaxLabelName:
			return i18n.Tf("settings.labels.name.long", core.MaxLabelName)
		}
		return ""
	})
	kit.Dialog(live.Sig(&v.dlg), title, kit.DialogOpts{Desc: i18n.T("settings.labels.dialog.sub"), Close: i18n.T("common.close"), Top: true}, func() {
		// Made anew as the name, color or icon changes: the color strip only types.
		live.On(func() [3]string { return [3]string{cmpName(v.name), v.color, v.icon} }, func(k [3]string) {
			preview := k[0]
			kit.Block(ui.Row(), kit.ToneCard).Style(s.Gap(th.Space(6))).Style(s.Padding(th.Space(3))).Children(func() {
				for _, auto := range []bool{false, true} {
					caption := i18n.T("settings.labels.preview.manual")
					if auto {
						caption = i18n.T("settings.labels.preview.auto")
					}
					ui.Row().Style(s.Gap(th.Space(2)), s.Align(s.Center)).Children(func() {
						kit.LabelChip(kit.LabelChipOpts{Text: preview, Icon: v.icon, Color: t.Label(v.color), Auto: auto})
						kit.Text(caption, t.Text.Xs).Style(s.TextColor(t.Muted))
					})
				}
			})
		})
		kit.Field(i18n.T("settings.labels.name"), "", nameErr, func() {
			kit.Input(live.Sig(&v.name), kit.InputOpts{Placeholder: i18n.T("settings.labels.name.placeholder"), InvalidIf: func() bool { return nameErr() != "" }}).Label(i18n.T("settings.labels.name"))
		})
		kit.Field(i18n.T("settings.labels.desc"), "", descErr, func() {
			kit.TextArea(live.Sig(&v.desc), kit.InputOpts{Placeholder: i18n.T("settings.labels.desc.placeholder"), InvalidIf: func() bool { return descErr() != "" }}).Label(i18n.T("settings.labels.desc"))
		})
		// kit.Field's layout, its label followed by the chosen color's name.
		ui.Column().Style(s.Gap(th.Space(1.5))).Children(func() {
			ui.Row().Style(s.Gap(th.Space(1))).Children(func() {
				ui.Text(i18n.T("settings.labels.color")).Style(s.FontWeight(500))
				ui.Text(live.F(func() string { return "· " + i18n.T("label.color."+v.color) })).Style(s.TextColor(t.Muted))
			})
			// One strip across the field, warm to cool, the cells touching, under a thumb
			// of the chosen color lifted on a ring of the background. It is a slider:
			// press, drag along it, or the arrows. Padded by half a cell (of the last
			// frame's width), so each value sits at its cell's middle; the cells cover
			// the padding.
			last := len(core.LabelColors) - 1
			index := func(name string) float64 { return float64(max(0, slices.Index(core.LabelColors, name))) }
			v.colorAt = index(v.color)
			at := live.SigTyped(&v.colorAt) // a drag runs through values: the page stays
			ui.Watch(live.F(func() string { return v.color }), func(name, _ string) { at.Set(index(name)) })
			var strip ui.Element
			stripW := ui.NewSignal(float32(0)) // the strip's width, once laid out
			cell := func() float32 { return stripW.Get() / float32(len(core.LabelColors)) }
			halfCell := func() float32 { return cell() / 2 } // the thumb's centre stops at the end cells' centres
			strip = ui.SliderBase(at, 0, float64(last), ui.SliderOptions{Step: 1}).Style(s.Width(s.Fill), s.Height(theme.LabelStrip), s.Margin(th.Space(1), 0, th.Space(1), 0), s.Radius(t.Radius.Md),
				s.PaddingX(halfCell))
			stripSize := strip.Size()
			ui.Watch(func() float32 { return stripSize.Get().Width }, func(w, _ float32) { stripW.Set(w) })
			strip.OnChange(func() {
				live.Sync()
				defer live.Typed() // not remaking the page, which would end a drag
				v.color = core.LabelColors[max(0, min(last, int(math.Round(v.colorAt))))]
			})
			strip.Label(i18n.T("settings.labels.color")).Value(live.F(func() string { return i18n.T("label.color." + v.color) }))
			// The thumb follows the pointer while the strip is pressed, then settles on
			// the chosen cell; a quick spring carries it, so it glides rather than hops.
			pressed, px := ui.NewSignal(false), ui.NewSignal(float32(0))
			strip.OnPointer(func(ev ui.PointerEvent) {
				switch ev.Kind {
				case ui.PointerPress, ui.PointerMove:
					pressed.Set(true)
					px.Set(ev.X)

				default:
					pressed.Set(false)
				}
			})
			thumbAt := ui.Spring(func() float32 {
				if c := cell(); pressed.Get() && c > 0 {
					return max(0, min(float32(last), px.Get()/c-0.5))
				}
				return float32(at.Get())
			}, ui.SpringOptions{Duration: theme.MotionFast})
			strip.Children(func() {
				ui.Row().Style(s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0)).Children(func() {
					for i, name := range core.LabelColors {
						sw := ui.Box().Style(s.Height(theme.LabelStrip), s.Grow(1), s.Background(t.Label(name).Dot))
						switch i {
						case 0:
							sw.Style(s.Radius(t.Radius.Md, 0, 0, t.Radius.Md))
						case last:
							sw.Style(s.Radius(0, t.Radius.Md, t.Radius.Md, 0))
						}
					}
				})
				ui.Show(func() bool { return cell() > 0 }, func() { // the first frame has no width yet
					grow := float32(theme.LabelThumb - theme.LabelStrip)
					thumb := ui.Box().Style(s.Position(s.Absolute), s.Top(-grow/2), s.Height(theme.LabelThumb), s.Radius(t.Radius.Sm),
						s.Left(func() float32 { return thumbAt.Get()*cell() - grow/2 }), s.Width(func() float32 { return cell() + grow }),
						s.Background(live.F(func() s.Color { return t.Label(v.color).Dot })),
						ui.Animate(&ui.Transition{Colors: true, Animation: ui.Animation{Duration: theme.MotionFast}}))
					kit.Elevate(thumb, theme.ShadowMd).Style(kit.Shadow(theme.ShadowMd, s.BoxShadow{Spread: theme.LabelThumbRing, Color: t.Background}))
				})
			})
		})
		kit.Field(i18n.T("settings.labels.icon"), "", "", func() {
			const perRow = 8
			ui.Column().Style(s.Gap(th.Space(1))).Children(func() {
				for start := 0; start < len(core.LabelIcons); start += perRow {
					ui.Row().Key(start).Style(s.Gap(th.Space(1))).Children(func() {
						for _, name := range core.LabelIcons[start:min(start+perRow, len(core.LabelIcons))] {
							on := name == v.icon
							cell := kit.Pressable(kit.PressableOpts{Bare: true, Selected: on, OnClick: func() { defer live.Bump(); v.icon = name }}).
								Label(name).Checked(on).Style(s.Height(theme.LabelIconCell)).Style(s.Grow(1)).Style(s.Radius(t.Radius.Lg)).Style(s.Justify(s.Center)).Style(s.Align(s.Center)).
								Style(s.TextColor(t.Foreground))
							if on {
								cell.Style(s.Background(live.F(func() s.Color { return t.Label(v.color).Fill }))).
									Style(s.TextColor(live.F(func() s.Color { return t.Label(v.color).Text })))
							}
							cell.Children(func() { ui.Icon(icons.Get("label-"+name)).Style(s.Width(theme.IconLg), s.Height(theme.IconLg)) })
						}
					})
				}
			})
		})
	}, func() {
		if v.editID != 0 {
			kit.Button(i18n.T("settings.labels.delete"), kit.ButtonOpts{Variant: kit.Ghost, Tone: kit.ToneDanger}).OnClick(func() { defer live.Bump(); v.confirm = true })
			ui.Spacer()
		}
		kit.Button(i18n.T("common.cancel"), kit.ButtonOpts{Variant: kit.Outline}).OnClick(func() { defer live.Bump(); v.dlg = false })
		kit.Button(save, kit.ButtonOpts{}).Disabled(func() bool { return nameErr() != "" || descErr() != "" || strings.TrimSpace(v.name) == "" }).OnClick(live.H(v.save))
	})
	if !v.confirm {
		return
	}
	l, _ := a.label(v.editID)
	desc := live.F(func() string {
		current, _ := a.label(v.editID)
		return i18n.Tf("settings.labels.delete.confirm.help", current.Count)
	})
	kit.Dialog(live.Sig(&v.confirm), i18n.Tf("settings.labels.delete.confirm", l.Name),
		kit.DialogOpts{Size: kit.DialogSm, Alert: true, DescText: desc, Close: i18n.T("common.close")}, nil, func() {
			kit.Button(i18n.T("common.cancel"), kit.ButtonOpts{Variant: kit.Outline}).OnClick(func() { defer live.Bump(); v.confirm = false })
			kit.Button(i18n.T("common.delete"), kit.ButtonOpts{Variant: kit.Ghost, Tone: kit.ToneDanger}).OnClick(func() {
				defer live.Bump()
				id := v.editID
				v.confirm, v.dlg = false, false
				a.writes.Chain("labels", func(ctx context.Context) error { return a.svc.DeleteLabel(ctx, id) }, a.toastErr)
			})
		})
}

// cmpName is the preview's text: the name, or a placeholder while empty.
func cmpName(name string) string {
	if name = strings.TrimSpace(name); name != "" {
		return name
	}
	return i18n.T("settings.labels.untitled")
}

func (v *labelsView) save() {
	a := v.a
	id, in := v.editID, core.LabelInput{Name: v.name, Description: v.desc, Color: v.color, Icon: v.icon}
	v.dlg = false
	a.writes.Chain("labels", func(ctx context.Context) (err error) {
		if id == 0 {
			_, err = a.svc.CreateLabel(ctx, in)
		} else {
			_, err = a.svc.UpdateLabel(ctx, id, in)
		}
		return err
	}, a.toastErr)
}

// rescan is the rescan section: range, mode, and start, or the progress and stop.
func (v *labelsView) rescan() {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	opts := make([]kit.Option[int], len(rescanDays))
	for i, d := range rescanDays {
		opts[i] = kit.Option[int]{Value: d, Label: i18n.Tf("settings.labels.rescan.days", d)}
		if d == 0 {
			opts[i].Label = i18n.T("settings.labels.rescan.all_range")
		}
	}
	help := i18n.T("settings.labels.rescan.missing.help")
	if v.mode == 1 {
		help = i18n.T("settings.labels.rescan.redo.help")
	}
	settingsSection(i18n.T("settings.labels.rescan"), i18n.T("settings.labels.rescan.sub"),
		func() {
			settingRow(i18n.T("settings.labels.rescan.range"), "", func() ui.Element {
				return settingSelect(i18n.T("settings.labels.rescan.range"), &v.days, opts)
			})
		},
		func() {
			settingRow(i18n.T("settings.labels.rescan.mode"), help, func() ui.Element {
				return kit.Tabs(live.SigChoice(&v.mode), kit.TabsOpts{}, kit.TabLabels(i18n.T("settings.labels.rescan.missing"), i18n.T("settings.labels.rescan.redo")))
			})
		},
		func() {
			settingBlock(func() {
				if !v.started {
					ready := v.a.taskModels["labels"]
					ui.Row().Style(s.Gap(th.Space(6)), s.Align(s.Center)).Children(func() {
						if ready {
							ui.Spacer()
						} else {
							kit.Text(i18n.T("settings.labels.rescan.no_model"), t.Text.Xs).Style(s.TextColor(t.Muted)).Style(s.Grow(1)).Style(s.Shrink(1))
						}
						settingButton(i18n.T("settings.labels.rescan.start"), kit.Default, !ready).OnClick(live.H(v.start))
					})
					return
				}
				done := v.total - v.pending
				ui.Row().Style(s.Gap(th.Space(6)), s.Align(s.Center)).Children(func() {
					ui.Column().Style(s.Grow(1), s.Shrink(1), s.Gap(th.Space(1.5))).Children(func() {
						kit.Text(i18n.Tf("settings.labels.rescan.running", done, v.total), t.Text.Xs)
						kit.Progress(float32(done), float32(done+v.pending), i18n.T("settings.labels.rescan.progress"))
					})
					settingButton(i18n.T("settings.labels.rescan.stop"), kit.Outline, false).OnClick(live.H(v.stop))
				})
			})
		})
}

func (v *labelsView) start() {
	a := v.a
	days, all := v.days, v.mode == 1
	var n int
	a.do(func(ctx context.Context) (err error) {
		n, err = a.svc.RescanLabels(ctx, days, all)
		return err
	}, func(err error) {
		if err != nil {
			a.toastErr(err)
			return
		}
		if n == 0 {
			return
		}
		v.started, v.total, v.pending = true, n, n
		v.schedule()
	})
}

// schedule reads the progress after rescanPoll; idle again at none left.
func (v *labelsView) schedule() {
	a := v.a
	v.poll = a.after(rescanPoll, func() {
		var n int
		a.do(func(ctx context.Context) (err error) {
			n, err = a.svc.PendingLabels(ctx)
			return err
		}, func(err error) {
			if !v.started {
				return
			}
			if err == nil {
				v.pending = min(n, v.total)
			}
			if v.pending == 0 {
				v.started = false
				return
			}
			v.schedule()
		})
	})
}

func (v *labelsView) stop() {
	a := v.a
	if v.poll != nil {
		v.poll()
	}
	v.started = false
	a.writes.Chain("labels", a.svc.StopRescan, a.toastErr)
}
