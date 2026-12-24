package main

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/chart"
)

func (a *App) dashboard() {
	a.pageHeader("仪表盘", a.dashboardSubtitle)
	a.reminderBar()
	// Two cards side by side, wrapping under each other when the window is narrow. The
	// model card comes first: a wake and a model load show their progress in it, and in a
	// small window the second card is below the fold.
	half := s.Of(s.Basis(420), s.Grow(1), s.Shrink(1), s.MinWidth(340))
	ui.Row().Style(s.Wrap(true), s.Gap(20), s.Align(s.Stretch)).Children(func() {
		a.modelCard().Style(half)
		a.billCard().Style(half)
	})
	// Charts of nothing say nothing: the hardware card shows once a server reports.
	ui.Show(a.follow(a.reporting), a.hardwareCard)
	a.accessCard()
}

// reporting: a server is connected and has said how it is.
func (a *App) reporting() bool { return a.connected && a.status != nil }

func (a *App) dashboardSubtitle() string {
	st := a.status
	if a.connected && st != nil && st.Uptime > 0 {
		now := a.now()
		up := a.uptimeAt(now)
		since := now.Add(-time.Duration(up * float64(time.Second))).Format("15:04")
		return fmt.Sprintf("这台 GPU %s 分配给你，已运行 %s。", since, hms(up))
	}
	return ""
}

// ─── Bill ─────────────────────────────────────────────────────────────────────

// ledgerLive: the ledger shows a billing session and no newer account reading says nothing is
// assigned any more (a release reaches the account poll before the keeper notices it).
func (a *App) ledgerLive(now time.Time) bool {
	return a.ledger.Live(now) && !(a.acct.Known && a.acct.Active == 0 && a.acctAt.After(a.ledger.CheckedAt))
}

// officialRate is Colab's advertised CU/h for what is assigned now.
func (a *App) officialRate() float64 {
	if a.acct.Burn > 0 {
		return a.acct.Burn
	}
	if a.ledgerLive(a.now()) && a.ledger.OfficialRate > 0 {
		return a.ledger.OfficialRate
	}
	if a.status != nil && a.connected {
		return a.status.Burn
	}
	return 0
}

// burnRate is what the ledger shows being charged once it has enough settlements, else the
// advertised rate; measured says which, steps how many settlements the measurement spans.
func (a *App) burnRate(now time.Time) (rate float64, measured bool, steps int) {
	if a.ledgerLive(now) {
		if r, n, ok := a.ledger.MeasuredRate(); ok {
			return r, true, n
		}
	}
	return a.officialRate(), false, 0
}

// balance is the newer of the account poll and the keeper's ledger reading.
func (a *App) balance() float64 {
	if !a.ledger.CheckedAt.IsZero() && a.ledger.CheckedAt.After(a.acctAt) {
		return a.ledger.Balance
	}
	return a.acct.Balance
}

// sinceStatus is how long ago the status arrived, capped so a stalled poll does not run the
// countdown and the uptime on indefinitely.
func (a *App) sinceStatus(now time.Time) float64 {
	if a.statusAt.IsZero() {
		return 0
	}
	return min(max(0, now.Sub(a.statusAt).Seconds()), 60)
}

func (a *App) idleRemainingAt(now time.Time) float64 {
	return max(0, a.status.IdleRemaining-a.sinceStatus(now))
}

func (a *App) uptimeAt(now time.Time) float64 {
	return a.status.Uptime + a.sinceStatus(now)
}

// pendingCU estimates what has run since the ledger last settled and is not deducted yet:
// the shown rate times the time since the last settlement (or since the session began). It
// is capped at ledgerPendingCap so settlements that stop arriving do not grow it unbounded.
func (a *App) pendingCU(now time.Time) float64 {
	if !a.ledgerLive(now) {
		return 0
	}
	from := a.ledger.LastSettle()
	if from.IsZero() {
		from = a.ledger.Session.StartAt
	}
	if from.IsZero() {
		return 0
	}
	rate, _, _ := a.burnRate(now)
	return rate * min(max(0, now.Sub(from)), ledgerPendingCap).Hours()
}

func agoText(d time.Duration) string {
	if d < time.Minute {
		return "不到 1 分钟前"
	}
	return fmt.Sprintf("%d 分钟前", int(d.Minutes()))
}

func (a *App) billCard() ui.Element {
	return card(2, "算力账单", "余额与扣费以 Colab 官方账本的实际扣减为准", func() {
		a.pill(func() (string, s.Color) {
			if burn, _, _ := a.burnRate(a.now()); (a.connected || a.acct.Active > 0) && burn > 0 {
				return "计费中", pal.Accent
			}
			return "未计费", pal.Muted
		})
	}, func() {
		a.metric("账户余额", 38, a.timed(a.balanceReading))
		ui.Row().Style(s.Wrap(true), s.GapX(36), s.GapY(14), s.Align(s.Start)).Children(func() {
			a.metric("扣费速率", 20, a.rateReading)
			a.clock("本次运行", 20, func() reading {
				if !a.reporting() {
					return reading{value: "—", col: pal.Text3}
				}
				return reading{value: hms(a.uptimeAt(a.now())), col: pal.Text, tip: "从这台 GPU 分配给你（开始计费）算起"}
			})
			a.metric("本次已花", 20, a.timed(a.spentReading))
		})
		a.usageBlock()
		a.creditsBlock()
		a.idleBlock()
		ui.Row().Style(s.Gap(8)).Children(func() {
			keeper := func() (s.Color, string) {
				switch {
				case a.keeper.Alive:
					return pal.Success, "后台保活运行中：关掉这个窗口也不影响 GPU"
				case a.connected:
					return pal.Warning, "后台保活没在跑，几十秒内会自动启动"
				}
				return pal.Muted, "没有实例时不需要保活"
			}
			a.dot(func() s.Color { col, _ := keeper(); return col }, 7)
			words(a.follow(func() string { _, text := keeper(); return text }), 13, pal.Text2).ContentTransition(crossfade)
		})
	})
}

func (a *App) balanceReading() reading {
	r := reading{value: "—", col: pal.Text, tip: "Colab 官方账本余额。账本约每 5 分钟结算一次，结算之间余额不动"}
	now := a.now()
	if stamp := a.balanceStamp(now); stamp != "" {
		r.value, r.sub = thousands(a.balance())+" CU", stamp
		return r
	}
	if !a.acct.Known || !a.acct.LoggedIn {
		return r
	}
	r.value = thousands(a.balance()) + " CU"
	var sub []string
	if burn, _, _ := a.burnRate(now); burn > 0 {
		sub = append(sub, fmt.Sprintf("按当前速率约可用 %.0f 小时", a.balance()/burn))
	}
	if a.ledgerLive(now) {
		if last := a.ledger.LastSettle(); !last.IsZero() {
			sub = append(sub, "上次结算 "+agoText(now.Sub(last)))
		} else {
			sub = append(sub, "官方账本约每 5 分钟结算一次")
		}
	}
	r.sub = strings.Join(sub, " · ")
	return r
}

func (a *App) rateReading() reading {
	burn, measured, steps := a.burnRate(a.now())
	r := reading{value: fmt.Sprintf("%.2f CU/h", burn), col: pal.Text,
		tip: "Colab 官方报价。账本结算满 3 次（开机约 20 分钟）后改用余额实际扣减算出的速率"}
	if burn > 0 {
		r.col, r.sub = pal.Accent, "官方报价"
	}
	if measured {
		r.sub = "账本实测"
		r.tip = fmt.Sprintf("按官方账本最近 %d 次结算的实际扣减算出；Colab 官方报价 %.2f CU/h", steps, a.officialRate())
	}
	return r
}

func (a *App) spentReading() reading {
	now, led := a.now(), a.ledger
	pending := ""
	if cu := a.pendingCU(now); cu >= 0.01 {
		pending = fmt.Sprintf(" · 约 %.2f 待结算", cu)
	}
	switch live := a.ledgerLive(now); {
	case live && led.Session.Exact:
		return reading{value: fmt.Sprintf("%.2f CU", led.Spent()), sub: "账本实扣" + pending, col: pal.Text,
			tip: fmt.Sprintf("开机前余额 %s − 当前余额。账本约每 5 分钟结算；「待结算」是上次结算以来按当前速率估的、还没扣的部分；释放时最后这段实测没有被扣", thousands(led.Session.StartBalance))}
	case live:
		return reading{value: fmt.Sprintf("≥ %.2f CU", led.Spent()), sub: "自 " + led.Session.StartAt.Format("15:04") + " 起实扣" + pending, col: pal.Text,
			tip: "没记录到开机前的余额，只算从这之后官方账本的实际扣减；「待结算」是还没扣的估计"}
	case a.reporting():
		return reading{value: fmt.Sprintf("≈ %.1f CU", a.uptimeAt(now)/3600*a.officialRate()), sub: "估算", col: pal.Text,
			tip: "运行时长 × 官方报价。后台保活记下账本后改为实扣"}
	}
	return reading{value: "—", col: pal.Text3}
}

func (a *App) idleBlock() {
	text := func() string { text, _ := a.keepLine(); return text }
	frac := func() float64 {
		_, f := a.keepLine()
		// In steps of about two DIPs: a bar that crept on every second would never rest.
		return math.Ceil(200*max(0, f)) / 200
	}
	ui.Column().Style(s.Gap(10), s.PaddingTop(16), hairline, themeMotion).Children(func() {
		words(a.timed(text), 13, pal.Text2, s.FontFeatures("tnum"), s.Pretty(true))
		ui.Show(a.follow(func() bool { _, f := a.keepLine(); return f >= 0 }), func() {
			a.gauge(frac, func() s.Color {
				switch held := a.kept().Mode == keepHold; {
				case held && frac() >= 1:
					return pal.Warning
				case !held && frac() < 0.2:
					return pal.Danger
				}
				return pal.Accent
			}, "留多久")
		})
	})
}

// ─── Current model ────────────────────────────────────────────────────────────

// wakeFailed: the last wake failed and nothing has come up or been tried since.
func (a *App) wakeFailed() bool { return a.wakeErr != "" && !a.waking && !a.connected }

// modelState is the badge of the model card.
func (a *App) modelState() (string, s.Color) {
	_, _, online := a.servedModel()
	busy := a.access.Llama.SlotsBusy
	if a.reporting() && a.status.LLM != nil {
		busy = a.status.LLM.SlotsBusy
	}
	switch {
	case a.grab != nil:
		return "抢机器中", pal.Warning
	case a.waking:
		return "唤醒中", pal.Warning
	case a.modelIs(modelStuck) && a.switching == "":
		return "没有反应", pal.Danger
	case a.loadingModel():
		return "加载中", pal.Warning
	case online && busy > 0:
		return "推理中", pal.Info
	case online:
		return "运行中", pal.Success
	case a.wakeFailed():
		return "唤醒失败", pal.Danger
	case a.connected:
		return "未加载", pal.Muted
	}
	return "未连接", pal.Muted
}

// headline is what the model card says first, and under it what that state needs: a line
// pointing at the next step in the top bar, or the time the job in flight has run.
type headline struct {
	text, hint, timer string
	size              float32
	col               s.Color
	model             bool // text names the model that serves
}

func (a *App) modelHeadline() headline {
	id, alias, online := a.servedModel()
	h := headline{text: "还没有实例", size: 22, col: pal.Text2, hint: "唤醒一台，几分钟后就能加载模型。没有空闲机器时，可以一直抢。"}
	switch m := a.modelByID(id); {
	case a.waking:
		h.text, h.col, h.hint, h.timer = a.wakeTitle(), pal.Text, "", a.wakeElapsed()
	case a.modelIs(modelStuck) && a.switching == "":
		h.text, h.hint = "模型没有反应", "进程还在，但 30 秒没有应答。可以重新加载它，或换一个。"
	case a.loadingModel():
		h.text, h.col, h.hint = "正在装载模型", pal.Text, "" // a load some other client began names no model
		if a.switching != "" {
			h.text = "正在装载 " + a.modelName(a.switching)
			if !a.switchAt.IsZero() {
				h.timer = mmss(a.now().Sub(a.switchAt).Seconds())
			}
		}
	case online && m != nil:
		h.text, h.size, h.col, h.hint, h.model = m.Name, 26, pal.Text, "", true
	case online:
		h.text, h.col, h.hint, h.model = alias, pal.Text, "", true
	case a.wakeFailed():
		h.text, h.col, h.hint = "唤醒失败", pal.Text, ""
	case a.connected && len(a.catalog) == 0:
		h.text, h.hint = "实例已就绪，还没有模型", "清单是空的。点左栏的「管理」添加，或把移除过的放回来；还没导出过清单就点「怎么导出」。"
	case a.connected:
		h.text, h.hint = "实例已就绪，还没有模型", "点顶栏的「加载模型」，默认选中上次用的那个，再点一次就开始。"
	case a.acct.Active > 0:
		h.text, h.hint = "实例在计费，服务端没连上", "正在自动找回服务地址；找不回就点顶栏的「重新部署」，会复用这台机器。"
	}
	return h
}

func (a *App) modelCard() ui.Element {
	return card(1, "当前模型", "云端 :8081 正在为网页、Magpie 和 MCP 服务的模型", func() { a.pill(a.modelState) }, func() {
		// One headline that morphs letter by letter as the state changes (Magic Move).
		h := ui.NewMemo(a.timed(a.modelHeadline))
		ui.Row().Style(s.Gap(12), s.Align(s.End)).Children(func() {
			// A model's name morphs into the next model's. A state's line only crossfades,
			// which is over well within the second a finished job has to come to rest.
			ui.DynamicOn(func() bool { return h.Get().model }, func(model bool) {
				change := crossfade
				if model {
					change = morph
				}
				text := func() string { return h.Get().text }
				ui.Text(text).Style(s.Font(fontSerif), s.FontSize(func() float32 { return h.Get().size }),
					s.TextColor(func() s.Color { return h.Get().col }), s.SingleLine(true), s.Grow(1), s.Shrink(1), s.MinWidth(60), colorMotion).
					Tooltip(text).ContentTransition(change)
			})
			ui.Show(func() bool { return h.Get().timer != "" }, func() {
				words(func() string { return h.Get().timer }, 13, pal.Text3, digits, s.NoWrap(true))
			})
		})
		ui.Show(func() bool { return h.Get().hint != "" }, func() {
			words(func() string { return h.Get().hint }, 13, pal.Text3, s.Pretty(true), liveMotion).ContentTransition(crossfade)
		})
		ui.Show(a.follow(func() bool { return a.noRuntime() && a.wakeErr == "" }), func() {
			ui.Row().Style(s.Gap(8), s.Wrap(true), liveMotion).Children(func() {
				a.button(a.follow(func() string { return "唤醒 " + a.gpu }), button{off: a.wakeOff, do: a.wake})
				a.grabButton(func() string { return "一直抢 " + a.gpu })
			})
		})
		a.jobRows()
		a.servedRows()
	})
}

// jobRows are the model card's rows of a job: the stages of a wake or a load, the latest
// line of it, and why a wake failed.
func (a *App) jobRows() {
	c, won, seen := ui.Current(), ui.NewSignal(false), a.grabs
	ui.Watch(a.follow(func() int { return a.grabs }), func(n, _ int) {
		if n != seen {
			seen = n
			won.Set(true)
			c.After(grabWon, func() { won.Set(false) })
		}
	})
	grabbing := func() bool { return won.Get() && a.waking || a.grab != nil }
	ui.Show(a.follow(grabbing), func() { a.grabRow(won) })
	ui.Show(a.follow(func() bool { return !grabbing() && (a.waking || a.wakeFailed()) }), func() {
		a.stageTrack(wakeStages, func() int { return a.wakeStage }, a.wakeFailed)
		// A line of progress is cut to one line; a reason is there to be read whole.
		line := a.follow(func() string {
			switch {
			case a.wakeFailed():
				return a.wakeErr
			case a.wakeLine == "":
				return "正在启动唤醒脚本…"
			}
			return a.wakeLine
		})
		words(line, 13, func() s.Color {
			a.rev.Get()
			if a.wakeFailed() {
				return pal.Danger
			}
			return pal.Text2
		}, s.SingleLine(a.follow(func() bool { return !a.wakeFailed() })), s.Pretty(true), liveMotion).
			Tooltip(line).ContentTransition(crossfade)
	})
	ui.Show(a.follow(a.wakeFailed), func() {
		ui.Row().Style(s.Gap(8), s.Wrap(true), liveMotion).Children(func() {
			// Stopped at the first stage, there was no machine: the way on is to keep asking.
			ui.Show(a.follow(func() bool { return a.wakeStage == 0 && a.acct.Active == 0 }), func() {
				a.grabButton(func() string { return "一直抢 " + a.gpu }, s.Padding(4, 12))
			})
			a.button("查看日志", button{do: func() { a.logsOpen, a.logsAlert = true, false }}, s.Padding(4, 12))
			a.button("知道了", button{look: is(ghost), do: func() { a.wakeErr = "" }}, s.Padding(4, 12))
		})
	})
	ui.Show(a.follow(func() bool { return a.loadingModel() && !a.waking && !a.wakeFailed() }), func() {
		a.stageTrack(loadStages, func() int {
			if a.reporting() && a.status.IsLoading && !a.status.IsDownloading {
				return 1
			}
			return 0
		}, is(false))
	})
}

// modelFacts are the chips under a model that serves: what the library says of it.
type modelFacts struct {
	id    string
	chips []string
}

// servedRows are the model card's rows of what serves: the model, the machine it is on, how
// busy it is, and what can be done to it.
func (a *App) servedRows() {
	serving := func() (id, alias string, online bool) {
		id, alias, online = a.servedModel()
		if a.loadingModel() {
			return "", "", false
		}
		return id, alias, online
	}
	alias := a.follow(func() string { _, alias, _ := serving(); return alias })
	ui.Show(func() bool { return alias() != "" }, func() {
		words(alias, 12, pal.Text3, s.Font(fontMono), s.SingleLine(true), liveMotion).Tooltip(alias).ContentTransition(morph)
	})
	ui.For(a.follow(func() []modelFacts {
		id, _, _ := serving()
		m := a.modelByID(id)
		if m == nil {
			return nil
		}
		f := modelFacts{id: m.ID, chips: append([]string(nil), m.Tags...)}
		if m.SizeGB > 0 {
			f.chips = append(f.chips, fmt.Sprintf("%.1f GB", m.SizeGB))
		}
		if n := a.ctxTokens(); n > 0 {
			f.chips = append(f.chips, fmt.Sprintf("%dK 上下文", n/1024))
		}
		return []modelFacts{f}
	}), func(f modelFacts) string { return f.id }, func(f modelFacts) {
		ui.Row().Style(s.Wrap(true), s.Gap(6), liveMotion).Children(func() {
			for _, text := range f.chips {
				chip(text)
			}
		})
	})
	ui.Show(a.follow(func() bool { return a.loadingModel() && a.status != nil }), func() {
		message := a.follow(func() string {
			if a.status == nil {
				return ""
			}
			return a.status.TaskMessage
		})
		ui.Column().Style(s.Gap(6), liveMotion).Children(func() {
			a.gauge(func() float64 {
				if a.status == nil || a.status.TaskProgress <= 0 {
					return -1 // nothing to measure yet: sweep instead of sitting at zero
				}
				return a.status.TaskProgress
			}, is(pal.Accent), "装载进度")
			words(message, 12, pal.Text3, s.FontFeatures("tnum"), s.SingleLine(true)).Tooltip(message).ContentTransition(numeric)
		})
	})
	ui.Show(a.follow(func() bool { return a.reporting() && a.status.VRAMTotal > 0 }), func() {
		vram := func() (used, total float64) {
			if a.status == nil {
				return 0, 0
			}
			return a.status.VRAMUsed, a.status.VRAMTotal
		}
		ui.Column().Style(s.Gap(6), liveMotion).Children(func() {
			ui.Row().Children(func() {
				words("显存", 12, pal.Text3, s.Grow(1))
				words(a.follow(func() string {
					used, total := vram()
					return fmt.Sprintf("%.1f / %.1f GB", used, total)
				}), 12, pal.Text, digits).ContentTransition(numeric)
			})
			a.gauge(func() float64 {
				used, total := vram()
				if total <= 0 {
					return 0
				}
				return used / total
			}, is(pal.ChartRAM), "显存占用")
		})
	})
	// With no server and no model answering there is nothing to count: no row of dashes.
	ui.Show(a.follow(func() bool { return a.reporting() || a.access.Llama.OK }), func() {
		ui.Row().Style(s.Wrap(true), s.GapX(32), s.GapY(12), liveMotion).Children(func() {
			llm := func() *LLMServer {
				if a.reporting() && a.status.LLM != nil && a.status.LLM.Online {
					return a.status.LLM
				}
				return nil
			}
			a.metric("推理槽位", 16, func() reading {
				r := reading{value: "—", col: pal.Text}
				if l := llm(); l != nil {
					r.value = fmt.Sprintf("%d / %d 忙", l.SlotsBusy, l.SlotsTotal)
				} else if a.access.Llama.OK {
					r.value = fmt.Sprintf("%d / %d 忙", a.access.Llama.SlotsBusy, a.access.Llama.SlotsTotal)
				}
				return r
			})
			a.metric("最近一次推理", 16, func() reading {
				if l := llm(); l != nil {
					return reading{value: ago(l.LastActiveAge), col: pal.Text}
				}
				return reading{value: "—", col: pal.Text}
			})
			a.metric("本机 MCP", 16, func() reading {
				text, col := a.mcpSummary(pal)
				return reading{value: text, col: col}
			})
		})
	})
	// Loading the first model and opening the chat are steps of the top bar; what is
	// left here is what is done to a model that runs.
	ui.Show(a.follow(func() bool { _, _, online := serving(); return online }), func() {
		ui.Row().Style(s.Gap(8), s.Wrap(true), liveMotion).Children(func() {
			ui.DynamicOn(a.follow(func() bool { return a.connected && len(a.catalog) > 0 }), func(can bool) {
				const label = "切换模型 ▾"
				if can {
					a.button(label, button{do: func() {}}).Menu(a.modelMenu)
					return
				}
				a.button(label, button{off: func() string {
					if !a.connected {
						return "云端服务端没连上"
					}
					return "模型库是空的"
				}})
			})
			unload := a.button("卸载", button{look: is(danger), off: func() string {
				if !a.connected {
					return "云端服务端没连上"
				}
				return ""
			}, do: func() { a.askUnload.Set(true) }})
			served := func() string { id, _, _ := a.servedModel(); return id }
			a.confirmHere(unload, a.askUnload, question{title: func() string { return "卸载 " + a.modelName(served()) + "？" },
				cost: is("释放显存，网页对话会断开；GPU 仍在计费，不用了请点「释放」。"), yes: is("确认卸载"), danger: true,
				do: func() { a.unload(served()) }})
		})
	})
}

func (a *App) ctxTokens() int {
	if st := a.status; st != nil && st.LLM != nil && st.LLM.NCtx > 0 && a.connected {
		return st.LLM.NCtx
	}
	return a.access.Llama.NCtx
}

// noRuntime: nothing runs that a way in could reach. What is down then is not a fault to
// show in red, only what a wake will bring up.
func (a *App) noRuntime() bool {
	return !a.connected && !a.waking && a.acct.Active == 0 && !a.access.Llama.OK
}

// mcpForwarded: a running server forwards the MCP to this PC (local_tailscale_ip is set).
func (a *App) mcpForwarded() bool {
	st := a.status
	return a.connected && st != nil && st.LLM != nil && st.LLM.MCP != nil && st.LLM.MCP.forwards()
}

// mcpQuiet: the local MCP is off and nothing asked for it, neither a reverse tunnel on a
// running instance nor a manual start that failed. It is optional, so that is no fault.
func (a *App) mcpQuiet() bool {
	return !a.access.MCPUp && a.mcpStartErr == "" && !a.mcpForwarded()
}

// mcpLocalOnly is the summary while the local MCP runs but no tunnel forwards to it.
const mcpLocalOnly = "本机已就绪 · 云端未转发"

func (a *App) mcpSummary(p Palette) (string, s.Color) {
	if a.access.At.IsZero() {
		return "检查中", p.Text3
	}
	if !a.access.MCPUp {
		if a.mcpQuiet() {
			return "未启用（可选）", p.Text3
		}
		return "本机服务没开", p.Danger
	}
	if st := a.status; st != nil && st.LLM != nil && st.LLM.MCP != nil && a.connected {
		b := st.LLM.MCP
		switch {
		case !b.forwards():
			return mcpLocalOnly, p.Text3
		case !b.Listening:
			return "云端转发没起", p.Danger
		case b.Reachable != nil && !*b.Reachable:
			return "云端连不到本机", p.Danger
		case b.Reachable != nil && *b.Reachable:
			return "已连通", p.Success
		}
		return "检查中", p.Text3
	}
	if !a.connected {
		return "本机已就绪 · 云端未连接", p.Text3
	}
	return "检查中", p.Text3
}

func chip(text string) {
	ui.Box().Style(s.Padding(3, 10), s.Radius(999), s.BorderWidth(1), s.BorderColor(pal.BorderStrong), themeMotion).Children(func() {
		words(text, 12, pal.Text2, s.NoWrap(true))
	})
}

// ─── Hardware ─────────────────────────────────────────────────────────────────

func (a *App) hardwareCard() {
	// A chart slides only a sample that came while the window had the keyboard and kept it.
	// Any other is drawn once, in its place, so that behind another window the charts stay up
	// to date at a frame a sample, and nothing jumps or plays late as the window comes back.
	active := ui.Current().WindowActive()
	settle := func() {
		if !active.Peek() {
			a.histSettled = a.histAt
		}
	}
	settle()
	ui.Watch(active.Get, func(bool, bool) { settle() })
	ui.Watch(a.follow(func() time.Time { return a.histAt }), func(time.Time, time.Time) { settle() })
	card(3, "硬件", "近 2 分钟走势，每 2.5 秒一个点", nil, func() {
		ui.Row().Style(s.Wrap(true), s.Gap(14), s.Align(s.Stretch)).Children(func() {
			a.sparkTile("GPU 显存", 0, pal.ChartVRAM, func(st *Status) (used, total float64) { return st.VRAMUsed, st.VRAMTotal })
			a.sparkTile("系统内存", 1, pal.ChartRAM, func(st *Status) (used, total float64) { return st.RAMUsed, st.RAMTotal })
			a.sparkTile("实例磁盘", 2, pal.ChartDisk, func(st *Status) (used, total float64) { return st.DiskUsed, st.DiskTotal })
		})
	})
}

// sparkTile shows one of the server's meters: what is used of it, and its course (hist[n]).
func (a *App) sparkTile(label string, n int, color s.Color, read func(*Status) (used, total float64)) {
	tile := ui.Column().Style(s.Basis(240), s.Grow(1), s.Shrink(1), s.MinWidth(200), s.Padding(14, 16), s.Gap(10), s.Radius(12),
		s.Background(pal.Raised))
	hoverLift(tile)
	tile.Children(func() {
		ui.Row().Children(func() {
			words(label, 13, pal.Text2, s.Grow(1))
			words(a.follow(func() string {
				if a.reporting() {
					if used, total := read(a.status); total > 0 {
						return fmt.Sprintf("%.1f / %.0f GB", used, total)
					}
				}
				return "—"
			}), 12, pal.Text, digits, s.NoWrap(true)).ContentTransition(numeric)
		})
		plot := ui.Box().Style(s.Height(64), s.Width(s.Fill))
		ui.OnCleanup(func() { a.plotVisible[n] = false })
		ui.Watch(a.follow(func() time.Time { return a.histAt }), func(time.Time, time.Time) {
			if a.plotVisible[n] {
				plot.Repaint()
			}
		})
		line, axis := steady(plot, color), steady(plot, pal.BorderStrong)
		plot.Draw(func(pt *ui.Painter, r ui.Rect) {
			// The ripple is outside the path clip. Visible also tells MyGo to
			// repaint on scroll, picking up the slide at the current frame time.
			const ripple = 12
			bounds := ui.Rect{X: r.X - ripple, Y: r.Y - ripple, W: r.W + 2*ripple + 1, H: r.H + 2*ripple}
			a.plotVisible[n] = !bounds.Intersect(pt.Visible()).Empty()
			if !a.plotVisible[n] {
				return
			}
			samples, col := a.hist[n], line()
			pt.Line(r.X, r.Y+r.H, r.X+r.W, r.Y+r.H, 1, axis())
			if len(samples) < 2 {
				return
			}
			// Each new sample slides in from the right edge rather than the line jumping
			// a step every 2.5 s, as a live chart scrolls; then a ring ripples from the
			// newest point. Computed from the clock, repainted without running a binding,
			// and only for the first 900 ms after a sample: still in between.
			k := float32(1)
			if dt := pt.Now().Sub(a.histAt); !a.histAt.Equal(a.histSettled) && !pt.ReduceMotion() && dt >= 0 && dt < sparkSlide {
				k = float32(dt) / float32(sparkSlide)
				pt.AnimationFrame()
			}
			step := float32(1) / float32(histLen-1)
			slide := (1 - easeStandard(min(1, k*1.3))) * step
			xs := make([]float32, len(samples))
			ys := make([]float32, len(samples))
			for i, v := range samples {
				xs[i] = 1 - float32(len(samples)-1-i)*step + slide
				ys[i] = float32(clamp01(v))
			}
			pt.Clip(r, 0, func() {
				pt.FillPathGradient(chart.Area(r, xs, nil, ys, chart.CurveMonotone), ui.LinearGradient{
					From: col.Alpha(0.26), To: col.Alpha(0.02), Angle: 180,
				})
				pt.StrokePath(chart.Line(r, xs, ys, chart.CurveMonotone), 2, col)
			})
			last := len(samples) - 1
			hx, hy := r.X+r.W*xs[last], r.Y+r.H*(1-ys[last])
			if hx > r.X+r.W+1 {
				return
			}
			if k < 1 {
				e := ui.EaseOut(k)
				rr := 3 + (ripple-3)*e
				pt.Fill(ui.Rect{X: hx - rr, Y: hy - rr, W: 2 * rr, H: 2 * rr}, col.Alpha(0.35*(1-e)), rr)
			}
			pt.Fill(ui.Rect{X: hx - 3, Y: hy - 3, W: 6, H: 6}, col, 3)
		})
	})
}

// hairline parts what shares a card. Alone in that, it has to be plainer than a card's edge.
var hairline = s.Of(s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.BorderStrong.Alpha(0.7)))

// sparkSlide is how long a new sample takes to slide in and ripple.
const sparkSlide = 900 * time.Millisecond

// ─── Ways in ──────────────────────────────────────────────────────────────────

type wayIn struct {
	title, value, note string
	state              string // ok | warn | down | idle
	actions            []action
	manual             *manualStart // the card's own fallback button, when it has one
}

type action struct {
	label string
	run   func()
}

// manualStart is a way in's fallback: it does the thing by hand when the normal route is
// down, and while it runs it is busy and cannot be clicked again.
type manualStart struct {
	label string
	busy  bool
}

// mcpManual is the MCP card's fallback. It starts the local server with or without a GPU.
func (a *App) mcpManual() *manualStart {
	m := &manualStart{label: "启动", busy: a.mcpStarting}
	switch {
	case a.mcpStarting:
		m.label = "启动中"
	case a.mcpStartErr != "":
		m.label = "重试"
	}
	return m
}

func (a *App) accessCard() {
	card(4, "接入", "对话在这些入口里进行；绿灯 = 从这台电脑实测可用", func() {
		a.button("修改地址", button{look: is(ghost), do: func() { a.page = "connection" }})
	}, func() {
		ways := ui.NewMemoFunc(a.follow(a.waysIn), func(x, y []wayIn) bool { return slices.EqualFunc(x, y, wayIn.same) })
		ui.Row().Style(s.Wrap(true), s.GapX(40), s.Align(s.Stretch)).Children(func() {
			for i := range ways.Peek() {
				a.wayRow(i, func() wayIn { return ways.Get()[i] })
			}
		})
	})
}

// same: w reads as v does. What their buttons do is not compared: a click asks for it anew.
func (w wayIn) same(v wayIn) bool {
	label := func(m *manualStart) string {
		if m == nil {
			return ""
		}
		return m.label
	}
	return w.title == v.title && w.value == v.value && w.note == v.note && w.state == v.state && label(w.manual) == label(v.manual)
}

func (a *App) waysIn() []wayIn {
	acc := a.access
	ts := a.tsURL.Get()
	api := ""
	if ts != "" {
		api = ts + "/v1"
	}
	checking := acc.At.IsZero()
	down := fmt.Sprintf("不通（%s）：云端没有模型在跑，或这台电脑没连上 Tailscale。", acc.Llama.Err)
	_, alias, _ := a.servedModel()

	web := wayIn{title: "网页对话", value: ts, actions: []action{{"打开", a.openWeb}, {"复制", func() { a.copy(ts, "已复制网页地址") }}}}
	apiW := wayIn{title: "OpenAI 兼容 API", value: api, actions: []action{
		{"复制地址", func() { a.copy(api, "已复制 API 地址") }},
		{"复制模型名", func() { a.copy(alias, "已复制模型名") }},
	}}
	switch {
	case ts == "":
		web.state, web.note = "idle", "没配置 Tailscale 地址，去「连接」页填写。"
		apiW.state, apiW.note = web.state, web.note
	case checking:
		web.state, web.note = "idle", "检测中…"
		apiW.state, apiW.note = "idle", "检测中…"
	case a.grab != nil:
		web.state, web.note = "idle", "还没有实例。抢到并加载模型后可用。"
		apiW.state, apiW.note = web.state, web.note
	case a.noRuntime():
		web.state, web.note = "idle", "没有实例。唤醒并加载模型后可用。"
		apiW.state, apiW.note = web.state, web.note
	case acc.Llama.OK:
		web.state, web.note = "ok", "浏览器直接打开模型网页界面；只在 tailnet 内可见，免密钥。首次打开要下载约 3 MB 页面资源，之后走缓存。"
		apiW.state, apiW.note = "ok", "模型名 "+alias+"；tailnet 内无需 API Key。"
	default:
		web.state, web.note = "down", down
		apiW.state, apiW.note = "down", down
	}

	mg := acc.Magpie
	model := ""
	if mg.ProviderID != "" && alias != "" {
		model = mg.ProviderID + "/" + alias
	}
	mag := wayIn{title: "Magpie", value: model, actions: []action{{"复制模型名", func() { a.copy(model, "已复制 Magpie 模型名") }}}}
	switch {
	case checking:
		mag.state, mag.note = "idle", "检测中…"
	case mg.ProviderID == "" && !mg.Installed:
		mag.state, mag.note = "idle", "未安装 Magpie（可选，直接用 OpenAI 兼容 API 的 /v1 接口即可）。"
	case mg.ProviderID == "":
		mag.state, mag.note = "warn", "Magpie 里没有指向这个 Tailscale 地址的供应商。"
	case mg.Off:
		mag.state, mag.note = "warn", fmt.Sprintf("「%s」供应商在 Magpie 里是关闭的，各 agent 选不到 %s/*；在 Magpie 里打开即可。", mg.ProviderName, mg.ProviderID)
	case a.grab != nil:
		mag.state, mag.note = "idle", "还没有实例。抢到并加载模型后各 agent 可选。"
	case a.noRuntime():
		mag.state, mag.note = "idle", "没有实例。唤醒并加载模型后各 agent 可选。"
	case mg.GatewayUp == nil:
		mag.state, mag.note = "idle", "没找到 magpie 命令，无法确认网关。"
	case !*mg.GatewayUp:
		mag.state, mag.note = "down", "Magpie 网关没在运行。"
	case !acc.Llama.OK:
		mag.state, mag.note = "down", "供应商已开，但云端没有模型在跑。"
	case !mg.Listed:
		mag.state, mag.note = "warn", "当前模型不在该供应商的模型列表里（colab_kernel.py --sync-magpie 会补上）。"
	default:
		mag.state, mag.note = "ok", "各 agent 选 "+model+" 即可。"
	}

	mcpText, _ := a.mcpSummary(darkPalette)
	mcp := wayIn{title: "MCP 桥", value: a.mcpRoot.Get(), actions: []action{{"打开文件夹", func() { a.openFolder(a.mcpRoot.Peek()) }}}}
	switch {
	case checking:
		mcp.state, mcp.note = "idle", "检测中…"
	case a.mcpQuiet():
		mcp.state, mcp.note = "idle", "可选：配置 local_tailscale_ip 并安装 Node + Pi 后，可让云端模型读写本机文件；需要时可以手动启动。"
	case !acc.MCPUp:
		mcp.state, mcp.note = "down", "本机 MCP 没在运行："+acc.MCPErr+"；网页里的本机工具暂时不可用。"
	case mcpText == mcpLocalOnly:
		mcp.state, mcp.note = "idle", "本机已就绪 · 未配 local_tailscale_ip，云端暂不转发。"
	case mcpText == "已连通":
		mcp.state, mcp.note = "ok", "本机工具已连通，默认工作目录见上方。"
	case mcpText == "云端转发没起" || mcpText == "云端连不到本机":
		mcp.state, mcp.note = "down", mcpText+"：服务端会在 15 秒内自动补上转发；仍不通就检查本机 Tailscale。"
	case mcpText == "检查中":
		mcp.state, mcp.note = "idle", "本机 MCP 已就绪，正在检查云端连接…"
	default:
		mcp.state, mcp.note = "idle", "本机 MCP 已就绪；尚未连接云端。"
	}
	if !checking && !acc.MCPUp {
		mcp.manual = a.mcpManual()
		switch {
		case a.mcpStarting:
			mcp.note = "正在启动本机 MCP 桥…"
		case a.mcpStartErr != "":
			mcp.note = "手动启动没成功：" + a.mcpStartErr
		}
	}
	return []wayIn{web, mag, apiW, mcp}
}

// wayRow shows the i-th way in, which there are always as many of, as w reads it.
func (a *App) wayRow(i int, w func() wayIn) {
	small := s.Of(s.Padding(4, 12), s.FontSize(12))
	ui.Column().Style(s.Basis(440), s.Grow(1), s.Shrink(1), s.MinWidth(320), s.Padding(14, 0), s.Gap(6),
		hairline, themeMotion).Children(func() {
		ui.Row().Style(s.Gap(10)).Children(func() {
			a.dot(func() s.Color {
				switch w().state {
				case "ok":
					return pal.Success
				case "warn":
					return pal.Warning
				case "down":
					return pal.Danger
				}
				return pal.Muted
			}, 8)
			first := ui.Untrack(w) // its title and its buttons never change
			// The addresses of the left column line up; a path on the right needs the room.
			titleWidth := float32(0)
			if i%2 == 0 {
				titleWidth = 124
			}
			words(first.title, 14, pal.Text, s.FontWeight(650), s.NoWrap(true), s.MinWidth(titleWidth)).Tooltip(func() string {
				if w().state == "ok" {
					return w().note
				}
				return ""
			})
			value := func() string { return w().value }
			words(value, 12, pal.Text3, s.Font(fontMono), s.SingleLine(true), s.Grow(1), s.Shrink(1), s.MinWidth(40)).Tooltip(value)
			for j, act := range first.actions {
				a.button(act.label, button{do: func() { a.waysIn()[i].actions[j].run() }}, small)
			}
			ui.DynamicOn(func() manualStart {
				if m := w().manual; m != nil {
					return *m
				}
				return manualStart{}
			}, func(m manualStart) {
				switch {
				case m.label == "":
				case m.busy:
					a.busyButton(is(m.label), small)
				default:
					a.button(m.label, button{do: a.startMCP}, small)
				}
			})
		})
		// A way in that works needs no sentence: its note waits under the pointer.
		ui.Show(func() bool { return w().state != "ok" }, func() {
			words(func() string { return w().note }, 12, pal.Text3, s.Pretty(true), s.Margin(0, 0, 0, 18), rowMotion).ContentTransition(crossfade)
		})
	})
}

func (a *App) copy(text, msg string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	a.clip = text
	if a.live {
		mygo.Clipboard.WriteText(text)
	}
	a.flash(msg)
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}
