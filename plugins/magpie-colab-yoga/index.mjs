// Magpie / OpenCode provider plugin for Colab-yoga and colab-gpu-llm-service.
// Exposes only the model currently loaded on the cloud GPU (0 when idle/offline), with exact
// context, vision, reasoning, and engine-aware protocols — without ever editing providers.json.

import fs from "node:fs"
import { fileURLToPath } from "node:url"
import path from "node:path"
import { loadRunnersMetadata, normalizeBaseURL, resolveEndpoints } from "./lib/discover.mjs"
import { PROVIDER_ID, VIRTUAL_BASE, discoverLiveCatalog, probeFirstLive } from "./lib/catalog.mjs"

const PLUGIN_DIR = path.dirname(fileURLToPath(import.meta.url))
const ACTIVE_CACHE_TTL_MS = 15_000
const PLACEHOLDER_KEYS = new Set(["auto", "none", "colab-yoga"])

// Original initial Colab-yoga logo (ivory #F0EEE6 tile, clay #D97757 "C" interlocking slate #262624 "O").
const FALLBACK_ICON_DATA_URI =
  "data:image/svg+xml;base64,PHN2ZyB4bWxucz0iaHR0cDovL3d3dy53My5vcmcvMjAwMC9zdmciIHZpZXdCb3g9IjAgMCAxMDI0IDEwMjQiPjxyZWN0IHg9IjU2IiB5PSI1NiIgd2lkdGg9IjkxMiIgaGVpZ2h0PSI5MTIiIHJ4PSIyMTQuMzIiIGZpbGw9IiNGMEVFRTYiIHN0cm9rZT0iI0UzREFDQyIgc3Ryb2tlLXdpZHRoPSIxMCIvPjxjaXJjbGUgY3g9IjYzNiIgY3k9IjUxMiIgcj0iMTg2IiBmaWxsPSJub25lIiBzdHJva2U9IiMyNjI2MjQiIHN0cm9rZS13aWR0aD0iMTA2Ii8+PHBhdGggZD0iTSA1MDcuNTYgNjU0LjQ4IEEgMTg2IDE4NiAwIDEgMSA1MDcuNTYgMzY5LjUyIiBmaWxsPSJub25lIiBzdHJva2U9IiNEOTc3NTciIHN0cm9rZS13aWR0aD0iMTA2IiBzdHJva2UtbGluZWNhcD0icm91bmQiLz48cGF0aCBkPSJNIDQ2OC44MiA0MzAuNDYgQSAxODYgMTg2IDAgMCAxIDU3OC41MiAzMzUuMTAiIGZpbGw9Im5vbmUiIHN0cm9rZT0iIzI2MjYyNCIgc3Ryb2tlLXdpZHRoPSIxMDYiIHN0cm9rZS1saW5lY2FwPSJidXR0Ii8+PC9zdmc+"

function loadBundledIcon(dir) {
  try {
    const png = fs.readFileSync(path.join(dir, "icon.png"))
    if (png.length > 0) return `data:image/png;base64,${png.toString("base64")}`
  } catch {}
  return FALLBACK_ICON_DATA_URI
}

const ICON_DATA_URI = loadBundledIcon(PLUGIN_DIR)

/**
 * Rewrite a Magpie virtual plugin request URL (`http://colab-yoga.local/v1/<subpath>`) onto the
 * live upstream's `/v1/<subpath>`.
 * @param {string} rawURL
 * @param {string} upstreamBase
 * @returns {string}
 */
export function rewriteUpstreamURL(rawURL, upstreamBase) {
  const parsed = new URL(rawURL)
  let sub = parsed.pathname
  if (!sub.startsWith("/v1/") && sub !== "/v1") {
    sub = `/v1${sub.startsWith("/") ? sub : `/${sub}`}`
  }
  return `${upstreamBase}${sub}${parsed.search}`
}

/**
 * Strip placeholder plugin credentials and apply the active upstream's Bearer / x-api-key header.
 * @param {Headers} headers
 * @param {string} apiKey
 * @param {string} pathname
 */
function applyUpstreamHeaders(headers, apiKey, pathname) {
  const auth = headers.get("authorization") || ""
  const bearerToken = auth.replace(/^Bearer\s+/i, "").trim()
  if (PLACEHOLDER_KEYS.has(bearerToken)) {
    headers.delete("authorization")
  }
  const xKey = (headers.get("x-api-key") || "").trim()
  if (PLACEHOLDER_KEYS.has(xKey)) {
    headers.delete("x-api-key")
  }
  headers.delete("host")

  if (apiKey) {
    headers.set("authorization", `Bearer ${apiKey}`)
    if (pathname.includes("/messages")) {
      headers.set("x-api-key", apiKey)
    }
  }
}

function unavailableResponse(message) {
  return new Response(
    JSON.stringify({
      type: "error",
      error: {
        type: "unavailable_error",
        code: 503,
        message,
      },
    }),
    {
      status: 503,
      headers: { "content-type": "application/json; charset=utf-8" },
    },
  )
}

/**
 * Create the plugin hooks object. Accepts optional dependency overrides for deterministic testing.
 */
export function createPlugin(deps = {}) {
  const fetchImpl = deps.fetchImpl ?? globalThis.fetch
  const env = deps.env ?? process.env
  const platform = deps.platform ?? process.platform
  const home = deps.home
  const pluginDir = deps.pluginDir ?? PLUGIN_DIR
  const probeTimeoutMs = deps.probeTimeoutMs ?? 2500
  const now = deps.now ?? Date.now

  /** @type {{ key: string, endpoint: { baseURL: string, apiKey: string, source: string, isLocal: boolean }, at: number } | null} */
  let cachedActive = null

  function discoveryOpts(auth) {
    return { auth, env, platform, home, pluginDir }
  }

  function cacheKeyFor(auth) {
    return `${auth?.metadata?.baseURL ?? ""}\x00${auth?.key ?? ""}`
  }

  async function resolveActive(auth, signal, force = false) {
    const key = cacheKeyFor(auth)
    if (!force && cachedActive && cachedActive.key === key && now() - cachedActive.at < ACTIVE_CACHE_TTL_MS) {
      return cachedActive.endpoint
    }
    const opts = discoveryOpts(auth)
    const runners = loadRunnersMetadata(opts)
    const endpoints = resolveEndpoints({ ...opts, runners })
    const live = await probeFirstLive(endpoints, { fetchImpl, timeoutMs: probeTimeoutMs, signal, runners })
    if (live) {
      cachedActive = { key, endpoint: live.endpoint, at: now() }
      return live.endpoint
    }
    cachedActive = null
    return null
  }

  return {
    config: async (cfg) => {
      cfg.provider ??= {}
      const p = (cfg.provider[PROVIDER_ID] ??= {})
      p.name ??= "Colab-yoga"
      p.npm ??= "@ai-sdk/openai-compatible"
      p.api ??= VIRTUAL_BASE
      p.website ??= "https://github.com/incredible404-rgb/Colab-yoga"
      // Never pre-seed static presets: models() is the single source of truth.
      p.models = {}
    },

    provider: {
      id: PROVIDER_ID,
      async models(_provider, context) {
        const auth = context?.auth
        const opts = discoveryOpts(auth)
        const runners = loadRunnersMetadata(opts)
        const endpoints = resolveEndpoints({ ...opts, runners })
        const { active, models } = await discoverLiveCatalog(endpoints, {
          fetchImpl,
          timeoutMs: probeTimeoutMs,
          signal: context?.signal,
          runners,
        })
        if (active) {
          cachedActive = { key: cacheKeyFor(auth), endpoint: active, at: now() }
        } else {
          cachedActive = null
        }
        // Always return a fresh plain object (never given.models / fellBack) so 0 models
        // genuinely clears stale models when the GPU is offline or unloaded.
        return models
      },
    },

    auth: {
      provider: PROVIDER_ID,
      single: true,
      icon: ICON_DATA_URI,
      methods: [
        {
          type: "api",
          keyless: true,
          label: "Auto-detect local Colab-yoga / Tailscale (zero config)",
          labels: {
            zh: "自动探测本机 Colab-yoga / Tailscale（免配置）",
            en: "Auto-detect local Colab-yoga / Tailscale (zero config)",
          },
          async authorize() {
            return {
              type: "success",
              key: "auto",
              accountId: "local",
            }
          },
        },
        {
          type: "api",
          label: "Custom endpoint URL (Tailscale / remote llama-server or Strata)",
          labels: {
            zh: "自定义地址（Tailscale / 远程 llama-server 或 Strata）",
            en: "Custom endpoint URL (Tailscale / remote llama-server or Strata)",
          },
          prompts: [
            {
              type: "text",
              key: "baseURL",
              message: "Endpoint URL (e.g. http://127.0.0.1:3427 or http://qwen.<tailnet>.ts.net:443)",
              placeholder: "http://127.0.0.1:3427",
              validate(value) {
                return normalizeBaseURL(value) ? undefined : "Enter a valid http:// or https:// URL without embedded credentials"
              },
            },
            {
              type: "password",
              key: "apiKey",
              message: "API key (leave blank for local Colab-yoga)",
              placeholder: "",
            },
          ],
          async authorize(inputs = {}) {
            const baseURL = normalizeBaseURL(inputs.baseURL)
            if (!baseURL) {
              return { type: "failed", error: "Please enter a valid http:// or https:// endpoint URL." }
            }
            const key = typeof inputs.apiKey === "string" && inputs.apiKey.trim() ? inputs.apiKey.trim() : "none"
            const host = new URL(baseURL).host
            return {
              type: "success",
              key,
              accountId: host,
              metadata: { baseURL },
            }
          },
        },
      ],

      async loader(getAuth) {
        const initialAuth = await getAuth()
        if (!initialAuth) return {}
        return {
          baseURL: VIRTUAL_BASE,
          apiKey: PROVIDER_ID,
          async fetch(input, init = {}) {
            const auth = (await getAuth()) ?? initialAuth
            const signal = init.signal ?? (input instanceof Request ? input.signal : undefined)
            const rawURL = typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url
            const method = init.method ?? (input instanceof Request ? input.method : "POST")

            let endpoint = await resolveActive(auth, signal, false)
            if (!endpoint) {
              return unavailableResponse(
                "No model is currently loaded on Colab. Wake the GPU and load a model in Colab-yoga (or colab_cli.py start), then refresh.",
              )
            }

            const sendOnce = async (target) => {
              const targetURL = rewriteUpstreamURL(rawURL, target.baseURL)
              const headers = new Headers(input instanceof Request ? input.headers : undefined)
              if (init.headers) {
                new Headers(init.headers).forEach((v, k) => headers.set(k, v))
              }
              applyUpstreamHeaders(headers, target.apiKey, new URL(targetURL).pathname)
              const reqInit = {
                method,
                headers,
                body: init.body !== undefined ? init.body : input instanceof Request ? input.body : undefined,
                signal,
              }
              if (reqInit.body !== undefined && reqInit.body !== null && typeof reqInit.body !== "string" && !(reqInit.body instanceof Uint8Array) && !ArrayBuffer.isView(reqInit.body)) {
                reqInit.duplex = "half"
              }
              return fetchImpl(targetURL, reqInit)
            }

            try {
              const res = await sendOnce(endpoint)
              if (res.status !== 503) return res
              // A 503 from a stale cached endpoint may mean the user switched between local and Tailscale.
              const fresh = await resolveActive(auth, signal, true)
              if (fresh && fresh.baseURL !== endpoint.baseURL) {
                await res.body?.cancel?.()
                return sendOnce(fresh)
              }
              return res
            } catch (err) {
              if (signal?.aborted) throw err
              cachedActive = null
              const fresh = await resolveActive(auth, signal, true)
              if (fresh && fresh.baseURL !== endpoint.baseURL) {
                return sendOnce(fresh)
              }
              return unavailableResponse(`Colab endpoint unreachable (${err?.message ?? err}).`)
            }
          },
        }
      },
    },
  }
}

/**
 * OpenCode / Magpie v1 plugin export.
 */
export async function ColabYogaPlugin() {
  return createPlugin()
}

export default {
  id: PROVIDER_ID,
  server: ColabYogaPlugin,
}
