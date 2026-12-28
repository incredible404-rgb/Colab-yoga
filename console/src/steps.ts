// The steps of a session, and why one cannot be taken now: what the top bar, the pages, the command
// palette and an agent all go by.

import { grabLine } from "./core/keep";
import type { Console } from "./store";

export type Step = "wake" | "load" | "chat";

/** The step that is the user's to take, or the one whose job runs. */
export function stepOf(c: Console): { at: Step; busy: boolean } | null {
  if (c.wake()) return { at: "wake", busy: true };
  if (c.loadingModel()) return { at: "load", busy: true };
  if (c.served()) return c.webURL() ? { at: "chat", busy: false } : null;
  if (c.connected()) return c.catalog().models.length && !c.loadOff() ? { at: "load", busy: false } : null;
  return !wakeOff(c) && c.account().active === 0 ? { at: "wake", busy: false } : null;
}

/** Why a wake cannot start now, "" when it can. */
export function wakeOff(c: Console): string {
  if (c.releasing()) return "正在释放实例，完成后再唤醒";
  if (!c.account().known) return "正在查询 Colab 账号…";
  return c.account().loggedIn ? "" : "先登录 Google 账号";
}

export function grabOff(c: Console): string {
  if (c.wake()) return "正在唤醒或抢机器";
  return wakeOff(c) || (c.account().active > 0 ? "已经有一台实例在计费；要换型号，先释放再抢" : "");
}

/** A server that goes down while it loads a model takes the load with it. */
export function redeployOff(c: Console): string {
  if (c.wake()?.grab) return "正在抢机器，抢到会自动部署";
  if (c.wake()) return "正在唤醒并部署";
  if (c.account().active > 0 && c.loadingModel()) return "模型正在加载，等它完成再更新后端";
  return wakeOff(c);
}

export function grabLineOf(c: Console): string {
  const g = c.wake()?.grab;
  return g ? grabLine({ stopping: g.stopping, tries: g.tries, reason: g.reason, nextAtMs: g.askedAt, nowMs: c.now() }) : "";
}

/** CU an hour, for the types this was seen of; the bill of a running one is Colab's. */
export const GPU_RATES = { G4: 12, T4: 2.2 };
export const rateOf = (gpu: string): number | undefined => (gpu in GPU_RATES ? GPU_RATES[gpu as keyof typeof GPU_RATES] : undefined);
/** Where Colab sells compute units. */
export const BUY_PAGE = "https://colab.research.google.com/signup";

export const outOfUnits = (c: Console): boolean => c.account().known && c.account().loggedIn && c.account().balance < 1;

/** What a wake costs, before it is clicked. */
export function beforeWake(c: Console): string {
  if (outOfUnits(c)) return "跑这些模型要用付费的 Colab 算力。买好后余额会自动更新。";
  const rate = rateOf(c.gpu());
  const { known, loggedIn, balance } = c.account();
  const cost = !rate ? "唤醒后开始计费。"
    : `唤醒后开始计费，${c.gpu()} 每小时约 ${rate.toFixed(0)} CU${known && loggedIn ? `，余额大约够用 ${(balance / rate).toFixed(0)} 小时` : ""}。`;
  return `${cost}${c.keepText()}。没有空闲机器时，可以一直抢。`;
}
