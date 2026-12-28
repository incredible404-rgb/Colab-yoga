package main

import (
	"fmt"
	"math"

	"github.com/egoist/mygo"
)

type trayState struct {
	text string
	idle int
	held bool
}

func (a *App) trayState() trayState {
	c := a.kept()
	var t trayState
	if c.Mode == keepIdle {
		t.idle = c.Minutes
	}
	switch {
	case a.releasing:
		t.text = "正在释放实例…"
	case a.grab != nil && a.grab.stopping:
		t.text = a.grab.grabStatus()
	case a.grab != nil:
		t.text = "正在抢 " + a.grab.gpu
	case a.waking:
		t.text = "正在唤醒 " + a.wakeGPU
	case a.billingUnconfirmed() && (a.account.failures > 0 || a.acct.Active > 0):
		t.text = "计费待确认 · 请刷新账号"
		t.held = c.Mode == keepHold
	case !a.acct.Known:
		t.text = a.name()
	case !a.acct.LoggedIn:
		t.text = "未绑定 Google 账号"
	case a.acct.Active == 0:
		t.text = "不在计费 · 余额 " + thousands(a.balance()) + " CU"
	default:
		now := a.now()
		rate, _, _ := a.burnRate(now)
		var release string
		switch c.Mode {
		case keepHold:
			release, t.held = "一直留着", true
		case keepUntil:
			release = "留到 " + c.Until.Format("15:04")
		case keepIdle:
			minutes := c.Minutes
			if a.reporting() && a.status.IdleTimeoutMin > 0 && a.status.IdleRemaining >= 0 {
				minutes = int(math.Ceil(a.idleRemainingAt(now) / 60))
			}
			release = fmt.Sprintf("闲置 %d 分钟后释放", minutes)
		}
		if a.keepPending() {
			release = "释放设置待同步"
		}
		t.text = fmt.Sprintf("计费中 %.2f CU/h · %s", rate, release)
		if a.unpriced() {
			t.text = "计费中 · 速率读取中 · " + release
		} else if rate == 0 {
			t.text = "未计费 · " + release
		}
	}
	return t
}

func (a *App) trayTip(text string) string {
	if text == a.name() {
		return text
	}
	return a.name() + " · " + text
}

// MyGo snapshots the menu for its next opening on Windows and macOS.
// Keep the actionable items alive across snapshots: an open menu can
// still dispatch their IDs, and MyGo's ID registry holds weak references.
type trayMenu struct {
	text    string
	actions []*mygo.MenuItem
	choices []*mygo.MenuItem
}

func (a *App) newTrayMenu(t trayState) trayMenu {
	item := func(label string, fn func()) *mygo.MenuItem {
		return &mygo.MenuItem{Label: label, Click: func(*mygo.MenuItem, *mygo.Window) { a.apply(fn) }}
	}
	var choices []*mygo.MenuItem
	for _, minutes := range idleChoices {
		it := item(fmt.Sprintf("闲置 %d 分钟", minutes), func() {
			a.setKeep(keepChoice{Mode: keepIdle, Minutes: minutes})
			// MyGo toggles before calling us, even on the already checked item.
			a.updateTray()
		})
		it.Type, it.Checked = mygo.MenuItemCheckbox, minutes == t.idle
		choices = append(choices, it)
	}
	more := item("更多…", func() { a.page = "connection"; a.showWindow() })
	return trayMenu{text: t.text, choices: choices, actions: []*mygo.MenuItem{
		{Label: "留多久", Submenu: append(choices, more)},
		mygo.Separator(),
		item("打开 Colab-yoga", a.showWindow),
		item("打开网页对话", a.openWeb),
		item("续时", a.touch),
		item("释放全部实例…", func() {
			a.page = "dashboard"
			a.showWindow()
			a.askRelease.Set(true)
		}),
		mygo.Separator(),
		item("退出", a.quit),
	}}
}

func (m *trayMenu) snapshot() *mygo.Menu {
	return mygo.NewMenu(append([]*mygo.MenuItem{{Label: m.text, Disabled: true}}, m.actions...))
}

func (a *App) updateTray() {
	if a.tray == nil {
		return
	}
	t := a.trayState()
	for i, it := range a.menu.choices {
		if checked := idleChoices[i] == t.idle; it.IsChecked() != checked {
			it.SetChecked(checked)
		}
	}
	if t.text != a.menu.text {
		a.menu.text = t.text
		a.tray.SetToolTip(a.trayTip(t.text))
		a.tray.SetMenu(a.menu.snapshot())
	}
	if t.held != a.trayHeld || a.dressed.Style != a.trayStyle {
		icon, _ := a.icons()
		if t.held {
			icon = heldIcon(icon)
		}
		if err := a.tray.SetIcon(icon, false); err != nil {
			a.logf("托盘图标没换成：%s", err)
			return
		}
		a.trayHeld, a.trayStyle = t.held, a.dressed.Style
	}
}
