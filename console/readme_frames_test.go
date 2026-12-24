package main

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// demoRunnersJSON defines fictional model families (Opal, Willow, Cedar, Linen) with no
// real model names, local paths, or private tailnet hosts.
const demoRunnersJSON = `{
  "opal-32b-q8": {
    "slug": "opal-32b-q8",
    "alias": "Opal-32B-Instruct-Q8_0",
    "title": "Opal-32B Instruct",
    "name": "Opal-32B Instruct (Q8_0)",
    "base": "studio/Opal-32B",
    "tags": ["32B 稠密", "Q8_0", "视觉", "MTP"],
    "note": "约 1/3 显存，加载最快",
    "root_dir": "/demo",
    "min_vram_mib": 1,
    "files": [{"name": "opal-32b-q8.gguf", "size": 34800000000, "role": "main"}],
    "code": "print('demo')"
  },
  "opal-32b-q4": {
    "slug": "opal-32b-q4",
    "alias": "Opal-32B-Fast-Q4_K_M",
    "title": "Opal-32B Fast",
    "name": "Opal-32B Fast (Q4_K_M)",
    "base": "studio/Opal-32B",
    "tags": ["32B 稠密", "Q4_K_M", "视觉"],
    "note": "轻量量化版",
    "root_dir": "/demo",
    "min_vram_mib": 1,
    "files": [{"name": "opal-32b-q4.gguf", "size": 20400000000, "role": "main"}],
    "code": "print('demo')"
  },
  "willow-90b-q4": {
    "slug": "willow-90b-q4",
    "alias": "Willow-90B-Pro-Q4_K_XL",
    "title": "Willow-90B Pro",
    "name": "Willow-90B Pro (Q4_K_XL)",
    "base": "studio/Willow-90B",
    "tags": ["90B-A8B MoE", "Q4_K_XL", "视觉", "MTP"],
    "note": "长上下文主力",
    "root_dir": "/demo",
    "min_vram_mib": 1,
    "files": [{"name": "willow-90b-q4.gguf", "size": 56200000000, "role": "main"}],
    "code": "print('demo')"
  },
  "willow-90b-iq3": {
    "slug": "willow-90b-iq3",
    "alias": "Willow-90B-Lite-IQ3_M",
    "title": "Willow-90B Lite",
    "name": "Willow-90B Lite (IQ3_M)",
    "base": "studio/Willow-90B",
    "tags": ["90B-A8B MoE", "IQ3_M", "视觉"],
    "note": "更低显存占用",
    "root_dir": "/demo",
    "min_vram_mib": 1,
    "files": [{"name": "willow-90b-iq3.gguf", "size": 42600000000, "role": "main"}],
    "code": "print('demo')"
  },
  "cedar-24b-bf16": {
    "slug": "cedar-24b-bf16",
    "alias": "Cedar-24B-Instruct-BF16",
    "title": "Cedar-24B",
    "name": "Cedar-24B (BF16)",
    "tags": ["24B 稠密", "BF16", "MTP"],
    "note": "全精度推理",
    "root_dir": "/demo",
    "min_vram_mib": 1,
    "files": [{"name": "cedar-24b-bf16.gguf", "size": 48200000000, "role": "main"}],
    "code": "print('demo')"
  },
  "linen-120b-q4": {
    "slug": "linen-120b-q4",
    "alias": "Linen-120B-MoE-Q4_K",
    "title": "Linen-120B",
    "name": "Linen-120B (Q4_K)",
    "tags": ["120B-A12B MoE", "Q4_K", "视觉"],
    "note": "旗舰推理",
    "root_dir": "/demo",
    "min_vram_mib": 1,
    "files": [{"name": "linen-120b-q4.gguf", "size": 74500000000, "role": "main"}],
    "code": "print('demo')"
  }
}`

// demoBaseTime is a fixed local timestamp so recorded screenshots and videos are deterministic.
func demoBaseTime() time.Time {
	return time.Date(2026, 12, 24, 21, 30, 0, 250_000_000, time.Local)
}

// demoApp returns an offline App populated strictly with fictional accounts, URLs, paths,
// models (Opal, Willow, Cedar, Linen), billing ledger, F1 usage breakdown, and history.
func demoApp(t *testing.T, connected, withCredits bool) *App {
	t.Helper()
	dir := t.TempDir()
	runners := filepath.Join(dir, "colab_kernel_runners.json")
	if err := os.WriteFile(runners, []byte(demoRunnersJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	p := Paths{
		ConfigDir: dir,
		Settings:  filepath.Join(dir, "settings.json"),
		Keeper:    filepath.Join(dir, "keeper.json"),
		Token:     filepath.Join(dir, "server_token.json"),
		Runners:   []string{runners},
	}
	a := newApp(p)
	a.disableBackground = true
	now := demoBaseTime()
	a.now = func() time.Time { return now }
	a.tsURL.Set("https://chat.example.com")
	a.mcpRoot.Set("~/workspace/demo")
	a.serverURL = "https://demo.example.com"
	a.urlDraft.Set(a.serverURL)
	a.lastModel = "opal-32b-q8"
	a.acct = Account{
		Known:    true,
		LoggedIn: true,
		Email:    "alex@example.com",
		Balance:  2795.70,
		Burn:     10.05,
		Active:   1,
		Endpoint: "gpu-g4-s-asso1c0-demo0001",
		Accel:    "G4",
	}
	if withCredits {
		lot := func(left, amount float64, agoDays int) CreditLot {
			at := now.AddDate(0, 0, -agoDays)
			return CreditLot{Left: left, Amount: amount, After: at, Seen: at.Add(time.Minute), Expires: at.AddDate(0, 0, 90)}
		}
		a.acct.Credits = []CreditLot{
			lot(120.00, 500, 62),
			lot(500.00, 500, 38),
			lot(2175.70, 2500, 8),
		}
	}
	a.acctAt = now.Add(-30 * time.Second)
	a.history = usageHistory{
		since: now.AddDate(0, 0, -10),
		sessions: []pastSession{
			{start: now.AddDate(0, 0, -5), end: now.AddDate(0, 0, -5).Add(110 * time.Minute), gpu: "G4", spent: 18.42, exact: true, why: endedIdle, use: &usageSeconds{Busy: 3900, Loading: 720, Idle: 1980}},
			{start: now.AddDate(0, 0, -3), end: now.AddDate(0, 0, -3).Add(85 * time.Minute), gpu: "G4", spent: 14.20, exact: true, why: endedManual, use: &usageSeconds{Busy: 3400, Loading: 560, Idle: 1140}},
			{start: now.AddDate(0, 0, -1), end: now.AddDate(0, 0, -1).Add(143 * time.Minute), gpu: "G4", spent: 23.94, exact: false, why: endedIdle, use: &usageSeconds{Busy: 4200, Loading: 900, Idle: 3480}},
		},
	}
	a.logs = []string{
		"20:05:40 开始唤醒 Colab G4 实例并部署服务端…",
		"20:06:12 已连接云端 NVIDIA RTX PRO 6000",
		"20:06:14 本机 MCP 桥已启动",
		"20:07:45 Opal-32B Instruct (Q8_0) 已就绪",
	}

	if !connected {
		stateIdle(a)
		a.acct.Endpoint, a.acct.Accel = "", ""
		a.access = Access{At: now, Llama: LlamaProbe{Err: "超时"}, MCPUp: false}
		return a
	}

	// 16 five-minute settlements at 10.05 CU/h ending 2 minutes ago -> measured rate 10.05 CU/h.
	startAt := now.Add(-82 * time.Minute)
	pts := settlements(startAt, 2809.82, 16, 5*time.Minute, 10.05, 0.01)
	bal := math.Round(pts[len(pts)-1].Balance*100) / 100
	pts[len(pts)-1].Balance = bal
	a.acct.Balance = bal
	a.ledger = Ledger{
		Balance:      bal,
		CheckedAt:    now.Add(-10 * time.Second),
		Active:       1,
		OfficialRate: 10.05,
		Session: &LedgerSession{
			StartBalance: 2809.82,
			StartAt:      startAt,
			Exact:        true,
			Points:       pts,
		},
	}

	yes := true
	st := &Status{
		GPUName:        "NVIDIA RTX PRO 6000 Blackwell Server Edition",
		VRAMUsed:       52.4,
		VRAMTotal:      95.6,
		RAMUsed:        67.9,
		RAMTotal:       177,
		DiskUsed:       48.1,
		DiskTotal:      236,
		Uptime:         4920,
		SessionCU:      math.Round((2809.82-bal)*100) / 100,
		Burn:           10.05,
		IdleTimeoutMin: 30,
		IdleRemaining:  1560,
		Use:            &usageSeconds{Busy: 2400, Loading: 680, Idle: 1840},
		LLM: &LLMServer{
			Online:        true,
			State:         modelReady,
			Alias:         "Opal-32B-Instruct-Q8_0",
			ModelID:       "opal-32b-q8",
			SlotsTotal:    1,
			NCtx:          262144,
			LastActiveAge: 185,
			MCP:           &MCPBridge{Listening: true, Owner: "proc", Reachable: &yes},
		},
		Console: []string{
			"[20:06:12] Colab-yoga server ready on :8081",
			"[20:06:14] [MCP 桥] 已在 127.0.0.1:3426 常驻",
			"[20:07:45] Loaded Opal-32B-Instruct-Q8_0 (34.8 GB)",
		},
	}
	a.applyStatus(st)
	// Populate natural sparkline curves ending at the current readings.
	a.hist[0], a.hist[1], a.hist[2] = nil, nil, nil
	for i := range 40 {
		f := float64(i) / 39
		vram := 49.0 + 3.4*f + 1.8*math.Sin(float64(i)*0.35)
		ram := 62.5 + 5.4*f + 2.1*math.Cos(float64(i)*0.28)
		disk := 47.2 + 0.9*f
		if i == 39 {
			vram, ram, disk = st.VRAMUsed, st.RAMUsed, st.DiskUsed
		}
		a.hist[0] = append(a.hist[0], vram/st.VRAMTotal)
		a.hist[1] = append(a.hist[1], ram/st.RAMTotal)
		a.hist[2] = append(a.hist[2], disk/st.DiskTotal)
	}
	a.histAt = now.Add(-3 * time.Second)
	up := true
	a.access = Access{
		At:     now,
		Llama:  LlamaProbe{OK: true, Alias: "Opal-32B-Instruct-Q8_0", NCtx: 262144, SlotsTotal: 1},
		Magpie: MagpieProbe{Installed: true, ProviderID: "colab-demo", ProviderName: "Colab Demo", Off: false, GatewayUp: &up, Listed: true},
		MCPUp:  true,
	}
	a.keeper = Keeper{Alive: true, Beats: 120}
	return a
}

// recorder drives a Tester frame by frame at exact code timing, writing PNGs to dir.
type recorder struct {
	t      *testing.T
	a      *App
	tt     *window
	dir    string
	clock  time.Time
	step   time.Duration
	frame  int
	flyGen uint64
	flyAt  time.Time
	enc    png.Encoder
}

func newRecorder(t *testing.T, a *App, w, h int, scale float32, fps int, dir string) *recorder {
	t.Helper()
	if dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	base := a.now()
	r := &recorder{
		t:     t,
		a:     a,
		dir:   dir,
		clock: base,
		step:  time.Second / time.Duration(fps),
		enc:   png.Encoder{CompressionLevel: png.BestSpeed},
	}
	a.now = func() time.Time { return r.clock }
	r.tt = show(t, a, w, h)
	var settled time.Duration = 16 * time.Millisecond // show() calls Frame() once
	if scale > 1 {
		r.tt.SetScale(scale)
		settled += 16 * time.Millisecond
	}
	// Let entrance animations settle before frame 0 so there is no blank or mid-pop first frame.
	r.tt.Advance(2 * time.Second)
	settled += 2*time.Second + 16*time.Millisecond
	r.clock = base.Add(settled)
	// Re-anchor timestamps to r.clock so Tester's pt.Now() and a.now() match exactly.
	if a.connected && a.status != nil {
		a.statusAt = r.clock
		a.histAt = r.clock.Add(-3 * time.Second)
	}
	if a.ledger.Session != nil {
		a.ledger.CheckedAt = r.clock.Add(-10 * time.Second)
	}
	a.acctAt = r.clock.Add(-30 * time.Second)
	return r
}

func (r *recorder) trackFlight() {
	if r.a.flyGen != r.flyGen {
		r.flyGen = r.a.flyGen
		if r.a.flyPhase == 1 {
			r.flyAt = r.clock
		}
	}
	if r.a.flyPhase == 1 && !r.clock.Before(r.flyAt.Add(flyTouchdown)) {
		r.a.flyPhase = 2
		r.a.changed()
	}
	if r.a.flyPhase > 0 && !r.clock.Before(r.flyAt.Add(flyFinish)) {
		r.a.settleFlight()
		r.a.changed()
	}
}

func (r *recorder) snap() {
	if r.dir == "" {
		return
	}
	path := filepath.Join(r.dir, fmt.Sprintf("frame_%04d.png", r.frame))
	f, err := os.Create(path)
	if err != nil {
		r.t.Fatal(err)
	}
	if err := r.enc.Encode(f, r.tt.Image()); err != nil {
		f.Close()
		r.t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		r.t.Fatal(err)
	}
	r.frame++
}

// play records d of output video. When speed > 1 and syncTester is false, UI animations run
// at real 1x time while the console's wall clock accelerates by speed; when syncTester is true,
// both clocks advance together by speed (used for the 30 s grab ring).
func (r *recorder) play(d time.Duration, speed float64, syncTester bool) {
	frames := max(1, int(math.Round(d.Seconds()/r.step.Seconds())))
	for range frames {
		r.clock = r.clock.Add(time.Duration(float64(r.step) * speed))
		r.trackFlight()
		if r.a.clockChanged() {
			r.a.changed()
		}
		adv := r.step
		if syncTester {
			adv = time.Duration(float64(r.step) * speed)
		}
		if adv > 16*time.Millisecond {
			r.tt.Advance(adv - 16*time.Millisecond)
		} else {
			r.tt.Frame()
		}
		r.snap()
	}
}

// hold writes identical frames of a settled view (or keeps animations ticking if tick=true).
func (r *recorder) holdStill(d time.Duration) {
	frames := max(1, int(math.Round(d.Seconds()/r.step.Seconds())))
	img := r.tt.Image()
	for range frames {
		if r.dir != "" {
			path := filepath.Join(r.dir, fmt.Sprintf("frame_%04d.png", r.frame))
			f, err := os.Create(path)
			if err != nil {
				r.t.Fatal(err)
			}
			if err := r.enc.Encode(f, img); err != nil {
				f.Close()
				r.t.Fatal(err)
			}
			_ = f.Close()
			r.frame++
		}
	}
}

func (r *recorder) park() {
	r.tt.MoveTo(ui.Point{X: 2, Y: 56})
	r.clock = r.clock.Add(16 * time.Millisecond)
	r.trackFlight()
	r.snap()
}

func (r *recorder) click(label string) {
	r.t.Helper()
	if err := r.tt.Click(label); err != nil {
		r.t.Fatalf("click %q: %v", label, err)
	}
	r.clock = r.clock.Add(16 * time.Millisecond)
	r.trackFlight()
	r.snap()
	r.park()
}

func (r *recorder) move(p ui.Point) {
	r.tt.MoveTo(p)
	r.clock = r.clock.Add(16 * time.Millisecond)
	r.trackFlight()
	r.snap()
}

func savePNG(t *testing.T, path string, img image.Image) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, img); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func cropRGBA(src *image.RGBA, rect image.Rectangle) *image.RGBA {
	rect = rect.Intersect(src.Bounds())
	dst := image.NewRGBA(image.Rect(0, 0, rect.Dx(), rect.Dy()))
	draw.Draw(dst, dst.Bounds(), src, rect.Min, draw.Src)
	return dst
}

func toRGBA(c s.Color) color.RGBA { return color.RGBA{R: c.R, G: c.G, B: c.B, A: c.A} }

// scaleArea downscales src to w×h using exact area averaging (sharp anti-aliased text).
func scaleArea(src *image.RGBA, w, h int) *image.RGBA {
	b := src.Bounds()
	sw, sh := float64(b.Dx()), float64(b.Dy())
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		y0, y1 := float64(y)*sh/float64(h), float64(y+1)*sh/float64(h)
		iy0, iy1 := int(math.Floor(y0)), min(b.Dy()-1, int(math.Ceil(y1))-1)
		for x := range w {
			x0, x1 := float64(x)*sw/float64(w), float64(x+1)*sw/float64(w)
			ix0, ix1 := int(math.Floor(x0)), min(b.Dx()-1, int(math.Ceil(x1))-1)
			var r, g, bl, a, wt float64
			for sy := iy0; sy <= iy1; sy++ {
				wy := min(float64(sy+1), y1) - max(float64(sy), y0)
				for sx := ix0; sx <= ix1; sx++ {
					wx := min(float64(sx+1), x1) - max(float64(sx), x0)
					k := wx * wy
					c := src.RGBAAt(b.Min.X+sx, b.Min.Y+sy)
					r += float64(c.R) * k
					g += float64(c.G) * k
					bl += float64(c.B) * k
					a += float64(c.A) * k
					wt += k
				}
			}
			dst.SetRGBA(x, y, color.RGBA{R: uint8(r/wt + 0.5), G: uint8(g/wt + 0.5), B: uint8(bl/wt + 0.5), A: uint8(a/wt + 0.5)})
		}
	}
	return dst
}

// padCanvas centers src on a solid bg canvas with pad pixels on each side.
func padCanvas(src *image.RGBA, pad int, bg, border color.RGBA, drawBorder bool) *image.RGBA {
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	dst := image.NewRGBA(image.Rect(0, 0, w+pad*2, h+pad*2))
	draw.Draw(dst, dst.Bounds(), image.NewUniform(bg), image.Point{}, draw.Src)
	rect := image.Rect(pad, pad, pad+w, pad+h)
	draw.Draw(dst, rect, src, src.Bounds().Min, draw.Src)
	if drawBorder {
		for x := rect.Min.X - 1; x <= rect.Max.X; x++ {
			dst.SetRGBA(x, rect.Min.Y-1, border)
			dst.SetRGBA(x, rect.Max.Y, border)
		}
		for y := rect.Min.Y; y < rect.Max.Y; y++ {
			dst.SetRGBA(rect.Min.X-1, y, border)
			dst.SetRGBA(rect.Max.X, y, border)
		}
	}
	return dst
}

// stackStrips stacks horizontal strips vertically on bg with pad/gap and 1px borders.
func stackStrips(strips []*image.RGBA, pad, gap int, bg, border color.RGBA) *image.RGBA {
	sw, sh := strips[0].Bounds().Dx(), strips[0].Bounds().Dy()
	w, h := sw+pad*2, len(strips)*sh+(len(strips)-1)*gap+pad*2
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(dst, dst.Bounds(), image.NewUniform(bg), image.Point{}, draw.Src)
	for i, st := range strips {
		y := pad + i*(sh+gap)
		rect := image.Rect(pad, y, pad+sw, y+sh)
		draw.Draw(dst, rect, st, st.Bounds().Min, draw.Src)
		for x := rect.Min.X - 1; x <= rect.Max.X; x++ {
			dst.SetRGBA(x, rect.Min.Y-1, border)
			dst.SetRGBA(x, rect.Max.Y, border)
		}
		for yy := rect.Min.Y; yy < rect.Max.Y; yy++ {
			dst.SetRGBA(rect.Min.X-1, yy, border)
			dst.SetRGBA(rect.Max.X, yy, border)
		}
	}
	return dst
}

// frameCover centers a downscaled screenshot cleanly inside a 1500×600 dark cover canvas.
func frameCover(src *image.RGBA, cw, ch int) *image.RGBA {
	const padY = 18
	th := ch - padY*2
	tw := int(math.Round(float64(th) * float64(src.Bounds().Dx()) / float64(src.Bounds().Dy())))
	scaled := scaleArea(src, tw, th)
	dst := image.NewRGBA(image.Rect(0, 0, cw, ch))
	bg := color.RGBA{R: 20, G: 20, B: 19, A: 255}
	draw.Draw(dst, dst.Bounds(), image.NewUniform(bg), image.Point{}, draw.Src)
	x0, y0 := (cw-tw)/2, padY
	rect := image.Rect(x0, y0, x0+tw, y0+th)
	draw.Draw(dst, rect, scaled, image.Point{}, draw.Src)
	bdr := toRGBA(darkPalette.BorderStrong)
	for x := rect.Min.X - 1; x <= rect.Max.X; x++ {
		dst.SetRGBA(x, rect.Min.Y-1, bdr)
		dst.SetRGBA(x, rect.Max.Y, bdr)
	}
	for y := rect.Min.Y; y < rect.Max.Y; y++ {
		dst.SetRGBA(rect.Min.X-1, y, bdr)
		dst.SetRGBA(rect.Max.X, y, bdr)
	}
	return dst
}

// TestReadmeShots writes the README screenshots (dashboard-dark.png, dashboard-light.png,
// mcp-fallback.png) using fictional data. README_SHOTS_DIR=... go test -run ReadmeShots
func TestReadmeShots(t *testing.T) {
	dir := os.Getenv("README_SHOTS_DIR")
	if dir == "" {
		t.Skip("set README_SHOTS_DIR to write README screenshots")
	}
	for _, theme := range []string{"dark", "light"} {
		a := demoApp(t, true, false)
		a.themeName = theme
		tt := show(t, a, 1440, 900)
		tt.Frame()
		tt.Advance(2 * time.Second)
		savePNG(t, filepath.Join(dir, "dashboard-"+theme+".png"), tt.Image())
	}
	a := demoApp(t, false, false)
	a.mcpStartErr = "端口 3426 被其他程序占用"
	tt := show(t, a, 1024, 640)
	tt.Frame()
	tt.Advance(2 * time.Second)
	tt.Scroll(ui.Point{X: 900, Y: 520}, 0, 700)
	tt.Advance(600 * time.Millisecond)
	savePNG(t, filepath.Join(dir, "mcp-fallback.png"), tt.Image())
}

// TestReadmeFrames writes the frames of the README's animation (docs/motion.gif): one
// session from an empty console to a model answering and switching to light mode.
// FRAMES_DIR=... go test -run ReadmeFrames
func TestReadmeFrames(t *testing.T) {
	dir := os.Getenv("FRAMES_DIR")
	if dir == "" {
		t.Skip("set FRAMES_DIR to write the frames")
	}
	a := demoApp(t, false, false)
	full := demoApp(t, true, false)
	st, llm := *full.status, *full.status.LLM
	r := newRecorder(t, a, 1080, 675, 1, 15, dir)

	r.holdStill(800 * time.Millisecond)
	r.tt.Scroll(ui.Point{X: 800, Y: 550}, 0, 700)
	r.play(600*time.Millisecond, 1, false)
	r.click("启动")
	r.play(750*time.Millisecond, 1, false)
	a.access.MCPUp = true
	a.finishMCPStart(mcpStart{OK: true, State: "started"})
	a.changed()
	r.play(700*time.Millisecond, 1, false)
	r.tt.Scroll(ui.Point{X: 800, Y: 350}, 0, -1200)
	r.play(550*time.Millisecond, 1, false)

	r.click("唤醒 G4")
	for _, l := range []struct {
		line string
		d    time.Duration
	}{
		{"WAKE_LOG: 🔍 正在检查账号下已有的 Colab 实例...", 400 * time.Millisecond},
		{"WAKE_LOG: 🚀 正在向 Google Colab 申请分配 G4 实例...", 800 * time.Millisecond},
		{"WAKE_LOG: ✅ 成功分配 G4 云端虚拟机！正在等待容器内核就绪...", 850 * time.Millisecond},
		{"WAKE_LOG: 正在上传 Colab-yoga 服务端代码 (colab_yoga_server.py)...", 700 * time.Millisecond},
		{"WAKE_LOG: 正在下发控制接口令牌...", 400 * time.Millisecond},
	} {
		a.noteWake(cleanWakeLine(l.line))
		a.changed()
		r.play(l.d, 25, false)
	}
	a.wakeStage, a.wakeLine = len(wakeStages)-1, "云端服务已就绪"
	a.changed()
	r.play(400*time.Millisecond, 25, false)

	// Connected, waiting for a model.
	llm.Online, llm.State = false, modelOff
	st.LLM, st.Uptime, st.VRAMUsed, st.IdleRemaining, st.Use = &llm, 118, 0.6, 1800, nil
	a.waking, a.serverURL = false, "https://demo.example.com"
	a.acct.Active, a.acct.Burn, a.acct.Accel, a.acct.Endpoint = 1, 10.05, "G4", "gpu-g4-s-asso1c0-demo0001"
	a.keeper = Keeper{Alive: true, Beats: 1}
	since := r.clock
	report := func() {
		st.Uptime = 118 + r.clock.Sub(since).Seconds()
		a.applyStatus(&st)
		a.changed()
	}
	report()
	r.play(1000*time.Millisecond, 1, false)

	a.lastModel = "opal-32b-q8"
	r.click("加载模型")
	r.play(1100*time.Millisecond, 1, false)
	r.click("加载上次使用")
	a.asking = false
	st.IsDownloading = true
	for p := 0.10; p < 1; p += 0.14 {
		st.TaskProgress = p
		st.TaskMessage = fmt.Sprintf("并发下载进度: %.0f%% (%.1f / 34.8 GiB)，均速 3120 MB/s", p*100, p*34.8)
		report()
		r.play(240*time.Millisecond, 10, false)
	}
	st.IsDownloading, st.IsLoading, st.TaskProgress, st.TaskMessage = false, true, 0, "正在把权重装入显存…"
	for _, used := range []float64{9.5, 24.1, 41.7} {
		st.VRAMUsed = used
		report()
		r.play(280*time.Millisecond, 10, false)
	}
	llm.Online, llm.State = true, modelReady
	st.IsLoading, st.TaskMessage, st.VRAMUsed = false, "", 52.4
	a.access.Llama = LlamaProbe{OK: true, Alias: llm.Alias, NCtx: llm.NCtx, SlotsTotal: 1}
	report()
	r.play(1500*time.Millisecond, 1, false)

	r.click("切换到浅色")
	r.play(1400*time.Millisecond, 1, false)
	t.Logf("%d frames in %s", r.frame, dir)
}
