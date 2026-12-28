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

func TestSwitchStopsBeforeTouchingTheRuntimeIfTheListDidNotArrive(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("request used the wrong model list: %s", r.URL.Path)
		fmt.Fprint(w, `{"llm_server":{"state":"starting"}}`)
	}))
	defer server.Close()
	a := fakeApp(t)
	a.serverURL, a.disableBackground, a.serial = server.URL, false, &sync.Mutex{}
	a.status.RunnersSHA = "other"
	a.bridge.p.Python = "missing-bridge-in-test"
	a.onMain(func() { a.switchTo(a.catalog[0].ID) })
	awaitConsole(t, a, func() bool { return !a.asking })
	if a.switching != "" || a.lastModel != "" || !strings.Contains(a.notice, "清单") {
		t.Errorf("the failed sync must end this switch: %q %q %q", a.switching, a.lastModel, a.notice)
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
			want[0] = "grab_start"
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
