import { Scroll, Text, View } from "nsh";
import { Button as BaseButton, Menu, MenuItem, MenuSeparator } from "nsh/base";
import { useConsole } from "../context";
import { maskEmail } from "../core/format";
import { type Model, modelSummary, NO_MODELS } from "../core/models";
import moonIcon from "../icons/moon.svg";
import moreIcon from "../icons/more.svg";
import sunIcon from "../icons/sun.svg";
import type { Page } from "../store";
import { Band, Button, Confirm, Dot, hint, Icon, Pill, popup } from "../ui/controls";
import { arrive, feel, follow, tint } from "../ui/motion";

/** The left rail: the pages and the model library scroll, and the account stays at its foot
 * however long the library is. */
export function Nav() {
  const c = useConsole();
  return (
    <View class="w-[280px] border-r border-border bg-panel">
      <Scroll class="flex-1" contentClass="gap-1 px-3.5 py-4">
        <Pages />
        <View class="mx-1 mb-1.5 mt-[18px] flex-row items-end">
          <Text role="header" class="flex-1 font-serif text-head text-foreground">模型</Text>
          <If when={c.live()?.vram_total_gb}>{(gb) => <Text class="text-note text-muted-foreground">{`显存 ${gb().toFixed(0)} GB`}</Text>}</If>
        </View>
        <Each of={c.catalog().models} key={(m) => m.id}>{(m, i) => <ModelRow model={m()} nth={i()} />}</Each>
        <If when={!c.catalog().models.length}><Text class="mx-1 text-note text-muted-foreground">{NO_MODELS}</Text></If>
      </Scroll>
      <View class="gap-2 border-t border-border px-3.5 pb-3 pt-2.5">
        <If when={c.updateTag()}>{(tag) => <UpdateRow version={tag().replace(/^v/, "")} />}</If>
        <View class="flex-row items-center gap-2">
          <Account />
          <ThemeButton />
        </View>
      </View>
    </View>
  );
}

const NAV_ROW = 62;

function Pages() {
  const c = useConsole();
  const at = follow(() => (c.page() === "dashboard" ? 0 : 1), "fly");
  return (
    <View role="tablist" accessibilityLabel="页面">
      {/* One highlight, behind the rows, which slides to the page chosen. */}
      <View class="absolute inset-x-0 top-0 h-[58px] rounded-[10px] bg-raised pointer-events-none" style={{ translate: [0, at.mul(NAV_ROW)] }}>
        <View class="absolute bottom-[9px] left-0 top-[9px] w-[3px] rounded-full bg-clay" />
      </View>
      <NavItem page="dashboard" title="仪表盘" sub="算力 · 模型 · 接入" />
      <NavItem page="connection" title="连接" sub="实例 · 服务地址 · 自动释放" />
    </View>
  );
}

function NavItem(props: { page: Page; title: string; sub: string }) {
  const c = useConsole();
  const on = () => c.page() === props.page;
  return (
    <BaseButton
      role="tab"
      selected={on()}
      accessibilityLabel={props.title}
      onPress={() => c.page.set(props.page)}
      class={`mb-1 h-[58px] justify-center gap-0.5 rounded-[10px] px-3 ${feel()} active:scale-[0.98] motion-reduce:active:scale-100 ${on() ? "" : "hover:bg-raised/55"}`}
    >
      <Text class={`text-lead ${tint()} ${on() ? "font-semibold text-foreground" : "font-medium text-foreground-2"}`}>{props.title}</Text>
      <Text class="text-note text-muted-foreground line-clamp-1">{props.sub}</Text>
    </BaseButton>
  );
}

function ModelRow(props: { model: Model; nth: number }) {
  const c = useConsole();
  const running = () => c.served()?.model?.id === props.model.id;
  const loading = () => c.switching()?.id === props.model.id;
  const verb = () => (c.served() ? "切换" : "加载");
  const label = () => (c.served() ? `切换到 ${props.model.name}` : `加载 ${props.model.name}`);
  const line = () => modelSummary(props.model);
  return (
    <View
      style={arrive(props.nth + 2)}
      class={`mb-1.5 gap-[3px] overflow-hidden rounded-[10px] border-[1.5px] bg-card px-3 py-2.5 ${tint()} ${
        running() ? "border-success" : loading() ? "border-warning/70" : "border-border hover:border-border-strong"}`}
    >
      <View class="h-7 flex-row items-center gap-2">
        <Text class="flex-1 text-body font-semibold text-foreground line-clamp-1" tooltip={hint(() => props.model.name)}>{props.model.name}</Text>
        <If when={running()}><Pill text="运行中" tone="success" /></If>
        <If when={loading()}><Pill text="加载中" tone="warning" /></If>
        <If when={!running() && !loading()}>
          <Confirm
            button={{ small: true, label: verb(), name: label(), off: !c.connected() ? "先唤醒实例" : c.loadingModel() ? "另一个模型正在装载" : "" }}
            title={`${label()}？`}
            cost={c.switchCost()}
            yes={`确认${verb()}`}
            onYes={() => c.loadModel(props.model.id)}
          />
        </If>
      </View>
      <If when={line()}><Text class="text-note text-muted-foreground line-clamp-1">{line()}</Text></If>
      <If when={loading()}><Band class="absolute inset-x-0 bottom-0 h-0.5" /></If>
    </View>
  );
}

const quietRow = () => `flex-row items-center gap-2 rounded-[10px] border border-border px-2.5 py-2 ${feel()} hover:border-border-strong hover:bg-raised/55 active:scale-[0.98] motion-reduce:active:scale-100`;

/** Announces a release newer than this build. Not there at all when the build is current. */
function UpdateRow(props: { version: string }) {
  const c = useConsole();
  return (
    <BaseButton class={quietRow()} onPress={c.openUpdate} accessibilityLabel={`新版本 ${props.version}，查看更新说明`} tooltip={hint(() => "在浏览器里打开发布页；下载和替换由你自己完成", "top")}>
      <Dot tone="clay" />
      <Text class="flex-1 text-body text-foreground line-clamp-1">{`新版本 ${props.version}`}</Text>
      <Text class="text-note text-muted-foreground">查看</Text>
    </BaseButton>
  );
}

const menuRow = "rounded-md px-2.5 py-2 transition-colors duration-100 hover:bg-lift focus:bg-lift";

/** Who is signed in. Binding is done once, so the account takes one quiet row; its menu holds
 * what is done to it once in a while. */
function Account() {
  const c = useConsole();
  return (
    <View class="min-w-0 flex-1">
      <If when={!c.account().known}><Text class="text-note text-muted-foreground line-clamp-1">正在查询账号…</Text></If>
      <If when={c.account().known && !c.account().loggedIn}>
        <Button label="登录 Google 账号" off={c.authBusy() ? "正在生成授权链接" : ""} onPress={() => void c.startBinding()} />
      </If>
      <If when={c.account().loggedIn}>
        <Menu
          placement="top"
          offset={6}
          {...popup}
          popupClass={`${popup.popupClass} min-w-44 origin-bottom p-1`}
          popupStartingClass="opacity-0 scale-[0.96] translate-y-1.5"
          trigger={
            <View class={quietRow()} role="button" accessibilityLabel="账号" tooltip={hint(() => "账号：换号、刷新余额、退出", "top")}>
              <Dot tone="success" />
              <Text class="flex-1 text-body text-foreground line-clamp-1">{maskEmail(c.account().email)}</Text>
              <Icon src={moreIcon} />
            </View>
          }
        >
          <MenuItem class={menuRow} disabled={c.authBusy()} onSelect={() => void c.startBinding()}><Text class="text-body text-popover-foreground">换号</Text></MenuItem>
          <MenuItem class={menuRow} onSelect={() => void c.refreshAccount()}><Text class="text-body text-popover-foreground">刷新余额</Text></MenuItem>
          <MenuSeparator class="my-1 h-px bg-border-strong" />
          <MenuItem class={menuRow} destructive onSelect={c.askLogout}><Text class="text-body text-destructive">退出账号</Text></MenuItem>
        </Menu>
      </If>
    </View>
  );
}

/** Switches between the dark and the light theme; it shows the one in use. */
export function ThemeButton() {
  const c = useConsole();
  const dark = () => c.theme() === "dark";
  const label = () => (dark() ? "切换到浅色" : "切换到深色");
  return (
    <BaseButton
      accessibilityLabel={label()}
      tooltip={hint(label, "top")}
      onPress={() => c.setTheme(dark() ? "light" : "dark")}
      class={`size-[34px] items-center justify-center rounded-(--radius) ${feel()} hover:bg-raised active:scale-[0.92] motion-reduce:active:scale-100`}
    >
      {/* The one glyph turns away as the other turns in. */}
      <View class={`absolute transition duration-300 ease-settle ${dark() ? "" : "opacity-0 rotate-90 scale-50"}`}><Icon src={moonIcon} /></View>
      <View class={`absolute transition duration-300 ease-settle ${dark() ? "opacity-0 -rotate-90 scale-50" : ""}`}><Icon src={sunIcon} /></View>
    </BaseButton>
  );
}
