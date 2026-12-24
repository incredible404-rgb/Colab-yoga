import { describe, expect, test } from "nsh/test";
import {
  CREDIT_LIFE_MS, type CreditLot, creditPace, creditSummary, daysTo, initialArrivals,
  lotLoose, lotUnseen, lotWait, lotWhen, parseCredits, readArrivals,
} from "../src/core/credits";
import {
  dayTime, DEFAULT_CAP, emptyChoice, emptyKeepBook, GPU_SPECS, GRAB_EMPTY_MS, GRAB_HINT, GRAB_TURN_MS,
  GRAB_WON_MS, grabLine, grabProgress, IDLE_KEEP_CHOICES, isChoiceKnown, KEEPER_REV, keepLine, keepText,
  nextClock, parseCapText, parseChoice, parseKeepBook, parseReminders,
} from "../src/core/keep";

const day = 86_400_000;
const now = new Date(2026, 2, 1, 12).getTime();
function lot(days: number, left: number): CreditLot {
  const expiresMs = now + days * day;
  const afterMs = expiresMs - 90 * day;
  return { left, amount: left, afterMs, seenMs: afterMs, expiresMs };
}

describe("credit lots", () => {
  test("auth_status preserves order, missing bounds and fractional seconds", () => {
    expect(parseCredits({})).toEqual([]);
    expect(parseCredits({ credits: [
      { amount: 100, left: 60, after: 0, seen: 1700000000, expires: 1707776000 },
      null, "bad", { amount: 500, left: 500, after: 1700000000.5, seen: 1700000060, expires: 1707776000 },
    ] })).toEqual([
      { amount: 100, left: 60, afterMs: 0, seenMs: 1700000000000, expiresMs: 1707776000000 },
      { amount: 500, left: 500, afterMs: 1700000000500, seenMs: 1700000060000, expiresMs: 1707776000000 },
    ]);
  });

  test("local midnights, exact dates and bounds", () => {
    expect(daysTo(new Date(2026, 2, 9).getTime(), new Date(2026, 2, 7, 23, 59).getTime())).toBe(2);
    expect(daysTo(new Date(2025, 11, 31, 23).getTime(), now)).toBe(-60);
    const exact = lot(0, 5);
    const loose = { ...exact, seenMs: exact.afterMs + day + 1 };
    const unknown = { ...exact, afterMs: 0 };
    expect(lotUnseen(unknown)).toBe(true);
    expect(lotLoose(unknown)).toBe(false);
    expect(lotLoose({ ...exact, seenMs: exact.afterMs + day })).toBe(false);
    expect(lotWhen(exact)).toBe("3 月 1 日");
    expect(lotWhen(loose)).toBe("最早 3 月 1 日");
    expect(lotWhen(unknown)).toBe("最晚 3 月 1 日");
    expect(lotWait(unknown, now)).toBe("没看到哪天到账，可能更早");
    expect(lotWait(loose, now)).toBe("随时可能到期");
    expect(lotWait(loose, now + day)).toBe("随时可能到期");
    expect(lotWait(exact, now + day)).toBe("应该已到期");
    expect(lotWait(exact, now)).toBe("今天");
    expect(lotWait(exact, now - day)).toBe("还有 1 天");
  });

  test("the tightest cumulative expiry sets the pace, with a one-day floor", () => {
    expect(creditPace([], now)).toBe(0);
    expect(creditPace([lot(30, 60), lot(50, 440)], now)).toBe(10);
    expect(creditPace([lot(10, 400), lot(80, 400)], now)).toBe(40);
    expect(creditPace([lot(-1, 5), lot(10, 45)], now)).toBe(5);
    expect(creditPace([lot(0.25, 20)], now)).toBe(20);
    expect(creditPace([lot(1.5, 30)], now)).toBe(20);
    expect(creditPace([lot(-1, 5), lot(0, 5)], now)).toBe(0);
  });

  test("only the daily target rounds up, and 24 hours is feasible", () => {
    expect(creditSummary([], now, 10)).toEqual({ first: "", pace: "", soon: false, hasUnseen: false });
    expect(creditSummary([lot(30, 60), lot(50, 500), lot(80, 500)], now, 10)).toEqual({
      first: "最先到期 60.00 CU · 3 月 31 日（还有 30 天）",
      pace: "想在到期前全部用完，平均每天要用 14 CU，按当前速率 1.3 小时", soon: false, hasUnseen: false,
    });
    const lots = [lot(14, 336)];
    expect(creditSummary(lots, now, 0).soon).toBe(true);
    expect(creditSummary([lot(15, 336)], now, 0).soon).toBe(false);
    expect(creditSummary(lots, now, 0).pace).toBe("想在到期前全部用完，平均每天要用 24 CU");
    expect(creditSummary(lots, now, 1).pace).toBe("想在到期前全部用完，平均每天要用 24 CU，按当前速率 24.0 小时");
    expect(creditSummary(lots, now, 0.9).pace).toBe("想在到期前全部用完，平均每天要用 24 CU，按当前速率全天开着也用不完");
    expect(creditSummary([lot(-1, 5)], now, 1).pace).toBe("");
    expect(creditSummary([lot(1, 12.5)], now, 10).pace).toBe("想在到期前全部用完，平均每天要用 13 CU，按当前速率 1.2 小时");
    expect(creditSummary([lot(1, 1000.125)], now, 0).first).toBe("最先到期 1,000.12 CU · 3 月 2 日（还有 1 天）");
  });

  test("an unseen arrival anywhere replaces the pace with a warning", () => {
    const unknown = { ...lot(2, 1500), afterMs: 0 };
    expect(creditSummary([unknown], now, 15)).toEqual({
      first: "有 1,500.00 CU 不知道哪天到账，最晚 3 月 3 日到期",
      pace: "可能更早到期。在「每一批」里补上到账日才能算准", soon: true, hasUnseen: true,
    });
    expect(creditSummary([lot(1, 60), unknown], now, 15)).toEqual({
      first: "最先到期 60.00 CU · 3 月 2 日（还有 1 天）",
      pace: "另有 1,500.00 CU 不知道哪天到账，可能更早到期。在「每一批」里补上才能算准", soon: true, hasUnseen: true,
    });
  });
});

describe("arrivals", () => {
  const exactMs = new Date(2026, 1, 19, 12, 7, 13).getTime();
  const known = { ...lot(80, 490), afterMs: exactMs, amount: 500.126 };
  const unknown = { ...lot(80, 1500), afterMs: 0 };
  const blank = { day: "", cu: "" };
  const row = { day: "2026-02-19", was: "2026-02-19", exactMs, cu: "500.13" };

  test("prefill original amounts and append at most one empty row", () => {
    expect(initialArrivals([])).toEqual([blank]);
    expect(initialArrivals([known])).toEqual([row]);
    expect(initialArrivals([unknown, known, unknown])).toEqual([row, blank]);
    expect(initialArrivals([unknown])).toEqual([blank]);
  });

  test("only an unchanged day keeps its exact local time", () => {
    expect(readArrivals([
      blank, { ...row, day: " 2026-02-19 ", cu: "500.00" }, { ...row, day: "2026/2/19" },
      { day: "2026.1.5", cu: " 2,000.50 " }, { day: "2026-3-1", cu: "1e-7" },
    ], now)).toEqual({
      lots: ["--lot=2026-02-19T12:07:13=500", "--lot=2026-02-19T00:00:00=500.13",
        "--lot=2026-01-05T00:00:00=2000.5", "--lot=2026-03-01T00:00:00=0.0000001"], error: "",
    });
  });

  test("the first error rejects the whole form, including the exact expiration instant", () => {
    expect(readArrivals([blank], now)).toEqual({ lots: [], error: "至少写一次到账" });
    for (const bad of ["昨天", "", "2026-02-29", "2026-1-32", "26-01-01", "2026-02-01T10:00"]) {
      expect(readArrivals([row, { day: bad, cu: "5" }], now)).toEqual({ lots: [], error: "到账日写成 2026-01-31 这样" });
    }
    for (const cu of ["", "0", "-5", "NaN", "Infinity", "1e309", "5CU", "0x10"]) {
      expect(readArrivals([{ day: "2026-03-02", cu }], now).error).toBe("CU 要写大于 0 的数");
    }
    expect(readArrivals([{ day: "2026-03-02", cu: "5" }], now).error).toBe("到账日不能晚于今天");
    expect(CREDIT_LIFE_MS).toBe(7_776_000_000);
    expect(readArrivals([row], exactMs + CREDIT_LIFE_MS - 1).error).toBe("");
    expect(readArrivals([row], exactMs + CREDIT_LIFE_MS).error).toBe("90 天以前到账的已经过期，不用写");
  });
});

describe("keep choices", () => {
  test("bridge values, valid modes and the next machine", () => {
    expect([DEFAULT_CAP, KEEPER_REV, IDLE_KEEP_CHOICES]).toEqual(["150", 3, [15, 30, 60]]);
    expect(GPU_SPECS).toEqual({ G4: "96 GB", H100: "80 GB", A100: "40 / 80 GB", L4: "24 GB", T4: "16 GB" });
    expect(parseKeepBook({})).toEqual(emptyKeepBook());
    expect(isChoiceKnown(emptyChoice())).toBe(false);
    const book = parseKeepBook({
      machines: {
        a: { mode: "hold", cap_cu: 150, spent_before: 13.9, set_at: 1797900000.5 },
        b: { mode: "until", until: 1797910000 }, c: { mode: "hold", cap_cu: null },
        d: { mode: "idle" }, e: { mode: "x" }, f: { mode: "until", until: -1 },
      }, next: { mode: "idle", minutes: 60 },
    });
    expect(Object.keys(book.machines)).toEqual(["a", "b", "c"]);
    expect(book.machines.a).toEqual({ mode: "hold", minutes: 0, untilMs: 0, cap: 150, before: 13.9, setAtMs: 1797900000000 });
    expect(book.machines.b!.untilMs).toBe(1797910000000);
    expect(isChoiceKnown(book.machines.c!)).toBe(true);
    expect(book.machines.c!.cap).toBe(0);
    expect(book.next).toEqual({ ...emptyChoice(), mode: "idle", minutes: 60 });
    expect(parseChoice({ mode: "idle", minutes: "30" })).toEqual(emptyChoice());
  });

  test("reminders retain their IDs, content and endpoint", () => {
    expect(parseReminders({})).toEqual([]);
    expect(parseReminders({ items: [{ id: 7, at: 1797900000, endpoint: "a", kind: "cap", title: "已超过你设的提醒线", body: "已花 163 CU" }] }))
      .toEqual([{ id: 7, atMs: 1797900000000, endpoint: "a", kind: "cap", title: "已超过你设的提醒线", body: "已花 163 CU" }]);
  });

  test("local clock accepts fullwidth colons and requires more than two minutes of notice", () => {
    const at = (d: number, h: number, m = 0) => new Date(2026, 11, d, h, m).getTime();
    const late = at(21, 23, 30);
    for (const [s, expected] of Object.entries({
      "9": at(22, 9), "9:05": at(22, 9, 5), " 23：45 ": at(21, 23, 45), "23:31": at(22, 23, 31),
      "23:32": at(22, 23, 32), "23:33": at(21, 23, 33), "24:00": at(22, 0), "0": at(22, 0), "9:": at(22, 9),
    })) expect(nextClock(s, late)).toBe(expected);
    for (const s of ["", "25", "9:60", "24:30", "x", "-1", "9:5x", "9:5:0", "9: 5", "9.5"]) expect(nextClock(s, late)).toBe(null);
    expect(dayTime(at(21, 23, 50), late)).toBe("今天 23:50");
    expect(dayTime(at(22, 0), late)).toBe("今晚 24:00");
    expect(dayTime(at(22, 9), late)).toBe("明天 09:00");
    expect(dayTime(at(24, 9), late)).toBe("12 月 24 日 09:00");
  });

  test("a blank reminder is allowed, a number must be within the cap", () => {
    expect(parseCapText(" ")).toEqual({ ok: true, value: 0 });
    expect(parseCapText(" 150.5 ")).toEqual({ ok: true, value: 150.5 });
    expect(parseCapText("1e5")).toEqual({ ok: true, value: 100000 });
    expect(parseCapText("1_000")).toEqual({ ok: true, value: 1000 });
    expect(parseCapText("0x1.8p2")).toEqual({ ok: true, value: 6 });
    for (const s of ["0", "-1", "100000.01", "NaN", "Infinity", "12CU", "1,000"]) expect(parseCapText(s).ok).toBe(false);
  });
});

describe("dashboard keep line", () => {
  const idle = parseChoice({ mode: "idle", minutes: 30 });
  const hold = parseChoice({ mode: "hold", cap_cu: 150, spent_before: 10 });
  const until = parseChoice({ mode: "until", until: now / 1000 + 3600, set_at: now / 1000 - 3600 });
  const opts = {
    machine: "gpu-a", choice: idle, nowMs: now, reporting: true, serverIdleMin: 15,
    idleRemainingSec: 125.5, ledgerLive: true, ledgerSpent: 85,
  };

  test("the next machine and an unreported idle timeout have no gauge", () => {
    expect(keepLine({ ...opts, machine: "", choice: hold })).toEqual({
      text: "下一台：一直留着，直到你释放；再花满 150 CU 时提醒", progress: -1, tone: "clay",
    });
    expect(keepLine({ ...opts, reporting: false })).toEqual({ text: "闲置 30 分钟自动释放", progress: -1, tone: "clay" });
    expect(keepLine({ ...opts, serverIdleMin: 0 }).progress).toBe(-1);
  });

  test("idle uses server seconds and the displayed 1/200 steps for color", () => {
    expect(keepLine(opts)).toEqual({
      text: "闲置 2 分 05 秒后自动释放（网页 / Magpie / MCP 的对话都算在用）", progress: 125.5 / 900, tone: "destructive",
    });
    expect(keepLine({ ...opts, idleRemainingSec: 179 }).tone).toBe("clay");
    expect(keepLine({ ...opts, idleRemainingSec: 175.5 }).tone).toBe("destructive");
  });

  test("until counts down from set_at and stops at zero", () => {
    expect(keepText(until, now)).toBe("留到今天 13:00，到点自动释放");
    expect(keepLine({ ...opts, choice: until })).toEqual({ text: "留到今天 13:00，还有 01:00:00", progress: 0.5, tone: "clay" });
    expect(keepLine({ ...opts, choice: until, nowMs: until.untilMs + 1 })).toEqual({
      text: "留到今天 13:00，还有 00:00:00", progress: 0, tone: "destructive",
    });
  });

  test("hold counts only live spend after the choice, warning when the gauge fills", () => {
    expect(keepText({ ...hold, cap: 0 }, now)).toBe("一直留着，直到你释放");
    expect(keepText({ ...hold, cap: 150.5 }, now)).toBe("一直留着，直到你释放；再花满 150 CU 时提醒");
    expect(keepLine({ ...opts, choice: hold, ledgerLive: false })).toEqual({
      text: "一直留着，直到你释放，用完记得点「释放」", progress: -1, tone: "clay",
    });
    expect(keepLine({ ...opts, choice: { ...hold, cap: 0 } }).progress).toBe(-1);
    expect(keepLine({ ...opts, choice: hold })).toEqual({ text: "一直留着，直到你释放 · 提醒线 75 / 150 CU", progress: 0.5, tone: "clay" });
    expect(keepLine({ ...opts, choice: hold, ledgerSpent: 5 }).progress).toBe(0);
    expect(keepLine({ ...opts, choice: hold, ledgerSpent: 159.5 }).tone).toBe("warning");
    expect(keepLine({ ...opts, choice: hold, ledgerSpent: 173 })).toEqual({
      text: "一直留着，直到你释放 · 提醒线 163 / 150 CU", progress: 1, tone: "warning",
    });
  });
});

describe("grabbing", () => {
  test("a request reaches nine tenths in thirty seconds and never fills the ring", () => {
    expect([GRAB_TURN_MS, GRAB_EMPTY_MS, GRAB_WON_MS]).toEqual([30000, 450, 1300]);
    expect(grabProgress(-1000)).toBe(0);
    expect(grabProgress(0)).toBe(0);
    expect(grabProgress(15000)).toBe(0.45);
    expect(grabProgress(30000)).toBe(0.9);
    expect(grabProgress(45000).toFixed(5)).toBe("0.95057");
    expect(grabProgress(300000).toFixed(5)).toBe("0.98000");
  });

  test("stopping wins, and only waits over three seconds get a countdown", () => {
    const run = { stopping: false, tries: 0, reason: "没有空闲机器", nextAtMs: now + 3000, nowMs: now };
    expect(GRAB_HINT).toBe("抢到就自动部署并开始计费。可以关掉窗口，托盘里会继续抢；退出程序就停。最多抢 6 小时。");
    expect(grabLine({ ...run, stopping: true })).toBe("正在停止：等 Colab 回完这一次申请，最多 45 秒。");
    expect(grabLine(run)).toBe("正在向 Colab 申请。没有空闲机器时，它约半分钟才回话。");
    expect(grabLine({ ...run, tries: 2 })).toBe("第 2 次没抢到：没有空闲机器。已接着申请。");
    expect(grabLine({ ...run, tries: 3, nextAtMs: now + 61001 })).toBe("第 3 次没抢到：没有空闲机器。01:02 后再申请。");
  });
});
