# <img src="console/resources/icon.png" width="36" height="36" align="top" alt="Colab-yoga" /> Colab-yoga

[简体中文](README.md) | English

[![CI](https://github.com/incredible404-rgb/Colab-yoga/actions/workflows/ci.yml/badge.svg)](https://github.com/incredible404-rgb/Colab-yoga/actions/workflows/ci.yml) 
> **This is the nsh trial, not a replacement for the release.** For everyday use take the [release](https://github.com/incredible404-rgb/Colab-yoga/releases/latest), whose interface is Go + [MyGo](https://github.com/egoist/mygo), on `main`. This branch rewrites the interface with [nsh](https://nsh.dev) (Native Shell, TypeScript) and has the features of release 1.0.0. Its versions end in `-nsh.<n>` and are marked as pre-releases. Both use the same settings and state files: keep them in different folders, and do not run them at the same time.

Colab-yoga is a small personal project for managing the GPU you rent on Google Colab. It sits in the system tray and puts the whole job in one window: rent a machine, load a large language model, watch the balance, and release the machine when you are done. It runs on Windows and on Macs with Apple silicon.

Once a model is running, you reach it from this computer at one address that never changes: `http://127.0.0.1:3427`. Open it in a browser to chat, or enter it in Claude Code, Codex, OpenCode or another AI coding tool (an "agent" below) so that it uses the model you rent. The address stays the same when the machine or the model changes, so you set it up once.

The interface is in Chinese only for now. This page gives the labels you need.

![One session, from waking a GPU to a loaded model](docs/motion.gif)

| Dark | Light |
|---|---|
| ![Dark dashboard](docs/dashboard-dark.png) | ![Light dashboard](docs/dashboard-light.png) |

## What it costs

You rent the GPU from Google, with paid Colab compute units. They come with Colab Pro, Pro+ and the Google AI plans that include Colab, or you can [buy them separately](https://colab.research.google.com/signup).

100 compute units (CU) cost about 10 US dollars. The default GPU, a G4 with 96 GB of memory, uses about 12 CU an hour, so roughly 1.2 dollars. These are prices from December 2026; Colab's page has the current ones.

**Billing starts when you get the machine and ends when it is released, whether or not you are chatting.** That is why Colab-yoga releases the machine after 30 idle minutes by default. You can change that.

## Getting started

1. **Download** the zip for your system from [Releases](https://github.com/incredible404-rgb/Colab-yoga/releases) (the pre-release whose version ends in `-nsh`), unpack it, and run `Colab-yoga.exe`, or open `Colab-yoga.app` on a Mac. Python is included.
2. **Sign in** with your Google account and paste back the code the web page gives you. An account that has never used Colab has to accept the terms on the [Colab site](https://colab.research.google.com/) first.
3. **Wake a GPU** with **唤醒 G4**. This rents a G4 from Google. The window shows roughly what an hour costs and how long your balance lasts. It usually takes a minute or two, and billing starts as soon as you have the machine.
4. **Load a model**: pick one on the left and click **加载**. Downloading and loading take a few minutes. You get a notification when it is ready.
5. **Chat, then release**: **打开网页对话** opens the chat page. When you are done, click **释放**. This stops **every** Colab machine on the account, including notebooks open in your browser, so check first.

If macOS refuses to open the app, run `xattr -cr Colab-yoga` once on the unpacked folder.

## What it does

**Waits for a machine.** Colab often has no G4 free. **一直抢** keeps asking in the background for up to 6 hours, even with the window closed. **Billing starts as soon as it gets one**, and you are notified.

**Tracks the money.** The bill card shows the balance, the hourly rate and what this session has cost so far, split into time spent answering, loading and idle. It also keeps a record of past sessions and why each one ended. The record stays on your computer.

**Lets you decide how long the machine stays.** Release it when idle, keep it until a set time, or keep it until you say so. If you keep it, you get regular reminders that it is still billing.

**Switches and adds models.** The package comes with a model list from [colab-gpu-llm-service](https://github.com/incredible404-rgb/colab-gpu-llm-service). For anything else, paste a Hugging Face link. It lists the available versions, says which ones fit on a G4, and recommends one.

**Says what went wrong.** If waking, loading, extending or releasing fails, the reason stays in the window. After a failed load or release, it also says whether the GPU may still be billing.

**Looks the way you like.** There are four styles: black, white, warm gray and ivory. You can also set your own background, accent color and fonts.

## Connecting an agent

Click **接入…** on the dashboard. It has ready-made settings for Claude Code, Codex, OpenCode and [Magpie](https://github.com/yetone/magpie). To fill them in by hand:

| Field | Value |
|---|---|
| OpenAI-compatible URL | `http://127.0.0.1:3427/v1` |
| Anthropic-compatible URL | `http://127.0.0.1:3427` |
| Model | `colab`, whichever model is running |
| API key | anything; it is not checked |

An agent can also manage the machine: check the balance, switch models, change the idle time. This uses MCP, a common way for AI tools to work with other software. Waking and releasing affect what you pay, so they stay off until you allow them in the window. See the [user guide](docs/guide.en.md#connecting-an-agent).

## Good to know

- Only this computer can reach the local address, and it refuses requests from other websites' pages. It checks no key, so any program on this computer can use it. If you allow agents to wake and release, those programs can rent and release machines too.
- Conversations travel to your machine through Google's own Colab connection, and Colab-yoga does not store them.
- To use it from a phone or another computer, set up [Tailscale](docs/guide.en.md#from-a-phone-or-another-computer).
- Colab takes machines back on its own, usually after about 12 hours, or up to about 24 on Pro+. Do not leave the only copy of anything important there.
- Google decides which GPUs you can get and whether one is free.
- **Keep a positive compute unit balance.** Under [Colab's rules](https://research.google.com/colaboratory/faq.html), free users may not bypass the notebook interface the way this does, and a paid account whose balance is used up falls back to the rules for free users. Using several accounts to get around limits is not allowed either. Google can restrict or close an account at any time; whether and how to use this is your decision.
- 一直抢 ("keep grabbing") sends one request at a time, at least 3 seconds after the last refusal, and slows down when Colab says it asks too often. Google does not say that asking repeatedly like this is allowed. If that worries you, do not use it.

## Prefer the command line?

The same can be done in a terminal with [colab-llm](https://github.com/incredible404-rgb/colab-gpu-llm-service), a command line tool without a window. It does not need Colab-yoga. Both share one Google sign-in and recognise each other's machines.

## More

- [User guide](docs/guide.en.md): every feature, troubleshooting, and installing from source
- [Changelog](CHANGELOG.md) (Chinese, with an English summary of 1.0)
- [Contributing](CONTRIBUTING.md) and [architecture](docs/architecture.md)

## License

Apache License 2.0. See [LICENSE](LICENSE) and [NOTICE](NOTICE).
