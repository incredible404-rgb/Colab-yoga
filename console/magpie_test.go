package main

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func waitMagpieIdle(t *testing.T, a *App) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		a.serial.Lock()
		running := a.magpieSync.running
		a.serial.Unlock()
		if !running {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("magpie sync did not finish in time")
}

func TestMagpieSyncInjectsOnlyLoadedModelAndClearsWhenUnloaded(t *testing.T) {
	a := fakeApp(t)
	a.serial = &sync.Mutex{}
	var mu sync.Mutex
	var calls [][]string
	var cur []MagpieProbe
	var specsText string

	vision := true
	reasoning := "low,medium,high,xhigh"
	a.catalog = []Model{{
		ID:        "m1",
		Name:      "Model One",
		Alias:     "Model-One-Q8",
		Context:   262144,
		MaxOutput: 65536,
		Vision:    &vision,
		Reasoning: &reasoning,
	}}
	cur = []MagpieProbe{
		{ProviderID: "qwen-colab", ProviderName: "Colab Qwen", BaseURL: "http://qwen.example.ts.net:443/v1", ListOff: false, Models: []string{"Old-A", "Old-B"}},
		{ProviderID: agentName, ProviderName: "Colab-yoga", BaseURL: a.localURL() + "/v1", ListOff: true, Models: []string{localModel}},
		{ProviderID: "off-colab", ProviderName: "Off", BaseURL: "http://qwen.example.ts.net:443/v1", Off: true, Models: []string{"Old-C"}},
	}
	specsText = "  qwen-colab/*  context 500k\n  qwen-colab/Old-A  context 262144\n  qwen-colab/Old-B  context 262144\n"

	a.magpieSync.exeFn = func() string { return "magpie" }
	a.magpieSync.findFn = func(bases ...string) []MagpieProbe {
		mu.Lock()
		defer mu.Unlock()
		out := make([]MagpieProbe, len(cur))
		copy(out, cur)
		return out
	}
	a.magpieSync.execFn = func(exe string, args ...string) ([]byte, error) {
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, append([]string{}, args...))
		switch {
		case len(args) == 2 && args[0] == "model" && args[1] == "specs":
			return []byte(specsText), nil
		case len(args) == 4 && args[0] == "provider" && args[1] == "set" && args[3] == "list=off":
			cur[0].ListOff = true
		case len(args) == 4 && args[0] == "provider" && args[1] == "models" && args[2] == "qwen-colab":
			if args[3] == "none" {
				cur[0].Models = nil
				cur[0].NoModels = true
			} else {
				cur[0].Models = []string{args[3]}
				cur[0].NoModels = false
			}
		case len(args) == 4 && args[0] == "model" && args[1] == "spec" && args[3] == "--reset":
			specsText = strings.ReplaceAll(specsText, "  "+args[2]+"  context 262144\n", "")
		case len(args) >= 3 && args[0] == "model" && args[1] == "spec":
			if !strings.Contains(specsText, args[2]+" ") {
				specsText += "  " + args[2] + "  context 262144\n"
			}
		}
		return nil, nil
	}

	// Load Model-One-Q8: only qwen-colab is updated; fixed colab-yoga and switched-off providers are untouched.
	a.serial.Lock()
	a.connected = true
	a.status = &Status{LLM: &LLMServer{State: modelReady, Online: true, Alias: "Model-One-Q8", ModelID: "m1"}}
	a.syncMagpie()
	a.serial.Unlock()
	waitMagpieIdle(t, a)

	want := [][]string{
		{"model", "specs"},
		{"provider", "set", "qwen-colab", "list=off"},
		{"provider", "models", "qwen-colab", "Model-One-Q8"},
		{"model", "spec", "qwen-colab/Model-One-Q8", "--context", "262144", "--output", "65536", "--vision", "on", "--reasoning", "low,medium,high,xhigh"},
		{"model", "spec", "qwen-colab/Old-A", "--reset"},
		{"model", "spec", "qwen-colab/Old-B", "--reset"},
	}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("load calls:\n got: %#v\nwant: %#v", calls, want)
	}

	// Repeating with unchanged state invokes no CLI commands.
	calls = nil
	a.serial.Lock()
	a.syncMagpie()
	a.serial.Unlock()
	waitMagpieIdle(t, a)
	if len(calls) != 0 {
		t.Fatalf("unchanged state should be a no-op, got %#v", calls)
	}

	// Unload: clears qwen-colab to none and resets Model-One-Q8's spec, leaving wildcard untouched.
	a.serial.Lock()
	a.status = &Status{LLM: &LLMServer{State: modelOff, Online: false}}
	a.syncMagpie()
	a.serial.Unlock()
	waitMagpieIdle(t, a)

	wantClear := [][]string{
		{"model", "specs"},
		{"provider", "models", "qwen-colab", "none"},
		{"model", "spec", "qwen-colab/Model-One-Q8", "--reset"},
	}
	if !reflect.DeepEqual(calls, wantClear) {
		t.Fatalf("clear calls:\n got: %#v\nwant: %#v", calls, wantClear)
	}
}

func TestMagpieSyncRerunsWhenDirtyDuringInflightSync(t *testing.T) {
	a := fakeApp(t)
	a.serial = &sync.Mutex{}
	started := make(chan struct{})
	release := make(chan struct{})
	var mu sync.Mutex
	var exposed []string
	var models []string

	a.magpieSync.exeFn = func() string { return "magpie" }
	a.magpieSync.findFn = func(bases ...string) []MagpieProbe {
		mu.Lock()
		defer mu.Unlock()
		return []MagpieProbe{{ProviderID: "qwen-colab", ProviderName: "Colab Qwen", BaseURL: "http://qwen.example.ts.net:443/v1", ListOff: true, Models: append([]string{}, models...)}}
	}
	first := true
	a.magpieSync.execFn = func(exe string, args ...string) ([]byte, error) {
		if len(args) == 2 && args[0] == "model" && args[1] == "specs" {
			return nil, nil
		}
		if len(args) == 4 && args[0] == "provider" && args[1] == "models" {
			mu.Lock()
			isFirst := first
			first = false
			mu.Unlock()
			if isFirst {
				close(started)
				<-release
			}
			mu.Lock()
			exposed = append(exposed, args[3])
			models = []string{args[3]}
			mu.Unlock()
		}
		return nil, nil
	}

	a.serial.Lock()
	a.connected = true
	a.status = &Status{LLM: &LLMServer{State: modelReady, Online: true, Alias: "Model-A"}}
	a.syncMagpie()
	a.serial.Unlock()
	<-started

	a.serial.Lock()
	a.status = &Status{LLM: &LLMServer{State: modelReady, Online: true, Alias: "Model-B"}}
	a.syncMagpie()
	a.serial.Unlock()
	close(release)

	waitMagpieIdle(t, a)
	mu.Lock()
	defer mu.Unlock()
	if !reflect.DeepEqual(exposed, []string{"Model-A", "Model-B"}) {
		t.Fatalf("expected dirty rerun to converge to Model-B, got %v", exposed)
	}
}

func TestMagpieSyncSkipsUncertaintyAndBacksOffOnError(t *testing.T) {
	a := fakeApp(t)
	a.serial = &sync.Mutex{}
	var runs int
	a.magpieSync.exeFn = func() string { return "magpie" }
	a.magpieSync.findFn = func(bases ...string) []MagpieProbe {
		return []MagpieProbe{{ProviderID: "p1", ProviderName: "P1", BaseURL: "http://qwen.example.ts.net:443/v1", ListOff: true, Models: []string{"Old"}}}
	}
	a.magpieSync.execFn = func(exe string, args ...string) ([]byte, error) {
		runs++
		return nil, errors.New("boom")
	}

	// Transient disconnect with unknown account active count must not touch Magpie.
	a.serial.Lock()
	a.connected = false
	a.status = nil
	a.access = Access{}
	a.acct = Account{Known: true, LoggedIn: true, Active: 1}
	a.syncMagpie()
	a.serial.Unlock()
	waitMagpieIdle(t, a)
	if runs != 0 {
		t.Fatalf("uncertainty must not mutate Magpie, got %d runs", runs)
	}

	// Signed-out account with Active == 0 is also uncertain.
	a.serial.Lock()
	a.acct = Account{Known: true, LoggedIn: false, Active: 0}
	a.syncMagpie()
	a.serial.Unlock()
	waitMagpieIdle(t, a)
	if runs != 0 {
		t.Fatalf("logged-out account must not clear Magpie, got %d runs", runs)
	}

	// Confirmed signed-in account with 0 active instances clears (and backs off after failure).
	a.serial.Lock()
	a.acct = Account{Known: true, LoggedIn: true, Active: 0}
	a.syncMagpie()
	a.serial.Unlock()
	waitMagpieIdle(t, a)
	if runs != 1 {
		t.Fatalf("expected 1 run, got %d", runs)
	}
	a.serial.Lock()
	a.syncMagpie()
	a.serial.Unlock()
	waitMagpieIdle(t, a)
	if runs != 1 {
		t.Fatalf("expected backoff after failure, got %d runs", runs)
	}
}

func TestReadRunnersReadsOptionalMagpieSpecWithMMProjFallback(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "colab_kernel_runners.json")
	content := `{
		"new": {"slug":"new","alias":"New-A","files":[{"name":"a.gguf","size":1,"role":"main"}],"context":262144,"max_output":65536,"vision":false,"reasoning":"","code":""},
		"old": {"slug":"old","alias":"Old-A","files":[{"name":"m.gguf","size":1,"role":"main"},{"name":"mm.gguf","size":1,"role":"mmproj"}],"code":""}
	}`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	runners, err := readRunners(path)
	if err != nil {
		t.Fatal(err)
	}
	cat := catalogFrom(runners)
	var byID = map[string]Model{}
	for _, m := range cat {
		byID[m.ID] = m
	}
	newSpec := magpieSpecFor(ptr(byID["new"]), 0)
	if newSpec.Context != 262144 || newSpec.MaxOutput != 65536 || !newSpec.HasVision || newSpec.Vision || !newSpec.HasReasoning || newSpec.Reasoning != "" {
		t.Fatalf("new runner spec mismatch: %+v", newSpec)
	}
	oldSpec := magpieSpecFor(ptr(byID["old"]), 131072)
	if oldSpec.Context != 131072 || oldSpec.MaxOutput != 65536 || !oldSpec.HasVision || !oldSpec.Vision || oldSpec.HasReasoning {
		t.Fatalf("old runner fallback mismatch: %+v", oldSpec)
	}
}

func ptr[T any](v T) *T { return &v }
