package main

import (
	"runtime"

	"github.com/egoist/mygo/ui"
)

// Palette follows macOS / Apple HIG system colors: crisp neutral surfaces, hairline
// separators, and System Blue as the primary action tint in both dark and light modes.
type Palette struct {
	Dark                                  bool
	Bg, Panel, Card, Raised, Hover        ui.Color
	Border, BorderStrong                  ui.Color
	Text, Text2, Text3                    ui.Color
	Accent, AccentHover, AccentText       ui.Color
	Ink, InkHover, InkText                ui.Color // primary action buttons (Apple System Blue)
	Success, Warning, Danger, Info, Muted ui.Color
	Off                                   ui.Color // the label of a control that cannot be used now
	ChartVRAM, ChartRAM, ChartDisk        ui.Color
}

var (
	fontSerif = platformFont(
		"SF Pro Display, -apple-system, PingFang SC, Helvetica Neue",
		"Segoe UI Variable Display, Segoe UI, Noto Sans SC, Microsoft YaHei UI",
	)
	fontSans = platformFont(
		"SF Pro Text, -apple-system, PingFang SC, Helvetica Neue",
		"Segoe UI Variable Text, Segoe UI, Noto Sans SC, Microsoft YaHei UI",
	)
	fontMono = platformFont(
		"SF Mono, Menlo, PingFang SC, monospace",
		"Cascadia Mono, Consolas, Noto Sans SC, monospace",
	)
)

func platformFont(darwin, other string) string {
	if runtime.GOOS == "darwin" {
		return darwin
	}
	return other
}

var darkPalette = Palette{
	Dark: true,
	Bg:   ui.Hex("#1C1C1E"), Panel: ui.Hex("#171719"), Card: ui.Hex("#252528"),
	Raised: ui.Hex("#323236"), Hover: ui.Hex("#3E3E42"),
	Border: ui.Hex("#323236"), BorderStrong: ui.Hex("#48484D"),
	Text: ui.Hex("#F5F5F7"), Text2: ui.Hex("#AEAEB2"), Text3: ui.Hex("#8E8E93"),
	Accent: ui.Hex("#0A84FF"), AccentHover: ui.Hex("#409CFF"), AccentText: ui.Hex("#FFFFFF"),
	Ink: ui.Hex("#0A84FF"), InkHover: ui.Hex("#409CFF"), InkText: ui.Hex("#FFFFFF"),
	Success: ui.Hex("#30D158"), Warning: ui.Hex("#FF9F0A"), Danger: ui.Hex("#FF453A"),
	Info: ui.Hex("#64D2FF"), Muted: ui.Hex("#636366"),
	Off:       ui.Hex("#6E6E73"),
	ChartVRAM: ui.Hex("#0A84FF"), ChartRAM: ui.Hex("#5E5CE6"), ChartDisk: ui.Hex("#30D158"),
}

var lightPalette = Palette{
	Bg: ui.Hex("#F5F5F7"), Panel: ui.Hex("#ECECF0"), Card: ui.Hex("#FFFFFF"),
	Raised: ui.Hex("#EFEFF4"), Hover: ui.Hex("#E5E5EA"),
	Border: ui.Hex("#E5E5EA"), BorderStrong: ui.Hex("#D1D1D6"),
	Text: ui.Hex("#1D1D1F"), Text2: ui.Hex("#48484A"), Text3: ui.Hex("#86868B"),
	Accent: ui.Hex("#007AFF"), AccentHover: ui.Hex("#0066D6"), AccentText: ui.Hex("#FFFFFF"),
	Ink: ui.Hex("#007AFF"), InkHover: ui.Hex("#0066D6"), InkText: ui.Hex("#FFFFFF"),
	Success: ui.Hex("#248A3D"), Warning: ui.Hex("#C96A00"), Danger: ui.Hex("#D70015"),
	Info: ui.Hex("#007AFF"), Muted: ui.Hex("#AEAEB2"),
	Off:       ui.Hex("#8E8E93"),
	ChartVRAM: ui.Hex("#007AFF"), ChartRAM: ui.Hex("#5856D6"), ChartDisk: ui.Hex("#248A3D"),
}

func (a *App) pal() Palette {
	if a.themeName == "light" {
		return lightPalette
	}
	return darkPalette
}

// applyTheme makes MyGo's own widgets (inputs, selects, dialogs, scroll bars) match.
func applyTheme(c *ui.Context, p Palette) {
	var t ui.Theme
	if p.Dark {
		t = *ui.DarkTheme()
	} else {
		t = *ui.LightTheme()
	}
	t.Background, t.Surface, t.SurfaceHover, t.SurfacePressed = p.Bg, p.Raised, p.Hover, p.BorderStrong
	t.Border, t.Text, t.TextMuted = p.BorderStrong, p.Text, p.Text3
	t.Accent, t.AccentHover, t.AccentPressed, t.AccentText = p.Accent, p.AccentHover, p.AccentHover, p.AccentText
	t.InactiveAccent = p.Accent
	t.Danger, t.Warning, t.Success = p.Danger, p.Warning, p.Success
	t.Focus = p.Accent
	t.Selection = p.Accent.Alpha(0.32)
	t.Inverse, t.InverseText = p.Ink, p.InkText
	t.Scrollbar = p.BorderStrong
	t.Radius = 8
	t.FontSize = 13
	t.Font = fontSans
	c.SetTheme(&t)
}
