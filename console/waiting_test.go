package main

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// TestShortJobShowsNoSign: what is over within busyWait never says that it ran, and what was
// shown stays for busyHold, so that nothing flashes.
func TestShortJobShowsNoSign(t *testing.T) {
	const line = "正在移除…"
	a := fakeApp(t)
	tt := show(t, a, 1100, 760)
	a.add.open.Set(true)
	tt.Frame()
	tt.Advance(time.Second)
	job := func(on string, after time.Duration) {
		a.add.busy = on
		tt.Frame()
		tt.Advance(after)
	}
	seen := func() bool { return hasTextPart(tt, line) }

	job("remove", busyWait-50*time.Millisecond)
	if seen() {
		t.Error("shown before it took long")
	}
	job("", time.Second)
	if seen() {
		t.Error("shown after a short job")
	}
	job("remove", busyWait+50*time.Millisecond)
	if !seen() {
		t.Fatal("a job that lasts says nothing")
	}
	job("", busyHold-150*time.Millisecond)
	if !seen() {
		t.Error("gone at once, a flash")
	}
	tt.Advance(time.Second)
	if seen() {
		t.Error("still there after the job")
	}
	job("remove", 2*time.Second)
	if !seen() {
		t.Error("a long job stopped saying so")
	}
	job("", time.Second)
	if seen() {
		t.Error("still there after a long job")
	}
}

// TestBusyButtonsKeepTheirWidth: what is beside a button stays where it is while it works.
func TestBusyButtonsKeepTheirWidth(t *testing.T) {
	for _, tc := range []struct {
		name  string
		set   func(*App)
		busy  func(*App)
		still []string
	}{
		{"check a link", func(a *App) { a.add.open.Set(true); a.add.link.Set(testLink) }, func(a *App) { a.add.busy = "inspect" }, []string{"检查", "模型链接"}},
		{"stop a grab", func(a *App) {
			stateIdle(a)
			a.page = "connection"
			a.waking = true
			a.grab = &grabRun{gpu: "G4", asked: a.now()}
		},
			func(a *App) { a.grab.stopping = true }, []string{"停止抢"}},
		{"wake", func(a *App) { stateIdle(a); a.page = "connection" }, func(a *App) { a.waking, a.wakeAt = true, a.now() }, []string{"一直抢 G4"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := fakeApp(t)
			tc.set(a)
			tt := show(t, a, 1440, 1000)
			tt.Advance(2 * time.Second)
			before := map[string]ui.Rect{}
			for _, label := range tc.still {
				r, ok := tt.Find(label)
				if !ok {
					t.Fatalf("no %q", label)
				}
				before[label] = r
			}
			tc.busy(a)
			tt.Frame()
			tt.Advance(2 * time.Second)
			for label, was := range before {
				if r, ok := tt.Find(label); !ok || r.X != was.X || r.W != was.W {
					t.Errorf("%q went from %+v to %+v (%v)", label, was, r, ok)
				}
			}
		})
	}
}

// TestSignInButtonKeepsItsWidth: its text changes while the page of Google opens.
func TestSignInButtonKeepsItsWidth(t *testing.T) {
	a := fakeApp(t)
	stateIdle(a)
	a.serverURL, a.acct = "", Account{Known: true}
	tt := show(t, a, 1024, 700)
	tt.Advance(time.Second)
	was, ok := tt.Find("用 Google 账号登录")
	a.authBusy = true
	tt.Frame()
	tt.Advance(time.Second)
	if is, found := tt.Find("正在打开授权页…"); !ok || !found || is.W != was.W {
		t.Errorf("%+v (%v) → %+v (%v)", was, ok, is, found)
	}
}

func TestEmptyPlacesSayWhatIsNext(t *testing.T) {
	a := fakeApp(t)
	a.catalog, a.status.LLM = nil, nil
	tt := show(t, a, 1440, 1000)
	tt.Advance(time.Second)
	if !hasTextPart(tt, "还没有模型。贴一个") {
		t.Errorf("the rail; texts %q", tt.Texts())
	}
	if err := tt.Click("添加模型"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if !a.add.open.Peek() || !hasTextPart(tt, "点「检查」就能添加") {
		t.Errorf("the dialog; texts %q", tt.Texts())
	}

	a = fakeApp(t)
	tt = show(t, a, 1440, 1000)
	a.logs, a.serverLog, a.logsOpen = nil, nil, true
	tt.Frame()
	tt.Advance(time.Second)
	if !hasTextPart(tt, "现在是空的") {
		t.Error("an empty log is blank")
	}
}
