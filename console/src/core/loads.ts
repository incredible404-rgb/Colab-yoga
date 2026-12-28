// How long a model took to load the last time, so that the next load can say how long it may take.
// Kept in settings.json as `loadTimes`, in seconds, in the shape the Go console reads too.

import { isRecord, type Json, num, str } from "./json";

export interface LoadTook {
  /** On a machine that had to download it first. */
  first?: number;
  /** On one that had loaded it before. */
  again?: number;
  /** The machine it was last loaded on. */
  on?: string;
}
export type LoadTimes = Record<string, LoadTook>;

export function readLoadTimes(v: unknown): LoadTimes {
  const entries = isRecord(v) ? Object.entries(v).filter((e): e is [string, Json] => isRecord(e[1])) : [];
  return Object.fromEntries(entries.map(([id, t]) => [id, { first: num(t, "first"), again: num(t, "again"), on: str(t, "on") }]));
}

/** Hours are a computer that slept meanwhile. */
export function noteLoadTime(times: LoadTimes, id: string, machine: string, tookMs: number): LoadTimes {
  const took = tookMs / 1000;
  if (!machine || took < 1 || took > 7200) return times;
  const t = times[id];
  return { ...times, [id]: t?.on === machine ? { ...t, again: took } : { ...t, first: took, on: machine } };
}

const last = (t: LoadTook | undefined, machine: string): number => (t ? (t.on && t.on === machine ? t.again : t.first) ?? 0 : 0);

function roughly(sec: number): string {
  return sec < 90 ? `约 ${Math.max(10, Math.round(sec / 10) * 10)} 秒` : `约 ${Math.round(sec / 60)} 分钟`;
}

export function loadTime(t: LoadTook | undefined, machine: string): string {
  const sec = last(t, machine);
  return sec > 0 ? `上次加载用了${roughly(sec)}` : "下载并装载要几分钟";
}

/** The line under a load asked for here: how long it may take, and that nobody has to watch it. */
export function loadWait(t: LoadTook | undefined, machine: string, wentMs: number): string {
  const sec = last(t, machine);
  const went = wentMs / 1000;
  if (sec > 0 && went > sec * 1.5 && went > sec + 60) return `已经比上次（${roughly(sec)}）久了，还在继续。加载好或失败都会通知你。`;
  return `${loadTime(t, machine)}。好了会通知你，可以先去忙。`;
}
