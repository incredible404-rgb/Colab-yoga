// The model list is whatever colab_kernel_runners.json holds (exported by
// colab-gpu-llm-service's colab_kernel.py): one entry per model, keyed by its slug, with the
// `alias` the inference server reports and the shard `files` whose sizes add up to the download.
// An entry may carry a display `name`, `tags`, `note`, `engine` ("llamacpp" | "strata"), `base`
// (original repository so versions of one original are grouped together) and `added` (registered
// from a Hugging Face link). The console knows no model of its own.

import { flag, isRecord, num, parseObject, str, strings } from "./json";

export interface Model {
  id: string;
  name: string;
  alias: string;
  /** "llamacpp" | "strata" | "" when omitted by older runners. */
  engine: string;
  sizeGB: number;
  tags: string[];
  note: string;
  /** Original model repository (e.g. "Org/Model-Base"); "" when unknown. */
  base: string;
  /** True when registered from a Hugging Face link (removing forgets it instead of putting it in removed). */
  added: boolean;
}

export interface Catalog {
  models: Model[];
  /** The access address the runners publish; "" when none does. */
  tailnetURL: string;
  /** First 16 lowercase hex chars of SHA-256 of the raw runners file; "" when none. */
  sha: string;
}

/** An engine as people write it. */
export const engineLabel = (engine: string): string => ({ llamacpp: "llama.cpp", strata: "Strata" })[engine] ?? engine;

export const emptyCatalog: Catalog = { models: [], tailnetURL: "", sha: "" };

const SERVICE_FQDN = /SERVICE_FQDN\s*=\s*["']([A-Za-z0-9.-]+\.ts\.net)["']/;
const ANY_TS_NET = /\b((?:[a-z0-9-]+\.)+ts\.net)\b/;

/** The Tailscale Service host in a runner script: SERVICE_FQDN when the script names it, else the
 * first *.ts.net host in the text. */
export function fqdnIn(code: string): string {
  return SERVICE_FQDN.exec(code)?.[1] ?? ANY_TS_NET.exec(code)?.[1] ?? "";
}

// Pure-JS UTF-8 SHA-256 (FIPS 180-4) so catalog hashing works offline in QuickJS without Node crypto.
const SHA_K = new Uint32Array([
  0x428a2f98, 0x71374491, 0xb5c0fbcf, 0xe9b5dba5, 0x3956c25b, 0x59f111f1, 0x923f82a4, 0xab1c5ed5,
  0xd807aa98, 0x12835b01, 0x243185be, 0x550c7dc3, 0x72be5d74, 0x80deb1fe, 0x9bdc06a7, 0xc19bf174,
  0xe49b69c1, 0xefbe4786, 0x0fc19dc6, 0x240ca1cc, 0x2de92c6f, 0x4a7484aa, 0x5cb0a9dc, 0x76f988da,
  0x983e5152, 0xa831c66d, 0xb00327c8, 0xbf597fc7, 0xc6e00bf3, 0xd5a79147, 0x06ca6351, 0x14292967,
  0x27b70a85, 0x2e1b2138, 0x4d2c6dfc, 0x53380d13, 0x650a7354, 0x766a0abb, 0x81c2c92e, 0x92722c85,
  0xa2bfe8a1, 0xa81a664b, 0xc24b8b70, 0xc76c51a3, 0xd192e819, 0xd6990624, 0xf40e3585, 0x106aa070,
  0x19a4c116, 0x1e376c08, 0x2748774c, 0x34b0bcb5, 0x391c0cb3, 0x4ed8aa4a, 0x5b9cca4f, 0x682e6ff3,
  0x748f82ee, 0x78a5636f, 0x84c87814, 0x8cc70208, 0x90befffa, 0xa4506ceb, 0xbef9a3f7, 0xc67178f2,
]);

function utf8Bytes(s: string): Uint8Array {
  const out: number[] = [];
  for (let i = 0; i < s.length; i++) {
    let cp = s.charCodeAt(i);
    if (cp >= 0xd800 && cp <= 0xdbff && i + 1 < s.length) {
      const lo = s.charCodeAt(i + 1);
      if (lo >= 0xdc00 && lo <= 0xdfff) {
        cp = 0x10000 + ((cp - 0xd800) << 10) + (lo - 0xdc00);
        i++;
      }
    }
    if (cp < 0x80) out.push(cp);
    else if (cp < 0x800) out.push(0xc0 | (cp >> 6), 0x80 | (cp & 0x3f));
    else if (cp < 0x10000) out.push(0xe0 | (cp >> 12), 0x80 | ((cp >> 6) & 0x3f), 0x80 | (cp & 0x3f));
    else out.push(0xf0 | (cp >> 18), 0x80 | ((cp >> 12) & 0x3f), 0x80 | ((cp >> 6) & 0x3f), 0x80 | (cp & 0x3f));
  }
  return new Uint8Array(out);
}

/** First 16 lowercase hex chars of SHA-256 of UTF-8 text (matches server/bridge runners_sha). */
export function sha256Hex16(text: string): string {
  const bytes = utf8Bytes(text);
  const bitLen = bytes.length * 8;
  const paddedLen = (((bytes.length + 9 + 63) >> 6) << 6);
  const buf = new Uint8Array(paddedLen);
  buf.set(bytes);
  buf[bytes.length] = 0x80;
  const dv = new DataView(buf.buffer);
  dv.setUint32(paddedLen - 8, Math.floor(bitLen / 0x100000000), false);
  dv.setUint32(paddedLen - 4, bitLen >>> 0, false);

  let h0 = 0x6a09e667;
  let h1 = 0xbb67ae85;
  let h2 = 0x3c6ef372;
  let h3 = 0xa54ff53a;
  let h4 = 0x510e527f;
  let h5 = 0x9b05688c;
  let h6 = 0x1f83d9ab;
  let h7 = 0x5be0cd19;
  const w = new Uint32Array(64);

  for (let off = 0; off < paddedLen; off += 64) {
    for (let i = 0; i < 16; i++) w[i] = dv.getUint32(off + i * 4, false);
    for (let i = 16; i < 64; i++) {
      const s0 = ((w[i - 15]! >>> 7) | (w[i - 15]! << 25)) ^ ((w[i - 15]! >>> 18) | (w[i - 15]! << 14)) ^ (w[i - 15]! >>> 3);
      const s1 = ((w[i - 2]! >>> 17) | (w[i - 2]! << 15)) ^ ((w[i - 2]! >>> 19) | (w[i - 2]! << 13)) ^ (w[i - 2]! >>> 10);
      w[i] = (w[i - 16]! + s0 + w[i - 7]! + s1) >>> 0;
    }
    let [a, b, c, d, e, f, g, h] = [h0, h1, h2, h3, h4, h5, h6, h7];
    for (let i = 0; i < 64; i++) {
      const S1 = ((e >>> 6) | (e << 26)) ^ ((e >>> 11) | (e << 21)) ^ ((e >>> 25) | (e << 7));
      const ch = (e & f) ^ (~e & g);
      const t1 = (h + S1 + ch + SHA_K[i]! + w[i]!) >>> 0;
      const S0 = ((a >>> 2) | (a << 30)) ^ ((a >>> 13) | (a << 19)) ^ ((a >>> 22) | (a << 10));
      const maj = (a & b) ^ (a & c) ^ (b & c);
      const t2 = (S0 + maj) >>> 0;
      h = g; g = f; f = e; e = (d + t1) >>> 0;
      d = c; c = b; b = a; a = (t1 + t2) >>> 0;
    }
    h0 = (h0 + a) >>> 0; h1 = (h1 + b) >>> 0; h2 = (h2 + c) >>> 0; h3 = (h3 + d) >>> 0;
    h4 = (h4 + e) >>> 0; h5 = (h5 + f) >>> 0; h6 = (h6 + g) >>> 0; h7 = (h7 + h) >>> 0;
  }
  return (h0.toString(16).padStart(8, "0") + h1.toString(16).padStart(8, "0"));
}

/** Throws when the file is not a JSON object. An entry that is not an object is skipped. A
 * script (`code`, which holds API keys) is only searched for the service host, never kept.
 * Versions of one original (`base`) are placed next to each other where the first of them appears. */
export function parseRunners(text: string): Catalog {
  const rawModels: Model[] = [];
  let host = "";
  for (const [key, e] of Object.entries(parseObject(text))) {
    if (!isRecord(e)) continue;
    const id = str(e, "slug").trim() || key.trim();
    if (!id) continue;
    const alias = str(e, "alias").trim();
    const files = Array.isArray(e.files) ? e.files : [];
    rawModels.push({
      id,
      alias,
      engine: str(e, "engine").trim(),
      name: str(e, "name").trim() || alias || id,
      sizeGB: files.reduce((sum: number, f) => sum + (isRecord(f) ? num(f, "size") : 0), 0) / 1e9,
      tags: strings(e, "tags"),
      note: str(e, "note"),
      base: str(e, "base").trim(),
      added: flag(e, "added"),
    });
    host ||= fqdnIn(str(e, "code"));
  }
  // Place versions of the same original together, in order of first appearance (matches main catalogFrom).
  const byKey = new Map<string, Model[]>();
  const order: string[] = [];
  for (const m of rawModels) {
    const k = m.base ? m.base.toLowerCase() : ` ${m.id}`;
    let list = byKey.get(k);
    if (!list) {
      list = [];
      byKey.set(k, list);
      order.push(k);
    }
    list.push(m);
  }
  const models: Model[] = [];
  for (const k of order) models.push(...byKey.get(k)!);
  return { models, tailnetURL: host ? `http://${host}:443` : "", sha: sha256Hex16(text) };
}

/** The small line under a model's name in the left rail (when shown as a solo card). */
export function modelSummary(m: Model): string {
  const parts = m.tags.slice(0, 2);
  if (m.sizeGB > 0) parts.push(`${m.sizeGB.toFixed(0)} GB`);
  return parts.join(" · ");
}

/** Shown where the model list would be when there is none. */
export const NO_MODELS =
  "还没有模型。点「管理」添加或放回，或从 colab-gpu-llm-service 导出一次清单。";
