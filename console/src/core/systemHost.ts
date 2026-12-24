// The real Host: files, the network, the bridge's Python and the system's shell.

import fs from "fs/promises";
import { appInfo, Clipboard, Notifications, openUrl } from "nsh";
import os from "os";
import process from "process";
import { findProvider, type MagpieProbe, noMagpie, type Reply } from "./access";
import { type BridgeCommand, type Host, shortError } from "./host";
import { type Json, parseObject, str } from "./json";
import { localDir, native, type Os, packageDir, pathsFor, slashes, standardInstall } from "./paths";
import { RELEASES, tagIn } from "./update";

const code = (e: unknown): string => String((e as { code?: unknown } | null)?.code ?? "");

async function exists(path: string): Promise<boolean> {
  return fs.exists(path);
}

/** Starts `fn` with no component around it. The runtime ends a process with the component whose
 * code started it, and a wake or a model load goes on when the window that asked for it closes. */
const atRoot = (() => {
  const jobs: (() => void)[] = [];
  let ring = () => {};
  void (async () => {
    for (;;) {
      await new Promise<void>((resolve) => (ring = resolve));
      while (jobs.length) jobs.shift()!();
    }
  })();
  return <T>(fn: () => Promise<T>): Promise<T> =>
    new Promise<T>((resolve, reject) => {
      jobs.push(() => void fn().then(resolve, reject));
      ring();
    });
})();

/** A wake takes a few minutes at most; past this its process is ended. */
const WAKE_LIMIT = 15 * 60_000;

/** Every word of a command line that goes through the shell. The console's own words are fixed;
 * this holds for what came from outside (an authorization code, a typed address). */
function plainWord(word: string): string {
  if (!/^[\w\-.:/~+=@[\]]+$/.test(word)) throw new Error("参数里有不允许的字符"); // not which: it may be a secret
  return word;
}

export async function systemHost(moduleUrl: string): Promise<Host> {
  const system: Os = process.platform === "macos" ? "macos" : "windows";
  const home = slashes(os.homedir());
  const env = process.env;
  const local = localDir(system, home, env);
  const beside = packageDir(moduleUrl);
  const bundled = beside !== "" && (await exists(`${beside}/bridge/colab_yoga_bridge.py`));
  // A build run from the source tree has no bridge beside it: it uses the standard install's.
  const paths = pathsFor(local, bundled ? beside : standardInstall(local), env);
  // Any of them holds for plain http too, as the runtime's client reads them.
  const proxied = ["ALL_PROXY", "all_proxy", "HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy"].some((name) => env[name]);

  // The runtime starts only programs its manifest names, and the bundled Python is wherever the
  // package was unpacked. The system's shell is named there and starts it by a path relative to
  // the install, so no part of that folder's name is ever on a command line.
  const shell = (cwd: string, words: string[], timeoutMs?: number) => {
    const args = words.map(plainWord);
    const options = { cwd, timeoutMs };
    return system === "windows"
      ? { command: "cmd", args: ["/d", "/c", ...args.slice(0, 1).map((w) => w.replace(/\//g, "\\")), ...args.slice(1)], options }
      : { command: "/bin/sh", args: ["-c", 'exec "$@"', "sh", ...args], options };
  };
  const python = system === "windows" ? "runtime/python.exe" : "./runtime/bin/python3";
  // -s: the macOS runtime is a full CPython that would otherwise put the user's own
  // site-packages ahead of the pinned ones (the Windows embeddable build never reads them).
  const bridgeWords = (command: BridgeCommand, args: string[]) =>
    [python, "-s", "-X", "utf8", "bridge/colab_yoga_bridge.py", command, ...args];

  const readFile = async (path: string) => {
    try {
      const [text, stat] = await Promise.all([fs.readFile(path, "utf8"), fs.stat(path)]);
      return { text, modifiedAt: stat.mtimeMs };
    } catch (e) {
      if (code(e) === "ENOENT") return null;
      throw e;
    }
  };

  const bridge: Host["bridge"] = (command, args, timeoutMs) =>
    atRoot(async () => {
      const run = shell(paths.appDir, bridgeWords(command, args), timeoutMs);
      const out = await process.run(run.command, run.args, run.options);
      const last = out.stdout.trimEnd().split("\n").findLast((l) => /^\s*\{.*\}\s*$/.test(l));
      if (last) return parseObject(last);
      throw new Error(`bridge gave no JSON: ${(out.stderr || out.stdout).trim().slice(-300)}`);
    });

  const getOne = async (url: string): Promise<Reply> => {
    const abort = new AbortController();
    const timer = setTimeout(() => abort.abort(), 4000);
    try {
      const r = await fetch(url, { signal: abort.signal });
      return { status: r.status, body: await r.text() };
    } catch (e) {
      return { error: abort.signal.aborted ? "超时" : shortError(e) };
    } finally {
      clearTimeout(timer);
    }
  };

  const defaultMcpRoot = async () => {
    const file = await readFile(`${home}/.config/colab-cli/local-mcp.json`).catch(() => null);
    try {
      if (file) return str(parseObject(file.text), "cwd") || native(system, `${home}/Documents`);
    } catch {
      // Not ours and only a default: an unreadable file is the same as none.
    }
    return native(system, `${home}/Documents`);
  };

  let gateway: { at: number; installed: boolean; up: boolean | null } | null = null;
  const magpieCommand = async () => {
    if (gateway && Date.now() - gateway.at < 60_000) return gateway;
    const bin = `${home}/.local/bin`;
    const own = await exists(`${bin}/${system === "windows" ? "magpie.exe" : "magpie"}`);
    const run = own ? shell(bin, [system === "windows" ? "magpie.exe" : "./magpie", "healthcheck"], 8000)
      : { command: "magpie", args: ["healthcheck"], options: { timeoutMs: 8000 } };
    let up: boolean | null = null;
    let installed = true;
    try {
      up = (await atRoot(() => process.run(run.command, run.args, run.options))).code === 0;
    } catch (e) {
      installed = code(e) !== "ENOENT"; // anything else (a hung command) says nothing about the gateway
    }
    return (gateway = { at: Date.now(), installed, up });
  };

  const localServerVersion = async () => {
    const file = await readFile(paths.serverPy).catch(() => null);
    if (!file) return "";
    return /SERVER_VERSION\s*=\s*["']([^"']+)["']/.exec(file.text)?.[1] ?? "";
  };

  return {
    os: system,
    paths,
    defaultMcpRoot: await defaultMcpRoot(),
    version: appInfo().version ?? "",
    localServerVersion: await localServerVersion(),
    readFile,
    async writeFile(path, text) {
      await fs.mkdir(path.slice(0, path.lastIndexOf("/")), { recursive: true });
      await fs.writeFile(`${path}.console.tmp`, text);
      await fs.rename(`${path}.console.tmp`, path);
    },
    async fileStamp(path) {
      try {
        const s = await fs.stat(path);
        return `${path}|${s.size}|${s.mtimeMs}`;
      } catch (e) {
        if (code(e) === "ENOENT") return null;
        throw e;
      }
    },
    async request(url, init) {
      const abort = new AbortController();
      const timer = setTimeout(() => abort.abort(), 25_000);
      const headers: Record<string, string> = { "Content-Type": "application/json" };
      if (init.token) headers.Authorization = `Bearer ${init.token}`;
      try {
        const r = await fetch(url, { method: init.method, headers, body: init.body && JSON.stringify(init.body), signal: abort.signal });
        let json: Json = {};
        try {
          const text = await r.text();
          if (text.trim()) json = parseObject(text);
        } catch {
          if (r.status === 200) throw new Error("server returned invalid JSON");
        }
        return { status: r.status, json };
      } catch (e) {
        throw abort.signal.aborted ? new Error("timeout") : e;
      } finally {
        clearTimeout(timer);
      }
    },
    async getDirect(urls) {
      if (!proxied) return Promise.all(urls.map(getOne));
      const answer = await bridge("probe", urls, 15_000);
      return (answer.results as Json[]).map((r) =>
        typeof r.status === "number" ? { status: r.status, body: str(r, "body") } : { error: shortError(str(r, "error")) });
    },
    async latestTag() {
      const r = await fetch(`${RELEASES}/latest`, { method: "HEAD", redirect: "manual" });
      return tagIn(r.headers.get("location") ?? "");
    },
    bridge,
    wake(gpu, grab, onLine, loadModelId) {
      let cancelled = false;
      let cancel = () => {
        cancelled = true; // before it has started
      };
      let landed = () => {};
      const done = atRoot(() => new Promise<void>((resolve, reject) => {
        // A grab takes as long as it takes and is only ever asked to stop.
        const args = ["--gpu", gpu, ...(grab ? ["--grab", "--stdin-cancel"] : []), ...(loadModelId ? ["--load", loadModelId] : [])];
        const run = shell(paths.appDir, bridgeWords("wake", args), grab ? undefined : WAKE_LIMIT);
        const child = process.spawn(run.command, run.args, { ...run.options, lines: true, stdin: grab ? "pipe" : undefined });
        let limit: ReturnType<typeof setTimeout> | undefined;
        landed = () => {
          limit ??= setTimeout(() => child.kill(), WAKE_LIMIT);
        };
        const line = (text: string) => {
          if (text.trim()) onLine(text.trim());
        };
        child.on("stdout", line).on("stderr", line).on("exit", (exit) => {
          clearTimeout(limit);
          if (exit.code === 0) resolve();
          else reject(new Error(exit.error ?? `bridge exited with ${exit.code ?? exit.signal}`));
        });
        if (grab) {
          cancel = () => {
            child.write("cancel\n");
            child.end();
            cancel = () => {};
          };
          if (cancelled) cancel();
        }
      }));
      return { done, cancel: () => cancel(), landed: () => landed() };
    },
    async magpie(tsURL): Promise<MagpieProbe> {
      const file = await readFile(`${home}/.config/magpie/providers.json`);
      const provider = file && findProvider(file.text, tsURL);
      const command = await magpieCommand();
      return { ...noMagpie, ...provider, installed: file !== null || command.installed, gatewayUp: command.up };
    },
    notify(title, body) {
      void (async () => {
        if ((await Notifications.requestPermission()) === "granted") await Notifications.show({ id: title, title, body });
      })();
    },
    openUrl: (url) => void openUrl(url),
    openFolder(path) {
      const run = system === "windows" ? { command: "explorer", args: [native("windows", path)] } : { command: "/usr/bin/open", args: [path] };
      void atRoot(() => process.run(run.command, run.args));
    },
    copy: (text) => void Clipboard.writeText(text),
  };
}
