// Cross-platform discovery of Colab-yoga / colab-gpu-llm-service endpoints and runner metadata.
// Reads local config/runners read-only; never writes to Magpie's providers.json or settings.json.

import fs from "node:fs"
import os from "node:os"
import path from "node:path"

export const DEFAULT_LOCAL_GATEWAY = "http://127.0.0.1:3427"

const SERVICE_FQDN_RE = /SERVICE_FQDN\s*=\s*["']([A-Za-z0-9.-]+\.ts\.net)["']/
const ANY_TS_NET_RE = /\b((?:[a-z0-9-]+\.)+ts\.net)\b/
const API_KEY_RE = /API_KEY\s*=\s*["']([^"']+)["']/

/**
 * Normalize an endpoint base URL to origin (+ optional non-/v1 prefix) without trailing slash.
 * Rejects non-http(s) protocols and embedded credentials.
 * @param {unknown} raw
 * @returns {string}
 */
export function normalizeBaseURL(raw) {
  if (typeof raw !== "string") return ""
  let s = raw.trim()
  if (!s) return ""
  if (!/^[a-zA-Z][a-zA-Z0-9+.-]*:\/\//.test(s)) {
    s = `http://${s}`
  }
  let u
  try {
    u = new URL(s)
  } catch {
    return ""
  }
  if (u.protocol !== "http:" && u.protocol !== "https:") return ""
  if (!u.hostname || u.username || u.password) return ""
  let pathname = u.pathname.replace(/\/+$/, "")
  if (pathname === "/v1") {
    pathname = ""
  } else if (pathname.endsWith("/v1")) {
    pathname = pathname.slice(0, -3)
  }
  return `${u.origin}${pathname}`
}

/**
 * True when raw is a placeholder token from template configs (e.g. "<YOUR_API_KEY>").
 * @param {unknown} raw
 * @returns {boolean}
 */
export function isPlaceholder(raw) {
  if (typeof raw !== "string") return true
  const s = raw.trim()
  return !s || (s.startsWith("<") && s.endsWith(">"))
}

/**
 * Resolve the platform-standard Colab-yoga data/config directory and default install directory.
 * @param {{ platform?: string, home?: string, env?: Record<string, string | undefined> }} [opts]
 */
export function colabYogaDirs(opts = {}) {
  const platform = opts.platform ?? process.platform
  const home = opts.home ?? os.homedir()
  const env = opts.env ?? process.env

  let localBase
  if (platform === "win32") {
    localBase = env.LOCALAPPDATA || path.join(home, "AppData", "Local")
  } else if (platform === "darwin") {
    localBase = path.join(home, "Library", "Application Support")
  } else {
    localBase = env.XDG_DATA_HOME || path.join(home, ".local", "share")
  }

  const configDir = path.join(localBase, "Colab-yoga")
  const defaultInstallDir = path.join(localBase, "Programs", "Colab-yoga")
  return { configDir, defaultInstallDir }
}

/**
 * Safely read and parse a JSON object file; returns undefined when missing or unreadable.
 * @param {string} filePath
 * @returns {Record<string, any> | undefined}
 */
function readJSONObject(filePath) {
  try {
    const raw = fs.readFileSync(filePath, "utf8")
    const parsed = JSON.parse(raw)
    return parsed && typeof parsed === "object" && !Array.isArray(parsed) ? parsed : undefined
  } catch {
    return undefined
  }
}

/**
 * Candidate paths for colab_kernel_runners.json in Colab-yoga's own resolution order.
 * @param {{ platform?: string, home?: string, env?: Record<string, string | undefined>, pluginDir?: string }} [opts]
 * @returns {string[]}
 */
export function runnersCandidates(opts = {}) {
  const env = opts.env ?? process.env
  const { configDir, defaultInstallDir } = colabYogaDirs(opts)
  const name = "colab_kernel_runners.json"
  const list = []

  if (env.COLAB_YOGA_RUNNERS) list.push(env.COLAB_YOGA_RUNNERS)
  if (env.COLAB_YOGA_DIR) list.push(path.join(env.COLAB_YOGA_DIR, name))

  // install.json written by Colab-yoga records the active install directory (portable zip or installed).
  const anchor = readJSONObject(path.join(configDir, "install.json"))
  if (typeof anchor?.appDir === "string" && anchor.appDir.trim()) {
    list.push(path.join(anchor.appDir.trim(), name))
  }

  // If this plugin lives inside <appDir>/plugins/magpie-colab-yoga, check <appDir> directly too.
  if (opts.pluginDir) {
    list.push(path.resolve(opts.pluginDir, "..", "..", name))
  }

  list.push(path.join(configDir, name))
  list.push(path.join(defaultInstallDir, name))

  return [...new Set(list.filter(Boolean))]
}

/**
 * Load runner metadata indexed by model alias, plus any Tailscale FQDN / API key embedded in runners.
 * @param {{ platform?: string, home?: string, env?: Record<string, string | undefined>, pluginDir?: string }} [opts]
 */
export function loadRunnersMetadata(opts = {}) {
  const byAlias = new Map()
  let tailnetFQDN = ""
  let apiKey = ""
  let runnersPath = ""

  for (const candidate of runnersCandidates(opts)) {
    const doc = readJSONObject(candidate)
    if (!doc) continue
    runnersPath = candidate
    for (const [slug, entry] of Object.entries(doc)) {
      if (!entry || typeof entry !== "object") continue
      const alias = typeof entry.alias === "string" ? entry.alias.trim() : ""
      const code = typeof entry.code === "string" ? entry.code : ""
      if (!tailnetFQDN && code) {
        const m = code.match(SERVICE_FQDN_RE) || code.match(ANY_TS_NET_RE)
        if (m && !isPlaceholder(m[1])) tailnetFQDN = m[1]
      }
      if (!apiKey && code) {
        const m = code.match(API_KEY_RE)
        if (m && !isPlaceholder(m[1])) apiKey = m[1].trim()
      }
      if (!alias) continue
      const files = Array.isArray(entry.files) ? entry.files : []
      const hasMMProj = files.some((f) => f && typeof f === "object" && f.role === "mmproj")
      byAlias.set(alias, {
        slug: typeof entry.slug === "string" && entry.slug.trim() ? entry.slug.trim() : slug,
        alias,
        name: typeof entry.name === "string" ? entry.name.trim() : "",
        engine: typeof entry.engine === "string" ? entry.engine.trim().toLowerCase() : "",
        context: Number.isFinite(entry.context) && entry.context > 0 ? Math.trunc(entry.context) : 0,
        maxOutput: Number.isFinite(entry.max_output) && entry.max_output > 0 ? Math.trunc(entry.max_output) : 0,
        vision: typeof entry.vision === "boolean" ? entry.vision : undefined,
        mmproj: hasMMProj,
        reasoning: typeof entry.reasoning === "string" ? entry.reasoning.trim() : undefined,
      })
    }
    break
  }

  return { byAlias, tailnetFQDN, apiKey, runnersPath }
}

/**
 * Load optional secrets from COLAB_LLM_SECRETS (for standalone colab-gpu-llm-service users).
 * @param {{ env?: Record<string, string | undefined> }} [opts]
 */
function loadStandaloneSecrets(opts = {}) {
  const env = opts.env ?? process.env
  const candidates = []
  if (env.COLAB_LLM_SECRETS) candidates.push(env.COLAB_LLM_SECRETS)
  for (const p of candidates) {
    const doc = readJSONObject(p)
    if (!doc) continue
    return {
      tailnetFQDN: !isPlaceholder(doc.tailnet_fqdn) ? doc.tailnet_fqdn.trim() : "",
      apiKey: !isPlaceholder(doc.api_key) ? doc.api_key.trim() : "",
    }
  }
  return { tailnetFQDN: "", apiKey: "" }
}

/**
 * Build the ordered list of candidate upstream endpoints.
 *
 * When auth carries an explicit custom baseURL (Method 1), only that endpoint is returned so we
 * never silently route a user's explicit remote configuration somewhere else.
 * Otherwise (auto-detect mode), local Colab-yoga gateway (127.0.0.1:3427) takes priority, with
 * automatic fallback to Tailscale / configured standalone endpoints.
 *
 * @param {{
 *   auth?: { key?: string, metadata?: { baseURL?: string } },
 *   env?: Record<string, string | undefined>,
 *   platform?: string,
 *   home?: string,
 *   pluginDir?: string,
 *   runners?: ReturnType<typeof loadRunnersMetadata>,
 * }} [opts]
 * @returns {Array<{ baseURL: string, apiKey: string, source: string, isLocal: boolean }>}
 */
export function resolveEndpoints(opts = {}) {
  const env = opts.env ?? process.env
  const auth = opts.auth ?? {}

  const explicitURL = normalizeBaseURL(auth?.metadata?.baseURL)
  if (explicitURL) {
    const rawKey = typeof auth.key === "string" ? auth.key.trim() : ""
    const apiKey = rawKey && rawKey !== "auto" && rawKey !== "none" ? rawKey : ""
    return [{ baseURL: explicitURL, apiKey, source: "auth", isLocal: isLoopbackURL(explicitURL) }]
  }

  const runners = opts.runners ?? loadRunnersMetadata(opts)
  const secrets = loadStandaloneSecrets(opts)
  const { configDir } = colabYogaDirs(opts)
  const yogaSettings = readJSONObject(path.join(configDir, "settings.json"))

  const envKey =
    (!isPlaceholder(env.COLAB_LLM_API_KEY) && env.COLAB_LLM_API_KEY.trim()) ||
    (!isPlaceholder(env.LLAMA_API_KEY) && env.LLAMA_API_KEY.trim()) ||
    ""
  const sharedRemoteKey = envKey || secrets.apiKey || runners.apiKey || ""

  /** @type {Array<{ baseURL: string, apiKey: string, source: string, isLocal: boolean }>} */
  const out = []
  const seen = new Set()
  const add = (rawURL, apiKey, source) => {
    const baseURL = normalizeBaseURL(rawURL)
    if (!baseURL || seen.has(baseURL)) return
    seen.add(baseURL)
    const local = isLoopbackURL(baseURL)
    out.push({ baseURL, apiKey: local ? "" : apiKey, source, isLocal: local })
  }

  // 1. Explicit environment override
  if (env.COLAB_LLM_URL) {
    add(env.COLAB_LLM_URL, sharedRemoteKey, "env")
  }

  // 2. Local Colab-yoga gateway (needs neither Tailscale nor API key)
  const localURL = env.COLAB_YOGA_LOCAL_URL || DEFAULT_LOCAL_GATEWAY
  add(localURL, "", "local")

  // 3. Tailscale URL from Colab-yoga settings.json, env, secrets, or runners
  if (typeof yogaSettings?.accessTailscaleURL === "string" && yogaSettings.accessTailscaleURL.trim()) {
    add(yogaSettings.accessTailscaleURL, sharedRemoteKey, "settings-tailscale")
  }
  const fqdn =
    (!isPlaceholder(env.TAILNET_FQDN) && env.TAILNET_FQDN.trim()) ||
    secrets.tailnetFQDN ||
    runners.tailnetFQDN ||
    ""
  if (fqdn) {
    add(`http://${fqdn}:443`, sharedRemoteKey, "tailscale")
  }

  return out
}

/**
 * True when baseURL points at loopback (127.0.0.1 / localhost / [::1]).
 * @param {string} baseURL
 * @returns {boolean}
 */
export function isLoopbackURL(baseURL) {
  try {
    const host = new URL(baseURL).hostname.toLowerCase()
    return host === "127.0.0.1" || host === "localhost" || host === "::1" || host === "[::1]"
  } catch {
    return false
  }
}
