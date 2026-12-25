# magpie-colab-yoga

Native [Magpie](https://usemagpie.ai) provider plugin for [Colab-yoga](https://github.com/incredible404-rgb/Colab-yoga) and [colab-gpu-llm-service](https://github.com/incredible404-rgb/colab-gpu-llm-service).

## Why a native plugin

A Colab GPU runs **0 or 1 model at a time**. Instead of external scripts mutating Magpie's `providers.json` and `settings.json` (which races with the Magpie UI and cloud sync), this plugin lets Magpie discover the active model natively:

- **Offline / unloaded**: exposes **0 models** cleanly — no stale preset clutter in agents.
- **Loaded**: exposes **only the 1 loaded model** with its real alias, display name, exact context window, max output, vision capability, reasoning levels, and zero API cost.
- **Engine-aware protocols**:
  - `Strata` models declare Chat + Responses + Anthropic Messages natively.
  - `llama.cpp` models declare Chat + Anthropic Messages natively and let Magpie translate Codex Responses via Chat (avoiding `llama-server` dropping custom `apply_patch` tools).
- **Zero writes to `providers.json` or `settings.json`**.

## Quick start

### Option 1: From Colab-yoga (one click)

Open Colab-yoga → **接入… (Connect)** → click **添加 (Add)** next to **Magpie**. Colab-yoga installs this bundled plugin and enables its zero-config auto-detect mode automatically.

### Option 2: Command line (Colab-yoga or standalone `colab-gpu-llm-service`)

```sh
magpie plugin add /path/to/plugins/magpie-colab-yoga
magpie plugin login colab-yoga 1
```

Pass `1` for non-interactive zero-config auto-detect (local `http://127.0.0.1:3427` with automatic Tailscale fallback), or omit `1` to pick interactively between auto-detect and **Custom endpoint URL** for any Tailscale / remote `llama-server` or `Strata` endpoint.

### Environment overrides (optional, for standalone setups)

| Variable | Purpose |
|---|---|
| `COLAB_LLM_URL` | Explicit endpoint URL (e.g. `http://qwen.<tailnet>.ts.net:443`) |
| `COLAB_LLM_API_KEY` / `LLAMA_API_KEY` | Bearer key for remote/Tailscale endpoints |
| `TAILNET_FQDN` | Tailscale service FQDN (resolved to `http://<fqdn>:443`) |
| `COLAB_LLM_SECRETS` | Path to a `colab-gpu-llm-service` `.secrets.json` |
| `COLAB_YOGA_RUNNERS` / `COLAB_YOGA_DIR` | Path to `colab_kernel_runners.json` for rich model metadata |

## Refreshing after model load/unload

Click **Fetch models / 拉取模型列表** on the **Colab-yoga** provider in Magpie (or run `magpie provider refresh colab-yoga`). Magpie also re-lists plugin providers automatically in the background.
