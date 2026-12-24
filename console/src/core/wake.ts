// A wake shows as four stages and a model load as three. The bridge reports a wake only as log
// lines, so its stage is read from their wording: a line this does not recognise leaves the
// stage where it was and still shows as the latest line.

import { num, parseObject, str } from "./json";

export const WAKE_STAGES = ["申请 GPU", "启动内核", "部署服务端", "服务就绪"] as const;
export const WAKE_DOING = ["正在申请 GPU…", "正在启动内核…", "正在部署服务端…", "服务已就绪，正在连接…"] as const;
export const LOAD_STAGES = ["下载权重", "装入显存", "模型就绪"] as const;

const WORDS: readonly (readonly [stage: number, words: readonly string[]])[] = [
  [2, ["上传", "下发控制接口令牌", "安装缺失依赖"]],
  [1, ["等待容器内核", "连接内核", "连通性"]],
  [0, ["检查账号下已有", "申请分配", "重新分配", "释放并切换"]],
];

/** The stage a bridge log line belongs to, or -1 for a line that marks none. */
export function wakeStageOf(line: string): number {
  return WORDS.find(([, words]) => words.some((w) => line.includes(w)))?.[0] ?? -1;
}

/** A bridge log line as the card shows it: without the WAKE_LOG: prefix and the emoji it opens
 * with, its trailing dots as one ellipsis. */
export function cleanWakeLine(line: string): string {
  return line
    .replace(/^WAKE_LOG:/, "")
    .replace(/^[^\p{L}\p{N}[「（(]+/u, "")
    .trimEnd()
    .replace(/\.{3,}$/, "…");
}

/** One refused try of a grab (`wake --grab`), as the bridge reports it. Times in seconds. */
export interface GrabTry {
  attempt: number;
  waited: number;
  next: number;
  reason: string;
}

export type WakeEvent =
  | { kind: "grab"; at: GrabTry }
  | { kind: "machine"; endpoint: string; accel: string }
  | { kind: "url"; url: string }
  | { kind: "error"; reason: string }
  /** `shown` is the line for the card; null for what is for the log alone (a warning, a traceback). */
  | { kind: "log"; line: string; shown: string | null };

export function readWakeLine(line: string): WakeEvent {
  if (line.startsWith("WAKE_URL:")) return { kind: "url", url: line.slice(9).trim() };
  if (line.startsWith("WAKE_ERROR:")) return { kind: "error", reason: line.slice(11).trim() };
  if (line.startsWith("WAKE_MACHINE:")) {
    try {
      const m = parseObject(line.slice(13));
      return { kind: "machine", endpoint: str(m, "endpoint").trim(), accel: str(m, "accel").trim() };
    } catch {
      return { kind: "log", line, shown: null };
    }
  }
  if (line.startsWith("WAKE_GRAB:")) {
    const m = parseObject(line.slice(10));
    return { kind: "grab", at: { attempt: num(m, "attempt"), waited: num(m, "waited_s"), next: num(m, "next_s"), reason: str(m, "reason") } };
  }
  const shown = cleanWakeLine(line);
  const progress = line.startsWith("WAKE_LOG:") || wakeStageOf(shown) >= 0;
  return { kind: "log", line: line.replace(/^WAKE_LOG:/, "").trim(), shown: progress && shown ? shown : null };
}
