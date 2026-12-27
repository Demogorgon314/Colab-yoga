package main

import (
	"fmt"
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const hwRingCap = 120

// hwSample is one point-in-time hardware and throughput snapshot recorded on each status poll.
type hwSample struct {
	At        time.Time
	GPUUtil   float64
	HasGPU    bool
	VRAMUtil  float64
	HasVRAM   bool
	CPUUtil   float64
	HasCPU    bool
	RAMUtil   float64
	HasRAM    bool
	GPUTempC  float64
	HasTemp   bool
	GPUPowerW float64
	HasPower  bool
	TPS       float64
	HasTPS    bool
}

// hwRing keeps a bounded rolling window of hardware samples for the active instance.
type hwRing struct {
	source  string
	samples []hwSample
	seq     int
}

func (r *hwRing) push(source string, sample hwSample) {
	if source != "" && r.source != "" && source != r.source {
		r.samples = nil
	}
	if source != "" {
		r.source = source
	}
	if len(r.samples) >= hwRingCap {
		copy(r.samples, r.samples[1:])
		r.samples[hwRingCap-1] = sample
	} else {
		r.samples = append(r.samples, sample)
	}
	r.seq++
}

func (r *hwRing) reset() {
	r.source = ""
	r.samples = nil
	r.seq++
}

func (a *App) recordHWSample(st *Status) {
	if st == nil {
		return
	}
	sample := hwSample{At: a.now()}
	if st.GPUUtilPct != nil {
		sample.GPUUtil = clamp01(*st.GPUUtilPct/100.0) * 100.0
		sample.HasGPU = true
	}
	if st.VRAMTotal > 0 {
		sample.VRAMUtil = clamp01(st.VRAMUsed/st.VRAMTotal) * 100.0
		sample.HasVRAM = true
	}
	if st.CPUUtilPct != nil {
		sample.CPUUtil = clamp01(*st.CPUUtilPct/100.0) * 100.0
		sample.HasCPU = true
	}
	if st.RAMTotal > 0 {
		sample.RAMUtil = clamp01(st.RAMUsed/st.RAMTotal) * 100.0
		sample.HasRAM = true
	}
	if st.GPUTempC != nil {
		sample.GPUTempC = *st.GPUTempC
		sample.HasTemp = true
	}
	if st.GPUPowerW != nil {
		sample.GPUPowerW = *st.GPUPowerW
		sample.HasPower = true
	}
	if st.LLM != nil && st.LLM.Online && a.servedEngine() != "comfyui" {
		sample.TPS = max(0, st.LLM.DecodeTPS)
		sample.HasTPS = true
	}
	a.hw.push(a.serverURL, sample)
}

type chartSeries struct {
	name   string
	unit   string
	color  s.Color
	fill   bool
	values []float64 // NaN means missing
}

func (cs chartSeries) stats() (last, peak float64, ok bool) {
	for _, v := range cs.values {
		if math.IsNaN(v) {
			continue
		}
		if !ok || v > peak {
			peak = v
		}
		last = v
		ok = true
	}
	return last, peak, ok
}

func hwSeriesForTab(samples []hwSample, tab int) (series []chartSeries, yMax float64, yUnit string) {
	n := len(samples)
	makeVals := func(fn func(hwSample) (float64, bool)) ([]float64, bool) {
		out := make([]float64, n)
		any := false
		for i, sp := range samples {
			if v, ok := fn(sp); ok {
				out[i] = v
				any = true
			} else {
				out[i] = math.NaN()
			}
		}
		return out, any
	}

	switch tab {
	case 1: // 功耗与温度
		yUnit = ""
		if vals, ok := makeVals(func(sp hwSample) (float64, bool) { return sp.GPUPowerW, sp.HasPower }); ok {
			series = append(series, chartSeries{name: "功耗", unit: "W", color: pal.Accent, fill: true, values: vals})
		}
		if vals, ok := makeVals(func(sp hwSample) (float64, bool) { return sp.GPUTempC, sp.HasTemp }); ok {
			series = append(series, chartSeries{name: "温度", unit: "°C", color: pal.Warning, fill: false, values: vals})
		}
		yMax = niceAxisMax(maxSeriesValue(series), 100)
		if len(series) == 1 && series[0].unit == "°C" {
			yUnit = "°C"
		} else if len(series) > 0 && series[0].unit == "W" {
			yUnit = "W"
		}
	case 2: // 推理吞吐
		yUnit = "tok/s"
		if vals, ok := makeVals(func(sp hwSample) (float64, bool) { return sp.TPS, sp.HasTPS }); ok {
			series = append(series, chartSeries{name: "推理速度", unit: " tok/s", color: pal.Success, fill: true, values: vals})
		}
		yMax = niceAxisMax(maxSeriesValue(series), 100)
	default: // 0: 资源占用 (%)
		yMax = 100
		yUnit = "%"
		if vals, ok := makeVals(func(sp hwSample) (float64, bool) { return sp.GPUUtil, sp.HasGPU }); ok {
			series = append(series, chartSeries{name: "GPU 算力", unit: "%", color: pal.Success, fill: true, values: vals})
		}
		if vals, ok := makeVals(func(sp hwSample) (float64, bool) { return sp.VRAMUtil, sp.HasVRAM }); ok {
			series = append(series, chartSeries{name: "显存", unit: "%", color: pal.Info, fill: len(series) == 0, values: vals})
		}
		if vals, ok := makeVals(func(sp hwSample) (float64, bool) { return sp.CPUUtil, sp.HasCPU }); ok {
			series = append(series, chartSeries{name: "CPU", unit: "%", color: pal.Warning, fill: false, values: vals})
		}
		if vals, ok := makeVals(func(sp hwSample) (float64, bool) { return sp.RAMUtil, sp.HasRAM }); ok {
			series = append(series, chartSeries{name: "内存", unit: "%", color: pal.Accent, fill: false, values: vals})
		}
	}
	return series, yMax, yUnit
}

func maxSeriesValue(series []chartSeries) float64 {
	peak := 0.0
	for _, cs := range series {
		if _, p, ok := cs.stats(); ok && p > peak {
			peak = p
		}
	}
	return peak
}

func niceAxisMax(peak, floor float64) float64 {
	if peak <= floor*0.8 {
		return floor
	}
	mag := math.Pow(10, math.Floor(math.Log10(peak)))
	norm := peak / mag
	var step float64
	switch {
	case norm <= 1.2:
		step = 1.2
	case norm <= 1.5:
		step = 1.5
	case norm <= 2:
		step = 2
	case norm <= 3:
		step = 3
	case norm <= 5:
		step = 5
	case norm <= 8:
		step = 8
	default:
		step = 10
	}
	return math.Max(floor, step*mag)
}

func formatSpan(d time.Duration) string {
	sec := int(d.Seconds())
	if sec < 60 {
		return fmt.Sprintf("%d 秒", max(1, sec))
	}
	mins, rem := sec/60, sec%60
	if rem == 0 || mins >= 5 {
		return fmt.Sprintf("%d 分钟", mins)
	}
	return fmt.Sprintf("%d 分 %d 秒", mins, rem)
}

func formatSeriesVal(v float64, unit string) string {
	if unit == " tok/s" {
		if v >= 100 {
			return fmt.Sprintf("%.0f%s", v, unit)
		}
		return fmt.Sprintf("%.1f%s", v, unit)
	}
	return fmt.Sprintf("%.0f%s", v, unit)
}

var hwChartTabs = []string{"资源占用", "功耗温度", "推理吞吐"}

func (a *App) hwTrendPanel() {
	ui.Show(a.follow(func() bool { return a.reporting() && len(a.hw.samples) >= 2 && a.hwChartOpen.Get() }), func() {
		ui.Column().Style(hairline, s.Padding(12, 0, 0, 0), s.Gap(8)).Children(func() {
			// Header: window summary + Grafana-like metric tab pills
			ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Wrap(true)).Children(func() {
				words("实时趋势", 12, pal.Text2, s.FontWeight(600), s.NoWrap(true))
				words(a.follow(func() string {
					n := len(a.hw.samples)
					if n <= 1 {
						return fmt.Sprintf("采样中（%d 点）", n)
					}
					span := a.hw.samples[n-1].At.Sub(a.hw.samples[0].At)
					return fmt.Sprintf("近 %s · %d 点", formatSpan(span), n)
				}), 11, pal.Text3, digits, s.NoWrap(true), s.Grow(1))
				ui.Row().Style(s.Gap(4)).Children(func() {
					for i, name := range hwChartTabs {
						idx := i
						active := func() bool { return a.hwChartTab.Get() == idx }
						ui.ButtonBase().Style(
							s.Padding(2, 9), s.Radius(999), s.Cursor(s.CursorPointer), s.BorderWidth(1),
							s.Background(pal.Raised), s.BorderColor(pal.Border),
							s.Hover(s.Background(pal.Hover)),
							s.When(active, s.Background(pal.Accent), s.BorderColor(pal.Accent)),
						).Label("切换图表 " + name).OnClick(a.on(func() { a.hwChartTab.Set(idx) })).Children(func() {
							words(name, 11, pal.Text2, s.NoWrap(true),
								s.When(active, s.TextColor(pal.AccentText), s.FontWeight(600)))
						})
					}
				})
			})

			// Legend row with live + peak values
			ui.Row().Style(s.Wrap(true), s.GapX(14), s.GapY(4), s.Align(s.Center)).Children(func() {
				ui.DynamicOn(a.hwChartTab.Get, func(tab int) {
					ui.Row().Style(s.Wrap(true), s.GapX(14), s.GapY(4), s.Align(s.Center)).Children(func() {
						// Static legend specs matching hwSeriesForTab
						type leg struct {
							name, unit string
							col        s.Color
						}
						var items []leg
						switch tab {
						case 1:
							items = []leg{{"功耗", "W", pal.Accent}, {"温度", "°C", pal.Warning}}
						case 2:
							items = []leg{{"推理速度", " tok/s", pal.Success}}
						default:
							items = []leg{
								{"GPU 算力", "%", pal.Success},
								{"显存", "%", pal.Info},
								{"CPU", "%", pal.Warning},
								{"内存", "%", pal.Accent},
							}
						}
						for _, it := range items {
							item := it
							ui.Row().Style(s.Gap(5), s.Align(s.Center)).Children(func() {
								ui.Box().Style(s.Size(7), s.Radius(99), s.Background(item.col))
								words(a.follow(func() string {
									series, _, _ := hwSeriesForTab(a.hw.samples, tab)
									for _, cs := range series {
										if cs.name == item.name {
											if last, peak, ok := cs.stats(); ok {
												return fmt.Sprintf("%s %s（峰 %s）", item.name, formatSeriesVal(last, item.unit), formatSeriesVal(peak, item.unit))
											}
										}
									}
									return item.name + " —"
								}), 11, pal.Text2, digits, s.NoWrap(true))
							})
						}
					})
				})
			})

			// Single-frame vector chart canvas (zero animation, redraws only on new sample or tab switch)
			a.hwChartCanvas()
		})
	})
}

func hoverSampleIndex(localX, padL, plotW float32, n int) int {
	if n <= 0 || localX < 0 || plotW <= 0 {
		return -1
	}
	if n == 1 {
		return 0
	}
	frac := clamp01(float64((localX - padL) / plotW))
	idx := int(math.Round(frac * float64(n-1)))
	if idx < 0 {
		return 0
	}
	if idx >= n {
		return n - 1
	}
	return idx
}

func (a *App) hwChartCanvas() ui.Element {
	hoverX := ui.NewSignal(float32(-1))
	canvas := ui.Box().Style(s.Height(132), s.Width(s.Fill), s.Cursor(s.CursorCrosshair)).Label("硬件实时趋势图").
		OnPointerMove(func(x, _ float32) { hoverX.Set(x) }).
		OnHover(func(in bool) {
			if !in {
				hoverX.Set(-1)
			}
		})
	a.redrawOn(canvas, func() int { return a.hw.seq })
	a.redrawOn(canvas, a.hwChartTab.Get)
	a.redrawOn(canvas, hoverX.Get)

	bg := steady(canvas, pal.Panel)
	cardBg := steady(canvas, pal.Card)
	border := steady(canvas, pal.Border)
	borderStrong := steady(canvas, pal.BorderStrong)
	grid := steady(canvas, pal.BorderStrong.Alpha(0.55))
	labelCol := steady(canvas, pal.Text3)
	textCol := steady(canvas, pal.Text)
	text2Col := steady(canvas, pal.Text2)
	colSuccess := steady(canvas, pal.Success)
	colInfo := steady(canvas, pal.Info)
	colWarn := steady(canvas, pal.Warning)
	colAccent := steady(canvas, pal.Accent)

	resolveColor := func(c s.Color) s.Color {
		switch c {
		case pal.Success:
			return colSuccess()
		case pal.Info:
			return colInfo()
		case pal.Warning:
			return colWarn()
		case pal.Accent:
			return colAccent()
		default:
			return colInfo()
		}
	}

	axisAttr := s.Of(s.Font(fontMono), s.FontSize(10), s.FontFeatures("tnum"))
	tipHeadAttr := s.Of(s.Font(fontMono), s.FontSize(10), s.FontWeight(600), s.FontFeatures("tnum"))
	tipRowAttr := s.Of(s.Font(fontSans), s.FontSize(10.5))
	tipValAttr := s.Of(s.Font(fontMono), s.FontSize(10.5), s.FontWeight(600), s.FontFeatures("tnum"))

	return canvas.Draw(func(pt *ui.Painter, r ui.Rect) {
		pt.Fill(r, bg(), 10)
		pt.Border(r, border(), 1, 10)

		const (
			padL = float32(42)
			padR = float32(12)
			padT = float32(10)
			padB = float32(18)
		)
		plotX := r.X + padL
		plotY := r.Y + padT
		plotW := r.W - padL - padR
		plotH := r.H - padT - padB
		if plotW < 24 || plotH < 20 {
			return
		}

		tab := a.hwChartTab.Get()
		series, yMax, yUnit := hwSeriesForTab(a.hw.samples, tab)
		if yMax <= 0 {
			yMax = 100
		}

		// Horizontal grid lines + Y-axis labels (0%, 50%, 100% + subtle 25%/75%)
		for i := 0; i <= 4; i++ {
			frac := float32(i) / 4.0
			y := plotY + plotH*(1-frac)
			lineCol := grid()
			if i == 1 || i == 3 {
				lineCol = lineCol.Alpha(0.45)
			}
			pt.Line(plotX, y, plotX+plotW, y, 1, lineCol)
			if i == 0 || i == 2 || i == 4 {
				val := yMax * float64(frac)
				txt := fmt.Sprintf("%.0f%s", val, yUnit)
				if yUnit == "tok/s" && i == 0 {
					txt = "0"
				} else if yUnit == "tok/s" {
					txt = fmt.Sprintf("%.0f", val)
				}
				layout := pt.ShapeText(txt, axisAttr, padL-6)
				pt.Text(layout, r.X+6, y-6, labelCol())
			}
		}

		// Bottom time axis labels
		n := len(a.hw.samples)
		if n > 0 {
			leftLabel := "起点"
			if n > 1 {
				leftLabel = "-" + formatSpan(a.hw.samples[n-1].At.Sub(a.hw.samples[0].At))
			}
			lLayout := pt.ShapeText(leftLabel, axisAttr, 120)
			pt.Text(lLayout, plotX, plotY+plotH+3, labelCol())
			rLayout := pt.ShapeText("现在", axisAttr, 40)
			pt.Text(rLayout, plotX+plotW-24, plotY+plotH+3, labelCol())
		}

		if len(series) == 0 || n == 0 {
			empty := pt.ShapeText("等待硬件指标采样…", axisAttr, plotW)
			pt.Text(empty, plotX+8, plotY+plotH/2-6, labelCol())
			return
		}

		xOf := func(i int) float32 {
			if n <= 1 {
				return plotX + plotW
			}
			return plotX + plotW*float32(i)/float32(n-1)
		}
		yOf := func(v float64) float32 {
			clamped := clamp01(v / yMax)
			return plotY + plotH*(1-float32(clamped))
		}

		// Draw area fills first, then crisp strokes on top so overlaps stay readable.
		for _, cs := range series {
			col := resolveColor(cs.color)
			if !cs.fill {
				continue
			}
			var area ui.Path
			started := false
			firstX, lastX := float32(0), float32(0)
			count := 0
			for i, v := range cs.values {
				if math.IsNaN(v) {
					continue
				}
				x, y := xOf(i), yOf(v)
				if !started {
					area.MoveTo(x, plotY+plotH)
					area.LineTo(x, y)
					firstX = x
					started = true
				} else {
					area.LineTo(x, y)
				}
				lastX = x
				count++
			}
			if count >= 2 && lastX > firstX {
				area.LineTo(lastX, plotY+plotH)
				area.Close()
				pt.FillPathGradient(&area, ui.LinearGradient{
					From:  col.Alpha(0.26),
					To:    col.Alpha(0.02),
					Angle: 180,
				})
			}
		}

		// Strokes + latest-value marker dots
		hoverIdx := hoverSampleIndex(hoverX.Get(), padL, plotW, n)
		for _, cs := range series {
			col := resolveColor(cs.color)
			var line ui.Path
			started := false
			points := 0
			lastX, lastY := float32(0), float32(0)
			for i, v := range cs.values {
				if math.IsNaN(v) {
					started = false
					continue
				}
				x, y := xOf(i), yOf(v)
				if !started {
					line.MoveTo(x, y)
					started = true
				} else {
					line.LineTo(x, y)
				}
				lastX, lastY = x, y
				points++
			}
			if points >= 2 {
				line.Cap(ui.RoundCap).Join(ui.RoundJoin)
				pt.StrokePath(&line, 1.8, col)
			}
			if points >= 1 && hoverIdx < 0 {
				var dot ui.Path
				dot.Circle(lastX, lastY, 2.8)
				pt.FillPath(&dot, col)
			}
		}

		// Grafana-style hover crosshair + floating tooltip card
		if hoverIdx >= 0 && hoverIdx < n {
			cx := xOf(hoverIdx)
			pt.Line(cx, plotY, cx, plotY+plotH, 1, labelCol().Alpha(0.75))

			type tipRow struct {
				name, val string
				col       s.Color
			}
			rows := make([]tipRow, 0, len(series))
			for _, cs := range series {
				if hoverIdx >= len(cs.values) || math.IsNaN(cs.values[hoverIdx]) {
					continue
				}
				col := resolveColor(cs.color)
				v := cs.values[hoverIdx]
				cy := yOf(v)
				var ring, dot ui.Path
				ring.Circle(cx, cy, 4.6)
				pt.FillPath(&ring, cardBg())
				dot.Circle(cx, cy, 3.1)
				pt.FillPath(&dot, col)
				rows = append(rows, tipRow{name: cs.name, val: formatSeriesVal(v, cs.unit), col: col})
			}

			if len(rows) > 0 {
				const (
					tipW  = float32(148)
					padX  = float32(9)
					padY  = float32(6)
					headH = float32(16)
					rowH  = float32(16)
				)
				tipH := padY*2 + headH + float32(len(rows))*rowH
				tipX := cx + 10
				if tipX+tipW > r.X+r.W-6 {
					tipX = cx - tipW - 10
				}
				if tipX < plotX+2 {
					tipX = plotX + 2
				}
				tipY := plotY + 2
				if tipY+tipH > plotY+plotH-2 {
					tipY = max(r.Y+4, plotY+plotH-tipH-2)
				}
				box := ui.Rect{X: tipX, Y: tipY, W: tipW, H: tipH}
				pt.Shadow(box, 8, 0, 2, 10, 0, s.Hex("#000000").Alpha(0.18))
				pt.Fill(box, cardBg().Alpha(0.96), 8)
				pt.Border(box, borderStrong(), 1, 8)

				tsText := a.hw.samples[hoverIdx].At.Format("15:04:05")
				tsLayout := pt.ShapeText(tsText, tipHeadAttr, tipW-padX*2)
				pt.Text(tsLayout, tipX+padX, tipY+padY, textCol())

				for i, row := range rows {
					ry := tipY + padY + headH + float32(i)*rowH
					var sw ui.Path
					sw.Circle(tipX+padX+3, ry+6.5, 3)
					pt.FillPath(&sw, row.col)

					nLayout := pt.ShapeText(row.name, tipRowAttr, 62)
					pt.Text(nLayout, tipX+padX+10, ry, text2Col())

					vLayout := pt.ShapeText(row.val, tipValAttr, 68)
					vx := tipX + tipW - padX - vLayout.Width
					pt.Text(vLayout, vx, ry, textCol())
				}
			}
		}
	})
}
