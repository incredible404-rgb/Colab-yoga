// Pure model rail logic: grouping by original base repository, shortened version names,
// settings normalization, two-level stable sorting (pinned -> custom order -> file order),
// hiding with active-model exemption, hidden summary counts, and drag/menu reordering.
// Matches main@931fb38 (console/models.go, console/app.go, console/view.go).

import { type Json, strings } from "./json";
import { type Model, modelSummary } from "./models";

export interface ModelGroup {
  /** Lowercased base repo for known originals, or `" " + model.id` (leading space, case-sensitive) for unknown. */
  key: string;
  /** Original model short name (segment after last `/`, exact `-Base` suffix stripped); "" when unknown. */
  name: string;
  models: Model[];
}

export interface GroupSlot {
  key: string;
  name: string;
  solo: boolean;
}

export interface HiddenModelItem {
  group: ModelGroup;
  model: Model;
}

export interface RailPrefs {
  collapsedGroups: Set<string>;
  hiddenGroups: Set<string>;
  hiddenModels: Set<string>;
  pinnedGroups: Set<string>;
  pinnedModels: Set<string>;
  groupOrder: string[];
  modelOrder: string[];
}

export interface RailActivity {
  /** Model ID currently running on :8081 (matched via servedModel), or "". */
  runningId: string;
  /** Model ID currently being switched/loaded by this console, or "". */
  switchingId: string;
}

export interface ReorderGroupResult {
  changed: boolean;
  groupOrder: string[];
  pinnedGroups: Set<string>;
}

export interface ReorderModelResult {
  changed: boolean;
  modelOrder: string[];
  pinnedModels: Set<string>;
}

export function emptyRailPrefs(): RailPrefs {
  return readRailPrefs({});
}

export function readGroupSet(settings: Json, key: string): Set<string> {
  const keys = new Set<string>();
  for (const raw of strings(settings, key)) {
    const value = raw.trim();
    if (!value) continue;
    // Exactly one leading space marks a case-sensitive model ID. Extra padding is whitespace.
    keys.add(/^ \S/.test(raw) ? ` ${value}` : value.toLowerCase());
  }
  return keys;
}

export function readStringSet(settings: Json, key: string): Set<string> {
  return new Set(strings(settings, key).map((s) => s.trim()).filter(Boolean));
}

export function readStringList(settings: Json, key: string): string[] {
  return [...readStringSet(settings, key)];
}

export function readGroupOrder(settings: Json, key: string): string[] {
  return [...readGroupSet(settings, key)];
}

export function readRailPrefs(settings: Json): RailPrefs {
  return {
    collapsedGroups: readGroupSet(settings, "collapsedGroups"),
    hiddenGroups: readGroupSet(settings, "hiddenGroups"),
    hiddenModels: readStringSet(settings, "hiddenModels"),
    pinnedGroups: readGroupSet(settings, "pinnedGroups"),
    pinnedModels: readStringSet(settings, "pinnedModels"),
    groupOrder: readGroupOrder(settings, "groupOrder"),
    modelOrder: readStringList(settings, "modelOrder"),
  };
}

/** Sorted array suitable for writing a set back to settings.json. */
export function sortedSet(set: ReadonlySet<string>): string[] {
  return [...set].sort();
}

export function groupModels(models: readonly Model[]): ModelGroup[] {
  const groups = new Map<string, ModelGroup>();
  for (const model of models) {
    const key = model.base.toLowerCase() || ` ${model.id}`;
    let group = groups.get(key);
    if (!group) {
      const name = model.base.slice(model.base.lastIndexOf("/") + 1).replace(/-Base$/, "");
      group = { key, name, models: [] };
      groups.set(key, group);
    }
    group.models.push(model);
  }
  return [...groups.values()];
}

export function groupLabel(group: ModelGroup): string {
  return group.models.length === 1 || !group.name ? group.models[0]!.name : group.name;
}

export function versionName(groupName: string, fullName: string): string {
  const prefix = fullName.slice(0, groupName.length);
  if (!groupName || prefix.toLowerCase() !== groupName.toLowerCase()) return fullName;
  const rest = fullName.slice(groupName.length);
  if (!/^[ _·(-]/.test(rest)) return fullName;
  const version = rest.replace(/^[ _·-]+/, "").replace(/^\(([^)]*)\)$/, "$1");
  return version || fullName;
}

/** Rail subline for a model row: drops tags already contained in `displayName` (case-insensitive),
 * keeps up to 2 remaining tags, appends rounded integer GB, joined with " · ". */
export function shortModelSummary(model: Model, displayName: string): string {
  const name = displayName.toLowerCase();
  const tags = model.tags.filter((tag) => !name.includes(tag.toLowerCase()));
  return modelSummary({ ...model, tags });
}

function railComparator<T>(key: (item: T) => string, pinned: ReadonlySet<string>, order: readonly string[]) {
  const rank = new Map(order.map((id, i) => [id, i] as const));
  return (a: T, b: T) => {
    const x = key(a);
    const y = key(b);
    if (pinned.has(x) !== pinned.has(y)) return pinned.has(x) ? -1 : 1;
    // Equal ranks let the stable sort retain file order for unranked items.
    return (rank.get(x) ?? order.length) - (rank.get(y) ?? order.length);
  };
}

export function orderedGroups(models: readonly Model[], prefs: RailPrefs): ModelGroup[] {
  const groups = groupModels(models);
  const byModel = railComparator((m: Model) => m.id, prefs.pinnedModels, prefs.modelOrder);
  for (const group of groups) group.models.sort(byModel);
  return groups.sort(railComparator((g: ModelGroup) => g.key, prefs.pinnedGroups, prefs.groupOrder));
}

export function isModelActive(model: Model, activity: RailActivity): boolean {
  return model.id === activity.runningId || model.id === activity.switchingId;
}

export function isGroupActive(group: ModelGroup, activity: RailActivity): boolean {
  return group.models.some((m) => isModelActive(m, activity));
}

export function cannotHideModel(model: Model, activity: RailActivity): string {
  if (model.id === activity.switchingId) return "正在装载中，稍后再隐藏";
  if (model.id === activity.runningId) return "正在运行中，先切换别的模型再隐藏";
  return "";
}

export function cannotHideGroup(group: ModelGroup, activity: RailActivity): string {
  for (const model of group.models) {
    const reason = cannotHideModel(model, activity);
    if (reason) return reason;
  }
  return "";
}

function railView(models: readonly Model[], prefs: RailPrefs, activity: RailActivity) {
  const visible: ModelGroup[] = [];
  const hiddenGroups: ModelGroup[] = [];
  const hiddenModels: HiddenModelItem[] = [];
  for (const group of orderedGroups(models, prefs)) {
    const hidden = prefs.hiddenGroups.has(group.key);
    if (hidden && !isGroupActive(group, activity)) {
      hiddenGroups.push(group);
      continue;
    }
    // An active hidden group reappears in full, but its individually hidden
    // inactive versions still belong in the hidden tray.
    const kept: Model[] = [];
    for (const model of group.models) {
      if (prefs.hiddenModels.has(model.id) && !isModelActive(model, activity)) {
        hiddenModels.push({ group, model });
      } else {
        kept.push(model);
      }
    }
    if (hidden) visible.push(group);
    else if (kept.length) visible.push({ ...group, models: kept });
  }
  return { visible, hiddenGroups, hiddenModels };
}

export function visibleGroups(models: readonly Model[], prefs: RailPrefs, activity: RailActivity): ModelGroup[] {
  return railView(models, prefs, activity).visible;
}

export function groupSlotKey(slot: GroupSlot): string {
  return (slot.solo ? "1:" : "N:") + slot.key;
}

export function visibleGroupSlots(models: readonly Model[], prefs: RailPrefs, activity: RailActivity): GroupSlot[] {
  return visibleGroups(models, prefs, activity).map((g) => ({
    key: g.key, name: g.name, solo: g.models.length === 1,
  }));
}

export function hiddenGroupsList(models: readonly Model[], prefs: RailPrefs, activity: RailActivity): ModelGroup[] {
  return railView(models, prefs, activity).hiddenGroups;
}

export function hiddenModelsList(models: readonly Model[], prefs: RailPrefs, activity: RailActivity): HiddenModelItem[] {
  return railView(models, prefs, activity).hiddenModels;
}

/** e.g. "已隐藏 2 个系列、1 个版本", "已隐藏 1 个系列", "已隐藏 3 个版本", or "" when none. */
export function hiddenSummary(models: readonly Model[], prefs: RailPrefs, activity: RailActivity): string {
  const { hiddenGroups, hiddenModels } = railView(models, prefs, activity);
  const parts: string[] = [];
  if (hiddenGroups.length) parts.push(`${hiddenGroups.length} 个系列`);
  if (hiddenModels.length) parts.push(`${hiddenModels.length} 个版本`);
  return parts.length ? "已隐藏 " + parts.join("、") : "";
}

/** Moves `src` to `dst`'s slot: before `dst` when moving up, after `dst` when moving down. */
export function moveSliceItem(items: readonly string[], src: string, dst: string): { items: string[]; moved: boolean } {
  const from = items.indexOf(src);
  const to = items.indexOf(dst);
  const next = [...items];
  if (from < 0 || to < 0 || from === to) return { items: next, moved: false };
  next.splice(from, 1);
  next.splice(to, 0, src);
  return { items: next, moved: true };
}

function adoptPin(pinned: ReadonlySet<string>, src: string, dst: string): Set<string> {
  const next = new Set(pinned);
  if (pinned.has(dst)) next.add(src);
  else next.delete(src);
  return next;
}

// Menu steps choose a visible neighbor in the same pin partition. Drags can cross it.
function neighbor(ids: readonly string[], pinned: ReadonlySet<string>, src: string, delta: -1 | 1): string | undefined {
  const index = ids.indexOf(src);
  if (index < 0) return undefined;
  const dst = ids[index + delta];
  return dst !== undefined && pinned.has(src) === pinned.has(dst) ? dst : undefined;
}

export function reorderGroup(models: readonly Model[], prefs: RailPrefs, srcKey: string, dstKey: string): ReorderGroupResult {
  const keys = orderedGroups(models, prefs).map((g) => g.key);
  const { items, moved } = moveSliceItem(keys, srcKey, dstKey);
  return {
    changed: moved,
    groupOrder: moved ? items : [...prefs.groupOrder],
    pinnedGroups: moved ? adoptPin(prefs.pinnedGroups, srcKey, dstKey) : new Set(prefs.pinnedGroups),
  };
}

function groupNeighbor(models: readonly Model[], prefs: RailPrefs, activity: RailActivity, key: string, delta: -1 | 1) {
  const keys = visibleGroups(models, prefs, activity).map((g) => g.key);
  return neighbor(keys, prefs.pinnedGroups, key, delta);
}

export function canMoveGroup(models: readonly Model[], prefs: RailPrefs, activity: RailActivity, key: string, delta: -1 | 1): boolean {
  return groupNeighbor(models, prefs, activity, key, delta) !== undefined;
}

export function moveGroup(models: readonly Model[], prefs: RailPrefs, activity: RailActivity, key: string, delta: -1 | 1): ReorderGroupResult {
  const dst = groupNeighbor(models, prefs, activity, key, delta);
  return reorderGroup(models, prefs, key, dst ?? key);
}

function modelIds(groups: ModelGroup[], groupKey: string): string[] {
  return groups.find((g) => g.key === groupKey)?.models.map((m) => m.id) ?? [];
}

export function reorderModel(
  models: readonly Model[],
  prefs: RailPrefs,
  groupKey: string,
  srcId: string,
  dstId: string,
): ReorderModelResult {
  const ids = modelIds(orderedGroups(models, prefs), groupKey);
  const { items, moved } = moveSliceItem(ids, srcId, dstId);
  if (!moved) {
    return { changed: false, modelOrder: [...prefs.modelOrder], pinnedModels: new Set(prefs.pinnedModels) };
  }

  // Replace this group's entries at their first occurrence, or append a newly ranked group.
  const members = new Set(ids);
  const first = prefs.modelOrder.findIndex((id) => members.has(id));
  const modelOrder = prefs.modelOrder.filter((id) => !members.has(id));
  modelOrder.splice(first < 0 ? modelOrder.length : first, 0, ...items);
  return { changed: true, modelOrder, pinnedModels: adoptPin(prefs.pinnedModels, srcId, dstId) };
}

function modelNeighbor(
  models: readonly Model[],
  prefs: RailPrefs,
  activity: RailActivity,
  groupKey: string,
  id: string,
  delta: -1 | 1,
) {
  const ids = modelIds(visibleGroups(models, prefs, activity), groupKey);
  return neighbor(ids, prefs.pinnedModels, id, delta);
}

export function canMoveModel(
  models: readonly Model[],
  prefs: RailPrefs,
  activity: RailActivity,
  groupKey: string,
  id: string,
  delta: -1 | 1,
): boolean {
  return modelNeighbor(models, prefs, activity, groupKey, id, delta) !== undefined;
}

export function moveModel(
  models: readonly Model[],
  prefs: RailPrefs,
  activity: RailActivity,
  groupKey: string,
  id: string,
  delta: -1 | 1,
): ReorderModelResult {
  const dst = modelNeighbor(models, prefs, activity, groupKey, id, delta);
  return reorderModel(models, prefs, groupKey, id, dst ?? id);
}
