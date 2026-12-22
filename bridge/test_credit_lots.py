#!/usr/bin/env python3
"""Which compute units expire first (credit_lots.py), and auth_status keeping it. Offline."""
from __future__ import annotations

import contextlib
import datetime
import io
import json
import sys
import tempfile
import types
import unittest
from pathlib import Path
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parent))

import colab_yoga_bridge as cb  # noqa: E402
import credit_lots as cl  # noqa: E402

DAY = 86400.0
T0 = 1_800_000_000.0


def fold(readings, book=None):
    for day, balance in readings:
        book = cl.observe(book, T0 + day * DAY, balance)
    return book


def left(book):
    return [(round((x["expires"] - T0) / DAY, 3), round(x["left"], 3)) for x in book["lots"]]


class ObserveTests(unittest.TestCase):
    def test_what_was_there_first_expires_within_90_days_of_the_first_reading(self) -> None:
        book = fold([(0, 300.0)])
        self.assertEqual(left(book), [(90, 300)])
        self.assertEqual(book["lots"][0]["after"], 0)
        self.assertEqual(fold([(0, 0.0)])["lots"], [])

    def test_a_rise_is_a_lot_dated_from_the_reading_before(self) -> None:
        book = fold([(0, 300.0), (10, 300.0), (11, 800.0)])
        self.assertEqual(left(book), [(90, 300), (100, 500)])
        self.assertEqual((book["lots"][1]["after"], book["lots"][1]["seen"]), (T0 + 10 * DAY, T0 + 11 * DAY))

    def test_use_comes_off_the_soonest_and_runs_into_the_next(self) -> None:
        book = fold([(0, 300.0), (10, 800.0), (11, 700.0)])
        self.assertEqual(left(book), [(90, 200), (90, 500)])
        self.assertEqual(left(fold([(12, 450.0)], book)), [(90, 450)])

    def test_the_lots_always_add_up_to_the_balance(self) -> None:
        book = None
        for i, bal in enumerate([500, 499.2, 480, 980, 979.99, 980.4, 3480.4, 12, 0, 100]):
            book = cl.observe(book, T0 + i * DAY, float(bal))
            self.assertAlmostEqual(sum(x["left"] for x in book["lots"]), bal, places=6)

    def test_a_small_rise_corrects_the_newest_lot(self) -> None:
        self.assertEqual(left(fold([(0, 300.0), (10, 800.0), (11, 800.5)])), [(90, 300), (90, 500.5)])

    def test_the_same_reading_twice_changes_nothing(self) -> None:
        self.assertEqual(left(fold([(0, 300.0), (10, 800.0), (10, 800.0)])), left(fold([(0, 300.0), (10, 800.0)])))

    def test_an_arrival_that_hides_an_expiry_is_still_seen(self) -> None:
        # Away from day 80 to day 95: 500 expired, 500 arrived, the balance reads the same.
        book = fold([(0, 0.0), (1, 500.0), (80, 500.0), (95, 500.0)])
        self.assertEqual(left(book), [(170, 500)])

    def test_the_rest_of_a_lot_that_is_over_goes_to_the_next_not_to_a_new_date(self) -> None:
        # 80 used in the night 500 arrived: the arrival reads as 420, and 80 too many stay on the old lot.
        book = fold([(0, 0.0), (0, 500.0), (28, 500.0), (29, 920.0)])
        book = fold([(29 + i / 2, 920.0) for i in range(1, 123)], book)  # day 90 takes only 420
        self.assertEqual(left(fold([(90.5, 500.0), (91, 500.0), (92.5, 500.0)], book)), [(118, 500)])

    def test_an_arrival_over_the_weekend_of_an_expiry_is_dated_from_before_it(self) -> None:
        book = fold([(0, 0.0), (0, 500.0), (30, 1000.0), (89, 1000.0), (91, 1000.0), (91.5, 1000.0), (92.5, 1000.0)])
        self.assertEqual(left(book), [(90, 500), (179, 500)])

    def test_a_reading_overtaken_by_a_newer_one_is_ignored(self) -> None:
        book = fold([(0, 500.0), (1, 1000.0)])
        self.assertEqual(cl.observe(book, T0 + DAY - 5, 500.0), book)

    def test_a_lot_colab_takes_away_late_is_not_taken_for_a_new_one(self) -> None:
        book = fold([(0, 0.0), (1, 500.0), (91.5, 500.0)])
        self.assertEqual(left(book), [(90, 500)])
        self.assertEqual(fold([(91.6, 0.0)], book)["lots"], [])


class ToldTests(unittest.TestCase):
    def test_the_balance_is_what_is_left_of_the_newest(self) -> None:
        book = cl.told(T0, 1100.0, [(T0 - 60 * DAY, 500.0), (T0 - DAY, 500.0), (T0 - 30 * DAY, 500.0)])
        self.assertEqual(left(book), [(30, 100), (60, 500), (89, 500)])

    def test_more_than_they_hold_came_before_them(self) -> None:
        book = cl.told(T0, 700.0, [(T0 - 30 * DAY, 500.0)])
        self.assertEqual(left(book), [(60, 200), (60, 500)])
        self.assertEqual(book["lots"][0]["after"], 0)
        self.assertEqual(left(cl.observe(book, T0 + DAY, 600.0)), [(60, 100), (60, 500)])

    def test_what_cannot_be_is_refused(self) -> None:
        for arrivals in ([], [(T0 + 1, 5.0)], [(T0 - 90 * DAY, 5.0)], [(T0 - 1, 0.0)], [(T0 - 1, float("nan"))]):
            with self.assertRaises(ValueError):
                cl.told(T0, 10.0, arrivals)

    def test_parse(self) -> None:
        self.assertEqual(cl.parse("2026-01-31=500"), (datetime.datetime(2026, 1, 31).timestamp(), 500.0))
        self.assertEqual(cl.parse("2026-01-31T16:30=5.5"), (datetime.datetime(2026, 1, 31, 16, 30).timestamp(), 5.5))
        for bad in ("2026-01-31", "500", "yesterday=5", "2026-01-31=lots", "=5"):
            with self.assertRaises(ValueError):
                cl.parse(bad)


class BridgeTests(unittest.TestCase):
    def setUp(self) -> None:
        self.dir = Path(tempfile.mkdtemp())
        self.balance, self.email = 300.0, "me@example.com"
        info = lambda: types.SimpleNamespace(paid_compute_units_balance=self.balance, consumption_rate_hourly=0.0,
                                             assignments_count=0)
        for name, val in {
            "ledger_state_path": lambda: str(self.dir / "ledger.json"),
            "state": types.SimpleNamespace(client=types.SimpleNamespace(get_consumption_user_info=info)),
            "_has_valid_token": lambda: True,
            "_safe_sync_sessions": lambda: ({}, []),
            "_get_account_email": lambda: self.email,
        }.items():
            p = mock.patch.object(cb, name, val)
            p.start()
            self.addCleanup(p.stop)

    def status(self) -> dict:
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            cb.cmd_auth_status()
        return json.loads(out.getvalue())

    def test_auth_status_keeps_the_lots_of_each_account(self) -> None:
        self.assertEqual([x["left"] for x in self.status()["credits"]], [300])
        self.balance = 800.0
        self.assertEqual([x["left"] for x in self.status()["credits"]], [300, 500])
        self.balance, self.email = 40.0, "other@example.com"
        self.assertEqual([x["left"] for x in self.status()["credits"]], [40])
        self.balance, self.email = 790.0, "me@example.com"
        self.assertEqual([x["left"] for x in self.status()["credits"]], [290, 500])
        self.assertNotIn("example.com", (self.dir / "credits.json").read_text(encoding="utf-8"))

    def test_an_unknown_account_records_nothing(self) -> None:
        self.email = ""
        self.assertEqual(self.status()["credits"], [])
        self.assertFalse((self.dir / "credits.json").exists())

    def test_a_broken_file_is_set_aside_and_the_status_still_answers(self) -> None:
        for text in ("{", "[]", '{"accounts": 3}'):
            (self.dir / "credits.json").write_text(text, encoding="utf-8")
            answer = self.status()
            self.assertTrue(answer["ok"])
            self.assertEqual([x["left"] for x in answer["credits"]], [300])
            self.assertEqual((self.dir / "credits.json.bad").read_text(encoding="utf-8"), text)

    def test_told_arrivals_replace_the_guess(self) -> None:
        self.status()
        day = lambda n: (datetime.date.today() - datetime.timedelta(days=n)).isoformat()
        done = cb.cmd_credits([f"{day(40)}=250", f"{day(10)}=200"])
        self.assertTrue(done["ok"], done)
        self.assertEqual([x["left"] for x in done["credits"]], [100, 200])
        self.assertEqual([x["left"] for x in self.status()["credits"]], [100, 200])
        before = (self.dir / "credits.json").read_text(encoding="utf-8")
        self.assertFalse(cb.cmd_credits([f"{day(200)}=250"])["ok"])
        self.assertEqual((self.dir / "credits.json").read_text(encoding="utf-8"), before)


if __name__ == "__main__":
    unittest.main()
