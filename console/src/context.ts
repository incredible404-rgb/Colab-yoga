import { context } from "nsh";
import type { Console } from "./store";

/** The store of the console a component renders in. */
export const Store = context<Console | null>(null);

export function useConsole(): Console {
  const c = Store();
  if (!c) throw new Error("rendered outside Store.Provider");
  return c;
}

/** Tracks whether a child card inside PageScroll intersects the visible scroll viewport without
 * triggering per-pixel reactive updates while scrolling. */
export interface ViewportTracker {
  reportCard(top: number, height: number): void;
  readonly visible: () => boolean;
}

export const PageViewport = context<ViewportTracker | null>(null);
