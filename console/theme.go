package main

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Palette is every color the console draws with, by its role.
type Palette struct {
	Bg, Panel, Card, Raised, Hover        s.Color
	Border, BorderStrong                  s.Color
	Text, Text2, Text3                    s.Color
	Accent, AccentHover, AccentText       s.Color
	Ink, InkHover, InkText                s.Color // primary buttons: the text's color, filled
	Success, Warning, Danger, Info, Muted s.Color
	Off                                   s.Color // the label of a control that cannot be used now
	Gauge                                 s.Color
	Billing                               s.Color // what costs money right now, whatever the accent is
}

// roles names the colors as a setting or an agent does.
func (p *Palette) roles() map[string]*s.Color {
	return map[string]*s.Color{"background": &p.Bg, "sidebar": &p.Panel, "card": &p.Card, "raised": &p.Raised, "hover": &p.Hover,
		"border": &p.Border, "borderStrong": &p.BorderStrong, "text": &p.Text, "textSecondary": &p.Text2, "textMuted": &p.Text3,
		"accent": &p.Accent, "accentHover": &p.AccentHover, "accentText": &p.AccentText,
		"button": &p.Ink, "buttonHover": &p.InkHover, "buttonText": &p.InkText,
		"success": &p.Success, "warning": &p.Warning, "danger": &p.Danger, "info": &p.Info, "muted": &p.Muted,
		"disabled": &p.Off, "gauge": &p.Gauge, "billing": &p.Billing}
}

// ─── What the user chose ─────────────────────────────────────────────────────

// appearance is how the console looks: a style to start from, and what differs from it. One
// background and one accent make a whole palette; single roles can be set over that.
type appearance struct {
	Style  string                       `json:"style"`            // a style's id
	Canvas map[string]string            `json:"canvas,omitempty"` // "dark" or "light" → the background
	Accent string                       `json:"accent,omitempty"`
	Titles string                       `json:"titles,omitempty"` // "sans" or "serif"
	Font   string                       `json:"font,omitempty"`   // of the interface, before the ones that come with the style
	Colors map[string]map[string]string `json:"colors,omitempty"` // "dark" or "light" → role → color
}

type styleOf struct {
	id, note    string
	name        [2]string // of its dark and its light side
	dark, light Palette
	accent      [2]string // dark, light
	serif       bool
}

const defaultStyle = "black"

var styles = []styleOf{
	{id: "black", name: [2]string{"纯黑", "纯白"}, note: "默认", dark: darkPalette, light: lightPalette, accent: [2]string{blueOnDark, blueOnLight}},
	{id: "warm", name: [2]string{"暖灰", "米白"}, note: "衬线标题", dark: warmDark, light: warmLight, accent: [2]string{"#D97757", "#D97757"}, serif: true},
}

const (
	blueOnDark  = "#4C7DFF"
	blueOnLight = "#2F62F0"
)

var (
	darkPalette  = derive(s.Hex("#000000"), s.Hex(blueOnDark))
	lightPalette = derive(s.Hex("#FFFFFF"), s.Hex(blueOnLight))
)

var warmDark = Palette{
	Bg: s.Hex("#1F1E1D"), Panel: s.Hex("#1A1918"), Card: s.Hex("#262624"),
	Raised: s.Hex("#30302E"), Hover: s.Hex("#3D3D3A"),
	Border: s.Hex("#30302E"), BorderStrong: s.Hex("#4D4C48"),
	Text: s.Hex("#FAF9F5"), Text2: s.Hex("#C2C0B6"), Text3: s.Hex("#9C9A92"),
	Accent: s.Hex("#D97757"), AccentHover: s.Hex("#E08A6D"), AccentText: s.Hex("#141413"),
	Ink: s.Hex("#FAF9F5"), InkHover: s.Hex("#E8E6DC"), InkText: s.Hex("#141413"),
	Success: s.Hex("#9CB27A"), Warning: s.Hex("#D9A55B"), Danger: s.Hex("#E07A6A"),
	Info: s.Hex("#90C3F6"), Muted: s.Hex("#73726C"),
	Off:     s.Hex("#73726C"),
	Gauge:   s.Hex("#6A9BCC"),
	Billing: s.Hex("#D97757"),
}

var warmLight = Palette{
	Bg: s.Hex("#FAF9F5"), Panel: s.Hex("#F5F4ED"), Card: s.Hex("#FFFFFF"),
	Raised: s.Hex("#F0EEE6"), Hover: s.Hex("#E8E6DC"),
	Border: s.Hex("#E8E6DC"), BorderStrong: s.Hex("#D1CFC5"),
	Text: s.Hex("#141413"), Text2: s.Hex("#3D3D3A"), Text3: s.Hex("#73726C"),
	Accent: s.Hex("#D97757"), AccentHover: s.Hex("#C6613F"), AccentText: s.Hex("#FFFFFF"),
	Ink: s.Hex("#141413"), InkHover: s.Hex("#30302E"), InkText: s.Hex("#FAF9F5"),
	Success: s.Hex("#788C5D"), Warning: s.Hex("#B5822E"), Danger: s.Hex("#BF4D43"),
	Info: s.Hex("#6A9BCC"), Muted: s.Hex("#B0AEA5"),
	Off:     s.Hex("#8F8D85"), // Muted is too faint for a label on ivory
	Gauge:   s.Hex("#6A9BCC"),
	Billing: s.Hex("#C6613F"),
}

// derive makes a palette of its background and its accent: everything between is a step from the
// background towards the text.
func derive(canvas, accent s.Color) Palette {
	dark := luminance(canvas) < 0.4
	fg := s.Hex("#18181B")
	if dark {
		fg = s.Hex("#E6E6E6")
	}
	at := func(onDark, onLight float64) s.Color {
		if dark {
			return mix(canvas, fg, onDark)
		}
		return mix(canvas, fg, onLight)
	}
	p := Palette{
		Bg: canvas, Panel: at(0, 0.02), Card: at(0.065, 0), Raised: at(0.13, 0.055), Hover: at(0.20, 0.10),
		Border: at(0.115, 0.10), BorderStrong: at(0.23, 0.20),
		Text: fg, Text2: at(0.80, 0.78), Text3: at(0.64, 0.62),
		Accent: accent, AccentHover: mix(accent, fg, 0.16), AccentText: s.Hex("#FFFFFF"),
		Ink: fg, InkHover: at(0.86, 0.86), InkText: canvas,
		Muted: at(0.46, 0.42), Off: at(0.44, 0.48), Gauge: at(0.62, 0.55),
		Success: s.Hex("#55D0A2"), Warning: s.Hex("#E5B454"), Danger: s.Hex("#FD6366"), Info: s.Hex("#7AA2FF"), Billing: s.Hex("#F5A15B"),
	}
	if !dark {
		p.Success, p.Warning, p.Danger, p.Info, p.Billing = s.Hex("#0E8A5F"), s.Hex("#A66A00"), s.Hex("#D13438"), s.Hex("#2F62F0"), s.Hex("#C2570C")
	}
	if luminance(accent) > 0.6 {
		p.AccentText = s.Hex("#0A0A0A")
	}
	return p
}

func mix(a, b s.Color, t float64) s.Color {
	f := func(x, y uint8) uint8 { return uint8(float64(x) + (float64(y)-float64(x))*t + 0.5) }
	return s.RGB(f(a.R, b.R), f(a.G, b.G), f(a.B, b.B))
}

func luminance(c s.Color) float64 {
	return (0.2126*float64(c.R) + 0.7152*float64(c.G) + 0.0722*float64(c.B)) / 255
}

func hexOf(c s.Color) string { return fmt.Sprintf("#%02X%02X%02X", c.R, c.G, c.B) }

var hexColor = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)

// check says what is wrong with an appearance from outside: the settings file, an agent, a field.
func (l appearance) check() error {
	if !slices.ContainsFunc(styles, func(x styleOf) bool { return x.id == l.Style }) {
		return fmt.Errorf("no style %q", l.Style)
	}
	if l.Titles != "" && l.Titles != "sans" && l.Titles != "serif" {
		return fmt.Errorf("titles is sans or serif, not %q", l.Titles)
	}
	if len(l.Font) > 100 || strings.ContainsAny(l.Font, "\n\r") {
		return fmt.Errorf("not the name of a font")
	}
	color := func(what, v string) error {
		if !hexColor.MatchString(v) {
			return fmt.Errorf("%s is a color like #4C7DFF, not %q", what, v)
		}
		return nil
	}
	if l.Accent != "" {
		if err := color("accent", l.Accent); err != nil {
			return err
		}
	}
	for mode, v := range l.Canvas {
		if err := checkMode(mode); err != nil {
			return err
		}
		if err := color("canvas", v); err != nil {
			return err
		}
		if (luminance(s.Hex(v)) < 0.4) != (mode == "dark") {
			return fmt.Errorf("%s 不适合做%s的底色", v, map[string]string{"dark": "深色", "light": "浅色"}[mode])
		}
	}
	known := (&Palette{}).roles()
	for mode, roles := range l.Colors {
		if err := checkMode(mode); err != nil {
			return err
		}
		for role, v := range roles {
			if known[role] == nil {
				return fmt.Errorf("no color role %q", role)
			}
			if err := color(role, v); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkMode(mode string) error {
	if mode != "dark" && mode != "light" {
		return fmt.Errorf("the mode is dark or light, not %q", mode)
	}
	return nil
}

func (l appearance) base() styleOf {
	return styles[slices.IndexFunc(styles, func(x styleOf) bool { return x.id == l.Style })]
}

func (l appearance) serif() bool {
	return l.Titles == "serif" || l.Titles == "" && l.base().serif
}

func (l appearance) accent(mode string) string {
	if l.Accent != "" {
		return l.Accent
	}
	return l.base().accent[map[string]int{"dark": 0, "light": 1}[mode]]
}

func (l appearance) sans() string {
	if l.Font != "" {
		return l.Font + ", " + fontSans
	}
	return fontSans
}

func (l appearance) palette(mode string) Palette {
	b := l.base()
	p := b.dark
	if mode == "light" {
		p = b.light
	}
	if canvas := l.Canvas[mode]; canvas != "" {
		p = derive(s.Hex(canvas), s.Hex(l.accent(mode)))
	} else if l.Accent != "" {
		d := derive(p.Bg, s.Hex(l.Accent))
		p.Accent, p.AccentHover, p.AccentText = d.Accent, d.AccentHover, d.AccentText
	}
	roles := p.roles()
	for role, v := range l.Colors[mode] {
		*roles[role] = s.Hex(v)
	}
	return p
}

// ─── What the view draws with ────────────────────────────────────────────────

// Fonts installed on this machine; DirectWrite falls back along each list, CJK included.
const (
	fontSerif = "Anthropic Serif, Anthropic Serif Web Display Light, Noto Serif SC, Georgia"
	fontSans  = "Segoe UI Variable Text, Segoe UI, Noto Sans SC, Microsoft YaHei UI"
	fontMono  = "Anthropic Mono Web, Cascadia Mono, Consolas, Noto Sans SC"
)

// pal is what the view draws with. Each color shows its dark or its light side as the theme around it
// says, so that both sides of a look can show at once (sides.go).
var pal Palette

// The styles made of the palette, which dress makes again with it.
var (
	barStyle   s.Attr // the bar across the top, of the console and of the sign-in page
	quietRow   s.Attr // a row at the foot of the rail: an outline that fills in under the pointer
	hairline   s.Attr
	choiceRow  s.Attr
	choiceItem s.Attr
	flySurface s.Color
	looks      [gray + 1]s.Attr
	stageLooks [stageFailed + 1]s.Attr
)

// The faces follow a signal, so that another one makes nothing anew.
var (
	serifFaces = ui.NewSignal(false)
	// digits is for numbers that change in place: every digit as wide as the others.
	digits = s.Of(s.FontFeatures("tnum"), s.When(serifFaces.Get, s.Font(fontMono)))
)

// titleFace is a heading of a size. The sans face is bold and says as much in a smaller one; a line
// of either is as high, so that the page stays where it is as they change.
func titleFace(size func() float32) s.Attr {
	return s.Dynamic(func() s.Attr {
		if serifFaces.Get() {
			return s.Of(s.Font(fontSerif), s.FontSize(size()), s.LineHeight(1.5))
		}
		small := float32(int(size()*0.8 + 0.5))
		return s.Of(s.FontWeight(600), s.FontSize(small), s.LineHeight(1.5*size()/small))
	})
}

func init() { dress(appearance{Style: defaultStyle}, "dark") }

func dress(l appearance, mode string) {
	pal = l.palette(mode)
	if paired(l) {
		pal = pairPalettes(l.palette("light"), l.palette("dark"))
	}
	barStyle = s.Of(s.Height(60), s.PaddingX(22), s.Gap(14), s.Align(s.Center), s.Background(pal.Panel),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.Border), themeMotion)
	quietRow = s.Of(s.Padding(8, 10), s.Radius(10), s.Cursor(s.CursorPointer), s.BorderWidth(1),
		s.Background(pal.Raised.Alpha(0)), s.BorderColor(pal.Border),
		s.Hover(s.Background(pal.Raised.Alpha(0.55)), s.BorderColor(pal.BorderStrong)), colorMotion)
	hairline = s.Of(s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.BorderStrong.Alpha(0.7)))
	choiceRow = s.Of(s.AlignSelf(s.Start), s.Align(s.Stretch), s.Padding(3), s.Gap(2), s.Radius(12), s.Background(pal.Panel), themeMotion)
	choiceItem = s.Of(s.Direction(s.Vertical), s.Align(s.Center), s.Justify(s.Center), s.Gap(1), s.Padding(7, 18), s.MinWidth(76),
		s.Radius(9), s.Cursor(s.CursorPointer), s.TextColor(pal.Text2), s.Hover(s.TextColor(pal.Text)), s.Background(pal.Hover.Alpha(0)), s.Checked(s.TextColor(pal.Text), s.Background(pal.Hover)), colorMotion)
	flySurface = pal.Raised
	stageLooks = [...]s.Attr{
		stageAhead:   s.Of(s.BorderWidth(1), s.BorderColor(pal.BorderStrong), s.Background(pal.Success.Alpha(0))),
		stageRunning: s.Of(s.BorderWidth(2), s.BorderColor(pal.Warning), s.Background(pal.Success.Alpha(0))),
		stageDone:    s.Of(s.BorderWidth(1), s.BorderColor(s.Transparent), s.Background(pal.Success.Alpha(0.18))),
		stageFailed:  s.Of(s.BorderWidth(2), s.BorderColor(pal.Danger), s.Background(pal.Success.Alpha(0))),
	}
	looks = [...]s.Attr{
		outline: face(pal.Raised.Alpha(0), pal.Raised, pal.Text, pal.BorderStrong),
		ink:     face(pal.Ink, pal.InkHover, pal.InkText, pal.Ink),
		ghost:   face(pal.Raised.Alpha(0), pal.Raised, pal.Text2, s.Transparent),
		danger:  face(pal.Danger.Alpha(0), pal.Danger.Alpha(0.14), pal.Danger, pal.Danger.Alpha(0.55)),
		warn:    face(pal.Warning.Alpha(0.14), pal.Warning.Alpha(0.26), pal.Warning, pal.Warning.Alpha(0.55)),
		gray:    s.Of(face(pal.Raised.Alpha(0), pal.Raised.Alpha(0), pal.Off, s.Transparent), s.Cursor(s.CursorDefault)),
	}
}

// MyGo tells 224 pairs of colors apart, and shows those past them light. pairs are the ones made.
var pairs = map[[2]s.Color]bool{}

// paired reports whether the colors of a look have, or can still have, two sides. After many looks
// of the user's own in one session one does without: its view is made anew for the other side.
func paired(l appearance) bool {
	light, dark := l.palette("light"), l.palette("dark")
	left := 180 - len(pairs)
	d := dark.roles()
	for role, c := range light.roles() {
		if !pairs[[2]s.Color{*c, *d[role]}] {
			left--
		}
	}
	return left >= 0
}

func pairPalettes(l, d Palette) Palette {
	var p Palette
	light, dark := l.roles(), d.roles()
	for role, c := range p.roles() {
		pairs[[2]s.Color{*light[role], *dark[role]}] = true
		*c = s.LightDark(*light[role], *dark[role])
	}
	return p
}

// worn is the theme within the view, whose background is that of what opens over it: dialogs, menus
// and popovers lie a step above the page, as cards do. The page's own the view paints.
func (l appearance) worn(mode string) *ui.Theme {
	t := l.theme(mode)
	t.Background = l.palette(mode).Card
	return t
}

// theme makes MyGo's own widgets (inputs, choices, dialogs, scroll bars) match.
func (l appearance) theme(mode string) *ui.Theme {
	t, p := ui.DarkTheme(), l.palette(mode)
	if mode == "light" {
		t = ui.LightTheme()
	}
	t.Background, t.Surface, t.SurfaceHover, t.SurfacePressed = p.Bg, p.Raised, p.Hover, p.BorderStrong
	t.Border, t.Text, t.TextMuted = p.BorderStrong, p.Text, p.Text3
	t.Accent, t.AccentHover, t.AccentPressed, t.AccentText = p.Accent, p.AccentHover, p.AccentHover, p.AccentText
	t.InactiveAccent = p.Accent
	t.Danger, t.Warning, t.Success = p.Danger, p.Warning, p.Success
	t.Focus = p.Accent
	t.Selection = p.Accent.Alpha(0.35)
	t.Inverse, t.InverseText = p.Ink, p.InkText
	t.Scrollbar = p.BorderStrong
	t.Radius = 8
	t.FontSize = 14
	t.Font = l.sans()
	return t
}
