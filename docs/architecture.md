# Colab-yoga architecture

Colab-yoga runs the owner's own LLMs (colab-gpu-llm-service's colab_kernel runners, using either
`llama-server` or `Strata`) on a Colab GPU and serves them on `:8081`. The console passes
`http://127.0.0.1:3427` on this PC through to it, unread and unlogged. Beyond that it manages the GPU:
what it costs, which model runs, whether each way in works, and that the runtime stays alive
exactly as long as it is used. LLM only: no video, image, ComfyUI or Gradio API gateway.

## Parts (one repo)

| Dir | Runs on | What |
|---|---|---|
| `console/` | this PC / Mac | `Colab-yoga.exe` (Windows) / `Colab-yoga.app` (macOS), Go + MyGo native UI, tray / menu-bar icon |
| `bridge/` | this PC / Mac | `colab_yoga_bridge.py`, run by the bundled Python: Google account, wake, URL and token recovery, release, the detached keeper |
| `server/` | the Colab VM | `colab_yoga_server.py` (HTTP API + idle watchdog + MCP forwarder), `vm_boot.py` (what wake runs in the VM kernel) |
| `plugins/magpie-colab-yoga/` | this PC / Mac (inside Magpie) | Native zero-dependency Magpie provider plugin: exposes only the live loaded model (0 when idle/offline) with exact specs and engine-aware protocols, without writing `providers.json` |
| `tools/` | this PC / Mac | `install.py`: check, build, lay out the install dir, shortcuts, migration; `package.py`: build portable release zip |

## Install layout (`%LOCALAPPDATA%\Programs\Colab-yoga` on Windows, `~/Library/Application Support/Programs/Colab-yoga` on macOS)

```
Colab-yoga.exe  (or Colab-yoga.app on macOS)
runtime\python.exe, runtime\pythonw.exe   Windows: python.org embeddable CPython 3.12.10 (python312._pth: python312.zip, ".", "..", "..\site-packages")
runtime/bin/python3                        macOS arm64: python-build-standalone CPython 3.12.10 (colab_yoga.pth: "../../../..", "../../../../site-packages")
site-packages/                             the packages pinned in bridge/requirements.txt (43 wheels on Windows)
bridge/colab_yoga_bridge.py
server/colab_yoga_server.py, server/vm_boot.py
plugins/magpie-colab-yoga/                native Magpie provider plugin (installed and packaged with the app)
skills/colab-yoga/SKILL.md, references/api.md   release zip only: the agent skill, copy this folder into an agent's skills directory
colab_kernel_runners.json                 not part of the repo or a release; exported here or into ConfigDir by colab-gpu-llm-service
```

The release zip is the same tree under a `Colab-yoga/` folder (plus README.txt, LICENSE, NOTICE,
without `colab_kernel_runners.json` and without the tests and type stubs inside `site-packages/`). The binary uses its own directory (or the folder holding
`Colab-yoga.app` on macOS) as the install when `bridge/colab_yoga_bridge.py` is beside it, so an
unzipped package runs where it was unpacked; otherwise it falls back to `<LocalDir>/Programs/Colab-yoga`
(a dev build run from `console/dist`). Config and state stay in `%LOCALAPPDATA%\Colab-yoga` on
Windows and `~/Library/Application Support/Colab-yoga` on macOS either way.

Self-contained setup (`tools/install.py`, `tools/package.py`): nothing is copied from another
application. `runtime\` is made from the CPython embeddable zip pinned by URL and SHA-256 in
`tools/install.py`; `site-packages\` is installed from `bridge/requirements.txt` (versions and
wheel hashes pinned; `pip install --target --platform win_amd64 --python-version 3.12
--only-binary=:all: --no-deps --require-hashes`) with a host Python's pip. An existing `runtime\`
or a `site-packages\` that already matches the lock is left alone. Bumping Python means changing
the URL and hash in `install.py`; bumping a package means changing `bridge/requirements.txt`.
What colab-cli depends on but the bridge never imports is left out there; `--check` therefore also
imports and builds every entry point with the bundled runtime (`check_bridge_runtime`).

Config and state: `%LOCALAPPDATA%\Colab-yoga\settings.json`, `keeper.json`, `ledger.json` (the
official balance as read, below), `credits.json` (which units expire when, below), `history.json` (past sessions, below; `book.json`
and `books.lock` beside it are the bridge's own), `server_token.json` (the control token below; per user, never
in the repo or a package).

Runner exports may contain keys. They are never committed or packaged. The bridge and console
use the first existing `colab_kernel_runners.json` in this order, checking the explicit
`COLAB_YOGA_RUNNERS` file first, then `COLAB_YOGA_DIR`, the program folder, the user config
folder and the default installation folder. The first-run exporter normally writes to the config folder.

### Writing the view

The view runs once per window (MyGo 1.0) and its elements follow signals. State stays in plain fields
of `App`. In a binding, read it through `a.follow(...)`, or `a.timed(...)` when it also depends on the
clock. From the background, read it in `a.onMain(...)` and change it in `a.apply(...)`, or
`a.applyIf(...)` when it may turn out unchanged. From a handler, change it in `a.on(...)`. A binding
without `a.follow` never updates, and an `apply` that changes nothing makes the whole window work for
nothing. `TestAWindowFollowsTheState` looks for both by comparing a window kept open through each state
with one opened anew: add new states there.

Motion lives in `console/motion.go`. Movement rides springs, so a second click midway turns with the
velocity it has; colors and opacity ease on short curves; with less motion asked for, things jump to
their place. Cards rise without fading in, because a large area whose opacity animates flickers on the
GPU. What changes every second changes in place, and digits roll only for balance, spending and use. One
turn of the grab ring is one request. Pulses and shimmers run only during a wake, a release, a load or
inference; a window with nothing to show draws no frames (`TestIdleWindowIsStill`).

### The console window

The rail and page follow the same selection. On a page change the previous page slides up and
fades as a single layer for 110 ms while the next page's cards rise on springs. A full-page blur
would force MyGo to render that layer again on each frame.

`console/panes.go` keeps one live view. A change of appearance captures its old colors in a
texture, then reveals the new theme through a growing circle. With reduced motion the texture
fades. Up to five outgoing textures can overlap. Switching pages finishes the reveal early.
Dialogs and toasts follow the same local theme so retiring a texture never changes window colors.

The style selects the tray and window icons immediately. Only the settings write waits for
clicks to settle. On Windows the console sets its own AppUserModelID and leaves
`RelaunchIconResource` unset so Explorer follows the window icon.

### The model list

The models are the entries of that file: one per slug, with `alias` (the name llama-server
reports on `/v1/models`), `title`, `root_dir`, `files[]` (`size` in bytes) and the boot script
`code`, and optionally a display `name`, `tags[]`, a `note` and `base`, the repository of the
original model it was made from. Both the console and the server
build their model list from it and know no model of their own: an entry without a `name` is
shown by its alias, with its size summed from `files`. A served alias that is not in the file is shown as
that alias and is never taken for one of the known models. On a fresh install `model_init`
can build the list from the bundled scripts. The console checks the active file every 2.5 s,
including in the tray, and on MCP list and load requests. It parses and hashes one snapshot
when the source changes. A partial export leaves the previous list visible but blocks loads and
uploads until a complete export arrives. The console groups versions by `base` (case-insensitive)
and keeps them together in other lists. A model without a `base` stands alone.
A multi-version card in the rail can be folded from its header (remembered in `settings.json` as
`collapsedGroups`), keeping one status line visible whenever one of its versions runs or loads.
Series and individual versions can also be hidden from the rail without leaving the catalog
(`hiddenGroups` / `hiddenModels`, surfaced automatically while running and restored from the
bottom disclosure), pinned to the top (`pinnedGroups` / `pinnedModels`), and reordered by
vertical drag-and-drop or context menu (`groupOrder` / `modelOrder`).
Any series can also be hidden from the rail via its context menu or **管理** (remembered as
`hiddenGroups`, without altering the runners file), surfacing automatically while one of its
models runs or loads and restorable from the collapsed hidden drawer at the foot of the rail.
The console takes the access address (Tailscale Service host) from the
`SERVICE_FQDN` in the scripts, else from the first `*.ts.net` host in them; when neither is
there, fill it in by hand under "Connection" → "Access addresses".

### Managing the list

"管理" beside the model list takes a Hugging Face link and removes models. The console runs the
bridge's `model_inspect <link>`, `model_add <link> --choice <id>`, `model_remove <slug>`,
`model_restore <slug>` and `model_list` (the removed ones that can be put back), and the bridge
runs `add_model.py` of colab-gpu-llm-service, found next to the local MCP helper; without that
project, or with one that predates the command, the answer has `state` `absent` or `outdated`. What
fits, the boot script, the registry and finding the `base` are that project's. An entry it marks
`added` is forgotten when removed; one of its own can be put back, and is only removable when
`model_list` answers. A model that runs or loads cannot be removed. The bridge passes the console's `hfToken` on as `HF_TOKEN`.

The instance receives a snapshot of the list at deployment. Both `push_runners` and
`GET /api/status` identify an export by `runners_sha` (the first 16 hex digits of SHA-256).
A background upload runs once per changed list, so two consoles do not keep overwriting
one another. A load waits for any upload and stops on failure or a changed source. Why it
stopped stays on the model card, with what became of the model from before, until something loads or
it is dismissed; a release that is not known to have gone through stays on every page (`trouble.go`).
How long each model took is kept in `settings.json` as `loadTimes`, apart for a first load on a
machine, which downloads, and a later one.
Since 1.5.1, the server checks the requested hash and gives the loader those same bytes,
parsed once. A mismatch or a competing model returns 409 before the current model is stopped.
The private status reports `loading_model_id` so a second console can follow that load.

### The local address

On Windows the address is a process of its own (`console/localaddress.go`): the console starts a
copy of its own program from `%LOCALAPPDATA%\Colab-yoga\local\` with `--local-address <app dir>`,
detached and without a window, so the console can restart, crash or be replaced while an agent goes
on talking to the model. Its version is a hash of `gateway.go`, `localaddress.go` and `backend.go`; a console with
another one, or of another install, has it stop, which frees the port at once and finishes the
answers under way, and starts its own. The console looks after it every 20 s, tells it to forget the
way when the machine is another one, and stops it when it quits with no machine left. It ends itself
after 10 minutes without a keeper and a console. `/mcp` needs the console: the process passes it on
to the port and key in `console_door.json`, and says so when nobody is there. Where the process
cannot start, and on macOS, the console serves the address itself.

`console/gateway.go` listens on `127.0.0.1:3427` (loopback only, a fixed port, since agents are
configured with it) and passes a request on in three steps:

1. The bridge's `gateway` command asks Colab for its own port proxy to the runtime
   (`GET /tun/m/runtime-proxy-token?endpoint=…&port=7860`, what Colab's page and VS Code extension
   use). The answer is a URL and a pass good for an hour; the console renews it five minutes
   early and asks again after a failure, after 5 s at first and up to 30 s later on.
2. The request goes there as `/llm/<path>`, with the pass and the server's token
   (`X-Colab-Yoga-Token`: Google's proxy drops `Authorization`).
3. The server hands it to `:8081` as `/<path>` without the client's `Authorization`, `Origin`,
   `Referer` and `Cookie`, and the answer comes back as it is.

Google's proxy hands on a stream 4 KiB at a time. After each event the server therefore adds an
event stream comment of that size, which pushes it out at once, and the console takes the comments
out. Every answer of the server carries `X-Colab-Yoga: <version>`; one without it is the proxy's
own, meaning the machine is gone. Measured on 2026-12-24 with a T4: 73 ms a round trip, 5 ms
between tokens at 208 a second, 320 s without a byte and a 10-minute stream uncut. (The gradio
share tunnel used before ended a stream after 60 s of silence.)

The console's own calls (`/api/…`) take the same way (`controlVia`). A server from before 1.5 names
a tunnel of its own, and is asked there directly until it is redeployed.

The address answers only to its own name (against DNS rebinding) and refuses pages of other sites
by their `Origin`; pages this PC serves and apps' own schemes are let in with CORS headers.

`/mcp` there is answered by the console itself (`console/agentmcp.go`): MCP over Streamable HTTP,
one JSON answer to a request, no session. Its tools call the console's own actions. `wake` and
`release` do nothing until `agentsMayWakeAndRelease` is true in settings.json, which only the
switch in the window sets. Release affects every assignment on that account. The setup dialog checks
`tools/list` through the public loopback address and verifies each existing client entry
before changing it with the client's own CLI. OpenCode gets a copyable command.
A ready model and a working route are distinct. `status` includes `api` only after the
local address returns the served model on `/v1/models`. An expired probe triggers a fresh
check even in the tray. Switching models, changing the URL or releasing invalidates pending
results. A separate Tailscale probe cannot turn the local indicator green.

### The models an install carries

`tools/model_kit.py` puts the files of colab-gpu-llm-service named in `tools/model_kit.json` into
`<app>/models/`, each checked against its SHA-256. On its start the console runs the bridge's
`model_init`, which writes `colab_kernel_runners.json` with them where there is none, and again
when the pinned commit changed (`models/made_by` in the config dir). It leaves alone a list it did
not make, and does nothing where the user has a clone of their own. What the user adds goes to
`models/user_models.json` in the config dir: an update replaces the install whole. The scripts made
this way hold no secret and leave Tailscale out.

### Local MCP lifecycle

The PC bridge is supplied by colab-gpu-llm-service: `local_mcp.py start|status|stop`
runs the Pi-native tool server `local_mcp.mjs`. The helper owns config creation, a cross-process
lifecycle lock, authenticated readiness and PID-verified stopping. Its final stdout line is JSON
and contains no token. Discovery uses `COLAB_LOCAL_MCP_SCRIPT`, install-local
`local_mcp_bridge.json` (`script`), then the standard agent skill directories.

Wake starts it after it has printed the server URL. The keeper asks its `/health` at most once per
60 seconds, and only runs the helper when that does not answer, on a background thread, so an 8-second readiness wait cannot stall the kernel heartbeat.
Automatic cleanup rechecks account assignments and live CLI keepers; unknown or still-active
accounts keep the bridge. The dashboard offers an asynchronous start independent of any GPU,
locks the button during a request, then refreshes identity-based `/health` before presenting
the result. A foreign listener is never considered healthy or stopped. A green row requires
a confirmed cloud-to-PC probe; loopback health alone leaves it idle while cloud connectivity
is unknown. A confirmed release invalidates both cached model/MCP health and probes started
before release, then requests fresh access status. Failed, partial or unconfirmed releases
retain the last known runtime instead of reporting that every allocation is gone.

The local tools use a dedicated Bearer token, distinct from the cloud control token below.
It stays in `~/.config/colab-cli/local-mcp.json` and private client settings. Public WebUI
defaults, notebooks and runners carry only the `local_mcp` name and proxy URL. The four tools
run with the current user permissions; cwd is not a sandbox and Pi session policy is not loaded.

### Control token

Colab's port proxy lets in whoever holds a pass for the runtime, which any program signed in to the
account can get, so the control calls also need the server's own token, as `X-Colab-Yoga-Token:
<token>` or `Authorization: Bearer <token>` (the proxy drops the latter). `wake` makes a random token (`secrets.token_urlsafe(32)`),
uploads it to `/content/colab_yoga_token.new` through the Contents API (not through code sent to the
kernel, whose history is kept), has the boot code move it to `/content/colab_yoga_token` right before
the server starts, and back out when the older server turns out to run on, and stores it in
`%LOCALAPPDATA%\Colab-yoga\server_token.json` before it prints `WAKE_URL:`. The server reads `COLAB_YOGA_TOKEN`, else that file; with neither
it makes one and writes the file itself. `discover_url` reads the file back from the VM (the
same place it reads the URL) and stores it locally without printing it. The token never appears
in the log, in the status, or in the `COLAB_YOGA_URL` line, and the console and bridge send it
on every full-status and control call. Only `GET /health` is public: it returns liveness,
idle countdown, download/load flags and whether an LLM is online, without logs, model names,
telemetry or task messages. There is no exemption for requests from 127.0.0.1:
whatever runs on the VM comes from there (the keeper only
reads `/health` inside the VM). A server from before the token ignores the header, so a
console that sends one keeps working against it. The token stops the URL alone from being
enough; it is not a defence against Google, whose proxy relays the traffic.

## VM side

- Files: `/content/colab_yoga_server.py`, its log `/content/colab_yoga_server.log`,
  `/content/colab_kernel_runners.json`, the control token `/content/colab_yoga_token`,
  forwarder `/content/colab_yoga_mcp_bridge.py`, `colab_yoga_idle` (the idle minutes),
  `colab_yoga_load` (what to load first, below), `colab_yoga_use.json` (what the time went to,
  below) and `colab_yoga_models.json` (which models are on the disk, and when each was last used).
- `wake --load <slug>` has a new machine load that model without being asked again: the slug is
  uploaded before the server starts, and the server deletes the file and begins, side by side with
  its own start. The console passes it when 服务就绪后 is set to 加载上次的模型 (`wakeLoadLast` in
  `settings.json`, off by default). A machine that is reused ignores it, and no Hugging Face token
  goes with it.
- A load is done when the boot script prints its banner (the line with 总启动耗时) and `:8081`
  serves; the script goes on behind it (warm-up, giving memory back), and a switch or an unload ends
  it first. An unload and the start of a load exclude each other: a load asked for while the last one
  is still being stopped waits up to 10 s, then gets a 409.
- Switching keeps the other models' files on disk while 30 GB remain beside what the new one still
  has to download, and deletes the least recently used first; their copies on the RAM disk always go.
  Files a cancelled download left unfinished are deleted before the boot script can take them for
  whole.
- The server listens on `0.0.0.0:7860` (Colab's proxy comes from outside the VM) and, once that
  answers, logs one line `COLAB_YOGA_URL=https://runtime.colab`. Wake, discover and the keeper find
  it by that line, and the bridge puts the runtime's own address in place of it (`_address`).
- A failed `wake` attempts to return an instance it just acquired and leaves a reused one alone.
  It prints `WAKE_ERROR:` and exits 1. A successful wake exits 0 after `WAKE_URL:`.
  The console reports each outcome once.
- `wake --grab` asks for the GPU until Colab has one. Colab holds a request it cannot fill for
  about 30 s and answers 503, so the next request follows at once; refusals that come sooner
  (412, 5xx, no network) are spaced 3 s, a 429 doubles that up to 2 minutes, and 400, 401 and
  403 end it. One request at a time, all naming the same notebook, so a lost answer cannot
  become a second machine; however a grab ends, it first asks whether that notebook has one.
  It gives up after 6 hours, or when the account gets an instance
  some other way, and unlike a plain wake it never releases an instance of another type.
  Each refusal prints `WAKE_GRAB: {"attempt", "waited_s", "next_s", "reason"}`.
  `WAKE_MACHINE:` names the assignment and accelerator. A stdout that nobody
  reads any more stops it: the request in flight is waited for (up to 45 s), a machine it brings
  goes back, then `WAKE_ERROR:` and exit 1. Once the machine is being deployed to, stopping does
  nothing.
- The console uses detached `wake_start` (one attempt or a redeploy) and `grab_start`
  (repeated requests). The former checks `--expect-endpoint` against the live account,
  treating an empty value as a request to allocate only if no assignment exists.
  A deployment never silently replaces a different machine.
- `grab.json` records id, kind, pid, start time, GPU and eventually end time and exit code.
  A missing kind means an older grab. The console joins at startup and every 2.5 s,
  tails timestamped lines in `grab.log` and collapses old runs of refusals. To cancel a
  grab, `grab_stop` or the console writes its id to `grab.stop`. The worker checks again
  when Colab answers and tries to return a late assignment. Before exiting on a stop request
  the console waits for the worker id and a successful write.
- `launch.lock` serializes starts. `runtime.lock` excludes a second wake or release during
  assignment and deployment. `stop_all` signals an active grab before acquiring that lock.
  Only confirmed zero assignments retire the keeper, token and remaining session records.
  A network error leaves the last reading visible. A later confirmed zero also clears
  stale Colab addresses and models in the console.
- Wake never kills llama-server :8081 or the MCP forwarder. It kills an older server of either
  name (`/content/colab_yoga_server.py`, legacy `/content/app.py`) so only one idle watchdog runs.
- The Colab session name in `~/.config/colab-cli/sessions.json` is `easycolab`, shared with
  `colab_cli.py` (which also accepts `colab-yoga`). It is an internal identifier, not a path,
  and renaming it would orphan a live runtime's session, so it is kept on purpose.
- The Google token and `sessions.json` are shared with colab-gpu-llm-service. The token is
  colab-cli's own OS keyring entry (Windows Credential Manager, macOS Keychain; colab-cli 0.7.6
  and later), read and written through `TokenStore` in `bridge/colab_account.py`; a `token.json` left by
  0.7.5 is moved in on first read and deleted. Everything the two projects share is listed in
  [integration.md](integration.md). `auth_code` compares the new account's email with the previous
  one (read with the old token, else from the remembered profile in `account_profile.json`,
  because an old token that can no longer refresh is the usual reason to rebind). The same
  account again leaves the running sessions alone; for another or an unidentifiable account
  it removes only the records whose endpoint the new account does not hold, and removes
  nothing when the new account's assignments cannot be read. Check `auth_status` first:
  when `logged_in` is already true there is nothing to bind. Credential refresh retries
  transport errors and retryable Google errors up to three times. If verification remains
  unavailable, `auth_status` returns `ok:false` and preserves the console's last known
  account and billing state. Unusable local credentials or an OAuth client mismatch
  add `reauth_required:true`, so the console offers binding again while preserving
  the last known balance and assignments. Confirmed revocation or missing credentials
  report `logged_in:false`.

## HTTP API (server, JSON)

The methods, bodies, answers, authentication and the status fields are written down once, in
[`skills/colab-yoga/references/api.md`](../skills/colab-yoga/references/api.md): it sits in the
skill folder so an agent that has only the skill, or the release zip, can read it. Keep it
there and change it together with `server/colab_yoga_server.py` and the console's `Status`
struct (`console/backend.go`); this file does not repeat it.

What `/api/status` costs: GPU/RAM/disk telemetry is cached for about 2 s and shared by concurrent
polls (one computation, not one per request). The :8081 probe is never waited for: a status shows
the last one and has the next made in the background, so a model that hangs delays nothing. The GPU is
read through libnvidia-ml once it has agreed with `nvidia-smi`, and through `nvidia-smi`
otherwise; the model alias is re-read from `/v1/models` every 10 s while `/health` keeps
answering (load and unload always probe fresh); the app log is followed from a remembered
offset until the "Kernel started" line shows up. The idle countdown, load progress and
console lines are never cached. The MCP forwarder passes a half-close on and closes both
sockets when both directions are done; a forwarder that is already running keeps its old code
until it is restarted.

## Liveness

- Who starts the keeper: the console (when it sees a billing runtime without a live keeper) and
  `wake` itself (after the server is up, before it prints `WAKE_URL:`, unless `keeper.json` says
  one is alive), so a command-line-only `wake` is kept alive too. Both start
  `<app>\runtime\pythonw.exe -X utf8 <bridge> keeper` detached.
- The keeper (`colab_yoga_bridge.py keeper`, detached pythonw) runs one short kernel
  execution every 30 s, which is what stops Colab reclaiming a CLI runtime after 21–35 min. It keeps
  its connection to the kernel from one beat to the next; a beat that gets no answer on it within
  20 s is made again at once on a new one, so no beat depends on an old connection.
  In that execution it reads `/health` and `colab_yoga_use.json` inside the VM. What it does with the machine follows
  the owner's choice (below); it ends when the assignment disappears, and in idle mode also when
  the server has been gone for 20 min. When a colab_keepalive.py daemon (Track A) already
  covers the runtime it does not stop at once: it skips its own heartbeat and the in-VM
  status read for that cycle, and because it then sees no server status it exits with
  `server_unreachable` once 20 min have passed since it last read one, leaving the daemon
  to keep the runtime alive.
- The server's watchdog counts as use: model download/load, and any inference on :8081
  (`/slots`: busy slot, token counters, `id_task`, last-request stamps), which is how web,
  Magpie and MCP chats keep the runtime. A model that is `stuck` (its processes there, `/health`
  silent for 30 s) does not count. It samples every 5 s, so a chat resets the idle countdown within
  5 s; the console polls the status every 2.5 s (every second during a load, every 30 s from the
  tray) and counts the seconds down locally in between, re-anchoring on each poll (for at most 60 s
  without one). An error in one round is logged and costs that round only.

### How long a machine is kept

The owner chooses, per machine: `idle` (released after 15, 30 or 60 minutes without use, what a
new machine starts with), `until` (a time) or `hold` (until they release it; an optional line in
CU only reminds). `bridge/keep_policy.py` holds the rules and `keep.json` the choices, by endpoint,
plus one for the next machine, which is used up by it. The bridge command `keep` writes it, the
console through that command; the keeper carries it out, console or not.

- A machine held is never given back by this program: not for a dead server, a lost network, an
  unreadable `keep.json` or its age. `decide()` answers `beat` whenever it does not know better.
  Colab's own limit (about 12 h, up to about 24 h on Pro+) still ends it.
- The server's watchdog releases by itself, so it is set to match: the minutes in idle mode, else
  0. It starts with what `/content/colab_yoga_idle` says, which a wake uploads before the boot, so
  a server started anew does not count by its default; the keeper corrects it when it differs. One
  that will not be told is stopped before it can release a held machine, and started again.
- A new machine is bound to its choice as it is allocated, and `wake` then prints
  `WAKE_MACHINE:{"endpoint", "accel"}`. A deployment that fails gives the machine back only in idle
  mode, and a wake for another GPU type refuses while a machine is held or kept until a time.
- A machine whose choice is not on file (from before 0.8.1) is taken as its server is set.
- When the VM answers and its server does not, twice in a row, the keeper runs `vm_boot.py` again:
  at once, after 90 s, 10 min, then every 30 min; in idle mode three times at most, since every
  start resets the idle clock. The model on :8081 is not touched. `wake.json` marks a
  wake under way, which restarts the server itself.
- A release that fails is tried again with the next beat; the keeper does not leave a machine
  that still bills.
- On Windows a scheduled task, `Colab-yoga keeper`, runs `keeper_guard` every 5 minutes, which
  starts a keeper that died; the keeper sets it while there is a machine and removes it with the
  machine. A task not renewed for 48 hours deletes itself. A keeper writes `rev` into `keeper.json`: a console or wake that needs a newer one
  replaces it. macOS has no such guard: there the console restarts the keeper.
- Reminders (`due()`): the CU line and every 50 CU after it; 1, 2, 4, 8… hours without use; 30 and
  10 minutes before `until`; 11 and 23 hours of age; 10 minutes without a heartbeat; the end of a
  machine nobody released. The keeper writes them to `reminders.json` and starts
  `Colab-yoga --background` (tray only), and the console shows those it has not shown yet.
- A redeploy asks for the type the machine has, whatever is chosen for the next one: another type
  would release it first.

## Billing

Colab books compute units about every 5 minutes, each step roughly `consumptionRateHourly`
times the time since the previous one; between steps the balance does not move. The console
therefore shows what the ledger deducted, not uptime × rate:

- The keeper reads `ccu-info` every 15 s between its beats (and once after it releases), and writes
  what changed at once, else every 45 s; `auth_status` also writes when nothing is assigned, or when
  no keeper has written for 60 s. While the keeper's figures are fresh (under 2 minutes old) the
  console takes balance, rate and count from them and runs `auth_status` only when something
  changed, and every 10 minutes; without an instance every 80 s, or 5 minutes from the tray.
  Both fold the reading into `ledger.json` (`ledger_observe`): `idle_balance` is the last
  balance with nothing assigned, and a session (a stretch with assignments) keeps
  `start_balance` and `points`, the readings where the balance dropped. `wake` reads once
  right before it allocates.
- Spent this session = `start_balance` − balance. It is exact when the session started from an
  `idle_balance` read within 2 h; otherwise it counts from the session's first reading and the
  console shows it as "≥ … 自 HH:MM 起". A rise in the balance is a top-up: it moves
  `start_balance` up and is never counted as negative spending. Next to it the card shows
  "约 X 待结算": the shown rate times the time since the last settlement (or the session start),
  at most 10 minutes' worth, so the first minutes do not read as a bare 0.00. It is labelled as
  an estimate and never added to the deducted figure. Observed twice (1 and 3 minutes): the
  time between the last settlement and a release was never deducted afterwards, so at release
  the pending figure is an upper bound.
- The rate shown is measured from the points once the last 35 min hold at least 3 steps
  (single steps jitter by several percent); until then it is the advertised rate, labelled so.
  The server's `session_cu_used` (uptime × a per-GPU table) is only a fallback while no
  ledger reading exists.
- When a colab_keepalive.py daemon covers the runtime the keeper exits after 20 min (above),
  and the ledger is read by the console's account poll instead (every 40 s with the window
  shown, 80 s from the tray), so settlement times are coarser.

### What a session went to, and past sessions

- The server counts the runtime's seconds by what its watchdog sees every 5 s: loading a model,
  inference, or neither (`use` in the status; the time before its first look counts as loading). It
  keeps them in `/content/colab_yoga_use.json`, so a server started anew goes on counting. The bill
  card divides what the ledger deducted by those shares: Colab charges them all alike.
- `bridge/books.py` keeps `book.json`: every reading of the balance, every list of machines and every
  reason for an end is one fact, folded in under a system lock (`books.lock`, which the system drops
  with its process and nobody deletes) by whichever command has it. `history.json` is made from it
  and holds the last 400 finished sessions, without account, endpoint or model; the console only
  reads it.
- CU are added up from the drops between readings. A drop larger than the machine can have cost in
  the time it ran is not the session's (units that expired, or were used elsewhere) and makes it
  inexact, as do a gap of over 2 hours and a new machine before the last charge is booked. The last
  charge is waited for 7 minutes; until then the session is inexact, shown as "≥".
- The reason is the weightiest claimed: released by hand, then the keeper's own (idle, or a time),
  then gone from the account's list. A session ends when Colab confirmed the release, else when it
  was last seen to run, never when somebody noticed.
- Bookkeeping never fails a command; what went wrong is in `keeper.json` as `books_trouble`.

### Which units expire first

Units expire 90 days after they arrive, but `ccu-info` and the plan page give only the total. So
`auth_status` folds each balance it reads into lots (`bridge/credit_lots.py`, kept in
`credits.json` by a hash of the account's email) and returns them as `credits`, soonest to expire
first. The keeper does not: it cannot tell whose balance it reads after an account switch.

- A rise is a lot that arrived since the reading before, so its expiry is counted from that
  reading: the earliest it can be, shown as "最早" when the two readings are over a day apart. A
  rise of 1 CU or less corrects the newest lot.
- A drop comes off the lot that expires first. Colab does not document its order; this is an
  assumption, and the console says so.
- What was there at the first reading is one lot with only a latest expiry ("最晚"). `credits --lot
  2026-01-31=500 --lot …` replaces the guess: name every arrival since the oldest one; the balance
  is what is left of the newest, and anything beyond them came earlier. Until then the card gives no
  countdown or daily figure. "每一批" has a form for it (`console/arrivals.go`), filled with the
  arrivals known so far, which runs the same command.
- The lots always add up to the balance. Use between two readings that also hold an arrival makes
  that lot smaller than what was granted and leaves the difference on older ones. When such a lot is
  over (2 days past the last day it can live) and its units are still there, they go to the next lot;
  if no reading was taken for over a day around its expiry, they are an arrival that hid it, dated
  from the last reading before.
- The bill card's daily figure is the largest of (this lot and all before it) ÷ (days to its
  expiry), over the lots there are now; later arrivals are not in it.
