// Colab-yoga is a management console for a Colab GPU that serves the owner's LLMs to the web UI,
// Magpie and MCP: what it costs, which model runs, and whether each way in works. It lives in the
// tray; the window is opened on demand and closing it gives its memory back.

import { effect, mount, signal } from "nsh";
import { Application, Tray, Window } from "nsh/desktop";
import process from "process";
import trayHeldIcon from "./resources/tray-held.png";
import trayIcon from "./resources/tray.png";
import { Store } from "./src/context";
import { thousands } from "./src/core/format";
import { systemHost } from "./src/core/systemHost";
import { Shell } from "./src/pages/Shell";
import { type Console, createConsole } from "./src/store";

/** The tray's hint: which build this is (its version says nsh), and the two numbers that matter. */
function trayTip(c: Console): string {
  const a = c.account();
  const name = `Colab-yoga ${c.host.version}`.trim();
  const w = c.wake();
  if (w?.grab) {
    const state = w.grab.stopping ? "正在停止抢机器" : w.grab.tries > 0 ? `正在抢 ${w.gpu} · ${w.grab.tries} 次` : `正在抢 ${w.gpu}…`;
    return `${name} · ${state}`;
  }
  if (!a.known) return name;
  if (!a.loggedIn) return `${name} · 未绑定 Google 账号`;
  const billing = a.active > 0 ? `计费中 ${c.rate().rate.toFixed(2)} CU/h` : "不在计费";
  const held = a.active > 0 && c.kept().mode === "hold" ? " · 一直留着" : "";
  return `${name} · ${billing} · 余额 ${thousands(c.balance())} CU${held}`;
}

/** The tray, and what brings the window back or ends the app. */
function live(c: Console): void {
  const show = () => {
    c.touchClock();
    c.shown.set(true);
    Window.get("main")?.focus();
  };
  const quit = () => void c.quit(() => Application.quit());
  // On Windows, single-instance relaunches emit `reopen` before `secondInstance`, so listening
  // only to `secondInstance` lets keeper `--background` reminder launches stay quiet in the tray.
  if (c.host.os === "windows") {
    Application.on("secondInstance", ({ args }) => {
      if (args.includes("--background")) void c.checkReminders();
      else show();
    });
  } else {
    Application.on("reopen", show);
  }
  Application.on("quitRequest", quit);
  effect(() => {
    const held = c.account().active > 0 && c.kept().mode === "hold";
    Tray.set({
      icon: held ? trayHeldIcon : trayIcon,
      tooltip: trayTip(c),
      onClick: show,
      menu: [
        { label: "打开 Colab-yoga", onSelect: show },
        { label: "打开网页对话", disabled: !c.tsURL(), onSelect: c.openWeb },
        {
          label: c.kept().mode === "until" && c.machine() ? "续 1 小时" : "续时",
          disabled: (c.kept().mode === "hold" && !!c.machine()) || (!c.connected() && c.kept().mode !== "until"),
          onSelect: () => (c.kept().mode === "until" ? c.extendUntilHour() : void c.touch()),
        },
        {
          label: "释放全部实例…",
          onSelect: () => {
            show();
            c.askRelease();
          },
        },
        { type: "separator" },
        { label: "退出（GPU 由后台保活照常管理）", onSelect: quit },
      ],
    });
  });
}

const ready = signal<Console | null>(null);

function App() {
  effect(() => {
    const c = ready();
    if (c) live(c);
  });
  return (
    <Window
      id="main"
      title="Colab-yoga"
      defaultSize={{ width: 1360, height: 860 }}
      minSize={{ width: 1000, height: 640 }}
      defaultMode="maximized"
      restoreBounds
      open={ready()?.shown() ?? false}
      onOpenChange={(e) => {
        ready()?.shown.set(e.open);
        if (!e.open) void ready()?.trayHint();
      }}
    >
      {() => <Store.Provider value={ready()}><Shell /></Store.Provider>}
    </Window>
  );
}

mount(App);

const c = await createConsole(await systemHost(import.meta.url));
if (process.env.COLAB_YOGA_BACKGROUND === "1") c.shown.set(false);
await c.host.writeFile(`${c.host.paths.configDir}/install.json`, `${JSON.stringify({ appDir: c.host.paths.appDir }, null, 2)}\n`)
  .catch((e: unknown) => console.warn(`install.json: ${String(e)}`));
ready.set(c);
await c.start();
