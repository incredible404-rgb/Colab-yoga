package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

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
	prev, sampled := a.status, a.histAt
	clock = clock.Add(500 * time.Millisecond)
	st := *prev
	a.applyStatus(&st)
	if a.reportNeedsFrame(prev, sampled) || !a.clockChanged() {
		t.Fatal("a hidden identical sample must leave the clock correction to the next second")
	}
	st.Uptime += 2.5
	st.IdleRemaining -= 2.5
	st.SessionCU += 0.01
	if a.reportNeedsFrame(prev, sampled) {
		t.Fatal("time fields alone caused an extra poll frame")
	}
	st.IsLoading = true
	if !a.reportNeedsFrame(prev, sampled) {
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
	a.disableBackground = false
	a.step(1, Ledger{})
	if a.statusJob != nil {
		t.Fatal("2.5 s poll overlapped load cadence")
	}
	a.second()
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
	a.step(2, Ledger{})
	if a.statusJob == p {
		t.Fatal("normal status poll did not resume")
	}
	<-a.statusJob.done
}
