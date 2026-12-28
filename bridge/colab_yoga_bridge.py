#!/usr/bin/env python3
"""
Colab-yoga Bridge: manages Google Colab GPU runtimes, server deployment,
URL discovery, and detached heartbeat.
Derived from EasyColab's colab_bridge.py (original author wy51ai, Apache 2.0).

Supports subcommands:
  - auth_status  : Check OAuth login state, CU balance, hourly burn rate, and active VMs
  - auth_url     : Generate Google OAuth2 authorization URL
  - auth_code    : Exchange Google authorization code and save token (for a different account
                   only the local session records it does not hold are dropped)
  - auth_logout  : Disconnect and clear local tokens and sessions
  - wake         : Provision/reuse Colab GPU VM, upload colab_yoga_server.py, the runners and a
                   fresh control token, run vm_boot.py, then make sure a keeper is running.
                   With --grab it asks again and again while Colab has no machine to give
  - stop_all     : Terminate and unassign all active Colab VMs on account
  - discover_url : Read the running server's tunnel URL and control token from the VM without
                   redeploying
  - keeper       : Detached heartbeat daemon that keeps the Colab runtime alive while active
  - keeper_start : Make sure a keeper is running; prints whether one was, started or failed
  - mcp_start    : Start the local MCP server by hand; wakes no GPU
  - probe        : GET URLs without a proxy, for the console's access checks
"""
import contextlib
import errno
import os
import re
import subprocess
import sys
import tempfile
import json
import time
import threading
import argparse
from functools import partial

# The bundled Windows Python searches only what its ._pth lists, not the folder of the script it runs.
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import json_file
import keep_policy
from lazy_import import Lazy as _Lazy


def _ensure_utf8_stdio():
    """Ensure child process streams use UTF-8 on Windows / macOS."""
    for stream_name in ("stdout", "stderr"):
        stream = getattr(sys, stream_name, None)
        if stream is not None and hasattr(stream, "reconfigure"):
            try:
                stream.reconfigure(encoding="utf-8", errors="replace")
            except Exception:
                pass


_ensure_utf8_stdio()

# Every command is a process of its own, and most need little of this: each is imported on first use.
books = _Lazy("books")
credit_lots = _Lazy("credit_lots")
requests = _Lazy("requests")
keyring = _Lazy("keyring")
keyring_errors = _Lazy("keyring.errors")
google_errors = _Lazy("google.auth.exceptions")
Request = _Lazy("google.auth.transport.requests", "Request")
AuthorizedSession = _Lazy("google.auth.transport.requests", "AuthorizedSession")
Credentials = _Lazy("google.oauth2.credentials", "Credentials")
InstalledAppFlow = _Lazy("google_auth_oauthlib.flow", "InstalledAppFlow")
_cli_auth = _Lazy("colab_cli.auth")
state = _Lazy("colab_cli.common", "state")
SessionState = _Lazy("colab_cli.state", "SessionState")
StateStore = _Lazy("colab_cli.state", "StateStore")
Client = _Lazy("colab_cli.client", "Client")
Prod = _Lazy("colab_cli.client", "Prod")
Accelerator = _Lazy("colab_cli.client", "Accelerator")
Variant = _Lazy("colab_cli.client", "Variant")
Shape = _Lazy("colab_cli.client", "Shape")
resolve_assign_shape = _Lazy("colab_cli.client", "resolve_assign_shape")
PostAssignmentResponse = _Lazy("colab_cli.client", "PostAssignmentResponse")
Assignment = _Lazy("colab_cli.client", "Assignment")
ColabRequestError = _Lazy("colab_cli.client", "ColabRequestError")
TooManyAssignmentsError = _Lazy("colab_cli.client", "TooManyAssignmentsError")
ColabRuntime = _Lazy("colab_cli.runtime", "ColabRuntime")
ContentsClient = _Lazy("colab_cli.contents", "ContentsClient")

_NO_WINDOW = {"creationflags": 0x08000000} if sys.platform == "win32" else {}  # CREATE_NO_WINDOW


_HTTP = None
HTTP_TIMEOUT_S = 60


def _http():
    """This process's requests.Session: the TLS connection to the Colab proxy is used again instead
    of negotiated for every request. A request that names no timeout gets one."""
    global _HTTP
    if _HTTP is None:
        _HTTP = requests.Session()
        _HTTP.request = partial(_HTTP.request, timeout=HTTP_TIMEOUT_S)
    return _HTTP


def _contents(sess):
    """colab-cli's client for the VM's files, on this process's connections: by itself it opens one
    for each request and waits for the answer without end."""
    client = ContentsClient(sess)
    if "colab_cli.contents" in sys.modules:
        sys.modules["colab_cli.contents"].requests = _http()
    return client


def _load_client_config() -> dict:
    cfg_path = os.path.expanduser("~/.colab-cli-oauth-config.json")
    if os.path.exists(cfg_path):
        with open(cfg_path, "r", encoding="utf-8") as f:
            return json.load(f)
    from importlib import resources

    res = resources.files("colab_cli").joinpath("oauth_config.json")
    return json.loads(res.read_text(encoding="utf-8"))


class _FromColabCli:
    """A class attribute whose value is colab_cli.auth's, read when it is asked for."""

    def __init__(self, name: str):
        self._name = name

    def __get__(self, _obj, _owner):
        return getattr(_cli_auth, self._name)


class TokenStore:
    """The Google OAuth token, shared with the colab CLI and colab-gpu-llm-service: the CLI's
    own OS keyring entry (Windows Credential Manager, macOS Keychain) since colab-cli 0.7.6.
    A token.json left by colab-cli 0.7.5 or older is moved into the keyring on first read,
    as the CLI itself does, and deleted once that write succeeded; if the write fails the file
    is kept and still used. A keyring entry that is not JSON gives way to a usable file.
    Raises KeyringError (every backend failure, whatever type the backend used) or OSError
    when the store cannot be read, ValueError when nothing saved can be parsed."""

    service = _FromColabCli("KEYRING_SERVICE_NAME")
    username = _FromColabCli("KEYRING_USERNAME")
    legacy_path = _FromColabCli("LEGACY_TOKEN_PATH")

    @staticmethod
    def _call(func, *args):
        # The Windows backend re-raises Credential Manager failures (e.g. 1312, no logon session
        # over SSH) as win32ctypes' pywintypes.error, which is neither KeyringError nor OSError.
        try:
            return func(*args)
        except keyring_errors.KeyringError:
            raise
        except Exception as err:
            raise keyring_errors.KeyringError("%s: %s" % (type(err).__name__, err)) from err

    def read(self):
        raw = self._call(keyring.get_password, self.service, self.username)
        has_legacy = os.path.exists(self.legacy_path)
        if raw:
            try:
                json.loads(raw)
            except ValueError:
                if not has_legacy:
                    raise
            else:
                self._remove_legacy()
                return raw
        if not has_legacy:
            return None
        with open(self.legacy_path, "r", encoding="utf-8") as f:
            raw = f.read()
        json.loads(raw)  # a corrupt file stays where it is (ValueError: offer rebinding)
        try:
            self._call(keyring.set_password, self.service, self.username, raw)
        except keyring_errors.KeyringError:
            return raw
        self._remove_legacy()
        return raw

    def write(self, raw: str) -> None:
        self._call(keyring.set_password, self.service, self.username, raw)
        self._remove_legacy()

    def delete(self) -> None:
        try:
            self._call(keyring.delete_password, self.service, self.username)
        except keyring_errors.PasswordDeleteError:
            # The macOS backend raises this for any Keychain failure, not only "not found".
            if self._call(keyring.get_password, self.service, self.username) is not None:
                raise
        self._remove_legacy()

    def _remove_legacy(self) -> None:
        # Best effort, as in colab-cli: a stale file the keyring already supersedes must not
        # turn a successful keyring write into an error.
        try:
            os.remove(self.legacy_path)
        except OSError:
            pass


TOKEN_STORE = TokenStore()


def _load_saved_creds():
    """The saved Credentials, or None when no account is bound. ValueError for a token that
    cannot be parsed; KeyringError / OSError when the store cannot be read."""
    raw = TOKEN_STORE.read()
    if not raw:
        return None
    return Credentials.from_authorized_user_info(json.loads(raw), _cli_auth.PUBLIC_SCOPES)


_CHECKED_CREDS = None  # what _has_valid_token just validated or refreshed, for the same process to reuse
AUTH_REFRESH_ATTEMPTS = 3
AUTH_REFRESH_TIMEOUT_S = 5


def _reason(err: BaseException) -> str:
    """What an error says, for a line people read, log and paste into issues. requests names the whole
    address, and the query of the runtime's carries its proxy token."""
    return re.sub(r"(https?://[^\s?]+)\?\S+", r"\1", str(err))


class AuthUnavailableError(Exception):
    """Verification failed without establishing that the saved account is signed out."""

    def __init__(self, message: str, retryable: bool = False, reauth_required: bool = False):
        super().__init__(message)
        self.retryable = retryable
        self.reauth_required = reauth_required


def _auth_unavailable(err: AuthUnavailableError) -> None:
    result = {"ok": False, "retryable": err.retryable, "error": str(err)}
    if err.reauth_required:
        result["reauth_required"] = True
    print(json.dumps(result))


def _signed_in(creds) -> bool:
    """These credentials are good: the rest of this process works with them, colab-cli's client too,
    which would read the keyring a second time for its own."""
    global _CHECKED_CREDS
    _CHECKED_CREDS = creds
    session = AuthorizedSession(creds)
    # Its own default is 120 s, six minutes for the three tries of _safe_sync_sessions, all of them
    # without a beat. Colab holds a request for a machine for some 30 s; --grab names its own limit.
    session.request = partial(session.request, timeout=HTTP_TIMEOUT_S)
    state._client = Client(Prod(), session)
    return True


def _has_valid_token() -> bool:
    global _CHECKED_CREDS
    _CHECKED_CREDS = None
    try:
        creds = _load_saved_creds()
    except ValueError as err:
        raise AuthUnavailableError("本地 Google 凭据格式无效，请重新绑定账号", reauth_required=True) from err
    except (keyring_errors.KeyringError, OSError) as err:
        raise AuthUnavailableError("无法读取本地 Google 凭据，请稍后重试；现有登录状态保留") from err
    if creds is None:
        return False
    if creds.valid:
        return _signed_in(creds)
    if not (creds and creds.expired and creds.refresh_token):
        return False
    request = partial(Request(), timeout=AUTH_REFRESH_TIMEOUT_S)
    for attempt in range(AUTH_REFRESH_ATTEMPTS):
        try:
            creds.refresh(request)
            break
        except (google_errors.TransportError, requests.RequestException, google_errors.RefreshError) as err:
            details = next((arg for arg in err.args if isinstance(arg, dict)), {})
            if isinstance(err, google_errors.RefreshError) and details.get("error") == "invalid_grant":
                return False
            retryable = (isinstance(err, (google_errors.TransportError, requests.RequestException))
                         or bool(getattr(err, "retryable", False))
                         or details.get("error") in ("server_error", "temporarily_unavailable"))
            if retryable and attempt + 1 < AUTH_REFRESH_ATTEMPTS:
                time.sleep(attempt + 1)
                continue
            message = ("暂时无法通过网络验证 Google 登录，请稍后重试；现有登录状态保留" if retryable
                       else "Google 授权验证失败，请检查客户端配置或重新绑定账号")
            reauth_required = details.get("error") in ("invalid_client", "unauthorized_client")
            raise AuthUnavailableError(message, retryable=retryable, reauth_required=reauth_required) from err
    try:
        TOKEN_STORE.write(creds.to_json())
    except (keyring_errors.KeyringError, OSError) as err:
        raise AuthUnavailableError("无法保存 Google 凭据到系统凭据库；现有登录状态保留") from err
    return _signed_in(creds)


PKCE_VERIFIER_PATH = os.path.expanduser("~/.config/colab-cli/pkce_verifier.txt")
ACCOUNT_PROFILE_CACHE_PATH = os.path.expanduser("~/.config/colab-cli/account_profile.json")


def _clear_local_session_store():
    """Drop the named sessions on signing out."""
    try:
        store = StateStore()
        for name in store.list():
            store.remove(name)
    except Exception:
        pass


def _get_account_email() -> str:
    """Get currently bound Google account email (cached by refresh_token fingerprint)."""
    try:
        creds = _CHECKED_CREDS
        if creds is None or not creds.valid:
            creds = _load_saved_creds()
        if creds is None:
            return ""
        if creds.expired and creds.refresh_token:
            creds.refresh(Request())
            TOKEN_STORE.write(creds.to_json())
        tok_fp = (creds.refresh_token or creds.token or "")[-20:]
        if tok_fp and os.path.exists(ACCOUNT_PROFILE_CACHE_PATH):
            try:
                with open(ACCOUNT_PROFILE_CACHE_PATH, "r", encoding="utf-8") as cf:
                    cached = json.load(cf)
                if cached.get("fp") == tok_fp and cached.get("email"):
                    return str(cached["email"])
            except Exception:
                pass
        if creds and creds.token:
            r = _http().get(
                "https://www.googleapis.com/oauth2/v2/userinfo",
                headers={"Authorization": f"Bearer {creds.token}"},
                timeout=5,
            )
            if r.status_code == 200:
                email = str(r.json().get("email") or "").strip()
                if email and tok_fp:
                    os.makedirs(os.path.dirname(ACCOUNT_PROFILE_CACHE_PATH), exist_ok=True)
                    with open(ACCOUNT_PROFILE_CACHE_PATH, "w", encoding="utf-8") as cf:
                        json.dump({"fp": tok_fp, "email": email}, cf)
                return email
    except Exception:
        pass
    return ""


_ACCOUNT_ID = None


def _account_id() -> str:
    """The account whose credentials this process works with, as a hash; "" when it cannot be told.
    Settled once: a sign-in elsewhere does not change whose balance is read here."""
    global _ACCOUNT_ID
    if _ACCOUNT_ID is None:
        email = _get_account_email() if _CHECKED_CREDS is not None else ""
        _ACCOUNT_ID = credit_lots.account_key(email) if email else ""
    return _ACCOUNT_ID


def cmd_auth_url():
    client_config = _load_client_config()
    flow = InstalledAppFlow.from_client_config(client_config, _cli_auth.PUBLIC_SCOPES)
    flow.redirect_uri = _cli_auth.REMOTE_REDIRECT_URI
    auth_url, _ = flow.authorization_url(prompt="select_account consent", token_usage="remote")
    os.makedirs(os.path.dirname(PKCE_VERIFIER_PATH), exist_ok=True)
    if getattr(flow, "code_verifier", None):
        with open(PKCE_VERIFIER_PATH, "w", encoding="utf-8") as f:
            f.write(flow.code_verifier)
    print(json.dumps({"ok": True, "auth_url": auth_url}))


def _same_account(old_email: str, new_email: str) -> bool:
    return bool(old_email) and bool(new_email) and old_email.strip().casefold() == new_email.strip().casefold()


def _reset_state_cache():
    state._client = None
    state._sessions = None


def _cached_account_email() -> str:
    """The email remembered from the last successful profile lookup, whatever token it was
    fetched with. The old token is often unusable exactly when someone rebinds (a failed
    refresh is why auth_status says logged_in:false), so it cannot be the only source."""
    try:
        with open(ACCOUNT_PROFILE_CACHE_PATH, "r", encoding="utf-8") as cf:
            return str(json.load(cf).get("email") or "")
    except Exception:
        return ""


def _prune_sessions_not_assigned():
    """After binding another (or an unidentifiable) account: drop only the named sessions
    whose endpoint the new account does not hold. A session still backed by a live
    assignment is kept, and if the assignments cannot be read nothing is deleted (wake and
    discover_url already ignore records without a live assignment)."""
    _reset_state_cache()
    try:
        endpoints = {a.endpoint for a in state.client.list_assignments()}
        existing = state.store.list()
        if isinstance(existing, dict):
            for name, sess in list(existing.items()):
                if getattr(sess, "endpoint", None) not in endpoints:
                    state.store.remove(name)
    except Exception:
        pass
    _reset_state_cache()


def cmd_auth_code(code: str):
    """Exchange the code and save the token. The named Colab sessions in sessions.json are
    shared with colab-gpu-llm-service and point at live runtimes. Authorising the same
    account again keeps them all; for another account only those the new account does not
    hold are dropped."""
    global _CHECKED_CREDS, _ACCOUNT_ID
    try:
        client_config = _load_client_config()
        flow = InstalledAppFlow.from_client_config(client_config, _cli_auth.PUBLIC_SCOPES)
        flow.redirect_uri = _cli_auth.REMOTE_REDIRECT_URI
        if os.path.exists(PKCE_VERIFIER_PATH):
            with open(PKCE_VERIFIER_PATH, "r", encoding="utf-8") as f:
                flow.code_verifier = f.read().strip()
        flow.fetch_token(code=code.strip())
        creds = flow.credentials
        # The token store still holds the previous account; if it cannot be used, fall back
        # to the email remembered for it, before that cache is removed below.
        old_email = _get_account_email() or _cached_account_email()
        for p in (ACCOUNT_PROFILE_CACHE_PATH, PKCE_VERIFIER_PATH):
            if os.path.exists(p):
                try:
                    os.remove(p)
                except Exception:
                    pass
        TOKEN_STORE.write(creds.to_json())
        _CHECKED_CREDS = _ACCOUNT_ID = None
        new_email = _get_account_email()
        if _same_account(old_email, new_email):
            _reset_state_cache()
        else:  # another account, or one of the two could not be told
            _prune_sessions_not_assigned()
        return cmd_auth_status()
    except Exception as e:
        print(json.dumps({"ok": False, "logged_in": False, "error": _reason(e)}))


def cmd_auth_logout():
    try:
        TOKEN_STORE.delete()
    except (keyring_errors.KeyringError, OSError) as e:
        # Still signed in: keep the named sessions colab-gpu-llm-service may be using.
        print(json.dumps({"ok": False, "error": "无法从系统凭据库删除 Google 凭据，仍保持登录：%s" % type(e).__name__}))
        return
    _clear_local_session_store()
    for p in (PKCE_VERIFIER_PATH, ACCOUNT_PROFILE_CACHE_PATH):
        if os.path.exists(p):
            try:
                os.remove(p)
            except Exception:
                pass
    print(json.dumps({"ok": True, "logged_in": False, "email": ""}))


def _safe_sync_sessions(with_status: bool = False):
    """An outage is never an empty account. Long-running callers can handle a failed
    round themselves; a one-shot read without the third result must report the error."""
    for attempt in range(3):
        try:
            sessions, assignments = state.sync_sessions()
            return (sessions, assignments, True) if with_status else (sessions, assignments)
        except Exception:
            if attempt == 2:
                if not with_status:
                    raise
                return {}, [], False
            time.sleep(1.2)


def _run_together(*fns):
    """Run the callables on their own threads and return [(ok, value_or_exception), ...] in
    order. The account calls in auth_status are independent network round trips, so their
    waits overlap instead of adding up."""
    slots = [None] * len(fns)

    def runner(i, fn):
        try:
            slots[i] = (True, fn())
        except BaseException as e:  # SystemExit from colab_cli must not vanish with the thread
            slots[i] = (False, e)

    threads = [threading.Thread(target=runner, args=(i, fn), daemon=True) for i, fn in enumerate(fns[1:], 1)]
    for t in threads:
        t.start()
    runner(0, fns[0])
    for t in threads:
        t.join()
    return slots


def cmd_auth_status():
    try:
        logged_in = _has_valid_token()
    except AuthUnavailableError as err:
        _auth_unavailable(err)
        return
    if not logged_in:
        print(json.dumps({"ok": True, "logged_in": False}))
        return

    email = None
    try:
        client = state.client  # build the authorized session once, before the calls fan out
        asked = time.time()
        (info_ok, info), (sync_ok, synced), (mail_ok, mail) = _run_together(
            client.get_consumption_user_info, _safe_sync_sessions, _get_account_email)
        email = mail if mail_ok else None
        if not info_ok:
            raise info
        if not sync_ok:
            raise synced
        local_sessions, assignments = synced
        live = _live_sessions(local_sessions, {a.endpoint for a in assignments})
        if live:  # keep, wake, discover and the gateway all use this machine
            assignments = sorted(assignments, key=lambda a: a.endpoint != live[0].endpoint)
        name_by_ep = {s.endpoint: s.name for s in reversed(live)}
        sess_list = []
        for a in assignments:
            sess_list.append({
                "name": name_by_ep.get(a.endpoint, "colab-vm"),
                "endpoint": a.endpoint,
                "accelerator": a.accelerator.value,
                "variant": a.variant.name,
                "shape": a.machine_shape.name,
            })

        if email is None:
            email = _get_account_email()
        # The keeper records the ledger every LEDGER_POLL_S while a runtime runs. This covers the
        # zero-assignment balance (the next session's start) and a runtime with no live keeper.
        try:
            stale = time.time() - float(ledger_load().get("checked_ts") or 0) > LEDGER_WRITE_S + LEDGER_POLL_S
        except (TypeError, ValueError):
            stale = True
        if int(info.assignments_count) <= 0 or stale:
            ledger_record(info.paid_compute_units_balance, info.assignments_count, info.consumption_rate_hourly,
                          assignments[0].endpoint if assignments else "", asked,
                          credit_lots.account_key(email) if email else "",
                          {a.endpoint: _gpu_name(a.accelerator.value) for a in assignments})
        print(json.dumps({
            "ok": True,
            "logged_in": True,
            "email": email,
            "paid_balance": round(float(info.paid_compute_units_balance), 2),
            "burn_rate_hourly": round(float(info.consumption_rate_hourly), 2),
            "active_assignments": int(info.assignments_count),
            "sessions": sess_list,
            "credits": credits_record(email, float(info.paid_compute_units_balance), asked),
        }))
    except Exception as e:
        print(json.dumps({
            "ok": False,
            "logged_in": True,
            "email": email if email is not None else _get_account_email(),
            "error": _reason(e),
        }))


def _release(endpoint: str) -> bool:
    """Give a machine back; whether Colab confirmed it."""
    try:
        state.client.unassign(endpoint)
    except Exception:
        return False
    _note(books.claim, "released", time.time(), endpoint, released=True)
    return True


def _release_all(endpoints: list) -> int:
    """Give these machines back at the same time, so that one that hangs does not hold up another,
    and those that failed once more. Returns how many went."""
    left = list(dict.fromkeys(endpoints))
    total = len(left)
    for pause in (0, 1.0):
        if left:
            time.sleep(pause)
            done = _run_together(*(partial(_release, e) for e in left))
            left = [e for e, (ok, gone) in zip(left, done) if not (ok and gone)]
    return total - len(left)


def _stop_cli_keepers() -> None:
    """End the keep-alive daemons of colab-gpu-llm-service."""
    import glob

    for ka_file in glob.glob(os.path.join(os.path.expanduser("~/.config/colab-cli"), "keepalive-*.json")):
        try:
            with open(ka_file, "r", encoding="utf-8") as kf:
                ka_pid = int(json.load(kf).get("pid") or 0)
            if ka_pid > 0:
                if sys.platform == "win32":
                    subprocess.run(["taskkill", "/F", "/PID", str(ka_pid)], capture_output=True, **_NO_WINDOW)
                else:
                    os.kill(ka_pid, 9)
        except Exception:
            pass
        try:
            os.remove(ka_file)
        except OSError:
            pass


def cmd_stop_all():
    # A launching worker publishes its id just before taking the runtime lock.
    # Never report zero while an outstanding assignment can still arrive.
    folder = _colab_yoga_config_dir()
    with books.locked(folder, 0, name="launch.lock") as launch:
        if launch:
            stopping = cmd_grab_stop()["running"]
            with books.locked(folder, GRAB_REQUEST_S + 10 if stopping else 0, name="runtime.lock") as held:
                if held and (stopping or not grab_status()["alive"]):
                    return _stop_all()
    print(json.dumps({"ok": False, "error": "正在唤醒或释放，尚未确认停止计费。请等当前操作结束后重试。"}))


def _stop_all():
    # Before the first request: whoever sees the machine gone from here on finds out why.
    _note(books.claim, "released", time.time(), wait=0.5)
    try:
        logged_in = _has_valid_token()
    except AuthUnavailableError as err:
        _auth_unavailable(err)
        return
    if not logged_in:
        print(json.dumps({"ok": False, "error": "尚未登录 Google Colab CLI"}))
        return

    try:
        local_sessions, assignments = state.sync_sessions()
        sessions = list(local_sessions.values())
        stopped_count = _release_all([s.endpoint for s in sessions] + [a.endpoint for a in assignments])
        asked = time.time()
        info = state.client.get_consumption_user_info()
        ledger_record(info.paid_compute_units_balance, info.assignments_count, info.consumption_rate_hourly, now=asked)
        if int(info.assignments_count) == 0:
            # A partial release or a lost answer must leave the owner able to reach the
            # runtime, keep it on its idle policy and try the release again.
            for s in sessions:
                state.store.remove(s.name)
            stop_keeper()
            guard_remove()
            clear_server_token()
            _stop_cli_keepers()
            stop_local_mcp()
        print(json.dumps({
            "ok": True,
            "stopped_count": stopped_count,
            "paid_balance": round(float(info.paid_compute_units_balance), 2),
            "burn_rate_hourly": round(float(info.consumption_rate_hourly), 2),
            "active_assignments": int(info.assignments_count),
            "message": (f"⚠️ 还有 {int(info.assignments_count)} 台云端实例没有释放，仍在计费！" if int(info.assignments_count) > 0
                        else "🛑 已彻底释放全部云端实例！") + f"当前计费速率: {info.consumption_rate_hourly:.2f} CU/小时",
        }))
    except Exception as e:
        print(json.dumps({"ok": False, "error": _reason(e)}))


def _wait_for_runtime_ready(session: SessionState, timeout_s: int = 45) -> bool:
    """
    Wait for Colab container Jupyter server (/api/kernels) to be ready.
    If it still says 404/410 two seconds after it first did, returns False.
    """
    base_url = session.url.rstrip("/")
    probe_url = f"{base_url}/api/kernels"
    headers = {
        "Accept": "application/json",
        "X-Colab-Client-Agent": "colab-cli",
        "X-Colab-Runtime-Proxy-Token": session.token,
        "Authorization": f"Bearer {session.token}",
    }
    params = {"authuser": "0", "colab-runtime-proxy-token": session.token}
    deadline = time.time() + timeout_s
    not_found_at = None

    while time.time() < deadline:
        try:
            r = _http().get(probe_url, headers=headers, params=params, timeout=8)
            if r.status_code == 200:
                return True
            if r.status_code in (404, 410):
                not_found_at = not_found_at or time.time()
                if time.time() - not_found_at >= 2.0:
                    return False
        except requests.exceptions.RequestException:
            pass
        time.sleep(0.5)
    return False


GPU_TYPES = ("H100", "G4", "A100", "L4", "T4")
SINGLE_SHAPE_GPUS = ("G4", "H100", "L4")


def _resolve_gpu_accel(gpu_type: str) -> Accelerator:
    name = (gpu_type or "").strip().upper()
    if name not in GPU_TYPES:
        raise ValueError("GPU 型号须为 " + "、".join(GPU_TYPES))
    return Accelerator(name)


def _new_uuid():
    import uuid

    return uuid.uuid4()


# Grabbing: while Colab has no machine of the wanted type, ask again until it has. Colab holds
# a request it cannot fill for about 30 s and then answers 503, so the way to miss nothing is
# to ask again the moment it answers. One request at a time, never several at once: two
# answered together would be two machines billing.
GRAB_EVERY_S = 3.0  # at least this from one request to the next, for refusals that come at once
GRAB_REQUEST_S = 45  # a request that hangs longer is asked again, and found if it did get one
GRAB_HINT_AFTER = 8  # refusals before saying what else can be behind them
GRAB_SLOWEST_S = 120.0  # as far as Colab's own "too many requests" stretches that
GRAB_LONGEST_WAIT_S = 600.0  # the most a Retry-After is heeded for
GRAB_LIMIT_S = 6 * 3600  # give up after this long
GRAB_RECHECK_S = 60.0  # how often to look whether the account got an instance some other way


class GrabStopped(Exception):
    """The grab ended without a machine, for the reason it carries."""


def _grab_refusal(err: Exception):
    """(why, slow_down_s) for a refusal worth asking again after, None for one that asking
    again cannot change (no right to this GPU, signed out). slow_down_s is None unless Colab
    says the requests come too fast; 0 then means it did not say how long to wait."""
    if isinstance(err, TooManyAssignmentsError):
        return "Colab 暂时不给分配", None
    if isinstance(err, ColabRequestError):
        response = getattr(err, "response", None)
        status = getattr(response, "status_code", None)
        if status == 429:
            wait = str((getattr(response, "headers", None) or {}).get("Retry-After", ""))
            return "请求太频繁，放慢一些", float(wait) if wait.isdigit() else 0.0
        if status in (500, 502, 503, 504):
            return "Colab 暂时没有空闲机器", None
        return None
    if isinstance(err, (requests.exceptions.RequestException, google_errors.TransportError)):
        return "网络不通", None
    return None


def _assign(accel: Accelerator, shape):
    """(assignment, shape it was given in). A GPU refused in its high-memory shape is asked
    for once more in the standard one."""
    try:
        return state.client.assign(_new_uuid(), variant=Variant.GPU, accelerator=accel, shape=shape), shape
    except Exception as err:
        if (shape is None or not isinstance(err, ColabRequestError)
                or getattr(getattr(err, "response", None), "status_code", None) != 400):
            raise
        return state.client.assign(_new_uuid(), variant=Variant.GPU, accelerator=accel, shape=None), None


def _grab(accel: Accelerator, shape, cancel: threading.Event):
    """(assignment, shape), asked for until Colab gives a machine. Every request names the same
    notebook: one whose answer got lost is then found by the next, not followed by a second
    machine. However the grab ends, it first looks whether that notebook has one after all."""
    os.environ["COLAB_CLI_ASSIGN_RETRIES"] = "0"  # colab-cli would wait 10, 20, 40 s by itself
    os.environ["COLAB_CLI_REQUEST_TIMEOUT"] = str(GRAB_REQUEST_S)
    notebook = _new_uuid()
    start = checked = time.monotonic()
    every, attempt = GRAB_EVERY_S, 0
    lost = False  # the last request got no answer, which may have been a yes

    def end(why: Exception):
        """The machine this grab has without knowing, else why is raised."""
        for tries_left in (2, 1, 0):
            try:
                found = state.client._get_assignment(notebook, Variant.GPU, accel, shape)
                if isinstance(found, Assignment):
                    return found, shape
                raise why
            except Exception as err:
                if err is why:
                    raise
                if tries_left:
                    time.sleep(2.0)
        if lost:
            raise GrabStopped(f"{why}。最后一次申请没收到回音，现在也查不到有没有开出机器：联网后请看账单，有实例在计费就点「释放」")
        raise why

    while not cancel.is_set():
        attempt += 1
        asked = time.monotonic()
        try:
            return state.client.assign(notebook, variant=Variant.GPU, accelerator=accel, shape=shape), shape
        except Exception as err:
            if shape is not None and getattr(getattr(err, "response", None), "status_code", None) == 400:
                shape = None  # not to be had in its high-memory shape: the standard one from here on
                continue
            refusal = _grab_refusal(err)
            if refusal is None:
                return end(err)
            lost = isinstance(err, requests.exceptions.RequestException)
        why, slow_down = refusal
        now = time.monotonic()
        wait = max(0.0, every - (now - asked))
        if slow_down is not None:
            every = min(every * 2, GRAB_SLOWEST_S)
            wait = min(max(every, slow_down), GRAB_LONGEST_WAIT_S)
        if now - start > GRAB_LIMIT_S:
            return end(GrabStopped(f"抢了 {GRAB_LIMIT_S // 3600} 小时还没有空闲的 {accel.value}，已停止"))
        if now - checked > GRAB_RECHECK_S and not lost:
            checked = now
            _, assignments, synced = _safe_sync_sessions(with_status=True)
            if synced and assignments:
                return end(GrabStopped("账号下已经有别处开的实例，已停止抢机器；直接点「重新部署」就能用它"))
        print("WAKE_GRAB: " + json.dumps({"attempt": attempt, "waited_s": round(now - start, 1),
                                          "next_s": round(wait, 1), "reason": why}, ensure_ascii=False), flush=True)
        if attempt == GRAB_HINT_AFTER:
            print("WAKE_LOG: 💡 一直没有空闲机器。如果这个账号从没在网页上用过 Colab，先到 "
                  "https://colab.research.google.com 打开一次并同意条款，否则每次申请都会被拒。", flush=True)
        cancel.wait(wait)
    return end(GrabStopped("已停止抢机器"))


# ─── A grab of its own ───────────────────────────────────────────────────────
# It can take hours, so it is a process nobody has to stay for: grab_start starts it and returns. It
# writes what a wake prints to grab.log, each line behind the time it came, and who it is to
# grab.json. Whoever is there reads them (the console does, from the first line on when it opens) and
# stops it by putting its id into grab.stop. It is not killed: killed right after Colab said yes, it
# would leave a machine billing that nobody knows of.


def _grab_path(name: str) -> str:
    return os.path.join(_colab_yoga_config_dir(), "grab." + name)


def grab_status() -> dict:
    """grab.json: id, pid, started, gpu, and once it is over ended and exit. alive: it runs."""
    try:
        with open(_grab_path("json"), "r", encoding="utf-8") as f:
            st = json.load(f)
    except (OSError, ValueError):
        return {"alive": False}
    st["alive"] = "ended" not in st and _still(int(st.get("pid") or 0), st.get("started"))
    return st


def cmd_grab_start(gpu: str, load: str = "", *, expect_endpoint: str | None = None) -> dict:
    """One detached worker for the console's wake, redeploy or repeated request."""
    kind = _worker_kind(expect_endpoint)
    os.makedirs(_colab_yoga_config_dir(), exist_ok=True)
    with books.locked(_colab_yoga_config_dir(), 10.0, name="launch.lock") as held:
        if not held:
            return {"ok": False, "error": "另一个操作还没结束，稍后再试"}
        st = grab_status()
        if st["alive"]:
            if st.get("kind", "grab") != kind:
                return {"ok": False, "error": "已有后台任务，正在同步进度。"}
            return {"ok": True, "already": True, "id": st["id"], "gpu": st.get("gpu")}
        run = _new_uuid().hex
        for name in ("json", "log", "stop"):
            try:
                os.remove(_grab_path(name))
            except OSError:
                pass
        bridge = os.path.abspath(__file__)
        install_dir = os.path.dirname(os.path.dirname(bridge))
        py = _keeper_python()
        bundled = os.path.abspath(py).startswith(os.path.join(install_dir, "runtime") + os.sep)
        cmd = [py] + (["-s"] if bundled else []) + ["-X", "utf8", bridge, "grab_run", "--gpu", gpu, "--id", run]
        if expect_endpoint is not None:
            cmd.append("--expect-endpoint=" + expect_endpoint)
        if load:
            cmd += ["--load", load]
        if not _spawn_detached(cmd, cwd=install_dir, env=dict(os.environ, PYTHONUTF8="1", PYTHONIOENCODING="utf-8")):
            return {"ok": False, "error": "后台任务没有启动"}
        for _ in range(150):
            time.sleep(0.1)
            if grab_status().get("id") == run:
                return {"ok": True, "id": run, "gpu": gpu}
    return {"ok": False, "error": "未收到后台任务的启动确认，请检查账号状态。"}


def cmd_grab_stop() -> dict:
    """Ask the grab that runs to stop. It ends once Colab has answered the request in flight."""
    st = grab_status()
    if not st["alive"] or st.get("kind", "grab") != "grab":
        return {"ok": True, "running": False}
    with open(_grab_path("stop"), "w", encoding="ascii") as f:
        f.write(st["id"])
    return {"ok": True, "running": True, "id": st["id"]}


class _GrabStop(threading.Event):
    """Check the file at the actual decision to keep a new assignment, even if the
    stop arrived less than a polling interval before Colab answered."""

    def __init__(self, run: str):
        super().__init__()
        self.run = run

    def is_set(self) -> bool:
        if not super().is_set():
            try:
                with open(_grab_path("stop"), "r", encoding="ascii") as f:
                    if f.read().strip() == self.run:
                        self.set()
            except FileNotFoundError:
                return False
        return super().is_set()

    def wait(self, timeout=None):
        end = time.monotonic() + timeout if timeout is not None else float("inf")
        while not self.is_set():
            left = end - time.monotonic()
            if left <= 0:
                return False
            super().wait(min(0.5, left))
        return True


class _GrabLog:
    """stdout of a grab of its own: grab.log, and told(line) for each line."""

    def __init__(self, path: str, told):
        self._f, self._told, self._part, self._lock = open(path, "w", encoding="utf-8", newline="\n"), told, "", threading.Lock()

    def write(self, text):
        with self._lock:
            *lines, self._part = (self._part + text).split("\n")
            for line in lines:
                self._f.write(f"{time.time():.1f}\t{line}\n")
            self._f.flush()
        for line in lines:
            self._told(line)
        return len(text)

    def flush(self):
        pass

    def close(self):
        self._f.close()


def _worker_kind(expect_endpoint: str | None) -> str:
    if expect_endpoint is None:
        return "grab"
    return "redeploy" if expect_endpoint else "wake"


def cmd_grab_run(gpu: str, run: str, load: str = "", *, expect_endpoint: str | None = None) -> int:
    """The process grab_start starts. Billing begins when a machine comes, so the console is opened
    then, in the tray, for it to be said; and at the end, unless it was stopped as asked."""
    st = {"id": run, "kind": _worker_kind(expect_endpoint), "pid": os.getpid(), "started": time.time(), "gpu": gpu}
    cancel = _GrabStop(run) if expect_endpoint is None else None
    said = []

    def told(line: str) -> None:
        if line.startswith("WAKE_MACHINE:"):
            _open_console_in_tray()
        elif line.startswith("WAKE_ERROR:"):
            said.append(line)

    out, was = _GrabLog(_grab_path("log"), told), (sys.stdout, sys.stderr)
    code = 1
    try:
        json_file.replace(_grab_path("json"), st)
        sys.stdout = sys.stderr = out
        code = 0 if cmd_wake(gpu, grab=cancel, load=load, expect_endpoint=expect_endpoint) else 1
    except BaseException as e:
        print(f"WAKE_ERROR: 后台任务出错了（{type(e).__name__}）", flush=True)
        raise
    finally:
        sys.stdout, sys.stderr = was
        out.close()
        json_file.replace(_grab_path("json"), dict(st, ended=time.time(), exit=code))
        if said and said[-1].removeprefix("WAKE_ERROR:").strip() != "已停止抢机器":
            _open_console_in_tray()
    return code


class _Unheard:
    """stdout of a grab. A line that cannot be written means that whoever started the grab is
    gone: that ends it, and does not keep a machine that just came from being given back."""

    def __init__(self, out, cancel: threading.Event):
        self._out, self._cancel = out, cancel

    def write(self, text):
        try:
            return self._out.write(text)
        except (OSError, ValueError):
            self._cancel.set()
            return len(text)

    def flush(self):
        try:
            self._out.flush()
        except (OSError, ValueError):
            self._cancel.set()


def _allocate_fresh_session(session_name: str, gpu_type: str, grab: threading.Event = None) -> SessionState:
    """A new instance, recorded under session_name. With grab, asks until there is one or the
    event is set."""
    accel = _resolve_gpu_accel(gpu_type)
    shape = None if accel.value in SINGLE_SHAPE_GPUS else resolve_assign_shape(accel, high_mem=True)
    gpu_desc = "G4 (RTX PRO 6000 · 96GB)" if accel == Accelerator.G4 else accel.value
    print(f"WAKE_LOG: 🚀 正在向 Google Colab 申请分配 {gpu_desc} 实例...", flush=True)
    ledger_poll()  # the balance right before billing starts: this session's exact starting point
    res, shape = _assign(accel, shape) if grab is None else _grab(accel, shape, grab)
    if isinstance(res, PostAssignmentResponse):
        token = res.runtime_proxy_info.token
        url = res.runtime_proxy_info.url
        endpoint = res.endpoint
        exp = res.runtime_proxy_info.expires_at()
    else:
        token = res.runtime_proxy_info.token if hasattr(res, "runtime_proxy_info") else getattr(res, "runtime_proxy_token", "")
        url = res.runtime_proxy_info.url if hasattr(res, "runtime_proxy_info") else ""
        endpoint = res.endpoint
        exp = res.runtime_proxy_info.expires_at() if hasattr(res, "runtime_proxy_info") else None

    s = SessionState(
        name=session_name,
        token=token,
        url=url,
        endpoint=endpoint,
        token_expires_at=exp,
        variant=Variant.GPU.value,
        accelerator=accel.value,
        machine_shape=Shape.HIGH_RAM.name if shape == Shape.HIGH_RAM else Shape.STANDARD.name,
    )
    state.store.add(s)
    print(f"WAKE_LOG: ✅ 成功分配 {accel.value} 云端虚拟机！正在等待容器内核就绪...", flush=True)
    _note(books.machine, endpoint, time.time(), gpu=accel.value, fresh=True, acct=_account_id())
    return s


def _local_app_data(env=None, home: str = None) -> str:
    env = os.environ if env is None else env
    if env.get("LOCALAPPDATA") or env.get("APPDATA"):
        return env.get("LOCALAPPDATA") or env.get("APPDATA")
    home = os.path.expanduser("~") if home is None else home
    if sys.platform == "darwin":
        return os.path.join(home, "Library", "Application Support")
    if sys.platform != "win32":
        return env.get("XDG_DATA_HOME") or os.path.join(home, ".local", "share")
    return os.path.join(home, "AppData", "Local")


def resolve_runners_path() -> str:
    """colab_kernel_runners.json: the first existing of $COLAB_YOGA_RUNNERS,
    $COLAB_YOGA_DIR/, next to this install (<install>/), the config dir
    %LOCALAPPDATA%/Colab-yoga/ (where colab-gpu-llm-service's colab_kernel.py exports it by
    default), then the standard install %LOCALAPPDATA%/Programs/Colab-yoga/. The same order
    as runnersCandidates in console/backend.go. When none exists, the config dir's path (which
    callers check with os.path.isfile)."""
    name = "colab_kernel_runners.json"
    install_dir = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
    local_app_data = _local_app_data()
    cfg_file = os.path.join(local_app_data, "Colab-yoga", name)
    candidates = []
    if os.environ.get("COLAB_YOGA_RUNNERS"):
        candidates.append(os.environ["COLAB_YOGA_RUNNERS"])
    if os.environ.get("COLAB_YOGA_DIR"):
        candidates.append(os.path.join(os.environ["COLAB_YOGA_DIR"], name))
    candidates += [
        os.path.join(install_dir, name),
        cfg_file,
        os.path.join(local_app_data, "Programs", "Colab-yoga", name),
    ]
    for path in candidates:
        if os.path.isfile(path):
            return path
    return cfg_file


# How a runner boot script names the PC's tailnet address for the reverse tunnel. An unset
# local_tailscale_ip leaves a <YOUR_...> placeholder (or nothing) there.
_LOCAL_MCP_IP_RE = re.compile(r"""LOCAL_MCP_IP\s*=\s*["']([^"']*)["']""")
_LOCAL_MCP_ATON_RE = re.compile(r"inet_aton\(\"([0-9.]+)\"\)")
_TUNNEL_CFG_CACHE: tuple = ("", -1, -1, False)


def local_mcp_tunnel_configured(env=None) -> bool:
    """True when the cloud is set up to reach this PC's MCP: a runner names a real LOCAL_MCP_IP
    (not empty, not a <YOUR_ placeholder), or COLAB_LOCAL_MCP_AUTO=1. Only then do wake and the
    keeper start the local MCP on their own; a manual start is never gated by this."""
    global _TUNNEL_CFG_CACHE
    env = os.environ if env is None else env
    if env.get("COLAB_LOCAL_MCP_AUTO") == "1":
        return True
    path = resolve_runners_path()
    if not path:
        return False
    try:
        st = os.stat(path)
    except OSError:
        return False
    key = (path, st.st_mtime_ns, st.st_size)
    if _TUNNEL_CFG_CACHE[:3] == key:
        return _TUNNEL_CFG_CACHE[3]
    try:
        with open(path, "r", encoding="utf-8") as f:
            runners = json.load(f)
    except Exception:
        return False
    configured = False
    if isinstance(runners, dict):
        for info in runners.values():
            code = str(info.get("code") or "") if isinstance(info, dict) else ""
            for ip in _LOCAL_MCP_IP_RE.findall(code) + _LOCAL_MCP_ATON_RE.findall(code):
                ip = ip.strip()
                if ip and not ip.startswith("<YOUR_"):
                    configured = True
                    break
            if configured:
                break
    _TUNNEL_CFG_CACHE = (*key, configured)
    return configured


def _upload(contents, remote: str, path: str = "", text: str = None) -> None:
    """Put a file on the VM, or a text by way of a private temporary file; tried four times."""
    if text is not None:
        fd, path = tempfile.mkstemp(prefix="colab-yoga-up-")
    try:
        if text is not None:
            with os.fdopen(fd, "w", encoding="utf-8", newline="") as f:
                f.write(text)
        for tries_left in (3, 2, 1, 0):
            try:
                return contents.upload(path, remote)
            except Exception:
                if not tries_left:
                    raise
                time.sleep(2.5)
    finally:
        if text is not None:
            try:
                os.remove(path)
            except OSError:
                pass


def _send_runners(contents, path: str) -> str:
    """The Contents API reopens a path. Give it the complete export whose digest we report,
    even if the model manager is writing the next export while the upload is in flight."""
    import hashlib
    with open(path, "rb") as f:
        data = f.read()
    if not isinstance(json.loads(data), dict):
        raise ValueError("Invalid model list")
    with tempfile.TemporaryDirectory(prefix="colab-yoga-list-") as folder:
        snapshot = os.path.join(folder, "colab_kernel_runners.json")
        with open(snapshot, "wb") as f:
            f.write(data)
        _upload(contents, "content/colab_kernel_runners.json", snapshot)
    return hashlib.sha256(data).hexdigest()[:16]


def _deploy_files(contents, server_py: str, token: str, choice, load: str) -> bool:
    """Everything the server reads as it starts, uploaded side by side, and the token once that is
    there, beside the one in use (_BOOT_CODE puts it in place). Without the server's code or the
    token there is nothing to start: that raises. Returns whether the server will know how long to
    keep the machine."""
    jobs = {"server": partial(_upload, contents, "content/colab_yoga_server.py", server_py)}
    runners = resolve_runners_path()
    if runners and os.path.isfile(runners):
        jobs["runners"] = partial(_send_runners, contents, runners)
    if choice:
        # Without it a server started anew counts by its own default until somebody tells it.
        jobs["idle"] = partial(_upload, contents, "content/colab_yoga_idle", text=str(int(keep_policy.vm_minutes(choice))))
    if load:
        jobs["load"] = partial(_upload, contents, "content/colab_yoga_load", text=load)
    failed = {name: err for name, (ok, err) in zip(jobs, _run_together(*jobs.values())) if not ok}
    if "server" in failed:
        raise failed["server"]
    for name, said in (("runners", "模型清单没传上去"), ("idle", "没能预先下发释放设置，启动后再设"),
                       ("load", "没能下发自动加载，服务就绪后请手动加载模型")):
        if name in failed:
            print(f"WAKE_LOG: ⚠️ {said}：{type(failed[name]).__name__}", flush=True)
    _upload(contents, "content/colab_yoga_token.new", text=token)
    return "idle" in jobs and "idle" not in failed


# What a wake runs in the kernel: vm_boot.py, with the new token put in place right before it. A server
# reads its token once, as it starts, and others find it in that file. So when vm_boot.py ends with the
# older server still running, the older token goes back. The code can come a second time, when the line
# broke after the first: then the token is in place already.
_BOOT_CODE = r"""
def _yoga_boot(boot):
    import os, subprocess
    path = '/content/colab_yoga_token'
    def servers():
        return set(subprocess.run(['pgrep', '-f', 'python.*/content/colab_yoga_server.py'], capture_output=True, text=True).stdout.split())
    before, old = servers(), None
    if os.path.exists(path):
        with open(path, encoding='utf-8') as f:
            old = f.read()
    if os.path.exists(path + '.new'):
        os.replace(path + '.new', path)
    try:
        exec(compile(boot, 'vm_boot.py', 'exec'), {'__name__': '__main__'})
    finally:
        if old is not None and before & servers():
            with open(path, 'w', encoding='utf-8') as f:
                f.write(old)
_yoga_boot(__BOOT__)
"""


def _keep_alive() -> None:
    """Have a keeper running, and say so when that took doing."""
    result = ensure_keeper()
    if result == "failed":
        print("WAKE_LOG: ⚠️ 后台保活没能启动：请手动运行 colab_yoga_bridge.py keeper，否则实例约 21-35 分钟后会被回收。", flush=True)
    elif result == "started":
        print("WAKE_LOG: 已启动后台保活（独立进程，关掉这个命令也不会中断）", flush=True)


SERVER_PORT = 7860  # the server's on the VM
RUNTIME_ADDRESS = "https://runtime.colab"


def _address(sess, url):
    """The address of sess's server, for what its log calls url. A server says RUNTIME_ADDRESS: it is
    behind Colab's own proxy, at the host its Jupyter has with another port. One from before 1.5 names
    a tunnel."""
    return re.sub(r"^https://\d+-", f"https://{SERVER_PORT}-", sess.url) if url == RUNTIME_ADDRESS else url


def _on_wake_url(token: str, line: str = "") -> None:
    """The server is up. Before the URL line reaches the console or an agent: store the
    token it needs for POST calls, and make sure a keeper is keeping the runtime alive (the
    command line alone has no console to spawn one). The local MCP comes after the line: the
    machine is ready without it, and its helper takes up to LOCAL_MCP_TIMEOUT_S."""
    try:
        save_server_token(token)
    except Exception as e:
        print(f"WAKE_LOG: ⚠️ 本机保存控制令牌失败：{type(e).__name__}", flush=True)
    _keep_alive()
    if line:
        print(line, flush=True)

    if not local_mcp_wanted():
        return  # no reverse tunnel: the local MCP is optional and starts only by hand
    mcp = ensure_local_mcp()
    if mcp["state"] == "started":
        print("WAKE_LOG: 已启动本机 MCP 桥", flush=True)
    elif mcp["state"] == "failed":
        print(f"WAKE_LOG: ⚠️ 本机 MCP 桥没能启动（{mcp['error']}）。GPU 不受影响；网页里用本机工具会报错，修好后重新 wake 即可。", flush=True)


def _release_fresh_session(session: SessionState, stopped: bool = False) -> str:
    """Give back an instance this wake just allocated and could not deploy to (or, stopped,
    is not to), so it does not sit there billing. Never called for a reused instance. Returns
    what to add to the error when the instance could not be given back, else ""."""
    why = "停止时刚好分到一台" if stopped else "部署失败"
    print(f"WAKE_LOG: ↩️ {why}，正在释放本次新分配的实例 [{session.accelerator}]，避免空转计费...", flush=True)
    left = ""
    for tries_left in (2, 1, 0):
        try:
            state.client.unassign(session.endpoint)
            _note(books.claim, "", time.time(), session.endpoint, released=True)
            break
        except Exception as e:
            if tries_left:
                time.sleep(2.0)
                continue
            print(f"WAKE_LOG: ⚠️ 释放新实例失败（{type(e).__name__}），请在 Colab 页面或点「释放」确认它已停。", flush=True)
            left = "。刚分到的那台没能退回，还在计费，请点「释放」"
    if not left:
        state.prune_session(session.name)
    return left


def _say_machine(sess) -> None:
    """From this line on the console shows the machine, and sets how long this one is kept."""
    print("WAKE_MACHINE:" + json.dumps({"endpoint": sess.endpoint, "accel": sess.accelerator}), flush=True)


def _to_be_kept(sess) -> bool:
    """Whether this machine's owner wants it kept, idle or not. Not knowing counts as yes: the
    question is asked before giving it back."""
    try:
        if keep_policy.of(keep_policy.load(keep_path()), sess.endpoint) is None:
            _adopt_choice(sess)
        choice = keep_policy.of(keep_policy.load(keep_path()), sess.endpoint)
    except ValueError:
        return True
    return choice is None or choice["mode"] != "idle"


def _after_failed_deploy(fresh) -> str:
    """What becomes of a machine this wake allocated and could not deploy to: one its owner chose to
    keep is kept, and any other goes back. Returns what to add to the error."""
    if fresh is None:
        return ""
    if _to_be_kept(fresh):
        ensure_keeper()
        return "。机器按你的选择留着，还在计费：点「重新部署」再试，不要了就点「释放」"
    return _release_fresh_session(fresh)


def cmd_wake(*args, **kwargs) -> bool:
    """_wake, marked as under way: it restarts the server itself, so the keeper leaves that be."""
    with books.locked(_colab_yoga_config_dir(), 0, name="runtime.lock") as held:
        if not held:
            print("WAKE_ERROR: 正在唤醒或释放，请等待当前操作结束。", flush=True)
            return False
        mark = _wake_mark_path()
        json_file.replace(mark, {"pid": os.getpid(), "started": time.time()})
        try:
            return _wake(*args, **kwargs)
        finally:
            with contextlib.suppress(FileNotFoundError):
                os.remove(mark)


def _wake(gpu_type: str = "G4", server_py_path: str = None, app_py_path: str = None,
          grab: threading.Event = None, load: str = "", expect_endpoint: str | None = None) -> bool:
    """
    Wake/reuse Colab GPU VM, upload colab_yoga_server.py & runners, execute vm_boot.py.
    Returns True only when the server printed its WAKE_URL. An instance allocated by this
    call is released if the deployment then fails; a reused one is left alone.
    With grab, asks for a new instance until Colab gives one or the event is set, and never
    releases an instance of another type to make room: there may be none to have for hours.
    load names the model (its slug) a new instance is to load by itself once the server is up; one
    that was there already is left with what it runs.
    """
    try:
        logged_in = _has_valid_token()
    except AuthUnavailableError as err:
        print("WAKE_ERROR: " + str(err), flush=True)
        return False
    if not logged_in:
        print("WAKE_ERROR: 尚未授权登录 Google 账号，请先点击「🔑 绑定账号」", flush=True)
        return False

    if not server_py_path:
        server_py_path = os.path.join(
            os.path.dirname(os.path.abspath(__file__)), "..", "server", "colab_yoga_server.py"
        )
    server_py_path = os.path.abspath(server_py_path)

    fresh_session = None  # set only when this call allocated the instance
    got_url = False
    try:
        session_name = "easycolab"
        print("WAKE_LOG: 🔍 正在检查账号下已有的 Colab 实例...", flush=True)
        local_sessions, assignments, synced = _safe_sync_sessions(with_status=True)
        if not synced:
            print("WAKE_ERROR: 暂时无法确认账号下的 Colab 实例（网络或授权问题），为避免重复开卡已停止，请稍后重试。", flush=True)
            return False
        ep_map = {a.endpoint: a for a in assignments}

        requested_accel = _resolve_gpu_accel(gpu_type)
        live = _live_sessions(local_sessions, ep_map)
        target_session = live[0] if live else None
        if expect_endpoint is not None:
            # A click to repair an existing runtime is never permission to rent another,
            # or to replace one that came up since the account was last read.
            actual = target_session.endpoint if target_session else next(iter(ep_map), "")
            if (actual != expect_endpoint or actual and
                    (ep_map[actual].accelerator.value != requested_accel.value
                     or target_session and target_session.accelerator != requested_accel.value)):
                print("WAKE_ERROR: 账号下的实例已变化，未申请或替换机器。请刷新账号状态后重试。", flush=True)
                return False
        if target_session:
            session_name = target_session.name

        if not target_session and assignments:
            a = assignments[0]
            target_session = SessionState(
                name=session_name,
                token=a.runtime_proxy_info.token,
                url=a.runtime_proxy_info.url,
                endpoint=a.endpoint,
                token_expires_at=a.runtime_proxy_info.expires_at(),
                variant=Variant.GPU.value,
                accelerator=a.accelerator.value,
                machine_shape=Shape.HIGH_RAM.name if a.machine_shape == Shape.HIGH_RAM else Shape.STANDARD.name,
            )
            state.store.add(target_session)

        if target_session:
            cur_acc = (target_session.accelerator or "").strip().upper()
            if cur_acc != requested_accel.value.upper():
                if grab is not None:
                    print(f"WAKE_ERROR: 账号下还有一台 {cur_acc or 'CPU'} 在计费。抢机器不会先放掉它；"
                          f"确定要换成 {requested_accel.value}，先点「释放」再抢。", flush=True)
                    return False
                proxy = ep_map[target_session.endpoint].runtime_proxy_info
                target_session.token, target_session.url = proxy.token, proxy.url
                if _to_be_kept(target_session):
                    print(f"WAKE_ERROR: 账号下的 {cur_acc or 'CPU'} 设了要留着，不会为换成 {requested_accel.value} 释放它；"
                          "确定不要了，先点「释放」。", flush=True)
                    return False
                print(
                    f"WAKE_LOG: 🔄 当前已分配实例型号为 [{cur_acc or 'CPU'}]，正在释放并切换为您选择的 [{requested_accel.value}]...",
                    flush=True,
                )
                if not _release(target_session.endpoint):
                    print("WAKE_ERROR: 还不能确认原实例已释放，未申请新机器。请检查账号下的实例后重试。", flush=True)
                    return False
                state.prune_session(target_session.name)
                target_session = None
            else:
                info_proxy = ep_map[target_session.endpoint].runtime_proxy_info
                target_session.token = info_proxy.token
                target_session.url = info_proxy.url
                target_session.token_expires_at = info_proxy.expires_at()
                state.store.add(target_session)
                print(f"WAKE_LOG: ♻️ 正在检查已有实例 [{target_session.name}] ({target_session.accelerator}) 连通性...", flush=True)
                if not _wait_for_runtime_ready(target_session, timeout_s=90):
                    print(
                        "WAKE_ERROR: 已有实例仍在计费，但暂时连不上；为免误删上面正在运行的模型，没有自动释放。"
                        "请稍后再点「重新部署」；确定不用了再点「释放」。",
                        flush=True,
                    )
                    return False

        if not target_session:
            if grab is None:
                target_session = _allocate_fresh_session(session_name, gpu_type)
            else:
                target_session = _allocate_fresh_session(session_name, gpu_type, grab)
            fresh_session = target_session
            if grab is not None and grab.is_set():
                raise GrabStopped("已停止抢机器")  # stopped as Colab said yes: it goes back below
            _bind_choice(target_session.endpoint)
            _say_machine(target_session)
            if not _wait_for_runtime_ready(target_session, timeout_s=50):
                print("WAKE_LOG: ⏳ 容器仍在初始化，继续尝试连接内核...", flush=True)

        if fresh_session is None:
            _say_machine(target_session)
            # The server is about to start anew: learn what this machine was set to before that is
            # lost, and have a keeper that knows of it.
            _adopt_choice(target_session)
            _keep_alive()

        print("WAKE_LOG: 正在上传 Colab-yoga 服务端代码 (colab_yoga_server.py)...", flush=True)
        if load and fresh_session is None:
            print("WAKE_LOG: 用的是原有的机器，不自动加载模型。", flush=True)
            load = ""
        # A fresh bearer for the server's control API, delivered as a file the server reads
        # at start. Never printed, never put in the code sent to the kernel (the runtime
        # keeps a history of that) or in the URL line.
        import secrets

        api_token = secrets.token_urlsafe(32)
        print("WAKE_LOG: 正在下发控制接口令牌...", flush=True)
        idle_known = _deploy_files(_contents(target_session), server_py_path, api_token,
                                   _choice_of(target_session.endpoint), load)

        vm_boot_path = os.path.join(
            os.path.dirname(os.path.abspath(__file__)), "..", "server", "vm_boot.py"
        )
        if not os.path.isfile(vm_boot_path):
            raise RuntimeError(f"vm_boot.py 未找到: {vm_boot_path}")

        with open(vm_boot_path, "r", encoding="utf-8") as f:
            boot_code = _BOOT_CODE.replace("__BOOT__", repr(f.read()))

        def _on_kid(kid):
            target_session.kernel_id = kid
            state.store.add(target_session)

        def _on_sid(sid):
            target_session.session_id = sid
            state.store.add(target_session)

        hook_called = False
        boot_errors: list[str] = []  # printed after a fresh instance is released, not before

        def _handle_output_item(out):
            nonlocal hook_called, got_url
            hook_called = True
            if isinstance(out, dict):
                if "text" in out:
                    for line in str(out["text"]).splitlines():
                        if line.startswith("WAKE_ERROR:"):
                            boot_errors.append(line)
                            continue
                        if line.startswith("WAKE_URL:"):
                            got_url = True
                            url = line[len("WAKE_URL:"):].strip()
                            _on_wake_url(api_token, "WAKE_URL:" + _address(target_session, url))
                            continue
                        print(line, flush=True)
                elif out.get("output_type") == "error":
                    boot_errors.append("WAKE_ERROR: " + str(out.get("evalue", "Execution error")))

        def _run_boot_on_runtime(use_saved_kernel: bool):
            rt = ColabRuntime(
                target_session.url,
                target_session.token,
                session_name=target_session.name,
                history=state.history,
                kernel_id=target_session.kernel_id if use_saved_kernel else None,
                session_id=target_session.session_id if use_saved_kernel else None,
                on_kernel_started=_on_kid,
                on_session_started=_on_sid,
            )
            try:
                return rt.execute_code(
                    boot_code,
                    allow_stdin=False,
                    output_hook=_handle_output_item,
                    timeout=300,
                )
            finally:
                try:
                    rt.stop(shutdown_kernel=False)
                except Exception:
                    pass

        try:
            outputs = _run_boot_on_runtime(use_saved_kernel=True)
        except Exception:
            target_session.kernel_id = None
            target_session.session_id = None
            outputs = _run_boot_on_runtime(use_saved_kernel=False)

        if not hook_called and outputs:
            for out in outputs:
                _handle_output_item(out)

        if got_url:  # the server is up and its URL went out; late errors are only reported
            if not idle_known:
                _tell_vm(target_session, _choice_of(target_session.endpoint))
            for line in boot_errors:
                print(line, flush=True)
            return True
        if not boot_errors:
            boot_errors.append("WAKE_ERROR: 部署脚本已结束，但没有拿到服务地址（WAKE_URL）")
        left = _after_failed_deploy(fresh_session)
        for line in boot_errors:
            print(line + left, flush=True)
        return False

    except Exception as e:
        if got_url:  # it is up; only the line to it broke
            print(f"WAKE_LOG: ⚠️ 部署已完成，之后的连接断了：{type(e).__name__}", flush=True)
            return True
        if isinstance(e, GrabStopped):
            left = _release_fresh_session(fresh_session, True) if fresh_session is not None else ""
        else:
            left = _after_failed_deploy(fresh_session)
        print(f"WAKE_ERROR: {_reason(e)}{left}", flush=True)
        return False


_DISCOVER_CODE = r"""
import json, os, re, subprocess
_u = None
if os.path.exists('/content/colab_yoga_server.log'):
    _m = re.findall(r'COLAB_YOGA_URL=(https://\S+)', open('/content/colab_yoga_server.log', errors='replace').read())
    if _m:
        _u = _m[-1].strip()
_alive = subprocess.run(['pgrep', '-f', 'python.*/content/colab_yoga_server.py'], capture_output=True).returncode == 0
_t = None
if os.path.exists('/content/colab_yoga_token'):
    _t = open('/content/colab_yoga_token', errors='replace').read().strip() or None
print('EC_DISCOVER:' + json.dumps({'url': _u, 'app_alive': _alive, 'token': _t}))
"""


def _live_sessions(sessions, endpoints) -> list:
    """This PC's sessions whose machine still runs, the one a wake made first: with several,
    everything here must mean the same machine."""
    return sorted((s for s in sessions.values() if s.endpoint in endpoints), key=lambda s: s.name != "easycolab")


def cmd_discover_url():
    """
    Find public URL of server already running on the active runtime.
    Reads server log on the VM instead of redeploying.
    """
    try:
        logged_in = _has_valid_token()
    except AuthUnavailableError as err:
        _auth_unavailable(err)
        return
    if not logged_in:
        print(json.dumps({"ok": False, "logged_in": False}))
        return
    try:
        local_sessions, assignments = _safe_sync_sessions()
        ep_map = {a.endpoint: a for a in assignments}
        live = _live_sessions(local_sessions, ep_map)
        if not live and assignments:
            a0 = assignments[0]
            s_auto = SessionState(
                name="easycolab",
                token=a0.runtime_proxy_info.token,
                url=a0.runtime_proxy_info.url,
                endpoint=a0.endpoint,
                token_expires_at=a0.runtime_proxy_info.expires_at(),
                variant=Variant.GPU.value,
                accelerator=a0.accelerator.value,
                machine_shape=Shape.HIGH_RAM.name if a0.machine_shape == Shape.HIGH_RAM else Shape.STANDARD.name,
            )
            state.store.add(s_auto)
            live = [s_auto]
        if not live:
            print(json.dumps({"ok": True, "url": None, "app_alive": False, "active_assignments": 0}))
            return
        s = live[0]
        info_proxy = ep_map[s.endpoint].runtime_proxy_info
        s.token = info_proxy.token
        s.url = info_proxy.url
        s.token_expires_at = info_proxy.expires_at()
        state.store.add(s)

        outputs = _exec_on_session(s, _DISCOVER_CODE, timeout=30)
        found = None
        for out in outputs:
            for line in str(out.get("text") or "").splitlines():
                if line.startswith("EC_DISCOVER:"):
                    found = json.loads(line[len("EC_DISCOVER:") :])
        if found is None:
            print(json.dumps({"ok": False, "error": "no discover output", "active_assignments": len(assignments)}))
            return
        # The token stays out of the printed answer: it goes to the local token file.
        token = found.pop("token", None)
        token_saved = False
        if token and found.get("app_alive"):
            try:
                save_server_token(str(token))
                token_saved = True
            except Exception:
                pass
        found.update(ok=True, url=_address(s, found.get("url")), active_assignments=len(assignments), accelerator=s.accelerator,
                     token_saved=token_saved)
        print(json.dumps(found))
    except Exception as e:
        print(json.dumps({"ok": False, "error": _reason(e)}))


KEEPER_BEAT_S = 30
KEEPER_ASSIGN_CHECK_S = 120
KEEPER_REV = 3  # raised when an older keeper would not follow what a newer console writes
KEEPER_REVIVE_S = (90, 600, 1800)  # restarts of a dead server: after the first, second, third+ try

_KEEPER_CODE = r"""
import json, os, re, subprocess, urllib.request
_o = {'url': None, 'app_alive': False}
if os.path.exists('/content/colab_yoga_server.log'):
    _m = re.findall(r'COLAB_YOGA_URL=(https://\S+)', open('/content/colab_yoga_server.log', errors='replace').read())
    if _m:
        _o['url'] = _m[-1].strip()
_o['app_alive'] = subprocess.run(['pgrep', '-f', 'python.*/content/colab_yoga_server.py'], capture_output=True).returncode == 0
try:
    _opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    _res = _opener.open('http://127.0.0.1:7860/health', timeout=15).read()
    _d = json.loads(_res)
    _o.update(idle_seconds=_d.get('idle_seconds'), idle_remaining=_d.get('idle_remaining_seconds'), idle_timeout=_d.get('idle_timeout_minutes'),
              llm_online=_d.get('llm_online'))
except Exception as _e:
    _o['status_error'] = type(_e).__name__
try:
    _o['use'] = json.load(open('/content/colab_yoga_use.json'))
except Exception:
    pass
print('EC_KEEPER:' + json.dumps(_o))
"""


# Sets the server's automatic release, and the file it starts with. With _kill a server that will not
# be told is stopped (the model goes on serving): the keeper starts it again, and then it knows.
_TELL_VM_CODE = r"""
import json, subprocess, urllib.request
_m, _kill = __MINUTES__, __KILL__
_o = {'ok': False}
try:
    open('/content/colab_yoga_idle', 'w').write(str(_m))
except OSError:
    pass
try:
    _req = urllib.request.Request('http://127.0.0.1:7860/api/config_idle', method='POST',
        data=json.dumps({'idle_timeout_minutes': _m}).encode(), headers={'Content-Type': 'application/json',
        'Authorization': 'Bearer ' + open('/content/colab_yoga_token').read().strip()})
    _opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    _o['ok'] = json.loads(_opener.open(_req, timeout=20).read()).get('idle_timeout_minutes') == _m
except Exception as _e:
    _o['error'] = type(_e).__name__
if not _o['ok'] and _kill:
    subprocess.run(['pkill', '-f', 'python.*/content/colab_yoga_server.py'])
print('EC_IDLE:' + json.dumps(_o))
"""


def _colab_yoga_config_dir() -> str:
    base = _local_app_data()
    path = os.path.join(base, "Colab-yoga")
    os.makedirs(path, exist_ok=True)
    return path


def _setting(name: str):
    """A value of the console's settings.json; None when there is none."""
    try:
        with open(os.path.join(_colab_yoga_config_dir(), "settings.json"), "r", encoding="utf-8") as f:
            return json.load(f).get(name)
    except Exception:
        return None


def keeper_state_path() -> str:
    return os.path.join(_colab_yoga_config_dir(), "keeper.json")


def keep_path() -> str:
    return os.path.join(_colab_yoga_config_dir(), "keep.json")


def reminders_path() -> str:
    return os.path.join(_colab_yoga_config_dir(), "reminders.json")


def _wake_mark_path() -> str:
    return os.path.join(_colab_yoga_config_dir(), "wake.json")


def _waking() -> bool:
    try:
        with open(_wake_mark_path(), "r", encoding="utf-8") as f:
            mark = json.load(f)
            return _still(int(mark.get("pid") or 0), mark.get("started"))
    except Exception:
        return False


def server_token_path() -> str:
    return os.path.join(_colab_yoga_config_dir(), "server_token.json")


def save_server_token(token: str) -> None:
    """The server's control token, for this PC's console and for agents that POST to its
    API. Lives in the per-user config dir, never in the repo or a package."""
    json_file.replace(server_token_path(), {"token": token, "saved": time.time()})


def load_server_token() -> str:
    try:
        with open(server_token_path(), "r", encoding="utf-8") as f:
            return str(json.load(f).get("token") or "")
    except Exception:
        return ""


def clear_server_token() -> None:
    try:
        os.remove(server_token_path())
    except OSError:
        pass


def _pid_alive(pid: int) -> bool:
    if pid <= 0:
        return False
    if sys.platform == "win32":
        import ctypes
        k32 = ctypes.windll.kernel32
        h = k32.OpenProcess(0x1000, False, pid)  # PROCESS_QUERY_LIMITED_INFORMATION
        if not h:
            return False
        code = ctypes.c_ulong()
        ok = k32.GetExitCodeProcess(h, ctypes.byref(code))
        k32.CloseHandle(h)
        return bool(ok) and code.value == 259  # STILL_ACTIVE
    try:
        os.kill(pid, 0)
        return True
    except OSError as e:
        return e.errno == errno.EPERM


def _pid_started(pid: int):
    """When the process began (Unix time); None when that is not to be had."""
    if sys.platform != "win32":
        return None
    import ctypes
    k32 = ctypes.windll.kernel32
    k32.OpenProcess.restype = ctypes.c_void_p
    h = k32.OpenProcess(0x1000, False, pid)
    if not h:
        return None
    times = [ctypes.c_uint64() for _ in range(4)]
    ok = k32.GetProcessTimes(ctypes.c_void_p(h), *(ctypes.byref(t) for t in times))
    k32.CloseHandle(ctypes.c_void_p(h))
    return times[0].value / 1e7 - 11644473600 if ok else None


def _still(pid: int, started) -> bool:
    """Whether the process that wrote down pid, within moments of its start, still runs. After a
    restart of the PC the number may be another program's."""
    if not _pid_alive(pid):
        return False
    began = _pid_started(pid) if started else None
    return began is None or abs(began - float(started)) < 120


def keeper_status() -> dict:
    try:
        with open(keeper_state_path(), "r", encoding="utf-8") as f:
            st = json.load(f)
    except Exception:
        return {"alive": False}
    st["alive"] = not st.get("exit_reason") and _still(int(st.get("pid") or 0), st.get("started"))
    return st


def _keeper_save(st: dict) -> None:
    json_file.replace(keeper_state_path(), st)


# ─── Official ledger (what the account was actually charged) ──────────────────
# Colab settles the CU balance about every 5 minutes, each step roughly the advertised
# consumptionRateHourly times the time since the previous one. The keeper reads it every
# LEDGER_POLL_S and ledger.json keeps the readings where the balance dropped, so the console
# shows what was really deducted and a rate measured from those drops, not uptime x price.
LEDGER_POLL_S = 15
LEDGER_WRITE_S = 45  # a reading that says nothing new is written this often: the console calls 2 minutes stale
LEDGER_POINTS_MAX = 60
# The balance only moves while something is assigned, so the last zero-assignment reading is the
# session's starting balance. Older than this, a session nobody watched may have run in between.
LEDGER_PRE_MAX_AGE_S = 2 * 3600
_LEDGER_EPS = 1e-6


def ledger_state_path() -> str:
    return os.path.join(_colab_yoga_config_dir(), "ledger.json")


def ledger_load() -> dict:
    try:
        with open(ledger_state_path(), "r", encoding="utf-8") as f:
            led = json.load(f)
        return led if isinstance(led, dict) else {}
    except Exception:
        return {}


def _ledger_save(led: dict) -> None:
    os.makedirs(os.path.dirname(ledger_state_path()), exist_ok=True)
    json_file.replace(ledger_state_path(), led)


def _is_num(v) -> bool:
    return isinstance(v, (int, float)) and not isinstance(v, bool)


def ledger_observe(led: dict, now: float, balance: float, active: int, official_rate: float,
                   endpoint: str = "") -> dict:
    """Fold one official ledger reading into led and return it.

    A session is a stretch of readings with active > 0. Its start_balance is the last
    zero-assignment balance when that was read within LEDGER_PRE_MAX_AGE_S (exact), else the
    session's first reading (not exact: whatever was charged before it is unknown). points are
    [ts, balance] for every reading where the balance dropped, i.e. observed settlements. A
    rise is a top-up or refund, not a charge: it moves start_balance up by the same amount and
    restarts the points so no measured rate spans it."""
    led = dict(led or {})
    prev = led.get("balance")
    sess = dict(led["session"]) if isinstance(led.get("session"), dict) else None
    if active <= 0:
        led["idle_balance"], led["idle_ts"] = balance, now
        if sess and not sess.get("ended_ts"):
            if _is_num(prev) and balance < prev - _LEDGER_EPS:
                sess["points"] = (list(sess.get("points") or []) + [[now, balance]])[-LEDGER_POINTS_MAX:]
            sess["ended_ts"] = now
            led["session"] = sess
    else:
        if sess is None or sess.get("ended_ts"):
            pre, pre_ts = led.get("idle_balance"), led.get("idle_ts")
            exact = (_is_num(pre) and _is_num(pre_ts) and 0 <= now - pre_ts <= LEDGER_PRE_MAX_AGE_S
                     and pre >= balance - _LEDGER_EPS)
            sess = {"start_balance": pre if exact else balance, "start_ts": now, "exact": bool(exact),
                    "points": [], "endpoint": endpoint}
        else:
            points = list(sess.get("points") or [])
            if _is_num(prev) and balance < prev - _LEDGER_EPS:
                points.append([now, balance])
            elif _is_num(prev) and balance > prev + _LEDGER_EPS:
                sess["start_balance"] = float(sess.get("start_balance") or 0) + (balance - prev)
                points = []
            sess["points"] = points[-LEDGER_POINTS_MAX:]
            if endpoint and not sess.get("endpoint"):
                sess["endpoint"] = endpoint
        sess["official_rate"] = official_rate
        led["session"] = sess
    led.update(balance=balance, checked_ts=now, active=int(active), official_rate=official_rate,
               poll_s=LEDGER_POLL_S)
    return led


def ledger_record(balance: float, active: int, official_rate: float, endpoint: str = "",
                  now: float = None, account: str = None, machines: dict = None):
    """Fold a reading into ledger.json and the book of sessions (books.py). now is when it was asked
    for, machines what the account listed at that moment ({endpoint: GPU}), if it did. Never raises:
    auth_status and stop_all call it, and a bookkeeping problem must not turn their answers into
    errors. A file that cannot be folded into (hand-edited, half-written by an old build) is started
    over. Without the lock the ledger is still written, and the book catches up with the next reading."""
    try:
        at = time.time() if now is None else now
        args = (at, float(balance), int(active), float(official_rate), endpoint)
        account = _account_id() if account is None else account

        def note(book):
            books.assigned(book, machines or {}, at, account)
            books.reading(book, args[1], args[2], endpoint, at, account, args[3])
            if args[2] > 0 and endpoint in (machines or {}):
                books.machine(book, endpoint, at, gpu=machines[endpoint])

        folder = os.path.dirname(ledger_state_path())
        with books.locked(folder) as held:
            old = ledger_load()
            if held:
                books.fold(folder, note)  # before the ledger is saved: a first book begins from it
            last = old.get("checked_ts")
            if _is_num(last) and at < last <= time.time():
                return old  # overtaken by a newer reading
            try:
                led = ledger_observe(old, *args)
            except Exception:
                led = ledger_observe({}, *args)
            if not _is_num(last) or not 0 <= at - last < LEDGER_WRITE_S or _ledger_news(old, led):
                _ledger_save(led)
        return led
    except Exception:
        return None


def _ledger_news(old: dict, new: dict) -> bool:
    """Whether more has changed than when it was read."""
    def said(led):
        return {k: v for k, v in led.items() if k not in ("checked_ts", "idle_ts")}
    return said(old) != said(new)


def _note(fact, *args, wait: float = None, **kwargs) -> None:
    """Fold one fact, a function of books.py, into the book of sessions. It never fails a command."""
    try:
        folder = os.path.dirname(ledger_state_path())
    except OSError:
        return  # no config folder: nothing is kept on this PC
    books.commit(folder, lambda book: fact(book, *args, **kwargs), wait)


def _gpu_name(accelerator: str) -> str:
    """The GPU for the book: "" for a machine without one."""
    return "" if accelerator == "NONE" else accelerator


def credits_path() -> str:
    return os.path.join(os.path.dirname(ledger_state_path()), "credits.json")


def credits_record(email: str, balance: float, at: float) -> list:
    """Fold a reading into the account's lots (credit_lots.py) and return them, soonest to expire
    first. Only auth_status does: it alone knows whose balance it read. Never raises, as ledger_record."""
    if not email:
        return []
    try:
        accounts, key = credit_lots.load(credits_path()), credit_lots.account_key(email)
        accounts[key] = credit_lots.observe(accounts.get(key), at, balance)
        credit_lots.save(credits_path(), accounts)
        return accounts[key]["lots"]
    except Exception:
        return []


def cmd_credits(lots: list) -> dict:
    """Say when the units on the account arrived, for what nobody was watching: DATE=CU each."""
    try:
        arrivals = [credit_lots.parse(x) for x in lots]
        if not _has_valid_token():
            return {"ok": False, "error": "尚未登录 Google Colab CLI"}
        email = _get_account_email()
        if not email:
            return {"ok": False, "error": "现在读不到是哪个 Google 账号，稍后再试。"}
        balance = float(state.client.get_consumption_user_info().paid_compute_units_balance)
        book = credit_lots.told(time.time(), balance, arrivals)
        accounts = credit_lots.load(credits_path())
        accounts[credit_lots.account_key(email)] = book
        credit_lots.save(credits_path(), accounts)
        return {"ok": True, "paid_balance": round(balance, 2), "credits": book["lots"]}
    except ValueError as e:
        return {"ok": False, "error": _reason(e)}
    except Exception as e:
        return {"ok": False, "error": f"没读到余额，什么都没改（{type(e).__name__}）。"}


def ledger_poll(endpoint: str = ""):
    """One ccu-info read folded into ledger.json; None when the read failed."""
    try:
        asked = time.time()
        info = state.client.get_consumption_user_info()
        return ledger_record(info.paid_compute_units_balance, info.assignments_count,
                             info.consumption_rate_hourly, endpoint, asked)
    except Exception:
        return None


def _keeper_wait(until: float, endpoint: str, next_ledger: float) -> float:
    """Sleep until `until`, reading the ledger whenever next_ledger comes due; returns the
    next due time so the cadence carries across beats."""
    while True:
        if time.time() >= next_ledger:
            ledger_poll(endpoint)
            next_ledger = time.time() + LEDGER_POLL_S
        now = time.time()
        if now >= until:
            return next_ledger
        time.sleep(max(0.05, min(until, next_ledger) - now))


def _track_a_covers(endpoint: str | None) -> bool:
    """Whether a live CLI keeper covers this endpoint, or any endpoint when None."""
    import glob

    for f in glob.glob(os.path.join(os.path.expanduser("~/.config/colab-cli"), "keepalive-*.json")):
        try:
            with open(f, "r", encoding="utf-8") as fh:
                ka = json.load(fh)
            if (endpoint is None or ka.get("endpoint") == endpoint) and _pid_alive(int(ka.get("pid") or 0)):
                return True
        except Exception:
            continue
    return False


def _kernel(s):
    """A client for the runtime's existing kernel; it connects with the first execution."""
    base_url = s.url.rstrip("/")
    headers = {
        "Accept": "application/json",
        "X-Colab-Client-Agent": "colab-cli",
        "X-Colab-Runtime-Proxy-Token": s.token,
        "Authorization": f"Bearer {s.token}",
    }
    params = {"authuser": "0", "colab-runtime-proxy-token": s.token}
    kid = s.kernel_id
    try:
        r = _http().get(f"{base_url}/api/kernels", headers=headers, params=params, timeout=10)
        if r.status_code == 200:
            known = [k.get("id") for k in (r.json() if r.text else []) if k.get("id")]
            if known and kid not in known:
                kid = known[0]
    except Exception:
        pass

    def _save_kid(k, _s=s):
        _s.kernel_id = k
        state.store.add(_s)

    return ColabRuntime(
        s.url,
        s.token,
        session_name=s.name,
        kernel_id=kid,
        session_id=s.session_id,
        on_kernel_started=_save_kid,
    )


def _hang_up(rt) -> None:
    try:
        rt.stop(shutdown_kernel=False)
    except Exception:
        pass


class _BeatLine:
    """The keeper's connection to the kernel, kept from one beat to the next instead of two lookups
    and a new websocket each time. A beat never depends on it: one that gets no answer on the kept
    line, for whatever reason, is made again at once on a new one, exactly as without this class.
    That is how a line closed by the proxy, a kernel started anew and, after ANSWER_S, a connection
    that is dead without saying so all end. So it is only for code that may run twice."""

    ANSWER_S = 20  # the beat waits up to 15 s for the server's /health; then the line is taken for dead

    def __init__(self):
        self._rt, self._for = None, None

    def run(self, s, code: str, timeout: int) -> list:
        rt, self._rt = self._rt, None
        if rt is not None and self._for == (s.url, s.token):
            try:
                out = rt.execute_code(code, allow_stdin=False, timeout=self.ANSWER_S)
                self._rt = rt
                return out
            except Exception:
                pass
        if rt is not None:  # saying goodbye to a dead line takes seconds the beat does not have
            threading.Thread(target=_hang_up, args=(rt,), daemon=True).start()
        rt = _kernel(s)
        try:
            out = rt.execute_code(code, allow_stdin=False, timeout=timeout)
        except BaseException:
            _hang_up(rt)
            raise
        self._rt, self._for = rt, (s.url, s.token)
        return out

    def close(self) -> None:
        rt, self._rt = self._rt, None
        if rt is not None:
            _hang_up(rt)


_BEAT_LINE = None  # the keeper has one


def _exec_on_session(s, code: str, timeout: int = 40) -> list:
    """Run code in the runtime's existing kernel (the execution itself is the heartbeat)."""
    if _BEAT_LINE is not None and code is _KEEPER_CODE:
        return _BEAT_LINE.run(s, code, timeout)
    rt = _kernel(s)
    try:
        return rt.execute_code(code, allow_stdin=False, timeout=timeout)
    finally:
        _hang_up(rt)


def _tfe_keep_alive(endpoint: str) -> None:
    """Same cheap TFE ping the browser and colab_keepalive.py send."""
    try:
        url = f"{state.client.colab_domain.rstrip('/')}/tun/m/{endpoint}/keep-alive/"
        state.client.session.get(
            url,
            headers={"X-Colab-Tunnel": "Google", "Accept": "application/json", "X-Colab-Client-Agent": "colab-cli"},
            params={"authuser": "0"},
            timeout=10,
        )
    except Exception:
        pass


# ─── How long the machine is kept (keep_policy.py has the rules) ──────────────

class _KeepFile:
    """keep.json for the keeper, which asks twice a beat: read again only when it is another file.
    Every writer puts a new file in its place, so its identity tells even within one clock tick."""

    def __init__(self):
        self._stamp, self._data = None, None

    def of(self, endpoint: str):
        """keep_policy.of; ValueError when the file cannot be read."""
        try:
            st = os.stat(keep_path())
            stamp = (st.st_ino, st.st_mtime_ns, st.st_size)
        except OSError:
            stamp = None
        if stamp is None or stamp != self._stamp:
            self._stamp = None
            self._data = keep_policy.load(keep_path())
            self._stamp = stamp
        return keep_policy.of(self._data, endpoint)


def _choice_of(endpoint: str):
    """The owner's choice for this machine; None when there is none or it cannot be read."""
    try:
        return keep_policy.of(keep_policy.load(keep_path()), endpoint)
    except ValueError:
        return None


def _store_choice(endpoint: str, choice: dict, live=None) -> None:
    """Write the choice for endpoint ("" for the next machine). With live, the account's endpoints,
    the choices of machines that are gone are dropped."""
    try:
        data = keep_policy.load(keep_path())
    except ValueError:
        data = {"machines": {}, "next": None}
    if endpoint:
        data["machines"][endpoint] = choice
    else:
        data["next"] = choice
    if live is not None:
        data["machines"] = {e: c for e, c in data["machines"].items() if e in live or e == endpoint}
    keep_policy.save(keep_path(), data)


def _bind_choice(endpoint: str) -> None:
    """A machine just allocated takes the choice made for the next one, which is used up by that,
    else the default: released after so many minutes without use."""
    now = time.time()
    try:
        data = keep_policy.load(keep_path())
    except ValueError:
        data = {"machines": {}, "next": None}
    choice = data["next"] if keep_policy.valid(data["next"]) else None
    if choice and choice["mode"] == "until" and choice["until"] <= now + 60:
        choice = None  # the time went by while there was no machine
    if choice is None:
        minutes = _setting("idleTimeoutMinutes")
        choice = {"mode": "idle", "minutes": minutes if minutes in keep_policy.IDLE_MINUTES else keep_policy.DEFAULT_MINUTES}
    data["machines"] = {endpoint: {**choice, "set_at": now, "since": now}}
    data["next"] = None
    try:
        keep_policy.save(keep_path(), data)
    except OSError as e:
        print(f"WAKE_LOG: ⚠️ 没能记下这台机器留多久：{type(e).__name__}", flush=True)


def _vm_says(sess, code: str, mark: str, timeout: int = 40):
    """Run code in the VM and return the JSON object it prints after mark; None without one."""
    found = None
    for out in _exec_on_session(sess, code, timeout=timeout):
        for line in str(out.get("text") or "").splitlines():
            if line.startswith(mark):
                found = json.loads(line[len(mark):])
    return found


def _adopt_choice(sess) -> None:
    """Take over what a machine was set to before keep.json knew it."""
    if _choice_of(sess.endpoint):
        return
    try:
        vm = _vm_says(sess, _KEEPER_CODE, "EC_KEEPER:") or {}
        choice = keep_policy.adopted(vm.get("idle_timeout"), time.time())
        if choice is None and vm and not vm.get("url") and not vm.get("app_alive"):
            choice = keep_policy.choice("idle", time.time())  # never had a server: nobody set it to stay
        # A server that says nothing: better kept, and reminded of, than given back by a guess.
        _store_choice(sess.endpoint, choice or {"mode": "hold", "cap_cu": None, "set_at": time.time()})
    except Exception as e:
        print(f"WAKE_LOG: ⚠️ 没能读到这台机器原来的释放设置：{type(e).__name__}", flush=True)
        _store_choice(sess.endpoint, {"mode": "hold", "cap_cu": None, "set_at": time.time()})


def _tell_vm(sess, choice, kill: bool = False) -> bool:
    """Have the server's own automatic release follow the choice."""
    if choice is None:
        return False
    try:
        code = _TELL_VM_CODE.replace("__MINUTES__", str(int(keep_policy.vm_minutes(choice)))).replace("__KILL__", str(bool(kill)))
        return bool((_vm_says(sess, code, "EC_IDLE:", timeout=60) or {}).get("ok"))
    except Exception:
        return False


def _revive_server(sess) -> str:
    """Start the management server again on a machine that lost it. The model keeps running.
    Returns the new address, "" when it did not come up."""
    path = os.path.join(_install_dir(), "server", "vm_boot.py")
    with open(path, "r", encoding="utf-8") as f:
        code = f.read()
    for out in _exec_on_session(sess, code, timeout=300):
        for line in str(out.get("text") or "").splitlines():
            if line.startswith("WAKE_URL:"):
                return _address(sess, line[len("WAKE_URL:"):].strip())
    return ""


def cmd_keep(mode: str, endpoint: str = "", minutes=None, until=None, cap_cu=None) -> dict:
    """Set how long a machine is kept; endpoint "" is the next one to come. The keeper follows
    within half a minute: it alone releases and tells the VM."""
    now = time.time()
    try:
        choice = keep_policy.choice(mode, now, minutes, until, cap_cu)
        if endpoint:
            old = _choice_of(endpoint) or {}
            if old.get("since"):
                choice["since"] = old["since"]
            if mode == "hold":
                choice["spent_before"] = _spent_on(endpoint)[0] or 0
        _store_choice(endpoint, choice)
    except (ValueError, OSError) as e:
        return {"ok": False, "error": _reason(e)}
    if endpoint:
        ensure_keeper()  # it may have given up on the machine while that was in idle mode
    return {"ok": True, "endpoint": endpoint, "choice": choice}


def _spent_on(endpoint: str):
    """(CU charged to this machine, when its billing began, CU per hour), None for what is unknown."""
    try:
        led = ledger_load()
        ses = led.get("session") or {}
        if ses.get("endpoint") and ses["endpoint"] != endpoint:
            return None, None, None
        return (max(0.0, float(ses["start_balance"]) - float(led["balance"])), float(ses["start_ts"]),
                float(led.get("official_rate") or 0) or None)
    except Exception:
        return None, None, None


def _remind(endpoint: str, found: list) -> None:
    """Record reminders for the console, and start it in the tray when it is not running: a running
    one ignores the second launch and reads the file itself."""
    if not found:
        return
    book = keep_policy.reminders_load(reminders_path())
    keep_policy.record(book, endpoint, found, time.time())
    keep_policy.save(reminders_path(), book)
    _open_console_in_tray()


def _open_console_in_tray() -> None:
    app = os.path.join(_install_dir(), "Colab-yoga.exe" if sys.platform == "win32" else "Colab-yoga.app")
    if not os.path.exists(app):
        return
    env = dict(os.environ, COLAB_YOGA_BACKGROUND="1")
    try:
        if sys.platform == "win32":
            _spawn_detached([app, "--background"], cwd=_install_dir(), env=env)
        else:
            # On macOS, a running console already polls reminders.json; `open -g -a` would fire reopen.
            r = subprocess.run(["pgrep", "-f", "Colab-yoga.app/Contents/MacOS/Colab-yoga"],
                               capture_output=True, stdin=subprocess.DEVNULL)
            if r.returncode == 0:
                return
            subprocess.Popen(["open", "-g", "-a", app, "--args", "--background"], env=env)
    except OSError:
        pass


LAST_ACTIVE_STEP_S = 60  # reminders count in hours: a last use moved by less is not written down


def _remind_due(endpoint: str, choice, last_beat: float, idle_seconds) -> None:
    """Give the reminders that are due for this machine."""
    now = time.time()
    book = keep_policy.reminders_load(reminders_path())
    fresh = book.get("endpoint") != endpoint
    if fresh:
        book.update(endpoint=endpoint, sent={}, last_active=None)  # a server before 1.3 does not say
    used = isinstance(idle_seconds, (int, float)) and (
        fresh or now - idle_seconds > float(book.get("last_active") or 0) + LAST_ACTIVE_STEP_S)
    if used:
        book["last_active"] = now - idle_seconds
    if fresh or used:
        keep_policy.save(reminders_path(), book)
    spent, began, rate = _spent_on(endpoint)
    facts = {"spent": spent, "rate": rate, "since": (choice or {}).get("since") or began,
             "last_active": book["last_active"], "last_beat": last_beat}
    _remind(endpoint, keep_policy.due(now, choice, facts, book["sent"]))


# ─── The keeper's guard (Windows): a scheduled task that starts a keeper that died ────────────
GUARD_TASK = "Colab-yoga keeper"
GUARD_RENEW_S = 12 * 3600
GUARD_LIFE_S = 48 * 3600  # a task nobody renews (the app folder was deleted) deletes itself
GUARD_XML = """<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo><Description>Keeps the Colab GPU you hold alive. Removed when no GPU is left.</Description></RegistrationInfo>
  <Triggers><TimeTrigger><StartBoundary>2020-01-01T00:00:00</StartBoundary>
    <EndBoundary>{end}</EndBoundary><Repetition><Interval>PT5M</Interval></Repetition></TimeTrigger></Triggers>
  <Settings><DeleteExpiredTaskAfter>PT0S</DeleteExpiredTaskAfter><MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries><StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <StartWhenAvailable>true</StartWhenAvailable><ExecutionTimeLimit>PT5M</ExecutionTimeLimit></Settings>
  <Actions><Exec><Command>{python}</Command><Arguments>-s -X utf8 "{bridge}" keeper_guard</Arguments>
    <WorkingDirectory>{cwd}</WorkingDirectory></Exec></Actions>
</Task>
"""


def _guard_wanted() -> bool:
    """Only for a real install: a checkout or a test must not leave a task on the machine."""
    return sys.platform == "win32" and os.path.isfile(os.path.join(_install_dir(), "Colab-yoga.exe"))


def _schtasks(*args) -> bool:
    try:
        return subprocess.run(["schtasks", *args], capture_output=True, timeout=30, **_NO_WINDOW).returncode == 0
    except (OSError, subprocess.SubprocessError):
        return False


def guard_install() -> bool:
    if not _guard_wanted():
        return False
    from xml.sax.saxutils import escape
    end = time.strftime("%Y-%m-%dT%H:%M:%S", time.localtime(time.time() + GUARD_LIFE_S))
    xml = GUARD_XML.format(end=end, python=escape(_keeper_python()), bridge=escape(os.path.abspath(__file__)), cwd=escape(_install_dir()))
    path = os.path.join(_colab_yoga_config_dir(), "keeper-guard.xml")
    try:
        with open(path, "w", encoding="utf-16") as f:
            f.write(xml)
        return _schtasks("/Create", "/TN", GUARD_TASK, "/XML", path, "/F")
    except OSError:
        return False
    finally:
        try:
            os.remove(path)
        except OSError:
            pass


def guard_remove() -> None:
    if _guard_wanted():
        _schtasks("/Delete", "/TN", GUARD_TASK, "/F")


def cmd_keeper():
    cur = keeper_status()
    if cur.get("alive") and int(cur.get("pid") or 0) != os.getpid():
        print(json.dumps({"ok": True, "already_running": True, "pid": cur.get("pid")}))
        return
    global _BEAT_LINE
    _BEAT_LINE, keep_file = _BeatLine(), _KeepFile()
    st = {"pid": os.getpid(), "rev": KEEPER_REV, "started": time.time(), "beats": 0, "beat_fails": 0, "exit_reason": ""}
    _keeper_save(st)
    try:
        logged_in = _has_valid_token()
    except AuthUnavailableError as err:
        st.update(exit_reason="auth_unavailable", last_detail=str(err))
        _keeper_save(st)
        return
    if not logged_in:
        guard_remove()  # a sign-in starts a keeper again
        st["exit_reason"] = "not_logged_in"
        _keeper_save(st)
        return
    last_server_ok = last_beat = time.time()
    last_there = None  # when the machine was last known to be there: listed, or answering
    vm_said = None  # the last answer of the VM's server
    revived_at, revives, server_missing, untold = 0.0, 0, 0, 0
    guard_at = 0.0
    last_assign_check = 0.0
    stored = None  # what sessions.json was last given: the machine, its proxy token and address
    next_ledger = 0.0
    sess = None
    mcp_check = None  # the in-flight local MCP check; a thread, so a slow helper cannot stall a beat
    last_mcp_check = 0.0
    mcp_fails = [0]  # consecutive failed automatic starts, written by the check thread

    def keeper_mcp_check():
        if not local_mcp_wanted():
            return
        if local_mcp_healthy():
            mcp_fails[0] = 0
            return
        res = ensure_local_mcp()
        mcp_fails[0] = mcp_fails[0] + 1 if res.get("state") == "failed" else 0
    try:
        while True:
            cycle = time.time()
            if sess is None or cycle - last_assign_check >= KEEPER_ASSIGN_CHECK_S:
                local, assigns, synced = _safe_sync_sessions(with_status=True)
                if synced:
                    last_assign_check = cycle
                    _note(books.assigned, {a.endpoint: "" for a in assigns}, cycle, _account_id())
                    ep_map = {a.endpoint: a for a in assigns}
                    live = _live_sessions(local, ep_map)
                    if not live:
                        st["exit_reason"] = "no_assignment"
                        break
                    sess, last_there = live[0], cycle
                    proxy = ep_map[sess.endpoint].runtime_proxy_info
                    told = (sess.endpoint, proxy.token, proxy.url)
                    sess.token, sess.url, sess.token_expires_at = proxy.token, proxy.url, proxy.expires_at()
                    if told != stored:
                        state.store.add(sess)
                        stored = told
                    st["endpoint"] = sess.endpoint
                    if cycle >= guard_at:  # it runs out by itself unless renewed
                        guard_at = cycle + GUARD_RENEW_S
                        guard_install()
            if sess is None:
                next_ledger = _keeper_wait(time.time() + KEEPER_BEAT_S, "", next_ledger)
                continue

            try:
                choice, unreadable = keep_file.of(sess.endpoint), ""
            except ValueError as e:
                choice, unreadable = None, str(e)  # keep the machine, change nothing on it
            vm = None
            # The other project's daemon keeps the beat; its server still has to follow the choice.
            covered = _track_a_covers(sess.endpoint) and (
                choice is None or choice["mode"] == "idle" and time.time() - float(choice.get("set_at") or 0) > 600)
            if covered:
                st["last_detail"] = "track_a_daemon_covers"
            else:
                try:
                    vm = _vm_says(sess, _KEEPER_CODE, "EC_KEEPER:")
                    st["beats"] += 1
                    st["last_beat_ts"] = last_beat = last_there = time.time()
                    st["last_detail"] = "ok"
                    _note(books.machine, sess.endpoint, last_beat, gpu=_gpu_name(getattr(sess, "accelerator", "")),
                          use=books.parse_use((vm or {}).get("use")))
                except Exception as e:
                    st["beat_fails"] += 1
                    st["last_detail"] = f"beat_error {_reason(e)[:120]}"
                _tfe_keep_alive(sess.endpoint)
            if vm and vm.get("app_alive") and vm.get("idle_remaining") is not None:
                last_server_ok = time.time()
                server_missing = 0
                if time.time() - revived_at > 3600:
                    revives = 0
                vm_said = vm
                st.update(server_url=_address(sess, vm.get("url")), idle_remaining=vm.get("idle_remaining"),
                          llm_online=vm.get("llm_online"))
            try:  # again: a beat can take a while, and a choice made meanwhile is the one to follow
                choice, unreadable = keep_file.of(sess.endpoint), ""
            except ValueError as e:
                choice, unreadable = None, str(e)
            if unreadable:
                st["last_detail"] = f"keep_error {unreadable[:120]}"
            elif choice is None and vm is not None and not _waking():
                choice = keep_policy.adopted(vm.get("idle_timeout"), time.time())
                if choice:
                    try:
                        _store_choice(sess.endpoint, choice)
                    except OSError as e:  # the file is held for a moment: with the next beat
                        st["last_detail"] = f"keep_error {type(e).__name__}"
            st["mode"] = choice["mode"] if choice else ""
            decision = keep_policy.decide(time.time(), choice, vm, last_server_ok)
            if decision == "release":
                try:
                    state.client.unassign(sess.endpoint)
                except Exception as e:  # still there and billing: try again with the next beat
                    st["last_detail"] = f"unassign_error {_reason(e)[:120]}"
                else:
                    st["exit_reason"] = "until_release" if choice["mode"] == "until" else "idle_release"
                    _note(books.claim, st["exit_reason"], time.time(), sess.endpoint, released=True)
                    try:
                        state.prune_session(sess.name)
                    except Exception:
                        pass
                    break
            elif choice and vm and vm.get("app_alive") and vm.get("idle_timeout") not in (None, keep_policy.vm_minutes(choice)):
                # Told, and in vain: stop it before it gives a held machine back, or in idle mode
                # lets one bill on that it no longer watches.
                near = choice["mode"] != "idle" and 0 <= (vm.get("idle_remaining") or 0) < 600
                untold = 0 if _tell_vm(sess, choice, kill=near or untold >= 10) else untold + 1
            if vm is not None and vm.get("idle_remaining") is None and not covered and not _waking():
                # The machine answers and its server does not. Twice in a row, it is started again.
                server_missing += 1
                wait = KEEPER_REVIVE_S[min(revives, len(KEEPER_REVIVE_S)) - 1] if revives else 0
                # Every start gives the idle clock a new one. A server that keeps dying must not keep
                # a machine in idle mode billing that way.
                worth = not (choice and choice["mode"] == "idle" and revives >= 3)
                if server_missing >= 2 and worth and time.time() - revived_at >= wait:
                    revives, revived_at = revives + 1, time.time()
                    try:
                        st["last_detail"] = "server_restarted" if _revive_server(sess) else "server_restart_failed"
                    except Exception as e:
                        st["last_detail"] = f"server_restart_failed {_reason(e)[:100]}"
                    _tell_vm(sess, choice)
            _remind_due(sess.endpoint, choice, time.time() if covered else last_beat, (vm or {}).get("idle_seconds"))
            if decision == "stop":
                guard_remove()  # it would start the next keeper, and the wait, all over
                st["exit_reason"] = "server_unreachable"
                break
            # A live session is confirmed here (sess came from the account's assignments).
            if (cycle - last_mcp_check >= local_mcp_retry_s(mcp_fails[0])
                    and (mcp_check is None or not mcp_check.is_alive())):
                last_mcp_check = cycle
                mcp_check = threading.Thread(target=keeper_mcp_check, daemon=True)
                mcp_check.start()
            st["books_trouble"] = books.trouble
            _keeper_save(st)
            next_ledger = _keeper_wait(time.time() + max(1.0, KEEPER_BEAT_S - (time.time() - cycle)),
                                       sess.endpoint, next_ledger)
    except Exception as e:
        st["exit_reason"] = f"crash {_reason(e)[:160]}"
    finally:
        if st.get("exit_reason") in ("idle_release", "until_release", "no_assignment"):
            guard_remove()
            if st.get("endpoint"):  # it had a machine
                why = st["exit_reason"]
                if why == "no_assignment" and st.get("mode") == "idle" and vm_said and (vm_said.get("idle_remaining") or 0) <= 180:
                    why = "idle_release"  # the VM's own watchdog came first
                if st["exit_reason"] == "no_assignment" and last_there and time.time() - last_there <= books.CLAIM_S:
                    # Found hours later, after the PC slept, nobody can say how it went.
                    _note(books.claim, why, time.time(), st["endpoint"])
                _remind(st["endpoint"], [r for r in (keep_policy.ended(why),) if r])
            ledger_poll(st.get("endpoint") or "")  # the release settlement, and the session's end
            if mcp_check is not None:
                mcp_check.join(LOCAL_MCP_TIMEOUT_S)  # a start still in flight must not outlive the stop
            stop_local_mcp_if_unused()
        _BEAT_LINE.close()
        _BEAT_LINE = None
        st["ended"] = time.time()
        st["exit_reason"] = st.get("exit_reason") or "loop_ended"
        _keeper_save(st)


def _keeper_python() -> str:
    """Bundled runtime's Python (pythonw.exe on Windows, bin/python3 on POSIX), else sys.executable."""
    install_dir = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
    for cand in (
        os.path.join(install_dir, "runtime", "pythonw.exe"),
        os.path.join(install_dir, "runtime", "bin", "python3"),
        os.path.join(os.path.dirname(sys.executable), "pythonw.exe"),
    ):
        if os.path.isfile(cand):
            return cand
    return sys.executable


def spawn_keeper() -> bool:
    """Start `keeper` as a detached process that outlives this one, the way the console's
    SpawnKeeper does: <app>/runtime/pythonw.exe -s -X utf8 <bridge> keeper, own process group,
    no window, outside this process's job when Windows allows."""
    bridge = os.path.abspath(__file__)
    install_dir = os.path.dirname(os.path.dirname(bridge))
    py = _keeper_python()
    # -s keeps the user's own site-packages from shadowing the pinned ones (the macOS runtime
    # reads them); a host Python used for a dev run may have its packages only there.
    bundled = os.path.abspath(py).startswith(os.path.join(install_dir, "runtime") + os.sep)
    cmd = [py] + (["-s"] if bundled else []) + ["-X", "utf8", bridge, "keeper"]
    env = dict(os.environ, PYTHONUTF8="1", PYTHONIOENCODING="utf-8")
    try:
        return _spawn_detached(cmd, cwd=install_dir, env=env)
    except OSError:
        return False


def _spawn_detached(cmd: list, **kwargs) -> bool:
    """Start a process that outlives this one and whatever started it: on Windows outside this
    process's job (win_detached), which the console ends with the bridge."""
    if sys.platform == "win32":
        import win_detached
        cwd = str(kwargs.get("cwd") or _install_dir())
        env = kwargs.get("env")
        extra_env = {k: v for k, v in env.items() if os.environ.get(k) != v} if isinstance(env, dict) else None
        return win_detached.spawn(cmd, cwd=cwd, extra_env=extra_env)
    kwargs.update(stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, close_fds=True)
    subprocess.Popen(cmd, start_new_session=True, **kwargs)
    return True


def ensure_keeper() -> str:
    """'running' when a live keeper already exists (keeper.json, judged like the console's
    readKeeper: no exit_reason and the pid alive), else 'started' or 'failed'."""
    st = keeper_status()
    if st.get("alive"):
        if int(st.get("rev") or 1) >= KEEPER_REV:
            return "running"
        stop_keeper()  # from before an update; the machine lives on without a beat for these seconds
    return "started" if spawn_keeper() else "failed"


def cmd_keeper_start() -> dict:
    """The console's way to have a keeper: it cannot start one itself, as whatever it starts ends
    with it. state is running (one was alive), started or failed."""
    state_ = ensure_keeper()
    return {"ok": state_ != "failed", "state": state_}


def stop_keeper() -> None:
    st = keeper_status()
    pid = int(st.get("pid") or 0)
    if st.get("alive") and pid > 0:
        try:
            if sys.platform == "win32":
                subprocess.run(["taskkill", "/F", "/PID", str(pid)], capture_output=True, **_NO_WINDOW)
            else:
                os.kill(pid, 15)
        except Exception:
            pass
    if st.get("pid"):
        st.update(exit_reason=st.get("exit_reason") or "stopped", ended=time.time())
        st.pop("alive", None)
        try:
            _keeper_save(st)
        except Exception:
            pass


# ─── Local MCP bridge (optional) ──────────────────────────────────────────────
# The MCP server on this PC that the cloud model reaches through the VM's forwarder. Its
# process is managed by a helper script found at run time, never hard-coded here: this file
# only runs `start|status|stop` on it. The helper owns the process it starts, so stop never
# touches a server started by hand or by another program, and nothing is killed by port.
LOCAL_MCP_CHECK_S = 60  # while a session is live, the keeper checks the local MCP at most this often
LOCAL_MCP_TIMEOUT_S = 15  # the helper waits up to 8 s for readiness; past this the call counts as failed
LOCAL_MCP_BACKOFF_S = (60, 300, 1800)  # the keeper's wait after 1, 2, 3+ failed starts in a row
LOCAL_MCP_CONFIG = "local_mcp_bridge.json"
KIT_SCRIPTS = os.path.join("models", "scripts")  # tools/model_kit.py puts them there


def local_mcp_retry_s(failures: int) -> int:
    """How long the keeper waits before its next automatic start: the normal cadence while it
    works, backing off 60 s -> 300 s -> 1800 s while it keeps failing."""
    if failures <= 0:
        return LOCAL_MCP_CHECK_S
    return LOCAL_MCP_BACKOFF_S[min(failures, len(LOCAL_MCP_BACKOFF_S)) - 1]
LOCAL_MCP_SKILL_SCRIPT = os.path.join("skills", "colab-gpu-llm-service", "scripts", "local_mcp.py")


def _install_dir() -> str:
    return os.path.dirname(os.path.dirname(os.path.abspath(__file__)))


def _in_kit(script: str) -> bool:
    """Whether script belongs to the copy an install carries, this one's or another's."""
    return os.path.isfile(os.path.join(os.path.dirname(os.path.dirname(script)), "KIT"))


def local_mcp_script_path(install_dir: str = None, env=None, home: str = None):
    """The helper script: the first existing of $COLAB_LOCAL_MCP_SCRIPT, the install's
    local_mcp_bridge.json "script", the config dir's %LOCALAPPDATA%/Colab-yoga/
    local_mcp_bridge.json "script" (colab_kernel.py writes it on export), the
    colab-gpu-llm-service skill under ~/.agents and ~/.claude, then the copy an install carries
    (models/). A clone of the user's own comes first: it may hold models of theirs. The copy of
    another install, whose path an export left in local_mcp_bridge.json, is not one. Relative
    paths count from the install dir. None when there is none."""
    install_dir = _install_dir() if install_dir is None else install_dir
    env = os.environ if env is None else env
    home = os.path.expanduser("~") if home is None else home
    candidates = [env.get("COLAB_LOCAL_MCP_SCRIPT") or ""]
    local_app_data = _local_app_data(env=env, home=home)
    config_dirs = []
    if env.get("COLAB_YOGA_DIR"):
        config_dirs.append(env["COLAB_YOGA_DIR"])
    config_dirs += [install_dir, os.path.join(local_app_data, "Colab-yoga")]
    for config_dir in config_dirs:
        try:
            with open(os.path.join(config_dir, LOCAL_MCP_CONFIG), "r", encoding="utf-8") as f:
                candidates.append(str(json.load(f).get("script") or ""))
        except Exception:
            pass
    candidates += [os.path.join(home, ".agents", LOCAL_MCP_SKILL_SCRIPT),
                   os.path.join(home, ".claude", LOCAL_MCP_SKILL_SCRIPT)]
    for cand in candidates:
        if cand:
            path = os.path.abspath(os.path.join(install_dir, cand))
            if os.path.isfile(path) and not _in_kit(path):
                return path
    own = os.path.join(os.path.abspath(install_dir), KIT_SCRIPTS, "local_mcp.py")
    return own if os.path.isfile(own) else None


def _local_mcp_python() -> str:
    """The bundled runtime's Python, else the interpreter in use."""
    install_dir = _install_dir()
    for cand in (
        os.path.join(install_dir, "runtime", "python.exe"),
        os.path.join(install_dir, "runtime", "bin", "python3"),
    ):
        if os.path.isfile(cand):
            return cand
    return sys.executable


def run_local_mcp(action: str):
    """The helper's `start`, `status` or `stop` (_run_helper). None when no helper is found."""
    script = local_mcp_script_path()
    if script is None:
        return None
    if action == "start" and sys.platform == "win32":
        import win_detached
        if win_detached.job_holds_children():
            return _start_helper_outside_job(script)
    return _run_helper(script, action)


def _run_helper(script: str, action: str) -> dict:
    """Run the helper and return its last JSON line. ok is false on a non-zero exit, a timeout,
    or unreadable output. Output goes to a temp file, not a pipe: a process the helper starts may
    inherit a pipe and keep it open, which would stall the read past the timeout."""
    cmd = [_local_mcp_python(), "-X", "utf8", script, action]
    with tempfile.TemporaryFile() as out:
        try:
            done = subprocess.run(cmd, stdin=subprocess.DEVNULL, stdout=out, stderr=subprocess.STDOUT,
                                  timeout=LOCAL_MCP_TIMEOUT_S, **_NO_WINDOW)
        except (OSError, subprocess.SubprocessError) as e:
            return {"ok": False, "error": f"helper did not finish ({type(e).__name__})"}
        out.seek(0)
        text = out.read().decode("utf-8", errors="replace")
    lines = [line for line in text.splitlines() if line.strip().startswith("{")]
    result = {}
    if lines:
        try:
            parsed = json.loads(lines[-1])
            if isinstance(parsed, dict):
                result = parsed
        except ValueError:
            pass
    result["ok"] = bool(result.get("ok")) and done.returncode == 0
    if not result["ok"] and not result.get("error"):
        result["error"] = (f"helper reported failure (exit {done.returncode})" if lines
                           else f"helper printed no status line (exit {done.returncode})")
    return result


def _start_helper_outside_job(script: str) -> dict:
    """The server the helper starts would end with this process's job, so the helper runs from a
    copy of this bridge outside it (mcp_relay), which leaves its answer in a file: a process
    started that way inherits no pipe of ours."""
    import win_detached
    fd, path = tempfile.mkstemp(prefix="colab-yoga-mcp-", suffix=".json")
    os.close(fd)
    os.remove(path)
    cmd = [_local_mcp_python(), "-X", "utf8", os.path.abspath(__file__), "mcp_relay", script, path]
    if not win_detached.spawn(cmd, cwd=_install_dir()):
        return {"ok": False, "error": "Windows refused to start the helper outside this process's job"}
    deadline = time.monotonic() + LOCAL_MCP_TIMEOUT_S + 3
    try:
        while time.monotonic() < deadline:
            try:
                with open(path, "r", encoding="utf-8") as f:
                    return json.load(f)
            except (FileNotFoundError, PermissionError):  # not there yet, or being moved into place
                time.sleep(0.1)
        return {"ok": False, "error": "helper did not finish (TimeoutExpired)"}
    finally:
        if os.path.isfile(path):
            os.remove(path)


def cmd_mcp_relay(script: str, result_file: str) -> None:
    result = _run_helper(script, "start")
    part = result_file + ".part"
    with open(part, "w", encoding="utf-8") as f:
        json.dump(result, f, ensure_ascii=False)
    os.replace(part, result_file)  # whole or not there: the caller polls for it


def local_mcp_healthy() -> bool:
    """Whether the local MCP on this PC answers for itself, by the question the console asks as well
    (probeMCP in console/backend.go). Anything else, an address on another machine too, is left to
    the helper, which knows more ways to find out."""
    import http.client
    from urllib.parse import urlsplit

    try:
        url = urlsplit(_setting("accessMcpURL") or "http://127.0.0.1:3426")
        if url.scheme != "http" or url.hostname not in ("127.0.0.1", "localhost", "::1"):
            return False
        conn = http.client.HTTPConnection(url.hostname, url.port, timeout=2)
        try:
            conn.request("GET", "/health")
            answer = conn.getresponse()
            body = json.loads(answer.read(4096)) if answer.status == 200 else {}
        finally:
            conn.close()
        return body.get("ok") is True and body.get("server") == "local_mcp"
    except (OSError, ValueError, AttributeError, http.client.HTTPException):
        return False


def ensure_local_mcp() -> dict:
    """{"state": "absent" | "running" | "started" | "failed", "error": str}. Safe to repeat: the
    helper decides whether anything has to start, and says whether this call started it."""
    res = run_local_mcp("start")
    if res is None:
        return {"state": "absent", "error": ""}
    if not res.get("ok"):
        return {"state": "failed", "error": str(res.get("error"))}
    return {"state": "started" if res.get("started") else "running", "error": ""}


def stop_local_mcp():
    """Called when the last session is released. The helper stops only what it owns."""
    return run_local_mcp("stop")


def stop_local_mcp_if_unused():
    """A second manager may still own a session; an unavailable account is not proof of idleness."""
    _, assignments, synced = _safe_sync_sessions(with_status=True)
    if not synced or assignments or _track_a_covers(None):
        return None
    return stop_local_mcp()


def _status_confirms_running(st) -> bool:
    """A start that returned is not proof that the server is up. Only the helper's own read-only
    status is: it confirms with running true, or with a pid that is alive."""
    if not isinstance(st, dict) or st.get("ok") is False or st.get("running") is False:
        return False
    if st.get("running") is True:
        return True
    try:
        return _pid_alive(int(st.get("pid") or 0))
    except (TypeError, ValueError):
        return False


def cmd_mcp_start() -> dict:
    """The console's manual fallback for the local MCP. It starts that server and nothing else:
    no GPU is woken or kept, so it works with no runtime running."""
    with contextlib.suppress(FileNotFoundError):
        os.remove(_mcp_off_mark())
    mcp = ensure_local_mcp()
    if mcp["state"] == "absent":
        return {"ok": False, "state": "absent",
                "error": f"没找到本机 MCP 桥脚本 local_mcp.py：请安装 colab-gpu-llm-service 的 scripts/local_mcp.py，或在安装目录的 {LOCAL_MCP_CONFIG} 里写明它的路径"}
    if mcp["state"] == "failed":
        return {"ok": False, "state": "failed", "error": mcp["error"]}
    status = run_local_mcp("status")  # the helper's read-only status is the proof, not the start
    if not _status_confirms_running(status):
        why = (status or {}).get("error") or "没有返回运行状态"
        return {"ok": False, "state": "failed", "error": f"启动命令已返回，但状态检查没确认服务在跑：{why}"}
    return {"ok": True, "state": mcp["state"], "error": ""}


def _mcp_off_mark() -> str:
    return os.path.join(_colab_yoga_config_dir(), "local_mcp_off")


def local_mcp_wanted() -> bool:
    """Whether a wake and the keeper start the local MCP by themselves: the cloud is set up to reach
    it, and the user has not stopped it since."""
    return local_mcp_tunnel_configured() and not os.path.exists(_mcp_off_mark())


def cmd_mcp_stop() -> dict:
    """Stop the local MCP, and keep it stopped until the user starts it again."""
    with open(_mcp_off_mark(), "w", encoding="ascii"):
        pass
    res = stop_local_mcp()
    if res is None:
        return {"ok": False, "state": "absent", "error": "没找到本机 MCP 桥脚本 local_mcp.py。"}
    return {"ok": bool(res.get("ok")), "state": "stopped" if res.get("ok") else "failed", "error": str(res.get("error") or "")}


def cmd_mcp_folder(folder: str) -> dict:
    """The folder the local MCP works in by default. It reads that as it starts, from its settings
    file, whose other keys (its token among them) stay: one that runs is started anew."""
    folder = os.path.abspath(folder)
    if not os.path.isdir(folder):
        return {"ok": False, "state": "failed", "error": f"没有这个文件夹：{folder}"}
    path = os.path.join(os.path.expanduser("~"), ".config", "colab-cli", "local-mcp.json")
    try:
        with open(path, "r", encoding="utf-8") as f:
            settings = json.load(f)
        if not isinstance(settings, dict):
            raise ValueError("not an object")
    except FileNotFoundError:
        settings = {}
    except (OSError, ValueError):
        return {"ok": False, "state": "failed", "error": f"读不了本机 MCP 的设置，没有改动它：{path}"}
    settings["cwd"] = folder
    os.makedirs(os.path.dirname(path), exist_ok=True)
    before = os.umask(0o077)  # it holds a token
    try:
        json_file.replace(path, settings, indent=2)
    finally:
        os.umask(before)
    if not local_mcp_healthy():
        return {"ok": True, "state": "saved", "error": ""}
    res = stop_local_mcp() or {}
    if not res.get("ok"):
        return {"ok": False, "state": "failed", "error": str(res.get("error") or "没能停下正在运行的那个")}
    return cmd_mcp_start()


# ─── Adding a model ───────────────────────────────────────────────────────────
# colab-gpu-llm-service owns the models and what it takes to boot one. Its add_model.py, next to
# the local MCP helper, looks at a Hugging Face link, registers a model and exports the runners;
# this file only runs it and hands its answer on.
ADD_MODEL_TIMEOUT_S = 180  # the headers of up to some twenty files over a slow line, then the export


def add_model_script_path():
    """add_model.py beside the local MCP helper; None when that project is not here, "" when it
    is but older than the script."""
    helper = local_mcp_script_path()
    if helper is None:
        return None
    path = os.path.join(os.path.dirname(helper), "add_model.py")
    return path if os.path.isfile(path) else ""


def _model_env(script: str) -> dict:
    """The environment for a script of colab-gpu-llm-service. An install is replaced whole by the next
    version, so what the user has of models and settings is kept in the config dir instead."""
    env = {**os.environ, "PYTHONUTF8": "1"}
    if _in_kit(script):
        kept = os.path.join(_colab_yoga_config_dir(), "models")
        os.makedirs(kept, exist_ok=True)
        env.setdefault("COLAB_USER_MODELS", os.path.join(kept, "user_models.json"))
        env.setdefault("COLAB_LLM_SECRETS", os.path.join(kept, "secrets.json"))
        env["PYTHONDONTWRITEBYTECODE"] = "1"
    return env


def _list_made_by() -> str:
    """The commit of the kit that made the model list; "" for a list that is the user's own."""
    try:
        with open(os.path.join(_colab_yoga_config_dir(), "models", "made_by"), "r", encoding="ascii") as f:
            return f.read().strip()
    except OSError:
        return ""


def _is_list(path: str) -> bool:
    try:
        with open(path, "r", encoding="utf-8") as f:
            return isinstance(json.load(f), dict)
    except ValueError:
        return False


def cmd_model_init() -> dict:
    """Make the model list where there is none, and again where an earlier version of this install
    made it. A list from the user's own colab-gpu-llm-service is theirs and stays; one that cannot
    be read is put aside. "state": made, current, own or absent."""
    helper = local_mcp_script_path()
    if helper is None:
        return {"ok": True, "state": "absent"}
    runners = resolve_runners_path()
    if not _in_kit(helper):
        return {"ok": True, "state": "own"}
    kit = os.path.dirname(os.path.dirname(helper))
    with open(os.path.join(kit, "KIT"), "r", encoding="ascii") as f:
        version = f.read().strip()
    env = _model_env(helper)
    stamp = os.path.join(_colab_yoga_config_dir(), "models", "made_by")
    made_by = _list_made_by()
    if os.path.isfile(runners):
        if not _is_list(runners):
            os.replace(runners, runners + ".broken")
        elif made_by in ("", version):
            return {"ok": True, "state": "current" if made_by else "own"}
    done = subprocess.run([_local_mcp_python(), "-X", "utf8", os.path.join(os.path.dirname(helper), "colab_kernel.py"),
                           "--runners-only", "--no-sync-magpie"], stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                          stderr=subprocess.STDOUT, timeout=ADD_MODEL_TIMEOUT_S, env=env, **_NO_WINDOW)
    if done.returncode != 0 or not os.path.isfile(resolve_runners_path()):
        tail = done.stdout.decode("utf-8", errors="replace").strip().splitlines()[-1:]
        return {"ok": False, "state": "failed", "error": "没能生成模型清单" + (f"：{tail[0][:200]}" if tail else "。")}
    with open(stamp, "w", encoding="ascii") as f:
        f.write(version)
    return {"ok": True, "state": "made"}


def cmd_model(*args) -> dict:
    """Run add_model.py with args and return the JSON object it ends with. "state" says why there
    is none to run: absent or outdated."""
    script = add_model_script_path()
    if script is None:
        return {"ok": False, "state": "absent",
                "error": "没找到 colab-gpu-llm-service。模型由它登记：先装好它，并运行一次 colab_kernel.py --all。"}
    if not script:
        return {"ok": False, "state": "outdated",
                "error": "本机的 colab-gpu-llm-service 版本太旧，还不能添加模型。在它的目录里运行 git pull 更新。"}
    if _in_kit(script) and not os.path.isfile(resolve_runners_path()):
        made = cmd_model_init()  # what the console does at its start: the list is known for ours from then on
        if not made["ok"]:
            return made
    if _in_kit(script) and os.path.isfile(resolve_runners_path()) and not _list_made_by():
        # An export from here would put this install's list in place of theirs.
        return {"ok": False, "state": "foreign",
                "error": "这份模型清单来自你自己的 colab-gpu-llm-service，但现在找不到它了，改动会覆盖掉你的清单。"
                         f"把它放回原处再试；不要这份清单了，就删掉 {resolve_runners_path()}，重开 Colab-yoga 会生成一份新的。"}
    env = _model_env(script)
    if not env.get("HF_TOKEN"):
        token = _setting("hfToken")
        if isinstance(token, str) and token.strip():
            env["HF_TOKEN"] = token.strip()
    try:
        done = subprocess.run([_local_mcp_python(), "-X", "utf8", script, *args], stdin=subprocess.DEVNULL,
                              stdout=subprocess.PIPE, stderr=subprocess.PIPE, timeout=ADD_MODEL_TIMEOUT_S,
                              env=env, **_NO_WINDOW)
    except subprocess.TimeoutExpired:
        return {"ok": False, "error": "等太久了没有结果，检查网络后再试一次。"}
    except OSError as e:
        return {"ok": False, "error": f"添加模型的脚本启动不了（{type(e).__name__}）。"}
    if done.returncode == 2 and not done.stdout.strip():  # argparse: a script from before this command
        return {"ok": False, "state": "outdated",
                "error": "本机的 colab-gpu-llm-service 版本太旧，还不会这一步。在它的目录里运行 git pull 更新。"}
    for line in reversed(done.stdout.decode("utf-8", errors="replace").splitlines()):
        if line.strip().startswith("{"):
            try:
                result = json.loads(line)
            except ValueError:
                break
            if isinstance(result, dict):
                result["ok"] = result.get("ok") is True and done.returncode == 0
                return result
    tail = done.stderr.decode("utf-8", errors="replace").strip().splitlines()[-1:]
    return {"ok": False, "error": "添加模型的脚本出错了" + (f"：{tail[0][:160]}" if tail else "。")}


def cmd_push_runners() -> dict:
    """Put this PC's model list on the running instance, whose copy dates from the wake. The
    server reads it at every load, so nothing is restarted. "state": sent, or idle without an
    instance."""
    path = resolve_runners_path()
    if not os.path.isfile(path):
        return {"ok": False, "error": "本机还没有模型清单。"}
    try:
        sessions, assignments, synced = _safe_sync_sessions(with_status=True)
        if not synced:
            return {"ok": False, "error": "现在查不到 Colab 实例。"}
        by_endpoint = {a.endpoint: a for a in assignments}
        live = _live_sessions(sessions, by_endpoint)
        if not live:
            return {"ok": True, "state": "idle"}
        session = live[0]
        proxy = by_endpoint[session.endpoint].runtime_proxy_info
        session.token, session.url, session.token_expires_at = proxy.token, proxy.url, proxy.expires_at()
        state.store.add(session)
        sha = _send_runners(_contents(session), path)
    except ValueError:
        return {"ok": False, "error": "模型清单不完整，重新导出后再试。"}
    except AuthUnavailableError:
        return {"ok": False, "error": "现在连不上 Google 账号。"}
    except Exception as e:
        return {"ok": False, "error": f"上传中断（{type(e).__name__}）。"}
    return {"ok": True, "state": "sent", "runners_sha": sha}


PROBE_TIMEOUT_S = 4


def cmd_probe(urls: list) -> dict:
    """GET each URL directly, never through a proxy: tailnet and loopback addresses are not
    reachable through one. The console probes them itself and asks here only when the environment
    names a proxy, which its own HTTP client cannot be told to pass by."""
    from concurrent.futures import ThreadPoolExecutor

    def get(url):
        with requests.Session() as http:
            http.trust_env = False
            try:
                r = http.get(url, timeout=PROBE_TIMEOUT_S)
            except requests.RequestException as e:
                return {"error": f"{type(e).__name__}: {_reason(e)}"}
            return {"status": r.status_code, "body": r.text}

    with ThreadPoolExecutor(max_workers=8) as pool:
        return {"ok": True, "results": list(pool.map(get, urls))}


def cmd_gateway() -> dict:
    """Where Colab's own port proxy has the running instance's server, and the pass for it, good
    for about an hour: what Colab's web page and VS Code extension reach a runtime's ports with.
    The answer holds the pass. It is for the console, not for a log."""
    from urllib.parse import urljoin

    from colab_cli.client import RuntimeProxyInfo

    try:
        sessions, assignments, synced = _safe_sync_sessions(with_status=True)
        if not synced:
            return {"ok": False, "error": "现在查不到 Colab 实例。"}
        if not assignments:
            return {"ok": False, "error": "没有实例。先唤醒并加载模型。"}
        live = _live_sessions(sessions, {a.endpoint for a in assignments})
        endpoint = live[0].endpoint if live else assignments[0].endpoint
        client = state.client
        found = client._issue_request(
            urljoin(client.colab_domain, "/tun/m/runtime-proxy-token"),
            params={"endpoint": endpoint, "port": str(SERVER_PORT)}, headers={"X-Colab-Tunnel": "Google"},
            schema=RuntimeProxyInfo)
    except AuthUnavailableError:
        return {"ok": False, "error": "现在连不上 Google 账号。"}
    except Exception as e:
        return {"ok": False, "error": _reason(e)}
    return {"ok": True, "url": found.url, "pass": found.token, "expires_in": found.token_expires_in_seconds}


def cmd_local_start() -> dict:
    """The process behind this PC's address of the model (local_address.py). Its answer holds the key
    to the console's door: for the console, not for a log."""
    import local_address

    def spawn(args: list) -> bool:
        py = _keeper_python()
        bundled = os.path.abspath(py).startswith(os.path.join(_install_dir(), "runtime") + os.sep)
        return _spawn_detached([py, *(["-s"] if bundled else []), "-X", "utf8", *args], cwd=_colab_yoga_config_dir())

    return local_address.start(_colab_yoga_config_dir(), _install_dir(), spawn)


def cmd_local_stop(wait_s: float) -> dict:
    import local_address
    return local_address.stop(_colab_yoga_config_dir(), wait_s)


def cmd_local_pipe() -> None:
    import local_address

    def write(line: str) -> None:
        sys.stdout.write(line)
        sys.stdout.flush()

    local_address.pipe(sys.stdin, write)


def cmd_agents(action: str, agent: str) -> dict:
    import agent_links
    if action == "look":
        return agent_links.look(_install_dir())
    if action == "refresh":
        return agent_links.refresh_magpie(_install_dir())
    return agent_links.change(_install_dir(), agent, action == "add")


def main(argv=None):
    parser = argparse.ArgumentParser(description="Colab-yoga Bridge")
    sub = parser.add_subparsers(dest="cmd", required=True)

    sub.add_parser("auth_status")
    sub.add_parser("auth_url")
    sub.add_parser("auth_logout")

    p_code = sub.add_parser("auth_code")
    p_code.add_argument("code", type=str)

    p_wake = sub.add_parser("wake")
    p_wake.add_argument("--gpu", type=str.upper, choices=GPU_TYPES, default="G4")
    p_wake.add_argument("--expect-endpoint", help="Deploy only to this runtime; an empty value requires no assignment")
    p_wake.add_argument(
        "--server-py",
        type=str,
        default=None,
        help="Path to local colab_yoga_server.py (defaults to ../server/colab_yoga_server.py)",
    )
    p_wake.add_argument(
        "--app-py",
        type=str,
        default="",
        help="Legacy argument; ignored in Colab-yoga",
    )
    p_wake.add_argument(
        "--grab",
        action="store_true",
        help="While Colab has no machine of this type, ask again every few seconds until it has",
    )
    p_wake.add_argument(
        "--load",
        metavar="SLUG",
        default="",
        help="Model (its slug in the runners file) a new instance loads by itself once the server is up; "
             "ignored for an instance that was already there",
    )

    for name, what in (("grab_start", "Keep asking for a GPU in the background"),
                       ("wake_start", "Wake or redeploy once in the background"),
                       ("grab_run", "Run the background worker")):
        p_grab = sub.add_parser(name, help=what)
        p_grab.add_argument("--gpu", type=str.upper, choices=GPU_TYPES, default="G4")
        p_grab.add_argument("--load", metavar="SLUG", default="", help="As wake's")
        if name != "grab_start":
            p_grab.add_argument("--expect-endpoint", required=name == "wake_start", help="As wake's")
        if name == "grab_run":
            p_grab.add_argument("--id", required=True)
    sub.add_parser("grab_stop", help="Have it stop; a machine that comes at the last moment goes back")
    sub.add_parser("grab_status")

    sub.add_parser("stop_all")
    sub.add_parser("discover_url")
    sub.add_parser("keeper")
    sub.add_parser("keeper_start")
    sub.add_parser("mcp_start")
    p_relay = sub.add_parser("mcp_relay")  # internal: run_local_mcp's start, outside the caller's job
    p_relay.add_argument("script", type=str)
    p_relay.add_argument("result_file", type=str)
    p_probe = sub.add_parser("probe")
    p_probe.add_argument("urls", nargs="+", type=str)
    sub.add_parser("mcp_stop")
    p_folder = sub.add_parser("mcp_folder", help="Set the folder the local MCP works in")
    p_folder.add_argument("folder", nargs="?")
    p_folder.add_argument("--hex", help="The folder as the hex of its UTF-8, for a caller that starts this through a shell")
    sub.add_parser("model_inspect", help="What a Hugging Face link offers and what fits the GPU").add_argument("link")
    p_add = sub.add_parser("model_add", help="Register a model from a Hugging Face link and export the model list")
    p_add.add_argument("link")
    p_add.add_argument("--choice", default="", help="A choice id from model_inspect; default: the recommended one")
    sub.add_parser("model_remove", help="Take a model off the list").add_argument("slug")
    sub.add_parser("model_restore", help="Put back a removed one that came with colab-gpu-llm-service").add_argument("slug")
    sub.add_parser("model_init", help="Make the model list from the copy of colab-gpu-llm-service an install carries, if it has none")
    sub.add_parser("model_list", help="The removed models that model_restore can put back")
    p_keep = sub.add_parser("keep", help="How long the machine is kept: until idle, until a time, or until released")
    p_keep.add_argument("mode", choices=["idle", "until", "hold"])
    p_keep.add_argument("--endpoint", default="", help="The machine (auth_status, sessions[].endpoint); without it, the next one")
    p_keep.add_argument("--minutes", type=int, default=None, help="idle: 15, 30 or 60 minutes without use")
    p_keep.add_argument("--until", type=float, default=None, help="until: a Unix time")
    p_keep.add_argument("--cap", type=float, default=None, help="hold: remind after this many more CU (never releases)")
    p_credits = sub.add_parser("credits", help="Say when the compute units on the account arrived, so their expiry is known")
    p_credits.add_argument("--lot", action="append", required=True, metavar="YYYY-MM-DD=CU",
                           help="One arrival; repeat for every one since the oldest named")
    sub.add_parser("keeper_guard", help="Start the keeper if it died (the scheduled task's job)")
    sub.add_parser("gateway", help="The running instance's server through Colab's port proxy (for the console; prints a secret)")
    sub.add_parser("local_start", help="Have this PC's address of the model answer (for the console; prints a secret)")
    sub.add_parser("local_stop", help="End the process behind that address").add_argument("--wait", type=float, default=0)
    sub.add_parser("local_pipe", help="Requests to that process, a line each, for a console behind a proxy")
    p_agents = sub.add_parser("agents", help="What the agents on this PC have of Colab-yoga, and adding or removing it")
    p_agents.add_argument("action", choices=("look", "add", "remove", "refresh"))
    p_agents.add_argument("agent", nargs="?", choices=("magpie", "claude", "codex"))
    sub.add_parser("push_runners", help="Send this PC's model list to the running instance")

    args = parser.parse_args(argv)
    if args.cmd == "agents" and args.action in ("add", "remove") and not args.agent:
        parser.error("agents add and remove need an agent")
    if args.cmd == "mcp_folder" and not (args.folder or args.hex):
        parser.error("mcp_folder needs a folder")
    if args.cmd == "auth_status":
        cmd_auth_status()
    elif args.cmd == "auth_url":
        cmd_auth_url()
    elif args.cmd == "auth_logout":
        cmd_auth_logout()
    elif args.cmd == "auth_code":
        cmd_auth_code(args.code)
    elif args.cmd == "wake":
        # Only wake reports failure through its exit code; the JSON commands always exit 0
        # and carry ok/error in their output, which is what the console parses.
        kw = {"server_py_path": args.server_py, "app_py_path": args.app_py, "load": args.load.strip()}
        if args.expect_endpoint is not None:
            kw["expect_endpoint"] = args.expect_endpoint
        if grab_status()["alive"]:
            print("WAKE_ERROR: 正在后台抢机器或部署，请先等它结束。", flush=True)
            return 1
        if args.grab:
            kw["grab"] = threading.Event()
            sys.stdout = _Unheard(sys.stdout, kw["grab"])
        return 0 if cmd_wake(args.gpu, **kw) else 1
    elif args.cmd == "grab_start":
        print(json.dumps(cmd_grab_start(args.gpu, args.load.strip()), ensure_ascii=False), flush=True)
    elif args.cmd == "wake_start":
        print(json.dumps(cmd_grab_start(args.gpu, args.load.strip(), expect_endpoint=args.expect_endpoint), ensure_ascii=False), flush=True)
    elif args.cmd == "grab_run":
        return cmd_grab_run(args.gpu, args.id, args.load.strip(), expect_endpoint=args.expect_endpoint)
    elif args.cmd == "grab_stop":
        print(json.dumps(cmd_grab_stop(), ensure_ascii=False), flush=True)
    elif args.cmd == "grab_status":
        print(json.dumps(grab_status(), ensure_ascii=False), flush=True)
    elif args.cmd == "stop_all":
        cmd_stop_all()
    elif args.cmd == "discover_url":
        cmd_discover_url()
    elif args.cmd == "keeper":
        cmd_keeper()
    elif args.cmd == "keeper_start":
        print(json.dumps(cmd_keeper_start()), flush=True)
    elif args.cmd == "mcp_relay":
        cmd_mcp_relay(args.script, args.result_file)
    elif args.cmd == "probe":
        print(json.dumps(cmd_probe(args.urls), ensure_ascii=False), flush=True)
    elif args.cmd == "mcp_start":
        print(json.dumps(cmd_mcp_start(), ensure_ascii=False), flush=True)
    elif args.cmd == "mcp_stop":
        print(json.dumps(cmd_mcp_stop(), ensure_ascii=False), flush=True)
    elif args.cmd == "mcp_folder":
        print(json.dumps(cmd_mcp_folder(bytes.fromhex(args.hex).decode("utf-8") if args.hex else args.folder), ensure_ascii=False), flush=True)
    elif args.cmd == "model_inspect":
        print(json.dumps(cmd_model("inspect", "--", args.link), ensure_ascii=False), flush=True)
    elif args.cmd == "model_add":
        print(json.dumps(cmd_model("add", "--choice=" + args.choice, "--", args.link), ensure_ascii=False), flush=True)
    elif args.cmd == "model_remove":
        print(json.dumps(cmd_model("remove", "--", args.slug), ensure_ascii=False), flush=True)
    elif args.cmd == "model_restore":
        print(json.dumps(cmd_model("restore", "--", args.slug), ensure_ascii=False), flush=True)
    elif args.cmd == "model_init":
        print(json.dumps(cmd_model_init(), ensure_ascii=False), flush=True)
    elif args.cmd == "model_list":
        print(json.dumps(cmd_model("list"), ensure_ascii=False), flush=True)
    elif args.cmd == "keep":
        print(json.dumps(cmd_keep(args.mode, args.endpoint, args.minutes, args.until, args.cap), ensure_ascii=False), flush=True)
    elif args.cmd == "credits":
        print(json.dumps(cmd_credits(args.lot), ensure_ascii=False), flush=True)
    elif args.cmd == "keeper_guard":
        print(json.dumps({"ok": True, "keeper": ensure_keeper()}), flush=True)
    elif args.cmd == "gateway":
        print(json.dumps(cmd_gateway(), ensure_ascii=False), flush=True)
    elif args.cmd == "local_start":
        print(json.dumps(cmd_local_start(), ensure_ascii=False), flush=True)
    elif args.cmd == "local_stop":
        print(json.dumps(cmd_local_stop(args.wait)), flush=True)
    elif args.cmd == "local_pipe":
        cmd_local_pipe()
    elif args.cmd == "agents":
        print(json.dumps(cmd_agents(args.action, args.agent), ensure_ascii=False), flush=True)
    elif args.cmd == "push_runners":
        print(json.dumps(cmd_push_runners(), ensure_ascii=False), flush=True)


def run_cli(argv=None):
    code = 0
    try:
        code = main(argv) or 0
    finally:
        for stream in (sys.stdout, sys.stderr):
            try:
                if stream is not None:
                    stream.flush()
            except Exception:
                pass
        os._exit(code)


if __name__ == "__main__":
    run_cli()
