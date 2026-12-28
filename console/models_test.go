package main

import (
	"fmt"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// fixtureRunner is one entry of a runners file: slug, the alias llama-server reports,
// the shard sizes, and the boot script (with a fake key, to prove it is never surfaced).
type fixtureRunner struct {
	ID, Alias string
	Sizes     []int64
	FQDN      string
}

const fakeSecret = "test-only-runner-secret"

var shippedRunners = []fixtureRunner{
	{"qwen38-huihui-v2", "Huihui-Qwen3.8-Flash-Next-abliterated-v2-UD-Q4_K_XL", []int64{100_000_000_000, 15_000_000_000}, "qwen.fixture.ts.net"},
	{"gemma4-31b", "Gemma-4-31B-it-ARA-Heretic-Q8_0", []int64{34_800_000_000}, "qwen.fixture.ts.net"},
	{"qwen38-27b-rvn", "Qwen3.8-27B-RVN-Heretic-BF16", []int64{56_100_000_000}, "qwen.fixture.ts.net"},
	{"glm53-flash", "GLM-5.3-Flash-Uncensored-GSQ-RCO-Q4", []int64{138_200_000_000}, "qwen.fixture.ts.net"},
}

// fixtureDisplay is the display name, tags and note some fixture entries carry, the way an
// exporter may write them.
var fixtureDisplay = map[string]string{
	"qwen38-huihui-v2": `"name":"Qwen3.8-Flash-Next (Huihui v2)","tags":["125B-A6B MoE","UD-Q4_K_XL","视觉","MTP"],"note":"默认主力 · 104 tok/s",`,
	"gemma4-31b":       `"name":"Gemma-4-31B (ARA Heretic Q8_0)","tags":["31B 稠密","Q8_0","视觉","MTP"],"note":"约 1/3 显存，加载最快",`,
	"qwen38-27b-rvn":   `"name":"Qwen3.8-27B (RVN Heretic BF16)","tags":["27B 稠密","BF16","视觉","MTP"],"note":"原精度双重 ARA 破限",`,
	"glm53-flash":      `"name":"GLM-5.3-Flash (320B-A18B)","tags":["320B-A18B MoE","GSQ-RCO-Q4","视觉","部分专家放内存"],"note":"最大的一个",`,
	"m-q8-0":           `"name":"M (Q8_0)","tags":["Q8_0"],"added":true,`, // added from a link
	"qwen4-35b-a3b":    `"name":"Qwen4-35B-A3B (UD-Q8_K_XL)","tags":["35B-A3B MoE","UD-Q8_K_XL"],"base":"Qwen/Qwen4-35B-A3B",`,
	"qwen4-unbound":    `"name":"Qwen4-35B-A3B Unbound v1.4 (Q8_0)","tags":["35B-A3B MoE","Q8_0"],"base":"qwen/qwen4-35b-a3b","added":true,`,
}

// writeRunners writes a runners file with the entries in this order and returns its path.
func writeRunners(t *testing.T, dir string, runners []fixtureRunner) string {
	t.Helper()
	var parts []string
	for _, r := range runners {
		var files []string
		for i, sz := range r.Sizes {
			files = append(files, fmt.Sprintf(`{"name":"f%d.gguf","size":%d,"role":"main"}`, i, sz))
		}
		code := fmt.Sprintf("API_KEY = '%s'\\nprint('boot')", fakeSecret)
		if r.FQDN != "" {
			code = fmt.Sprintf("SERVICE_FQDN = \\\"%s\\\"\\n", r.FQDN) + code
		}
		parts = append(parts, fmt.Sprintf(`%q:{"slug":%q,"alias":%q,"title":"t",%s"root_dir":"/x","min_vram_mib":1,"files":[%s],"code":"%s"}`,
			r.ID, r.ID, r.Alias, fixtureDisplay[r.ID], strings.Join(files, ","), code))
	}
	path := filepath.Join(dir, "colab_kernel_runners.json")
	if err := os.WriteFile(path, []byte("{"+strings.Join(parts, ",")+"}"), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCatalogFollowsTheRunnersFileInOrderWithItsNames(t *testing.T) {
	path := writeRunners(t, t.TempDir(), shippedRunners)
	runners, err := readRunners(path)
	if err != nil {
		t.Fatal(err)
	}
	cat := catalogFrom(runners)
	if len(cat) != 4 || cat[0].ID != "qwen38-huihui-v2" || cat[3].ID != "glm53-flash" {
		t.Fatalf("catalog order/size: %+v", cat)
	}
	m := cat[0]
	if m.Name != "Qwen3.8-Flash-Next (Huihui v2)" || m.Alias != shippedRunners[0].Alias || len(m.Tags) == 0 || m.Note == "" {
		t.Errorf("a model shows the name, tags and note of its entry, with the file's alias: %+v", m)
	}
	if m.SizeGB < 114.99 || m.SizeGB > 115.01 {
		t.Errorf("size is the sum of the files: %v", m.SizeGB)
	}
}

func TestAModelTheUserAddedIsListedByAliasWithItsSummedSize(t *testing.T) {
	mine := fixtureRunner{"my-70b", "My-70B-Instruct-Q5_K_M", []int64{20_000_000_000, 21_500_000_000}, ""}
	runners, err := readRunners(writeRunners(t, t.TempDir(), append(append([]fixtureRunner{}, shippedRunners[:1]...), mine)))
	if err != nil {
		t.Fatal(err)
	}
	cat := catalogFrom(runners)
	if len(cat) != 2 || cat[1].ID != "my-70b" || cat[1].Name != "My-70B-Instruct-Q5_K_M" || cat[1].Alias != cat[1].Name ||
		len(cat[1].Tags) != 0 || cat[1].SizeGB < 41.4 || cat[1].SizeGB > 41.6 {
		t.Errorf("unknown model: %+v", cat)
	}
}

// family is a list in which two versions of one original stand apart.
func family() []fixtureRunner {
	return []fixtureRunner{{"qwen4-35b-a3b", "Qwen4-35B-A3B-UD-Q8_K_XL", []int64{63_200_000_000}, ""}, shippedRunners[1],
		shippedRunners[3], {"qwen4-unbound", "Qwen4-35B-A3B-Unbound-v1.4-Q8_0", []int64{60_900_000_000}, ""}}
}

func TestVersionsOfOneOriginalStandTogether(t *testing.T) {
	runners, err := readRunners(writeRunners(t, t.TempDir(), family()))
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, m := range catalogFrom(runners) {
		ids = append(ids, m.ID)
	}
	if got := strings.Join(ids, " "); got != "qwen4-35b-a3b qwen4-unbound gemma4-31b glm53-flash" {
		t.Errorf("the lists follow the groups: %s", got)
	}
	groups := groupModels(catalogFrom(runners))
	if len(groups) != 3 || groups[0].Name != "Qwen4-35B-A3B" || len(groups[0].Models) != 2 || len(groups[1].Models) != 1 {
		t.Errorf("one original, however its name is written; no original, no group: %+v", groups)
	}
	if g := groupModels([]Model{{ID: "a", Base: "Qwen/Qwen3-8B-Base"}}); g[0].Name != "Qwen3-8B" {
		t.Errorf("the pretrained release goes by the model's name: %q", g[0].Name)
	}
}

func TestAVersionIsNamedByWhatTellsItApart(t *testing.T) {
	for _, c := range [][3]string{
		{"Qwen4-35B-A3B", "Qwen4-35B-A3B (UD-Q8_K_XL)", "UD-Q8_K_XL"},
		{"Qwen4-35B-A3B", "Qwen4-35B-A3B Unbound v1.4 (Q8_0)", "Unbound v1.4 (Q8_0)"},
		{"gemma-4-31B", "Gemma-4-31B-it (Q8_0)", "it (Q8_0)"},
		{"M", "M (a) (b)", "(a) (b)"},
		{"Qwen4-35B", "Qwen4-35Bx (Q8_0)", "Qwen4-35Bx (Q8_0)"},
		{"Qwen4-35B", "Huihui-Qwen4-35B (Q8_0)", "Huihui-Qwen4-35B (Q8_0)"},
		{"Qwen4-35B", "Qwen4-35B", "Qwen4-35B"}, {"Qwen4-35B", "Qwen4-35B ", "Qwen4-35B "}, {"", "M", "M"},
	} {
		if got := versionName(c[0], c[1]); got != c[2] {
			t.Errorf("%q of %q is %q, want %q", c[1], c[0], got, c[2])
		}
	}
}

func TestTheRailShowsAGroupAsOneCard(t *testing.T) {
	a := fakeApp(t)
	writeRunners(t, a.paths.ConfigDir, family())
	a.reloadCatalog()
	tt := show(t, a, 1100, 760)
	for _, want := range []string{"Qwen4-35B-A3B", "2 个版本", "UD-Q8_K_XL", "Unbound v1.4 (Q8_0)"} {
		if !tt.HasText(want) {
			t.Errorf("%q is not shown: %q", want, tt.Texts())
		}
	}
	if err := tt.Click("切换到 Qwen4-35B-A3B Unbound v1.4 (Q8_0)"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("确认切换"); err != nil || a.switching != "qwen4-unbound" {
		t.Errorf("each version loads from its own row: %v, %q", err, a.switching)
	}
}

func TestGroupCardFoldsAndRemembers(t *testing.T) {
	a := fakeApp(t)
	writeRunners(t, a.paths.ConfigDir, family())
	a.reloadCatalog()
	tt := show(t, a, 1100, 760)
	tt.Advance(2 * time.Second)

	belowBefore, ok := tt.Find("Gemma-4-31B (ARA Heretic Q8_0)")
	if !ok {
		t.Fatalf("card below group not found; texts %q", tt.Texts())
	}

	// Fold the group: its version rows disappear, the card below glides up, and the fold persists.
	if err := tt.Click("收起 Qwen4-35B-A3B"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(40 * time.Millisecond)
	mid, midOK := tt.Find("Gemma-4-31B (ARA Heretic Q8_0)")
	tt.Advance(2 * time.Second)
	if tt.moving() {
		t.Error("folding a group must come to rest")
	}
	for _, want := range []string{"Qwen4-35B-A3B", "2 个版本"} {
		if !tt.HasText(want) {
			t.Errorf("folded group header lacks %q: %q", want, tt.Texts())
		}
	}
	for _, hidden := range []string{"UD-Q8_K_XL", "Unbound v1.4 (Q8_0)"} {
		if tt.HasText(hidden) {
			t.Errorf("folded group still shows %q: %q", hidden, tt.Texts())
		}
	}
	belowAfter, ok := tt.Find("Gemma-4-31B (ARA Heretic Q8_0)")
	if !ok || belowAfter.Y >= belowBefore.Y-60 {
		t.Errorf("folding should reclaim the rows' height: before=%.1f after=%.1f (found %v)", belowBefore.Y, belowAfter.Y, ok)
	}
	if !midOK || mid.Y >= belowBefore.Y-5 || mid.Y <= belowAfter.Y+5 {
		t.Errorf("folding should glide between open and closed: before=%.1f mid=%.1f after=%.1f", belowBefore.Y, mid.Y, belowAfter.Y)
	}
	if got := strSlice(a.set.Load(), "collapsedGroups"); len(got) != 1 || got[0] != "qwen/qwen4-35b-a3b" {
		t.Errorf("folded group not persisted in settings.json: %v", got)
	}

	// A new console reads the persisted fold and opens with the group already folded.
	restarted := newApp(a.paths)
	if !restarted.groupFolded("qwen/qwen4-35b-a3b") {
		t.Error("a restarted console must remember folded groups")
	}

	// While folded, a version that runs still shows a one-line status under the header.
	a.status.LLM.Alias, a.status.LLM.ModelID = "Qwen4-35B-A3B-Unbound-v1.4-Q8_0", "qwen4-unbound"
	tt.Frame()
	tt.Advance(2 * time.Second)
	if !tt.HasText("Unbound v1.4 (Q8_0)") || tt.HasText("UD-Q8_K_XL") {
		t.Errorf("folded group with a running version should show only that version: %q", tt.Texts())
	}

	// Switching to another version in the folded group surfaces the loading version instead.
	a.switching = "qwen4-35b-a3b"
	tt.Frame()
	tt.Advance(time.Second)
	if !tt.HasText("UD-Q8_K_XL") || !tt.HasText("加载中") || tt.HasText("Unbound v1.4 (Q8_0)") {
		t.Errorf("folded group with a loading version should show it: %q", tt.Texts())
	}
	a.switching = ""
	a.status.LLM.Alias, a.status.LLM.ModelID = "Gemma-4-31B-it-ARA-Heretic-Q8_0", "gemma4-31b"
	tt.Frame()
	tt.Advance(2 * time.Second)

	// Expand again: rows return and settings.json clears the fold.
	if err := tt.Click("展开 Qwen4-35B-A3B"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(2 * time.Second)
	if tt.moving() {
		t.Error("expanding a group must come to rest")
	}
	for _, want := range []string{"UD-Q8_K_XL", "Unbound v1.4 (Q8_0)"} {
		if !tt.HasText(want) {
			t.Errorf("expanded group lacks %q: %q", want, tt.Texts())
		}
	}
	if got := strSlice(a.set.Load(), "collapsedGroups"); len(got) != 0 {
		t.Errorf("expanding should clear collapsedGroups: %v", got)
	}

	// Under reduce motion, folding settles immediately.
	tt.SetReduceMotion(true)
	if err := tt.Click("收起 Qwen4-35B-A3B"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if tt.moving() || tt.HasText("UD-Q8_K_XL") {
		t.Errorf("reduce motion fold: moving=%v texts=%q", tt.moving(), tt.Texts())
	}

	// If a folded group drops to one version, that sole model is shown normally, not hidden.
	writeRunners(t, a.paths.ConfigDir, []fixtureRunner{family()[0], shippedRunners[1]})
	later := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(filepath.Join(a.paths.ConfigDir, "colab_kernel_runners.json"), later, later)
	a.reloadCatalog()
	tt.Frame()
	tt.Advance(time.Second)
	if !tt.HasText("Qwen4-35B-A3B (UD-Q8_K_XL)") {
		t.Errorf("a group narrowed to one version must not stay hidden: %q", tt.Texts())
	}
}

func TestHideSeriesInRailAndRestore(t *testing.T) {
	a := fakeApp(t)
	writeRunners(t, a.paths.ConfigDir, family())
	a.reloadCatalog()
	tt := show(t, a, 1200, 800)
	tt.Advance(2 * time.Second)

	// Right-clicking a multi-version group header hides the whole series at once with an Undo.
	if err := tt.RightClick("收起 Qwen4-35B-A3B"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("在侧栏隐藏这个系列"); err != nil {
		t.Fatalf("%v; menu %q", err, tt.Menu())
	}
	tt.Advance(2 * time.Second)
	if tt.moving() {
		t.Error("hiding a series must come to rest")
	}
	if tt.HasText("UD-Q8_K_XL") || tt.HasText("Unbound v1.4 (Q8_0)") {
		t.Errorf("hidden series versions must leave the rail: %q", tt.Texts())
	}
	if !tt.HasText("已隐藏 1 个系列") {
		t.Errorf("hidden tray must appear: %q", tt.Texts())
	}

	// Undo toast brings the just-hidden series right back.
	if err := tt.Click("撤销"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(2 * time.Second)
	if !tt.HasText("UD-Q8_K_XL") || tt.HasText("已隐藏") {
		t.Errorf("undo toast should restore the hidden series: %q", tt.Texts())
	}

	// Hide both the multi-version series and a base-less solo model (leading-space key), and verify persistence.
	if err := tt.RightClick("收起 Qwen4-35B-A3B"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("在侧栏隐藏这个系列"); err != nil {
		t.Fatal(err)
	}
	if err := tt.RightClick("GLM-5.3-Flash (320B-A18B)"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("在侧栏隐藏"); err != nil {
		t.Fatalf("%v; menu %q", err, tt.Menu())
	}
	tt.Advance(2 * time.Second)
	if !tt.HasText("已隐藏 2 个系列") || tt.HasExactText("GLM-5.3-Flash (320B-A18B)") {
		t.Errorf("both hidden series should move to tray: %q", tt.Texts())
	}
	restarted := newApp(a.paths)
	if !restarted.groupHidden("qwen/qwen4-35b-a3b") || !restarted.groupHidden(" glm53-flash") {
		t.Errorf("restarted console must keep both base-keyed and solo hidden groups: %+v", restarted.hidden)
	}

	// A running model cannot be hidden from the rail.
	if a.cannotHide(modelGroup{Key: " gemma4-31b", Models: []Model{*a.modelByID("gemma4-31b")}}) == "" {
		t.Error("a running model must not be hideable")
	}

	// If a version inside a hidden series starts running, the series surfaces in the rail automatically.
	a.status.LLM.Alias, a.status.LLM.ModelID = "Qwen4-35B-A3B-Unbound-v1.4-Q8_0", "qwen4-unbound"
	tt.Frame()
	tt.Advance(2 * time.Second)
	if !tt.HasText("Unbound v1.4 (Q8_0)") || !tt.HasText("已隐藏 1 个系列") {
		t.Errorf("a hidden series whose version runs must surface in the rail: %q", tt.Texts())
	}
	// Switching back returns it cleanly to the hidden tray.
	a.status.LLM.Alias, a.status.LLM.ModelID = "Gemma-4-31B-it-ARA-Heretic-Q8_0", "gemma4-31b"
	tt.Frame()
	tt.Advance(2 * time.Second)
	if !tt.HasText("已隐藏 2 个系列") {
		t.Errorf("switching away should leave the hidden preference intact: %q", tt.Texts())
	}

	// Expanding the tray lets the user bring hidden series back in one click.
	if err := tt.Click("查看已隐藏的模型"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(2 * time.Second)
	if err := tt.Click("显示 Qwen4-35B-A3B"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(2 * time.Second)
	if !tt.HasText("UD-Q8_K_XL") || !tt.HasText("已隐藏 1 个系列") {
		t.Errorf("restoring one series should bring it back: %q", tt.Texts())
	}
	if err := tt.Click("显示 GLM-5.3-Flash (320B-A18B)"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(2 * time.Second)
	if tt.HasText("已隐藏") || a.hiddenOpen || tt.moving() {
		t.Errorf("restoring the last hidden series must close and hide the tray cleanly: open=%v moving=%v texts=%q",
			a.hiddenOpen, tt.moving(), tt.Texts())
	}
	if got := readGroupSet(a.set.Load(), "hiddenGroups"); len(got) != 0 {
		t.Errorf("restoring all series should clear hiddenGroups: %+v", got)
	}
}

func TestHideSingleVersionInGroupAndRestore(t *testing.T) {
	a := fakeApp(t)
	writeRunners(t, a.paths.ConfigDir, family())
	a.reloadCatalog()
	tt := show(t, a, 1200, 800)
	tt.Advance(2 * time.Second)

	// Right-clicking one version inside a multi-version group hides only that version.
	if err := tt.RightClick("Unbound v1.4 (Q8_0)"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("隐藏这个版本"); err != nil {
		t.Fatalf("%v; menu %q", err, tt.Menu())
	}
	tt.Advance(2 * time.Second)
	if tt.HasExactText("Unbound v1.4 (Q8_0)") {
		t.Errorf("individually hidden version must leave the rail: %q", tt.Texts())
	}
	if !tt.HasText("Qwen4-35B-A3B (UD-Q8_K_XL)") || !tt.HasText("已隐藏 1 个版本") {
		t.Errorf("sibling should remain visible and tray should count the version: %q", tt.Texts())
	}

	// Undo restores the version cleanly.
	if err := tt.Click("撤销"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(2 * time.Second)
	if !tt.HasText("Unbound v1.4 (Q8_0)") || tt.HasText("已隐藏") {
		t.Errorf("undo should restore the version: %q", tt.Texts())
	}

	// Hide again and verify persistence across restart + auto-surface while running.
	if err := tt.RightClick("Unbound v1.4 (Q8_0)"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("隐藏这个版本"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(2 * time.Second)
	restarted := newApp(a.paths)
	if !restarted.modelHidden("qwen4-unbound") {
		t.Errorf("restarted console must keep hiddenModels: %+v", restarted.hiddenModels)
	}
	a.status.LLM.Alias, a.status.LLM.ModelID = "Qwen4-35B-A3B-Unbound-v1.4-Q8_0", "qwen4-unbound"
	tt.Frame()
	tt.Advance(2 * time.Second)
	if !tt.HasExactText("Unbound v1.4 (Q8_0)") || tt.HasExactText("已隐藏 1 个版本") {
		t.Errorf("hidden version that starts running must surface in the rail: %q", tt.Texts())
	}
	a.status.LLM.Alias, a.status.LLM.ModelID = "Gemma-4-31B-it-ARA-Heretic-Q8_0", "gemma4-31b"
	tt.Frame()
	tt.Advance(2 * time.Second)

	// Restore from the bottom hidden tray in one click.
	if err := tt.Click("查看已隐藏的模型"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(2 * time.Second)
	if err := tt.Click("显示 Qwen4-35B-A3B Unbound v1.4 (Q8_0)"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(2 * time.Second)
	if !tt.HasText("Unbound v1.4 (Q8_0)") || tt.HasText("已隐藏") {
		t.Errorf("restoring the last hidden version must clear the tray: %q", tt.Texts())
	}
}

func TestPinAndReorderSeriesAndVersions(t *testing.T) {
	a := fakeApp(t)
	writeRunners(t, a.paths.ConfigDir, family())
	a.reloadCatalog()
	tt := show(t, a, 1200, 800)
	tt.Advance(2 * time.Second)

	// Star-pinning a solo card elevates it immediately and glides it monotonically to the top.
	glmBefore, _ := tt.Find("GLM-5.3-Flash (320B-A18B)")
	if err := tt.Click("置顶 GLM-5.3-Flash (320B-A18B)"); err != nil {
		t.Fatal(err)
	}
	if a.flyingGroup != " glm53-flash" || a.flyPhase != 1 {
		t.Errorf("pinning a card should elevate it during flight: flyingGroup=%q phase=%d", a.flyingGroup, a.flyPhase)
	}
	tt.Advance(60 * time.Millisecond)
	glm60, _ := tt.Find("GLM-5.3-Flash (320B-A18B)")
	tt.Advance(70 * time.Millisecond)
	glm130, _ := tt.Find("GLM-5.3-Flash (320B-A18B)")
	tt.Advance(90 * time.Millisecond)
	glm220, _ := tt.Find("GLM-5.3-Flash (320B-A18B)")
	a.settleFlight()
	tt.Frame()
	tt.Advance(2 * time.Second)
	vis := a.visibleGroups()
	if len(vis) < 2 || vis[0].Key != " glm53-flash" {
		t.Fatalf("pinned solo card must be first: %+v", vis)
	}
	glmBox, ok1 := tt.Find("GLM-5.3-Flash (320B-A18B)")
	qwenBox, ok2 := tt.Find("Qwen4-35B-A3B")
	if !ok1 || !ok2 || glmBox.Y >= qwenBox.Y {
		t.Errorf("pinned card should render above unpinned: glm=%.1f qwen=%.1f", glmBox.Y, qwenBox.Y)
	}
	if !(glmBefore.Y > glm60.Y && glm60.Y > glm130.Y && glm130.Y > glm220.Y && glm220.Y >= glmBox.Y-2) {
		t.Errorf("pinned card should glide monotonically along critically-damped curve: before=%.1f t60=%.1f t130=%.1f t220=%.1f after=%.1f",
			glmBefore.Y, glm60.Y, glm130.Y, glm220.Y, glmBox.Y)
	}

	// Star-pinning a version inside a multi-version group elevates it without shifting the group box.
	qwenHeaderBefore, _ := tt.Find("收起 Qwen4-35B-A3B")
	uBefore, _ := tt.Find("Unbound v1.4 (Q8_0)")
	if err := tt.Click("置顶 Qwen4-35B-A3B Unbound v1.4 (Q8_0)"); err != nil {
		t.Fatal(err)
	}
	if a.flyingModel != "qwen4-unbound" || a.flyPhase != 1 {
		t.Errorf("pinning a version should elevate it during flight: flyingModel=%q phase=%d", a.flyingModel, a.flyPhase)
	}
	tt.Advance(60 * time.Millisecond)
	u60, _ := tt.Find("Unbound v1.4 (Q8_0)")
	qwenHeader60, _ := tt.Find("收起 Qwen4-35B-A3B")
	tt.Advance(70 * time.Millisecond)
	u130, _ := tt.Find("Unbound v1.4 (Q8_0)")
	qwenHeader130, _ := tt.Find("收起 Qwen4-35B-A3B")
	a.settleFlight()
	tt.Frame()
	tt.Advance(2 * time.Second)
	qg := a.visibleGroup("qwen/qwen4-35b-a3b")
	if len(qg.Models) != 2 || qg.Models[0].ID != "qwen4-unbound" {
		t.Fatalf("pinned version must be first in its group: %+v", qg.Models)
	}
	uBox, okU := tt.Find("Unbound v1.4 (Q8_0)")
	qBox, okQ := tt.Find("UD-Q8_K_XL")
	if !okU || !okQ || uBox.Y >= qBox.Y {
		t.Errorf("pinned version should render above sibling: unbound=%.1f ud=%.1f", uBox.Y, qBox.Y)
	}
	if qwenHeader60.Y != qwenHeaderBefore.Y || qwenHeader130.Y != qwenHeaderBefore.Y {
		t.Errorf("pinning a version must not shift the outer series box: before=%.1f t60=%.1f t130=%.1f",
			qwenHeaderBefore.Y, qwenHeader60.Y, qwenHeader130.Y)
	}
	if !(uBefore.Y > u60.Y && u60.Y > u130.Y && u130.Y >= uBox.Y-2) {
		t.Errorf("pinned version should glide monotonically without bounce: before=%.1f t60=%.1f t130=%.1f after=%.1f",
			uBefore.Y, u60.Y, u130.Y, uBox.Y)
	}

	// Unpin both and reorder via context menu + drag helper; verify persistence across restart.
	if err := tt.Click("取消置顶 GLM-5.3-Flash (320B-A18B)"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("取消置顶 Qwen4-35B-A3B Unbound v1.4 (Q8_0)"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(2 * time.Second)

	// Pinning an item already at the top skips flight elevation while still pinning it.
	if err := tt.Click("置顶 Qwen4-35B-A3B"); err != nil {
		t.Fatal(err)
	}
	if a.flyPhase != 0 || !a.groupPinned("qwen/qwen4-35b-a3b") {
		t.Errorf("pinning already-first card should not elevate: phase=%d pinned=%v", a.flyPhase, a.groupPinned("qwen/qwen4-35b-a3b"))
	}
	if err := tt.Click("取消置顶 Qwen4-35B-A3B"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(2 * time.Second)

	if err := tt.RightClick("Unbound v1.4 (Q8_0)"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("上移"); err != nil {
		t.Fatalf("%v; menu %q", err, tt.Menu())
	}
	a.settleFlight()
	tt.Frame()
	tt.Advance(2 * time.Second)
	if got := a.visibleGroup("qwen/qwen4-35b-a3b").Models[0].ID; got != "qwen4-unbound" {
		t.Errorf("moving version up should put it first: %q", got)
	}

	a.reorderGroup(" glm53-flash", "qwen/qwen4-35b-a3b")
	a.settleFlight()
	tt.Frame()
	tt.Advance(2 * time.Second)
	if got := a.visibleGroups()[0].Key; got != " glm53-flash" {
		t.Errorf("drag reorderGroup should move target to top: %q", got)
	}

	restarted := newApp(a.paths)
	if restarted.visibleGroups()[0].Key != " glm53-flash" ||
		restarted.visibleGroup("qwen/qwen4-35b-a3b").Models[0].ID != "qwen4-unbound" {
		t.Errorf("restarted console must preserve custom groupOrder and modelOrder: groups=%+v qwen=%+v",
			restarted.visibleGroups(), restarted.visibleGroup("qwen/qwen4-35b-a3b").Models)
	}
}

// TestPinFlightSnapshots writes mid-flight and settled rail PNGs when SNAP_DIR is set.
func TestPinFlightSnapshots(t *testing.T) {
	dir := os.Getenv("SNAP_DIR")
	if dir == "" {
		t.Skip("set SNAP_DIR to write pin flight screenshots")
	}
	save := func(tt *window, name string) {
		t.Helper()
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}
	for _, theme := range []string{"dark", "light"} {
		a := fakeApp(t)
		a.themeName = theme
		writeRunners(t, a.paths.ConfigDir, family())
		a.reloadCatalog()
		tt := show(t, a, 1200, 800)
		tt.Advance(2 * time.Second)

		if err := tt.Click("置顶 Qwen4-35B-A3B Unbound v1.4 (Q8_0)"); err != nil {
			t.Fatal(err)
		}
		tt.Advance(110 * time.Millisecond)
		save(tt, "pin_version_midflight_"+theme)
		a.settleFlight()
		tt.Frame()
		tt.Advance(2 * time.Second)

		if err := tt.Click("置顶 GLM-5.3-Flash (320B-A18B)"); err != nil {
			t.Fatal(err)
		}
		tt.Advance(110 * time.Millisecond)
		save(tt, "pin_card_midflight_"+theme)
		a.settleFlight()
		tt.Frame()
		tt.Advance(2 * time.Second)
		save(tt, "pin_settled_"+theme)
	}
}

func TestTheScriptsKeysAreNeverKept(t *testing.T) {
	runners, err := readRunners(writeRunners(t, t.TempDir(), shippedRunners))
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprintf("%+v %+v", runners, catalogFrom(runners)); strings.Contains(got, fakeSecret) {
		t.Errorf("a runner script leaked into the parsed data: %s", got)
	}
}

func TestOddRunnersFiles(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{"array": `[1,2]`, "empty": ``, "junk": `{"a":`} {
		p := filepath.Join(dir, name+".json")
		_ = os.WriteFile(p, []byte(body), 0o644)
		if rs, _ := readRunners(p); len(catalogFrom(rs)) != 0 {
			t.Errorf("%s: %+v", name, rs)
		}
	}
	p := filepath.Join(dir, "mixed.json")
	_ = os.WriteFile(p, []byte(`{"bad":7,"good":{"alias":"A","files":[{"size":2e9}]},"":{"alias":"nameless"}}`), 0o644)
	rs, err := readRunners(p)
	if err != nil || len(rs) != 1 || rs[0].ID != "good" || rs[0].Alias != "A" || rs[0].SizeBytes != 2e9 {
		t.Errorf("entries that are not runners are skipped, the key is the id when there is no slug: %+v %v", rs, err)
	}
}

func TestTailnetHostFromTheRunners(t *testing.T) {
	dir := t.TempDir()
	p := Paths{Runners: []string{writeRunners(t, dir, shippedRunners)}}
	if got := defaultTailscaleURL(p); got != "http://qwen.fixture.ts.net:443" {
		t.Errorf("SERVICE_FQDN: %q", got)
	}
	// No SERVICE_FQDN line: any *.ts.net host in the scripts will do, not only *.tailNNN.ts.net.
	only := filepath.Join(dir, "other.json")
	_ = os.WriteFile(only, []byte(`{"m":{"alias":"A","code":"url = 'http://llm.mytailnet.example-corp.ts.net:8081/v1'"}}`), 0o644)
	if got := defaultTailscaleURL(Paths{Runners: []string{only}}); got != "http://llm.mytailnet.example-corp.ts.net:443" {
		t.Errorf("any ts.net host: %q", got)
	}
	// SERVICE_FQDN beats another ts.net host mentioned earlier in the script.
	both := filepath.Join(dir, "both.json")
	_ = os.WriteFile(both, []byte(`{"m":{"alias":"A","code":"# see node.tailabc.ts.net\nSERVICE_FQDN = 'svc.tailabc.ts.net'"}}`), 0o644)
	if got := defaultTailscaleURL(Paths{Runners: []string{both}}); got != "http://svc.tailabc.ts.net:443" {
		t.Errorf("SERVICE_FQDN wins: %q", got)
	}
	none := filepath.Join(dir, "none.json")
	_ = os.WriteFile(none, []byte(`{"m":{"alias":"A","code":"print(1)"}}`), 0o644)
	if got := defaultTailscaleURL(Paths{Runners: []string{none}}); got != "" {
		t.Errorf("nothing to recognise: %q", got)
	}
	if got := defaultTailscaleURL(Paths{}); got != "" {
		t.Errorf("no runners file: %q", got)
	}
}

func TestAccessAddressFromRunnersFillsOnlyAnEmptyOne(t *testing.T) {
	a := fakeApp(t)
	if a.tsURL.Peek() != "http://qwen.example.ts.net:443" { // fakeApp sets its own after newApp
		t.Fatalf("setup: %q", a.tsURL.Peek())
	}
	b := newApp(a.paths)
	if b.tsURL.Peek() != "http://qwen.fixture.ts.net:443" {
		t.Errorf("a new console takes the host the runners name: %q", b.tsURL.Peek())
	}
	_ = b.set.Set(map[string]any{"accessTailscaleURL": "http://typed.by.user.ts.net:443"})
	c := newApp(a.paths)
	if c.tsURL.Peek() != "http://typed.by.user.ts.net:443" {
		t.Errorf("what the user typed wins: %q", c.tsURL.Peek())
	}
}

func TestCatalogReloadsWhenTheFileChangesAndEmptiesWhenItGoes(t *testing.T) {
	a := fakeApp(t)
	if len(a.catalog) != 4 {
		t.Fatalf("start: %d models", len(a.catalog))
	}
	path := a.paths.Runners[0]
	writeRunners(t, filepath.Dir(path), append(append([]fixtureRunner{}, shippedRunners...),
		fixtureRunner{"my-70b", "My-70B", []int64{1_000_000_000}, ""}))
	later := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(path, later, later)
	a.reloadCatalog()
	if len(a.catalog) != 5 || a.modelByAlias("My-70B") == nil {
		t.Errorf("the new model should show: %+v", a.catalog)
	}
	_ = os.Remove(path)
	a.reloadCatalog()
	if len(a.catalog) != 0 {
		t.Errorf("no runners file, no models: %+v", a.catalog)
	}
}

func TestAgentsSeeAnExportWithoutWaitingForAnAccessProbe(t *testing.T) {
	a := fakeApp(t)
	path, before := a.paths.Runners[0], a.catalogSHA
	write := func(data string) {
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"new":{"engine":"strata","alias":"New","code":"` + fakeSecret + `"}}`)
	text, failed := call(t, a, "list_models", "{}")
	if failed || !strings.Contains(text, `"engine":"strata"`) || !strings.Contains(text, `"id":"new"`) ||
		strings.Contains(text, fakeSecret) || a.catalogSHA == before || len(a.catalog) != 1 {
		t.Fatalf("the tray is still offering the old list: %s", text)
	}
	good := a.catalogSHA
	a.status.RunnersSHA = "other"
	for _, broken := range []string{`{"old":{"alias":"Old"}`, `{"part":{},"rest":`, `{}{}`} {
		write(broken)
		text, failed = call(t, a, "list_models", "{}")
		if !failed || a.catalogSHA != good || a.listBehind() || a.modelByID("new") == nil || strings.Contains(text, fakeSecret) {
			t.Fatalf("broken export was accepted or uploaded: %q, %q", broken, text)
		}
		if _, failed = call(t, a, "load_model", `{"id":"new"}`); !failed || a.switching != "" {
			t.Fatal("started a switch with an unreadable list")
		}
	}
	write(`{"fixed":{"engine":"llamacpp","alias":"Fixed"}}`)
	if text, failed = call(t, a, "list_models", "{}"); failed || !strings.Contains(text, `"id":"fixed"`) || !a.listBehind() {
		t.Errorf("the repaired export was not picked up: %q", text)
	}
}

func TestServedModelTrustsTheAliasOverAnIdTheServerGuessed(t *testing.T) {
	a := fakeApp(t)
	// An older server reported the first known model for an alias it did not know.
	a.status.LLM.Alias, a.status.LLM.ModelID = "Totally-Other-Model", "qwen38-huihui-v2"
	id, alias, online := a.servedModel()
	if id != "" || alias != "Totally-Other-Model" || !online {
		t.Errorf("unknown alias must not become a known model: %q %q %v", id, alias, online)
	}
	// A model the user added is found by its alias even if the server sent no id.
	a.catalog = append(a.catalog, Model{ID: "my-70b", Name: "My-70B", Alias: "My-70B-Q5"})
	a.status.LLM.Alias, a.status.LLM.ModelID = "My-70B-Q5", ""
	if id, _, _ := a.servedModel(); id != "my-70b" {
		t.Errorf("alias lookup: %q", id)
	}
	// With no runners file here, the server's own id is all there is, and it stands.
	a.catalog = nil
	a.status.LLM.Alias, a.status.LLM.ModelID = "Whatever", "from-server"
	if id, _, _ := a.servedModel(); id != "from-server" {
		t.Errorf("server id without a catalog: %q", id)
	}
}

func TestUnknownModelRunningIsShownByAlias(t *testing.T) {
	a := fakeApp(t)
	a.status.LLM.Alias, a.status.LLM.ModelID = "Totally-Other-Model", ""
	tt := show(t, a, 1440, 900)
	if !hasTextPart(tt, "Totally-Other-Model") {
		t.Errorf("the running model's alias should be the headline; texts %q", tt.Texts())
	}
	running := 0
	for _, s := range tt.Texts() {
		if s == "运行中" {
			running++
		}
	}
	if running != 1 { // the pill in the "当前模型" card; a rail row marked running would add one
		t.Errorf("no rail row may be marked running for a model it does not list: %d pills", running)
	}
}

func TestCustomModelAppearsInRailAndSwitchMenu(t *testing.T) {
	a := fakeApp(t)
	a.catalog = append(a.catalog, Model{ID: "my-70b", Name: "My-70B-Instruct-Q5_K_M", Alias: "My-70B-Instruct-Q5_K_M", SizeGB: 41.5})
	tt := show(t, a, 1440, 900)
	if !hasTextPart(tt, "My-70B-Instruct-Q5_K_M") {
		t.Fatalf("the user's own model should be in the list; texts %q", tt.Texts())
	}
	if err := tt.Click("切换到 My-70B-Instruct-Q5_K_M"); err != nil {
		t.Fatal(err)
	}
	if a.switching != "" || !hasTextPart(tt, "确认切换") {
		t.Fatalf("switch must ask first for the custom model: switching=%q texts %q", a.switching, tt.Texts())
	}
	if err := tt.Click("确认切换"); err != nil {
		t.Fatal(err)
	}
	if a.switching != "my-70b" {
		t.Errorf("confirming must load the custom model: switching=%q", a.switching)
	}
}

// The list comes with the install and is made on the first start. Until then, and where that
// fails, its place says so.
func TestTheListsPlaceSaysWhereItIs(t *testing.T) {
	a := fakeApp(t)
	a.catalog, a.catalogSig = nil, runnersSig{}
	a.status.LLM.Online = false
	tt := show(t, a, 1440, 900)
	says := func(want string, retry bool) {
		t.Helper()
		tt.Frame()
		tt.Advance(time.Second)
		if _, ok := tt.Find("重试"); !hasTextPart(tt, want) || ok != retry {
			t.Errorf("want %q (retry %v); texts %q", want, retry, tt.Texts())
		}
	}
	says("还没有模型。贴一个 Hugging Face 链接就能添加。", false)
	if hasTextPart(tt, "Gemma-4-31B (ARA Heretic Q8_0)") {
		t.Error("no model names may be invented when there is no runners file")
	}
	a.listMaking = true
	says("正在准备模型清单…", false)
	a.listMaking, a.listErr = false, "没能生成模型清单：磁盘满了"
	says("磁盘满了", true)
	a.listErr = ""
	a.reloadCatalog()
	tt.Frame()
	if len(a.catalog) == 0 || hasTextPart(tt, "还没有模型。") {
		t.Error("a list that is there must show at once")
	}
	fresh := newApp(Paths{ConfigDir: t.TempDir(), Settings: filepath.Join(t.TempDir(), "s.json")})
	if len(fresh.catalog) != 0 || fresh.tsURL.Peek() != "" {
		t.Errorf("an install without runners starts empty: %+v %q", fresh.catalog, fresh.tsURL.Peek())
	}
}

// ─── control token ───────────────────────────────────────────────────────────

func TestPostCarriesTheBearerFromTheTokenFile(t *testing.T) {
	var gotAuth atomic.Value
	var gets atomic.Int32
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth.Store(r.Header.Get("Authorization"))
		if r.Method == "GET" {
			gets.Add(1)
			if r.Header.Get("Authorization") != "Bearer def456" {
				t.Error("full status polls must carry the current control token")
			}
		}
		_, _ = w.Write([]byte(`{"server_version":"x"}`))
	}))
	defer hs.Close()
	tok := filepath.Join(t.TempDir(), "server_token.json")
	s := newServer(tok)

	if _, err := s.Post(hs.URL, "/api/touch", map[string]any{}); err != nil || gotAuth.Load() != "" {
		t.Fatalf("no token file yet (an older server): err %v header %q", err, gotAuth.Load())
	}
	_ = os.WriteFile(tok, []byte(`{"token":"abc123","saved":1}`), 0o644)
	if _, err := s.Post(hs.URL, "/api/touch", map[string]any{}); err != nil || gotAuth.Load() != "Bearer abc123" {
		t.Fatalf("err %v header %q", err, gotAuth.Load())
	}
	// A wake or discover rewrites the file while the console runs: the next call uses it.
	_ = os.WriteFile(tok, []byte(`{"token":"def456"}`), 0o644)
	_, _ = s.Post(hs.URL, "/api/config_idle", map[string]any{})
	if gotAuth.Load() != "Bearer def456" {
		t.Errorf("token not re-read: %q", gotAuth.Load())
	}
	if _, err := s.Status(hs.URL, ""); err != nil || gets.Load() != 1 {
		t.Errorf("status: %v", err)
	}
	for _, bad := range []string{`not json`, `{"token":7}`, `{}`} {
		_ = os.WriteFile(tok, []byte(bad), 0o644)
		if s.token() != "" {
			t.Errorf("%q should read as no token", bad)
		}
	}
	if newServer("").token() != "" {
		t.Error("no path, no token")
	}
}

func TestAnUnauthorizedAnswerIsDistinguishedAndTriggersARefresh(t *testing.T) {
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fresh" {
			w.WriteHeader(401)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer hs.Close()
	tok := filepath.Join(t.TempDir(), "server_token.json")
	_ = os.WriteFile(tok, []byte(`{"token":"stale"}`), 0o644)
	s := newServer(tok)
	_, err := s.Post(hs.URL, "/api/disconnect", nil)
	if err != errUnauthorized {
		t.Fatalf("401 must be errUnauthorized, got %v", err)
	}
	if !strings.Contains(shortErr(err), "令牌") {
		t.Errorf("the message should name the token: %q", shortErr(err))
	}
	a := fakeApp(t)
	a.noteAuth(err)
	if !a.tokenStale || !a.discovering {
		t.Errorf("a refused call must start fetching the current token: stale %v discovering %v", a.tokenStale, a.discovering)
	}
	a.discovering = false
	a.noteAuth(fmt.Errorf("HTTP 500"))
	if a.discovering {
		t.Error("only a 401 refreshes the token")
	}
	_ = os.WriteFile(tok, []byte(`{"token":"fresh"}`), 0o644)
	if _, err := s.Post(hs.URL, "/api/disconnect", nil); err != nil {
		t.Errorf("after the refresh the call goes through: %v", err)
	}
}

func TestBridgeTokenPathIsPerUserNotInTheRepo(t *testing.T) {
	local := t.TempDir()
	p := pathsFor(local, filepath.Join(local, "Programs", "Colab-yoga"))
	if p.Token != filepath.Join(local, "Colab-yoga", "server_token.json") {
		t.Errorf("token path: %q", p.Token)
	}
}
