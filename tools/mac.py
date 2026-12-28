#!/usr/bin/env python3
"""The macOS half of the checks and of a release, on a Mac reached over ssh.

GitHub's hosted Macs are not to be had for hours at a time, so no workflow waits for one. The Mac is
the maintainer's own: read a stranger's pull request before you run it there. It is no self-hosted
runner on purpose, since in a public repository anybody's pull request could then run code on it.

  python tools/mac.py check [<commit>]     # HEAD by default; it has to be pushed
  python tools/mac.py package v1.2.3-nsh.1       # build that tag's zip and attach it to its draft release

`check` leaves its result on the commit, as the status "mac". The Mac is the ssh host named by
--host or $COLAB_YOGA_MAC ("mac" by default); it needs git and python3. What it downloads is kept
in ~/Library/Caches/colab-yoga-mac there. --repo and --run check another repository the same way.
"""
from __future__ import annotations

import argparse
import hashlib
import json
import os
import re
import shlex
import subprocess
import sys
import tempfile
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
REPO = "incredible404-rgb/Colab-yoga"
CHECK = 'python3 tools/install.py --root "$KEEP/root" --check'

# Sets up $WORK, a fresh checkout of the commit that goes when the script ends, and $KEEP, what stays.
PRELUDE = """set -euo pipefail
export PATH="/opt/homebrew/bin:/usr/local/bin:$PATH"
KEEP="$HOME/Library/Caches/colab-yoga-mac/{slug}"
mkdir -p "$KEEP"
[ -d "$KEEP/repo.git" ] || git clone -q --bare {url} "$KEEP/repo.git"
git -C "$KEEP/repo.git" fetch -q --force {url} '+refs/heads/*:refs/heads/*' '+refs/tags/*:refs/tags/*' '+refs/pull/*/head:refs/pull/*'
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
git clone -q --no-checkout "$KEEP/repo.git" "$WORK/src"
cd "$WORK/src"
git checkout -q --detach {commit}
"""


def out(*cmd: str, cwd: Path = ROOT) -> str:
    return subprocess.run(cmd, cwd=cwd, check=True, capture_output=True, encoding="utf-8").stdout.strip()


def script(repo: str, commit: str, body: str) -> str:
    return PRELUDE.format(slug=repo.replace("/", "-"), url=shlex.quote(f"https://github.com/{repo}.git"),
                          commit=shlex.quote(commit)) + body + "\n"


def on_mac(host: str, text: str) -> int:
    """Run text in bash on the Mac, its output shown here. 255 is ssh's own failure."""
    return subprocess.run(["ssh", "-o", "ConnectTimeout=15", "-o", "BatchMode=yes", host, "bash -s"],
                          input=text.encode("utf-8")).returncode


def say(repo: str, commit: str, state: str, text: str) -> None:
    out("gh", "api", f"repos/{repo}/statuses/{commit}", "-f", f"state={state}", "-f", "context=mac",
        "-f", f"description={text}")


def full_commit(repo: str, name: str) -> str:
    """The pushed commit that name stands for: what the Mac fetches is GitHub's, not this clone's."""
    if repo == REPO:
        name = out("git", "rev-parse", f"{name}^{{commit}}")
    try:
        return json.loads(out("gh", "api", f"repos/{repo}/commits/{name}"))["sha"]
    except subprocess.CalledProcessError as e:
        raise SystemExit(f"mac: {name[:12]} is not on GitHub; push it first ({e.stderr.strip()[:200]})") from None


def check(host: str, repo: str, name: str, run: str) -> int:
    commit = full_commit(repo, name)
    say(repo, commit, "pending", "running on a Mac")
    start = time.monotonic()
    try:
        code = on_mac(host, script(repo, commit, run))
    except BaseException:
        say(repo, commit, "error", "stopped before it was done")
        raise
    took = f"{time.monotonic() - start:.0f} s"
    if code == 255:
        say(repo, commit, "error", "the Mac could not be reached")
        print("mac: the Mac could not be reached", file=sys.stderr)
    else:
        say(repo, commit, "success" if code == 0 else "failure", f"{'passed' if code == 0 else 'failed'} in {took}")
        print(f"mac: {commit[:12]} {'passed' if code == 0 else 'FAILED'} in {took}")
    return code


def package(host: str, tag: str, keep: Path | None) -> int:
    if not re.fullmatch(r"v\d+\.\d+\.\d+-nsh\.\d+", tag):
        raise SystemExit(f"mac: {tag} is not a tag like v1.2.3-nsh.1")
    if keep is None:  # what is published has been downloaded and checked by others: it does not change
        release = json.loads(out("gh", "release", "view", tag, "-R", REPO, "--json", "isDraft"))
        if not release["isDraft"]:
            raise SystemExit(f"mac: {tag} is published already; its files are not replaced")
    commit = json.loads(out("gh", "api", f"repos/{REPO}/commits/{tag}"))["sha"]
    code = on_mac(host, script(REPO, commit, f"""
test "v$(python3 -c "import json; print(json.load(open('console/nsh.json'))['version'])")" = {tag}
rm -rf "$KEEP/out" && mkdir "$KEEP/out"
python3 tools/package.py --out "$WORK/out"
cp "$WORK"/out/*.zip "$WORK"/out/*.zip.sha256 "$KEEP/out/"
"""))
    if code:
        print("mac: no package was built", file=sys.stderr)
        return code
    name = f"Colab-yoga-{tag[1:]}-darwin-arm64.zip"
    with tempfile.TemporaryDirectory() as tmp:
        dest = keep or Path(tmp)
        dest.mkdir(parents=True, exist_ok=True)
        kept = f"Library/Caches/colab-yoga-mac/{REPO.replace('/', '-')}/out"
        for f in (name, name + ".sha256"):
            subprocess.run(["scp", "-q", f"{host}:{kept}/{f}", f], cwd=dest, check=True)
        want = (dest / (name + ".sha256")).read_text("utf-8").split()[0]
        if hashlib.sha256((dest / name).read_bytes()).hexdigest() != want:
            raise SystemExit(f"mac: {name} arrived damaged")
        if keep is None:
            out("gh", "release", "upload", tag, "-R", REPO, "--clobber", str(dest / name), str(dest / (name + ".sha256")))
    print(f"mac: {name} {want} of {commit[:12]} {'attached to the draft of ' + tag if keep is None else 'in ' + str(keep)}")
    return 0


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--host", default=os.environ.get("COLAB_YOGA_MAC") or "mac")
    sub = ap.add_subparsers(dest="what", required=True)
    c = sub.add_parser("check")
    c.add_argument("commit", nargs="?", default="HEAD")
    c.add_argument("--repo", default=REPO)
    c.add_argument("--run", default=CHECK, help="what to run in the checkout")
    p = sub.add_parser("package")
    p.add_argument("tag")
    p.add_argument("--out", type=Path, help="keep the zip in this directory and attach it nowhere")
    a = ap.parse_args()
    if a.what == "check":
        return check(a.host, a.repo, a.commit, a.run)
    return package(a.host, a.tag, a.out)


if __name__ == "__main__":
    raise SystemExit(main())
