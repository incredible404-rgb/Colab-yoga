# <img src="console/resources/icon.png" width="36" height="36" align="top" alt="Colab-yoga" /> Colab-yoga

中文 | [English](README.en.md)

[![CI](https://github.com/incredible404-rgb/Colab-yoga/actions/workflows/ci.yml/badge.svg)](https://github.com/incredible404-rgb/Colab-yoga/actions/workflows/ci.yml) [![Listed on Awesome MyGo](https://awesomemygo.dev/badge.svg)](https://awesomemygo.dev/apps/colab-yoga)

常驻系统托盘的 Colab GPU 管理台：一键唤醒、释放 Google Colab 付费 GPU 上的大模型实例，随时查看余额和各入口是否连通，没人用时自动关停。

在 Google Colab 付费 GPU（默认 G4 · RTX PRO 6000 96 GB）上跑自己的大模型，在这台电脑上用一个固定地址访问：`http://127.0.0.1:3427`。它同时是网页对话和 OpenAI、Anthropic、Responses 三种格式的 API，换机器、换模型都不用改配置，Claude Code、Codex、OpenCode 等 agent 能直接接上。

下载、登录、唤醒，三步就能用：不需要装 Python，不需要配网络，不需要填密钥。没人用时自动释放，停止计费。

![Colab-yoga 界面与非线性动效](docs/motion.gif)

| 深色模式（默认） | 浅色模式（Oklab 平滑切换） |
|---|---|
| ![深色模式仪表盘](docs/dashboard-dark.png) | ![浅色模式仪表盘](docs/dashboard-light.png) |

模型清单随安装包自带，来自 [colab-gpu-llm-service](https://github.com/incredible404-rgb/colab-gpu-llm-service)（支持 `llama.cpp` 和 `Strata` 两种引擎）。贴一个 Hugging Face 链接就能加自己的模型。

## 从零开始

需要一个 Google 账号，和付费的 Colab 算力（Colab Pro、Pro+，或[单独购买](https://colab.research.google.com/signup)）。能申请到哪些型号，取决于你的套餐。

**费用**：Colab 按算力单位（CU）计费，100 CU 约 10 美元。G4 每小时约 10 CU，也就是约 1 美元（2026 年 12 月的价格，以 Colab 页面为准）。**从分到机器起计费，到释放为止，不管有没有在对话。**

1. **下载**：解压[免安装包](https://github.com/incredible404-rgb/Colab-yoga/releases)，运行 `Colab-yoga.exe`（Windows）或打开 `Colab-yoga.app`（macOS），用 Google 账号登录。
2. **唤醒**：点「唤醒 G4」。按钮上方会写明每小时大约多少、余额够用多久。分到机器后开始计费，一两分钟就绪。
3. **加载模型**：在左栏挑一个点「加载」，下载并装载要几分钟。好了以后点「打开网页对话」。

先试接入也行。点仪表盘的「接入…」，不必先开 GPU，按[接到 agent](#接到-agent)验证。用完点「释放」前先确认账号下的其他笔记本也可以停。默认闲置 30 分钟自动释放，可以在「连接 → 留多久」修改。

**添加别的模型**：点左栏「模型」旁的「管理」，贴一个 Hugging Face 链接。它会列出仓库里的每个版本，标出 G4 放不放得下、能用多长的上下文，并推荐一个；贴的是原版权重时，会给出别人做好的 GGUF 版本。选好后模型立刻出现在左栏，正在运行的 G4 也会收到新清单，不用重新唤醒。这一步只登记，加载时才下载。

**移除模型**：在同一个窗口里点「移除」，或在左栏的模型上点右键。只从清单里去掉，正在 G4 上的那个要先卸载。自己添加的可以再贴链接加回来；colab-gpu-llm-service 自带的留在窗口底部的「已移除」里，随时能放回。

**同一个基模的版本排在一起**：量化版、微调版按 Hugging Face 模型卡写的来源一路追到最初的模型，归进同一张卡片，不用手动分类。多版本卡片点标题可折叠收起（收起状态会记住；组内有版本正在运行或加载时仍留出一行状态）；点击星标或右键可收藏置顶整个系列或单个版本、直接上下拖动（或右键上移/下移）自定义排序，也可右键或进「管理」暂时隐藏整个系列或单个版本（不删清单，在侧栏底部「已隐藏」抽屉一键重新显示）。


## 已实现的功能

- GPU 与模型：唤醒、加载与切换模型、续时、释放，独立保活和闲置自动关停。
- 算力到期：余额按到账分批，账单卡显示最先到期的是多少、哪天到期、平均每天用多少才不浪费。Colab 不提供批次，这是按「到账起 90 天、先到期的先扣」推算的；装上之前就有的余额只知道最晚哪天到期，在「每一批」里可以补上到账日。
- 花在哪：账单卡把这次实扣的算力按推理、准备和加载、闲置三段拆开；每次释放后记下用了多少、为什么结束，「往次」里能看最近 10 次和近 7 天。记录只存在本机。
- 固定的本机地址：网页对话和 API 都在 `http://127.0.0.1:3427`，经 Colab 自己的端口代理连到云端，只有这台电脑能访问。
- 接到 agent：「接入」里给出 Claude Code、Codex 的启动命令和 OpenCode 的配置，一键加进 Magpie；还有一个 MCP 服务，让 agent 查余额、换模型、改闲置时间。唤醒和释放要你先允许。
- 状态与用量：余额、计费速率、显存、推理槽位，以及每个入口通不通。模型分清加载中、运行中和没有反应三种情况。
- 让云端的模型用这台电脑（可选）：网页对话里的模型可以读写本机文件、运行命令。唤醒时自动启动，最后一个会话结束时关闭。
- 在「外观」里选样式、底色、强调色和字体，也可以让接上 MCP 的 agent 来改。纯黑和纯白共用蓝环图标，暖灰和米白共用陶土环图标。切换样式时，托盘和 Windows 任务栏里的窗口图标同步更新。
- 原生界面：系统托盘、深浅配色、弹簧位移、按压反馈、减少动画选项。未连接时一帧不画；连接后只有读数、状态变化和加载时才画。

## 部署

两种方式，都不依赖任何别的软件的安装目录；运行时的 Python 和依赖由 Colab-yoga 自己带。支持 **Windows 10/11 x64** 与 **macOS 13+ Apple Silicon (`darwin-arm64`)**。

### 方式一：下载免安装包

1. 在 [Releases](https://github.com/incredible404-rgb/Colab-yoga/releases) 下载对应系统的免安装包：`Colab-yoga-<版本>-mygo-windows-amd64.zip` 或 `Colab-yoga-<版本>-mygo-darwin-arm64.zip`（旁边有 `.sha256`）。
2. 解压到任意位置，运行里面的 `Colab-yoga.exe`（Windows）或打开 `Colab-yoga.app`（macOS；若从浏览器下载被 Gatekeeper 拦截，在终端执行一次 `xattr -cr Colab-yoga`）。不需要另外安装 Python；整个文件夹可以整体移动，但不要把 `Colab-yoga.exe` / `Colab-yoga.app` 单独拿出去。
3. 设置和状态保存在 `%LOCALAPPDATA%\Colab-yoga`（Windows）或 `~/Library/Application Support/Colab-yoga`（macOS），不在解压目录里。免安装包不建快捷方式、不写注册表。卸载：先从托盘退出，再删掉解压出来的文件夹和上面这个配置目录。
4. 模型清单第一次打开时自动生成，写在上述配置目录的 `colab_kernel_runners.json`；自己加的模型记在同一目录的 `models/`，换新版本不会丢。如果你有自己的 colab-gpu-llm-service 克隆，就以它导出的清单为准，不会被覆盖。

**更新提示。** 管理台每天最多向 GitHub 询问一次最新发布的版本号；有新版本时，左下角账号上方会出现一行「新版本 x.y.z」，点开是该版本的发布页。它只提示，不会自己下载或替换任何文件：下载新包、解压覆盖由你来做，设置和状态不受影响。不想让它联网询问，在 `settings.json` 里加 `"updateCheck": "off"`。

### 方式二：从源码安装

- **Windows 10/11 x64**：[Go](https://go.dev/dl/) 1.27+；[PowerShell 7](https://learn.microsoft.com/powershell/scripting/install/installing-powershell-on-windows)（`pwsh`，建快捷方式和管理进程用）；[python.org](https://www.python.org/downloads/windows/) 的 Python 3.10+（带 pip，只用来跑安装脚本和 pip；管理台运行时用的 3.12 由安装脚本另外下载）。
- **macOS Apple Silicon (`arm64`)**：[Go](https://go.dev/dl/) 1.27+（或设 `GOTOOLCHAIN=auto` 自动拉取）与系统自带或 Homebrew 的 `python3`（独立 CPython 3.12.10 运行时自带 pip，由安装脚本自动下载并校验 SHA-256）。

```bash
git clone https://github.com/incredible404-rgb/Colab-yoga.git
cd Colab-yoga
# Windows:
py -3 tools/install.py
# macOS:
python3 tools/install.py
```

这一条命令会：

- 检查（语法、`go vet`、Go 测试、bridge 与 server 的单测），再构建 `Colab-yoga.exe` / `Colab-yoga.app`；
- 下载独立 CPython 3.12.10 到安装目录的 `runtime/`（Windows 为 `%LOCALAPPDATA%\Programs\Colab-yoga\runtime`，macOS 为 `~/Library/Application Support/Programs/Colab-yoga/runtime`），校验 SHA-256；已有 `runtime/` 时不重复下载（离线时用 `--embed-zip <文件>` 指向同一个压缩包）；
- 用 pip 按 [bridge/requirements.txt](bridge/requirements.txt) 把依赖装进 `site-packages/`：版本锁定、逐个 wheel 校验哈希、只装二进制包，目标固定为 CPython 3.12（`win_amd64` 或 `macosx_arm64`）；
- 放好 `bridge/`、`server/`，建快捷方式（Windows 开始菜单与桌面 `.lnk`，macOS 为 `~/Applications/Colab-yoga.app` 符号链接），并用自带的运行时做一次 bridge 自检。

重复运行即可升级。仅修改管理台界面时，加 `--console-only` 可热替换程序，保留后台服务和正在执行的任务。需要更新 Python、依赖或后端脚本时，请等抢机、部署和保活结束。若还有停止、释放等指令没交接完，安装程序会提示稍后重试。用 `--dry-run` 预览，或用 `--root <目录>` 在隔离目录试装。

### 自己打免安装包

```bash
# Windows:
py -3 tools/package.py --out <仓库之外的目录>
# macOS:
python3 tools/package.py --out <仓库之外的目录>
```

按安装同样的流程在临时目录里组好，压成 `Colab-yoga-<版本>-mygo-windows-amd64.zip` 或 `Colab-yoga-<版本>-mygo-darwin-arm64.zip`（同目录有 `.sha256`），并审计内容：不含 `colab_kernel_runners.json`、`settings.json`、`keeper.json`、token 或凭据类文件、`.pyc`、密钥特征字符串，发现就删掉 zip 并报错。

## 接到 agent

点仪表盘的「接入…」。本机使用无需 Magpie 或 Tailscale。Windows 上有独立的本机地址进程，有实例时可以重启管理台，进行中的对话会继续。macOS 或窗口代管地址时请保留托盘。**管理实例的 MCP 在两个平台都需要托盘运行。** 切换模型、卸载或释放会中断当前对话。

**用云端的模型**

| 填什么 | 值 |
|---|---|
| OpenAI 兼容地址（Chat Completions、Responses） | `http://127.0.0.1:3427/v1` |
| Anthropic 兼容地址 | `http://127.0.0.1:3427` |
| 模型名 | `colab`，不管正在跑哪个模型 |
| API Key | 随便填，这个地址只有本机能访问，不校验 |

- **Claude Code、Codex**：复制启动命令，粘贴到终端。只在那个终端窗口里有效，不改你原来的配置。
- **OpenCode**：复制配置，合并进 `opencode.json`。
- **[Magpie](https://github.com/yetone/magpie)**：装了才会出现。点「添加」一键安装并启用随包自带的原生动态插件 [plugins/magpie-colab-yoga](plugins/magpie-colab-yoga/)（`magpie plugin add ... && magpie plugin login colab-yoga 1`），由 Magpie 自己实时探测当前云端已加载的模型并读取 `colab_kernel_runners.json` 规格与引擎协议（`Strata` 原生三协议、`llama.cpp` 走 Chat + Anthropic），未加载或离线时自动暴露 0 个模型，全程不改写 `providers.json`；点「移除」撤掉。独立使用 `colab-gpu-llm-service` 或远程 Tailscale 节点也可直接装该插件并选「自定义地址」。

**让 agent 管这台机器**。在「接入…」点「重新检测」，看到「本机 MCP 已连通」就能接入，暂时不登录 Google 也能列出模型。Claude Code 和 Codex 可直接点「添加」。已有同名配置时会核对地址，地址不符或读不到配置会保留原项。也可以选下面一条命令在对应环境运行。

```bash
claude mcp add --scope user --transport http colab-yoga http://127.0.0.1:3427/mcp
codex mcp add colab-yoga --url http://127.0.0.1:3427/mcp
opencode mcp add colab-yoga --url http://127.0.0.1:3427/mcp
```

其他客户端选 Streamable HTTP，填 `http://127.0.0.1:3427/mcp`，无需密钥。重新打开客户端，让它“只调用 Colab-yoga 的 `status` 和 `list_models`，告诉我当前是否计费、有哪些模型”。这两步不会申请机器。要让它直接用模型对话，还要按上表配置模型地址。

只有你在「接入…」打开「允许 agent 唤醒和释放」，它才能通过 MCP 执行这两项。分到机器就开始计费，**释放会停止该账号下所有 Colab 实例**，包括在浏览器里开的笔记本。关闭开关后，已接入的本机程序仍能切换模型和修改闲置时间。

不开窗口、只用命令行管理的 agent，可以用技能 [skills/colab-yoga/SKILL.md](skills/colab-yoga/SKILL.md)：把整个文件夹复制到 agent 的技能目录（如 `~/.claude/skills/`）。安装包里也带着一份。

**安全**：本机地址只监听 `127.0.0.1`，拒绝其他网站的网页发来的请求。对话内容经 Google 的 Colab 代理传到你的实例，不经过第三方，Colab-yoga 不读也不记。

## 从其他设备访问（可选）

手机或另一台电脑要用，需要 [Tailscale](https://tailscale.com/)。按 [colab-gpu-llm-service 的说明](https://github.com/incredible404-rgb/colab-gpu-llm-service/blob/main/references/tailscale-serve.md)建好 Service，克隆那个项目，在 `.secrets.json` 里填三项 Tailscale 设置并导出一次清单；重新唤醒后，管理台会自动认出地址，也可以在「连接 → 从其他设备访问」里手填。

## 让云端的模型用这台电脑（可选）

打开以后，网页对话里的模型可以用 `read`、`write`、`edit`、`bash` 操作这台电脑，**权限和你自己一样**，默认文件夹只是起点。只在信得过模型时打开。

需要 Node.js、Pi，以及上面的 Tailscale。在「连接 → 让云端的模型用这台电脑」里选默认文件夹并启动；没启动成功会写明原因。它只监听 `127.0.0.1` 和你配置的 Tailscale 地址，用专门的令牌，存在 `~/.config/colab-cli/local-mcp.json`，第一次要在网页对话的 MCP 设置里填一次。

![端口冲突时显示原因并提供重试](docs/mcp-fallback.png)

## 日常使用

- 开始菜单或桌面上的「Colab-yoga」。只会运行一个实例：再次打开时，会把已在运行的窗口调出来。
- 关窗口会缩到托盘，GPU 不受影响。托盘图标的提示和右键菜单第一行都写着是否在计费、还有多久释放；菜单里可以直接改闲置 15、30 或 60 分钟释放，也可以打开网页对话、续时、释放（会先打开窗口确认）、退出。
- 第一次使用：没绑定 Google 账号时，窗口只有一个登录页。点「用 Google 账号登录」会打开浏览器，授权后把页面上的授权码粘贴回来。暂时不想登录可以点「先不登录，进入控制台」：界面和日志照常可看，唤醒和查余额要先登录。登录之后账号在左栏最下面，点开可以换号、刷新余额、退出。令牌与 colab-gpu-llm-service 共用（系统凭据库里 colab CLI 的条目：Windows 凭据管理器 / macOS 钥匙串；旧版留下的 `~/.config/colab-cli/token.json` 会自动迁入并删除），已经绑定过就不用再绑；同一个账号重新授权不会动正在运行的会话。
- 一次使用的几步都在顶栏，从左到右：「唤醒 G4」（箭头换 GPU 型号）→「加载模型」→「打开网页对话」→「续时」→「释放」。任何时候只有下一步是实心按钮，做完的步骤留在原位、变暗打勾；现在用不了的按钮是灰的，鼠标停上去会说原因。「加载模型」点第一下会展开模型列表并默认选中上次用的那个，再点一下同一个按钮就开始加载；想换别的，先在列表里点选。唤醒和装载模型的进度在仪表盘的「当前模型」卡里分阶段显示，唤醒失败会停在出错的那一步并写明原因；续时或卸载失败也会留在对应的卡片里写明原因，直到问题过去。唤醒或加载好了，如果你没在看这个窗口，会发系统通知。
- **后台申请和抢机**。唤醒、重新部署和抢机都由独立进程执行。关窗口或重启管理台后仍会继续，重新打开能看到进度。没空闲机器时点「一直抢」，最多申请 6 小时。分到机器就开始计费，程序会通知你。点「停止抢」后要等最后一次申请返回，恰好分到的机器会尝试退回。退出托盘前会问你是否继续。第一次使用 Colab 的账号请先在 [Colab 网页](https://colab.research.google.com/) 同意条款。
- **唤醒后接着加载**（「连接 → 服务就绪后」）：选「加载上次的模型」，新机器一到手就开始下载上次用的模型，不用等地址出来再点；抢机器时尤其省时间。默认是「等我选模型」。只对新分配的机器有效。需要授权才能下载的模型请手动加载：自动加载不带 Hugging Face 令牌。
- **这次花在哪、往次用量**：运行满 5 分钟后，账单卡显示推理、准备和加载、闲置各占多少，按每 5 秒看一次的状态分摊官方实扣。没有实例时，同一行换成上一次的时间、用量和结束原因，「往次」点开是最近 10 次。数字前的「≥」表示有一段没读到，或最后一笔还没结算（约 7 分钟）。
- **GPU 留多久由你定**（「连接 → 留多久」）：「闲置就释放」（15、30 或 60 分钟）、「留到几点」、「一直留着」。选择只对这一台有效，每台新机器都从「闲置 30 分钟释放」开始；还没有机器时选的，给下一台用一次。选了「一直留着」，没有模型、没人用、后端出错都不会释放它，只有你点「释放」或 Colab 自己收回（一般约 12 小时，Pro+ 最长约 24 小时）才会结束。
- **防忘**：一直留着时，托盘图标带橙点；花到你设的提醒线、1 小时没人用（之后越隔越久）、满 11 和 23 小时、心跳断了 10 分钟都会弹通知，**只提醒，不释放**。退出管理台时，如果还在计费会先问一句。
- Windows 上有一个计划任务 `Colab-yoga keeper`，每 5 分钟检查一次，保活意外退出时把它拉起来；没有实例时自动删除。
- 实例保活由独立的 keeper 进程负责，关掉或退出管理台都不影响；只用命令行 `bridge wake` 唤醒时，wake 成功后也会自己把 keeper 拉起来。服务端的完整状态和控制接口（加载、卸载、改闲置时间、释放）要带随机生成的 Bearer 令牌，由唤醒时下发并保存在 `%LOCALAPPDATA%\Colab-yoga\server_token.json`，管理台会自动携带。只有 `GET /health` 公开最小健康状态，完整 `/api/status` 和日志需要令牌。本地更新后如果仍连接着旧版后端，请用「重新部署」同步服务端；下一次唤醒会自动部署匹配版本。云端看门狗把网页、Magpie、MCP 里的对话都算作在用，闲置到设定时间（默认 30 分钟）才会释放实例；剩 5 分钟时会弹系统通知。

### 遇到问题时

- **释放设置待同步**。本机记住了新时间，云端可能仍按原设置释放。保活进程会重试。等「待同步」消失后再按新倒计时安排任务。
- **模型在线，本机却连不上**。先看仪表盘「接入」里报错的地址。如果端口 3427 被其他程序占用，腾出端口后等约 20 秒再点「重新检测」。模型上线后，本机地址还要能列出同一个模型才会显示已连通。
- **新模型没出现或切换失败**。程序会自动读取导出的清单，收在托盘也能更新。文件没写完时保留上一次的列表并暂停加载。重新导出后再选模型，清单同步失败时原模型继续运行。
- **管理台断线或释放失败**。先从左下角账号菜单刷新余额和实例数。断线期间仍可能计费。程序会自动找回地址，仍连不上时点「重新部署」复用当前实例。若提示实例已变，请刷新后再决定。释放后要等账号确认实例数为零，仍有实例时可重试，或在 Colab 的「管理会话」中核对。

## 组成

| 目录 | 运行在 | 作用 |
|---|---|---|
| `console/` | 本机 | `Colab-yoga.exe`（Windows）/ `Colab-yoga.app`（macOS）：Go + [MyGo](https://github.com/egoist/mygo) 原生界面，常驻托盘 / 菜单栏 |
| `bridge/` | 本机 | `colab_yoga_bridge.py`：Google 账号、唤醒、找回地址、释放、后台保活（keeper） |
| `server/` | Colab VM | `colab_yoga_server.py`：HTTP API、把本机地址来的请求转给模型、闲置看门狗、MCP 转发；`vm_boot.py`：唤醒时在 VM 内核里执行 |
| `models/`（只在安装里） | 本机 | colab-gpu-llm-service 里登记模型、生成启动脚本的部分，由 `tools/model_kit.json` 锁定版本 |
| `tools/` | 本机 | `install.py`：检查、构建、准备运行时与依赖、安装、快捷方式、配置迁移；`package.py`：打免安装包 |

各部分之间的约定（目录布局、API、状态字段、保活规则）见 [docs/architecture.md](docs/architecture.md)。

## 开发

源码放在哪里都行。需要 Go 1.27+（MyGo CLI 已在 `console/go.mod` 里固定版本）。

```bash
# 全部检查：AST、go vet、go test、bridge 和 server 的单测（运行时、依赖和 server 测试的 venv 第一次会自动准备）
py -3 tools/install.py --check
# 检查、构建、安装到本机，并重新打开正在运行的管理台
py -3 tools/install.py
```

装好之后，也可以直接用安装目录里的运行时跑：`runtime/python.exe -X utf8 tools/install.py`（它自己没有 pip，只在依赖已经就位时可用）。

- 测速：`python tools/bench/<console|bridge|server|install>.py --out after.json` 用假数据离线测一部分，`python tools/bench/compare.py before.json after.json` 把两次结果并排列出。
- 截图自检：`cd console && SNAP_DIR=<目录> go test -run Snapshots`，会输出深色、浅色、多种尺寸、各种状态的 PNG。
- 主页动图：`cd console && FRAMES_DIR=<目录> go test -run ReadmeFrames` 输出一次完整使用过程（唤醒、加载模型、切换配色）的逐帧 PNG，合成后就是 `docs/motion.gif`。
- 界面每个窗口只构建一次（MyGo 1.0），元素跟随信号更新。状态仍是 `App` 的普通字段：绑定里用 `a.follow(...)` 读，还随时间变的用 `a.timed(...)`；后台用 `a.onMain(...)` 读、`a.apply(...)` 改，可能改了等于没改的用 `a.applyIf(...)`；事件处理里用 `a.on(...)` 改。漏掉 `a.follow` 的绑定不会再更新，什么都没改的 `apply` 会让整个窗口白算一遍；`TestAWindowFollowsTheState` 逐个状态对照一直开着的窗口和新开的窗口来查这个，新增状态时在那里补一条。
- 动效：都在 `console/motion.go`。位移走弹簧（中途再点会顺着原速度转向），颜色和透明度走短曲线，系统开了「减少动画」时位移直接到位；卡片入场只升起、不淡入（GPU 渲染下大面积的透明度动画会逐帧闪，深色下很明显）；每秒都在变的时间原地更新、不滚动，滚动只留给余额、花费和占用；抢机器的圆环一圈是一次申请；脉冲和流光只在唤醒、释放、装载、推理时出现，没东西可变时窗口不画帧（`TestIdleWindowIsStill` 守着），硬件读数只有数字，原地更新，快满时变色（85% 起琥珀，95% 起红）。动画中间帧截图：`cd console && SNAP_DIR=<目录> go test -run MotionSnapshots`。
- 图标：`cd console && go run ./cmd/makeicon`，用 MyGo 的画笔生成 `resources/icon.png` 和 `tray.png`。
- 改了 `server/` 要重新唤醒才会生效：在「连接」页点「重新部署后端」，会复用同一台机器，:8081 上的模型和 MCP 转发都不会中断。

## 许可

Apache License 2.0，见 [LICENSE](LICENSE) 和 [NOTICE](NOTICE)。
