// The bridge reports the soonest expiry first. A missing lower bound means the
// lot was already there when readings began, so its expiry is only an upper bound.
import { clockSeconds, thousands } from "./format";
import { isRecord, type Json, num } from "./json";

const DAY = 24 * 3600 * 1000;
export const CREDITS_SOON_DAYS = 14;
export const CREDIT_LIFE_MS = 90 * DAY;

export interface CreditLot {
  left: number;
  amount: number;
  afterMs: number;
  seenMs: number;
  expiresMs: number;
}

export function parseCredits(m: Json): CreditLot[] {
  if (!Array.isArray(m.credits)) return [];
  return m.credits.filter(isRecord).map((row) => ({
    left: num(row, "left"),
    amount: num(row, "amount"),
    afterMs: Math.max(0, num(row, "after")) * 1000,
    seenMs: Math.max(0, num(row, "seen")) * 1000,
    expiresMs: Math.max(0, num(row, "expires")) * 1000,
  }));
}

// Compare local calendar dates on a uniform timeline, even across a DST change.
function calendarDay(ms: number): number {
  const d = new Date(ms);
  return Date.UTC(d.getFullYear(), d.getMonth(), d.getDate());
}

export function daysTo(targetMs: number, nowMs: number): number {
  return (calendarDay(targetMs) - calendarDay(nowMs)) / DAY;
}

export const lotUnseen = (l: CreditLot): boolean => l.afterMs === 0;
export const lotLoose = (l: CreditLot): boolean => !lotUnseen(l) && l.seenMs - l.afterMs > DAY;

export function lotWhen(l: CreditLot): string {
  const d = new Date(l.expiresMs);
  const day = l.expiresMs ? `${d.getMonth() + 1} 月 ${d.getDate()} 日` : "1 月 1 日";
  return (lotUnseen(l) ? "最晚 " : lotLoose(l) ? "最早 " : "") + day;
}

export function lotWait(l: CreditLot, nowMs: number): string {
  if (lotUnseen(l)) return "没看到哪天到账，可能更早";
  const days = daysTo(l.expiresMs, nowMs);
  if (days <= 0 && lotLoose(l)) return "随时可能到期";
  if (days < 0) return "应该已到期";
  return days === 0 ? "今天" : `还有 ${days} 天`;
}

export function creditPace(lots: readonly CreditLot[], nowMs: number): number {
  let pace = 0, sum = 0;
  for (const l of lots) {
    // A past lot still gets spent before the next, but sets no deadline itself.
    sum += l.left;
    if (l.expiresMs > nowMs) pace = Math.max(pace, sum / Math.max(1, (l.expiresMs - nowMs) / DAY));
  }
  return pace;
}

// Go's %f rounds ties to even, toFixed rounds them away from zero. At one
// decimal the exact ties that round down end in .25; at two, .125 or .625.
function balanceText(left: number): string {
  return thousands(left % 0.5 === 0.125 ? left - 0.005 : left);
}

export function creditSummary(lots: readonly CreditLot[], nowMs: number, burnRate: number, avg7dDaily?: number | null) {
  const head = lots[0];
  if (!head) return { first: "", pace: "", soon: false, hasUnseen: false };
  const soon = daysTo(head.expiresMs, nowMs) <= CREDITS_SOON_DAYS;
  const unknown = lots.find(lotUnseen);
  const when = lotWhen(head);
  const left = balanceText(head.left);
  if (unknown === head) {
    return {
      first: `有 ${left} CU 不知道哪天到账，${when}到期`,
      pace: "可能更早到期。在「每一批」里补上到账日才能算准",
      soon, hasUnseen: true,
    };
  }
  const first = `最先到期 ${left} CU · ${when}（${lotWait(head, nowMs)}）`;
  if (unknown) {
    return {
      first,
      pace: `另有 ${balanceText(unknown.left)} CU 不知道哪天到账，可能更早到期。在「每一批」里补上才能算准`,
      soon, hasUnseen: true,
    };
  }
  const perDay = creditPace(lots, nowMs);
  let pace = "";
  if (perDay > 0) {
    pace = `想在到期前全部用完，平均每天要用 ${Math.ceil(perDay)} CU`;
    if (typeof avg7dDaily === "number" && Number.isFinite(avg7dDaily) && avg7dDaily >= 0) {
      pace += `（近 7 天平均 ${Math.round(avg7dDaily)} CU）`;
    }
    if (burnRate > 0) {
      const hours = perDay / burnRate;
      const shown = hours % 1 === 0.25 ? hours - 0.05 : hours;
      pace += hours <= 24 ? `，按当前速率 ${shown.toFixed(1)} 小时` : "，按当前速率全天开着也用不完";
    }
  }
  return { first, pace, soon, hasUnseen: false };
}

export interface ArrivalRowInput {
  day: string;
  cu: string;
  was?: string;
  exactMs?: number;
}

function localDate(ms: number): string {
  const d = new Date(ms);
  return [d.getFullYear(), d.getMonth() + 1, d.getDate()].map((n, i) => String(n).padStart(i ? 2 : 4, "0")).join("-");
}

// The bridge gets the shortest decimal without exponent notation (Go 'f', -1).
function decimal(n: number): string {
  const s = String(n);
  const e = s.indexOf("e");
  if (e < 0) return s;
  const digits = s.slice(0, e).replace(".", "");
  const point = 1 + Number(s.slice(e + 1));
  return point <= 0 ? "0." + "0".repeat(-point) + digits : digits.padEnd(point, "0");
}

export function initialArrivals(lots: readonly CreditLot[]): ArrivalRowInput[] {
  const rows: ArrivalRowInput[] = [];
  for (const l of lots) {
    if (lotUnseen(l)) continue;
    const day = localDate(l.afterMs);
    rows.push({ day, cu: decimal(Math.round(l.amount * 100) / 100), was: day, exactMs: l.afterMs });
  }
  if (!rows.length || rows.length < lots.length) rows.push({ day: "", cu: "" });
  return rows;
}

// Both CU fields parse the entire number. Only the arrivals form strips commas.
export function parseCU(text: string): number {
  // strconv.ParseFloat also accepts hexadecimal fractions with a binary exponent.
  const hex = /^([+-]?)0x([\da-f_]*(?:\.[\da-f_]*)?)p([+-]?\d(?:_?\d)*)$/i.exec(text);
  if (hex) {
    if (!/[\da-f]/i.test(hex[2]) || /(?:\.|_)_|_(?![\da-f])/i.test(hex[2])) return 0;
    const [whole, fraction = ""] = hex[2].replace(/_/g, "").split(".");
    const exponent = Number(hex[3].replace(/_/g, "")) - 4 * fraction.length;
    return (hex[1] === "-" ? -1 : 1) * Number.parseInt(whole + fraction, 16) * 2 ** exponent;
  }
  if (/(?:^|\D)_|_(?!\d)/.test(text)) return 0;
  const s = text.replace(/_/g, "");
  return /^[+-]?(?:\d+(?:\.\d*)?|\.\d+)(?:[Ee][+-]?\d+)?$/.test(s) ? Number(s) : 0;
}

function arrivalDay(day: string): number | null {
  const parts = /^(\d{4})-(\d{1,2})-(\d{1,2})$/.exec(day.replace(/[/.]/g, "-"));
  if (!parts) return null;
  const year = Number(parts[1]), month = Number(parts[2]) - 1, date = Number(parts[3]);
  const d = new Date(0);
  d.setFullYear(year, month, date);
  d.setHours(0, 0, 0, 0);
  return d.getMonth() === month && d.getDate() === date ? d.getTime() : null;
}

export function readArrivals(rows: readonly ArrivalRowInput[], nowMs: number): { lots: string[]; error: string } {
  const lots: string[] = [];
  const wrong = (error: string) => ({ lots: [], error });
  for (const row of rows) {
    const day = row.day.trim(), cu = row.cu.trim();
    if (!day && !cu) continue;
    let at = arrivalDay(day);
    if (at === null) return wrong("到账日写成 2026-01-31 这样");
    if (day === row.was && row.exactMs) at = row.exactMs;
    const n = parseCU(cu.replace(/,/g, ""));
    if (!(n > 0) || !Number.isFinite(n)) return wrong("CU 要写大于 0 的数");
    if (at > nowMs) return wrong("到账日不能晚于今天");
    if (at + CREDIT_LIFE_MS <= nowMs) return wrong("90 天以前到账的已经过期，不用写");
    lots.push(`--lot=${localDate(at)}T${clockSeconds(at)}=${decimal(n)}`);
  }
  return lots.length ? { lots, error: "" } : wrong("至少写一次到账");
}
