package main

// How the window changes its look: the theme, a style, a color. The new look spreads in a circle from
// what was clicked, and clicks that come faster than it crosses the window send one circle after
// another, each to its end.
//
// Nothing is made for a click. While the pointer is on what changes the look, the window holds its view
// a few times over, one pane on another; every color of pal is a color of the theme around it, so that
// a pane in another look is the same pane in another theme. A click dresses a free one, puts it under
// the others and opens a hole in the one that showed. At rest there is one pane.

import (
	"math"
	"sync"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"
)

const (
	panesReady = 3 // made while the pointer is near, before a click
	panesMost  = 6 // over one another; with more under way the outermost circle hurries out
	paneStays  = 1500 * time.Millisecond

	lookSpread = 760 * time.Millisecond // how long a look takes to cross the window
	lookHurry  = 90 * time.Millisecond
)

// outfit is a look in one of its two modes: all that a pane is dressed in.
type outfit struct {
	mode string // "dark" or "light"
	look appearance
}

func (o outfit) palette() Palette { return o.look.palette(o.mode) }
func (o outfit) light() bool      { return o.mode == "light" }

// paneShader draws a pane but for a circle, whose edge is sharp and smooth. Shown is for less motion,
// under which a pane fades.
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

type pane struct {
	made  *ui.Signal[bool]
	wears *ui.Signal[*outfit]
	theme *ui.Signal[*ui.Theme]
	serif *ui.Signal[bool]
	page  *ui.ScrollState
	nav   *ui.ScrollState

	el          ui.Element
	values      *shader.Values
	open, shown *ui.Animated // of the hole, and of the pane as it leaves under less motion
	far         float32
	away        *ui.Signal[bool]
}

// newPane is one in an outfit, made or not yet.
func newPane(o outfit, page, nav *ui.ScrollState) *pane {
	p := &pane{made: ui.NewSignal(false), wears: ui.NewSignal(&o), theme: ui.NewSignal(o.look.worn(o.mode)), serif: ui.NewSignal(o.look.serif()), page: page, nav: nav, away: ui.NewSignal(false)}
	paneOf[p.theme.Peek()] = p
	return p
}

func (p *pane) dress(o outfit) {
	delete(paneOf, p.theme.Peek())
	p.wears.Set(&o)
	p.theme.Set(o.look.worn(o.mode))
	p.serif.Set(o.look.serif())
	paneOf[p.theme.Peek()] = p
}

// there is 0 for a pane that is made and does not show, which is not drawn then.
func (p *pane) there() float32 {
	if p.away.Get() {
		return 0
	}
	return 1
}

// outfit is what the pane is dressed in, which what shows it follows.
func (p *pane) outfit() outfit { return *p.wears.Get() }

// paneOf finds a pane by its theme, which is its own: what is in it is made at any time.
var paneOf = map[*ui.Theme]*pane{}

var noPane = &pane{wears: ui.NewSignal(&outfit{"dark", appearance{Style: defaultStyle}}), serif: ui.NewSignal(false), page: ui.NewScrollState(), nav: ui.NewScrollState()}

// here is the pane whose content is being made.
func here() *pane {
	if p := paneOf[ui.Untrack(func() *ui.Theme { return ui.Current().Theme() })]; p != nil {
		return p
	}
	return noPane
}

type panes struct {
	a       *App
	c       *ui.Context
	all     [panesMost]*pane
	over    *pane           // the dialogs
	now     *ui.Signal[int] // the one that shows, under those that leave, and takes the input
	leaving []int           // the outermost first
	depth   int             // of the next one, under all before it
	touched int             // counts what puts off dropping the others
}

// newPanes makes the view, in one pane.
func (a *App) newPanes(c *ui.Context) *panes {
	w := &panes{a: a, c: c, now: ui.NewSignal(0), depth: 30000}
	first := outfit{a.themeName, a.dressed}
	paneHole() // compiled on the side by the time it is needed
	for i := range w.all {
		p := newPane(first, ui.NewScrollState(), ui.NewScrollState())
		if i == 0 {
			p.page, p.nav = a.pageScroll, a.navScroll
			p.made = ui.NewSignal(true)
		}
		p.values = paneHole().NewValues()
		p.open = ui.NewAnimated(-1, ui.Animation{Duration: lookSpread, Ease: ui.CubicBezier(0.35, 0.15, 0.55, 1)})
		p.shown = ui.NewAnimated(1, fadeTheme)
		w.all[i] = p
	}
	for i, p := range w.all {
		ui.Watch(p.open.Get, func(float32, float32) { w.moved(i) })
		ui.Watch(p.shown.Get, func(float32, float32) { w.moved(i) })
		ui.Show(p.made.Get, func() { w.make(i) })
	}
	// What opens over the window has the look of the pane that shows.
	w.over = newPane(first, nil, nil)
	ui.Themed(w.over.theme).Style(s.Position(s.Absolute), s.Background(s.Transparent)).Children(a.dialogs)
	ui.OnCleanup(func() {
		a.panes = nil
		for _, p := range append(w.all[:], w.over) {
			delete(paneOf, p.theme.Peek())
		}
	})
	return w
}

// make makes pane i. What it holds follows the console's state as any view does, and reads its look
// off the pane it is in (here).
func (w *panes) make(i int) {
	a, p := w.a, w.all[i]
	was := still
	still = len(w.leaving) > 0 || w.made() > 1 // only what the window opens with arrives
	defer func() { still = was }()
	p.el = ui.Themed(p.theme).Style(s.Position(s.Absolute), s.Top(0), s.Left(0), s.Size(s.Fill), s.Background(pal.Bg), s.ZIndex(w.depth),
		ui.LiveOpacity(p.there)).
		IgnoreInput(func() bool { return w.now.Get() != i }).Children(func() {
		ui.Show(a.follow(a.signingIn), a.signInPage, a.console)
	})
}

// ready has n panes made: the pointer is on what changes the look.
func (w *panes) ready(n int) {
	w.touched++
	if made := w.made(); made < n {
		w.add()
		if touched := w.touched; made+1 < n { // the rest between frames
			w.c.After(30*time.Millisecond, func() {
				if touched == w.touched {
					w.ready(n)
				}
			})
			return
		}
	}
	w.rest()
}

func (w *panes) made() (n int) {
	for _, p := range w.all {
		if p.made.Peek() {
			n++
		}
	}
	return n
}

func (w *panes) add() {
	if w.made() == 1 {
		w.picture(w.now.Peek())
	}
	for i, p := range w.all {
		if !p.made.Peek() {
			p.away.Set(true)
			p.made.Set(true)
			ui.Flush()
			w.picture(i)
			return
		}
	}
}

// picture has a pane drawn as one picture.
func (w *panes) picture(i int) {
	p, hole := w.all[i], paneHole()
	p.values.Float(hole.open, -1)
	p.values.Float(hole.shown, 1)
	p.el.Effect(hole.Effect(shader.Options{Values: p.values}))
}

// free is a pane that neither shows nor leaves, or -1.
func (w *panes) free() int {
next:
	for i, p := range w.all {
		if !p.made.Peek() || i == w.now.Peek() {
			continue
		}
		for _, l := range w.leaving {
			if l == i {
				continue next
			}
		}
		return i
	}
	return -1
}

// turn changes the look, from a point on.
func (w *panes) turn(o outfit, at ui.Point) {
	w.touched++
	i := w.free()
	if i < 0 && w.made() < panesMost {
		w.add()
		i = w.free()
	}
	if i < 0 {
		w.left(w.leaving[0])
		i = w.free()
	}
	was, p, hole := w.now.Peek(), w.all[i], paneHole()
	old := w.all[was]

	p.dress(o)
	w.over.dress(o)
	p.page.ScrollTo(0, old.page.Y())
	p.nav.ScrollTo(0, old.nav.Y())
	p.open.Jump(-1)
	p.shown.Jump(1)
	p.away.Set(false)
	p.values.Float(hole.open, -1)
	p.values.Float(hole.shown, 1)
	if w.depth--; w.depth < -30000 {
		w.depth = 30000
	}
	p.el.Style(s.ZIndex(w.depth))
	w.now.Set(i)

	size := w.c.Size().Peek()
	if at == (ui.Point{}) { // an agent's
		at = ui.Point{X: size.Width / 2, Y: size.Height / 2}
	}
	old.values.Vec2(hole.at, at.X, at.Y)
	old.far = float32(math.Hypot(float64(max(at.X, size.Width-at.X)), float64(max(at.Y, size.Height-at.Y))))
	w.leaving = append(w.leaving, was)
	if len(w.leaving) == panesMost-1 {
		out := w.all[w.leaving[0]]
		out.open.Animate(out.far, ui.Animation{Duration: lookHurry, Ease: ui.EaseOut})
	}
	if old.open.Set(old.far); old.open.Peek() >= old.far { // under less motion it does not move
		old.open.Jump(-1)
		old.shown.Set(0)
	}
}

// moved draws a pane that leaves as it is by now.
func (w *panes) moved(i int) {
	for _, l := range w.leaving {
		if l != i {
			continue
		}
		p, hole := w.all[i], paneHole()
		open, shown := p.open.Peek(), p.shown.Peek()
		if open >= p.far || shown <= 0 {
			w.left(i)
			return
		}
		p.values.Float(hole.open, open)
		p.values.Float(hole.shown, shown)
		p.el.Repaint()
		return
	}
}

// left has pane i free again.
func (w *panes) left(i int) {
	for n, l := range w.leaving {
		if l == i {
			w.leaving = append(w.leaving[:n], w.leaving[n+1:]...)
			break
		}
	}
	p := w.all[i]
	p.away.Set(true)
	p.el.Repaint()
	if len(w.leaving) == 0 {
		w.rest()
	}
}

// rest drops the panes that do not show, once nobody has wanted them for a while.
func (w *panes) rest() {
	touched := w.touched
	w.c.After(paneStays, func() {
		if touched != w.touched || len(w.leaving) > 0 {
			return
		}
		now := w.now.Peek()
		for i, p := range w.all {
			if i != now && p.made.Peek() {
				p.made.Set(false)
			}
		}
		w.all[now].el.Effect(nil)
		w.a.pageScroll, w.a.navScroll = w.all[now].page, w.all[now].nav
		o := w.all[now].wears.Peek()
		w.c.SetTheme(o.look.theme(o.mode)) // the toasts', and what the system draws
	})
}

// changesLook has the panes ready for a click on el. Nothing on el may ease or spring: a pane under way
// is a picture, and what moves in it has all of it drawn again for every frame. The circle that sets
// out from it is answer enough.
func (a *App) changesLook(el ui.Element) ui.Element {
	return el.OnHover(func(in bool) {
		if in && a.panes != nil {
			a.panes.ready(panesReady)
		}
	})
}

// from is where the next look spreads from: the middle of what was clicked for it.
func (a *App) from(el ui.Element) {
	r := el.Bounds()
	a.spread = ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2}
}

// wear has the window show the look chosen.
func (a *App) wear() {
	at := a.spread
	a.spread = ui.Point{}
	if a.panes != nil {
		a.panes.turn(outfit{a.themeName, a.dressed}, at)
	}
}
