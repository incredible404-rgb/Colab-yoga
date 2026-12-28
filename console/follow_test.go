package main

import (
	"bytes"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// TestAWindowFollowsTheState: a window that was open through every change says what one
// opened now says. The state is plain fields, so nothing else tells of a binding that reads
// them without follow and stays at what they were.
func TestAWindowFollowsTheState(t *testing.T) {
	states := []struct {
		name  string
		setup func(a *App)
	}{
		{"online", func(*App) {}},
		{"another account, GPU and region", func(a *App) {
			a.gpu, a.acct.Email, a.acct.Accel, a.acct.Endpoint = "H100", "other@example.com", "H100", "gpu-h100-s-euw4a2-27wx9foccsg7v"
		}},
		{"another model", func(a *App) {
			a.status.LLM.Alias, a.status.LLM.ModelID, a.status.LLM.SlotsBusy, a.status.LLM.NCtx = "Qwen", "qwen38-huihui-v2", 1, 65536
		}},
		{"new numbers", func(a *App) {
			a.status.VRAMUsed, a.status.RAMUsed, a.status.DiskUsed, a.status.VRAMTotal = 11.1, 22.2, 33.3, 48
			a.status.Uptime, a.status.IdleRemaining, a.acct.Balance, a.acct.Burn = 99, 200, 12.5, 3.25
			a.keeper = Keeper{}
		}},
		{"loading", stateLoading},
		{"no model", stateNoModel},
		{"idle", stateIdle},
		{"another GPU to wake", func(a *App) { stateIdle(a); a.gpu = "T4" }},
		{"waking", stateWaking},
		{"redeploying", func(a *App) { stateWaking(a); a.redeploying, a.wakeStage, a.wakeLine = true, 1, "连接内核" }},
		{"grabbing", stateGrabbing},
		{"grab stopping", func(a *App) { stateGrabbing(a); a.grab.stopping = true }},
		{"wake failed", stateWakeFailed},
		{"lost", stateLost},
		{"finding the address", func(a *App) { stateLost(a); a.discovering, a.serverURL = true, "https://x.invalid" }},
		{"address dead", func(a *App) { stateLost(a); a.serverURL, a.failures = "https://x.invalid", 7 }},
		{"releasing", func(a *App) { a.releasing = true }},
		{"account unknown", func(a *App) { stateIdle(a); a.acct = Account{} }},
		{"signed out, connected", func(a *App) { a.acct.LoggedIn = false }},
		{"signing in", func(a *App) { stateIdle(a); a.acct.LoggedIn, a.authBusy = false, true }},
		{"code awaited", func(a *App) { a.binding = true }},
		{"local MCP starting", func(a *App) { stateIdle(a); a.mcpStarting = true }},
		{"local MCP failed", func(a *App) { stateIdle(a); a.mcpStartErr = "端口 3426 被其他程序占用" }},
		{"no address, no Magpie", func(a *App) { a.tsURL.Set(""); a.access.Magpie = MagpieProbe{} }},
		{"no library", func(a *App) { stateNoModel(a); a.catalog = nil }},
		{"library open", func(a *App) {
			stateNoModel(a)
			a.lastModel, a.pickID = "gemma4-31b", "gemma4-31b"
			a.pickOpen.Set(true)
		}},
		{"never released, an update, logs", func(a *App) {
			a.status.IdleTimeoutMin, a.updateTag, a.logsOpen, a.logs = 0, "v9.9.9", true, []string{"one", "two", "one"}
		}},
		{"held, past the line", func(a *App) {
			a.keep.Machines[a.machine()] = keepChoice{Mode: keepHold, Cap: 150}
			a.reminder = reminder{ID: 1, Endpoint: a.machine(), Kind: "cap", Title: "已超过提醒线", Body: "已花 163 CU"}
			a.serverHere, a.status.ServerVersion = "1.3.0", "1.2.0"
		}},
		{"kept until", func(a *App) {
			a.keep.Machines[a.machine()] = keepChoice{Mode: keepUntil, Until: a.now().Add(3 * time.Hour), SetAt: a.now()}
		}},
		{"the next one held", func(a *App) { stateGrabbing(a); a.acct.Endpoint = ""; a.keep.Next = keepChoice{Mode: keepHold} }},
		{"a newer balance from the ledger", func(a *App) {
			a.ledger = Ledger{Balance: 2700, CheckedAt: a.now(), Active: 1, OfficialRate: 10.05, PollEvery: 15 * time.Second}
		}},
	}
	for _, page := range []string{"dashboard", "connection"} {
		live := fakeApp(t)
		live.page = page
		open := show(t, live, 1440, 900)
		// There and back, so that each state is come to from both of its neighbors.
		for k := range 2 * len(states) {
			st := states[min(k, 2*len(states)-1-k)]
			fresh := fakeApp(t)
			fresh.page, fresh.now = page, live.now
			st.setup(fresh)
			takeState(live, fresh)
			open.Frame()
			open.Advance(3 * time.Second)
			anew := show(t, fresh, 1440, 900)
			anew.Advance(3 * time.Second)
			if got, want := open.Texts(), anew.Texts(); !slices.Equal(got, want) {
				t.Errorf("%s, %s: the window that was open says\n%q\none opened now\n%q", page, st.name, got, want)
			}
		}
	}
}

// takeState gives to what the view shows of from, keeping the signals that a window of to
// already follows.
func takeState(to, from *App) {
	to.catalog, to.gpu, to.idleMin, to.lastModel, to.pickID = from.catalog, from.gpu, from.idleMin, from.lastModel, from.pickID
	to.serverURL, to.connected, to.failures, to.status, to.statusAt = from.serverURL, from.connected, from.failures, from.status, from.statusAt
	to.acct, to.acctAt, to.ledger, to.access, to.keeper = from.acct, from.acctAt, from.ledger, from.access, from.keeper
	to.logs, to.serverLog, to.logsOpen, to.logsAlert = from.logs, from.serverLog, from.logsOpen, from.logsAlert
	to.waking, to.grab, to.wakeAt, to.redeploying = from.waking, from.grab, from.wakeAt, from.redeploying
	to.wakeStage, to.wakeLine, to.wakeErr = from.wakeStage, from.wakeLine, from.wakeErr
	to.mcpStarting, to.mcpStartErr, to.switching, to.switchAt = from.mcpStarting, from.mcpStartErr, from.switching, from.switchAt
	to.discovering, to.releasing, to.binding, to.authBusy = from.discovering, from.releasing, from.binding, from.authBusy
	to.updateTag = from.updateTag
	to.keep, to.reminder, to.serverHere = from.keep, from.reminder, from.serverHere
	to.tsURL.Set(from.tsURL.Peek())
	to.mcpRoot.Set(from.mcpRoot.Peek())
	to.pickOpen.Set(from.pickOpen.Peek())
}

// Another theme spreads from its button: what is near shows it first, what is far keeps its own
// colors until it gets there.
func TestAThemeSpreadsFromItsButton(t *testing.T) {
	a := fakeApp(t)
	tt := show(t, a, 1000, 640)
	tt.Advance(2 * time.Second)
	dark, light := darkPalette.Bg.R, lightPalette.Bg.R
	b, _ := tt.Find("切换到浅色")
	at := func(x, y float32) uint8 { return tt.Image().RGBAAt(int(x), int(y)).R }
	near := func() uint8 { return at(300, b.Y-40) } // in the page beside the rail
	far := func() uint8 { return at(996, 70) }
	if err := tt.Click("切换到浅色"); err != nil {
		t.Fatal(err)
	}
	if near() == light || far() != dark {
		t.Errorf("it starts from the button, not at once: %d, %d", near(), far())
	}
	halfway := false
	for range 24 {
		tt.Advance(40 * time.Millisecond)
		if near() == light && far() == dark {
			halfway = true
		}
	}
	if !halfway || near() != light || far() != light {
		t.Errorf("halfway %v, at the end %d and %d", halfway, near(), far())
	}
	tt.Advance(time.Second)
	if err := tt.Click("切换到深色"); err != nil { // the button works as before
		t.Fatal(err)
	}
	tt.Advance(200 * time.Millisecond)
	tt.Close() // while it spreads
}

// After the circle has gone, retiring its layer must not replay the theme
// change. A hover without a click must leave the same colors, too.
func TestNoSecondChangeOfColor(t *testing.T) {
	a := fakeApp(t)
	tt := show(t, a, 1100, 720)
	tt.Advance(2 * time.Second)
	for _, action := range []string{"hover", "切换到浅色", "切换到深色"} {
		if action == "hover" {
			if err := tt.Hover("切换到浅色"); err != nil {
				t.Fatal(err)
			}
		} else if err := tt.Click(action); err != nil {
			t.Fatal(err)
		}
		tt.MoveTo(ui.Point{X: 500, Y: 70})
		tt.Advance(time.Second)
		want := a.dressed.palette(a.themeName).Panel.R
		if got := tt.Image().RGBAAt(4, 100).R; got != want {
			t.Errorf("%s: rail color %d, want %d", action, got, want)
		}
		start := tt.Stats().Frames
		tt.Advance(2 * time.Second)
		if n := tt.Stats().Frames - start; n > 1 { // Advance itself finishes with one frame.
			t.Errorf("%s: %d more frames after the window had settled", action, n)
		}
	}
}

// A wave must neither cover a new page nor cut its arrival short later.
func TestPageKeepsMovingAfterAChangeOfLook(t *testing.T) {
	for _, delay := range []time.Duration{120 * time.Millisecond, 2110 * time.Millisecond} {
		a := fakeApp(t)
		tt := show(t, a, 1100, 720)
		tt.Advance(2 * time.Second)
		if err := tt.Click("切换到浅色"); err != nil {
			t.Fatal(err)
		}
		tt.Advance(delay)
		if err := tt.Click("连接"); err != nil {
			t.Fatal(err)
		}
		tt.Advance(150 * time.Millisecond)
		if len(a.panes.leaving) != 0 {
			t.Error("the old page still covers the entrance")
		}
		mid, ok := tt.Find("云端实例")
		tt.Advance(time.Second)
		if end, found := tt.Find("云端实例"); !ok || !found || mid.Y <= end.Y {
			t.Errorf("page stopped early: %v to %v", mid, end)
		}
	}
}

// The outgoing page is one fading picture. Passing over a color control
// before navigating must not build or animate additional copies of the page.
func TestPageSwitchPaintsOneExit(t *testing.T) {
	a := fakeApp(t)
	tt := show(t, a, 1100, 720)
	tt.Advance(2 * time.Second)
	switchPage := func() int {
		t.Helper()
		start := tt.Stats()
		if err := tt.Click("连接"); err != nil {
			t.Fatal(err)
		}
		first, ok := tt.Find("云端实例")
		tt.Advance(350 * time.Millisecond)
		if end, found := tt.Find("云端实例"); !ok || !found || first.Y <= end.Y {
			t.Errorf("the new card must rise: %v to %v", first, end)
		}
		if layers := tt.Stats().Layers - start.Layers; layers != 1 {
			t.Errorf("expected one cached exit, painted %d layers", layers)
		}
		return tt.Stats().Made - start.Made
	}
	// The first visit brings new glyphs, and on macOS the atlas makes room for them: that frame is
	// painted twice, whatever the page does.
	for _, page := range []string{"连接", "仪表盘"} {
		if err := tt.Click(page); err != nil {
			t.Fatal(err)
		}
		tt.Advance(2 * time.Second)
	}
	one := switchPage()
	if err := tt.Click("仪表盘"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(2 * time.Second)
	if err := tt.Hover("切换到浅色"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(100 * time.Millisecond)
	if made := switchPage(); made != one {
		t.Errorf("made %d nodes, the same navigation without the hover made %d", made, one)
	}
}

// Clicks that come faster than a look crosses the window send wave after wave: each goes on to its
// end, and between two of them shows the look of the one ahead.
func TestQuickClicksSendWaveAfterWave(t *testing.T) {
	a := fakeApp(t)
	tt := show(t, a, 1000, 420)
	tt.Advance(2 * time.Second)
	b, _ := tt.Find("切换到浅色")
	x0, y0 := int(b.X+b.W/2), int(b.Y+b.H/2)
	// How often light and dark take turns along the way from the button to the far corner.
	turns := func() (n int, corner bool) {
		img, last := tt.Image(), -1
		for i := range 400 {
			x, y := x0+(996-x0)*i/399, y0+(66-y0)*i/399
			c := img.RGBAAt(x, y)
			side := -1
			if c.R > 245 {
				side = 1
			} else if c.R < 20 {
				side = 0
			}
			if side >= 0 && side != last {
				if last >= 0 {
					n++
				}
				last = side
			}
		}
		return n, last == 1
	}
	most, corner := 0, []bool{}
	watch := func(frames int) {
		for range frames { // of 40 ms
			tt.Advance(40 * time.Millisecond)
			n, light := turns()
			most = max(most, n)
			if len(corner) == 0 || corner[len(corner)-1] != light {
				corner = append(corner, light)
			}
		}
	}
	for i := range 5 {
		if err := tt.Click([]string{"切换到浅色", "切换到深色"}[i%2]); err != nil {
			t.Fatal(err)
		}
		watch(4) // six clicks a second
	}
	watch(24)
	if most < 3 {
		t.Errorf("at most %d edges on the way at once", most)
	}
	if want := []bool{false, true, false, true, false, true}; !slices.Equal(corner, want) {
		t.Errorf("the far corner is light, by turns, %v: every click has a wave that gets there, want %v", corner, want)
	}
}

// Both sides of a look are views of the same state: turned to and back, or opened anew, the window
// looks the same, and holds one view once it is at rest.
func TestBothSidesOfALookAreTheSameView(t *testing.T) {
	picture := func(theme string, turns ...string) []byte {
		a := fakeApp(t)
		a.themeName = theme
		tt := show(t, a, 1100, 700)
		tt.Advance(2 * time.Second)
		for _, to := range turns {
			if err := tt.Click("切换到" + to); err != nil {
				t.Fatal(err)
			}
			tt.Advance(100 * time.Millisecond)
		}
		if len(turns) > 0 && len(a.panes.leaving) != len(turns) {
			t.Errorf("%d waves for %d clicks", len(a.panes.leaving), len(turns))
		}
		tt.MoveTo(ui.Point{X: 700, Y: 60})
		tt.Advance(4 * time.Second)
		for _, w := range a.panes.pool {
			if w.image != nil {
				t.Fatalf("%s %v: the window kept an old image after the last wave", theme, turns)
			}
		}
		return tt.Image().Pix
	}
	for theme, turns := range map[string][][]string{"light": {{"浅色"}, {"浅色", "深色", "浅色"}}, "dark": {{"浅色", "深色"}}} {
		want := picture(theme)
		for _, way := range turns {
			if got := picture("dark", way...); !bytes.Equal(got, want) {
				t.Errorf("%s by way of %v is not what it is opened as", theme, way)
			}
		}
	}
}
