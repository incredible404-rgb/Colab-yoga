package main

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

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
