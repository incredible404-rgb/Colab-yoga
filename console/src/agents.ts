// The console as an MCP server, at /mcp of the local address: an agent sees what the machine costs
// and does, loads models and, once the user allows it, wakes and releases. It does so through the
// console's own actions, so the window shows all of it. (The other MCP, which lets the model in the
// cloud work on this PC's files, is colab-gpu-llm-service's.)
//
// The runtime has no server of its own: the process behind the local address takes the requests in,
// and the console keeps a question open there for the next one (bridge/local_address.py).

import { LOCAL_KEY, LOCAL_MODEL, LOCAL_URL } from "./core/access";
import { shortError } from "./core/host";
import { isRecord, type Json, parseObject, str } from "./core/json";
import { IDLE_KEEP_CHOICES } from "./core/keep";
import { spent } from "./core/ledger";
import { mergeLook, MODES, paletteOf, parseLook, parseMode, ROLES, STYLES } from "./core/look";
import { type Console, GPUS } from "./store";
import { grabLineOf, wakeOff } from "./steps";
import { routeState } from "./ways";

/** The protocol revisions whose requests used here read the same, latest first. */
const VERSIONS = ["2025-06-18", "2025-03-26", "2024-11-05"];

const INSTRUCTIONS =
  "Start with status and list_models. Neither rents a GPU. Google Colab bills in compute units (CU) " +
  "from assignment until release, including when unreachable. Ask before spending or interrupting work. " +
  "Wake only if needed, then load_model by id. Follow progress with status and wait_seconds. " +
  "Use api once the requested model is ready and its address responds. Release stops ALL runtimes on the account. " +
  "Verify zero active_assignments on a fresh account reading afterwards.";

/** Spending and ending other people's conversations are the user's to allow. */
const MAY_NOT =
  "the user has not allowed agents to wake and release. Ask them to do it in the Colab-yoga window, or to turn on 「允许 agent 唤醒和释放」 there under 接入";

/** Why a tool did not do it, in a sentence for the agent. */
class Refusal extends Error {}

interface Tool {
  name: string;
  description: string;
  inputSchema: Json;
  annotations: { readOnlyHint: boolean; destructiveHint: boolean; idempotentHint: true; openWorldHint: false };
  run: (c: Console, args: Json) => Promise<unknown> | unknown;
}

const hints = (readOnly: boolean, destructive: boolean): Tool["annotations"] =>
  ({ readOnlyHint: readOnly, destructiveHint: destructive, idempotentHint: true, openWorldHint: false });
const schema = (properties: Json, required?: string[]): Json =>
  ({ type: "object", additionalProperties: false, properties, ...(required ? { required } : {}) });

/** The one argument a tool takes, undefined when it is left out. With defaults that can spend money,
 * only an omitted option may use one. */
function argument(args: Json, name: string): unknown {
  for (const key of Object.keys(args)) if (key !== name) throw new Refusal(name ? `expected only ${name}` : "this tool takes no arguments");
  if (name in args && (args[name] === null || args[name] === undefined)) throw new Refusal(`${name} must have a value`);
  return args[name];
}

/** What status answers. */
export function agentStatus(c: Console) {
  const acct = c.account();
  const keep = c.kept();
  const w = c.wake();
  const live = c.live();
  const stale = billStale(c);
  const machine: Json = { keep_mode: keep.mode };
  if (c.keepPending()) machine.keep_pending = true;
  if (keep.mode === "idle") machine.idle_minutes = keep.minutes;
  if (keep.mode === "until") machine.keep_until = new Date(keep.untilMs).toISOString();
  const failed = c.wakeFailure()?.reason;
  if (c.releasing()) machine.state = "releasing";
  else if (w?.grab) Object.assign(machine, { state: w.grab.stopping ? "stopping_grab" : "waiting_for_a_free_gpu", gpu: w.gpu, step: grabLineOf(c) });
  else if (w) Object.assign(machine, { state: "waking", gpu: w.gpu, step: w.line });
  else if (c.connected()) {
    Object.assign(machine, { state: "running", gpu: acct.accel });
    if (!c.keepPending() && keep.mode === "idle" && (live?.idle_timeout_minutes ?? 0) > 0) machine.released_after_idle_seconds = c.idleRemaining();
  } else if (acct.active > 0) Object.assign(machine, { state: "unreachable", gpu: acct.accel, ...(failed ? { last_error: failed } : {}) });
  else if (stale) machine.state = "unknown";
  else Object.assign(machine, { state: "none", ...(failed ? { last_error: failed } : {}) });

  const model: Json = { state: "none" };
  const on = c.served();
  let api: Json | null = null;
  let checking = false;
  let issue = "";
  if (c.loadingModel()) {
    Object.assign(model, { state: "loading", id: c.loadingId() });
    if (live && !c.switching()?.asking) Object.assign(model, { progress: live.task_progress, step: live.task_message });
  } else if (on) {
    Object.assign(model, { state: "ready", id: on.model?.id ?? live?.llm_server?.modelId ?? "", name: on.model?.name ?? on.alias });
    const route = routeState(c, LOCAL_URL);
    if (c.localWorks() && c.connected() && !c.releasing() && Date.now() - c.access().at > 15_000) {
      [checking, issue] = [true, "正在核对本机地址，稍后再查 status。"];
    } else if (route.state === "ok") {
      api = { openai_base_url: `${LOCAL_URL}/v1`, anthropic_base_url: LOCAL_URL, api_key: LOCAL_KEY, model: LOCAL_MODEL };
    } else issue = route.note;
  } else if (c.modelStuck()) model.state = "not_answering";
  const known = c.modelById(str(model, "id"));
  if (known) Object.assign(model, { engine: known.engine, name: str(model, "name", known.name) });

  return {
    account: {
      signed_in: acct.loggedIn, active_assignments: acct.active, ...(stale ? { stale: true } : {}), balance_cu: c.balance(), burning_cu_per_hour: acct.burn,
      ...(acct.loggedIn && c.billingLive()
        ? { session: { deducted_cu: spent(c.ledger()), exact: c.ledger().session!.exact, pending_estimate_cu: c.pending() } } : {}),
    },
    machine,
    model,
    ...(api ? { api } : {}),
    ...(checking ? { checking_api: true } : {}),
    ...(issue ? { api_unavailable: issue } : {}),
    ...(c.notice() ? { last_notice: c.notice() } : {}), // such as why a load or a release failed
    may_wake_and_release: c.agentsMay(),
  };
}

/** A tray-only idle account is polled less often. An agent asking brings it up to at least the same
 * freshness as an open window. */
function billStale(c: Console): boolean {
  const readAt = Math.max(c.accountAt(), c.ledger().checkedAt);
  return c.billingUnconfirmed() || Date.now() - readAt > 90_000;
}

function settled(c: Console): boolean {
  if (c.releasing() || c.wake() || c.loadingModel()) return false;
  if (c.connected() && c.keepPending()) return false;
  return !(c.served() && c.localWorks() && c.connected() && Date.now() - c.access().at > 15_000);
}

const later = (ms: number) => new Promise<void>((resolve) => setTimeout(resolve, ms));

async function status(c: Console, args: Json): Promise<unknown> {
  const wait = argument(args, "wait_seconds") ?? 0;
  if (typeof wait !== "number" || !Number.isInteger(wait) || wait < 0 || wait > 50) throw new Refusal("wait_seconds must be a whole number from 0 to 50");
  const until = Date.now() + wait * 1000;
  c.touchClock();
  if (c.connected() && Date.now() - c.statusAt() > 10_000) void c.pollStatus();
  let reading = false;
  if (billStale(c) && c.account().loggedIn) {
    reading = true;
    void c.refreshAccount().finally(() => (reading = false));
  }
  if (c.connected() && c.served() && Date.now() - c.access().at > 15_000) void c.refreshAccess();
  while ((!settled(c) || reading) && Date.now() < until) await later(500);
  c.touchClock();
  return agentStatus(c);
}

/** Does something and answers with the state it leads to. */
function act(c: Console, run: () => void) {
  c.clearNotice();
  run();
  return agentStatus(c);
}

export const TOOLS: readonly Tool[] = [
  {
    name: "status", annotations: hints(true, false), run: status,
    description: "Balance, billing, keep policy, model and verified API. account.stale means billing is unconfirmed. With wait_seconds, wait for a wake, load, address check or release up to the given limit.",
    inputSchema: schema({ wait_seconds: { type: "integer", minimum: 0, maximum: 50 } }),
  },
  {
    name: "list_models", annotations: hints(true, false), inputSchema: schema({}),
    description: "The current local model list: id, name, engine when known, download size and tags.",
    async run(c, args) {
      argument(args, "");
      await c.reloadCatalog();
      const { models } = c.catalog();
      const problem = c.catalogError() || (models.length === 0 && (c.listMaking() || c.listError()) ? c.noModels() : "");
      if (problem) throw new Refusal(problem);
      return {
        models: models.map((m) => ({
          id: m.id, name: m.name, ...(m.engine ? { engine: m.engine } : {}), size_gb: m.sizeGB, ...(m.tags.length ? { tags: m.tags } : {}), ...(m.note ? { note: m.note } : {}),
        })),
      };
    },
  },
  {
    name: "wake", annotations: hints(false, false),
    description: "Rent a GPU. BILLING STARTS and goes on until release: ask the user first. Returns at once; follow it with status. Colab may have no free machine of the type.",
    inputSchema: schema({ gpu: { type: "string", enum: [...GPUS], description: "Default: the one the user chose last. Check the selected model's requirements first." } }),
    run(c, args) {
      const given = argument(args, "gpu");
      const gpu = GPUS.find((g) => typeof given === "string" && g === given.trim().toUpperCase());
      if (given !== undefined && !gpu) throw new Refusal(`gpu must be one of ${GPUS.join(", ")}`);
      if (!c.agentsMay()) throw new Refusal(MAY_NOT);
      if (!c.account().loggedIn) throw new Refusal("no Google account is bound: the user has to sign in, in the Colab-yoga window");
      if (c.wake()) return agentStatus(c); // as asked; status tells how far it is
      if (c.account().active > 0 || c.connected()) throw new Refusal("a machine is running already");
      if (wakeOff(c)) throw new Refusal(`not now: ${wakeOff(c)}`);
      return act(c, () => {
        if (gpu) c.setGpu(gpu);
        void c.startWake();
        c.notify(`Agent 正在唤醒 ${c.gpu()}`, `分到机器后开始计费。${c.keepText()}。`);
      });
    },
  },
  {
    name: "load_model", annotations: hints(false, true),
    description: "Load a model on the running machine, by its id from list_models. Replaces the one that runs, which cuts its conversations. Takes minutes; follow it with status.",
    inputSchema: schema({ id: { type: "string" } }, ["id"]),
    async run(c, args) {
      const id = argument(args, "id");
      if (typeof id !== "string" || !id) throw new Refusal("id must be a model id from list_models");
      await c.reloadCatalog();
      if (c.loadOff()) throw new Refusal(`cannot load yet: ${c.loadOff()}`);
      if (!c.modelById(id)) throw new Refusal(`no model ${JSON.stringify(id)}: take an id from list_models`);
      if (c.served()?.model?.id === id) return agentStatus(c);
      return act(c, () => c.loadModel(id));
    },
  },
  {
    name: "keep", annotations: hints(false, false),
    description: "Set the idle timeout in minutes and reset it. Follow status while keep_pending is true. The previous timer can still apply until the server confirms.",
    inputSchema: schema({ idle_minutes: { type: "integer", enum: [...IDLE_KEEP_CHOICES] } }, ["idle_minutes"]),
    run(c, args) {
      const minutes = IDLE_KEEP_CHOICES.find((m) => m === argument(args, "idle_minutes"));
      if (!minutes) throw new Refusal("idle_minutes must be 15, 30 or 60");
      if (c.releasing() || (!c.machine() && (c.account().active > 0 || c.connected()))) throw new Refusal("cannot change the idle policy until the active machine is confirmed");
      if (c.kept().mode !== "idle") throw new Refusal(`the user chose how long this machine is kept (${c.keepText()}); that is theirs to change`);
      return act(c, () => c.setIdle(minutes));
    },
  },
  {
    name: "set_appearance", annotations: hints(false, false),
    description: "How the Colab-yoga window looks: style, dark or light, background, accent, fonts, single colors. Changes only what is given, at once. Without arguments it changes nothing and answers with what is in use.",
    inputSchema: schema({
      style: { type: "string", enum: [...STYLES], description: "Start again from this style. black is the default; black alone resets everything but the font." },
      mode: { type: "string", enum: [...MODES] },
      canvas: { type: "object", description: 'The background per mode, as {"dark":"#000000"}. The other grays follow from it.', additionalProperties: { type: "string" } },
      accent: { type: "string", description: "#RRGGBB" },
      titles: { type: "string", enum: ["sans", "serif"] },
      font: { type: "string", description: "An installed font for the interface." },
      colors: {
        type: "object", additionalProperties: { type: "object", additionalProperties: { type: "string" } },
        description: 'Single roles per mode, over what follows from canvas and accent: {"dark":{"card":"#0F0F0F"}}. The answer of a call without arguments names the roles.',
      },
    }),
    run(c, { mode, ...look }) {
      const to = mode === undefined || mode === "" ? null : parseMode(mode);
      const change = parseLook(look);
      if (Object.keys(change).length) c.setLook(mergeLook(c.look(), change));
      if (to) c.setTheme(to);
      const worn = paletteOf(c.look(), c.theme());
      return { mode: c.theme(), appearance: c.look(), colors_now: Object.fromEntries(ROLES.map((r) => [r, worn[r]])) };
    },
  },
  {
    name: "release", annotations: hints(false, true), inputSchema: schema({}),
    description: "Release ALL runtimes on the account, including other notebooks. Ends their conversations. Ask the user first and check status afterwards.",
    run(c, args) {
      argument(args, "");
      const acct = c.account();
      if (!c.agentsMay()) throw new Refusal(MAY_NOT);
      if (!acct.known || !acct.loggedIn) throw new Refusal("sign in and check status before releasing machines");
      if (acct.active === 0 && !c.connected() && !c.wake()) {
        if (!billStale(c)) return agentStatus(c);
        void c.refreshAccount();
        throw new Refusal("zero assignments is unconfirmed. Check status before retrying");
      }
      return act(c, () => {
        void c.release();
        c.notify("Agent 正在释放实例", "释放后停止计费。");
      });
    },
  },
];

export interface Answer {
  status: number;
  body: string;
}

/** Answers one JSON-RPC request of an agent: Streamable HTTP without sessions and without a stream of
 * its own, which the protocol allows. */
export async function answerMcp(c: Console, body: string): Promise<Answer> {
  const say = (id: unknown, rest: Json): Answer => ({ status: 200, body: JSON.stringify({ jsonrpc: "2.0", id: id ?? null, ...rest }) });
  const refuse = (id: unknown, code: number, message: string) => say(id, { error: { code, message } });
  let req: Json;
  try {
    req = parseObject(body);
  } catch {
    return refuse(null, -32700, "not one JSON-RPC request");
  }
  const { id } = req;
  if (id === undefined || id === null) return { status: 202, body: "" }; // a notification
  const params = isRecord(req.params) ? req.params : {};
  switch (req.method) {
    case "initialize": {
      const asked = str(params, "protocolVersion");
      return say(id, {
        result: {
          protocolVersion: VERSIONS.includes(asked) ? asked : VERSIONS[0], instructions: INSTRUCTIONS,
          capabilities: { tools: {} }, serverInfo: { name: "colab-yoga", version: c.host.version || "dev" },
        },
      });
    }
    case "ping":
      return say(id, { result: {} });
    case "tools/list":
      return say(id, { result: { tools: TOOLS.map(({ run: _, ...tool }) => tool) } });
    case "tools/call": {
      const tool = TOOLS.find((t) => t.name === params.name);
      if (!tool) return refuse(id, -32602, `no such tool: ${String(params.name)}`);
      let text: string;
      let isError = false;
      try {
        text = JSON.stringify(await tool.run(c, isRecord(params.arguments) ? params.arguments : {}));
      } catch (e) {
        isError = true;
        text = e instanceof Error ? e.message : String(e);
      }
      return say(id, { result: { isError, content: [{ type: "text", text }] } });
    }
    default:
      return refuse(id, -32601, `unknown method: ${String(req.method)}`);
  }
}

/** Answers agents for as long as the console runs, several at a time. */
export async function serveAgents(c: Console): Promise<never> {
  for (;;) {
    const at = c.door();
    if (!at) {
      await later(1000);
      continue;
    }
    try {
      const { status: code, json } = await c.host.door(at, "POST", "/mcp/next", {}, 40_000);
      if (code !== 200) throw new Error(`HTTP ${code}`);
      const id = str(json, "id");
      if (!id) continue;
      void answerMcp(c, str(json, "request"))
        .then((answer) => c.host.door(at, "POST", "/mcp/answer", { id, ...answer }, 5000))
        .catch((e: unknown) => c.flash(`没能回应 agent：${shortError(e)}`));
    } catch {
      await later(2000); // it was replaced or has ended: openLocal finds the next one
    }
  }
}
