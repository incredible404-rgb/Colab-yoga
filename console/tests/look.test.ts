import { describe, expect, test } from "nsh/test";
import theme from "../theme.json";
import { DEFAULT_LOOK, derive, isDefault, LookError, mergeLook, paletteOf, parseLook, readLook, serifOf, themeOf } from "../src/core/look";

describe("looks", () => {
  test("theme.json is the default look", () => {
    expect(theme).toEqual(themeOf(DEFAULT_LOOK));
  });
  test("a palette follows from a background and an accent", () => {
    const p = derive("#0B1020", "#8B7CF6");
    expect(p.card).toBe("#191E2D");
    expect(p.buttonText).toBe("#0B1020");
    expect(derive("#FFFFFF", "#F0E060").accentText).toBe("#0A0A0A");
  });
  test("an accent alone leaves the rest of the style", () => {
    const p = paletteOf({ style: "warm", accent: "#3FB68B" }, "dark");
    expect([p.accent, p.background, p.billing]).toEqual(["#3FB68B", "#1F1E1D", "#D97757"]);
  });
  test("single roles win over what follows from them", () => {
    expect(paletteOf({ style: "black", canvas: { dark: "#141416" }, colors: { dark: { card: "#0F0F0F" } } }, "dark").card).toBe("#0F0F0F");
  });
  test("what cannot be used is said, and in the settings is the default", () => {
    for (const bad of [{ style: "neon" }, { accent: "blue" }, { canvas: { dark: "#FFFFFF" } }, { canvas: { dim: "#000000" } },
      { colors: { dark: { shadow: "#000000" } } }, { titles: "mono" }, { glow: true }]) {
      expect(() => parseLook(bad)).toThrow(LookError);
      expect(readLook({ appearance: bad })).toEqual(DEFAULT_LOOK);
    }
    expect(readLook({ appearance: { style: "warm", titles: "", accent: "#abcdef" } })).toEqual({ style: "warm", accent: "#ABCDEF" });
  });
  test("a style starts afresh but keeps the font", () => {
    const worn = mergeLook(mergeLook(DEFAULT_LOOK, { font: "Inter" }), { accent: "#D97757", canvas: { dark: "#0C0C0E" } });
    expect(mergeLook(worn, { canvas: { light: "#FAFAFA" } }).canvas).toEqual({ dark: "#0C0C0E", light: "#FAFAFA" });
    const warm = mergeLook(worn, { style: "warm" });
    expect(warm).toEqual({ style: "warm", font: "Inter" });
    expect(serifOf(warm)).toBe(true);
    expect(isDefault(mergeLook(worn, { style: "black", font: "" }))).toBe(true);
  });
  test("a font's name cannot leave its place in the list", () => {
    expect(themeOf({ style: "black", font: "A', serif, 'B" }).cssVars.theme["font-sans"].startsWith("'A serif B', 'Segoe UI")).toBe(true);
  });
});
