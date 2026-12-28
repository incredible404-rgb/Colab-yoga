import { computed, createMotion, effect, type JSX, keymap, reduceMotion, Scroll, type ScrollRef, signal, Text, View, type ViewRef } from "nsh";
import { Dialog } from "nsh/base";
import { useConsole } from "../context";
import type { Toast } from "../store";
import { Button } from "../ui/controls";
import { follow, spring } from "../ui/motion";
import { AgentsDialog } from "./AgentsDialog";
import { AppearancePage } from "./Appearance";
import { CommandPalette, type PaletteActions, type PaletteState } from "./CommandPalette";
import { Connection } from "./Connection";
import { Dashboard } from "./Dashboard";
import { ModelManager } from "./ModelManager";
import { Nav } from "./Nav";
import { SignIn } from "./SignIn";
import { TopBar } from "./TopBar";
import { Look, Title } from "../ui/look";

export function Shell() {
  const c = useConsole();
  return (
    <Look><View class="flex-1 bg-background">
      <If when={c.signingIn()} else={<Main />}><SignIn /></If>
      <Toasts />
      <Ask />
      <QuitDialog />
      <ModelManager />
      <AgentsDialog />
    </View></Look>
  );
}

const HF_LINK_RE = /^https?:\/\/(?:www\.)?huggingface\.co\/[^\s]+/i;

function pickHfLink(links: readonly string[]): string {
  return links.find((u) => HF_LINK_RE.test(u.trim()))?.trim() ?? "";
}

function Main() {
  const c = useConsole();
  const dropLink = signal("");
  const width = signal(0);
  // Where the log would leave the page too narrow for its cards, the rail makes room for it.
  const tucked = computed(() => c.logsOpen() && width() > 0 && width() - RAIL - DRAWER < PAGE_ROOM);
  let rail: ViewRef | undefined;
  effect(() => {
    tucked();
    if (!reduceMotion()) rail?.animateLayout({ type: "spring", ...spring.glide });
  });
  return (
    <View
      testID="shell-root"
      class="flex-1"
      onLayout={(e) => width.set(e.bounds.size.width)}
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
        <View ref={(v) => (rail = v)} class="overflow-hidden" style={{ width: tucked() ? 0 : RAIL }}>
          <View class="absolute bottom-0 right-0 top-0"><Nav /></View>
        </View>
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
            <View class="max-w-[520px] items-center gap-2 rounded-(--radius-card) border border-accent/70 bg-popover px-8 py-6 shadow-lg">
              <Title size="title" text="松手检查这个模型" class="text-popover-foreground" />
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
        <If when={c.page() === "look"}><PageScroll><AppearancePage /></PageScroll></If>
      </View>
    );
  }
}

function PaletteHost() {
  const c = useConsole();
  const open = signal(false);
  keymap.bind("mod+k", () => {
    if (!open() && (c.ask() || c.quitAsk() || c.manageOpen() || c.agents().open)) return;
    open.set(!open());
  });
  const state = computed<PaletteState>(() => {
    const visibleIds = new Set<string>();
    for (const g of c.visibleGroups()) for (const m of g.models) visibleIds.add(m.id);
    const servedId = c.served()?.model?.id ?? "";
    const switchingId = c.loadingId();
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
      webURL: c.webURL(),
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
    onOpenLook: () => c.page.set("look"),
    onOpenDashboard: () => c.page.set("dashboard"),
    onOpenManage: c.openManage,
    onRelease: c.askRelease,
    onToggleLogs: () => {
      c.logsOpen.set(!c.logsOpen());
      c.logsAlert.set(false);
    },
    onToggleTheme: () => c.setTheme(c.theme() === "dark" ? "light" : "dark"),
  };
  const blocked = () => !!(c.ask() || c.quitAsk() || c.manageOpen() || c.agents().open);
  return <CommandPalette open={open()} blocked={blocked()} onClose={() => open.set(false)} state={state()} actions={actions} />;
}

function PageScroll(props: { children: JSX.Element }) {
  return (
    <Scroll class="flex-1" contentClass="px-8 pb-9 pt-7">
      <View class="mx-auto w-full max-w-[1176px] gap-[22px]">{props.children}</View>
    </Scroll>
  );
}

const RAIL = 280;
const DRAWER = 400;
/** What the page needs beside the log. */
const PAGE_ROOM = 560;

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
  const all = () => [...c.serverLog(), ...c.logs()].join("\n");
  return (
    <View class="flex-1 gap-2.5 p-4">
      <View class="flex-row items-center gap-1">
        <View class="flex-1"><Title size="head" text="运行日志" /></View>
        <Button small kind="ghost" label="复制" name="复制日志" onPress={() => c.copy(all(), "已复制日志")} />
        <Button small kind="ghost" label="清空" name="清空日志" onPress={c.clearLogs} />
        <Button small kind="ghost" label="收起" name="收起日志" onPress={() => c.logsOpen.set(false)} />
      </View>
      {/* Each has its own end to follow: in one list the latest of the first would be out of view. */}
      <If when={c.serverLog().length}><LogPart name="后端" lines={c.serverLog().slice(-120)} /></If>
      <LogPart name="本机" lines={c.logs()} />
    </View>
  );
}

/** One of the two logs. It opens at its latest line and stays there as lines come, until the reader
 * scrolls up; then it holds still and offers the way back. */
function LogPart(props: { name: string; lines: string[] }) {
  let scroll: ScrollRef | undefined;
  let [content, view] = [0, 0];
  const following = signal(true);
  const toEnd = (animated: boolean) => scroll?.scrollToEnd({ animated });
  return (
    <View class="min-h-0 flex-1 gap-1.5">
      <Text class="text-note text-muted-foreground">{props.name}</Text>
      <View class="min-h-0 flex-1">
        <Scroll
          ref={(v) => (scroll = v)}
          class="flex-1 rounded-(--radius-tile) bg-card"
          contentClass="p-3"
          scrollEventThrottle={100}
          onLayout={(e) => {
            view = e.bounds.size.height;
            if (following()) toEnd(false);
          }}
          onScroll={(e) => following.set(content - view - e.offset.y < 24)}
        >
          <View onLayout={(e) => {
            content = e.bounds.size.height + 24;
            if (following()) toEnd(false);
          }}>
            <If when={props.lines.length} else={<Text class="text-note text-muted-foreground">现在是空的。唤醒、加载和报错都会记在这里。</Text>}>
              <Text class="font-mono text-note text-foreground-2 select-text">{props.lines.join("\n")}</Text>
            </If>
          </View>
        </Scroll>
        <If when={!following()}>
          <View class="absolute bottom-3 right-3.5">
            <Button small kind="ink" label="回到最新" name={`回到最新：${props.name}`} onPress={() => {
              following.set(true);
              toEnd(!reduceMotion());
            }} />
          </View>
        </If>
      </View>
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
          class="text-body font-semibold text-accent"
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
        <Title size="title" text={last()?.title ?? ""} class="text-popover-foreground" />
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

/** What leaving would leave behind, and the ways to go. */
function QuitDialog() {
  const c = useConsole();
  const last = signal(c.quitAsk());
  effect(() => {
    const now = c.quitAsk();
    if (now) last.set(now);
  });
  return (
    <Dialog
      open={c.quitAsk() !== null}
      onOpenChange={(e) => !e.open && c.quitAsk.set(null)}
      role="alertdialog"
      animation="fade"
      accessibilityLabel={last()?.title}
      accessibilityDescription={last()?.body}
      backdropClass="bg-black/35"
      class="m-auto w-[460px] gap-5 rounded-(--radius-card) border border-border-strong bg-popover p-6 shadow-lg"
    >
      <View class="gap-2">
        <Title size="title" text={last()?.title ?? ""} class="text-popover-foreground" />
        <Text class="text-lead text-foreground-2">{last()?.body}</Text>
      </View>
      <View class="flex-row justify-end gap-2">
        <Button kind="ghost" label="取消" onPress={() => c.quitAsk.set(null)} />
        <Each of={last()?.ways ?? []} key={(w) => w.label}>
          {(w) => <Button kind={w().danger ? "danger" : "outline"} label={w().label} onPress={() => {
            c.quitAsk.set(null);
            w().run();
          }} />}
        </Each>
      </View>
    </Dialog>
  );
}
