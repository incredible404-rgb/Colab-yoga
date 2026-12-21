import { context } from "nsh";
import type { Console } from "./store";

/** The store of the console a component renders in. */
export const Store = context<Console | null>(null);

export function useConsole(): Console {
  const c = Store();
  if (!c) throw new Error("rendered outside Store.Provider");
  return c;
}
