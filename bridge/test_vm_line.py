#!/usr/bin/env python3
"""The connections to the VM: the keeper's line to the kernel, kept between beats and replaced the
moment it is no good, and the uploads of a wake. colab-cli's own client, a real websocket and real
HTTP, against a small Jupyter server in this process."""
from __future__ import annotations

import base64
import hashlib
import http.server
import json
import sys
import threading
import time
import types
import unittest
from pathlib import Path
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parent))

import colab_yoga_bridge as cb  # noqa: E402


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
                         {"content/colab_yoga_token": b"secret", "content/colab_yoga_idle": b"0", "content/colab_yoga_load": b"my-model"})
        self.assertEqual(self.vm.files["content/colab_yoga_server.py"], Path(cb.__file__).read_bytes())
        self.assertLessEqual(len(self.vm.connections), 5, "five files, and the connection the wait had opened")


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
