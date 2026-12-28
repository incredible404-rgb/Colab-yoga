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
Colab-yoga {version} · MyGo (Windows x64, no installer)

Run Colab-yoga.exe. Everything it needs is in this folder: the exe, runtime\\ (Python),
site-packages\\, bridge\\ and server\\. Move or copy the whole folder anywhere; do not
move the exe out of it.

- Settings and state are kept in %LOCALAPPDATA%\\Colab-yoga (not in this folder).
- First time: the window opens on a sign-in page; sign in with your Google account there.
- Test before renting a GPU. Connect an agent to http://127.0.0.1:3427/mcp (Streamable HTTP),
  keep the app in the tray, and ask it to list models. Magpie and Tailscale are optional;
  Connect also sets up the bundled Magpie plugin in plugins\\magpie-colab-yoga\\.
- Billing starts when you get a machine. Load a model, then open chat or use
  http://127.0.0.1:3427/v1 with model colab and a placeholder key. Release stops all
  runtimes on the account. Check for zero assignments afterwards.
- For an AI agent (Claude Code, Codex, ...): copy skills\\colab-yoga\\ (the whole folder) into
  the agent's skills directory, e.g. ~/.claude/skills/ or ~/.agents/skills/. It tells the
  agent how to bind, wake, check and release, and references\\api.md has the server API.
- Delete the folder to uninstall; delete %LOCALAPPDATA%\\Colab-yoga to forget settings.

Colab-yoga {version} · MyGo（Windows x64，免安装）

运行 Colab-yoga.exe 即可，所需的 Python 运行时、依赖、bridge 和 server 都在这个文件夹里。
整个文件夹可以放到任何位置，但不要把 exe 单独拿出去。

- 设置和状态保存在 %LOCALAPPDATA%\\Colab-yoga，不在这个文件夹里。
- 第一次使用：窗口打开就是登录页，在那里用 Google 账号登录。
- 不开 GPU 也能验证接入。保留托盘，按仪表盘「接入…」把 agent 接到
  http://127.0.0.1:3427/mcp（Streamable HTTP），让它列出模型。无需 Magpie 或 Tailscale；
  装了 Magpie 的话，「接入…」也能一键装上自带的动态插件 plugins\\magpie-colab-yoga\\。
- 分到机器就计费。加载模型后打开网页对话，或用 http://127.0.0.1:3427/v1，
  模型名填 colab，密钥填占位值。释放会停掉账号下所有实例，完成后请核对实例数为零。
- 给 AI agent（Claude Code、Codex 等）用：把 skills\\colab-yoga\\ 整个文件夹复制到 agent 的
  技能目录（如 ~/.claude/skills/ 或 ~/.agents/skills/）。技能讲清绑定、唤醒、查看、释放怎么做，
  references\\api.md 是服务端接口说明。
- 卸载：删除这个文件夹；想连设置一起清掉，再删 %LOCALAPPDATA%\\Colab-yoga。

Source and docs / 源码与文档: https://github.com/incredible404-rgb/Colab-yoga
License / 许可: Apache License 2.0 (LICENSE, NOTICE)
"""

README_MACOS = """\
Colab-yoga {version} · MyGo (macOS Apple Silicon arm64, no installer)

Open Colab-yoga.app. Everything it needs is in this folder: Colab-yoga.app, runtime/ (Python),
site-packages/, bridge/ and server/. Move or copy the whole folder anywhere; do not move
Colab-yoga.app out of this folder on its own.

- If macOS Gatekeeper blocks a browser-downloaded zip ("unidentified developer"), run:
    xattr -cr Colab-yoga
  on this unpacked folder, then open Colab-yoga.app again.
- Settings and state are kept in ~/Library/Application Support/Colab-yoga (not in this folder).
- First time: the window opens on a sign-in page; sign in with your Google account there.
- Test before renting a GPU. Connect an agent to http://127.0.0.1:3427/mcp (Streamable HTTP),
  keep the app in the menu bar, and ask it to list models. Magpie and Tailscale are optional;
  Connect also sets up the bundled Magpie plugin in plugins/magpie-colab-yoga/.
- Billing starts when you get a machine. Load a model, then open chat or use
  http://127.0.0.1:3427/v1 with model colab and a placeholder key. Release stops all
  runtimes on the account. Check for zero assignments afterwards.
- For an AI agent (Claude Code, Codex, ...): copy skills/colab-yoga/ (the whole folder) into
  the agent's skills directory, e.g. ~/.claude/skills/ or ~/.agents/skills/.
- Delete the folder to uninstall; delete ~/Library/Application Support/Colab-yoga to forget settings.

Colab-yoga {version} · MyGo（macOS Apple Silicon arm64，免安装）

双击打开 Colab-yoga.app 即可，所需的 Python 运行时、依赖、bridge 和 server 都在这个文件夹里。
整个文件夹可以放到任何位置，但不要把 Colab-yoga.app 单独拖出这个文件夹。

- 若从浏览器下载后首次打开被 macOS Gatekeeper 拦截，在终端对解压出的文件夹执行一次：
    xattr -cr Colab-yoga
  再双击打开 Colab-yoga.app 即可。
- 设置和状态保存在 ~/Library/Application Support/Colab-yoga，不在这个文件夹里。
- 第一次使用：窗口打开就是登录页，在那里用 Google 账号登录。
- 不开 GPU 也能验证接入。保留菜单栏里的程序，按仪表盘「接入…」把 agent 接到
  http://127.0.0.1:3427/mcp（Streamable HTTP），让它列出模型。无需 Magpie 或 Tailscale；
  装了 Magpie 的话，「接入…」也能一键装上自带的动态插件 plugins/magpie-colab-yoga/。
- 分到机器就计费。加载模型后打开网页对话，或用 http://127.0.0.1:3427/v1，
  模型名填 colab，密钥填占位值。释放会停掉账号下所有实例，完成后请核对实例数为零。
- 给 AI agent（Claude Code、Codex 等）用：把 skills/colab-yoga/ 整个文件夹复制到 agent 的
  技能目录（如 ~/.claude/skills/ 或 ~/.agents/skills/）。
- 卸载：删除这个文件夹；想连设置一起清掉，再删 ~/Library/Application Support/Colab-yoga。

Source and docs / 源码与文档: https://github.com/incredible404-rgb/Colab-yoga
License / 许可: Apache License 2.0 (LICENSE, NOTICE)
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
