// Pictures of the real window, for looking at, in .nsh/snapshots:
//   nsh test pictures/snapshots.test.tsx --target windows --headless
// Only a real platform draws, so without --target each stops as soon as it has opened.
import { open, test } from "nsh/test";
import type { SceneName } from "../tests/fakeHost";

const views: { name: string; scene: SceneName; theme?: string; page?: string; width?: number; height?: number; ms?: number; press?: string[]; then?: string[]; after?: number }[] = [
  { name: "none-dark", scene: "none" },
  { name: "serving-dark", scene: "serving", ms: 60_000 },
  { name: "serving-light", scene: "serving", theme: "light", ms: 60_000 },
  { name: "empty-dark", scene: "empty" },
  { name: "waking-dark", scene: "none", press: ["role:button[唤醒 G4]"], ms: 5600 },
  { name: "grab-dark", scene: "scarce", press: ["role:button[唤醒 G4]"], ms: 4000, then: ["role:button[抢 G4]"], after: 5500 },
  { name: "mcp-dark", scene: "mcpTaken", press: ["role:button[MCP 桥：启动]"], ms: 1500 },
  { name: "failed-dark", scene: "wakeFails", press: ["role:button[唤醒 G4]"], ms: 4000 },
  { name: "loading-light", scene: "empty", theme: "light", press: ["role:button[加载模型]", "role:button[加载上次使用]"], ms: 8000 },
  { name: "picker-dark", scene: "empty", press: ["role:button[加载模型]"] },
  { name: "connection-dark", scene: "serving", page: "connection" },
  { name: "connection-light", scene: "serving", theme: "light", page: "connection" },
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
      clock: { time: new Date("2026-01-01T20:00:00+08:00") },
      storage: { scene: v.scene, theme: v.theme ?? "dark", page: v.page ?? "dashboard" },
    });
    const picture = () => app.window("main").screenshot(`.nsh/snapshots/${v.name}.png`);
    if (!(await picture().then(() => true, () => false))) return;
    await app.clock!.runFor(2500);
    for (const p of v.press ?? []) {
      await app.press(p);
      await app.clock!.runFor(400);
    }
    await app.clock!.runFor(v.ms ?? 1200);
    for (const p of v.then ?? []) await app.press(p);
    await app.clock!.runFor(v.after ?? 0);
    await picture();
  }, 90_000);
}
