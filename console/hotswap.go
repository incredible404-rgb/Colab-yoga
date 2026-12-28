package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

const (
	hotswapFlag   = "--hotswap"
	hotswapMaxAge = 2 * time.Minute
)

// A detached worker or an accepted model load can be followed by the new
// console. An instruction still owned by this one must reach its destination.
func (a *App) handoff() {
	g := a.grab
	if a.releasing || a.asking || a.keepBusy || a.authBusy || a.binding || a.agents.busy != "" || a.add.busy != "" ||
		g != nil && (g.then != nil || g.stopping && g.id == "") {
		a.logf("正在处理操作，暂缓更新管理台。请完成后重试。")
		return
	}
	a.writeHotswap()
	a.localApart.Store(false) // the next console takes the local address over as it is
	a.leave()
}

// hotswapState is a one-shot display snapshot handed from a retiring console binary to its
// replacement during a local upgrade so frame 1 already shows the live GPU and balance.
// It carries no tokens, keys, runner scripts or raw logs.
type hotswapState struct {
	SavedAt    time.Time `json:"saved_at"`
	Background bool      `json:"background,omitempty"`
	Page       string    `json:"page,omitempty"`
	LogsOpen   bool      `json:"logs_open,omitempty"`
	HiddenOpen bool      `json:"hidden_open,omitempty"`
	ServerURL  string    `json:"server_url,omitempty"`
	Connected  bool      `json:"connected,omitempty"`
	Status     *Status   `json:"status,omitempty"`
	StatusAt   time.Time `json:"status_at,omitempty"`
	Acct       Account   `json:"acct,omitempty"`
	AcctAt     time.Time `json:"acct_at,omitempty"`
	Access     Access    `json:"access,omitempty"`
}

// writeHotswap saves a fresh display snapshot atomically right before the console quits
// for a binary replacement.
func (a *App) writeHotswap() {
	if a.paths.Hotswap == "" {
		return
	}
	snap := hotswapState{
		SavedAt:    a.now(),
		Background: a.win == nil,
		Page:       a.page,
		LogsOpen:   a.logsOpen,
		HiddenOpen: a.hiddenOpen,
		ServerURL:  a.serverURL,
		Connected:  a.connected,
		StatusAt:   a.statusAt,
		Acct:       a.acct,
		AcctAt:     a.acctAt,
		Access:     a.access,
	}
	if a.status != nil {
		cp := *a.status
		cp.Console = nil // raw server logs come back from the immediate t=0 status poll
		snap.Status = &cp
	}
	b, err := json.Marshal(snap)
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(a.paths.Hotswap), 0o755); err != nil {
		return
	}
	tmp := a.paths.Hotswap + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, a.paths.Hotswap)
}

// loadHotswap consumes a recent hotswap snapshot once on startup and removes the file so
// later cold launches never read stale data.
func (a *App) loadHotswap() {
	if a.paths.Hotswap == "" {
		return
	}
	b, err := os.ReadFile(a.paths.Hotswap)
	if err != nil {
		return
	}
	_ = os.Remove(a.paths.Hotswap)
	var snap hotswapState
	if json.Unmarshal(b, &snap) != nil || snap.SavedAt.IsZero() {
		return
	}
	age := a.now().Sub(snap.SavedAt)
	if age < -5*time.Second || age > hotswapMaxAge {
		return
	}
	a.startHidden = snap.Background
	if snap.Page == "dashboard" || snap.Page == "connection" || snap.Page == "look" {
		a.page = snap.Page
	}
	a.logsOpen = snap.LogsOpen
	a.hiddenOpen = snap.HiddenOpen
	if snap.Acct.Known {
		a.acct, a.acctAt = snap.Acct, snap.AcctAt
	}
	if !snap.Access.At.IsZero() {
		a.access = snap.Access
	}
	if snap.ServerURL == a.serverURL && a.serverURL != "" && snap.Connected && snap.Status != nil {
		a.connected, a.status, a.statusAt = true, snap.Status, snap.StatusAt
	}
}
