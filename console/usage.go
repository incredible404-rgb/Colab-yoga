package main

import (
	"encoding/json"
	"errors"
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type usageSeconds struct {
	Busy    uint64 `json:"busy_s"`
	Loading uint64 `json:"loading_s"`
	Idle    uint64 `json:"idle_s"`
}

func (u *usageSeconds) UnmarshalJSON(data []byte) error {
	var row struct {
		Busy    *uint64 `json:"busy_s"`
		Loading *uint64 `json:"loading_s"`
		Idle    *uint64 `json:"idle_s"`
	}
	if err := json.Unmarshal(data, &row); err != nil {
		return err
	}
	if row.Busy == nil || row.Loading == nil || row.Idle == nil {
		return errors.New("use 缺少 busy_s、loading_s 或 idle_s")
	}
	*u = usageSeconds{*row.Busy, *row.Loading, *row.Idle}
	return nil
}
func (u usageSeconds) total() float64 { return float64(u.Busy) + float64(u.Loading) + float64(u.Idle) }

func (a *App) billing() bool { return a.acct.Active > 0 || a.reporting() || a.ledgerLive(a.now()) }

func (a *App) usage() usageSeconds {
	if a.reporting() && a.status.Use != nil && a.status.Use.total() >= 300 {
		return *a.status.Use
	}
	return usageSeconds{}
}

func (a *App) usageText() string {
	u := a.usage()
	total := u.total()
	if total == 0 {
		return ""
	}
	busy, loading, idle := float64(u.Busy)/total, float64(u.Loading)/total, float64(u.Idle)/total
	if spent := a.ledger.Spent(); a.ledgerLive(a.now()) && spent > 0 {
		return fmt.Sprintf("推理 %.2f CU · 准备和加载 %.2f CU · 闲置 %.2f CU（%.0f%%）", busy*spent, loading*spent, idle*spent, idle*100)
	}
	return fmt.Sprintf("推理 %.0f%% · 准备和加载 %.0f%% · 闲置 %.0f%%", busy*100, loading*100, idle*100)
}

const usageTip = "每 5 秒看一次在做什么，再按时长分摊账本实扣。Colab 推理和闲置扣得一样多。"

func (a *App) usageBlock() {
	hasPast := func() bool { return len(a.history.sessions) > 0 }
	showUse := func() bool { return a.usage().total() > 0 }
	ui.Show(a.follow(func() bool { return hasPast() || showUse() }), func() {
		ui.Column().Style(s.Gap(7), s.Width(s.Fill)).Children(func() {
			ui.Show(a.follow(showUse), a.usageBar)
			ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Width(s.Fill)).Children(func() {
				ui.Show(a.follow(showUse), func() {
					words(a.timed(a.usageText), 13, pal.Text2, s.FontFeatures("tnum"), s.Pretty(true), s.Grow(1), s.Shrink(1)).Tooltip(usageTip).ContentTransition(numeric)
				}, func() {
					ui.Show(a.follow(func() bool { return !a.billing() }), func() {
						words(a.follow(a.previousUsage), 12, pal.Text2, s.FontFeatures("tnum"), s.Pretty(true), s.Basis(0), s.Grow(1), s.Shrink(1)).ContentTransition(crossfade)
					}, func() { ui.Box().Style(s.Grow(1)) })
				})
				ui.Show(a.follow(hasPast), func() {
					open := ui.NewSignal(false)
					past := a.button("往次", button{look: is(ghost), do: func() { open.Set(!open.Peek()) }}, s.Padding(4, 12), s.FontSize(12), s.NoShrink(true))
					ui.Popover(past, open, func(panel ui.Element) {
						panel.Style(s.Padding(0))
						a.historyPanel()
					}, ui.Placement{Side: ui.SideLeft, Align: s.Center, Offset: 8, EdgeMargin: 12})
				})
			})
		})
	})
}

func (a *App) usageBar() {
	track := ui.Box().Style(s.Height(6), s.Width(s.Fill)).Tooltip(usageTip)
	// Animate the two boundaries together so the three widths always fill the track.
	boundary := func(withLoading bool) *ui.Animated {
		return ui.AnimateTo(a.follow(func() float32 {
			u := a.usage()
			used := float64(u.Busy)
			if withLoading {
				used += float64(u.Loading)
			}
			return float32(used / max(1, u.total()))
		}), springGentle)
	}
	busy, loaded := boundary(false), boundary(true)
	ui.Effect(func() { busy.Get(); loaded.Get(); track.Repaint() })
	colors := [3]func() s.Color{steady(track, pal.Info), steady(track, pal.Warning), steady(track, pal.BorderStrong)}
	track.Draw(func(pt *ui.Painter, r ui.Rect) {
		pt.Clip(r, r.H/2, func() {
			left := r.X
			for i, f := range [...]float32{busy.Peek(), loaded.Peek(), 1} {
				right := r.X + r.W*f
				if right > left {
					pt.Fill(ui.Rect{X: left, Y: r.Y, W: right - left, H: r.H}, colors[i](), 0)
				}
				left = right
			}
		})
	})
}
