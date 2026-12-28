// The bridge's detached worker: a wake, a redeploy, or a grab that asks Colab again and again. It
// writes who it is to grab.json and what it prints to grab.log, each line behind the time it came,
// so a console that opens halfway picks up where the last one left off. (The files keep the name
// they had when only grabs were workers.)

import { num, parseObject, str } from "./json";

export type WorkerKind = "grab" | "wake" | "redeploy";

export interface WorkerFile {
  id: string;
  kind: WorkerKind;
  gpu: string;
  startedAt: number;
  /** 0 while it runs. */
  endedAt: number;
  exit: number;
}

/** The bridge's word for a grab stopped with nothing left behind. */
export const GRAB_STOPPED = "已停止抢机器";
/** Long over: what came of it shows in the account. */
export const WORKER_NEWS = 3600_000;
/** Lines from longer ago than this are read again by a window opened since: no news. */
export const LINE_NEWS = 10 * 60_000;

/** null for a file that names no worker, or one of a kind this console does not know. */
export function parseWorker(text: string): WorkerFile | null {
  const m = parseObject(text);
  const kind = str(m, "kind", "grab");
  const id = str(m, "id");
  if (!id || (kind !== "grab" && kind !== "wake" && kind !== "redeploy")) return null;
  return { id, kind, gpu: str(m, "gpu"), startedAt: num(m, "started") * 1000, endedAt: num(m, "ended") * 1000, exit: num(m, "exit") };
}

export interface WorkerLine {
  at: number;
  line: string;
}

/** The whole lines of the log past `from`, and where to go on from; the last one may still be on its
 * way. Of refusals in a row only the last counts: it has the number of them and the next try. */
export function workerLines(log: string, from: number): { lines: WorkerLine[]; next: number } {
  const end = log.lastIndexOf("\n") + 1;
  const lines: WorkerLine[] = [];
  for (const raw of end > from ? log.slice(from, end).split("\n") : []) {
    const tab = raw.indexOf("\t");
    const at = Number(raw.slice(0, tab)) * 1000;
    const line = raw.slice(tab + 1).trim();
    if (tab <= 0 || !Number.isFinite(at) || !line) continue;
    if (line.startsWith("WAKE_GRAB:") && lines.at(-1)?.line.startsWith("WAKE_GRAB:")) lines.pop();
    lines.push({ at, line });
  }
  return { lines, next: Math.max(from, end) };
}
