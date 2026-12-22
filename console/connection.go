package main

import (
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var gpuChoices = []string{"G4", "H100", "A100", "L4", "T4"}
var idleChoices = []int{15, 30, 60, 0}

// connectionPage is what is set up now and then: the runtime, where its server is, when
// it is released, and the addresses of the ways in. The steps of a session (wake, load,
// chat, release) are in the top bar and the account at the foot of the left rail.
func (a *App) connectionPage() {
	a.pageHeader("连接", is("云端实例、服务地址、自动释放和接入地址。"))
	a.runtimeCard()
	a.serverCard()
	a.idleCard()
	a.urlsCard()
}

// choice is a row of which one is chosen: at reads which from the state, and choose hears
// of the user choosing another.
func (a *App) choice(name string, labels []string, at func() int, choose func(int)) {
	sel := ui.NewSignal(at())
	ui.Watch(a.follow(at), func(i, _ int) { sel.Set(i) })
	ui.Segmented(sel, labels...).Style(s.AlignSelf(s.Start)).Label(name).OnChange(a.on(func() { choose(sel.Peek()) }))
}

// field is the look of a text input that holds an address or a code.
var field = s.Of(s.Font(fontMono), s.FontSize(13))

func (a *App) runtimeCard() {
	card(1, "云端实例", "机房由 Google 按空闲分配，不能指定", nil, func() {
		ui.Row().Style(s.Wrap(true), s.GapX(32), s.GapY(12), s.Align(s.Start)).Children(func() {
			a.metric("运行中的实例", 20, func() reading { return reading{value: fmt.Sprintf("%d 台", a.acct.Active), col: pal.Text} })
			a.metric("机房", 20, func() reading {
				if code, region := regionOf(a.acct.Endpoint); code != "" {
					return reading{value: strings.TrimSpace(region + " " + code), col: pal.Text}
				}
				return reading{value: "—", col: pal.Text}
			})
			a.metric("GPU", 20, func() reading {
				if a.acct.Accel == "" {
					return reading{value: "—", col: pal.Text}
				}
				return reading{value: a.acct.Accel, col: pal.Text}
			})
		})
		words("唤醒时申请的 GPU", 12, pal.Text3)
		a.choice("GPU 型号", gpuChoices, func() int { return max(0, slices.Index(gpuChoices, a.gpu)) },
			func(i int) { a.setGPU(gpuChoices[i]) })
		ui.Row().Style(s.Gap(8), s.Wrap(true)).Children(func() {
			a.button(a.follow(func() string {
				switch {
				case a.waking && a.grab == nil:
					return "唤醒部署中…"
				case a.acct.Active > 0:
					return "重新部署服务端"
				}
				return "唤醒实例并部署"
			}), button{off: func() string {
				switch {
				case a.grab != nil:
					return "正在抢机器，抢到会自动部署"
				case a.waking:
					return "正在唤醒并部署"
				}
				return a.wakeOff()
			}, tip: is("已有实例时复用同一台机器，只重启服务端；:8081 上的模型不受影响"), do: a.wake})
			ui.Show(a.follow(func() bool { return a.grab != nil }), func() { a.stopGrabButton() }, func() {
				a.grabButton(func() string { return "抢 " + a.gpu })
			})
		})
	})
}

func (a *App) serverCard() {
	card(2, "服务地址", "云端服务端的公网地址；丢了会自动从云端找回", nil, func() {
		ui.Row().Style(s.Gap(8)).Children(func() {
			ui.TextInput(a.urlDraft).Placeholder("https://xxxx.gradio.live（留空点「找回」）").
				OnSubmit(a.on(func() { a.setServerURL(a.urlDraft.Peek(), true) })).
				Style(field, s.Grow(1), s.Shrink(1), s.MinWidth(120)).Label("服务地址")
			a.button("连接", button{do: func() {
				if url := a.urlDraft.Peek(); strings.TrimSpace(url) == "" {
					a.discover(true)
				} else {
					a.setServerURL(url, true)
				}
			}})
			a.button("从云端找回", button{off: func() string {
				if a.discovering {
					return "正在从云端找回…"
				}
				return ""
			}, do: func() { a.discover(true) }})
		})
		state := func() (s.Color, string) {
			switch {
			case a.connected:
				return pal.Success, "已连接"
			case a.discovering:
				return pal.Warning, "正在从云端找回…"
			case a.serverURL == "":
				return pal.Muted, "没有地址"
			}
			return pal.Danger, fmt.Sprintf("连不上（已失败 %d 次）", a.failures)
		}
		ui.Row().Style(s.Gap(8)).Children(func() {
			a.statusDot(func() s.Color { col, _ := state(); return col }, 7, func() bool { return a.discovering })
			words(a.follow(func() string { _, text := state(); return text }), 13, pal.Text2).ContentTransition(crossfade)
		})
	})
}

func (a *App) idleCard() {
	card(3, "自动释放", "闲置这么久没人用就释放实例，网页 / Magpie / MCP 的对话都算在用", nil, func() {
		a.choice("自动释放", []string{"15 分钟", "30 分钟", "60 分钟", "关闭"}, func() int {
			if i := slices.Index(idleChoices, a.idleMin); i >= 0 {
				return i
			}
			return 1
		}, func(i int) { a.setIdle(idleChoices[i]) })
		ui.Show(a.follow(func() bool { return a.idleMin == 0 }), func() {
			words("关闭后会一直计费直到你手动释放（后台保活最多撑 24 小时）。", 13, pal.Warning, rowMotion)
		})
	})
}

func (a *App) urlsCard() {
	card(4, "接入地址", "网页对话与 API 走 Tailscale Service；MCP 桥在本机", nil, func() {
		input := func(label, hint string, v *ui.Signal[string]) {
			ui.Column().Style(s.Gap(6)).Children(func() {
				words(label, 12, pal.Text3)
				ui.TextInput(v).Placeholder(hint).Style(field).Label(label)
			})
		}
		input("Tailscale Service 地址", "http://qwen.<tailnet>.ts.net:443", a.tsURL)
		input("本机 MCP 桥", "http://127.0.0.1:3426", a.mcpURL)
		input("工作目录", `C:\Users\…\Documents`, a.mcpRoot)
		ui.Row().Style(s.Gap(8)).Children(func() {
			a.button("保存", button{do: func() {
				a.saveAccessURLs()
				a.flash("已保存接入地址")
			}})
			a.button("打开工作目录", button{do: func() { a.openFolder(a.mcpRoot.Peek()) }})
		})
	})
}

func maskEmail(e string) string {
	user, domain, ok := strings.Cut(e, "@")
	if !ok || len(user) < 4 {
		return e
	}
	return user[:3] + "…@" + domain
}
