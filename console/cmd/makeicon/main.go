// Command makeicon draws the console's app icon with MyGo's own painter and writes
// resources/icon.png (1024×1024), which `mygo build` turns into the exe's icon resource:
// two interlocking loops in the colors of the window, a blue "C" and a light "O" on black,
// and in the warm style's, clay and slate on ivory.
//
//	go run ./cmd/makeicon            # writes resources/icon.png
//	go run ./cmd/makeicon -preview d # also writes d/icon-{16,24,32,48,256}.png
package main

import (
	"flag"
	"image"
	"image/png"
	"log"
	"math"
	"os"
	"path/filepath"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// inks are the colors of the icon, one set for each style of the window.
type inks struct {
	tile, edge, c, o s.Color
	width, gap       float32 // of a loop, and of the tile beside the one that passes over
}

var (
	black = inks{s.Hex("#000000"), s.Hex("#2E2E2E"), s.Hex("#4C7DFF"), s.Hex("#EDEDED"), 98, 22}
	warm  = inks{s.Hex("#F0EEE6"), s.Hex("#E3DACC"), s.Hex("#D97757"), s.Hex("#262624"), 106, 0}
)

// draw paints the icon into r, scaled from a 1024 design grid.
func (k inks) draw(p *ui.Painter, r ui.Rect) {
	at := func(v float32) float32 { return v * r.W / 1024 }
	inset := at(56)
	box := ui.Rect{X: r.X + inset, Y: r.Y + inset, W: r.W - 2*inset, H: r.H - 2*inset}
	radius := box.W * 0.235
	// Tile with a hairline edge so it holds on light and dark taskbars alike.
	p.Fill(box, k.tile, radius)
	p.Border(box, k.edge, at(10), radius)

	cy := r.Y + r.H/2
	ring, width, gap := at(186), at(k.width), at(k.gap)
	cxC := r.X + r.W/2 - at(124)
	cxO := r.X + r.W/2 + at(124)

	// The "O" first, then the "C" open toward it (over the O at the lower crossing),
	// then the O's upper crossing over the C again, so the loops read as linked.
	// Angles in degrees, 0 to the right, growing clockwise (y points down).
	p.StrokePath(arc(cxO, cy, ring, 0, 360).Cap(ui.RoundCap), width, k.o)
	if gap > 0 {
		p.StrokePath(arc(cxC, cy, ring, 50, 90).Cap(ui.RoundCap), width+2*gap, k.tile)
	}
	p.StrokePath(arc(cxC, cy, ring, 50, 310).Cap(ui.RoundCap), width, k.c)
	if gap > 0 {
		p.StrokePath(arc(cxO, cy, ring, 208, 250).Cap(ui.ButtCap), width+2*gap, k.tile)
	}
	p.StrokePath(arc(cxO, cy, ring, 206-gap/4, 252+gap/4).Cap(ui.ButtCap), width, k.o)
}

// arc is a polyline along a circle from a0 to a1 degrees.
func arc(cx, cy, r, a0, a1 float32) *ui.Path {
	const steps = 96
	path := new(ui.Path)
	for i := 0; i <= steps; i++ {
		a := float64(a0+(a1-a0)*float32(i)/steps) * math.Pi / 180
		x, y := cx+r*float32(math.Cos(a)), cy+r*float32(math.Sin(a))
		if i == 0 {
			path.MoveTo(x, y)
		} else {
			path.LineTo(x, y)
		}
	}
	if a1-a0 >= 360 {
		path.Close()
	}
	return path
}

func (k inks) render(size int) *image.RGBA {
	view := func() {
		c := ui.Current()
		t := *ui.LightTheme()
		t.Background = s.Transparent // the root paints the theme's background
		c.SetTheme(&t)
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Draw(k.draw)
	}
	return ui.Render(view, size, size, 1)
}

func renderSocial() *image.RGBA {
	view := func() {
		c := ui.Current()
		t := *ui.LightTheme()
		t.Background = s.Hex("#0B0B0B")
		c.SetTheme(&t)
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Draw(func(p *ui.Painter, r ui.Rect) {
			const side = 520
			black.draw(p, ui.Rect{X: r.X + (r.W-side)/2, Y: r.Y + (r.H-side)/2, W: side, H: side})
		})
	}
	return ui.Render(view, 1280, 640, 1)
}

func save(img image.Image, path string) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		log.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		log.Fatal(err)
	}
}

func main() {
	preview := flag.String("preview", "", "directory for small-size previews")
	social := flag.String("social", "", "output path for 1280x640 GitHub social preview PNG")
	flag.Parse()
	save(black.render(1024), filepath.Join("resources", "icon.png"))
	// The tray icon, embedded by main.go: 16 points, 32 pixels at 200% scaling.
	save(black.render(32), filepath.Join("resources", "tray.png"))
	// The window's, which Windows takes over the program's where it is given one.
	save(black.render(256), filepath.Join("resources", "icon-black.png"))
	// The same in the warm style, for the window and the tray while it is worn.
	save(warm.render(256), filepath.Join("resources", "icon-warm.png"))
	save(warm.render(32), filepath.Join("resources", "tray-warm.png"))
	if *social != "" {
		save(renderSocial(), *social)
	}
	if *preview != "" {
		for _, n := range []int{16, 24, 32, 48, 256} {
			save(black.render(n), filepath.Join(*preview, "icon-"+itoa(n)+".png"))
		}
	}
}

func itoa(n int) string {
	b := []byte{}
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}
