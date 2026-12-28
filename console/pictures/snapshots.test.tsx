// Pictures of the real window, for looking at, in .nsh/snapshot-<name>.png:
//   On Windows, run inside a hidden desktop (CreateDesktopW) so no NshWindow appears on Default!
import { open, test } from "nsh/test";
import type { SceneName } from "../tests/fakeHost";

const views: { name: string; scene: SceneName; theme?: string; look?: Record<string, unknown>; page?: string; width?: number; height?: number; ms?: number; press?: string[]; keys?: string[]; then?: string[]; after?: number }[] = [
  { name: "none-dark", scene: "none" },
  { name: "serving-dark", scene: "serving", ms: 60_000 },
  { name: "serving-light", scene: "serving", theme: "light", ms: 60_000 },
  { name: "grouped-dark", scene: "grouped", ms: 60_000 },
  { name: "grouped-light", scene: "grouped", theme: "light", ms: 60_000 },
  { name: "billing10-dark", scene: "billing10", ms: 60_000 },
  { name: "billing10-light", scene: "billing10", theme: "light", ms: 60_000 },
  { name: "history-popover-dark", scene: "idleHistory", press: ["role:button[往次]"], ms: 1200 },
  { name: "history-popover-light", scene: "idleHistory", theme: "light", press: ["role:button[往次]"], ms: 1200 },
  { name: "stuck-dark", scene: "stuck", ms: 2000 },
  { name: "stuck-light", scene: "stuck", theme: "light", ms: 2000 },
  { name: "stale-balance-dark", scene: "staleBalance", ms: 1200 },
  { name: "stale-balance-light", scene: "staleBalance", theme: "light", ms: 1200 },
  { name: "palette-dark", scene: "grouped", keys: ["mod+k"], ms: 600 },
  { name: "palette-light", scene: "grouped", theme: "light", keys: ["mod+k"], ms: 600 },
  { name: "reminder-dark", scene: "reminder", ms: 2000 },
  { name: "manage-dark", scene: "grouped", press: ["role:button[管理]"], ms: 1200 },
  { name: "empty-dark", scene: "empty" },
  { name: "waking-dark", scene: "none", press: ["role:toolbar >> role:button[唤醒 G4]"], ms: 5600 },
  { name: "grab-dark", scene: "scarce", press: ["role:toolbar >> role:button[唤醒 G4]"], ms: 4000, then: ["role:button[一直抢 G4]"], after: 5500 },
  { name: "mcp-dark", scene: "mcpTaken", page: "connection", press: ["role:button[启动本机 MCP]"], ms: 1500 },
  { name: "look-dark", scene: "serving", page: "look" },
  { name: "look-warm-light", scene: "serving", page: "look", theme: "light", look: { style: "warm" } },
  { name: "serving-warm-dark", scene: "grouped", look: { style: "warm" }, ms: 60_000 },
  { name: "serving-blue-dark", scene: "billing10", look: { style: "black", canvas: { dark: "#0B1020" }, accent: "#8B7CF6" }, ms: 60_000 },
  { name: "agents-dark", scene: "agents", press: ["role:button[Agent：接入…]"], ms: 1500 },
  { name: "release-fails-dark", scene: "releaseFails", press: ["role:toolbar >> role:button[释放]", "role:alertdialog >> role:button[释放]"], ms: 4000 },
  { name: "control-fails-light", scene: "controlFails", theme: "light", press: ["role:toolbar >> role:button[续时]"], ms: 1500 },
  { name: "logs-narrow-dark", scene: "serving", width: 1100, height: 700, press: ["role:button[日志]"], ms: 1500 },
  { name: "failed-dark", scene: "wakeFails", press: ["role:toolbar >> role:button[唤醒 G4]"], ms: 4000 },
  { name: "loading-light", scene: "empty", theme: "light", press: ["role:button[加载模型]", "role:button[加载上次使用]"], ms: 8000 },
  { name: "picker-dark", scene: "empty", press: ["role:button[加载模型]"] },
  { name: "connection-dark", scene: "grouped", page: "connection" },
  { name: "connection-light", scene: "grouped", theme: "light", page: "connection" },
  { name: "signin-dark", scene: "signedOut" },
  { name: "urgent-small", scene: "urgent", width: 1000, height: 640 },
  { name: "logs-dark", scene: "serving", press: ["role:button[日志]"] },
  { name: "release-dark", scene: "serving", press: ["role:button[释放]"] },
];

for (const v of views) {
  test(v.name, async () => {
    const app = await open("../tests/Harness.tsx", {
      platform: "windows",
      width: v.width ?? 1440,
      height: v.height ?? 900,
      clock: { time: new Date("2026-01-01T12:00:00Z") },
      storage: { scene: v.scene, theme: v.theme ?? "dark", page: v.page ?? "dashboard", ...(v.look ? { look: JSON.stringify(v.look) } : {}) },
    });
    const picture = () => app.window("main").screenshot(`.nsh/snapshot-${v.name}.png`);
    await picture();
    await app.clock!.runFor(2500);
    for (const p of v.press ?? []) {
      await app.press(p);
      await app.clock!.runFor(400);
    }
    for (const k of v.keys ?? []) {
      await app.keyboard.press(k);
      await app.clock!.runFor(400);
    }
    await app.clock!.runFor(v.ms ?? 1200);
    for (const p of v.then ?? []) await app.press(p);
    await app.clock!.runFor(v.after ?? 0);
    await picture();
  }, 90_000);
}
