import { describe, expect, test } from "nsh/test";
import { findPlugin, findProvider, magpieLists, noMagpie, readLlama, readMcp } from "../src/core/access";
import { hms, maskEmail, regionOf, shortGPU, thousands } from "../src/core/format";
import { shortError } from "../src/core/host";
import { parseObject } from "../src/core/json";
import { ledgerLive, measuredRate, parseLedger, pendingCU, spent } from "../src/core/ledger";
import { fqdnIn, modelSummary, parseRunners, sha256Hex16 } from "../src/core/models";
import { packageDir, pathsFor } from "../src/core/paths";
import { parseStatus } from "../src/core/status";
import { newerThan, tagIn, versionNumbers } from "../src/core/update";
import { cleanWakeLine, readWakeLine, wakeStageOf } from "../src/core/wake";
import { loadTime, loadWait, noteLoadTime, readLoadTimes } from "../src/core/loads";
import { parseWorker, workerLines } from "../src/core/worker";
import { answerMcp } from "../src/agents";
import { type Console, createConsole, parseAccount, schedule } from "../src/store";
import { fakeHost, type Scene, type SceneName } from "./fakeHost";

describe("paths", () => {
  test("the install is the folder that holds the app", () => {
    expect(packageDir("file:///C:/Users/a%20b/Colab-yoga/nsh/App.tsx")).toBe("C:/Users/a b/Colab-yoga");
    expect(packageDir("file:///Users/me/Colab-yoga/Colab-yoga.app/Contents/Resources/nsh/App.tsx")).toBe("/Users/me/Colab-yoga");
    expect(packageDir("http://127.0.0.1:8790/App.tsx")).toBe("");
  });
  test("runners are looked for in the bridge's order", () => {
    const p = pathsFor("C:/L", "D:/app", { COLAB_YOGA_RUNNERS: "E:\\r.json", COLAB_YOGA_DIR: "F:\\cy\\" });
    const name = "colab_kernel_runners.json";
    expect(p.runners).toEqual(["E:/r.json", `F:/cy/${name}`, `D:/app/${name}`, `C:/L/Colab-yoga/${name}`, `C:/L/Programs/Colab-yoga/${name}`]);
  });
});

describe("models", () => {
  test("an entry's own name, tags and size, in the file's order", () => {
    const c = parseRunners(JSON.stringify({
      b: { slug: "b", alias: "b-q4", engine: "strata", base: "Org/Model-Base", added: true, name: "Model B", tags: ["x", "y", "z"], files: [{ size: 30e9 }, { size: 20e9 }], code: 'SERVICE_FQDN = "a.b.ts.net"' },
      bare: { alias: "bare-q8" },
      b2: { slug: "b2", alias: "b2-q4", base: "org/model-base", name: "Model B2" },
      broken: "not an entry",
      nothing: {},
    }));
    // Versions of the same base stand next to each other where the first of them appeared.
    expect(c.models.map((m) => [m.id, m.name, m.sizeGB, m.engine, m.added])).toEqual([
      ["b", "Model B", 50, "strata", true],
      ["b2", "Model B2", 0, "", false],
      ["bare", "bare-q8", 0, "", false],
      ["nothing", "nothing", 0, "", false],
    ]);
    expect(modelSummary(c.models[0]!)).toBe("x · y · 50 GB");
    expect(c.tailnetURL).toBe("http://a.b.ts.net:443");
    expect(c.sha).toHaveLength(16);
    expect(sha256Hex16("")).toBe("e3b0c44298fc1c14");
    expect(sha256Hex16("abc")).toBe("ba7816bf8f01cfea");
    expect(sha256Hex16("模型")).toBe("c98e118e0a43f078");
  });
  test("a file that is not an object is an error, not an empty library", () => {
    expect(() => parseRunners("[]")).toThrow();
    expect(() => parseRunners('{"a": ')).toThrow();
  });
  test("the service host a script names wins over any other", () => {
    expect(fqdnIn("x = 'other.ts.net'\nSERVICE_FQDN = 'mine.tail.ts.net'")).toBe("mine.tail.ts.net");
    expect(fqdnIn("curl http://box.tail.ts.net:443")).toBe("box.tail.ts.net");
    expect(fqdnIn("nothing")).toBe("");
  });
});

describe("ledger", () => {
  const at = 1_800_000_000;
  const ledger = (points: [number, number][], more = {}) =>
    parseLedger({ balance: points.at(-1)?.[1] ?? 100, checked_ts: at, active: 1, official_rate: 10, session: { start_balance: 100, start_ts: at - 3600, exact: true, points, ...more } });
  test("a rate needs three settlements", () => {
    expect(measuredRate(ledger([[at - 600, 99], [at - 300, 98], [at, 97]]))).toBe(null);
    expect(measuredRate(ledger([[at - 900, 99], [at - 600, 98], [at - 300, 97], [at, 96]]))).toEqual({ rate: 12, steps: 3 });
  });
  test("only the last 35 minutes count", () => {
    const r = measuredRate(ledger([[at - 7200, 99], [at - 1200, 90], [at - 800, 89], [at - 400, 88], [at, 87]]))!;
    expect(r.steps).toBe(3);
    expect(Math.round(r.rate * 100)).toBe(900);
  });
  test("what is spent, pending and live", () => {
    const l = ledger([[at - 360, 97]]);
    expect(spent(l)).toBe(3);
    expect(pendingCU(l, 10, at * 1000)).toBe(1);
    expect(pendingCU(l, 6, (at + 9999) * 1000)).toBe(1); // capped at ten minutes
    expect(ledgerLive(l, at * 1000 + 60_000)).toBe(true);
    expect(ledgerLive(l, at * 1000 + 180_000)).toBe(false);
    expect(ledgerLive(ledger([], { ended_ts: at }), at * 1000)).toBe(false);
  });
});

describe("wake lines", () => {
  test("stages come from the bridge's wording", () => {
    expect(wakeStageOf("申请分配 G4")).toBe(0);
    expect(wakeStageOf("成功分配！正在等待容器内核就绪")).toBe(1);
    expect(wakeStageOf("上传 colab_yoga_server.py")).toBe(2);
    expect(wakeStageOf("别的")).toBe(-1);
  });
  test("a line is shown without its prefix and emoji", () => {
    expect(cleanWakeLine("WAKE_LOG: ✅ 成功分配 G4...")).toBe("成功分配 G4…");
    expect(cleanWakeLine("WAKE_LOG: ⚠️ [重试] 第 2 次")).toBe("[重试] 第 2 次");
  });
  test("outcomes, progress, and what is for the log alone", () => {
    expect(readWakeLine("WAKE_URL: https://x.gradio.live")).toEqual({ kind: "url", url: "https://x.gradio.live" });
    expect(readWakeLine("WAKE_ERROR: 没有配额")).toEqual({ kind: "error", reason: "没有配额" });
    expect(readWakeLine('WAKE_GRAB: {"attempt":3,"waited_s":12.5,"next_s":4,"reason":"没有空机"}')).toEqual(
      { kind: "grab", at: { attempt: 3, waited: 12.5, next: 4, reason: "没有空机" } });
    expect(readWakeLine('WAKE_MACHINE: {"endpoint":"gpu-g4-1","accel":"G4"}')).toEqual(
      { kind: "machine", endpoint: "gpu-g4-1", accel: "G4" });
    expect(readWakeLine("Traceback (most recent call last):")).toEqual({ kind: "log", line: "Traceback (most recent call last):", shown: null });
  });
});

describe("status", () => {
  test("missing and wrongly typed fields read as empty", () => {
    const s = parseStatus({ gpu_name: 7, vram_total_gb: "96", console_lines: ["a", 1], llm_server: { online: true, slots_busy: 2 } });
    expect([s.gpu_name, s.vram_total_gb, s.console_lines.length, s.llm_server?.slotsBusy]).toEqual(["", 0, 1, 2]);
    expect(parseStatus({}).llm_server).toBe(null);
  });
  test("an older server without `configured` forwards when it ever tried", () => {
    const forwards = (mcp_bridge: Record<string, unknown>) => parseStatus({ llm_server: { mcp_bridge } }).llm_server!.mcp!.forwards;
    expect(forwards({ configured: false, error: "x" })).toBe(false);
    expect(forwards({ error: "x" })).toBe(true);
    expect(forwards({ reachable: false })).toBe(true);
    expect(forwards({})).toBe(false);
  });
  test("1.0 use counters require all three fields, and llm_server.state falls back to online", () => {
    expect(parseStatus({ use: { busy_s: 100, loading_s: 50, idle_s: 200 } }).use).toEqual({ busy_s: 100, loading_s: 50, idle_s: 200 });
    expect(parseStatus({ use: { busy_s: 100 } }).use).toBe(null);
    expect(parseStatus({}).use).toBe(null);
    expect(parseStatus({ llm_server: { online: false, state: "starting" } }).llm_server?.state).toBe("starting");
    expect(parseStatus({ llm_server: { online: false, state: "stuck" } }).llm_server?.state).toBe("stuck");
    expect(parseStatus({ llm_server: { online: true } }).llm_server?.state).toBe("ready");
    expect(parseStatus({ llm_server: { online: false } }).llm_server?.state).toBe("off");
  });
});

describe("access", () => {
  const ok = (body: unknown) => ({ status: 200, body: JSON.stringify(body) });
  test("llama-server and Strata health: loaded:false is offline", () => {
    expect(readLlama("b", ok({}), ok({ data: [{ id: "a", meta: { n_ctx: 4096 } }] }), ok([{ is_processing: true }, {}]))).toEqual(
      { base: "b", ok: true, alias: "a", ctx: 4096, slotsTotal: 2, slotsBusy: 1, error: "" });
    expect(readLlama("b", ok({ loaded: false }), ok({ data: [{ id: "a" }] }), ok([]))).toEqual(
      { base: "b", ok: false, alias: "", ctx: 0, slotsTotal: 0, slotsBusy: 0, error: "模型未加载" });
    expect(readLlama("b", ok({ loaded: true }), ok({ data: [{ id: "Huihui-Q5-Strata", meta: { n_ctx: 262144 } }] }), ok([{ is_processing: false }]))).toEqual(
      { base: "b", ok: true, alias: "Huihui-Q5-Strata", ctx: 262144, slotsTotal: 1, slotsBusy: 0, error: "" });
    expect(readLlama("b", ok({}), ok({ data: [{ id: "a" }] }), { status: 501, body: "" }).ok).toBe(true);
    expect(readLlama("b", ok({}), ok({ data: [] }), ok([])).error).toBe("/v1/models 没有返回模型名");
    expect(readLlama("b", { status: 503, body: "" }, ok({}), ok([])).error).toBe("HTTP 503");
  });
  test("only the local MCP's own name counts", () => {
    expect(readMcp(ok({ ok: true, server: "local_mcp" })).up).toBe(true);
    expect(readMcp(ok({ ok: true, name: "LOCAL_MCP" })).up).toBe(true);
    expect(readMcp(ok({ ok: false, server: "local_mcp" })).up).toBe(false);
    expect(readMcp(ok({ server: "grafana" })).error).toContain("grafana");
    expect(readMcp({ status: 200, body: "<html>" }).error).toContain("没报出服务名");
    expect(readMcp({ status: 404, body: "" }).error).toContain("404");
  });
  test("the Magpie provider is found by its address and its key is not kept", () => {
    const file = JSON.stringify({ providers: [{ id: "x", url: "https://x" }, { id: "colab", name: "C", chat: "http://a.ts.net:443/v1", key: "secret", models: ["m"], off: true }] });
    const p = findProvider(file, ["http://127.0.0.1:3427", "http://a.ts.net:443"]);
    expect(p).toEqual({ plugin: false, providerId: "colab", providerName: "C", off: true, models: ["m"] });
    expect(findProvider(file, [""])).toBe(null);
    expect(findProvider(file, ["http://a.ts.net:44"])).toBe(null);
  });
  test("our Magpie plugin counts once it is added and signed in", () => {
    const files = {
      plugins: JSON.stringify({ plugins: [{ spec: "C:\\app\\plugins\\magpie-colab-yoga" }] }), auth: JSON.stringify({ "colab-yoga#1": {} }),
      made: JSON.stringify([{ id: "colab-yoga", name: "Colab", models: [{ id: "atlas" }] }]), providers: null,
    };
    expect(findPlugin(files)).toEqual({ plugin: true, providerId: "colab-yoga", providerName: "Colab", off: false, models: ["atlas"] });
    expect(findPlugin({ ...files, auth: "{}" })).toBe(null);
    expect(findPlugin({ ...files, providers: JSON.stringify({ providers: [{ id: "colab-yoga", off: true }] }) })!.off).toBe(true);
    expect(magpieLists({ ...noMagpie, models: ["colab"] }, "atlas")).toBe(true);
    expect(magpieLists({ ...noMagpie, plugin: true, models: ["colab"] }, "atlas")).toBe(false);
  });
});

describe("update", () => {
  test("only plain releases are compared", () => {
    expect(newerThan("v0.7.1", "0.7.0")).toBe(true);
    expect(newerThan("v0.10.0", "0.9.9")).toBe(true);
    expect(newerThan("v0.7.0", "0.7.0")).toBe(false);
    expect(newerThan("v0.6.9", "0.7.0")).toBe(false);
    expect(newerThan("v1.0.0-beta.1", "0.7.0")).toBe(false);
    expect(newerThan("v1.0.0", "")).toBe(false);
    expect(versionNumbers("1.2")).toBe(null);
    // A trial build is not told to "update" to the MyGo version, which is another app.
    expect(versionNumbers("0.6.0-nsh.1")).toBe(null);
  });
  test("the tag is where GitHub's redirect goes", () => {
    expect(tagIn("https://github.com/o/r/releases/tag/v0.5.3")).toBe("v0.5.3");
    expect(tagIn("https://github.com/o/r/releases")).toBe("");
  });
});

describe("account and schedule", () => {
  test("an API error is not an empty ledger", () => {
    expect(parseAccount({ ok: false, error: "quota" })).toEqual({ error: "quota" });
    expect(parseAccount({ ok: true, logged_in: true, paid_balance: 5, active_assignments: 1, sessions: [{ endpoint: "e", accelerator: "G4" }] }))
      .toMatchObject({ known: true, loggedIn: true, balance: 5, active: 1, endpoint: "e", accel: "G4" });
  });
  test("the tray alone polls every 30 s and probes nothing", () => {
    const due = Array.from({ length: 96 }, (_, i) => schedule(i + 1, true, true, 1));
    expect([due.filter((d) => d.status).length, due.filter((d) => d.account).length, due.filter((d) => d.access).length]).toEqual([8, 3, 0]);
    expect(schedule(1, false, true, 1)).toEqual({ status: true, account: false, access: false });
    expect(schedule(4, false, false, 1).access).toBe(true);
    expect(schedule(4, false, false, 0).access).toBe(false);
    // When keeper actively updates ledger.json, auth_status drops from 90/hr (every 16 ticks) to 6/hr (every 240 ticks).
    const hourNoKeeper = Array.from({ length: 1440 }, (_, i) => schedule(i + 1, false, true, 1, false)).filter((d) => d.account).length;
    const hourWithKeeper = Array.from({ length: 1440 }, (_, i) => schedule(i + 1, false, true, 1, true)).filter((d) => d.account).length;
    expect([hourNoKeeper, hourWithKeeper]).toEqual([90, 6]);
  });
});

test("numbers, names and errors as they are shown", () => {
  expect([thousands(1234567.891), thousands(-1234.5), thousands(12)]).toEqual(["1,234,567.89", "-1,234.50", "12.00"]);
  expect(hms(3725)).toBe("01:02:05");
  expect([maskEmail("someone@example.com"), maskEmail("me@example.com")]).toEqual(["som…@example.com", "me@example.com"]);
  expect([regionOf("gpu-g4-s-asso1c0-3i88"), regionOf("gpu-g4-s-zzz9a-1"), regionOf("")]).toEqual(["新加坡 asso1", "zzz9", ""]);
  expect(shortGPU("NVIDIA RTX PRO 6000 Blackwell Server Edition")).toBe("RTX PRO 6000");
  expect(shortError(new Error("Network request failed: io: … (os error 10061)"))).toBe("拒绝连接");
  expect(shortError(new Error("timeout"))).toBe("超时");
  expect(() => parseObject("[]")).toThrow();
});

const until = async (what: () => boolean) => {
  for (let i = 0; i < 100 && !what(); i++) await new Promise((r) => setTimeout(r, 50));
  expect(what()).toBe(true);
};

/** A worker that runs to its end takes a while on the real clock. */
const wakeOf = (calls: { bridge: string[] }) => calls.bridge.filter((b) => /^(wake|grab)_start/.test(b));

describe("a worker of the bridge", () => {
  test("its log is read once, whole lines only, and of refusals in a row the last", () => {
    const first = '10.0\tWAKE_LOG: a\n11.0\tWAKE_GRAB: {"attempt":1}\n12.0\tWAKE_GRAB: {"attempt":2}\n13.0\tWAKE_LO';
    const read = workerLines(first, 0);
    expect(read.lines).toEqual([{ at: 10_000, line: "WAKE_LOG: a" }, { at: 12_000, line: 'WAKE_GRAB: {"attempt":2}' }]);
    expect(workerLines(`${first}G: b\n`, read.next).lines).toEqual([{ at: 13_000, line: "WAKE_LOG: b" }]);
    expect(parseWorker('{"id":"x","started":5,"gpu":"G4"}')).toMatchObject({ kind: "grab", endedAt: 0 }); // from before wakes were workers
    expect(parseWorker('{"id":"x","kind":"later"}')).toBe(null);
  });

  test("a grab keeps the GPU it was started with, and the account cannot change under it", async () => {
    const { host, calls } = fakeHost("scarce");
    const c = await createConsole(host);
    void c.startGrab();
    c.setGpu("H100");
    await until(() => (c.wake()?.grab?.tries ?? 0) > 0);
    expect(c.wake()?.gpu).toBe("G4");
    await c.startBinding();
    expect(calls.bridge).not.toContain("auth_url");
    c.stopGrab();
    await until(() => c.wake() === null);
    expect(c.wakeFailure()).toBe(null);
  });

  test("a console opened halfway shows where it is, and one long over is no news", async () => {
    const { host, files } = fakeHost("none");
    const at = Date.now() / 1000;
    files.set(host.paths.worker, JSON.stringify({ id: "w1", kind: "wake", pid: 1, started: at - 60, gpu: "H100" }));
    files.set(host.paths.workerLog, `${at - 50}\tWAKE_LOG: 🔌 连接内核，检查连通性...\n`);
    const c = await createConsole(host);
    await c.start();
    await until(() => c.wake()?.stage === 1);
    expect([c.wake()!.gpu, c.wake()!.line]).toEqual(["H100", "连接内核，检查连通性…"]);
    files.set(host.paths.workerLog, `${files.get(host.paths.workerLog)}${at}\tWAKE_ERROR: 没有配额\n`);
    files.set(host.paths.worker, JSON.stringify({ id: "w1", kind: "wake", pid: 1, started: at - 60, gpu: "H100", ended: at, exit: 1 }));
    await until(() => c.wakeFailure()?.reason === "没有配额");
    await until(() => JSON.parse(files.get(host.paths.settings)!).grabSeen === "w1");

    files.set(host.paths.worker, JSON.stringify({ id: "w0", kind: "wake", pid: 1, started: at - 9000, gpu: "G4", ended: at - 8000, exit: 1 }));
    const later = await createConsole(host);
    await later.start();
    await new Promise((resolve) => setTimeout(resolve, 200));
    expect(later.wake()).toBe(null);
  });

  test("redeploying a live instance keeps its GPU and names it, so that no other is taken", async () => {
    const { host, calls } = fakeHost("lost");
    const c = await createConsole(host);
    await c.refreshAccount();
    c.setGpu("H100");
    void c.startWake();
    await until(() => wakeOf(calls).length > 0);
    expect(wakeOf(calls)).toEqual(["wake_start --gpu G4 --expect-endpoint=gpu-g4-s-asso1c0-3i88"]);
  });
});

describe("leaving", () => {
  const leaving = async (scene: SceneName) => {
    const fake = fakeHost(scene);
    const c = await createConsole(fake.host);
    await c.refreshAccount();
    let gone = 0;
    const way = (label: string) => c.quitAsk()!.ways.find((w) => w.label === label)!.run();
    return { ...fake, c, quit: () => c.quit(() => void gone++), gone: () => gone, way };
  };

  test("waits for a release that is on its way", async () => {
    const { c, calls, quit, gone } = await leaving("serving");
    void c.release();
    quit();
    expect(gone()).toBe(0);
    await until(() => gone() === 1);
    expect(calls.bridge).toContain("stop_all");
  });

  test("stays where a release did not go through", async () => {
    const { c, quit, gone, way } = await leaving("releaseFails");
    quit();
    way("全部释放并退出");
    await until(() => c.releaseError() !== "");
    expect(c.releaseError()).toBe("释放未完成：仍有 1 台实例，每小时扣 10.05 CU。");
    expect(gone()).toBe(0);
  });

  test("a grab can go on without the console, or be stopped", async () => {
    const { c, files, host, quit, gone, way } = await leaving("scarce");
    void c.startGrab();
    await until(() => (c.wake()?.grab?.tries ?? 0) > 0);
    quit();
    expect(gone()).toBe(0);
    way("继续抢，只退出");
    await until(() => gone() === 1);
    expect(files.has(host.paths.workerStop)).toBe(false);
    quit();
    way("停止抢并退出");
    await until(() => gone() === 2);
    expect(files.get(host.paths.workerStop)).toBe(JSON.parse(files.get(host.paths.worker)!).id);
  });

  test("a stop reaches a grab that is only being started, and nobody leaves before", async () => {
    const { c, files, host, quit, gone, way } = await leaving("scarce");
    const bridge = host.bridge.bind(host);
    host.bridge = async (cmd, args, timeout) => {
      if (cmd === "grab_start") await new Promise((resolve) => setTimeout(resolve, 500));
      return bridge(cmd, args, timeout);
    };
    void c.startGrab();
    quit();
    way("停止抢并退出");
    await new Promise((resolve) => setTimeout(resolve, 200));
    expect(gone()).toBe(0);
    await until(() => gone() === 1);
    expect(files.get(host.paths.workerStop)).toBe(JSON.parse(files.get(host.paths.worker)!).id);
  });

  test("a machine that came while the question was open is asked about anew", async () => {
    const { c, scene, quit, gone } = await leaving("none");
    scene.refusals = 0;
    void c.startGrab();
    quit();
    const stop = c.quitAsk()!.ways.at(-1)!;
    await until(() => c.account().active === 1);
    expect(c.quitAsk()).toBe(null);
    stop.run();
    await until(() => c.quitAsk() !== null);
    expect([gone(), c.quitAsk()!.title]).toEqual([0, "还有 Colab 实例在运行，确定退出？"]);
  });

  test("a grab whose start was never confirmed keeps the console: it may be running", async () => {
    const { c, host, quit, gone, way } = await leaving("scarce");
    host.bridge = async (cmd) => {
      await new Promise((resolve) => setTimeout(resolve, 200));
      return cmd === "grab_start" ? { ok: false, error: "未收到后台任务的启动确认，请检查账号状态。" } : { ok: false, error: "x" };
    };
    void c.startGrab();
    quit();
    way("停止抢并退出");
    await until(() => c.wakeFailure() !== null);
    await new Promise((resolve) => setTimeout(resolve, 200));
    expect(gone()).toBe(0);
  });

  test("a grab that could not be told to stop keeps the console", async () => {
    const { c, host, calls, quit, gone, way } = await leaving("scarce");
    void c.startGrab();
    await until(() => (c.wake()?.grab?.tries ?? 0) > 0);
    host.writeFile = async () => {
      throw new Error("磁盘已满");
    };
    quit();
    way("停止抢并退出");
    await until(() => calls.notified.length > 0);
    expect([gone(), calls.notified[0]]).toEqual([0, "没能停止抢机器：请重试，抢到后仍会计费。磁盘已满"]);
  });

  test("with a GPU that bills it says what stays, and releases only when told to", async () => {
    const { c, calls, quit, gone, way } = await leaving("serving");
    quit();
    expect(gone()).toBe(0);
    way("留着，只退出");
    await until(() => gone() === 1);
    expect(calls.bridge).not.toContain("stop_all");
    quit();
    way("全部释放并退出"); // no server has answered yet, so how the machine is kept is not known for certain
    await until(() => gone() === 2);
    expect([calls.bridge.includes("stop_all"), c.account().active]).toEqual([true, 0]);
  });

  test("a new build takes over at once, but not from under an instruction", async () => {
    const { host } = fakeHost("empty");
    const c = await createConsole(host);
    let gone = false;
    const go = () => void (gone = true);
    void c.release();
    c.handOver(go);
    expect(gone).toBe(false);
    await until(() => !c.releasing());
    c.handOver(go);
    expect(gone).toBe(true);
  });
});

test("loading a model pushes an updated runners list first when server runners_sha differs", async () => {
  const { host, calls } = fakeHost("empty");
  const c = await createConsole(host);
  await c.start();
  await until(() => c.connected());
  // Simulate local runners file changing while VM still has an older sha
  const path = host.paths.runners[1]!;
  const orig = JSON.parse((await host.readFile(path))!.text);
  orig["extra-7b"] = { slug: "extra-7b", alias: "extra-7b-q4", name: "Extra 7B", files: [{ size: 4e9 }] };
  await host.writeFile(path, JSON.stringify(orig));
  await c.reloadCatalog();
  c.loadModel("atlas-32b");
  await until(() => calls.posts.some((p) => p.path === "/api/load_model"));
  expect(calls.bridge).toContain("push_runners");
});

test("H1: WAKE_MACHINE sets active >= 1 so keep choices during deployment target the new machine", async () => {
  const { host, calls } = fakeHost("none");
  const c = await createConsole(host);
  await c.refreshAccount();
  expect(c.machine()).toBe("");
  const wakeDone = c.startWake();
  await until(() => c.machine() === "gpu-g4-s-asso1c0-3i88");
  c.setKeep({ mode: "hold", minutes: 0, untilMs: 0, cap: 150, before: 0, setAtMs: Date.now() });
  await wakeDone;
  expect(calls.bridge.some((b) => b.startsWith("keep hold --endpoint=gpu-g4-s-asso1c0-3i88"))).toBe(true);
});

test("H3: intermediate status polls during slow push_runners do not falsely fail loadModel", async () => {
  const { host, calls } = fakeHost("empty");
  const origBridge = host.bridge.bind(host);
  host.bridge = async (cmd, args, timeout) => {
    if (cmd === "push_runners") await new Promise((r) => setTimeout(r, 400));
    return origBridge(cmd, args, timeout);
  };
  const c = await createConsole(host);
  await c.start();
  await until(() => c.connected());
  const path = host.paths.runners[1]!;
  const orig = JSON.parse((await host.readFile(path))!.text);
  orig["slow-7b"] = { slug: "slow-7b", alias: "slow-7b-q4", name: "Slow 7B", files: [{ size: 4e9 }] };
  await host.writeFile(path, JSON.stringify(orig));
  await c.reloadCatalog();
  c.loadModel("atlas-32b");
  expect(c.switching()?.asking).toBe(true);
  await until(() => calls.posts.some((p) => p.path === "/api/load_model"));
  expect(calls.notified.filter((n) => n.includes("加载失败"))).toEqual([]);
});

test("M2: failed first-time keep rolls back optimistic state when keep.json does not exist", async () => {
  const { host, files } = fakeHost("none");
  files.delete(host.paths.keep);
  const origBridge = host.bridge.bind(host);
  host.bridge = async (cmd, args, timeout) => {
    if (cmd === "keep") return { ok: false, error: "模拟写入失败" };
    return origBridge(cmd, args, timeout);
  };
  const c = await createConsole(host);
  c.setKeep({ mode: "hold", minutes: 0, untilMs: 0, cap: 100, before: 0, setAtMs: Date.now() });
  expect(c.kept().mode).toBe("hold");
  await until(() => c.kept().mode === "idle");
  expect(c.kept().mode).toBe("idle");
});

describe("1.0 store behaviors (F5/F6)", () => {
  test("F5: cached ledger balance clears on logout or account switch", async () => {
    const { host, scene } = fakeHost("staleBalance");
    const c = await createConsole(host);
    await c.start();
    await until(() => c.ledger().checkedAt > 0 && c.accountFailures() > 0);
    expect(c.ledger().balance).toBe(1284.6);
    expect(c.accountFailures()).toBeGreaterThan(0);

    // Confirming not logged in immediately clears cached ledger balance.
    scene.authError = undefined;
    scene.loggedIn = false;
    await c.refreshAccount();
    expect(c.ledger().checkedAt).toBe(0);
    expect(c.account().loggedIn).toBe(false);
  });

  test("R2-H2: logout clears account immediately and ignores stale ledger even if next auth_status fails", async () => {
    const { host, scene } = fakeHost("serving");
    const c = await createConsole(host);
    await c.start();
    await until(() => c.account().loggedIn && c.ledger().checkedAt > 0);
    // Simulate auth_status failing immediately after logout succeeds
    const origBridge = host.bridge.bind(host);
    host.bridge = async (cmd, args, timeout) => {
      if (cmd === "auth_status" && !scene.loggedIn) return { ok: false, error: "临时网络错误" };
      return origBridge(cmd, args, timeout);
    };
    await c.logout();
    expect(c.account().loggedIn).toBe(false);
    expect(c.ledger().checkedAt).toBe(0);
    expect(c.balance()).toBe(0);
  });

  test("R2-H3: startWake is blocked while release() is in flight", async () => {
    const { host, calls } = fakeHost("lost");
    const c = await createConsole(host);
    await c.refreshAccount();
    const rel = c.release();
    await until(() => c.releasing());
    await c.startWake();
    await rel;
    expect(wakeOf(calls)).toEqual([]);
  });

  test("R2-H4: consecutive dropHfLink discards stale inspect response and inspects the latest link", async () => {
    const { host } = fakeHost("grouped");
    const origBridge = host.bridge.bind(host);
    host.bridge = async (cmd, args, timeout) => {
      if (cmd === "model_inspect" && args.at(-1)?.includes("First-Model")) {
        await new Promise((r) => setTimeout(r, 250));
      }
      return origBridge(cmd, args, timeout);
    };
    const c = await createConsole(host);
    c.dropHfLink("https://huggingface.co/Org/First-Model-GGUF");
    await new Promise((r) => setTimeout(r, 30));
    c.dropHfLink("https://huggingface.co/Org/Second-Model-GGUF");
    await until(() => c.modelChecked().includes("Second-Model"));
    expect(c.modelRepo()).toContain("Second-Model");
  });

  test("foreign keeper ledger from account A is ignored after switching to account B", async () => {
    const { host, files } = fakeHost("serving");
    const origBridge = host.bridge.bind(host);
    let asB = false;
    host.bridge = async (cmd, args, timeout) => {
      if (cmd === "auth_status" && asB) {
        return { ok: true, logged_in: true, email: "other@example.com", paid_balance: 500, burn_rate_hourly: 0, active_assignments: 0, sessions: [], credits: [] };
      }
      return origBridge(cmd, args, timeout);
    };
    const c = await createConsole(host);
    await c.start();
    await until(() => c.account().loggedIn && c.keeperAlive() && c.ledger().checkedAt > 0);

    // Switch to Account B while Account A's keeper keeps writing fresher ledger.json with A's endpoint
    asB = true;
    await c.refreshAccount();
    files.set(host.paths.ledger, JSON.stringify({
      balance: 9999.9, checked_ts: (Date.now() + 60_000) / 1000, active: 1, official_rate: 10.05, poll_s: 15,
      session: { start_balance: 10000, start_ts: Date.now() / 1000 - 600, exact: true, points: [] },
    }));
    await new Promise((r) => setTimeout(r, 100));
    expect(c.balance()).toBe(500);
    expect(c.billingLive()).toBe(false);
    expect(c.keeperAlive()).toBe(false);

    // When keeper.json has empty endpoint (fresh boot before listed), local ledger is adopted normally
    files.set(host.paths.keeper, JSON.stringify({ pid: 1, rev: 3, endpoint: "", beats: 1, exit_reason: "" }));
    await c.checkReminders();
    expect(c.keeperAlive()).toBe(true);
  });

  test("late in-flight GET /api/status issued during POST /api/load_model cannot falsely fail load", async () => {
    const { host, calls } = fakeHost("serving");
    const origRequest = host.door.bind(host);
    let releaseStaleGet: (() => void) | null = null;
    let armed = false;
    host.door = async (at, method, path, body, timeout) => {
      if (armed && method === "GET" && path === "/server/api/status" && !releaseStaleGet) {
        const snap = await origRequest(at, method, path, body, timeout);
        await new Promise<void>((r) => {
          releaseStaleGet = r;
        });
        return snap;
      }
      return origRequest(at, method, path, body, timeout);
    };
    const c = await createConsole(host);
    await c.start();
    await until(() => c.connected());
    armed = true;
    c.loadModel("birch-70b");
    await until(() => calls.posts.some((p) => p.path === "/api/load_model") && !c.switching()?.asking);
    // Now deliver the stale GET /api/status that saw the old model before load_model completed
    if (releaseStaleGet) (releaseStaleGet as () => void)();
    await new Promise((r) => setTimeout(r, 120));
    expect(calls.notified.filter((n) => n.includes("加载失败"))).toEqual([]);
    expect(c.switching()?.id).toBe("birch-70b");
  });

  test("POST /api/load_model HTTP 409 surfaces the server's message", async () => {
    const { host, scene, calls } = fakeHost("empty");
    scene.loadConflictMessage = "上一个模型还没有停下来，没有开始加载，请稍后再试。";
    const c = await createConsole(host);
    await c.start();
    await until(() => c.connected());
    c.loadModel("atlas-32b");
    await until(() => calls.notified.length > 0);
    expect(calls.notified[0]).toContain("上一个模型还没有停下来，没有开始加载，请稍后再试。");
    expect(c.switching()).toBe(null);
  });

  test("F6: wakeLoadLast passes --load only on fresh machines when last model is in catalog", async () => {
    const runCase = async (name: SceneName, setup: (c: Console, scene: Scene) => Promise<void>) => {
      const f = fakeHost(name);
      const c = await createConsole(f.host);
      await setup(c, f.scene);
      void c.startWake();
      await until(() => wakeOf(f.calls).length > 0);
      return { c, wake: wakeOf(f.calls)[0] };
    };
    const [offCase, onCase, redeployCase, missingCase] = await Promise.all([
      // Default false -> never passes --load
      runCase("none", async (c) => {
        await c.start();
        await until(() => c.catalog().models.length > 0);
        expect(c.wakeLoadLast()).toBe(false);
      }),
      // Enabled with valid lastModel -> fresh wake passes --load atlas-32b
      runCase("none", async (c) => {
        await c.start();
        await until(() => c.catalog().models.length > 0);
        c.setWakeLoadLast(true);
      }),
      // Enabled during redeploy (active > 0) -> never passes --load
      runCase("lost", async (c) => {
        await c.start();
        await until(() => c.account().active === 1);
        c.setWakeLoadLast(true);
      }),
      // Enabled when catalog has no matching model -> never passes --load
      runCase("noRunners", async (c, scene) => {
        scene.active = false;
        scene.server = false;
        await c.start();
        await until(() => c.account().known);
        c.setWakeLoadLast(true);
        expect(c.wakeLoadTarget()).toBe(null);
      }),
    ]);
    expect(offCase.wake).toBe("wake_start --gpu G4 --expect-endpoint=");
    expect(onCase.wake).toBe("wake_start --gpu G4 --expect-endpoint= --load atlas-32b");
    expect(redeployCase.wake).toBe("wake_start --gpu G4 --expect-endpoint=gpu-g4-s-asso1c0-3i88");
    expect(missingCase.wake).toBe("wake_start --gpu G4 --expect-endpoint=");
  });
});

describe("failures stay where they happened", () => {
  const ready = async (scene: SceneName) => {
    const fake = fakeHost(scene);
    const c = await createConsole(fake.host);
    await c.start();
    await until(() => c.connected());
    return { ...fake, c };
  };

  test("a load that failed says what is left, until something loads", async () => {
    const { c, scene } = await ready("serving");
    scene.loadConflictMessage = "磁盘满了";
    c.loadModel("birch-70b");
    await until(() => c.loadFault() !== null);
    expect(c.loadFault()).toEqual({ id: "birch-70b", why: "磁盘满了", fromId: "atlas-32b", before: "Atlas 32B" });
    scene.loadConflictMessage = undefined;
    c.loadModel("birch-70b");
    expect(c.loadFault()).toBe(null);
  });

  test("a keep-alive and an unload that failed", async () => {
    const { c, scene } = await ready("controlFails");
    await c.touch();
    await c.unload("atlas-32b");
    expect([c.touchError(), c.unloadError()]).toEqual(["云端忙", "云端忙"]);
    scene.controlError = undefined;
    await c.touch();
    expect(c.touchError()).toBe("");
  });

  test("a model list that is cut short keeps the last one in sight and loads nothing by it", async () => {
    const { c, files, host } = await ready("empty");
    files.set(host.paths.runners[1]!, '{"atlas-32b": {');
    await c.reloadCatalog();
    expect([c.catalog().models.length, c.loadOff()]).toEqual([3, "模型清单不完整，已暂停同步和加载。重新导出后会自动恢复。"]);
  });
});

describe("what goes wrong for a moment", () => {
  const ready = async (scene: SceneName) => {
    const fake = fakeHost(scene);
    const c = await createConsole(fake.host);
    await c.start();
    await until(() => c.connected());
    return { ...fake, c };
  };

  test("a file that cannot be read just then ends neither a worker's following nor the keep setting", async () => {
    const { host, calls } = fakeHost("scarce");
    const c = await createConsole(host);
    const [stamp, read] = [host.fileStamp, host.readFile];
    let failures = 0;
    const flaky = <T,>(real: (path: string) => Promise<T>) => async (path: string) => {
      if ([host.paths.workerLog, host.paths.worker, host.paths.keep].includes(path) && failures++ % 5 < 2) throw new Error("sharing violation");
      return real(path);
    };
    void c.startGrab();
    await until(() => c.wake() !== null);
    [host.fileStamp, host.readFile] = [flaky(stamp), flaky(read)];
    await until(() => (c.wake()?.grab?.tries ?? 0) > 1);
    expect(c.wakeFailure()).toBe(null);
    c.setIdle(60);
    await new Promise((resolve) => setTimeout(resolve, 600));
    c.setIdle(15);
    await until(() => calls.bridge.filter((b) => b.startsWith("keep ")).length === 2);
    c.stopGrab();
    await until(() => c.wake() === null);
  });

  test("another model can be loaded after one was cancelled while the list was on its way", async () => {
    const { c, host, files, calls } = await ready("empty");
    const bridge = host.bridge.bind(host);
    host.bridge = async (cmd, args, timeout) => {
      if (cmd === "push_runners") await new Promise((resolve) => setTimeout(resolve, 800));
      return bridge(cmd, args, timeout);
    };
    const path = host.paths.runners[1]!;
    files.set(path, JSON.stringify({ ...JSON.parse(files.get(path)!), extra: { slug: "extra", alias: "extra", name: "Extra" } }));
    await c.reloadCatalog();
    c.loadModel("atlas-32b");
    await c.unload("");
    c.loadModel("birch-70b");
    await until(() => calls.posts.some((p) => p.path === "/api/load_model"));
    expect(calls.posts.filter((p) => p.path === "/api/load_model").map((p) => p.body.model_id)).toEqual(["birch-70b"]);
  });

  test("an answer that comes after the release does not bring the machine back", async () => {
    const { c, host } = await ready("serving");
    const door = host.door.bind(host);
    host.door = async (at, method, path, body, timeout) => {
      const answer = await door(at, method, path, body, timeout);
      if (path === "/server/api/touch") await new Promise((resolve) => setTimeout(resolve, 2500));
      return answer;
    };
    const touched = c.touch();
    await c.release();
    await touched;
    expect([c.connected(), c.serverURL(), c.account().active]).toEqual([false, "", 0]);
  });

  test("the account is read once more when it is asked for while a reading is on its way", async () => {
    const { host, scene } = fakeHost("signedOut");
    const c = await createConsole(host);
    void c.refreshAccount();
    scene.loggedIn = false;
    expect(await c.submitAuthCode("4/good-code")).toBe(true);
    await until(() => c.account().loggedIn);
  });
});

describe("how long a load takes", () => {
  test("remembers the first on a machine and the later ones apart", () => {
    let t = noteLoadTime({}, "a", "m1", 400_000);
    expect([loadTime(t.a, "m1"), loadTime(t.a, "m2")]).toEqual(["下载并装载要几分钟", "上次加载用了约 7 分钟"]);
    t = noteLoadTime(t, "a", "m1", 42_000);
    expect([loadTime(t.a, "m1"), loadTime(t.a, "m2")]).toEqual(["上次加载用了约 40 秒", "上次加载用了约 7 分钟"]);
    expect(noteLoadTime(t, "a", "m1", 9_000_000)).toBe(t);
    expect(loadWait(t.a, "m1", 110_000)).toContain("已经比上次（约 40 秒）久了");
    expect(readLoadTimes({ a: t.a, b: 7 })).toEqual({ a: t.a });
  });
});

describe("agents, over MCP", () => {
  const agent = async (scene: SceneName) => {
    const fake = fakeHost(scene);
    const c = await createConsole(fake.host);
    await c.start();
    await until(() => c.account().known && c.access().at > 0 && c.catalog().models.length > 0);
    const rpc = async (method: string, params?: unknown) => {
      const answer = await answerMcp(c, JSON.stringify({ jsonrpc: "2.0", id: 1, method, params }));
      return JSON.parse(answer.body);
    };
    const call = async (name: string, args: unknown = {}) => {
      const { isError, content } = (await rpc("tools/call", { name, arguments: args })).result;
      return isError ? { refused: content[0].text as string } : JSON.parse(content[0].text);
    };
    return { ...fake, c, rpc, call };
  };

  test("speaks the protocol", async () => {
    const { c, rpc } = await agent("none");
    expect((await rpc("initialize", { protocolVersion: "2025-03-26" })).result).toMatchObject({ protocolVersion: "2025-03-26", serverInfo: { name: "colab-yoga" } });
    expect((await rpc("initialize", { protocolVersion: "1999" })).result.protocolVersion).toBe("2025-06-18");
    expect((await rpc("tools/list")).result.tools.map((t: { name: string }) => t.name)).toEqual(["status", "list_models", "wake", "load_model", "keep", "set_appearance", "release"]);
    expect((await rpc("nope")).error.code).toBe(-32601);
    expect(await answerMcp(c, '{"jsonrpc":"2.0","method":"notifications/initialized"}')).toEqual({ status: 202, body: "" });
    expect(JSON.parse((await answerMcp(c, "[")).body).error.code).toBe(-32700);
  });

  test("status gives the address only once it was seen to answer with this model", async () => {
    const { c, scene, call } = await agent("serving");
    await until(() => c.served() !== null && c.access().llama.ok && c.access().llama.base.includes("3427"));
    const s = await call("status");
    expect(s).toMatchObject({ account: { active_assignments: 1 }, machine: { state: "running", gpu: "G4" }, model: { state: "ready", id: "atlas-32b" } });
    expect(s.api).toEqual({ openai_base_url: "http://127.0.0.1:3427/v1", anthropic_base_url: "http://127.0.0.1:3427", api_key: "colab-yoga", model: "colab" });
    scene.localProblem = "端口被占用";
    await c.openLocal();
    expect(await call("status")).toMatchObject({ api_unavailable: "端口被占用" });
  });

  test("spends and ends nothing until the user allows it", async () => {
    const { c, calls, call } = await agent("none");
    for (const tool of ["wake", "release"]) expect((await call(tool)).refused).toContain("has not allowed");
    expect(wakeOf(calls)).toEqual([]);
    c.setAgentsMay(true);
    expect((await call("wake", { gpu: "B200" })).refused).toContain("gpu must be one of");
    expect((await call("wake", { gpu: null })).refused).toContain("must have a value");
    expect((await call("wake", { model: "x" })).refused).toBe("expected only gpu");
    expect((await call("wake", { gpu: "h100" })).machine).toMatchObject({ state: "waking", gpu: "H100" });
    await until(() => wakeOf(calls).length === 1);
  });

  test("loads by id, and leaves a keep policy of the user's own alone", async () => {
    const { c, calls, call } = await agent("empty");
    await until(() => c.connected());
    expect((await call("load_model", { id: "nope" })).refused).toContain("take an id from list_models");
    expect((await call("keep", { idle_minutes: 60 })).machine.idle_minutes).toBe(60);
    expect((await call("load_model", { id: "atlas-32b" })).model).toMatchObject({ state: "loading", id: "atlas-32b" });
    await until(() => calls.posts.some((p) => p.path === "/api/load_model"));
    c.setKeep({ mode: "hold", minutes: 0, untilMs: 0, cap: 0, before: 0, setAtMs: 0 });
    expect((await call("keep", { idle_minutes: 15 })).refused).toContain("theirs to change");
  });

  test("changes the look, or says why not", async () => {
    const { c, call } = await agent("none");
    expect(await call("set_appearance", { mode: "light", accent: "#3fb68b" })).toMatchObject({ mode: "light", colors_now: { accent: "#3FB68B", background: "#FFFFFF" } });
    expect((await call("set_appearance", { canvas: { dark: "#FFFFFF" } })).refused).toContain("不适合做深色的底色");
    expect((await call("set_appearance")).appearance).toEqual({ style: "black", accent: "#3FB68B" });
    expect(c.theme()).toBe("light");
  });
});
