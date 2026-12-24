import { computed, effect, signal, Text, View } from "nsh";
import { useConsole } from "../context";
import { regionOf } from "../core/format";
import {
  dayTime,
  DEFAULT_CAP,
  GPU_SPECS,
  IDLE_KEEP_CHOICES,
  type KeepMode,
  nextClock,
  parseCapText,
} from "../core/keep";
import { GPUS } from "../store";
import { Button, Dot, Field, Segmented, type Tone } from "../ui/controls";
import { Card, Metric, PageHeader } from "../ui/page";
import { Swap } from "../ui/text";
import { grabOff, wakeOff } from "./TopBar";

export function Connection() {
  return (
    <>
      <PageHeader title="连接" sub="云端实例、留多久、服务地址和接入地址。" />
      <Runtime />
      <KeepCard />
      <Server />
      <Addresses />
    </>
  );
}

function Runtime() {
  const c = useConsole();
  const label = () => (c.wake() && !c.wake()?.grab ? "唤醒部署中…" : c.account().active > 0 ? "重新部署服务端" : "唤醒实例并部署");
  const wakeBtnOff = () => {
    if (c.wake()?.grab) return "正在抢机器，抢到会自动部署";
    if (c.wake()) return "正在唤醒并部署";
    return wakeOff(c);
  };
  return (
    <Card nth={1} title="云端实例" sub="机房由 Google 按空闲分配，不能指定">
      <View class="flex-row flex-wrap gap-x-8 gap-y-3">
        <Metric size="big" label="运行中的实例" value={`${c.account().active} 台`} />
        <Metric size="big" label="机房" value={regionOf(c.account().endpoint) || "—"} />
        <Metric size="big" label="GPU" value={c.account().accel || "—"} />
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
        <Button label={label()} off={wakeBtnOff()} tip="已有实例时复用同一台机器，只重启服务端；:8081 上的模型不受影响" onPress={() => void c.startWake()} />
        <If when={c.wake()?.grab} else={
          <Button label={`抢 ${c.gpu()}`} off={grabOff(c)} tip="Colab 没有空机时一直重试，分到为止" onPress={() => void c.startGrab()} />
        }>
          <Button kind="danger" label="停止抢" off={c.wake()?.grab?.stopping ? "正在停止…" : ""} onPress={c.stopGrab} />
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
          text={`${c.machine() ? "这台：" : "下一台："}${c.keepText()}`}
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
          <Text class="text-body text-muted-foreground">网页、API、Magpie 和 MCP 的对话都算在用。</Text>
          <View class="flex-row flex-wrap gap-2">
            <Each of={IDLE_KEEP_CHOICES}>
              {(mins) => (
                <Button
                  small
                  label={`闲置 ${mins()} 分钟`}
                  off={c.kept().mode === "idle" && c.kept().minutes === mins() ? "现在就是这样" : ""}
                  onPress={() => c.setKeep({ mode: "idle", minutes: mins(), untilMs: 0, cap: 0, before: 0, setAtMs: Date.now() })}
                />
              )}
            </Each>
          </View>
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
            没有模型、长时间没人用、云端服务出错，都不会释放它。Colab 自己仍会在约 12 小时（Pro+ 最长约 24 小时）后收回。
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
  const draft = signal(c.serverURL());
  effect(() => draft.set(c.serverURL()));
  const state = (): [Tone, string] => {
    if (c.connected()) return ["success", "已连接"];
    if (c.discovering()) return ["warning", "正在从云端找回…"];
    if (!c.serverURL()) return ["idle", "没有地址"];
    return ["destructive", `连不上（已失败 ${c.failures()} 次）`];
  };
  return (
    <Card nth={3} title="服务地址" sub="云端服务端的公网地址；丢了会自动从云端找回">
      <View class="flex-row items-center gap-2">
        <Field bare label="服务地址" value={draft()} onChange={draft.set} placeholder="https://xxxx.gradio.live（留空点「找回」）" onSubmit={() => c.setServerURL(draft())} />
        <Button label="连接" onPress={() => (draft().trim() ? c.setServerURL(draft()) : void c.discover(true))} />
        <Button label="从云端找回" off={c.discovering() ? "正在从云端找回…" : ""} onPress={() => void c.discover(true)} />
      </View>
      <View class="flex-row items-center gap-2">
        <Dot tone={state()[0]} size={7} pulse={c.discovering()} />
        <Swap text={state()[1]} class="text-body text-foreground-2" />
      </View>
      <If when={c.serverUpdateNeeded()}>
        <View class="flex-row flex-wrap items-center gap-3 border-t border-border-strong/70 pt-3">
          <Text class="min-w-0 flex-1 text-body text-foreground-2">
            {`云端服务是 ${c.live()?.server_version}，这个版本带的是 ${c.host.localServerVersion}。更新只重启管理服务，GPU 和正在跑的模型都不受影响。`}
          </Text>
          <Button
            small
            label="更新云端服务"
            off={c.loadingModel() ? "模型正在加载，等它完成再重启云端服务" : c.wake() ? "正在唤醒或部署" : wakeOff(c)}
            onPress={() => void c.startWake()}
          />
        </View>
      </If>
    </Card>
  );
}

function Addresses() {
  const c = useConsole();
  const ts = signal(c.tsURL());
  const mcp = signal(c.mcpURL());
  const root = signal(c.mcpRoot());
  return (
    <Card nth={4} title="接入地址" sub="网页对话与 API 走 Tailscale Service；MCP 桥在本机">
      <View class="flex-row"><Field label="Tailscale Service 地址" value={ts()} onChange={ts.set} placeholder="http://qwen.<tailnet>.ts.net:443" /></View>
      <View class="flex-row"><Field label="本机 MCP 桥" value={mcp()} onChange={mcp.set} placeholder="http://127.0.0.1:3426" /></View>
      <View class="flex-row"><Field label="工作目录" value={root()} onChange={root.set} /></View>
      <View class="flex-row gap-2">
        <Button label="保存" onPress={() => {
          c.saveAccess({ ts: ts(), mcp: mcp(), root: root() });
          ts.set(c.tsURL());
        }} />
        <Button label="打开工作目录" onPress={() => c.host.openFolder(c.mcpRoot())} />
      </View>
    </Card>
  );
}
