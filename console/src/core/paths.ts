// Where the install, its config and the files of the other layers are.

export type Os = "windows" | "macos";

export interface Paths {
  /** The install: the app, runtime/, site-packages/, bridge/, server/. */
  appDir: string;
  configDir: string;
  settings: string;
  keeper: string;
  /** The official balance as the keeper samples it (colab_yoga_bridge.py ledger_observe). */
  ledger: string;
  /** Completed session history written by the bridge (read-only by the console). */
  history: string;
  /** Per-machine keep policy (bridge keep / keep_policy.py). */
  keep: string;
  /** Keeper-emitted reminders about a running machine. */
  reminders: string;
  /** The bridge's worker that runs or ran last (worker.ts): who it is, what it said, and where its id
   * goes to stop a grab. */
  worker: string;
  workerLog: string;
  workerStop: string;
  /** The server's control token, written by the bridge (wake, discover_url). */
  token: string;
  /** Local server/colab_yoga_server.py path for reading SERVER_VERSION. */
  serverPy: string;
  /** Runner scripts with real keys, exported by colab-gpu-llm-service's colab_kernel.py. Never
   * part of a release package. The first that exists is used, in the order of
   * resolve_runners_path in bridge/colab_yoga_bridge.py. */
  runners: string[];
}

export type Env = Record<string, string>;

const RUNNERS = "colab_kernel_runners.json";

/** Forward slashes on both systems: every Windows call the console makes takes them. */
export const slashes = (p: string): string => p.replace(/\\/g, "/").replace(/\/+$/, "");
export const parent = (p: string): string => p.slice(0, Math.max(0, p.lastIndexOf("/")));

export function localDir(os: Os, home: string, env: Env): string {
  if (env.LOCALAPPDATA) return slashes(env.LOCALAPPDATA);
  return `${slashes(home)}/${os === "macos" ? "Library/Application Support" : "AppData/Local"}`;
}

/** The folder that holds the app, from the URL of a module in its package: `<dir>/nsh/App.tsx` on
 * Windows, `<dir>/Colab-yoga.app/Contents/Resources/…` on macOS. "" for one that is served. */
export function packageDir(moduleUrl: string): string {
  if (!moduleUrl.startsWith("file:///")) return "";
  const path = decodeURIComponent(moduleUrl.slice(/^file:\/\/\/[A-Za-z]:/.test(moduleUrl) ? 8 : 7));
  const bundle = /^(.*)\/[^/]+\.app\/Contents\//.exec(path);
  if (bundle) return bundle[1]!;
  const at = path.lastIndexOf("/nsh/");
  return at < 0 ? "" : path.slice(0, at);
}

export function standardInstall(local: string): string {
  return `${local}/Programs/Colab-yoga`;
}

export function pathsFor(local: string, appDir: string, env: Env): Paths {
  const cfg = `${local}/Colab-yoga`;
  const runners = [`${appDir}/${RUNNERS}`, `${cfg}/${RUNNERS}`, `${standardInstall(local)}/${RUNNERS}`];
  if (env.COLAB_YOGA_DIR) runners.unshift(`${slashes(env.COLAB_YOGA_DIR)}/${RUNNERS}`);
  if (env.COLAB_YOGA_RUNNERS) runners.unshift(slashes(env.COLAB_YOGA_RUNNERS));
  return {
    appDir,
    configDir: cfg,
    settings: `${cfg}/settings.json`,
    keeper: `${cfg}/keeper.json`,
    ledger: `${cfg}/ledger.json`,
    history: `${cfg}/history.json`,
    keep: `${cfg}/keep.json`,
    reminders: `${cfg}/reminders.json`,
    worker: `${cfg}/grab.json`,
    workerLog: `${cfg}/grab.log`,
    workerStop: `${cfg}/grab.stop`,
    token: `${cfg}/server_token.json`,
    serverPy: `${appDir}/server/colab_yoga_server.py`,
    runners,
  };
}

/** A path as the system's own programs and the user write it. */
export const native = (os: Os, p: string): string => (os === "windows" ? p.replace(/\//g, "\\") : p);
