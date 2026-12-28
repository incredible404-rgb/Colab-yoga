package main

// The appearance page, and the same by an agent (set_appearance). What can be chosen is in theme.go.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// readAppearance is the one in the settings; one that cannot be used is the default again.
func readAppearance(m map[string]any) appearance {
	l := appearance{Style: defaultStyle}
	if raw, ok := m["appearance"]; ok {
		b, _ := json.Marshal(raw)
		read := l
		if json.Unmarshal(b, &read) == nil && read.check() == nil {
			return read
		}
	}
	return l
}

func (a *App) setAppearance(l appearance) error {
	if err := l.check(); err != nil {
		return err
	}
	was := a.dressed
	a.dressed = l
	err := a.lookChanged()
	if err != nil {
		a.dressed = was
		return err
	}
	if l.Style != was.Style {
		a.wearIcon()
	}
	a.wear()
	return nil
}

// restyle changes the appearance from the page.
func (a *App) restyle(change func(*appearance)) {
	l := a.dressed
	l.Canvas = maps.Clone(l.Canvas) // the one in use is not written to
	change(&l)
	if err := a.setAppearance(l); err != nil {
		a.flash("没有保存：" + err.Error())
	}
}

// ─── The page ────────────────────────────────────────────────────────────────

var canvases = map[string][]option{
	"dark":  {{"#000000", "纯黑"}, {"#0C0C0E", "墨黑"}, {"#141416", "炭灰"}, {"#0B1020", "深蓝"}, {"#1F1E1D", "暖灰"}},
	"light": {{"#FFFFFF", "纯白"}, {"#FAFAFA", "浅灰"}, {"#FAF9F5", "米白"}, {"#F3F6FB", "浅蓝"}, {"#FBF4EC", "浅杏"}},
}

var accents = []option{{blueOnDark, "蓝"}, {"#8B7CF6", "紫"}, {"#E36BAE", "粉"}, {"#D97757", "陶土"}, {"#E0A030", "琥珀"}, {"#3FB68B", "绿"}, {"#A1A1AA", "灰"}}

func (a *App) lookPage() {
	in := here()
	a.pageHeader("外观", is("改了马上生效，只存在这台电脑。"))
	a.releaseBar()
	card(1, "样式", "从一套开始，再改下面的颜色和字体。", func() {
		var reset ui.Element
		reset = a.button("恢复默认", button{look: is(ghost), off: func() string {
			if reflect.DeepEqual(in.outfit().look, appearance{Style: defaultStyle}) {
				return "现在就是默认"
			}
			return ""
		}, do: func() {
			a.from(reset)
			a.restyle(func(l *appearance) { *l = appearance{Style: defaultStyle} })
		}})
	}, func() {
		ui.Row().Style(s.Gap(14), s.Wrap(true)).Children(func() {
			for _, x := range styles {
				a.styleTile(x)
			}
		})
		a.choice("明暗", []option{{name: "深色"}, {name: "浅色"}}, func() int {
			if in.outfit().light() {
				return 1
			}
			return 0
		}, func(i int) { a.setTheme([]string{"dark", "light"}[i]) })
	})
	card(2, "颜色", "选一个底色和一个强调色，其余的颜色会跟着算好。", nil, func() {
		labeled("底色", func() {
			a.swatches(canvases["dark"], canvases["light"], func() string { return hexOf(in.outfit().palette().Bg) }, func(v string) {
				a.restyle(func(l *appearance) {
					if l.Canvas == nil {
						l.Canvas = map[string]string{}
					}
					l.Canvas[a.themeName] = v
				})
			})
		})
		labeled("强调色", func() {
			a.swatches(accents, accents, func() string { o := in.outfit(); return o.look.accent(o.mode) }, func(v string) {
				a.restyle(func(l *appearance) { l.Accent = v })
			})
		})
	})
	card(3, "字体", "标题可以单独换成衬线。", nil, func() {
		a.choice("标题", []option{{name: "黑体"}, {name: "衬线"}}, func() int {
			if in.outfit().look.serif() {
				return 1
			}
			return 0
		}, func(i int) { a.restyle(func(l *appearance) { l.Titles = []string{"sans", "serif"}[i] }) })
		labeled("界面字体", func() {
			font := func() string { return in.outfit().look.Font }
			name := ui.NewSignal("")
			ui.Watch(font, func(value, _ string) { name.Set(value) })
			save := func() { a.restyle(func(l *appearance) { l.Font = strings.TrimSpace(name.Peek()) }) }
			ui.Row().Style(s.Gap(8), s.MaxWidth(420), s.Width(s.Fill)).Children(func() {
				ui.TextInput(name).Placeholder("已装字体的名字，留空用默认").OnSubmit(a.on(save)).
					Style(s.FontSize(13), s.Grow(1), s.Shrink(1), s.MinWidth(120)).Label("界面字体")
				a.button("应用", button{do: save})
			})
		})
	})
	words("也可以让接上 MCP 的 agent 来改：说想要的样子就行，它能单独改每一种颜色。", 13, pal.Text3, s.Pretty(true))
}

func labeled(name string, body func()) {
	ui.Column().Style(s.Gap(8)).Children(func() {
		words(name, 12, pal.Text3)
		body()
	})
}

// styleTile shows a style by a small window in its own colors.
func (a *App) styleTile(x styleOf) {
	in := here()
	name := func() string {
		if in.outfit().light() {
			return x.name[1]
		}
		return x.name[0]
	}
	of := func(role func(*Palette) *s.Color) func() s.Color {
		return func() s.Color {
			if in.outfit().light() {
				return *role(&x.light)
			}
			return *role(&x.dark)
		}
	}
	bg, panel := of(func(p *Palette) *s.Color { return &p.Bg }), of(func(p *Palette) *s.Color { return &p.Panel })
	border, raised := of(func(p *Palette) *s.Color { return &p.Border }), of(func(p *Palette) *s.Color { return &p.Raised })
	text, text3 := of(func(p *Palette) *s.Color { return &p.Text }), of(func(p *Palette) *s.Color { return &p.Text3 })
	surface, gauge := of(func(p *Palette) *s.Color { return &p.Card }), of(func(p *Palette) *s.Color { return &p.Gauge })
	filled, accent := of(func(p *Palette) *s.Color { return &p.Ink }), of(func(p *Palette) *s.Color { return &p.Accent })
	on := func() bool { return in.outfit().look.Style == x.id }
	bar := func(w, h float32, c func() s.Color) {
		ui.Box().Style(s.Width(w), s.Height(h), s.Radius(round), s.Background(c))
	}
	var tile ui.Element
	tile = ui.ButtonBase().Style(s.Direction(s.Vertical), s.Align(s.Stretch), s.Gap(10), s.Padding(8, 8, 10, 8), s.Radius(radiusGroup), s.BorderWidth(1),
		s.Width(210), s.Cursor(s.CursorPointer), s.Background(pal.Raised.Alpha(0)), s.BorderColor(pal.Border),
		s.Hover(s.BorderColor(pal.BorderStrong)), s.When(on, s.BorderColor(pal.Accent))).
		Label(func() string { return "样式：" + name() }).OnClick(func() {
		a.from(tile)
		a.restyle(func(l *appearance) { *l = appearance{Style: x.id, Font: l.Font} })
	}).Children(func() {
		ui.Row().Style(s.Height(84), s.Radius(radiusGroup-8), s.Overflow(s.Clip), s.Background(bg), s.BorderWidth(1), s.BorderColor(border)).Children(func() {
			ui.Column().Style(s.Width(52), s.Padding(9, 7), s.Gap(6), s.Background(panel)).Children(func() {
				bar(26, 4, text)
				ui.Box().Style(s.Height(11), s.Radius(3), s.Background(raised))
				bar(30, 4, text3)
				bar(22, 4, text3)
			})
			ui.Column().Style(s.Grow(1), s.Padding(9), s.Gap(7)).Children(func() {
				ui.Column().Style(s.Grow(1), s.Padding(8), s.Gap(7), s.Radius(5), s.Background(surface), s.BorderWidth(1), s.BorderColor(border)).Children(func() {
					bar(54, 5, text)
					bar(88, 4, gauge)
					ui.Row().Style(s.Gap(5)).Children(func() {
						bar(26, 9, filled)
						bar(16, 9, accent)
					})
				})
			})
		})
		ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Padding(0, 4)).Children(func() {
			words(name, 13, pal.Text, s.FontWeight(600))
			words(x.note, 12, pal.Text3)
		})
	})
}

// swatches are colors to pick from, on the dark side and on the light one, and a field for any other.
func (a *App) swatches(dark, light []option, now func() string, pick func(string)) {
	in := here()
	typed, wrong := ui.NewSignal(ui.Untrack(now)), ui.NewSignal(false)
	ui.Watch(now, func(v, _ string) { typed.Set(v); wrong.Set(false) })
	var use ui.Element
	take := func() {
		v := strings.TrimSpace(typed.Peek())
		if v != "" && v[0] != '#' {
			v = "#" + v
		}
		if !hexColor.MatchString(v) {
			wrong.Set(true)
			return
		}
		wrong.Set(false)
		a.from(use)
		pick(strings.ToUpper(v))
	}
	ui.Row().Style(s.Gap(10), s.Align(s.Center), s.Wrap(true)).Children(func() {
		for i := range dark {
			it := func() option {
				if in.outfit().light() {
					return light[i]
				}
				return dark[i]
			}
			on := func() bool { return strings.EqualFold(now(), it().name) }
			var dot ui.Element
			dot = ui.ButtonBase().Style(s.Size(30), s.Radius(round), s.Padding(0), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
				s.Background(s.Transparent), s.BorderWidth(2), s.BorderColor(pal.Text.Alpha(0)), s.When(on, s.BorderColor(pal.Text))).
				Label(func() string { return it().note }).Tooltip(func() string { return it().note + " " + it().name }).
				OnClick(func() { a.from(dot); pick(ui.Untrack(it).name) }).Children(func() {
				ui.Box().Style(s.Size(22), s.Radius(round), s.Background(func() s.Color { return s.Hex(it().name) }), s.BorderWidth(1), s.BorderColor(pal.BorderStrong))
			})
		}
		ui.TextInput(typed).OnSubmit(a.on(take)).Style(field, s.Width(104)).Label("自定义颜色")
		use = a.button("用这个", button{look: is(ghost), do: take}, smallButton)
	})
	words(func() string {
		if wrong.Get() {
			return "这个颜色认不出来，写成 #4C7DFF 这样的六位。"
		}
		return "" // its line is kept, so that what is below stays
	}, 12, pal.Danger, s.FixedLineHeight(17), s.MinHeight(17))
}

// ─── By an agent ─────────────────────────────────────────────────────────────

func (a *App) agentLookTool(_ context.Context, args json.RawMessage) (any, error) {
	var in struct {
		Mode string `json:"mode"`
		appearance
	}
	dec := json.NewDecoder(bytes.NewReader(args))
	dec.DisallowUnknownFields()
	if len(args) > 0 {
		if err := dec.Decode(&in); err != nil {
			return nil, err
		}
	}
	if in.Mode != "" {
		if err := checkMode(in.Mode); err != nil {
			return nil, err
		}
	}
	var out map[string]any
	var failed error
	a.onMain(func() {
		l := a.dressed
		if in.Style != "" { // from the style on: what was changed of the last one is gone
			l = appearance{Style: in.Style, Font: l.Font}
		}
		l.Canvas, l.Colors = maps.Clone(l.Canvas), maps.Clone(l.Colors)
		if l.Canvas == nil {
			l.Canvas = map[string]string{}
		}
		maps.Copy(l.Canvas, in.Canvas)
		for mode, roles := range in.Colors {
			merged := maps.Clone(l.Colors[mode])
			if merged == nil {
				merged = map[string]string{}
			}
			maps.Copy(merged, roles)
			if l.Colors == nil {
				l.Colors = map[string]map[string]string{}
			}
			l.Colors[mode] = merged
		}
		for _, x := range []struct{ to, from *string }{{&l.Accent, &in.Accent}, {&l.Titles, &in.Titles}, {&l.Font, &in.Font}} {
			if *x.from != "" {
				*x.to = *x.from
			}
		}
		if in.Mode != "" || !reflect.DeepEqual(in.appearance, appearance{}) {
			if !reflect.DeepEqual(in.appearance, appearance{}) {
				if failed = a.setAppearance(l); failed != nil {
					return
				}
			}
			if in.Mode != "" {
				a.setTheme(in.Mode)
			}
			a.redraw()
		}
		p := a.dressed.palette(a.themeName)
		colors := map[string]string{}
		for role, c := range p.roles() {
			colors[role] = hexOf(*c)
		}
		out = map[string]any{"mode": a.themeName, "appearance": a.dressed, "colors_now": colors}
	})
	if failed != nil {
		return nil, fmt.Errorf("nothing changed: %w", failed)
	}
	return out, nil
}

const lookSchema = `{"type":"object","additionalProperties":false,"properties":{
"style":{"type":"string","enum":["black","warm"],"description":"Start again from this style. black is the default; black alone resets everything but the font."},
"mode":{"type":"string","enum":["dark","light"]},
"canvas":{"type":"object","description":"The background per mode, as {\"dark\":\"#000000\"}. The other grays follow from it.","additionalProperties":{"type":"string"}},
"accent":{"type":"string","description":"#RRGGBB"},
"titles":{"type":"string","enum":["sans","serif"]},
"font":{"type":"string","description":"An installed font for the interface."},
"colors":{"type":"object","description":"Single roles per mode, over what follows from canvas and accent: {\"dark\":{\"card\":\"#0F0F0F\"}}. The answer of a call without arguments names the roles.","additionalProperties":{"type":"object","additionalProperties":{"type":"string"}}}}}`
