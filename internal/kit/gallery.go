package kit

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/theme"
)

// GalleryState holds the values the gallery's controls edit; make it with
// NewGalleryState.
type GalleryState struct {
	Switch, Switch2, Check                *ui.Signal[bool]
	Radio, Select, Tabs                   *ui.Signal[int]
	Nav                                   *ui.Signal[int]
	Input, Password, Mono, Search, Area   *ui.Signal[string]
	InvalidIn, HelpIn, ErrorIn            *ui.Signal[string]
	Dialog, Confirm, Popover, Collapsible *ui.Signal[bool]
	Group                                 *ui.Signal[bool]
}

// NewGalleryState is a GalleryState with every value zero.
func NewGalleryState() *GalleryState {
	b, i, str := func() *ui.Signal[bool] { return ui.NewSignal(false) }, func() *ui.Signal[int] { return ui.NewSignal(0) }, func() *ui.Signal[string] { return ui.NewSignal("") }
	return &GalleryState{Switch: b(), Switch2: b(), Check: b(), Radio: i(), Select: i(), Tabs: i(), Nav: i(),
		Input: str(), Password: str(), Mono: str(), Search: str(), Area: str(), InvalidIn: str(), HelpIn: str(), ErrorIn: str(),
		Dialog: b(), Confirm: b(), Popover: b(), Collapsible: b(), Group: b()}
}

var galleryVariants = []struct {
	name string
	v    Variant
	tone Tone
}{{"Default", Default, 0}, {"Secondary", Secondary, 0}, {"Outline", Outline, 0}, {"Ghost", Ghost, 0},
	{"Ghost danger", Ghost, ToneDanger}, {"Outline danger", Outline, ToneDanger}, {"Link", Link, 0}}

// Gallery shows every kit component, section by section. Dev builds only.
func Gallery(g *GalleryState) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	row := func(children func()) {
		ui.Row().Style(style.Wrap(true), style.Align(style.Center), style.Gap(th.Space(2))).Children(children)
	}
	section := func(name string, body func()) {
		ui.Column().Style(style.Gap(th.Space(2)), style.Align(style.Start)).Children(func() {
			Text(name, t.Text.Base).Style(style.FontWeight(600)).Label("section:" + name)
			body()
		})
	}
	ui.ScrollView().Style(style.Grow(1)).Children(func() {
		ui.Column().Style(style.Gap(th.Space(6)), style.Padding(th.Space(6))).Children(func() {
			section("Button", func() {
				for _, s := range []Size{SizeXs, SizeSm, SizeDefault, SizeLg} {
					row(func() {
						for _, v := range galleryVariants {
							Button(v.name, ButtonOpts{Variant: v.v, Tone: v.tone, Size: s})
						}
					})
				}
				row(func() {
					for _, v := range galleryVariants {
						Button(v.name+" off", ButtonOpts{Variant: v.v, Tone: v.tone, Disabled: true})
					}
				})
			})
			section("IconButton", func() {
				for _, v := range []Variant{Ghost, Outline} {
					row(func() {
						for i, s := range []Size{SizeMini, SizeXs, SizeSm, SizeDefault, SizeLg} {
							IconButton("star", "Star "+galleryVariants[v].name+string(rune('1'+i)), ButtonOpts{Variant: v, Size: s})
						}
					})
				}
			})
			section("Input", func() {
				ui.Column().Style(style.Gap(th.Space(2)), style.Width(theme.SheetWidth)).Children(func() {
					Input(g.Input, InputOpts{Placeholder: "Normal"})
					Input(g.InvalidIn, InputOpts{Placeholder: "Invalid", Invalid: true})
					Input(g.Password, InputOpts{Placeholder: "Password", Password: true})
					Input(g.Mono, InputOpts{Placeholder: "Mono", Mono: true})
					Input(g.Search, InputOpts{Placeholder: "Search", Leading: func() { InputIcon("search") }, Trailing: func() {
						ui.Show(func() bool { return g.Search.Get() != "" }, func() {
							IconButton("x", "Clear", ButtonOpts{Variant: Ghost, Size: SizeXs}).OnClick(func() { g.Search.Set("") })
						})
					}})
				})
			})
			section("TextArea", func() {
				TextArea(g.Area, InputOpts{Placeholder: "Write something"}).Style(style.Width(theme.SheetWidth))
			})
			section("Field", func() {
				ui.Column().Style(style.Gap(th.Space(3)), style.Width(theme.SheetWidth)).Children(func() {
					Field("With help", "Help text under the control", "", func() { Input(g.HelpIn, InputOpts{}) })
					Field("With error", "ignored", "Something is wrong", func() { Input(g.ErrorIn, InputOpts{Invalid: true}) })
				})
			})
			section("Select", func() {
				Select(g.Select, []Option[int]{{Value: 0, Label: "First"}, {Value: 1, Label: "Second"}}).Label("Gallery select")
			})
			section("Checkbox", func() { Checkbox(g.Check, "Checkbox") })
			section("Radio", func() {
				row(func() {
					Radio(g.Radio, 0, "One")
					Radio(g.Radio, 1, "Two")
				})
			})
			section("Switch", func() {
				Switch(g.Switch).Label("Bare switch")
				FieldWith(FieldOpts{Horizontal: true, Switch: g.Switch2}, "Switch row", "Help under the row", "", nil)
			})
			section("Tabs", func() {
				labels := TabLabels("Tab A", "Tab B", "Tab C")
				Tabs(g.Tabs, TabsOpts{}, labels)
				Tabs(g.Tabs, TabsOpts{Fill: true}, TabLabels("Fill A", "Fill B", "Fill C"))
				Tabs(g.Tabs, TabsOpts{Look: TabsUnderline}, labels)
				Tabs(g.Tabs, TabsOpts{Look: TabsPill}, labels)
				Tabs(g.Nav, TabsOpts{}, []TabItem{{Icon: "mail", Label: "Mail"}, {Icon: "sparkles", Label: "Wit"}})
			})
			section("Dialog", func() {
				Button("Open Dialog", ButtonOpts{Variant: Outline}).OnClick(func() {
					g.Dialog.Set(true)
				})
				Dialog(g.Dialog, "Dialog title", DialogOpts{Desc: "Dialog description", Close: "Close dialog"}, func() { ui.Text("Dialog sample text") }, nil)
			})
			section("Confirm", func() {
				Button("Open Confirm", ButtonOpts{Variant: Outline}).OnClick(func() {
					g.Confirm.Set(true)
				})
				Dialog(g.Confirm, "Confirm title", DialogOpts{Size: DialogSm, Desc: "Confirm sample text", Close: "Close confirm"}, nil, func() {
					Button("Cancel", ButtonOpts{Variant: Outline}).OnClick(func() { g.Confirm.Set(false) })
					Button("Delete", ButtonOpts{Variant: Ghost, Tone: ToneDanger}).OnClick(func() { g.Confirm.Set(false) })
				})
			})
			section("Popover", func() {
				b := Button("Open Popover", ButtonOpts{Variant: Outline})
				b.OnClick(func() {
					g.Popover.Set(true)
				})
				Popover(b, g.Popover, func() { ui.Text("Popover sample text") })
			})
			section("Tooltip", func() {
				Tooltip(Button("Hover me", ButtonOpts{Variant: Outline}), "Tooltip sample text")
			})
			section("Collapsible", func() {
				Collapsible(g.Collapsible, func() { ui.Text("Show details") }, func() { ui.Text("Collapsible sample text") })
			})
			section("Card", func() {
				Card(ui.Column().Style(style.Gap(th.Space(3)), style.Padding(th.Space(4)), style.Width(theme.SheetWidth)), ToneOutline).Children(func() {
					CardHeader("Card title", "Card description")
					ui.Text("Card body")
					CardFooter(func() { Button("Card action", ButtonOpts{}) })
				})
				row(func() {
					for _, k := range []struct {
						name string
						tone Tone
					}{{"Card", ToneCard}, {"Tint", ToneTint}, {"Outline", ToneOutline}} {
						Block(ui.Column().Style(style.Padding(th.Space(3)), style.Width(th.Space(30))), k.tone).Children(func() { ui.Text("Block · " + k.name) })
					}
					Card(ui.Column().Style(style.Padding(th.Space(3))), ToneCard).Children(func() {
						Block(ui.Column().Style(style.Padding(th.Space(3)), style.Width(th.Space(30))), ToneRaised).Children(func() { ui.Text("Block · Raised") })
					})
				})
			})
			section("Tile", func() {
				row(func() {
					for _, s := range []float32{6, 7, 8, 10} {
						Tile(th.Space(s), th.Space(s), ToneTint).Children(func() { ui.Icon(icons.Get("star")).Style(style.Width(theme.IconSm), style.Height(theme.IconSm)) })
					}
					ui.Column().Style(style.Width(th.Space(40))).Children(func() { Progress(3, 8, "Progress") })
					ui.Column().Style(style.Width(th.Space(40))).Children(func() {
						t := theme.Of()
						Meter([]MeterPart{{Value: 3, Color: t.Label("blue").Dot}, {Value: 2, Color: t.Label("violet").Dot}, {Value: 1, Color: t.Idle}}, 8, "Meter")
					})
				})
			})
			section("Choice", func() {
				row(func() {
					ToggleChip("On", true, ChoiceDefault)
					ToggleChip("Off", false, ChoiceDefault)
					ToggleChip("Offered", false, ChoiceDashed)
				})
				ui.Column().Style(style.Gap(th.Space(2)), style.Width(theme.SheetWidth)).Children(func() {
					for i, look := range []ChoiceLook{ChoiceDefault, ChoiceOnCard, ChoiceDashed} {
						ChoiceCard(ui.RadioBase(g.Radio, i).Key(i).Label("Card "+string(rune('1'+i))), ChoiceCardOpts{Chosen: func() bool { return g.Radio.Get() == i }, Look: look, Radio: true}, func() {
							ChoiceText("Card "+string(rune('1'+i)), "Help text")
						})
					}
				})
			})
			section("Badge", func() {
				row(func() {
					Badge("Neutral")
					BadgeWith("Muted", BadgeOpts{Muted: true})
					BadgeWith("Outline", BadgeOpts{Tone: BadgeOutline})
					BadgeWith("Default", BadgeOpts{Icon: "check"})
					BadgeWith("Success", BadgeOpts{Tone: BadgeSuccess})
					BadgeWith("Warning", BadgeOpts{Tone: BadgeWarning})
					BadgeWith("Danger", BadgeOpts{Tone: BadgeDanger})
					BadgeWith("mono", BadgeOpts{Mono: true})
					BadgeButton("Acts", BadgeOpts{Icon: "plus"})
					BadgeButton("Acts", BadgeOpts{Tone: BadgeOutline, Muted: true, Icon: "plus"})
				})
			})
			section("Alert", func() {
				ui.Column().Style(style.Gap(th.Space(2)), style.MaxWidth(theme.ContentMaxWidth)).Children(func() {
					for _, k := range []struct {
						name string
						tone Tone
					}{{"Warning", ToneWarning}, {"Danger", ToneDanger}, {"Info", ToneInfo}} {
						Alert(k.tone, k.name+" alert", func() { Button("Alert action", ButtonOpts{Variant: Outline, Size: SizeSm, Tone: k.tone}) })
					}
				})
			})
			section("Avatar", func() {
				row(func() {
					Avatar("Ada Lovelace")
					Avatar("")
				})
			})
			section("Separator", func() {
				Separator(false)
				row(func() {
					ui.Text("Left")
					Separator(true)
					ui.Text("Right")
				})
			})
			section("Skeleton", func() {
				Skeleton(0, th.Space(4))
				Skeleton(th.Space(40), th.Space(4))
			})
			section("Spinner", func() { Spinner() })
			section("Kbd", func() { Kbd("⌘K") })
			section("StatusDot", func() {
				row(func() {
					for _, s := range []Status{OK, Attention, Error} {
						StatusDot(s)
					}
				})
			})
			section("SidebarItem", func() {
				ui.Column().Style(style.Width(theme.SheetWidth)).Children(func() {
					for _, o := range []struct {
						l string
						o SidebarItemOpts
					}{{"Selected", SidebarItemOpts{Selected: true}}, {"Plain", SidebarItemOpts{}}, {"Muted", SidebarItemOpts{Muted: true}},
						{"Small", SidebarItemOpts{Small: true}}, {"Indented", SidebarItemOpts{Indent: 4}}} {
						SidebarItem(o.o).Children(func() { ui.Text(o.l + " item") })
					}
					SidebarItem(SidebarItemOpts{Muted: true, Open: g.Group, Count: "3",
						Title: func() { ui.Text("Group title") },
						Group: func() { SidebarItem(SidebarItemOpts{Indent: 4}).Children(func() { ui.Text("Grouped item") }) }})
				})
			})
			section("Panel", func() {
				row(func() {
					Panel(t.Radius.Xl).Style(style.Width(theme.ListWidth), style.Height(theme.ImagePlaceholder))
				})
			})
			section("Pressable", func() {
				row(func() {
					for _, o := range []struct {
						l string
						o PressableOpts
					}{{"Plain press", PressableOpts{}}, {"Selected press", PressableOpts{Selected: true}}} {
						Pressable(o.o).Style(style.Padding(th.Space(2))).Children(func() { ui.Text(o.l) })
					}
				})
			})
			section("Toast", func() {
				ui.Row().Style(style.Gap(th.Space(2))).Children(func() {
					for _, k := range []struct{ label, typ string }{{"Plain", ""}, {"Success", ToastSuccess}, {"Warning", ToastWarning}, {"Error", ToastError}} {
						Button(k.label+" toast", ButtonOpts{Variant: Outline}).OnClick(func() {
							c.AddToast(ui.Toast{Title: k.label + " toast sample text", Type: k.typ})
						})
					}
				})
			})
		})
	})
}
