package main

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
)

// withCredits is billingApp with three lots: the first two dated, the last seen to arrive
// some time within three days.
func withCredits(t *testing.T) (*App, time.Time) {
	a, _ := billingApp(t, true)
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.Local)
	shift := now.Sub(a.now())
	a.now = func() time.Time { return now }
	a.ledger.CheckedAt = a.ledger.CheckedAt.Add(shift)
	a.acctAt = a.acctAt.Add(shift)
	for i := range a.ledger.Session.Points {
		a.ledger.Session.Points[i].At = a.ledger.Session.Points[i].At.Add(shift)
	}
	lot := func(left float64, arrived time.Time, gap time.Duration) CreditLot {
		return CreditLot{Left: left, After: arrived, Seen: arrived.Add(gap), Expires: arrived.AddDate(0, 0, 90)}
	}
	a.acct.Credits = []CreditLot{
		lot(60, now.AddDate(0, 0, -60), 0),
		lot(500, now.AddDate(0, 0, -40), time.Minute),
		lot(500, now.AddDate(0, 0, -10), 72*time.Hour),
	}
	return a, now
}

func TestParseAccountReadsTheLots(t *testing.T) {
	var m map[string]any
	body := `{"ok": true, "logged_in": true, "paid_balance": 560, "credits": [
		{"amount": 100, "left": 60, "after": 0, "seen": 1700000000, "expires": 1707776000},
		{"amount": 500, "left": 500, "after": 1700000000, "seen": 1700000060, "expires": 1707776000}]}`
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatal(err)
	}
	acct, _ := parseAccount(m)
	if len(acct.Credits) != 2 || acct.Credits[0].Left != 60 || !acct.Credits[0].After.IsZero() ||
		!acct.Credits[1].Expires.Equal(time.Unix(1707776000, 0)) {
		t.Fatalf("credits %+v", acct.Credits)
	}
	delete(m, "credits") // an older bridge
	if acct, _ = parseAccount(m); acct.Credits != nil {
		t.Errorf("credits %+v", acct.Credits)
	}
}

func TestCreditPaceIsSetByTheTightestExpiry(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	in := func(days int, left float64) CreditLot {
		return CreditLot{Left: left, Expires: now.Add(time.Duration(days) * 24 * time.Hour)}
	}
	for _, c := range []struct {
		lots []CreditLot
		want float64
	}{
		{nil, 0},
		{[]CreditLot{in(30, 60)}, 2},
		{[]CreditLot{in(30, 60), in(50, 440)}, 10}, // the second needs more than the first
		{[]CreditLot{in(10, 400), in(80, 400)}, 40},
		{[]CreditLot{in(-1, 5)}, 0},             // past its day: goes any moment
		{[]CreditLot{in(-1, 5), in(10, 45)}, 5}, // but it is used before the next
	} {
		if got := creditPace(c.lots, now); math.Abs(got-c.want) > 1e-9 {
			t.Errorf("%v: %v, want %v", c.lots, got, c.want)
		}
	}
}

func TestBillSaysWhatExpiresFirst(t *testing.T) {
	a, now := withCredits(t)
	first := a.acct.Credits[0].Expires.Format("1 月 2 日")
	tt := show(t, a, 1440, 900)
	for _, want := range []string{"最先到期 60.00 CU · " + first + "（还有 30 天）", "平均每天要用 14 CU，按当前速率"} {
		if !hasTextPart(tt, want) {
			t.Errorf("bill lacks %q; texts %q", want, tt.Texts())
		}
	}
	if err := tt.Click("每一批"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	for _, want := range []string{"每一批算力的到期日", first + "到期", "最早 " + now.AddDate(0, 0, 80).Format("1 月 2 日") + "到期", "还有 50 天"} {
		if !hasTextPart(tt, want) {
			t.Errorf("panel lacks %q; texts %q", want, tt.Texts())
		}
	}
	a.acct.Credits = []CreditLot{{Left: 5, Seen: now, Expires: now}}
	if text, _ := a.creditText(); text != fmt.Sprintf("最先到期 5.00 CU · 最晚 %s（今天）", now.Format("1 月 2 日")) {
		t.Errorf("an unseen arrival reads %q", text)
	}
	loose := CreditLot{Left: 5, After: now.AddDate(0, 0, -95), Seen: now.AddDate(0, 0, -75), Expires: now.AddDate(0, 0, -5)}
	if got := loose.wait(now); got != "随时可能到期" {
		t.Errorf("past its earliest day it reads %q", got)
	}
}

func TestAnUnseenArrivalGivesNoDailyFigure(t *testing.T) {
	a, now := withCredits(t)
	a.acct.Credits = []CreditLot{{Left: 1500, Seen: now, Expires: now.AddDate(0, 0, 90)}}
	tt := show(t, a, 1440, 900)
	if !hasTextPart(tt, "（最多还有 90 天）") || !hasTextPart(tt, "可能更早到期") || hasTextPart(tt, "平均每天") {
		t.Errorf("texts %q", tt.Texts())
	}
	if err := tt.Click("每一批"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if _, ok := tt.Find("复制命令"); !ok || !strings.Contains(a.creditsCommand(), "credits --lot 2026-03-01=500") {
		t.Errorf("no way to say when it arrived: %q, %q", tt.Texts(), a.creditsCommand())
	}
}

func TestBillWithoutLotsSaysNothingOfExpiry(t *testing.T) {
	a := fakeApp(t)
	if tt := show(t, a, 1440, 900); hasTextPart(tt, "到期") {
		t.Errorf("texts %q", tt.Texts())
	}
	a.acct.Credits = []CreditLot{{Left: 5}}
	a.acct.LoggedIn = false
	if len(a.creditLots()) != 0 {
		t.Error("lots of an account that is signed out")
	}
}
