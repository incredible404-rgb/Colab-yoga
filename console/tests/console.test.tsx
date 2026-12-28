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
const barButton = (name: string) => `role:toolbar >> role:button[${name}]`;

describe("a session", () => {
  test("wakes, loads the last model, chats, and releases", async () => {
    const app = await start("none");
    expect(app.shows("还没有实例")).toBe(true);
    await app.press(barButton("唤醒 G4"));
    await app.waitFor("正在唤醒 G4");
    await app.waitFor("成功分配 G4 云端虚拟机！正在等待容器内核就绪…");
    await app.waitFor("实例已就绪，还没有模型", { timeout: 15_000 });
    expect((await seen(app)).settings.colabServerURL).toBe("https://7860-demo.colab.dev");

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
    expect((await seen(app)).opened).toContain("http://127.0.0.1:3427");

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
    await app.press(barButton("唤醒 G4"));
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
    await app.waitFor("正在重新部署后端");
    expect((await seen(app)).bridge).toContain("wake_start --gpu G4 --expect-endpoint=gpu-g4-s-asso1c0-3i88");
  });
});

describe("grabbing a machine", () => {
  test("asks until Colab gives one, says so, and goes on to deploy", async () => {
    const app = await start("none");
    await app.press(button("选择 GPU 型号"));
    await app.press("role:menuitem[/^一直抢 G4/]");
    await app.waitFor("正在抢 G4");
    await app.waitFor("第 1 次没抢到：没有可用的后端（503）。已接着申请。", { timeout: 10_000 });
    await app.waitFor("正在唤醒 G4", { timeout: 15_000 });
    expect((await seen(app)).notified).toEqual(["抢到 G4 了：已开始计费，正在部署服务端。"]);
    await app.waitFor("实例已就绪，还没有模型", { timeout: 15_000 });
    expect((await seen(app)).bridge).toContain("grab_start --gpu G4");
  });
  test("a failed wake offers it, and stopping is no failure", async () => {
    const app = await start("scarce");
    await app.press(barButton("唤醒 G4"));
    await app.waitFor("唤醒失败", { timeout: 10_000 });
    await app.press(button("一直抢 G4"));
    await app.waitFor("第 2 次没抢到：没有可用的后端（503）。已接着申请。", { timeout: 10_000 });
    await app.press(button("停止"));
    await app.waitFor("已停止抢机器");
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
  test("without a model list it says where one comes from, and tries again", async () => {
    const app = await start("noRunners");
    expect(app.texts().some((t) => t.includes("请在自己的 colab-gpu-llm-service 目录运行"))).toBe(true);
    await app.press(button("重试"));
    expect((await seen(app)).bridge.filter((b) => b === "model_init").length).toBe(2);
  });
});

describe("keep policy and idle release", () => {
  test("the last five minutes count down on the button, warn once, and a press resets them", async () => {
    const app = await start("urgent");
    expect(app.count("label:/^3:1\\d$/")).toBe(1);
    await app.clock!.runFor(20_000);
    expect((await seen(app)).notified.length).toBe(1);
    await app.press(button("续时"));
    await app.waitFor("已续时：闲置倒计时重新开始");
    expect(app.count("label:/^\\d:\\d\\d$/")).toBe(0);
  });
  test("keep card sets idle minutes, until time, and hold cap through the bridge", async () => {
    const app = await start("empty", { page: "connection" });
    await app.press("role:tab[闲置 60 分钟]");
    await app.clock!.runFor(500);
    expect((await seen(app)).bridge.some((b) => b.startsWith("keep idle") && b.includes("--minutes=60"))).toBe(true);
    expect((await seen(app)).posts[0]).toEqual({ path: "/api/config_idle", body: { idle_timeout_minutes: 60 } });
    expect((await seen(app)).settings).toMatchObject({ idleTimeoutMinutes: 60, unknownKey: "kept" });

    // Switch to `until` mode: top bar button becomes `续 1 小时`
    await app.press("role:tab[留到几点]");
    await app.press(button("再留 2 小时"));
    await app.clock!.runFor(500);
    expect(app.shows("续 1 小时")).toBe(true);

    // Switch to `hold` mode: top bar keep button explains why it is disabled
    await app.press("role:tab[一直留着]");
    await app.press(button("一直留着"));
    await app.clock!.runFor(500);
    expect(app.accessibility(button("续时"))!.description).toBe("已设为一直留着，不需要续时");
  });
  test("keeper reminder banner shows on dashboard and can be dismissed", async () => {
    const app = await start("reminder");
    await app.waitFor("GPU 将在约 10 分钟后释放");
    await app.press(button("继续留着"));
    await app.clock!.runFor(300);
    expect(app.shows("GPU 将在约 10 分钟后释放")).toBe(false);
  });
  test("H2: disconnected clock still computes until deadline from current Date.now() after 3h", async () => {
    const app = await start("none", { page: "connection" });
    await app.clock!.fastForward(3 * 3_600_000);
    await app.press("role:tab[留到几点]");
    await app.press(button("再留 2 小时"));
    await app.clock!.runFor(400);
    const keepCmd = (await seen(app)).bridge.find((b) => b.startsWith("keep until"));
    expect(keepCmd).toBeDefined();
    const untilSec = Number(/--until=(\d+)/.exec(keepCmd!)?.[1] ?? 0);
    const expectedSec = Math.floor(new Date("2026-01-01T17:00:00Z").getTime() / 1000);
    expect(Math.abs(untilSec - expectedSec)).toBeLessThan(120);
  });
});

describe("model rail: groups, folding, pinning, hiding, and manager", () => {
  test("groups multi-version models, folds with active status line, pins, and restores hidden versions", async () => {
    const app = await start("grouped");
    // Atlas-32B has 2 visible versions (q8 and strata; q4 is hidden)
    expect(app.shows("Atlas-32B")).toBe(true);
    expect(app.shows("2 个版本")).toBe(true);
    expect(app.shows("已隐藏 1 个版本")).toBe(true);

    // Fold the group: active Strata version stays visible in a single compact row
    await app.press(button("折叠 Atlas-32B"));
    await app.clock!.runFor(400);
    expect((await seen(app)).settings.collapsedGroups).toEqual(["atlas/atlas-32b-base"]);
    expect(app.shows("运行中")).toBe(true);

    // Unfold again
    await app.press(button("展开 Atlas-32B"));
    await app.clock!.runFor(400);

    // Open hidden tray and restore hidden Q4 version
    await app.press(button("查看已隐藏的模型"));
    await app.press(button("显示 Atlas-32B (Q4_K_M)"));
    await app.clock!.runFor(400);
    expect(app.shows("3 个版本")).toBe(true);
    expect((await seen(app)).settings.hiddenModels).toEqual([]);

    // Pin Cedar 14B via star button
    await app.press(button("置顶 Cedar 14B"));
    await app.clock!.runFor(400);
    expect((await seen(app)).settings.pinnedGroups).toContain(" cedar-14b");

    // Drag Birch-70B Q5 onto Cedar 14B -> reorders groups and adopts Cedar's pinned state
    await app.drag("text:Birch-70B Q5", "text:Cedar 14B");
    await app.clock!.runFor(400);
    const afterDrag = await seen(app);
    expect(afterDrag.settings.groupOrder).toEqual(["atlas/atlas-32b-base", "birch/birch-70b", " cedar-14b"]);
    expect(afterDrag.settings.pinnedGroups).toContain("birch/birch-70b");
  });

  test("model manager inspects a Hugging Face link, adds a variant, and restores a removed built-in model", async () => {
    const app = await start("grouped");
    await app.press(button("管理"));
    await app.waitFor("管理模型");
    await app.waitFor("Oak 9B");

    // Inspect a Hugging Face link and add the recommended Q8_0 variant
    await app.type("label:模型链接", "https://huggingface.co/Community/Delta-24B-GGUF");
    await app.press(button("检查"));
    await app.waitFor("按 G4 的 96 GB 显存算");
    await app.press(button("添加"));
    await app.waitFor("已加入 Delta-24B Q8_0，在左栏加载");
    const calls = await seen(app);
    expect(calls.bridge.some((b) => b.startsWith("model_add --choice=q8_0"))).toBe(true);
    expect(app.shows("Delta-24B Q8_0")).toBe(true);

    // Reopen manager and restore removed built-in model Oak 9B
    await app.press(button("管理"));
    await app.waitFor("管理模型");
    await app.press(button("放回 Oak 9B"));
    await app.waitFor("已放回 Oak 9B");
    expect(app.shows("Oak 9B")).toBe(true);
  });
});

describe("credits expiry and arrivals", () => {
  test("bill card shows expiry summary, opens 每一批, and saves new arrival dates", async () => {
    const app = await start("grouped");
    expect(app.texts().some((t) => t.includes("最先到期 210.50 CU"))).toBe(true);
    expect(app.texts().some((t) => t.includes("想在到期前全部用完"))).toBe(true);

    await app.press(button("每一批"));
    await app.waitFor("每一批算力的到期日");
    await app.press(button("写到账日"));
    await app.waitFor("保存到账日");
    await app.press(button("保存到账日"));
    await app.waitFor("已记下到账日");
    expect((await seen(app)).bridge.some((b) => b.startsWith("credits --lot="))).toBe(true);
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
    expect(app.texts().some((t) => t.includes("G4 每小时约 12 CU，也就是约 1.2 美元"))).toBe(true);
    await app.press(button("先不登录，进入控制台"));
    await app.waitFor("仪表盘");
    expect(app.accessibility(barButton("唤醒 G4"))!.description).toBe("先登录 Google 账号");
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
  test("the local MCP starts and stops by hand without a GPU", async () => {
    const app = await start("none", { page: "connection" });
    await app.press(button("启动本机 MCP"));
    await app.waitFor("已启动，云端的模型可以用这台电脑了");
    await app.press(button("停止本机 MCP"));
    await app.waitFor("没有打开");
    expect((await seen(app)).bridge.filter((b) => b.includes("wake"))).toEqual([]);
    await app.clear("label:默认文件夹");
    await app.type("label:默认文件夹", "C:/nowhere");
    await app.press(button("保存默认文件夹"));
    await app.waitFor("没有这个文件夹：C:/nowhere");
    await app.clear("label:默认文件夹");
    await app.type("label:默认文件夹", "C:/我的 文件");
    await app.press(button("保存默认文件夹"));
    await app.waitFor("已保存默认文件夹");
    // Whatever a folder is called, no part of it is on a command line as it is.
    expect((await seen(app)).bridge.at(-1)).toMatch(/^mcp_folder --hex=433a2fe68891e79a8420e69687e4bbb6$/);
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
  test("the address for other devices is saved as it is used", async () => {
    const app = await start("none", { page: "connection" });
    await app.clear("label:Tailscale 地址");
    await app.type("label:Tailscale 地址", "http://box.ts.net:443/v1/");
    await app.press(button("保存 Tailscale 地址"));
    await app.waitFor("已保存 Tailscale 地址");
    await app.clock!.runFor(500);
    expect((await seen(app)).settings.accessTailscaleURL).toBe("http://box.ts.net:443");
  });
});

describe("ways in", () => {
  test("a port that is taken is said where it matters, and the tailnet stands in", async () => {
    const app = await start("localTaken");
    await app.clock!.runFor(3000);
    await app.press(button("网页对话：打开"));
    expect((await seen(app)).opened).toEqual(["http://llm.example.ts.net:443"]);
    expect(app.texts().some((t) => t.startsWith("端口 3427 被其他程序占用"))).toBe(true);
  });
  test("agents are added and removed by their own commands, once there is something to add", async () => {
    const app = await start("agents");
    await app.press(button("Agent：接入…"));
    await app.waitFor("本机 MCP 已就绪 · 7 个工具");
    await app.press(button("Claude Code：添加"));
    await app.waitFor("已接到 Claude Code，重新打开客户端后可用");
    await app.press(button("Claude Code：移除"));
    await app.waitFor("已从 Claude Code 移除");
    await app.press(button("Codex：复制启动命令"));
    await app.press("role:switch[允许 agent 唤醒和释放]");
    await app.clock!.runFor(300);
    const { bridge, copied, settings } = await seen(app);
    expect(bridge.filter((b) => b.startsWith("agents"))).toEqual(["agents look", "agents add claude", "agents remove claude"]);
    expect(copied[0]).toContain("model_providers.colab.base_url=http://127.0.0.1:3427/v1");
    expect(settings.agentsMayWakeAndRelease).toBe(true);
  });
  test("with no agent installed, only what is copied by hand is offered", async () => {
    const app = await start("serving");
    await app.press(button("Agent：接入…"));
    await app.waitFor("本机 MCP 已就绪 · 7 个工具");
    expect([app.count(button("Claude Code：添加")), app.count(button("OpenCode：复制配置"))]).toEqual([0, 1]);
  });
});

describe("what failed stays in sight", () => {
  test("a release that is not known to have gone through is on every page", async () => {
    const app = await start("releaseFails");
    await app.press(barButton("释放"));
    await app.press(`role:alertdialog >> ${button("释放")}`);
    await app.waitFor("释放未完成：仍有 1 台实例，每小时扣 10.05 CU。", { timeout: 10_000 });
    await app.press("role:tab[外观]");
    await app.waitFor("释放未完成：仍有 1 台实例，每小时扣 10.05 CU。");
    await app.press(button("知道了"));
    expect(app.shows("释放未完成：仍有 1 台实例，每小时扣 10.05 CU。")).toBe(false);
  });
  test("a keep-alive that did not get through offers another try", async () => {
    const app = await start("controlFails");
    await app.press(button("续时"));
    await app.waitFor("续时没成功，倒计时还在走：云端忙");
    expect(app.accessibility(barButton("续时"))).toBeTruthy();
  });
});

describe("the look", () => {
  test("a style, a background and an accent are worn at once and remembered", async () => {
    const app = await start("none", { page: "look" });
    await app.press("role:radio[样式：暖灰]");
    await app.clock!.runFor(1500);
    await app.press("role:radio[墨黑]");
    await app.press("role:radio[绿]");
    await app.clock!.runFor(1500);
    expect((await seen(app)).settings.appearance).toEqual({ style: "warm", canvas: { dark: "#0C0C0E" }, accent: "#3FB68B" });
    await app.press("role:tab[浅色]");
    await app.clock!.runFor(1500);
    expect((await seen(app)).settings.consoleTheme).toBe("light");
    await app.press(button("恢复默认"));
    await app.clock!.runFor(1500);
    expect((await seen(app)).settings.appearance).toEqual({ style: "black" });
  });
  test("a color that is none is said, and nothing changes", async () => {
    const app = await start("none", { page: "look" });
    await app.clear("label:自定义强调色");
    await app.type("label:自定义强调色", "red");
    await app.press(button("用这个强调色"));
    await app.waitFor("这个颜色认不出来，写成 #4C7DFF 这样的六位。");
  });
});

describe("1.0 features (F1–F6, N2, N3)", () => {
  test("F1 & F2: billing breakdown, 7-day pace suffix, and 往次 popover with native <Plot>", async () => {
    const app = await start("billing10");
    await app.clock!.runFor(2000);
    const all = app.texts().join("\n");
    expect(all).toContain("准备和加载");
    expect(all).toContain("闲置");
    expect(all).toContain("近 7 天平均");

    await app.press(button("往次"));
    await app.waitFor("往次用量");
    const pop = app.texts().join("\n");
    expect(pop).toContain("近 7 天");
    expect(pop).toContain("≥ 11.50 CU");
    expect(pop).toContain("从装上 1.0 起记录，只存在这台电脑。");
    expect(app.count("label:近 7 天算力构成柱图")).toBe(1);
  });

  test("F2 idle summary & 0.9 missing-field parity", async () => {
    const idle = await start("idleHistory");
    await idle.clock!.runFor(1000);
    expect(idle.texts().some((t) => t.includes("用了 23.94 CU。闲置到点，自动释放。"))).toBe(true);
    expect(idle.count(button("往次"))).toBe(1);

    // Pre-1.0 server without `use` and without `history.json` renders no UsageSection at all.
    const legacy = await start("serving");
    expect(legacy.count(button("往次"))).toBe(0);
    expect(legacy.texts().some((t) => t.includes("准备和加载"))).toBe(false);
  });

  test("F3: stuck model shows danger badge, advice, and reloads on click", async () => {
    const app = await start("stuck");
    await app.clock!.runFor(1000);
    expect(app.shows("没有反应")).toBe(true);
    expect(app.shows("模型没有反应")).toBe(true);
    expect(app.shows("进程还在，但 30 秒没有应答。可以重新加载它，或换一个。")).toBe(true);
    await app.press(button("重新加载"));
    await app.clock!.runFor(500);
    expect((await seen(app)).posts.some((p) => p.path === "/api/load_model")).toBe(true);
  });

  test("F5: startup shows cached ledger balance with timestamp before account responds", async () => {
    const app = await start("staleBalance");
    await app.clock!.runFor(800);
    expect(app.shows("1,284.60 CU")).toBe(true);
    expect(app.texts().some((t) => t.includes("读到的余额"))).toBe(true);
  });

  test("F6: Connection card saves wakeLoadLast, passes --load on fresh wake, and allows cancelling load", async () => {
    const app = await start("none", { page: "connection" });
    expect(app.shows("服务就绪后")).toBe(true);
    expect(app.shows("等我选模型")).toBe(true);
    expect(app.shows("加载上次的模型")).toBe(true);
    expect(app.shows("Atlas 32B")).toBe(true);

    await app.press("role:tab[/加载上次的模型/]");
    await app.clock!.runFor(400);
    expect((await seen(app)).settings.wakeLoadLast).toBe(true);

    await app.press(barButton("唤醒 G4"));
    await app.waitFor("唤醒中…");
    expect((await seen(app)).bridge).toContain("wake_start --gpu G4 --expect-endpoint= --load atlas-32b");

    // Once awake and auto-loading, switching to Dashboard exposes 取消加载
    await app.press("role:tab[仪表盘]");
    await app.waitFor("取消加载", { timeout: 15_000 });
    await app.press(button("取消加载"));
    await app.waitFor("已取消加载");
    expect((await seen(app)).posts.some((p) => p.path === "/api/unload_model")).toBe(true);
  });

  test("N1: mod+k opens CommandPalette, searches hidden models, and runs commands safely", async () => {
    const app = await start("grouped");
    await app.keyboard.press("mod+k");
    await app.waitFor("输入命令或模型名");
    // Hidden version Atlas-32B (Q4_K_M) is still reachable via the palette
    await app.type("label:搜索命令", "Q4_K_M");
    await app.waitFor("切换到 Atlas-32B (Q4_K_M)");
    await app.keyboard.press("enter");
    // Switching goes through askSwitch confirmation dialog rather than firing blindly
    await app.waitFor("切换到 Atlas-32B (Q4_K_M)？");
    await app.press(button("取消"));
    await app.clock!.runFor(200);
    expect((await seen(app)).posts.length).toBe(0);

    // Shortcut toggles logs drawer directly even while palette is closed
    await app.keyboard.press("mod+l");
    await app.waitFor("运行日志");
  });

  test("N3: dropping a Hugging Face link onto the window opens ModelManager and inspects it", async () => {
    const app = await start("grouped");
    await app.dropFiles("role:toolbar", ["https://huggingface.co/Community/Delta-24B-GGUF"]);
    await app.waitFor("管理模型");
    await app.waitFor("按 G4 的 96 GB 显存算");
  });
});

test("a window with nothing going on does no work", async () => {
  const app = await start("none");
  await app.clock!.runFor(3000);
  const shown = () => app.workCounts().commits;
  const before = shown();
  await app.clock!.runFor(20_000);
  expect(shown()).toBe(before);
});
