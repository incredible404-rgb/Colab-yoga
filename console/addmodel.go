package main

// Managing the model list: adding one from a Hugging Face link, removing one, putting one back.
// colab-gpu-llm-service knows what it takes to boot a model: the bridge has it look at the
// link, register the version picked here and export the list, which shows up in the rail. A
// model added so is forgotten when removed; one that came with that project can be put back.
// The running instance keeps the copy of the list it was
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
	busy     string // "inspect", "add", "remove" or "restore" while the bridge works on it
	err      string
	noHelper bool // colab-gpu-llm-service is not here
	offers   []offer
	checked  string // the link that variants are of
	repo     string
	variants []variant
	best     string
	pick     string
	manages  bool   // colab-gpu-llm-service here can remove its own models and put them back
	refuses  string // why it does not, or not yet; "" before the dialog asked
	removed  []gone
}

// gone is a removed model that can be put back.
type gone struct{ ID, Name string }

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
	a.listed(m, "已加入 %s，在左栏加载")
}

// listed shows the list with the model of answer m in it, which may have been a removed one.
func (a *App) listed(m map[string]any, said string) {
	id := str(m, "slug", "")
	a.add.removed = slices.DeleteFunc(slices.Clone(a.add.removed), func(g gone) bool { return g.ID == id })
	a.reloadCatalog()
	a.flash(fmt.Sprintf(said, str(m, "name", "新模型")))
}

// openManage opens the dialog and asks what can be put back.
func (a *App) openManage() {
	a.add.open.Set(true)
	if !a.add.manages {
		a.add.refuses = "稍等，正在读取清单"
	}
	a.once("model_list", func() {
		m, err := a.bridge.RunJSON(pushTimeout, "model_list")
		a.apply(func() { a.finishList(m, err) })
	})
}

// finishList takes up the removed models. Where colab-gpu-llm-service cannot say, as an older
// one, only the models added here can be removed.
func (a *App) finishList(m map[string]any, err error) {
	ok, _ := m["ok"].(bool)
	a.add.manages, a.add.refuses = ok && err == nil, ""
	switch {
	case err != nil:
		a.add.refuses = "读不到清单：" + shortErr(err)
	case str(m, "state", "") == "outdated":
		a.add.refuses = "本机的 colab-gpu-llm-service 还不能移除它自带的模型，更新后再试"
	case !ok:
		a.add.refuses = str(m, "error", "读不到清单，关掉窗口再打开试试")
	}
	if !a.add.manages {
		return
	}
	a.add.removed = nil
	for _, o := range objects(m, "removed") {
		if id := str(o, "slug", ""); id != "" {
			a.add.removed = append(a.add.removed, gone{id, str(o, "name", id)})
		}
	}
}

// cannotRemove says why m has to stay on the list for now, or "".
func (a *App) cannotRemove(m Model) string {
	switch {
	case a.running(m), a.loadingID() == m.ID:
		return "它正在实例上，先卸载或切换到别的模型"
	case a.loadingID() == "" && a.loadingModel():
		return "正在装载模型，装好再移除"
	case !m.Added && a.add.refuses != "":
		return a.add.refuses
	case a.add.busy != "":
		return "稍等，正在处理"
	}
	return ""
}

func (a *App) removal(m Model) question {
	back := "随时可以在「管理」里放回来。"
	if m.Added {
		back = "以后贴同一个链接可以再加回来。"
	}
	return question{title: is("移除 " + m.Name + "？"), cost: is("只从清单里去掉，" + back), yes: is("移除"), danger: true,
		do: func() { a.removeModel(m) }}
}

func (a *App) removeModel(m Model) {
	if a.cannotRemove(m) != "" {
		return
	}
	a.add.busy, a.add.err = "remove", ""
	a.once("model", func() {
		out, err := a.bridge.RunJSON(inspectTimeout, "model_remove", "--", m.ID)
		a.apply(func() { a.finishRemove(m, out, err) })
	})
}

func (a *App) finishRemove(m Model, out map[string]any, err error) {
	a.add.busy = ""
	if a.addFailed(out, err) {
		if !a.add.open.Peek() { // asked for from the rail: the dialog is not there to say it
			a.flash(a.add.err)
			a.add.err, a.add.noHelper = "", false
		}
		return
	}
	if !m.Added {
		a.add.removed = append(slices.Clone(a.add.removed), gone{m.ID, m.Name})
	}
	a.reloadCatalog()
	a.flash("已移除 " + m.Name)
}

func (a *App) restoreModel(id string) {
	if a.add.busy != "" {
		return
	}
	a.add.busy, a.add.err = "restore", ""
	a.once("model", func() {
		m, err := a.bridge.RunJSON(inspectTimeout, "model_restore", "--", id)
		a.apply(func() { a.finishRestore(m, err) })
	})
}

func (a *App) finishRestore(m map[string]any, err error) {
	a.add.busy = ""
	if !a.addFailed(m, err) {
		a.listed(m, "已放回 %s")
	}
}

// ─── The instance's copy of the list ─────────────────────────────────────────

// listDiffers reports whether the running instance loads from another list than this PC's. A
// server from before 0.8 does not say which it has: then what counts is a change seen here.
func (a *App) listDiffers() bool {
	if !a.connected || a.status == nil || a.waking || a.releasing || a.catalogSHA == "" || a.catalogErr != "" {
		return false
	}
	if a.status.RunnersSHA == "" {
		return a.status.ServerVersion != "" && !newerThan("0.8.0", a.status.ServerVersion) || a.listChanged && a.sentSHA != a.catalogSHA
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
	if !a.listBehind() || a.asking || a.now().Sub(a.pushedAt) < pushRetry {
		return
	}
	a.pushList()
}

type catalogPush struct {
	sha  string
	done chan struct{}
	err  error
}

// A click during an automatic upload waits for its result. Two concurrent uploads
// could arrive in reverse order and roll the instance back to the previous list.
func (a *App) pushList() *catalogPush {
	if a.sending != nil || a.disableBackground {
		return a.sending
	}
	p := &catalogPush{sha: a.catalogSHA, done: make(chan struct{})}
	a.sending, a.pushedAt = p, a.now()
	url := a.serverURL
	go func() {
		defer close(p.done)
		m, err := a.bridge.RunJSON(pushTimeout, "push_runners")
		a.apply(func() {
			a.sending = nil
			if url != a.serverURL || p.sha != a.catalogSHA || a.catalogErr != "" {
				p.err = fmt.Errorf("实例或清单已变化，请重试")
				a.pushedAt = time.Time{}
				return
			}
			p.err = a.finishPush(p.sha, m, err)
		})
	}()
	return p
}

func (a *App) finishPush(sha string, m map[string]any, err error) error {
	if err == nil {
		switch {
		case m["ok"] != true || str(m, "state", "") != "sent":
			err = fmt.Errorf("%s", str(m, "error", "未找到可同步的实例，请重新连接"))
		case str(m, "runners_sha", sha) != sha:
			err = fmt.Errorf("上传期间模型清单发生变化，请重试")
		}
	}
	if err != nil {
		a.logf("模型清单未同步，一分钟后重试：%s", shortErr(err))
		return err
	}
	a.sentSHA, a.pushedAt = sha, time.Time{}
	a.logf("已将模型清单同步到实例")
	return nil
}

// ─── The dialog ──────────────────────────────────────────────────────────────

func (a *App) manageButton() ui.Element {
	return a.button("管理", button{look: is(ghost), tip: is("添加或移除模型"), do: a.openManage},
		s.Padding(3, 10), s.FontSize(12)).Label("管理模型")
}

// dropLink takes the dialog back from a checked link to the list.
func (a *App) dropLink() {
	add := a.add
	add.link.Set("")
	add.err, add.noHelper, add.offers = "", false, nil
	add.checked, add.variants, add.pick = "", nil, ""
}

// manageDialog has the list or, while a link is looked at, its versions: both at once would
// not fit the smallest window.
func (a *App) manageDialog() {
	add := a.add
	ui.Dialog(add.open, func(panel ui.Element) {
		panel.Style(s.Width(560), s.Padding(22), s.Gap(16))
		ui.Column().Style(s.Gap(6)).Children(func() {
			title("管理模型", 22)
			words("贴一个 Hugging Face 模型的链接来添加。", 13, pal.Text2, s.Pretty(true))
		})
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.TextInput(add.link).Placeholder("huggingface.co/作者/模型").OnSubmit(a.on(a.inspectLink)).
				Style(field, s.Grow(1), s.Shrink(1), s.MinWidth(0)).Label("模型链接").Focus()
			a.button("检查", button{look: func() look {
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
		doing := ""
		working := a.lasting(func() bool { return add.busy != "" })
		// What it does, why it failed and otherwise a hint share one place, with room for two
		// lines, so that nothing below moves under the pointer.
		ui.Column().Style(s.Gap(7), s.Margin(-8, 0, 0, 0), s.MinHeight(45)).Children(func() {
			ui.Box().Style(s.Height(2), s.Width(s.Fill)).Children(func() {
				ui.Show(working, func() { band(1, s.Height(2), s.Width(s.Fill)) })
			})
			words(a.follow(func() string {
				if add.busy != "" {
					doing = add.busy // the line outlasts a short job
				}
				if working() {
					switch doing {
					case "add":
						return "正在登记并更新模型清单…"
					case "remove":
						return "正在移除…"
					case "restore":
						return "正在放回…"
					}
					return "正在读取每个版本的大小和显存需求…"
				}
				if add.err != "" {
					return add.err
				}
				return "这一步只登记，加载时才下载到 G4。"
			}), 13, a.follow(func() s.Color {
				if add.err != "" && !working() {
					return pal.Warning
				}
				return pal.Text3
			}), s.Pretty(true), s.FixedLineHeight(18)).ContentTransition(crossfade)
		})
		ui.Show(a.follow(func() bool { return add.noHelper || len(add.offers) > 0 }), a.addTrouble)
		ui.Show(a.follow(func() bool { return len(add.variants) > 0 }), a.variantList)
		looking := a.follow(func() bool { return len(add.variants) > 0 || len(add.offers) > 0 })
		ui.Show(a.follow(func() bool { return len(add.variants) == 0 && len(add.offers) == 0 }), a.libraryList)
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Show(looking, func() {
				a.button("返回", button{look: is(ghost), off: a.working, do: a.dropLink}).Label("返回模型清单")
				a.button("添加", button{look: is(ink), off: func() string {
					switch {
					case add.busy != "":
						return a.working()
					case len(add.variants) == 0:
						return "先选一个 GGUF 版本"
					case add.pick == "":
						return "没有放得下的版本"
					}
					return ""
				}, do: a.addPicked}).Label("添加所选版本")
			}, func() { a.button("关闭", button{look: is(ghost), do: func() { add.open.Set(false) }}) })
		})
	})
}

// addTrouble is the way on from what did not work, where there is one.
func (a *App) addTrouble() {
	add := a.add
	ui.Column().Style(s.Gap(8), s.Align(s.Start), rowMotion).Children(func() {
		ui.Show(a.follow(func() bool { return add.noHelper }), func() {
			a.button("打开项目页", button{do: func() { a.openURL(llmServicePage) }}, s.Padding(4, 12), s.FontSize(12))
		})
		ui.For(a.follow(func() []offer { return add.offers }), func(o offer) string { return o.Repo }, func(o offer) {
			ui.Row().Style(rowShape, s.Width(s.Fill), s.Background(pal.Raised.Alpha(0)), s.Hover(s.Background(pal.Raised))).
				Role(ui.RoleButton).Label("检查 " + o.Repo).
				OnClick(a.on(func() { add.link.Set(o.Repo); a.inspectLink() })).Children(func() {
				// What tells two uploads of one model apart is at the end of the name.
				words(o.Repo, 13, pal.Text, s.FontWeight(500), s.SingleLine(true), s.Grow(1), s.Shrink(1), s.MinWidth(40)).TruncateMiddle().TooltipTruncated()
				words(count(o.Downloads)+"次下载", 12, pal.Text3, s.NoWrap(true))
			})
		})
	})
}

var rowShape = s.Of(s.Padding(8, 10), s.Radius(radiusRow), s.Gap(10), s.Align(s.Center), s.Cursor(s.CursorPointer), colorMotion)

func (a *App) variantList() {
	add := a.add
	ui.Column().Style(s.Gap(8), rowMotion).Children(func() {
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			words(a.follow(func() string { return add.repo }), 13, pal.Text, s.FontWeight(600), s.SingleLine(true),
				s.Grow(1), s.Shrink(1), s.MinWidth(40)).TruncateMiddle().TooltipTruncated()
			words("按 G4 的 96 GB 显存算", 12, pal.Text3, s.NoWrap(true))
		})
		ui.ScrollView().Style(s.MaxHeight(260), s.Padding(4, 14, 4, 4), s.Radius(radiusControl), s.BorderWidth(1), s.BorderColor(pal.Border), themeMotion).Children(func() {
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
			words(gigabytes(v.SizeGB), 12, pal.Off, digits(), s.NoWrap(true))
		}).Tooltip(v.Why)
		return
	}
	on := a.follow(func() bool { return v.ID == add.pick })
	ui.Row().Style(rowShape, s.Background(pal.Raised.Alpha(0)), s.Hover(s.Background(pal.Raised.Alpha(0.55))),
		s.When(on, s.Background(pal.Raised), s.Hover(s.Background(pal.Raised)))).
		Role(ui.RoleButton).Label("选择 " + v.Quant).OnClick(a.on(func() { add.pick = v.ID })).Children(func() {
		ui.Box().Style(s.Size(14), s.Radius(round), s.BorderWidth(1.5), s.BorderColor(pal.BorderStrong),
			s.When(on, s.BorderColor(pal.Accent)), s.Justify(s.Center), s.Align(s.Center), colorMotion).Children(func() {
			ui.Show(on, func() { ui.Box().Style(s.Size(6), s.Radius(round), s.Background(pal.Accent), popIn) })
		})
		words(v.Quant, 13, pal.Text, s.FontWeight(500), s.When(on, s.FontWeight(650)), s.SingleLine(true),
			s.Grow(1), s.Shrink(1), s.MinWidth(40))
		if v.ID == add.best {
			words("推荐", 12, pal.Accent, s.NoWrap(true))
		}
		words(fmt.Sprintf("上下文 %dK", v.Context/1024), 12, pal.Text3, digits(), s.NoWrap(true))
		words(gigabytes(v.SizeGB), 12, pal.Text2, digits(), s.NoWrap(true))
	}).Tooltip(fmt.Sprintf("约占 %.0f GB 显存", v.NeedGB))
}

// working says that the bridge is still at the last thing asked for, or "".
func (a *App) working() string {
	if a.add.busy != "" {
		return "稍等，正在处理"
	}
	return ""
}

// libraryList is the models as the rail groups them, each with its way off the list, and
// below them the removed ones that can be put back.
func (a *App) libraryList() {
	ui.ScrollView().Style(s.MaxHeight(300), s.Padding(4, 14, 4, 12), s.Radius(radiusControl), s.BorderWidth(1), s.BorderColor(pal.Border), themeMotion).Children(func() {
		ui.Show(a.follow(func() bool { return len(a.catalog) == 0 }), func() {
			ui.Column().Style(s.Gap(4), s.Margin(10, 0)).Children(func() {
				words("还没有模型", 14, pal.Text, s.FontWeight(600))
				words(a.follow(func() string {
					if len(a.add.removed) > 0 {
						return "在上面贴一个链接来添加，或把下面移除过的放回来。"
					}
					return "在上面贴一个 Hugging Face 链接，点「检查」就能添加。"
				}), 12, pal.Text3, s.Pretty(true))
			})
		})
		ui.For(a.follow(a.groups), groupKey, func(g modelGroup) {
			key := g.Key
			ui.Column().Style(s.Padding(4, 0)).Children(func() {
				gHidden := a.follow(func() bool { return a.groupHidden(key) })
				if len(g.Models) == 1 {
					a.libraryRow(g, g.Models[0], g.Models[0].Name, gHidden, true)
					return
				}
				ui.Row().Style(libraryLine).Children(func() {
					words(g.Name, 13, pal.Text, s.When(gHidden, s.TextColor(pal.Text3)), s.FontWeight(600),
						s.SingleLine(true), s.Grow(1), s.Shrink(1), s.MinWidth(40), colorMotion).Tooltip("基模 " + g.Models[0].Base)
					a.pinButton(
						func() bool { return a.groupPinned(key) },
						func() string {
							if a.groupPinned(key) {
								return "取消置顶 " + g.Name
							}
							return "置顶 " + g.Name
						},
						func() string {
							if a.groupPinned(key) {
								return "已置顶该系列，点击取消"
							}
							return "置顶该系列到侧栏顶部"
						},
						func() { a.toggleGroupPin(key) },
					)
					a.hideToggle(g)
				})
				ui.Column().Style(s.Padding(0, 0, 0, 12), s.BorderWidth(0, 0, 0, 1), s.BorderColor(pal.BorderStrong), themeMotion).Children(func() {
					ui.For(a.follow(func() []Model { return a.fullGroup(key).Models }), func(m Model) string { return m.ID }, func(m Model) {
						mHidden := a.follow(func() bool { return a.groupHidden(key) || a.modelHidden(m.ID) })
						a.libraryRow(g, m, versionName(g.Name, m.Name), mHidden, false)
					})
				})
			})
		})
		ui.Show(a.follow(func() bool { return len(a.add.removed) > 0 }), func() {
			ui.Column().Style(s.Padding(10, 0, 6, 0), s.Margin(6, 0, 0, 0), s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.Border), themeMotion).Children(func() {
				words("已移除", 12, pal.Text3)
				ui.For(a.follow(func() []gone { return a.add.removed }), func(g gone) string { return g.ID }, func(g gone) {
					ui.Row().Style(libraryLine).Children(func() {
						words(g.Name, 13, pal.Text3, s.SingleLine(true), s.Grow(1), s.Shrink(1), s.MinWidth(40)).Tooltip(g.Name)
						a.button("放回", button{look: is(ghost), off: a.working, do: func() { a.restoreModel(g.ID) }},
							s.Padding(3, 10), s.FontSize(12)).Label("放回 " + g.Name)
					})
				})
			})
		})
	})
}

var libraryLine = s.Of(s.Gap(10), s.Align(s.Center), s.Padding(2, 0))

func (a *App) hideToggle(g modelGroup) {
	key := g.Key
	a.button(a.follow(func() string {
		if a.groupHidden(key) {
			return "显示"
		}
		return "隐藏"
	}), button{
		look: is(ghost),
		off: func() string {
			if a.groupHidden(key) {
				return ""
			}
			return a.cannotHide(a.fullGroup(key))
		},
		tip: func() string {
			if a.groupHidden(key) {
				return "在左栏重新显示"
			}
			return "在左栏隐藏，不删配置，随时可再显示"
		},
		do: func() {
			a.setGroupHidden(key, !a.groupHidden(key))
		},
	}, s.Padding(3, 10), s.FontSize(12)).Label(a.follow(func() string {
		if a.groupHidden(key) {
			return "显示 " + g.label()
		}
		return "隐藏 " + g.label()
	}))
}

func (a *App) hideModelToggle(g modelGroup, m Model) {
	key := g.Key
	a.button(a.follow(func() string {
		if a.modelHidden(m.ID) {
			return "显示"
		}
		return "隐藏"
	}), button{
		look: is(ghost),
		off: func() string {
			if a.groupHidden(key) {
				return "整个系列已隐藏"
			}
			if a.modelHidden(m.ID) {
				return ""
			}
			return a.cannotHideModel(m)
		},
		tip: func() string {
			if a.modelHidden(m.ID) {
				return "在左栏重新显示这个版本"
			}
			return "只在左栏隐藏这个版本，不删配置"
		},
		do: func() {
			a.setModelHidden(m.ID, !a.modelHidden(m.ID))
		},
	}, s.Padding(3, 10), s.FontSize(12)).Label(a.follow(func() string {
		if a.modelHidden(m.ID) {
			return "显示 " + m.Name
		}
		return "隐藏 " + m.Name
	}))
}

func (a *App) libraryRow(g modelGroup, m Model, name string, hidden func() bool, solo bool) {
	key := g.Key
	ui.Row().Style(libraryLine).Children(func() {
		words(name, 13, pal.Text, s.When(hidden, s.TextColor(pal.Text3)), s.SingleLine(true),
			s.Grow(1), s.Shrink(1), s.MinWidth(40), colorMotion).Tooltip(m.Name)
		if m.Added {
			words("自己添加", 12, pal.Text3, s.NoWrap(true))
		}
		if m.SizeGB > 0 {
			words(gigabytes(m.SizeGB), 12, pal.Text3, digits(), s.NoWrap(true))
		}
		if solo {
			a.pinButton(
				func() bool { return a.groupPinned(key) },
				func() string {
					if a.groupPinned(key) {
						return "取消置顶 " + m.Name
					}
					return "置顶 " + m.Name
				},
				func() string {
					if a.groupPinned(key) {
						return "已置顶，点击取消"
					}
					return "置顶到侧栏顶部"
				},
				func() { a.toggleGroupPin(key) },
			)
			a.hideToggle(g)
		} else {
			a.pinButton(
				func() bool { return a.modelPinned(m.ID) },
				func() string {
					if a.modelPinned(m.ID) {
						return "取消置顶 " + m.Name
					}
					return "置顶 " + m.Name
				},
				func() string {
					if a.modelPinned(m.ID) {
						return "已置顶该版本，点击取消"
					}
					return "置顶到本系列最上方"
				},
				func() { a.toggleModelPin(m.ID) },
			)
			a.hideModelToggle(g, m)
		}
		ask := ui.NewSignal(false)
		b := a.button("移除", button{look: is(ghost), off: func() string { return a.cannotRemove(m) }, do: func() { ask.Set(true) }}, s.Padding(3, 10), s.FontSize(12)).Label("移除 " + m.Name)
		a.confirmHere(b, ask, a.removal(m))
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
