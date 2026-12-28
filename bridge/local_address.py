"""The local address: whatever machine serves today, the web chat and the API are at
http://127.0.0.1:3427 on this PC.

It is a process of its own, so that the console can close, restart or be replaced while an agent
goes on talking to the model. Every request is passed on, unread and unlogged, through the port
proxy Colab itself has for a runtime to the server's /llm/, which hands it to the model. Neither a
tailnet nor anybody else's tunnel is needed. It ends itself once there is neither a console nor a
machine.

Two doors:

- PORT, for the chat page and for agents. It answers this PC only and asks for no key. /mcp is the
  console's MCP server: the console keeps a request open at the other door (ask_next) and is
  handed what agents ask, as the runtime it is written on has no server of its own.
- a port of its own choosing, for the console, by a key only this user's files hold
  (local_address.json). The console's own calls to the server on the VM pass here too.

`run` is the process; `start` and `stop` are the console's side, by way of the bridge.
"""
from __future__ import annotations

import base64
import contextlib
import hashlib
import http.client
import json
import os
import queue
import secrets
import select
import socket
import ssl
import subprocess
import sys
import threading
import time
import urllib.error
import urllib.request
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import unquote, urlsplit

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))  # the bundled Python looks nowhere by itself

import json_file  # noqa: E402

PORT = 3427
STATE = "local_address.json"
KEY_HEADER = "X-Colab-Yoga-Key"

TOKEN_HEADER = "X-Colab-Yoga-Token"
PASS_HEADER = "X-Colab-Runtime-Proxy-Token"
SERVER_MARK = "X-Colab-Yoga"  # on every answer of the server: without it, it is the proxy's own

SPARE_S = 5 * 60   # a pass is renewed this long before it ends
RETRY_S = 5        # after a failure it is asked for again no sooner than this,
REST_S = 30        # twice as long after each, up to this: every question starts a bridge
LINGER_S = 10 * 60  # without a console and a machine, until the process ends
POLL_S = 25        # how long the console's question for the next agent request stays open
ASK_S = 75         # how long an agent waits for the console; its tools take 50 s at most

# What the server adds after each event to have Colab's proxy hand it on at once.
STREAM_PUSH = b":" + b" " * 4096 + b"\n\n"

# The care the Go console takes of its own process, by which either edition makes room for the other.
CARE = "/.colab-yoga"
CARE_HEADER = "X-Colab-Yoga-Local"

OLD_SERVER = "后端是旧版，还不支持本机地址。在「连接」页点「重新部署后端」，模型不受影响。"
LOST_SERVER = "后端暂时没有应答，几秒后再试。"
BAD_TOKEN = "控制令牌已换，正在从云端重新取，几秒后再试。"
NO_CONSOLE = "Colab-yoga 没有开着。打开它，再试一次。"
PORT_TAKEN = f"端口 {PORT} 被其他程序占用。腾出端口后，Colab-yoga 会自动重试。"
OTHER_CONSOLE = f"另一个 Colab-yoga 正在提供端口 {PORT}。退出它以后，这里会自动接上。"

_HOP = {"connection", "keep-alive", "proxy-authenticate", "proxy-authorization", "te", "trailer",
        "transfer-encoding", "upgrade", "host", "content-length", "proxy-connection"}
# Cookies belong to 127.0.0.1 whatever the port, so these are other programs'. Where a request comes
# from was judged here; llama-server would judge it again, by rules that know nothing of this address.
_NOT_SENT = _HOP | {"cookie", "origin", "referer", "sec-fetch-site", "sec-fetch-mode", "sec-fetch-dest",
                    "sec-fetch-user", "authorization", "x-api-key", "api-key",
                    TOKEN_HEADER.lower(), PASS_HEADER.lower()}
# Google's proxy speaks for itself here: none of it is for the client.
_NOT_ANSWERED = _HOP | {"set-cookie", "via", "alt-svc", "access-control-allow-origin",
                        "access-control-allow-credentials", SERVER_MARK.lower()}


def version() -> str:
    """Changes with the code the process runs and with no other: a new console leaves it, and the
    conversations through it, in place."""
    with open(os.path.abspath(__file__), "rb") as f:
        return hashlib.sha256(f.read()).hexdigest()[:12]


def _same_path(a: str, b: str) -> bool:
    return os.path.normcase(os.path.normpath(a)) == os.path.normcase(os.path.normpath(b))


def owner_of(config_dir: str) -> str:
    """Names a profile in the care's header, as ownerOf in the Go console's localaddress.go."""
    return hashlib.sha256(os.path.normpath(config_dir).lower().encode("utf-8")).hexdigest()


class Refused(Exception):
    """Why a request was not passed on: a status and a sentence."""

    def __init__(self, status: int, message: str):
        super().__init__(message)
        self.status = status


# ─── The way to the machine ──────────────────────────────────────────────────

class Way:
    """Where the machine's server answers through Colab's port proxy, and the pass for it. `find`
    asks the bridge; one question at a time is under way, and whoever needs its answer waits."""

    def __init__(self, find, now=time.time):
        self._find, self._now = find, now
        self._lock = threading.Condition()
        self._epoch = 0  # counts forget: an answer to a question from before it is dropped
        self._asking = False
        self._reset()

    def _reset(self) -> None:
        self._url, self._pass, self._ends = "", "", 0.0
        self._failed, self._tried, self._doubt, self._losses = "", 0.0, False, 0

    def forget(self) -> None:
        """The machine was released, or another one woke."""
        with self._lock:
            self._epoch += 1
            self._reset()

    def lost(self) -> None:
        """Nothing answered at the end of the way. It is asked for again, but not at every request: a
        server that is down or being deployed comes back at the same one, which serves until then."""
        with self._lock:
            self._doubt = True

    def reached(self) -> None:
        with self._lock:
            self._doubt, self._losses = False, 0

    def get(self) -> tuple[str, str]:
        with self._lock:
            while True:
                now = self._now()
                left = self._ends - now
                rest = min(RETRY_S << min(max(self._losses - 1, 0), 8), REST_S)
                resting = (self._failed or self._doubt) and now - self._tried < rest
                if not self._asking and not resting and (not self._url or left < SPARE_S or self._doubt):
                    self._asking = True
                    threading.Thread(target=self._ask, args=(self._epoch,), daemon=True).start()
                if self._url and left > 0 and not (self._doubt and self._asking):
                    return self._url, self._pass  # one about to end serves while the next is asked for
                if not self._asking:
                    raise Refused(503, self._failed or LOST_SERVER)
                self._lock.wait()

    def _ask(self, epoch: int) -> None:
        try:
            url, pass_, lasts = self._find()
            failed = ""
        except Exception as e:  # whatever it was, those who wait must hear of it
            url, pass_, lasts, failed = "", "", 0.0, str(e) or type(e).__name__
        with self._lock:
            if epoch == self._epoch:
                self._tried, self._failed = self._now(), failed
                if failed or self._doubt:
                    self._losses += 1
                if not failed or self._doubt:  # none, when what was in doubt is not there any more
                    self._url, self._pass, self._ends = url, pass_, self._now() + lasts
                self._doubt = False
            self._asking = False
            self._lock.notify_all()


# ─── Connections to Google ───────────────────────────────────────────────────

class Upstream:
    """HTTPS connections kept for the next request. Google is behind the system's proxy for many."""

    IDLE_S = 60
    KEPT = 16

    def __init__(self):
        self._idle: dict[tuple, list] = {}
        self._lock = threading.Lock()
        self._tls = None

    def _context(self) -> ssl.SSLContext:
        if self._tls is None:
            import certifi
            tls = ssl.create_default_context()
            tls.load_verify_locations(certifi.where())  # the bundled Python on macOS brings none
            self._tls = tls
        return self._tls

    @staticmethod
    def _proxy_for(scheme: str, host: str) -> str:
        if host in ("127.0.0.1", "localhost") or urllib.request.proxy_bypass(host):
            return ""
        proxies = urllib.request.getproxies()
        return proxies.get(scheme) or proxies.get("all") or ""

    def take(self, base: str) -> tuple[tuple, http.client.HTTPConnection]:
        at = urlsplit(base)
        proxy = self._proxy_for(at.scheme, at.hostname)
        key = (at.scheme, at.hostname, at.port, proxy)
        with self._lock:
            kept = self._idle.get(key, [])
            while kept:
                conn, since = kept.pop()
                # Readable with nothing asked: the other side has closed it.
                if time.monotonic() - since < self.IDLE_S and conn.sock and not select.select([conn.sock], [], [], 0)[0]:
                    return key, conn
                conn.close()
        return key, self._open(at, proxy)

    def _open(self, at, proxy: str) -> http.client.HTTPConnection:
        port = at.port or (443 if at.scheme == "https" else 80)
        if proxy:
            via = urlsplit(proxy if "://" in proxy else "http://" + proxy)
            if via.scheme not in ("http", "https"):
                raise Refused(502, f"系统代理是 {via.scheme} 类型，本机地址只能走 HTTP 代理。")
            where = (via.hostname, via.port or 8080)
            headers = {}
            if via.username:
                word = f"{unquote(via.username)}:{unquote(via.password or '')}"
                headers["Proxy-Authorization"] = "Basic " + base64.b64encode(word.encode()).decode()
        else:
            where = (at.hostname, port)
        if at.scheme == "https":
            conn = http.client.HTTPSConnection(*where, timeout=15, context=self._context())
        else:
            conn = http.client.HTTPConnection(*where, timeout=15)
        if proxy:
            conn.set_tunnel(at.hostname, port, headers)
        conn.connect()
        # Only connecting has a limit: a long prompt is read for minutes before the first token.
        conn.sock.settimeout(None)
        conn.sock.setsockopt(socket.SOL_SOCKET, socket.SO_KEEPALIVE, 1)
        conn.sock.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
        return conn

    def give_back(self, key: tuple, conn: http.client.HTTPConnection) -> None:
        with self._lock:
            kept = self._idle.setdefault(key, [])
            if len(kept) < self.KEPT:
                kept.append((conn, time.monotonic()))
                return
        conn.close()


class Unpushed:
    """An event stream without the server's STREAM_PUSH. What may be the beginning of one is held
    until the next piece tells."""

    def __init__(self):
        self._held = b""

    def take(self, piece: bytes) -> bytes:
        held = (self._held + piece).replace(STREAM_PUSH, b"")
        # Whole pushes are gone, so only the end can hold the start of one.
        at = held.find(b":", max(0, len(held) - len(STREAM_PUSH) + 1))
        while at >= 0 and not STREAM_PUSH.startswith(held[at:]):
            at = held.find(b":", at + 1)
        cut = len(held) if at < 0 else at
        self._held = held[cut:]
        return held[:cut]

    def rest(self) -> bytes:
        held, self._held = self._held, b""
        return held


# ─── What agents ask of the console ──────────────────────────────────────────

class Asked:
    """One request of an agent, on its way to the console and back."""

    def __init__(self, body: str):
        self.id, self.body = secrets.token_hex(8), body
        self.done = threading.Event()
        self.status, self.answer = 503, ""


class Console:
    """The console as this process sees it: the question it keeps open, and when it last did."""

    def __init__(self):
        self._next: queue.Queue[Asked] = queue.Queue()
        self._open: dict[str, Asked] = {}
        self._lock = threading.Lock()
        self._waiting = 0
        self.seen = 0.0

    def there(self) -> bool:
        with self._lock:
            return self._waiting > 0 or time.monotonic() - self.seen < 2

    def next(self, left) -> Asked | None:
        """The next request, for a console that waits for it. `left` tells that it does no longer: it
        has quit, and what comes is not for it."""
        with self._lock:
            self._waiting += 1
        try:
            until = time.monotonic() + POLL_S
            while time.monotonic() < until and not left():
                with contextlib.suppress(queue.Empty):
                    one = self._next.get(timeout=0.25)
                    with self._lock:
                        wanted = one.id in self._open  # else the agent was told that nothing was done
                    if wanted and not left():
                        return one
                    if wanted:
                        self._next.put(one)
            return None
        finally:
            with self._lock:
                self._waiting -= 1
                self.seen = time.monotonic()

    def ask(self, body: str) -> tuple[int, str]:
        if not self.there():
            raise Refused(503, NO_CONSOLE)
        one = Asked(body)
        with self._lock:
            self._open[one.id] = one
        self._next.put(one)
        try:
            if not one.done.wait(ASK_S):
                raise Refused(503, "Colab-yoga 没有回应，稍后再试。")
            return one.status, one.answer
        finally:
            with self._lock:
                self._open.pop(one.id, None)

    def answered(self, id_: str, status: int, answer: str) -> None:
        with self._lock:
            one = self._open.get(id_)
        if one:  # else the agent has given up
            one.status, one.answer = status, answer
            one.done.set()


# ─── The process ─────────────────────────────────────────────────────────────

class Gateway:
    def __init__(self, config_dir: str, app_dir: str, find, refetch, port: int = PORT):
        self.config_dir, self.app_dir, self.port = config_dir, app_dir, port
        self.way, self.upstream, self.console = Way(find), Upstream(), Console()
        self.key = secrets.token_hex(24)
        self.problem = PORT_TAKEN  # why the address does not answer; "" when it does
        self.stopping = threading.Event()
        self._refetch, self._refetching = refetch, threading.Lock()
        self._public: Server | None = None
        self._leave_until = 0.0
        self.active = 0
        self._count = threading.Lock()

    def token(self) -> str:
        try:
            with open(os.path.join(self.config_dir, "server_token.json"), "r", encoding="utf-8") as f:
                return str(json.load(f).get("token") or "")
        except (OSError, ValueError, AttributeError):
            return ""

    def token_refused(self) -> None:
        """The token here is not the server's: have the bridge fetch it, one at a time."""
        def fetch():
            try:
                self._refetch()
                time.sleep(10)
            finally:
                self._refetching.release()

        if self._refetching.acquire(blocking=False):
            threading.Thread(target=fetch, daemon=True).start()

    @contextlib.contextmanager
    def answering(self):
        with self._count:
            self.active += 1
        try:
            yield
        finally:
            with self._count:
                self.active -= 1

    # The address is somebody else's while they have the port; it is tried again until it is free.
    def keep_open(self) -> None:
        if self._public or time.monotonic() < self._leave_until:
            return
        try:
            self._public = Server(("127.0.0.1", self.port), Public, self)
        except OSError:
            self.problem = _who_has(self.port, self.config_dir)
            return
        self.problem = ""
        threading.Thread(target=self._public.serve_forever, kwargs={"poll_interval": 0.2}, daemon=True).start()

    def make_room(self) -> None:
        """The Go console of the same profile wants the port for a process of its own."""
        self._leave_until = time.monotonic() + 15
        self.problem = OTHER_CONSOLE
        self.close_public()

    def close_public(self) -> None:
        public, self._public = self._public, None
        if public:
            public.shutdown()
            public.server_close()

    def identity(self) -> dict:
        return {"version": version(), "app_dir": self.app_dir, "config": self.config_dir, "pid": os.getpid(),
                "problem": self.problem}

    def send(self, method: str, path: str, headers: list, body: bytes | None, watch=None):
        """One request to the server on the VM: the response, and how to be done with it."""
        base, pass_ = self.way.get()
        at = urlsplit(base)
        try:
            key, conn = self.upstream.take(base)
        except (OSError, http.client.HTTPException) as e:
            self.way.lost()
            raise Refused(502, f"到云端的连接断了（{_short(e)}）。") from e
        left = watch(conn) if watch else contextlib.nullcontext()
        try:
            with left:
                conn.putrequest(method, path, skip_host=True, skip_accept_encoding=True)
                conn.putheader("Host", at.netloc)
                for k, v in headers:
                    conn.putheader(k, v.encode("latin-1", "replace"))
                conn.putheader(TOKEN_HEADER, self.token())
                conn.putheader(PASS_HEADER, pass_)
                if body is not None:
                    conn.putheader("Content-Length", str(len(body)))
                conn.endheaders(body)
                answer = conn.getresponse()
        except (OSError, http.client.HTTPException) as e:
            conn.close()
            if getattr(left, "gone", False):
                raise ConnectionAbortedError from e  # it was the client who left
            self.way.lost()
            raise Refused(502, f"到云端的连接断了（{_short(e)}）。") from e
        if not answer.getheader(SERVER_MARK):
            old = answer.getheader("Server") == "uvicorn"
            conn.close()
            if old:
                raise Refused(502, OLD_SERVER)
            self.way.lost()
            raise Refused(502, LOST_SERVER)
        self.way.reached()

        def done():
            if answer.isclosed() and not answer.will_close:
                self.upstream.give_back(key, conn)
            else:
                conn.close()

        return answer, done


def _short(e: BaseException) -> str:
    if isinstance(e, TimeoutError):
        return "超时"
    if isinstance(e, ConnectionRefusedError):
        return "拒绝连接"
    if isinstance(e, socket.gaierror):
        return "找不到主机"
    if isinstance(e, ConnectionResetError):
        return "连接被重置"
    return type(e).__name__


class Server(ThreadingHTTPServer):
    daemon_threads = True
    block_on_close = False
    # On Windows the option lets two programs have one port, each hearing some of the requests.
    allow_reuse_address = sys.platform != "win32"
    request_queue_size = 64

    def __init__(self, at, handler, gateway: Gateway):
        self.gateway = gateway
        super().__init__(at, handler)

    def server_bind(self):
        if sys.platform == "win32":
            self.socket.setsockopt(socket.SOL_SOCKET, socket.SO_EXCLUSIVEADDRUSE, 1)
        self.socket.bind(self.server_address)  # HTTPServer's own also looks up this PC's name, for seconds
        self.server_address = self.socket.getsockname()
        self.server_name, self.server_port = self.server_address[:2]

    def handle_error(self, request, client_address):
        pass  # a client that left; there is no console to print to


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    timeout = 120  # an idle connection of a client
    server: Server

    def log_message(self, *args):
        pass

    def version_string(self):
        return "colab-yoga"

    @property
    def gateway(self) -> Gateway:
        return self.server.gateway

    def handle_one_request(self):
        # As the base class does, with one method for all of them.
        try:
            self.raw_requestline = self.rfile.readline(65537)
            if not self.raw_requestline or len(self.raw_requestline) > 65536:
                self.close_connection = True
                return
            if not self.parse_request():
                return
            self._answered = False
            with self.gateway.answering():
                try:
                    self.serve()
                except Refused as e:
                    if self._answered:  # halfway through an answer: cutting it off is all there is to say
                        self.close_connection = True
                    else:
                        self.refuse(e.status, str(e))
            self.wfile.flush()
        except (ConnectionError, TimeoutError):
            self.close_connection = True

    def serve(self) -> None:
        raise NotImplementedError

    def body(self) -> bytes | None:
        if "chunked" in (self.headers.get("Transfer-Encoding") or "").lower():
            out = bytearray()
            while True:
                size = int(self.rfile.readline(1024).split(b";")[0].strip() or b"0", 16)
                if size == 0:
                    while self.rfile.readline(65537).strip():
                        pass
                    return bytes(out)
                out += self.rfile.read(size)
                self.rfile.readline(8)
        length = self.headers.get("Content-Length")
        return None if length is None else self.rfile.read(int(length))

    def answer(self, status: int, body: bytes = b"", type_: str = "application/json; charset=utf-8", headers=()) -> None:
        self._answered = True
        self.send_response(status)
        for k, v in headers:
            self.send_header(k, v)
        if status != 204:
            if body:
                self.send_header("Content-Type", type_)
            self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        if self.command != "HEAD":
            self.wfile.write(body)

    def say(self, value, status: int = 200) -> None:
        self.answer(status, json.dumps(value, ensure_ascii=False).encode("utf-8"))

    def refuse(self, status: int, message: str) -> None:
        """In the shape OpenAI's and Anthropic's clients both read."""
        self.close_connection = True  # what is left of the request is not read
        self.answer(status, json.dumps({"type": "error", "error": {"code": status, "type": "colab_yoga", "message": message}},
                                       ensure_ascii=False).encode("utf-8"), headers=[("Connection", "close"), *self.leave()])

    def leave(self) -> list:
        """The headers that let a page of this PC read the answer."""
        return []


def _closed(client: socket.socket) -> bool:
    try:
        return bool(select.select([client], [], [], 0)[0]) and not client.recv(1, socket.MSG_PEEK)
    except (OSError, ValueError):
        return True


class Leaving:
    """Watches a client while the server has yet to answer. Reading a long prompt says nothing for
    minutes; who leaves meanwhile must not leave the model working for nobody."""

    def __init__(self, client: socket.socket, conn: http.client.HTTPConnection):
        self._client, self._conn, self._over, self.gone = client, conn, threading.Event(), False

    def __enter__(self):
        threading.Thread(target=self._watch, daemon=True).start()
        return self

    def __exit__(self, *_):
        self._over.set()

    def _watch(self):
        while not self._over.wait(0.5):
            if _closed(self._client):
                self.gone = True
                with contextlib.suppress(OSError, AttributeError):
                    self._conn.sock.shutdown(socket.SHUT_RDWR)
                return


def _loopback(name: str | None) -> bool:
    return name in ("localhost", "127.0.0.1")


def trusted_origin(origin: str) -> bool:
    """A page this PC serves itself, or an app's own (vscode-webview://, app://, tauri://). Not
    "null": a sandboxed frame of any site says so."""
    try:
        at = urlsplit(origin)
        if at.scheme in ("http", "https"):
            return _loopback(at.hostname)
        return bool(at.scheme)
    except ValueError:
        return False


class Public(Handler):
    """The address itself."""

    def leave(self) -> list:
        origin = self.headers.get("Origin")
        return [("Access-Control-Allow-Origin", origin), ("Vary", "Origin")] if origin and trusted_origin(origin) else []

    def serve(self) -> None:
        h, path = self.headers, self.path.split("?")[0]
        name, _, port = (h.get("Host") or "").rpartition(":")
        if not (_loopback(name) and port == str(self.server.server_port)):
            # A page elsewhere whose name was made to point here (DNS rebinding).
            raise Refused(403, f"This address answers only as 127.0.0.1:{self.server.server_port}.")
        if path.startswith(CARE):
            return self.care(path[len(CARE):])
        origin = h.get("Origin")
        if origin is None:
            # Without one, the browser still tells where a request comes from. Another site may link
            # to the chat page; it may not have the browser fetch or open anything else here.
            if h.get("Sec-Fetch-Site") in ("cross-site", "same-site") and not (
                    self.command == "GET" and path == "/" and h.get("Sec-Fetch-Mode") == "navigate"):
                raise Refused(403, "Pages of other sites may not use this address.")
        elif not trusted_origin(origin):
            raise Refused(403, "Pages of other sites may not use this address.")
        elif self.command == "OPTIONS" and h.get("Access-Control-Request-Method"):
            return self.answer(204, headers=[
                *self.leave(), ("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE"),
                ("Access-Control-Allow-Headers", h.get("Access-Control-Request-Headers") or "*"), ("Access-Control-Max-Age", "600")])
        if path == "/mcp":
            return self.mcp()
        self.pass_on()

    def care(self, what: str) -> None:
        """A page of any site can be made to send a request here, but not with this header: that takes
        a leave it does not get."""
        who, gateway = self.headers.get(CARE_HEADER), self.gateway
        if not who or self.headers.get("Origin"):
            raise Refused(403, "")
        if self.command == "GET" and not what:
            return self.say(gateway.identity())
        if self.command != "POST" or who != owner_of(gateway.config_dir):
            raise Refused(403, "")
        self.body()
        if what == "/forget":
            gateway.way.forget()
        elif what == "/stop":
            threading.Thread(target=gateway.make_room, daemon=True).start()
        else:
            raise Refused(404, "")
        self.answer(200)

    def mcp(self) -> None:
        if self.command != "POST":  # no stream to listen to, no session to end
            self.body()
            return self.answer(405, headers=[("Allow", "POST"), *self.leave()])
        body = self.body() or b""
        if len(body) > 1 << 20:
            raise Refused(413, "The request is too long.")
        status, answer = self.gateway.console.ask(body.decode("utf-8", "replace"))
        self.answer(status, answer.encode("utf-8"), headers=self.leave())

    def pass_on(self) -> None:
        body = self.body()
        headers = [(k, v) for k, v in self.headers.items() if k.lower() not in _NOT_SENT]
        answer, done = self.gateway.send(self.command, "/llm" + self.path, headers, body,
                                         watch=lambda conn: Leaving(self.connection, conn))
        try:
            if answer.status == 401:
                self.gateway.token_refused()
                raise Refused(502, BAD_TOKEN)
            self._answered = True
            self.send_response_only(answer.status, answer.reason)
            for k, v in answer.getheaders():
                if k.lower() not in _NOT_ANSWERED:
                    self.send_header(k, v)
            for k, v in self.leave():
                self.send_header(k, v)
            events = (answer.getheader("Content-Type") or "").startswith("text/event-stream")
            length = answer.getheader("Content-Length")
            bare = self.command == "HEAD" or answer.status in (204, 304)
            chunked = False
            if length is not None and not events:
                self.send_header("Content-Length", length)
            elif not bare:
                chunked = self.request_version == "HTTP/1.1"
                self.send_header(*(("Transfer-Encoding", "chunked") if chunked else ("Connection", "close")))
                self.close_connection = self.close_connection or not chunked
            self.end_headers()
            if not bare:
                self._copy(answer, events, chunked)
            else:
                answer.read()
        finally:
            done()

    def _copy(self, answer, events: bool, chunked: bool) -> None:
        clean = Unpushed()

        def write(piece: bytes) -> None:
            if piece:
                self.wfile.write(b"%x\r\n%s\r\n" % (len(piece), piece) if chunked else piece)

        while True:
            try:
                piece = answer.read1(64 << 10)
            except (OSError, http.client.HTTPException) as e:
                self.gateway.way.lost()
                raise Refused(502, "") from e
            if not piece:
                break
            write(clean.take(piece) if events else piece)
        write(clean.rest())
        if chunked:
            self.wfile.write(b"0\r\n\r\n")


class Private(Handler):
    """The console's door."""

    def serve(self) -> None:
        gateway, path = self.gateway, self.path
        if not secrets.compare_digest((self.headers.get(KEY_HEADER) or "").encode(), gateway.key.encode()):
            raise Refused(403, "")
        body = self.body()
        if path.startswith("/server/"):
            return self.to_server(path[len("/server"):], body)
        what = f"{self.command} {path}"
        if gateway.stopping.is_set() and what in ("GET /identity", "POST /mcp/next"):
            raise Refused(503, "")  # only finishing what is under way: the console is to start the next one
        if what == "GET /identity":
            self.say(gateway.identity())
        elif what == "POST /forget":
            gateway.way.forget()
            self.say({"ok": True})
        elif what == "POST /stop":
            gateway.stopping.set()
            self.say({"ok": True})
        elif what == "POST /mcp/next":
            one = gateway.console.next(lambda: gateway.stopping.is_set() or _closed(self.connection))
            self.say({"id": one.id, "request": one.body} if one else {})
        elif what == "POST /mcp/answer":
            said = json.loads(body or b"{}")
            gateway.console.answered(str(said["id"]), int(said["status"]), str(said["body"]))
            self.say({"ok": True})
        else:
            raise Refused(404, "")

    def to_server(self, path: str, body: bytes | None) -> None:
        """The console's own call to the server on the VM."""
        answer, done = self.gateway.send(self.command, path, [("Content-Type", "application/json")], body)
        try:
            said = answer.read()
        except (OSError, http.client.HTTPException) as e:
            self.gateway.way.lost()
            raise Refused(502, f"到云端的连接断了（{_short(e)}）。") from e
        finally:
            done()
        self.answer(answer.status, said, answer.getheader("Content-Type") or "application/json")


def _care(port: int, method: str, what: str, config_dir: str) -> dict | None:
    """Asks whoever has the port what the Go console's process answers. None: it is not one of ours."""
    conn = http.client.HTTPConnection("127.0.0.1", port, timeout=2)
    try:
        conn.request(method, CARE + what, headers={CARE_HEADER: owner_of(config_dir)})
        answer = conn.getresponse()
        said = answer.read(1 << 16)
        if method != "GET":
            return {} if answer.status == 200 else None
        found = json.loads(said)
        return found if isinstance(found, dict) and found.get("version") else None
    except (OSError, ValueError, http.client.HTTPException):
        return None
    finally:
        conn.close()


def _who_has(port: int, config_dir: str) -> str:
    """Why the port is not ours. A process the Go console of this profile left behind makes room."""
    found = _care(port, "GET", "", config_dir)
    if not found or not _same_path(str(found.get("config") or ""), config_dir):
        return PORT_TAKEN
    if "problem" not in found and not _go_console_runs(config_dir):  # not one of this edition's
        _care(port, "POST", "/stop", config_dir)
    return OTHER_CONSOLE


def _go_console_runs(config_dir: str) -> bool:
    try:
        with open(os.path.join(config_dir, "console_door.json"), "r", encoding="utf-8") as f:
            return _alive(int(json.load(f).get("pid") or 0))
    except (OSError, ValueError, AttributeError):
        return False


def _alive(pid: int) -> bool:
    if pid <= 0:
        return False
    if sys.platform != "win32":
        try:
            os.kill(pid, 0)
            return True
        except ProcessLookupError:
            return False
        except OSError:
            return True
    import ctypes
    k = ctypes.WinDLL("kernel32", use_last_error=True)
    k.OpenProcess.restype = ctypes.c_void_p
    handle = k.OpenProcess(0x00100000, False, pid)  # SYNCHRONIZE
    if not handle:
        return False
    try:
        return k.WaitForSingleObject(ctypes.c_void_p(handle), 0) == 0x102  # WAIT_TIMEOUT: not ended
    finally:
        k.CloseHandle(ctypes.c_void_p(handle))


def _machine_kept(config_dir: str) -> bool:
    """A keeper writes its file every 30 s for as long as it keeps a machine."""
    path = os.path.join(config_dir, "keeper.json")
    try:
        with open(path, "r", encoding="utf-8") as f:
            return not json.load(f).get("exit_reason") and time.time() - os.path.getmtime(path) < 180
    except (OSError, ValueError, AttributeError):
        return False


def _bridge(*args: str, timeout: float) -> dict:
    """The answer of a bridge command, in a process of its own: what it needs to know Google stays
    out of this one, which may run for days."""
    script = os.path.join(os.path.dirname(os.path.abspath(__file__)), "colab_yoga_bridge.py")
    done = subprocess.run([sys.executable, *(["-s"] if sys.flags.no_user_site else []), "-X", "utf8", script, *args],
                          stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, timeout=timeout,
                          creationflags=getattr(subprocess, "CREATE_NO_WINDOW", 0))
    for line in reversed(done.stdout.decode("utf-8", "replace").splitlines()):
        if line.startswith("{"):
            return json.loads(line)
    raise RuntimeError("没有读到实例的地址，稍后再试。")


def find_by_bridge() -> tuple[str, str, float]:
    try:
        m = _bridge("gateway", timeout=60)
    except subprocess.TimeoutExpired:
        raise RuntimeError("查询实例地址超时，稍后再试。") from None
    if not m.get("ok"):
        raise RuntimeError(str(m.get("error") or "找不到云端实例。"))
    url, pass_, lasts = str(m.get("url") or "").rstrip("/"), str(m.get("pass") or ""), float(m.get("expires_in") or 0)
    if not urlsplit(url).hostname:
        raise RuntimeError("Colab 没有给出实例的地址。")
    if not pass_ or lasts <= 0:
        raise RuntimeError("Colab 没有返回可用的访问凭据，请稍后重试。")
    return url, pass_, lasts


def run(config_dir: str, app_dir: str, find=find_by_bridge, port: int = PORT, linger: float = LINGER_S) -> int:
    """The whole life of the process."""
    gateway = Gateway(config_dir, app_dir, find, lambda: _bridge("discover_url", timeout=90), port)
    door = Server(("127.0.0.1", 0), Private, gateway)
    threading.Thread(target=door.serve_forever, kwargs={"poll_interval": 0.2}, daemon=True).start()
    gateway.keep_open()
    state = os.path.join(config_dir, STATE)
    before = os.umask(0o077)
    try:
        json_file.replace(state, {"port": door.server_port, "key": gateway.key, "pid": os.getpid()})
    finally:
        os.umask(before)
    wanted = time.monotonic()
    tried = wanted
    while not gateway.stopping.wait(1):
        now = time.monotonic()
        if gateway.console.there() or gateway.active or _machine_kept(config_dir):
            wanted = now
        elif now - wanted > linger:
            break
        if (other := int(_read(config_dir).get("pid") or 0)) and other != os.getpid() and _alive(other):
            break  # another was started in this one's place
        if now - tried > (5 if gateway.problem else 60):
            tried = now
            gateway.keep_open()
    # The port is free at once; answers under way are finished.
    gateway.close_public()
    with contextlib.suppress(OSError):
        if _read(config_dir).get("pid") == os.getpid():
            os.remove(state)
    until = time.monotonic() + 3600
    while gateway.active and time.monotonic() < until:
        time.sleep(0.2)
    return 0


# ─── The console's side ──────────────────────────────────────────────────────

def _read(config_dir: str) -> dict:
    try:
        with open(os.path.join(config_dir, STATE), "r", encoding="utf-8") as f:
            found = json.load(f)
        return found if isinstance(found, dict) else {}
    except (OSError, ValueError):
        return {}


def _call(at: dict, method: str, path: str, timeout: float = 3) -> dict | None:
    if not at.get("port") or not at.get("key"):
        return None
    conn = http.client.HTTPConnection("127.0.0.1", int(at["port"]), timeout=timeout)
    try:
        conn.request(method, path, headers={KEY_HEADER: str(at["key"])})
        answer = conn.getresponse()
        return json.loads(answer.read()) if answer.status == 200 else None
    except (OSError, ValueError, http.client.HTTPException):
        return None
    finally:
        conn.close()


def _listens(at: dict) -> bool:
    try:
        socket.create_connection(("127.0.0.1", int(at.get("port") or 0)), timeout=1).close()
        return True
    except (OSError, ValueError):
        return False


def start(config_dir: str, app_dir: str, spawn) -> dict:
    """Has the process run, in this version and for this install. The answers under way of the one it
    replaces are finished by that one. `spawn` starts a command that outlives the caller."""
    def running():
        at = _read(config_dir)
        return at, _call(at, "GET", "/identity")

    at, found = running()
    for _ in range(3):
        if found or not _alive(int(at.get("pid") or 0)) or not _listens(at):
            break
        time.sleep(1)  # there, and slow to answer: a second one beside it would take its port
        at, found = running()
    if found and found["version"] == version() and _same_path(found["app_dir"], app_dir):
        return {"ok": True, "port": at["port"], "key": at["key"], "problem": found["problem"]}
    if found:
        _call(at, "POST", "/stop")
    if not spawn([os.path.abspath(__file__), config_dir, app_dir]):
        return {"ok": False, "error": "本机地址的后台进程没有启动。"}
    for _ in range(100):
        time.sleep(0.1)
        now, identity = running()
        if identity and now.get("pid") != at.get("pid"):
            return {"ok": True, "port": now["port"], "key": now["key"], "problem": identity["problem"]}
    return {"ok": False, "error": "本机地址的后台进程没有启动。"}


def pipe(lines, write) -> None:
    """The console's door for one whose own HTTP client goes through a proxy it cannot be told to pass
    by: requests come a line each, and answers go back as they arrive."""
    lock = threading.Lock()

    def ask(m: dict) -> None:
        out = {"id": m["id"]}
        conn = http.client.HTTPConnection("127.0.0.1", int(m["port"]), timeout=float(m["timeout"]))
        try:
            body = m["body"].encode("utf-8") if m["body"] is not None else None
            conn.request(m["method"], m["path"], body=body, headers={KEY_HEADER: m["key"], "Content-Type": "application/json"})
            answer = conn.getresponse()
            out.update(status=answer.status, body=answer.read().decode("utf-8", "replace"))
        except (OSError, http.client.HTTPException) as e:
            out["error"] = "timeout" if isinstance(e, TimeoutError) else f"{type(e).__name__}: {e}"
        finally:
            conn.close()
        with lock:
            write(json.dumps(out, ensure_ascii=False) + "\n")

    for line in lines:
        if line.strip():
            threading.Thread(target=ask, args=(json.loads(line),), daemon=True).start()


def stop(config_dir: str, wait_s: float = 0) -> dict:
    at = _read(config_dir)
    if _call(at, "POST", "/stop") is None:
        return {"ok": True, "running": False}
    until = time.monotonic() + wait_s
    while _alive(int(at["pid"])):
        if time.monotonic() >= until:
            return {"ok": True, "running": True}
        time.sleep(0.1)
    return {"ok": True, "running": False}


if __name__ == "__main__":
    sys.exit(run(sys.argv[1], sys.argv[2], port=int(sys.argv[3]) if len(sys.argv) > 3 else PORT))
