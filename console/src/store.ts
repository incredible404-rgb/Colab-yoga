// The console's state and what it does. The console is a view over the other layers
// (docs/architecture.md) and reimplements none of them: the server on the Colab VM, the bridge
// run by the bundled Python, and settings.json. One store outlives the window, which comes and
// goes with the tray.

import { batch, computed, signal } from "nsh";
import { type Access, llamaDown, llamaHealthUp, noAccess, readLlama, readMcp } from "./core/access";
import { type CreditLot, parseCredits } from "./core/credits";
import { clockSeconds, clamp01 } from "./core/format";
import { type Host, shortError } from "./core/host";
import { flag, isRecord, type Json, num, parseObject, str } from "./core/json";
import {
  dayTime,
  emptyKeepBook,
  GRAB_WON_MS,
  IDLE_KEEP_CHOICES,
  isChoiceKnown,
  type KeepBook,
  type KeepChoice,
  KEEPER_REV,
  keepText as formatKeepText,
  parseKeepBook,
  parseReminders,
  type Reminder,
} from "./core/keep";
import { emptyLedger, type Ledger, ledgerLive, measuredRate, parseLedger, pendingCU, spent } from "./core/ledger";
import { type Catalog, emptyCatalog, type Model, parseRunners } from "./core/models";
import {
  cannotHideGroup as railCannotHideGroup,
  cannotHideModel as railCannotHideModel,
  canMoveGroup as railCanMoveGroup,
  canMoveModel as railCanMoveModel,
  groupLabel,
  hiddenGroupsList,
  hiddenModelsList,
  hiddenSummary,
  type ModelGroup,
  moveGroup as railMoveGroup,
  moveModel as railMoveModel,
  orderedGroups as railOrderedGroups,
  type RailActivity,
  type RailPrefs,
  readRailPrefs,
  reorderGroup as railReorderGroup,
  reorderModel as railReorderModel,
  sortedSet,
  visibleGroups as railVisibleGroups,
  visibleGroupSlots as railVisibleGroupSlots,
} from "./core/rail";
import { parseStatus, type Status } from "./core/status";
import { emptyHistoryBook, type HistoryBook, historyWindowSummary, parseHistoryBook } from "./core/usage";
import { newerThan, RELEASES, UPDATE_EVERY, versionNumbers } from "./core/update";
import { readWakeLine, WAKE_STAGES, wakeStageOf } from "./core/wake";

export const GPUS = ["G4", "H100", "A100", "L4", "T4"] as const;
export type Gpu = (typeof GPUS)[number];
/** Minutes without use before the runtime is released (idle mode). */
export const IDLE_CHOICES = IDLE_KEEP_CHOICES;
export type Theme = "dark" | "light";
export type Page = "dashboard" | "connection";

/** What the bridge's auth_status reports (the official Colab ledger). */
export interface Account {
  known: boolean;
  loggedIn: boolean;
  email: string;
  balance: number;
  burn: number;
  active: number;
  endpoint: string;
  endpoints: string[];
  accel: string;
  credits: CreditLot[];
}

export interface Wake {
  /** What it asked for: the choice may change while a grab goes on for hours. */
  gpu: Gpu;
  startedAt: number;
  stage: number;
  /** The bridge's latest progress line. */
  line: string;
  /** It reuses a runtime that was already assigned. */
  redeploying: boolean;
  /** Set while it keeps asking for a machine Colab has none of; null once it has one. */
  grab: Grab | null;
}

export interface Grab {
  /** Number of refused attempts so far (0 before first refusal). */
  tries: number;
  /** 1-based current attempt number. */
  attempt: number;
  /** Timestamp when the current (or scheduled next) attempt began/begins. */
  askedAt: number;
  reason: string;
  /** When the next try is due. */
  nextAt: number;
  stopping: boolean;
}

export interface ModelVariant {
  id: string;
  quant: string;
  why: string;
  sizeGB: number;
  needGB: number;
  fits: boolean;
  context: number;
}

export interface ModelOffer {
  repo: string;
  downloads: number;
}

export interface RemovedModel {
  slug: string;
  name: string;
}

export interface Toast {
  id: number;
  text: string;
  undo?: () => void;
}

/** A question that stops everything else until it is answered. */
export interface Ask {
  title: string;
  body: string;
  yes: string;
  danger?: boolean;
  run: () => void;
}

export interface QuitAsk {
  onReleaseAndQuit: () => void;
  onKeepAndQuit: () => void;
}

/** A control call the server refused: the token here is missing or of an earlier deployment. */
class Unauthorized extends Error {}

const TICK = 2500;
const HISTORY = 48;
const LOG_LINES = 300;
const PUSH_TIMEOUT = 90_000;
const PUSH_RETRY = 60_000;
const MODEL_TIMEOUT = 190_000;
const FLY_TOUCHDOWN_MS = 340;
const FLY_FINISH_MS = 580;
/** The keeper writes its file every 30 s; past this it is not taken for alive without asking. */
const KEEPER_STALE = 90_000;
const noAccount: Account = { known: false, loggedIn: false, email: "", balance: 0, burn: 0, active: 0, endpoint: "", endpoints: [], accel: "", credits: [] };

function choice<T extends string | number>(all: readonly T[], value: unknown, fallback: T): T {
  return all.includes(value as T) ? (value as T) : fallback;
}

function cleanHfLink(raw: string): string {
  const trimmed = raw.trim();
  // Strip query/fragment so bridge shell argument validation passes cleanly.
  return trimmed.replace(/[?#].*$/, "");
}

/** What the 2.5 s tick asks for. Shown: status every tick, account every 40 s while connected
 * (or every 10 min as a safety refresh when keeper is actively updating ledger.json), access
 * probes every 10 s while a runtime exists. Tray only: status every 30 s (enough for the 5-minute
 * idle warning), account every 80 s (or 10 min when keeper is fresh), no probes. */
export function schedule(tick: number, hidden: boolean, connected: boolean, active: number, keeperFresh = false) {
  const accountEvery = keeperFresh ? 240 : hidden ? 32 : connected ? 16 : 32;
  if (hidden) return { status: tick % 12 === 0, account: tick % accountEvery === 0, access: false };
  return {
    status: true,
    account: tick % accountEvery === 0,
    access: (tick % 4 === 0 && (connected || active > 0)) || tick % 24 === 0,
  };
}

/** ok:false is an API error, not an empty ledger: the caller keeps the last good numbers rather
 * than show 0 CU and "not billing", which would also disable release while a runtime may bill. */
export function parseAccount(m: Json): Account | { error: string } {
  if (!flag(m, "ok")) return { error: str(m, "error", "未知错误") };
  const sessions = Array.isArray(m.sessions) ? m.sessions.filter(isRecord) : [];
  const first = sessions[0] ?? {};
  const endpoints = sessions.map((s) => str(s, "endpoint")).filter(Boolean);
  return {
    known: true,
    loggedIn: flag(m, "logged_in"),
    email: str(m, "email"),
    balance: num(m, "paid_balance"),
    burn: num(m, "burn_rate_hourly"),
    active: num(m, "active_assignments"),
    endpoint: str(first, "endpoint"),
    endpoints,
    accel: str(first, "accelerator"),
    credits: parseCredits(m),
  };
}

export type Console = Awaited<ReturnType<typeof createConsole>>;

export async function createConsole(host: Host) {
  const { paths } = host;

  // ─── Settings (read-merge-write, so keys of other versions survive) ─────────
  const loadSettings = async (): Promise<Json> => {
    const file = await host.readFile(paths.settings);
    return file ? parseObject(file.text) : {};
  };
  let writing: Promise<void> = Promise.resolve();
  const save = (changes: Json): void => {
    writing = writing
      .then(async () => host.writeFile(paths.settings, JSON.stringify({ ...(await loadSettings()), ...changes }, null, 2)))
      .catch((e: unknown) => log(`设置没能保存：${shortError(e)}`));
  };

  const settings = await loadSettings().catch((): Json => ({}));

  // ─── State ──────────────────────────────────────────────────────────────────
  const serverURL = signal(str(settings, "colabServerURL"));
  const tsURL = signal(str(settings, "accessTailscaleURL"));
  const mcpURL = signal(str(settings, "accessMcpURL", "http://127.0.0.1:3426"));
  const mcpRoot = signal(str(settings, "accessMcpRoot", host.defaultMcpRoot));
  const gpu = signal<Gpu>(choice(GPUS, settings.wakeGPUChoiceV2, "G4"));
  const wakeLoadLast = signal<boolean>(flag(settings, "wakeLoadLast"));
  // Any non-standard idleMinutes (including legacy 0) normalizes to 30 for new machines.
  const idleMinutes = signal<number>(choice(IDLE_KEEP_CHOICES, settings.idleTimeoutMinutes, 30));
  const theme = signal<Theme>(choice(["dark", "light"], settings.consoleTheme, "dark"));
  const lastModel = signal(str(settings, "selectedModelID"));
  const ctxK = num(settings, "contextLengthK", 256);
  const hfToken = str(settings, "hfToken");

  const railPrefs = signal<RailPrefs>(readRailPrefs(settings));
  const hiddenOpen = signal(false);
  const flyingGroup = signal("");
  const flyingModel = signal("");
  const flyPhase = signal<0 | 1 | 2>(0);
  let flyGen = 0;

  const shown = signal(true);
  const minimized = signal(false);
  const now = signal(Date.now());
  const page = signal<Page>("dashboard");
  const catalog = signal<Catalog>(emptyCatalog);
  const connected = signal(false);
  const failures = signal(0);
  const status = signal<Status | null>(null);
  const statusAt = signal(0);
  const account = signal<Account>(noAccount);
  const accountAt = signal(0);
  const accountFailures = signal(0);
  const rawLedger = signal<Ledger>(emptyLedger);
  const historyBook = signal<HistoryBook>(emptyHistoryBook());
  const keepBook = signal<KeepBook>(emptyKeepBook());
  const reminder = signal<Reminder | null>(null);
  const access = signal<Access>(noAccess);
  const rawKeeperAlive = signal(false);
  const keeperEndpoint = signal("");
  const keeperRev = signal(KEEPER_REV);
  const history = signal<{ at: number; vram: number[]; ram: number[]; disk: number[] }>({ at: 0, vram: [], ram: [], disk: [] });

  const logs = signal<string[]>([]);
  const serverLog = signal<string[]>([]);
  const logsOpen = signal(false);
  const logsAlert = signal(false);
  const toasts = signal<Toast[]>([]);

  const wake = signal<Wake | null>(null);
  const grabWon = signal(false);
  /** Why the last wake failed, and where: shown until the next wake, a connection, or dismissed. */
  const wakeFailure = signal<{ stage: number; reason: string } | null>(null);
  const switching = signal<{ id: string; at: number; asking: boolean } | null>(null);
  const releasing = signal(false);
  const discovering = signal(false);
  const mcpStarting = signal(false);
  const mcpError = signal("");
  const ask = signal<Ask | null>(null);
  const quitAsk = signal<QuitAsk | null>(null);

  // Model manager state (outlives the modal while closed)
  const manageOpen = signal(false);
  const modelLink = signal("");
  const modelBusy = signal<"" | "inspect" | "add" | "remove" | "restore">("");
  const modelError = signal("");
  const modelNoHelper = signal(false);
  const modelOffers = signal<ModelOffer[]>([]);
  const modelChecked = signal("");
  const modelRepo = signal("");
  const modelVariants = signal<ModelVariant[]>([]);
  const modelBest = signal("");
  const modelPick = signal("");
  const modelManages = signal(false);
  const modelRefuses = signal("");
  const removedModels = signal<RemovedModel[]>([]);

  const binding = signal(false);
  const skipSignIn = signal(false);
  const authBusy = signal(false);
  const updateTag = signal("");

  let userClearedURL = false;
  let tokenStale = false;
  let idleWarned = false;
  let lastDiscover = 0;
  let lastKeeperStart = 0;
  let runnersStamp: string | null = null;
  let ledgerStamp: string | null = null;
  let ignoreLedgerStamp: string | null = null;
  let historyStamp: string | null = null;
  let keepStamp: string | null = null;
  let remindersStamp: string | null = null;
  let authGen = 0;
  let statusEpoch = 0;
  let inspectGen = 0;
  let queuedInspect = "";
  let reminderSeen = num(settings, "reminderSeen", 0);
  let listChanged = false;
  let sentSHA = "";
  let pushedAt = 0;
  let updateAt = num(settings, "updateCheckedAt") * 1000;
  const updateOff = str(settings, "updateCheck") === "off";
  /** Counts releases: an access probe begun before one describes an instance that is gone. */
  let accessEpoch = 0;

  if (!updateOff && newerThan(str(settings, "updateLatest"), host.version)) updateTag.set(str(settings, "updateLatest"));

  // ─── Log and toasts ─────────────────────────────────────────────────────────
  function log(line: string): void {
    logs.update((l) => [...l, `${clockSeconds(Date.now())} ${line}`].slice(-LOG_LINES));
  }
  let toastId = 0;
  const toast = (text: string, undo?: () => void) => toasts.update((l) => [...l, { id: ++toastId, text, undo }].slice(-3));
  const dropToast = (id: number) => toasts.update((l) => l.filter((t) => t.id !== id));
  const flash = (text: string) => {
    toast(text);
    log(text);
  };
  const notify = (title: string, body: string) => {
    log(`${title}：${body}`);
    logsAlert.set(!logsOpen());
    host.notify(title, body);
  };

  /** Runs `fn` unless a run with the same name is still going. */
  const running = new Set<string>();
  const once = async (name: string, fn: () => Promise<void>): Promise<void> => {
    if (running.has(name)) return;
    running.add(name);
    try {
      await fn();
    } catch (e) {
      log(`${name}：${shortError(e)}`);
    } finally {
      running.delete(name);
    }
  };

  // ─── Derived ────────────────────────────────────────────────────────────────
  const live = computed(() => (connected() ? status() : null));
  const modelById = (id: string): Model | undefined => catalog().models.find((m) => m.id === id);
  const modelName = (id: string) => modelById(id)?.name ?? id;
  /** F6: the catalog model that will auto-load after a fresh wake when wakeLoadLast is on. */
  const wakeLoadTarget = computed<Model | null>(() => {
    const id = lastModel();
    return id ? modelById(id) ?? null : null;
  });

  const served = computed<{ alias: string; model: Model | undefined } | null>(() => {
    const llm = live()?.llm_server;
    if (llm && !llm.online) return null;
    const alias = llm ? llm.alias : access().llama.ok ? access().llama.alias : null;
    if (alias === null) return null;
    const byAlias = alias ? catalog().models.find((m) => m.alias === alias) : undefined;
    const byId = llm && !byAlias ? modelById(llm.modelId) : undefined;
    return { alias, model: byAlias ?? (byId && !(byId.alias && alias) ? byId : undefined) };
  });

  const switchCost = () => {
    const on = served();
    if (!on) return "下载并装载要几分钟。";
    return `云端正在运行 ${on.model?.name ?? on.alias}，切换会先停掉它：网页、Magpie 和 MCP 里正在进行的对话会中断。新模型下载并装载要几分钟。`;
  };

  const loadingModel = computed(() =>
    switching() !== null || !!live()?.is_loading_vram || !!live()?.is_downloading || live()?.llm_server?.state === "starting");
  const modelStuck = computed(() => live()?.llm_server?.state === "stuck");
  const inferring = computed(() => (live() ? (live()!.llm_server?.slotsBusy ?? 0) : access().llama.slotsBusy) > 0);
  const recovering = computed(() => !connected() && account().active > 0);
  const busy = computed(() => !!wake() || grabWon() || releasing() || discovering() || loadingModel() || inferring() || recovering());

  const sinceStatus = () => (statusAt() ? Math.min(60, Math.max(0, (now() - statusAt()) / 1000)) : 0);
  const idleRemaining = computed(() => Math.floor(Math.max(0, (live()?.idle_remaining_seconds ?? 0) - sinceStatus())));
  const uptime = computed(() => Math.floor((live()?.uptime_seconds ?? 0) + sinceStatus()));

  /** Only adopt ledger.json and keeper liveness when keeper.json's endpoint belongs to the
   * current account (or is still empty during a fresh boot, or before account is known on start).
   * Prevents account A's still-running keeper from leaking A's balance/spend into account B. */
  const keeperMatchesAccount = computed(() => {
    const acct = account();
    if (!acct.known) return true;
    if (!acct.loggedIn) return false;
    const ep = keeperEndpoint();
    return !ep || acct.endpoints.includes(ep);
  });
  const ledger = computed<Ledger>(() => (keeperMatchesAccount() ? rawLedger() : emptyLedger));
  const keeperAlive = computed(() => rawKeeperAlive() && keeperMatchesAccount());

  const billingLive = computed(() =>
    ledgerLive(ledger(), now()) && !(account().known && account().active === 0 && accountAt() > ledger().checkedAt));
  const officialRate = computed(() =>
    account().burn || (billingLive() ? ledger().officialRate : 0) || (live()?.cu_burn_rate_per_hour ?? 0));
  const rate = computed(() => {
    const measured = billingLive() ? measuredRate(ledger()) : null;
    return measured ?? { rate: officialRate(), steps: 0 };
  });
  const balance = computed(() => (ledger().checkedAt > accountAt() ? ledger().balance : account().balance));
  const balanceReadAt = computed(() => Math.max(accountAt(), ledger().checkedAt));
  const pending = computed(() => (billingLive() ? pendingCU(ledger(), rate().rate, now()) : 0));
  const signingIn = computed(() => binding() || (account().known && !account().loggedIn && !connected() && !skipSignIn()));

  const historySummary = computed(() => {
    const l = ledger();
    const rawUse = live()?.use ?? null;
    const liveUse = rawUse ? { busyS: rawUse.busy_s, loadingS: rawUse.loading_s, idleS: rawUse.idle_s } : null;
    const hasOngoing = !!l.session && !l.session.ended && (billingLive() || connected() || account().active > 0);
    const liveSession = hasOngoing && l.session
      ? { startMs: l.session.startAt, spent: spent(l), exact: l.session.exact, use: liveUse }
      : null;
    return historyWindowSummary(historyBook(), now(), liveSession);
  });

  /** Endpoint of the currently held machine, or "" when none. */
  const machine = computed(() => {
    if (account().active > 0) return account().endpoint;
    if (!account().known && connected() && keeperAlive()) return keeperEndpoint();
    return "";
  });

  /** Active keep policy for the current machine (or next machine when none). */
  const kept = computed<KeepChoice>(() => {
    const fallback: KeepChoice = { mode: "idle", minutes: idleMinutes(), untilMs: 0, cap: 0, before: 0, setAtMs: 0 };
    const ep = machine();
    const book = keepBook();
    if (ep) {
      const c = book.machines[ep];
      if (c && isChoiceKnown(c)) return c;
      const st = live();
      if (st) {
        if (st.idle_timeout_minutes <= 0) return { mode: "hold", minutes: 0, untilMs: 0, cap: 0, before: 0, setAtMs: 0 };
        return { mode: "idle", minutes: Math.round(st.idle_timeout_minutes), untilMs: 0, cap: 0, before: 0, setAtMs: 0 };
      }
      return fallback;
    }
    return isChoiceKnown(book.next) ? book.next : fallback;
  });

  const keepText = computed(() => formatKeepText(kept(), now()));

  const serverUpdateNeeded = computed(() => {
    const st = live();
    return !!st && !!st.server_version && !!host.localServerVersion && st.server_version !== host.localServerVersion;
  });

  // ─── Rail derived & actions ─────────────────────────────────────────────────
  const railActivity = computed<RailActivity>(() => ({
    runningId: served()?.model?.id ?? "",
    switchingId: switching()?.id ?? "",
  }));
  const orderedGroups = computed(() => railOrderedGroups(catalog().models, railPrefs()));
  const visibleGroups = computed(() => railVisibleGroups(catalog().models, railPrefs(), railActivity()));
  const visibleGroupSlots = computed(() => railVisibleGroupSlots(catalog().models, railPrefs(), railActivity()));
  const hiddenGroups = computed(() => hiddenGroupsList(catalog().models, railPrefs(), railActivity()));
  const hiddenModels = computed(() => hiddenModelsList(catalog().models, railPrefs(), railActivity()));
  const hiddenSummaryText = computed(() => hiddenSummary(catalog().models, railPrefs(), railActivity()));
  const hasHiddenInRail = computed(() => hiddenGroups().length > 0 || hiddenModels().length > 0);

  const startFlight = (groupKey: string, modelId: string) => {
    const gen = ++flyGen;
    batch(() => {
      flyingGroup.set(groupKey);
      flyingModel.set(modelId);
      flyPhase.set(1);
    });
    setTimeout(() => {
      if (flyGen === gen) flyPhase.set(2);
    }, FLY_TOUCHDOWN_MS);
    setTimeout(() => {
      if (flyGen === gen) {
        batch(() => {
          flyingGroup.set("");
          flyingModel.set("");
          flyPhase.set(0);
        });
      }
    }, FLY_FINISH_MS);
  };

  const settleFlight = () => {
    flyGen++;
    batch(() => {
      flyingGroup.set("");
      flyingModel.set("");
      flyPhase.set(0);
    });
  };

  const groupFolded = (key: string) => railPrefs().collapsedGroups.has(key);
  const groupHidden = (key: string) => railPrefs().hiddenGroups.has(key);
  const modelHidden = (id: string) => railPrefs().hiddenModels.has(id);
  const groupPinned = (key: string) => railPrefs().pinnedGroups.has(key);
  const modelPinned = (id: string) => railPrefs().pinnedModels.has(id);

  const toggleGroup = (key: string) => {
    const next = new Set(railPrefs().collapsedGroups);
    if (next.has(key)) next.delete(key);
    else next.add(key);
    railPrefs.update((p) => ({ ...p, collapsedGroups: next }));
    save({ collapsedGroups: sortedSet(next) });
  };

  const cannotHideModel = (m: Model) => railCannotHideModel(m, railActivity());
  const cannotHideGroup = (g: ModelGroup) => railCannotHideGroup(g, railActivity());

  const setGroupHidden = (key: string, hide: boolean) => {
    const next = new Set(railPrefs().hiddenGroups);
    if (hide) next.add(key);
    else next.delete(key);
    railPrefs.update((p) => ({ ...p, hiddenGroups: next }));
    save({ hiddenGroups: sortedSet(next) });
    if (!hide && !hasHiddenInRail()) hiddenOpen.set(false);
  };

  const hideGroup = (g: ModelGroup) => {
    if (cannotHideGroup(g)) return;
    setGroupHidden(g.key, true);
    toast(`已隐藏 ${groupLabel(g)}`, () => setGroupHidden(g.key, false));
  };

  const setModelHidden = (id: string, hide: boolean) => {
    const next = new Set(railPrefs().hiddenModels);
    if (hide) next.add(id);
    else next.delete(id);
    railPrefs.update((p) => ({ ...p, hiddenModels: next }));
    save({ hiddenModels: sortedSet(next) });
    if (!hide && !hasHiddenInRail()) hiddenOpen.set(false);
  };

  const hideModel = (m: Model) => {
    if (cannotHideModel(m)) return;
    setModelHidden(m.id, true);
    toast(`已隐藏 ${m.name}`, () => setModelHidden(m.id, false));
  };

  const toggleGroupPin = (key: string) => {
    const pin = !groupPinned(key);
    const before = visibleGroups().findIndex((g) => g.key === key);
    const next = new Set(railPrefs().pinnedGroups);
    if (pin) next.add(key);
    else next.delete(key);
    railPrefs.update((p) => ({ ...p, pinnedGroups: next }));
    save({ pinnedGroups: sortedSet(next) });
    const after = visibleGroups().findIndex((g) => g.key === key);
    if (pin && before >= 0 && after >= 0 && after !== before) startFlight(key, "");
  };

  const visibleModelIndex = (id: string) => {
    for (const g of visibleGroups()) {
      const idx = g.models.findIndex((m) => m.id === id);
      if (idx >= 0) return idx;
    }
    return -1;
  };

  const toggleModelPin = (id: string) => {
    const pin = !modelPinned(id);
    const before = visibleModelIndex(id);
    const next = new Set(railPrefs().pinnedModels);
    if (pin) next.add(id);
    else next.delete(id);
    railPrefs.update((p) => ({ ...p, pinnedModels: next }));
    save({ pinnedModels: sortedSet(next) });
    const after = visibleModelIndex(id);
    if (pin && before >= 0 && after >= 0 && after !== before) startFlight("", id);
  };

  const applyGroupReorder = (srcKey: string, res: ReturnType<typeof railReorderGroup>) => {
    if (!res.changed) return;
    const pinChanged = sortedSet(res.pinnedGroups).join("\n") !== sortedSet(railPrefs().pinnedGroups).join("\n");
    railPrefs.update((p) => ({ ...p, groupOrder: res.groupOrder, pinnedGroups: res.pinnedGroups }));
    save(pinChanged ? { groupOrder: res.groupOrder, pinnedGroups: sortedSet(res.pinnedGroups) } : { groupOrder: res.groupOrder });
    startFlight(srcKey, "");
  };

  const reorderGroup = (srcKey: string, dstKey: string) =>
    applyGroupReorder(srcKey, railReorderGroup(catalog().models, railPrefs(), srcKey, dstKey));
  const canMoveGroup = (key: string, delta: -1 | 1) => railCanMoveGroup(catalog().models, railPrefs(), railActivity(), key, delta);
  const moveGroup = (key: string, delta: -1 | 1) =>
    applyGroupReorder(key, railMoveGroup(catalog().models, railPrefs(), railActivity(), key, delta));

  const applyModelReorder = (srcId: string, res: ReturnType<typeof railReorderModel>) => {
    if (!res.changed) return;
    const pinChanged = sortedSet(res.pinnedModels).join("\n") !== sortedSet(railPrefs().pinnedModels).join("\n");
    railPrefs.update((p) => ({ ...p, modelOrder: res.modelOrder, pinnedModels: res.pinnedModels }));
    save(pinChanged ? { modelOrder: res.modelOrder, pinnedModels: sortedSet(res.pinnedModels) } : { modelOrder: res.modelOrder });
    startFlight("", srcId);
  };

  const reorderModel = (groupKey: string, srcId: string, dstId: string) =>
    applyModelReorder(srcId, railReorderModel(catalog().models, railPrefs(), groupKey, srcId, dstId));
  const canMoveModel = (groupKey: string, id: string, delta: -1 | 1) =>
    railCanMoveModel(catalog().models, railPrefs(), railActivity(), groupKey, id, delta);
  const moveModel = (groupKey: string, id: string, delta: -1 | 1) =>
    applyModelReorder(id, railMoveModel(catalog().models, railPrefs(), railActivity(), groupKey, id, delta));

  // ─── Server ─────────────────────────────────────────────────────────────────
  const token = async (): Promise<string> => {
    const file = await host.readFile(paths.token);
    return file ? str(parseObject(file.text), "token") : "";
  };
  const call = async (base: string, path: string, body?: Json): Promise<Status> => {
    const r = await host.request(base + path, { method: body ? "POST" : "GET", token: await token(), body });
    if (r.status === 401) throw new Unauthorized("控制令牌无效，正在从云端重新取");
    if (r.status !== 200) {
      const msg = str(r.json, "message");
      throw new Error(msg || `HTTP ${r.status}`);
    }
    return parseStatus(r.json);
  };

  const setServerURL = (url: string, byUser: boolean) => {
    const u = url.trim().replace(/\/+$/, "");
    if (u) userClearedURL = false;
    else if (byUser) userClearedURL = true;
    if (u === serverURL()) return;
    batch(() => {
      serverURL.set(u);
      failures.set(0);
      if (!u) connected.set(false);
    });
    save({ colabServerURL: u });
  };

  const noteAuth = (e: unknown) => {
    if (!(e instanceof Unauthorized)) return;
    tokenStale = true;
    void discover(false);
  };

  const warnIdle = (st: Status) => {
    if (st.idle_timeout_minutes <= 0 || st.idle_remaining_seconds < 0) return;
    if (st.idle_remaining_seconds <= 300 && !idleWarned) {
      idleWarned = true;
      const mins = Math.max(1, Math.floor(st.idle_remaining_seconds / 60));
      notify("Colab 实例快被自动释放", `已闲置，约 ${mins} 分钟后释放。还要用就点「续时」，或在网页里发条消息。`);
    } else if (st.idle_remaining_seconds > 360) {
      idleWarned = false;
    }
  };

  // ─── Runners sync to live VM ────────────────────────────────────────────────
  const listDiffers = () => {
    const st = live();
    const sha = catalog().sha;
    if (!connected() || !st || wake() || !sha) return false;
    if (!st.runners_sha) return listChanged && sentSHA !== sha;
    return st.runners_sha !== sha;
  };
  const listBehind = () => listDiffers() && sentSHA !== catalog().sha;

  const pushList = () =>
    once("同步清单", async () => {
      const sha = catalog().sha;
      if (!sha) return;
      try {
        const m = await host.bridge("push_runners", [], PUSH_TIMEOUT);
        if (!flag(m, "ok")) {
          log(`新的模型清单没传到 G4，一分钟后再试：${str(m, "error", "未知错误")}`);
          return;
        }
        if (str(m, "state") === "sent") {
          sentSHA = sha;
          listChanged = false;
        }
      } catch (e) {
        log(`新的模型清单没传到 G4，一分钟后再试：${shortError(e)}`);
      }
    });

  const syncList = () => {
    if (!listBehind() || Date.now() - pushedAt < PUSH_RETRY) return;
    pushedAt = Date.now();
    void pushList();
  };

  const applyStatus = (st: Status) => {
    tokenStale = false;
    const push = (list: number[], used: number, total: number) =>
      total > 0 ? [...list, clamp01(used / total)].slice(-HISTORY) : list;
    batch(() => {
      status.set(st);
      statusAt.set(Date.now());
      now.set(Date.now());
      connected.set(true);
      failures.set(0);
      wakeFailure.set(null);
      history.update((h) => ({
        at: Date.now(),
        vram: push(h.vram, st.vram_used_gb, st.vram_total_gb),
        ram: push(h.ram, st.ram_used_gb, st.ram_total_gb),
        disk: push(h.disk, st.disk_used_gb, st.disk_total_gb),
      }));
      if (st.console_lines.length) serverLog.set(st.console_lines);
      if (/失败|异常/.test(st.task_message)) logsAlert.set(!logsOpen());
    });
    const job = switching();
    if (job && !job.asking && !st.is_loading_vram && !st.is_downloading && st.llm_server?.state !== "starting") {
      switching.set(null);
      const llm = st.llm_server;
      if (llm?.online && llm.modelId === job.id) flash(`${modelName(job.id)} 已就绪`);
      else notify(`${modelName(job.id)} 加载失败`, st.task_message);
    }
    warnIdle(st);
    syncList();
  };

  const pollStatus = (url: string) =>
    once("状态", async () => {
      const epoch = statusEpoch;
      try {
        const st = await call(url, "/api/status");
        if (url !== serverURL() || epoch !== statusEpoch) return;
        const was = connected();
        applyStatus(st);
        if (!was) {
          log(`已连接云端 ${st.gpu_name}`);
          void readRemindersFile();
        }
      } catch (e) {
        if (url !== serverURL() || epoch !== statusEpoch) return;
        if (!tokenStale) noteAuth(e);
        failures.update((n) => n + 1);
        if (failures() >= 5 && connected()) {
          connected.set(false);
          log(`云端服务连不上了（${shortError(e)}），等待自动找回…`);
        }
      }
    });

  const control = (name: string, path: string, body: Json, failed: string, done?: () => void) => {
    const url = serverURL();
    if (!url || !connected()) return Promise.resolve();
    return once(name, async () => {
      statusEpoch++;
      try {
        const st = await call(url, path, body);
        statusEpoch++;
        applyStatus(st);
        done?.();
      } catch (e) {
        flash(`${failed}：${shortError(e)}`);
        noteAuth(e);
      }
    });
  };

  // ─── Account & credits ──────────────────────────────────────────────────────
  const clearCachedBalance = (resetAccount: "none" | "logout" | "switch" = "none") => {
    ignoreLedgerStamp = ledgerStamp;
    ledgerStamp = null;
    batch(() => {
      rawLedger.set(emptyLedger);
      accountAt.set(0);
      if (resetAccount === "logout") {
        accountFailures.set(0);
        account.set({ ...noAccount, known: true, loggedIn: false });
      } else if (resetAccount === "switch") {
        accountFailures.set(0);
        account.set(noAccount);
      }
    });
  };

  const refreshAccount = () =>
    once("查询账号", async () => {
      const gen = authGen;
      let m: Json;
      try {
        m = await host.bridge("auth_status", [], 75_000);
      } catch (e) {
        if (gen !== authGen) return;
        batch(() => {
          accountFailures.update((n) => n + 1);
          now.set(Date.now());
        });
        log(`查询 Colab 账号失败：${shortError(e)}`);
        return;
      }
      if (gen !== authGen) return;
      const acct = parseAccount(m);
      if ("error" in acct) {
        batch(() => {
          accountFailures.update((n) => n + 1);
          now.set(Date.now());
        });
        if (flag(m, "reauth_required")) {
          clearCachedBalance("logout");
        }
        log(`查询 Colab 账号失败：${acct.error}`);
        return;
      }
      const prevEmail = account().email;
      const switched = prevEmail !== "" && acct.email !== "" && prevEmail.toLowerCase() !== acct.email.toLowerCase();
      if (!acct.loggedIn || switched) clearCachedBalance();
      batch(() => {
        accountFailures.set(0);
        account.set(acct);
        accountAt.set(Date.now());
        now.set(Date.now());
      });
      if (switched) void ensureKeeper();
      void readRemindersFile();
    });

  const saveCreditArrivals = async (lots: string[]): Promise<{ error: string }> => {
    try {
      const m = await host.bridge("credits", lots, 60_000);
      if (!flag(m, "ok")) return { error: str(m, "error", "没有保存，稍后再试") };
      account.update((a) => ({ ...a, credits: parseCredits(m) }));
      flash("已记下到账日");
      return { error: "" };
    } catch (e) {
      return { error: `没有保存：${shortError(e)}` };
    }
  };

  const authCommand = async (command: "auth_url" | "auth_code" | "auth_logout", args: string[], fallback: string): Promise<Json | string> => {
    authBusy.set(true);
    try {
      const m = await host.bridge(command, args, 90_000);
      return flag(m, "ok") || str(m, "auth_url") ? m : str(m, "error", fallback);
    } catch (e) {
      return shortError(e);
    } finally {
      authBusy.set(false);
    }
  };

  const startBinding = () =>
    once("绑定", async () => {
      if (wake()?.grab) flash("先停止抢机器：抢到的会算在现在这个账号上");
      await endGrab();
      const m = await authCommand("auth_url", [], "没有返回授权链接");
      if (typeof m === "string") return flash(`生成授权链接失败：${m}`);
      binding.set(true);
      host.openUrl(str(m, "auth_url"));
      flash("已在浏览器打开 Google 授权页，授权后把页面上的授权码粘贴回来");
    });

  const submitAuthCode = async (pasted: string): Promise<boolean> => {
    const code = /%[0-9A-Fa-f]{2}/.test(pasted) ? decodeURIComponent(pasted.trim()) : pasted.trim();
    if (!code || authBusy()) return false;
    const m = await authCommand("auth_code", [code], "授权码无效或已过期，请重新绑定");
    if (typeof m === "string") {
      flash(`绑定失败：${m}`);
      return false;
    }
    authGen++;
    clearCachedBalance("switch");
    batch(() => {
      binding.set(false);
      skipSignIn.set(false);
    });
    flash("已绑定 Google 账号");
    void refreshAccount();
    return true;
  };

  const logout = () =>
    once("退出账号", async () => {
      await endGrab();
      const m = await authCommand("auth_logout", [], "未知错误");
      if (typeof m !== "string") {
        authGen++;
        clearCachedBalance("logout");
      }
      flash(typeof m === "string" ? `退出账号失败：${m}` : "已退出 Google 账号");
      await refreshAccount();
    });

  // ─── Files other programs write ─────────────────────────────────────────────
  const reloadCatalog = async () => {
    let found: string | null = null;
    let path = "";
    for (path of paths.runners) if ((found = await host.fileStamp(path)) !== null) break;
    if (found === runnersStamp) return;
    runnersStamp = found;
    const file = found === null ? null : await host.readFile(path);
    let next = emptyCatalog;
    try {
      if (file) next = parseRunners(file.text);
    } catch (e) {
      log(`模型清单读不出来：${path}（${shortError(e)}）`);
    }
    if (catalog().sha) listChanged = true;
    batch(() => {
      catalog.set(next);
      if (!tsURL() && next.tailnetURL) tsURL.set(next.tailnetURL);
    });
  };

  const recheckModels = async () => {
    runnersStamp = null;
    await reloadCatalog();
    const n = catalog().models.length;
    flash(n > 0 ? `找到 ${n} 个模型` : "还没有找到模型清单");
  };

  const readLedger = async () => {
    const stamp = await host.fileStamp(paths.ledger);
    if (stamp === null || stamp === ledgerStamp || stamp === ignoreLedgerStamp) return;
    const file = await host.readFile(paths.ledger);
    if (file) {
      rawLedger.set(parseLedger(parseObject(file.text)));
      ignoreLedgerStamp = null;
      ledgerStamp = stamp;
    }
  };

  const readHistoryFile = async () => {
    const stamp = await host.fileStamp(paths.history);
    if (stamp === null) {
      if (historyStamp !== null) {
        historyStamp = null;
        historyBook.set(emptyHistoryBook());
      }
      return;
    }
    if (stamp === historyStamp) return;
    const file = await host.readFile(paths.history);
    if (!file) return;
    historyStamp = stamp;
    const { book, error } = parseHistoryBook(file.text);
    if (error) {
      log(`history.json 读不出来（已忽略，未改写）：${error}`);
      historyBook.set(emptyHistoryBook());
      return;
    }
    historyBook.set(book);
  };

  const readKeepFile = async (force = false) => {
    if (!force && keepBusy) return;
    const stamp = await host.fileStamp(paths.keep);
    if (stamp === null) {
      if (keepStamp !== null || force) {
        keepStamp = null;
        keepBook.set(emptyKeepBook());
      }
      return;
    }
    if (!force && stamp === keepStamp) return;
    const file = await host.readFile(paths.keep);
    if (file) {
      try {
        keepBook.set(parseKeepBook(parseObject(file.text)));
      } catch {
        // Keep last good policy if mid-write.
      }
    }
    keepStamp = stamp;
  };

  const readRemindersFile = async () => {
    // Wait until account is known or machine() is resolved before consuming reminders.
    if (!account().known && !machine()) return;
    const stamp = await host.fileStamp(paths.reminders);
    if (stamp === null || stamp === remindersStamp) return;
    remindersStamp = stamp;
    const file = await host.readFile(paths.reminders);
    if (!file) return;
    let items: Reminder[] = [];
    try {
      items = parseReminders(parseObject(file.text));
    } catch {
      return;
    }
    const prevSeen = reminderSeen;
    const curNow = Date.now();
    for (const r of items) {
      if (r.id <= prevSeen) continue;
      reminderSeen = Math.max(reminderSeen, r.id);
      if (curNow - r.atMs > 3600_000) continue;
      notify(r.title, r.body);
      if (r.kind === "ended") {
        reminder.set(null);
        void refreshAccount();
      } else if (r.endpoint && r.endpoint === machine()) {
        reminder.set(r);
      }
    }
    if (reminderSeen !== prevSeen) save({ reminderSeen });
  };

  const ensureKeeper = () =>
    once("后台保活", async () => {
      await readKeepFile();
      const file = await host.readFile(paths.keeper);
      let ended = true;
      let ep = "";
      let rev = 1;
      try {
        if (file) {
          const obj = parseObject(file.text);
          ended = str(obj, "exit_reason") !== "";
          ep = str(obj, "endpoint");
          rev = Math.max(1, Math.trunc(num(obj, "rev", 1)));
        }
      } catch (e) {
        log(`keeper.json 读不出来：${shortError(e)}`);
      }
      const alive = !ended && !!file && Date.now() - file.modifiedAt < KEEPER_STALE;
      batch(() => {
        rawKeeperAlive.set(alive);
        keeperEndpoint.set(ep);
        keeperRev.set(rev);
      });
      await readRemindersFile();
      const wanted = account().loggedIn && account().active > 0 && connected();
      const needsUpgrade = alive && rev < KEEPER_REV;
      if ((!needsUpgrade && keeperAlive()) || !wanted || Date.now() - lastKeeperStart < 90_000) return;
      lastKeeperStart = Date.now();
      const r = await host.bridge(needsUpgrade ? "keeper_guard" : "keeper_start", [], 30_000);
      const ok = flag(r, "ok") && str(r, "keeper", str(r, "state")) !== "failed";
      rawKeeperAlive.set(ok);
      if (!ok) log("启动后台保活失败");
      else if (str(r, "state") === "started" || str(r, "keeper") === "started") log("已启动后台保活：关掉窗口也不会中断 GPU");
    });

  // ─── Keep policy setter (serialized, last-wins) ─────────────────────────────
  interface KeepOrder {
    args: string[];
    who: string;
    said: string;
    minutes: number;
    endpoint: string;
  }
  let keepWant: KeepOrder | null = null;
  let keepBusy = false;

  const runKeepQueue = async () => {
    while (keepWant) {
      const order = keepWant;
      keepWant = null;
      const url = serverURL();
      const isConn = connected() && order.endpoint !== "";
      let why = "";
      try {
        const m = await host.bridge("keep", order.args, 60_000);
        if (!flag(m, "ok")) why = str(m, "error", "未知错误");
      } catch (e) {
        why = shortError(e);
      }
      if (!why && isConn && url) {
        try {
          applyStatus(await call(url, "/api/config_idle", { idle_timeout_minutes: order.minutes }));
        } catch {
          // Keeper will also reconcile VM idle timeout on its next beat.
        }
      }
      if (!keepWant) {
        await readKeepFile(true);
        if (why) notify("没设成留多久", why);
        else flash(`${order.who}：${order.said}`);
      }
    }
    keepBusy = false;
  };

  const setKeep = (next: KeepChoice) => {
    const ep = machine();
    if (!ep && (account().active > 0 || connected())) {
      flash("还没读到这台机器的编号，稍等几秒再试");
      return;
    }
    const args = [next.mode || "idle", `--endpoint=${ep}`];
    let minutes = 0;
    let said = "";
    const curNow = Date.now();
    const copy: KeepChoice = { ...next, setAtMs: curNow };
    if (copy.mode === "idle") {
      minutes = copy.minutes;
      idleMinutes.set(copy.minutes);
      save({ idleTimeoutMinutes: copy.minutes });
      args.push(`--minutes=${copy.minutes}`);
      said = `闲置 ${copy.minutes} 分钟后释放`;
    } else if (copy.mode === "until") {
      args.push(`--until=${Math.floor(copy.untilMs / 1000)}`);
      said = `留到${dayTime(copy.untilMs, curNow)}`;
    } else {
      if (copy.cap > 0) args.push(`--cap=${copy.cap}`);
      copy.before = spent(ledger());
      said = "一直留着，直到你释放";
    }
    const who = ep ? "这台机器" : "下一台机器";
    keepBook.update((book) =>
      ep ? { ...book, machines: { ...book.machines, [ep]: copy } } : { ...book, next: copy });
    reminder.set(null);
    keepWant = { args, who, said, minutes, endpoint: ep };
    if (!keepBusy) {
      keepBusy = true;
      void runKeepQueue();
    }
  };

  // ─── Model management (HF inspect / add / remove / restore) ─────────────────
  const clearInspect = () => {
    batch(() => {
      modelError.set("");
      modelNoHelper.set(false);
      modelOffers.set([]);
      modelChecked.set("");
      modelRepo.set("");
      modelVariants.set([]);
      modelBest.set("");
      modelPick.set("");
    });
  };

  const applyModelFailure = (m: Json | null, err: unknown): boolean => {
    modelNoHelper.set(!err && !!m && str(m, "state") !== "");
    if (err) {
      modelError.set(`没有完成：${shortError(err)}`);
      return true;
    }
    if (m && flag(m, "ok")) return false;
    modelError.set(m ? str(m, "error", "没有完成，再试一次。") : "没有完成，再试一次。");
    return true;
  };

  const openManage = () => {
    manageOpen.set(true);
    if (!modelManages()) modelRefuses.set("稍等，正在读取清单");
    void once("model_list", async () => {
      let m: Json | null = null;
      let err: unknown = null;
      try {
        m = await host.bridge("model_list", [], PUSH_TIMEOUT);
      } catch (e) {
        err = e;
      }
      const ok = !err && !!m && flag(m, "ok");
      let refuses = "";
      if (err) refuses = `读不到清单：${shortError(err)}`;
      else if (m && str(m, "state") === "outdated") refuses = "本机的 colab-gpu-llm-service 还不能移除它自带的模型，更新后再试";
      else if (!ok) refuses = m ? str(m, "error", "读不到清单，关掉窗口再打开试试") : "读不到清单，关掉窗口再打开试试";
      batch(() => {
        modelManages.set(ok);
        modelRefuses.set(refuses);
        if (ok && m && Array.isArray(m.removed)) {
          removedModels.set(
            m.removed
              .filter(isRecord)
              .map((o) => ({ slug: str(o, "slug"), name: str(o, "name") || str(o, "slug") }))
              .filter((r) => !!r.slug),
          );
        }
      });
    });
  };

  const dropHfLink = (raw: string) => {
    const link = cleanHfLink(raw);
    if (!link) return;
    modelLink.set(link);
    openManage();
    if (modelBusy() === "inspect") {
      inspectGen++;
      clearInspect();
      queuedInspect = link;
      return;
    }
    void inspectLink();
  };

  const inspectLink = () => {
    const first = cleanHfLink(modelLink());
    if (!first || modelBusy()) return Promise.resolve();
    return once("model", async () => {
      let link = first;
      for (;;) {
        const gen = ++inspectGen;
        queuedInspect = "";
        clearInspect();
        modelBusy.set("inspect");
        let m: Json | null = null;
        let err: unknown = null;
        try {
          m = await host.bridge("model_inspect", ["--", link], MODEL_TIMEOUT);
        } catch (e) {
          err = e;
        } finally {
          modelBusy.set("");
        }
        if (gen !== inspectGen) {
          if (!queuedInspect) return;
          link = queuedInspect;
          queuedInspect = "";
          modelLink.set(link);
          continue;
        }
        if (applyModelFailure(m, err)) {
          if (m && Array.isArray(m.suggestions)) {
            modelOffers.set(
              m.suggestions
                .filter(isRecord)
                .map((o) => ({ repo: str(o, "repo"), downloads: num(o, "downloads") }))
                .filter((o) => !!o.repo),
            );
          }
          if (!queuedInspect) return;
          link = queuedInspect;
          queuedInspect = "";
          modelLink.set(link);
          continue;
        }
        const best = str(m!, "recommended");
        const rawChoices = Array.isArray(m!.choices) ? m!.choices.filter(isRecord) : [];
        const variants: ModelVariant[] = rawChoices.map((o) => ({
          id: str(o, "id"),
          quant: str(o, "quant"),
          why: str(o, "why"),
          sizeGB: num(o, "size_gb"),
          needGB: num(o, "need_gb"),
          fits: flag(o, "fits"),
          context: Math.trunc(num(o, "context")),
        }));
        const rank = (v: ModelVariant) => (v.id === best ? 0 : v.fits ? 1 : 2);
        variants.sort((a, b) => rank(a) - rank(b) || b.sizeGB - a.sizeGB);
        batch(() => {
          modelChecked.set(link);
          modelRepo.set(str(m!, "repo"));
          modelBest.set(best);
          modelVariants.set(variants);
          modelPick.set(best);
          if (!best) modelError.set("这个仓库里没有一个版本放得进 G4 的 96 GB 显存。");
        });
        if (!queuedInspect) return;
        link = queuedInspect;
        queuedInspect = "";
        modelLink.set(link);
      }
    });
  };

  const addPicked = () => {
    const pick = modelPick();
    const link = modelChecked();
    if (!pick || !link || modelBusy() || cleanHfLink(modelLink()) !== link) return Promise.resolve();
    return once("model", async () => {
      modelBusy.set("add");
      modelError.set("");
      try {
        let m: Json | null = null;
        let err: unknown = null;
        try {
          m = await host.bridge("model_add", [`--choice=${pick}`, "--", link], MODEL_TIMEOUT);
        } catch (e) {
          err = e;
        }
        if (applyModelFailure(m, err)) return;
        const slug = str(m!, "slug");
        const name = str(m!, "name", "新模型");
        batch(() => {
          modelLink.set("");
          clearInspect();
          manageOpen.set(false);
          if (slug) removedModels.update((list) => list.filter((r) => r.slug !== slug));
        });
        runnersStamp = null;
        await reloadCatalog();
        flash(`已加入 ${name}，在左栏加载`);
        if (str(m!, "magpie") === "failed") log(`它没能写进 Magpie 的模型列表，在 Magpie 里手动加上 ${str(m!, "alias")}`);
        syncList();
      } finally {
        modelBusy.set("");
      }
    });
  };

  const cannotRemove = (m: Model): string => {
    if (served()?.model?.id === m.id || switching()?.id === m.id) return "它正在 G4 上，先卸载或切换到别的模型";
    if (!switching() && loadingModel()) return "G4 正在装载模型，装好再移除";
    if (!m.added && modelRefuses()) return modelRefuses();
    if (modelBusy()) return "稍等，正在处理";
    return "";
  };

  const removeModel = (m: Model) => {
    if (cannotRemove(m)) return Promise.resolve();
    return once("model", async () => {
      modelBusy.set("remove");
      modelError.set("");
      try {
        let out: Json | null = null;
        let err: unknown = null;
        try {
          out = await host.bridge("model_remove", ["--", m.id], MODEL_TIMEOUT);
        } catch (e) {
          err = e;
        }
        if (applyModelFailure(out, err)) {
          if (!manageOpen()) {
            flash(modelError());
            modelError.set("");
            modelNoHelper.set(false);
          }
          return;
        }
        if (!m.added) {
          removedModels.update((list) => (list.some((r) => r.slug === m.id) ? list : [...list, { slug: m.id, name: m.name }]));
        }
        runnersStamp = null;
        await reloadCatalog();
        flash(`已移除 ${m.name}`);
        if (out && str(out, "magpie") === "failed") log(`它没能从 Magpie 的模型列表里去掉，在 Magpie 里手动删掉 ${m.alias}`);
        syncList();
      } finally {
        modelBusy.set("");
      }
    });
  };

  const askRemove = (m: Model) => {
    const why = cannotRemove(m);
    if (why) return flash(why);
    ask.set({
      title: `移除 ${m.name}？`,
      body: `只从清单里去掉，${m.added ? "以后贴同一个链接可以再加回来。" : "随时可以在「管理」里放回来。"}`,
      yes: "移除",
      danger: true,
      run: () => void removeModel(m),
    });
  };

  const restoreModel = (slug: string) => {
    if (modelBusy()) return Promise.resolve();
    return once("model", async () => {
      modelBusy.set("restore");
      modelError.set("");
      try {
        let m: Json | null = null;
        let err: unknown = null;
        try {
          m = await host.bridge("model_restore", ["--", slug], MODEL_TIMEOUT);
        } catch (e) {
          err = e;
        }
        if (applyModelFailure(m, err)) return;
        const name = str(m!, "name", slug);
        removedModels.update((list) => list.filter((r) => r.slug !== slug));
        runnersStamp = null;
        await reloadCatalog();
        flash(`已放回 ${name}`);
        if (str(m!, "magpie") === "failed") log(`它没能写进 Magpie 的模型列表，在 Magpie 里手动加上 ${str(m!, "alias")}`);
        syncList();
      } finally {
        modelBusy.set("");
      }
    });
  };

  // ─── Ways in ────────────────────────────────────────────────────────────────
  const probeAccess = async (ts: string, mcp: string): Promise<Access> => {
    const llama = async () => {
      if (!ts) return llamaDown("未配置");
      const [health] = await host.getDirect([`${ts}/health`]);
      const up = llamaHealthUp(health!);
      const [models, slots] = up ? await host.getDirect([`${ts}/v1/models`, `${ts}/slots`]) : [health!, health!];
      return readLlama(health!, models!, slots!);
    };
    const root = /^\s*(https?:\/\/[^/\s]+)/.exec(mcp)?.[1] ?? "http://127.0.0.1:3426";
    const local = async () => readMcp((await host.getDirect([`${root}/health`]))[0]!);
    const [l, m, magpie] = await Promise.all([llama(), local(), host.magpie(ts)]);
    return { at: Date.now(), llama: l, mcp: m, magpie };
  };
  const refreshAccess = () =>
    once("检测接入", async () => {
      const epoch = accessEpoch;
      const found = await probeAccess(tsURL(), mcpURL());
      if (epoch === accessEpoch) access.set(found);
      await reloadCatalog();
      syncList();
    });

  const startMcp = () =>
    once("启动本机 MCP", async () => {
      batch(() => {
        mcpStarting.set(true);
        mcpError.set("");
      });
      let failed = "";
      try {
        const m = await host.bridge("mcp_start", [], 45_000);
        if (!flag(m, "ok")) failed = str(m, "error", "未说明原因");
      } catch (e) {
        failed = `启动命令没有返回结果：${shortError(e)}`;
      }
      await refreshAccess();
      batch(() => {
        mcpStarting.set(false);
        mcpError.set(failed);
      });
      if (failed) log(`本机 MCP 桥没能启动：${failed}`);
      else flash("本机 MCP 桥已启动");
    });

  // ─── Wake, discover, load, release ──────────────────────────────────────────
  const discover = (manual: boolean) =>
    once("找回地址", async () => {
      lastDiscover = Date.now();
      if (manual) {
        userClearedURL = false;
        log("正在从云端实例找回服务地址…");
      }
      discovering.set(true);
      try {
        const m = await host.bridge("discover_url", [], 90_000);
        if (!flag(m, "ok")) return log(`找回地址失败：${str(m, "error", "未知错误")}`);
        account.update((a) => ({ ...a, active: num(m, "active_assignments", a.active) }));
        if (flag(m, "token_saved") && tokenStale) {
          tokenStale = false;
          return flash("已从云端重新取得控制令牌");
        }
        const url = str(m, "url");
        if (url && flag(m, "app_alive") && (url !== serverURL() || !connected())) {
          setServerURL(url, false);
          log("已从云端实例找回服务地址");
        } else if (manual) {
          flash(account().active === 0 ? "账号下没有运行中的实例，点顶栏的「唤醒」申请一台"
            : "实例在运行，但 Colab-yoga 服务端没在跑：点顶栏的「重新部署」会复用这台机器");
        }
      } catch (e) {
        log(`找回地址失败：${shortError(e)}`);
      } finally {
        discovering.set(false);
      }
    });

  let stopWake = () => {};
  let leftSomething = false;
  const settled = async (isBusy: () => boolean) => {
    while (isBusy()) await new Promise((r) => setTimeout(r, 100));
  };
  const endGrab = async () => {
    if (!wake()?.grab) return;
    stopWake();
    await settled(() => !!wake()?.grab);
  };
  const startWake = (grab = false) =>
    once("唤醒", async () => {
      if (releasing()) return;
      // Redeploying a live runtime preserves its existing GPU type instead of replacing it.
      const redeploying = account().active > 0 || connected();
      const curAccel = account().accel as Gpu;
      const wanted: Gpu = !grab && redeploying && GPUS.includes(curAccel) ? curAccel : gpu();
      // F6: only fresh machines auto-load the last model; redeploying an existing runtime never passes --load.
      const loadSlug = !redeploying && wakeLoadLast() ? (wakeLoadTarget()?.id ?? "") : "";
      const t0 = Date.now();
      batch(() => {
        now.set(t0);
        grabWon.set(false);
        wake.set({
          gpu: wanted,
          startedAt: t0,
          stage: 0,
          line: "",
          redeploying,
          grab: grab ? { tries: 0, attempt: 1, askedAt: t0, reason: "", nextAt: 0, stopping: false } : null,
        });
        wakeFailure.set(null);
      });
      log(grab ? `开始抢 Colab ${wanted}：分到为止` : `开始唤醒 Colab ${wanted} 实例并部署服务端…`);
      let reason = "";
      let tries = 0;
      let stopped = false;
      let gotUrl = false;
      const run = host.wake(wanted, grab, (line) => {
        const e = readWakeLine(line);
        if (e.kind === "url") {
          gotUrl = true;
          setServerURL(e.url, false);
          wake.update((w) => w && { ...w, grab: null, stage: WAKE_STAGES.length - 1, line: "云端服务已就绪" });
          log("云端服务已就绪");
          // Connect immediately instead of waiting for post-URL local MCP startup (up to 15 s).
          void pollStatus(e.url);
        } else if (e.kind === "error") {
          reason = e.reason;
        } else if (e.kind === "machine") {
          if (e.endpoint) {
            account.update((a) => ({
              ...a,
              active: Math.max(1, a.active),
              endpoint: e.endpoint,
              endpoints: a.endpoints.includes(e.endpoint) ? a.endpoints : [...a.endpoints, e.endpoint],
              accel: e.accel || a.accel,
            }));
            void readKeepFile(true);
          }
        } else if (e.kind === "grab") {
          tries = e.at.attempt;
          const nextAt = Date.now() + e.at.next * 1000;
          if (e.at.attempt % 20 === 1) log(`第 ${e.at.attempt} 次没分到：${e.at.reason}`);
          wake.update((w) =>
            w && (w.grab ? { ...w, grab: { ...w.grab, tries, attempt: tries + 1, askedAt: nextAt, reason: e.at.reason, nextAt } } : w));
        } else {
          log(e.line);
          const shownLine = e.shown;
          if (!shownLine || gotUrl) return;
          const stage = Math.max(wake()?.stage ?? 0, wakeStageOf(shownLine));
          const got = wake()?.grab;
          if (got && stage > 0) {
            run.landed();
            if (!got.stopping) {
              notify(`抢到 ${wanted} 了`, `第 ${tries + 1} 次分到，已开始计费，正在部署服务端。`);
              grabWon.set(true);
              setTimeout(() => grabWon.set(false), GRAB_WON_MS);
            }
          }
          wake.update((w) => w && { ...w, line: shownLine, stage, grab: stage > 0 ? null : w.grab });
        }
      }, loadSlug || undefined);
      stopWake = () => {
        stopped = true;
        wake.update((w) => w && w.grab && { ...w, grab: { ...w.grab, stopping: true } });
        run.cancel();
      };
      try {
        await run.done;
        if (serverURL()) await pollStatus(serverURL());
      } catch (e) {
        reason ||= shortError(e);
      }
      stopWake = () => {};
      const ended = stopped && !connected();
      batch(() => {
        if (reason && !ended) wakeFailure.set({ stage: wake()?.stage ?? 0, reason });
        wake.set(null);
        grabWon.set(false);
      });
      if (ended) {
        leftSomething = reason !== "已停止抢机器";
        if (leftSomething) notify("抢机器停了，但请看一眼账单", reason);
        else flash(`已停止抢 ${wanted}，共试了 ${tries || 1} 次`);
      } else if (reason) {
        notify("唤醒失败", reason);
      }
      void refreshAccount();
      void ensureKeeper();
    });

  /** Loads `id` on :8081, pushing an updated runners list first if the VM's copy differs. */
  const loadModel = (id: string) => {
    const url = serverURL();
    if (!url || !connected() || switching()) return;
    flash(`${served() ? "正在切换到" : "正在加载"} ${modelName(id)}，下载并装载要几分钟`);
    switching.set({ id, at: Date.now(), asking: true });
    statusEpoch++;
    now.set(Date.now());
    void once("装载模型", async () => {
      try {
        if (listDiffers()) await pushList();
        statusEpoch++;
        const st = await call(url, "/api/load_model", { model_id: id, context_length: ctxK * 1024, hf_token: hfToken });
        // Discard any status GET that was issued before /api/load_model returned.
        statusEpoch++;
        lastModel.set(id);
        save({ selectedModelID: id });
        switching.update((j) => (j && j.id === id ? { ...j, asking: false } : j));
        applyStatus(st);
      } catch (e) {
        switching.set(null);
        notify(`${modelName(id)} 加载失败`, shortError(e));
        noteAuth(e);
      }
    });
  };

  const release = () =>
    once("释放", async () => {
      releasing.set(true);
      log("正在释放全部云端实例…");
      try {
        await endGrab();
        const url = serverURL();
        if (url) await call(url, "/api/disconnect", {}).catch(() => {});
        finishRelease(await host.bridge("stop_all", [], 90_000));
      } catch (e) {
        notify("释放失败", shortError(e));
      } finally {
        releasing.set(false);
      }
      await refreshAccess();
    });

  const finishRelease = (m: Json) => {
    if (str(m, "error")) return notify("释放失败", str(m, "error"));
    const active = num(m, "active_assignments", -1);
    if (active < 0) return notify("释放未确认", "未收到剩余实例数，保留当前状态。");
    account.update((a) => ({ ...a, active, burn: num(m, "burn_rate_hourly", a.burn), balance: num(m, "paid_balance", a.balance) }));
    accountAt.set(Date.now());
    if (active > 0) return notify("释放未完成", `仍有 ${active} 台实例，当前扣费 ${account().burn.toFixed(2)} CU/h。`);
    accessEpoch++;
    statusEpoch++;
    batch(() => {
      setServerURL("", false);
      status.set(null);
      connected.set(false);
      reminder.set(null);
      history.set({ at: 0, vram: [], ram: [], disk: [] });
      account.update((a) => ({ ...a, burn: 0 }));
      access.set(noAccess);
    });
    flash("已释放全部实例，当前扣费 0.00 CU/h");
  };

  // ─── Update notice ──────────────────────────────────────────────────────────
  const checkUpdate = () =>
    once("检查更新", async () => {
      if (updateOff || !versionNumbers(host.version) || Date.now() - updateAt < UPDATE_EVERY) return;
      updateAt = Date.now();
      const tag = await host.latestTag();
      updateTag.set(newerThan(tag, host.version) ? tag : "");
      save({ updateCheckedAt: Math.floor(updateAt / 1000), updateLatest: tag });
    });

  // ─── The loop ───────────────────────────────────────────────────────────────
  let tick = 0;
  const step = () => {
    tick++;
    void once("读取账本", readLedger);
    void once("读取往次", readHistoryFile);
    const keeperFresh = keeperAlive() && billingLive() && account().known && account().loggedIn && account().active > 0;
    const due = schedule(tick, !shown(), connected(), account().active, keeperFresh);
    if (due.status && serverURL()) void pollStatus(serverURL());
    if (due.account) void refreshAccount();
    if (due.access) void refreshAccess();
    if (tick % 12 === 0) void ensureKeeper();
    const lost = !serverURL() || (!connected() && failures() >= 4);
    if (account().loggedIn && account().active > 0 && lost && !userClearedURL && !wake() && Date.now() - lastDiscover > 120_000) {
      void discover(false);
    }
    void checkUpdate();
  };

  const start = async () => {
    await reloadCatalog().catch((e: unknown) => log(`模型清单读不出来：${shortError(e)}`));
    void once("读取账本", readLedger);
    void once("读取往次", readHistoryFile);
    void readKeepFile();
    void ensureKeeper();
    void refreshAccount();
    void refreshAccess();
    if (serverURL()) void pollStatus(serverURL());
    setInterval(step, TICK);
    setInterval(() => {
      if (shown() && (connected() || wake() || switching() || grabWon())) now.set(Date.now());
    }, 1000);
  };

  return {
    host,
    // settings
    serverURL, tsURL, mcpURL, mcpRoot, gpu, wakeLoadLast, wakeLoadTarget, idleMinutes, theme, lastModel,
    // live state
    shown, minimized, now, page, catalog, connected, failures, status, live, account, accountAt, accountFailures, ledger, historyBook, keepBook, reminder,
    access, keeperAlive, history, logs, serverLog, logsOpen, logsAlert, toasts, wake, grabWon, wakeFailure,
    switching, releasing, discovering, mcpStarting, mcpError, ask, quitAsk, binding, skipSignIn, authBusy, updateTag,
    // rail state & derived
    railPrefs, hiddenOpen, flyingGroup, flyingModel, flyPhase,
    orderedGroups, visibleGroups, visibleGroupSlots, hiddenGroups, hiddenModels, hiddenSummaryText, hasHiddenInRail,
    groupFolded, groupHidden, modelHidden, groupPinned, modelPinned,
    toggleGroup, setGroupHidden, hideGroup, setModelHidden, hideModel, cannotHideModel, cannotHideGroup,
    toggleGroupPin, toggleModelPin, reorderGroup, canMoveGroup, moveGroup, reorderModel, canMoveModel, moveModel, settleFlight,
    // model manager state & actions
    manageOpen, modelLink, modelBusy, modelError, modelNoHelper, modelOffers, modelChecked, modelRepo,
    modelVariants, modelBest, modelPick, modelManages, modelRefuses, removedModels,
    openManage, clearInspect, dropHfLink, inspectLink, addPicked, cannotRemove, removeModel, askRemove, restoreModel, recheckModels,
    // derived
    served, loadingModel, modelStuck, inferring, busy, idleRemaining, uptime, billingLive, officialRate, rate, balance, balanceReadAt, pending, signingIn,
    historySummary, machine, kept, keepText, serverUpdateNeeded,
    modelById, modelName,
    // actions
    start, dropToast, startBinding, submitAuthCode, logout, refreshAccount, saveCreditArrivals,
    discover, startWake: () => startWake(), loadModel, release, startMcp, setKeep,
    checkReminders: () => ensureKeeper(),
    touchClock: () => now.set(Date.now()),
    dismissReminder: () => reminder.set(null),
    setServerURL: (url: string) => setServerURL(url, true),
    switchCost,
    askSwitch: (id: string) =>
      ask.set({ title: `${served() ? "切换到" : "加载"} ${modelName(id)}？`, body: switchCost(), yes: served() ? "切换" : "加载", run: () => loadModel(id) }),
    askRelease: () =>
      ask.set({ title: "释放全部 Colab 实例？", body: "会立即停止扣费；云端的模型、网页对话、Magpie 和 MCP 都会断开。", yes: "释放", danger: true, run: () => void release() }),
    askLogout: () =>
      ask.set({ title: "退出 Google 账号？", body: "退出后查不到账本、也不能唤醒或释放实例；已在运行的实例会继续计费。", yes: "确认退出", danger: true, run: () => void logout() }),
    startGrab: () => startWake(true),
    stopGrab: () => stopWake(),
    async quit(done: () => void) {
      if (releasing()) {
        shown.set(true);
        toast("正在释放，完成就退出");
        await settled(releasing);
        if (account().active > 0) return;
      }
      if (wake()?.grab) {
        shown.set(true);
        toast("正在停止抢机器，停好就退出（最多 45 秒）");
        await endGrab();
        if (!wake() && leftSomething) return;
      }
      if (wake()) {
        shown.set(true);
        ask.set({ title: "唤醒还没完成，仍要退出？", body: "退出会中断唤醒。已经申请到的 GPU 可能留在账号下继续计费，要重新打开 Colab-yoga 才能释放。", yes: "仍要退出", danger: true, run: done });
        return;
      }
      if (account().active > 0) {
        shown.set(true);
        quitAsk.set({
          onReleaseAndQuit: () => {
            quitAsk.set(null);
            void release().then(() => {
              if (account().active === 0) done();
            });
          },
          onKeepAndQuit: () => {
            quitAsk.set(null);
            done();
          },
        });
        return;
      }
      done();
    },
    touch: () => control("续时", "/api/touch", {}, "续时失败", () => flash("已续时：闲置倒计时重新开始")),
    extendUntilHour() {
      const cur = kept();
      if (cur.mode !== "until") return;
      const baseMs = Math.max(cur.untilMs, Date.now());
      setKeep({ ...cur, untilMs: baseMs + 3600_000 });
    },
    unload: (id: string) => {
      const cancelling = loadingModel();
      return control("卸载", "/api/unload_model", { model_id: id }, cancelling ? "取消加载失败" : "卸载失败", () => {
        switching.set(null);
        flash(cancelling ? "已取消加载" : id ? `已卸载 ${modelName(id)}` : "已卸载模型");
      });
    },
    setIdle(minutes: number) {
      setKeep({ mode: "idle", minutes, untilMs: 0, cap: 0, before: 0, setAtMs: 0 });
    },
    setGpu(g: Gpu) {
      gpu.set(g);
      save({ wakeGPUChoiceV2: g });
    },
    setWakeLoadLast(v: boolean) {
      if (wakeLoadLast() === v) return;
      wakeLoadLast.set(v);
      save({ wakeLoadLast: v });
    },
    setTheme(t: Theme) {
      theme.set(t);
      save({ consoleTheme: t });
    },
    saveAccess(next: { ts: string; mcp: string; root: string }) {
      const ts = next.ts.trim().replace(/\/+$/, "").replace(/\/v1$/, "");
      batch(() => {
        tsURL.set(ts);
        mcpURL.set(next.mcp.trim());
        mcpRoot.set(next.root.trim());
      });
      save({ accessTailscaleURL: ts, accessMcpURL: mcpURL(), accessMcpRoot: mcpRoot() });
      flash("已保存接入地址");
      void refreshAccess();
    },
    openWeb: () => tsURL() && host.openUrl(tsURL()),
    openUpdate: () => host.openUrl(`${RELEASES}/tag/${updateTag()}`),
    copy(text: string, said: string) {
      if (!text.trim()) return;
      host.copy(text);
      flash(said);
    },
    clearLogs() {
      const [local, server] = [logs(), serverLog()];
      batch(() => {
        logs.set([]);
        serverLog.set([]);
      });
      toast("已清空日志", () => batch(() => {
        logs.update((l) => [...local, ...l]);
        if (!serverLog().length) serverLog.set(server);
      }));
    },
    async trayHint() {
      if (num(await loadSettings(), "consoleTrayHintShown") > 0) return;
      save({ consoleTrayHintShown: 1 });
      host.notify("Colab-yoga 还在托盘里", "关窗口不影响 GPU：后台保活照常运行，快自动释放时会提醒你。点托盘图标重新打开，右键可退出。");
    },
  };
}
