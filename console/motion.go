package main

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Motion follows what Apple's HIG, Material 3 and motion.dev agree on:
//   - What moves rides a spring. A spring keeps its velocity when its target changes on
//     the way, so a second click mid-flight turns smoothly instead of restarting.
//   - What only changes color or opacity eases on a short curve, and still eases (rather
//     than jumps) when the desktop asks for less motion; positions, sizes and scales then
//     go to their place at once (MyGo does that for us).
//   - Nothing loops at rest. Pulses and shimmers run only while a job is going (wake,
//     release, model load, inference), and draw from Draw, which repaints without
//     running a binding; an idle window asks for no frames at all (TestIdleWindowIsStill).
//
// An element has one Transition, with one Animation. Where its colors ease on a curve while
// it moves on a spring, the pose is an animated value of its own (arrive, press, hoverLift).
var (
	// Material 3's standard curve.
	easeStandard = ui.CubicBezier(0.2, 0, 0, 1)

	springGentle = ui.Animation{Spring: ui.SpringOptions{Duration: 520 * time.Millisecond}}               // bars and gauges
	springLift   = ui.Animation{Spring: ui.SpringOptions{Duration: 280 * time.Millisecond, Bounce: 0.2}}  // hover and press
	springEnter  = ui.Animation{Spring: ui.SpringOptions{Duration: 620 * time.Millisecond, Bounce: 0.1}}  // cards arriving
	springSize   = ui.Animation{Spring: ui.SpringOptions{Duration: 380 * time.Millisecond, Bounce: 0.08}} // widths that follow text
	springText   = ui.Animation{Spring: ui.SpringOptions{Duration: 350 * time.Millisecond}}               // digits and letters
	// Apple SwiftUI .smooth curves: critically damped (Bounce: 0) so pinned/reordered items
	// lift immediately, glide over siblings, and touch down cleanly with zero bounce.
	springApple   = ui.Animation{Spring: ui.SpringOptions{Duration: 440 * time.Millisecond, Bounce: 0}}
	springFlyLift = ui.Animation{Spring: ui.SpringOptions{Duration: 180 * time.Millisecond, Bounce: 0}}
	springFlyLand = ui.Animation{Spring: ui.SpringOptions{Duration: 280 * time.Millisecond, Bounce: 0}}

	fadeColor = ui.Animation{Duration: 220 * time.Millisecond, Ease: easeStandard, Oklab: true, NonMotion: true}
	fadeTheme = ui.Animation{Duration: 360 * time.Millisecond, Ease: easeStandard, Oklab: true, NonMotion: true}

	// themeMotion is for what changes color only with the theme: a switch crossfades every
	// color rather than flashing. colorMotion is for what also answers the pointer or the
	// state, and takes the theme's longer curve while the theme is switching, so that the
	// whole window goes together.
	themeMotion = ui.Animate(&ui.Transition{Colors: true, Animation: fadeTheme})
	colorMotion = s.Of(
		ui.Animate(&ui.Transition{Colors: true, Shadow: true, Animation: fadeColor}),
		s.When(switchingTheme, themeMotion),
	)
	switchingTheme = ui.NewSignal(false)

	// The view in the colors it had fades out over the one made anew in others.
	lookMotion = s.Of(
		ui.Animate(&ui.Transition{Colors: true, Animation: fadeTheme, ExitDuration: 240 * time.Millisecond, ExitEase: easeStandard}),
		s.Exit(s.Opacity(0)),
	)

	// The page going away lifts and fades quickly while the next one's cards rise in.
	pageMotion = s.Of(
		ui.Animate(&ui.Transition{
			Colors:       true,
			Animation:    springEnter,
			ExitDuration: 110 * time.Millisecond,
			ExitEase:     ui.EaseOut, // out of the way at once: the next page is already rising
		}),
		s.Exit(s.Opacity(0), s.Y(-10), s.Blur(3)),
	)
	popIn = s.Of(
		ui.Animate(&ui.Transition{Animation: ui.Bouncy}),
		s.Enter(s.Opacity(0), s.Scale(0.2)),
		s.Exit(s.Opacity(0), s.Scale(0.2)),
	)
	// Rows that come and go grow in and fold away (Collapse), and those below glide to their
	// new place. Their own Size is left out: with MyGo 1.0.0-beta.14 a Size transition
	// inside a wrapping row, whose children are measured at several widths in one frame,
	// is sent to a new target by each measure and never comes to rest.
	rowMotion = s.Of(
		ui.Animate(&ui.Transition{Animation: springEnter, Position: true, Colors: true}),
		s.Enter(s.Opacity(0), s.Collapse(true), s.Y(-6)),
		s.Exit(s.Opacity(0), s.Collapse(true), s.Y(-6)),
	)
	// The rows of the model card. A job in flight adds rows (its stages, its latest line)
	// and takes them away, and every row below glides to its new place. On the page's
	// spring that glide takes 1.2 s to come to rest; on this shorter one the window is
	// still within the second.
	liveMotion = s.Of(
		ui.Animate(&ui.Transition{
			Animation: springSize, Position: true, Colors: true,
			ExitDuration: 160 * time.Millisecond,
			ExitEase:     ui.EaseOut,
		}),
		s.Enter(s.Opacity(0), s.Collapse(true), s.Y(-6)),
		s.Exit(s.Opacity(0), s.Collapse(true)),
	)
	// Collapsible panels open on the same spring as their disclosure arrow and close on the
	// standard curve so the cards below glide rather than snap.
	foldMotion = s.Of(
		ui.Animate(&ui.Transition{
			Animation:    springSize,
			Colors:       true,
			ExitDuration: 220 * time.Millisecond,
			ExitEase:     easeStandard,
		}),
		s.Enter(s.Opacity(0), s.Collapse(true), s.Y(-6)),
		s.Exit(s.Opacity(0), s.Collapse(true)),
	)
	// Rail model cards and in-group versions glide along Apple's critically-damped spring
	// (Bounce: 0) while flyLift gives immediate Z-axis scale elevation and soft touchdown.
	reorderMotion = s.Of(
		ui.Animate(&ui.Transition{
			Animation: springApple,
			Position:  true,
			Colors:    true,
			Shadow:    true,
			Opacity:   true,
		}),
		s.When(switchingTheme, themeMotion),
	)
	flyCardShadow = s.Shadow(
		s.BoxShadow{Y: 14, Blur: 30, Spread: -6, Color: s.LightDark(s.RGBA(0, 0, 0, 0.18), s.RGBA(0, 0, 0, 0.58))},
		s.BoxShadow{Y: 3, Blur: 10, Spread: -2, Color: s.LightDark(s.RGBA(0, 0, 0, 0.08), s.RGBA(0, 0, 0, 0.32))},
	)
	flyRowShadow = s.Shadow(
		s.BoxShadow{Y: 10, Blur: 22, Spread: -4, Color: s.LightDark(s.RGBA(0, 0, 0, 0.16), s.RGBA(0, 0, 0, 0.54))},
		s.BoxShadow{Y: 2, Blur: 6, Spread: -1, Color: s.LightDark(s.RGBA(0, 0, 0, 0.08), s.RGBA(0, 0, 0, 0.28))},
	)
	numeric   = ui.ContentTransition{Numeric: true, Animation: springText} // rolls up as a number grows, down as it shrinks
	morph     = ui.ContentTransition{Morph: true, Animation: springText}
	crossfade = ui.ContentTransition{Animation: springText}
)

// stagger is the delay between siblings arriving one after another.
const stagger = 55 * time.Millisecond

var still bool // the view is made again in place, and nothing in it arrives

// arrive brings el in once, as it is made: lowered and a touch smaller, it rises into place
// on a spring after delay. It does not fade in. On the GPU (seen with MyGo 0.8.3, Direct3D
// 11) an area whose opacity animates flickers: recorded off a 120 Hz screen, 10 to 24
// frames of a window's first second showed a whole card a step brighter or darker than the
// frames on both sides of it, plain to see on the dark theme; with the fade left out, none.
// The software renderer the tests draw with does not do it, so only a recording of the real
// window can tell. With lift it then rises a little under the pointer. Both are poses,
// which only repaint: a staggered page coming in runs no binding and lays nothing out.
func arrive(el ui.Element, delay time.Duration, lift bool) ui.Element {
	in := springEnter
	in.Delay = delay
	from, small := float32(18), float32(0.985)
	if still {
		from, small = 0, 1
	}
	y, scale := ui.NewAnimated(from, in), ui.NewAnimated(small, in)
	y.Set(0)
	scale.Set(1)
	if lift {
		liftOnHover(el, y)
	}
	return el.Style(ui.LivePose(ui.AnimatedPose{Y: y, Scale: scale}))
}

// liftOnHover raises el, whose place y holds, 2 DIPs while the pointer is on it.
func liftOnHover(el ui.Element, y *ui.Animated) {
	el.OnHover(func(in bool) {
		if in {
			y.Animate(-2, springLift)
		} else {
			y.Animate(0, springLift)
		}
	})
}

var liftShadow = s.Of(colorMotion, s.Hover(s.Shadow(s.BoxShadow{Y: 6, Blur: 18, Spread: -6,
	Color: s.LightDark(s.RGBA(0, 0, 0, 0.14), s.RGBA(0, 0, 0, 0.45))})))

// flyLift scales an elevated rail card or version row upward right away on click and
// settles it softly onto its destination slot, independent of its Position FLIP glide.
func flyLift(el ui.Element, lifted func() bool) ui.Element {
	scale := ui.NewAnimated(1, springFlyLift)
	ui.Watch(lifted, func(on, _ bool) {
		if on {
			scale.Animate(1.028, springFlyLift)
		} else {
			scale.Animate(1, springFlyLand)
		}
	})
	return el.Style(ui.LivePose(ui.AnimatedPose{Scale: scale}))
}

// hoverLift raises a tile under the pointer and lets a soft shadow grow beneath it.
func hoverLift(el ui.Element) ui.Element {
	y := ui.NewAnimated(0, springLift)
	liftOnHover(el, y)
	return el.Style(liftShadow, ui.LivePose(ui.AnimatedPose{Y: y}))
}

// press sinks shown to scale while pressed is held down, on a spring that bounces back on
// release: a button itself, or the row around the half that is pressed. usable, if given,
// says whether it answers at all.
func press(pressed, shown ui.Element, scale float32, usable func() bool) {
	k := ui.NewAnimated(1, springLift)
	pressed.OnPress(func(down bool) {
		if down && (usable == nil || usable()) {
			k.Set(scale)
		} else {
			k.Set(1)
		}
	})
	shown.Style(ui.LivePose(ui.AnimatedPose{Scale: k}))
}

// tone is a color that el's Draw paints with. A style's colors ease by the element's
// Transition; what Draw paints has to ease by itself, from state to state and from theme to
// theme alike. The function returned is for Draw, which el runs again as the color moves.
func tone(el ui.Element, col func() s.Color) func() s.Color {
	c := ui.AnimateColorTo(col, fadeColor)
	return lit(el, c.Get, c.Peek)
}

// steady is the tone of a color that only the theme changes.
func steady(el ui.Element, col s.Color) func() s.Color { return lit(el, is(col), is(col)) }

// lit eases a color, followed by get and read by peek, from its one side to its other as the
// theme switches.
func lit(el ui.Element, get, peek func() s.Color) func() s.Color {
	light := ui.AnimateTo(func() float32 {
		if ui.Current().Theme().Dark {
			return 0
		}
		return 1
	}, fadeTheme)
	ui.Effect(func() {
		get()
		light.Get()
		el.Repaint()
	})
	return func() s.Color { return between(peek(), light.Peek()) }
}

// between is a color of pal t of the way from its dark side (0) to its light one (1), mixed
// in Oklab so the ivory and slate ramps pass through clean mid-tones rather than a muddy
// gray. A color with no sides stays as it is.
func between(c s.Color, t float32) s.Color {
	l, d, ok := c.Pair()
	if !ok {
		return c
	}
	k := float32(c.A) / 255
	switch {
	case t <= 0:
		return d.Alpha(k)
	case t >= 1:
		return l.Alpha(k)
	}
	return d.MixOklab(l, t).Alpha(k)
}

// is a value that never changes, where one that may is asked for.
func is[T any](v T) func() T { return func() T { return v } }

// redrawOn has el's Draw run again as what fn derives from the state changes.
func (a *App) redrawOn[T comparable](el ui.Element, fn func() T) {
	ui.Watch(a.follow(fn), func(T, T) { el.Repaint() })
}

// statusDot is a status light whose color eases between states. While pulse says so it
// sends out a ring every 1.6 s, drawn from Draw at 30 fps (repaint only), for as long as a
// job runs; without it, it is still and costs nothing.
func (a *App) statusDot(col func() s.Color, size float32, pulse func() bool) ui.Element {
	d := ui.Box().Style(s.Size(size))
	now := tone(d, a.follow(col))
	if pulse != nil {
		a.redrawOn(d, pulse)
	}
	return d.Draw(func(pt *ui.Painter, r ui.Rect) {
		c := now()
		cx, cy, rad := r.X+r.W/2, r.Y+r.H/2, r.W/2
		if pulse != nil && pulse() && !pt.ReduceMotion() {
			pt.AnimationFrameRate(30)
			for _, phase := range []int64{0, 800} {
				t := float32((pt.Now().UnixMilli()+phase)%1600) / 1600
				e := ui.EaseOut(t)
				rr := rad + e*rad*1.6
				pt.Fill(ui.Rect{X: cx - rr, Y: cy - rr, W: 2 * rr, H: 2 * rr}, c.Alpha(0.38*(1-e)), rr)
			}
		} else {
			halo := rad + 2
			pt.Fill(ui.Rect{X: cx - halo, Y: cy - halo, W: 2 * halo, H: 2 * halo}, c.Alpha(0.22), halo)
		}
		pt.Fill(r, c, rad)
	})
}

// dot is a status light that never pulses.
func (a *App) dot(col func() s.Color, size float32) ui.Element { return a.statusDot(col, size, nil) }

// gauge is a progress bar whose fill springs to each new value and whose color eases;
// a negative value shows a shimmer sweeping along it (work of unknown length).
func (a *App) gauge(value func() float64, col func() s.Color, label string) ui.Element {
	track := ui.Box().Style(s.Height(6), s.Width(s.Fill)).Role(ui.RoleProgress).Label(label)
	v := ui.AnimateTo(a.follow(func() float32 { return float32(clamp01(value())) }), springGentle)
	ui.Effect(func() {
		v.Get()
		track.Repaint()
	})
	a.redrawOn(track, func() bool { return value() < 0 })
	fill, bg := tone(track, a.follow(col)), steady(track, pal.Hover)
	return track.Draw(func(pt *ui.Painter, r ui.Rect) {
		rad := r.H / 2
		pt.Fill(r, bg(), rad)
		if value() < 0 {
			sweep(pt, r, fill(), rad)
			return
		}
		if k := v.Peek(); k > 0.002 {
			pt.Fill(ui.Rect{X: r.X, Y: r.Y, W: max(r.H, r.W*k), H: r.H}, fill(), rad)
		}
	})
}

// sweep paints a band of color travelling along r, the way a skeleton or an
// indeterminate bar shows work going on.
func sweep(pt *ui.Painter, r ui.Rect, col s.Color, rad float32) {
	if pt.ReduceMotion() {
		pt.Fill(r, col.Alpha(0.5), rad)
		return
	}
	pt.AnimationFrame()
	t := easeStandard(float32(pt.Now().UnixMilli()%1400) / 1400)
	w := r.W * 0.35
	x := r.X - w + (r.W+w)*t
	pt.Clip(r, rad, func() {
		pt.FillGradient(ui.Rect{X: x, Y: r.Y, W: w, H: r.H}, ui.LinearGradient{
			Angle: 90, Stops: []ui.GradientStop{{Color: col.Alpha(0), At: 0}, {Color: col, At: 0.5}, {Color: col.Alpha(0), At: 1}},
		}, 0)
	})
}

// band is a thin strip along which a band of light travels while its element shows.
func band(radius float32, attrs ...s.Attr) ui.Element {
	el := ui.Box().Style(attrs...)
	col := steady(el, pal.Warning)
	return el.Draw(func(pt *ui.Painter, r ui.Rect) { sweep(pt, r, col(), radius) })
}
