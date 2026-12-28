// The console's window over the stand-in host. A test picks the scene through the app's storage
// and reads what the console asked for from the same place.

import { effect, mount, signal, Storage } from "nsh";
import { Window } from "nsh/desktop";
import { Store } from "../src/context";
import { Shell } from "../src/pages/Shell";
import type { Mode } from "../src/core/look";
import { type Console, createConsole, type Page } from "../src/store";
import { fakeHost, type SceneName } from "./fakeHost";

const ready = signal<Console | null>(null);

mount(() => (
  <Window id="main" title="Colab-yoga">
    {() => <If when={ready()}>{(c) => <Store.Provider value={c()}><Shell /></Store.Provider>}</If>}
  </Window>
));

const { host, files, calls } = fakeHost(((await Storage.getItem("scene")) ?? "none") as SceneName);
const settings = JSON.parse(files.get(host.paths.settings)!);
files.set(host.paths.settings, JSON.stringify({ ...settings, appearance: JSON.parse((await Storage.getItem("look")) ?? "{}"), consoleTheme: ((await Storage.getItem("theme")) ?? "dark") as Mode }));
const c = await createConsole(host);
c.page.set(((await Storage.getItem("page")) ?? "dashboard") as Page);
ready.set(c);
await c.start();

const publish = () => void Storage.setItem("seen", JSON.stringify({ ...calls, settings: JSON.parse(files.get(host.paths.settings)!) }));
effect(() => {
  c.now();
  c.logs();
  c.toasts();
  c.status();
  publish();
});
setInterval(publish, 250);
