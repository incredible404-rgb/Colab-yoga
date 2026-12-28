"""What each billing session cost and how it ended: book.json, and history.json made from it.

keeper, auth_status, wake and stop_all all write, at the same time and in any order. Each folds one
fact into the book under one system lock: a reading of the balance, the account's list of machines,
word from a machine, or why it ends. CU are added up from the drops between readings, so a reading
nobody took loses nothing. history.json, which the console reads, is the book's finished sessions
without anything that names an account or a machine.

Nothing here may fail a command: `commit` and `fold` return False and leave the reason in `trouble`.
"""
from __future__ import annotations

import contextlib
import json
import math
import os
import time
from dataclasses import asdict, dataclass, field

import json_file

WHYS = {"released": 3, "idle_release": 2, "until_release": 2, "no_assignment": 1, "": 0}  # and their weight
USE = ("busy_s", "loading_s", "idle_s")
KEEP_SESSIONS = 400
LOCK_WAIT_S = 3.0
WRITE_S = 45.0  # what only moves a clock is written at most this often
LONG_GAP_S = 2 * 3600.0  # what was charged unseen for longer than this may not all be the session's
SETTLE_S = 420.0  # Colab books about every 5 minutes: the last charge can come this long after
CLAIM_S = 600.0  # a reason given further than this from the end belongs to something else
RELEASE_S = 180.0  # a release by hand that names no machine means one that ended this recently
STILL_THERE_S = 60.0  # seen running this long after a release was asked for: it did not happen
_EPS = 1e-6
_HELD = "books.lock is held by another process"

trouble = ""  # why the last write did not happen


@dataclass
class Session:
    start: float
    seen: float  # the last reading folded in
    alive: float  # when it was last known to run
    bal: float | None = None  # the balance at `seen`
    spent: float = 0.0
    exact: bool = True
    rate: float = 0.0  # the highest official CU per hour seen
    gpu: str = ""
    eps: list = field(default_factory=list)  # its endpoint; more when several ran side by side
    acct: str = ""
    use: dict | None = None
    use_at: float = 0.0
    claims: list = field(default_factory=list)  # [why, when]
    released_at: float | None = None  # Colab confirmed that it was given back
    end: float | None = None
    why: str = ""
    pending: bool = False  # over, and its last charge may be missing
    settled: bool = False  # nothing charged from here on is its own


@dataclass
class Book:
    since: float
    last_at: float = 0.0
    idle: list | None = None  # [balance, when, account] of the last reading without a machine
    open: Session | None = None
    done: list = field(default_factory=list)


# ─── Facts ───────────────────────────────────────────────────────────────────

def _charge(s: Session, balance: float, at: float, rate: float = 0.0) -> None:
    """Fold a reading into a session, running or over. A drop is its charge unless it is more than
    the time it ran since the last reading can have cost (units that expired, or were used
    elsewhere); while no rate was ever read nobody can tell, and it counts. A rise is a top-up."""
    s.rate = max(s.rate, rate)
    drop = 0.0 if s.bal is None else s.bal - balance
    if drop > _EPS:
        ran_until = min(at, s.end or s.released_at or at)
        if s.rate <= 0:
            s.spent, s.exact = s.spent + drop, False
        elif drop <= s.rate * (max(0.0, ran_until - s.seen) + 600) / 3600 * 1.2:
            s.spent += drop
            s.exact = s.exact and at - s.seen <= LONG_GAP_S
        else:
            s.exact = False
    s.bal, s.seen = balance, at


def _close(book: Book, at: float, balance_known: bool) -> None:
    """The open session is over, as learned at `at`. It ended when it was given back, or else when
    it was last known to run: never later. balance_known: a reading said so, and is folded in."""
    s = book.open
    s.end = max(s.start, s.released_at or s.alive)
    s.why = max((w for w, when in s.claims if abs(at - when) <= CLAIM_S), key=WHYS.__getitem__, default="")
    s.claims, s.pending = [], not balance_known or at < s.end + SETTLE_S
    if s.bal is not None:
        book.idle = [s.bal, s.seen, s.acct]
    book.done = (book.done + [s])[-KEEP_SESSIONS:]
    book.open = None


def _settle(book: Book) -> None:
    """Another machine bills: what drops from here on is no longer the last session's."""
    last = book.done[-1] if book.done else None
    if last and not last.settled:
        last.exact, last.pending, last.settled = last.exact and not last.pending, False, True


def _begin(book: Book, endpoint: str, at: float, acct: str, balance: float | None = None) -> None:
    unsettled = bool(book.done and book.done[-1].pending)
    _settle(book)
    s = Session(start=at, seen=at, alive=at, eps=[endpoint], acct=acct, exact=False)
    if book.idle and 0 <= at - book.idle[1] <= LONG_GAP_S and not _differ(acct, book.idle[2]):
        s.bal, s.seen = book.idle[0], book.idle[1]
        s.exact = not unsettled and (balance is None or balance <= s.bal + _EPS)
    book.open = s


def _differ(a: str, b: str) -> bool:
    """Whether these are two accounts; "" is one that could not be told."""
    return bool(a) and bool(b) and a != b


def reading(book: Book, balance: float, active: int, endpoint: str, at: float, acct: str = "",
            rate: float = 0.0) -> None:
    """The balance and number of machines as the account had them at `at`, taken before the request
    went out. The endpoint is whom the caller believes it reads for and can be two minutes out of
    date: it opens a session where there is none and never ends one."""
    if at <= book.last_at <= time.time():  # overtaken by a newer one, unless the clock was set back
        return
    book.last_at = at
    if book.open and _differ(acct, book.open.acct):
        s = book.open
        _close(book, at, False)
        s.exact, s.pending, s.settled, book.idle = False, False, True, None
    last = book.done[-1] if book.done else None
    if active <= 0:
        if book.open:
            _charge(book.open, balance, at)
            _close(book, at, True)
        elif last and not last.settled and not _differ(acct, last.acct):
            _charge(last, balance, at)
            last.pending = last.pending and at < last.end + SETTLE_S
            last.settled = at >= last.end + LONG_GAP_S
        book.idle = [balance, at, acct]
        return
    if book.open is None:
        if last and endpoint in last.eps and last.released_at is None:
            book.open = book.done.pop()  # "no machine" was a mistake of the moment
            last.end, last.why, last.pending, last.settled = None, "", False, False
        elif any(endpoint in s.eps for s in book.done):
            return  # given back, and the account still counts it
        elif not endpoint:
            return _settle(book)
        else:
            _begin(book, endpoint, at, acct, balance)
    s = book.open
    s.acct = s.acct or acct
    s.eps = s.eps or [e for e in [endpoint] if e]
    _charge(s, balance, at, rate)
    s.alive = max(s.alive, at)
    s.claims = [c for c in s.claims if at - c[1] <= STILL_THERE_S]
    if s.released_at and at - s.released_at > STILL_THERE_S:
        s.released_at = None


def assigned(book: Book, machines: dict, at: float, acct: str = "") -> None:
    """The account's machines, {endpoint: GPU}, as just listed. This is what tells one session from
    the next when no reading fell between the two."""
    s = book.open
    if not s or not machines or at <= max(book.last_at, s.start) <= time.time():
        return
    if s.eps and not set(s.eps) & set(machines):
        _close(book, at, False)
        _begin(book, next(iter(machines)), at, acct)
        s = book.open
    s.eps += [e for e in machines if e not in s.eps]
    s.gpu = s.gpu or machines.get(s.eps[0], "")


def machine(book: Book, endpoint: str, at: float, gpu: str = "", use: dict | None = None,
            fresh: bool = False, acct: str = "") -> None:
    """Word from a machine: it answered, or (fresh) was allocated this moment."""
    if fresh and not any(endpoint in s.eps for s in [*book.done, *([book.open] if book.open else [])]):
        if book.open:
            _close(book, at, False)
        _begin(book, endpoint, at, acct)
        _overtake(book, at)
    s = book.open
    if not s or s.eps and endpoint not in s.eps:
        return
    s.eps = s.eps or [endpoint]
    s.alive = max(s.alive, at)
    s.gpu = s.gpu or gpu
    if use:
        s.use, s.use_at = use, at


def claim(book: Book, why: str, at: float, endpoint: str = "", released: bool = False) -> None:
    """Why a machine ends, from who ends it or saw it go; the weightiest reason stays. released:
    Colab just confirmed taking this endpoint back."""
    s = book.open
    if s and endpoint and not s.eps:
        s.eps = [endpoint]
    if s and (endpoint in s.eps if endpoint else at >= s.start):
        s.claims.append([why, at])
    else:
        if endpoint:
            s = next((d for d in reversed(book.done) if endpoint in d.eps), None)
        else:
            s = next((d for d in book.done[-1:] if d.start <= at <= d.end + RELEASE_S), None)
        if s and WHYS[why] > WHYS[s.why]:
            s.why = why
    if released:
        _overtake(book, at)
        if s:
            s.released_at = s.released_at or at


def _overtake(book: Book, at: float) -> None:
    """A reading asked for before this moment is out of date. One within the same tick of the clock,
    which on Windows is 16 ms, is not: it can be the one that follows."""
    book.last_at = max(book.last_at, math.nextafter(at, 0.0))


def parse_use(raw) -> dict | None:
    """The seconds a server counted, None when it does not or they make no sense."""
    if isinstance(raw, dict) and all(type(raw.get(k)) is int and raw[k] >= 0 for k in USE):
        return {k: raw[k] for k in USE}
    return None


def history(book: Book) -> dict:
    """history.json. No account, endpoint or model in it. Its sessions begin one after the other, as
    the console demands: of those that began within one tick of the clock each is put 1 ms on."""
    sessions, before = [], -math.inf
    for s in sorted(book.done, key=lambda s: s.start):
        before = s.start if s.start > before else before + 0.001
        row = {"start": before, "end": max(s.end, before), "gpu": s.gpu, "spent": round(s.spent, 4),
               "exact": s.exact and not s.pending, "why": s.why}
        if s.use and len(s.eps) <= 1 and s.end - s.use_at <= CLAIM_S:
            row["use"] = s.use
        sessions.append(row)
    return {"v": 1, "since": book.since, "sessions": sessions}


# ─── Files ───────────────────────────────────────────────────────────────────

@contextlib.contextmanager
def locked(folder: str, wait: float | None = None, *, name: str = "books.lock"):
    """Hold a file lock; yields whether it was to be had. The system drops it with the
    process that held it, so there is no such thing as a stale one. The file is never deleted."""
    global trouble
    if wait is None:
        wait = 0.2 if trouble == _HELD else LOCK_WAIT_S  # whoever hangs with it stalls us only once
    f, held = None, False
    try:
        os.makedirs(folder, exist_ok=True)
        f = open(os.path.join(folder, name), "a+b")
        deadline = time.monotonic() + wait
        while not (held := _try_lock(f)):
            if time.monotonic() >= deadline:
                if name == "books.lock":
                    trouble = _HELD
                break
            time.sleep(0.05)
    except OSError as e:
        if name == "books.lock":
            trouble = f"books.lock: {type(e).__name__}"
    try:
        yield held
    finally:
        if f:
            if held:
                _unlock(f)
            f.close()


if os.name == "nt":
    import msvcrt

    def _try_lock(f) -> bool:
        try:
            f.seek(0)
            msvcrt.locking(f.fileno(), msvcrt.LK_NBLCK, 1)
            return True
        except OSError:
            return False

    def _unlock(f) -> None:
        f.seek(0)
        msvcrt.locking(f.fileno(), msvcrt.LK_UNLCK, 1)
else:
    import fcntl

    def _try_lock(f) -> bool:
        try:
            fcntl.flock(f, fcntl.LOCK_EX | fcntl.LOCK_NB)
            return True
        except OSError:
            return False

    def _unlock(f) -> None:
        fcntl.flock(f, fcntl.LOCK_UN)


@dataclass
class _Kept:
    """The book as this process last read or wrote it. What was folded in since and not worth a
    write stays in it, until another process writes the file."""
    book: Book
    stamp: tuple | None  # of the file; None before there is one
    history: dict | None  # as it is on the disk
    gist: str = ""
    written: float = 0.0  # _clock of what is in the file
    checked: bool = False  # that history.json says what the book does


_kept: dict = {}  # by folder


def commit(folder: str, change, wait: float | None = None) -> bool:
    """Apply change(book) and write what came of it."""
    with locked(folder, wait) as held:
        return held and fold(folder, change)


def fold(folder: str, change) -> bool:
    """commit, for a caller that holds the lock."""
    global trouble
    try:
        kept = _load(folder)
        if kept is None:
            trouble = "book.json is from a newer version"
            return False
        change(kept.book)
        _write(folder, kept)
        trouble = ""
        return True
    except Exception as e:  # the caller has a machine to start or to give back
        _kept.pop(folder, None)
        trouble = f"{type(e).__name__}: {str(e)[:120]}"
        return False


def _gist(book: Book) -> str:
    """What makes a write worth it: everything but the clocks and counters of what goes on."""
    s = book.open
    return json.dumps([
        [[d.why, d.released_at] for d in book.done], [asdict(d) for d in book.done[-2:]],
        book.idle and [book.idle[0], book.idle[2]], s and s.use is None,
        s and {k: v for k, v in asdict(s).items() if k not in ("seen", "alive", "use", "use_at")}])


def _clock(book: Book) -> float:
    return max(book.last_at, book.open.alive if book.open else 0.0)


def _write(folder: str, kept: _Kept) -> None:
    book, path = kept.book, os.path.join(folder, "book.json")
    gist = _gist(book)
    news = gist != kept.gist
    if news or not 0 <= _clock(book) - kept.written < WRITE_S:
        json_file.replace(path, {"v": 1, **asdict(book)}, sync=True)
        kept.stamp, kept.gist, kept.written = _stamp(path), gist, _clock(book)
    if not news and kept.checked:
        return
    kept.checked = True
    rows = history(book)
    if rows != kept.history:
        json_file.replace(os.path.join(folder, "history.json"), rows, sync=True)
        kept.history = rows


def _stamp(path: str) -> tuple | None:
    try:
        st = os.stat(path)
    except FileNotFoundError:
        return None
    return st.st_mtime_ns, st.st_size, st.st_ino


def _load(folder: str) -> _Kept | None:
    """The book; None when a newer bridge than this one keeps it."""
    path = os.path.join(folder, "book.json")
    stamp = _stamp(path)
    if stamp and folder in _kept and _kept[folder].stamp == stamp:
        return _kept[folder]
    rows = _read(os.path.join(folder, "history.json"), _rows)
    book = _read(path, _book) if stamp else None
    if book is _NEWER:
        return None
    if book:
        kept = _Kept(book, stamp, rows, _gist(book), _clock(book))
    else:
        kept = _Kept(_start_over(folder, rows), None, rows)
    _kept[folder] = kept
    return kept


def _read(path: str, parse):
    """A JSON file through parse; None when there is none. One that is not what it should be is set
    aside. One that cannot be opened is an error: it must not be taken for an empty one."""
    try:
        with open(path, "r", encoding="utf-8") as f:
            return parse(json.load(f))
    except FileNotFoundError:
        return None
    except (ValueError, KeyError, TypeError, AttributeError):
        os.replace(path, path + ".bad")
        return None


_NEWER = object()


def _book(raw: dict):
    if raw.pop("v") > 1:
        return _NEWER
    book = Book(**raw)
    _number(book.since, book.last_at, *(book.idle[:2] if book.idle else ()))
    book.open = _session(book.open) if book.open else None
    book.done = [_session(s) for s in book.done]
    _number(*(s.end for s in book.done))
    return book


def _session(raw: dict) -> Session:
    s = Session(**raw)
    _number(s.start, s.seen, s.alive, s.spent, s.rate, s.use_at,
            *(v for v in (s.bal, s.end, s.released_at) if v is not None))
    if s.why not in WHYS or s.use is not None and parse_use(s.use) is None or not isinstance(s.eps, list):
        raise ValueError("not a session")
    for why, at in s.claims:
        _number(at, WHYS[why])
    return s


def _rows(raw: dict) -> dict:
    _number(raw["since"])
    for row in raw["sessions"]:
        _past(row)
    return raw


def _past(row: dict) -> Session:
    """A session as history.json has it."""
    end = row["end"]
    return _session({"start": row["start"], "seen": end, "alive": end, "end": end, "spent": row["spent"],
                     "exact": row["exact"], "gpu": row["gpu"], "why": row["why"], "use": row.get("use"),
                     "use_at": end, "settled": True})


def _number(*values) -> None:
    for v in values:
        if type(v) not in (int, float) or not math.isfinite(v):
            raise ValueError(f"not a number: {v!r}")


def _start_over(folder: str, rows: dict | None) -> Book:
    """The first book: what history.json still knows, and the session ledger.json is in the middle
    of, so that the machine that runs while the program is updated is not lost."""
    book = Book(since=time.time())
    if rows:
        book = Book(since=rows["since"], done=[_past(r) for r in rows["sessions"]])
    try:
        with open(os.path.join(folder, "ledger.json"), "r", encoding="utf-8") as f:
            led = json.load(f)
        at, balance, ses = led["checked_ts"], led["balance"], led.get("session") or {"ended_ts": 0}
        if "ended_ts" not in ses and not any(d.end > ses["start_ts"] for d in book.done):
            _number(ses["start_balance"], balance)
            book.open = _session({
                "start": ses["start_ts"], "seen": at, "alive": at, "bal": balance, "rate": led["official_rate"],
                "spent": max(0.0, ses["start_balance"] - balance), "exact": ses["exact"] is True,
                "eps": [ses["endpoint"]] if ses.get("endpoint") else []})
            book.last_at = at
        elif led["active"] == 0:
            _number(led["idle_balance"], led["idle_ts"])
            book.idle = [led["idle_balance"], led["idle_ts"], ""]
    except FileNotFoundError:
        pass
    except (ValueError, KeyError, TypeError, AttributeError):
        book.open = None  # a ledger that cannot be read is started over as well (ledger_record)
    return book
