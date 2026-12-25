package main

// The dark and the light side of a look. While the theme is about to change, or changing, the window
// holds the view twice, one side over the other: a click then makes nothing. It adds a wave, a circle
// that grows from what was clicked, to those a shader draws in one go. At rest there is one view.

import (
	"math"
	"sync"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"
)

const (
	maxWaves  = 16                      // more than anybody clicks while one crosses the window
	sideStays = 1500 * time.Millisecond // how long the other side is kept for another click
)

// sideShader draws the dark side, over the light one, where it shows: Base says whether it did before
// any of the waves, and each wave, the oldest first, turns over what it has reached. Their edges are
// sharp and smooth. Fade is a wave under less motion, which is everywhere at once.
type sideShader struct {
	*shader.Shader
	x, y, open, fade, count, base shader.Uniform
}

var sideWaves = sync.OnceValue(func() sideShader {
	p := shader.MustCompile(`package main

var X [16]float
var Y [16]float
var Open [16]float
var Fade [16]float
var Count float
var Base float

func LayerEffect(pos vec2) vec4 {
	dark := Base
	next := 1 - Base
	for i := 0; i < 16; i++ {
		if float(i) >= Count {
			break
		}
		reached := max(clamp(Open[i]-distance(pos, vec2(X[i], Y[i]))+0.5, 0, 1), Fade[i])
		dark = mix(dark, next, reached)
		next = 1 - next
	}
	return layerAt(pos) * dark
}
`)
	return sideShader{p, p.Uniform("X"), p.Uniform("Y"), p.Uniform("Open"), p.Uniform("Fade"), p.Uniform("Count"), p.Uniform("Base")}
})

const (
	darkSide = iota
	lightSide
)

func sideOf(theme string) int {
	if theme == "light" {
		return lightSide
	}
	return darkSide
}

var sideName = [2]string{"dark", "light"}

type sides struct {
	a       *App
	c       *ui.Context
	now     *ui.Signal[int]     // the side that is chosen, and takes the input
	up      [2]*ui.Signal[bool] // which are made
	theme   [2]*ui.Signal[*ui.Theme]
	el      [2]ui.Element
	values  *shader.Values
	base    int     // the side that showed before the waves under way
	pool    []*wave // at rest
	waves   []*wave // under way, the oldest first
	touched int     // counts what puts off dropping the other side
}

type wave struct {
	open, fade *ui.Animated
	at         ui.Point
	far        float32
}

func (w *wave) done() bool { return w.open.Peek() >= w.far || w.fade.Peek() >= 1 }

// newSides makes the view of the look worn, in the theme chosen.
func (a *App) newSides(c *ui.Context) *sides {
	v := &sides{a: a, c: c, now: ui.NewSignal(sideOf(a.themeName)), values: sideWaves().NewValues()}
	v.base = v.now.Peek()
	for i := range v.up {
		v.up[i] = ui.NewSignal(i == v.base)
		v.theme[i] = ui.NewSignal(a.dressed.worn(sideName[i]))
	}
	for range maxWaves {
		w := &wave{open: ui.NewAnimated(0, ui.Animation{Duration: lookSpread, Ease: ui.CubicBezier(0.35, 0.15, 0.55, 1)}), fade: ui.NewAnimated(0, fadeTheme)}
		ui.Watch(w.open.Get, func(float32, float32) { v.draw() })
		ui.Watch(w.fade.Get, func(float32, float32) { v.draw() })
		v.pool = append(v.pool, w)
	}
	for i := range v.up {
		ui.Show(v.up[i].Get, func() { v.make(i) })
	}
	return v
}

// make makes a side. What it holds follows the console's state like any view; a.side tells it which
// one it is, and its colors are those of its theme.
func (v *sides) make(i int) {
	a := v.a
	was, moving := a.side, still
	a.side, still = i, still || i != v.base
	defer func() { a.side, still = was, moving }()
	v.el[i] = ui.Themed(v.theme[i]).Style(s.Position(s.Absolute), s.Top(0), s.Left(0), s.Size(s.Fill), s.Background(pal.Bg), s.ZIndex(1-i)).
		IgnoreInput(func() bool { return v.now.Get() != i }).Children(func() {
		ui.Show(a.follow(a.signingIn), a.signInPage, a.console)
	})
}

// prepare makes the other side: the pointer is on what changes the theme.
func (v *sides) prepare() {
	v.touched++
	other := 1 - v.now.Peek()
	if v.up[other].Peek() {
		return
	}
	v.a.pageScroll[other].ScrollTo(0, v.a.pageScroll[1-other].Y())
	v.a.navScroll[other].ScrollTo(0, v.a.navScroll[1-other].Y())
	v.up[other].Set(true)
	ui.Flush()
	v.el[darkSide].Effect(sideWaves().Effect(shader.Options{Values: v.values}))
	v.draw()
}

// turn sends a wave of the side chosen from a point on.
func (v *sides) turn(at ui.Point) {
	to := sideOf(v.a.themeName)
	if to == v.now.Peek() {
		return
	}
	v.prepare()
	v.a.pageScroll[to].ScrollTo(0, v.a.pageScroll[1-to].Y())
	v.a.navScroll[to].ScrollTo(0, v.a.navScroll[1-to].Y())
	v.now.Set(to)
	size := v.c.Size().Peek()
	if at == (ui.Point{}) { // an agent's
		at = ui.Point{X: size.Width / 2, Y: size.Height / 2}
	}
	if len(v.pool) == 0 {
		v.settle(1)
	}
	w := v.pool[len(v.pool)-1]
	v.pool = v.pool[:len(v.pool)-1]
	w.at = at
	w.far = 1 + float32(math.Hypot(float64(max(at.X, size.Width-at.X)), float64(max(at.Y, size.Height-at.Y))))
	w.fade.Jump(0)
	w.open.Jump(0)
	v.waves = append(v.waves, w)
	if w.open.Set(w.far); w.open.Peek() >= w.far { // under less motion it does not move
		w.open.Jump(0)
		w.fade.Set(1)
	}
	v.draw()
}

// settle takes the n oldest waves for done.
func (v *sides) settle(n int) {
	for _, w := range v.waves[:n] {
		v.base = 1 - v.base
		v.pool = append(v.pool, w)
	}
	v.waves = append(v.waves[:0], v.waves[n:]...)
}

// draw has the shader draw the waves as they are.
func (v *sides) draw() {
	if !v.up[0].Peek() || !v.up[1].Peek() {
		return
	}
	n := 0
	for n < len(v.waves) && v.waves[n].done() {
		n++
	}
	v.settle(n)
	var x, y, open, fade [maxWaves]float32
	for i, w := range v.waves {
		x[i], y[i], open[i], fade[i] = w.at.X, w.at.Y, w.open.Peek(), w.fade.Peek()
	}
	p := sideWaves()
	v.values.Floats(p.x, x[:]...)
	v.values.Floats(p.y, y[:]...)
	v.values.Floats(p.open, open[:]...)
	v.values.Floats(p.fade, fade[:]...)
	v.values.Float(p.count, float32(len(v.waves)))
	v.values.Float(p.base, float32(1-v.base))
	v.el[darkSide].Repaint()
	if len(v.waves) == 0 {
		v.rest()
	}
}

// rest drops the other side once nobody has asked for it for a while.
func (v *sides) rest() {
	v.touched++
	touched := v.touched
	v.c.After(sideStays, func() {
		if touched != v.touched || len(v.waves) > 0 {
			return
		}
		now := v.now.Peek()
		v.c.SetTheme(v.a.dressed.theme(sideName[now])) // the toasts', and what the system draws
		v.up[1-now].Set(false)
		if now == darkSide {
			v.el[darkSide].Effect(nil)
		}
	})
}

// dressed has the views follow other fonts.
func (v *sides) dressed() {
	for i := range v.theme {
		v.theme[i].Set(v.a.dressed.worn(sideName[i]))
	}
}
