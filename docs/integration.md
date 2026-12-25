# Colab-yoga and colab-gpu-llm-service: what they share

The two repositories ship separately but run on the same machine against the same Colab account.
This file lists every place where one relies on the other. A change to any row is a change to
both repositories, made in one pull request each and released together; nothing outside this list
may be relied on. colab-gpu-llm-service's AGENTS.md points here.

## Shared with the official colab CLI (google-colab-cli)

| What | Where | Rule |
|---|---|---|
| colab-cli release | Colab-yoga `bridge/requirements.txt`; colab-gpu-llm-service `scripts/colab_path.py` `COLAB_CLI_VERSION` | Always the same version. colab-gpu-llm-service's preflight warns when the uv tool or the Colab-yoga install differ. |
| Google OAuth token | OS keyring entry of colab-cli (`colab_cli.auth.KEYRING_SERVICE_NAME` / `KEYRING_USERNAME`): Windows Credential Manager, macOS Keychain | Read and written only through that entry. A `~/.config/colab-cli/token.json` from colab-cli 0.7.5 or older is moved in on first read and deleted, as colab-cli does. Never write a token file. |
| Named sessions | `~/.config/colab-cli/sessions.json` through `colab_cli.common.state.store` | Colab-yoga's session is `easycolab` (colab-gpu-llm-service also accepts `colab-yoga`). Binding the same account again keeps every record; another account drops only records whose endpoint it does not hold. |
| colab-cli internals used directly | Colab-yoga bridge: `auth` (scopes, redirect URI, keyring names, `LEGACY_TOKEN_PATH`), `client` (Accelerator, Variant, Shape, resolve_assign_shape, PostAssignmentResponse, Assignment, ColabRequestError, TooManyAssignmentsError, `Client`, `Prod`, `Client._get_assignment`, and the variables `COLAB_CLI_ASSIGN_RETRIES` / `COLAB_CLI_REQUEST_TIMEOUT` that `wake --grab` sets), `common.state` (its `_client` is set by the bridge), `state.SessionState`, `state.StateStore`, `runtime.ColabRuntime`, `contents.ContentsClient` (its `requests` is replaced by a shared session); modules colab-cli imports for commands the bridge does not run are kept from loading (`SPARED` in `bridge/lazy_import.py`). colab-gpu-llm-service: the `colab` commands `new`, `exec`, `stop`, `sessions`, `usage`, plus, in the keep-alive daemon, `common.State`, `common._apply_proxy_info`, `client.ColabRequestError`, `utils.get_status_code`, `runtime.ColabRuntime` (the in-process heartbeat; its `execute_code` timeout is an idle limit since 0.8.0) and `auth.KEYRING_SERVICE_NAME` / `KEYRING_USERNAME` | These are not a public API. Bumping colab-cli means checking each of them against the new release before the pin moves. |

## colab-gpu-llm-service → Colab-yoga

| What | Where | Rule |
|---|---|---|
| The copy an install carries | `scripts/` and `LICENSE` files named in Colab-yoga's `tools/model_kit.json` (commit and SHA-256 of each) | They run on the bundled Python 3.12 with the standard library alone, from a folder that every update replaces: `COLAB_USER_MODELS` and `COLAB_LLM_SECRETS` name what is kept elsewhere. `colab_kernel.py --runners-only` works with no settings at all and then leaves Tailscale and every secret out of the runners. Moving the pin: `python tools/model_kit.py --pin <clone>`. |
| Managing the model list | `add_model.py inspect\|add\|remove\|restore\|list` next to `local_mcp.py` | The last stdout line is JSON with `ok`, else `error` in the user's language. `inspect` answers `repo`, `recommended`, `choices[]` (`id`, `quant`, `size_gb`, `need_gb`, `fits`, `context`, `why`) or `suggestions[]` (`repo`, `downloads`); `add <link> --choice=<id>` `remove <slug>` and `restore <slug>` answer `slug`, `name`, `magpie` and export the runners file themselves (`add`/`restore` do not inject unloaded models into Magpie; `remove` cleans up only if already listed/specced). `list` answers `removed[]` (`slug`, `name`): what `restore` can put back. A version without a command exits with 2 and prints nothing on stdout. `HF_TOKEN` is taken from the environment. |
| Runners file | `colab_kernel_runners.json` exported by `colab_kernel.py` into the Colab-yoga install or `%LOCALAPPDATA%\Colab-yoga` (`~/Library/Application Support/Colab-yoga`) | Fields `slug`, `alias`, `title`, `name`, `tags`, `note`, `base` (the original model's repository, when known), optional `engine` (`"llamacpp"` or `"strata"`), optional `context`, `max_output`, `vision`, `reasoning` (Magpie spec metadata applied when that model loads), `root_dir`, `files`, `code`, and `added` (true) on a model the user added from a link. Runners listening on `:8081` (llama.cpp or Strata) expose `/health` (with optional `loaded` bool), `/v1/models`, `/slots` (and `/v1/status` activity counters on Strata), and record their process group id in `/content/.llm_8081.pgid` for engine-agnostic stop/hot-swap. `code` prints a line containing `总启动耗时` once the model serves: Colab-yoga reports it ready then. The script may go on after that line (warm-up, giving memory back) and may be ended with SIGTERM while it does; what has to outlive it (the inference server, tailscaled) runs in a session of its own. Colab-yoga reads `name`, `local_subdir` and `size` of `files` to find a model's weights under `root_dir`, and keeps or deletes them there (plus `role == "mmproj"` as a vision fallback when `vision` is omitted). Colab-yoga knows no model of its own; see "The model list" in [architecture.md](architecture.md). |
| Local MCP helper | `local_mcp.py start\|status\|stop`, found through `COLAB_LOCAL_MCP_SCRIPT`, `local_mcp_bridge.json` (`script`) or the agent skill folders | The last stdout line is JSON without a token. Config and token stay in `~/.config/colab-cli/local-mcp.json`, of which Colab-yoga writes `cwd` alone. |
| Keep-alive daemon state | `~/.config/colab-cli/keepalive-<session>.json` (`pid`, `endpoint`) | Colab-yoga's keeper treats a live `pid` on the same endpoint as covered and stands down; `stop_all` ends that `pid`. |

## Colab-yoga → colab-gpu-llm-service

| What | Where | Rule |
|---|---|---|
| Bridge commands | `<install>/runtime/python` `-u bridge/colab_yoga_bridge.py auth_status \| auth_url \| auth_code <code> \| wake --gpu G \| stop_all` | `wake` prints `WAKE_URL:` or `WAKE_ERROR:` lines (`wake --grab` and `wake --load` are the console's, not relied on here); the others print one JSON object. The install is found through `COLAB_YOGA_DIR`, then `appDir` in `install.json`, then the default install folder. |
| In-VM status | `GET http://127.0.0.1:7860/health` inside the VM | The keep-alive daemon's beat reads it (2 s limit, failure ignored) to count downloads, loads and an extended idle timer as activity. `llm_online` is false while a model loads. Its fields are in [api.md](../skills/colab-yoga/references/api.md). |

## Bumping colab-cli

1. Read the upstream changes since the current pin and check every row of "colab-cli internals used directly".
2. Colab-yoga: change `bridge/requirements.txt` (new wheels hash-pinned) and run `python tools/install.py --root <temp> --check`.
3. colab-gpu-llm-service: change `COLAB_CLI_VERSION` and the documented install commands, run the unit tests.
4. Merge both, then on each machine update the uv tool (`python -m uv tool install --force "google-colab-cli==<version>"`) and Colab-yoga in the same sitting; a 0.7.5 install next to a newer one loses the token.
