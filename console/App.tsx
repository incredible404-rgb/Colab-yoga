// Colab-yoga is a management console for a Colab GPU that serves the owner's LLMs to the web UI,
// Magpie and MCP: what it costs, which model runs, and whether each way in works. It lives in the
// tray; the window is opened on demand and closing it gives its memory back.

import { effect, mount, signal } from "nsh";
import { Application, Tray, Window } from "nsh/desktop";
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
  if (!a.known) return name;
  if (!a.loggedIn) return `${name} · 未绑定 Google 账号`;
  const billing = a.active > 0 ? `计费中 ${c.rate().rate.toFixed(2)} CU/h` : "不在计费";
  return `${name} · ${billing} · 余额 ${thousands(c.balance())} CU`;
}

/** The tray, and what brings the window back or ends the app. */
function live(c: Console): void {
  const show = () => {
    c.shown.set(true); // a window that opens comes to the front by itself
    Window.get("main")?.focus();
  };
  const quit = () => void c.quit(() => Application.quit());
  Application.on("reopen", show); // a second launch, from the Start menu or a shortcut
  Application.on("quitRequest", quit);
  effect(() => {
    Tray.set({
      icon: trayIcon,
      tooltip: trayTip(c),
      onClick: show,
      menu: [
        { label: "打开 Colab-yoga", onSelect: show },
        { label: "打开网页对话", disabled: !c.tsURL(), onSelect: c.openWeb },
        { label: "续时", disabled: !c.connected(), onSelect: () => void c.touch() },
        {
          label: "释放全部实例…",
          // Never from the tray directly: it shows the window and its confirmation.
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
  // Declared from the start and closed until there is something to show: a root that declares no
  // window is given an empty one.
  return (
    <Window
      id="main"
      title="Colab-yoga"
      // Here rather than in nsh.json, whose window settings hold for the first opening only.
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
// Where this copy runs from, so colab-gpu-llm-service can find an unzipped package.
// Best effort: the console works without it.
await c.host.writeFile(`${c.host.paths.configDir}/install.json`, `${JSON.stringify({ appDir: c.host.paths.appDir }, null, 2)}\n`)
  .catch((e: unknown) => console.warn(`install.json: ${String(e)}`));
ready.set(c);
await c.start();
