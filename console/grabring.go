package main

// The ring of a grab: one turn is one request. Colab holds a request it cannot fill for about
// half a minute, so the ring fills over that time, empties from its start as the refusal
// comes and the next request sets out, and closes with a tick when there is a machine.

import (
	"math"
	"strconv"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	grabTurn  = 30 * time.Second       // how long Colab usually holds a request
	grabEmpty = 450 * time.Millisecond // the ring of the last request running out
	grabWon   = 1300 * time.Millisecond
)

// grabProgress is how much of its turn a request has run: steadily to nine tenths over
// grabTurn, then ever slower, so that one held longer never shows a full ring.
func grabProgress(run time.Duration) float32 {
	t := float64(run) / float64(grabTurn)
	switch {
	case t <= 0:
		return 0
	case t <= 1:
		return float32(0.9 * t)
	}
	return float32(0.9 + 0.08*(1-math.Exp(-2*(t-1))))
}

// grabRow is what the model card shows of a grab in place of the stages of a wake. won says
// that the machine has just come; the stages take over after.
func (a *App) grabRow(won *ui.Signal[bool]) {
	ui.Row().Style(s.Gap(16), s.Align(s.Center), liveMotion).Children(func() {
		a.grabRing(won)
		ui.Column().Style(s.Gap(4), s.Grow(1), s.Shrink(1)).Children(func() {
			words(a.follow(func() string {
				if a.grab == nil {
					return "抢到了，开始部署。"
				}
				return a.grab.grabLine(a.now())
			}), 13, pal.Text2, s.Pretty(true)).ContentTransition(crossfade)
			words(a.follow(func() string {
				switch {
				case a.grab == nil:
					return "已开始计费。"
				case a.grab.stopping:
					return "正在确认是否分到机器。退回失败或仍在计费时会提醒你。"
				}
				return grabHint
			}), 12, pal.Text3, s.Pretty(true))
			// It may come while nobody looks: what happens to it then is settled now.
			ui.Show(a.follow(func() bool { return a.grab != nil && !a.grab.stopping }), func() {
				ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
					words(a.follow(func() string { return "抢到后：" + a.keepText() }), 12, pal.Text2, s.FontWeight(600), s.Pretty(true))
					a.button("改", button{look: is(ghost), do: func() { a.page = "connection" }}, s.Padding(2, 8), s.FontSize(12)).Label("改抢到后留多久")
				})
			})
		})
	})
}

func (a *App) grabRing(won *ui.Signal[bool]) {
	const d, width = 52, 3
	ring := ui.Box().Style(s.Size(d), s.NoShrink(true), s.Justify(s.Center), s.Align(s.Center))
	track := steady(ring, pal.Hover)
	col := tone(ring, a.follow(func() s.Color {
		switch {
		case won.Get():
			return pal.Success
		case a.grab != nil && a.grab.stopping:
			return pal.Muted
		}
		return pal.Warning
	}))
	closing := ui.AnimateTo(func() float32 {
		if won.Get() {
			return 1
		}
		return 0
	}, springGentle)
	ui.Effect(func() {
		closing.Get()
		ring.Repaint()
	})
	// Once a second is enough where the desktop asks for less motion.
	a.redrawOn(ring, func() time.Duration {
		if a.grab == nil {
			return 0
		}
		return a.now().Sub(a.grab.asked).Truncate(time.Second)
	})
	var asked, left time.Time // the request the ring shows, and when the one before it was refused
	var shown, last float32   // how far it is, and how far the one before it got
	ring.Draw(func(pt *ui.Painter, r ui.Rect) {
		cx, cy, rad := r.X+r.W/2, r.Y+r.H/2, r.W/2-width
		pt.StrokePath(arc(cx, cy, rad, 0, 1), width, track())
		if k := closing.Peek(); a.grab == nil || k > 0 {
			if k < 1 && !pt.ReduceMotion() {
				halo := rad + width + 10*k
				pt.Fill(ui.Rect{X: cx - halo, Y: cy - halo, W: 2 * halo, H: 2 * halo}, col().Alpha(0.3*(1-k)), halo)
			}
			pt.StrokePath(arc(cx, cy, rad, 0, shown+(1-shown)*min(1, k)), width, col())
			return
		}
		if !a.grab.asked.Equal(asked) {
			asked, left, last, shown = a.grab.asked, pt.Now(), shown, 0
		}
		run := pt.Now().Sub(asked)
		shown = grabProgress(run)
		if gone := pt.Now().Sub(left); gone < grabEmpty && last > 0 && !pt.ReduceMotion() {
			pt.StrokePath(arc(cx, cy, rad, last*easeStandard(float32(gone)/float32(grabEmpty)), last), width, col())
			pt.AnimationFrame()
		} else if run < 0 {
			pt.RepaintAfter(-run) // Colab wants the next request later
		}
		if shown > 0 {
			pt.StrokePath(arc(cx, cy, rad, 0, shown), width, col())
		}
		if run >= 0 && !pt.ReduceMotion() {
			pt.AnimationFrameRate(12) // about half a pixel a frame
		}
	}).Children(func() {
		ui.Show(won, func() {
			ui.Box().Style(popIn).Children(func() { tickMark(pal.Success, 22) })
		}, func() {
			words(a.follow(func() string {
				if a.grab == nil {
					return ""
				}
				if a.now().Before(a.grab.asked) {
					return strconv.Itoa(a.grab.tries) // the next has yet to set out
				}
				return strconv.Itoa(a.grab.tries + 1)
			}), 15, pal.Text, digits()).ContentTransition(numeric)
		})
	})
}

// arc is a circle's line from a share of the turn to another, clockwise from its top.
func arc(cx, cy, r, from, to float32) *ui.Path {
	path := new(ui.Path).Cap(ui.RoundCap)
	steps := max(2, int(96*(to-from)))
	for i := range steps + 1 {
		at := 2*math.Pi*float64(from+(to-from)*float32(i)/float32(steps)) - math.Pi/2
		x, y := cx+r*float32(math.Cos(at)), cy+r*float32(math.Sin(at))
		if i == 0 {
			path.MoveTo(x, y)
		} else {
			path.LineTo(x, y)
		}
	}
	if to-from >= 1 {
		path.Close()
	}
	return path
}
