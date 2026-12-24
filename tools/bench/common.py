"""What every benchmark here shares: one lock, one result format.

Each `tools/bench/<part>.py` measures one part offline, with made-up data, and prints a table;
`--out FILE` also writes the results as JSON, which `compare.py` puts side by side.
"""

import argparse
import contextlib
import json
import os
import platform
import statistics
import subprocess
import sys
import tempfile
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]


@contextlib.contextmanager
def alone(timeout=1800):
    """Only one benchmark at a time on this machine, whichever checkout it runs from."""
    path = Path(tempfile.gettempdir()) / "colab-yoga-bench.lock"
    with open(path, "a+b") as f:
        end = time.monotonic() + timeout
        while True:
            try:
                f.seek(0)
                if os.name == "nt":
                    import msvcrt
                    msvcrt.locking(f.fileno(), msvcrt.LK_NBLCK, 1)
                else:
                    import fcntl
                    fcntl.flock(f, fcntl.LOCK_EX | fcntl.LOCK_NB)
                break
            except OSError:
                if time.monotonic() > end:
                    raise TimeoutError(f"another benchmark has held {path} for {timeout} s")
                time.sleep(0.5)
        try:
            yield
        finally:
            if os.name == "nt":
                f.seek(0)
                msvcrt.locking(f.fileno(), msvcrt.LK_UNLCK, 1)


def result(name, values, unit="ms", note=""):
    """One measured thing: its median, 95th percentile and spread over the runs."""
    vs = sorted(values)
    return {
        "name": name, "unit": unit, "n": len(vs),
        "median": statistics.median(vs), "p95": vs[min(len(vs) - 1, round(0.95 * (len(vs) - 1)))],
        "min": vs[0], "max": vs[-1], "note": note,
    }


def timed(name, fn, n=15, warmup=1, note=""):
    """fn's wall time in ms over n runs, after warmup runs that are not counted."""
    values = []
    for i in range(warmup + n):
        t = time.perf_counter()
        fn()
        if i >= warmup:
            values.append((time.perf_counter() - t) * 1000)
    return result(name, values, note=note)


def machine():
    cpu = platform.processor() or platform.machine()
    return f"{platform.system()} {platform.release()}, {cpu}, {os.cpu_count()} threads, Python {platform.python_version()}"


def commit():
    out = subprocess.run(["git", "rev-parse", "--short", "HEAD"], cwd=ROOT, capture_output=True, text=True)
    return out.stdout.strip()


def main(part, measure, add_args=None):
    """Run measure(args) -> [result, …] alone, print it and write it where --out says."""
    ap = argparse.ArgumentParser(description=f"Benchmark: {part}")
    ap.add_argument("--out", type=Path, help="write the results here as JSON")
    if add_args:
        add_args(ap)
    args = ap.parse_args()
    if hasattr(sys.stdout, "reconfigure"):
        sys.stdout.reconfigure(encoding="utf-8")
    with alone():
        results = measure(args)
    print(f"{part} @ {commit()} · {machine()}")
    for r in results:
        print(f"  {r['name']:<44} {r['median']:>12.3f} {r['unit']:<6} p95 {r['p95']:>12.3f}  n={r['n']}  {r['note']}")
    if args.out:
        doc = {"part": part, "commit": commit(), "machine": machine(), "results": results}
        args.out.write_text(json.dumps(doc, ensure_ascii=False, indent=1), encoding="utf-8")
