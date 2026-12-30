package e2e

import (
	"context"
	"crypto/tls"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"hstun/internal/client"
	"hstun/internal/config"
	"hstun/internal/testutil"
)

// startClientWith is startClientPing with a hook on the client config.
func (e *env) startClientWith(t *testing.T, carrierName, serverAddr, caPath string, mut func(*config.ClientSection)) {
	t.Helper()
	cfg := &config.ClientFile{
		Client: config.ClientSection{
			Server: serverAddr, Carrier: carrierName, Conns: 1,
			SecretFile: e.secret, Name: "test", WSPath: "/hs/ws", HTTPPath: "/hs/h",
			TLSVerify: "ca_file", CAFile: caPath, Ping: "2s", IdleTimeout: "30s",
		},
		Forward:   []config.Forward{{Name: "x1", Target: e.echo}},
		SocksExit: config.SocksExit{Enabled: true, DenyPrivate: false},
	}
	if mut != nil {
		mut(&cfg.Client)
	}
	c, err := client.New(cfg, e.log)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	waitFor(t, 10*time.Second, func() bool { return e.srv.Sessions() >= 1 })
}

func alpnOf(t *testing.T, addr string, protos ...string) string {
	t.Helper()
	c, err := tls.Dial("tcp", addr, &tls.Config{InsecureSkipVerify: true, NextProtos: protos})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	return c.ConnectionState().NegotiatedProtocol
}

// The Go server offers h2 to a client that offers it, and http/1.1 to one that
// offers only that (the ws carrier, older clients).
func TestServerNegotiatesH2OnlyWhenOffered(t *testing.T) {
	e := startServer(t, []string{"ws", "http"})
	if p := alpnOf(t, e.tunnel, "h2", "http/1.1"); p != "h2" {
		t.Errorf("fetch-style offer: %q, want h2", p)
	}
	if p := alpnOf(t, e.tunnel, "http/1.1"); p != "http/1.1" {
		t.Errorf("http/1.1 offer: %q", p)
	}
}

// http carrier straight to the Go server, over HTTP/2.
func TestHTTPCarrierOverHTTP2Direct(t *testing.T) {
	e := startServer(t, []string{"ws", "http"})
	e.startClientWith(t, "http", e.tunnel, e.certPath, nil)
	if err := roundTrip(e.fwd, 4<<20); err != nil {
		t.Fatalf("4 MB: %v", err)
	}
	errc := make(chan error, 20)
	for i := 0; i < 20; i++ {
		go func() { errc <- roundTrip(e.fwd, 100<<10) }()
	}
	for i := 0; i < 20; i++ {
		if err := <-errc; err != nil {
			t.Fatalf("concurrent: %v", err)
		}
	}
}

// Through a front that ends HTTP/2 and talks HTTP/1.1 to the server (nginx with
// http2 on, Cloudflare): the client speaks h2 to the front, the server is unchanged.
func TestHTTPCarrierThroughAnH2Front(t *testing.T) {
	e := startServer(t, []string{"ws", "http"})
	f := testutil.NewH2Front(t, e.tunnel)
	e.startClientWith(t, "http", f.Addr, f.Cert, nil)
	if err := roundTrip(e.fwd, 2<<20); err != nil {
		t.Fatalf("2 MB: %v", err)
	}
	if f.H2.Load() == 0 || f.H1.Load() != 0 {
		t.Fatalf("front saw %d HTTP/2 and %d HTTP/1.1 requests, want only HTTP/2", f.H2.Load(), f.H1.Load())
	}
}

// The single HTTP/2 connection of the http carrier is reset again and again:
// the session survives (requests are resent on a new connection).
func TestHTTPCarrierOverHTTP2SurvivesConnectionResets(t *testing.T) {
	e := startServer(t, []string{"http"})
	f := testutil.NewH2Front(t, e.tunnel)
	e.startClientWith(t, "http", f.Addr, f.Cert, nil)
	stop := make(chan struct{})
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(300 * time.Millisecond):
				f.Kill()
			}
		}
	}()
	defer close(stop)
	if err := roundTrip(e.fwd, 3<<20); err != nil {
		t.Fatalf("transfer across resets: %v", err)
	}
	if f.H2.Load() == 0 {
		t.Fatal("no HTTP/2 request reached the front")
	}
}

// http2 = "off" keeps the WebSocket-type hello and HTTP/1.1 even where h2 is offered.
func TestHTTP2OffStaysOnHTTP1(t *testing.T) {
	e := startServer(t, []string{"ws", "http"})
	f := testutil.NewH2Front(t, e.tunnel)
	e.startClientWith(t, "http", f.Addr, f.Cert, func(c *config.ClientSection) { c.HTTP2 = "off" })
	if err := roundTrip(e.fwd, 256<<10); err != nil {
		t.Fatal(err)
	}
	if f.H2.Load() != 0 || f.H1.Load() == 0 {
		t.Fatalf("front saw %d HTTP/2 and %d HTTP/1.1 requests, want only HTTP/1.1", f.H2.Load(), f.H1.Load())
	}
}

// A front that offers only http/1.1 (an old exit, a proxy without HTTP/2): the
// client offers h2, gets http/1.1 and carries the session over HTTP/1.1.
func TestHTTP2FallsBackToHTTP1(t *testing.T) {
	for _, carrierName := range []string{"http", "chunk"} {
		t.Run(carrierName, func(t *testing.T) {
			e := startServer(t, []string{"ws", "http"})
			cdn := testutil.NewCDN(t, e.tunnel) // http/1.1 only
			e.startClientWith(t, carrierName, cdn.Addr, cdn.Cert, nil)
			if err := roundTrip(e.fwd, 512<<10); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// Chunk over HTTP/2 under a per-connection budget (the Iran to Cloudflare cut),
// both straight to the Go server and through an h2 front: the budget counts all
// streams of a connection, so no connection is cut.
func TestChunkCarrierOverHTTP2UnderBudget(t *testing.T) {
	t.Run("direct", func(t *testing.T) {
		e := startServer(t, []string{"ws", "http"})
		proxy, cuts := testutil.BudgetProxy(t, e.tunnel, 24<<10, 48<<10)
		e.startClientWith(t, "chunk", proxy, e.certPath, nil)
		chunkTransfers(t, e, cuts.Load)
	})
	t.Run("front", func(t *testing.T) {
		e := startServer(t, []string{"ws", "http"})
		f := testutil.NewH2Front(t, e.tunnel)
		proxy, cuts := testutil.BudgetProxy(t, f.Addr, 24<<10, 48<<10)
		e.startClientWith(t, "chunk", proxy, f.Cert, nil)
		chunkTransfers(t, e, cuts.Load)
		if f.H2.Load() == 0 || f.H1.Load() != 0 {
			t.Fatalf("front saw %d HTTP/2 and %d HTTP/1.1 requests", f.H2.Load(), f.H1.Load())
		}
	})
}

func chunkTransfers(t *testing.T, e *env, cuts func() int64) {
	t.Helper()
	if err := roundTrip(e.fwd, 1<<20); err != nil {
		t.Fatalf("1 MB: %v (cuts=%d)", err, cuts())
	}
	errc := make(chan error, 4)
	for i := 0; i < 4; i++ {
		go func() { errc <- roundTrip(e.fwd, 1<<20) }()
	}
	for i := 0; i < 4; i++ {
		if err := <-errc; err != nil {
			t.Fatalf("4 concurrent 1 MB transfers: %v (cuts=%d)", err, cuts())
		}
	}
	if n := cuts(); n != 0 {
		t.Fatalf("budget exceeded on %d connections", n)
	}
}

// The decoy answers the same over HTTP/2 as over HTTP/1.1: status, body and
// header names, for the site, unknown paths and every refused tunnel request.
func TestDecoyIsTheSameOverHTTP2(t *testing.T) {
	e := startServer(t, []string{"ws", "http"})
	client := func(h2 bool) *http.Client {
		return &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, ForceAttemptHTTP2: h2, DisableKeepAlives: !h2,
		}}
	}
	type answer struct {
		code    int
		body    string
		headers string
	}
	do := func(hc *http.Client, wantProto int, method, path, body string) answer {
		t.Helper()
		req, _ := http.NewRequest(method, "https://"+e.tunnel+path, strings.NewReader(body))
		resp, err := hc.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		defer resp.Body.Close()
		if resp.ProtoMajor != wantProto {
			t.Fatalf("%s %s: HTTP/%d, want %d", method, path, resp.ProtoMajor, wantProto)
		}
		b, _ := io.ReadAll(resp.Body)
		var names []string
		for k := range resp.Header {
			if k != "Date" {
				names = append(names, k)
			}
		}
		return answer{resp.StatusCode, string(b), strings.Join(sortStrings(names), ",")}
	}
	h1, h2 := client(false), client(true)
	for _, p := range []struct{ method, path, body string }{
		{"GET", "/", ""}, {"GET", "/definitely-not-here", ""}, {"GET", "/hs/ws", ""}, {"POST", "/hs/ws", "x"},
		{"GET", "/hs/h/o", ""}, {"GET", "/hs/h/d", ""}, {"POST", "/hs/h/o", strings.Repeat("A", 70)},
		{"POST", "/hs/h/u", "x"}, {"POST", "/", "x"}, {"GET", "/.git/config", ""},
	} {
		a, b := do(h1, 1, p.method, p.path, p.body), do(h2, 2, p.method, p.path, p.body)
		if a != b {
			t.Errorf("%s %s:\nHTTP/1.1 %+v\nHTTP/2   %+v", p.method, p.path, a, b)
		}
	}
}

func sortStrings(s []string) []string {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
	return s
}

// GET on the tunnel path without its trailing slash is answered like any unknown URL: the subtree pattern of ServeMux would redirect it,
// which tells a prober the path is live.
func TestBareTunnelPathIsNotARedirect(t *testing.T) {
	e := startServer(t, []string{"ws", "http"})
	hc := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, DisableKeepAlives: true}}
	get := func(method, path string) (int, string, string) {
		t.Helper()
		req, _ := http.NewRequest(method, "https://"+e.tunnel+path, nil)
		resp, err := hc.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, resp.Header.Get("Location"), string(b)
	}
	wantCode, _, wantBody := get("GET", "/definitely-not-here")
	for _, m := range []string{"GET", "POST", "HEAD"} {
		code, loc, body := get(m, "/hs/h")
		if loc != "" || code >= 300 && code < 400 {
			t.Fatalf("%s /hs/h redirects: %d %q", m, code, loc)
		}
		if m == "GET" && (code != wantCode || body != wantBody) {
			t.Fatalf("GET /hs/h answers %d, an unknown URL answers %d", code, wantCode)
		}
	}
}
