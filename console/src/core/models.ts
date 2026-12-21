// The model list is whatever colab_kernel_runners.json holds (exported by
// colab-gpu-llm-service's colab_kernel.py): one entry per model, keyed by its slug, with the
// `alias` llama-server reports and the shard `files` whose sizes add up to the download. An
// entry may carry a display `name`, `tags` and a `note`; without them the model shows its alias
// and the summed size. The console knows no model of its own.

import { isRecord, num, parseObject, str, strings } from "./json";

export interface Model {
  id: string;
  name: string;
  alias: string;
  sizeGB: number;
  tags: string[];
  note: string;
}

export interface Catalog {
  models: Model[];
  /** The access address the runners publish; "" when none does. */
  tailnetURL: string;
}

export const emptyCatalog: Catalog = { models: [], tailnetURL: "" };

const SERVICE_FQDN = /SERVICE_FQDN\s*=\s*["']([A-Za-z0-9.-]+\.ts\.net)["']/;
const ANY_TS_NET = /\b((?:[a-z0-9-]+\.)+ts\.net)\b/;

/** The Tailscale Service host in a runner script: SERVICE_FQDN when the script names it, else the
 * first *.ts.net host in the text. */
export function fqdnIn(code: string): string {
  return SERVICE_FQDN.exec(code)?.[1] ?? ANY_TS_NET.exec(code)?.[1] ?? "";
}

/** Throws when the file is not a JSON object. An entry that is not an object is skipped. A
 * script (`code`, which holds API keys) is only searched for the service host, never kept. */
export function parseRunners(text: string): Catalog {
  const models: Model[] = [];
  let host = "";
  for (const [key, e] of Object.entries(parseObject(text))) {
    if (!isRecord(e)) continue;
    const id = str(e, "slug", key.trim());
    if (!id) continue;
    const alias = str(e, "alias");
    const files = Array.isArray(e.files) ? e.files : [];
    models.push({
      id,
      alias,
      name: str(e, "name") || alias || id,
      sizeGB: files.reduce((sum: number, f) => sum + (isRecord(f) ? num(f, "size") : 0), 0) / 1e9,
      tags: strings(e, "tags"),
      note: str(e, "note"),
    });
    host ||= fqdnIn(str(e, "code"));
  }
  return { models, tailnetURL: host ? `http://${host}:443` : "" };
}

/** The small line under a model's name in the left rail. */
export function modelSummary(m: Model): string {
  const parts = m.tags.slice(0, 2);
  if (m.sizeGB > 0) parts.push(`${m.sizeGB.toFixed(0)} GB`);
  return parts.join(" · ");
}

/** Shown where the model list would be when there is none. */
export const NO_MODELS =
  "没有找到模型清单 colab_kernel_runners.json。在 colab-gpu-llm-service 里运行 python -X utf8 scripts/colab_kernel.py --all，" +
  "会自动写入 %LOCALAPPDATA%\\Colab-yoga\\colab_kernel_runners.json（macOS 为 ~/Library/Application Support/Colab-yoga/colab_kernel_runners.json；" +
  "免安装包解压到任意目录都能自动识别，也可以放到 Colab-yoga.exe / Colab-yoga.app 旁边）。";
