// The ways in the user actually chats through: the model at this PC's own address or over the
// tailnet, the Magpie gateway, the local MCP. The checks themselves are in host.ts; this reads their
// answers.

import { flag, isRecord, type Json, num, parseObject, record, str, strings } from "./json";

/** The address on this PC of whatever machine serves (bridge/local_address.py). */
export const LOCAL_PORT = 3427;
export const LOCAL_URL = `http://127.0.0.1:${LOCAL_PORT}`;
/** A name an agent can keep: one model serves at a time, whatever it is asked for. */
export const LOCAL_MODEL = "colab";
/** For clients that insist on a key. The address answers this PC only and asks for none. */
export const LOCAL_KEY = "colab-yoga";
/** The first server that serves the local address. */
export const LOCAL_SINCE = "1.5.0";

/** The address is one of Colab's own for a machine: the console reaches it through the local one. */
export const isRuntime = (url: string): boolean => /^https?:\/\/[^/]+\.colab\.dev(?:[:/]|$)/i.test(url);

export interface LlamaProbe {
  /** The route that was asked, "" for none. */
  base: string;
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
  /** Served by our plugin (plugins/magpie-colab-yoga), which lists the loaded model by itself. */
  plugin: boolean;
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
  /** The model by the way that counts now: the local address, or without a server the tailnet's. */
  llama: LlamaProbe;
  /** The tailnet's address, where that is another one. */
  tail: LlamaProbe;
  magpie: MagpieProbe;
  mcp: McpProbe;
}

export const noLlama: LlamaProbe = { base: "", ok: false, alias: "", ctx: 0, slotsTotal: 0, slotsBusy: 0, error: "" };
export const noMagpie: MagpieProbe = { installed: false, plugin: false, providerId: "", providerName: "", off: false, gatewayUp: null, models: [] };
export const noAccess: Access = { at: 0, llama: noLlama, tail: noLlama, magpie: noMagpie, mcp: { up: false, error: "" } };

/** One GET's outcome: the network's failure, or the server's answer. */
export type Reply = { error: string } | { status: number; body: string };

export const llamaDown = (base: string, error: string): LlamaProbe => ({ ...noLlama, base, error });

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

/** /health and the model's name decide; the slots only fill in how busy it is. */
export function readLlama(base: string, health: Reply, models: Reply, slots: Reply): LlamaProbe {
  if ("error" in health) return llamaDown(base, health.error);
  if (health.status !== 200) return llamaDown(base, `HTTP ${health.status}`);
  const h = answer(health);
  if (h === null) return llamaDown(base, "无效的 /health 响应");
  if (isRecord(h) && h.loaded === false) return llamaDown(base, "模型未加载");
  const list = answer(models);
  const data = isRecord(list) && Array.isArray(list.data) ? list.data : [];
  const first: Json = isRecord(data[0]) ? data[0] : {};
  const alias = str(first, "id");
  if (!alias) return llamaDown(base, "/v1/models 没有返回模型名");
  const found = answer(slots);
  const all = Array.isArray(found) ? found.filter(isRecord) : [];
  return {
    base,
    ok: true,
    alias,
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

type Provider = Omit<MagpieProbe, "installed" | "gatewayUp">;

/** The Magpie provider the user made by hand, whose chat URL is one of `bases`. Its key is never read. */
export function findProvider(providersJson: string, bases: readonly string[]): Provider | null {
  const list = parseObject(providersJson).providers;
  if (!Array.isArray(list)) return null;
  const targets = bases.map((b) => b.replace(/\/+$/, "")).filter(Boolean);
  const mine = (url: string) => targets.some((t) => `${url}/`.startsWith(`${t}/`));
  const p = list.filter(isRecord).find((e) => ["chat", "url", "baseURL", "base"].some((k) => mine(str(e, k))));
  return p ? { plugin: false, providerId: str(p, "id"), providerName: str(p, "name"), off: flag(p, "off"), models: strings(p, "models") } : null;
}

const PLUGIN = "magpie-colab-yoga";
const PLUGIN_ID = "colab-yoga";

/** Our own plugin in Magpie, from its plugins.json, plugin-auth.json, plugin-providers.json and
 * providers.json (null for a file that is not there). null unless it is added and signed in. */
export function findPlugin(files: { plugins: string | null; auth: string | null; made: string | null; providers: string | null }): Provider | null {
  const records = (text: string | null, key: string): Json[] => {
    const v = text ? parseObject(text)[key] : null;
    return Array.isArray(v) ? v.filter(isRecord) : [];
  };
  const entry = records(files.plugins, "plugins").find((p) => str(p, "spec").replace(/\\/g, "/").replace(/\/+$/, "").split("/").at(-1) === PLUGIN);
  const signedIn = !!files.auth && Object.keys(parseObject(files.auth)).some((k) => k === PLUGIN_ID || k.startsWith(`${PLUGIN_ID}#`));
  if (!entry || !signedIn) return null;
  const made: unknown = files.made ? JSON.parse(files.made) : [];
  const provider = (Array.isArray(made) ? made.filter(isRecord) : []).find((p) => p.id === PLUGIN_ID) ?? {};
  const models = Array.isArray(provider.models) ? provider.models.filter(isRecord).map((m) => str(m, "id")).filter(Boolean) : [];
  const off = flag(entry, "off") || records(files.providers, "providers").some((p) => p.id === PLUGIN_ID && flag(p, "off"));
  return { plugin: true, providerId: PLUGIN_ID, providerName: str(provider, "name", "Colab-yoga"), off, models };
}

/** Whether Magpie offers the model that serves. The plugin names it itself; an entry made by hand may
 * use the name that never changes. */
export const magpieLists = (m: MagpieProbe, alias: string): boolean =>
  m.models.includes(alias) || (!m.plugin && m.models.includes(LOCAL_MODEL));
