// One whole session, frame by frame, in .nsh/frames: what docs/motion.gif is made from, and how
// to look at a motion on its way.
//   nsh test pictures/frames.test.tsx --target windows --headless
// Only a real platform draws, so without --target it stops as soon as it has opened.
import { open, test } from "nsh/test";

const FPS = 20;

test("frames of a session", async () => {
  const app = await open("../tests/Harness.tsx", {
    platform: "windows", width: 1240, height: 775, clock: { time: new Date("2026-01-01T20:00:00+08:00") }, storage: { scene: "none" },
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
  await play(0.6);
  await app.press("role:button[唤醒 G4]");
  await play(3);
  await play(6.4, 4);
  await play(2.6);
  await app.press("role:button[加载模型]");
  await play(0.7);
  await app.press("role:button[加载上次使用]");
  await play(2);
  await play(11, 5);
  await play(3.2);
  await app.press("role:tab[连接]");
  await play(1);
  await app.press("role:tab[仪表盘]");
  await play(1);
  await play(3);
  await app.press("role:button[切换到浅色]");
  await play(1.6);
}, 900_000);
