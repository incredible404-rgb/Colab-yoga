// What a page is made of: its header, its cards, the figures in them.

import { type JSX, Text, View } from "nsh";
import { hint, type Tone, toneText } from "./controls";
import { arrive } from "./motion";
import { Roll, Swap } from "./text";

/** A page's title and subtitle, the first to arrive when the page shows. */
export function PageHeader(props: { title: string; sub: string }) {
  return (
    <View class="gap-1.5" style={arrive(0)}>
      <Text role="header" class="font-serif text-display text-foreground">{props.title}</Text>
      <If when={props.sub}><Text class="text-lead tabular-nums text-muted-foreground">{props.sub}</Text></If>
    </View>
  );
}

/** The page's unit: a serif title, a quiet subtitle, an optional badge. It rises in order when
 * its page shows, and its border brightens under the pointer. */
export function Card(props: { nth: number; title: string; sub: string; class?: string; badge?: JSX.Element; behind?: JSX.Element; children?: JSX.Element }) {
  return (
    <View class={props.class} style={arrive(props.nth)}>
      <View class="flex-1 overflow-hidden rounded-(--radius-card) border border-border bg-card transition-colors duration-200 hover:border-border-strong">
        {props.behind}
        <View class="gap-[18px] p-6">
          <View class="flex-row items-start gap-3">
            <View class="flex-1 gap-1">
              <Text role="header" class="font-serif text-title text-foreground">{props.title}</Text>
              <Text class="text-body text-muted-foreground">{props.sub}</Text>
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
 * sentence, whose text swaps instead. */
export function Metric(props: { label: string; value: string; sub?: string; tip?: string; size?: keyof typeof sizes; tone?: Tone; down?: boolean; words?: boolean }) {
  const size = () => sizes[props.size ?? "small"];
  const color = () => (props.value === "—" ? "text-muted-foreground" : props.tone === "idle" ? "text-muted-foreground" : props.tone ? toneText[props.tone] : "text-foreground");
  return (
    <View class="gap-[3px]" tooltip={hint(() => props.tip)}>
      <Text class="text-note text-muted-foreground">{props.label}</Text>
      <If when={props.words} else={<Roll text={props.value} line={size().line} down={props.down} class={`${size().class} transition-colors duration-200 ${color()}`} />}>
        <View class="justify-center" style={{ minHeight: size().line }}><Swap text={props.value} class={`text-lead transition-colors duration-200 ${color()}`} /></View>
      </If>
      <If when={props.sub}><Text class="text-note text-muted-foreground">{props.sub}</Text></If>
    </View>
  );
}
