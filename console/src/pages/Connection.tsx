import { effect, signal, Text, View } from "nsh";
import { useConsole } from "../context";
import { regionOf } from "../core/format";
import { GPUS, IDLE_CHOICES } from "../store";
import { Button, Dot, Field, Segmented, type Tone } from "../ui/controls";
import { Card, Metric, PageHeader } from "../ui/page";
import { Swap } from "../ui/text";
import { wakeOff } from "./TopBar";

/** What is set up now and then: the runtime, where its server is, when it is released, and the
 * addresses of the ways in. The steps of a session are in the top bar and the account at the
 * foot of the left rail. */
export function Connection() {
  return (
    <>
      <PageHeader title="连接" sub="云端实例、服务地址、自动释放和接入地址。" />
      <Runtime />
      <Server />
      <Idle />
      <Addresses />
    </>
  );
}

function Runtime() {
  const c = useConsole();
  const label = () => (c.wake()?.grab ? "抢机器中…" : c.wake() ? "唤醒部署中…" : c.account().active > 0 ? "重新部署服务端" : "唤醒实例并部署");
  return (
    <Card nth={1} title="云端实例" sub="机房由 Google 按空闲分配，不能指定">
      <View class="flex-row flex-wrap gap-x-8 gap-y-3">
        <Metric size="big" label="运行中的实例" value={`${c.account().active} 台`} />
        <Metric size="big" label="机房" value={regionOf(c.account().endpoint) || "—"} />
        <Metric size="big" label="GPU" value={c.account().accel || "—"} />
      </View>
      <View class="gap-2">
        <Text class="text-note text-muted-foreground">{c.wake() ? `下次唤醒时申请的 GPU（这次是 ${c.wake()!.gpu}）` : "唤醒时申请的 GPU"}</Text>
        <Segmented label="GPU 型号" value={c.gpu()} options={GPUS.map((g) => ({ value: g, label: g }))} onChange={c.setGpu} />
      </View>
      <View class="flex-row gap-2">
        <Button label={label()} off={c.wake() ? "正在唤醒并部署" : wakeOff(c)} tip="已有实例时复用同一台机器，只重启服务端；:8081 上的模型不受影响" onPress={() => void c.startWake()} />
        <If when={c.account().active === 0}>
          <If when={c.wake()?.grab} else={<Button label={`抢 ${c.gpu()}`} off={c.wake() ? "正在唤醒并部署" : wakeOff(c)} tip="Colab 没有空机时一直重试，分到为止" onPress={() => void c.startGrab()} />}>
            <Button kind="danger" label="停止抢机器" off={c.wake()?.grab?.stopping ? "正在停止…" : ""} onPress={c.stopGrab} />
          </If>
        </If>
      </View>
    </Card>
  );
}

function Server() {
  const c = useConsole();
  const draft = signal(c.serverURL());
  effect(() => draft.set(c.serverURL())); // found again from the cloud, or cleared by a release
  const state = (): [Tone, string] => {
    if (c.connected()) return ["success", "已连接"];
    if (c.discovering()) return ["warning", "正在从云端找回…"];
    if (!c.serverURL()) return ["idle", "没有地址"];
    return ["destructive", `连不上（已失败 ${c.failures()} 次）`];
  };
  return (
    <Card nth={2} title="服务地址" sub="云端服务端的公网地址；丢了会自动从云端找回">
      <View class="flex-row items-center gap-2">
        <Field bare label="服务地址" value={draft()} onChange={draft.set} placeholder="https://xxxx.gradio.live（留空点「找回」）" onSubmit={() => c.setServerURL(draft())} />
        <Button label="连接" onPress={() => (draft().trim() ? c.setServerURL(draft()) : void c.discover(true))} />
        <Button label="从云端找回" off={c.discovering() ? "正在从云端找回…" : ""} onPress={() => void c.discover(true)} />
      </View>
      <View class="flex-row items-center gap-2">
        <Dot tone={state()[0]} size={7} pulse={c.discovering()} />
        <Swap text={state()[1]} class="text-body text-foreground-2" />
      </View>
    </Card>
  );
}

function Idle() {
  const c = useConsole();
  return (
    <Card nth={3} title="自动释放" sub="闲置这么久没人用就释放实例，网页 / Magpie / MCP 的对话都算在用">
      <Segmented
        label="自动释放"
        value={c.idleMinutes()}
        options={IDLE_CHOICES.map((m) => ({ value: m as number, label: m ? `${m} 分钟` : "关闭" }))}
        onChange={(m) => void c.setIdle(m)}
      />
      <If when={c.idleMinutes() === 0}>
        <Text class="text-body text-warning">关闭后会一直计费直到你手动释放（后台保活最多撑 24 小时）。</Text>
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
