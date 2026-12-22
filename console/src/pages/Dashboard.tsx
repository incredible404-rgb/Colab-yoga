import { computed, type JSX, Text, View, type ViewRef } from "nsh";
import { Menu } from "nsh/base";
import { useConsole } from "../context";
import { ago, agoMinutes, clockTime, hms, mmss, thousands } from "../core/format";
import { lastSettle, spent } from "../core/ledger";
import { LOAD_STAGES, WAKE_STAGES } from "../core/wake";
import { BusyStep, Button, Chip, Confirm, Dot, hint, Pill, popup, type Tone, toneText } from "../ui/controls";
import { Aura, Gauge, Spark, StageTrack } from "../ui/live";
import { drift, glideOn, tint } from "../ui/motion";
import { Card, Metric, PageHeader } from "../ui/page";
import { Roll, Swap } from "../ui/text";
import { mcpSummary, type WayIn, waysIn } from "../ways";
import { CheckItem, wakeOff } from "./TopBar";

export function Dashboard() {
  const c = useConsole();
  const sub = () => {
    if (!c.uptime()) return "";
    return `这台 GPU ${clockTime(c.now() - c.uptime() * 1000)} 分配给你，已运行 ${hms(c.uptime())}。`;
  };
  return (
    <>
      <PageHeader title="仪表盘" sub={sub()} />
      {/* Side by side, wrapping under each other when the window is narrow. The model card comes
          first: a wake and a load show their progress in it, and in a small window the second
          card is below the fold. */}
      <View class="flex-row flex-wrap items-stretch gap-5">
        <ModelCard />
        <BillCard />
      </View>
      {/* Charts of nothing say nothing: the hardware card shows once a server reports. */}
      <If when={c.live()}><HardwareCard /></If>
      <AccessCard />
    </>
  );
}

// ─── Current model ────────────────────────────────────────────────────────────

type ModelState = "grabbing" | "waking" | "loading" | "serving" | "failed" | "empty" | "lost" | "none";

function ModelCard() {
  const c = useConsole();
  let rows: ViewRef | undefined;
  const state = computed<ModelState>(() => {
    if (c.wake()) return c.wake()!.grab ? "grabbing" : "waking";
    if (c.loadingModel()) return "loading";
    if (c.served()) return "serving";
    if (c.wakeFailure() && !c.connected()) return "failed";
    if (c.connected()) return "empty";
    return c.account().active > 0 ? "lost" : "none";
  });
  // A job in flight adds rows and takes them away: every row below glides to its new place.
  glideOn(state, () => rows);
  const badge = (): [string, Tone] => {
    switch (state()) {
      case "grabbing": return ["抢机器中", "warning"];
      case "waking": return ["唤醒中", "warning"];
      case "loading": return ["加载中", "warning"];
      case "serving": return c.inferring() ? ["推理中", "info"] : ["运行中", "success"];
      case "failed": return ["唤醒失败", "destructive"];
      case "empty": return ["未加载", "idle"];
      default: return ["未连接", "idle"];
    }
  };
  // One headline that changes with the state. Under it is what that state needs: a line pointing
  // at the next step in the top bar, the stages of the job in flight, or the model being served.
  const headline = () => {
    switch (state()) {
      case "grabbing": return `正在抢 ${c.wake()!.gpu}`;
      case "waking": return c.wake()?.redeploying ? "正在重新部署服务端" : `正在唤醒 ${c.wake()!.gpu}`;
      case "loading": return c.switching() ? `正在装载 ${c.modelName(c.switching()!.id)}` : "正在装载模型"; // begun by another client, it names no model
      case "serving": return c.served()!.model?.name ?? c.served()!.alias;
      case "failed": return "唤醒失败";
      case "empty": return "实例已就绪，还没有模型";
      case "lost": return "实例在计费，服务端没连上";
      case "none": return "还没有实例";
    }
  };
  const advice = () => {
    switch (state()) {
      case "empty": return "点顶栏的「加载模型」，默认选中上次用的那个，再点一次就开始。";
      case "lost": return "正在自动找回服务地址；找不回就点顶栏的「重新部署」，会复用这台机器。";
      case "none": return `点顶栏的「唤醒 ${c.gpu()}」申请一台，几分钟后在这里加载模型。`;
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
      sub="云端 :8081 正在为网页、Magpie 和 MCP 服务的模型"
      badge={<Pill text={badge()[0]} tone={badge()[1]} />}
      behind={<Aura on={job()} landed={state() === "serving" || state() === "empty"} />}
    >
      <View ref={(v) => (rows = v)} class="gap-[18px]">
        <View class="flex-row items-end gap-3">
          <View class="min-w-15 flex-1" tooltip={hint(headline)}>
            <Swap text={headline()} class={`font-serif text-title ${state() === "none" || state() === "empty" || state() === "lost" ? "text-foreground-2" : "text-foreground"}`} />
          </View>
          <If when={startedAt()}>{(at) => <Roll text={mmss((c.now() - at()) / 1000)} line={22} class="text-body text-muted-foreground" />}</If>
        </View>
        <If when={advice()}><Text class="-mt-2 text-body text-muted-foreground">{advice()}</Text></If>
        <If when={state() === "grabbing"}><GrabProgress /></If>
        <If when={state() === "waking"}><WakeProgress /></If>
        <If when={state() === "failed"}><WakeFailure /></If>
        <If when={state() === "loading"}><LoadProgress /></If>
        <If when={state() === "serving"}><ServedModel /></If>
        <If when={(c.live()?.vram_total_gb ?? 0) > 0}><Vram /></If>
        {/* With no server and no model answering there is nothing to count: no row of dashes. */}
        <If when={!!c.live() || c.access().llama.ok}><Serving /></If>
        <If when={state() === "serving"}><ModelActions /></If>
      </View>
    </Card>
  );
}

/** Asking again and again for a machine Colab has none of: how often, how long until the next
 * try, what the last answer was, and the way out. */
function GrabProgress() {
  const c = useConsole();
  const grab = () => c.wake()?.grab;
  const next = () => Math.max(0, Math.ceil(((grab()?.nextAt ?? 0) - c.now()) / 1000));
  const line = () => {
    if (grab()?.stopping) return "正在停止，等手上这次申请返回（最多 45 秒）";
    return next() > 0 ? `${next()} 秒后再申请` : "正在等 Colab 答复，没有空机时一次约 30 秒";
  };
  return (
    <View class="gap-3.5">
      <View class="flex-row items-end gap-3">
        <View class="flex-1"><Metric size="figure" label="第几次" value={`${grab()?.attempt ?? 1} 次`} /></View>
        <View class="mb-2"><Button kind="danger" label="停止" off={grab()?.stopping ? "正在停止…" : ""} onPress={c.stopGrab} /></View>
      </View>
      <Gauge value={-1} tone="warning" label="抢机器" />
      <Swap text={line()} class="text-body text-foreground-2" />
      <Text class="text-note text-muted-foreground">{grab()?.reason ? `Colab：${grab()!.reason}` : "分到机器后会自动部署并开始计费，同时发系统通知。关窗口不影响。"}</Text>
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
  return (
    <View class="gap-3">
      <StageTrack names={WAKE_STAGES} at={c.wakeFailure()?.stage ?? 0} failed />
      <Text class="text-body text-destructive select-text">{c.wakeFailure()?.reason}</Text>
      <View class="flex-row gap-2">
        <If when={c.account().active === 0}><Button small label={`抢 ${c.gpu()}`} tip="一直重试，分到为止" off={wakeOff(c)} onPress={() => void c.startGrab()} /></If>
        <Button small label="查看日志" onPress={() => {
          c.logsOpen.set(true);
          c.logsAlert.set(false);
        }} />
        <Button small kind="ghost" label="知道了" onPress={() => c.wakeFailure.set(null)} />
      </View>
    </View>
  );
}

function LoadProgress() {
  const c = useConsole();
  const st = () => c.live();
  return (
    <View class="gap-3">
      <StageTrack names={LOAD_STAGES} at={st()?.is_loading_vram && !st()?.is_downloading ? 1 : 0} />
      {/* Nothing to measure yet: it sweeps instead of sitting at zero. */}
      <Gauge value={st()?.task_progress || -1} tone="clay" label="装载进度" />
      <If when={st()?.task_message}>
        {(m) => <View tooltip={hint(() => m())}><Text class="text-note tabular-nums text-muted-foreground line-clamp-1">{m()}</Text></View>}
      </If>
    </View>
  );
}

function ServedModel() {
  const c = useConsole();
  const ctx = () => c.live()?.llm_server?.ctxPerSlot || c.access().llama.ctx;
  const model = () => c.served()?.model;
  return (
    <View class="gap-3">
      <Text class="-mt-2 font-mono text-note text-muted-foreground line-clamp-1 select-text">{c.served()?.alias}</Text>
      <If when={model()}>
        {(m) => (
          <View class="flex-row flex-wrap gap-1.5">
            <Each of={m().tags}>{(t) => <Chip text={t()} />}</Each>
            <If when={m().sizeGB > 0}><Chip text={`${m().sizeGB.toFixed(1)} GB`} /></If>
            <If when={ctx() > 0}><Chip text={`${Math.floor(ctx() / 1024)}K 上下文`} /></If>
          </View>
        )}
      </If>
    </View>
  );
}

function Vram() {
  const c = useConsole();
  const used = () => c.live()?.vram_used_gb ?? 0;
  const total = () => c.live()?.vram_total_gb || 1;
  return (
    <View class="gap-1.5">
      <View class="flex-row items-center">
        <Text class="flex-1 text-note text-muted-foreground">显存</Text>
        <Roll text={`${used().toFixed(1)} / ${total().toFixed(1)} GB`} line={18} class="text-note text-foreground" />
      </View>
      <Gauge value={used() / total()} tone="ram" label="显存占用" />
    </View>
  );
}

function Serving() {
  const c = useConsole();
  const llm = () => (c.live()?.llm_server?.online ? c.live()!.llm_server : null);
  const slots = () => {
    const l = llm();
    if (l) return `${l.slotsBusy} / ${l.slotsTotal} 忙`;
    const a = c.access().llama;
    return a.ok ? `${a.slotsBusy} / ${a.slotsTotal} 忙` : "—";
  };
  return (
    <View class="flex-row flex-wrap gap-x-8 gap-y-3">
      <Metric label="推理槽位" value={slots()} />
      <Metric label="最近一次推理" value={ago(llm()?.lastActiveAge ?? -1)} />
      <Metric label="本机 MCP" value={mcpSummary(c).text} tone={mcpSummary(c).tone} words />
    </View>
  );
}

/** Loading the first model and opening the chat are steps of the top bar; what is left here is
 * what is done to a model that runs. */
function ModelActions() {
  const c = useConsole();
  const off = () => (c.connected() ? "" : "云端服务端没连上");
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
        button={{ kind: "danger", label: "卸载", off: off() }}
        title={`卸载 ${c.served()?.model?.name ?? c.served()?.alias ?? ""}？`}
        cost="释放显存，网页对话会断开；GPU 仍在计费，不用了请点「释放」。"
        yes="确认卸载"
        danger
        onYes={() => void c.unload(c.served()?.model?.id ?? "")}
      />
    </View>
  );
}

// ─── Bill ─────────────────────────────────────────────────────────────────────

function BillCard() {
  const c = useConsole();
  const burning = () => (c.connected() || c.account().active > 0) && c.rate().rate > 0;
  const known = () => c.account().known && c.account().loggedIn;
  const under = () => {
    if (!known()) return "";
    const said: string[] = [];
    if (c.rate().rate > 0) said.push(`按当前速率约可用 ${(c.balance() / c.rate().rate).toFixed(0)} 小时`);
    if (c.billingLive()) {
      const at = lastSettle(c.ledger());
      said.push(at ? `上次结算 ${agoMinutes(c.now() - at)}` : "官方账本约每 5 分钟结算一次");
    }
    return said.join(" · ");
  };
  const rateTip = () =>
    c.rate().steps
      ? `按官方账本最近 ${c.rate().steps} 次结算的实际扣减算出；Colab 官方报价 ${c.officialRate().toFixed(2)} CU/h`
      : "Colab 官方报价。账本结算满 3 次（开机约 20 分钟）后改用余额实际扣减算出的速率";
  const bill = computed(() => {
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
    if (c.live()) {
      return { value: `≈ ${((c.uptime() / 3600) * c.officialRate()).toFixed(1)} CU`, sub: "估算", tip: "运行时长 × 官方报价。后台保活记下账本后改为实扣" };
    }
    return { value: "—", sub: "", tip: "" };
  });
  const keeper = (): [Tone, string] =>
    c.keeperAlive() ? ["success", "后台保活运行中：关掉这个窗口也不影响 GPU"]
      : c.connected() ? ["warning", "后台保活没在跑，几十秒内会自动启动"]
        : ["idle", "没有实例时不需要保活"];
  return (
    <Card
      nth={2}
      class="min-w-[340px] flex-1 basis-[420px]"
      title="算力账单"
      sub="余额与扣费以 Colab 官方账本的实际扣减为准"
      badge={<Pill text={burning() ? "计费中" : "未计费"} tone={burning() ? "clay" : "idle"} />}
    >
      <Metric size="figure" down label="账户余额" value={known() ? `${thousands(c.balance())} CU` : "—"} sub={under()} tip="Colab 官方账本余额。账本约每 5 分钟结算一次，结算之间余额不动" />
      <View class="flex-row flex-wrap items-start gap-x-9 gap-y-3.5">
        <Metric size="big" label="扣费速率" value={`${c.rate().rate.toFixed(2)} CU/h`} sub={c.rate().steps ? "账本实测" : c.rate().rate > 0 ? "官方报价" : ""} tone={c.rate().rate > 0 ? "clay" : undefined} tip={rateTip()} />
        <Metric size="big" label="本次运行" value={c.live() ? hms(c.uptime()) : "—"} tip={c.live() ? "从这台 GPU 分配给你（开始计费）算起" : ""} />
        <Metric size="big" label="本次已花" value={bill().value} sub={bill().sub} tip={bill().tip} />
      </View>
      <IdleBlock />
      <View class="flex-row items-center gap-2">
        <Dot tone={keeper()[0]} size={7} />
        <Swap text={keeper()[1]} class="text-body text-foreground-2" />
      </View>
    </Card>
  );
}

function IdleBlock() {
  const c = useConsole();
  const limit = () => c.live()?.idle_timeout_minutes ?? 0;
  const share = () => (limit() > 0 ? c.idleRemaining() / (limit() * 60) : 0);
  const still = () => {
    if (c.live() ? limit() <= 0 : c.idleMinutes() <= 0) return "自动释放已关闭，用完记得手动释放";
    return `连上后闲置 ${c.idleMinutes()} 分钟自动释放`;
  };
  return (
    <View class="gap-2 rounded-(--radius-tile) bg-raised p-3.5">
      <If when={limit() > 0} else={<Text class="text-body text-foreground-2">{still()}</Text>}>
        <View class="flex-row items-center" tooltip={hint(() => "网页 / Magpie / MCP 里的对话都算在用，会重新计时")}>
          <Text class="text-body text-foreground-2">再闲置 </Text>
          <Roll down text={mmss(c.idleRemaining())} line={20} class="text-body text-foreground" />
          <Text class="text-body text-foreground-2"> 就自动释放</Text>
        </View>
      </If>
      <Gauge value={share()} tone={limit() > 0 && share() < 0.2 ? "destructive" : "clay"} label="距离自动释放" />
    </View>
  );
}

// ─── Hardware ─────────────────────────────────────────────────────────────────

function HardwareCard() {
  const c = useConsole();
  const of = (used?: number, total?: number) => (total ? `${(used ?? 0).toFixed(1)} / ${total.toFixed(0)} GB` : "—");
  return (
    <Card nth={3} title="硬件" sub="近 2 分钟走势，每 2.5 秒一个点">
      <View class="flex-row flex-wrap items-stretch gap-3.5">
        <SparkTile label="GPU 显存" value={of(c.live()?.vram_used_gb, c.live()?.vram_total_gb)} color="chart-vram" values={c.history().vram} at={c.history().at} />
        <SparkTile label="系统内存" value={of(c.live()?.ram_used_gb, c.live()?.ram_total_gb)} color="chart-ram" values={c.history().ram} at={c.history().at} />
        <SparkTile label="实例磁盘" value={of(c.live()?.disk_used_gb, c.live()?.disk_total_gb)} color="chart-disk" values={c.history().disk} at={c.history().at} />
      </View>
    </Card>
  );
}

function SparkTile(props: { label: string; value: string; color: "chart-vram" | "chart-ram" | "chart-disk"; values: number[]; at: number }) {
  return (
    <Tile class="min-w-[200px] basis-60 gap-2.5">
      <View class="flex-row items-center">
        <Text class="flex-1 text-body text-foreground-2">{props.label}</Text>
        <Roll text={props.value} line={18} class="text-note text-foreground" />
      </View>
      <Spark at={props.at} values={props.values} color={props.color} />
    </Tile>
  );
}

/** A tile rises a hair under the pointer and lets a soft shadow grow beneath it. */
function Tile(props: { class: string; children: JSX.Element }) {
  return (
    <View class={`group flex-1 rounded-(--radius-tile) bg-raised px-4 py-3.5 ${drift()} hover:-translate-y-0.5 hover:shadow-md motion-reduce:hover:translate-y-0 ${props.class}`}>
      {props.children}
    </View>
  );
}

// ─── Ways in ──────────────────────────────────────────────────────────────────

function AccessCard() {
  const c = useConsole();
  const ways = computed(() => waysIn(c));
  return (
    <Card nth={4} title="接入" sub="对话在这些入口里进行；绿灯 = 从这台电脑实测可用" badge={<Button kind="ghost" label="修改地址" onPress={() => c.page.set("connection")} />}>
      <View class="flex-row flex-wrap items-stretch gap-3">
        <Each of={ways()} key={(w) => w.title}>{(w) => <Way way={w()} />}</Each>
      </View>
    </Card>
  );
}

function Way(props: { way: WayIn }) {
  let tile: ViewRef | undefined;
  const works = () => props.way.tone === "success";
  glideOn(works, () => tile);
  return (
    <Tile class="min-w-[320px] basis-[440px]">
      <View ref={(v) => (tile = v)} class="gap-2">
        <View class="h-7 flex-row items-center gap-2.5">
          <Dot tone={props.way.tone} />
          {/* A way in that works needs no sentence: its note waits under the pointer. */}
          <View tooltip={hint(() => (works() ? props.way.note : ""))}><Text class="text-lead font-semibold text-foreground">{props.way.title}</Text></View>
          <View class="min-w-10 flex-1" tooltip={hint(() => props.way.value)}>
            <Text class={`font-mono text-note text-muted-foreground ${tint()} group-hover:text-foreground-2 line-clamp-1`}>{props.way.value}</Text>
          </View>
          <Each of={props.way.actions} key={(a) => a.label}>
            {(a) => <Button small label={a().label} name={`${props.way.title}：${a().label}`} onPress={() => a().run()} />}
          </Each>
          <If when={props.way.manual}>
            {(m) => (
              <If when={m().busy} else={<Button small label={m().label} name={`${props.way.title}：${m().label}`} onPress={() => m().run()} />}>
                <BusyStep small label={m().label} />
              </If>
            )}
          </If>
        </View>
        <If when={!works()}><Text class={`text-note ${props.way.tone === "destructive" ? toneText.destructive : "text-muted-foreground"}`}>{props.way.note}</Text></If>
      </View>
    </Tile>
  );
}
