// Live probing of a single-slot Colab GPU server (llama-server or Strata) and translation into
// Magpie / OpenCode model descriptors.

export const PROVIDER_ID = "colab-yoga"
export const VIRTUAL_BASE = "http://colab-yoga.local/v1"

const SDK_CHAT = "@ai-sdk/openai-compatible"
const SDK_RESPONSES = "@ai-sdk/openai"
const SDK_ANTHROPIC = "@ai-sdk/anthropic"

const DEFAULT_EFFORTS = ["low", "medium", "high", "xhigh"]

/**
 * Parse reasoning level names from comma/whitespace-separated text or string array.
 * @param {unknown} raw
 * @returns {string[]}
 */
export function parseLevels(raw) {
  const items = Array.isArray(raw)
    ? raw
    : typeof raw === "string"
      ? raw.split(/[\s,]+/)
      : []
  const seen = new Set()
  const out = []
  for (const item of items) {
    const v = typeof item === "string" ? item.trim().toLowerCase() : typeof item?.effort === "string" ? item.effort.trim().toLowerCase() : ""
    if (!v || v === "off" || v === "none" || seen.has(v)) continue
    seen.add(v)
    out.push(v)
  }
  return out
}

/**
 * Build a combined AbortSignal that fires when either parentSignal aborts or timeoutMs elapses.
 * @param {number} timeoutMs
 * @param {AbortSignal} [parentSignal]
 */
function withTimeout(timeoutMs, parentSignal) {
  const ctl = new AbortController()
  const timer = setTimeout(() => ctl.abort(new Error(`timed out after ${timeoutMs}ms`)), timeoutMs)
  const onAbort = () => ctl.abort(parentSignal?.reason)
  if (parentSignal) {
    if (parentSignal.aborted) {
      ctl.abort(parentSignal.reason)
    } else {
      parentSignal.addEventListener("abort", onAbort, { once: true })
    }
  }
  const cleanup = () => {
    clearTimeout(timer)
    if (parentSignal) parentSignal.removeEventListener("abort", onAbort)
  }
  return { signal: ctl.signal, cleanup }
}

/**
 * Fetch JSON from url with bounded timeout; returns { ok, status, json }.
 */
async function fetchJSON(fetchImpl, url, { headers = {}, timeoutMs = 2500, signal } = {}) {
  const { signal: combined, cleanup } = withTimeout(timeoutMs, signal)
  try {
    const res = await fetchImpl(url, {
      method: "GET",
      headers: { accept: "application/json", ...headers },
      signal: combined,
      redirect: "error",
    })
    const text = await res.text()
    let json
    try {
      json = text ? JSON.parse(text) : undefined
    } catch {
      json = undefined
    }
    return { ok: res.ok, status: res.status, json }
  } catch {
    return { ok: false, status: 0, json: undefined }
  } finally {
    cleanup()
  }
}

/**
 * Extract model rows from an OpenAI /v1/models (or llama-server /v1/models) JSON payload.
 * @param {any} payload
 * @returns {Array<Record<string, any>>}
 */
export function extractModelRows(payload) {
  if (!payload || typeof payload !== "object") return []
  const list = Array.isArray(payload.data) ? payload.data : Array.isArray(payload.models) ? payload.models : []
  const seen = new Set()
  const rows = []
  for (const row of list) {
    if (!row || typeof row !== "object") continue
    const id = typeof row.id === "string" && row.id.trim()
      ? row.id.trim()
      : typeof row.model === "string" && row.model.trim()
        ? row.model.trim()
        : ""
    if (!id || seen.has(id)) continue
    seen.add(id)
    rows.push({ ...row, id })
  }
  return rows
}

/**
 * Determine closed engine kind ("strata" | "llamacpp") from runner metadata and /v1/models row.
 * Strata natively serves Chat, Responses (with Codex custom tools), and Anthropic Messages.
 * llama-server's /v1/responses drops Codex custom tools, so llama.cpp exposes Chat + Anthropic
 * and lets Magpie translate Codex Responses cleanly over Chat.
 *
 * @param {Record<string, any> | undefined} runner
 * @param {Record<string, any>} row
 * @returns {"strata" | "llamacpp"}
 */
export function detectEngine(runner, row) {
  if (runner?.engine === "strata") return "strata"
  if (runner?.engine === "llamacpp") return "llamacpp"
  if (typeof row.owned_by === "string" && row.owned_by.trim().toLowerCase() === "strata") return "strata"
  if (typeof row.id === "string" && /strata$/i.test(row.id.trim())) return "strata"
  return "llamacpp"
}

/**
 * Build a single Magpie / OpenCode model descriptor for one live loaded model.
 */
export function buildModelEntry({ row, runner, props }) {
  const id = row.id
  const engine = detectEngine(runner, row)

  const liveContext =
    (Number.isFinite(row.context_length) && row.context_length > 0 && Math.trunc(row.context_length)) ||
    (Number.isFinite(row.meta?.n_ctx) && row.meta.n_ctx > 0 && Math.trunc(row.meta.n_ctx)) ||
    (Number.isFinite(props?.default_generation_settings?.n_ctx) && props.default_generation_settings.n_ctx > 0 && Math.trunc(props.default_generation_settings.n_ctx)) ||
    0
  const context = runner?.context || liveContext || 0

  const liveOutput =
    (Number.isFinite(row.max_output_tokens) && row.max_output_tokens > 0 && Math.trunc(row.max_output_tokens)) ||
    0
  const output = runner?.maxOutput || liveOutput || (context > 0 ? Math.min(65536, Math.floor(context / 2)) : 0)

  const liveInputs = Array.isArray(row.architecture?.input_modalities)
    ? row.architecture.input_modalities
    : Array.isArray(row.input_modalities)
      ? row.input_modalities
      : []
  const liveVision = liveInputs.some((m) => String(m).toLowerCase() === "image")
  const vision =
    typeof runner?.vision === "boolean"
      ? runner.vision
      : runner?.mmproj
        ? true
        : liveVision

  let levels = []
  let reasoning = false
  if (runner && runner.reasoning !== undefined) {
    if (runner.reasoning === "") {
      reasoning = false
      levels = []
    } else if (runner.reasoning === "auto") {
      reasoning = true
      levels = DEFAULT_EFFORTS
    } else {
      levels = parseLevels(runner.reasoning)
      reasoning = levels.length > 0
    }
  } else {
    const caps = props?.chat_template_caps
    if (caps && caps.supports_reasoning_effort !== false && Array.isArray(caps.reasoning_effort_levels)) {
      const rejected = new Set(parseLevels(caps.reasoning_effort_rejected))
      levels = parseLevels(caps.reasoning_effort_levels).filter((l) => !rejected.has(l))
      reasoning = levels.length > 0
    } else if (row.supported_reasoning_levels) {
      levels = parseLevels(row.supported_reasoning_levels)
      reasoning = levels.length > 0
    }
  }

  const variants = Object.fromEntries(levels.map((l) => [l, {}]))
  const also = engine === "strata" ? [SDK_RESPONSES, SDK_ANTHROPIC] : [SDK_ANTHROPIC]

  return {
    id,
    providerID: PROVIDER_ID,
    name: runner?.name || id,
    api: {
      id,
      url: VIRTUAL_BASE,
      npm: SDK_CHAT,
    },
    also,
    cost: {
      input: 0,
      output: 0,
      cache: { read: 0, write: 0 },
    },
    free: true,
    limit: {
      context,
      output,
    },
    capabilities: {
      temperature: true,
      reasoning,
      attachment: vision,
      toolcall: true,
      input: {
        text: true,
        image: vision,
      },
      output: {
        text: true,
      },
    },
    variants,
  }
}

/**
 * Probe one candidate endpoint. Returns `{ endpoint, rows, props }` when serving >=1 loaded model,
 * or `null` when offline / unloaded.
 */
export async function probeEndpoint(endpoint, { fetchImpl = globalThis.fetch, timeoutMs = 2500, signal, runners } = {}) {
  const headers = endpoint.apiKey ? { authorization: `Bearer ${endpoint.apiKey}` } : {}
  const health = await fetchJSON(fetchImpl, `${endpoint.baseURL}/health`, { headers, timeoutMs, signal })
  if (!health.ok) return null
  if (health.json && typeof health.json === "object") {
    if (health.json.loaded === false) return null
    const st = typeof health.json.status === "string" ? health.json.status.toLowerCase() : ""
    if (st === "loading model" || st === "error" || st === "unloaded") return null
  }

  const modelsRes = await fetchJSON(fetchImpl, `${endpoint.baseURL}/v1/models`, { headers, timeoutMs, signal })
  if (!modelsRes.ok) return null
  const rows = extractModelRows(modelsRes.json)
  if (rows.length === 0) return null

  // Fetch /props only when at least one loaded llama.cpp model lacks explicit runner metadata.
  let props
  const needsProps = rows.some((row) => {
    const runner = runners?.byAlias?.get(row.id)
    const engine = detectEngine(runner, row)
    return engine === "llamacpp" && (!runner || runner.reasoning === undefined || !runner.context)
  })
  if (needsProps) {
    const propsRes = await fetchJSON(fetchImpl, `${endpoint.baseURL}/props`, {
      headers,
      timeoutMs: Math.min(timeoutMs, 1500),
      signal,
    })
    if (propsRes.ok && propsRes.json && typeof propsRes.json === "object") {
      props = propsRes.json
    }
  }

  return { endpoint, rows, props }
}

/**
 * Probe all candidate endpoints concurrently and return the highest-priority live result, or null
 * when none is online with a loaded model.
 */
export async function probeFirstLive(endpoints, opts = {}) {
  if (!Array.isArray(endpoints) || endpoints.length === 0) return null
  const results = await Promise.all(endpoints.map((ep) => probeEndpoint(ep, opts)))
  for (const r of results) {
    if (r) return r
  }
  return null
}

/**
 * Discover currently loaded models across candidate endpoints and return `{ active, models }`.
 * `models` is always a fresh plain object (`{}` when offline/unloaded).
 */
export async function discoverLiveCatalog(endpoints, { fetchImpl = globalThis.fetch, timeoutMs = 2500, signal, runners } = {}) {
  const live = await probeFirstLive(endpoints, { fetchImpl, timeoutMs, signal, runners })
  if (!live) {
    return { active: null, models: {} }
  }
  const models = {}
  for (const row of live.rows) {
    const runner = runners?.byAlias?.get(row.id)
    models[row.id] = buildModelEntry({ row, runner, props: live.props })
  }
  return { active: live.endpoint, models }
}
