// Which compute units expire first (from auth_status credits[]), plus the "每一批" popover
// and inline arrival-date editor (aligned with main@931fb38 credits.go + arrivals.go).

import { computed, signal, Text, View } from "nsh";
import { Popover } from "nsh/base";
import { useConsole } from "../context";
import {
  type ArrivalRowInput,
  creditSummary,
  initialArrivals,
  lotWait,
  lotWhen,
  readArrivals,
} from "../core/credits";
import { thousands } from "../core/format";
import { Button, Field, popup, toneText } from "../ui/controls";
import { tint } from "../ui/motion";
import { Swap } from "../ui/text";
import { Title } from "../ui/look";

interface EditableRow extends ArrivalRowInput {
  id: number;
}

export function CreditsSection() {
  const c = useConsole();
  const lots = computed(() => (c.account().known && c.account().loggedIn ? c.account().credits : []));
  const summary = computed(() => creditSummary(lots(), c.now(), c.rate().rate, c.historySummary().avgDaily));
  const open = signal(false);

  // Arrival editor state lives inside the popover; resets if account changes.
  const editing = signal(false);
  const editingAccount = signal("");
  const rows = signal<EditableRow[]>([]);
  const busy = signal(false);
  const err = signal("");
  let nextRowId = 1;

  const isEditing = computed(() => editing() && editingAccount() === c.account().email);

  const openEditor = () => {
    const seed = initialArrivals(lots()).map((r) => ({ ...r, id: nextRowId++ }));
    editingAccount.set(c.account().email);
    rows.set(seed);
    err.set("");
    editing.set(true);
  };

  const addRow = () => {
    rows.update((list) => [...list, { id: nextRowId++, day: "", cu: "" }]);
    err.set("");
  };

  const dropRow = (id: number) => {
    rows.update((list) => list.filter((r) => r.id !== id));
    err.set("");
  };

  const updateRow = (id: number, patch: Partial<ArrivalRowInput>) => {
    rows.update((list) => list.map((r) => (r.id === id ? { ...r, ...patch } : r)));
    err.set("");
  };

  const validation = computed(() => readArrivals(rows(), Date.now()));

  const save = async () => {
    const v = readArrivals(rows(), Date.now());
    if (v.error || busy()) return;
    const acct = editingAccount();
    busy.set(true);
    err.set("");
    const res = await c.saveCreditArrivals(v.lots);
    busy.set(false);
    if (c.account().email !== acct) {
      editing.set(false);
      return;
    }
    if (res.error) {
      err.set(res.error);
      return;
    }
    editing.set(false);
    open.set(false);
  };

  return (
    <If when={lots().length > 0}>
      <View class="flex-row items-center gap-3 border-t border-border-strong/70 pt-4">
        <View class="min-w-0 flex-1 gap-1">
          <Swap
            text={summary().first}
            class={`text-body tabular-nums ${tint()} ${summary().soon ? toneText.warning : "text-foreground-2"}`}
          />
          <If when={summary().pace}>
            {(p) => <Text class="text-note tabular-nums text-muted-foreground">{p()}</Text>}
          </If>
        </View>
        <Popover
          open={open()}
          onOpenChange={(e) => {
            open.set(e.open);
            if (e.open) c.touchClock();
            else editing.set(false);
          }}
          align="end"
          offset={6}
          margin={8}
          {...popup}
          trigger={<Button small kind="ghost" label="每一批" />}
        >
          <View class="w-[360px] gap-3 p-4">
            <Title size="head" text="每一批算力的到期日" class="text-popover-foreground" />
            <If when={!isEditing()} else={
              <View class="gap-3">
                <Text class="text-note text-foreground-2">
                  写下还没过期的每一次到账，中间不要漏。日期看 Google 的订阅或付款邮件，CU 看当时的套餐或买了多少。
                </Text>
                <View class="gap-2">
                  <Each of={rows()} key={(r) => r.id}>
                    {(r, i) => (
                      <View class="flex-row items-center gap-2">
                        <Field
                          bare
                          label={`到账日 ${i() + 1}`}
                          value={r().day}
                          placeholder="2026-01-31"
                          onChange={(v) => updateRow(r().id, { day: v })}
                          onSubmit={() => void save()}
                        />
                        <View class="w-[92px]">
                          <Field
                            bare
                            label={`到账 CU ${i() + 1}`}
                            value={r().cu}
                            placeholder="500"
                            onChange={(v) => updateRow(r().id, { cu: v })}
                            onSubmit={() => void save()}
                          />
                        </View>
                        <Text class="text-note text-muted-foreground">CU</Text>
                        <Button
                          small
                          kind="ghost"
                          label="删"
                          name={`删掉到账 ${i() + 1}`}
                          off={busy() ? "正在保存" : ""}
                          onPress={() => dropRow(r().id)}
                        />
                      </View>
                    )}
                  </Each>
                </View>
                <If when={err()}>{(e) => <Text class="text-note text-warning">{e()}</Text>}</If>
                <View class="flex-row items-center gap-2">
                  <Button small label="加一次" off={busy() ? "正在保存" : ""} onPress={addRow} />
                  <View class="flex-1" />
                  <Button small kind="ghost" label="取消" off={busy() ? "正在保存" : ""} onPress={() => editing.set(false)} />
                  <Button
                    small
                    kind="ink"
                    label={busy() ? "保存中" : "保存"}
                    name="保存到账日"
                    off={busy() ? "正在保存" : validation().error}
                    onPress={() => void save()}
                  />
                </View>
              </View>
            }>
              <View class="gap-2.5">
                <Each of={lots()} key={(l, i) => `${i}-${l.expiresMs}-${l.afterMs}`}>
                  {(l) => (
                    <View class="flex-row items-center gap-3 border-t border-border-strong/50 pt-2">
                      <View class="min-w-0 flex-1 gap-0.5">
                        <Text class="text-body font-medium text-popover-foreground">{`${lotWhen(l())}到期`}</Text>
                        <Text class="text-note text-muted-foreground">{lotWait(l(), c.now())}</Text>
                      </View>
                      <Text class="font-mono text-body tabular-nums text-popover-foreground">{`${thousands(l().left)} CU`}</Text>
                    </View>
                  )}
                </Each>
                <Text class="text-note text-muted-foreground">
                  Colab 只给总余额，不列批次。这里按每次到账起 90 天、先到期的先扣来推算。
                </Text>
                <View class="flex-row justify-end">
                  <Button
                    small
                    label={summary().hasUnseen ? "补到账日" : "改到账日"}
                    name="写到账日"
                    onPress={openEditor}
                  />
                </View>
              </View>
            </If>
          </View>
        </Popover>
      </View>
    </If>
  );
}
