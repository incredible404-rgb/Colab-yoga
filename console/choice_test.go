package main

import (
	"testing"
	"time"
)

func TestChoosingAGPUSavesItAndFollowsTheTopBar(t *testing.T) {
	if len(gpuOptions) != len(gpuChoices) {
		t.Fatal("an option for each GPU")
	}
	for i, o := range gpuOptions {
		if o.name != gpuChoices[i] || o.note == "" {
			t.Errorf("option %d is %+v, want %s and its memory", i, o, gpuChoices[i])
		}
	}
	a := fakeApp(t)
	stateIdle(a)
	a.page = "connection"
	tt := show(t, a, 1024, 640)
	if err := tt.Click("A100"); err != nil || a.gpu != "A100" {
		t.Fatalf("choosing A100: %v, gpu %q", err, a.gpu)
	}
	tt.Advance(2 * time.Second)
	if !tt.Checked("A100") || tt.Checked("G4") || tt.moving() {
		t.Errorf("A100 must be the one chosen, at rest: A100 %v, G4 %v", tt.Checked("A100"), tt.Checked("G4"))
	}
	a.gpu = "T4" // from the wake button's menu
	tt.Frame()
	if !tt.Checked("T4") || str(a.set.Load(), "wakeGPUChoiceV2", "") != "A100" {
		t.Error("the row must follow a choice made elsewhere, and not save it as its own")
	}
	if r, ok := tt.Find("T4"); !ok || r.X+r.W > 1024 {
		t.Errorf("the row must fit the narrow window: %+v", r)
	}
}
