package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestControlReplySupersedesPendingStatus(t *testing.T) {
	for _, tc := range []struct {
		path  string
		start func(*App)
		state string
	}{
		{"load_model", func(a *App) { a.switchTo("qwen38-huihui-v2") }, "starting"},
		{"unload_model", func(a *App) { a.unload("gemma4-31b") }, "off"},
		{"touch", (*App).touch, "ready"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			started, release := make(chan struct{}), make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/status":
					close(started)
					<-release
					fmt.Fprint(w, `{"llm_server":{"state":"ready","model_id":"gemma4-31b"},"idle_remaining_seconds":30}`)
				case "/api/" + tc.path:
					fmt.Fprintf(w, `{"llm_server":{"state":%q},"idle_remaining_seconds":1800}`, tc.state)
				default:
					t.Errorf("unexpected request %s", r.URL)
				}
			}))
			defer server.Close()
			defer unblock()
			a := fakeApp(t)
			a.serverURL, a.disableBackground, a.serial = server.URL, false, &sync.Mutex{}
			done := a.requestStatus()
			select {
			case <-started:
			case <-time.After(5 * time.Second):
				t.Fatal("missing status request")
			}
			a.onMain(func() { tc.start(a) })
			awaitConsole(t, a, func() bool { return a.status.IdleRemaining == 1800 })
			unblock()
			<-done
			if tc.state == "starting" && (a.switching != "qwen38-huihui-v2" || a.logsAlert) {
				t.Errorf("lost accepted load: %v", a.logs)
			}
			if string(a.status.LLM.State) != tc.state || a.status.IdleRemaining != 1800 {
				t.Errorf("older poll restored %s, %.0f seconds left", a.status.LLM.State, a.status.IdleRemaining)
			}
		})
	}
}

func TestLocalStartingModelKeepsItsNameAndTime(t *testing.T) {
	a := fakeApp(t)
	stateLoading(a)
	a.status.LLM.State = modelStarting
	if h := a.modelHeadline(); h.text != "正在装载 "+a.modelName(a.switching) || h.timer != "01:36" {
		t.Fatalf("lost local load: %q %q", h.text, h.timer)
	}
	a.switching = ""
	if h := a.modelHeadline(); h.text != "正在装载模型" || h.timer != "" {
		t.Fatalf("guessed remote load: %q %q", h.text, h.timer)
	}
}

func TestReleaseEndsOnlyAConfirmedLoadSession(t *testing.T) {
	a := fakeApp(t)
	stateLoading(a)
	a.asking = true
	a.finishRelease(map[string]any{"active_assignments": 1.0}, nil)
	if a.switching == "" || !a.asking {
		t.Fatal("unconfirmed release lost the current load")
	}
	a.finishRelease(map[string]any{"active_assignments": 0.0}, nil)
	if a.loadingModel() || a.asking || !a.switchAt.IsZero() {
		t.Fatalf("loading after release: %q, asking=%v", a.switching, a.asking)
	}
}

func TestStatusLossRequiresBothTimeAndFailures(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()
	for _, tc := range []struct {
		name      string
		connected bool
		count     int
		wait      time.Duration
	}{
		{"disconnect", true, 5, 12500 * time.Millisecond},
		{"rediscover", false, 4, 10 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := fakeApp(t)
			stateLoading(a)
			a.serverURL = server.URL
			now := a.now()
			a.now = func() time.Time { return now }
			a.connected = tc.connected
			start := now
			failAt := func(elapsed time.Duration, want bool) {
				t.Helper()
				now = start.Add(elapsed)
				a.pollStatus(server.URL, nil)
				if !tc.connected {
					a.step(1, Ledger{})
				}
				if (a.connected != tc.connected || a.discovering) != want {
					t.Fatalf("after %d failures in %v, connected=%v discovering=%v", a.failures, elapsed, a.connected, a.discovering)
				}
			}
			for i := range tc.count - 1 {
				failAt(time.Duration(i)*30*time.Second, false)
			}
			// A success resets both the count and the start of the streak.
			a.applyStatus(a.status)
			a.connected = tc.connected
			start = now
			for i := range tc.count {
				failAt(time.Duration(i)*time.Second, false)
			}
			failAt(tc.wait-time.Millisecond, false)
			failAt(tc.wait, true)
		})
	}
}

func TestModelStateFromServer(t *testing.T) {
	a := fakeApp(t)
	tt := show(t, a, 1440, 900)
	for _, tc := range []struct {
		wire, badge, title string
		online, loading    bool
	}{
		{`"state":"off","online":false`, "未加载", "还没有模型", false, false},
		{`"state":"starting","online":false`, "加载中", "正在装载模型", false, true},
		{`"state":"ready","online":true,"slots_busy":1`, "推理中", "Gemma-4-31B", true, false},
		{`"state":"stuck","online":false,"slots_busy":1`, "没有反应", "模型没有反应", false, false},
		{`"online":true`, "运行中", "Gemma-4-31B", true, false},
		{`"online":false`, "未加载", "还没有模型", false, false},
		{`"state":"new","online":true`, "运行中", "Gemma-4-31B", true, false},
		{`"state":"other","online":false`, "未加载", "还没有模型", false, false},
	} {
		var st Status
		if err := json.Unmarshal([]byte(`{"llm_server":{"model_id":"gemma4-31b",`+tc.wire+`}}`), &st); err != nil {
			t.Fatal(err)
		}
		a.applyStatus(&st)
		tt.Frame()
		tt.Advance(2 * time.Second)
		if badge, _ := a.modelState(); badge != tc.badge || !hasTextPart(tt, tc.title) || a.loadingModel() != tc.loading || st.LLM.Online != tc.online {
			t.Fatalf("%s: badge %q headline %q server %+v", tc.wire, badge, a.modelHeadline().text, st.LLM)
		}
		if st.LLM.State == modelStuck {
			if !hasTextPart(tt, "进程还在，但 30 秒没有应答。可以重新加载它，或换一个。") || a.busy() || !a.canPick() {
				t.Fatal("stuck must allow a fresh load without signalling activity")
			}
		}
	}
	if n := strings.Count(strings.Join(a.logs, "\n"), "llm_server.state"); n != 1 {
		t.Fatalf("unknown state logged %d times", n)
	}
}

func TestWakeLoadLast(t *testing.T) {
	a := fakeApp(t)
	stateIdle(a)
	a.page = "connection"
	a.lastModel = ""
	tt := show(t, a, 1440, 900)
	if !tt.HasText("还没加载过模型") || slices.Contains(a.wakeArgs("G4", false), "--load") {
		t.Fatal("empty default must wait")
	}
	if err := tt.Click("加载上次的模型"); err != nil {
		t.Fatal(err)
	}
	if !a.wakeLoadLast || !newApp(a.paths).wakeLoadLast || slices.Contains(a.wakeArgs("G4", true), "--load") {
		t.Fatal("remember the preference, but require a known slug")
	}
	a.lastModel = "removed"
	if slices.Contains(a.wakeArgs("G4", false), "--load") || len(a.logs) != 1 {
		t.Fatal("a missing model must be logged, not requested")
	}
	a.lastModel = a.catalog[0].ID
	tt.Frame()
	tt.Advance(time.Second)
	if !tt.HasText(a.catalog[0].Name) {
		t.Fatal("missing selected model name")
	}
	for _, grab := range []bool{false, true} {
		want := []string{"wake", "--gpu", "G4"}
		if grab {
			want = append(want, "--grab", "--stdin-cancel")
		}
		if got := a.wakeArgs("G4", grab); !slices.Equal(got, append(want, "--load", a.lastModel)) {
			t.Errorf("wake: %q", got)
		}
		a.acct.Active = 1
		if got := a.wakeArgs("G4", grab); !slices.Equal(got, want) {
			t.Errorf("reuse: %q", got)
		}
		a.acct.Active = 0
	}
	if err := tt.Click("等我选模型"); err != nil {
		t.Fatal(err)
	}
	if newApp(a.paths).wakeLoadLast || slices.Contains(a.wakeArgs("G4", false), "--load") {
		t.Fatal("opt-out must persist")
	}
}

func TestCancelLoadAsksAndStopsWithoutFalseFailure(t *testing.T) {
	var mu sync.Mutex
	var unloadBodies []map[string]any
	unloadStarted, releaseUnload := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/unload_model":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			unloadBodies = append(unloadBodies, body)
			mu.Unlock()
			close(unloadStarted)
			<-releaseUnload
			fmt.Fprint(w, `{"is_downloading":false,"is_loading_vram":false,"task_message":"已停止 :8081 上的推理服务，显存已释放。","llm_server":{"state":"off","online":false}}`)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
		}
	}))
	defer server.Close()

	a := fakeApp(t)
	stateLoading(a)
	a.serverURL, a.serial = server.URL, &sync.Mutex{}
	tt := show(t, a, 1440, 900)
	tt.Advance(2 * time.Second)
	for _, want := range []string{"取消装载", "换个模型 ▾"} {
		if _, ok := tt.Find(want); !ok {
			t.Fatalf("loading card lacks %q; texts %q", want, tt.Texts())
		}
	}
	if err := tt.Click("取消装载"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.askCancelLoad.Peek() || a.cancellingLoad || !hasTextPart(tt, "确认取消") || !hasTextPart(tt, "GPU 仍在计费") {
		t.Fatalf("cancel must ask first: ask=%v cancelling=%v texts=%q", a.askCancelLoad.Peek(), a.cancellingLoad, tt.Texts())
	}

	a.disableBackground = false
	if err := tt.Click("确认取消"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-unloadStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("missing /api/unload_model request")
	}
	// A status poll arriving after the server cancelled but before /api/unload_model returns must not report a load failure.
	a.onMain(func() {
		a.applyStatus(&Status{LLM: &LLMServer{State: modelOff}})
	})
	close(releaseUnload)
	awaitConsole(t, a, func() bool { return !a.cancellingLoad && !a.loadingModel() })
	if a.logsAlert {
		t.Errorf("cancelling a load must not raise a failure alert: logs=%q", a.logs)
	}
	for _, line := range a.logs {
		if strings.Contains(line, "加载失败") {
			t.Errorf("unexpected load failure notification in logs: %q", line)
		}
	}
	if !strings.Contains(a.toast, "已取消装载") {
		t.Errorf("toast=%q, want cancellation confirmation", a.toast)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(unloadBodies) != 1 || unloadBodies[0]["model_id"] != "" {
		t.Errorf("unload requests=%v, want one with empty model_id", unloadBodies)
	}
}

func TestCancelLoadWhileServerStillStopping(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/unload_model" {
			t.Errorf("unexpected request %s", r.URL.Path)
		}
		fmt.Fprint(w, `{"is_downloading":false,"is_loading_vram":true,"task_message":"正在停止装载，还没有停下来；停下来之后才能加载别的模型。","llm_server":{"state":"starting","online":false}}`)
	}))
	defer server.Close()

	a := fakeApp(t)
	stateLoading(a)
	a.serverURL, a.disableBackground, a.serial = server.URL, false, &sync.Mutex{}
	a.onMain(a.cancelLoad)
	awaitConsole(t, a, func() bool { return !a.cancellingLoad })
	if !a.loadingModel() || a.switching != "" {
		t.Errorf("still stopping: loading=%v switching=%q", a.loadingModel(), a.switching)
	}
	if !strings.Contains(a.toast, "仍在停止") {
		t.Errorf("toast=%q, want still-stopping hint", a.toast)
	}
}

func TestInterruptSwitchFromRailUnloadsThenLoadsNextModel(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	var loadedID string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		calls = append(calls, r.URL.Path)
		if r.URL.Path == "/api/load_model" {
			loadedID, _ = body["model_id"].(string)
		}
		mu.Unlock()
		switch r.URL.Path {
		case "/api/unload_model":
			fmt.Fprint(w, `{"is_downloading":false,"is_loading_vram":false,"task_message":"已停止 :8081 上的推理服务，显存已释放。","llm_server":{"state":"off","online":false}}`)
		case "/api/load_model":
			fmt.Fprint(w, `{"is_downloading":true,"is_loading_vram":true,"task_message":"准备装载模型...","llm_server":{"state":"starting","online":false}}`)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
		}
	}))
	defer server.Close()

	a := fakeApp(t)
	stateLoading(a) // currently loading qwen38-huihui-v2
	a.serverURL, a.serial = server.URL, &sync.Mutex{}
	tt := show(t, a, 1440, 900)
	tt.Advance(2 * time.Second)

	if err := tt.Click("切换到 " + a.modelName("gemma4-31b")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !hasTextPart(tt, "确认切换") || !hasTextPart(tt, "会先中断当前装载") {
		t.Fatalf("interrupt switch must warn before confirming; texts=%q", tt.Texts())
	}

	a.disableBackground = false
	if err := tt.Click("确认切换"); err != nil {
		t.Fatal(err)
	}
	awaitConsole(t, a, func() bool { return !a.cancellingLoad && !a.asking && a.switching == "gemma4-31b" })

	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(calls, []string{"/api/unload_model", "/api/load_model"}) {
		t.Fatalf("call order=%v, want [/api/unload_model /api/load_model]", calls)
	}
	if loadedID != "gemma4-31b" || a.lastModel != "gemma4-31b" || a.logsAlert {
		t.Errorf("loadedID=%q lastModel=%q logsAlert=%v logs=%q", loadedID, a.lastModel, a.logsAlert, a.logs)
	}
}

func TestInterruptSwitchAbortsWhenUnloadStillStopping(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, r.URL.Path)
		mu.Unlock()
		fmt.Fprint(w, `{"is_downloading":false,"is_loading_vram":true,"task_message":"正在停止装载，还没有停下来；停下来之后才能加载别的模型。","llm_server":{"state":"starting","online":false}}`)
	}))
	defer server.Close()

	a := fakeApp(t)
	stateLoading(a)
	a.serverURL, a.disableBackground, a.serial = server.URL, false, &sync.Mutex{}
	a.onMain(func() { a.switchTo("gemma4-31b") })
	awaitConsole(t, a, func() bool { return !a.cancellingLoad && !a.asking })

	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(calls, []string{"/api/unload_model"}) {
		t.Fatalf("must not post /api/load_model while old load is still stopping: calls=%v", calls)
	}
	if a.switching != "" || !strings.Contains(a.toast, "尚未完全停止") {
		t.Errorf("switching=%q toast=%q", a.switching, a.toast)
	}
}
