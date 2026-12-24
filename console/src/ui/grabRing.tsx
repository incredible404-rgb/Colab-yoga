// The ring of a grab: one turn is one request. Colab holds a request it cannot fill for about
// half a minute, so the ring fills over that time, empties from its start as the refusal comes
// and the next request sets out, and closes with a tick when there is a machine.

import { Canvas, type CanvasRenderingContext2D, cleanup, computed, createAnimatedValue, Easing, effect, reduceMotion, signal, token, untracked, View } from "nsh";
import { Tick } from "./controls";
import { springTo } from "./motion";
import { Roll } from "./text";

/** How long Colab usually holds a request. */
export const GRAB_TURN_MS = 30_000;
/** The ring of the last request running out. */
export const GRAB_EMPTY_MS = 450;
/** How long the closed ring stays before the stages of the wake take its place. */
export const GRAB_WON_MS = 1300;

/** How much of its turn a request has run: steadily to nine tenths over GRAB_TURN_MS, then ever
 * slower, so that one held longer never shows a full ring. The bound is for a request held so
 * long that the exponential rounds to nothing. */
export function grabRingProgress(runMs: number): number {
  const t = runMs / GRAB_TURN_MS;
  if (t <= 0) return 0;
  if (t <= 1) return 0.9 * t;
  return Math.min(0.9 + 0.08 * (1 - Math.exp(-2 * (t - 1))), 0.98 - Number.EPSILON);
}

const SIZE = 52;
const WIDTH = 3;
const RADIUS = SIZE / 2 - WIDTH;
/** Room around the ring for the light that runs out from it. */
const HALO = 10;
const TOP = -Math.PI / 2;
const TURN = Math.PI * 2;

// The curve in straight pieces, which the UI thread follows without JS. Past the last one the
// arc would move less than a tenth of a point, so the ring rests and asks for no frames.
const KNOTS = [0, 1, 1.125, 1.25, 1.5, 1.75, 2, 2.5, 3, 4, 5].map((t) => t * GRAB_TURN_MS);
const REST = KNOTS[KNOTS.length - 1]!;

/** `askedAt` is when the request in hand set out, or will; `tries` how many were refused before
 * it. `now` starts a request due later, and moves the ring where the user asks for less motion. */
export function GrabRing(props: { askedAt: number; tries: number; stopping: boolean; won: boolean; now: number }) {
  const run = createAnimatedValue(0);
  const drain = createAnimatedValue(0);
  const closing = createAnimatedValue(untracked(() => (props.won ? 1 : 0)));
  /** How far the request before this one got, while its arc runs out; 0 when none does. */
  const left = signal(0);
  const out = computed(() => props.now >= props.askedAt);

  // Where `run` is, known without asking the UI thread: `from`, and since when it moves on.
  let from = 0;
  let since: number | null = null;
  const reached = () => (since === null ? from : from + Date.now() - since);
  const place = (ms: number) => {
    from = ms;
    since = null;
    run.set(ms);
  };

  let drains = 0;
  const empty = (share: number) => {
    const mine = ++drains;
    left.set(share);
    drain.set(0);
    if (!share) return;
    void drain.timing(1, { duration: GRAB_EMPTY_MS, easing: Easing.bezier(0.2, 0, 0, 1), frameRate: 60 }).then(() => mine === drains && left.set(0));
  };

  let asked = untracked(() => props.askedAt);
  effect(() => {
    if (props.won) {
      place(reached());
      empty(0);
      return;
    }
    const still = reduceMotion();
    if (props.askedAt !== asked) {
      asked = props.askedAt;
      empty(still ? 0 : grabRingProgress(reached()));
      place(0);
    }
    if (!out()) return place(0);
    if (still) return place(props.now - asked);
    if (since !== null) return;
    place(Math.min(REST, untracked(() => props.now) - asked));
    if (from === REST) return;
    since = Date.now();
    // About half a pixel a frame.
    void run.timing(REST, { duration: REST - from, easing: Easing.linear, frameRate: 12 });
  });

  let closed = untracked(() => props.won);
  effect(() => {
    if (props.won === closed) return;
    closed = props.won;
    if (closed) springTo(closing, 1, "settle");
    else closing.set(0);
  });

  cleanup(() => {
    drains++;
    void run.stop();
    void drain.stop();
    void closing.stop();
  });

  const shown = run.interpolate({ inputRange: KNOTS, outputRange: KNOTS.map(grabRingProgress) });
  const k = closing.interpolate({ inputRange: [0, 1], outputRange: [0, 1] }); // the spring passes 1
  const end = shown.add(k.mul(shown.mul(-1).add(1))).mul(TURN).add(TOP);

  const draw = (cx: CanvasRenderingContext2D, { width, height }: { width: number; height: number }) => {
    const x = width / 2;
    const y = height / 2;
    const color = token(props.won ? "success" : props.stopping ? "idle" : "warning");
    cx.lineWidth = WIDTH;
    cx.lineCap = "round";
    cx.strokeStyle = token("lift");
    cx.beginPath();
    cx.arc(x, y, RADIUS, 0, TURN);
    cx.stroke();
    if (props.won && !reduceMotion()) {
      cx.save();
      cx.globalAlpha = k.mul(-0.3).add(0.3);
      cx.fillStyle = color;
      cx.beginPath();
      cx.arc(x, y, k.mul(HALO).add(RADIUS + WIDTH), 0, TURN);
      cx.fill();
      cx.restore();
    }
    cx.strokeStyle = color;
    const last = left();
    if (last > 0) {
      cx.beginPath();
      cx.arc(x, y, RADIUS, drain.mul(last * TURN).add(TOP), TOP + last * TURN);
      cx.stroke();
    }
    // A round cap would leave a dot where no arc has begun.
    if (!props.won && !out()) return;
    cx.beginPath();
    cx.arc(x, y, RADIUS, TOP, end);
    cx.stroke();
  };

  return (
    <View class="size-[52px] shrink-0 items-center justify-center">
      <Canvas class="absolute -inset-2.5 pointer-events-none" draw={draw} accessibilityElementsHidden />
      <If when={props.won} else={<Roll text={String(out() ? props.tries + 1 : props.tries)} line={20} class="text-lead text-foreground" />}>
        <Tick size={22} />
      </If>
    </View>
  );
}
