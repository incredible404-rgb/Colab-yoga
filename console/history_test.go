package main

import (
	"testing"
	"time"
)

func TestWeekCountsAnArchivedSessionOnlyOnce(t *testing.T) {
	a, now := billingApp(t, true)
	a.history = usageHistory{since: now.Add(-historyWeek), sessions: []pastSession{{start: a.ledger.Session.StartAt, end: now, spent: 3, use: &usageSeconds{Idle: 90}}}}
	a.status.Use = &usageSeconds{Busy: 900}
	if w := a.week(now); w.spent != 3 || w.observed != 90 {
		t.Fatalf("live reading counted again: %+v", w)
	}
}

func TestSessionDuration(t *testing.T) {
	start := time.Date(2026, 1, 2, 21, 17, 0, 0, time.UTC)
	for minutes, want := range map[int]string{0: "0 分", 59: "59 分", 60: "1 小时 0 分", 143: "2 小时 23 分"} {
		p := pastSession{start: start, end: start.Add(time.Duration(minutes) * time.Minute)}
		if got := p.duration(); got != want {
			t.Errorf("%d minutes: got %q, want %q", minutes, got, want)
		}
	}
}
