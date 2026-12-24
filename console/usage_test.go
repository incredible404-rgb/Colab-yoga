package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUsageAppearsAfterFiveMinutesOfSamples(t *testing.T) {
	a := fakeApp(t)
	tt := show(t, a, 1440, 900)
	for _, data := range []string{`{}`, `{"use":{"busy_s":100,"loading_s":50,"idle_s":149}}`} {
		var st Status
		if err := json.Unmarshal([]byte(data), &st); err != nil {
			t.Fatal(err)
		}
		a.status.Use = st.Use
		tt.Frame()
		if hasTextPart(tt, "准备和加载") || tt.HasText("往次") {
			t.Fatal("usage row appeared too early")
		}
	}
	a.status.Use = &usageSeconds{150, 30, 120}
	tt.Frame()
	tt.Advance(time.Second)
	if want := "推理 50% · 准备和加载 10% · 闲置 40%"; !tt.HasText(want) || tt.HasText("往次") {
		t.Fatalf("no ledger: %q", a.usageText())
	}
	a.ledger = Ledger{CheckedAt: a.now(), Active: 1, Balance: 90, Session: &LedgerSession{StartBalance: 100}}
	tt.Frame()
	tt.Advance(2 * time.Second)
	if !tt.HasText("推理 5.00 CU · 准备和加载 1.00 CU · 闲置 4.00 CU（40%）") {
		t.Fatal(a.usageText())
	}
	tt.Frame()
	if tt.moving() {
		t.Fatal("unchanged usage did not come to rest")
	}
	a.ledger.Balance = 100
	if strings.Contains(a.usageText(), "CU") {
		t.Fatal("zero spend became a charge")
	}
	a.ledger.Balance = 90
	a.ledger.CheckedAt = a.now().Add(-ledgerStale)
	if strings.Contains(a.usageText(), "CU") {
		t.Fatal("stale ledger became a charge")
	}
	for _, bad := range []string{`{"busy_s":-1,"loading_s":0,"idle_s":0}`, `{"busy_s":1,"idle_s":0}`, `{"busy_s":1.5,"loading_s":0,"idle_s":0}`} {
		var u usageSeconds
		if err := json.Unmarshal([]byte(bad), &u); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestHistoryFileAndPreviousSession(t *testing.T) {
	a := fakeApp(t)
	stateIdle(a)
	path := filepath.Join(t.TempDir(), "history.json")
	write := func(body string) {
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	read := func() bool { return a.acceptHistory(a.historyFile.check(path)) }
	if read() || len(a.logs) > 0 {
		t.Fatal("missing file must be quiet")
	}
	write("{")
	if !read() || read() || len(a.logs) != 1 {
		t.Fatal("corrupt file was not logged once")
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "{" {
		t.Fatal("the console rewrote the file")
	}
	body := `{"v":1,"since":1766570000,"sessions":[{"start":1766570000,"end":1766578580,"gpu":"G4","spent":23.94,"exact":false,"why":"idle_release","use":{"busy_s":4200,"loading_s":900,"idle_s":3500}}]}`
	write(body)
	if !read() || a.historyFile.check(path) != nil || len(a.history.sessions) != 1 {
		t.Fatal("failed to recover or reread an unchanged file")
	}
	now := time.Unix(1766579000, 0)
	a.now = func() time.Time { return now }
	tt := show(t, a, 1440, 900)
	stamp := time.Unix(1766570000, 0).Format("01-02 15:04")
	if !tt.HasText("上次 " + stamp + "，运行 2 小时 23 分，用了 ≥ 23.94 CU。闲置到点，自动释放。") {
		t.Fatal(a.previousUsage())
	}
	if err := tt.Click("往次"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	for _, want := range []string{"往次用量", stamp[:5] + " 起共 23.94 CU，闲置占 41%", "G4 · 闲置到点，自动释放", "≥ 23.94 CU", "从装上 1.0 起记录，只存在这台电脑。"} {
		if !tt.HasText(want) {
			t.Errorf("missing %q", want)
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if !read() || a.previousUsage() != "" {
		t.Fatal("removed file left stale sessions")
	}
	for _, bad := range []string{strings.Replace(body, "idle_release", "unknown", 1), strings.Replace(body, "1766578580", "1", 1), strings.Replace(body, `"v":1`, `"v":2`, 1)} {
		if _, err := parseHistory([]byte(bad)); err == nil {
			t.Error("invalid history was accepted")
		}
	}
}

func TestHistoryWindowWeightsSecondsAndIncludesActiveSpend(t *testing.T) {
	a, now := withCredits(t)
	edge := now.Add(-historyWeek)
	a.history = usageHistory{since: edge, sessions: []pastSession{
		{start: edge.Add(-time.Hour), end: edge.Add(time.Hour), spent: 20, use: &usageSeconds{Idle: 600}},
		{start: now.Add(-4 * time.Hour), end: now.Add(-2 * time.Hour), spent: 1},
	}}
	a.ledger.Session.StartAt = now.Add(-time.Hour)
	a.ledger.Balance = a.ledger.Session.StartBalance - 3
	a.status.Use = &usageSeconds{Busy: 900}
	if got := a.weekText(); got != "近 7 天 14.00 CU，平均每天 2.00 CU，闲置占 25%" {
		t.Fatal(got)
	}
	if _, pace := a.creditText(); !strings.Contains(pace, "CU（近 7 天平均 2 CU），按当前速率") {
		t.Fatal(pace)
	}
	a.history.since = edge.Add(time.Hour)
	a.status.Use = nil
	if got := a.weekText(); strings.Contains(got, "闲置") || !strings.Contains(got, "起共 4.00 CU") {
		t.Fatal(got)
	}
	if _, pace := a.creditText(); strings.Contains(pace, "近 7 天") {
		t.Fatal(pace)
	}
	for i := range 12 {
		a.history.sessions = append(a.history.sessions, pastSession{start: now.Add(time.Duration(i) * time.Hour)})
	}
	if ss := a.recentSessions(); len(ss) != 10 || !ss[0].start.Equal(now.Add(11*time.Hour)) || !ss[9].start.Equal(now.Add(2*time.Hour)) {
		t.Fatalf("wrong history order: %+v", ss)
	}
}
