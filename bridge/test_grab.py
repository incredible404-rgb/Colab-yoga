#!/usr/bin/env python3
"""
Grabbing (`wake --grab`): asking Colab for a GPU until it has one. Offline: the client is a
script of answers and time is a clock of its own, so nothing here can start a machine.
"""
from __future__ import annotations

import contextlib
import io
import json
import time
import shutil
import os
import subprocess
import sys
import tempfile
import threading
import types
import unittest
from pathlib import Path
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parent))
import requests  # noqa: E402

import colab_account as account  # noqa: E402
import colab_yoga_bridge as cb  # noqa: E402


def refused(status: int, headers: dict | None = None) -> Exception:
    return account.ColabRequestError("refused", request=None,
                                response=types.SimpleNamespace(status_code=status, headers=headers or {}))


class Clock:
    """time.monotonic, and an event whose wait moves it instead of waiting."""

    def __init__(self):
        self.now = 0.0
        self.waits: list[float] = []

    def cancel(self) -> threading.Event:
        event = threading.Event()

        def wait(seconds):
            self.waits.append(round(seconds, 2))
            self.now += seconds
            return event.is_set()

        event.wait = wait
        return event


class GrabTests(unittest.TestCase):
    def setUp(self) -> None:
        self.clock = Clock()
        self.cancel = self.clock.cancel()
        self.asked: list[dict] = []
        self.answers: list = []
        self.took = 30.0  # how long Colab holds a request
        self.unassigned: list[str] = []
        self.assignments: list = []
        self.sessions: dict = {}
        self.added: list = []
        self.mine = None  # what the notebook of the grab has, when asked without asking for one
        self.unassign_fails = 0

        def assign(notebook, variant=None, accelerator=None, shape=None):
            self.asked.append({"at": self.clock.now, "notebook": notebook, "accelerator": accelerator, "shape": shape})
            self.clock.now += self.took
            answer = self.answers.pop(0) if len(self.answers) > 1 else self.answers[0]
            if callable(answer):
                answer = answer()
            if isinstance(answer, Exception):
                raise answer
            return answer

        def look(notebook, *_):
            if isinstance(self.mine, Exception):
                raise self.mine
            return self.mine

        def unassign(endpoint):
            if self.unassign_fails:
                self.unassign_fails -= 1
                raise requests.exceptions.ConnectionError("offline")
            self.unassigned.append(endpoint)

        state = types.SimpleNamespace(
            sync_sessions=lambda: (dict(self.sessions), list(self.assignments)),
            client=types.SimpleNamespace(assign=assign, unassign=unassign, _get_assignment=look),
            prune_session=lambda name: None,
            store=types.SimpleNamespace(add=self.added.append, list=lambda: dict(self.sessions)),
            history=None,
        )

        def no_deploy(_session):
            raise RuntimeError("deployment is not under test")

        cfg = tempfile.mkdtemp()
        for name, value in {
            "state": state, "_has_valid_token": lambda: True, "ledger_poll": lambda *a: None,
            "_wait_for_runtime_ready": lambda s, timeout_s=0: True, "ContentsClient": no_deploy,
            "spawn_keeper": lambda: self.fail("no keeper here"),
            "_colab_yoga_config_dir": lambda: cfg,
        }.items():
            self.enterContext(mock.patch.object(cb, name, value))
        for name, value in {"connect": lambda: state, "SessionState": lambda **kw: types.SimpleNamespace(**kw)}.items():
            self.enterContext(mock.patch.object(account, name, value))
        self.enterContext(mock.patch.object(cb.time, "monotonic", lambda: self.clock.now))
        self.enterContext(mock.patch.object(cb.time, "sleep", lambda *_: None))
        self.enterContext(mock.patch.dict(os.environ))

    @staticmethod
    def listed(endpoint: str):
        return types.SimpleNamespace(endpoint=endpoint, accelerator=types.SimpleNamespace(value="G4"))

    @staticmethod
    def machine(endpoint: str = "new"):
        return account.Assignment(endpoint=endpoint, runtimeProxyInfo={"token": "t", "tokenExpiresInSeconds": 60, "url": "u"})

    def wake(self, gpu: str = "G4") -> str:
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            self.ok = cb.cmd_wake(gpu, server_py_path="colab_yoga_server.py", grab=self.cancel)
        return out.getvalue()

    @staticmethod
    def tries(out: str) -> list[dict]:
        return [json.loads(line[len("WAKE_GRAB: "):]) for line in out.splitlines() if line.startswith("WAKE_GRAB: ")]

    def test_asks_again_the_moment_colab_answers(self) -> None:
        self.answers = [refused(503), refused(503), refused(503), self.machine()]
        out = self.wake()
        # Each request is held 30 s; the next one follows it with no pause in between.
        self.assertEqual([a["at"] for a in self.asked], [0, 30, 60, 90])
        self.assertEqual(self.clock.waits, [0, 0, 0])
        self.assertEqual([(t["attempt"], t["waited_s"]) for t in self.tries(out)], [(1, 30), (2, 60), (3, 90)])
        self.assertIn("成功分配 G4", out)
        self.assertEqual(os.environ["COLAB_CLI_ASSIGN_RETRIES"], "0")  # colab-cli's own pauses are off

    def test_refusals_that_come_at_once_are_spaced(self) -> None:
        self.took = 0.5
        self.answers = [account.TooManyAssignmentsError("412"), refused(503), self.machine()]
        self.wake()
        self.assertEqual([a["at"] for a in self.asked], [0, account.WAIT_EVERY_S, 2 * account.WAIT_EVERY_S])

    def test_every_request_names_the_same_notebook(self) -> None:
        # An answer that got lost may have been a yes: only the same notebook finds that machine.
        self.answers = [requests.exceptions.ReadTimeout("lost"), refused(502), self.machine()]
        self.wake()
        self.assertEqual(len({a["notebook"] for a in self.asked}), 1)

    def test_slows_down_when_told_to(self) -> None:
        self.took = 0.0
        self.answers = [refused(429), refused(429), refused(429, {"Retry-After": "50"}), refused(503), self.machine()]
        self.wake()
        self.assertEqual(self.clock.waits, [6, 12, 50, 24])  # and stays slower after

    def test_what_asking_again_cannot_change_ends_it(self) -> None:
        for err in (refused(400), refused(401), refused(403), ValueError("odd answer")):
            with self.subTest(err=err):
                self.asked.clear()
                self.answers = [err]
                out = self.wake()
                self.assertEqual(len(self.asked), 1)
                self.assertFalse(self.ok)
                self.assertIn("WAKE_ERROR", out)

    def test_a_shape_not_to_be_had_falls_back_once_and_for_all(self) -> None:
        self.answers = [refused(400), refused(503), refused(503), self.machine()]
        self.wake("A100")
        self.assertEqual([a["shape"] for a in self.asked], [cb.Shape.HIGH_RAM, None, None, None])

    def test_stopping_between_requests_leaves_nothing(self) -> None:
        def stop():
            self.cancel.set()
            return refused(503)

        self.answers = [stop]
        out = self.wake()
        self.assertEqual((len(self.asked), self.unassigned, self.added), (1, [], []))
        self.assertIn("WAKE_ERROR: 已停止抢机器", out)
        self.assertFalse(self.ok)

    def test_stopping_as_colab_says_yes_gives_the_machine_back(self) -> None:
        def stop():
            self.cancel.set()
            return self.machine("late")

        self.answers = [stop]
        out = self.wake()
        self.assertEqual(self.unassigned, ["late"])
        self.assertIn("WAKE_ERROR: 已停止抢机器", out)
        self.assertFalse(self.ok)

    def lost_yes(self, stop: bool = False):
        """A request Colab said yes to, whose answer never came."""
        def answer():
            if stop:
                self.cancel.set()
            self.mine = self.machine("lost")
            self.assignments = [self.listed("lost")]
            self.answers = [self.mine]  # the same notebook finds it
            return requests.exceptions.ReadTimeout("lost")
        return answer

    def test_a_lost_yes_is_used_and_never_taken_for_someone_elses(self) -> None:
        for refusals in range(6):
            with self.subTest(refusals=refusals):
                self.assignments, self.mine, self.unassigned[:] = [], None, []
                self.answers = [refused(503)] * refusals + [self.lost_yes()]
                out = self.wake()
                self.assertIn("成功分配 G4", out)
                self.assertNotIn("别处开的", out)

    def test_stopping_after_a_lost_yes_gives_it_back(self) -> None:
        self.answers = [self.lost_yes(stop=True)]
        out = self.wake()
        self.assertEqual(self.unassigned, ["lost"])
        self.assertIn("WAKE_ERROR: 已停止抢机器", out)

    def test_an_error_that_ends_it_still_finds_the_lost_yes(self) -> None:
        def then_signed_out():
            self.lost_yes()()
            self.answers = [refused(401)]
            return requests.exceptions.ChunkedEncodingError("cut")

        self.answers = [then_signed_out]
        self.assertIn("成功分配 G4", self.wake())

    def test_says_so_when_it_cannot_tell(self) -> None:
        def offline():
            self.cancel.set()
            self.mine = requests.exceptions.ConnectionError("offline")
            return requests.exceptions.ReadTimeout("lost")

        self.answers = [offline]
        self.assertIn("没收到回音", self.wake())

    def test_giving_back_is_tried_again_and_a_failure_is_said(self) -> None:
        def stop():
            self.cancel.set()
            return self.machine("late")

        for fails, released in ((2, ["late"]), (3, [])):
            with self.subTest(fails=fails):
                self.cancel.clear()
                self.unassigned[:] = []
                self.unassign_fails, self.answers = fails, [stop]
                out = self.wake()
                self.assertEqual(self.unassigned, released)
                self.assertEqual("还在计费，请点「释放」" in out.splitlines()[-1], not released)

    def test_an_absurd_retry_after_is_not_waited_out(self) -> None:
        self.answers = [refused(429, {"Retry-After": "86400"}), self.machine()]
        self.wake()
        self.assertEqual(self.clock.waits, [account.WAIT_RETRY_AFTER_MAX_S])

    def test_a_reader_that_went_stops_it(self) -> None:
        class Broken(io.StringIO):
            def write(self, _):
                raise BrokenPipeError()

        out = cb._Unheard(Broken(), self.cancel)
        out.write("x")
        self.assertTrue(self.cancel.is_set())

    def test_never_gives_up_the_machine_at_hand(self) -> None:
        proxy = types.SimpleNamespace(token="t", url="u", expires_at=lambda: None)
        self.assignments = [types.SimpleNamespace(endpoint="mine", runtime_proxy_info=proxy, machine_shape=None,
                                                  accelerator=types.SimpleNamespace(value="L4"))]
        out = self.wake()
        self.assertEqual((self.asked, self.unassigned), ([], []))
        self.assertIn("还有一台 L4 在计费", out)
        self.assertFalse(self.ok)

    def test_stops_when_the_account_got_one_elsewhere(self) -> None:
        def elsewhere():
            self.assignments = [self.listed("web")]
            return account.TooManyAssignmentsError("412")

        self.answers = [refused(503), elsewhere]
        out = self.wake()
        self.assertIn("别处开的实例", out)
        self.assertLessEqual(self.clock.now, 60)
        self.assertEqual(self.unassigned, [])

    def test_gives_up_in_the_end(self) -> None:
        self.answers = [refused(503)]
        out = self.wake()
        self.assertIn("还没有空闲的 G4，已停止", out)
        self.assertLess(self.clock.now, cb.GRAB_LIMIT_S + 2 * self.took)
        self.assertEqual(out.count("同意条款"), 1)

    def plain(self) -> str:
        with contextlib.redirect_stdout(io.StringIO()) as out:
            self.ok = cb.cmd_wake("G4", server_py_path="colab_yoga_server.py")
        return out.getvalue()

    def test_a_plain_wake_tries_for_a_minute_and_says_why_not(self) -> None:
        self.answers = [refused(503)]
        out = self.plain()
        self.assertEqual([a["at"] for a in self.asked], [0, 30, 60])
        self.assertIn("暂时没有空闲机器", out)
        self.asked.clear()
        self.answers = [refused(503), self.machine()]
        self.assertIn("成功分配 G4", self.plain())
        self.asked.clear()
        for answer, why in ((refused(400), "用不了 G4"), (account.TooManyAssignmentsError("412"), "暂时不给分配"),
                            (refused(429, {"Retry-After": "600"}), "请求太频繁")):
            self.asked.clear()
            self.answers = [answer]
            self.assertIn(why, self.plain())
            self.assertEqual(len(self.asked), 1, "told no, it does not ask twice")

    def test_an_answer_nobody_can_read_may_have_been_a_yes(self) -> None:
        def odd():
            self.lost_yes()()
            raise ValueError("an accelerator nobody knows")
        self.answers = [odd]
        self.assertIn("成功分配 G4", self.wake())

    def test_neither_readable_nor_to_be_told_is_said(self) -> None:
        def odd():
            self.mine = ValueError("odd as well")
            raise ValueError("an accelerator nobody knows")
        self.answers = [odd]
        self.assertIn("没收到回音", self.wake())

    def test_a_machine_that_could_not_be_given_back_is_said(self) -> None:
        def both():
            self.assignments = [self.listed("web"), self.listed("mine")]
            self.unassign_fails = 9
            return self.machine("mine")
        self.answers = [both]
        out = self.wake()
        self.assertIn("没能退回，还在计费", out)
        self.assertEqual(self.unassigned, [])


class ApartTests(unittest.TestCase):
    """The grab that is a process of its own, as those who start, read and stop it see it."""

    def setUp(self) -> None:
        self.dir = Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, self.dir, ignore_errors=True)
        self.enterContext(mock.patch.object(cb, "_colab_yoga_config_dir", lambda: str(self.dir)))
        self.runs: list = []

    def spawn(self, cmd, **_kw):
        """In place of the process: it says who it is, as cmd_grab_run does first."""
        self.runs.append(cmd)
        (self.dir / "grab.json").write_text(json.dumps({"id": cmd[cmd.index("--id") + 1], "pid": os.getpid(), "gpu": "G4"}))
        return True

    def test_a_second_start_joins_the_first(self) -> None:
        with mock.patch.object(cb, "_spawn_detached", self.spawn):
            one, two = cb.cmd_grab_start("G4", "some-model"), cb.cmd_grab_start("A100")
        self.assertEqual((one["ok"], two["ok"], two["already"], two["id"], two["gpu"]), (True, True, True, one["id"], "G4"))
        self.assertEqual(len(self.runs), 1)
        self.assertEqual(self.runs[0][self.runs[0].index("grab_run"):], ["grab_run", "--gpu", "G4", "--id", one["id"], "--load", "some-model"])

    def test_what_an_old_grab_left_does_not_touch_the_next(self) -> None:
        (self.dir / "grab.json").write_text(json.dumps({"id": "old", "pid": os.getpid(), "ended": 1, "exit": 1}))
        (self.dir / "grab.log").write_text("1\told\n")
        (self.dir / "grab.stop").write_text("old")
        self.assertFalse(cb.grab_status()["alive"])
        self.assertEqual(cb.cmd_grab_stop(), {"ok": True, "running": False})
        with mock.patch.object(cb, "_spawn_detached", self.spawn):
            run = cb.cmd_grab_start("G4")["id"]
        self.assertFalse((self.dir / "grab.log").exists() or (self.dir / "grab.stop").exists())
        self.assertTrue(cb.cmd_grab_stop()["running"])
        self.assertEqual((self.dir / "grab.stop").read_text(), run)

    def test_a_wake_does_not_run_beside_a_grab(self) -> None:
        (self.dir / "grab.json").write_text(json.dumps({"id": "x", "pid": os.getpid()}))
        out = io.StringIO()
        with contextlib.redirect_stdout(out), mock.patch.object(cb, "cmd_wake", lambda *a, **k: self.fail("woke")):
            self.assertEqual(cb.main(["wake", "--gpu", "G4"]), 1)
        self.assertIn("WAKE_ERROR", out.getvalue())

    def test_a_restart_cannot_turn_a_single_wake_into_a_grab(self) -> None:
        out = io.StringIO()
        with mock.patch.object(cb, "_spawn_detached", self.spawn), contextlib.redirect_stdout(out):
            cb.main(["wake_start", "--gpu", "T4", "--expect-endpoint=vm", "--load=a"])
        self.assertTrue(json.loads(out.getvalue())["ok"])
        self.assertIn("--expect-endpoint=vm", self.runs[0])
        self.assertEqual(self.runs[0][self.runs[0].index("--gpu") + 1], "T4")

    def test_release_during_worker_startup_cannot_report_zero(self) -> None:
        out = io.StringIO()
        with contextlib.redirect_stdout(out), mock.patch.object(cb, "_stop_all") as release:
            # Published, but not yet inside cmd_wake's lock.
            (self.dir / "grab.json").write_text(json.dumps({"kind": "wake", "id": "w", "pid": os.getpid()}))
            cb.cmd_stop_all()
            release.assert_not_called()
        self.assertFalse(json.loads(out.getvalue())["ok"])
        self.assertFalse((self.dir / "grab.stop").exists())

    def test_only_a_grab_can_be_stopped(self) -> None:
        seen = []
        self.addCleanup(setattr, sys, "stdout", sys.stdout)
        with mock.patch.object(cb, "cmd_wake", lambda gpu, **kw: seen.append(kw.get("grab")) or True):
            cb.main(["wake", "--gpu", "G4"])
            cb.main(["wake", "--gpu", "G4", "--grab"])
        self.assertIsNone(seen[0])
        self.assertFalse(seen[1].is_set())


# The process of a grab, with a Colab that says no twice and then yes.
GRAB_PROCESS = """
import os, sys, time, types
sys.path.insert(0, sys.argv[1])
import colab_account as account, colab_yoga_bridge as cb
gone, opened = sys.argv[2] + '/released', sys.argv[2] + '/opened'
cb._colab_yoga_config_dir = lambda: sys.argv[2]
asked = []
def assign(*a, **k):
    asked.append(1)
    time.sleep(0.4)
    if len(asked) < 3:
        raise account.ColabRequestError('refused', request=None, response=types.SimpleNamespace(status_code=503, headers={}))
    print('last one', flush=True)
    time.sleep(1.5)
    return types.SimpleNamespace(endpoint='late', runtime_proxy_info=types.SimpleNamespace(token='t', url='u', expires_at=lambda: None))
def broken(*a):
    raise RuntimeError('deployment is not under test')
account.WAIT_EVERY_S = 0.1
cb.state = types.SimpleNamespace(sync_sessions=lambda: ({}, []), prune_session=lambda n: None,
    client=types.SimpleNamespace(assign=assign, unassign=lambda ep: open(gone, 'w').write(ep), _get_assignment=lambda *a: None),
    store=types.SimpleNamespace(add=lambda s: None, list=lambda: []), history=None)
account.connect = lambda: cb.state
account.SessionState = lambda **k: types.SimpleNamespace(**k)
cb._has_valid_token = lambda: True
cb.ledger_poll = lambda *a: None
cb.spawn_keeper = lambda: True
cb.ContentsClient = broken
cb._wait_for_runtime_ready = lambda s, timeout_s=0: True
cb._open_console_in_tray = lambda: open(opened, 'a').write('x')
cb.run_cli(['grab_run', '--gpu', 'G4', '--id', 'this-one'])
"""

# Who starts it, and is gone at once.
STARTER = """
import subprocess, sys
sys.path.insert(0, sys.argv[2])
import colab_yoga_bridge as cb
cb._spawn_detached([sys.executable, '-X', 'utf8', '-c', *sys.argv[1:]])
"""


class ProcessTests(unittest.TestCase):
    def grab(self, stop: bool) -> tuple[Path, list[tuple[float, str]]]:
        folder = Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, folder, ignore_errors=True)
        starter = subprocess.run([sys.executable, "-X", "utf8", "-c", STARTER, GRAB_PROCESS, str(Path(cb.__file__).parent), str(folder)],
                                 env={**os.environ, "LOCALAPPDATA": str(folder)}, timeout=30, capture_output=True)
        self.assertEqual(starter.returncode, 0, starter.stderr)
        log, told = folder / "grab.log", False
        with mock.patch.object(cb, "_colab_yoga_config_dir", lambda: str(folder)):
            for _ in range(300):
                if stop and not told and log.exists() and "last one" in log.read_text("utf-8"):
                    told = cb.cmd_grab_stop()["running"]
                if "ended" in cb.grab_status():
                    break
                time.sleep(0.1)
            st = cb.grab_status()
        self.assertEqual((st["id"], st["gpu"], st["alive"], st["exit"]), ("this-one", "G4", False, 1))
        return folder, [(float(at), line) for at, line in (x.split("\t", 1) for x in log.read_text("utf-8").splitlines())]

    def test_it_goes_on_without_who_started_it_and_has_the_console_opened(self) -> None:
        folder, lines = self.grab(stop=False)
        self.assertEqual([json.loads(x[11:])["attempt"] for _, x in lines if x.startswith("WAKE_GRAB: ")], [1, 2])
        self.assertTrue(any(x.startswith("WAKE_MACHINE:") for _, x in lines))
        self.assertEqual([at for at, _ in lines], sorted(at for at, _ in lines))
        self.assertLess(time.time() - lines[-1][0], 30)
        self.assertEqual((folder / "opened").read_text(), "xx")  # as billing began, and as the deployment failed

    def test_stopped_as_colab_says_yes_it_gives_the_machine_back(self) -> None:
        folder, lines = self.grab(stop=True)
        self.assertEqual((folder / "released").read_text(), "late")
        self.assertEqual(lines[-1][1], "WAKE_ERROR: 已停止抢机器")
        self.assertFalse((folder / "opened").exists())  # stopped as asked is nothing to tell


if __name__ == "__main__":
    unittest.main()
