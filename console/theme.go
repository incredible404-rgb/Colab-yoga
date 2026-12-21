package main

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Palette follows anthropic.com's design tokens (its CSS: ivory #FAF9F5 / #F0EEE6 /
// #E8E6DC, slate #141413…#5E5D59, clay #D97757 / #C6613F, sky #6A9BCC, olive #788C5D),
// with its dark theme built from the same slate ramp.
type Palette struct {
	Bg, Panel, Card, Raised, Hover        s.Color
	Border, BorderStrong                  s.Color
	Text, Text2, Text3                    s.Color
	Accent, AccentHover, AccentText       s.Color
	Ink, InkHover, InkText                s.Color // primary buttons: ink on ivory, ivory on slate
	Success, Warning, Danger, Info, Muted s.Color
	Off                                   s.Color // the label of a control that cannot be used now
	ChartVRAM, ChartRAM, ChartDisk        s.Color
}

// Fonts installed on this machine; DirectWrite falls back along each list, CJK included.
const (
	fontSerif = "Anthropic Serif, Anthropic Serif Web Display Light, Noto Serif SC, Georgia"
	fontSans  = "Segoe UI Variable Text, Segoe UI, Noto Sans SC, Microsoft YaHei UI"
	fontMono  = "Anthropic Mono Web, Cascadia Mono, Consolas, Noto Sans SC"
)

var darkPalette = Palette{
	Bg: s.Hex("#1F1E1D"), Panel: s.Hex("#1A1918"), Card: s.Hex("#262624"),
	Raised: s.Hex("#30302E"), Hover: s.Hex("#3D3D3A"),
	Border: s.Hex("#30302E"), BorderStrong: s.Hex("#4D4C48"),
	Text: s.Hex("#FAF9F5"), Text2: s.Hex("#C2C0B6"), Text3: s.Hex("#9C9A92"),
	Accent: s.Hex("#D97757"), AccentHover: s.Hex("#E08A6D"), AccentText: s.Hex("#141413"),
	Ink: s.Hex("#FAF9F5"), InkHover: s.Hex("#E8E6DC"), InkText: s.Hex("#141413"),
	Success: s.Hex("#9CB27A"), Warning: s.Hex("#D9A55B"), Danger: s.Hex("#E07A6A"),
	Info: s.Hex("#90C3F6"), Muted: s.Hex("#73726C"),
	Off:       s.Hex("#73726C"),
	ChartVRAM: s.Hex("#D97757"), ChartRAM: s.Hex("#6A9BCC"), ChartDisk: s.Hex("#9CB27A"),
}

var lightPalette = Palette{
	Bg: s.Hex("#FAF9F5"), Panel: s.Hex("#F5F4ED"), Card: s.Hex("#FFFFFF"),
	Raised: s.Hex("#F0EEE6"), Hover: s.Hex("#E8E6DC"),
	Border: s.Hex("#E8E6DC"), BorderStrong: s.Hex("#D1CFC5"),
	Text: s.Hex("#141413"), Text2: s.Hex("#3D3D3A"), Text3: s.Hex("#73726C"),
	Accent: s.Hex("#D97757"), AccentHover: s.Hex("#C6613F"), AccentText: s.Hex("#FFFFFF"),
	Ink: s.Hex("#141413"), InkHover: s.Hex("#30302E"), InkText: s.Hex("#FAF9F5"),
	Success: s.Hex("#788C5D"), Warning: s.Hex("#B5822E"), Danger: s.Hex("#BF4D43"),
	Info: s.Hex("#6A9BCC"), Muted: s.Hex("#B0AEA5"),
	Off:       s.Hex("#8F8D85"), // Muted is too faint for a label on ivory
	ChartVRAM: s.Hex("#D97757"), ChartRAM: s.Hex("#6A9BCC"), ChartDisk: s.Hex("#788C5D"),
}

// pal is what the view draws with: each color shows its light or its dark side, as the
// window's theme says, so a switch of theme runs no part of the view again.
var pal = pairPalettes(lightPalette, darkPalette)

func pairPalettes(l, d Palette) Palette {
	m := s.LightDark
	return Palette{
		Bg: m(l.Bg, d.Bg), Panel: m(l.Panel, d.Panel), Card: m(l.Card, d.Card),
		Raised: m(l.Raised, d.Raised), Hover: m(l.Hover, d.Hover),
		Border: m(l.Border, d.Border), BorderStrong: m(l.BorderStrong, d.BorderStrong),
		Text: m(l.Text, d.Text), Text2: m(l.Text2, d.Text2), Text3: m(l.Text3, d.Text3),
		Accent: m(l.Accent, d.Accent), AccentHover: m(l.AccentHover, d.AccentHover), AccentText: m(l.AccentText, d.AccentText),
		Ink: m(l.Ink, d.Ink), InkHover: m(l.InkHover, d.InkHover), InkText: m(l.InkText, d.InkText),
		Success: m(l.Success, d.Success), Warning: m(l.Warning, d.Warning), Danger: m(l.Danger, d.Danger),
		Info: m(l.Info, d.Info), Muted: m(l.Muted, d.Muted),
		Off:       m(l.Off, d.Off),
		ChartVRAM: m(l.ChartVRAM, d.ChartVRAM), ChartRAM: m(l.ChartRAM, d.ChartRAM), ChartDisk: m(l.ChartDisk, d.ChartDisk),
	}
}

// consoleTheme is the theme by its name in the settings; it makes MyGo's own widgets
// (inputs, choices, dialogs, scroll bars) match.
func consoleTheme(name string) *ui.Theme {
	t, p := ui.DarkTheme(), darkPalette
	if name == "light" {
		t, p = ui.LightTheme(), lightPalette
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
	t.Font = fontSans
	return t
}
