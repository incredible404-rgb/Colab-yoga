// Model list management modal: inspect & add a model from a Hugging Face link, hide/show or
// remove models, and restore removed built-in models (aligned with main@931fb38 addmodel.go).

import { computed, Scroll, Text, View } from "nsh";
import { Button as BaseButton, Dialog } from "nsh/base";
import { useConsole } from "../context";
import { groupLabel, versionName } from "../core/rail";
import { Band, Button, Chip, Confirm, Field, hint, MiddleCut } from "../ui/controls";
import { tint } from "../ui/motion";
import { Title } from "../ui/look";

const LLM_SERVICE_PAGE = "https://github.com/incredible404-rgb/colab-gpu-llm-service";

function formatSize(gb: number): string {
  return gb < 10 ? `${gb.toFixed(1)} GB` : `${Math.round(gb)} GB`;
}

export function ModelManager() {
  const c = useConsole();
  const busy = () => c.modelBusy();
  const hasInspect = computed(() => c.modelVariants().length > 0 || c.modelOffers().length > 0 || !!c.modelChecked());
  const groups = computed(() => c.orderedGroups());
  const line = () => {
    const doing = { "": "", inspect: "正在查看这个仓库…", add: "正在登记模型…", remove: "正在移除…", restore: "正在放回…" }[busy()];
    return doing || c.modelError() || "这一步只登记，加载时才下载到 G4。";
  };

  return (
    <Dialog
      open={c.manageOpen()}
      onOpenChange={(e) => !e.open && c.manageOpen.set(false)}
      role="dialog"
      animation="fade"
      accessibilityLabel="管理模型"
      backdropClass="bg-black/35"
      class="m-auto max-h-[82%] w-[560px] gap-4 rounded-(--radius-card) border border-border-strong bg-popover p-6 shadow-lg"
    >
      <View class="flex-row items-center gap-2">
        <View class="flex-1"><Title size="title" text="管理模型" class="text-popover-foreground" /></View>
        <Button small kind="ghost" label="关闭" onPress={() => c.manageOpen.set(false)} />
      </View>

      {/* Add from Hugging Face link */}
      <View class="gap-2.5">
        <Text class="text-body text-foreground-2">贴一个 Hugging Face 模型的链接来添加。</Text>
        <View class="flex-row items-center gap-2">
          <Field
            bare
            autoFocus
            label="模型链接"
            value={c.modelLink()}
            placeholder="huggingface.co/作者/模型"
            onChange={(v) => c.modelLink.set(v)}
            onSubmit={() => void c.inspectLink()}
          />
          <Button
            label="检查"
            off={!c.modelLink().trim() ? "先粘贴 Hugging Face 链接" : busy() ? "稍等，正在处理" : ""}
            onPress={() => void c.inspectLink()}
          />
        </View>

        {/* What it does, why it failed and otherwise a hint share one place, with room for two lines, so
            that nothing below moves under the pointer. */}
        <View class="-mt-1 min-h-[45px] gap-[7px]">
          <View class="h-0.5"><If when={busy()}><Band class="h-0.5" /></If></View>
          <Text class={`text-body ${tint()} ${c.modelError() && !busy() ? "text-warning select-text" : "text-muted-foreground"}`}>{line()}</Text>
        </View>
        <If when={c.modelNoHelper()}>
          <View class="flex-row"><Button small label="打开项目页" onPress={() => c.host.openUrl(LLM_SERVICE_PAGE)} /></View>
        </If>

        {/* Suggestions when user pasted an original-weights repo */}
        <If when={c.modelOffers().length > 0}>
          <View class="gap-1.5">
            <Each of={c.modelOffers()} key={(o) => o.repo}>
              {(o) => (
                <BaseButton
                  onPress={() => {
                    c.modelLink.set(`https://huggingface.co/${o().repo}`);
                    void c.inspectLink();
                  }}
                  class={`flex-row items-center gap-2 rounded-(--radius) border border-border-strong bg-lift/60 px-3 py-2 ${tint()} hover:bg-lift`}
                >
                  <MiddleCut text={o().repo} class="text-body font-medium text-popover-foreground" />
                  <If when={o().downloads > 0}>
                    <Text class="text-note tabular-nums text-muted-foreground">{`${Math.round(o().downloads)} 次下载`}</Text>
                  </If>
                </BaseButton>
              )}
            </Each>
          </View>
        </If>

        {/* G4 96 GB choices */}
        <If when={c.modelVariants().length > 0}>
          <View class="gap-2 rounded-(--radius-tile) border border-border-strong bg-card p-3">
            <View class="flex-row items-center gap-2">
              <Text class="flex-1 font-mono text-note text-foreground-2 line-clamp-1">{c.modelRepo()}</Text>
              <Text class="text-note text-muted-foreground">按 G4 的 96 GB 显存算</Text>
            </View>
            <Scroll class="max-h-[210px]" contentClass="gap-1">
              <Each of={c.modelVariants()} key={(v) => v.id}>
                {(v) => {
                  const picked = () => c.modelPick() === v().id;
                  const best = () => c.modelBest() === v().id;
                  return (
                    <BaseButton
                      role="radio"
                      accessibilityState={{ checked: picked(), disabled: !v().fits }}
                      accessibilityLabel={`选择版本 ${v().quant}`}
                      tooltip={hint(() => (!v().fits ? v().why : v().needGB > 0 ? `约占 ${Math.round(v().needGB)} GB 显存` : ""))}
                      onPress={() => v().fits && c.modelPick.set(v().id)}
                      class={`flex-row items-center gap-2.5 rounded-(--radius) px-2.5 py-2 ${tint()} ${
                        !v().fits ? "opacity-55" : picked() ? "bg-lift" : "hover:bg-lift/55"}`}
                    >
                      <View class={`size-3.5 items-center justify-center rounded-full border-[1.5px] ${picked() ? "border-accent" : "border-border-strong"}`}>
                        <View class={`size-1.5 rounded-full bg-accent ${picked() ? "" : "scale-0"}`} />
                      </View>
                      <Text class={`flex-1 text-body ${picked() ? "font-semibold text-foreground" : "text-foreground-2"} line-clamp-1`}>
                        {v().quant || v().id}
                      </Text>
                      <If when={best()}><Chip text="推荐" /></If>
                      <If when={!v().fits}><Text class="text-note text-destructive">放不下</Text></If>
                      <If when={v().fits && v().context > 0}>
                        <Text class="text-note text-muted-foreground">{`上下文 ${Math.floor(v().context / 1024)}K`}</Text>
                      </If>
                      <If when={v().sizeGB > 0}>
                        <Text class="font-figure text-note tabular-nums text-muted-foreground">{formatSize(v().sizeGB)}</Text>
                      </If>
                    </BaseButton>
                  );
                }}
              </Each>
            </Scroll>
          </View>
        </If>

        <If when={hasInspect()}>
          <View class="flex-row justify-end gap-2">
            <Button small kind="ghost" label="返回" off={busy() ? "稍等，正在处理" : ""} onPress={c.clearInspect} />
            <If when={c.modelVariants().length > 0}>
              <Button
                small
                kind="ink"
                label={busy() === "add" ? "添加中…" : "添加"}
                off={!c.modelPick() ? "没有可放进 G4 的版本" : busy() ? "稍等，正在处理" : ""}
                onPress={() => void c.addPicked()}
              />
            </If>
          </View>
        </If>
      </View>

      {/* Current catalog + removed models */}
      <Scroll class="h-[360px] border-t border-border-strong" contentClass="gap-3 pb-1 pt-3">
        <If when={!groups().length}>
          <View class="gap-1 py-2.5">
            <Text class="text-lead font-semibold text-foreground">还没有模型</Text>
            <Text class="text-note text-muted-foreground">
              {c.removedModels().length ? "在上面贴一个链接来添加，或把下面移除过的放回来。" : "在上面贴一个 Hugging Face 链接，点「检查」就能添加。"}
            </Text>
          </View>
        </If>
        <Each of={groups()} key={(g) => g.key}>
          {(g) => {
            const multi = () => g().models.length > 1;
            const groupHidden = () => c.groupHidden(g().key);
            const hideGroupOff = () => c.cannotHideGroup(g());
            return (
              <View class="gap-1.5 rounded-(--radius-tile) border border-border bg-card p-3">
                <If when={multi()}>
                  <View class="flex-row items-center gap-2 border-b border-border pb-2">
                    <Text class="flex-1 text-body font-semibold text-foreground line-clamp-1">{groupLabel(g())}</Text>
                    <Text class="text-note text-muted-foreground">{`${g().models.length} 个版本`}</Text>
                    <Button
                      small
                      kind="ghost"
                      label={groupHidden() ? "显示" : "隐藏"}
                      name={`${groupHidden() ? "显示" : "隐藏"} ${groupLabel(g())}`}
                      off={!groupHidden() ? hideGroupOff() : ""}
                      onPress={() => c.setGroupHidden(g().key, !groupHidden())}
                    />
                  </View>
                </If>
                <Each of={g().models} key={(m) => m.id}>
                  {(m) => {
                    const label = () => (multi() ? versionName(g().name, m().name) : m().name);
                    const hidden = () => c.modelHidden(m().id);
                    const hideOff = () => {
                      if (multi() && groupHidden()) return "整个系列已隐藏";
                      if (!multi() && groupHidden()) return "";
                      return multi() ? (!hidden() ? c.cannotHideModel(m()) : "") : (!groupHidden() ? hideGroupOff() : "");
                    };
                    const removeOff = () => c.cannotRemove(m());
                    return (
                      <View class="flex-row items-center gap-2 py-0.5">
                        <MiddleCut text={label()} full={m().name} class="text-body text-foreground" />
                        <If when={m().sizeGB > 0}>
                          <Text class="font-figure text-note tabular-nums text-muted-foreground">{`${Math.round(m().sizeGB)} GB`}</Text>
                        </If>
                        <Button
                          small
                          kind="ghost"
                          label={(multi() ? hidden() : groupHidden()) ? "显示" : "隐藏"}
                          name={`${(multi() ? hidden() : groupHidden()) ? "显示" : "隐藏"} ${m().name}`}
                          off={hideOff()}
                          onPress={() => (multi() ? c.setModelHidden(m().id, !hidden()) : c.setGroupHidden(g().key, !groupHidden()))}
                        />
                        <Confirm
                          button={{ small: true, kind: "danger", label: "移除", name: `移除 ${m().name}`, off: removeOff() }}
                          title={`移除 ${m().name}？`}
                          cost={`只从清单里去掉，${m().added ? "以后贴同一个链接可以再加回来。" : "随时可以在「管理」里放回来。"}`}
                          yes="移除"
                          danger
                          onYes={() => void c.removeModel(m())}
                        />
                      </View>
                    );
                  }}
                </Each>
              </View>
            );
          }}
        </Each>

        <If when={c.removedModels().length > 0}>
          <View class="gap-2 border-t border-border-strong pt-3">
            <Text class="text-note font-semibold text-muted-foreground">已移除</Text>
            <Each of={c.removedModels()} key={(r) => r.slug}>
              {(r) => (
                <View class="flex-row items-center gap-2 rounded-(--radius) border border-border bg-card px-3 py-2">
                  <Text class="min-w-0 flex-1 text-body text-foreground-2 line-clamp-1">{r().name}</Text>
                  <Button
                    small
                    label={busy() === "restore" ? "放回中…" : "放回"}
                    name={`放回 ${r().name}`}
                    off={busy() ? "稍等，正在处理" : ""}
                    onPress={() => void c.restoreModel(r().slug)}
                  />
                </View>
              )}
            </Each>
          </View>
        </If>
      </Scroll>
    </Dialog>
  );
}
