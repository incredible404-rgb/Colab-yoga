package main

import (
	"errors"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const testLink = "https://huggingface.co/someone/M-GGUF"

// answer is what model_inspect says of a repository: one version too large, two that fit.
func answer() map[string]any {
	choice := func(id string, gb float64, fits bool, context float64, why string) any {
		return map[string]any{"id": id, "quant": id, "size_gb": gb, "need_gb": gb + 9, "fits": fits, "context": context, "why": why}
	}
	return map[string]any{"ok": true, "repo": "someone/M-GGUF", "recommended": "Q8_0", "choices": []any{
		choice("Q4_K_M", 21.4, true, 262144, ""), choice("Q8_0", 38.6, true, 262144, ""), choice("BF16", 104.2, false, 0, "显存不够")}}
}

func TestALinkIsCheckedAndTheBestVersionPicked(t *testing.T) {
	a := fakeApp(t)
	tt := show(t, a, 1100, 760)
	if err := tt.Click("管理模型"); err != nil || !a.add.open.Peek() {
		t.Fatalf("the rail must open the dialog: %v", err)
	}
	tt.Advance(time.Second)
	if !tt.Focused("模型链接") {
		t.Error("the link is what to type first")
	}
	tt.Type(testLink)
	if err := tt.Click("检查"); err != nil || a.add.busy != "inspect" {
		t.Fatalf("checking the link: %v, busy %q", err, a.add.busy)
	}
	a.finishInspect(testLink, answer(), nil)
	tt.Frame()
	tt.Advance(time.Second)
	if a.add.pick != "Q8_0" || a.add.variants[0].ID != "Q8_0" || a.add.variants[2].ID != "BF16" {
		t.Errorf("the recommended first and picked, what does not fit last: %q %+v", a.add.pick, a.add.variants)
	}
	for _, want := range []string{"someone/M-GGUF", "推荐", "上下文 256K", "39 GB", "放不下"} {
		if !tt.HasText(want) {
			t.Errorf("%q is not shown", want)
		}
	}
	if err := tt.Click("选择 Q4_K_M"); err != nil || a.add.pick != "Q4_K_M" {
		t.Errorf("another version: %v, picked %q", err, a.add.pick)
	}
	if err := tt.Click("添加所选版本"); err != nil || a.add.busy != "add" {
		t.Errorf("adding it: %v, busy %q", err, a.add.busy)
	}
}

func TestAnAddedModelShowsUpAndCanBeTakenOff(t *testing.T) {
	a := fakeApp(t)
	tt := show(t, a, 1100, 760)
	a.add.open.Set(true)
	a.add.busy = "add"
	writeRunners(t, a.paths.ConfigDir, append(shippedRunners[:len(shippedRunners):len(shippedRunners)],
		fixtureRunner{"m-q8-0", "M-Q8_0", []int64{38_600_000_000}, ""}))
	a.finishAdd(map[string]any{"ok": true, "slug": "m-q8-0", "name": "M (Q8_0)"}, nil)
	tt.Frame()
	tt.Advance(time.Second)
	if a.add.open.Peek() || a.modelByID("m-q8-0") == nil || !tt.HasText("M (Q8_0)") {
		t.Fatal("the dialog closes and the rail shows the model at once")
	}
	a.add.open.Set(true)
	tt.Advance(time.Second)
	if _, ok := tt.Find("移除 M (Q8_0)"); !ok {
		t.Fatal("a model added here can be removed")
	}
	a.finishList(map[string]any{"ok": false, "state": "outdated", "error": "旧"}, nil)
	tt.Frame()
	own := a.modelByID("qwen38-huihui-v2").Name
	_ = tt.Click("移除 " + own)
	tt.Advance(time.Second)
	if tt.HasText("移除 " + own + "？") {
		t.Error("one of the other project's own cannot, where that project is too old for it")
	}
	a.status.LLM.ModelID, a.status.LLM.Alias = "m-q8-0", "M-Q8_0"
	tt.Frame()
	_ = tt.Click("移除 M (Q8_0)")
	tt.Advance(time.Second)
	if tt.HasText("以后贴同一个链接") {
		t.Error("a model that runs must not be removable")
	}
	a.status.LLM.ModelID, a.status.LLM.Alias = "gemma4-31b", "Gemma-4-31B-it-ARA-Heretic-Q8_0"
	tt.Frame()
	if err := tt.Click("移除 M (Q8_0)"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if !tt.HasText("以后贴同一个链接") {
		t.Error("removing asks first")
	}
}

func TestTheOthersOwnModelsAreRemovedAndPutBack(t *testing.T) {
	a := fakeApp(t)
	tt := show(t, a, 1100, 760)
	m := *a.modelByID("glm53-flash")
	if err := tt.RightClick(m.Name); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("移除…"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if !tt.HasText("移除 " + m.Name + "？") {
		t.Fatal("the row's menu asks first")
	}
	if err := tt.Click("移除"); err != nil || a.add.busy != "remove" {
		t.Fatalf("%v, busy %q", err, a.add.busy)
	}
	a.finishRemove(m, map[string]any{"ok": false, "error": "没能写出模型清单。"}, nil)
	if a.toast != "没能写出模型清单。" || a.modelByID(m.ID) == nil {
		t.Errorf("with the dialog closed a failure is said in the window: %q", a.toast)
	}
	writeRunners(t, a.paths.ConfigDir, shippedRunners[:3])
	a.finishRemove(m, map[string]any{"ok": true, "slug": m.ID, "magpie": "failed"}, nil)
	if last := a.logs[len(a.logs)-1]; !strings.Contains(last, m.Alias) {
		t.Errorf("what is left in Magpie is said: %q", last)
	}
	if a.modelByID(m.ID) != nil || len(a.add.removed) != 1 {
		t.Fatalf("gone from the list, kept to put back: %+v", a.add.removed)
	}

	a.openManage()
	a.finishList(map[string]any{"ok": true, "removed": []any{map[string]any{"slug": m.ID, "name": m.Name}}}, nil)
	tt.Frame()
	tt.Advance(time.Second)
	if err := tt.Click("放回 " + m.Name); err != nil || a.add.busy != "restore" {
		t.Fatalf("%v, busy %q", err, a.add.busy)
	}
	writeRunners(t, a.paths.ConfigDir, shippedRunners)
	a.finishRestore(map[string]any{"ok": true, "slug": m.ID, "name": m.Name}, nil)
	tt.Frame()
	tt.Advance(time.Second)
	if _, offered := tt.Find("放回 " + m.Name); offered || a.modelByID(m.ID) == nil || len(a.add.removed) != 0 {
		t.Error("back on the list, and no longer among the removed")
	}
	if err := tt.Click("移除 " + m.Name); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if !hasTextPart(tt, "放回来") {
		t.Error("the dialog can remove it too, now that the project said so")
	}
}

func TestAnOlderHelperLeavesItsOwnModelsAlone(t *testing.T) {
	a := fakeApp(t)
	a.add.manages = true
	a.finishList(map[string]any{"ok": false, "state": "outdated", "error": "旧"}, nil)
	own, mine := *a.modelByID("glm53-flash"), Model{ID: "x", Added: true}
	if a.add.err != "" || a.add.noHelper || !strings.Contains(a.cannotRemove(own), "更新") || a.cannotRemove(mine) != "" {
		t.Errorf("no error for the dialog, only its own stay: %+v", a.add)
	}
	a.finishList(map[string]any{"ok": false, "error": "removed_models.json 读不了"}, nil)
	if a.cannotRemove(own) != "removed_models.json 读不了" {
		t.Errorf("the reason is the one given: %q", a.cannotRemove(own))
	}
	a.finishList(map[string]any{"ok": true}, nil)
	if a.cannotRemove(own) != "" {
		t.Errorf("able again: %q", a.cannotRemove(own))
	}
	a.status.IsLoading = true // not from here: nobody knows which model
	if a.cannotRemove(own) == "" || a.cannotRemove(mine) == "" {
		t.Error("the model being loaded may be this one")
	}
}

func TestWhyALinkCannotBeAdded(t *testing.T) {
	a := fakeApp(t)
	tt := show(t, a, 1100, 760)
	a.add.open.Set(true)
	a.finishInspect(testLink, map[string]any{"ok": false, "error": "这个页面没有能用的 GGUF 文件。",
		"suggestions": []any{map[string]any{"repo": "x/M-GGUF", "downloads": 32000.0}}}, nil)
	tt.Frame()
	tt.Advance(time.Second)
	if !tt.HasText("没有能用的 GGUF") || !tt.HasText("3.2 万次下载") {
		t.Errorf("the reason and the way on: %q", tt.Texts())
	}
	if err := tt.Click("检查 x/M-GGUF"); err != nil || a.add.link.Peek() != "x/M-GGUF" || a.add.busy != "inspect" {
		t.Errorf("an offer is checked with a click: %v, %q, %q", err, a.add.link.Peek(), a.add.busy)
	}
	a.finishInspect("x/M-GGUF", map[string]any{"ok": false, "state": "absent", "error": "没找到 colab-gpu-llm-service。"}, nil)
	tt.Frame()
	tt.Advance(time.Second)
	if _, ok := tt.Find("打开项目页"); !ok || len(a.add.offers) != 0 {
		t.Error("without the other project the dialog leads to it")
	}
	a.finishInspect("x", nil, errors.New("bridge timed out"))
	if a.add.err == "" || a.add.noHelper || a.add.busy != "" {
		t.Errorf("a bridge that fails must leave the dialog usable: %+v", a.add)
	}
}

func TestTheInstanceGetsTheNewList(t *testing.T) {
	a := fakeApp(t)
	mine := a.catalogSHA
	if len(mine) != 16 {
		t.Fatalf("the list must have a name: %q", mine)
	}
	if a.listBehind() {
		t.Error("an old server that says nothing has the list it was woken with")
	}
	a.status.RunnersSHA = mine
	if a.listBehind() {
		t.Error("the same list")
	}
	a.status.RunnersSHA = "0123456789abcdef"
	if !a.listBehind() {
		t.Error("another list on the instance")
	}
	a.finishPush(mine, map[string]any{"ok": false, "error": "x"}, nil)
	if !a.listBehind() {
		t.Error("a failed upload changes nothing")
	}
	a.finishPush(mine, map[string]any{"ok": true, "state": "sent"}, nil)
	if a.listBehind() {
		t.Error("sent once: wait for the instance to say so")
	}
	st := *a.status
	st.RunnersSHA = mine
	a.applyStatus(&st)
	if a.listDiffers() {
		t.Error("it has arrived")
	}
	st.RunnersSHA = "fedcba9876543210" // another computer's console sent its own
	a.applyStatus(&st)
	if a.listBehind() || !a.listDiffers() {
		t.Error("two consoles must not take turns; a load still sends this one's list")
	}

	// A server from before it said which list it has: a change seen here is what counts.
	st.RunnersSHA = ""
	a.applyStatus(&st)
	writeRunners(t, a.paths.ConfigDir, shippedRunners[:2])
	a.reloadCatalog()
	if a.catalogSHA == mine || !a.listBehind() {
		t.Error("the changed list must be sent")
	}
	a.waking = true
	if a.listBehind() {
		t.Error("a wake brings the list itself")
	}
}

func TestALoadIsNotJudgedBeforeTheInstanceTookIt(t *testing.T) {
	a := fakeApp(t)
	a.status.RunnersSHA = "0123456789abcdef" // the list goes first, which takes seconds
	a.switchTo("qwen38-huihui-v2")
	idle := *a.status
	a.applyStatus(&idle)
	if a.switching != "qwen38-huihui-v2" {
		t.Fatal("a poll from before the load was taken as its end")
	}
	a.asking = false
	a.applyStatus(&idle)
	if a.switching != "" {
		t.Error("once taken, an instance that loads nothing has failed")
	}
}

// TestAddDialogPictures writes the dialog's states as pictures. SNAP_DIR=... go test -run AddDialogPictures
func TestAddDialogPictures(t *testing.T) {
	dir := os.Getenv("SNAP_DIR")
	if dir == "" {
		t.Skip("set SNAP_DIR to write the pictures")
	}
	for _, theme := range []string{"dark", "light"} {
		a := fakeApp(t)
		a.themeName = theme
		tt := show(t, a, 1100, 760)
		snap := func(name string) {
			tt.Frame()
			tt.Advance(1500 * time.Millisecond)
			f, err := os.Create(filepath.Join(dir, name+"_"+theme+".png"))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if err := png.Encode(f, tt.Image()); err != nil {
				t.Fatal(err)
			}
		}
		a.add.open.Set(true)
		snap("empty")
		a.add.link.Set(testLink)
		a.add.busy = "inspect"
		snap("busy")
		a.finishInspect(testLink, answer(), nil)
		snap("versions")
		a.finishInspect(testLink, map[string]any{"ok": false, "error": "这个页面没有能用的 GGUF 文件，多半是原版权重。选一个别人做好的 GGUF 版本：",
			"suggestions": []any{map[string]any{"repo": "unsloth/M-GGUF", "downloads": 40032138.0},
				map[string]any{"repo": "someone-with-a-long-name/M-35B-A3B-Uncensored-Heretic-GGUF", "downloads": 543.0}}}, nil)
		snap("offers")
		a.dropLink()
		writeRunners(t, a.paths.ConfigDir, family())
		a.reloadCatalog()
		a.finishList(map[string]any{"ok": true, "removed": []any{map[string]any{"slug": "x", "name": "Qwen3.8-27B (RVN Heretic BF16)"}}}, nil)
		snap("list")
		a.add.open.Set(false)
		snap("rail")
	}
}
