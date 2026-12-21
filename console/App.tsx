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

/** The tray's hint keeps to the two numbers that matter. */
function trayTip(c: Console): string {
  const a = c.account();
  if (!a.known) return "Colab-yoga";
  if (!a.loggedIn) return "Colab-yoga · 未绑定 Google 账号";
  const billing = a.active > 0 ? `计费中 ${c.rate().rate.toFixed(2)} CU/h` : "不在计费";
  return `Colab-yoga · ${billing} · 余额 ${thousands(c.balance())} CU`;
}

function Running(props: { console: Console }) {
  const c = props.console;
  const show = () => {
    c.shown.set(true);
    Window.get("main")?.focus();
  };
  const quit = () => {
    // The runtime ends its processes with the app, and a wake cut off halfway may leave a GPU
    // assigned with nobody keeping it.
    if (!c.wake()) return Application.quit();
    show();
    c.askQuit(() => Application.quit());
  };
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
  return (
    <Window
      id="main"
      open={c.shown()}
      onOpenChange={(e) => {
        c.shown.set(e.open);
        if (!e.open) void c.trayHint();
      }}
    >
      <Store.Provider value={c}><Shell /></Store.Provider>
    </Window>
  );
}

const ready = signal<Console | null>(null);

function App() {
  return <If when={ready()}>{(c) => <Running console={c()} />}</If>;
}

mount(App);

const c = await createConsole(await systemHost(import.meta.url));
// Where this copy runs from, so colab-gpu-llm-service can find an unzipped package.
await c.host.writeFile(`${c.host.paths.configDir}/install.json`, `${JSON.stringify({ appDir: c.host.paths.appDir }, null, 2)}\n`);
ready.set(c);
await c.start();
