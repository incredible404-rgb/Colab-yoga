package main

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// stateGrabbing is a grab two minutes in, refused four times.
func stateGrabbing(a *App) {
	stateIdle(a)
	a.waking, a.wakeAt, a.wakeStage, a.wakeLine = true, a.now().Add(-125*time.Second), 0, ""
	a.grab = &grabRun{gpu: "G4", tries: 4, reason: "Colab 暂时没有空闲机器", asked: a.now().Add(-12 * time.Second)}
}

// pipeEnd keeps what is written to the bridge.
type pipeEnd struct {
	text   chan string
	closed chan bool
}

func newPipeEnd() *pipeEnd { return &pipeEnd{make(chan string, 4), make(chan bool, 1)} }

func (p *pipeEnd) Write(b []byte) (int, error) { p.text <- string(b); return len(b), nil }
func (p *pipeEnd) Close() error                { p.closed <- true; return nil }

func TestGrabIsOfferedWhereAWakeFindsNoMachine(t *testing.T) {
	a := fakeApp(t)
	stateWakeFailed(a)
	tt := show(t, a, 1024, 640)
	tt.Advance(2 * time.Second)
	if err := tt.Click("一直抢 G4"); err != nil {
		t.Fatalf("%v; texts %q", err, tt.Texts())
	}
	if a.grab == nil || !a.waking || a.wakeErr != "" {
		t.Fatalf("the click must start a grab: grab=%v waking=%v err=%q", a.grab, a.waking, a.wakeErr)
	}
	tt.Advance(time.Second)
	for _, want := range []string{"正在抢 G4", "抢机器中", "停止抢", "抢到就自动部署并开始计费"} {
		if !hasTextPart(tt, want) {
			t.Errorf("a grab under way lacks %q; texts %q", want, tt.Texts())
		}
	}

	// A wake that got its machine and failed later has nothing to grab.
	b := fakeApp(t)
	stateWakeFailed(b)
	b.wakeStage = 2
	if tt := show(t, b, 1024, 640); hasTextPart(tt, "一直抢") {
		t.Error("a deployment that failed is no reason to grab")
	}
}

func TestGrabFromTheMenuAndTheConnectionPage(t *testing.T) {
	a := fakeApp(t)
	stateIdle(a)
	tt := show(t, a, 1024, 640)
	if err := tt.Click("选择 GPU 型号"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("一直抢 G4，直到分到"); err != nil || a.grab == nil {
		t.Fatalf("the menu must start a grab: %v, grab=%v", err, a.grab)
	}
	b := fakeApp(t)
	stateIdle(b)
	b.page, b.gpu = "connection", "A100"
	tt = show(t, b, 1440, 900)
	if err := tt.Click("一直抢 A100"); err != nil || b.grab == nil || b.grab.gpu != "A100" {
		t.Fatalf("the connection page must start a grab: %v, grab=%+v", err, b.grab)
	}
	if tt.Frame(); hasTextPart(tt, "部署中") {
		t.Errorf("with no machine yet nothing is being deployed; texts %q", tt.Texts())
	}
}

// TestTheRingClosesBeforeTheStagesTakeOver: a machine that came is marked for a moment, and
// the stages of the deployment follow.
func TestTheRingClosesBeforeTheStagesTakeOver(t *testing.T) {
	a := fakeApp(t)
	stateGrabbing(a)
	tt := show(t, a, 1440, 900)
	tt.Advance(time.Second)
	if !tt.HasExactText("5") || hasTextPart(tt, "启动机器") {
		t.Errorf("a grab shows the request it is at and no stages yet; texts %q", tt.Texts())
	}
	a.wakeStage = 1
	a.grabbed()
	tt.Frame()
	tt.Advance(400 * time.Millisecond)
	if !hasTextPart(tt, "抢到了") || tt.HasExactText("5") {
		t.Errorf("a machine that came is marked; texts %q", tt.Texts())
	}
	tt.Advance(grabWon + time.Second)
	if hasTextPart(tt, "抢到了，") || !hasTextPart(tt, "启动机器") {
		t.Errorf("then the stages take over; texts %q", tt.Texts())
	}
}

func TestGrabProgressNeverFillsWhileColabHoldsTheRequest(t *testing.T) {
	last := float32(-1)
	for _, run := range []time.Duration{0, 10 * time.Second, 29 * time.Second, 31 * time.Second, 45 * time.Second, 5 * time.Minute} {
		p := grabProgress(run)
		if p < last || p >= 1 {
			t.Errorf("%v: %.3f after %.3f", run, p, last)
		}
		last = p
	}
	if grabProgress(-time.Second) != 0 {
		t.Error("a request yet to set out shows nothing")
	}
}

func TestGrabNeedsAnAccountAndNoMachineAtHand(t *testing.T) {
	for name, setup := range map[string]func(a *App){
		"a machine bills": stateLost, "one serves": func(*App) {}, "signed out": func(a *App) { stateIdle(a); a.acct.LoggedIn = false },
		"a wake runs": stateWaking, "releasing": func(a *App) { stateIdle(a); a.releasing = true },
	} {
		a := fakeApp(t)
		setup(a)
		if a.startGrab(); a.grab != nil || a.grabOff() == "" {
			t.Errorf("%s: a grab started, or does not say why not (%q)", name, a.grabOff())
		}
	}
}

func TestStoppingAGrabTellsTheBridgeAndIsNoFailure(t *testing.T) {
	a := fakeApp(t)
	stateGrabbing(a)
	in := newPipeEnd()
	a.grab.bridgeStarted(in)
	tt := show(t, a, 1024, 640)
	if err := tt.Click("停止抢"); err != nil {
		t.Fatal(err)
	}
	if got := <-in.text; got != "cancel\n" || !<-in.closed {
		t.Errorf("the bridge got %q", got)
	}
	if !tt.HasText("正在停止…") || !hasTextPart(tt, "最多 45 秒") {
		t.Errorf("the window must say it waits for the request in flight; texts %q", tt.Texts())
	}
	if err := tt.Click("正在停止…"); err != nil || len(in.text) != 0 {
		t.Errorf("a second click must not tell it again: %v", err)
	}

	// Stopped before the bridge was up: it hears of it as it starts.
	early := &grabRun{gpu: "G4", stopping: true}
	in = newPipeEnd()
	early.bridgeStarted(in)
	if got := <-in.text; got != "cancel\n" {
		t.Errorf("a stop before the bridge ran got lost: %q", got)
	}
}

func TestReleaseAndAccountChangesWaitForTheGrabToEnd(t *testing.T) {
	for name, do := range map[string]func(a *App){"release": (*App).release, "logout": (*App).logout, "another account": (*App).startBinding} {
		a := fakeApp(t)
		stateGrabbing(a)
		do(a)
		if !a.grab.stopping || a.grab.then == nil || a.releasing || a.authBusy {
			t.Errorf("%s: the grab must be stopped first: %+v releasing=%v", name, a.grab, a.releasing)
		}
	}
}

func TestGrabReadsTheBridge(t *testing.T) {
	a := fakeApp(t)
	stateGrabbing(a)
	logged := len(a.logs)
	for _, line := range []string{
		`WAKE_GRAB: {"attempt": 5, "waited_s": 150.2, "next_s": 0.0, "reason": "网络不通"}`,
		`WAKE_GRAB: not json`,
	} {
		a.noteGrab(line)
	}
	if a.grab.tries != 5 || a.grab.reason != "网络不通" || len(a.logs) != logged {
		t.Errorf("after a refusal: %+v, %d new log lines", a.grab, len(a.logs)-logged)
	}
	a.grabbed()
	if a.grab != nil || !strings.Contains(a.logs[len(a.logs)-1], "抢到 G4 了") {
		t.Errorf("a machine that came must be told: grab=%v logs=%q", a.grab, a.logs)
	}
}

// TestAGrabStartsWhileTheLastWakeReadsTheAccount: the account is read for up to a minute after
// a wake failed, with the card already offering the grab. One started then must really run.
func TestAGrabStartsWhileTheLastWakeReadsTheAccount(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("COLAB_YOGA_FAKE_BRIDGE", "slow account")
	a := fakeApp(t)
	stateIdle(a)
	a.paths.Python, a.paths.Bridge, a.paths.AppDir = exe, "bridge.py", filepath.Dir(exe)
	a.bridge, a.disableBackground = &Bridge{p: a.paths}, false
	// Every apply on one goroutine at a time, as the main thread does in the running console.
	var state sync.Mutex
	a.serial = &state
	get := func(fn func() bool) bool { state.Lock(); defer state.Unlock(); return fn() }
	until := func(what string, fn func() bool) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); !get(fn); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("never: %s", what)
			}
		}
	}
	get(func() bool { a.wake(); return true })
	until("the wake fails", func() bool { return a.wakeFailed() })
	get(func() bool { a.startGrab(); return a.grab != nil })
	until("the bridge of the grab runs", func() bool { return a.grab != nil && a.grab.stdin != nil })
	get(func() bool { a.stopGrab(); return true })
	until("the grab ends", func() bool { return !a.waking && a.grab == nil })
	if a.wakeErr != "" {
		t.Errorf("a grab stopped as asked is no failure: %q", a.wakeErr)
	}
	time.Sleep(1200 * time.Millisecond) // the account reads still under way end before the test does
}

// TestGrabRunsTheBridgeToTheEnd runs a grab through a real process that speaks as the bridge
// does: refused, given a machine, deployed; and one that is told to stop.
func TestGrabRunsTheBridgeToTheEnd(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	run := func(mode string, during func(a *App)) *App {
		t.Setenv("COLAB_YOGA_FAKE_BRIDGE", mode)
		a := fakeApp(t)
		stateIdle(a)
		a.paths.Python, a.paths.Bridge, a.paths.AppDir = exe, "bridge.py", filepath.Dir(exe)
		a.bridge = &Bridge{p: a.paths}
		g := &grabRun{gpu: "G4"}
		a.waking, a.grab = true, g
		lines := make(chan string, 16)
		err := a.bridge.Stream(func(line string) { lines <- line }, 10*time.Second, func(in io.WriteCloser) {
			g.bridgeStarted(in)
			during(a)
		}, "wake", "--grab")
		close(lines)
		for line := range lines {
			a.logs = append(a.logs, line)
		}
		if (err != nil) != (mode == "stop") {
			t.Errorf("%s: %v", mode, err)
		}
		return a
	}
	if got := run("yes", func(*App) {}); !strings.Contains(strings.Join(got.logs, "\n"), "WAKE_URL: https://x.invalid") {
		t.Errorf("the grab must go on to the deployment: %q", got.logs)
	}
	if got := run("stop", (*App).stopGrab); !strings.Contains(strings.Join(got.logs, "\n"), "WAKE_ERROR: 已停止抢机器") {
		t.Errorf("the bridge must hear cancel: %q", got.logs)
	}
}

func init() {
	if mode := os.Getenv("COLAB_YOGA_FAKE_BRIDGE"); mode != "" {
		os.Exit(fakeBridge(mode))
	}
}

// fakeBridge is what the test binary does when run in the bridge's place.
func fakeBridge(mode string) int {
	say := func(lines ...string) { _, _ = os.Stdout.WriteString(strings.Join(lines, "\n") + "\n") }
	if mode == "rebind" && slices.Contains(os.Args, "auth_status") {
		calls, _ := os.ReadFile("calls")
		if os.WriteFile("calls", append(calls, 'x'), 0o600) != nil {
			return 1
		}
		if len(calls) == 0 {
			say(`{"ok":true,"logged_in":true,"email":"old@example.com","paid_balance":77}`)
		} else {
			say(`{"ok":false,"error":"offline"}`)
		}
		return 0
	}
	if mode == "slow account" {
		switch grab := slices.Contains(os.Args, "--grab"); {
		case slices.Contains(os.Args, "auth_status"):
			time.Sleep(time.Second)
			say(`{"ok": true, "logged_in": true, "active_assignments": 0}`)
			return 0
		case !grab:
			say("WAKE_ERROR: Service Unavailable")
			return 1
		}
		mode = "stop"
	}
	say(`WAKE_GRAB: {"attempt": 1, "waited_s": 30, "next_s": 0, "reason": "Colab 暂时没有空闲机器"}`)
	if mode == "stop" {
		if b, _ := io.ReadAll(os.Stdin); string(b) != "cancel\n" {
			return 2
		}
		say("WAKE_ERROR: 已停止抢机器")
		return 1
	}
	say("WAKE_LOG: ✅ 成功分配 G4 云端虚拟机！正在等待容器内核就绪...", "WAKE_URL: https://x.invalid")
	return 0
}
