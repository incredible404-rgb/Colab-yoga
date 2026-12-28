package main

import (
	"fmt"
	"image"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// TestPostAssets renders static PNGs and 60fps 2x frame sequences for the X release article.
// ASSETS_DIR=... go test -v -run TestPostAssets[/subtest]
func TestPostAssets(t *testing.T) {
	out := os.Getenv("ASSETS_DIR")
	if out == "" {
		t.Skip("set ASSETS_DIR to render post assets")
	}
	framesRoot := os.Getenv("ASSETS_FRAMES_DIR")
	if framesRoot == "" {
		framesRoot = filepath.Join(out, "frames")
	}

	t.Run("cover", func(t *testing.T) {
		a := demoApp(t, true, false)
		a.catalog = a.catalog[:5]
		a.folded = map[string]bool{"studio/willow-90b": true}
		r := newRecorder(t, a, 1440, 676, 2, 60, "")
		savePNG(t, filepath.Join(out, "cover.png"), frameCover(r.tt.Image(), 1500, 600))
	})

	t.Run("s1-topbar", func(t *testing.T) {
		var strips []*image.RGBA
		for idx, fn := range []func(*App){
			func(a *App) {
				stateIdle(a)
				a.acct.Endpoint, a.acct.Accel = "", ""
				a.access = Access{At: a.now(), Llama: LlamaProbe{Err: "超时"}}
			},
			func(a *App) {
				stateNoModel(a)
				a.switching, a.switchAt = "opal-32b-q8", a.now().Add(-54*time.Second)
				a.status.IsDownloading, a.status.TaskProgress = true, 0.46
				a.status.TaskMessage = "并发下载进度: 46% (16.0 / 34.8 GiB)，均速 3120 MB/s"
			},
			func(*App) {},
		} {
			a := demoApp(t, true, false)
			fn(a)
			r := newRecorder(t, a, 1440, 900, 2, 60, "")
			if idx == 1 {
				phase := r.clock.UnixMilli() % 1400
				r.tt.Advance(time.Duration((1400+260-phase)%1400) * time.Millisecond)
			}
			strips = append(strips, cropRGBA(r.tt.Image(), image.Rect(0, 0, 2880, 120)))
		}
		savePNG(t, filepath.Join(out, "s1-topbar.png"), stackStrips(strips, 36, 28, toRGBA(darkPalette.Bg), toRGBA(darkPalette.BorderStrong)))
	})

	t.Run("s2-gpu-after", func(t *testing.T) {
		a := demoApp(t, false, false)
		a.page = "connection"
		r := newRecorder(t, a, 1440, 900, 2, 60, "")
		hdr, ok1 := r.tt.Find("云端实例")
		btn, ok2 := r.tt.Find("唤醒 G4")
		if !ok1 || !ok2 {
			t.Fatalf("connection page anchors missing: %v %v", ok1, ok2)
		}
		// Exact Runtime card bounds (24 DIP inner card padding) padded symmetrically on dark Bg.
		card := cropRGBA(r.tt.Image(), image.Rect(int((hdr.X-25)*2), int((hdr.Y-25)*2), int(1408*2)+2, int((btn.Y+btn.H+25)*2)))
		savePNG(t, filepath.Join(out, "s2-gpu-after.png"), padCanvas(card, 40, toRGBA(darkPalette.Bg), toRGBA(darkPalette.Border), false))
	})

	t.Run("s3-use", func(t *testing.T) {
		a := demoApp(t, true, true)
		r := newRecorder(t, a, 1440, 900, 2, 60, "")
		hdr, ok1 := r.tt.Find("算力账单")
		foot, ok2 := r.tt.Find("后台保活运行中：关掉这个窗口也不影响 GPU")
		if !ok1 || !ok2 {
			t.Fatalf("bill card anchors missing: %v %v", ok1, ok2)
		}
		card := cropRGBA(r.tt.Image(), image.Rect(int((hdr.X-25)*2), int((hdr.Y-25)*2), int(1408*2)+2, int((foot.Y+foot.H+25)*2)))
		savePNG(t, filepath.Join(out, "s3-use.png"), padCanvas(card, 40, toRGBA(darkPalette.Bg), toRGBA(darkPalette.Border), false))
	})

	t.Run("v1-session", func(t *testing.T) {
		a := demoApp(t, false, false)
		full := demoApp(t, true, false)
		st, llm := *full.status, *full.status.LLM
		r := newRecorder(t, a, 1440, 900, 2, 60, filepath.Join(framesRoot, "v1-session"))
		r.holdStill(550 * time.Millisecond)
		r.click("唤醒 G4")
		for _, step := range []struct {
			line string
			d    time.Duration
		}{
			{"WAKE_LOG: 🔍 正在检查账号下已有的 Colab 实例...", 650 * time.Millisecond},
			{"WAKE_LOG: 🚀 正在向 Google Colab 申请分配 G4 实例...", 1350 * time.Millisecond},
			{"WAKE_LOG: ✅ 成功分配 G4 云端虚拟机！正在等待容器内核就绪...", 1450 * time.Millisecond},
			{"WAKE_LOG: 正在上传 Colab-yoga 服务端代码 (colab_yoga_server.py)...", 1150 * time.Millisecond},
			{"WAKE_LOG: 正在下发控制接口令牌...", 650 * time.Millisecond},
		} {
			a.noteWake(cleanWakeLine(step.line))
			a.changed()
			r.play(step.d, 12, false)
		}
		a.wakeStage, a.wakeLine = len(wakeStages)-1, "后端已就绪"
		a.changed()
		r.play(650*time.Millisecond, 12, false)

		llm.Online, llm.State = false, modelOff
		st.LLM, st.Uptime, st.VRAMUsed, st.IdleRemaining, st.Use = &llm, 72, 0.6, 1800, nil
		a.waking, a.serverURL = false, "https://demo.example.com"
		a.acct.Active, a.acct.Burn, a.acct.Accel, a.acct.Endpoint = 1, 10.05, "G4", "gpu-g4-s-asso1c0-demo0001"
		a.keeper = Keeper{Alive: true, Beats: 1}
		a.access.MCPUp = true
		since := r.clock
		report := func() {
			elapsed := r.clock.Sub(since).Seconds()
			st.Uptime = 72 + elapsed
			st.IdleRemaining = max(0, 1800-elapsed)
			a.applyStatus(&st)
			a.changed()
		}
		report()
		r.play(1700*time.Millisecond, 1, false)

		a.lastModel = "opal-32b-q8"
		r.click("加载模型")
		r.play(1500*time.Millisecond, 1, false)
		r.click("加载上次使用")
		a.asking = false
		st.IsDownloading = true
		for p := 0.08; p < 1; p += 0.09 {
			st.TaskProgress = p
			st.TaskMessage = fmt.Sprintf("并发下载进度: %.0f%% (%.1f / 34.8 GiB)，均速 3120 MB/s", p*100, p*34.8)
			report()
			r.play(340*time.Millisecond, 12, false)
		}
		st.IsDownloading, st.IsLoading, st.TaskProgress, st.TaskMessage = false, true, 0, "正在把权重装入显存…"
		for _, used := range []float64{10.2, 23.8, 38.4, 49.6} {
			st.VRAMUsed = used
			report()
			r.play(520*time.Millisecond, 12, false)
		}
		llm.Online, llm.State = true, modelReady
		st.IsLoading, st.TaskMessage, st.VRAMUsed = false, "", 52.4
		a.access.Llama = LlamaProbe{OK: true, Alias: llm.Alias, NCtx: llm.NCtx, SlotsTotal: 1}
		report()
		r.play(3000*time.Millisecond, 1, false)
		r.holdStill(650 * time.Millisecond)
	})

	t.Run("v2-grab-ring", func(t *testing.T) {
		a := demoApp(t, false, false)
		r := newRecorder(t, a, 1440, 900, 2, 60, filepath.Join(framesRoot, "v2-grab-ring"))
		r.holdStill(550 * time.Millisecond)
		r.click("一直抢 G4")
		r.play(450*time.Millisecond, 1, false)
		r.play(4900*time.Millisecond, 6, true) // ~29.4 s of turn 1 at x6
		a.noteGrab(a.now(), `WAKE_GRAB: {"attempt": 1, "next_s": 0, "reason": "Colab 暂时没有空闲机器"}`)
		a.changed()
		r.play(1150*time.Millisecond, 1, false) // retraction + attempt rolls 1 -> 2 at 1x
		r.play(2300*time.Millisecond, 6, true)  // ~14 s into turn 2 at x6
		a.wakeStage = 1
		a.noteWake("成功分配 G4 云端虚拟机！正在等待容器内核就绪…")
		a.grabbed()
		a.changed()
		r.play(1850*time.Millisecond, 1, false) // closes green + tick -> transitions to stages
		a.noteWake("正在上传 Colab-yoga 服务端代码 (colab_yoga_server.py)…")
		a.changed()
		r.play(1300*time.Millisecond, 1, false)
	})

	t.Run("v3-rail", func(t *testing.T) {
		a := demoApp(t, true, false)
		r := newRecorder(t, a, 1440, 900, 2, 60, filepath.Join(framesRoot, "v3-rail"))
		r.holdStill(650 * time.Millisecond)
		r.click("置顶 Willow-90B")
		r.play(2300*time.Millisecond, 1, false)
		r.click("收起 Opal-32B")
		r.play(2400*time.Millisecond, 1, false)
		src, ok1 := r.tt.Find("Linen-120B (Q4_K)")
		dst, ok2 := r.tt.Find("Cedar-24B (BF16)")
		if !ok1 || !ok2 {
			t.Fatalf("rail drag anchors missing: %v %v", ok1, ok2)
		}
		from := ui.Point{X: src.X + 24, Y: src.Center().Y}
		to := ui.Point{X: src.X + 24, Y: dst.Center().Y}
		r.tt.Press(from, 0)
		r.clock = r.clock.Add(16 * time.Millisecond)
		r.snap()
		const dragSteps = 46
		for i := 1; i <= dragSteps; i++ {
			k := float32(i) / dragSteps
			e := k * k * (3 - 2*k)
			r.move(ui.Point{X: from.X, Y: from.Y + (to.Y-from.Y)*e})
		}
		r.play(180*time.Millisecond, 1, false)
		r.tt.Release(to)
		r.clock = r.clock.Add(16 * time.Millisecond)
		r.trackFlight()
		r.snap()
		r.park()
		r.play(2700*time.Millisecond, 1, false)
		r.holdStill(700 * time.Millisecond)
	})

	t.Run("v4-live", func(t *testing.T) {
		a := demoApp(t, true, false)
		// Shift previous settlements back 3 min so a new 5-min step (-0.84 CU) keeps measured rate at ~10.05 CU/h.
		a.ledger.Session.StartAt = a.ledger.Session.StartAt.Add(-3 * time.Minute)
		for i := range a.ledger.Session.Points {
			a.ledger.Session.Points[i].At = a.ledger.Session.Points[i].At.Add(-3 * time.Minute)
		}
		a.status.IdleRemaining = 1560.75
		r := newRecorder(t, a, 1440, 900, 2, 60, filepath.Join(framesRoot, "v4-live"))
		r.play(1350*time.Millisecond, 1, false)
		st := *a.status
		st.VRAMUsed, st.RAMUsed, st.DiskUsed = 59.2, 73.4, 48.5
		st.Uptime, st.IdleRemaining = a.uptimeAt(r.clock), a.idleRemainingAt(r.clock)
		a.applyStatus(&st)
		a.changed()
		r.play(1750*time.Millisecond, 1, false)
		nextBal := a.ledger.Balance - 0.84
		a.ledger.Balance, a.ledger.CheckedAt, a.acct.Balance = nextBal, r.clock, nextBal
		a.ledger.Session.Points = append(a.ledger.Session.Points, LedgerPoint{At: r.clock, Balance: nextBal})
		a.changed()
		r.play(850*time.Millisecond, 1, false)
		st2 := *a.status
		st2.VRAMUsed, st2.RAMUsed, st2.DiskUsed = 54.6, 69.1, 48.7
		st2.Uptime, st2.IdleRemaining = a.uptimeAt(r.clock), a.idleRemainingAt(r.clock)
		a.applyStatus(&st2)
		a.changed()
		r.play(2700*time.Millisecond, 1, false)
	})

	t.Run("v5-nav", func(t *testing.T) {
		a := demoApp(t, true, false)
		r := newRecorder(t, a, 1440, 900, 2, 60, filepath.Join(framesRoot, "v5-nav"))
		r.holdStill(550 * time.Millisecond)
		r.click("连接")
		r.play(170*time.Millisecond, 1, false)
		r.click("仪表盘")
		r.play(170*time.Millisecond, 1, false)
		r.click("连接")
		r.play(1150*time.Millisecond, 1, false)
		r.click("仪表盘")
		r.play(1050*time.Millisecond, 1, false)
		r.click("日志")
		r.play(1700*time.Millisecond, 1, false)
		r.click("收起")
		r.play(1500*time.Millisecond, 1, false)
		r.holdStill(550 * time.Millisecond)
	})

	t.Run("v6-theme", func(t *testing.T) {
		a := demoApp(t, true, false)
		r := newRecorder(t, a, 1440, 900, 2, 60, filepath.Join(framesRoot, "v6-theme"))
		r.holdStill(550 * time.Millisecond)
		r.click("切换到浅色")
		r.play(1500*time.Millisecond, 1, false)
		r.click("切换到深色")
		r.play(1400*time.Millisecond, 1, false)
		r.holdStill(550 * time.Millisecond)
	})

	t.Run("v7-confirm", func(t *testing.T) {
		a := demoApp(t, true, false)
		r := newRecorder(t, a, 1440, 900, 2, 60, filepath.Join(framesRoot, "v7-confirm"))
		r.holdStill(550 * time.Millisecond)
		r.click("卸载")
		r.play(1350*time.Millisecond, 1, false)
		r.click("取消")
		r.play(450*time.Millisecond, 1, false)
		r.click("日志")
		r.play(900*time.Millisecond, 1, false)
		r.click("清空")
		r.play(1600*time.Millisecond, 1, false)
		r.click("撤销")
		r.play(1500*time.Millisecond, 1, false)
		r.holdStill(550 * time.Millisecond)
	})
}
