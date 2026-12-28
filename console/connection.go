package main

import (
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var gpuChoices = []string{"G4", "H100", "A100", "L4", "T4"}

// gpuOptions are gpuChoices with their memory, which decides what fits. (An A100 comes in two
// sizes; the bridge asks for the larger first.)
var gpuOptions = []option{{"G4", "96 GB"}, {"H100", "80 GB"}, {"A100", "40 / 80 GB"}, {"L4", "24 GB"}, {"T4", "16 GB"}}

var idleChoices = []int{15, 30, 60}

// connectionPage is what is set up now and then: the runtime, where its server is, when
// it is released, and the addresses of the ways in. The steps of a session (wake, load,
// chat, release) are in the top bar and the account at the foot of the left rail.
func (a *App) connectionPage() {
	a.pageHeader("连接", is("申请哪种机器、留多久，以及可选的接法。"))
	a.releaseBar()
	a.runtimeCard()
	a.keepCard()
	// Without a machine there is no server either, and nothing to say of it.
	ui.Show(a.follow(func() bool { return a.connected || a.waking || a.acct.Active > 0 || a.serverURL != "" && !a.gone() }), func() { a.serverCard() })
	a.devicesCard()
	a.bridgeCard()
}

// option is one of a choice: its name, and what there is to know of it, if anything.
type option struct{ name, note string }

// choice is a labeled row of options of which one is chosen: at reads which from the state,
// and choose hears of the user choosing another. The one chosen lights up in its place: a highlight
// that moves there would also be seen to fly when the page scrolls or is laid out anew.
func (a *App) choice(label string, options []option, at func() int, choose func(int)) {
	sel := ui.NewSignal(ui.Untrack(at))
	ui.Watch(a.follow(at), func(i, _ int) { sel.Set(i) })
	parts := ui.SegmentedBase(sel)
	item := s.Of(choiceItem, colorMotion)
	if label == "明暗" || label == "标题" {
		item = choiceItem
	}
	parts.Group.Style(choiceRow).Label(label).OnChange(a.on(func() {
		a.from(parts.Group)
		choose(sel.Peek())
		sel.Set(ui.Untrack(at)) // what it says is what is so
	})).Children(func() {
		for i, o := range options {
			chosen := func() bool { return sel.Get() == i }
			parts.Segment().Style(item).Label(o.name).Children(func() {
				ui.Text(o.name).Style(s.FontSize(13), s.FontWeight(600), s.NoWrap(true))
				if o.note != "" {
					words(o.note, 11, pal.Text3, s.When(chosen, s.TextColor(pal.Accent)), s.MaxWidth(300), s.SingleLine(true), colorMotion).Tooltip(o.note)
				}
			})
		}
	})
}

// field is the look of a text input that holds an address or a code.
var field = s.Of(s.Font(fontMono), s.FontSize(13))

func (a *App) runtimeCard() {
	card(1, "云端实例", "机房由 Google 按空闲分配，不能指定", nil, func() {
		ui.Row().Style(s.Wrap(true), s.GapX(32), s.GapY(12), s.Align(s.Start)).Children(func() {
			a.metric("运行中的实例", 20, func() reading { return reading{value: fmt.Sprintf("%d 台", a.acct.Active), col: pal.Text} })
			a.fact("机房", 20, func() reading {
				if code, region := regionOf(a.acct.Endpoint); code != "" && a.acct.Active > 0 {
					return reading{value: strings.TrimSpace(region + " " + code), col: pal.Text}
				}
				return reading{value: "—", col: pal.Text}
			})
			a.fact("GPU", 20, func() reading {
				if a.acct.Accel == "" || a.acct.Active == 0 {
					return reading{value: "—", col: pal.Text}
				}
				return reading{value: a.acct.Accel, col: pal.Text}
			})
		})
		ui.Column().Style(s.Gap(8)).Children(func() {
			// A grab holds on to the GPU it set out for: what is chosen now is for the next.
			words(a.follow(func() string {
				if a.waking {
					return "下次申请的 GPU"
				}
				return "申请哪种 GPU"
			}), 12, pal.Text3)
			a.choice("GPU 型号", gpuOptions, func() int { return max(0, slices.Index(gpuChoices, a.gpu)) },
				func(i int) { a.setGPU(gpuChoices[i]) })
		})
		a.wakeLoadChoice()
		ui.Row().Style(s.Gap(8), s.Wrap(true)).Children(func() {
			a.button(a.follow(func() string {
				switch {
				case a.waking && a.grab == nil && !a.redeploying:
					// as it was: the bar and the card say how it goes, and nothing here moves
				case a.acct.Active > 0:
					return "重新部署后端"
				}
				return "唤醒 " + a.gpu
			}), button{off: func() string {
				switch {
				case a.grab != nil:
					return "正在抢机器，抢到会自动部署"
				case a.waking:
					return "正在唤醒并部署"
				}
				return a.redeployOff()
			}, tip: is("已有实例时复用同一台机器，只重启后端；:8081 上的模型不受影响"), do: a.wake})
			ui.Show(a.follow(func() bool { return a.grab != nil }), func() { a.stopGrabButton() }, func() {
				a.grabButton(func() string { return "一直抢 " + a.gpu })
			})
		})
	})
}

func (a *App) serverCard() {
	card(3, "Colab 上的后端", "跑在那台机器上的程序，管加载模型和到点释放。平时不用管，断了会自己连回来。", nil, func() {
		discovering := a.lasting(func() bool { return a.discovering })
		state := func() (s.Color, string) {
			switch {
			case a.connected:
				return pal.Success, "已连接"
			case discovering():
				return pal.Warning, "正在连接…"
			case a.serverURL == "" || a.gone():
				return pal.Muted, "没有实例"
			}
			return pal.Danger, "连不上，正在自动重试"
		}
		ui.Row().Style(s.Gap(8)).Children(func() {
			a.statusDot(func() s.Color { col, _ := state(); return col }, 7, discovering)
			words(a.follow(func() string { _, text := state(); return text }), 13, pal.Text2, s.Grow(1)).ContentTransition(crossfade)
			a.button("重新连接", button{off: func() string {
				switch {
				case a.discovering:
					return "正在连接…"
				case a.acct.Active == 0 && !a.connected:
					return "没有实例"
				}
				return ""
			}, do: func() { a.discover(true) }}, s.Padding(4, 12), s.FontSize(12))
		})
		a.serverVersionRow()
	})
}

// devicesCard is for a phone or another PC. This PC needs none of it.
func (a *App) devicesCard() {
	card(4, "从其他设备访问", "可选。这台电脑不用配置，手机和别的电脑要经过 Tailscale 私有网络。", nil, func() {
		ui.Row().Style(s.Gap(8)).Children(func() {
			ui.TextInput(a.tsURL).Placeholder("http://qwen.<你的网络>.ts.net:443").OnSubmit(a.on(a.saveAccessURLs)).
				Style(field, s.Grow(1), s.Shrink(1), s.MinWidth(120)).Label("Tailscale 地址")
			a.button("保存", button{do: a.saveAccessURLs})
			a.button("怎么配置", button{look: is(ghost), do: func() { a.openURL(tailscaleGuide) }})
		})
		a.failure(func() bool { return a.tsErr != "" }, func() string { return "没有保存，重启后会丢：" + a.tsErr }, "再试一次", a.saveAccessURLs)
	})
}

const tailscaleGuide = llmServicePage + "/blob/main/references/tailscale-serve.md"

// bridgeCard is the other direction: the model in the cloud working on this PC.
func (a *App) bridgeCard() {
	card(5, "让云端的模型用这台电脑", "可选。网页对话里的模型可以读写文件、运行命令，权限和你自己一样，只在信得过模型时打开。", nil, func() {
		ui.Column().Style(s.Gap(6)).Children(func() {
			words("默认文件夹", 12, pal.Text3)
			ui.Row().Style(s.Gap(8)).Children(func() {
				ui.TextInput(a.mcpRoot).Placeholder(`C:\Users\…\Documents`).OnSubmit(a.on(a.saveMCPRoot)).
					Style(field, s.Grow(1), s.Shrink(1), s.MinWidth(120)).Label("默认文件夹")
				a.button("保存", button{off: func() string {
					if a.mcpStarting {
						return "正在启动，稍等"
					}
					return ""
				}, do: a.saveMCPRoot})
				a.button("打开", button{look: is(ghost), do: func() { a.openFolder(a.mcpRoot.Peek()) }})
			})
		})
		ui.Row().Style(s.Gap(8)).Children(func() {
			working := a.lasting(func() bool { return a.mcpStarting })
			state := func() (s.Color, string) {
				switch {
				case working():
					return pal.Warning, "正在处理…"
				case a.mcpStartErr != "":
					return pal.Danger, a.mcpStartErr
				case a.access.MCPUp:
					return pal.Success, "本机这一头在运行"
				}
				return pal.Muted, "没有打开"
			}
			a.dot(func() s.Color { col, _ := state(); return col }, 7)
			words(a.follow(func() string { _, text := state(); return text }), 13, pal.Text2, s.Grow(1), s.Shrink(1), s.MinWidth(0), s.Pretty(true)).ContentTransition(crossfade)
			a.button(a.follow(func() string {
				if a.access.MCPUp {
					return "停止"
				}
				return "启动"
			}), button{off: func() string {
				if a.mcpStarting {
					return "稍等"
				}
				return ""
			}, do: func() {
				if a.access.MCPUp {
					a.stopMCP()
				} else {
					a.startMCP()
				}
			}})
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
