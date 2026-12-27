package main

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestParseIdleMinutesAndCustomIdleSetting(t *testing.T) {
	for text, want := range map[string]int{
		"5": 5, " 45 ": 45, "120": 120, "720": 720,
		"": 0, "0": 0, "4": 0, "721": 0, "-10": 0, "abc": 0,
	} {
		got, ok := parseIdleMinutes(text)
		if ok != (want > 0) || (ok && got != want) {
			t.Errorf("parseIdleMinutes(%q) = %d, %v; want %d", text, got, ok, want)
		}
	}

	a := fakeApp(t)
	a.page = "connection"
	tt := show(t, a, 1100, 1300)
	me := a.machine()
	a.idleText.Set("90")
	tt.Frame()
	if err := tt.Click("设定"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Advance(time.Second)
	if c := a.keep.Machines[me]; c.Mode != keepIdle || c.Minutes != 90 {
		t.Fatalf("custom idle not saved: %+v", c)
	}
	if !tt.HasText("这台：闲置 90 分钟自动释放") {
		t.Fatalf("custom idle not reflected in card: %q", tt.Texts())
	}
}

func TestHWRingAndGrafanaTrendChart(t *testing.T) {
	a := fakeApp(t)
	a.hw.reset()
	base := time.Date(2026, 12, 27, 15, 0, 0, 0, time.Local)
	tick := 0
	a.now = func() time.Time { return base.Add(time.Duration(tick) * 5 * time.Second) }

	gpu, temp, power, cpu := 42.0, 62.0, 310.0, 14.0
	for i := 0; i < 6; i++ {
		tick = i
		g, tc, pw, cu := gpu+float64(i*8), temp+float64(i*2), power+float64(i*35), cpu+float64(i*3)
		st := *a.status
		st.GPUUtilPct = &g
		st.GPUTempC = &tc
		st.GPUPowerW = &pw
		st.CPUUtilPct = &cu
		st.CPUCores = 48
		st.VRAMUsed = 50.0 + float64(i*4)
		st.VRAMTotal = 96.0
		st.RAMUsed = 30.0 + float64(i*2)
		st.RAMTotal = 177.0
		if st.LLM != nil {
			llm := *st.LLM
			llm.DecodeTPS = 220 + float64(i*25)
			st.LLM = &llm
		}
		a.applyStatus(&st)
	}
	if len(a.hw.samples) != 6 {
		t.Fatalf("expected 6 samples, got %d", len(a.hw.samples))
	}

	// Render dashboard and verify Grafana trend panel + zero animation on updates
	tt := show(t, a, 1440, 1200)
	tt.Advance(2 * time.Second)
	if !tt.HasText("实时趋势") {
		t.Fatalf("trend panel missing from dashboard: %q", tt.Texts())
	}
	for _, tabName := range []string{"功耗温度", "推理吞吐", "资源占用"} {
		if err := tt.Click(tabName); err != nil {
			t.Fatalf("click %q failed: %v", tabName, err)
		}
		tt.Frame()
	}
	tt.Advance(2 * time.Second)
	// A new hardware sample updates in one frame with no ongoing animation.
	tick = 7
	g2, tc2, pw2, cu2 := 95.0, 76.0, 580.0, 28.0
	st2 := *a.status
	st2.GPUUtilPct, st2.GPUTempC, st2.GPUPowerW, st2.CPUUtilPct = &g2, &tc2, &pw2, &cu2
	a.applyStatus(&st2)
	a.rev.Set(a.rev.Peek() + 1)
	tt.Frame()
	if tt.FrameRequested() || tt.moving() {
		t.Errorf("a new hardware trend sample must not start an animation loop (req=%v moving=%v)", tt.FrameRequested(), tt.moving())
	}
	if !slices.ContainsFunc(tt.Texts(), func(s string) bool { return strings.Contains(s, "GPU 算力 95%") }) {
		t.Errorf("legend did not update with latest GPU util: %q", tt.Texts())
	}

	// Switching to a different instance URL resets the rolling window cleanly.
	a.serverURL = "https://another-instance.example"
	tick = 8
	a.applyStatus(&st2)
	if len(a.hw.samples) != 1 {
		t.Fatalf("switching serverURL should reset ring, got %d samples", len(a.hw.samples))
	}

	// Ring capacity bound check
	for i := 0; i < hwRingCap+25; i++ {
		a.hw.push(a.serverURL, hwSample{At: base.Add(time.Duration(i) * time.Second), GPUUtil: float64(i % 100), HasGPU: true})
	}
	if len(a.hw.samples) != hwRingCap {
		t.Fatalf("ring exceeded capacity: %d != %d", len(a.hw.samples), hwRingCap)
	}

	// Hover index mapping checks
	if got := hoverSampleIndex(-1, 42, 400, 10); got != -1 {
		t.Errorf("off-canvas hover should be -1, got %d", got)
	}
	if got := hoverSampleIndex(42, 42, 400, 10); got != 0 {
		t.Errorf("left edge hover should be 0, got %d", got)
	}
	if got := hoverSampleIndex(242, 42, 400, 11); got != 5 {
		t.Errorf("midpoint hover should be 5, got %d", got)
	}
	if got := hoverSampleIndex(442, 42, 400, 10); got != 9 {
		t.Errorf("right edge hover should be 9, got %d", got)
	}
}
