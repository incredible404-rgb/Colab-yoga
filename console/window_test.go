package main

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// window is the console in a Tester, without a real window. Tests change the state by
// hand and call Frame, which has the view follow it, as apply does in the running console.
type window struct {
	*ui.Tester
	app *App
}

// show opens a in a window of w×h DIPs whose clock starts at the console's. As the test
// ends it fails if the view was made in a way that leaves a part of it behind the state: a
// signal read once where it should be followed, an effect that never runs again.
func show(t *testing.T, a *App, w, h int) *window {
	t.Helper()
	tt := ui.NewTesterWith(a.view, float32(w), float32(h), ui.TesterOptions{Dark: a.themeName != "light", Now: a.now()})
	t.Cleanup(func() {
		for what, at := range map[string][]string{
			"read once, never followed": tt.Untracked(), "written while the view is made": tt.OwnedWrites(),
			"an effect that never runs again": tt.StaticEffects(), "a memo used after its component": tt.DisposedMemos(),
		} {
			if len(at) > 0 {
				t.Errorf("%s: %q", what, at)
			}
		}
		tt.Close()
	})
	return &window{tt, a}
}

// Frame shows what the test changed.
func (w *window) Frame() {
	w.app.changed()
	w.Tester.Frame()
}

// moving reports whether the window goes on drawing by itself, over the next fifth of a
// second: a light that pulses at 30 fps waits on a timer between its frames, so asking after
// one frame whether another is due would miss it.
func (w *window) moving() bool {
	before := w.Stats().Frames
	w.Advance(200 * time.Millisecond)
	return w.Stats().Frames > before
}
