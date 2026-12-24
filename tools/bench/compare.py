"""python tools/bench/compare.py before.json after.json: a Markdown table of the two."""

import json
import sys
from pathlib import Path


def main():
    before, after = (json.loads(Path(p).read_text(encoding="utf-8")) for p in sys.argv[1:3])
    old = {r["name"]: r for r in before["results"]}
    print(f"{before['part']}: {before['commit']} → {after['commit']}  ({after['machine']})\n")
    print("| | before | after | times less |\n|---|---:|---:|---:|")
    for r in after["results"]:
        b = old.get(r["name"])
        if b is None:
            print(f"| {r['name']} | | {r['median']:.3g} {r['unit']} | |")
            continue
        ratio = f"{b['median'] / r['median']:.1f}×" if r["median"] else "∞"
        print(f"| {r['name']} | {b['median']:.3g} {b['unit']} | {r['median']:.3g} {r['unit']} | {ratio} |")


if __name__ == "__main__":
    sys.stdout.reconfigure(encoding="utf-8")
    main()
