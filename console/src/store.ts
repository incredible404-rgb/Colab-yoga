// The console's state and what it does. The console is a view over the other layers
// (docs/architecture.md) and reimplements none of them: the server on the Colab VM, the bridge
// run by the bundled Python, and settings.json. One store outlives the window, which comes and
// goes with the tray.

import { batch, computed, signal } from "nsh";
import { type Access, llamaDown, llamaHealthUp, noAccess, readLlama, readMcp } from "./core/access";
import { clockSeconds, clamp01 } from "./core/format";
import { type Host, shortError } from "./core/host";
import { flag, isRecord, type Json, num, parseObject, str } from "./core/json";
import { emptyLedger, type Ledger, ledgerLive, measuredRate, parseLedger, pendingCU } from "./core/ledger";
import { type Catalog, emptyCatalog, type Model, parseRunners } from "./core/models";
import { parseStatus, type Status } from "./core/status";
import { newerThan, RELEASES, UPDATE_EVERY, versionNumbers } from "./core/update";
import { readWakeLine, WAKE_STAGES, wakeStageOf } from "./core/wake";

export const GPUS = ["G4", "H100", "A100", "L4", "T4"] as const;
export type Gpu = (typeof GPUS)[number];
/** Minutes without use before the runtime is released; 0 is never. */
export const IDLE_CHOICES = [15, 30, 60, 0] as const;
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
  accel: string;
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
  attempt: number;
  reason: string;
  /** When the next try is due. */
  nextAt: number;
  stopping: boolean;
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

/** A control call the server refused: the token here is missing or of an earlier deployment. */
class Unauthorized extends Error {}

const TICK = 2500;
const HISTORY = 48;
const LOG_LINES = 300;
/** The keeper writes its file every 30 s; past this it is not taken for alive without asking. */
const KEEPER_STALE = 90_000;
const noAccount: Account = { known: false, loggedIn: false, email: "", balance: 0, burn: 0, active: 0, endpoint: "", accel: "" };

function choice<T extends string | number>(all: readonly T[], value: unknown, fallback: T): T {
  return all.includes(value as T) ? (value as T) : fallback;
}

/** What the 2.5 s tick asks for. Shown: status every tick, account every 40 s while connected,
 * access probes every 10 s while a runtime exists. Tray only: status every 30 s (enough for the
 * 5-minute idle warning), account every 80 s, no probes. */
export function schedule(tick: number, hidden: boolean, connected: boolean, active: number) {
  if (hidden) return { status: tick % 12 === 0, account: tick % 32 === 0, access: false };
  return {
    status: true,
    account: tick % (connected ? 16 : 32) === 0,
    access: (tick % 4 === 0 && (connected || active > 0)) || tick % 24 === 0,
  };
}

/** ok:false is an API error, not an empty ledger: the caller keeps the last good numbers rather
 * than show 0 CU and "not billing", which would also disable release while a runtime may bill. */
export function parseAccount(m: Json): Account | { error: string } {
  if (!flag(m, "ok")) return { error: str(m, "error", "未知错误") };
  const first = Array.isArray(m.sessions) && isRecord(m.sessions[0]) ? m.sessions[0] : {};
  return {
    known: true,
    loggedIn: flag(m, "logged_in"),
    email: str(m, "email"),
    balance: num(m, "paid_balance"),
    burn: num(m, "burn_rate_hourly"),
    active: num(m, "active_assignments"),
    endpoint: str(first, "endpoint"),
    accel: str(first, "accelerator"),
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
    // One at a time. A file that does not parse (another writer is mid-write) is never written
    // back: that would drop every key it had.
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
  const idleMinutes = signal(num(settings, "idleTimeoutMinutes", 30));
  const theme = signal<Theme>(choice(["dark", "light"], settings.consoleTheme, "dark"));
  const lastModel = signal(str(settings, "selectedModelID"));
  const ctxK = num(settings, "contextLengthK", 256);
  const hfToken = str(settings, "hfToken");

  const shown = signal(true);
  const now = signal(Date.now());
  const page = signal<Page>("dashboard");
  const catalog = signal<Catalog>(emptyCatalog);
  const connected = signal(false);
  const failures = signal(0);
  const status = signal<Status | null>(null);
  const statusAt = signal(0);
  const account = signal<Account>(noAccount);
  const accountAt = signal(0);
  const ledger = signal<Ledger>(emptyLedger);
  const access = signal<Access>(noAccess);
  const keeperAlive = signal(false);
  const history = signal<{ at: number; vram: number[]; ram: number[]; disk: number[] }>({ at: 0, vram: [], ram: [], disk: [] });

  const logs = signal<string[]>([]);
  const serverLog = signal<string[]>([]);
  const logsOpen = signal(false);
  const logsAlert = signal(false);
  const toasts = signal<Toast[]>([]);

  const wake = signal<Wake | null>(null);
  /** Why the last wake failed, and where: shown until the next wake, a connection, or dismissed. */
  const wakeFailure = signal<{ stage: number; reason: string } | null>(null);
  const switching = signal<{ id: string; at: number } | null>(null);
  const releasing = signal(false);
  const discovering = signal(false);
  const mcpStarting = signal(false);
  const mcpError = signal("");
  const ask = signal<Ask | null>(null);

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
  /** The server's status while it is connected; null otherwise. */
  const live = computed(() => (connected() ? status() : null));
  const modelById = (id: string): Model | undefined => catalog().models.find((m) => m.id === id);
  const modelName = (id: string) => modelById(id)?.name ?? id;

  /** What llama-server :8081 runs now: from the server's status, else the tailnet probe. The
   * alias it reports is the ground truth; an id guessed for an alias this list does not know (an
   * older server did) is dropped. A connected server probes :8081 on its own machine, so when it
   * says nothing serves, the probe over the tailnet, up to ten seconds old, is not asked. */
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

  const loadingModel = computed(() => switching() !== null || !!live()?.is_loading_vram || !!live()?.is_downloading);
  const inferring = computed(() => (live() ? (live()!.llm_server?.slotsBusy ?? 0) : access().llama.slotsBusy) > 0);
  const recovering = computed(() => !connected() && account().active > 0);
  /** A job in flight, the only time anything on screen moves by itself. */
  const busy = computed(() => !!wake() || releasing() || discovering() || loadingModel() || inferring() || recovering());

  /** Seconds since the status arrived, capped so a stalled poll does not run the countdown and
   * the uptime on indefinitely. */
  const sinceStatus = () => (statusAt() ? Math.min(60, Math.max(0, (now() - statusAt()) / 1000)) : 0);
  const idleRemaining = computed(() => Math.floor(Math.max(0, (live()?.idle_remaining_seconds ?? 0) - sinceStatus())));
  const uptime = computed(() => Math.floor((live()?.uptime_seconds ?? 0) + sinceStatus()));

  /** A billing session shows, and no newer account reading says nothing is assigned any more (a
   * release reaches the account poll before the keeper notices it). */
  const billingLive = computed(() =>
    ledgerLive(ledger(), now()) && !(account().known && account().active === 0 && accountAt() > ledger().checkedAt));
  /** Colab's advertised CU/h for what is assigned now. */
  const officialRate = computed(() =>
    account().burn || (billingLive() ? ledger().officialRate : 0) || (live()?.cu_burn_rate_per_hour ?? 0));
  /** What the ledger shows being charged once it has enough settlements, else the advertised rate. */
  const rate = computed(() => {
    const measured = billingLive() ? measuredRate(ledger()) : null;
    return measured ?? { rate: officialRate(), steps: 0 };
  });
  /** The newer of the account poll and the keeper's ledger reading. */
  const balance = computed(() => (ledger().checkedAt > accountAt() ? ledger().balance : account().balance));
  const pending = computed(() => (billingLive() ? pendingCU(ledger(), rate().rate, now()) : 0));
  const signingIn = computed(() => binding() || (account().known && !account().loggedIn && !connected() && !skipSignIn()));

  // ─── Server ─────────────────────────────────────────────────────────────────
  /** Read on every call: a wake or a discover writes a new one while the console runs. */
  const token = async (): Promise<string> => {
    const file = await host.readFile(paths.token);
    return file ? str(parseObject(file.text), "token") : "";
  };
  const call = async (base: string, path: string, body?: Json): Promise<Status> => {
    const r = await host.request(base + path, { method: body ? "POST" : "GET", token: await token(), body });
    if (r.status === 401) throw new Unauthorized("控制令牌无效，正在从云端重新取");
    if (r.status !== 200) throw new Error(`HTTP ${r.status}`);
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

  /** Reacts to a refused control call: the token this PC holds is not the one the running server
   * uses (it was redeployed from elsewhere), so fetch the current one. */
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
    if (job && !st.is_loading_vram && !st.is_downloading) {
      switching.set(null);
      const llm = st.llm_server;
      if (llm?.online && llm.modelId === job.id) flash(`${modelName(job.id)} 已就绪`);
      else notify(`${modelName(job.id)} 加载失败`, st.task_message);
    }
    warnIdle(st);
  };

  const pollStatus = (url: string) =>
    once("状态", async () => {
      try {
        const st = await call(url, "/api/status");
        if (url !== serverURL()) return;
        const was = connected();
        applyStatus(st);
        if (!was) log(`已连接云端 ${st.gpu_name}`);
      } catch (e) {
        if (url !== serverURL()) return;
        if (!tokenStale) noteAuth(e);
        failures.update((n) => n + 1);
        if (failures() >= 5 && connected()) {
          connected.set(false);
          log(`云端服务连不上了（${shortError(e)}），等待自动找回…`);
        }
      }
    });

  /** One control call: its answer is the new status, its failure is said as `failed`. */
  const control = (name: string, path: string, body: Json, failed: string, done?: () => void) => {
    const url = serverURL();
    if (!url || !connected()) return Promise.resolve();
    return once(name, async () => {
      try {
        applyStatus(await call(url, path, body));
        done?.();
      } catch (e) {
        flash(`${failed}：${shortError(e)}`);
        noteAuth(e);
      }
    });
  };

  // ─── Account ────────────────────────────────────────────────────────────────
  const refreshAccount = () =>
    once("查询账号", async () => {
      let m: Json;
      try {
        m = await host.bridge("auth_status", [], 75_000);
      } catch (e) {
        log(`查询 Colab 账号失败：${shortError(e)}`);
        return;
      }
      const acct = parseAccount(m);
      if ("error" in acct) {
        if (flag(m, "reauth_required")) account.update((a) => ({ ...a, known: true, loggedIn: false }));
        log(`查询 Colab 账号失败：${acct.error}`);
        return;
      }
      batch(() => {
        account.set(acct);
        accountAt.set(Date.now());
      });
    });

  /** Runs an account command; a string is why it failed. */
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

  /** True when the code bound the account. The code is never logged. */
  const submitAuthCode = async (pasted: string): Promise<boolean> => {
    // Copied out of the address bar it is percent-encoded.
    const code = /%[0-9A-Fa-f]{2}/.test(pasted) ? decodeURIComponent(pasted.trim()) : pasted.trim();
    if (!code || authBusy()) return false;
    const m = await authCommand("auth_code", [code], "授权码无效或已过期，请重新绑定");
    if (typeof m === "string") {
      flash(`绑定失败：${m}`);
      return false;
    }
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
    batch(() => {
      catalog.set(next);
      if (!tsURL() && next.tailnetURL) tsURL.set(next.tailnetURL); // never replaces what the user typed
    });
  };

  const readLedger = async () => {
    const stamp = await host.fileStamp(paths.ledger);
    if (stamp === null || stamp === ledgerStamp) return;
    const file = await host.readFile(paths.ledger);
    if (file) ledger.set(parseLedger(parseObject(file.text)));
    ledgerStamp = stamp;
  };

  const ensureKeeper = () =>
    once("后台保活", async () => {
      const file = await host.readFile(paths.keeper);
      let ended = true; // also when the file does not parse: keeper_start knows better, by its pid
      try {
        if (file) ended = str(parseObject(file.text), "exit_reason") !== "";
      } catch (e) {
        log(`keeper.json 读不出来：${shortError(e)}`);
      }
      keeperAlive.set(!ended && Date.now() - file!.modifiedAt < KEEPER_STALE);
      const wanted = account().loggedIn && account().active > 0 && connected();
      if (keeperAlive() || !wanted || Date.now() - lastKeeperStart < 90_000) return;
      lastKeeperStart = Date.now();
      const r = await host.bridge("keeper_start", [], 30_000);
      keeperAlive.set(flag(r, "ok"));
      if (!flag(r, "ok")) log("启动后台保活失败");
      else if (str(r, "state") === "started") log("已启动后台保活：关掉窗口也不会中断 GPU");
    });

  // ─── Ways in ────────────────────────────────────────────────────────────────
  const probeAccess = async (ts: string, mcp: string): Promise<Access> => {
    const llama = async () => {
      if (!ts) return llamaDown("未配置");
      const [health] = await host.getDirect([`${ts}/health`]);
      const up = llamaHealthUp(health!);
      const [models, slots] = up ? await host.getDirect([`${ts}/v1/models`, `${ts}/slots`]) : [health!, health!];
      return readLlama(health!, models!, slots!);
    };
    // Its health is at the root of its address, whatever path was typed after the port.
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
      await reloadCatalog(); // a runners file exported while the console runs shows up here
    });

  /** Starts the local MCP by hand, from its card. Wakes no GPU. */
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
  /** The last grab ended with a machine it could not give back, or could not tell. */
  let leftSomething = false;
  const settled = async (busy: () => boolean) => {
    while (busy()) await new Promise((r) => setTimeout(r, 100));
  };
  /** Stops a grab and waits until it has: the try in hand is answered first, up to 45 s. What
   * gives a machine back, or changes the account, must not run beside what is about to get one. */
  const endGrab = async () => {
    if (!wake()?.grab) return;
    stopWake();
    await settled(() => !!wake()?.grab);
  };
  const startWake = (grab = false) =>
    once("唤醒", async () => {
      const wanted = gpu();
      batch(() => {
        now.set(Date.now());
        wake.set({
          gpu: wanted, startedAt: Date.now(), stage: 0, line: "", redeploying: account().active > 0,
          grab: grab ? { attempt: 1, reason: "", nextAt: 0, stopping: false } : null,
        });
        wakeFailure.set(null);
      });
      log(grab ? `开始抢 Colab ${wanted}：分到为止` : `开始唤醒 Colab ${wanted} 实例并部署服务端…`);
      // A failed wake exits non-zero after printing WAKE_ERROR; the exit status then only
      // repeats what the user was already told.
      let reason = "";
      let tries = 1;
      let stopped = false;
      const run = host.wake(wanted, grab, (line) => {
        const e = readWakeLine(line);
        if (e.kind === "url") {
          setServerURL(e.url, false);
          wake.update((w) => w && { ...w, grab: null, stage: WAKE_STAGES.length - 1, line: "云端服务已就绪" });
          log("云端服务已就绪");
        } else if (e.kind === "error") {
          reason = e.reason;
        } else if (e.kind === "machine") {
          if (e.endpoint || e.accel) {
            account.update((a) => ({
              ...a,
              endpoint: e.endpoint || a.endpoint,
              accel: e.accel || a.accel,
            }));
          }
        } else if (e.kind === "grab") {
          tries = e.at.attempt + 1;
          if (e.at.attempt % 20 === 1) log(`第 ${e.at.attempt} 次没分到：${e.at.reason}`);
          wake.update((w) => w && (w.grab ? { ...w, grab: { ...w.grab, attempt: tries, reason: e.at.reason, nextAt: Date.now() + e.at.next * 1000 } } : w));
        } else {
          log(e.line);
          const shown = e.shown;
          if (!shown) return;
          const stage = Math.max(wake()?.stage ?? 0, wakeStageOf(shown));
          const got = wake()?.grab;
          if (got && stage > 0) run.landed();
          if (got && stage > 0 && !got.stopping) notify(`抢到 ${wanted} 了`, `第 ${tries} 次分到，已开始计费，正在部署服务端。`);
          wake.update((w) => w && { ...w, line: shown, stage, grab: stage > 0 ? null : w.grab });
        }
      });
      stopWake = () => {
        stopped = true;
        wake.update((w) => w && w.grab && { ...w, grab: { ...w.grab, stopping: true } });
        run.cancel();
      };
      try {
        await run.done;
        // Connect before the wake is called done, so the window goes from the wake's last stage
        // to the connected server without showing "no instance" in between.
        if (serverURL()) await pollStatus(serverURL());
      } catch (e) {
        reason ||= shortError(e);
      }
      stopWake = () => {};
      const ended = stopped && !connected();
      batch(() => {
        if (reason && !ended) wakeFailure.set({ stage: wake()?.stage ?? 0, reason });
        wake.set(null);
      });
      if (ended) {
        // Only this very line says that nothing is left. Any other tells of a machine that may be
        // billing: one that could not be given back, or a try whose answer got lost.
        leftSomething = reason !== "已停止抢机器";
        if (leftSomething) notify("抢机器停了，但请看一眼账单", reason);
        else flash(`已停止抢 ${wanted}，共试了 ${tries} 次`);
      } else if (reason) {
        notify("唤醒失败", reason);
      }
      // Not waited for: another try pressed right away must not be taken for this one.
      void refreshAccount();
      void ensureKeeper();
    });

  /** Loads `id` on :8081, replacing whatever runs there (the server stops it first). */
  const loadModel = (id: string) => {
    const url = serverURL();
    if (!url || !connected() || switching()) return;
    flash(`${served() ? "正在切换到" : "正在加载"} ${modelName(id)}，下载并装载要几分钟`);
    switching.set({ id, at: Date.now() });
    now.set(Date.now());
    void once("装载模型", async () => {
      try {
        const st = await call(url, "/api/load_model", { model_id: id, context_length: ctxK * 1024, hf_token: hfToken });
        lastModel.set(id);
        save({ selectedModelID: id });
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
      releasing.set(true); // before anything is waited for: quitting looks at it
      log("正在释放全部云端实例…");
      try {
        await endGrab();
        const url = serverURL();
        // Best effort: it lets the server say goodbye. stop_all is what ends the billing.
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
    batch(() => {
      setServerURL("", false);
      status.set(null);
      connected.set(false);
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
    const due = schedule(tick, !shown(), connected(), account().active);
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

  /** Starts polling. Called once, outside every window, so it goes on while only the tray shows. */
  const start = async () => {
    await reloadCatalog().catch((e: unknown) => log(`模型清单读不出来：${shortError(e)}`));
    void once("读取账本", readLedger);
    void ensureKeeper();
    void refreshAccount();
    void refreshAccess();
    if (serverURL()) void pollStatus(serverURL());
    setInterval(step, TICK);
    // The clocks of a shown window: connected, the idle countdown and the uptime between polls;
    // waking or loading, the time it has taken. Nothing else runs on it.
    setInterval(() => {
      if (shown() && (connected() || wake() || switching())) now.set(Date.now());
    }, 1000);
  };

  return {
    host,
    // settings
    serverURL, tsURL, mcpURL, mcpRoot, gpu, idleMinutes, theme, lastModel,
    // live state
    shown, now, page, catalog, connected, failures, status, live, account, ledger, access, keeperAlive, history,
    logs, serverLog, logsOpen, logsAlert, toasts, wake, wakeFailure, switching, releasing, discovering,
    mcpStarting, mcpError, ask, binding, skipSignIn, authBusy, updateTag,
    // derived
    served, loadingModel, inferring, busy, idleRemaining, uptime, billingLive, officialRate, rate, balance, pending, signingIn,
    modelById, modelName,
    // actions
    start, dropToast, startBinding, submitAuthCode, logout, refreshAccount, discover, startWake: () => startWake(), loadModel, release, startMcp,
    setServerURL: (url: string) => setServerURL(url, true),
    /** What loading another model costs: what stops, and how long it takes. */
    switchCost,
    askSwitch: (id: string) =>
      ask.set({ title: `${served() ? "切换到" : "加载"} ${modelName(id)}？`, body: switchCost(), yes: served() ? "切换" : "加载", run: () => loadModel(id) }),
    askRelease: () =>
      ask.set({ title: "释放全部 Colab 实例？", body: "会立即停止扣费；云端的模型、网页对话、Magpie 和 MCP 都会断开。", yes: "释放", danger: true, run: () => void release() }),
    askLogout: () =>
      ask.set({ title: "退出 Google 账号？", body: "退出后查不到账本、也不能唤醒或释放实例；已在运行的实例会继续计费。", yes: "确认退出", danger: true, run: () => void logout() }),
    startGrab: () => startWake(true),
    stopGrab: () => stopWake(),
    /** Quits at once when nothing is under way. The runtime ends its processes with the app, so a
     * release is seen through, a grab is stopped first, and a deployment is asked about. It stays
     * when a machine is left billing: with the app gone nobody would say so. */
    async quit(quit: () => void) {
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
      if (!wake()) return quit();
      shown.set(true);
      ask.set({ title: "唤醒还没完成，仍要退出？", body: "退出会中断唤醒。已经申请到的 GPU 可能留在账号下继续计费，要重新打开 Colab-yoga 才能释放。", yes: "仍要退出", danger: true, run: quit });
    },
    touch: () => control("续时", "/api/touch", {}, "续时失败", () => flash("已续时：闲置倒计时重新开始")),
    unload: (id: string) => control("卸载", "/api/unload_model", { model_id: id }, "卸载失败", () => flash(`已卸载 ${modelName(id)}`)),
    setIdle(minutes: number) {
      idleMinutes.set(minutes);
      save({ idleTimeoutMinutes: minutes });
      return control("自动释放", "/api/config_idle", { idle_timeout_minutes: minutes }, "改自动释放时间失败");
    },
    setGpu(g: Gpu) {
      gpu.set(g);
      save({ wakeGPUChoiceV2: g });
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
        if (!serverLog().length) serverLog.set(server); // else the next poll already brought them back
      }));
    },
    /** The tray's one-time hint that closing the window leaves the app running. */
    async trayHint() {
      if (num(await loadSettings(), "consoleTrayHintShown") > 0) return;
      save({ consoleTrayHintShown: 1 });
      host.notify("Colab-yoga 还在托盘里", "关窗口不影响 GPU：后台保活照常运行，快自动释放时会提醒你。点托盘图标重新打开，右键可退出。");
    },
  };
}
