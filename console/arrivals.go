package main

// The form under "每一批" where the owner says when compute units arrived: what was on the
// account before the console was, or an arrival read wrong. The bridge's `credits` does the rest.

import (
	"math"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const creditLife = 90 * 24 * time.Hour // LIFE_S in the bridge

// arrival is one row: a day and the CU that came. A row of a known lot keeps its exact time
// for as long as its day is left as it was.
type arrival struct {
	id       int
	day, cu  *ui.Signal[string]
	was      string
	exact    time.Time
	position string
}

type arrivalForm struct {
	account string // whose lots are being edited; "" while the form is closed
	rows    []*arrival
	made    int
	busy    bool
	err     string
}

// editingArrivals: the form is open, and still about the account that is signed in.
func (a *App) editingArrivals() bool {
	return a.arrivals.account != "" && a.arrivals.account == a.acct.Email
}

func (f *arrivalForm) add(at time.Time, cu string) {
	f.made++
	row := &arrival{id: f.made, cu: ui.NewSignal(cu), exact: at, position: strconv.Itoa(f.made)}
	if !at.IsZero() {
		row.was = at.Format("2006-01-02")
	}
	row.day = ui.NewSignal(row.was)
	f.rows = append(f.rows, row)
}

// editArrivals opens the form with the arrivals known so far, and an empty row when some
// units are of no known day.
func (a *App) editArrivals() {
	f := arrivalForm{account: a.acct.Email}
	blank := true
	for _, l := range a.creditLots() {
		if !l.unseen() {
			f.add(l.After, strconv.FormatFloat(math.Round(l.Amount*100)/100, 'f', -1, 64))
			blank = false
		}
	}
	if blank || a.creditsUnseen() {
		f.add(time.Time{}, "")
	}
	a.arrivals = f
}

func (a *App) dropArrival(id int) {
	var rest []*arrival
	for _, r := range a.arrivals.rows {
		if r.id != id {
			rest = append(rest, r)
		}
	}
	a.arrivals.rows, a.arrivals.err = rest, ""
}

// readArrivals is the bridge's --lot arguments for the rows, or what is wrong with them.
// An empty row is not one.
func (a *App) readArrivals() (lots []string, wrong string) {
	now := a.now()
	for _, r := range a.arrivals.rows {
		day, cu := strings.TrimSpace(r.day.Get()), strings.TrimSpace(r.cu.Get())
		if day == "" && cu == "" {
			continue
		}
		at, err := time.ParseInLocation("2006-1-2", strings.NewReplacer("/", "-", ".", "-").Replace(day), now.Location())
		if err != nil {
			return nil, "到账日写成 2026-01-31 这样"
		}
		if day == r.was {
			at = r.exact
		}
		n, err := strconv.ParseFloat(strings.ReplaceAll(cu, ",", ""), 64)
		switch {
		case err != nil || !(n > 0) || math.IsInf(n, 0):
			return nil, "CU 要写大于 0 的数"
		case at.After(now):
			return nil, "到账日不能晚于今天"
		case !at.Add(creditLife).After(now):
			return nil, "90 天以前到账的已经过期，不用写"
		}
		lots = append(lots, "--lot="+at.Format("2006-01-02T15:04:05")+"="+strconv.FormatFloat(n, 'f', -1, 64))
	}
	if len(lots) == 0 {
		return nil, "至少写一次到账"
	}
	return lots, ""
}

func (a *App) saveArrivals() {
	lots, wrong := a.readArrivals()
	if wrong != "" || a.arrivals.busy {
		return
	}
	a.arrivals.busy, a.arrivals.err = true, ""
	account := a.arrivals.account
	a.once("credits", func() {
		m, err := a.bridge.RunJSON(60*time.Second, append([]string{"credits"}, lots...)...)
		a.apply(func() { a.finishArrivals(account, m, err) })
	})
}

func (a *App) finishArrivals(account string, m map[string]any, err error) {
	if a.arrivals.account != account || a.acct.Email != account {
		a.arrivals = arrivalForm{}
		return
	}
	a.arrivals.busy = false
	if err != nil {
		a.arrivals.err = "没有保存：" + shortErr(err)
		return
	}
	if ok, _ := m["ok"].(bool); !ok {
		a.arrivals.err = str(m, "error", "没有保存，稍后再试")
		return
	}
	a.acct.Credits = readCredits(m)
	a.arrivals = arrivalForm{}
	a.flash("已记下到账日")
}

func (a *App) arrivalsForm() {
	small := s.Of(s.Padding(4, 12), s.FontSize(12))
	busy := func() string {
		if a.arrivals.busy {
			return "正在保存"
		}
		return ""
	}
	ui.Column().Style(s.Gap(12)).Children(func() {
		words("写下还没过期的每一次到账，中间不要漏。日期看 Google 的订阅或付款邮件，CU 看当时的套餐或买了多少。", 12, pal.Text2, s.Pretty(true))
		ui.For(a.follow(func() []*arrival { return a.arrivals.rows }), func(r *arrival) int { return r.id }, func(r *arrival) {
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.TextInput(r.day).Placeholder("2026-01-31").OnSubmit(a.on(a.saveArrivals)).
					Style(field, s.Grow(1), s.Shrink(1), s.MinWidth(0)).Label("到账日 " + r.position)
				ui.TextInput(r.cu).Placeholder("500").OnSubmit(a.on(a.saveArrivals)).Style(field, s.Width(92)).Label("到账 CU " + r.position)
				words("CU", 12, pal.Text3)
				a.button("删", button{look: is(ghost), off: busy, do: func() { a.dropArrival(r.id) }}, s.Padding(4, 8), s.FontSize(12)).Label("删掉到账 " + r.position)
			})
		})
		ui.Show(a.follow(func() bool { return a.arrivals.err != "" }), func() {
			words(a.follow(func() string { return a.arrivals.err }), 12, pal.Warning, s.Pretty(true))
		})
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			a.button("加一次", button{off: busy, do: func() { a.arrivals.add(time.Time{}, "") }}, small)
			ui.Box().Style(s.Grow(1))
			a.button("取消", button{look: is(ghost), off: busy, do: func() { a.arrivals = arrivalForm{} }}, small)
			a.button(a.follow(func() string {
				if a.arrivals.busy {
					return "保存中"
				}
				return "保存"
			}), button{look: is(ink), off: func() string {
				if a.arrivals.busy {
					return busy()
				}
				_, wrong := a.readArrivals()
				return wrong
			}, do: a.saveArrivals}, small).Label("保存到账日")
		})
	})
}
