---
name: colab-yoga
description: Manage Colab-yoga on Windows or macOS. Install and connect agents, check Google Colab GPU status and compute units, wake or release a runtime, manage GGUF models, switch models, set idle time or recover an unreachable chat. 中文关键词包括托盘、接入、唤醒、抢机、释放、余额、CU、续时、添加或切换模型。
---

# Colab-yoga

Colab-yoga is a tray / menu-bar console (`Colab-yoga.exe` on Windows, `Colab-yoga.app` on macOS) plus a command-line bridge that manage one Colab GPU runtime: what it costs, which model runs on `:8081` (`llama-server` or `Strata`), whether each way in works, and releasing it when idle. While it runs, the model is at one address on this PC, `http://127.0.0.1:3427`.

The package includes the model tools it needs from **colab-gpu-llm-service**. Use Colab-yoga to start a fresh machine, add a GGUF from a link, or load an exported model. The same work without a window is that project's command line tool, `colab-llm`: use it when the user wants the terminal, and use Colab-yoga for a machine Colab-yoga started.

The account needs a positive compute unit balance: Colab does not allow this kind of use to free users, and a used-up balance falls back to their rules. Never use several accounts to get around a limit, and never write a loop of your own that asks for machines.

`<app>` below is the folder holding `Colab-yoga.exe` / `Colab-yoga.app`, `runtime/` and `bridge/` (the release zip also holds this skill under `skills/colab-yoga/`): `%LOCALAPPDATA%\Programs\Colab-yoga` (Windows) or `~/Library/Application Support/Programs/Colab-yoga` (macOS) for an install, or wherever the release zip was unpacked. Settings and state live in `%LOCALAPPDATA%\Colab-yoga\` (Windows) or `~/Library/Application Support/Colab-yoga/` (macOS).

## Install

1. Prefer the release: download `Colab-yoga-<version>-mygo-windows-amd64.zip` (Windows) or `Colab-yoga-<version>-mygo-darwin-arm64.zip` (macOS Apple Silicon) and its `.sha256` from https://github.com/incredible404-rgb/Colab-yoga/releases, check the hash, unpack anywhere, and run `Colab-yoga.exe` or open `Colab-yoga.app` (on macOS, run `xattr -cr Colab-yoga` first if Gatekeeper blocks it). Done when the tray / menu-bar icon shows. No Python install is needed; keep the folder whole. If the Releases page has no zip yet, install from source (step 2).
2. From source: `git clone` the repo, then `py -3 tools/install.py` on Windows (needs Go 1.27+, PowerShell 7, Python 3.10+ with pip) or `python3 tools/install.py` on macOS arm64 (needs Go 1.27+). Done when it prints `bridge verified OK`.
3. The model list comes with the release: the console makes `colab_kernel_runners.json` in `%LOCALAPPDATA%\Colab-yoga\` (Windows) or `~/Library/Application Support/Colab-yoga/` (macOS) on its first start; without the console, `<py> <bridge> model_init` does. A clone of colab-gpu-llm-service exports its own list there, which is then left alone.
4. To let an agent manage the machine, keep the console running in the tray. Connect via Streamable HTTP at `http://127.0.0.1:3427/mcp` with no token. In **接入…**, use **重新检测** to check the route and **添加** to register it. For manual setup run just the corresponding command in the user's environment.

   ```sh
   claude mcp add --scope user --transport http colab-yoga http://127.0.0.1:3427/mcp
   codex mcp add colab-yoga --url http://127.0.0.1:3427/mcp
   opencode mcp add colab-yoga --url http://127.0.0.1:3427/mcp
   ```

   Reopen the client. Verify with `status` and `list_models` without renting a GPU. Model clients use `http://127.0.0.1:3427/v1` for OpenAI or `http://127.0.0.1:3427` for Anthropic, model `colab` and a placeholder key. On Windows, a separate process can keep serving the model during a console restart.
5. Tailscale (other devices), the local MCP that lets the cloud's model work on this PC (needs Node.js, Pi and Tailscale) and Magpie are optional. `mcp_bridge.configured` false in `GET /api/status` means that forwarding is off by choice.

For the tray and Windows taskbar icon, use `set_appearance` with `style` set to `black` (blue ring) or `warm` (terracotta ring). Both light and dark modes share the style's icon. Choosing a style resets custom colors and title settings, so use `mode` alone to switch between light and dark.

## Bind the Google account (needs the human)

Run `auth_status` first. If it already says `"logged_in": true`, do not bind again: the Google token (the colab CLI's OS keyring entry) is shared with colab-gpu-llm-service, which is already using it. Bind only when `logged_in` is false, or the user wants a different account. `ok:false` with `retryable:true` means temporary network verification failure after bounded retries: keep the last known account and billing state, then retry later. `reauth_required:true` offers binding again for unusable local credentials or an OAuth client mismatch without clearing the last balance or assignments.

1. `"<py>" -X utf8 "<app>/bridge/colab_yoga_bridge.py" auth_url` (where `<py>` is `<app>\runtime\python.exe` on Windows or `<app>/runtime/bin/python3` on macOS) prints `{"ok": true, "auth_url": ...}`. Give the user that link; they authorise in their browser and copy the code shown.
2. Pass the code they paste back: `... colab_yoga_bridge.py auth_code <code>`. Done when it answers `"logged_in": true`. The code is single-use and secret: pass it straight through, never log or repeat it. Authorising the same account again keeps the running sessions; for a different account only the session records it does not hold are dropped.

The console does the same with a button: its sign-in page when no account is bound, and afterwards the account menu at the foot of the left rail (换号 / switch account).

## Operate through MCP

- Start with `status`. Read `account.active_assignments`, `account.burning_cu_per_hour`, `machine.keep_mode` and `model.state`. When `account.stale` is true, billing is unconfirmed. A machine in `unreachable` can still be billed. Recover its address before considering another allocation.
- Only the user can enable **允许 agent 唤醒和释放**. Respect their instructions for spending and interruptions. `wake` rents a GPU. `release` stops **all** assignments, including other notebooks. Follow a wake, a pending grab or its cancellation with `status`. Confirm a release only on a fresh account reading with zero assignments.
- Pick the exact `id` from `list_models` for `load_model`. Switching cuts off current chats. Follow the requested ID with `status` and `wait_seconds` (0–50). Use the returned `api` once that model is ready. Retry a pending `checking_api`, and report `api_unavailable` or `last_notice` if the route fails. A load in progress survives reopening the console.
- `keep` accepts `idle_minutes` of 15, 30 or 60 for an idle policy. Preserve the user's fixed deadline or hold. While `machine.keep_pending` is true the previous timer can still apply. Check `status` again before relying on the new countdown.

## Operate through the bridge

Use the CLI when MCP is unavailable and the action is authorized.

`<py>` is `<app>\runtime\python.exe -X utf8` on Windows or `<app>/runtime/bin/python3 -X utf8` on macOS; `<bridge>` is `<app>/bridge/colab_yoga_bridge.py`. Every bridge command prints one JSON object as its last line (read `ok` first, then the fields), with two exceptions: `wake` prints text lines (below), and `keeper` is a long-running daemon that prints JSON only when one is already running.

| Want | Command (`<py> <bridge> …`) | Read |
|---|---|---|
| Account, balance, billing | `auth_status` | `logged_in`, `paid_balance` (CU), `burn_rate_hourly`, `active_assignments`, `sessions[].accelerator`, `credits[]` (soonest to expire first: `left` CU, `expires` as Unix time; worked out, not reported by Colab, and with `after` 0 only the latest it can be) |
| Say when the units on the account arrived, when `credits[]` has a lot with `after` 0 | `credits --lot 2026-01-31=500`, one `--lot` for every arrival since the oldest named (plan renewals, purchases) | `ok`, `credits[]`. Local record only |
| Start a GPU and deploy the server | `wake --gpu G4` (or `H100`, `A100`, `L4`, `T4`) | streams `WAKE_LOG:` lines; match by prefix: success is a line starting `WAKE_URL:` (the URL follows it, no space) and exit code 0, failure one starting `WAKE_ERROR:` and a non-zero exit code |
| The same when Colab has no free machine: keep asking until it has | `wake --gpu G4 --grab` | as `wake`, plus one `WAKE_GRAB: {…}` line per refusal; runs up to 6 hours |
| The same in the background, shown in the console and surviving its restarts | `grab_start --gpu G4`; `grab_status`; `grab_stop` | JSON; starting returns at once. Prefer this: the user sees it and can stop it. BILLING STARTS when a machine comes: ask the user first |
| The same, with a model loaded as soon as the machine is there | `wake --gpu G4 --load=<slug>` | as `wake`; a machine that is reused ignores it. Progress is in `GET /api/status` |
| Add a model from a Hugging Face link | `model_inspect <link>`, then `model_add <link> --choice=<id>` | `choices[]` with `fits` and `context`, `recommended`; then `slug`, `name`. Starts and downloads nothing |
| Take a model off the list | `model_remove <slug>` | `ok`. One that came with colab-gpu-llm-service can be put back: `model_list` (`removed[]`), `model_restore <slug>` |
| Give a running instance the new list, before loading an added model | `push_runners` | `state`: `sent`, or `idle` without an instance |
| How long the machine is kept | `keep idle --minutes=30`, `keep until --until=<unix time>` or `keep hold --cap=<CU>`, with `--endpoint=<sessions[].endpoint>`; without it, for the next machine | `ok`, `choice`. `hold` never releases; `--cap` only reminds |
| Find a lost server URL and token | `discover_url` | `url`, `app_alive`, `token_saved` |
| Release every runtime | `stop_all` | `active_assignments` back to 0, `burn_rate_hourly` 0 |

Choose a GPU that fits the selected model and context. Plain `wake` can give back a machine of a different type before requesting another. To avoid replacing a machine, use `wake_start --gpu <type> --expect-endpoint=<endpoint>` to redeploy on that exact assignment, or `--expect-endpoint=` for a fresh allocation only. A mismatch stops before renting or releasing. Use `grab_status` to see the worker's `id`, `kind` (`wake`, `redeploy`, `grab`), `alive` and final `exit`. Only `grab` accepts `grab_stop`. Check the account again after stopping. On deployment failure the bridge tries to release a machine it just rented and leaves a reused one running.

A foreground `wake` takes minutes. Watch for the `WAKE_URL:` prefix. On success the independent keeper should be running. Check its heartbeat before relying on it.

With the server URL, `GET /health` returns only minimal liveness and idle fields. `GET /api/status` returns GPU, VRAM, model, idle timer, load progress and logs. Every call takes the pass that `gateway` gives and, for full status and every POST, the server's token as `X-Colab-Yoga-Token` (how: references/api.md); the token is the `token` field of `%LOCALAPPDATA%\Colab-yoga\server_token.json`, written by `wake` and refreshed by `discover_url`. The console attaches it automatically. A 401 means that file is missing or stale: run `discover_url`, then retry once. Never print or log the token. Methods, bodies, answers and the status fields are in [references/api.md](references/api.md) in this skill folder; read it before calling anything but `status` and `touch`.

## Liveness

A detached keeper (`colab_yoga_bridge.py keeper`) keeps the runtime alive with a short kernel execution every 30 s and releases it once the server's idle countdown reaches zero; closing the console does not stop it. Both the console and `wake` start it. Chats from the web UI, Magpie and MCP count as use. If the user says a runtime vanished, check `auth_status` then the keeper state in `%LOCALAPPDATA%\Colab-yoga\keeper.json` (`exit_reason`).

## What a session actually cost

Colab deducts about every 5 minutes, so the balance moves in steps. While a runtime runs, the keeper records each step in `%LOCALAPPDATA%\Colab-yoga\ledger.json`: `session.start_balance` minus `balance` is what this session has been charged (`session.exact` false means the balance before it started was not seen, so the real figure is at least that), and `session.points` are `[unix time, balance]` per step. A rate is only meaningful across three or more steps. Quote these, not `session_cu_used` (an uptime × price estimate).

Past sessions are in `history.json` beside it: `sessions[]` with `start`, `end`, `gpu`, `spent` (CU), `exact`, `why` (`idle_release`, `until_release`, `released`, `no_assignment`, or empty when nobody saw it end) and, when known, `use` (seconds of inference, loading and idling). What the running session's time went to is `use` in `GET /api/status`. The files are the bridge's: read them, never write them.

## Verify

After any action, verify the result through MCP `status`, or read `auth_status` for billing and `GET /api/status` for the model and idle timer. Quote any unconfirmed state explicitly.
