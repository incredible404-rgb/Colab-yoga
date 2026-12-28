# Colab-yoga server HTTP API

This file is the single reference for the API (the repo's `docs/architecture.md` points here). It ships inside the skill folder and in the release zip under `skills\colab-yoga\references\`, so an agent can read it without the repo.

The server runs on the Colab VM and is reached through Colab's own port proxy. `<py> <bridge> gateway` answers with its `url`, a `pass` for the proxy and how many seconds it holds (`expires_in`, about an hour). Both the pass and the token below are secrets: never print, log or paste them. All bodies and answers are JSON. While the console runs, its MCP server does all of this without either.

## Authentication

Every call needs `X-Colab-Runtime-Proxy-Token: <pass>` for the proxy, which answers `404` without it. Every call except `GET /health` also needs the server's token as `X-Colab-Yoga-Token: <token>` (the proxy drops `Authorization`; inside the VM `Authorization: Bearer <token>` works as well). Without it, or with a wrong token, the answer is `401 {"detail": "unauthorized"}`. Full status includes console logs and task messages and is private.

The token is the `token` field of `%LOCALAPPDATA%\Colab-yoga\server_token.json`, written by `wake` and refreshed by `discover_url`. A 401 with the token you have usually means the server was redeployed from elsewhere: run `discover_url`, re-read the file, retry once. Never print, log or paste the token. A loopback source is not exempt.

## Endpoints

| Method | Path | Auth | Body | Effect and answer |
|---|---|---|---|---|
| GET | `/health` | none | | Only `ok`, `idle_seconds` (since the last use), `idle_timeout_minutes`, `idle_remaining_seconds`, `is_downloading`, `is_loading_vram`, `llm_online` (`llm_server.state` is `ready`); reading it does not extend the idle timer. |
| any | `/llm/<path>` | Bearer | as the model's server takes it | Passed on to `:8081` as `/<path>` and back: `/llm/v1/chat/completions` is the model's. Event streams get a 4 KiB comment after each event. `503` when no model is loaded. On the PC use the console's `http://127.0.0.1:3427` instead, which goes here by itself. |
| GET | `/api/status` | Bearer | | The full status object below, including logs. Compressed with gzip when the request's `Accept-Encoding` takes it and the body is 1 KB or more. |
| POST | `/api/load_model` | Bearer | `{"model_id":"<slug>", "context_length":8192, "hf_token":"<optional>", "runners_sha":"<optional>"}` | Only `model_id` is required (400 if missing). Loading replaces the current model and interrupts chats. Optional context is clamped to 4096..262144. The runner receives `hf_token` as `HF_TOKEN`. Follow the returned status until the requested model serves. See conflicts below. |
| POST | `/api/unload_model` | Bearer | `{"model_id": "<slug, optional>"}` | Stops `:8081`, also when it is `stuck`, and a boot still running, then returns the status; a load may follow at once. A load that has not ended within 10 s of being cancelled still shows as `is_loading_vram`, and `task_message` says that it is being stopped. A `model_id` that is not the served one is a no-op, unless a model is being loaded. |
| POST | `/api/touch` | Bearer | `{}` | Resets the idle countdown. Returns the status. |
| POST | `/api/config_idle` | Bearer | `{"idle_timeout_minutes": <int>}` | Sets the automatic-release timeout (default 30). `0` (negatives become 0) turns it off, so the runtime bills until someone releases it. Also resets the countdown. The keeper sets this from the choice made with the bridge command `keep`, so use that to change it for good. Returns the status. |
| POST | `/api/disconnect` | Bearer | `{}` | Releases this runtime now, ending every chat on it. Returns `{"ok": true|false, "message": "..."}`. |

Since server 1.5.1, supply the expected `runners_sha` to bind a load to the exact export. An unreadable or different file or a missing target returns 409 before switching. An in-progress load of the same ID returns its progress. A different target returns 409 and leaves that load running. The server also returns 409 if an unload cannot finish within 10 seconds. Check status and the list before retrying. Older servers lack the revision check.

## Status fields

`GET /api/status` (and the POSTs that return it) answer one object. The console's `Status` struct reads exactly these:

- `server_version`
- `runners_sha` identifies the list on the VM (first 16 hex digits of the file’s SHA-256, empty when unavailable). Compare it with the value returned by `push_runners`.
- `gpu_name`, `vram_used_gb`, `vram_total_gb`, `ram_used_gb`, `ram_total_gb`, `disk_used_gb`, `disk_total_gb`
- `uptime_seconds` (since the runtime's first Jupyter "Kernel started"), `session_cu_used`, `cu_burn_rate_per_hour` (both from a per-GPU price table, an estimate; what was actually charged is in `ledger.json`, see SKILL.md)
- `idle_timeout_minutes`, `idle_remaining_seconds` (-1 when the automatic release is off)
- `loaded_model_ids`, `context_length`
- `is_downloading`, `is_loading_vram`, `task_progress`, `task_message`, `console_lines`. `loading_model_id` names the target during a load since 1.5.1. It is absent when idle and never appears in `/health`.
- `use`: `{"busy_s", "loading_s", "idle_s"}`, whole seconds of this runtime by what it did. Every 5 s the time since the last look goes to one of them: a download or load first, else inference, else idle; one look counts for 30 s at most. The time before the server's first look is `loading_s`. The same object is in `/content/colab_yoga_use.json` on the VM, at most about 30 s old, and a server started anew goes on from it. Servers before 1.4.0 have no `use`
- `llm_server`: `{state, online, alias, model_id, slots_total, slots_busy, n_ctx_per_slot, tokens_seen, last_active_age_s, mcp_bridge: {listening, owner, reachable, error, configured, checked_age_s}}`; `mcp_bridge.configured` (bool) is true when the runners file sets a `local_tailscale_ip` to forward the MCP to, and false means forwarding is off by choice, not a fault

`llm_server.model_id` is the runner slug whose `alias` llama-server reports on `:8081`, and `""` when that alias is not in the runners file; `loaded_model_ids` then lists the alias instead.

`llm_server.state` (since 1.4.0) is one of:

| `state` | Meaning |
|---|---|
| `off` | Nothing listens on `:8081`, or Strata runs there without a model |
| `starting` | A model is being loaded, or `:8081` answers `/health` with 503 |
| `ready` | A model serves |
| `stuck` | Its processes are there, but `/health` has timed out for 30 s. `alias`, `model_id` and `loaded_model_ids` still name the model. Load it again, or another. It does not count as use: the idle countdown goes on |

`llm_server.online` is `state == "ready"`. Shorter silences keep the state from before. No probe asks for inference.

`is_loading_vram` ends as soon as the model serves. Its boot script may go on for a while (warm-up, giving memory back); its lines still arrive in `console_lines`, and a new load or an unload ends it. The files of other models stay on the VM's disk while 30 GB remain free beside what the new model still has to download, so that switching back downloads less; the least recently used go first.

The GPU/RAM/disk telemetry and the `:8081` probe are cached for about 2 s, so polling faster than that returns the same numbers. A status call never waits for the probe: it returns the last result, at most a few seconds old, and has a new one fetched for the next call; the idle countdown, load progress and console lines are live.

## Example (PowerShell)

```powershell
$way  = & "<app>\runtime\python.exe" -s -X utf8 "<app>\bridge\colab_yoga_bridge.py" gateway | ConvertFrom-Json
$tok  = (Get-Content "$env:LOCALAPPDATA\Colab-yoga\server_token.json" -Raw | ConvertFrom-Json).token
$h    = @{'X-Colab-Runtime-Proxy-Token' = $way.pass; 'X-Colab-Yoga-Token' = $tok}
Invoke-RestMethod "$($way.url)/api/status" -Headers $h
Invoke-RestMethod "$($way.url)/api/touch" -Method Post -Body '{}' -ContentType 'application/json' -Headers $h
```
