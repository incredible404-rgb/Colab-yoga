"""Windows native console benchmarks (Python with pywin32 and psutil).

Run python -X utf8 tools/bench/console.py --out before.json, then repeat on
the other revision. No desktop switch. Only --foreground targets the input
desktop. Times are application frames, not DWM/scanout measurements.
--foreground --out FILE runs only gestures and visible idle. Exit 30 means
less than 30 minutes idle, 31 means new input. Repeat the same command to
resume from FILE.partial. No global mouse/keyboard events are generated.
--focus runs only the idle phases of a window that has the keyboard, loses it to
another window, is minimized and is closed to the tray, on the private desktop.
--vary changes each report during idle sampling. The poll-to-frame test
always changes a reading since identical reports no longer cause frames.
Use --rounding-edge to reproduce the original 3220 s fixture. Prefer the
default for idle: its static uptime never repeatedly crosses a billing digit.
"""

import contextlib
import hashlib
import json
import os
import shutil
import statistics
import subprocess
import sys
import tempfile
import threading
import time
from collections import defaultdict
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

from common import ROOT, main, result, timed

if sys.platform == "win32":
    import msvcrt
    import psutil
    import win32api
    import win32con
    import win32event
    import win32gui
    import win32pdh
    import win32process
    import win32service

SRC = ROOT / "console"
MYGO = "github.com/egoist/mygo"


def go(*args, cwd=SRC, env=None):
    return subprocess.check_output(["go", *args], cwd=cwd, timeout=180, encoding="utf-8",
                                   env=env or dict(os.environ, GOPROXY="off", GOTOOLCHAIN="local")).strip()


def isolated_env(home):
    env = {k: v for k, v in os.environ.items() if not k.startswith(("COLAB_", "MYGO_", "PYTHON", "BENCH_"))
           and k not in {"FRAMES_DIR", "GOWORK", "GOFLAGS"}}
    env.update({k: str(home) for k in ("LOCALAPPDATA", "APPDATA", "USERPROFILE", "HOME", "BENCH_HOME")})
    env.update(zip(("GOCACHE", "GOPATH", "GOMODCACHE"), go("env", "GOCACHE", "GOPATH", "GOMODCACHE").splitlines()))
    env.update(GOPROXY="off", GOTOOLCHAIN="local", GOWORK="off", BENCH_PYTHON=sys.executable)
    return env


def visible(desktop=None):
    pids = set()

    def visit(hwnd, _):
        if win32gui.IsWindowVisible(hwnd):
            pids.add(win32process.GetWindowThreadProcessId(hwnd)[1])
        return True

    if desktop:
        for hwnd in desktop.EnumDesktopWindows():
            visit(hwnd, None)
    else:
        win32gui.EnumWindows(visit, None)
    return pids


@contextlib.contextmanager
def launch(home, env, cmd, desktop, cwd, timeout):
    # Popen does not expose STARTUPINFO.lpDesktop. Keep the handle open
    # until all descendants exit. Never call SwitchDesktop.
    si = win32process.STARTUPINFO()
    if desktop:
        si.lpDesktop = desktop
    with (home / "run.log").open("wb") as log, open(os.devnull, "rb") as nul:
        si.dwFlags = win32con.STARTF_USESTDHANDLES
        si.hStdInput = msvcrt.get_osfhandle(nul.fileno())
        si.hStdOutput = si.hStdError = msvcrt.get_osfhandle(log.fileno())
        for h in (si.hStdInput, si.hStdOutput):
            os.set_handle_inheritable(h, True)
        t = time.time_ns()
        proc, thread, pid, _ = win32process.CreateProcess(
            None, subprocess.list2cmdline(cmd), None, None, True, subprocess.CREATE_NO_WINDOW |
            win32con.CREATE_UNICODE_ENVIRONMENT, env, str(cwd), si)
        thread.Close()
        try:
            yield pid, t, proc
            if win32event.WaitForSingleObject(proc, timeout * 1000) != win32event.WAIT_OBJECT_0:
                raise TimeoutError(cmd)
            if win32process.GetExitCodeProcess(proc):
                raise RuntimeError((home / "run.log").read_text("utf-8", errors="replace")[-4000:])
        finally:
            if win32event.WaitForSingleObject(proc, 0) == win32event.WAIT_TIMEOUT:
                win32process.TerminateProcess(proc, 1)
                win32event.WaitForSingleObject(proc, 5000)
            proc.Close()


@contextlib.contextmanager
def separate_desktop():
    name = "yoga-bench-" + os.urandom(6).hex()
    desk = win32service.CreateDesktop(name, 0, win32con.GENERIC_ALL, None)
    try:
        yield desk, name
    finally:
        desk.CloseDesktop()


def patch(path, *edits):
    text = path.read_text("utf-8")
    for before, after in edits:
        if text.count(before) != 1:
            raise ValueError(f"probe needs updating in {path.name}: {before}")
        text = text.replace(before, after)
    path.write_text(text, "utf-8")


def copy_console(src):
    src.mkdir()
    for pattern in ("*.go", "go.mod", "go.sum", "mygo.json"):
        for p in SRC.glob(pattern):
            if not p.name.endswith("_test.go"):
                shutil.copyfile(p, src / p.name)
    shutil.copytree(SRC / "resources", src / "resources")


def instrument(home, env):
    """Instrument copies only. Refuse ambiguous injection sites after a refactor."""
    src = home / "src"
    copy_console(src)
    meta = json.loads((src / "mygo.json").read_text())
    meta.update(identifier="app.yoga.benchmark", name="YogaBench")
    (src / "mygo.json").write_text(json.dumps(meta))
    mod = home / "mygo"
    module = go("list", "-m", "-f", "{{.Dir}}", MYGO, env=env)
    shutil.copytree(module, mod, copy_function=shutil.copyfile,
                    ignore=shutil.ignore_patterns("website", "examples", "*_test.go"))
    go("mod", "edit", f"-replace={MYGO}=../mygo", cwd=src, env=env)
    patch(src / "main.go", ("func main()", "func unusedMain()"),
          ('Title:           "Colab-yoga",', 'Title: "YogaBench", DisableFocus: !benchFocus, SkipTaskbar:true, IgnoreMouseEvents:true,'),
          ('StateKey:        "main",', 'StateKey: "",'))
    # Counters for actual file calls, including failed lookups (not physical I/O).
    for p in src.glob("*.go"):
        text = p.read_text("utf-8").replace("os.ReadFile(", "benchRead(").replace("os.Stat(", "benchStat(")
        if "os." not in text:
            text = text.replace('\n\t"os"\n', "\n")
        p.write_text(text, "utf-8")
    patch(src / "models.go", ("dec := json.NewDecoder(bytes.NewReader(data))", """
        benchCount("parse.runners")
        defer benchTimer("runners")()
        dec := json.NewDecoder(bytes.NewReader(data))"""),
          ("sum := sha256.Sum256(data)", 'stopHash:=benchTimer("hash"); sum := sha256.Sum256(data); stopHash()'))
    patch(src / "app.go", ('m := a.set.Load()\n\ta.serverURL', 'stopSettings:=benchTimer("settings"); m := a.set.Load(); stopSettings()\n\ta.serverURL'),
          ("was := a.connected\n\t\ta.applyStatus(st)", 'mark("dispatch");was := a.connected\n\t\ta.applyStatus(st); mark("apply")'),
          ("a.win.Update(a.changed)", 'a.win.Update(func(){mark("queue");a.changed()})'))
    patch(src / "backend.go",
          ('resp, err := s.http.Do(req)', 'mark("request"); resp, err := s.http.Do(req);mark("http")'),
          ('return &st, nil', 'mark("decode");return &st, nil'),
          ('cmd := exec.Command(python,', 'if args[0]!="auth_status" && args[0]!="model_init"{panic("unexpected bridge: "+args[0])}; benchCount("child."+args[0]);cmd := exec.Command(python,'))
    patch(src / "view.go", ("func (a *App) view() {", 'func (a *App) view() { defer benchTimer("tree")()'))
    # Frame timestamps straddle scene generation and windowHost.present.
    # Read the same Effects counter as Tester.Stats even when no frame ran.
    patch(mod / "ui/engine.go", ("e.fstats.begin(e)", "benchStart=BenchNow();e.fstats.begin(e)"))
    patch(mod / "ui/window.go", ("conn.Handle = e.handle", """
        benchHost=h
        conn.Handle = func(fn func()){e.handle(fn);BenchUpdated()}"""),
          ("h.presents++", """h.presents++
        at:=BenchNow()
        defer func(){ if !h.deferred {BenchFrame(benchStart,at,BenchNow())} }()"""),
          ("type Content struct {", """
        var BenchFrame func(time.Time,time.Time,time.Time)
        var BenchNow func() time.Time
        var BenchUpdated func()
        var benchHost *windowHost
        var benchStart time.Time
        func BenchBindings() int {return reactive.ReadStats().Effects}
        func BenchRenderer() []any {
            w,h,s:=benchHost.conn.Surface.Size()
            return []any{w,h,s,benchHost.refreshRate(),benchHost.framePath()}
        }
        func BenchPointer(x,y,dy float64) {
            kind:=platform.PointerMove
            if dy!=0 {kind=platform.PointerScroll}
            benchHost.event(platform.SurfaceEvent{Kind:kind,X:x,Y:y,DY:dy})
        }
        func BenchHover(label string) {
            r,ok:=(&Tester{e:benchHost.e}).Find(label)
            if !ok {panic("hover target not found")}
            p:=r.Center()
            BenchPointer(float64(p.X),float64(p.Y),0)
        }
        func BenchClick(label string) {
            t:=&Tester{e:benchHost.e}
            id,err:=t.clickTarget(label)
            if err!=nil {panic(err)}
            p:=t.e.windowRect(t.e.shownBox(id)).Center()
            x,y:=float64(p.X),float64(p.Y)
            BenchPointer(x,y,0)
            benchHost.event(platform.SurfaceEvent{Kind:platform.PointerDown,X:x,Y:y,Clicks:1})
            benchHost.event(platform.SurfaceEvent{Kind:platform.PointerUp,X:x,Y:y})
        }
        type Content struct {"""))
    shutil.copyfile(SRC / "bench_console_windows_test.go", src / "probe_windows.go")
    return src


def build(src, home, env):
    version = json.loads((src / "mygo.json").read_text())["version"]
    flags = "-s -w " + " ".join(f"-X {MYGO}.{v}" for v in
            ("production=1", "packageIdentifier=app.yoga.benchmark", "packageName=YogaBench", f"packageVersion={version}"))
    go("build", "-trimpath", "-tags=consolebench,mygo_nodownload,mygo_noinspector",
       "-ldflags", flags, "-o", str(home / "YogaBench.exe"), ".", cwd=src, env=env)


def vary(status, n):
    """Another reading of each resource, as a machine at work gives."""
    return json.dumps(json.loads(status) | dict(vram_used_gb=17 + n * 7 % 50 / 10, ram_used_gb=8 + n * 3 % 40 / 10,
                                                disk_used_gb=60 + n % 90 / 10)).encode()


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def handle(self):
        # The console exits with idle HTTP/1.1 connections in its pool.
        with contextlib.suppress(ConnectionResetError):
            super().handle()

    def log_message(self, *args):
        pass

    def do_GET(self):
        if self.path == "/api/status" and self.headers.get("Authorization") != "Bearer fixture":
            return self.send_error(401)
        if self.path == "/api/status" and (self.server.vary or self.server.poll):
            self.server.reading += 1
            self.server.responses[self.path] = vary(self.server.responses[self.path], self.server.reading)
        body = self.server.responses.get(self.path)
        if body is None:
            return self.send_error(404)
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)


def fixtures(home, server, mode):
    mode = mode.removesuffix(".focus")
    server.poll = mode == "poll"
    server.reading = 1
    cfg = home / "Colab-yoga"
    cfg.mkdir(exist_ok=True)
    url = f"http://127.0.0.1:{server.server_port}"
    online, loading = mode != "offline", mode == "loading"
    bridge = home / "bridge"
    bridge.mkdir(exist_ok=True)
    account = dict(ok=True, logged_in=True, email="bench@example.com", active_assignments=int(online),
                   sessions=[dict(endpoint="gpu-bench", accelerator="Test GPU")] if online else [],
                   paid_balance=250, burn_rate_hourly=10 if online else 0)
    (bridge / "colab_yoga_bridge.py").write_text(
        f"import sys\nprint('{{\"ok\":true}}' if 'model_init' in sys.argv else {json.dumps(account)!r})\n")
    code = "# synthetic\n" * 100 + "SERVICE_FQDN = 'fixture.ts.net'\n" + "# placeholder\n" * 4300
    runners = {f"item{i}": dict(base=f"lab/Group{i//2}", name=f"Group{i//2} Q{i%2+4}", alias=f"model{i}",
                               tags=["GGUF", "chat"], files=[dict(size=15_000_000_000)], code=code) for i in range(12)}
    data = json.dumps(runners).encode()
    (cfg / "colab_kernel_runners.json").write_bytes(data)
    settings = dict(colabServerURL=url if online else "", accessTailscaleURL=url, accessMcpURL=url,
                    consoleTrayHintShown=1, updateCheck="off")
    for file, value in dict(settings=settings, keeper=dict(pid=os.getpid(), rev=999, last_beat_ts=time.time()),
                            ledger=dict(balance=250, checked_ts=time.time(), active=int(online)), keep={},
                            reminders={}, server_token={"token": "fixture"}).items():
        (cfg / f"{file}.json").write_text(json.dumps(value))
    # Uptime interpolates for 2.5 s before each identical reply resets it.
    # At 10 CU/h, 3220+2 crosses 8.95 CU and rolls the estimate every poll.
    status = dict(server_version="1.0", gpu_name="Test GPU", runners_sha=hashlib.sha256(data).hexdigest()[:16],
                  vram_total_gb=96, vram_used_gb=17, ram_total_gb=80, ram_used_gb=8, disk_total_gb=200, disk_used_gb=60,
                  uptime_seconds=server.uptime, session_cu_used=9, cu_burn_rate_per_hour=10, idle_timeout_minutes=30,
                  idle_remaining_seconds=1400, is_loading_vram=loading, is_downloading=False, task_progress=.4 if loading else 1,
                  task_message="Loading" if loading else "", loaded_model_ids=[] if loading else ["item0"],
                  context_length=32768, console_lines=["sample"]*12,
                  llm_server=dict(online=not loading, alias="model0", model_id="item0", slots_busy=0, slots_total=2,
                                  n_ctx_per_slot=32768, mcp_bridge=dict(configured=False)))
    server.responses = {k: json.dumps(v).encode() for k, v in {
        "/api/status": status, "/health": dict(ok=True, server="local_mcp", loaded=online and not loading),
        "/slots": [{"is_processing": False}]*2, "/v1/models": {"data": [{"id": "model0"}]}}.items()}
    return len(data)


def input_guard(initial=None):
    stamp = win32api.GetLastInputInfo()
    if initial is None:
        idle_ms = (win32api.GetTickCount() - stamp) & 0xffffffff
        if idle_ms < 30 * 60_000:
            print(f"Foreground refused: {idle_ms//1000}s idle, need 1800s", file=sys.stderr)
            raise SystemExit(30)
    elif stamp != initial:
        print("Input detected. Stopping this segment. Repeat the command to resume.", file=sys.stderr)
        raise SystemExit(31)
    return stamp


def events(home, env, mode, n, desktop, guard=None):
    cmd = [str(home / "YogaBench.exe"), mode, str(n)]
    idle = mode.removesuffix(".focus") in {"offline", "online", "loading"}
    if guard is not None:
        input_guard(guard)
    elif not desktop:
        raise RuntimeError("missing desktop")
    timeout = 50 + n * 5 if mode.endswith(".focus") else 25 + (n * 3 if idle else n * 9)
    until = time.monotonic() + timeout
    with contextlib.ExitStack() as stack:
        if idle:
            query = win32pdh.OpenQuery()
            stack.callback(win32pdh.CloseQuery, query)
            gpu = win32pdh.AddEnglishCounter(query, r"\GPU Engine(*)\Utilization Percentage")
        pid, epoch, proc = stack.enter_context(launch(home, env, cmd, desktop, home, timeout))
        process = psutil.Process(pid)
        stream = stack.enter_context((home / "run.log").open(encoding="utf-8"))
        while True:
            if guard is not None:
                input_guard(guard)
            if time.monotonic() > until:
                raise TimeoutError(mode)
            line = stream.readline()
            if not line:
                if win32event.WaitForSingleObject(proc, 25) == win32event.WAIT_OBJECT_0:
                    line = stream.readline()
                    if not line:
                        break
                else:
                    continue
            if not line.startswith("{"):
                continue
            row = json.loads(line)
            if "cold" in row:
                s = row["cold"]
                s["show"] = (s.pop("show_ns") - epoch) / 1e6
                s["content"] = (s.pop("content_ns") - epoch) / 1e6
                s["visible_content"] = max(s["show"], s["content"])
            if "phase" in row:
                s = row["sample"]
                s["cpu"] = process.cpu_percent()
                s["rss"] = process.memory_info().rss
                win32pdh.CollectQueryData(query)
                if row["i"]:
                    values = win32pdh.GetFormattedCounterArray(gpu, win32pdh.PDH_FMT_DOUBLE)
                    engines = [v for k, v in values.items() if k.startswith(f"pid_{pid}_")]
                    if not engines and row["phase"] in ("window", "front"):
                        raise RuntimeError("no GPU engine counters for the benchmark process")
                    s["gpu"] = max(engines, default=0)
            yield row


def check_isolation(home, env, desk, name):
    with launch(home, env, [str(home / "YogaBench.exe"), "check", "1"], name, home, 12) as (pid, _, proc):
        found = False
        for _ in range(80):
            if win32event.WaitForSingleObject(proc, 50) == win32event.WAIT_OBJECT_0:
                break
            if pid in visible():
                raise RuntimeError("benchmark visible on default desktop")
            if not found:
                try:
                    found = pid in visible(desk)
                except win32service.error as e:
                    if e.winerror != 0:  # EnumDesktopWindows returns false on an empty desktop
                        raise
    if not found:
        raise RuntimeError("benchmark never appeared on isolated desktop")
    print("Isolation verified: window on private desktop only", flush=True)


def idle_results(mode, rows, seconds, phases):
    out = []
    for phase in phases:
        samples = [r["sample"] for r in rows if r.get("phase") == phase][:seconds + 1]
        if len(samples) != seconds + 1:
            raise RuntimeError(f"incomplete {phase} sample")
        prefix = f"{mode}.{phase}."
        for k, unit, scale in [("cpu", "%core", 1), ("gpu", "%peak", 1), ("frames", "/s", 1),
                                ("bindings", "/s", 1), ("rss", "MiB", 2**20), ("heap", "MiB", 2**20),
                                ("alloc", "KiB/s", 1024)]:
            diff = k in {"frames", "bindings", "alloc"}
            vs = [(b[k] - (a[k] if diff else 0)) / scale for a, b in zip(samples, samples[1:])]
            out.append(result(prefix+k, vs, unit, f"mean {statistics.mean(vs):.3f}"))
            if k in ("cpu", "gpu", "bindings", "frames") and seconds % 5 == 0:
                # Two 2.5 s polls per block. A one-second median alone hides
                # bursty work and is sensitive to Windows CPU tick rounding.
                blocks = [statistics.mean(vs[i:i+5]) for i in range(0, seconds, 5)]
                out.append(result(prefix+k+".5s", blocks, unit, "5s blocks"))
        counts = defaultdict(float)
        for s in samples[1:]:
            for k, v in s.items():
                if k.startswith(("GET", "read.", "stat.", "child.", "parse.")):
                    counts[k] += v
        for key in ("parse.runners", "read.settings.json", "read.colab_kernel_runners.json",
                    "read.server_token.json", "read.credits.json", "child.auth_status", "GET/api/status"):
            counts.setdefault(key, 0)
        for k in ("read.", "GET", "stat.", "child."):
            counts[k+"total"] = sum(v for key, v in counts.items() if key.startswith(k))
        for k, v in sorted(counts.items()):
            out.append(result(prefix+k, [v*60/seconds], "/min"))
    return out


def footprint(home, env):
    import struct
    src = home / "release"
    copy_console(src)
    go("tool", "mygo", "build", "-skip-installer", cwd=src, env=env)
    exe, = (src / "dist").rglob("*.exe")
    b = exe.read_bytes()
    pe, = struct.unpack_from("<I", b, 0x3C)
    n, = struct.unpack_from("<H", b, pe+6)
    optional, = struct.unpack_from("<H", b, pe+20)
    sizes = {}
    for i in range(n):
        pos = pe+24+optional+40*i
        name, size = struct.unpack_from("<8s8xI", b, pos)
        key = name.rstrip(b"\x00").decode()
        sizes[key] = size
    sizes[".headers"] = len(b) - sum(sizes.values())
    sizes[".total"] = len(b)
    return [result("exe"+k, [v], "B") for k,v in sizes.items()]


def tests(home, env, desktop):
    # A private desktop has no Explorer notification area. This benchmark
    # cannot cover the Shell integration test. Keep the repository gate intact.
    times = defaultdict(list)

    def run():
        try:
            with launch(home, env, ["go", "test", "-json", "-count=1", "-skip=^TestTrayRemovedOnQuit$", "./..."],
                        desktop, SRC, 180):
                pass
        except RuntimeError as err:
            # go test's final lines usually belong to a passing test. Keep
            # the actual failure before the temporary directory disappears.
            lines = (home / "run.log").read_text("utf-8", errors="replace").splitlines()
            rows = [json.loads(line) for line in lines if line.startswith('{"Time":')]
            failed = {r.get("Test") for r in rows if r["Action"] == "fail" and "Test" in r}
            if failed:
                raise RuntimeError("".join(r.get("Output", "") for r in rows if r.get("Test") in failed)[-8000:]) from err
            raise
        for line in (home / "run.log").read_text("utf-8").splitlines():
            row = json.loads(line)
            if row["Action"] == "pass" and "Test" in row and "/" not in row["Test"]:
                times[row["Test"]].append(row["Elapsed"] * 1000)

    wall = timed("test.no_shell", run, n=3, warmup=0, note="go test -count=1 -skip=^TestTrayRemovedOnQuit$ ./...")
    slow = sorted(times, key=lambda k: statistics.median(times[k]), reverse=True)[:5]
    return [wall] + [result("test." + name, times[name]) for name in slow]


def foreground(home, env, server, out, guard):
    from common import commit

    file = out.with_name(out.name + ".partial")
    revision = commit()
    completed = {}
    if file.exists():
        doc = json.loads(file.read_text("utf-8"))
        if doc["commit"] != revision or doc["uptime"] != server.uptime:
            raise ValueError("cannot resume another revision or fixture; use a different --out")
        completed = doc["segments"]
    env = dict(env, BENCH_FRONT="1")
    for mode, n in [("interaction", 6), ("offline", 60), ("online", 60), ("loading", 60)]:
        if mode not in completed:
            completed[mode] = segment(home, env, server, None, mode, n, guard)
            tmp = file.with_name(file.name + ".tmp")
            tmp.write_text(json.dumps(dict(commit=revision, uptime=server.uptime, segments=completed)), "utf-8")
            tmp.replace(file)
    return [r for rows in completed.values() for r in rows]


def measure(args):
    if sys.platform != "win32":
        raise SystemExit("Windows, pywin32 and psutil required")
    guard = input_guard() if args.foreground else None
    if args.foreground and not args.out:
        raise SystemExit("--foreground requires --out for resuming")
    with tempfile.TemporaryDirectory(prefix="yoga-console-") as folder, separate_desktop() as (desk, name), \
            ThreadingHTTPServer(("127.0.0.1", 0), Handler) as server:
        home = Path(folder)
        server.vary = int(args.vary)
        server.uptime = 3220 if args.rounding_edge else 3230
        env = dict(isolated_env(home), BENCH_PORT=str(server.server_port))
        src = instrument(home, env)
        build(src, home, env)
        threading.Thread(target=server.serve_forever, daemon=True).start()
        try:
            fixtures(home, server, "offline")
            check_isolation(home, env, desk, name)
            if args.foreground:
                return foreground(home, env, server, args.out, guard)
            if args.focus:
                return segment(home, env, server, name, "online.focus", 60)
            out = []
            for mode, n in [("cold", 11), ("interaction", 10), ("poll", 11),
                            ("offline", 60), ("online", 60), ("loading", 60)]:
                out.extend(segment(home, env, server, name, mode, n))
            out.extend(footprint(home, env))
            out.extend(tests(home, env, name))
            return out
        finally:
            server.shutdown()


def arguments(ap):
    ap.add_argument("--rounding-edge", action="store_true",
                    help="replay a static uptime that rolls the estimated bill every 2.5 s")
    ap.add_argument("--focus", action="store_true",
                    help="only a visible idle window in front, behind another one, minimized and in the tray")
    ap.add_argument("--vary", action="store_true", help="every report reads another VRAM, memory and disk use")
    ap.add_argument("--foreground", action="store_true",
                    help="only active desktop gestures and visible idle; 30 min idle required, input aborts")


def action_results(rows):
    hz = rows[0]["renderer"][3]
    budget = 1000 / hz
    # Count missed refresh opportunities only within the continuous part
    # of each gesture. Exclude intentional pauses, tooltips and final tidy.
    spans = dict(scroll=160, hover=200, fold=300, expand=300, pin=540, sort=540, page=580)
    samples = defaultdict(list)
    for row in rows[1:]:
        name, frames = row["action"], row["frames"]
        s = name + "."
        samples[s+"first"].append(frames[0][0])
        for _, duration, present in frames:
            samples[s+"frame"].append(duration)
            samples[s+"present"].append(present)
            samples[s+"work"].append(duration-present)
        gaps = [b[0]-a[0] for a,b in zip(frames, frames[1:]) if b[0]<=spans[name]]
        samples[s+"gap"].extend(gaps)
        samples[s+"missed"].append(sum(max(0, round(g / budget)-1) for g in gaps))
        samples[s+"over"].append(sum(f[1]>budget for f in frames))
    return [result("ui."+k, v, "count" if k.endswith((".over",".missed")) else "ms")
            for k,v in samples.items()]


def segment(home, env, server, desktop, mode, n, guard=None):
    size = fixtures(home, server, mode)
    print(f"{time.strftime('%H:%M:%S')} {mode} ({n})", flush=True)
    if mode == "cold":
        values = defaultdict(list)
        for _ in range(n):
            row, = events(home, env, mode, 1, desktop)
            for k, v in row["cold"].items():
                values[k].append(v)
            for k in ("parse.runners", "read.colab_kernel_runners.json", "read.settings.json"):
                values[k].append(row["io"].get(k, 0))
        return [result("cold."+k, v, "calls" if "." in k else "ms", f"{size} B runners" if k=="newApp" else "")
                for k,v in values.items()]
    rows = list(events(home, env, mode, n, desktop, guard))
    w,h,scale,hz,path = rows[0]["renderer"]
    print(f"{w*scale:g} x {h*scale:g}, {hz} Hz, {path[:55]}", flush=True)
    out = [result(mode+".refresh", [hz], "Hz", f"{w*scale:g}x{h*scale:g} {path.split(':')[0]}, uptime {server.uptime}s")]
    if mode == "interaction":
        out.extend(action_results(rows))
    elif mode == "poll":
        values = defaultdict(list)
        for row in rows[1:]:
            for k,v in row["poll"].items():
                values[k].append(v)
        for k,v in values.items():
            unit = "bytes" if k.endswith(".bytes") else "count" if k.endswith(".objects") else "ms"
            out.append(result("poll."+k, v, unit))
    else:
        phases = ("front", "behind", "minimized", "tray") if mode.endswith(".focus") else \
            ("window", "tray") if guard is None else ("window",)
        out.extend(idle_results(mode, rows, n, phases))
    return out


if __name__ == "__main__":
    main("console.foreground" if "--foreground" in sys.argv else "console.focus" if "--focus" in sys.argv else "console.isolated", measure, arguments)
