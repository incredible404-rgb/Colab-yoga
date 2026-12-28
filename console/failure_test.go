package main

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// refusing is a console whose server refuses every control call.
func refusing(t *testing.T) *App {
	t.Helper()
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(hs.Close)
	a := fakeApp(t)
	a.serverURL, a.disableBackground, a.serial = hs.URL, false, &sync.Mutex{}
	return a
}

// TestFailedKeepAliveStays: a machine nobody kept is released, so the failure outlasts its
// toast, on the card and on the button of every page, until the countdown starts over.
func TestFailedKeepAliveStays(t *testing.T) {
	const line = "续时没成功，倒计时还在走：HTTP 503"
	a := refusing(t)
	a.onMain(a.touch)
	awaitConsole(t, a, func() bool { return a.touchErr != "" })
	if !slices.ContainsFunc(a.logs, func(l string) bool { return strings.Contains(l, "续时失败：HTTP 503") }) {
		t.Errorf("not in the log: %q", a.logs)
	}
	a.disableBackground = true
	tt := show(t, a, 1440, 900)
	if !hasTextPart(tt, line) {
		t.Fatalf("the card does not say so; texts %q", tt.Texts())
	}
	if _, ok := tt.Find("再试一次"); !ok {
		t.Error("no way to try again beside it")
	}

	later := *a.status
	later.IdleRemaining -= 60
	a.applyStatus(&later)
	if a.touchErr == "" {
		t.Fatal("dropped while the same countdown runs on")
	}
	fresh := later
	fresh.IdleRemaining = 1800
	a.applyStatus(&fresh)
	tt.Frame()
	tt.Advance(2 * time.Second)
	if a.touchErr != "" || hasTextPart(tt, line) {
		t.Error("still there after the countdown started over")
	}
}

func TestFailedKeepAliveIsMootWhenHeld(t *testing.T) {
	a := fakeApp(t)
	a.touchErr = "HTTP 503"
	if !a.touchFailed() {
		t.Fatal("an idle countdown runs, yet the failure is hidden")
	}
	a.keep.Machines = map[string]keepChoice{a.acct.Endpoint: {Mode: keepHold}}
	if a.touchFailed() {
		t.Error("nothing counts down on a machine that is held")
	}
}

func TestFailedUnloadStaysUntilTheModelIsGone(t *testing.T) {
	const line = "卸载没成功：HTTP 503"
	a := refusing(t)
	id, _, _ := a.servedModel()
	a.onMain(func() { a.unload(id) })
	awaitConsole(t, a, func() bool { return a.unloadErr != "" })
	a.disableBackground = true
	tt := show(t, a, 1440, 900)
	if !hasTextPart(tt, line) {
		t.Fatalf("the card does not say so; texts %q", tt.Texts())
	}
	again := *a.status
	a.applyStatus(&again)
	if a.unloadErr == "" {
		t.Fatal("dropped while the model still serves")
	}
	if err := tt.Click("知道了"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Advance(2 * time.Second)
	if a.unloadErr != "" || hasTextPart(tt, line) {
		t.Error("still there after it was dismissed")
	}

	a.unloadErr = "HTTP 503"
	gone := again
	gone.LLM = &LLMServer{}
	a.applyStatus(&gone)
	if a.unloadErr != "" {
		t.Error("still there after the model went")
	}
}
