// Pure model rail logic: grouping by original base repository, shortened version names,
// settings normalization, two-level stable sorting (pinned -> custom order -> file order),
// hiding with active-model exemption, hidden summary counts, and drag/menu reordering.
// Matches main@931fb38 (console/models.go, console/app.go, console/view.go).

import type { Json } from "./json";
import type { Model } from "./models";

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
  throw new Error("not implemented");
}

export function readGroupSet(_settings: Json, _key: string): Set<string> {
  throw new Error("not implemented");
}

export function readStringSet(_settings: Json, _key: string): Set<string> {
  throw new Error("not implemented");
}

export function readStringList(_settings: Json, _key: string): string[] {
  throw new Error("not implemented");
}

export function readGroupOrder(_settings: Json, _key: string): string[] {
  throw new Error("not implemented");
}

export function readRailPrefs(_settings: Json): RailPrefs {
  throw new Error("not implemented");
}

/** Sorted array suitable for writing a set back to settings.json. */
export function sortedSet(_set: ReadonlySet<string>): string[] {
  throw new Error("not implemented");
}

export function groupModels(_models: readonly Model[]): ModelGroup[] {
  throw new Error("not implemented");
}

export function groupLabel(_g: ModelGroup): string {
  throw new Error("not implemented");
}

export function versionName(_groupName: string, _fullName: string): string {
  throw new Error("not implemented");
}

/** Rail subline for a model row: drops tags already contained in `displayName` (case-insensitive),
 * keeps up to 2 remaining tags, appends rounded integer GB, joined with " · ". */
export function shortModelSummary(_m: Model, _displayName: string): string {
  throw new Error("not implemented");
}

export function orderedGroups(_models: readonly Model[], _prefs: RailPrefs): ModelGroup[] {
  throw new Error("not implemented");
}

export function isModelActive(_m: Model, _activity: RailActivity): boolean {
  throw new Error("not implemented");
}

export function isGroupActive(_g: ModelGroup, _activity: RailActivity): boolean {
  throw new Error("not implemented");
}

export function cannotHideModel(_m: Model, _activity: RailActivity): string {
  throw new Error("not implemented");
}

export function cannotHideGroup(_g: ModelGroup, _activity: RailActivity): string {
  throw new Error("not implemented");
}

export function visibleGroups(_models: readonly Model[], _prefs: RailPrefs, _activity: RailActivity): ModelGroup[] {
  throw new Error("not implemented");
}

export function groupSlotKey(_slot: GroupSlot): string {
  throw new Error("not implemented");
}

export function visibleGroupSlots(_models: readonly Model[], _prefs: RailPrefs, _activity: RailActivity): GroupSlot[] {
  throw new Error("not implemented");
}

export function hiddenGroupsList(_models: readonly Model[], _prefs: RailPrefs, _activity: RailActivity): ModelGroup[] {
  throw new Error("not implemented");
}

export function hiddenModelsList(_models: readonly Model[], _prefs: RailPrefs, _activity: RailActivity): HiddenModelItem[] {
  throw new Error("not implemented");
}

/** e.g. "已隐藏 2 个系列、1 个版本", "已隐藏 1 个系列", "已隐藏 3 个版本", or "" when none. */
export function hiddenSummary(_models: readonly Model[], _prefs: RailPrefs, _activity: RailActivity): string {
  throw new Error("not implemented");
}

/** Moves `src` to `dst`'s slot: before `dst` when moving up, after `dst` when moving down. */
export function moveSliceItem(_items: readonly string[], _src: string, _dst: string): { items: string[]; moved: boolean } {
  throw new Error("not implemented");
}

export function reorderGroup(_models: readonly Model[], _prefs: RailPrefs, _srcKey: string, _dstKey: string): ReorderGroupResult {
  throw new Error("not implemented");
}

export function canMoveGroup(_models: readonly Model[], _prefs: RailPrefs, _activity: RailActivity, _key: string, _delta: -1 | 1): boolean {
  throw new Error("not implemented");
}

export function moveGroup(_models: readonly Model[], _prefs: RailPrefs, _activity: RailActivity, _key: string, _delta: -1 | 1): ReorderGroupResult {
  throw new Error("not implemented");
}

export function reorderModel(
  _models: readonly Model[],
  _prefs: RailPrefs,
  _groupKey: string,
  _srcId: string,
  _dstId: string,
): ReorderModelResult {
  throw new Error("not implemented");
}

export function canMoveModel(
  _models: readonly Model[],
  _prefs: RailPrefs,
  _activity: RailActivity,
  _groupKey: string,
  _id: string,
  _delta: -1 | 1,
): boolean {
  throw new Error("not implemented");
}

export function moveModel(
  _models: readonly Model[],
  _prefs: RailPrefs,
  _activity: RailActivity,
  _groupKey: string,
  _id: string,
  _delta: -1 | 1,
): ReorderModelResult {
  throw new Error("not implemented");
}
