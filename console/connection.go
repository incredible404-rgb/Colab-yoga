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
	a.runtimeCard()
	a.keepCard()
	a.serverCard()
	a.devicesCard()
	a.bridgeCard()
}

// option is one of a choice: its name, and what there is to know of it, if anything.
type option struct{ name, note string }

// choiceGlide is the identity of a choice's highlight, which slides from the option left to
// the one chosen, as the left rail's does.
type choiceGlide struct{ of string }

var (
	choiceRow  = s.Of(s.AlignSelf(s.Start), s.Align(s.Stretch), s.Padding(3), s.Gap(2), s.Radius(12), s.Background(pal.Panel), themeMotion)
	choiceItem = s.Of(s.Direction(s.Vertical), s.Align(s.Center), s.Justify(s.Center), s.Gap(1), s.Padding(7, 18), s.MinWidth(76),
		s.Radius(9), s.Cursor(s.CursorPointer), s.TextColor(pal.Text2), s.Hover(s.TextColor(pal.Text)), s.Checked(s.TextColor(pal.Text)), colorMotion)
)

// choice is a labeled row of options of which one is chosen: at reads which from the state,
// and choose hears of the user choosing another.
func (a *App) choice(label string, options []option, at func() int, choose func(int)) {
	sel := ui.NewSignal(ui.Untrack(at))
	ui.Watch(a.follow(at), func(i, _ int) { sel.Set(i) })
	glide := ui.Animate(&ui.Transition{Match: choiceGlide{label}, Animation: springPop, Position: true, Size: true, Colors: true})
	parts := ui.SegmentedBase(sel)
	parts.Group.Style(choiceRow).Label(label).OnChange(a.on(func() { choose(sel.Peek()) })).Children(func() {
		for i, o := range options {
			chosen := func() bool { return sel.Get() == i }
			parts.Segment().Style(choiceItem).Label(o.name).Children(func() {
				ui.Show(chosen, func() {
					ui.Box().Style(s.Position(s.Absolute), s.Size(s.Fill), s.ZIndex(-1), s.Radius(9), s.Background(pal.Hover), glide).IgnoreInput(true)
				})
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
				return a.redeployOff()
			}, tip: is("已有实例时复用同一台机器，只重启服务端；:8081 上的模型不受影响"), do: a.wake})
			ui.Show(a.follow(func() bool { return a.grab != nil }), func() { a.stopGrabButton() }, func() {
				a.grabButton(func() string { return "抢 " + a.gpu })
			})
		})
	})
}

func (a *App) serverCard() {
	card(3, "服务地址", "云端服务端的公网地址；丢了会自动从云端找回", nil, func() {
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
		a.serverVersionRow()
	})
}

// devicesCard is for a phone or another PC. This PC needs none of it.
func (a *App) devicesCard() {
	card(4, "从其他设备访问", "可选。这台电脑不用配置，手机和别的电脑要经过 Tailscale 私有网络。", nil, func() {
		ui.Row().Style(s.Gap(8)).Children(func() {
			ui.TextInput(a.tsURL).Placeholder("http://qwen.<你的网络>.ts.net:443").OnSubmit(a.on(a.saveAccessURLs)).
				Style(field, s.Grow(1), s.Shrink(1), s.MinWidth(120)).Label("Tailscale 地址")
			a.button("保存", button{do: func() {
				a.saveAccessURLs()
				a.flash("已保存 Tailscale 地址")
			}})
			a.button("怎么配置", button{look: is(ghost), do: func() { a.openURL(tailscaleGuide) }})
		})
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
			state := func() (s.Color, string) {
				switch {
				case a.mcpStarting:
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
