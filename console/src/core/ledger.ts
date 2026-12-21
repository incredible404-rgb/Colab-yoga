// The official balance: ledger.json, written by the bridge's keeper and auth_status.
//
// Colab books CU about every 5 minutes, each step roughly the advertised rate times the time
// since the previous one, but the steps jitter: one 4.9-minute step came to 10.45 CU/h against
// 10.05 advertised. A measured rate therefore spans at least MIN_STEPS settlements, over the last
// WINDOW, so it follows a rate change within about half an hour. Times are in milliseconds.

import { flag, type Json, num, record } from "./json";

const MIN_STEPS = 3;
const WINDOW = 35 * 60_000;
/** Older than this the keeper is not reading it. */
const STALE = 2 * 60_000;
/** At most two settlement intervals are ever shown as not yet deducted. */
export const PENDING_CAP = 10 * 60_000;
const HOUR = 3_600_000;

export interface LedgerPoint {
  at: number;
  balance: number;
}

/** One billing stretch (assignments > 0). Exact: startBalance is the balance read with nothing
 * assigned right before it, so startBalance - balance is everything this session was charged;
 * otherwise the charges before startAt are unknown. */
export interface LedgerSession {
  startBalance: number;
  startAt: number;
  exact: boolean;
  ended: boolean;
  /** Readings where the balance dropped: observed settlements. */
  points: LedgerPoint[];
}

export interface Ledger {
  balance: number;
  /** 0 when the keeper never wrote one. */
  checkedAt: number;
  active: number;
  officialRate: number;
  session: LedgerSession | null;
}

export const emptyLedger: Ledger = { balance: 0, checkedAt: 0, active: 0, officialRate: 0, session: null };

export function parseLedger(m: Json): Ledger {
  const s = record(m, "session");
  const points = s && Array.isArray(s.points) ? s.points : [];
  return {
    balance: num(m, "balance"),
    checkedAt: num(m, "checked_ts") * 1000,
    active: num(m, "active"),
    officialRate: num(m, "official_rate"),
    session: s && {
      startBalance: num(s, "start_balance"),
      startAt: num(s, "start_ts") * 1000,
      exact: flag(s, "exact"),
      ended: num(s, "ended_ts") > 0,
      points: points.flatMap((p: unknown) =>
        Array.isArray(p) && typeof p[0] === "number" && typeof p[1] === "number" ? [{ at: p[0] * 1000, balance: p[1] }] : []),
    },
  };
}

/** A billing session the keeper is still reading. */
export function ledgerLive(l: Ledger, now: number): boolean {
  return l.session !== null && !l.session.ended && l.active > 0 && l.checkedAt > 0 && now - l.checkedAt < STALE;
}

/** What the official ledger has deducted this session so far. */
export function spent(l: Ledger): number {
  return l.session ? Math.max(0, l.session.startBalance - l.balance) : 0;
}

/** When a deduction was last seen, 0 before the first one. */
export function lastSettle(l: Ledger): number {
  return l.session?.points.at(-1)?.at ?? 0;
}

/** CU/h from the balance itself: the drop from the first to the last settlement in the window
 * over the time between them. null until the window holds MIN_STEPS of them. */
export function measuredRate(l: Ledger): { rate: number; steps: number } | null {
  const pts = l.session?.points ?? [];
  const last = pts.at(-1);
  if (!last || pts.length < MIN_STEPS + 1) return null;
  const first = pts.findIndex((p) => last.at - p.at <= WINDOW);
  const steps = pts.length - 1 - first;
  const hours = (last.at - pts[first]!.at) / HOUR;
  if (steps < MIN_STEPS || hours <= 0) return null;
  const rate = (pts[first]!.balance - last.balance) / hours;
  return rate > 0 ? { rate, steps } : null;
}

/** What has run at `rate` since the ledger last settled (or since the session began) and is not
 * deducted yet, capped so settlements that stop arriving do not grow it unbounded. */
export function pendingCU(l: Ledger, rate: number, now: number): number {
  const from = lastSettle(l) || (l.session?.startAt ?? 0);
  return from ? (rate * Math.min(Math.max(0, now - from), PENDING_CAP)) / HOUR : 0;
}
