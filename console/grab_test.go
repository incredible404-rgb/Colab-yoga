package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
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

func TestStoppingAGrabTellsItsProcessAndIsNoFailure(t *testing.T) {
	a := fakeApp(t)
	stateGrabbing(a)
	a.paths.Grab = filepath.Join(a.paths.ConfigDir, "grab.json")
	a.grab.id = "this-one"
	stop := filepath.Join(a.paths.ConfigDir, "grab.stop")
	told := func() string { b, _ := os.ReadFile(stop); _ = os.Remove(stop); return string(b) }
	tt := show(t, a, 1024, 640)
	if err := tt.Click("停止抢"); err != nil {
		t.Fatal(err)
	}
	if got := told(); got != "this-one" {
		t.Errorf("its process got %q", got)
	}
	if !hasTextPart(tt, "正在停止抢机器…") || !hasTextPart(tt, "最多 45 秒") {
		t.Errorf("the window must say it waits for the request in flight; texts %q", tt.Texts())
	}
	if err := tt.Click("停止抢"); err != nil || told() != "" {
		t.Errorf("a second click must not tell it again: %v", err)
	}
}

// Leaving asks what is to become of a grab: it can go on without the console.
func TestLeavingAsksWhetherTheGrabGoesOn(t *testing.T) {
	for button, stops := range map[string]bool{"继续抢，只退出": false, "停止抢并退出": true} {
		a := fakeApp(t)
		stateGrabbing(a)
		a.paths.Grab = filepath.Join(a.paths.ConfigDir, "grab.json")
		a.grab.id = "this-one"
		tt := show(t, a, 1024, 640)
		a.quit()
		tt.Frame()
		tt.Advance(time.Second)
		if a.left || !tt.HasText("正在抢 G4，退出后还继续吗？") {
			t.Fatalf("it leaves without a word: %q", tt.Texts())
		}
		if err := tt.Click(button); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(a.paths.ConfigDir, "grab.stop")); !a.left || (err == nil) != stops {
			t.Errorf("%s: left %v, told to stop: %v", button, a.left, err == nil)
		}
	}
}

func TestQuitDoesNotLoseAStopBeforeTheGrabHasAnID(t *testing.T) {
	for _, failed := range []bool{false, true} {
		a := fakeApp(t)
		stateGrabbing(a)
		a.paths.Grab = filepath.Join(a.paths.ConfigDir, "grab.json")
		if failed {
			a.grab.id = "active"
			a.paths.Grab = filepath.Join(a.paths.ConfigDir, "missing", "grab.json")
		}
		tt := show(t, a, 1024, 640)
		a.quit()
		tt.Frame()
		tt.Advance(time.Second)
		if err := tt.Click("停止抢并退出"); err != nil {
			t.Fatal(err)
		}
		if a.left {
			t.Errorf("quit before sending the stop: %+v", a.grab)
		}
		if failed {
			if a.grab.stopping || a.notice == "" {
				t.Error("an unwritable stop must be visible and retryable")
			}
			continue
		}
		a.quit()
		if a.left {
			t.Error("a second quit lost the pending stop")
		}
		a.grab.id = "just-started"
		a.tellGrab(a.grab)
		if b, err := os.ReadFile(beside(a.paths.Grab, ".stop")); err != nil || string(b) != a.grab.id || !a.left {
			t.Errorf("the stop must be on disk before leaving: %q, %v, left=%t", b, err, a.left)
		}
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
		a.noteGrab(a.now(), line)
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
	dir := t.TempDir()
	t.Setenv("COLAB_YOGA_FAKE_BRIDGE", "slow account")
	t.Setenv("COLAB_YOGA_FAKE_DIR", dir)
	a, get, until := serialApp(t, dir, exe)
	get(func() bool { a.wake(); return true })
	until("the wake fails", func() bool { return a.wakeFailed() })
	get(func() bool { a.startGrab(); return a.grab != nil })
	until("the process of the grab runs", func() bool { return a.grab != nil && a.grab.id != "" && a.grab.tries > 0 })
	get(func() bool { a.stopGrab(); return true })
	until("the grab ends", func() bool { return !a.waking && a.grab == nil })
	if a.wakeErr != "" {
		t.Errorf("a grab stopped as asked is no failure: %q", a.wakeErr)
	}
	time.Sleep(1200 * time.Millisecond) // the account reads still under way end before the test does
}

// serialApp is one whose state is changed as in the running console, on one goroutine at a time.
func serialApp(t *testing.T, dir, exe string) (a *App, get func(func() bool) bool, until func(string, func() bool)) {
	a = fakeApp(t)
	stateIdle(a)
	a.now = time.Now
	a.paths.Python, a.paths.Bridge, a.paths.AppDir = exe, "bridge.py", filepath.Dir(exe)
	a.paths.ConfigDir, a.paths.Grab = dir, filepath.Join(dir, "grab.json")
	a.bridge, a.disableBackground = &Bridge{p: a.paths}, false
	state := new(sync.Mutex)
	a.serial = state
	get = func(fn func() bool) bool { state.Lock(); defer state.Unlock(); return fn() }
	until = func(what string, fn func() bool) {
		t.Helper()
		for end := time.Now().Add(15 * time.Second); !get(fn); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("never: %s", what)
			}
		}
	}
	return a, get, until
}

// A grab is a process of its own: the console that started it can be gone, and the next one shows it
// from its first request on and can stop it. What came of it is told once.
func TestAGrabOutlivesTheConsole(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	t.Setenv("COLAB_YOGA_FAKE_BRIDGE", "stop")
	t.Setenv("COLAB_YOGA_FAKE_DIR", dir)
	first, get, until := serialApp(t, dir, exe)
	get(func() bool { first.startGrab(); return true })
	until("the first console sees the refusal", func() bool { return first.grab != nil && first.grab.tries == 1 })

	next, get, until := serialApp(t, dir, exe) // it opens while the first is, for all the grab knows, dead
	found := readGrab(next.paths.Grab)
	get(func() bool { next.joinGrab(found); return true })
	until("the next console sees the same", func() bool { return next.waking && next.grab != nil && next.grab.tries == 1 && next.grab.gpu == "G4" })
	if began := time.Since(next.wakeAt); began <= 0 || began > time.Minute || next.grab.id != first.grab.id {
		t.Errorf("it is the same grab, from its start on: %v ago, %s and %s", began, next.grab.id, first.grab.id)
	}
	get(func() bool { next.stopGrab(); return true })
	until("it ends as asked", func() bool { return !next.waking && next.grab == nil && next.grabSeen == found.ID })
	if next.wakeErr != "" {
		t.Errorf("a grab stopped as asked is no failure: %q", next.wakeErr)
	}
	get(func() bool { next.joinGrab(readGrab(next.paths.Grab)); return true })
	if get(func() bool { return next.waking }) {
		t.Error("one that was shown to its end is not shown again")
	}
	time.Sleep(1200 * time.Millisecond) // the account reads still under way end before the test does
}

// One that got its machine, or died, while no console was open.
func TestAGrabThatEndedMeanwhileIsTold(t *testing.T) {
	for name, tc := range map[string]struct {
		file grabFile
		log  string
		want func(a *App) bool
	}{
		"deployed": {grabFile{ID: "x", PID: os.Getpid(), GPU: "G4", Ended: 1}, "WAKE_LOG: ✅ 成功分配 G4 云端虚拟机！正在等待容器内核就绪...\n@WAKE_URL: https://7860-x.colab.dev", func(a *App) bool {
			return a.serverURL == "https://7860-x.colab.dev" && a.wakeErr == ""
		}},
		"dead": {grabFile{ID: "x", PID: 1 << 30, GPU: "G4"}, `WAKE_GRAB: {"attempt": 7, "waited_s": 30, "next_s": 0, "reason": "没有空闲机器"}`, func(a *App) bool {
			return strings.Contains(a.wakeErr, "中途停了")
		}},
	} {
		dir := t.TempDir()
		a, get, until := serialApp(t, dir, "nobody")
		now := float64(time.Now().UnixMilli()) / 1000
		tc.file.Started = now - 60
		if tc.file.Ended > 0 {
			tc.file.Ended = now - 5
		}
		b, _ := json.Marshal(tc.file)
		log := fmt.Sprintf("%.1f\t%s\n", now-20, strings.ReplaceAll(tc.log, "@", fmt.Sprintf("%.1f\t", now-10)))
		if os.WriteFile(a.paths.Grab, b, 0o600) != nil || os.WriteFile(filepath.Join(dir, "grab.log"), []byte(log), 0o600) != nil {
			t.Fatal("no files")
		}
		get(func() bool { a.joinGrab(readGrab(a.paths.Grab)); return true })
		until(name, func() bool { return !a.waking })
		if !get(func() bool { return tc.want(a) }) {
			t.Errorf("%s: server %q, error %q", name, a.serverURL, a.wakeErr)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func TestJoiningALongGrabReplaysOnlyTheLastRefusal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "grab.json")
	if err := os.WriteFile(path, []byte(`{"id":"long","ended":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	log := "1\tWAKE_LOG: start\n" + strings.Repeat("2\tWAKE_GRAB: retry\n", 5000) +
		"3\tWAKE_GRAB: last\n4\tWAKE_MACHINE: assigned\n5\tWAKE_URL: ok\n6\tpartial"
	if err := os.WriteFile(beside(path, ".log"), []byte(log), 0o600); err != nil {
		t.Fatal(err)
	}
	var seen []string
	err := followGrab(path, "long", func(_ time.Time, l string) { seen = append(seen, l) })
	if err != nil || !slices.Equal(seen, []string{"WAKE_LOG: start", "WAKE_GRAB: last", "WAKE_MACHINE: assigned", "WAKE_URL: ok"}) {
		t.Errorf("replayed %d lines, error %v", len(seen), err)
	}
}

// These fixtures borrow the test process's PID. On a long test run a
// made-up start time looks like the PID of a different process.
func testWorkerStart() int64 {
	if started := pidStarted(os.Getpid()); !started.IsZero() {
		return started.Unix()
	}
	return time.Now().Unix()
}

func TestStoppedGrabRejoinsAsStoppingEvenBeforeALogLine(t *testing.T) {
	dir := t.TempDir()
	a, get, until := serialApp(t, dir, "nobody")
	f := grabFile{ID: "ours", PID: os.Getpid(), GPU: "T4", Started: float64(testWorkerStart())}
	write := func() {
		b, _ := json.Marshal(f)
		if err := os.WriteFile(a.paths.Grab+".tmp", b, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(a.paths.Grab+".tmp", a.paths.Grab); err != nil {
			t.Fatal(err)
		}
	}
	write()
	if err := os.WriteFile(beside(a.paths.Grab, ".stop"), []byte(f.ID), 0o600); err != nil {
		t.Fatal(err)
	}
	get(func() bool {
		a.joinGrab(readGrab(a.paths.Grab))
		s := a.agentStatus()
		if !strings.Contains(a.trayState().text, "停止") || s.Machine.State != "stopping_grab" || s.settled() || s.Machine.GPU != "T4" {
			t.Errorf("a restart lost the pending stop: %+v %s", s.Machine, a.trayState().text)
		}
		a.grab.stopping = false // the stop arrived from another program while this console was running
		if !a.joinGrab(readGrab(a.paths.Grab)) || !a.grab.stopping {
			t.Error("live console missed the stop")
		}
		return true
	})
	if err := os.WriteFile(beside(a.paths.Grab, ".log"), []byte(fmt.Sprintf("%d\tWAKE_ERROR: 已停止抢机器\n", time.Now().Unix())), 0o600); err != nil {
		t.Fatal(err)
	}
	f.Ended, f.Exit = float64(time.Now().Unix()), 1
	write()
	until("stopped", func() bool { return !a.waking && !a.account.busy })
	if a.wakeErr != "" || a.notice != "" {
		t.Errorf("stopped as requested: %q %q", a.wakeErr, a.notice)
	}
}

func TestReopenDuringADeploymentShowsTheSameMachineWithoutOfferingAStop(t *testing.T) {
	dir := t.TempDir()
	a, get, until := serialApp(t, dir, "nobody")
	now := time.Now().Unix()
	f := filepath.Join(dir, "grab.json")
	if err := os.WriteFile(f, []byte(fmt.Sprintf(`{"id":"deploy","kind":"redeploy","gpu":"T4","pid":%d,"started":%d}`, os.Getpid(), testWorkerStart())), 0o600); err != nil {
		t.Fatal(err)
	}
	get(func() bool {
		a.joinGrab(readGrab(f))
		s := a.agentStatus()
		if a.grab != nil || !a.redeploying || a.wakeTitle() != "正在重新部署后端" || s.Machine.State != "waking" || s.Machine.GPU != "T4" {
			t.Errorf("the console mistook a deployment for a new request: %s, %+v", a.wakeTitle(), s.Machine)
		}
		return true
	})
	if err := os.WriteFile(beside(f, ".log"), []byte(fmt.Sprintf("%d\tWAKE_ERROR: offline\n", now)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f+".tmp", []byte(fmt.Sprintf(`{"id":"deploy","kind":"redeploy","gpu":"T4","ended":%d,"exit":1}`, now)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(f+".tmp", f); err != nil {
		t.Fatal(err)
	}
	until("the deployment ends", func() bool { return !a.waking && !a.account.busy })
	if a.grabSeen != "deploy" || a.wakeErr != "offline" {
		t.Errorf("lost the outcome: %q %q", a.grabSeen, a.wakeErr)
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
	dir := os.Getenv("COLAB_YOGA_FAKE_DIR")
	if mode == "process" { // of a grab
		return fakeGrab(dir)
	}
	switch {
	case slices.Contains(os.Args, "auth_status"):
		time.Sleep(time.Second)
		say(`{"ok": true, "logged_in": true, "active_assignments": 0}`)
	case slices.Contains(os.Args, "grab_start"):
		cmd := exec.Command(os.Args[0])
		cmd.Env = append(os.Environ(), "COLAB_YOGA_FAKE_BRIDGE=process")
		if cmd.Start() != nil {
			return 1
		}
		for range 200 {
			if f := readGrab(filepath.Join(dir, "grab.json")); f.PID == cmd.Process.Pid {
				say(`{"ok": true, "id": "` + f.ID + `"}`)
				return 0
			}
			time.Sleep(20 * time.Millisecond)
		}
		return 1
	default:
		say("WAKE_ERROR: Service Unavailable")
		return 1
	}
	return 0
}

// fakeGrab is refused once and then waits to be told to stop.
func fakeGrab(dir string) int {
	now := func() float64 { return float64(time.Now().UnixMilli()) / 1000 }
	f := grabFile{ID: fmt.Sprint("grab-", os.Getpid()), PID: os.Getpid(), Started: now(), GPU: "G4"}
	write := func() {
		b, _ := json.Marshal(f)
		_ = os.WriteFile(filepath.Join(dir, "grab.tmp"), b, 0o600)
		_ = os.Rename(filepath.Join(dir, "grab.tmp"), filepath.Join(dir, "grab.json"))
	}
	log := func(line string) {
		o, err := os.OpenFile(filepath.Join(dir, "grab.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err == nil {
			fmt.Fprintf(o, "%.1f\t%s\n", now(), line)
			o.Close()
		}
	}
	write()
	log(`WAKE_GRAB: {"attempt": 1, "waited_s": 30, "next_s": 0, "reason": "Colab 暂时没有空闲机器"}`)
	for range 1000 {
		if b, _ := os.ReadFile(filepath.Join(dir, "grab.stop")); string(b) == f.ID {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	log("WAKE_ERROR: 已停止抢机器")
	f.Ended, f.Exit = now(), 1
	write()
	return 1
}
