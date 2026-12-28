package main

import (
	"bytes"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Whatever background and accent are chosen, the text on it can be read.
func TestEveryPaletteCanBeRead(t *testing.T) {
	apart := func(a, b s.Color) float64 { d := luminance(a) - luminance(b); return max(d, -d) }
	for mode, list := range canvases {
		for _, c := range list {
			for _, x := range accents {
				l := appearance{Style: defaultStyle, Canvas: map[string]string{mode: c.name}, Accent: x.name}
				if err := l.check(); err != nil {
					t.Fatal(err)
				}
				p := l.palette(mode)
				for what, d := range map[string]float64{"text": apart(p.Text, p.Card), "muted": apart(p.Text3, p.Card), "button": apart(p.Ink, p.InkText), "accent": apart(p.Accent, p.AccentText)} {
					if want := map[string]float64{"text": 0.6, "muted": 0.35, "button": 0.6, "accent": 0.35}[what]; d < want {
						t.Errorf("%s on %s with %s: %s is %.2f apart", mode, c.name, x.name, what, d)
					}
				}
			}
		}
	}
}

func TestTheAppearancePage(t *testing.T) {
	a := fakeApp(t)
	tt := show(t, a, 1440, 1000)
	click := func(what string) {
		t.Helper()
		if err := tt.Click(what); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		tt.Advance(time.Second)
	}
	at := func() string { c := tt.Image().RGBAAt(300, 990); return hexOf(s.RGB(c.R, c.G, c.B)) }
	click("外观")
	if at() != "#000000" {
		t.Errorf("the default is black, not %s", at())
	}
	click("炭灰")
	click("紫")
	if at() != "#141416" || a.dressed.Accent != "#8B7CF6" {
		t.Errorf("%s %+v", at(), a.dressed)
	}
	if again := newApp(a.paths).dressed; again.Canvas["dark"] != "#141416" || again.Accent != "#8B7CF6" {
		t.Errorf("not remembered: %+v", again)
	}
	click("浅色") // the background chosen was for dark
	if at() != "#FFFFFF" || a.dressed.Canvas["dark"] != "#141416" {
		t.Errorf("%s %+v", at(), a.dressed)
	}
	if _, ok := tt.Find("米白"); !ok || !tt.HasText("纯白") || tt.HasText("纯黑") {
		t.Error("the light sides have names of their own")
	}
	if _, ok := tt.Find("墨黑"); ok {
		t.Error("the backgrounds are still the dark ones")
	}
	click("深色")
	click("样式：暖灰")
	if at() != "#1F1E1D" || a.dressed.Canvas != nil || a.dressed.Accent != "" {
		t.Errorf("a style starts anew: %s %+v", at(), a.dressed)
	}
	click("恢复默认")
	if at() != "#000000" {
		t.Error(at())
	}
	_ = a.set.Set(map[string]any{"appearance": map[string]any{"style": "gone", "accent": "red"}})
	if l := newApp(a.paths).dressed; l.Style != defaultStyle || l.Accent != "" {
		t.Errorf("settings that make no sense: %+v", l)
	}
}

func TestAnAgentChangesTheAppearance(t *testing.T) {
	a := fakeApp(t)
	text, failed := call(t, a, "set_appearance", `{"accent":"#E36BAE","colors":{"dark":{"card":"#101820"}}}`)
	if failed || !strings.Contains(text, `"card":"#101820"`) || a.dressed.Accent != "#E36BAE" {
		t.Errorf("%v %s", failed, text)
	}
	_, _ = call(t, a, "set_appearance", `{"colors":{"dark":{"border":"#223344"}}}`)
	if a.dressed.Colors["dark"]["card"] != "#101820" || a.dressed.Accent != "#E36BAE" {
		t.Errorf("only what is given changes: %+v", a.dressed)
	}
	before := fmt.Sprint(a.themeName, a.dressed)
	for _, bad := range []string{`{"accent":"pink"}`, `{"colors":{"dark":{"crad":"#101820"}}}`, `{"canvas":{"dark":"#FFFFFF"}}`, `{"mode":"dim"}`, `{"radius":3}`} {
		if text, failed := call(t, a, "set_appearance", bad); !failed || fmt.Sprint(a.themeName, a.dressed) != before {
			t.Errorf("%s: %s", bad, text)
		}
	}
	if _, failed := call(t, a, "set_appearance", `{}`); failed || fmt.Sprint(a.themeName, a.dressed) != before {
		t.Error("asked only")
	}
}

// TestLookPictures writes the page in several looks. LOOK_DIR=... go test -run LookPictures
func TestLookPictures(t *testing.T) {
	dir := os.Getenv("LOOK_DIR")
	if dir == "" {
		t.Skip("set LOOK_DIR")
	}
	for name, set := range map[string]func(*App){
		"black": func(*App) {}, "light": func(a *App) { a.themeName = "light" },
		"warm":  func(a *App) { a.dressed = appearance{Style: "warm"} },
		"ivory": func(a *App) { a.dressed = appearance{Style: "warm"}; a.themeName = "light" },
		"own": func(a *App) {
			a.dressed = appearance{Style: "black", Canvas: map[string]string{"dark": "#0B1020"}, Accent: "#E36BAE"}
		},
	} {
		for _, page := range []string{"dashboard", "look", "connection"} {
			a := demoApp(t, true, false)
			set(a)
			a.page = page
			tt := show(t, a, 1440, 900)
			tt.Frame()
			tt.Advance(2 * time.Second)
			savePNG(t, filepath.Join(dir, name+"_"+page+".png"), tt.Image())
		}
	}
}

// A color tried further down the page leaves it where it is.
func TestTheAppearancePageStaysInPlace(t *testing.T) {
	a := fakeApp(t)
	a.page = "look"
	tt := show(t, a, 1100, 700)
	tt.Frame()
	tt.Advance(time.Second)
	tt.Scroll(ui.Point{X: 700, Y: 400}, 0, 250)
	tt.Advance(500 * time.Millisecond)
	was, _ := tt.Find("紫")
	if a.pageScroll.Y() < 100 {
		t.Fatalf("not scrolled: %v", a.pageScroll.Y())
	}
	if err := tt.Click("紫"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Advance(time.Second)
	if now, _ := tt.Find("紫"); now.Y != was.Y || a.dressed.Accent == "" {
		t.Errorf("from %v to %v", was.Y, now.Y)
	}
	// The same input stays mounted. Applying it again must keep a font
	// picked by an agent while this page was open.
	if _, failed := call(t, a, "set_appearance", `{"font":"Segoe UI"}`); failed {
		t.Fatal("could not change the font")
	}
	tt.Advance(time.Second)
	tt.Scroll(ui.Point{X: 700, Y: 400}, 0, 900)
	tt.Advance(500 * time.Millisecond)
	if err := tt.Click("应用"); err != nil || a.dressed.Font != "Segoe UI" {
		t.Errorf("applying the font again: %q, %v", a.dressed.Font, err)
	}
}

// Every style made of the palette is made again with it: the stages of a wake show their rings.
func TestTheStagesOfAWakeAreSeen(t *testing.T) {
	a := fakeApp(t)
	stateWaking(a)
	tt := show(t, a, 1440, 900)
	tt.Frame()
	tt.Advance(time.Second)
	r, ok := tt.Find("4")
	if !ok {
		t.Fatal("no fourth stage")
	}
	img, seen := tt.Image(), false
	for x := int(r.X) - 14; x < int(r.X); x++ {
		c := img.RGBAAt(x, int(r.Y+r.H/2))
		b := darkPalette.BorderStrong
		seen = seen || c.R == b.R && c.G == b.G && c.B == b.B
	}
	if !seen {
		t.Error("the stage ahead has no ring")
	}
}

// The option chosen lights up where it is: nothing moves, not even the page as the headings change.
func TestAChoiceStaysInPlace(t *testing.T) {
	a := fakeApp(t)
	a.page = "look"
	tt := show(t, a, 1100, 700)
	tt.Frame()
	tt.Advance(time.Second)
	tt.Scroll(ui.Point{X: 700, Y: 400}, 0, 900)
	tt.Advance(500 * time.Millisecond)
	was, _ := tt.Find("衬线")
	other, _ := tt.Find("黑体")
	if err := tt.Click("衬线"); err != nil {
		t.Fatal(err)
	}
	lit := func(r ui.Rect) uint8 { return tt.Image().RGBAAt(int(r.X)+8, int(r.Y+r.H/2)).R }
	last := lit(was)
	for range 30 {
		tt.Advance(16 * time.Millisecond)
		if now, _ := tt.Find("衬线"); now != was {
			t.Fatalf("from %v to %v", was, now)
		}
		if l := lit(was); l+1 < last {
			t.Fatalf("it flickers: %d after %d", l, last)
		} else {
			last = l
		}
	}
	if hover := darkPalette.Hover.R; last != hover || lit(other) == hover || !a.dressed.serif() {
		t.Errorf("lit %d, the other %d", last, lit(other))
	}
}

func TestEachStyleHasItsIcons(t *testing.T) {
	seen := map[string]bool{}
	for _, x := range styles {
		tray, window := (&App{dressed: appearance{Style: x.id}}).icons()
		for _, icon := range [][]byte{tray, window} {
			if _, err := png.Decode(bytes.NewReader(icon)); err != nil || seen[string(icon)] {
				t.Errorf("%s: %v, seen before %v", x.id, err, seen[string(icon)])
			}
			seen[string(icon)] = true
		}
	}
}

// Colors tried faster than they cross the window each spread without rebuilding the page.
func TestColorsTriedQuicklyEachSpread(t *testing.T) {
	a := fakeApp(t)
	a.page = "look"
	tt := show(t, a, 1100, 900)
	tt.Advance(2 * time.Second)
	most := 0
	made := tt.Stats().Made
	for i := range 9 {
		if err := tt.Click(accents[1+i%5].note); err != nil {
			t.Fatal(err)
		}
		most = max(most, len(a.panes.leaving))
		tt.Advance(90 * time.Millisecond)
		if want := accents[1+i%5].name; a.dressed.Accent != want || a.panes.outfit().look.Accent != want {
			t.Fatalf("click %d: %s, want %s", i, a.dressed.Accent, want)
		}
	}
	if most < 4 || most > maxWaves || tt.Stats().Made != made {
		t.Errorf("up to %d waves at once, %d new elements", most, tt.Stats().Made-made)
	}
	tt.Advance(4 * time.Second)
	r, _ := tt.Find(accents[4].note)
	c := tt.Image().RGBAAt(int(r.X+r.W/2), int(r.Y+1))
	if len(a.panes.leaving) != 0 || c.R < 200 {
		t.Errorf("at rest: %d waves on their way, the ring of the color chosen is %v", len(a.panes.leaving), c)
	}
}
