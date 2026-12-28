# 更新日志

每个版本的安装包在 [Releases](https://github.com/incredible404-rgb/Colab-yoga/releases)。

## 1.0.0（2026-12-28）

> 12 月 28 日当天重新发布过一次，版本号没变。更早下载的 1.0.0 不会提示更新，请重新下载，覆盖旧文件夹。重发的内容见下面的「重新发布」。

这一版之后，下载、登录、唤醒就能用上模型，不用再先配 Tailscale、导出模型清单。

### 更容易上手

- **固定的本机地址。** 网页对话和 API 都在 `http://127.0.0.1:3427`，换机器、换模型都不用改设置。以前必须先配好 Tailscale，现在只有从手机或别的电脑访问时才需要。
- **自带模型清单。** 装好就能选模型，不用再单独下载 colab-gpu-llm-service。
- **接到 agent 更省事。** 「接入…」里有 Claude Code、Codex、OpenCode 和 Magpie 的现成设置。agent 也可以通过 MCP 查余额、换模型，唤醒和释放要你先允许。
- **唤醒前写明费用。** 按钮旁边会显示每小时大约多少、余额够用多久。

### 花费看得更清楚

- 账单把这次的花费拆成推理、准备和加载、闲置三部分。
- 每次用完都会记下用了多少、为什么结束，可以回看最近 10 次。
- 托盘菜单里直接看是否在计费、还有多久释放，也能改闲置时间。
- 刚打开时先显示上次读到的余额，并写明是几点的。

### 出错和等待

- 加载、释放、续时或卸载失败，原因会一直留在窗口里，多数旁边有重试或查看日志的按钮。以前有些失败只弹一条通知，过后就找不到了。
- 加载时会写上次用了多久，明显超时也会说明。
- 唤醒或加载完成时，如果你没在看窗口，会发系统通知。
- 能分清模型是在加载、在运行，还是已经没有反应。
- 抢机器时退出或重启程序，也可以让它继续。
- 可以设置成唤醒后自动加载上次的模型，默认关闭。

### 模型

- 除了 llama.cpp，也支持用 Strata 运行的模型。
- 机器磁盘放得下时，换过的模型会留着，换回去不用重新下载。

### 界面

- 新增「外观」页，有纯黑、纯白、暖灰、米白四种样式，底色、强调色和字体也能自己改。
- 左栏的模型可以收起、用星标置顶、拖动排序，也可以隐藏不常用的。
- 仪表盘去掉了重复的说明和三条硬件曲线，只留数字，窗口在后台也更省电。
- 日志打开就停在最新一行。窗口较窄时，日志不再挡住内容。
- 过长的模型名从中间省略，结尾的版本和量化能看全。

### 修复

- 换账号后，不会再显示旧账号的余额和机器数。
- 下载中断留下的半截文件，不会再被当成下载完成。
- 重新部署中途失败，不会再连不上还在运行的服务。
- 还有机器没释放时，不会再提示已经全部释放。
- 上传失败的提示里，不会再带出 Colab 的访问令牌。

### 重新发布

- 官方 Colab 命令行工具升到 0.8.1。
- 登录、申请机器和释放改用和命令行工具 [colab-llm](https://github.com/incredible404-rgb/colab-gpu-llm-service) 同一份代码，以后官方有变动，两边一起跟上。
- 抢机器时，如果账号在别处开出了一台，不会再多租一台。
- 唤醒被拒时，会说清是没有空位、暂时不给分配，还是账号用不了这种 GPU。
- 自带的模型清单更新：Strata 升到 0.2.42，开机时不再现场编译。
- 登录页和唤醒前的提示里，G4 的费用改为每小时约 12 CU，也就是约 1.2 美元。
- README 写明了 Colab 的使用规则。

### 从旧版升级

1. 先释放机器，从托盘退出旧版。
2. 把新包解压，覆盖旧文件夹。设置会保留。
3. 如果你另外装了 colab-gpu-llm-service，也把它更新到最新，再导出一次模型清单。

### In English

Download, sign in and wake: with 1.0 you no longer set up Tailscale or export a model list first. The chat page and the API are at one fixed local address, `http://127.0.0.1:3427`, and a model list comes with the package. Agents can use the model and, with your permission, manage the machine over MCP. The bill shows what went into inference, loading and idle time, and past sessions are recorded. A failure stays in the window with its reason until it is resolved or dismissed. There are four styles, plus your own colors and fonts. To update, release the machine, quit the old version from the tray, and unpack the new zip over it.

## 0.9.0（2026-12-23）

包含没有单独发布的 0.7.0、0.8.0 和 0.8.1。

- 可以选 GPU 留多久：闲置就释放、留到几点，或一直留着。
- 贴一个 Hugging Face 链接就能添加模型，同一个原版模型的不同版本归到一起。
- 没有空闲 G4 时可以一直抢，最长 6 小时。
- 账单卡显示哪一批算力最先到期。
- 保活程序意外退出时会自动恢复。
- Google 登录信息改存到系统的凭据管理器或钥匙串。

## 0.6.0（2026-11-14）

- 有新版本时会在左下角提示。
- 模型的名字、标签和备注改从模型清单里读取。

## 0.5.3（2026-11-14）

- 开始支持 Apple 芯片的 Mac，感谢 [@kneeyard126](https://github.com/kneeyard126)。
- 读取云端的完整状态和日志需要令牌。
- 网络不稳时，不再误报成未登录。

## 0.5.2（2026-11-12）

- 修正本机工具的连接状态：确认能连通才显示绿色。
- 释放失败或没有确认时，不再误报「全部释放」。

## 0.5.1（2026-11-12）

- 压缩包解压到任何位置，都能找到 colab-gpu-llm-service 导出的模型清单。
- 没装的可选组件不再显示成错误。

## 0.5.0（2026-11-12）

- 唤醒后自动启动本机工具服务，让云端的模型能操作这台电脑。也可以手动启动，失败时会写明原因。
