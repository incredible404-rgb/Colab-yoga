# <img src="console/resources/icon.png" width="36" height="36" align="top" alt="Colab-yoga" /> Colab-yoga

[简体中文](README.md) | English

[![CI](https://github.com/incredible404-rgb/Colab-yoga/actions/workflows/ci.yml/badge.svg)](https://github.com/incredible404-rgb/Colab-yoga/actions/workflows/ci.yml) [![Listed on Awesome MyGo](https://awesomemygo.dev/badge.svg)](https://awesomemygo.dev/apps/colab-yoga)

A system tray console for self-hosted LLMs on paid Google Colab GPUs: wake or release the instance in one click, keep an eye on your balance and on whether each endpoint is reachable, and let it shut down on its own when nobody is using it.

Run your own large language models on paid Google Colab GPUs (default: G4 · RTX PRO 6000 96 GB, natively supporting both `llama.cpp` and `Strata` runners) and expose `:8081` over Tailscale to web chat, Magpie, and the local MCP bridge. Chat traffic does not pass through Colab-yoga; Colab-yoga only manages the GPU: how much it costs, which model is running, whether each entrypoint is reachable, keeping the instance alive while in use, and releasing it automatically when idle.

![Colab-yoga UI & Non-linear Motion](docs/motion.gif)

| Dark theme (default) | Light theme (Oklab crossfade) |
|---|---|
| ![Dark dashboard](docs/dashboard-dark.png) | ![Light dashboard](docs/dashboard-light.png) |

The model runtime itself (`colab_kernel` startup script, model catalog, Chinese thinking-template patches, and local MCP service) lives in the `colab-gpu-llm-service` repository, not here. The console's model list is whatever the exported `colab_kernel_runners.json` holds, so models you add yourself show up too.

## Implemented features

- GPU and models: wake, load and switch models, extend, release, independent keepalive, and idle shutdown.
- Expiring compute units: the balance is kept by arrival, and the bill card shows how much expires first, on which day, and the daily use that wastes none. Colab reports no such breakdown; it is worked out from "90 days from arrival, soonest to expire is used first". Units that were there before the console only have a latest day; 每一批 (every lot) on the card is where to say when they arrived.
- Where it went: the bill card splits what this session was actually charged into inference, getting ready and loading, and idle. Every session leaves a record of what it used and why it ended; **往次** (past sessions) shows the last 10 and the past 7 days. The record stays on this computer.
- Status and usage: balance, burn rate, VRAM, inference slots, and connectivity for web chat, API, Magpie, and local MCP. A model that is loading, one that serves and one that no longer answers are told apart.
- Local MCP: automatic start on wake, recovery checks every 60 seconds while a GPU session is active, and safe shutdown when the last session ends.
- Manual fallback: the MCP card's **Start** button also works with no GPU. It runs in the background, prevents duplicate clicks, and shows failures with a retry action, using the existing components and motion.
- Native UI: system tray, dark and light palettes, spring motion, press feedback, and reduced motion. Not connected, it draws no frames at all; connected, only for a new sample in the hardware charts, a change of state, or a load.

## Components

| Directory | Runs on | Role |
|---|---|---|
| `console/` | Local machine | `Colab-yoga.exe` (Windows) / `Colab-yoga.app` (macOS): native UI built with Go + [MyGo](https://github.com/egoist/mygo), resident in the system tray / menu bar |
| `bridge/` | Local machine | `colab_yoga_bridge.py`: Google account auth, wake, endpoint discovery, release, and background keepalive (`keeper`) |
| `server/` | Colab VM | `colab_yoga_server.py`: HTTP API, idle watchdog, and MCP forwarding; `vm_boot.py`: executed inside the VM kernel on wake |
| `tools/` | Local machine | `install.py`: checks, build, runtime and dependency setup, installation, shortcuts, and config migration; `package.py`: builds the portable release zip |

Conventions shared across components (directory layout, APIs, state fields, and keepalive rules) are documented in [docs/architecture.md](docs/architecture.md).

## Getting started (first model in 4 steps)

1. **Sign in**: unzip the portable package, run `Colab-yoga.exe` (Windows) or open `Colab-yoga.app` (macOS), and sign in with your Google account.
2. **Set up Tailscale**: configure a Tailscale Service once, as described in colab-gpu-llm-service; web chat, the API and MCP all use that address.
3. **Export the model list**: clone [colab-gpu-llm-service](https://github.com/incredible404-rgb/colab-gpu-llm-service), fill in the 4 required fields of `.secrets.json` (`api_key`, `ts_client_id`, `ts_client_secret`, `tailnet_fqdn`), and run `python -X utf8 scripts/colab_kernel.py --all` (`python3` on macOS). It writes `%LOCALAPPDATA%\Colab-yoga\colab_kernel_runners.json` (`~/Library/Application Support/Colab-yoga/colab_kernel_runners.json` on macOS) automatically, and the console lists the models right away.
4. **Use it**: back in the console, click **Wake G4**, load a model, then chat on the web or call the `/v1` API.

**Adding other models**: click **管理** (Manage) beside the model list and paste a Hugging Face link. It lists every version in the repository, says whether the G4 holds it and with how long a context, and recommends one; for a link to original weights it offers GGUF versions others have made. The model shows up in the list at once, and a running G4 gets the new list without being woken again. This only registers the model; the download happens on load.

**Removing models**: click **移除** in the same window, or right-click a model in the list. It only leaves the list; the one on the G4 has to be unloaded first. A model you added comes back by pasting its link again; one that came with colab-gpu-llm-service stays under **已移除** (Removed) at the foot of the window and can be put back at any time.

**Versions of one base model stand together**: quantisations and fine-tunes are traced through their Hugging Face model cards to the original model and share one card, with nothing to sort by hand. Click a multi-version card's header to collapse it (the choice is remembered, and a running or loading version still shows in one line while folded); click the star or right-click to pin a series or individual version, drag vertically (or use Move Up / Down in the menu) to reorder cards and versions, and hide either a whole series or a single version without removing it (restore in one click from the **已隐藏** drawer at the foot of the list).

Without colab-gpu-llm-service, Colab-yoga still signs in, wakes, keeps alive and releases instances on its own; there are just no models to load.

## Deployment

Two ways, and neither depends on another application's install directory: Colab-yoga brings its own Python runtime and dependencies. Supports **Windows 10/11 x64** and **macOS 13+ on Apple Silicon (`darwin-arm64`)**.

### Option 1: download the portable package

1. Download `Colab-yoga-<version>-mygo-windows-amd64.zip` or `Colab-yoga-<version>-mygo-darwin-arm64.zip` (with its `.sha256` next to it) from [Releases](https://github.com/incredible404-rgb/Colab-yoga/releases).
2. Unzip it anywhere and run `Colab-yoga.exe` (Windows) or open `Colab-yoga.app` (macOS; if Gatekeeper blocks a browser download, run `xattr -cr Colab-yoga` once). No separate Python install is needed. The whole folder can be moved as a unit; do not take `Colab-yoga.exe` / `Colab-yoga.app` out of it on its own.
3. Settings and state live in `%LOCALAPPDATA%\Colab-yoga` (Windows) or `~/Library/Application Support/Colab-yoga` (macOS), not in the unzipped folder. The package creates no shortcuts and writes nothing to the registry; delete the folder to uninstall.
4. The model list `colab_kernel_runners.json` (exported by colab-gpu-llm-service's `colab_kernel.py`, contains API keys) and the local MCP config `local_mcp_bridge.json` are both written to that config directory by default, and the console reads them from there, so the package works from any folder with no files to copy by hand; a file of the same name next to the app binary takes precedence. The package ships neither; without a model list the model library is empty and says how to export one.

**Update notice.** At most once a day the console asks GitHub for the version number of the latest release; when there is a newer one, a row "新版本 x.y.z" appears above the account at the bottom left and opens that release's page. It only tells you: nothing is downloaded or replaced on its own. Getting the new package and unpacking it over the old one is up to you, and settings and state are untouched. To stop the request, add `"updateCheck": "off"` to `settings.json`.

### Option 2: install from source

- **Windows 10/11 x64**: [Go](https://go.dev/dl/) 1.27+; [PowerShell 7](https://learn.microsoft.com/powershell/scripting/install/installing-powershell-on-windows) (`pwsh`, used for shortcuts and process handling); and [python.org](https://www.python.org/downloads/windows/) Python 3.10+ with pip.
- **macOS Apple Silicon (`arm64`)**: [Go](https://go.dev/dl/) 1.27+ (or `GOTOOLCHAIN=auto`) and `python3` (the bundled standalone CPython 3.12.10 brings its own `pip`, verified by SHA-256).

```bash
git clone https://github.com/incredible404-rgb/Colab-yoga.git
cd Colab-yoga
# Windows:
py -3 tools/install.py
# macOS:
python3 tools/install.py
```

That one command:

- runs the checks (syntax, `go vet`, Go tests, and the unit tests for bridge and server), then builds `Colab-yoga.exe` / `Colab-yoga.app`;
- downloads a pinned standalone CPython 3.12.10 into `<install>/runtime` (`%LOCALAPPDATA%\Programs\Colab-yoga\runtime` on Windows, `~/Library/Application Support/Programs/Colab-yoga/runtime` on macOS) and verifies its SHA-256; an existing `runtime/` is not downloaded again (offline, point `--embed-zip <file>` at the same archive);
- installs the dependencies into `site-packages/` from [bridge/requirements.txt](bridge/requirements.txt): pinned versions, every wheel hash-checked, binary wheels only, targeting CPython 3.12 (`win_amd64` or `macosx_arm64`);
- places `bridge/` and `server/`, creates shortcuts (Start menu + desktop `.lnk` on Windows, `~/Applications/Colab-yoga.app` symlink on macOS), and smoke-tests the bridge with the bundled runtime.

Running it again is an upgrade: unchanged dependencies are skipped, an unchanged `bridge/` leaves the live keeper running, and a running console hands off its live UI state via `--hotswap` before restarting. When only `console/` changed, pass `--console-only` for a ~2–3 s binary hot-swap without touching Python tests, shortcuts, or the live keeper. Add `--dry-run` to see what it would do, or `--root <dir>` to try it elsewhere.

### Build the portable package yourself

```bash
# Windows:
py -3 tools/package.py --out <a directory outside the repo>
# macOS:
python3 tools/package.py --out <a directory outside the repo>
```

It stages the package the same way an install does, in a temporary directory, zips it to `Colab-yoga-<version>-mygo-windows-amd64.zip` or `Colab-yoga-<version>-mygo-darwin-arm64.zip` (plus a `.sha256`), and audits the result: no `colab_kernel_runners.json`, `settings.json`, `keeper.json`, token or credential files, `.pyc` files, or key-shaped strings. If anything turns up, the zip is deleted and the build fails.

## Local MCP bridge

The local MCP and Magpie are both optional: when they are not installed or configured, their cards show a quiet note instead of errors.

The local MCP needs `scripts/local_mcp.py` and its neighboring `local_mcp.mjs` from [colab-gpu-llm-service](https://github.com/incredible404-rgb/colab-gpu-llm-service), plus Node.js and Pi; cloud forwarding also needs `local_tailscale_ip` set in the model list. By default the local MCP listens only on `127.0.0.1` and the configured `local_tailscale_ip`, never on the public LAN.

The console looks for `COLAB_LOCAL_MCP_SCRIPT`, the `script` field in `local_mcp_bridge.json` beside the exe, the `script` field in `%LOCALAPPDATA%\Colab-yoga\local_mcp_bridge.json` (written by `colab_kernel.py` on export), then `~/.agents/skills/colab-gpu-llm-service/scripts/local_mcp.py` (also accepting `~/.claude/skills/`). Usually there is nothing to write by hand; to point it somewhere yourself, use:

```json
{"script": "C:/tools/colab-gpu-llm-service/scripts/local_mcp.py"}
```

Wake starts the local bridge automatically and reuses a running instance. If it fails, choose **Start** on the dashboard's MCP card; this works without waking a GPU. Health checks verify the service identity. An unrelated listener on port 3426 is reported as a conflict and is left running. The card turns green only after a cloud-to-PC probe confirms reachability; local readiness, a disconnected cloud or a pending check stays gray. A confirmed release clears cached model/MCP health and rejects late results from probes started before release.

`local_mcp` directly reuses Pi's `read`, `write`, `edit`, and `bash` with the current Windows user's permissions. The working directory is a default, and other accessible paths remain available. Pi session skills, rules, and approval hooks are not loaded by this bridge. Its dedicated Bearer token stays in local `~/.config/colab-cli/local-mcp.json`; configure `Authorization` once in the WebUI's private client MCP settings. Real tokens are excluded from notebooks, runners, and public WebUI defaults. See the service repository for complete setup instructions.

![MCP conflict reason and retry action](docs/mcp-fallback.png)

## For agents

[skills/colab-yoga/SKILL.md](skills/colab-yoga/SKILL.md) is a skill for Claude Code, Codex and other agents: install, bind the account, wake / release, read balance and model, switch models. Copy the whole `skills/colab-yoga` folder (it includes `references/api.md`, the server API) into the agent's skills directory (e.g. `~/.claude/skills/` or `~/.agents/skills/`). The portable release zip carries the same folder under `skills\colab-yoga\`. Model deployment itself is covered by the skill that ships with [colab-gpu-llm-service](https://github.com/incredible404-rgb/colab-gpu-llm-service).

## Daily Usage

- Launch **Colab-yoga** from the Start menu or desktop shortcut. Only a single instance runs: launching it again brings the existing window to the front.
- Closing the window hides it to the system tray without affecting the GPU. The tray tooltip and the first line of its right-click menu say whether a GPU bills and when it will be released; the menu sets the idle time to 15, 30 or 60 minutes, opens web chat, extends time, releases the GPU (opens a confirmation prompt first), and quits.
- First-time setup: until a Google account is bound, the window is a sign-in page and nothing else. **Sign in with Google** opens your browser; after authorizing, paste the authorization code back. **Continue without signing in** opens the console anyway: the log and the server address work, while waking and the balance need an account. Once signed in, the account sits at the foot of the left rail, where its menu switches accounts, refreshes the balance, or signs out. The token is shared with colab-gpu-llm-service (the colab CLI's entry in the OS keyring: Windows Credential Manager / macOS Keychain; a `~/.config/colab-cli/token.json` from an older version is moved in and deleted), so if an account is already bound there is nothing to bind; authorizing the same account again leaves the running sessions alone.
- The steps of a session are in the top bar, left to right: **Wake G4** (its arrow picks another GPU) → **Load model** → **Open web chat** → **Keep alive** → **Release**. Only the next step is a filled button; a step that is done stays in place, dimmed and ticked; a button that cannot be used now is gray and says why under the pointer. The first click on **Load model** opens the library with the model loaded last time chosen, and a second click on the same button loads it; choose another in the list first to load that one instead. A wake and a model load show their progress stage by stage in the dashboard's **Current model** card; a failed wake stops at the stage that failed and says why.
- **Grabbing a machine**: when Colab has no free G4, choose **一直抢 G4** (keep grabbing) in the wake button's arrow menu, on the card of a failed wake, or on the **Connection** page. Colab holds a request it cannot fill for about 30 seconds before refusing it, so the next request follows at once and no gap is left. A machine that comes is deployed to and **starts billing** right away, with a system notification. Closing the window keeps grabbing; **停止抢** (stop) or quitting ends it, and it gives up after 6 hours. It never releases an instance you hold to change its type. An account that never used Colab in a browser must accept the terms once at colab.research.google.com, or every request is refused.
- **Load right after waking** (Connection → 服务就绪后): with **加载上次的模型** (load the last model) a new machine starts downloading the model used last as soon as it is yours, without waiting for its address and two clicks; that saves most when a machine is grabbed while you are away. The default is **等我选模型** (wait for me). It applies to newly allocated machines only. Load a model that needs authorization to download by hand: no Hugging Face token goes with the automatic load.
- **Where this session went, and past ones**: after 5 minutes the bill card shows how much went into inference, getting ready and loading, and idling, dividing the official charge by a look every 5 seconds at what the machine does. With no instance the same line shows the last session, what it used and why it ended, and **往次** opens the last 10. A "≥" means that a stretch was not seen, or that the last charge is not booked yet (about 7 minutes).
- The access address (the Tailscale Service host) is picked up from the scripts in the model list file (`SERVICE_FQDN` first, then any `*.ts.net` host). If it cannot be recognized, enter it by hand under **Connection → Access addresses**.
- **How long the GPU stays is your choice** (Connection → 留多久): released when idle (15, 30 or 60 minutes), kept until a time, or kept until you release it. The choice is for one machine: every new one starts with 30 idle minutes, and what you choose while there is none is used once, by the next. A machine you hold is not released for having no model, no use or a failed cloud service; only your release or Colab itself ends it (usually after about 12 hours, up to about 24 on Pro+).
- **So that it is not forgotten**, a held machine puts an orange mark on the tray icon, and notifications come at the CU line you set, after 1 hour without use (then less and less often), at 11 and 23 hours, and after 10 minutes without a heartbeat. They **only remind, never release**. Quitting the console asks first while a GPU bills.
- On Windows a scheduled task, `Colab-yoga keeper`, checks every 5 minutes and restarts a keeper that died; it is removed when no instance is left.
- Instance keepalive is handled by an independent `keeper` process, so closing or exiting the console does not interrupt a running GPU; a command-line `bridge wake` also starts the keeper itself once the server is up. The server's full status and control calls (load, unload, idle timer, release) need a random Bearer token that wake delivers and stores in `%LOCALAPPDATA%\Colab-yoga\server_token.json`; the console attaches it automatically. Only `GET /health` exposes minimal public health fields; full `/api/status` and logs require the token. If a local update remains connected to an older cloud server, use **Redeploy** to update the server too; the next wake deploys a matching version automatically. The cloud watchdog counts activity across web chat, Magpie, and MCP as active usage, releasing the instance only after the configured idle timeout (default: 30 minutes), with a system notification 5 minutes before release.

## Development

The source can live anywhere. Requires Go 1.27+ (the MyGo CLI version is pinned in `console/go.mod`).

```bash
# Run all checks: AST, go vet, go test, and unit tests for bridge and server (prepares the runtime, dependencies and the server test venv on first run)
py -3 tools/install.py --check
# Check, build, install locally, and reopen the running console
py -3 tools/install.py
```

Once installed you can also run the installer with the bundled runtime: `runtime/python.exe -X utf8 tools/install.py` (it has no pip of its own, so this only works while the dependencies are already in place).

- Speed: `python tools/bench/<console|bridge|server|install>.py --out after.json` measures one part offline with made-up data, and `python tools/bench/compare.py before.json after.json` puts two runs side by side.
- Visual snapshot self-check: `cd console && SNAP_DIR=<dir> go test -run Snapshots` outputs PNG snapshots across dark/light themes, window sizes, and UI states.
- README animation: `cd console && FRAMES_DIR=<dir> go test -run ReadmeFrames` writes the frames of one whole session (wake, load a model, switch theme); assembled, they are `docs/motion.gif`.
- The view runs once per window (MyGo 1.0) and its elements follow signals. State stays in plain fields of `App`: read it in a binding through `a.follow(...)`, or `a.timed(...)` when it also depends on the clock; from the background read it in `a.onMain(...)` and change it in `a.apply(...)`, or `a.applyIf(...)` when it may turn out unchanged; from a handler in `a.on(...)`. A binding that leaves `a.follow` out never updates, and an `apply` that changes nothing makes the whole window work for nothing. `TestAWindowFollowsTheState` looks for that by comparing a window kept open through each state with one opened anew: add new states there.
- Motion lives in `console/motion.go`: movement rides springs (a second click mid-flight turns with its velocity), colors and opacity ease on short curves, and movement jumps to its place when the desktop asks for less motion. Cards rise into place without fading in: on the GPU a large area whose opacity animates flickers frame to frame, plainly so on the dark theme. What changes every second (clocks) changes in place; digits roll only for balance, spending and usage. One turn of the grab ring is one request. Pulses and shimmers run only during wake, release, model load and inference; a window with nothing to show draws no frames (guarded by `TestIdleWindowIsStill`), and a hardware chart draws only while it can be seen, behind another window in a single still frame per sample (`TestSparkRestsBehindOtherWindows`). Mid-animation screenshots: `cd console && SNAP_DIR=<dir> go test -run MotionSnapshots`.
- Icons: `cd console && go run ./cmd/makeicon` renders `resources/icon.png` and `tray.png` using MyGo's canvas API.
- Changes under `server/` take effect on the next wake or via **Redeploy Server** on the **Connection** page, which reuses the running VM without interrupting the model or MCP forwarding on `:8081`.

## License

Apache License 2.0. See [LICENSE](LICENSE) and [NOTICE](NOTICE).
