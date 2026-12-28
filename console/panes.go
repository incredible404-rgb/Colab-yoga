package main

// Only one view handles input, scrolls and follows the machine. Each click
// keeps one frame of its former colors on the GPU until the circle crosses it.

import (
	"math"
	"slices"
	"sync"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"
)

const (
	maxWaves   = 5
	lookSpread = 760 * time.Millisecond
	lookHurry  = 90 * time.Millisecond
)

type outfit struct {
	mode string
	look appearance
}

func (o outfit) palette() Palette { return o.look.palette(o.mode) }
func (o outfit) light() bool      { return o.mode == "light" }

type paneShader struct {
	*shader.Shader
	at, open, shown shader.Uniform
}

var paneHole = sync.OnceValue(func() paneShader {
	h := shader.MustCompile(`package main
var At vec2
var Open float
var Shown float
func LayerEffect(pos vec2) vec4 {
	return layerAt(pos) * clamp(distance(pos, At)-Open, 0, 1) * Shown
}
`)
	return paneShader{h, h.Uniform("At"), h.Uniform("Open"), h.Uniform("Shown")}
})

type wave struct {
	image       *ui.Bitmap
	at          ui.Point
	far         float32
	values      *shader.Values
	open, shown *ui.Animated
}

type panes struct {
	c           *ui.Context
	live, cover ui.Element
	visible     *ui.Signal[*outfit]
	theme       *ui.Signal[*ui.Theme]
	serif       *ui.Signal[bool]
	page, nav   *ui.ScrollState
	route       *ui.Signal[string]
	pool        [maxWaves]wave
	leaving     []*wave // oldest first
	capture     *wave
	target      outfit
	next        *ui.FrameLoop
	waiting     bool
}

// Headings and figures are also built in components that take no App.
// The context is stable for the lifetime of a window, unlike its theme.
var paneOf = map[*ui.Context]*panes{}
var noPane = &panes{visible: ui.NewSignal(&outfit{"dark", appearance{Style: defaultStyle}}), serif: ui.NewSignal(false),
	theme: ui.NewSignal(appearance{Style: defaultStyle}.worn("dark"))}

func here() *panes {
	if w := paneOf[ui.Current()]; w != nil {
		return w
	}
	return noPane
}

func (w *panes) outfit() outfit { return *w.visible.Get() }

func (a *App) newPanes(c *ui.Context) *panes {
	o := outfit{a.themeName, a.dressed}
	w := &panes{
		c: c, visible: ui.NewSignal(&o),
		theme: ui.NewSignal(o.look.worn(o.mode)), serif: ui.NewSignal(o.look.serif()),
		page: a.pageScroll, nav: a.navScroll, route: ui.NewSignal(a.page),
	}
	c.SetTheme(o.look.theme(o.mode))
	paneOf[c] = w
	for i := range w.pool {
		p := &w.pool[i]
		p.values = paneHole().NewValues()
		p.open = ui.NewAnimated(-1, ui.Animation{Duration: lookSpread, Ease: ui.CubicBezier(.35, .15, .55, 1)})
		p.shown = ui.NewAnimated(1, fadeTheme)
		ui.Watch(p.open.Get, func(float32, float32) { w.moved(p) })
		ui.Watch(p.shown.Get, func(float32, float32) { w.moved(p) })
	}
	w.next = ui.OnFrame(w.afterCapture)
	w.next.Stop()
	full := s.Of(s.Position(s.Absolute), s.Top(0), s.Left(0), s.Size(s.Fill))
	w.live = ui.Themed(w.theme).Style(full, s.Background(pal.Bg)).Children(func() {
		ui.Show(a.follow(a.signingIn), a.signInPage, a.console)
	})
	w.cover = ui.Box().Style(full).IgnoreInput(true).Draw(w.draw)
	ui.Themed(w.theme).Style(s.Position(s.Absolute), s.Background(s.Transparent)).Children(a.dialogs)
	w.toasts()
	ui.OnCleanup(func() {
		a.panes = nil
		delete(paneOf, c)
	})
	return w
}

// Toasts live outside the view. Give them the same local theme as dialogs.
// Resetting the window theme to recolor a toast replays every color transition.
func (w *panes) toasts() {
	ui.ToastViewportBase(func(v ui.Element) {
		v.Style(s.AlignSelf(s.Center), s.Margin(s.AutoMargin, 16, 16, 16), s.Gap(8))
	}, func(t ui.ToastParts) {
		ui.Themed(w.theme).Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(12),
			s.Padding(9, 16), s.Radius(radiusControl), s.MaxWidth(480), s.Background(pal.Ink), s.TextColor(pal.InkText)).Children(func() {
			ui.Text(t.Title).Style(s.Grow(1), s.Shrink(1), s.FontWeight(500))
			if t.Action != "" {
				t.ActionButton().Style(s.Padding(4, 10), s.Radius(radiusRow), s.Background(pal.InkText.Alpha(0.12)),
					s.Hover(s.Background(pal.InkText.Alpha(0.22))), s.Cursor(s.CursorPointer)).Children(func() {
					ui.Text(t.Action).Style(s.NoWrap(true), s.FontWeight(600))
				})
			}
		})
	})
}

func (w *panes) turn(o outfit, at ui.Point) {
	if w.capture != nil {
		if w.capture.image == nil {
			w.target = o // more than one input before the next paint
			return
		}
		w.finish()
	}
	if len(w.leaving) == maxWaves {
		w.left(w.leaving[0])
	}
	i := 0
	for w.pool[i].image != nil {
		i++
	}
	p := &w.pool[i]
	size := w.c.Size().Peek()
	if at == (ui.Point{}) {
		at = ui.Point{X: size.Width / 2, Y: size.Height / 2}
	}
	p.at = at
	p.far = float32(math.Hypot(float64(max(at.X, size.Width-at.X)), float64(max(at.Y, size.Height-at.Y))))
	w.leaving = append(w.leaving, p)
	w.target = o
	w.capture = p
	w.waiting = true
	w.live.Effect(w)
	w.next.Start()
}

func (w *panes) EffectMargin() ui.Point { return ui.Point{} }

// Effect gives us the texture of the live view alone. The waves already
// in flight are its siblings and so never get baked into a later picture.
func (w *panes) PaintEffect(pt *ui.Painter, box ui.Rect, img *ui.Bitmap, inset ui.Point) {
	if w.capture != nil {
		w.capture.image = img
	}
	pt.ImageRegion(img, ui.Rect{}, box)
}

// A frame loop runs before paint. Let the first frame supply the picture
// and detach the effect before changing anything that would overwrite it.
func (w *panes) afterCapture(ui.Frame) bool {
	if w.waiting {
		w.waiting = false
		return true
	}
	if w.capture != nil {
		w.finish()
	}
	return false
}

func (w *panes) finish() {
	p := w.capture
	w.capture = nil
	w.live.Effect(nil)
	o := w.target
	w.visible.Set(&o)
	w.serif.Set(o.look.serif())
	w.theme.Set(o.look.worn(o.mode))
	if p.image == nil {
		// MyGo draws elements larger than its texture limit directly.
		w.left(p)
		return
	}
	p.open.Jump(-1)
	p.shown.Jump(1)
	h := paneHole()
	p.values.Vec2(h.at, p.at.X, p.at.Y)
	p.values.Float(h.open, -1)
	p.values.Float(h.shown, 1)
	if len(w.leaving) == maxWaves {
		w.leaving[0].hurry()
	}
	p.open.Set(p.far)
	if p.open.Peek() >= p.far {
		p.open.Jump(-1)
		p.shown.Set(0)
	}
	w.cover.Repaint()
}

func (p *wave) hurry() {
	// Animate keeps its old timing for an unchanged destination.
	p.open.Stop()
	p.open.Animate(p.far, ui.Animation{Duration: lookHurry, Ease: ui.EaseOut})
}

// An old image must not hide a new page or the opening log drawer.
func (w *panes) reveal() {
	if w.capture != nil {
		w.finish()
	}
	for _, p := range w.leaving {
		p.hurry()
	}
}

func (w *panes) navigate(page string) {
	if w.route.Peek() == page {
		return
	}
	w.reveal()
	w.route.Set(page)
}

func (w *panes) draw(pt *ui.Painter, r ui.Rect) {
	h := paneHole()
	for j := len(w.leaving) - 1; j >= 0; j-- {
		p := w.leaving[j]
		if p.image == nil || p == w.capture {
			continue
		}
		h.Effect(shader.Options{Values: p.values}).PaintEffect(pt, r, p.image, ui.Point{})
	}
}

func (w *panes) moved(p *wave) {
	if p.image == nil || p == w.capture {
		return
	}
	if p.open.Peek() >= p.far || p.shown.Peek() <= 0 {
		w.left(p)
		return
	}
	h := paneHole()
	p.values.Float(h.open, p.open.Peek())
	p.values.Float(h.shown, p.shown.Peek())
	w.cover.Repaint()
}

func (w *panes) left(p *wave) {
	i := slices.Index(w.leaving, p)
	w.leaving = slices.Delete(w.leaving, i, i+1)
	p.image = nil
	w.cover.Repaint()
}

func (a *App) from(el ui.Element) {
	r := el.Bounds()
	a.spread = ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2}
}

func (a *App) wear() {
	at := a.spread
	a.spread = ui.Point{}
	if a.panes != nil {
		a.panes.turn(outfit{a.themeName, a.dressed}, at)
	}
}
