// The console's state and what it does. The console is a view over the other layers
// (docs/architecture.md) and reimplements none of them: the server on the Colab VM, the bridge
// run by the bundled Python, and settings.json. One store outlives the window, which comes and
// goes with the tray.

import { batch, computed, signal } from "nsh";
import { type Access, isRuntime, llamaDown, llamaHealthUp, LOCAL_SINCE, LOCAL_URL, magpieLists, noAccess, noLlama, noMagpie, readLlama, readMcp } from "./core/access";
import { type CreditLot, parseCredits } from "./core/credits";
import { clockSeconds, clamp01 } from "./core/format";
import { type Door, type Host, shortError } from "./core/host";
import { flag, isRecord, type Json, num, parseObject, str } from "./core/json";
import {
  dayTime,
  emptyKeepBook,
  grabLine,
  GRAB_WON_MS,
  IDLE_KEEP_CHOICES,
  isChoiceKnown,
  type KeepBook,
  type KeepChoice,
  KEEPER_REV,
  KEEP_PENDING,
  keepText as formatKeepText,
  parseKeepBook,
  parseReminders,
  type Reminder,
  vmMinutes,
} from "./core/keep";
import { emptyLedger, type Ledger, ledgerLive, measuredRate, parseLedger, pendingCU, spent } from "./core/ledger";
import { type Appearance, isDefault, type Mode, readLook } from "./core/look";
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
import { isLoading, parseStatus, type Status } from "./core/status";
import { type LoadTimes, loadTime, loadWait, noteLoadTime, readLoadTimes } from "./core/loads";
import { emptyHistoryBook, type HistoryBook, historyWindowSummary, parseHistoryBook } from "./core/usage";
import { newerThan, RELEASES, UPDATE_EVERY, versionNumbers } from "./core/update";
import { readWakeLine, WAKE_STAGES, wakeStageOf } from "./core/wake";
import { GRAB_STOPPED, LINE_NEWS, parseWorker, WORKER_NEWS, type WorkerFile, workerLines } from "./core/worker";

export const GPUS = ["G4", "H100", "A100", "L4", "T4"] as const;
export type Gpu = (typeof GPUS)[number];
/** Minutes without use before the runtime is released (idle mode). */
export const IDLE_CHOICES = IDLE_KEEP_CHOICES;
export type Page = "dashboard" | "connection" | "look";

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
  /** Timestamp when the current (or scheduled next) attempt began/begins. */
  askedAt: number;
  reason: string;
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

/** What leaving would leave behind, and the ways to go; the last of them is the one Enter takes. */
export interface QuitAsk {
  title: string;
  body: string;
  ways: { label: string; danger?: boolean; run: () => void }[];
}

/** Why the last load asked for here came to nothing. It stays on the model card until something
 * loads, or it is dismissed: a notification is gone before someone looks back. */
export interface LoadFault {
  id: string;
  why: string;
  /** The model that served when it was asked for. */
  fromId: string;
  before: string;
}

/** One agent on this PC and what it has of Colab-yoga (bridge/agent_links.py). */
export interface AgentLink {
  id: string;
  agent: string;
  state: "added" | "not_added" | "name_taken" | "unreadable" | "disabled";
  problem: string;
  /** The commands a click runs. */
  runs: string;
}

export interface Agents {
  open: boolean;
  looking: boolean;
  /** Looked at least once: a new look keeps the last result meanwhile. */
  seen: boolean;
  links: AgentLink[];
  /** The one being added or removed. */
  busy: string;
  error: string;
}

/** A control call the server refused: the token here is missing or of an earlier deployment. */
class Unauthorized extends Error {}

const TICK = 2500;
const LOG_LINES = 300;
const PUSH_TIMEOUT = 90_000;
const PUSH_RETRY = 60_000;
const MODEL_TIMEOUT = 190_000;
const FLY_TOUCHDOWN_MS = 340;
const FLY_FINISH_MS = 580;
/** How often the process behind the local address is looked at, in ticks. */
const LOCAL_EVERY = 8;
/** Without a word for this long, a worker is asked after. */
const WORKER_QUIET = 60_000;
/** The keeper writes its file every 30 s; past this it is not taken for alive without asking. */
const KEEPER_STALE = 90_000;
const WORKER_POLL = 400;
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
  /** Why the last write came to nothing, "" when it did not. */
  let saveFailed = "";
  const save = (changes: Json): void => {
    writing = writing
      .then(async () => {
        await host.writeFile(paths.settings, JSON.stringify({ ...(await loadSettings()), ...changes }, null, 2));
        saveFailed = "";
      })
      .catch((e: unknown) => {
        saveFailed = shortError(e);
        log(`设置没能保存：${saveFailed}`);
      });
  };
  /** Only the write waits for a pause between clicks. */
  let lookLater: ReturnType<typeof setTimeout> | undefined;
  const saveLook = () => {
    clearTimeout(lookLater);
    lookLater = setTimeout(() => save({ consoleTheme: theme(), appearance: { ...look() } }), 500);
  };

  const settings = await loadSettings().catch((): Json => ({}));

  // ─── State ──────────────────────────────────────────────────────────────────
  const serverURL = signal(str(settings, "colabServerURL"));
  const tsURL = signal(str(settings, "accessTailscaleURL"));
  const mcpURL = str(settings, "accessMcpURL", "http://127.0.0.1:3426");
  const mcpRoot = signal(host.defaultMcpRoot);
  const gpu = signal<Gpu>(choice(GPUS, settings.wakeGPUChoiceV2, "G4"));
  const wakeLoadLast = signal<boolean>(flag(settings, "wakeLoadLast"));
  // Any non-standard idleMinutes (including legacy 0) normalizes to 30 for new machines.
  const idleMinutes = signal<number>(choice(IDLE_KEEP_CHOICES, settings.idleTimeoutMinutes, 30));
  const theme = signal<Mode>(choice(["dark", "light"], settings.consoleTheme, "dark"));
  const look = signal<Appearance>(readLook(settings));
  const lastModel = signal(str(settings, "selectedModelID"));
  const ctxK = num(settings, "contextLengthK", 256);
  const hfToken = str(settings, "hfToken");

  const agentsMay = signal(flag(settings, "agentsMayWakeAndRelease"));
  const loadTimes = signal<LoadTimes>(readLoadTimes(settings.loadTimes));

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

  const logs = signal<string[]>([]);
  const serverLog = signal<string[]>([]);
  const logsOpen = signal(false);
  const logsAlert = signal(false);
  const toasts = signal<Toast[]>([]);

  const wake = signal<Wake | null>(null);
  const grabWon = signal(false);
  /** Why the last wake failed, and where: shown until the next wake, a connection, or dismissed. */
  const wakeFailure = signal<{ stage: number; reason: string } | null>(null);
  const switching = signal<{ id: string; at: number; asking: boolean; from?: { id: string; name: string } } | null>(null);
  const releasing = signal(false);
  /** Failures that stay in sight where they happened until they are over or dismissed. */
  const loadFault = signal<LoadFault | null>(null);
  const releaseError = signal("");
  const touchError = signal("");
  const unloadError = signal("");
  const tsError = signal("");
  const catalogError = signal("");
  /** The model list: being made on a first start, and why that failed. */
  const listMaking = signal(false);
  const listError = signal("");
  /** When a wake last said that a machine is assigned: Colab says the rate a little later. */
  const gotAt = signal(0);
  const keepBusy = signal(false);
  /** The way in to the process behind the local address, and why that address does not answer. */
  const door = signal<Door | null>(null);
  const localError = signal("");
  const agents = signal<Agents>({ open: false, looking: false, seen: false, links: [], busy: "", error: "" });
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
  let workerSeen = str(settings, "grabSeen");
  let touchLeft = 0;
  let unloadId = "";
  let magpieKnows: string | null = null;
  /** What the user was last notified of, for an agent that asks. */
  let notice = "";
  /** What is told now is from a while ago: read again by a window opened since. */
  let past = false;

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
    if (past) return;
    notice = `${title}：${body}`;
    logsAlert.set(!logsOpen());
    host.notify(title, body);
  };
  const focused = signal(true);
  /** Something that took minutes is done. In front of the window a toast is enough; whoever went on
   * to something else hears it from the system. */
  const finished = (title: string, body: string) => {
    flash(title);
    if (past || (shown() && focused())) return;
    notice = `${title}：${body}`;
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

  const settled = async (isBusy: () => boolean) => {
    while (isBusy()) await new Promise((r) => setTimeout(r, 100));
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

  const loadingModel = computed(() => switching() !== null || (!!live() && isLoading(live()!)));
  /** The model on its way. A load that started before this console did, or elsewhere, is named by the
   * server; until a new request is accepted, a poll may still describe the last one. */
  const loadingId = computed(() => (!switching()?.asking && loadingModel() && live()?.loading_model_id) || switching()?.id || "");
  const served = computed<{ alias: string; model: Model | undefined } | null>(() => {
    const llm = live()?.llm_server;
    if (loadingModel() || (llm && !llm.online)) return null;
    const probe = access().llama;
    const alias = llm ? llm.alias : probe.ok && (connected() || probe.base === tsURL()) ? probe.alias : null;
    if (alias === null) return null;
    const byAlias = alias ? catalog().models.find((m) => m.alias === alias) : undefined;
    const byId = llm && !byAlias ? modelById(llm.modelId) : undefined;
    return { alias, model: byAlias ?? (byId && !(byId.alias && alias) ? byId : undefined) };
  });

  /** Says how long loading `id` is going to take. */
  const timeOf = (id: string) => loadTime(loadTimes()[id], account().endpoint);
  const switchCost = (id: string) => {
    const on = served();
    if (!on) return `${timeOf(id)}。`;
    return `云端正在运行 ${on.model?.name ?? on.alias}，切换会先停掉它，正在进行的对话会中断。新模型${timeOf(id)}。`;
  };

  const modelStuck = computed(() => live()?.llm_server?.state === "stuck");
  const inferring = computed(() => (live() ? (live()!.llm_server?.slotsBusy ?? 0) : access().llama.slotsBusy) > 0);
  const recovering = computed(() => !connected() && account().active > 0);
  /** The server is new enough to serve the local address, and that is open. */
  const localWorks = computed(() => !localError() && !(live() && newerThan(LOCAL_SINCE, live()!.server_version)));
  /** Where the chat page is: on this PC, or over Tailscale while only that reaches the model. */
  const webURL = computed(() => {
    const ts = tsURL();
    if (ts && (!localWorks() || (!connected() && access().llama.ok && access().llama.base === ts))) return ts;
    return localWorks() ? LOCAL_URL : "";
  });
  /** Nothing runs that a way in could reach: what is down then is only what a wake will bring up. */
  const noRuntime = computed(() => !connected() && !wake() && account().active === 0 && !access().llama.ok);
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

  /** A choice survives a dropped connection. Until the machine agrees, its countdown belongs to the
   * last one; the keeper retries. */
  const keepPending = computed(() => {
    const ep = machine();
    const c = ep ? keepBook().machines[ep] : undefined;
    return !!c && isChoiceKnown(c) && (keepBusy() || !live() || live()!.idle_timeout_minutes !== vmMinutes(c));
  });
  const keepText = computed(() => formatKeepText(kept(), now()) + (keepPending() ? KEEP_PENDING : ""));

  /** The last account reading failed, or nobody is signed in: a cached zero is no news of the bill. */
  const billingUnconfirmed = computed(() =>
    !account().known || !account().loggedIn ||
    (accountFailures() > 0 && !(keeperAlive() && ledger().checkedAt > 0 && now() - ledger().checkedAt < 120_000)));
  /** A machine was just assigned, which bills from then on, and Colab has yet to say how fast. */
  const unpriced = computed(() => account().active > 0 && officialRate() === 0 && gotAt() > 0 && now() - gotAt() < 180_000);

  const serverUpdateNeeded = computed(() => {
    const st = live();
    return !!st && !!st.server_version && !!host.localServerVersion && st.server_version !== host.localServerVersion;
  });

  // ─── Rail derived & actions ─────────────────────────────────────────────────
  const railActivity = computed<RailActivity>(() => ({
    runningId: served()?.model?.id ?? "",
    switchingId: loadingId(),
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
    let r: { status: number; json: Json };
    if (isRuntime(base)) {
      const at = door();
      if (!at) throw new Error(localError() || "本机地址还在启动");
      r = await host.door(at, body ? "POST" : "GET", `/server${path}`, body ?? null, 25_000);
      const said = isRecord(r.json.error) ? str(r.json.error, "message") : "";
      if (said) throw new Error(said);
    } else {
      r = await host.request(base + path, { method: body ? "POST" : "GET", token: await token(), body });
    }
    if (r.status === 401) throw new Unauthorized("控制令牌无效，正在从云端重新取");
    if (r.status !== 200) {
      const msg = str(r.json, "message");
      throw new Error(msg || `HTTP ${r.status}`);
    }
    return parseStatus(r.json);
  };

  /** The machine is another one, for the process behind the local address too. */
  const forgetWay = () => {
    const at = door();
    if (at) void host.door(at, "POST", "/forget", {}, 3000).catch(() => {}); // gone: it knows no way then
  };

  const setServerURL = (url: string) => {
    const u = url.trim().replace(/\/+$/, "");
    if (u === serverURL()) return;
    forgetWay();
    sentSHA = "";
    pushedAt = 0;
    idleWarned = false;
    statusEpoch++;
    accessEpoch++;
    batch(() => {
      serverURL.set(u);
      failures.set(0);
      connected.set(false);
      status.set(null);
      switching.set(null);
      access.set(noAccess);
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
    if (!connected() || !st || wake() || releasing() || !sha || catalogError()) return false;
    if (!st.runners_sha) return listChanged && sentSHA !== sha;
    return st.runners_sha !== sha;
  };
  const listBehind = () => listDiffers() && sentSHA !== catalog().sha && !switching()?.asking;

  // A click during an automatic upload waits for its result: two at once could arrive in reverse
  // order and roll the instance back to the previous list.
  let sending: Promise<string> | null = null;
  /** "" once the instance has this list, else why it has not. */
  const pushList = (): Promise<string> => {
    sending ??= (async () => {
      const [sha, url] = [catalog().sha, serverURL()];
      let why = "";
      try {
        const m = await host.bridge("push_runners", [], PUSH_TIMEOUT);
        if (url !== serverURL() || sha !== catalog().sha || catalogError()) why = "实例或清单已变化，请重试";
        else if (!flag(m, "ok") || str(m, "state") !== "sent") why = str(m, "error", "未找到可同步的实例，请重新连接");
        else if (str(m, "runners_sha", sha) !== sha) why = "上传期间模型清单发生变化，请重试";
      } catch (e) {
        why = shortError(e);
      }
      if (why) log(`模型清单未同步，一分钟后重试：${why}`);
      else {
        sentSHA = sha;
        listChanged = false;
        log("已将模型清单同步到实例");
      }
      return why;
    })().finally(() => (sending = null));
    return sending;
  };

  const syncList = () => {
    if (!listBehind() || Date.now() - pushedAt < PUSH_RETRY) return;
    pushedAt = Date.now();
    void pushList();
  };

  /** Drops a failure that `st` shows to be over: the countdown started over some other way (a chat,
   * another device, a request that arrived after all), or the model is gone. */
  const settleFailures = (st: Status) => {
    const llm = st.llm_server;
    if (st.idle_timeout_minutes <= 0 || st.idle_remaining_seconds > touchLeft + 5) touchError.set("");
    if (!llm?.online || llm.modelId !== unloadId) unloadError.set("");
    const fault = loadFault();
    if (fault && (isLoading(st) || (llm?.online && llm.modelId && llm.modelId !== fault.fromId))) loadFault.set(null);
  };
  const failLoad = (id: string, why: string, from?: { id: string; name: string }) => {
    notify(`${modelName(id)} 加载失败`, why);
    loadFault.set({ id, why: why || "后端没有说明原因", fromId: from?.id ?? "", before: from?.name ?? "" });
  };

  const applyStatus = (st: Status) => {
    tokenStale = false;
    const [was, wasOn, wasLoading] = [connected(), served()?.alias, loadingModel()];
    batch(() => {
      status.set(st);
      statusAt.set(Date.now());
      now.set(Date.now());
      connected.set(true);
      failures.set(0);
      wakeFailure.set(null);
      settleFailures(st);
      if (st.console_lines.length) serverLog.set(st.console_lines);
      if (/失败|异常/.test(st.task_message)) logsAlert.set(!logsOpen());
    });
    let job = switching();
    if (job && !job.asking && isLoading(st) && st.loading_model_id && st.loading_model_id !== job.id) {
      notify("云端正在加载另一个模型", modelName(st.loading_model_id));
      switching.set(null);
      job = null;
    }
    if (job && !job.asking && !isLoading(st)) {
      switching.set(null);
      const llm = st.llm_server;
      if (llm?.online && llm.modelId === job.id) {
        loadTimes.update((t) => noteLoadTime(t, job.id, account().endpoint, Date.now() - job.at));
        save({ loadTimes: loadTimes() });
        finished(`${modelName(job.id)} 已就绪`, "可以开始对话了。GPU 在计费，不用时记得释放。");
      } else failLoad(job.id, st.task_message, job.from);
    }
    if (!was || wasOn !== served()?.alias || wasLoading !== loadingModel()) askAccessAnew();
    refreshMagpie();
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
          log(`后端连不上了（${shortError(e)}），等待自动找回…`);
          askAccessAnew();
        }
      }
    });

  const control = (name: string, path: string, body: Json, done: () => void, failed: (why: string) => void) => {
    const url = serverURL();
    if (!url || !connected()) return Promise.resolve();
    return once(name, async () => {
      statusEpoch++;
      try {
        const st = await call(url, path, body);
        if (url !== serverURL()) return; // it was released meanwhile
        statusEpoch++;
        applyStatus(st);
        done();
      } catch (e) {
        if (url !== serverURL()) return;
        failed(shortError(e));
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

  // Asked for again while one is on its way, it is read once more: the answer may be of before a
  // sign-in or a release.
  let accountRead: Promise<void> | null = null;
  let accountAgain = false;
  const refreshAccount = (): Promise<void> => {
    if (accountRead) accountAgain = true;
    accountRead ??= (async () => {
      do {
        accountAgain = false;
        await readAccount();
      } while (accountAgain);
    })().finally(() => (accountRead = null));
    return accountRead;
  };
  const readAccount = () =>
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
      if (acct.loggedIn && acct.active === 0) {
        releaseError.set(""); // asked after the release: nothing is left
        if (!wake() && !releasing() && isRuntime(serverURL())) retireRuntime();
      }
      refreshMagpie();
      if (switched) void ensureKeeper();
      void readRemindersFile();
    });
  /** Nothing is assigned any more: what was known of the machine is over with it. */
  const retireRuntime = () => {
    setServerURL("");
    statusEpoch++;
    accessEpoch++;
    batch(() => {
      status.set(null);
      connected.set(false);
      reminder.set(null);
      gotAt.set(0);
      loadFault.set(null);
      releaseError.set("");
      account.update((a) => ({ ...a, active: 0, burn: 0, endpoint: "", endpoints: [], accel: "" }));
      access.set(noAccess);
    });
  };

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
      if (wake() || releasing()) return flash("请等本次唤醒或释放完成后再换账号");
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
      if (wake() || releasing()) return flash("请等本次唤醒或释放完成后再退出账号");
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
    const file = found === null ? null : await host.readFile(path);
    runnersStamp = found;
    let next = emptyCatalog;
    try {
      if (file) next = parseRunners(file.text);
    } catch (e) {
      // The last list stays in sight, but nothing is sent or loaded by it.
      if (!catalogError()) log(`模型清单读不出来：${path}（${shortError(e)}）`);
      return catalogError.set("模型清单不完整，已暂停同步和加载。重新导出后会自动恢复。");
    }
    if (catalog().sha || connected()) listChanged = true;
    batch(() => {
      catalogError.set("");
      if (file) listError.set("");
      catalog.set(next);
      if (!tsURL() && next.tailnetURL) tsURL.set(next.tailnetURL);
    });
    syncList();
  };

  /** Has the bridge make the model list on a first start, and again after an update of the models an
   * install carries. */
  const makeList = () =>
    once("准备模型清单", async () => {
      batch(() => {
        listMaking.set(true);
        listError.set("");
      });
      let [why, state] = ["", ""];
      try {
        const m = await host.bridge("model_init", [], PUSH_TIMEOUT);
        state = str(m, "state");
        if (!flag(m, "ok")) why = str(m, "error", "没能生成模型清单。");
      } catch (e) {
        why = `没能生成模型清单：${shortError(e)}`;
      }
      listMaking.set(false);
      if (why) log(why);
      listError.set(why);
      await reloadCatalog();
      if (runnersStamp !== null || why) return;
      if (state === "absent") listError.set("安装里缺少模型工具。请重新解压完整安装包，再点重试。");
      if (state === "own") listError.set("请在自己的 colab-gpu-llm-service 目录运行 python scripts/colab_kernel.py --runners-only，清单会自动出现。");
    });
  const noModels = computed(() =>
    listMaking() ? "正在准备模型清单…" : listError() || "还没有模型。贴一个 Hugging Face 链接就能添加。");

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
    if (!force && keepBusy()) return;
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
          const st = await call(url, "/api/config_idle", { idle_timeout_minutes: order.minutes });
          if (url === serverURL()) applyStatus(st);
        } catch {
          // Keeper will also reconcile VM idle timeout on its next beat.
        }
      }
      if (!keepWant) {
        await readKeepFile(true).catch((e: unknown) => log(`keep.json 读不出来：${shortError(e)}`));
        keepBusy.set(false);
        if (why) notify("没设成留多久", why);
        else if (keepPending()) flash("已在本机保存，释放设置待同步。云端可能仍按原设置释放。");
        else flash(`${order.who}：${order.said}`);
      }
    }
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
    if (!keepBusy()) {
      keepBusy.set(true);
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
        syncList();
      } finally {
        modelBusy.set("");
      }
    });
  };

  const cannotRemove = (m: Model): string => {
    if (served()?.model?.id === m.id || loadingId() === m.id) return "它正在实例上，先卸载或切换到别的模型";
    if (!loadingId() && loadingModel()) return "正在装载模型，装好再移除";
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
        syncList();
      } finally {
        modelBusy.set("");
      }
    });
  };

  // ─── Ways in ────────────────────────────────────────────────────────────────
  const probeLlama = async (base: string) => {
    if (!base) return llamaDown(base, "未配置");
    const [health] = await host.getDirect([`${base}/health`]);
    const up = llamaHealthUp(health!);
    const [models, slots] = up ? await host.getDirect([`${base}/v1/models`, `${base}/slots`]) : [health!, health!];
    return readLlama(base, health!, models!, slots!);
  };
  const probeAccess = async (): Promise<Access> => {
    // With a server connected, what counts is the way agents and the browser take. Without one, a
    // model may still answer over Tailscale.
    const ts = tsURL();
    const main = connected() && localWorks() ? LOCAL_URL : ts;
    const root = /^\s*(https?:\/\/[^/\s]+)/.exec(mcpURL)?.[1] ?? "http://127.0.0.1:3426";
    const local = async () => readMcp((await host.getDirect([`${root}/health`]))[0]!);
    const [llama, tail, mcp, magpie] = await Promise.all([
      probeLlama(main), ts && ts !== main ? probeLlama(ts) : noLlama, local(),
      host.magpie([LOCAL_URL, ts].filter(Boolean)).catch(() => noMagpie), // its files are its own: one that is cut short says nothing of the rest
    ]);
    return { at: Date.now(), llama, tail, mcp, magpie };
  };
  const refreshAccess = () =>
    once(`检测接入 ${accessEpoch}`, async () => {
      const epoch = accessEpoch;
      const found = await probeAccess();
      if (epoch === accessEpoch) access.set(found);
      refreshMagpie();
      await reloadCatalog();
      syncList();
    });
  /** Probes the new route at once, even in the tray. A late success on the last one is no evidence
   * about this machine or model. */
  const askAccessAnew = () => {
    accessEpoch++;
    access.update((a) => ({ ...a, at: 0, llama: noLlama, tail: noLlama }));
    if (!loadingModel() && !releasing()) void refreshAccess();
  };

  /** Has Magpie read our plugin's models again when another one serves. */
  const refreshMagpie = () => {
    const llm = live()?.llm_server;
    const alias = llm ? (llm.online ? llm.alias : "") : access().llama.ok ? access().llama.alias
      : account().loggedIn && account().active === 0 && !wake() ? "" : null;
    if (alias === null || alias === magpieKnows || !access().magpie.plugin || access().magpie.off) return;
    magpieKnows = alias;
    void once("刷新 Magpie", async () => {
      await host.bridge("agents", ["refresh"], 60_000);
      await refreshAccess();
    });
  };

  const changeMcp = (done: string, command: "mcp_start" | "mcp_stop" | "mcp_folder", args: string[] = []) =>
    once("本机 MCP", async () => {
      batch(() => {
        mcpStarting.set(true);
        mcpError.set("");
      });
      let failed = "";
      try {
        const m = await host.bridge(command, args, 45_000);
        if (!flag(m, "ok")) failed = str(m, "error", "未说明原因");
      } catch (e) {
        failed = `命令没有返回结果：${shortError(e)}`;
      }
      await refreshAccess();
      batch(() => {
        mcpStarting.set(false);
        mcpError.set(failed);
      });
      if (failed) log(`本机 MCP：${failed}`);
      else flash(done);
    });
  /** The folder it works in, which it reads as it starts: one that runs is started anew. */
  const saveMcpRoot = async (folder: string) => {
    const root = folder.trim();
    if (!root || !(await host.isFolder(root))) return flash(`没有这个文件夹：${root}`);
    mcpRoot.set(root);
    // As hex: a folder's name may hold what no command line should.
    const hex = [...new TextEncoder().encode(root)].map((b) => b.toString(16).padStart(2, "0")).join("");
    await changeMcp("已保存默认文件夹", "mcp_folder", [`--hex=${hex}`]);
  };

  // ─── The local address, and the agents on this PC ───────────────────────────
  const openLocal = () =>
    once("本机地址", async () => {
      const had = door();
      let problem: string | null = null;
      if (had) {
        const r = await host.door(had, "GET", "/identity", null, 3000).catch(() => null);
        if (r?.status === 200) problem = str(r.json, "problem");
      }
      if (problem === null) {
        const m = await host.bridge("local_start", [], 40_000).catch((e: unknown): Json => ({ error: `本机地址的后台进程没有启动（${shortError(e)}）。` }));
        const next = flag(m, "ok") ? { port: num(m, "port"), key: str(m, "key") } : null;
        problem = next ? str(m, "problem") : str(m, "error", "本机地址的后台进程没有启动。");
        door.set(next);
        // The first status had nobody to go through.
        if (next && isRuntime(serverURL())) void pollStatus(serverURL());
      }
      if (problem === localError()) return;
      if (problem) log(problem);
      localError.set(problem);
      askAccessAnew();
    });

  const agentLinks = (m: Json): AgentLink[] =>
    (Array.isArray(m.links) ? m.links.filter(isRecord) : []).map(agentLink);
  const agentLink = (l: Json): AgentLink =>
    ({ id: str(l, "id"), agent: str(l, "agent"), state: str(l, "state") as AgentLink["state"], problem: str(l, "problem"), runs: str(l, "runs") });
  const lookForAgents = () =>
    once("接入", async () => {
      agents.update((a) => ({ ...a, looking: true, error: "" }));
      try {
        const links = agentLinks(await host.bridge("agents", ["look"], 30_000));
        agents.update((a) => ({ ...a, looking: false, seen: true, links }));
      } catch (e) {
        agents.update((a) => ({ ...a, looking: false, seen: true, error: `没能查看已安装的客户端：${shortError(e)}` }));
      }
    });
  /** Adds the link to its agent, or takes it away, with the agent's own command. */
  const changeAgent = (link: AgentLink, add: boolean) =>
    once("接入", async () => {
      agents.update((a) => ({ ...a, busy: link.id, error: "" }));
      let error = "";
      let after: AgentLink | null = null;
      try {
        const m = await host.bridge("agents", [add ? "add" : "remove", link.id], 180_000);
        if (isRecord(m.link)) after = agentLink(m.link);
        if (!flag(m, "ok")) error = str(m, "error", "没有完成");
      } catch (e) {
        error = shortError(e);
      }
      agents.update((a) => ({
        ...a, busy: "", error: error && `${link.agent}：${error}`, links: a.links.map((l) => (after && l.id === after.id ? after : l)),
      }));
      if (error) return log(`${link.agent}：${error}`);
      flash(add ? `已接到 ${link.agent}，重新打开客户端后可用` : `已从 ${link.agent} 移除`);
      magpieKnows = null;
      void refreshAccess();
    });

  // ─── Wake, discover, load, release ──────────────────────────────────────────
  const discover = (manual: boolean) =>
    once("找回地址", async () => {
      lastDiscover = Date.now();
      if (manual) log("正在从云端实例找回服务地址…");
      discovering.set(true);
      const [before, held] = [serverURL(), machine()];
      try {
        const m = await host.bridge("discover_url", [], 90_000);
        // Meanwhile it became another machine's question.
        if (releasing() || wake() || serverURL() !== before || (held && machine() !== held)) return;
        if (!flag(m, "ok")) return log(`找回地址失败：${str(m, "error", "未知错误")}`);
        const active = num(m, "active_assignments", account().active);
        if (active !== account().active) {
          account.update((a) => ({ ...a, active }));
          void refreshAccount();
        }
        const url = str(m, "url");
        if (url && flag(m, "app_alive")) {
          if (url === serverURL() && (manual || !connected())) forgetWay();
          setServerURL(url);
          if (flag(m, "token_saved") && tokenStale) {
            tokenStale = false;
            flash("已从云端重新取得控制令牌");
          } else log("已从云端实例找回服务地址");
          void pollStatus(url);
        } else if (manual) {
          flash(active === 0 ? "账号下没有运行中的实例，点顶栏的「唤醒」申请一台"
            : "实例在运行，后端没有应答。点「重新部署」会复用这台机器。");
        }
      } catch (e) {
        log(`找回地址失败：${shortError(e)}`);
      } finally {
        discovering.set(false);
      }
    });

  // A wake, a redeploy and a grab are a worker of the bridge's, which nobody has to stay for. The
  // console starts it and follows its log, also from the middle: worker.ts.
  let stopTold = "";
  /** Tells a grab to stop, once it is known who it is; true when it has been told. It is not killed:
   * killed right after Colab said yes, it would leave a machine billing that nobody knows of. */
  const tellGrab = async (id: string): Promise<boolean> => {
    if (!wake()?.grab?.stopping || !id) return false;
    if (stopTold === id) return true;
    try {
      await host.writeFile(paths.workerStop, id);
      stopTold = id;
      return true;
    } catch (e) {
      wake.update((w) => w && w.grab && { ...w, grab: { ...w.grab, stopping: false } });
      notify("没能停止抢机器", `请重试，抢到后仍会计费。${shortError(e)}`);
      return false;
    }
  };
  let workerId = "";
  /** True once the grab has been told; false when there is none any more, or it could not be told. */
  const stopGrab = async (): Promise<boolean> => {
    const w = wake();
    if (!w?.grab) return false;
    if (!w.grab.stopping) {
      wake.set({ ...w, grab: { ...w.grab, stopping: true } });
      log(`正在停止抢 ${w.gpu}…`);
    }
    await settled(() => !!wake()?.grab?.stopping && !workerId); // it is only being started
    return tellGrab(workerId);
  };

  const readWorker = async (): Promise<WorkerFile | null> => {
    try {
      const file = await host.readFile(paths.worker);
      return file && parseWorker(file.text);
    } catch {
      return null; // being replaced: the next look has it
    }
  };
  const toldToStop = async (id: string) => (await host.readFile(paths.workerStop).catch(() => null))?.text.trim() === id;

  /** Follows worker `id` to its end; why it failed, "" when it did not. */
  const followWorker = async (id: string, grabbing: boolean): Promise<string> => {
    let from = 0;
    let stamp: string | null = null;
    let quietSince = Date.now();
    let reason = "";
    const on = (at: number, line: string) => {
      past = Date.now() - at > LINE_NEWS;
      const e = readWakeLine(line);
      const w = wake();
      if (!w) return;
      switch (e.kind) {
        case "grab":
          if (!w.grab) return;
          wake.set({ ...w, grab: { ...w.grab, tries: e.at.attempt, reason: e.at.reason, askedAt: at + e.at.next * 1000 } });
          // Hours of refusals would push all else out of the log.
          if (e.at.attempt === 1 || e.at.attempt % 20 === 0) log(`抢 ${w.gpu}：第 ${e.at.attempt} 次没抢到（${e.at.reason}）`);
          return;
        case "machine":
          if (!e.endpoint) return;
          batch(() => {
            gotAt.set(at);
            account.update((a) => ({
              ...a,
              active: Math.max(1, a.active),
              endpoint: e.endpoint,
              endpoints: a.endpoints.includes(e.endpoint) ? a.endpoints : [...a.endpoints, e.endpoint],
              accel: e.accel || a.accel,
            }));
            wake.set({ ...w, grab: null });
          });
          if (w.grab) quitAsk.set(null); // it asked about a grab
          if (w.grab && !w.grab.stopping) {
            notify(`抢到 ${w.gpu} 了`, "已开始计费，正在部署服务端。");
            if (!past) {
              grabWon.set(true);
              setTimeout(() => grabWon.set(false), GRAB_WON_MS);
            }
          }
          void readKeepFile(true);
          void refreshAccount();
          return;
        case "url":
          setServerURL(e.url);
          wake.set({ ...w, grab: null, stage: WAKE_STAGES.length - 1, line: "后端已就绪" });
          log("后端已就绪");
          // A machine that was grabbed has had its word.
          if (!grabbing) finished(`${w.gpu} 已就绪`, "机器已经开始计费，现在可以加载模型。");
          void pollStatus(e.url);
          return;
        case "error":
          reason = e.reason;
          return;
        case "log":
          log(e.line);
          if (e.shown) wake.set({ ...w, line: e.shown, stage: Math.max(w.stage, wakeStageOf(e.shown)) });
      }
    };
    for (;;) {
      const f = await readWorker(); // before the lines: those of an end are there when it is
      if (f && f.id !== id) return "后台任务已被替换，正在重新同步";
      // A read can fail for the moment the file is being written: the next look has it.
      const is = await host.fileStamp(paths.workerLog).catch(() => stamp);
      const file = is === stamp ? null : await host.readFile(paths.workerLog).catch(() => null);
      if (file) {
        stamp = is;
        quietSince = Date.now();
        const read = workerLines(file.text, from);
        from = read.next;
        batch(() => read.lines.forEach((l) => on(l.at, l.line)));
        past = false;
      }
      if (f?.endedAt && (file || is === stamp)) return f.exit === 0 ? "" : reason || `后台任务以 ${f.exit} 结束`;
      if (wake()?.grab && !wake()!.grab!.stopping && (await toldToStop(id))) {
        stopTold = id; // by another window or an agent
        wake.update((w) => w && w.grab && { ...w, grab: { ...w.grab, stopping: true } });
      }
      if (Date.now() - quietSince > WORKER_QUIET) {
        quietSince = Date.now();
        const m = await host.bridge("grab_status", [], 20_000).catch((): Json => ({}));
        if (m.alive === false && !num(m, "ended") && ["", id].includes(str(m, "id"))) {
          return "后台任务中途停了。请先刷新账号，确认是否有实例在计费，再决定重新部署或唤醒。";
        }
      }
      await new Promise((resolve) => setTimeout(resolve, shown() ? WORKER_POLL : 2000));
    }
  };

  /** Runs a wake to its end: one that `begin` starts, or the one `begin` names. */
  const runWake = (first: Wake, begin: () => Promise<string>) =>
    once("唤醒", async () => {
      const grabbing = first.grab !== null;
      batch(() => {
        now.set(Date.now());
        grabWon.set(false);
        wakeFailure.set(null);
        loadFault.set(null);
        releaseError.set("");
        wake.set(first);
      });
      let why = "";
      try {
        workerId = await begin();
        await tellGrab(workerId);
        why = await followWorker(workerId, grabbing);
      } catch (e) {
        why = e instanceof Error ? e.message : String(e);
      }
      // Connect before the wake is called done, so the window goes from its last stage to the
      // connected server without showing "no instance" in between.
      if (!why && serverURL()) await pollStatus(serverURL());
      if (workerId) {
        workerSeen = workerId;
        save({ grabSeen: workerId });
      }
      const w = wake();
      const stopped = why === GRAB_STOPPED;
      batch(() => {
        if (why && !stopped && !connected()) wakeFailure.set({ stage: w?.stage ?? 0, reason: why });
        wake.set(null);
        grabWon.set(false);
        quitAsk.update((q) => (account().active > 0 ? q : null));
      });
      workerId = "";
      if (stopped) flash(why);
      else if (why) notify(w?.grab ? (w.grab.stopping ? "抢机器已停止" : `没抢到 ${first.gpu}`) : "唤醒失败", why);
      void refreshAccount();
      void ensureKeeper();
    });

  const startWake = async (grab = false) => {
    if (wake() || releasing()) return;
    if ((connected() || account().active > 0) && !machine()) {
      void refreshAccount();
      return flash("正在确认计费中的实例，稍后再试。");
    }
    // Another type would give this machine back first.
    const redeploying = account().active > 0;
    const accel = account().accel as Gpu;
    const wanted: Gpu = redeploying && GPUS.includes(accel) ? accel : gpu();
    const args = ["--gpu", wanted, ...(grab ? [] : [`--expect-endpoint=${machine()}`])];
    if (wakeLoadLast() && !catalogError() && !redeploying && !connected()) {
      const m = wakeLoadTarget();
      if (m) args.push("--load", m.id);
      else if (lastModel()) log("上次的模型已不在清单里，等待选择");
    }
    log(grab ? `开始抢 Colab ${wanted}：没有空闲机器就一直申请…` : `开始唤醒 Colab ${wanted} 实例并部署后端…`);
    const t0 = Date.now();
    const first: Wake = { gpu: wanted, startedAt: t0, stage: 0, line: "", redeploying, grab: grab ? { tries: 0, askedAt: t0, reason: "", stopping: false } : null };
    await runWake(first, async () => {
      const m = await host.bridge(grab ? "grab_start" : "wake_start", args, 40_000);
      if (!flag(m, "ok") || !str(m, "id")) throw new Error(str(m, "error", "后台任务没有启动"));
      return str(m, "id");
    });
  };

  /** Shows a worker that runs, or that ended since the console was last open. */
  const joinWorker = async () => {
    if (wake() || running.has("唤醒")) return;
    const f = await readWorker();
    if (!f || f.id === workerSeen || wake()) return;
    if (f.endedAt && Date.now() - f.endedAt > WORKER_NEWS) {
      workerSeen = f.id;
      return;
    }
    const first: Wake = {
      gpu: choice(GPUS, f.gpu, gpu()), startedAt: f.startedAt, stage: 0, line: "", redeploying: f.kind === "redeploy",
      grab: f.kind === "grab" ? { tries: 0, askedAt: f.startedAt, reason: "", stopping: await toldToStop(f.id) } : null,
    };
    void runWake(first, async () => f.id);
  };

  /** Why no model can be loaded now, "" when one can. */
  const loadOff = computed(() => {
    if (releasing()) return "正在释放实例";
    if (wake()) return "唤醒完成后可用";
    if (!connected()) return account().active > 0 ? "后端没连上：找回地址或重新部署后可用" : "先唤醒实例";
    if (loadingModel()) return loadingId() ? `正在装载 ${modelName(loadingId())}，请等它完成` : "另一个模型正在装载";
    return catalogError();
  });

  /** Loads `id` on :8081, pushing the model list first if the VM's copy differs. */
  const loadModel = (id: string) => {
    const url = serverURL();
    if (loadOff() || !modelById(id)) return;
    const on = served();
    const from = on ? { id: on.model?.id ?? "", name: on.model?.name ?? on.alias } : undefined;
    const job = { id, at: Date.now(), asking: true, from };
    flash(`${on ? "正在切换到" : "正在加载"} ${modelName(id)}，${timeOf(id)}`);
    batch(() => {
      loadFault.set(null);
      now.set(Date.now());
      switching.set(job);
      lastModel.set(id);
    });
    save({ selectedModelID: id });
    statusEpoch++;
    // An old machine's request may still be on its way while a new one loads the same model.
    const mine = () => switching()?.id === id && switching()?.at === job.at;
    const give = (why: string) => {
      if (!mine()) return;
      switching.set(null);
      failLoad(id, why, from);
    };
    // Not one at a time: a load that was cancelled may still wait for the list to arrive.
    void (async () => {
      const sha = catalog().sha;
      if (listDiffers() || sending) {
        const why = await pushList();
        if (!mine()) return;
        if (why || sha !== catalog().sha || url !== serverURL() || releasing()) {
          return give(`模型清单没有同步，未开始加载：${why || "实例或清单已变化，请重新选择模型。"}`);
        }
      }
      try {
        statusEpoch++;
        const st = await call(url, "/api/load_model", { model_id: id, context_length: ctxK * 1024, hf_token: hfToken, runners_sha: sha });
        // Discard any status GET that was issued before /api/load_model returned.
        statusEpoch++;
        if (!mine()) return;
        switching.set({ ...job, asking: false });
        applyStatus(st);
      } catch (e) {
        give(shortError(e));
        noteAuth(e);
      }
    })();
  };

  /** Notes a release that is not known to have gone through. The machine may bill on, so every page
   * says so until one goes through or nothing is assigned any more. */
  const failRelease = (title: string, why: string) => {
    const said = `${why.replace(/[。.]+$/, "")}。`;
    notify(title, said);
    releaseError.set(`${title}：${said}`);
  };

  const release = () =>
    once("释放", async () => {
      batch(() => {
        releasing.set(true);
        releaseError.set("");
      });
      try {
        if (wake()?.grab) await stopGrab(); // released first, it would only grab the next one
        if (wake()) log("等待本次唤醒结束后释放，避免遗漏正在分配的实例。");
        await settled(() => wake() !== null);
        log("正在释放全部云端实例…");
        const url = serverURL();
        if (url) await call(url, "/api/disconnect", {}).catch(() => {});
        finishRelease(await host.bridge("stop_all", [], 90_000));
      } catch (e) {
        failRelease("释放没成功", `${shortError(e)}。GPU 可能还在计费`);
      } finally {
        releasing.set(false);
      }
      void refreshAccount();
      askAccessAnew();
    });

  const finishRelease = (m: Json) => {
    if (str(m, "error")) return failRelease("释放没成功", `${str(m, "error").replace(/[。.]+$/, "")}。GPU 可能还在计费`);
    const active = num(m, "active_assignments", -1);
    if (active < 0 || m.ok === false) return failRelease("释放未确认", "没收到剩余实例数，GPU 可能还在计费");
    account.update((a) => ({ ...a, active, burn: num(m, "burn_rate_hourly", a.burn), balance: num(m, "paid_balance", a.balance) }));
    accountAt.set(Date.now());
    if (active > 0) return failRelease("释放未完成", `仍有 ${active} 台实例，每小时扣 ${account().burn.toFixed(2)} CU`);
    retireRuntime();
    refreshMagpie();
    flash("已释放全部实例，当前扣费 0.00 CU/h");
  };

  // ─── Leaving ────────────────────────────────────────────────────────────────
  /** Quits, unless something would go on that costs money: then it asks. */
  const quit = (done: () => void) => {
    const leave = async () => {
      quitAsk.set(null);
      // Nothing is left to reach through the local address.
      const at = door();
      if (at && account().known && account().active === 0 && !connected() && !wake()) await host.door(at, "POST", "/stop", {}, 2000).catch(() => {});
      done();
    };
    const releaseAndLeave = () => {
      quitAsk.set(null);
      // One that somebody else asked for may be waiting already: it is that one's end that counts.
      void release().then(() => settled(releasing)).then(() => {
        if (account().active === 0 && !releaseError()) void leave();
      });
    };
    const stopAndLeave = async () => {
      quitAsk.set(null);
      if (await stopGrab()) return leave();
      // It got a machine or ended while the question was open: that is another question. One that could
      // not be told, or whose start was never confirmed, may go on, and has been said: the console stays.
      if (!wake()?.grab && !wakeFailure()) quit(done);
    };
    const ask = (title: string, body: string, ways: QuitAsk["ways"]) => {
      shown.set(true);
      quitAsk.set({ title, body, ways });
    };
    const w = wake();
    const cost = rate().rate > 0 ? `，每小时继续扣约 ${rate().rate.toFixed(1)} CU` : "";
    const stays = `退出只关掉这个程序，GPU 不会停${cost}。它现在的设置是：${keepText()}。`;
    const stay = { label: "留着，只退出", run: () => void leave() };
    if (releasing()) {
      shown.set(true);
      toast("确认释放成功后会退出");
      void settled(releasing).then(() => {
        if (account().active === 0 && !releaseError()) void leave();
      });
    } else if (w?.grab?.stopping) {
      void stopAndLeave();
    } else if (w?.grab) {
      ask(`正在抢 ${w.gpu}，退出后还继续吗？`, "继续抢的话，抢到就开始计费，到时会自动打开 Colab-yoga 告诉你。再打开时也能接着看进度。", [
        { label: "继续抢，只退出", run: () => void leave() },
        { label: "停止抢并退出", run: () => void stopAndLeave() },
      ]);
    } else if (w && account().active === 0) {
      ask(`正在申请 ${w.gpu}，确定退出？`, "退出后仍会继续申请，分到机器后就开始计费。选择全部释放会等申请结束，再释放账号下的全部实例。", [
        { label: "全部释放并退出", danger: true, run: releaseAndLeave }, stay,
      ]);
    } else if (account().active === 1 && connected() && kept().mode === "idle") {
      ask("GPU 还在计费，确定退出？", stays, [stay, { label: "释放并退出", danger: true, run: releaseAndLeave }]);
    } else if (account().active > 0 || w) {
      // Releasing takes every machine of the account: one kept on purpose, or a notebook in the browser.
      ask("还有 Colab 实例在运行，确定退出？", `${stays}释放会停掉账号下全部 ${account().active} 台实例，包括在浏览器里打开的。`, [
        { label: "全部释放并退出", danger: true, run: releaseAndLeave }, stay,
      ]);
    } else void leave();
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
    if (due.status && serverURL() && !loadingModel()) void pollStatus(serverURL());
    if (tick % LOCAL_EVERY === 0) void openLocal();
    void joinWorker();
    if (due.account && !accountRead) void refreshAccount();
    if (due.access) void refreshAccess();
    if (tick % 12 === 0) void ensureKeeper();
    const lost = !serverURL() || (!connected() && failures() >= 4);
    if (account().loggedIn && account().active > 0 && lost && !wake() && !releasing() && Date.now() - lastDiscover > 120_000) {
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
    void makeList();
    void joinWorker();
    void openLocal();
    if (serverURL() && !isRuntime(serverURL())) void pollStatus(serverURL());
    setInterval(step, TICK);
    setInterval(() => {
      if (shown() && (connected() || wake() || switching() || grabWon())) now.set(Date.now());
      if (loadingModel() && !switching()?.asking && serverURL()) void pollStatus(serverURL());
    }, 1000);
  };

  return {
    host,
    // settings
    serverURL, tsURL, mcpRoot, gpu, wakeLoadLast, wakeLoadTarget, idleMinutes, theme, look, lastModel, agentsMay,
    // live state
    shown, focused, minimized, now, page, catalog, connected, failures, status, live, statusAt, account, accountAt, accountFailures, ledger, historyBook, keepBook, reminder,
    access, keeperAlive, logs, serverLog, logsOpen, logsAlert, toasts, wake, grabWon, wakeFailure,
    switching, releasing, discovering, mcpStarting, mcpError, ask, quitAsk, binding, skipSignIn, authBusy, updateTag,
    loadFault, releaseError, touchError, unloadError, tsError, catalogError, listMaking, listError, noModels, door, localError, agents,
    notice: () => notice,
    clearNotice: () => void (notice = ""),
    // rail state & derived
    railPrefs, hiddenOpen, flyingGroup, flyingModel, flyPhase,
    orderedGroups, visibleGroups, visibleGroupSlots, hiddenGroups, hiddenModels, hiddenSummaryText, hasHiddenInRail,
    groupFolded, groupHidden, modelHidden, groupPinned, modelPinned,
    toggleGroup, setGroupHidden, hideGroup, setModelHidden, hideModel, cannotHideModel, cannotHideGroup,
    toggleGroupPin, toggleModelPin, reorderGroup, canMoveGroup, moveGroup, reorderModel, canMoveModel, moveModel, settleFlight,
    // model manager state & actions
    manageOpen, modelLink, modelBusy, modelError, modelNoHelper, modelOffers, modelChecked, modelRepo,
    modelVariants, modelBest, modelPick, modelManages, modelRefuses, removedModels,
    openManage, clearInspect, dropHfLink, inspectLink, addPicked, cannotRemove, removeModel, askRemove, restoreModel, makeList, reloadCatalog,
    // derived
    served, loadingModel, loadingId, loadOff, modelStuck, inferring, busy, idleRemaining, uptime, billingLive, officialRate, rate, balance, balanceReadAt, pending, signingIn,
    historySummary, machine, kept, keepText, keepPending, serverUpdateNeeded, localWorks, webURL, noRuntime, billingUnconfirmed, unpriced,
    modelById, modelName, timeOf,
    /** What the card says under a load asked for here. */
    waitText: () => {
      const job = switching();
      return job ? loadWait(loadTimes()[job.id], account().endpoint, now() - job.at) : "";
    },
    // actions
    start, dropToast, startBinding, submitAuthCode, logout, refreshAccount, saveCreditArrivals, flash, notify,
    discover, startWake: () => startWake(), loadModel, release, setKeep, refreshAccess, openLocal, lookForAgents, changeAgent, saveMcpRoot, quit,
    startMcp: () => changeMcp("已启动，云端的模型可以用这台电脑了", "mcp_start"),
    stopMcp: () => changeMcp("已停止", "mcp_stop"),
    pollStatus: () => (serverURL() ? pollStatus(serverURL()) : Promise.resolve()),
    checkReminders: () => ensureKeeper(),
    touchClock: () => now.set(Date.now()),
    dismissReminder: () => reminder.set(null),
    switchCost,
    askSwitch: (id: string) =>
      ask.set({ title: `${served() ? "切换到" : "加载"} ${modelName(id)}？`, body: switchCost(id), yes: served() ? "切换" : "加载", run: () => loadModel(id) }),
    askRelease: () =>
      ask.set({ title: "释放全部 Colab 实例？", body: "会停止账号下的所有实例，包括浏览器里的其他笔记本。进行中的对话会断开。请等到确认实例数为零。", yes: "释放", danger: true, run: () => void release() }),
    askLogout: () =>
      ask.set({ title: "退出 Google 账号？", body: "退出后查不到账本、也不能唤醒或释放实例；已在运行的实例会继续计费。", yes: "确认退出", danger: true, run: () => void logout() }),
    startGrab: () => startWake(true),
    stopGrab: () => void stopGrab(),
    /** Hands over to a new build of the console: this one goes at once, unless an instruction it still
     * holds has not reached its destination. Workers and the local address go on by themselves. */
    handOver(done: () => void) {
      if (releasing() || quitAsk() || keepBusy() || authBusy() || binding() || agents().busy || modelBusy() || switching()?.asking || (wake() && !workerId)) {
        log("正在处理操作，暂缓更新管理台。请完成后重试。");
        return;
      }
      done();
    },
    touch: () => control("续时", "/api/touch", {}, () => {
      touchError.set("");
      flash("已续时：闲置倒计时重新开始");
    }, (why) => {
      touchLeft = idleRemaining();
      touchError.set(why);
      // Asked from the tray, a toast would wait for a window.
      if (shown()) flash(`续时失败：${why}`);
      else notify("续时失败", why);
    }),
    extendUntilHour() {
      const cur = kept();
      if (cur.mode !== "until") return;
      const baseMs = Math.max(cur.untilMs, Date.now());
      setKeep({ ...cur, untilMs: baseMs + 3600_000 });
    },
    unload: (id: string) => {
      const cancelling = loadingModel();
      unloadId = id;
      return control("卸载", "/api/unload_model", { model_id: id }, () => {
        switching.set(null);
        unloadError.set("");
        flash(cancelling ? "已取消加载" : id ? `已卸载 ${modelName(id)}` : "已卸载模型");
      }, (why) => {
        if (!cancelling) unloadError.set(why);
        flash(`${cancelling ? "取消加载失败" : "卸载失败"}：${why}`);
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
    setAgentsMay(v: boolean) {
      agentsMay.set(v);
      save({ agentsMayWakeAndRelease: v });
    },
    setTheme(t: Mode) {
      if (t === theme()) return;
      theme.set(t);
      saveLook();
    },
    setLook(l: Appearance) {
      look.set(l);
      saveLook();
    },
    /** The address for other devices. This PC needs none. */
    async saveTailnet(text: string) {
      const ts = text.trim().replace(/\/+$/, "").replace(/\/v1$/, "");
      tsURL.set(ts);
      tsError.set("");
      save({ accessTailscaleURL: ts });
      await writing;
      if (saveFailed) tsError.set(saveFailed);
      else flash("已保存 Tailscale 地址");
      askAccessAnew();
    },
    openAgents() {
      agents.update((a) => ({ ...a, open: true }));
      void lookForAgents();
    },
    closeAgents: () => agents.update((a) => ({ ...a, open: false })),
    /** The tray can ask for a chat before there is a model: then it shows what is missing. */
    openWeb() {
      if (served() && webURL() && !releasing()) return host.openUrl(webURL());
      batch(() => {
        page.set("dashboard");
        shown.set(true);
      });
    },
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
