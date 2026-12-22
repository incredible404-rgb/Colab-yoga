package main

// Adding a model from a Hugging Face link. colab-gpu-llm-service knows what it takes to boot
// one: the bridge has it look at the link, register the version picked here and export the
// list, which shows up in the rail. The running instance keeps the copy of the list it was
// woken with, so the console also sends it the new one (syncList).

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// variant is one quantisation of a repository, and whether the G4 holds it.
type variant struct {
	ID, Quant, Why string
	SizeGB, NeedGB float64
	Fits           bool
	Context        int
}

// offer is a GGUF repository made from the original weights somebody pasted a link to.
type offer struct {
	Repo      string
	Downloads float64
}

// addModel is the dialog's state. It outlives the dialog: a link is often fetched from the
// browser with the dialog closed in between.
type addModel struct {
	open     *ui.Signal[bool]
	link     *ui.Signal[string]
	busy     string // "inspect", "add" or "remove" while the bridge works on it
	err      string
	noHelper bool // colab-gpu-llm-service is not here
	offers   []offer
	checked  string // the link that variants are of
	repo     string
	variants []variant
	best     string
	pick     string
}

func newAddModel() *addModel {
	return &addModel{open: ui.NewSignal(false), link: ui.NewSignal("")}
}

const (
	inspectTimeout = 190 * time.Second // the bridge gives up first, and says why
	pushTimeout    = 90 * time.Second
	pushRetry      = time.Minute
)

func number(m map[string]any, key string) float64 { v, _ := m[key].(float64); return v }

// objects is the list of JSON objects under key.
func objects(m map[string]any, key string) []map[string]any {
	list, _ := m[key].([]any)
	var out []map[string]any
	for _, x := range list {
		if o, ok := x.(map[string]any); ok {
			out = append(out, o)
		}
	}
	return out
}

func (a *App) inspectLink() {
	add, link := a.add, strings.TrimSpace(a.add.link.Peek())
	if link == "" || add.busy != "" {
		return
	}
	add.busy, add.err, add.noHelper = "inspect", "", false
	add.offers, add.variants, add.checked, add.pick = nil, nil, "", ""
	a.once("model", func() {
		m, err := a.bridge.RunJSON(inspectTimeout, "model_inspect", "--", link)
		a.apply(func() { a.finishInspect(link, m, err) })
	})
}

func (a *App) finishInspect(link string, m map[string]any, err error) {
	add := a.add
	add.busy, add.offers, add.variants, add.checked, add.pick = "", nil, nil, "", ""
	if a.addFailed(m, err) {
		for _, o := range objects(m, "suggestions") {
			if repo := str(o, "repo", ""); repo != "" {
				add.offers = append(add.offers, offer{repo, number(o, "downloads")})
			}
		}
		return
	}
	add.checked, add.repo, add.best = link, str(m, "repo", ""), str(m, "recommended", "")
	for _, o := range objects(m, "choices") {
		fits, _ := o["fits"].(bool)
		add.variants = append(add.variants, variant{ID: str(o, "id", ""), Quant: str(o, "quant", ""), Why: str(o, "why", ""),
			SizeGB: number(o, "size_gb"), NeedGB: number(o, "need_gb"), Fits: fits, Context: int(number(o, "context"))})
	}
	// The one to take first, then from the most exact down; what does not fit comes last.
	rank := func(v variant) int {
		switch {
		case v.ID == add.best:
			return 0
		case v.Fits:
			return 1
		}
		return 2
	}
	slices.SortStableFunc(add.variants, func(x, y variant) int {
		return cmp.Or(cmp.Compare(rank(x), rank(y)), cmp.Compare(y.SizeGB, x.SizeGB))
	})
	add.pick = add.best
	if add.best == "" {
		add.err = "这个仓库里没有一个版本放得进 G4 的 96 GB 显存。"
	}
}

// addFailed takes up why the bridge could not do it, and reports whether that is so.
func (a *App) addFailed(m map[string]any, err error) bool {
	a.add.noHelper = err == nil && str(m, "state", "") != ""
	if err != nil {
		a.add.err = "没有完成：" + shortErr(err)
		return true
	}
	if ok, _ := m["ok"].(bool); ok {
		return false
	}
	a.add.err = str(m, "error", "没有完成，再试一次。")
	return true
}

func (a *App) addPicked() {
	add := a.add
	if add.pick == "" || add.busy != "" {
		return
	}
	link, pick := add.checked, add.pick
	add.busy, add.err = "add", ""
	a.once("model", func() {
		m, err := a.bridge.RunJSON(inspectTimeout, "model_add", "--choice="+pick, "--", link)
		a.apply(func() { a.finishAdd(m, err) })
	})
}

func (a *App) finishAdd(m map[string]any, err error) {
	add := a.add
	add.busy = ""
	if a.addFailed(m, err) {
		return
	}
	add.link.Set("")
	add.checked, add.variants, add.pick = "", nil, ""
	add.open.Set(false)
	a.reloadCatalog()
	a.flash(fmt.Sprintf("已加入 %s，在左栏加载", str(m, "name", "新模型")))
	if str(m, "magpie", "") == "failed" {
		a.logf("新模型没能写进 Magpie 的模型列表，在 Magpie 里手动加上 %s", str(m, "alias", ""))
	}
}

func (a *App) removeModel(id string) {
	if a.add.busy != "" {
		return
	}
	a.add.busy, a.add.err = "remove", ""
	a.once("model", func() {
		m, err := a.bridge.RunJSON(inspectTimeout, "model_remove", "--", id)
		a.apply(func() {
			a.add.busy = ""
			if a.addFailed(m, err) {
				return
			}
			a.reloadCatalog()
			a.flash("已移除 " + str(m, "name", id))
		})
	})
}

// ─── The instance's copy of the list ─────────────────────────────────────────

// listDiffers reports whether the running instance loads from another list than this PC's. A
// server from before 0.8 does not say which it has: then what counts is a change seen here.
func (a *App) listDiffers() bool {
	if !a.connected || a.status == nil || a.waking || a.catalogSHA == "" {
		return false
	}
	if a.status.RunnersSHA == "" {
		return a.listChanged && a.sentSHA != a.catalogSHA
	}
	return a.status.RunnersSHA != a.catalogSHA
}

// listBehind reports whether to send the list unasked: each one once. Another computer's
// console sends its own to the same instance, and the two must not take turns forever; a load
// sends it again when it has to (switchTo).
func (a *App) listBehind() bool { return a.listDiffers() && a.sentSHA != a.catalogSHA }

// syncList sends the list in the background when the instance is behind, at most once a
// minute while that fails.
func (a *App) syncList() {
	if !a.listBehind() || a.now().Sub(a.pushedAt) < pushRetry {
		return
	}
	a.pushedAt = a.now()
	a.once("push", a.pushList)
}

// pushList runs off the main thread.
func (a *App) pushList() {
	var sha string
	got := make(chan struct{})
	a.apply(func() { sha = a.catalogSHA; close(got) })
	<-got
	m, err := a.bridge.RunJSON(pushTimeout, "push_runners")
	a.apply(func() { a.finishPush(sha, m, err) })
}

func (a *App) finishPush(sha string, m map[string]any, err error) {
	if ok, _ := m["ok"].(bool); err != nil || !ok {
		why := str(m, "error", "")
		if err != nil {
			why = shortErr(err)
		}
		a.logf("新的模型清单没传到 G4，一分钟后再试：%s", why)
		return
	}
	if str(m, "state", "") == "sent" {
		a.sentSHA = sha
		a.logf("已把新的模型清单传到 G4")
	}
}

// ─── The dialog ──────────────────────────────────────────────────────────────

func (a *App) addButton() ui.Element {
	return a.button("添加", button{look: is(ghost), tip: is("用 Hugging Face 链接添加模型"),
		do: func() { a.add.open.Set(true) }}, s.Padding(3, 10), s.FontSize(12)).Label("添加模型")
}

func (a *App) addDialog() {
	add := a.add
	ui.Dialog(add.open, func(panel ui.Element) {
		panel.Style(s.Width(560), s.Padding(22), s.Gap(16))
		ui.Column().Style(s.Gap(6)).Children(func() {
			title("添加模型", 22)
			words("贴一个 Hugging Face 模型的链接。这一步只登记，加载时才下载到 G4。", 13, pal.Text2, s.Pretty(true))
		})
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.TextInput(add.link).Placeholder("huggingface.co/作者/模型").OnSubmit(a.on(a.inspectLink)).
				Style(field, s.Grow(1), s.Shrink(1), s.MinWidth(0)).Label("模型链接").Focus()
			a.button(a.follow(func() string {
				if add.busy == "inspect" {
					return "检查中"
				}
				return "检查"
			}), button{look: func() look {
				if len(add.variants) > 0 && add.checked == strings.TrimSpace(add.link.Get()) {
					return outline
				}
				return ink
			}, off: func() string {
				switch {
				case add.busy != "":
					return "稍等，正在处理"
				case strings.TrimSpace(add.link.Get()) == "":
					return "先贴上链接"
				}
				return ""
			}, do: a.inspectLink})
		})
		ui.Show(a.follow(func() bool { return add.busy != "" }), func() {
			ui.Column().Style(s.Gap(8), rowMotion).Children(func() {
				band(1, s.Height(2), s.Width(s.Fill))
				words(a.follow(func() string {
					switch add.busy {
					case "add":
						return "正在登记并更新模型清单…"
					case "remove":
						return "正在移除…"
					}
					return "正在读取每个版本的大小和显存需求…"
				}), 12, pal.Text3)
			})
		})
		ui.Show(a.follow(func() bool { return add.err != "" }), a.addTrouble)
		ui.Show(a.follow(func() bool { return len(add.variants) > 0 }), a.variantList)
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			a.button("关闭", button{look: is(ghost), do: func() { add.open.Set(false) }})
			a.button("添加", button{look: is(ink), off: func() string {
				switch {
				case add.busy != "":
					return "稍等，正在处理"
				case len(add.variants) == 0:
					return "先检查一个链接"
				case add.pick == "":
					return "没有放得下的版本"
				}
				return ""
			}, do: a.addPicked}).Label("添加所选版本")
		})
		ui.Show(a.follow(func() bool { return len(a.added()) > 0 }), a.addedList)
	})
}

// addTrouble says why it did not work and, where there is one, the way on.
func (a *App) addTrouble() {
	add := a.add
	ui.Column().Style(s.Gap(8), s.Align(s.Start), rowMotion).Children(func() {
		words(a.follow(func() string { return add.err }), 13, pal.Warning, s.Pretty(true))
		ui.Show(a.follow(func() bool { return add.noHelper }), func() {
			a.button("打开项目页", button{do: func() { a.openURL(llmServicePage) }}, s.Padding(4, 12), s.FontSize(12))
		})
		ui.For(a.follow(func() []offer { return add.offers }), func(o offer) string { return o.Repo }, func(o offer) {
			ui.Row().Style(rowShape, s.Width(s.Fill), s.Background(pal.Raised.Alpha(0)), s.Hover(s.Background(pal.Raised))).
				Role(ui.RoleButton).Label("检查 " + o.Repo).
				OnClick(a.on(func() { add.link.Set(o.Repo); a.inspectLink() })).Children(func() {
				words(o.Repo, 13, pal.Text, s.FontWeight(500), s.SingleLine(true), s.Grow(1), s.Shrink(1), s.MinWidth(40)).Tooltip(o.Repo)
				words(count(o.Downloads)+"次下载", 12, pal.Text3, s.NoWrap(true))
			})
		})
	})
}

var rowShape = s.Of(s.Padding(8, 10), s.Radius(8), s.Gap(10), s.Align(s.Center), s.Cursor(s.CursorPointer), colorMotion)

func (a *App) variantList() {
	add := a.add
	ui.Column().Style(s.Gap(8), rowMotion).Children(func() {
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			words(a.follow(func() string { return add.repo }), 13, pal.Text, s.FontWeight(600), s.SingleLine(true),
				s.Grow(1), s.Shrink(1), s.MinWidth(40))
			words("按 G4 的 96 GB 显存算", 12, pal.Text3, s.NoWrap(true))
		})
		ui.ScrollView().Style(s.MaxHeight(260), s.Padding(4), s.Radius(10), s.BorderWidth(1), s.BorderColor(pal.Border), themeMotion).Children(func() {
			ui.For(a.follow(func() []variant { return add.variants }), func(v variant) string { return v.ID }, a.variantRow)
		})
	})
}

// variantRow is a version of the model: a radio row, or one that says it does not fit.
func (a *App) variantRow(v variant) {
	add := a.add
	if !v.Fits {
		ui.Row().Style(rowShape, s.Cursor(s.CursorDefault)).Children(func() {
			words(v.Quant, 13, pal.Off, s.SingleLine(true), s.Margin(0, 0, 0, 24), s.Grow(1), s.Shrink(1), s.MinWidth(40))
			words("放不下", 12, pal.Off, s.NoWrap(true))
			words(gigabytes(v.SizeGB), 12, pal.Off, digits, s.NoWrap(true))
		}).Tooltip(v.Why)
		return
	}
	on := a.follow(func() bool { return v.ID == add.pick })
	ui.Row().Style(rowShape, s.Background(pal.Raised.Alpha(0)), s.Hover(s.Background(pal.Raised.Alpha(0.55))),
		s.When(on, s.Background(pal.Raised), s.Hover(s.Background(pal.Raised)))).
		Role(ui.RoleButton).Label("选择 " + v.Quant).OnClick(a.on(func() { add.pick = v.ID })).Children(func() {
		ui.Box().Style(s.Size(14), s.Radius(7), s.BorderWidth(1.5), s.BorderColor(pal.BorderStrong),
			s.When(on, s.BorderColor(pal.Accent)), s.Justify(s.Center), s.Align(s.Center), colorMotion).Children(func() {
			ui.Show(on, func() { ui.Box().Style(s.Size(6), s.Radius(3), s.Background(pal.Accent), popIn) })
		})
		words(v.Quant, 13, pal.Text, s.FontWeight(500), s.When(on, s.FontWeight(650)), s.SingleLine(true),
			s.Grow(1), s.Shrink(1), s.MinWidth(40))
		if v.ID == add.best {
			words("推荐", 12, pal.Accent, s.NoWrap(true))
		}
		words(fmt.Sprintf("上下文 %dK", v.Context/1024), 12, pal.Text3, digits, s.NoWrap(true))
		words(gigabytes(v.SizeGB), 12, pal.Text2, digits, s.NoWrap(true))
	}).Tooltip(fmt.Sprintf("约占 %.0f GB 显存", v.NeedGB))
}

// added is the models the user added here, which can be taken off the list again.
func (a *App) added() []Model {
	return slices.DeleteFunc(slices.Clone(a.catalog), func(m Model) bool { return !m.Added })
}

func (a *App) addedList() {
	ui.Column().Style(s.Gap(4), s.Padding(14, 0, 0, 0), s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.Border), themeMotion).Children(func() {
		words("自己添加的", 12, pal.Text3)
		ui.For(a.follow(a.added), modelID, func(m Model) {
			ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Padding(2, 0)).Children(func() {
				words(m.Name, 13, pal.Text, s.SingleLine(true), s.Grow(1), s.Shrink(1), s.MinWidth(40)).Tooltip(m.Name)
				ask := ui.NewSignal(false)
				b := a.button("移除", button{look: is(ghost), off: func() string {
					switch served, _, online := a.servedModel(); {
					case online && served == m.ID, a.switching == m.ID:
						return "它正在 G4 上，先卸载或切换到别的模型"
					case a.add.busy != "":
						return "稍等，正在处理"
					}
					return ""
				}, do: func() { ask.Set(true) }}, s.Padding(3, 10), s.FontSize(12)).Label("移除 " + m.Name)
				a.confirmHere(b, ask, question{title: is("移除 " + m.Name + "？"),
					cost: is("只从清单里去掉，以后贴同一个链接可以再加回来。"), yes: is("移除"), danger: true,
					do: func() { a.removeModel(m.ID) }})
			})
		})
	})
}

func gigabytes(gb float64) string {
	if gb < 10 {
		return fmt.Sprintf("%.1f GB", gb)
	}
	return fmt.Sprintf("%.0f GB", gb)
}

// count is a large number as people say it, ready for a measure word: "3.2 万", "543 ".
func count(n float64) string {
	switch {
	case n >= 1e8:
		return fmt.Sprintf("%.1f 亿", n/1e8)
	case n >= 1e6:
		return fmt.Sprintf("%.0f 万", n/1e4)
	case n >= 1e4:
		return fmt.Sprintf("%.1f 万", n/1e4)
	}
	return fmt.Sprintf("%.0f ", n)
}
