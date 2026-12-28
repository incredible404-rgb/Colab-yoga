# Contributing / 参与贡献

[English](#english) | [中文](#中文)

## English

Issues and pull requests are welcome. This is a small project with one maintainer, so a reply can take a few days.

### Before a large change

Open an issue first and say what you want to change. A new platform, a new dependency or a change to the bridge commands and the server API is easier to agree on before the code exists.

### What belongs here

Colab-yoga manages a Colab GPU runtime for any model exported to it. It knows no particular model, prompt or folder: the model list, with its display names and tags, is whatever the runners file holds. A release carries colab-gpu-llm-service's list, pinned in `tools/model_kit.json`; changes to it belong in that repository. One person's setup (their models, working folders, presets, migration paths for their own old installs) stays out of the code; settings and the runners file are where it goes. `bridge/test_generic_repo.py` fails when a known personal marker comes back.

### Set up and check

What you need is listed under [Install from source](docs/guide.en.md#install-from-source).

```bash
git clone https://github.com/incredible404-rgb/Colab-yoga.git
cd Colab-yoga
python tools/install.py --root <a temp dir> --check
```

`--check` prepares the bundled runtime in that temp dir and runs everything CI runs: syntax, `go vet`, `go test`, and the bridge and server tests. `--root` keeps it away from a real install. Drop `--check` to also build the console and lay out a full install there.

How the parts fit together is in [docs/architecture.md](docs/architecture.md). Some commands that help while working:

- `cd console && SNAP_DIR=<dir> go test -run Snapshots` writes a picture of every state, in dark and light and at several sizes; `-run MotionSnapshots` catches animations midway.
- `cd console && README_SHOTS_DIR=<dir> go test -run ReadmeShots` and `FRAMES_DIR=<dir> go test -run ReadmeFrames` make the README pictures and the frames of `docs/motion.gif`.
- `cd console && go run ./cmd/makeicon` draws the icons.
- `python tools/bench/<console|bridge|server|install>.py --out after.json` measures one part offline, and `python tools/bench/compare.py before.json after.json` compares two runs.
- `python tools/package.py --out <a dir outside the repo>` builds the portable zip and its `.sha256`, and refuses if it finds settings, tokens or keys inside.
- A change under `server/` reaches a running machine through **连接 → 重新部署后端**, without interrupting the model.

### Pull requests

- One topic per pull request, branched from `main`.
- CI runs the check on Windows. The maintainer runs it on a Mac (`tools/mac.py`), and the result shows on the commit as "mac". A pull request is merged when both pass and it is reviewed.
- Add or update tests for behavior you change. Tests must not call Google, Colab or Tailscale.
- When behavior changes, update what describes it in the same pull request: `docs/guide.md` and `docs/guide.en.md`, `CHANGELOG.md`, `docs/architecture.md`, `skills/colab-yoga/`, and both READMEs if a newcomer would notice.
- Commit subjects follow `feat: ...`, `fix: ...`, `docs: ...`, `test: ...`.
- Leave "Allow edits by maintainers" on, so small fixes can be pushed to your branch.

### Keys

`colab_kernel_runners.json`, `settings.json`, `keeper.json`, tokens and credentials never go into a commit, an issue or a log you paste. `tools/package.py` refuses to build a release that contains them.

### Security

Report vulnerabilities privately through [Security advisories](https://github.com/incredible404-rgb/Colab-yoga/security/advisories/new), not in a public issue.

### License

Contributions are licensed under Apache License 2.0, the license of this repository.

## 中文

欢迎提 issue 和 pull request。项目只有一位维护者，回复可能要几天。

### 改动较大时

先开 issue 说明想改什么。新增平台、新增依赖、改 bridge 命令或 server API，这类事先商量好再写代码更省事。

### 什么该进这个仓库

Colab-yoga 管理一台 Colab 上的 GPU，不针对任何具体的模型、提示词或文件夹：模型列表连同显示名和标签，都来自 runners 文件。发布包里带的清单来自 colab-gpu-llm-service，版本锁在 `tools/model_kit.json`；要改模型，去那个仓库改。某一个人的环境（他的模型、工作目录、预设、他自己旧安装的迁移路径）不进代码，放在设置项和 runners 文件里。已知的个人化标记再出现时，`bridge/test_generic_repo.py` 会失败。

### 环境与检查

需要先装什么，见[从源码安装](docs/guide.md#从源码安装)。

```bash
git clone https://github.com/incredible404-rgb/Colab-yoga.git
cd Colab-yoga
python tools/install.py --root <临时目录> --check
```

`--check` 会在这个临时目录里准备自带的 Python，并运行 CI 会跑的全部检查：语法、`go vet`、`go test`、bridge 与 server 测试。加上 `--root` 就不会碰到你正在用的安装。去掉 `--check` 会继续编译程序，并在那个目录里装出一份完整的。

各部分怎么配合，见 [docs/architecture.md](docs/architecture.md)（英文）。开发时常用的命令：

- `cd console && SNAP_DIR=<目录> go test -run Snapshots`：给每种状态各出一张图，包括深浅色和几种窗口大小。换成 `-run MotionSnapshots` 可以截到动画中途。
- `cd console && README_SHOTS_DIR=<目录> go test -run ReadmeShots`，以及 `FRAMES_DIR=<目录> go test -run ReadmeFrames`：生成 README 的截图，和 `docs/motion.gif` 的每一帧。
- `cd console && go run ./cmd/makeicon`：重画图标。
- `python tools/bench/<console|bridge|server|install>.py --out after.json`：离线测某一部分的速度，再用 `python tools/bench/compare.py before.json after.json` 对比两次结果。
- `python tools/package.py --out <仓库之外的目录>`：打出压缩包和 `.sha256`，发现里面有设置、令牌或密钥就拒绝。
- 改了 `server/`，在「连接 → 重新部署后端」更新到正在运行的机器，不会打断模型。

### Pull request

- 一个 PR 只做一件事，从 `main` 拉分支。
- CI 在 Windows 上跑检查。Mac 上的由维护者用 `tools/mac.py` 来跑，结果会以「mac」显示在提交上。两边都通过并审过之后合并。
- 行为有变时补上或更新测试。测试不得访问 Google、Colab 或 Tailscale。
- 行为有变时，在同一个 PR 里更新相关说明：`docs/guide.md` 和 `docs/guide.en.md`、`CHANGELOG.md`、`docs/architecture.md`、`skills/colab-yoga/`。新用户会注意到的，也改两份 README。
- 提交标题用 `feat: ...`、`fix: ...`、`docs: ...`、`test: ...`。
- 保持勾选 “Allow edits by maintainers”，方便维护者直接往你的分支补小修改。

### 密钥

`colab_kernel_runners.json`、`settings.json`、`keeper.json`、令牌和凭据不能出现在提交、issue 或粘贴的日志里。`tools/package.py` 发现包里有这些会拒绝出包。

### 安全问题

请通过 [Security advisories](https://github.com/incredible404-rgb/Colab-yoga/security/advisories/new) 私下报告，不要开公开 issue。

### 许可

贡献内容按本仓库的 Apache License 2.0 授权。
