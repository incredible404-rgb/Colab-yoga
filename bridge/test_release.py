#!/usr/bin/env python3
"""`stop_all`: every machine goes back, a refused one is asked for again, and nothing is asked twice
that was granted. Offline: the account is a stand-in, the files are real."""
from __future__ import annotations

import contextlib
import io
import json
import sys
import tempfile
import threading
import types
import unittest
from pathlib import Path
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parent))

import books  # noqa: E402
import colab_yoga_bridge as cb  # noqa: E402


class StopAllTests(unittest.TestCase):
    def setUp(self) -> None:
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.addCleanup(books._kept.clear)
        self.dir = Path(tmp.name)
        self.named, self.live = ["vm1"], ["vm1"]
        self.refusals: dict = {}  # endpoint -> how many times Colab says no
        self.asked, self.removed, self.mcp, self.balance = [], [], [], 100.0
        self.before_answer = lambda endpoint: None

        def unassign(endpoint):
            self.asked.append(endpoint)
            self.before_answer(endpoint)
            if self.refusals.get(endpoint, 0) > 0:
                self.refusals[endpoint] -= 1
                raise OSError("offline")
            if endpoint in self.live:
                self.live.remove(endpoint)

        def info():
            return types.SimpleNamespace(paid_compute_units_balance=self.balance, assignments_count=len(self.live),
                                         consumption_rate_hourly=10.05 * len(self.live))
        state = types.SimpleNamespace(
            sync_sessions=lambda: ({e: types.SimpleNamespace(name=e, endpoint=e) for e in self.named},
                                   [types.SimpleNamespace(endpoint=e) for e in self.live]),
            store=types.SimpleNamespace(remove=self.removed.append),
            client=types.SimpleNamespace(unassign=unassign, get_consumption_user_info=info))
        for name, value in {
            "state": state, "_has_valid_token": lambda: True, "_colab_yoga_config_dir": lambda: str(self.dir),
            "ledger_state_path": lambda: str(self.dir / "ledger.json"), "_stop_cli_keepers": lambda: None,
            "_ACCOUNT_ID": "", "stop_local_mcp": lambda: self.mcp.append(1),
            "ColabRuntime": mock.Mock(side_effect=AssertionError("nothing to say to the kernel")),
        }.items():
            self.enterContext(mock.patch.object(cb, name, value))
        self.enterContext(mock.patch.object(cb.time, "sleep", lambda s: None))

    def stop(self) -> dict:
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            cb.cmd_stop_all()
        return json.loads(out.getvalue())

    def test_a_machine_is_released_once(self) -> None:
        answer = self.stop()
        self.assertEqual((self.asked, self.removed, self.mcp), (["vm1"], ["vm1"], [1]))
        self.assertEqual((answer["ok"], answer["stopped_count"], answer["active_assignments"]), (True, 1, 0))
        self.assertIn("已彻底释放全部云端实例", answer["message"])

    def test_one_that_failed_is_tried_once_more(self) -> None:
        self.named, self.live, self.refusals = ["vm1"], ["vm1", "web"], {"vm1": 1, "web": 1}
        self.assertEqual((self.stop()["stopped_count"], sorted(self.asked), self.live), (2, ["vm1", "vm1", "web", "web"], []))

    def test_one_that_cannot_be_released_is_not_said_to_be(self) -> None:
        self.live, self.refusals = ["vm1", "vm2"], {"vm1": 9}
        answer = self.stop()
        self.assertEqual((answer["stopped_count"], answer["active_assignments"], self.asked.count("vm1"), self.mcp), (1, 1, 2, []))
        self.assertNotIn("已彻底释放", answer["message"])
        self.assertIn("还有 1 台", answer["message"])
        self.assertIn("10.05 CU/小时", answer["message"])

    def test_only_confirmed_zero_can_retire_control_and_the_session(self) -> None:
        cb.save_server_token("test-token")
        self.refusals["vm1"] = 2
        self.assertEqual(self.stop()["active_assignments"], 1)
        self.assertEqual((self.removed, cb.load_server_token()), ([], "test-token"))
        with mock.patch.object(cb.state.client, "get_consumption_user_info", side_effect=OSError("offline")):
            self.assertFalse(self.stop()["ok"])
        self.assertEqual((self.removed, cb.load_server_token()), ([], "test-token"))
        self.assertEqual(self.stop()["active_assignments"], 0)
        self.assertEqual(self.removed, ["vm1"])
        self.assertFalse(cb.load_server_token())

    def test_one_that_hangs_does_not_hold_up_another(self) -> None:
        self.live = ["vm1", "vm2"]
        other = threading.Event()

        def wait(endpoint):
            if endpoint == "vm1":
                self.assertTrue(other.wait(10), "vm2 was not asked for while vm1 hung")
            other.set()
        self.before_answer = wait
        self.assertEqual((self.stop()["stopped_count"], len(self.asked)), (2, 2))

    def test_the_session_ends_as_released_by_hand_even_when_seen_gone_first(self) -> None:
        cb.ledger_record(101.0, 0, 0.0, now=cb.time.time() - 600)
        cb.ledger_record(100.5, 1, 10.05, "vm1", now=cb.time.time() - 60)
        self.live.clear()  # the server disconnected at the console's word
        cb.ledger_record(100.0, 0, 0.0, "vm1", now=cb.time.time() - 5)
        self.stop()
        rows = json.loads((self.dir / "history.json").read_text(encoding="utf-8"))["sessions"]
        self.assertEqual([(r["why"], round(r["spent"], 3)) for r in rows], [("released", 1.0)])

    def test_a_book_that_cannot_be_kept_changes_neither_answer_nor_release(self) -> None:
        with mock.patch.object(books, "_load", side_effect=RuntimeError("broken")):
            self.assertEqual((self.stop()["ok"], self.asked), (True, ["vm1"]))


if __name__ == "__main__":
    unittest.main()
