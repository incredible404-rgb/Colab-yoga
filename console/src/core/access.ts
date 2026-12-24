// The ways in the user actually chats through: llama-server over the tailnet, the Magpie
// gateway, the local MCP. The checks themselves are in host.ts; this reads their answers.

import { flag, isRecord, type Json, num, parseObject, record, str, strings } from "./json";

export interface LlamaProbe {
  ok: boolean;
  alias: string;
  ctx: number;
  slotsTotal: number;
  slotsBusy: number;
  error: string;
}

export interface MagpieProbe {
  /** A Magpie providers.json or the magpie command exists. */
  installed: boolean;
  providerId: string;
  providerName: string;
  off: boolean;
  /** null when the command is missing or hung: that says nothing about the gateway. */
  gatewayUp: boolean | null;
  models: string[];
}

export interface McpProbe {
  up: boolean;
  error: string;
}

export interface Access {
  /** 0 until the first check is back. */
  at: number;
  llama: LlamaProbe;
  magpie: MagpieProbe;
  mcp: McpProbe;
}

const noLlama: LlamaProbe = { ok: false, alias: "", ctx: 0, slotsTotal: 0, slotsBusy: 0, error: "" };
export const noMagpie: MagpieProbe = { installed: false, providerId: "", providerName: "", off: false, gatewayUp: null, models: [] };
export const noAccess: Access = { at: 0, llama: noLlama, magpie: noMagpie, mcp: { up: false, error: "" } };

/** One GET's outcome: the network's failure, or the server's answer. */
export type Reply = { error: string } | { status: number; body: string };

export const llamaDown = (error: string): LlamaProbe => ({ ...noLlama, error });

function answer(r: Reply): unknown {
  if ("error" in r || r.status !== 200) return null;
  try {
    return JSON.parse(r.body);
  } catch {
    return null;
  }
}

/** True when /health says a model is loaded (or omits `loaded`, as llama.cpp does). Strata
 * returns HTTP 200 with `{"loaded": false}` when idle. */
export function llamaHealthUp(health: Reply): boolean {
  if ("error" in health || health.status !== 200) return false;
  const body = answer(health);
  if (body === null) return false;
  if (isRecord(body) && body.loaded === false) return false;
  return true;
}

/** /health decides; the model and the slots only fill in what it runs. */
export function readLlama(health: Reply, models: Reply, slots: Reply): LlamaProbe {
  if ("error" in health) return llamaDown(health.error);
  if (health.status !== 200) return llamaDown(`HTTP ${health.status}`);
  const h = answer(health);
  if (h === null) return llamaDown("无效的 /health 响应");
  if (isRecord(h) && h.loaded === false) return llamaDown("模型未加载");
  const list = answer(models);
  const data = isRecord(list) && Array.isArray(list.data) ? list.data : [];
  const first: Json = isRecord(data[0]) ? data[0] : {};
  const found = answer(slots);
  const all = Array.isArray(found) ? found.filter(isRecord) : [];
  return {
    ok: true,
    alias: str(first, "id"),
    ctx: num(record(first, "meta") ?? {}, "n_ctx"),
    slotsTotal: all.length,
    slotsBusy: all.filter((s) => flag(s, "is_processing")).length,
    error: "",
  };
}

/** How the local MCP identifies itself in /health, agreed with the colab-gpu-llm-service side:
 * {"ok": true, "server": "local_mcp", ...}. */
const MCP_NAME = "local_mcp";

/** A listening port proves nothing: any program can hold 3426, so only the name the service
 * reports counts as the MCP being up. */
export function readMcp(r: Reply): McpProbe {
  if ("error" in r) return { up: false, error: r.error };
  if (r.status !== 200) return { up: false, error: `端口上有服务但 /health 返回 ${r.status}：可能是旧版本机 MCP` };
  const body = answer(r);
  const h: Json = isRecord(body) ? body : {};
  const id = str(h, "server", str(h, "name")); // `name` is the older spelling, still accepted
  if (!id) return { up: false, error: "端口上有服务，但 /health 没报出服务名，不是本机 MCP" };
  if (id.toLowerCase() !== MCP_NAME) return { up: false, error: `端口上是其他服务（server=${id}），不是本机 MCP` };
  if (!flag(h, "ok")) return { up: false, error: "本机 MCP 的 /health 报告未就绪（ok 不是 true）" };
  return { up: true, error: "" };
}

/** The Magpie provider whose chat URL is the tailnet /v1. Its key is never read. */
export function findProvider(providersJson: string, tsURL: string): Omit<MagpieProbe, "installed" | "gatewayUp"> | null {
  const list = parseObject(providersJson).providers;
  const target = tsURL.replace(/\/+$/, "");
  if (!target || !Array.isArray(list)) return null;
  const p = list.filter(isRecord).find((e) => ["chat", "url", "baseURL", "base"].some((k) => str(e, k).startsWith(target)));
  return p ? { providerId: str(p, "id"), providerName: str(p, "name"), off: flag(p, "off"), models: strings(p, "models") } : null;
}
