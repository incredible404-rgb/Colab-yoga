package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHotswapRoundTripIsOneShotAndDropsLogsAndSecrets(t *testing.T) {
	a := fakeApp(t)
	a.paths.Hotswap = filepath.Join(a.paths.ConfigDir, "hotswap.json")
	a.page, a.logsOpen = "connection", true
	a.hfToken = "hf_secret_never_written_to_hotswap"
	_ = a.set.Set(map[string]any{"colabServerURL": a.serverURL})

	a.writeHotswap()
	raw, err := os.ReadFile(a.paths.Hotswap)
	if err != nil {
		t.Fatalf("hotswap file not written: %v", err)
	}
	if strings.Contains(string(raw), "hf_secret") || strings.Contains(string(raw), "Running on public URL") {
		t.Errorf("hotswap snapshot must not store tokens or console logs: %s", raw)
	}

	// The replacement console hydrates immediately and consumes the file.
	b := newApp(a.paths)
	if _, err := os.Stat(a.paths.Hotswap); !os.IsNotExist(err) {
		t.Errorf("hotswap file must be deleted after one-shot read: %v", err)
	}
	if b.page != "connection" || !b.logsOpen || !b.connected || b.status == nil || b.status.GPUName != a.status.GPUName {
		t.Fatalf("hydrated state mismatch: page=%q logs=%v connected=%v status=%+v", b.page, b.logsOpen, b.connected, b.status)
	}
	if !b.acct.Known || b.acct.Balance != a.acct.Balance {
		t.Errorf("hydrated account mismatch: %+v", b.acct)
	}

	// A subsequent cold launch has no snapshot left and starts clean.
	c := newApp(a.paths)
	if c.connected || c.acct.Known || c.page != "dashboard" {
		t.Errorf("cold launch after one-shot must start clean: connected=%v known=%v page=%q",
			c.connected, c.acct.Known, c.page)
	}
}

func TestHotswapIgnoresStaleOrMismatchedServer(t *testing.T) {
	a := fakeApp(t)
	a.paths.Hotswap = filepath.Join(a.paths.ConfigDir, "hotswap.json")
	_ = a.set.Set(map[string]any{"colabServerURL": a.serverURL})

	// Stale snapshot (> 2 minutes old) is discarded completely.
	oldClock := time.Now().Add(-3 * time.Minute)
	a.now = func() time.Time { return oldClock }
	a.page = "connection"
	a.writeHotswap()
	b := newApp(a.paths)
	if b.connected || b.acct.Known || b.page != "dashboard" {
		t.Errorf("stale snapshot must be ignored: connected=%v known=%v page=%q", b.connected, b.acct.Known, b.page)
	}

	// Fresh snapshot with a different serverURL keeps non-runtime UI state but does not claim connected.
	now := time.Now()
	a.now = func() time.Time { return now }
	a.writeHotswap()
	_ = a.set.Set(map[string]any{"colabServerURL": "https://other.gradio.invalid"})
	c := newApp(a.paths)
	if c.connected || c.status != nil {
		t.Errorf("mismatched serverURL must not mark connected: connected=%v status=%+v", c.connected, c.status)
	}
	if c.page != "connection" {
		t.Errorf("page should still carry across fresh hotswap: %q", c.page)
	}
}

func TestHotswapLeavesTheTrayInTheBackground(t *testing.T) {
	a := fakeApp(t)
	a.paths.Hotswap = filepath.Join(a.paths.ConfigDir, "hotswap.json")
	a.writeHotswap()
	if !newApp(a.paths).startHidden || newApp(a.paths).startHidden {
		t.Fatal("only the replacement must stay in the tray")
	}
}

func TestHotswapWaitsForPendingUserActions(t *testing.T) {
	a := fakeApp(t)
	stateWaking(a)
	a.handoff()
	if !a.left {
		t.Fatal("a detached wake can be rejoined")
	}
	for name, pending := range map[string]func(*App){
		"release after deployment": func(a *App) { stateWaking(a); a.release() },
		"stop before worker id":    func(a *App) { stateGrabbing(a); a.grab.id = ""; a.stopGrab() },
		"load not accepted":        func(a *App) { a.switchTo(a.catalog[0].ID) },
		"write keep policy":        func(a *App) { a.keepBusy = true },
	} {
		t.Run(name, func(t *testing.T) {
			a := fakeApp(t)
			pending(a)
			a.handoff()
			if a.left || fileExists(a.paths.Hotswap) {
				t.Error("handoff would lose an action that only this console knows about")
			}
		})
	}
}
