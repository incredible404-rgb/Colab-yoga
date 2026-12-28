// A stand-in for everything the console reaches outside itself: a Colab account, a server on a
// VM, the bridge and the files they leave. It answers as they do, on the app's own clock, so a
// test (or a recording) plays a whole session in no time. Every name in it is made up.

import { LOCAL_URL, type Reply } from "../src/core/access";
import type { BridgeCommand, Host } from "../src/core/host";
import type { Json } from "../src/core/json";
import { sha256Hex16 } from "../src/core/models";
import { pathsFor } from "../src/core/paths";

export interface FakeModelEntry {
  slug: string;
  alias: string;
  name: string;
  engine?: string;
  tags?: string[];
  note?: string;
  base?: string;
  added?: boolean;
  files?: { size: number }[];
  code?: string;
}

export interface Scene {
  loggedIn: boolean;
  /** A runtime is assigned and bills. */
  active: boolean;
  /** Its server answers the console. */
  server: boolean;
  /** The alias the inference server runs. */
  serving: string | null;
  runners: boolean;
  models?: Record<string, FakeModelEntry>;
  mcp: boolean;
  /** What the runners' LOCAL_MCP_IP gives the server: whether it forwards the MCP here. */
  forwards: boolean;
  wakeError: string | null;
  /** How many tries of a grab Colab refuses. */
  refusals: number;
  /** What the bridge says last when a grab is stopped. */
  stopLine: string;
  mcpError: string;
  /** Why the local address does not answer, "" when it does. */
  localProblem?: string;
  /** The server refuses a control call with this. */
  controlError?: string;
  /** stop_all's answer, in place of one that went through. */
  releaseAnswer?: Json;
  /** The agents installed on this PC. */
  agents?: string[];
  slotsBusy: number;
  idleRemaining: number;
  updateTag: string;
  settings: Json;
  /** Raw credit lots returned by auth_status (Unix seconds). */
  credits?: Json[];
  /** Initial keep.json document. */
  keepDoc?: Json;
  /** Initial reminders.json document. */
  remindersDoc?: Json;
  /** Server version reported by /api/status (defaults to SERVER). */
  serverVersion?: string;
  /** Local server/colab_yoga_server.py SERVER_VERSION (defaults to SERVER). */
  localServerVersion?: string;
  /** Simulate an older server with a stale runners_sha. */
  serverRunnersSha?: string;
  /** Simulate Strata /health reporting loaded:false. */
  strataUnloaded?: boolean;
  /** Simulate older colab-gpu-llm-service without model removal support. */
  outdatedHelper?: boolean;
  /** Initially removed built-in models returned by model_list. */
  removed?: { slug: string; name: string }[];
  /** F1: /api/status `use` counters (busy/loading/idle seconds). Omit for pre-1.0 server. */
  use?: { busy_s: number; loading_s: number; idle_s: number };
  /** F3: explicit /api/status llm_server.state ("off"|"starting"|"ready"|"stuck"). */
  llmState?: "off" | "starting" | "ready" | "stuck";
  /** F2: initial history.json contents (object or raw string for corrupt-file tests). */
  historyDoc?: Json | string;
  /** F5: initial ledger.json contents even when server is offline (startup cached balance). */
  initialLedger?: Json;
  /** F5: simulate auth_status failure message. */
  authError?: string;
  /** F5: optional artificial delay for auth_status in ms. */
  authDelayMs?: number;
  /** 1.0 server: simulate HTTP 409 message on POST /api/load_model while a prior model is stopping. */
  loadConflictMessage?: string;
}

const SERVER = "1.5.1";

const MODELS: Record<string, FakeModelEntry> = {
  "atlas-32b": { slug: "atlas-32b", alias: "atlas-32b-q6", name: "Atlas 32B", tags: ["对话", "工具调用"], files: [{ size: 27.4e9 }], code: 'SERVICE_FQDN = "llm.example.ts.net"' },
  "birch-70b": { slug: "birch-70b", alias: "birch-70b-q5", name: "Birch 70B", tags: ["长文", "推理"], files: [{ size: 26e9 }, { size: 24.1e9 }], code: "" },
  "cedar-14b": { slug: "cedar-14b", alias: "cedar-14b-q8", name: "Cedar 14B", tags: ["代码"], files: [{ size: 15.2e9 }], code: "" },
};

const GROUPED_MODELS: Record<string, FakeModelEntry> = {
  "atlas-32b-q8": { slug: "atlas-32b-q8", alias: "atlas-32b-q8", engine: "llamacpp", base: "Atlas/Atlas-32B-Base", name: "Atlas-32B Q8_0", tags: ["Q8_0", "对话", "工具调用"], files: [{ size: 34.4e9 }], code: 'SERVICE_FQDN = "llm.example.ts.net"' },
  "atlas-32b-q4": { slug: "atlas-32b-q4", alias: "atlas-32b-q4", engine: "llamacpp", base: "Atlas/Atlas-32B-Base", name: "Atlas-32B (Q4_K_M)", tags: ["轻量", "长文"], files: [{ size: 19.8e9 }], code: "" },
  "atlas-32b-strata": { slug: "atlas-32b-strata", alias: "atlas-32b-strata", engine: "strata", base: "Atlas/Atlas-32B-Base", name: "Atlas-32B · Strata", tags: ["Strata", "高吞吐"], files: [{ size: 31.0e9 }], code: "" },
  "birch-70b": { slug: "birch-70b", alias: "birch-70b-q5", engine: "llamacpp", base: "Birch/Birch-70B", name: "Birch-70B Q5", tags: ["推理", "长文"], files: [{ size: 26e9 }, { size: 24.1e9 }], code: "" },
  "cedar-14b": { slug: "cedar-14b", alias: "cedar-14b-q8", engine: "llamacpp", base: "", name: "Cedar 14B", tags: ["代码"], files: [{ size: 15.2e9 }], code: "", added: true },
};

const base: Scene = {
  loggedIn: true, active: false, server: false, serving: null, runners: true, mcp: false, forwards: false,
  wakeError: null, refusals: 3, stopLine: "已停止抢机器", mcpError: "", slotsBusy: 0, idleRemaining: 1500, updateTag: "", settings: {},
};

const DEMO_NOW_S = Math.floor(new Date("2026-01-01T12:00:00Z").getTime() / 1000);
const DAY_S = 86400;

const DEMO_HISTORY_7D: Json = {
  v: 1,
  since: DEMO_NOW_S - 10 * DAY_S,
  sessions: [
    { start: DEMO_NOW_S - 6 * DAY_S - 7200, end: DEMO_NOW_S - 6 * DAY_S, gpu: "G4", spent: 18.4, exact: true, why: "idle_release", use: { busy_s: 4200, loading_s: 900, idle_s: 2100 } },
    { start: DEMO_NOW_S - 5 * DAY_S - 5400, end: DEMO_NOW_S - 5 * DAY_S, gpu: "G4", spent: 14.2, exact: true, why: "released", use: { busy_s: 3600, loading_s: 600, idle_s: 1200 } },
    { start: DEMO_NOW_S - 3 * DAY_S - 9000, end: DEMO_NOW_S - 3 * DAY_S, gpu: "G4", spent: 22.8, exact: true, why: "until_release", use: { busy_s: 5200, loading_s: 1100, idle_s: 2700 } },
    { start: DEMO_NOW_S - 2 * DAY_S - 2760, end: DEMO_NOW_S - 2 * DAY_S, gpu: "G4", spent: 11.5, exact: false, why: "no_assignment", use: { busy_s: 1100, loading_s: 460, idle_s: 1200 } },
    { start: DEMO_NOW_S - 1 * DAY_S - 8580, end: DEMO_NOW_S - 1 * DAY_S, gpu: "G4", spent: 23.94, exact: true, why: "idle_release", use: { busy_s: 4200, loading_s: 900, idle_s: 3480 } },
  ],
};

export const scenes = {
  signedOut: { ...base, loggedIn: false },
  none: base,
  empty: { ...base, active: true, server: true },
  serving: { ...base, active: true, server: true, serving: "atlas-32b-q6", mcp: true, forwards: true, slotsBusy: 1, updateTag: "v9.0.0" },
  grouped: {
    ...base,
    active: true,
    server: true,
    models: GROUPED_MODELS,
    serving: "atlas-32b-strata",
    mcp: true,
    forwards: true,
    slotsBusy: 1,
    credits: [
      { amount: 500, left: 210.5, after: DEMO_NOW_S - 78 * DAY_S, seen: DEMO_NOW_S - 78 * DAY_S + 300, expires: DEMO_NOW_S + 12 * DAY_S },
      { amount: 1000, left: 1000, after: DEMO_NOW_S - 20 * DAY_S, seen: DEMO_NOW_S - 20 * DAY_S + 300, expires: DEMO_NOW_S + 70 * DAY_S },
    ],
    keepDoc: {
      machines: {
        "gpu-g4-s-asso1c0-3i88": { mode: "hold", cap_cu: 150, spent_before: 2, set_at: DEMO_NOW_S - 1800, since: DEMO_NOW_S - 2820 },
      },
      next: null,
    },
    settings: {
      selectedModelID: "atlas-32b-strata",
      pinnedGroups: ["atlas/atlas-32b-base"],
      pinnedModels: ["atlas-32b-strata"],
      hiddenModels: ["atlas-32b-q4"],
    },
    removed: [{ slug: "oak-9b", name: "Oak 9B" }],
  },
  reminder: {
    ...base,
    active: true,
    server: true,
    serving: "atlas-32b-q6",
    keepDoc: {
      machines: {
        "gpu-g4-s-asso1c0-3i88": { mode: "until", until: DEMO_NOW_S + 900, set_at: DEMO_NOW_S - 3600, since: DEMO_NOW_S - 3600 },
      },
      next: null,
    },
    remindersDoc: {
      endpoint: "gpu-g4-s-asso1c0-3i88",
      seq: 1,
      items: [{
        id: 1,
        at: DEMO_NOW_S - 60,
        endpoint: "gpu-g4-s-asso1c0-3i88",
        kind: "until",
        title: "GPU 将在约 10 分钟后释放",
        body: "已设好到点自动释放。还要继续用可以延长或改为一直留着。",
      }],
    },
  },
  urgent: { ...base, active: true, server: true, serving: "atlas-32b-q6", idleRemaining: 200 },
  lost: { ...base, active: true },
  wakeFails: { ...base, wakeError: "Colab 暂时没有可用的 G4，请稍后再试" },
  scarce: { ...base, wakeError: "Colab 暂时没有可用的 G4，请稍后再试", refusals: 1000 },
  mcpTaken: { ...base, mcpError: "端口 3426 被其他程序占用" },
  noRunners: { ...base, active: true, server: true, runners: false },
  billing10: {
    ...base,
    active: true,
    server: true,
    serving: "atlas-32b-q6",
    mcp: true,
    forwards: true,
    slotsBusy: 1,
    use: { busy_s: 1420, loading_s: 360, idle_s: 1090 },
    historyDoc: DEMO_HISTORY_7D,
    credits: [
      { amount: 500, left: 210.5, after: DEMO_NOW_S - 78 * DAY_S, seen: DEMO_NOW_S - 78 * DAY_S + 300, expires: DEMO_NOW_S + 12 * DAY_S },
      { amount: 1000, left: 1000, after: DEMO_NOW_S - 20 * DAY_S, seen: DEMO_NOW_S - 20 * DAY_S + 300, expires: DEMO_NOW_S + 70 * DAY_S },
    ],
  },
  idleHistory: {
    ...base,
    historyDoc: DEMO_HISTORY_7D,
  },
  stuck: {
    ...base,
    active: true,
    server: true,
    serving: "atlas-32b-q6",
    llmState: "stuck",
    use: { busy_s: 1200, loading_s: 300, idle_s: 1500 },
  },
  localTaken: { ...base, active: true, server: true, serving: "atlas-32b-q6", localProblem: "端口 3427 被其他程序占用。腾出端口后，Colab-yoga 会自动重试。" },
  releaseFails: { ...base, active: true, server: true, releaseAnswer: { ok: true, active_assignments: 1, burn_rate_hourly: 10.05 } },
  controlFails: { ...base, active: true, server: true, serving: "atlas-32b-q6", controlError: "云端忙" },
  agents: { ...base, active: true, server: true, serving: "atlas-32b-q6", agents: ["magpie", "claude", "codex"] },
  staleBalance: {
    ...base,
    authError: "网络超时",
    initialLedger: {
      balance: 1284.6,
      checked_ts: DEMO_NOW_S - 600,
      active: 0,
      official_rate: 0,
      poll_s: 15,
    },
  },
} satisfies Record<string, Scene>;

export type SceneName = keyof typeof scenes;

/** The machine's, which the console reaches through the local address. */
const URL = "https://7860-demo.colab.dev";
const wait = (ms: number) => new Promise<void>((r) => setTimeout(r, ms));

export interface Calls {
  bridge: string[];
  posts: { path: string; body: Json }[];
  opened: string[];
  copied: string[];
  notified: string[];
}

const clone = <T,>(v: T): T => JSON.parse(JSON.stringify(v)) as T;

export function fakeHost(name: SceneName): { host: Host; scene: Scene; files: Map<string, string>; calls: Calls } {
  const scene: Scene = { ...scenes[name] };
  const calls: Calls = { bridge: [], posts: [], opened: [], copied: [], notified: [] };
  const paths = pathsFor("C:/local", "C:/app", {});
  const modelsMap: Record<string, FakeModelEntry> = clone(scene.models ?? MODELS);
  const removedList: { slug: string; name: string }[] = clone(scene.removed ?? []);
  const files = new Map<string, string>([
    [paths.settings, JSON.stringify({ selectedModelID: "atlas-32b", unknownKey: "kept", ...(scene.server ? { colabServerURL: URL } : {}), ...scene.settings })],
    [paths.token, JSON.stringify({ token: "t-1" })],
  ]);
  const writeRunners = () => {
    const raw = JSON.stringify(modelsMap);
    files.set(paths.runners[1]!, raw);
    return sha256Hex16(raw);
  };
  let pushedSha = "";
  if (scene.runners) {
    const initSha = writeRunners();
    pushedSha = scene.serverRunnersSha ?? initSha;
  }
  const keepDoc: Json = scene.keepDoc ? clone(scene.keepDoc) : { machines: {}, next: null };
  files.set(paths.keep, JSON.stringify(keepDoc));
  if (scene.remindersDoc) files.set(paths.reminders, JSON.stringify(scene.remindersDoc));
  if (scene.historyDoc !== undefined) {
    files.set(paths.history, typeof scene.historyDoc === "string" ? scene.historyDoc : JSON.stringify(scene.historyDoc));
  }
  if (scene.initialLedger) files.set(paths.ledger, JSON.stringify(scene.initialLedger));

  const startedAt = Date.now() - (scene.server ? 47 * 60_000 : 0);
  let bootedAt = startedAt;
  let idleFrom = Date.now();
  let idleMinutes = 30;
  let loading: { alias: string; id: string; at: number } | null = null;
  let polls = 0;

  const rate = 10.05;
  const writeLedger = () => {
    const now = Date.now();
    const start = bootedAt - 30_000;
    const settled = Math.floor((now - bootedAt) / 300_000);
    const points = Array.from({ length: settled }, (_, i) => [(bootedAt + (i + 1) * 300_000) / 1000, 1284.6 - ((i + 1) * rate) / 12]);
    files.set(paths.ledger, JSON.stringify({
      balance: 1284.6 - (settled * rate) / 12, checked_ts: now / 1000, active: 1, official_rate: rate, poll_s: 15,
      session: { start_balance: 1284.6, start_ts: start / 1000, exact: true, points },
    }));
    files.set(paths.keeper, JSON.stringify({ pid: 1, rev: 3, endpoint: "gpu-g4-s-asso1c0-3i88", beats: 9, exit_reason: "" }));
  };
  if (scene.server) writeLedger();

  const status = (): Json => {
    polls++;
    writeLedger();
    const now = Date.now();
    let [downloading, vramLoading, progress, message] = [false, false, 0, ""];
    if (loading) {
      const t = (now - loading.at) / 1000;
      if (t < 9) [downloading, progress, message] = [true, t / 9, `正在下载权重 ${Math.min(99, (t / 9) * 100).toFixed(0)}% · 1.9 GB/s`];
      else if (t < 14) [vramLoading, progress, message] = [true, (t - 9) / 5, "正在装入显存"];
      else {
        scene.serving = loading.alias;
        loading = null;
        idleFrom = now;
      }
    }
    const wave = (period: number, by: number) => Math.sin(polls / period) * by;
    const vram = loading && vramLoading ? 4 + progress * 38 : scene.serving ? 43.6 + wave(3, 1.6) : 0.6;
    const llmState = scene.llmState ?? (loading ? "starting" : scene.serving ? "ready" : "off");
    const online = scene.llmState ? scene.llmState === "ready" : !!scene.serving;
    const modelId = Object.values(modelsMap).find((m) => m.alias === scene.serving)?.slug ?? (loading?.id ?? "");
    return {
      server_version: scene.serverVersion ?? SERVER,
      runners_sha: pushedSha,
      gpu_name: "NVIDIA RTX PRO 6000 Blackwell Server Edition",
      vram_used_gb: vram, vram_total_gb: 95.6,
      ram_used_gb: 21 + wave(5, 4) + (loading ? 14 : 0), ram_total_gb: 176,
      disk_used_gb: 64 + (loading && downloading ? progress * 27 : 27), disk_total_gb: 235,
      uptime_seconds: (now - bootedAt) / 1000, cu_burn_rate_per_hour: rate,
      idle_timeout_minutes: idleMinutes,
      idle_remaining_seconds: Math.max(0, scene.idleRemaining - (now - idleFrom) / 1000),
      ...(loading ? { loading_model_id: loading.id } : {}),
      is_downloading: downloading, is_loading_vram: vramLoading, task_progress: progress, task_message: message,
      console_lines: ["INFO  服务端已启动 :7860", "INFO  推理服务 :8081 健康检查通过"],
      ...(scene.use ? { use: scene.use } : {}),
      llm_server: {
        online,
        state: llmState,
        alias: online ? (scene.serving ?? "") : "",
        model_id: modelId,
        slots_total: 4, slots_busy: online ? scene.slotsBusy : 0, n_ctx_per_slot: 262144, last_active_age_s: 12,
        mcp_bridge: { configured: scene.forwards, listening: scene.forwards, reachable: scene.forwards ? scene.mcp : null },
      },
    };
  };

  const account = (): Json =>
    scene.authError
      ? { ok: false, error: scene.authError }
      : {
          ok: true, logged_in: scene.loggedIn, email: scene.loggedIn ? "someone@example.com" : "",
          paid_balance: 1284.6, burn_rate_hourly: scene.active ? rate : 0, active_assignments: scene.active ? 1 : 0,
          sessions: scene.active ? [{ endpoint: "gpu-g4-s-asso1c0-3i88", accelerator: "G4" }] : [],
          credits: scene.credits ?? [],
        };

  const linked = new Set<string>();

  /** The bridge's worker: it says who it is, writes a line at a time and ends, whoever watches. */
  const startWorker = (kind: string, args: string[]): Json => {
    const [gpu, load] = ["--gpu", "--load"].map((name) => args[args.indexOf(name) + 1]!);
    const id = `run-${calls.bridge.length}`;
    const who = { id, kind, pid: 1, started: Date.now() / 1000, gpu };
    const say = (line: string) => void files.set(paths.workerLog, `${files.get(paths.workerLog)}${(Date.now() / 1000).toFixed(1)}\t${line}\n`);
    files.set(paths.worker, JSON.stringify(who));
    files.set(paths.workerLog, "");
    files.delete(paths.workerStop);
    void runWake(gpu!, kind, args.includes("--load") ? load : undefined, say).then((exit) =>
      files.set(paths.worker, JSON.stringify({ ...who, ended: Date.now() / 1000, exit })));
    return { ok: true, id, gpu };
  };
  const runWake = async (gpu: string, kind: string, load: string | undefined, say: (line: string) => void): Promise<number> => {
    await wait(300);
    say("WAKE_LOG: 🔍 检查账号下已有的实例...");
    await wait(900);
    for (let n = 1; kind === "grab" && n <= scene.refusals; n++) {
      say(`WAKE_GRAB: ${JSON.stringify({ attempt: n, waited_s: n * 2, next_s: 2, reason: "没有可用的后端（503）" })}`);
      for (let ms = 0; ms < 2000 && !files.has(paths.workerStop); ms += 100) await wait(100);
      if (files.has(paths.workerStop)) {
        say(`WAKE_ERROR: ${scene.stopLine}`);
        return 1;
      }
    }
    const lines: [number, string][] = [
      [0, `WAKE_LOG: 🚀 申请分配 ${gpu} 云端虚拟机...`],
      [1600, `WAKE_LOG: ✅ 成功分配 ${gpu} 云端虚拟机！正在等待容器内核就绪...`],
      [0, `WAKE_MACHINE: ${JSON.stringify({ endpoint: "gpu-g4-s-asso1c0-3i88", accel: gpu })}`],
      [1800, "WAKE_LOG: 🔌 连接内核，检查连通性..."],
      [1700, "WAKE_LOG: 📦 上传 colab_yoga_server.py 与模型清单..."],
      [1600, "WAKE_LOG: 🔑 下发控制接口令牌..."],
    ];
    for (const [ms, line] of scene.wakeError ? lines.slice(0, 1) : lines) {
      await wait(ms);
      say(line);
      if (line.startsWith("WAKE_MACHINE:")) scene.active = true;
    }
    await wait(1200);
    if (scene.wakeError) {
      say(`WAKE_ERROR: ${scene.wakeError}`);
      return 1;
    }
    Object.assign(scene, { active: true, server: true });
    bootedAt = Date.now();
    idleFrom = Date.now();
    if (load && modelsMap[load]) {
      const m = modelsMap[load]!;
      scene.serving = null;
      loading = { id: m.slug, alias: m.alias, at: Date.now() };
    }
    say(`WAKE_URL: ${URL}`);
    await wait(700);
    return 0;
  };

  const argVal = (args: string[], prefix: string) => args.find((a) => a.startsWith(prefix))?.slice(prefix.length) ?? "";

  const answers: Record<BridgeCommand, (args: string[]) => Json> = {
    auth_status: account,
    auth_url: () => ({ auth_url: "https://accounts.example.com/auth" }),
    auth_code: ([code]) => {
      if (code !== "4/good-code") return { ok: false, error: "授权码无效" };
      scene.loggedIn = true;
      return { ok: true };
    },
    auth_logout: () => {
      scene.loggedIn = false;
      return { ok: true };
    },
    stop_all: () => {
      if (scene.releaseAnswer) return scene.releaseAnswer;
      Object.assign(scene, { active: false, server: false, serving: null });
      return { ok: true, active_assignments: 0, burn_rate_hourly: 0, paid_balance: 1276.8 };
    },
    discover_url: () => ({ ok: true, active_assignments: scene.active ? 1 : 0, url: scene.server ? URL : "", app_alive: scene.server }),
    keeper_start: () => {
      writeLedger();
      return { ok: true, state: "started" };
    },
    keeper_guard: () => {
      writeLedger();
      return { ok: true, keeper: "running" };
    },
    keep: (args) => {
      const mode = args[0] ?? "idle";
      const ep = argVal(args, "--endpoint=");
      const choice: Json = { mode, set_at: Math.floor(Date.now() / 1000) };
      if (mode === "idle") choice.minutes = Number(argVal(args, "--minutes=") || 30);
      if (mode === "until") choice.until = Number(argVal(args, "--until=") || 0);
      if (mode === "hold") {
        const cap = Number(argVal(args, "--cap=") || 0);
        if (cap > 0) choice.cap_cu = cap;
      }
      const machines = (keepDoc.machines as Record<string, Json>) ?? {};
      if (ep) machines[ep] = choice;
      else keepDoc.next = choice;
      keepDoc.machines = machines;
      files.set(paths.keep, JSON.stringify(keepDoc));
      return { ok: true, endpoint: ep, choice };
    },
    credits: (args) => {
      const lots: Json[] = [];
      for (const a of args) {
        if (!a.startsWith("--lot=")) continue;
        const [dt, cuStr] = a.slice(6).split("=");
        const t = Math.floor(new Date(dt ?? "").getTime() / 1000);
        const cu = Number(cuStr ?? 0);
        if (Number.isFinite(t) && cu > 0) {
          lots.push({ amount: cu, left: cu, after: t, seen: t, expires: t + 90 * DAY_S });
        }
      }
      scene.credits = lots;
      return { ok: true, paid_balance: 1284.6, credits: lots };
    },
    push_runners: () => {
      const raw = files.get(paths.runners[1]!) ?? "";
      if (!raw) return { ok: false, error: "本机还没有模型清单。" };
      if (!scene.active) return { ok: true, state: "idle" };
      pushedSha = sha256Hex16(raw);
      return { ok: true, state: "sent", runners_sha: pushedSha };
    },
    model_init: () => ({ ok: true, state: scene.runners ? "current" : "own" }),
    model_inspect: (args) => {
      const link = args.at(-1) ?? "";
      if (link.includes("notfound")) return { ok: false, error: "找不到这个仓库。" };
      if (link.includes("base-only")) {
        return {
          ok: false,
          error: "这个仓库只有原版权重，没有 GGUF 文件。下面有别人转好的版本：",
          suggestions: [{ repo: "Community/Delta-24B-GGUF", downloads: 12800 }],
        };
      }
      return {
        ok: true,
        repo: link.replace(/^https?:\/\/huggingface\.co\//, ""),
        recommended: "q8_0",
        choices: [
          { id: "q4_k_m", quant: "Q4_K_M", why: "", size_gb: 15.6, need_gb: 24.0, fits: true, context: 262144 },
          { id: "q8_0", quant: "Q8_0", why: "", size_gb: 26.2, need_gb: 38.0, fits: true, context: 262144 },
          { id: "bf16", quant: "BF16", why: "需要约 108 GB 显存，超过 G4 的 96 GB", size_gb: 52.0, need_gb: 108.0, fits: false, context: 262144 },
        ],
      };
    },
    model_add: (args) => {
      const choice = argVal(args, "--choice=") || "q8_0";
      const slug = `delta-24b-${choice}`;
      const name = `Delta-24B ${choice.toUpperCase()}`;
      modelsMap[slug] = {
        slug, alias: slug, name, engine: "llamacpp", base: "Community/Delta-24B",
        tags: [choice.toUpperCase()], files: [{ size: 26.2e9 }], added: true, code: "",
      };
      writeRunners();
      return { ok: true, slug, name, alias: slug };
    },
    model_remove: (args) => {
      const slug = args.at(-1) ?? "";
      const entry = modelsMap[slug];
      if (!entry) return { ok: false, error: "清单里没有这个模型" };
      delete modelsMap[slug];
      if (!entry.added && !removedList.some((r) => r.slug === slug)) removedList.push({ slug, name: entry.name });
      writeRunners();
      return { ok: true, slug, name: entry.name };
    },
    model_restore: (args) => {
      const slug = args.at(-1) ?? "";
      const idx = removedList.findIndex((r) => r.slug === slug);
      const item = idx >= 0 ? removedList.splice(idx, 1)[0]! : { slug, name: slug };
      modelsMap[slug] = { slug, alias: slug, name: item.name, engine: "llamacpp", tags: ["恢复"], files: [{ size: 12e9 }], code: "" };
      writeRunners();
      return { ok: true, slug, name: item.name };
    },
    model_list: () => {
      if (scene.outdatedHelper) return { ok: false, state: "outdated", error: "helper is too old" };
      return { ok: true, removed: [...removedList] };
    },
    mcp_start: () => {
      if (scene.mcpError) return { ok: false, state: "failed", error: scene.mcpError };
      scene.mcp = true;
      return { ok: true, state: "started", error: "" };
    },
    mcp_stop: () => {
      scene.mcp = false;
      return { ok: true, state: "stopped", error: "" };
    },
    mcp_folder: () => ({ ok: true, state: "saved", error: "" }),
    local_start: () => ({ ok: true, port: 1, key: "k", problem: scene.localProblem ?? "" }),
    agents: ([action, id]) => {
      if (action === "refresh") return { ok: true, refreshed: true };
      if (action === "add") linked.add(id!);
      if (action === "remove") linked.delete(id!);
      const link = (a: string) => ({
        id: a, agent: { magpie: "Magpie", claude: "Claude Code", codex: "Codex" }[a], state: linked.has(a) ? "added" : "not_added", problem: "", runs: `${a} …`,
      });
      return action === "look" ? { ok: true, links: (scene.agents ?? []).map(link) } : { ok: true, link: link(id!) };
    },
    grab_status: () => ({ alive: true }),
    grab_start: (args) => startWorker("grab", args),
    wake_start: (args) => startWorker(args.some((a) => a.length > "--expect-endpoint=".length && a.startsWith("--expect-endpoint=")) ? "redeploy" : "wake", args),
    probe: () => ({ ok: true, results: [] }),
  };

  const get = (url: string): Reply => {
    const ok = (body: unknown): Reply => ({ status: 200, body: JSON.stringify(body) });
    if (url.startsWith("http://127.0.0.1:3426")) return scene.mcp ? ok({ ok: true, server: "local_mcp" }) : { error: "拒绝连接" };
    if (url.startsWith(LOCAL_URL) && !scene.server) return { status: 503, body: "{}" };
    if (scene.strataUnloaded && url.endsWith("/health")) return ok({ status: "ok", loaded: false });
    if (!scene.serving) return { error: "超时" };
    if (url.endsWith("/v1/models")) return ok({ data: [{ id: scene.serving, meta: { n_ctx: 262144 } }] });
    if (url.endsWith("/slots")) return ok(Array.from({ length: 4 }, (_, i) => ({ is_processing: i < scene.slotsBusy })));
    return ok({ status: "ok" });
  };

  const host: Host = {
    os: "windows",
    paths,
    defaultMcpRoot: "C:\\Users\\someone\\Documents",
    version: "1.0.0",
    localServerVersion: scene.localServerVersion ?? SERVER,
    readFile: async (path) => {
      const text = files.get(path);
      return text === undefined ? null : { text, modifiedAt: Date.now() };
    },
    writeFile: async (path, text) => void files.set(path, text),
    fileStamp: async (path) => {
      const text = files.get(path);
      return text === undefined ? null : `${path}|${text}`;
    },
    request: async () => {
      throw new Error("connection refused");
    },
    async door(_, method, at, posted) {
      if (at === "/identity") return { status: 200, json: { problem: scene.localProblem ?? "" } };
      if (!at.startsWith("/server")) return { status: 200, json: {} };
      await wait(60);
      if (!scene.server) return { status: 502, json: { error: { message: "后端暂时没有应答，几秒后再试。" } } };
      const path = at.slice("/server".length);
      const init = { body: posted };
      if (method === "POST") {
        calls.posts.push({ path, body: posted ?? {} });
        if (scene.controlError && path !== "/api/disconnect") return { status: 409, json: { message: scene.controlError } };
        if (path === "/api/touch") idleFrom = Date.now();
        if (path === "/api/config_idle") idleMinutes = Number(init.body!.idle_timeout_minutes);
        if (path === "/api/unload_model") {
          scene.serving = null;
          loading = null;
          if (scene.llmState) scene.llmState = "off";
        }
        if (path === "/api/load_model") {
          if (scene.loadConflictMessage) {
            return { status: 409, json: { ok: false, message: scene.loadConflictMessage } };
          }
          const m = Object.values(modelsMap).find((e) => e.slug === init.body!.model_id)!;
          scene.serving = null;
          if (scene.llmState) scene.llmState = undefined;
          loading = { id: m.slug, alias: m.alias, at: Date.now() };
        }
        if (path === "/api/touch") scene.idleRemaining = 1800;
      }
      return { status: 200, json: status() };
    },
    getDirect: async (urls) => {
      await wait(40);
      return urls.map(get);
    },
    latestTag: async () => scene.updateTag,
    async bridge(command, args) {
      calls.bridge.push([command, ...args].join(" "));
      const delay = command === "stop_all" ? 1500 : command === "auth_status" && scene.authDelayMs ? scene.authDelayMs : 200;
      await wait(delay);
      return answers[command](args);
    },
    isFolder: async (path) => !path.includes("nowhere"),
    magpie: async () => ({ installed: true, plugin: false, providerId: "colab", providerName: "Colab", off: false, gatewayUp: true, models: Object.values(modelsMap).map((m) => m.alias) }),
    notify: (title, body) => void calls.notified.push(`${title}：${body}`),
    openUrl: (url) => void calls.opened.push(url),
    openFolder: (path) => void calls.opened.push(path),
    copy: (text) => void calls.copied.push(text),
  };
  return { host, scene, files, calls };
}
