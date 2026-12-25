package main

// Which compute units expire first, from the lots auth_status reports (credit_lots.py in the
// bridge): one line on the bill card, and every lot a click away.

import (
	"fmt"
	"math"
	"slices"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const creditsSoon = 14 // days: from here on the line is a warning

// CreditLot is what is left of one arrival of compute units. After is the last reading
// without it and zero when nobody saw it arrive: Expires is then the latest it can be.
type CreditLot struct {
	Left, Amount         float64
	After, Seen, Expires time.Time
}

// readCredits reads the lots of auth_status, soonest to expire first.
func readCredits(m map[string]any) []CreditLot {
	rows, _ := m["credits"].([]any)
	var out []CreditLot
	for _, r := range rows {
		if row, ok := r.(map[string]any); ok {
			out = append(out, CreditLot{Left: num(row, "left", 0), Amount: num(row, "amount", 0), After: unixTime(num(row, "after", 0)),
				Seen: unixTime(num(row, "seen", 0)), Expires: unixTime(num(row, "expires", 0))})
		}
	}
	return out
}

// daysTo counts the midnights between now and t.
func daysTo(t, now time.Time) int {
	day := func(t time.Time) time.Time {
		y, m, d := t.In(now.Location()).Date()
		return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	}
	return int(day(t).Sub(day(now)).Hours() / 24)
}

// unseen: nobody saw the lot arrive, so it may expire any day up to Expires.
func (l CreditLot) unseen() bool { return l.After.IsZero() }

// loose: it arrived while nobody looked for over a day, so it may last that much longer.
func (l CreditLot) loose() bool { return !l.unseen() && l.Seen.Sub(l.After) > 24*time.Hour }

// when is the day the lot expires, saying so when it is only a bound.
func (l CreditLot) when() string {
	day := l.Expires.Format("1 月 2 日")
	switch {
	case l.unseen():
		return "最晚 " + day
	case l.loose():
		return "最早 " + day
	}
	return day
}

func (l CreditLot) wait(now time.Time) string {
	switch d := daysTo(l.Expires, now); {
	case l.unseen():
		return "没看到哪天到账，可能更早"
	case d <= 0 && l.loose():
		return "随时可能到期"
	case d < 0:
		return "应该已到期"
	case d == 0:
		return "今天"
	default:
		return fmt.Sprintf("还有 %d 天", d)
	}
}

// creditPace is the average use per day that lets no lot expire: by each expiry, that lot
// and all before it have to be gone. One past its day asks for nothing: it goes any moment.
func creditPace(lots []CreditLot, now time.Time) float64 {
	pace, sum := 0.0, 0.0
	for _, l := range lots {
		sum += l.Left
		if l.Expires.After(now) {
			pace = max(pace, sum/max(1, l.Expires.Sub(now).Hours()/24))
		}
	}
	return pace
}

func (a *App) creditLots() []CreditLot {
	if !a.acct.Known || !a.acct.LoggedIn {
		return nil
	}
	return a.acct.Credits
}

// creditsUnseen: some units are of no known day.
func (a *App) creditsUnseen() bool { return slices.ContainsFunc(a.creditLots(), CreditLot.unseen) }

// creditText is the first lot to expire, and what it takes to waste nothing.
func (a *App) creditText() (first, pace string) {
	lots, now := a.creditLots(), a.now()
	if len(lots) == 0 {
		return "", ""
	}
	first = fmt.Sprintf("最先到期 %s CU · %s（%s）", thousands(lots[0].Left), lots[0].when(), lots[0].wait(now))
	if i := slices.IndexFunc(lots, CreditLot.unseen); i >= 0 { // counting from a latest date would promise too much
		if i == 0 {
			first = fmt.Sprintf("有 %s CU 不知道哪天到账，%s到期", thousands(lots[0].Left), lots[0].when())
			return first, "可能更早到期。在「每一批」里补上到账日才能算准"
		}
		return first, fmt.Sprintf("另有 %s CU 不知道哪天到账，可能更早到期。在「每一批」里补上才能算准", thousands(lots[i].Left))
	}
	perDay := creditPace(lots, now)
	if perDay == 0 {
		return first, ""
	}
	pace = fmt.Sprintf("想在到期前全部用完，平均每天要用 %.0f CU", math.Ceil(perDay))
	if len(a.history.sessions) > 0 && !a.history.since.After(now.Add(-historyWeek)) {
		pace += fmt.Sprintf("（近 7 天平均 %.0f CU）", a.week(now).spent/7)
	}
	if burn, _, _ := a.burnRate(now); burn > 0 {
		if hours := perDay / burn; hours <= 24 {
			pace += fmt.Sprintf("，按当前速率 %.1f 小时", hours)
		} else {
			pace += "，按当前速率全天开着也用不完"
		}
	}
	return first, pace
}

func (a *App) creditsBlock() {
	ui.Show(a.follow(func() bool { return len(a.creditLots()) > 0 }), func() {
		open := ui.NewSignal(false)
		ui.Row().Style(s.Gap(12), s.PaddingTop(16), s.Align(s.Center), hairline, themeMotion).Children(func() {
			ui.Column().Style(s.Grow(1), s.Shrink(1), s.Gap(4)).Children(func() {
				words(a.timed(func() string { text, _ := a.creditText(); return text }), 13, a.follow(func() s.Color {
					if lots := a.creditLots(); len(lots) > 0 && daysTo(lots[0].Expires, a.now()) <= creditsSoon {
						return pal.Warning
					}
					return pal.Text2
				}), s.FontFeatures("tnum"), s.Pretty(true), colorMotion)
				words(a.timed(func() string { _, text := a.creditText(); return text }), 12, pal.Text3, s.FontFeatures("tnum"), s.Pretty(true))
			})
			all := a.button("每一批", button{look: is(ghost), do: func() { open.Set(!open.Peek()) }}, s.Padding(4, 12), s.FontSize(12), s.NoShrink(true))
			ui.Popover(all, open, func(ui.Element) { a.creditsPanel() })
		})
	})
}

func (a *App) creditsPanel() {
	ui.Column().Style(s.Width(360), s.Padding(16), s.Gap(12)).Children(func() {
		title("每一批算力的到期日", 18)
		ui.Show(a.follow(a.editingArrivals), a.arrivalsForm, func() {
			ui.Column().Style(s.Gap(12)).Children(func() {
				ui.For(a.follow(a.creditLots), func(l CreditLot) CreditLot { return l }, func(l CreditLot) {
					ui.Row().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
						ui.Column().Style(s.Grow(1), s.Shrink(1), s.Gap(2)).Children(func() {
							words(l.when()+"到期", 13, pal.Text)
							words(a.follow(func() string { return l.wait(a.now()) }), 12, pal.Text3)
						})
						words(thousands(l.Left)+" CU", 13, pal.Text, digits(), s.NoWrap(true))
					})
				})
				words("Colab 只给总余额，不列批次。这里按每次到账起 90 天、先到期的先扣来推算。", 12, pal.Text3, s.Pretty(true))
				ui.Row().Style(s.Justify(s.End)).Children(func() {
					a.button(a.follow(func() string {
						if a.creditsUnseen() {
							return "补到账日"
						}
						return "改到账日"
					}), button{do: a.editArrivals}, s.Padding(4, 12), s.FontSize(12)).Label("写到账日")
				})
			})
		})
	})
}
