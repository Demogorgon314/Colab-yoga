package main

import (
	"fmt"
	"math"
	"runtime"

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
	case a.grab != nil:
		t.text = "正在抢 " + a.grab.gpu
	case a.waking:
		t.text = "正在唤醒 " + a.wakeGPU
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
		t.text = fmt.Sprintf("计费中 %.2f CU/h · %s", rate, release)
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
	if runtime.GOOS == "darwin" {
		if t.text != a.menu.text {
			a.menu.text = t.text
			a.tray.SetToolTip(a.trayTip(t.text))
		}
		mode, top, bottom := a.trayLines()
		key := fmt.Sprintf("%s|%s|%s|%v", mode, top, bottom, t.held)
		if key != a.trayRenderKey {
			a.trayRenderKey = key
			a.trayHeld = t.held
			switch mode {
			case trayModeDual:
				if a.trayTitleNow != "" {
					a.trayTitleNow = ""
					a.tray.SetTitle("")
				}
				pngBytes, wPt := renderDualTrayTemplate(top, bottom, t.held)
				if err := a.tray.SetIconSize(pngBytes, true, wPt, 22); err != nil {
					a.logf("托盘双行图标更新失败：%s", err)
				}
			case trayModeSingle:
				icon := trayTemplateIcon
				if t.held {
					icon = trayTemplateHeldIcon
				}
				_ = a.tray.SetIconSize(icon, true, 18, 18)
				if top != a.trayTitleNow {
					a.trayTitleNow = top
					a.tray.SetTitle(top)
				}
			default:
				icon := trayTemplateIcon
				if t.held {
					icon = trayTemplateHeldIcon
				}
				_ = a.tray.SetIconSize(icon, true, 18, 18)
				if a.trayTitleNow != "" {
					a.trayTitleNow = ""
					a.tray.SetTitle("")
				}
			}
		}
		return
	}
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
	if t.held != a.trayHeld {
		icon := trayIcon
		if t.held {
			icon = heldIcon(trayIcon)
		}
		if err := a.tray.SetIcon(icon, false); err != nil {
			a.logf("托盘图标没换成：%s", err)
		}
		a.trayHeld = t.held
	}
}
