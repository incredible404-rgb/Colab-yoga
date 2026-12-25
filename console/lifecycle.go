package main

import (
	"encoding/json"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The wake waits for its first report without blocking bridge output. A
// scheduled tick can share that request, but never one for a different URL.
type statusRequest struct {
	url  string
	done chan struct{}
}

// gone: the address is of a machine the account no longer has.
func (a *App) gone() bool {
	return a.acct.Known && a.acct.Active == 0 && !a.connected && !a.waking
}

func (a *App) requestStatus() <-chan struct{} {
	// Asking after a machine that is gone would start the bridge every few seconds for nothing.
	if a.serverURL == "" || a.gone() && isRuntime(a.serverURL) || a.disableBackground {
		return nil
	}
	if p := a.statusJob; p != nil && p.url == a.serverURL {
		select {
		case <-p.done:
		default:
			return p.done
		}
	}
	p := &statusRequest{a.serverURL, make(chan struct{})}
	a.statusJob = p
	go func() { defer close(p.done); a.pollStatus(p.url, p) }()
	return p.done
}

// A successful control reply contains a newer snapshot. Let waiters on the
// previous GET finish, but neither join it again nor apply its late reply.
func (a *App) applyControlStatus(st *Status) {
	a.statusJob = nil
	a.applyStatus(st)
}

type modelState string

const (
	modelOff      modelState = "off"
	modelStarting modelState = "starting"
	modelReady    modelState = "ready"
	modelStuck    modelState = "stuck"
)

// Preserve the online bit for old servers and snapshots. New state values
// are authoritative, including when a stale slots probe still reports work.
func (l *LLMServer) UnmarshalJSON(data []byte) error {
	type fields LLMServer
	var wire struct {
		fields
		State json.RawMessage `json:"state"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	*l = LLMServer(wire.fields)
	if wire.State != nil {
		var state modelState
		if json.Unmarshal(wire.State, &state) == nil {
			switch state {
			case modelOff, modelStarting, modelReady, modelStuck:
				l.State = state
				l.Online = state == modelReady
				return nil
			}
		}
		l.unknownState = true
	}
	l.State = modelOff
	if l.Online {
		l.State = modelReady
	}
	return nil
}

func (st *Status) loading() bool {
	if st.LLM != nil {
		switch st.LLM.State {
		case modelStuck:
			return false
		case modelStarting:
			return true
		}
	}
	return st.IsLoading || st.IsDownloading
}

func (a *App) modelIs(state modelState) bool {
	return a.reporting() && a.status.LLM != nil && a.status.LLM.State == state
}

// A load that started before this console did has no local request to name it.
// Until a new request is accepted, a poll may still describe the last one.
func (a *App) loadingID() string {
	if !a.asking && a.reporting() && a.status.loading() && a.status.LoadingID != "" {
		return a.status.LoadingID
	}
	return a.switching
}

func (a *App) loadOff() string {
	switch {
	case a.releasing:
		return "正在释放实例"
	case a.waking:
		return "唤醒完成后可用"
	case !a.connected || a.serverURL == "":
		return "先唤醒实例或重新连接后端"
	case a.loadingModel():
		if id := a.loadingID(); id != "" {
			return "正在装载 " + a.modelName(id) + "（" + id + "），请等它完成"
		}
		return "另一个模型正在装载"
	}
	return a.catalogErr
}

func (a *App) wakeLoadChoice() {
	ui.Column().Style(s.Gap(8)).Children(func() {
		words("服务就绪后", 12, pal.Text3)
		ui.DynamicOn(a.follow(func() string {
			if m := a.modelByID(a.lastModel); m != nil {
				return m.Name
			}
			return "还没加载过模型"
		}), func(note string) {
			a.choice("服务就绪后", []option{{name: "等我选模型"}, {name: "加载上次的模型", note: note}}, func() int {
				if a.wakeLoadLast {
					return 1
				}
				return 0
			}, func(i int) {
				if err := a.set.Set(map[string]any{"wakeLoadLast": i == 1}); err != nil {
					a.flash("保存设置失败：" + shortErr(err))
					return
				}
				a.wakeLoadLast = i == 1
			})
		})
	})
}

// The bridge checks the actual assignment too. A machine can have appeared
// after the last account poll, in which case this request must be ignored.
func (a *App) wakeArgs(gpu string, grab bool) []string {
	args := []string{"wake", "--gpu", gpu}
	if grab {
		args[0] = "grab_start"
	}
	if a.wakeLoadLast && a.catalogErr == "" && a.acct.Active == 0 && !a.connected && !a.redeploying {
		if m := a.modelByID(a.lastModel); m != nil {
			args = append(args, "--load", m.ID)
		} else if a.lastModel != "" {
			a.logf("上次的模型已不在清单里，等待选择")
		}
	}
	return args
}
