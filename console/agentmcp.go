package main

// The console as an MCP server, at /mcp of the local address: an agent sees what the machine
// costs and does, loads models, and, once the user allows it, wakes and releases. It does so
// through the console's own actions, so the window shows all of it. (The other MCP, which lets
// the model in the cloud work on this PC's files, is colab-gpu-llm-service's.)
//
// Streamable HTTP without sessions and without a stream of its own: every request is answered
// with one JSON object, which the protocol allows.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
)

const mcpPath = "/mcp"

// mcpVersions are the protocol revisions whose requests used here read the same, latest first.
var mcpVersions = []string{"2025-06-18", "2025-03-26", "2024-11-05"}

const mcpInstructions = "Colab-yoga rents one GPU on Google Colab and serves one LLM on it. A running machine is billed by the hour in " +
	"compute units (CU) until it is released. The usual order: status, wake, status with wait_seconds until the machine runs, " +
	"load_model, status until the model is ready, then use the API that status names. Release the machine when the work is done, " +
	"unless the user wants to keep it."

type agentTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
	Annotations map[string]any  `json:"annotations"`

	run func(a *App, ctx context.Context, args json.RawMessage) (any, error)
}

func toolHints(readOnly, destructive bool) map[string]any {
	return map[string]any{"readOnlyHint": readOnly, "destructiveHint": destructive, "idempotentHint": true, "openWorldHint": false}
}

var noArguments = json.RawMessage(`{"type":"object","properties":{}}`)

var agentTools = []agentTool{
	{Name: "status", Annotations: toolHints(true, false), run: (*App).agentStatusTool,
		Description: "The account's balance, the machine, the model and the API addresses. With wait_seconds, answers once the wake, load or release under way is over, or after that long.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"wait_seconds":{"type":"integer","minimum":0,"maximum":50}}}`)},
	{Name: "list_models", Annotations: toolHints(true, false), run: (*App).agentModelsTool, InputSchema: noArguments,
		Description: "The models that can be loaded: id, name, size and tags."},
	{Name: "wake", Annotations: toolHints(false, false), run: (*App).agentWakeTool,
		Description: "Rent a GPU. BILLING STARTS and goes on until release: ask the user first. Returns at once; follow it with status. Colab may have no free machine of the type.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"gpu":{"type":"string","enum":["G4","H100","A100","L4","T4"],"description":"Default: the one the user chose last. Most models here need a G4 (96 GB)."}}}`)},
	{Name: "load_model", Annotations: toolHints(false, true), run: (*App).agentLoadTool,
		Description: "Load a model on the running machine, by its id from list_models. Replaces the one that runs, which cuts its conversations. Takes minutes; follow it with status.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}`)},
	{Name: "keep", Annotations: toolHints(false, false), run: (*App).agentKeepTool,
		Description: "How many minutes without use until the machine releases itself. Also restarts the countdown.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"idle_minutes":{"type":"integer","enum":[15,30,60]}},"required":["idle_minutes"]}`)},
	{Name: "set_appearance", Annotations: toolHints(false, false), run: (*App).agentLookTool, InputSchema: json.RawMessage(lookSchema),
		Description: "How the Colab-yoga window looks: style, dark or light, background, accent, fonts, single colors. Changes only what is given, at once. Without arguments it changes nothing and answers with what is in use."},
	{Name: "release", Annotations: toolHints(false, true), run: (*App).agentReleaseTool, InputSchema: noArguments,
		Description: "Give the machine back. Billing stops, and every conversation on it ends: ask the user unless they said when to."},
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

// serveMCP answers one request of an agent. The gateway has checked where it comes from.
func (a *App) serveMCP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost { // no stream to listen to, no session to end
		w.Header().Set("Allow", "POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	answer := func(id json.RawMessage, key string, v any) {
		if id == nil {
			id = json.RawMessage("null")
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": id, key: v})
	}
	refuse := func(id json.RawMessage, code int, message string) {
		answer(id, "error", map[string]any{"code": code, "message": message})
	}
	var req rpcRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		refuse(nil, -32700, "not one JSON-RPC request")
		return
	}
	if req.ID == nil { // a notification
		w.WriteHeader(http.StatusAccepted)
		return
	}
	switch req.Method {
	case "initialize":
		var p struct{ ProtocolVersion string }
		_ = json.Unmarshal(req.Params, &p)
		if !slices.Contains(mcpVersions, p.ProtocolVersion) {
			p.ProtocolVersion = mcpVersions[0]
		}
		version := a.version
		if version == "" {
			version = "dev"
		}
		answer(req.ID, "result", map[string]any{"protocolVersion": p.ProtocolVersion, "instructions": mcpInstructions,
			"capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "colab-yoga", "version": version}})
	case "ping":
		answer(req.ID, "result", map[string]any{})
	case "tools/list":
		answer(req.ID, "result", map[string]any{"tools": agentTools})
	case "tools/call":
		var p struct {
			Name      string
			Arguments json.RawMessage
		}
		_ = json.Unmarshal(req.Params, &p)
		i := slices.IndexFunc(agentTools, func(t agentTool) bool { return t.Name == p.Name })
		if i < 0 {
			refuse(req.ID, -32602, "no such tool: "+p.Name)
			return
		}
		if len(p.Arguments) == 0 || string(p.Arguments) == "null" {
			p.Arguments = json.RawMessage("{}")
		}
		out, err := agentTools[i].run(a, r.Context(), p.Arguments)
		text := ""
		if err != nil {
			text = err.Error()
		} else {
			b, _ := json.Marshal(out)
			text = string(b)
		}
		answer(req.ID, "result", map[string]any{"isError": err != nil, "content": []any{map[string]any{"type": "text", "text": text}}})
	default:
		refuse(req.ID, -32601, "unknown method: "+req.Method)
	}
}

// agentState is what status answers.
type agentState struct {
	Account struct {
		SignedIn bool    `json:"signed_in"`
		Balance  float64 `json:"balance_cu"`
		Burn     float64 `json:"burning_cu_per_hour"`
	} `json:"account"`
	Machine struct {
		State     string `json:"state"` // unknown | none | waking | waiting_for_a_free_gpu | running | unreachable | releasing
		GPU       string `json:"gpu,omitempty"`
		Step      string `json:"step,omitempty"`
		LastError string `json:"last_error,omitempty"`
		IdleLeft  int    `json:"released_after_idle_seconds,omitempty"`
	} `json:"machine"`
	Model struct {
		State    string  `json:"state"` // none | loading | ready | not_answering
		ID       string  `json:"id,omitempty"`
		Name     string  `json:"name,omitempty"`
		Progress float64 `json:"progress,omitempty"`
		Step     string  `json:"step,omitempty"`
	} `json:"model"`
	API    *agentAPI `json:"api,omitempty"`         // once a model is ready
	Notice string    `json:"last_notice,omitempty"` // such as why a load or a release failed
	May    bool      `json:"may_wake_and_release"`
}

type agentAPI struct {
	OpenAI    string `json:"openai_base_url"`
	Anthropic string `json:"anthropic_base_url"`
	Key       string `json:"api_key"`
	Model     string `json:"model"`
}

// agentStatus reads the state, on the main thread.
func (a *App) agentStatus() agentState {
	var s agentState
	s.Account.SignedIn, s.Account.Balance, s.Account.Burn = a.acct.LoggedIn, a.acct.Balance, a.acct.Burn
	s.May, s.Notice = a.agentMay.Peek(), a.notice
	m := &s.Machine
	switch {
	case a.releasing:
		m.State = "releasing"
	case a.grab != nil:
		m.State, m.GPU, m.Step = "waiting_for_a_free_gpu", a.wakeGPU, a.grab.reason
	case a.waking:
		m.State, m.GPU, m.Step = "waking", a.wakeGPU, a.wakeLine
	case a.connected:
		m.State, m.GPU = "running", a.acct.Accel
		if a.status != nil && a.status.IdleTimeoutMin > 0 {
			m.IdleLeft = int(a.idleRemainingAt(a.now()))
		}
	case a.acct.Active > 0:
		m.State, m.GPU = "unreachable", a.acct.Accel
	case !a.acct.Known:
		m.State = "unknown"
	default:
		m.State, m.LastError = "none", a.wakeErr
	}
	id, alias, online := a.servedModel()
	switch {
	case a.loadingModel():
		s.Model.State, s.Model.ID = "loading", a.switching
		if a.status != nil {
			s.Model.Progress, s.Model.Step = a.status.TaskProgress, a.status.TaskMessage
		}
	case online:
		s.Model.State, s.Model.ID, s.Model.Name = "ready", id, alias
		base := a.localURL()
		s.API = &agentAPI{base + "/v1", base, localKey, localModel}
	case a.modelIs(modelStuck):
		s.Model.State = "not_answering"
	default:
		s.Model.State = "none"
	}
	return s
}

func (s agentState) settled() bool {
	return s.Machine.State != "waking" && s.Machine.State != "releasing" && s.Machine.State != "waiting_for_a_free_gpu" && s.Model.State != "loading"
}

func (a *App) agentStatusTool(ctx context.Context, args json.RawMessage) (any, error) {
	var in struct {
		Wait int `json:"wait_seconds"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return nil, fmt.Errorf("wait_seconds must be a whole number: %w", err)
	}
	until := time.Now().Add(time.Duration(min(max(in.Wait, 0), 50)) * time.Second)
	for {
		var s agentState
		a.onMain(func() { s = a.agentStatus() })
		if s.settled() || !time.Now().Before(until) {
			return s, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func (a *App) agentModelsTool(context.Context, json.RawMessage) (any, error) {
	type entry struct {
		ID     string   `json:"id"`
		Name   string   `json:"name"`
		SizeGB float64  `json:"size_gb"`
		Tags   []string `json:"tags,omitempty"`
		Note   string   `json:"note,omitempty"`
	}
	out := []entry{}
	a.onMain(func() {
		for _, m := range a.catalog {
			out = append(out, entry{m.ID, m.Name, m.SizeGB, m.Tags, m.Note})
		}
	})
	return map[string]any{"models": out}, nil
}

// errAgentMayNot: spending and ending other people's conversations are the user's to allow.
var errAgentMayNot = fmt.Errorf("the user has not allowed agents to wake and release. Ask them to do it in the Colab-yoga window, or to turn on 「允许 agent 唤醒和释放」 there under 接入")

// act does something on the main thread and answers with the state it leads to; do's error says
// why it could not.
func (a *App) act(do func() error) (any, error) {
	var s agentState
	var err error
	a.apply(func() {
		a.notice = ""
		if err = do(); err == nil {
			s = a.agentStatus()
		}
	})
	if err != nil {
		return nil, err
	}
	return s, nil
}

func (a *App) agentWakeTool(_ context.Context, args json.RawMessage) (any, error) {
	var in struct{ GPU string }
	_ = json.Unmarshal(args, &in)
	gpu := strings.ToUpper(strings.TrimSpace(in.GPU))
	if gpu != "" && !slices.Contains(gpuChoices, gpu) {
		return nil, fmt.Errorf("gpu must be one of %s", strings.Join(gpuChoices, ", "))
	}
	return a.act(func() error {
		switch {
		case !a.agentMay.Peek():
			return errAgentMayNot
		case !a.acct.LoggedIn:
			return fmt.Errorf("no Google account is bound: the user has to sign in, in the Colab-yoga window")
		case a.waking:
			return nil // as asked; status tells how far it is
		case a.acct.Active > 0 || a.connected:
			return fmt.Errorf("a machine is running already")
		case a.wakeOff() != "":
			return fmt.Errorf("not now: %s", a.wakeOff())
		}
		if gpu != "" {
			a.setGPU(gpu)
		}
		a.startWake(nil)
		a.notify("Agent 正在唤醒 "+a.wakeGPU, "分到机器后开始计费，闲置会自动释放。")
		return nil
	})
}

func (a *App) agentLoadTool(_ context.Context, args json.RawMessage) (any, error) {
	var in struct{ ID string }
	_ = json.Unmarshal(args, &in)
	return a.act(func() error {
		switch {
		case a.modelByID(in.ID) == nil:
			return fmt.Errorf("no model %q: take an id from list_models", in.ID)
		case !a.connected:
			return fmt.Errorf("no machine is running: wake one first")
		case a.switching != "":
			return fmt.Errorf("%s is being loaded: wait for it with status", a.switching)
		}
		if id, _, online := a.servedModel(); online && id == in.ID {
			return nil
		}
		a.switchTo(in.ID)
		return nil
	})
}

func (a *App) agentKeepTool(_ context.Context, args json.RawMessage) (any, error) {
	var in struct {
		Minutes int `json:"idle_minutes"`
	}
	_ = json.Unmarshal(args, &in)
	if !slices.Contains(idleChoices, in.Minutes) {
		return nil, fmt.Errorf("idle_minutes must be 15, 30 or 60")
	}
	return a.act(func() error {
		if a.kept().Mode != keepIdle {
			return fmt.Errorf("the user chose how long this machine is kept (%s); that is theirs to change", a.keepText())
		}
		a.setKeep(keepChoice{Mode: keepIdle, Minutes: in.Minutes})
		return nil
	})
}

func (a *App) agentReleaseTool(context.Context, json.RawMessage) (any, error) {
	return a.act(func() error {
		switch {
		case !a.agentMay.Peek():
			return errAgentMayNot
		case !a.acct.Known:
			return fmt.Errorf("the account has not been read yet, so whether a machine runs is unknown. Try again in some seconds")
		case a.acct.Active == 0 && !a.connected && !a.waking:
			return nil
		}
		a.release()
		a.notify("Agent 正在释放实例", "释放后停止计费。")
		return nil
	})
}
