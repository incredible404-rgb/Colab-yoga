# Colab-yoga and colab-gpu-llm-service: what they share

The two repositories ship separately but run on the same machine against the same Colab account.
This file lists every place where one relies on the other. A change to any row is a change to
both repositories, made in one pull request each and released together; nothing outside this list
may be relied on. colab-gpu-llm-service's AGENTS.md points here.

## Shared with the official colab CLI (google-colab-cli)

| What | Where | Rule |
|---|---|---|
| colab-cli release | Colab-yoga `bridge/requirements.txt`; colab-gpu-llm-service `pyproject.toml` and `COLAB_CLI_VERSION` in `scripts/colab_path.py` | Always the same version. colab-gpu-llm-service's preflight warns when the uv tool or the Colab-yoga install differ. |
| Google OAuth token | OS keyring entry of colab-cli (`colab_cli.auth.KEYRING_SERVICE_NAME` / `KEYRING_USERNAME`): Windows Credential Manager, macOS Keychain | Read and written only through that entry. A `~/.config/colab-cli/token.json` from colab-cli 0.7.5 or older is moved in on first read and deleted, as colab-cli does. Never write a token file. |
| Named sessions | `~/.config/colab-cli/sessions.json` through `colab_cli.common.state.store` | Colab-yoga's session is `easycolab` (colab-gpu-llm-service also accepts `colab-yoga`). Another model started by colab-gpu-llm-service goes to the machine of that type that is already there, under the name it has; a machine named by Colab-yoga stays kept by Colab-yoga. Binding the same account again keeps every record; another account drops only records whose endpoint it does not hold. |
| colab-cli internals | `colab_account.py` and `lazy_import.py`, written in colab-gpu-llm-service (`scripts/`) and carried unchanged in Colab-yoga's `bridge/`, pinned in `tools/model_kit.json` | They are not a public API. Signing in, the token, renting, releasing and Colab's port proxy are in these two files alone. What is used outside them is `state` (`client`, `store`, `sync_sessions`, `prune_session`, `history`), `SessionState`, `ColabRuntime`, `ContentsClient` and the command `colab exec`. All of it is listed in colab-gpu-llm-service's `tests/test_official.py`, which its Upstream workflow runs against the newest release every week. Something new is added to that list first. |

## colab-gpu-llm-service → Colab-yoga

| What | Where | Rule |
|---|---|---|
| The copy an install carries | `scripts/` and `LICENSE` files named in Colab-yoga's `tools/model_kit.json` (commit and SHA-256 of each) | They run on the bundled Python 3.12 with the standard library alone, from a folder that every update replaces: `COLAB_USER_MODELS` and `COLAB_LLM_SECRETS` name what is kept elsewhere. `colab_kernel.py --runners-only` works with no settings at all and then leaves Tailscale and every secret out of the runners. Moving the pin: `python tools/model_kit.py --pin <clone>`. |
| Managing the model list | `add_model.py inspect\|add\|remove\|restore\|list` next to `local_mcp.py` | The last stdout line is JSON with `ok`, else `error` in the user's language. `inspect` answers `repo`, `recommended`, `choices[]` (`id`, `quant`, `size_gb`, `need_gb`, `fits`, `context`, `why`) or `suggestions[]` (`repo`, `downloads`); `add <link> --choice=<id>` `remove <slug>` and `restore <slug>` answer `slug`, `name` and export the runners file themselves (neither mutates Magpie's `providers.json`; Magpie discovers the live loaded model via `plugins/magpie-colab-yoga`). `list` answers `removed[]` (`slug`, `name`): what `restore` can put back. A version without a command exits with 2 and prints nothing on stdout. `HF_TOKEN` is taken from the environment. |
| Runners file | `colab_kernel_runners.json` exported by `colab_kernel.py` into the Colab-yoga install or `%LOCALAPPDATA%\Colab-yoga` (`~/Library/Application Support/Colab-yoga`) | Fields `slug`, `alias`, `title`, `name`, `tags`, `note`, `base` (the original model's repository, when known), optional `engine` (`"llamacpp"` or `"strata"`), optional `context`, `max_output`, `vision`, `reasoning` (Magpie spec metadata applied when that model loads), `root_dir`, `files`, `code`, and `added` (true) on a model the user added from a link. Runners listening on `:8081` (llama.cpp or Strata) expose `/health` (with optional `loaded` bool), `/v1/models`, `/slots` (and `/v1/status` activity counters on Strata), and record their process group id in `/content/.llm_8081.pgid` for engine-agnostic stop/hot-swap. `code` prints a line containing `总启动耗时` once the model serves: Colab-yoga reports it ready then. The script may go on after that line (warm-up, giving memory back) and may be ended with SIGTERM while it does; what has to outlive it (the inference server, tailscaled) runs in a session of its own. Colab-yoga reads `name`, `local_subdir` and `size` of `files` to find a model's weights under `root_dir`, and keeps or deletes them there (plus `role == "mmproj"` as a vision fallback when `vision` is omitted). Colab-yoga knows no model of its own; see "The model list" in [architecture.md](architecture.md). |
| Local MCP helper | `local_mcp.py start\|status\|stop`, found through `COLAB_LOCAL_MCP_SCRIPT`, `local_mcp_bridge.json` (`script`) or the agent skill folders | The last stdout line is JSON without a token. Config and token stay in `~/.config/colab-cli/local-mcp.json`, of which Colab-yoga writes `cwd` alone. |
| Keep-alive daemon state | `~/.config/colab-cli/keepalive-<session>.json` (`pid`, `endpoint`; its other fields are colab-gpu-llm-service's own) | Colab-yoga's keeper treats a live `pid` on the same endpoint as covered and stands down; `stop_all` ends that `pid`. |

## Colab-yoga → colab-gpu-llm-service

| What | Where | Rule |
|---|---|---|
| Bridge commands | `<install>/runtime/python` `-u bridge/colab_yoga_bridge.py auth_status \| auth_url \| auth_code <code> \| wake --gpu G` | `wake` prints `WAKE_URL:` or `WAKE_ERROR:` lines (`wake --grab` and `wake --load` are the console's, not relied on here); the others print one JSON object. The install is found through `COLAB_YOGA_DIR`, then `appDir` in `install.json`, then the default install folder. |
| In-VM status | `GET http://127.0.0.1:7860/health` inside the VM | The keep-alive daemon's beat reads it (2 s limit, failure ignored) to count downloads, loads and an extended idle timer as activity. `llm_online` is false while a model loads. Its fields are in [api.md](../skills/colab-yoga/references/api.md). |
| Local address | `http://127.0.0.1:3427` | Where `colab-llm` says the model is when Colab-yoga keeps the machine. colab-gpu-llm-service's own address is `127.0.0.1:3428`, open only while its keep-alive daemon keeps a machine. |

## Bumping colab-cli

1. The Upstream workflow of colab-gpu-llm-service opens an issue when there is a newer release, with what the tests of both projects say. Read the upstream changes too: the tests do not reach Colab.
2. colab-gpu-llm-service: change the version in `pyproject.toml` and `scripts/colab_path.py`, follow what broke in `scripts/colab_account.py`, run the tests, merge.
3. Colab-yoga: run `python tools/model_kit.py --pin <clone>`, change `bridge/requirements.txt` (new wheels hash-pinned), run `python tools/install.py --root <temp> --check`, merge. The same on the `nsh-architecture` branch.
4. On each machine update both in the same sitting (`uv tool upgrade colab-gpu-llm-service`, or the uv tool google-colab-cli beside a clone). A 0.7.5 install next to a newer one loses the token.
