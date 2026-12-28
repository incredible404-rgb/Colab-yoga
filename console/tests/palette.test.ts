import type { CommandItem } from "nsh/base";
import { describe, expect, test } from "nsh/test";
import {
  buildPaletteItems, type PaletteActions, type PaletteModelItem, type PaletteState, runPaletteCommand,
} from "../src/pages/CommandPalette";

const model = (id: string, more: Partial<PaletteModelItem> = {}): PaletteModelItem =>
  ({ id, name: id, alias: "", sizeGB: 20, running: false, loading: false, hidden: false, ...more });

const atlas = model("atlas-32b", { name: "Atlas 32B", alias: "atlas" });
const birch = model("birch-70b", { name: "Birch 70B", alias: "birch-q4", hidden: true });

/** Signed in, nothing running. */
const off: PaletteState = {
  os: "windows", gpu: "G4", connected: false, active: 0, waking: false, grabbing: false, loadingModel: false,
  servedName: "", webURL: "http://127.0.0.1:3427", keepMode: "idle", keepMinutes: 30, theme: "dark",
  logsOpen: false, page: "dashboard", loggedIn: true, models: [atlas, birch],
};
const serving: PaletteState = {
  ...off, connected: true, active: 1, servedName: "Atlas 32B", models: [{ ...atlas, running: true }, birch],
};

const items = (s: PaletteState) => buildPaletteItems(s);
const find = (s: PaletteState, id: string): CommandItem | undefined => items(s).find((i) => i.id === id);
const get = (s: PaletteState, id: string): CommandItem => {
  const item = find(s, id);
  if (!item) throw new Error(`no command ${id}`);
  return item;
};
const enabled = (s: PaletteState, id: string) => !get(s, id).disabled;
const checked = (s: PaletteState) => items(s).filter((i) => i.checked).map((i) => i.id);
/** As Command filters: the label or a keyword holds the query, ignoring case. */
const matches = (s: PaletteState, query: string) =>
  items(s).filter((i) => [i.label, ...(i.keywords ?? [])].some((w) => w.toLowerCase().includes(query.toLowerCase()))).map((i) => i.id);

describe("the list", () => {
  test("has four sections, each in one piece, and no id twice", () => {
    for (const s of [off, serving, { ...off, grabbing: true, waking: true }]) {
      const headings = items(s).map((i) => i.group).filter((g, i, all) => g !== all[i - 1]);
      expect(headings).toEqual(["会话", "模型", "留多久", "界面"]);
      expect(new Set(items(s).map((i) => i.id)).size).toBe(items(s).length);
    }
  });

  test("keeps the section of models when there is none to list", () => {
    expect(items({ ...off, models: [] }).filter((i) => i.group === "模型").map((i) => i.id)).toEqual(["manage-models"]);
  });

  test("shows no keys on what starts, prolongs or ends billing, and no key twice", () => {
    const keys = items(serving).filter((i) => i.shortcut);
    expect(keys.map((i) => i.id)).toEqual(["open-web", "manage-models", "open-dashboard", "open-connection", "toggle-logs", "toggle-theme"]);
    expect(new Set(keys.map((i) => i.shortcut)).size).toBe(keys.length);
  });

  test("is found in Chinese and in English", () => {
    expect(matches(off, "唤醒")).toContain("wake");
    expect(matches(off, "WAKE")).toContain("wake");
    expect(matches(off, "grab")).toEqual(["grab"]);
    expect(matches(off, "release")).toEqual(["release"]);
    expect(matches(off, "theme")).toEqual(["toggle-theme"]);
    expect(matches(off, "logs")).toEqual(["toggle-logs"]);
    expect(matches(off, "load birch")).toEqual(["model:birch-70b"]);
    expect(matches(off, "切换 Atlas")).toEqual(["model:atlas-32b"]);
    expect(matches(off, "birch-q4")).toEqual(["model:birch-70b"]);
    expect(matches(off, "hidden")).toEqual(["model:birch-70b"]);
  });
});

describe("with nothing running", () => {
  test("offers a wake and a grab, and nothing that needs a machine", () => {
    expect(get(off, "wake")).toMatchObject({ label: "唤醒 G4", disabled: false });
    expect(get(off, "grab")).toMatchObject({ label: "一直抢 G4，直到分到", disabled: false });
    for (const id of ["open-web", "release", "keep-touch", "model:atlas-32b", "model:birch-70b"]) expect(enabled(off, id)).toBe(false);
    for (const id of ["manage-models", "idle-15", "idle-30", "idle-60", "toggle-logs"]) expect(enabled(off, id)).toBe(true);
  });

  test("offers neither before signing in", () => {
    const s = { ...off, loggedIn: false };
    expect(enabled(s, "wake")).toBe(false);
    expect(enabled(s, "grab")).toBe(false);
  });

  test("names the GPU chosen", () => {
    expect(get({ ...off, gpu: "A100" }, "wake").label).toBe("唤醒 A100");
  });
});

describe("on the way to a machine", () => {
  test("a grab can be stopped, whether or not it also counts as a wake", () => {
    for (const waking of [true, false]) {
      const s = { ...off, grabbing: true, waking };
      expect(find(s, "grab")).toBeUndefined();
      expect(get(s, "stop-grab")).toMatchObject({ label: "停止抢 G4", disabled: false });
      for (const id of ["wake", "release", "model:atlas-32b"]) expect(enabled(s, id)).toBe(false);
    }
  });

  test("a wake can only be released", () => {
    const s = { ...off, waking: true };
    expect(find(s, "stop-grab")).toBeUndefined();
    for (const id of ["wake", "grab", "model:atlas-32b"]) expect(enabled(s, id)).toBe(false);
    expect(enabled(s, "release")).toBe(true);
  });

  test("a machine that bills without its server offers a redeploy", () => {
    const s = { ...off, active: 1 };
    expect(get(s, "wake")).toMatchObject({ label: "重新部署服务端", disabled: false });
    expect(enabled(s, "grab")).toBe(false);
    expect(enabled(s, "release")).toBe(true);
    expect(enabled(s, "model:atlas-32b")).toBe(false);
  });
});

describe("with a machine", () => {
  test("loads any model, the hidden ones too", () => {
    const s = { ...serving, servedName: "", models: [atlas, birch] };
    expect(get(s, "model:atlas-32b")).toMatchObject({ label: "加载 Atlas 32B", disabled: false, checked: false });
    expect(get(s, "model:birch-70b")).toMatchObject({ label: "加载 Birch 70B", disabled: false, checked: false });
    expect(enabled(s, "open-web")).toBe(false);
  });

  test("ticks the model that runs and switches to the others", () => {
    expect(get(serving, "model:atlas-32b")).toMatchObject({ label: "Atlas 32B", disabled: true, checked: true });
    expect(get(serving, "model:birch-70b")).toMatchObject({ label: "切换到 Birch 70B", disabled: false, checked: false });
    expect(enabled(serving, "wake")).toBe(false);
    expect(enabled(serving, "grab")).toBe(false);
    expect(enabled(serving, "release")).toBe(true);
  });

  test("takes one model at a time", () => {
    const s = { ...serving, servedName: "", loadingModel: true, models: [atlas, { ...birch, loading: true }] };
    expect(enabled(s, "model:atlas-32b")).toBe(false);
    expect(get(s, "model:birch-70b")).toMatchObject({ label: "Birch 70B", disabled: true, checked: false });
  });

  test("opens the web chat once a model answers at a known address", () => {
    expect(enabled(serving, "open-web")).toBe(true);
    expect(enabled({ ...serving, webURL: "" }, "open-web")).toBe(false);
  });
});

describe("how long it stays", () => {
  test("idle: ticks its minutes and restarts the countdown", () => {
    expect(checked(serving)).toEqual(["model:atlas-32b", "idle-30", "open-dashboard"]);
    expect(checked({ ...serving, keepMinutes: 60 })).toContain("idle-60");
    expect(checked({ ...serving, keepMinutes: 45 }).filter((id) => id.startsWith("idle-"))).toEqual([]);
    expect(enabled(serving, "keep-touch")).toBe(true);
    expect(find(serving, "extend-until")).toBeUndefined();
  });

  test("until: adds an hour, also while the server is out of reach", () => {
    for (const connected of [true, false]) {
      const s = { ...serving, connected, keepMode: "until" };
      expect(find(s, "keep-touch")).toBeUndefined();
      expect(get(s, "extend-until")).toMatchObject({ label: "续 1 小时", disabled: false });
      expect(checked(s)).toContain("keep-more");
      expect(checked(s).filter((id) => id.startsWith("idle-"))).toEqual([]);
    }
  });

  test("hold: there is nothing to extend, and idle can be chosen again", () => {
    const s = { ...serving, keepMode: "hold" };
    expect(enabled(s, "keep-touch")).toBe(false);
    expect(find(s, "extend-until")).toBeUndefined();
    expect(checked(s)).toContain("keep-more");
    expect(enabled(s, "idle-30")).toBe(true);
  });
});

describe("the window", () => {
  test("ticks the page shown and names what a toggle leads to", () => {
    expect(checked({ ...off, page: "connection" })).toEqual(["idle-30", "open-connection"]);
    expect(get(off, "toggle-logs").label).toBe("打开日志");
    expect(get({ ...off, logsOpen: true }, "toggle-logs").label).toBe("收起日志");
    expect(get(off, "toggle-theme").label).toBe("切换到浅色主题");
    expect(get({ ...off, theme: "light" }, "toggle-theme").label).toBe("切换到深色主题");
  });
});

describe("running a command", () => {
  function recorder() {
    const calls: string[] = [];
    const say = (name: string) => () => void calls.push(name);
    const actions: PaletteActions = {
      onWake: say("wake"), onGrab: say("grab"), onStopGrab: say("stopGrab"), onLoadModel: (id) => void calls.push(`load ${id}`),
      onOpenWeb: say("web"), onKeepTouch: say("touch"), onExtendUntil: say("extend"), onSetIdleMinutes: (m) => void calls.push(`idle ${m}`),
      onOpenConnection: say("connection"), onOpenDashboard: say("dashboard"), onOpenLook: say("look"), onOpenManage: say("manage"), onRelease: say("release"),
      onToggleLogs: say("logs"), onToggleTheme: say("theme"),
    };
    return { calls, actions };
  }

  test("calls its own action, once", () => {
    const want: Record<string, string> = {
      wake: "wake", grab: "grab", "stop-grab": "stopGrab", "open-web": "web", release: "release",
      "model:birch-70b": "load birch-70b", "model:a:b": "load a:b", "manage-models": "manage",
      "keep-touch": "touch", "extend-until": "extend", "idle-15": "idle 15", "idle-30": "idle 30", "idle-60": "idle 60",
      "keep-more": "connection", "open-connection": "connection", "open-dashboard": "dashboard", "open-look": "look", "toggle-logs": "logs", "toggle-theme": "theme",
    };
    for (const [id, call] of Object.entries(want)) {
      const { calls, actions } = recorder();
      expect(runPaletteCommand(id, actions)).toBe(true);
      expect(calls).toEqual([call]);
    }
  });

  test("knows every command the list can hold", () => {
    for (const s of [off, serving, { ...off, grabbing: true }, { ...serving, keepMode: "until" }]) {
      for (const item of items(s)) expect(runPaletteCommand(item.id, recorder().actions)).toBe(true);
    }
  });

  test("says so when there is no such command", () => {
    const { calls, actions } = recorder();
    for (const id of ["", "model:", "idle-45", "nothing"]) expect(runPaletteCommand(id, actions)).toBe(false);
    expect(calls).toEqual([]);
  });
});
