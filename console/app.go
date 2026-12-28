package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// Account is what colab_bridge auth_status reports (official Colab ledger).
type Account struct {
	Known          bool
	LoggedIn       bool
	Email          string
	Balance        float64
	Burn           float64
	Active         int
	Endpoint       string
	OtherEndpoints []string // the keeper may be on any of the account's machines
	Accel          string
	Credits        []CreditLot // soonest to expire first
}

const histLen = 48

// App holds the console's state. The view reads it on the main thread; background
// work reads it through onMain and writes it through apply or applyIf.
// Closing the window destroys it to give its memory back. The tray brings it
// back while App and its loop keep running.
//
// The view runs once per window and what it made follows signals. The state here is plain
// Go values with one signal, rev, that says some of it changed: bindings read it through
// follow, and only those whose value differs redraw. What a widget writes itself (the text
// of a field, whether a question is open) is a signal of its own.
type App struct {
	rev         *ui.Signal[int]
	clocks      map[int]func() bool
	clockID     int
	live        bool         // running under mygo (false in tests)
	startHidden bool         // a tray-only console handed off to this one
	win         *mygo.Window // nil while only the tray icon shows
	tray        *mygo.Tray
	menu        trayMenu
	trayHeld    bool   // the tray icon carries the mark of a machine held
	trayStyle   string // the style its icon is in
	paths       Paths
	set         *Settings
	server      *Server
	bridge      *Bridge

	// persisted (settings.json)
	serverURL      string
	tsURL, mcpRoot *ui.Signal[string] // edited in place on the connection page
	mcpURL         string             // where the local MCP answers
	gate           *gateway
	localApart     atomic.Bool      // the local address is a process of its own (localaddress.go)
	localErr       string           // why there is no local address
	agentMay       *ui.Signal[bool] // agents may wake and release
	notice         string           // what the user was last notified of
	agents         agentShelf
	catalog        []Model // from colab_kernel_runners.json
	catalogSig     runnersSig
	catalogSHA     string // names that file's content
	catalogErr     string // the last export is unreadable; keep the previous list for display
	listMaking     bool   // the list is being made for the first time
	listErr        string // why it could not be
	listChanged    bool   // the file changed while this console ran
	sentSHA        string // the list this console last sent to the instance
	sending        *catalogPush
	pushedAt       time.Time // when that was last tried
	add            *addModel
	gpu            string
	idleMin        int
	themeName      string // "dark" | "light"
	dressed        appearance
	// The window keeps these when the tray is all that shows.
	pageScroll, navScroll *ui.ScrollState
	panes                 *panes // of the window, nil without one
	lookLater             *time.Timer
	iconWorn              string   // the style the window's icon is in
	spread                ui.Point // where the next look spreads from (panes.go)
	ctxK                  int
	hfToken               string
	folded                map[string]bool // modelGroup keys folded in the left rail
	hidden                map[string]bool // modelGroup keys hidden from the left rail
	hiddenModels          map[string]bool // individual model IDs hidden from the left rail
	pinnedGroups          map[string]bool // modelGroup keys pinned to the top of the rail
	pinnedModels          map[string]bool // individual model IDs pinned to the top of their group
	groupOrder            []string        // custom display order of modelGroup keys
	modelOrder            []string        // custom display order of model IDs within their group

	// live
	page               string // "dashboard" | "connection" | "look"
	hiddenOpen         bool   // the rail's hidden-series disclosure is expanded
	rail               *railLists
	flyingGroup        string // group key elevated while gliding over sibling cards
	flyingModel        string // model ID elevated while gliding over sibling rows
	flyPhase           int    // 0 rest, 1 elevated+top, 2 landing+top (keeps ZIndex until settled)
	flyGen             uint64 // guards delayed touchdown against rapid successive clicks
	navWidth           *ui.Signal[float32]
	connected          bool
	failures           int
	firstFailure       time.Time
	status             *Status
	statusJob          *statusRequest
	statusAt           time.Time // when status arrived: the countdown and uptime run on from it
	acct               Account
	acctAt             time.Time
	account            accountPoll
	ledger             Ledger
	history            usageHistory
	historyFile        historyReader
	access             Access
	accessEpoch        uint64
	keeper             Keeper
	keep               keepBook   // how long each machine is kept
	keepBusy           bool       // a choice is being written down
	keepWant           *keepOrder // the one to write next
	reminder           reminder   // the keeper's latest word on the machine held, until answered
	remindSeen         int        // the last reminder passed on
	serverHere         string     // the version of the server this console deploys
	untilText          *ui.Signal[string]
	capText            *ui.Signal[string]
	arrivals           arrivalForm // when compute units arrived, as being typed
	askQuit            *ui.Signal[bool]
	leaveAfterRelease  bool             // chosen on the way out
	askQuitAll         *ui.Signal[bool] // the same question, where releasing takes more than it seems
	gotAt              time.Time        // when a wake last said that a machine is assigned
	left               bool             // the console was told to quit (tests read it)
	logs               []string
	serverLog          []string
	logsOpen           bool
	logsAlert          bool
	waking             bool
	wakeGPU            string
	mcpStarting        bool      // a manual start of the local MCP is in flight
	mcpStartErr        string    // why the last manual start failed; cleared by the next start or a success
	wakeAt             time.Time // when the wake in flight began
	grabSeen           string    // the last grab shown to its end
	past               bool      // what is told now is from a while ago
	askQuitGrab        *ui.Signal[bool]
	grab               *grabRun  // the wake in flight still asks for a machine; nil once it has one
	grabs              int       // machines grabbed so far, for the view to mark each
	redeploying        bool      // the wake in flight reuses a runtime that was already assigned
	wakeStage          int       // index into wakeStages
	wakeLine           string    // the bridge's latest line, as the card shows it
	wakeErr            string    // why the last wake failed: shown until the next wake, a connection, or dismissed
	switchAt           time.Time // when this console asked for the model being loaded
	lastModel          string    // the model loaded last time: what the load button offers first
	wakeLoadLast       bool
	stateWarned        bool
	pickOpen           *ui.Signal[bool] // the load button's library is open
	pickID             string           // the model chosen in it
	discovering        bool
	switching          string // model id being loaded
	asking             bool   // the instance has not taken that load yet: a poll says nothing about it
	releasing          bool
	userClearedURL     bool
	idleWarned         bool
	lastDiscover       time.Time
	lastKeeperSpawn    time.Time
	askRelease         *ui.Signal[bool]
	askSwitch          *ui.Signal[bool]
	askUnload          *ui.Signal[bool]
	switchTarget       string
	binding            bool               // waiting for the Google authorization code
	skipSignIn         bool               // the sign-in page was passed by for now: the console shows with no account bound
	authCode           *ui.Signal[string] // pasted code; cleared right after use, never logged
	fault              loadFault
	loadTimes          map[string]loadTook
	releaseErr         string  // why the last release is not known to have gone through
	touchErr           string  // why the last keep-alive failed: shown until one works or the countdown starts over
	touchLeft          float64 // what the countdown had left then
	unloadErr          string  // why the last unload failed: shown until that model is gone, or dismissed
	tsErr              string  // why the address for other devices could not be written down
	unloadErrID        string  // the model it was for
	tokenStale         bool    // a control call was refused; the next discover refreshes the token
	authBusy           bool
	askLogout          *ui.Signal[bool]
	toast              string   // waits here for a window to show it
	toasts             int      // counts them, so that the view hears of each
	toastUndo          func()   // with it, the toast carries an Undo button
	clip               string   // last text copied (tests read it)
	opened             []string // URLs and folders handed to the shell (tests read it)
	inflight           sync.Map
	magpieRefreshed    bool
	magpieRefreshAlias string
	now                func() time.Time
	disableBackground  bool        // tests
	serial             sync.Locker // tests with background work: held by each apply, as the main thread is

	version   string    // this build's version ("" under go run and in tests that set none)
	updateTag string    // a release newer than this build, "" when there is none
	updateAt  time.Time // when GitHub was last asked
	updateOff bool      // settings.json says "updateCheck": "off"
}

func newApp(p Paths) *App {
	a := &App{paths: p, set: &Settings{path: p.Settings}, server: newServer(p.Token), bridge: &Bridge{p: p},
		page: "dashboard", now: time.Now, rev: ui.NewSignal(0), clocks: make(map[int]func() bool), navWidth: ui.NewSignal(float32(280)),
		tsURL: ui.NewSignal(""), mcpRoot: ui.NewSignal(""), agentMay: ui.NewSignal(false), agents: agentShelf{open: ui.NewSignal(false)},
		authCode: ui.NewSignal(""), pickOpen: ui.NewSignal(false),
		askRelease: ui.NewSignal(false), askSwitch: ui.NewSignal(false),
		askUnload: ui.NewSignal(false), askLogout: ui.NewSignal(false), add: newAddModel(),
		untilText: ui.NewSignal(""), capText: ui.NewSignal(defaultCap), askQuit: ui.NewSignal(false), askQuitAll: ui.NewSignal(false), askQuitGrab: ui.NewSignal(false),
		pageScroll: ui.NewScrollState(), navScroll: ui.NewScrollState()}
	m := a.set.Load()
	a.serverURL = str(m, "colabServerURL", "")
	a.tsURL.Set(str(m, "accessTailscaleURL", ""))
	a.reloadCatalog() // also fills an empty access address from the runners
	a.mcpURL = str(m, "accessMcpURL", "http://127.0.0.1:3426")
	a.mcpRoot.Set(defaultMcpRoot(homeDir()))
	may, _ := m["agentsMayWakeAndRelease"].(bool)
	a.agentMay.Set(may)
	a.gate = newGateway(a.bridge.findUpstream, a.server.token, func() { a.apply(func() { a.noteAuth(errUnauthorized) }) })
	a.server.http.Transport = controlVia{a.gate}
	a.gpu = str(m, "wakeGPUChoiceV2", "G4")
	a.wakeGPU = a.gpu
	a.idleMin = int(num(m, "idleTimeoutMinutes", 30))
	if !slices.Contains(idleChoices, a.idleMin) {
		a.idleMin = 30 // 0 was "off", which now belongs to one machine
	}
	a.keep = readKeep(p.Keep)
	a.remindSeen = int(num(m, "reminderSeen", 0))
	a.serverHere = serverVersionHere(p)
	if a.themeName = str(m, "consoleTheme", "dark"); a.themeName != "light" {
		a.themeName = "dark"
	}
	a.dressed = readAppearance(m)
	a.ctxK = int(num(m, "contextLengthK", 256))
	a.hfToken = str(m, "hfToken", "")
	a.lastModel = str(m, "selectedModelID", "")
	a.grabSeen = str(m, "grabSeen", "")
	a.loadTimes = readLoadTimes(m["loadTimes"])
	a.wakeLoadLast, _ = m["wakeLoadLast"].(bool)
	a.folded = readGroupSet(m, "collapsedGroups")
	a.hidden = readGroupSet(m, "hiddenGroups")
	a.hiddenModels = readStringSet(m, "hiddenModels")
	a.pinnedGroups = readGroupSet(m, "pinnedGroups")
	a.pinnedModels = readStringSet(m, "pinnedModels")
	a.groupOrder = readGroupOrder(m, "groupOrder")
	a.modelOrder = readStringList(m, "modelOrder")
	a.keeper = readKeeper(p.Keeper)
	a.ledger = readLedger(p.Ledger)
	a.acceptHistory(a.historyFile.check(p.History))
	a.loadHotswap()
	a.dropForeignLedger()
	return a
}

// setVersion names this build and takes up what the last update check found for it.
func (a *App) setVersion(v string) {
	a.version = v
	a.loadUpdate(a.set.Load())
}

// onMain is synchronous. Reading the state doesn't invalidate any bindings.
func (a *App) onMain(fn func()) {
	if a.live {
		mygo.RunOnMain(fn)
		return
	}
	if a.serial != nil {
		a.serial.Lock()
		defer a.serial.Unlock()
	}
	fn()
}

// apply is for changes that always affect the view. Background checks use
// applyIf and report whether anything the window shows actually changed.
func (a *App) apply(fn func()) {
	a.applyIf(func() bool { fn(); return true })
}

func (a *App) applyIf(fn func() bool) {
	a.onMain(func() {
		if fn() {
			a.redraw()
		}
	})
}

// redraw has the window follow the state, on the main thread. Only the tray icon showing,
// there is nothing to redraw.
func (a *App) redraw() {
	if a.win != nil {
		a.win.Update(a.changed)
	}
}

// changed tells what the view made that the state changed.
func (a *App) changed() {
	a.rail = nil
	a.rev.Update(func(n int) int { return n + 1 })
	if a.panes != nil {
		a.panes.navigate(a.page)
	}
}

// follow makes fn, which derives a value from the state, one that a binding runs again as
// the state changes.
func (a *App) follow[T any](fn func() T) func() T {
	return func() T {
		a.rev.Get()
		return fn()
	}
}

// on makes fn, which changes the state, an event handler of the view.
func (a *App) on(fn func()) func() {
	return func() {
		fn()
		a.changed()
	}
}

// once runs fn in the background unless a run with the same name is still going.
func (a *App) once(name string, fn func()) {
	if a.disableBackground {
		return
	}
	if _, busy := a.inflight.LoadOrStore(name, true); busy {
		return
	}
	go func() {
		defer a.inflight.Delete(name)
		fn()
	}()
}

func (a *App) logf(format string, args ...any) {
	line := time.Now().Format("15:04:05 ") + fmt.Sprintf(format, args...)
	a.logs = append(a.logs, line)
	if len(a.logs) > 300 {
		a.logs = a.logs[len(a.logs)-300:]
	}
}

func (a *App) flash(msg string) {
	a.say(msg, nil)
	a.logf("%s", msg)
}

// say shows msg as a toast, with an Undo button when undo is given. With the window closed
// it waits for the next one.
func (a *App) say(msg string, undo func()) {
	a.toast, a.toastUndo = msg, undo
	a.toasts++
}

// ─── Background loop ──────────────────────────────────────────────────────────

const statusInterval = 2500 * time.Millisecond

func (a *App) run() {
	a.onMain(func() {
		a.requestStatus()
		a.once("keeper", a.ensureKeeper)
		a.account.usingLedger = a.keeperBilling(a.now())
		a.requestAccount()
		a.requestAccess()
	})
	a.once("models", a.makeList)
	go a.secondHand()
	t := time.NewTicker(statusInterval)
	for tick := 1; ; tick++ {
		<-t.C
		ledger := readLedger(a.paths.Ledger)
		history := a.historyFile.check(a.paths.History)
		grab := readGrab(a.paths.Grab)
		a.refreshCatalog()
		a.applyIf(func() bool {
			joined := a.joinGrab(grab)
			changed := a.acceptHistory(history)
			return a.step(tick, ledger) || changed || joined
		})
	}
}

// One visit to the main thread per tick. File reads and the jobs started
// by once run outside it. Only a new bill or starting recovery changes the UI.
func (a *App) step(tick int, ledger Ledger) bool {
	hidden, active := a.live && a.win == nil, a.acct.Active
	changed := a.acceptLedger(ledger)
	a.updateTray()
	due := schedule(tick, hidden, a.connected, a.acct.Active)
	if due.status && !a.loadingModel() {
		a.requestStatus()
	}
	if a.accountDue(hidden, active) {
		a.requestAccount()
	}
	if due.access {
		a.requestAccess()
	}
	if tick%12 == 0 {
		a.once("keeper", a.ensureKeeper)
	}
	if a.updateDue() {
		a.once("update", a.checkUpdate)
	}
	lost := a.serverURL == "" || (!a.connected && a.statusFailedFor(4))
	if lost && a.acct.LoggedIn && a.acct.Active > 0 && !a.userClearedURL && !a.waking && !a.discovering &&
		time.Since(a.lastDiscover) > 2*time.Minute {
		a.discover(false)
		return true
	}
	return changed
}

// timed follows a value that also depends on the clock. Compare what the
// binding actually showed, including rounding, and stop checking when its
// page or panel goes away. The read must be pure and usable outside a binding.
func (a *App) timed[T comparable](read func() T) func() T {
	a.clockID++
	id := a.clockID
	var shown T
	a.clocks[id] = func() bool { return ui.Untrack(read) != shown }
	ui.OnCleanup(func() { delete(a.clocks, id) })
	return a.follow(func() T {
		shown = read()
		return shown
	})
}

func (a *App) clockChanged() bool {
	for _, changed := range a.clocks {
		if changed() {
			return true
		}
	}
	return false
}

func (a *App) secondHand() {
	t := time.NewTicker(time.Second)
	for range t.C {
		a.applyIf(a.second)
	}
}

func (a *App) second() bool {
	if a.loadingModel() {
		a.requestStatus()
	}
	return a.clockChanged()
}

type due struct{ status, access bool }

// The one-second clock takes over status during loads. Otherwise the
// 2.5 s tick handles it, every 30 s in the tray with no access probes.
func schedule(tick int, hidden, connected bool, active int) due {
	if hidden {
		return due{status: tick%12 == 0}
	}
	return due{
		status: true,
		access: tick%4 == 0 && (connected || active > 0) || tick%24 == 0,
	}
}

// Faster loading polls must not shorten the grace period, nor should a
// single slow request in the tray be enough to declare the server lost.
func (a *App) statusFailedFor(polls int) bool {
	return a.failures >= polls && a.now().Sub(a.firstFailure) >= time.Duration(polls)*statusInterval
}

func (a *App) pollStatus(url string, job *statusRequest) {
	st, err := a.server.Status(url, "")
	a.applyIf(func() bool {
		if job != a.statusJob || url != a.serverURL {
			return false
		}
		if err != nil {
			discovering := a.discovering
			if errors.Is(err, errUnauthorized) && !a.tokenStale {
				a.noteAuth(err)
			}
			if a.failures == 0 {
				a.firstFailure = a.now()
			}
			a.failures++
			if a.connected && a.statusFailedFor(5) {
				a.connected = false
				a.invalidateModelAccess()
				a.logf("后端连不上了（%s），等待自动找回…", shortErr(err))
				a.refreshMagpiePlugin()
				return true
			}
			return discovering != a.discovering || !a.connected && a.page == "connection"
		}
		prev, switching, wakeErr := a.status, a.switching, a.wakeErr
		touchErr, unloadErr, fault := a.touchErr, a.unloadErr, a.fault
		alert, warned := a.logsAlert, a.idleWarned
		was := a.connected
		a.applyStatus(st)
		if !was {
			a.logf("已连接云端 %s", st.GPUName)
			return true
		}
		// Even identical reports re-anchor the clocks.
		return switching != a.switching || wakeErr != a.wakeErr || touchErr != a.touchErr || unloadErr != a.unloadErr || fault != a.fault ||
			alert != a.logsAlert || !warned && a.idleWarned ||
			a.reportNeedsFrame(prev)
	})
}

func (a *App) reportNeedsFrame(prev *Status) bool {
	if prev == nil {
		return true
	}
	// Poll and second hand have different phases. Re-anchor immediately,
	// but let the mounted clocks show a correction on their next tick.
	old, st := *prev, a.status
	old.Uptime, old.IdleRemaining, old.SessionCU = st.Uptime, st.IdleRemaining, st.SessionCU
	if old.LLM != nil && st.LLM != nil && ago(old.LLM.LastActiveAge) == ago(st.LLM.LastActiveAge) {
		l := *old.LLM
		l.LastActiveAge = st.LLM.LastActiveAge
		old.LLM = &l
	}
	return !reflect.DeepEqual(&old, st)
}

func (a *App) applyStatus(st *Status) {
	oldID, oldAlias, wasOnline := a.servedModel()
	wasLoading, wasConnected := a.loadingModel(), a.connected
	if st.LLM != nil && st.LLM.unknownState && !a.stateWarned {
		a.stateWarned = true
		a.logf("无法识别 llm_server.state，按 online 判断模型状态")
	}
	a.status, a.connected, a.failures = st, true, 0
	a.tokenStale = false
	a.statusAt = a.now()
	a.wakeErr = ""
	a.settleFailures(st)
	a.syncList()
	if len(st.Console) > 0 {
		a.serverLog = st.Console
	}
	if st.TaskMessage != "" && strings.ContainsAny(st.TaskMessage, "失败异常") {
		a.logsAlert = !a.logsOpen
	}
	if a.switching != "" && !a.asking && st.loading() && st.LoadingID != "" && st.LoadingID != a.switching {
		a.notify("云端正在加载另一个模型", a.modelName(st.LoadingID))
		a.switching, a.switchAt = "", time.Time{}
	}
	if a.switching != "" && !a.asking && !st.loading() {
		id, asked := a.switching, a.switchAt
		a.switching, a.switchAt = "", time.Time{}
		if st.LLM != nil && st.LLM.Online && st.LLM.ModelID == id {
			if !asked.IsZero() {
				a.noteLoadTime(id, a.now().Sub(asked))
			}
			a.finished(a.modelName(id)+" 已就绪", "可以开始对话了。GPU 在计费，不用时记得释放。")
		} else {
			a.failLoad(id, st.TaskMessage)
		}
	}
	a.warnIdle()
	id, alias, online := a.servedModel()
	if !wasConnected || wasOnline != online || oldID != id || oldAlias != alias || wasLoading != a.loadingModel() {
		a.invalidateModelAccess()
	}
	a.updateTray()
	a.refreshMagpiePlugin()
}

// settleFailures drops a failure that st shows to be over: the countdown started over some other
// way (a chat, another device, a request that arrived after all), or the model is gone.
func (a *App) settleFailures(st *Status) {
	if st.IdleTimeoutMin <= 0 || st.IdleRemaining > a.touchLeft+5 {
		a.touchErr = ""
	}
	if st.LLM == nil || !st.LLM.Online || st.LLM.ModelID != a.unloadErrID {
		a.unloadErr = ""
	}
	if a.fault.why != "" && (st.loading() || st.LLM != nil && st.LLM.Online && st.LLM.ModelID != "" && st.LLM.ModelID != a.fault.fromID) {
		a.fault = loadFault{}
	}
}

func (a *App) warnIdle() {
	st := a.status
	if st == nil || st.IdleTimeoutMin <= 0 || st.IdleRemaining < 0 {
		return
	}
	if st.IdleRemaining <= 300 && !a.idleWarned {
		a.idleWarned = true
		mins := int(st.IdleRemaining) / 60
		if mins < 1 {
			mins = 1
		}
		a.notify("Colab 实例快被自动释放", fmt.Sprintf("已闲置，约 %d 分钟后释放。还要用就点「续时」，或在网页里发条消息。", mins))
	} else if st.IdleRemaining > 360 {
		a.idleWarned = false
	}
}

func (a *App) notify(title, body string) {
	if a.past {
		a.logf("%s：%s", title, body)
		return
	}
	a.notice = title + "：" + body
	a.logf("%s：%s", title, body)
	a.logsAlert = !a.logsOpen
	if !a.live {
		return
	}
	go func() {
		n := mygo.NewNotification(mygo.NotificationOptions{Title: title, Body: body})
		_ = n.Show()
	}()
}

// finished says that something which took minutes is done. In front of the window a toast is
// enough; whoever went on to something else hears it from the system.
func (a *App) finished(title, body string) {
	a.flash(title)
	if a.past || a.win != nil && a.win.IsFocused() {
		return
	}
	a.notice = title + "：" + body
	if a.live {
		go func() { _ = mygo.NewNotification(mygo.NotificationOptions{Title: title, Body: body}).Show() }()
	}
}

// name is this build by its version and the interface it has, as the tray shows it.
func (a *App) name() string {
	if a.version == "" {
		return "Colab-yoga · MyGo"
	}
	return "Colab-yoga " + a.version + " · MyGo"
}

// ─── Google account (bridge auth_url / auth_code / auth_logout) ───────────────

func (a *App) startBinding() {
	if a.grab != nil { // a machine it gets would bill the account being left, out of sight
		a.grab.then = a.startBinding
		a.stopGrab()
		return
	}
	if a.waking || a.releasing {
		a.flash("请等本次唤醒或释放完成后再换账号")
		return
	}
	if a.authBusy {
		return
	}
	a.authBusy = true
	a.once("auth_url", func() {
		m, err := a.bridge.RunJSON(60*time.Second, "auth_url")
		a.apply(func() {
			a.authBusy = false
			u, _ := m["auth_url"].(string)
			if err != nil || u == "" {
				msg := str(m, "error", "")
				if err != nil {
					msg = shortErr(err)
				}
				a.flash("生成授权链接失败：" + msg)
				return
			}
			a.binding = true
			a.authCode.Set("")
			a.openURL(u)
			a.flash("已在浏览器打开 Google 授权页，授权后把页面上的授权码粘贴回来")
		})
	})
}

func (a *App) submitAuthCode() {
	code := strings.TrimSpace(a.authCode.Peek())
	a.authCode.Set("")
	if code == "" || a.authBusy {
		return
	}
	a.authBusy = true
	a.once("auth_code", func() {
		m, err := a.bridge.RunJSON(90*time.Second, "auth_code", code)
		a.apply(func() {
			a.authBusy = false
			ok, _ := m["ok"].(bool)
			if err != nil || !ok {
				msg := str(m, "error", "授权码无效或已过期，请重新绑定")
				if err != nil {
					msg = shortErr(err)
				}
				a.flash("绑定失败：" + msg)
				return
			}
			a.binding, a.skipSignIn = false, false
			a.forgetBalance()
			a.acct, a.acctAt = Account{}, time.Time{}
			a.updateTray()
			a.requestAccount()
			a.flash("已绑定 Google 账号")
		})
	})
}

func (a *App) logout() {
	if a.grab != nil { // it holds the account it asks with
		a.grab.then = a.logout
		a.stopGrab()
		return
	}
	if a.waking || a.releasing {
		a.flash("请等本次唤醒或释放完成后再退出账号")
		return
	}
	a.once("auth_logout", func() {
		m, err := a.bridge.RunJSON(60*time.Second, "auth_logout")
		a.apply(func() {
			if err != nil {
				a.flash("退出账号失败：" + shortErr(err))
				return
			}
			if ok, _ := m["ok"].(bool); !ok {
				msg, _ := m["error"].(string)
				a.flash("退出账号失败：" + msg)
				return
			}
			a.forgetBalance()
			a.acct, a.acctAt = Account{Known: true}, time.Time{}
			a.updateTray()
			a.requestAccount()
			a.flash("已退出 Google 账号")
		})
	})
}

// parseAccount reads auth_status. ok:false is an API error, not an empty ledger: the
// caller keeps the last good numbers rather than show 0 CU and "not billing", which
// would also disable Release and the keeper while a runtime may be billing.
func parseAccount(m map[string]any) (Account, string) {
	if ok, _ := m["ok"].(bool); !ok {
		return Account{}, str(m, "error", "未知错误")
	}
	acct := Account{Known: true}
	acct.LoggedIn, _ = m["logged_in"].(bool)
	acct.Email, _ = m["email"].(string)
	acct.Balance = num(m, "paid_balance", 0)
	acct.Burn = num(m, "burn_rate_hourly", 0)
	acct.Active = int(num(m, "active_assignments", 0))
	acct.Credits = readCredits(m)
	ss, _ := m["sessions"].([]any)
	for i, s := range ss {
		session, _ := s.(map[string]any)
		endpoint, _ := session["endpoint"].(string)
		if i == 0 {
			acct.Endpoint = endpoint
			acct.Accel, _ = session["accelerator"].(string)
		} else if endpoint != "" {
			acct.OtherEndpoints = append(acct.OtherEndpoints, endpoint)
		}
	}
	return acct, ""
}

// Probe the new route at once, even in the tray. A late success on the previous
// one is no evidence about this machine or model.
func (a *App) invalidateModelAccess() {
	a.accessEpoch++
	a.access.Llama, a.access.Tail, a.access.At = LlamaProbe{}, LlamaProbe{}, time.Time{}
	if a.live && !a.loadingModel() && !a.releasing {
		a.requestAccess()
	}
}

func (a *App) requestAccess() {
	a.once(fmt.Sprintf("access-%d", a.accessEpoch), a.accessJob())
}

// Capture the addresses and release epoch with the rest of the tick.
func (a *App) accessJob() func() {
	// With a server connected, what counts is the way agents and the browser take. Without one,
	// a model may still answer over Tailscale.
	ts, mcp, epoch := a.tsURL.Peek(), a.mcpURL, a.accessEpoch
	model, local := ts, a.localURL()
	if a.connected && a.localWorks() {
		model = local
	}
	return func() {
		acc := probeAccess(model, mcp, local, ts)
		a.applyIf(func() bool { return a.applyAccess(epoch, acc) })
	}
}

// A manual MCP start or release needs its own fresh probe, even if a
// scheduled one is still running. RunOnMain drops calls after quit.
func (a *App) refreshAccess() {
	var probe func()
	a.onMain(func() { probe = a.accessJob() })
	if probe != nil {
		probe()
	}
}

func (a *App) applyAccess(epoch uint64, acc Access) bool {
	// A probe begun before release describes an instance that no longer exists.
	if epoch != a.accessEpoch || acc.At.Before(a.access.At) {
		return false
	}
	old := a.access
	a.access = acc
	a.refreshMagpiePlugin()
	// Only the first probe changes "checking" to a result.
	if !old.At.IsZero() && !acc.At.IsZero() {
		old.At = acc.At
	}
	return !reflect.DeepEqual(old, acc)
}

// startMCP starts the local MCP by hand, from its card. The bridge's mcp_start runs in the
// background and wakes no GPU; a click while one start is still running does nothing.
func (a *App) startMCP() {
	if a.mcpStarting {
		return
	}
	if _, busy := a.inflight.Load("mcp-start"); busy {
		return
	}
	a.mcpStarting, a.mcpStartErr = true, ""
	a.once("mcp-start", func() {
		m, err := a.bridge.RunJSON(mcpStartTimeout, "mcp_start")
		res := readMCPStart(m, err)
		a.refreshAccess()
		a.apply(func() { a.finishMCPStart(res) })
	})
}

// stopMCP stops the local MCP, and saveMCPRoot sets the folder it works in, which it reads as it
// starts: one that runs is started anew.
func (a *App) stopMCP() { a.changeMCP("已停止", "mcp_stop") }

func (a *App) saveMCPRoot() {
	root := strings.TrimSpace(a.mcpRoot.Peek())
	if fi, err := os.Stat(root); err != nil || !fi.IsDir() {
		a.flash("没有这个文件夹：" + root)
		return
	}
	a.changeMCP("已保存默认文件夹", "mcp_folder", "--", root)
}

func (a *App) changeMCP(done string, args ...string) {
	if a.mcpStarting {
		return
	}
	a.mcpStarting, a.mcpStartErr = true, ""
	a.once("mcp-start", func() {
		m, err := a.bridge.RunJSON(mcpStartTimeout, args...)
		res := readMCPStart(m, err)
		a.refreshAccess()
		a.apply(func() {
			a.mcpStarting = false
			if !res.OK {
				a.mcpStartErr = res.Error
				return
			}
			a.flash(done)
		})
	})
}

// finishMCPStart applies one start's outcome to the card and the log.
func (a *App) finishMCPStart(res mcpStart) {
	a.mcpStarting = false
	if res.OK {
		a.mcpStartErr = ""
		a.flash("本机 MCP 桥已启动")
		return
	}
	a.mcpStartErr = res.Error
	a.logf("本机 MCP 桥没能启动：%s", res.Error)
}

func (a *App) ensureKeeper() {
	k, keep, reminders := readKeeper(a.paths.Keeper), readKeep(a.paths.Keep), readReminders(a.paths.Reminders)
	var spawn, old bool
	a.applyIf(func() bool {
		alive, machine, kept, seen := a.keeper.Alive, a.machine(), a.kept(), a.remindSeen
		a.keeper = k
		dropped := a.dropForeignLedger()
		if alive && !k.Alive {
			a.account.usingLedger = false
			a.requestAccount()
		}
		if !a.keepBusy {
			a.keep = keep
		}
		a.passOn(reminders)
		a.updateTray()
		old = k.Alive && k.Rev < keeperRev
		spawn = (!k.Alive || old) && a.acct.LoggedIn && a.acct.Active > 0 && a.connected &&
			time.Since(a.lastKeeperSpawn) > 90*time.Second
		if spawn {
			a.lastKeeperSpawn = time.Now()
		}
		return dropped || alive != k.Alive || machine != a.machine() || kept != a.kept() || seen != a.remindSeen
	})
	if !spawn {
		return
	}
	var err error
	if old {
		_, err = a.bridge.RunJSON(60*time.Second, "keeper_guard")
	} else {
		err = a.bridge.SpawnKeeper()
	}
	a.apply(func() {
		if err != nil {
			a.logf("启动后台保活失败：%s", err)
		} else {
			a.logf("已启动后台保活：关掉窗口也不会中断 GPU")
		}
	})
}

// ─── Actions (called from the view, on the main thread) ───────────────────────

func (a *App) setServerURL(u string, byUser bool) {
	u = strings.TrimRight(strings.TrimSpace(u), "/")
	if u != "" {
		a.userClearedURL = false
	} else if byUser {
		a.userClearedURL = true
	}
	if u == a.serverURL && u != "" {
		return
	}
	changed := u != a.serverURL
	a.serverURL, a.failures = u, 0
	a.sentSHA, a.pushedAt = "", time.Time{}
	a.forgetWay()
	a.statusJob = nil
	a.connected, a.status, a.statusAt = false, nil, time.Time{}
	a.switching, a.switchAt, a.asking = "", time.Time{}, false
	a.accessEpoch++
	a.access = Access{}
	a.idleWarned = false
	if changed {
		_ = a.set.Set(map[string]any{"colabServerURL": u})
	}
}

func (a *App) discover(manual bool) {
	if a.discovering {
		return
	}
	a.discovering, a.lastDiscover = true, time.Now()
	before, machine := a.serverURL, a.machine()
	if manual {
		a.userClearedURL = false
		a.logf("正在从云端实例找回服务地址…")
	}
	a.once("discover", func() {
		m, err := a.bridge.RunJSON(90*time.Second, "discover_url")
		a.apply(func() {
			a.discovering = false
			if a.releasing || a.waking || a.serverURL != before || machine != "" && a.machine() != machine {
				return
			}
			if err != nil {
				a.logf("找回地址失败：%s", shortErr(err))
				return
			}
			if ok, _ := m["ok"].(bool); !ok {
				a.logf("找回地址失败：%s", str(m, "error", "未知错误"))
				return
			}
			if n, ok := m["active_assignments"].(float64); ok {
				if a.acct.Active != int(n) {
					a.acct.Active = int(n)
					a.requestAccount()
				}
			}
			u, _ := m["url"].(string)
			alive, _ := m["app_alive"].(bool)
			switch {
			case u != "" && alive:
				if u == a.serverURL && (manual || !a.connected) {
					a.forgetWay()
				}
				a.setServerURL(u, false)
				if saved, _ := m["token_saved"].(bool); saved && a.tokenStale {
					a.tokenStale = false
					a.flash("已从云端重新取得控制令牌")
				} else {
					a.logf("已从云端实例找回服务地址")
				}
				a.statusJob = nil
				a.requestStatus()
			case manual && a.acct.Active == 0:
				a.flash("账号下没有运行中的实例，点顶栏的「唤醒」申请一台")
			case manual:
				a.flash("实例在运行，后端没有应答。点「重新部署」会复用这台机器。")
			}
		})
	})
}

// noteAuth reacts to a refused control call: the token this PC holds is not the one the
// running server uses (it was redeployed from elsewhere), so fetch the current one.
func (a *App) noteAuth(err error) {
	if errors.Is(err, errUnauthorized) {
		a.tokenStale = true
		a.discover(false)
	}
}

func (a *App) touch() {
	url := a.serverURL
	if url == "" || !a.connected {
		return
	}
	a.once("touch", func() {
		st, err := a.server.Post(url, "/api/touch", map[string]any{})
		a.apply(func() {
			if url != a.serverURL {
				return
			}
			if err != nil {
				a.touchErr, a.touchLeft = shortErr(err), a.idleRemainingAt(a.now())
				if a.panes == nil { // asked from the tray: a toast would wait for a window
					a.notify("续时失败", a.touchErr)
				} else {
					a.flash("续时失败：" + a.touchErr)
				}
				a.noteAuth(err)
				return
			}
			a.touchErr = ""
			a.applyControlStatus(st)
			a.flash("已续时：闲置倒计时重新开始")
		})
	})
}

// webURL is where the chat page is: on this PC, or over Tailscale while only that reaches the
// model; "" with neither.
func (a *App) webURL() string {
	ts := a.tsURL.Get()
	switch {
	case ts != "" && (!a.localWorks() || !a.connected && a.access.Llama.OK && a.access.Llama.Base == ts):
		return ts
	case !a.localWorks():
		return ""
	}
	return a.localURL()
}

// localWorks: the address is open, and the server that runs, if any, is new enough to serve it.
func (a *App) localWorks() bool {
	return a.localErr == "" && !(a.reporting() && newerThan(localSince, a.status.ServerVersion))
}

const localSince = "1.5.0"

func (a *App) openWeb() {
	url := ui.Untrack(a.webURL)
	if _, _, online := a.servedModel(); !online || url == "" || a.releasing {
		// The tray can also request a chat before there is a model.
		if a.live {
			a.page = "dashboard"
			a.showWindow()
		}
		return
	}
	a.openURL(url)
}

func (a *App) openFolder(path string) { a.openURL(path) }

// openURL hands a URL or folder to the shell; tests record it instead.
func (a *App) openURL(u string) {
	if u == "" {
		return
	}
	a.opened = append(a.opened, u)
	if a.live {
		go func() { _ = mygo.Shell.OpenExternal(u) }()
	}
}

// switchTo loads id on :8081, replacing whatever runs there (the server stops it first).
func (a *App) switchTo(id string) {
	url := a.serverURL
	if a.loadOff() != "" || a.modelByID(id) == nil {
		return
	}
	doing := "正在加载 "
	a.fault = loadFault{}
	if from, name, online := a.servedModel(); online {
		doing = "正在切换到 "
		if m := a.modelByID(from); m != nil {
			name = m.Name
		}
		a.fault.fromID, a.fault.before = from, name
	}
	a.switching, a.switchAt, a.asking = id, a.now(), true
	a.flash(doing + a.modelName(id) + "，" + a.loadTime(id))
	ctx := a.ctxK * 1024
	hf, sha := a.hfToken, a.catalogSHA
	var push *catalogPush
	if a.listDiffers() || a.sending != nil {
		push = a.pushList()
	}
	if a.disableBackground {
		return
	}
	// An old machine's POST may still be in flight while a new one is
	// loading the same model. Only this request owns the pending state.
	started := a.switchAt
	go func() {
		if push != nil {
			<-push.done
			ready := false
			a.applyIf(func() bool {
				if a.switching != id || a.switchAt != started {
					return false
				}
				if push.err == nil && push.sha == sha && a.catalogSHA == sha && a.catalogErr == "" && url == a.serverURL && !a.releasing {
					ready = true
					return false
				}
				a.switching, a.asking, a.switchAt = "", false, time.Time{}
				why := "实例或清单已变化，请重新选择模型。"
				if push.err != nil {
					why = shortErr(push.err)
				}
				a.failLoad(id, "模型清单没有同步，未开始加载："+why)
				return true
			})
			if !ready {
				return
			}
		}
		st, err := a.server.Post(url, "/api/load_model", map[string]any{
			"model_id": id, "context_length": ctx, "hf_token": hf, "runners_sha": sha,
		})
		a.apply(func() {
			if a.switching != id || a.switchAt != started {
				return // already released
			}
			a.asking = false
			if url != a.serverURL {
				a.switching = ""
				return
			}
			if err != nil {
				a.switching, a.switchAt = "", time.Time{}
				a.failLoad(id, shortErr(err))
				a.noteAuth(err)
				return
			}
			a.lastModel = id
			_ = a.set.Set(map[string]any{"selectedModelID": id})
			a.applyControlStatus(st)
		})
	}()
}

func (a *App) unload(id string) {
	url := a.serverURL
	if url == "" || !a.connected {
		return
	}
	a.once("unload", func() {
		st, err := a.server.Post(url, "/api/unload_model", map[string]any{"model_id": id})
		a.apply(func() {
			if url != a.serverURL {
				return
			}
			if err != nil {
				a.unloadErr, a.unloadErrID = shortErr(err), id
				a.flash("卸载失败：" + a.unloadErr)
				a.noteAuth(err)
				return
			}
			a.unloadErr = ""
			a.applyControlStatus(st)
			a.flash("已卸载 " + a.modelName(id))
		})
	})
}

func (a *App) release() {
	if a.releasing {
		return
	}
	if a.grab != nil { // released first, it would only grab the next one
		a.grab.then = a.release
		a.stopGrab()
		return
	}
	a.releasing, a.releaseErr = true, ""
	a.updateTray()
	if a.waking {
		a.logf("等待本次唤醒结束后释放，避免遗漏正在分配的实例。")
		return
	}
	url := a.serverURL
	a.logf("正在释放全部云端实例…")
	if a.disableBackground {
		return
	}
	go func() {
		if url != "" {
			_, _ = a.server.Post(url, "/api/disconnect", map[string]any{})
		}
		m, err := a.bridge.RunJSON(90*time.Second, "stop_all")
		a.apply(func() { a.finishRelease(m, err); a.requestAccount() })
		a.refreshAccess()
	}()
}

func (a *App) finishRelease(m map[string]any, err error) {
	a.releasing = false
	defer a.updateTray()
	leave := a.leaveAfterRelease
	a.leaveAfterRelease = false
	if err != nil {
		a.failRelease("释放没成功", shortErr(err)+"。GPU 可能还在计费")
		return
	}
	if message := str(m, "error", ""); message != "" {
		a.failRelease("释放没成功", strings.TrimRight(message, "。.")+"。GPU 可能还在计费")
		return
	}
	active := num(m, "active_assignments", -1)
	if active < 0 || m["ok"] == false {
		a.failRelease("释放未确认", "没收到剩余实例数，GPU 可能还在计费")
		return
	}
	a.acct.Active = int(active)
	if burn := num(m, "burn_rate_hourly", -1); burn >= 0 {
		a.acct.Burn = burn
	}
	if b := num(m, "paid_balance", -1); b >= 0 {
		a.acct.Balance, a.acctAt = b, a.now()
	}
	if a.acct.Active > 0 {
		a.failRelease("释放未完成", fmt.Sprintf("仍有 %d 台实例，每小时扣 %.2f CU", a.acct.Active, a.acct.Burn))
		return
	}
	a.retireRuntime()
	a.refreshMagpiePlugin()
	a.flash("已释放全部实例，当前扣费 0.00 CU/h")
	if leave {
		a.leave()
	}
}

func (a *App) retireRuntime() {
	a.setServerURL("", false)
	a.acctAt = a.now()
	a.acct.Burn, a.acct.Endpoint, a.acct.Accel, a.acct.OtherEndpoints = 0, "", "", nil
	a.gotAt, a.reminder = time.Time{}, reminder{}
	a.fault, a.releaseErr = loadFault{}, ""
	a.askQuit.Set(false)
	a.askQuitAll.Set(false)
}

func (a *App) wake() { a.startWake(nil) }

// startWake wakes the remembered GPU; with grab, it asks until Colab has one.
func (a *App) startWake(grab *grabRun) {
	if a.waking || a.releasing {
		return
	}
	if (a.connected || a.acct.Active > 0) && a.machine() == "" {
		a.requestAccount()
		a.flash("正在确认计费中的实例，稍后再试。")
		return
	}
	a.waking, a.grab = true, grab
	a.wakeAt, a.wakeStage, a.wakeLine, a.wakeErr = a.now(), 0, "", ""
	a.fault, a.releaseErr = loadFault{}, ""
	a.redeploying = a.acct.Active > 0
	gpu := a.gpu
	if a.redeploying && slices.Contains(gpuChoices, a.acct.Accel) {
		gpu = a.acct.Accel // another type would give this machine back first
	}
	a.wakeGPU = gpu
	args := a.wakeArgs(gpu, grab != nil)
	if grab == nil {
		args[0] = "wake_start"
		args = append(args, "--expect-endpoint="+a.machine())
		a.logf("开始唤醒 Colab %s 实例并部署后端…", gpu)
	} else {
		a.logf("开始抢 Colab %s：没有空闲机器就一直申请…", gpu)
	}
	a.followWake("", args)
}

// An id joins a running worker. Only a new request has arguments.
func (a *App) followWake(id string, args []string) {
	a.updateTray()
	if a.disableBackground {
		return
	}
	grab := a.grab
	go func() {
		// A failed wake exits non-zero after printing WAKE_ERROR; the exit status then only
		// repeats what the user was already told.
		reported := false
		accountRequested := false
		var firstStatus <-chan struct{}
		on := func(at time.Time, line string) {
			a.apply(func() {
				a.past = a.now().Sub(at) > 10*time.Minute // read again by a window opened since: no news
				defer func() { a.past = false }()
				switch {
				case strings.HasPrefix(line, "WAKE_GRAB:"):
					a.noteGrab(at, line)
				case strings.HasPrefix(line, "WAKE_MACHINE:"):
					active := a.acct.Active
					a.gotMachine(strings.TrimPrefix(line, "WAKE_MACHINE:"))
					if a.grab != nil && a.grab.then == nil {
						a.grabbed()
					}
					if active != a.acct.Active {
						a.requestAccount()
						accountRequested = true
					}
				case strings.HasPrefix(line, "WAKE_URL:"):
					a.setServerURL(strings.TrimSpace(strings.TrimPrefix(line, "WAKE_URL:")), false)
					firstStatus = a.requestStatus()
					a.wakeStage, a.wakeLine = len(wakeStages)-1, "后端已就绪"
					a.logf("后端已就绪")
					if grab == nil { // a machine that was grabbed has had its word
						a.finished(a.wakeGPU+" 已就绪", "机器已经开始计费，现在可以加载模型。")
					}
				case strings.HasPrefix(line, "WAKE_ERROR:"):
					reported = true
					why := strings.TrimSpace(strings.TrimPrefix(line, "WAKE_ERROR:"))
					if grab != nil && why == grabStopped {
						a.flash(why) // also when the bridge was told from elsewhere
						return
					}
					a.wakeErr = why
					if a.grab != nil && a.grab.stopping {
						a.notify("抢机器已停止", why)
					} else if a.grab != nil {
						a.notify("没抢到 "+a.wakeGPU, why)
					} else {
						a.notify("唤醒失败", why)
					}
				default:
					a.logf("%s", strings.TrimSpace(strings.TrimPrefix(line, "WAKE_LOG:")))
					// The card shows the wake's own progress lines. Whatever else the process
					// prints (warnings, a traceback) is for the log alone.
					if shown := cleanWakeLine(line); strings.HasPrefix(line, "WAKE_LOG:") || wakeStageOf(shown) >= 0 {
						a.noteWake(shown)
					}
				}
			})
		}
		var err error
		if id == "" {
			id, err = a.startWorker(grab, args)
		}
		if err == nil {
			err = followGrab(a.paths.Grab, id, on)
		}
		// Connect before the wake is called done, so the window goes from the wake's last
		// stage to the connected server without showing "no instance" in between.
		if firstStatus == nil && err == nil {
			a.onMain(func() { firstStatus = a.requestStatus() })
		}
		if firstStatus != nil {
			<-firstStatus
		}
		a.apply(func() {
			g := a.grab
			a.waking, a.grab = false, nil
			a.askQuitGrab.Set(false)
			if a.acct.Active == 0 {
				a.askQuitAll.Set(false)
			}
			if id != "" {
				a.grabSeen = id
				_ = a.set.Set(map[string]any{"grabSeen": id})
			}
			if !accountRequested || err != nil {
				a.requestAccount()
			}
			a.updateTray()
			if err != nil && !reported {
				a.wakeErr = err.Error()
				a.notify("唤醒失败", a.wakeErr)
			}
			if a.releasing {
				a.releasing = false
				a.release()
			} else if g != nil && g.then != nil {
				g.then()
			}
		})
	}()
}

// gotMachine takes note of the machine a wake works on: from here on it bills, and what is
// chosen for it is about this one.
func (a *App) gotMachine(line string) {
	var m struct{ Endpoint, Accel string }
	if json.Unmarshal([]byte(line), &m) != nil || m.Endpoint == "" {
		return
	}
	a.acct.Active, a.acct.Endpoint, a.acct.Accel = max(1, a.acct.Active), m.Endpoint, m.Accel
	a.gotAt = a.now()
	a.keep = readKeep(a.paths.Keep)
	a.updateTray()
}

func (a *App) setGPU(g string) {
	a.gpu = g
	_ = a.set.Set(map[string]any{"wakeGPUChoiceV2": g})
}

func (a *App) setTheme(name string) {
	if name == a.themeName {
		return
	}
	a.themeName = name
	a.wear()
	_ = a.lookChanged()
}

// Only the settings write waits for a pause between clicks.
func (a *App) lookChanged() error {
	if !a.live {
		return a.settleLook()
	}
	if a.lookLater != nil {
		a.lookLater.Stop()
	}
	a.lookLater = time.AfterFunc(500*time.Millisecond, func() {
		a.onMain(func() {
			if err := a.settleLook(); err != nil {
				a.flash("外观没有保存：" + err.Error())
			}
		})
	})
	return nil
}

func (a *App) settleLook() error {
	return a.set.Set(map[string]any{"consoleTheme": a.themeName, "appearance": a.dressed})
}

func readGroupSet(m map[string]any, key string) map[string]bool {
	out := map[string]bool{}
	raw, ok := m[key].([]any)
	if !ok {
		return out
	}
	for _, item := range raw {
		v, ok := item.(string)
		if !ok || strings.TrimSpace(v) == "" {
			continue
		}
		// Unknown-base groups are keyed as " " + m.ID (case-sensitive, leading space);
		// known-base groups are lowercased repo names.
		if strings.HasPrefix(v, " ") {
			out[v] = true
		} else {
			out[strings.ToLower(strings.TrimSpace(v))] = true
		}
	}
	return out
}

func readStringSet(m map[string]any, key string) map[string]bool {
	out := map[string]bool{}
	for _, v := range strSlice(m, key) {
		out[v] = true
	}
	return out
}

func readStringList(m map[string]any, key string) []string {
	var out []string
	seen := map[string]bool{}
	for _, v := range strSlice(m, key) {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

func readGroupOrder(m map[string]any, key string) []string {
	raw, ok := m[key].([]any)
	if !ok {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, item := range raw {
		v, ok := item.(string)
		if !ok || strings.TrimSpace(v) == "" {
			continue
		}
		if !strings.HasPrefix(v, " ") {
			v = strings.ToLower(strings.TrimSpace(v))
		}
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

func (a *App) saveGroupSet(key string, set map[string]bool) {
	// A pin or restore reads the new order or hidden count inside the
	// same action, before changed signals the next revision.
	a.rail = nil
	keys := make([]string, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	_ = a.set.Set(map[string]any{key: keys})
}

func (a *App) saveStringList(key string, list []string) {
	a.rail = nil
	if list == nil {
		list = []string{}
	}
	_ = a.set.Set(map[string]any{key: list})
}

func (a *App) groupFolded(key string) bool { return a.folded[key] }

func (a *App) toggleGroup(key string) {
	if a.folded == nil {
		a.folded = map[string]bool{}
	}
	if a.folded[key] {
		delete(a.folded, key)
	} else {
		a.folded[key] = true
	}
	a.saveGroupSet("collapsedGroups", a.folded)
}

func (a *App) modelActive(m Model) bool {
	return a.running(m) || a.loadingID() == m.ID
}

func (a *App) groupActive(g modelGroup) bool {
	return slices.ContainsFunc(g.Models, a.modelActive)
}

func (a *App) cannotHideModel(m Model) string {
	if a.loadingID() == m.ID {
		return "正在装载中，稍后再隐藏"
	}
	if a.running(m) {
		return "正在运行中，先切换别的模型再隐藏"
	}
	return ""
}

func (a *App) cannotHide(g modelGroup) string {
	for _, m := range g.Models {
		if why := a.cannotHideModel(m); why != "" {
			return why
		}
	}
	return ""
}

func (a *App) groupHidden(key string) bool { return a.hidden[key] }

func (a *App) modelHidden(id string) bool { return a.hiddenModels[id] }

func (a *App) setGroupHidden(key string, hide bool) {
	if a.hidden == nil {
		a.hidden = map[string]bool{}
	}
	if hide {
		a.hidden[key] = true
	} else {
		delete(a.hidden, key)
	}
	a.saveGroupSet("hiddenGroups", a.hidden)
	if !hide && !a.hasHiddenInRail() {
		a.hiddenOpen = false
	}
}

func (a *App) hideGroup(g modelGroup) {
	if a.cannotHide(g) != "" {
		return
	}
	a.setGroupHidden(g.Key, true)
	a.say("已隐藏 "+g.label(), func() { a.setGroupHidden(g.Key, false) })
}

func (a *App) setModelHidden(id string, hide bool) {
	if a.hiddenModels == nil {
		a.hiddenModels = map[string]bool{}
	}
	if hide {
		a.hiddenModels[id] = true
	} else {
		delete(a.hiddenModels, id)
	}
	a.saveGroupSet("hiddenModels", a.hiddenModels)
	if !hide && !a.hasHiddenInRail() {
		a.hiddenOpen = false
	}
}

func (a *App) hideModel(m Model) {
	if a.cannotHideModel(m) != "" {
		return
	}
	a.setModelHidden(m.ID, true)
	a.say("已隐藏 "+m.Name, func() { a.setModelHidden(m.ID, false) })
}

func (a *App) groupPinned(key string) bool { return a.pinnedGroups[key] }

func (a *App) modelPinned(id string) bool { return a.pinnedModels[id] }

func (a *App) setGroupPinned(key string, pin bool) {
	if a.pinnedGroups == nil {
		a.pinnedGroups = map[string]bool{}
	}
	if pin {
		a.pinnedGroups[key] = true
	} else {
		delete(a.pinnedGroups, key)
	}
	a.saveGroupSet("pinnedGroups", a.pinnedGroups)
}

// elevateGroup / elevateModel lift the moving item above its siblings immediately so it
// flies over them along springApple, touch down softly near arrival (phase 2), and release
// its top ZIndex only after the glide has cleared every sibling (phase 0).
const (
	flyTouchdown = 340 * time.Millisecond
	flyFinish    = 580 * time.Millisecond
)

func (a *App) startFlight(groupKey, modelID string) {
	a.flyGen++
	gen := a.flyGen
	a.flyingGroup, a.flyingModel, a.flyPhase = groupKey, modelID, 1
	if !a.disableBackground {
		time.AfterFunc(flyTouchdown, func() {
			a.apply(func() {
				if a.flyGen == gen {
					a.flyPhase = 2
				}
			})
		})
		time.AfterFunc(flyFinish, func() {
			a.apply(func() {
				if a.flyGen == gen {
					a.flyingGroup, a.flyingModel, a.flyPhase = "", "", 0
				}
			})
		})
	}
}

func (a *App) elevateGroup(key string) { a.startFlight(key, "") }

func (a *App) elevateModel(id string) { a.startFlight("", id) }

func (a *App) settleFlight() {
	a.flyGen++
	a.flyingGroup, a.flyingModel, a.flyPhase = "", "", 0
}

func (a *App) visibleModelIndex(id string) int {
	for _, g := range a.visibleGroups() {
		if i := slices.IndexFunc(g.Models, func(m Model) bool { return m.ID == id }); i >= 0 {
			return i
		}
	}
	return -1
}

func (a *App) toggleGroupPin(key string) {
	pin := !a.groupPinned(key)
	before := slices.IndexFunc(a.visibleGroups(), func(g modelGroup) bool { return g.Key == key })
	a.setGroupPinned(key, pin)
	after := slices.IndexFunc(a.visibleGroups(), func(g modelGroup) bool { return g.Key == key })
	if pin && before >= 0 && after >= 0 && after != before {
		a.elevateGroup(key)
	}
}

func (a *App) setModelPinned(id string, pin bool) {
	if a.pinnedModels == nil {
		a.pinnedModels = map[string]bool{}
	}
	if pin {
		a.pinnedModels[id] = true
	} else {
		delete(a.pinnedModels, id)
	}
	a.saveGroupSet("pinnedModels", a.pinnedModels)
}

func (a *App) toggleModelPin(id string) {
	pin := !a.modelPinned(id)
	before := a.visibleModelIndex(id)
	a.setModelPinned(id, pin)
	after := a.visibleModelIndex(id)
	if pin && before >= 0 && after >= 0 && after != before {
		a.elevateModel(id)
	}
}

// orderedGroups returns all groups with pinned groups first, then custom groupOrder,
// and within each group pinned models first, then custom modelOrder.
func (a *App) orderedGroups() []modelGroup {
	base := groupModels(a.catalog)
	mRank := make(map[string]int, len(a.modelOrder))
	for i, id := range a.modelOrder {
		mRank[id] = i
	}
	for i := range base {
		slices.SortStableFunc(base[i].Models, func(x, y Model) int {
			px, py := a.modelPinned(x.ID), a.modelPinned(y.ID)
			if px != py {
				if px {
					return -1
				}
				return 1
			}
			rx, okX := mRank[x.ID]
			ry, okY := mRank[y.ID]
			switch {
			case okX && okY:
				return rx - ry
			case okX:
				return -1
			case okY:
				return 1
			default:
				return 0
			}
		})
	}
	gRank := make(map[string]int, len(a.groupOrder))
	for i, k := range a.groupOrder {
		gRank[k] = i
	}
	slices.SortStableFunc(base, func(x, y modelGroup) int {
		px, py := a.groupPinned(x.Key), a.groupPinned(y.Key)
		if px != py {
			if px {
				return -1
			}
			return 1
		}
		rx, okX := gRank[x.Key]
		ry, okY := gRank[y.Key]
		switch {
		case okX && okY:
			return rx - ry
		case okX:
			return -1
		case okY:
			return 1
		default:
			return 0
		}
	})
	return base
}

func (a *App) fullGroup(key string) modelGroup {
	for _, g := range a.groups() {
		if g.Key == key {
			return g
		}
	}
	return modelGroup{}
}

func (a *App) visibleGroup(key string) modelGroup {
	for _, g := range a.visibleGroups() {
		if g.Key == key {
			return g
		}
	}
	return modelGroup{}
}

type groupSlot struct {
	Key  string
	Name string
	Solo bool
}

func groupSlotKey(slot groupSlot) string {
	if slot.Solo {
		return "1:" + slot.Key
	}
	return "N:" + slot.Key
}

type hiddenModelItem struct {
	Group modelGroup
	Model Model
}

// Every card and the library read the same lists for one revision. Never
// edit them in place: ui.For can still hold the preceding revision's rows.
type railLists struct {
	all, visible, hidden []modelGroup
	hiddenModels         []hiddenModelItem
	slots                []groupSlot
}

func (a *App) lists() *railLists {
	if a.rail != nil {
		return a.rail
	}
	r := &railLists{all: a.orderedGroups()}
	r.visible = make([]modelGroup, 0, len(r.all))
	r.slots = make([]groupSlot, 0, len(r.all))
	for _, g := range r.all {
		hidden := a.groupHidden(g.Key)
		if hidden && !a.groupActive(g) {
			r.hidden = append(r.hidden, g)
			continue
		}
		// A hidden series in use surfaces whole, even its hidden versions.
		if len(a.hiddenModels) > 0 {
			kept := make([]Model, 0, len(g.Models))
			for _, m := range g.Models {
				if a.modelHidden(m.ID) && !a.modelActive(m) {
					r.hiddenModels = append(r.hiddenModels, hiddenModelItem{Group: g, Model: m})
				} else {
					kept = append(kept, m)
				}
			}
			if !hidden {
				g.Models = kept
			}
		}
		if len(g.Models) > 0 {
			r.visible = append(r.visible, g)
			// Keep the card mounted when versions reorder, so its rows glide.
			r.slots = append(r.slots, groupSlot{Key: g.Key, Name: g.Name, Solo: len(g.Models) == 1})
		}
	}
	a.rail = r
	return r
}

func (a *App) groups() []modelGroup        { return a.lists().all }
func (a *App) visibleGroups() []modelGroup { return a.lists().visible }

func (a *App) hasHiddenInRail() bool {
	r := a.lists()
	return len(r.hidden) > 0 || len(r.hiddenModels) > 0
}

// moveSliceItem moves src to dst's slot: before dst when dragging upward, after dst when downward.
func moveSliceItem(items []string, src, dst string) ([]string, bool) {
	if src == dst {
		return items, false
	}
	si := slices.Index(items, src)
	di := slices.Index(items, dst)
	if si < 0 || di < 0 {
		return items, false
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		if item == src {
			continue
		}
		if item == dst && si > di {
			out = append(out, src, item)
		} else if item == dst && si < di {
			out = append(out, item, src)
		} else {
			out = append(out, item)
		}
	}
	return out, true
}

// reorderGroup drags srcKey onto dstKey in the rail, adopting dstKey's pin partition if crossed.
func (a *App) reorderGroup(srcKey, dstKey string) {
	if srcKey == dstKey {
		return
	}
	all := a.groups()
	keys := make([]string, len(all))
	for i, g := range all {
		keys[i] = g.Key
	}
	next, ok := moveSliceItem(keys, srcKey, dstKey)
	if !ok {
		return
	}
	if a.groupPinned(srcKey) != a.groupPinned(dstKey) {
		a.setGroupPinned(srcKey, a.groupPinned(dstKey))
	}
	a.elevateGroup(srcKey)
	a.groupOrder = next
	a.saveStringList("groupOrder", a.groupOrder)
}

// canMoveGroup reports whether key can step by delta (-1 up, +1 down) within its visible pin partition.
func (a *App) canMoveGroup(key string, delta int) bool {
	vis := a.visibleGroups()
	i := slices.IndexFunc(vis, func(g modelGroup) bool { return g.Key == key })
	j := i + delta
	if i < 0 || j < 0 || j >= len(vis) {
		return false
	}
	return a.groupPinned(vis[i].Key) == a.groupPinned(vis[j].Key)
}

func (a *App) moveGroup(key string, delta int) {
	vis := a.visibleGroups()
	i := slices.IndexFunc(vis, func(g modelGroup) bool { return g.Key == key })
	j := i + delta
	if i < 0 || j < 0 || j >= len(vis) || a.groupPinned(vis[i].Key) != a.groupPinned(vis[j].Key) {
		return
	}
	a.reorderGroup(vis[i].Key, vis[j].Key)
}

// reorderModel drags srcID onto dstID inside groupKey, adopting dstID's pin partition if crossed.
func (a *App) reorderModel(groupKey, srcID, dstID string) {
	if srcID == dstID {
		return
	}
	g := a.fullGroup(groupKey)
	if len(g.Models) < 2 {
		return
	}
	ids := make([]string, len(g.Models))
	for i, m := range g.Models {
		ids[i] = m.ID
	}
	nextGroup, ok := moveSliceItem(ids, srcID, dstID)
	if !ok {
		return
	}
	if a.modelPinned(srcID) != a.modelPinned(dstID) {
		a.setModelPinned(srcID, a.modelPinned(dstID))
	}
	a.elevateModel(srcID)
	// Rebuild flat modelOrder preserving other groups' relative order and updating this group's order.
	inGroup := make(map[string]bool, len(nextGroup))
	for _, id := range nextGroup {
		inGroup[id] = true
	}
	var merged []string
	inserted := false
	for _, id := range a.modelOrder {
		if inGroup[id] {
			if !inserted {
				merged = append(merged, nextGroup...)
				inserted = true
			}
			continue
		}
		merged = append(merged, id)
	}
	if !inserted {
		merged = append(merged, nextGroup...)
	}
	a.modelOrder = merged
	a.saveStringList("modelOrder", a.modelOrder)
}

func (a *App) canMoveModel(groupKey, id string, delta int) bool {
	vg := a.visibleGroup(groupKey)
	i := slices.IndexFunc(vg.Models, func(m Model) bool { return m.ID == id })
	j := i + delta
	if i < 0 || j < 0 || j >= len(vg.Models) {
		return false
	}
	return a.modelPinned(vg.Models[i].ID) == a.modelPinned(vg.Models[j].ID)
}

func (a *App) moveModel(groupKey, id string, delta int) {
	vg := a.visibleGroup(groupKey)
	i := slices.IndexFunc(vg.Models, func(m Model) bool { return m.ID == id })
	j := i + delta
	if i < 0 || j < 0 || j >= len(vg.Models) || a.modelPinned(vg.Models[i].ID) != a.modelPinned(vg.Models[j].ID) {
		return
	}
	a.reorderModel(groupKey, vg.Models[i].ID, vg.Models[j].ID)
}

func (a *App) saveAccessURLs() {
	ts := strings.TrimSuffix(strings.TrimRight(strings.TrimSpace(a.tsURL.Peek()), "/"), "/v1")
	a.tsURL.Set(ts)
	if err := a.set.Set(map[string]any{"accessTailscaleURL": ts}); err != nil {
		a.tsErr = shortErr(err)
		a.logf("Tailscale 地址没有保存：%v", err)
	} else {
		a.tsErr = ""
		a.flash("已保存 Tailscale 地址")
	}
	a.invalidateModelAccess()
}

// ─── Derived values for the view ──────────────────────────────────────────────

// servedModel is what llama-server :8081 runs now: from the server's status, else the
// tailnet probe. The alias llama-server reports is the ground truth; an id the server
// guessed for an alias this console's list does not know (an older server did) is dropped.
func (a *App) servedModel() (id, alias string, online bool) {
	if a.loadingModel() {
		return "", "", false
	}
	if s := a.status; s != nil && s.LLM != nil && s.LLM.Online && a.connected {
		alias, id = s.LLM.Alias, s.LLM.ModelID
		if m := a.modelByAlias(alias); m != nil {
			id = m.ID
		} else if m := a.modelByID(id); m != nil && m.Alias != "" && alias != "" {
			id = ""
		}
		return id, alias, true
	}
	// A connected server probes :8081 on its own machine. When it says nothing serves, the
	// probe over the tailnet, up to ten seconds old, is not asked: it would call a model
	// that was just unloaded or released still online.
	if a.connected && a.status != nil && a.status.LLM != nil {
		return "", "", false
	}
	if a.access.Llama.OK && (a.connected || a.access.Llama.Base == a.tsURL.Peek() && a.access.Llama.Base != "") {
		alias = a.access.Llama.Alias
		if m := a.modelByAlias(alias); m != nil {
			id = m.ID
		}
		return id, alias, true
	}
	return "", "", false
}

func homeDir() string {
	if h, err := userHome(); err == nil {
		return h
	}
	return "."
}
