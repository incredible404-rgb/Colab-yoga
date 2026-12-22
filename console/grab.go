package main

// Grabbing a GPU: when Colab has no machine of the wanted type, the bridge asks again until
// it has (wake --grab) and then deploys as any wake does. A wake in flight with App.grab set
// is still asking; once a machine came, grab is nil and the rest is an ordinary wake.

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
)

// grabLimit is past the bridge's own limit of 6 hours: a bridge that hangs is ended.
const grabLimit = 7 * time.Hour

// grabStopped is the bridge's word for a grab stopped with nothing left behind.
const grabStopped = "已停止抢机器"

// grabRun is a grab that has no machine yet.
type grabRun struct {
	gpu      string
	tries    int            // requests Colab refused so far
	reason   string         // why it refused the last one
	asked    time.Time      // when the request in flight set out
	next     int            // seconds until the next, when Colab wants them slower
	stdin    io.WriteCloser // the bridge listens here for cancel
	stopping bool           // asked to stop; the request in flight still has to come back
	then     func()         // what waits for the grab to be over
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
	g.cancel()
}

// cancel tells the bridge, once it runs, that the grab is to stop.
func (g *grabRun) cancel() {
	if g.stdin == nil {
		return // told as the bridge starts (bridgeStarted)
	}
	in := g.stdin
	go func() {
		_, _ = io.WriteString(in, "cancel\n")
		_ = in.Close()
	}()
}

// bridgeStarted takes the pipe to the bridge of a grab.
func (g *grabRun) bridgeStarted(in io.WriteCloser) {
	g.stdin = in
	if g.stopping {
		g.cancel()
	}
}

// noteGrab takes in one refusal the bridge reports.
func (a *App) noteGrab(line string) {
	var r struct {
		Attempt int     `json:"attempt"`
		Next    float64 `json:"next_s"`
		Reason  string  `json:"reason"`
	}
	if a.grab == nil || json.Unmarshal([]byte(strings.TrimPrefix(line, "WAKE_GRAB:")), &r) != nil {
		return
	}
	a.grab.tries, a.grab.reason, a.grab.next = r.Attempt, r.Reason, int(r.Next)
	a.grab.asked = a.now().Add(time.Duration(r.Next * float64(time.Second)))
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

func (g *grabRun) grabLine() string {
	switch {
	case g.stopping:
		return "正在停止：等 Colab 回完这一次申请，最多 45 秒。"
	case g.tries == 0:
		return "正在向 Colab 申请。没有空闲机器时，它约半分钟才回话。"
	}
	if g.next > 5 {
		return fmt.Sprintf("第 %d 次没抢到：%s。%d 秒后再申请。", g.tries, g.reason, g.next)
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
			return a.grab.grabLine()
		}
		return ""
	}, tip: is("停止抢机器。这一刻刚好抢到的也会退回，不会留下计费")}, attrs...)
}
