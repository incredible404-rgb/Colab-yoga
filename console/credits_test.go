package main

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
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
	if text, _ := a.creditText(); text != fmt.Sprintf("有 5.00 CU 不知道哪天到账，最晚 %s到期", now.Format("1 月 2 日")) {
		t.Errorf("an unseen arrival reads %q", text)
	}
	loose := CreditLot{Left: 5, After: now.AddDate(0, 0, -95), Seen: now.AddDate(0, 0, -75), Expires: now.AddDate(0, 0, -5)}
	if got := loose.wait(now); got != "随时可能到期" {
		t.Errorf("past its earliest day it reads %q", got)
	}
}

func TestAnUnseenArrivalCanBeDatedFromTheCard(t *testing.T) {
	a, now := withCredits(t)
	known := now.AddDate(0, 0, -10).Add(7 * time.Minute)
	a.acct.Credits = []CreditLot{{Left: 1500, Amount: 1500, Seen: now, Expires: now.AddDate(0, 0, 80)},
		{Left: 490, Amount: 500, After: known, Seen: known, Expires: known.AddDate(0, 0, 90)}}
	tt := show(t, a, 1440, 900)
	if !hasTextPart(tt, "有 1,500.00 CU 不知道哪天到账，最晚") || hasTextPart(tt, "平均每天") || hasTextPart(tt, "还有 80 天") {
		t.Errorf("texts %q", tt.Texts())
	}
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Advance(time.Second)
	}
	click("每一批")
	click("写到账日")
	if n := len(a.arrivals.rows); n != 2 || a.arrivals.rows[0].cu.Peek() != "500" || a.arrivals.rows[1].day.Peek() != "" {
		t.Fatalf("the known arrival and an empty row: %d", n)
	}
	click("到账日 2")
	tt.Type(now.AddDate(0, 0, -40).Format("2006/1/2"))
	click("保存到账日") // the CU is missing: nothing is sent
	if a.arrivals.busy {
		t.Fatal("saved a row without its CU")
	}
	click("到账 CU 2")
	tt.Type("2,000")
	lots, wrong := a.readArrivals()
	want := []string{"--lot=" + known.Format("2006-01-02T15:04:05") + "=500", "--lot=" + now.AddDate(0, 0, -40).Format("2006-01-02") + "T00:00:00=2000"}
	if wrong != "" || !slices.Equal(lots, want) {
		t.Fatalf("%q, %q; want %q", lots, wrong, want)
	}
	click("保存到账日")
	if !a.arrivals.busy {
		t.Fatal("not saved")
	}
	a.finishArrivals(a.acct.Email, map[string]any{"ok": false, "error": "没读到余额"}, nil)
	tt.Frame()
	if a.arrivals.busy || !tt.HasText("没读到余额") || len(a.arrivals.rows) != 2 {
		t.Error("a failure keeps what was typed and says why")
	}
	lot := func(left float64, at time.Time) any {
		return map[string]any{"left": left, "amount": left, "after": float64(at.Unix()), "seen": float64(at.Unix()), "expires": float64(at.Add(creditLife).Unix())}
	}
	a.finishArrivals(a.acct.Email, map[string]any{"ok": true, "credits": []any{lot(1500, now.AddDate(0, 0, -40)), lot(490, known)}}, nil)
	tt.Frame()
	tt.Advance(time.Second)
	if a.editingArrivals() || !hasTextPart(tt, "最先到期 1,500.00 CU") || !hasTextPart(tt, "平均每天要用") || !tt.HasText("改到账日") {
		t.Errorf("the card follows what was saved: %q", tt.Texts())
	}
}

func TestArrivalsThatCannotBe(t *testing.T) {
	a, now := withCredits(t)
	day := func(ago int) string { return now.AddDate(0, 0, -ago).Format("2006-01-02") }
	for _, c := range []struct{ day, cu, want string }{
		{"", "", "至少写一次到账"}, {"昨天", "5", "到账日写成"}, {day(1), "", "大于 0"}, {day(1), "-5", "大于 0"}, {day(1), "NaN", "大于 0"},
		{day(-1), "5", "不能晚于今天"}, {day(91), "5", "已经过期"}, {day(0), "5", ""}, {day(89), "1,000.5", ""},
	} {
		a.acct.Credits = nil
		a.editArrivals()
		a.arrivals.rows[0].day.Set(c.day)
		a.arrivals.rows[0].cu.Set(c.cu)
		if _, wrong := a.readArrivals(); (wrong == "") != (c.want == "") || !strings.Contains(wrong, c.want) {
			t.Errorf("%q %q: %q, want %q", c.day, c.cu, wrong, c.want)
		}
	}
	a.acct.Email = "other@example.com"
	if a.editingArrivals() {
		t.Error("the form of another account stays open")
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
