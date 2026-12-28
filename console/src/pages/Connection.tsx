import { computed, effect, signal, Text, View } from "nsh";
import { useConsole } from "../context";
import { regionOf } from "../core/format";
import {
  dayTime,
  DEFAULT_CAP,
  GPU_SPECS,
  GRAB_HINT,
  IDLE_KEEP_CHOICES,
  type KeepMode,
  nextClock,
  parseCapText,
} from "../core/keep";
import { GPUS } from "../store";
import { Button, Dot, Field, Segmented, type Tone } from "../ui/controls";
import { Card, Failure, Metric, PageHeader, ReleaseBar } from "../ui/page";
import { Swap } from "../ui/text";
import { grabOff, redeployOff } from "../steps";

export function Connection() {
  const c = useConsole();
  return (
    <>
      <PageHeader title="连接" sub="申请哪种机器、留多久，以及可选的接法。" />
      <ReleaseBar />
      <Runtime />
      <KeepCard />
      {/* Without a machine there is no server either, and nothing to say of it. */}
      <If when={c.connected() || !!c.wake() || c.account().active > 0 || !!c.serverURL()}><Server /></If>
      <Devices />
      <Bridge />
    </>
  );
}

function Runtime() {
  const c = useConsole();
  const running = () => c.account().active > 0;
  // While one wakes it reads as it did: the bar and the card say how it goes, and nothing here moves.
  const label = () => (running() && (!c.wake() || c.wake()!.redeploying) ? "重新部署后端" : `唤醒 ${c.gpu()}`);
  return (
    <Card nth={1} title="云端实例" sub="机房由 Google 按空闲分配，不能指定">
      <View class="flex-row flex-wrap gap-x-8 gap-y-3">
        <Metric size="big" label="运行中的实例" value={`${c.account().active} 台`} />
        <Metric size="big" label="机房" value={(running() && regionOf(c.account().endpoint)) || "—"} />
        <Metric size="big" label="GPU" value={(running() && c.account().accel) || "—"} />
      </View>
      <View class="gap-2">
        <Text class="text-note text-muted-foreground">{c.wake() ? "下次申请的 GPU" : "申请哪种 GPU"}</Text>
        <Segmented
          label="GPU 型号"
          value={c.gpu()}
          options={GPUS.map((g) => ({ value: g, label: g, note: GPU_SPECS[g] }))}
          onChange={c.setGpu}
        />
      </View>
      <View class="gap-2">
        <Text class="text-note text-muted-foreground">服务就绪后</Text>
        <Segmented
          label="服务就绪后"
          value={c.wakeLoadLast() ? "last" : "manual"}
          options={[
            { value: "manual", label: "等我选模型" },
            { value: "last", label: "加载上次的模型", note: c.wakeLoadTarget()?.name ?? "还没加载过模型" },
          ]}
          onChange={(v) => c.setWakeLoadLast(v === "last")}
        />
      </View>
      <View class="flex-row flex-wrap gap-2">
        <Button label={label()} off={redeployOff(c)} tip="已有实例时复用同一台机器，只重启后端；:8081 上的模型不受影响" onPress={() => void c.startWake()} />
        <If when={c.wake()?.grab} else={
          <Button label={`一直抢 ${c.gpu()}`} off={grabOff(c)} tip={`没有空闲机器时一直申请，直到分到为止。${GRAB_HINT}`} onPress={() => void c.startGrab()} />
        }>
          <Button kind="warn" label="停止抢" off={c.wake()?.grab?.stopping ? "正在停止…" : ""} onPress={c.stopGrab} />
        </If>
      </View>
    </Card>
  );
}

const KEEP_OPTIONS: readonly { value: KeepMode; label: string }[] = [
  { value: "idle", label: "闲置就释放" },
  { value: "until", label: "留到几点" },
  { value: "hold", label: "一直留着" },
];

function KeepCard() {
  const c = useConsole();
  // Switching the tab only inspects the mode's panel; pressing a button below commits it.
  const viewMode = signal<KeepMode>((c.kept().mode || "idle") as KeepMode);
  const untilText = signal("");
  const capText = signal(c.kept().cap > 0 ? String(c.kept().cap) : DEFAULT_CAP);

  let prevMode = c.kept().mode;
  effect(() => {
    const m = c.kept().mode;
    if (m && m !== prevMode) {
      prevMode = m;
      viewMode.set(m);
    }
  });

  const capParsed = computed(() => parseCapText(capText()));
  const clockTarget = computed(() => nextClock(untilText(), Date.now()));

  const holdNote = computed(() => {
    const parsed = capParsed();
    if (!parsed.ok || parsed.value === 0) return "不设提醒线也会提醒：1 小时没人用时说一声，之后越隔越久。";
    const r = c.rate().rate;
    const nowMs = Date.now();
    if (r > 0 && c.machine()) {
      const hitMs = nowMs + (parsed.value / r) * 3_600_000;
      return `按现在每小时 ${r.toFixed(1)} CU，约到${dayTime(hitMs, nowMs)}。只提醒，不会释放。`;
    }
    return "只提醒，不会释放。";
  });

  const setUntil = (ms: number) => c.setKeep({ mode: "until", minutes: 0, untilMs: ms, cap: 0, before: 0, setAtMs: Date.now() });

  return (
    <Card nth={2} title="留多久" sub="GPU 留到什么时候由你定。只对一台机器有效，下一台重新从「闲置就释放」开始">
      <View class="flex-row items-center gap-2">
        <Dot tone={c.kept().mode === "hold" ? "warning" : "success"} size={7} />
        <Swap
          text={`${c.machine() ? "这台：" : "唤醒后："}${c.keepText()}`}
          class="text-body font-semibold tabular-nums text-foreground"
        />
      </View>

      <Segmented
        label="留多久"
        value={viewMode()}
        options={KEEP_OPTIONS}
        onChange={(m) => viewMode.set(m)}
      />

      <If when={viewMode() === "idle"}>
        <View class="gap-2.5">
          <Text class="text-body text-muted-foreground">从哪里来的对话都算在用。</Text>
          {/* None is chosen while it is kept in another way, and one of these would change that. */}
          <Segmented
            label="闲置多久"
            value={c.kept().mode === "idle" ? c.kept().minutes : 0}
            options={IDLE_KEEP_CHOICES.map((m) => ({ value: m as number, label: `闲置 ${m} 分钟` }))}
            onChange={c.setIdle}
          />
        </View>
      </If>

      <If when={viewMode() === "until"}>
        <View class="gap-2.5">
          <Text class="text-body text-muted-foreground">到点就释放，提前 30 分钟和 10 分钟各提醒一次，随时可以改。</Text>
          <View class="flex-row flex-wrap items-center gap-2">
            <Button small label="再留 2 小时" onPress={() => setUntil(Date.now() + 2 * 3_600_000)} />
            <Button small label="到晚上 12 点" onPress={() => {
              const t = nextClock("24:00", Date.now());
              if (t !== null) setUntil(t);
            }} />
            <Button small label="到早上 9 点" onPress={() => {
              const t = nextClock("9:00", Date.now());
              if (t !== null) setUntil(t);
            }} />
            <View class="w-[88px]">
              <Field
                bare
                label="留到几点"
                value={untilText()}
                placeholder="21:30"
                onChange={untilText.set}
                onSubmit={() => {
                  const t = nextClock(untilText(), Date.now());
                  if (t !== null) setUntil(t);
                }}
              />
            </View>
            <Button
              small
              label="设定"
              off={clockTarget() === null ? "填一个钟点，比如 21:30" : ""}
              onPress={() => {
                const t = nextClock(untilText(), Date.now());
                if (t !== null) setUntil(t);
              }}
            />
          </View>
        </View>
      </If>

      <If when={viewMode() === "hold"}>
        <View class="gap-2.5">
          <Text class="text-body text-muted-foreground">
            没有模型、长时间没人用、后端出错，都不会释放它。Colab 自己仍会在约 12 小时（Pro+ 最长约 24 小时）后收回。
          </Text>
          <View class="flex-row flex-wrap items-center gap-2">
            <Text class="text-body text-foreground-2">再花满</Text>
            <View class="w-[88px]">
              <Field bare label="提醒线" value={capText()} placeholder="不提醒" onChange={capText.set} />
            </View>
            <Text class="text-body text-foreground-2">CU 时提醒我</Text>
            <Button
              small
              label={c.kept().mode === "hold" ? "更新提醒线" : "一直留着"}
              off={!capParsed().ok ? "提醒线填一个大于 0 的数，或者留空" : ""}
              onPress={() => c.setKeep({ mode: "hold", minutes: 0, untilMs: 0, cap: capParsed().value, before: 0, setAtMs: Date.now() })}
            />
          </View>
          <Text class="text-body text-warning">{holdNote()}</Text>
        </View>
      </If>
    </Card>
  );
}

function Server() {
  const c = useConsole();
  const state = (): [Tone, string] => {
    if (c.connected()) return ["success", "已连接"];
    if (c.discovering()) return ["warning", "正在连接…"];
    if (!c.serverURL()) return ["idle", "没有实例"];
    return ["destructive", "连不上，正在自动重试"];
  };
  return (
    <Card nth={3} title="Colab 上的后端" sub="跑在那台机器上的程序，管加载模型和到点释放。平时不用管，断了会自己连回来。">
      <View class="flex-row items-center gap-2">
        <Dot tone={state()[0]} size={7} pulse={c.discovering()} />
        <View class="flex-1"><Swap text={state()[1]} class="text-body text-foreground-2" /></View>
        <Button
          small
          label="重新连接"
          off={c.discovering() ? "正在连接…" : c.account().active === 0 && !c.connected() ? "没有实例" : ""}
          onPress={() => void c.discover(true)}
        />
      </View>
      <If when={c.serverUpdateNeeded()}>
        <View class="flex-row flex-wrap items-center gap-3 border-t border-border-strong/70 pt-3">
          <Text class="min-w-[240px] flex-1 text-body text-foreground-2">
            {`后端是 ${c.live()?.server_version}，这个版本带的是 ${c.host.localServerVersion}。更新只重启管理服务，GPU 和正在跑的模型都不受影响。`}
          </Text>
          <Button small label="更新后端" off={redeployOff(c)} onPress={() => void c.startWake()} />
        </View>
      </If>
    </Card>
  );
}

const TAILSCALE_GUIDE = "https://github.com/incredible404-rgb/colab-gpu-llm-service/blob/main/references/tailscale-serve.md";

/** For a phone or another PC. This PC needs none of it. */
function Devices() {
  const c = useConsole();
  const ts = signal(c.tsURL());
  effect(() => ts.set(c.tsURL()));
  const save = () => void c.saveTailnet(ts());
  return (
    <Card nth={4} title="从其他设备访问" sub="可选。这台电脑不用配置，手机和别的电脑要经过 Tailscale 私有网络。">
      <View class="flex-row items-center gap-2">
        <Field bare label="Tailscale 地址" value={ts()} onChange={ts.set} placeholder="http://qwen.<你的网络>.ts.net:443" onSubmit={save} />
        <Button label="保存" name="保存 Tailscale 地址" onPress={save} />
        <Button kind="ghost" label="怎么配置" onPress={() => c.host.openUrl(TAILSCALE_GUIDE)} />
      </View>
      <Failure why={c.tsError() && `没有保存，重启后会丢：${c.tsError()}`} label="再试一次" onPress={save} />
    </Card>
  );
}

/** The other direction: the model in the cloud working on this PC. */
function Bridge() {
  const c = useConsole();
  const root = signal(c.mcpRoot());
  effect(() => root.set(c.mcpRoot()));
  const up = () => c.access().mcp.up;
  const busy = () => (c.mcpStarting() ? "正在处理，稍等" : "");
  const state = (): [Tone, string] => {
    if (c.mcpStarting()) return ["warning", "正在处理…"];
    if (c.mcpError()) return ["destructive", c.mcpError()];
    return up() ? ["success", "本机这一头在运行"] : ["idle", "没有打开"];
  };
  return (
    <Card nth={5} title="让云端的模型用这台电脑" sub="可选。网页对话里的模型可以读写文件、运行命令，权限和你自己一样，只在信得过模型时打开。">
      <View class="flex-row items-end gap-2">
        <Field label="默认文件夹" value={root()} onChange={root.set} onSubmit={() => !busy() && void c.saveMcpRoot(root())} />
        <Button label="保存" name="保存默认文件夹" off={busy()} onPress={() => void c.saveMcpRoot(root())} />
        <Button kind="ghost" label="打开" name="打开默认文件夹" onPress={() => c.host.openFolder(c.mcpRoot())} />
      </View>
      <View class="flex-row items-center gap-2">
        <Dot tone={state()[0]} size={7} pulse={c.mcpStarting()} />
        <Text class={`min-w-0 flex-1 text-body ${c.mcpError() ? "text-destructive select-text" : "text-foreground-2"}`}>{state()[1]}</Text>
        <Button label={up() ? "停止" : "启动"} name={up() ? "停止本机 MCP" : "启动本机 MCP"} off={busy()} onPress={() => void (up() ? c.stopMcp() : c.startMcp())} />
      </View>
    </Card>
  );
}
