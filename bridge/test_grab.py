#!/usr/bin/env python3
"""
Grabbing (`wake --grab`): asking Colab for a GPU until it has one. Offline: the client is a
script of answers and time is a clock of its own, so nothing here can start a machine.
"""
from __future__ import annotations

import contextlib
import io
import json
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

import colab_yoga_bridge as cb  # noqa: E402


def refused(status: int, headers: dict | None = None) -> Exception:
    return cb.ColabRequestError("refused", request=None,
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
            store=types.SimpleNamespace(add=self.added.append, list=lambda: list(self.sessions.values())),
            history=None,
        )

        def no_deploy(_session):
            raise RuntimeError("deployment is not under test")

        cfg = tempfile.mkdtemp()
        for name, value in {
            "state": state, "_has_valid_token": lambda: True, "ledger_poll": lambda *a: None,
            "_wait_for_runtime_ready": lambda s, timeout_s=0: True, "ContentsClient": no_deploy,
            "SessionState": lambda **kw: types.SimpleNamespace(**kw), "spawn_keeper": lambda: self.fail("no keeper here"),
            "_colab_yoga_config_dir": lambda: cfg,
        }.items():
            self.enterContext(mock.patch.object(cb, name, value))
        self.enterContext(mock.patch.object(cb.time, "monotonic", lambda: self.clock.now))
        self.enterContext(mock.patch.object(cb.time, "sleep", lambda *_: None))
        self.enterContext(mock.patch.dict(os.environ))

    @staticmethod
    def machine(endpoint: str = "new"):
        return cb.Assignment(endpoint=endpoint, runtimeProxyInfo={"token": "t", "tokenExpiresInSeconds": 60, "url": "u"})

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
        self.answers = [cb.TooManyAssignmentsError("412"), refused(503), self.machine()]
        self.wake()
        self.assertEqual([a["at"] for a in self.asked], [0, cb.GRAB_EVERY_S, 2 * cb.GRAB_EVERY_S])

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
            self.assignments = [types.SimpleNamespace(endpoint="lost")]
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
        self.assertEqual(self.clock.waits, [cb.GRAB_LONGEST_WAIT_S])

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
            self.assignments = [types.SimpleNamespace(endpoint="web")]
            return cb.TooManyAssignmentsError("412")

        self.answers = [refused(503), elsewhere]
        out = self.wake()
        self.assertIn("别处开的实例", out)
        self.assertLessEqual(self.clock.now, 2 * cb.GRAB_RECHECK_S)
        self.assertEqual(self.unassigned, [])

    def test_gives_up_in_the_end(self) -> None:
        self.answers = [refused(503)]
        out = self.wake()
        self.assertIn("还没有空闲的 G4，已停止", out)
        self.assertLess(self.clock.now, cb.GRAB_LIMIT_S + 2 * self.took)
        self.assertEqual(out.count("同意条款"), 1)

    def test_a_plain_wake_does_not_ask_again(self) -> None:
        self.answers = [refused(503)]
        with contextlib.redirect_stdout(io.StringIO()):
            self.assertFalse(cb.cmd_wake("G4", server_py_path="colab_yoga_server.py"))
        self.assertEqual(len(self.asked), 1)


class StdinCancelTests(unittest.TestCase):
    def _cancelled(self, text: str, timeout: float) -> bool:
        with mock.patch.object(cb.sys, "stdin", io.StringIO(text)):
            return cb._cancel_from_stdin().wait(timeout)

    def test_a_line_or_the_end_of_stdin_stops_it(self) -> None:
        self.assertTrue(self._cancelled("cancel\n", 5))
        self.assertTrue(self._cancelled("", 5))  # whoever started it is gone

    def test_an_open_stdin_does_not(self) -> None:
        read, write = os.pipe()
        with os.fdopen(read) as stdin, mock.patch.object(cb.sys, "stdin", stdin):
            cancel = cb._cancel_from_stdin()
            self.assertFalse(cancel.wait(0.2))
            os.write(write, b"something else\n")
            self.assertFalse(cancel.wait(0.2))
            os.write(write, b"cancel\n")
            self.assertTrue(cancel.wait(5))
            os.close(write)

    def test_only_a_grab_listens(self) -> None:
        seen = []
        self.addCleanup(setattr, sys, "stdout", sys.stdout)
        with mock.patch.object(cb, "cmd_wake", lambda gpu, **kw: seen.append(kw.get("grab")) or True):
            cb.main(["wake", "--gpu", "G4"])
            cb.main(["wake", "--gpu", "G4", "--grab"])
        self.assertIsNone(seen[0])
        self.assertFalse(seen[1].is_set())


# A grab as the console runs it, with a Colab that says no for a while and then yes.
GRAB_PROCESS = """
import sys, time, types
sys.path.insert(0, sys.argv[1])
import colab_yoga_bridge as cb
gone = sys.argv[2]
def assign(*a, **k):
    print('asked', flush=True)
    time.sleep(1.5)
    return types.SimpleNamespace(endpoint='late', runtime_proxy_info=types.SimpleNamespace(token='t', url='u', expires_at=lambda: None))
cb.state = types.SimpleNamespace(sync_sessions=lambda: ({}, []), prune_session=lambda n: None,
    client=types.SimpleNamespace(assign=assign, unassign=lambda ep: open(gone, 'w').write(ep), _get_assignment=lambda *a: None),
    store=types.SimpleNamespace(add=lambda s: None, list=lambda: []), history=None)
cb.SessionState = lambda **k: types.SimpleNamespace(**k)
cb._has_valid_token = lambda: True
cb.ledger_poll = lambda *a: None
cb._wait_for_runtime_ready = lambda s, timeout_s=0: True
cb.run_cli(['wake', '--gpu', 'G4', '--grab', '--stdin-cancel'])
"""


class ConsoleGoneTests(unittest.TestCase):
    def test_a_machine_that_comes_after_the_console_went_is_given_back(self) -> None:
        gone = Path(tempfile.mkdtemp()) / "released"
        grab = subprocess.Popen([sys.executable, "-X", "utf8", "-c", GRAB_PROCESS, str(Path(cb.__file__).parent), str(gone)],
                                env={**os.environ, "LOCALAPPDATA": str(gone.parent)},  # a real wake keeps books
                                stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL)
        for line in grab.stdout:
            if line.startswith(b"asked"):
                break
        grab.stdin.close()  # as when the console's process ends: both pipes go at once
        grab.stdout.close()
        self.assertEqual(grab.wait(20), 1)
        self.assertEqual(gone.read_text(), "late")


if __name__ == "__main__":
    unittest.main()
