package main

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func longLog(n int) []string {
	var lines []string
	for i := range n {
		lines = append(lines, fmt.Sprintf("12:00:%02d 第 %d 行", i%60, i))
	}
	return lines
}

// inside reports whether what label names shows whole within the window's height.
func inside(tt *window, label string, h float32) bool {
	r, ok := tt.Find(label)
	return ok && r.H > 0 && r.Y >= 0 && r.Y+r.H <= h
}

func TestLogOpensAtItsLatestLineAndHoldsStill(t *testing.T) {
	const back = "回到最新：本机"
	a := fakeApp(t)
	a.logs, a.serverLog = longLog(80), nil
	tt := show(t, a, 1440, 900)
	a.logsOpen = true
	tt.Frame()
	tt.Advance(2 * time.Second)
	if !inside(tt, "12:00:19 第 79 行", 900) {
		t.Fatal("it does not open at the latest line")
	}
	if _, ok := tt.Find(back); ok {
		t.Error("offers a way back from where it is")
	}
	add := func(line string) {
		a.logs = append(a.logs, line)
		tt.Frame()
		tt.Advance(time.Second)
	}
	add("新的一行")
	if !inside(tt, "新的一行", 900) {
		t.Error("a new line is out of view")
	}
	r, _ := tt.Find("新的一行")
	tt.Scroll(ui.Point{X: r.X + 10, Y: r.Y - 100}, 0, -600)
	tt.Advance(time.Second)
	add("读着旧的时来的")
	if inside(tt, "读着旧的时来的", 880) {
		t.Error("it pulled the reader down")
	}
	if err := tt.Click(back); err != nil {
		t.Fatal(err)
	}
	tt.Advance(2 * time.Second)
	if !inside(tt, "读着旧的时来的", 900) {
		t.Error("the way back does not lead to the latest line")
	}
}

// TestLogLeavesThePageItsRoom: at the smallest window the rail makes way for the log, and
// comes back with nothing changed; where there is room for all three it stays.
func TestLogLeavesThePageItsRoom(t *testing.T) {
	for _, tc := range []struct {
		w     int
		tucks bool
	}{{1000, true}, {1024, true}, {1440, false}} {
		a := fakeApp(t)
		tt := show(t, a, tc.w, 760)
		tt.Advance(time.Second)
		was, _ := tt.Find("管理模型")
		a.logsOpen = true
		tt.Frame()
		tt.Advance(3 * time.Second)
		if r, ok := tt.Find("管理模型"); (!ok || r.X+r.W <= 0 || r.W == 0) != tc.tucks {
			t.Errorf("%d: the rail is at %+v (%v)", tc.w, r, ok)
		}
		if r, ok := tt.Find("卸载"); !ok || r.X < 0 || r.X+r.W > float32(tc.w)-logWidth {
			t.Errorf("%d: the card runs under the log: %+v (%v)", tc.w, r, ok)
		}
		if tt.moving() {
			t.Errorf("%d: it does not come to rest", tc.w)
		}
		a.logsOpen = false
		tt.Frame()
		tt.Advance(3 * time.Second)
		if r, ok := tt.Find("管理模型"); !ok || r != was {
			t.Errorf("%d: the rail came back at %+v, was %+v", tc.w, r, was)
		}
	}
}

func TestEveryModelCanBeReachedInThePicker(t *testing.T) {
	a := fakeApp(t)
	stateNoModel(a)
	m := a.catalog[0]
	a.catalog = nil
	for i := range 30 {
		x := m
		x.ID, x.Name = fmt.Sprint("m", i), fmt.Sprintf("Model-%02d", i)
		x.Base = x.ID
		a.catalog = append(a.catalog, x)
	}
	tt := show(t, a, 1000, 660)
	if err := tt.Click("加载模型"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	r, _ := tt.Find("选择 Model-02")
	tt.Scroll(ui.Point{X: r.X + 20, Y: r.Y + 10}, 0, 5000)
	tt.Advance(time.Second)
	if !inside(tt, "选择 Model-29", 660) {
		r, ok := tt.Find("选择 Model-29")
		t.Errorf("the last model is out of reach: %+v (%v)", r, ok)
	}
	if !hasTextPart(tt, "再点一次顶栏的按钮") {
		t.Error("the hint went with the list")
	}
}

// TestTroubleMovesNothing: waiting and failing take the place of the hint.
func TestTroubleMovesNothing(t *testing.T) {
	a := fakeApp(t)
	tt := show(t, a, 1100, 760)
	a.add.open.Set(true)
	tt.Frame()
	tt.Advance(time.Second)
	was, ok := tt.Find("关闭")
	if !ok || !hasTextPart(tt, "加载时才下载到 G4") {
		t.Fatalf("no hint; texts %q", tt.Texts())
	}
	for _, set := range []func(){
		func() { a.add.busy = "remove" },
		func() { a.add.busy, a.add.err = "", strings.Repeat("没有完成，再试一次。", 7) },
	} {
		set()
		tt.Frame()
		tt.Advance(2 * time.Second)
		if r, _ := tt.Find("关闭"); r != was {
			t.Errorf("moved from %+v to %+v", was, r)
		}
	}
	if !hasTextPart(tt, "没有完成，再试一次。") {
		t.Error("does not say what went wrong")
	}
}

// TestSlowWorkIsHeardOfWhenDone: a load takes minutes; whoever left the window is told.
func TestSlowWorkIsHeardOfWhenDone(t *testing.T) {
	a := fakeApp(t)
	st := *a.status
	a.switching = st.LLM.ModelID
	a.applyStatus(&st)
	if !strings.Contains(a.notice, "已就绪") || a.logsAlert {
		t.Errorf("notice %q, alert %v", a.notice, a.logsAlert)
	}
}

func TestUnsavedAddressSaysSo(t *testing.T) {
	a := fakeApp(t)
	a.page = "connection"
	if err := os.WriteFile(a.paths.Settings, []byte("{half"), 0o600); err != nil {
		t.Fatal(err)
	}
	tt := show(t, a, 1440, 1400)
	a.saveAccessURLs()
	tt.Frame()
	tt.Advance(time.Second)
	if a.tsErr == "" || !hasTextPart(tt, "没有保存，重启后会丢") || strings.Contains(a.toast, "已保存") {
		t.Errorf("err %q, toast %q", a.tsErr, a.toast)
	}
	if err := os.WriteFile(a.paths.Settings, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	a.saveAccessURLs()
	if a.tsErr != "" {
		t.Error("still there after it was saved")
	}
}
