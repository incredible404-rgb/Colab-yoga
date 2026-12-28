package main

import (
	"bytes"
	"testing"
	"time"
)

// Another window taking the keyboard, and giving it back, changes nothing in this one: not one
// color, on no frame, whatever look the window was opened in.
func TestTheKeyboardComingAndGoingChangesNoColor(t *testing.T) {
	for _, page := range []string{"dashboard", "connection", "look"} {
		for _, mode := range []string{"dark", "light"} {
			for _, style := range []string{"black", "warm"} {
				a := fakeApp(t)
				a.dressed, a.page = appearance{Style: "warm"}, page // opened in one look, now in another
				tt := show(t, a, 1100, 720)
				tt.Advance(2 * time.Second)
				a.setTheme(mode)
				if err := a.setAppearance(appearance{Style: style}); err != nil {
					t.Fatal(err)
				}
				tt.Frame()
				tt.Advance(3 * time.Second)
				want := tt.Image().Pix
				for _, on := range []bool{false, true, false, true} {
					start := tt.Stats().Frames
					tt.SetWindowActive(on)
					for i := range 6 {
						if !bytes.Equal(tt.Image().Pix, want) {
							t.Errorf("%s, %s %s: keyboard %v, other colors on frame %d", page, mode, style, on, i)
							break
						}
						tt.Advance(60 * time.Millisecond)
					}
					if n := tt.Stats().Frames - start; n > 2 {
						t.Errorf("%s, %s %s: keyboard %v drew %d frames", page, mode, style, on, n)
					}
				}
			}
		}
	}
}

// A light that changes with the state sets out from the color it showed, also where the window was
// opened in another look.
func TestALightSetsOutFromTheColorItShows(t *testing.T) {
	a := fakeApp(t)
	stateIdle(a)
	tt := show(t, a, 1100, 720)
	tt.Advance(2 * time.Second)
	a.setTheme("light")
	tt.Frame()
	tt.Advance(3 * time.Second)
	was := tt.Image()
	takeState(a, fakeApp(t)) // a machine is there: the light in the bar turns green
	tt.Frame()
	first := tt.Image()
	tt.Advance(3 * time.Second)
	last := tt.Image()
	b, _ := tt.Find("Colab-yoga")
	seen := false
	for x := int(b.X + b.W); x < int(b.X+b.W)+40; x++ {
		p, q, r := was.RGBAAt(x, 30), first.RGBAAt(x, 30), last.RGBAAt(x, 30)
		if p == r {
			continue
		}
		seen = true
		if q.R > max(p.R, r.R)+4 || q.R < min(p.R, r.R)-4 {
			t.Errorf("at %d it goes from %v to %v by way of %v", x, p, r, q)
		}
	}
	if !seen {
		t.Error("no light changed")
	}
}
