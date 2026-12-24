// What the access card says about each way in, and the one-word summary of the local MCP.

import type { Console } from "./store";
import type { Tone } from "./ui/controls";

export interface WayIn {
  title: "网页对话" | "Magpie" | "OpenAI 兼容 API" | "MCP 桥";
  value: string;
  tone: Tone;
  note: string;
  actions: { label: string; run: () => void }[];
  /** The card's own fallback: it does the thing by hand when the normal route is down. */
  manual?: { label: string; busy: boolean; run: () => void };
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

type Said = [tone: Tone, note: string];

/** Nothing runs that a way in could reach: what is down then is only what a wake will bring up. */
const noRuntime = (c: Console) => !c.connected() && (!c.wake() || !!c.wake()?.grab) && c.account().active === 0 && !c.access().llama.ok;
const grabbingNow = (c: Console) => !!c.wake()?.grab;

function tailnetSaid(c: Console, ok: string): Said {
  const { at, llama } = c.access();
  if (!c.tsURL()) return ["idle", "没配置 Tailscale 地址，去「连接」页填写。"];
  if (!at) return ["idle", "检测中…"];
  if (grabbingNow(c)) return ["idle", "还没有实例。抢到并加载模型后可用。"];
  if (noRuntime(c)) return ["idle", "没有实例。唤醒并加载模型后可用。"];
  if (llama.ok) return ["success", ok];
  return ["destructive", `不通（${llama.error}）：云端没有模型在跑，或这台电脑没连上 Tailscale。`];
}

function magpieSaid(c: Console, model: string): Said {
  const { at, llama, magpie: m } = c.access();
  if (!at) return ["idle", "检测中…"];
  if (!m.providerId && !m.installed) return ["idle", "未安装 Magpie（可选，直接用 OpenAI 兼容 API 的 /v1 接口即可）。"];
  if (!m.providerId) return ["warning", "Magpie 里没有指向这个 Tailscale 地址的供应商。"];
  if (m.off) return ["warning", `「${m.providerName}」供应商在 Magpie 里是关闭的，各 agent 选不到 ${m.providerId}/*；在 Magpie 里打开即可。`];
  if (grabbingNow(c)) return ["idle", "还没有实例。抢到并加载模型后各 agent 可选。"];
  if (noRuntime(c)) return ["idle", "没有实例。唤醒并加载模型后各 agent 可选。"];
  if (m.gatewayUp === null) return ["idle", "没找到 magpie 命令，无法确认网关。"];
  if (!m.gatewayUp) return ["destructive", "Magpie 网关没在运行。"];
  if (!llama.ok) return ["destructive", "供应商已开，但云端没有模型在跑。"];
  if (!m.models.includes(llama.alias)) return ["warning", "当前模型不在该供应商的模型列表里（colab_kernel.py --sync-magpie 会补上）。"];
  return ["success", `各 agent 选 ${model} 即可。`];
}

function mcpSaid(c: Console): Said {
  if (c.access().at && !c.access().mcp.up) {
    if (c.mcpStarting()) return ["idle", "正在启动本机 MCP 桥…"];
    if (c.mcpError()) return ["destructive", `手动启动没成功：${c.mcpError()}`];
  }
  const state = mcpState(c);
  const { tone, text } = mcpWords[state];
  switch (state) {
    case "checking":
      return [tone, c.access().at ? "本机 MCP 已就绪，正在检查云端连接…" : "检测中…"];
    case "quiet":
      return [tone, "可选：配置 local_tailscale_ip 并安装 Node + Pi 后，可让云端模型读写本机文件；需要时可以手动启动。"];
    case "down":
      return [tone, `本机 MCP 没在运行：${c.access().mcp.error}；网页里的本机工具暂时不可用。`];
    case "localOnly":
      return [tone, "本机已就绪 · 未配 local_tailscale_ip，云端暂不转发。"];
    case "noForward":
    case "unreachable":
      return [tone, `${text}：服务端会在 15 秒内自动补上转发；仍不通就检查本机 Tailscale。`];
    case "connected":
      return [tone, "本机工具已连通，默认工作目录见上方。"];
    case "offline":
      return [tone, "本机 MCP 已就绪；尚未连接云端。"];
  }
}

export function waysIn(c: Console): WayIn[] {
  const ts = c.tsURL();
  const api = ts && `${ts}/v1`;
  const alias = c.served()?.alias ?? "";
  const { magpie, mcp, at } = c.access();
  const model = magpie.providerId && alias ? `${magpie.providerId}/${alias}` : "";
  const way = (title: WayIn["title"], value: string, [tone, note]: Said, actions: WayIn["actions"], manual?: WayIn["manual"]): WayIn =>
    ({ title, value, tone, note, actions, manual });
  return [
    way("网页对话", ts,
      tailnetSaid(c, "浏览器直接打开 llama-server 网页界面；只在 tailnet 内可见，免密钥。首次打开要下载约 3 MB 页面资源，之后走缓存。"),
      [{ label: "打开", run: c.openWeb }, { label: "复制", run: () => c.copy(ts, "已复制网页地址") }]),
    way("Magpie", model, magpieSaid(c, model), [{ label: "复制模型名", run: () => c.copy(model, "已复制 Magpie 模型名") }]),
    way("OpenAI 兼容 API", api, tailnetSaid(c, `模型名 ${alias}；tailnet 内无需 API Key。`), [
      { label: "复制地址", run: () => c.copy(api, "已复制 API 地址") },
      { label: "复制模型名", run: () => c.copy(alias, "已复制模型名") },
    ]),
    way("MCP 桥", c.mcpRoot(), mcpSaid(c), [{ label: "打开文件夹", run: () => c.host.openFolder(c.mcpRoot()) }],
      at && !mcp.up ? { label: c.mcpStarting() ? "启动中" : c.mcpError() ? "重试" : "启动", busy: c.mcpStarting(), run: () => void c.startMcp() } : undefined),
  ];
}
