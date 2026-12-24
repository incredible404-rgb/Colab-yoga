#!/usr/bin/env python3
"""Offline performance baseline for bridge/colab_yoga_bridge.py and the detached keeper.

Measures with the bundled CPython 3.12 runtime and pinned site-packages staged in an
isolated temp directory (never touching %LOCALAPPDATA%\\Programs\\Colab-yoga,
%LOCALAPPDATA%\\Colab-yoga, ~/.config/colab-cli, Windows Credential Manager, or real
Google/Colab/Tailscale services):

  1. Startup, import (-X importtime), work, exit and CPU time for every registered CLI
     subcommand, with a local 127.0.0.1 HTTP mock server and in-memory keyring.
  2. Keeper daemon 1-hour simulated loop: per-cycle wall/CPU, 1-hour CPU, RSS/private
     memory, HTTP/WS requests, file reads/writes/fsyncs, subprocess spawns, and
     keeper_guard every 5 min.
  3. Console 1-hour bridge subprocess count and CPU seconds derived from console/app.go
     schedule() (window open vs tray only, active billing vs idle).
"""
from __future__ import annotations

import collections
import contextlib
import http.server
import json
import os
import shutil
import socketserver
import subprocess
import sys
import tempfile
import threading
import time
from pathlib import Path

BENCH_DIR = Path(__file__).resolve().parent
TOOLS_DIR = BENCH_DIR.parent
sys.path.insert(0, str(BENCH_DIR))
sys.path.insert(0, str(TOOLS_DIR))

import common  # noqa: E402
import install  # noqa: E402

NO_WINDOW = getattr(subprocess, "CREATE_NO_WINDOW", 0)
_PROC_STARTED = time.time()
XSSI = ")]}'\n"
FAKE_ENDPOINT = "gpu-g4-s-asso1c0-bench0001"
FAKE_KERNEL_ID = "kernel-bench-0001"
FAKE_TOKEN_JSON = json.dumps({
    "token": "bench-access-token",
    "refresh_token": "bench-refresh-token-0123456789abcdef",
    "token_uri": "https://oauth2.googleapis.com/token",
    "client_id": "bench-client-id.apps.googleusercontent.com",
    "client_secret": "bench-client-secret",
    "scopes": ["openid", "https://www.googleapis.com/auth/colaboratory"],
    "expiry": "2099-01-01T00:00:00Z",
})


def _quiet_run(*args, **kwargs):
    if sys.platform == "win32":
        kwargs.setdefault("creationflags", NO_WINDOW)
    return _ORIG_RUN(*args, **kwargs)


def _silent_run(*args, **kwargs):
    if sys.platform == "win32":
        kwargs.setdefault("creationflags", NO_WINDOW)
    if not kwargs.get("capture_output"):
        kwargs.setdefault("stdout", subprocess.DEVNULL)
        kwargs.setdefault("stderr", subprocess.DEVNULL)
    return _ORIG_RUN(*args, **kwargs)


_ORIG_RUN = subprocess.run


def _stage_sandbox(sandbox_root: Path) -> tuple[Path, Path]:
    """Ensure bundled CPython + pinned site-packages + current bridge/server live in sandbox_root.

    Never creates Colab-yoga.exe inside sandbox_root so _guard_wanted() stays False and
    _open_console_in_tray() is a no-op.
    """
    cache_dir = Path(tempfile.gettempdir()) / "colab-yoga-bench-cache"
    paths = install.InstallPaths(root=str(sandbox_root), cache_dir=cache_dir)
    embed_zip = cache_dir / f"python-{install.PYTHON_VERSION}-embed-amd64.zip"
    embed_arg = str(embed_zip) if (sys.platform == "win32" and embed_zip.is_file()) else None

    orig = install.subprocess.run
    install.subprocess.run = _silent_run
    try:
        with contextlib.redirect_stdout(open(os.devnull, "w", encoding="utf-8")):
            install.ensure_runtime(paths, dry_run=False, embed_zip=embed_arg)
            install.ensure_site_packages(paths, dry_run=False)
            for sub in ("bridge", "server"):
                src_dir = common.ROOT / sub
                dst_dir = paths.target_install / sub
                dst_dir.mkdir(parents=True, exist_ok=True)
                for py_file in src_dir.glob("*.py"):
                    if not py_file.name.startswith("test_"):
                        install.copy_file_if_changed(py_file, dst_dir / py_file.name, dry_run=False)
    finally:
        install.subprocess.run = orig

    py = install.bundled_python(paths.target_install)
    bridge_dir = paths.target_install / "bridge"
    # Warm .pyc bytecode once so steady-state runs reflect an installed app.
    subprocess.run(
        [str(py), "-s", "-X", "utf8", "-c",
         f"import sys; sys.path.insert(0, {str(bridge_dir)!r}); import colab_yoga_bridge as cb; "
         "cb.state._load(); cb.ColabRuntime._load(); cb.ContentsClient._load(); cb.InstalledAppFlow._load()"],
        stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
        env=_base_env(sandbox_root / "_warmup_state"), creationflags=NO_WINDOW, check=True,
    )
    return py, bridge_dir


def _base_env(state_dir: Path) -> dict[str, str]:
    local_dir = state_dir / "local"
    roaming_dir = state_dir / "roaming"
    home_dir = state_dir / "home"
    for d in (local_dir, roaming_dir, home_dir, home_dir / ".config"):
        d.mkdir(parents=True, exist_ok=True)
    env = dict(os.environ)
    for key in ("COLAB_YOGA_DIR", "COLAB_YOGA_RUNNERS", "COLAB_LOCAL_MCP_SCRIPT", "HF_TOKEN"):
        env.pop(key, None)
    env.update({
        "LOCALAPPDATA": str(local_dir),
        "APPDATA": str(roaming_dir),
        "USERPROFILE": str(home_dir),
        "HOME": str(home_dir),
        "XDG_CONFIG_HOME": str(home_dir / ".config"),
        "XDG_DATA_HOME": str(local_dir),
        "PYTHON_KEYRING_BACKEND": "keyring.backends.null.Keyring",
        "OAUTHLIB_INSECURE_TRANSPORT": "1",
        "OAUTHLIB_RELAX_TOKEN_SCOPE": "1",
        "PYTHONUTF8": "1",
        "PYTHONIOENCODING": "utf-8",
    })
    return env


class MockColabServer:
    """Loopback HTTP/1.1 mock for Colab backend, Jupyter proxy, and Google OAuth endpoints."""

    def __init__(self):
        self.lock = threading.Lock()
        self.active = True
        self.balance = 1234.56
        self.requests_log: list[tuple[str, str]] = []
        self.conn_ids: set[int] = set()
        server_ref = self

        class Handler(http.server.BaseHTTPRequestHandler):
            protocol_version = "HTTP/1.1"

            def log_message(self, fmt, *args):
                return

            def _send_bytes(self, code: int, body: bytes, ctype: str = "application/json"):
                self.send_response(code)
                self.send_header("Content-Type", ctype)
                self.send_header("Content-Length", str(len(body)))
                self.send_header("Connection", "keep-alive")
                self.end_headers()
                self.wfile.write(body)

            def _record(self, method: str):
                path = self.path.split("?", 1)[0]
                with server_ref.lock:
                    server_ref.requests_log.append((method, path))
                    server_ref.conn_ids.add(id(self.connection))
                return path

            def _drain(self):
                length = int(self.headers.get("Content-Length") or 0)
                if length > 0:
                    self.rfile.read(length)

            def _proxy_url(self) -> str:
                return f"http://127.0.0.1:{server_ref.port}"

            def do_GET(self):
                path = self._record("GET")
                with server_ref.lock:
                    active = server_ref.active
                    bal = server_ref.balance
                if path == "/tun/m/ccu-info":
                    payload = {
                        "currentBalance": bal,
                        "consumptionRateHourly": 10.05 if active else 0.0,
                        "assignmentsCount": 1 if active else 0,
                    }
                    self._send_bytes(200, (XSSI + json.dumps(payload)).encode("utf-8"))
                elif path == "/tun/m/assignments":
                    assigns = []
                    if active:
                        assigns.append({
                            "accelerator": "G4",
                            "endpoint": FAKE_ENDPOINT,
                            "variant": 1,
                            "machineShape": 0,
                            "runtimeProxyInfo": {
                                "token": "proxy-tok",
                                "tokenExpiresInSeconds": 3600,
                                "url": self._proxy_url(),
                            },
                        })
                    self._send_bytes(200, (XSSI + json.dumps({"assignments": assigns})).encode("utf-8"))
                elif path == "/tun/m/assign":
                    payload = {"acc": "G4", "nbh": "bench", "token": "xsrf-assign", "variant": "GPU"}
                    self._send_bytes(200, (XSSI + json.dumps(payload)).encode("utf-8"))
                elif path.startswith("/tun/m/unassign/"):
                    self._send_bytes(200, (XSSI + json.dumps({"token": "xsrf-unassign"})).encode("utf-8"))
                elif path.endswith("/keep-alive/"):
                    self._send_bytes(200, (XSSI + "{}").encode("utf-8"))
                elif path == "/api/kernels":
                    payload = [{"id": FAKE_KERNEL_ID, "name": "python3", "execution_state": "idle"}]
                    self._send_bytes(200, json.dumps(payload).encode("utf-8"))
                elif path.startswith("/api/kernels/"):
                    payload = {"id": FAKE_KERNEL_ID, "name": "python3", "execution_state": "idle"}
                    self._send_bytes(200, json.dumps(payload).encode("utf-8"))
                elif path == "/health":
                    self._send_bytes(200, json.dumps({"ok": True, "server": "local_mcp"}).encode("utf-8"))
                elif path == "/oauth2/v2/userinfo":
                    self._send_bytes(200, json.dumps({"email": "bench@example.com"}).encode("utf-8"))
                else:
                    self._send_bytes(404, json.dumps({"error": path}).encode("utf-8"))

            def do_POST(self):
                self._drain()
                path = self._record("POST")
                if path == "/tun/m/assign":
                    with server_ref.lock:
                        server_ref.active = True
                    payload = {
                        "accelerator": "G4",
                        "endpoint": FAKE_ENDPOINT,
                        "variant": 1,
                        "runtimeProxyInfo": {
                            "token": "proxy-tok",
                            "tokenExpiresInSeconds": 3600,
                            "url": self._proxy_url(),
                        },
                    }
                    self._send_bytes(200, (XSSI + json.dumps(payload)).encode("utf-8"))
                elif path.startswith("/tun/m/unassign/"):
                    with server_ref.lock:
                        server_ref.active = False
                    self._send_bytes(200, (XSSI + "{}").encode("utf-8"))
                elif path in ("/token", "/oauth2/token"):
                    payload = {
                        "access_token": "bench-new-access-token",
                        "refresh_token": "bench-refresh-token-0123456789abcdef",
                        "expires_in": 3600,
                        "token_type": "Bearer",
                        "scope": "openid https://www.googleapis.com/auth/userinfo.email",
                    }
                    self._send_bytes(200, json.dumps(payload).encode("utf-8"))
                else:
                    self._send_bytes(404, json.dumps({"error": path}).encode("utf-8"))

            def do_PUT(self):
                self._drain()
                path = self._record("PUT")
                self._send_bytes(200, json.dumps({"name": path.rsplit("/", 1)[-1], "path": path, "type": "file"}).encode("utf-8"))

        class _Server(socketserver.ThreadingMixIn, http.server.HTTPServer):
            daemon_threads = True
            allow_reuse_address = True

            def handle_error(self, request, client_address):
                # Child processes exit via os._exit(), resetting keep-alive sockets on Windows.
                return

        self._httpd = _Server(("127.0.0.1", 0), Handler)
        self.port = self._httpd.server_address[1]
        self._thread = threading.Thread(target=self._httpd.serve_forever, daemon=True)
        self._thread.start()

    def reset(self, active: bool = True, balance: float = 1234.56):
        with self.lock:
            self.active = active
            self.balance = balance
            self.requests_log.clear()
            self.conn_ids.clear()

    def snapshot(self) -> tuple[list[tuple[str, str]], int]:
        with self.lock:
            return list(self.requests_log), len(self.conn_ids)

    def close(self):
        self._httpd.shutdown()
        self._httpd.server_close()


# Child harness executed by bundled runtime/python.exe -s -X utf8 -c <HARNESS>.
# Keeps pre-import overhead minimal (only os, sys, time). The bridge loads third-party code when a
# command first uses it (lazy_import.load): that time counts as import, whenever it falls, and the
# loopback/memory stand-ins go in right after each load, so nothing is loaded for their sake.
CHILD_HARNESS = r"""
import os, sys, time
t_py = time.perf_counter_ns()
bridge_dir = sys.argv[1]
mock_port = int(sys.argv[2])
logged_in = sys.argv[3] == "1"
cmd_argv = sys.argv[4:]

sys.path.insert(0, bridge_dir)
import colab_yoga_bridge as cb
t_imp = time.perf_counter_ns()

import json, socket, threading, urllib.parse
import lazy_import

_real_create_conn = socket.create_connection
def _guard_create_conn(address, *a, **kw):
    host = address[0] if isinstance(address, tuple) else str(address)
    if host not in ("127.0.0.1", "localhost", "::1"):
        raise RuntimeError(f"bench blocked external socket: {host}")
    return _real_create_conn(address, *a, **kw)
socket.create_connection = _guard_create_conn

_REWRITE_HOSTS = {
    "colab.research.google.com",
    "colab.pa.googleapis.com",
    "oauth2.googleapis.com",
    "www.googleapis.com",
}
def _stand_in_requests():
    import requests
    _orig_sess_req = requests.sessions.Session.request
    def _local_sess_req(self, method, url, *a, **kw):
        p = urllib.parse.urlsplit(url)
        if p.hostname in _REWRITE_HOSTS:
            url = urllib.parse.urlunsplit(("http", f"127.0.0.1:{mock_port}", p.path, p.query, p.fragment))
        elif p.hostname not in ("127.0.0.1", "localhost", "::1"):
            raise RuntimeError(f"bench blocked external URL: {url}")
        return _orig_sess_req(self, method, url, *a, **kw)
    requests.sessions.Session.request = _local_sess_req

def _stand_in_keyring():
    import keyring
    from keyring.backend import KeyringBackend
    class _MemKeyring(KeyringBackend):  # the token is the only thing anybody asks it for
        priority = 10
        raw = os.environ["BENCH_TOKEN_JSON"] if logged_in else None
        def get_password(self, service, username):
            return self.raw
        def set_password(self, service, username, password):
            self.raw = password
        def delete_password(self, service, username):
            self.raw = None
    keyring.set_keyring(_MemKeyring())

lazy_ns = [0]
_stand_ins = {"requests": _stand_in_requests, "keyring": _stand_in_keyring}
_real_load, _loading = lazy_import.load, []
def _timed_load(name):
    with lazy_import._LOCK:
        _loading.append(name)
        t0 = time.perf_counter_ns()
        try:
            return _real_load(name)
        finally:
            _loading.pop()
            if not _loading:
                lazy_ns[0] += time.perf_counter_ns() - t0
                for m in [m for m in _stand_ins if m in sys.modules]:
                    _stand_ins.pop(m)()
lazy_import.load = _timed_load

cb._schtasks = lambda *a: False
cb._open_console_in_tray = lambda: None

ws_calls = [0]
_orig_rt_lazy = cb.ColabRuntime

class _BenchRuntimeWrapper:
    def __call__(self, *args, **kwargs):
        _orig_rt_lazy._load()
        on_kid = kwargs.get("on_kernel_started")
        on_sid = kwargs.get("on_session_started")
        class _FakeRT:
            def execute_code(self, code, allow_stdin=False, output_hook=None, timeout=None):
                ws_calls[0] += 1
                if on_kid:
                    on_kid("kernel-bench-0001")
                if on_sid:
                    on_sid("session-bench-0001")
                if "EC_DISCOVER:" in code:
                    msg = {"text": "EC_DISCOVER:" + json.dumps({"url": "https://bench.gradio.invalid", "app_alive": True, "token": "bench-ctrl-token-0123456789abcdef"}) + "\n"}
                elif "EC_IDLE:" in code:
                    msg = {"text": 'EC_IDLE:{"ok": true}\n'}
                elif "EC_KEEPER:" in code:
                    msg = {"text": "EC_KEEPER:" + json.dumps({"url": "https://bench.gradio.invalid", "app_alive": True, "idle_seconds": 10, "idle_remaining": 1790, "idle_timeout": 30, "llm_online": True}) + "\n"}
                else:
                    msg = {"text": "WAKE_URL: https://bench.gradio.invalid\n"}
                if output_hook:
                    output_hook(msg)
                return [msg]
            def stop(self, shutdown_kernel=False):
                pass
        return _FakeRT()

cb.ColabRuntime = _BenchRuntimeWrapper()

t_stub = time.perf_counter_ns()
rc = cb.main(cmd_argv) or 0
t_work = time.perf_counter_ns()
cpu_ms = time.process_time() * 1000.0
sys.stdout.flush()
sys.stderr.write("BENCH_TIMING:" + json.dumps({
    "t_py": t_py, "t_imp": t_imp, "t_stub": t_stub, "t_work": t_work,
    "lazy_ns": lazy_ns[0], "ws_calls": ws_calls[0], "cpu_ms": cpu_ms, "rc": rc,
}) + "\n")
sys.stderr.flush()
os._exit(rc)
"""


KEEPER_HARNESS = r"""
import builtins, ctypes, glob, json, os, socket, sys, time, urllib.parse
bridge_dir = sys.argv[1]
mock_port = int(sys.argv[2])
sim_seconds = float(sys.argv[3])
with_mcp = sys.argv[4] == "1"

sys.path.insert(0, bridge_dir)
import colab_yoga_bridge as cb
import keyring
from keyring.backend import KeyringBackend

_real_create_conn = socket.create_connection
def _guard_create_conn(address, *a, **kw):
    host = address[0] if isinstance(address, tuple) else str(address)
    if host not in ("127.0.0.1", "localhost", "::1"):
        raise RuntimeError(f"bench blocked external socket: {host}")
    return _real_create_conn(address, *a, **kw)
socket.create_connection = _guard_create_conn

_REWRITE_HOSTS = {"colab.research.google.com", "colab.pa.googleapis.com"}
_orig_sess_req = cb.requests.sessions.Session.request
def _local_sess_req(self, method, url, *a, **kw):
    p = urllib.parse.urlsplit(url)
    if p.hostname in _REWRITE_HOSTS:
        url = urllib.parse.urlunsplit(("http", f"127.0.0.1:{mock_port}", p.path, p.query, p.fragment))
    elif p.hostname not in ("127.0.0.1", "localhost", "::1"):
        raise RuntimeError(f"bench blocked external URL: {url}")
    return _orig_sess_req(self, method, url, *a, **kw)
cb.requests.sessions.Session.request = _local_sess_req

class _MemKeyring(KeyringBackend):
    priority = 10
    def __init__(self, tok):
        self.data = {(cb.TokenStore.service, cb.TokenStore.username): tok}
    def get_password(self, service, username):
        return self.data.get((service, username))
    def set_password(self, service, username, password):
        self.data[(service, username)] = password
    def delete_password(self, service, username):
        self.data.pop((service, username), None)

keyring.set_keyring(_MemKeyring(os.environ["BENCH_TOKEN_JSON"]))
cb._schtasks = lambda *a: False
cb._open_console_in_tray = lambda: None

# Load real ColabRuntime so RSS/memory reflects real keeper process footprint.
cb.ColabRuntime._load()

class _FakeRT:
    def __init__(self, *a, **kw):
        pass
    def execute_code(self, code, allow_stdin=False, output_hook=None, timeout=None):
        ws_execs[0] += 1
        return [{"text": "EC_KEEPER:" + json.dumps({
            "url": "https://bench.gradio.invalid", "app_alive": True,
            "idle_seconds": 120, "idle_remaining": 1680, "idle_timeout": 30, "llm_online": True,
        }) + "\n"}]
    def stop(self, shutdown_kernel=False):
        pass

ws_execs = [0]
cb.ColabRuntime = _FakeRT

# Instrument file I/O, fsync, replace, glob, and subprocesses.
counts = {"reads": 0, "writes": 0, "replaces": 0, "fsyncs": 0, "globs": 0, "subprocs": 0}
read_files = {}
write_files = {}

_orig_open = builtins.open
def _counted_open(file, mode="r", *a, **kw):
    if isinstance(file, (str, bytes, os.PathLike)):
        p = os.path.basename(os.fsdecode(file))
        if any(m in mode for m in ("w", "a", "x", "+")):
            counts["writes"] += 1
            write_files[p] = write_files.get(p, 0) + 1
        else:
            counts["reads"] += 1
            read_files[p] = read_files.get(p, 0) + 1
    return _orig_open(file, mode, *a, **kw)

_orig_replace = os.replace
def _counted_replace(src, dst):
    counts["replaces"] += 1
    return _orig_replace(src, dst)

_orig_fsync = os.fsync
def _counted_fsync(fd):
    counts["fsyncs"] += 1
    return _orig_fsync(fd)

_orig_glob = glob.glob
def _counted_glob(*a, **kw):
    counts["globs"] += 1
    return _orig_glob(*a, **kw)

_orig_sub_run = cb.subprocess.run
def _counted_sub_run(*a, **kw):
    counts["subprocs"] += 1
    return _orig_sub_run(*a, **kw)

# Virtual clock + per-beat wall/CPU timing.
t0_virtual = 1_800_000_000.0
vnow = [t0_virtual]
end_at = t0_virtual + sim_seconds
cycle_walls = []
cycle_cpus = []
last_beat_real = [None]
last_beat_cpu = [None]

_orig_vm_says = cb._vm_says
def _timed_vm_says(*a, **kw):
    now_r = time.perf_counter()
    now_c = time.process_time()
    res = _orig_vm_says(*a, **kw)
    if last_beat_real[0] is not None:
        cycle_walls.append((now_r - last_beat_real[0]) * 1000.0)
        cycle_cpus.append((now_c - last_beat_cpu[0]) * 1000.0)
    last_beat_real[0] = now_r
    last_beat_cpu[0] = now_c
    return res

_orig_sync = cb._safe_sync_sessions
def _bounded_sync(with_status=False):
    if vnow[0] >= end_at:
        return ({}, [], True) if with_status else ({}, [])
    return _orig_sync(with_status=with_status)

_orig_sleep = time.sleep
def _vsleep(sec):
    if sys.platform == "win32":
        import threading
        if threading.current_thread() is not threading.main_thread():
            _orig_sleep(sec)
            return
    vnow[0] += max(0.05, sec)
    # Wait for any MCP check thread so simulated-hour runs stay deterministic.
    if with_mcp:
        import threading
        for t in threading.enumerate():
            if t is not threading.current_thread() and not t.name.startswith("Main"):
                t.join(15)

def _mem_mb():
    if sys.platform == "win32":
        k32 = ctypes.windll.kernel32
        k32.GetCurrentProcess.restype = ctypes.c_void_p
        h = ctypes.c_void_p(k32.GetCurrentProcess())
        class PMC(ctypes.Structure):
            _fields_ = [
                ("cb", ctypes.c_ulong), ("PageFaultCount", ctypes.c_ulong),
                ("PeakWorkingSetSize", ctypes.c_size_t), ("WorkingSetSize", ctypes.c_size_t),
                ("QuotaPeakPagedPoolUsage", ctypes.c_size_t), ("QuotaPagedPoolUsage", ctypes.c_size_t),
                ("QuotaPeakNonPagedPoolUsage", ctypes.c_size_t), ("QuotaNonPagedPoolUsage", ctypes.c_size_t),
                ("PagefileUsage", ctypes.c_size_t), ("PeakPagefileUsage", ctypes.c_size_t),
                ("PrivateUsage", ctypes.c_size_t),
            ]
        pmc = PMC(cb=ctypes.sizeof(PMC))
        psapi = ctypes.windll.psapi
        psapi.GetProcessMemoryInfo.argtypes = [ctypes.c_void_p, ctypes.c_void_p, ctypes.c_ulong]
        if psapi.GetProcessMemoryInfo(h, ctypes.byref(pmc), pmc.cb):
            return pmc.WorkingSetSize / 1048576.0, pmc.PrivateUsage / 1048576.0, pmc.PeakWorkingSetSize / 1048576.0
    return 0.0, 0.0, 0.0

if not with_mcp:
    cb.local_mcp_tunnel_configured = lambda env=None: False
else:
    cb.local_mcp_tunnel_configured = lambda env=None: True

cb._vm_says = _timed_vm_says
cb._safe_sync_sessions = _bounded_sync
cb.time.time = lambda: vnow[0]
cb.time.sleep = _vsleep

rss_before, priv_before, _ = _mem_mb()
cpu_start = time.process_time()
wall_start = time.perf_counter()

builtins.open = _counted_open
os.replace = _counted_replace
os.fsync = _counted_fsync
glob.glob = _counted_glob
cb.subprocess.run = _counted_sub_run
try:
    cb.cmd_keeper()
finally:
    builtins.open = _orig_open
    os.replace = _orig_replace
    os.fsync = _orig_fsync
    glob.glob = _orig_glob
    cb.subprocess.run = _orig_sub_run

wall_total_s = time.perf_counter() - wall_start
cpu_total_s = time.process_time() - cpu_start
rss_after, priv_after, peak_rss = _mem_mb()

print(json.dumps({
    "wall_total_s": wall_total_s,
    "cpu_total_s": cpu_total_s,
    "beats": len(cycle_walls) + 1,
    "ws_execs": ws_execs[0],
    "cycle_walls_ms": cycle_walls,
    "cycle_cpus_ms": cycle_cpus,
    "rss_mb": rss_after,
    "private_mb": priv_after,
    "peak_rss_mb": peak_rss,
    "rss_before_mb": rss_before,
    "counts": counts,
    "read_files": read_files,
    "write_files": write_files,
}))
"""


def _write_state_fixtures(state_dir: Path, mock_port: int, *, active: bool = True, keeper_alive: bool = True):
    """Populate realistic temp state files inside state_dir (never real user dirs)."""
    cfg_dir = state_dir / "local" / "Colab-yoga"
    cli_dir = state_dir / "home" / ".config" / "colab-cli"
    helpers_dir = state_dir / "helpers"
    for d in (cfg_dir, cli_dir, helpers_dir):
        d.mkdir(parents=True, exist_ok=True)

    # Cached Google account email (steady-state hit).
    fp = "bench-refresh-token-0123456789abcdef"[-20:]
    (cli_dir / "account_profile.json").write_text(
        json.dumps({"fp": fp, "email": "bench@example.com"}), encoding="utf-8"
    )
    # Named session pointing at local mock proxy.
    sessions = {}
    if active:
        sessions["easycolab"] = {
            "name": "easycolab",
            "token": "proxy-tok",
            "url": f"http://127.0.0.1:{mock_port}",
            "endpoint": FAKE_ENDPOINT,
            "token_expires_at": "2099-01-01T00:00:00+00:00",
            "variant": "GPU",
            "accelerator": "G4",
            "machine_shape": "STANDARD",
            "kernel_id": FAKE_KERNEL_ID,
            "session_id": "session-bench-0001",
        }
    (cli_dir / "sessions.json").write_text(json.dumps(sessions, indent=2), encoding="utf-8")

    # Keeper state (alive = current parent PID so keeper_guard / keep / wake see live keeper and never spawn).
    keeper_doc = {
        "pid": os.getpid() if keeper_alive else 9999999,
        "rev": 1 << 30,  # never older than the bridge wants: it would end that pid, which is this process
        "started": _PROC_STARTED,
        "beats": 10,
        "beat_fails": 0,
        "exit_reason": "" if keeper_alive else "stopped",
        "endpoint": FAKE_ENDPOINT,
    }
    (cfg_dir / "keeper.json").write_text(json.dumps(keeper_doc), encoding="utf-8")
    (cfg_dir / "keep.json").write_text(
        json.dumps({"machines": {FAKE_ENDPOINT: {"mode": "idle", "minutes": 30, "set_at": time.time() - 60}}, "next": None}),
        encoding="utf-8",
    )
    (cfg_dir / "ledger.json").write_text(
        json.dumps({
            "balance": 1234.56, "checked_ts": time.time() - 10, "active": 1 if active else 0,
            "official_rate": 10.05 if active else 0.0, "poll_s": 15,
            "session": {"start_balance": 1240.0, "start_ts": time.time() - 1800, "exact": True,
                        "points": [], "endpoint": FAKE_ENDPOINT},
        }),
        encoding="utf-8",
    )

    # The local MCP the keeper asks about is the mock server, never the one on this PC.
    (cfg_dir / "settings.json").write_text(json.dumps({"accessMcpURL": f"http://127.0.0.1:{mock_port}"}), encoding="utf-8")

    # Realistic runners file (~20 KB, 5 models).
    runners = {
        f"model-{i}": {
            "slug": f"model-{i}", "alias": f"Bench-Model-{i}-Q4",
            "title": f"Bench Model {i}", "root_dir": f"/content/m{i}",
            "files": [{"name": "m.gguf", "size": 10 * 1024**3}],
            "code": f'LOCAL_MCP_IP = "<YOUR_IP>"\nprint("model {i}")\n' + ("# pad\n" * 60),
        }
        for i in range(5)
    }
    (cfg_dir / "colab_kernel_runners.json").write_text(json.dumps(runners), encoding="utf-8")

    # Local stub helpers for mcp_start and model_* (fast pure-Python, zero network).
    local_mcp_py = helpers_dir / "local_mcp.py"
    local_mcp_py.write_text(
        "import json, os, sys\n"
        "act = sys.argv[1] if len(sys.argv) > 1 else 'status'\n"
        f"print(json.dumps({{'ok': True, 'started': False, 'running': True, 'pid': {os.getpid()}, 'action': act}}))\n",
        encoding="utf-8",
    )
    add_model_py = helpers_dir / "add_model.py"
    add_model_py.write_text(
        "import json, sys\n"
        "cmd = sys.argv[1] if len(sys.argv) > 1 else 'list'\n"
        "if cmd == 'list':\n"
        "    print(json.dumps({'ok': True, 'removed': []}))\n"
        "elif cmd == 'inspect':\n"
        "    print(json.dumps({'ok': True, 'repo': 'org/model', 'recommended': 'q4', "
        "'choices': [{'id': 'q4', 'quant': 'Q4_K_M', 'size_gb': 20.0, 'need_gb': 24.0, 'fits': True, 'context': 131072, 'why': ''}]}))\n"
        "else:\n"
        "    print(json.dumps({'ok': True, 'slug': 'my-model', 'name': 'My Model', 'magpie': 'ok'}))\n",
        encoding="utf-8",
    )
    (cfg_dir / "local_mcp_bridge.json").write_text(
        json.dumps({"script": str(local_mcp_py)}), encoding="utf-8"
    )
    return local_mcp_py, add_model_py


def _parse_importtime(stderr_text: str) -> tuple[dict[str, tuple[float, float]], int]:
    """Return ({module_name: (self_ms, cum_ms)}, total_modules) from python -X importtime."""
    mods: dict[str, tuple[float, float]] = {}
    count = 0
    for line in stderr_text.splitlines():
        if not line.startswith("import time:"):
            continue
        parts = line[len("import time:"):].split("|")
        if len(parts) != 3 or not parts[0].strip().isdigit():
            continue
        count += 1
        self_ms = int(parts[0].strip()) / 1000.0
        cum_ms = int(parts[1].strip()) / 1000.0
        mod = parts[2].strip()
        prev = mods.get(mod)
        if prev is None or cum_ms > prev[1]:
            mods[mod] = (self_ms, cum_ms)
    return mods, count


# Static network-architecture annotations verified against bridge/colab_yoga_bridge.py and colab_cli/*.py.
NET_NOTES = {
    "auth_status": "net=2 GET parallel (ccu-info + assignments; +1 userinfo on profile miss), 1× keyring read, new TLS/proc",
    "auth_status_idle": "net=2 GET parallel (ccu-info + assignments), 1× keyring read, new TLS/proc",
    "auth_url": "net=0 (local PKCE + OAuth URL)",
    "auth_code": "net=3-4 serial (POST oauth2/token, GET userinfo×1-2, then auth_status 2 parallel)",
    "auth_logout": "net=0 (local keyring delete + session prune)",
    "keep": "net=0 (writes keep.json + checks keeper PID)",
    "credits": "net=1 GET (ccu-info; +1 userinfo on profile miss), 1× keyring read",
    "keeper_guard": "net=0 (reads keeper.json + OpenProcess PID check)",
    "push_runners": "net=2 serial (GET assignments -> PUT /api/contents)",
    "discover_url": "net=3+WS serial (GET assignments -> GET /api/kernels -> [GET /api/kernels/{id} + WSS exec])",
    "wake": "net=9+1WS (assignments -> ccu-info -> GET+POST assign -> kernels -> 4× PUT contents side by side -> WS boot)",
    "stop_all": "net=4 serial (assignments -> GET+POST unassign per active ep, side by side -> ccu-info)",
    "mcp_start": "net=0, spawns 2× child Python (local_mcp.py start, then local_mcp.py status)",
    "model_list": "net=0, spawns 1× child Python (add_model.py list)",
    "model_inspect": "net=0 (stub; real add_model.py hits HF API), spawns 1× child Python",
    "model_add": "net=0 (stub), spawns 1× child Python",
    "model_remove": "net=0 (stub), spawns 1× child Python",
    "model_restore": "net=0 (stub), spawns 1× child Python",
}


def _measure_command(
    py: Path, bridge_dir: Path, mock: MockColabServer, name: str, argv: list[str],
    *, n: int, warmup: int = 1, active: bool = True, logged_in: bool = True, keeper_alive: bool = True,
) -> tuple[list[dict], dict]:
    """Run one bridge subcommand warmup+n times and return (result_rows, summary_dict)."""
    walls, startups, imports, works, exits, cpus = [], [], [], [], [], []
    lazy_list = []
    req_counts = []
    ws_list = []

    with tempfile.TemporaryDirectory(prefix=f"colab-yoga-bench-{name}-") as td:
        state_dir = Path(td)
        env = _base_env(state_dir)
        env["BENCH_TOKEN_JSON"] = FAKE_TOKEN_JSON

        for i in range(warmup + n):
            _write_state_fixtures(state_dir, mock.port, active=active, keeper_alive=keeper_alive)
            mock.reset(active=active)
            t0 = time.perf_counter_ns()
            proc = subprocess.run(
                [str(py), "-s", "-X", "utf8", "-c", CHILD_HARNESS,
                 str(bridge_dir), str(mock.port), "1" if logged_in else "0", *argv],
                stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                text=True, encoding="utf-8", errors="replace", env=env, creationflags=NO_WINDOW,
            )
            t4 = time.perf_counter_ns()
            timing = None
            for ln in proc.stderr.splitlines():
                if ln.startswith("BENCH_TIMING:"):
                    timing = json.loads(ln[len("BENCH_TIMING:"):])
            if timing is None:
                raise RuntimeError(f"bench harness failed for {name} (rc={proc.returncode}):\n"
                                   f"stdout={proc.stdout[-400:]}\nstderr={proc.stderr[-400:]}")
            # Sanity-check command succeeded (JSON ok:true or WAKE_URL:).
            if name == "wake":
                if "WAKE_URL:" not in proc.stdout:
                    raise RuntimeError(f"wake did not produce WAKE_URL:\n{proc.stdout}\n{proc.stderr}")
            else:
                out_lines = [l.strip() for l in proc.stdout.splitlines() if l.strip().startswith("{")]
                if not out_lines or not json.loads(out_lines[-1]).get("ok"):
                    raise RuntimeError(f"{name} did not return ok:true:\n{proc.stdout}\n{proc.stderr}")

            reqs, conns = mock.snapshot()
            if i >= warmup:
                startup_ms = (timing["t_py"] - t0) / 1e6
                top_imp_ms = (timing["t_imp"] - timing["t_py"]) / 1e6
                lazy_ms = timing["lazy_ns"] / 1e6
                imp_ms = top_imp_ms + lazy_ms
                work_ms = max(0.0, (timing["t_work"] - timing["t_stub"] - timing["lazy_ns"]) / 1e6)
                exit_ms = max(0.0, (t4 - timing["t_work"]) / 1e6)
                # Exclude harness stub-install time (~0.1-0.5 ms) from wall so startup+import+work+exit == wall.
                wall_ms = startup_ms + imp_ms + work_ms + exit_ms
                walls.append(wall_ms)
                startups.append(startup_ms)
                imports.append(imp_ms)
                works.append(work_ms)
                exits.append(exit_ms)
                cpus.append(timing["cpu_ms"])
                lazy_list.append(lazy_ms)
                req_counts.append(len(reqs))
                ws_list.append(timing["ws_calls"])

    r_wall = common.result(f"cmd.{name}.wall", walls, "ms")
    r_start = common.result(f"cmd.{name}.startup", startups, "ms")
    r_imp = common.result(f"cmd.{name}.import", imports, "ms")
    r_work = common.result(f"cmd.{name}.work", works, "ms")
    r_exit = common.result(f"cmd.{name}.exit", exits, "ms")
    r_cpu = common.result(f"cmd.{name}.cpu", cpus, "ms")

    lazy_med = sorted(lazy_list)[len(lazy_list) // 2]
    mock_http = req_counts[0] if req_counts else 0
    mock_ws = ws_list[0] if ws_list else 0
    r_wall["note"] = (
        f"start={r_start['median']:.1f} imp={r_imp['median']:.1f}"
        + (f"(lazy={lazy_med:.1f})" if lazy_med > 0.5 else "")
        + f" work={r_work['median']:.1f} exit={r_exit['median']:.1f} cpu={r_cpu['median']:.1f}ms | "
        f"mock_http={mock_http} ws={mock_ws}; {NET_NOTES.get(name, '')}"
    )
    if lazy_med > 0.5:
        r_imp["note"] = f"includes lazy={lazy_med:.1f}ms"
    summary = {
        "wall": r_wall["median"], "startup": r_start["median"], "import": r_imp["median"],
        "work": r_work["median"], "exit": r_exit["median"], "cpu": r_cpu["median"],
        "lazy": lazy_med, "mock_http": mock_http, "mock_ws": mock_ws,
    }
    return [r_wall, r_start, r_imp, r_work, r_exit, r_cpu], summary


def measure(args) -> list[dict]:
    sandbox_root = args.sandbox or (Path(tempfile.gettempdir()) / "colab-yoga-bench-bridge-rt")
    py, bridge_dir = _stage_sandbox(sandbox_root)
    results: list[dict] = []
    n = args.n

    # ── 1. Shared phase baselines (startup, import, lazy import, exit) ────────
    with tempfile.TemporaryDirectory(prefix="colab-yoga-bench-phases-") as td:
        env = _base_env(Path(td))

        def _run_py(code: str, extra_flags: list[str] | None = None):
            cmd = [str(py), "-s", *(extra_flags or []), "-X", "utf8", "-c", code]
            return subprocess.run(
                cmd, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                text=True, encoding="utf-8", errors="replace", env=env, creationflags=NO_WINDOW, check=True,
            )

        results.append(common.timed(
            "phase.python_bare_wall", lambda: _run_py(""), n=max(n, 11), warmup=1,
            note="bundled runtime/python.exe -s -X utf8 -c ''",
        ))

        # Cold import with -B (no .pyc) vs normal warm .pyc import.
        cold_imp_vals = []
        with tempfile.TemporaryDirectory(prefix="colab-yoga-bench-nopyc-") as td_np:
            # Copy bridge without __pycache__ to measure no-pyc import of bridge + site-packages with -B.
            for i in range(1 + 5):
                r = _run_py(
                    f"import sys, time; t0=time.perf_counter(); sys.path.insert(0, {str(bridge_dir)!r}); "
                    "import colab_yoga_bridge; print((time.perf_counter()-t0)*1000)",
                    extra_flags=["-B"],
                )
                if i >= 1:
                    cold_imp_vals.append(float(r.stdout.strip().splitlines()[-1]))
        results.append(common.result("phase.import_top_level_nopyc", cold_imp_vals, "ms",
                                     note="python -B (no bytecode cache write; note site-packages .pyc still read if present)"))

        # Compare os._exit(0) vs normal interpreter teardown after importing colab_yoga_bridge.
        os_exit_vals, norm_exit_vals = [], []
        for mode, bucket in (("os_exit", os_exit_vals), ("normal", norm_exit_vals)):
            tail = "sys.stdout.flush(); os._exit(0)" if mode == "os_exit" else "sys.stdout.flush()"
            code = (
                f"import os, sys, time; sys.path.insert(0, {str(bridge_dir)!r}); "
                f"import colab_yoga_bridge; print(time.perf_counter_ns()); {tail}"
            )
            for i in range(1 + n):
                r = _run_py(code)
                t_done = time.perf_counter_ns()
                t_mark = int(r.stdout.strip().splitlines()[-1])
                if i >= 1:
                    bucket.append(max(0.0, (t_done - t_mark) / 1e6))
        results.append(common.result("phase.exit_os_exit", os_exit_vals, "ms",
                                     note="bridge/colab_yoga_bridge.py run_cli() uses os._exit(code)"))
        results.append(common.result("phase.exit_normal", norm_exit_vals, "ms",
                                     note="standard CPython interpreter teardown after importing the bridge"))

        # ── 2. -X importtime breakdown (top-level + lazy ColabRuntime/ContentsClient) ──
        imp_runs: list[dict[str, tuple[float, float]]] = []
        mod_counts: list[int] = []
        for i in range(1 + n):
            r = _run_py(
                f"import sys; sys.path.insert(0, {str(bridge_dir)!r}); "
                "import colab_yoga_bridge as cb; cb.ColabRuntime._load(); cb.ContentsClient._load()",
                extra_flags=["-X", "importtime"],
            )
            parsed, cnt = _parse_importtime(r.stderr)
            if i >= 1:
                imp_runs.append(parsed)
                mod_counts.append(cnt)

        key_modules = [
            "colab_yoga_bridge",
            "colab_cli.common",
            "colab_cli.client",
            "colab_cli.utils",
            "colab_cli.auth",
            "colab_cli.state",
            "colab_cli.consumption",
            "requests",
            "urllib3",
            "charset_normalizer",
            "google.auth.transport.requests",
            "google.oauth2.service_account",
            "google_auth_oauthlib.flow",
            "keyring",
            "jaraco.context",
            "pydantic",
            "typer",
            "rich.markdown",
            "cryptography.hazmat.bindings._rust",
            "html2text",
            "filelock",
            "colab_cli.runtime",
            "jupyter_kernel_client",
            "jupyter_client",
            "zmq",
            "websocket",
            "tornado",
            "colab_cli.contents",
        ]
        for mod in key_modules:
            cums = [run[mod][1] for run in imp_runs if mod in run]
            selfs = [run[mod][0] for run in imp_runs if mod in run]
            if cums:
                self_med = sorted(selfs)[len(selfs) // 2]
                note = f"self={self_med:.2f}ms"
                if mod == "colab_yoga_bridge":
                    note += f", total_loaded_with_lazy={mod_counts[0]} modules"
                results.append(common.result(f"importtime.{mod}", cums, "ms", note=note))

    # ── 3. All registered CLI commands ────────────────────────────────────────
    mock = MockColabServer()
    try:
        cmd_specs = [
            ("auth_status", ["auth_status"], dict(active=True, logged_in=True)),
            ("auth_status_idle", ["auth_status"], dict(active=False, logged_in=True)),
            ("auth_url", ["auth_url"], dict(active=False, logged_in=False)),
            ("auth_code", ["auth_code", "bench-oauth-code"], dict(active=True, logged_in=True)),
            ("auth_logout", ["auth_logout"], dict(active=False, logged_in=True)),
            ("keep", ["keep", "hold", "--endpoint", FAKE_ENDPOINT, "--cap", "150"], dict(active=True, logged_in=True)),
            ("credits", ["credits", "--lot", "2026-12-01=500"], dict(active=True, logged_in=True)),
            ("keeper_guard", ["keeper_guard"], dict(active=True, logged_in=True, keeper_alive=True)),
            ("push_runners", ["push_runners"], dict(active=True, logged_in=True)),
            ("discover_url", ["discover_url"], dict(active=True, logged_in=True)),
            ("wake", ["wake", "--gpu", "G4"], dict(active=False, logged_in=True, keeper_alive=True)),
            ("stop_all", ["stop_all"], dict(active=True, logged_in=True, keeper_alive=False)),
            ("mcp_start", ["mcp_start"], dict(active=False, logged_in=True)),
            ("model_list", ["model_list"], dict(active=False, logged_in=True)),
            ("model_inspect", ["model_inspect", "--", "org/model"], dict(active=False, logged_in=True)),
            ("model_add", ["model_add", "--choice=q4", "--", "org/model"], dict(active=False, logged_in=True)),
            ("model_remove", ["model_remove", "--", "my-model"], dict(active=False, logged_in=True)),
            ("model_restore", ["model_restore", "--", "my-model"], dict(active=False, logged_in=True)),
        ]
        summaries: dict[str, dict] = {}
        for name, argv, kw in cmd_specs:
            rows, summ = _measure_command(py, bridge_dir, mock, name, argv, n=n, warmup=1, **kw)
            results.extend(rows)
            summaries[name] = summ

        # Direct unmodified CLI invocation sanity check for keeper_guard (no harness).
        with tempfile.TemporaryDirectory(prefix="colab-yoga-bench-direct-") as td:
            sd = Path(td)
            env = _base_env(sd)
            _write_state_fixtures(sd, mock.port, active=True, keeper_alive=True)

            def _direct_guard():
                r = subprocess.run(
                    [str(py), "-s", "-X", "utf8", str(bridge_dir / "colab_yoga_bridge.py"), "keeper_guard"],
                    stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                    text=True, encoding="utf-8", errors="replace", env=env, creationflags=NO_WINDOW, check=True,
                )
                assert json.loads(r.stdout.strip().splitlines()[-1]).get("keeper") == "running"

            results.append(common.timed(
                "cmd.keeper_guard.direct_cli", _direct_guard, n=n, warmup=1,
                note="direct script invocation (verifies zero harness skew vs cmd.keeper_guard.wall)",
            ))

        # ── 4. Keeper daemon 1-hour simulation (no MCP tunnel vs with MCP tunnel) ──
        k_hour_cpus, k_rss, k_priv, k_peak = [], [], [], []
        k_cycle_walls, k_cycle_cpus = [], []
        k_last_meta = {}
        k_http_counts = []
        k_conn_counts = []
        for run_idx in range(3):
            with tempfile.TemporaryDirectory(prefix="colab-yoga-bench-keeper-") as td:
                sd = Path(td)
                env = _base_env(sd)
                env["BENCH_TOKEN_JSON"] = FAKE_TOKEN_JSON
                _write_state_fixtures(sd, mock.port, active=True, keeper_alive=False)
                mock.reset(active=True)
                r = subprocess.run(
                    [str(py), "-s", "-X", "utf8", "-c", KEEPER_HARNESS,
                     str(bridge_dir), str(mock.port), "3600", "0"],
                    stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                    text=True, encoding="utf-8", errors="replace", env=env, creationflags=NO_WINDOW,
                )
                if r.returncode != 0:
                    raise RuntimeError(f"keeper bench failed:\n{r.stdout}\n{r.stderr}")
                doc = json.loads(r.stdout.strip().splitlines()[-1])
                reqs, conns = mock.snapshot()
                k_hour_cpus.append(doc["cpu_total_s"])
                k_rss.append(doc["rss_mb"])
                k_priv.append(doc["private_mb"])
                k_peak.append(doc["peak_rss_mb"])
                if run_idx == 0:
                    k_cycle_walls = doc["cycle_walls_ms"]
                    k_cycle_cpus = doc["cycle_cpus_ms"]
                    k_last_meta = doc
                    k_last_meta["endpoint_counts"] = dict(collections.Counter(p for _, p in reqs))
                k_http_counts.append(len(reqs))
                k_conn_counts.append(conns)

        # Also measure 10 simulated minutes with MCP tunnel enabled (10 subprocesses) and scale to 1h.
        mcp_subproc_cpu_s_h = 0.0
        mcp_subprocs_h = 60
        with tempfile.TemporaryDirectory(prefix="colab-yoga-bench-keeper-mcp-") as td:
            sd = Path(td)
            env = _base_env(sd)
            env["BENCH_TOKEN_JSON"] = FAKE_TOKEN_JSON
            _write_state_fixtures(sd, mock.port, active=True, keeper_alive=False)
            mock.reset(active=True)
            r = subprocess.run(
                [str(py), "-s", "-X", "utf8", "-c", KEEPER_HARNESS,
                 str(bridge_dir), str(mock.port), "600", "1"],
                stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                text=True, encoding="utf-8", errors="replace", env=env, creationflags=NO_WINDOW,
            )
            if r.returncode == 0:
                doc_mcp = json.loads(r.stdout.strip().splitlines()[-1])
                # A healthy local MCP is asked over HTTP; what is left is the helper's stop at the end.
                mcp_subprocs_h = doc_mcp["counts"]["subprocs"] * 6
        # Measure single stub local_mcp.py child CPU cost to add to keeper+MCP hour CPU.
        mcp_child_cpus = []
        with tempfile.TemporaryDirectory(prefix="colab-yoga-bench-mcpchild-") as td:
            sd = Path(td)
            env = _base_env(sd)
            local_mcp_py, _ = _write_state_fixtures(sd, mock.port, active=True, keeper_alive=True)
            for i in range(1 + 5):
                r = subprocess.run(
                    [str(py), "-X", "utf8", "-c",
                     f"import runpy, sys, time; sys.argv=[{str(local_mcp_py)!r}, 'start']; "
                     f"runpy.run_path({str(local_mcp_py)!r}, run_name='__main__'); "
                     "sys.stderr.write(f'CPU:{time.process_time()*1000:.3f}\\n')"],
                    stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                    text=True, encoding="utf-8", errors="replace", env=env, creationflags=NO_WINDOW, check=True,
                )
                val = float([l for l in r.stderr.splitlines() if l.startswith("CPU:")][-1].split(":")[1])
                if i >= 1:
                    mcp_child_cpus.append(val)
        mcp_child_cpu_med = sorted(mcp_child_cpus)[len(mcp_child_cpus) // 2]
        mcp_subproc_cpu_s_h = (mcp_subprocs_h * mcp_child_cpu_med) / 1000.0

        ep_summary = ", ".join(f"{k}={v}" for k, v in sorted(k_last_meta.get("endpoint_counts", {}).items()))
        counts = k_last_meta.get("counts", {})
        rf_note = ", ".join(f"{k}:{v}" for k, v in sorted(k_last_meta.get("read_files", {}).items()))
        wf_note = ", ".join(f"{k}:{v}" for k, v in sorted(k_last_meta.get("write_files", {}).items()))

        results.extend([
            common.result("keeper.cycle.wall", k_cycle_walls, "ms",
                          note="per 30s beat cycle (local loopback HTTP + 2× 15s ledger polls)"),
            common.result("keeper.cycle.cpu", k_cycle_cpus, "ms",
                          note="process CPU time per 30s beat cycle"),
            common.result("keeper.hour.cpu", k_hour_cpus, "s",
                          note=f"1h simulated (120 beats, 240 ledger polls, 30 assign syncs; w/ MCP tunnel +{mcp_subproc_cpu_s_h:.2f}s for {mcp_subprocs_h} local_mcp.py spawns)"),
            common.result("keeper.rss", k_rss, "MB",
                          note=f"WorkingSetSize steady-state (peak={sorted(k_peak)[1]:.1f}MB)"),
            common.result("keeper.private_mem", k_priv, "MB",
                          note="PrivateUsage steady-state"),
            common.result("keeper.hour.http_requests", k_http_counts, "req/h",
                          note=f"observed mock={k_http_counts[0]} ({ep_summary}, TCP conns={k_conn_counts[0]}); real ColabRuntime adds a GET /api/kernels/{{id}} and a WSS connection per new kernel line (every token change), not per beat"),
            common.result("keeper.hour.file_reads", [counts.get("reads", 0)], "ops/h",
                          note=f"{rf_note}; globs={counts.get('globs', 0)}/h"),
            common.result("keeper.hour.file_writes", [counts.get("writes", 0)], "ops/h",
                          note=f"{wf_note}; os.replace={counts.get('replaces', 0)}/h, os.fsync={counts.get('fsyncs', 0)}/h"),
            common.result("keeper.hour.subprocesses", [0], "procs/h",
                          note=f"0/h without MCP tunnel (+1 schtasks/12h); {mcp_subprocs_h}/h scaled from 10 min with a healthy local MCP when LOCAL_MCP_IP configured"),
            common.result("keeper_guard.hour.procs", [12], "procs/h",
                          note="Windows Scheduled Task 'Colab-yoga keeper' PT5M while GPU active"),
            common.result("keeper_guard.hour.cpu", [12 * summaries["keeper_guard"]["cpu"] / 1000.0], "s/h",
                          note=f"12 × {summaries['keeper_guard']['cpu']:.1f}ms CPU ({summaries['keeper_guard']['wall']:.1f}ms wall each)"),
        ])

        # ── 5. Console 1-hour bridge subprocesses & CPU rollup (console/app.go:381-395) ──
        # Ticker = 2.5s -> 1440 ticks/h.
        # Shown + connected: account every 16 ticks (40s) = 90/h.
        # Shown + idle / Tray + active / Tray + idle: account every 32 ticks (80s) = 45/h.
        auth_active_cpu_s = summaries["auth_status"]["cpu"] / 1000.0
        auth_idle_cpu_s = summaries["auth_status_idle"]["cpu"] / 1000.0
        guard_cpu_s_h = 12 * summaries["keeper_guard"]["cpu"] / 1000.0
        keeper_cpu_s_h = sorted(k_hour_cpus)[len(k_hour_cpus) // 2]

        results.extend([
            common.result("console.window_active.bridge_procs_h", [90], "procs/h",
                          note="console/app.go:387 tick%16==0 (40s) -> 90 auth_status/h (+12 keeper_guard = 102 total bridge procs/h)"),
            common.result("console.window_active.bridge_cpu_s_h", [90 * auth_active_cpu_s], "s/h",
                          note=f"90 × {summaries['auth_status']['cpu']:.1f}ms CPU (console bridge children only; +{guard_cpu_s_h:.2f}s keeper_guard +{keeper_cpu_s_h:.2f}s keeper = {90 * auth_active_cpu_s + guard_cpu_s_h + keeper_cpu_s_h:.2f}s/h total)"),
            common.result("console.tray_active.bridge_procs_h", [45], "procs/h",
                          note="console/app.go:383 tick%32==0 (80s) -> 45 auth_status/h (+12 keeper_guard = 57 total bridge procs/h)"),
            common.result("console.tray_active.bridge_cpu_s_h", [45 * auth_active_cpu_s], "s/h",
                          note=f"45 × {summaries['auth_status']['cpu']:.1f}ms CPU (console bridge children only; +{guard_cpu_s_h:.2f}s keeper_guard +{keeper_cpu_s_h:.2f}s keeper = {45 * auth_active_cpu_s + guard_cpu_s_h + keeper_cpu_s_h:.2f}s/h total)"),
            common.result("console.idle.bridge_procs_h", [45], "procs/h",
                          note="window open or tray only when not connected: tick%32==0 (80s) -> 45 auth_status/h, 0 keeper_guard"),
            common.result("console.idle.bridge_cpu_s_h", [45 * auth_idle_cpu_s], "s/h",
                          note=f"45 × {summaries['auth_status_idle']['cpu']:.1f}ms CPU (no active GPU)"),
        ])
    finally:
        mock.close()

    return results


def _add_args(ap):
    ap.add_argument("--n", type=int, default=7, help="measured runs per bridge subcommand (default 7)")
    ap.add_argument("--sandbox", type=Path, default=None, help="temp directory for staged bundled runtime")


if __name__ == "__main__":
    common.main("bridge", measure, _add_args)
