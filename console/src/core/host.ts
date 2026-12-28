// What the console reaches outside itself, as one interface: the store is written against it, the
// app runs on systemHost.ts and the tests on a stand-in (tests/fakeHost.ts).

import type { MagpieProbe, Reply } from "./access";
import type { Json } from "./json";
import type { Os, Paths } from "./paths";

/** A bridge command, as a closed list: its words go through a shell on their way. */
export type BridgeCommand =
  | "auth_status" | "auth_url" | "auth_code" | "auth_logout" | "wake_start" | "grab_start" | "grab_status" | "stop_all" | "discover_url"
  | "keeper_start" | "keeper_guard" | "keep" | "credits" | "push_runners"
  | "model_init" | "model_inspect" | "model_add" | "model_remove" | "model_restore" | "model_list"
  | "mcp_start" | "mcp_stop" | "mcp_folder" | "local_start" | "agents" | "probe";

export interface FileText {
  text: string;
  modifiedAt: number;
}

/** The console's way in to the process behind the local address (bridge/local_address.py). */
export interface Door {
  port: number;
  key: string;
}

export interface Host {
  os: Os;
  paths: Paths;
  /** The MCP card's working folder before one is set. */
  defaultMcpRoot: string;
  /** This build's version, "" in a run that has none. */
  version: string;
  /** SERVER_VERSION in local server/colab_yoga_server.py, "" when unreadable. */
  localServerVersion: string;

  /** null when there is no such file. */
  readFile(path: string): Promise<FileText | null>;
  /** Replaces the file whole: a reader sees the old text or the new one. */
  writeFile(path: string, text: string): Promise<void>;
  /** What changes when the file does; null when there is no such file. */
  fileStamp(path: string): Promise<string | null>;

  /** A call to the Colab-yoga server. Rejects with what the network said. */
  request(url: string, init: { method: "GET" | "POST"; token: string; body?: Json }): Promise<{ status: number; json: Json }>;
  /** GETs that go to tailnet and loopback addresses, never through a proxy. */
  getDirect(urls: string[]): Promise<Reply[]>;
  /** The latest release's tag, "" when GitHub names none. */
  latestTag(): Promise<string>;

  /** Runs a bridge command that prints one JSON object as its last line. */
  bridge(command: BridgeCommand, args: string[], timeoutMs: number): Promise<Json>;
  /** A request at the door. Rejects when nobody answers there. */
  door(at: Door, method: "GET" | "POST", path: string, body: Json | null, timeoutMs: number): Promise<{ status: number; json: Json }>;
  /** Whether there is such a folder. */
  isFolder(path: string): Promise<boolean>;
  /** Reads Magpie's own files and asks its command whether the gateway answers. */
  magpie(bases: readonly string[]): Promise<MagpieProbe>;

  notify(title: string, body: string): void;
  openUrl(url: string): void;
  openFolder(path: string): void;
  copy(text: string): void;
}

/** What went wrong, in a few words for a card or the log. */
export function shortError(e: unknown): string {
  const s = e instanceof Error ? e.message : String(e);
  const os = /os error (\d+)/.exec(s)?.[1];
  if (os === "10054" || os === "54" || /connection reset/i.test(s)) return "连接被重置";
  if (os === "10060" || os === "60" || /time[d ]*out|deadline/i.test(s)) return "超时";
  if (os === "10061" || os === "61" || /refused/i.test(s)) return "拒绝连接";
  if (os === "11001" || /lookup|resolve|NameResolution/i.test(s)) return "找不到主机";
  return s.replace(/^(TypeError: )?Network request failed: /, "").slice(0, 60);
}
