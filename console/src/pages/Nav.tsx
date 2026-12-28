import { computed, createAnimatedValue, effect, reduceMotion, Scroll, signal, Text, View, type ViewRef } from "nsh";
import { Button as BaseButton, Collapsible, ContextMenu, Menu, MenuItem, MenuSeparator } from "nsh/base";
import { useConsole } from "../context";
import { maskEmail } from "../core/format";
import type { Model } from "../core/models";
import { groupLabel, groupSlotKey, type GroupSlot, type ModelGroup, shortModelSummary, versionName } from "../core/rail";
import chevronIcon from "../icons/chevron-down.svg";
import moonIcon from "../icons/moon.svg";
import moreIcon from "../icons/more.svg";
import starFilledIcon from "../icons/star-filled.svg";
import starIcon from "../icons/star.svg";
import sunIcon from "../icons/sun.svg";
import type { Page } from "../store";
import { Band, Button, Confirm, Dot, hint, Icon, MiddleCut, Pill, popup } from "../ui/controls";
import { arrive, feel, follow, glideLayout, spring, tint } from "../ui/motion";
import { spreadFrom, Title } from "../ui/look";

// Critically damped lift & land springs for pin / reorder elevation flight (Apple-style zero bounce).
const LIFT_SPRING = { stiffness: 620, damping: 50, mass: 1 } as const;
const LAND_SPRING = { stiffness: 320, damping: 36, mass: 1 } as const;

type DragPayload = { kind: "group"; key: string } | { kind: "model"; groupKey: string; id: string };

/** The left rail: pages and grouped model library scroll, and the account stays anchored at foot. */
export function Nav() {
  const c = useConsole();
  let listRef: ViewRef | undefined;
  const slots = computed(() => c.visibleGroupSlots());
  // Animate card reorder/pin layout changes natively on the UI thread.
  let lastOrder = "";
  effect(() => {
    const sig = slots().map(groupSlotKey).join("|");
    if (lastOrder && sig !== lastOrder && !reduceMotion()) listRef?.animateLayout(glideLayout);
    lastOrder = sig;
  });

  return (
    <View class="h-full w-[280px] border-r border-border bg-panel">
      <Scroll class="flex-1" contentClass="gap-1 px-3.5 py-4">
        <Pages />
        <View class="mx-1 mb-1.5 mt-[18px] flex-row items-center gap-2">
          <View class="flex-1"><Title size="head" text="模型" class="text-foreground" /></View>
          <If when={c.live()?.vram_total_gb}>
            {(gb) => <Text class="text-note text-muted-foreground">{`${c.account().accel} 显存 ${gb().toFixed(0)} GB`.trim()}</Text>}
          </If>
          <Button small kind="ghost" label="管理" onPress={c.openManage} />
        </View>

        <View ref={(v) => (listRef = v)}>
          <Each of={slots()} key={(s) => groupSlotKey(s)}>
            {(slot, i) => <RailGroupCard slot={slot()} nth={i()} />}
          </Each>
        </View>

        <If when={c.catalogError()}><Text class="mx-1 mb-1.5 text-note text-warning">{c.catalogError()}</Text></If>
        <If when={!c.catalog().models.length && !c.catalogError()}>
          <View class="mx-1 items-start gap-2.5">
            <Text class="text-note text-muted-foreground select-text">{c.noModels()}</Text>
            <If when={!c.listMaking()}>
              <Button small label={c.listError() ? "重试" : "添加模型"} onPress={() => (c.listError() ? void c.makeList() : c.openManage())} />
            </If>
          </View>
        </If>

        <HiddenTray />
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
const PAGES: readonly { page: Page; title: string; sub: string }[] = [
  { page: "dashboard", title: "仪表盘", sub: "算力 · 模型 · 接入" },
  { page: "connection", title: "连接", sub: "实例 · 留多久 · 服务地址" },
  { page: "look", title: "外观", sub: "颜色 · 字体" },
];

function Pages() {
  const c = useConsole();
  const at = follow(() => PAGES.findIndex((p) => p.page === c.page()), "fly");
  return (
    <View role="tablist" accessibilityLabel="页面">
      <View class="absolute inset-x-0 top-0 h-[58px] rounded-(--radius-tile) bg-raised pointer-events-none" style={{ translate: [0, at.mul(NAV_ROW)] }} />
      <Each of={PAGES}>{(p) => <NavItem page={p().page} title={p().title} sub={p().sub} />}</Each>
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
      class={`mb-1 h-[58px] justify-center gap-0.5 rounded-(--radius-tile) px-3.5 ${feel()} active:scale-[0.98] motion-reduce:active:scale-100 ${on() ? "" : "hover:bg-raised/55"}`}
    >
      <Text class={`text-lead ${tint()} ${on() ? "font-semibold text-foreground" : "font-medium text-foreground-2"}`}>{props.title}</Text>
      <Text class="text-note text-muted-foreground line-clamp-1">{props.sub}</Text>
    </BaseButton>
  );
}

/** 20x20 hit target with 12x12 five-point star for pinning a series or version. */
function StarPin(props: { pinned: boolean; label: string; onPress: () => void }) {
  return (
    <BaseButton
      accessibilityLabel={props.label}
      accessibilityState={{ selected: props.pinned }}
      tooltip={hint(() => props.label)}
      onPress={props.onPress}
      class={`size-5 shrink-0 items-center justify-center rounded-md ${feel()} hover:bg-raised active:scale-[0.85] motion-reduce:active:scale-100`}
    >
      <View class={props.pinned ? "" : "opacity-45"}>
        <Icon src={props.pinned ? starFilledIcon : starIcon} size={12} ink={props.pinned ? "warning" : "muted-foreground"} />
      </View>
    </BaseButton>
  );
}

/** Drives smooth critically-damped 1 -> 1.028 -> 1 scale for a lifted card or version row. */
function useLiftScale(lifted: () => boolean) {
  const scale = createAnimatedValue(1);
  let was = false;
  effect(() => {
    const on = lifted();
    if (on === was) return;
    was = on;
    if (reduceMotion()) scale.set(1);
    else void scale.spring(on ? 1.028 : 1, on ? LIFT_SPRING : LAND_SPRING);
  });
  return scale;
}

function RailGroupCard(props: { slot: GroupSlot; nth: number }) {
  const c = useConsole();
  // Capture entrance motion once at mount so reordering (`nth` changing) never replays fade-in.
  const enterStyle = arrive(props.nth + 2);
  const key = props.slot.key;
  const group = computed<ModelGroup | undefined>(() => c.visibleGroups().find((g) => g.key === key));
  const fullGroup = computed<ModelGroup | undefined>(() => c.orderedGroups().find((g) => g.key === key));

  const pinned = () => c.groupPinned(key);
  const folded = () => c.groupFolded(key);
  const lifted = () => c.flyingGroup() === key && c.flyPhase() === 1;
  const onTop = () => c.flyingGroup() === key && c.flyPhase() > 0;
  const childFlying = () => !!c.flyingModel() && c.flyPhase() > 0 && (group()?.models.some((m) => m.id === c.flyingModel()) ?? false);
  const scale = useLiftScale(lifted);

  const activeInGroup = computed(() => {
    const g = group();
    if (!g) return null;
    const sw = c.loadingId();
    if (sw) {
      const m = g.models.find((x) => x.id === sw);
      if (m) return { model: m, kind: "loading" as const };
    }
    const run = c.served()?.model?.id;
    if (run) {
      const m = g.models.find((x) => x.id === run);
      if (m) return { model: m, kind: "running" as const };
    }
    return null;
  });

  const canGroupDrop = (v: unknown) => {
    const d = v as DragPayload | null;
    return !!d && d.kind === "group" && d.key !== key;
  };
  const onGroupDrop = ({ value }: { value: unknown }) => {
    const d = value as DragPayload | null;
    if (d && d.kind === "group" && d.key !== key) c.reorderGroup(d.key, key);
  };

  if (props.slot.solo) {
    const model = () => group()?.models[0];
    const hasSiblings = () => (fullGroup()?.models.length ?? 0) > 1;
    const running = () => !!model() && c.served()?.model?.id === model()!.id;
    const loading = () => !!model() && c.loadingId() === model()!.id;
    return (
      <If when={model()}>
        {(m) => (
          <ContextMenu
            {...popup}
            popupClass={`${popup.popupClass} min-w-44 p-1`}
            trigger={
              <View
                dragValue={{ kind: "group", key } satisfies DragPayload}
                dragPreview={
                  <View class="rounded-(--radius) border border-border-strong bg-popover px-3 py-2 shadow-lg">
                    <Text class="text-body font-semibold text-popover-foreground">{m().name}</Text>
                  </View>
                }
                canDrop={canGroupDrop}
                onDrop={onGroupDrop}
                style={{
                  ...enterStyle,
                  scale,
                  zIndex: onTop() ? 30 : 0,
                }}
                class={`mb-1.5 gap-[3px] overflow-hidden rounded-(--radius-tile) border px-3 py-2.5 ${tint()} data-dragging:opacity-50 data-drag-over:border-accent ${
                  lifted()
                    ? "border-border-strong bg-raised shadow-lg"
                    : running()
                      ? "border-transparent bg-raised hover:border-border-strong"
                      : loading()
                        ? "border-warning/70 bg-card"
                        : "border-transparent bg-card hover:border-border-strong"
                }`}
              >
                <ModelRowContent
                  model={m()}
                  displayName={m().name}
                  pinned={pinned()}
                  pinLabel={pinned() ? `取消置顶 ${m().name}` : `置顶 ${m().name}`}
                  onTogglePin={() => c.toggleGroupPin(key)}
                />
                <If when={loading()}><Band class="absolute inset-x-0 bottom-0 h-0.5" /></If>
              </View>
            }
          >
            <MenuItem class={menuRow} onSelect={() => c.toggleGroupPin(key)}>
              <Text class="text-body text-popover-foreground">{pinned() ? "取消置顶" : "置顶这个系列"}</Text>
            </MenuItem>
            <MenuItem class={menuRow} disabled={!c.canMoveGroup(key, -1)} onSelect={() => c.moveGroup(key, -1)}>
              <Text class="text-body text-popover-foreground">上移</Text>
            </MenuItem>
            <MenuItem class={menuRow} disabled={!c.canMoveGroup(key, 1)} onSelect={() => c.moveGroup(key, 1)}>
              <Text class="text-body text-popover-foreground">下移</Text>
            </MenuItem>
            <MenuSeparator class="my-1 h-px bg-border-strong" />
            <If when={hasSiblings()}>
              <MenuItem class={menuRow} disabled={!!c.cannotHideModel(m())} onSelect={() => c.hideModel(m())}>
                <Text class="text-body text-popover-foreground">隐藏这个版本</Text>
              </MenuItem>
            </If>
            <MenuItem class={menuRow} disabled={!!(fullGroup() && c.cannotHideGroup(fullGroup()!))} onSelect={() => fullGroup() && c.hideGroup(fullGroup()!)}>
              <Text class="text-body text-popover-foreground">在侧栏隐藏这个系列</Text>
            </MenuItem>
            <MenuItem class={menuRow} destructive disabled={!!c.cannotRemove(m())} onSelect={() => c.askRemove(m())}>
              <Text class="text-body text-destructive">移除…</Text>
            </MenuItem>
            <MenuSeparator class="my-1 h-px bg-border-strong" />
            <MenuItem class={menuRow} onSelect={c.openManage}>
              <Text class="text-body text-popover-foreground">管理模型</Text>
            </MenuItem>
          </ContextMenu>
        )}
      </If>
    );
  }

  // Multi-version group card with native springing Collapsible + intra-group drag-and-drop.
  let innerRef: ViewRef | undefined;
  let lastInnerOrder = "";
  effect(() => {
    const sig = (group()?.models ?? []).map((m) => m.id).join("|");
    if (lastInnerOrder && sig !== lastInnerOrder && !reduceMotion()) innerRef?.animateLayout(glideLayout);
    lastInnerOrder = sig;
  });

  const anyRunning = () => activeInGroup()?.kind === "running";
  const anyLoading = () => activeInGroup()?.kind === "loading";

  return (
    <If when={group()}>
      {(g) => (
        <View
          canDrop={canGroupDrop}
          onDrop={onGroupDrop}
          style={{
            ...enterStyle,
            scale,
            zIndex: onTop() ? 30 : childFlying() ? 10 : 0,
          }}
          class={`mb-1.5 overflow-hidden rounded-(--radius-tile) border ${tint()} data-dragging:opacity-50 data-drag-over:border-accent ${
            lifted()
              ? "border-border-strong bg-raised shadow-lg"
              : anyRunning()
                ? "border-transparent bg-raised hover:border-border-strong"
                : anyLoading()
                  ? "border-warning/70 bg-card"
                  : "border-transparent bg-card hover:border-border-strong"
          }`}
        >
          <Collapsible
            open={!folded()}
            reveal
            revealSpring={spring.settle}
            content={
              <View ref={(v) => (innerRef = v)} class="px-1.5 pb-1.5">
                <Each of={g().models} key={(m) => m.id}>
                  {(m) => <VersionRow groupKey={key} groupName={props.slot.name} model={m()} fullGroup={fullGroup()} />}
                </Each>
              </View>
            }
          >
            <ContextMenu
              {...popup}
              popupClass={`${popup.popupClass} min-w-44 p-1`}
              trigger={
                <View
                  dragValue={{ kind: "group", key } satisfies DragPayload}
                  dragPreview={
                    <View class="rounded-(--radius) border border-border-strong bg-popover px-3 py-2 shadow-lg">
                      <Text class="text-body font-semibold text-popover-foreground">{groupLabel(g())}</Text>
                    </View>
                  }
                  class="flex-row items-center gap-1.5 px-3 py-2.5 data-dragging:opacity-50"
                >
                  <StarPin
                    pinned={pinned()}
                    label={pinned() ? `取消置顶 ${groupLabel(g())}` : `置顶 ${groupLabel(g())}`}
                    onPress={() => c.toggleGroupPin(key)}
                  />
                  <BaseButton
                    accessibilityLabel={`${folded() ? "展开" : "折叠"} ${groupLabel(g())}`}
                    accessibilityState={{ expanded: !folded() }}
                    onPress={() => c.toggleGroup(key)}
                    class="min-w-0 flex-1 flex-row items-center gap-1.5"
                  >
                    <MiddleCut text={groupLabel(g())} class="text-body font-semibold text-foreground" />
                    <Text class="shrink-0 text-note text-muted-foreground">{`${g().models.length} 个版本`}</Text>
                    <View class={`transition-transform duration-200 ease-settle ${folded() ? "" : "rotate-180"}`}>
                      <Icon src={chevronIcon} size={12} ink="muted-foreground" />
                    </View>
                  </BaseButton>
                </View>
              }
            >
              <MenuItem class={menuRow} onSelect={() => c.toggleGroupPin(key)}>
                <Text class="text-body text-popover-foreground">{pinned() ? "取消置顶" : "置顶这个系列"}</Text>
              </MenuItem>
              <MenuItem class={menuRow} disabled={!c.canMoveGroup(key, -1)} onSelect={() => c.moveGroup(key, -1)}>
                <Text class="text-body text-popover-foreground">上移</Text>
              </MenuItem>
              <MenuItem class={menuRow} disabled={!c.canMoveGroup(key, 1)} onSelect={() => c.moveGroup(key, 1)}>
                <Text class="text-body text-popover-foreground">下移</Text>
              </MenuItem>
              <MenuSeparator class="my-1 h-px bg-border-strong" />
              <MenuItem class={menuRow} disabled={!!(fullGroup() && c.cannotHideGroup(fullGroup()!))} onSelect={() => fullGroup() && c.hideGroup(fullGroup()!)}>
                <Text class="text-body text-popover-foreground">在侧栏隐藏这个系列</Text>
              </MenuItem>
              <MenuSeparator class="my-1 h-px bg-border-strong" />
              <MenuItem class={menuRow} onSelect={c.openManage}>
                <Text class="text-body text-popover-foreground">管理模型</Text>
              </MenuItem>
            </ContextMenu>
          </Collapsible>

          {/* Compact active-model line shown when the group is folded. */}
          <If when={folded() ? activeInGroup() : null}>
            {(act) => (
              <View class="border-t border-border px-3 pb-2.5 pt-2">
                <View class="flex-row items-center gap-2">
                  <MiddleCut text={versionName(props.slot.name, act().model.name)} full={act().model.name} class="text-note font-medium text-foreground-2" />
                  <Pill text={act().kind === "loading" ? "加载中" : "运行中"} tone={act().kind === "loading" ? "warning" : "success"} />
                </View>
                <If when={act().kind === "loading"}><Band class="mt-1.5 h-0.5 w-full" /></If>
              </View>
            )}
          </If>
        </View>
      )}
    </If>
  );
}

function VersionRow(props: { groupKey: string; groupName: string; model: Model; fullGroup?: ModelGroup }) {
  const c = useConsole();
  const id = props.model.id;
  const display = () => versionName(props.groupName, props.model.name);
  const pinned = () => c.modelPinned(id);
  const loading = () => c.loadingId() === id;
  const lifted = () => c.flyingModel() === id && c.flyPhase() === 1;
  const onTop = () => c.flyingModel() === id && c.flyPhase() > 0;
  const scale = useLiftScale(lifted);

  return (
    <ContextMenu
      {...popup}
      popupClass={`${popup.popupClass} min-w-44 p-1`}
      trigger={
        <View
          dragValue={{ kind: "model", groupKey: props.groupKey, id } satisfies DragPayload}
          dragPreview={
            <View class="rounded-(--radius) border border-border-strong bg-popover px-3 py-1.5 shadow-lg">
              <Text class="text-body font-medium text-popover-foreground">{display()}</Text>
            </View>
          }
          canDrop={(v) => {
            const d = v as DragPayload | null;
            return !!d && d.kind === "model" && d.groupKey === props.groupKey && d.id !== id;
          }}
          onDrop={({ value }) => {
            const d = value as DragPayload | null;
            if (d && d.kind === "model" && d.groupKey === props.groupKey && d.id !== id) {
              c.reorderModel(props.groupKey, d.id, id);
            }
          }}
          style={{ scale, zIndex: onTop() ? 30 : 0 }}
          class={`relative gap-0.5 rounded-(--radius) border px-2 py-[7px] ${tint()} data-dragging:opacity-50 data-drag-over:border-accent ${
            lifted() ? "border-border-strong bg-raised shadow-md" : "border-transparent bg-card"
          }`}
        >
          <View class={`absolute inset-x-1.5 top-0 h-px bg-border pointer-events-none ${tint()} ${lifted() ? "opacity-0" : ""}`} />
          <ModelRowContent
            model={props.model}
            displayName={display()}
            pinned={pinned()}
            pinLabel={pinned() ? `取消置顶 ${display()}` : `置顶 ${display()}`}
            onTogglePin={() => c.toggleModelPin(id)}
          />
          <If when={loading()}><Band class="mt-1 h-0.5 w-full" /></If>
        </View>
      }
    >
      <MenuItem class={menuRow} onSelect={() => c.toggleModelPin(id)}>
        <Text class="text-body text-popover-foreground">{pinned() ? "取消置顶" : "置顶这个版本"}</Text>
      </MenuItem>
      <MenuItem class={menuRow} disabled={!c.canMoveModel(props.groupKey, id, -1)} onSelect={() => c.moveModel(props.groupKey, id, -1)}>
        <Text class="text-body text-popover-foreground">上移</Text>
      </MenuItem>
      <MenuItem class={menuRow} disabled={!c.canMoveModel(props.groupKey, id, 1)} onSelect={() => c.moveModel(props.groupKey, id, 1)}>
        <Text class="text-body text-popover-foreground">下移</Text>
      </MenuItem>
      <MenuSeparator class="my-1 h-px bg-border-strong" />
      <MenuItem class={menuRow} disabled={!!c.cannotHideModel(props.model)} onSelect={() => c.hideModel(props.model)}>
        <Text class="text-body text-popover-foreground">隐藏这个版本</Text>
      </MenuItem>
      <MenuItem class={menuRow} disabled={!!(props.fullGroup && c.cannotHideGroup(props.fullGroup))} onSelect={() => props.fullGroup && c.hideGroup(props.fullGroup)}>
        <Text class="text-body text-popover-foreground">在侧栏隐藏这个系列</Text>
      </MenuItem>
      <MenuItem class={menuRow} destructive disabled={!!c.cannotRemove(props.model)} onSelect={() => c.askRemove(props.model)}>
        <Text class="text-body text-destructive">移除…</Text>
      </MenuItem>
      <MenuSeparator class="my-1 h-px bg-border-strong" />
      <MenuItem class={menuRow} onSelect={c.openManage}>
        <Text class="text-body text-popover-foreground">管理模型</Text>
      </MenuItem>
    </ContextMenu>
  );
}

function ModelRowContent(props: {
  model: Model;
  displayName: string;
  pinned: boolean;
  pinLabel: string;
  onTogglePin: () => void;
}) {
  const c = useConsole();
  const running = () => c.served()?.model?.id === props.model.id;
  const loading = () => c.loadingId() === props.model.id;
  const verb = () => (c.served() ? "切换" : "加载");
  const label = () => (c.served() ? `切换到 ${props.model.name}` : `加载 ${props.model.name}`);
  const line = () => shortModelSummary(props.model, props.displayName);
  return (
    <>
      <View class="h-7 flex-row items-center gap-1.5">
        <MiddleCut text={props.displayName} full={props.model.name} class="text-body font-semibold text-foreground" />
        <StarPin pinned={props.pinned} label={props.pinLabel} onPress={props.onTogglePin} />
        <If when={running()}><Pill text="运行中" tone="success" /></If>
        <If when={loading()}><Pill text="加载中" tone="warning" /></If>
        <If when={!running() && !loading()}>
          <Confirm
            button={{ small: true, label: verb(), name: label(), off: c.loadOff() }}
            title={`${label()}？`}
            cost={c.switchCost(props.model.id)}
            yes={`确认${verb()}`}
            onYes={() => c.loadModel(props.model.id)}
          />
        </If>
      </View>
      <If when={line()}><Text class="text-note text-muted-foreground line-clamp-1">{line()}</Text></If>
    </>
  );
}

function HiddenTray() {
  const c = useConsole();
  return (
    <If when={c.hasHiddenInRail()}>
      <View class="mt-1 overflow-hidden rounded-(--radius) border border-border">
        <Collapsible
          open={c.hiddenOpen()}
          reveal
          revealSpring={spring.settle}
          content={
            <View class="gap-1.5 border-t border-border px-3 py-2">
              <Each of={c.hiddenGroups()} key={(g) => g.key}>
                {(g) => (
                  <View class="flex-row items-center gap-2">
                    <MiddleCut text={groupLabel(g())} class="text-note text-foreground-2" />
                    <Button small kind="ghost" label="显示" name={`显示 ${groupLabel(g())}`} onPress={() => c.setGroupHidden(g().key, false)} />
                  </View>
                )}
              </Each>
              <Each of={c.hiddenModels()} key={(h) => h.model.id}>
                {(h) => (
                  <View class="flex-row items-center gap-2">
                    <MiddleCut text={h().model.name} class="text-note text-foreground-2" />
                    <Button small kind="ghost" label="显示" name={`显示 ${h().model.name}`} onPress={() => c.setModelHidden(h().model.id, false)} />
                  </View>
                )}
              </Each>
            </View>
          }
        >
          <BaseButton
            accessibilityLabel={c.hiddenOpen() ? "收起已隐藏的模型" : "查看已隐藏的模型"}
            accessibilityState={{ expanded: c.hiddenOpen() }}
            tooltip={hint(() => "点开可随时把隐藏的模型重新放回侧栏")}
            onPress={() => c.hiddenOpen.set(!c.hiddenOpen())}
            class={`flex-row items-center gap-1.5 px-3 py-2 ${tint()} hover:bg-raised/55`}
          >
            <Text class="min-w-0 flex-1 text-note text-muted-foreground line-clamp-1">{c.hiddenSummaryText()}</Text>
            <View class={`transition-transform duration-200 ease-settle ${c.hiddenOpen() ? "rotate-180" : ""}`}>
              <Icon src={chevronIcon} size={12} ink="muted-foreground" />
            </View>
          </BaseButton>
        </Collapsible>
      </View>
    </If>
  );
}

const quietRow = () => `flex-row items-center gap-2 rounded-(--radius) border border-border px-2.5 py-2 ${feel()} hover:border-border-strong hover:bg-raised/55 active:scale-[0.98] motion-reduce:active:scale-100`;

function UpdateRow(props: { version: string }) {
  const c = useConsole();
  return (
    <BaseButton class={quietRow()} onPress={c.openUpdate} accessibilityLabel={`新版本 ${props.version}，查看更新说明`} tooltip={hint(() => "在浏览器里打开发布页；下载和替换由你自己完成", "top")}>
      <Dot tone="accent" />
      <Text class="flex-1 text-body text-foreground line-clamp-1">{`新版本 ${props.version}`}</Text>
      <Text class="text-note text-muted-foreground">查看</Text>
    </BaseButton>
  );
}

const menuRow = "rounded-md px-2.5 py-2 transition-colors duration-100 hover:bg-lift focus:bg-lift";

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

export function ThemeButton() {
  const c = useConsole();
  const dark = () => c.theme() === "dark";
  const label = () => (dark() ? "切换到浅色" : "切换到深色");
  let button: ViewRef | undefined;
  return (
    <BaseButton
      ref={(v: ViewRef) => (button = v)}
      accessibilityLabel={label()}
      tooltip={hint(label, "top")}
      onPress={() => void spreadFrom(button, () => c.setTheme(dark() ? "light" : "dark"))}
      class={`size-[34px] items-center justify-center rounded-(--radius) ${feel()} hover:bg-raised active:scale-[0.92] motion-reduce:active:scale-100`}
    >
      <View class={`absolute transition duration-300 ease-settle ${dark() ? "" : "opacity-0 rotate-90 scale-50"}`}><Icon src={moonIcon} /></View>
      <View class={`absolute transition duration-300 ease-settle ${dark() ? "opacity-0 -rotate-90 scale-50" : ""}`}><Icon src={sunIcon} /></View>
    </BaseButton>
  );
}
