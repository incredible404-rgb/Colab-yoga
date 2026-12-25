//go:build windows && consolebench

// tools/bench/console.py builds this as main in a disposable, instrumented
// copy. The normal test binary has its own TestMain and never starts this loop.
package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type sample map[string]float64

// NAME.focus measures what NAME shows in a window that takes the keyboard and loses it.
var benchMode, benchFocus = strings.CutSuffix(os.Args[1], ".focus")

// keyboard follows the window's own activation, which the charts go by. IsFocused asks for
// the system's foreground window, and a private desktop has none.
var keyboard bool

func emit(v any) {
	if err := json.NewEncoder(os.Stdout).Encode(v); err != nil {
		panic(err)
	}
}

func ms(d time.Duration) float64 { return float64(d) / 1e6 }

// On Windows consecutive time.Now calls can be ~0.5 ms apart with no
// intermediate ticks. QPC resolves the sub-millisecond frame phases.
var kernel = syscall.NewLazyDLL("kernel32.dll")
var counter = kernel.NewProc("QueryPerformanceCounter")
var frequency = readClock(kernel.NewProc("QueryPerformanceFrequency"))
var origin = readClock(counter)
var epoch = time.Now()

func readClock(proc *syscall.LazyProc) int64 {
	var t int64
	if ok, _, err := proc.Call(uintptr(unsafe.Pointer(&t))); ok == 0 {
		panic(err)
	}
	return t
}

func now() time.Time {
	return epoch.Add(time.Duration(float64(readClock(counter)-origin) * 1e9 / float64(frequency)))
}

func benchTimer(name string) func() {
	at := now()
	return func() { startup[name] = ms(now().Sub(at)) }
}

var (
	ioMu         sync.Mutex
	counts       = sample{}
	startup      = sample{}
	frames       int
	shown, first time.Time
	// Read and written on the UI thread.
	gesture  [][3]float64
	start    time.Time
	received = make(chan struct{}, 1)
)

func benchCount(k string) {
	ioMu.Lock()
	counts[k]++
	ioMu.Unlock()
}

func snapshot() sample {
	ioMu.Lock()
	defer ioMu.Unlock()
	old := counts
	counts = sample{}
	return old
}

func benchRead(path string) ([]byte, error) {
	benchCount("read." + filepath.Base(path))
	return os.ReadFile(path)
}

func benchStat(path string) (os.FileInfo, error) {
	benchCount("stat." + filepath.Base(path))
	return os.Stat(path)
}

// Only the loopback server created by this run is reachable, including
// through access probes or redirects.
type localOnly struct {
	host string
	next http.RoundTripper
}

func (t localOnly) RoundTrip(r *http.Request) (*http.Response, error) {
	// When connected, the model probe goes to the console's fixed port.
	// Send it to the fixture too, never to the installed console.
	if r.URL.Host == "127.0.0.1:"+strconv.Itoa(gatewayPort) {
		r = r.Clone(r.Context())
		r.URL.Host, r.Host = t.host, t.host
	}
	if r.URL.Host != t.host || r.URL.Scheme != "http" || r.Method != "GET" {
		panic("unexpected request")
	}
	benchCount("GET" + r.URL.Path)
	response, err := t.next.RoundTrip(r)
	if err != nil || response.StatusCode != 200 {
		panic("fixture request failed")
	}
	return response, nil
}

func frame(begin, present, end time.Time) {
	frames++
	if first.IsZero() {
		first = end
	}
	if gesture != nil {
		gesture = append(gesture, [3]float64{ms(end.Sub(start)), ms(end.Sub(begin)), ms(end.Sub(present))})
	}
	if waitingFrame {
		waitingFrame = false
		mark("frame")
	}
}

// Poll timing and allocations run separately. ReadMemStats stops the world,
// so a timed run never takes a heap snapshot between steps.
type pollTrace struct {
	sample
	alloc  bool
	last   time.Time
	before runtime.MemStats
}

var trace *pollTrace
var waitingFrame bool

func mark(stage string) {
	p := trace
	if p == nil {
		return
	}
	if p.alloc {
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		p.sample[stage+".bytes"] = float64(m.TotalAlloc - p.before.TotalAlloc)
		p.sample[stage+".objects"] = float64(m.Mallocs - p.before.Mallocs)
		p.before = m
	} else {
		t := now()
		p.sample[stage] = ms(t.Sub(p.last))
		p.last = t
	}
	if stage == "frame" {
		trace = nil
		received <- struct{}{}
	}
}

func poll(a *App, n int) {
	for _, alloc := range []bool{false, true} {
		for range n {
			// Let charts, numeric transitions and queued redraws settle.
			time.Sleep(1150 * time.Millisecond)
			p := &pollTrace{sample: sample{}, alloc: alloc}
			// A poll starts off the UI thread. No run() or other producer
			// in this mode. The frame hook arms only after the update.
			if alloc {
				runtime.ReadMemStats(&p.before)
			}
			p.last = now()
			trace = p
			a.pollStatus(a.serverURL, nil)
			select {
			case <-received:
			case <-time.After(4 * time.Second):
				panic("no frame after poll")
			}
			total := sample{}
			for k, v := range p.sample {
				if !alloc {
					total["total"] += v
				} else if filepath.Ext(k) == ".bytes" {
					total["total.bytes"] += v
				} else {
					total["total.objects"] += v
				}
			}
			for k, v := range total {
				p.sample[k] = v
			}
			emit(map[string]any{"poll": p.sample})
		}
	}
}

func idle(a *App, phase string, seconds int) {
	time.Sleep(4 * time.Second) // includes the 3 s post-close trim
	for i := 0; i <= seconds; i++ {
		s := snapshot()
		mygo.RunOnMain(func() {
			if (a.win == nil) != (phase == "tray") || (a.win != nil && !a.win.IsVisible()) {
				panic("unexpected visibility")
			}
			if !a.acct.LoggedIn || a.connected != (a.serverURL != "") || a.failures != 0 {
				panic("fixture not ready")
			}
			if a.connected && (a.status.IsLoading != (benchMode == "loading") || a.status.LLM.Online != (benchMode == "online")) {
				panic("wrong status")
			}
			if benchFocus && a.win != nil && (keyboard != (phase == "front") || a.win.IsMinimized() != (phase == "minimized")) {
				panic("wrong focus: " + phase)
			}
			s["frames"] = float64(frames)
			s["bindings"] = float64(ui.BenchBindings())
			if i == 0 && a.win != nil {
				emit(map[string]any{"renderer": ui.BenchRenderer()})
			}
		})
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		s["heap"] = float64(m.HeapAlloc)
		s["alloc"] = float64(m.TotalAlloc)
		emit(map[string]any{"phase": phase, "sample": s, "i": i})
		if i < seconds {
			time.Sleep(time.Second)
		}
	}
}

// focus takes the console through every way of being out of the user's hands: another
// window has the keyboard while it still shows, it is minimized, it is only a tray icon.
func focus(a *App, seconds int) {
	mygo.RunOnMain(func() { a.win.Focus() })
	idle(a, "front", seconds)
	var other *mygo.Window
	mygo.RunOnMain(func() {
		other = mygo.NewWindow(mygo.WindowOptions{Title: "YogaBench other", Width: 240, Height: 160,
			SkipTaskbar: true, Content: ui.View(func() { ui.Text("other") })})
		other.Show()
		other.Focus()
	})
	idle(a, "behind", seconds)
	mygo.RunOnMain(func() { a.win.Minimize(); other.Focus() })
	idle(a, "minimized", seconds)
	mygo.RunOnMain(func() { a.win.Restore(); a.win.Focus() })
	idle(a, "front", 1) // it comes back
	mygo.RunOnMain(func() { other.Close(); a.win.Close() })
	idle(a, "tray", seconds)
}

func interactions(a *App, n int) {
	run := func(name string, d time.Duration, fn func()) {
		mygo.RunOnMain(func() {
			gesture = make([][3]float64, 0, 150)
			start = now()
			fn()
		})
		time.Sleep(d)
		mygo.RunOnMain(func() {
			if len(gesture) < 2 {
				panic(fmt.Sprintf("no animation: %s (%d frames)", name, len(gesture)))
			}
			emit(map[string]any{"action": name, "frames": gesture})
			gesture = nil
		})
	}
	for i := range n {
		dy := float64(160)
		if i%2 != 0 {
			dy = -dy
		}
		run("scroll", 750*time.Millisecond, func() { ui.BenchPointer(112, 360, dy) })
	}
	for i := range n {
		run("hover", 420*time.Millisecond, func() { ui.BenchHover([]string{"连接", "仪表盘"}[i%2]) })
	}
	for i := range n {
		name := "fold"
		if i%2 != 0 {
			name = "expand"
		}
		run(name, 780*time.Millisecond, func() { a.win.Update(func() { a.on(func() { a.toggleGroup("lab/group0") })() }) })
	}
	for range n / 2 {
		run("pin", 800*time.Millisecond, func() {
			a.win.Update(func() {
				a.on(func() { a.toggleGroupPin("lab/group1") })()
				if a.flyPhase != 1 {
					panic("pin did not fly")
				}
			})
		})
		a.win.Update(func() { a.on(func() { a.toggleGroupPin("lab/group1") })() })
		time.Sleep(800 * time.Millisecond)
	}
	for range n {
		run("sort", 800*time.Millisecond, func() {
			a.win.Update(func() {
				a.on(func() { a.moveGroup(a.visibleGroups()[1].Key, -1) })()
				if a.flyPhase != 1 {
					panic("sort did not fly")
				}
			})
		})
	}
	for i := range n {
		run("page", 1100*time.Millisecond, func() {
			ui.BenchClick([]string{"连接", "仪表盘"}[i%2])
			if a.page != []string{"connection", "dashboard"}[i%2] {
				panic("navigation did not reach its page")
			}
		})
	}
}

func main() {
	mode := benchMode
	n, err := strconv.Atoi(os.Args[2])
	if err != nil || n <= 0 {
		panic("invalid sample count")
	}
	home := os.Getenv("BENCH_HOME")
	p := findPaths()
	if home == "" || home != os.Getenv("USERPROFILE") || home != os.Getenv("LOCALAPPDATA") ||
		home != p.AppDir || p.ConfigDir != filepath.Join(home, "Colab-yoga") || len(p.Runners) != 3 {
		panic("not isolated")
	}
	host := "127.0.0.1:" + os.Getenv("BENCH_PORT")
	p.Python = os.Getenv("BENCH_PYTHON")
	t := now()
	a := newApp(p)
	startup["newApp"] = ms(now().Sub(t))
	// newGateway clones the standard *http.Transport. Fence all three
	// transports after construction, before any of them can issue a request.
	http.DefaultTransport = localOnly{host, &http.Transport{}}
	tailnet.Transport = localOnly{host, tailnet.Transport}
	a.gate.proxy.Transport = localOnly{host, a.gate.proxy.Transport}
	if len(a.catalog) != 12 || a.serverURL != "" && a.serverURL != "http://"+host {
		panic("wrong fixtures")
	}
	a.live = true
	a.setVersion(mygo.App.Version())
	if !a.updateOff {
		panic("updates enabled")
	}
	ui.BenchFrame = frame
	ui.BenchNow = now
	ui.BenchUpdated = func() {
		if trace != nil {
			mark("bindings")
			waitingFrame = true
		}
	}
	mygo.App.OnWindowAllClosed(func() {})
	mygo.App.WhenReady(func() {
		a.showWindow()
		a.win.OnFocus(func() { keyboard = true })
		a.win.OnBlur(func() { keyboard = false })
		// A native window can already be visible when NewWindow returns.
		if a.win.IsVisible() {
			shown = now()
		} else {
			a.win.OnShow(func() { shown = now() })
		}
		go func() {
			defer mygo.App.Quit()
			switch mode {
			case "check":
				time.Sleep(1200 * time.Millisecond)
				mygo.RunOnMain(func() { emit(map[string]any{"renderer": ui.BenchRenderer(), "visible": a.win.IsVisible()}) })
			case "cold":
				for {
					ready := false
					mygo.RunOnMain(func() { ready = !shown.IsZero() && !first.IsZero() })
					if ready {
						break
					}
					time.Sleep(time.Millisecond)
				}
				startup["show_ns"] = float64(shown.UnixNano())
				startup["content_ns"] = float64(first.UnixNano())
				emit(map[string]any{"cold": startup, "io": snapshot()})
			case "interaction", "poll":
				a.refreshAccount()
				a.pollStatus(a.serverURL, nil)
				time.Sleep(1500 * time.Millisecond)
				mygo.RunOnMain(func() {
					if !a.connected || !a.status.LLM.Online {
						panic("model offline")
					}
					emit(map[string]any{"renderer": ui.BenchRenderer()})
				})
				if mode == "interaction" {
					interactions(a, n)
				} else {
					poll(a, n)
				}
			case "offline", "online", "loading":
				go a.run()
				if file := os.Getenv("BENCH_PROFILE"); file != "" {
					time.Sleep(3 * time.Second)
					f, err := os.Create(file)
					if err != nil {
						panic(err)
					}
					if err := pprof.StartCPUProfile(f); err != nil {
						panic(err)
					}
					time.Sleep(time.Duration(n) * time.Second)
					pprof.StopCPUProfile()
					if err := f.Close(); err != nil {
						panic(err)
					}
					return
				}
				if benchFocus {
					focus(a, n)
					time.Sleep(300 * time.Millisecond)
					return
				}
				idle(a, "window", n)
				mygo.RunOnMain(func() { a.win.Close() })
				if os.Getenv("BENCH_FRONT") == "" {
					idle(a, "tray", n)
				}
				time.Sleep(300 * time.Millisecond) // let parent sample the final interval
			default:
				panic("unknown mode")
			}
		}()
	})
	if err := mygo.App.Run(); err != nil {
		panic(err)
	}
}
