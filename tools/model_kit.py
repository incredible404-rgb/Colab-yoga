#!/usr/bin/env python3
"""The part of colab-gpu-llm-service an install carries, so that its models are there from the
first start: what registers a model and writes its boot script. All of it runs on the bundled
Python. tools/model_kit.json pins the commit and every file's SHA-256.

Two more of its files are part of the bridge itself, and so are kept in bridge/ here: how to talk to the Google
account and to google-colab-cli is written once, there. Change them there; --pin brings them over.

  python tools/model_kit.py --pin <clone> [<commit>]   # move the pin to a commit of a clone
"""
from __future__ import annotations

import hashlib
import json
import os
import subprocess
import sys
import urllib.request
from pathlib import Path

LOCK = Path(__file__).with_name("model_kit.json")
REPOSITORY = "incredible404-rgb/colab-gpu-llm-service"
FILES = (
    "LICENSE", "scripts/add_model.py", "scripts/archived_models.py", "scripts/colab_kernel.py",
    "scripts/colab_sync.py", "scripts/gguf_remote.py", "scripts/local_mcp.mjs", "scripts/local_mcp.py",
    "scripts/secrets_config.py", "scripts/stdio_utf8.py", "scripts/webui_console.py",
)
BRIDGE_FILES = ("scripts/colab_account.py", "scripts/lazy_import.py")
BRIDGE = Path(__file__).resolve().parents[1] / "bridge"
STAMP = "KIT"  # holds the commit, for the bridge to see that the list was made by another


def _sha(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def _from_clone(clone: Path, commit: str, name: str) -> bytes:
    return subprocess.run(["git", "-C", str(clone), "show", f"{commit}:{name}"], check=True, capture_output=True).stdout


def pin(clone: Path, commit: str = "HEAD") -> None:
    commit = subprocess.run(["git", "-C", str(clone), "rev-parse", commit], check=True, capture_output=True,
                            text=True).stdout.strip()
    files = {name: _sha(_from_clone(clone, commit, name)) for name in FILES}
    shared = {}
    for name in BRIDGE_FILES:
        data = _from_clone(clone, commit, name)
        (BRIDGE / Path(name).name).write_bytes(data)
        shared[name] = _sha(data)
    LOCK.write_text(json.dumps({"repository": REPOSITORY, "commit": commit, "files": files, "bridge": shared}, indent=2) + "\n",
                    encoding="utf-8", newline="\n")
    print(f"model kit: pinned {commit}")


def ready(dest: Path, lock: dict) -> bool:
    try:
        return ((dest / STAMP).read_text(encoding="ascii").strip() == lock["commit"]
                and all(_sha((dest / name).read_bytes()) == want for name, want in lock["files"].items()))
    except OSError:
        return False


def ensure(dest: Path, cache: Path) -> bool:
    """Make dest the pinned kit; True when it had to change. The files come from the cache, from
    $COLAB_YOGA_MODEL_KIT (a clone that has the commit), or from GitHub, and are the pinned ones
    wherever they come from."""
    lock = json.loads(LOCK.read_text(encoding="utf-8"))
    if ready(dest, lock):
        return False
    clone = os.environ.get("COLAB_YOGA_MODEL_KIT")
    store = cache / f"model-kit-{lock['commit'][:12]}"
    for name, want in lock["files"].items():
        kept = store / name
        data = kept.read_bytes() if kept.is_file() else b""
        if _sha(data) != want:
            if clone:
                data = _from_clone(Path(clone), lock["commit"], name)
            else:
                url = f"https://raw.githubusercontent.com/{lock['repository']}/{lock['commit']}/{name}"
                with urllib.request.urlopen(url, timeout=60) as answer:
                    data = answer.read()
            if _sha(data) != want:
                raise RuntimeError(f"model kit: {name} is not the pinned file (SHA-256 {_sha(data)})")
            kept.parent.mkdir(parents=True, exist_ok=True)
            kept.write_bytes(data)
        target = dest / name
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_bytes(data)
    (dest / STAMP).write_text(lock["commit"] + "\n", encoding="ascii", newline="\n")
    print(f"model kit: {lock['commit'][:12]} in {dest}")
    return True


if __name__ == "__main__":
    if len(sys.argv) not in (3, 4) or sys.argv[1] != "--pin":
        raise SystemExit(__doc__)
    pin(Path(sys.argv[2]), *sys.argv[3:])
