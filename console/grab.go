package main

// Grabbing a GPU: when Colab has no machine of the wanted type, the bridge asks again until
// it has and then deploys as any wake does. A wake in flight with App.grab set is still asking;
// once a machine came, grab is nil and the rest is an ordinary wake.
//
// Wakes and grabs share a detached worker. Its timestamped lines let a console that
// opens halfway through a deployment pick up where the last one left off.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	gpu        string
	tries      int       // requests Colab refused so far
	reason     string    // why it refused the last one
	asked      time.Time // when the request in flight set out, or the next will
	id         string    // of the process, once it runs
	stopping   bool      // asked to stop; the request in flight still has to come back
	quitOnStop bool      // exit only after the request has reached this grab's stop file
	then       func()    // what waits for the grab to be over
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
	a.updateTray()
	a.logf("正在停止抢 %s…", g.gpu)
	a.tellGrab(g)
}

func (a *App) stopGrabAndLeave() {
	if a.grab == nil { // a machine may have arrived while the question was open
		a.quit()
		return
	}
	a.grab.quitOnStop = true
	if a.grab.stopping {
		a.tellGrab(a.grab)
	} else {
		a.stopGrab()
	}
}

// tellGrab tells the process of a grab that is to stop, once it is known.
func (a *App) tellGrab(g *grabRun) {
	if !g.stopping || g.id == "" {
		return // told as it starts (startedGrab)
	}
	if err := os.WriteFile(beside(a.paths.Grab, ".stop"), []byte(g.id), 0o600); err != nil {
		g.stopping, g.quitOnStop, g.then = false, false, nil
		a.updateTray()
		a.notify("没能停止抢机器", "请重试，抢到后仍会计费。"+shortErr(err))
		return
	}
	if g.quitOnStop {
		a.leave()
	}
}

func beside(path, ext string) string { return strings.TrimSuffix(path, ".json") + ext }

type wakeKind string

const (
	repeatedWake wakeKind = "grab"
	singleWake   wakeKind = "wake"
	redeployWake wakeKind = "redeploy"
)

// The file keeps its name so an update can still join an older grab.
type grabFile struct {
	ID       string   `json:"id"`
	Kind     wakeKind `json:"kind"`
	PID      int      `json:"pid"`
	Started  float64  `json:"started"`
	GPU      string   `json:"gpu"`
	Ended    float64  `json:"ended"`
	Exit     int      `json:"exit"`
	stopping bool
}

func readGrab(path string) (f grabFile) {
	b, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(b, &f) != nil {
		return grabFile{}
	}
	if f.Ended == 0 && (f.Kind == repeatedWake || f.Kind == "") {
		stop, err := os.ReadFile(beside(path, ".stop"))
		f.stopping = err == nil && string(stop) == f.ID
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

func (a *App) startWorker(g *grabRun, args []string) (string, error) {
	m, err := a.bridge.RunJSON(40*time.Second, args...)
	if err != nil {
		return "", err
	}
	id := str(m, "id", "")
	if ok, _ := m["ok"].(bool); !ok || id == "" {
		return "", errors.New(str(m, "error", "后台任务没有启动"))
	}
	a.apply(func() {
		a.wakeGPU = str(m, "gpu", a.wakeGPU)
		if g != nil {
			g.id, g.gpu = id, a.wakeGPU
			a.tellGrab(g)
		}
		a.updateTray()
	})
	return id, nil
}

// joinGrab shows a grab that runs, or that ended since the console was last open.
func (a *App) joinGrab(f grabFile) bool {
	if g := a.grab; g != nil && f.stopping && g.id == f.ID && !g.stopping {
		g.stopping = true
		a.updateTray()
		return true
	}
	if f.ID == "" || f.ID == a.grabSeen || a.waking || a.disableBackground {
		return false
	}
	if f.Ended > 0 && a.now().Sub(unixTime(f.Ended)) > time.Hour {
		a.grabSeen = f.ID // long over: what came of it shows in the account
		return false
	}
	started := unixTime(f.Started)
	switch f.Kind {
	case "", repeatedWake: // workers before wake_start only grabbed
		a.grab = &grabRun{gpu: f.GPU, id: f.ID, asked: started, stopping: f.stopping}
	case singleWake, redeployWake:
		a.grab = nil
	default:
		a.grabSeen = f.ID
		a.logf("后台任务类型无法识别，请更新管理台")
		return true
	}
	a.waking, a.redeploying, a.wakeAt, a.wakeStage, a.wakeLine, a.wakeErr = true, f.Kind == redeployWake, started, 0, "", ""
	a.wakeGPU = f.GPU
	a.followWake(f.ID, nil)
	return true
}

// followGrab hands on what a grab has written and goes on to write, to its end.
func followGrab(path, id string, on func(time.Time, string)) error {
	var read int64
	more := func() {
		f, err := os.Open(beside(path, ".log"))
		if err != nil {
			return
		}
		defer f.Close()
		if _, err := f.Seek(read, io.SeekStart); err != nil {
			return
		}
		b, _ := io.ReadAll(f)
		whole := bytes.LastIndexByte(b, '\n') + 1 // the last line may still be on its way
		read += int64(whole)
		// After hours away the last attempt has the count and next retry.
		// Delivering thousands of past refusals would tie up the UI thread.
		var retry string
		var when time.Time
		for l := range strings.Lines(string(b[:whole])) {
			at, line, _ := strings.Cut(strings.TrimSpace(l), "\t")
			s, err := strconv.ParseFloat(at, 64)
			if err != nil || line == "" {
				continue
			}
			if strings.HasPrefix(line, "WAKE_GRAB:") {
				when, retry = unixTime(s), line
				continue
			}
			if retry != "" {
				on(when, retry)
				retry = ""
			}
			on(unixTime(s), line)
		}
		if retry != "" {
			on(when, retry)
		}
	}
	for {
		f := readGrab(path) // before the lines: those of an end are there when it is
		if f.ID != id {
			return errors.New("后台任务已被替换，正在重新同步")
		}
		runs := f.runs()
		// The process can exit between reading its marker and checking its PID.
		// Its final marker, written before exit, wins over a dead PID.
		if f.Ended == 0 && !runs {
			if last := readGrab(path); last.ID == id && last.Ended > 0 {
				f = last
			}
		}
		more()
		switch {
		case f.Ended > 0 && f.Exit != 0:
			return fmt.Errorf("grab exited: %d", f.Exit)
		case f.Ended > 0:
			return nil
		case !runs:
			return errors.New("后台任务中途停了。请先刷新账号，确认是否有实例在计费，再决定重新部署或唤醒。")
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
	a.askQuitGrab.Set(false)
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

const grabHint = "抢到就自动部署并开始计费。关窗口或重启管理台会继续抢，退出时可选停止。最多抢 6 小时。"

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
	}, tip: is("停止申请，刚分到的机器会尝试退回。已经开始部署的实例请点「释放」。")}, attrs...)
}
