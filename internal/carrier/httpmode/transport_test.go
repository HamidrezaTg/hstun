package httpmode

import (
	"context"
	"crypto/tls"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"hstun/internal/auth"
	"hstun/internal/carrier"
	"hstun/internal/proto"
	"hstun/internal/testutil"
)

// h2Rig is an http carrier server (echoing every session) on a TLS listener
// with the given ALPN list; it counts requests per protocol and connections.
type h2Rig struct {
	key        []byte
	opts       carrier.Options
	h1, h2     atomic.Int64
	conns      atomic.Int64
	maxRead    atomic.Int64 // largest request body seen
	serverAddr string
}

func newH2Rig(t *testing.T, protos ...string) *h2Rig {
	t.Helper()
	key, _ := auth.Generate()
	kr, _ := auth.NewKeyring(key)
	r := &h2Rig{key: key}
	path := "/q7x/h2"
	srv := NewServer(kr, Hooks{
		OnSession: func(c net.Conn, _ *proto.ServerResult, _ string) { defer c.Close(); _, _ = io.Copy(c, c) },
		IP:        func(*http.Request) string { return "127.0.0.1" },
		Allow:     func(string) bool { return true },
		Fail:      func(string) {},
		Path:      path,
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	inner := http.StripPrefix(path, srv.Handler())
	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.ProtoMajor == 2 {
			r.h2.Add(1)
		} else {
			r.h1.Add(1)
		}
		inner.ServeHTTP(w, req)
	}))
	certPath, keyPath := testutil.Cert(t)
	cert, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		t.Fatal(err)
	}
	ts.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, NextProtos: protos}
	ts.EnableHTTP2 = len(protos) > 0 && protos[0] == "h2"
	ts.Config.ErrorLog = log.New(io.Discard, "", 0)
	ts.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			r.conns.Add(1)
		}
	}
	ts.StartTLS()
	t.Cleanup(ts.Close)
	tc, err := carrier.ClientTLS("localhost", "ca_file", certPath, "", false)
	if err != nil {
		t.Fatal(err)
	}
	r.serverAddr = strings.TrimPrefix(ts.URL, "https://")
	r.opts = carrier.Options{Server: r.serverAddr, SNI: "localhost", HTTPPath: path, TLS: tc, Fingerprint: "chrome"}
	return r
}

func (r *h2Rig) echo(t *testing.T, o carrier.Options, n int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c, _, err := Dial(ctx, o, r.key, "h2")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	want := []byte(strings.Repeat("hstun-h2-", n/9+1))[:n]
	go func() { _, _ = c.Write(want) }()
	got := make([]byte, n)
	_ = c.SetReadDeadline(time.Now().Add(25 * time.Second))
	if _, err := io.ReadFull(c, got); err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatal("echo mismatch")
	}
}

// The http carrier speaks HTTP/2 to a server that offers it, on one connection.
func TestHTTPCarrierUsesOneHTTP2Connection(t *testing.T) {
	r := newH2Rig(t, "h2", "http/1.1")
	r.echo(t, r.opts, 2<<20)
	if r.h1.Load() != 0 || r.h2.Load() < 10 {
		t.Fatalf("%d HTTP/1.1 and %d HTTP/2 requests, want only HTTP/2", r.h1.Load(), r.h2.Load())
	}
	if n := r.conns.Load(); n != 1 {
		t.Fatalf("%d connections for %d requests, want 1 (a browser keeps one per site)", n, r.h2.Load())
	}
}

// Against a server that offers only http/1.1 the first connection, dialed with
// the h2 offer, is handed to the HTTP/1.1 transport: no connection is wasted.
func TestHTTPCarrierFallsBackWithoutAnExtraConnection(t *testing.T) {
	r := newH2Rig(t, "http/1.1")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	o := r.opts
	o.Chunk = false
	c, _, err := Dial(ctx, o, r.key, "h2")
	if err != nil {
		t.Fatal(err)
	}
	// hello and auth went over one kept-alive HTTP/1.1 connection
	if n := r.conns.Load(); n != 1 || r.h2.Load() != 0 || r.h1.Load() != 2 {
		t.Fatalf("after the handshake: %d connections, %d h1, %d h2 requests", n, r.h1.Load(), r.h2.Load())
	}
	c.Close()
	r.echo(t, r.opts, 256<<10)
	if r.h2.Load() != 0 {
		t.Fatalf("%d HTTP/2 requests to an http/1.1-only server", r.h2.Load())
	}
}

// Chunk mode over HTTP/2: requests share connections while the budget allows,
// uploads and polls on separate connections, and no connection carries more
// than the budget (checked by the budget proxy in internal/e2e).
func TestChunkOverHTTP2ReusesConnectionsWithinTheBudget(t *testing.T) {
	r := newH2Rig(t, "h2", "http/1.1")
	o := r.opts
	o.Chunk = true
	r.echo(t, o, 512<<10) // bulk: mostly full chunks, about one per connection
	// interactive: small chunks and small answers share connections
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c, _, err := Dial(ctx, o, r.key, "h2")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	r.h2.Store(0)
	r.conns.Store(0)
	buf := make([]byte, 200)
	for i := 0; i < 60; i++ {
		msg := []byte(strings.Repeat(string(rune('a'+i%26)), 200))
		if _, err := c.Write(msg); err != nil {
			t.Fatal(err)
		}
		_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
		if _, err := io.ReadFull(c, buf); err != nil || string(buf) != string(msg) {
			t.Fatalf("ping %d: %v", i, err)
		}
	}
	reqs, conns := r.h2.Load(), r.conns.Load()
	if r.h1.Load() != 0 {
		t.Fatalf("%d HTTP/1.1 requests", r.h1.Load())
	}
	if conns >= reqs {
		t.Fatalf("%d connections for %d requests: no reuse", conns, reqs)
	}
	t.Logf("chunk over h2: %d requests on %d connections", reqs, conns)
}

func TestBudgetAccounting(t *testing.T) {
	tr := &h2Transport{chunk: true, defUp: 12 << 10, defDn: 32 << 10}
	req := httptest.NewRequest("POST", "https://x"+pathDown, nil)
	if tr.class(req) != 1 {
		t.Fatal("a poll is not in the poll class")
	}
	up, down := tr.need(req, 1)
	if up != reqHeaderCost || down != 32<<10+respCost {
		t.Fatalf("poll needs %d/%d", up, down)
	}
	bu, bd := tr.budgets()
	if 2*down <= bd {
		t.Fatalf("two full polls (%d each) fit in one connection's budget %d", down, bd)
	}
	tr.setBudget(func() (int, int) { return 4 << 10, 8 << 10 })
	if bu2, bd2 := tr.budgets(); bu2 >= bu || bd2 >= bd {
		t.Fatalf("budgets do not follow the tuned sizes: %d/%d", bu2, bd2)
	}
	body := httptest.NewRequest("POST", "https://x"+pathUp, strings.NewReader(strings.Repeat("a", 4000)))
	if tr.class(body) != 0 {
		t.Fatal("an upload is not in the upload class")
	}
	if up, _ := tr.need(body, 0); up != reqHeaderCost+4000 {
		t.Fatalf("upload needs %d", up)
	}
	plain := &h2Transport{}
	if u, d := plain.need(body, 0); u != 0 || d != 0 {
		t.Fatal("the http carrier has no budget")
	}
}
