"""python -X utf8 tools/bench/server.py --out FILE: what the VM's server costs, measured offline.

The server under test is the real server/colab_yoga_server.py in a process of its own. Only what
this PC does not have is replaced, and nothing leaves the machine:

- /content, /dev/shm, /var/colab and /proc are folders in a temporary directory;
- :8081 (llama-server or Strata), Jupyter's :8080 and the PC's MCP are one fake HTTP process,
  which counts what it is asked;
- libnvidia-ml and nvidia-smi are stubs, so their own time is not in any number here;
- on Windows its loopback connects are made as quick as Linux's (connect_as_on_linux);
- the public tunnel is a printed line, and pkill/pgrep only tell the fake to stop serving.

So the numbers compare one version of the server with another. They are not a Colab VM's.
"""

import json
import os
import re
import subprocess
import sys
import tempfile
import threading
import time
from pathlib import Path

HERE = Path(__file__).resolve()
SERVER = HERE.parents[2] / "server" / "colab_yoga_server.py"
VM_BOOT = HERE.parents[2] / "server" / "vm_boot.py"
TOKEN = "bench-token"
MODELS = 12  # about what the runners file holds, with boot scripts of about their real length
SCRIPT_BYTES = 52_000
# No child ever shows a window. High priority: see on_fast_cores.
HIDDEN = {"creationflags": subprocess.CREATE_NO_WINDOW | subprocess.HIGH_PRIORITY_CLASS} if os.name == "nt" else {}
HUNG_S = 4.0  # how long the fake :8081 keeps silent when it hangs: past every timeout of a probe


# ─── The fake :8081, :8080 and MCP server (its own process: python server.py --fake) ──────────

def fake():
    import socketserver

    state = {"mode": "llama", "alias": "bench-model-0"}
    counts, lock = {}, threading.Lock()
    params = {f"param_{i}": round(i * 0.1, 3) for i in range(45)}
    slots = {
        "llama": [{"id": 0, "n_ctx": 262144, "speculative": True, "is_processing": False, "id_task": 7,
                   "n_past": 5120, "params": params, "next_token": {"n_decoded": 300, "n_remain": -1}}],
        "strata": [{"id": 0, "n_ctx": 262144, "is_processing": False, "n_prompt_tokens": 5120}],
    }

    def answer(path):
        path, _, query = path.partition("?")
        if path == "/_set":
            state.update(p.split("=", 1) for p in query.split("&"))
            return 200, {}
        if path == "/_counts":
            with lock:
                out = dict(counts)
                counts.clear()
            return 200, out
        with lock:
            counts[path] = counts.get(path, 0) + 1
        if path == "/mcp":
            return 401, {}
        if path.startswith("/api/"):  # Jupyter
            return 200, []
        mode = state["mode"]
        if mode == "hang":
            time.sleep(HUNG_S)
        if mode in ("hang", "down"):
            return 503, {"error": {"message": "Loading model"}}
        if path == "/health":
            return 200, {"status": "ok"}
        if path == "/v1/models":
            return 200, {"data": [{"id": state["alias"], "meta": {"n_ctx": 262144}}]}
        if path == "/slots":
            return 200, slots[mode]
        if path == "/v1/status" and mode == "strata":
            return 200, {"loaded": True, "activity": {"requests": 3, "in_flight": 0, "last_request_at": 1.0}}
        return 404, {}

    class Handler(socketserver.StreamRequestHandler):
        def handle(self):
            line = self.rfile.readline().split()
            while self.rfile.readline().strip():
                pass
            if len(line) > 1:
                code, body = answer(line[1].decode())
                raw = json.dumps(body).encode()
                head = f"HTTP/1.1 {code} X\r\nContent-Type: application/json\r\nContent-Length: {len(raw)}\r\nConnection: close\r\n\r\n"
                try:
                    self.wfile.write(head.encode() + raw)  # one write: no wait on Nagle
                except OSError:
                    pass

    class Server(socketserver.ThreadingTCPServer):
        daemon_threads, request_queue_size = True, 128

    srv = Server(("127.0.0.1", 0), Handler)
    threading.Thread(target=lambda: (sys.stdin.read(), os._exit(0)), daemon=True).start()  # ends with the benchmark
    print(srv.server_address[1], flush=True)
    srv.serve_forever()


# ─── The server under test (its own process: python server.py --vm '{…}') ─────────────────────

class Spawns:
    """The subprocess module as the server sees it: what the VM's own tools would do is faked,
    Python children are real, and everything is counted."""

    PIPE, STDOUT, DEVNULL = subprocess.PIPE, subprocess.STDOUT, subprocess.DEVNULL
    CompletedProcess = subprocess.CompletedProcess

    def __init__(self, on_kill=lambda: None):
        self.counts, self.children, self.on_kill = {}, [], on_kill

    def run(self, cmd, **kw):
        name = os.path.basename(cmd[0])
        self.counts[name] = self.counts.get(name, 0) + 1
        if name == "nvidia-smi":
            return subprocess.CompletedProcess(cmd, 0, stdout="Bench GPU, 40960, 97887\n")
        if name == "pkill":
            self.on_kill()
        elif name != "pgrep":
            raise RuntimeError(f"the benchmark does not run {cmd}")
        return subprocess.CompletedProcess(cmd, 1, stdout="")

    def Popen(self, cmd, **kw):
        self.counts["python"] = self.counts.get("python", 0) + 1
        kw.pop("cwd", None)  # /content
        kw.setdefault("stdin", subprocess.DEVNULL)  # not the benchmark's control line
        if os.name == "nt" and "-c" in cmd:  # a boot script is longer than a command line may be here
            script = Path(tempfile.gettempdir()) / f"cy-bench-boot-{os.getpid()}.py"
            script.write_text(cmd[-1], encoding="utf-8")
            cmd = [*cmd[:cmd.index("-c")], str(script)]
        self.children.append(subprocess.Popen(cmd, **kw, **HIDDEN))
        return self.children[-1]


def fake_nvml():
    import types

    def memory(handle, ref):
        ref._obj.total, ref._obj.used = 97887 << 20, 40960 << 20
        return 0

    def name(handle, buf, size):
        buf.value = b"Bench GPU"
        return 0

    return types.SimpleNamespace(nvmlInit_v2=lambda: 0, nvmlDeviceGetHandleByIndex_v2=lambda i, ref: 0,
                                 nvmlDeviceGetName=name, nvmlDeviceGetMemoryInfo_v2=memory)


def connect_as_on_linux(open_port):
    """On Windows a loopback connect with a timeout often takes a 15 ms timer step, and a refused one
    2 s; on the VM both are immediate. Without this they would be most of what is measured."""
    import errno
    import socket

    def create_connection(address, timeout=None, source_address=None, **kw):
        sock = socket.socket()
        try:
            if address[1] != open_port:  # whether anything listens there is the question
                sock.setblocking(False)
                end = time.perf_counter() + 0.03
                while sock.connect_ex(address) not in (0, errno.WSAEISCONN):
                    if time.perf_counter() > end:
                        raise ConnectionRefusedError(errno.WSAECONNREFUSED, "refused")
            else:
                sock.setblocking(True)
                sock.connect(address)
            sock.settimeout(timeout if isinstance(timeout, (int, float)) else None)
            return sock
        except OSError:
            sock.close()
            raise

    socket.create_connection = create_connection


def vm(cfg):
    """Run the server's own main(), and in a thread of it what the benchmark asks on stdin."""
    import types
    import urllib.request

    def tell(query):
        urllib.request.build_opener(urllib.request.ProxyHandler({})).open(f"http://127.0.0.1:{cfg['up']}/_set?{query}").close()

    src = SERVER.read_text(encoding="utf-8")
    src = re.sub(r"\b808[01]\b", str(cfg["up"]), src)
    src = re.sub(r"(?<=[\"'])/(content|dev/shm|var/colab|proc)\b", lambda m: f"{cfg['box']}/{m[1]}", src)
    m = sys.modules["colab_yoga_server"] = types.ModuleType("colab_yoga_server")
    exec(compile(src, str(SERVER), "exec"), m.__dict__)
    m.SERVER_PORT = cfg["port"]
    m.subprocess = Spawns(on_kill=lambda: tell("mode=down"))
    m._NVML._loader = fake_nvml
    m._unassign_runtime = lambda: None
    m._publish_tunnel = lambda: print(m.URL_MARKER + "https://bench.invalid", flush=True)
    os.environ["COLAB_YOGA_TOKEN"] = TOKEN

    if os.name == "nt":
        connect_as_on_linux(cfg["up"])

    out = sys.stdout  # before the server mirrors it

    def control():
        names = {"m": m, "time": time, "threading": threading, "tell": tell}
        for line in sys.stdin:
            names["r"] = None
            try:
                exec(json.loads(line), names)
                reply = {"r": names["r"]}
            except Exception as e:
                reply = {"error": f"{type(e).__name__}: {e}"}
            out.write("\n@@" + json.dumps(reply) + "\n")
            out.flush()
        os._exit(0)  # the benchmark is gone

    threading.Thread(target=control, name="bench-control", daemon=True).start()
    m.main()


# ─── The benchmark's side ─────────────────────────────────────────────────────────────────────

def request(method, path, body=None, auth=True):
    raw = json.dumps(body).encode() if body is not None else b""
    head = f"{method} {path} HTTP/1.1\r\nHost: 127.0.0.1\r\n"
    if auth:
        head += f"Authorization: Bearer {TOKEN}\r\n"
    if body is not None:
        head += f"Content-Type: application/json\r\nContent-Length: {len(raw)}\r\n"
    return head.encode() + b"\r\n" + raw


class Client:
    """A kept-alive connection, as the console's through the tunnel is. Raw sockets, so that
    the benchmark's own time stays small next to the server's."""

    def __init__(self, port):
        self.port = port
        self._connect()

    def _connect(self):
        import socket
        self.sock = socket.create_connection(("127.0.0.1", self.port), timeout=30)
        self.sock.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
        self.used = time.monotonic()

    def ask(self, req, want=200):
        if time.monotonic() - self.used > 4:  # uvicorn closes a connection that was idle for 5 s
            self.sock.close()
            self._connect()
        self.sock.sendall(req)
        buf = b""
        while b"\r\n\r\n" not in buf:
            buf += self._more()
        head, _, body = buf.partition(b"\r\n\r\n")
        size = int(re.search(rb"content-length: (\d+)", head, re.I)[1])
        while len(body) < size:
            body += self._more()
        if int(head.split(b" ", 2)[1]) != want:
            raise RuntimeError(f"{head[:60]!r}, not {want}")
        self.used = time.monotonic()
        return body

    def _more(self):
        chunk = self.sock.recv(262144)
        if not chunk:
            raise ConnectionError("the server closed the connection")
        return chunk


class Vm:
    """The server under test, started, with the control line to it."""

    def __init__(self, box, up, socks=1):
        import queue
        import socket
        with socket.socket() as s:
            s.bind(("127.0.0.1", 0))
            self.port = s.getsockname()[1]
        make_box(box, up, socks)
        cfg = {"port": self.port, "up": up, "box": box.as_posix()}
        began = time.perf_counter()
        self.proc = subprocess.Popen([sys.executable, "-X", "utf8", str(HERE), "--vm", json.dumps(cfg)], encoding="utf-8",
                                     stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, **HIDDEN)
        self.replies, self.said = queue.Queue(), []
        threading.Thread(target=self._listen, daemon=True).start()
        while True:
            try:
                self.http = Client(self.port)
                self.http.ask(request("GET", "/health"))
                break
            except OSError:
                if self.proc.poll() is not None or time.perf_counter() - began > 60:
                    raise RuntimeError("the server did not start:\n" + "".join(self.said[-30:]))
                time.sleep(0.005)
        self.start_ms = (time.perf_counter() - began) * 1000

    def _listen(self):
        for line in self.proc.stdout:
            if line.startswith("@@"):
                self.replies.put(json.loads(line[2:]))
            else:
                self.said.append(line)

    def do(self, code):
        """Run code inside the server's process; its `r` comes back."""
        self.proc.stdin.write(json.dumps(code) + "\n")
        self.proc.stdin.flush()
        reply = self.replies.get(timeout=120)
        if "error" in reply:
            raise RuntimeError(f"{reply['error']} in {code!r}")
        return reply["r"]

    def end(self):
        self.do("[c.kill() for c in m.subprocess.children if c.poll() is None]")
        self.proc.kill()
        self.proc.wait()
        (Path(tempfile.gettempdir()) / f"cy-bench-boot-{self.proc.pid}.py").unlink(missing_ok=True)


def make_box(box, up, socks):
    for d in ("content", "dev/shm", "var/colab", "proc"):
        (box / d).mkdir(parents=True, exist_ok=True)
    (box / "proc/meminfo").write_text("MemTotal: 184549376 kB\nMemFree: 1000 kB\nMemAvailable: 116391936 kB\n" + "Other: 1 kB\n" * 50)
    (box / "var/colab/app.log").write_text('{"time":"2026-01-01T00:00:00Z","msg":"Kernel started: x"}\n')
    # What a boot script comes down to for the server: :8081 serves the new model, then it ends.
    # The MCP target is the fake too, unless socks names a port: then nothing listens there yet.
    mcp = up if socks == 1 else free_port()
    filler = "# " + "x" * 98 + "\n"
    runners = {}
    for i in range(MODELS):
        code = (f"import urllib.request as u\nu.build_opener(u.ProxyHandler({{}})).open('http://127.0.0.1:{up}/_set?mode=llama&alias=bench-model-{i}')\n"
                f"print('总启动耗时： 0.0s')\n'''LOCAL_MCP_IP = \"100.64.0.22\"\ninet_aton(LOCAL_MCP_IP) + struct.pack('>H', {mcp})\n--socks5-server=localhost:{socks}'''\n")
        runners[f"bench-{i}"] = {"slug": f"bench-{i}", "alias": f"bench-model-{i}", "name": f"Bench {i}",
                                 "root_dir": f"{box.as_posix()}/content/bench-{i}", "files": [{"name": "w.gguf", "size": 1}],
                                 "code": code + filler * ((SCRIPT_BYTES - len(code)) // len(filler))}
    (box / "content/colab_kernel_runners.json").write_text(json.dumps(runners, ensure_ascii=False, indent=2), encoding="utf-8")


def free_port():
    import socket
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


def load(port, req, clients, total):
    """total requests over so many connections: (each one's ms, requests per second)."""
    times, lock, gate = [], threading.Lock(), threading.Barrier(clients + 1)

    def run():
        c, mine = Client(port), []
        c.ask(req)
        gate.wait()
        for _ in range(total // clients):
            t = time.perf_counter()
            c.ask(req)
            mine.append((time.perf_counter() - t) * 1000)
        with lock:
            times.extend(mine)

    threads = [threading.Thread(target=run) for _ in range(clients)]
    for t in threads:
        t.start()
    gate.wait()
    began = time.perf_counter()
    for t in threads:
        t.join()
    return times, len(times) / (time.perf_counter() - began)


def on_fast_cores():
    """Keep this process, and so its children, on the fast cores of a processor that has slow ones
    too: Windows moves background processes between them, which doubles a short time or halves it."""
    if os.name != "nt":
        return
    import ctypes
    k32, size = ctypes.WinDLL("kernel32"), ctypes.c_ulong()
    k32.GetSystemCpuSetInformation(None, 0, ctypes.byref(size), None, 0)
    buf = ctypes.create_string_buffer(size.value)
    k32.GetSystemCpuSetInformation(buf, size, ctypes.byref(size), None, 0)
    raw, at, cpus = buf.raw, 0, []
    while at < size.value:  # SYSTEM_CPU_SET_INFORMATION: logical processor at 14, efficiency class at 18
        cpus.append((raw[at + 18], raw[at + 14]))
        at += int.from_bytes(raw[at:at + 4], "little")
    mask = sum(1 << cpu for speed, cpu in cpus if speed == max(cpus)[0])
    me = ctypes.c_void_p(-1)
    k32.SetProcessAffinityMask(me, ctypes.c_size_t(mask))
    k32.SetPriorityClass(me, subprocess.HIGH_PRIORITY_CLASS)


class CpuClock:
    """CPU seconds of a process. Windows books process times in steps of 15.6 ms, too coarse for
    a process that idles, so there it is the processor's cycle count."""

    def __init__(self, proc):
        self.proc = proc
        if os.name == "nt":
            import ctypes
            self.k32, self.n = ctypes.WinDLL("kernel32"), ctypes.c_ulonglong()
            self.ref = ctypes.byref(self.n)
            me, t = ctypes.c_void_p(-1), time.perf_counter()
            self.k32.QueryProcessCycleTime(me, self.ref)
            before = self.n.value
            while time.perf_counter() - t < 0.5:
                pass
            self.k32.QueryProcessCycleTime(me, self.ref)
            self.hz = (self.n.value - before) / (time.perf_counter() - t)
            self.handle = ctypes.c_void_p(int(proc._handle))

    def read(self):
        if os.name == "nt":
            self.k32.QueryProcessCycleTime(self.handle, self.ref)
            return self.n.value / self.hz
        import psutil
        t = psutil.Process(self.proc.pid).cpu_times()
        return t.user + t.system


def measure(args):
    import gzip
    import socket

    from common import result, timed

    on_fast_cores()
    out = []
    get_health, get_status = request("GET", "/health", auth=False), request("GET", "/api/status")
    fakes, vms = [], []

    def new_fake():
        p = subprocess.Popen([sys.executable, str(HERE), "--fake"], stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True, **HIDDEN)
        fakes.append(p)
        return int(p.stdout.readline())

    def fake_ask(port, path):
        return json.loads(Client(port).ask(request("GET", path)))

    with tempfile.TemporaryDirectory(prefix="cy-bench-", ignore_cleanup_errors=True) as tmp:
        tmp = Path(tmp)

        def new_vm(name, up, **kw):
            v = Vm(tmp / name, up, **kw)
            vms.append(v)
            return v

        try:
            # ── Start
            for name, code in (("python alone", "pass"), ("import fastapi + pydantic", "import fastapi, pydantic"),
                               ("import fastapi + uvicorn", "import fastapi, uvicorn")):
                out.append(timed(f"start: {name}", lambda: subprocess.run([sys.executable, "-c", code], check=True, **HIDDEN), n=7))
            up = new_fake()
            starts = []
            for i in range(8):
                v = new_vm(f"start{i}", up)
                starts.append(v.start_ms)
                v.end()
            out.append(result("start: process to first /health", starts[1:], note="no gradio import, no tunnel"))

            # ── Requests
            v = new_vm("vm", up)
            out.append(memory("memory: after start", v))
            v.do("for i in range(130): print('  并发下载进度: %d%% (57.3 / 107.1 GiB)，均速 515 MB/s · ' % i + 'x' * 40)")
            v.http.ask(get_status)

            def ttl(seconds):  # None: as shipped
                v.do(f"for c in (m._HARDWARE_CELL, m._PROBE_CELL): c.ttl = {2.0 if seconds is None else seconds}")

            def at_1_4_16(name, req, total, note=""):
                for clients in (1, 4, 16):
                    runs = [load(v.port, req, clients, total) for _ in range(5)]
                    out.append(result(f"{name} ×{clients}", [t for r in runs for t in r[0]], note=note))
                    out.append(result(f"{name} ×{clients} throughput", [r[1] for r in runs], "req/s"))

            at_1_4_16("/health", get_health, 480)
            ttl(1e9)
            at_1_4_16("/api/status cached", get_status, 480, note="telemetry and probe from the cache")
            ttl(0)
            out.append(result("/api/status uncached", load(v.port, get_status, 1, 300)[0], note="NVML stub, RAM, disk every time; the probe too, from 1.4.0 on in the background"))
            v.do("m._NVML._off = True")
            out.append(result("/api/status uncached, nvidia-smi", load(v.port, get_status, 1, 300)[0], note="without the fork: stub"))
            v.do("m._NVML._off = False")
            ttl(None)

            clients = [Client(v.port) for _ in range(40)]

            def burst(n, req=get_status):
                """n requests at once just after the caches ran out: the slowest one's ms."""
                v.do("m.reset_status_caches()")
                gate, slowest = threading.Barrier(n), []

                def one(c):
                    gate.wait()
                    t = time.perf_counter()
                    c.ask(req)
                    slowest.append((time.perf_counter() - t) * 1000)
                threads = [threading.Thread(target=one, args=(c,)) for c in clients[:n]]
                for t in threads:
                    t.start()
                for t in threads:
                    t.join()
                return max(slowest)

            fake_ask(up, "/_counts")
            out.append(result("/api/status, 16 at once, cache run out: last", [burst(16) for _ in range(30)]))
            seen = fake_ask(up, "/_counts").get("/health", 0)
            out.append(result("  :8081 probes per such burst", [seen / 30], "", "1 = one computation shared"))

            other = {"model_id": "bench-5"}
            posts = [("/api/touch", {}, 200), ("/api/config_idle", {"idle_timeout_minutes": 30}, 200),
                     ("/api/unload_model", other, 200), ("/api/load_model", {"model_id": "bench-0"}, 200),
                     ("/api/disconnect", {}, 200)]
            notes = {"/api/unload_model": "a model that is not served: no-op after a fresh probe",
                     "/api/load_model": "the model already served", "/api/disconnect": "the release itself is a stub"}
            for path, body, want in posts:
                out.append(timed(f"POST {path}", lambda: v.http.ask(request("POST", path, body), want), n=100, warmup=5, note=notes.get(path, "")))
            out.append(timed("401 without a token", lambda: v.http.ask(request("GET", "/api/status", auth=False), 401), n=100, warmup=5))

            # ── Sizes
            health, status = v.http.ask(get_health), v.http.ask(get_status)
            console = json.dumps(json.loads(status)["console_lines"], ensure_ascii=False, separators=(",", ":")).encode()
            out += [result("/health body", [len(health)], "B"), result("/api/status body", [len(status)], "B", "60 console lines"),
                    result("  of it console_lines", [len(console)], "B"),
                    result("  gzip -5 would make it", [len(gzip.compress(status, 5))], "B", "not what the server sends unasked")]
            zipped = v.http.ask(get_status.replace(b"\r\n\r\n", b"\r\nAccept-Encoding: gzip\r\n\r\n"))
            out.append(result("/api/status body, gzip accepted", [len(zipped)], "B"))

            # ── :8081 not answering
            fake_ask(up, "/_set?mode=down")
            out.append(result("/api/status, :8081 loading (503)", [burst(1) for _ in range(30)]))
            fake_ask(up, "/_set?mode=hang")
            out.append(result("/api/status, :8081 hangs", [burst(1) for _ in range(5)], note="1.4.0 on: the last answer, without waiting"))
            waits = []
            for _ in range(5):
                t = threading.Thread(target=burst, args=(40,))
                t.start()
                time.sleep(0.2)
                began = time.perf_counter()
                v.http.ask(get_health)
                waits.append((time.perf_counter() - began) * 1000)
                t.join()
            out.append(result("/health while 40 status calls wait", waits, note=":8081 hangs; 40 = the thread pool"))
            time.sleep(HUNG_S)  # its silent answers run out
            fake_ask(up, "/_set?mode=llama")

            # ── The watchdog's parts
            def inside(name, call, n, before="", note=""):
                ms = v.do(f"{before}\nr = []\nfor _ in range({n}):\n    t = time.perf_counter(); {call}; r.append((time.perf_counter() - t) * 1000)")
                out.append(result(name, ms[5:], note=note))

            inside("watchdog: /slots sample, llama.cpp", "m._sample_llama_8081_slots()", 205, note="every 5 s")
            fake_ask(up, "/_set?mode=strata")
            inside("watchdog: /slots sample, Strata", "m._sample_llama_8081_slots()", 205, note="every 5 s, with /v1/status")
            fake_ask(up, "/_set?mode=llama")
            inside("watchdog: MCP port check", "m._ensure_mcp_bridge()", 105, note="every 15 s")
            inside("watchdog: MCP end-to-end check", "m._mcp_bridge_selftest()", 105, note="every 60 s; the PC is the fake")
            forget = "m._RUNNER_ALIAS_MEMO.update(sig=None); m._RUNNERS_SHA_MEMO.update(sig=None); m._MCP_TARGET_MEMO.update(sig=None)"
            inside("a new runners file, first status", f"{forget}; m.runner_alias_to_id(); m.runners_sha(); m._kernel_mcp_target()", 35,
                   note=f"{(tmp / 'vm/content/colab_kernel_runners.json').stat().st_size // 1000} kB, read three times")
            per_line = v.do("r = []\nfor _ in range(9):\n    t = time.perf_counter()\n    for i in range(2000): m.sys.stdout.write('  并发下载进度: 53%\\n')\n    r.append((time.perf_counter() - t) / 2000 * 1e6)")
            out.append(result("one console line", per_line, "µs"))
            out.append(memory("memory: after the requests above", v))
            v.end()

            # ── Left alone, and with a console that polls every 2.5 s; side by side, both idle
            quiet, polled = (new_vm(n, new_fake()) for n in ("quiet", "polled"))
            clocks = [CpuClock(x.proc) for x in (quiet, polled)]
            ups = [json.loads(x.proc.args[-1])["up"] for x in (quiet, polled)]
            for x, u in zip((quiet, polled), ups):
                x.http.ask(get_status)
                fake_ask(u, "/_counts")
                x.do("m.subprocess.counts.clear()")
            before, began = [c.read() for c in clocks], time.perf_counter()
            slow = []

            def poll():
                while time.perf_counter() - began < args.idle:
                    t = time.perf_counter()
                    polled.http.ask(get_status)
                    slow.append((time.perf_counter() - t) * 1000)
                    time.sleep(max(0, 2.5 - (time.perf_counter() - t)))
            console = threading.Thread(target=poll)
            console.start()

            # ── Meanwhile: a model load as the server sees it, with a boot script that is done at once.
            # These wait far more than they compute, and the watched servers' CPU is counted per process.
            def loaded(v, slug):
                began = time.perf_counter()
                v.http.ask(request("POST", "/api/load_model", {"model_id": slug}))
                while True:
                    st = json.loads(v.http.ask(get_status))
                    if not st["is_loading_vram"]:
                        break
                    if time.perf_counter() - began > 60:
                        raise RuntimeError(f"load of {slug} does not end: {st['task_message']}")
                    time.sleep(0.02)
                if st["llm_server"]["model_id"] != slug:
                    raise RuntimeError(f"load of {slug}: {st['task_message']}")
                return (time.perf_counter() - began) * 1000

            v = new_vm("load", up)
            ms = []
            for i in range(5):
                fake_ask(up, "/_set?mode=down")
                ms.append(loaded(v, f"bench-{i}"))
            out.append(result("load: the server's own part, nothing served", ms, note="the script does no work"))
            out.append(result("load: the server's own part, switching", [loaded(v, f"bench-{i % 2 + 5}") for i in range(5)], note="the same"))
            v.end()
            with socket.socket() as asleep:  # accepts and never answers, as a tailnet peer that sleeps
                asleep.bind(("127.0.0.1", 0))
                asleep.listen(16)
                ms = []
                for i in range(2):
                    v = new_vm(f"asleep{i}", up, socks=asleep.getsockname()[1])
                    fake_ask(up, "/_set?mode=down")
                    ms.append(loaded(v, "bench-0"))
                    v.end()
                out.append(result("load: the same, first one, PC's MCP asleep", ms, note="starts the forwarder and tests it"))

            # ── vm_boot.py around a server whose URL is there at once
            out.append(timed("vm_boot: its own part", lambda: boot(tmp), n=5, note="the server prints its URL as it starts"))

            console.join()
            took = time.perf_counter() - began
            for name, x, c, u, b in zip(("left alone", "console polling"), (quiet, polled), clocks, ups, before):
                out.append(result(f"{name}: CPU", [(c.read() - b) / took * 100], "%", "of one core"))
                asked = fake_ask(u, "/_counts")
                for path in ("/slots", "/health", "/v1/models", "/mcp", "/api/kernels", "/api/status"):
                    where = "Jupyter " if path.startswith("/api/") else ":8081 "
                    out.append(result(f"{name}: {'MCP check' if path == '/mcp' else where + path}", [asked.get(path, 0) / took * 60], "/min"))
                spawned = x.do("r = m.subprocess.counts")
                out.append(result(f"{name}: processes started", [sum(spawned.values()) / took * 60], "/min", str(spawned or "")))
                out.append(result(f"{name}: threads", [x.do("r = threading.active_count() - 1")], "", "without the benchmark's own"))
            out.append(result("console polling: /api/status", slow, note="as shipped: 2 s caches, 2.5 s polls"))
            quiet.end()
            polled.end()
        finally:
            for x in vms:
                if x.proc.poll() is None:
                    x.proc.kill()
            for p in fakes:
                p.kill()
                p.wait()
    return out


def memory(name, v):
    from common import result
    import psutil
    info = psutil.Process(v.proc.pid).memory_info()
    return result(name, [getattr(info, "private", info.rss) / 2**20], "MB", "private" if hasattr(info, "private") else "RSS")


def boot(tmp):
    """vm_boot.py's main() in this process, its paths in tmp, nothing to install."""
    import contextlib
    import io
    src, _, call = VM_BOOT.read_text(encoding="utf-8").rpartition("\nmain()")
    if call.strip():
        raise RuntimeError("vm_boot.py no longer ends with main()")
    server = tmp / "instant_server.py"
    server.write_text("import time\nprint('COLAB_YOGA_URL=https://bench.invalid', flush=True)\ntime.sleep(60)\n")
    ns = {"__name__": "vm_boot"}
    exec(compile(src, str(VM_BOOT), "exec"), ns)
    spawns = Spawns()
    ns.update(DEPENDENCIES={}, SERVER=str(server), LOG=str(tmp / "instant_server.log"), subprocess=spawns)
    said = io.StringIO()
    with contextlib.redirect_stdout(said):
        ns["main"]()
    for c in spawns.children:
        c.kill()
        c.wait()
    if "WAKE_URL:" not in said.getvalue():
        raise RuntimeError(said.getvalue())


if __name__ == "__main__":
    if sys.argv[1:2] == ["--fake"]:
        fake()
    elif sys.argv[1:2] == ["--vm"]:
        vm(json.loads(sys.argv[2]))
    else:
        from common import main
        main("server", measure, lambda ap: ap.add_argument("--idle", type=float, default=120, help="seconds to watch the server idle"))
