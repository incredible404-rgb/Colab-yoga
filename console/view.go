package main

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"
)

// view is the whole window: a top bar that never scrolls (status and the session's
// steps), a left rail (pages, model library, account), the page, and a log
// drawer. Until a Google account is bound it is the sign-in page alone.
func (a *App) view() {
	a.rail = nil // the catalog and running model can change while the tray alone shows
	c := ui.Current()
	var sides *sides
	key := a.viewKey()
	ui.Watch(a.follow(a.dressKey), func(string, string) {
		if key == a.viewKey() { // other fonts alone
			c.SetTheme(a.dressed.theme(a.themeName))
			if sides != nil {
				sides.dressed()
			}
		}
	})
	ui.Watch(a.turns.Get, func(int, int) {
		if sides != nil {
			sides.turn(a.spread)
		}
		a.spread = ui.Point{}
	})
	ui.Watch(a.follow(func() int { return a.toasts }), func(int, int) { a.showToast(c) })
	sideWaves() // compiled on the side by the time it is needed
	waves := newWaves(c)
	var worn ui.Element
	made := false
	ui.DynamicOn(a.follow(a.viewKey), func(now string) {
		key = now
		dress(a.dressed, a.themeName)
		if made {
			c.SetTheme(a.dressed.theme(a.themeName))
		}
		still = made // made again in other colors, nothing arrives
		defer func() { still = false }()
		last := worn
		worn = ui.Column().Style(s.Size(s.Fill), lookMotion).Children(func() {
			sides = a.newSides(c)
			ui.Themed(func() *ui.Theme { return sides.theme[sides.now.Get()].Get() }).
				Style(s.Position(s.Absolute), s.Background(s.Transparent)).Children(a.dialogs)
		})
		a.sides = sides
		if made {
			waves.send(last, a.spread)
			a.spread = ui.Point{}
		}
		made = true
	})
}

// from is where the next look spreads from: the middle of what was clicked for it.
func (a *App) from(el ui.Element) {
	r := el.Bounds()
	a.spread = ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2}
}

// hole draws what it is on but for a circle, whose edge is sharp and smooth. The window makes it as
// it opens: it is compiled on the side then, and the process of the local address does without.
type holeShader struct {
	*shader.Shader
	at, open, shown shader.Uniform
}

var hole = sync.OnceValue(func() holeShader {
	h := shader.MustCompile(`package main

var At vec2
var Open float
var Shown float

func LayerEffect(pos vec2) vec4 {
	return layerAt(pos) * clamp(distance(pos, At)-Open, 0, 1) * Shown
}
`)
	return holeShader{h, h.Uniform("At"), h.Uniform("Open"), h.Uniform("Shown")}
})

// waves are looks of other colors on their way over the window (the two sides of one look: sides.go).
// Each view that was left lies over the one that
// took its place, with a hole that grows from what was clicked: clicks that come faster than a wave
// crosses the window send one after another, and through each shows the next.
//
// A view that was left is one picture by then, so that a wave takes the GPU 1 ms a frame (a gradient
// as a Mask took it 25). It takes no clicks: the newest view does, wherever, from the first moment.
type waves struct {
	c    *ui.Context
	all  [maxWaves]lookWave // more than anybody clicks while one crosses
	sent int
}

// lookWave belongs to the window, not to a view: what a view makes stops as the view goes, which the next
// click has it do.
type lookWave struct {
	open, shown *ui.Animated
	view        ui.Element
	values      *shader.Values
	far         float32
}

func newWaves(c *ui.Context) *waves {
	w := &waves{c: c}
	hole := hole()
	for i := range w.all {
		x := &w.all[i]
		x.values = hole.NewValues()
		x.open = ui.NewAnimated(-1, ui.Animation{Duration: lookSpread, Ease: ui.CubicBezier(0.35, 0.15, 0.55, 1)})
		x.shown = ui.NewAnimated(1, fadeTheme)
		ui.Watch(x.open.Get, func(v, _ float32) {
			if v < x.far { // under less motion it is far at once, and the view fades
				x.values.Float(hole.open, v)
				x.view.Repaint()
			}
		})
		ui.Watch(x.shown.Get, func(v, _ float32) {
			x.values.Float(hole.shown, v)
			x.view.Repaint()
		})
	}
	return w
}

// send opens the view that was left from a point on.
func (w *waves) send(left ui.Element, at ui.Point) {
	size := w.c.Size().Peek()
	if at == (ui.Point{}) { // an agent's
		at = ui.Point{X: size.Width / 2, Y: size.Height / 2}
	}
	x := &w.all[w.sent%len(w.all)]
	w.sent++
	hole := hole()
	x.view = left
	x.far = float32(math.Hypot(float64(max(at.X, size.Width-at.X)), float64(max(at.Y, size.Height-at.Y))))
	x.open.Jump(-1)
	x.shown.Jump(1)
	x.values = hole.NewValues()
	x.values.Vec2(hole.at, at.X, at.Y)
	x.values.Float(hole.open, -1)
	x.values.Float(hole.shown, 1)
	left.Style(s.ZIndex(9999 - w.sent%9999)).Effect(hole.Effect(shader.Options{Values: x.values})) // over the later ones
	// The first frame makes the view and the picture; the hole opens from the next on.
	sent := w.sent
	w.c.After(lookReady, func() {
		if w.sent-sent >= len(w.all) {
			return
		}
		if x.open.Set(x.far); x.open.Peek() >= x.far {
			x.shown.Set(0)
		}
	})
}

// showToast shows the message waiting for a window, once.
func (a *App) showToast(c *ui.Context) {
	msg, undo := a.toast, a.toastUndo
	a.toast, a.toastUndo = "", nil
	switch {
	case msg == "":
	case undo != nil:
		c.ToastAction(msg, "撤销", a.on(undo))
	default:
		c.Toast(msg)
	}
}

func (a *App) console() {
	a.topBar()
	ui.Row().Style(s.Grow(1), s.Align(s.Stretch)).Children(func() {
		ui.Split(a.navWidth, a.nav, a.pages).Style(s.Grow(1))
		// The drawer's width rides a spring and the split beside it takes the rest, so the
		// page narrows in step as the log slides in from the right edge.
		drawer := ui.AnimateTo(a.follow(func() float32 {
			if a.logsOpen {
				return 1
			}
			return 0
		}), springEnter)
		ui.Show(func() bool { return drawer.Get() > 0.002 }, func() { a.logPanel(drawer) })
	})
}

// loadingModel reports a model being downloaded or loaded on :8081.
func (a *App) loadingModel() bool {
	st := a.status
	return a.switching != "" || (a.connected && st != nil && st.loading())
}

// busy reports a job in flight, the only time the status lights pulse.
func (a *App) busy() bool {
	st := a.status
	inferring := st != nil && a.connected && st.LLM != nil && st.LLM.Online && st.LLM.SlotsBusy > 0
	recovering := !a.connected && a.acct.Active > 0
	return a.waking || a.releasing || a.discovering || a.loadingModel() || inferring || recovering
}

// ─── Top bar ──────────────────────────────────────────────────────────────────

// The buttons follow a session from left to right: wake, load a model, chat, keep alive,
// release. At any time the one filled button is the step that comes next; a step that is
// done keeps its place, dimmed and ticked; what cannot be used now is gray and says why
// under the pointer. Money is not here: the bill card and the tray's tooltip show it.
func (a *App) topBar() {
	ui.Row().Style(barStyle).Children(func() {
		title("Colab-yoga", 22, s.NoWrap(true))
		ui.Box().Style(s.Width(1), s.Height(22), s.Background(pal.BorderStrong), themeMotion)
		a.statusDot(func() s.Color { col, _, _ := a.runtimeLine(pal); return col }, 9, a.busy)
		words(a.follow(func() string { _, text, _ := a.runtimeLine(pal); return text }), 14, pal.Text2,
			s.SingleLine(true), s.Grow(1), s.Shrink(1), s.MinWidth(60)).
			Tooltip(a.follow(func() string { _, _, tip := a.runtimeLine(pal); return tip })).ContentTransition(morph)
		ui.Show(a.follow(func() bool { return a.waking }), func() {
			words(a.timed(a.wakeElapsed), 13, pal.Text3, digits, s.NoWrap(true))
		})
		a.wakeSlot()
		a.loadSlot()
		a.chatSlot()
		a.keepButton()
		a.button("释放", button{look: is(danger), do: func() { a.askRelease.Set(true) }, off: func() string {
			switch {
			case a.releasing:
				return "正在释放实例…"
			case !a.connected && a.acct.Active == 0 && !a.waking:
				return "没有实例可释放"
			}
			return ""
		}})
		a.button("日志", button{look: is(ghost), do: func() {
			a.logsOpen = !a.logsOpen
			a.logsAlert = false
		}}).Children(func() {
			ui.Show(a.follow(func() bool { return a.logsAlert }), func() {
				a.dot(is(pal.Danger), 7).Style(s.Position(s.Absolute), s.Top(4), s.Right(4), popIn)
			})
		})
	})
}

// runtimeLine summarizes the runtime in one line for the top bar, with the longer text
// its tooltip shows.
func (a *App) runtimeLine(p Palette) (col s.Color, text, tip string) {
	region := ""
	if code, name := regionOf(a.acct.Endpoint); code != "" {
		region = " · " + strings.TrimSpace(name+" "+code)
	}
	gpu, full := a.acct.Accel, a.acct.Accel
	if st := a.status; st != nil && st.GPUName != "" && a.connected {
		full = strings.TrimSpace(gpu + " · " + shortGPU(st.GPUName))
		if gpu == "" {
			gpu = shortGPU(st.GPUName)
		}
	}
	switch {
	case a.releasing:
		text = "正在释放实例…"
		return p.Warning, text, text
	case a.grab != nil:
		return p.Warning, a.grab.grabStatus(), a.grab.grabLine(a.now())
	case a.waking:
		text, tip = wakeDoing[min(max(a.wakeStage, 0), len(wakeDoing)-1)], a.wakeLine
		if tip == "" {
			tip = text
		}
		return p.Warning, text, tip
	// The state comes first: in a narrow window the line is cut at its end, which then
	// costs the region or the GPU's name rather than the word that matters.
	case a.connected:
		return p.Success, "在线" + sep(gpu) + region, "在线" + sep(full) + region
	case a.acct.Active > 0:
		text = "实例在计费，正在找回服务地址" + sep(gpu) + region
		return p.Warning, text, text
	case !a.acct.Known:
		text = "正在查询 Colab 账号…"
		return p.Muted, text, text
	}
	return p.Muted, "没有实例 · 不计费", "账号下没有运行中的 Colab 实例，不在计费"
}

// sep joins s to what stands before it in the status line.
func sep(s string) string {
	if s == "" {
		return ""
	}
	return " · " + s
}

func shortGPU(name string) string {
	name = strings.ReplaceAll(name, "NVIDIA ", "")
	name = strings.ReplaceAll(name, " Blackwell Server Edition", "")
	return name
}

// wakeOff says why a wake cannot start now, or "" when it can.
func (a *App) wakeOff() string {
	switch {
	case a.releasing:
		return "正在释放实例，完成后再唤醒"
	case !a.acct.Known:
		return "正在查询 Colab 账号…"
	case !a.acct.LoggedIn:
		return "先登录 Google 账号"
	}
	return ""
}

// wakeSlot holds the first step of every session: a split button that wakes the
// remembered GPU (its arrow picks another), the wake in flight, or a redeploy when a
// runtime bills without its server. With a server connected the step is done: it keeps
// its place, dimmed and ticked.
func (a *App) wakeSlot() {
	const (
		waking = iota
		grabbing
		done
		redeploy
		wake
	)
	ui.Row().Style(s.MinWidth(104)).Children(func() {
		ui.DynamicOn(a.follow(func() int {
			switch {
			case a.grab != nil:
				return grabbing
			case a.waking:
				return waking
			case a.connected:
				return done
			case a.acct.Active > 0:
				return redeploy
			}
			return wake
		}), func(step int) {
			switch step {
			case waking:
				a.busyButton(func() string {
					if a.redeploying {
						return "部署中…"
					}
					return "唤醒中…"
				}, s.Grow(1))
			case grabbing:
				a.stopGrabButton(s.Grow(1))
			case done:
				doneStep("已唤醒", s.Grow(1)).
					Tooltip("实例在运行。要重启后端，去「连接」页点「重新部署后端」")
			case redeploy:
				a.button("重新部署", button{look: is(warn), off: a.wakeOff, do: a.wake,
					tip: is("实例在计费但服务端没连上：复用这台机器重启后端，:8081 上的模型不受影响")}, s.Grow(1))
			case wake:
				a.wakeButton()
			}
		})
	})
}

// loadSlot holds the second step: choose a model and load it (loadPicker), then the load
// in flight. Once a model serves the step is done and keeps its place, as the wake does.
func (a *App) loadSlot() {
	const (
		loading = iota
		done
		load
	)
	wide := s.MinWidth(116)
	ui.DynamicOn(a.follow(func() int {
		_, _, online := a.servedModel()
		switch {
		case a.loadingModel():
			return loading
		case online:
			return done
		}
		return load
	}), func(step int) {
		switch step {
		case loading:
			a.busyButton(func() string {
				if st := a.status; st != nil && a.connected && st.TaskProgress > 0 {
					return fmt.Sprintf("装载中 %.0f%%", clamp01(st.TaskProgress)*100)
				}
				return "装载中…"
			}, wide)
		case done:
			doneStep("已加载", wide).Tooltip(a.follow(func() string {
				id, name, _ := a.servedModel()
				if m := a.modelByID(id); m != nil {
					name = m.Name
				}
				return "正在运行 " + name + "。换模型用左栏，或「当前模型」卡的「切换模型」"
			}))
		case load:
			a.loadPicker(wide)
		}
	})
	ui.Watch(a.follow(a.canPick), func(can, _ bool) {
		if !can {
			a.pickOpen.Set(false) // the library does not spring open again when the step comes back
		}
	})
}

// canPick: a server is connected, nothing serves on it and there is a library to choose from.
func (a *App) canPick() bool {
	_, _, online := a.servedModel()
	return a.connected && !online && !a.loadingModel() && len(a.catalog) > 0
}

// loadPicker is the load button with nothing loaded yet. A first model is chosen every
// session and is most often the one that ran last, so the first click opens the library
// with that model chosen and turns the button into the confirmation: two clicks on the
// same spot load what ran before. Choosing another model in the library is one click
// more, and a click elsewhere backs out. Nothing runs yet for a load to interrupt, so
// there is no dialog.
func (a *App) loadPicker(attrs ...s.Attr) {
	ui.Watch(a.follow(func() bool { return a.pickOpen.Get() && a.modelByID(a.pickID) == nil }), func(gone, _ bool) {
		if gone {
			a.pickID = a.defaultPick() // the library changed under the open list
			a.changed()
		}
	})
	b := a.button(a.follow(func() string {
		switch {
		case !a.pickOpen.Get():
			return "加载模型"
		case a.pickID == a.lastModel:
			return "加载上次使用"
		}
		return "加载所选"
	}), button{
		look: func() look {
			if a.connected {
				return ink
			}
			return outline
		},
		off: func() string {
			switch {
			case a.canPick():
				return ""
			case a.connected:
				return "还没有模型：点左栏的「管理」添加"
			case a.waking:
				return "唤醒完成后可用"
			case a.acct.Active > 0:
				return "后端没连上：找回地址或重新部署后可用"
			}
			return "先唤醒实例"
		},
		tip: func() string {
			if a.pickOpen.Get() {
				return ""
			}
			return "选择要加载的模型，默认是上次用的那个"
		},
		do: func() {
			if !a.pickOpen.Peek() {
				a.pickID = a.defaultPick()
				a.pickOpen.Set(true)
				return
			}
			a.pickOpen.Set(false)
			a.switchTo(a.pickID)
		},
	}, attrs...)
	ui.Popover(b, a.pickOpen, func(ui.Element) {
		ui.Column().Style(s.Width(400), s.Padding(8), s.Gap(2)).Children(func() {
			ui.For(a.follow(a.models), modelID, a.pickRow)
			words("再点一次顶栏的按钮开始加载；下载并装载要几分钟。", 12, pal.Text3, s.Pretty(true), s.Margin(6, 10, 4, 10))
		})
	})
}

func (a *App) models() []Model { return a.catalog }

func modelID(m Model) string { return m.ID }

// pickRow is a model in the load button's library: a radio row that chooses it.
func (a *App) pickRow(m Model) {
	on := a.follow(func() bool { return m.ID == a.pickID })
	ui.Row().Style(s.Padding(8, 10), s.Radius(8), s.Gap(10), s.Align(s.Center), s.Cursor(s.CursorPointer),
		s.Background(pal.Raised.Alpha(0)), s.Hover(s.Background(pal.Raised.Alpha(0.55))),
		s.When(on, s.Background(pal.Raised), s.Hover(s.Background(pal.Raised))), colorMotion).
		Role(ui.RoleButton).Label("选择 " + m.Name).OnClick(a.on(func() { a.pickID = m.ID })).Children(func() {
		ui.Box().Style(s.Size(14), s.Radius(7), s.BorderWidth(1.5), s.BorderColor(pal.BorderStrong),
			s.When(on, s.BorderColor(pal.Accent)), s.Justify(s.Center), s.Align(s.Center), colorMotion).Children(func() {
			ui.Show(on, func() { ui.Box().Style(s.Size(6), s.Radius(3), s.Background(pal.Accent), popIn) })
		})
		words(m.Name, 13, pal.Text, s.FontWeight(500), s.When(on, s.FontWeight(650)), s.SingleLine(true),
			s.Grow(1), s.Shrink(1), s.MinWidth(40)).Tooltip(m.Name)
		ui.Show(a.follow(func() bool { return m.ID == a.lastModel }), func() {
			words("上次使用", 12, pal.Accent, s.NoWrap(true))
		})
		if m.SizeGB > 0 {
			words(fmt.Sprintf("%.0f GB", m.SizeGB), 12, pal.Text3, digits, s.NoWrap(true))
		}
	})
}

// defaultPick is the model the load button offers first: the one loaded last time, else
// the first of the library.
func (a *App) defaultPick() string {
	if a.modelByID(a.lastModel) != nil {
		return a.lastModel
	}
	if len(a.catalog) > 0 {
		return a.catalog[0].ID
	}
	return ""
}

// chatSlot holds the third step: open the chat with the model that serves.
func (a *App) chatSlot() {
	online := func() bool { _, _, on := a.servedModel(); return on }
	a.button("打开网页对话", button{
		look: func() look {
			if online() {
				return ink
			}
			return outline
		},
		off: func() string {
			switch {
			case online() && a.webURL() == "":
				return a.localErr
			case online():
				return ""
			case a.loadingModel():
				return "模型装载完成后可用"
			case a.connected:
				return "先加载模型"
			case a.waking:
				return "唤醒完成并加载模型后可用"
			case a.acct.Active > 0:
				return "后端没连上：找回地址或重新部署后可用"
			}
			return "先唤醒实例并加载模型"
		},
		do: a.openWeb,
	})
}

// modelMenu lists the model library; choosing a model asks before it replaces what runs.
func (a *App) modelMenu(menu *ui.Menu) {
	cur, _, online := a.servedModel()
	for _, m := range a.catalog {
		serving := online && m.ID == cur
		menu.Item(modelLabel(&m)).Checked(serving).OnClick(a.on(func() {
			if !serving {
				a.switchTarget = m.ID
				a.askSwitch.Set(true)
			}
		}))
	}
}

// keepButton resets the idle countdown. In the last five minutes before the automatic
// release it turns to the warning color and counts down itself.
func (a *App) keepButton() {
	const keepWidth = 90 // room for the countdown, so the bar does not shift when it starts
	// left is what remains of the countdown once it is urgent, in seconds; -1 before.
	left := func() int {
		if st := a.status; st != nil && a.connected && st.IdleTimeoutMin > 0 && st.IdleRemaining >= 0 {
			if rem := int(a.idleRemainingAt(a.now())); rem <= 300 {
				return rem
			}
		}
		return -1
	}
	a.button(a.timed(func() string {
		if rem := left(); rem >= 0 {
			return fmt.Sprintf("续时 %d:%02d", rem/60, rem%60)
		}
		if a.kept().Mode == keepUntil {
			return "续 1 小时"
		}
		return "续时"
	}), button{
		look: func() look {
			if left() >= 0 {
				return warn
			}
			return outline
		},
		off: func() string {
			if !a.connected {
				return "没有连上的实例，不需要续时"
			}
			if a.kept().Mode == keepHold {
				return "已设为一直留着，不需要续时"
			}
			return ""
		},
		tip: func() string {
			if left() >= 0 {
				return "快被自动释放了：点一下重置闲置倒计时"
			}
			if c := a.kept(); c.Mode == keepUntil {
				return "从" + dayTime(c.Until, a.now()) + "再往后延 1 小时"
			}
			return "闲置倒计时从头开始；机器留着就照常计费"
		},
		do: func() {
			if c := a.kept(); c.Mode == keepUntil {
				a.setKeep(keepChoice{Mode: keepUntil, Until: c.Until.Add(time.Hour)})
				return
			}
			a.touch()
		},
	}, s.MinWidth(keepWidth)).Label("续时")
}

// ─── Left rail ────────────────────────────────────────────────────────────────

// nav is the left rail: the pages and the model library scroll, and the account stays at
// its foot however long the library is.
func (a *App) nav() {
	ui.Column().Style(s.Size(s.Fill), s.Background(pal.Panel), themeMotion).Children(func() {
		a.navList()
		ui.Column().Style(s.Padding(10, 14, 12, 14), s.Gap(8), s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.Border), themeMotion).Children(func() {
			ui.Show(a.follow(func() bool { return a.updateTag != "" }), a.updateRow)
			ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Width(s.Fill)).Children(func() {
				a.accountChip()
				a.themeButton()
			})
		})
	})
}

func (a *App) navList() {
	ui.ScrollView().TrackScroll(a.navScroll[a.side]).Style(s.Grow(1), s.Padding(16, 14), s.Gap(4)).Children(func() {
		a.navRow("dashboard", "仪表盘", "算力 · 模型 · 接入")
		a.navRow("connection", "连接", "实例 · 留多久 · 服务地址")
		a.navRow("look", "外观", "颜色 · 字体")

		ui.Row().Style(s.Margin(18, 0, 6, 4), s.Gap(4), s.Align(s.Center)).Children(func() {
			title("模型", 18, s.Grow(1))
			ui.Show(a.follow(func() bool { return a.connected && a.status != nil && a.status.VRAMTotal > 0 }), func() {
				words(a.follow(func() string {
					if a.status == nil {
						return ""
					}
					return strings.TrimSpace(fmt.Sprintf("%s 显存 %.0f GB", a.acct.Accel, a.status.VRAMTotal))
				}), 12, pal.Text3)
			})
			a.manageButton()
		})
		ui.For(a.follow(func() []groupSlot { return a.lists().slots }), groupSlotKey, a.groupCard)
		a.hiddenTray()
		ui.Show(a.follow(func() bool { return len(a.catalog) == 0 }), func() {
			a.noModels()
		})
	})
}

// updateRow announces a release newer than this build, above the account: one quiet row
// that opens the release page. It is not there at all when the build is current.
func (a *App) updateRow() {
	version := func() string { return "新版本 " + strings.TrimPrefix(a.updateTag, "v") }
	ui.ButtonBase().Style(quietRow, s.Width(s.Fill)).
		Label(a.follow(func() string { return version() + "，查看更新说明" })).
		Tooltip("在浏览器里打开发布页；下载和替换由你自己完成").OnClick(a.openUpdate).Children(func() {
		ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Width(s.Fill)).Children(func() {
			a.dot(is(pal.Accent), 8)
			words(a.follow(version), 13, pal.Text, s.SingleLine(true), s.Grow(1), s.Shrink(1), s.MinWidth(30))
			words("查看", 12, pal.Text3, s.SingleLine(true))
		})
	})
}

// accountChip is who is signed in. Binding is done once, so the account takes one quiet
// row at the foot of the rail; its menu holds what is done to it once in a while.
func (a *App) accountChip() {
	const (
		asking = iota
		signedOut
		signedIn
	)
	ui.DynamicOn(a.follow(func() int {
		switch {
		case !a.acct.Known:
			return asking
		case !a.acct.LoggedIn:
			return signedOut
		}
		return signedIn
	}), func(state int) {
		switch state {
		case asking:
			words("正在查询账号…", 12, pal.Text3, s.SingleLine(true), s.Grow(1), s.Shrink(1), s.MinWidth(40))
		case signedOut:
			a.button("登录 Google 账号", button{off: func() string {
				if a.authBusy {
					return "正在生成授权链接"
				}
				return ""
			}, do: a.startBinding}, s.Grow(1))
		case signedIn:
			chip := ui.ButtonBase().Style(quietRow, s.Grow(1), s.Shrink(1), s.MinWidth(60), s.TextColor(pal.Text2)).
				Label("账号").Tooltip("账号：换号、刷新余额、退出").Children(func() {
				ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Width(s.Fill)).Children(func() {
					words(a.follow(func() string { return maskEmail(a.acct.Email) }), 13, pal.Text,
						s.SingleLine(true), s.Grow(1), s.Shrink(1), s.MinWidth(30))
					ui.Icon(iconMore).Style(s.Size(16))
				})
			}).Menu(func(m *ui.Menu) {
				m.Item("换号").Disabled(a.authBusy).OnClick(a.on(a.startBinding))
				m.Item("刷新余额").OnClick(a.requestAccount)
				m.Separator()
				m.Item("退出账号").Danger().OnClick(func() { a.askLogout.Set(true) })
			})
			a.confirmHere(chip, a.askLogout, question{title: is("退出 Google 账号？"),
				cost: is("退出后查不到账本、也不能唤醒或释放实例；已在运行的实例会继续计费。"),
				yes:  is("确认退出"), danger: true, do: a.logout})
		}
	})
}

// themeButton switches between the dark and the light theme; it shows the one in use.
func (a *App) themeButton() {
	var b ui.Element
	label, icon, other := "切换到浅色", iconMoon, "light"
	if a.side == lightSide {
		label, icon, other = "切换到深色", iconSun, "dark"
	}
	b = ui.ButtonBase().Style(s.Size(34), s.Radius(8), s.Justify(s.Center), s.Align(s.Center), s.Cursor(s.CursorPointer),
		s.TextColor(pal.Text2), s.Background(pal.Raised.Alpha(0)), s.Hover(s.Background(pal.Raised)), colorMotion).
		Label(label).Tooltip(label).OnClick(func() { // no part of the state changes with it that a view shows
		a.from(b)
		a.setTheme(other)
	}).OnHover(func(in bool) {
		if in {
			a.sides.prepare()
		}
	}).Children(func() {
		ui.Icon(icon).Style(s.Size(16))
	})
	press(b, b, 0.92, nil)
}

// navRow leads to a page. The one shown lights up in its place.
func (a *App) navRow(page, name, sub string) {
	active := a.follow(func() bool { return a.page == page })
	row := ui.Box().Style(s.Padding(10, 12), s.Radius(10), s.Gap(2), s.Cursor(s.CursorPointer),
		s.Background(pal.Raised.Alpha(0)), s.Hover(s.Background(pal.Raised.Alpha(0.55))),
		s.When(active, s.Background(pal.Raised), s.Hover(s.Background(pal.Raised))), colorMotion).
		Role(ui.RoleButton).Label(name).OnClick(a.on(func() { a.page = page })).Children(func() {
		words(name, 14, pal.Text2, s.FontWeight(500), s.When(active, s.FontWeight(650), s.TextColor(pal.Text)), colorMotion)
		words(sub, 12, pal.Text3, s.SingleLine(true))
	})
	press(row, row, 0.98, nil)
}

func (a *App) running(m Model) bool {
	served, _, online := a.servedModel()
	return online && served == m.ID
}

type dragGroup struct{ Key string }
type dragModel struct{ GroupKey, ID string }

// pinButton draws a compact 5-point star that toggles pin/favorite state in one click.
func (a *App) pinButton(pinned func() bool, label, tip func() string, onClick func()) {
	btn := ui.ButtonBase().Style(s.Size(20, 20), s.Radius(6), s.Cursor(s.CursorPointer),
		s.Justify(s.Center), s.Align(s.Center), s.NoShrink(true),
		s.Background(pal.Raised.Alpha(0)), s.Hover(s.Background(pal.Raised.Alpha(0.7))),
		s.Pressed(s.Background(pal.Raised)), colorMotion).
		Label(a.follow(label)).Tooltip(a.follow(tip)).OnClick(a.on(onClick))
	btn.Children(func() {
		icon := ui.Box().Style(s.Size(12, 12), s.NoShrink(true))
		warm := steady(icon, pal.Warning)
		muted := steady(icon, pal.Text3)
		a.redrawOn(icon, pinned)
		press(btn, icon, 0.85, nil)
		icon.Draw(func(pt *ui.Painter, r ui.Rect) {
			var p ui.Path
			cx, cy := r.X+r.W/2, r.Y+r.H/2
			pts := [10][2]float32{
				{0, -4.8}, {1.25, -1.65}, {4.6, -1.5}, {1.95, 0.6}, {2.85, 3.9},
				{0, 2.05}, {-2.85, 3.9}, {-1.95, 0.6}, {-4.6, -1.5}, {-1.25, -1.65},
			}
			p.MoveTo(cx+pts[0][0], cy+pts[0][1])
			for _, v := range pts[1:] {
				p.LineTo(cx+v[0], cy+v[1])
			}
			p.Close()
			if pinned() {
				pt.FillPath(&p, warm())
			} else {
				pt.StrokePath(&p, 1.2, muted().Alpha(0.45))
			}
		})
	})
}

// groupCard is a model of the library, or the versions of one original under its name: one
// card, so that what belongs together shows without a word. Multi-version cards can be
// folded from their header; while folded, a running or loading version still shows in one
// line. Cards and versions can be pinned, individually hidden, and reordered by drag or menu.
func (a *App) groupCard(slot groupSlot) {
	key := slot.Key
	live := func() modelGroup {
		if cur := a.visibleGroup(key); cur.Key != "" {
			return cur
		}
		return modelGroup{Key: slot.Key, Name: slot.Name}
	}
	full := func() modelGroup {
		if cur := a.fullGroup(key); cur.Key != "" {
			return cur
		}
		return live()
	}
	running := func() bool { return slices.ContainsFunc(live().Models, a.running) }
	loading := func() bool {
		return slices.ContainsFunc(live().Models, func(m Model) bool { return a.switching == m.ID })
	}
	lifted := a.follow(func() bool { return a.flyingGroup == key && a.flyPhase == 1 })
	onTop := a.follow(func() bool { return a.flyingGroup == key && a.flyPhase > 0 })
	hasFlyingRow := a.follow(func() bool {
		return a.flyingModel != "" && a.flyPhase > 0 && slices.ContainsFunc(live().Models, func(m Model) bool { return m.ID == a.flyingModel })
	})
	dragging := ui.NewSignal(false)
	dropOver := ui.NewSignal(false)
	box := ui.Column().Style(s.Radius(10), s.Margin(0, 0, 6, 0), s.Background(pal.Card),
		s.BorderWidth(1.5), s.BorderColor(pal.Border), s.Hover(s.BorderColor(pal.BorderStrong)),
		s.When(hasFlyingRow, s.ZIndex(10)),
		s.When(onTop, s.ZIndex(30)),
		s.When(lifted, s.Background(flySurface), s.BorderColor(pal.BorderStrong), flyCardShadow),
		s.When(a.follow(loading), s.BorderColor(pal.Warning.Alpha(0.7)), s.Hover(s.BorderColor(pal.Warning.Alpha(0.7)))),
		s.When(a.follow(running), s.BorderColor(pal.BorderStrong)),
		s.When(dragging.Get, s.Opacity(0.5)),
		s.When(dropOver.Get, s.BorderColor(pal.Accent), s.Background(pal.Raised.Alpha(0.35))), reorderMotion).
		OnDragOver(func(d dragGroup, over bool) { dropOver.Set(over && d.Key != key) }).
		OnDrop(func(d dragGroup, _ ui.Point) {
			dropOver.Set(false)
			if d.Key != key {
				a.on(func() { a.reorderGroup(d.Key, key) })()
			}
		})
	flyLift(box, lifted)
	if slot.Solo {
		box.Drag(dragGroup{Key: key}).DragAxis(s.Vertical).OnDragging(func(on bool) { dragging.Set(on) })
		box.Style(s.Padding(10, 12), s.Gap(3)).Children(func() {
			ui.For(a.follow(func() []Model { return live().Models }), modelID, func(m Model) {
				a.modelRow(key, m, m.Name, true)
			})
		})
		return
	}
	folded := a.follow(func() bool { return a.groupFolded(key) })
	active := func() (Model, bool) {
		ms := live().Models
		for _, m := range ms {
			if a.switching == m.ID {
				return m, true
			}
		}
		for _, m := range ms {
			if a.running(m) {
				return m, true
			}
		}
		return Model{}, false
	}
	baseTip := func() string {
		if ms := live().Models; len(ms) > 0 && ms[0].Base != "" {
			return " · 基模 " + ms[0].Base
		}
		return ""
	}
	box.Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Padding(0, 8, 0, 0)).Children(func() {
			ui.ButtonBase().Style(s.Grow(1), s.Shrink(1), s.MinWidth(40), s.Padding(10, 4, 10, 12), s.Radius(9), s.Cursor(s.CursorPointer),
				s.Background(pal.Raised.Alpha(0)), s.Hover(s.Background(pal.Raised.Alpha(0.55))),
				s.Pressed(s.Background(pal.Raised.Alpha(0.75))), colorMotion).
				Drag(dragGroup{Key: key}).DragAxis(s.Vertical).OnDragging(func(on bool) { dragging.Set(on) }).
				Label(a.follow(func() string {
					if a.groupFolded(key) {
						return "展开 " + slot.Name
					}
					return "收起 " + slot.Name
				})).
				Tooltip(a.follow(func() string {
					if a.groupFolded(key) {
						return "点击展开 · 拖动排序" + baseTip()
					}
					return "点击收起 · 拖动排序" + baseTip()
				})).
				ContextMenu(func(menu *ui.Menu) {
					pinLabel := "置顶这个系列"
					if a.groupPinned(key) {
						pinLabel = "取消置顶这个系列"
					}
					menu.Item(pinLabel).OnClick(a.on(func() { a.toggleGroupPin(key) }))
					menu.Item("上移").Disabled(!a.canMoveGroup(key, -1)).OnClick(a.on(func() { a.moveGroup(key, -1) }))
					menu.Item("下移").Disabled(!a.canMoveGroup(key, 1)).OnClick(a.on(func() { a.moveGroup(key, 1) }))
					menu.Item("在侧栏隐藏这个系列").Disabled(a.cannotHide(full()) != "").OnClick(a.on(func() { a.hideGroup(full()) }))
					menu.Item("管理模型").OnClick(a.on(a.openManage))
				}).
				OnClick(a.on(func() { a.toggleGroup(key) })).Children(func() {
				ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Width(s.Fill)).Children(func() {
					words(slot.Name, 13, pal.Text, s.FontWeight(600), s.SingleLine(true), s.Grow(1), s.Shrink(1), s.MinWidth(40))
					words(a.follow(func() string { return fmt.Sprintf("%d 个版本", len(live().Models)) }), 12, pal.Text3, s.NoWrap(true))
					a.foldMark(folded)
				})
			})
			a.pinButton(
				func() bool { return a.groupPinned(key) },
				func() string {
					if a.groupPinned(key) {
						return "取消置顶 " + slot.Name
					}
					return "置顶 " + slot.Name
				},
				func() string {
					if a.groupPinned(key) {
						return "已置顶该系列，点击取消"
					}
					return "置顶该系列到侧栏顶部"
				},
				func() { a.toggleGroupPin(key) },
			)
		})
		ui.Show(a.follow(func() bool { return !a.groupFolded(key) }), func() {
			ui.Column().Style(s.Padding(0, 6, 6, 6), s.Gap(2), foldMotion).Children(func() {
				ui.For(a.follow(func() []Model { return live().Models }), modelID, func(m Model) {
					mDragging := ui.NewSignal(false)
					mDropOver := ui.NewSignal(false)
					mLifted := a.follow(func() bool { return a.flyingModel == m.ID && a.flyPhase == 1 })
					mOnTop := a.follow(func() bool { return a.flyingModel == m.ID && a.flyPhase > 0 })
					rowBox := ui.Column().Style(s.Padding(7, 8, 7, 8), s.Radius(8),
						s.BorderWidth(1), s.BorderColor(pal.Border.Alpha(0)),
						s.Background(pal.Card),
						s.When(mOnTop, s.ZIndex(30)),
						s.When(mLifted, s.Background(flySurface), s.BorderColor(pal.BorderStrong), flyRowShadow),
						s.When(mDragging.Get, s.Opacity(0.5)),
						s.When(mDropOver.Get, s.BorderColor(pal.Accent)), reorderMotion).
						Drag(dragModel{GroupKey: key, ID: m.ID}).DragAxis(s.Vertical).
						OnDragging(func(on bool) { mDragging.Set(on) }).
						OnDragOver(func(d dragModel, over bool) { mDropOver.Set(over && d.GroupKey == key && d.ID != m.ID) }).
						OnDrop(func(d dragModel, _ ui.Point) {
							mDropOver.Set(false)
							if d.GroupKey == key && d.ID != m.ID {
								a.on(func() { a.reorderModel(key, d.ID, m.ID) })()
							}
						})
					flyLift(rowBox, mLifted)
					rowBox.Children(func() {
						ui.Box().Style(s.Position(s.Absolute), s.Top(0), s.Left(6), s.Right(6), s.Height(1),
							s.Background(pal.Border), s.When(mLifted, s.Opacity(0)), colorMotion).IgnoreInput(true)
						a.modelRow(key, m, versionName(slot.Name, m.Name), false)
					})
				})
			})
		})
		ui.Show(a.follow(func() bool { _, ok := active(); return a.groupFolded(key) && ok }), func() {
			ui.Column().Style(s.Padding(0, 12, 10, 12), foldMotion).Children(func() {
				ui.Column().Style(s.Padding(8, 0, 0, 0), s.Gap(3), s.BorderWidth(1, 0, 0, 0),
					s.BorderColor(pal.Border), themeMotion).Children(func() {
					ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
						words(a.follow(func() string {
							if m, ok := active(); ok {
								return versionName(slot.Name, m.Name)
							}
							return ""
						}), 12, pal.Text2, s.FontWeight(500), s.SingleLine(true), s.Grow(1), s.Shrink(1), s.MinWidth(40)).
							Tooltip(a.follow(func() string {
								if m, ok := active(); ok {
									return m.Name
								}
								return ""
							}))
						a.pill(func() (string, s.Color) {
							if m, ok := active(); ok && a.switching == m.ID {
								return "加载中", pal.Warning
							}
							return "运行中", pal.Success
						})
					})
					ui.Show(a.follow(loading), func() {
						band(1, s.Height(2), s.Width(s.Fill), s.Margin(4, 0, 0, 0), rowMotion)
					})
				})
			})
		})
	})
}

// foldMark draws the disclosure chevron of a collapsible group card: pointing down while
// folded (click to expand) and turning smoothly to point up while expanded.
func (a *App) foldMark(folded func() bool) {
	angle := ui.AnimateTo(func() float32 {
		if folded() {
			return 0
		}
		return 180
	}, springSize)
	mark := ui.Box().Style(s.Size(12, 12), s.NoShrink(true), ui.LivePose(ui.AnimatedPose{Rotate: angle}))
	col := steady(mark, pal.Text3)
	mark.Draw(func(pt *ui.Painter, r ui.Rect) {
		pt.StrokePolyline([][2]float32{{r.X + 2, r.Y + 4}, {r.X + 6, r.Y + 8}, {r.X + 10, r.Y + 4}}, 1.5, col())
	})
}

// hiddenTray sits quietly at the foot of the model list whenever one or more series or
// individual versions are hidden from the rail, letting the user bring any back in a click.
func (a *App) hiddenTray() {
	ui.Show(a.follow(a.hasHiddenInRail), func() {
		ui.Column().Style(s.Margin(4, 0, 6, 0), s.Radius(10), s.BorderWidth(1), s.BorderColor(pal.Border),
			s.Background(pal.Raised.Alpha(0)), s.Overflow(s.Clip), foldMotion).Children(func() {
			ui.ButtonBase().Style(s.Width(s.Fill), s.Padding(8, 12), s.Cursor(s.CursorPointer),
				s.Background(pal.Raised.Alpha(0)), s.Hover(s.Background(pal.Raised.Alpha(0.55))),
				s.Pressed(s.Background(pal.Raised.Alpha(0.75))), colorMotion).
				Label(a.follow(func() string {
					if a.hiddenOpen {
						return "收起已隐藏的模型"
					}
					return "查看已隐藏的模型"
				})).
				Tooltip("点开可随时把隐藏的模型重新放回侧栏").
				OnClick(a.on(func() { a.hiddenOpen = !a.hiddenOpen })).Children(func() {
				ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Width(s.Fill)).Children(func() {
					words(a.follow(func() string {
						r := a.lists()
						ng, nm := len(r.hidden), len(r.hiddenModels)
						switch {
						case ng > 0 && nm > 0:
							return fmt.Sprintf("已隐藏 %d 个系列、%d 个版本", ng, nm)
						case ng > 0:
							return fmt.Sprintf("已隐藏 %d 个系列", ng)
						default:
							return fmt.Sprintf("已隐藏 %d 个版本", nm)
						}
					}), 12, pal.Text3, s.SingleLine(true), s.Grow(1), s.Shrink(1), s.MinWidth(40))
					a.foldMark(a.follow(func() bool { return !a.hiddenOpen }))
				})
			})
			ui.Show(a.follow(func() bool { return a.hiddenOpen }), func() {
				ui.Column().Style(s.Padding(0, 10, 8, 10), s.Gap(4), foldMotion).Children(func() {
					ui.For(a.follow(func() []modelGroup { return a.lists().hidden }), groupKey, func(g modelGroup) {
						ui.Row().Style(s.Padding(6, 2, 0, 2), s.Gap(6), s.Align(s.Center),
							s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.Border), themeMotion).Children(func() {
							ui.Column().Style(s.Grow(1), s.Shrink(1), s.MinWidth(40), s.Gap(1)).Children(func() {
								words(g.label(), 12, pal.Text2, s.FontWeight(500), s.SingleLine(true)).Tooltip(g.label())
								if len(g.Models) > 1 {
									words(fmt.Sprintf("%d 个版本", len(g.Models)), 11, pal.Text3, s.NoWrap(true))
								}
							})
							a.button("显示", button{look: is(ghost), do: func() { a.setGroupHidden(g.Key, false) }},
								s.Padding(3, 8), s.FontSize(12)).Label("显示 " + g.label())
						})
					})
					ui.For(a.follow(func() []hiddenModelItem { return a.lists().hiddenModels }), func(it hiddenModelItem) string { return it.Model.ID }, func(it hiddenModelItem) {
						m := it.Model
						ui.Row().Style(s.Padding(6, 2, 0, 2), s.Gap(6), s.Align(s.Center),
							s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.Border), themeMotion).Children(func() {
							ui.Column().Style(s.Grow(1), s.Shrink(1), s.MinWidth(40), s.Gap(1)).Children(func() {
								words(m.Name, 12, pal.Text2, s.FontWeight(500), s.SingleLine(true)).Tooltip(m.Name)
								if it.Group.Name != "" && len(it.Group.Models) > 1 {
									words(it.Group.Name, 11, pal.Text3, s.SingleLine(true))
								}
							})
							a.button("显示", button{look: is(ghost), do: func() { a.setModelHidden(m.ID, false) }},
								s.Padding(3, 8), s.FontSize(12)).Label("显示 " + m.Name)
						})
					})
				})
			})
		})
	})
}

// modelRow is one model in its card, under the name given. While some model is being served,
// loading this one is a switch.
func (a *App) modelRow(gKey string, m Model, name string, solo bool) {
	running := func() bool { return a.running(m) }
	loading := func() bool { return a.switching == m.ID }
	ask := ui.NewSignal(false)
	row := ui.Column().Style(s.Gap(3), s.Width(s.Fill)).ContextMenu(func(menu *ui.Menu) {
		fg := a.fullGroup(gKey)
		if solo {
			pinLabel := "置顶"
			if a.groupPinned(gKey) {
				pinLabel = "取消置顶"
			}
			menu.Item(pinLabel).OnClick(a.on(func() { a.toggleGroupPin(gKey) }))
			menu.Item("上移").Disabled(!a.canMoveGroup(gKey, -1)).OnClick(a.on(func() { a.moveGroup(gKey, -1) }))
			menu.Item("下移").Disabled(!a.canMoveGroup(gKey, 1)).OnClick(a.on(func() { a.moveGroup(gKey, 1) }))
			if len(fg.Models) > 1 {
				menu.Item("隐藏这个版本").Disabled(a.cannotHideModel(m) != "").OnClick(a.on(func() { a.hideModel(m) }))
				menu.Item("在侧栏隐藏这个系列").Disabled(a.cannotHide(fg) != "").OnClick(a.on(func() { a.hideGroup(fg) }))
			} else {
				menu.Item("在侧栏隐藏").Disabled(a.cannotHide(fg) != "").OnClick(a.on(func() { a.hideGroup(fg) }))
			}
		} else {
			pinLabel := "置顶这个版本"
			if a.modelPinned(m.ID) {
				pinLabel = "取消置顶这个版本"
			}
			menu.Item(pinLabel).OnClick(a.on(func() { a.toggleModelPin(m.ID) }))
			menu.Item("上移").Disabled(!a.canMoveModel(gKey, m.ID, -1)).OnClick(a.on(func() { a.moveModel(gKey, m.ID, -1) }))
			menu.Item("下移").Disabled(!a.canMoveModel(gKey, m.ID, 1)).OnClick(a.on(func() { a.moveModel(gKey, m.ID, 1) }))
			menu.Item("隐藏这个版本").Disabled(a.cannotHideModel(m) != "").OnClick(a.on(func() { a.hideModel(m) }))
			menu.Item("在侧栏隐藏这个系列").Disabled(a.cannotHide(fg) != "").OnClick(a.on(func() { a.hideGroup(fg) }))
		}
		menu.Item("移除…").Danger().Disabled(a.cannotRemove(m) != "").OnClick(func() { ask.Set(true) })
		menu.Item("管理模型").OnClick(a.on(a.openManage))
	})
	a.confirmHere(row, ask, a.removal(m))
	row.Children(func() {
		ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
			words(name, 13, pal.Text, s.FontWeight(600), s.SingleLine(true), s.Grow(1), s.Shrink(1), s.MinWidth(40)).Tooltip(m.Name)
			if solo {
				a.pinButton(
					func() bool { return a.groupPinned(gKey) },
					func() string {
						if a.groupPinned(gKey) {
							return "取消置顶 " + m.Name
						}
						return "置顶 " + m.Name
					},
					func() string {
						if a.groupPinned(gKey) {
							return "已置顶，点击取消"
						}
						return "置顶到侧栏顶部"
					},
					func() { a.toggleGroupPin(gKey) },
				)
			} else {
				a.pinButton(
					func() bool { return a.modelPinned(m.ID) },
					func() string {
						if a.modelPinned(m.ID) {
							return "取消置顶 " + m.Name
						}
						return "置顶 " + m.Name
					},
					func() string {
						if a.modelPinned(m.ID) {
							return "已置顶该版本，点击取消"
						}
						return "置顶到本系列最上方"
					},
					func() { a.toggleModelPin(m.ID) },
				)
			}
			ui.Show(a.follow(func() bool { return running() || loading() }), func() {
				a.pill(func() (string, s.Color) {
					if running() {
						return "运行中", pal.Success
					}
					return "加载中", pal.Warning
				})
			}, func() { a.modelLoad(m) })
		})
		// What the name of a version says already is not said again below it.
		tags := slices.DeleteFunc(slices.Clone(m.Tags), func(tag string) bool { return name != m.Name && strings.Contains(name, tag) })
		if len(tags) > 2 {
			tags = tags[:2]
		}
		if line := modelSummary(tags, m.SizeGB); line != "" {
			words(line, 12, pal.Text3, s.SingleLine(true)).Tooltip(line)
		}
		// A shimmer along the row's foot while its model downloads and loads.
		ui.Show(a.follow(loading), func() {
			band(1, s.Height(2), s.Width(s.Fill), s.Margin(4, 0, 0, 0), rowMotion)
		})
	})
}

// modelLoad is the button of a model that does not run, and the question it asks.
func (a *App) modelLoad(m Model) {
	verb := func() string {
		if _, _, online := a.servedModel(); online {
			return "切换"
		}
		return "加载"
	}
	label := func() string {
		if verb() == "切换" {
			return "切换到 " + m.Name
		}
		return "加载 " + m.Name
	}
	ask := ui.NewSignal(false)
	b := a.button(a.follow(verb), button{off: func() string {
		switch {
		case !a.connected:
			return "先唤醒实例"
		case a.loadingModel():
			return "另一个模型正在装载"
		}
		return ""
	}, do: func() { ask.Set(true) }}, s.Padding(3, 10), s.FontSize(12)).Label(a.follow(label))
	a.confirmHere(b, ask, question{title: func() string { return label() + "？" }, cost: a.switchCost,
		yes: func() string { return "确认" + verb() }, do: func() { a.switchTo(m.ID) }})
}

// ─── Page ─────────────────────────────────────────────────────────────────────

func (a *App) pages() {
	ui.ScrollView().TrackScroll(a.pageScroll[a.side]).Style(s.Size(s.Fill)).Children(func() {
		// Made anew for each page: the page left lifts and fades out over the next, whose
		// header and cards rise in one after another (arrive).
		ui.DynamicOn(a.follow(func() string { return a.page }), func(page string) {
			ui.Column().Style(s.Width(s.Fill), s.MaxWidth(1240), s.Margin(0, s.AutoMargin), s.Padding(28, 32, 36, 32),
				s.Gap(22), pageMotion).Children(func() {
				switch page {
				case "connection":
					a.connectionPage()
				case "look":
					a.lookPage()
				default:
					a.dashboard()
				}
			})
		})
	})
}

// pageHeader is a page's title and subtitle, the first to arrive when the page shows.
func (a *App) pageHeader(name string, sub func() string) {
	h := ui.Column().Style(s.Gap(6))
	arrive(h, 0, false)
	h.Children(func() {
		title(name, 34, s.Balance(true))
		ui.Show(a.follow(func() bool { return sub() != "" }), func() {
			words(a.timed(sub), 14, pal.Text3, s.FontFeatures("tnum"), s.Pretty(true))
		})
	})
}

// ─── Log drawer ───────────────────────────────────────────────────────────────

func (a *App) logPanel(shown *ui.Animated) {
	const w = 400
	ui.Box().Style(s.Width(func() float32 { return w * max(shown.Get(), 0) }), s.Overflow(s.ClipX), s.NoShrink(true),
		s.Background(pal.Panel), s.BorderWidth(0, 0, 0, 1), s.BorderColor(pal.Border), themeMotion).Children(func() {
		a.logBody().Style(s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.Right(0), s.Width(w),
			ui.LiveOpacity(func() float32 { return min(1, shown.Get()*1.4) }))
	})
}

func (a *App) logBody() ui.Element {
	line := func(l logLine) { words(l.text, 12, pal.Text2, s.Font(fontMono)) }
	return ui.Column().Style(s.Padding(16), s.Gap(10)).Children(func() {
		ui.Row().Style(s.Gap(8)).Children(func() {
			title("运行日志", 18, s.Grow(1))
			a.button("复制", button{look: is(ghost), do: func() {
				a.copy(strings.Join(append(append([]string{}, a.serverLog...), a.logs...), "\n"), "已复制日志")
			}})
			a.button("清空", button{look: is(ghost), do: a.clearLogs})
			a.button("收起", button{look: is(ghost), do: func() { a.logsOpen = false }})
		})
		ui.ScrollView().Style(s.Grow(1), s.Padding(12), s.Radius(10), s.Background(pal.Card), s.BorderWidth(1),
			s.BorderColor(pal.Border), s.Gap(3), themeMotion).Children(func() {
			server := a.follow(func() []logLine { return logLines(a.serverLog[max(0, len(a.serverLog)-120):]) })
			ui.Show(a.follow(func() bool { return len(a.serverLog) > 0 }), func() { words("后端", 12, pal.Text3) })
			ui.For(server, logLineKey, line)
			words("本机", 12, pal.Text3, s.Margin(8, 0, 0, 0))
			ui.For(a.follow(func() []logLine { return logLines(a.logs) }), logLineKey, line)
		})
	})
}

// logLine is a line of the log and which of the equal ones before it: its own identity, so
// that a new line adds one row and leaves the others alone.
type logLine struct {
	text string
	nth  int
}

func logLineKey(l logLine) logLine { return l }

func logLines(lines []string) []logLine {
	out, seen := make([]logLine, len(lines)), make(map[string]int, len(lines))
	for i, l := range lines {
		out[i] = logLine{l, seen[l]}
		seen[l]++
	}
	return out
}

// ─── Confirmations ────────────────────────────────────────────────────────────

// Confirmations come in two sizes. Releasing cuts every way in at once and asks in a
// dialog; so does a model picked from a menu, which leaves nothing on screen to anchor
// to. What touches one thing (a model's row, unloading, signing out) asks right under
// its button (confirmHere), and what can be taken back (clearing the log) is done at once
// with an Undo.
func (a *App) dialogs() {
	a.manageDialog()
	a.agentsDialog()
	ui.Watch(a.agentMay.Get, func(may, _ bool) {
		if err := a.set.Set(map[string]any{"agentsMayWakeAndRelease": may}); err != nil {
			a.agentMay.Set(false) // what cannot be written down would be another after a restart
			a.flash("没能保存这个开关：" + shortErr(err))
		}
	})
	a.quitDialog()
	ui.AlertDialog(a.askRelease, "释放全部 Colab 实例？", "会立即停止扣费；正在进行的对话都会断开。",
		ui.AlertButton{Label: "取消"}, ui.AlertButton{Label: "释放", OnClick: a.on(a.release)})
	// With nothing serving there is nothing to switch from: it is a first load.
	ui.DynamicOn(a.follow(func() bool { _, _, online := a.servedModel(); return online }), func(online bool) {
		title, yes := "加载 ", "加载"
		if online {
			title, yes = "切换到 ", "切换"
		}
		ui.AlertDialog(a.askSwitch, a.follow(func() string { return title + a.modelName(a.switchTarget) + "？" }), a.follow(a.switchCost),
			ui.AlertButton{Label: "取消"}, ui.AlertButton{Label: yes, OnClick: a.on(func() { a.switchTo(a.switchTarget) })})
	})
}

// switchCost says what loading another model costs: what stops, and how long it takes.
func (a *App) switchCost() string {
	id, cur, _ := a.servedModel()
	if m := a.modelByID(id); m != nil {
		cur = m.Name
	}
	if cur == "" {
		return "下载并装载要几分钟。"
	}
	return "云端正在运行 " + cur + "，切换会先停掉它，正在进行的对话会中断。新模型下载并装载要几分钟。"
}

// question is what confirmHere asks: what is about to happen, what it costs, and the
// answer that does it.
type question struct {
	title, cost, yes func() string
	danger           bool
	do               func()
}

// confirmHere asks about one action in a small panel under the button that started it:
// what it costs and the two answers. A click elsewhere or Escape is a no.
func (a *App) confirmHere(anchor ui.Element, open *ui.Signal[bool], q question) {
	ui.Popover(anchor, open, func(ui.Element) {
		ui.Column().Style(s.Width(300), s.Padding(14), s.Gap(10)).Children(func() {
			words(a.follow(q.title), 14, pal.Text, s.FontWeight(650), s.Balance(true))
			words(a.follow(q.cost), 13, pal.Text2, s.Pretty(true))
			ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
				a.button("取消", button{look: is(ghost), do: func() { open.Set(false) }}, s.Padding(4, 12))
				kind := outline
				if q.danger {
					kind = danger
				}
				a.button(a.follow(q.yes), button{look: is(kind), do: func() {
					open.Set(false)
					q.do()
				}}, s.Padding(4, 12))
			})
		})
	})
}

// clearLogs empties the log at once and offers to take it back.
func (a *App) clearLogs() {
	local, server := a.logs, a.serverLog
	a.logs, a.serverLog = nil, nil
	a.say("已清空日志", func() {
		a.logs = append(local, a.logs...)
		if a.serverLog == nil { // else the next poll already brought the server's lines back
			a.serverLog = server
		}
	})
}

// ─── Small pieces in the Anthropic look ───────────────────────────────────────

// words is a text of the console: its size, its color (which goes with the theme) and
// whatever else sets it apart.
func words[V ui.StringValue, C s.ColorValue](v V, size float32, col C, attrs ...s.Attr) ui.Element {
	return ui.Text(v).Style(s.FontSize(size), s.TextColor(col), themeMotion).Style(attrs...)
}

// title is a heading, in the face the style has for them.
func title(text string, size float32, attrs ...s.Attr) ui.Element {
	return words(text, size, pal.Text, titleFace(is(size))).Style(attrs...)
}

// pill is a status badge. Its tint eases to a new state's color, its width springs to
// fit the new word, and the word crossfades with a short blur.
func (a *App) pill(state func() (string, s.Color)) {
	col := a.follow(func() s.Color { _, c := state(); return c })
	ui.Box().Style(s.Padding(3, 10), s.Radius(999), s.Background(func() s.Color { return col().Alpha(0.16) }),
		ui.Animate(&ui.Transition{Colors: true, Width: true, Animation: springSize})).Children(func() {
		words(a.follow(func() string { text, _ := state(); return text }), 12, col, s.FontWeight(600), s.NoWrap(true), colorMotion).
			ContentTransition(crossfade)
	})
}

// look is a kind of button, from loudest to quietest. ink is the one step that comes next
// and there is one of it on screen; outline is what can be done besides; ghost is a tool;
// danger and warn say what a click costs or how soon it is needed. gray is any of them
// while it cannot be used: no fill, no border, muted text, and nothing under the pointer.
type look int

const (
	outline look = iota
	ink
	ghost
	danger
	warn
	gray
)

var (
	buttonShape = s.Of(s.Padding(7, 16), s.Radius(8), s.BorderWidth(1), s.FontSize(13), s.FontWeight(600), colorMotion)
)

func face(bg, hover, fg, border s.Color) s.Attr {
	return s.Of(s.Background(bg), s.Hover(s.Background(hover)), s.Pressed(s.Background(hover)), s.TextColor(fg), s.BorderColor(border))
}

// button is what a button does and when it can. off says why it cannot be used now, ""
// when it can (nil: always); tip is its tooltip while it can.
type button struct {
	look     func() look // outline when nil
	off, tip func() string
	do       func()
}

// button makes a button: colors ease on hover, and a press sinks it slightly on a spring
// that bounces back on release. One that cannot be used now is grayed out and says why
// under the pointer. It is not Disabled, which would also dim it and take it out of the
// keyboard's way: it stays hoverable and a click does nothing.
func (a *App) button[V ui.StringValue](label V, b button, attrs ...s.Attr) ui.Element {
	off := func() string {
		if b.off == nil {
			return ""
		}
		return b.off()
	}
	usable := func() bool { return off() == "" }
	el := ui.Button(label).Style(buttonShape, s.Dynamic(a.follow(func() s.Attr {
		switch {
		case !usable():
			return looks[gray]
		case b.look == nil:
			return looks[outline]
		}
		return looks[b.look()]
	}))).Style(attrs...)
	if b.off != nil {
		el.AccessDisabled(a.follow(func() bool { return !usable() }))
	}
	if b.off != nil || b.tip != nil {
		el.Tooltip(a.follow(func() string {
			if why := off(); why != "" || b.tip == nil {
				return why
			}
			return b.tip()
		}))
	}
	press(el, el, 0.96, usable)
	return el.OnClick(a.on(func() {
		if usable() {
			b.do()
		}
	}))
}

// wakeButton is one button of two halves: its label wakes the remembered GPU, its arrow
// opens a menu of the others and of grabbing one when Colab has none free. The row draws the face and the halves only tint it, so the
// two are one shape whatever line heights their contents have: as two buttons side by
// side, the label and a "▾" came out 35 and 33 DIPs high in the real window, with a seam
// between them. The arrow is drawn, not a glyph, and a short rule parts the halves. It is
// filled as the step that comes next, and gray, saying why, while a wake cannot start.
func (a *App) wakeButton() {
	kind := func() look {
		// Filled only as the next step: a model already answering on the tailnet makes the
		// chat the next step and this a plain button.
		_, _, online := a.servedModel()
		switch {
		case a.wakeOff() != "":
			return gray
		case online:
			return outline
		}
		return ink
	}
	fg := a.follow(func() s.Color { return splitColors(kind()).fg })
	usable := func() bool { return a.wakeOff() == "" }
	half := s.Dynamic(a.follow(func() s.Attr { return splitColors(kind()).half }))
	tip := func(text string) func() string {
		return a.follow(func() string {
			if why := a.wakeOff(); why != "" {
				return why
			}
			return text
		})
	}
	var body ui.Element
	row := ui.Row().Style(s.Grow(1), s.Align(s.Stretch), s.Radius(8), s.Overflow(s.Clip), s.BorderWidth(1),
		s.Dynamic(a.follow(func() s.Attr { return splitColors(kind()).row })), colorMotion).Children(func() {
		body = ui.ButtonBase().Style(half, s.Grow(1), s.Padding(7, 12, 7, 15), colorMotion).
			AccessDisabled(a.follow(func() bool { return !usable() })).Tooltip(tip("")).
			OnClick(a.on(func() {
				if usable() {
					a.wake()
				}
			})).Children(func() {
			words(a.follow(func() string { return "唤醒 " + a.gpu }), 13, fg, s.FontWeight(600), s.SingleLine(true), colorMotion)
		})
		ui.Box().Style(s.Width(1), s.Margin(8, 0), s.Background(func() s.Color { return fg().Alpha(0.22) }), colorMotion)
		ui.DynamicOn(a.follow(usable), func(usable bool) {
			arrow := ui.ButtonBase().Style(half, s.Width(30), colorMotion).Label("选择 GPU 型号").AccessDisabled(!usable).
				Tooltip(tip("选择唤醒时申请的 GPU 型号")).Children(func() {
				mark := ui.Box().Style(s.Size(10, 6))
				col := tone(mark, fg)
				mark.Draw(func(pt *ui.Painter, r ui.Rect) {
					pt.StrokePolyline([][2]float32{{r.X + 1, r.Y + 1}, {r.X + 5, r.Y + 5}, {r.X + 9, r.Y + 1}}, 1.6, col())
				})
			})
			if usable {
				arrow.Menu(func(m *ui.Menu) {
					for _, g := range gpuChoices {
						m.Item(g).Radio(g == a.gpu).OnClick(a.on(func() { a.setGPU(g) }))
					}
					m.Separator()
					m.Item("一直抢 " + a.gpu + "，直到分到").OnClick(a.on(a.startGrab))
				})
			}
		})
	})
	press(body, row, 0.97, usable)
}

// splitColors are the looks wakeButton takes: of its row, of a half, and of what is on it.
type splitLook struct {
	row, half s.Attr
	fg        s.Color
}

func splitColors(l look) splitLook {
	return map[look]splitLook{
		ink:     {splitFace(pal.Ink, pal.Ink), splitHalf(pal.InkHover), pal.InkText},
		outline: {splitFace(pal.Raised.Alpha(0), pal.BorderStrong), splitHalf(pal.Raised), pal.Text},
		gray:    {splitFace(pal.Raised.Alpha(0), s.Transparent), s.Cursor(s.CursorDefault), pal.Off},
	}[l]
}

func splitFace(bg, border s.Color) s.Attr { return s.Of(s.Background(bg), s.BorderColor(border)) }

func splitHalf(hover s.Color) s.Attr {
	return s.Of(s.Background(hover.Alpha(0)), s.Hover(s.Background(hover)), s.Cursor(s.CursorPointer))
}

// doneStep stands where a step's button was once the step is done: dimmed and ticked, it
// keeps its place in the bar, so the session still reads from left to right.
func doneStep(label string, attrs ...s.Attr) ui.Element {
	return ui.Row().Style(s.Padding(7, 14), s.Radius(8), s.Gap(6), s.Justify(s.Center), s.Align(s.Center),
		s.BorderWidth(1), s.BorderColor(s.Transparent)).Style(attrs...).Label(label).Children(func() {
		tickMark(pal.Text3, 12)
		words(label, 13, pal.Text3, s.FontWeight(600), s.NoWrap(true))
	})
}

// busyButton stands where a button will be while its job runs: nothing to click, and a
// band of light travelling along its foot until the job is done.
func (a *App) busyButton(label func() string, attrs ...s.Attr) ui.Element {
	return ui.Row().Style(s.Padding(7, 16), s.Radius(8), s.Justify(s.Center), s.Align(s.Center), s.Overflow(s.Clip),
		s.Background(pal.Raised), s.BorderWidth(1), s.BorderColor(pal.Raised), themeMotion).Style(attrs...).
		Label(a.follow(label)).Children(func() {
		words(a.follow(label), 13, pal.Text2, s.FontWeight(600), s.FontFeatures("tnum"), s.NoWrap(true)).ContentTransition(numeric)
		band(0, s.Position(s.Absolute), s.Left(0), s.Right(0), s.Bottom(0), s.Height(2)).IgnoreInput(true)
	})
}

// card is the page's unit: a serif title, a quiet subtitle, an optional badge. It rises
// in order (nth) when its page shows, and its border brightens under the pointer.
func card(nth int, name, sub string, badge func(), body func()) ui.Element {
	box := ui.Column().Style(s.Padding(24), s.Gap(18), s.Radius(16), s.Background(pal.Card), s.BorderWidth(1),
		s.BorderColor(pal.Border), s.Hover(s.BorderColor(pal.BorderStrong)), colorMotion)
	arrive(box, time.Duration(nth)*stagger, false)
	return box.Children(func() {
		ui.Row().Style(s.Gap(12), s.Align(s.Start)).Children(func() {
			ui.Column().Style(s.Grow(1), s.Shrink(1), s.Gap(4)).Children(func() {
				title(name, 22, s.Balance(true))
				words(sub, 13, pal.Text3, s.Pretty(true))
			})
			if badge != nil {
				badge()
			}
		})
		body()
	})
}

// reading is what a metric shows now: its value, a word under it, its color, and what its
// tooltip explains.
type reading struct {
	value, sub string
	col        s.Color
	tip        string
}

// metric is a labeled value whose digits roll to each new one, as an odometer: up for what
// grows, down for what runs out.
func (a *App) metric(label string, size float32, read func() reading) ui.Element {
	return a.figure(label, size, read, true)
}

// clock is a metric that changes every second. Its digits do not roll: movement that never
// ends says nothing, and kept the window drawing for as long as a server was connected.
func (a *App) clock(label string, size float32, read func() reading) ui.Element {
	return a.figure(label, size, a.timed(read), false)
}

func (a *App) figure(label string, size float32, read func() reading, roll bool) ui.Element {
	r := ui.NewMemo(a.follow(read))
	return ui.Column().Style(s.Gap(3)).Tooltip(func() string { return r.Get().tip }).Children(func() {
		// Lines of a set height: beside each other, one in Chinese and one in Latin letters
		// would stand at different heights, their fonts asking for different ones.
		words(label, 12, pal.Text3, s.NoWrap(true), s.FixedLineHeight(17))
		value := words(func() string { return r.Get().value }, size, func() s.Color { return r.Get().col }, digits,
			s.NoWrap(true), s.FixedLineHeight(size*1.4), colorMotion)
		if roll {
			value.ContentTransition(numeric)
		}
		ui.Show(func() bool { return r.Get().sub != "" }, func() {
			words(func() string { return r.Get().sub }, 12, pal.Text3)
		})
	})
}

func thousands(v float64) string {
	s := fmt.Sprintf("%.2f", v)
	intPart, frac, _ := strings.Cut(s, ".")
	neg := strings.HasPrefix(intPart, "-")
	intPart = strings.TrimPrefix(intPart, "-")
	var b strings.Builder
	for i, r := range intPart {
		if i > 0 && (len(intPart)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(r)
	}
	out := b.String() + "." + frac
	if neg {
		out = "-" + out
	}
	return out
}

func hms(sec float64) string {
	d := time.Duration(sec) * time.Second
	return fmt.Sprintf("%02d:%02d:%02d", int(d.Hours()), int(d.Minutes())%60, int(d.Seconds())%60)
}

func ago(sec int) string {
	switch {
	case sec < 0:
		return "—"
	case sec < 60:
		return "刚刚"
	case sec < 3600:
		return fmt.Sprintf("%d 分钟前", sec/60)
	}
	return fmt.Sprintf("%d 小时前", sec/3600)
}

// modelLabel is a model's line in the switch menu.
func modelLabel(m *Model) string {
	if m.SizeGB <= 0 {
		return m.Name
	}
	return fmt.Sprintf("%s  ·  %.0f GB", m.Name, m.SizeGB)
}

// gpuVRAM is the G4's, in GB, which the models here are made for.
const gpuVRAM = 96

// modelSummary is the small line under a model's name in the left rail.
func modelSummary(tags []string, sizeGB float64) string {
	parts := append([]string{}, tags...)
	if sizeGB > 0 {
		size := fmt.Sprintf("%.0f GB", sizeGB)
		if sizeGB > gpuVRAM { // made to run with the rest in the machine's memory
			size += "（显存+内存）"
		}
		parts = append(parts, size)
	}
	return strings.Join(parts, " · ")
}
