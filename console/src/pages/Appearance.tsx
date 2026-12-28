// The appearance page: a style to start from, then a background, an accent and the fonts. The same can
// be done by an agent (set_appearance in agents.ts).

import { type JSX, signal, Text, View, type ViewRef } from "nsh";
import { Button as BaseButton } from "nsh/base";
import { useConsole } from "../context";
import { accentOf, type Appearance, BLUE, DEFAULT_LOOK, isDefault, mergeLook, type Mode, paletteOf, serifOf, type Style, STYLES, styles } from "../core/look";
import { Button, Field, hint, Segmented } from "../ui/controls";
import { spreadFrom } from "../ui/look";
import { feel, tint } from "../ui/motion";
import { Card, PageHeader, ReleaseBar } from "../ui/page";

type Named = readonly [color: string, name: string];
const CANVASES: Record<Mode, readonly Named[]> = {
  dark: [["#000000", "纯黑"], ["#0C0C0E", "墨黑"], ["#141416", "炭灰"], ["#0B1020", "深蓝"], ["#1F1E1D", "暖灰"]],
  light: [["#FFFFFF", "纯白"], ["#FAFAFA", "浅灰"], ["#FAF9F5", "米白"], ["#F3F6FB", "浅蓝"], ["#FBF4EC", "浅杏"]],
};
const ACCENTS: readonly Named[] = [[BLUE.dark, "蓝"], ["#8B7CF6", "紫"], ["#E36BAE", "粉"], ["#D97757", "陶土"], ["#E0A030", "琥珀"], ["#3FB68B", "绿"], ["#A1A1AA", "灰"]];

export function AppearancePage() {
  const c = useConsole();
  const change = (from: ViewRef | undefined, by: Partial<Appearance>) => void spreadFrom(from, () => c.setLook(mergeLook(c.look(), by)));
  let reset: ViewRef | undefined;
  let sides: ViewRef | undefined;
  const font = signal(c.look().font ?? "");
  const saveFont = () => c.setLook(mergeLook(c.look(), { font: font().trim() }));
  return (
    <>
      <PageHeader title="外观" sub="改了马上生效，只存在这台电脑。" />
      <ReleaseBar />
      <Card
        nth={1}
        title="样式"
        sub="从一套开始，再改下面的颜色和字体。"
        badge={
          <View ref={(v) => (reset = v)}>
            <Button kind="ghost" label="恢复默认" off={isDefault(c.look()) ? "现在就是默认" : ""} onPress={() => void spreadFrom(reset, () => {
              font.set("");
              c.setLook(DEFAULT_LOOK);
            })} />
          </View>
        }
      >
        <View class="flex-row flex-wrap gap-3.5">
          <Each of={STYLES}>{(id) => <StyleTile style={styles[id()]} onPick={(from) => change(from, { style: id() })} />}</Each>
        </View>
        <View ref={(v) => (sides = v)} class="self-start">
          <Segmented
            label="明暗"
            value={c.theme()}
            options={[{ value: "dark", label: "深色" }, { value: "light", label: "浅色" }]}
            onChange={(mode: Mode) => void spreadFrom(sides, () => c.setTheme(mode))}
          />
        </View>
      </Card>
      <Card nth={2} title="颜色" sub="选一个底色和一个强调色，其余的颜色会跟着算好。">
        <Labeled name="底色">
          <Swatches name="底色" of={CANVASES[c.theme()]} now={paletteOf(c.look(), c.theme()).background} onPick={(from, v) => change(from, { canvas: { [c.theme()]: v } })} />
        </Labeled>
        <Labeled name="强调色">
          <Swatches name="强调色" of={ACCENTS} now={accentOf(c.look(), c.theme())} onPick={(from, v) => change(from, { accent: v })} />
        </Labeled>
      </Card>
      <Card nth={3} title="字体" sub="标题可以单独换成衬线。">
        <Segmented
          label="标题"
          value={serifOf(c.look()) ? "serif" : "sans"}
          options={[{ value: "sans", label: "黑体" }, { value: "serif", label: "衬线" }]}
          onChange={(titles: "sans" | "serif") => c.setLook(mergeLook(c.look(), { titles }))}
        />
        <Labeled name="界面字体">
          <View class="w-full max-w-[420px] flex-row gap-2">
            <Field bare plain label="界面字体" value={font()} onChange={font.set} placeholder="已装字体的名字，留空用默认" onSubmit={saveFont} />
            <Button label="应用" onPress={saveFont} />
          </View>
        </Labeled>
      </Card>
      <Text class="text-body text-muted-foreground">也可以让接上 MCP 的 agent 来改：说想要的样子就行，它能单独改每一种颜色。</Text>
    </>
  );
}

function Labeled(props: { name: string; children: JSX.Element }) {
  return (
    <View class="gap-2">
      <Text class="text-note text-muted-foreground">{props.name}</Text>
      {props.children}
    </View>
  );
}

/** A style, shown by a small window in its own colors. */
function StyleTile(props: { style: Style; onPick: (from: ViewRef | undefined) => void }) {
  const c = useConsole();
  let tile: ViewRef | undefined;
  const name = () => props.style.name[c.theme()];
  const p = () => props.style.palette[c.theme()];
  const on = () => c.look().style === props.style.id;
  const bar = (width: number, height: number, color: () => string) =>
    <View style={{ width, height, borderRadius: height / 2, backgroundColor: color() }} />;
  return (
    <BaseButton
      ref={(v: ViewRef) => (tile = v)}
      role="radio"
      accessibilityState={{ checked: on() }}
      accessibilityLabel={`样式：${name()}`}
      onPress={() => props.onPick(tile)}
      class={`w-[210px] gap-2.5 rounded-(--radius-tile) border p-2 pb-2.5 ${feel()} active:scale-[0.98] motion-reduce:active:scale-100 ${on() ? "border-accent" : "border-border hover:border-border-strong"}`}
    >
      <View class="h-[84px] flex-row overflow-hidden rounded-(--radius-row) border" style={{ backgroundColor: p().background, borderColor: p().border }}>
        <View class="w-[52px] gap-1.5 px-[7px] py-[9px]" style={{ backgroundColor: p().sidebar }}>
          {bar(26, 4, () => p().text)}
          <View class="h-[11px] rounded-[3px]" style={{ backgroundColor: p().raised }} />
          {bar(30, 4, () => p().textMuted)}
          {bar(22, 4, () => p().textMuted)}
        </View>
        <View class="flex-1 p-[9px]">
          <View class="flex-1 gap-[7px] rounded-[5px] border p-2" style={{ backgroundColor: p().card, borderColor: p().border }}>
            {bar(54, 5, () => p().text)}
            {bar(88, 4, () => p().gauge)}
            <View class="flex-row gap-[5px]">
              {bar(26, 9, () => p().button)}
              {bar(16, 9, () => p().accent)}
            </View>
          </View>
        </View>
      </View>
      <View class="flex-row items-center gap-2 px-1">
        <Text class="text-body font-semibold text-foreground">{name()}</Text>
        <Text class="text-note text-muted-foreground">{props.style.note}</Text>
      </View>
    </BaseButton>
  );
}

/** Colors to pick from, and a field for any other. */
function Swatches(props: { name: string; of: readonly Named[]; now: string; onPick: (from: ViewRef | undefined, color: string) => void }) {
  const typed = signal<string | null>(null); // null follows the color in use
  const wrong = signal(false);
  let use: ViewRef | undefined;
  const pick = (from: ViewRef | undefined, color: string) => {
    typed.set(null);
    wrong.set(false);
    props.onPick(from, color);
  };
  const take = () => {
    const text = (typed() ?? props.now).trim();
    const color = text.startsWith("#") ? text : `#${text}`;
    if (/^#[0-9A-Fa-f]{6}$/.test(color)) pick(use, color.toUpperCase());
    else wrong.set(true);
  };
  return (
    <View class="gap-1">
      <View class="flex-row flex-wrap items-center gap-2.5" role="radiogroup">
        <Each of={props.of} key={(s) => s[1]}>{(s) => <Swatch color={s()[0]} name={s()[1]} on={props.now === s()[0]} onPick={(from) => pick(from, s()[0])} />}</Each>
        <View class="w-[112px] flex-row"><Field bare label={`自定义${props.name}`} value={typed() ?? props.now} onChange={typed.set} onSubmit={take} /></View>
        <View ref={(v) => (use = v)}><Button small kind="ghost" label="用这个" name={`用这个${props.name}`} onPress={take} /></View>
      </View>
      {/* Its line is kept, so that what is below stays. */}
      <Text class="min-h-[18px] text-note text-destructive">{wrong() ? "这个颜色认不出来，写成 #4C7DFF 这样的六位。" : ""}</Text>
    </View>
  );
}

function Swatch(props: { color: string; name: string; on: boolean; onPick: (from: ViewRef | undefined) => void }) {
  let dot: ViewRef | undefined;
  return (
    <BaseButton
      ref={(v: ViewRef) => (dot = v)}
      role="radio"
      accessibilityState={{ checked: props.on }}
      accessibilityLabel={props.name}
      tooltip={hint(() => `${props.name} ${props.color}`)}
      onPress={() => props.onPick(dot)}
      class={`size-[30px] items-center justify-center rounded-full border-2 ${feel()} active:scale-90 motion-reduce:active:scale-100 ${props.on ? "border-foreground" : "border-transparent"}`}
    >
      <View class={`size-[22px] rounded-full border border-border-strong ${tint()}`} style={{ backgroundColor: props.color }} />
    </BaseButton>
  );
}
