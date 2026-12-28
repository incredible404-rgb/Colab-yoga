package main

// The local address outlives the window. On Windows it is a process of its own: this same program,
// started with localFlag from a copy in the config folder, so that the console can restart, crash
// or be replaced while an agent goes on talking to the model. It ends itself once there is neither
// a console nor a machine. Elsewhere, and where that process cannot start, the console serves the
// address itself.

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"time"
)

const (
	localFlag = "--local-address"
	// localCare is where the process answers the console, not the clients.
	localCare   = "/.colab-yoga"
	localHeader = "X-Colab-Yoga-Local"
	localLinger = 10 * time.Minute // without a console and a machine, until it ends
)

//go:embed gateway.go
var gatewaySource []byte

//go:embed localaddress.go
var localSource []byte

//go:embed backend.go
var backendSource []byte

// localVersion changes with the code the process runs, and with no other: a new look of the window
// leaves it, and the conversations through it, in place.
var localVersion = func() string {
	sum := sha256.Sum256(bytes.Join([][]byte{gatewaySource, localSource, backendSource}, nil))
	return hex.EncodeToString(sum[:6])
}()

// localIdentity is what the process says of itself.
type localIdentity struct {
	Version string `json:"version"`
	AppDir  string `json:"app_dir"`
	Config  string `json:"config"`
	PID     int    `json:"pid"`
}

func identityOf(p Paths) localIdentity {
	return localIdentity{Version: localVersion, AppDir: p.AppDir, Config: p.ConfigDir, PID: os.Getpid()}
}

func (i localIdentity) serves(p Paths) bool {
	return i.Version == localVersion && samePath(i.AppDir, p.AppDir)
}

// ownerOf names a profile in a header: another user's console, or a trial's, commands its own only.
func ownerOf(p Paths) string {
	sum := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(p.ConfigDir))))
	return hex.EncodeToString(sum[:])
}

func samePath(a, b string) bool { return strings.EqualFold(filepath.Clean(a), filepath.Clean(b)) }

// consoleDoor is how the process reaches the console, for the agents' MCP requests.
type consoleDoor struct {
	Port int    `json:"port"`
	Key  string `json:"key"`
	PID  int    `json:"pid"`
}

func doorPath(p Paths) string { return filepath.Join(p.ConfigDir, "console_door.json") }

func readDoor(p Paths) (consoleDoor, bool) {
	var d consoleDoor
	b, err := os.ReadFile(doorPath(p))
	return d, err == nil && json.Unmarshal(b, &d) == nil && d.Port > 0 && d.Key != "" && pidAlive(d.PID)
}

// ─── The process ─────────────────────────────────────────────────────────────

// serveLocalAddress is the whole life of the process.
func serveLocalAddress(p Paths) error {
	b, s := &Bridge{p}, newServer(p.Token)
	var fetching atomic.Bool
	g := newGateway(b.findUpstream, s.token, func() {
		if fetching.CompareAndSwap(false, true) { // the token here is not the server's: have the bridge fetch it
			go func() {
				defer fetching.Store(false)
				_, _ = b.RunJSON(90*time.Second, "discover_url")
				time.Sleep(10 * time.Second)
			}()
		}
	})
	g.mcp = passToConsole(p)
	var ln net.Listener
	var err error
	for range 30 { // the one before it is closing
		if ln, err = g.listen(gatewayPort); err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil {
		return err
	}
	stop := make(chan struct{}, 1)
	srv := &http.Server{Handler: g.withCare(p, stop), ReadHeaderTimeout: 30 * time.Second}
	go func() {
		lonely := time.Time{}
		tick := time.NewTicker(time.Minute)
		for wanted := true; wanted; {
			select {
			case <-stop:
				wanted = false
			case now := <-tick.C:
				if readKeeper(p.Keeper).Alive || consoleAnswers(p) {
					lonely = time.Time{}
				} else if lonely.IsZero() {
					lonely = now
				} else if now.Sub(lonely) >= localLinger {
					wanted = false
				}
			}
		}
		// The port is free at once; answers under way are finished.
		ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
		defer cancel()
		_ = srv.Shutdown(ctx)
		os.Exit(0)
	}()
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	select {} // Shutdown ends the process
}

// withCare answers the console before the clients' requests are looked at. A page of any site can
// be made to send a request here, but not with this header: that takes a leave it does not get.
func (g *gateway) withCare(p Paths, stop chan<- struct{}) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, localCare) {
			g.ServeHTTP(w, r)
			return
		}
		if !g.mine(r.Host) || r.Header.Get(localHeader) == "" || r.Header.Get("Origin") != "" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet && r.Header.Get(localHeader) != ownerOf(p) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch r.Method + strings.TrimPrefix(r.URL.Path, localCare) {
		case "GET":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(identityOf(p))
		case "POST/forget":
			g.forget()
		case "POST/stop":
			select {
			case stop <- struct{}{}:
			default:
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
}

// passToConsole hands an agent's MCP request to the console, which is where its tools are.
func passToConsole(p Paths) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		d, ok := readDoor(p)
		if !ok {
			apiError(w, http.StatusServiceUnavailable, errNoConsole.Error())
			return
		}
		proxy := &httputil.ReverseProxy{
			Transport: directTransport,
			Rewrite: func(pr *httputil.ProxyRequest) {
				pr.SetURL(&url.URL{Scheme: "http", Host: fmt.Sprintf("127.0.0.1:%d", d.Port)})
				pr.Out.Header.Set(localHeader, d.Key)
			},
			ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
				apiError(w, http.StatusServiceUnavailable, errNoConsole.Error())
			},
		}
		proxy.ServeHTTP(w, r)
	}
}

var errNoConsole = errors.New("Colab-yoga 没有开着。打开它，再试一次。")

// directTransport is for this PC: the system's proxy has no part in it.
var directTransport = &http.Transport{Proxy: nil, DialContext: (&net.Dialer{Timeout: 2 * time.Second}).DialContext}

func consoleAnswers(p Paths) bool {
	d, ok := readDoor(p)
	if !ok {
		return false
	}
	req, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d", d.Port), nil)
	req.Header.Set(localHeader, d.Key)
	resp, err := (&http.Client{Transport: directTransport, Timeout: 3 * time.Second}).Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusMethodNotAllowed // serveMCP, behind the key
}

// ─── The console's side ──────────────────────────────────────────────────────

// openDoor lets the process in to serveMCP, by a key that only this user's files hold.
func (a *App) openDoor() error {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	key := rand.Text()
	b, _ := json.Marshal(consoleDoor{Port: ln.Addr().(*net.TCPAddr).Port, Key: key, PID: os.Getpid()})
	if err := os.WriteFile(doorPath(a.paths), b, 0o600); err != nil {
		ln.Close()
		return err
	}
	go func() {
		_ = (&http.Server{ReadHeaderTimeout: 30 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get(localHeader) != key {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			a.serveMCP(w, r)
		})}).Serve(ln)
	}()
	return nil
}

// careFor sends one request to whoever has the port. busy: somebody answers who is not ours.
func careFor(p Paths, port int, method, path string) (id localIdentity, busy bool, err error) {
	req, _ := http.NewRequest(method, fmt.Sprintf("http://127.0.0.1:%d%s%s", port, localCare, path), nil)
	req.Header.Set(localHeader, ownerOf(p))
	resp, err := (&http.Client{Transport: directTransport, Timeout: 3 * time.Second}).Do(req)
	if err != nil {
		var op *net.OpError
		return id, !(errors.As(err, &op) && op.Op == "dial"), err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if method == http.MethodGet && (json.Unmarshal(b, &id) != nil || id.Version == "") {
		return id, true, errors.New("another program")
	}
	return id, false, nil
}

var errPortTaken = fmt.Errorf("端口 %d 被其他程序占用。腾出端口后，Colab-yoga 会自动重试。", gatewayPort)

// ensureLocal has the process run, in the version of this console. Its answer under way is
// finished by the one it replaces.
func ensureLocal(p Paths, port int, start func() error) error {
	id, busy, err := careFor(p, port, http.MethodGet, "")
	switch {
	case err == nil && !samePath(id.Config, p.ConfigDir): // another user's, or a trial's with a profile of its own
		return errPortTaken
	case err == nil && id.serves(p):
		return nil
	case err == nil:
		if _, _, err := careFor(p, port, http.MethodPost, "/stop"); err != nil {
			return err
		}
	case busy:
		return errPortTaken
	}
	if err := start(); err != nil {
		return err
	}
	for range 80 {
		time.Sleep(100 * time.Millisecond)
		if id, _, err := careFor(p, port, http.MethodGet, ""); err == nil && id.serves(p) {
			return nil
		}
	}
	return errNotStarted
}

var errNotStarted = errors.New("本机地址的后台进程没有启动")

// startLocal starts the process from a copy, which leaves the installed program free to be replaced.
func startLocal(p Paths) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	dir := filepath.Join(p.ConfigDir, "local")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	program, err := os.ReadFile(self)
	if err != nil {
		return err
	}
	exe := filepath.Join(dir, "colab-yoga-local-"+localVersion+".exe")
	if have, err := os.ReadFile(exe); err != nil || !bytes.Equal(have, program) {
		old, _ := filepath.Glob(filepath.Join(dir, "colab-yoga-local-*"))
		for _, f := range old {
			_ = os.Remove(f) // one still in use stays until the next time
		}
		if err := os.WriteFile(exe, program, 0o755); err != nil && !fileExists(exe) {
			return err
		}
	}
	cmd := exec.Command(exe, localFlag, p.AppDir)
	cmd.Dir = p.ConfigDir
	return startDetached(cmd)
}

// openLocalAddress makes the address answer, and keeps it so. The window says who has the port
// when it cannot.
func (a *App) openLocalAddress() {
	a.gate.mcp = a.serveMCP
	if runtime.GOOS != "windows" || a.openDoor() != nil {
		if !a.serveLocalHere() {
			go a.retryLocalHere()
		}
		return
	}
	a.localApart.Store(true)
	go func() {
		for {
			err := ensureLocal(a.paths, gatewayPort, func() error { return startLocal(a.paths) })
			if err != nil && !errors.Is(err, errPortTaken) {
				a.localApart.Store(false)
				a.apply(func() { a.logf("%v（%s），改由这个窗口提供。", errNotStarted, shortErr(err)) })
				a.retryLocalHere()
				return
			}
			a.applyIf(func() bool {
				said := ""
				if err != nil {
					said = err.Error()
				}
				if said == a.localErr {
					return false
				}
				a.localErr = said
				a.invalidateModelAccess()
				if said != "" {
					a.logf("%s", said)
				}
				return true
			})
			time.Sleep(20 * time.Second)
		}
	}()
}

func (a *App) retryLocalHere() {
	for here := false; !here; {
		a.applyIf(func() bool {
			here = a.serveLocalHere()
			if here {
				a.invalidateModelAccess()
			}
			return here
		})
		if !here {
			time.Sleep(20 * time.Second)
		}
	}
}

// serveLocalHere is the address without a process of its own.
func (a *App) serveLocalHere() bool {
	ln, err := a.gate.listen(gatewayPort)
	if err != nil {
		if a.localErr == "" {
			a.localErr = errPortTaken.Error()
			a.logf("%s（%v）", a.localErr, err)
		}
		return false
	}
	a.localErr = ""
	go func() { _ = a.gate.serve(ln) }()
	return true
}

// forgetWay: the machine is another one, for the console and for the process.
func (a *App) forgetWay() {
	a.gate.forget()
	if a.localApart.Load() {
		go func() { _, _, _ = careFor(a.paths, gatewayPort, http.MethodPost, "/forget") }()
	}
}

// closeLocal ends the process where nothing is left to reach through it. Called on the way out.
func (a *App) closeLocal() {
	if a.localApart.Load() && a.acct.Known && a.acct.Active == 0 && !a.connected && !a.waking {
		_, _, _ = careFor(a.paths, gatewayPort, http.MethodPost, "/stop")
	}
}
