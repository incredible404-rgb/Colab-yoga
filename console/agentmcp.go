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

// Check the public route, including the handoff to this console. A listener
// on the port alone can be a different program or a gateway with no console.
func checkAgentMCP(base string) string {
	client := &http.Client{Transport: directTransport, Timeout: 4 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	r, err := client.Post(base+mcpPath, "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	if err != nil {
		return "本机 MCP 尚未连通。检查端口后重新检测。"
	}
	defer r.Body.Close()
	var answer struct {
		Result struct{ Tools []struct{ Name string } }
	}
	if r.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&answer) != nil {
		return "管理台没有响应 MCP。请保留托盘，稍后重新检测。"
	}
	for _, tool := range agentTools {
		if !slices.ContainsFunc(answer.Result.Tools, func(t struct{ Name string }) bool { return t.Name == tool.Name }) {
			return "本机 MCP 返回的工具不匹配，请检查端口或重启管理台。"
		}
	}
	return ""
}

// mcpVersions are the protocol revisions whose requests used here read the same, latest first.
var mcpVersions = []string{"2025-06-18", "2025-03-26", "2024-11-05"}

const mcpInstructions = "Start with status and list_models. Neither rents a GPU. Google Colab bills in compute units (CU) " +
	"from assignment until release, including when unreachable. Ask before spending or interrupting work. " +
	"Wake only if needed, then load_model by id. Follow progress with status and wait_seconds. " +
	"Use api once the requested model is ready and its address responds. Release stops ALL runtimes on the account. " +
	"Verify zero active_assignments on a fresh account reading afterwards."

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

var noArguments = json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)

var agentTools = []agentTool{
	{Name: "status", Annotations: toolHints(true, false), run: (*App).agentStatusTool,
		Description: "Balance, billing, keep policy, model and verified API. account.stale means billing is unconfirmed. With wait_seconds, wait for a wake, load, address check or release up to the given limit.",
		InputSchema: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"wait_seconds":{"type":"integer","minimum":0,"maximum":50}}}`)},
	{Name: "list_models", Annotations: toolHints(true, false), run: (*App).agentModelsTool, InputSchema: noArguments,
		Description: "The current local model list: id, name, engine when known, download size and tags."},
	{Name: "wake", Annotations: toolHints(false, false), run: (*App).agentWakeTool,
		Description: "Rent a GPU. BILLING STARTS and goes on until release: ask the user first. Returns at once; follow it with status. Colab may have no free machine of the type.",
		InputSchema: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"gpu":{"type":"string","enum":["G4","H100","A100","L4","T4"],"description":"Default: the one the user chose last. Check the selected model's requirements first."}}}`)},
	{Name: "load_model", Annotations: toolHints(false, true), run: (*App).agentLoadTool,
		Description: "Load a model on the running machine, by its id from list_models. Replaces the one that runs, which cuts its conversations. Takes minutes; follow it with status.",
		InputSchema: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"id":{"type":"string"}},"required":["id"]}`)},
	{Name: "keep", Annotations: toolHints(false, false), run: (*App).agentKeepTool,
		Description: "Set the idle timeout in minutes and reset it. Follow status while keep_pending is true. The previous timer can still apply until the server confirms.",
		InputSchema: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"idle_minutes":{"type":"integer","enum":[15,30,60]}},"required":["idle_minutes"]}`)},
	{Name: "set_appearance", Annotations: toolHints(false, false), run: (*App).agentLookTool, InputSchema: json.RawMessage(lookSchema),
		Description: "How the Colab-yoga window looks: style, dark or light, background, accent, fonts, single colors. Changes only what is given, at once. Without arguments it changes nothing and answers with what is in use."},
	{Name: "release", Annotations: toolHints(false, true), run: (*App).agentReleaseTool, InputSchema: noArguments,
		Description: "Release ALL runtimes on the account, including other notebooks. Ends their conversations. Ask the user first and check status afterwards."},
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
	const limit = 1 << 20
	body, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil || len(body) > limit || json.Unmarshal(body, &req) != nil {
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
		if err := json.Unmarshal(req.Params, &p); err != nil {
			refuse(req.ID, -32602, "invalid tool request")
			return
		}
		i := slices.IndexFunc(agentTools, func(t agentTool) bool { return t.Name == p.Name })
		if i < 0 {
			refuse(req.ID, -32602, "no such tool: "+p.Name)
			return
		}
		if len(p.Arguments) == 0 {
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
		SignedIn bool         `json:"signed_in"`
		Active   int          `json:"active_assignments"`
		Stale    bool         `json:"stale,omitempty"`
		Balance  float64      `json:"balance_cu"`
		Burn     float64      `json:"burning_cu_per_hour"`
		Session  *sessionCost `json:"session,omitempty"`
	} `json:"account"`
	Machine struct {
		State       string `json:"state"` // unknown | none | waking | waiting_for_a_free_gpu | stopping_grab | running | unreachable | releasing
		GPU         string `json:"gpu,omitempty"`
		Step        string `json:"step,omitempty"`
		LastError   string `json:"last_error,omitempty"`
		Keep        string `json:"keep_mode,omitempty"`
		KeepPending bool   `json:"keep_pending,omitempty"`
		IdleMinutes int    `json:"idle_minutes,omitempty"`
		Until       string `json:"keep_until,omitempty"`
		IdleLeft    int    `json:"released_after_idle_seconds,omitempty"`
	} `json:"machine"`
	Model struct {
		State    string  `json:"state"` // none | loading | ready | not_answering
		ID       string  `json:"id,omitempty"`
		Engine   string  `json:"engine,omitempty"`
		Name     string  `json:"name,omitempty"`
		Progress float64 `json:"progress,omitempty"`
		Step     string  `json:"step,omitempty"`
	} `json:"model"`
	API      *agentAPI `json:"api,omitempty"` // once a model is ready
	Checking bool      `json:"checking_api,omitempty"`
	APIIssue string    `json:"api_unavailable,omitempty"`
	Notice   string    `json:"last_notice,omitempty"` // such as why a load or a release failed
	May      bool      `json:"may_wake_and_release"`
}

type sessionCost struct {
	Deducted float64 `json:"deducted_cu"`
	Exact    bool    `json:"exact"`
	Pending  float64 `json:"pending_estimate_cu"`
}

type agentAPI struct {
	OpenAI    string `json:"openai_base_url"`
	Anthropic string `json:"anthropic_base_url"`
	Key       string `json:"api_key"`
	Model     string `json:"model"`
}

// A tray-only idle account is polled less often. An agent asking brings
// it up to at least the same freshness as an open window.
func (a *App) agentBillStale() bool {
	return a.billingUnconfirmed() || a.live && !a.keeperBilling(a.now()) && a.now().Sub(a.acctAt) > a.accountInterval(false)
}

// agentStatus reads the state, on the main thread.
func (a *App) agentStatus() agentState {
	var s agentState
	s.Account.SignedIn, s.Account.Balance, s.Account.Burn = a.acct.LoggedIn, a.balance(), a.acct.Burn
	s.Account.Active, s.Account.Stale = a.acct.Active, a.agentBillStale()
	if now := a.now(); a.acct.LoggedIn && a.ledgerLive(now) {
		s.Account.Session = &sessionCost{a.ledger.Spent(), a.ledger.Session.Exact, a.pendingCU(now)}
	}
	s.May, s.Notice = a.agentMay.Peek(), a.notice
	m := &s.Machine
	keep := a.kept()
	m.Keep = keep.Mode
	m.KeepPending = a.keepPending()
	switch keep.Mode {
	case keepIdle:
		m.IdleMinutes = keep.Minutes
	case keepUntil:
		m.Until = keep.Until.Format(time.RFC3339)
	}
	switch {
	case a.releasing:
		m.State = "releasing"
	case a.grab != nil && a.grab.stopping:
		m.State, m.GPU, m.Step = "stopping_grab", a.grab.gpu, a.grab.grabLine(a.now())
	case a.grab != nil:
		m.State, m.GPU, m.Step = "waiting_for_a_free_gpu", a.grab.gpu, a.grab.reason
	case a.waking:
		m.State, m.GPU, m.Step = "waking", a.wakeGPU, a.wakeLine
	case a.connected:
		m.State, m.GPU = "running", a.acct.Accel
		if !m.KeepPending && keep.Mode == keepIdle && a.status != nil && a.status.IdleTimeoutMin > 0 {
			m.IdleLeft = int(a.idleRemainingAt(a.now()))
		}
	case a.acct.Active > 0:
		m.State, m.GPU, m.LastError = "unreachable", a.acct.Accel, a.wakeErr
	case s.Account.Stale:
		m.State = "unknown"
	default:
		m.State, m.LastError = "none", a.wakeErr
	}
	id, alias, online := a.servedModel()
	switch {
	case a.loadingModel():
		s.Model.State, s.Model.ID = "loading", a.loadingID()
		if a.reporting() && !a.asking {
			s.Model.Progress, s.Model.Step = a.status.TaskProgress, a.status.TaskMessage
		}
	case online:
		s.Model.State, s.Model.ID, s.Model.Name = "ready", id, alias
		base := a.localURL()
		if a.live && a.localWorks() && a.connected && !a.releasing && (a.access.At.IsZero() || a.now().Sub(a.access.At) > 15*time.Second) {
			s.Checking, s.APIIssue = true, "正在核对本机地址，稍后再查 status。"
		} else if state, why := a.routeState(base); state == "ok" {
			s.API = &agentAPI{base + "/v1", base, localKey, localModel}
		} else {
			s.APIIssue = why
		}
	case a.modelIs(modelStuck):
		s.Model.State = "not_answering"
	default:
		s.Model.State = "none"
	}
	if model := a.modelByID(s.Model.ID); model != nil {
		s.Model.Engine = model.Engine
		if s.Model.Name == "" {
			s.Model.Name = model.Name
		}
	}
	return s
}

func (s agentState) settled() bool {
	switch s.Machine.State {
	case "waking", "releasing", "waiting_for_a_free_gpu", "stopping_grab":
		return false
	}
	return s.Model.State != "loading" && !s.Checking && !(s.Machine.State == "running" && s.Machine.KeepPending)
}

// With defaults that can spend money, only an omitted option may use one.
func toolArgument[T any](args json.RawMessage, name string) (*T, error) {
	var fields map[string]*T
	if err := json.Unmarshal(args, &fields); err != nil || fields == nil {
		return nil, fmt.Errorf("invalid arguments for %s", name)
	}
	if len(fields) == 0 {
		return nil, nil
	}
	if name == "" {
		return nil, fmt.Errorf("this tool takes no arguments")
	}
	if len(fields) != 1 || fields[name] == nil {
		return nil, fmt.Errorf("expected only %s", name)
	}
	return fields[name], nil
}

func (a *App) agentStatusTool(ctx context.Context, args json.RawMessage) (any, error) {
	wait, err := toolArgument[int](args, "wait_seconds")
	if err != nil || wait != nil && (*wait < 0 || *wait > 50) {
		return nil, fmt.Errorf("wait_seconds must be a whole number from 0 to 50")
	}
	until := time.Now()
	if wait != nil {
		until = until.Add(time.Duration(*wait) * time.Second)
	}
	first := true
	var pending <-chan struct{}
	var nextCheck time.Time
	for {
		var s agentState
		var reading bool
		a.onMain(func() {
			now := a.now()
			if a.live && a.connected && (first || a.keepPending()) && !now.Before(nextCheck) && now.Sub(a.statusAt) > 10*time.Second {
				pending = a.requestStatus()
				nextCheck = now.Add(10 * time.Second)
			}
			if first && a.live && a.acct.LoggedIn && a.agentBillStale() && !a.account.busy && now.Sub(a.account.last) > 10*time.Second {
				a.requestAccount()
			}
			s = a.agentStatus()
			reading = s.Account.Stale && a.account.busy
			if s.Checking {
				a.requestAccess()
			}
			select {
			case <-pending:
				pending = nil
			default:
			}
		})
		first = false
		if s.settled() && !reading && pending == nil || !time.Now().Before(until) {
			return s, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func (a *App) agentModelsTool(_ context.Context, args json.RawMessage) (any, error) {
	if _, err := toolArgument[any](args, ""); err != nil {
		return nil, err
	}
	type entry struct {
		ID     string   `json:"id"`
		Name   string   `json:"name"`
		Engine string   `json:"engine,omitempty"`
		SizeGB float64  `json:"size_gb"`
		Tags   []string `json:"tags,omitempty"`
		Note   string   `json:"note,omitempty"`
	}
	a.refreshCatalog()
	var problem string
	out := []entry{}
	a.onMain(func() {
		problem = a.catalogErr
		if len(a.catalog) == 0 && (a.listMaking || a.listErr != "") {
			problem = a.noModelsText()
		}
		for _, m := range a.catalog {
			out = append(out, entry{m.ID, m.Name, m.Engine, m.SizeGB, m.Tags, m.Note})
		}
	})
	if problem != "" {
		return nil, fmt.Errorf("%s", problem)
	}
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
	in, err := toolArgument[string](args, "gpu")
	var gpu string
	if in != nil {
		gpu = strings.ToUpper(strings.TrimSpace(*in))
	}
	if err != nil || in != nil && !slices.Contains(gpuChoices, gpu) {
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
		a.notify("Agent 正在唤醒 "+a.wakeGPU, "分到机器后开始计费。"+a.keepText()+"。")
		return nil
	})
}

func (a *App) agentLoadTool(_ context.Context, args json.RawMessage) (any, error) {
	target, err := toolArgument[string](args, "id")
	if err != nil || target == nil || *target == "" {
		return nil, fmt.Errorf("id must be a model id from list_models")
	}
	a.refreshCatalog()
	return a.act(func() error {
		if why := a.loadOff(); why != "" {
			return fmt.Errorf("cannot load yet: %s", why)
		}
		if a.modelByID(*target) == nil {
			return fmt.Errorf("no model %q: take an id from list_models", *target)
		}
		if id, _, online := a.servedModel(); online && id == *target {
			return nil
		}
		a.switchTo(*target)
		return nil
	})
}

func (a *App) agentKeepTool(_ context.Context, args json.RawMessage) (any, error) {
	minutes, err := toolArgument[int](args, "idle_minutes")
	if err != nil || minutes == nil || !slices.Contains(idleChoices, *minutes) {
		return nil, fmt.Errorf("idle_minutes must be 15, 30 or 60")
	}
	return a.act(func() error {
		if a.releasing || a.machine() == "" && (a.acct.Active > 0 || a.connected) {
			return fmt.Errorf("cannot change the idle policy until the active machine is confirmed")
		}
		if a.kept().Mode != keepIdle {
			return fmt.Errorf("the user chose how long this machine is kept (%s); that is theirs to change", a.keepText())
		}
		a.setKeep(keepChoice{Mode: keepIdle, Minutes: *minutes})
		return nil
	})
}

func (a *App) agentReleaseTool(_ context.Context, args json.RawMessage) (any, error) {
	if _, err := toolArgument[any](args, ""); err != nil {
		return nil, err
	}
	return a.act(func() error {
		switch {
		case !a.agentMay.Peek():
			return errAgentMayNot
		case !a.acct.Known || !a.acct.LoggedIn:
			return fmt.Errorf("sign in and check status before releasing machines")
		case a.acct.Active == 0 && !a.connected && !a.waking:
			if a.agentBillStale() {
				if !a.account.busy {
					a.requestAccount()
				}
				return fmt.Errorf("zero assignments is unconfirmed. Check status before retrying")
			}
			return nil
		}
		a.release()
		a.notify("Agent 正在释放实例", "释放后停止计费。")
		return nil
	})
}
