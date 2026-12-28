package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// failedLoad is a console whose switch to another model ended with nothing on the machine.
func failedLoad(t *testing.T) (*App, string, *Status) {
	t.Helper()
	a := fakeApp(t)
	id := a.catalog[0].ID
	if id == "gemma4-31b" {
		id = a.catalog[1].ID
	}
	a.switchTo(id)
	a.asking = false
	loading := *a.status
	loading.IsLoading, loading.LoadingID, loading.LLM = true, id, &LLMServer{}
	a.applyStatus(&loading)
	failed := loading
	failed.IsLoading, failed.LoadingID, failed.TaskMessage = false, "", "显存不足。"
	a.access.Llama = LlamaProbe{}
	a.applyStatus(&failed)
	return a, id, &failed
}

func settle(tt *window) {
	tt.Frame()
	tt.Advance(2 * time.Second)
}

// TestFailedLoadStays: what went wrong, what became of the model from before and that the machine
// bills stay on the card, with a way to try again, until something loads.
func TestFailedLoadStays(t *testing.T) {
	a, id, failed := failedLoad(t)
	const line = "显存不足。Gemma-4-31B (ARA Heretic Q8_0) 已停掉，GPU 仍在计费。"
	tt := show(t, a, 1024, 640)
	settle(tt)
	if !hasTextPart(tt, line) || !hasTextPart(tt, a.modelName(id)+" 没加载成") || !hasTextPart(tt, "加载失败") {
		t.Fatalf("the card does not say so; texts %q", tt.Texts())
	}
	again := *failed
	a.applyStatus(&again)
	if !a.loadFailed() {
		t.Fatal("dropped by the next report")
	}
	if err := tt.Click("重新加载"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.switching != id || a.loadFailed() || hasTextPart(tt, line) {
		t.Errorf("not tried again: switching %q, fault %+v", a.switching, a.fault)
	}

	a, _, failed = failedLoad(t)
	elsewhere := *failed
	elsewhere.IsLoading, elsewhere.LoadingID = true, "gemma4-31b"
	a.applyStatus(&elsewhere)
	if a.fault != (loadFault{}) {
		t.Error("still there while another load runs")
	}
}

func TestRefusedLoadLeavesTheModelThatRuns(t *testing.T) {
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }))
	t.Cleanup(hs.Close)
	a := fakeApp(t)
	a.serverURL, a.disableBackground, a.serial = hs.URL, false, &sync.Mutex{}
	a.status.RunnersSHA = a.catalogSHA
	id := a.catalog[0].ID
	if id == "gemma4-31b" {
		id = a.catalog[1].ID
	}
	a.onMain(func() { a.switchTo(id) })
	awaitConsole(t, a, func() bool { return a.fault.why != "" })
	a.disableBackground = true
	same := *a.status
	a.applyStatus(&same)
	tt := show(t, a, 1440, 900)
	settle(tt)
	if !hasTextPart(tt, "没加载成") || !hasTextPart(tt, "Gemma-4-31B (ARA Heretic Q8_0) 还在运行。") || !hasTextPart(tt, "运行中") {
		t.Fatalf("texts %q", tt.Texts())
	}
	if err := tt.Click("知道了"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if hasTextPart(tt, "没加载成") {
		t.Error("still there after it was dismissed")
	}
}

// TestFailedReleaseStaysOnEveryPage: the machine may bill on.
func TestFailedReleaseStaysOnEveryPage(t *testing.T) {
	for _, page := range []string{"dashboard", "connection", "look"} {
		a := fakeApp(t)
		a.page = page
		a.finishRelease(nil, errors.New("连接超时"))
		tt := show(t, a, 1024, 640)
		settle(tt)
		if !hasTextPart(tt, "释放没成功：") || !hasTextPart(tt, "GPU 可能还在计费。") {
			t.Fatalf("%s does not say so; texts %q", page, tt.Texts())
		}
		if err := tt.Click("再释放一次"); err != nil || !a.askRelease.Peek() {
			t.Errorf("%s: no way to try again: %v", page, err)
		}
		a.askRelease.Set(false)
		a.finishRelease(map[string]any{"active_assignments": 0.0}, nil)
		settle(tt)
		if a.releaseErr != "" || hasTextPart(tt, "释放没成功") {
			t.Errorf("%s: still there after a release went through", page)
		}
	}
	a := fakeApp(t)
	a.finishRelease(map[string]any{"active_assignments": 1.0, "burn_rate_hourly": 10.0}, nil)
	if a.releaseErr != "释放未完成：仍有 1 台实例，每小时扣 10.00 CU。" {
		t.Errorf("%q", a.releaseErr)
	}
	a.applyAccountResult(map[string]any{"ok": true, "logged_in": true, "active_assignments": 0.0, "sessions": []any{}, "email": a.acct.Email})
	if a.releaseErr != "" {
		t.Error("the account has no machine any more")
	}

	// The last reading may have been zero already; the next one settles it all the same.
	none := map[string]any{"ok": true, "logged_in": true, "active_assignments": 0.0, "sessions": []any{}, "email": a.acct.Email}
	a.finishRelease(nil, errors.New("连接超时"))
	if a.releaseErr == "" {
		t.Fatal("not told")
	}
	if !a.applyAccountResult(none) || a.releaseErr != "" {
		t.Errorf("still there, or not redrawn: %q", a.releaseErr)
	}
}

// TestLoadSaysHowLongItTook: the first load on a machine downloads, the next one does not, and the
// two are told apart.
func TestLoadSaysHowLongItTook(t *testing.T) {
	a := fakeApp(t)
	clock := time.Now()
	a.now = func() time.Time { return clock }
	id := a.status.LLM.ModelID
	load := func(took time.Duration) {
		a.switching, a.switchAt = id, clock
		clock = clock.Add(took)
		st := *a.status
		a.applyStatus(&st)
	}
	expect := func(want string) {
		t.Helper()
		if got := a.loadTime(id); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	expect("下载并装载要几分钟")
	load(4 * time.Minute)
	expect("下载并装载要几分钟") // on this machine it is there already: not another four minutes
	load(42 * time.Second)
	expect("上次加载用了约 40 秒")
	a.acct.Endpoint = "gpu-g4-s-another"
	expect("上次加载用了约 4 分钟")
	a.loadTimes = newApp(a.paths).loadTimes
	expect("上次加载用了约 4 分钟") // after a restart

	a.switching, a.switchAt = id, clock
	if got := a.loadWait(id); !strings.Contains(got, "约 4 分钟。好了会通知你") {
		t.Errorf("%q", got)
	}
	clock = clock.Add(7 * time.Minute)
	if got := a.loadWait(id); !strings.Contains(got, "已经比上次") {
		t.Errorf("%q", got)
	}
}
