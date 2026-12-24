#!/usr/bin/env python3
"""
Installer for Colab-yoga.

Builds the console with nsh (Native Shell), prepares the bundled Python runtime and its
packages (all downloaded and pinned, nothing is copied from another application), lays out the install
directory, manages shortcuts, and closes/restarts the console GUI.

Run it with a Python 3.10+ that has pip (python.org); that Python only runs this
script and pip. The installed app runs on its own runtime\\python.exe.

Usage:
  python tools/install.py                 # Full install / sync
  python tools/install.py --console-only  # Fast UI update: rebuild console only, keep live GPU & keeper untouched
  python tools/install.py --check         # Prepare runtime + dev-venv, run AST, nsh check/test and unit tests in parallel, stop
  python tools/install.py --dry-run       # Show actions without modifying files
  python tools/install.py --no-restart    # Do not close or launch the GUI
  python tools/install.py --replace       # Install over the Colab-yoga already on this machine
  python tools/install.py --root <dir>    # Redirect all locations under a sandbox root
  python tools/install.py --embed-zip <f> # Use a local copy of the pinned embeddable zip
"""
from __future__ import annotations

import argparse
import ast
import concurrent.futures
import ctypes
import hashlib
import inspect
import json
import os
import platform
import re
import shutil
import signal
import subprocess
import sys
import tarfile
import tempfile
import time
import urllib.request
import zipfile
from pathlib import Path

# Bundled CPython 3.12.10 runtimes (pinned by URL and SHA-256):
# - Windows x64: python.org embeddable zip (MD5 fe8ef205f2e9c3ba44d0cf9954e1abd3)
# - macOS arm64: python-build-standalone 20250529 install_only_stripped
PYTHON_VERSION = "3.12.10"
PYTHON_TAG = "312"
PYTHON_EMBED_URL = f"https://www.python.org/ftp/python/{PYTHON_VERSION}/python-{PYTHON_VERSION}-embed-amd64.zip"
PYTHON_EMBED_SHA256 = "4acbed6dd1c744b0376e3b1cf57ce906f9dc9e95e68824584c8099a63025a3c3"
PYTHON_MACOS_ARM64_URL = (
    "https://github.com/astral-sh/python-build-standalone/releases/download/20250529/"
    f"cpython-{PYTHON_VERSION}%2B20250529-aarch64-apple-darwin-install_only_stripped.tar.gz"
)
PYTHON_MACOS_ARM64_SHA256 = "2579c9ffcbb0a745f1de3d645612c7466269eb9a23316a54ece49d50c1c9122f"

# The console is built with this release of nsh (https://nsh.dev), pinned the same way. It brings
# its own bundler, type checker and prebuilt runner: no other toolchain is needed.
NSH_VERSION = "0.10.1"
NSH_URL = f"https://github.com/longbridge/nsh/releases/download/v{NSH_VERSION}/"
NSH_ARCHIVES = {
    "win32": ("nsh-windows-x86_64.zip", "85f8fd4be215834b92863a0fe882bab6fd4a35873017730331e6d3f253d0b896"),
    "darwin": ("nsh-macos-arm64.tar.gz", "cc5d47a2b914517ccf87d1077562daf8c4f1849ae2bd5a885290642f1aa50678"),
}


def run_ps1(script_content: str, args: list[str] | None = None, env: dict | None = None) -> subprocess.CompletedProcess:
    """Run a PowerShell script via pwsh -NoProfile -File (never powershell.exe)."""
    if shutil.which("pwsh") is None:
        raise SystemExit("PowerShell 7 (pwsh) is required: winget install Microsoft.PowerShell")
    with tempfile.NamedTemporaryFile("w", suffix=".ps1", delete=False, encoding="utf-8") as tf:
        tf.write(script_content)
        tmp_name = tf.name
    try:
        cmd = ["pwsh", "-NoProfile", "-File", tmp_name] + (args or [])
        return subprocess.run(cmd, capture_output=True, text=True, env=env, stdin=subprocess.DEVNULL)
    finally:
        try:
            os.remove(tmp_name)
        except Exception:
            pass


def desktop_folder() -> Path:
    """The real Desktop, which OneDrive or a policy may have moved off %USERPROFILE%."""
    if sys.platform == "win32":
        try:
            buf = ctypes.create_unicode_buffer(260)
            # CSIDL_DESKTOPDIRECTORY = 0x0010 (file-system path, honors OneDrive/Folder Redirection).
            if ctypes.windll.shell32.SHGetFolderPathW(0, 0x0010, 0, 0, buf) == 0 and buf.value:
                return Path(buf.value)
        except Exception:
            pass
    if shutil.which("pwsh") is None:
        return Path.home() / "Desktop"
    r = subprocess.run(
        ["pwsh", "-NoProfile", "-Command", "[Environment]::GetFolderPath('Desktop')"],
        capture_output=True, text=True, stdin=subprocess.DEVNULL, timeout=30,
    )
    found = r.stdout.strip()
    return Path(found) if r.returncode == 0 and found else Path.home() / "Desktop"


def bundled_python(install_dir: Path) -> Path:
    return install_dir / "runtime" / ("python.exe" if sys.platform == "win32" else "bin/python3")


def app_binary_exists(path: Path) -> bool:
    return path.is_dir() if path.suffix == ".app" else path.is_file()


class InstallPaths:
    def __init__(self, root: str | None = None, cache_dir: str | Path | None = None):
        self.repo = Path(__file__).resolve().parent.parent
        self.is_sandbox = root is not None
        if sys.platform == "darwin":
            if root:
                sandbox = Path(root).resolve()
                self.local_appdata = sandbox / "Library" / "Application Support"
                self.target_install = sandbox / "Programs" / "Colab-yoga"
                self.target_config = self.local_appdata / "Colab-yoga"
                self.start_menu = sandbox / "Applications"
                self.desktop = sandbox / "Desktop"
            else:
                base = os.environ.get("LOCALAPPDATA") or str(Path.home() / "Library" / "Application Support")
                self.local_appdata = Path(base)
                self.target_install = self.local_appdata / "Programs" / "Colab-yoga"
                self.target_config = self.local_appdata / "Colab-yoga"
                self.start_menu = Path.home() / "Applications"
                self.desktop = Path.home() / "Desktop"
            self.target_exe = self.target_install / "Colab-yoga.app"
        else:
            if root:
                sandbox = Path(root).resolve()
                self.local_appdata = sandbox / "AppData" / "Local"
                self.target_install = sandbox / "Programs" / "Colab-yoga"
                self.target_config = self.local_appdata / "Colab-yoga"
                self.start_menu = sandbox / "StartMenu"
                self.desktop = sandbox / "Desktop"
            else:
                base = os.environ.get("LOCALAPPDATA") or str(Path.home() / "AppData" / "Local")
                self.local_appdata = Path(base)
                self.target_install = self.local_appdata / "Programs" / "Colab-yoga"
                self.target_config = self.local_appdata / "Colab-yoga"
                self.start_menu = Path(os.environ.get("APPDATA", "")) / "Microsoft" / "Windows" / "Start Menu" / "Programs"
                self.desktop = desktop_folder()
            self.target_exe = self.target_install / "Colab-yoga.exe"

        self.console_src = self.repo / "console"
        # Downloaded archives are kept here, so a second install does not download again.
        self.cache_dir = Path(cache_dir) if cache_dir else self.target_config / "cache"


def nsh_version(nsh: Path) -> str:
    try:
        r = subprocess.run([str(nsh), "--version"], capture_output=True, text=True, stdin=subprocess.DEVNULL, timeout=60)
    except (OSError, subprocess.TimeoutExpired):
        return ""
    found = re.match(r"nsh (\S+)", r.stdout)
    return found.group(1) if found else ""


def ensure_nsh(paths: InstallPaths) -> Path:
    """The pinned nsh: one already on this machine when it is that release, else downloaded once
    into the cache folder. Nothing is put on PATH."""
    exe = "nsh.exe" if sys.platform == "win32" else "nsh"
    own = paths.cache_dir / f"nsh-{NSH_VERSION}"
    standard = Path(os.environ.get("LOCALAPPDATA", "")) / "nsh" if sys.platform == "win32" else Path.home() / ".nsh"
    on_path = shutil.which("nsh")
    for found in ([Path(on_path)] if on_path else []) + [standard / "bin" / exe, own / "bin" / exe]:
        if found.is_file() and nsh_version(found) == NSH_VERSION:
            return found
    _runtime_spec()  # the same platforms, and the same message on any other
    name, sha = NSH_ARCHIVES[sys.platform]
    archive = paths.cache_dir / name
    if not (archive.is_file() and sha256_of(archive) == sha):
        download_verified(NSH_URL + name, sha, archive)
    staging = own.with_name(own.name + ".new")
    for stale in (staging, own):
        if stale.exists():
            _force_rmtree(stale)
    staging.mkdir(parents=True)
    (safe_extract if name.endswith(".zip") else safe_extract_tar)(archive, staging)
    os.replace(staging / "nsh", own)
    staging.rmdir()
    archive.unlink()
    return own / "bin" / exe


def host_pythons(paths: InstallPaths | None = None) -> list[list[str]]:
    """Command lines of Pythons on this machine that may have pip and venv, best first."""
    out: list[list[str]] = []
    if paths is not None:
        bundled = bundled_python(paths.target_install)
        if bundled.is_file():
            out.append([str(bundled)])
    if sys.version_info >= (3, 10):
        out.append([sys.executable])
    if sys.platform == "win32":
        if shutil.which("py"):
            out.append(["py", "-3"])
        if shutil.which("python"):
            out.append(["python"])
    else:
        for cand in ("/opt/homebrew/bin/python3", "/usr/local/bin/python3", shutil.which("python3") or ""):
            if cand and Path(cand).is_file() and [cand] not in out:
                out.append([cand])
        if shutil.which("uv"):
            try:
                r = subprocess.run(
                    ["uv", "python", "find", ">=3.10"],
                    capture_output=True, text=True, stdin=subprocess.DEVNULL, timeout=15,
                )
                found = r.stdout.strip()
                if r.returncode == 0 and found and Path(found).is_file() and [found] not in out:
                    out.append([found])
            except (OSError, subprocess.TimeoutExpired):
                pass
    if [sys.executable] not in out:
        out.append([sys.executable])
    return out


def python_can(cmd: list[str], code: str) -> bool:
    try:
        r = subprocess.run(cmd + ["-c", code], capture_output=True, stdin=subprocess.DEVNULL, timeout=60)
    except (OSError, subprocess.TimeoutExpired):
        return False
    return r.returncode == 0


def find_pip_python(paths: InstallPaths | None = None) -> list[str] | None:
    candidates = host_pythons(paths)
    for cmd in candidates:
        if python_can(cmd, "import sys, pip; assert sys.version_info >= (3, 10)"):
            return cmd
    for cmd in candidates:
        if python_can(cmd, "import pip"):
            return cmd
    return None


def server_test_python(paths: InstallPaths) -> str | None:
    """A Python with fastapi for server/test_server.py. The Windows embeddable runtime has
    neither fastapi nor pip, so a dev venv is made once under the config dir from a Python
    with venv + ensurepip (COLAB_YOGA_DEV_PYTHON, else bundled/host Python 3.10+)."""
    venv = paths.target_config / "dev-venv"
    vpy = venv / ("Scripts/python.exe" if sys.platform == "win32" else "bin/python")
    reqs = paths.repo / "server" / "requirements-dev.txt"
    quiet = dict(stdin=subprocess.DEVNULL, timeout=600)
    if not vpy.is_file():
        base = os.environ.get("COLAB_YOGA_DEV_PYTHON")
        candidates = [[base]] if base else host_pythons(paths)
        cmd = next(
            (c for c in candidates if python_can(c, "import sys, venv, ensurepip; assert sys.version_info >= (3, 10)")),
            None,
        )
        if not cmd:
            return None
        print(f"Creating the server-test venv at {venv} ...")
        if subprocess.run(cmd + ["-m", "venv", str(venv)], **quiet).returncode != 0:
            return None
    probe = subprocess.run([str(vpy), "-c", "import fastapi, httpx"], capture_output=True, **quiet)
    if probe.returncode != 0:
        r = subprocess.run([str(vpy), "-m", "pip", "install", "-q", "-r", str(reqs)], **quiet)
        if r.returncode != 0:
            return None
    return str(vpy)


def find_python(paths: InstallPaths) -> str:
    """The bundled runtime when it exists (it is made first), else the running Python."""
    bundled = bundled_python(paths.target_install)
    return str(bundled) if bundled.is_file() else sys.executable


# ─── Runtime and packages (self-contained: downloaded, hash-pinned) ──────────────

def sha256_of(path: Path) -> str:
    h = hashlib.sha256()
    with open(path, "rb") as f:
        for chunk in iter(lambda: f.read(1 << 20), b""):
            h.update(chunk)
    return h.hexdigest()


def download_verified(url: str, sha256: str, dest: Path) -> None:
    """Download url to dest (via a .part file), keeping it only if its SHA-256 matches."""
    dest.parent.mkdir(parents=True, exist_ok=True)
    part = dest.with_name(dest.name + ".part")
    last_err: Exception | None = None
    for attempt in range(1, 4):
        try:
            print(f"runtime: downloading {url} (attempt {attempt}) ...")
            req = urllib.request.Request(url, headers={"User-Agent": "Colab-yoga-installer"})
            with urllib.request.urlopen(req, timeout=60) as resp, open(part, "wb") as out:
                shutil.copyfileobj(resp, out, 1 << 20)
            got = sha256_of(part)
            if got != sha256:
                raise RuntimeError(f"SHA-256 mismatch for {url}: expected {sha256}, got {got}")
            os.replace(part, dest)
            return
        except Exception as e:  # network errors and hash mismatch both retry, then fail loudly
            last_err = e
            print(f"runtime: download failed: {e}")
            time.sleep(2 * attempt)
    try:
        part.unlink()
    except OSError:
        pass
    raise RuntimeError(f"could not download a verified {dest.name}: {last_err}\n"
                       f"Download it yourself from {url} and pass it with --embed-zip.")


def safe_extract(zip_path: Path, dest: Path) -> None:
    root = dest.resolve()
    with zipfile.ZipFile(zip_path) as z:
        for name in z.namelist():
            target = (dest / name).resolve()
            if root != target and root not in target.parents:
                raise RuntimeError(f"unsafe path in {zip_path.name}: {name}")
        z.extractall(dest)


def safe_extract_tar(tar_path: Path, dest: Path) -> None:
    root = str(dest.resolve())
    prefix = root + os.sep
    with tarfile.open(tar_path, "r:gz") as t:
        for m in t.getmembers():
            if m.isdev():
                raise RuntimeError(f"unsafe device entry in {tar_path.name}: {m.name}")
            norm = os.path.normpath(os.path.join(root, m.name))
            if norm != root and not norm.startswith(prefix):
                raise RuntimeError(f"unsafe path in {tar_path.name}: {m.name}")
            if m.issym() or m.islnk():
                link_base = root if m.islnk() else os.path.dirname(norm)
                link_target = os.path.normpath(os.path.join(link_base, m.linkname))
                if link_target != root and not link_target.startswith(prefix):
                    raise RuntimeError(f"unsafe link in {tar_path.name}: {m.name} -> {m.linkname}")
        if "filter" in inspect.signature(t.extractall).parameters:
            t.extractall(dest, filter="tar")
        else:
            t.extractall(dest)


def _runtime_spec() -> tuple[str, str, str]:
    """(url, sha256, local_filename) for the current platform's standalone CPython."""
    if sys.platform == "win32":
        return PYTHON_EMBED_URL, PYTHON_EMBED_SHA256, PYTHON_EMBED_URL.rsplit("/", 1)[1]
    if sys.platform == "darwin":
        if platform.machine() != "arm64":
            raise SystemExit(
                f"Unsupported macOS architecture '{platform.machine()}': Colab-yoga pins arm64 (Apple Silicon) wheels."
            )
        fname = urllib.request.unquote(PYTHON_MACOS_ARM64_URL.rsplit("/", 1)[1])
        return PYTHON_MACOS_ARM64_URL, PYTHON_MACOS_ARM64_SHA256, fname
    raise SystemExit(f"Unsupported platform '{sys.platform}': Colab-yoga supports Windows x64 and macOS arm64.")


def ensure_runtime(paths: InstallPaths, dry_run: bool, embed_zip: str | None = None) -> bool:
    """Make <install>/runtime from the pinned standalone CPython unless it is there already.
    Returns True when it had to be created."""
    runtime = paths.target_install / "runtime"
    if bundled_python(paths.target_install).is_file():
        return False
    url, expected_sha, archive_name = _runtime_spec()
    if dry_run:
        print(f"[dry-run] runtime: would download CPython {PYTHON_VERSION} standalone into {runtime}")
        return True
    if embed_zip:
        archive = Path(embed_zip)
        got = sha256_of(archive)
        if got != expected_sha:
            raise RuntimeError(f"{archive} is not the pinned {archive_name}: SHA-256 {got}")
    else:
        archive = paths.cache_dir / archive_name
        if not (archive.is_file() and sha256_of(archive) == expected_sha):
            download_verified(url, expected_sha, archive)
    paths.target_install.mkdir(parents=True, exist_ok=True)
    staging = paths.target_install / "runtime.new"
    if staging.exists():
        _force_rmtree(staging)
    staging.mkdir()
    if sys.platform == "win32":
        safe_extract(archive, staging)
        # The embeddable zip ships its ._pth with "import site" commented out. Keep the install
        # dir ("..") and site-packages on the path; site stays on so .pth files are processed.
        (staging / f"python{PYTHON_TAG}._pth").write_text(
            f"python{PYTHON_TAG}.zip\n.\n..\n..\\site-packages\nimport site\n", encoding="ascii"
        )
    else:
        safe_extract_tar(archive, staging)
        inner = staging / "python"
        if inner.is_dir():
            for child in list(inner.iterdir()):
                shutil.move(str(child), str(staging / child.name))
            inner.rmdir()
        # Relative .pth inside runtime/lib/python3.12/site-packages puts <install> and
        # <install>/site-packages on sys.path regardless of where the folder is moved.
        rt_sp = staging / "lib" / f"python{PYTHON_TAG[0]}.{PYTHON_TAG[1:]}" / "site-packages"
        rt_sp.mkdir(parents=True, exist_ok=True)
        (rt_sp / "colab_yoga.pth").write_text("../../../..\n../../../../site-packages\n", encoding="ascii")
    if runtime.exists():
        _force_rmtree(runtime)  # an incomplete earlier attempt
    os.replace(staging, runtime)
    print(f"runtime: CPython {PYTHON_VERSION} standalone ready at {runtime}")
    return True


def norm_name(name: str) -> str:
    return re.sub(r"[-_.]+", "-", name).lower()


def locked_pins(reqs: Path) -> dict[str, str]:
    pins: dict[str, str] = {}
    for line in reqs.read_text(encoding="utf-8").splitlines():
        m = re.match(r"^([A-Za-z0-9][A-Za-z0-9._-]*)==([^\s\\;]+)", line)
        if m:
            pins[norm_name(m.group(1))] = m.group(2)
    return pins


def installed_pins(site_packages: Path) -> dict[str, str]:
    pins: dict[str, str] = {}
    if not site_packages.is_dir():
        return pins
    for d in site_packages.glob("*.dist-info"):
        m = re.match(r"^(.+?)-([^-]+)\.dist-info$", d.name)
        if m:
            pins[norm_name(m.group(1))] = m.group(2)
    return pins


def ensure_site_packages(paths: InstallPaths, dry_run: bool, before_replace=None) -> bool:
    """Make <install>\\site-packages match bridge/requirements.txt, installing with the
    pip of a host Python (cross-targeting CPython 3.12 / win_amd64, wheels only, every
    wheel checked against its pinned hash). Returns True when it had to install."""
    reqs = paths.repo / "bridge" / "requirements.txt"
    sp = paths.target_install / "site-packages"
    want = locked_pins(reqs)
    if not want:
        raise RuntimeError(f"{reqs} lists no pinned packages")
    if installed_pins(sp) == want and (sp / "colab_cli").is_dir():
        return False
    if dry_run:
        print(f"[dry-run] site-packages: would install {len(want)} pinned packages into {sp}")
        return True
    pip_py = find_pip_python(paths)
    if pip_py is None:
        raise RuntimeError(
            "site-packages needs installing but no Python with pip was found. Run this script "
            "with a Python 3.10+ that has pip (e.g. 'python3 tools/install.py') or put one on PATH."
        )
    staging = paths.target_install / "site-packages.new"
    if staging.exists():
        _force_rmtree(staging)
    paths.target_install.mkdir(parents=True, exist_ok=True)
    if sys.platform == "win32":
        platform_args = ["--platform", "win_amd64"]
    elif sys.platform == "darwin" and platform.machine() == "arm64":
        platform_args = [
            "--platform", "macosx_11_0_arm64",
            "--platform", "macosx_10_15_universal2",
            "--platform", "macosx_10_13_universal2",
            "--platform", "macosx_10_9_universal2",
            "--implementation", "cp",
        ]
    else:
        raise SystemExit(f"Unsupported platform/arch: {sys.platform}/{platform.machine()}")
    cmd = pip_py + [
        "-m", "pip", "install", "--disable-pip-version-check", "--no-compile",
        "--target", str(staging),
        *platform_args, "--python-version", f"{PYTHON_TAG[0]}.{PYTHON_TAG[1:]}",
        "--only-binary=:all:", "--no-deps", "--require-hashes", "-r", str(reqs),
    ]
    print(f"site-packages: installing {len(want)} pinned packages with {' '.join(pip_py)} -m pip ...")
    r = subprocess.run(cmd, stdin=subprocess.DEVNULL)
    if r.returncode != 0:
        if staging.exists():
            _force_rmtree(staging)
        raise RuntimeError("pip install of bridge/requirements.txt failed (see the output above)")
    # pip --target also writes console-script launchers into bin\; the bridge uses none.
    for junk in ("bin", "__pycache__"):
        if (staging / junk).exists():
            _force_rmtree(staging / junk)
    got = installed_pins(staging)
    if got != want:
        _force_rmtree(staging)
        raise RuntimeError(f"pip installed {len(got)} packages, expected {len(want)} from the lock")
    if before_replace:
        before_replace()
    if sp.exists():
        _force_rmtree(sp)
    os.replace(staging, sp)
    print(f"site-packages: {len(want)} packages installed at {sp}")
    return True


# ─── Step (a): Check ─────────────────────────────────────────────────────────────

def check_ast(repo: Path) -> bool:
    ok = True
    py_files: list[Path] = []
    for d in (repo / "bridge", repo / "server", repo / "tools"):
        if d.is_dir():
            py_files.extend(d.glob("*.py"))
    for src in sorted(py_files):
        try:
            ast.parse(src.read_text(encoding="utf-8"), filename=str(src))
        except SyntaxError as e:
            print(f"SYNTAX ERROR {src.relative_to(repo)}:{e.lineno}:{e.offset}: {e.msg}")
            ok = False
    print(f"AST check: {'OK' if ok else 'FAILED'} ({len(py_files)} files)")
    return ok


def check_console(paths: InstallPaths, run_tests_flag: bool = True, capture: bool = False) -> tuple[bool, str]:
    nsh = ensure_nsh(paths)
    logs: list[str] = []

    def _run(cmd: list[str], label: str) -> bool:
        if capture:
            r = subprocess.run(cmd, cwd=paths.console_src, capture_output=True, text=True, encoding="utf-8", errors="replace", stdin=subprocess.DEVNULL)
            if r.returncode != 0:
                logs.append(f"=== {label} FAILED ===\n{r.stdout}{r.stderr}")
                return False
            return True
        return subprocess.run(cmd, cwd=paths.console_src, stdin=subprocess.DEVNULL).returncode == 0

    if not _run([str(nsh), "check"], "nsh check"):
        if not capture:
            print("console: nsh check FAILED")
        return False, "".join(logs)
    if run_tests_flag:
        for test in sorted((paths.console_src / "tests").glob("*.test.ts*")):
            rel = test.relative_to(paths.console_src).as_posix()
            if not _run([str(nsh), "test", rel], f"nsh test {rel}"):
                if not capture:
                    print(f"console: {rel} FAILED")
                return False, "".join(logs)
    if not capture:
        print("console: nsh check and tests OK" if run_tests_flag else "console: nsh check OK")
    return True, "".join(logs)


def _run_py_test(label: str, cmd: list[str]) -> tuple[str, bool, float, str]:
    t0 = time.perf_counter()
    r = subprocess.run(cmd, capture_output=True, text=True, encoding="utf-8", errors="replace", stdin=subprocess.DEVNULL)
    return label, r.returncode == 0, time.perf_counter() - t0, (r.stdout or "") + (r.stderr or "")


def run_all_checks(paths: InstallPaths) -> bool:
    t0 = time.perf_counter()
    if not check_ast(paths.repo):
        return False

    py = find_python(paths)
    py_jobs: list[tuple[str, list[str]]] = []
    for bridge_test in sorted((paths.repo / "bridge").glob("test_*.py")):
        rel = bridge_test.relative_to(paths.repo).as_posix()
        py_jobs.append((rel, [py, "-X", "utf8", str(bridge_test)]))

    server_test = paths.repo / "server" / "test_server.py"
    if server_test.is_file():
        spy = server_test_python(paths)
        if spy is None:
            print("server/test_server.py FAILED: no Python with fastapi (see server/requirements-dev.txt)")
            return False
        py_jobs.append(("server/test_server.py", [spy, "-X", "utf8", str(server_test)]))

    # Prepare nsh once on the main thread before fanning out parallel workers.
    ensure_nsh(paths)
    ok = True
    workers = min(8, len(py_jobs) + 1)
    with concurrent.futures.ThreadPoolExecutor(max_workers=workers) as pool:
        futs: dict[concurrent.futures.Future, str] = {}
        if paths.console_src.is_dir():
            def _console_job() -> tuple[str, bool, float, str]:
                ct0 = time.perf_counter()
                cok, cout = check_console(paths, run_tests_flag=True, capture=True)
                return "console (nsh check + tests)", cok, time.perf_counter() - ct0, cout
            futs[pool.submit(_console_job)] = "console"
        for label, cmd in py_jobs:
            futs[pool.submit(_run_py_test, label, cmd)] = label

        results: list[tuple[str, bool, float, str]] = []
        for fut in concurrent.futures.as_completed(futs):
            label, passed, dt, out = fut.result()
            results.append((label, passed, dt, out))
            status = "OK" if passed else "FAILED"
            print(f"  {label}: {status} ({dt:.2f}s)")
            if not passed:
                ok = False

    if not ok:
        for label, passed, _, out in results:
            if not passed and out.strip():
                print(f"\n--- {label} output ---\n{out.rstrip()}")
    else:
        print(f"All checks OK ({time.perf_counter() - t0:.2f}s wall)")
    return ok


# ─── Step (b): Build console ─────────────────────────────────────────────────────

def build_console(paths: InstallPaths, dry_run: bool) -> Path | None:
    """The packaged console: on Windows the folder that holds Colab-yoga.exe and what it loads,
    on macOS Colab-yoga.app."""
    target = "macos" if sys.platform == "darwin" else "windows"
    if dry_run:
        print(f"console: [dry-run] would run 'nsh package --target {target}'")
        return None
    nsh = ensure_nsh(paths)
    # With its linker the runner leaves out the parts this app does not use; without it the
    # package is only larger, so a failed download does not stop the build.
    subprocess.run([str(nsh), "component", "add", f"{target}-linker"], stdin=subprocess.DEVNULL)
    out = paths.console_src / ".nsh" / "out"
    built = out / ("Colab-yoga.app" if target == "macos" else "Colab-yoga")
    if built.exists():
        _force_rmtree(built)
    cmd = [str(nsh), "package", "--target", target]
    if target == "macos":
        cmd += ["--sign", "-"]  # ad hoc: Apple silicon runs nothing unsigned
    print(f"console: building via 'nsh package --target {target}'...")
    if subprocess.run(cmd, cwd=paths.console_src, stdin=subprocess.DEVNULL).returncode != 0 or not built.is_dir():
        raise RuntimeError("console: nsh package failed")
    print(f"console: successfully built {built.name} ({get_dir_size_mb(built):.1f} MB)")
    return built


# ─── Step (c): Lay out install dir ───────────────────────────────────────────────

def copy_file_if_changed(src: Path, dst: Path, dry_run: bool) -> bool:
    if dst.is_file():
        if src.stat().st_size == dst.stat().st_size:
            if src.read_bytes() == dst.read_bytes():
                return False
    if dry_run:
        print(f"[dry-run] copy: {src} -> {dst}")
        return True
    dst.parent.mkdir(parents=True, exist_ok=True)
    shutil.copy2(src, dst)
    return True


def get_dir_size_mb(path: Path) -> float:
    if not path.is_dir():
        return 0.0
    total = 0
    for root, _, files in os.walk(path):
        for f in files:
            try:
                total += os.path.getsize(os.path.join(root, f))
            except Exception:
                pass
    return total / (1024 * 1024)


def verify_bridge(install_dir: Path, local_appdata: Path | None, write_bytecode: bool = True) -> str:
    """Start the bridge with the install's own runtime, as the console does: the embedded Python
    looks for imports in fewer places than one that is handed the path. Returns an OK message."""
    py = bundled_python(install_dir)
    flags = ["-s", "-X", "utf8"] + ([] if write_bytecode else ["-B"])
    env = dict(os.environ)
    if local_appdata is not None:
        env["LOCALAPPDATA"] = str(local_appdata)
    if not write_bytecode:
        env["PYTHONDONTWRITEBYTECODE"] = "1"
    r = subprocess.run([str(py)] + flags + [str(install_dir / "bridge" / "colab_yoga_bridge.py"), "--help"],
                       capture_output=True, text=True, encoding="utf-8", env=env, stdin=subprocess.DEVNULL)
    if r.returncode != 0:
        raise RuntimeError(f"Runtime verification failed:\nstdout: {r.stdout}\nstderr: {r.stderr}")
    return "bridge verified OK"


def bridge_needs_update(paths: InstallPaths) -> bool:
    """True when any non-test bridge/*.py differs from what is installed."""
    src_dir = paths.repo / "bridge"
    dst_dir = paths.target_install / "bridge"
    if not src_dir.is_dir():
        return False
    for py in src_dir.glob("*.py"):
        if py.name.startswith("test_"):
            continue
        dst = dst_dir / py.name
        if not dst.is_file():
            return True
        if py.stat().st_size != dst.stat().st_size or py.read_bytes() != dst.read_bytes():
            return True
    return False


def layout_install_dir(
    paths: InstallPaths,
    built: Path | None,
    dry_run: bool,
    write_bytecode: bool = True,
    console_only: bool = False,
):
    print(f"install: laying out target at {paths.target_install}...")
    if not dry_run:
        paths.target_install.mkdir(parents=True, exist_ok=True)

    # 1. The console: Colab-yoga.app, or Colab-yoga.exe with its nsh/ folder and libraries
    if built:
        parts = [(built, paths.target_exe)] if built.suffix == ".app" else [
            (p, paths.target_install / p.name) for p in sorted(built.iterdir())]
        for src, dst in parts:
            if src.is_file():
                copy_file_if_changed(src, dst, dry_run)
                continue
            if dry_run:
                print(f"[dry-run] copytree: {src} -> {dst}")
                continue
            if dst.is_symlink():
                dst.unlink()
            elif dst.exists():
                _force_rmtree(dst)
            shutil.copytree(src, dst, symlinks=True)
    elif not app_binary_exists(paths.target_exe):
        print(f"warning: {paths.target_exe.name} not present and not built")

    if console_only:
        return

    # 2. bridge/ and 3. server/ (*.py except tests)
    for sub in ("bridge", "server"):
        src_dir = paths.repo / sub
        if not src_dir.is_dir():
            continue
        if not dry_run:
            (paths.target_install / sub).mkdir(parents=True, exist_ok=True)
        for py in src_dir.glob("*.py"):
            if py.name.startswith("test_"):
                continue
            copy_file_if_changed(py, paths.target_install / sub / py.name, dry_run)

    # 4. The bundled runtime must run the bridge.
    if not dry_run:
        msg = verify_bridge(paths.target_install, paths.local_appdata if paths.is_sandbox else None, write_bytecode)
        print(f"install: {msg}")


def _force_rmtree(path: Path):
    def _onerror(func, p, exc_info):
        try:
            os.chmod(p, 0o777)
            func(p)
        except Exception:
            pass
    shutil.rmtree(path, onerror=_onerror)


# ─── Step (d): Shortcuts ─────────────────────────────────────────────────────────

def shortcut_matches(lnk: Path, target_exe: Path, target_install: Path) -> bool:
    """True when an existing Windows .lnk already points at target_exe in target_install."""
    if not lnk.is_file():
        return False
    try:
        raw = lnk.read_bytes()
    except OSError:
        return False
    # Shell links embed UTF-16LE strings at arbitrary (even or odd) byte offsets.
    text = (raw.decode("utf-16-le", errors="ignore") + "\n" + raw[1:].decode("utf-16-le", errors="ignore")).lower()
    return str(target_exe).lower() in text and str(target_install).lower() in text


def setup_shortcuts(paths: InstallPaths, dry_run: bool):
    if not app_binary_exists(paths.target_exe) and not dry_run:
        return
    if sys.platform == "darwin":
        link = paths.start_menu / "Colab-yoga.app"
        if link.is_symlink() and os.readlink(link) == str(paths.target_exe):
            return
        if dry_run:
            print(f"[dry-run] shortcut: symlink {link} -> {paths.target_exe}")
            return
        if link.exists() and not link.is_symlink():
            print(f"shortcut: {link} already exists as a real app bundle; left in place")
            return
        paths.start_menu.mkdir(parents=True, exist_ok=True)
        if link.is_symlink():
            link.unlink()
        os.symlink(paths.target_exe, link)
        print(f"shortcut: linked {link} -> {paths.target_exe}")
        return
    needed = [
        d / "Colab-yoga.lnk"
        for d in (paths.start_menu, paths.desktop)
        if not shortcut_matches(d / "Colab-yoga.lnk", paths.target_exe, paths.target_install)
    ]
    if not needed:
        return
    ps_create = """
param(
    [string]$LnkPath,
    [string]$TargetPath,
    [string]$WorkingDir,
    [string]$Description,
    [string]$IconLocation
)
$dir = [System.IO.Path]::GetDirectoryName($LnkPath)
if (-not (Test-Path $dir)) {
    New-Item -ItemType Directory -Path $dir -Force | Out-Null
}
$s = (New-Object -ComObject WScript.Shell).CreateShortcut($LnkPath)
$s.TargetPath = $TargetPath
$s.WorkingDirectory = $WorkingDir
$s.Description = $Description
$s.IconLocation = "$IconLocation,0"
$s.Save()
"""
    for lnk in needed:
        if dry_run:
            print(f"[dry-run] shortcut: create {lnk}")
        else:
            lnk.parent.mkdir(parents=True, exist_ok=True)
            res = run_ps1(
                ps_create,
                [str(lnk), str(paths.target_exe), str(paths.target_install), "Colab-yoga Console", str(paths.target_exe)],
            )
            if res.returncode == 0:
                print(f"shortcut: created {lnk}")
            else:
                print(f"warning: failed to create shortcut {lnk}: {res.stderr}")



# ─── Step (e): Restart console & keeper ──────────────────────────────────────────

def stop_keeper(paths: InstallPaths, dry_run: bool):
    keeper_json = paths.target_config / "keeper.json"
    if not keeper_json.is_file():
        return
    try:
        st = json.loads(keeper_json.read_text(encoding="utf-8"))
    except Exception:
        return
    pid = int(st.get("pid") or 0)
    if pid and not st.get("exit_reason"):
        if dry_run:
            print(f"[dry-run] keeper: would stop PID {pid}")
            return
        if sys.platform == "win32":
            # Its guard would start it again in the middle of the copy; the next keeper sets a new one.
            subprocess.run(["schtasks", "/Delete", "/TN", "Colab-yoga keeper", "/F"], capture_output=True)
            subprocess.run(["taskkill", "/F", "/PID", str(pid)], capture_output=True)
        else:
            try:
                os.kill(pid, signal.SIGTERM)
            except OSError:
                pass
        st.update(exit_reason="install_restart", ended=time.time())
        keeper_json.write_text(json.dumps(st), encoding="utf-8")
        print(f"keeper: stopped PID {pid} (bridge updated; console will respawn)")


def _win32_pids_by_name(exe_names: list[str]) -> list[int] | None:
    """List Windows PIDs matching exe_names via CreateToolhelp32Snapshot (~1 ms, no pwsh)."""
    import ctypes.wintypes as wt

    TH32CS_SNAPPROCESS = 0x00000002
    INVALID_HANDLE_VALUE = ctypes.c_void_p(-1).value

    class PROCESSENTRY32W(ctypes.Structure):
        _fields_ = [
            ("dwSize", wt.DWORD), ("cntUsage", wt.DWORD), ("th32ProcessID", wt.DWORD),
            ("th32DefaultHeapID", ctypes.POINTER(ctypes.c_ulong)), ("th32ModuleID", wt.DWORD),
            ("cntThreads", wt.DWORD), ("th32ParentProcessID", wt.DWORD), ("pcPriClassBase", wt.LONG),
            ("dwFlags", wt.DWORD), ("szExeFile", wt.WCHAR * 260),
        ]

    try:
        k32 = ctypes.windll.kernel32
        k32.CreateToolhelp32Snapshot.restype = wt.HANDLE
        snap = k32.CreateToolhelp32Snapshot(TH32CS_SNAPPROCESS, 0)
        if snap == INVALID_HANDLE_VALUE:
            return None
        try:
            targets = {n.lower() for n in exe_names}
            entry = PROCESSENTRY32W()
            entry.dwSize = ctypes.sizeof(PROCESSENTRY32W)
            pids: list[int] = []
            if k32.Process32FirstW(snap, ctypes.byref(entry)):
                while True:
                    if entry.szExeFile.lower() in targets:
                        pids.append(int(entry.th32ProcessID))
                    if not k32.Process32NextW(snap, ctypes.byref(entry)):
                        break
            return pids
        finally:
            k32.CloseHandle(snap)
    except Exception:
        return None


def get_gui_pids(exe_names: list[str]) -> list[int]:
    if sys.platform != "win32":
        r = subprocess.run(
            ["pgrep", "-f", "Colab-yoga.app/Contents/MacOS/Colab-yoga"],
            capture_output=True, text=True, stdin=subprocess.DEVNULL,
        )
        if r.returncode != 0:
            return []
        me = os.getpid()
        return [int(x) for x in r.stdout.split() if x.isdigit() and int(x) != me]
    fast = _win32_pids_by_name(exe_names)
    if fast is not None:
        return fast
    pids = []
    for name in exe_names:
        ps = f"Get-CimInstance Win32_Process -Filter \"Name='{name}'\" | Select-Object ProcessId,CommandLine | ConvertTo-Json -Compress"
        res = run_ps1(ps)
        out = res.stdout.strip()
        if not out:
            continue
        try:
            data = json.loads(out)
            rows = data if isinstance(data, list) else [data]
            for r in rows:
                pids.append(int(r["ProcessId"]))
        except Exception:
            pass
    return pids


CONSOLE_EXES = ["Colab-yoga.exe"]


def console_job_running() -> str:
    """The bridge command a console is running that must not end halfway: its processes end with
    the console, and a machine just given would be left billing."""
    if sys.platform == "win32":
        out = run_ps1("Get-CimInstance Win32_Process -Filter \"Name='python.exe'\" | ForEach-Object CommandLine").stdout
    else:
        out = subprocess.run(["ps", "-axo", "command"], capture_output=True, text=True, stdin=subprocess.DEVNULL).stdout
    found = re.search(r"colab_yoga_bridge\.py\"? (wake|stop_all)\b", out)
    return found.group(1) if found else ""


def close_consoles(paths: InstallPaths, no_restart: bool, dry_run: bool) -> bool:
    """Close running consoles before their binary is replaced. The keeper is a separate
    process and keeps the GPU alive."""
    if no_restart or dry_run or paths.is_sandbox:
        return False
    running_pids = get_gui_pids(CONSOLE_EXES)
    if not running_pids:
        return False
    job = console_job_running()
    if job:
        raise SystemExit(f"console: '{job}' is running. Let it finish or stop it in the console, then run this again.")
    print(f"console: closing running instances (PIDs: {running_pids})...")
    if sys.platform == "win32":
        for pid in running_pids:
            subprocess.run(["taskkill", "/PID", str(pid)], capture_output=True)
        time.sleep(2)
        for pid in running_pids:
            subprocess.run(["taskkill", "/PID", str(pid), "/F"], capture_output=True)
    else:
        for pid in running_pids:
            try:
                os.kill(pid, signal.SIGTERM)
            except OSError:
                pass
        time.sleep(2)
        for pid in get_gui_pids(CONSOLE_EXES):
            try:
                os.kill(pid, signal.SIGKILL)
            except OSError:
                pass
    deadline = time.time() + 10
    while get_gui_pids(CONSOLE_EXES) and time.time() < deadline:
        time.sleep(0.5)
    return True


def relaunch_console(paths: InstallPaths, was_running: bool):
    if was_running and app_binary_exists(paths.target_exe):
        print(f"console: launching {paths.target_exe.name}...")
        if sys.platform == "darwin":
            subprocess.Popen(
                ["open", "-a", str(paths.target_exe)],
                stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, close_fds=True,
            )
        else:
            # Through Explorer, as a double click does: a direct child stays in this process's
            # job, and a coding agent's host ends that whole job when its session is over.
            explorer = Path(os.environ.get("SystemRoot", r"C:\Windows")) / "explorer.exe"
            try:
                subprocess.Popen([str(explorer), str(paths.target_exe)], close_fds=True)
                deadline = time.perf_counter() + 10
                while time.perf_counter() < deadline:
                    if get_gui_pids(CONSOLE_EXES):
                        return
                    time.sleep(0.05)
            except OSError:
                pass
            # No desktop to ask: start it directly. A second copy only shows the first one's window.
            flags = getattr(subprocess, "DETACHED_PROCESS", 0) | getattr(subprocess, "CREATE_NEW_PROCESS_GROUP", 0)
            subprocess.Popen([str(paths.target_exe)], cwd=str(paths.target_install), creationflags=flags, close_fds=True)


# ─── Main ────────────────────────────────────────────────────────────────────────

def main(argv=None) -> int:
    t0 = time.perf_counter()
    parser = argparse.ArgumentParser(description="Colab-yoga Installer")
    parser.add_argument("--check", action="store_true", help="Prepare the embedded runtime and the dev-venv, run AST, nsh check, the console tests "
                        "and the bridge & server unit tests in parallel, then exit")
    parser.add_argument("--console-only", action="store_true",
                        help="Fast path: rebuild and replace only the console, leaving runtime, bridge, server and keeper untouched")
    parser.add_argument("--test", action="store_true", help="With --console-only: also run console tests before building")
    parser.add_argument("--dry-run", action="store_true", help="Show actions without modifying files")
    parser.add_argument("--no-restart", action="store_true", help="Do not close or restart running GUI")
    parser.add_argument("--replace", action="store_true", help="Install over the Colab-yoga already on this machine")
    parser.add_argument("--root", type=str, default=None, help="Sandbox root directory")
    parser.add_argument("--embed-zip", type=str, default=None,
                        help="Local copy of the pinned CPython embeddable zip (SHA-256 is still checked)")
    args = parser.parse_args(argv)

    paths = InstallPaths(args.root)
    mode = "console-only" if args.console_only else ("check" if args.check else "full")
    print(f"Colab-yoga installer ({mode}): target={paths.target_install}, sandbox={paths.is_sandbox}")

    # This branch is a trial: it does not take the place of an installed release unless told to.
    if not (args.check or args.dry_run or args.replace or paths.is_sandbox) and app_binary_exists(paths.target_exe):
        print(f"{paths.target_exe} is already installed. This branch is a trial of the console on nsh; to try it beside "
              "the installed one, build a portable zip with tools/package.py. To install over it, add --replace.")
        return 1

    state = {"closed": False, "was_running": False, "keeper_stopped": False}

    def close_app():
        if state["closed"] or args.check:
            return
        state["closed"] = True
        state["was_running"] = close_consoles(paths, args.no_restart, args.dry_run)

    def stop_keeper_once():
        if state["keeper_stopped"] or args.check or args.console_only:
            return
        state["keeper_stopped"] = True
        stop_keeper(paths, args.dry_run)

    if args.console_only:
        if not (paths.target_install / "bridge" / "colab_yoga_bridge.py").is_file() and not args.dry_run:
            print(f"error: {paths.target_install} is not installed yet; run 'python tools/install.py' once first.")
            return 1
        if bridge_needs_update(paths) and not args.dry_run:
            print("error: bridge changed since the last install; run full 'python tools/install.py' instead of --console-only.")
            return 1
        try:
            ok, _ = check_console(paths, run_tests_flag=args.test, capture=False)
            if not ok:
                print("Console check FAILED")
                return 1
            built = build_console(paths, args.dry_run)
            close_app()
            layout_install_dir(paths, built, args.dry_run, console_only=True)
            print("keeper: untouched (--console-only)")
        finally:
            relaunch_console(paths, state["was_running"])
        print(f"Done in {time.perf_counter() - t0:.2f}s")
        return 0

    try:
        # The checks run on the bundled runtime, so it and its packages come first.
        ensure_runtime(paths, args.dry_run, args.embed_zip)
        ensure_site_packages(paths, args.dry_run, before_replace=lambda: (close_app(), stop_keeper_once()))

        # (a) Check
        if not run_all_checks(paths):
            print("Check phase FAILED")
            return 1
        if args.check:
            print("Check phase PASSED (--check stops here)")
            return 0

        # (b) Build console
        built = build_console(paths, args.dry_run)

        # (c) Lay out install directory; stop keeper only when bridge/site-packages actually changed.
        close_app()
        if bridge_needs_update(paths):
            stop_keeper_once()
        elif not state["keeper_stopped"]:
            print("keeper: untouched (bridge unchanged)")
        layout_install_dir(paths, built, args.dry_run)

        # (d) Shortcuts
        setup_shortcuts(paths, args.dry_run)
    finally:
        if not args.check:
            relaunch_console(paths, state["was_running"])

    rt_mb = get_dir_size_mb(paths.target_install / "runtime")
    sp_mb = get_dir_size_mb(paths.target_install / "site-packages")
    print(f"\nInstalled size: runtime={rt_mb:.1f} MB, site-packages={sp_mb:.1f} MB, total={rt_mb + sp_mb:.1f} MB (done in {time.perf_counter() - t0:.2f}s)")
    return 0


if __name__ == "__main__":
    sys.exit(main())
