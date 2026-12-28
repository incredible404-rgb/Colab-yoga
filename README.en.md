# <img src="console/resources/icon.png" width="36" height="36" align="top" alt="Colab-yoga" /> Colab-yoga

[简体中文](README.md) | English

[![CI](https://github.com/incredible404-rgb/Colab-yoga/actions/workflows/ci.yml/badge.svg)](https://github.com/incredible404-rgb/Colab-yoga/actions/workflows/ci.yml) [![Listed on Awesome MyGo](https://awesomemygo.dev/badge.svg)](https://awesomemygo.dev/apps/colab-yoga)

A system tray console for self-hosted LLMs on paid Google Colab GPUs: wake or release the instance in one click, keep an eye on your balance and on whether each endpoint is reachable, and let it shut down on its own when nobody is using it.

Run your own large language models on paid Google Colab GPUs (default: G4 · RTX PRO 6000 96 GB) and use them on this PC at one fixed address: `http://127.0.0.1:3427`. It is the web chat and an API in the OpenAI, Anthropic and Responses formats at once. It stays the same whichever machine and model run, so Claude Code, Codex, OpenCode and other agents are set up once.

Download, sign in, wake: no Python to install, no network to configure, no keys to fill in. Unused, the machine releases itself and billing stops.

![Colab-yoga UI & Non-linear Motion](docs/motion.gif)

| Dark theme (default) | Light theme (Oklab crossfade) |
|---|---|
| ![Dark dashboard](docs/dashboard-dark.png) | ![Light dashboard](docs/dashboard-light.png) |

The model list comes with the package, from [colab-gpu-llm-service](https://github.com/incredible404-rgb/colab-gpu-llm-service) (engines: `llama.cpp` and `Strata`). A Hugging Face link adds a model of your own.

## Getting started

You need a Google account and paid Colab compute units (Colab Pro, Pro+, or [bought alone](https://colab.research.google.com/signup)). Which GPU types you can get depends on your plan.

**Cost**: Colab bills in compute units (CU), 100 CU for about 10 US dollars. A G4 takes about 10 CU, so about 1 dollar, an hour (prices of December 2026; Colab's page has the current ones). **Billing runs from the moment you get a machine until it is released, chatting or not.**

1. **Download**: unzip the [portable package](https://github.com/incredible404-rgb/Colab-yoga/releases), run `Colab-yoga.exe` (Windows) or open `Colab-yoga.app` (macOS), and sign in with Google.
2. **Wake**: click **唤醒 G4** (wake). Above it stands about what it costs an hour and how long the balance lasts. Billing starts once there is a machine, ready within a minute or two.
3. **Load a model**: click **加载** (load) on one in the left rail. Downloading and loading take some minutes; then open the web chat.

You can [connect an agent](#agents) before renting a GPU. When done, check that every notebook on the account can stop before clicking **释放** (Release). The default idle limit is 30 minutes. Change it under **连接 → 留多久**.

**Adding other models**: click **管理** (Manage) beside the model list and paste a Hugging Face link. It lists every version in the repository, says whether the G4 holds it and with how long a context, and recommends one; for a link to original weights it offers GGUF versions others have made. The model shows up in the list at once, and a running G4 gets the new list without being woken again. This only registers the model; the download happens on load.

**Removing models**: click **移除** in the same window, or right-click a model in the list. It only leaves the list; the one on the G4 has to be unloaded first. A model you added comes back by pasting its link again; one that came with colab-gpu-llm-service stays under **已移除** (Removed) at the foot of the window and can be put back at any time.

**Versions of one base model stand together**: quantisations and fine-tunes are traced through their Hugging Face model cards to the original model and share one card, with nothing to sort by hand. Click a multi-version card's header to collapse it (the choice is remembered, and a running or loading version still shows in one line while folded); click the star or right-click to pin a series or individual version, drag vertically (or use Move Up / Down in the menu) to reorder cards and versions, and hide either a whole series or a single version without removing it (restore in one click from the **已隐藏** drawer at the foot of the list).


## Implemented features

- GPU and models: wake, load and switch models, extend, release, independent keepalive, and idle shutdown.
- Expiring compute units: the balance is kept by arrival, and the bill card shows how much expires first, on which day, and the daily use that wastes none. Colab reports no such breakdown; it is worked out from "90 days from arrival, soonest to expire is used first". Units that were there before the console only have a latest day; 每一批 (every lot) on the card is where to say when they arrived.
- Where it went: the bill card splits what this session was actually charged into inference, getting ready and loading, and idle. Every session leaves a record of what it used and why it ended; **往次** (past sessions) shows the last 10 and the past 7 days. The record stays on this computer.
- One address on this PC: web chat and API are at `http://127.0.0.1:3427`, through Colab's own port proxy. Only this PC can reach it.
- For agents: **接入** (connect) has the start commands for Claude Code and Codex, the OpenCode config, and adds a provider to Magpie with one click. An MCP server lets an agent read the balance, switch models and change the idle time; waking and releasing need your leave first.
- Status and usage: balance, burn rate, VRAM, inference slots, and whether each way in works. A model that is loading, one that serves and one that no longer answers are told apart.
- The cloud's model on this PC (optional): the model in the web chat can read and write files here and run commands. It starts with a wake and stops when the last session ends.
- Choose a style, background, accent and fonts on the **外观** page or ask an agent connected over MCP. The tray and the open window on the Windows taskbar show a blue ring for black and white, a terracotta ring for warm gray and ivory.
- Native UI: system tray, dark and light palettes, spring motion, press feedback, and reduced motion. Not connected, it draws no frames at all; connected, only for a new reading, a change of state, or a load.

## Deployment

Two ways, and neither depends on another application's install directory: Colab-yoga brings its own Python runtime and dependencies. Supports **Windows 10/11 x64** and **macOS 13+ on Apple Silicon (`darwin-arm64`)**.

### Option 1: download the portable package

1. Download `Colab-yoga-<version>-mygo-windows-amd64.zip` or `Colab-yoga-<version>-mygo-darwin-arm64.zip` (with its `.sha256` next to it) from [Releases](https://github.com/incredible404-rgb/Colab-yoga/releases).
2. Unzip it anywhere and run `Colab-yoga.exe` (Windows) or open `Colab-yoga.app` (macOS; if Gatekeeper blocks a browser download, run `xattr -cr Colab-yoga` once). No separate Python install is needed. The whole folder can be moved as a unit; do not take `Colab-yoga.exe` / `Colab-yoga.app` out of it on its own.
3. Settings and state live in `%LOCALAPPDATA%\Colab-yoga` (Windows) or `~/Library/Application Support/Colab-yoga` (macOS), not in the unzipped folder. The package creates no shortcuts and writes nothing to the registry. To uninstall, quit it from the tray, then delete the unzipped folder and that settings folder.
4. The model list is made on the first start, as `colab_kernel_runners.json` in that config directory; models you add are kept in `models/` beside it and survive an update. If you have a clone of colab-gpu-llm-service, the list it exports is used and never overwritten.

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

Run the installer again to upgrade. For UI changes only, use `--console-only` to replace the console while the workers continue. Updates to the runtime, dependencies or backend scripts need an idle backend. Let any grab, deployment or keeper finish first. If the console still has a pending action such as a stop or release, the installer asks you to retry. Use `--dry-run` to preview or `--root <dir>` to try a separate install.

### Build the portable package yourself

```bash
# Windows:
py -3 tools/package.py --out <a directory outside the repo>
# macOS:
python3 tools/package.py --out <a directory outside the repo>
```

It stages the package the same way an install does, in a temporary directory, zips it to `Colab-yoga-<version>-mygo-windows-amd64.zip` or `Colab-yoga-<version>-mygo-darwin-arm64.zip` (plus a `.sha256`), and audits the result: no `colab_kernel_runners.json`, `settings.json`, `keeper.json`, token or credential files, `.pyc` files, or key-shaped strings. If anything turns up, the zip is deleted and the build fails.

## Agents

Open **接入…** on the dashboard. Using a model on this computer requires neither Magpie nor Tailscale. On Windows, the separate local process can finish a chat while the console restarts. On macOS, or if the window is serving the address itself, keep the app in the tray. **Managing the machine over MCP requires the tray on both platforms.** Switching or unloading a model or releasing the machine interrupts a chat.

**Using the cloud's model**

| Field | Value |
|---|---|
| OpenAI-compatible URL (Chat Completions, Responses) | `http://127.0.0.1:3427/v1` |
| Anthropic-compatible URL | `http://127.0.0.1:3427` |
| Model | `colab`, whichever model runs |
| API key | anything: only this PC can reach the address, and it is not checked |

- **Claude Code, Codex**: copy the start command into a terminal. It holds for that terminal window and changes none of your settings.
- **OpenCode**: copy the config and merge it into `opencode.json`.
- **[Magpie](https://github.com/yetone/magpie)**: shown when installed. **添加** (add) installs and signs in the bundled native dynamic provider plugin [plugins/magpie-colab-yoga](plugins/magpie-colab-yoga/) (`magpie plugin add ... && magpie plugin login colab-yoga 1`). Magpie probes the live server itself, exposing only the single currently loaded model (with context, output, vision, reasoning, and engine-aware protocols from `colab_kernel_runners.json`) and 0 models when idle or offline — without ever mutating `providers.json`. **移除** removes it cleanly. Standalone `colab-gpu-llm-service` / Tailscale users can install the same plugin and pick the custom endpoint method.

**Let an agent manage the machine.** Click **重新检测** (Check again) in **接入…**. Once the local MCP responds you can list models even before signing in to Google. Click **添加** for Claude Code or Codex. The console leaves a same-name entry alone if the address differs or the configuration cannot be read. To configure a client manually, run its command below.

```bash
claude mcp add --scope user --transport http colab-yoga http://127.0.0.1:3427/mcp
codex mcp add colab-yoga --url http://127.0.0.1:3427/mcp
opencode mcp add colab-yoga --url http://127.0.0.1:3427/mcp
```

For other MCP clients, select Streamable HTTP and enter `http://127.0.0.1:3427/mcp` with no token. Reopen the client and ask it to “Call only Colab-yoga's `status` and `list_models`. Tell me whether the account is being billed and which models are available.” Neither call requests a GPU. To use a model for inference, configure its address separately as shown above.

Only the user can turn on **允许 agent 唤醒和释放** to let MCP clients wake or release. Billing starts on assignment. **Release stops every Colab runtime on the account**, including other notebooks in the browser. With the switch off, local clients can still load models and change the idle timer.

An agent that works without the window can use the skill [skills/colab-yoga/SKILL.md](skills/colab-yoga/SKILL.md): copy the folder into its skills directory (such as `~/.claude/skills/`). The package has a copy too.

**Security**: the address listens on `127.0.0.1` only and refuses requests from other sites' pages. Conversations go through Google's Colab proxy to your runtime and through no third party; Colab-yoga neither reads nor logs them.

## From other devices (optional)

A phone or another PC needs [Tailscale](https://tailscale.com/). Set up a Service as [colab-gpu-llm-service describes](https://github.com/incredible404-rgb/colab-gpu-llm-service/blob/main/references/tailscale-serve.md), clone that project, fill in the three Tailscale values of its `.secrets.json` and export the list once. After the next wake the console knows the address; it can also be typed under Connection → 从其他设备访问.

## The cloud's model on this PC (optional)

With this on, the model in the web chat can work on this PC with `read`, `write`, `edit` and `bash`, **with your own rights**; the folder is only where it starts. Turn it on only for a model you trust.

It needs Node.js, Pi and the Tailscale setup above. Choose the folder and start it under Connection → 让云端的模型用这台电脑; a start that fails says why. It listens on `127.0.0.1` and your Tailscale address only, with a token of its own in `~/.config/colab-cli/local-mcp.json`, which the web chat's MCP settings ask for once.

![A port conflict shows its reason and a retry](docs/mcp-fallback.png)

## Daily Usage

- Launch **Colab-yoga** from the Start menu or desktop shortcut. Only a single instance runs: launching it again brings the existing window to the front.
- Closing the window hides it to the system tray without affecting the GPU. The tray tooltip and the first line of its right-click menu say whether a GPU bills and when it will be released; the menu sets the idle time to 15, 30 or 60 minutes, opens web chat, extends time, releases the GPU (opens a confirmation prompt first), and quits.
- First-time setup: until a Google account is bound, the window is a sign-in page and nothing else. **Sign in with Google** opens your browser; after authorizing, paste the authorization code back. **Continue without signing in** opens the console anyway: the interface and the log work, while waking and the balance need an account. Once signed in, the account sits at the foot of the left rail, where its menu switches accounts, refreshes the balance, or signs out. The token is shared with colab-gpu-llm-service (the colab CLI's entry in the OS keyring: Windows Credential Manager / macOS Keychain; a `~/.config/colab-cli/token.json` from an older version is moved in and deleted), so if an account is already bound there is nothing to bind; authorizing the same account again leaves the running sessions alone.
- The steps of a session are in the top bar, left to right: **Wake G4** (its arrow picks another GPU) → **Load model** → **Open web chat** → **Keep alive** → **Release**. Only the next step is a filled button; a step that is done stays in place, dimmed and ticked; a button that cannot be used now is gray and says why under the pointer. The first click on **Load model** opens the library with the model loaded last time chosen, and a second click on the same button loads it; choose another in the list first to load that one instead. A wake and a model load show their progress stage by stage in the dashboard's **Current model** card; a failed wake stops at the stage that failed and says why. A keep-alive or an unload that failed stays on its card with the reason until it is over. When a wake or a load is done and you are not at the window, a system notification says so.
- **Background requests.** Wake, redeploy and grab run in a separate process. Closing the window or restarting the console preserves progress. When no GPU is free, choose **一直抢** to keep trying for up to six hours. The console notifies you when you get a machine and billing starts. **停止抢** waits for the current request to return and tries to give back a last-minute assignment. Quitting from the tray asks whether to keep trying. New accounts must first accept the terms on [Colab](https://colab.research.google.com/).
- **Load right after waking** (Connection → 服务就绪后): with **加载上次的模型** (load the last model) a new machine starts downloading the model used last as soon as it is yours, without waiting for its address and two clicks; that saves most when a machine is grabbed while you are away. The default is **等我选模型** (wait for me). It applies to newly allocated machines only. Load a model that needs authorization to download by hand: no Hugging Face token goes with the automatic load.
- **Where this session went, and past ones**: after 5 minutes the bill card shows how much went into inference, getting ready and loading, and idling, dividing the official charge by a look every 5 seconds at what the machine does. With no instance the same line shows the last session, what it used and why it ended, and **往次** opens the last 10. A "≥" means that a stretch was not seen, or that the last charge is not booked yet (about 7 minutes).
- **How long the GPU stays is your choice** (Connection → 留多久): released when idle (15, 30 or 60 minutes), kept until a time, or kept until you release it. The choice is for one machine: every new one starts with 30 idle minutes, and what you choose while there is none is used once, by the next. A machine you hold is not released for having no model, no use or a failed cloud service; only your release or Colab itself ends it (usually after about 12 hours, up to about 24 on Pro+).
- **So that it is not forgotten**, a held machine puts an orange mark on the tray icon, and notifications come at the CU line you set, after 1 hour without use (then less and less often), at 11 and 23 hours, and after 10 minutes without a heartbeat. They **only remind, never release**. Quitting the console asks first while a GPU bills.
- On Windows a scheduled task, `Colab-yoga keeper`, checks every 5 minutes and restarts a keeper that died; it is removed when no instance is left.
- Instance keepalive is handled by an independent `keeper` process, so closing or exiting the console does not interrupt a running GPU; a command-line `bridge wake` also starts the keeper itself once the server is up. The server's full status and control calls (load, unload, idle timer, release) need a random Bearer token that wake delivers and stores in `%LOCALAPPDATA%\Colab-yoga\server_token.json`; the console attaches it automatically. Only `GET /health` exposes minimal public health fields; full `/api/status` and logs require the token. If a local update remains connected to an older cloud server, use **Redeploy** to update the server too; the next wake deploys a matching version automatically. The cloud watchdog counts activity across web chat, Magpie, and MCP as active usage, releasing the instance only after the configured idle timeout (default: 30 minutes), with a system notification 5 minutes before release.

### Troubleshooting

- **Release policy pending (待同步).** The previous timer may still apply on the VM. The keeper retries the saved choice. Wait for the pending message to clear before relying on the new countdown.
- **The model runs but chat fails.** Check the address under **接入**. If another program uses port 3427, free the port, wait about 20 seconds and click **重新检测**. The local check must see the same model the server reports.
- **A model is missing or a switch failed.** The console follows new exports even in the tray. A partial file leaves the previous list visible and pauses loads. Export again and select the model. If synchronization fails, the existing model keeps running.
- **Disconnected or release failed.** Refresh the account at the lower left. Billing may continue while disconnected. The console tries to find the server automatically. If necessary, click **重新部署** to reuse the current machine. Refresh first if the assignment has changed. After release, verify that the account reports zero assignments. Retry if machines remain or check **Manage sessions** in Colab.

## Components

| Directory | Runs on | Role |
|---|---|---|
| `console/` | Local machine | `Colab-yoga.exe` (Windows) / `Colab-yoga.app` (macOS): native UI built with Go + [MyGo](https://github.com/egoist/mygo), resident in the system tray / menu bar |
| `bridge/` | Local machine | `colab_yoga_bridge.py`: Google account auth, wake, endpoint discovery, release, and background keepalive (`keeper`) |
| `server/` | Colab VM | `colab_yoga_server.py`: HTTP API, the way from the local address to the model, idle watchdog, and MCP forwarding; `vm_boot.py`: executed inside the VM kernel on wake |
| `models/` (installs only) | Local machine | The part of colab-gpu-llm-service that registers models and writes their boot scripts, pinned by `tools/model_kit.json` |
| `tools/` | Local machine | `install.py`: checks, build, runtime and dependency setup, installation, shortcuts, and config migration; `package.py`: builds the portable release zip |

Conventions shared across components (directory layout, APIs, state fields, and keepalive rules) are documented in [docs/architecture.md](docs/architecture.md).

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
- Motion lives in `console/motion.go`: movement rides springs (a second click mid-flight turns with its velocity), colors and opacity ease on short curves, and movement jumps to its place when the desktop asks for less motion. Cards rise into place without fading in: on the GPU a large area whose opacity animates flickers frame to frame, plainly so on the dark theme. What changes every second (clocks) changes in place; digits roll only for balance, spending and usage. One turn of the grab ring is one request. Pulses and shimmers run only during wake, release, model load and inference; a window with nothing to show draws no frames (guarded by `TestIdleWindowIsStill`), and the hardware readings are plain figures that change in place, turning amber from 85% full and red from 95%. Mid-animation screenshots: `cd console && SNAP_DIR=<dir> go test -run MotionSnapshots`.
- Icons: `cd console && go run ./cmd/makeicon` renders `resources/icon.png` and `tray.png` using MyGo's canvas API.
- Changes under `server/` take effect on the next wake or via **Redeploy Server** on the **Connection** page, which reuses the running VM without interrupting the model or MCP forwarding on `:8081`.

## License

Apache License 2.0. See [LICENSE](LICENSE) and [NOTICE](NOTICE).
