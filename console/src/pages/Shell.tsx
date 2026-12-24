import { computed, createAnimatedValue, createMotion, Easing, effect, type JSX, keymap, reduceMotion, Scroll, type ScrollRef, setColorScheme, Shader, signal, Text, token, View, type ViewRef } from "nsh";
import { Dialog } from "nsh/base";
import theme from "../../theme.json";
import { PageViewport, useConsole, type ViewportTracker } from "../context";
import type { Toast } from "../store";
import { Button } from "../ui/controls";
import { atOnce, follow, spring } from "../ui/motion";
import { CommandPalette, type PaletteActions, type PaletteState } from "./CommandPalette";
import { Connection } from "./Connection";
import { Dashboard } from "./Dashboard";
import { ModelManager } from "./ModelManager";
import { Nav } from "./Nav";
import { SignIn } from "./SignIn";
import { TopBar } from "./TopBar";

export function Shell() {
  const c = useConsole();
  return (
    <View class="flex-1 bg-background">
      <If when={c.signingIn()} else={<Main />}><SignIn /></If>
      <Toasts />
      <Ask />
      <QuitDialog />
      <ModelManager />
      <ThemeCurtain />
    </View>
  );
}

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
      if (next !== c.theme()) return;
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

const HF_LINK_RE = /^https?:\/\/(?:www\.)?huggingface\.co\/[^\s]+/i;

function pickHfLink(links: readonly string[]): string {
  return links.find((u) => HF_LINK_RE.test(u.trim()))?.trim() ?? "";
}

function Main() {
  const c = useConsole();
  const dropLink = signal("");
  return (
    <View
      testID="shell-root"
      class="flex-1"
      onFileDragEnter={(e) => {
        const hf = pickHfLink(e.links);
        if (hf) dropLink.set(hf);
      }}
      onFileDragLeave={() => dropLink.set("")}
      onFileDrop={(e) => {
        dropLink.set("");
        const hf = pickHfLink(e.links);
        if (hf) c.dropHfLink(hf);
      }}
    >
      <TopBar />
      <View class="min-h-0 flex-1 flex-row">
        <Nav />
        <Page />
        <Logs />
      </View>
      <PaletteHost />
      <If when={dropLink()}>
        {(link) => (
          <View
            class="absolute inset-0 items-center justify-center bg-background/80 p-8"
            style={{ pointerEvents: "none" }}
          >
            <View class="max-w-[520px] items-center gap-2 rounded-(--radius-card) border border-clay/70 bg-popover px-8 py-6 shadow-lg">
              <Text class="font-serif text-title text-popover-foreground">松手检查这个模型</Text>
              <Text class="font-mono text-note text-foreground-2 line-clamp-1">{link()}</Text>
              <Text class="text-note text-muted-foreground">将打开「管理模型」并检查 G4 显存匹配版本</Text>
            </View>
          </View>
        )}
      </If>
    </View>
  );

  function Page() {
    return (
      <View class="min-w-0 flex-1">
        <If when={c.page() === "dashboard"}><PageScroll><Dashboard /></PageScroll></If>
        <If when={c.page() === "connection"}><PageScroll><Connection /></PageScroll></If>
      </View>
    );
  }
}

function PaletteHost() {
  const c = useConsole();
  const open = signal(false);
  keymap.bind("mod+k", () => {
    if (!open() && (c.ask() || c.quitAsk() || c.manageOpen())) return;
    open.set(!open());
  });
  const state = computed<PaletteState>(() => {
    const visibleIds = new Set<string>();
    for (const g of c.visibleGroups()) for (const m of g.models) visibleIds.add(m.id);
    const servedId = c.served()?.model?.id ?? "";
    const switchingId = c.switching()?.id ?? "";
    return {
      os: c.host.os,
      gpu: c.gpu(),
      connected: c.connected(),
      active: c.account().active,
      waking: !!c.wake(),
      grabbing: !!c.wake()?.grab,
      releasing: c.releasing(),
      loadingModel: c.loadingModel(),
      servedName: c.served()?.model?.name ?? c.served()?.alias ?? "",
      tsURL: c.tsURL(),
      keepMode: c.kept().mode,
      keepMinutes: c.kept().minutes,
      theme: c.theme(),
      logsOpen: c.logsOpen(),
      page: c.page(),
      loggedIn: c.account().loggedIn,
      models: c.catalog().models.map((m) => ({
        id: m.id,
        name: m.name,
        alias: m.alias,
        sizeGB: m.sizeGB,
        running: servedId === m.id,
        loading: switchingId === m.id,
        hidden: !visibleIds.has(m.id),
      })),
    };
  });
  const actions: PaletteActions = {
    onWake: () => void c.startWake(),
    onGrab: () => void c.startGrab(),
    onStopGrab: c.stopGrab,
    onLoadModel: c.askSwitch,
    onOpenWeb: c.openWeb,
    onKeepTouch: () => void c.touch(),
    onExtendUntil: c.extendUntilHour,
    onSetIdleMinutes: (m) => c.setIdle(m),
    onOpenConnection: () => c.page.set("connection"),
    onOpenDashboard: () => c.page.set("dashboard"),
    onOpenManage: c.openManage,
    onRelease: c.askRelease,
    onToggleLogs: () => {
      c.logsOpen.set(!c.logsOpen());
      c.logsAlert.set(false);
    },
    onToggleTheme: () => c.setTheme(c.theme() === "dark" ? "light" : "dark"),
  };
  const blocked = () => !!(c.ask() || c.quitAsk() || c.manageOpen());
  return <CommandPalette open={open()} blocked={blocked()} onClose={() => open.set(false)} state={state()} actions={actions} />;
}

function PageScroll(props: { children: JSX.Element }) {
  const visible = signal(true);
  let scrollY = 0;
  let viewH = 0;
  let innerY = 0;
  let cardY = 0;
  let cardH = 0;
  const recompute = () => {
    const next = viewH <= 0 || cardH <= 0 ? true : innerY + cardY + cardH > scrollY && innerY + cardY < scrollY + viewH;
    if (next !== visible()) visible.set(next);
  };
  const tracker: ViewportTracker = {
    reportCard(top, height) {
      cardY = top;
      cardH = height;
      recompute();
    },
    visible: () => visible(),
  };
  return (
    <PageViewport.Provider value={tracker}>
      <Scroll
        class="flex-1"
        contentClass="px-8 pb-9 pt-7"
        scrollEventThrottle={100}
        onLayout={(e) => {
          viewH = e.bounds.size.height;
          recompute();
        }}
        onScroll={(e) => {
          scrollY = e.offset.y;
          viewH = e.size.height;
          recompute();
        }}
      >
        <View
          class="mx-auto w-full max-w-[1176px] gap-[22px]"
          onLayout={(e) => {
            innerY = e.bounds.origin.y;
            recompute();
          }}
        >
          {props.children}
        </View>
      </Scroll>
    </PageViewport.Provider>
  );
}

const DRAWER = 400;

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

function Ask() {
  const c = useConsole();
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

/** Three-button quit dialog when a GPU is billing (aligned with main@931fb38 keep.go). */
function QuitDialog() {
  const c = useConsole();
  const body = () => {
    const r = c.rate().rate;
    const cost = r > 0 ? `每小时约 ${r.toFixed(1)} CU。` : "";
    return `${cost}退出只是关掉这个程序，GPU 照旧：${c.keepText()}。`;
  };
  return (
    <Dialog
      open={c.quitAsk() !== null}
      onOpenChange={(e) => !e.open && c.quitAsk.set(null)}
      role="alertdialog"
      animation="fade"
      accessibilityLabel="GPU 还在计费，确定退出？"
      accessibilityDescription={body()}
      backdropClass="bg-black/35"
      class="m-auto w-[440px] gap-5 rounded-(--radius-card) border border-border-strong bg-popover p-6 shadow-lg"
    >
      <View class="gap-2">
        <Text role="header" class="font-serif text-title text-popover-foreground">GPU 还在计费，确定退出？</Text>
        <Text class="text-lead text-foreground-2">{body()}</Text>
      </View>
      <View class="flex-row justify-end gap-2">
        <Button kind="ghost" label="取消" onPress={() => c.quitAsk.set(null)} />
        <Button kind="danger" label="释放并退出" onPress={() => c.quitAsk()?.onReleaseAndQuit()} />
        <Button kind="outline" label="留着，只退出" onPress={() => c.quitAsk()?.onKeepAndQuit()} />
      </View>
    </Dialog>
  );
}
