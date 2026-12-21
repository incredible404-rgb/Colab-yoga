// A new release is announced, never installed: the console asks GitHub once a day which release is
// the latest and, when it is newer than this build, shows one row that opens the release page.
// Downloading stays the user's own act, with the same trust as their first download.
// "updateCheck": "off" in settings.json stops the request altogether.

export const RELEASES = "https://github.com/incredible404-rgb/Colab-yoga/releases";
export const UPDATE_EVERY = 24 * 3_600_000;

/** The tag GitHub's redirect from /releases/latest names; "" when it names none. */
export function tagIn(location: string): string {
  return /\/releases\/tag\/(.+)$/.exec(location)?.[1]?.trim() ?? "";
}

/** "v1.2.3" or "1.2.3" as [1, 2, 3]; null for anything else, a prerelease included, so that only
 * plain releases are ever compared. */
export function versionNumbers(v: string): [number, number, number] | null {
  const m = /^v?(\d+)\.(\d+)\.(\d+)$/.exec(v.trim());
  return m && [Number(m[1]), Number(m[2]), Number(m[3])];
}

/** Whether release `tag` is later than `current`; false when either is not a plain x.y.z. */
export function newerThan(tag: string, current: string): boolean {
  const a = versionNumbers(tag);
  const b = versionNumbers(current);
  if (!a || !b) return false;
  const i = a.findIndex((n, at) => n !== b[at]);
  return i >= 0 && a[i]! > b[i]!;
}
