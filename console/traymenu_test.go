package main

import (
	"bytes"
	"image/png"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func TestTrayStatusAndReleaseChoices(t *testing.T) {
	a := fakeApp(t)
	now := a.now()
	a.now = func() time.Time { return now }
	first := a.trayState()
	if first.text != "计费中 10.05 CU/h · 闲置 26 分钟后释放" || first.idle != 30 {
		t.Fatalf("billing: %+v", first)
	}
	now = now.Add(59 * time.Second)
	if a.trayState() != first {
		t.Fatal("tray changed before the next minute")
	}
	now = now.Add(time.Second)
	if got := a.trayState().text; got != "计费中 10.05 CU/h · 闲置 25 分钟后释放" {
		t.Fatal(got)
	}
	a.keep.Machines[a.machine()] = keepChoice{Mode: keepHold}
	if got := a.trayState(); got.text != "计费中 10.05 CU/h · 一直留着" || got.idle != 0 || !got.held {
		t.Fatal(got)
	}
	a.keep.Machines[a.machine()] = keepChoice{Mode: keepUntil, Until: time.Date(2026, 12, 24, 23, 30, 0, 0, time.Local)}
	if got := a.trayState().text; got != "计费中 10.05 CU/h · 留到 23:30" {
		t.Fatal(got)
	}

	stateIdle(a)
	idle := a.trayState()
	if idle.text != "不在计费 · 余额 2,795.70 CU" || a.trayTip(idle.text) != a.name()+" · "+idle.text {
		t.Fatal(idle)
	}
	m := a.newTrayMenu(idle)
	items := m.snapshot().Items()
	if !items[0].Disabled || items[0].Label != idle.text || items[1].Label != "留多久" {
		t.Fatal("missing disabled status or keep submenu")
	}
	sub := items[1].Submenu
	if len(sub) != 4 {
		t.Fatalf("%d choices", len(sub))
	}
	for i, want := range []string{"闲置 15 分钟", "闲置 30 分钟", "闲置 60 分钟", "更多…"} {
		if sub[i].Label != want || sub[i].Checked != (i == 1) || i < 3 && sub[i].Type != mygo.MenuItemCheckbox {
			t.Errorf("item %d: %+v", i, sub[i])
		}
	}
	sub[0].Click(sub[0], nil)
	if a.keep.Next.Minutes != 15 || a.trayState().idle != 15 || a.releasing {
		t.Fatal("tray choice must apply to the next machine")
	}
	a.acct.LoggedIn = false
	if got := a.trayState().text; got != "未绑定 Google 账号" {
		t.Fatal(got)
	}
	a.acct.LoggedIn = true
	a.wake()
	if got := a.trayState().text; got != "正在唤醒 G4" {
		t.Fatal(got)
	}
	stateGrabbing(a)
	if got := a.trayState().text; got != "正在抢 G4" {
		t.Fatal(got)
	}
}

func TestMacOSTrayTitleTemplateIconsAndPopover(t *testing.T) {
	// Embedded monochrome template icons must decode cleanly at 36x36 (@2x 18pt).
	for name, data := range map[string][]byte{"normal": trayTemplateIcon, "held": trayTemplateHeldIcon} {
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("tray template %s decode failed: %v", name, err)
		}
		if b := img.Bounds(); b.Dx() != 36 || b.Dy() != 36 {
			t.Errorf("tray template %s size = %dx%d, want 36x36", name, b.Dx(), b.Dy())
		}
	}

	a := fakeApp(t)
	g := 84.0
	a.status.GPUUtilPct = &g
	if got := a.trayTitle(); got != "G4 84%" {
		t.Errorf("active trayTitle = %q, want G4 84%%", got)
	}
	a.status.GPUUtilPct = nil
	a.keep.Machines[a.machine()] = keepChoice{Mode: keepHold}
	if got := a.trayTitle(); got != "G4 · 常驻" {
		t.Errorf("held trayTitle = %q, want G4 · 常驻", got)
	}

	// Render popover in active state and test quick keep switching
	pop := ui.NewTesterWith(a.trayPopoverView, 336, 420, ui.TesterOptions{Dark: false, Now: a.now()})
	pop.Frame()
	if !pop.HasText("Colab-yoga") || !pop.HasText("G4 · 在线") || !pop.HasText("留多久") {
		t.Fatalf("active popover missing expected content: %q", pop.Texts())
	}
	if err := pop.Click("闲置 60 分钟"); err != nil {
		t.Fatalf("quick keep button click failed: %v", err)
	}
	pop.Frame()
	if c := a.kept(); c.Mode != keepIdle || c.Minutes != 60 {
		t.Errorf("quick keep did not update choice: %+v", c)
	}

	// Idle state: tray title stays quiet (""), popover offers quick GPU wake/grab
	stateIdle(a)
	a.rev.Set(a.rev.Peek() + 1)
	pop.Frame()
	if got := a.trayTitle(); got != "" {
		t.Errorf("idle trayTitle should be empty, got %q", got)
	}
	if !pop.HasText("当前无运行实例 · 不计费") || !pop.HasText("抢 G4") {
		t.Fatalf("idle popover missing quick wake/grab controls: %q", pop.Texts())
	}
	if err := pop.Click("抢 G4"); err != nil {
		t.Fatalf("idle popover grab click failed: %v", err)
	}
	pop.Frame()
	if !a.waking || a.grab == nil || a.trayTitle() != "抢 G4" {
		t.Fatalf("popover grab did not start: waking=%v grab=%v title=%q", a.waking, a.grab, a.trayTitle())
	}
}

func TestDualLineTrayTemplateAndSettingsCard(t *testing.T) {
	a := fakeApp(t)
	g := 92.0
	a.status.GPUUtilPct = &g
	a.status.LLM.DecodeTPS = 295.4
	mode, top, bottom := a.trayLines()
	if mode != trayModeDual || top != "295 t/s" || bottom != "10.1 CU/h" {
		t.Fatalf("default dual trayLines = (%q, %q, %q), want (dual, 295 t/s, 10.1 CU/h)", mode, top, bottom)
	}
	pngBytes, wPt := renderDualTrayTemplate(top, bottom, false)
	img, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		t.Fatalf("dual tray png decode failed: %v", err)
	}
	if b := img.Bounds(); b.Dx() != wPt*2 || b.Dy() != 44 {
		t.Fatalf("dual tray png size = %dx%d, want %dx44 (@2x)", b.Dx(), b.Dy(), wPt*2)
	}

	// Changing settings in connection page persists and updates trayLines immediately
	a.setTrayDisplay(trayModeDual, "gpu", "vram", true)
	reloaded := newApp(a.paths)
	if reloaded.trayMode != trayModeDual || reloaded.trayTop != "gpu" || reloaded.trayBottom != "vram" {
		t.Fatalf("persisted tray settings mismatch: %q %q %q", reloaded.trayMode, reloaded.trayTop, reloaded.trayBottom)
	}
	_, top2, bot2 := a.trayLines()
	if top2 != "GPU 92%" || bot2 != "52/96G" {
		t.Errorf("custom gpu/vram trayLines = (%q, %q), want (GPU 92%%, 52/96G)", top2, bot2)
	}

	// Render connection page with the new trayDisplayCard to verify no untracked signals
	a.page = "connection"
	tt := show(t, a, 1200, 1400)
	if !tt.HasText("状态栏显示") || !tt.HasText("第一行（上）") || !tt.HasText("第二行（下）") {
		t.Fatalf("connection page missing trayDisplayCard: %q", tt.Texts())
	}
}
