import { type Bounds, computed, createMotion, effect, reduceMotion, signal, Text, View, type ViewRef } from "nsh";
import { Button as BaseButton, Menu, MenuItem, MenuSeparator, Popover } from "nsh/base";
import { useConsole } from "../context";
import { mmss, regionOf, shortGPU } from "../core/format";
import type { Model } from "../core/models";
import { WAKE_DOING } from "../core/wake";
import checkIcon from "../icons/check.svg";
import chevronIcon from "../icons/chevron-down.svg";
import { grabLineOf, grabOff, type Step, stepOf, wakeOff } from "../steps";
import { GPUS } from "../store";
import { BusyStep, Button, DoneStep, Dot, hint, Icon, type Ink, popup, type Tone } from "../ui/controls";
import { popping } from "../ui/live";
import { feel, glideLayout, tint } from "../ui/motion";
import { Roll, Swap } from "../ui/text";
import { OLD_SERVER } from "../ways";
import { Title } from "../ui/look";

export function TopBar() {
  const c = useConsole();
  const line = computed(() => runtimeLine(c));
  const places = { wake: signal<Bounds | null>(null), load: signal<Bounds | null>(null), chat: signal<Bounds | null>(null) };
  return (
    <View class="h-[60px] flex-row items-center gap-3.5 border-b border-border bg-panel px-[22px]" role="toolbar" accessibilityLabel="会话">
      <StepFace places={places} />
      <Title size="title" text="Colab-yoga" class="text-foreground" />
      <View class="h-[22px] w-px bg-border-strong" />
      <Dot tone={line().tone} size={9} pulse={c.busy()} />
      <View class="min-w-15 flex-1" tooltip={hint(() => line().tip)}>
        <Swap text={line().text} class="text-lead text-foreground-2" />
      </View>
      <If when={c.wake()}>
        {(w) => <Roll text={mmss((c.now() - w().startedAt) / 1000)} line={20} class="text-body text-muted-foreground" />}
      </If>
      <View class="min-w-[104px]" onLayout={(e) => places.wake.set(e.bounds)}><WakeSlot /></View>
      <View class="min-w-[116px]" onLayout={(e) => places.load.set(e.bounds)}><LoadSlot /></View>
      <View onLayout={(e) => places.chat.set(e.bounds)}><ChatSlot /></View>
      <KeepButton />
      <Button
        kind="danger"
        label="释放"
        off={c.releasing() ? "正在释放实例…" : !c.connected() && c.account().active === 0 && !c.wake() ? "没有实例可释放" : ""}
        onPress={c.askRelease}
      />
      <LogsButton />
    </View>
  );
}

function StepFace(props: { places: Record<Step, () => Bounds | null> }) {
  const c = useConsole();
  const step = computed(() => stepOf(c));
  const last = signal<Step>("wake");
  let face: ViewRef | undefined;
  effect(() => {
    const now = step();
    if (!now) return;
    if (now.at !== last() && !reduceMotion()) face?.animateLayout(glideLayout);
    last.set(now.at);
  });
  const place = () => props.places[last()]();
  return (
    <View
      ref={(v) => (face = v)}
      class={`absolute h-[34px] rounded-(--radius) pointer-events-none ${tint()} ${step()?.busy ? "bg-raised" : step() ? "bg-primary" : "bg-primary/0"}`}
      style={{ left: place()?.origin.x ?? 0, top: 13, width: place()?.size.width ?? 0 }}
    />
  );
}

function runtimeLine(c: ReturnType<typeof useConsole>): { tone: Tone; text: string; tip: string } {
  const say = (tone: Tone, text: string, tip = text) => ({ tone, text, tip });
  const acct = c.account();
  const model = c.live()?.gpu_name;
  const where = [acct.accel, model && shortGPU(model), regionOf(acct.endpoint)].filter(Boolean).map((s) => ` · ${s}`).join("");
  const w = c.wake();
  if (c.releasing()) return say("warning", "正在释放实例…");
  if (w?.grab) {
    if (w.grab.stopping) return say("warning", "正在停止抢机器…");
    const text = w.grab.tries > 0 ? `正在抢 ${w.gpu} · ${w.grab.tries} 次` : `正在抢 ${w.gpu}…`;
    return say("warning", text, grabLineOf(c));
  }
  if (w) return say("warning", WAKE_DOING[w.stage]!, w.line || WAKE_DOING[w.stage]);
  if (c.connected()) return say("success", `在线${where}`);
  if (c.accountFailures() > 0 && c.billingUnconfirmed()) return say("warning", "计费待确认", "暂时读不到账号。请检查网络，在左下角刷新余额和实例数。");
  if (acct.active > 0) return say("warning", `实例在计费，正在找回服务地址${where}`);
  if (!acct.known) return say("idle", "正在查询 Colab 账号…");
  if (!acct.loggedIn) return say("idle", "未登录", "登录 Google 账号后可查实例和余额");
  return say("idle", "没有实例 · 不计费", "账号下没有运行中的 Colab 实例，不在计费");
}

function WakeSlot() {
  const c = useConsole();
  const state = computed(() => (c.wake()?.grab ? "grabbing" : c.wake() ? "waking" : c.connected() ? "done" : c.account().active > 0 ? "redeploy" : "wake"));
  return (
    <>
      <If when={state() === "waking"}><BusyStep bare label={c.wake()?.redeploying ? "部署中…" : "唤醒中…"} /></If>
      <If when={state() === "grabbing"}>
        <Button kind="warn" label="停止抢" off={c.wake()?.grab?.stopping ? grabLineOf(c) : ""} tip="停止申请，刚分到的机器会尝试退回。已经开始部署的实例请点「释放」。" onPress={c.stopGrab} />
      </If>
      <If when={state() === "done"}><DoneStep label="已唤醒" tip="实例在运行。要重启后端，去「连接」页点「重新部署后端」" /></If>
      <If when={state() === "redeploy"}>
        <Button kind="warn" label="重新部署" off={wakeOff(c)} tip="实例在计费但后端没连上：复用这台机器重启后端，:8081 上的模型不受影响" onPress={() => void c.startWake()} />
      </If>
      <If when={state() === "wake"}><WakeButton /></If>
    </>
  );
}

function WakeButton() {
  const c = useConsole();
  const off = () => wakeOff(c);
  const filled = () => stepOf(c)?.at === "wake";
  const ink = (): Ink => (off() ? "off" : filled() ? "primary-foreground" : "foreground");
  const inkText = () => ({ off: "text-off", "primary-foreground": "text-primary-foreground", foreground: "text-foreground" })[ink() as "off" | "primary-foreground" | "foreground"];
  const wash = () => (off() ? "" : filled() ? "hover:bg-primary-foreground/10" : "hover:bg-raised");
  return (
    <View
      class={`h-[34px] flex-row overflow-hidden rounded-(--radius) border ${feel()} ${
        off() ? "border-transparent" : `${filled() ? "border-transparent" : "border-border-strong"} active:scale-[0.97] motion-reduce:active:scale-100`}`}
    >
      <BaseButton
        class={`flex-1 items-center justify-center pl-[15px] pr-3 ${tint()} ${wash()}`}
        accessibilityState={{ disabled: !!off() }}
        accessibilityDescription={off() || undefined}
        tooltip={hint(off)}
        onPress={() => !off() && void c.startWake()}
      >
        <Text class={`text-body font-semibold ${tint()} ${inkText()}`}>{`唤醒 ${c.gpu()}`}</Text>
      </BaseButton>
      <View class={`my-2 w-px ${filled() ? "bg-primary-foreground/22" : "bg-border-strong"}`} />
      <Menu
        align="end"
        offset={6}
        {...popup}
        popupClass={`${popup.popupClass} min-w-40 p-1`}
        accessibilityLabel="GPU 型号"
        trigger={
          <View class={`w-[30px] items-center justify-center ${tint()} ${wash()}`} role="button" accessibilityLabel="选择 GPU 型号" tooltip={hint(() => off() || "选择唤醒时申请的 GPU 型号")}>
            <Icon src={chevronIcon} size={13} ink={ink()} />
          </View>
        }
      >
        <Each of={GPUS}>
          {(g) => <CheckItem label={g()} checked={g() === c.gpu()} onSelect={() => c.setGpu(g())} />}
        </Each>
        <MenuSeparator class="my-1 h-px bg-border-strong" />
        <MenuItem class={`rounded-md px-2.5 py-2 ${tint()} hover:bg-lift focus:bg-lift`} disabled={!!grabOff(c)} onSelect={() => void c.startGrab()}>
          <Text class="text-body font-semibold text-popover-foreground">{`一直抢 ${c.gpu()}，直到分到`}</Text>
          <Text class="text-note text-muted-foreground">没有空闲机器时一直申请，关掉窗口也继续</Text>
        </MenuItem>
      </Menu>
    </View>
  );
}

export function CheckItem(props: { label: string; checked: boolean; detail?: string; onSelect: () => void }) {
  return (
    <MenuItem
      role="menuitemradio"
      checked={props.checked}
      onSelect={props.onSelect}
      class={`flex-row items-center gap-2.5 rounded-md px-2.5 py-2 ${tint()} hover:bg-lift focus:bg-lift`}
    >
      <View class="w-3.5">
        <If when={props.checked}><Icon src={checkIcon} size={13} ink="accent" /></If>
      </View>
      <Text class="flex-1 text-body text-popover-foreground line-clamp-1">{props.label}</Text>
      <If when={props.detail}><Text class="font-figure text-note tabular-nums text-muted-foreground">{props.detail}</Text></If>
    </MenuItem>
  );
}

function LoadSlot() {
  const c = useConsole();
  const state = computed(() =>
    c.loadingModel() ? "loading" : c.served() ? "done" : c.loadOff() ? "waiting" : c.catalog().models.length ? "pick" : "empty");
  const percent = () => {
    const p = c.switching()?.asking ? 0 : (c.live()?.task_progress ?? 0);
    return p > 0 ? `装载中 ${(Math.min(1, p) * 100).toFixed(0)}%` : "装载中…";
  };
  return (
    <>
      <If when={state() === "loading"}><BusyStep bare label={percent()} /></If>
      <If when={state() === "done"}>
        <DoneStep label="已加载" tip={`正在运行 ${c.served()?.model?.name ?? c.served()?.alias ?? ""}。换模型用左栏，或「当前模型」卡的「切换模型」`} />
      </If>
      <If when={state() === "waiting"}><Button label="加载模型" off={c.loadOff()} /></If>
      <If when={state() === "empty"}><Button label="加载模型" off="还没有模型：点左栏的「管理」添加" /></If>
      <If when={state() === "pick"}><LoadPicker /></If>
    </>
  );
}

function LoadPicker() {
  const c = useConsole();
  const open = signal(false);
  const picked = signal("");
  const pick = () => c.modelById(picked()) ?? c.modelById(c.lastModel()) ?? c.catalog().models[0]!;
  const label = () => (!open() ? "加载模型" : pick().id === c.lastModel() ? "加载上次使用" : "加载所选");
  return (
    <Popover
      open={open()}
      onOpenChange={(e) => {
        const confirmed = !e.open && e.reason === "triggerPress";
        if (e.open) picked.set("");
        open.set(e.open);
        if (confirmed) c.loadModel(pick().id);
      }}
      align="end"
      offset={6}
      margin={8}
      {...popup}
      trigger={<Button kind="next" label={label()} tip={open() ? "" : "选择要加载的模型，默认是上次用的那个"} />}
    >
      <View class="w-[400px] gap-0.5 p-2" role="radiogroup" accessibilityLabel="模型库">
        <Each of={c.catalog().models} key={(m) => m.id}>
          {(m) => <PickRow model={m()} on={m().id === pick().id} last={m().id === c.lastModel()} onPick={() => picked.set(m().id)} />}
        </Each>
        <Text class="mx-2.5 mb-1 mt-1.5 text-note text-muted-foreground">{`再点一次顶栏的按钮开始加载；${c.timeOf(pick().id)}。`}</Text>
      </View>
    </Popover>
  );
}

function PickRow(props: { model: Model; on: boolean; last: boolean; onPick: () => void }) {
  return (
    <BaseButton
      role="radio"
      accessibilityState={{ checked: props.on }}
      accessibilityLabel={`选择 ${props.model.name}`}
      onPress={props.onPick}
      class={`flex-row items-center gap-2.5 rounded-(--radius) px-2.5 py-2 ${tint()} ${props.on ? "bg-lift" : "hover:bg-lift/55"}`}
    >
      <View class={`size-3.5 items-center justify-center rounded-full border-[1.5px] ${tint()} ${props.on ? "border-accent" : "border-border-strong"}`}>
        <View class={`size-1.5 rounded-full bg-accent transition duration-200 ease-settle ${props.on ? "" : "scale-0"}`} />
      </View>
      <Text class={`flex-1 text-body text-popover-foreground ${props.on ? "font-semibold" : ""} line-clamp-1`}>{props.model.name}</Text>
      <If when={props.last}><Text class="text-note text-accent">上次使用</Text></If>
      <If when={props.model.sizeGB > 0}><Text class="font-figure text-note tabular-nums text-muted-foreground">{`${props.model.sizeGB.toFixed(0)} GB`}</Text></If>
    </BaseButton>
  );
}

function ChatSlot() {
  const c = useConsole();
  const off = () => {
    if (c.releasing()) return "正在释放实例";
    if (c.served()) return c.webURL() ? "" : c.localError() || OLD_SERVER;
    if (c.loadingModel()) return "模型装载完成后可用";
    if (c.connected()) return "先加载模型";
    if (c.wake()) return "唤醒完成并加载模型后可用";
    return c.account().active > 0 ? "后端没连上：找回地址或重新部署后可用" : "先唤醒实例并加载模型";
  };
  return <Button kind={c.served() ? "next" : "outline"} label="打开网页对话" off={off()} onPress={c.openWeb} />;
}

/** Resets the idle countdown, extends an `until` deadline by 1 hour, or disables when held. */
function KeepButton() {
  const c = useConsole();
  const mode = () => c.kept().mode;
  const isUntil = () => mode() === "until" && !!c.machine();
  const isHold = () => mode() === "hold" && !!c.machine() && !c.keepPending();
  const failed = () => !!c.touchError() && c.connected() && mode() === "idle";
  const urgent = computed(() => !isUntil() && !isHold() && (c.live()?.idle_timeout_minutes ?? 0) > 0 && c.idleRemaining() <= 300);
  const left = () => `${Math.floor(c.idleRemaining() / 60)}:${String(c.idleRemaining() % 60).padStart(2, "0")}`;
  const label = () => (isUntil() ? "续 1 小时" : "续时");
  const off = () => {
    if (isHold()) return "已设为一直留着，不需要续时";
    if (!c.connected() && !isUntil()) return "没有连上的实例，不需要续时";
    return "";
  };
  const tip = () => {
    if (isUntil()) return "在原定时间上多留 1 小时";
    if (failed()) return `上次续时没成功，点一下再试：${c.touchError()}`;
    if (urgent()) return "快被自动释放了：点一下重置闲置倒计时";
    return "闲置倒计时从头开始；机器留着就照常计费";
  };
  return (
    <Button
      class="min-w-[90px]"
      label={label()}
      kind={urgent() || failed() ? "warn" : "outline"}
      off={off()}
      tip={tip()}
      onPress={() => (isUntil() ? c.extendUntilHour() : void c.touch())}
    >
      <View class="flex-row items-center gap-1.5">
        <Text class={`text-body font-semibold ${off() ? "text-off" : urgent() || failed() ? "text-warning" : "text-foreground"}`}>{label()}</Text>
        <If when={urgent()}><Roll down text={left()} line={20} class="text-body font-semibold text-warning" /></If>
      </View>
    </Button>
  );
}

function LogsButton() {
  const c = useConsole();
  return (
    <View>
      <Button
        kind="ghost"
        label="日志"
        onPress={() => {
          c.logsOpen.set(!c.logsOpen());
          c.logsAlert.set(false);
        }}
      />
      <If when={c.logsAlert()}><AlertDot /></If>
    </View>
  );
}

function AlertDot() {
  const m = createMotion(popping);
  return <View class="absolute right-1 top-1 pointer-events-none" style={m.style}><Dot tone="destructive" size={7} /></View>;
}
