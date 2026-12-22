// Whole sessions through the window, over the stand-in host (fakeHost.ts), on a clock the test moves.
import { type App, describe, expect, open, test } from "nsh/test";
import type { Calls, SceneName } from "./fakeHost";

async function start(scene: SceneName, more: Record<string, string> = {}): Promise<App> {
  const app = await open("./Harness.tsx", {
    platform: "windows", width: 1440, height: 900, clock: { time: new Date("2026-01-01T12:00:00Z") }, storage: { scene, ...more },
  });
  await app.clock!.runFor(1500);
  return app;
}
/** What the console asked of its host, and its settings.json. */
async function seen(app: App): Promise<Calls & { settings: Record<string, unknown> }> {
  await app.clock!.runFor(300); // the harness writes it down four times a second
  return JSON.parse(app.storage().seen!);
}
const button = (name: string) => `role:button[${name}]`;

describe("a session", () => {
  test("wakes, loads the last model, chats, and releases", async () => {
    const app = await start("none");
    expect(app.shows("还没有实例")).toBe(true);
    await app.press(button("唤醒 G4"));
    await app.waitFor("正在唤醒 G4");
    await app.waitFor("成功分配 G4 云端虚拟机！正在等待容器内核就绪…");
    await app.waitFor("实例已就绪，还没有模型", { timeout: 15_000 });
    expect((await seen(app)).settings.colabServerURL).toBe("https://demo.gradio.live");

    // Two clicks on the same spot: the first opens the library on the last model, the second loads it.
    await app.press(button("加载模型"));
    await app.waitFor("加载上次使用");
    expect((await seen(app)).posts.length).toBe(0);
    await app.press(button("加载上次使用"));
    await app.waitFor("正在装载 Atlas 32B");
    await app.clock!.runFor(11_000);
    await app.waitFor("Atlas 32B 已就绪", { timeout: 10_000 });
    expect((await seen(app)).posts[0]).toMatchObject({ path: "/api/load_model", body: { model_id: "atlas-32b", context_length: 262144 } });

    await app.press(button("打开网页对话"));
    expect((await seen(app)).opened).toContain("http://llm.example.ts.net:443");

    await app.press(button("释放"));
    await app.waitFor("释放全部 Colab 实例？");
    expect((await seen(app)).bridge).not.toContain("stop_all");
    await app.press(`role:alertdialog >> ${button("释放")}`);
    await app.waitFor("已释放全部实例，当前扣费 0.00 CU/h", { timeout: 10_000 });
    expect(app.shows("还没有实例")).toBe(true);
    expect((await seen(app)).settings.colabServerURL).toBe("");
  });

  test("another model can be chosen in the library", async () => {
    const app = await start("empty");
    await app.press(button("加载模型"));
    await app.press("role:radio[选择 Birch 70B]");
    await app.press(button("加载所选"));
    await app.waitFor("正在装载 Birch 70B");
    expect((await seen(app)).posts[0]!.body.model_id).toBe("birch-70b");
    expect((await seen(app)).settings.selectedModelID).toBe("birch-70b");
  });

  test("a failed wake stays on its stage with the reason", async () => {
    const app = await start("wakeFails");
    await app.press(button("唤醒 G4"));
    await app.waitFor("Colab 暂时没有可用的 G4，请稍后再试", { timeout: 10_000 });
    expect((await seen(app)).notified).toEqual(["唤醒失败：Colab 暂时没有可用的 G4，请稍后再试"]);
    await app.press(button("知道了"));
    await app.waitFor("还没有实例");
  });

  test("switching stops what runs only after a yes", async () => {
    const app = await start("serving");
    await app.press(button("切换到 Cedar 14B"));
    await app.waitFor("切换到 Cedar 14B？");
    await app.press(button("取消"));
    expect((await seen(app)).posts.length).toBe(0);
    await app.press(button("切换到 Cedar 14B"));
    await app.press(button("确认切换"));
    await app.waitFor("正在装载 Cedar 14B");
  });

  test("a runtime that bills without its server offers a redeploy", async () => {
    const app = await start("lost");
    expect(app.shows("实例在计费，服务端没连上")).toBe(true);
    await app.press(button("重新部署"));
    await app.waitFor("正在重新部署服务端");
  });
});

describe("grabbing a machine", () => {
  test("asks until Colab gives one, says so, and goes on to deploy", async () => {
    const app = await start("none");
    await app.press(button("选择 GPU 型号"));
    await app.press("role:menuitem[/^抢 G4/]");
    await app.waitFor("正在抢 G4");
    await app.waitFor("Colab：没有可用的后端（503）", { timeout: 10_000 });
    await app.waitFor("label:4 次", { timeout: 10_000 });
    await app.waitFor("正在唤醒 G4", { timeout: 10_000 });
    expect((await seen(app)).notified).toEqual(["抢到 G4 了：第 4 次分到，已开始计费，正在部署服务端。"]);
    await app.waitFor("实例已就绪，还没有模型", { timeout: 15_000 });
    expect((await seen(app)).bridge).toContain("wake --gpu G4 --grab --stdin-cancel");
  });
  test("a failed wake offers it, and stopping is no failure", async () => {
    const app = await start("scarce");
    await app.press(button("唤醒 G4"));
    await app.waitFor("唤醒失败", { timeout: 10_000 });
    await app.press(button("抢 G4"));
    await app.waitFor("label:3 次", { timeout: 10_000 });
    await app.press(button("停止"));
    await app.waitFor("已停止抢 G4，共试了 3 次");
    expect(app.shows("还没有实例")).toBe(true);
    expect((await seen(app)).notified.filter((n) => n.startsWith("抢到"))).toEqual([]);
  });
});

describe("what cannot be used now", () => {
  test("does nothing when pressed and says why", async () => {
    const app = await start("none");
    await app.press(button("加载模型"));
    await app.press(button("续时"));
    await app.press(button("释放"));
    expect(app.shows("释放全部 Colab 实例？")).toBe(false);
    expect((await seen(app)).posts.length).toBe(0);
    expect(app.accessibility(button("续时"))!.description).toBe("没有连上的实例，不需要续时");
  });
  test("an empty library says how to fill it", async () => {
    const app = await start("noRunners");
    expect(app.texts().some((t) => t.includes("没有找到模型清单"))).toBe(true);
  });
});

describe("idle release", () => {
  test("the last five minutes count down on the button, warn once, and a press resets them", async () => {
    const app = await start("urgent");
    expect(app.count("label:/^3:1\\d$/")).toBe(1);
    await app.clock!.runFor(20_000);
    expect((await seen(app)).notified.length).toBe(1);
    await app.press(button("续时"));
    await app.waitFor("已续时：闲置倒计时重新开始");
    expect(app.count("label:/^\\d:\\d\\d$/")).toBe(0);
  });
  test("the choice reaches the server and the settings", async () => {
    const app = await start("empty", { page: "connection" });
    await app.press("role:tab[60 分钟]");
    await app.clock!.runFor(500);
    expect((await seen(app)).posts[0]).toEqual({ path: "/api/config_idle", body: { idle_timeout_minutes: 60 } });
    expect((await seen(app)).settings).toMatchObject({ idleTimeoutMinutes: 60, unknownKey: "kept" });
    await app.press("role:tab[关闭]");
    await app.waitFor("关闭后会一直计费直到你手动释放（后台保活最多撑 24 小时）。");
  });
});

describe("account", () => {
  test("binding takes the pasted code, encoded or not, and never logs it", async () => {
    const app = await start("signedOut");
    await app.press(button("用 Google 账号登录"));
    await app.waitFor("粘贴授权码");
    expect((await seen(app)).opened).toEqual(["https://accounts.example.com/auth"]);
    await app.type("label:授权码", "wrong");
    await app.press(button("确认"));
    await app.waitFor("绑定失败：授权码无效");
    await app.type("label:授权码", "4%2Fgood-code");
    await app.press(button("确认"));
    await app.waitFor("已绑定 Google 账号");
    await app.waitFor("还没有实例");
    await app.press(button("日志"));
    await app.clock!.runFor(1000);
    expect(app.texts().join("\n")).not.toContain("good-code");
  });
  test("signing in can be passed by", async () => {
    const app = await start("signedOut");
    await app.press(button("先不登录，进入控制台"));
    await app.waitFor("仪表盘");
    expect(app.accessibility(button("唤醒 G4"))!.description).toBe("先登录 Google 账号");
  });
  test("signing out asks first", async () => {
    const app = await start("none");
    await app.press(button("账号"));
    await app.press("role:menuitem[退出账号]");
    await app.waitFor("退出 Google 账号？");
    await app.press(button("确认退出"));
    await app.waitFor("登录 Google 账号", { timeout: 5000 });
  });
});

describe("the rest of the window", () => {
  test("cleared logs come back with an undo", async () => {
    const app = await start("serving");
    await app.press(button("日志"));
    await app.waitFor("运行日志");
    const has = () => app.texts().some((t) => t.includes("已连接云端"));
    expect(has()).toBe(true);
    await app.press(button("清空日志"));
    expect(has()).toBe(false);
    await app.press(button("撤销"));
    expect(has()).toBe(true);
  });
  test("the local MCP starts by hand without a GPU", async () => {
    const app = await start("none");
    await app.press(button("MCP 桥：启动"));
    await app.waitFor("本机 MCP 桥已启动");
    expect((await seen(app)).bridge.filter((b) => b.startsWith("wake"))).toEqual([]);
    expect(app.count(button("MCP 桥：启动"))).toBe(0);
  });
  test("a newer release is announced and opens its page", async () => {
    const app = await start("serving");
    await app.clock!.runFor(3000);
    await app.press(button("新版本 9.0.0，查看更新说明"));
    expect((await seen(app)).opened).toEqual(["https://github.com/incredible404-rgb/Colab-yoga/releases/tag/v9.0.0"]);
  });
  test("the theme and the GPU are remembered", async () => {
    const app = await start("none");
    await app.press(button("切换到浅色"));
    await app.press(button("选择 GPU 型号"));
    await app.press("role:menuitemradio[H100]");
    await app.clock!.runFor(500);
    expect((await seen(app)).settings).toMatchObject({ consoleTheme: "light", wakeGPUChoiceV2: "H100" });
    expect(app.shows("唤醒 H100")).toBe(true);
  });
  test("addresses are saved as they are used", async () => {
    const app = await start("none", { page: "connection" });
    await app.clear("label:Tailscale Service 地址");
    await app.type("label:Tailscale Service 地址", "http://box.ts.net:443/v1/");
    await app.press(button("保存"));
    await app.waitFor("已保存接入地址");
    await app.clock!.runFor(500);
    expect((await seen(app)).settings.accessTailscaleURL).toBe("http://box.ts.net:443");
  });
});

test("a window with nothing going on does no work", async () => {
  const app = await start("none");
  await app.clock!.runFor(3000);
  const shown = () => app.workCounts().commits; // changes that reached the screen
  const before = shown();
  await app.clock!.runFor(20_000);
  expect(shown()).toBe(before);
});
