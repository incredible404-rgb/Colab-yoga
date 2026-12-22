package main

// With no model list the left rail says so in a line, and the steps that make one are a
// click away: what to have ready, the command to run, and where its file goes.

import (
	"fmt"
	"runtime"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const llmServicePage = "https://github.com/incredible404-rgb/colab-gpu-llm-service"

func exportCommand(goos string) string {
	python := "python"
	if goos != "windows" {
		python = "python3"
	}
	return python + " -X utf8 scripts/colab_kernel.py --all"
}

// noModels stands where the model list would be.
func (a *App) noModels() {
	open := ui.NewSignal(false)
	ui.Column().Style(s.Gap(10), s.Margin(0, 4, 6, 4), s.Align(s.Start)).Children(func() {
		words("还没有模型。点「管理」添加或放回，或从 colab-gpu-llm-service 导出一次清单。", 12, pal.Text3, s.Pretty(true))
		how := a.button("怎么导出", button{do: func() { open.Set(!open.Peek()) }}, s.Padding(4, 12), s.FontSize(12))
		ui.Popover(how, open, func(ui.Element) { a.exportSteps() })
	})
}

func (a *App) exportSteps() {
	command := exportCommand(runtime.GOOS)
	small := s.Of(s.Padding(4, 12), s.FontSize(12))
	step := func(n int, text string, rest func()) {
		ui.Row().Style(s.Gap(10), s.Align(s.Start)).Children(func() {
			ui.Box().Style(s.Size(20), s.NoShrink(true), s.Radius(10), s.Justify(s.Center), s.Align(s.Center),
				s.Background(pal.Raised), themeMotion).Children(func() {
				words(fmt.Sprint(n), 12, pal.Text2, s.FontWeight(600))
			})
			ui.Column().Style(s.Gap(8), s.Grow(1), s.Shrink(1), s.Align(s.Start)).Children(func() {
				words(text, 13, pal.Text, s.Pretty(true))
				rest()
			})
		})
	}
	ui.Column().Style(s.Width(470), s.Padding(16), s.Gap(14)).Children(func() {
		title("导出模型清单", 18)
		step(1, "准备好 colab-gpu-llm-service，按它的说明填好 .secrets.json。", func() {
			a.button("打开项目页", button{do: func() { a.openURL(llmServicePage) }}, small)
		})
		step(2, "在它的目录里运行：", func() {
			ui.Row().Style(s.Gap(8), s.Width(s.Fill), s.Align(s.Center)).Children(func() {
				ui.Box().Style(s.Grow(1), s.Shrink(1), s.MinWidth(0), s.Padding(6, 10), s.Radius(8), s.Background(pal.Raised), themeMotion).Children(func() {
					words(command, 12, pal.Text, s.Font(fontMono), s.SingleLine(true)).Tooltip(command)
				})
				a.button("复制", button{do: func() { a.copy(command, "已复制命令") }}, small)
			})
		})
		step(3, "清单会写到这个文件夹，一分钟内模型自动出现，不用重启。", func() {
			words(a.paths.ConfigDir, 12, pal.Text3, s.Font(fontMono), s.SingleLine(true)).Tooltip(a.paths.ConfigDir)
			ui.Row().Style(s.Gap(8)).Children(func() {
				a.button("打开文件夹", button{do: func() { a.openFolder(a.paths.ConfigDir) }}, small)
				a.button("重新检查", button{do: a.recheckModels}, small)
			})
		})
	})
}

// recheckModels looks for the list now rather than with the next probe, and says what it found.
func (a *App) recheckModels() {
	a.reloadCatalog()
	if n := len(a.catalog); n > 0 {
		a.flash(fmt.Sprintf("找到 %d 个模型", n))
	} else {
		a.flash("还没有找到模型清单")
	}
}
