// F1 "这次花在哪" + F2 "往次用量与结束原因" + N2 nsh-native <Plot> 7-day stacked chart inside
// the "往次" popover (aligned verbatim with spec.md v1).

import { computed, Scroll, signal, Text, View } from "nsh";
import { Popover } from "nsh/base";
import { Bar, Plot, PlotAxis } from "nsh/base/plot";
import { useConsole } from "../context";
import { spent } from "../core/ledger";
import {
  formatDurationZh,
  formatMonthDayTime,
  formatUseBreakdown,
  type HistorySession,
  lastSessionLine,
  recentSessions,
  USE_TOOLTIP,
  whyText,
} from "../core/usage";
import { Button, hint, popup } from "../ui/controls";
import { follow, tint } from "../ui/motion";
import { Swap } from "../ui/text";

/** 3-segment thin bar (busy blue / loading amber / idle neutral) using the same glide spring as Gauge. */
function UseBar(props: { busy: number; loading: number; idle: number }) {
  const width = signal(0);
  const b = follow(() => props.busy, "glide", 0.01);
  const l = follow(() => props.loading, "glide", 0.01);
  return (
    <View
      class="h-1.5 overflow-hidden rounded-full bg-border-strong"
      role="image"
      accessibilityLabel={`推理 ${Math.round(props.busy * 100)}%，准备和加载 ${Math.round(props.loading * 100)}%，闲置 ${Math.round(props.idle * 100)}%`}
      onLayout={(e) => width.set(e.bounds.size.width)}
    >
      <View
        class={`absolute bottom-0 left-0 top-0 bg-warning ${tint()}`}
        style={{ width: width(), translate: [b.add(l).sub(1).mul(width()), 0], opacity: props.loading > 0 ? 1 : 0 }}
      />
      <View
        class={`absolute bottom-0 left-0 top-0 bg-info ${tint()}`}
        style={{ width: width(), translate: [b.sub(1).mul(width()), 0] }}
      />
    </View>
  );
}

/** N2 (nsh-native): 7-day stacked CU breakdown chart inside the "往次" popover using nsh/base/plot. */
function HistoryPlot(props: { rows: { label: string; busy: number; loading: number; idle: number; total: number }[] }) {
  const hovered = signal<number | null>(null);
  const active = () => {
    const idx = hovered();
    return idx !== null ? props.rows[idx] ?? null : null;
  };
  return (
    <View class="gap-2 border-t border-border-strong/50 pt-2.5">
      <View class="flex-row items-center justify-between gap-2">
        <View class="flex-row items-center gap-3">
          <View class="flex-row items-center gap-1">
            <View class="size-2 rounded-full bg-info" />
            <Text class="text-[11px] text-muted-foreground">推理</Text>
          </View>
          <View class="flex-row items-center gap-1">
            <View class="size-2 rounded-full bg-warning" />
            <Text class="text-[11px] text-muted-foreground">准备</Text>
          </View>
          <View class="flex-row items-center gap-1">
            <View class="size-2 rounded-full bg-border-strong" />
            <Text class="text-[11px] text-muted-foreground">闲置</Text>
          </View>
        </View>
        <If when={active()} else={<Text class="text-[11px] text-muted-foreground">按日分摊</Text>}>
          {(r) => (
            <Text class="font-mono text-[11px] tabular-nums text-popover-foreground">
              {`${r().label} · ${r().total.toFixed(1)} CU`}
            </Text>
          )}
        </If>
      </View>
      <Plot
        data={props.rows}
        x="label"
        xScale={{ type: "band", paddingInner: 0.3, paddingOuter: 0.08 }}
        yScale={{ type: "linear", domain: [0, Math.max(1, ...props.rows.map((r) => r.total))] }}
        class="h-[74px] pb-4"
        accessibilityLabel="近 7 天算力构成柱图"
        onHoverChange={(e) => hovered.set(e.index)}
      >
        <Bar value="busy" stack="use" class="fill-info" cornerRadii={2} inactiveOpacity={0.45} />
        <Bar value="loading" stack="use" class="fill-warning" cornerRadii={2} inactiveOpacity={0.45} />
        <Bar value="idle" stack="use" class="fill-border-strong" cornerRadii={2} inactiveOpacity={0.45} />
        <PlotAxis placement="bottom" labelClass="text-[10px] text-muted-foreground pt-1" />
      </Plot>
    </View>
  );
}

export function UsageSection() {
  const c = useConsole();
  const open = signal(false);

  const billing = computed(() => c.connected() || c.account().active > 0);
  const f1 = computed(() => {
    const rawUse = c.live()?.use ?? null;
    if (!rawUse) return null;
    return formatUseBreakdown(
      { busyS: rawUse.busy_s, loadingS: rawUse.loading_s, idleS: rawUse.idle_s },
      spent(c.ledger()),
      c.billingLive(),
    );
  });

  const hasHistory = computed(() => c.historyBook().sessions.length > 0);
  const lastLine = computed(() => lastSessionLine(c.historyBook()));
  const summary = computed(() => c.historySummary());
  const recent = computed(() => recentSessions(c.historyBook(), 10));
  const hasPlotData = computed(() => summary().chartRows.some((r) => r.busy + r.loading + r.idle > 0));

  // Show nothing at all when neither F1 nor F2 applies (pixel-identical to 0.9).
  const shown = computed(() => !!f1() || hasHistory());

  return (
    <If when={shown()}>
      <View class="flex-row items-center gap-3 border-t border-border-strong/70 pt-4">
        <View class="min-w-0 flex-1 gap-2">
          <If when={f1()}>
            {(u) => (
              <View class="gap-2" tooltip={hint(() => USE_TOOLTIP)}>
                <UseBar busy={u().busyShare} loading={u().loadingShare} idle={u().idleShare} />
                <Swap text={u().text} class="text-note tabular-nums text-foreground-2" />
              </View>
            )}
          </If>
          <If when={!billing() && hasHistory()}>
            <Text class="text-body tabular-nums text-foreground-2">{lastLine()}</Text>
          </If>
        </View>

        <If when={hasHistory()}>
          <Popover
            open={open()}
            onOpenChange={(e) => {
              open.set(e.open);
              if (e.open) c.touchClock();
            }}
            align="end"
            offset={6}
            margin={8}
            {...popup}
            trigger={<Button small kind="ghost" label="往次" />}
          >
            <View class="w-[360px] gap-3 p-4">
              <Text role="header" class="font-serif text-head text-popover-foreground">往次用量</Text>
              <Text class="text-body font-medium tabular-nums text-popover-foreground">{summary().headline}</Text>

              <If when={hasPlotData()}>
                <HistoryPlot rows={summary().chartRows} />
              </If>

              <If when={recent().length > 5} else={
                <View class="gap-2">
                  <SessionRows items={recent()} />
                </View>
              }>
                <Scroll class="h-[240px]" contentClass="gap-2 pr-1">
                  <SessionRows items={recent()} />
                </Scroll>
              </If>

              <Text class="text-note text-muted-foreground">从装上 1.0 起记录，只存在这台电脑。</Text>
            </View>
          </Popover>
        </If>
      </View>
    </If>
  );
}

function SessionRows(props: { items: HistorySession[] }) {
  return (
    <Each of={props.items} key={(s) => s.startMs}>
      {(s) => {
        const dur = () => formatDurationZh((s().endMs - s().startMs) / 1000);
        const sub = () => [s().gpu, whyText(s().why)].filter(Boolean).join(" · ");
        return (
          <View class="flex-row items-center gap-3 border-t border-border-strong/50 pt-2">
            <View class="min-w-0 flex-1 gap-0.5">
              <Text class="text-body tabular-nums text-popover-foreground line-clamp-1">
                {`${formatMonthDayTime(s().startMs)} · ${dur()}`}
              </Text>
              <Text class="text-note text-muted-foreground line-clamp-1">{sub()}</Text>
            </View>
            <Text class="font-mono text-body tabular-nums text-popover-foreground">
              {`${s().exact ? "" : "≥ "}${s().spent.toFixed(2)} CU`}
            </Text>
          </View>
        );
      }}
    </Each>
  );
}
