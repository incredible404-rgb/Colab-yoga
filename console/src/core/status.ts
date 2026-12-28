// What server/colab_yoga_server.py answers on /api/*. Its fields are documented in
// skills/colab-yoga/references/api.md; bridge/test_doc_contract.py checks StatusFields against it.

import { flag, type Json, num, record, str, strings, tristate } from "./json";

/** The fields of /api/status the console reads, by the name they have there. */
interface StatusFields {
  server_version: string;
  runners_sha: string;
  gpu_name: string;
  vram_used_gb: number;
  vram_total_gb: number;
  ram_used_gb: number;
  ram_total_gb: number;
  disk_used_gb: number;
  disk_total_gb: number;
  uptime_seconds: number;
  cu_burn_rate_per_hour: number;
  idle_timeout_minutes: number;
  idle_remaining_seconds: number;
  /** Names the target during a load, since server 1.5.1. */
  loading_model_id: string;
  is_downloading: boolean;
  is_loading_vram: boolean;
  task_progress: number;
  task_message: string;
  console_lines: string[];
  llm_server: LlmServer | null;
  use: UseFields | null;
}

export interface UseFields {
  busy_s: number;
  loading_s: number;
  idle_s: number;
}

export type LlmState = "off" | "starting" | "ready" | "stuck";

export interface McpForward {
  /** The server has a local_tailscale_ip to forward the MCP to. */
  forwards: boolean;
  listening: boolean;
  /** null until the server has tried. */
  reachable: boolean | null;
}

export interface LlmServer {
  online: boolean;
  /** Exact server-reported state (`off`/`starting`/`ready`/`stuck`); derived from `online` on server < 1.4.0. */
  state: LlmState;
  alias: string;
  modelId: string;
  slotsTotal: number;
  slotsBusy: number;
  ctxPerSlot: number;
  lastActiveAge: number;
  mcp: McpForward | null;
}

export type Status = Readonly<StatusFields>;

/** A model on its way. A probe that is still going says more than the task: it may be long over. */
export function isLoading(st: Status): boolean {
  if (st.llm_server?.state === "stuck") return false;
  return st.llm_server?.state === "starting" || st.is_loading_vram || st.is_downloading;
}

function parseLlmState(m: Json, online: boolean): LlmState {
  const s = str(m, "state");
  if (s === "off" || s === "starting" || s === "ready" || s === "stuck") return s;
  return online ? "ready" : "off";
}

function parseUse(m: Json | null): UseFields | null {
  if (!m) return null;
  const b = num(m, "busy_s", NaN);
  const l = num(m, "loading_s", NaN);
  const i = num(m, "idle_s", NaN);
  if (!Number.isFinite(b + l + i)) return null;
  return {
    busy_s: Math.max(0, Math.trunc(b)),
    loading_s: Math.max(0, Math.trunc(l)),
    idle_s: Math.max(0, Math.trunc(i)),
  };
}

function mcpForward(m: Json): McpForward {
  const configured = tristate(m, "configured");
  const reachable = tristate(m, "reachable");
  const listening = flag(m, "listening");
  // A server older than `configured` only ever tried, listened, owned or failed when it had one.
  const forwards = configured ?? (listening || str(m, "owner") !== "" || str(m, "error") !== "" || reachable !== null);
  return { forwards, listening, reachable };
}

function llmServer(m: Json): LlmServer {
  const mcp = record(m, "mcp_bridge");
  const online = flag(m, "online");
  return {
    online,
    state: parseLlmState(m, online),
    alias: str(m, "alias"),
    modelId: str(m, "model_id"),
    slotsTotal: num(m, "slots_total"),
    slotsBusy: num(m, "slots_busy"),
    ctxPerSlot: num(m, "n_ctx_per_slot"),
    lastActiveAge: num(m, "last_active_age_s"),
    mcp: mcp && mcpForward(mcp),
  };
}

export function parseStatus(m: Json): Status {
  const llm = record(m, "llm_server");
  return {
    server_version: str(m, "server_version"),
    runners_sha: str(m, "runners_sha"),
    gpu_name: str(m, "gpu_name"),
    vram_used_gb: num(m, "vram_used_gb"),
    vram_total_gb: num(m, "vram_total_gb"),
    ram_used_gb: num(m, "ram_used_gb"),
    ram_total_gb: num(m, "ram_total_gb"),
    disk_used_gb: num(m, "disk_used_gb"),
    disk_total_gb: num(m, "disk_total_gb"),
    uptime_seconds: num(m, "uptime_seconds"),
    cu_burn_rate_per_hour: num(m, "cu_burn_rate_per_hour"),
    idle_timeout_minutes: num(m, "idle_timeout_minutes"),
    idle_remaining_seconds: num(m, "idle_remaining_seconds"),
    loading_model_id: str(m, "loading_model_id"),
    is_downloading: flag(m, "is_downloading"),
    is_loading_vram: flag(m, "is_loading_vram"),
    task_progress: num(m, "task_progress"),
    task_message: str(m, "task_message"),
    console_lines: strings(m, "console_lines"),
    llm_server: llm && llmServer(llm),
    use: parseUse(record(m, "use")),
  };
}
