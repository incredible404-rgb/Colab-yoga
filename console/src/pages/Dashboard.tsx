import { computed, type JSX, signal, Text, View, type ViewRef } from "nsh";
import { Menu } from "nsh/base";
import { useConsole } from "../context";
import { ago, agoMinutes, clockTime, hms, mmss, thousands } from "../core/format";
import { GRAB_HINT, keepLine } from "../core/keep";
import { lastSettle, spent } from "../core/ledger";
import { engineLabel } from "../core/models";
import { LOAD_STAGES, WAKE_STAGES } from "../core/wake";
import { beforeWake, BUY_PAGE, GPU_RATES, grabLineOf, grabOff, outOfUnits, wakeOff } from "../steps";
import { BusyStep, Button, Chip, Confirm, Dot, hint, Pill, popup, type Tone, toneText } from "../ui/controls";
import { GrabRing } from "../ui/grabRing";
import { Aura, Gauge, StageTrack } from "../ui/live";
import { titleFace } from "../ui/look";
import { glideOn, tint } from "../ui/motion";
import { Card, Failure, Metric, PageHeader, ReleaseBar } from "../ui/page";
import { Roll, Swap } from "../ui/text";
import { mcpShown, mcpSummary, type WayIn, waysIn } from "../ways";
import { CreditsSection } from "./CreditsSection";
import { CheckItem } from "./TopBar";
import { UsageSection } from "./UsageSection";

/** Narrower than this the two cards stand under each other, and the bill below the fold. */
const SIDE_BY_SIDE = 2 * 420 + 20;

export function Dashboard() {
  const c = useConsole();
  const width = signal(0);
  // Beside the model card, the bill card says it.
  const sub = () => {
    if (!width() || width() >= SIDE_BY_SIDE || (!c.connected() && c.account().active === 0)) return "";
    const ran = c.uptime() ? `${assignedAt(c)} 分配 · 已运行 ${hms(c.uptime())} · ` : "";
    if (c.billingUnconfirmed()) return `${ran}计费待确认`;
    const spentSo = spentReading(c).value;
    return `${ran}扣费速率 ${rateReading(c).value}${spentSo === "—" ? "" : ` · 本次已花 ${spentSo}`}`;
  };
  return (
    <>
      <View onLayout={(e) => width.set(e.bounds.size.width)}><PageHeader title="仪表盘" sub={sub()} /></View>
      <ReleaseBar />
      <ReminderBar />
      <View class="flex-row flex-wrap items-stretch gap-5">
        <ModelCard />
        <BillCard />
      </View>
      <AccessCard />
    </>
  );
}

type C = ReturnType<typeof useConsole>;
/** When this machine was assigned, by the clock. */
const assignedAt = (c: C) => clockTime(c.now() - c.uptime() * 1000);

// ─── Keeper reminder banner ──────────────────────────────────────────────────

function ReminderBar() {
  const c = useConsole();
  return (
    <If when={c.reminder() && c.machine()}>
      <View class="flex-row flex-wrap items-center gap-3.5 rounded-(--radius-tile) border border-warning/50 bg-warning/10 px-[18px] py-3.5">
        <View class="min-w-[260px] flex-1 gap-0.5">
          <Text class="text-lead font-semibold text-foreground">{c.reminder()!.title}</Text>
          <Text class="text-body text-foreground-2">{c.reminder()!.body}</Text>
        </View>
        <View class="flex-row items-center gap-2">
          <Button small label="继续留着" onPress={c.dismissReminder} />
          <Button small kind="ghost" label="改留多久" onPress={() => c.page.set("connection")} />
          <Button small kind="danger" label="释放" onPress={c.askRelease} />
        </View>
      </View>
    </If>
  );
}

// ─── Current model ────────────────────────────────────────────────────────────

type ModelState = "grabbing" | "waking" | "loading" | "stuck" | "serving" | "failed" | "loadFailed" | "empty" | "unread" | "lost" | "none";

function ModelCard() {
  const c = useConsole();
  let rows: ViewRef | undefined;
  const state = computed<ModelState>(() => {
    if (c.grabWon() || c.wake()?.grab) return "grabbing";
    if (c.wake()) return "waking";
    if (c.modelStuck() && !c.switching()) return "stuck";
    if (c.loadingModel()) return "loading";
    if (c.served()) return "serving";
    if (c.wakeFailure() && !c.connected()) return "failed";
    if (c.connected()) return c.loadFault() ? "loadFailed" : "empty";
    if (c.accountFailures() > 0 && c.billingUnconfirmed()) return "unread";
    return c.account().active > 0 ? "lost" : "none";
  });
  glideOn(state, () => rows);
  const badge = (): [string, Tone] => {
    switch (state()) {
      case "grabbing": return ["抢机器中", "warning"];
      case "waking": return ["唤醒中", "warning"];
      case "loading": return ["加载中", "warning"];
      case "stuck": return ["没有反应", "destructive"];
      case "serving": return c.inferring() ? ["推理中", "info"] : ["运行中", "success"];
      case "failed": return ["唤醒失败", "destructive"];
      case "loadFailed": return ["加载失败", "destructive"];
      case "empty": return ["未加载", "idle"];
      default: return ["未连接", "idle"];
    }
  };
  const headline = () => {
    switch (state()) {
      case "grabbing": return `正在抢 ${c.wake()?.gpu ?? c.gpu()}`;
      case "waking": return c.wake()?.redeploying ? "正在重新部署后端" : `正在唤醒 ${c.wake()!.gpu}`;
      case "loading": return c.loadingId() ? `正在装载 ${c.modelName(c.loadingId())}` : "正在装载模型";
      case "stuck": return "模型没有反应";
      case "serving": return c.served()!.model?.name ?? c.served()!.alias;
      case "failed": return "唤醒失败";
      case "loadFailed": return `${c.modelName(c.loadFault()!.id)} 没加载成`;
      case "unread": return "暂时读不到实例状态";
      case "empty": return "实例已就绪，还没有模型";
      case "lost": return "实例在计费，服务端没连上";
      case "none": return outOfUnits(c) ? "账号里没有算力" : "还没有实例";
    }
  };
  const advice = () => {
    switch (state()) {
      case "stuck": return "进程还在，但 30 秒没有应答。可以重新加载它，或换一个。";
      case "loading": return c.switching() ? c.waitText() : "";
      case "empty":
        return c.catalog().models.length
          ? "点顶栏的「加载模型」，默认选中上次用的那个，再点一次就开始。"
          : "添加一个就能加载，移除过的也可以放回来。";
      case "unread": return "之前的机器可能仍在计费。检查网络后，点左下角账号刷新。";
      case "lost": return "正在自动找回服务地址；找不回就点顶栏的「重新部署」，会复用这台机器。";
      case "none": return beforeWake(c);
      default: return "";
    }
  };
  const startedAt = () => c.wake()?.startedAt ?? (state() === "loading" ? c.switching()?.at : undefined);
  const job = () => state() === "grabbing" || state() === "waking" || state() === "loading";
  return (
    <Card
      nth={1}
      class="min-w-[340px] flex-1 basis-[420px]"
      title="当前模型"
      badge={<Pill text={badge()[0]} tone={badge()[1]} />}
      behind={<Aura on={job()} landed={state() === "serving" || state() === "empty"} />}
    >
      <View ref={(v) => (rows = v)} class="gap-[18px]">
        <View class="flex-row items-end gap-3">
          <View class="min-w-15 flex-1" tooltip={hint(() => (state() === "serving" && c.served()!.alias !== headline() ? `${headline()}\n后端里叫 ${c.served()!.alias}` : headline()))}>
            <Swap text={headline()} class={`${titleFace(state() === "serving" ? "headline" : "title")} ${["none", "empty", "lost", "unread", "stuck"].includes(state()) ? "text-foreground-2" : "text-foreground"}`} />
          </View>
          <If when={startedAt()}>{(at) => <Text class="font-figure text-body tabular-nums text-muted-foreground">{mmss((c.now() - at()) / 1000)}</Text>}</If>
        </View>
        <If when={advice()}><Text class="-mt-2 text-body text-muted-foreground">{advice()}</Text></If>
        <If when={state() === "none"}>
          <View class="flex-row flex-wrap gap-2">
            <If when={outOfUnits(c)}><Button kind="ink" label="去 Colab 购买" onPress={() => c.host.openUrl(BUY_PAGE)} /></If>
            <Button label={`唤醒 ${c.gpu()}`} off={wakeOff(c)} onPress={() => void c.startWake()} />
            <Button label={`一直抢 ${c.gpu()}`} tip={`没有空闲机器时一直申请，直到分到为止。${GRAB_HINT}`} off={grabOff(c)} onPress={() => void c.startGrab()} />
          </View>
        </If>
        <If when={state() === "empty" && !c.catalog().models.length && !c.listMaking() && !c.listError()}>
          <View class="flex-row"><Button label="添加模型" onPress={c.openManage} /></View>
        </If>
        <If when={c.loadFault() && c.connected() && !c.loadingModel()}><LoadFaultRows /></If>
        <If when={state() === "grabbing"}><GrabProgress /></If>
        <If when={state() === "waking"}><WakeProgress /></If>
        <If when={state() === "failed"}><WakeFailure /></If>
        <If when={state() === "loading"}><LoadProgress /></If>
        <If when={state() === "serving"}><ServedModel /></If>
        <If when={(c.live()?.vram_total_gb ?? 0) > 0}><Vram /></If>
        <If when={state() === "serving"}><Serving /></If>
        <If when={state() === "serving"}><ModelActions /></If>
        <If when={state() === "stuck"}><StuckActions /></If>
      </View>
    </Card>
  );
}

/** Asking again and again for a machine Colab has none of: 52px GrabRing, live status line,
 * what happens after it lands (`抢到后`), and the stop button. */
function GrabProgress() {
  const c = useConsole();
  const grab = () => c.wake()?.grab ?? null;
  const won = () => c.grabWon();
  const line = () => {
    const g = grab();
    if (won() || !g) return "抢到了，开始部署。";
    return grabLineOf(c);
  };
  const note = () => {
    const g = grab();
    if (won() || !g) return "已开始计费。";
    if (g.stopping) return "这一刻刚好抢到的也会退回，不会留下计费。";
    return GRAB_HINT;
  };
  return (
    <View class="gap-3.5">
      <View class="flex-row items-center gap-4">
        <GrabRing
          askedAt={grab()?.askedAt ?? c.now()}
          tries={grab()?.tries ?? 0}
          stopping={!!grab()?.stopping}
          won={won()}
          now={c.now()}
        />
        <View class="min-w-0 flex-1 gap-1">
          <Swap text={line()} class="text-body text-foreground-2" />
          <Text class="text-note text-muted-foreground">{note()}</Text>
          <If when={!!grab() && !grab()!.stopping}>
            <View class="mt-0.5 flex-row flex-wrap items-center gap-1.5">
              <Text class="text-note font-semibold text-foreground-2">{`抢到后：${c.keepText()}`}</Text>
              <Button small kind="ghost" label="改" name="改抢到后留多久" onPress={() => c.page.set("connection")} />
            </View>
          </If>
        </View>
      </View>
      <If when={!!grab()}>
        <View class="flex-row">
          <Button kind="warn" label="停止" off={grab()?.stopping ? grabLineOf(c) : ""} tip="停止申请，刚分到的机器会尝试退回。已经开始部署的实例请点「释放」。" onPress={c.stopGrab} />
        </View>
      </If>
    </View>
  );
}

function WakeProgress() {
  const c = useConsole();
  const line = () => c.wake()?.line || "正在启动唤醒脚本…";
  return (
    <View class="gap-3">
      <StageTrack names={WAKE_STAGES} at={c.wake()?.stage ?? 0} />
      <View tooltip={hint(line)}><Swap text={line()} class="text-body text-foreground-2" /></View>
    </View>
  );
}

function WakeFailure() {
  const c = useConsole();
  const atAssign = () => (c.wakeFailure()?.stage ?? 0) === 0 && c.account().active === 0;
  return (
    <View class="gap-3">
      <StageTrack names={WAKE_STAGES} at={c.wakeFailure()?.stage ?? 0} failed />
      <Text class="text-body text-destructive select-text">{c.wakeFailure()?.reason}</Text>
      <View class="flex-row gap-2">
        <If when={atAssign()}>
          <Button small label={`一直抢 ${c.gpu()}`} tip={GRAB_HINT} off={grabOff(c)} onPress={() => void c.startGrab()} />
        </If>
        <LogButton />
        <Button small kind="ghost" label="知道了" onPress={() => c.wakeFailure.set(null)} />
      </View>
    </View>
  );
}

/** Why the last load came to nothing and what is left: the model from before, or a machine that bills
 * with nothing on it. */
function LoadFaultRows() {
  const c = useConsole();
  const text = () => {
    const f = c.loadFault();
    if (!f) return "";
    const why = `${f.why.replace(/[。.]+$/, "")}。`;
    if (c.served()) return `${c.modelName(f.id)} 没加载成：${why}${f.before ? `${f.before} 还在运行。` : ""}`;
    return `${why}${f.before ? `${f.before} 已停掉，GPU 仍在计费。` : "GPU 仍在计费。"}`;
  };
  return (
    <View class="gap-2.5">
      <Text class="text-body text-destructive select-text">{text()}</Text>
      <View class="flex-row flex-wrap gap-2">
        <Button small label="重新加载" off={c.modelById(c.loadFault()?.id ?? "") ? c.loadOff() : "这个模型已不在模型库里"} onPress={() => c.loadFault() && c.loadModel(c.loadFault()!.id)} />
        <LogButton />
        <Button small kind="ghost" label="知道了" onPress={() => c.loadFault.set(null)} />
      </View>
    </View>
  );
}

function LogButton() {
  const c = useConsole();
  return (
    <Button small label="查看日志" onPress={() => {
      c.logsOpen.set(true);
      c.logsAlert.set(false);
    }} />
  );
}

function LoadProgress() {
  const c = useConsole();
  const st = () => c.live();
  const asking = () => !!c.switching()?.asking;
  const message = () => (asking() ? "正在请求加载模型…" : st()?.task_message ?? "");
  return (
    <View class="gap-3">
      <StageTrack names={LOAD_STAGES} at={!asking() && (st()?.is_loading_vram || st()?.llm_server?.state === "starting") && !st()?.is_downloading ? 1 : 0} />
      <Gauge value={asking() ? -1 : st()?.task_progress || -1} tone="accent" label="装载进度" />
      <If when={message()}>
        {(m) => <View tooltip={hint(() => m())}><Text class="text-note tabular-nums text-muted-foreground line-clamp-1">{m()}</Text></View>}
      </If>
      <If when={c.connected()}>
        <View class="flex-row">
          <Button small kind="danger" label="取消加载" onPress={() => void c.unload("")} />
        </View>
      </If>
    </View>
  );
}

function ServedModel() {
  const c = useConsole();
  const ctx = () => c.live()?.llm_server?.ctxPerSlot || c.access().llama.ctx;
  const chips = computed(() => {
    const m = c.served()?.model;
    if (!m) return [];
    const engine = engineLabel(m.engine);
    return [
      ...m.tags,
      ...(engine && !m.tags.some((t) => t.toLowerCase() === engine.toLowerCase()) ? [engine] : []),
      ...(m.sizeGB > 0 ? [`${m.sizeGB.toFixed(1)} GB`] : []),
      ...(ctx() > 0 ? [`${Math.floor(ctx() / 1024)}K 上下文`] : []),
    ];
  });
  return (
    <If when={chips().length}>
      <View class="flex-row flex-wrap gap-1.5"><Each of={chips()}>{(t) => <Chip text={t()} />}</Each></View>
    </If>
  );
}

/** Plain until it runs short. A loaded model fills most of the VRAM on purpose, so only what is
 * nearly out turns. */
const fullness = (share: number): Tone | undefined => (share >= 0.95 ? "destructive" : share >= 0.85 ? "warning" : undefined);

/** What the machine has and uses: figures in the color of how full they are. */
function Vram() {
  const c = useConsole();
  const used = () => c.live()?.vram_used_gb ?? 0;
  const total = () => c.live()?.vram_total_gb || 1;
  const of = (u?: number, t?: number) => (t ? `${(u ?? 0).toFixed(1)} / ${t.toFixed(0)} GB` : "—");
  const share = (u?: number, t?: number) => fullness((u ?? 0) / (t || 1));
  const tone = () => share(used(), total());
  return (
    <>
      <View class="gap-1.5">
        <View class="flex-row items-center">
          <Text class="flex-1 text-note text-muted-foreground">显存</Text>
          <Text class={`font-figure text-note tabular-nums ${tint()} ${tone() ? toneText[tone()!] : "text-foreground"}`}>{`${used().toFixed(1)} / ${total().toFixed(1)} GB`}</Text>
        </View>
        <Gauge value={used() / total()} tone="gauge" label="显存占用" />
      </View>
      <View class="flex-row flex-wrap gap-x-8 gap-y-3">
        <Metric still label="系统内存" value={of(c.live()?.ram_used_gb, c.live()?.ram_total_gb)} tone={share(c.live()?.ram_used_gb, c.live()?.ram_total_gb)} />
        <Metric still label="机器磁盘" value={of(c.live()?.disk_used_gb, c.live()?.disk_total_gb)} tone={share(c.live()?.disk_used_gb, c.live()?.disk_total_gb)} />
      </View>
    </>
  );
}

function Serving() {
  const c = useConsole();
  const llm = () => (c.live()?.llm_server?.online ? c.live()!.llm_server : null);
  const slots = () => {
    const l = llm() ?? (c.access().llama.ok ? c.access().llama : null);
    return l ? `${l.slotsBusy} / ${l.slotsTotal}` : "—";
  };
  return (
    <View class="flex-row flex-wrap gap-x-8 gap-y-3">
      <Metric label="正在回答" value={slots()} />
      <Metric words label="最近一次推理" value={ago(llm()?.lastActiveAge ?? -1)} />
      <If when={mcpShown(c)}><Metric words label="模型用这台电脑" value={mcpSummary(c).text} tone={mcpSummary(c).tone === "success" ? undefined : mcpSummary(c).tone} /></If>
    </View>
  );
}

function ModelActions() {
  const c = useConsole();
  const off = () => (c.connected() ? "" : "后端没连上");
  const change = () => <Button opens label="切换模型" off={off() || (c.catalog().models.length ? "" : "模型库是空的")} />;
  return (
    <View class="flex-row flex-wrap gap-2">
      <If when={!off() && c.catalog().models.length} else={change()}>
        <Menu offset={6} {...popup} popupClass={`${popup.popupClass} min-w-72 max-w-[420px] p-1`} trigger={change()}>
          <Each of={c.catalog().models} key={(m) => m.id}>
            {(m) => (
              <CheckItem
                label={m().name}
                checked={c.served()?.model?.id === m().id}
                detail={m().sizeGB > 0 ? `${m().sizeGB.toFixed(0)} GB` : ""}
                onSelect={() => c.served()?.model?.id !== m().id && c.askSwitch(m().id)}
              />
            )}
          </Each>
        </Menu>
      </If>
      <Confirm
        button={{ label: "卸载", off: off() }}
        title={`卸载 ${c.served()?.model?.name ?? c.served()?.alias ?? ""}？`}
        cost="释放显存，网页对话会断开；GPU 仍在计费，不用了请点「释放」。"
        yes="确认卸载"
        danger
        onYes={() => void c.unload(c.served()?.model?.id ?? "")}
      />
      <If when={c.unloadError()}>
        <View class="basis-full"><Failure why={`卸载没成功：${c.unloadError()}`} label="知道了" onPress={() => c.unloadError.set("")} /></View>
      </If>
    </View>
  );
}

function StuckActions() {
  const c = useConsole();
  // Only offer direct reload when the server identifies which model is stuck; never guess from lastModel.
  const reloadId = () => c.live()?.llm_server?.modelId || "";
  const off = () => (c.connected() ? "" : "后端没连上");
  const change = () => <Button opens label="切换模型" off={off() || (c.catalog().models.length ? "" : "模型库是空的")} />;
  return (
    <View class="flex-row flex-wrap gap-2">
      <If when={reloadId()}>
        {(id) => (
          <Button
            kind="warn"
            label="重新加载"
            off={off()}
            onPress={() => c.loadModel(id())}
          />
        )}
      </If>
      <If when={!off() && c.catalog().models.length} else={change()}>
        <Menu offset={6} {...popup} popupClass={`${popup.popupClass} min-w-72 max-w-[420px] p-1`} trigger={change()}>
          <Each of={c.catalog().models} key={(m) => m.id}>
            {(m) => (
              <CheckItem
                label={m().name}
                checked={reloadId() !== "" && reloadId() === m().id}
                detail={m().sizeGB > 0 ? `${m().sizeGB.toFixed(0)} GB` : ""}
                onSelect={() => c.askSwitch(m().id)}
              />
            )}
          </Each>
        </Menu>
      </If>
      <Confirm
        button={{ kind: "danger", label: "卸载", off: off() }}
        title="卸载没有反应的模型？"
        cost="停止 :8081 推理进程并释放显存；GPU 仍在计费，不用了请点「释放」。"
        yes="确认卸载"
        danger
        onYes={() => void c.unload(reloadId())}
      />
    </View>
  );
}

// ─── Bill ─────────────────────────────────────────────────────────────────────

interface Reading {
  value: string;
  sub?: string;
  tip?: string;
  tone?: Tone;
}

function rateReading(c: C): Reading {
  const { rate, steps } = c.rate();
  const value = `${rate.toFixed(2)} CU/h`;
  if (c.billingUnconfirmed()) return rate > 0 ? { value, sub: "上次读取", tone: "warning" } : { value: "—" };
  if (c.unpriced()) {
    const known = GPU_RATES[c.account().accel];
    return { value: known ? `≈ ${known.toFixed(0)} CU/h` : "读取中", sub: "已经开始计费", tone: "billing" };
  }
  if (steps) {
    return { value, sub: "账本实测", tone: "billing", tip: `按官方账本最近 ${steps} 次结算的实际扣减算出；Colab 官方报价 ${c.officialRate().toFixed(2)} CU/h` };
  }
  return { value, sub: rate > 0 ? "官方报价" : "", tone: rate > 0 ? "billing" : undefined, tip: "Colab 官方报价。账本结算满 3 次（开机约 20 分钟）后改用余额实际扣减算出的速率" };
}

function spentReading(c: C): Reading {
  const session = c.ledger().session;
  const waiting = c.pending() >= 0.01 ? ` · 约 ${c.pending().toFixed(2)} 待结算` : "";
  if (c.billingLive() && session?.exact) {
    return {
      value: `${spent(c.ledger()).toFixed(2)} CU`,
      sub: `账本实扣${waiting}`,
      tip: `开机前余额 ${thousands(session.startBalance)} − 当前余额。账本约每 5 分钟结算；「待结算」是上次结算以来按当前速率估的、还没扣的部分；释放时最后这段实测没有被扣`,
    };
  }
  if (c.billingLive() && session) {
    return {
      value: `≥ ${spent(c.ledger()).toFixed(2)} CU`,
      sub: `自 ${clockTime(session.startAt)} 起实扣${waiting}`,
      tip: "没记录到开机前的余额，只算从这之后官方账本的实际扣减；「待结算」是还没扣的估计",
    };
  }
  if (c.uptime() > 0 && !c.billingUnconfirmed() && !c.unpriced()) {
    return { value: `≈ ${((c.uptime() / 3600) * c.officialRate()).toFixed(1)} CU`, sub: "估算", tip: "运行时长 × 官方报价。后台保活记下账本后改为实扣" };
  }
  return { value: "—" };
}

function BillCard() {
  const c = useConsole();
  const known = () => c.account().known && c.account().loggedIn;
  const cachedOnStart = () => !c.account().known && c.ledger().checkedAt > 0;
  const staleRunning = () =>
    known() && c.accountFailures() >= 2 && c.balanceReadAt() > 0 && c.now() - c.balanceReadAt() > 300_000;
  const balanceText = () => {
    if (known()) return `${thousands(c.balance())} CU`;
    if (cachedOnStart()) return `${thousands(c.ledger().balance)} CU`;
    return "—";
  };
  const under = () => {
    if (cachedOnStart()) return `${clockTime(c.ledger().checkedAt)} 读到的余额`;
    if (!known()) return "";
    if (staleRunning()) return `${clockTime(c.balanceReadAt())} 读到的余额`;
    const said: string[] = [];
    if (c.rate().rate > 0) said.push(`按当前速率约可用 ${(c.balance() / c.rate().rate).toFixed(0)} 小时`);
    if (c.billingLive()) {
      const at = lastSettle(c.ledger());
      said.push(at ? `上次结算 ${agoMinutes(c.now() - at)}` : "官方账本约每 5 分钟结算一次");
    }
    return said.join(" · ");
  };
  const badge = (): [string, Tone] => {
    const { known: read, loggedIn, active } = c.account();
    if (c.billingUnconfirmed()) return read && !loggedIn && active === 0 ? ["未登录", "idle"] : ["计费待确认", "warning"];
    return ((c.connected() || active > 0) && c.rate().rate > 0) || c.unpriced() ? ["计费中", "billing"] : ["未计费", "idle"];
  };
  const rate = computed(() => rateReading(c));
  const bill = computed(() => spentReading(c));
  const keeper = (): [Tone, string] =>
    c.keeperAlive() ? ["success", "后台保活运行中：关掉这个窗口也不影响 GPU"]
      : c.connected() ? ["warning", "后台保活没在跑，几十秒内会自动启动"]
        : c.wake() && c.account().active > 0 ? ["idle", "机器已分到。就绪后由后台保活看着，关掉窗口也不影响"]
          : ["idle", "没有实例时不需要保活"];
  return (
    <Card
      nth={2}
      class="min-w-[340px] flex-1 basis-[420px]"
      title="算力账单"
      badge={<Pill text={badge()[0]} tone={badge()[1]} />}
    >
      <Metric size="figure" down label="账户余额" value={balanceText()} sub={under()} tip="Colab 官方账本余额。账本约每 5 分钟结算一次，结算之间余额不动" />
      <View class="flex-row flex-wrap items-start gap-x-9 gap-y-3.5">
        <Metric size="big" label="扣费速率" value={rate().value} sub={rate().sub} tone={rate().tone} tip={rate().tip} />
        {/* Digits that roll every second never rest: this one changes in place. */}
        <Metric still size="big" label="本次运行" value={c.uptime() ? hms(c.uptime()) : "—"} tip={c.uptime() ? `${assignedAt(c)} 分配给你，从那时开始计费` : ""} />
        <Metric size="big" label="本次已花" value={bill().value} sub={bill().sub} tip={bill().tip} />
      </View>
      <UsageSection />
      <CreditsSection />
      <KeepBlock />
      <View class="flex-row items-center gap-2">
        <Dot tone={keeper()[0]} size={7} />
        <Swap text={keeper()[1]} class="text-body text-foreground-2" />
      </View>
    </Card>
  );
}

function KeepBlock() {
  const c = useConsole();
  const kl = computed(() =>
    keepLine({
      machine: c.machine(),
      pending: c.keepPending(),
      choice: c.kept(),
      nowMs: c.now(),
      reporting: !!c.live(),
      serverIdleMin: c.live()?.idle_timeout_minutes ?? 0,
      idleRemainingSec: c.idleRemaining(),
      ledgerLive: c.billingLive(),
      ledgerSpent: spent(c.ledger()),
    }));
  return (
    <View class="gap-2 border-t border-border-strong/70 pt-4">
      <View class="flex-row items-center gap-2">
        <Text class="min-w-0 flex-1 text-body tabular-nums text-foreground-2">{kl().text}</Text>
        <Button small kind="ghost" label="改" name="改留多久" onPress={() => c.page.set("connection")} />
      </View>
      <If when={kl().progress >= 0}>
        <Gauge value={kl().progress} tone={kl().tone} label="留多久进度" />
      </If>
      <If when={c.touchError() && c.connected() && c.kept().mode === "idle"}>
        <Failure why={`续时没成功，倒计时还在走：${c.touchError()}`} label="再试一次" onPress={() => void c.touch()} />
      </If>
    </View>
  );
}

// ─── Ways in ──────────────────────────────────────────────────────────────────

function AccessCard() {
  const c = useConsole();
  const ways = computed(() => waysIn(c));
  let rows: ViewRef | undefined;
  glideOn(() => ways().map((w) => `${w.title}${noteShows(w)}`).join(), () => rows);
  return (
    <Card nth={3} title="接入" badge={<Button kind="ghost" label="更多设置" onPress={() => c.page.set("connection")} />}>
      <View ref={(v) => (rows = v)} class="flex-row flex-wrap items-stretch gap-x-10">
        <Each of={ways()} key={(w) => w.title}>{(w) => <Way way={w()} />}</Each>
      </View>
    </Card>
  );
}

/** A way in that works needs no sentence. */
const noteShows = (w: WayIn) => !!w.note && (w.tone !== "success" || !!w.always);

function Way(props: { way: WayIn }): JSX.Element {
  const works = () => props.way.tone === "success";
  return (
    <View class="min-w-[320px] flex-1 basis-[440px] gap-1.5 border-t border-border-strong/70 py-3.5">
      <View class="h-7 flex-row items-center gap-2.5">
        <View class="min-w-[134px] flex-row items-center gap-2.5" tooltip={hint(() => (works() ? "刚从这台电脑试过，能用。换了机器和模型，地址也不变" : props.way.note))}>
          <Dot tone={props.way.tone} />
          <Text class="text-lead font-semibold text-foreground">{props.way.title}</Text>
        </View>
        <View class="min-w-10 flex-1" tooltip={hint(() => props.way.value)}>
          <Text class="font-mono text-note text-muted-foreground line-clamp-1">{props.way.value}</Text>
        </View>
        <Each of={props.way.actions} key={(a) => a.label}>
          {(a) => <Button small label={a().label} name={`${props.way.title}：${a().label}`} off={a().off} onPress={() => a().run()} />}
        </Each>
        <If when={props.way.manual}>
          {(m) => (
            <If when={m().busy} else={<Button small label={m().label} name={`${props.way.title}：${m().label}`} onPress={() => m().run()} />}>
              <BusyStep small label={m().label} />
            </If>
          )}
        </If>
      </View>
      <If when={noteShows(props.way)}><Text class="ml-[18px] text-note text-muted-foreground">{props.way.note}</Text></If>
    </View>
  );
}
