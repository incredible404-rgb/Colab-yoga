package main

// Setting up the agents on this PC. There are two things to give one: the model, by the local
// address, and the machine, by the console's MCP server. Each is done by the agent's own
// command, never by writing in its files, and only where that agent is installed.

import (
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

// agentLink is one thing one agent can be given with its own command.
type agentLink struct {
	id, agent   string
	cli         func() string
	add, remove []string
	linked      func(home string) bool // whether the agent's settings name it already
}

func (a *App) agentLinks() []agentLink {
	mcp := a.localURL() + mcpPath
	return []agentLink{
		{id: "magpie", agent: "Magpie", cli: magpieExe,
			add: []string{"provider", "add", agentName, "url=" + a.localURL() + "/v1", "responses=" + a.localURL() + "/v1",
				"anthropic=" + a.localURL(), "key=" + localKey, "models=" + localModel, "list=off"},
			remove: []string{"provider", "rm", agentName},
			linked: func(home string) bool {
				return holds(filepath.Join(home, ".config", "magpie", "providers.json"), `"`+agentName+`"`)
			}},
		{id: "claude", agent: "Claude Code", cli: func() string { return findCLI("claude") },
			add:    []string{"mcp", "add", "--scope", "user", "--transport", "http", agentName, mcp},
			remove: []string{"mcp", "remove", "--scope", "user", agentName},
			linked: claudeKnows},
		{id: "codex", agent: "Codex", cli: func() string { return findCLI("codex") },
			add:    []string{"mcp", "add", agentName, "--url", mcp},
			remove: []string{"mcp", "remove", agentName},
			linked: func(home string) bool {
				file := filepath.Join(home, ".codex", "config.toml")
				if dir := os.Getenv("CODEX_HOME"); dir != "" {
					file = filepath.Join(dir, "config.toml")
				}
				return holds(file, "[mcp_servers."+agentName+"]")
			}},
	}
}

func holds(file, text string) bool {
	b, err := os.ReadFile(file)
	return err == nil && strings.Contains(string(b), text)
}

func claudeKnows(home string) bool {
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		home = dir
	}
	b, err := os.ReadFile(filepath.Join(home, ".claude.json"))
	var doc struct {
		MCP map[string]json.RawMessage `json:"mcpServers"`
	}
	return err == nil && json.Unmarshal(b, &doc) == nil && doc.MCP[agentName] != nil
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
	open   *ui.Signal[bool]
	looked bool
	found  []string // ids of the links whose agent is installed
	linked []string // of those, the ones set up
	busy   string   // the link being added or removed
	err    string
}

func (a *App) openAgents() {
	a.agents.err = ""
	a.agents.open.Set(true)
	a.lookForAgents()
}

func (a *App) lookForAgents() {
	links := a.agentLinks()
	a.once("agents", func() {
		found, linked := lookForLinks(links, homeDir())
		a.apply(func() { a.agents.looked, a.agents.found, a.agents.linked = true, found, linked })
	})
}

func lookForLinks(links []agentLink, home string) (found, linked []string) {
	for _, l := range links {
		if l.cli() == "" {
			continue
		}
		found = append(found, l.id)
		if l.linked(home) {
			linked = append(linked, l.id)
		}
	}
	return found, linked
}

// linkAgent adds the link to its agent, or takes it away, with the agent's own command.
func (a *App) linkAgent(l agentLink, add bool) {
	if a.agents.busy != "" {
		return
	}
	a.agents.busy, a.agents.err = l.id, ""
	args, done := l.add, "已接到 "+l.agent
	if !add {
		args, done = l.remove, "已从 "+l.agent+" 移除"
	}
	a.once("link", func() {
		err := runCLI(l.cli(), args...)
		linked := l.linked(homeDir())
		a.apply(func() {
			a.agents.busy = ""
			a.agents.linked = slices.DeleteFunc(slices.Clone(a.agents.linked), func(id string) bool { return id == l.id })
			if linked {
				a.agents.linked = append(a.agents.linked, l.id)
			}
			if linked != add {
				a.agents.err = l.agent + " 的命令没有成功"
				if err != nil {
					a.agents.err += "：" + err.Error()
				}
				a.logf("%s", a.agents.err)
				return
			}
			a.flash(done)
			a.once("access", a.accessJob())
		})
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
		a.button(label, button{do: func() { a.copy(text, said) }}, small)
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
				switch {
				case a.agents.busy == id:
					return "稍等"
				case linked():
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
				return ""
			}, tip: func() string {
				args := l.add
				if linked() {
					args = l.remove
				}
				return "运行 " + strings.ToLower(strings.Fields(l.agent)[0]) + " " + strings.Join(args, " ")
			}, do: func() { a.linkAgent(l, !linked()) }}, small)
		}
		ui.Column().Style(s.Gap(6), s.Padding(0, 22)).Children(func() {
			title("接到你的 agent", 22)
			where := "在这台电脑上用。Colab-yoga 要开着，收在托盘里也行。"
			if a.localApart.Load() {
				where = "在这台电脑上用。地址由后台进程提供，有机器在跑时，关掉或重启 Colab-yoga 也不会断。"
			}
			words(where, 13, pal.Text2, s.Pretty(true))
		})
		size := ui.Current().Size()
		ui.ScrollView().Style(s.MaxHeight(func() float32 { return min(720, size.Get().Height-240) }), s.Width(s.Fill), s.Padding(0, 22), s.Gap(20)).Children(func() {
			section("用云端的模型", "地址和模型名固定，换机器、换模型都不用改。", func() {
				ui.Show(has("claude"), func() {
					row("Claude Code", "先加载模型，再粘贴到新终端运行。那个终端里的 Claude Code 会改用 Colab 上的模型，关掉就恢复。", func() {
						copying("复制启动命令", a.modelCommand("claude", runtime.GOOS), "已复制，粘贴到终端运行")
					})
				})
				ui.Show(has("codex"), func() {
					row("Codex", "同上，只管那一个终端。", func() {
						copying("复制启动命令", a.modelCommand("codex", runtime.GOOS), "已复制，粘贴到终端运行")
					})
				})
				ui.Show(has("magpie"), func() {
					row("Magpie", "加一个供应商，之后在各个 agent 里选 "+agentName+"/"+localModel, func() { linkButton("magpie") })
				})
				row("OpenCode", "合并进 opencode.json", func() { copying("复制配置", a.openCodeConfig(), "已复制 OpenCode 配置") })
				row("其他软件", "选「OpenAI 兼容」。模型名填 "+localModel+"，Key 随便填。", func() {
					copying("复制地址", a.localURL()+"/v1", "已复制 API 地址")
					copying("复制模型名", localModel, "已复制模型名")
				})
			})
			section("让 agent 管这台机器", "查余额和状态、加载模型、改闲置时间，用的是 MCP。", func() {
				ui.Show(has("claude"), func() { row("Claude Code", "", func() { linkButton("claude") }) })
				ui.Show(has("codex"), func() { row("Codex", "", func() { linkButton("codex") }) })
				row("其他 agent", "支持 HTTP 的 MCP 客户端都能接", func() { copying("复制 MCP 地址", a.localURL()+mcpPath, "已复制 MCP 地址") })
				row("允许 agent 唤醒和释放", "唤醒后开始计费。关着时，这两件事只能由你在这里点。", func() {
					ui.Switch(a.agentMay, "").Label("允许 agent 唤醒和释放")
				})
			})
		})
		ui.Show(a.follow(func() bool { return a.agents.err != "" }), func() {
			words(a.follow(func() string { return a.agents.err }), 12, pal.Danger, s.Pretty(true), s.Margin(0, 22))
		})
		ui.Row().Style(s.Justify(s.End), s.Margin(0, 22), s.Padding(14, 0, 0, 0), s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.Border)).Children(func() {
			a.button("完成", button{look: is(ink), do: func() { a.agents.open.Set(false) }})
		})
	})
}
