#!/usr/bin/env python3
"""Offline performance baseline for tools/install.py --check and tools/package.py.

Desktop-quiet and fully isolated:
  - Uses fresh temporary --root sandboxes and temp GOCACHE (preserving GOPATH/GOMODCACHE).
  - Never touches %LOCALAPPDATA%\\Programs\\Colab-yoga, %LOCALAPPDATA%\\Colab-yoga,
    ~/.config/colab-cli, Windows Credential Manager, shortcuts, or running GUI processes.
  - Passes CREATE_NO_WINDOW on every Windows subprocess so no console windows flash.
  - Skips TestTrayRemovedOnQuit and TestKeeperOutlivesTheConsole in go test by default
    (console/tray_windows_test.go:71,110 register a live Windows shell tray icon via
    mygo.App.Run() on the active desktop).

Measures:
  1. tools/install.py --check stages (ensure_runtime, ensure_site_packages, AST,
     server dev-venv, go vet, go test, bridge tests, server tests) under cold vs warm cache.
  2. Top 10 slowest individual Python tests across bridge/test_*.py and server/test_server.py
     with root-cause counters (real time.sleep, subprocess spawns, CPU vs wall wait).
  3. tools/package.py build/stage/zip/audit/sha256 timings, zip & unpacked size composition
     (exe, runtime, site-packages per package, __pycache__, tests, *.pyi, dist-info, and
     never-imported distributions/modules).
"""
from __future__ import annotations

import collections
import concurrent.futures
import contextlib
import csv
import io
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
import time
import zipfile
from pathlib import Path

BENCH_DIR = Path(__file__).resolve().parent
TOOLS_DIR = BENCH_DIR.parent
sys.path.insert(0, str(BENCH_DIR))
sys.path.insert(0, str(TOOLS_DIR))

import common  # noqa: E402
import install  # noqa: E402
import package  # noqa: E402

NO_WINDOW = getattr(subprocess, "CREATE_NO_WINDOW", 0)
TRAY_SKIP_REGEX = "^(TestTrayRemovedOnQuit|TestKeeperOutlivesTheConsole)$"

_ORIG_SUB_RUN = subprocess.run
_ORIG_SUB_POPEN = subprocess.Popen


class _QuietPopen(_ORIG_SUB_POPEN):
    def __init__(self, *args, **kwargs):
        if sys.platform == "win32":
            kwargs.setdefault("creationflags", NO_WINDOW)
        super().__init__(*args, **kwargs)


def _quiet_run(*args, **kwargs):
    if sys.platform == "win32":
        kwargs.setdefault("creationflags", NO_WINDOW)
    return _ORIG_SUB_RUN(*args, **kwargs)


def _silent_run(*args, **kwargs):
    if sys.platform == "win32":
        kwargs.setdefault("creationflags", NO_WINDOW)
    if not kwargs.get("capture_output"):
        kwargs.setdefault("stdout", subprocess.DEVNULL)
        kwargs.setdefault("stderr", subprocess.DEVNULL)
    return _ORIG_SUB_RUN(*args, **kwargs)


@contextlib.contextmanager
def _quiet_subprocesses():
    """Patch subprocess.run/Popen in install/package modules so helper spawns stay windowless."""
    saved = (subprocess.run, subprocess.Popen, install.subprocess.run, install.subprocess.Popen)
    subprocess.run = _silent_run
    subprocess.Popen = _QuietPopen
    install.subprocess.run = _silent_run
    install.subprocess.Popen = _QuietPopen
    try:
        yield
    finally:
        subprocess.run, subprocess.Popen, install.subprocess.run, install.subprocess.Popen = saved


def _read_go_mod_env(go_exe: str) -> dict[str, str]:
    """Query GOPATH and GOMODCACHE before overriding USERPROFILE/LOCALAPPDATA."""
    r = _quiet_run(
        [go_exe, "env", "-json", "GOPATH", "GOMODCACHE"],
        capture_output=True, text=True, encoding="utf-8", stdin=subprocess.DEVNULL, check=True,
    )
    return json.loads(r.stdout)


def _isolated_env(sandbox_root: Path, go_cache: Path, go_mod_env: dict[str, str],
                  pip_cache: Path | None = None) -> dict[str, str]:
    local_dir = sandbox_root / "AppData" / "Local"
    roaming_dir = sandbox_root / "AppData" / "Roaming"
    home_dir = sandbox_root / "Home"
    for d in (local_dir, roaming_dir, home_dir, home_dir / ".config", go_cache):
        d.mkdir(parents=True, exist_ok=True)
    env = dict(os.environ)
    for k in ("COLAB_YOGA_DIR", "COLAB_YOGA_RUNNERS", "COLAB_LOCAL_MCP_SCRIPT", "HF_TOKEN"):
        env.pop(k, None)
    env.update({
        "LOCALAPPDATA": str(local_dir),
        "APPDATA": str(roaming_dir),
        "USERPROFILE": str(home_dir),
        "HOME": str(home_dir),
        "XDG_CONFIG_HOME": str(home_dir / ".config"),
        "XDG_DATA_HOME": str(local_dir),
        "PYTHON_KEYRING_BACKEND": "keyring.backends.null.Keyring",
        "PYTHONUTF8": "1",
        "PYTHONIOENCODING": "utf-8",
        "GOTOOLCHAIN": "auto",
        "GOCACHE": str(go_cache),
        "GOPATH": go_mod_env["GOPATH"],
        "GOMODCACHE": go_mod_env["GOMODCACHE"],
    })
    if pip_cache is not None:
        pip_cache.mkdir(parents=True, exist_ok=True)
        env["PIP_CACHE_DIR"] = str(pip_cache)
    return env


def _ensure_cached_embed_archive(cache_dir: Path) -> Path | None:
    """Keep a SHA-256-verified copy of the pinned CPython archive in %TEMP% bench cache."""
    url, expected_sha, fname = install._runtime_spec()
    archive = cache_dir / fname
    if archive.is_file() and install.sha256_of(archive) == expected_sha:
        return archive
    with contextlib.redirect_stdout(open(os.devnull, "w", encoding="utf-8")):
        install.download_verified(url, expected_sha, archive)
    return archive


def _run_stage_go(go_exe: str, env: dict[str, str], *, skip_tray: bool, no_test_cache: bool = False) -> tuple[float, float]:
    """Run go vet ./... and go test ./... separately; return (vet_ms, test_ms)."""
    console_dir = common.ROOT / "console"
    t0 = time.perf_counter()
    rv = _quiet_run(
        [go_exe, "vet", "./..."], cwd=console_dir, env=env,
        capture_output=True, text=True, encoding="utf-8", errors="replace", stdin=subprocess.DEVNULL,
    )
    vet_ms = (time.perf_counter() - t0) * 1000.0
    if rv.returncode != 0:
        raise RuntimeError(f"go vet failed:\n{rv.stdout}\n{rv.stderr}")

    cmd = [go_exe, "test"]
    if no_test_cache:
        cmd.append("-count=1")
    if skip_tray and sys.platform == "win32":
        cmd.extend(["-skip", TRAY_SKIP_REGEX])
    cmd.append("./...")

    t1 = time.perf_counter()
    rt = _quiet_run(
        cmd, cwd=console_dir, env=env,
        capture_output=True, text=True, encoding="utf-8", errors="replace", stdin=subprocess.DEVNULL,
    )
    test_ms = (time.perf_counter() - t1) * 1000.0
    if rt.returncode != 0:
        raise RuntimeError(f"go test failed:\n{rt.stdout}\n{rt.stderr}")
    return vet_ms, test_ms


# Runner executed inside bundled runtime/python.exe or dev-venv python to time every unittest method
# individually and capture real time.sleep duration, subprocess spawn count, and CPU vs wall time.
PY_TEST_TIMING_RUNNER = r"""
import importlib.util, json, os, subprocess, sys, tempfile, time, unittest
from pathlib import Path

test_file = Path(sys.argv[1]).resolve()
repo_root = Path(sys.argv[2]).resolve()
NO_WIN = getattr(subprocess, "CREATE_NO_WINDOW", 0)

cur = {"sleep_ms": 0.0, "sleep_calls": 0, "subprocs": 0, "mkdtemps": 0}

_orig_sleep = time.sleep
def _tracked_sleep(sec):
    t0 = time.perf_counter()
    try:
        return _orig_sleep(sec)
    finally:
        cur["sleep_calls"] += 1
        cur["sleep_ms"] += (time.perf_counter() - t0) * 1000.0
time.sleep = _tracked_sleep

_orig_popen = subprocess.Popen
class _TrackedPopen(_orig_popen):
    def __init__(self, *args, **kwargs):
        cur["subprocs"] += 1
        if sys.platform == "win32":
            kwargs.setdefault("creationflags", NO_WIN)
        super().__init__(*args, **kwargs)
subprocess.Popen = _TrackedPopen

_orig_mkdtemp = tempfile.mkdtemp
def _tracked_mkdtemp(*args, **kwargs):
    cur["mkdtemps"] += 1
    return _orig_mkdtemp(*args, **kwargs)
tempfile.mkdtemp = _tracked_mkdtemp

# Load module as file (same way running `python test_*.py` does).
sys.path.insert(0, str(test_file.parent))
t_imp0 = time.perf_counter()
spec = importlib.util.spec_from_file_location(test_file.stem, str(test_file))
mod = importlib.util.module_from_spec(spec)
sys.modules[test_file.stem] = mod
spec.loader.exec_module(mod)
import_ms = (time.perf_counter() - t_imp0) * 1000.0

records = []

class _TimingResult(unittest.TestResult):
    def startTest(self, test):
        super().startTest(test)
        cur.update(sleep_ms=0.0, sleep_calls=0, subprocs=0, mkdtemps=0)
        self._t0 = time.perf_counter()
        self._c0 = time.process_time()

    def stopTest(self, test):
        wall_ms = (time.perf_counter() - self._t0) * 1000.0
        cpu_ms = (time.process_time() - self._c0) * 1000.0
        rel = test_file.relative_to(repo_root).as_posix()
        tid = test.id()
        # Strip leading module prefix so id is Class.method.
        parts = tid.split(".")
        short_id = ".".join(parts[-2:]) if len(parts) >= 2 else tid
        records.append({
            "id": f"{rel}::{short_id}",
            "wall_ms": wall_ms,
            "cpu_ms": cpu_ms,
            "sleep_ms": cur["sleep_ms"],
            "sleep_calls": cur["sleep_calls"],
            "subprocs": cur["subprocs"],
            "mkdtemps": cur["mkdtemps"],
        })
        super().stopTest(test)

suite = unittest.defaultTestLoader.loadTestsFromModule(mod)
res = _TimingResult()
suite.run(res)
ok = res.wasSuccessful()
errors = [(str(t), tb[-300:]) for t, tb in (res.errors + res.failures)]
print("PYTEST_TIMINGS:" + json.dumps({
    "file": test_file.relative_to(repo_root).as_posix(),
    "import_ms": import_ms,
    "tests_run": res.testsRun,
    "ok": ok,
    "errors": errors,
    "records": records,
}))
"""


def _run_py_test_file(py_exe: str, test_file: Path, env: dict[str, str]) -> tuple[str, float]:
    """Run one test file as tools/install.py does (subprocess, CREATE_NO_WINDOW)."""
    rel = test_file.relative_to(common.ROOT).as_posix()
    t0 = time.perf_counter()
    r = _quiet_run(
        [py_exe, "-X", "utf8", str(test_file)],
        capture_output=True, text=True, encoding="utf-8", errors="replace",
        env=env, stdin=subprocess.DEVNULL,
    )
    dt_ms = (time.perf_counter() - t0) * 1000.0
    if r.returncode != 0:
        raise RuntimeError(f"{rel} failed (rc={r.returncode}):\n{r.stdout[-500:]}\n{r.stderr[-500:]}")
    return rel, dt_ms


def _run_check_pass(
    paths: install.InstallPaths, go_exe: str, env: dict[str, str],
    *, embed_zip: Path | None, skip_tray: bool,
) -> dict[str, float | dict[str, float]]:
    """Execute every stage of tools/install.py --check cleanly and time each stage."""
    devnull = open(os.devnull, "w", encoding="utf-8")
    try:
        with _quiet_subprocesses(), contextlib.redirect_stdout(devnull):
            # 1. ensure_runtime
            t0 = time.perf_counter()
            install.ensure_runtime(paths, dry_run=False, embed_zip=str(embed_zip) if embed_zip else None)
            rt_ms = (time.perf_counter() - t0) * 1000.0

            # 2. ensure_site_packages
            t0 = time.perf_counter()
            install.ensure_site_packages(paths, dry_run=False)
            sp_ms = (time.perf_counter() - t0) * 1000.0

            # 3. check_ast
            t0 = time.perf_counter()
            if not install.check_ast(paths.repo):
                raise RuntimeError("AST check failed")
            ast_ms = (time.perf_counter() - t0) * 1000.0

            # 4. server_test_python (runs sequentially before the thread pool in install.py:508!)
            t0 = time.perf_counter()
            spy = install.server_test_python(paths)
            venv_ms = (time.perf_counter() - t0) * 1000.0
            if spy is None:
                raise RuntimeError("server_test_python returned None")

        # 5-8. Parallel check phase (exactly mirrors install.run_all_checks ThreadPoolExecutor)
        py = install.find_python(paths)
        bridge_files = sorted((paths.repo / "bridge").glob("test_*.py"))
        server_file = paths.repo / "server" / "test_server.py"

        t_par0 = time.perf_counter()
        go_vet_ms, go_test_ms = 0.0, 0.0
        bridge_per_file: dict[str, float] = {}
        server_ms = 0.0

        with concurrent.futures.ThreadPoolExecutor(max_workers=min(8, len(bridge_files) + 2)) as pool:
            f_go = pool.submit(_run_stage_go, go_exe, env, skip_tray=skip_tray, no_test_cache=False)
            f_srv = pool.submit(_run_py_test_file, spy, server_file, env)
            f_bridges = [pool.submit(_run_py_test_file, py, bf, env) for bf in bridge_files]

            go_vet_ms, go_test_ms = f_go.result()
            _, server_ms = f_srv.result()
            for fb in f_bridges:
                rel, dt_ms = fb.result()
                bridge_per_file[rel] = dt_ms

        par_wall_ms = (time.perf_counter() - t_par0) * 1000.0
        bridge_wall_ms = max(bridge_per_file.values()) if bridge_per_file else 0.0
        total_ms = rt_ms + sp_ms + ast_ms + venv_ms + par_wall_ms
        return {
            "ensure_runtime": rt_ms,
            "ensure_site_packages": sp_ms,
            "ast": ast_ms,
            "server_dev_venv": venv_ms,
            "go_vet": go_vet_ms,
            "go_test": go_test_ms,
            "bridge_tests_wall": bridge_wall_ms,
            "bridge_tests_sum": sum(bridge_per_file.values()),
            "bridge_per_file": bridge_per_file,
            "server_tests": server_ms,
            "parallel_phase": par_wall_ms,
            "total": total_ms,
        }
    finally:
        devnull.close()


def _profile_slowest_python_tests(
    py_bridge: str, py_server: str, env: dict[str, str], *, n: int = 3
) -> tuple[list[dict], dict[str, list[float]]]:
    """Run all bridge/test_*.py and server/test_server.py via timing runner n times."""
    test_jobs = [(py_bridge, bf) for bf in sorted((common.ROOT / "bridge").glob("test_*.py"))]
    test_jobs.append((py_server, common.ROOT / "server" / "test_server.py"))

    per_test_walls: dict[str, list[float]] = collections.defaultdict(list)
    per_test_meta: dict[str, dict] = {}
    file_imports: dict[str, list[float]] = collections.defaultdict(list)

    for _ in range(n):
        with concurrent.futures.ThreadPoolExecutor(max_workers=min(8, len(test_jobs))) as pool:
            futs = [
                pool.submit(
                    _quiet_run,
                    [py_exe, "-X", "utf8", "-c", PY_TEST_TIMING_RUNNER, str(tf), str(common.ROOT)],
                    capture_output=True, text=True, encoding="utf-8", errors="replace",
                    env=env, stdin=subprocess.DEVNULL,
                )
                for py_exe, tf in test_jobs
            ]
            for fut in futs:
                r = fut.result()
                if r.returncode != 0:
                    raise RuntimeError(f"test timing runner failed:\n{r.stdout[-500:]}\n{r.stderr[-500:]}")
                marker = [l for l in r.stdout.splitlines() if l.startswith("PYTEST_TIMINGS:")]
                if not marker:
                    raise RuntimeError(f"no PYTEST_TIMINGS marker:\n{r.stdout[-400:]}\n{r.stderr[-400:]}")
                payload = json.loads(marker[-1][len("PYTEST_TIMINGS:"):])
                if not payload["ok"]:
                    raise RuntimeError(f"tests failed in {payload['file']}: {payload['errors']}")
                file_imports[payload["file"]].append(payload["import_ms"])
                for rec in payload["records"]:
                    tid = rec["id"]
                    per_test_walls[tid].append(rec["wall_ms"])
                    per_test_meta[tid] = rec

    ranked = sorted(
        per_test_walls.items(),
        key=lambda kv: sorted(kv[1])[len(kv[1]) // 2],
        reverse=True,
    )
    top10_rows: list[dict] = []
    for idx, (tid, vals) in enumerate(ranked[:10], 1):
        meta = per_test_meta[tid]
        reasons = []
        if meta["subprocs"]:
            reasons.append(f"subproc={meta['subprocs']}")
        if meta["sleep_ms"] >= 5.0:
            reasons.append(f"sleep={meta['sleep_ms']:.0f}ms({meta['sleep_calls']}×)")
        wait_ms = max(0.0, meta["wall_ms"] - meta["cpu_ms"])
        if wait_ms >= 20.0 and not meta["subprocs"] and meta["sleep_ms"] < 5.0:
            reasons.append(f"io/thread_wait={wait_ms:.0f}ms")
        if meta["cpu_ms"] >= 20.0:
            reasons.append(f"cpu={meta['cpu_ms']:.0f}ms")
        if meta["mkdtemps"] >= 2:
            reasons.append(f"mkdtemp={meta['mkdtemps']}")
        note = ", ".join(reasons) if reasons else f"cpu={meta['cpu_ms']:.1f}ms"
        top10_rows.append(common.result(f"py_test.slow.{idx:02d}.{tid}", vals, "ms", note=note))
    return top10_rows, file_imports


def _trace_bridge_imports(staged_install: Path, env: dict[str, str]) -> set[str]:
    """Return normalized site-packages relative paths imported across all bridge codepaths."""
    py = install.bundled_python(staged_install)
    sp = (staged_install / "site-packages").resolve()
    bridge_dir = (staged_install / "bridge").resolve()
    code = (
        "import json, os, sys\n"
        f"sys.path.insert(0, {str(bridge_dir)!r})\n"
        "import colab_yoga_bridge as cb\n"
        "cb.ColabRuntime._load()\n"
        "cb.ContentsClient._load()\n"
        # Exercise auth_url OAuth flow imports + keep_policy + credit_lots + xml.sax.saxutils
        "import xml.sax.saxutils\n"
        "paths = []\n"
        "for m in list(sys.modules.values()):\n"
        "    f = getattr(m, '__file__', None)\n"
        "    if f:\n"
        "        paths.append(os.path.abspath(f))\n"
        "print('LOADED_FILES:' + json.dumps(paths))\n"
    )
    r = _quiet_run(
        [str(py), "-s", "-B", "-X", "utf8", "-c", code],
        capture_output=True, text=True, encoding="utf-8", errors="replace",
        env=env, stdin=subprocess.DEVNULL, check=True,
    )
    marker = [l for l in r.stdout.splitlines() if l.startswith("LOADED_FILES:")][-1]
    loaded = set()
    sp_low = str(sp).lower()
    for p in json.loads(marker[len("LOADED_FILES:"):]):
        p_low = p.lower()
        if p_low.startswith(sp_low + os.sep):
            rel = Path(p[len(str(sp)) + 1:]).as_posix()
            loaded.add(rel.lower())
    return loaded


def _analyze_package_zip(zip_path: Path, staged_install: Path, env: dict[str, str]) -> list[dict]:
    """Break down release zip and unpacked sizes by component, category, package, and reachability."""
    results: list[dict] = []
    zip_disk_bytes = zip_path.stat().st_size

    # Map site-packages files -> owning distribution from *.dist-info/RECORD inside staged_install.
    sp_dir = staged_install / "site-packages"
    file_to_dist: dict[str, str] = {}
    all_dists: set[str] = set()
    for dist_info in sorted(sp_dir.glob("*.dist-info")):
        m = re.match(r"^(.+?)-[^-]+\.dist-info$", dist_info.name)
        dist_name = install.norm_name(m.group(1)) if m else dist_info.name
        all_dists.add(dist_name)
        rec = dist_info / "RECORD"
        if rec.is_file():
            for row in csv.reader(io.StringIO(rec.read_text(encoding="utf-8", errors="replace"))):
                if row and row[0]:
                    rel = row[0].replace("\\", "/").lstrip("/")
                    file_to_dist[rel.lower()] = dist_name

    # Empirically trace which site-packages files & distributions are loaded by bridge (incl. lazy).
    loaded_sp_files = _trace_bridge_imports(staged_install, env)
    loaded_dists: set[str] = set()
    for rel_low in loaded_sp_files:
        d = file_to_dist.get(rel_low)
        if d:
            loaded_dists.add(d)
    # On Windows prod, keyring loads WinVaultKeyring -> pywin32_ctypes (skipped in bench via null backend).
    # Keep track of it explicitly so it is never misclassified as dead on Windows!
    prod_extra_dists = {"pywin32-ctypes"} if sys.platform == "win32" else set()
    loaded_or_prod_dists = loaded_dists | prod_extra_dists

    # Transitive imports loaded ONLY as unused side-effects of colab_cli.auth / colab_cli.utils /
    # google.auth.transport.requests / jupyter_kernel_client (verified by code audit).
    dead_transitive_names = {
        "pygments", "rich", "markdown-it-py", "mdurl", "html2text",
        "typer", "click", "shellingham", "annotated-doc",
    }

    unpacked_total = 0
    comp_zip = collections.Counter()
    comp_raw = collections.Counter()
    comp_cnt = collections.Counter()

    sp_cat_zip = collections.Counter()
    sp_cat_raw = collections.Counter()
    sp_cat_cnt = collections.Counter()

    dist_zip = collections.Counter()
    dist_raw = collections.Counter()
    dist_cnt = collections.Counter()

    with zipfile.ZipFile(zip_path, "r") as z:
        for info in z.infolist():
            if info.is_dir():
                continue
            csize = info.compress_size
            usize = info.file_size
            unpacked_total += usize

            rel = info.filename.split("/", 1)[1] if "/" in info.filename else info.filename
            top = rel.split("/", 1)[0]
            if rel.endswith(".exe") or top.endswith(".app"):
                comp = "exe"
            elif top == "runtime":
                comp = "runtime"
            elif top == "site-packages":
                comp = "site_packages"
            else:
                comp = "app_files"
            comp_zip[comp] += csize
            comp_raw[comp] += usize
            comp_cnt[comp] += 1

            if comp == "site_packages":
                sp_rel = rel[len("site-packages/"):]
                sp_low = sp_rel.lower()
                parts = sp_low.split("/")
                dist = file_to_dist.get(sp_low)
                if not dist:
                    dist = install.norm_name(parts[0].removesuffix(".dist-info").removesuffix(".py"))
                dist_zip[dist] += csize
                dist_raw[dist] += usize
                dist_cnt[dist] += 1

                if "__pycache__" in parts or sp_low.endswith((".pyc", ".pyo")):
                    sp_cat_zip["pycache"] += csize
                    sp_cat_raw["pycache"] += usize
                    sp_cat_cnt["pycache"] += 1
                if any(p in ("tests", "test", "testing") for p in parts[:-1]) or parts[-1].startswith("test_"):
                    sp_cat_zip["tests"] += csize
                    sp_cat_raw["tests"] += usize
                    sp_cat_cnt["tests"] += 1
                if sp_low.endswith(".pyi") or parts[-1] == "py.typed":
                    sp_cat_zip["pyi"] += csize
                    sp_cat_raw["pyi"] += usize
                    sp_cat_cnt["pyi"] += 1
                if any(p.endswith(".dist-info") for p in parts):
                    sp_cat_zip["dist_info"] += csize
                    sp_cat_raw["dist_info"] += usize
                    sp_cat_cnt["dist_info"] += 1

                # Code/data file never loaded at runtime (excluding dist-info metadata).
                if not any(p.endswith(".dist-info") for p in parts) and sp_low not in loaded_sp_files:
                    sp_cat_zip["unloaded_files"] += csize
                    sp_cat_raw["unloaded_files"] += usize
                    sp_cat_cnt["unloaded_files"] += 1

    mb = 1024 * 1024.0
    results.append(common.result("pkg.size.zip_total", [zip_disk_bytes / mb], "MB",
                                 note=f"compressed zip on disk ({zip_disk_bytes:,} bytes)"))
    results.append(common.result("pkg.size.unpacked_total", [unpacked_total / mb], "MB",
                                 note=f"unpacked sum ({unpacked_total:,} bytes, ratio {unpacked_total / max(1, zip_disk_bytes):.2f}×)"))

    for comp in ("exe", "runtime", "site_packages", "app_files"):
        results.append(common.result(
            f"pkg.size.{comp}", [comp_zip[comp] / mb], "MB",
            note=f"compressed; unpacked={comp_raw[comp] / mb:.2f}MB, files={comp_cnt[comp]}",
        ))

    for cat in ("pycache", "tests", "pyi", "dist_info", "unloaded_files"):
        results.append(common.result(
            f"pkg.sp.{cat}", [sp_cat_zip[cat] / mb], "MB",
            note=f"compressed; unpacked={sp_cat_raw[cat] / mb:.2f}MB, files={sp_cat_cnt[cat]}",
        ))

    never_imported_dists = sorted(d for d in all_dists if d not in loaded_or_prod_dists)
    ni_zip = sum(dist_zip[d] for d in never_imported_dists)
    ni_raw = sum(dist_raw[d] for d in never_imported_dists)
    results.append(common.result(
        "pkg.sp.never_imported_pkgs", [ni_zip / mb], "MB",
        note=f"{len(never_imported_dists)} pkgs (unpacked={ni_raw / mb:.2f}MB): {', '.join(never_imported_dists)}",
    ))

    dead_trans_present = sorted(d for d in dead_transitive_names if d in all_dists and d not in never_imported_dists)
    dt_zip = sum(dist_zip[d] for d in dead_trans_present)
    dt_raw = sum(dist_raw[d] for d in dead_trans_present)
    results.append(common.result(
        "pkg.sp.dead_transitive_pkgs", [dt_zip / mb], "MB",
        note=f"{len(dead_trans_present)} pkgs imported only as unused CLI/rich side-effects (unpacked={dt_raw / mb:.2f}MB): {', '.join(dead_trans_present)}",
    ))

    # Top 15 largest packages in site-packages by compressed size.
    for rank, (dist, cbytes) in enumerate(dist_zip.most_common(15), 1):
        status = (
            "NEVER_IMPORTED" if dist in never_imported_dists else
            "DEAD_TRANSITIVE" if dist in dead_transitive_names else
            "PROD_KEYRING_WIN" if dist in prod_extra_dists and dist not in loaded_dists else
            "IMPORTED"
        )
        results.append(common.result(
            f"pkg.sp.top.{rank:02d}.{dist}", [cbytes / mb], "MB",
            note=f"unpacked={dist_raw[dist] / mb:.2f}MB, files={dist_cnt[dist]}, {status}",
        ))
    return results


def measure(args) -> list[dict]:
    go_exe = install.find_go()
    if not go_exe:
        raise RuntimeError("Go toolchain not found")
    go_mod_env = _read_go_mod_env(go_exe)
    results: list[dict] = []
    cache_dir = Path(tempfile.gettempdir()) / "colab-yoga-bench-cache"
    cache_dir.mkdir(parents=True, exist_ok=True)
    embed_zip = None if args.cold_network else _ensure_cached_embed_archive(cache_dir)
    skip_tray = not args.include_tray_tests

    # Preserve pre-existing console/dist cleanliness.
    console_dist = common.ROOT / "console" / "dist"
    dist_existed_before = console_dist.exists()

    try:
        with tempfile.TemporaryDirectory(prefix="colab-yoga-bench-inst-") as td:
            root = Path(td)
            check_root = root / "check-sandbox"
            go_cache = root / "gocache"
            pip_cache = (root / "pipcache") if args.cold_network else (cache_dir / "pip")
            env = _isolated_env(check_root, go_cache, go_mod_env, pip_cache=pip_cache)
            paths = install.InstallPaths(root=str(check_root), cache_dir=check_root / "AppData" / "Local" / "Colab-yoga" / "cache")

            # ── 1. Cold check pass (empty --root, empty GOCACHE) ──────────────
            orig_env = os.environ.copy()
            os.environ.update(env)
            try:
                cold = _run_check_pass(paths, go_exe, env, embed_zip=embed_zip, skip_tray=skip_tray)
            finally:
                os.environ.clear()
                os.environ.update(orig_env)

            cold_src = "network download" if args.cold_network else "cached embed-zip + host pip cache"
            tray_note = "skipping tray_windows_test.go (TestTrayRemovedOnQuit, TestKeeperOutlivesTheConsole)" if skip_tray else "all Go tests"
            results.extend([
                common.result("check.cold.total", [cold["total"]], "ms", note=f"fresh --root + empty GOCACHE ({cold_src}; {tray_note})"),
                common.result("check.cold.ensure_runtime", [cold["ensure_runtime"]], "ms", note=cold_src),
                common.result("check.cold.ensure_site_packages", [cold["ensure_site_packages"]], "ms", note="57 pinned wheels -> site-packages"),
                common.result("check.cold.ast", [cold["ast"]], "ms"),
                common.result("check.cold.server_dev_venv", [cold["server_dev_venv"]], "ms", note="python -m venv + pip install fastapi/httpx (sequential before thread pool)"),
                common.result("check.cold.go_vet", [cold["go_vet"]], "ms", note="empty GOCACHE"),
                common.result("check.cold.go_test", [cold["go_test"]], "ms", note=tray_note),
                common.result("check.cold.bridge_tests", [cold["bridge_tests_wall"]], "ms",
                              note=f"8 files parallel wall (sum={cold['bridge_tests_sum']:.0f}ms)"),
                common.result("check.cold.server_tests", [cold["server_tests"]], "ms", note="server/test_server.py"),
            ])

            # ── 2. Warm check passes (same --root, same GOCACHE, n=args.warm_n) ──
            warm_buckets: dict[str, list[float]] = collections.defaultdict(list)
            warm_bridge_files: dict[str, list[float]] = collections.defaultdict(list)
            go_test_nocache_vals: list[float] = []

            os.environ.update(env)
            try:
                for _ in range(args.warm_n):
                    w = _run_check_pass(paths, go_exe, env, embed_zip=embed_zip, skip_tray=skip_tray)
                    for k in ("total", "ensure_runtime", "ensure_site_packages", "ast",
                              "server_dev_venv", "go_vet", "go_test", "bridge_tests_wall",
                              "bridge_tests_sum", "server_tests"):
                        warm_buckets[k].append(w[k])
                    for bf, ms in w["bridge_per_file"].items():
                        warm_bridge_files[bf].append(ms)
                    # Also measure go test -count=1 (warm build cache, uncached test execution).
                    _, dt_uncached = _run_stage_go(go_exe, env, skip_tray=skip_tray, no_test_cache=True)
                    go_test_nocache_vals.append(dt_uncached)
            finally:
                os.environ.clear()
                os.environ.update(orig_env)

            results.extend([
                common.result("check.warm.total", warm_buckets["total"], "ms", note=f"existing --root + warm GOCACHE ({tray_note})"),
                common.result("check.warm.ensure_runtime", warm_buckets["ensure_runtime"], "ms", note="no-op file check"),
                common.result("check.warm.ensure_site_packages", warm_buckets["ensure_site_packages"], "ms", note="dist-info pin comparison"),
                common.result("check.warm.ast", warm_buckets["ast"], "ms"),
                common.result("check.warm.server_dev_venv", warm_buckets["server_dev_venv"], "ms", note="subprocess probe: vpy -c 'import fastapi, httpx'"),
                common.result("check.warm.go_vet", warm_buckets["go_vet"], "ms", note="warm GOCACHE"),
                common.result("check.warm.go_test", warm_buckets["go_test"], "ms", note=f"Go test cache hit ({tray_note})"),
                common.result("check.warm.go_test_nocache", go_test_nocache_vals, "ms", note=f"go test -count=1 (warm build cache, real test run; {tray_note})"),
                common.result("check.warm.bridge_tests", warm_buckets["bridge_tests_wall"], "ms",
                              note=f"8 files parallel wall (median sum={sorted(warm_buckets['bridge_tests_sum'])[len(warm_buckets['bridge_tests_sum']) // 2]:.0f}ms)"),
                common.result("check.warm.server_tests", warm_buckets["server_tests"], "ms", note="server/test_server.py"),
            ])
            for bf in sorted(warm_bridge_files):
                short = Path(bf).stem
                results.append(common.result(f"check.warm.pyfile.{short}", warm_bridge_files[bf], "ms", note=bf))

            # ── 3. Top 10 slowest individual Python tests ─────────────────────
            py_bridge = install.find_python(paths)
            py_server = str(paths.target_config / "dev-venv" / ("Scripts/python.exe" if sys.platform == "win32" else "bin/python"))
            slow_rows, _ = _profile_slowest_python_tests(py_bridge, py_server, env, n=args.warm_n)
            results.extend(slow_rows)

            # ── 4. Packaging (tools/package.py) timing + zip size composition ──
            # Keep warm Go cache from above for repeatable build_console timings.
            pkg_build_vals, pkg_stage_vals, pkg_zip_vals, pkg_audit_vals, pkg_sha_vals, pkg_total_vals = [], [], [], [], [], []
            last_zip_path: Path | None = None
            last_staged_dir: Path | None = None
            version = package.console_version(common.ROOT)

            os.environ.update(env)
            try:
                with _quiet_subprocesses(), contextlib.redirect_stdout(open(os.devnull, "w", encoding="utf-8")):
                    for run_i in range(args.pkg_n):
                        pkg_tmp = root / f"pkg-stage-{run_i}"
                        pkg_out = root / f"pkg-out-{run_i}"
                        pkg_out.mkdir(parents=True, exist_ok=True)
                        p_paths = install.InstallPaths(root=str(pkg_tmp), cache_dir=cache_dir)

                        t0 = time.perf_counter()
                        built_exe = install.build_console(p_paths, dry_run=False)
                        t1 = time.perf_counter()
                        staged = package.stage(p_paths, built_exe, str(embed_zip) if embed_zip else None, version)
                        t2 = time.perf_counter()
                        zip_path = pkg_out / f"Colab-yoga-{version}-{package.EDITION}-bench.zip"
                        package.zip_tree(staged, zip_path)
                        t3 = time.perf_counter()
                        problems = package.audit(zip_path)
                        if problems:
                            raise RuntimeError(f"package audit failed: {problems[:5]}")
                        t4 = time.perf_counter()
                        install.sha256_of(zip_path)
                        t5 = time.perf_counter()

                        pkg_build_vals.append((t1 - t0) * 1000.0)
                        pkg_stage_vals.append((t2 - t1) * 1000.0)
                        pkg_zip_vals.append((t3 - t2) * 1000.0)
                        pkg_audit_vals.append((t4 - t3) * 1000.0)
                        pkg_sha_vals.append((t5 - t4) * 1000.0)
                        pkg_total_vals.append((t5 - t0) * 1000.0)
                        last_zip_path = zip_path
                        last_staged_dir = staged
            finally:
                os.environ.clear()
                os.environ.update(orig_env)

            results.extend([
                common.result("pkg.time.total", pkg_total_vals, "ms", note="build_console + stage + zip(level=9) + audit + sha256"),
                common.result("pkg.time.build_console", pkg_build_vals, "ms", note="go tool mygo build -skip-installer (warm GOCACHE)"),
                common.result("pkg.time.stage", pkg_stage_vals, "ms", note="ensure_runtime + pip 57 wheels + layout + verify_bridge + skills"),
                common.result("pkg.time.zip", pkg_zip_vals, "ms", note="zipfile ZIP_DEFLATED compresslevel=9"),
                common.result("pkg.time.audit", pkg_audit_vals, "ms", note="read every non-binary entry <=8MB and scan 6-7 secret regexes"),
                common.result("pkg.time.sha256", pkg_sha_vals, "ms", note="SHA-256 of final zip"),
            ])

            assert last_zip_path is not None and last_staged_dir is not None
            results.extend(_analyze_package_zip(last_zip_path, last_staged_dir, env))
    finally:
        if not dist_existed_before and console_dist.exists():
            install._force_rmtree(console_dist)

    return results


def _add_args(ap):
    ap.add_argument("--warm-n", type=int, default=3, help="number of warm check & per-test runs (default 3)")
    ap.add_argument("--pkg-n", type=int, default=2, help="number of packaging runs (default 2)")
    ap.add_argument("--cold-network", action="store_true",
                    help="download embed zip & pip wheels over network instead of using local cache")
    ap.add_argument("--include-tray-tests", action="store_true",
                    help="also run tray_windows_test.go (creates a live tray icon on the active desktop)")


if __name__ == "__main__":
    common.main("install", measure, _add_args)
