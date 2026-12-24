import { clockTime } from "./format";
import { isRecord, num, parseObject, str, tristate } from "./json";

export interface UseBreakdown {
  busyS: number;
  loadingS: number;
  idleS: number;
}

export const USE_MIN_SECONDS = 300;
export const USE_TOOLTIP = "每 5 秒看一次在做什么，再按时长分摊账本实扣。Colab 推理和闲置扣得一样多。";

export function parseUseBreakdown(raw: unknown): UseBreakdown | null {
  if (!isRecord(raw)) return null;
  const seconds = (key: string) => Math.max(0, Math.trunc(num(raw, key, NaN)));
  const busyS = seconds("busy_s"), loadingS = seconds("loading_s"), idleS = seconds("idle_s");
  return Number.isFinite(busyS + loadingS + idleS) ? { busyS, loadingS, idleS } : null;
}

const totalSeconds = (use: UseBreakdown) => use.busyS + use.loadingS + use.idleS;

export function formatUseBreakdown(use: UseBreakdown | null, spentCU: number, billingLive: boolean) {
  if (!use) return null;
  const seconds = totalSeconds(use);
  if (seconds < USE_MIN_SECONDS) return null;
  const busyShare = use.busyS / seconds, loadingShare = use.loadingS / seconds, idleShare = use.idleS / seconds;
  const idlePct = Math.round(idleShare * 100);
  let text: string;
  if (billingLive && spentCU > 0) {
    // Allocate whole hundredths so two rounded-up parts can't leave a negative remainder.
    const cents = Math.round(Number(spentCU.toFixed(2)) * 100);
    const busy = Math.round(cents * busyShare);
    const loading = Math.min(cents - busy, Math.round(cents * loadingShare));
    const cu = (n: number) => (n / 100).toFixed(2);
    text = `推理 ${cu(busy)} CU · 准备和加载 ${cu(loading)} CU · 闲置 ${cu(cents - busy - loading)} CU（${idlePct}%）`;
  } else {
    const busyPct = Math.min(100 - idlePct, Math.round(busyShare * 100));
    text = `推理 ${busyPct}% · 准备和加载 ${100 - busyPct - idlePct}% · 闲置 ${idlePct}%`;
  }
  return { text, busyShare, loadingShare, idleShare, idlePct };
}

export type HistoryWhy = "idle_release" | "until_release" | "released" | "no_assignment" | "";

const reasons: Record<HistoryWhy, string> = {
  idle_release: "闲置到点，自动释放",
  until_release: "到了定好的时间，自动释放",
  released: "手动释放",
  no_assignment: "被 Colab 收回，或在别处释放",
  "": "没记到结束原因",
};

export function whyText(why: string): string {
  return Object.hasOwn(reasons, why) ? reasons[why as HistoryWhy] : reasons[""];
}

export interface LiveSessionInput {
  startMs: number;
  spent: number;
  exact: boolean;
  use: UseBreakdown | null;
}

export interface HistorySession extends LiveSessionInput {
  endMs: number;
  gpu: string;
  why: string;
}

export interface HistoryBook {
  v: number;
  sinceMs: number;
  sessions: HistorySession[];
}

export function emptyHistoryBook(): HistoryBook {
  return { v: 1, sinceMs: 0, sessions: [] };
}

export function parseHistoryBook(text: string): { book: HistoryBook; error: string } {
  if (!text.trim()) return { book: emptyHistoryBook(), error: "" };
  try {
    const m = parseObject(text);
    const sinceMs = num(m, "since", -1) * 1000;
    if (m.v !== 1 || sinceMs < 0 || !Array.isArray(m.sessions)) throw new Error("invalid history.json header");
    const sessions = m.sessions.map((row: unknown, index): HistorySession => {
      const invalid = () => new Error(`invalid history.json sessions[${index}]`);
      if (!isRecord(row)) throw invalid();
      const startMs = num(row, "start", -1) * 1000, endMs = num(row, "end", -1) * 1000;
      const spent = num(row, "spent", -1), exact = tristate(row, "exact");
      if (startMs < 0 || endMs < startMs || spent < 0 || exact === null) throw invalid();
      return { startMs, endMs, gpu: str(row, "gpu"), spent, exact, why: str(row, "why"), use: parseUseBreakdown(row.use) };
    });
    return { book: { v: m.v, sinceMs, sessions }, error: "" };
  } catch (e) {
    return { book: emptyHistoryBook(), error: String(e) };
  }
}

export function formatDurationZh(sec: number): string {
  const minutes = Math.floor(sec / 60);
  if (minutes < 1) return "不到 1 分钟";
  if (minutes < 60) return `${minutes} 分钟`;
  const hours = Math.floor(minutes / 60);
  return minutes % 60 ? `${hours} 小时 ${minutes % 60} 分` : `${hours} 小时`;
}

export function formatMonthDay(ms: number): string {
  const d = new Date(ms);
  return `${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}`;
}

export function formatMonthDayTime(ms: number): string {
  return `${formatMonthDay(ms)} ${clockTime(ms)}`;
}

export function recentSessions(book: HistoryBook, limit = 10): HistorySession[] {
  return book.sessions.slice().sort((a, b) => b.startMs - a.startMs).slice(0, Math.max(0, limit));
}

export function lastSessionLine(book: HistoryBook): string {
  const s = recentSessions(book, 1)[0];
  if (!s) return "";
  const duration = formatDurationZh((s.endMs - s.startMs) / 1000);
  return `上次 ${formatMonthDayTime(s.startMs)}，运行 ${duration}，用了 ${s.exact ? "" : "≥ "}${s.spent.toFixed(2)} CU。${whyText(s.why)}。`;
}

interface ChartRow {
  label: string;
  busy: number;
  loading: number;
  idle: number;
  total: number;
}

export function historyWindowSummary(book: HistoryBook, nowMs: number, live?: LiveSessionInput | null) {
  const from = nowMs - 7 * 86_400_000;
  const fullWeek = book.sinceMs > 0 && book.sinceMs <= from;
  const days = new Map<number, ChartRow>();
  let totalCU = 0, sampled = 0, idle = 0;

  function add(s: LiveSessionInput, endMs: number) {
    const start = Math.max(from, s.startMs), end = Math.min(nowMs, endMs);
    const duration = endMs - s.startMs;
    // A single timestamp can already carry a deduction. Count it once on its own day.
    if (end < start || (end === start && duration > 0)) return;
    const fraction = duration === 0 ? 1 : (end - start) / duration;
    totalCU += s.spent * fraction;
    const seconds = s.use ? totalSeconds(s.use) : 0;
    sampled += seconds * fraction;
    idle += (s.use?.idleS ?? 0) * fraction;

    // Split at local midnight, including on 23- and 25-hour days.
    let t = start;
    do {
      const day = new Date(t).setHours(0, 0, 0, 0);
      const next = Math.min(end, new Date(t).setHours(24, 0, 0, 0));
      const row = days.get(day) ?? { label: formatMonthDay(day), busy: 0, loading: 0, idle: 0, total: 0 };
      const cu = duration === 0 ? s.spent : s.spent * ((next - t) / duration);
      row.total += cu;
      // Older servers report spend but give no basis for assigning it to any segment.
      if (s.use && seconds > 0) {
        row.busy += cu * s.use.busyS / seconds;
        row.loading += cu * s.use.loadingS / seconds;
        row.idle += cu * s.use.idleS / seconds;
      }
      days.set(day, row);
      t = next;
    } while (t < end);
  }

  for (const s of book.sessions) add(s, s.endMs);
  if (live && !book.sessions.some((s) => Math.abs(s.startMs - live.startMs) < 5_000)) add(live, nowMs);
  const avgDaily = fullWeek ? totalCU / 7 : null;
  const idlePct = sampled > 0 ? Math.round(idle / sampled * 100) : null;
  const since = book.sinceMs || book.sessions[0]?.startMs || live?.startMs || nowMs;
  let headline = avgDaily === null
    ? `${formatMonthDay(since)} 起共 ${totalCU.toFixed(2)} CU`
    : `近 7 天 ${totalCU.toFixed(2)} CU，平均每天 ${avgDaily.toFixed(2)} CU`;
  if (idlePct !== null) headline += `，闲置占 ${idlePct}%`;
  const chartRows = [...days.keys()].sort((a, b) => a - b).map((day) => days.get(day)!);
  return { headline, fullWeek, avgDaily, totalCU, idlePct, chartRows };
}
