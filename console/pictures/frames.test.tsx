// One whole session + rail fold/pin motion frames, in .nsh/frames.
// On Windows, run inside a hidden desktop (CreateDesktopW) so no NshWindow appears on Default!
import fs from "fs/promises";
import { open, test } from "nsh/test";

const FPS = 20;

test("frames of a session", async () => {
  await fs.mkdir(".nsh/frames", { recursive: true }).catch(() => {});
  const app = await open("../tests/Harness.tsx", {
    platform: "windows", width: 1240, height: 775, clock: { time: new Date("2026-01-01T12:00:00Z") }, storage: { scene: "grouped" },
  });
  const picture = (n: number) => app.window("main").screenshot(`.nsh/frames/${String(n).padStart(4, "0")}.png`);
  if (!(await picture(0).then(() => true, () => false))) return;
  app.clock!.pause();
  let n = 0;
  const play = async (seconds: number, every = 1) => {
    for (let i = 0; i < seconds * FPS; i++) {
      await app.clock!.runFor(1000 / FPS);
      if (i % every === 0) await picture(n++);
    }
  };
  await play(0.4);
  // Pin Cedar 14B -> critically-damped elevation flight to top of rail
  await app.press("role:button[置顶 Cedar 14B]");
  await play(0.8);
  // Fold Atlas-32B multi-version group -> springing Collapsible collapse leaving active status line
  await app.press("role:button[折叠 Atlas-32B]");
  await play(0.6);
  // Unfold Atlas-32B
  await app.press("role:button[展开 Atlas-32B]");
  await play(0.6);
  // Switch page to Connection and back
  await app.press("role:tab[连接]");
  await play(0.6);
  await app.press("role:tab[仪表盘]");
  await play(0.6);
  // Theme curtain transition dark -> light
  await app.press("role:button[切换到浅色]");
  await play(1.0);
}, 900_000);
