"""The local address over real sockets: a stand-in for the server on the VM behind Colab's proxy, the
gateway in front of it, and clients as browsers and agents are."""
import http.client
import json
import os
import subprocess
import sys
import tempfile
import threading
import time
import unittest
import unittest.mock
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import local_address as la  # noqa: E402


class Vm(BaseHTTPRequestHandler):
    """The server on the VM, and Colab's proxy where it answers by itself."""
    protocol_version = "HTTP/1.1"
    seen: list = []
    left = threading.Event()

    def log_message(self, *args):
        pass

    def do_GET(self):
        body = self.rfile.read(int(self.headers.get("Content-Length") or 0))
        Vm.seen.append((self.command, self.path, dict(self.headers), body))
        if self.path == "/llm/slow":
            self.connection.settimeout(10)
            try:
                if not self.connection.recv(1):
                    Vm.left.set()
            except OSError:
                Vm.left.set()
            self.close_connection = True
            return
        status, mark, server = 200, True, "uvicorn"
        if self.path == "/llm/gone":
            status, mark, server = 502, False, "ESF"
        elif self.path == "/llm/old":
            status, mark = 404, False
        elif self.headers.get(la.TOKEN_HEADER) != "t-1":
            status = 401
        self.send_response_only(status)
        self.send_header("Server", server)
        self.send_header("Set-Cookie", "google=1")
        if mark:
            self.send_header(la.SERVER_MARK, "1.5.1")
        if self.path == "/llm/stream":
            self.send_header("Content-Type", "text/event-stream")
            self.send_header("Transfer-Encoding", "chunked")
            self.end_headers()
            for piece in (b"data: 1\n\n" + la.STREAM_PUSH[:100], la.STREAM_PUSH[100:], b"data: 2\n\n", la.STREAM_PUSH, b": mine\n\n"):
                self.wfile.write(b"%x\r\n%s\r\n" % (len(piece), piece))
                self.wfile.flush()
                time.sleep(0.02)
            self.wfile.write(b"0\r\n\r\n")
            return
        out = json.dumps({"path": self.path, "got": len(body)}).encode()
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(out)))
        self.end_headers()
        if self.command != "HEAD":
            self.wfile.write(out)

    do_POST = do_HEAD = do_PUT = do_GET


def serve(handler):
    s = ThreadingHTTPServer(("127.0.0.1", 0), handler)
    s.daemon_threads = True
    threading.Thread(target=s.serve_forever, daemon=True).start()
    return s


class GatewayTests(unittest.TestCase):
    def setUp(self):
        Vm.seen, Vm.left = [], threading.Event()
        self.vm = serve(Vm)
        self.addCleanup(self.vm.server_close)
        self.addCleanup(self.vm.shutdown)
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.dir = tmp.name
        self.token("t-1")
        self.finds, self.refetched = 0, threading.Event()

        def find():
            self.finds += 1
            return f"http://127.0.0.1:{self.vm.server_port}", "pass-1", 3600.0

        self.g = la.Gateway(self.dir, "C:/app", find, self.refetched.set, port=0)
        self.g.keep_open()
        self.addCleanup(self.g.close_public)
        self.port = self.g._public.server_port
        self.door = la.Server(("127.0.0.1", 0), la.Private, self.g)
        threading.Thread(target=self.door.serve_forever, daemon=True).start()
        self.addCleanup(self.door.server_close)
        self.addCleanup(self.door.shutdown)

    def token(self, t):
        Path(self.dir, "server_token.json").write_text(json.dumps({"token": t}), encoding="utf-8")

    def ask(self, method, path, headers=None, body=None, port=None, host=None):
        conn = http.client.HTTPConnection("127.0.0.1", port or self.port, timeout=10)
        self.addCleanup(conn.close)
        h = dict(headers or {})
        h.setdefault("Host", host or f"127.0.0.1:{port or self.port}")
        conn.request(method, path, body=body, headers=h)
        r = conn.getresponse()
        return r, r.read()

    def test_passes_on_with_our_credentials_and_not_the_clients(self):
        r, body = self.ask("POST", "/v1/chat/completions?x=1", {"Authorization": "Bearer mine", "Cookie": "a=b", "X-Mine": "yes",
                                                              "Origin": "http://localhost:5173"}, b"hello")
        self.assertEqual((r.status, json.loads(body)), (200, {"path": "/llm/v1/chat/completions?x=1", "got": 5}))
        _, _, h, sent = Vm.seen[0]
        self.assertEqual(sent, b"hello")
        self.assertEqual((h[la.TOKEN_HEADER], h[la.PASS_HEADER], h["X-Mine"]), ("t-1", "pass-1", "yes"))
        for k in ("Authorization", "Cookie", "Origin"):
            self.assertNotIn(k, h)
        self.assertIsNone(r.getheader("Set-Cookie"))
        self.assertIsNone(r.getheader(la.SERVER_MARK))
        self.assertEqual(r.getheader("Access-Control-Allow-Origin"), "http://localhost:5173")

    def test_a_chunked_request_and_a_head_keep_the_connection(self):
        conn = http.client.HTTPConnection("127.0.0.1", self.port, timeout=10)
        self.addCleanup(conn.close)
        conn.request("POST", "/a", body=iter([b"abc", b"defg"]), headers={"Transfer-Encoding": "chunked"}, encode_chunked=True)
        self.assertEqual(json.loads(conn.getresponse().read())["got"], 7)
        conn.request("HEAD", "/b")
        r = conn.getresponse()
        self.assertEqual((r.status, r.read()), (200, b""))
        conn.request("GET", "/c")
        self.assertEqual(json.loads(conn.getresponse().read())["path"], "/llm/c")
        self.assertEqual(self.finds, 1)

    def test_a_stream_arrives_without_the_pushes(self):
        r, body = self.ask("GET", "/stream")
        self.assertEqual(body, b"data: 1\n\ndata: 2\n\n: mine\n\n")
        self.assertEqual(r.getheader("Content-Type"), "text/event-stream")

    def test_who_leaves_ends_the_work(self):
        conn = http.client.HTTPConnection("127.0.0.1", self.port, timeout=10)
        conn.request("GET", "/slow")
        deadline = time.time() + 5
        while not Vm.seen and time.time() < deadline:
            time.sleep(0.02)
        conn.close()
        self.assertTrue(Vm.left.wait(5))

    def test_pages_of_other_sites_are_refused(self):
        for headers, host in (({"Origin": "https://evil.example"}, None), ({"Origin": "null"}, None), ({}, f"evil.example:{self.port}"),
                              ({"Sec-Fetch-Site": "cross-site", "Sec-Fetch-Mode": "no-cors"}, None)):
            with self.subTest(headers=headers, host=host):
                r, body = self.ask("GET", "/v1/models", headers, host=host)
                self.assertEqual((r.status, json.loads(body)["error"]["type"]), (403, "colab_yoga"))
                self.assertIsNone(r.getheader("Access-Control-Allow-Origin"))
        self.assertEqual(Vm.seen, [])
        r, _ = self.ask("GET", "/", {"Sec-Fetch-Site": "cross-site", "Sec-Fetch-Mode": "navigate"})
        self.assertEqual(r.status, 200)  # a link to the chat page
        r, _ = self.ask("OPTIONS", "/v1/models", {"Origin": "vscode-webview://x", "Access-Control-Request-Method": "POST"})
        self.assertEqual((r.status, r.getheader("Access-Control-Allow-Origin")), (204, "vscode-webview://x"))

    def test_says_what_is_wrong_behind_it(self):
        for path, why in (("/old", la.OLD_SERVER), ("/gone", la.LOST_SERVER)):
            r, body = self.ask("GET", path)
            self.assertEqual((r.status, json.loads(body)["error"]["message"]), (502, why))
        self.token("stale")
        self.g.way.reached()
        r, body = self.ask("GET", "/v1/models")
        self.assertEqual((r.status, json.loads(body)["error"]["message"]), (502, la.BAD_TOKEN))
        self.assertTrue(self.refetched.wait(2))

    def test_the_console_reaches_the_server_by_its_key_alone(self):
        port = self.door.server_port
        self.assertEqual(self.ask("GET", "/server/api/status", port=port)[0].status, 403)
        r, body = self.ask("POST", "/server/api/touch", {la.KEY_HEADER: self.g.key}, b"{}", port)
        self.assertEqual((r.status, json.loads(body)["path"]), (200, "/api/touch"))
        self.token("stale")
        self.assertEqual(self.ask("GET", "/server/api/status", {la.KEY_HEADER: self.g.key}, port=port)[0].status, 401)

    def test_an_agents_request_goes_to_the_console_and_back(self):
        r, body = self.ask("POST", "/mcp", body=b"{}")
        self.assertEqual((r.status, json.loads(body)["error"]["message"]), (503, la.NO_CONSOLE))
        self.assertEqual(self.ask("GET", "/mcp")[0].status, 405)

        def console():
            _, said = self.ask("POST", "/mcp/next", {la.KEY_HEADER: self.g.key}, b"", self.door.server_port)
            one = json.loads(said)
            answer = {"id": one["id"], "status": 200, "body": one["request"].upper()}
            self.ask("POST", "/mcp/answer", {la.KEY_HEADER: self.g.key}, json.dumps(answer).encode(), self.door.server_port)

        t = threading.Thread(target=console)
        t.start()
        while not self.g.console.there():
            time.sleep(0.01)
        r, body = self.ask("POST", "/mcp", body='{"q":"问"}'.encode())
        t.join()
        self.assertEqual((r.status, body.decode()), (200, '{"Q":"问"}'))
        self.assertEqual(Vm.seen, [])

    def test_the_pipe_answers_as_the_door_does(self):
        out, done = [], threading.Event()

        def write(line):
            out.append(json.loads(line))
            if len(out) == 2:
                done.set()

        ask = {"port": self.door.server_port, "key": self.g.key, "method": "POST", "path": "/server/api/touch", "body": "{}", "timeout": 5}
        la.pipe([json.dumps({**ask, "id": 1}) + "\n", json.dumps({**ask, "id": 2, "port": 1}) + "\n"], write)
        self.assertTrue(done.wait(10))
        by = {m["id"]: m for m in out}
        self.assertEqual((by[1]["status"], json.loads(by[1]["body"])["path"]), (200, "/api/touch"))
        self.assertIn("error", by[2])

    def test_a_console_that_quit_is_not_waited_for(self):
        conn = http.client.HTTPConnection("127.0.0.1", self.door.server_port, timeout=10)
        conn.request("POST", "/mcp/next", body=b"", headers={la.KEY_HEADER: self.g.key})
        while not self.g.console.there():
            time.sleep(0.01)
        conn.close()
        time.sleep(2.6)
        t0 = time.monotonic()
        r, body = self.ask("POST", "/mcp", body=b"{}")
        self.assertEqual((r.status, json.loads(body)["error"]["message"]), (503, la.NO_CONSOLE))
        self.assertLess(time.monotonic() - t0, 1)

    def test_one_that_is_told_to_stop_is_nobodys_any_more(self):
        own, port = {la.KEY_HEADER: self.g.key}, self.door.server_port
        self.assertEqual(self.ask("GET", "/identity", own, port=port)[0].status, 200)
        self.ask("POST", "/stop", own, b"", port)
        self.assertEqual([self.ask(m, p, own, port=port)[0].status for m, p in (("GET", "/identity"), ("POST", "/mcp/next"))], [503, 503])

    def test_what_an_agent_was_told_did_not_happen_does_not_happen_later(self):
        self.g.console.seen = time.monotonic()  # it has just quit
        with unittest.mock.patch.object(la, "ASK_S", 0.1):
            self.assertEqual(self.ask("POST", "/mcp", body=b"release")[0].status, 503)
        with unittest.mock.patch.object(la, "POLL_S", 0.6):
            self.assertIsNone(self.g.console.next(lambda: False))

    def test_makes_room_for_the_go_console_of_the_same_profile(self):
        own = {la.CARE_HEADER: la.owner_of(self.dir)}
        r, body = self.ask("GET", la.CARE, own)
        self.assertEqual(json.loads(body)["config"], self.dir)
        self.assertEqual(self.ask("POST", la.CARE + "/stop", {la.CARE_HEADER: "someone"})[0].status, 403)
        self.assertEqual(self.ask("POST", la.CARE + "/stop", own)[0].status, 200)
        deadline = time.time() + 3
        while self.g._public and time.time() < deadline:
            time.sleep(0.02)
        self.assertIsNone(self.g._public)
        self.g.keep_open()
        self.assertEqual((self.g._public, self.g.problem), (None, la.OTHER_CONSOLE))


class WayTests(unittest.TestCase):
    def setUp(self):
        self.t, self.asked, self.next = 1000.0, 0, None

        def find():
            self.asked += 1
            if isinstance(self.next, Exception):
                raise self.next
            return f"https://m{self.asked}.colab.dev", f"p{self.asked}", 3600.0

        self.w = la.Way(find, lambda: self.t)

    def settle(self):
        with self.w._lock:
            while self.w._asking:
                self.w._lock.wait()

    def test_one_question_serves_until_the_pass_is_about_to_end(self):
        self.assertEqual(self.w.get()[1], "p1")
        self.t += 3000
        self.assertEqual((self.w.get()[1], self.asked), ("p1", 1))
        self.t += 400  # 200 s left: the old one serves while the next is asked for
        self.assertEqual(self.w.get()[1], "p1")
        self.settle()
        self.assertEqual(self.w.get()[1], "p2")

    def test_a_failure_rests_longer_each_time(self):
        self.next = RuntimeError("没有实例")
        for wait in (5, 10, 20, 30, 30):
            before = self.asked
            with self.assertRaisesRegex(la.Refused, "没有实例"):
                self.w.get()
            self.assertEqual(self.asked, before + 1)
            self.t += wait - 1
            with self.assertRaises(la.Refused):
                self.w.get()
            self.assertEqual(self.asked, before + 1)
            self.t += 1

    def test_forgotten_while_asked(self):
        go, asked, got = threading.Event(), [], []

        def find():
            asked.append(len(asked))
            go.wait(5)
            return f"https://m{len(asked)}.colab.dev", f"p{len(asked)}", 3600.0

        w = la.Way(find, lambda: self.t)
        t = threading.Thread(target=lambda: got.append(w.get()[1]))
        t.start()
        while not asked:
            time.sleep(0.01)
        w.forget()
        go.set()
        t.join(5)
        self.assertEqual(got, ["p2"])  # what the first question brought was of the machine before


class ProcessTests(unittest.TestCase):
    def test_starts_once_is_replaced_and_ends(self):
        with tempfile.TemporaryDirectory(ignore_cleanup_errors=True) as tmp:
            started = []

            def spawn(args):
                # As the bridge starts it: the script by its path, with nothing else on the module path.
                started.append(subprocess.Popen([sys.executable, "-s", "-X", "utf8", *args, "0"], cwd=tmp))
                return True

            self.addCleanup(lambda: [p.kill() for p in started if p.poll() is None])
            one = la.start(tmp, os.path.join(tmp, "app"), spawn)
            self.assertTrue(one["ok"], one)
            self.assertEqual(one["problem"], "")
            self.assertEqual(la.start(tmp, os.path.join(tmp, "app"), spawn), one)
            self.assertEqual(len(started), 1)
            other = la.start(tmp, os.path.join(tmp, "app2"), spawn)
            self.assertNotEqual(other["key"], one["key"])
            self.assertEqual(started[0].wait(10), 0)
            self.assertEqual(la.stop(tmp, 0), {"ok": True, "running": True} if started[1].poll() is None else {"ok": True, "running": False})
            self.assertEqual(started[1].wait(10), 0)
            self.assertEqual(la.stop(tmp), {"ok": True, "running": False})
            self.assertFalse(os.path.exists(os.path.join(tmp, la.STATE)))


if __name__ == "__main__":
    unittest.main()
