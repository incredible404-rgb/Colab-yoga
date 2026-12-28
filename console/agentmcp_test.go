package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// ask sends one MCP request as an agent does and gives back what it is answered.
func ask(t *testing.T, a *App, body string) (code int, answer map[string]any) {
	t.Helper()
	w := httptest.NewRecorder()
	a.serveMCP(w, httptest.NewRequest("POST", mcpPath, strings.NewReader(body)))
	if w.Body.Len() > 0 {
		if err := json.Unmarshal(w.Body.Bytes(), &answer); err != nil {
			t.Fatalf("%s: %v in %q", body, err, w.Body)
		}
	}
	return w.Code, answer
}

func call(t *testing.T, a *App, tool, args string) (text string, failed bool) {
	t.Helper()
	_, m := ask(t, a, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"`+tool+`","arguments":`+args+`}}`)
	r, ok := m["result"].(map[string]any)
	if !ok || m["id"] != float64(7) {
		t.Fatalf("%s: %v", tool, m)
	}
	return r["content"].([]any)[0].(map[string]any)["text"].(string), r["isError"].(bool)
}

func state(t *testing.T, text string) (s agentState) {
	t.Helper()
	if err := json.Unmarshal([]byte(text), &s); err != nil {
		t.Fatalf("%v in %s", err, text)
	}
	return s
}

func TestMCPSpeaksTheProtocol(t *testing.T) {
	a := fakeApp(t)
	for asked, want := range map[string]string{"2025-03-26": "2025-03-26", "2099-01-01": mcpVersions[0]} {
		_, m := ask(t, a, `{"jsonrpc":"2.0","id":"x","method":"initialize","params":{"protocolVersion":"`+asked+`"}}`)
		r := m["result"].(map[string]any)
		if m["id"] != "x" || r["protocolVersion"] != want || r["serverInfo"].(map[string]any)["name"] != "colab-yoga" {
			t.Errorf("%s: %v", asked, m)
		}
	}
	if code, m := ask(t, a, `{"jsonrpc":"2.0","method":"notifications/initialized"}`); code != http.StatusAccepted || m != nil {
		t.Errorf("a notification: %d %v", code, m)
	}
	_, m := ask(t, a, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	for _, v := range m["result"].(map[string]any)["tools"].([]any) {
		tool := v.(map[string]any)
		if schema := tool["inputSchema"].(map[string]any); schema["type"] != "object" || tool["description"] == "" || tool["annotations"] == nil {
			t.Errorf("%v", tool)
		}
	}
	for body, want := range map[string]float64{`{`: -32700, `[]`: -32700, `{"id":1,"method":"nope"}`: -32601,
		`{"id":1,"method":"tools/call","params":{"name":"nope"}}`: -32602} {
		if _, m := ask(t, a, body); m["error"].(map[string]any)["code"] != want {
			t.Errorf("%s: %v", body, m)
		}
	}
	w := httptest.NewRecorder()
	a.serveMCP(w, httptest.NewRequest("GET", mcpPath, nil))
	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET: %d", w.Code)
	}
}

func TestAgentSeesTheSession(t *testing.T) {
	for _, tc := range []struct {
		name           string
		set            func(*App)
		machine, model string
		api            bool
	}{
		{"nothing", stateIdle, "none", "none", false},
		{"waking", stateWaking, "waking", "none", false},
		{"grabbing", stateGrabbing, "waiting_for_a_free_gpu", "none", false},
		{"no model", stateNoModel, "running", "none", false},
		{"loading", stateLoading, "running", "loading", false},
		{"online", func(*App) {}, "running", "ready", true},
		{"lost", stateLost, "unreachable", "none", false},
	} {
		a := fakeApp(t)
		tc.set(a)
		text, failed := call(t, a, "status", `{}`)
		s := state(t, text)
		if failed || s.Machine.State != tc.machine || s.Model.State != tc.model || (s.API != nil) != tc.api {
			t.Errorf("%s: %s", tc.name, text)
		}
		if strings.Contains(text, "someone@gmail.com") {
			t.Errorf("%s: the account's address is nobody's business", tc.name)
		}
	}
	a := fakeApp(t)
	text, _ := call(t, a, "status", `{}`)
	if api := state(t, text).API; api.OpenAI != a.localURL()+"/v1" || api.Model != localModel {
		t.Errorf("%+v", api)
	}
	if text, _ := call(t, a, "list_models", `{}`); !strings.Contains(text, `"gemma4-31b"`) {
		t.Error(text)
	}
}

// Money is spent, and conversations are ended, only where the user said agents may.
func TestAgentNeedsLeaveToWakeAndRelease(t *testing.T) {
	a := fakeApp(t)
	stateIdle(a)
	if text, failed := call(t, a, "wake", `{"gpu":"G4"}`); !failed || !strings.Contains(text, "not allowed") || a.waking {
		t.Errorf("woke without leave: %s", text)
	}
	b := fakeApp(t)
	if text, failed := call(t, b, "release", `{}`); !failed || !strings.Contains(text, "not allowed") || b.releasing {
		t.Errorf("released without leave: %s", text)
	}
	a.agentMay.Set(true)
	if text, failed := call(t, a, "wake", `{"gpu":"P100"}`); !failed || a.waking {
		t.Errorf("a GPU there is none of: %s", text)
	}
	if text, failed := call(t, a, "wake", `{"gpu":"l4"}`); failed || !a.waking || a.wakeGPU != "L4" || state(t, text).Machine.State != "waking" {
		t.Errorf("wake: %s", text)
	}
	a.wakeGPU, a.gpu = "L4", "G4"
	if text, failed := call(t, a, "wake", `{}`); failed || a.wakeGPU != "L4" {
		t.Errorf("a second wake started over: %s", text)
	}
	b.agentMay.Set(true)
	if text, failed := call(t, b, "wake", `{}`); !failed || !strings.Contains(text, "running already") {
		t.Errorf("a second machine: %s", text)
	}
	if text, failed := call(t, b, "release", `{}`); failed || !b.releasing {
		t.Errorf("release: %s", text)
	}
	c := fakeApp(t)
	c.agentMay.Set(true)
	stateIdle(c)
	c.acct = Account{} // not read yet: a machine may be billing
	if text, failed := call(t, c, "release", `{}`); !failed {
		t.Errorf("nothing to release, it says: %s", text)
	}
	if text, _ := call(t, c, "status", `{}`); state(t, text).Machine.State != "unknown" {
		t.Error(text)
	}
	b.finishRelease(map[string]any{"error": "Colab 没有应答"}, nil)
	if text, _ := call(t, b, "status", `{}`); !strings.Contains(state(t, text).Notice, "Colab 没有应答") {
		t.Errorf("a failed release has to say why: %s", text)
	}
	if newApp(a.paths).agentMay.Peek() {
		t.Error("leave is off until it is given in the window")
	}
}

func TestInvalidArgumentsCannotSpendMoneyOrEndSessions(t *testing.T) {
	for _, args := range []string{`{"gpu":42}`, `{"gpu":null}`, `{"gpu":""}`, `{"gup":"T4"}`, `[]`} {
		a := fakeApp(t)
		stateIdle(a)
		a.agentMay.Set(true)
		if text, failed := call(t, a, "wake", args); !failed || a.waking {
			t.Errorf("%s woke %q: %s", args, a.wakeGPU, text)
		}
	}
	a := fakeApp(t)
	a.agentMay.Set(true)
	if text, failed := call(t, a, "release", `{"only":"one"}`); !failed || a.releasing {
		t.Errorf("release is account-wide: %s", text)
	}
	if text, failed := call(t, a, "status", `{"wait_seconds":-1}`); !failed {
		t.Errorf("invalid wait was silently accepted: %s", text)
	}
}

func TestAgentLoadsAndKeeps(t *testing.T) {
	a := fakeApp(t)
	other := a.catalog[0].ID
	if text, failed := call(t, a, "load_model", `{"id":"nope"}`); !failed {
		t.Error(text)
	}
	if text, failed := call(t, a, "load_model", `{"id":"gemma4-31b"}`); failed || a.switching != "" {
		t.Errorf("the one that runs needs no load: %s", text)
	}
	if text, failed := call(t, a, "load_model", `{"id":"`+other+`"}`); failed || a.switching != other || state(t, text).Model.State != "loading" {
		t.Errorf("load: %s", text)
	}
	if text, failed := call(t, a, "load_model", `{"id":"gemma4-31b"}`); !failed || !strings.Contains(text, other) {
		t.Errorf("another while one loads: %s", text)
	}
	if text, failed := call(t, a, "keep", `{"idle_minutes":60}`); failed || a.kept().Minutes != 60 {
		t.Errorf("keep: %s", text)
	}
	if text, failed := call(t, a, "keep", `{"idle_minutes":600}`); !failed {
		t.Error(text)
	}
	a.releasing = true
	if text, failed := call(t, a, "keep", `{"idle_minutes":15}`); !failed || a.kept().Minutes != 60 {
		t.Errorf("an instance being released has no idle policy to set: %s", text)
	}
	a.releasing = false
	a.setKeep(keepChoice{Mode: keepHold})
	if text, failed := call(t, a, "keep", `{"idle_minutes":15}`); !failed || a.kept().Mode != keepHold {
		t.Errorf("the user keeps this one: %s", text)
	}
}

func TestExternalLoadAndStaleProbeNeverOfferThePreviousModel(t *testing.T) {
	a := fakeApp(t)
	var st Status
	if err := json.Unmarshal([]byte(`{"is_loading_vram":true,"loading_model_id":"qwen38-huihui-v2","task_progress":0.4,"llm_server":{"state":"starting"}}`), &st); err != nil {
		t.Fatal(err)
	}
	a.applyStatus(&st)
	if s := a.agentStatus(); s.Model.State != "loading" || s.Model.ID != "qwen38-huihui-v2" || s.API != nil || s.Model.Progress != .4 {
		t.Errorf("after reopening: %+v", s)
	}
	if !strings.Contains(a.modelHeadline().text, a.catalog[0].Name) {
		t.Errorf("no name for the model that is loading: %q", a.modelHeadline().text)
	}
	if text, failed := call(t, a, "load_model", `{"id":"gemma4-31b"}`); !failed || a.switching != "" {
		t.Errorf("started a second load: %q", text)
	}
	if wayInNamed(t, a, "网页对话").state == "ok" {
		t.Error("the access card still offers the last model")
	}
}

func TestAgentAPIRequiresAnAnswerAtTheAddressItNames(t *testing.T) {
	for name, setup := range map[string]func(*App){
		"port busy":      func(a *App) { a.localErr = errPortTaken.Error() },
		"old backend":    func(a *App) { a.status.ServerVersion = "1.4.0" },
		"previous model": func(a *App) { a.access.Llama.Alias = "previous" },
		"unreachable":    func(a *App) { a.access.Llama = LlamaProbe{Err: "offline"} },
		"releasing":      func(a *App) { a.releasing = true },
	} {
		a := fakeApp(t)
		setup(a)
		if s := a.agentStatus(); s.API != nil {
			t.Errorf("%s still recommended %q", name, s.API.OpenAI)
		}
	}
}

func TestStatusWaitsForTheEndOfAWake(t *testing.T) {
	a := fakeApp(t)
	stateWaking(a)
	a.serial = new(sync.Mutex)
	go func() {
		time.Sleep(700 * time.Millisecond)
		a.onMain(func() { a.waking = false })
	}()
	start := time.Now()
	text, _ := call(t, a, "status", `{"wait_seconds":30}`)
	if took := time.Since(start); took < 600*time.Millisecond || took > 5*time.Second || state(t, text).Machine.State != "none" {
		t.Errorf("after %v: %s", took, text)
	}
}

func TestAgentCommands(t *testing.T) {
	a := fakeApp(t)
	for _, tc := range [][3]string{
		{"claude", "windows", `$env:ANTHROPIC_BASE_URL='http://127.0.0.1:3427'; `},
		{"claude", "darwin", `ANTHROPIC_BASE_URL=http://127.0.0.1:3427 ANTHROPIC_AUTH_TOKEN=colab-yoga `},
		{"codex", "windows", `-c 'model_providers.colab.base_url=http://127.0.0.1:3427/v1'`},
	} {
		if got := a.modelCommand(tc[0], tc[1]); !strings.Contains(got, tc[2]) || strings.Contains(got, "\n") {
			t.Errorf("%s on %s: %s", tc[0], tc[1], got)
		}
	}
	var doc map[string]any
	if json.Unmarshal([]byte(a.openCodeConfig()), &doc) != nil {
		t.Error("not JSON")
	}
}

// An agent is set up by its own command and seen in its own settings.
func TestLinksFollowTheAgentsSettings(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	a, home := fakeApp(t), t.TempDir()
	links := a.agentLinks()
	for i := range links {
		links[i].cli = func() string { return "installed" }
	}
	links[2].cli = func() string { return "" }
	write := func(name, text string) {
		p := filepath.Join(home, name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(text), 0o600)
	}
	if found, linked, blocked := lookForLinks(links, home); !slices.Equal(found, []string{"magpie", "claude"}) || linked != nil || len(blocked) != 0 {
		t.Errorf("%q %q", found, linked)
	}
	write(".claude.json", `{"projects":{"/x":{"mcpServers":{"colab-yoga":{}}}},"mcpServers":{}}`)
	if _, linked, _ := lookForLinks(links, home); linked != nil {
		t.Error("another project's server is not the user's")
	}
	write(".claude.json", `{"mcpServers":{"colab-yoga":{"type":"http","url":"http://127.0.0.1:3427/mcp"}}}`)
	write(".config/magpie/plugins.json", `{"plugins":[{"spec":"/app/plugins/magpie-colab-yoga"}]}`)
	if _, linked, _ := lookForLinks(links, home); !slices.Equal(linked, []string{"claude"}) {
		t.Errorf("plugin without sign-in must not count as linked: %q", linked)
	}
	write(".config/magpie/plugin-auth.json", `{"colab-yoga":{"type":"api","key":"auto"}}`)
	if _, linked, _ := lookForLinks(links, home); !slices.Equal(linked, []string{"magpie", "claude"}) {
		t.Errorf("%q", linked)
	}
	write(".config/magpie/plugin-providers.json", `[{"id":"colab-yoga","name":"Colab-yoga","models":[{"id":"Qwen3.8-Strata"}]}]`)
	probe, ok := findMagpiePlugin(home)
	if !ok || !probe.Plugin || probe.ProviderID != "colab-yoga" || !slices.Equal(probe.Models, []string{"Qwen3.8-Strata"}) {
		t.Errorf("findMagpiePlugin = %+v, %v", probe, ok)
	}
	write(".claude.json", `{"mcpServers":{"colab-yoga":{"type":"http","url":"https://other.invalid/mcp"}}}`)
	write(".config/magpie/plugins.json", `{"plugins":[{"spec":"another"}]}`)
	if _, linked, blocked := lookForLinks(links, home); len(linked) != 0 || blocked["claude"] != nameTaken || len(blocked) != 1 {
		t.Errorf("an unrelated entry was offered for removal: %q", linked)
	}
	write(".claude.json", "null")
	if _, _, blocked := lookForLinks(links, home); blocked["claude"] != cannotRead {
		t.Error("null is not an empty config")
	}
	write(".claude.json", `{"mcpServers":`)
	write(".config/magpie/plugins.json", `{"plugins":`)
	if _, linked, blocked := lookForLinks(links, home); len(linked) != 0 || blocked["claude"] != cannotRead || blocked["magpie"] != cannotRead {
		t.Errorf("a broken config is not an empty one: %v, %v", linked, blocked)
	}
}

func TestARunCommandSaysWhyItFailed(t *testing.T) {
	exe, args := "/bin/sh", []string{"-c", "echo first; echo no such server >&2; exit 3"}
	if runtime.GOOS == "windows" {
		exe, args = os.Getenv("ComSpec"), []string{"/c", "echo first& echo no such server& exit 3"}
	}
	if err := runCLI(exe, args...); err == nil || err.Error() != "no such server" {
		t.Errorf("%v", err)
	}
}

func TestAgentsDialog(t *testing.T) {
	a := fakeApp(t)
	tt := show(t, a, 1440, 1000)
	if err := tt.Click("接入…"); err != nil {
		t.Fatal(err)
	}
	a.agents.found, a.agents.linked = []string{"claude", "magpie"}, []string{"magpie"}
	tt.Frame()
	tt.Advance(time.Second)
	for _, want := range []string{"接到你的 agent", "Magpie", "移除", "添加", "允许 agent 唤醒和释放"} {
		if !tt.HasText(want) {
			t.Errorf("no %q", want)
		}
	}
	if slices.Contains(tt.Texts(), "Codex") {
		t.Error("an agent that is not installed has no row")
	}
	if err := tt.Click("复制启动命令"); err != nil || !strings.HasSuffix(a.clip, "claude") {
		t.Errorf("%v %q", err, a.clip)
	}
	if err := tt.Click("允许 agent 唤醒和释放"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !newApp(a.paths).agentMay.Peek() {
		t.Error("the leave given is not remembered")
	}
}

func TestAgentPermissionStaysVisibleAtMinimumSize(t *testing.T) {
	a := fakeApp(t)
	a.openAgents()
	a.agents.found, a.agents.looked = []string{"claude", "codex", "magpie"}, true
	a.agents.err = "Codex：" + strings.Repeat("配置项无法写入", 20)
	tt := show(t, a, 1024, 640)
	tt.Advance(time.Second)
	for _, label := range []string{"允许 agent 唤醒和释放", "完成"} {
		if err := tt.Click(label); err != nil {
			t.Errorf("%s: %v", label, err)
		}
	}
}
