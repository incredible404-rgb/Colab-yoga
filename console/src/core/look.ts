// How the console looks: a style to start from and what differs from it. One background and one
// accent make a whole palette; single roles can be set over that, by the settings file or an agent.
// Kept in settings.json as `appearance`, in the shape the Go console reads too.

import { isRecord, type Json } from "./json";

export type Mode = "dark" | "light";
export const MODES = ["dark", "light"] as const;
export const STYLES = ["black", "warm"] as const;
export type StyleId = (typeof STYLES)[number];

/** Every color the console draws with, by its role. */
export interface Palette {
  background: string; sidebar: string; card: string; raised: string; hover: string;
  border: string; borderStrong: string;
  text: string; textSecondary: string; textMuted: string;
  accent: string; accentHover: string; accentText: string;
  button: string; buttonHover: string; buttonText: string;
  success: string; warning: string; danger: string; info: string;
  muted: string; off: string; gauge: string;
  /** What costs money right now, whatever the accent is. */
  billing: string;
}

/** The roles that can be set one by one; the others follow from them. */
export const ROLES = [
  "background", "sidebar", "card", "raised", "hover", "border", "borderStrong", "text", "textSecondary", "textMuted",
  "accent", "accentHover", "accentText", "button", "success", "warning", "danger", "gauge",
] as const satisfies readonly (keyof Palette)[];
export type Role = (typeof ROLES)[number];

export interface Appearance {
  style: StyleId;
  /** Mode → its background. */
  canvas?: Partial<Record<Mode, string>>;
  accent?: string;
  titles?: "sans" | "serif";
  /** The interface's font, before the ones that come with the style. */
  font?: string;
  colors?: Partial<Record<Mode, Partial<Record<Role, string>>>>;
}

export const DEFAULT_LOOK: Appearance = { style: "black" };
export const isDefault = (l: Appearance): boolean => JSON.stringify(l) === JSON.stringify(DEFAULT_LOOK);

type Rgb = readonly [number, number, number];
const rgb = (hex: string): Rgb => [parseInt(hex.slice(1, 3), 16), parseInt(hex.slice(3, 5), 16), parseInt(hex.slice(5, 7), 16)];
const hexOf = (c: Rgb): string => `#${c.map((v) => v.toString(16).padStart(2, "0")).join("")}`.toUpperCase();
const mix = (a: string, b: string, t: number): string => {
  const [x, y] = [rgb(a), rgb(b)];
  return hexOf([0, 1, 2].map((i) => Math.floor(x[i]! + (y[i]! - x[i]!) * t + 0.5)) as unknown as Rgb);
};
const luminance = (hex: string): number => {
  const [r, g, b] = rgb(hex);
  return (0.2126 * r + 0.7152 * g + 0.0722 * b) / 255;
};

/** A palette of its background and its accent: everything between is a step from the background
 * towards the text. */
export function derive(canvas: string, accent: string): Palette {
  const dark = luminance(canvas) < 0.4;
  let fg = dark ? "#E6E6E6" : "#18181B";
  const at = (onDark: number, onLight: number) => mix(canvas, fg, dark ? onDark : onLight);
  const p: Palette = {
    background: canvas, sidebar: at(0, 0.02), card: at(0.065, 0), raised: at(0.13, 0.055), hover: at(0.2, 0.1),
    border: at(0.115, 0.1), borderStrong: at(0.23, 0.2),
    text: fg, textSecondary: at(0.8, 0.78), textMuted: at(0.64, 0.62),
    accent, accentHover: mix(accent, fg, 0.16), accentText: luminance(accent) > 0.6 ? "#0A0A0A" : "#FFFFFF",
    button: fg, buttonHover: at(0.86, 0.86), buttonText: canvas,
    muted: at(0.46, 0.42), off: at(0.44, 0.48), gauge: at(0.62, 0.55),
    ...(dark
      ? { success: "#55D0A2", warning: "#E5B454", danger: "#FD6366", info: "#7AA2FF", billing: "#F5A15B" }
      : { success: "#0E8A5F", warning: "#A66A00", danger: "#D13438", info: "#2F62F0", billing: "#C2570C" }),
  };
  if (canvas === "#000000") {
    fg = "#EEEEEE";
    Object.assign(p, {
      sidebar: "#0B0B0B", card: "#191919", raised: "#2A2A2A", hover: "#343434", border: "#2F2F2F", borderStrong: "#454545",
      text: fg, textSecondary: "#C9C9C9", textMuted: "#9C9C9C", button: fg,
    });
  }
  if (canvas === "#FFFFFF") Object.assign(p, { card: "#F7F7F7", raised: "#EDEDED", hover: "#E2E2E2" });
  return p;
}

export interface Style {
  id: StyleId;
  /** Of its dark and its light side. */
  name: Record<Mode, string>;
  note: string;
  palette: Record<Mode, Palette>;
  accent: Record<Mode, string>;
  serif: boolean;
}

export const BLUE: Record<Mode, string> = { dark: "#4C7DFF", light: "#2F62F0" };

const warmDark: Palette = {
  background: "#1F1E1D", sidebar: "#1B1918", card: "#2B2826", raised: "#3B3633", hover: "#48413D",
  border: "#3B3633", borderStrong: "#554D48", text: "#FAF9F5", textSecondary: "#D3CBC5", textMuted: "#B5AAA3",
  accent: "#D97757", accentHover: "#E08A6D", accentText: "#141413", button: "#FAF9F5", buttonHover: "#E9E1D9", buttonText: "#141413",
  success: "#9CB27A", warning: "#D9A55B", danger: "#E07A6A", info: "#90C3F6", muted: "#726961", off: "#726961", gauge: "#6A9BCC", billing: "#D97757",
};
const warmLight: Palette = {
  background: "#FAF9F5", sidebar: "#F7F3EF", card: "#FFFFFF", raised: "#F1EBE5", hover: "#E9E1D9",
  border: "#E9E1D9", borderStrong: "#D5CAC1", text: "#141413", textSecondary: "#48413D", textMuted: "#726961",
  accent: "#D97757", accentHover: "#C6613F", accentText: "#FFFFFF", button: "#141413", buttonHover: "#3B3633", buttonText: "#FAF9F5",
  success: "#788C5D", warning: "#B5822E", danger: "#BF4D43", info: "#6A9BCC", muted: "#B5AAA3", off: "#92867E", gauge: "#6A9BCC", billing: "#C6613F",
};

export const styles: Record<StyleId, Style> = {
  black: {
    id: "black", name: { dark: "纯黑", light: "纯白" }, note: "默认", accent: BLUE, serif: false,
    palette: { dark: derive("#000000", BLUE.dark), light: derive("#FFFFFF", BLUE.light) },
  },
  warm: {
    id: "warm", name: { dark: "暖灰", light: "米白" }, note: "衬线标题", accent: { dark: "#D97757", light: "#D97757" }, serif: true,
    palette: { dark: warmDark, light: warmLight },
  },
};

export const accentOf = (l: Appearance, mode: Mode): string => l.accent ?? styles[l.style].accent[mode];
export const serifOf = (l: Appearance): boolean => (l.titles ? l.titles === "serif" : styles[l.style].serif);

export function paletteOf(l: Appearance, mode: Mode): Palette {
  const canvas = l.canvas?.[mode];
  let p = styles[l.style].palette[mode];
  if (canvas) p = derive(canvas, accentOf(l, mode));
  else if (l.accent) {
    const { accent, accentHover, accentText } = derive(p.background, l.accent);
    p = { ...p, accent, accentHover, accentText };
  }
  return { ...p, ...l.colors?.[mode] };
}

/** Something from outside that is no look; its message says what is wrong with it. */
export class LookError extends Error {
  override name = "LookError";
}

const HEX = /^#[0-9A-Fa-f]{6}$/;

function color(what: string, v: unknown): string {
  if (typeof v !== "string" || !HEX.test(v)) throw new LookError(`${what} is a color like #4C7DFF, not ${JSON.stringify(v)}`);
  return v.toUpperCase();
}

export function parseMode(v: unknown): Mode {
  if (v !== "dark" && v !== "light") throw new LookError(`the mode is dark or light, not ${JSON.stringify(v)}`);
  return v;
}

function entries(what: string, v: unknown): [string, unknown][] {
  if (!isRecord(v)) throw new LookError(`${what} is an object`);
  return Object.entries(v);
}

/** What is given of a look, checked; fields it does not know are an error. */
export function parseLook(m: Json): Partial<Appearance> {
  const out: Partial<Appearance> = {};
  for (const [key, v] of Object.entries(m)) {
    if (v === undefined || v === "") continue; // as the Go console leaves out what is not set
    switch (key) {
      case "style":
        if (!STYLES.includes(v as StyleId)) throw new LookError(`no style ${JSON.stringify(v)}`);
        out.style = v as StyleId;
        break;
      case "titles":
        if (v !== "sans" && v !== "serif") throw new LookError(`titles is sans or serif, not ${JSON.stringify(v)}`);
        out.titles = v;
        break;
      case "font":
        if (typeof v !== "string" || v.length > 100 || /[\r\n]/.test(v)) throw new LookError("not the name of a font");
        out.font = v.trim();
        break;
      case "accent":
        out.accent = color("accent", v);
        break;
      case "canvas":
        out.canvas = Object.fromEntries(entries("canvas", v).map(([k, c]) => {
          const [mode, canvas] = [parseMode(k), color("canvas", c)];
          if (luminance(canvas) < 0.4 !== (mode === "dark")) throw new LookError(`${canvas} 不适合做${mode === "dark" ? "深色" : "浅色"}的底色`);
          return [mode, canvas];
        }));
        break;
      case "colors":
        out.colors = Object.fromEntries(entries("colors", v).map(([k, roles]) => [parseMode(k), Object.fromEntries(entries("colors", roles).map(([role, c]) => {
          if (!ROLES.includes(role as Role)) throw new LookError(`no color role ${JSON.stringify(role)}`);
          return [role, color(role, c)];
        }))]));
        break;
      default:
        throw new LookError(`unknown field ${JSON.stringify(key)}`);
    }
  }
  return out;
}

/** The look in settings.json; one that cannot be used is the default again. */
export function readLook(settings: Json): Appearance {
  if (!isRecord(settings.appearance)) return DEFAULT_LOOK;
  try {
    return { ...DEFAULT_LOOK, ...parseLook(settings.appearance) };
  } catch (e) {
    if (e instanceof LookError) return DEFAULT_LOOK;
    throw e;
  }
}

/** `l` with `change` over it. A style starts afresh: what was changed of the last one is gone, but
 * for the font. */
export function mergeLook(l: Appearance, change: Partial<Appearance>): Appearance {
  const from: Appearance = change.style ? { style: change.style, ...(l.font ? { font: l.font } : {}) } : l;
  const next: Appearance = { ...from, ...change };
  if (from.canvas || change.canvas) next.canvas = { ...from.canvas, ...change.canvas };
  if (from.colors || change.colors) {
    next.colors = {};
    for (const mode of MODES) {
      const roles = { ...from.colors?.[mode], ...change.colors?.[mode] };
      if (Object.keys(roles).length) next.colors[mode] = roles;
    }
  }
  if (!next.font) delete next.font;
  return next;
}

const SANS = "'Segoe UI Variable Text', 'Segoe UI', 'Noto Sans SC', 'Microsoft YaHei UI', 'PingFang SC', sans-serif";
const SERIF = "'Anthropic Serif', 'Anthropic Serif Web Display Light', 'Noto Serif SC', 'Songti SC', Georgia, serif";
const MONO = "'Anthropic Mono Web', 'Anthropic Mono', 'Cascadia Mono', Menlo, Consolas, 'Noto Sans SC', monospace";

/** The tokens the classes name, for one mode. What opens over the page (dialogs, menus, hints) lies a
 * step above it, as cards do. */
function tokens(p: Palette): Record<string, string> {
  return {
    background: p.background, panel: p.sidebar, card: p.card, raised: p.raised, lift: p.hover, border: p.border, "border-strong": p.borderStrong,
    foreground: p.text, "foreground-2": p.textSecondary, "muted-foreground": p.textMuted,
    accent: p.accent, "accent-strong": p.accentHover, "accent-foreground": p.accentText,
    primary: p.button, "primary-strong": p.buttonHover, "primary-foreground": p.buttonText,
    success: p.success, warning: p.warning, destructive: p.danger, info: p.info, billing: p.billing,
    idle: p.muted, off: p.off, gauge: p.gauge,
    popover: p.card, "popover-foreground": p.text, input: p.borderStrong, ring: p.accent,
  };
}

/** A look as the theme of the runtime. console/theme.json is DEFAULT_LOOK's, so that the first frame
 * is right before a setting is read (tests/look.test.ts holds them equal). */
export function themeOf(l: Appearance) {
  const serif = serifOf(l);
  const font = l.font?.replace(/['"\\,]/g, "").trim();
  const sans = font ? `'${font}', ${SANS}` : SANS;
  return {
    cssVars: {
      theme: {
        radius: "12px", "radius-row": "8px", "radius-tile": "16px", "radius-card": "24px",
        "font-sans": sans, "font-title": serif ? SERIF : sans, "font-mono": MONO,
        // Figures: the mono face goes with the serif titles, the interface's own with the plain ones.
        "font-figure": serif ? MONO : sans,
      },
      light: tokens(paletteOf(l, "light")),
      dark: tokens(paletteOf(l, "dark")),
    },
  };
}
