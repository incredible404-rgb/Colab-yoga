"""How long a machine is kept, and when to remind its owner that it still bills.

The owner's choice belongs to one machine (its endpoint) and ends with it. Three modes:

  idle   release after `minutes` without use; what every new machine starts with
  until  keep it up to the time `until`, then release
  hold   keep it until the owner releases it; `cap_cu` is a line to be reminded at, never a release

Nothing here talks to Colab: the bridge reads the choice from keep.json, asks decide() what to do and
due() what to say. A choice that cannot be read is no reason to give a machine back, so decide()
answers "beat" for it.
"""
from __future__ import annotations

import json
import math
import os
import time

IDLE_MINUTES = (15, 30, 60)
DEFAULT_MINUTES = 30
MAX_AHEAD_S = 7 * 24 * 3600  # an `until` further away than this is a mistake
SERVER_GRACE_S = 20 * 60  # idle mode only: without the server nobody can tell whether it is used

UNUSED_HOURS = (1, 2, 4, 8, 16, 32)
CAP_STEP_CU = 50.0  # after the line, a reminder every so many more
LIFE_HOURS = (11, 23)  # Colab ends runtimes at about 12 h, on Pro+ at 24
SILENT_BEAT_S = 10 * 60
KEEP_ITEMS = 20


# ─── keep.json: {"machines": {endpoint: choice}, "next": choice or null} ─────────────────────

def load(path: str) -> dict:
    """The file's content; empty when there is none. Raises ValueError when it cannot be read."""
    try:
        with open(path, "r", encoding="utf-8") as f:
            data = json.load(f)
    except FileNotFoundError:
        return {"machines": {}, "next": None}
    except OSError as e:
        raise ValueError(f"keep.json: {type(e).__name__}") from e
    if not isinstance(data, dict) or not isinstance(data.get("machines"), dict):
        raise ValueError("keep.json: not in the expected form")
    return {"machines": data["machines"], "next": data.get("next")}


def save(path: str, data: dict) -> None:
    tmp = f"{path}.{os.getpid()}.tmp"
    with open(tmp, "w", encoding="utf-8") as f:
        json.dump(data, f, ensure_ascii=False, indent=1)
    os.replace(tmp, path)


def choice(mode: str, now: float, minutes: int | None = None, until: float | None = None,
           cap_cu: float | None = None) -> dict:
    """A checked choice; ValueError says what is wrong with it, in the owner's language."""
    if mode == "idle":
        minutes = DEFAULT_MINUTES if minutes is None else minutes
        if minutes not in IDLE_MINUTES:
            raise ValueError("闲置时间只能是 15、30 或 60 分钟")
        return {"mode": "idle", "minutes": minutes, "set_at": now}
    if mode == "until":
        if until is None or not math.isfinite(until) or not now + 60 < until <= now + MAX_AHEAD_S:
            raise ValueError("要留到的时间得在一分钟以后、七天以内")
        return {"mode": "until", "until": float(until), "set_at": now}
    if mode == "hold":
        if cap_cu is not None and not (math.isfinite(cap_cu) and 0 < cap_cu <= 100_000):
            raise ValueError("提醒线要填大于 0 的算力单元数")
        return {"mode": "hold", "cap_cu": cap_cu, "set_at": now}
    raise ValueError(f"没有这种保留方式：{mode}")


def valid(c) -> bool:
    """Whether a stored choice says something decide() can act on."""
    def number(v):
        return isinstance(v, (int, float)) and not isinstance(v, bool)
    if not isinstance(c, dict):
        return False
    return (c.get("mode") == "hold" or (c.get("mode") == "until" and number(c.get("until")))
            or (c.get("mode") == "idle" and c.get("minutes") in IDLE_MINUTES))


def of(data: dict, endpoint: str) -> dict | None:
    c = data["machines"].get(endpoint)
    return c if valid(c) else None


def adopted(vm_minutes, now: float) -> dict | None:
    """The choice behind what a machine from before this file says of itself: its automatic release was
    turned off, or set to so many minutes. None when it does not say."""
    if isinstance(vm_minutes, bool) or not isinstance(vm_minutes, (int, float)):
        return None
    if vm_minutes <= 0:
        return {"mode": "hold", "cap_cu": None, "set_at": now}
    return {"mode": "idle", "minutes": min(IDLE_MINUTES, key=lambda m: (abs(m - vm_minutes), -m)), "set_at": now}


def vm_minutes(c: dict) -> int:
    """What the machine's own idle watchdog is to be set to: only idle mode lets it release."""
    return c["minutes"] if c["mode"] == "idle" else 0


def decide(now: float, c: dict | None, vm: dict | None, last_server_ok: float) -> str:
    """'beat' | 'release' | 'stop' (let Colab take it back: nobody can tell whether it is used)."""
    if c is None or c["mode"] == "hold":
        return "beat"
    if c["mode"] == "until":
        return "release" if now >= c["until"] else "beat"
    if vm and vm.get("app_alive") and vm.get("idle_remaining") is not None:
        # A server just restarted counts by its own default until it is told better.
        told = vm.get("idle_timeout") == c["minutes"]
        return "release" if told and vm["idle_remaining"] <= 0 else "beat"
    return "stop" if now - last_server_ok > SERVER_GRACE_S else "beat"


# ─── Reminders ───────────────────────────────────────────────────────────────────────────────

def _cu(v: float) -> str:
    return f"{v:.0f} CU" if v >= 10 else f"{v:.1f} CU"


def _span(hours: float) -> str:
    return f"{hours * 60:.0f} 分钟" if hours < 1 else f"{hours:.0f} 小时"


def due(now: float, c: dict | None, facts: dict, sent: dict) -> list[dict]:
    """The reminders to give now, each {"key", "kind", "title", "body"}; `sent` holds the keys already given.

    facts: spent (CU charged to this machine), since (when it began), last_active, last_beat (times), rate
    (CU per hour); any may be missing. Of one kind only the latest is given: a PC that slept through three
    of them wakes to one."""
    out = []
    spent, since, rate = facts.get("spent"), facts.get("since"), facts.get("rate") or 0

    def add(kind: str, key: str, title: str, body: str) -> None:
        if key not in sent:
            out.append({"key": key, "kind": kind, "title": title, "body": body})

    cost = f"已花 {_cu(spent)}" + (f"，每小时约 {_cu(rate)}" if rate else "") if spent is not None else "仍在计费"
    if c and c["mode"] == "until":
        left = c["until"] - now
        step = next((m for m in (10, 30) if 0 < left <= m * 60), None)
        if step:
            add("until", f"until:{c['until']:.0f}:{step}", f"GPU 将在约 {max(1, round(left / 60))} 分钟后释放",
                "这是你设的时间。还要用就打开 Colab-yoga，改成更晚或「一直留着」。")
    if c and c["mode"] == "hold" and c.get("cap_cu") and spent is not None:
        used = spent - (c.get("spent_before") or 0)
        if used >= c["cap_cu"]:
            step = int((used - c["cap_cu"]) // CAP_STEP_CU)
            add("cap", f"cap:{c['set_at']:.0f}:{step}", f"已超过你设的 {_cu(c['cap_cu'])} 提醒线",
                f"这台 GPU {cost}。它不会自动释放，不用了请打开 Colab-yoga 点「释放」。")
    if c and c["mode"] != "idle" and facts.get("last_active"):
        idle = (now - facts["last_active"]) / 3600
        step = max((h for h in UNUSED_HOURS if idle >= h), default=None)
        if step:
            add("unused", f"unused:{facts['last_active']:.0f}:{step}", f"GPU 已经 {_span(step)}没人用了",
                f"{cost}。还要留着就不用管；不用了请打开 Colab-yoga 点「释放」。")
    if since:
        step = max((h for h in LIFE_HOURS if now - since >= h * 3600), default=None)
        if step:
            add("life", f"life:{step}", f"这台 GPU 已经运行 {step} 小时",
                f"Colab 一般在 {step + 1} 小时左右收回机器，保活也留不住。要紧的东西请现在存出来。")
    if facts.get("last_beat") and now - facts["last_beat"] > SILENT_BEAT_S:
        add("silent", f"silent:{facts['last_beat']:.0f}", "保活心跳断了 10 分钟",
            "这台电脑连不上 Colab。再断十来分钟，机器可能被收回；请检查网络。")
    return out


def ended(reason: str) -> dict | None:
    """What to say of a machine that is gone. None when its owner released it."""
    said = {
        "until_release": ("已按你设的时间释放 GPU", "计费已停止。"),
        "idle_release": ("GPU 闲置到时间，已自动释放", "计费已停止。"),
        "no_assignment": ("GPU 不在了", "它被 Colab 收回，或在别处释放了，计费已停止。还要用就打开 Colab-yoga 重新抢。"),
    }.get(reason)
    return {"key": f"ended:{reason}", "kind": "ended", "title": said[0], "body": said[1]} if said else None


# reminders.json, written by the keeper and read by the console:
# {"endpoint", "sent": {key: time}, "last_active", "seq", "items": [{"id", "at", "endpoint", "kind", "title", "body"}]}

def reminders_load(path: str) -> dict:
    """Bookkeeping: a file that cannot be read starts over, at worst repeating a reminder."""
    try:
        with open(path, "r", encoding="utf-8") as f:
            data = json.load(f)
        if isinstance(data, dict) and isinstance(data.get("sent"), dict) and isinstance(data.get("items"), list):
            return data
    except (OSError, ValueError):
        pass
    return {"endpoint": "", "sent": {}, "last_active": 0, "seq": int(time.time()), "items": []}


def record(book: dict, endpoint: str, found: list[dict], now: float) -> None:
    """Fold reminders into the book under numbers that only grow."""
    for r in found:
        book["seq"] = int(book.get("seq") or 0) + 1
        book["sent"][r["key"]] = now
        book["items"].append({"id": book["seq"], "at": now, "endpoint": endpoint, "kind": r["kind"],
                              "title": r["title"], "body": r["body"]})
    book["items"] = book["items"][-KEEP_ITEMS:]
