// With no model list the left rail says so in a line, and the steps that make one are a click
// away: what to have ready, the command to run, and where its file goes.

import { type JSX, Text, View } from "nsh";
import { Popover } from "nsh/base";
import { Button, hint, popup } from "../ui/controls";

export const LLM_SERVICE_PAGE = "https://github.com/incredible404-rgb/colab-gpu-llm-service";

export function exportCommand(os: "windows" | "macos"): string {
  return `${os === "windows" ? "python" : "python3"} -X utf8 scripts/colab_kernel.py --all`;
}

function Step(props: { n: number; text: string; children: JSX.Element }) {
  return (
    <View class="flex-row items-start gap-2.5">
      <View class="size-5 shrink-0 items-center justify-center rounded-full bg-lift">
        <Text class="text-note font-semibold text-foreground-2">{String(props.n)}</Text>
      </View>
      <View class="min-w-0 flex-1 items-start gap-2">
        <Text class="text-body text-foreground">{props.text}</Text>
        {props.children}
      </View>
    </View>
  );
}

export function ExportPopover(props: {
  os: "windows" | "macos";
  configDir: string;
  onOpenUrl: (url: string) => void;
  onCopy: (text: string, msg: string) => void;
  onOpenFolder: (path: string) => void;
  onRecheck: () => void;
}) {
  const command = () => exportCommand(props.os);
  return (
    <Popover align="start" offset={6} margin={8} {...popup} trigger={<Button small label="怎么导出" />}>
      <View class="w-[470px] gap-3.5 p-4">
        <Text role="header" class="font-serif text-head text-foreground">导出模型清单</Text>
        <Step n={1} text="准备好 colab-gpu-llm-service，按它的说明填好 .secrets.json。">
          <Button small label="打开项目页" onPress={() => props.onOpenUrl(LLM_SERVICE_PAGE)} />
        </Step>
        <Step n={2} text="在它的目录里运行：">
          <View class="flex-row items-center gap-2 self-stretch">
            <View class="min-w-0 flex-1 rounded-(--radius) bg-lift px-2.5 py-1.5">
              <Text class="font-mono text-note text-foreground line-clamp-1" tooltip={hint(command)}>{command()}</Text>
            </View>
            <Button small label="复制" name="复制命令" onPress={() => props.onCopy(command(), "已复制命令")} />
          </View>
        </Step>
        <Step n={3} text="清单会写到这个文件夹，一分钟内模型自动出现，不用重启。">
          <Text class="self-stretch font-mono text-note text-muted-foreground line-clamp-1" tooltip={hint(() => props.configDir)}>{props.configDir}</Text>
          <View class="flex-row gap-2">
            <Button small label="打开文件夹" onPress={() => props.onOpenFolder(props.configDir)} />
            <Button small label="重新检查" onPress={() => props.onRecheck()} />
          </View>
        </Step>
      </View>
    </Popover>
  );
}
