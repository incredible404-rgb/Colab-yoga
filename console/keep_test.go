package main

import (
	"bytes"
	"encoding/json"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTheNextTimeAClockShowsIt(t *testing.T) {
	now := time.Date(2026, 12, 21, 23, 30, 0, 0, time.Local)
	for text, want := range map[string]string{"9": "22 09:00", "9:05": "22 09:05", "23：45": "21 23:45", "23:31": "22 23:31",
		"24:00": "22 00:00", "0": "22 00:00", "": "", "25": "", "9:60": "", "24:30": "", "x": "", "-1": "", "9:5x": ""} {
		got, ok := nextClock(text, now)
		if ok != (want != "") || ok && got.Format("02 15:04") != want {
			t.Errorf("nextClock(%q) = %v, %v; want %q", text, got, ok, want)
		}
	}
	for want, at := range map[string]time.Time{"今天 23:50": now.Add(20 * time.Minute), "今晚 24:00": now.Add(30 * time.Minute),
		"明天 09:00": time.Date(2026, 12, 22, 9, 0, 0, 0, time.Local), "12 月 24 日 09:00": time.Date(2026, 12, 24, 9, 0, 0, 0, time.Local)} {
		if got := dayTime(at, now); got != want {
			t.Errorf("dayTime = %q, want %q", got, want)
		}
	}
}

func TestWhatTheBridgeWroteIsRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keep.json")
	if b := readKeep(path); len(b.Machines) != 0 || b.Next.known() {
		t.Fatal("no file, no choice")
	}
	_ = os.WriteFile(path, []byte(`{"machines": {"a": {"mode": "hold", "cap_cu": 150, "spent_before": 13.9, "set_at": 1797900000},
		"b": {"mode": "until", "until": 1797910000.0}, "c": {"mode": "hold", "cap_cu": null}, "d": {"mode": "idle"}, "e": {"mode": "x"}},
		"next": {"mode": "idle", "minutes": 60}}`), 0o644)
	b := readKeep(path)
	if a := b.Machines["a"]; a.Mode != keepHold || a.Cap != 150 || a.Before != 13.9 {
		t.Errorf("a = %+v", a)
	}
	if b.Machines["b"].Until.Unix() != 1797910000 || !b.Machines["c"].known() || len(b.Machines) != 3 || b.Next.Minutes != 60 {
		t.Errorf("read %+v", b)
	}
}

func TestLookingAtAWayToKeepItChangesNothing(t *testing.T) {
	a := fakeApp(t)
	a.page = "connection"
	tt := show(t, a, 1100, 1300)
	if !tt.HasText("这台：闲置 30 分钟自动释放") {
		t.Fatalf("a machine from before goes by its server: %q", tt.Texts())
	}
	for _, name := range []string{"留到几点", "一直留着"} {
		if err := tt.Click(name); err != nil {
			t.Fatal(err)
		}
		tt.Advance(time.Second)
	}
	if len(a.keep.Machines) != 0 || !tt.HasText("只提醒，不会释放") {
		t.Fatal("a look at the panels is not a choice")
	}
}

func TestHoldingAMachineAndGoingBack(t *testing.T) {
	a := fakeApp(t)
	a.page = "connection"
	tt := show(t, a, 1100, 900)
	me := a.machine()
	a.setKeep(keepChoice{Mode: keepHold, Cap: 150})
	tt.Frame()
	tt.Advance(time.Second)
	if c := a.keep.Machines[me]; c.Mode != keepHold || !tt.HasText("这台：一直留着，直到你释放；再花满 150 CU 时提醒") {
		t.Fatalf("held: %+v, %q", c, tt.Texts())
	}
	if text, _ := a.keepLine(); !strings.Contains(text, "一直留着") {
		t.Errorf("the bill says %q", text)
	}
	if str(a.set.Load(), "idleTimeoutMinutes", "") != "" || a.idleMin != 30 {
		t.Error("holding one machine must not become the default of the next")
	}
	a.acct.Endpoint = "another"
	a.status.IdleTimeoutMin = 30
	if a.kept().Mode != keepIdle {
		t.Error("another machine starts over")
	}
	a.acct.Active, a.acct.Endpoint, a.connected = 0, "", false
	a.setKeep(keepChoice{Mode: keepUntil, Until: a.now().Add(2 * time.Hour)})
	if a.keep.Next.Mode != keepUntil || a.kept().Mode != keepUntil {
		t.Error("without a machine the choice is for the next")
	}
}

func TestIdleCountdownWaitsForTheServerToConfirmThePolicy(t *testing.T) {
	a := fakeApp(t)
	a.keep.Machines[a.machine()] = keepChoice{Mode: keepIdle, Minutes: 60}
	text, f := a.keepLine()
	if !strings.Contains(text, "待同步") || f >= 0 || !strings.Contains(a.trayState().text, "待同步") {
		t.Errorf("the old half-hour clock was shown for the new hour: %q %s", text, a.trayState().text)
	}
	if s := a.agentStatus(); s.Machine.IdleLeft != 0 || s.settled() {
		t.Errorf("agent was told the old countdown applied: %+v", s.Machine)
	}
	a.status.IdleTimeoutMin, a.status.IdleRemaining = 60, 3500
	if text, f = a.keepLine(); strings.Contains(text, "待同步") || f <= 0 || !a.agentStatus().settled() || a.agentStatus().Machine.IdleLeft <= 3400 {
		t.Errorf("the new policy never took effect: %s", text)
	}
}

func TestTheLastOfTwoQuickChoicesStands(t *testing.T) {
	a := fakeApp(t)
	me := a.machine()
	a.setKeep(keepChoice{Mode: keepIdle, Minutes: 30})
	first := a.keepBusy && a.keepWant == nil
	a.setKeep(keepChoice{Mode: keepHold})
	if !first || a.keepWant == nil || a.keepWant.args[1] != keepHold {
		t.Fatalf("the second choice waits for its turn: busy %v, next %+v", a.keepBusy, a.keepWant)
	}
	a.keepDone(keepOrder{endpoint: me}, nil, "")
	if !a.keepBusy || a.keepWant != nil || a.keep.Machines[me].Mode != keepHold {
		t.Error("it is written next, and the screen does not fall back meanwhile")
	}
	a.keepDone(keepOrder{endpoint: me}, nil, "")
	if a.keepBusy {
		t.Error("done")
	}
}

func TestAChoiceDuringAWakeIsForTheMachineItGot(t *testing.T) {
	a := fakeApp(t)
	stateIdle(a)
	a.acct.Endpoint = ""
	a.waking = true
	a.gotMachine(`{"endpoint": "gpu-new", "accel": "G4"}`)
	a.setKeep(keepChoice{Mode: keepHold})
	if a.keep.Machines["gpu-new"].Mode != keepHold || a.keep.Next.known() || a.acct.Active != 1 {
		t.Errorf("chosen for %+v", a.keep)
	}
}

func TestBeforeTheAccountIsReadTheMachineIsTheKeepers(t *testing.T) {
	a := fakeApp(t)
	a.acct = Account{}
	a.keeper = Keeper{Alive: true, Endpoint: "gpu-x"}
	a.keep.Machines["gpu-x"] = keepChoice{Mode: keepHold}
	if text, _ := a.keepLine(); a.kept().Mode != keepHold || strings.Contains(text, "下一台") {
		t.Errorf("the bill says %q", text)
	}
	a.keeper = Keeper{}
	a.setKeep(keepChoice{Mode: keepHold})
	if a.keep.Next.known() {
		t.Error("with a server that answers, a choice is never quietly the next machine's")
	}
}

func TestAReleaseOnceTurnedOffIsNotTheDefault(t *testing.T) {
	dir := t.TempDir()
	settings := filepath.Join(dir, "settings.json")
	_ = os.WriteFile(settings, []byte(`{"idleTimeoutMinutes": 0}`), 0o644)
	a := newApp(Paths{ConfigDir: dir, Settings: settings})
	if c := a.kept(); c.Mode != keepIdle || c.Minutes != 30 {
		t.Errorf("the next machine starts with %+v", c)
	}
}

func TestRemindersArePassedOnOnceAndAskOnTheDashboard(t *testing.T) {
	a := fakeApp(t)
	tt := show(t, a, 1100, 800)
	me := a.machine()
	at := a.now()
	all := []reminder{{ID: 5, At: at.Add(-3 * time.Hour), Endpoint: me, Kind: "unused", Title: "旧的"},
		{ID: 6, At: at, Endpoint: "gone", Kind: "cap", Title: "别的机器"}, {ID: 7, At: at, Endpoint: me, Kind: "cap", Title: "已超过你设的提醒线", Body: "已花 163 CU"}}
	a.passOn(all)
	a.passOn(all)
	said := strings.Join(a.logs, "\n")
	if strings.Contains(said, "旧的") || strings.Count(said, "已超过你设的提醒线") != 1 || a.remindSeen != 7 {
		t.Errorf("passed on: %q, seen %d", said, a.remindSeen)
	}
	tt.Frame()
	tt.Advance(time.Second)
	if !tt.HasText("已超过你设的提醒线") {
		t.Fatal("the dashboard asks what to do about it")
	}
	if err := tt.Click("继续留着"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if tt.HasText("已超过你设的提醒线") || a.releasing {
		t.Error("answered: it goes, and nothing is released")
	}
}

func TestLeavingAsksWhileItBills(t *testing.T) {
	a := fakeApp(t)
	tt := show(t, a, 1100, 800)
	a.quit()
	tt.Frame()
	tt.Advance(time.Second)
	if a.left || !tt.HasText("GPU 还在计费，确定退出？") {
		t.Fatal("a machine that bills is mentioned first")
	}
	if err := tt.Click("留着，只退出"); err != nil || !a.left || a.releasing {
		t.Errorf("leaving keeps it: %v, left %v, releasing %v", err, a.left, a.releasing)
	}
	a.left = false
	a.leaveAfterRelease = true
	a.finishRelease(map[string]any{"error": "网络"}, nil)
	if a.left || a.leaveAfterRelease {
		t.Error("a release that failed must not close the console on a machine that bills")
	}
	a.leaveAfterRelease = true
	a.finishRelease(map[string]any{"active_assignments": 0.0}, nil)
	if !a.left {
		t.Error("released, then left")
	}
	a.left = false
	a.quit()
	if !a.left {
		t.Error("with nothing billing there is nothing to ask")
	}
}

func TestLeavingDuringAllocationExplainsThePendingCharge(t *testing.T) {
	a := fakeApp(t)
	stateWaking(a)
	tt := show(t, a, 1100, 800)
	a.quit()
	tt.Frame()
	tt.Advance(time.Second)
	if a.left || !hasTextPart(tt, "分到机器后") {
		t.Error("a detached wake could start billing after a silent exit")
	}
}

func TestRedeployingNeverAsksForAnotherGPU(t *testing.T) {
	a := fakeApp(t)
	a.gpu = "A100" // chosen for the next machine
	a.wake()
	if said := strings.Join(a.logs, "\n"); !strings.Contains(said, "Colab G4 ") || strings.Contains(said, "A100") {
		t.Errorf("the machine held is a G4 and would be given back for another: %q", said)
	}
	b := fakeApp(t)
	stateIdle(b)
	b.gpu = "A100"
	b.wake()
	if said := strings.Join(b.logs, "\n"); !strings.Contains(said, "A100") {
		t.Errorf("a new machine is of the type chosen: %q", said)
	}
}

func TestAnOlderServerIsOfferedAnUpdate(t *testing.T) {
	a := fakeApp(t)
	a.page = "connection"
	a.status.ServerVersion, a.serverHere = "1.3.0", "1.3.0"
	tt := show(t, a, 1100, 900)
	if tt.HasText("更新后端") {
		t.Error("nothing to update")
	}
	a.status.ServerVersion = "1.2.0"
	tt.Frame()
	tt.Advance(time.Second)
	if !tt.HasText("更新后端") || !tt.HasText("后端是 1.2.0") {
		t.Error("the older server must be named")
	}
	if v := serverVersionHere(Paths{AppDir: ".."}); v == "" {
		t.Error("the server's own version must be found in its source")
	}
}

func TestTheTrayMarksAMachineHeld(t *testing.T) {
	marked := heldIcon(trayIcon)
	plain, err1 := png.Decode(bytes.NewReader(trayIcon))
	held, err2 := png.Decode(bytes.NewReader(marked))
	if err1 != nil || err2 != nil || plain.Bounds() != held.Bounds() || bytes.Equal(trayIcon, marked) {
		t.Fatalf("the marked icon: %v, %v", err1, err2)
	}
	if got := heldIcon([]byte("x")); string(got) != "x" {
		t.Error("an icon that cannot be read stays as it is")
	}
}

func TestAKeeperIsToldFromAnotherProgramWithItsNumber(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keeper.json")
	write := func(started time.Time) Keeper {
		b, _ := json.Marshal(map[string]any{"pid": os.Getpid(), "started": started.Unix(), "exit_reason": "", "rev": 2})
		_ = os.WriteFile(path, b, 0o644)
		return readKeeper(path)
	}
	began := pidStarted(os.Getpid())
	if began.IsZero() {
		t.Skip("not known on this system")
	}
	if k := write(began); !k.Alive || k.Rev != 2 {
		t.Errorf("the keeper itself: %+v", k)
	}
	if write(began.Add(-24 * time.Hour)).Alive {
		t.Error("a program started a day later is not the keeper")
	}
}

// TestKeepPictures writes the states as pictures. SNAP_DIR=... go test -run KeepPictures
func TestKeepPictures(t *testing.T) {
	dir := os.Getenv("SNAP_DIR")
	if dir == "" {
		t.Skip("set SNAP_DIR to write the pictures")
	}
	_ = os.WriteFile(filepath.Join(dir, "tray_held.png"), heldIcon(trayIcon), 0o644)
	for _, theme := range []string{"dark", "light"} {
		a := fakeApp(t)
		a.themeName, a.page = theme, "connection"
		a.serverHere, a.status.ServerVersion = "1.3.0", "1.2.0"
		tt := show(t, a, 1200, 1000)
		snap := func(name string) {
			tt.Frame()
			tt.Advance(1500 * time.Millisecond)
			f, err := os.Create(filepath.Join(dir, "keep_"+name+"_"+theme+".png"))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if err := png.Encode(f, tt.Image()); err != nil {
				t.Fatal(err)
			}
		}
		snap("idle")
		_ = tt.Click("留到几点")
		snap("until")
		a.setKeep(keepChoice{Mode: keepHold, Cap: 150})
		snap("hold")
		a.page = "dashboard"
		a.reminder = reminder{ID: 1, Endpoint: a.machine(), Kind: "cap", Title: "已超过你设的 150 CU 提醒线",
			Body: "这台 GPU 已花 163 CU，每小时约 12.3 CU。它不会自动释放，不用了请打开 Colab-yoga 点「释放」。"}
		snap("reminder")
		a.askQuit.Set(true)
		snap("quit")
	}
}

// Enter releases a machine that would go by itself anyway. It does not stop one kept on purpose, nor
// what else the account runs.
func TestLeavingReleasesByDefaultOnlyWhatIsPlainlyOurs(t *testing.T) {
	const ours, all = "GPU 还在计费，确定退出？", "还有 Colab 实例在运行，确定退出？"
	for _, tc := range []struct {
		name string
		set  func(*App)
		want string
	}{
		{"one machine, idle time", func(a *App) {}, ours},
		{"another beside it", func(a *App) { a.acct.Active = 2 }, all},
		{"kept until released", func(a *App) { a.setKeep(keepChoice{Mode: keepHold}) }, all},
		{"not one of ours", func(a *App) { a.connected = false }, all},
	} {
		a := fakeApp(t)
		tc.set(a)
		tt := show(t, a, 1100, 800)
		a.quit()
		tt.Frame()
		tt.Advance(time.Second)
		if !tt.HasText(tc.want) {
			t.Errorf("%s: %q", tc.name, tt.Texts())
		}
	}
}

func TestAFreeNotebookDoesNotBill(t *testing.T) {
	a := fakeApp(t)
	stateIdle(a)
	a.acct.Active, a.acct.Burn, a.acct.Accel = 1, 0, "T4"
	tt := show(t, a, 1440, 900)
	if !tt.HasText("未计费") || tt.HasText("计费中") {
		t.Errorf("%q", tt.Texts())
	}
}

// Of the idle times the one in use is the one that is lit, not a grayed one.
func TestTheIdleTimeInUseIsLit(t *testing.T) {
	a := fakeApp(t)
	a.page = "connection"
	a.setKeep(keepChoice{Mode: keepIdle, Minutes: 30})
	tt := show(t, a, 1440, 1200)
	lit := func(name string) bool {
		tt.Frame()
		tt.Advance(time.Second)
		r, ok := tt.Find(name)
		if !ok {
			t.Fatalf("no %q", name)
		}
		return tt.Image().RGBAAt(int(r.X)+8, int(r.Y+r.H/2)).R == darkPalette.Hover.R
	}
	if !lit("闲置 30 分钟") || lit("闲置 60 分钟") {
		t.Error("30 minutes are in use")
	}
	if err := tt.Click("闲置 60 分钟"); err != nil {
		t.Fatal(err)
	}
	if lit("闲置 30 分钟") || !lit("闲置 60 分钟") {
		t.Error("60 minutes were chosen")
	}
}
