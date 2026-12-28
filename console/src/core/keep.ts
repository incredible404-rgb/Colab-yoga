// Per-machine keep choices and the messages shown while acquiring a GPU.
import { parseCU } from "./credits";
import { clockTime, hms, mmss } from "./format";
import { isRecord, type Json, num, record, str } from "./json";

export type KeepMode = "idle" | "until" | "hold";
export const DEFAULT_CAP = "150";
export const KEEPER_REV = 3;
export const IDLE_KEEP_CHOICES = [15, 30, 60] as const;
export const GPU_SPECS = { G4: "96 GB", H100: "80 GB", A100: "40 / 80 GB", L4: "24 GB", T4: "16 GB" } as const;

export interface KeepChoice {
  mode: KeepMode | "";
  minutes: number;
  untilMs: number;
  cap: number;
  before: number;
  setAtMs: number;
}

export interface KeepBook {
  machines: Record<string, KeepChoice>;
  next: KeepChoice;
}

export interface Reminder {
  id: number;
  atMs: number;
  endpoint: string;
  kind: string;
  title: string;
  body: string;
}

export function emptyChoice(): KeepChoice {
  return { mode: "", minutes: 0, untilMs: 0, cap: 0, before: 0, setAtMs: 0 };
}

export function emptyKeepBook(): KeepBook {
  return { machines: {}, next: emptyChoice() };
}

export function isChoiceKnown(c: KeepChoice): boolean {
  return c.mode !== "";
}

// keep.json and reminders.json are read at whole-second precision by the Go console.
const secondsMs = (seconds: number) => Math.trunc(seconds) * 1000;

export function parseChoice(m: Json | null): KeepChoice {
  if (!m) return emptyChoice();
  const mode = str(m, "mode");
  const minutes = Math.trunc(num(m, "minutes"));
  const untilMs = secondsMs(Math.max(0, num(m, "until")));
  if ((mode === "idle" && minutes > 0) || (mode === "until" && untilMs > 0) || mode === "hold") {
    return { mode, minutes, untilMs, cap: num(m, "cap_cu"), before: num(m, "spent_before"), setAtMs: secondsMs(Math.max(0, num(m, "set_at"))) };
  }
  return emptyChoice();
}

export function parseKeepBook(m: Json): KeepBook {
  const machines: [string, KeepChoice][] = [];
  for (const [endpoint, raw] of Object.entries(record(m, "machines") ?? {})) {
    if (!isRecord(raw)) continue;
    const choice = parseChoice(raw);
    if (isChoiceKnown(choice)) machines.push([endpoint, choice]);
  }
  return { machines: Object.fromEntries(machines), next: parseChoice(record(m, "next")) };
}

export function parseReminders(m: Json): Reminder[] {
  if (!Array.isArray(m.items)) return [];
  const text = (v: unknown) => typeof v === "string" ? v : "";
  return m.items.filter(isRecord).map((r) => ({
    id: num(r, "id"), atMs: secondsMs(num(r, "at")),
    endpoint: text(r.endpoint), kind: text(r.kind), title: text(r.title), body: text(r.body),
  }));
}

export function dayTime(targetMs: number, nowMs: number): string {
  const sinceMidnight = targetMs - new Date(nowMs).setHours(0, 0, 0, 0);
  const day = 24 * 3600 * 1000;
  if (sinceMidnight === day) return "今晚 24:00";
  const time = clockTime(targetMs);
  if (sinceMidnight < day) return "今天 " + time;
  if (sinceMidnight < 2 * day) return "明天 " + time;
  const d = new Date(targetMs);
  return `${d.getMonth() + 1} 月 ${d.getDate()} 日 ${time}`;
}

export function nextClock(text: string, nowMs: number): number | null {
  const match = /^([+-]?\d+)(?:[:：]([+-]?\d+)?)?$/.exec(text.trim());
  if (!match) return null;
  const hour = Number(match[1]), minute = Number(match[2] ?? 0);
  if (hour < 0 || hour > 24 || minute < 0 || minute > 59 || (hour === 24 && minute !== 0)) return null;
  const now = new Date(nowMs);
  const at = (offset: number) =>
    new Date(now.getFullYear(), now.getMonth(), now.getDate() + offset, hour, minute).getTime();
  const today = at(0);
  return today > nowMs + 120_000 ? today : at(1);
}

// Like %.0f, round exact ties to the even integer.
function wholeCU(n: number): string {
  return String(n % 2 === 0.5 ? Math.floor(n) : Math.round(n));
}

/** Said after a choice that is written down here and not there yet; the keeper retries. */
export const KEEP_PENDING = " · 待同步，云端可能仍按原设置释放";

const HOLD = "一直留着，直到你释放";

export function keepText(c: KeepChoice, nowMs: number): string {
  switch (c.mode) {
    case "until": return `留到${dayTime(c.untilMs, nowMs)}，到点自动释放`;
    case "hold": return c.cap > 0 ? `${HOLD}；再花满 ${wholeCU(c.cap)} CU 时提醒` : HOLD;
    default: return `闲置 ${c.minutes} 分钟自动释放`;
  }
}

export function keepLine(opts: {
  machine: string;
  /** The machine has not taken the choice yet: its countdown belongs to the last one. */
  pending?: boolean;
  choice: KeepChoice;
  nowMs: number;
  reporting: boolean;
  serverIdleMin: number;
  idleRemainingSec: number;
  ledgerLive: boolean;
  ledgerSpent: number;
}): { text: string; progress: number; tone: "calm" | "warning" | "destructive" } {
  const { choice: c, nowMs } = opts;
  const line = (text: string, progress = -1) => {
    // The dashboard colors the displayed gauge, which advances in 1/200 steps.
    const shown = Math.ceil(200 * progress) / 200;
    const warn = c.mode === "hold" && shown >= 1;
    const danger = c.mode !== "hold" && progress >= 0 && shown < 0.2;
    return { text, progress, tone: warn ? "warning" : danger ? "destructive" : "calm" } as const;
  };
  if (!opts.machine) return line("唤醒后：" + keepText(c, nowMs));
  if (opts.pending) return line(keepText(c, nowMs) + KEEP_PENDING);
  if (c.mode === "until") {
    const left = Math.max(0, c.untilMs - nowMs);
    const whole = Math.max(1000, c.untilMs - c.setAtMs);
    return line(`留到${dayTime(c.untilMs, nowMs)}，还有 ${hms(left / 1000)}`, Math.min(1, left / whole));
  }
  if (c.mode === "hold") {
    if (c.cap > 0 && opts.ledgerLive) {
      const used = Math.max(0, opts.ledgerSpent - c.before);
      return line(`${HOLD} · 提醒线 ${wholeCU(used)} / ${wholeCU(c.cap)} CU`, Math.min(1, used / c.cap));
    }
    return line(HOLD + "，用完记得点「释放」");
  }
  if (!opts.reporting || opts.serverIdleMin <= 0) return line(keepText(c, nowMs));
  const left = Math.max(0, opts.idleRemainingSec);
  const minutes = Math.floor(left / 60), seconds = String(Math.floor(left % 60)).padStart(2, "0");
  return line(`闲置 ${minutes} 分 ${seconds} 秒后自动释放（有对话就重新计时）`, left / (opts.serverIdleMin * 60));
}

/** What the server counts by under a choice: 0 is never. */
export const vmMinutes = (c: KeepChoice): number => (c.mode === "idle" ? c.minutes : 0);

export function parseCapText(text: string): { ok: boolean; value: number } {
  const s = text.trim();
  if (!s) return { ok: true, value: 0 };
  const value = parseCU(s);
  return { ok: value > 0 && value <= 100_000, value };
}

export const GRAB_TURN_MS = 30_000;
export const GRAB_EMPTY_MS = 450;
export const GRAB_WON_MS = 1300;
export const GRAB_HINT = "抢到就自动部署并开始计费。关窗口或重启管理台会继续抢，退出时可选停止。最多抢 6 小时。";

export function grabProgress(runMs: number): number {
  const t = runMs / GRAB_TURN_MS;
  if (t <= 0) return 0;
  return t <= 1 ? 0.9 * t : 0.9 + 0.08 * (1 - Math.exp(-2 * (t - 1)));
}

export function grabLine(opts: { stopping: boolean; tries: number; reason: string; nextAtMs: number; nowMs: number }): string {
  if (opts.stopping) return "正在停止：等 Colab 回完这一次申请，最多 45 秒。";
  if (opts.tries === 0) return "正在向 Colab 申请。没有空闲机器时，它约半分钟才回话。";
  const wait = opts.nextAtMs - opts.nowMs;
  const next = wait > 3000 ? `${mmss(Math.ceil(wait / 1000))} 后再申请。` : "已接着申请。";
  return `第 ${opts.tries} 次没抢到：${opts.reason}。${next}`;
}
