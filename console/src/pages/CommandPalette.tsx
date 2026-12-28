// Every action of the console by name, over whatever page is open: type a few letters of a
// command or a model, Enter runs it. It takes no room until it is called.

import { computed, keymap, Text, View } from "nsh";
import { Command, type CommandEntry, type CommandItem, Dialog } from "nsh/base";
import checkIcon from "../icons/check.svg";
import { Icon } from "../ui/controls";

export interface PaletteModelItem {
  id: string;
  name: string;
  alias: string;
  sizeGB: number;
  running: boolean;
  loading: boolean;
  /** Hidden in the left rail; the palette lists it all the same. */
  hidden: boolean;
}

export interface PaletteState {
  os: "windows" | "macos";
  gpu: string;
  connected: boolean;
  /** Instances billing on the account. */
  active: number;
  /** A wake runs. A grab may count as one: `grabbing` tells them apart. */
  waking: boolean;
  grabbing: boolean;
  releasing?: boolean;
  loadingModel: boolean;
  /** The model that answers now; "" when none does. */
  servedName: string;
  webURL: string;
  /** "idle" | "until" | "hold" */
  keepMode: string;
  keepMinutes: number;
  theme: "dark" | "light";
  logsOpen: boolean;
  page: "dashboard" | "connection" | "look";
  loggedIn: boolean;
  models: PaletteModelItem[];
}

export interface PaletteActions {
  onWake: () => void;
  onGrab: () => void;
  onStopGrab: () => void;
  onLoadModel: (id: string) => void;
  onOpenWeb: () => void;
  onKeepTouch: () => void;
  onExtendUntil: () => void;
  onSetIdleMinutes: (m: 15 | 30 | 60) => void;
  onOpenConnection: () => void;
  onOpenLook: () => void;
  onOpenDashboard: () => void;
  onOpenManage: () => void;
  onRelease: () => void;
  onToggleLogs: () => void;
  onToggleTheme: () => void;
}

/** A command and the quiet words at the end of its row: a size, or why it cannot be used now. */
type Row = CommandItem & { detail?: string };

const MODEL = "model:";

/** The keys a row shows are bound for as long as the palette is mounted. What starts, prolongs
 * or ends billing has none: it is always read before it is run. */
const SHORTCUTS: Record<string, string> = {
  "open-web": "mod+o",
  "manage-models": "mod+shift+m",
  "open-dashboard": "mod+1",
  "open-connection": "mod+2",
  "toggle-logs": "mod+l",
  "toggle-theme": "mod+shift+l",
};

function sizeText(gb: number): string {
  if (!(gb > 0)) return "";
  return gb < 10 ? `${gb.toFixed(1)} GB` : `${Math.round(gb)} GB`;
}

function sessionRows(s: PaletteState): Row[] {
  const running = s.connected || s.active > 0;
  const waking = s.waking && !s.grabbing;
  const redeploy = !s.connected && s.active > 0;

  const wakeOff = s.releasing ? "正在释放实例" : s.grabbing ? "正在抢机器" : waking ? "正在唤醒" : s.connected ? "已在运行" : !s.loggedIn ? "先登录 Google 账号" : "";
  const grabOff = s.releasing ? "正在释放实例" : waking ? "正在唤醒" : running ? "已有实例在计费" : !s.loggedIn ? "先登录 Google 账号" : "";
  const webOff = !s.servedName ? (s.loadingModel ? "模型装载中" : s.connected ? "先加载模型" : "先唤醒实例") : !s.webURL ? "本机地址没有打开" : "";
  const releaseOff = s.releasing ? "正在释放实例" : s.grabbing ? "还没分到机器" : !running && !waking ? "没有实例" : "";

  return [
    {
      id: "wake",
      label: redeploy ? "重新部署服务端" : `唤醒 ${s.gpu}`,
      keywords: ["唤醒", "开机", "启动", "重新部署", "wake", "start", "power on", "redeploy", "huanxing", s.gpu],
      disabled: !!wakeOff,
      detail: wakeOff,
    },
    s.grabbing
      ? {
          id: "stop-grab",
          label: `停止抢 ${s.gpu}`,
          keywords: ["停止抢机", "取消", "stop grab", "cancel", "tingzhi", s.gpu],
        }
      : {
          id: "grab",
          label: `一直抢 ${s.gpu}，直到分到`,
          keywords: ["抢机", "抢机器", "重试", "grab", "retry", "acquire", "qiangji", s.gpu],
          disabled: !!grabOff,
          detail: grabOff,
        },
    {
      id: "open-web",
      label: "打开网页对话",
      keywords: ["聊天", "浏览器", "open web chat", "browser", "tailscale", "duihua"],
      disabled: !!webOff,
      detail: webOff,
    },
    {
      id: "release",
      label: "释放全部实例…",
      keywords: ["关机", "停止扣费", "断开", "release", "stop", "shut down", "disconnect", "shifang"],
      disabled: !!releaseOff,
      detail: releaseOff,
    },
  ];
}

function modelRows(s: PaletteState): Row[] {
  const off = s.grabbing ? "正在抢机器" : s.waking ? "正在唤醒" : !s.connected ? "先唤醒实例" : s.loadingModel ? "正在装载别的模型" : "";
  const verb = s.servedName ? "切换到" : "加载";
  const rows = s.models.map((m): Row => {
    const name = m.name || m.alias || m.id;
    const now = m.loading ? "装载中" : m.running ? "正在运行" : "";
    return {
      id: MODEL + m.id,
      label: now ? name : `${verb} ${name}`,
      keywords: [
        // Whole phrases: a query matches a keyword that holds it, spaces and all.
        `加载 ${name}`, `切换 ${name}`, `load ${name}`, `switch ${name}`, "模型", "model",
        ...[m.alias, m.id].filter(Boolean),
        ...(m.hidden ? ["隐藏", "hidden"] : []),
      ],
      disabled: !!(now || off),
      checked: m.running,
      detail: [now || off, m.hidden ? "已隐藏" : "", sizeText(m.sizeGB)].filter(Boolean).join(" · "),
    };
  });
  return [
    ...rows,
    { id: "manage-models", label: "管理模型", keywords: ["添加", "移除", "隐藏", "manage models", "add", "remove", "hugging face", "guanli"] },
  ];
}

function keepRows(s: PaletteState): Row[] {
  const running = s.connected || s.active > 0;
  const until = running && s.keepMode === "until";
  const hold = running && s.keepMode === "hold";
  const touchOff = hold ? "已设为一直留着" : !s.connected ? "没有连上的实例" : "";
  const touchWords = ["续时", "延长", "闲置倒计时", "keep", "extend", "touch", "renew", "xushi"];
  return [
    until
      ? { id: "extend-until", label: "续 1 小时", keywords: touchWords }
      : { id: "keep-touch", label: "续时", keywords: touchWords, disabled: !!touchOff, detail: touchOff || "重置闲置倒计时" },
    ...([15, 30, 60] as const).map((m): Row => ({
      id: `idle-${m}`,
      label: `闲置 ${m} 分钟后释放`,
      keywords: ["留多久", "自动释放", `${m} min`, "idle timeout", "keep", "xianzhi"],
      checked: s.keepMode === "idle" && s.keepMinutes === m,
      detail: running ? "" : "用于下一台",
    })),
    {
      id: "keep-more",
      label: "留到几点，或一直留着…",
      keywords: ["留多久", "定时", "until", "hold", "keep forever", "schedule"],
      checked: until || hold,
      detail: until ? "现在留到定好的时间" : hold ? "现在一直留着" : "去「连接」页设置",
    },
  ];
}

function viewRows(s: PaletteState): Row[] {
  return [
    { id: "open-dashboard", label: "仪表盘", keywords: ["首页", "页面", "dashboard", "home", "yibiaopan"], checked: s.page === "dashboard" },
    { id: "open-connection", label: "连接", keywords: ["服务地址", "设置", "页面", "connection", "settings", "lianjie"], checked: s.page === "connection" },
    { id: "open-look", label: "外观", keywords: ["颜色", "字体", "样式", "页面", "appearance", "look", "waiguan"], checked: s.page === "look" },
    { id: "toggle-logs", label: s.logsOpen ? "收起日志" : "打开日志", keywords: ["运行日志", "logs", "console output", "rizhi"] },
    {
      id: "toggle-theme",
      label: s.theme === "dark" ? "切换到浅色主题" : "切换到深色主题",
      keywords: ["外观", "深浅", "theme", "appearance", "dark", "light", "zhuti"],
    },
  ];
}

function paletteRows(s: PaletteState): Row[] {
  const section = (group: string, rows: Row[]) => rows.map((r): Row => ({ ...r, group, shortcut: SHORTCUTS[r.id] ?? null }));
  return [
    ...section("会话", sessionRows(s)),
    ...section("模型", modelRows(s)),
    ...section("留多久", keepRows(s)),
    ...section("界面", viewRows(s)),
  ];
}

/** The commands of the moment, in the order they are shown. One that cannot run now stays in its
 * place, disabled. */
export function buildPaletteItems(state: PaletteState): CommandItem[] {
  return paletteRows(state).map(({ id, label, keywords, group, shortcut, disabled, checked }) => ({
    id, label, keywords, group, shortcut, disabled: !!disabled, checked: !!checked,
  }));
}

/** Runs the command of `id`; false when there is none. */
export function runPaletteCommand(id: string, actions: PaletteActions): boolean {
  if (id.startsWith(MODEL)) {
    const model = id.slice(MODEL.length);
    if (!model) return false;
    actions.onLoadModel(model);
    return true;
  }
  switch (id) {
    case "wake": actions.onWake(); return true;
    case "grab": actions.onGrab(); return true;
    case "stop-grab": actions.onStopGrab(); return true;
    case "open-web": actions.onOpenWeb(); return true;
    case "release": actions.onRelease(); return true;
    case "manage-models": actions.onOpenManage(); return true;
    case "keep-touch": actions.onKeepTouch(); return true;
    case "extend-until": actions.onExtendUntil(); return true;
    case "idle-15": actions.onSetIdleMinutes(15); return true;
    case "idle-30": actions.onSetIdleMinutes(30); return true;
    case "idle-60": actions.onSetIdleMinutes(60); return true;
    case "keep-more":
    case "open-connection": actions.onOpenConnection(); return true;
    case "open-dashboard": actions.onOpenDashboard(); return true;
    case "toggle-logs": actions.onToggleLogs(); return true;
    case "open-look": actions.onOpenLook(); return true;
    case "toggle-theme": actions.onToggleTheme(); return true;
    default: return false;
  }
}

export function CommandPalette(props: { open: boolean; blocked?: boolean; onClose: () => void; state: PaletteState; actions: PaletteActions }) {
  // Closed first: a command may open a dialog of its own, which then finds the window free.
  const choose = (id: string) => {
    if (props.open) props.onClose();
    runPaletteCommand(id, props.actions);
  };
  for (const [id, keys] of Object.entries(SHORTCUTS)) {
    keymap.bind(
      keys,
      () => {
        if (props.blocked || props.open) return;
        const item = buildPaletteItems(props.state).find((i) => i.id === id);
        if (item && !item.disabled) choose(id);
      },
      { when: "notEditing" },
    );
  }
  return (
    <Dialog
      open={props.open}
      onOpenChange={(e) => !e.open && props.onClose()}
      animation="fade"
      accessibilityLabel="命令面板"
      backdropClass="bg-black/35"
      class="mx-auto mb-auto mt-[112px] w-[520px] overflow-hidden rounded-(--radius-card) border border-border-strong bg-popover shadow-lg"
    >
      <PaletteBody state={props.state} onChoose={choose} onClose={props.onClose} />
    </Dialog>
  );
}

function PaletteBody(props: { state: PaletteState; onChoose: (id: string) => void; onClose: () => void }) {
  const items = computed(() => buildPaletteItems(props.state));
  const details = computed(() => new Map(paletteRows(props.state).map((r) => [r.id, r.detail ?? ""])));
  return (
    <Command
      items={items()}
      autoFocus
      placeholder="输入命令或模型名"
      accessibilityLabel="命令"
      searchAccessibilityLabel="搜索命令"
      searchBarClass="h-12 flex-row items-center gap-3 border-b border-border px-4"
      searchClass="h-full min-w-0 flex-1 text-lead text-popover-foreground placeholder:text-muted-foreground"
      searchSuffix={<Text class="font-mono text-note text-muted-foreground">Esc</Text>}
      listClass="max-h-[360px]"
      groupClass="px-4 pb-1 pt-2.5 text-note text-muted-foreground"
      separatorClass="mt-1.5 h-px bg-border-strong"
      itemClass="mx-1.5 h-[34px] rounded-(--radius) px-2.5 focus:bg-lift"
      renderItem={(e) => <PaletteRow entry={e} detail={details().get(e.id) ?? ""} />}
      empty={<Text class="px-4 py-8 text-center text-body text-muted-foreground">没有匹配的命令</Text>}
      footer={
        <View class="h-[34px] flex-row items-center border-t border-border px-4">
          <Text class="text-note text-muted-foreground">↑↓ 选择 · Enter 执行 · Esc 关闭</Text>
        </View>
      }
      onSelect={(e) => props.onChoose(e.id)}
      onCancel={props.onClose}
    />
  );
}

/** The name on the left; on the right a size, a reason or the keys, and a tick on what is in effect. */
function PaletteRow(props: { entry: CommandEntry; detail: string }) {
  const ink = () => (props.entry.disabled ? "text-off" : props.entry.id === "release" ? "text-destructive" : "text-popover-foreground");
  return (
    <View class="h-[34px] flex-row items-center gap-3">
      <Text class={`min-w-0 flex-1 text-body line-clamp-1 ${ink()}`}>{props.entry.label}</Text>
      <If when={props.detail || props.entry.shortcutLabel}>
        {(end) => <Text class="shrink-0 font-figure text-note tabular-nums text-muted-foreground">{end()}</Text>}
      </If>
      <If when={props.entry.checked}><Icon src={checkIcon} size={13} ink="accent" /></If>
    </View>
  );
}
