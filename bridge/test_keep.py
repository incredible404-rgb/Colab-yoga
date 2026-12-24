#!/usr/bin/env python3
"""
How long a machine is kept (keep_policy.py) and the keeper that follows it. The rule tested hardest:
a machine its owner holds is never given back by this program, whatever breaks around it. Offline:
the account, the VM and the clock are all stand-ins.
"""
from __future__ import annotations

import contextlib
import io
import itertools
import json
import sys
import tempfile
import threading
import types
import unittest
from pathlib import Path
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parent))

import colab_yoga_bridge as cb  # noqa: E402
import keep_policy as kp  # noqa: E402

NOW = 1_800_000_000.0
REAL_LEDGER_POLL = cb.ledger_poll
HOLD = {"mode": "hold", "cap_cu": None, "set_at": NOW}
IDLE = {"mode": "idle", "minutes": 30, "set_at": NOW}


class DecideTests(unittest.TestCase):
    def test_a_held_machine_is_kept_whatever_the_vm_says(self) -> None:
        vms = [None, {}] + [{"app_alive": a, "idle_remaining": r, "idle_timeout": t}
                            for a, r, t in itertools.product((True, False), (None, -1, 0, 900), (None, 0, 30))]
        for vm, silent in itertools.product(vms, (0, 60, 10 * 24 * 3600)):
            for choice in (HOLD, {**HOLD, "cap_cu": 1.0, "spent_before": 0}, None):
                self.assertEqual(kp.decide(NOW, choice, vm, NOW - silent), "beat", (choice, vm, silent))

    def test_until_its_time_and_not_before(self) -> None:
        c = {"mode": "until", "until": NOW, "set_at": NOW - 1}
        for vm in (None, {"app_alive": True, "idle_remaining": 0, "idle_timeout": 30}):
            self.assertEqual(kp.decide(NOW - 1, c, vm, 0), "beat")
            self.assertEqual(kp.decide(NOW, c, vm, NOW), "release")

    def test_idle_goes_by_the_vm_once_it_counts_by_the_same_minutes(self) -> None:
        vm = {"app_alive": True, "idle_remaining": 0, "idle_timeout": 30}
        self.assertEqual(kp.decide(NOW, IDLE, vm, NOW), "release")
        self.assertEqual(kp.decide(NOW, IDLE, {**vm, "idle_remaining": 5}, NOW), "beat")
        self.assertEqual(kp.decide(NOW, {**IDLE, "minutes": 60}, vm, NOW), "beat", "a server just restarted has its own default")
        self.assertEqual(kp.decide(NOW, IDLE, None, NOW - 60), "beat")
        self.assertEqual(kp.decide(NOW, IDLE, {"app_alive": False}, NOW - kp.SERVER_GRACE_S - 1), "stop")


class ChoiceTests(unittest.TestCase):
    def test_only_what_makes_sense_is_taken(self) -> None:
        self.assertEqual(kp.choice("idle", NOW)["minutes"], 30)
        self.assertEqual(kp.choice("hold", NOW, cap_cu=150)["cap_cu"], 150)
        self.assertIsNone(kp.choice("hold", NOW)["cap_cu"])
        self.assertEqual(kp.choice("until", NOW, until=NOW + 3600)["until"], NOW + 3600)
        for args in ({"mode": "idle", "minutes": 0}, {"mode": "idle", "minutes": 31}, {"mode": "until"},
                     {"mode": "until", "until": NOW - 5}, {"mode": "until", "until": float("nan")},
                     {"mode": "until", "until": NOW * 1000}, {"mode": "hold", "cap_cu": 0}, {"mode": "hold", "cap_cu": -1},
                     {"mode": "hold", "cap_cu": float("inf")}, {"mode": "forever"}):
            with self.assertRaises(ValueError, msg=args):
                kp.choice(now=NOW, **args)

    def test_a_stored_choice_that_says_nothing_usable_counts_as_none(self) -> None:
        for c in (None, {}, "hold", {"mode": "idle"}, {"mode": "idle", "minutes": 7}, {"mode": "until", "until": "x"}, {"mode": "x"}):
            self.assertIsNone(kp.of({"machines": {"vm": c}}, "vm"), c)

    def test_a_machine_from_before_is_taken_as_it_was_set(self) -> None:
        self.assertEqual(kp.adopted(0, NOW)["mode"], "hold")
        self.assertEqual(kp.adopted(60, NOW)["minutes"], 60)
        self.assertIsNone(kp.adopted(None, NOW))

    def test_the_file(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            path = str(Path(tmp) / "keep.json")
            self.assertEqual(kp.load(path), {"machines": {}, "next": None})
            kp.save(path, {"machines": {"vm": HOLD}, "next": None})
            self.assertEqual(kp.of(kp.load(path), "vm"), HOLD)
            for bad in ("", "[]", '{"machines": 1}'):
                Path(path).write_text(bad, encoding="utf-8")
                with self.assertRaises(ValueError):
                    kp.load(path)


class ReminderTests(unittest.TestCase):
    def kinds(self, now, choice, facts, sent=None):
        return [r["key"].split(":")[0] + ":" + r["key"].split(":")[-1] for r in kp.due(now, choice, facts, sent if sent is not None else {})]

    def test_the_line_in_cu_counts_from_when_it_was_set_and_repeats(self) -> None:
        c = {**HOLD, "cap_cu": 100, "spent_before": 40}
        self.assertEqual(self.kinds(NOW, c, {"spent": 139}), [])
        self.assertEqual(self.kinds(NOW, c, {"spent": 140}), ["cap:0"])
        self.assertEqual(self.kinds(NOW, c, {"spent": 189}), ["cap:0"])
        self.assertEqual(self.kinds(NOW, c, {"spent": 190}), ["cap:1"])
        body = kp.due(NOW, c, {"spent": 140, "rate": 12.3}, {})[0]["body"]
        self.assertIn("不会自动释放", body)

    def test_an_unused_machine_is_mentioned_less_and_less_often(self) -> None:
        sent, told = {}, []
        for minute in range(0, 20 * 60, 5):
            for r in kp.due(NOW + minute * 60, HOLD, {"last_active": NOW, "spent": 1}, sent):
                sent[r["key"]] = 1
                told.append(minute // 60)
        self.assertEqual(told, [1, 2, 4, 8, 16])
        self.assertEqual(self.kinds(NOW + 90 * 60, HOLD, {"last_active": NOW + 60 * 60}), [], "used since: it starts over")
        self.assertEqual(self.kinds(NOW + 90 * 60, IDLE, {"last_active": NOW}), [], "idle mode releases by itself")
        self.assertEqual(self.kinds(NOW + 90 * 60, HOLD, {"last_active": None}), [], "nothing is said that is not known")

    def test_a_pc_that_slept_wakes_to_one_reminder_of_a_kind(self) -> None:
        keys = self.kinds(NOW + 30 * 3600, HOLD, {"last_active": NOW, "since": NOW, "spent": 300})
        self.assertEqual(keys, ["unused:16", "life:23"])

    def test_before_the_time_set(self) -> None:
        c = {"mode": "until", "until": NOW + 3600, "set_at": NOW}
        self.assertEqual([self.kinds(NOW + m * 60, c, {}) for m in (0, 29, 31, 51, 61)], [[], [], ["until:30"], ["until:10"], []])

    def test_numbers_only_grow_and_the_list_stays_short(self) -> None:
        book = kp.reminders_load("no such file")
        for i in range(30):
            kp.record(book, "vm", [{"key": f"k{i}", "kind": "cap", "title": "t", "body": "b"}], NOW)
        ids = [x["id"] for x in book["items"]]
        self.assertEqual(ids, sorted(set(ids)))
        self.assertEqual(len(ids), kp.KEEP_ITEMS)


class Case(unittest.TestCase):
    """The keeper on a clock of its own with one machine; `vm` says what it answers at a time."""

    def setUp(self) -> None:
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.dir = Path(tmp.name)
        self.now, self.gone_at = NOW, NOW + 5 * 3600
        self.released, self.told, self.revived, self.beats, self.opened = [], [], [], 0, 0
        self.killed, self.listens, self.guards, self.keepers = 0, True, [], []
        self.vm = lambda t: {"app_alive": True, "idle_remaining": 900, "idle_timeout": 30, "idle_seconds": 5}
        sess = types.SimpleNamespace(name="easycolab", endpoint="vm1", token="", url="", token_expires_at=None)
        proxy = types.SimpleNamespace(token="t", url="u", expires_at=lambda: None)

        def sleep(s):
            self.now += max(0.05, s)

        def sync(with_status=False):
            live = [] if self.now >= self.gone_at else [types.SimpleNamespace(endpoint="vm1", runtime_proxy_info=proxy)]
            return {"easycolab": sess}, live, True

        def execute(s, code, timeout=40):
            if "EC_IDLE:" in code:
                minutes, kill = code.split("_m, _kill = ")[1].split("\n")[0].split(", ")
                self.told.append(int(minutes))
                self.killed += kill == "True"
                return [{"text": "EC_IDLE:" + json.dumps({"ok": self.listens})}]
            if "EC_KEEPER:" in code:
                self.beats += 1
                answer = self.vm(self.now - NOW)
                if isinstance(answer, Exception):
                    raise answer
                return [{"text": "EC_KEEPER:" + json.dumps(answer)}]
            self.revived.append(self.now - NOW)
            return [{"text": "WAKE_URL: https://new"}]

        def unassign(ep):
            self.released.append((ep, self.now - NOW))
            self.gone_at = self.now

        def opened():
            self.opened += 1

        to_disk = cb._keeper_save

        def keeper_save(st):  # of a day's three thousand beats the disk sees the first hundred and the last
            if st["beats"] + st["beat_fails"] <= 100 or st["exit_reason"]:
                to_disk(st)
        for name, value in {
            "_colab_yoga_config_dir": lambda: str(self.dir), "_has_valid_token": lambda: True, "_safe_sync_sessions": sync,
            "_track_a_covers": lambda ep: False, "_exec_on_session": execute, "_tfe_keep_alive": lambda ep: None,
            "local_mcp_script_path": lambda: None, "local_mcp_tunnel_configured": lambda: False, "ledger_poll": lambda ep="": None,
            "ensure_keeper": lambda: self.keepers.append(1) or "running", "_open_console_in_tray": opened, "_keeper_save": keeper_save, "guard_install": lambda: self.guards.append("set"), "guard_remove": lambda: self.guards.append("gone"),
            "state": types.SimpleNamespace(store=types.SimpleNamespace(add=lambda s: None), prune_session=lambda n: None,
                                           client=types.SimpleNamespace(unassign=unassign)),
        }.items():
            p = mock.patch.object(cb, name, value)
            p.start()
            self.addCleanup(p.stop)
        for name, value in {"time": lambda: self.now, "sleep": sleep}.items():
            p = mock.patch.object(cb.time, name, value)
            p.start()
            self.addCleanup(p.stop)

    def keep(self, choice) -> None:
        kp.save(cb.keep_path(), {"machines": {"vm1": choice}, "next": None})

    def run_keeper(self) -> dict:
        cb.cmd_keeper()
        return json.loads((self.dir / "keeper.json").read_text(encoding="utf-8"))

    def said(self) -> list:
        return [x["kind"] for x in kp.reminders_load(cb.reminders_path())["items"]]


class KeeperTests(Case):
    def test_a_held_machine_outlives_its_server(self) -> None:
        self.keep(HOLD)
        self.gone_at = NOW + 26 * 3600  # past the day at which the keeper used to stop
        self.vm = lambda t: {"app_alive": False, "status_error": "URLError"} if t > 600 else {
            "app_alive": True, "idle_remaining": -1, "idle_timeout": 0, "idle_seconds": 5}
        st = self.run_keeper()
        self.assertEqual((self.released, st["exit_reason"]), ([], "no_assignment"), "only Colab ended it")
        self.assertGreater(self.beats, 26 * 3600 / 40)
        self.assertTrue(630 <= self.revived[0] <= 720, self.revived[:4])
        gaps = [b - a for a, b in zip(self.revived, self.revived[1:])]
        self.assertGreaterEqual(min(gaps), 90)
        self.assertGreaterEqual(min(gaps[2:]), 1800, "a server that stays dead is not started forever")
        self.assertEqual(set(self.told), {0}, "a server started again is told not to release")

    def test_a_held_machine_outlives_the_network(self) -> None:
        self.keep(HOLD)
        self.vm = lambda t: OSError("offline") if 3600 < t < 7200 else {"app_alive": True, "idle_remaining": -1, "idle_timeout": 0, "idle_seconds": 5}
        self.run_keeper()
        self.assertEqual((self.released, self.revived), ([], []), "an unreachable machine is not a dead server")
        self.assertIn("silent", self.said())

    def test_a_server_with_its_own_idea_is_told(self) -> None:
        self.keep(HOLD)
        self.vm = lambda t: {"app_alive": True, "idle_seconds": 5, **(
            {"idle_remaining": -1, "idle_timeout": 0} if self.told else {"idle_remaining": 0, "idle_timeout": 30})}
        self.run_keeper()
        self.assertEqual((self.told, self.released), ([0], []))

    def test_a_machine_from_before_with_the_release_off_is_held(self) -> None:
        self.vm = lambda t: {"app_alive": True, "idle_remaining": -1, "idle_timeout": 0}  # server 1.2.0
        self.run_keeper()
        self.assertEqual((self.released, self.told), ([], []))
        self.assertEqual(kp.of(kp.load(cb.keep_path()), "vm1")["mode"], "hold")
        self.assertNotIn("unused", self.said(), "that server does not say when it was last used")

    def test_a_choice_that_cannot_be_read_releases_nothing(self) -> None:
        Path(cb.keep_path()).write_text("{", encoding="utf-8")
        self.vm = lambda t: {"app_alive": True, "idle_remaining": 0, "idle_timeout": 30}
        self.run_keeper()
        self.assertEqual((self.released, self.told), ([], []))
        self.assertEqual(Path(cb.keep_path()).read_text(encoding="utf-8"), "{", "nor is it written over")

    def test_a_choice_made_during_a_failing_beat_is_followed(self) -> None:
        self.keep({"mode": "until", "until": NOW + 3600, "set_at": NOW})
        self.gone_at = NOW + 2 * 3600

        def vm(t):
            if t > 3540:
                self.now += 90
                self.keep(HOLD)
                return OSError("timed out")
            return {"app_alive": True, "idle_remaining": -1, "idle_timeout": 0}
        self.vm = vm
        self.run_keeper()
        self.assertEqual(self.released, [])

    def test_a_file_held_for_a_moment_does_not_end_the_keeper(self) -> None:
        self.gone_at = NOW + 1800
        self.vm = lambda t: {"app_alive": True, "idle_remaining": -1, "idle_timeout": 0}
        store, tries = cb._store_choice, []

        def held(*args):
            tries.append(1)
            if len(tries) < 3:
                raise PermissionError("in use")
            store(*args)
        with mock.patch.object(cb, "_store_choice", held):
            self.assertEqual(self.run_keeper()["exit_reason"], "no_assignment")
        self.assertEqual((len(tries), cb._choice_of("vm1")["mode"], self.released), (3, "hold", []))

    def test_going_back_to_idle_reaches_the_server_beside_the_other_daemon(self) -> None:
        self.keep(IDLE)
        self.gone_at = NOW + 1800
        self.vm = lambda t: {"app_alive": True, "idle_remaining": -1, "idle_timeout": 0}
        with mock.patch.object(cb, "_track_a_covers", lambda ep: True):
            self.run_keeper()
        self.assertIn(30, self.told)

    def test_until_releases_on_time_and_says_so(self) -> None:
        self.keep({"mode": "until", "until": NOW + 2 * 3600, "set_at": NOW, "since": NOW})
        st = self.run_keeper()
        self.assertEqual(len(self.released), 1)
        self.assertTrue(0 <= self.released[0][1] - 7200 <= 31, self.released)
        self.assertEqual(st["exit_reason"], "until_release")
        self.assertEqual(self.said(), ["until", "until", "ended"])
        self.assertEqual(self.opened, 3)

    def test_idle_releases_as_before(self) -> None:
        self.keep(IDLE)
        self.vm = lambda t: {"app_alive": True, "idle_remaining": max(0, 1800 - t), "idle_timeout": 30, "idle_seconds": t}
        st = self.run_keeper()
        self.assertEqual((len(self.released), st["exit_reason"], self.said()), (1, "idle_release", ["ended"]))

    def test_a_server_that_will_not_be_told_never_gets_to_release_a_held_machine(self) -> None:
        self.keep(HOLD)
        self.listens = False
        self.vm = lambda t: {"app_alive": True, "idle_remaining": max(0, 1800 - t), "idle_timeout": 30} if not self.killed else {"app_alive": False}
        self.gone_at = NOW + 3600
        self.run_keeper()
        self.assertEqual(self.released, [])
        self.assertGreaterEqual(self.killed, 1, "stopped in its last ten minutes")
        self.assertTrue(self.revived)

    def test_the_other_projects_daemon_does_not_keep_the_choice_from_the_server(self) -> None:
        self.keep(HOLD)
        with mock.patch.object(cb, "_track_a_covers", lambda ep: True):
            self.run_keeper()
        self.assertEqual((set(self.told), self.released), ({0}, []))

    def test_idle_mode_does_not_bill_on_with_a_dead_server(self) -> None:
        self.keep(IDLE)
        self.gone_at = NOW + 26 * 3600
        self.vm = lambda t: {"app_alive": False}
        st = self.run_keeper()
        self.assertEqual(st["exit_reason"], "server_unreachable")
        self.assertLess(self.now - NOW, 3600)
        self.assertEqual(self.guards[-1], "gone", "the task would start it all over")

    def test_idle_mode_does_not_bill_on_with_a_server_that_keeps_dying(self) -> None:
        self.keep(IDLE)
        self.gone_at = NOW + 26 * 3600

        def vm(t):  # up for five minutes after each start, its idle clock new every time
            since = t - (self.revived[-1] if self.revived else 0)
            return {"app_alive": True, "idle_remaining": 1800 - since, "idle_timeout": 30} if since < 300 else {"app_alive": False}
        self.vm = vm
        st = self.run_keeper()
        self.assertEqual((st["exit_reason"], len(self.revived)), ("server_unreachable", 3))
        self.assertLess(self.now - NOW, 3 * 3600)

    def test_the_guard_is_renewed_while_there_is_a_machine(self) -> None:
        self.keep(HOLD)
        self.gone_at = NOW + 26 * 3600
        self.vm = lambda t: {"app_alive": True, "idle_remaining": -1, "idle_timeout": 0, "idle_seconds": 5}
        self.run_keeper()
        self.assertEqual(self.guards, ["set"] * 3 + ["gone"])

    def test_a_wake_restarts_the_server_itself(self) -> None:
        self.keep(HOLD)
        self.gone_at = NOW + 3600
        self.vm = lambda t: {"app_alive": False}
        with mock.patch.object(cb, "_waking", lambda: True):
            self.run_keeper()
        self.assertEqual(self.revived, [])


class HistoryTests(Case):
    """What a keeper leaves in history.json, with the ledger read for real."""

    def setUp(self) -> None:
        super().setUp()
        self.use = {"busy_s": 0, "loading_s": 60, "idle_s": 0}
        self.vm = lambda t: {"app_alive": True, "idle_remaining": max(0, 1800 - t), "idle_timeout": 30, "idle_seconds": t,
                             "use": {**self.use, "idle_s": int(t)}}
        self.reads = 0

        def info():
            self.reads += 1
            here = self.now < self.gone_at
            settled = int(min(self.now, self.gone_at) - NOW) // 300
            return types.SimpleNamespace(paid_compute_units_balance=500 - settled * 10.05 / 12, assignments_count=int(here),
                                         consumption_rate_hourly=10.05 if here else 0)
        cb.state.client.get_consumption_user_info = info
        unassign = cb.state.client.unassign

        def takes_a_second(endpoint):
            unassign(endpoint)
            self.now += 1
        cb.state.client.unassign = takes_a_second
        p = mock.patch.object(cb, "ledger_poll", REAL_LEDGER_POLL)
        p.start()
        self.addCleanup(p.stop)
        cb.ledger_record(500.0, 0, 0.0, now=NOW - 1)

    def row(self) -> dict:
        rows = json.loads((self.dir / "history.json").read_text(encoding="utf-8"))["sessions"]
        self.assertEqual(len(rows), 1, rows)
        return rows[0]

    def test_a_machine_it_released(self) -> None:
        self.keep(IDLE)
        self.run_keeper()
        row = self.row()
        self.assertEqual((row["why"], row["end"]), ("idle_release", NOW + self.released[0][1] + 1))
        self.assertTrue(1700 <= row["use"]["idle_s"] <= 1830, row)
        self.assertGreater(row["spent"], 4)

    def test_a_machine_that_went_by_itself(self) -> None:
        for choice, slept, why in ((IDLE, 0, "idle_release"), (HOLD, 0, "no_assignment"), (HOLD, 3 * 3600, "")):
            with self.subTest(why=why):
                self.setUp()
                self.keep(choice)
                self.gone_at = NOW + 1750
                beat = self.vm

                def vm(t):
                    if t > 1700 and slept:
                        self.now += slept
                        raise OSError("the PC slept, and the line is gone")
                    return beat(t)
                self.vm = vm
                self.run_keeper()
                self.assertEqual((self.row()["why"], self.released), (why, []))

    def test_an_old_server_counts_nothing_and_the_rest_is_as_ever(self) -> None:
        self.keep(IDLE)
        beat = self.vm
        self.vm = lambda t: {k: v for k, v in beat(t).items() if k != "use"}
        self.assertEqual(self.run_keeper()["exit_reason"], "idle_release")
        self.assertNotIn("use", self.row())

    def test_use_no_server_can_have_counted_is_not_written(self) -> None:
        for use in ({"busy_s": -1, "loading_s": 0, "idle_s": 0}, {"busy_s": "9", "loading_s": 0, "idle_s": 0}, {"busy_s": 9}):
            with self.subTest(use=use):
                self.setUp()
                self.keep(IDLE)
                beat = self.vm
                self.vm = lambda t: {**beat(t), "use": use}
                self.assertEqual((self.run_keeper()["exit_reason"], self.row()["why"]), ("idle_release", "idle_release"))
                self.assertNotIn("use", self.row())
                self.assertNotIn("busy_s", (self.dir / "book.json").read_text(encoding="utf-8"))

    def test_an_hour_without_news_writes_little(self) -> None:
        self.keep(HOLD)
        self.gone_at = NOW + 3600
        self.vm = lambda t: {"app_alive": True, "idle_remaining": -1, "idle_timeout": 0,
                             "idle_seconds": t * 0.99}  # two clocks never run alike
        stored, writes, real = [], [], cb.json_file.replace
        cb.state.store.add = stored.append

        def replace(path, *args, **kw):
            writes.append(Path(path).name)
            real(path, *args, **kw)
        with mock.patch.object(cb.json_file, "replace", replace):
            self.run_keeper()
        self.assertGreaterEqual(self.reads, 235, "the balance is asked for as often as ever")
        self.assertLessEqual(writes.count("ledger.json"), 3600 / 45 + 12)  # and the twelve charges
        self.assertLessEqual(writes.count("reminders.json"), 6)
        self.assertEqual(len(stored), 1)


class ChoosingTests(Case):
    def cli(self, *argv) -> dict:
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            cb.main(["keep", *argv])
        return json.loads(out.getvalue())

    def test_the_choice_for_the_next_machine_is_used_once(self) -> None:
        self.assertTrue(self.cli("hold", "--cap", "150")["ok"])
        cb._bind_choice("a")
        self.assertEqual(cb._choice_of("a")["mode"], "hold")
        self.assertEqual(cb._choice_of("a")["since"], NOW)
        cb._bind_choice("b")
        self.assertEqual((cb._choice_of("b")["mode"], cb._choice_of("b")["minutes"], cb._choice_of("a")), ("idle", 30, None))

    def test_a_time_that_went_by_and_a_release_once_turned_off_give_the_default(self) -> None:
        (self.dir / "settings.json").write_text('{"idleTimeoutMinutes": 0}', encoding="utf-8")
        self.cli("until", "--until", str(NOW + 600))
        self.now += 3600
        cb._bind_choice("a")
        self.assertEqual((cb._choice_of("a")["mode"], cb._choice_of("a")["minutes"]), ("idle", 30))
        (self.dir / "settings.json").write_text('{"idleTimeoutMinutes": 60}', encoding="utf-8")
        cb._bind_choice("b")
        self.assertEqual(cb._choice_of("b")["minutes"], 60)

    def test_changing_it_keeps_the_age_and_counts_cu_from_here(self) -> None:
        cb._bind_choice("a")
        self.now += 100
        with mock.patch.object(cb, "_spent_on", lambda ep: (33.0, NOW, 12.0)):
            c = self.cli("hold", "--endpoint", "a", "--cap", "50")["choice"]
        self.assertEqual((c["since"], c["spent_before"], c["cap_cu"]), (NOW, 33.0, 50.0))
        self.assertTrue(self.keepers, "a keeper that gave up on it is there again")
        self.assertFalse(self.cli("until", "--endpoint", "a", "--until", "5")["ok"])
        self.assertEqual(cb._choice_of("a")["mode"], "hold", "a refused choice changes nothing")


class WakeTests(Case):
    """What a wake does with a machine it got, or found, and how long that is to be kept."""

    def setUp(self) -> None:
        super().setUp()
        self.uploads, self.boots, self.kept_alive = {}, [], 0
        self.fresh = types.SimpleNamespace(name="easycolab", endpoint="new", accelerator="G4", url="u", token="t", kernel_id=None, session_id=None)

        self.refused, self.on_upload, self.at_boot = set(), lambda dst: None, set()
        runners = self.dir / "colab_kernel_runners.json"  # never the one of this PC
        runners.write_text("{}", encoding="utf-8")
        self.enterContext(mock.patch.object(cb, "resolve_runners_path", lambda: str(runners)))

        def upload(src, dst):
            self.on_upload(dst)
            if dst in self.refused:
                raise OSError("reset")
            self.uploads[dst] = Path(src).read_text(encoding="utf-8", errors="replace")[:80]
        test = self

        class Runtime:
            def __init__(self, *a, **kw):
                pass

            def execute_code(self, code, allow_stdin, output_hook, timeout):
                test.at_boot = set(test.uploads)
                step = test.boots.pop(0)
                if step != "dies first":
                    output_hook({"text": "WAKE_URL:https://x"})
                if step != "up":
                    raise OSError("connection lost")
                return []

            def stop(self, shutdown_kernel):
                pass

        def keeper():
            self.kept_alive += 1
            return "running"
        for name, value in {"_allocate_fresh_session": lambda *a: self.fresh, "_wait_for_runtime_ready": lambda s, timeout_s=0: True,
                            "ContentsClient": lambda s: types.SimpleNamespace(upload=upload), "ColabRuntime": Runtime, "ensure_keeper": keeper,
                            "_release_fresh_session": lambda s, stopped=False: self.released.append(s.endpoint) or ""}.items():
            p = mock.patch.object(cb, name, value)
            p.start()
            self.addCleanup(p.stop)
        cb.state.history = None

    def wake(self, *boots, gpu="G4", **kw) -> tuple[bool, str]:
        self.boots = list(boots)
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            ok = cb.cmd_wake(gpu, **kw)
        return ok, out.getvalue()

    def alone(self) -> None:
        p = mock.patch.object(cb, "_safe_sync_sessions", lambda with_status=False: ({}, [], True))
        p.start()
        self.addCleanup(p.stop)

    def test_a_new_machine_starts_with_what_was_chosen_for_it(self) -> None:
        self.alone()
        cb.cmd_keep("hold", cap_cu=150)
        ok, said = self.wake("up")
        self.assertTrue(ok)
        self.assertEqual(said.count('WAKE_MACHINE:{"endpoint": "new", "accel": "G4"}'), 1)
        self.assertEqual((cb._choice_of("new")["mode"], self.uploads["content/colab_yoga_idle"]), ("hold", "0"))
        self.assertIsNone(kp.load(cb.keep_path())["next"])

    def test_a_line_that_breaks_after_the_url_costs_neither_machine_nor_choice(self) -> None:
        self.alone()
        for boots in (("up then lost", "up"), ("up then lost", "dies first")):
            cb.cmd_keep("hold")
            ok, _ = self.wake(*boots)
            self.assertEqual((ok, cb._choice_of("new")["mode"], self.released), (True, "hold", []), boots)

    def test_a_failed_deploy_gives_back_only_what_nobody_chose_to_keep(self) -> None:
        self.alone()
        cb.cmd_keep("hold")
        ok, said = self.wake("dies first", "dies first")
        self.assertEqual((ok, self.released), (False, []))
        self.assertIn("重新部署", said)
        ok, _ = self.wake("dies first", "dies first")
        self.assertEqual((ok, self.released), (False, ["new"]))

    def test_a_wake_for_another_type_leaves_a_held_machine_alone(self) -> None:
        sess = cb._safe_sync_sessions()[0]["easycolab"]
        sess.accelerator = "H100"
        self.keep(HOLD)
        ok, said = self.wake("up")
        self.assertEqual((ok, self.released), (False, []))
        self.assertIn("设了要留着", said)
        (self.dir / "keep.json").unlink()  # woken by 0.8.0 with its release off, and not on file yet
        self.vm = lambda t: {"app_alive": True, "idle_remaining": -1, "idle_timeout": 0, "url": "https://old"}
        self.assertEqual((self.wake("up")[0], self.released), (False, []))
        (self.dir / "keep.json").write_text("{", encoding="utf-8")
        self.assertEqual((self.wake("up")[0], self.released), (False, []))

    def test_a_redeploy_keeps_the_release_off(self) -> None:
        sess = cb._safe_sync_sessions()[0]["easycolab"]
        sess.accelerator, sess.kernel_id, sess.session_id = "G4", None, None
        self.vm = lambda t: {"app_alive": True, "idle_remaining": -1, "idle_timeout": 0, "url": "https://old"}  # woken by 0.8.0
        ok, _ = self.wake("up")
        self.assertEqual((ok, cb._choice_of("vm1")["mode"], self.uploads["content/colab_yoga_idle"], self.told), (True, "hold", "0", []))
        self.assertGreaterEqual(self.kept_alive, 1, "a keeper that knows of it is there before the server goes down")

    def test_a_server_that_could_not_be_told_beforehand_is_told_once_it_runs(self) -> None:
        self.alone()
        self.refused = {"content/colab_yoga_idle"}
        cb.cmd_keep("hold")
        ok, said = self.wake("up")
        self.assertEqual((ok, self.told, self.boots), (True, [0], []))
        self.assertIn("启动后再设", said)

    def test_nothing_is_started_before_everything_it_reads_is_there(self) -> None:
        self.alone()
        together, order = threading.Barrier(4, timeout=5), []  # opens only when all but the token are under way at once

        def on_upload(dst):
            order.append(dst)
            if dst != "content/colab_yoga_token.new":
                together.wait()
        self.on_upload = on_upload
        ok, _ = self.wake("up", load="my-model")
        want = {"content/colab_yoga_server.py", "content/colab_yoga_token.new", "content/colab_yoga_idle", "content/colab_yoga_load",
                "content/colab_kernel_runners.json"}
        self.assertEqual((ok, self.at_boot & want, order[-1]), (True, want, "content/colab_yoga_token.new"))
        self.on_upload = lambda dst: None
        for missing in ("content/colab_yoga_server.py", "content/colab_yoga_token.new"):
            self.refused = {missing}
            ok, said = self.wake("up")
            self.assertEqual((ok, self.boots), (False, ["up"]), missing)
            self.assertIn("WAKE_ERROR", said)

    def test_a_failed_upload_does_not_tell_the_proxy_token(self) -> None:
        self.alone()

        def refuse(dst):
            raise OSError(f"500 Server Error for url: https://vm.invalid/api/contents/{dst}?authuser=0&colab-runtime-proxy-token=s3cret")
        self.on_upload = refuse
        ok, said = self.wake("up")
        self.assertFalse(ok)
        self.assertIn("WAKE_ERROR: 500 Server Error for url: https://vm.invalid/api/contents/content/colab_yoga_server.py", said)
        self.assertNotIn("s3cret", said)

    def test_only_a_new_machine_loads_a_model_by_itself(self) -> None:
        self.alone()
        self.assertTrue(self.wake("up", load="my-model")[0])
        self.assertEqual(self.uploads["content/colab_yoga_load"], "my-model")
        self.uploads.clear()
        self.wake("up")
        self.assertNotIn("content/colab_yoga_load", self.uploads)
        self.refused = {"content/colab_yoga_load"}
        ok, said = self.wake("up", load="my-model")
        self.assertEqual((ok, said.count("请手动加载模型")), (True, 1), "a machine that runs is worth more than this")

    def test_a_machine_that_was_there_keeps_what_it_runs(self) -> None:
        sess = cb._safe_sync_sessions()[0]["easycolab"]
        sess.accelerator, sess.kernel_id, sess.session_id = "G4", None, None
        ok, said = self.wake("up", load="my-model")
        self.assertEqual((ok, "content/colab_yoga_load" in self.uploads), (True, False))
        self.assertEqual([x for x in said.splitlines() if "不自动加载" in x], ["WAKE_LOG: 用的是原有的机器，不自动加载模型。"])

    def test_the_address_does_not_wait_for_the_local_mcp(self) -> None:
        self.alone()
        out = []

        def slow_start():
            out.append(sys.stdout.getvalue())
            return {"state": "started", "error": ""}
        with mock.patch.object(cb, "local_mcp_tunnel_configured", lambda: True), mock.patch.object(cb, "ensure_local_mcp", slow_start):
            ok, said = self.wake("up")
        self.assertIn("WAKE_URL:https://x", out[0])
        self.assertEqual((ok, said.count("WAKE_URL:")), (True, 1))

    def test_a_machine_that_never_had_a_server_was_not_set_to_stay(self) -> None:
        sess = cb._safe_sync_sessions()[0]["easycolab"]
        sess.accelerator, sess.kernel_id, sess.session_id = "G4", None, None
        self.vm = lambda t: {"app_alive": False, "url": None}
        self.wake("up")
        self.assertEqual(cb._choice_of("vm1")["mode"], "idle")
        self.keep(None)
        self.vm = lambda t: {"app_alive": False, "url": "https://old"}
        self.wake("up")
        self.assertEqual(cb._choice_of("vm1")["mode"], "hold", "one that had a server, and cannot be asked, is kept")


class VmCodeTests(unittest.TestCase):
    def run_code(self, minutes: int, answer, kill: bool) -> tuple[dict, list]:
        opener, ran, out = mock.Mock(), [], io.StringIO()
        opener.open.side_effect = answer if isinstance(answer, Exception) else None
        opener.open.return_value = io.BytesIO(json.dumps(answer if isinstance(answer, dict) else {}).encode())
        with mock.patch("urllib.request.build_opener", return_value=opener), mock.patch("builtins.open", mock.mock_open(read_data="tok")), \
                mock.patch.object(cb.subprocess, "run", lambda cmd, **kw: ran.append(cmd[0])), contextlib.redirect_stdout(out):
            exec(compile(cb._TELL_VM_CODE.replace("__MINUTES__", str(minutes)).replace("__KILL__", str(kill)), "<tell>", "exec"), {})
        return json.loads(out.getvalue()[len("EC_IDLE:"):]), ran

    def test_a_server_that_will_not_be_told_is_stopped_only_when_asked(self) -> None:
        self.assertEqual(self.run_code(0, {"idle_timeout_minutes": 0}, True), ({"ok": True}, []))
        self.assertEqual(self.run_code(0, OSError(), True)[1], ["pkill"])
        self.assertEqual(self.run_code(0, {"idle_timeout_minutes": 30}, True)[1], ["pkill"])
        self.assertEqual(self.run_code(0, OSError(), False)[1], [], "it may be busy: ask again first")


class EntryTests(unittest.TestCase):
    def test_the_bridge_finds_its_own_files_without_the_scripts_folder_on_the_path(self) -> None:
        # -I leaves that folder out, as the bundled Windows Python always does.
        run = cb.subprocess.run([sys.executable, "-I", "-X", "utf8", cb.__file__, "--help"], capture_output=True, text=True, encoding="utf-8")
        self.assertEqual(run.returncode, 0, run.stderr[-400:])
        self.assertIn("keeper_guard", run.stdout)


class GuardTests(unittest.TestCase):
    def test_another_program_with_the_keepers_number_is_not_the_keeper(self) -> None:
        import os
        import time
        with tempfile.TemporaryDirectory() as tmp, mock.patch.object(cb, "keeper_state_path", lambda: str(Path(tmp) / "keeper.json")):
            began = cb._pid_started(os.getpid()) or time.time()
            for started, alive in ((began + 2, True), (began - 86400, sys.platform != "win32")):
                Path(tmp, "keeper.json").write_text(json.dumps({"pid": os.getpid(), "started": started, "exit_reason": ""}), encoding="utf-8")
                self.assertEqual(cb.keeper_status()["alive"], alive)

    def test_a_checkout_leaves_no_task_behind(self) -> None:
        with mock.patch.object(cb, "_schtasks", side_effect=AssertionError("a task was touched")):
            self.assertFalse(cb.guard_install())
            cb.guard_remove()


if __name__ == "__main__":
    unittest.main()
