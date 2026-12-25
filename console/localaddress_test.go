package main

import (
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func localProcess(t *testing.T, p Paths, handler func(*gateway, chan<- struct{}) http.Handler) (port int, stopped chan struct{}, srv *http.Server) {
	t.Helper()
	g := newGateway(func() (upstream, error) { return upstream{}, errors.New("没有实例。") }, func() string { return "" }, func() {})
	g.mcp = passToConsole(p)
	ln, err := g.listen(0)
	if err != nil {
		t.Fatal(err)
	}
	stopped = make(chan struct{}, 1)
	srv = &http.Server{Handler: handler(g, stopped)}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return ln.Addr().(*net.TCPAddr).Port, stopped, srv
}

// The console leaves a process of its own version alone, replaces another, and does not touch
// what is not its own.
func TestTheLocalAddressIsKept(t *testing.T) {
	p := Paths{ConfigDir: t.TempDir(), AppDir: "app"}
	care := func(p Paths) func(*gateway, chan<- struct{}) http.Handler {
		return func(g *gateway, stop chan<- struct{}) http.Handler { return g.withCare(p, stop) }
	}
	started := 0
	start := func() error { started++; return nil }

	port, stopped, _ := localProcess(t, p, care(p))
	if err := ensureLocal(p, port, start); err != nil || started != 0 {
		t.Errorf("the same one: %v, started %d", err, started)
	}
	if err := ensureLocal(Paths{ConfigDir: t.TempDir(), AppDir: "app"}, port, start); !errors.Is(err, errPortTaken) || len(stopped) != 0 {
		t.Errorf("another profile's: %v", err)
	}
	stranger, _, _ := localProcess(t, p, func(*gateway, chan<- struct{}) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "hello") })
	})
	if err := ensureLocal(p, stranger, start); !errors.Is(err, errPortTaken) || started != 0 {
		t.Errorf("another program's: %v", err)
	}
	// Another install's: it is told to stop, and the port is taken over.
	elsewhere := Paths{ConfigDir: p.ConfigDir, AppDir: "elsewhere"}
	port, stopped, srv := localProcess(t, elsewhere, care(elsewhere))
	err := ensureLocal(p, port, func() error {
		<-stopped
		srv.Close()
		g := newGateway(nil, nil, nil)
		ln, err := g.listen(port)
		if err == nil {
			next := &http.Server{Handler: g.withCare(p, make(chan struct{}, 1))}
			t.Cleanup(func() { next.Close() })
			go next.Serve(ln)
		}
		return err
	})
	if err != nil {
		t.Errorf("another version: %v", err)
	}
}

func TestPortConflictIsVisibleBeforeRentingAGPU(t *testing.T) {
	a := fakeApp(t)
	stateIdle(a)
	a.tsURL.Set("")
	a.localErr = errPortTaken.Error()
	for _, name := range []string{"网页对话", "OpenAI 兼容 API"} {
		row := wayInNamed(t, a, name)
		last := row.actions[len(row.actions)-1]
		if row.state != "down" || last.off == nil || last.off() != a.localErr {
			t.Errorf("%s: offered another program's address before wake", name)
		}
	}
	a.localErr = ""
	if w := wayInNamed(t, a, "OpenAI 兼容 API"); w.state != "idle" || w.actions[0].off != nil && w.actions[0].off() != "" {
		t.Error("cannot configure an agent after the port came back")
	}
}

// An agent's MCP request reaches the console through the process, and nobody else's does.
func TestAgentsReachTheConsoleThroughTheProcess(t *testing.T) {
	a := fakeApp(t)
	port, stopped, _ := localProcess(t, a.paths, func(g *gateway, stop chan<- struct{}) http.Handler { return g.withCare(a.paths, stop) })
	base := "http://127.0.0.1:" + strconv.Itoa(port)
	post := func(url string, header ...string) (int, string) {
		r, _ := http.NewRequest("POST", url, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
		for i := 0; i < len(header); i += 2 {
			r.Header.Set(header[i], header[i+1])
		}
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, message(t, resp)
	}
	if code, m := post(base + mcpPath); code != 503 || !strings.Contains(m, "没有开着") {
		t.Errorf("no console: %d %s", code, m)
	}
	if checkAgentMCP(base) == "" {
		t.Fatal("MCP passed without a console")
	}
	if err := a.openDoor(); err != nil {
		t.Fatal(err)
	}
	if code, m := post(base + mcpPath); code != 200 || !strings.Contains(m, `"result"`) {
		t.Errorf("%d %s", code, m)
	}
	if issue := checkAgentMCP(base); issue != "" {
		t.Fatal(issue)
	}
	d, _ := readDoor(a.paths)
	if code, _ := post("http://127.0.0.1:" + strconv.Itoa(d.Port)); code != 403 {
		t.Errorf("the console's own door, without the key: %d", code)
	}
	if code, _ := post(base+localCare+"/stop", "Origin", "https://evil.example", localHeader, ownerOf(a.paths)); code != 403 || len(stopped) != 0 {
		t.Errorf("a page stops it: %d", code)
	}
	if code, _ := post(base + localCare + "/stop"); code != 403 || len(stopped) != 0 {
		t.Errorf("without the header: %d", code)
	}
	if code, _ := post(base+localCare+"/stop", localHeader, ownerOf(Paths{ConfigDir: "another user's"})); code != 403 || len(stopped) != 0 {
		t.Errorf("another user's console stops it: %d", code)
	}
	if code, _ := post(base+localCare+"/stop", localHeader, ownerOf(a.paths)); code != 200 || len(stopped) != 1 {
		t.Errorf("the console stops it: %d", code)
	}
	if !consoleAnswers(a.paths) || consoleAnswers(Paths{ConfigDir: filepath.Join(t.TempDir(), "none")}) {
		t.Error("whether a console is there")
	}
}

// Replacing the process cuts no answer: the port is free at once, the stream goes on to its end.
func TestAnAnswerOutlivesTheProcessThatIsReplaced(t *testing.T) {
	next := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, "one ")
		w.(http.Flusher).Flush()
		<-next
		io.WriteString(w, "two")
	}))
	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	go srv.Config.Shutdown(t.Context())
	for range 100 {
		ln, err := net.Listen("tcp", srv.Listener.Addr().String())
		if err == nil {
			ln.Close()
			close(next)
			if b, err := io.ReadAll(resp.Body); err != nil || string(b) != "one two" {
				t.Errorf("%q %v", b, err)
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the port stays taken")
}
