// A stand-in for everything the console reaches outside itself: a Colab account, a server on a
// VM, the bridge and the files they leave. It answers as they do, on the app's own clock, so a
// test (or a recording) plays a whole session in no time. Every name in it is made up.

import type { Reply } from "../src/core/access";
import type { BridgeCommand, Host } from "../src/core/host";
import type { Json } from "../src/core/json";
import { pathsFor } from "../src/core/paths";

export interface Scene {
  loggedIn: boolean;
  /** A runtime is assigned and bills. */
  active: boolean;
  /** Its server answers the console. */
  server: boolean;
  /** The alias llama-server runs. */
  serving: string | null;
  runners: boolean;
  mcp: boolean;
  /** What the runners' LOCAL_MCP_IP gives the server: whether it forwards the MCP here. */
  forwards: boolean;
  wakeError: string | null;
  /** How many tries of a grab Colab refuses. */
  refusals: number;
  /** What the bridge says last when a grab is stopped. */
  stopLine: string;
  mcpError: string;
  slotsBusy: number;
  idleRemaining: number;
  updateTag: string;
  settings: Json;
}

const MODELS = {
  "atlas-32b": { slug: "atlas-32b", alias: "atlas-32b-q6", name: "Atlas 32B", tags: ["对话", "工具调用"], files: [{ size: 27.4e9 }], code: 'SERVICE_FQDN = "llm.example.ts.net"' },
  "birch-70b": { slug: "birch-70b", alias: "birch-70b-q5", name: "Birch 70B", tags: ["长文", "推理"], files: [{ size: 26e9 }, { size: 24.1e9 }], code: "" },
  "cedar-14b": { slug: "cedar-14b", alias: "cedar-14b-q8", name: "Cedar 14B", tags: ["代码"], files: [{ size: 15.2e9 }], code: "" },
};

const base: Scene = {
  loggedIn: true, active: false, server: false, serving: null, runners: true, mcp: false, forwards: false,
  wakeError: null, refusals: 3, stopLine: "已停止抢机器", mcpError: "", slotsBusy: 0, idleRemaining: 1500, updateTag: "", settings: {},
};

export const scenes = {
  signedOut: { ...base, loggedIn: false },
  none: base,
  empty: { ...base, active: true, server: true },
  serving: { ...base, active: true, server: true, serving: "atlas-32b-q6", mcp: true, forwards: true, slotsBusy: 1, updateTag: "v9.0.0" },
  urgent: { ...base, active: true, server: true, serving: "atlas-32b-q6", idleRemaining: 200 },
  lost: { ...base, active: true },
  wakeFails: { ...base, wakeError: "Colab 暂时没有可用的 G4，请稍后再试" },
  scarce: { ...base, wakeError: "Colab 暂时没有可用的 G4，请稍后再试", refusals: 1000 },
  mcpTaken: { ...base, mcpError: "端口 3426 被其他程序占用" },
  noRunners: { ...base, active: true, server: true, runners: false },
} satisfies Record<string, Scene>;

export type SceneName = keyof typeof scenes;

const URL = "https://demo.gradio.live";
const wait = (ms: number) => new Promise<void>((r) => setTimeout(r, ms));

export interface Calls {
  bridge: string[];
  posts: { path: string; body: Json }[];
  opened: string[];
  copied: string[];
  notified: string[];
}

export function fakeHost(name: SceneName): { host: Host; scene: Scene; files: Map<string, string>; calls: Calls } {
  const scene: Scene = { ...scenes[name] };
  const calls: Calls = { bridge: [], posts: [], opened: [], copied: [], notified: [] };
  const paths = pathsFor("C:/local", "C:/app", {});
  const files = new Map<string, string>([
    [paths.settings, JSON.stringify({ selectedModelID: "atlas-32b", unknownKey: "kept", ...(scene.server ? { colabServerURL: URL } : {}), ...scene.settings })],
    [paths.token, JSON.stringify({ token: "t-1" })],
  ]);
  if (scene.runners) files.set(paths.runners[1]!, JSON.stringify(MODELS));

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
    files.set(paths.keeper, JSON.stringify({ pid: 1, beats: 9, exit_reason: "" }));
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
    return {
      gpu_name: "NVIDIA RTX PRO 6000 Blackwell Server Edition",
      vram_used_gb: vram, vram_total_gb: 95.6,
      ram_used_gb: 21 + wave(5, 4) + (loading ? 14 : 0), ram_total_gb: 176,
      disk_used_gb: 64 + (loading && downloading ? progress * 27 : 27), disk_total_gb: 235,
      uptime_seconds: (now - bootedAt) / 1000, cu_burn_rate_per_hour: rate,
      idle_timeout_minutes: idleMinutes,
      idle_remaining_seconds: Math.max(0, scene.idleRemaining - (now - idleFrom) / 1000),
      is_downloading: downloading, is_loading_vram: vramLoading, task_progress: progress, task_message: message,
      console_lines: ["INFO  服务端已启动 :7860", "INFO  llama-server :8081 健康检查通过"],
      llm_server: {
        online: !!scene.serving, alias: scene.serving ?? "", model_id: Object.values(MODELS).find((m) => m.alias === scene.serving)?.slug ?? "",
        slots_total: 4, slots_busy: scene.serving ? scene.slotsBusy : 0, n_ctx_per_slot: 262144, last_active_age_s: 12,
        mcp_bridge: { configured: scene.forwards, listening: scene.forwards, reachable: scene.forwards ? scene.mcp : null },
      },
    };
  };

  const account = (): Json => ({
    ok: true, logged_in: scene.loggedIn, email: scene.loggedIn ? "someone@example.com" : "",
    paid_balance: 1284.6, burn_rate_hourly: scene.active ? rate : 0, active_assignments: scene.active ? 1 : 0,
    sessions: scene.active ? [{ endpoint: "gpu-g4-s-asso1c0-3i88", accelerator: "G4" }] : [],
  });

  const answers: Record<Exclude<BridgeCommand, "wake">, (args: string[]) => Json> = {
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
      Object.assign(scene, { active: false, server: false, serving: null });
      return { ok: true, active_assignments: 0, burn_rate_hourly: 0, paid_balance: 1276.8 };
    },
    discover_url: () => ({ ok: true, active_assignments: scene.active ? 1 : 0, url: scene.server ? URL : "", app_alive: scene.server }),
    keeper_start: () => {
      writeLedger();
      return { ok: true, state: "started" };
    },
    mcp_start: () => {
      if (scene.mcpError) return { ok: false, state: "failed", error: scene.mcpError };
      scene.mcp = true;
      return { ok: true, state: "started", error: "" };
    },
    probe: () => ({ ok: true, results: [] }),
  };

  const get = (url: string): Reply => {
    const ok = (body: unknown): Reply => ({ status: 200, body: JSON.stringify(body) });
    if (url.startsWith("http://127.0.0.1:3426")) return scene.mcp ? ok({ ok: true, server: "local_mcp" }) : { error: "拒绝连接" };
    if (!scene.serving) return { error: "超时" };
    if (url.endsWith("/v1/models")) return ok({ data: [{ id: scene.serving, meta: { n_ctx: 262144 } }] });
    if (url.endsWith("/slots")) return ok(Array.from({ length: 4 }, (_, i) => ({ is_processing: i < scene.slotsBusy })));
    return ok({ status: "ok" });
  };

  const host: Host = {
    os: "windows",
    paths,
    defaultMcpRoot: "C:\\Users\\someone\\Documents",
    version: "0.7.0",
    readFile: async (path) => {
      const text = files.get(path);
      return text === undefined ? null : { text, modifiedAt: Date.now() };
    },
    writeFile: async (path, text) => void files.set(path, text),
    fileStamp: async (path) => {
      const text = files.get(path);
      return text === undefined ? null : `${path}|${text}`;
    },
    async request(url, init) {
      await wait(60);
      if (!scene.server || !url.startsWith(URL)) throw new Error("connection refused");
      if (init.token !== "t-1") return { status: 401, json: {} };
      const path = url.slice(URL.length);
      if (init.method === "POST") {
        calls.posts.push({ path, body: init.body ?? {} });
        if (path === "/api/touch") idleFrom = Date.now();
        if (path === "/api/config_idle") idleMinutes = Number(init.body!.idle_timeout_minutes);
        if (path === "/api/unload_model") scene.serving = null;
        if (path === "/api/load_model") {
          const m = Object.values(MODELS).find((e) => e.slug === init.body!.model_id)!;
          scene.serving = null;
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
      await wait(command === "stop_all" ? 1500 : 200);
      return answers[command as Exclude<BridgeCommand, "wake">](args);
    },
    wake(gpu, grab, onLine) {
      calls.bridge.push(`wake --gpu ${gpu}${grab ? " --grab --stdin-cancel" : ""}`);
      let cancelled = false;
      const run = async () => {
        await wait(500);
        onLine("WAKE_LOG: 🔍 检查账号下已有的实例...");
        await wait(900);
        for (let n = 1; grab && n <= scene.refusals; n++) {
          onLine(`WAKE_GRAB: ${JSON.stringify({ attempt: n, waited_s: n * 2, next_s: 2, reason: "没有可用的后端（503）" })}`);
          for (let ms = 0; ms < 2000 && !cancelled; ms += 100) await wait(100);
          if (cancelled) {
            onLine(`WAKE_ERROR: ${scene.stopLine}`);
            throw new Error("bridge exited with 1");
          }
        }
        const lines: [number, string][] = [
          [0, `WAKE_LOG: 🚀 申请分配 ${gpu} 云端虚拟机...`],
          [1600, `WAKE_LOG: ✅ 成功分配 ${gpu} 云端虚拟机！正在等待容器内核就绪...`],
          [1800, "WAKE_LOG: 🔌 连接内核，检查连通性..."],
          [1700, "WAKE_LOG: 📦 上传 colab_yoga_server.py 与模型清单..."],
          [1600, "WAKE_LOG: 🔑 下发控制接口令牌..."],
        ];
        for (const [ms, line] of scene.wakeError ? lines.slice(0, 1) : lines) {
          await wait(ms);
          onLine(line);
        }
        await wait(1200);
        if (scene.wakeError) {
          onLine(`WAKE_ERROR: ${scene.wakeError}`);
          throw new Error("bridge exited with 1");
        }
        Object.assign(scene, { active: true, server: true });
        bootedAt = Date.now();
        idleFrom = Date.now();
        onLine(`WAKE_URL: ${URL}`);
        await wait(700);
      };
      return { done: run(), cancel: () => (cancelled = true), landed: () => {} };
    },
    magpie: async () => ({ installed: true, providerId: "colab", providerName: "Colab", off: false, gatewayUp: true, models: Object.values(MODELS).map((m) => m.alias) }),
    notify: (title, body) => void calls.notified.push(`${title}：${body}`),
    openUrl: (url) => void calls.opened.push(url),
    openFolder: (path) => void calls.opened.push(path),
    copy: (text) => void calls.copied.push(text),
  };
  return { host, scene, files, calls };
}
