# <img src="console/resources/icon.png" width="36" height="36" align="top" alt="Colab-yoga" /> Colab-yoga

中文 | [English](README.en.md)

[![CI](https://github.com/incredible404-rgb/Colab-yoga/actions/workflows/ci.yml/badge.svg)](https://github.com/incredible404-rgb/Colab-yoga/actions/workflows/ci.yml) 
> **这是 nsh 试水版，不替代正式版。** 日常使用请下载[正式版](https://github.com/incredible404-rgb/Colab-yoga/releases/latest)，它的界面用 Go + [MyGo](https://github.com/egoist/mygo) 写成，在 `main` 分支。这个分支用 [nsh](https://nsh.dev)（Native Shell，TypeScript）重写了界面，功能和正式版 1.0.0 对齐，版本号带 `-nsh`，在 Releases 里标为预发布。两个版本共用设置和状态文件，可以放在不同文件夹里，但不要同时开着。

Colab-yoga 是一个个人做的小工具，用来管理在 Google Colab 上租的 GPU。它常驻系统托盘，租机器、加载大模型、看余额、用完释放，都在一个窗口里完成。支持 Windows 和 Apple 芯片的 Mac。

模型跑起来以后，在这台电脑上始终用同一个地址访问：`http://127.0.0.1:3427`。用浏览器打开就能对话，也可以填进 Claude Code、Codex、OpenCode 这类 AI 编程工具（下文叫 agent），让它们用你租的模型。以后换机器、换模型，这个地址都不变，所以设置一次就够了。

![从唤醒 GPU 到加载模型的一次完整使用](docs/motion.gif)

| 深色 | 浅色 |
|---|---|
| ![深色仪表盘](docs/dashboard-dark.png) | ![浅色仪表盘](docs/dashboard-light.png) |

## 先看费用

GPU 是向 Google 租的，要用付费的 Colab 算力，可以来自 Colab Pro、Pro+、带 Colab 算力的 Google AI 订阅，也可以[单独购买](https://colab.research.google.com/signup)。

Colab 用「算力单位」（CU）计费，100 CU 约 10 美元。默认的 G4（96 GB 显存）每小时约 12 CU，也就是约 1.2 美元。这是 2026 年 12 月的价格，以 Colab 页面为准。

**从分到机器那一刻开始计费，到释放为止，中间有没有在对话都一样算钱。** 所以 Colab-yoga 默认在闲置 30 分钟后自动释放机器，这个时间可以改。

## 开始使用

1. **下载**：到 [Releases](https://github.com/incredible404-rgb/Colab-yoga/releases) 找版本号带 `-nsh` 的预发布，下载对应系统的压缩包，解压后运行 `Colab-yoga.exe`，Mac 上打开 `Colab-yoga.app`。Python 已经带在里面，不用另装。
2. **登录**：按窗口提示登录 Google 账号，把网页给的授权码粘贴回来。第一次用 Colab 的账号，要先去 [Colab 网页](https://colab.research.google.com/)同意一次条款。
3. **唤醒**：点「唤醒 G4」，也就是向 Google 租一台 G4。旁边会写明每小时大约多少、余额还够用多久。一般一两分钟就绪，从分到机器起开始计费。
4. **加载模型**：在左栏选一个模型，点「加载」。下载加装载要几分钟，好了会通知你，可以先去忙别的。
5. **使用和释放**：点「打开网页对话」就能聊。用完点「释放」，它会停掉这个账号下的**所有** Colab 机器，包括你在浏览器里开的笔记本，点之前先看一眼。

Mac 上如果系统拦着不让打开，在终端里对解压出来的文件夹执行一次 `xattr -cr Colab-yoga`。

## 能做什么

**租不到机器时替你等。** Colab 经常没有空闲的 G4。点「一直抢」，它会在后台反复申请，最长 6 小时，关掉窗口也继续。**抢到就开始计费**，同时会通知你。

**盯着花费。** 账单卡显示余额、每小时扣多少、这次已经花了多少，还会分开算模型在回答、在加载和闲着时各花了多少。以前每次用了多少、为什么结束，也都有记录。这些记录只存在你的电脑上。

**决定机器留多久。** 可以闲置一段时间就释放，可以留到某个时间，也可以一直留着。一直留着的时候，它会定期提醒你机器还在计费。

**换模型和加模型。** 安装包自带一份模型清单，来自 [colab-gpu-llm-service](https://github.com/incredible404-rgb/colab-gpu-llm-service)。想用别的，贴一个 Hugging Face 链接，它会列出有哪些版本、G4 放不放得下，并推荐一个。

**出错时说清楚。** 唤醒、加载、续时或释放没成功，原因会一直留在窗口里。加载或释放失败时，还会写明机器可能仍在计费。

**换成你喜欢的样子。** 有纯黑、纯白、暖灰、米白四种外观，底色、强调色和字体也能自己改。

## 接到 agent

点仪表盘上的「接入…」，里面有 Claude Code、Codex、OpenCode 和 [Magpie](https://github.com/yetone/magpie) 的现成设置，照着复制或点「添加」就行。手动填的话是这几项：

| 填什么 | 值 |
|---|---|
| OpenAI 兼容地址 | `http://127.0.0.1:3427/v1` |
| Anthropic 兼容地址 | `http://127.0.0.1:3427` |
| 模型名 | `colab`，不管正在跑哪个模型 |
| API Key | 随便填，不校验 |

agent 还可以帮你管理这台机器，比如查余额、换模型、改闲置时间。这用的是 MCP，一种让 AI 工具操作其他软件的通用接口。唤醒和释放会影响花费，要你在窗口里打开开关才允许。具体设置见[使用说明](docs/guide.md#接到-agent)。

## 使用前要知道

- 界面目前只有中文。
- 本机地址只有这台电脑能访问，也会拒绝其他网站的网页发来的请求。它不校验密钥，所以这台电脑上的程序都能用。打开「允许 agent 唤醒和释放」以后，它们也能租和释放机器。
- 对话经 Google 自己的 Colab 通道传到你租的机器，Colab-yoga 不保存对话内容。
- 手机或别的电脑要用，得另外设置 [Tailscale](docs/guide.md#从手机或别的电脑访问)。
- Colab 自己也会收回机器，一般在 12 小时左右，Pro+ 最长约 24 小时。要紧的东西别只留在云端。
- 能租到哪些型号、有没有空位，由 Google 决定。
- **账号要一直有算力余额。** [Colab 的规则](https://research.google.com/colaboratory/faq.html)里，免费用户不能绕开笔记本界面这样使用；付费余额用完后，会退回免费用户的规则。它还禁止用多个账号绕开限制。Google 可以随时限制或停用账号，用不用、怎么用由你判断。
- 「一直抢」一次只发一个申请，被拒后隔至少 3 秒再问，Colab 说太频繁就放慢。Google 没有写明允许这样反复申请，介意就不要用它。

## 喜欢用命令行？

同样的事可以在终端里做：装 [colab-llm](https://github.com/incredible404-rgb/colab-gpu-llm-service)，它是一个命令行工具，没有窗口，也不需要先装 Colab-yoga。两边共用同一份 Google 登录，也认得对方开的机器。

## 更多

- [使用说明](docs/guide.md)：每个功能怎么用，遇到问题怎么办，怎么从源码安装
- [更新日志](CHANGELOG.md)
- [参与开发](CONTRIBUTING.md)和[内部结构](docs/architecture.md)（英文）

## 许可

Apache License 2.0，见 [LICENSE](LICENSE) 和 [NOTICE](NOTICE)。
