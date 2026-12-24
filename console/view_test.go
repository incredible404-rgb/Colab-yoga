package main

import (
	"bytes"
	"encoding/json"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// fakeApp is a connected console showing realistic data, with no window, network,
// bridge or settings file behind it.
func fakeApp(t *testing.T) *App {
	t.Helper()
	dir := t.TempDir()
	runners := writeRunners(t, dir, shippedRunners)
	p := Paths{ConfigDir: dir, Settings: filepath.Join(dir, "settings.json"), Keeper: filepath.Join(dir, "keeper.json"),
		Token: filepath.Join(dir, "server_token.json"), Runners: []string{runners}}
	a := newApp(p)
	a.disableBackground = true
	// A still clock: the countdown and uptime are drawn from it, and a real one would let a
	// test straddling a second boundary see them roll. Tests that need time to pass set their own.
	clock := time.Now()
	a.now = func() time.Time { return clock }
	a.tsURL.Set("http://qwen.example.ts.net:443")
	a.mcpRoot.Set(`C:\Users\example\Documents\Work`)
	a.serverURL = "https://abcdef.gradio.invalid"
	a.acct = Account{Known: true, LoggedIn: true, Email: "someone@gmail.com", Balance: 2795.70, Burn: 10.05,
		Active: 1, Endpoint: "gpu-g4-s-asso1c0-3i88lxeiohgl5", Accel: "G4"}
	yes := true
	a.applyStatus(&Status{
		GPUName: "NVIDIA RTX PRO 6000 Blackwell Server Edition", VRAMUsed: 52.4, VRAMTotal: 95.6,
		RAMUsed: 67.9, RAMTotal: 177, DiskUsed: 48.1, DiskTotal: 236, Uptime: 4790, SessionCU: 13.4, Burn: 10.05,
		IdleTimeoutMin: 30, IdleRemaining: 1560,
		LLM: &LLMServer{Online: true, Alias: "Gemma-4-31B-it-ARA-Heretic-Q8_0", ModelID: "gemma4-31b",
			SlotsTotal: 1, NCtx: 262144, LastActiveAge: 190, MCP: &MCPBridge{Listening: true, Owner: "proc", Reachable: &yes}},
		Console: []string{"[01:13:04] Running on public URL", "[01:13:05] [MCP 桥] 已在 127.0.0.1:3426 常驻"},
	})
	for i := range a.hist {
		a.hist[i] = slices.Repeat(a.hist[i], 41) // under two minutes of samples, on a clock that stands still
	}
	up := true
	a.access = Access{At: time.Now(), Llama: LlamaProbe{OK: true, Alias: "Gemma-4-31B-it-ARA-Heretic-Q8_0", NCtx: 262144, SlotsTotal: 1},
		Magpie: MagpieProbe{ProviderID: "qwen-colab", ProviderName: "Colab Qwen", Off: true, GatewayUp: &up, Listed: true},
		MCPUp:  true}
	a.keeper = Keeper{Alive: true, Beats: 120}
	return a
}

func TestDashboardShowsWhatMatters(t *testing.T) {
	a := fakeApp(t)
	tt := show(t, a, 1440, 900)
	for _, want := range []string{"算力账单", "当前模型", "2,795.70 CU", "10.05 CU/h", "01:19:50", "13.4 CU",
		"Gemma-4-31B (ARA Heretic Q8_0)", "已连通", "新加坡 asso1", "后台保活运行中：关掉这个窗口也不影响 GPU"} {
		if !hasTextPart(tt, want) {
			t.Errorf("dashboard lacks %q; texts %q", want, tt.Texts())
		}
	}
}

func TestControlsFitTheWindow(t *testing.T) {
	for _, size := range [][2]int{{1440, 900}, {1000, 660}, {1024, 640}, {1920, 1080}} {
		a := fakeApp(t)
		tt := show(t, a, size[0], size[1])
		for _, label := range []string{"已唤醒", "已加载", "打开网页对话", "续时", "释放", "日志", "切换模型 ▾", "卸载", "仪表盘", "连接", "账号", "切换到浅色"} {
			r, ok := tt.Find(label)
			if ok && r.W == 0 && r.Y >= float32(size[1]) {
				continue // below the fold: the page scrolls vertically, never sideways
			}
			if !ok || r.W <= 0 || r.X < 0 || r.X+r.W > float32(size[0])+0.5 {
				t.Errorf("%dx%d: %q at %+v (found %v)", size[0], size[1], label, r, ok)
			}
		}
	}
}

func TestSwitchAsksFirst(t *testing.T) {
	a := fakeApp(t)
	tt := show(t, a, 1440, 900)
	if err := tt.Click("切换到 Qwen3.8-Flash-Next (Huihui v2)"); err != nil {
		t.Fatal(err)
	}
	// A model's row asks right under its button; nothing loads until that is answered.
	if a.switching != "" || !hasTextPart(tt, "确认切换") {
		t.Fatalf("switch must ask before loading: switching=%q texts %q", a.switching, tt.Texts())
	}
	if !hasTextPart(tt, "会先停掉它") {
		t.Errorf("confirmation should warn that :8081 is replaced; texts %q", tt.Texts())
	}
	if err := tt.Click("确认切换"); err != nil {
		t.Fatal(err)
	}
	if a.switching != "qwen38-huihui-v2" {
		t.Errorf("confirming must start the load: switching=%q", a.switching)
	}
}

func TestReleaseAsksFirst(t *testing.T) {
	a := fakeApp(t)
	tt := show(t, a, 1440, 900)
	if err := tt.Click("释放"); err != nil {
		t.Fatal(err)
	}
	if !a.askRelease.Peek() || a.releasing {
		t.Fatalf("release must ask first: ask=%v releasing=%v", a.askRelease.Peek(), a.releasing)
	}
}

func TestTrayOnlyPollsSlowlyAndNeverProbes(t *testing.T) {
	var status, access int
	for tick := 1; tick <= 120; tick++ { // 5 minutes
		d := schedule(tick, true, true, 1)
		if d.status {
			status++
		}
		if d.access {
			access++
		}
	}
	if status != 10 || access != 0 {
		t.Errorf("tray only: %d status polls, %d probes in 5 min; want 10, 0", status, access)
	}
	if d := schedule(4, false, true, 1); !d.status || !d.access {
		t.Errorf("shown and connected must poll status and probe: %+v", d)
	}
}

func TestIdleChecksLeaveBindingsAlone(t *testing.T) {
	a := fakeApp(t)
	stateIdle(a)
	clock := a.now()
	a.now = func() time.Time { return clock }
	a.ledger = Ledger{CheckedAt: clock, Balance: a.acct.Balance}
	tt := show(t, a, 1440, 900)
	tt.Advance(2 * time.Second)
	before := tt.Stats().Bindings
	for tick := 1; tick <= 32; tick++ {
		clock = clock.Add(2500 * time.Millisecond)
		led := a.ledger
		led.CheckedAt = clock
		if a.step(tick, led) || a.clockChanged() {
			t.Fatalf("idle tick %d requested a redraw", tick)
		}
	}
	if n := tt.Stats().Bindings - before; n != 0 {
		t.Errorf("idle checks ran %d bindings", n)
	}
	led := a.ledger
	led.Balance = 123
	if !a.step(33, led) {
		t.Fatal("a corrected balance with the same timestamp did not request a redraw")
	}
	tt.Frame()
	if !hasTextPart(tt, "123.00 CU") {
		t.Fatal("corrected balance did not reach the window")
	}
}

func TestSecondHandFollowsOnlyMountedClocks(t *testing.T) {
	a := fakeApp(t)
	clock := a.now()
	a.now = func() time.Time { return clock }
	tt := show(t, a, 1440, 900)
	tt.Advance(2 * time.Second)
	clock = clock.Add(time.Second)
	if !a.clockChanged() {
		t.Fatal("uptime did not advance")
	}
	tt.Frame()
	if a.clockChanged() {
		t.Fatal("the clock already shows this second")
	}
	if err := tt.Click("连接"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(2 * time.Second)
	clock = clock.Add(time.Second)
	if a.clockChanged() {
		t.Fatal("dashboard clocks are still running on the connection page")
	}
	a.status.IdleRemaining = 301
	tt.Frame()
	clock = clock.Add(time.Second)
	if !a.clockChanged() {
		t.Fatal("urgent countdown in the top bar stopped on the connection page")
	}
}

func TestPaths(t *testing.T) {
	local := t.TempDir()
	winP := pathsForOS("windows", local, filepath.Join(local, "Programs", "Colab-yoga"))
	if !strings.HasSuffix(winP.Bridge, filepath.Join("Colab-yoga", "bridge", "colab_yoga_bridge.py")) ||
		!strings.HasSuffix(winP.Python, filepath.Join("Colab-yoga", "runtime", "python.exe")) ||
		!strings.HasSuffix(winP.PythonW, filepath.Join("Colab-yoga", "runtime", "pythonw.exe")) ||
		winP.Settings != filepath.Join(local, "Colab-yoga", "settings.json") {
		t.Errorf("windows paths %+v", winP)
	}
	macP := pathsForOS("darwin", local, filepath.Join(local, "Programs", "Colab-yoga"))
	if !strings.HasSuffix(macP.Python, filepath.Join("Colab-yoga", "runtime", "bin", "python3")) ||
		macP.PythonW != macP.Python ||
		macP.Settings != filepath.Join(local, "Colab-yoga", "settings.json") {
		t.Errorf("darwin paths %+v", macP)
	}
	if defaultLocalDir("darwin", "/Users/alice", "") != filepath.Join("/Users/alice", "Library", "Application Support") ||
		defaultLocalDir("windows", `C:\Users\alice`, "") != filepath.Join(`C:\Users\alice`, "AppData", "Local") ||
		defaultLocalDir("darwin", "/Users/alice", "/custom") != "/custom" {
		t.Error("defaultLocalDir mismatch")
	}
	p := pathsFor(local, filepath.Join(local, "Programs", "Colab-yoga"))
	if p.runnersFile() != "" {
		t.Error("no runner file exists yet")
	}
	for _, f := range p.Runners {
		if strings.Contains(f, "EasyColab") {
			t.Errorf("an old EasyColab path is still looked up: %q", f)
		}
	}
	// A package unzipped elsewhere falls back to the standard install's runner file.
	other := filepath.Join(t.TempDir(), "Colab-yoga")
	q := pathsFor(local, other)
	std := filepath.Join(local, "Programs", "Colab-yoga", "colab_kernel_runners.json")
	_ = os.MkdirAll(filepath.Dir(std), 0o755)
	_ = os.WriteFile(std, []byte("{}"), 0o644)
	if q.runnersFile() != std {
		t.Errorf("standard install runners not found: %q", q.runnersFile())
	}
	_ = os.MkdirAll(other, 0o755)
	_ = os.WriteFile(q.Runners[0], []byte("{}"), 0o644)
	if q.runnersFile() != q.Runners[0] {
		t.Errorf("the copy next to the install must win: %q", q.runnersFile())
	}
}

// A release package is unzipped anywhere: the exe then runs against its own directory,
// while its settings stay in %LOCALAPPDATA%\Colab-yoga (or ~/Library/Application Support/Colab-yoga).
func TestPortableAppDir(t *testing.T) {
	local := t.TempDir()
	std := filepath.Join(local, "Programs", "Colab-yoga")
	unzipped := filepath.Join(t.TempDir(), "Colab-yoga")
	if got := appDirForOS("windows", local, unzipped); got != std {
		t.Errorf("an exe without a bridge dir next to it uses the standard install: %q", got)
	}
	if got := appDirForOS("windows", local, ""); got != std {
		t.Errorf("unknown exe dir: %q", got)
	}
	if err := os.MkdirAll(filepath.Join(unzipped, "bridge"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(unzipped, "bridge", "colab_yoga_bridge.py"), []byte("#"), 0o644)
	if got := appDirForOS("windows", local, unzipped); got != unzipped {
		t.Errorf("an exe with a bridge dir next to it runs from there: %q", got)
	}
	p := pathsForOS("windows", local, unzipped)
	if p.Python != filepath.Join(unzipped, "runtime", "python.exe") ||
		p.Settings != filepath.Join(local, "Colab-yoga", "settings.json") {
		t.Errorf("portable paths %+v", p)
	}
	// On macOS, the binary runs inside <unzipped>/Colab-yoga.app/Contents/MacOS.
	macExeDir := filepath.Join(unzipped, "Colab-yoga.app", "Contents", "MacOS")
	if err := os.MkdirAll(macExeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := appDirForOS("darwin", local, macExeDir); got != unzipped {
		t.Errorf("a .app bundle with bridge beside it runs from parent dir: %q", got)
	}
	mp := pathsForOS("darwin", local, unzipped)
	if mp.Python != filepath.Join(unzipped, "runtime", "bin", "python3") ||
		mp.Settings != filepath.Join(local, "Colab-yoga", "settings.json") {
		t.Errorf("darwin portable paths %+v", mp)
	}
}

func TestNoStudioOrMultimodalLeft(t *testing.T) {
	a := fakeApp(t)
	for _, page := range []string{"dashboard", "connection"} {
		a.page = page
		tt := show(t, a, 1440, 900)
		for _, gone := range []string{"创作工作室", "旧版", "ComfyUI", "MiniMax", "EasyColab"} {
			if hasTextPart(tt, gone) {
				t.Errorf("%s page still mentions %q", page, gone)
			}
		}
		if !hasTextPart(tt, "Colab-yoga") {
			t.Errorf("%s page lacks the Colab-yoga brand", page)
		}
	}
}

func TestBindingShowsCodeInputAndCancels(t *testing.T) {
	a := fakeApp(t)
	a.acct.LoggedIn = false
	a.connected, a.status, a.acct.Active = false, nil, 0
	tt := show(t, a, 1440, 900)
	// With no account bound the window is the sign-in page alone: no rail, no top-bar actions.
	if !hasTextPart(tt, "用 Google 账号登录") || hasTextPart(tt, "仪表盘") || hasTextPart(tt, "释放") {
		t.Fatalf("no sign-in page; texts %q", tt.Texts())
	}
	// The bridge step (auth_url) runs in the background; with it done, the code input shows.
	a.binding = true
	tt.Frame()
	tt.Advance(time.Second) // the code panel springs open
	if _, ok := tt.Find("授权码"); !ok {
		t.Fatalf("no authorization code input; texts %q", tt.Texts())
	}
	if err := tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	if a.binding || a.authCode.Peek() != "" {
		t.Error("cancel must leave binding mode and drop the code")
	}
}

func TestLogoutAsksFirst(t *testing.T) {
	a := fakeApp(t)
	tt := show(t, a, 1440, 900)
	// The account sits at the foot of the rail; signing out is in its menu and asks there.
	if err := tt.Click("账号"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("退出账号"); err != nil {
		t.Fatalf("%v; menu %q", err, tt.Menu())
	}
	tt.Frame()
	if !a.askLogout.Peek() || !hasTextPart(tt, "确认退出") {
		t.Fatalf("logout must ask first: ask=%v texts %q", a.askLogout.Peek(), tt.Texts())
	}
}

func TestUnloadAsksFirst(t *testing.T) {
	a := fakeApp(t)
	tt := show(t, a, 1440, 900)
	if err := tt.Click("卸载"); err != nil {
		t.Fatal(err)
	}
	if !a.askUnload.Peek() {
		t.Fatal("unload must ask first")
	}
	if !hasTextPart(tt, "GPU 仍在计费") {
		t.Errorf("unload confirmation should say the GPU still bills; texts %q", tt.Texts())
	}
}

func TestAccountErrorIsNotAnEmptyLedger(t *testing.T) {
	if _, err := parseAccount(map[string]any{"ok": false, "logged_in": true, "error": "429"}); err != "429" {
		t.Errorf("ok:false must be an error, got %q", err)
	}
	acct, err := parseAccount(map[string]any{"ok": true, "logged_in": true, "paid_balance": 2794.0,
		"burn_rate_hourly": 10.05, "active_assignments": 1.0,
		"sessions": []any{map[string]any{"endpoint": "gpu-g4-s-asso1c0-x", "accelerator": "G4"}}})
	if err != "" || !acct.Known || acct.Balance != 2794 || acct.Active != 1 || acct.Accel != "G4" {
		t.Errorf("parsed %+v err %q", acct, err)
	}
}

func TestMagpieListedIsTheProvidersOwnList(t *testing.T) {
	m := MagpieProbe{ProviderID: "qwen-colab", Models: []string{"Gemma-4-31B-it-ARA-Heretic-Q8_0"}}
	if !m.lists("Gemma-4-31B-it-ARA-Heretic-Q8_0") || m.lists("Gemma-4-31B") || m.lists("") {
		t.Error("membership must be exact and per provider")
	}
}

func TestUnreadableSettingsAreNotOverwritten(t *testing.T) {
	dir := t.TempDir()
	s := &Settings{path: filepath.Join(dir, "settings.json")}
	half := []byte(`{"apiAccessKey":"k","darkM`)
	if err := os.WriteFile(s.path, half, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := s.Set(map[string]any{"consoleTheme": "light"}); err == nil {
		t.Error("writing over a half-read settings.json must fail")
	}
	if b, _ := os.ReadFile(s.path); string(b) != string(half) {
		t.Errorf("settings.json was rewritten: %s", b)
	}
}

func TestOfflineAndRegion(t *testing.T) {
	a := fakeApp(t)
	a.connected, a.status, a.acct.Active, a.acct.Burn = false, nil, 0, 0
	a.access = Access{At: time.Now(), Llama: LlamaProbe{Err: "超时"}}
	tt := show(t, a, 1440, 900)
	for _, want := range []string{"没有实例 · 不计费", "未计费", "还没有实例", "唤醒 G4"} {
		if !hasTextPart(tt, want) {
			t.Errorf("offline view lacks %q; texts %q", want, tt.Texts())
		}
	}
	if code, name := regionOf("gpu-g4-s-euw4a2-27wx9foccsg7v"); code != "euw4" || name != "荷兰" {
		t.Errorf("region %q %q", code, name)
	}
}

func TestSettingsMergeKeepsOtherKeys(t *testing.T) {
	dir := t.TempDir()
	s := &Settings{path: filepath.Join(dir, "settings.json")}
	if err := os.WriteFile(s.path, []byte(`{"apiAccessKey":"k","darkMode":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := s.Set(map[string]any{"consoleTheme": "light"}); err != nil {
		t.Fatal(err)
	}
	m := s.Load()
	if m["apiAccessKey"] != "k" || m["darkMode"] != true || m["consoleTheme"] != "light" {
		t.Errorf("merged settings %v", m)
	}
}

// TestSnapshots writes PNGs for review: SNAP_DIR=... go test -run Snapshots
func TestSnapshots(t *testing.T) {
	dir := os.Getenv("SNAP_DIR")
	if dir == "" {
		t.Skip("set SNAP_DIR to write screenshots")
	}
	shots := []struct {
		name  string
		w, h  int
		setup func(a *App)
	}{
		{"dashboard_dark_1440", 1440, 900, nil},
		{"dashboard_light_1440", 1440, 900, func(a *App) { a.themeName = "light" }},
		{"dashboard_dark_1000", 1000, 660, nil},
		{"dashboard_dark_1920", 1920, 1080, nil},
		{"connection_dark_1440", 1440, 900, func(a *App) { a.page = "connection" }},
		{"logs_dark_1440", 1440, 900, func(a *App) { a.logsOpen = true }},
		{"switch_dialog_dark", 1440, 900, func(a *App) { a.switchTarget = "qwen38-huihui-v2"; a.askSwitch.Set(true) }},
		{"loading_dark_1440", 1440, 900, func(a *App) {
			a.switching = "qwen38-huihui-v2"
			a.status.IsLoading, a.status.TaskProgress, a.status.TaskMessage = true, 0.46, "并发下载进度: 46% (49.1 / 107.1 GiB)，均速 3135 MB/s"
		}},
		{"nomodels_dark_1440", 1440, 900, func(a *App) {
			a.catalog = nil
			a.status.LLM.Online = false
		}},
		{"custom_model_dark_1440", 1440, 900, func(a *App) {
			a.catalog = append(a.catalog, Model{ID: "my-70b", Name: "My-70B-Instruct-Q5_K_M", Alias: "My-70B-Instruct-Q5_K_M", SizeGB: 41.5})
			a.status.LLM.Alias, a.status.LLM.ModelID = "My-70B-Instruct-Q5_K_M", ""
		}},
		{"offline_light_1440", 1440, 900, func(a *App) {
			a.themeName = "light"
			a.connected, a.status, a.acct.Active, a.acct.Burn = false, nil, 0, 0
			a.access = Access{At: time.Now(), Llama: LlamaProbe{Err: "超时"}, MCPUp: true}
			a.keeper = Keeper{}
		}},
		// The session's states at the size the window is often left at.
		{"state1_idle_dark_1024", 1024, 640, stateIdle},
		{"state1_idle_light_1024", 1024, 640, func(a *App) { stateIdle(a); a.themeName = "light" }},
		{"state2_waking_dark_1024", 1024, 640, stateWaking},
		{"state2_waking_light_1024", 1024, 640, func(a *App) { stateWaking(a); a.themeName = "light" }},
		{"state2_wake_failed_dark_1024", 1024, 640, stateWakeFailed},
		{"state2_grabbing_dark_1024", 1024, 640, stateGrabbing},
		{"state2_grabbing_light_1440", 1440, 900, func(a *App) { stateGrabbing(a); a.themeName = "light" }},
		{"state3_lost_dark_1024", 1024, 640, stateLost},
		{"state4_nomodel_dark_1024", 1024, 640, stateNoModel},
		{"state4_picker_dark_1024", 1024, 640, func(a *App) {
			stateNoModel(a)
			a.lastModel, a.pickID = "gemma4-31b", "gemma4-31b"
			a.pickOpen.Set(true)
		}},
		{"state4_picker_light_1024", 1024, 640, func(a *App) {
			stateNoModel(a)
			a.themeName, a.lastModel, a.pickID = "light", "gemma4-31b", "qwen38-huihui-v2"
			a.pickOpen.Set(true)
		}},
		{"state5_loading_dark_1024", 1024, 640, stateLoading},
		{"state6_online_dark_1024", 1024, 640, nil},
		{"state6_online_light_1024", 1024, 640, func(a *App) { a.themeName = "light" }},
		{"state7_keep_warning_dark_1024", 1024, 640, stateKeepWarning},
		{"state1_idle_dark_1440", 1440, 900, stateIdle},
		{"state2_waking_dark_1440", 1440, 900, stateWaking},
		{"update_dark_1024", 1024, 640, func(a *App) { a.updateTag = "v0.6.0" }},
		{"update_light_1024", 1024, 640, func(a *App) { a.updateTag = "v0.6.0"; a.themeName = "light" }},
		{"signin_dark_1024", 1024, 640, func(a *App) { stateIdle(a); a.acct.LoggedIn = false }},
		{"signin_light_1024", 1024, 640, func(a *App) { stateIdle(a); a.acct.LoggedIn = false; a.themeName = "light" }},
		{"signin_code_dark_1024", 1024, 640, func(a *App) { stateIdle(a); a.acct.LoggedIn = false; a.binding = true }},
		{"connection_dark_1024", 1024, 640, func(a *App) { a.page = "connection" }},
		{"confirm_unload_dark_1024", 1024, 900, func(a *App) { a.askUnload.Set(true) }},
		{"confirm_logout_dark_1024", 1024, 640, func(a *App) { a.askLogout.Set(true) }},
		{"mcp_failed_dark_1024", 1024, 640, func(a *App) {
			stateIdle(a)
			a.mcpStartErr = "端口 3426 被其他程序占用"
		}},
		{"mcp_starting_dark_1024", 1024, 640, func(a *App) {
			stateIdle(a)
			a.mcpStarting = true
		}},
		{"groups_folded_dark_1440", 1440, 900, func(a *App) {
			writeRunners(t, a.paths.ConfigDir, family())
			a.reloadCatalog()
			a.catalog = append(a.catalog,
				Model{ID: "glm-a", Name: "GLM-5.3-Flash (320B-A18B)", Alias: "GLM-5.3-Flash-A", SizeGB: 138, Tags: []string{"320B-A18B MoE", "GSQ-RCO-Q4"}, Base: "zai-org/GLM-5.3-Flash"},
				Model{ID: "glm-b", Name: "GLM-5.3-Flash Huihui UD-IQ3_XXS", Alias: "GLM-5.3-Flash-B", SizeGB: 122, Tags: []string{"320B-A18B MoE", "视觉"}, Base: "zai-org/GLM-5.3-Flash"},
			)
			a.folded = map[string]bool{"zai-org/glm-5.3-flash": true}
		}},
		{"groups_folded_active_dark_1440", 1440, 900, func(a *App) {
			writeRunners(t, a.paths.ConfigDir, family())
			a.reloadCatalog()
			a.catalog = append(a.catalog,
				Model{ID: "glm-a", Name: "GLM-5.3-Flash (320B-A18B)", Alias: "GLM-5.3-Flash-A", SizeGB: 138, Tags: []string{"320B-A18B MoE", "GSQ-RCO-Q4"}, Base: "zai-org/GLM-5.3-Flash"},
				Model{ID: "glm-b", Name: "GLM-5.3-Flash Huihui UD-IQ3_XXS", Alias: "GLM-5.3-Flash-B", SizeGB: 122, Tags: []string{"320B-A18B MoE", "视觉"}, Base: "zai-org/GLM-5.3-Flash"},
			)
			a.status.LLM.Alias, a.status.LLM.ModelID = "Qwen4-35B-A3B-Unbound-v1.4-Q8_0", "qwen4-unbound"
			a.folded = map[string]bool{"qwen/qwen4-35b-a3b": true, "zai-org/glm-5.3-flash": true}
		}},
		{"groups_folded_active_light_1440", 1440, 900, func(a *App) {
			a.themeName = "light"
			writeRunners(t, a.paths.ConfigDir, family())
			a.reloadCatalog()
			a.catalog = append(a.catalog,
				Model{ID: "glm-a", Name: "GLM-5.3-Flash (320B-A18B)", Alias: "GLM-5.3-Flash-A", SizeGB: 138, Tags: []string{"320B-A18B MoE", "GSQ-RCO-Q4"}, Base: "zai-org/GLM-5.3-Flash"},
				Model{ID: "glm-b", Name: "GLM-5.3-Flash Huihui UD-IQ3_XXS", Alias: "GLM-5.3-Flash-B", SizeGB: 122, Tags: []string{"320B-A18B MoE", "视觉"}, Base: "zai-org/GLM-5.3-Flash"},
			)
			a.status.LLM.Alias, a.status.LLM.ModelID = "Qwen4-35B-A3B-Unbound-v1.4-Q8_0", "qwen4-unbound"
			a.folded = map[string]bool{"qwen/qwen4-35b-a3b": true}
		}},
		{"groups_hidden_tray_dark_1440", 1440, 900, func(a *App) {
			writeRunners(t, a.paths.ConfigDir, family())
			a.reloadCatalog()
			a.catalog = append(a.catalog,
				Model{ID: "glm-a", Name: "GLM-5.3-Flash (320B-A18B)", Alias: "GLM-5.3-Flash-A", SizeGB: 138, Tags: []string{"320B-A18B MoE", "GSQ-RCO-Q4"}, Base: "zai-org/GLM-5.3-Flash"},
				Model{ID: "glm-b", Name: "GLM-5.3-Flash Huihui UD-IQ3_XXS", Alias: "GLM-5.3-Flash-B", SizeGB: 122, Tags: []string{"320B-A18B MoE", "视觉"}, Base: "zai-org/GLM-5.3-Flash"},
			)
			a.hidden = map[string]bool{"qwen/qwen4-35b-a3b": true, "zai-org/glm-5.3-flash": true}
			a.hiddenOpen = true
		}},
		{"groups_hidden_tray_light_1440", 1440, 900, func(a *App) {
			a.themeName = "light"
			writeRunners(t, a.paths.ConfigDir, family())
			a.reloadCatalog()
			a.catalog = append(a.catalog,
				Model{ID: "glm-a", Name: "GLM-5.3-Flash (320B-A18B)", Alias: "GLM-5.3-Flash-A", SizeGB: 138, Tags: []string{"320B-A18B MoE", "GSQ-RCO-Q4"}, Base: "zai-org/GLM-5.3-Flash"},
				Model{ID: "glm-b", Name: "GLM-5.3-Flash Huihui UD-IQ3_XXS", Alias: "GLM-5.3-Flash-B", SizeGB: 122, Tags: []string{"320B-A18B MoE", "视觉"}, Base: "zai-org/GLM-5.3-Flash"},
			)
			a.hidden = map[string]bool{"qwen/qwen4-35b-a3b": true, "zai-org/glm-5.3-flash": true}
			a.hiddenOpen = true
		}},
		{"manage_hidden_dark_1440", 1440, 900, func(a *App) {
			writeRunners(t, a.paths.ConfigDir, family())
			a.reloadCatalog()
			a.hidden = map[string]bool{"qwen/qwen4-35b-a3b": true}
			a.add.open.Set(true)
		}},
	}
	for _, s := range shots {
		a := fakeApp(t)
		if s.setup != nil {
			s.setup(a)
		}
		tt := show(t, a, s.w, s.h)
		tt.Frame()
		tt.Advance(2 * time.Second) // let the cards finish arriving
		if s.name == "mcp_failed_dark_1024" || s.name == "mcp_starting_dark_1024" {
			tt.Scroll(ui.Point{X: float32(s.w - 100), Y: float32(s.h - 100)}, 0, 700)
			tt.Advance(600 * time.Millisecond)
		}
		f, err := os.Create(filepath.Join(dir, s.name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
		f.Close()
	}
}

// TestIdleWindowIsStill guards the console's cost at rest: once the page has arrived and
// the charts have slid in their last sample, a connected but idle window asks for no
// frames. Only a job in flight (here a wake) keeps the status light pulsing. The clock is
// held still: the idle countdown and the uptime move once a second by design (secondHand),
// and that tick must settle too.
func TestIdleWindowIsStill(t *testing.T) {
	for _, page := range []string{"dashboard", "connection"} {
		a := fakeApp(t)
		clock := time.Now()
		a.now = func() time.Time { return clock }
		a.applyStatus(a.status)
		a.page = page
		tt := show(t, a, 1440, 900)
		if !tt.moving() {
			t.Errorf("%s: the cards should be arriving on the first frames", page)
		}
		tt.Advance(3 * time.Second)
		if tt.moving() {
			t.Errorf("%s: an idle window keeps drawing frames", page)
		}
		clock = clock.Add(time.Second) // the second hand: one redraw, one short roll, then still
		tt.Frame()
		tt.Advance(2 * time.Second)
		if tt.moving() {
			t.Errorf("%s: the per-second tick keeps drawing frames", page)
		}
	}
	a := fakeApp(t)
	clock := time.Now()
	a.now = func() time.Time { return clock }
	a.applyStatus(a.status)
	tt := show(t, a, 1440, 900)
	tt.Advance(3 * time.Second)
	a.waking = true
	tt.Frame()
	tt.Advance(time.Second)
	if !tt.moving() {
		t.Error("the status light should pulse while waking")
	}
	a.waking = false
	tt.Frame()
	tt.Advance(time.Second)
	if tt.moving() {
		t.Error("the pulse must stop once the job is done")
	}
}

// TestEveryStateComesToRest: whatever a session goes through, on either page, the window is
// still a few seconds later unless a job runs, and going from any state to the next leaves
// nothing moving behind.
func TestEveryStateComesToRest(t *testing.T) {
	states := []struct {
		name  string
		setup func(a *App)
		job   bool
	}{
		{"online", func(*App) {}, false}, {"loading", stateLoading, true}, {"no model", stateNoModel, false},
		{"idle", stateIdle, false}, {"grabbing", stateGrabbing, true}, {"waking", stateWaking, true}, {"wake failed", stateWakeFailed, false},
		{"lost", stateLost, true}, {"online again", func(*App) {}, false},
		{"waking anew", stateWaking, true}, {"idle again", stateIdle, false},
		{"local MCP failed", func(a *App) { stateIdle(a); a.mcpStartErr = "端口 3426 被其他程序占用" }, false},
		{"library open", func(a *App) { stateNoModel(a); a.pickID = "gemma4-31b"; a.pickOpen.Set(true) }, false},
		{"release asked", func(a *App) { a.askRelease.Set(true) }, false},
	}
	for _, page := range []string{"dashboard", "connection"} {
		for _, width := range []int{1024, 1440} {
			a := fakeApp(t)
			tt := show(t, a, width, 800)
			for _, st := range states {
				fresh := fakeApp(t)
				a.status, a.connected, a.acct, a.access, a.keeper, a.hist = fresh.status, true, fresh.acct, fresh.access, fresh.keeper, fresh.hist
				a.grab, a.serverURL, a.switching, a.waking, a.wakeErr, a.mcpStartErr, a.page = nil, fresh.serverURL, "", false, "", "", page
				st.setup(a)
				tt.Frame()
				tt.Advance(4 * time.Second)
				if tt.moving() != st.job {
					t.Errorf("%s @%d, %s: moving=%v, want %v", page, width, st.name, tt.moving(), st.job)
				}
			}
		}
	}
}

// TestMotionKeepsControlsUsable: mid-flight (a page switch, the theme crossfading, the
// log drawer opening) the controls are still found and clickable, and every animation
// comes to rest.
func TestMotionKeepsControlsUsable(t *testing.T) {
	a := fakeApp(t)
	tt := show(t, a, 1440, 900)
	tt.Advance(2 * time.Second)
	if err := tt.Click("连接"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(80 * time.Millisecond)
	if a.page != "connection" || !hasTextPart(tt, "云端实例") {
		t.Fatalf("page did not switch: %q", a.page)
	}
	if err := tt.Click("切换到浅色"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("日志"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(300 * time.Millisecond)
	if !a.logsOpen || a.themeName != "light" {
		t.Fatalf("logs %v theme %q", a.logsOpen, a.themeName)
	}
	if err := tt.Click("收起"); err != nil {
		t.Fatalf("drawer controls must work while it opens: %v", err)
	}
	tt.Advance(3 * time.Second)
	if a.logsOpen || tt.moving() {
		t.Errorf("logs %v, frames still pending %v", a.logsOpen, tt.moving())
	}
}

// TestLessMotionIsStill: with the desktop asking for less motion a job shows without a pulse
// or a sweep, cards are at their place at once, and a switch of theme still fades.
func TestLessMotionIsStill(t *testing.T) {
	a := fakeApp(t)
	stateWaking(a)
	tt := show(t, a, 1440, 900)
	tt.SetReduceMotion(true)
	tt.Advance(time.Second)
	if tt.moving() {
		t.Error("a wake must not pulse or sweep under less motion")
	}
	if err := tt.Click("连接"); err != nil {
		t.Fatal(err)
	}
	at, ok := tt.Find("云端实例")
	tt.Advance(2 * time.Second)
	if rest, _ := tt.Find("云端实例"); !ok || at != rest {
		t.Errorf("the cards must not rise: %+v, then %+v", at, rest)
	}
	if err := tt.Click("切换到浅色"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(fadeTheme.Duration / 3)
	if c, d, l := tt.Image().RGBAAt(700, 895), darkPalette.Bg, lightPalette.Bg; c.R == d.R || c.R == l.R {
		t.Errorf("the theme must fade, not jump: #%02X%02X%02X", c.R, c.G, c.B)
	}
}

func TestSparkMotion(t *testing.T) {
	for _, tc := range []struct {
		name            string
		width, height   int
		reduce, visible bool
	}{
		{"shown", 1440, 1040, false, true},
		{"below fold", 1024, 640, false, false},
		{"reduced", 1440, 1040, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := fakeApp(t)
			tt := show(t, a, tc.width, tc.height)
			tt.SetReduceMotion(tc.reduce)
			tt.Advance(2 * time.Second)
			if label, ok := tt.Find("GPU 显存"); !ok || (label.Y < float32(tc.height)) != tc.visible {
				t.Fatalf("unexpected chart position: %+v (found %t)", label, ok)
			}
			a.hist[0][len(a.hist[0])-1] = 0.1
			a.histAt = a.now().Add(2 * time.Second)
			tt.Frame()
			if got := tt.FrameRequested(); got != (tc.visible && !tc.reduce) {
				t.Errorf("requested another frame: %t", got)
			}
			if tc.reduce {
				first := tt.Image()
				tt.Advance(time.Second)
				if !bytes.Equal(first.Pix, tt.Image().Pix) {
					t.Error("the new sample should be at its final position immediately")
				}
			}
		})
	}
}

// Behind another window the charts take each new sample in one frame, at rest, and show the
// same as the window comes back; in front they slide as ever.
func TestSparkRestsBehindOtherWindows(t *testing.T) {
	var a *App
	var tt *window
	var clock time.Time // the Tester's
	advance := func(d time.Duration) {
		tt.Advance(d)
		clock = clock.Add(d)
	}
	open := func(t *testing.T) {
		a = fakeApp(t)
		tt, clock = show(t, a, 1440, 1040), a.now()
		advance(2 * time.Second)
	}
	sample := func(v float64) {
		advance(statusInterval)
		for i := range a.hist {
			a.hist[i] = append(a.hist[i][1:], v)
		}
		a.histAt = clock
		tt.Frame()
	}
	// still reports whether the window rests on what it shows now.
	still := func() bool {
		first := tt.Image()
		if tt.FrameRequested() {
			return false
		}
		advance(200 * time.Millisecond)
		return !tt.FrameRequested() && bytes.Equal(first.Pix, tt.Image().Pix)
	}

	t.Run("new samples", func(t *testing.T) {
		open(t)
		tt.SetWindowActive(false)
		old := tt.Image()
		sample(0.1)
		if bytes.Equal(old.Pix, tt.Image().Pix) {
			t.Error("the chart must still show a new sample")
		}
		if !still() {
			t.Error("the new sample must be in its place at once")
		}
		frames := tt.Stats().Frames
		sample(0.9)
		advance(sparkSlide)
		if n := tt.Stats().Frames - frames; n > 2 { // the sample's, and the time that passed
			t.Errorf("%d frames for one sample", n)
		}
		behind := tt.Image()
		tt.SetWindowActive(true)
		if !still() || !bytes.Equal(behind.Pix, tt.Image().Pix) {
			t.Error("coming back must neither move nor replay the charts")
		}
		sample(0.5)
		if !tt.FrameRequested() {
			t.Error("a sample that comes in front must slide")
		}
	})
	t.Run("left mid-slide", func(t *testing.T) {
		open(t)
		sample(0.1)
		advance(sparkSlide / 3)
		if !tt.FrameRequested() {
			t.Fatal("not sliding")
		}
		tt.SetWindowActive(false)
		advance(20 * time.Millisecond)
		if !still() {
			t.Error("the slide must end on its last frame")
		}
		tt.SetWindowActive(true)
		if !still() {
			t.Error("the slide must not go on as the window comes back")
		}
	})
	t.Run("minimized", func(t *testing.T) {
		open(t)
		tt.SetWindowActive(false)
		tt.SetWindowHidden(true)
		old := tt.Image()
		sample(0.1)
		tt.SetWindowHidden(false)
		tt.SetWindowActive(true)
		tt.Frame()
		if bytes.Equal(old.Pix, tt.Image().Pix) || !still() {
			t.Error("restored, the window must show the latest sample at rest")
		}
	})
	t.Run("opened behind", func(t *testing.T) {
		a := fakeApp(t)
		a.histAt = a.now().Add(2 * time.Second)
		a.page = "connection"
		tt := show(t, a, 1440, 1040)
		tt.SetWindowActive(false)
		tt.Advance(2 * time.Second)
		a.page = "dashboard"
		tt.Frame()
		if a.histSettled != a.histAt {
			t.Error("a page made behind must not slide")
		}
	})
}

func TestColorsBlendBetweenTheThemes(t *testing.T) {
	if between(pal.Bg, 0) != darkPalette.Bg || between(pal.Bg, 1) != lightPalette.Bg {
		t.Error("the blend must land exactly on each theme")
	}
	if mid := between(pal.Bg, 0.5); mid == darkPalette.Bg || mid == lightPalette.Bg {
		t.Error("halfway should be between the two")
	}
	if half := between(pal.Danger.Alpha(0.5), 0); half != darkPalette.Danger.Alpha(0.5) {
		t.Errorf("a tint keeps its strength: %+v", half)
	}
}

// TestMotionSnapshots writes frames caught mid-animation, to review the motion by eye:
// SNAP_DIR=... go test -run MotionSnapshots
func TestMotionSnapshots(t *testing.T) {
	dir := os.Getenv("SNAP_DIR")
	if dir == "" {
		t.Skip("set SNAP_DIR to write screenshots")
	}
	save := func(tt *window, name string) {
		f, _ := os.Create(filepath.Join(dir, name+".png"))
		_ = png.Encode(f, tt.Image())
		f.Close()
	}
	a := fakeApp(t)
	tt := show(t, a, 1440, 900)
	tt.Advance(160 * time.Millisecond)
	save(tt, "mid_arrive_160ms")
	tt.Advance(3 * time.Second)
	_ = tt.Click("连接")
	tt.Advance(90 * time.Millisecond)
	save(tt, "mid_pageswitch_90ms")
	tt.Advance(220 * time.Millisecond)
	save(tt, "mid_pageswitch_310ms")
	tt.Advance(2 * time.Second)
	_ = tt.Click("切换到浅色")
	tt.Advance(170 * time.Millisecond)
	save(tt, "mid_theme_170ms")
	tt.Advance(2 * time.Second)
	_ = tt.Click("日志")
	tt.Advance(150 * time.Millisecond)
	save(tt, "mid_drawer_150ms")
	tt.Advance(2 * time.Second)
	save(tt, "mid_drawer_done")

	b := fakeApp(t)
	b.switching = "qwen38-huihui-v2"
	b.status.IsDownloading, b.status.TaskProgress, b.status.TaskMessage = true, 0, "正在准备下载…"
	tt2 := show(t, b, 1440, 900)
	tt2.Advance(1200 * time.Millisecond)
	save(tt2, "mid_loading_sweep")

	c := fakeApp(t)
	writeRunners(t, c.paths.ConfigDir, family())
	c.reloadCatalog()
	tt3 := show(t, c, 1440, 900)
	tt3.Advance(2 * time.Second)
	if r, ok := tt3.Find("收起 Qwen4-35B-A3B"); ok {
		tt3.MoveTo(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2})
		tt3.Advance(250 * time.Millisecond)
		save(tt3, "group_header_hover")
	}
	_ = tt3.Click("收起 Qwen4-35B-A3B")
	tt3.Advance(40 * time.Millisecond)
	save(tt3, "mid_group_fold_40ms")
	tt3.Advance(2 * time.Second)
	save(tt3, "group_folded_hover")
}

func hasTextPart(tt *window, part string) bool {
	for _, s := range tt.Texts() {
		if strings.Contains(s, part) {
			return true
		}
	}
	return false
}

// wayInNamed is the access card row with this title.
func wayInNamed(t *testing.T, a *App, title string) wayIn {
	t.Helper()
	for _, w := range a.waysIn() {
		if w.title == title {
			return w
		}
	}
	t.Fatalf("no way in %q", title)
	return wayIn{}
}

func TestMagpieNotInstalledIsQuietAndAMissingProviderWarns(t *testing.T) {
	a := fakeApp(t)
	a.access.At = time.Now()
	a.access.Magpie = MagpieProbe{}
	if w := wayInNamed(t, a, "Magpie"); w.state != "idle" || !strings.Contains(w.note, "未安装 Magpie") {
		t.Errorf("no Magpie at all is optional, not a warning: %q %q", w.state, w.note)
	}
	a.access.Magpie = MagpieProbe{Installed: true}
	if w := wayInNamed(t, a, "Magpie"); w.state != "warn" || !strings.Contains(w.note, "没有指向这个 Tailscale") {
		t.Errorf("Magpie without the provider still warns: %q %q", w.state, w.note)
	}
}

func TestOptionalMCPStaysQuietUntilATunnelOrAManualStartAsksForIt(t *testing.T) {
	a := fakeApp(t)
	no, yes := false, true
	a.access.At = time.Now()
	a.access.MCPUp, a.access.MCPErr = false, "dial tcp 127.0.0.1:3426: connectex: refused"
	a.status.LLM.MCP = &MCPBridge{Configured: &no}
	if text, col := a.mcpSummary(darkPalette); text != "未启用（可选）" || col != darkPalette.Text3 {
		t.Errorf("no tunnel: summary %q in %v", text, col)
	}
	w := wayInNamed(t, a, "MCP 桥")
	if w.state != "idle" || strings.Contains(w.note, "connectex") || !strings.Contains(w.note, "local_tailscale_ip") || w.manual == nil {
		t.Errorf("no tunnel: card %q %q manual=%v", w.state, w.note, w.manual != nil)
	}
	a.mcpStartErr = "端口 3426 被其他程序占用"
	if w := wayInNamed(t, a, "MCP 桥"); w.state != "down" || !strings.Contains(w.note, "手动启动没成功") {
		t.Errorf("a failed manual start is shown: %q %q", w.state, w.note)
	}
	a.mcpStartErr = ""
	a.status.LLM.MCP = &MCPBridge{Configured: &yes}
	if text, col := a.mcpSummary(darkPalette); col != darkPalette.Danger || wayInNamed(t, a, "MCP 桥").state != "down" {
		t.Errorf("a configured tunnel with the local MCP down is a fault: %q", text)
	}
	a.access.MCPUp = true
	a.status.LLM.MCP = &MCPBridge{Configured: &no}
	if text, col := a.mcpSummary(darkPalette); text != mcpLocalOnly || col == darkPalette.Danger {
		t.Errorf("local MCP up without a tunnel: summary %q", text)
	}
	if w := wayInNamed(t, a, "MCP 桥"); w.state != "idle" || !strings.Contains(w.note, "未配 local_tailscale_ip") {
		t.Errorf("local MCP up without a tunnel: card %q %q", w.state, w.note)
	}
	if !(&MCPBridge{Listening: true}).forwards() || (&MCPBridge{}).forwards() {
		t.Error("a server without the configured field: forwarding is read from the other fields")
	}
}

func TestDefaultMcpRootFollowsTheLocalMCPConfigThenDocuments(t *testing.T) {
	home := t.TempDir()
	if got := defaultMcpRoot(home); got != filepath.Join(home, "Documents") {
		t.Errorf("without a local MCP config: %q", got)
	}
	cfg := filepath.Join(home, ".config", "colab-cli", "local-mcp.json")
	if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte(`{"cwd": "D:\\Writing"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := defaultMcpRoot(home); got != `D:\Writing` {
		t.Errorf("the local MCP's cwd comes first: %q", got)
	}
}

func TestInstallAnchorRecordsTheAppDir(t *testing.T) {
	dir := t.TempDir()
	cfg, app := filepath.Join(dir, "cfg"), filepath.Join(dir, "unzipped")
	writeInstallAnchor(Paths{ConfigDir: cfg, AppDir: app})
	b, err := os.ReadFile(filepath.Join(cfg, "install.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		AppDir string `json:"appDir"`
	}
	if err := json.Unmarshal(b, &got); err != nil || got.AppDir != app || !strings.HasSuffix(string(b), "}\n") {
		t.Errorf("install.json: %q (%v)", b, err)
	}
}
