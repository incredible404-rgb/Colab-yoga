package main

// Setting up the agents on this PC. There are two things to give one: the model, by the local
// address (or Magpie's dynamic provider plugin), and the machine, by the console's MCP server.
// Each is done by the agent's own command, never by writing in its files, and only where that
// agent is installed.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// agentName is what agents know Colab-yoga by.
const agentName = "colab-yoga"

const magpiePluginName = "magpie-colab-yoga"

// magpiePluginDir is the bundled Magpie provider plugin directory inside the install.
func (a *App) magpiePluginDir() string {
	return filepath.Join(a.paths.AppDir, "plugins", magpiePluginName)
}

// magpiePluginSpec returns the spec entry in ~/.config/magpie/plugins.json for this plugin, or "".
func magpiePluginSpec(home string) (spec string, off bool) {
	b, err := os.ReadFile(filepath.Join(home, ".config", "magpie", "plugins.json"))
	if err != nil {
		return "", false
	}
	var doc struct {
		Plugins []struct {
			Spec string `json:"spec"`
			Off  bool   `json:"off"`
		} `json:"plugins"`
	}
	if json.Unmarshal(b, &doc) != nil {
		return "", false
	}
	for _, p := range doc.Plugins {
		clean := strings.TrimRight(strings.ReplaceAll(p.Spec, `\`, "/"), "/")
		if clean == magpiePluginName || strings.HasSuffix(clean, "/"+magpiePluginName) {
			return p.Spec, p.Off
		}
	}
	return "", false
}

// magpiePluginSignedIn reports whether plugin-auth.json has an active sign-in for colab-yoga.
func magpiePluginSignedIn(home string) bool {
	b, err := os.ReadFile(filepath.Join(home, ".config", "magpie", "plugin-auth.json"))
	if err != nil {
		return false
	}
	var doc map[string]json.RawMessage
	if json.Unmarshal(b, &doc) != nil {
		return false
	}
	for k := range doc {
		if k == agentName || strings.HasPrefix(k, agentName+"#") {
			return true
		}
	}
	return false
}

// magpieLinked reports whether the bundled Colab-yoga Magpie plugin is installed, enabled, and signed in.
func magpieLinked(home string) bool {
	spec, off := magpiePluginSpec(home)
	return spec != "" && !off && magpiePluginSignedIn(home)
}

// agentLink is one thing one agent can be given with its own command.
type agentLink struct {
	id, agent string
	cli       func() string
	addSteps  [][]string
	rmSteps   [][]string
	tipAdd    string
	tipRemove string
	check     func(home, exe string) linkState
}

// The name alone is not permission to remove or replace the user's own entry.
type linkState uint8

const (
	unlinked linkState = iota
	linkedHere
	nameTaken
	cannotRead
	linkDisabled
)

func (s linkState) problem() string {
	switch s {
	case nameTaken:
		return "已有同名配置，地址或类型不同。请在该软件里核对，Colab-yoga 不会覆盖或移除它。"
	case cannotRead:
		return "读不到配置，无法确认同名项。请检查该软件的配置后重新打开接入。"
	case linkDisabled:
		return "已在该软件里停用，请在那里重新启用。"
	}
	return ""
}

func (a *App) agentLinks() []agentLink {
	mcp := a.localURL() + mcpPath
	pluginDir := a.magpiePluginDir()
	home := homeDir()
	installedSpec, _ := magpiePluginSpec(home)
	rmTarget := installedSpec
	if rmTarget == "" {
		rmTarget = pluginDir
	}
	var magpieAdd [][]string
	if installedSpec != "" && !samePath(installedSpec, pluginDir) && !fileExists(installedSpec) {
		magpieAdd = append(magpieAdd, []string{"plugin", "rm", installedSpec})
		installedSpec = ""
	}
	if installedSpec == "" {
		magpieAdd = append(magpieAdd, []string{"plugin", "add", pluginDir})
	} else {
		magpieAdd = append(magpieAdd, []string{"plugin", "on", installedSpec})
	}
	if !magpiePluginSignedIn(home) {
		magpieAdd = append(magpieAdd, []string{"plugin", "login", agentName, "1"})
	}
	magpieAdd = append(magpieAdd, []string{"provider", "refresh", agentName})
	magpieRm := [][]string{
		{"plugin", "logout", agentName},
		{"plugin", "rm", rmTarget},
	}
	return []agentLink{
		{id: "magpie", agent: "Magpie", cli: magpieExe,
			addSteps:  magpieAdd,
			rmSteps:   magpieRm,
			tipAdd:    "运行 magpie plugin add " + pluginDir + " && magpie plugin login " + agentName + " 1",
			tipRemove: "运行 magpie plugin rm " + rmTarget,
			check: func(home, _ string) linkState {
				var doc struct{ Plugins []json.RawMessage }
				if readAgentFile(filepath.Join(home, ".config", "magpie", "plugins.json"), &doc) != nil {
					return cannotRead
				}
				if magpieLinked(home) {
					return linkedHere
				}
				return unlinked // off or not signed in too: adding turns it on and signs in
			}},
		{id: "claude", agent: "Claude Code", cli: func() string { return findCLI("claude") },
			addSteps:  [][]string{{"mcp", "add", "--scope", "user", "--transport", "http", agentName, mcp}},
			rmSteps:   [][]string{{"mcp", "remove", "--scope", "user", agentName}},
			tipAdd:    "运行 claude mcp add --scope user --transport http " + agentName + " " + mcp,
			tipRemove: "运行 claude mcp remove --scope user " + agentName,
			check: func(home, _ string) linkState {
				if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
					home = dir
				}
				var doc struct {
					MCP map[string]struct{ Type, URL string } `json:"mcpServers"`
				}
				if err := readAgentFile(filepath.Join(home, ".claude.json"), &doc); err != nil {
					return cannotRead
				}
				entry, ok := doc.MCP[agentName]
				if !ok {
					return unlinked
				}
				if entry.Type != "http" || entry.URL != mcp {
					return nameTaken
				}
				return linkedHere
			}},
		{id: "codex", agent: "Codex", cli: func() string { return findCLI("codex") },
			addSteps:  [][]string{{"mcp", "add", agentName, "--url", mcp}},
			rmSteps:   [][]string{{"mcp", "remove", agentName}},
			tipAdd:    "运行 codex mcp add " + agentName + " --url " + mcp,
			tipRemove: "运行 codex mcp remove " + agentName,
			check: func(home, exe string) linkState {
				// Codex resolves quoted TOML keys, profiles and CODEX_HOME itself.
				ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, exe, "mcp", "list", "--json")
				cmd.Dir = home
				hideWindow(cmd)
				b, err := cmd.Output()
				var servers []struct {
					Name      string
					Enabled   bool
					Transport struct{ Type, URL string }
				}
				if err != nil || json.Unmarshal(b, &servers) != nil || servers == nil {
					return cannotRead
				}
				for _, entry := range servers {
					if entry.Name == agentName {
						if entry.Transport.Type != "streamable_http" || entry.Transport.URL != mcp {
							return nameTaken
						}
						if !entry.Enabled {
							return linkDisabled
						}
						return linkedHere
					}
				}
				return unlinked
			}},
	}
}

func readAgentFile(file string, doc any) error {
	b, err := os.ReadFile(file)
	if os.IsNotExist(err) {
		return nil // the agent has not made a config yet
	}
	if err != nil {
		return err
	}
	if bytes.Equal(bytes.TrimSpace(b), []byte("null")) {
		return fmt.Errorf("empty configuration")
	}
	return json.Unmarshal(b, doc)
}

// findCLI finds a command as a terminal would. An app started from the Dock or the Start menu
// may not have the PATH of one, so the places these install themselves to are looked at too.
func findCLI(name string) string {
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	home := homeDir()
	dirs := []string{filepath.Join(home, ".local", "bin"), filepath.Join(home, ".bun", "bin"), filepath.Join(home, ".npm-global", "bin")}
	exts := []string{""}
	if runtime.GOOS == "windows" {
		dirs = append(dirs, filepath.Join(os.Getenv("APPDATA"), "npm"))
		exts = []string{".exe", ".cmd"}
	} else {
		dirs = append(dirs, "/opt/homebrew/bin", "/usr/local/bin")
	}
	for _, dir := range dirs {
		for _, ext := range exts {
			if p := filepath.Join(dir, name+ext); filepath.IsAbs(p) && fileExists(p) {
				return p
			}
		}
	}
	return ""
}

// agentShelf is what was found of the agents, for the dialog.
type agentShelf struct {
	open     *ui.Signal[bool]
	looked   bool
	seen     bool // looked at least once: a new look keeps the last result till it takes long
	mcpIssue string
	found    []string // ids of the links whose agent is installed
	linked   []string // of those, the ones set up
	blocked  map[string]linkState
	busy     string // the link being added or removed
	err      string
}

func (a *App) openAgents() {
	a.agents.open.Set(true)
	a.lookForAgents()
}

func (a *App) lookForAgents() {
	links := a.agentLinks()
	issue := a.localErr
	a.agents.err = ""
	a.agents.looked = false
	a.once("agents", func() {
		if issue == "" {
			issue = checkAgentMCP(a.localURL())
		}
		found, linked, blocked := lookForLinks(links, homeDir())
		a.apply(func() {
			a.agents.mcpIssue = issue
			a.agents.seen = true
			a.agents.looked, a.agents.found, a.agents.linked, a.agents.blocked = true, found, linked, blocked
		})
	})
}

func lookForLinks(links []agentLink, home string) (found, linked []string, blocked map[string]linkState) {
	blocked = make(map[string]linkState)
	for _, l := range links {
		exe := l.cli()
		if exe == "" {
			continue
		}
		found = append(found, l.id)
		switch state := l.check(home, exe); state {
		case linkedHere:
			linked = append(linked, l.id)
		case unlinked:
		default:
			blocked[l.id] = state
		}
	}
	return found, linked, blocked
}

// linkAgent adds the link to its agent, or takes it away, with the agent's own command.
func (l agentLink) change(add bool) (linkState, error) {
	exe, home := l.cli(), homeDir()
	if exe == "" {
		return cannotRead, fmt.Errorf("找不到命令，请重新打开接入")
	}
	before := l.check(home, exe)
	if why := before.problem(); why != "" {
		return before, fmt.Errorf("%s", why)
	}
	if (before == linkedHere) == add {
		return before, nil // another window already did it
	}
	steps := l.addSteps
	if !add {
		steps = l.rmSteps
	}
	var err error
	for _, args := range steps {
		if stepErr := runCLI(exe, args...); stepErr != nil && err == nil {
			err = stepErr
		}
	}
	after := l.check(home, exe)
	if why := after.problem(); why != "" {
		return after, fmt.Errorf("%s", why)
	}
	if (after == linkedHere) != add && err == nil {
		err = fmt.Errorf("命令结束后没有读到预期配置")
	}
	return after, err
}

func (a *App) linkAgent(l agentLink, add bool) {
	if a.agents.busy != "" {
		return
	}
	a.agents.busy, a.agents.err = l.id, ""
	a.once("link", func() {
		state, err := l.change(add)
		a.apply(func() {
			a.agents.busy = ""
			a.agents.linked = slices.DeleteFunc(slices.Clone(a.agents.linked), func(id string) bool { return id == l.id })
			if a.agents.blocked == nil {
				a.agents.blocked = make(map[string]linkState)
			}
			a.agents.blocked[l.id] = state
			if state == linkedHere {
				a.agents.linked = append(a.agents.linked, l.id)
			}
			if err != nil {
				a.agents.err = l.agent + "：" + err.Error()
				a.logf("%s", a.agents.err)
				return
			}
			if add {
				a.flash("已接到 " + l.agent + "，重新打开客户端后可用")
			} else {
				a.flash("已从 " + l.agent + " 移除")
			}
			a.requestAccess()
		})
	})
}

// refreshMagpiePlugin nudges Magpie's plugin cache (`magpie provider refresh colab-yoga`) when the
// loaded model changes. It never writes providers.json or settings.json.
func (a *App) refreshMagpiePlugin() {
	if a.disableBackground {
		return
	}
	var alias string
	var known bool
	switch {
	case a.connected && a.status != nil && a.status.LLM != nil:
		if a.status.LLM.Online {
			alias = strings.TrimSpace(a.status.LLM.Alias)
			known = alias != ""
		} else {
			known = true
		}
	case a.access.Llama.OK:
		alias = strings.TrimSpace(a.access.Llama.Alias)
		known = alias != ""
	case a.acct.Known && a.acct.LoggedIn && a.acct.Active == 0 && !a.waking:
		known = true
	}
	if !known || (a.magpieRefreshed && alias == a.magpieRefreshAlias) {
		return
	}
	if !magpieLinked(homeDir()) {
		return
	}
	exe := magpieExe()
	if exe == "" {
		return
	}
	a.magpieRefreshed, a.magpieRefreshAlias = true, alias
	a.once("magpie-refresh", func() {
		_ = runCLI(exe, "provider", "refresh", agentName)
		a.once("access", a.accessJob())
	})
}

// runCLI runs an agent's command; the error is what the command said last.
func runCLI(exe string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Dir = homeDir() // some keep settings per folder
	hideWindow(cmd)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if last := strings.TrimSpace(lines[len(lines)-1]); last != "" {
		return fmt.Errorf("%.160s", last)
	}
	return err
}

// ─── Commands to start an agent on the model ─────────────────────────────────

// modelCommand starts an agent on the cloud's model for one session, in the usual shell of the
// system: nothing of its settings changes, and the next start is as before.
func (a *App) modelCommand(agent, goos string) string {
	base := a.localURL()
	switch agent {
	case "claude":
		env := [][2]string{{"ANTHROPIC_BASE_URL", base}, {"ANTHROPIC_AUTH_TOKEN", localKey}, {"ANTHROPIC_MODEL", localModel},
			{"ANTHROPIC_DEFAULT_HAIKU_MODEL", localModel}}
		var b strings.Builder
		for _, kv := range env {
			if goos == "windows" {
				fmt.Fprintf(&b, "$env:%s='%s'; ", kv[0], kv[1])
			} else {
				fmt.Fprintf(&b, "%s=%s ", kv[0], kv[1])
			}
		}
		return b.String() + "claude"
	case "codex":
		q := func(k, v string) string { return fmt.Sprintf(" -c '%s=%s'", k, v) }
		return "codex -m " + localModel + q("model_provider", localModel) + q("model_providers.colab.name", "Colab") +
			q("model_providers.colab.base_url", base+"/v1") + q("model_providers.colab.wire_api", "responses")
	}
	return ""
}

// openCodeConfig is the provider as opencode.json has it.
func (a *App) openCodeConfig() string {
	b, _ := json.MarshalIndent(map[string]any{"$schema": "https://opencode.ai/config.json", "provider": map[string]any{localModel: map[string]any{
		"npm": "@ai-sdk/openai-compatible", "name": "Colab",
		"options": map[string]any{"baseURL": a.localURL() + "/v1", "apiKey": localKey},
		"models":  map[string]any{localModel: map[string]any{"name": "Colab"}}}}}, "", "  ")
	return string(b)
}

// ─── The dialog ──────────────────────────────────────────────────────────────

func (a *App) agentsDialog() {
	small := s.Of(s.Padding(4, 12), s.FontSize(12))
	row := func(name, note string, buttons func()) {
		ui.Row().Style(s.Gap(10), s.Align(s.Center), s.Padding(7, 0), hairline, themeMotion).Children(func() {
			ui.Column().Style(s.Gap(2), s.Grow(1), s.Shrink(1), s.MinWidth(0)).Children(func() {
				words(name, 13, pal.Text, s.FontWeight(600), s.NoWrap(true))
				if note != "" {
					words(note, 12, pal.Text3, s.Pretty(true))
				}
			})
			buttons()
		})
	}
	copying := func(label, text, said string) {
		a.button(label, button{off: func() string { return a.localErr }, do: func() { a.copy(text, said) }}, small)
	}
	section := func(name, sub string, rows func()) {
		ui.Column().Children(func() {
			ui.Column().Style(s.Gap(2), s.Padding(0, 0, 10, 0)).Children(func() {
				words(name, 14, pal.Text, s.FontWeight(650))
				words(sub, 12, pal.Text3, s.Pretty(true))
			})
			rows()
		})
	}
	ui.Dialog(a.agents.open, func(panel ui.Element) {
		panel.Style(s.Width(600), s.Padding(22, 0), s.Gap(20)) // the sides are its children's: the scrollbar runs in that of the list
		links := a.agentLinks()
		has := func(id string) func() bool {
			return a.follow(func() bool { return slices.Contains(a.agents.found, id) })
		}
		// linkButton adds what is missing and takes back what is there.
		linkButton := func(id string) {
			l := links[slices.IndexFunc(links, func(l agentLink) bool { return l.id == id })]
			linked := func() bool { return slices.Contains(a.agents.linked, id) }
			a.button(a.follow(func() string {
				if a.agents.busy == id {
					return "稍等"
				}
				switch a.agents.blocked[id] {
				case nameTaken:
					return "同名占用"
				case cannotRead:
					return "无法核对"
				case linkDisabled:
					return "已停用"
				}
				if linked() {
					return "移除"
				}
				return "添加"
			}), button{look: func() look {
				if linked() {
					return ghost
				}
				return outline
			}, off: func() string {
				if a.agents.busy != "" {
					return "正在运行它的命令"
				}
				if !linked() && a.localErr != "" {
					return a.localErr
				}
				return a.agents.blocked[id].problem()
			}, tip: func() string {
				if linked() {
					return l.tipRemove
				}
				return l.tipAdd
			}, do: func() { a.linkAgent(l, !linked()) }}, small)
		}
		ui.Column().Style(s.Gap(6), s.Padding(0, 22)).Children(func() {
			title("接到你的 agent", 22)
			words(a.follow(func() string {
				if a.localApart.Load() {
					return "只在这台电脑上用。已有实例时，退出管理台后仍可对话。管理机器需要保留托盘。"
				}
				return "在这台电脑上用。Colab-yoga 要开着，收在托盘里也行。"
			}), 13, pal.Text2, s.Pretty(true))
		})
		size := ui.Current().Size()
		ui.ScrollView().Style(s.MaxHeight(a.follow(func() float32 {
			space := size.Get().Height - 260
			if a.agents.err != "" {
				space -= 40
			}
			return min(720, space)
		})), s.Width(s.Fill), s.Padding(0, 22), s.Gap(20)).Children(func() {
			section("用云端的模型", "不需要 Magpie。模型名固定为 "+localModel+"，换机器、换模型都不用改。", func() {
				words(a.follow(func() string {
					if state, why := a.routeState(a.localURL()); state != "ok" {
						return why
					}
					id, alias, _ := a.servedModel()
					if m := a.modelByID(id); m != nil {
						alias = m.Name
					}
					return "本机已连通 · " + alias
				}), 12, pal.Text2, s.Pretty(true))
				ui.Show(has("claude"), func() {
					row("Claude Code", "先加载模型，再粘贴到新终端运行。那个终端里的 Claude Code 会改用 Colab 上的模型，关掉就恢复。", func() {
						copying("复制启动命令", a.modelCommand("claude", runtime.GOOS), "已复制，粘贴到终端运行")
					})
				})
				ui.Show(has("codex"), func() {
					row("Codex", "先加载模型，再粘贴到新终端运行。只对这次启动生效。", func() {
						copying("复制启动命令", a.modelCommand("codex", runtime.GOOS), "已复制，粘贴到终端运行")
					})
				})
				ui.Show(has("magpie"), func() {
					row("Magpie", "安装原生动态插件，只暴露云端当前已加载的模型（未加载时为 0 个），不改 providers.json。", func() { linkButton("magpie") })
				})
				row("OpenCode", "合并进 opencode.json", func() { copying("复制配置", a.openCodeConfig(), "已复制 OpenCode 配置") })
				row("其他软件", "选「OpenAI 兼容」。模型名填 "+localModel+"，Key 随便填。", func() {
					copying("复制地址", a.localURL()+"/v1", "已复制 API 地址")
					copying("复制模型名", localModel, "已复制模型名")
				})
			})
			section("让 agent 管这台机器", "无需先开 GPU。添加 MCP 后重新打开客户端，让它查余额或列出模型即可验证。", func() {
				looking := a.lasting(func() bool { return !a.agents.looked })
				ui.Row().Style(s.Gap(10), s.Align(s.Center), s.Padding(6, 0)).Children(func() {
					words(a.follow(func() string {
						switch {
						case a.localErr != "":
							return a.localErr
						case looking():
							return "正在检测本机 MCP 和已安装的客户端…"
						case !a.agents.seen:
							return ""
						case a.agents.mcpIssue != "":
							return a.agents.mcpIssue
						}
						return fmt.Sprintf("本机 MCP 已连通 · %d 个工具", len(agentTools))
					}), 12, pal.Text2, s.Grow(1), s.Shrink(1), s.Pretty(true))
					a.button("重新检测", button{off: func() string {
						if !a.agents.looked || a.agents.busy != "" {
							return "检测或配置正在进行"
						}
						return ""
					}, do: func() { a.requestAccess(); a.lookForAgents() }}, small)
				})
				ui.Show(has("claude"), func() { row("Claude Code", "", func() { linkButton("claude") }) })
				ui.Show(has("codex"), func() { row("Codex", "", func() { linkButton("codex") }) })
				row("OpenCode", "在要接入的环境里运行，随后用 opencode mcp list 核对。", func() {
					copying("复制 MCP 命令", "opencode mcp add "+agentName+" --url "+a.localURL()+mcpPath, "已复制 OpenCode MCP 命令")
				})
				row("其他 agent", "选择 Streamable HTTP，无需令牌。", func() { copying("复制 MCP 地址", a.localURL()+mcpPath, "已复制 MCP 地址") })
			})
		})
		ui.Show(a.follow(func() bool { return a.agents.err != "" }), func() {
			message := a.follow(func() string { return a.agents.err })
			words(message, 12, pal.Danger, s.SingleLine(true), s.Margin(0, 22)).Tooltip(message)
		})
		ui.Row().Style(s.Align(s.Center), s.Gap(18), s.Margin(0, 22), s.Padding(14, 0, 0, 0), s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.Border)).Children(func() {
			ui.Column().Style(s.Gap(3), s.Grow(1), s.Shrink(1), s.MinWidth(0)).Children(func() {
				words("允许 agent 唤醒和释放", 13, pal.Text, s.FontWeight(600))
				words("分到机器就计费。释放会停止账号下全部实例，包括其他笔记本。", 12, pal.Text3, s.Pretty(true))
			})
			ui.Switch(a.agentMay, "").Label("允许 agent 唤醒和释放")
			a.button("完成", button{look: is(ink), do: func() { a.agents.open.Set(false) }})
		})
	})
}
