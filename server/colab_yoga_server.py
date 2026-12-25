"""Colab-yoga server: runs on the Colab VM next to llama-server :8081.

Derived from EasyColab's app.py (wy51ai, Apache 2.0), reduced to what the Colab-yoga
console needs: an HTTP API (see skills/colab-yoga/references/api.md), live telemetry, the colab_kernel
runner boot, an idle watchdog that releases the runtime, and the detached MCP forwarder.
Over Tailscale a conversation reaches llama-server directly. Through the console's local address
it passes here, under /llm/, unread and unlogged: one port and one token for everything.
"""
import asyncio
import ctypes
import gzip
import hashlib
import json
import os
import re
import secrets
import shutil
import signal
import socket
import subprocess
import sys
import threading
import time
import traceback
import urllib.error
import urllib.request
from collections import deque
from datetime import datetime
from enum import Enum
from typing import Any, Callable, Dict, List, NamedTuple, Optional, Tuple

from fastapi import FastAPI, Request
from fastapi.responses import JSONResponse, Response, StreamingResponse
from pydantic import BaseModel

SERVER_VERSION = "1.5.1"
SERVER_PORT = 7860
TOKEN_HEADER = "x-colab-yoga-token"
SERVER_MARK = "X-Colab-Yoga"  # on every answer: tells it from one of the proxy in between
RUNNERS_FILE = "/content/colab_kernel_runners.json"
APP_LOG = "/var/colab/app.log"
URL_MARKER = "COLAB_YOGA_URL="
RUNTIME_ADDRESS = "https://runtime.colab"  # stands for this runtime in that line: colab_yoga_bridge.py, _address

BOOT_TIME = time.time()
LAST_ACTIVE_TIME = time.time()
IDLE_TIMEOUT_MINUTES = 30  # 0 turns the auto-release off
IDLE_FILE = "/content/colab_yoga_idle"  # what it is set to, so that a server started anew keeps to it


def write_json(path: str, value: Any) -> None:
    """Replace the file whole: whoever reads it meanwhile gets the old one or the new one."""
    tmp = path + ".tmp"
    with open(tmp, "w", encoding="utf-8", newline="\n") as f:
        json.dump(value, f)
    os.replace(tmp, path)


def load_idle_setting() -> None:
    global IDLE_TIMEOUT_MINUTES
    try:
        with open(IDLE_FILE, "r", encoding="utf-8") as f:
            IDLE_TIMEOUT_MINUTES = max(0, int(f.read().strip()))
    except (OSError, ValueError):
        pass


def save_idle_setting() -> None:
    try:
        with open(IDLE_FILE, "w", encoding="utf-8") as f:
            f.write(str(IDLE_TIMEOUT_MINUTES))
    except OSError:
        pass


CONTEXT_LENGTH = 262144  # what the console asked for (the runner scripts fix 256K per slot)

# Control API bearer token (see docs/architecture.md, "Control token"). The wake uploads it to
# API_TOKEN_FILE; COLAB_YOGA_TOKEN in the environment wins when set. With neither, the
# server makes one and writes it there, so discover_url can still hand it to the owner.
API_TOKEN_FILE = "/content/colab_yoga_token"
API_TOKEN = ""


def load_api_token() -> str:
    """Set API_TOKEN from the environment, else API_TOKEN_FILE; make one if neither exists."""
    global API_TOKEN
    token = os.environ.get("COLAB_YOGA_TOKEN", "").strip()
    if not token:
        try:
            with open(API_TOKEN_FILE, "r", encoding="utf-8") as f:
                token = f.read().strip()
        except OSError:
            token = ""
    if not token:
        token = secrets.token_urlsafe(32)
        try:
            with open(API_TOKEN_FILE, "w", encoding="utf-8", newline="") as f:
                f.write(token)
        except OSError:
            pass
    try:
        os.chmod(API_TOKEN_FILE, 0o600)
    except OSError:
        pass
    API_TOKEN = token
    return token


def _token_ok(header: str) -> bool:
    scheme, _, cred = (header or "").partition(" ")
    if not API_TOKEN or scheme.lower() != "bearer":
        return False
    return secrets.compare_digest(cred.strip().encode("utf-8"), API_TOKEN.encode("utf-8"))


# The models are whatever RUNNERS_FILE holds: slug -> runner, whose `alias` is the name
# llama-server reports on /v1/models and whose optional `name` is what to show for it.
_RUNNER_ALIAS_MEMO: Dict[str, Any] = {"sig": None, "map": {}, "names": {}}


def runner_alias_to_id() -> Dict[str, str]:
    """alias -> runner slug for every runner in RUNNERS_FILE; {} when it is missing or
    unreadable. Re-read only when the file's mtime or size changes."""
    try:
        st = os.stat(RUNNERS_FILE)
    except OSError:
        _RUNNER_ALIAS_MEMO.update(sig=None, map={}, names={})
        return {}
    sig = (RUNNERS_FILE, st.st_mtime_ns, st.st_size)
    if _RUNNER_ALIAS_MEMO["sig"] == sig:
        return _RUNNER_ALIAS_MEMO["map"]
    mapping: Dict[str, str] = {}
    names: Dict[str, str] = {}
    try:
        with open(RUNNERS_FILE, "r", encoding="utf-8") as f:
            runners = json.load(f)
        for slug, info in runners.items():
            alias = str((info or {}).get("alias") or "").strip() if isinstance(info, dict) else ""
            if alias:
                mapping.setdefault(alias, str(slug))
            name = str(info.get("name") or "").strip() if isinstance(info, dict) else ""
            if name:
                names[str(slug)] = name
    except Exception:
        mapping, names = {}, {}
    _RUNNER_ALIAS_MEMO.update(sig=sig, map=mapping, names=names)
    return mapping


_RUNNERS_SHA_MEMO: Dict[str, Any] = {"sig": None, "sha": ""}


def runners_sha() -> str:
    """Names the model list this server loads from, so that the console sees when the PC has
    another one. "" without a file."""
    try:
        st = os.stat(RUNNERS_FILE)
        sig = (RUNNERS_FILE, st.st_mtime_ns, st.st_size)
        if _RUNNERS_SHA_MEMO["sig"] != sig:
            with open(RUNNERS_FILE, "rb") as f:
                _RUNNERS_SHA_MEMO.update(sha=hashlib.sha256(f.read()).hexdigest()[:16], sig=sig)
    except OSError:
        _RUNNERS_SHA_MEMO.update(sig=None, sha="")
    return _RUNNERS_SHA_MEMO["sha"]


def model_display_name(model_id: str) -> str:
    """The runner's own `name`, else its alias, else the id."""
    aliases = runner_alias_to_id()
    return _RUNNER_ALIAS_MEMO["names"].get(model_id) or next(
        (alias for alias, slug in aliases.items() if slug == model_id), model_id)


# ==============================================================================
# Short-TTL single-flight cache for the /api/status hot path
# ==============================================================================
def _mono() -> float:
    """Monotonic clock for cache ages (tests replace this)."""
    return time.monotonic()


class _TTLCell:
    """One value that is recomputed at most once per `ttl` seconds, however many threads ask.

    Concurrent callers of an expired cell wait for the single computation that is already
    running instead of starting their own (single-flight); `force=True` still shares a
    computation that started after the caller arrived. An exception from `compute` is not
    cached and reaches the caller that ran it."""

    def __init__(self, ttl: float):
        self.ttl = ttl
        self._lock = threading.Lock()
        self._started = 0  # computations begun so far; orders force requests against runs
        self._entry: Optional[Tuple[float, int, Any]] = None  # (clock at start, run number, value)
        self._refreshing = False

    def get(self, compute: Callable[[], Any], force: bool = False) -> Any:
        seen = self._started
        entry = self._entry
        if entry is not None and not force and _mono() - entry[0] < self.ttl:
            return entry[2]
        with self._lock:
            entry = self._entry
            if entry is not None and (entry[1] > seen if force else _mono() - entry[0] < self.ttl):
                return entry[2]
            self._started += 1
            started = _mono()
            value = compute()
            self._entry = (started, self._started, value)
            return value

    def refresh_soon(self, compute: Callable[[], Any]) -> None:
        """Have an expired value computed in the background, one computation at a time, and
        return at once: for callers that rather show the last value than wait for the next."""
        entry = self._entry
        if self._refreshing or (entry is not None and _mono() - entry[0] < self.ttl):
            return
        self._refreshing = True

        def run() -> None:
            try:
                self.get(compute)
            finally:
                self._refreshing = False

        try:
            threading.Thread(target=run, daemon=True).start()
        except BaseException:
            self._refreshing = False
            raise

    def invalidate(self) -> None:
        self._entry = None


# ==============================================================================
# Console ring buffer: mirrors stdout/stderr so the console can show the VM's log
# ==============================================================================
CONSOLE_LOCK = threading.Lock()
CONSOLE_LINES: deque = deque(maxlen=120)
_ANSI_RE = re.compile(r"\x1b\[[0-9;]*[a-zA-Z]")


class ConsoleMirror:
    """Passes writes through to the real stream and keeps the finished lines. A carriage
    return rewrites the line (tqdm style), so only its last state is kept."""

    def __init__(self, orig_stream, lines: deque, lock: threading.Lock):
        self.orig_stream = orig_stream
        self.lines = lines
        self.lock = lock
        # print() writes the text and the newline separately, from any thread.
        self._tls = threading.local()

    def write(self, data: str):
        try:
            self.orig_stream.write(data)
        except Exception:
            pass
        if not data:
            return
        *done, pending = (getattr(self._tls, "partial", "") + _ANSI_RE.sub("", data)).split("\n")
        self._tls.partial = pending
        with self.lock:
            for raw in done:
                shown = [seg.strip() for seg in raw.split("\r") if seg.strip()]
                if shown:
                    self.lines.append(f"[{datetime.now().strftime('%H:%M:%S')}] {shown[-1]}")

    def flush(self):
        try:
            self.orig_stream.flush()
        except Exception:
            pass

    def isatty(self):
        return getattr(self.orig_stream, "isatty", lambda: False)()


def install_console_mirror() -> None:
    for name in ("stdout", "stderr"):
        stream = getattr(sys, name)
        if not isinstance(stream, ConsoleMirror):
            setattr(sys, name, ConsoleMirror(stream, CONSOLE_LINES, CONSOLE_LOCK))


def get_console_lines() -> List[str]:
    with CONSOLE_LOCK:
        return list(CONSOLE_LINES)[-60:]


# ==============================================================================
# Runtime clock and CU estimate
# ==============================================================================
_RUNTIME_ASSIGNED_TS: Optional[float] = None


def _runtime_assigned_ts(app_log: str = APP_LOG) -> Optional[float]:
    """When this runtime was handed to the user, i.e. billing started: the first Jupyter
    "Kernel started" line (every client runs code right after assignment). Not /proc/uptime
    or process start times: Colab boots VMs ahead in a pool, and those were 46-80 min older
    than the assignment on the G4s observed."""
    global _RUNTIME_ASSIGNED_TS
    if _RUNTIME_ASSIGNED_TS is not None:
        return _RUNTIME_ASSIGNED_TS
    with _UPTIME_LOCK:
        if _RUNTIME_ASSIGNED_TS is not None:
            return _RUNTIME_ASSIGNED_TS
        scan = _UPTIME_SCAN
        if scan["path"] != app_log:
            scan.update(path=app_log, offset=0, next_try=0.0)
        now = _mono()
        if now < scan["next_try"]:
            return None
        try:
            ts = _scan_app_log_for_kernel_start(app_log, scan)
        except OSError:
            ts = None
        if ts is not None:
            _RUNTIME_ASSIGNED_TS = ts
            return ts
        scan["next_try"] = now + _UPTIME_RETRY_S
    return None


# The line only appears once, early, so before it shows up the log is followed from where
# the previous look stopped instead of being read again from the top on every status call.
_UPTIME_LOCK = threading.Lock()
_UPTIME_SCAN: Dict[str, Any] = {"path": None, "offset": 0, "next_try": 0.0}
_UPTIME_RETRY_S = 1.0


def _scan_app_log_for_kernel_start(app_log: str, scan: Dict[str, Any]) -> Optional[float]:
    size = os.stat(app_log).st_size
    if size == scan["offset"]:
        return None  # nothing new since the last look: no need to open it
    if size < scan["offset"]:
        scan["offset"] = 0  # truncated or replaced
    with open(app_log, "rb") as f:
        f.seek(scan["offset"])
        for line in f:
            if not line.endswith(b"\n"):
                break  # still being written: look again from here next time
            scan["offset"] += len(line)
            if b"Kernel started" not in line:
                continue
            try:
                stamp = str(json.loads(line).get("time") or "")
                if stamp:
                    return datetime.fromisoformat(stamp.replace("Z", "+00:00")).timestamp()
            except Exception:
                continue
    return None


def _runtime_uptime_seconds(app_log: str = APP_LOG) -> int:
    """Billed time of this runtime, not of this server process (redeploying the server on a
    running VM would otherwise restart the clock and under-report the CU spent)."""
    now = time.time()
    ts = _runtime_assigned_ts(app_log)
    if ts is not None and ts <= now:
        return int(max(now - ts, now - BOOT_TIME))
    return int(now - BOOT_TIME)


# ==============================================================================
# What the runtime's time went to: inference, loading a model, or nothing
# ==============================================================================
USE_FILE = "/content/colab_yoga_use.json"  # the keeper reads it too: exactly the three counters
USE_KEYS = ("busy_s", "loading_s", "idle_s")
USE_MAX_STEP_S = 30.0  # what one sample may stand for, however late it comes
USE_SAVE_S = 30.0


class UseMeter:
    """Seconds of this runtime by what it did. Only the watchdog counts; status reads."""

    def __init__(self) -> None:
        self._seconds: Dict[str, float] = dict.fromkeys(USE_KEYS, 0.0)
        self._counted_at = 0.0
        self._saved_at = 0.0
        self._last_key = ""

    def start(self, uptime_s: int) -> None:
        """Go on from the file. Without one this is the first count of this runtime, and the
        time since its assignment went into getting it ready."""
        self._counted_at = _mono()
        try:
            self._seconds = self._read()
            return
        except FileNotFoundError:
            pass
        except (OSError, ValueError) as e:
            print(f"[用时统计] {USE_FILE} 读不出来，重新开始累计: {e}", flush=True)
        self._seconds = {**dict.fromkeys(USE_KEYS, 0.0), "loading_s": float(uptime_s)}
        self._save()

    def count(self, key: str) -> None:
        """The time since the last count went to `key`."""
        now = _mono()
        self._seconds[key] += min(now - self._counted_at, USE_MAX_STEP_S)
        self._counted_at = now
        if key != self._last_key or now - self._saved_at >= USE_SAVE_S:
            self._last_key = key
            self._save()

    def snapshot(self) -> Dict[str, int]:
        return {key: int(self._seconds[key]) for key in USE_KEYS}

    @staticmethod
    def _read() -> Dict[str, float]:
        with open(USE_FILE, "r", encoding="utf-8") as f:
            got = json.load(f)
        if not (isinstance(got, dict) and set(got) == set(USE_KEYS)
                and all(type(v) is int and v >= 0 for v in got.values())):
            raise ValueError("内容不是三项非负整数秒")
        return {key: float(got[key]) for key in USE_KEYS}

    def _save(self) -> None:
        self._saved_at = _mono()  # also after a failure: the next try comes with the next save
        try:
            write_json(USE_FILE, self.snapshot())
        except OSError as e:
            print(f"[用时统计] 写不了 {USE_FILE}: {e}", flush=True)


_USE = UseMeter()


def estimate_cu_burn_rate(gpu_name: str) -> float:
    """Colab compute units per hour for a GPU model."""
    name_up = (gpu_name or "").upper()
    if "H100" in name_up:
        return 11.78
    if "PRO 6000" in name_up or "BLACKWELL" in name_up or "G4" in name_up:
        return 10.05
    if "A100" in name_up:
        return 5.37
    if "L4" in name_up:
        return 1.71
    if "T4" in name_up:
        return 1.17
    if "V100" in name_up:
        return 3.80
    return 1.50


# ==============================================================================
# Telemetry (no torch: it would pin GPU memory and take seconds to import)
# ==============================================================================
_GB = 1024 ** 3
NO_GPU_NAME = "CPU Mode (未检测到 GPU)"
NO_GPU_CU_RATE = 0.10
_TELEMETRY_TTL = 2.0
_HARDWARE_CELL = _TTLCell(_TELEMETRY_TTL)


def _query_nvidia_smi() -> Optional[Tuple[str, float, float]]:
    """(name, used GB, total GB) of the first GPU, or None without a usable nvidia-smi."""
    try:
        out = subprocess.run(
            ["nvidia-smi", "--query-gpu=name,memory.used,memory.total", "--format=csv,noheader,nounits"],
            capture_output=True, text=True, timeout=5, check=True,
        ).stdout
        name, used_mib, total_mib = [p.strip() for p in out.strip().splitlines()[0].rsplit(",", 2)]
        return name, float(used_mib) / 1024.0, float(total_mib) / 1024.0
    except Exception:
        return None


class _NvmlMemoryV2(ctypes.Structure):
    _fields_ = [("version", ctypes.c_uint), ("total", ctypes.c_ulonglong), ("reserved", ctypes.c_ulonglong),
                ("free", ctypes.c_ulonglong), ("used", ctypes.c_ulonglong)]


def _load_nvml():
    for lib_name in ("libnvidia-ml.so.1", "libnvidia-ml.so", "nvml.dll"):
        try:
            return ctypes.CDLL(lib_name)
        except OSError:
            continue
    raise OSError("libnvidia-ml not found")


class _NvmlReader:
    """GPU name and memory from libnvidia-ml, the library nvidia-smi itself reads, so a
    status poll does not fork a process every few seconds. It checks itself against
    nvidia-smi once (same name and total, used within 0.25 GB); any mismatch or missing
    symbol turns it off for good and nvidia-smi keeps being used. A runtime error backs
    off to nvidia-smi for a minute, then the library is opened again."""

    RETRY_S = 60.0
    TOLERANCE_GB = 0.25

    def __init__(self, loader: Callable[[], Any] = _load_nvml):
        self._loader = loader
        self._lock = threading.Lock()
        self._lib: Any = None
        self._handle: Any = None
        self._name = ""
        self._off = False
        self._retry_at = 0.0

    def query(self) -> Optional[Tuple[str, float, float]]:
        """(name, used GB, total GB) or None when the caller must use nvidia-smi."""
        if self._off or _mono() < self._retry_at:
            return None
        with self._lock:
            if self._off:
                return None
            try:
                if self._lib is None:
                    self._open()
                return self._read()
            except Exception:
                self._lib = None
                if not self._off:
                    self._retry_at = _mono() + self.RETRY_S
                return None

    def _open(self) -> None:
        try:
            lib = self._loader()
            mem_fn = lib.nvmlDeviceGetMemoryInfo_v2
            mem_fn.argtypes = [ctypes.c_void_p, ctypes.POINTER(_NvmlMemoryV2)]
            lib.nvmlInit_v2.restype = ctypes.c_int
            lib.nvmlDeviceGetHandleByIndex_v2.argtypes = [ctypes.c_uint, ctypes.POINTER(ctypes.c_void_p)]
            lib.nvmlDeviceGetName.argtypes = [ctypes.c_void_p, ctypes.c_char_p, ctypes.c_uint]
        except (OSError, AttributeError):
            self._off = True  # no library or too old a driver: nothing to retry
            raise
        if lib.nvmlInit_v2() != 0:
            raise OSError("nvmlInit failed")
        handle = ctypes.c_void_p()
        if lib.nvmlDeviceGetHandleByIndex_v2(0, ctypes.byref(handle)) != 0:
            raise OSError("no GPU at index 0")
        buf = ctypes.create_string_buffer(96)
        if lib.nvmlDeviceGetName(handle, buf, 96) != 0:
            raise OSError("nvmlDeviceGetName failed")
        self._lib, self._handle, self._name = lib, handle, buf.value.decode("utf-8", errors="replace").strip()
        mine = self._read()
        for attempt in range(3):  # memory may move between the two reads while a model loads
            ref = _query_nvidia_smi()
            if ref is None:
                return  # nothing to compare with; the library answered
            if (ref[0] == self._name and abs(ref[2] - mine[2]) < 0.01
                    and abs(ref[1] - mine[1]) <= self.TOLERANCE_GB):
                return
            mine = self._read()
        self._off = True
        self._lib = None
        raise OSError("nvml disagrees with nvidia-smi")

    def _read(self) -> Tuple[str, float, float]:
        mem = _NvmlMemoryV2()
        mem.version = ctypes.sizeof(_NvmlMemoryV2) | (2 << 24)
        if self._lib.nvmlDeviceGetMemoryInfo_v2(self._handle, ctypes.byref(mem)) != 0:
            raise OSError("nvmlDeviceGetMemoryInfo failed")
        return self._name, mem.used / _GB, mem.total / _GB


_NVML = _NvmlReader()


def _read_gpu() -> Optional[Tuple[str, float, float]]:
    return _NVML.query() or _query_nvidia_smi()


def _read_ram_gb() -> Tuple[float, float]:
    """(total GB, used GB) from /proc/meminfo."""
    total_kb = avail_kb = 0
    try:
        with open("/proc/meminfo", "r") as f:
            for line in f:
                if line.startswith("MemTotal:"):
                    total_kb = int(line.split()[1])
                elif line.startswith("MemAvailable:"):
                    avail_kb = int(line.split()[1])
    except Exception:
        return 0.0, 0.0
    return round(total_kb / 1024 ** 2, 1), round(max(0, total_kb - avail_kb) / 1024 ** 2, 1)


def _read_disk_gb() -> Tuple[float, float]:
    """(total GB, used GB) of the volume models are downloaded to."""
    try:
        du = shutil.disk_usage("/content" if os.path.exists("/content") else os.getcwd())
        return round(du.total / _GB, 1), round((du.total - du.free) / _GB, 1)
    except Exception:
        return 0.0, 0.0


def _build_hardware_snapshot() -> Dict[str, Any]:
    gpu = _read_gpu()
    if gpu is None:
        gpu_name, vram_used, vram_total, cu_rate = NO_GPU_NAME, 0.0, 0.0, NO_GPU_CU_RATE
    else:
        gpu_name, vram_used, vram_total = gpu[0], round(gpu[1], 2), round(gpu[2], 2)
        cu_rate = estimate_cu_burn_rate(gpu_name)
    ram_total, ram_used = _read_ram_gb()
    disk_total, disk_used = _read_disk_gb()
    return {
        "gpu_name": gpu_name,
        "vram_used_gb": vram_used,
        "vram_total_gb": vram_total,
        "cu_burn_rate_per_hour": cu_rate,
        "ram_used_gb": ram_used,
        "ram_total_gb": ram_total,
        "disk_used_gb": disk_used,
        "disk_total_gb": disk_total,
    }


def get_hardware_snapshot() -> Dict[str, Any]:
    """Telemetry at most ~2 s old; concurrent callers share one computation."""
    return dict(_HARDWARE_CELL.get(_build_hardware_snapshot))


# ==============================================================================
# Idle clock, Jupyter heartbeat, runtime release
# ==============================================================================
_LAST_JUPYTER_HEARTBEAT_TS = 0.0
_HEARTBEAT_LOCK = threading.Lock()


def _ping_local_colab_jupyter(force: bool = False) -> None:
    """Touch the VM's own Jupyter server (127.0.0.1:8080) now and then. All real traffic
    runs over Tailscale and the tunnel, so without this Colab can see a quiet container."""
    global _LAST_JUPYTER_HEARTBEAT_TS
    with _HEARTBEAT_LOCK:  # watchdog and request threads race here; one ping thread per interval
        now = time.time()
        if not force and (now - _LAST_JUPYTER_HEARTBEAT_TS) < 40.0:
            return
        _LAST_JUPYTER_HEARTBEAT_TS = now

    def _do_ping():
        opener = _local_opener()
        for ep in ("http://127.0.0.1:8080/api/kernels", "http://127.0.0.1:8080/api/status"):
            try:
                req = urllib.request.Request(ep, headers={"X-Colab-Client-Agent": "colab-cli"})
                with opener.open(req, timeout=2.0) as resp:
                    resp.read(256)
            except Exception:
                pass

    threading.Thread(target=_do_ping, daemon=True).start()


def touch_activity() -> None:
    global LAST_ACTIVE_TIME
    LAST_ACTIVE_TIME = time.time()
    _ping_local_colab_jupyter(force=False)


def idle_remaining_seconds() -> int:
    if IDLE_TIMEOUT_MINUTES <= 0:
        return -1
    idle = int(max(0.0, time.time() - LAST_ACTIVE_TIME))
    return max(0, IDLE_TIMEOUT_MINUTES * 60 - idle)


def _unassign_runtime() -> None:
    """Ask Colab to release this VM. google.colab's runtime.unassign() POSTs to the runtime
    manager at $TBE_RUNTIME_ADDR and then asks the notebook frontend to disconnect, which
    fails in a process that is not a kernel; so when the module is missing or raises, the
    same POST is made directly."""
    try:
        from google.colab import runtime
        runtime.unassign()
        return
    except Exception:
        pass
    addr = os.environ.get("TBE_RUNTIME_ADDR")
    if not addr:
        raise RuntimeError("找不到 Colab 运行时管理服务 (TBE_RUNTIME_ADDR)")
    req = urllib.request.Request(f"http://{addr}/unassign", data=b"", method="POST")
    with _local_opener().open(req, timeout=10) as resp:
        if resp.status != 200:
            raise RuntimeError(f"unassign HTTP {resp.status}")


def disconnect_colab_runtime() -> Tuple[bool, str]:
    try:
        _unassign_runtime()
        return True, "🛑 已向 Colab 发送释放运行时指令，实例即将关闭并停止扣除计算单元。"
    except Exception as e:
        return False, f"⚠️ 释放运行时失败: {e}"


# ==============================================================================
# llama-server :8081 (started by the colab_kernel runner, outside this process)
# ==============================================================================
_LOCAL_OPENER: Optional[urllib.request.OpenerDirector] = None


def _local_opener() -> urllib.request.OpenerDirector:
    """One shared no-proxy opener for loopback calls; open() keeps no per-call state, so
    threads can share it and nobody rebuilds the handler chain on every status poll."""
    global _LOCAL_OPENER
    if _LOCAL_OPENER is None:
        _LOCAL_OPENER = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    return _LOCAL_OPENER


_ALIAS_MEMO: Tuple[float, str] = (0.0, "")  # (when /v1/models last answered, alias)
_ALIAS_RECHECK_S = 10.0


class LlmState(str, Enum):
    """`llm_server.state` in the status."""

    OFF = "off"
    STARTING = "starting"
    READY = "ready"
    STUCK = "stuck"


class Answer(Enum):
    """What :8081 said to one GET /health."""

    READY = "ready"
    LOADING = "loading"  # 503
    SILENT = "silent"  # nothing within the timeout
    NONE = "none"  # refused, or something that serves no model


class Probe(NamedTuple):
    answer: Answer
    served_alias: str = ""
    model_id: str = ""

    @property
    def mode_label(self) -> str:
        return f"{self.served_alias or '未知模型'} · 256K (:8081)"


HEALTH_TIMEOUT_S = 1.2
SLOTS_TIMEOUT_S = 2.0


def _ask_8081_health() -> Answer:
    """Strata's HTTP shell answers 200 with loaded=false while its engine is unloaded or crashed."""
    try:
        with _local_opener().open("http://127.0.0.1:8081/health", timeout=HEALTH_TIMEOUT_S) as resp:
            if resp.status != 200:
                return Answer.NONE
            raw = resp.read().decode("utf-8", errors="replace")
    except urllib.error.HTTPError as e:
        e.close()
        return Answer.LOADING if e.code == 503 else Answer.NONE
    except Exception as e:  # a timeout comes bare from a read, and wrapped in a URLError from a connect
        return Answer.SILENT if isinstance(getattr(e, "reason", e), TimeoutError) else Answer.NONE
    try:
        body = json.loads(raw)
    except ValueError:
        return Answer.READY
    return Answer.NONE if isinstance(body, dict) and body.get("loaded") is False else Answer.READY


def _probe_kernel_llama_8081() -> Probe:
    """Is the colab_kernel inference server (llama-server or Strata) up on :8081, and which model does it serve?

    /health is asked every time; the alias from /v1/models is re-read only every _ALIAS_RECHECK_S
    while /health keeps answering. Swapping models goes through a stop and a start, which /health
    sees, and load/unload in this server forget the memo. Neither request runs inference."""
    global _ALIAS_MEMO
    answer = _ask_8081_health()
    if answer is not Answer.READY:
        _ALIAS_MEMO = (0.0, "")
        return Probe(answer)
    memo_at, memo_alias = _ALIAS_MEMO
    if memo_alias and _mono() - memo_at < _ALIAS_RECHECK_S:
        alias = memo_alias
    else:
        alias = ""
        try:
            with _local_opener().open("http://127.0.0.1:8081/v1/models", timeout=1.5) as m_resp:
                data = json.loads(m_resp.read().decode("utf-8", errors="replace")).get("data") or []
                if data and data[0].get("id"):
                    alias = str(data[0]["id"])
                    _ALIAS_MEMO = (_mono(), alias)
        except Exception:
            pass
    # An alias that is not in the runners file stays unknown ("" model_id): never a guess at
    # one of the known models, which would make a load of that model look already done.
    return Probe(answer, alias, runner_alias_to_id().get(alias, ""))


LLM_PGID_FILE = "/content/.llm_8081.pgid"
PROC_DIR = "/proc"


def _llm_8081_pgid() -> int:
    """The process group the runner recorded for its server, 0 without one."""
    try:
        with open(LLM_PGID_FILE, "r", encoding="utf-8") as f:
            pgid = int(f.read().strip())
    except (OSError, ValueError):
        return 0
    return pgid if pgid > 1 and hasattr(os, "getpgrp") and pgid != os.getpgrp() else 0


def _is_llm_8081(argv: List[str]) -> bool:
    name = os.path.basename(argv[0])
    return ((name == "llama-server" and "8081" in argv) or (name == "strata" and "--pack" in argv)
            or ("8081" in argv and any(arg.endswith("serve/server.py") for arg in argv)))


def _llm_8081_pids() -> List[int]:
    """The processes behind :8081: the recorded group, and what else looks like an inference
    server of it. One that has exited but was not reaped yet does not count."""
    pgid, pids = _llm_8081_pgid(), []
    try:
        names = os.listdir(PROC_DIR)
    except OSError:
        return []  # no Linux: only in tests
    for name in names:
        if not name.isdigit():
            continue
        try:
            with open(f"{PROC_DIR}/{name}/stat", "r", encoding="utf-8", errors="replace") as f:
                state, _, group = f.read().rpartition(")")[2].split()[:3]
            with open(f"{PROC_DIR}/{name}/cmdline", "rb") as f:
                argv = f.read().decode("utf-8", errors="replace").split("\0")
        except (OSError, ValueError):
            continue  # it ended meanwhile
        if state not in ("Z", "X") and ((pgid and int(group) == pgid) or _is_llm_8081(argv)):
            pids.append(int(name))
    return pids


# Live :8081 activity. Web UI / Magpie / MCP traffic reaches llama-server over Tailscale
# and never passes through this server, so the idle watchdog has to sample /slots itself
# (same rule as colab-gpu-llm-service's colab_keepalive.py).
LLM_8081_STATE: Dict[str, Any] = {
    "state": LlmState.OFF,  # as of the last probe; llm_state() is what to show
    "alias": "",
    "model_id": "",
    "slots_total": 0,
    "slots_busy": 0,
    "n_ctx_per_slot": 0,
    "tokens_seen": 0,
    "last_active_ts": 0.0,
    "checked_ts": 0.0,
}
_LLM_8081_FINGERPRINT: Optional[Tuple[int, Tuple[str, ...]]] = None
_SLOT_TOKEN_KEYS = ("n_past", "n_decoded", "n_prompt_tokens")
# id_task: llama-server gives every completion a new task id (health, models and slots
# queries do not), so two identical short requests between samples still count.
_SLOT_TIME_KEYS = ("id_task", "last_request_time", "t_last_used", "last_used")


def _is_strata_slots(slots: List[Any]) -> bool:
    """True when /slots matches Strata's shape (n_prompt_tokens present, no n_past or id_task)."""
    return bool(slots) and all(
        isinstance(s, dict) and "n_prompt_tokens" in s and "n_past" not in s and "id_task" not in s
        for s in slots
    )


def _sample_strata_v1_status() -> Tuple[bool, List[str]]:
    """Best-effort read of Strata's GET /v1/status activity counters (ignored on llama.cpp / errors)."""
    try:
        with _local_opener().open("http://127.0.0.1:8081/v1/status", timeout=1.5) as resp:
            if getattr(resp, "status", 200) != 200:
                return False, []
            data = json.loads(resp.read().decode("utf-8", errors="replace"))
    except Exception:
        return False, []
    if not isinstance(data, dict):
        return False, []
    act = data.get("activity")
    if not isinstance(act, dict):
        return False, []
    in_flight = bool((act.get("in_flight") or 0) > 0)
    stamps: List[str] = []
    if isinstance(act.get("requests"), (int, float)):
        stamps.append("req:" + str(int(act["requests"])))
    if act.get("last_request_at") not in (None, ""):
        stamps.append("at:" + str(act["last_request_at"]))
    return in_flight, stamps


def _sample_llama_8081_slots() -> bool:
    """Sample :8081 /slots (and Strata /v1/status when /slots lacks per-request stamps). True when
    it shows inference since the previous sample: a busy slot, a moved token counter, a changed
    request stamp, or the first answer after the server appears."""
    global _LLM_8081_FINGERPRINT
    now = time.time()
    LLM_8081_STATE["checked_ts"] = now
    try:
        with _local_opener().open("http://127.0.0.1:8081/slots", timeout=SLOTS_TIMEOUT_S) as resp:
            slots = json.loads(resp.read().decode("utf-8", errors="replace"))
    except Exception:
        # Keep the last fingerprint: a flapping :8081 must not count as activity on every
        # recovery and hold the VM past the idle limit.
        LLM_8081_STATE.update(slots_total=0, slots_busy=0)
        return False
    if isinstance(slots, dict):
        slots = slots.get("slots") or slots.get("data") or []
    if not isinstance(slots, list):
        slots = []
    busy, tokens, stamps, n_ctx = 0, 0, [], 0
    for slot in slots:
        if not isinstance(slot, dict):
            continue
        if slot.get("is_processing"):
            busy += 1
        for key in _SLOT_TOKEN_KEYS:
            val = slot.get(key)
            if isinstance(val, (int, float)):
                tokens += int(val)
                break
        for key in _SLOT_TIME_KEYS:
            val = slot.get(key)
            if val not in (None, ""):
                stamps.append(str(val))
        if isinstance(slot.get("n_ctx"), (int, float)):
            n_ctx = max(n_ctx, int(slot["n_ctx"]))
    if _is_strata_slots(slots):
        st_busy, st_stamps = _sample_strata_v1_status()
        if st_busy and busy == 0:
            busy = 1
        stamps.extend(st_stamps)
    fp = (tokens, tuple(stamps))
    active = busy > 0 or _LLM_8081_FINGERPRINT is None or fp != _LLM_8081_FINGERPRINT
    _LLM_8081_FINGERPRINT = fp
    if active:
        LLM_8081_STATE["last_active_ts"] = now
    LLM_8081_STATE.update(
        slots_total=len(slots),
        slots_busy=busy,
        n_ctx_per_slot=n_ctx,
        tokens_seen=tokens,
    )
    return active


LOADED_MODEL_IDS: List[str] = []  # at most one: whatever :8081 serves, as of the last probe
_PROBE_CELL = _TTLCell(2.0)


LLM_STUCK_S = 30.0  # only silence counts: during a long prompt /health still answers
_SILENT_SINCE: Optional[float] = None


def _state_after(answer: Answer, asked_at: float) -> LlmState:
    """The state of :8081 once it gave this answer to a question asked at asked_at."""
    global _SILENT_SINCE
    if answer is not Answer.SILENT:
        _SILENT_SINCE = None
        return {Answer.READY: LlmState.READY, Answer.LOADING: LlmState.STARTING, Answer.NONE: LlmState.OFF}[answer]
    if not _llm_8081_pids():
        _SILENT_SINCE = None
        return LlmState.OFF
    if _SILENT_SINCE is None:
        _SILENT_SINCE = asked_at
    if _mono() - _SILENT_SINCE >= LLM_STUCK_S:
        return LlmState.STUCK
    before = LLM_8081_STATE["state"]  # too early to tell: what it was
    return LlmState.STARTING if before is LlmState.OFF else before


def _apply_kernel_8081_probe() -> Optional[Probe]:
    """Probe :8081 and settle what status shows; the probe when a model serves, else None."""
    asked_at = _mono()
    probe = _probe_kernel_llama_8081()
    LLM_8081_STATE["state"] = _state_after(probe.answer, asked_at)
    if probe.answer is Answer.SILENT and LLM_8081_STATE["state"] is not LlmState.OFF:
        return None  # which model is silent is known from before
    LLM_8081_STATE.update(alias=probe.served_alias, model_id=probe.model_id)
    ident = probe.model_id or probe.served_alias  # a model outside the runners file is listed by alias
    LOADED_MODEL_IDS[:] = [ident] if ident else []  # one assignment: a status reader never sees it half-built
    return probe if probe.answer is Answer.READY else None


def _sync_kernel_8081_to_loaded_runtimes() -> Optional[Probe]:
    """Probe :8081 now (load and unload decide on this) and refresh what status shows."""
    global _ALIAS_MEMO
    _ALIAS_MEMO = (0.0, "")
    return _PROBE_CELL.get(_apply_kernel_8081_probe, force=True)


def reset_status_caches() -> None:
    """Forget every cached status input (tests; also safe at runtime)."""
    global _ALIAS_MEMO
    _ALIAS_MEMO = (0.0, "")
    _PROBE_CELL.invalidate()
    _HARDWARE_CELL.invalidate()
    _RUNNER_ALIAS_MEMO.update(sig=None, map={})


def is_loading_model() -> bool:
    return TASK_STATE["is_downloading"] or TASK_STATE["is_loading_vram"]


def llm_state() -> LlmState:
    return LlmState.STARTING if is_loading_model() else LLM_8081_STATE["state"]


def get_llm_8081_status() -> Dict[str, Any]:
    state = llm_state()
    st = {**LLM_8081_STATE, "state": state.value, "online": state is LlmState.READY}
    last = float(st.pop("last_active_ts") or 0.0)
    st["last_active_age_s"] = int(time.time() - last) if last > 0 else -1
    st.pop("checked_ts", None)
    st["mcp_bridge"] = get_mcp_bridge_status()
    return st


# ==============================================================================
# MCP bridge: the WebUI's MCP server entry is http://127.0.0.1:3426/mcp with useProxy, so
# llama-server connects to 127.0.0.1:3426 on this VM, which must be forwarded through
# tailscaled's SOCKS5 to the local MCP bridge on the user's PC. colab_kernel's boot script
# starts that forwarder as a thread, which only survives inside a long-lived Jupyter kernel;
# the runner here is a subprocess that exits. The forwarder therefore runs as its own
# detached process (MCP_BRIDGE_SCRIPT), so redeploying this server does not cut MCP either.
# ==============================================================================
MCP_BRIDGE_STATE: Dict[str, Any] = {
    "listening": False,
    "owner": "",  # "proc" = our forwarder process, "external" = e.g. a notebook kernel
    "reachable": None,  # end-to-end check through the bridge to the PC
    "checked_ts": 0.0,
    "error": "",
}
MCP_BRIDGE_PATH = "/content/colab_yoga_mcp_bridge.py"
MCP_BRIDGE_LOG = "/content/colab_yoga_mcp_bridge.log"
_MCP_TARGET_RE = re.compile(r"inet_aton\(\"([0-9.]+)\"\)\s*\+\s*struct\.pack\('>H',\s*(\d+)\)")
_MCP_VAR_IP_RE = re.compile(r"""LOCAL_MCP_IP\s*=\s*["']([0-9.]+)["']""")
_MCP_VAR_PORT_RE = re.compile(r"""inet_aton\(LOCAL_MCP_IP\)\s*\+\s*struct\.pack\(['"]>H['"],\s*(\d+)\)""")
_MCP_SOCKS_RE = re.compile(r"--socks5-server=localhost:(\d+)")

MCP_BRIDGE_SCRIPT = r'''"""Colab-yoga MCP forwarder: 127.0.0.1:<port> -> tailscaled SOCKS5 -> <pc_ip>:<port>.
Usage: python colab_yoga_mcp_bridge.py PC_IP PORT SOCKS_PORT"""
import socket
import struct
import sys
import threading
import time

BUF = 65536


def recv_exact(sock, n):
    buf = b""
    while len(buf) < n:
        chunk = sock.recv(n - len(buf))
        if not chunk:
            raise OSError("connection closed during SOCKS handshake")
        buf += chunk
    return buf


def tune(sock):
    """Small JSON-RPC messages must not wait on Nagle + delayed ACK; keepalive lets a vanished
    peer (the PC going offline) end the connection instead of holding its threads forever."""
    try:
        sock.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
        sock.setsockopt(socket.SOL_SOCKET, socket.SO_KEEPALIVE, 1)
        for name, val in (("TCP_KEEPIDLE", 60), ("TCP_KEEPINTVL", 15), ("TCP_KEEPCNT", 4)):
            opt = getattr(socket, name, None)
            if opt is not None:
                sock.setsockopt(socket.IPPROTO_TCP, opt, val)
    except OSError:
        pass


def socks5_connect(ip, port, socks_port, timeout=10.0):
    up = socket.create_connection(("127.0.0.1", socks_port), timeout=timeout)
    try:
        up.sendall(bytes([5, 1, 0]))
        if recv_exact(up, 2) != bytes([5, 0]):
            raise OSError("SOCKS5 auth refused")
        up.sendall(bytes([5, 1, 0, 1]) + socket.inet_aton(ip) + struct.pack(">H", port))
        rep = recv_exact(up, 10)
        if rep[1] != 0:
            raise OSError("SOCKS5 connect refused (code %d)" % rep[1])
    except Exception:
        up.close()
        raise
    up.settimeout(None)
    tune(up)
    return up


def close_quietly(sock):
    # shutdown first: on Linux close() alone does not wake a thread blocked in recv on it.
    try:
        sock.shutdown(socket.SHUT_RDWR)
    except Exception:
        pass
    try:
        sock.close()
    except Exception:
        pass


class Link:
    """Two sockets and their two directions. A clean end of one direction is passed on as a
    half-close so the other side can still finish its answer; the sockets are closed when
    both directions are done, or at once when either fails."""

    def __init__(self, cli, up):
        self.cli, self.up = cli, up
        self.open_directions = 2
        self.lock = threading.Lock()

    def pipe(self, a, b):
        buf = bytearray(BUF)
        view = memoryview(buf)
        try:
            while True:
                n = a.recv_into(buf)
                if not n:
                    break
                b.sendall(view[:n])
        except Exception:
            close_quietly(self.cli)
            close_quietly(self.up)
            return
        try:
            b.shutdown(socket.SHUT_WR)
        except Exception:
            pass
        with self.lock:
            self.open_directions -= 1
            finished = self.open_directions == 0
        if finished:
            close_quietly(self.cli)
            close_quietly(self.up)


def pipe(a, b):
    """One direction of an unpaired pair (kept for callers that wire sockets themselves)."""
    Link(a, b).pipe(a, b)


def handle(cli, ip, port, socks_port):
    try:
        up = socks5_connect(ip, port, socks_port)
    except Exception as e:
        print("connect failed:", e, flush=True)
        close_quietly(cli)
        return
    tune(cli)
    link = Link(cli, up)
    # This thread carries one direction itself: two threads per connection, not three.
    threading.Thread(target=link.pipe, args=(up, cli), name="mcp-pipe", daemon=True).start()
    link.pipe(cli, up)


def serve(srv, ip, port, socks_port):
    while True:
        try:
            cli, _ = srv.accept()
        except OSError:
            if srv.fileno() == -1:
                return  # listener closed
            time.sleep(0.1)  # e.g. out of file descriptors: keep serving once there is room
            continue
        threading.Thread(target=handle, args=(cli, ip, port, socks_port), name="mcp-conn", daemon=True).start()


if __name__ == "__main__":
    ip, port, socks_port = sys.argv[1], int(sys.argv[2]), int(sys.argv[3])
    srv = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    srv.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    srv.bind(("127.0.0.1", port))
    srv.listen(128)
    print("listening on 127.0.0.1:%d" % port, flush=True)
    serve(srv, ip, port, socks_port)
'''


_MCP_TARGET_MEMO: Dict[str, Any] = {"sig": None, "target": None}


def _kernel_mcp_target() -> Optional[Tuple[str, int, int]]:
    """(pc_tailscale_ip, mcp_port, socks_port) as written into the colab_kernel boot scripts.

    The runners file holds every model's boot script, and the watchdog asks every tick, so
    the parsed answer is kept until the file's mtime or size changes."""
    try:
        st = os.stat(RUNNERS_FILE)
    except OSError:
        return None
    sig = (RUNNERS_FILE, st.st_mtime_ns, st.st_size)
    if _MCP_TARGET_MEMO["sig"] == sig:
        return _MCP_TARGET_MEMO["target"]
    target = _parse_mcp_target()
    _MCP_TARGET_MEMO.update(sig=sig, target=target)
    return target


def _parse_mcp_target() -> Optional[Tuple[str, int, int]]:
    try:
        with open(RUNNERS_FILE, "r", encoding="utf-8") as rf:
            runners = json.load(rf)
    except Exception:
        return None
    for info in runners.values():
        code = str((info or {}).get("code") or "")
        m = _MCP_TARGET_RE.search(code)
        if m:
            s = _MCP_SOCKS_RE.search(code)
            return m.group(1), int(m.group(2)), int(s.group(1)) if s else 1055
        ip_m = _MCP_VAR_IP_RE.search(code)
        port_m = _MCP_VAR_PORT_RE.search(code) if ip_m else None
        if ip_m and port_m:
            s = _MCP_SOCKS_RE.search(code)
            return ip_m.group(1), int(port_m.group(1)), int(s.group(1)) if s else 1055
    return None


def _port_listening(port: int) -> bool:
    try:
        socket.create_connection(("127.0.0.1", port), timeout=2).close()
        return True
    except OSError:
        return False


_MCP_BRIDGE_LOCK = threading.Lock()  # the watchdog and the end of a load both look after the forwarder


def _ensure_mcp_bridge() -> None:
    """Idempotent: make sure something listens on 127.0.0.1:<mcp_port> on this VM; if not,
    start the forwarder as a detached process that outlives this server, and test it."""
    target = _kernel_mcp_target()
    if target is None:
        return
    with _MCP_BRIDGE_LOCK:
        started = _start_mcp_bridge_if_missing(target)
    if started:
        _mcp_bridge_selftest()


def _ensure_mcp_bridge_soon() -> None:
    """In the background: starting and testing it takes seconds, and no model waits for it."""
    threading.Thread(target=_ensure_mcp_bridge, daemon=True).start()


def _start_mcp_bridge_if_missing(target: Tuple[str, int, int]) -> bool:
    ip, port, socks_port = target
    if _port_listening(port):
        if not MCP_BRIDGE_STATE["listening"]:
            MCP_BRIDGE_STATE.update(listening=True, owner=MCP_BRIDGE_STATE["owner"] or "external")
        return False
    try:
        with open(MCP_BRIDGE_PATH, "w", encoding="utf-8", newline="\n") as f:
            f.write(MCP_BRIDGE_SCRIPT)
        with open(MCP_BRIDGE_LOG, "a", newline="\n") as log:  # the child keeps its own copy of the handle
            subprocess.Popen(
                [sys.executable, "-u", MCP_BRIDGE_PATH, ip, str(port), str(socks_port)],
                stdout=log,
                stderr=subprocess.STDOUT,
                stdin=subprocess.DEVNULL,
                start_new_session=True,
            )
    except Exception as e:
        MCP_BRIDGE_STATE.update(listening=False, error=str(e)[:160])
        return False
    for _ in range(20):
        if _port_listening(port):
            break
        time.sleep(0.25)
    ok = _port_listening(port)
    MCP_BRIDGE_STATE.update(listening=ok, owner="proc" if ok else "", error="" if ok else "forwarder did not start")
    if ok:
        print(f"[MCP 桥] 已在 127.0.0.1:{port} 常驻（独立进程），经 Tailscale 转发到本机 MCP 服务", flush=True)
    return ok


def _mcp_bridge_selftest() -> None:
    """End-to-end: through the bridge to the PC's MCP server (it answers GET /mcp with 4xx)."""
    target = _kernel_mcp_target()
    MCP_BRIDGE_STATE["checked_ts"] = time.time()
    if target is not None:
        MCP_BRIDGE_STATE["listening"] = _port_listening(target[1])
    if target is None or not MCP_BRIDGE_STATE["listening"]:
        MCP_BRIDGE_STATE["reachable"] = None
        return
    try:
        s = socket.create_connection(("127.0.0.1", target[1]), timeout=8)
        try:
            s.settimeout(8)
            s.sendall(b"GET /mcp HTTP/1.0\r\nHost: 127.0.0.1\r\n\r\n")
            head = s.recv(64)
        finally:
            s.close()
        ok = head.startswith(b"HTTP/")
        MCP_BRIDGE_STATE.update(reachable=ok, error="" if ok else "no HTTP reply from the PC")
    except Exception as e:
        MCP_BRIDGE_STATE.update(reachable=False, error=str(e)[:160] or type(e).__name__)


def get_mcp_bridge_status() -> Dict[str, Any]:
    st = {k: MCP_BRIDGE_STATE[k] for k in ("listening", "owner", "reachable", "error")}
    # The same target _ensure_mcp_bridge forwards to: without one (no local_tailscale_ip in the
    # runners) nothing is forwarded, which is a choice, not a fault.
    st["configured"] = bool(_kernel_mcp_target())
    checked = float(MCP_BRIDGE_STATE["checked_ts"] or 0.0)
    st["checked_age_s"] = int(time.time() - checked) if checked > 0 else -1
    return st


# ==============================================================================
# Model boot: the colab_kernel runner script (download, template patch, llama-server :8081)
# ==============================================================================
TASK_STATE: Dict[str, Any] = {
    "model_id": "",
    "is_downloading": False,
    "is_loading_vram": False,
    "progress": 0.0,
    "message": "等待检查模型状态...",
}
_LOAD_LOCK = threading.Lock()  # held by the worker thread for the whole boot
# An unload holds this from its first look to its last word, the start of a load only while it
# takes _LOAD_LOCK and starts the thread: so neither meets the other half done. The thread that
# loads never takes it, since an unload waits for that thread.
_CONTROL_LOCK = threading.Lock()
CONTROL_WAIT_S = 10.0  # for an unload to be through, before a load is refused
LOAD_STOP_WAIT_S = 10.0  # for a cancelled load to end
# The boot script being waited for ("proc"), and one whose model already serves while it still
# warms it up and gives memory back ("finishing"). Changed only under _RUNNER_LOCK, so that a
# cancel finds the script in one of the two.
_RUNNER: Dict[str, Any] = {"proc": None, "finishing": None, "cancelled": False}
_RUNNER_LOCK = threading.Lock()
_READY_BANNER = "总启动耗时"
_PROGRESS_RE = re.compile(r"并发下载进度:\s*(\d+)%")


def _clamp_context_length(val: Optional[int]) -> int:
    try:
        v = int(val) if val is not None else CONTEXT_LENGTH
    except Exception:
        v = CONTEXT_LENGTH
    if v <= 0:
        v = CONTEXT_LENGTH
    return max(4096, min(262144, v))


LLM_STOP_WAIT_S = 10.0  # for a server told to stop, before it is killed


def _llm_8081_gone_within(seconds: float) -> bool:
    deadline = _mono() + seconds
    while _llm_8081_pids():
        if _mono() >= deadline:
            return False
        time.sleep(0.1)
    return True


def _kill_llama_8081() -> None:
    """Stop whichever inference server owns :8081 (llama-server, Strata, or its recorded process
    group) and return once its processes are gone, and with them their VRAM and files."""
    pgid = _llm_8081_pgid()
    if pgid:
        try:
            os.killpg(pgid, signal.SIGTERM)
        except OSError:
            pass  # gone already
    for pattern in ("llama-server.*8081", "serve/server.py.*8081", "strata.*--pack"):
        subprocess.run(["pkill", "-f", pattern], check=False)
    if not _llm_8081_gone_within(LLM_STOP_WAIT_S):
        print(f"[显存管理] :8081 上的推理服务 {LLM_STOP_WAIT_S:.0f} 秒内没有退出，强制结束", flush=True)
        for pid in _llm_8081_pids():
            try:
                os.kill(pid, signal.SIGKILL)
            except OSError:
                pass  # gone meanwhile
        if not _llm_8081_gone_within(5.0):
            print("[显存管理] ⚠️ 强制结束后 :8081 的进程仍在", flush=True)
    try:
        os.remove(LLM_PGID_FILE)
    except OSError:
        pass


def _stop_script(proc: Any) -> None:
    """End a boot script and what it started in its group (the download pool, curl). That may
    outlive the script and hold its output open, so the group is signalled also when the script
    itself is gone; the wait is only for the script."""
    for sig in ("SIGTERM", "SIGKILL"):
        try:
            os.killpg(proc.pid, getattr(signal, sig))
        except AttributeError:
            proc.terminate()  # Windows: only in tests
        except OSError:
            pass  # gone meanwhile
        try:
            proc.wait(timeout=5)
        except subprocess.TimeoutExpired:
            pass


def _end_what_a_dead_script_left() -> None:
    """A script that died and left a child with its output would never end for who reads it."""
    for proc in (_RUNNER["proc"], _RUNNER["finishing"]):
        if proc is not None and proc.poll() is not None:
            _stop_script(proc)


def _stop_finishing_script() -> None:
    with _RUNNER_LOCK:
        proc, _RUNNER["finishing"] = _RUNNER["finishing"], None
    if proc is not None:
        _stop_script(proc)


def _follow_finishing_script(proc: Any, name: str) -> None:
    """Read on what a script says after its model serves. How it ends no longer matters to the load."""
    _ensure_mcp_bridge_soon()
    for line in proc.stdout:
        if line.strip():
            print(line.rstrip("\r\n"), flush=True)
    rc = proc.wait()
    proc.stdout.close()
    with _RUNNER_LOCK:
        by_itself = _RUNNER["finishing"] is proc
        if by_itself:
            _RUNNER["finishing"] = None
    if rc != 0 and by_itself:
        print(f"⚠️ {name} 的启动脚本在收尾时出错退出 (exit={rc})，模型不受影响", flush=True)
    # Until now the script's own MCP forwarder thread may have held the port.
    _ensure_mcp_bridge()


# What the disk holds: slug -> {"root", "used"} of every model loaded on this runtime. In a file,
# since the weights outlive this server, and may outlive the model's place in the runners file.
MODELS_FILE = "/content/colab_yoga_models.json"
RAM_DISKS = ("/dev/shm", "/var/colab")
KEEP_FREE_BYTES = 30 * _GB  # beside its weights a boot needs room for the engine, a Strata pack and logs


def _read_models_on_disk() -> Dict[str, Dict[str, Any]]:
    try:
        with open(MODELS_FILE, "r", encoding="utf-8") as f:
            return {str(slug): {"root": str(m["root"]), "used": float(m["used"])} for slug, m in json.load(f).items()}
    except FileNotFoundError:
        return {}
    except (OSError, ValueError, TypeError, KeyError, AttributeError) as e:
        print(f"[磁盘] {MODELS_FILE} 读不出来，重新记录: {e}", flush=True)
        return {}


def _model_files(info: Dict[str, Any]) -> List[Tuple[str, int]]:
    """(path, size) of a runner's files, where its boot script puts them."""
    return [(os.path.join(info["root_dir"], f.get("local_subdir") or "", os.path.basename(f["name"])), int(f["size"]))
            for f in info.get("files") or []]


def _bytes_on_disk(path: str) -> int:
    """What a file really occupies, following a link; -1 without one."""
    try:
        st = os.stat(path)
    except OSError:
        return -1
    return st.st_blocks * 512 if hasattr(st, "st_blocks") else st.st_size


class LoadCancelled(Exception):
    pass


def _stop_if_cancelled() -> None:
    if _RUNNER["cancelled"]:
        raise LoadCancelled


def _delete_tree(root: str) -> None:
    """Delete a folder, file by file: a model is tens of GB, and a cancel need not wait for all."""
    for folder, _, names in os.walk(root):
        for name in names:
            _stop_if_cancelled()
            try:
                os.remove(os.path.join(folder, name))
            except OSError:
                pass  # as rmtree below
    shutil.rmtree(root, ignore_errors=True)


def _drop_unfinished_files(info: Dict[str, Any]) -> int:
    """Delete the files of a model that are not complete; the bytes it still has to download.

    The boot script gives a file its full size before the first byte arrives and later takes
    one of the right size for downloaded, so what a cancelled download leaves must go."""
    missing = 0
    for path, size in _model_files(info):
        if _bytes_on_disk(path) >= size and os.path.getsize(path) == size:
            continue
        missing += size
        for leftover in (os.path.realpath(path), path):  # the copy on the RAM disk, then the link to it
            if os.path.lexists(leftover):
                _stop_if_cancelled()
                os.remove(leftover)
    return missing


def _make_room_for(target_id: str, runners: Dict[str, Any], served_id: str) -> None:
    """Clear what the target cannot have beside it: the other models' copies on the RAM disks
    always, their files on disk only as far as space needs it, least recently used first.
    Raises LoadCancelled between two files once the load is cancelled.
    A model that left the list goes too. llama-dist, the engine, moves on to the target."""
    now = time.time()
    models = _read_models_on_disk()
    for slug, info in runners.items():
        models[slug] = {"root": info["root_dir"], "used": models.get(slug, {}).get("used", 0.0)}
    for slug in (served_id, target_id):
        if slug in models:
            models[slug]["used"] = now
    target_root = models[target_id]["root"]
    others = {slug: m for slug, m in models.items() if m["root"] != target_root}
    for slug, m in others.items():
        for base in RAM_DISKS:
            _delete_tree(os.path.join(base, slug))
        for dist_name in ("llama-dist", "strata-dist"):
            old_dist, new_dist = os.path.join(m["root"], dist_name), os.path.join(target_root, dist_name)
            if os.path.isdir(old_dist) and not os.path.exists(new_dist):
                _stop_if_cancelled()
                shutil.move(old_dist, new_dist)
        if slug in runners:
            _drop_unfinished_files(runners[slug])
        else:
            _delete_tree(m["root"])
    missing = _drop_unfinished_files(runners[target_id])
    for _, slug in sorted((m["used"], slug) for slug, m in others.items() if os.path.isdir(m["root"])):
        if shutil.disk_usage(target_root).free - missing >= KEEP_FREE_BYTES:
            break
        print(f"[磁盘] 空间不够，删除最久没用的 {model_display_name(slug)} 的本地文件", flush=True)
        _delete_tree(models[slug]["root"])
    try:
        write_json(MODELS_FILE, {slug: m for slug, m in models.items() if os.path.isdir(m["root"])})
    except OSError as e:
        print(f"[磁盘] 写不了 {MODELS_FILE}: {e}", flush=True)


def _read_runners() -> Dict[str, Any]:
    with open(RUNNERS_FILE, "r", encoding="utf-8") as rf:
        return json.load(rf)


def _loaded(name: str, probe: Probe) -> Tuple[bool, str]:
    msg = f"{name} 已装载至显存，模型服务已就绪 ({probe.mode_label})。"
    TASK_STATE.update(progress=1.0, message=msg)
    return True, msg


def _run_kernel_llm_boot(target_id: str, hf_token: str = "", *, runners: Optional[dict] = None) -> Tuple[bool, str]:
    """Run the one-click boot script exported by colab_kernel.py: parallel download, chat
    template patch, llama-server :8081, the Tailscale Service and the local MCP forwarder.

    Done as soon as the script says so and :8081 serves; it may go on finishing after that."""
    if runners is None:
        try:
            runners = _read_runners()
        except FileNotFoundError:
            return False, f"未找到 {RUNNERS_FILE}，请同步模型清单。"
        except (OSError, ValueError):
            return False, "无法读取云端模型清单，请重新同步后再加载。"
    if not isinstance(runners, dict) or target_id not in runners:
        return False, f"colab_kernel_runners.json 中未包含 {target_id}"

    info = runners[target_id]
    if not isinstance(info, dict) or not all(isinstance(info.get(k), str) and info[k].strip() for k in ("root_dir", "code")):
        return False, "模型清单缺少目录或启动脚本，请重新导出后再加载。"
    name = model_display_name(target_id)
    was_cancelled = False, f"{name} 装载已取消。"
    probe = _probe_kernel_llama_8081()
    if probe.answer is Answer.READY and probe.model_id == target_id:
        _sync_kernel_8081_to_loaded_runtimes()
        msg = f"{name} 已在 :8081 运行并就绪（{probe.mode_label}）！"
        _ensure_mcp_bridge_soon()
        TASK_STATE.update(progress=1.0, message=msg)
        return True, msg

    TASK_STATE.update(progress=0.08, message=f"正在通过 colab_kernel 32 路通道下载并装载 {name}...")
    try:
        _stop_finishing_script()
        if probe.answer is not Answer.NONE or _llm_8081_pids():
            _kill_llama_8081()
        os.makedirs(info["root_dir"], exist_ok=True)
        _make_room_for(target_id, runners, probe.model_id)

        env = os.environ.copy()
        env["PYTHONIOENCODING"] = "utf-8"
        if hf_token and hf_token.strip():
            env["HF_TOKEN"] = hf_token.strip()
        with _RUNNER_LOCK:
            if _RUNNER["cancelled"]:
                return was_cancelled
            proc = _RUNNER["proc"] = subprocess.Popen(
                [sys.executable, "-u", "-c", info["code"]],
                env=env,
                stdout=subprocess.PIPE,
                stderr=subprocess.STDOUT,
                text=True,
                encoding="utf-8",
                errors="replace",
                bufsize=1,
                start_new_session=True,  # own process group, so unload can stop its download pool too
            )
        assert proc.stdout is not None
        banner = False
        for raw_line in proc.stdout:
            ln = raw_line.rstrip("\r\n")
            if not ln:
                continue
            print(ln, flush=True)
            TASK_STATE["message"] = ln
            m_pct = _PROGRESS_RE.search(ln)
            if m_pct:
                TASK_STATE["progress"] = round(0.10 + 0.65 * (int(m_pct.group(1)) / 100.0), 2)
            elif "生成 Strata 兼容稠密包" in ln:
                TASK_STATE["progress"] = 0.78
            elif "加载 " in ln and " 到 GPU" in ln:
                TASK_STATE["progress"] = 0.82
            elif _READY_BANNER in ln:
                TASK_STATE["progress"] = 0.98
                banner = True
            k_now = _sync_kernel_8081_to_loaded_runtimes() if banner else None
            if k_now is None:
                continue
            with _RUNNER_LOCK:
                if _RUNNER["cancelled"]:
                    continue  # it is being stopped: its output ends in a moment
                _RUNNER.update(proc=None, finishing=proc)
            threading.Thread(target=_follow_finishing_script, args=(proc, name), daemon=True).start()
            return _loaded(name, k_now)
        rc = proc.wait()
        proc.stdout.close()
        if _RUNNER["cancelled"]:
            return was_cancelled
        k_now = _sync_kernel_8081_to_loaded_runtimes()
        if rc != 0 and not (banner and k_now):
            return False, f"{name} 启动失败 (exit={rc})，请查看实时控制台日志。"
        if not k_now:
            return False, f"{name} 脚本已退出但 :8081 未就绪，请检查日志。"
        if rc != 0:
            print(f"⚠️ {name} 的启动脚本在就绪后出错退出 (exit={rc})，模型不受影响", flush=True)
        # The boot script's own MCP forwarder thread died with it; host it here.
        _ensure_mcp_bridge_soon()
        return _loaded(name, k_now)
    except LoadCancelled:
        return was_cancelled
    except Exception as e:
        err = f"{name} 启动异常: {e}"
        TASK_STATE["message"] = err
        return False, err
    finally:
        with _RUNNER_LOCK:
            _RUNNER["proc"] = None
        touch_activity()


class LoadStart(Enum):
    """What came of asking for a load."""

    STARTED = "started"
    SAME = "same"  # a retry of the same load
    CHANGED = "changed"  # a different model list than the one the caller used
    BUSY = "busy"  # another load runs, and goes on
    STOPPING = "stopping"  # an unload is not through, or the load it cancelled has not ended


def _end_load() -> None:
    with _RUNNER_LOCK:
        TASK_STATE.update(model_id="", is_downloading=False, is_loading_vram=False)
        _RUNNER["cancelled"] = False  # a cancel is for the load that runs, never for the next one
        _LOAD_LOCK.release()


def begin_model_load(target_id: str, hf_token: str, expected_sha: str = "") -> LoadStart:
    """Start loading in a thread, once an unload under way is through."""
    if not _CONTROL_LOCK.acquire(timeout=CONTROL_WAIT_S):
        return LoadStart.STOPPING
    try:
        runners = None
        if expected_sha:
            # Use exactly the bytes we checked. Another PC may update this file before
            # the worker starts, including with a different script under the same slug.
            try:
                with open(RUNNERS_FILE, "rb") as f:
                    data = f.read()
                if hashlib.sha256(data).hexdigest()[:16] != expected_sha:
                    return LoadStart.CHANGED
                runners = json.loads(data)
                if not isinstance(runners, dict) or target_id not in runners:
                    return LoadStart.CHANGED
            except (OSError, ValueError):
                return LoadStart.CHANGED
        with _RUNNER_LOCK:  # a load ends under it: the one that holds the lock is the one asked about
            if not _LOAD_LOCK.acquire(blocking=False):
                if _RUNNER["cancelled"]:
                    return LoadStart.STOPPING
                return LoadStart.SAME if TASK_STATE["model_id"] == target_id else LoadStart.BUSY
            TASK_STATE.update(model_id=target_id, is_downloading=True, is_loading_vram=True, progress=0.0, message="准备装载模型...")

        def worker():
            try:
                ok, msg = _run_kernel_llm_boot(target_id, hf_token, runners=runners)
                TASK_STATE["message"] = msg
                print(("✅ " if ok else "❌ ") + msg, flush=True)
            finally:
                _end_load()

        try:
            threading.Thread(target=worker, daemon=True).start()
        except BaseException as e:
            TASK_STATE["message"] = f"装载没有开始: {e}"
            _end_load()
            raise
        return LoadStart.STARTED
    finally:
        _CONTROL_LOCK.release()


def _cancel_load() -> bool:
    """Stop a load wherever it is; False when none runs."""
    with _RUNNER_LOCK:
        if not _LOAD_LOCK.locked():
            return False
        _RUNNER["cancelled"] = True
        proc = _RUNNER["proc"]
    if proc is not None:
        _stop_script(proc)
    return True


LOAD_FILE = "/content/colab_yoga_load"  # a slug: what the wake wants loaded as soon as this server is up


def load_what_the_wake_asked_for() -> None:
    if not os.path.exists(LOAD_FILE):
        return
    try:
        with open(LOAD_FILE, "r", encoding="utf-8") as f:
            slug = f.read().strip()
        os.remove(LOAD_FILE)  # before the load: a server started anew must not begin it again
        known = slug in _read_runners()
    except (OSError, ValueError) as e:
        print(f"[唤醒后加载] 没有加载: {e}", flush=True)
        return
    if known:
        print(f"[唤醒后加载] 开始加载 {model_display_name(slug)}", flush=True)
        begin_model_load(slug, "")
    else:
        print(f"[唤醒后加载] 模型清单里没有 {slug!r}，等人来选", flush=True)


def unload_model(model_id: str = "") -> str:
    """Stop :8081 and a boot still running. A model_id other than the served one is a no-op."""
    touch_activity()
    with _CONTROL_LOCK:
        msg = TASK_STATE["message"] = _unload(model_id)
        print(f"[显存管理] {msg}", flush=True)
    return msg


def _unload(model_id: str) -> str:
    served = _sync_kernel_8081_to_loaded_runtimes()
    loading = _LOAD_LOCK.locked()
    if not loading and model_id and model_id != "all" and LLM_8081_STATE["model_id"] != model_id:
        return "当前指定模型未驻留显存，无需卸载。"
    if not loading and served is None and _RUNNER["finishing"] is None and not _llm_8081_pids():
        return "当前没有运行中的模型，无需卸载。"
    cancelled = _cancel_load()
    _stop_finishing_script()
    _kill_llama_8081()
    # The load says its last word before this does, and the next one finds the lock free.
    if cancelled:
        if not _LOAD_LOCK.acquire(timeout=LOAD_STOP_WAIT_S):
            return "正在停止装载，还没有停下来；停下来之后才能加载别的模型。"
        _LOAD_LOCK.release()
    _sync_kernel_8081_to_loaded_runtimes()
    return "已停止 :8081 上的推理服务，显存已释放。"


# ==============================================================================
# Idle watchdog: release the runtime when nothing has used it for the set time
# ==============================================================================
WATCHDOG_TICK_S = 5  # how soon a chat resets the idle countdown; /slots is a local call
MCP_BRIDGE_CHECK_TICKS = 3  # 15 s
MCP_BRIDGE_SELFTEST_TICKS = 12  # 60 s


WATCHDOG_REPEAT_ERROR_S = 600.0  # how long the same error is not logged again


def _idle_watchdog_loop() -> None:
    """Never ends but by a release: without it no chat keeps the runtime, and the keeper
    releases it while it is used. An error costs the round it happens in."""
    tick = 0
    logged: Dict[str, float] = {}  # which error, by type and place -> when it was logged
    while True:
        try:
            if _watchdog_tick(tick):
                return
        except Exception as e:
            at = traceback.extract_tb(e.__traceback__)[-1]
            which = f"{type(e).__name__} {at.filename}:{at.lineno}"
            if which not in logged or _mono() - logged[which] >= WATCHDOG_REPEAT_ERROR_S:
                logged[which] = _mono()
                print("[看门狗] 这一轮出错，下一轮继续:\n" + traceback.format_exc(), flush=True)
        time.sleep(WATCHDOG_TICK_S)
        tick += 1


def _watchdog_tick(tick: int) -> bool:
    """One look at what the runtime does; True once it has been released."""
    if tick == 0:
        _sync_kernel_8081_to_loaded_runtimes()  # a model may serve since before this server started
        return False
    # Download/load and any inference on :8081 (web, Magpie, MCP chats go straight to
    # llama-server) count as use and keep the Jupyter heartbeat going.
    llm_active = _sample_llama_8081_slots()
    _USE.count("loading_s" if is_loading_model() else "busy_s" if llm_active else "idle_s")
    in_use = llm_active or is_loading_model()
    if in_use:
        touch_activity()  # before anything below can fail
    _end_what_a_dead_script_left()
    # In every round, also when the slots answered: a silence that only a console's call met
    # would otherwise seem to last until the next one.
    _PROBE_CELL.get(_apply_kernel_8081_probe)
    if llm_state() is LlmState.READY and tick % MCP_BRIDGE_CHECK_TICKS == 0:
        try:
            _ensure_mcp_bridge()
            if tick % MCP_BRIDGE_SELFTEST_TICKS == 0:
                _mcp_bridge_selftest()
        except Exception as e:
            MCP_BRIDGE_STATE["error"] = str(e)[:160]
    if in_use:
        return False
    if IDLE_TIMEOUT_MINUTES <= 0 or time.time() - LAST_ACTIVE_TIME < IDLE_TIMEOUT_MINUTES * 60:
        _ping_local_colab_jupyter(force=False)
        return False
    print(f"🛑 [自动省额度看门狗] 已连续闲置 {IDLE_TIMEOUT_MINUTES} 分钟，正在自动释放 Colab 虚拟机...", flush=True)
    ok, msg = disconnect_colab_runtime()
    print(msg, flush=True)
    if not ok:
        time.sleep(45)  # retry, but not every tick
    return ok


# ==============================================================================
# HTTP API (the contract is in skills/colab-yoga/references/api.md)
# ==============================================================================
class LoadModelRequest(BaseModel):
    model_id: str = ""
    runners_sha: str = ""
    context_length: Optional[int] = None
    hf_token: str = ""


class UnloadModelRequest(BaseModel):
    model_id: str = ""


class IdleConfigRequest(BaseModel):
    idle_timeout_minutes: int = 30


GZIP_MIN_BYTES = 1024  # a smaller body fits one packet as it is


def _takes_gzip(accept_encoding: str) -> bool:
    for part in accept_encoding.lower().split(","):
        coding, _, params = part.partition(";")
        if coding.strip() == "gzip":
            return not re.fullmatch(r"\s*q=0(\.0*)?\s*", params)
    return False


def get_status() -> Dict[str, Any]:
    _PROBE_CELL.refresh_soon(_apply_kernel_8081_probe)  # a :8081 that hangs must not hang the status
    hw = get_hardware_snapshot()
    uptime = _runtime_uptime_seconds()
    task = TASK_STATE.copy()
    return {
        "server_version": SERVER_VERSION,
        "runners_sha": runners_sha(),
        "gpu_name": hw["gpu_name"],
        "vram_used_gb": hw["vram_used_gb"],
        "vram_total_gb": hw["vram_total_gb"],
        "ram_used_gb": hw["ram_used_gb"],
        "ram_total_gb": hw["ram_total_gb"],
        "disk_used_gb": hw["disk_used_gb"],
        "disk_total_gb": hw["disk_total_gb"],
        "uptime_seconds": uptime,
        "session_cu_used": round(uptime / 3600.0 * hw["cu_burn_rate_per_hour"], 3),
        "cu_burn_rate_per_hour": hw["cu_burn_rate_per_hour"],
        "idle_timeout_minutes": IDLE_TIMEOUT_MINUTES,
        "idle_remaining_seconds": idle_remaining_seconds(),
        "loaded_model_ids": list(LOADED_MODEL_IDS),
        **({"loading_model_id": task["model_id"]} if task["model_id"] else {}),
        "is_downloading": task["is_downloading"],
        "is_loading_vram": task["is_loading_vram"],
        "task_progress": task["progress"],
        "task_message": task["message"],
        "console_lines": get_console_lines(),
        "context_length": CONTEXT_LENGTH,
        "llm_server": get_llm_8081_status(),
        "use": _USE.snapshot(),
    }


# ==============================================================================
# The way to the model for a PC without Tailscale: /llm/<path> is <path> of llama-server
# ==============================================================================
# Said about the connection, not the request (RFC 9110, 7.6.1), or about who asks: the token is this
# server's, and llama-server refuses a page's Origin it was not started with.
_NOT_PASSED_ON = {"connection", "keep-alive", "proxy-authenticate", "proxy-authorization", "te", "trailer",
                  "transfer-encoding", "upgrade", "host", "authorization", "x-api-key", "api-key", "cookie", "set-cookie",
                  TOKEN_HEADER, "x-colab-runtime-proxy-token", "origin", "referer",
                  "sec-fetch-site", "sec-fetch-mode", "sec-fetch-dest", "sec-fetch-user"}
# Colab's port proxy hands on a stream 4 KiB at a time. An event stream comment of that size after
# each event pushes it out at once; every client skips comments, and the console takes them out.
STREAM_PUSH = b":" + b" " * 4096 + b"\n\n"
_LLM_CLIENT = None


def _llm_client():
    global _LLM_CLIENT
    if _LLM_CLIENT is None:
        import httpx  # loaded by the first request, not by the start

        # A long prompt is read for minutes before the first token: only connecting has a limit.
        _LLM_CLIENT = httpx.AsyncClient(base_url="http://127.0.0.1:8081", trust_env=False,
                                        timeout=httpx.Timeout(None, connect=5.0),
                                        limits=httpx.Limits(max_connections=None))
    return _LLM_CLIENT


async def _pass_to_llm(request: Request) -> Response:
    import httpx

    async def client_left():
        while (await request.receive())["type"] != "http.disconnect":
            pass

    client = _llm_client()
    # Whole first: after it, the only news from the client is that it left.
    body = await request.body()
    headers = [(k, v) for k, v in request.headers.items() if k.lower() not in _NOT_PASSED_ON]
    query = request.scope["query_string"]
    url = client.base_url.copy_with(raw_path=request.scope["raw_path"].removeprefix(b"/llm") + (b"?" + query if query else b""))
    # Reading a long prompt, or writing an answer that is not streamed, says nothing for minutes. Who
    # leaves meanwhile must not leave the model working for nobody.
    send = asyncio.create_task(client.send(client.build_request(request.method, url, headers=headers, content=body or None), stream=True))
    left = asyncio.create_task(client_left())
    await asyncio.wait({send, left}, return_when=asyncio.FIRST_COMPLETED)
    if not send.done():
        send.cancel()
        return Response(status_code=499)  # nobody reads it
    left.cancel()
    try:
        answer = send.result()
    except httpx.TransportError:
        return JSONResponse({"error": {"code": 503, "type": "unavailable_error", "message": "No model is loaded."}},
                            status_code=503)
    events = answer.headers.get("content-type", "").startswith("text/event-stream")

    async def chunks():
        try:
            async for chunk in answer.aiter_raw():
                yield chunk
                if events and chunk.endswith(b"\n\n"):
                    yield STREAM_PUSH
        finally:  # also when the client left: llama-server then stops generating
            await answer.aclose()

    out = StreamingResponse(chunks(), status_code=answer.status_code)
    out.raw_headers = [(k.lower(), v) for k, v in answer.headers.raw
                       if k.lower().decode("latin-1") not in _NOT_PASSED_ON
                       and not (events and k.lower() == b"content-length")]
    return out


def create_app() -> FastAPI:
    app = FastAPI(title="Colab-yoga server", docs_url=None, redoc_url=None, openapi_url=None)

    @app.middleware("http")
    async def require_token(request, call_next):
        # Colab's proxy lets in who holds a pass for this runtime. Only the minimal keeper health
        # response is public; full status includes runner logs and task messages.
        if not (request.method == "GET" and request.url.path == "/health"):
            # Colab's port proxy drops Authorization, so the console says it in a header of ours too.
            if not (_token_ok(request.headers.get("authorization", ""))
                    or _token_ok("Bearer " + request.headers.get(TOKEN_HEADER, ""))):
                return JSONResponse({"detail": "unauthorized"}, status_code=401,
                                    headers={"WWW-Authenticate": "Bearer", SERVER_MARK: SERVER_VERSION})
        answer = await call_next(request)
        answer.headers[SERVER_MARK] = SERVER_VERSION
        return answer

    @app.get("/health")
    async def api_health():  # on the event loop: it answers however many calls wait in the threads
        return {
            "ok": True,
            "idle_seconds": int(max(0.0, time.time() - LAST_ACTIVE_TIME)),
            "idle_timeout_minutes": IDLE_TIMEOUT_MINUTES,
            "idle_remaining_seconds": idle_remaining_seconds(),
            "is_downloading": TASK_STATE["is_downloading"],
            "is_loading_vram": TASK_STATE["is_loading_vram"],
            "llm_online": llm_state() is LlmState.READY,
        }

    @app.get("/api/status")
    def api_status(request: Request):
        # A ready dict straight into JSONResponse skips FastAPI's per-field re-encoding.
        plain = JSONResponse(get_status(), headers={"Vary": "Accept-Encoding"})
        if len(plain.body) < GZIP_MIN_BYTES or not _takes_gzip(request.headers.get("accept-encoding", "")):
            return plain
        return Response(gzip.compress(plain.body, 5), media_type="application/json",
                        headers={"Vary": "Accept-Encoding", "Content-Encoding": "gzip"})

    @app.api_route("/llm/{path:path}", methods=["GET", "HEAD", "POST", "PUT", "PATCH", "DELETE"])
    async def llm(request: Request):
        return await _pass_to_llm(request)

    @app.post("/api/load_model")
    def api_load_model(req: LoadModelRequest):
        global CONTEXT_LENGTH
        if not req.model_id.strip():
            return JSONResponse({"ok": False, "message": "model_id is required"}, status_code=400)
        result = begin_model_load(req.model_id.strip(), req.hf_token, req.runners_sha)
        if result is LoadStart.CHANGED:
            return JSONResponse({"ok": False, "message": "云端模型清单已变化，未开始加载。请同步清单后重试。"}, status_code=409)
        if result is LoadStart.BUSY:
            return JSONResponse({"ok": False, "message": "正在加载另一个模型，请等它完成后再切换。"}, status_code=409)
        if result is LoadStart.STOPPING:
            return JSONResponse({"ok": False, "message": "上一个模型还没有停下来，没有开始加载，请稍后再试。"}, status_code=409)
        if result is LoadStart.STARTED:
            touch_activity()
            if req.context_length is not None:
                CONTEXT_LENGTH = _clamp_context_length(req.context_length)
        return get_status()

    @app.post("/api/unload_model")
    def api_unload_model(req: UnloadModelRequest):
        unload_model(req.model_id)
        return get_status()

    @app.post("/api/touch")
    def api_touch():
        """The console's "keep it running" button: resets the idle countdown."""
        touch_activity()
        return get_status()

    @app.post("/api/config_idle")
    def api_config_idle(req: IdleConfigRequest):
        global IDLE_TIMEOUT_MINUTES
        IDLE_TIMEOUT_MINUTES = max(0, req.idle_timeout_minutes)
        save_idle_setting()
        touch_activity()
        return get_status()

    @app.post("/api/disconnect")
    def api_disconnect():
        ok, msg = disconnect_colab_runtime()
        return {"ok": ok, "message": msg}

    return app


# ==============================================================================
# Entry point
# ==============================================================================
def _say_ready() -> None:
    """Log COLAB_YOGA_URL=<RUNTIME_ADDRESS> once the port answers. The PC reaches it through the port
    proxy Colab has for every runtime, so there is no tunnel to open; the bridge knows the address."""
    while True:
        try:
            with _local_opener().open(f"http://127.0.0.1:{SERVER_PORT}/health", timeout=2):
                break
        except OSError:
            time.sleep(0.05)
    print(f"{URL_MARKER}{RUNTIME_ADDRESS}", flush=True)


def main() -> None:
    install_console_mirror()
    load_api_token()  # before the port opens: no request is ever served without one
    load_idle_setting()
    _USE.start(_runtime_uptime_seconds())
    print(f"Colab-yoga server {SERVER_VERSION} 启动中 (port {SERVER_PORT})，控制接口需要 Bearer 令牌", flush=True)
    # llama-server and the MCP forwarder are deliberately left to run on their own.
    threading.Thread(target=_idle_watchdog_loop, daemon=True).start()
    threading.Thread(target=_say_ready, daemon=True).start()
    load_what_the_wake_asked_for()
    import uvicorn
    uvicorn.run(create_app(), host="0.0.0.0", port=SERVER_PORT, log_level="warning")


if __name__ == "__main__":
    main()
