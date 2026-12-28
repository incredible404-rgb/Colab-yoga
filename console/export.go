package main

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const llmServicePage = "https://github.com/incredible404-rgb/colab-gpu-llm-service"

// noModels stands where the model list would be: while it is being made on a first start, where
// that failed, and where the user removed every model.
func (a *App) noModels() {
	ui.Column().Style(s.Gap(10), s.Margin(0, 4, 6, 4), s.Align(s.Start)).Children(func() {
		words(a.follow(a.noModelsText), 12, pal.Text3, s.Pretty(true))
		ui.Show(a.follow(func() bool { return a.listErr != "" && !a.listMaking }), func() {
			a.button("重试", button{do: func() { a.once("models", a.makeList) }}, s.Padding(4, 12), s.FontSize(12))
		})
		ui.Show(a.follow(func() bool { return a.listErr == "" && !a.listMaking }), func() {
			a.button("添加模型", button{do: a.openManage}, s.Padding(4, 12), s.FontSize(12))
		})
	})
}

func (a *App) noModelsText() string {
	switch {
	case a.listMaking:
		return "正在准备模型清单…"
	case a.listErr != "":
		return a.listErr
	}
	return "还没有模型。贴一个 Hugging Face 链接就能添加。"
}
