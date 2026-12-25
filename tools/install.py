#!/usr/bin/env python3
"""
Installer for Colab-yoga.

Builds the console executable, prepares the bundled Python runtime and its packages
(downloaded and pinned, nothing is copied from another application), lays out the install
directory, manages shortcuts, and closes/restarts the console GUI.

Run it with a Python 3.10+ that has pip (python.org); that Python only runs this
script and pip. The installed app runs on its own runtime\\python.exe.

Usage:
  python tools/install.py                 # Full install / sync
  python tools/install.py --console-only  # Fast UI hot-swap (~2-3s): rebuild console only, keep live GPU & keeper untouched
  python tools/install.py --check         # Prepare runtime + dev-venv, run AST/go vet/go test/unit tests in parallel, stop
  python tools/install.py --dry-run       # Show actions without modifying files
  python tools/install.py --no-restart    # Do not close or launch the GUI
  python tools/install.py --root <dir>    # Redirect all locations under a sandbox root
  python tools/install.py --embed-zip <f> # Use a local copy of the pinned embeddable zip
"""
from __future__ import annotations

import argparse
import ast
import concurrent.futures
import ctypes
import hashlib
import importlib.util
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

sys.path.insert(0, str(Path(__file__).resolve().parent))
import model_kit  # noqa: E402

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




_NO_WINDOW = getattr(subprocess, "CREATE_NO_WINDOW", 0)
DEV_VENV_STAMP = ".reqs-sha256"


def _quiet_kwargs() -> dict:
    return {"creationflags": _NO_WINDOW} if sys.platform == "win32" else {}


def run_ps1(script_content: str, args: list[str] | None = None, env: dict | None = None) -> subprocess.CompletedProcess:
    """Run a PowerShell script via pwsh -NoProfile -File (never powershell.exe)."""
    if shutil.which("pwsh") is None:
        raise SystemExit("PowerShell 7 (pwsh) is required: winget install Microsoft.PowerShell")
    with tempfile.NamedTemporaryFile("w", suffix=".ps1", delete=False, encoding="utf-8") as tf:
        tf.write(script_content)
        tmp_name = tf.name
    try:
        cmd = ["pwsh", "-NoProfile", "-File", tmp_name] + (args or [])
        return subprocess.run(cmd, capture_output=True, text=True, env=env, stdin=subprocess.DEVNULL, **_quiet_kwargs())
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


def find_go() -> str | None:
    found = shutil.which("go")
    if found:
        return found
    candidates = [Path(os.environ.get("LOCALAPPDATA", "")) / "Programs" / "Go" / "bin" / "go.exe"]
    if sys.platform == "darwin":
        candidates = [Path("/opt/homebrew/bin/go"), Path("/usr/local/bin/go")]
    for local in candidates:
        if local.is_file():
            go_dir = str(local.parent)
            if go_dir not in os.environ.get("PATH", ""):
                os.environ["PATH"] = go_dir + os.pathsep + os.environ.get("PATH", "")
            return str(local)
    return None


def go_env() -> dict[str, str]:
    env = dict(os.environ)
    env.setdefault("GOTOOLCHAIN", "auto")
    return env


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
        r = subprocess.run(
            cmd + ["-c", code],
            capture_output=True, stdin=subprocess.DEVNULL, timeout=60, **_quiet_kwargs(),
        )
    except (OSError, subprocess.TimeoutExpired):
        return False
    return r.returncode == 0


def find_pip_python(paths: InstallPaths | None = None) -> list[str] | None:
    candidates = host_pythons(paths)
    for cmd in candidates:
        if cmd == [sys.executable] and sys.version_info >= (3, 10) and importlib.util.find_spec("pip") is not None:
            return cmd
        if python_can(cmd, "import sys, pip; assert sys.version_info >= (3, 10)"):
            return cmd
    for cmd in candidates:
        if cmd == [sys.executable] and importlib.util.find_spec("pip") is not None:
            return cmd
        if python_can(cmd, "import pip"):
            return cmd
    return None


def find_dev_python(paths: InstallPaths | None = None) -> list[str] | None:
    base = os.environ.get("COLAB_YOGA_DEV_PYTHON")
    candidates = [[base]] if base else host_pythons(paths)
    for cmd in candidates:
        if (
            cmd == [sys.executable]
            and sys.version_info >= (3, 10)
            and importlib.util.find_spec("venv") is not None
            and importlib.util.find_spec("ensurepip") is not None
        ):
            return cmd
        if python_can(cmd, "import sys, venv, ensurepip; assert sys.version_info >= (3, 10)"):
            return cmd
    return None


def _dev_venv_python(paths: InstallPaths) -> Path:
    return paths.target_config / "dev-venv" / ("Scripts/python.exe" if sys.platform == "win32" else "bin/python")


def _dev_venv_stamp(paths: InstallPaths) -> Path:
    return paths.target_config / "dev-venv" / DEV_VENV_STAMP


def _read_stamp(path: Path) -> str:
    try:
        return path.read_text(encoding="ascii").strip()
    except OSError:
        return ""


def _write_stamp(path: Path, digest: str) -> None:
    tmp = path.with_name(path.name + ".tmp")
    tmp.write_text(digest + "\n", encoding="ascii")
    os.replace(tmp, path)


def server_dev_venv_ready(paths: InstallPaths) -> bool:
    """True when dev-venv already matches server/requirements-dev.txt (zero subprocesses)."""
    vpy = _dev_venv_python(paths)
    reqs = paths.repo / "server" / "requirements-dev.txt"
    stamp = _dev_venv_stamp(paths)
    return vpy.is_file() and reqs.is_file() and stamp.is_file() and _read_stamp(stamp) == sha256_of(reqs)


def _ensure_server_test_python(paths: InstallPaths, *, capture: bool = False) -> tuple[str | None, str]:
    """Prepare dev-venv for server/test_server.py and return (python_path, diagnostic_output).
    Warm runs short-circuit via a SHA-256 stamp of server/requirements-dev.txt without spawning
    a probe subprocess."""
    venv = paths.target_config / "dev-venv"
    vpy = _dev_venv_python(paths)
    reqs = paths.repo / "server" / "requirements-dev.txt"
    stamp = _dev_venv_stamp(paths)
    if not reqs.is_file():
        return None, f"missing {reqs}\n"
    want_sha = sha256_of(reqs)
    if vpy.is_file() and stamp.is_file() and _read_stamp(stamp) == want_sha:
        return str(vpy), ""

    out: list[str] = []
    run_kw: dict = dict(stdin=subprocess.DEVNULL, timeout=600, **_quiet_kwargs())
    if capture:
        run_kw.update(capture_output=True, text=True, encoding="utf-8", errors="replace")

    created = False
    if not vpy.is_file():
        cmd = find_dev_python(paths)
        if not cmd:
            return None, "no Python 3.10+ with venv and ensurepip found\n"
        if not capture:
            print(f"Creating the server-test venv at {venv} ...")
        venv.parent.mkdir(parents=True, exist_ok=True)
        r_venv = subprocess.run(cmd + ["-m", "venv", str(venv)], **run_kw)
        if capture:
            out.append((r_venv.stdout or "") + (r_venv.stderr or ""))
        if r_venv.returncode != 0 or not vpy.is_file():
            return None, "".join(out) or f"failed to create server-test venv at {venv}\n"
        created = True

    # Fresh venv or modified requirements-dev.txt (existing stamp mismatch): install directly.
    # Pre-existing legacy venv with no stamp: probe once before deciding to pip install.
    need_install = created or stamp.is_file()
    if not need_install:
        probe = subprocess.run(
            [str(vpy), "-c", "import fastapi, httpx"],
            capture_output=True, text=True, encoding="utf-8", errors="replace",
            stdin=subprocess.DEVNULL, timeout=60, **_quiet_kwargs(),
        )
        need_install = probe.returncode != 0

    if need_install:
        r_pip = subprocess.run(
            [str(vpy), "-m", "pip", "install", "--disable-pip-version-check", "--no-input", "-q", "-r", str(reqs)],
            **run_kw,
        )
        if capture:
            out.append((r_pip.stdout or "") + (r_pip.stderr or ""))
        if r_pip.returncode != 0:
            return None, "".join(out) or f"pip install -r {reqs} failed (exit {r_pip.returncode})\n"

    _write_stamp(stamp, want_sha)
    return str(vpy), "".join(out)


def server_test_python(paths: InstallPaths) -> str | None:
    """A Python with fastapi for server/test_server.py. The Windows embeddable runtime has
    neither fastapi nor pip, so a dev venv is made once under the config dir from a Python
    with venv + ensurepip (COLAB_YOGA_DEV_PYTHON, else bundled/host Python 3.10+)."""
    vpy, _ = _ensure_server_test_python(paths, capture=False)
    return vpy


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


def site_packages_ready(paths: InstallPaths) -> bool:
    reqs = paths.repo / "bridge" / "requirements.txt"
    sp = paths.target_install / "site-packages"
    want = locked_pins(reqs)
    return bool(want) and installed_pins(sp) == want and (sp / "colab_cli").is_dir()


def ensure_site_packages(
    paths: InstallPaths,
    dry_run: bool,
    before_replace=None,
    *,
    capture: bool = False,
) -> bool:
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
        "-m", "pip", "install", "--disable-pip-version-check", "--no-input", "--no-compile",
        "--target", str(staging),
        *platform_args, "--python-version", f"{PYTHON_TAG[0]}.{PYTHON_TAG[1:]}",
        "--only-binary=:all:", "--no-deps", "--require-hashes", "-r", str(reqs),
    ]
    print(f"site-packages: installing {len(want)} pinned packages with {' '.join(pip_py)} -m pip ...")
    run_kw: dict = dict(stdin=subprocess.DEVNULL, **_quiet_kwargs())
    if capture:
        run_kw.update(capture_output=True, text=True, encoding="utf-8", errors="replace")
    r = subprocess.run(cmd, **run_kw)
    if r.returncode != 0:
        if staging.exists():
            _force_rmtree(staging)
        detail = ((r.stdout or "") + (r.stderr or "")).strip() if capture else ""
        msg = "pip install of bridge/requirements.txt failed"
        raise RuntimeError(f"{msg}:\n{detail}" if detail else f"{msg} (see the output above)")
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

# Slowest bridge test files first so long-tail jobs claim worker slots immediately.
_BRIDGE_TEST_PRIORITY = (
    "test_keep.py",
    "test_bridge.py",
    "test_grab.py",
    "test_add_model.py",
    "test_auth_failures.py",
    "test_credit_lots.py",
    "test_installer.py",
    "test_generic_repo.py",
)

# These take longest and would hold up everything else: each of their tests runs in one of so many
# processes.
_BRIDGE_TEST_PARTS = {"test_keep.py": 3, "test_bridge.py": 2}
_SERVER_TEST_PARTS = 4

_TEST_PART_CODE = r"""
import importlib.util, sys, unittest
path, part, parts = sys.argv[1], int(sys.argv[2]), int(sys.argv[3])
spec = importlib.util.spec_from_file_location("part", path)
sys.modules["part"] = module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)

def each(suite):
    for t in suite:
        yield from each(t) if isinstance(t, unittest.TestSuite) else [t]

tests = list(each(unittest.defaultTestLoader.loadTestsFromModule(module)))[part::parts]
result = unittest.TextTestRunner().run(unittest.TestSuite(tests))
sys.exit(not (tests and result.wasSuccessful()))
"""

_BRIDGE_SMOKE_CODE = r"""
import contextlib
import glob
import io
import json
import sys
import uuid
import xml.sax.saxutils

bridge_dir = sys.argv[1]
sys.path.insert(0, bridge_dir)

import colab_yoga_bridge as cb
import credit_lots
import keep_policy

# 1. All bridge modules, CLI parser and subcommand wiring.
buf = io.StringIO()
with contextlib.redirect_stdout(buf):
    try:
        cb.main(["--help"])
    except SystemExit as exc:
        assert exc.code == 0, f"unexpected --help exit code: {exc.code}"
help_out = buf.getvalue()
for subcmd in ("auth_status", "wake", "stop_all", "discover_url", "keeper", "keep", "credits", "push_runners"):
    assert subcmd in help_out, f"missing subcommand in --help: {subcmd}"
for fn_name in (
    "cmd_auth_status", "cmd_auth_url", "cmd_auth_code", "cmd_auth_logout",
    "cmd_wake", "cmd_stop_all", "cmd_discover_url", "cmd_keeper",
    "cmd_mcp_start", "cmd_model", "cmd_keep", "cmd_credits", "cmd_push_runners",
):
    assert callable(getattr(cb, fn_name)), f"missing bridge handler: {fn_name}"
assert keep_policy.choice("idle", 1000.0)["minutes"] == keep_policy.DEFAULT_MINUTES
assert credit_lots.observe(None, 1000.0, 50.0)["lots"][0]["left"] == 50.0
assert xml.sax.saxutils.escape("<x>") == "&lt;x&gt;"
assert callable(glob.glob) and uuid.uuid4() is not None

# 2. OAuth2, google-auth, google-auth-oauthlib, and cryptography RSA backend (offline).
client_cfg = cb._load_client_config()
assert isinstance(client_cfg, dict) and client_cfg
assert cb.Request() is not None
creds = cb.Credentials(
    token="smoke-tok",
    refresh_token="smoke-ref",
    token_uri="https://oauth2.googleapis.com/token",
    client_id="smoke-id",
    client_secret="smoke-sec",
    scopes=cb._cli_auth.PUBLIC_SCOPES,
)
assert json.loads(creds.to_json())["refresh_token"] == "smoke-ref"
flow = cb.InstalledAppFlow.from_client_config(client_cfg, cb._cli_auth.PUBLIC_SCOPES)
flow.redirect_uri = cb._cli_auth.REMOTE_REDIRECT_URI
auth_url, _ = flow.authorization_url(prompt="select_account consent", token_usage="remote")
assert auth_url.startswith("https://")
from google.auth.crypt import rsa as _google_rsa
assert hasattr(_google_rsa, "RSASigner") and hasattr(_google_rsa, "RSAVerifier")

# 3. colab_cli client, Pydantic models, session store (isolated HOME) and ContentsClient.
from google.auth.transport.requests import AuthorizedSession
from colab_cli.client import Client, Prod
assert Client(Prod, AuthorizedSession(creds)) is not None
assert cb.resolve_assign_shape(cb.Accelerator.A100, high_mem=True) == cb.Shape.HIGH_RAM
asgn = cb.Assignment(
    endpoint="ep-smoke",
    runtimeProxyInfo={"token": "tok", "tokenExpiresInSeconds": 60, "url": "https://example.invalid"},
)
assert asgn.endpoint == "ep-smoke"
sess = cb.SessionState(
    name="smoke",
    token="tok",
    url="https://example.invalid",
    endpoint="ep-smoke",
    variant=cb.Variant.GPU.value,
    accelerator=cb.Accelerator.G4.value,
    machine_shape=cb.Shape.STANDARD.name,
)
assert isinstance(cb.state.store.list(), (dict, list))
contents_cls = cb.ContentsClient._load()
assert contents_cls(sess) is not None

# 4. ColabRuntime and its lazy jupyter_kernel_client / jupyter_client / dateutil path (offline).
rt_cls = cb.ColabRuntime._load()
rt = rt_cls(sess.url, sess.token, session_name=sess.name)
assert rt is not None
import jupyter_kernel_client
from jupyter_kernel_client.wsclient import (
    JupyterSubprotocol,
    KernelWebSocketClient,
    deserialize_msg_from_ws_default,
    deserialize_msg_from_ws_v1,
)
kc_cls = (
    getattr(jupyter_kernel_client, "ColabKernelClient", None)
    or getattr(jupyter_kernel_client, "KernelClient", None)
    or jupyter_kernel_client.JupyterKernelClient
)
kc = kc_cls(server_url=sess.url, token=sess.token, kernel_id=None)
assert kc is not None
ws = KernelWebSocketClient(
    endpoint="wss://example.invalid/api/kernels/1/channels",
    token="tok",
    subprotocol=JupyterSubprotocol.DEFAULT,
)
assert ws.session is not None
assert callable(deserialize_msg_from_ws_default) and callable(deserialize_msg_from_ws_v1)
from jupyter_client.jsonutil import extract_dates
from jupyter_client.session import Session
parsed = extract_dates({"utc": "2026-01-01T00:00:00Z", "naive": "2026-01-01T00:00:00"})
assert parsed["utc"].tzinfo is not None and parsed["naive"].tzinfo is not None
assert Session(key=b"smoke") is not None
rt.stop(shutdown_kernel=False)

# 5. OS keyring backend discovery (*.dist-info entry points) and native backend construction
#    without reading or writing any credential in the OS store.
import keyring
import keyring.backend
backends = keyring.backend.get_all_keyring()
if sys.platform == "win32":
    from keyring.backends.Windows import WinVaultKeyring
    assert WinVaultKeyring.priority > 0
    assert any(isinstance(b, WinVaultKeyring) for b in backends), f"WinVaultKeyring not in {backends}"
    assert WinVaultKeyring() is not None
elif sys.platform == "darwin":
    from keyring.backends.macOS import Keyring as MacKeyring
    assert MacKeyring.priority > 0
    assert any(isinstance(b, MacKeyring) for b in backends), f"macOS Keyring not in {backends}"
    assert MacKeyring() is not None

print("bridge runtime smoke OK")
"""


def check_bridge_runtime(install_dir: Path, bridge_dir: Path | None = None) -> tuple[bool, float, str]:
    """Import and construct every bridge entry point, lazy colab_cli / jupyter_kernel_client path,
    and the native OS keyring backend inside the bundled runtime (offline, isolated HOME)."""
    t0 = time.perf_counter()
    py = bundled_python(install_dir)
    if not py.is_file():
        return False, time.perf_counter() - t0, f"bundled Python missing at {py}\n"
    bdir = bridge_dir if bridge_dir is not None else (install_dir / "bridge")
    with tempfile.TemporaryDirectory(prefix="colab-yoga-smoke-") as tmp:
        root = Path(tmp)
        local_dir = root / "AppData" / "Local"
        roaming_dir = root / "AppData" / "Roaming"
        home_dir = root / "Home"
        for d in (local_dir, roaming_dir, home_dir, home_dir / ".config" / "colab-cli"):
            d.mkdir(parents=True, exist_ok=True)
        env = dict(os.environ)
        # Force real OS keyring backend discovery/instantiation (no credentials are read or written).
        env.pop("PYTHON_KEYRING_BACKEND", None)
        env.update({
            "LOCALAPPDATA": str(local_dir),
            "APPDATA": str(roaming_dir),
            "USERPROFILE": str(home_dir),
            "HOME": str(home_dir),
            "XDG_CONFIG_HOME": str(home_dir / ".config"),
            "XDG_DATA_HOME": str(local_dir),
            "PYTHONDONTWRITEBYTECODE": "1",
            "PYTHONUTF8": "1",
        })
        r = subprocess.run(
            [str(py), "-s", "-B", "-X", "utf8", "-c", _BRIDGE_SMOKE_CODE, str(bdir)],
            capture_output=True, text=True, encoding="utf-8", errors="replace",
            env=env, stdin=subprocess.DEVNULL, timeout=120, **_quiet_kwargs(),
        )
    dt = time.perf_counter() - t0
    return r.returncode == 0, dt, (r.stdout + r.stderr)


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


def _run_go_cmd(console_dir: Path, go: str, args: list[str], label: str, capture: bool) -> tuple[bool, float, str]:
    t0 = time.perf_counter()
    run_kw: dict = dict(cwd=console_dir, env=go_env(), stdin=subprocess.DEVNULL, **_quiet_kwargs())
    if capture:
        run_kw.update(capture_output=True, text=True, encoding="utf-8", errors="replace")
    res = subprocess.run([go, *args], **run_kw)
    dt = time.perf_counter() - t0
    out = (res.stdout + res.stderr) if capture else ""
    if res.returncode != 0:
        if not capture:
            print(f"console: {label} FAILED")
        return False, dt, out + f"console: {label} FAILED\n"
    if not capture:
        print(f"console: {label} OK")
    return True, dt, out + f"console: {label} OK\n"


def check_go(console_dir: Path, run_tests_flag: bool = True, capture: bool = False) -> tuple[bool, str]:
    go = find_go()
    if not console_dir.is_dir():
        return True, ""
    if not go:
        return True, "console check: skipped (Go not found)\n"
    out: list[str] = []
    ok, _, vet_out = _run_go_cmd(console_dir, go, ["vet", "./..."], "go vet", capture)
    out.append(vet_out)
    if not ok or not run_tests_flag:
        return ok, "".join(out)
    ok, _, test_out = _run_go_cmd(console_dir, go, ["test", "./..."], "go test", capture)
    out.append(test_out)
    return ok, "".join(out)


def _run_py_test(label: str, cmd: list[str]) -> tuple[str, bool, float, str]:
    t0 = time.perf_counter()
    r = subprocess.run(
        cmd, capture_output=True, text=True, encoding="utf-8", errors="replace",
        stdin=subprocess.DEVNULL, **_quiet_kwargs(),
    )
    dt = time.perf_counter() - t0
    return label, r.returncode == 0, dt, (r.stdout + r.stderr)


def _ordered_bridge_tests(repo: Path) -> list[Path]:
    rank = {name: i for i, name in enumerate(_BRIDGE_TEST_PRIORITY)}
    files = list((repo / "bridge").glob("test_*.py"))
    files.sort(key=lambda p: (rank.get(p.name, len(rank)), p.name))
    return files


def run_all_checks(
    paths: InstallPaths,
    *,
    prepare: bool = False,
    dry_run: bool = False,
    embed_zip: str | None = None,
    before_replace=None,
    go_test_extra_args: list[str] | None = None,
    timings: dict | None = None,
) -> bool:
    """Run all checks in a dependency-aware parallel DAG (long-tail tasks first).
    When prepare=True, also ensures runtime and site-packages in parallel with independent
    Go and server checks (respecting host pip / venv availability on macOS)."""
    t0 = time.perf_counter()
    t_ast0 = time.perf_counter()
    if not check_ast(paths.repo):
        if timings is not None:
            timings["ast"] = (time.perf_counter() - t_ast0) * 1000.0
            timings["total"] = (time.perf_counter() - t0) * 1000.0
        return False
    ast_ms = (time.perf_counter() - t_ast0) * 1000.0

    stage_ms: dict[str, float] = {
        "ast": ast_ms,
        "ensure_runtime": 0.0,
        "ensure_site_packages": 0.0,
        "server_dev_venv": 0.0,
        "go_vet": 0.0,
        "go_test": 0.0,
        "server_tests": 0.0,
        "bridge_smoke": 0.0,
    }
    bridge_per_file: dict[str, float] = {}

    bridge_files = _ordered_bridge_tests(paths.repo)
    server_test = paths.repo / "server" / "test_server.py"
    has_server = server_test.is_file()
    go = find_go() if paths.console_src.is_dir() else None

    t_rt_chk = time.perf_counter()
    need_rt = prepare and not dry_run and not bundled_python(paths.target_install).is_file()
    if not need_rt:
        stage_ms["ensure_runtime"] = (time.perf_counter() - t_rt_chk) * 1000.0
    t_sp_chk = time.perf_counter()
    need_sp = prepare and not dry_run and not site_packages_ready(paths)
    if not need_sp:
        stage_ms["ensure_site_packages"] = (time.perf_counter() - t_sp_chk) * 1000.0
    host_pip_ok = (not need_sp) or (find_pip_python(None) is not None)
    host_venv_ok = (not has_server) or server_dev_venv_ready(paths) or (not need_rt) or (find_dev_python(None) is not None)

    ok = True
    workers = min(10, max(4, os.cpu_count() or 4))
    check_futs: dict[concurrent.futures.Future, str] = {}

    def _submit_server(pool: concurrent.futures.ThreadPoolExecutor) -> None:
        def _server_job() -> tuple[str, bool, float, str]:
            st0 = time.perf_counter()
            vt0 = time.perf_counter()
            spy, setup_out = _ensure_server_test_python(paths, capture=True)
            stage_ms["server_dev_venv"] = (time.perf_counter() - vt0) * 1000.0
            if spy is None:
                detail = setup_out + "no Python with fastapi (see server/requirements-dev.txt)\n"
                return "server/test_server.py", False, time.perf_counter() - st0, detail
            tt0 = time.perf_counter()
            with concurrent.futures.ThreadPoolExecutor(_SERVER_TEST_PARTS) as parts:
                ran = list(parts.map(
                    lambda part: _run_py_test("server/test_server.py", [
                        spy, "-X", "utf8", "-c", _TEST_PART_CODE, str(server_test), str(part), str(_SERVER_TEST_PARTS)]),
                    range(_SERVER_TEST_PARTS)))
            stage_ms["server_tests"] = (time.perf_counter() - tt0) * 1000.0
            ran.append(_run_py_test("server/test_llm_pass.py", [spy, "-X", "utf8", str(server_test.with_name("test_llm_pass.py"))]))
            test_out = "".join(out for _, passed, _, out in ran if not passed)
            return "server/test_server.py", all(r[1] for r in ran), time.perf_counter() - st0, setup_out + test_out

        check_futs[pool.submit(_server_job)] = "server/test_server.py"

    def _submit_bridge_suite(pool: concurrent.futures.ThreadPoolExecutor) -> None:
        py = find_python(paths)
        for bf in bridge_files:
            rel = bf.relative_to(paths.repo).as_posix()
            parts = _BRIDGE_TEST_PARTS.get(bf.name, 1)
            for part in range(parts):
                def _bf_job(rel: str = rel, path: Path = bf, part: int = part, parts: int = parts) -> tuple[str, bool, float, str]:
                    label = rel if parts == 1 else f"{rel} {part + 1}/{parts}"
                    cmd = [str(path)] if parts == 1 else ["-c", _TEST_PART_CODE, str(path), str(part), str(parts)]
                    lbl, passed, dt, out = _run_py_test(label, [py, "-X", "utf8", *cmd])
                    bridge_per_file[rel] = max(bridge_per_file.get(rel, 0.0), dt * 1000.0)
                    return lbl, passed, dt, out

                check_futs[pool.submit(_bf_job)] = rel

        if not (dry_run and not bundled_python(paths.target_install).is_file()):
            def _smoke_job() -> tuple[str, bool, float, str]:
                passed, dt, out = check_bridge_runtime(paths.target_install, bridge_dir=paths.repo / "bridge")
                stage_ms["bridge_smoke"] = dt * 1000.0
                return "bridge runtime smoke", passed, dt, out

            check_futs[pool.submit(_smoke_job)] = "bridge runtime smoke"

    with concurrent.futures.ThreadPoolExecutor(max_workers=workers) as pool:
        # 1. Start independent long-tail checks immediately.
        if paths.console_src.is_dir():
            if go:
                # Split Go build concurrency across parallel go test + go vet so they do not
                # double-subscribe all CPU cores and starve concurrent Python tests.
                go_p = str(max(1, (os.cpu_count() or 4) // 2))
                test_args = ["test", "-p", go_p, *(go_test_extra_args or ()), "./..."]
                vet_args = ["vet", "-p", go_p, "./..."]

                def _go_test_job() -> tuple[str, bool, float, str]:
                    gok, dt, gout = _run_go_cmd(paths.console_src, go, test_args, "go test", capture=True)
                    stage_ms["go_test"] = dt * 1000.0
                    return "console (go test)", gok, dt, gout

                def _go_vet_job() -> tuple[str, bool, float, str]:
                    gok, dt, gout = _run_go_cmd(paths.console_src, go, vet_args, "go vet", capture=True)
                    stage_ms["go_vet"] = dt * 1000.0
                    return "console (go vet)", gok, dt, gout

                check_futs[pool.submit(_go_test_job)] = "console (go test)"
                check_futs[pool.submit(_go_vet_job)] = "console (go vet)"
            else:
                print("console check: skipped (Go not found)")

        plugin_test = paths.repo / "plugins" / "magpie-colab-yoga" / "plugin.test.mjs"
        if plugin_test.is_file():
            node_exe = shutil.which("node")
            bun_exe = shutil.which("bun")
            if node_exe or bun_exe:
                def _plugin_test_job() -> tuple[str, bool, float, str]:
                    pt0 = time.perf_counter()
                    cmd = [node_exe, "--test", str(plugin_test)] if node_exe else [bun_exe, "test", str(plugin_test)]
                    r = subprocess.run(cmd, capture_output=True, text=True, stdin=subprocess.DEVNULL, **_quiet_kwargs())
                    dt = time.perf_counter() - pt0
                    stage_ms["magpie_plugin_test"] = dt * 1000.0
                    return "magpie plugin tests", r.returncode == 0, dt, (r.stdout or "") + (r.stderr or "")

                check_futs[pool.submit(_plugin_test_job)] = "magpie plugin tests"

        if has_server and host_venv_ok:
            _submit_server(pool)

        # 2. Prepare runtime & site-packages (in parallel with Go/server and with each other when host pip exists).
        prep_ok = True
        if need_rt or need_sp:
            def _rt_prep() -> tuple[str, bool, float, str]:
                pt0 = time.perf_counter()
                try:
                    ensure_runtime(paths, False, embed_zip)
                    dt = time.perf_counter() - pt0
                    stage_ms["ensure_runtime"] = dt * 1000.0
                    return "runtime setup", True, dt, ""
                except BaseException as exc:
                    dt = time.perf_counter() - pt0
                    stage_ms["ensure_runtime"] = dt * 1000.0
                    return "runtime setup", False, dt, f"{exc}\n"

            def _sp_prep() -> tuple[str, bool, float, str]:
                pt0 = time.perf_counter()
                try:
                    ensure_site_packages(paths, False, before_replace=before_replace, capture=True)
                    dt = time.perf_counter() - pt0
                    stage_ms["ensure_site_packages"] = dt * 1000.0
                    return "site-packages setup", True, dt, ""
                except BaseException as exc:
                    dt = time.perf_counter() - pt0
                    stage_ms["ensure_site_packages"] = dt * 1000.0
                    return "site-packages setup", False, dt, f"{exc}\n"

            prep_futs: list[concurrent.futures.Future] = []
            if need_rt and need_sp and host_pip_ok:
                prep_futs.append(pool.submit(_rt_prep))
                prep_futs.append(pool.submit(_sp_prep))
            elif need_rt and need_sp:
                def _rt_then_sp() -> tuple[str, bool, float, str]:
                    lbl, rok, rdt, rout = _rt_prep()
                    if not rok:
                        return lbl, False, rdt, rout
                    slbl, sok, sdt, sout = _sp_prep()
                    return slbl, sok, rdt + sdt, rout + sout

                prep_futs.append(pool.submit(_rt_then_sp))
            elif need_rt:
                prep_futs.append(pool.submit(_rt_prep))
            elif need_sp:
                prep_futs.append(pool.submit(_sp_prep))

            for pf in concurrent.futures.as_completed(prep_futs):
                label, passed, dt, output = pf.result()
                if not passed:
                    prep_ok = False
                    ok = False
                    print(f"{label} FAILED ({dt:.2f}s)")
                    if output.strip():
                        print(output.rstrip())

        # 3. Launch dependent checks once runtime & site-packages are ready.
        if prep_ok:
            if has_server and not host_venv_ok:
                _submit_server(pool)
            _submit_bridge_suite(pool)

        # 4. Collect every check future; never swallow errors or truncate failing output.
        for fut in concurrent.futures.as_completed(check_futs):
            fallback_label = check_futs[fut]
            try:
                label, passed, dt, output = fut.result()
            except BaseException as exc:
                ok = False
                print(f"{fallback_label} FAILED")
                print(f"{type(exc).__name__}: {exc}")
                continue
            if passed:
                print(f"{label} OK ({dt:.2f}s)")
            else:
                ok = False
                print(f"{label} FAILED ({dt:.2f}s)")
                if output.strip():
                    print(output.rstrip())

    total_s = time.perf_counter() - t0
    if timings is not None:
        timings.update(stage_ms)
        timings["bridge_per_file"] = bridge_per_file
        timings["bridge_tests_wall"] = max(bridge_per_file.values()) if bridge_per_file else 0.0
        timings["bridge_tests_sum"] = sum(bridge_per_file.values())
        timings["total"] = total_s * 1000.0
    print(f"Checks {'OK' if ok else 'FAILED'} in {total_s:.2f}s")
    return ok


# ─── Step (b): Build console ─────────────────────────────────────────────────────

def build_console(paths: InstallPaths, dry_run: bool) -> Path | None:
    if not paths.console_src.is_dir():
        print("console: source directory not found, skipping build")
        return None
    go = find_go()
    if not go:
        print("console: skipped build (Go not found)")
        return None
    skip_flag = "-skip-dmg" if sys.platform == "darwin" else "-skip-installer"
    if dry_run:
        print(f"console: [dry-run] would run 'go tool mygo build {skip_flag}'")
        return None
    cmd = [go, "tool", "mygo", "build", skip_flag]
    print(f"console: building via '{' '.join(cmd)}'...")
    res = subprocess.run(cmd, cwd=paths.console_src, env=go_env())
    if res.returncode != 0:
        raise RuntimeError("console: mygo build failed")
    if sys.platform == "darwin":
        goarch = "arm64" if platform.machine() == "arm64" else "amd64"
        dist_dir = paths.console_src / "dist" / f"darwin-{goarch}"
        apps = [p for p in dist_dir.glob("*.app") if p.is_dir()]
        if not apps:
            raise RuntimeError(f"console: no .app found in {dist_dir}")
        apps.sort(key=lambda p: p.stat().st_mtime, reverse=True)
        built_app = apps[0]
        print(f"console: successfully built {built_app.name} ({get_dir_size_mb(built_app):.1f} MB)")
        return built_app
    dist_dir = paths.console_src / "dist" / "windows-amd64"
    exes = list(dist_dir.glob("*.exe"))
    if not exes:
        raise RuntimeError(f"console: no .exe found in {dist_dir}")
    exes.sort(key=lambda p: p.stat().st_mtime, reverse=True)
    built_exe = exes[0]
    print(f"console: successfully built {built_exe.name} ({built_exe.stat().st_size / (1024*1024):.1f} MB)")
    return built_exe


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
    r = subprocess.run(
        [str(py)] + flags + [str(install_dir / "bridge" / "colab_yoga_bridge.py"), "--help"],
        capture_output=True, text=True, encoding="utf-8", env=env, stdin=subprocess.DEVNULL, **_quiet_kwargs(),
    )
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
    built_exe: Path | None,
    dry_run: bool,
    write_bytecode: bool = True,
    console_only: bool = False,
):
    print(f"install: laying out target at {paths.target_install}...")
    if not dry_run:
        paths.target_install.mkdir(parents=True, exist_ok=True)

    # 1. Colab-yoga.exe / Colab-yoga.app
    if built_exe and built_exe.is_dir():
        if dry_run:
            print(f"[dry-run] copytree: {built_exe} -> {paths.target_exe}")
        else:
            if paths.target_exe.is_symlink():
                paths.target_exe.unlink()
            elif paths.target_exe.exists():
                _force_rmtree(paths.target_exe)
            shutil.copytree(built_exe, paths.target_exe, symlinks=True)
    elif built_exe and built_exe.is_file():
        copy_file_if_changed(built_exe, paths.target_exe, dry_run)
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

    # 4. models/: what lists the models, from colab-gpu-llm-service.
    if not dry_run:
        model_kit.ensure(paths.target_install / "models", paths.cache_dir)

    # 4b. plugins/magpie-colab-yoga/: native Magpie provider plugin (zero external deps).
    plugin_src = paths.repo / "plugins" / "magpie-colab-yoga"
    if plugin_src.is_dir():
        plugin_dst = paths.target_install / "plugins" / "magpie-colab-yoga"
        for src_file in sorted(plugin_src.rglob("*")):
            if not src_file.is_file():
                continue
            rel = src_file.relative_to(plugin_src)
            if rel.name.endswith(".test.mjs") or rel.name.endswith(".test.js") or "node_modules" in rel.parts:
                continue
            dst_file = plugin_dst / rel
            if not dry_run:
                dst_file.parent.mkdir(parents=True, exist_ok=True)
            copy_file_if_changed(src_file, dst_file, dry_run)

    # 5. The bundled runtime must run the bridge.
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
    if dry_run:
        for lnk in needed:
            print(f"[dry-run] shortcut: create {lnk}")
        return
    ps_create = """
param(
    [string]$TargetPath,
    [string]$WorkingDir,
    [string]$Description,
    [string]$IconLocation,
    [Parameter(ValueFromRemainingArguments=$true)]
    [string[]]$LnkPaths
)
$ws = New-Object -ComObject WScript.Shell
foreach ($LnkPath in $LnkPaths) {
    $dir = [System.IO.Path]::GetDirectoryName($LnkPath)
    if (-not (Test-Path $dir)) {
        New-Item -ItemType Directory -Path $dir -Force | Out-Null
    }
    $s = $ws.CreateShortcut($LnkPath)
    $s.TargetPath = $TargetPath
    $s.WorkingDirectory = $WorkingDir
    $s.Description = $Description
    $s.IconLocation = "$IconLocation,0"
    $s.Save()
}
"""
    for lnk in needed:
        lnk.parent.mkdir(parents=True, exist_ok=True)
    res = run_ps1(
        ps_create,
        [str(paths.target_exe), str(paths.target_install), "Colab-yoga Console", str(paths.target_exe), *(str(p) for p in needed)],
    )
    if res.returncode == 0:
        for lnk in needed:
            print(f"shortcut: created {lnk}")
    else:
        print(f"warning: failed to create shortcuts: {res.stderr}")



# ─── Step (e): Restart console & keeper ──────────────────────────────────────────

def stop_grab(paths: InstallPaths, dry_run: bool):
    """A grab runs from the files that are about to be replaced. It is asked to stop, not killed: killed
    right after Colab said yes, it would leave a machine billing."""
    def runs() -> dict | None:
        try:
            st = json.loads((paths.target_config / "grab.json").read_text(encoding="utf-8"))
            return st if "ended" not in st and _pid_runs(int(st["pid"])) else None
        except (OSError, ValueError, KeyError):
            return None

    st = runs()
    if st is None:
        return
    if dry_run:
        print("[dry-run] grab: would stop")
        return
    print("grab: stopping (waits for the request in flight, up to a minute)...")
    (paths.target_config / "grab.stop").write_text(st["id"], encoding="ascii")
    for _ in range(140):
        if runs() is None:
            print("grab: stopped; start it again in the console")
            return
        time.sleep(0.5)
    raise SystemExit("grab: it does not stop. Try again once it has a machine or is stopped in the console.")


def _pid_runs(pid: int) -> bool:
    if sys.platform != "win32":
        try:
            os.kill(pid, 0)
            return True
        except OSError:
            return False
    import ctypes
    handle = ctypes.windll.kernel32.OpenProcess(0x00100000, False, pid)  # SYNCHRONIZE
    if not handle:
        return False
    try:
        return ctypes.windll.kernel32.WaitForSingleObject(handle, 0) == 0x102  # WAIT_TIMEOUT: not ended
    finally:
        ctypes.windll.kernel32.CloseHandle(handle)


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
            ("dwSize", wt.DWORD),
            ("cntUsage", wt.DWORD),
            ("th32ProcessID", wt.DWORD),
            ("th32DefaultHeapID", ctypes.c_void_p),
            ("th32ModuleID", wt.DWORD),
            ("cntThreads", wt.DWORD),
            ("th32ParentProcessID", wt.DWORD),
            ("pcPriClassBase", ctypes.c_long),
            ("dwFlags", wt.DWORD),
            ("szExeFile", wt.WCHAR * 260),
        ]

    wanted = {n.lower() for n in exe_names}
    me = os.getpid()
    k32 = ctypes.windll.kernel32
    k32.CreateToolhelp32Snapshot.restype = ctypes.c_void_p
    snap = k32.CreateToolhelp32Snapshot(TH32CS_SNAPPROCESS, 0)
    if not snap or snap == INVALID_HANDLE_VALUE:
        return None
    pids: list[int] = []
    try:
        pe = PROCESSENTRY32W(dwSize=ctypes.sizeof(PROCESSENTRY32W))
        if k32.Process32FirstW(ctypes.c_void_p(snap), ctypes.byref(pe)):
            while True:
                if pe.szExeFile.lower() in wanted and pe.th32ProcessID != me:
                    pids.append(int(pe.th32ProcessID))
                if not k32.Process32NextW(ctypes.c_void_p(snap), ctypes.byref(pe)):
                    break
    finally:
        k32.CloseHandle(ctypes.c_void_p(snap))
    return pids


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
    try:
        fast = _win32_pids_by_name(exe_names)
        if fast is not None:
            return fast
    except Exception:
        pass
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


def _wait_pids_gone(timeout_s: float, interval_s: float = 0.025) -> bool:
    deadline = time.perf_counter() + timeout_s
    while time.perf_counter() < deadline:
        if not get_gui_pids(CONSOLE_EXES):
            return True
        time.sleep(interval_s)
    return not get_gui_pids(CONSOLE_EXES)


def _hotswap_binary(paths: InstallPaths, trigger_exe: Path | None) -> Path | None:
    cand = trigger_exe if trigger_exe is not None else paths.target_exe
    if sys.platform == "darwin":
        bin_path = cand / "Contents" / "MacOS" / "Colab-yoga"
        return bin_path if bin_path.is_file() else None
    return cand if cand.is_file() else None


def close_consoles(paths: InstallPaths, no_restart: bool, dry_run: bool, trigger_exe: Path | None = None) -> bool:
    """Close running consoles before their binary is replaced. The keeper is a separate
    process and keeps the GPU alive."""
    if no_restart or dry_run or paths.is_sandbox:
        return False
    running_pids = get_gui_pids(CONSOLE_EXES)
    if not running_pids:
        return False
    t0 = time.perf_counter()
    print(f"console: closing running instances (PIDs: {running_pids})...")

    # Ask the running console to flush its one-shot warm UI state, remove its tray icon,
    # and exit cleanly (~50 ms). Older binaries that do not understand --hotswap fall
    # through to forced termination right after the short wait.
    signaler = _hotswap_binary(paths, trigger_exe)
    if signaler is not None:
        try:
            subprocess.run(
                [str(signaler), "--hotswap"],
                stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
                timeout=3,
            )
            if _wait_pids_gone(0.8):
                print(f"console: handed off cleanly via --hotswap ({(time.perf_counter() - t0) * 1000:.0f} ms)")
                return True
        except Exception:
            pass

    remaining = get_gui_pids(CONSOLE_EXES)
    if not remaining:
        return True
    if sys.platform == "win32":
        for pid in remaining:
            subprocess.run(["taskkill", "/F", "/PID", str(pid)], capture_output=True, stdin=subprocess.DEVNULL)
        _wait_pids_gone(5.0)
    else:
        for pid in remaining:
            try:
                os.kill(pid, signal.SIGTERM)
            except OSError:
                pass
        if not _wait_pids_gone(1.5):
            for pid in get_gui_pids(CONSOLE_EXES):
                try:
                    os.kill(pid, signal.SIGKILL)
                except OSError:
                    pass
            _wait_pids_gone(3.0)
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
    parser.add_argument("--check", action="store_true", help="Prepare the embedded runtime and the dev-venv, run AST, go vet, go test "
                        "and the bridge & server unit tests, then exit")
    parser.add_argument("-c", "--console-only", action="store_true",
                        help="Rebuild and hot-swap only the console binary without touching bridge, server, runtime, shortcuts or the live keeper")
    parser.add_argument("--test", action="store_true",
                        help="With --console-only, also run go test before building")
    parser.add_argument("--dry-run", action="store_true", help="Show actions without modifying files")
    parser.add_argument("--no-restart", action="store_true", help="Do not close or restart running GUI")
    parser.add_argument("--root", type=str, default=None, help="Sandbox root directory")
    parser.add_argument("--embed-zip", type=str, default=None,
                        help="Local copy of the pinned CPython embeddable zip (SHA-256 is still checked)")
    args = parser.parse_args(argv)

    paths = InstallPaths(args.root)
    mode = "console-only" if args.console_only else ("check" if args.check else "full")
    print(f"Colab-yoga installer ({mode}): target={paths.target_install}, sandbox={paths.is_sandbox}")

    state = {"closed": False, "was_running": False, "keeper_stopped": False}

    def close_app(trigger_exe: Path | None = None):
        if state["closed"] or args.check:
            return
        state["closed"] = True
        state["was_running"] = close_consoles(paths, args.no_restart, args.dry_run, trigger_exe=trigger_exe)

    def stop_keeper_once():
        if state["keeper_stopped"] or args.check or args.console_only:
            return
        state["keeper_stopped"] = True
        stop_grab(paths, args.dry_run)
        stop_keeper(paths, args.dry_run)

    if args.console_only:
        if not (paths.target_install / "bridge" / "colab_yoga_bridge.py").is_file() and not args.dry_run:
            print(f"error: {paths.target_install} is not installed yet; run 'python tools/install.py' once first.")
            return 1
        try:
            ok, _ = check_go(paths.console_src, run_tests_flag=args.test, capture=False)
            if not ok:
                print("Console check FAILED")
                return 1
            built_exe = build_console(paths, args.dry_run)
            close_app(trigger_exe=built_exe)
            layout_install_dir(paths, built_exe, args.dry_run, console_only=True)
            print("keeper: untouched (--console-only)")
        finally:
            relaunch_console(paths, state["was_running"])
        print(f"Done in {time.perf_counter() - t0:.2f}s")
        return 0

    try:
        # (a) Prepare runtime/site-packages and run all checks in a single dependency-aware DAG.
        if args.dry_run:
            ensure_runtime(paths, True, args.embed_zip)
            ensure_site_packages(paths, True)
            ok = run_all_checks(paths, prepare=False, dry_run=True)
        else:
            ok = run_all_checks(
                paths,
                prepare=True,
                dry_run=False,
                embed_zip=args.embed_zip,
                before_replace=lambda: (close_app(), stop_keeper_once()),
            )
        if not ok:
            print("Check phase FAILED")
            return 1
        if args.check:
            print("Check phase PASSED (--check stops here)")
            return 0

        # (b) Build console (while the running window stays open)
        built_exe = build_console(paths, args.dry_run)

        # (c) Lay out install directory; stop keeper only when bridge/site-packages actually changed.
        close_app(trigger_exe=built_exe)
        if bridge_needs_update(paths):
            stop_keeper_once()
        elif not state["keeper_stopped"]:
            print("keeper: untouched (bridge unchanged)")
        layout_install_dir(paths, built_exe, args.dry_run)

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
