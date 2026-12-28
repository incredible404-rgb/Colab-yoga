package main

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// ─── A load that failed ───────────────────────────────────────────────────────

// loadFault is why the last load asked for here came to nothing. It stays on the model card until
// something loads, or it is dismissed: a notification is gone before someone looks back.
type loadFault struct {
	id, why        string
	fromID, before string // the model that served when it was asked for
}

func (a *App) failLoad(id, why string) {
	a.notify(a.modelName(id)+" 加载失败", why)
	a.fault.id, a.fault.why = id, why
	if a.fault.why == "" {
		a.fault.why = "服务端没有说明原因"
	}
}

func (a *App) loadFailed() bool { return a.fault.why != "" && a.connected && !a.loadingModel() }

// loadTrouble says what went wrong and what is left: the model from before, or a machine that bills
// with nothing on it.
func (a *App) loadTrouble() string {
	why := strings.TrimRight(a.fault.why, "。.") + "。"
	if _, _, online := a.servedModel(); online {
		text := a.modelName(a.fault.id) + " 没加载成：" + why
		if a.fault.before != "" {
			text += a.fault.before + " 还在运行。"
		}
		return text
	}
	if a.fault.before != "" {
		return why + a.fault.before + " 已停掉，GPU 仍在计费。"
	}
	return why + "GPU 仍在计费。"
}

func (a *App) loadFaultRows() {
	ui.Show(a.follow(a.loadFailed), func() {
		ui.Column().Style(s.Gap(10), liveMotion).Children(func() {
			words(a.follow(a.loadTrouble), 13, pal.Danger, s.Pretty(true))
			ui.Row().Style(s.Gap(8), s.Wrap(true)).Children(func() {
				a.button("重新加载", button{off: func() string {
					if a.modelByID(a.fault.id) == nil {
						return "这个模型已不在模型库里"
					}
					return a.loadOff()
				}, do: func() { a.switchTo(a.fault.id) }}, smallButton)
				a.button("查看日志", button{do: func() { a.logsOpen, a.logsAlert = true, false }}, smallButton)
				a.button("知道了", button{look: is(ghost), do: func() { a.fault = loadFault{} }}, smallButton)
			})
		})
	})
}

// ─── A release that failed ────────────────────────────────────────────────────

// failRelease notes a release that is not known to have gone through. The machine may bill on, so
// every page says so until one goes through or nothing is assigned any more.
func (a *App) failRelease(title, why string) {
	a.notify(title, why+"。")
	a.releaseErr = title + "：" + why + "。"
}

func (a *App) releaseBar() {
	ui.Show(a.follow(func() bool { return a.releaseErr != "" }), func() {
		ui.Row().Style(s.Gap(10), s.Align(s.Center), s.Wrap(true), s.Padding(12, 18), s.Radius(radiusControl), s.BorderWidth(1),
			s.Background(pal.Danger.Alpha(0.08)), s.BorderColor(pal.Danger.Alpha(0.45)), rowMotion).Children(func() {
			words(a.follow(func() string { return a.releaseErr }), 14, pal.Text, s.FontWeight(600), s.Pretty(true),
				s.Grow(1), s.Shrink(1), s.Basis(0), s.MinWidth(260))
			a.button("再释放一次", button{look: is(danger), do: func() { a.askRelease.Set(true) }}, smallButton)
			a.button("知道了", button{look: is(ghost), do: func() { a.releaseErr = "" }}, smallButton)
		})
	})
}

// ─── How long a load takes ────────────────────────────────────────────────────

// loadTook is how long a model took the last time, in seconds: on a machine that had to download it
// first, and on one that had loaded it before. On is the machine it was last loaded on.
type loadTook struct {
	First float64 `json:"first,omitempty"`
	Again float64 `json:"again,omitempty"`
	On    string  `json:"on,omitempty"`
}

func readLoadTimes(v any) map[string]loadTook {
	out := map[string]loadTook{}
	if b, err := json.Marshal(v); err == nil {
		_ = json.Unmarshal(b, &out)
	}
	if out == nil { // the key is not there
		out = map[string]loadTook{}
	}
	return out
}

// noteLoadTime remembers a load that went through. Hours are a computer that slept meanwhile.
func (a *App) noteLoadTime(id string, took time.Duration) {
	on := a.acct.Endpoint
	if on == "" || took < time.Second || took > 2*time.Hour {
		return
	}
	t := a.loadTimes[id]
	if t.On == on {
		t.Again = took.Seconds()
	} else {
		t.First, t.On = took.Seconds(), on
	}
	a.loadTimes[id] = t
	_ = a.set.Set(map[string]any{"loadTimes": a.loadTimes})
}

// lastLoad is how long id took the last time in the case at hand, 0 when that is not known.
func (a *App) lastLoad(id string) time.Duration {
	t := a.loadTimes[id]
	sec := t.First
	if t.On != "" && t.On == a.acct.Endpoint {
		sec = t.Again
	}
	return time.Duration(sec * float64(time.Second))
}

// loadTime says how long loading id is going to take.
func (a *App) loadTime(id string) string {
	if d := a.lastLoad(id); d > 0 {
		return "上次加载用了" + roughly(d)
	}
	return "下载并装载要几分钟"
}

func roughly(d time.Duration) string {
	if d < 90*time.Second {
		return fmt.Sprintf("约 %d 秒", max(10, int(math.Round(d.Seconds()/10))*10))
	}
	return fmt.Sprintf("约 %d 分钟", int(math.Round(d.Minutes())))
}

// loadWait is the line under a load asked for here: how long it may take, and that nobody has to sit
// and watch it.
func (a *App) loadWait(id string) string {
	last := a.lastLoad(id)
	if went := a.now().Sub(a.switchAt); last > 0 && !a.switchAt.IsZero() && went > last*3/2 && went > last+time.Minute {
		return "已经比上次（" + roughly(last) + "）久了，还在继续。加载好或失败都会通知你。"
	}
	return a.loadTime(id) + "。好了会通知你，可以先去忙。"
}
