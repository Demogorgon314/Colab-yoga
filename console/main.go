// Command console is Colab-yoga, a management console for a Colab GPU that serves the
// owner's LLMs to the web UI, Magpie and MCP: what it costs, which model runs, and
// whether each way in works. It lives in the tray; the window is opened on demand.
package main

import (
	_ "embed"
	"log"
	"os"
	"runtime"
	"runtime/debug"
	"slices"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

//go:embed resources/tray.png
var trayIcon []byte

//go:embed resources/tray_template.png
var trayTemplateIcon []byte

//go:embed resources/tray_template_held.png
var trayTemplateHeldIcon []byte

func userHome() (string, error) { return os.UserHomeDir() }

func main() {
	// A second launch (desktop shortcut, Start menu) shows the running window instead.
	if !mygo.App.RequestSingleInstanceLock() {
		return
	}
	if slices.Contains(os.Args[1:], hotswapFlag) {
		return // nothing was running to hand off
	}
	app := newApp(findPaths())
	app.live = true
	app.setVersion(mygo.App.Version())
	writeInstallAnchor(app.paths) // only the real start: tests build Paths of their own
	mygo.App.OnSecondInstance(func(args []string, _ string) {
		if slices.Contains(args, hotswapFlag) {
			app.writeHotswap()
			app.leave()
			return
		}
		if slices.Contains(args, backgroundFlag) { // the keeper has a reminder, and here is who shows it
			go app.ensureKeeper()
			return
		}
		app.showWindow()
	})
	mygo.App.OnActivate(func(bool) { app.showWindow() })
	// Registering a listener keeps the app running in the tray when the window closes.
	mygo.App.OnWindowAllClosed(func() {})
	mygo.App.WhenReady(func() {
		app.makeAppMenu()
		app.makeTray()
		if !slices.Contains(os.Args, backgroundFlag) {
			app.showWindow()
		}
		go app.run()
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

func (a *App) makeAppMenu() {
	if runtime.GOOS != "darwin" {
		return
	}
	act := func(label, accel string, fn func()) *mygo.MenuItem {
		return &mygo.MenuItem{Label: label, Accelerator: accel, Click: func(*mygo.MenuItem, *mygo.Window) {
			a.showWindow()
			a.apply(fn)
		}}
	}
	mygo.App.SetMenu(mygo.NewMenu([]*mygo.MenuItem{
		{Role: mygo.RoleAppMenu},
		{Role: mygo.RoleEditMenu},
		{
			Label: "视图",
			Submenu: []*mygo.MenuItem{
				act("仪表盘", "CmdOrCtrl+1", func() { a.page = "dashboard" }),
				act("连接与设置", "CmdOrCtrl+2", func() { a.page = "connection" }),
				mygo.Separator(),
				act("显示/隐藏运行日志", "CmdOrCtrl+L", func() {
					a.logsOpen = !a.logsOpen
					a.logsAlert = false
				}),
				act("刷新状态", "CmdOrCtrl+R", func() {
					a.requestAccount()
					a.say("正在刷新状态…", nil)
				}),
				mygo.Separator(),
				act("切换深色 / 浅色外观", "CmdOrCtrl+Shift+T", func() {
					if a.themeName == "light" {
						a.setTheme("dark")
					} else {
						a.setTheme("light")
					}
				}),
			},
		},
		{
			Label: "会话",
			Submenu: []*mygo.MenuItem{
				act("打开网页对话", "CmdOrCtrl+O", func() {
					if _, _, online := a.servedModel(); online && a.activeAccessURL() != "" {
						a.openWeb()
					}
				}),
				act("续时（重置闲置倒计时）", "CmdOrCtrl+K", func() {
					if a.connected {
						a.touch()
					}
				}),
			},
		},
		{Role: mygo.RoleWindowMenu},
	}))
}

func (a *App) makeTray() {
	state := a.trayState()
	a.menu = a.newTrayMenu(state)
	opts := mygo.TrayOptions{
		ID:      "colab-yoga",
		Icon:    trayIcon,
		ToolTip: a.trayTip(state.text),
		Menu:    a.menu.snapshot(),
	}
	if runtime.GOOS == "darwin" {
		// Native macOS menu bar extra: monochrome template icon (single or dual-line Retina) + NSPopover flyout.
		// Leave Menu nil so clicks reach OnClick instead of opening a legacy NSMenu.
		opts.Icon = trayTemplateIcon
		opts.IconIsTemplate = true
		opts.MonospacedTitle = true
		opts.Removable = true
		opts.Title = ""
		opts.Menu = nil
	}
	t, err := mygo.NewTray(opts)
	if err != nil {
		log.Printf("tray: %v", err)
		return
	}
	a.tray = t
	a.trayTitleNow = ""
	if runtime.GOOS == "darwin" {
		_ = t.SetIconSize(trayTemplateIcon, true, 18, 18)
		a.makeTrayPopover()
		t.OnClick(a.toggleTrayPopover)
		t.OnRightClick(a.toggleTrayPopover)
		t.OnAppearanceChange(func() { a.apply(func() {}) })
		mygo.Theme.OnUpdated(func() { a.apply(func() {}) })
	} else {
		t.OnClick(a.showWindow)
	}
	// Windows keeps an icon after its owner exits unless it is removed while
	// the native event loop is still running.
	mygo.App.OnWillQuit(func(*mygo.QuitEvent) {
		if a.trayPop != nil {
			a.trayPop.Destroy()
			a.trayPop = nil
		}
		t.Destroy()
		a.tray = nil
	})
	a.updateTray()
}

// showWindow focuses the window, creating it if the tray was all that showed.
func (a *App) showWindow() {
	if a.win != nil {
		a.win.Show()
		a.win.Focus()
		return
	}
	bg := "#1F1E1D"
	if a.themeName == "light" {
		bg = "#FAF9F5"
	}
	// A fixed 1440x900 overflowed a 1440x900 laptop screen (the taskbar takes part of
	// it): fit the restored size to the work area, open maximized the first time, and
	// let StateKey bring back whatever the user left it at on later launches.
	w, h := 1440, 900
	if wa := mygo.Screen.PrimaryDisplay().WorkArea; wa.Width > 0 && wa.Height > 0 {
		w, h = min(w, wa.Width-64), min(h, wa.Height-48)
	}
	opts := mygo.WindowOptions{
		Title:           "Colab-yoga",
		Width:           w,
		Height:          h,
		MinWidth:        min(1000, w),
		MinHeight:       min(640, h),
		Maximized:       true,
		StateKey:        "main",
		BackgroundColor: bg,
		Content:         ui.View(a.view),
	}
	if runtime.GOOS == "darwin" {
		opts.TitleBarStyle = mygo.TitleBarHiddenInset
		opts.TrafficLightPosition = &mygo.Point{X: 16, Y: 22}
	}
	win := mygo.NewWindow(opts)
	a.win = win
	// Closing destroys the window, which gives its renderer's memory back; App and the
	// background loop stay, slowed down, and the tray brings the window back.
	win.OnClosed(func() {
		if a.win == win {
			a.win = nil
		}
		a.trayHintOnce()
		// Once the renderer's buffers are gone, hand the freed heap back and let Windows
		// trim the working set, so the tray-only process stays small.
		go func() {
			time.Sleep(3 * time.Second)
			debug.FreeOSMemory()
			trimWorkingSet()
		}()
	})
}

func (a *App) trayHintOnce() {
	if num(a.set.Load(), "consoleTrayHintShown", 0) > 0 {
		return
	}
	_ = a.set.Set(map[string]any{"consoleTrayHintShown": 1})
	go func() {
		n := mygo.NewNotification(mygo.NotificationOptions{
			Title: "Colab-yoga 还在托盘里",
			Body:  "关窗口不影响 GPU：后台保活照常运行，快自动释放时会提醒你。点托盘图标重新打开，右键可退出。",
		})
		_ = n.Show()
	}()
}
