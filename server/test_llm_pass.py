"""/llm/ of the server, against real HTTP on both sides: uvicorn in front, a small server in
llama-server's place behind."""

import http.client
import http.server
import json
import os
import socket
import sys
import threading
import time
import unittest
from unittest import mock

import httpx
import uvicorn

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import colab_yoga_server as srv  # noqa: E402

TOKEN = "test-token"
AUTH = {"Authorization": "Bearer " + TOKEN}


class Llama(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    seen: list = []
    gone = threading.Event()

    def log_message(self, *args):
        pass

    def read(self):
        if "Content-Length" in self.headers:
            return self.rfile.read(int(self.headers["Content-Length"]))
        out = b""
        while size := int(self.rfile.readline(), 16):
            out += self.rfile.read(size)
            self.rfile.readline()
        self.rfile.readline()
        return out

    def answer(self, body, **headers):
        self.send_response(200)
        for k, v in {"Content-Length": str(len(body)), **headers}.items():
            self.send_header(k.replace("_", "-"), v)
        self.end_headers()
        self.wfile.write(body)

    def note(self, body):
        self.seen.append((self.path, {k.lower(): v for k, v in self.headers.items()}, body))

    def do_GET(self):
        self.note(b"")
        self.answer(b"\x1f\x8bpage", Content_Encoding="gzip", Content_Type="text/html", ETag="x")

    def do_POST(self):
        body = self.read()
        self.note(body)
        if b"think" in body:  # a long prompt: no word until it is read
            try:
                while not self.gone.wait(0.05):
                    self.connection.settimeout(0.01)
                    try:
                        if not self.connection.recv(1):
                            self.gone.set()
                    except TimeoutError:
                        pass
            except OSError:
                self.gone.set()
            return
        if b"stream" not in body:
            return self.answer(b'{"ok":1}', Content_Type="application/json")
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Connection", "close")
        self.end_headers()
        try:
            for i in range(3 if b"short" in body else 2000):
                self.wfile.write(b"data: %d\n\n" % i)
                self.wfile.flush()
                time.sleep(0.02)
        except OSError:
            self.gone.set()


class PassToLlmTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.enterClassContext(mock.patch.object(srv, "API_TOKEN", TOKEN))
        cls.llama = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Llama)
        threading.Thread(target=cls.llama.serve_forever, daemon=True).start()
        cls.addClassCleanup(cls.llama.server_close)
        cls.addClassCleanup(cls.llama.shutdown)
        cls.sock = socket.create_server(("127.0.0.1", 0))
        cls.port = cls.sock.getsockname()[1]
        front = uvicorn.Server(uvicorn.Config(srv.create_app(), log_level="error"))
        thread = threading.Thread(target=front.run, kwargs={"sockets": [cls.sock]}, daemon=True)
        thread.start()

        def stop():
            front.should_exit = True
            thread.join(10)
        cls.addClassCleanup(stop)
        while not front.started:
            time.sleep(0.01)

    def setUp(self):
        Llama.seen.clear()
        self.model_at("http://127.0.0.1:%d" % self.llama.server_port)
        self.client = httpx.Client(base_url="http://127.0.0.1:%d" % self.port, headers=AUTH, trust_env=False, timeout=20)
        self.addCleanup(self.client.close)

    def model_at(self, url):
        self.enterContext(mock.patch.object(srv, "_LLM_CLIENT", httpx.AsyncClient(
            base_url=url, trust_env=False, timeout=httpx.Timeout(None, connect=2.0))))

    def test_it_needs_the_token(self):
        for headers in ({}, {"Authorization": "Bearer no"}):
            r = httpx.post("http://127.0.0.1:%d/llm/v1/chat/completions" % self.port, json={}, headers=headers, trust_env=False)
            self.assertEqual(r.status_code, 401)
        self.assertEqual(Llama.seen, [])

    def test_the_token_can_come_in_a_header_of_its_own(self):
        r = httpx.post("http://127.0.0.1:%d/llm/x" % self.port, headers={"X-Colab-Yoga-Token": TOKEN}, trust_env=False)
        self.assertEqual(r.headers["x-colab-yoga"], srv.SERVER_VERSION)
        self.assertNotIn("x-colab-yoga-token", Llama.seen[0][1])

    def test_a_request_and_its_answer_pass_as_they_are(self):
        body = json.dumps({"q": "你好"}, ensure_ascii=False).encode()
        r = self.client.post("/llm/v1/chat/completions/a%2Fb?a=1&a=2", content=body,
                             headers={"Origin": "http://127.0.0.1:9", "Content-Type": "application/json", "X-Mine": "yes",
                                      "X-API-Key": "local", "Api-Key": "local", "X-Colab-Runtime-Proxy-Token": "proxy",
                                      "Cookie": "google=private"})
        self.assertEqual(r.json(), {"ok": 1})
        (path, headers, got), = Llama.seen
        self.assertEqual((path, got, headers["x-mine"]), ("/v1/chat/completions/a%2Fb?a=1&a=2", body, "yes"))
        self.assertNotIn("authorization", headers)
        self.assertNotIn("origin", headers)
        for key in ("x-api-key", "api-key", "x-colab-runtime-proxy-token", "cookie"):
            self.assertNotIn(key, headers)
        self.assertEqual(headers["host"], "127.0.0.1:%d" % self.llama.server_port)

    def test_a_large_body_arrives_whole(self):
        body = os.urandom(12 << 20)
        self.assertEqual(self.client.post("/llm/x", content=body).json(), {"ok": 1})
        self.assertEqual(Llama.seen[0][2], body)

    def test_a_compressed_page_is_not_touched(self):
        with self.client.stream("GET", "/llm/") as r:
            self.assertEqual(b"".join(r.iter_raw()), b"\x1f\x8bpage")
        self.assertEqual((r.headers["content-encoding"], r.headers["etag"]), ("gzip", "x"))
        self.assertEqual(Llama.seen[0][0], "/")

    def test_every_event_is_pushed_out(self):
        body = self.client.post("/llm/v1/chat/completions", content=b"stream short").content
        self.assertEqual(body.replace(srv.STREAM_PUSH, b""), b"data: 0\n\ndata: 1\n\ndata: 2\n\n")
        self.assertGreater(body.count(srv.STREAM_PUSH), 0)

    def test_a_client_that_leaves_ends_the_generation(self):
        Llama.gone.clear()
        c = http.client.HTTPConnection("127.0.0.1", self.port, timeout=10)
        c.request("POST", "/llm/x", b"stream", AUTH)
        c.getresponse().read(10)
        c.close()
        self.assertTrue(Llama.gone.wait(5), "llama-server went on for nobody")

    def test_a_client_that_leaves_before_the_first_word_ends_it_too(self):
        Llama.gone.clear()
        c = http.client.HTTPConnection("127.0.0.1", self.port, timeout=10)
        c.request("POST", "/llm/x", b"think", AUTH)
        while not Llama.seen:
            time.sleep(0.01)
        time.sleep(0.2)
        self.assertFalse(Llama.gone.is_set())
        c.close()
        self.assertTrue(Llama.gone.wait(5), "llama-server went on for nobody")

    def test_without_a_model_it_says_so(self):
        with socket.socket() as s:
            s.bind(("127.0.0.1", 0))
            free = s.getsockname()[1]
        self.model_at("http://127.0.0.1:%d" % free)
        r = self.client.get("/llm/v1/models")
        self.assertEqual((r.status_code, r.json()["error"]["code"]), (503, 503))


if __name__ == "__main__":
    unittest.main()
