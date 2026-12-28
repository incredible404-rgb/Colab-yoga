// What the access card says about each way in, and the one-word summary of the local MCP.

import { LOCAL_URL, magpieLists } from "./core/access";
import type { Console } from "./store";
import type { Tone } from "./ui/controls";

export interface WayIn {
  title: "网页对话" | "Agent" | "OpenAI 兼容 API" | "其他设备" | "模型用这台电脑";
  value: string;
  tone: Tone;
  note: string;
  /** The note shows while it works too. */
  always?: boolean;
  actions: { label: string; off?: string; run: () => void }[];
  /** The card's own fallback: it does the thing by hand when the normal route is down. */
  manual?: { label: string; busy: boolean; run: () => void };
}

type RouteState = "ok" | "warn" | "down" | "idle";
const tones: Record<RouteState, Tone> = { ok: "success", warn: "warning", down: "destructive", idle: "idle" };
export const OLD_SERVER = "后端是旧版，还不支持本机地址。在「连接」页点「重新部署后端」，模型不受影响。";

/** Whether the model is reached at `base`. A server's report names the model; only a probe of this
 * address can say a client here will reach it. A working tailnet never proves the local API works. */
export function routeState(c: Console, base: string): { state: RouteState; note: string } {
  const say = (state: RouteState, note = "") => ({ state, note });
  const local = base === "" || base === LOCAL_URL;
  const on = c.served();
  const { at, llama, tail } = c.access();
  const probe = local || llama.base === base ? llama : tail;
  if (c.releasing()) return say("idle", "正在释放实例。");
  if (local && c.localError()) return say("down", c.localError());
  if (c.wake()?.grab) return say("idle", "还没有实例。抢到并加载模型后可用。");
  if (c.loadingModel()) return say("idle", "正在装载模型，完成后会重新检测。");
  if (c.noRuntime()) return say("idle", "没有实例。唤醒并加载模型后可用。");
  if (c.wake() && !on) return say("idle", "正在唤醒，加载模型后可用。");
  if (local && !c.localWorks()) return say("down", OLD_SERVER);
  if (!c.connected() && (local || !on)) return say("down", "后端没连上，正在自动找回。");
  if (c.modelStuck()) return say("down", "模型没有反应，请重新加载或切换模型。");
  if (!on) return say("idle", "还没有加载模型。");
  if (!at || (probe.base && probe.base !== base) || (!local && !probe.base)) return say("idle", "检测中…");
  if (!probe.ok) return say("down", `模型在跑，但这个地址连不上（${probe.error}）。稍后会重试。`);
  if (on.alias && on.alias !== probe.alias) return say("warn", "这个地址返回的模型与实例不一致，正在重新检测。");
  return say("ok");
}

type McpState =
  | "checking" | "quiet" | "down" | "localOnly" | "noForward" | "unreachable" | "connected" | "offline";

const mcpWords: Record<McpState, { text: string; tone: Tone }> = {
  checking: { text: "检查中", tone: "idle" },
  quiet: { text: "未启用（可选）", tone: "idle" },
  down: { text: "本机服务没开", tone: "destructive" },
  localOnly: { text: "本机已就绪 · 云端未转发", tone: "idle" },
  noForward: { text: "云端转发没起", tone: "destructive" },
  unreachable: { text: "云端连不到本机", tone: "destructive" },
  connected: { text: "已连通", tone: "success" },
  offline: { text: "本机已就绪 · 云端未连接", tone: "idle" },
};

/** The local MCP is optional: off, with nothing asking for it (neither a reverse tunnel on a
 * running instance nor a manual start that failed), it is no fault to show in red. */
export function mcpState(c: Console): McpState {
  if (!c.access().at) return "checking";
  const forward = c.live()?.llm_server?.mcp ?? null;
  if (!c.access().mcp.up) return c.mcpError() || forward?.forwards ? "down" : "quiet";
  if (!c.connected()) return "offline";
  if (!forward) return "checking";
  if (!forward.forwards) return "localOnly";
  if (!forward.listening) return "noForward";
  if (forward.reachable === null) return "checking";
  return forward.reachable ? "connected" : "unreachable";
}

export const mcpSummary = (c: Console) => mcpWords[mcpState(c)];

/** The bridge to this PC's files is an extra. It has a place on the dashboard only while it is in
 * use or somebody tried to start it; otherwise it waits on the connection page. */
export const mcpShown = (c: Console): boolean =>
  c.access().mcp.up || c.mcpStarting() || !!c.mcpError() || !!c.live()?.llm_server?.mcp?.forwards;

/** The agents' row speaks for Magpie where it has this model and something is wrong with that, for
 * it stands between the agents and the model. */
function agentsState(c: Console, model: RouteState): { state: RouteState; note: string } {
  const m = c.access().magpie;
  if (model !== "ok" || !m.providerId || m.off) return { state: model, note: "" };
  if (m.gatewayUp === false) return { state: "warn", note: "Magpie 没有在运行，打开它就行。" };
  if (!magpieLists(m, c.access().llama.alias)) {
    return { state: "warn", note: `Magpie 的「${m.providerName}」里没有正在运行的模型${m.plugin ? "，在 Magpie 里点「拉取模型列表」刷新即可" : ""}。` };
  }
  return { state: "ok", note: "" };
}

function mcpNote(c: Console): { tone: Tone; note: string } {
  if (c.mcpStarting()) return { tone: "idle", note: "正在启动…" };
  if (c.mcpError()) return { tone: "destructive", note: `没能启动：${c.mcpError()}` };
  if (!c.access().mcp.up) return { tone: "destructive", note: `本机这一头没在运行（${c.access().mcp.error}），网页里的本机工具暂时不可用。` };
  const state = mcpState(c);
  const { tone, text } = mcpWords[state];
  switch (state) {
    case "localOnly": return { tone, note: "本机已就绪。云端连到这台电脑要经过 Tailscale，还没配置。" };
    case "connected": return { tone, note: "" };
    case "noForward":
    case "unreachable": return { tone, note: `${text}，云端会在 15 秒内自动重试。还不行就检查这台电脑的 Tailscale。` };
    case "checking": return { tone, note: "本机已就绪，正在检查云端那一头…" };
    default: return { tone: "idle", note: "本机已就绪，还没有云端实例。" };
  }
}

export function waysIn(c: Console): WayIn[] {
  const base = c.webURL();
  const show = base || LOCAL_URL;
  const web = routeState(c, base);
  const copyOff = show === LOCAL_URL ? c.localError() : "";
  const local = routeState(c, LOCAL_URL);
  const agents = agentsState(c, local.state);
  const ways: WayIn[] = [
    {
      title: "网页对话", value: show, tone: tones[web.state], note: web.note,
      actions: [
        { label: "打开", off: web.state === "ok" ? "" : web.note, run: c.openWeb },
        { label: "复制地址", off: copyOff, run: () => c.copy(show, "已复制网页地址") },
      ],
    },
    {
      title: "Agent", value: "Claude Code、Codex、OpenCode、Magpie…", tone: tones[agents.state],
      note: base !== LOCAL_URL && local.state !== "ok" ? local.note : agents.note,
      actions: [{ label: "接入…", run: c.openAgents }],
    },
    {
      title: "OpenAI 兼容 API", value: `${show}/v1`, tone: tones[web.state], note: "",
      actions: [{ label: "复制地址", off: copyOff, run: () => c.copy(`${show}/v1`, "已复制 API 地址") }],
    },
  ];
  const ts = c.tsURL();
  if (ts && ts !== base) {
    const { state, note } = routeState(c, ts);
    ways.push({
      title: "其他设备", value: ts, tone: tones[state], always: true,
      note: state === "down" || state === "warn" ? note : "手机或别的电脑登录同一个 Tailscale 后打开。",
      actions: [{ label: "复制地址", run: () => c.copy(ts, "已复制 Tailscale 地址") }],
    });
  }
  if (mcpShown(c)) {
    ways.push({
      title: "模型用这台电脑", value: c.mcpRoot(), ...mcpNote(c),
      actions: [{ label: "打开文件夹", run: () => c.host.openFolder(c.mcpRoot()) }],
      manual: c.access().mcp.up ? undefined : { label: c.mcpError() ? "重试" : "启动", busy: c.mcpStarting(), run: () => void c.startMcp() },
    });
  }
  return ways;
}
