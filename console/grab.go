package main

// Grabbing a GPU: when Colab has no machine of the wanted type, the bridge asks again until
// it has and then deploys as any wake does. A wake in flight with App.grab set is still asking;
// once a machine came, grab is nil and the rest is an ordinary wake.
//
// It is a process of its own (grab_start), which goes on while the console restarts, is replaced or
// closed. It writes what it has to say to a file, each line behind its time. The console follows the
// file, and one that opens, or that finds a grab somebody else started, reads it from the first line.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
)

// grabStopped is the bridge's word for a grab stopped with nothing left behind.
const grabStopped = "已停止抢机器"

// grabRun is a grab that has no machine yet.
type grabRun struct {
	gpu      string
	tries    int       // requests Colab refused so far
	reason   string    // why it refused the last one
	asked    time.Time // when the request in flight set out, or the next will
	id       string    // of the process, once it runs
	stopping bool      // asked to stop; the request in flight still has to come back
	then     func()    // what waits for the grab to be over
}

// grabOff says why a grab cannot start now, or "" when it can.
func (a *App) grabOff() string {
	switch {
	case a.waking:
		return "正在唤醒或抢机器"
	case a.wakeOff() != "":
		return a.wakeOff()
	case a.acct.Active > 0:
		return "已经有一台实例在计费；要换型号，先释放再抢"
	}
	return ""
}

func (a *App) startGrab() {
	if a.grabOff() != "" {
		return
	}
	a.wakeErr = ""
	a.startWake(&grabRun{gpu: a.gpu, asked: a.now()})
}

// stopGrab asks the bridge to stop, which gives back a machine that comes at the last
// moment. It is not killed: killed right after Colab said yes, it would leave that machine
// billing.
func (a *App) stopGrab() {
	g := a.grab
	if g == nil || g.stopping {
		return
	}
	g.stopping = true
	a.logf("正在停止抢 %s…", g.gpu)
	a.tellGrab(g)
}

// tellGrab tells the process of a grab that is to stop, once it is known.
func (a *App) tellGrab(g *grabRun) {
	if !g.stopping || g.id == "" {
		return // told as it starts (startedGrab)
	}
	if err := os.WriteFile(beside(a.paths.Grab, ".stop"), []byte(g.id), 0o600); err != nil {
		a.logf("没能停止抢机器：%v", err)
		g.stopping = false
	}
}

func beside(path, ext string) string { return strings.TrimSuffix(path, ".json") + ext }

// grabFile is what the process of a grab says of itself.
type grabFile struct {
	ID      string  `json:"id"`
	PID     int     `json:"pid"`
	Started float64 `json:"started"`
	GPU     string  `json:"gpu"`
	Ended   float64 `json:"ended"`
	Exit    int     `json:"exit"`
}

func readGrab(path string) (f grabFile) {
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &f)
	}
	return f
}

// runs: it is under way. After a restart of the PC its number may be another program's.
func (f grabFile) runs() bool {
	if f.ID == "" || f.Ended > 0 || !pidAlive(f.PID) {
		return false
	}
	began := pidStarted(f.PID)
	return began.IsZero() || began.Sub(unixTime(f.Started)).Abs() < 2*time.Minute
}

// startedGrab starts the process of a grab, or joins the one that runs, and follows it.
func (a *App) startedGrab(g *grabRun, args []string, on func(time.Time, string)) error {
	m, err := a.bridge.RunJSON(40*time.Second, args...)
	if err != nil {
		return err
	}
	id := str(m, "id", "")
	if ok, _ := m["ok"].(bool); !ok || id == "" {
		return errors.New(str(m, "error", "抢机进程没有启动"))
	}
	a.onMain(func() { g.id = id; a.tellGrab(g) })
	return followGrab(a.paths.Grab, id, on)
}

// joinGrab shows a grab that runs, or that ended since the console was last open.
func (a *App) joinGrab(f grabFile) {
	if f.ID == "" || f.ID == a.grabSeen || a.waking || a.disableBackground {
		return
	}
	if f.Ended > 0 && a.now().Sub(unixTime(f.Ended)) > time.Hour {
		a.grabSeen = f.ID // long over: what came of it shows in the account
		return
	}
	started := unixTime(f.Started)
	a.waking, a.redeploying, a.wakeAt, a.wakeStage, a.wakeLine, a.wakeErr = true, false, started, 0, "", ""
	a.wakeGPU, a.grab = f.GPU, &grabRun{gpu: f.GPU, id: f.ID, asked: started}
	a.followWake(f.GPU, a.grab, func(on func(time.Time, string)) error { return followGrab(a.paths.Grab, f.ID, on) })
}

// followGrab hands on what a grab has written and goes on to write, to its end.
func followGrab(path, id string, on func(time.Time, string)) error {
	read := 0
	more := func() {
		b, err := os.ReadFile(beside(path, ".log"))
		if err != nil || len(b) <= read {
			return
		}
		whole := bytes.LastIndexByte(b, '\n') + 1 // the last line may still be on its way
		for l := range strings.Lines(string(b[read:max(whole, read)])) {
			at, line, _ := strings.Cut(strings.TrimSpace(l), "\t")
			if s, err := strconv.ParseFloat(at, 64); err == nil && line != "" {
				on(unixTime(s), line)
			}
		}
		read = max(whole, read)
	}
	for {
		f := readGrab(path) // before the lines: those of an end are there when it is
		if f.ID != id {
			return errors.New("另一次抢机器接替了它")
		}
		runs := f.runs()
		more()
		switch {
		case f.Ended > 0 && f.Exit != 0:
			return fmt.Errorf("grab exited: %d", f.Exit)
		case f.Ended > 0:
			return nil
		case !runs:
			return errors.New("抢机进程中途停了（比如电脑重启过）。要接着抢，再点一次「一直抢」")
		}
		time.Sleep(400 * time.Millisecond)
	}
}

// noteGrab takes in one refusal the bridge reports, from then.
func (a *App) noteGrab(at time.Time, line string) {
	var r struct {
		Attempt int     `json:"attempt"`
		Next    float64 `json:"next_s"`
		Reason  string  `json:"reason"`
	}
	if a.grab == nil || json.Unmarshal([]byte(strings.TrimPrefix(line, "WAKE_GRAB:")), &r) != nil {
		return
	}
	a.grab.tries, a.grab.reason = r.Attempt, r.Reason
	a.grab.asked = at.Add(time.Duration(r.Next * float64(time.Second)))
	if r.Attempt == 1 || r.Attempt%20 == 0 { // hours of refusals would push all else out of the log
		a.logf("抢 %s：第 %d 次没抢到（%s）", a.grab.gpu, r.Attempt, r.Reason)
	}
	a.updateTray()
}

// grabbed: Colab gave the machine, and billing began.
func (a *App) grabbed() {
	g := a.grab
	if g.stopping && (a.wakeStage < 2 || g.then != nil) {
		return // it goes back at once; if deployment began before the stop was heard, it stays
	}
	a.grab = nil
	a.grabs++
	a.notify("抢到 "+g.gpu+" 了", "已开始计费，正在部署服务端。")
	a.updateTray()
}

// grabTitle and grabLine are what the model card says of a grab; grabStatus is the top bar's.
func (g *grabRun) grabTitle() string { return "正在抢 " + g.gpu }

func (g *grabRun) grabLine(now time.Time) string {
	switch {
	case g.stopping:
		return "正在停止：等 Colab 回完这一次申请，最多 45 秒。"
	case g.tries == 0:
		return "正在向 Colab 申请。没有空闲机器时，它约半分钟才回话。"
	}
	if wait := g.asked.Sub(now); wait > 3*time.Second {
		return fmt.Sprintf("第 %d 次没抢到：%s。%s 后再申请。", g.tries, g.reason, mmss(math.Ceil(wait.Seconds())))
	}
	return fmt.Sprintf("第 %d 次没抢到：%s。已接着申请。", g.tries, g.reason)
}

func (g *grabRun) grabStatus() string {
	switch {
	case g.stopping:
		return "正在停止抢机器…"
	case g.tries == 0:
		return g.grabTitle() + "…"
	}
	return fmt.Sprintf("%s · %d 次", g.grabTitle(), g.tries)
}

const grabHint = "抢到就自动部署并开始计费。可以关掉窗口，托盘里会继续抢；退出程序就停。最多抢 6 小时。"

// grabButton starts a grab of the remembered GPU.
func (a *App) grabButton(name func() string, attrs ...s.Attr) {
	a.button(a.follow(name), button{off: a.grabOff, do: a.startGrab, tip: is("没有空闲机器时一直申请，直到分到为止。" + grabHint)}, attrs...)
}

// stopGrabButton ends it. It stands in the top bar where the wake button was.
func (a *App) stopGrabButton(attrs ...s.Attr) {
	a.button(a.follow(func() string {
		if a.grab != nil && a.grab.stopping {
			return "正在停止…"
		}
		return "停止抢"
	}), button{look: is(warn), do: a.stopGrab, off: func() string {
		if a.grab != nil && a.grab.stopping {
			return a.grab.grabLine(a.now())
		}
		return ""
	}, tip: is("停止抢机器。这一刻刚好抢到的也会退回，不会留下计费")}, attrs...)
}
