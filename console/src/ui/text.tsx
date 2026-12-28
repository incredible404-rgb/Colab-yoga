// Text that changes: numbers whose digits roll like an odometer, and lines that swap.

import { type AnimatedValue, batch, computed, createAnimatedValue, effect, reduceMotion, signal, Text, View } from "nsh";
import { spring } from "./motion";

/** The text shown, the one leaving ("" when none does), and how far the change is, 0 to 1. */
function changing(read: () => string, moves: (from: string, to: string) => boolean): { at: () => string; from: () => string; t: AnimatedValue } {
  let current = read();
  let run = 0;
  const at = signal(current);
  const from = signal("");
  const t = createAnimatedValue(1);
  effect(() => {
    const next = read();
    if (next === current) return;
    const old = current;
    current = next;
    const plays = moves(old, next) && !reduceMotion();
    batch(() => {
      at.set(next);
      from.set(plays ? old : "");
    });
    const mine = ++run;
    t.set(plays ? 0 : 1);
    if (plays) void t.spring(1, spring.glide).then(() => mine === run && from.set(""));
  });
  return { at, from, t };
}

const digits = (from: string, to: string) => /^\d$/.test(from) && /^\d$/.test(to);

/** One character of a Roll. A digit that changes leaves on one side as the new one comes in from
 * the other; anything else is replaced where it stands. */
function Cell(props: { char: string; line: number; down: boolean; class: string }) {
  const { at, from, t } = changing(() => props.char, digits);
  const way = (props.down ? -1 : 1) * props.line;
  const away = t.mul(-1).add(1);
  return (
    <View class="overflow-hidden" style={{ height: props.line }}>
      <Text class={props.class} style={{ lineHeight: props.line, translate: [0, away.mul(way)], opacity: t }}>{at()}</Text>
      <If when={from()}>
        <Text
          class={`absolute left-0 top-0 ${props.class}`}
          style={{ lineHeight: props.line, translate: [0, t.mul(-way)], opacity: away }}
        >{from()}</Text>
      </If>
    </View>
  );
}

/** A number in the mono font whose digits roll to each new value: up for what grows (time, money
 * spent), `down` for what runs out. `line` is its line height. Its characters are keyed from the
 * right, so the units stay the units when it gains or loses a digit. */
export function Roll(props: { text: string; line: number; class: string; down?: boolean }) {
  const cells = computed(() => {
    const chars = [...props.text];
    return chars.map((char, i) => ({ char, key: chars.length - i }));
  });
  return (
    <View class="flex-row" accessible accessibilityLabel={props.text}>
      <Each of={cells()} key={(c) => c.key}>
        {(c) => <Cell char={c().char} line={props.line} down={props.down ?? false} class={`font-figure tabular-nums ${props.class}`} />}
      </Each>
    </View>
  );
}

/** A line whose words change with a state: the new ones rise in as the old ones leave. */
export function Swap(props: { text: string; class?: string }) {
  const { at, from, t } = changing(() => props.text, () => true);
  return (
    <View class="min-w-0 shrink">
      <Text class={`line-clamp-1 ${props.class ?? ""}`} style={{ opacity: t, translate: [0, t.mul(-8).add(8)] }}>{at()}</Text>
      <If when={from()}>
        <Text
          class={`absolute inset-x-0 top-0 line-clamp-1 ${props.class ?? ""}`}
          style={{ opacity: t.interpolate({ inputRange: [0, 0.5], outputRange: [1, 0] }), translate: [0, t.mul(-8)] }}
        >{from()}</Text>
      </If>
    </View>
  );
}
