// Locked acceptance oracle for console/src/core/rail.ts (aligned with main@931fb38).
import { describe, expect, test } from "nsh/test";
import type { Model } from "../src/core/models";
import {
  cannotHideGroup,
  cannotHideModel,
  canMoveGroup,
  canMoveModel,
  emptyRailPrefs,
  groupLabel,
  groupModels,
  groupSlotKey,
  hiddenGroupsList,
  hiddenModelsList,
  hiddenSummary,
  moveGroup,
  moveModel,
  moveSliceItem,
  orderedGroups,
  type RailActivity,
  type RailPrefs,
  readGroupOrder,
  readGroupSet,
  readRailPrefs,
  readStringList,
  readStringSet,
  reorderGroup,
  reorderModel,
  shortModelSummary,
  sortedSet,
  versionName,
  visibleGroups,
  visibleGroupSlots,
} from "../src/core/rail";

const m = (id: string, name: string, opts: Partial<Model> = {}): Model => ({
  id,
  name,
  alias: opts.alias ?? `${id}-alias`,
  engine: opts.engine ?? "",
  sizeGB: opts.sizeGB ?? 0,
  tags: opts.tags ?? [],
  note: opts.note ?? "",
  base: opts.base ?? "",
  added: opts.added ?? false,
});

const idle: RailActivity = { runningId: "", switchingId: "" };

const CATALOG: Model[] = [
  m("qwen-q8", "Qwen3-32B Q8_0", { base: "Qwen/Qwen3-32B-Base", sizeGB: 34.4, tags: ["Q8_0", "推理", "长文", "工具"] }),
  m("qwen-q4", "Qwen3-32B (Q4_K_M)", { base: "qwen/qwen3-32b-base", sizeGB: 19.8, tags: ["轻量"] }),
  m("qwen-heretic", "Qwen3-32B · Heretic", { base: "Qwen/Qwen3-32B-Base", sizeGB: 28.0, tags: ["无审查"] }),
  m("solo-a", "Alpha 14B", { base: "", sizeGB: 14.2, tags: ["代码"] }),
  m("llama-q6", "Llama-3-70B-Q6", { base: "Meta/Llama-3-70B", sizeGB: 58.1, tags: ["对话"] }),
  m("llama-q4", "Llama-3-70B_Q4", { base: "Meta/Llama-3-70B", sizeGB: 40.0, tags: ["对话"] }),
  m("solo-b", "Beta 8B", { base: "Org/Beta-8B-base", sizeGB: 8.4 }),
];

describe("grouping, labels, and version names", () => {
  test("groups by lowercased base in first-seen order; strips exact -Base only", () => {
    const groups = groupModels(CATALOG);
    expect(groups.map((g) => [g.key, g.name, g.models.map((x) => x.id)])).toEqual([
      ["qwen/qwen3-32b-base", "Qwen3-32B", ["qwen-q8", "qwen-q4", "qwen-heretic"]],
      [" solo-a", "", ["solo-a"]],
      ["meta/llama-3-70b", "Llama-3-70B", ["llama-q6", "llama-q4"]],
      ["org/beta-8b-base", "Beta-8B-base", ["solo-b"]], // lowercase -base is NOT stripped
    ]);
    expect(groupLabel(groups[0]!)).toBe("Qwen3-32B");
    expect(groupLabel(groups[1]!)).toBe("Alpha 14B");
    expect(groupLabel(groups[3]!)).toBe("Beta 8B"); // single-model group uses model's full name
  });

  test("versionName strips group prefix + separator and unwraps single enclosing parens", () => {
    expect(versionName("Qwen3-32B", "Qwen3-32B Q8_0")).toBe("Q8_0");
    expect(versionName("Qwen3-32B", "qwen3-32b (Q4_K_M)")).toBe("Q4_K_M");
    expect(versionName("Qwen3-32B", "Qwen3-32B · Heretic")).toBe("Heretic");
    expect(versionName("Llama-3-70B", "Llama-3-70B-Q6")).toBe("Q6");
    expect(versionName("Llama-3-70B", "Llama-3-70B_Q4")).toBe("Q4");
    expect(versionName("M-3", "M-35B")).toBe("M-35B"); // boundary guard
    expect(versionName("Qwen3-32B", "Qwen3-32B")).toBe("Qwen3-32B"); // equal stays whole
    expect(versionName("Qwen3-32B", "Qwen3-32B ()")).toBe("Qwen3-32B ()"); // empty rest stays whole
    expect(versionName("Qwen3-32B", "Qwen3-32B (a) (b)")).toBe("(a) (b)"); // multiple parens NOT unwrapped
    expect(versionName("Qwen3-32B", "Other Model")).toBe("Other Model");
    expect(versionName("", "Any")).toBe("Any");
  });

  test("shortModelSummary omits tags already in displayName (case-insensitive), keeps 2 + integer GB", () => {
    expect(shortModelSummary(CATALOG[0]!, "Q8_0")).toBe("推理 · 长文 · 34 GB");
    expect(shortModelSummary(m("x", "X", { tags: ["q8_0", "代码"], sizeGB: 0 }), "Q8_0")).toBe("代码");
    expect(shortModelSummary(m("x", "X", { tags: [], sizeGB: 19.6 }), "X")).toBe("20 GB");
  });
});

describe("settings normalization and serialization", () => {
  test("preserves leading-space unknown-base keys case-sensitively and lowercases known-base keys", () => {
    const raw = {
      hiddenGroups: [" Qwen/CustomID", "  Meta/Llama-3-70B  ", "meta/llama-3-70b", "", "   ", 42],
      hiddenModels: ["  qwen-q8 ", "qwen-q8", "", 7],
      groupOrder: [" Solo-A", "  Qwen/Qwen3-32B-Base ", "qwen/qwen3-32b-base", " Solo-A"],
      modelOrder: ["qwen-q4", "qwen-q8", "qwen-q4", "  "],
      pinnedGroups: ["Meta/Llama-3-70B"],
      pinnedModels: ["qwen-heretic"],
      collapsedGroups: ["Qwen/Qwen3-32B-Base"],
    };
    const gs = readGroupSet(raw, "hiddenGroups");
    expect(sortedSet(gs)).toEqual([" Qwen/CustomID", "meta/llama-3-70b"]);
    expect(sortedSet(readStringSet(raw, "hiddenModels"))).toEqual(["qwen-q8"]);
    expect(readGroupOrder(raw, "groupOrder")).toEqual([" Solo-A", "qwen/qwen3-32b-base"]);
    expect(readStringList(raw, "modelOrder")).toEqual(["qwen-q4", "qwen-q8"]);

    const prefs = readRailPrefs(raw);
    expect(prefs.collapsedGroups.has("qwen/qwen3-32b-base")).toBe(true);
    expect(prefs.pinnedGroups.has("meta/llama-3-70b")).toBe(true);
    expect(prefs.pinnedModels.has("qwen-heretic")).toBe(true);
    expect(emptyRailPrefs().groupOrder).toEqual([]);
  });
});

describe("two-level stable sorting", () => {
  test("pinned first, then custom order (ranked before unranked), then file order", () => {
    const prefs: RailPrefs = {
      ...emptyRailPrefs(),
      pinnedGroups: new Set(["org/beta-8b-base"]),
      groupOrder: ["meta/llama-3-70b", " solo-a"],
      pinnedModels: new Set(["qwen-heretic"]),
      modelOrder: ["qwen-q4"],
    };
    const ordered = orderedGroups(CATALOG, prefs);
    expect(ordered.map((g) => g.key)).toEqual([
      "org/beta-8b-base",
      "meta/llama-3-70b",
      " solo-a",
      "qwen/qwen3-32b-base",
    ]);
    expect(ordered[3]!.models.map((x) => x.id)).toEqual(["qwen-heretic", "qwen-q4", "qwen-q8"]);
  });
});

describe("visibility filtering, active exemption, and hidden summary", () => {
  test("hiding a whole group removes it unless active; active version in hidden group shows full group", () => {
    const prefs: RailPrefs = {
      ...emptyRailPrefs(),
      hiddenGroups: new Set(["qwen/qwen3-32b-base"]),
      hiddenModels: new Set(["qwen-q4", "llama-q4"]),
    };
    // Inactive: qwen group hidden, qwen-q4 NOT double-counted in hiddenModelsList
    const vis = visibleGroups(CATALOG, prefs, idle);
    expect(vis.map((g) => [g.key, g.models.map((x) => x.id)])).toEqual([
      [" solo-a", ["solo-a"]],
      ["meta/llama-3-70b", ["llama-q6"]],
      ["org/beta-8b-base", ["solo-b"]],
    ]);
    // llama now has 1 visible version -> solo slot key "1:meta/llama-3-70b"
    expect(visibleGroupSlots(CATALOG, prefs, idle).map(groupSlotKey)).toEqual([
      "1: solo-a",
      "1:meta/llama-3-70b",
      "1:org/beta-8b-base",
    ]);
    expect(hiddenGroupsList(CATALOG, prefs, idle).map((g) => g.key)).toEqual(["qwen/qwen3-32b-base"]);
    expect(hiddenModelsList(CATALOG, prefs, idle).map((h) => h.model.id)).toEqual(["llama-q4"]);
    expect(hiddenSummary(CATALOG, prefs, idle)).toBe("已隐藏 1 个系列、1 个版本");

    // When qwen-q8 is running: the entire hidden qwen group temporarily reappears
    const activeQwen: RailActivity = { runningId: "qwen-q8", switchingId: "" };
    const visActive = visibleGroups(CATALOG, prefs, activeQwen);
    expect(visActive[0]!.models.map((x) => x.id)).toEqual(["qwen-q8", "qwen-q4", "qwen-heretic"]);
    expect(visibleGroupSlots(CATALOG, prefs, activeQwen)[0]!.solo).toBe(false);
    expect(groupSlotKey(visibleGroupSlots(CATALOG, prefs, activeQwen)[0]!)).toBe("N:qwen/qwen3-32b-base");
    expect(hiddenGroupsList(CATALOG, prefs, activeQwen)).toEqual([]);
    // Now qwen group is active-exempt, so qwen-q4 IS counted as a hidden version alongside llama-q4
    expect(hiddenModelsList(CATALOG, prefs, activeQwen).map((h) => h.model.id)).toEqual(["qwen-q4", "llama-q4"]);
    expect(hiddenSummary(CATALOG, prefs, activeQwen)).toBe("已隐藏 2 个版本");
  });

  test("single-version hidden model is exempt while switching, and empty filtered group disappears", () => {
    const prefs: RailPrefs = {
      ...emptyRailPrefs(),
      hiddenModels: new Set(["llama-q6", "llama-q4"]),
    };
    expect(visibleGroups(CATALOG, prefs, idle).some((g) => g.key === "meta/llama-3-70b")).toBe(false);
    const switchingLlama: RailActivity = { runningId: "", switchingId: "llama-q4" };
    const vis = visibleGroups(CATALOG, prefs, switchingLlama);
    expect(vis.find((g) => g.key === "meta/llama-3-70b")?.models.map((x) => x.id)).toEqual(["llama-q4"]);
  });

  test("cannotHideModel and cannotHideGroup return exact Chinese reasons", () => {
    const groups = groupModels(CATALOG);
    expect(cannotHideModel(CATALOG[0]!, { runningId: "", switchingId: "qwen-q8" })).toBe("正在装载中，稍后再隐藏");
    expect(cannotHideModel(CATALOG[0]!, { runningId: "qwen-q8", switchingId: "" })).toBe("正在运行中，先切换别的模型再隐藏");
    expect(cannotHideModel(CATALOG[0]!, idle)).toBe("");
    expect(cannotHideGroup(groups[0]!, { runningId: "qwen-q4", switchingId: "" })).toBe("正在运行中，先切换别的模型再隐藏");
    expect(cannotHideGroup(groups[0]!, idle)).toBe("");
  });
});

describe("reordering (drag and visible menu steps)", () => {
  test("moveSliceItem places before dst when moving up, after dst when moving down", () => {
    expect(moveSliceItem(["a", "b", "c", "d"], "c", "a")).toEqual({ items: ["c", "a", "b", "d"], moved: true });
    expect(moveSliceItem(["a", "b", "c", "d"], "a", "c")).toEqual({ items: ["b", "c", "a", "d"], moved: true });
    expect(moveSliceItem(["a", "b"], "a", "a")).toEqual({ items: ["a", "b"], moved: false });
    expect(moveSliceItem(["a", "b"], "x", "a")).toEqual({ items: ["a", "b"], moved: false });
  });

  test("reorderGroup rebuilds full groupOrder including hidden groups and adopts dst pin state", () => {
    const prefs: RailPrefs = {
      ...emptyRailPrefs(),
      pinnedGroups: new Set(["qwen/qwen3-32b-base"]),
      hiddenGroups: new Set([" solo-a"]),
    };
    // Drag unpinned beta onto pinned qwen -> beta adopts pinned=true and moves before qwen
    const res = reorderGroup(CATALOG, prefs, "org/beta-8b-base", "qwen/qwen3-32b-base");
    expect(res.changed).toBe(true);
    expect(res.pinnedGroups.has("org/beta-8b-base")).toBe(true);
    expect(res.groupOrder).toEqual(["org/beta-8b-base", "qwen/qwen3-32b-base", " solo-a", "meta/llama-3-70b"]);
  });

  test("canMoveGroup and moveGroup step only across visible neighbors in the same pin partition", () => {
    const prefs: RailPrefs = {
      ...emptyRailPrefs(),
      pinnedGroups: new Set(["qwen/qwen3-32b-base"]),
      hiddenGroups: new Set([" solo-a"]),
    };
    // Visible order: [qwen (pinned), llama (unpinned), beta (unpinned)]
    expect(canMoveGroup(CATALOG, prefs, idle, "qwen/qwen3-32b-base", 1)).toBe(false); // crosses pin boundary
    expect(canMoveGroup(CATALOG, prefs, idle, "meta/llama-3-70b", -1)).toBe(false); // crosses pin boundary
    expect(canMoveGroup(CATALOG, prefs, idle, "meta/llama-3-70b", 1)).toBe(true);
    const moved = moveGroup(CATALOG, prefs, idle, "meta/llama-3-70b", 1);
    expect(moved.changed).toBe(true);
    expect(moved.groupOrder).toEqual(["qwen/qwen3-32b-base", " solo-a", "org/beta-8b-base", "meta/llama-3-70b"]);
  });

  test("reorderModel splices group in-place inside modelOrder without disturbing other groups and adopts pin state", () => {
    const prefs: RailPrefs = {
      ...emptyRailPrefs(),
      pinnedModels: new Set(["qwen-q8"]),
      modelOrder: ["llama-q4", "qwen-q8", "qwen-q4", "llama-q6"],
    };
    // Inside qwen group: ordered is [qwen-q8 (pinned), qwen-q4, qwen-heretic].
    // Drag qwen-heretic onto qwen-q8 -> qwen-heretic adopts pinned=true, new group order [qwen-heretic, qwen-q8, qwen-q4].
    // Spliced at first qwen occurrence (index 1) in modelOrder; llama-q4 stays before, llama-q6 stays after.
    const res = reorderModel(CATALOG, prefs, "qwen/qwen3-32b-base", "qwen-heretic", "qwen-q8");
    expect(res.changed).toBe(true);
    expect(res.pinnedModels.has("qwen-heretic")).toBe(true);
    expect(res.modelOrder).toEqual(["llama-q4", "qwen-heretic", "qwen-q8", "qwen-q4", "llama-q6"]);
  });

  test("canMoveModel and moveModel respect visibility and pin boundaries within the group", () => {
    const prefs: RailPrefs = {
      ...emptyRailPrefs(),
      pinnedModels: new Set(["qwen-q8"]),
      hiddenModels: new Set(["qwen-q4"]),
    };
    // Visible in qwen: [qwen-q8 (pinned), qwen-heretic (unpinned)] -> neither can move across partition
    expect(canMoveModel(CATALOG, prefs, idle, "qwen/qwen3-32b-base", "qwen-q8", 1)).toBe(false);
    expect(canMoveModel(CATALOG, prefs, idle, "qwen/qwen3-32b-base", "qwen-heretic", -1)).toBe(false);

    const prefs2: RailPrefs = { ...emptyRailPrefs(), hiddenModels: new Set(["qwen-q4"]) };
    // Visible in qwen: [qwen-q8, qwen-heretic] -> moving qwen-q8 down jumps over hidden qwen-q4 past qwen-heretic
    expect(canMoveModel(CATALOG, prefs2, idle, "qwen/qwen3-32b-base", "qwen-q8", 1)).toBe(true);
    const res = moveModel(CATALOG, prefs2, idle, "qwen/qwen3-32b-base", "qwen-q8", 1);
    expect(res.changed).toBe(true);
    expect(res.modelOrder).toEqual(["qwen-q4", "qwen-heretic", "qwen-q8"]);
  });
});
