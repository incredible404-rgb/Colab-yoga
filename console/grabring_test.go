package main

import (
	"testing"
	"time"
)

// TestAGrabThatWaitsCountsDown: told to go slower, the card counts down to the next request
// and says so no more once that is under way; the ring runs out once and stays empty.
func TestAGrabThatWaitsCountsDown(t *testing.T) {
	a := fakeApp(t)
	clock := a.now()
	a.now = func() time.Time { return clock }
	stateGrabbing(a)
	tt := show(t, a, 1440, 900)
	// pass lets d go by on the console's clock and the window's alike.
	pass := func(d time.Duration) {
		clock = clock.Add(d)
		tt.Advance(d - 32*time.Millisecond)
		tt.Frame()
	}
	// lit counts the pixels of the ring that are drawn over its track.
	lit := func(number string) (n int) {
		at, ok := tt.Find(number)
		if !ok {
			t.Fatalf("no %q in the ring; texts %q", number, tt.Texts())
		}
		img, w := tt.Image(), darkPalette.Warning
		for y := int(at.Y) - 30; y < int(at.Y)+50; y++ {
			for x := int(at.X) - 40; x < int(at.X)+50; x++ {
				if c := img.RGBAAt(x, y); c.R == w.R && c.G == w.G && c.B == w.B {
					n++
				}
			}
		}
		return n
	}
	pass(10 * time.Second)
	if lit("5") == 0 {
		t.Fatal("the ring shows nothing of a request under way")
	}
	a.noteGrab(a.now(), `WAKE_GRAB: {"attempt": 5, "next_s": 60, "reason": "请求太频繁，放慢一些"}`)
	tt.Frame()
	pass(time.Second)
	if n := lit("5"); !hasTextPart(tt, "00:59 后再申请") || n != 0 {
		t.Errorf("waiting: %d lit, texts %q", n, tt.Texts())
	}
	pass(20 * time.Second)
	if n := lit("5"); !hasTextPart(tt, "00:39 后再申请") || n != 0 {
		t.Errorf("later: %d lit, texts %q", n, tt.Texts())
	}
	pass(39*time.Second + 100*time.Millisecond)
	if hasTextPart(tt, "后再申请") || !tt.HasExactText("6") {
		t.Errorf("the next request is under way; texts %q", tt.Texts())
	}
	if n := lit("6"); n > 20 {
		t.Errorf("a request that just set out shows %d lit: the last ring came back", n)
	}
}

func TestGrabbingIsNoFault(t *testing.T) {
	a := fakeApp(t)
	stateGrabbing(a)
	for _, w := range a.waysIn() {
		if w.state == "down" {
			t.Errorf("hours of grabbing would show %q as broken: %s", w.title, w.note)
		}
	}
}

func TestWithNoModelListTheCardPointsToTheLibrary(t *testing.T) {
	a := fakeApp(t)
	stateNoModel(a)
	a.catalog = nil
	tt := show(t, a, 1440, 900)
	if !hasTextPart(tt, "添加一个就能加载") || hasTextPart(tt, "默认选中上次用的那个") {
		t.Errorf("the card must not point to a button that cannot be used; texts %q", tt.Texts())
	}
	if err := tt.Click("添加模型"); err != nil || !a.add.open.Peek() {
		t.Errorf("the way to the library: %v", err)
	}
}
