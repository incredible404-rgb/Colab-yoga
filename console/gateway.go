package main

// The local address. Whatever machine serves today, the web chat and the API are at
// http://127.0.0.1:3427 on this PC: the console passes every request on through the port proxy
// Colab itself has for a runtime, to the server's /llm/, which hands it to the model. Neither a
// tailnet nor anybody else's tunnel is needed, and an agent is set up once.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/netproxy"
)

const (
	gatewayPort = 3427
	// localModel is a name an agent can keep: one model serves at a time, whatever it is asked for.
	localModel = "colab"
	// localKey is for clients that insist on a key. The address answers this PC only and asks for none.
	localKey = "colab-yoga"

	upstreamSpare = 5 * time.Minute  // a pass is renewed this long before it ends
	upstreamRetry = 5 * time.Second  // after a failure it is asked for again no sooner than this,
	upstreamRest  = 30 * time.Second // twice as long after each, up to this: every question starts the bridge
)

// serverMark is a header of every answer of the server: without it, the answer is the proxy's own.
const serverMark = "X-Colab-Yoga"

const tokenHeader = "X-Colab-Yoga-Token"

// streamPush is what the server adds after each event to have Colab's proxy hand it on at once.
var streamPush = append(append([]byte(":"), bytes.Repeat([]byte(" "), 4096)...), '\n', '\n')

// upstream is where the machine's server answers through Colab's port proxy, and the pass for it.
type upstream struct {
	url     *url.URL
	pass    string
	expires time.Time
}

type gateway struct {
	find    func() (upstream, error) // asks the bridge
	token   func() string            // the server's own
	refused func()                   // hears that the server refused the token
	mcp     http.HandlerFunc         // answers at mcpPath, by the console itself
	now     func() time.Time
	proxy   *httputil.ReverseProxy
	addr    string // the host:port it answers at

	mu      sync.Mutex // never held while the bridge is asked: the window's thread takes it too
	up      upstream
	failed  error
	triedAt time.Time
	doubt   bool          // nothing answered the last time: it may lead to a machine that is gone
	losses  int           // questions in a row that did not bring an answer from the server
	asking  chan struct{} // closed when the question under way is answered; nil when there is none
	epoch   int           // counts forget: an answer to a question from before it is dropped
}

func newGateway(find func() (upstream, error), token func() string, refused func()) *gateway {
	g := &gateway{find: find, token: token, refused: refused, now: time.Now}
	transport := netproxy.Transport() // Google is behind the system's proxy for many
	transport.ResponseHeaderTimeout = 0
	transport.DisableCompression = true // answers pass as they are
	transport.MaxIdleConnsPerHost = 16
	g.proxy = &httputil.ReverseProxy{Transport: transport, FlushInterval: -1,
		Rewrite: g.rewrite, ModifyResponse: g.answered, ErrorHandler: g.failedToPass}
	return g
}

// listen opens the local address, for this PC alone.
func (g *gateway) listen(port int) (net.Listener, error) {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err == nil {
		g.addr = ln.Addr().String()
	}
	return ln, err
}

func (g *gateway) serve(ln net.Listener) error {
	return (&http.Server{Handler: g, ReadHeaderTimeout: 30 * time.Second}).Serve(ln)
}

// forget drops the way to a machine: it was released, or another one woke.
func (g *gateway) forget() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.epoch++
	g.up, g.failed, g.triedAt, g.doubt, g.losses = upstream{}, nil, time.Time{}, false, 0
}

// lost: nothing answered at the end of the way. It is asked for again, but not at every request: a
// server that is down or being deployed comes back at the same one, which serves until then.
func (g *gateway) lost() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.doubt = true
}

// reached: the server itself answered.
func (g *gateway) reached() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.doubt, g.losses = false, 0
}

// way is the way to the machine, asked for when there is none yet. One whose pass is about to end
// still serves while the next is asked for.
func (g *gateway) way(ctx context.Context) (upstream, error) {
	for {
		g.mu.Lock()
		now := g.now()
		left := g.up.expires.Sub(now)
		rest := min(upstreamRetry<<min(max(g.losses-1, 0), 8), upstreamRest)
		resting := (g.failed != nil || g.doubt) && now.Sub(g.triedAt) < rest
		if g.asking == nil && !resting && (g.up.url == nil || left < upstreamSpare || g.doubt) {
			g.asking = make(chan struct{})
			go g.ask(g.epoch, g.asking)
		}
		up, failed, asking := g.up, g.failed, g.asking
		usable := up.url != nil && left > 0 && !(g.doubt && asking != nil)
		g.mu.Unlock()
		if usable {
			return up, nil
		}
		if asking == nil {
			return upstream{}, failed
		}
		select {
		case <-asking:
		case <-ctx.Done():
			return upstream{}, ctx.Err()
		}
	}
}

// ask puts the question to the bridge, one at a time.
func (g *gateway) ask(epoch int, done chan struct{}) {
	up, err := g.find()
	g.mu.Lock()
	defer g.mu.Unlock()
	if epoch == g.epoch {
		g.triedAt, g.failed = g.now(), err
		if err != nil || g.doubt {
			g.losses++
		}
		if err == nil || g.doubt {
			g.up = up // none, when what was in doubt is not there any more
		}
		g.doubt = false
	}
	g.asking = nil
	close(done)
}

// findUpstream asks the bridge for the way to the machine.
func (b *Bridge) findUpstream() (upstream, error) {
	m, err := b.RunJSON(60*time.Second, "gateway")
	if err != nil {
		return upstream{}, err
	}
	if ok, _ := m["ok"].(bool); !ok {
		return upstream{}, errors.New(str(m, "error", "找不到云端实例。"))
	}
	u, err := url.Parse(str(m, "url", ""))
	if err != nil || u.Host == "" {
		return upstream{}, errors.New("Colab 没有给出实例的地址。")
	}
	life := time.Duration(num(m, "expires_in", 0) * float64(time.Second))
	return upstream{url: u, pass: str(m, "pass", ""), expires: time.Now().Add(life)}, nil
}

// openLocalAddress starts the gateway. Without its port there is no local address, and the
// window says who may have it.
func (a *App) openLocalAddress() {
	a.gate.mcp = a.serveMCP
	ln, err := a.gate.listen(gatewayPort)
	if err != nil {
		a.localErr = fmt.Sprintf("端口 %d 被别的程序占着，本机地址用不了。关掉那个程序，再重新打开 Colab-yoga。", gatewayPort)
		a.logf("%s（%v）", a.localErr, err)
		return
	}
	go func() { _ = a.gate.serve(ln) }()
}

// localURL is the address on this PC of whatever machine serves.
func (a *App) localURL() string { return fmt.Sprintf("http://127.0.0.1:%d", gatewayPort) }

// isRuntime: the address is one of Colab's own for a machine.
func isRuntime(address string) bool {
	u, err := url.Parse(address)
	return err == nil && strings.HasSuffix(u.Hostname(), ".colab.dev")
}

// controlVia sends the console's own requests to the server the same way. A server from before
// 1.5 has a tunnel of its own, by whose address it is asked directly.
type controlVia struct{ g *gateway }

func (c controlVia) RoundTrip(r *http.Request) (*http.Response, error) {
	if !isRuntime(r.URL.String()) {
		return c.g.proxy.Transport.RoundTrip(r)
	}
	up, err := c.g.way(r.Context())
	if err != nil {
		return nil, err
	}
	out := r.Clone(r.Context())
	out.URL.Scheme, out.URL.Host, out.Host = up.url.Scheme, up.url.Host, ""
	out.Header.Set(tokenHeader, c.g.token())
	out.Header.Set("X-Colab-Runtime-Proxy-Token", up.pass)
	resp, err := c.g.proxy.Transport.RoundTrip(out)
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			c.g.lost()
		}
		return nil, err
	}
	if resp.Header.Get(serverMark) == "" { // the proxy's own word: nothing is behind it
		resp.Body.Close()
		c.g.lost()
		return nil, errLostServer
	}
	c.g.reached()
	return resp, nil
}

type wayKey struct{}

func (g *gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !g.mine(r.Host) { // a page elsewhere whose name was made to point here (DNS rebinding)
		apiError(w, http.StatusForbidden, "This address answers only as "+g.addr+".")
		return
	}
	if origin := r.Header.Get("Origin"); origin == "" {
		// Without one, the browser still tells where a request comes from. Another site may link to
		// the chat page; it may not have the browser fetch or open anything else here.
		if site := r.Header.Get("Sec-Fetch-Site"); (site == "cross-site" || site == "same-site") &&
			!(r.Method == http.MethodGet && r.URL.Path == "/" && r.Header.Get("Sec-Fetch-Mode") == "navigate") {
			apiError(w, http.StatusForbidden, "Pages of other sites may not use this address.")
			return
		}
	} else {
		if !trustedOrigin(origin) {
			apiError(w, http.StatusForbidden, "Pages of other sites may not use this address.")
			return
		}
		h := w.Header()
		h.Set("Access-Control-Allow-Origin", origin)
		h.Set("Vary", "Origin")
		if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
			h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE")
			h.Set("Access-Control-Allow-Headers", r.Header.Get("Access-Control-Request-Headers"))
			h.Set("Access-Control-Max-Age", "600")
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	if r.URL.Path == mcpPath && g.mcp != nil {
		g.mcp(w, r)
		return
	}
	up, err := g.way(r.Context())
	if err != nil {
		apiError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	g.proxy.ServeHTTP(w, r.WithContext(contextWithWay(r.Context(), up)))
}

func (g *gateway) mine(host string) bool {
	name, port, err := net.SplitHostPort(host)
	if err != nil {
		return false
	}
	_, own, _ := net.SplitHostPort(g.addr)
	return port == own && loopbackName(name)
}

func loopbackName(name string) bool {
	return name == "localhost" || name == "127.0.0.1"
}

// trustedOrigin: a page this PC serves itself, or an app's own (vscode-webview://, app://, tauri://).
func trustedOrigin(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme == "" {
		return false // "null" too: a sandboxed frame of any site says so
	}
	if u.Scheme == "http" || u.Scheme == "https" {
		return loopbackName(u.Hostname())
	}
	return true
}

func (g *gateway) rewrite(pr *httputil.ProxyRequest) {
	up := wayOf(pr.In.Context())
	out := pr.Out
	out.URL.Scheme, out.URL.Host, out.Host = up.url.Scheme, up.url.Host, ""
	out.URL.Path = "/llm" + pr.In.URL.Path
	if pr.In.URL.RawPath != "" {
		out.URL.RawPath = "/llm" + pr.In.URL.RawPath
	}
	out.URL.RawQuery = pr.In.URL.RawQuery
	// Cookies belong to 127.0.0.1 whatever the port, so these are other programs'.
	// Where a request comes from was judged here; llama-server would judge it again, by rules that
	// know nothing of this address.
	for _, k := range []string{"Cookie", "Origin", "Referer", "Sec-Fetch-Site", "Sec-Fetch-Mode", "Sec-Fetch-Dest", "Sec-Fetch-User"} {
		out.Header.Del(k)
	}
	out.Header.Del("Authorization") // the client's, which means nothing there; Colab's proxy drops it anyway
	out.Header.Set(tokenHeader, g.token())
	out.Header.Set("X-Colab-Runtime-Proxy-Token", up.pass)
}

var (
	errOldServer  = errors.New("云端服务是旧版，还不支持本机地址。在「连接」页点「重新部署服务端」，模型不受影响。")
	errLostServer = errors.New("云端服务暂时没有应答，几秒后再试。")
	errBadToken   = errors.New("控制令牌已换，正在从云端重新取，几秒后再试。")
)

func (g *gateway) answered(resp *http.Response) error {
	mark := resp.Header.Get(serverMark)
	resp.Header.Del(serverMark)
	// Google's proxy speaks for itself here: none of it is for the client.
	for _, k := range []string{"Set-Cookie", "Via", "Alt-Svc", "Access-Control-Allow-Origin", "Access-Control-Allow-Credentials"} {
		resp.Header.Del(k)
	}
	if mark == "" {
		if resp.Header.Get("Server") == "uvicorn" {
			return errOldServer
		}
		g.lost()
		return errLostServer
	}
	g.reached()
	if resp.StatusCode == http.StatusUnauthorized {
		g.refused()
		return errBadToken
	}
	if strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		resp.Body = &unpushed{src: resp.Body}
	}
	return nil
}

func (g *gateway) failedToPass(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() != nil {
		return // the client left
	}
	switch err {
	case errOldServer, errLostServer, errBadToken:
	default:
		g.lost()
		err = fmt.Errorf("到云端的连接断了（%s）。", shortErr(err))
	}
	apiError(w, http.StatusBadGateway, err.Error())
}

// apiError answers in the shape OpenAI's and Anthropic's clients both read.
func apiError(w http.ResponseWriter, code int, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{"type": "error",
		"error": map[string]any{"code": code, "type": "colab_yoga", "message": message}})
}

// unpushed is an event stream without the server's streamPush. A read ends where one starts, even
// partly: what may be the beginning of one is held until the next read tells.
type unpushed struct {
	src  io.ReadCloser
	held []byte // read and not yet passed on
	err  error
}

func (u *unpushed) Close() error { return u.src.Close() }

func (u *unpushed) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for {
		if n := u.ready(); n > 0 {
			n = copy(p, u.held[:n])
			u.held = u.held[n:]
			return n, nil
		}
		if u.err != nil {
			return 0, u.err
		}
		buf := make([]byte, 32<<10)
		n, err := u.src.Read(buf)
		u.held, u.err = append(u.held, buf[:n]...), err
	}
}

// ready is how much of held can be passed on, after taking out what it starts with.
func (u *unpushed) ready() int {
	u.held = bytes.ReplaceAll(u.held, streamPush, nil)
	if u.err != nil {
		return len(u.held)
	}
	// Whole pushes are gone, so only the end of held can hold the start of one.
	for from := max(0, len(u.held)-len(streamPush)+1); from < len(u.held); from++ {
		i := bytes.IndexByte(u.held[from:], ':')
		if i < 0 {
			break
		}
		from += i
		if bytes.HasPrefix(streamPush, u.held[from:]) {
			return from
		}
	}
	return len(u.held)
}

func contextWithWay(ctx context.Context, up upstream) context.Context {
	return context.WithValue(ctx, wayKey{}, up)
}

func wayOf(ctx context.Context) upstream { return ctx.Value(wayKey{}).(upstream) }
