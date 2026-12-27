package main

import (
	"bytes"
	"fmt"
	"image/png"
	"math"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	trayModeDual   = "dual"
	trayModeSingle = "single"
	trayModeIcon   = "icon"
)

type trayMetricOption struct {
	ID, Label string
}

var trayMetricOptions = []trayMetricOption{
	{"tps", "推理 tok/s"},
	{"rate", "扣费 CU/h"},
	{"gpu", "GPU 算力"},
	{"vram", "显存占用"},
	{"balance", "账户余额"},
	{"idle", "剩余时间"},
}

func validTrayMode(mode string) string {
	switch mode {
	case trayModeDual, trayModeSingle, trayModeIcon:
		return mode
	default:
		return trayModeDual
	}
}

func validTrayMetric(metric, fallback string) string {
	for _, opt := range trayMetricOptions {
		if opt.ID == metric {
			return metric
		}
	}
	return fallback
}

func (a *App) setTrayDisplay(mode, top, bottom string, hideIdle bool) {
	a.trayMode = validTrayMode(mode)
	a.trayTop = validTrayMetric(top, "tps")
	a.trayBottom = validTrayMetric(bottom, "rate")
	a.trayHideIdle = hideIdle
	_ = a.set.Set(map[string]any{
		"trayDisplayMode":  a.trayMode,
		"trayLineTop":      a.trayTop,
		"trayLineBottom":   a.trayBottom,
		"trayHideWhenIdle": a.trayHideIdle,
	})
	a.trayRenderKey = ""
	a.updateTray()
}

// trayMetricText returns the compact macOS menu bar string for one metric.
func (a *App) trayMetricText(metric string) string {
	switch metric {
	case "tps":
		if a.reporting() && a.status.LLM != nil && a.status.LLM.Online {
			l := a.status.LLM
			if a.servedEngine() == "comfyui" {
				if l.SlotsBusy > 0 {
					return "生成中"
				}
				return "空闲"
			}
			if l.DecodeTPS > 0 {
				if l.DecodeTPS >= 100 {
					return fmt.Sprintf("%.0f t/s", l.DecodeTPS)
				}
				return fmt.Sprintf("%.1f t/s", l.DecodeTPS)
			}
			if l.Phase == "prefill" {
				return "Prefill"
			}
			if l.LastDecodeTPS > 0 {
				return fmt.Sprintf("%.0f t/s", l.LastDecodeTPS)
			}
			return "0 t/s"
		}
		if a.loadingModel() {
			return "加载中"
		}
		return "— t/s"

	case "rate":
		if a.acct.Active > 0 {
			rate, _, _ := a.burnRate(a.now())
			return fmt.Sprintf("%.1f CU/h", rate)
		}
		return "0 CU/h"

	case "gpu":
		gpu := strings.TrimSpace(a.acct.Accel)
		if gpu == "" {
			gpu = a.gpu
		}
		if a.reporting() && a.status.GPUUtilPct != nil {
			return fmt.Sprintf("GPU %.0f%%", *a.status.GPUUtilPct)
		}
		if a.acct.Active > 0 {
			return gpu
		}
		return "GPU —"

	case "vram":
		if a.reporting() && a.status.VRAMTotal > 0 {
			return fmt.Sprintf("%.0f/%.0fG", a.status.VRAMUsed, a.status.VRAMTotal)
		}
		return "— G"

	case "balance":
		if a.acct.Known && a.acct.LoggedIn {
			bal := a.balance()
			if bal >= 1000 {
				return fmt.Sprintf("%.0f CU", bal)
			}
			return fmt.Sprintf("%.1f CU", bal)
		}
		return "— CU"

	case "idle":
		if a.acct.Active == 0 && !a.connected {
			return "空闲"
		}
		c := a.kept()
		switch c.Mode {
		case keepHold:
			return "常驻"
		case keepUntil:
			return c.Until.Format("15:04")
		default:
			if a.reporting() && a.status.IdleTimeoutMin > 0 && a.status.IdleRemaining >= 0 {
				rem := int(math.Ceil(a.idleRemainingAt(a.now()) / 60))
				if rem < 0 {
					rem = 0
				}
				return fmt.Sprintf("剩 %dm", rem)
			}
			return fmt.Sprintf("%dm", c.Minutes)
		}
	}
	return ""
}

// trayLines returns what the macOS menu bar should show beside the icon:
// mode ("icon" | "single" | "dual") and up to two compact lines.
func (a *App) trayLines() (mode, top, bottom string) {
	m := validTrayMode(a.trayMode)
	if m == trayModeIcon {
		return trayModeIcon, "", ""
	}
	active := a.grab != nil || a.waking || a.acct.Active > 0 || a.connected
	if !active && a.trayHideIdle {
		return trayModeIcon, "", ""
	}
	// While grabbing or waking, show concise grab/wake status immediately.
	if a.grab != nil {
		if m == trayModeDual {
			sub := "申请中"
			if a.grab.tries > 0 {
				sub = fmt.Sprintf("第 %d 次", a.grab.tries)
			}
			return trayModeDual, "抢 " + a.grab.gpu, sub
		}
		return trayModeSingle, "抢 " + a.grab.gpu, ""
	}
	if a.waking {
		if m == trayModeDual {
			return trayModeDual, "唤醒 " + a.wakeGPU, "部署中"
		}
		return trayModeSingle, "唤醒 " + a.wakeGPU, ""
	}
	if m == trayModeSingle {
		return trayModeSingle, a.trayMetricText(a.trayTop), ""
	}
	return trayModeDual, a.trayMetricText(a.trayTop), a.trayMetricText(a.trayBottom)
}

func trayArc(cx, cy, r, a0, a1 float32) *ui.Path {
	const steps = 64
	path := new(ui.Path)
	for i := 0; i <= steps; i++ {
		a := float64(a0+(a1-a0)*float32(i)/steps) * math.Pi / 180
		x, y := cx+r*float32(math.Cos(a)), cy+r*float32(math.Sin(a))
		if i == 0 {
			path.MoveTo(x, y)
		} else {
			path.LineTo(x, y)
		}
	}
	return path
}

// renderDualTrayTemplate renders a crisp Retina @2x monochrome template PNG (widthPt × 22pt)
// showing the SF-Symbols-style CO glyph on the left and two stacked right-aligned monospaced
// metric rows on the right, matching iStat Menus / macOS network speed indicators.
func renderDualTrayTemplate(top, bottom string, held bool) ([]byte, int) {
	const (
		heightPt = 22
		iconW    = 19
		gap      = 4
		textW    = 56 // fixed width keeps menu bar items rock-steady as digits change
		padR     = 2
		widthPt  = iconW + gap + textW + padR
	)
	black := s.Hex("#000000")
	lineAttr := s.Of(s.Font(fontSans), s.FontSize(9.5), s.FontWeight(600), s.FontFeatures("tnum"))

	img := ui.Render(func() {
		c := ui.Current()
		t := *ui.LightTheme()
		t.Background = s.Transparent
		c.SetTheme(&t)
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Draw(func(p *ui.Painter, r ui.Rect) {
			// Left: interlocking CO glyph scaled cleanly into 18×18 centered vertically
			cy := r.Y + r.H/2
			sc := float32(18.0) / 36.0
			cx0 := r.X + 9.5
			ring := 7.6 * sc
			strokeW := 2.85 * sc
			cxC := cx0 - 4.7*sc
			cxO := cx0 + 4.7*sc
			p.StrokePath(trayArc(cxO, cy, ring, 158, 456).Cap(ui.RoundCap), strokeW, black)
			p.StrokePath(trayArc(cxC, cy, ring, 36, 276).Cap(ui.RoundCap), strokeW, black)
			if held {
				var dot ui.Path
				dot.Circle(r.X+float32(iconW)-2.2, r.Y+3.6, 1.4)
				p.FillPath(&dot, black)
			}

			// Right: stacked two-line right-aligned metrics
			rightEdge := r.X + r.W - float32(padR)
			if top != "" {
				l := p.ShapeText(top, lineAttr, float32(textW)+4)
				p.Text(l, rightEdge-l.Width, r.Y+0.5, black)
			}
			if bottom != "" {
				l := p.ShapeText(bottom, lineAttr, float32(textW)+4)
				p.Text(l, rightEdge-l.Width, r.Y+10.5, black)
			}
		})
	}, widthPt, heightPt, 2) // 2x Retina -> 162×44 px

	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes(), widthPt
}
