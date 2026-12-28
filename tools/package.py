#!/usr/bin/env python3
"""
Builds the release package: a zip that runs from wherever it is unpacked, no installer.

  Colab-yoga-<version>-mygo-windows-amd64.zip
    Colab-yoga/
      Colab-yoga.exe
      runtime/            CPython embeddable (pinned and hash-checked by install.py)
      site-packages/      the bridge's pinned packages (bridge/requirements.txt)
      bridge/colab_yoga_bridge.py
      server/colab_yoga_server.py, vm_boot.py
      plugins/magpie-colab-yoga/   native Magpie dynamic provider plugin (zero dependencies)
      skills/colab-yoga/    the agent skill (SKILL.md, references/api.md), ready to copy
      README.txt, LICENSE, NOTICE

The package is staged exactly like an install (same code as tools/install.py, in a
temporary sandbox), then zipped. It never carries anything personal: runner scripts, settings,
keeper state, tokens or compiled .pyc files. The zip is audited for that before it is kept.

Usage:
  python tools/package.py --out <dir>             # build the exe, stage, zip, audit
  python tools/package.py --out <dir> --exe <f>   # use an already built Colab-yoga.exe
  python tools/package.py --out <dir> --embed-zip <f>
"""
from __future__ import annotations

import argparse
import concurrent.futures
import json
import os
import platform
import re
import shutil
import stat
import sys
import tempfile
import time
import zipfile
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import install  # noqa: E402

ROOT_NAME = "Colab-yoga"
# Which interface the package holds, in its name: a trial of another one goes by its own. The
# version itself stays a plain x.y.z, the only kind an installed console's update check reads.
EDITION = "mygo"

# Never in a package, wherever they sit in the tree.
FORBIDDEN_NAMES = {
    "colab_kernel_runners.json",
    "settings.json",
    "keeper.json",
    "install.json",
    "local_mcp_bridge.json",
    "hotswap.json",
}
FORBIDDEN_PATTERNS = (
    re.compile(r"(^|/)\.env($|\.)", re.I),
    re.compile(r"(^|/)[^/]*token[^/]*\.json$", re.I),
    re.compile(r"(^|/)[^/]*credentials?[^/]*\.json$", re.I),
    re.compile(r"\.py[co]$", re.I),
    re.compile(r"(^|/)__pycache__(/|$)"),
)
# High-signal secret shapes (Google OAuth access/refresh tokens, Tailscale keys, Hugging Face
# and API keys, private keys). Scanned in every non-binary-looking file of the package.
SECRET_RES = (
    re.compile(rb"ya29\.[0-9A-Za-z_-]{20,}"),
    re.compile(rb"1//[0-9A-Za-z_-]{40,}"),
    re.compile(rb"tskey-[a-z]+-[0-9A-Za-z]{10,}"),
    re.compile(rb"\bhf_[A-Za-z0-9]{30,}"),
    re.compile(rb"\bsk-[A-Za-z0-9_-]{32,}"),
    re.compile(rb"AIza[0-9A-Za-z_-]{35}"),
)
# A whole PEM private key block. Only checked outside site-packages: libraries there carry the
# marker in code and tornado ships a public test key fixture; our own files never should.
PEM_RE = re.compile(rb"-----BEGIN (?:RSA |EC |OPENSSH |DSA )?PRIVATE KEY-----\s*[A-Za-z0-9+/=\s]{80,}")

README = """\
Colab-yoga {version} · MyGo（Windows x64，免安装）

运行 Colab-yoga.exe 就能用，需要的东西都在这个文件夹里。整个文件夹可以搬走，但不要把
Colab-yoga.exe 单独拿出来。

1. 按窗口提示登录 Google 账号。
2. 点「唤醒 G4」租一台机器。分到机器就开始计费，释放才停止。
3. 在左栏选一个模型，点「加载」，好了以后点「打开网页对话」。
4. 用完点「释放」。它会停掉这个账号下所有的 Colab 机器，包括浏览器里开的笔记本。

想让 Claude Code、Codex 等 agent 使用这个模型，点仪表盘上的「接入…」。只用命令行的 agent，
可以把 skills\\colab-yoga 整个文件夹复制到它的技能目录，比如 ~/.claude/skills/。

更新：释放机器，从托盘退出旧版，再用新包覆盖这个文件夹，设置会保留。
卸载：先释放机器，从托盘退出，再删掉这个文件夹。想连设置一起清掉，再删
%LOCALAPPDATA%\\Colab-yoga

----------------------------------------------------------------------

Colab-yoga {version} · MyGo (Windows x64, no installer)

Run Colab-yoga.exe; everything it needs is in this folder. You can move the whole folder, but do
not take Colab-yoga.exe out of it. The interface is in Chinese.

1. Sign in with your Google account.
2. Click 唤醒 G4 to rent a machine. Billing starts when you get it and ends when you release it.
3. Pick a model on the left and click 加载 (load). When it is ready, 打开网页对话 opens the chat.
4. When you are done, click 释放 (release). This stops every Colab machine on the account,
   including notebooks open in your browser.

To use the model from Claude Code, Codex or another agent, click 接入… on the dashboard. An
agent that works from the command line only can use skills\\colab-yoga: copy the whole
folder into its skills directory, such as ~/.claude/skills/.

Update: release the machine, quit the old version from the system tray, and unpack the new zip over
this folder. Your settings are kept.
Uninstall: release the machine, quit from the system tray and delete this folder. To remove the settings too, delete
%LOCALAPPDATA%\\Colab-yoga

使用说明 / Guide: https://github.com/incredible404-rgb/Colab-yoga
许可 / License: Apache License 2.0 (LICENSE, NOTICE)
"""

README_MACOS = """\
Colab-yoga {version} · MyGo（macOS Apple 芯片，免安装）

打开 Colab-yoga.app 就能用，需要的东西都在这个文件夹里。整个文件夹可以搬走，但不要把
Colab-yoga.app 单独拿出来。

如果系统拦着不让打开，在终端里对解压出来的文件夹执行一次：

    xattr -cr Colab-yoga

1. 按窗口提示登录 Google 账号。
2. 点「唤醒 G4」租一台机器。分到机器就开始计费，释放才停止。
3. 在左栏选一个模型，点「加载」，好了以后点「打开网页对话」。
4. 用完点「释放」。它会停掉这个账号下所有的 Colab 机器，包括浏览器里开的笔记本。

想让 Claude Code、Codex 等 agent 使用这个模型，点仪表盘上的「接入…」。只用命令行的 agent，
可以把 skills/colab-yoga 整个文件夹复制到它的技能目录，比如 ~/.claude/skills/。

更新：释放机器，从菜单栏退出旧版，再用新包覆盖这个文件夹，设置会保留。
卸载：先释放机器，从菜单栏退出，再删掉这个文件夹。想连设置一起清掉，再删
~/Library/Application Support/Colab-yoga

----------------------------------------------------------------------

Colab-yoga {version} · MyGo (macOS Apple silicon, no installer)

Open Colab-yoga.app; everything it needs is in this folder. You can move the whole folder, but do
not take Colab-yoga.app out of it. The interface is in Chinese.

If macOS refuses to open it, run this once in a terminal on the unpacked folder:

    xattr -cr Colab-yoga

1. Sign in with your Google account.
2. Click 唤醒 G4 to rent a machine. Billing starts when you get it and ends when you release it.
3. Pick a model on the left and click 加载 (load). When it is ready, 打开网页对话 opens the chat.
4. When you are done, click 释放 (release). This stops every Colab machine on the account,
   including notebooks open in your browser.

To use the model from Claude Code, Codex or another agent, click 接入… on the dashboard. An
agent that works from the command line only can use skills/colab-yoga: copy the whole
folder into its skills directory, such as ~/.claude/skills/.

Update: release the machine, quit the old version from the menu bar, and unpack the new zip over
this folder. Your settings are kept.
Uninstall: release the machine, quit from the menu bar and delete this folder. To remove the settings too, delete
~/Library/Application Support/Colab-yoga

使用说明 / Guide: https://github.com/incredible404-rgb/Colab-yoga
许可 / License: Apache License 2.0 (LICENSE, NOTICE)
"""


def console_version(repo: Path) -> str:
    return json.loads((repo / "console" / "mygo.json").read_text(encoding="utf-8"))["version"]


def forbidden(rel: str) -> str | None:
    low = rel.lower()
    if low.rsplit("/", 1)[-1] in FORBIDDEN_NAMES:
        return "personal/config file"
    for pat in FORBIDDEN_PATTERNS:
        if pat.search(low):
            return "credential-like or compiled file"
    return None


def stage(paths: install.InstallPaths, exe: Path, embed_zip: str | None, version: str) -> Path:
    """Lay out the package in the sandbox install dir and return it."""
    if install.find_pip_python(None) is not None:
        with concurrent.futures.ThreadPoolExecutor(max_workers=2) as pool:
            f_rt = pool.submit(install.ensure_runtime, paths, False, embed_zip)
            f_sp = pool.submit(install.ensure_site_packages, paths, False, capture=True)
            f_rt.result()
            f_sp.result()
    else:
        install.ensure_runtime(paths, False, embed_zip)
        install.ensure_site_packages(paths, False)
    install.layout_install_dir(paths, exe, False, write_bytecode=False)
    target = paths.target_install
    readme_tpl = README_MACOS if sys.platform == "darwin" else README
    readme_nl = "\n" if sys.platform == "darwin" else "\r\n"
    for name, text in (("README.txt", readme_tpl.format(version=version)),):
        with open(target / name, "w", encoding="utf-8", newline=readme_nl) as f:
            f.write(text)
    for name in ("LICENSE", "NOTICE"):
        shutil.copy2(paths.repo / name, target / name)
    skill_src = paths.repo / "skills" / "colab-yoga"
    if not (skill_src / "SKILL.md").is_file():
        raise SystemExit(f"package: {skill_src} has no SKILL.md")
    shutil.copytree(
        skill_src, target / "skills" / "colab-yoga", dirs_exist_ok=True,
        ignore=shutil.ignore_patterns("__pycache__", "*.pyc"),
    )
    return target


def _skip_site_packages_entry(rel_parts: tuple[str, ...], *, is_dir: bool) -> bool:
    """Drop test suites and typing stubs under site-packages/ from the release zip.
    *.dist-info metadata is always preserved (lock checks and keyring entry points rely on it)."""
    if len(rel_parts) < 2 or rel_parts[0] != "site-packages":
        return False
    if any(p.endswith(".dist-info") for p in rel_parts[1:]):
        return False
    name = rel_parts[-1]
    if is_dir:
        return name in ("test", "tests")
    return name.endswith(".pyi") or name == "py.typed"


def zip_tree(src: Path, dest: Path) -> list[str]:
    """Zip src as ROOT_NAME/..., skipping caches, bytecode, and site-packages test/stub files
    while preserving *.dist-info, POSIX symlinks, and executable permissions. Returns the entry names."""
    entries: list[Path] = []
    for root, dirs, files in os.walk(src, followlinks=False):
        root_p = Path(root)
        rel_root = root_p.relative_to(src).parts
        kept_dirs: list[str] = []
        for d in sorted(dirs):
            if d == "__pycache__":
                continue
            if _skip_site_packages_entry((*rel_root, d), is_dir=True):
                continue
            dp = root_p / d
            if dp.is_symlink():
                entries.append(dp)
            else:
                kept_dirs.append(d)
        dirs[:] = kept_dirs
        for fn in sorted(files):
            if fn.endswith((".pyc", ".pyo")):
                continue
            if _skip_site_packages_entry((*rel_root, fn), is_dir=False):
                continue
            entries.append(root_p / fn)
    entries.sort(key=lambda p: p.relative_to(src).as_posix())

    names: list[str] = []
    with zipfile.ZipFile(dest, "w", zipfile.ZIP_DEFLATED, compresslevel=9) as z:
        for p in entries:
            rel = p.relative_to(src).as_posix()
            if re.search(r"(^|/)__pycache__(/|$)", rel) or rel.endswith((".pyc", ".pyo")):
                continue
            arc = f"{ROOT_NAME}/{rel}"
            if p.is_symlink():
                st = os.lstat(p)
                zi = zipfile.ZipInfo(arc, time.localtime(st.st_mtime)[:6])
                zi.create_system = 3  # Unix
                zi.external_attr = (stat.S_IFLNK | 0o777) << 16
                z.writestr(zi, os.readlink(p).encode("utf-8"), compress_type=zipfile.ZIP_STORED)
            else:
                z.write(p, arc)
            names.append(arc)
    return names


def audit(zip_path: Path) -> list[str]:
    """Problems found in the zip: forbidden names, or secret-shaped content."""
    problems: list[str] = []
    with zipfile.ZipFile(zip_path) as z:
        for info in z.infolist():
            if info.is_dir():
                continue
            rel = info.filename.split("/", 1)[1] if "/" in info.filename else info.filename
            why = forbidden(rel)
            if why:
                problems.append(f"{info.filename}: {why}")
                continue
            if info.file_size > 8 * 1024 * 1024:
                continue
            data = z.read(info)
            if b"\0" in data[:4096]:
                continue  # binary
            for pat in SECRET_RES + (() if "/site-packages/" in "/" + rel else (PEM_RE,)):
                if pat.search(data):
                    problems.append(f"{info.filename}: matches secret pattern {pat.pattern[:30]!r}")
                    break
    return problems


def main(argv=None) -> int:
    parser = argparse.ArgumentParser(description="Build the Colab-yoga release zip")
    parser.add_argument("--out", required=True, help="Output directory (outside the repo)")
    parser.add_argument("--exe", default=None, help="Use this Colab-yoga.exe instead of building one")
    parser.add_argument("--embed-zip", default=None, help="Local copy of the pinned CPython embeddable zip")
    args = parser.parse_args(argv)

    repo = Path(__file__).resolve().parent.parent
    out = Path(args.out).resolve()
    if repo == out or repo in out.parents:
        raise SystemExit(f"--out must be outside the repo ({repo})")
    out.mkdir(parents=True, exist_ok=True)
    version = console_version(repo)

    with tempfile.TemporaryDirectory(prefix="colab-yoga-pkg-") as tmp:
        paths = install.InstallPaths(tmp, cache_dir=out / ".cache")
        if args.exe:
            exe = Path(args.exe).resolve()
        else:
            exe = install.build_console(paths, False)
        if not exe or not install.app_binary_exists(exe):
            want = "Colab-yoga.app" if sys.platform == "darwin" else "Colab-yoga.exe"
            raise SystemExit(f"no {want} to package (Go missing? pass --exe)")
        staged = stage(paths, exe, args.embed_zip, version)
        plat_tag = f"darwin-{platform.machine()}" if sys.platform == "darwin" else "windows-amd64"
        zip_path = out / f"Colab-yoga-{version}-{EDITION}-{plat_tag}.zip"
        if zip_path.exists():
            zip_path.unlink()
        names = zip_tree(staged, zip_path)

    problems = audit(zip_path)
    if problems:
        zip_path.unlink()
        print("package: audit FAILED, zip removed:")
        for p in problems:
            print("  " + p)
        return 1
    digest = install.sha256_of(zip_path)
    with open(out / (zip_path.name + ".sha256"), "w", encoding="ascii", newline="\n") as f:  # LF, so `sha256sum -c` works on every OS
        f.write(f"{digest} *{zip_path.name}\n")
    print(f"package: {zip_path} ({zip_path.stat().st_size / (1024 * 1024):.1f} MB, {len(names)} files)")
    print(f"package: sha256 {digest}")
    print("package: audit OK (no runners/settings/keeper/token/credential files, no .pyc, no secret patterns)")
    return 0


if __name__ == "__main__":
    sys.exit(main())
