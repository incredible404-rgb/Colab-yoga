// Numbers and times as the console shows them.

export const clamp01 = (v: number): number => Math.min(1, Math.max(0, v));

const two = (n: number) => String(n).padStart(2, "0");

/** 1234.5 as "1,234.50". */
export function thousands(v: number): string {
  const [whole, frac] = Math.abs(v).toFixed(2).split(".") as [string, string];
  return `${v < 0 ? "-" : ""}${whole.replace(/\B(?=(\d{3})+$)/g, ",")}.${frac}`;
}

export function hms(sec: number): string {
  const s = Math.max(0, Math.floor(sec));
  return `${two(Math.floor(s / 3600))}:${two(Math.floor(s / 60) % 60)}:${two(s % 60)}`;
}

export function mmss(sec: number): string {
  const s = Math.max(0, Math.floor(sec));
  return `${two(Math.floor(s / 60))}:${two(s % 60)}`;
}

/** The local time of day, "21:07". */
export function clockTime(ms: number): string {
  const d = new Date(ms);
  return `${two(d.getHours())}:${two(d.getMinutes())}`;
}

export function clockSeconds(ms: number): string {
  return `${clockTime(ms)}:${two(new Date(ms).getSeconds())}`;
}

/** How long ago the last inference ended, from llama-server's own count; negative is unknown. */
export function ago(sec: number): string {
  if (sec < 0) return "—";
  if (sec < 60) return "刚刚";
  if (sec < 3600) return `${Math.floor(sec / 60)} 分钟前`;
  return `${Math.floor(sec / 3600)} 小时前`;
}

export function agoMinutes(ms: number): string {
  return ms < 60_000 ? "不到 1 分钟前" : `${Math.floor(ms / 60_000)} 分钟前`;
}

export function maskEmail(email: string): string {
  const at = email.indexOf("@");
  return at < 4 ? email : `${email.slice(0, 3)}…${email.slice(at)}`;
}

export function shortGPU(name: string): string {
  return name.replace("NVIDIA ", "").replace(" Blackwell Server Edition", "");
}

// Region from a Colab endpoint name, e.g. gpu-g4-s-asso1c0-3i88… → asso1.
const REGION = /^[a-z]+-[a-z0-9]+-[a-z]-([a-z]+\d+)/;

// Seen on G4 runtimes: euw4 (europe-west4), asso1 (asia-southeast1). The rest follow the same
// abbreviation of Google Cloud region names.
const REGION_NAMES: Record<string, string> = {
  euw4: "荷兰", euw1: "比利时", euw2: "伦敦", euw3: "法兰克福", eun1: "芬兰",
  asso1: "新加坡", ase1: "台湾", asne1: "东京", asne3: "首尔", ass1: "孟买",
  usc1: "美国中部", use1: "美国东部", use4: "美国东部", use5: "美国东部",
  usw1: "美国西部", usw4: "美国西部", uss1: "美国南部",
};

/** "新加坡 asso1", the code alone for a region without a name here, "" when there is none. */
export function regionOf(endpoint: string): string {
  const code = REGION.exec(endpoint)?.[1];
  if (!code) return "";
  const name = REGION_NAMES[code];
  return name ? `${name} ${code}` : code;
}
