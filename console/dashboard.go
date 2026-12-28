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
)

func (a *App) dashboard() {
	const basis, gap = 420, 20
	// Read the usable width, including changes when the log drawer opens.
	header := ui.Column()
	size := header.Size()
	header.Children(func() {
		a.pageHeader("仪表盘", func() string {
			w := size.Get().Width
			return a.dashboardSubtitle(w > 0 && w < 2*basis+gap)
		})
	})
	a.releaseBar()
	a.reminderBar()
	// Two cards side by side, wrapping under each other when the window is narrow. The
	// model card comes first: a wake and a model load show their progress in it, and in a
	// small window the second card is below the fold.
	half := s.Of(s.Basis(basis), s.Grow(1), s.Shrink(1), s.MinWidth(340))
	ui.Row().Style(s.Wrap(true), s.Gap(gap), s.Align(s.Stretch)).Children(func() {
		a.modelCard().Style(half)
		a.billCard().Style(half)
	})
	a.accessCard()
}

// reporting: a server is connected and has said how it is.
func (a *App) reporting() bool { return a.connected && a.status != nil }

func (a *App) uptimeKnown() bool { return a.reporting() && a.status.Uptime > 0 }

// assignedAt is when this machine was assigned, by the clock.
func (a *App) assignedAt() string {
	now := a.now()
	return now.Add(-time.Duration(a.uptimeAt(now) * float64(time.Second))).Format("15:04")
}

func (a *App) canEstimateSpend() bool {
	return a.uptimeKnown() && !a.billingUnconfirmed() && !a.unpriced()
}

func (a *App) dashboardSubtitle(stacked bool) string {
	if !stacked || !a.connected && a.acct.Active == 0 {
		return "" // beside the model card, the bill card says it
	}
	line := ""
	if a.uptimeKnown() {
		line = fmt.Sprintf("%s 分配 · 已运行 %s · ", a.assignedAt(), hms(a.uptimeAt(a.now())))
	}
	if a.billingUnconfirmed() {
		return line + "计费待确认"
	}
	line += "扣费速率 " + a.rateReading().value
	if a.ledgerLive(a.now()) || a.canEstimateSpend() {
		line += " · 本次已花 " + a.spentReading().value
	}
	return line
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
	return card(2, "算力账单", "", func() {
		a.pill(func() (string, s.Color) {
			if a.billingUnconfirmed() {
				if !a.acct.LoggedIn && a.acct.Known && a.acct.Active == 0 {
					return "未登录", pal.Muted
				}
				return "计费待确认", pal.Warning
			}
			if burn, _, _ := a.burnRate(a.now()); (a.connected || a.acct.Active > 0) && burn > 0 || a.unpriced() {
				return "计费中", pal.Billing
			}
			return "未计费", pal.Muted
		})
	}, func() {
		a.metric("账户余额", 38, a.timed(a.balanceReading))
		ui.Row().Style(s.Wrap(true), s.GapX(36), s.GapY(14), s.Align(s.Start)).Children(func() {
			a.metric("扣费速率", 20, a.rateReading)
			a.clock("本次运行", 20, func() reading {
				if !a.uptimeKnown() {
					return reading{value: "—", col: pal.Text3}
				}
				return reading{value: hms(a.uptimeAt(a.now())), col: pal.Text, tip: a.assignedAt() + " 分配给你，从那时开始计费"}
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
				case a.waking && a.acct.Active > 0:
					return pal.Muted, "机器已分到。就绪后由后台保活看着，关掉窗口也不影响"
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

// unpriced: a machine was just assigned, which bills from then on, and Colab has yet to say how
// fast. Later a rate of 0 is its answer: a notebook on a free machine costs nothing.
func (a *App) unpriced() bool {
	return a.acct.Active > 0 && a.officialRate() == 0 && !a.gotAt.IsZero() && a.now().Sub(a.gotAt) < 3*time.Minute
}

func (a *App) rateReading() reading {
	burn, measured, steps := a.burnRate(a.now())
	if a.billingUnconfirmed() {
		if burn > 0 {
			return reading{value: fmt.Sprintf("%.2f CU/h", burn), col: pal.Warning, sub: "上次读取"}
		}
		return reading{value: "—", col: pal.Text3}
	}
	r := reading{value: fmt.Sprintf("%.2f CU/h", burn), col: pal.Text,
		tip: "Colab 官方报价。账本结算满 3 次（开机约 20 分钟）后改用余额实际扣减算出的速率"}
	switch {
	case burn > 0:
		r.col, r.sub = pal.Billing, "官方报价"
	case a.unpriced():
		r.value, r.col, r.sub = "读取中", pal.Billing, "已经开始计费"
		if rate := gpuRates[a.acct.Accel]; rate > 0 {
			r.value, r.sub = fmt.Sprintf("≈ %.0f CU/h", rate), "已经开始计费"
		}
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
	case a.canEstimateSpend():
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
				return pal.Text3 // time enough: nothing to look at
			}, "留多久")
		})
		a.failure(a.touchFailed, func() string { return "续时没成功，倒计时还在走：" + a.touchErr },
			"再试一次", a.touch)
	})
}

// touchFailed: the countdown the last keep-alive was to reset still runs towards a release.
func (a *App) touchFailed() bool {
	return a.touchErr != "" && a.connected && a.kept().Mode == keepIdle
}

// failure is a row that stays where something failed for as long as failed says so: the whole
// reason, and the one thing to do about it. A toast is gone before someone looks back.
func (a *App) failure(failed func() bool, why func() string, label string, do func()) {
	ui.Show(a.follow(failed), func() {
		ui.Row().Style(s.Gap(12), s.Align(s.Center), liveMotion).Children(func() {
			words(a.follow(why), 13, pal.Danger, s.Pretty(true), s.Grow(1), s.Shrink(1), s.Basis(0))
			a.button(label, button{do: do}, s.Padding(4, 12))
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
	case a.loadFailed():
		return "加载失败", pal.Danger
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
	h := headline{text: "还没有实例", size: 22, col: pal.Text2, hint: a.beforeWake()}
	if a.outOfUnits() {
		h.text = "账号里没有算力"
	}
	switch m := a.modelByID(id); {
	case a.waking:
		h.text, h.col, h.hint, h.timer = a.wakeTitle(), pal.Text, "", a.wakeElapsed()
	case a.modelIs(modelStuck) && a.switching == "":
		h.text, h.hint = "模型没有反应", "进程还在，但 30 秒没有应答。可以重新加载它，或换一个。"
	case a.loadingModel():
		h.text, h.col, h.hint = "正在装载模型", pal.Text, ""
		if target := a.loadingID(); target != "" {
			h.text = "正在装载 " + a.modelName(target)
			if target == a.switching {
				h.hint = a.loadWait(target)
				if !a.switchAt.IsZero() {
					h.timer = mmss(a.now().Sub(a.switchAt).Seconds())
				}
			}
		}
	case online && m != nil:
		h.text, h.size, h.col, h.hint, h.model = m.Name, 26, pal.Text, "", true
	case online:
		h.text, h.col, h.hint, h.model = alias, pal.Text, "", true
	case a.wakeFailed():
		h.text, h.col, h.hint = "唤醒失败", pal.Text, ""
	case a.loadFailed():
		h.text, h.col, h.hint = a.modelName(a.fault.id)+" 没加载成", pal.Text, ""
	case a.connected && len(a.catalog) == 0:
		h.text, h.hint = "实例已就绪，还没有模型", "添加一个就能加载，移除过的也可以放回来。"
	case a.connected:
		h.text, h.hint = "实例已就绪，还没有模型", "点顶栏的「加载模型」，默认选中上次用的那个，再点一次就开始。"
	case a.account.failures > 0 && a.billingUnconfirmed():
		h.text, h.hint = "暂时读不到实例状态", "之前的机器可能仍在计费。检查网络后，点左下角账号刷新。"
	case a.acct.Active > 0:
		h.text, h.hint = "实例在计费，服务端没连上", "正在自动找回服务地址；找不回就点顶栏的「重新部署」，会复用这台机器。"
	}
	return h
}

// buyPage is where Colab sells compute units.
const buyPage = "https://colab.research.google.com/signup"

// gpuRates are CU an hour, for the types this was seen of; the bill of a running one is Colab's.
var gpuRates = map[string]float64{"G4": 12, "T4": 2.2}

func (a *App) outOfUnits() bool { return a.acct.Known && a.acct.LoggedIn && a.acct.Balance < 1 }

// beforeWake says what a wake costs before it is clicked.
func (a *App) beforeWake() string {
	if a.outOfUnits() {
		return "跑这些模型要用付费的 Colab 算力。买好后余额会自动更新。"
	}
	text := "唤醒后开始计费。"
	if rate := gpuRates[a.gpu]; rate > 0 {
		text = fmt.Sprintf("唤醒后开始计费，%s 每小时约 %.0f CU。", a.gpu, rate)
		if a.acct.Known && a.acct.LoggedIn {
			text = fmt.Sprintf("唤醒后开始计费，%s 每小时约 %.0f CU，余额大约够用 %.0f 小时。", a.gpu, rate, a.acct.Balance/rate)
		}
	}
	return text + a.keepText() + "。没有空闲机器时，可以一直抢。"
}

func (a *App) modelCard() ui.Element {
	return card(1, "当前模型", "", func() { a.pill(a.modelState) }, func() {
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
				tip := a.follow(func() string {
					if _, alias, _ := a.servedModel(); model && alias != "" && alias != text() {
						return text() + "\n服务端里叫 " + alias
					}
					return text()
				})
				ui.Text(text).Style(titleFace(func() float32 { return h.Get().size }),
					s.TextColor(func() s.Color { return h.Get().col }), s.SingleLine(true), s.Grow(1), s.Shrink(1), s.MinWidth(60), colorMotion).
					Tooltip(tip).ContentTransition(change)
			})
			ui.Show(func() bool { return h.Get().timer != "" }, func() {
				words(func() string { return h.Get().timer }, 13, pal.Text3, digits(), s.NoWrap(true))
			})
		})
		ui.Show(func() bool { return h.Get().hint != "" }, func() {
			words(func() string { return h.Get().hint }, 13, pal.Text3, s.Pretty(true), liveMotion).ContentTransition(crossfade)
		})
		ui.Show(a.follow(func() bool { return a.noRuntime() && a.wakeErr == "" }), func() {
			ui.Row().Style(s.Gap(8), s.Wrap(true), liveMotion).Children(func() {
				ui.Show(a.follow(a.outOfUnits), func() { a.button("去 Colab 购买", button{look: is(ink), do: func() { a.openURL(buyPage) }}) })
				a.button(a.follow(func() string { return "唤醒 " + a.gpu }), button{off: a.wakeOff, do: a.wake})
				a.grabButton(func() string { return "一直抢 " + a.gpu })
			})
		})
		ui.Show(a.follow(func() bool {
			_, _, online := a.servedModel()
			return a.connected && !online && !a.loadingModel() && len(a.catalog) == 0 && a.listErr == "" && !a.listMaking
		}), func() {
			ui.Row().Style(liveMotion).Children(func() { a.button("添加模型", button{do: a.openManage}) })
		})
		a.loadFaultRows()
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
	ui.For(a.follow(func() []modelFacts {
		id, _, _ := serving()
		m := a.modelByID(id)
		if m == nil {
			return nil
		}
		f := modelFacts{id: m.ID, chips: append([]string(nil), m.Tags...)}
		if engine := m.engineLabel(); engine != "" && !slices.ContainsFunc(m.Tags, func(tag string) bool { return strings.EqualFold(tag, engine) }) {
			f.chips = append(f.chips, engine)
		}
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
			if a.asking {
				if a.sending != nil {
					return "正在同步模型清单…"
				}
				return "正在请求加载模型…"
			}
			if a.status == nil {
				return ""
			}
			return a.status.TaskMessage
		})
		ui.Column().Style(s.Gap(6), liveMotion).Children(func() {
			a.gauge(func() float64 {
				if a.asking || a.status == nil || a.status.TaskProgress <= 0 {
					return -1 // nothing to measure yet: sweep instead of sitting at zero
				}
				return a.status.TaskProgress
			}, is(pal.Accent), "装载进度")
			words(message, 12, pal.Text3, s.FontFeatures("tnum"), s.SingleLine(true)).Tooltip(message).ContentTransition(crossfade)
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
				}), 12, a.follow(func() s.Color {
					used, total := vram()
					return fullness(used / max(total, 1))
				}), digits())
			})
			a.gauge(func() float64 {
				used, total := vram()
				if total <= 0 {
					return 0
				}
				return used / total
			}, is(pal.Gauge), "显存占用")
		})
		ui.Row().Style(s.Wrap(true), s.GapX(32), s.GapY(12), liveMotion).Children(func() {
			a.meter("系统内存", func(st *Status) (used, total float64) { return st.RAMUsed, st.RAMTotal })
			a.meter("机器磁盘", func(st *Status) (used, total float64) { return st.DiskUsed, st.DiskTotal })
		})
	})
	// With no model answering there is nothing to count: no row of dashes.
	ui.Show(a.follow(func() bool { _, _, online := serving(); return online }), func() {
		ui.Row().Style(s.Wrap(true), s.GapX(32), s.GapY(12), liveMotion).Children(func() {
			llm := func() *LLMServer {
				if a.reporting() && a.status.LLM != nil && a.status.LLM.Online {
					return a.status.LLM
				}
				return nil
			}
			a.metric("正在回答", 16, func() reading {
				r := reading{value: "—", col: pal.Text}
				if l := llm(); l != nil {
					r.value = fmt.Sprintf("%d / %d", l.SlotsBusy, l.SlotsTotal)
				} else if a.access.Llama.OK {
					r.value = fmt.Sprintf("%d / %d", a.access.Llama.SlotsBusy, a.access.Llama.SlotsTotal)
				}
				return r
			})
			a.fact("最近一次推理", 16, func() reading {
				if l := llm(); l != nil {
					return reading{value: ago(l.LastActiveAge), col: pal.Text}
				}
				return reading{value: "—", col: pal.Text}
			})
			ui.Show(a.follow(a.mcpShown), func() {
				a.fact("模型用这台电脑", 16, func() reading {
					text, col := a.mcpSummary(pal)
					return reading{value: text, col: col}
				})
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
						return "后端没连上"
					}
					return "模型库是空的"
				}})
			})
			unload := a.button("卸载", button{off: func() string {
				if !a.connected {
					return "后端没连上"
				}
				return ""
			}, do: func() { a.askUnload.Set(true) }})
			served := func() string { id, _, _ := a.servedModel(); return id }
			a.confirmHere(unload, a.askUnload, question{title: func() string { return "卸载 " + a.modelName(served()) + "？" },
				cost: is("释放显存，网页对话会断开；GPU 仍在计费，不用了请点「释放」。"), yes: is("确认卸载"), danger: true,
				do: func() { a.unload(served()) }})
		})
		a.failure(func() bool { return a.unloadErr != "" }, func() string { return "卸载没成功：" + a.unloadErr },
			"知道了", func() { a.unloadErr = "" })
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
			return "已连通", p.Text
		}
		return "检查中", p.Text3
	}
	if !a.connected {
		return "本机已就绪 · 云端未连接", p.Text3
	}
	return "检查中", p.Text3
}

func chip(text string) {
	ui.Box().Style(s.Padding(3, 9), s.Radius(radiusRow), s.Background(pal.Raised), themeMotion).Children(func() {
		words(text, 12, pal.Text2, s.NoWrap(true))
	})
}

// ─── Hardware ─────────────────────────────────────────────────────────────────

// meter shows what is used of one of the server's resources, in the color of how full it
// is. It changes in place: the machine's load is no reason to keep the window drawing.
func (a *App) meter(label string, read func(*Status) (used, total float64)) {
	a.figure(label, 16, func() reading {
		if a.reporting() {
			if used, total := read(a.status); total > 0 {
				return reading{value: fmt.Sprintf("%.1f / %.0f GB", used, total), col: fullness(used / total)}
			}
		}
		return reading{value: "—", col: pal.Text3}
	})
}

// fullness is the color of a resource of which share is used: plain until it runs short. A
// loaded model fills most of the VRAM on purpose, so only what is nearly out turns.
func fullness(share float64) s.Color {
	switch {
	case share >= 0.95:
		return pal.Danger
	case share >= 0.85:
		return pal.Warning
	}
	return pal.Text
}

// hairline parts what shares a card. Alone in that, it has to be plainer than a card's edge.

// ─── Ways in ──────────────────────────────────────────────────────────────────

type wayIn struct {
	title, value, note string
	state              string // ok | warn | down | idle
	actions            []action
	manual             *manualStart // the card's own fallback button, when it has one
	always             bool         // the note shows while it works too
}

type action struct {
	label string
	run   func()
	off   func() string // why not now; nil when always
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
	case a.mcpStartErr != "":
		m.label = "重试"
	}
	return m
}

func (a *App) accessCard() {
	card(4, "接入", "", func() {
		a.button("更多设置", button{look: is(ghost), do: func() { a.page = "connection" }})
	}, func() {
		ways := ui.NewMemoFunc(a.follow(a.waysIn), func(x, y []wayIn) bool { return slices.EqualFunc(x, y, wayIn.same) })
		ui.Row().Style(s.Wrap(true), s.GapX(40), s.Align(s.Stretch)).Children(func() {
			ui.For(ways.Get, func(w wayIn) string { return w.title }, func(first wayIn) {
				last := first // while a row leaves, it shows what it was
				a.wayRow(first, func() wayIn {
					now := ways.Get()
					if i := slices.IndexFunc(now, func(w wayIn) bool { return w.title == first.title }); i >= 0 {
						last = now[i]
					}
					return last
				})
			})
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
	return w.title == v.title && w.value == v.value && w.always == v.always && w.note == v.note && w.state == v.state && label(w.manual) == label(v.manual)
}

// A server report names the model. Only a probe of this address can say a
// client here will reach it. A working tailnet never proves the local API works.
func (a *App) routeState(base string) (state, note string) {
	_, alias, online := a.servedModel()
	local := base == "" || base == a.localURL()
	probe := a.access.Llama
	if !local && probe.Base != base {
		probe = a.access.Tail
	}
	switch {
	case a.releasing:
		return "idle", "正在释放实例。"
	case local && a.localErr != "":
		return "down", a.localErr
	case a.grab != nil:
		return "idle", "还没有实例。抢到并加载模型后可用。"
	case a.loadingModel():
		return "idle", "正在装载模型，完成后会重新检测。"
	case a.noRuntime():
		return "idle", "没有实例。唤醒并加载模型后可用。"
	case a.waking && !online:
		return "idle", "正在唤醒，加载模型后可用。"
	case local && !a.localWorks():
		return "down", errOldServer.Error()
	case !a.connected && (local || !online):
		return "down", "后端没连上，正在自动找回。"
	case a.modelIs(modelStuck):
		return "down", "模型没有反应，请重新加载或切换模型。"
	case !online:
		return "idle", "还没有加载模型。"
	case a.access.At.IsZero() || probe.Base != "" && probe.Base != base || !local && probe.Base == "":
		return "idle", "检测中…"
	case !probe.OK:
		return "down", fmt.Sprintf("模型在跑，但这个地址连不上（%s）。稍后会重试。", probe.Err)
	case alias != "" && alias != probe.Alias:
		return "warn", "这个地址返回的模型与实例不一致，正在重新检测。"
	}
	return "ok", ""
}

func (a *App) waysIn() []wayIn {
	base := a.webURL()
	state, note := a.routeState(base)
	off := func() string {
		if state == "ok" {
			return ""
		}
		return note
	}
	show := base
	if show == "" {
		show = a.localURL()
	}
	var copyOff func() string
	if show == a.localURL() {
		copyOff = func() string { return a.localErr }
	}
	web := wayIn{title: "网页对话", value: show, state: state, note: note, actions: []action{
		{"打开", a.openWeb, off}, {"复制地址", func() { a.copy(show, "已复制网页地址") }, copyOff}}}
	api := wayIn{title: "OpenAI 兼容 API", value: show + "/v1", state: state, actions: []action{
		{"复制地址", func() { a.copy(show+"/v1", "已复制 API 地址") }, copyOff}}}
	agents := wayIn{title: "Agent", value: "Claude Code、Codex、OpenCode、Magpie…", state: state,
		actions: []action{{"接入…", a.openAgents, nil}}}
	localState, localNote := a.routeState(a.localURL())
	agents.state, agents.note = a.magpieState(localState)
	if base != a.localURL() && localState != "ok" {
		agents.note = localNote
	}
	ways := []wayIn{web, agents, api}

	if ts := a.tsURL.Get(); ts != "" && base != ts {
		remote, why := a.routeState(ts)
		if remote != "down" && remote != "warn" {
			why = "手机或别的电脑登录同一个 Tailscale 后打开。"
		}
		ways = append(ways, wayIn{title: "其他设备", value: ts, state: remote, note: why,
			actions: []action{{"复制地址", func() { a.copy(ts, "已复制 Tailscale 地址") }, nil}}, always: true})
	}
	if a.mcpShown() {
		ways = append(ways, a.mcpWay())
	}
	return ways
}

// magpieState is the light and the line of the agents' row: Magpie's, where it has this model and
// something is wrong with that, for it stands between the agents and the model.
func (a *App) magpieState(model string) (state, note string) {
	mg := a.access.Magpie
	if model != "ok" || mg.ProviderID == "" {
		return model, ""
	}
	switch {
	case mg.Off: // as the user set it
	case mg.GatewayUp != nil && !*mg.GatewayUp:
		return "warn", "Magpie 没有在运行，打开它就行。"
	case !mg.Listed:
		if mg.Plugin {
			return "warn", fmt.Sprintf("Magpie 的「%s」里没有正在运行的模型，在 Magpie 里点「拉取模型列表」刷新即可。", mg.ProviderName)
		}
		return "warn", fmt.Sprintf("Magpie 的「%s」里没有正在运行的模型。", mg.ProviderName)
	}
	return "ok", ""
}

// mcpShown: the bridge to this PC's files is an extra. It has a place on the dashboard only
// while it is in use or somebody tried to start it; otherwise it waits on the connection page.
func (a *App) mcpShown() bool {
	return a.access.MCPUp || a.mcpStarting || a.mcpStartErr != "" || a.mcpForwarded()
}

func (a *App) mcpWay() wayIn {
	acc := a.access
	mcpText, _ := a.mcpSummary(darkPalette)
	mcp := wayIn{title: "模型用这台电脑", value: a.mcpRoot.Get(), actions: []action{{"打开文件夹", func() { a.openFolder(a.mcpRoot.Peek()) }, nil}}}
	switch {
	case a.mcpStarting:
		mcp.state, mcp.note = "idle", "正在启动…"
	case a.mcpStartErr != "":
		mcp.state, mcp.note = "down", "没能启动："+a.mcpStartErr
	case !acc.MCPUp:
		mcp.state, mcp.note = "down", "本机这一头没在运行（"+acc.MCPErr+"），网页里的本机工具暂时不可用。"
	case mcpText == mcpLocalOnly:
		mcp.state, mcp.note = "idle", "本机已就绪。云端连到这台电脑要经过 Tailscale，还没配置。"
	case mcpText == "已连通":
		mcp.state = "ok"
	case mcpText == "云端转发没起" || mcpText == "云端连不到本机":
		mcp.state, mcp.note = "down", mcpText+"，云端会在 15 秒内自动重试。还不行就检查这台电脑的 Tailscale。"
	case mcpText == "检查中":
		mcp.state, mcp.note = "idle", "本机已就绪，正在检查云端那一头…"
	default:
		mcp.state, mcp.note = "idle", "本机已就绪，还没有云端实例。"
	}
	if !acc.MCPUp {
		mcp.manual = a.mcpManual()
	}
	return mcp
}

// wayRow shows a way in as w reads it; what first has of title and buttons stays.
func (a *App) wayRow(first wayIn, w func() wayIn) {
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
			}, 8).Tooltip(func() string {
				if w().state == "ok" {
					return "刚从这台电脑试过，能用。换了机器和模型，地址也不变"
				}
				return w().note
			})
			words(first.title, 14, pal.Text, s.FontWeight(650), s.NoWrap(true), s.MinWidth(124)) // the addresses line up
			value := func() string { return w().value }
			words(value, 12, pal.Text3, s.Font(fontMono), s.SingleLine(true), s.Grow(1), s.Shrink(1), s.MinWidth(40)).Tooltip(value)
			for j, act := range first.actions {
				a.button(act.label, button{off: func() string {
					if off := w().actions[j].off; off != nil {
						return off()
					}
					return ""
				}, do: func() { w().actions[j].run() }}, small)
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
		ui.Show(func() bool { v := w(); return v.note != "" && (v.state != "ok" || v.always) }, func() {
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
