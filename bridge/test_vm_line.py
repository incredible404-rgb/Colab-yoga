#!/usr/bin/env python3
"""The connections to the VM: the keeper's line to the kernel, kept between beats and replaced the
moment it is no good, and the uploads of a wake. colab-cli's own client, a real websocket and real
HTTP, against a small Jupyter server in this process."""
from __future__ import annotations

import base64
import contextlib
import hashlib
import http.server
import io
import json
import socket
import sys
import threading
import time
import types
import unittest
from pathlib import Path
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parent))

import colab_account as account  # noqa: E402
import colab_yoga_bridge as cb  # noqa: E402
import test_keep  # noqa: E402

REAL_SYNC = cb._safe_sync_sessions


class FakeVm(http.server.ThreadingHTTPServer):
    """/api/kernels, /api/contents and the kernel's websocket. `mood` is how the next execution is
    met: "ok", "drop" (answer, and close once the answer was read), "mute" (take it and say nothing, as a dead connection)."""
    daemon_threads = True

    def __init__(self):
        self.mood, self.lines, self.executed, self.http, self.files, self.connections, self.answer_read = "ok", [], [], [], {}, set(), threading.Event()
        super().__init__(("127.0.0.1", 0), Handler)
        threading.Thread(target=self.serve_forever, kwargs={"poll_interval": 0.02}, daemon=True).start()

    def handle_error(self, request, client_address):
        pass  # a client that hangs up


class Handler(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, *args):
        pass

    def answer(self, data) -> None:
        body = json.dumps(data).encode()
        self.send_response(200)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_PUT(self) -> None:
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        self.server.connections.add(self.client_address)
        self.server.files[body["path"]] = base64.b64decode(body["content"])
        self.answer({})

    def do_GET(self) -> None:
        path = self.path.split("?")[0]
        if path.endswith("/channels"):
            return self.talk()
        self.server.connections.add(self.client_address)
        self.server.http.append(path)
        self.answer([{"id": "k1"}] if path == "/api/kernels" else {"id": "k1", "execution_state": "idle"})

    def talk(self) -> None:
        self.server.lines.append(self)
        key = self.headers["Sec-WebSocket-Key"] + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
        self.send_response(101)
        self.send_header("Upgrade", "websocket")
        self.send_header("Connection", "Upgrade")
        self.send_header("Sec-WebSocket-Accept", base64.b64encode(hashlib.sha1(key.encode()).digest()).decode())
        self.end_headers()
        self.close_connection = True
        while (msg := self.receive()) is not None:
            if msg["header"]["msg_type"] != "execute_request":
                continue
            self.server.executed.append(msg["content"]["code"])
            mood, self.server.mood = self.server.mood, "ok"
            if mood == "mute":
                while self.receive() is not None:
                    pass
                return
            parent = msg["header"]
            self.say("iopub", "status", {"execution_state": "busy"}, parent)
            self.say("iopub", "stream", {"name": "stdout", "text": 'EC_KEEPER:{"n": %d}\n' % len(self.server.executed)}, parent)
            self.say("shell", "execute_reply", {"status": "ok", "execution_count": 1}, parent)
            self.say("iopub", "status", {"execution_state": "idle"}, parent)
            if mood == "drop":
                self.server.answer_read.wait(10)
                return

    def receive(self):
        """The next JSON message; None when the other side is gone."""
        try:
            while True:
                head = self.rfile.read(2)
                if len(head) < 2 or head[0] & 15 == 8:
                    return None
                size = head[1] & 127
                size = int.from_bytes(self.rfile.read({126: 2, 127: 8}[size]), "big") if size > 125 else size
                mask, data = self.rfile.read(4), self.rfile.read(size)
                data = bytes(b ^ mask[i % 4] for i, b in enumerate(data))
                if head[0] & 15 == 1:
                    return json.loads(data)
                if head[0] & 15 == 2:
                    return json.loads(data[int.from_bytes(data[4:8], "big"):])
        except OSError:
            return None

    def say(self, channel: str, kind: str, content: dict, parent: dict) -> None:
        data = json.dumps({"channel": channel, "msg_id": "m", "msg_type": kind, "header": {"msg_id": "m", "msg_type": kind},
                           "parent_header": parent, "metadata": {}, "content": content}).encode()
        size = bytes([len(data)]) if len(data) < 126 else b"\x7e" + len(data).to_bytes(2, "big")
        self.wfile.write(b"\x81" + size + data)


class Case(unittest.TestCase):
    def setUp(self) -> None:
        self.vm = FakeVm()
        self.addCleanup(self.vm.server_close)
        self.addCleanup(self.vm.shutdown)
        self.sess = types.SimpleNamespace(name="easycolab", url=f"http://127.0.0.1:{self.vm.server_address[1]}", token="t1",
                                          kernel_id="k1", session_id="s1", endpoint="vm1")
        self.enterContext(mock.patch.object(cb, "state", types.SimpleNamespace(store=types.SimpleNamespace(add=lambda s: None))))
        self.enterContext(mock.patch.object(cb, "_HTTP", None))


class BeatLineTests(Case):
    def setUp(self) -> None:
        super().setUp()
        self.line = cb._BeatLine()
        self.addCleanup(self.line.close)
        self.enterContext(mock.patch.object(cb, "_BEAT_LINE", self.line))
        self.enterContext(mock.patch.object(cb._BeatLine, "ANSWER_S", 0.6))

    def beat(self) -> int:
        """Which execution the VM says this was."""
        return cb._vm_says(self.sess, cb._KEEPER_CODE, "EC_KEEPER:", timeout=5)["n"]

    def test_beats_share_one_line_and_look_the_kernel_up_once(self) -> None:
        self.assertEqual([self.beat() for _ in range(4)], [1, 2, 3, 4])
        self.assertEqual((len(self.vm.lines), self.vm.http), (1, ["/api/kernels", "/api/kernels/k1"]))

    def test_a_line_closed_between_beats_costs_no_beat(self) -> None:
        self.vm.mood = "drop"
        self.beat()
        self.vm.answer_read.set()
        self.assertEqual((self.beat(), self.beat(), len(self.vm.lines)), (2, 3, 2))

    def test_a_dead_line_that_does_not_say_so_costs_no_beat(self) -> None:
        self.beat()
        self.vm.mood = "mute"
        began = time.monotonic()
        self.assertEqual(self.beat(), 3, "asked in vain on the old line, answered on a new one")
        self.assertLess(time.monotonic() - began, 3, "the kept line is given up sooner than a beat is")
        self.assertEqual((self.beat(), len(self.vm.lines)), (4, 2))

    def test_a_kernel_started_anew_costs_no_beat(self) -> None:
        self.beat()
        self.vm.lines[0].say("iopub", "status", {"execution_state": "restarting"}, {})
        self.beat()
        self.assertEqual(len(self.vm.lines), 2)

    def test_a_new_proxy_token_gets_a_new_line(self) -> None:
        self.beat()
        self.sess.token = "t2"
        self.beat()
        self.beat()
        self.assertEqual([x.headers["X-Colab-Runtime-Proxy-Token"] for x in self.vm.lines], ["t1", "t2"])

    def test_a_beat_that_fails_on_a_new_line_too_is_a_failed_beat_and_the_next_is_not(self) -> None:
        self.beat()
        url, self.sess.url = self.sess.url, "http://127.0.0.1:9"
        with self.assertRaises(Exception):
            self.beat()
        self.sess.url = url
        self.assertGreater(self.beat(), 1)

    def test_what_may_not_run_twice_runs_on_a_line_of_its_own(self) -> None:
        self.beat()
        self.vm.mood = "mute"
        with self.assertRaises(Exception):
            cb._exec_on_session(self.sess, "start the server", timeout=0.6)
        self.assertEqual(self.vm.executed.count("start the server"), 1)
        self.beat()
        self.assertEqual(len(self.vm.lines), 2)


class UploadTests(Case):
    def test_a_wakes_uploads_go_side_by_side_on_the_connections_there_are(self) -> None:
        self.assertTrue(cb._wait_for_runtime_ready(self.sess))
        with mock.patch.object(cb, "resolve_runners_path", lambda: __file__):
            told = cb._deploy_files(cb._contents(self.sess), cb.__file__, "secret", {"mode": "hold"}, "my-model")
        self.assertTrue(told)
        self.assertEqual({k: v for k, v in self.vm.files.items() if len(v) < 20},
                         {"content/colab_yoga_token.new": b"secret", "content/colab_yoga_idle": b"0", "content/colab_yoga_load": b"my-model"})
        self.assertEqual(self.vm.files["content/colab_yoga_server.py"], Path(cb.__file__).read_bytes())
        self.assertLessEqual(len(self.vm.connections), 5, "five files, and the connection the wait had opened")


class DeployTokenTests(test_keep.Case):
    """A redeploy on a machine whose server runs: whatever breaks on the way, the token on the VM is
    the one the running server started with. The VM is a folder, and the real vm_boot.py runs in it."""

    def setUp(self) -> None:
        super().setUp()
        self.keep(test_keep.IDLE)
        self.vm_dir = self.dir / "content"
        self.vm_dir.mkdir()
        self.token = self.vm_dir / "colab_yoga_token"
        self.serves, self.refused, self.breaks = "old", "", ""  # serves: the running server's token, None when none runs
        self.pid = 123
        self.token.write_text("old", encoding="utf-8")
        cb.save_server_token("old")
        sess = cb._safe_sync_sessions()[0]["easycolab"]
        sess.accelerator, sess.kernel_id, sess.session_id = "G4", None, None
        test = self

        class Contents:
            def __init__(self, _sess):
                pass

            def upload(self, local, remote):
                if remote == test.refused:
                    raise OSError("reset")
                (test.dir / remote).write_bytes(Path(local).read_bytes())

        class Kernel:
            def __init__(self, *a, **kw):
                pass

            def execute_code(self, code, allow_stdin=False, output_hook=None, timeout=None):
                if test.breaks == "kernel":
                    raise OSError("no kernel")
                if output_hook is None:
                    return []
                out = io.StringIO()
                with contextlib.redirect_stdout(out), mock.patch("subprocess.run", test.run_on_vm), \
                        mock.patch("subprocess.Popen", test.start_on_vm), \
                        mock.patch("importlib.util.find_spec", lambda name: None if test.breaks == "pip" else name):
                    exec(compile(code.replace("/content/", test.vm_dir.as_posix() + "/"), "<kernel>", "exec"), {})
                output_hook({"text": out.getvalue()})
                return []

            def stop(self, shutdown_kernel=False):
                pass
        for name, value in {"ContentsClient": Contents, "_contents": Contents, "ColabRuntime": Kernel,
                            "resolve_runners_path": lambda: "", "_wait_for_runtime_ready": lambda s, timeout_s=0: True}.items():
            self.enterContext(mock.patch.object(cb, name, value))
        cb.state.history = None

    def run_on_vm(self, cmd, **kw):
        runs, code, said = self.serves is not None, 0, ""
        if cmd[0] == "pgrep":
            code, said = (0, f"{self.pid}\n") if runs else (1, "")
        elif cmd[0] == "pkill":
            code = 0 if runs and "colab_yoga_server" in cmd[-1] else 1
            self.serves = None if code == 0 else self.serves
        elif "pip" in cmd:
            code, said = 1, "no network"
        return types.SimpleNamespace(returncode=code, stdout=said, stderr="")

    def start_on_vm(self, cmd, stdout, **kw):
        if self.breaks == "start":
            return types.SimpleNamespace(poll=lambda: 1, returncode=1)
        self.serves, self.pid = self.token.read_text(encoding="utf-8"), self.pid + 1
        stdout.write("COLAB_YOGA_URL=https://x \n")
        stdout.flush()
        return types.SimpleNamespace(poll=lambda: None, returncode=None)

    def wake(self) -> bool:
        with contextlib.redirect_stdout(io.StringIO()):
            return cb.cmd_wake("G4")

    def test_a_deployment_that_breaks_off_leaves_the_running_servers_token(self) -> None:
        for breaks, refused in (("", "content/colab_yoga_server.py"), ("", "content/colab_yoga_token.new"), ("kernel", ""), ("pip", "")):
            with self.subTest(breaks=breaks, refused=refused):
                self.breaks, self.refused = breaks, refused
                self.token.write_text("old", encoding="utf-8")
                self.assertEqual((self.wake(), self.serves), (False, "old"))
                self.assertEqual((self.token.read_text(encoding="utf-8"), cb.load_server_token()), ("old", "old"))

    def test_the_new_server_starts_with_the_new_token(self) -> None:
        self.assertTrue(self.wake())
        now = self.serves
        self.assertNotIn(now, (None, "old"))
        self.assertEqual((self.token.read_text(encoding="utf-8"), cb.load_server_token()), (now, now))
        self.breaks = "start"
        self.assertFalse(self.wake())
        self.assertIsNone(self.serves, "none runs that the token could be wrong for")

    def test_the_boot_sent_twice_keeps_the_new_token(self) -> None:
        # The line to the kernel can break after the code ran and before it was heard: it is sent again.
        first, sent = cb.ColabRuntime.execute_code, []

        def breaks_once(runtime, code, output_hook=None, **kw):
            sent.append(1)
            if len(sent) == 1:
                first(runtime, code, output_hook=lambda out: None)
                raise OSError("connection lost")
            return first(runtime, code, output_hook=output_hook)
        with mock.patch.object(cb.ColabRuntime, "execute_code", breaks_once):
            self.assertTrue(self.wake())
        self.assertEqual((len(sent), self.token.read_text(encoding="utf-8"), cb.load_server_token()), (2, self.serves, self.serves))

    def test_wake_load_cli_parses_plain_and_grab_and_reused_machine_skips_upload(self) -> None:
        seen = []
        with mock.patch.object(cb, "cmd_wake", lambda gpu, **kw: (seen.append((gpu, kw)), True)[1]):
            self.assertEqual(cb.main(["wake", "--gpu", "G4", "--load", "atlas-32b"]), 0)
            self.assertEqual(cb.main(["wake", "--gpu", "G4", "--grab", "--load", "atlas-32b"]), 0)
        self.assertEqual(seen[0][0], "G4")
        self.assertEqual(seen[0][1]["load"], "atlas-32b")
        self.assertNotIn("grab", seen[0][1])
        self.assertEqual(seen[1][1]["load"], "atlas-32b")
        self.assertIsNotNone(seen[1][1]["grab"])
        # Reused machine ignores --load and never uploads colab_yoga_load.
        with contextlib.redirect_stdout(io.StringIO()):
            self.assertTrue(cb.cmd_wake("G4", load="atlas-32b"))
        self.assertFalse((self.vm_dir / "colab_yoga_load").exists())


class SilentColabTests(test_keep.Case):
    def test_a_request_for_a_machine_is_given_the_time_colab_takes(self) -> None:
        limits = []

        class Session:
            def __init__(self, creds):
                pass

            def request(self, *args, timeout=None, **kw):
                limits.append(timeout)
                raise OSError("enough")
        google = account.load("google.auth.transport.requests")
        self.addCleanup(account.forget_connection)
        with mock.patch.object(google, "AuthorizedSession", Session), mock.patch.object(account, "_credentials", lambda: "good"), \
                mock.patch.dict(cb.os.environ):
            account.forget_connection()
            client = account.connect().client
            for limit in (None, account.WAIT_REQUEST_S):  # a plain wake, then what --grab sets for itself
                if limit:
                    cb.os.environ["COLAB_CLI_REQUEST_TIMEOUT"] = str(limit)
                with self.assertRaises(OSError):
                    client.list_assignments()
        self.assertEqual(limits, [account.HTTP_TIMEOUT_S, account.WAIT_REQUEST_S])
        self.assertGreaterEqual(min(limits), 45, "Colab holds a request it cannot fill for about 30 s")

    def test_the_keeper_outlives_a_colab_that_takes_the_connection_and_says_nothing(self) -> None:
        silent = socket.create_server(("127.0.0.1", 0))
        self.addCleanup(silent.close)
        where = f"http://127.0.0.1:{silent.getsockname()[1]}"
        self.keep(test_keep.HOLD)
        self.gone_at = test_keep.NOW + 240
        self.vm = lambda t: {"app_alive": True, "idle_remaining": -1, "idle_timeout": 0}
        listed, asked = cb._safe_sync_sessions, []

        def sync():
            asked.append(self.now)
            if test_keep.NOW + 60 < self.now < self.gone_at:
                return {}, cb.state.client.list_assignments()
            return listed()[:2]
        cb.state.sync_sessions = sync
        cb.state.store.list = lambda: []
        for name, value in {"_safe_sync_sessions": REAL_SYNC, "ledger_poll": test_keep.REAL_LEDGER_POLL, "_ACCOUNT_ID": ""}.items():
            self.enterContext(mock.patch.object(cb, name, value))
        official = account.load("colab_cli.client")
        for name, value in {"HTTP_TIMEOUT_S": 0.05, "Prod": lambda: official.Prod(domain=where, api=where),
                            "_credentials": lambda: types.SimpleNamespace(before_request=lambda *a, **k: None)}.items():
            self.enterContext(mock.patch.object(account, name, value))
        self.addCleanup(account.forget_connection)
        account.forget_connection()
        cb.state.client = account.connect().client
        keeper = threading.Thread(target=cb.cmd_keeper, daemon=True)
        keeper.start()
        keeper.join(15)
        self.assertFalse(keeper.is_alive(), "still waiting for an answer")
        st = json.loads((self.dir / "keeper.json").read_text(encoding="utf-8"))
        self.assertEqual((st["exit_reason"], self.released), ("no_assignment", []))
        self.assertGreater(len([t for t in asked if t < self.gone_at]), 3, "it asked again with the next beats")
        self.assertGreaterEqual(st["beats"], 7, "and the machine got its beats meanwhile")


class ReadyTests(unittest.TestCase):
    def ready(self, *answers) -> tuple:
        """What the wait says to these statuses, the last of them for good, and when."""
        clock, left = [1000.0], list(answers)
        http_ = types.SimpleNamespace(get=lambda *a, **k: types.SimpleNamespace(
            status_code=left.pop(0) if len(left) > 1 else left[0]))
        sleep = mock.Mock(side_effect=lambda s: clock.__setitem__(0, clock[0] + s))
        with mock.patch.object(cb, "_http", lambda: http_), mock.patch.object(cb, "time", types.SimpleNamespace(
                time=lambda: clock[0], sleep=sleep)):
            return cb._wait_for_runtime_ready(types.SimpleNamespace(url="u", token="t")), clock[0] - 1000

    def test_looks_twice_a_second_and_gives_not_found_two_seconds(self) -> None:
        self.assertEqual(self.ready(502, 502, 502, 200), (True, 1.5))
        self.assertEqual(self.ready(404, 404, 404, 200), (True, 1.5), "a container on its way says so at first")
        self.assertEqual(self.ready(404), (False, 2.0))


class LocalMcpHealthTests(unittest.TestCase):
    def ask(self, body: bytes, status: int = 200, url: str = "http://127.0.0.1:%d") -> bool:
        class Mcp(http.server.BaseHTTPRequestHandler):
            def do_GET(self):
                self.send_response(status if self.path == "/health" else 404)
                self.end_headers()
                self.wfile.write(body)

            def log_message(self, *args):
                pass
        server = http.server.HTTPServer(("127.0.0.1", 0), Mcp)
        threading.Thread(target=server.serve_forever, kwargs={"poll_interval": 0.02}, daemon=True).start()
        try:
            with mock.patch.object(cb, "_setting", lambda name: url.replace("%d", str(server.server_address[1]))):
                return cb.local_mcp_healthy()
        finally:
            server.shutdown()
            server.server_close()

    def test_only_the_local_mcp_saying_it_is_well_counts(self) -> None:
        self.assertTrue(self.ask(b'{"ok": true, "server": "local_mcp", "version": "1"}'))
        for body, status in ((b'{"ok": true, "server": "other"}', 200), (b'{"ok": false, "server": "local_mcp"}', 200),
                             (b'{"ok": true, "server": "local_mcp"}', 503), (b"hello", 200), (b"[1]", 200)):
            self.assertFalse(self.ask(body, status), body)

    def test_an_address_elsewhere_or_nobody_there_is_the_helpers_to_judge(self) -> None:
        good = b'{"ok": true, "server": "local_mcp"}'
        for url in ("http://10.255.255.1:%d", "https://127.0.0.1:%d", "nonsense", "http://127.0.0.1:9"):
            self.assertFalse(self.ask(good, url=url), url)


if __name__ == "__main__":
    unittest.main()
