// Every motion of the console comes from here, so it moves as one thing.
//
//   - What travels rides a spring: it keeps its velocity when its target changes on the way, so a
//     second click mid-flight turns smoothly instead of starting again.
//   - What only changes color or opacity eases on a short curve (`transition-*` classes).
//   - Nothing loops at rest. Pulses, bands of light and the aura run only while a job is going
//     (wake, release, load, inference); an idle window asks for no frames.
//   - All of it plays on the UI thread. With reduced motion everything that travels is placed at
//     once and nothing loops; colors still ease.

import { type AnimatedValue, Animated, cleanup, createAnimatedValue, createMotion, Easing, effect, reduceMotion, signal, type ViewRef } from "nsh";

const still = signal(false);
/** The classes with which a color eases, and with which a control answers the pointer. */
export const tint = () => (still() ? "" : "transition-colors duration-200");
export const feel = () => (still() ? "" : "transition duration-150 ease-settle");
export const drift = () => (still() ? "" : "transition duration-300 ease-settle");

/** Makes `change` with every easing off: the new theme arrives as a whole under its curtain, where
 * colors easing each at its own pace would show dark cards on a light page on the way. */
export function atOnce(change: () => void): void {
  still.set(true);
  change();
  setTimeout(() => still.set(false), 100);
}

/** Critically damped or nearly so for what is structural, looser for what acknowledges a press. */
export const spring = {
  /** Bars, gauges, digits: arrives without passing its mark. They move every second of a
   * session, small and slow enough that more frames would only cost power. */
  glide: { stiffness: 210, damping: 29, mass: 1, frameRate: 60 },
  /** A selection or the next step moving to its new place: passes it by a hair. */
  fly: { stiffness: 380, damping: 31, mass: 1 },
  /** A card taking its place. */
  settle: { stiffness: 230, damping: 25, mass: 1 },
  /** A tick, a badge: pops. */
  pop: { stiffness: 520, damping: 21, mass: 1 },
} as const;

export type SpringName = keyof typeof spring;

/** A layout change that glides, for `ref.animateLayout`. */
export const glideLayout = { type: "spring", ...spring.fly } as const;

/** Milliseconds between siblings arriving one after another, and how many of them wait. */
const STAGGER = 55;
const STAGGER_MAX = 8;

export function springTo(value: AnimatedValue, to: number, name: SpringName): void {
  if (reduceMotion()) value.set(to);
  else void value.spring(to, spring[name]);
}

/** An animated value that springs to whatever `read` gives. A step smaller than `least` is
 * placed at once: a countdown's bar moves a hair every second, and springing each hair would
 * keep the window drawing without end. */
export function follow(read: () => number, name: SpringName, least = 0): AnimatedValue {
  let at: number | null = null;
  const value = createAnimatedValue(0);
  effect(() => {
    const to = read();
    if (at === null || Math.abs(to - at) < least) value.set(to);
    else springTo(value, to, name);
    at = to;
  });
  return value;
}

/** The entrance of the nth thing on a page: it rises into place, once, after the ones before it. */
export function arrive(nth: number) {
  return createMotion({
    enter: { keyframes: { opacity: [0, 1], translateY: [22, 0], scale: [0.985, 1] } },
    spring: spring.settle,
    delay: Math.min(nth, STAGGER_MAX) * STAGGER,
  }).style;
}

/** Runs `loop` for as long as `on` says and the user has not asked for less motion. */
export function whileOn(on: () => boolean, loop: { start(): unknown; stop(): void; reset(): void }): void {
  effect(() => {
    if (!on() || reduceMotion()) return;
    loop.start();
    cleanup(() => {
      loop.stop();
      loop.reset();
    });
  });
}

/** A value going 0 → 1 over `ms`, again and again. */
export function sweepOf(on: () => boolean, ms: number, frameRate = 60): AnimatedValue {
  const t = createAnimatedValue(0);
  whileOn(on, Animated.loop(Animated.timing(t, { toValue: 1, duration: ms, easing: Easing.bezier(0.4, 0, 0.3, 1), frameRate })));
  return t;
}

/** The frames that `key` changes inside `view` (rows that come and go) glide to their places. */
export function glideOn(key: () => unknown, view: () => ViewRef | undefined): void {
  let first = true;
  effect(() => {
    key();
    if (!first && !reduceMotion()) view()?.animateLayout(glideLayout);
    first = false;
  });
}
