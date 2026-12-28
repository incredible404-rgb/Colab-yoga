package main

// How long a machine is kept. The owner chooses, for one machine at a time: released once
// unused for so long, kept up to a time, or kept until they release it. The bridge's keeper
// carries that out from keep.json, with or without this console; here it is shown and
// changed, and what the keeper has to say about a machine that goes on billing is passed on.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	keepIdle  = "idle"
	keepUntil = "until"
	keepHold  = "hold"

	defaultCap     = "150"
	keeperRev      = 3 // the first keeper that records history (KEEPER_REV in the bridge)
	backgroundFlag = "--background"
)

// keepChoice is how long one machine is kept.
type keepChoice struct {
	Mode    string
	Minutes int       // idle
	Until   time.Time // until
	Cap     float64   // hold: CU after which to remind, 0 for none
	Before  float64   // hold: what the machine had cost when that was set
	SetAt   time.Time
}

func (c keepChoice) known() bool { return c.Mode != "" }

// The VM watches only idle time. The keeper handles deadlines and holds.
func (c keepChoice) vmMinutes() int {
	if c.Mode == keepIdle {
		return c.Minutes
	}
	return 0
}

type keepBook struct {
	Machines map[string]keepChoice
	Next     keepChoice // for the machine to come
}

func parseChoice(m map[string]any) keepChoice {
	at := func(key string) time.Time {
		if v := num(m, key, 0); v > 0 {
			return time.Unix(int64(v), 0)
		}
		return time.Time{}
	}
	c := keepChoice{Mode: str(m, "mode", ""), Minutes: int(num(m, "minutes", 0)), Until: at("until"),
		Cap: num(m, "cap_cu", 0), Before: num(m, "spent_before", 0), SetAt: at("set_at")}
	if c.Mode == keepIdle && c.Minutes > 0 || c.Mode == keepUntil && !c.Until.IsZero() || c.Mode == keepHold {
		return c
	}
	return keepChoice{}
}

func readKeep(path string) keepBook {
	book := keepBook{Machines: map[string]keepChoice{}}
	var doc struct {
		Machines map[string]map[string]any `json:"machines"`
		Next     map[string]any            `json:"next"`
	}
	b, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(b, &doc) != nil {
		return book
	}
	for endpoint, m := range doc.Machines {
		if c := parseChoice(m); c.known() {
			book.Machines[endpoint] = c
		}
	}
	book.Next = parseChoice(doc.Next)
	return book
}

// machine names the machine the account holds, "" when it holds none. Until the account has
// been read, a server that answers belongs to the one the keeper keeps.
func (a *App) machine() string {
	if a.acct.Active > 0 {
		return a.acct.Endpoint
	}
	if !a.acct.Known && a.connected && a.keeper.Alive {
		return a.keeper.Endpoint
	}
	return ""
}

// kept is how long the machine is kept, or the next one when there is none. A machine from
// before keep.json goes by what its server says.
func (a *App) kept() keepChoice {
	idle := keepChoice{Mode: keepIdle, Minutes: a.idleMin}
	if endpoint := a.machine(); endpoint != "" {
		if c := a.keep.Machines[endpoint]; c.known() {
			return c
		}
		if a.reporting() {
			if a.status.IdleTimeoutMin <= 0 {
				return keepChoice{Mode: keepHold}
			}
			return keepChoice{Mode: keepIdle, Minutes: int(a.status.IdleTimeoutMin)}
		}
		return idle
	}
	if a.keep.Next.known() {
		return a.keep.Next
	}
	return idle
}

// A local save survives a dropped connection. Until the VM agrees, its
// countdown belongs to the old choice. The keeper retries delivery.
func (a *App) keepPending() bool {
	endpoint := a.machine()
	c := a.keep.Machines[endpoint]
	return endpoint != "" && c.known() && (a.keepBusy || !a.reporting() || a.status.IdleTimeoutMin != float64(c.vmMinutes()))
}

// setKeep has the bridge write the choice down. The server is told at once as well: the
// keeper would, within half a minute.
func (a *App) setKeep(c keepChoice) {
	endpoint := a.machine()
	if endpoint == "" && (a.acct.Active > 0 || a.connected) {
		a.flash("还没读到这台机器的编号，稍等几秒再试")
		return
	}
	args := []string{"keep", c.Mode, "--endpoint=" + endpoint}
	minutes, said := c.vmMinutes(), ""
	switch c.Mode {
	case keepIdle:
		a.idleMin = c.Minutes
		_ = a.set.Set(map[string]any{"idleTimeoutMinutes": c.Minutes})
		args = append(args, "--minutes="+strconv.Itoa(c.Minutes))
		said = fmt.Sprintf("闲置 %d 分钟后释放", c.Minutes)
	case keepUntil:
		args = append(args, "--until="+strconv.FormatInt(c.Until.Unix(), 10))
		said = "留到" + dayTime(c.Until, a.now())
	case keepHold:
		if c.Cap > 0 {
			args = append(args, "--cap="+strconv.FormatFloat(c.Cap, 'f', -1, 64))
		}
		c.Before = a.ledger.Spent()
		said = "一直留着，直到你释放"
	}
	who := "这台机器"
	if endpoint == "" {
		who = "下一台机器"
		a.keep.Next = c
	} else {
		a.keep.Machines[endpoint] = c
	}
	a.reminder = reminder{}
	a.updateTray()
	// One at a time, and the last choice is the one that stands: made while another is being
	// written down, it follows as soon as that is.
	a.keepWant = &keepOrder{args, who, said, minutes, endpoint}
	if a.keepBusy {
		return
	}
	a.keepBusy = true
	a.nextKeep()
}

// keepOrder is a choice on its way to the bridge.
type keepOrder struct {
	args      []string
	who, said string
	minutes   int
	endpoint  string
}

func (a *App) nextKeep() {
	order := *a.keepWant
	a.keepWant = nil
	url, connected := a.serverURL, a.connected && order.endpoint != ""
	if a.disableBackground {
		return
	}
	go func() {
		m, err := a.bridge.RunJSON(60*time.Second, order.args...)
		why := str(m, "error", "")
		if err != nil {
			why = shortErr(err)
		}
		var st *Status
		if why == "" && connected {
			st, _ = a.server.Post(url, "/api/config_idle", map[string]any{"idle_timeout_minutes": order.minutes})
		}
		a.apply(func() {
			if url != a.serverURL {
				st = nil
			}
			a.keepDone(order, st, why)
		})
	}()
}

func (a *App) keepDone(order keepOrder, st *Status, why string) {
	if st != nil {
		a.applyControlStatus(st)
	}
	if a.keepWant != nil {
		a.nextKeep()
		return
	}
	a.keepBusy = false
	a.keep = readKeep(a.paths.Keep)
	if why != "" {
		a.notify("没设成留多久", why)
	} else if a.keepPending() {
		a.flash("已在本机保存，释放设置待同步。云端可能仍按原设置释放。")
		a.requestStatus()
	} else {
		a.flash(order.who + "：" + order.said)
	}
	a.updateTray()
}

// dayTime is a time of the coming days as people say it.
func dayTime(t, now time.Time) string {
	y, m, d := now.Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	switch day := t.Sub(today); {
	case day == 24*time.Hour:
		return "今晚 24:00"
	case day < 24*time.Hour:
		return "今天 " + t.Format("15:04")
	case day < 48*time.Hour:
		return "明天 " + t.Format("15:04")
	}
	return t.Format("1 月 2 日 15:04")
}

// nextClock is the next time a clock shows what was typed ("9", "9:30", "21：05").
func nextClock(text string, now time.Time) (time.Time, bool) {
	hour, minute, _ := strings.Cut(strings.ReplaceAll(strings.TrimSpace(text), "：", ":"), ":")
	h, err := strconv.Atoi(hour)
	m := 0
	if err == nil && minute != "" {
		m, err = strconv.Atoi(minute)
	}
	if err != nil || h < 0 || h > 24 || m < 0 || m > 59 || h == 24 && m != 0 {
		return time.Time{}, false
	}
	y, mo, d := now.Date()
	t := time.Date(y, mo, d, h, m, 0, 0, now.Location())
	if !t.After(now.Add(2 * time.Minute)) {
		t = time.Date(y, mo, d+1, h, m, 0, 0, now.Location())
	}
	return t, true
}

// ─── The card ────────────────────────────────────────────────────────────────

var keepOptions = []option{{name: "闲置就释放"}, {name: "留到几点"}, {name: "一直留着"}}
var keepModes = []string{keepIdle, keepUntil, keepHold}

func (a *App) keepCard() {
	card(2, "留多久", "GPU 留到什么时候由你定。只对一台机器有效，下一台重新从「闲置就释放」开始", nil, func() {
		view := ui.NewSignal(max(0, slices.Index(keepModes, a.kept().Mode))) // the mode looked at: nothing changes until a button below is pressed
		ui.Watch(a.follow(func() string { return a.kept().Mode }), func(mode, _ string) { view.Set(max(0, slices.Index(keepModes, mode))) })
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			a.dot(func() s.Color {
				if a.kept().Mode == keepHold {
					return pal.Warning
				}
				return pal.Success
			}, 7)
			words(a.timed(func() string {
				if a.machine() == "" {
					return "唤醒后：" + a.keepText()
				}
				return "这台：" + a.keepText()
			}), 13, pal.Text, s.FontWeight(600), s.FontFeatures("tnum"), s.Pretty(true)).ContentTransition(crossfade)
		})
		a.choice("留多久", keepOptions, view.Get, func(i int) { view.Set(i) })
		ui.DynamicOn(view.Get, func(i int) {
			ui.Column().Style(s.Gap(10), rowMotion).Children([]func(){a.keepIdlePanel, a.keepUntilPanel, a.keepHoldPanel}[i])
		})
	})
}

// keepText is the choice in a sentence.
func (a *App) keepText() string {
	text := a.keepChoiceText()
	if a.keepPending() {
		return text + " · 待同步，云端可能仍按原设置释放"
	}
	return text
}

func (a *App) keepChoiceText() string {
	c, now := a.kept(), a.now()
	switch c.Mode {
	case keepUntil:
		return fmt.Sprintf("留到%s，到点自动释放", dayTime(c.Until, now))
	case keepHold:
		if c.Cap > 0 {
			return fmt.Sprintf("一直留着，直到你释放；再花满 %.0f CU 时提醒", c.Cap)
		}
		return "一直留着，直到你释放"
	}
	return fmt.Sprintf("闲置 %d 分钟自动释放", c.Minutes)
}

var smallButton = s.Of(s.Padding(5, 14), s.FontSize(13))

func (a *App) keepIdlePanel() {
	words("从哪里来的对话都算在用。", 13, pal.Text3, s.Pretty(true))
	options := make([]option, len(idleChoices))
	for i, minutes := range idleChoices {
		options[i].name = fmt.Sprintf("闲置 %d 分钟", minutes)
	}
	a.choice("闲置多久", options, func() int {
		if c := a.kept(); c.Mode == keepIdle {
			return slices.Index(idleChoices, c.Minutes)
		}
		return -1 // it is kept in another way, and one of these would change that
	}, func(i int) { a.setKeep(keepChoice{Mode: keepIdle, Minutes: idleChoices[i]}) })
}

func (a *App) keepUntilPanel() {
	words("到点就释放，提前 30 分钟和 10 分钟各提醒一次，随时可以改。", 13, pal.Text3, s.Pretty(true))
	until := func(t time.Time) { a.setKeep(keepChoice{Mode: keepUntil, Until: t}) }
	ui.Row().Style(s.Gap(8), s.Wrap(true), s.Align(s.Center)).Children(func() {
		a.button("再留 2 小时", button{do: func() { until(a.now().Add(2 * time.Hour)) }}, smallButton)
		for _, p := range []struct{ name, clock string }{{"到晚上 12 点", "24:00"}, {"到早上 9 点", "9:00"}} {
			a.button(p.name, button{do: func() {
				t, _ := nextClock(p.clock, a.now())
				until(t)
			}}, smallButton)
		}
		set := func() {
			if t, ok := nextClock(a.untilText.Peek(), a.now()); ok {
				until(t)
			}
		}
		ui.TextInput(a.untilText).Placeholder("21:30").OnSubmit(a.on(set)).Style(field, s.Width(84)).Label("留到几点")
		a.button("设定", button{off: func() string {
			if _, ok := nextClock(a.untilText.Get(), a.now()); !ok {
				return "填一个钟点，比如 21:30"
			}
			return ""
		}, do: set}, smallButton)
	})
}

func (a *App) keepHoldPanel() {
	line := func() (float64, bool) {
		text := strings.TrimSpace(a.capText.Get())
		if text == "" {
			return 0, true
		}
		v, err := strconv.ParseFloat(text, 64)
		return v, err == nil && v > 0 && v <= 100_000
	}
	words("没有模型、长时间没人用、后端出错，都不会释放它。Colab 自己仍会在约 12 小时（Pro+ 最长约 24 小时）后收回。", 13, pal.Text3, s.Pretty(true))
	ui.Row().Style(s.Gap(8), s.Wrap(true), s.Align(s.Center)).Children(func() {
		words("再花满", 13, pal.Text2)
		ui.TextInput(a.capText).Placeholder("不提醒").Style(field, s.Width(84)).Label("提醒线")
		words("CU 时提醒我", 13, pal.Text2)
		a.button(a.follow(func() string {
			if a.kept().Mode == keepHold {
				return "更新提醒线"
			}
			return "一直留着"
		}), button{off: func() string {
			if _, ok := line(); !ok {
				return "提醒线填一个大于 0 的数，或者留空"
			}
			return ""
		}, do: func() {
			v, _ := line()
			a.setKeep(keepChoice{Mode: keepHold, Cap: v})
		}}, smallButton)
	})
	words(a.timed(func() string {
		v, ok := line()
		if !ok || v == 0 {
			return "不设提醒线也会提醒：1 小时没人用时说一声，之后越隔越久。"
		}
		text := "只提醒，不会释放。"
		if rate, _, _ := a.burnRate(a.now()); rate > 0 && a.machine() != "" {
			text = fmt.Sprintf("按现在每小时 %.1f CU，约到%s。", rate, dayTime(a.now().Add(time.Duration(v/rate*float64(time.Hour))), a.now())) + text
		}
		return text
	}), 13, pal.Warning, s.Pretty(true))
}

// ─── The bill card's line about it ───────────────────────────────────────────

// keepLine is what the bill says of the time left, and how far along it is (-1: no gauge).
func (a *App) keepLine() (string, float64) {
	c, now := a.kept(), a.now()
	if a.machine() == "" {
		return "唤醒后：" + a.keepText(), -1
	}
	if a.keepPending() {
		return a.keepText(), -1
	}
	switch c.Mode {
	case keepUntil:
		left := max(0, c.Until.Sub(now))
		whole := c.Until.Sub(c.SetAt)
		return fmt.Sprintf("留到%s，还有 %s", dayTime(c.Until, now), hms(left.Seconds())), min(1, left.Seconds()/max(1, whole.Seconds()))
	case keepHold:
		if c.Cap > 0 && a.ledger.Live(now) {
			used := max(0, a.ledger.Spent()-c.Before)
			return fmt.Sprintf("一直留着，直到你释放 · 提醒线 %.0f / %.0f CU", used, c.Cap), min(1, used/c.Cap)
		}
		return "一直留着，直到你释放，用完记得点「释放」", -1
	}
	if !a.reporting() || a.status.IdleTimeoutMin <= 0 {
		return a.keepText(), -1
	}
	rem := int(a.idleRemainingAt(now))
	return fmt.Sprintf("闲置 %d 分 %02d 秒后自动释放（有对话就重新计时）", rem/60, rem%60),
		a.idleRemainingAt(now) / (a.status.IdleTimeoutMin * 60)
}

// ─── Reminders ───────────────────────────────────────────────────────────────

// reminder is something the keeper has to say about a machine.
type reminder struct {
	ID                          int
	At                          time.Time
	Endpoint, Kind, Title, Body string
}

func readReminders(path string) []reminder {
	var doc struct {
		Items []struct {
			ID                          int
			At                          float64
			Endpoint, Kind, Title, Body string
		}
	}
	b, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(b, &doc) != nil {
		return nil
	}
	out := make([]reminder, len(doc.Items))
	for i, x := range doc.Items {
		out[i] = reminder{x.ID, time.Unix(int64(x.At), 0), x.Endpoint, x.Kind, x.Title, x.Body}
	}
	return out
}

// passOn notifies of the reminders not seen yet. One an hour old says little by now; the
// latest about the machine still held stays on the dashboard until it is answered.
func (a *App) passOn(all []reminder) {
	seen := a.remindSeen
	for _, r := range all {
		if r.ID <= seen {
			continue
		}
		a.remindSeen = max(a.remindSeen, r.ID)
		if a.now().Sub(r.At) > time.Hour {
			continue
		}
		a.notify(r.Title, r.Body)
		if r.Kind == "ended" {
			a.reminder = reminder{}
			a.requestAccount()
		} else if r.Endpoint == a.machine() {
			a.reminder = r
		}
	}
	if a.remindSeen != seen {
		_ = a.set.Set(map[string]any{"reminderSeen": a.remindSeen})
	}
}

// reminderBar asks on the dashboard what a notification can only say.
func (a *App) reminderBar() {
	shown := func() bool { return a.reminder.ID != 0 && a.machine() != "" }
	ui.Show(a.follow(shown), func() {
		ui.Row().Style(s.Gap(14), s.Align(s.Center), s.Wrap(true), s.Padding(14, 18), s.Radius(radiusControl), s.BorderWidth(1),
			s.Background(pal.Warning.Alpha(0.10)), s.BorderColor(pal.Warning.Alpha(0.5)), rowMotion).Children(func() {
			ui.Column().Style(s.Gap(3), s.Grow(1), s.Shrink(1), s.MinWidth(260)).Children(func() {
				words(a.follow(func() string { return a.reminder.Title }), 14, pal.Text, s.FontWeight(650))
				words(a.follow(func() string { return a.reminder.Body }), 13, pal.Text2, s.Pretty(true))
			})
			a.button("继续留着", button{do: func() { a.reminder = reminder{} }}, smallButton)
			a.button("改留多久", button{look: is(ghost), do: func() { a.page = "connection" }}, smallButton)
			a.button("释放", button{look: is(danger), do: func() { a.askRelease.Set(true) }}, smallButton)
		})
	})
}

// ─── Leaving while it bills ──────────────────────────────────────────────────

// quit leaves the console, asking first when a machine goes on billing.
func (a *App) quit() {
	if a.releasing {
		a.leaveAfterRelease = true
		a.flash("确认释放成功后会退出")
		return
	}
	if a.grab != nil {
		if a.grab.stopping {
			a.stopGrabAndLeave()
			return
		}
		if a.live {
			a.showWindow()
		}
		a.askQuitGrab.Set(true)
		return
	}
	if a.acct.Active > 0 || a.waking {
		if a.live {
			a.showWindow()
		}
		if a.acct.Active == 1 && a.connected && a.kept().Mode == keepIdle {
			a.askQuit.Set(true)
		} else {
			a.askQuitAll.Set(true)
		}
		return
	}
	a.leave()
}

func (a *App) leave() {
	a.left = true
	if a.lookLater != nil && a.lookLater.Stop() {
		_ = a.settleLook()
	}
	if a.live {
		a.closeLocal()
		mygo.App.Quit()
	}
}

func (a *App) quitDialog() {
	ui.AlertDialog(a.askQuitGrab, a.follow(func() string {
		if a.grab == nil {
			return "正在抢机器，退出后还继续吗？"
		}
		return "正在抢 " + a.grab.gpu + "，退出后还继续吗？"
	}), "继续抢的话，抢到就开始计费，到时会自动打开 Colab-yoga 告诉你。再打开时也能接着看进度。",
		ui.AlertButton{Label: "取消"},
		ui.AlertButton{Label: "继续抢，只退出", OnClick: a.on(a.leave)},
		ui.AlertButton{Label: "停止抢并退出", OnClick: a.on(a.stopGrabAndLeave)})
	release := a.on(func() { a.leaveAfterRelease = true; a.release() })
	stays := func() string {
		cost := ""
		if rate, _, _ := a.burnRate(a.now()); rate > 0 {
			cost = fmt.Sprintf("，每小时继续扣约 %.1f CU", rate)
		}
		return "退出只关掉这个程序，GPU 不会停" + cost + "。它现在的设置是：" + a.keepText() + "。"
	}
	// The last button is the one Enter takes.
	ui.AlertDialog(a.askQuit, "GPU 还在计费，确定退出？", a.follow(stays),
		ui.AlertButton{Label: "取消"},
		ui.AlertButton{Label: "留着，只退出", OnClick: a.on(a.leave)},
		ui.AlertButton{Label: "释放并退出", OnClick: release})
	// Releasing takes every machine of the account: one kept on purpose, or a notebook in the browser.
	ui.AlertDialog(a.askQuitAll, a.follow(func() string {
		if a.waking && a.acct.Active == 0 {
			return "正在申请 " + a.wakeGPU + "，确定退出？"
		}
		return "还有 Colab 实例在运行，确定退出？"
	}), a.follow(func() string {
		if a.waking && a.acct.Active == 0 {
			return "退出后仍会继续申请，分到机器后就开始计费。选择全部释放会等申请结束，再释放账号下的全部实例。"
		}
		return stays() + fmt.Sprintf("释放会停掉账号下全部 %d 台实例，包括在浏览器里打开的。", a.acct.Active)
	}),
		ui.AlertButton{Label: "取消"},
		ui.AlertButton{Label: "全部释放并退出", OnClick: release},
		ui.AlertButton{Label: "留着，只退出", OnClick: a.on(a.leave)})
}

// ─── Tray ────────────────────────────────────────────────────────────────────

// heldIcon is the tray icon with an orange mark in its corner: this machine bills until
// somebody releases it.
func heldIcon(plain []byte) []byte {
	src, err := png.Decode(bytes.NewReader(plain))
	if err != nil {
		return plain
	}
	b := src.Bounds()
	img := image.NewNRGBA(b)
	draw.Draw(img, b, src, b.Min, draw.Src)
	size := float64(b.Dx())
	cx, cy, r := float64(b.Max.X)-size*0.26, float64(b.Max.Y)-size*0.26, size*0.25
	mark := color.NRGBA{R: 0xE0, G: 0x8A, B: 0x3C, A: 0xFF}
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			dx, dy := float64(x)+0.5-cx, float64(y)+0.5-cy
			if dx*dx+dy*dy <= r*r {
				img.Set(x, y, mark)
			}
		}
	}
	var out bytes.Buffer
	if png.Encode(&out, img) != nil {
		return plain
	}
	return out.Bytes()
}

// ─── The server's version ────────────────────────────────────────────────────

var serverVersionRe = regexp.MustCompile(`(?m)^SERVER_VERSION = "([^"]+)"`)

// serverVersionHere is the version of the server this console would deploy.
func serverVersionHere(p Paths) string {
	b, err := os.ReadFile(filepath.Join(p.AppDir, "server", "colab_yoga_server.py"))
	if err != nil {
		return ""
	}
	if m := serverVersionRe.FindSubmatch(b); m != nil {
		return string(m[1])
	}
	return ""
}

// serverOutdated reports whether the machine runs another server than this console brings.
func (a *App) serverOutdated() bool {
	return a.reporting() && a.serverHere != "" && a.status.ServerVersion != a.serverHere
}

// redeployOff: a server that goes down while it loads a model takes the load with it.
func (a *App) redeployOff() string {
	if a.acct.Active > 0 && a.loadingModel() {
		return "模型正在加载，等它完成再更新后端"
	}
	return a.wakeOff()
}

func (a *App) serverVersionRow() {
	ui.Show(a.follow(a.serverOutdated), func() {
		ui.Row().Style(s.Gap(10), s.Align(s.Center), s.Wrap(true), rowMotion).Children(func() {
			words(a.follow(func() string {
				if a.status == nil {
					return ""
				}
				return fmt.Sprintf("后端是 %s，这个版本带的是 %s。更新只重启管理服务，GPU 和正在跑的模型都不受影响。", a.status.ServerVersion, a.serverHere)
			}), 13, pal.Text2, s.Grow(1), s.Shrink(1), s.MinWidth(240), s.Pretty(true))
			a.button("更新后端", button{off: a.redeployOff, do: a.wake}, smallButton)
		})
	})
}
