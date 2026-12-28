// The styled controls every page is built from. They take a kind and a size, never a color.

import { createMotion, Image, type ImageAsset, type JSX, reduceMotion, signal, Text, token, View } from "nsh";
import { Button as BaseButton, Input as BaseInput, Popover, Tab, Tabs, Tooltip } from "nsh/base";
import checkIcon from "../icons/check.svg";
import chevronIcon from "../icons/chevron-down.svg";
import { feel, spring, sweepOf, tint } from "./motion";
import { Swap } from "./text";

/** A color role of theme.json. Written out as whole class names, which the bundler checks. */
export type Tone = "success" | "warning" | "destructive" | "info" | "accent" | "billing" | "idle";

export const toneText: Record<Tone, string> = {
  success: "text-success", warning: "text-warning", destructive: "text-destructive", info: "text-info", accent: "text-accent", billing: "text-billing", idle: "text-idle",
};
const toneBg: Record<Tone, string> = {
  success: "bg-success", warning: "bg-warning", destructive: "bg-destructive", info: "bg-info", accent: "bg-accent", billing: "bg-billing", idle: "bg-idle",
};
const toneWash: Record<Tone, string> = {
  success: "bg-success/16", warning: "bg-warning/16", destructive: "bg-destructive/16", info: "bg-info/16", accent: "bg-accent/16", billing: "bg-billing/16", idle: "bg-idle/16",
};

export type Ink = "foreground" | "foreground-2" | "muted-foreground" | "primary-foreground" | "off" | "success" | "warning" | "accent";

export function Icon(props: { src: ImageAsset; size?: number; ink?: Ink }) {
  return <Image src={props.src} style={{ width: props.size ?? 16, height: props.size ?? 16, tintColor: String(token(props.ink ?? "foreground-2")) }} />;
}

/** The hint under the pointer. "" shows none. */
export function hint(text: () => string | undefined, placement: "top" | "bottom" = "bottom"): JSX.Element {
  return (
    <Tooltip
      placement={placement}
      disabled={!text()}
      class="max-w-80 rounded-(--radius) border border-border-strong bg-popover px-2.5 py-1.5 shadow-md transition duration-150 ease-settle"
      startingClass="opacity-0 translate-y-1"
      endingClass="opacity-0"
    >
      <Text class="text-note text-popover-foreground">{text()}</Text>
    </Tooltip>
  );
}

/** A name whose end tells it from the next one: it is cut in the middle, and whole under the pointer. */
export function MiddleCut(props: { text: string; class?: string; full?: string }) {
  return (
    <View class="min-w-10 flex-1" tooltip={hint(() => props.full ?? props.text)}>
      <Text class={props.class} style={{ numberOfLines: 1, textOverflow: "ellipsis-middle" }}>{props.text}</Text>
    </View>
  );
}

// From loudest to quietest. ink is the one step that comes next and there is one of it on
// screen; next is the same over a face drawn behind it (the top bar's, which moves from step to
// step); outline is what can be done besides; ghost is a tool; danger and warn say what a click
// costs or how soon it is needed.
export type ButtonKind = "ink" | "next" | "outline" | "ghost" | "danger" | "warn";

const kinds: Record<ButtonKind, { box: string; text: string }> = {
  ink: { box: "border-transparent bg-primary hover:bg-primary-strong", text: "text-primary-foreground" },
  next: { box: "border-transparent hover:bg-primary-foreground/10", text: "text-primary-foreground" },
  outline: { box: "border-border-strong hover:bg-raised", text: "text-foreground" },
  ghost: { box: "border-transparent hover:bg-raised", text: "text-foreground-2" },
  danger: { box: "border-destructive/55 hover:bg-destructive/14", text: "text-destructive" },
  warn: { box: "border-warning/55 bg-warning/14 hover:bg-warning/26", text: "text-warning" },
};

export interface ButtonProps {
  label: string;
  kind?: ButtonKind;
  small?: boolean;
  /** Why it cannot be used now: it is grayed out and says so under the pointer. */
  off?: string;
  tip?: string;
  name?: string;
  class?: string;
  onPress?: () => void;
  /** After the label: the button opens a list. */
  opens?: boolean;
  /** In place of the label. */
  children?: JSX.Element;
}

export function Button(props: ButtonProps) {
  const kind = () => kinds[props.kind ?? "outline"];
  const off = () => !!props.off;
  // Grayed out, not disabled: a disabled control is no stop of the keyboard and shows no hint.
  return (
    <BaseButton
      onPress={props.onPress && (() => !off() && props.onPress!())}
      accessibilityLabel={props.name ?? props.label}
      accessibilityState={{ disabled: off() }}
      accessibilityDescription={props.off || undefined}
      tooltip={hint(() => props.off || props.tip)}
      class={`flex-row items-center justify-center gap-1.5 rounded-(--radius) border ${feel()} focus-visible:ring-2 focus-visible:ring-ring ${
        props.small ? "h-7 px-3" : "h-[34px] px-4"} ${
        off() ? "border-transparent" : `${kind().box} active:scale-[0.96] motion-reduce:active:scale-100`} ${props.class ?? ""}`}
    >
      {props.children ?? (
        <Text class={`font-semibold ${props.small ? "text-note" : "text-body"} ${tint()} ${off() ? "text-off" : kind().text}`}>
          {props.label}
        </Text>
      )}
      <If when={props.opens}><Icon src={chevronIcon} size={12} ink={off() ? "off" : "foreground"} /></If>
    </BaseButton>
  );
}

/** Stands where a button was once its step is done: dimmed and ticked, it keeps its place, so the
 * session still reads from left to right. */
export function DoneStep(props: { label: string; tip: string }) {
  return (
    <View class="h-[34px] flex-row items-center justify-center gap-1.5 px-3" tooltip={hint(() => props.tip)} accessible accessibilityLabel={props.label}>
      <Tick />
      <Text class="text-body font-semibold text-muted-foreground">{props.label}</Text>
    </View>
  );
}

/** Stands where a button will be while its job runs: nothing to click, and a band of light
 * travelling along its foot. `bare` leaves its face to what is drawn behind it. */
export function BusyStep(props: { label: string; small?: boolean; bare?: boolean }) {
  return (
    <View
      class={`items-center justify-center overflow-hidden rounded-(--radius) ${props.bare ? "" : "bg-raised"} ${props.small ? "h-7 px-3" : "h-[34px] px-4"}`}
      accessible
      accessibilityLabel={props.label}
      accessibilityState={{ busy: true }}
    >
      <Text class={`font-semibold tabular-nums text-foreground-2 ${props.small ? "text-note" : "text-body"}`}>{props.label}</Text>
      <Band class="absolute inset-x-0 bottom-0 h-0.5" />
    </View>
  );
}

/** Work of unknown length: a band of light travelling along the box, resting in half its color
 * when the user asks for less motion. */
export function Band(props: { class: string }) {
  const width = signal(0);
  const t = sweepOf(() => width() > 0, 1400);
  return (
    <View class={`overflow-hidden ${props.class}`} classList={{ "bg-warning/50": reduceMotion() }} onLayout={(e) => width.set(e.bounds.size.width)}>
      <View
        class="h-full w-2/5 bg-linear-to-r from-warning/0 via-warning to-warning/0"
        style={{ translate: [t.interpolate({ inputRange: [0, 1], outputRange: [-0.4 * width(), width()] }), 0], opacity: reduceMotion() ? 0 : 1 }}
      />
    </View>
  );
}

/** The tick of what is done: it pops in as the step completes. */
export function Tick(props: { size?: number }) {
  const m = createMotion({ enter: { keyframes: { scale: [0.2, 1], opacity: [0, 1] } }, spring: spring.pop });
  return (
    <View style={m.style}>
      <Icon src={checkIcon} size={props.size ?? 13} ink="success" />
    </View>
  );
}

/** A status light. With `pulse` it sends out a ring for as long as a job runs. */
export function Dot(props: { tone: Tone; size?: number; pulse?: boolean }) {
  const size = () => props.size ?? 8;
  return (
    <View class="items-center justify-center" style={{ width: size(), height: size() }}>
      <If when={props.pulse && !reduceMotion()}>
        <View class={`absolute inset-0 rounded-full animate-ping ${toneBg[props.tone]}`} style={{ animationDuration: 1600, animationFrameRate: 30 }} />
      </If>
      <View class={`absolute -inset-0.5 rounded-full ${tint()} ${toneWash[props.tone]}`} />
      <View class={`size-full rounded-full ${tint()} ${toneBg[props.tone]}`} />
    </View>
  );
}

/** A status badge: its tint eases to a new state's color and its word swaps. */
export function Pill(props: { text: string; tone: Tone }) {
  return (
    <View class={`shrink-0 rounded-full px-2.5 py-[3px] ${tint()} ${toneWash[props.tone]}`}>
      <Swap text={props.text} class={`text-note font-semibold ${tint()} ${toneText[props.tone]}`} />
    </View>
  );
}

export function Chip(props: { text: string }) {
  return (
    <View class="rounded-(--radius-row) bg-raised px-[9px] py-[3px]">
      <Text class="text-note text-foreground-2">{props.text}</Text>
    </View>
  );
}

/** One choice of a few, whose thumb slides to the one chosen. Optional `note` puts a quiet
 * second line under each label (e.g. GPU VRAM) highlighted in accent when selected. */
export function Segmented<T extends string | number>(props: {
  label: string;
  value: T;
  options: readonly { value: T; label: string; note?: string }[];
  onChange: (v: T) => void;
}) {
  return (
    <Tabs
      accessibilityLabel={props.label}
      class="flex-row flex-wrap self-start rounded-(--radius) bg-panel p-[3px]"
      indicatorClass="inset-y-[3px] rounded-[9px] bg-lift"
    >
      <Each of={props.options} key={(o) => o.value}>
        {(o) => (
          <Tab
            selected={props.value === o().value}
            onPress={() => props.value !== o().value && props.onChange(o().value)}
            class="group min-w-[76px] items-center justify-center rounded-[9px] px-[18px] py-[7px] focus-visible:ring-2 focus-visible:ring-ring"
          >
            <Text class={`text-body font-semibold text-foreground-2 ${tint()} group-hover:text-foreground group-selected:text-foreground`}>{o().label}</Text>
            <If when={o().note}>
              {(n) => <Text class={`max-w-[300px] text-[11px] text-muted-foreground ${tint()} line-clamp-1 group-selected:text-accent`}>{n()}</Text>}
            </If>
          </Tab>
        )}
      </Each>
    </Tabs>
  );
}

export function Field(props: {
  label: string;
  value: string;
  onChange: (v: string) => void;
  placeholder?: string;
  masked?: boolean;
  bare?: boolean;
  autoFocus?: boolean;
  /** Words, not an address or a code. */
  plain?: boolean;
  class?: string;
  onSubmit?: () => void;
}) {
  return (
    <View class={`min-w-20 flex-1 gap-1.5 ${props.class ?? ""}`}>
      <If when={!props.bare}><Text class="text-note text-muted-foreground">{props.label}</Text></If>
      <BaseInput
        value={props.value}
        onChange={(e) => props.onChange(e.value)}
        onSubmit={() => props.onSubmit?.()}
        placeholder={props.placeholder}
        masked={props.masked}
        autoFocus={props.autoFocus}
        autoCorrect={false}
        accessibilityLabel={props.label}
        class={`h-[34px] rounded-(--radius) border border-input bg-raised px-3 ${props.plain ? "" : "font-mono"} text-body text-foreground ${tint()} placeholder:text-off hover:border-off focus:border-ring`}
      />
    </View>
  );
}

/** The look of everything that opens: it grows out of its trigger and leaves faster than it came. */
export const popup = {
  popupClass: "rounded-(--radius-tile) border border-border-strong bg-popover shadow-lg transition duration-200 ease-settle origin-top",
  popupStartingClass: "opacity-0 scale-[0.96] -translate-y-1.5",
  popupEndingClass: "opacity-0 scale-[0.98] duration-100",
} as const;

/** Asks about one action in a small panel under the button that started it: what it costs and
 * the two answers. A click elsewhere or Escape is a no. */
export function Confirm(props: { button: Omit<ButtonProps, "onPress">; title: string; cost: string; yes: string; danger?: boolean; onYes: () => void }) {
  const open = signal(false);
  return (
    <Popover
      open={open()}
      onOpenChange={(e) => open.set(e.open && !props.button.off)}
      offset={6}
      margin={8}
      {...popup}
      trigger={<Button {...props.button} />}
    >
      <View class="w-[300px] gap-2.5 p-3.5">
        <Text class="text-lead font-semibold text-popover-foreground">{props.title}</Text>
        <Text class="text-body text-foreground-2">{props.cost}</Text>
        <View class="flex-row justify-end gap-2">
          <Button small kind="ghost" label="取消" onPress={() => open.set(false)} />
          <Button
            small
            kind={props.danger ? "danger" : "outline"}
            label={props.yes}
            onPress={() => {
              open.set(false);
              props.onYes();
            }}
          />
        </View>
      </View>
    </Popover>
  );
}
