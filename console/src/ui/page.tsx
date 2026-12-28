// What a page is made of: its header, its cards, the figures in them.

import { type JSX, Text, View } from "nsh";
import { useConsole } from "../context";
import { Button, hint, type Tone, toneText } from "./controls";
import { arrive, tint } from "./motion";
import { Roll, Swap } from "./text";
import { Title } from "./look";

/** A page's title and subtitle, the first to arrive when the page shows. */
export function PageHeader(props: { title: string; sub: string }) {
  return (
    <View class="gap-1.5" style={arrive(0)}>
      <Title size="display" text={props.title} class="text-foreground" />
      <If when={props.sub}><Text class="text-lead tabular-nums text-muted-foreground">{props.sub}</Text></If>
    </View>
  );
}

/** The page's unit: a title, a quiet subtitle, an optional badge. It rises in order when
 * its page shows, and its border brightens under the pointer. */
export function Card(props: { nth: number; title: string; sub?: string; class?: string; badge?: JSX.Element; behind?: JSX.Element; children?: JSX.Element }) {
  return (
    <View class={props.class} style={arrive(props.nth)}>
      <View class={`flex-1 overflow-hidden rounded-(--radius-card) border border-border bg-card ${tint()} hover:border-border-strong`}>
        {props.behind}
        <View class="gap-[18px] px-[27px] py-[25px]">
          <View class="flex-row items-start gap-3">
            <View class="flex-1 gap-1">
              <Title size="title" text={props.title} class="text-foreground" />
              <If when={props.sub}><Text class="text-body text-muted-foreground">{props.sub}</Text></If>
            </View>
            {props.badge}
          </View>
          {props.children}
        </View>
      </View>
    </View>
  );
}

const sizes = {
  figure: { class: "text-figure", line: 46 },
  big: { class: "text-[20px]", line: 28 },
  small: { class: "text-[16px]", line: 24 },
} as const;

/** A labelled figure. Its digits roll to each new value; `words` is for a value that is a
 * sentence, whose text swaps instead; `still` for one that changes all the time, in place. */
export function Metric(props: { label: string; value: string; sub?: string; tip?: string; size?: keyof typeof sizes; tone?: Tone; down?: boolean; words?: boolean; still?: boolean }) {
  const size = () => sizes[props.size ?? "small"];
  const color = () => (props.value === "—" ? "text-muted-foreground" : props.tone === "idle" ? "text-muted-foreground" : props.tone ? toneText[props.tone] : "text-foreground");
  return (
    <View class="gap-[3px]" tooltip={hint(() => props.tip)}>
      <Text class="text-note text-muted-foreground">{props.label}</Text>
      <If when={props.still}><Text class={`font-figure tabular-nums ${size().class} ${tint()} ${color()}`} style={{ lineHeight: size().line }}>{props.value}</Text></If>
      <If when={props.words}>
        <View class="justify-center" style={{ minHeight: size().line }}><Swap text={props.value} class={`text-lead ${tint()} ${color()}`} /></View>
      </If>
      <If when={!props.words && !props.still}>
        <Roll text={props.value} line={size().line} down={props.down} class={`${size().class} ${tint()} ${color()}`} />
      </If>
      <If when={props.sub}><Text class="text-note text-muted-foreground">{props.sub}</Text></If>
    </View>
  );
}

/** Stays where something failed for as long as it is so: the whole reason, and the one thing to do
 * about it. A toast is gone before someone looks back. */
export function Failure(props: { why: string; label: string; onPress: () => void }) {
  return (
    <If when={props.why}>
      <View class="flex-row items-center gap-3" style={arrive(0)} accessibilityLiveRegion="polite">
        <Text class="min-w-0 flex-1 text-body text-destructive select-text">{props.why}</Text>
        <Button small label={props.label} onPress={props.onPress} />
      </View>
    </If>
  );
}

/** A release that is not known to have gone through: the machine may bill on. */
export function ReleaseBar() {
  const c = useConsole();
  return (
    <If when={c.releaseError()}>
      <View class="flex-row flex-wrap items-center gap-2.5 rounded-(--radius) border border-destructive/45 bg-destructive/8 px-[18px] py-3" accessibilityLiveRegion="assertive">
        <Text class="min-w-[260px] flex-1 text-lead font-semibold text-foreground select-text">{c.releaseError()}</Text>
        <Button small kind="danger" label="再释放一次" onPress={c.askRelease} />
        <Button small kind="ghost" label="知道了" onPress={() => c.releaseError.set("")} />
      </View>
    </If>
  );
}
