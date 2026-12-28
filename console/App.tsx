// Colab-yoga is a management console for a Colab GPU that serves the owner's LLMs to the web UI and
// to agents: what it costs, which model runs, and whether each way in works. It lives in the tray;
// the window is opened on demand and closing it gives its memory back.

import { effect, mount, signal } from "nsh";
import { Application, Tray, Window } from "nsh/desktop";
import process from "process";
import trayIcon from "./resources/tray.png";
import trayHeldIcon from "./resources/tray-held.png";
import warmIcon from "./resources/tray-warm.png";
import warmHeldIcon from "./resources/tray-warm-held.png";
import { serveAgents } from "./src/agents";
import { Store } from "./src/context";
import { systemHost } from "./src/core/systemHost";
import { type TrayInput, trayKeepSubmenuItems, traySignature, trayStatusLine, trayTooltip } from "./src/core/tray";
import { Shell } from "./src/pages/Shell";
import { type Console, createConsole } from "./src/store";

/** From the installer: go, a new build is to take this one's place (close_consoles in tools/install.py). */
const HAND_OVER = "--hotswap";
/** From the keeper: be there, without a window. */
const BACKGROUND = "--background";

function trayInput(c: Console): TrayInput {
  const a = c.account();
  const w = c.wake();
  return {
    version: c.host.version,
    accountKnown: a.known,
    loggedIn: a.loggedIn,
    active: a.active,
    hasMachine: !!c.machine(),
    balance: c.balance(),
    rate: c.rate().rate,
    wakeGpu: w ? w.gpu : null,
    wakeGrab: !!w?.grab,
    grabTries: w?.grab?.tries ?? 0,
    grabStopping: !!w?.grab?.stopping,
    kept: c.kept(),
    reporting: !!c.live(),
    serverIdleMin: c.live()?.idle_timeout_minutes ?? 0,
    idleRemainingSec: c.idleRemaining(),
    connected: c.connected(),
    releasing: c.releasing(),
    unconfirmed: c.billingUnconfirmed() && (c.accountFailures() > 0 || a.active > 0),
    unpriced: c.unpriced(),
    keepPending: c.keepPending(),
    warm: c.look().style === "warm",
    nowMs: c.now(),
  };
}

/** The tray, and what brings the window back or ends the app. Menu rebuilds only when its
 * rendered text/checked/enabled state actually changes (minute-level cadence). */
function live(c: Console): void {
  const show = () => {
    c.touchClock();
    c.shown.set(true);
    Window.get("main")?.focus();
  };
  const quit = () => c.quit(() => Application.quit());
  if (c.host.os === "windows") {
    Application.on("secondInstance", ({ args }) => {
      if (args.includes(HAND_OVER)) c.handOver(() => Application.quit());
      else if (args.includes(BACKGROUND)) void c.checkReminders();
      else show();
    });
  } else {
    Application.on("reopen", show);
  }
  Application.on("quitRequest", quit);

  let lastSig = "";
  effect(() => {
    const input = trayInput(c);
    const sig = traySignature(input);
    if (sig === lastSig) return;
    lastSig = sig;
    const hasMachine = input.hasMachine ?? input.active > 0;
    const held = hasMachine && input.kept.mode === "hold";
    const isUntil = hasMachine && input.kept.mode === "until";
    Tray.set({
      icon: input.warm ? (held ? warmHeldIcon : warmIcon) : held ? trayHeldIcon : trayIcon,
      tooltip: trayTooltip(input),
      onClick: show,
      menu: [
        { label: trayStatusLine(input), disabled: true },
        {
          label: "留多久",
          submenu: trayKeepSubmenuItems(input).map((item) =>
            item.minutes !== null
              ? { label: item.label, checked: item.checked, onSelect: () => c.setIdle(item.minutes!) }
              : {
                  label: item.label,
                  onSelect: () => {
                    show();
                    c.page.set("connection");
                  },
                },
          ),
        },
        { type: "separator" },
        { label: "打开 Colab-yoga", onSelect: show },
        { label: "打开网页对话", onSelect: c.openWeb },
        {
          label: isUntil ? "续 1 小时" : "续时",
          disabled: held || (!input.connected && !isUntil),
          onSelect: () => (isUntil ? c.extendUntilHour() : void c.touch()),
        },
        {
          label: "释放全部实例…",
          onSelect: () => {
            show();
            c.askRelease();
          },
        },
        { type: "separator" },
        { label: "退出", onSelect: quit },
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
      onModeChange={(e) => ready()?.minimized.set(e.minimized)}
      onFocusChange={(e) => ready()?.focused.set(e.focused)}
      onOpenChange={(e) => {
        ready()?.shown.set(e.open);
        if (!e.open) void ready()?.trayHint();
      }}
    >
      {() => <Store.Provider value={ready()}><Shell /></Store.Provider>}
    </Window>
  );
}

const { args } = Application.launch();
if (args.includes(HAND_OVER)) {
  Application.quit(); // nothing was running to hand over
} else {
  mount(App);
  const c = await createConsole(await systemHost(import.meta.url));
  if (args.includes(BACKGROUND) || process.env.COLAB_YOGA_BACKGROUND === "1") c.shown.set(false);
  await c.host.writeFile(`${c.host.paths.configDir}/install.json`, `${JSON.stringify({ appDir: c.host.paths.appDir }, null, 2)}\n`)
    .catch((e: unknown) => console.warn(`install.json: ${String(e)}`));
  ready.set(c);
  void serveAgents(c);
  await c.start();
}
