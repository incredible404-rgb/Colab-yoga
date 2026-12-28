package main

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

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

// roles names the colors that can be set one by one, as a setting or an agent does. The others follow
// from them.
func (p *Palette) roles() map[string]*s.Color {
	return map[string]*s.Color{"background": &p.Bg, "sidebar": &p.Panel, "card": &p.Card, "raised": &p.Raised, "hover": &p.Hover,
		"border": &p.Border, "borderStrong": &p.BorderStrong, "text": &p.Text, "textSecondary": &p.Text2, "textMuted": &p.Text3,
		"accent": &p.Accent, "accentHover": &p.AccentHover, "accentText": &p.AccentText,
		"button": &p.Ink, "success": &p.Success, "warning": &p.Warning, "danger": &p.Danger, "gauge": &p.Gauge}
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
	Bg: s.Hex("#1F1E1D"), Panel: s.Hex("#1B1918"), Card: s.Hex("#2B2826"),
	Raised: s.Hex("#3B3633"), Hover: s.Hex("#48413D"),
	Border: s.Hex("#3B3633"), BorderStrong: s.Hex("#554D48"),
	Text: s.Hex("#FAF9F5"), Text2: s.Hex("#D3CBC5"), Text3: s.Hex("#B5AAA3"),
	Accent: s.Hex("#D97757"), AccentHover: s.Hex("#E08A6D"), AccentText: s.Hex("#141413"),
	Ink: s.Hex("#FAF9F5"), InkHover: s.Hex("#E9E1D9"), InkText: s.Hex("#141413"),
	Success: s.Hex("#9CB27A"), Warning: s.Hex("#D9A55B"), Danger: s.Hex("#E07A6A"),
	Info: s.Hex("#90C3F6"), Muted: s.Hex("#726961"),
	Off:     s.Hex("#726961"),
	Gauge:   s.Hex("#6A9BCC"),
	Billing: s.Hex("#D97757"),
}

var warmLight = Palette{
	Bg: s.Hex("#FAF9F5"), Panel: s.Hex("#F7F3EF"), Card: s.Hex("#FFFFFF"),
	Raised: s.Hex("#F1EBE5"), Hover: s.Hex("#E9E1D9"),
	Border: s.Hex("#E9E1D9"), BorderStrong: s.Hex("#D5CAC1"),
	Text: s.Hex("#141413"), Text2: s.Hex("#48413D"), Text3: s.Hex("#726961"),
	Accent: s.Hex("#D97757"), AccentHover: s.Hex("#C6613F"), AccentText: s.Hex("#FFFFFF"),
	Ink: s.Hex("#141413"), InkHover: s.Hex("#3B3633"), InkText: s.Hex("#FAF9F5"),
	Success: s.Hex("#788C5D"), Warning: s.Hex("#B5822E"), Danger: s.Hex("#BF4D43"),
	Info: s.Hex("#6A9BCC"), Muted: s.Hex("#B5AAA3"),
	Off:     s.Hex("#92867E"), // Muted is too faint for a label on ivory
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
	if dark && canvas == s.Hex("#000000") {
		p.Panel, p.Card = s.Hex("#0B0B0B"), s.Hex("#191919")
		p.Raised, p.Hover = s.Hex("#2A2A2A"), s.Hex("#343434")
		p.Border, p.BorderStrong = s.Hex("#2F2F2F"), s.Hex("#454545")
		p.Text, p.Text2, p.Text3 = s.Hex("#EEEEEE"), s.Hex("#C9C9C9"), s.Hex("#9C9C9C")
		p.Ink = p.Text
	}
	if !dark && canvas == s.Hex("#FFFFFF") {
		p.Card, p.Raised, p.Hover = s.Hex("#F7F7F7"), s.Hex("#EDEDED"), s.Hex("#E2E2E2")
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
	fontSerif = "Anthropic Serif Web Display Light, Anthropic Serif, Noto Serif SC, Songti SC, Georgia"
	fontSans  = "Anthropic Sans Web Display Light, Anthropic Sans Web Text, Anthropic Sans, Segoe UI Variable Text, Segoe UI, Noto Sans SC, Microsoft YaHei UI"
	fontMono  = "Anthropic Mono Web, Cascadia Mono, Consolas, Noto Sans SC"
)

// pal is what the view draws with: colors of the theme around it, whatever that is, so that another
// look is another theme and nothing is made anew for it (panes.go). A theme of MyGo has twenty; worn
// puts these in them. The grays left over are the text's, seen through; two that a look does not
// change have a light and a dark side.
var pal = func() Palette {
	c := s.Palette
	seen := func(onDark, onLight float32) s.Color { return s.LightDark(c.Text.Alpha(onLight), c.Text.Alpha(onDark)) }
	return Palette{
		Bg: c.InverseText, Panel: c.Scrollbar, Card: c.Background, Raised: c.Surface, Hover: c.SurfaceHover,
		Border: c.SurfacePressed, BorderStrong: c.Border,
		Text: c.Text, Text2: c.AccentPressed, Text3: c.TextMuted,
		Accent: c.Accent, AccentHover: c.AccentHover, AccentText: c.AccentText,
		Ink: c.Inverse, InkHover: c.Inverse.Alpha(0.86), InkText: c.InverseText,
		Success: c.Success, Warning: c.Warning, Danger: c.Danger, Gauge: c.BorderStrong,
		Muted: seen(0.46, 0.42), Off: seen(0.44, 0.48),
		Info: s.LightDark(lightPalette.Info, darkPalette.Info), Billing: s.LightDark(lightPalette.Billing, darkPalette.Billing),
	}
}()

// The styles made of the palette.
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

// digits is for numbers that change in place: every digit as wide as the others.
func digits() s.Attr {
	return s.Of(s.FontFeatures("tnum"), s.When(here().serif.Get, s.Font(fontMono)))
}

// titleFace is a heading of a size. The sans face is bold and says as much in a smaller one; a line
// of either is as high, so that the page stays where it is as they change.
func titleFace(size func() float32) s.Attr {
	serif := here().serif
	return s.Dynamic(func() s.Attr {
		if serif.Get() {
			return s.Of(s.Font(fontSerif), s.FontWeight(480), s.FontSize(size()), s.LineHeight(1.5))
		}
		small := float32(int(size()*0.9 + 0.5))
		return s.Of(s.FontWeight(600), s.FontSize(small), s.LineHeight(1.5*size()/small))
	})
}

// Corners come in these sizes. A box p inside another has the outer radius less p, so that both
// turn around one center: radiusGroup-3 is what sits 3 DIPs inside a group.
const (
	radiusSmall   = 6  // an icon's button, a line of text that can be clicked
	radiusRow     = 8  // chips, and rows in a list
	radiusControl = 12 // buttons, fields, toasts, a list with rows in it
	radiusGroup   = 16 // what holds controls: a model in the rail, a page's name, the log
	radiusCard    = 24 // a page's cards
	round         = 999
)

func init() {
	barStyle = s.Of(s.Height(60), s.PaddingX(22), s.Gap(14), s.Align(s.Center), s.Background(pal.Panel),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.Border), themeMotion)
	quietRow = s.Of(s.Padding(8, 10), s.Radius(radiusControl), s.Cursor(s.CursorPointer), s.BorderWidth(1),
		s.Background(pal.Raised.Alpha(0)), s.BorderColor(pal.Border),
		s.Hover(s.Background(pal.Raised.Alpha(0.55)), s.BorderColor(pal.BorderStrong)), colorMotion)
	hairline = s.Of(s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.BorderStrong.Alpha(0.7)))
	choiceRow = s.Of(s.AlignSelf(s.Start), s.Align(s.Stretch), s.Padding(3), s.Gap(2), s.Radius(radiusGroup), s.Background(pal.Panel), themeMotion)
	choiceItem = s.Of(s.Direction(s.Vertical), s.Align(s.Center), s.Justify(s.Center), s.Gap(1), s.Padding(7, 18), s.MinWidth(76),
		s.Radius(radiusGroup-3), s.Cursor(s.CursorPointer), s.TextColor(pal.Text2), s.Hover(s.TextColor(pal.Text)), s.Background(pal.Hover.Alpha(0)), s.Checked(s.TextColor(pal.Text), s.Background(pal.Hover)))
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

// worn is the theme within the view, with the colors where pal looks for them. Its background is that
// of what opens over it: dialogs, menus and popovers lie a step above the page, as cards do.
func (l appearance) worn(mode string) *ui.Theme {
	t, p := l.theme(mode), l.palette(mode)
	t.Background, t.SurfacePressed, t.AccentPressed, t.BorderStrong = p.Card, p.Border, p.Text2, p.Gauge
	t.Scrollbar, t.ScrollbarStyle.Thumb = p.Panel, p.BorderStrong
	t.InverseText = p.Bg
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
	// None, not the accent itself: with one MyGo fades the accents each time the keyboard leaves the
	// window, AccentPressed too, where worn keeps the color of text, and eases every color anew out of
	// the look the window was opened in.
	t.InactiveAccent = s.Color{}
	t.Danger, t.Warning, t.Success = p.Danger, p.Warning, p.Success
	t.Focus = p.Accent
	t.Selection = p.Accent.Alpha(0.35)
	t.Inverse, t.InverseText = p.Ink, p.InkText
	t.Scrollbar = p.BorderStrong
	t.Radius = radiusControl
	t.TooltipDelay, t.TooltipWarm = 500*time.Millisecond, 400*time.Millisecond // the next one along shows at once
	t.FontSize = 14
	t.Font = l.sans()
	return t
}
