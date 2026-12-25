package main

import (
	"github.com/egoist/mygo"
	"strings"
	"testing"
	"time"
)

func TestTrayStatusAndReleaseChoices(t *testing.T) {
	a := fakeApp(t)
	now := a.now()
	a.now = func() time.Time { return now }
	first := a.trayState()
	if first.text != "计费中 10.05 CU/h · 闲置 26 分钟后释放" || first.idle != 30 {
		t.Fatalf("billing: %+v", first)
	}
	now = now.Add(59 * time.Second)
	if a.trayState() != first {
		t.Fatal("tray changed before the next minute")
	}
	now = now.Add(time.Second)
	if got := a.trayState().text; got != "计费中 10.05 CU/h · 闲置 25 分钟后释放" {
		t.Fatal(got)
	}
	a.keep.Machines[a.machine()] = keepChoice{Mode: keepHold}
	a.status.IdleTimeoutMin = 0 // the VM confirmed the hold
	if got := a.trayState(); got.text != "计费中 10.05 CU/h · 一直留着" || got.idle != 0 || !got.held {
		t.Fatal(got)
	}
	a.keep.Machines[a.machine()] = keepChoice{Mode: keepUntil, Until: time.Date(2026, 12, 24, 23, 30, 0, 0, time.Local)}
	if got := a.trayState().text; got != "计费中 10.05 CU/h · 留到 23:30" {
		t.Fatal(got)
	}

	stateIdle(a)
	idle := a.trayState()
	if idle.text != "不在计费 · 余额 2,795.70 CU" || a.trayTip(idle.text) != a.name()+" · "+idle.text {
		t.Fatal(idle)
	}
	m := a.newTrayMenu(idle)
	items := m.snapshot().Items()
	if !items[0].Disabled || items[0].Label != idle.text || items[1].Label != "留多久" {
		t.Fatal("missing disabled status or keep submenu")
	}
	sub := items[1].Submenu
	if len(sub) != 4 {
		t.Fatalf("%d choices", len(sub))
	}
	for i, want := range []string{"闲置 15 分钟", "闲置 30 分钟", "闲置 60 分钟", "更多…"} {
		if sub[i].Label != want || sub[i].Checked != (i == 1) || i < 3 && sub[i].Type != mygo.MenuItemCheckbox {
			t.Errorf("item %d: %+v", i, sub[i])
		}
	}
	sub[0].Click(sub[0], nil)
	if a.keep.Next.Minutes != 15 || a.trayState().idle != 15 || a.releasing {
		t.Fatal("tray choice must apply to the next machine")
	}
	a.acct.LoggedIn = false
	if got := a.trayState().text; got != "未绑定 Google 账号" {
		t.Fatal(got)
	}
	a.acct.LoggedIn = true
	a.wake()
	if got := a.trayState().text; got != "正在唤醒 G4" {
		t.Fatal(got)
	}
	stateGrabbing(a)
	if got := a.trayState().text; got != "正在抢 G4" {
		t.Fatal(got)
	}
}

func TestTrayDoesNotCallAnUnbilledNotebookPaid(t *testing.T) {
	a := fakeApp(t)
	stateIdle(a)
	a.acct.Active, a.acct.Accel = 1, "T4"
	if a.trayState().text == "计费中 0.00 CU/h · 闲置 30 分钟后释放" || !strings.Contains(a.trayState().text, "未计费") {
		t.Fatal(a.trayState().text)
	}
}
