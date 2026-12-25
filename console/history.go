package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type endReason string

const (
	endedIdle    endReason = "idle_release"
	endedUntil   endReason = "until_release"
	endedManual  endReason = "released"
	endedGone    endReason = "no_assignment"
	endedUnknown endReason = ""
)

var reasonText = map[endReason]string{
	endedIdle:    "闲置到点，自动释放",
	endedUntil:   "到了定好的时间，自动释放",
	endedManual:  "手动释放",
	endedGone:    "被 Colab 收回，或在别处释放",
	endedUnknown: "没记到结束原因",
}

type pastSession struct {
	start, end time.Time
	gpu        string
	spent      float64
	exact      bool
	why        endReason
	use        *usageSeconds
}

type usageHistory struct {
	since    time.Time
	sessions []pastSession
}

func parseHistory(b []byte) (usageHistory, error) {
	var doc struct {
		V        int
		Since    float64
		Sessions []struct {
			Start, End float64
			GPU        *string
			Spent      *float64
			Exact      *bool
			Why        *endReason
			Use        *usageSeconds
		}
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return usageHistory{}, err
	}
	if doc.V != 1 || doc.Since <= 0 || doc.Sessions == nil || len(doc.Sessions) > 400 {
		return usageHistory{}, errors.New("记录版本、起始时间或条数不符")
	}
	h := usageHistory{since: unixTime(doc.Since), sessions: make([]pastSession, len(doc.Sessions))}
	var last float64
	for i, row := range doc.Sessions {
		if row.Start <= last || row.End < row.Start || row.GPU == nil || row.Spent == nil || *row.Spent < 0 || row.Exact == nil || row.Why == nil {
			return usageHistory{}, fmt.Errorf("第 %d 条记录不完整或时间有误", i+1)
		}
		if _, ok := reasonText[*row.Why]; !ok {
			return usageHistory{}, fmt.Errorf("第 %d 条结束原因无效", i+1)
		}
		h.sessions[i] = pastSession{unixTime(row.Start), unixTime(row.End), *row.GPU, *row.Spent, *row.Exact, *row.Why, row.Use}
		last = row.Start
	}
	return h, nil
}

// The bridge owns history.json. A failed parse leaves the file untouched
// and waits for a new version, just as a successful read does.
type historyReader struct {
	last   os.FileInfo
	failed bool
}

type historyUpdate struct {
	history usageHistory
	err     error
}

func (r *historyReader) check(path string) *historyUpdate {
	if path == "" {
		return nil
	}
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		changed := r.last != nil || r.failed
		*r = historyReader{}
		if changed {
			return &historyUpdate{}
		}
		return nil
	}
	var h usageHistory
	if err == nil {
		if r.last != nil && r.last.Size() == info.Size() && r.last.ModTime().Equal(info.ModTime()) {
			return nil
		}
		var b []byte
		if b, err = os.ReadFile(path); err == nil {
			r.last = info
			h, err = parseHistory(b)
		} else {
			r.last = nil
		}
	} else {
		r.last = nil
	}
	if err != nil && r.failed {
		return nil
	}
	r.failed = err != nil
	return &historyUpdate{h, err}
}

func (a *App) acceptHistory(u *historyUpdate) bool {
	if u == nil {
		return false
	}
	if u.err != nil {
		a.logf("无法读取 history.json：%s", shortErr(u.err))
	}
	changed := u.err != nil || !reflect.DeepEqual(a.history, u.history)
	a.history = u.history
	return changed
}

const historyWeek = 7 * 24 * time.Hour

type weeklyUsage struct {
	spent, observed, idle float64
	full                  bool
}

// Count only the part of each session in the window. Sessions without
// observations contribute spend but cannot tell us how much time was idle.
func (a *App) week(now time.Time) weeklyUsage {
	from := now.Add(-historyWeek)
	w := weeklyUsage{full: !a.history.since.IsZero() && !a.history.since.After(from)}
	if !w.full && !a.history.since.IsZero() {
		from = a.history.since
	}
	add := func(start, end time.Time, spent float64, use *usageSeconds) {
		if !end.After(from) || !end.After(start) || !start.Before(now) {
			return
		}
		elapsed := end.Sub(start)
		if start.Before(from) {
			start = from
		}
		if end.After(now) {
			end = now
		}
		share := float64(end.Sub(start)) / float64(elapsed)
		w.spent += spent * share
		if use != nil {
			w.observed += use.total() * share
			w.idle += float64(use.Idle) * share
		}
	}
	var latest time.Time
	for _, ses := range a.history.sessions {
		add(ses.start, ses.end, ses.spent, ses.use)
		latest = ses.start
	}
	if ses := a.ledger.Session; ses != nil && !ses.Ended && a.ledger.Active > 0 && ses.StartAt.After(latest) && a.billing() {
		var use *usageSeconds
		if a.reporting() {
			use = a.status.Use
		}
		add(ses.StartAt, now, a.ledger.Spent(), use)
	}
	return w
}

func (a *App) weekText() string {
	w := a.week(a.now())
	text := fmt.Sprintf("%s 起共 %.2f CU", a.history.since.Format("01-02"), w.spent)
	if w.full {
		text = fmt.Sprintf("近 7 天 %.2f CU，平均每天 %.2f CU", w.spent, w.spent/7)
	}
	if w.observed > 0 {
		text += fmt.Sprintf("，闲置占 %.0f%%", 100*w.idle/w.observed)
	}
	return text
}

func (p pastSession) when() string { return p.start.Format("01-02 15:04") }
func (p pastSession) duration() string {
	minutes := int(p.end.Sub(p.start).Minutes())
	if minutes < 60 {
		return fmt.Sprintf("%d 分", minutes)
	}
	return fmt.Sprintf("%d 小时 %d 分", minutes/60, minutes%60)
}
func (p pastSession) charge() string {
	prefix := ""
	if !p.exact {
		prefix = "≥ "
	}
	return fmt.Sprintf("%s%.2f CU", prefix, p.spent)
}
func (a *App) previousUsage() string {
	ss := a.history.sessions
	if len(ss) == 0 {
		return ""
	}
	p := ss[len(ss)-1]
	return fmt.Sprintf("上次 %s，运行 %s，用了 %s。%s。", p.when(), p.duration(), p.charge(), reasonText[p.why])
}

func (a *App) recentSessions() []pastSession {
	ss := a.history.sessions
	recent := slices.Clone(ss[max(0, len(ss)-10):])
	slices.Reverse(recent)
	return recent
}

func (a *App) historyPanel() {
	size := ui.Current().Size()
	ui.Column().Style(s.Width(360), s.Padding(16, 0), s.Gap(12)).Children(func() {
		title("往次用量", 18, s.Margin(0, 16))
		words(a.timed(a.weekText), 13, pal.Text2, s.Pretty(true), s.FontFeatures("tnum"), s.Margin(0, 16))
		ui.ScrollView().Style(s.MaxHeight(func() float32 { return min(500, size.Get().Height-190) }), s.Width(s.Fill), s.Padding(0, 16)).Children(func() {
			ui.Column().Style(s.Gap(10), s.Width(s.Fill)).Children(func() {
				ui.For(a.follow(a.recentSessions), func(p pastSession) time.Time { return p.start }, func(p pastSession) {
					ui.Row().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
						ui.Column().Style(s.Grow(1), s.Shrink(1), s.Gap(2)).Children(func() {
							words(p.when()+" · "+p.duration(), 13, pal.Text, s.FontFeatures("tnum"))
							detail := reasonText[p.why]
							if p.gpu != "" {
								detail = p.gpu + " · " + detail
							}
							words(detail, 12, pal.Text3, s.Pretty(true))
						})
						words(p.charge(), 13, pal.Text, digits(), s.NoWrap(true))
					})
				})
			})
		})
		words("从装上 1.0 起记录，只存在这台电脑。", 12, pal.Text3, s.Pretty(true), s.Margin(0, 16))
	})
}
