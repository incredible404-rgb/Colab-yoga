import { describe, expect, test } from "nsh/test";
import { exportCommand } from "../src/pages/ExportPopover";
import { GRAB_TURN_MS, grabRingProgress } from "../src/ui/grabRing";

/** Equal but for rounding. */
const near = (got: number, want: number, by = 1e-9) => expect(Math.abs(got - want)).toBeLessThan(by);

describe("the export command", () => {
  test("names the python of each system", () => {
    expect(exportCommand("windows")).toBe("python -X utf8 scripts/colab_kernel.py --all");
    expect(exportCommand("macos")).toBe("python3 -X utf8 scripts/colab_kernel.py --all");
  });
});

describe("the ring of a grab", () => {
  test("fills steadily to nine tenths over a turn", () => {
    expect(GRAB_TURN_MS).toBe(30_000);
    expect(grabRingProgress(-5_000)).toBe(0); // the next request has yet to set out
    expect(grabRingProgress(0)).toBe(0);
    near(grabRingProgress(15_000), 0.45);
    near(grabRingProgress(30_000), 0.9);
  });

  test("then slows down", () => {
    near(grabRingProgress(30_001), 0.9, 1e-4); // no step where the two parts meet
    near(grabRingProgress(60_000), 0.9 + 0.08 * (1 - Math.exp(-2)));
  });

  test("grows all the way and never closes by itself", () => {
    const runs = [0, 1_000, 15_000, 29_999, 30_000, 30_001, 45_000, 60_000, 120_000, 300_000];
    const shares = runs.map(grabRingProgress);
    for (let i = 1; i < shares.length; i++) expect(shares[i]!).toBeGreaterThan(shares[i - 1]!);
    let last = shares[shares.length - 1]!;
    for (const run of [3_600_000, 86_400_000, Number.MAX_SAFE_INTEGER, Infinity]) {
      const share = grabRingProgress(run);
      expect(share).toBeLessThan(0.98);
      expect(share).toBeGreaterThanOrEqual(last); // too close to the bound to tell apart
      last = share;
    }
  });
});
