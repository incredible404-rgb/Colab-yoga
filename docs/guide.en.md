# User guide

[中文](guide.md) | English

New here? Start with "Getting started" in the [README](../README.en.md). This page has the details. The interface is in Chinese, so labels are given as they appear.

- [Install, update, uninstall](#install-update-uninstall)
- [A session from start to finish](#a-session-from-start-to-finish)
- [Waiting for a free GPU](#waiting-for-a-free-gpu)
- [How long the GPU stays](#how-long-the-gpu-stays)
- [Reading the bill](#reading-the-bill)
- [Managing models](#managing-models)
- [Connecting an agent](#connecting-an-agent)
- [From a phone or another computer](#from-a-phone-or-another-computer)
- [Letting the cloud model work on this computer](#letting-the-cloud-model-work-on-this-computer)
- [Troubleshooting](#troubleshooting)
- [Install from source](#install-from-source)

## Install, update, uninstall

Colab-yoga runs on Windows 10/11 (x64) and on macOS 13 or later with Apple silicon.

**Install.** Download the zip from [Releases](https://github.com/incredible404-rgb/Colab-yoga/releases) and unpack it anywhere. You can move the whole folder, but do not take `Colab-yoga.exe` or `Colab-yoga.app` out of it. It creates no shortcuts and writes nothing to the registry.

**Update.** It asks GitHub at most once a day whether there is a new version and shows a line at the bottom left if there is. The line opens the download page; downloading and replacing are up to you. Release the machine, quit the old version from the tray, then unpack the new zip over it. Your settings are kept. To turn the check off, add `"updateCheck": "off"` to `settings.json`.

**Uninstall.** Click **释放** first and make sure no machine is billing. Then quit from the tray and delete the unpacked folder. To remove the settings too, delete:

- Windows: `%LOCALAPPDATA%\Colab-yoga`
- macOS: `~/Library/Application Support/Colab-yoga`

The Google sign-in is kept in Windows Credential Manager or the macOS keychain and shared with colab-gpu-llm-service. You can sign out from the account menu at the bottom left.

## A session from start to finish

The buttons at the top follow the order of use: wake (唤醒), load a model (加载模型), open the chat (打开网页对话), extend (续时), release (释放). The next step stands out. Buttons you cannot use yet are gray and say why when you point at them.

- **Wake** rents a G4. The arrow beside it offers other GPUs. Progress shows in the **当前模型** (current model) card, and a failure stops at the step that went wrong.
- **Load a model**: the first click opens the list with the model you used last selected, and a second click on the same button loads it. While it loads, you see how long it took last time, and you are told when it runs well over that.
- **Extend** restarts the idle countdown. If the machine is kept until a time, the button becomes **续 1 小时** (one more hour). If it is kept until you release it, there is nothing to extend and the button is gray.
- **Release** ends billing. It stops every Colab machine on the account, so it asks first.

Closing the window only hides it in the tray; the machine keeps running. The tray menu shows whether you are being billed and how long until release, and lets you change the idle time. If a wake or a load finishes while you are away from the window, you get a system notification.

To save a step, choose **加载上次的模型** (load the last model) under **连接 → 服务就绪后**. The download then starts as soon as you get a machine. Models that need authorization to download still have to be loaded by hand.

## Waiting for a free GPU

When Colab has nothing free, click **一直抢**. It keeps asking for up to 6 hours, also while the window is closed or the app restarts. **Billing starts the moment it gets a machine**, and you are notified.

**停止抢** stops it, once the last request has returned. If that request happens to get a machine, it tries to give the machine back.

## How long the GPU stays

Choose under **连接 → 留多久**:

- **闲置就释放** (release when idle): after 15, 30 or 60 minutes without a conversation. The default is 30. Conversations from the web page, agents and MCP all count as use. You are notified 5 minutes before release.
- **留到几点** (keep until a time): released at that time, with reminders 30 and 10 minutes before. **This computer does the releasing, so it must be awake and online then, or billing goes on.**
- **一直留着** (keep): ends only when you release it or Colab takes it back.

The choice is for the current machine. The next one goes back to release when idle, with the idle time you chose last, or 30 minutes if you never chose one. If you choose while you have no machine, the choice applies to the next one.

A machine you keep puts an orange dot on the tray icon. You are reminded when it has cost the amount you set (150 CU by default, about 15 dollars) and after 1 hour without use.

Whichever you choose, there are also reminders at 11 and 23 hours, and after 10 minutes without contact. A reminder never releases the machine.

A separate background program watches the machine, so it goes on when you quit Colab-yoga. On Windows, a scheduled task named `Colab-yoga keeper` checks every 5 minutes that this program is still there, and is removed once no machine is left.

## Reading the bill

- **扣费速率** (rate): Colab's listed price at first. After three charges, about 20 minutes in, it is worked out from how the balance really falls.
- **本次已花** (spent): what has left your balance. Colab charges about every 5 minutes; what is still to come is marked **待结算**.
- **推理, 准备和加载, 闲置** (answering, getting ready and loading, idle): appears after 5 minutes. It looks every 5 seconds at what the machine is doing and divides the cost by time. Colab charges the same for all three.
- **≥**: part of the session was not seen, or the last charge has not arrived. The real figure may be higher.
- **往次** (past sessions): the last 10 and the past 7 days, kept only on this computer.
- **最先到期** (expires first): Colab reports only the total balance. These dates are worked out from the day units arrive, using the 90 days Colab states and assuming the oldest are used first. Colab has the final word. For units you had before installing Colab-yoga, enter the arrival date under **每一批**.

## Managing models

Click **管理** beside the model list.

**Add**: paste a link from Hugging Face, a site many models are downloaded from. It lists every version, says whether each fits on a G4 and how much text it can take in at once, and recommends one. For a link to a model's original files, it lists versions others have converted and that can be used directly (GGUF format). This only adds the model to the list; it is downloaded when you load it. A running machine gets the new list too.

**Remove**: takes the model off the list. Unload it first if it is running. Paste the link again to bring back one you added; models that came with the package can be restored from **已移除** at the bottom of the window.

**Organize**: versions of the same original model share a card, which folds when you click its title. Star a model to pin it, drag to reorder, or right-click to hide it. Hidden ones can be brought back at the bottom of the list.

Models you add are kept in `models/` in the settings folder and survive updates. If you have your own clone of colab-gpu-llm-service, the list it exports is used and never overwritten.

## Connecting an agent

Click **接入…** on the dashboard.

### Using the cloud model

Claude Code, Codex and Magpie appear only if they are installed on this computer. Load a model first, then copy the start command.

- **Claude Code, Codex**: copy the start command into a terminal. It applies to that terminal window only and changes none of your settings.
- **OpenCode**: copy the config and merge it into `opencode.json`.
- **[Magpie](https://github.com/yetone/magpie)**: **添加** installs the bundled plugin, and Magpie then sees only the model that is loaded. After switching models, refresh with **拉取模型列表** (Fetch models) in Magpie. For the command line, see the [plugin's page](../plugins/magpie-colab-yoga/README.md).
- **Anything else**: the OpenAI-compatible URL is `http://127.0.0.1:3427/v1` (Chat Completions and Responses), the Anthropic-compatible one is `http://127.0.0.1:3427`. The model is `colab`, and any key will do.

### Letting an agent manage the machine

Keep Colab-yoga running in the tray. Click **添加** for Claude Code or Codex in **接入…**, or run:

```bash
claude mcp add --scope user --transport http colab-yoga http://127.0.0.1:3427/mcp
codex mcp add colab-yoga --url http://127.0.0.1:3427/mcp
opencode mcp add colab-yoga --url http://127.0.0.1:3427/mcp
```

In other clients, choose Streamable HTTP and enter `http://127.0.0.1:3427/mcp`, with no key. Restart the agent and ask it to "call only Colab-yoga's `status` and `list_models`, and tell me whether I am being billed and which models there are". Neither call rents a machine, so this also works as a test without a GPU.

A connected agent can switch models and change the idle time and the look of the window. To let it wake and release machines, turn on **允许 agent 唤醒和释放** in **接入…**. With the switch off, the other actions still work.

An agent that works from the command line without the window can use [skills/colab-yoga](../skills/colab-yoga/SKILL.md): copy the whole folder into its skills directory, such as `~/.claude/skills/`.

### Does a restart cut the conversation?

On Windows a separate program serves the local address, so a conversation continues when you restart Colab-yoga while a machine is running. On a Mac, keep the app in the menu bar. Switching models, unloading and releasing always interrupt the current conversation.

## From a phone or another computer

This needs [Tailscale](https://tailscale.com/). Set up the service as [colab-gpu-llm-service describes](https://github.com/incredible404-rgb/colab-gpu-llm-service/blob/main/references/tailscale-serve.md), clone that project, fill in the three Tailscale values in `.secrets.json`, and export the model list once. After the next wake Colab-yoga recognizes the address. You can also enter it under **连接 → 从其他设备访问**.

## Letting the cloud model work on this computer

With this on, the model in the web chat can read and write files and run commands on your computer, **with the same rights as you**. The folder you choose is only where it starts; it does not keep the model out of other folders. Turn it on only for a model you trust.

You need Node.js, [Pi](https://www.npmjs.com/package/@earendil-works/pi-coding-agent) and the Tailscale setup above. Also set `local_tailscale_ip` in `.secrets.json` to this computer's Tailscale address and export the model list again. Then choose a folder and start it under **连接 → 让云端的模型用这台电脑**. If it does not start, it says why.

**Once set up, it starts by itself with every wake and stops when all machines are released.** To turn it off for good, click **停止** in the same place.

It uses its own token, stored in `~/.config/colab-cli/local-mcp.json`, which you enter once in the web chat's MCP settings.

![When the port is taken, the reason and a retry](mcp-fallback.png)

## Troubleshooting

**A model did not load.** The card says why, and whether the previous model stopped or is still running. Try again with **重新加载**, or open the log with **查看日志**.

**A release failed, or the window lost the connection.** You may still be billed. Refresh the balance from the account menu at the bottom left, then click **再释放一次**. If that does not help, check **Manage sessions** on the Colab site. After a lost connection the app looks for the machine by itself; if it cannot find it, **重新部署** (redeploy) goes on with the same machine.

**The model is running, but the local address does not work.** The **接入** card gives the reason. If another program uses port 3427, close it, wait about 20 seconds, open **接入…** and click **重新检测** there.

**A new model is missing, or a switch failed.** While the model list is incomplete, the previous one stays and loading is paused. Export the list again, then choose the model. If the list could not be sent to the machine, the previous model keeps running.

**待同步 appears after you change how long to keep the GPU.** The machine has not received the new setting and may still go by the old one. It retries by itself; wait until the words disappear.

**Something did not change after an update.** The machine may still run the old server. Click **连接 → 重新部署后端**; a running model is not affected. The next wake uses the new version.

## Install from source

You need:

- **Windows**: [PowerShell 7](https://learn.microsoft.com/powershell/scripting/install/installing-powershell-on-windows), and [Python](https://www.python.org/downloads/windows/) 3.10 or later with pip
- **macOS**: `python3`

```bash
git clone -b nsh-architecture https://github.com/incredible404-rgb/Colab-yoga.git
cd Colab-yoga
py -3 tools/install.py       # Windows
python3 tools/install.py     # macOS
```

This runs the tests, builds the app, downloads its own Python and dependencies, and creates shortcuts. Every download is pinned to a version and checked against its hash. That includes nsh, which builds the interface: no compiler is needed. Where Colab-yoga is installed already it stops; to put the nsh edition in its place, add `--replace`.

Run it again to update. If only the interface changed, `--console-only` is much faster and does not interrupt anything in progress. For other updates, release the machine first, and do not have a wake or a wait for a GPU in progress. `--dry-run` shows what would happen, and `--root <folder>` installs somewhere else to try it out.

To work on the code or build the zip yourself, see [Contributing](../CONTRIBUTING.md).
