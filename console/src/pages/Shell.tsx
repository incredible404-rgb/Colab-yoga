import { createAnimatedValue, createMotion, Easing, effect, type JSX, reduceMotion, Scroll, type ScrollRef, setColorScheme, Shader, signal, Text, token, View, type ViewRef } from "nsh";
import { Dialog } from "nsh/base";
import theme from "../../theme.json";
import { useConsole } from "../context";
import type { Toast } from "../store";
import { Button } from "../ui/controls";
import { atOnce, follow, spring } from "../ui/motion";
import { Connection } from "./Connection";
import { Dashboard } from "./Dashboard";
import { Nav } from "./Nav";
import { SignIn } from "./SignIn";
import { TopBar } from "./TopBar";

/** The whole window: a top bar that never scrolls (status and the session's steps), a left rail
 * (pages, model library, account), the page, and a log drawer. Until a Google account is bound
 * it is the sign-in page alone. */
export function Shell() {
  const c = useConsole();
  return (
    <View class="flex-1 bg-background">
      <If when={c.signingIn()} else={<Main />}><SignIn /></If>
      <Toasts />
      <Ask />
      <ThemeCurtain />
    </View>
  );
}

// The new theme's ground opens out from the button that asked for it, at the foot of the left
// rail, its edge lit; once it covers the window the theme changes under it and it lifts.
const CURTAIN = /* wgsl */ `
struct Uniforms { ground: vec4f, edge: vec4f, open: f32, veil: f32 }
fn shade(uv: vec2f) -> vec4f {
  let origin = vec2f(247.0, nsh.size.y - 29.0);
  let far = distance(origin, vec2f(nsh.size.x, 0.0)) + 60.0;
  let d = distance(uv * nsh.size, origin) - far * uniforms.open;
  let inside = smoothstep(1.0, -1.0, d);
  let lit = exp(-pow(d / 22.0, 2.0)) * (1.0 - uniforms.open) * 0.7;
  let color = mix(uniforms.ground.rgb, uniforms.edge.rgb, lit);
  return vec4f(color, max(inside, lit) * uniforms.veil);
}`;

function ThemeCurtain() {
  const c = useConsole();
  const ground = signal<string | null>(null);
  const opening = createAnimatedValue(0);
  const veil = createAnimatedValue(1);
  let shown = c.theme();
  setColorScheme(shown);
  effect(() => {
    const next = c.theme();
    if (next === shown) return;
    shown = next;
    void (async () => {
      if (!reduceMotion()) {
        opening.set(0);
        veil.set(1);
        ground.set(theme.cssVars[next].background);
        await opening.timing(1, { duration: 380, easing: Easing.bezier(0.45, 0, 0.35, 1) });
      }
      if (next !== c.theme()) return; // asked back on the way: the later run has the curtain
      atOnce(() => setColorScheme(next));
      if (!ground()) return;
      await veil.timing(0, { duration: 240, easing: "easeOut" });
      if (next === c.theme()) ground.set(null);
    })();
  });
  return (
    <If when={ground()}>
      {(g) => <Shader class="absolute inset-0 pointer-events-none" source={CURTAIN} uniforms={{ ground: g(), edge: token("clay"), open: opening, veil }} accessibilityElementsHidden />}
    </If>
  );
}

function Main() {
  const c = useConsole();
  return (
    <View class="flex-1">
      <TopBar />
      <View class="min-h-0 flex-1 flex-row">
        <Nav />
        <Page />
        <Logs />
      </View>
    </View>
  );

  function Page() {
    return (
      <View class="min-w-0 flex-1">
        {/* Each page keeps a scroll place of its own and brings its cards in one after another. */}
        <If when={c.page() === "dashboard"}><PageScroll><Dashboard /></PageScroll></If>
        <If when={c.page() === "connection"}><PageScroll><Connection /></PageScroll></If>
      </View>
    );
  }
}

function PageScroll(props: { children: JSX.Element }) {
  return (
    <Scroll class="flex-1" contentClass="px-8 pb-9 pt-7">
      <View class="mx-auto w-full max-w-[1176px] gap-[22px]">{props.children}</View>
    </Scroll>
  );
}

const DRAWER = 400;

/** The log drawer: it slides in from the right edge and the page narrows in step. */
function Logs() {
  const c = useConsole();
  const at = follow(() => (c.logsOpen() ? 1 : 0), "glide");
  let drawer: ViewRef | undefined;
  const width = signal(c.logsOpen() ? DRAWER : 0);
  effect(() => {
    const to = c.logsOpen() ? DRAWER : 0;
    if (!reduceMotion()) drawer?.animateLayout({ type: "spring", ...spring.glide });
    width.set(to);
  });
  return (
    <View ref={(v) => (drawer = v)} class="overflow-hidden" style={{ width: width() }}>
      <View class="absolute bottom-0 left-0 top-0 border-l border-border bg-panel" style={{ width: DRAWER, opacity: at }}>
        <If when={c.logsOpen()}><LogBody /></If>
      </View>
    </View>
  );
}

function LogBody() {
  const c = useConsole();
  let scroll: ScrollRef | undefined;
  effect(() => {
    c.logs();
    queueMicrotask(() => scroll?.scrollToEnd({ animated: false }));
  });
  const all = () => [...c.serverLog(), ...c.logs()].join("\n");
  return (
    <View class="flex-1 gap-2.5 p-4">
      <View class="flex-row items-center gap-1">
        <Text role="header" class="flex-1 font-serif text-head text-foreground">运行日志</Text>
        <Button small kind="ghost" label="复制" name="复制日志" onPress={() => c.copy(all(), "已复制日志")} />
        <Button small kind="ghost" label="清空" name="清空日志" onPress={c.clearLogs} />
        <Button small kind="ghost" label="收起" name="收起日志" onPress={() => c.logsOpen.set(false)} />
      </View>
      <Scroll ref={(v) => (scroll = v)} class="flex-1 rounded-[10px] border border-border bg-card" contentClass="gap-2 p-3">
        <If when={c.serverLog().length}>
          <Text class="text-note text-muted-foreground">云端服务端</Text>
          <Text class="font-mono text-note text-foreground-2 select-text">{c.serverLog().slice(-120).join("\n")}</Text>
        </If>
        <Text class="text-note text-muted-foreground">本机</Text>
        <Text class="font-mono text-note text-foreground-2 select-text">{c.logs().join("\n")}</Text>
      </Scroll>
    </View>
  );
}

// ─── What shows over the page ─────────────────────────────────────────────────

function Toasts() {
  const c = useConsole();
  return (
    <View class="absolute inset-x-0 bottom-6 items-center gap-2" style={{ pointerEvents: "box-none" }}>
      <Each of={c.toasts()} key={(t) => t.id}>{(t) => <ToastCard toast={t()} />}</Each>
    </View>
  );
}

function ToastCard(props: { toast: Toast }) {
  const c = useConsole();
  const toast = props.toast;
  const m = createMotion({ enter: { keyframes: { opacity: [0, 1], translateY: [28, 0], scale: [0.94, 1] } }, spring: spring.fly });
  const leave = async () => {
    await m.play({ duration: 180, easing: "easeIn", keyframes: { opacity: [1, 0], translateY: [0, 12], scale: [1, 0.97] } });
    c.dropToast(toast.id);
  };
  setTimeout(() => void leave(), toast.undo ? 6000 : 3800);
  return (
    <View role="status" style={m.style} class="max-w-[560px] flex-row items-center gap-3 rounded-(--radius-tile) bg-primary py-2.5 pl-4 pr-4 shadow-lg">
      <Text class="shrink text-body text-primary-foreground">{toast.text}</Text>
      <If when={toast.undo}>
        <Text
          role="button"
          class="text-body font-semibold text-clay"
          onPress={() => {
            toast.undo!();
            void leave();
          }}
        >撤销</Text>
      </If>
    </View>
  );
}

/** The questions that stop everything else: what cuts every way in at once, and what was picked
 * from a menu, which leaves nothing on screen to anchor a panel to. */
function Ask() {
  const c = useConsole();
  // Kept while the dialog fades out, so its words do not vanish before it does.
  const last = signal(c.ask());
  effect(() => {
    const now = c.ask();
    if (now) last.set(now);
  });
  return (
    <Dialog
      open={c.ask() !== null}
      onOpenChange={(e) => !e.open && c.ask.set(null)}
      role="alertdialog"
      animation="fade"
      accessibilityLabel={last()?.title}
      accessibilityDescription={last()?.body}
      backdropClass="bg-black/35"
      class="m-auto w-[420px] gap-5 rounded-(--radius-card) border border-border-strong bg-popover p-6 shadow-lg"
    >
      <View class="gap-2">
        <Text role="header" class="font-serif text-title text-popover-foreground">{last()?.title}</Text>
        <Text class="text-lead text-foreground-2">{last()?.body}</Text>
      </View>
      <View class="flex-row justify-end gap-2">
        <Button kind="ghost" label="取消" onPress={() => c.ask.set(null)} />
        <Button
          kind={last()?.danger ? "danger" : "outline"}
          label={last()?.yes ?? ""}
          onPress={() => {
            const run = c.ask()?.run;
            c.ask.set(null);
            run?.();
          }}
        />
      </View>
    </Dialog>
  );
}
