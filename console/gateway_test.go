package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

// startGateway serves a gateway whose machine is cloud, on a port of its own.
func startGateway(t *testing.T, cloud http.HandlerFunc) (g *gateway, base string, finds *int) {
	t.Helper()
	colab := httptest.NewServer(cloud)
	t.Cleanup(colab.Close)
	at, _ := url.Parse(colab.URL)
	finds = new(int)
	g = newGateway(func() (upstream, error) {
		*finds++
		return upstream{url: at, pass: "pass", expires: time.Now().Add(time.Hour)}, nil
	}, func() string { return "server-token" }, func() {})
	ln, err := g.listen(0)
	if err != nil {
		t.Fatal(err)
	}
	go g.serve(ln)
	t.Cleanup(func() { ln.Close() })
	return g, "http://" + g.addr, finds
}

func message(t *testing.T, r *http.Response) string {
	t.Helper()
	b, _ := io.ReadAll(r.Body)
	r.Body.Close()
	return string(b)
}

func TestGatewayPassesARequestOn(t *testing.T) {
	var got *http.Request
	var body []byte
	_, base, finds := startGateway(t, func(w http.ResponseWriter, r *http.Request) {
		got, body = r, must(io.ReadAll(r.Body))
		w.Header().Set(serverMark, "1.5.0")
		w.Header().Set("Set-Cookie", "google=1")
		w.WriteHeader(http.StatusTeapot)
		fmt.Fprint(w, "answer")
	})
	for range 2 {
		req, _ := http.NewRequest("POST", base+"/v1/chat/a%2Fb?x=1&x=2", strings.NewReader("你好"))
		req.Header.Set("Cookie", "other-program=secret")
		req.Header.Set("Authorization", "Bearer "+localKey)
		req.Header.Set("X-Api-Key", "client-only")
		req.Header.Set("Api-Key", "client-only")
		req.Header.Set("Origin", "http://localhost:3000")
		r := must(http.DefaultClient.Do(req))
		if m := message(t, r); r.StatusCode != http.StatusTeapot || m != "answer" || r.Header.Get("Set-Cookie") != "" || r.Header.Get(serverMark) != "" {
			t.Fatalf("%d %q %v", r.StatusCode, m, r.Header)
		}
		if r.Header.Get("Access-Control-Allow-Origin") != "http://localhost:3000" {
			t.Error("a page of this PC could not read the answer")
		}
	}
	if got.RequestURI != "/llm/v1/chat/a%2Fb?x=1&x=2" || string(body) != "你好" {
		t.Errorf("%s %q", got.RequestURI, body)
	}
	h := got.Header
	if h.Get("Authorization") != "" || h.Get(tokenHeader) != "server-token" || h.Get("X-Colab-Runtime-Proxy-Token") != "pass" ||
		h.Get("Cookie") != "" || h.Get("Origin") != "" || h.Get("X-Forwarded-For") != "" ||
		h.Get("X-Api-Key") != "" || h.Get("Api-Key") != "" {
		t.Errorf("%v", h)
	}
	if *finds != 1 {
		t.Errorf("the bridge was asked %d times", *finds)
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// Every event arrives when it is sent, without what pushed it through Colab's proxy.
func TestGatewayStreams(t *testing.T) {
	next, left := make(chan bool), make(chan bool)
	_, base, _ := startGateway(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(serverMark, "1.5.0")
		w.Header().Set("Content-Type", "text/event-stream")
		for i := range 3 {
			fmt.Fprintf(w, "data: %d\n\n%s", i, streamPush)
			w.(http.Flusher).Flush()
			<-next
		}
		<-r.Context().Done()
		close(left)
	})
	r := must(http.Get(base + "/v1/chat/completions"))
	sc := bufio.NewReader(r.Body)
	for i := range 3 {
		if line := must(sc.ReadString('\n')); line != fmt.Sprintf("data: %d\n", i) {
			t.Fatalf("%d: %q", i, line)
		}
		sc.ReadString('\n')
		next <- true
	}
	r.Body.Close()
	select {
	case <-left:
	case <-time.After(5 * time.Second):
		t.Error("the model goes on for a client that left")
	}
}

func TestPushesAreTakenOutWhereverReadsEnd(t *testing.T) {
	const events = "data: a: b\n\n: keep\n\ndata: :\n\n"
	in := strings.ReplaceAll(events, "\n\n", "\n\n"+string(streamPush))
	for name, read := range map[string]func(io.Reader) io.Reader{
		"whole": func(r io.Reader) io.Reader { return r }, "a byte at a time": iotest.OneByteReader,
		"halves": iotest.HalfReader, "end with the data": iotest.DataErrReader,
	} {
		got, err := io.ReadAll(&unpushed{src: io.NopCloser(read(strings.NewReader(in)))})
		if err != nil || string(got) != events {
			t.Errorf("%s: %q %v", name, got, err)
		}
	}
	// What only starts like one is the stream's own, and is not lost at its end.
	if got, _ := io.ReadAll(&unpushed{src: io.NopCloser(strings.NewReader("x" + string(streamPush[:100])))}); len(got) != 101 {
		t.Errorf("%d bytes of a stream cut short", len(got))
	}
}

func TestServerAndConsoleAgreeOnThePush(t *testing.T) {
	src := must(os.ReadFile("../server/colab_yoga_server.py"))
	if !bytes.Contains(src, []byte(`STREAM_PUSH = b":" + b" " * 4096 + b"\n\n"`)) || !bytes.Contains(src, []byte(`"`+serverMark+`"`)) || !bytes.Contains(src, []byte(`"`+strings.ToLower(tokenHeader)+`"`)) {
		t.Error("the server pushes or marks its answers in another way")
	}
}

func TestGatewayRefusesOtherSites(t *testing.T) {
	_, base, finds := startGateway(t, func(http.ResponseWriter, *http.Request) { t.Error("passed on") })
	for name, set := range map[string]func(*http.Request){
		"rebound name": func(r *http.Request) { r.Host = "evil.example:" + r.URL.Port() },
		"other port":   func(r *http.Request) { r.Host = "127.0.0.1:1" },
		"a site":       func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") },
		"a sandbox":    func(r *http.Request) { r.Header.Set("Origin", "null") },
		"look-alike":   func(r *http.Request) { r.Header.Set("Origin", "http://localhost.evil.example") },
	} {
		req, _ := http.NewRequest("POST", base+"/v1/chat/completions", strings.NewReader("{}"))
		set(req)
		r := must(http.DefaultClient.Do(req))
		if message(t, r); r.StatusCode != http.StatusForbidden || r.Header.Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("%s: %d", name, r.StatusCode)
		}
	}
	req, _ := http.NewRequest("OPTIONS", base+"/v1/models", nil)
	req.Header.Set("Origin", "vscode-webview://abc")
	req.Header.Set("Access-Control-Request-Method", "POST")
	req.Header.Set("Access-Control-Request-Headers", "authorization")
	if r := must(http.DefaultClient.Do(req)); r.StatusCode != http.StatusNoContent || r.Header.Get("Access-Control-Allow-Headers") != "authorization" {
		t.Errorf("an app's page: %d %v", r.StatusCode, r.Header)
	}
	if *finds != 0 {
		t.Error("the bridge ran for them")
	}
}

func TestGatewaySaysWhatIsWrong(t *testing.T) {
	refused := 0
	for _, tc := range []struct {
		name  string
		cloud http.HandlerFunc
		want  string
		asks  int // how often the bridge is asked over two requests
	}{
		{"an old server", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Server", "uvicorn")
			w.WriteHeader(404)
		}, "重新部署后端", 1},
		{"the machine is gone", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(404) }, "没有应答", 1},
		{"another token", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set(serverMark, "1.5.0")
			w.WriteHeader(401)
		}, "控制令牌", 1},
		{"cut", func(w http.ResponseWriter, r *http.Request) { panic(http.ErrAbortHandler) }, "断了", 1},
	} {
		g, base, finds := startGateway(t, tc.cloud)
		g.refused = func() { refused++ }
		for range 2 {
			r := must(http.Post(base+"/v1/x", "application/json", strings.NewReader("{}")))
			if m := message(t, r); r.StatusCode != http.StatusBadGateway || !strings.Contains(m, tc.want) || !strings.Contains(m, `"error":{`) {
				t.Errorf("%s: %d %s", tc.name, r.StatusCode, m)
			}
		}
		if *finds != tc.asks {
			t.Errorf("%s: asked the bridge %d times, want %d", tc.name, *finds, tc.asks)
		}
	}
	if refused != 2 {
		t.Errorf("a refused token was told %d times", refused)
	}
}

func TestGatewayRenewsItsPass(t *testing.T) {
	now, asked := time.Unix(1_800_000_000, 0), 0
	var fail error
	g := newGateway(func() (upstream, error) {
		asked++
		return upstream{url: &url.URL{Host: "x"}, pass: fmt.Sprint(asked), expires: now.Add(time.Hour)}, fail
	}, nil, nil)
	g.now = func() time.Time { return now }
	answered := func() { // the question under way, if any
		g.mu.Lock()
		asking := g.asking
		g.mu.Unlock()
		if asking != nil {
			<-asking
		}
	}
	step := func(d time.Duration, wantPass string, wantAsked int) {
		t.Helper()
		now = now.Add(d)
		up, err := g.way(t.Context())
		answered()
		if (err != nil) != (wantPass == "") || up.pass != wantPass || asked != wantAsked {
			t.Fatalf("pass %q (asked %d, %v), want %q (%d)", up.pass, asked, err, wantPass, wantAsked)
		}
	}
	step(0, "1", 1)
	step(54*time.Minute, "1", 1)
	step(2*time.Minute, "1", 2) // it serves on while the next is asked for
	step(0, "2", 2)
	fail = errors.New("offline")
	step(56*time.Minute, "2", 3) // it holds four more minutes
	step(5*time.Minute, "", 4)
	step(time.Second, "", 4) // not again at once
	fail = nil
	step(2*upstreamRetry, "5", 5)
	g.forget()
	step(0, "6", 6)
}

func TestLostWayThatExpiresDuringBackoffCannotReturnAnEmptyAddress(t *testing.T) {
	now := time.Unix(1800000000, 0)
	g := newGateway(func() (upstream, error) {
		return upstream{url: &url.URL{Host: "next"}, expires: now.Add(time.Hour)}, nil
	}, nil, nil)
	g.now = func() time.Time { return now }
	g.up = upstream{url: &url.URL{Host: "old"}, expires: now}
	g.triedAt = now
	g.lost()
	if up, err := g.way(t.Context()); err == nil {
		t.Fatalf("expired address without an error: %v", up.url)
	}
	now = now.Add(upstreamRetry)
	if up, err := g.way(t.Context()); err != nil || up.url == nil || up.url.Host != "next" {
		t.Fatalf("cannot recover: %v %v", up.url, err)
	}
}

// A server that is down is polled every few seconds, and every question to the bridge starts a
// process: they come ever less often, and what is there already serves in between.
func TestGatewayAsksLessAndLessAfterALostServer(t *testing.T) {
	now, asked := time.Unix(1_800_000_000, 0), 0
	g := newGateway(func() (upstream, error) {
		asked++
		return upstream{url: &url.URL{Host: "x"}, expires: now.Add(time.Hour)}, nil
	}, nil, nil)
	g.now = func() time.Time { return now }
	for range 120 { // five minutes
		if _, err := g.way(t.Context()); err != nil {
			t.Fatal(err)
		}
		g.lost()
		now = now.Add(2500 * time.Millisecond)
	}
	if asked < 8 || asked > 14 {
		t.Errorf("asked %d times", asked)
	}
	g.reached()
	asked = 0
	now = now.Add(time.Minute)
	if _, err := g.way(t.Context()); err != nil || asked != 0 {
		t.Errorf("asked %d times of a server that answers (%v)", asked, err)
	}
	g.lost() // it was fine for long: the machine may be another
	if _, err := g.way(t.Context()); err != nil || asked != 1 {
		t.Errorf("asked %d times (%v)", asked, err)
	}
}

// The window's thread calls forget; an agent that retries keeps the bridge busy for up to a minute.
func TestForgetDoesNotWaitForTheBridge(t *testing.T) {
	asked, let := make(chan int, 9), make(chan string)
	n := 0
	g := newGateway(func() (upstream, error) {
		n++
		asked <- n
		return upstream{url: &url.URL{Host: "x"}, pass: <-let, expires: time.Now().Add(time.Hour)}, nil
	}, nil, nil)
	got := make(chan string, 9)
	for range 3 {
		go func() { up, _ := g.way(t.Context()); got <- up.pass }()
	}
	<-asked
	start := time.Now()
	g.forget()
	if took := time.Since(start); took > time.Second {
		t.Fatalf("it waited %v", took)
	}
	let <- "the old machine's"
	if n := <-asked; n != 2 {
		t.Fatalf("question %d", n)
	}
	let <- "the new one's"
	for range 3 {
		if pass := <-got; pass != "the new one's" {
			t.Errorf("a way to %s", pass)
		}
	}
	// Who leaves does not wait either.
	g.forget()
	ctx, leave := context.WithCancel(t.Context())
	left := make(chan error)
	go func() { _, err := g.way(ctx); left <- err }()
	<-asked
	leave()
	if err := <-left; !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
	let <- "nobody's"
}

// A request without an Origin is judged by where the browser says it comes from, here and not by
// llama-server, which refuses what it did not start with.
func TestGatewayJudgesWhereARequestComesFrom(t *testing.T) {
	_, base, _ := startGateway(t, func(w http.ResponseWriter, r *http.Request) {
		for k := range r.Header {
			if strings.HasPrefix(k, "Sec-Fetch") {
				t.Errorf("%s was passed on", k)
			}
		}
		w.Header().Set(serverMark, "1.5.0")
	})
	for _, tc := range []struct {
		path, site, mode, origin string
		want                     int
	}{
		{"/", "cross-site", "navigate", "", 200}, // a link to the chat page
		{"/cors-proxy?url=http://evil.example", "cross-site", "navigate", "", 403},
		{"/v1/models", "cross-site", "no-cors", "", 403},
		{"/slots", "same-site", "no-cors", "", 403}, // another program's page on this PC
		{"/", "cross-site", "no-cors", "", 403},
		{"/v1/models", "same-origin", "cors", "", 200},
		{"/cors-proxy?url=x", "none", "navigate", "", 200}, // typed by the user
		{"/v1/models", "cross-site", "cors", "vscode-webview://abc", 200},
		{"/v1/models", "same-site", "cors", "http://localhost:3000", 200},
		{"/v1/models", "", "", "", 200}, // no browser
	} {
		req, _ := http.NewRequest("GET", base+tc.path, nil)
		for k, v := range map[string]string{"Sec-Fetch-Site": tc.site, "Sec-Fetch-Mode": tc.mode, "Origin": tc.origin} {
			if v != "" {
				req.Header.Set(k, v)
			}
		}
		if r := must(http.DefaultClient.Do(req)); r.StatusCode != tc.want {
			t.Errorf("%+v: %d", tc, r.StatusCode)
		}
	}
}

// The console's own requests take the same way; those to an older server's tunnel are left as they are.
func TestControlRequestsTakeTheSameWay(t *testing.T) {
	var got *http.Request
	mark, code := "1.5.0", 200
	g, _, finds := startGateway(t, func(w http.ResponseWriter, r *http.Request) {
		got = r
		if mark != "" {
			w.Header().Set(serverMark, mark)
		}
		w.WriteHeader(code)
		fmt.Fprint(w, `{"gpu_name":"T4"}`)
	})
	token := filepath.Join(t.TempDir(), "token.json")
	os.WriteFile(token, []byte(`{"token":"server-token"}`), 0o600)
	s := newServer(token)
	s.http.Transport = controlVia{g}
	const machine = "https://7860-gpu-t4-b.us-west1.prod.r.colab.dev"

	if st, err := s.Status(machine, ""); err != nil || st.GPUName != "T4" {
		t.Fatalf("%+v %v", st, err)
	}
	if got.URL.Path != "/api/status" || got.Header.Get(tokenHeader) != "server-token" || got.Header.Get("X-Colab-Runtime-Proxy-Token") != "pass" {
		t.Errorf("%s %v", got.URL, got.Header)
	}
	code = 401
	if _, err := s.Status(machine, ""); !errors.Is(err, errUnauthorized) {
		t.Errorf("another token: %v", err)
	}
	mark, code = "", 404 // the machine is gone, and Colab's proxy says so
	if _, err := s.Status(machine, ""); !errors.Is(err, errLostServer) {
		t.Errorf("a machine that is gone: %v", err)
	}
	before := *finds
	mark, code = "1.5.0", 200
	if _, err := s.Status(machine, ""); err != nil || *finds != before {
		t.Errorf("a server that is back is not found the way it was: %v", err)
	}
	old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer server-token" || r.Header.Get("X-Colab-Runtime-Proxy-Token") != "" {
			t.Errorf("an older server: %v", r.Header)
		}
		fmt.Fprint(w, `{}`)
	}))
	defer old.Close()
	if _, err := s.Status(old.URL, ""); err != nil {
		t.Error(err)
	}
}

func TestErrorsAreReadable(t *testing.T) {
	err := error(&url.Error{Op: "Get", URL: "https://7860-gpu.colab.dev/api/status", Err: errLostServer})
	if got := shortErr(err); got != errLostServer.Error() {
		t.Error(got)
	}
	if got := shortErr(errors.New(strings.Repeat("长", 80))); got != strings.Repeat("长", 60) {
		t.Error(got)
	}
}

func TestAMachineThatIsGoneIsNotAskedAfter(t *testing.T) {
	a := fakeApp(t)
	stateIdle(a)
	a.disableBackground = false
	a.serverURL = "https://7860-gpu-t4-b.us-west1.prod.r.colab.dev"
	if a.requestStatus() != nil {
		t.Error("asked")
	}
}
