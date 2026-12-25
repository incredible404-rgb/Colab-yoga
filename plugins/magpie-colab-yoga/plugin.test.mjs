import test from "node:test"
import assert from "node:assert/strict"
import fs from "node:fs"
import http from "node:http"
import os from "node:os"
import path from "node:path"

import { createPlugin, rewriteUpstreamURL } from "./index.mjs"
import { normalizeBaseURL, loadRunnersMetadata, resolveEndpoints } from "./lib/discover.mjs"
import { PROVIDER_ID, VIRTUAL_BASE } from "./lib/catalog.mjs"

function startMockServer(handler) {
  return new Promise((resolve) => {
    const server = http.createServer(handler)
    server.listen(0, "127.0.0.1", () => {
      const addr = server.address()
      resolve({
        url: `http://127.0.0.1:${addr.port}`,
        close: () => new Promise((r) => server.close(r)),
      })
    })
  })
}

function makeTempEnv() {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "magpie-colab-yoga-test-"))
  return {
    dir,
    cleanup: () => fs.rmSync(dir, { recursive: true, force: true }),
  }
}

test("normalizeBaseURL strips /v1 and trailing slashes, and rejects invalid/credentialed URLs", () => {
  assert.equal(normalizeBaseURL("http://127.0.0.1:3427/v1/"), "http://127.0.0.1:3427")
  assert.equal(normalizeBaseURL("http://127.0.0.1:3427"), "http://127.0.0.1:3427")
  assert.equal(normalizeBaseURL("qwen.example.ts.net:443/v1"), "http://qwen.example.ts.net:443")
  assert.equal(normalizeBaseURL("https://example.com/proxy/v1"), "https://example.com/proxy")
  assert.equal(normalizeBaseURL("file:///etc/passwd"), "")
  assert.equal(normalizeBaseURL("http://user:pass@127.0.0.1:3427"), "")
  assert.equal(normalizeBaseURL(""), "")
})

test("end-to-end lifecycle: offline -> llama.cpp -> Strata hot-swap -> unloaded -> 0 models", async () => {
  const tmp = makeTempEnv()
  const runnersFile = path.join(tmp.dir, "colab_kernel_runners.json")
  fs.writeFileSync(
    runnersFile,
    JSON.stringify({
      "qwen38-strata": {
        slug: "qwen38-strata",
        engine: "strata",
        alias: "Qwen3.8-Flash-Next-Heretic-2-Q8_0-Strata",
        name: "Qwen3.8-Flash-Next (Heretic-2 Q8_0 · Strata)",
        context: 262144,
        max_output: 65536,
        vision: true,
        reasoning: "low,medium,high,xhigh",
      },
      "gemma-llama": {
        slug: "gemma-llama",
        engine: "llamacpp",
        alias: "Gemma-4-31B-it-ARA-Heretic-Q8_0",
        name: "Gemma-4-31B (llama.cpp)",
        context: 131072,
        max_output: 32768,
        vision: false,
        reasoning: "",
      },
    }),
    "utf8",
  )

  let state = { mode: "unloaded" }
  const seenRequests = []
  const srv = await startMockServer(async (req, res) => {
    const chunks = []
    for await (const c of req) chunks.push(c)
    const bodyText = Buffer.concat(chunks).toString("utf8")
    seenRequests.push({
      method: req.method,
      url: req.url,
      auth: req.headers.authorization || "",
      xApiKey: req.headers["x-api-key"] || "",
      body: bodyText,
    })

    if (req.url === "/health") {
      if (state.mode === "unloaded") {
        res.writeHead(200, { "content-type": "application/json" })
        res.end(JSON.stringify({ status: "ok", loaded: false }))
        return
      }
      res.writeHead(200, { "content-type": "application/json" })
      res.end(JSON.stringify({ status: "ok", loaded: true }))
      return
    }

    if (req.url === "/v1/models") {
      if (state.mode === "llamacpp") {
        res.writeHead(200, { "content-type": "application/json" })
        res.end(
          JSON.stringify({
            data: [{ id: "Gemma-4-31B-it-ARA-Heretic-Q8_0", owned_by: "llamacpp", meta: { n_ctx: 131072 } }],
          }),
        )
        return
      }
      if (state.mode === "strata") {
        res.writeHead(200, { "content-type": "application/json" })
        res.end(
          JSON.stringify({
            data: [{ id: "Qwen3.8-Flash-Next-Heretic-2-Q8_0-Strata", owned_by: "strata", context_length: 262144 }],
          }),
        )
        return
      }
      res.writeHead(200, { "content-type": "application/json" })
      res.end(JSON.stringify({ data: [] }))
      return
    }

    if (req.url === "/v1/chat/completions" || req.url === "/v1/responses" || req.url === "/v1/messages") {
      res.writeHead(200, { "content-type": "text/event-stream" })
      res.write(`data: ${JSON.stringify({ ok: true, path: req.url })}\n\n`)
      res.write("data: [DONE]\n\n")
      res.end()
      return
    }

    res.writeHead(404)
    res.end()
  })

  try {
    const plugin = createPlugin({
      env: {
        COLAB_YOGA_LOCAL_URL: srv.url,
        COLAB_YOGA_RUNNERS: runnersFile,
        LOCALAPPDATA: tmp.dir,
      },
      home: tmp.dir,
      pluginDir: tmp.dir,
      probeTimeoutMs: 1500,
    })

    // 1. config() never pre-seeds static models, and auth.icon embeds the original bundled PNG logo.
    const cfg = {}
    await plugin.config(cfg)
    assert.deepEqual(cfg.provider[PROVIDER_ID].models, {})
    assert.match(plugin.auth.icon, /^data:image\/png;base64,/)

    // 2. Keyless auto-detect sign-in works with zero prompts.
    const autoAuth = await plugin.auth.methods[0].authorize()
    assert.equal(autoAuth.type, "success")
    assert.equal(autoAuth.key, "auto")

    // 3. Unloaded -> empty plain object, NOT fellBack.
    const emptyModels = await plugin.provider.models(cfg.provider[PROVIDER_ID], { auth: autoAuth })
    assert.deepEqual(emptyModels, {})
    assert.notEqual(emptyModels, cfg.provider[PROVIDER_ID].models)
    assert.equal(emptyModels[Symbol.for("magpie.fellBack")], undefined)

    // 4. Load llama.cpp model -> only that 1 model, Chat + Anthropic (no Responses so Codex uses Chat).
    state.mode = "llamacpp"
    const llamaModels = await plugin.provider.models(cfg.provider[PROVIDER_ID], { auth: autoAuth })
    assert.deepEqual(Object.keys(llamaModels), ["Gemma-4-31B-it-ARA-Heretic-Q8_0"])
    const gm = llamaModels["Gemma-4-31B-it-ARA-Heretic-Q8_0"]
    assert.equal(gm.name, "Gemma-4-31B (llama.cpp)")
    assert.equal(gm.limit.context, 131072)
    assert.equal(gm.limit.output, 32768)
    assert.equal(gm.capabilities.input.image, false)
    assert.equal(gm.capabilities.reasoning, false)
    assert.deepEqual(gm.variants, {})
    assert.deepEqual(gm.also, ["@ai-sdk/anthropic"])
    assert.equal(gm.free, true)

    // 5. Hot-swap to Strata model -> Gemma disappears, only Strata model exposed with Chat+Responses+Anthropic.
    state.mode = "strata"
    const strataModels = await plugin.provider.models(cfg.provider[PROVIDER_ID], { auth: autoAuth })
    assert.deepEqual(Object.keys(strataModels), ["Qwen3.8-Flash-Next-Heretic-2-Q8_0-Strata"])
    const sm = strataModels["Qwen3.8-Flash-Next-Heretic-2-Q8_0-Strata"]
    assert.equal(sm.limit.context, 262144)
    assert.equal(sm.limit.output, 65536)
    assert.equal(sm.capabilities.input.image, true)
    assert.equal(sm.capabilities.reasoning, true)
    assert.deepEqual(Object.keys(sm.variants), ["low", "medium", "high", "xhigh"])
    assert.deepEqual(sm.also, ["@ai-sdk/openai", "@ai-sdk/anthropic"])

    // 6. Loader proxies streaming Chat/Responses/Anthropic and strips placeholder loopback auth.
    const loaded = await plugin.auth.loader(async () => autoAuth)
    assert.equal(loaded.baseURL, VIRTUAL_BASE)
    const chatRes = await loaded.fetch(`${VIRTUAL_BASE}/chat/completions`, {
      method: "POST",
      headers: { authorization: "Bearer colab-yoga", "content-type": "application/json" },
      body: JSON.stringify({ model: sm.id, stream: true }),
    })
    assert.equal(chatRes.status, 200)
    const sse = await chatRes.text()
    assert.match(sse, /\/v1\/chat\/completions/)
    const lastReq = seenRequests[seenRequests.length - 1]
    assert.equal(lastReq.auth, "")

    const respRes = await loaded.fetch(`${VIRTUAL_BASE}/responses`, {
      method: "POST",
      headers: { authorization: "Bearer colab-yoga", "content-type": "application/json" },
      body: JSON.stringify({ model: sm.id }),
    })
    assert.equal(respRes.status, 200)
    assert.match(await respRes.text(), /\/v1\/responses/)

    const msgRes = await loaded.fetch(`${VIRTUAL_BASE}/messages`, {
      method: "POST",
      headers: { "x-api-key": "colab-yoga", "content-type": "application/json" },
      body: JSON.stringify({ model: sm.id }),
    })
    assert.equal(msgRes.status, 200)
    assert.match(await msgRes.text(), /\/v1\/messages/)

    // 7. Unload -> immediately back to 0 models.
    state.mode = "unloaded"
    const cleared = await plugin.provider.models(cfg.provider[PROVIDER_ID], { auth: autoAuth })
    assert.deepEqual(cleared, {})
    assert.equal(cleared[Symbol.for("magpie.fellBack")], undefined)

    // 8. Inference request while unloaded returns clear 503.
    const errRes = await loaded.fetch(`${VIRTUAL_BASE}/chat/completions`, {
      method: "POST",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({ model: sm.id }),
    })
    assert.equal(errRes.status, 503)
    const errBody = await errRes.json()
    assert.equal(errBody.error.type, "unavailable_error")
  } finally {
    await srv.close()
    tmp.cleanup()
  }
})

test("standalone llama-server without runners reads /v1/models and /props metadata + custom auth key", async () => {
  const tmp = makeTempEnv()
  const authHeaders = []
  const srv = await startMockServer((req, res) => {
    authHeaders.push({ url: req.url, auth: req.headers.authorization || "", xApiKey: req.headers["x-api-key"] || "" })
    if (req.url === "/health") {
      res.writeHead(200, { "content-type": "application/json" })
      res.end(JSON.stringify({ status: "ok" }))
      return
    }
    if (req.url === "/v1/models") {
      res.writeHead(200, { "content-type": "application/json" })
      res.end(
        JSON.stringify({
          data: [
            {
              id: "Custom-GGUF-Model",
              owned_by: "llamacpp",
              meta: { n_ctx: 196608 },
              architecture: { input_modalities: ["text", "image"] },
            },
          ],
        }),
      )
      return
    }
    if (req.url === "/props") {
      res.writeHead(200, { "content-type": "application/json" })
      res.end(
        JSON.stringify({
          chat_template_caps: {
            supports_reasoning_effort: true,
            reasoning_effort_levels: ["low", "medium", "high"],
            reasoning_effort_rejected: ["low"],
          },
        }),
      )
      return
    }
    if (req.url === "/v1/messages") {
      res.writeHead(200, { "content-type": "application/json" })
      res.end(JSON.stringify({ ok: true }))
      return
    }
    res.writeHead(404)
    res.end()
  })

  try {
    const plugin = createPlugin({
      env: { LOCALAPPDATA: tmp.dir },
      home: tmp.dir,
      pluginDir: tmp.dir,
      probeTimeoutMs: 1500,
    })

    // Custom URL auth method (Method 1)
    const customAuth = await plugin.auth.methods[1].authorize({
      baseURL: `${srv.url}/v1`,
      apiKey: "secret-test-key",
    })
    assert.equal(customAuth.type, "success")
    assert.equal(customAuth.metadata.baseURL, srv.url)
    assert.equal(customAuth.key, "secret-test-key")

    // Custom auth ignores auto-detect candidates and only uses explicit endpoint.
    const eps = resolveEndpoints({ auth: customAuth, env: { COLAB_LLM_URL: "http://127.0.0.1:9" }, home: tmp.dir })
    assert.deepEqual(
      eps.map((e) => [e.baseURL, e.apiKey]),
      [[srv.url, "secret-test-key"]],
    )

    const models = await plugin.provider.models({ models: {} }, { auth: customAuth })
    assert.deepEqual(Object.keys(models), ["Custom-GGUF-Model"])
    const m = models["Custom-GGUF-Model"]
    assert.equal(m.limit.context, 196608)
    assert.equal(m.limit.output, 65536)
    assert.equal(m.capabilities.input.image, true)
    assert.equal(m.capabilities.reasoning, true)
    assert.deepEqual(Object.keys(m.variants), ["medium", "high"])

    // Custom key is forwarded on Anthropic Messages requests too.
    const loaded = await plugin.auth.loader(async () => customAuth)
    const res = await loaded.fetch(`${VIRTUAL_BASE}/messages`, {
      method: "POST",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({ model: "Custom-GGUF-Model" }),
    })
    assert.equal(res.status, 200)
    const last = authHeaders[authHeaders.length - 1]
    assert.equal(last.auth, "Bearer secret-test-key")
    assert.equal(last.xApiKey, "secret-test-key")
  } finally {
    await srv.close()
    tmp.cleanup()
  }
})

test("loadRunnersMetadata extracts Tailscale FQDN and API_KEY safely without leaking placeholders", () => {
  const tmp = makeTempEnv()
  try {
    const f = path.join(tmp.dir, "colab_kernel_runners.json")
    fs.writeFileSync(
      f,
      JSON.stringify({
        demo: {
          slug: "demo",
          alias: "Demo-Model",
          code: 'SERVICE_FQDN = "demo.example.ts.net"\nAPI_KEY = "tok-123"\n',
          files: [{ name: "mmproj.gguf", role: "mmproj" }],
        },
      }),
      "utf8",
    )
    const meta = loadRunnersMetadata({ env: { COLAB_YOGA_RUNNERS: f, LOCALAPPDATA: tmp.dir }, home: tmp.dir })
    assert.equal(meta.tailnetFQDN, "demo.example.ts.net")
    assert.equal(meta.apiKey, "tok-123")
    assert.equal(meta.byAlias.get("Demo-Model")?.mmproj, true)
    assert.equal(rewriteUpstreamURL(`${VIRTUAL_BASE}/chat/completions?foo=1`, "http://demo.example.ts.net:443"), "http://demo.example.ts.net:443/v1/chat/completions?foo=1")
  } finally {
    tmp.cleanup()
  }
})
