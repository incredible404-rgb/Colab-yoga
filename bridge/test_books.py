#!/usr/bin/env python3
"""The book of billing sessions (books.py): whatever order the four writers come in, one session is
one row with what it cost. Offline, with real files, the real lock and real processes; only times
and balances are made up."""
from __future__ import annotations

import json
import os
import subprocess
import sys
import tempfile
import time
import unittest
from pathlib import Path
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parent))

import books  # noqa: E402
import colab_yoga_bridge as cb  # noqa: E402

T0 = 1_790_000_000.0  # before now: a reading later than the clock would mean the clock was set back
RATE = 10.05
NO_WINDOW = {"creationflags": 0x08000000} if sys.platform == "win32" else {}
USE = {"busy_s": 4200, "loading_s": 900, "idle_s": 3500}


class Case(unittest.TestCase):
    def setUp(self) -> None:
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.dir = Path(tmp.name)
        for name, value in {"ledger_state_path": lambda: str(self.dir / "ledger.json"), "_ACCOUNT_ID": ""}.items():
            p = mock.patch.object(cb, name, value)
            p.start()
            self.addCleanup(p.stop)
        self.addCleanup(books._kept.clear)
        self.log = []  # every fact given, so that a test can give them all again

    def tell(self, fact, *args, **kw) -> None:
        self.log.append((fact, args, kw))
        self.again(fact, args, kw)

    def again(self, fact, args, kw) -> None:
        books._kept.clear()  # each writer is a process of its own
        if fact is cb.ledger_record:
            cb.ledger_record(*args, **kw)
        else:
            self.assertTrue(books.commit(str(self.dir), lambda b: fact(b, *args, **kw)), books.trouble)

    def reads(self, t: float, balance: float, active: int, endpoint: str = "vm1", account: str = "", machines=None) -> None:
        self.tell(cb.ledger_record, balance, active, RATE if active else 0.0, endpoint, T0 + t, account, machines)

    def claims(self, why: str, t: float, endpoint: str = "", released: bool = False) -> None:
        self.tell(books.claim, why, T0 + t, endpoint, released)

    def hears(self, t: float, endpoint: str = "vm1", **kw) -> None:
        self.tell(books.machine, endpoint, T0 + t, **kw)

    def rows(self) -> list:
        return json.loads((self.dir / "history.json").read_text(encoding="utf-8"))["sessions"]

    def one(self) -> dict:
        self.assertEqual(len(self.rows()), 1, self.rows())
        return self.rows()[0]

    def book(self) -> dict:
        return json.loads((self.dir / "book.json").read_text(encoding="utf-8"))

    def replay(self) -> None:
        """Every fact comes a second time: nothing changes."""
        before = (self.dir / "history.json").read_bytes()
        for fact, args, kw in list(self.log):
            self.again(fact, args, kw)
        self.assertEqual((self.dir / "history.json").read_bytes(), before)

    def runs(self, start: float = 0.0, minutes: int = 60, balance: float = 100.0, endpoint: str = "vm1") -> float:
        """An idle reading, a machine, and a reading a minute with a charge every five."""
        self.reads(start, balance, 0)
        self.hears(start + 5, endpoint, gpu="G4", fresh=True)
        for m in range(1, minutes + 1):
            self.reads(start + 60 * m, balance - m // 5 * RATE / 12, 1, endpoint)
        return balance - minutes // 5 * RATE / 12


class ScenarioTests(Case):
    """The six of the design."""

    def test_released_by_hand_through_the_server_first(self) -> None:
        # The console asks the server to disconnect, then runs stop_all: keeper and auth_status have
        # each read "no machine" by then, the first of them along with a charge.
        balance = self.runs()
        self.hears(3610, use=USE)
        self.claims("no_assignment", 3625, "vm1")
        self.reads(3630, balance - 0.4, 0)
        self.reads(3635, balance - 0.4, 0, "")
        self.claims("released", 3640)
        self.reads(3645, balance - 0.4, 0, "")
        self.reads(3600 + 460, balance - 0.4, 0, "")
        row = self.one()
        self.assertEqual((row["start"], row["end"], row["gpu"], row["why"], row["exact"], row["use"]),
                         (T0 + 5, T0 + 3610, "G4", "released", True, USE))
        self.assertAlmostEqual(row["spent"], 12 * RATE / 12 + 0.4, places=3)
        self.replay()

    def test_a_writer_killed_with_the_lock_leaves_it_to_the_next(self) -> None:
        self.runs(minutes=10)
        code = ("import sys, time; sys.path.insert(0, sys.argv[1]); import books\n"
                "with books.locked(sys.argv[2]) as held:\n    print(held, flush=True); time.sleep(60)")
        holder = subprocess.Popen([sys.executable, "-X", "utf8", "-c", code, str(Path(books.__file__).parent), str(self.dir)],
                                  stdout=subprocess.PIPE, **NO_WINDOW)
        self.addCleanup(holder.stdout.close)
        self.addCleanup(holder.kill)
        self.assertEqual(holder.stdout.readline().strip(), b"True")
        with books.locked(str(self.dir), 0.2) as held:
            self.assertFalse(held, "the lock is real")
        holder.kill()
        holder.wait(10)
        began = time.monotonic()
        self.claims("released", 610, "vm1", released=True)
        self.assertLess(time.monotonic() - began, 1.0)
        self.reads(615, 100 - RATE / 6, 0)
        self.assertEqual((self.one()["why"], round(self.one()["spent"], 3)), ("released", round(RATE / 6, 3)))
        self.replay()

    def test_the_last_charge_comes_four_minutes_after(self) -> None:
        balance = self.runs()
        self.claims("idle_release", 3605, "vm1", released=True)
        self.reads(3606, balance, 0)
        self.assertEqual((self.one()["exact"], self.one()["end"]), (False, T0 + 3605))
        self.reads(3605 + 240, balance - 0.5, 0)
        for t in (300, 380, 460, 900, 9000):
            self.reads(3605 + t, balance - 0.5, 0)
        row = self.one()
        self.assertEqual((row["end"], row["exact"], row["why"]), (T0 + 3605, True, "idle_release"))
        self.assertAlmostEqual(row["spent"], RATE + 0.5, places=3)
        self.replay()

    def test_the_machine_is_gone_after_nine_hours_of_sleep(self) -> None:
        balance = self.runs()
        self.reads(3600 + 9 * 3600, balance - 3.35, 0)
        self.reads(3600 + 9 * 3600 + 500, balance - 3.35, 0)
        row = self.one()
        self.assertEqual((row["end"], row["exact"], row["why"]), (T0 + 3600, False, ""))
        self.assertAlmostEqual(row["spent"], RATE + 3.35, places=3)
        self.replay()

    def test_updated_in_the_middle_of_a_session(self) -> None:
        led = {}
        for t, balance, active in ((0, 100.0, 0), (60, 100.0, 1), (360, 99.2, 1), (660, 98.4, 1)):
            led = cb.ledger_observe(led, T0 + t, balance, active, RATE if active else 0.0, "vm1" if active else "")
        for first in ("reading", "stop_all"):
            for endpoint in ("vm1", ""):  # ledgers from before 0.8 do not name it
                with self.subTest(first=first, endpoint=endpoint):
                    for f in self.dir.iterdir():
                        f.unlink()
                    self.log.clear()
                    led["session"]["endpoint"] = endpoint
                    (self.dir / "ledger.json").write_text(json.dumps(led), encoding="utf-8")
                    before = time.time()
                    if first == "reading":
                        self.reads(675, 98.4, 1)
                    self.claims("released", 700)
                    self.claims("released", 702, "vm1", released=True)
                    self.reads(705, 98.1, 0)
                    self.reads(1200, 98.1, 0)
                    row = self.one()
                    self.assertEqual((row["start"], row["end"], row["exact"], row["why"]), (T0 + 60, T0 + 702, True, "released"))
                    self.assertAlmostEqual(row["spent"], 1.9, places=3)
                    since = json.loads((self.dir / "history.json").read_text(encoding="utf-8"))["since"]
                    self.assertGreaterEqual(since, before, "recording began now, not with the session")
                    self.replay()

    def test_another_gpu_while_the_old_keeper_still_reads_for_the_old_one(self) -> None:
        balance = self.runs()
        self.claims("released", 3610, "vm1", released=True)
        self.reads(3612, balance, 0, "")  # the reading before every allocation
        self.hears(3650, "vm2", gpu="A100", fresh=True)
        for t in range(3660, 3780, 15):
            self.reads(t, balance - (0.6 if t > 3700 else 0), 1, "vm1")
        self.tell(books.assigned, {"vm2": ""}, T0 + 3781)
        self.reads(3790, balance - 0.6, 1, "vm2")
        self.claims("until_release", 3800, "vm2", released=True)
        self.reads(3801, balance - 0.6, 0)
        self.reads(4300, balance - 0.6, 0)
        old, new = self.rows()
        self.assertEqual((old["gpu"], old["end"], old["why"], old["exact"]), ("G4", T0 + 3610, "released", False))
        self.assertEqual((new["gpu"], new["start"], new["why"], new["exact"]), ("A100", T0 + 3650, "until_release", False))
        self.assertAlmostEqual(old["spent"], RATE, places=3)
        self.assertAlmostEqual(new["spent"], 0.6, places=3)
        self.replay()


class SessionTests(Case):
    def test_an_answer_that_came_late_opens_and_revives_nothing(self) -> None:
        balance = self.runs(minutes=10)
        self.claims("released", 605, "vm1", released=True)
        self.reads(603, balance, 1)  # asked for before the release
        self.reads(610, balance, 0)
        self.reads(606, balance, 1)
        self.reads(625, balance, 1)  # and an account that has not caught up
        self.assertEqual((self.one()["end"], self.book()["open"]), (T0 + 605, None))

    def test_a_clock_set_back_does_not_stop_the_book(self) -> None:
        self.reads(0, 100.0, 1)
        with mock.patch.object(books.time, "time", lambda: T0 - 5000):
            self.reads(-5000, 99.5, 1)
        self.assertEqual(self.book()["last_at"], T0 - 5000)

    def test_one_wrong_no_machine_does_not_split_a_session(self) -> None:
        balance = self.runs(minutes=10)
        self.reads(615, balance, 0)
        self.reads(630, balance, 1)
        self.assertEqual(self.rows(), [])
        self.reads(900, balance - 0.8, 1)
        self.claims("released", 905, "vm1", released=True)
        self.reads(910, balance - 0.8, 0)
        self.assertAlmostEqual(self.one()["spent"], RATE / 6 + 0.8, places=3)

    def test_the_weightiest_reason_stays_whoever_is_first(self) -> None:
        for order in (("released", "idle_release", "no_assignment"), ("no_assignment", "idle_release", "released")):
            for f in self.dir.iterdir():
                f.unlink()
            balance = self.runs(minutes=10)
            self.claims(order[0], 605, "vm1")
            self.reads(610, balance, 0)
            self.claims(order[1], 611, "vm1")
            self.claims(order[2], 612, "vm1")
            self.assertEqual(self.one()["why"], "released", order)

    def test_a_release_by_hand_means_the_machine_that_just_ended_and_no_older_one(self) -> None:
        for late, why in ((150, "released"), (200, "")):  # the tray looks every 80 s only
            for f in self.dir.iterdir():
                f.unlink()
            balance = self.runs(minutes=10)
            self.reads(610, balance, 0)
            self.claims("released", 600 + late)
            self.assertEqual(self.one()["why"], why, late)

    def test_a_release_that_did_not_happen_is_forgotten(self) -> None:
        balance = self.runs(minutes=10)
        self.claims("released", 605)
        for t in range(615, 700, 15):
            self.reads(t, balance, 1)
        self.claims("no_assignment", 705, "vm1")
        self.reads(710, balance, 0)
        self.assertEqual(self.one()["why"], "no_assignment")

    def test_a_drop_no_machine_can_have_caused_is_not_its_cost(self) -> None:
        balance = self.runs(minutes=10)
        self.reads(615, balance - 500, 1)  # 500 CU ran out
        self.reads(900, balance - 500.8, 1)
        self.claims("released", 905, "vm1", released=True)
        self.reads(910, balance - 500.8, 0)
        self.reads(1400, balance - 500.8, 0)
        self.assertEqual((round(self.one()["spent"], 3), self.one()["exact"]), (round(RATE / 6 + 0.8, 3), False))

    def test_what_is_used_elsewhere_after_the_end_is_not_its_cost(self) -> None:
        balance = self.runs(minutes=10)
        self.claims("released", 605, "vm1", released=True)
        self.reads(610, balance, 0)
        self.reads(605 + 12 * 3600, balance - 6, 0)  # another PC, overnight
        self.assertAlmostEqual(self.one()["spent"], RATE / 6, places=3)
        self.reads(605 + 12 * 3600 + 60, balance - 7, 0)
        self.assertAlmostEqual(self.one()["spent"], RATE / 6, places=3)

    def test_a_top_up_hides_nothing_and_costs_nothing(self) -> None:
        balance = self.runs(minutes=10)
        self.reads(700, balance + 500, 1)
        self.reads(900, balance + 499.2, 1)
        self.claims("released", 905, "vm1", released=True)
        self.reads(1400, balance + 499.2, 0)
        self.assertEqual((round(self.one()["spent"], 3), self.one()["exact"]), (round(RATE / 6 + 0.8, 3), True))

    def test_machines_side_by_side_are_one_row_without_use(self) -> None:
        balance = self.runs(minutes=10)
        self.hears(605, use=USE)
        self.reads(615, balance, 2, "vm1", machines={"vm1": "G4", "vm2": "L4"})
        self.reads(700, balance, 1, "vm2", machines={"vm2": "L4"})
        self.claims("released", 705, "vm2", released=True)
        self.reads(710, balance, 0)
        self.assertEqual((self.one()["gpu"], self.one()["why"]), ("G4", "released"))
        self.assertNotIn("use", self.one())

    def test_another_account_ends_the_session_and_costs_it_nothing(self) -> None:
        for t, balance, active in ((0, 100.0, 0), (60, 100.0, 1), (300, 99.2, 1)):
            self.reads(t, balance, active, account="a")
        self.reads(320, 7.0, 0, "", account="b")
        self.reads(340, 6.5, 0, "", account="b")
        self.assertEqual((round(self.one()["spent"], 3), self.one()["exact"], self.one()["end"]), (0.8, False, T0 + 300))

    def test_a_machine_nobody_here_started(self) -> None:
        self.reads(0, 100.0, 1, "")  # a reading that cannot say whose begins nothing
        self.assertIsNone(self.book()["open"])
        self.reads(15, 100.0, 1, "web", machines={"web": "T4"})
        self.reads(300, 99.8, 1, "web")
        self.reads(330, 99.8, 0)
        self.reads(900, 99.8, 0)
        self.assertEqual((self.one()["gpu"], self.one()["exact"], round(self.one()["spent"], 3)), ("T4", False, 0.2))


    def test_sessions_begun_within_one_tick_are_told_apart_and_both_cost(self) -> None:
        self.reads(0, 100.0, 0)
        for endpoint, gpu in (("vm1", "G4"), ("vm2", "A100"), ("vm3", "L4")):
            self.hears(5, endpoint, gpu=gpu, fresh=True)
        self.reads(300, 99.2, 1, "vm3")
        self.claims("released", 305, "vm3", released=True)
        self.reads(900, 99.2, 0)
        self.assertEqual([r["gpu"] for r in self.rows()], ["G4", "A100", "L4"])

        def sound() -> None:  # the console refuses a file whose sessions do not begin one after the other
            starts = [r["start"] for r in self.rows()]
            self.assertEqual((len(starts), sorted(set(starts))), (3, starts))
            self.assertTrue(all(r["start"] <= r["end"] for r in self.rows()))
            self.assertAlmostEqual(sum(r["spent"] for r in self.rows()), 0.8, places=3)
        sound()
        for lost in (False, True):  # the same start as written before this was seen to, with the book and without
            doc, book = json.loads((self.dir / "history.json").read_text(encoding="utf-8")), self.book()
            for s in doc["sessions"] + book["done"]:
                s["start"] = T0 + 5
            (self.dir / "history.json").write_text(json.dumps(doc), encoding="utf-8")
            (self.dir / "book.json").write_text(json.dumps(book), encoding="utf-8")
            if lost:
                (self.dir / "book.json").unlink()
            self.reads(1000 + lost, 99.2, 0)
            sound()

    def test_a_charge_at_a_rate_nobody_read_counts_and_is_not_called_exact(self) -> None:
        self.reads(0, 100.0, 0)
        self.hears(5, "vm1", gpu="G4", fresh=True)
        self.claims("released", 400, "vm1", released=True)
        self.reads(410, 98.9, 0)
        self.reads(900, 98.9, 0)
        self.assertEqual((round(self.one()["spent"], 3), self.one()["exact"]), (1.1, False))

    def test_an_old_balance_of_the_same_moment_is_not_folded_in(self) -> None:
        for last, spent in ((97.8, 2.2), (97.5, 2.5)):
            for f in self.dir.iterdir():
                f.unlink()
            for t, balance in ((0, 100.0), (60, 98.0), (60, 100.0), (120, last)):
                self.reads(t, balance, 1)
            self.assertAlmostEqual(self.book()["open"]["spent"], spent, places=6)


class FileTests(Case):
    def test_two_processes_at_once_lose_nothing(self) -> None:
        # Each takes 100 one-CU sessions through the book; every session has the same balance before
        # and after the other's facts, so a lost write would show as a lost row or a wrong sum.
        code = ("import sys; sys.path.insert(0, sys.argv[1]); import books\n"
                "me, folder = sys.argv[2], sys.argv[3]\n"
                "def add(n):\n"
                "    def change(b):\n"
                "        b.done.append(books.Session(start=n, seen=n, alive=n, end=n + 1.0, spent=1.0, eps=[f'{me}{n}'], settled=True))\n"
                "    return change\n"
                "for n in range(100):\n"
                "    assert books.commit(folder, add(n + (0.5 if me == 'b' else 0.0)), 30), books.trouble\n")
        writers = [subprocess.Popen([sys.executable, "-X", "utf8", "-c", code, str(Path(books.__file__).parent), me, str(self.dir)],
                                    stderr=subprocess.PIPE, **NO_WINDOW) for me in "ab"]
        for w in writers:
            _, err = w.communicate(timeout=60)
            self.assertEqual(w.returncode, 0, err.decode("utf-8", "replace")[-800:])
        self.assertEqual([r["start"] for r in self.rows()], [n / 2 for n in range(200)])
        self.assertEqual(sorted(p.name for p in self.dir.iterdir()), ["book.json", "books.lock", "history.json"])

    def test_a_lock_that_is_not_to_be_had_costs_the_book_a_fact_and_nothing_else(self) -> None:
        self.reads(0, 100.0, 0)
        with mock.patch.object(books, "LOCK_WAIT_S", 0.1), books.locked(str(self.dir)) as held:
            self.assertTrue(held)
            self.assertIsNotNone(cb.ledger_record(99.0, 1, RATE, "vm1", T0 + 60))
            self.assertIn("held", books.trouble)
            self.assertFalse(books.commit(str(self.dir), lambda b: books.claim(b, "released", T0 + 61)))
        self.assertEqual(json.loads((self.dir / "ledger.json").read_text(encoding="utf-8"))["balance"], 99.0)
        self.reads(75, 99.0, 1)  # and the next reading makes up for it
        self.assertEqual((self.book()["open"]["spent"], self.book()["open"]["exact"]), (1.0, True))

    def test_a_folder_that_cannot_be_written_fails_nobody(self) -> None:
        (self.dir / "file").write_text("", encoding="utf-8")
        with mock.patch.object(cb, "ledger_state_path", lambda: str(self.dir / "file" / "ledger.json")):
            self.assertIsNone(cb.ledger_record(99.0, 1, RATE, "vm1", T0))
            cb._note(books.claim, "released", T0)

    def test_a_reader_with_the_file_open_delays_a_write_and_does_not_lose_it(self) -> None:
        import threading
        self.runs(minutes=5)
        f = open(self.dir / "history.json", encoding="utf-8")
        threading.Timer(0.12, f.close).start()
        self.claims("released", 305, "vm1", released=True)
        self.reads(310, 100 - RATE / 12, 0)
        self.assertEqual(self.one()["why"], "released")

    def test_a_broken_book_is_set_aside_and_begun_from_the_history(self) -> None:
        balance = self.runs(minutes=10)
        self.claims("released", 605, "vm1", released=True)
        self.reads(610, balance, 0)
        self.reads(1100, balance, 0)
        rows, since = self.rows(), self.book()["since"]
        for text in ("", "{", '{"v": 1}', '{"v": 1, "since": NaN}', "[]", '{"v": 1, "since": 1, "done": [{"start": 1}]}'):
            (self.dir / "book.json").write_text(text, encoding="utf-8")
            self.reads(1200, balance, 0)
            self.assertEqual((self.rows(), self.book()["since"]), (rows, since), text)
            self.assertEqual((self.dir / "book.json.bad").read_text(encoding="utf-8"), text)
        for name in ("book.json", "history.json"):
            (self.dir / name).write_text("{", encoding="utf-8")
        self.reads(1300, balance, 0)
        self.assertEqual(self.rows(), [])
        self.assertTrue((self.dir / "history.json.bad").exists())

    def test_a_session_that_makes_no_sense_makes_a_broken_book(self) -> None:
        balance = self.runs(minutes=10)
        self.claims("released", 605, "vm1", released=True)
        self.reads(1100, balance, 0)
        rows, good = self.rows(), self.book()
        for wrong in ({"why": "eaten"}, {"use": {**USE, "busy_s": -1}}, {"use": {"busy_s": 1}}, {"claims": [["eaten", T0]]}):
            bad = json.loads(json.dumps(good))
            bad["done"][0].update(wrong)
            (self.dir / "book.json").write_text(json.dumps(bad), encoding="utf-8")
            self.reads(1200, balance, 0)
            self.assertTrue((self.dir / "book.json.bad").exists(), wrong)
            self.assertEqual(json.loads((self.dir / "book.json.bad").read_text(encoding="utf-8")), bad, wrong)
            self.assertEqual((self.rows(), self.book()["done"][0]["why"]), (rows, "released"))

    def test_a_number_that_is_none_is_refused_and_leaves_the_files_as_they_were(self) -> None:
        self.runs(minutes=5)
        before = {p.name: p.read_bytes() for p in self.dir.iterdir() if p.suffix == ".json"}
        for n in (float("nan"), float("inf")):
            self.assertFalse(books.commit(str(self.dir), lambda b: books.reading(b, n, 1, "vm1", T0 + 400)))
            self.assertIsNone(cb.ledger_record(n, 1, RATE, "vm1", T0 + 400, ""))
            self.assertEqual({p.name: p.read_bytes() for p in self.dir.iterdir() if p.name != "books.lock"}, before)
        self.reads(415, 99.0, 1)
        self.assertEqual(self.book()["open"]["bal"], 99.0)

    def test_a_history_lost_or_not_written_comes_back_from_the_book(self) -> None:
        balance = self.runs(minutes=10)
        self.claims("released", 605, "vm1", released=True)
        self.reads(610, balance, 0)
        rows = self.rows()
        (self.dir / "history.json").unlink()
        self.reads(625, balance, 0)
        self.assertEqual(self.rows(), rows)

    def test_a_book_from_a_newer_version_is_left_alone(self) -> None:
        (self.dir / "book.json").write_text('{"v": 2, "pages": []}', encoding="utf-8")
        cb.ledger_record(99.0, 1, RATE, "vm1", T0, "")
        self.assertEqual((self.dir / "book.json").read_text(encoding="utf-8"), '{"v": 2, "pages": []}')
        self.assertFalse((self.dir / "history.json").exists())
        self.assertTrue((self.dir / "ledger.json").exists())

    def test_the_history_keeps_400_and_names_nobody(self) -> None:
        def fill(book):
            book.done = [books.Session(start=float(n), seen=n, alive=n, end=n + 0.5, eps=["gpu-g4-s-secret"], acct="0123abcd")
                         for n in range(400)]
        self.assertTrue(books.commit(str(self.dir), fill))
        balance = self.runs(minutes=5, endpoint="gpu-g4-s-secret2")
        self.reads(330, balance, 0, "")
        self.assertEqual((len(self.rows()), self.rows()[0]["start"]), (400, 1.0))
        text = (self.dir / "history.json").read_text(encoding="utf-8")
        self.assertNotIn("secret", text)
        self.assertNotIn("0123abcd", text)
        self.assertEqual(set(self.rows()[-1]), {"start", "end", "gpu", "spent", "exact", "why"})

    def test_a_reading_with_no_news_is_written_every_45_seconds_and_news_at_once(self) -> None:
        def written() -> tuple:
            return tuple(json.loads((self.dir / n).read_text(encoding="utf-8"))[k]
                         for n, k in (("ledger.json", "checked_ts"), ("book.json", "last_at")))
        self.reads(0, 100.0, 1)
        for t, balance, active, at in ((15, 100.0, 1, 0), (30, 100.0, 1, 0), (45, 100.0, 1, 45), (60, 100.0, 1, 45),
                                       (75, 99.2, 1, 75), (90, 99.2, 2, 90), (105, 99.2, 2, 90)):
            cb.ledger_record(balance, active, RATE, "vm1", T0 + t, "")
            ledger, book = written()
            self.assertEqual(ledger, T0 + at, t)
            self.assertEqual(book, T0 + (at if t < 90 else 75), t)  # how many run is no news to the book

    def test_only_what_a_server_can_have_counted_is_taken(self) -> None:
        self.assertEqual(books.parse_use({**USE, "more": 1}), USE)
        for raw in (None, [], {}, {**USE, "busy_s": -1}, {**USE, "busy_s": 1.5}, {**USE, "busy_s": True}, {**USE, "idle_s": "9"}):
            self.assertIsNone(books.parse_use(raw), raw)


if __name__ == "__main__":
    unittest.main()
