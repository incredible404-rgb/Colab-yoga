"""Which of the account's compute units expire first.

Colab reports one balance and says units expire 90 days after they arrive; it lists neither the
arrivals nor their dates. So they are kept here from the balance as read: a rise is a lot that
arrived since the reading before, a drop comes off the lot that expires first. That order is an
assumption (Colab documents none), and so is a lot's size when units were used between the two
readings. The lots always add up to the balance, so a missed or repeated reading corrects itself.

A lot: `left` of `amount` CU, arrived between `after` and `seen` (Unix times), gone by `expires`.
`after` 0 is a lot nobody saw arrive: `expires` is then the latest it can be, otherwise the earliest.
`last` and `next` are the readings on either side of `expires` (`next` 0 until there is one).
"""
from __future__ import annotations

import datetime
import hashlib
import json
import math
import os

LIFE_S = 90 * 24 * 3600.0
MIN_RISE = 1.0  # a smaller rise is a correction of the newest lot, not an arrival
# A lot past the last moment it can live is over even if no drop showed it go. The grace is for
# Colab taking it away late.
LAPSE_GRACE_S = 2 * 24 * 3600.0
AWAY_S = 24 * 3600.0  # readings further apart than this can hide an expiry behind an arrival
OUT_OF_ORDER_S = 600.0  # a reading this little older than the last one was overtaken by it
_EPS = 1e-6


def _lot(amount: float, left: float, after: float, seen: float) -> dict:
    return {"amount": amount, "left": left, "after": after, "seen": seen, "expires": (after or seen) + LIFE_S,
            "last": seen, "next": 0.0}


def _add(lot: dict, more: float) -> None:
    lot["left"] += more
    lot["amount"] = max(lot["amount"], lot["left"])


def _order(lot: dict):
    return lot["expires"], lot["after"]


def observe(book: dict | None, now: float, balance: float) -> dict:
    """Fold one reading of the balance into an account's book and return the new one."""
    balance = max(0.0, balance)
    if not book:
        return {"checked_ts": now, "lots": [_lot(balance, balance, 0.0, now)] if balance > _EPS else []}
    if 0 < book["checked_ts"] - now < OUT_OF_ORDER_S:
        return book
    lots, over = [], []
    for x in sorted((dict(x) for x in book["lots"]), key=_order):
        if now < x["expires"]:
            x["last"] = now
        elif not x["next"]:
            x["next"] = now
        (lots if x["seen"] + LIFE_S + LAPSE_GRACE_S > now else over).append(x)
    change = balance - sum(x["left"] for x in lots)
    if over and change > _EPS:
        # The units of a lot that is over are still in the balance, so they came later than it did:
        # with a newer lot, whose arrival looked smaller for the use around it, or, when nobody was
        # looking as this one went, in an arrival of their own.
        x, still = over[-1], min(change, sum(x["left"] for x in over))
        if lots and x["next"] - x["last"] <= AWAY_S:
            _add(lots[0], still)
        else:
            lots.append(_lot(still, still, x["last"], x["next"]))
        change -= still
    if change > MIN_RISE or (change > _EPS and not lots):
        lots.append(_lot(change, change, min(book["checked_ts"], now), now))
    elif change > 0 and lots:
        _add(max(lots, key=lambda x: x["seen"]), change)
    else:
        for x in lots:
            took = min(x["left"], -change)
            x["left"] -= took
            change += took
    return {"checked_ts": now, "lots": sorted((x for x in lots if x["left"] > _EPS), key=_order)}


def told(now: float, balance: float, arrivals: list) -> dict:
    """The book when its owner says what arrived: (time, CU) for every arrival since the oldest one
    named. The balance is what is left of the newest ones; more than they hold came before them."""
    if not arrivals:
        raise ValueError("至少要给一批到账。")
    lots, rest = [], max(0.0, balance)
    for at, amount in sorted(arrivals, reverse=True):
        if not math.isfinite(amount) or amount <= 0:
            raise ValueError("到账的 CU 要大于 0。")
        if at > now:
            raise ValueError("到账日不能晚于现在。")
        if at + LIFE_S <= now:
            raise ValueError("90 天以前到账的已经过期，不用填。")
        left = min(rest, amount)
        rest -= left
        if left > _EPS:
            lots.append(_lot(amount, left, at, at))
    if rest > _EPS:
        lots.append(_lot(rest, rest, 0.0, min(at for at, _ in arrivals)))
    return {"checked_ts": now, "lots": sorted(lots, key=_order)}


def parse(text: str) -> tuple:
    """"2026-01-31=500" or "2026-01-31T16:30=500", local time, as (time, CU)."""
    when, sep, amount = text.partition("=")
    try:
        if not sep:
            raise ValueError
        return datetime.datetime.fromisoformat(when.strip()).timestamp(), float(amount)
    except (ValueError, OverflowError, OSError):
        raise ValueError(f"看不懂「{text}」，要写成 2026-01-31=500（到账日=CU）。") from None


# ─── credits.json: {"accounts": {key: book}} ─────────────────────────────────────────────────

def account_key(email: str) -> str:
    return hashlib.sha256(email.strip().lower().encode("utf-8")).hexdigest()[:16]


def _good(book) -> bool:
    try:
        return math.isfinite(book["checked_ts"]) and all(
            math.isfinite(x[k]) for x in book["lots"] for k in ("amount", "left", "after", "seen", "expires", "last", "next"))
    except (KeyError, TypeError):
        return False


def load(path: str) -> dict:
    """The readable books by account. A file that is not one is set aside, not overwritten."""
    try:
        with open(path, "r", encoding="utf-8") as f:
            accounts = json.load(f)["accounts"]
        return {k: b for k, b in accounts.items() if _good(b)}
    except FileNotFoundError:
        return {}
    except (ValueError, KeyError, TypeError, AttributeError):
        os.replace(path, path + ".bad")
        return {}


def save(path: str, accounts: dict) -> None:
    os.makedirs(os.path.dirname(path), exist_ok=True)
    tmp = f"{path}.{os.getpid()}.tmp"
    with open(tmp, "w", encoding="utf-8") as f:
        json.dump({"accounts": accounts}, f, indent=1)
    os.replace(tmp, path)
