import { describe, expect, test } from "nsh/test";
import { emptyChoice } from "../src/core/keep";
import { type TrayInput, trayKeepSubmenuItems, traySignature, trayStatusLine, trayTooltip } from "../src/core/tray";
import {
  emptyHistoryBook, formatDurationZh, formatMonthDayTime, formatUseBreakdown, type HistorySession,
  historyWindowSummary, lastSessionLine, parseHistoryBook, parseUseBreakdown, recentSessions, whyText,
} from "../src/core/usage";

const day = 86_400_000, hour = 3_600_000;
const now = new Date(2026, 11, 24, 12).getTime();

describe("session breakdown", () => {
  test("only complete counters from the server qualify, starting at five minutes", () => {
    for (const raw of [undefined, null, [], 0, { busy_s: 1, idle_s: 2 }, { busy_s: 0, idle_s: "2", loading_s: 300 }]) {
      expect(parseUseBreakdown(raw)).toBeNull();
    }
    const use = parseUseBreakdown({ busy_s: 299.9, loading_s: -5, idle_s: 0 });
    expect(use).toEqual({ busyS: 299, loadingS: 0, idleS: 0 });
    expect(formatUseBreakdown(null, 4, true)).toBeNull();
    expect(formatUseBreakdown(use, 4, true)).toBeNull();
    expect(formatUseBreakdown({ busyS: 150, loadingS: 30, idleS: 120 }, 4, true)).toEqual({
      text: "推理 2.00 CU · 准备和加载 0.40 CU · 闲置 1.60 CU（40%）",
      busyShare: 0.5, loadingShare: 0.1, idleShare: 0.4, idlePct: 40,
    });
  });

  test("only live deductions are apportioned, otherwise whole shares sum to 100", () => {
    const use = { busyS: 910, loadingS: 230, idleS: 700 };
    expect(formatUseBreakdown(use, 18.4, true)?.text).toBe("推理 9.10 CU · 准备和加载 2.30 CU · 闲置 7.00 CU（38%）");
    const shares = "推理 49% · 准备和加载 13% · 闲置 38%";
    expect(formatUseBreakdown(use, 18.4, false)?.text).toBe(shares);
    expect(formatUseBreakdown(use, 0, true)?.text).toBe(shares);
    expect(formatUseBreakdown({ busyS: 150, loadingS: 150, idleS: 0 }, 0.01, true)?.text)
      .toBe("推理 0.01 CU · 准备和加载 0.00 CU · 闲置 0.00 CU（0%）");
  });
});

const session: HistorySession = {
  startMs: now - hour, endMs: now, gpu: "G4", spent: 10, exact: true, why: "released", use: null,
};

describe("history.json", () => {
  test("missing history is quiet, malformed input is distinguishable and never partially displayed", () => {
    expect(parseHistoryBook("  ")).toEqual({ book: emptyHistoryBook(), error: "" });
    expect(lastSessionLine(emptyHistoryBook())).toBe("");
    for (const text of ["{", "[]", '{"v":1,"since":1,"sessions":[{}]}']) {
      const { book, error } = parseHistoryBook(text);
      expect(book).toEqual(emptyHistoryBook());
      expect(error.length).toBeGreaterThan(0);
    }
  });

  test("bridge seconds, local start time, missing use and lower bounds", () => {
    const startMs = new Date(2026, 11, 23, 21, 17, 0, 500).getTime();
    const start = startMs / 1000;
    const { book, error } = parseHistoryBook(JSON.stringify({ v: 1, since: start - 3600, sessions: [
      { start: start - 3600, end: start - 60, gpu: "", exact: false, spent: 1, why: "" },
      { start, end: start + 8600, gpu: "G4", spent: 23.94, exact: true, why: "idle_release",
        use: { busy_s: 4200, loading_s: 900, idle_s: 3500 } },
    ] }));
    expect(error).toBe("");
    expect(book.sinceMs).toBe(startMs - hour);
    expect(book.sessions[0]?.use).toBeNull();
    expect(book.sessions[1]).toEqual({
      startMs, endMs: startMs + 8600000, gpu: "G4", spent: 23.94, exact: true, why: "idle_release",
      use: { busyS: 4200, loadingS: 900, idleS: 3500 },
    });
    expect(lastSessionLine(book)).toBe("上次 12-23 21:17，运行 2 小时 23 分，用了 23.94 CU。闲置到点，自动释放。");
    expect(lastSessionLine({ ...book, sessions: book.sessions.slice(0, 1) }))
      .toBe("上次 12-23 20:17，运行 59 分，用了 ≥ 1.00 CU。没记到结束原因。");
    expect(formatMonthDayTime(new Date(2026, 0, 2, 3, 4).getTime())).toBe("01-02 03:04");
    expect([59, 2760, 3600].map(formatDurationZh)).toEqual(["不到 1 分", "46 分", "1 小时"]);
    expect(["idle_release", "until_release", "released", "no_assignment", ""].map(whyText)).toEqual([
      "闲置到点，自动释放", "到了定好的时间，自动释放", "手动释放", "被 Colab 收回，或在别处释放", "没记到结束原因",
    ]);
  });

  test("newest ten first, preserving the bridge's order in memory", () => {
    const sessions = Array.from({ length: 12 }, (_, startMs) => ({ ...session, startMs }));
    const book = { ...emptyHistoryBook(), sessions };
    expect(recentSessions(book).map((s) => s.startMs)).toEqual([11, 10, 9, 8, 7, 6, 5, 4, 3, 2]);
    expect(recentSessions(book, 1)).toEqual([sessions[11]]);
    expect(sessions[0]?.startMs).toBe(0);
  });
});

describe("rolling history", () => {
  test("a live deduction at the first timestamp counts once, even without history", () => {
    const summary = historyWindowSummary(emptyHistoryBook(), now, {
      startMs: now, spent: 1, exact: false, use: { busyS: 0, loadingS: 0, idleS: 0 },
    });
    expect(summary.headline).toBe("12-24 起共 1.00 CU");
    expect(summary.chartRows).toEqual([{ label: "12-24", busy: 0, loading: 0, idle: 0, total: 1 }]);
  });

  test("only a full week has a daily pace, unknown activity contributes spend alone", () => {
    const book = { v: 1, sinceMs: now - 7 * day + 1, sessions: [session] };
    const summary = historyWindowSummary(book, now);
    expect(summary.fullWeek).toBe(false);
    expect(summary.avgDaily).toBeNull();
    expect(summary.idlePct).toBeNull();
    expect(summary.headline).toBe("12-17 起共 10.00 CU");
    expect(summary.chartRows).toEqual([{ label: "12-24", busy: 0, loading: 0, idle: 0, total: 10 }]);
    expect(historyWindowSummary(emptyHistoryBook(), now).fullWeek).toBe(false);
  });

  test("prorate time and CU across the window, include live use, exclude unsampled time", () => {
    const sinceMs = now - 7 * day;
    const book = { v: 1, sinceMs, sessions: [
      { ...session, startMs: sinceMs - 2 * hour, endMs: sinceMs - hour },
      { ...session, startMs: sinceMs - hour, endMs: sinceMs + hour, spent: 20,
        use: { busyS: 0, loadingS: 0, idleS: 7200 } },
      { ...session, startMs: now - day, endMs: now - day + hour, spent: 42 },
    ] };
    const summary = historyWindowSummary(book, now, {
      startMs: now - hour, spent: 4, exact: false, use: { busyS: 2700, loadingS: 900, idleS: 0 },
    });
    expect(summary.fullWeek).toBe(true);
    expect(summary.avgDaily).toBe(8);
    expect(summary.totalCU).toBe(56);
    expect(summary.headline).toBe("近 7 天 56.00 CU，平均每天 8.00 CU，闲置占 50%");
    expect(summary.chartRows).toEqual([
      { label: "12-17", busy: 0, loading: 0, idle: 10, total: 10 },
      { label: "12-23", busy: 0, loading: 0, idle: 0, total: 42 },
      { label: "12-24", busy: 3, loading: 1, idle: 0, total: 4 },
    ]);
  });

  test("split across local midnight and combine sessions on the same day", () => {
    const midnight = new Date(2026, 11, 24).getTime();
    const first = { ...session, startMs: midnight - hour, endMs: midnight + hour, spent: 8,
      use: { busyS: 3600, loadingS: 1800, idleS: 1800 } };
    const summary = historyWindowSummary({ v: 1, sinceMs: first.startMs, sessions: [first, session] }, now);
    expect(summary.headline).toBe("12-23 起共 18.00 CU，闲置占 25%");
    expect(summary.chartRows).toEqual([
      { label: "12-23", busy: 2, loading: 1, idle: 1, total: 4 },
      { label: "12-24", busy: 2, loading: 1, idle: 1, total: 14 },
    ]);
  });

  test("R2-M5/M6: keeps all 8 calendar days inside a rolling 168h window and dedupes archived live session", () => {
    const start0 = now - 7 * day;
    const sessions: HistorySession[] = Array.from({ length: 8 }, (_, i) => ({
      ...session,
      startMs: start0 + i * day - (i === 7 ? hour : 0),
      endMs: start0 + i * day + (i === 7 ? 0 : hour),
      spent: 5,
      use: { busyS: 1800, loadingS: 0, idleS: 1800 },
    }));
    const book = { v: 1, sinceMs: start0 - day, sessions };
    // Live session with matching startMs is deduplicated against history.json
    const liveDup = { startMs: sessions[7]!.startMs, spent: 5, exact: true, use: { busyS: 1800, loadingS: 0, idleS: 1800 } };
    const summary = historyWindowSummary(book, now, liveDup);
    expect(summary.chartRows.length).toBe(8);
    expect(Number(summary.chartRows.reduce((acc, r) => acc + r.total, 0).toFixed(4))).toBe(Number(summary.totalCU.toFixed(4)));
    expect(Number(summary.totalCU.toFixed(4))).toBe(40);
  });
});

const tray: TrayInput = {
  version: "1.0.0-nsh.1", accountKnown: true, loggedIn: true, active: 1, balance: 2795.7, rate: 10.05,
  wakeGpu: "", wakeGrab: false, grabTries: 0, grabStopping: false,
  kept: { ...emptyChoice(), mode: "idle", minutes: 30 }, reporting: true, serverIdleMin: 30,
  idleRemainingSec: 1560, connected: true, releasing: false, unconfirmed: false, unpriced: false, keepPending: false, warm: false, nowMs: now,
};

describe("tray", () => {
  test("the tooltip and disabled line agree through account, wake and billing states", () => {
    const cases: [Partial<TrayInput>, string][] = [
      [{ accountKnown: false, loggedIn: false }, "正在查询账号…"],
      [{ releasing: true, unconfirmed: true }, "正在释放实例…"],
      [{ unconfirmed: true }, "计费待确认 · 请刷新账号"],
      [{ unpriced: true, rate: 0, reporting: false }, "计费中 · 速率读取中 · 闲置 30 分钟自动释放"],
      [{ rate: 0 }, "未计费 · 闲置 26 分钟后释放"],
      [{ keepPending: true }, "计费中 10.05 CU/h · 释放设置待同步"],
      [{ loggedIn: false }, "未绑定 Google 账号"],
      [{ active: 0 }, "不在计费 · 余额 2,795.70 CU"],
      [{ wakeGpu: "G4" }, "正在唤醒 G4"],
      [{ wakeGpu: "G4", wakeGrab: true, grabTries: 3 }, "正在抢 G4"],
      [{}, "计费中 10.05 CU/h · 闲置 26 分钟后释放"],
      [{ reporting: false }, "计费中 10.05 CU/h · 闲置 30 分钟自动释放"],
      [{ kept: { ...tray.kept, mode: "hold" } }, "计费中 10.05 CU/h · 一直留着"],
      [{ kept: { ...tray.kept, mode: "until", untilMs: new Date(2026, 11, 24, 23, 30).getTime() } },
        "计费中 10.05 CU/h · 留到 23:30"],
    ];
    for (const [change, line] of cases) {
      const input = { ...tray, ...change };
      expect(trayStatusLine(input)).toBe(line);
      expect(trayTooltip(input)).toBe("Colab-yoga 1.0.0-nsh.1 · " + line);
    }
  });

  test("the same safe choices apply to the next machine, hold never checks an idle item", () => {
    expect(trayKeepSubmenuItems({ ...tray, active: 0 })).toEqual([
      { label: "闲置 15 分钟", minutes: 15, checked: false },
      { label: "闲置 30 分钟", minutes: 30, checked: true },
      { label: "闲置 60 分钟", minutes: 60, checked: false },
      { label: "更多…", minutes: null, checked: false },
    ]);
    expect(trayKeepSubmenuItems({ ...tray, kept: { ...tray.kept, mode: "hold" } }).some((i) => i.checked)).toBe(false);
  });

  test("only visible changes rebuild the tray, including checkmarks and enabled actions", () => {
    const signature = traySignature(tray);
    expect(traySignature({ ...tray, nowMs: now + 59000, idleRemainingSec: 1501, balance: 2790 })).toBe(signature);
    expect(traySignature({ ...tray, idleRemainingSec: 1500 })).not.toBe(signature);
    expect(traySignature({ ...tray, kept: { ...tray.kept, minutes: 60 } })).not.toBe(signature);
    expect(traySignature({ ...tray, connected: false })).not.toBe(signature);
    expect(traySignature({ ...tray, warm: true })).not.toBe(signature);
    const untilInput: TrayInput = { ...tray, hasMachine: false, kept: { ...tray.kept, mode: "until", untilMs: now + hour } };
    expect(traySignature({ ...untilInput, hasMachine: true })).not.toBe(traySignature(untilInput));
  });
});
