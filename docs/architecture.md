# Colab-yoga architecture

Colab-yoga runs the owner's own LLMs (colab-gpu-llm-service's colab_kernel runners, using either
`llama-server` or `Strata`) on a Colab GPU and serves them on `:8081`. The console passes
`http://127.0.0.1:3427` on this PC through to it, unread and unlogged. Beyond that it manages the GPU:
what it costs, which model runs, whether each way in works, and that the runtime stays alive
exactly as long as it is used. LLM only: no video, image, ComfyUI or Gradio API gateway.

## Parts (one repo)

| Dir | Runs on | What |
|---|---|---|
| `console/` | this PC / Mac | `Colab-yoga.exe` (Windows) / `Colab-yoga.app` (macOS), TypeScript on nsh (Native Shell), native UI, tray / menu-bar icon |
| `bridge/` | this PC / Mac | `colab_yoga_bridge.py`, run by the bundled Python: Google account, wake, URL and token recovery, release, the detached keeper |
| `server/` | the Colab VM | `colab_yoga_server.py` (HTTP API + idle watchdog + MCP forwarder), `vm_boot.py` (what wake runs in the VM kernel) |
| `plugins/magpie-colab-yoga/` | this PC / Mac (inside Magpie) | Native zero-dependency Magpie provider plugin: exposes only the live loaded model (0 when idle/offline) with exact specs and engine-aware protocols, without writing `providers.json` |
| `tools/` | this PC / Mac | `install.py`: check, build, lay out the install dir, shortcuts, migration; `package.py`: build portable release zip |

## Install layout (`%LOCALAPPDATA%\Programs\Colab-yoga` on Windows, `~/Library/Application Support/Programs/Colab-yoga` on macOS)

```
Colab-yoga.exe  (or Colab-yoga.app on macOS)
nsh\, dxcompiler.dll                      Windows: what the exe loads - the console's code and assets, Direct3D's shader compiler
runtime\python.exe, runtime\pythonw.exe   Windows: python.org embeddable CPython 3.12.10 (python312._pth: python312.zip, ".", "..", "..\site-packages")
runtime/bin/python3                        macOS arm64: python-build-standalone CPython 3.12.10 (colab_yoga.pth: "../../../..", "../../../../site-packages")
site-packages/                             the packages pinned in bridge/requirements.txt (trimmed for 1.0)
bridge/colab_yoga_bridge.py
server/colab_yoga_server.py, server/vm_boot.py
plugins/magpie-colab-yoga/                native Magpie provider plugin (installed and packaged with the app)
skills/colab-yoga/SKILL.md, references/api.md   release zip only: the agent skill, copy this folder into an agent's skills directory
colab_kernel_runners.json                 not part of the repo or a release; exported here or into ConfigDir by colab-gpu-llm-service
```

The release zip is the same tree under a `Colab-yoga/` folder (plus README.txt, LICENSE, NOTICE,
without `colab_kernel_runners.json`). The binary uses its own directory (or the folder holding
`Colab-yoga.app` on macOS) as the install when `bridge/colab_yoga_bridge.py` is beside it, so an
unzipped package runs where it was unpacked; otherwise it falls back to `<LocalDir>/Programs/Colab-yoga`
(a dev build run from `console/.nsh/out`). Config and state stay in `%LOCALAPPDATA%\Colab-yoga` on
Windows and `~/Library/Application Support/Colab-yoga` on macOS either way.

Self-contained setup (`tools/install.py`, `tools/package.py`): nothing is copied from another
application. `runtime\` is made from the CPython embeddable zip pinned by URL and SHA-256 in
`tools/install.py`; `site-packages\` is installed from `bridge/requirements.txt` (versions and
wheel hashes pinned; `pip install --target --platform win_amd64 --python-version 3.12
--only-binary=:all: --no-deps --require-hashes`) with a host Python's pip. An existing `runtime\`
or a `site-packages\` that already matches the lock is left alone. Bumping Python means changing
the URL and hash in `install.py`; bumping a package means changing `bridge/requirements.txt`.

Config and state: `%LOCALAPPDATA%\Colab-yoga\settings.json`, `keeper.json`, `ledger.json` (the
official balance as read, below), `history.json` (completed sessions and end reasons, written by
the bridge, read-only in the console), `keep.json` / `reminders.json` (per-machine keep policy),
`server_token.json` (the control token below; per user, never in the repo or a package).

Runner exports may contain keys. They are never committed or packaged. The bridge and console
use the first existing `colab_kernel_runners.json` in this order, checking the explicit
`COLAB_YOGA_RUNNERS` file first, then `COLAB_YOGA_DIR`, the program folder, the user config
folder and the default installation folder. The first-run exporter normally writes to the config folder.

### The console

`console/src/core/` reads what other programs write and knows no window; `store.ts` is the state and
what is done with it, and outlives the window; `steps.ts` and `ways.ts` say what comes next and
whether each way in works, for the pages, the command palette and agents alike; `pages/` is made of
`ui/`, the only place that names a color. The store is written against `core/host.ts`: the app runs on
`systemHost.ts`, the tests on `tests/fakeHost.ts`. The runtime starts only programs its manifest names,
so everything on this PC goes through the bridge, and it ends what it started with itself: whatever has
to live on is started outside its job (`bridge/win_detached.py`).

The look and the motion are in [console/DESIGN.md](../console/DESIGN.md).

### The model list

The models are the entries of that file: one per slug, with `alias` (the name llama-server
reports on `/v1/models`), `title`, `root_dir`, `files[]` (`size` in bytes) and the boot script
`code`, and optionally a display `name`, `tags[]` and a `note`. Both the console and the server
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
it is dismissed; a release that is not known to have gone through stays on every page (`Failure` and
`ReleaseBar` in `console/src/ui/page.tsx`).
How long each model took is kept in `settings.json` as `loadTimes`, apart for a first load on a
machine, which downloads, and a later one.
Since 1.5.1, the server checks the requested hash and gives the loader those same bytes,
parsed once. A mismatch or a competing model returns 409 before the current model is stopped.
The private status reports `loading_model_id` so a second console can follow that load.

### The local address

The address is a process of its own on both systems (`bridge/local_address.py`, on the bundled Python),
as the runtime the console is written on has no server. So the console can restart, crash or be
replaced while an agent goes on talking to the model. The bridge's `local_start` starts it, or answers
that it runs; its version is a hash of that file, and one of another version or install is told to
stop, which frees the port at once and finishes the answers under way. The console looks after it
every 20 s, tells it to forget the way when the machine is another one, and stops it when it quits with
no machine left. It ends itself after 10 minutes without a keeper and a console.

It has a second door for the console, on a port of its own with a key that only this user's files hold
(`local_address.json`). The console's own calls go through there, and it keeps a request open for
what agents ask at `/mcp`: the process hands one over, and the answer comes back by another request.
Without a console `/mcp` says so. Where `HTTP_PROXY` would catch the console's loopback requests, one
process of the bridge (`local_pipe`) carries them.

The Go console of the same profile and this one make room for each other on the port: the one that
is open last has it, and the other says who does until that one is gone.

It listens on `127.0.0.1:3427` (loopback only, a fixed port, since agents are
configured with it) and passes a request on in three steps:

1. The bridge's `gateway` command asks Colab for its own port proxy to the runtime
   (`GET /tun/m/runtime-proxy-token?endpoint=…&port=7860`, what Colab's page and VS Code extension
   use). The answer is a URL and a pass good for an hour; the process renews it five minutes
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

The console's own calls (`/api/…`) take the same way. A server from before 1.5 names
a tunnel of its own, and is asked there directly until it is redeployed.

The address answers only to its own name (against DNS rebinding) and refuses pages of other sites
by their `Origin`; pages this PC serves and apps' own schemes are let in with CORS headers.

`/mcp` there is answered by the console itself (`console/src/agents.ts`): MCP over Streamable HTTP,
one JSON answer to a request, no session. Its tools call the console's own actions. `wake` and
`release` do nothing until `agentsMayWakeAndRelease` is true in settings.json, which only the
switch in the window sets. Release affects every assignment on that account. The setup dialog
(`bridge/agent_links.py`) verifies each existing client entry before changing it with the client's own CLI. OpenCode gets a copyable command.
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

Wake starts it after the server URL is known. The keeper checks at most once per 60 seconds
on a background thread, so an 8-second readiness wait cannot stall the kernel heartbeat.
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
there and change it together with `server/colab_yoga_server.py` and the console's `StatusFields` (`console/src/core/status.ts`); this file does not repeat it.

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
- The keeper (`colab_yoga_bridge.py keeper`, detached pythonw, rev 3) runs one short kernel
  execution every 30 s, which is what stops Colab reclaiming a CLI runtime after 21–35 min. It keeps
  its connection to the kernel from one beat to the next; a beat that gets no answer on it within
  20 s is made again at once on a new one, so no beat depends on an old connection.
  In that execution it reads `/health` and `colab_yoga_use.json` inside the VM. What it does with
  the machine follows the owner's keep choice; it ends when the assignment disappears, and in idle
  mode also when the server has been gone for 20 min. When a colab_keepalive.py daemon (Track A)
  already covers the runtime it does not stop at once: it skips its own heartbeat and the in-VM
  status read for that cycle, and because it then sees no server status it exits with
  `server_unreachable` once 20 min have passed since it last read one, leaving the daemon
  to keep the runtime alive.
- The server's watchdog counts as use: model download/load, and any inference on :8081
  (`/slots`: busy slot, token counters, `id_task`, last-request stamps), which is how web,
  Magpie and MCP chats keep the runtime. A model that is `stuck` (its processes there, `/health`
  silent for 30 s) does not count. It samples every 5 s, so a chat resets the idle countdown within
  5 s; the console polls the status every 2.5 s and counts the seconds down locally in between,
  re-anchoring on each poll (for at most 60 s without one).

## Billing

Colab books compute units about every 5 minutes, each step roughly `consumptionRateHourly`
times the time since the previous one; between steps the balance does not move. The console
therefore shows what the ledger deducted, not uptime × rate:

- The keeper reads `ccu-info` every 15 s between its beats (and once after it releases);
  `auth_status` also writes when nothing is assigned, or when no keeper has read for 45 s.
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
