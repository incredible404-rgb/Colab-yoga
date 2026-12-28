import { clockTime, thousands } from "./format";
import { IDLE_KEEP_CHOICES, type KeepChoice, keepText } from "./keep";

export interface TrayInput {
  version: string;
  accountKnown: boolean;
  loggedIn: boolean;
  active: number;
  /** True when the console knows the active machine endpoint (matches `!!c.machine()`). */
  hasMachine?: boolean;
  balance: number;
  rate: number;
  wakeGpu: string | null;
  wakeGrab: boolean;
  grabTries: number;
  grabStopping: boolean;
  kept: KeepChoice;
  reporting: boolean;
  serverIdleMin: number;
  idleRemainingSec: number;
  connected: boolean;
  releasing: boolean;
  /** The warm style is worn: it has an icon of its own. */
  warm: boolean;
  /** Billing is not known for certain: the last account reading failed. */
  unconfirmed: boolean;
  /** Assigned a moment ago: Colab has yet to say the rate. */
  unpriced: boolean;
  keepPending: boolean;
  nowMs: number;
}

export function trayStatusLine(input: TrayInput): string {
  const { wakeGpu, kept } = input;
  if (input.releasing) return "正在释放实例…";
  if (wakeGpu) {
    if (input.wakeGrab && input.grabStopping) return "正在停止抢机器";
    return input.wakeGrab ? `正在抢 ${wakeGpu}` : `正在唤醒 ${wakeGpu}`;
  }
  if (input.unconfirmed) return "计费待确认 · 请刷新账号";
  if (!input.accountKnown) return "正在查询账号…";
  if (!input.loggedIn) return "未绑定 Google 账号";
  if (input.active <= 0) return `不在计费 · 余额 ${thousands(input.balance)} CU`;

  const billing = input.unpriced ? "计费中 · 速率读取中" : input.rate > 0 ? `计费中 ${input.rate.toFixed(2)} CU/h` : "未计费";
  if (input.keepPending) return `${billing} · 释放设置待同步`;
  if (kept.mode === "hold") return `${billing} · 一直留着`;
  if (kept.mode === "until") return `${billing} · 留到 ${clockTime(kept.untilMs)}`;
  if (input.reporting && input.serverIdleMin > 0) {
    const minutes = Math.max(0, Math.ceil(input.idleRemainingSec / 60));
    return `${billing} · 闲置 ${minutes} 分钟后释放`;
  }
  // Without a fresh countdown show the configured policy, never a made-up time left.
  return kept.mode === "idle" ? `${billing} · ${keepText(kept, input.nowMs)}` : billing;
}

export function trayTooltip(input: TrayInput): string {
  const name = `Colab-yoga ${input.version}`.trim();
  return `${name} · ${trayStatusLine(input)}`;
}

export function trayKeepSubmenuItems({ kept }: TrayInput): { label: string; minutes: number | null; checked: boolean }[] {
  return [
    ...IDLE_KEEP_CHOICES.map((minutes) => ({
      label: `闲置 ${minutes} 分钟`, minutes, checked: kept.mode === "idle" && kept.minutes === minutes,
    })),
    { label: "更多…", minutes: null, checked: false },
  ];
}

export function traySignature(input: TrayInput): string {
  const hasMachine = input.hasMachine ?? input.active > 0;
  const held = hasMachine && input.kept.mode === "hold";
  const isUntil = hasMachine && input.kept.mode === "until";
  return JSON.stringify({
    tooltip: trayTooltip(input),
    held,
    warm: input.warm,
    menu: [
      { label: trayStatusLine(input), disabled: true },
      { label: "留多久", items: trayKeepSubmenuItems(input) },
      { label: "打开 Colab-yoga" },
      { label: "打开网页对话" },
      { label: isUntil ? "续 1 小时" : "续时", disabled: held || (!input.connected && !isUntil) },
      { label: "释放全部实例…" },
      { label: "退出" },
    ],
  });
}
