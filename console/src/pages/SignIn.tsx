import { signal, Text, View } from "nsh";
import { useConsole } from "../context";
import { Button, Field } from "../ui/controls";
import { arrive } from "../ui/motion";
import { GPU_RATES } from "../steps";
import { ThemeButton } from "./Nav";
import { Title } from "../ui/look";

/** All the window shows until a Google account is bound. Binding is done once and then holds, so
 * it has a page of its own instead of a place in the console. */
export function SignIn() {
  const c = useConsole();
  return (
    <View class="flex-1">
      <View class="h-[60px] flex-row items-center border-b border-border bg-panel px-[22px]">
        <View class="flex-1"><Title size="title" text="Colab-yoga" class="text-foreground" /></View>
        <ThemeButton />
      </View>
      <View class="flex-1 items-center justify-center p-6">
        <If when={c.binding()} else={<Start />}><Code /></If>
      </View>
    </View>
  );
}

function Start() {
  const c = useConsole();
  return (
    <View class="w-[440px] items-start gap-3.5">
      <View style={arrive(0)}><Title size="display" text="登录 Google 账号" class="text-foreground" /></View>
      <Text class="text-lead text-foreground-2" style={arrive(1)}>用来申请 Colab 的 GPU 和查余额。只需要做一次，之后会一直保持登录。</Text>
      <Text class="text-body text-muted-foreground" style={arrive(2)}>{`跑大模型要用付费的 Colab 算力，单位是 CU，100 CU 约 10 美元。G4 每小时约 ${GPU_RATES.G4} CU，也就是约 ${(GPU_RATES.G4 / 10).toFixed(1)} 美元。还没有的话，登录后再买也行。`}</Text>
      <View class="mt-1.5" style={arrive(2)}>
        <Button kind="ink" label={c.authBusy() ? "正在打开授权页…" : "用 Google 账号登录"} off={c.authBusy() ? "正在生成授权链接" : ""} onPress={() => void c.startBinding()} />
      </View>
      <Text class="text-note text-muted-foreground" style={arrive(3)}>会在浏览器打开 Google 授权页，授权后把页面上的授权码粘贴回来。</Text>
      {/* Signing in can be passed by: the log is worth reaching most
          when the authorization itself is what fails. */}
      <View class="-ml-3" style={arrive(4)}>
        <Button small kind="ghost" label="先不登录，进入控制台" tip="不登录也能看日志、改外观；唤醒和查余额要先登录" onPress={() => c.skipSignIn.set(true)} />
      </View>
    </View>
  );
}

function Code() {
  const c = useConsole();
  const code = signal("");
  const busy = () => (c.authBusy() ? "正在处理…" : "");
  const submit = () => {
    const pasted = code();
    code.set("");
    void c.submitAuthCode(pasted);
  };
  return (
    <View class="w-[440px] gap-3.5">
      <View style={arrive(0)}><Title size="display" text="粘贴授权码" class="text-foreground" /></View>
      <Text class="text-lead text-foreground-2" style={arrive(1)}>在浏览器里完成授权，把页面上显示的授权码粘贴到这里。</Text>
      <View class="mt-1.5 flex-row items-center gap-2" style={arrive(2)}>
        <Field bare masked label="授权码" value={code()} onChange={code.set} placeholder="授权码" onSubmit={submit} />
        <Button kind="ink" label="确认" off={busy() || (code().trim() ? "" : "先粘贴授权码")} onPress={submit} />
      </View>
      <View class="flex-row gap-2" style={arrive(3)}>
        <Button label="重新打开授权页" off={busy()} onPress={() => void c.startBinding()} />
        <Button kind="ghost" label="取消" onPress={() => c.binding.set(false)} />
      </View>
    </View>
  );
}
