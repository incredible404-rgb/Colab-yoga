// Setting up the agents on this PC. There are two things to give one: the model, by the local address
// (or Magpie's plugin), and the machine, by the console's MCP server. What a click runs is the
// agent's own command, shown under the pointer (bridge/agent_links.py).

import { type JSX, Scroll, Text, View } from "nsh";
import { Dialog, Switch } from "nsh/base";
import { TOOLS } from "../agents";
import { useConsole } from "../context";
import { LOCAL_KEY, LOCAL_MODEL, LOCAL_URL } from "../core/access";
import type { Os } from "../core/paths";
import type { AgentLink } from "../store";
import { Button } from "../ui/controls";
import { Title } from "../ui/look";
import { tint } from "../ui/motion";
import { routeState } from "../ways";

const MCP = `${LOCAL_URL}/mcp`;

/** Starts Claude Code on the cloud's model for one session, in the usual shell of the system: nothing
 * of its settings changes, and the next start is as before. */
export function claudeCommand(os: Os): string {
  const env = [
    ["ANTHROPIC_BASE_URL", LOCAL_URL], ["ANTHROPIC_AUTH_TOKEN", LOCAL_KEY], ["ANTHROPIC_MODEL", LOCAL_MODEL], ["ANTHROPIC_DEFAULT_HAIKU_MODEL", LOCAL_MODEL],
  ];
  return `${env.map(([k, v]) => (os === "windows" ? `$env:${k}='${v}'; ` : `${k}=${v} `)).join("")}claude`;
}

export function codexCommand(): string {
  const set = Object.entries({
    model_provider: LOCAL_MODEL, "model_providers.colab.name": "Colab", "model_providers.colab.base_url": `${LOCAL_URL}/v1`, "model_providers.colab.wire_api": "responses",
  });
  return `codex -m ${LOCAL_MODEL}${set.map(([k, v]) => ` -c '${k}=${v}'`).join("")}`;
}

/** The provider as opencode.json has it. */
export function openCodeConfig(): string {
  return JSON.stringify({
    $schema: "https://opencode.ai/config.json",
    provider: {
      [LOCAL_MODEL]: {
        npm: "@ai-sdk/openai-compatible", name: "Colab", options: { baseURL: `${LOCAL_URL}/v1`, apiKey: LOCAL_KEY }, models: { [LOCAL_MODEL]: { name: "Colab" } },
      },
    },
  }, null, 2);
}

export function AgentsDialog() {
  const c = useConsole();
  const link = (id: string) => c.agents().links.find((l) => l.id === id);
  const copy = (label: string, name: string, text: string, said: string) =>
    <Button small label={label} name={`${name}：${label}`} off={c.localError()} onPress={() => c.copy(text, said)} />;
  const model = () => {
    const route = routeState(c, LOCAL_URL);
    if (route.state !== "ok") return route.note;
    return `本机已连通 · ${c.served()?.model?.name ?? c.served()?.alias ?? ""}`;
  };
  const mcp = () => {
    if (c.localError()) return c.localError();
    if (!c.door()) return "本机 MCP 还在启动…";
    if (c.agents().looking && !c.agents().seen) return "正在检测已安装的客户端…";
    return `本机 MCP 已就绪 · ${TOOLS.length} 个工具`;
  };
  return (
    <Dialog
      open={c.agents().open}
      onOpenChange={(e) => !e.open && c.closeAgents()}
      role="dialog"
      animation="fade"
      accessibilityLabel="接到你的 agent"
      backdropClass="bg-black/35"
      class="m-auto max-h-[88%] w-[600px] gap-5 rounded-(--radius-card) border border-border-strong bg-popover py-[22px] shadow-lg"
    >
      <View class="gap-1.5 px-[22px]">
        <Title size="title" text="接到你的 agent" class="text-popover-foreground" />
        <Text class="text-body text-foreground-2">只在这台电脑上用。已有实例时，退出管理台后仍可对话。管理机器需要保留托盘。</Text>
      </View>
      <Scroll class="shrink" contentClass="gap-5 px-[22px]">
        <Section name="用云端的模型" sub={`不需要 Magpie。模型名固定为 ${LOCAL_MODEL}，换机器、换模型都不用改。`}>
          <Text class="pb-1.5 text-note text-foreground-2">{model()}</Text>
          <If when={link("claude")}>
            <Row name="Claude Code" note="先加载模型，再粘贴到新终端运行。那个终端里的 Claude Code 会改用 Colab 上的模型，关掉就恢复。">
              {copy("复制启动命令", "Claude Code", claudeCommand(c.host.os), "已复制，粘贴到终端运行")}
            </Row>
          </If>
          <If when={link("codex")}>
            <Row name="Codex" note="先加载模型，再粘贴到新终端运行。只对这次启动生效。">{copy("复制启动命令", "Codex", codexCommand(), "已复制，粘贴到终端运行")}</Row>
          </If>
          <If when={link("magpie")}>
            {(l) => <Row name="Magpie" note="安装原生动态插件，只暴露云端当前已加载的模型（未加载时为 0 个），不改 providers.json。"><LinkButton link={l()} /></Row>}
          </If>
          <Row name="OpenCode" note="合并进 opencode.json">{copy("复制配置", "OpenCode", openCodeConfig(), "已复制 OpenCode 配置")}</Row>
          <Row name="其他软件" note={`选「OpenAI 兼容」。模型名填 ${LOCAL_MODEL}，Key 随便填。`}>
            {copy("复制地址", "其他软件", `${LOCAL_URL}/v1`, "已复制 API 地址")}
            {copy("复制模型名", "其他软件", LOCAL_MODEL, "已复制模型名")}
          </Row>
        </Section>
        <Section name="让 agent 管这台机器" sub="无需先开 GPU。添加 MCP 后重新打开客户端，让它查余额或列出模型即可验证。">
          <View class="flex-row items-center gap-2.5 pb-1.5">
            <Text class="flex-1 text-note text-foreground-2">{mcp()}</Text>
            <Button small label="重新检测" off={c.agents().looking || c.agents().busy ? "检测或配置正在进行" : ""} onPress={() => {
              void c.openLocal();
              void c.refreshAccess();
              void c.lookForAgents();
            }} />
          </View>
          <If when={link("claude")}>{(l) => <Row name="Claude Code"><LinkButton link={l()} /></Row>}</If>
          <If when={link("codex")}>{(l) => <Row name="Codex"><LinkButton link={l()} /></Row>}</If>
          <Row name="OpenCode" note="在要接入的环境里运行，随后用 opencode mcp list 核对。">
            {copy("复制 MCP 命令", "OpenCode", `opencode mcp add colab-yoga --url ${MCP}`, "已复制 OpenCode MCP 命令")}
          </Row>
          <Row name="其他 agent" note="选择 Streamable HTTP，无需令牌。">{copy("复制 MCP 地址", "其他 agent", MCP, "已复制 MCP 地址")}</Row>
        </Section>
      </Scroll>
      <If when={c.agents().error}><Text class="px-[22px] text-note text-destructive select-text">{c.agents().error}</Text></If>
      <View class="mx-[22px] flex-row items-center gap-[18px] border-t border-border pt-3.5">
        <View class="min-w-0 flex-1 gap-[3px]">
          <Text class="text-body font-semibold text-popover-foreground">允许 agent 唤醒和释放</Text>
          <Text class="text-note text-muted-foreground">分到机器就计费。释放会停止账号下全部实例，包括其他笔记本。</Text>
        </View>
        <Switch
          checked={c.agentsMay()}
          onChange={(e) => c.setAgentsMay(e.checked)}
          accessibilityLabel="允许 agent 唤醒和释放"
          class="rounded-full focus-visible:ring-2 focus-visible:ring-ring"
          trackClass={`h-6 w-[42px] justify-center rounded-full bg-lift p-[3px] ${tint()} checked:bg-accent`}
          thumbClass="size-[18px] rounded-full bg-muted-foreground transition duration-200 ease-settle checked:translate-x-[18px] checked:bg-accent-foreground"
        />
        <Button kind="ink" label="完成" onPress={c.closeAgents} />
      </View>
    </Dialog>
  );
}

function Section(props: { name: string; sub: string; children: JSX.Element }) {
  return (
    <View>
      <View class="gap-0.5 pb-2.5">
        <Text role="header" class="text-lead font-semibold text-popover-foreground">{props.name}</Text>
        <Text class="text-note text-muted-foreground">{props.sub}</Text>
      </View>
      {props.children}
    </View>
  );
}

function Row(props: { name: string; note?: string; children: JSX.Element }) {
  return (
    <View class="flex-row items-center gap-2.5 border-t border-border-strong/70 py-[7px]">
      <View class="min-w-0 flex-1 gap-0.5">
        <Text class="text-body font-semibold text-popover-foreground">{props.name}</Text>
        <If when={props.note}><Text class="text-note text-muted-foreground">{props.note}</Text></If>
      </View>
      {props.children}
    </View>
  );
}

/** Adds what is missing and takes back what is there. */
function LinkButton(props: { link: AgentLink }) {
  const c = useConsole();
  const added = () => props.link.state === "added";
  const label = () => {
    if (c.agents().busy === props.link.id) return "稍等";
    return { added: "移除", not_added: "添加", name_taken: "同名占用", unreadable: "无法核对", disabled: "已停用" }[props.link.state];
  };
  const off = () => (c.agents().busy ? "正在运行它的命令" : (!added() && c.localError()) || props.link.problem);
  return (
    <Button
      small
      kind={added() ? "ghost" : "outline"}
      label={label()}
      name={`${props.link.agent}：${label()}`}
      off={off()}
      tip={`运行 ${props.link.runs}`}
      onPress={() => void c.changeAgent(props.link, !added())}
    />
  );
}
