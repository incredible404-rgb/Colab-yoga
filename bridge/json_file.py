"""Writing a JSON file that other processes read, and may write, at any moment."""
from __future__ import annotations

import contextlib
import json
import os
import threading
import time


def replace(path: str, data, sync: bool = False, **dump) -> None:
    """Put data in path's place in one step. sync: and on the disk before anyone sees it. The
    temporary name is this thread's own. On Windows a file somebody has open cannot be replaced for
    that moment, so that is tried again."""
    tmp = f"{path}.{os.getpid()}.{threading.get_ident()}.tmp"
    try:
        with open(tmp, "w", encoding="utf-8") as f:
            json.dump(data, f, ensure_ascii=False, allow_nan=False, **dump)
            if sync:
                f.flush()
                os.fsync(f.fileno())
        _put(tmp, path)
    except BaseException:
        with contextlib.suppress(OSError):
            os.remove(tmp)
        raise


def _put(tmp: str, path: str) -> None:
    for _ in range(5):
        try:
            return os.replace(tmp, path)
        except PermissionError:
            time.sleep(0.05)
    os.replace(tmp, path)
