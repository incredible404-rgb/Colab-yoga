package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestOnlyThisAccountsKeeperCanBillIt(t *testing.T) {
	for _, tc := range []struct {
		name     string
		rebind   bool
		active   int
		sessions []any
	}{
		{"no machines", true, 0, []any{}},
		{"another machine", true, 1, []any{map[string]any{"endpoint": "new"}}},
		{"cold start with another machine", false, 1, []any{map[string]any{"endpoint": "new"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, now := billingApp(t, true)
			a.now = func() time.Time { return now }
			a.keeper.Endpoint = a.acct.Endpoint
			a.status.Use = &usageSeconds{Busy: 600}
			old := a.ledger
			old.Active, old.OfficialRate = 2, 20
			if tc.rebind {
				a.forgetBalance()
			}
			a.acct = Account{} // before auth_status answers
			reply := map[string]any{
				"ok": true, "logged_in": true, "email": "new@example.com", "paid_balance": 42.0,
				"active_assignments": float64(tc.active), "burn_rate_hourly": float64(tc.active) * 7, "sessions": tc.sessions,
			}
			a.applyAccountResult(reply)
			if a.week(now).spent != 0 || a.ledgerLive(now) {
				t.Fatal("previous session survived account lookup")
			}
			a.account.last = now
			for range 24 {
				now = now.Add(15 * time.Second)
				tray := a.trayState()
				old.CheckedAt, old.Balance = now, old.Balance-0.1
				active := a.acct.Active
				changed := a.acceptLedger(old)
				if changed || a.balance() != 42 || a.acct.Active != tc.active || a.acct.Burn != 7*float64(tc.active) ||
					a.ledgerLive(now) || a.trayState() != tray || strings.Contains(a.usageText(), "CU") || a.week(now).spent != 0 {
					t.Fatalf("previous keeper changed new account: %+v; ledger %+v", a.acct, a.ledger)
				}
				if a.accountDue(false, active) {
					if now.Sub(a.account.last) < a.accountInterval(false) {
						t.Fatal("foreign write forced another auth_status")
					}
					a.account.last = now
					a.applyAccountResult(reply)
				}
			}
		})
	}
}

func TestKeeperMayBeNewUnknownOrOnAnotherAssignment(t *testing.T) {
	for _, tc := range []struct {
		name, keeper string
		sessions     []any
	}{
		{"first boot", "first", nil},
		{"unknown machine", "first", []any{map[string]any{"endpoint": ""}}},
		{"legacy keeper", "", []any{map[string]any{"endpoint": "first"}}},
		{"second machine", "second", []any{map[string]any{"endpoint": "first"}, map[string]any{"endpoint": "second"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := fakeApp(t)
			a.acct = Account{}
			a.keeper.Endpoint = tc.keeper
			a.applyAccountResult(map[string]any{"ok": true, "logged_in": true, "email": "test@example.com", "active_assignments": float64(len(tc.sessions)), "sessions": tc.sessions})
			a.acceptLedger(Ledger{CheckedAt: a.now().Add(time.Second), Balance: 57, Active: 1})
			if a.balance() != 57 || a.acct.Active != 1 {
				t.Fatal("valid keeper ignored")
			}
		})
	}
}

func TestOlderLedgerCannotReplaceAccountReading(t *testing.T) {
	a := fakeApp(t)
	a.acctAt = a.now()
	before := a.acct
	a.acceptLedger(Ledger{CheckedAt: a.now().Add(-time.Second), Active: 3, OfficialRate: 23, Balance: 7})
	if a.balance() != before.Balance || a.acct.Active != before.Active || a.acct.Burn != before.Burn || a.acctAt != a.now() {
		t.Fatalf("replaced by older ledger: %+v", a.acct)
	}
}

func TestForgetBalanceRejectsReadInFlight(t *testing.T) {
	a := fakeApp(t)
	a.forgetBalance()
	a.acct = Account{}
	a.acceptLedger(Ledger{CheckedAt: a.now(), Balance: 7})
	if got := a.balanceReading(); got.value != "—" || got.sub != "" {
		t.Fatal(got)
	}
}

func awaitConsole(t *testing.T, a *App, done func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		var ok bool
		a.onMain(func() { ok = done() })
		if ok {
			return
		}
	}
	t.Fatal("timed out waiting for the console")
}

func TestRebindSupersedesAccountRequest(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("COLAB_YOGA_FAKE_BRIDGE", "rebind")
	a := fakeApp(t)
	a.bridge = &Bridge{p: Paths{Python: exe, AppDir: t.TempDir(), Bridge: "bridge.py"}}
	a.disableBackground = false
	a.serial = &sync.Mutex{}
	a.onMain(func() {
		a.requestAccount()
		a.forgetBalance()
		a.acct = Account{}
		a.requestAccount()
		a.requestAccount()
	})
	awaitConsole(t, a, func() bool { return !a.account.busy })
	t.Run("one follow-up", func(t *testing.T) {
		if calls, err := os.ReadFile(filepath.Join(a.bridge.p.AppDir, "calls")); err != nil || string(calls) != "xx" {
			t.Errorf("want exactly one follow-up: calls=%q err=%v", calls, err)
		}
	})
	t.Run("no stale fallback", func(t *testing.T) {
		// The new request failed. A stale success must not supply its fallback.
		if a.acct.Known || a.account.failures != 1 {
			t.Errorf("applied the previous account: %+v, failures=%d", a.acct, a.account.failures)
		}
	})
}

func TestBalanceFreshnessAndAccountBoundaries(t *testing.T) {
	a := fakeApp(t)
	stateIdle(a)
	a.acct = Account{}
	at := time.Date(2026, 12, 24, 14, 5, 0, 0, time.Local)
	now := at
	a.now = func() time.Time { return now }
	if got := a.balanceReading(); got.value != "—" {
		t.Fatal(got)
	}
	led := Ledger{Balance: 1200, CheckedAt: at}
	a.acceptLedger(led)
	tt := show(t, a, 1440, 900)
	if !tt.HasText("1,200.00 CU") || !tt.HasText("14:05 读到的余额") {
		t.Fatal(a.balanceReading())
	}
	login := func(email string, balance float64) bool {
		return a.applyAccountResult(map[string]any{"ok": true, "logged_in": true, "email": email, "paid_balance": balance})
	}
	if !login("first@example.com", 1200) || a.balanceReading().sub != "" {
		t.Fatal("same amount did not remove the timestamp")
	}
	fail := map[string]any{"ok": false, "error": "offline"}
	a.applyAccountResult(fail)
	a.applyAccountResult(fail)
	now = at.Add(5 * time.Minute)
	tt.Frame()
	tt.Advance(time.Second)
	if strings.Contains(a.balanceReading().sub, "读到") {
		t.Fatal("stale at exactly five minutes")
	}
	now = now.Add(time.Second)
	if !a.clockChanged() || a.balanceReading().sub != "14:05 读到的余额" {
		t.Fatal(a.balanceReading())
	}
	if !login("first@example.com", 1200) || a.balanceReading().sub != "" {
		t.Fatal("timestamp survived recovery")
	}
	login("second@example.com", 15)
	a.acceptLedger(led)
	if got := a.balanceReading(); got.value != "15.00 CU" || got.sub != "" {
		t.Fatal(got)
	}
	a.applyAccountResult(map[string]any{"ok": true, "logged_in": false})
	a.acceptLedger(led)
	if got := a.balanceReading(); got.value != "—" || got.sub != "" {
		t.Fatal(got)
	}
}

func TestAnAccountOutageIsNotConfirmationOfZero(t *testing.T) {
	a := fakeApp(t)
	stateIdle(a)
	a.agentMay.Set(true)
	a.applyAccountResult(map[string]any{"ok": false, "error": "offline"})
	tt := show(t, a, 1440, 900)
	if !hasTextPart(tt, "计费待确认") || hasTextPart(tt, "未计费") || hasTextPart(tt, "没有实例 · 不计费") ||
		!strings.Contains(a.trayState().text, "计费待确认") {
		t.Errorf("window and tray claimed billing had stopped: %s", a.trayState().text)
	}
	if s := a.agentStatus(); !s.Account.Stale || s.Machine.State != "unknown" {
		t.Errorf("unconfirmed account: %+v", s)
	}
	if text, failed := call(t, a, "release", `{}`); !failed || a.releasing {
		t.Errorf("release reported success without a fresh zero: %s", text)
	}
	a.applyAccountResult(map[string]any{"ok": true, "logged_in": true, "active_assignments": 0.0, "paid_balance": 500.0})
	tt.Frame()
	if s := a.agentStatus(); s.Account.Stale || s.Machine.State != "none" || !hasTextPart(tt, "未计费") ||
		!strings.Contains(a.trayState().text, "不在计费") {
		t.Errorf("confirmed zero: %+v", s)
	}
}

func TestKeeperReplacesOnlyBillingFieldsAndBacksOff(t *testing.T) {
	a := fakeApp(t)
	now := a.now()
	a.now = func() time.Time { return now }
	a.account.last = now
	a.acct.Credits = []CreditLot{{Left: 56}}
	original := a.acct
	l := Ledger{CheckedAt: now, Balance: 200, OfficialRate: 7, Active: 2}
	if !a.acceptLedger(l) || a.acct.Active != 2 || a.balance() != 200 || a.officialRate() != 7 || a.acct.Email != original.Email || a.acct.Endpoint != original.Endpoint || a.acct.Credits[0].Left != 56 {
		t.Fatalf("keeper: %+v", a.acct)
	}
	if !a.accountDue(false, 1) || a.accountDue(false, 2) {
		t.Fatal("assignment count should trigger one check")
	}
	if a.accountInterval(false) != 10*time.Minute || a.accountInterval(true) != 10*time.Minute {
		t.Fatal("fresh keeper must back off")
	}
	now = now.Add(9*time.Minute + 59*time.Second)
	l.CheckedAt = now
	if a.acceptLedger(l) || a.accountDue(false, 2) {
		t.Fatal("fresh timestamp caused a refresh")
	}
	now = now.Add(time.Second)
	if !a.accountDue(false, 2) {
		t.Fatal("missed ten-minute refresh")
	}
	a.account.last = now
	now = now.Add(ledgerStale)
	if !a.accountDue(false, 2) {
		t.Fatal("keeper went stale")
	}
	a.account.last = now
	if a.accountDue(false, 2) || a.accountInterval(false) != 40*time.Second {
		t.Fatal("repeated expiry")
	}
	a.acct.Active = 0
	if a.accountInterval(false) != 80*time.Second || a.accountInterval(true) != 5*time.Minute {
		t.Fatal("wrong idle cadence")
	}
}

func TestHiddenStatusPollLeavesClockCorrectionsToSecondHand(t *testing.T) {
	a := fakeApp(t)
	clock := a.now()
	a.now = func() time.Time { return clock }
	tt := show(t, a, 1024, 640)
	tt.Advance(2 * time.Second)
	clock = clock.Add(2 * time.Second)
	tt.Frame()
	prev := a.status
	clock = clock.Add(500 * time.Millisecond)
	st := *prev
	a.applyStatus(&st)
	if a.reportNeedsFrame(prev) || !a.clockChanged() {
		t.Fatal("a hidden identical sample must leave the clock correction to the next second")
	}
	st.Uptime += 2.5
	st.IdleRemaining -= 2.5
	st.SessionCU += 0.01
	if a.reportNeedsFrame(prev) {
		t.Fatal("time fields alone caused an extra poll frame")
	}
	st.IsLoading = true
	if !a.reportNeedsFrame(prev) {
		t.Fatal("load progress must still be immediate")
	}
}

func TestLoadPollsOnlyOnTheOneSecondClock(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/status" || r.Method != "GET" {
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
		fmt.Fprint(w, `{"llm_server":{"state":"ready","online":true}}`)
	}))
	defer server.Close()
	a := fakeApp(t)
	a.serverURL = server.URL
	a.account.last = a.now()
	a.status.LLM.State = modelStarting
	a.serial = new(sync.Mutex)
	a.disableBackground = false
	a.onMain(func() { a.step(1, Ledger{}) })
	if a.statusJob != nil {
		t.Fatal("2.5 s poll overlapped load cadence")
	}
	a.onMain(func() { a.second() })
	p := a.statusJob
	if p == nil {
		t.Fatal("no poll during startup")
	}
	<-p.done
	if a.loadingModel() {
		t.Fatal("ready model still loading")
	}
	a.second()
	if a.statusJob != p {
		t.Fatal("fast poll after load completed")
	}
	a.onMain(func() { a.step(2, Ledger{}) })
	if a.statusJob == p {
		t.Fatal("normal status poll did not resume")
	}
	<-a.statusJob.done
}
