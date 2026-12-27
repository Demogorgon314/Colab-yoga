package main

import (
	"fmt"
	"runtime"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// macOS Menu Bar Extra (NSPopover flyout) styled after Apple Control Center:
// translucent system vibrancy, compact grouped tiles, live GPU/model telemetry,
// one-click wake/grab/open/extend/release, and segmented keep-policy controls.

func (a *App) makeTrayPopover() {
	if runtime.GOOS != "darwin" || a.tray == nil {
		return
	}
	pop := mygo.NewFlyout(mygo.FlyoutOptions{
		Tray:       a.tray,
		Placement:  mygo.PlacementBottom,
		Popover:    true,
		FitContent: true,
		Width:      336,
		MinWidth:   336,
		MaxWidth:   336,
		MinHeight:  160,
		MaxHeight:  620,
		Focusable:  true,
		Hidden:     true,
		Content:    ui.View(a.trayPopoverView),
	})
	if pop == nil {
		return
	}
	pop.OnClose(func(e *mygo.CloseEvent) {
		e.PreventDefault()
		pop.Hide()
	})
	a.trayPop = pop
}

func (a *App) hideTrayPopover() {
	if a.trayPop != nil && a.trayPop.IsVisible() {
		a.trayPop.Hide()
	}
}

func (a *App) toggleTrayPopover() {
	if a.trayPop == nil {
		a.showWindow()
		return
	}
	if a.trayPop.IsVisible() {
		a.trayPop.Hide()
		return
	}
	a.trayPop.Show()
	a.trayPop.Focus()
}

func (a *App) trayPopoverTheme() string {
	if runtime.GOOS == "darwin" && a.tray != nil {
		// NSPopover's translucent material follows the macOS system appearance (Theme.IsDark),
		// NOT tray.Dark() which reflects only the wallpaper tint behind the top menu bar.
		if mygo.Theme.IsDark() {
			return "dark"
		}
		return "light"
	}
	return a.themeName
}

// trayPopoverView renders the native macOS menu bar popover UI.
func (a *App) trayPopoverView() {
	c := ui.Current()
	vibrant := c.Vibrancy()
	ui.Watch(a.follow(a.trayPopoverTheme), func(name, _ string) { c.SetTheme(consoleTheme(name)) })
	c.Root().Style(s.Dynamic(func() s.Attr {
		if vibrant.Get() {
			return s.Background(s.Transparent)
		}
		return s.Background(pal.Bg)
	}))

	popCard := s.Of(
		s.Padding(11, 12), s.Radius(11), s.BorderWidth(1),
		s.Background(pal.Card.Alpha(0.84)),
		s.BorderColor(pal.BorderStrong.Alpha(0.55)),
		s.Gap(8),
	)

	ui.Column().Style(s.Width(s.Fill), s.Padding(12, 12, 10, 12), s.Gap(10)).Children(func() {
		// 1. Header: status dot + title + status badge + CU balance
		ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
			a.dot(a.follow(func() s.Color {
				switch {
				case a.grab != nil || a.waking:
					return pal.Warning
				case a.connected:
					return pal.Success
				case a.acct.Active > 0:
					return pal.Warning
				default:
					return pal.Muted
				}
			}), 8)
			words("Colab-yoga", 14, pal.Text, s.FontWeight(650), s.NoWrap(true))
			a.pill(func() (string, s.Color) {
				switch {
				case a.grab != nil:
					return "抢 " + a.grab.gpu, pal.Warning
				case a.waking:
					return "唤醒 " + a.wakeGPU, pal.Warning
				case a.connected:
					gpu := a.acct.Accel
					if gpu == "" {
						gpu = a.gpu
					}
					return gpu + " · 在线", pal.Success
				case a.acct.Active > 0:
					return "计费未连", pal.Warning
				case a.acct.Known && !a.acct.LoggedIn:
					return "未登录", pal.Muted
				default:
					return "空闲", pal.Text3
				}
			})
			ui.Box().Style(s.Grow(1))
			ui.Show(a.follow(func() bool { return a.acct.Known && a.acct.LoggedIn }), func() {
				words(a.follow(func() string {
					return fmt.Sprintf("%s CU", thousands(a.balance()))
				}), 12, pal.Text2, digits, s.FontWeight(600), s.NoWrap(true))
			})
		})

		// 2. Primary state card (Active / Grabbing / Idle / Signed-out)
		ui.DynamicOn(a.follow(func() int {
			switch {
			case a.acct.Known && !a.acct.LoggedIn:
				return 3
			case a.grab != nil || a.waking:
				return 1
			case a.connected || a.acct.Active > 0:
				return 0
			default:
				return 2
			}
		}), func(mode int) {
			switch mode {
			case 0: // Running / Connected instance
				a.trayPopRunningCard(popCard)
			case 1: // Waking or Grabbing
				a.trayPopWakingCard(popCard)
			case 2: // Idle (no instance)
				a.trayPopIdleCard(popCard)
			default: // Not logged in
				ui.Column().Style(popCard).Children(func() {
					words("尚未绑定 Google 账号", 13, pal.Text, s.FontWeight(600))
					words("打开主窗口完成授权后即可在状态栏一键抢卡与监控。", 12, pal.Text3, s.Pretty(true))
					a.button("打开主窗口登录", button{look: is(ink), do: func() {
						a.hideTrayPopover()
						a.showWindow()
					}}, s.Width(s.Fill), s.Padding(6, 12), s.FontSize(12))
				})
			}
		})

		// 3. Keep-alive quick segmented control (Control Center style)
		ui.Show(a.follow(func() bool { return !a.acct.Known || a.acct.LoggedIn }), func() {
			a.trayPopKeepCard(popCard)
		})

		// 4. Footer actions
		ui.Row().Style(
			s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.BorderStrong.Alpha(0.45)),
			s.Padding(8, 2, 0, 2), s.Align(s.Center), s.Gap(4),
		).Children(func() {
			a.trayPopFooterLink("打开主窗口", func() {
				a.hideTrayPopover()
				a.page = "dashboard"
				a.showWindow()
			})
			words("·", 11, pal.Text3)
			a.trayPopFooterLink("连接设置", func() {
				a.hideTrayPopover()
				a.page = "connection"
				a.showWindow()
			})
			ui.Box().Style(s.Grow(1))
			a.trayPopFooterLink("退出", func() {
				a.hideTrayPopover()
				a.quit()
			})
		})
	})
}

func (a *App) trayPopFooterLink(label string, do func()) {
	ui.ButtonBase().Style(
		s.Padding(3, 7), s.Radius(6), s.Cursor(s.CursorPointer),
		s.Background(pal.Raised.Alpha(0)), s.Hover(s.Background(pal.Hover.Alpha(0.7))),
	).Label(label).OnClick(a.on(do)).Children(func() {
		words(label, 12, pal.Text2, s.NoWrap(true))
	})
}

func (a *App) trayPopRunningCard(cardStyle s.Attr) {
	ui.Column().Style(cardStyle).Children(func() {
		// Model headline + state badge
		ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
			words(a.follow(func() string {
				if id, alias, online := a.servedModel(); online {
					if m := a.modelByID(id); m != nil {
						return m.Name
					}
					if alias != "" {
						return alias
					}
				}
				if a.loadingModel() {
					if a.switching != "" {
						return "正在装载 " + a.modelName(a.switching)
					}
					return "正在装载模型…"
				}
				if !a.connected {
					return "实例计费中，服务端未连接"
				}
				return "实例已就绪，未加载模型"
			}), 13, pal.Text, s.FontWeight(650), s.SingleLine(true), s.Grow(1), s.Shrink(1), s.MinWidth(40))
			a.pill(a.modelState)
		})

		// Compact 3-column hardware & speed telemetry
		ui.Show(a.follow(func() bool { return a.reporting() }), func() {
			ui.Row().Style(s.Gap(8), s.Align(s.Start)).Children(func() {
				// GPU Util / Temp
				a.trayPopMetric("GPU 算力", func() (string, string, s.Color) {
					if !a.reporting() || a.status.GPUUtilPct == nil {
						return "—", "", pal.Text3
					}
					sub := ""
					if a.status.GPUTempC != nil && a.status.GPUPowerW != nil {
						sub = fmt.Sprintf("%.0f°C · %.0fW", *a.status.GPUTempC, *a.status.GPUPowerW)
					} else if a.status.GPUTempC != nil {
						sub = fmt.Sprintf("%.0f°C", *a.status.GPUTempC)
					}
					col := pal.Text
					if *a.status.GPUUtilPct >= 50 {
						col = pal.Success
					}
					return fmt.Sprintf("%.0f%%", *a.status.GPUUtilPct), sub, col
				})
				// VRAM
				a.trayPopMetric("显存", func() (string, string, s.Color) {
					if !a.reporting() || a.status.VRAMTotal <= 0 {
						return "—", "", pal.Text3
					}
					pct := clamp01(a.status.VRAMUsed / a.status.VRAMTotal)
					return fmt.Sprintf("%.1fG", a.status.VRAMUsed), fmt.Sprintf("/ %.0fG · %.0f%%", a.status.VRAMTotal, pct*100), fullness(pct)
				})
				// Speed / ComfyUI state
				a.trayPopMetric("吞吐", func() (string, string, s.Color) {
					if !a.reporting() || a.status.LLM == nil || !a.status.LLM.Online {
						return "—", "未运行", pal.Text3
					}
					l := a.status.LLM
					if a.servedEngine() == "comfyui" {
						if l.SlotsBusy > 0 {
							return "生成中", fmt.Sprintf("%d/%d 槽", l.SlotsBusy, max(1, l.SlotsTotal)), pal.Success
						}
						return "空闲", "ComfyUI", pal.Text2
					}
					if l.DecodeTPS > 0 {
						return fmt.Sprintf("%.0f", l.DecodeTPS), "tok/s", pal.Success
					}
					if l.Phase == "prefill" {
						return "Prefill", "处理提示", pal.Accent
					}
					if l.LastDecodeTPS > 0 {
						return fmt.Sprintf("%.0f", l.LastDecodeTPS), "上次 tok/s", pal.Text2
					}
					return "空闲", fmt.Sprintf("%d/%d 槽", l.SlotsBusy, max(1, l.SlotsTotal)), pal.Text2
				})
			})
		})

		// Primary action buttons
		ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
			a.button(a.follow(func() string {
				if _, _, online := a.servedModel(); online {
					if a.servedEngine() == "comfyui" {
						return "打开 ComfyUI"
					}
					return "打开网页对话"
				}
				if !a.connected {
					return "重新部署"
				}
				return "加载模型"
			}), button{
				look: is(ink),
				do: func() {
					if _, _, online := a.servedModel(); online && a.activeAccessURL() != "" {
						a.hideTrayPopover()
						a.openWeb()
						return
					}
					a.hideTrayPopover()
					a.page = "dashboard"
					a.showWindow()
					if !a.connected {
						a.wake()
					}
				},
			}, s.Grow(1), s.Padding(6, 10), s.FontSize(12))

			a.button("续时", button{
				off: func() string {
					if !a.connected {
						return "服务端未连接"
					}
					return ""
				},
				do: func() { a.touch() },
			}, s.Padding(6, 10), s.FontSize(12))

			a.button("释放", button{
				look: is(danger),
				do: func() {
					a.hideTrayPopover()
					a.page = "dashboard"
					a.showWindow()
					a.askRelease.Set(true)
				},
			}, s.Padding(6, 10), s.FontSize(12))
		})
	})
}

func (a *App) trayPopMetric(label string, read func() (val, sub string, col s.Color)) {
	ui.Column().Style(
		s.Grow(1), s.Shrink(1), s.MinWidth(78), s.Padding(6, 8), s.Radius(8),
		s.Background(pal.Panel.Alpha(0.75)), s.Gap(2),
	).Children(func() {
		words(label, 10, pal.Text3, s.NoWrap(true))
		words(a.follow(func() string { v, _, _ := read(); return v }), 14, a.follow(func() s.Color { _, _, c := read(); return c }), digits, s.FontWeight(650), s.SingleLine(true))
		words(a.follow(func() string { _, sb, _ := read(); return sb }), 10, pal.Text3, digits, s.SingleLine(true))
	})
}

func (a *App) trayPopWakingCard(cardStyle s.Attr) {
	ui.Column().Style(cardStyle).Children(func() {
		words(a.follow(func() string {
			if a.grab != nil {
				return a.grab.grabTitle()
			}
			return "正在唤醒 " + a.wakeGPU
		}), 13, pal.Text, s.FontWeight(650))
		words(a.timed(func() string {
			if a.grab != nil {
				return a.grab.grabLine(a.now())
			}
			if a.wakeLine != "" {
				return a.wakeLine
			}
			return "正在部署云端服务…"
		}), 12, pal.Text2, s.Pretty(true))
		ui.Show(a.follow(func() bool { return a.wakeLoadModel != "" }), func() {
			words(a.follow(func() string {
				return "抢到后自动加载：" + a.modelName(a.wakeLoadModel)
			}), 11, pal.Accent, s.FontWeight(600), s.SingleLine(true))
		})
		ui.Row().Style(s.Gap(6)).Children(func() {
			ui.Show(a.follow(func() bool { return a.grab != nil }), func() {
				a.stopGrabButton(s.Grow(1), s.Padding(6, 10), s.FontSize(12))
			})
			a.button("查看详情", button{do: func() {
				a.hideTrayPopover()
				a.page = "dashboard"
				a.showWindow()
			}}, s.Grow(1), s.Padding(6, 10), s.FontSize(12))
		})
	})
}

func (a *App) trayPopIdleCard(cardStyle s.Attr) {
	ui.Column().Style(cardStyle).Children(func() {
		words("当前无运行实例 · 不计费", 13, pal.Text, s.FontWeight(600))
		// Compact GPU selector row
		ui.Row().Style(s.Gap(4), s.Width(s.Fill)).Children(func() {
			for _, g := range gpuChoices {
				gpu := g
				active := a.follow(func() bool { return a.gpu == gpu })
				ui.ButtonBase().Style(
					s.Grow(1), s.Padding(4, 0), s.Radius(7), s.BorderWidth(1),
					s.Justify(s.Center), s.Align(s.Center), s.Cursor(s.CursorPointer),
					s.Background(pal.Panel.Alpha(0.75)), s.BorderColor(pal.Border),
					s.Hover(s.Background(pal.Hover)),
					s.When(active, s.Background(pal.Accent), s.BorderColor(pal.Accent)),
				).Label("选择 " + gpu).OnClick(a.on(func() { a.setGPU(gpu) })).Children(func() {
					words(gpu, 11, pal.Text2, s.FontWeight(600), s.NoWrap(true),
						s.When(active, s.TextColor(pal.AccentText)))
				})
			}
		})
		ui.Row().Style(s.Gap(6)).Children(func() {
			a.button(a.follow(func() string { return "唤醒 " + a.gpu }), button{
				look: is(ink),
				off:  a.wakeOff,
				do: func() {
					a.wake()
				},
			}, s.Grow(1), s.Padding(6, 10), s.FontSize(12))
			a.button(a.follow(func() string { return "抢 " + a.gpu }), button{
				off: a.grabOff,
				do: func() {
					a.startGrab()
				},
			}, s.Grow(1), s.Padding(6, 10), s.FontSize(12))
		})
	})
}

func (a *App) trayPopKeepCard(cardStyle s.Attr) {
	ui.Column().Style(cardStyle).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
			words("留多久", 12, pal.Text2, s.FontWeight(600), s.NoWrap(true))
			words(a.timed(func() string {
				if a.acct.Active > 0 {
					rate, _, _ := a.burnRate(a.now())
					if rate > 0 {
						return fmt.Sprintf("%.1f CU/h · %s", rate, a.trayKeepShort())
					}
				}
				return a.trayKeepShort()
			}), 11, pal.Text3, digits, s.SingleLine(true), s.Grow(1), s.TextAlign(s.End))
		})
		ui.Row().Style(s.Gap(4), s.Width(s.Fill)).Children(func() {
			for _, mins := range idleChoices {
				m := mins
				active := a.follow(func() bool {
					c := a.kept()
					return c.Mode == keepIdle && c.Minutes == m
				})
				a.trayPopSeg(fmt.Sprintf("%dm", m), fmt.Sprintf("闲置 %d 分钟", m), active, func() {
					a.setKeep(keepChoice{Mode: keepIdle, Minutes: m})
				})
			}
			held := a.follow(func() bool { return a.kept().Mode == keepHold })
			a.trayPopSeg("常驻", "一直留着", held, func() {
				a.setKeep(keepChoice{Mode: keepHold})
			})
			customActive := a.follow(func() bool {
				c := a.kept()
				if c.Mode == keepUntil {
					return true
				}
				if c.Mode == keepIdle {
					for _, m := range idleChoices {
						if c.Minutes == m {
							return false
						}
					}
					return c.Minutes > 0
				}
				return false
			})
			customLabel := a.follow(func() string {
				c := a.kept()
				if c.Mode == keepIdle && c.Minutes > 0 {
					for _, m := range idleChoices {
						if c.Minutes == m {
							return "更多…"
						}
					}
					return fmt.Sprintf("%dm", c.Minutes)
				}
				if c.Mode == keepUntil {
					return c.Until.Format("15:04")
				}
				return "更多…"
			})
			a.trayPopSegDyn(customLabel, "打开留多久设置", customActive, func() {
				a.hideTrayPopover()
				a.page = "connection"
				a.showWindow()
			})
		})
	})
}

func (a *App) trayPopSeg(label, a11y string, active func() bool, do func()) {
	a.trayPopSegDyn(is(label), a11y, active, do)
}

func (a *App) trayPopSegDyn(label func() string, a11y string, active func() bool, do func()) {
	ui.ButtonBase().Style(
		s.Grow(1), s.Padding(4, 0), s.Radius(7), s.BorderWidth(1),
		s.Justify(s.Center), s.Align(s.Center), s.Cursor(s.CursorPointer),
		s.Background(pal.Panel.Alpha(0.75)), s.BorderColor(pal.Border),
		s.Hover(s.Background(pal.Hover)),
		s.When(active, s.Background(pal.Ink), s.BorderColor(pal.Ink)),
	).Label(a11y).OnClick(a.on(do)).Children(func() {
		words(label, 11, pal.Text2, s.FontWeight(600), s.NoWrap(true),
			s.When(active, s.TextColor(pal.InkText)))
	})
}

func (a *App) trayKeepShort() string {
	c := a.kept()
	switch c.Mode {
	case keepHold:
		return "一直留着"
	case keepUntil:
		return "留到 " + c.Until.Format("15:04")
	default:
		if a.reporting() && a.status.IdleTimeoutMin > 0 && a.status.IdleRemaining >= 0 {
			rem := int(a.idleRemainingAt(a.now()) / 60)
			if rem < 1 {
				rem = 1
			}
			return fmt.Sprintf("闲置 %d 分后释放", rem)
		}
		return fmt.Sprintf("闲置 %d 分", c.Minutes)
	}
}

// trayTitle is the compact monospaced status shown beside the macOS monochrome template icon.
// Empty when idle so the menu bar stays quiet like native Apple items.
func (a *App) trayTitle() string {
	switch {
	case a.grab != nil:
		return "抢 " + a.grab.gpu
	case a.waking:
		return "唤醒 " + a.wakeGPU
	case a.acct.Active > 0 || a.connected:
		gpu := strings.TrimSpace(a.acct.Accel)
		if gpu == "" {
			gpu = a.gpu
		}
		if a.reporting() && a.status.GPUUtilPct != nil && *a.status.GPUUtilPct >= 5 {
			return fmt.Sprintf("%s %.0f%%", gpu, *a.status.GPUUtilPct)
		}
		if a.kept().Mode == keepHold {
			return gpu + " · 常驻"
		}
		return gpu
	default:
		return ""
	}
}
