package main

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Icons are drawn in the color of the text around them (ui.Icon).
var (
	iconMoon = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path d="M21 12.8A9 9 0 1 1 11.2 3a7 7 0 0 0 9.8 9.8z"/></svg>`))
	iconSun  = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><circle cx="12" cy="12" r="4.4"/><path d="M12 1.6v3M12 19.4v3M1.6 12h3M19.4 12h3M4.65 4.65l2.1 2.1M17.25 17.25l2.1 2.1M4.65 19.35l2.1-2.1M17.25 6.75l2.1-2.1" fill="none" stroke="#000" stroke-width="2.4" stroke-linecap="round"/></svg>`))
	iconMore = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><circle cx="5" cy="12" r="2"/><circle cx="12" cy="12" r="2"/><circle cx="19" cy="12" r="2"/></svg>`))
)

// ─── Stages of a wake and of a model load ─────────────────────────────────────

// A wake shows as four stages and a model load as three. The bridge reports a wake only as
// log lines, so its stage is read from their wording (wakeStageOf): a line this does not
// recognise leaves the stage where it was and still shows as the latest line.
var (
	wakeStages = []string{"申请 GPU", "启动机器", "装上服务", "服务就绪"}
	wakeDoing  = []string{"正在申请 GPU…", "正在启动机器…", "正在装上服务…", "服务已就绪，正在连接…"}
	loadStages = []string{"下载权重", "装入显存", "模型就绪"}
)

var wakeWords = []struct {
	stage int
	words []string
}{
	{2, []string{"上传", "下发控制接口令牌", "安装缺失依赖"}},
	{1, []string{"等待容器内核", "连接内核", "连通性"}},
	{0, []string{"检查账号下已有", "申请分配", "重新分配", "释放并切换"}},
}

// wakeStageOf is the stage a bridge log line belongs to, or -1 for a line that marks none.
func wakeStageOf(line string) int {
	for _, w := range wakeWords {
		for _, word := range w.words {
			if strings.Contains(line, word) {
				return w.stage
			}
		}
	}
	return -1
}

// cleanWakeLine is a bridge log line as the card shows it: without the WAKE_LOG: prefix
// and the emoji it opens with, its trailing dots as one ellipsis.
func cleanWakeLine(line string) string {
	s := strings.TrimSpace(strings.TrimPrefix(line, "WAKE_LOG:"))
	s = strings.TrimLeftFunc(s, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("[「（(", r)
	})
	if strings.HasSuffix(s, "...") {
		s = strings.TrimRight(s, ".") + "…"
	}
	return s
}

func (a *App) noteWake(line string) {
	if line == "" {
		return
	}
	a.wakeLine = line
	if s := wakeStageOf(line); s >= 0 {
		a.wakeStage = s
	}
}

// mmss is a duration in seconds as a stopwatch shows it.
func mmss(sec float64) string {
	s := int(max(0, sec))
	return fmt.Sprintf("%02d:%02d", s/60, s%60)
}

// wakeTitle names the wake in flight: a new runtime, or the server put back on one that runs.
func (a *App) wakeTitle() string {
	if a.grab != nil {
		return a.grab.grabTitle()
	}
	if a.redeploying {
		return "正在重新部署服务端"
	}
	return "正在唤醒 " + a.gpu
}

// wakeElapsed is how long the wake in flight has run.
func (a *App) wakeElapsed() string {
	if a.wakeAt.IsZero() {
		return mmss(0)
	}
	return mmss(a.now().Sub(a.wakeAt).Seconds())
}

// stageTrack draws a job's stages in a row: those done ticked, the one running ringed with
// a pulse and a band of light on the line to the next, the rest hollow. While failed says
// so, the current stage is where the job stopped. Pulse and band draw from Draw, which
// repaints without running a binding, and only while the job runs.
func (a *App) stageTrack(names []string, cur func() int, failed func() bool) {
	ui.Row().Style(s.Gap(10), s.Align(s.Center), liveMotion).Children(func() {
		for i, name := range names {
			at := func() stage {
				switch c := cur(); {
				case i < c:
					return stageDone
				case i == c && failed():
					return stageFailed
				case i == c:
					return stageRunning
				}
				return stageAhead
			}
			current := a.follow(func() bool { return at() == stageRunning || at() == stageFailed })
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				a.stageNode(i+1, at)
				words(name, 13, a.follow(func() s.Color {
					switch at() {
					case stageFailed:
						return pal.Danger
					case stageAhead:
						return pal.Text3
					}
					return pal.Text
				}), s.FontWeight(500), s.When(current, s.FontWeight(650)), s.NoWrap(true), colorMotion)
			})
			if i == len(names)-1 {
				continue
			}
			line := ui.Box().Style(s.Grow(1), s.Shrink(1), s.MinWidth(10), s.Height(2))
			a.redrawOn(line, at)
			track := tone(line, a.follow(func() s.Color {
				if at() == stageDone {
					return pal.Success
				}
				return pal.BorderStrong
			}))
			light := steady(line, pal.Warning)
			line.Draw(func(pt *ui.Painter, r ui.Rect) {
				pt.Fill(r, track(), 1)
				if at() == stageRunning {
					sweep(pt, r, light(), 1)
				}
			})
		}
	})
}

// stage is where one stage of a job stands.
type stage int

const (
	stageAhead stage = iota
	stageRunning
	stageDone
	stageFailed
)

// tickMark draws the tick of what is done. (Painter.Line draws only level and upright
// lines; what slants is a polyline.)
func tickMark(col s.Color, size float32) {
	el := ui.Box().Style(s.Size(size))
	now := steady(el, col)
	el.Draw(func(pt *ui.Painter, r ui.Rect) {
		k := size / 12
		pt.StrokePolyline([][2]float32{{r.X + 1.8*k, r.Y + 6.4*k}, {r.X + 4.8*k, r.Y + 9.4*k}, {r.X + 10.4*k, r.Y + 2.8*k}}, 1.8*min(k, 1.5), now())
	})
}

var stageLooks = [...]s.Attr{
	stageAhead:   s.Of(s.BorderWidth(1), s.BorderColor(pal.BorderStrong), s.Background(pal.Success.Alpha(0))),
	stageRunning: s.Of(s.BorderWidth(2), s.BorderColor(pal.Warning), s.Background(pal.Success.Alpha(0))),
	stageDone:    s.Of(s.BorderWidth(1), s.BorderColor(s.Transparent), s.Background(pal.Success.Alpha(0.18))),
	stageFailed:  s.Of(s.BorderWidth(2), s.BorderColor(pal.Danger), s.Background(pal.Success.Alpha(0))),
}

func (a *App) stageNode(n int, at func() stage) {
	const d = 22
	ui.Box().Style(s.Size(d), s.Radius(d/2), s.Justify(s.Center), s.Align(s.Center),
		s.Dynamic(a.follow(func() s.Attr { return stageLooks[at()] })), colorMotion).Children(func() {
		ui.DynamicOn(a.follow(at), func(now stage) {
			switch now {
			case stageRunning:
				pulse := ui.Box().Style(s.Position(s.Absolute), s.Size(s.Fill)).IgnoreInput(true)
				ring := steady(pulse, pal.Warning)
				pulse.Draw(func(pt *ui.Painter, r ui.Rect) {
					if pt.ReduceMotion() {
						return
					}
					pt.AnimationFrameRate(30)
					e := ui.EaseOut(float32(pt.Now().UnixMilli()%1600) / 1600)
					rr := r.W/2 + e*9
					cx, cy := r.X+r.W/2, r.Y+r.H/2
					pt.Fill(ui.Rect{X: cx - rr, Y: cy - rr, W: 2 * rr, H: 2 * rr}, ring().Alpha(0.34*(1-e)), rr)
				})
				words(strconv.Itoa(n), 12, pal.Warning, s.FontWeight(600))
			case stageDone:
				tickMark(pal.Success, 12)
			case stageFailed:
				words("!", 13, pal.Danger, s.FontWeight(700))
			default:
				words(strconv.Itoa(n), 12, pal.Muted, s.FontWeight(600))
			}
		})
	})
}

// ─── Sign-in ──────────────────────────────────────────────────────────────────

// signingIn: the sign-in page takes the whole window while no account is bound and no
// server is connected that the console could still manage, and while an authorization
// code is awaited (the first binding, or the account menu's 换号).
func (a *App) signingIn() bool {
	return a.binding || (a.acct.Known && !a.acct.LoggedIn && !a.connected && !a.skipSignIn)
}

// signInPage is all the window shows until a Google account is bound. Binding is done
// once and then holds, so it has a page of its own instead of a place in the console.
func (a *App) signInPage() {
	ui.Row().Style(barStyle).Children(func() {
		title("Colab-yoga", 22, s.NoWrap(true))
		ui.Spacer()
		a.themeButton()
	})
	ui.Column().Style(s.Grow(1), s.Justify(s.Center), s.Align(s.Center), s.Padding(24)).Children(func() {
		ui.DynamicOn(a.follow(func() bool { return a.binding }), func(binding bool) {
			ui.Column().Style(s.Width(440), s.Gap(14), s.Align(s.Start), pageMotion).Children(func() {
				if binding {
					a.signInCode()
				} else {
					a.signInStart()
				}
			})
		})
	})
}

func (a *App) signInStart() {
	title("登录 Google 账号", 34)
	words("用来申请 Colab 的 GPU 和查余额。只需要做一次，之后会一直保持登录。", 14, pal.Text2)
	words("跑大模型要用付费的 Colab 算力，单位是 CU，100 CU 约 10 美元。G4 每小时约 10 CU，也就是约 1 美元。还没有的话，登录后再买也行。", 13, pal.Text3, s.Pretty(true))
	a.button(a.follow(func() string {
		if a.authBusy {
			return "正在打开授权页…"
		}
		return "用 Google 账号登录"
	}), button{look: is(ink), off: func() string {
		if a.authBusy {
			return "正在生成授权链接"
		}
		return ""
	}, do: a.startBinding}, s.Margin(6, 0, 0, 0))
	words("会在浏览器打开 Google 授权页。用的是 Google 官方 Colab 命令行工具的身份，页面上显示它的名字是正常的。", 12, pal.Text3)
	// Signing in can be passed by: the log and the server address are worth reaching
	// most when the authorization itself is what fails.
	ui.Button("先不登录，进入控制台").Style(s.Padding(4, 0), s.Radius(4), s.Background(s.Transparent), s.Pressed(s.Background(s.Transparent)),
		s.BorderWidth(1), s.BorderColor(s.Transparent), s.FontSize(12), s.TextColor(pal.Text3),
		s.Hover(s.Background(s.Transparent), s.TextColor(pal.Text)), colorMotion).
		Tooltip("不登录也能看日志、手填服务地址；唤醒和查余额要先登录").OnClick(a.on(func() { a.skipSignIn = true }))
}

func (a *App) signInCode() {
	title("粘贴授权码", 34)
	words("在浏览器里点允许，页面会显示一串授权码。复制它粘贴到这里，然后可以关掉那个页面。", 14, pal.Text2)
	busy := func() string {
		if a.authBusy {
			return "正在处理…"
		}
		return ""
	}
	ui.Row().Style(s.Gap(8), s.Width(s.Fill), s.Margin(6, 0, 0, 0)).Children(func() {
		ui.TextInput(a.authCode).Placeholder("授权码").Password(true).OnSubmit(a.on(a.submitAuthCode)).
			Style(field, s.Grow(1), s.Shrink(1), s.MinWidth(120)).Label("授权码")
		a.button("确认", button{look: is(ink), off: func() string {
			if why := busy(); why != "" {
				return why
			}
			if strings.TrimSpace(a.authCode.Get()) == "" {
				return "先粘贴授权码"
			}
			return ""
		}, do: a.submitAuthCode})
	})
	ui.Row().Style(s.Gap(8)).Children(func() {
		a.button("重新打开授权页", button{off: busy, do: a.startBinding})
		a.button("取消", button{look: is(ghost), do: func() {
			a.binding = false
			a.authCode.Set("")
		}})
	})
}
