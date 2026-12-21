// Reading JSON other programs wrote: a value of the wrong kind reads as missing.

export type Json = Record<string, unknown>;

export function isRecord(v: unknown): v is Json {
  return typeof v === "object" && v !== null && !Array.isArray(v);
}

/** `text` as a JSON object; throws when it is anything else. */
export function parseObject(text: string): Json {
  const v: unknown = JSON.parse(text);
  if (!isRecord(v)) throw new Error("not a JSON object");
  return v;
}

export function str(m: Json, key: string, fallback = ""): string {
  const v = m[key];
  return typeof v === "string" && v.trim() !== "" ? v.trim() : fallback;
}

export function num(m: Json, key: string, fallback = 0): number {
  const v = m[key];
  return typeof v === "number" && Number.isFinite(v) ? v : fallback;
}

export function flag(m: Json, key: string): boolean {
  return m[key] === true;
}

/** `true`, `false`, or `null` when the field is absent or not a boolean. */
export function tristate(m: Json, key: string): boolean | null {
  const v = m[key];
  return typeof v === "boolean" ? v : null;
}

export function strings(m: Json, key: string): string[] {
  const v = m[key];
  return Array.isArray(v) ? v.filter((s): s is string => typeof s === "string") : [];
}

export function record(m: Json, key: string): Json | null {
  const v = m[key];
  return isRecord(v) ? v : null;
}
