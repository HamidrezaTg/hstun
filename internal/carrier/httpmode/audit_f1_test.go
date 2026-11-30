package httpmode

// Regression tests for the findings of audit report F1 (crypto and session
// protocol) and the overlapping ones of F2. Each one reproduced the finding
// before its fix.

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"hstun/internal/auth"
	"hstun/internal/carrier"
	"hstun/internal/decoy"
	"hstun/internal/proto"
	"hstun/internal/testutil"
)

func auditServer(t *testing.T, kr *auth.Keyring, path string) *Server {
	t.Helper()
	return NewServer(kr, Hooks{
		OnSession: func(c net.Conn, _ *proto.ServerResult, _ string) { defer c.Close(); _, _ = io.Copy(c, c) },
		IP:        func(*http.Request) string { return "127.0.0.1" },
		Allow:     func(string) bool { return true },
		Fail:      func(string) {},
		Path:      path,
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

// auditTLS serves h over TLS and returns client options for it.
func auditTLS(t *testing.T, h http.Handler, path string) carrier.Options {
	t.Helper()
	certPath, keyPath := testutil.Cert(t)
	cert, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewUnstartedServer(h)
	ts.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, NextProtos: []string{"http/1.1"}}
	ts.StartTLS()
	t.Cleanup(ts.Close)
	tc, err := carrier.ClientTLS("localhost", "ca_file", certPath, "", false)
	if err != nil {
		t.Fatal(err)
	}
	return carrier.Options{Server: strings.TrimPrefix(ts.URL, "https://"), SNI: "localhost", HTTPPath: path, TLS: tc, Fingerprint: "go"}
}

// F1-01: a TLS terminator without the key answered every /d itself with frames at
// sequence numbers the client would never reach, and the client kept all of them
// (1.6 GiB after 3 s). Now the reorder buffer is bounded by a window and a byte cap,
// and a session that keeps getting such frames ends as stuck.
func TestAuditClientRecvBufBounded(t *testing.T) {
	for _, tc := range []struct {
		name  string
		first uint64 // sequence number of the first forged frame
	}{
		{"far future", 1 << 40}, // outside the window
		{"inside window", 2},    // inside the window, never contiguous (seq 1 never comes): the byte cap
	} {
		t.Run(tc.name, func(t *testing.T) {
			key, _ := auth.Generate()
			kr, _ := auth.NewKeyring(key)
			path := "/p"
			inner := http.StripPrefix(path, auditServer(t, kr, path).Handler())
			ctr := tc.first - 1
			var mu sync.Mutex
			h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !strings.HasSuffix(r.URL.Path, pathDown) {
					inner.ServeHTTP(w, r)
					return
				}
				var buf bytes.Buffer
				for i := 0; i < 4; i++ {
					mu.Lock()
					ctr++
					s := ctr
					mu.Unlock()
					var hd [12]byte
					binary.BigEndian.PutUint64(hd[:8], s)
					binary.BigEndian.PutUint32(hd[8:], downChunk)
					buf.Write(hd[:])
					buf.Write(make([]byte, downChunk))
				}
				w.Header().Set("Content-Type", "application/octet-stream")
				_, _ = w.Write(buf.Bytes())
			})
			o := auditTLS(t, h, path)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			c, _, err := Dial(ctx, o, key, "victim")
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			cc := c.(*clientConn)
			end := cc.EndInfo(8 * time.Second)
			cc.rmu.Lock()
			n, held := len(cc.recvBuf), cc.recvBytes
			cc.rmu.Unlock()
			t.Logf("client held %d chunks (%d KiB), session end: %+v", n, held>>10, end)
			if held > recvBufMax || n > downWindow {
				t.Fatalf("reorder buffer not bounded: %d chunks, %d bytes", n, held)
			}
			if end.Reason != carrier.EndStuckPoll {
				t.Fatalf("session should end as stuck, got %+v", end)
			}
		})
	}
}

// pendingServer is a server whose client address comes from the X-Test-IP header.
func pendingServer(t *testing.T, kr *auth.Keyring) http.Handler {
	t.Helper()
	return NewServer(kr, Hooks{
		OnSession: func(c net.Conn, _ *proto.ServerResult, _ string) { c.Close() },
		IP:        func(r *http.Request) string { return r.Header.Get("X-Test-IP") },
		Allow:     func(string) bool { return true },
		Fail:      func(string) {},
		Path:      "/p",
	}, slog.New(slog.NewTextHandler(io.Discard, nil))).Handler()
}

func sendHello(h http.Handler, ip string, body []byte) int {
	r := httptest.NewRequest(http.MethodPost, pathHello, bytes.NewReader(body))
	r.Header.Set("X-Test-IP", ip)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code
}

// keyIDHello is what an attacker who found the 1-byte key id (but not the key) sends.
func keyIDHello(t *testing.T, real []byte) []byte {
	t.Helper()
	_, hb, err := proto.ClientBegin(bytes.Repeat([]byte{9}, 32), proto.CarrierHTTP, "x")
	if err != nil {
		t.Fatal(err)
	}
	hb[6] = auth.KeyID(real)
	return hb
}

// F1-02 / F2-02: the per-source pending cap compared full addresses, so hellos from
// one IPv6 /64 (or from 32 IPv4 addresses) filled all 256 slots and every new hello
// got 503. Now a /64 is one source, a /48 has its own cap, and a full table makes
// room by dropping the oldest entry of the busiest source.
func TestAuditPendingCapIPv6(t *testing.T) {
	real := bytes.Repeat([]byte{7}, 32)
	kr, _ := auth.NewKeyring(real)
	bad := keyIDHello(t, real)
	legit := func(h http.Handler, ip string) int {
		_, good, _ := proto.ClientBegin(real, proto.CarrierHTTP, "legit")
		return sendHello(h, ip, good)
	}
	t.Run("one /64", func(t *testing.T) {
		h := pendingServer(t, kr)
		ok := 0
		for i := 0; i < 300; i++ {
			if sendHello(h, fmt.Sprintf("2001:db8:1:2::%x", i+1), bad) == http.StatusOK {
				ok++
			}
		}
		if ok > maxPendingPerIP {
			t.Fatalf("one /64 got %d pending slots, cap is %d", ok, maxPendingPerIP)
		}
		if c := legit(h, "198.51.100.7"); c != http.StatusOK {
			t.Fatalf("legitimate hello after the /64 flood: %d", c)
		}
	})
	t.Run("one /48", func(t *testing.T) {
		h := pendingServer(t, kr)
		ok := 0
		for i := 0; i < 300; i++ {
			if sendHello(h, fmt.Sprintf("2001:db8:1:%x::1", i+1), bad) == http.StatusOK {
				ok++
			}
		}
		if ok > maxPendingPerWide {
			t.Fatalf("one /48 got %d pending slots, cap is %d", ok, maxPendingPerWide)
		}
	})
	t.Run("many sources", func(t *testing.T) {
		h := pendingServer(t, kr)
		for i := 0; i < 64; i++ { // 64 IPv4 addresses x 8 = twice the table
			for j := 0; j < maxPendingPerIP; j++ {
				sendHello(h, fmt.Sprintf("203.0.113.%d", i+1), bad)
			}
		}
		if c := legit(h, "198.51.100.7"); c != http.StatusOK {
			t.Fatalf("legitimate hello with a full table: %d", c)
		}
	})
}

// F1-04 / F2-05: whoever knew http_path could confirm the tunnel with one request
// (410 for an unknown handshake or session id, 400 without a seq, 413 for a big
// hello, 429 when rate limited). Every request that is not a valid tunnel request
// must get exactly the answer of a missing path: status, headers and body.
func TestAuditPathAnswersLikeMissing(t *testing.T) {
	key, _ := auth.Generate()
	kr, _ := auth.NewKeyring(key)
	site, err := decoy.New("", "audit-seed")
	if err != nil {
		t.Fatal(err)
	}
	limited := false
	srv := NewServer(kr, Hooks{
		OnSession: func(c net.Conn, _ *proto.ServerResult, _ string) { c.Close() },
		IP:        func(*http.Request) string { return "192.0.2.1" },
		Allow:     func(string) bool { return !limited },
		Fail:      func(string) {},
		Path:      "/p",
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	h := site.Wrap(srv.Handler())
	names := namesFor("/p")
	do := func(method, p string, body []byte, hdr map[string]string) *httptest.ResponseRecorder {
		var rd io.Reader
		if body != nil {
			rd = bytes.NewReader(body)
		}
		r := httptest.NewRequest(method, p, rd)
		for k, v := range hdr {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	missing := do(http.MethodPost, "/nope", []byte("x"), nil)
	if missing.Code != http.StatusNotFound {
		t.Fatalf("missing path: %d", missing.Code)
	}
	sid := strings.Repeat("ab", 16)
	cookieSid := names.id + "=" + sid + "; " + names.tag + "=" + strings.Repeat("00", tagLen) + "; " + names.st + "=1.0.0"
	_, good, _ := proto.ClientBegin(key, proto.CarrierHTTP, "x")
	for _, c := range []struct {
		name   string
		method string
		path   string
		body   []byte
		hdr    map[string]string
		limit  bool
	}{
		{"big hello", http.MethodPost, pathHello, make([]byte, 1000), nil, false},
		{"bad hello", http.MethodPost, pathHello, []byte("x"), nil, false},
		{"rate-limited hello", http.MethodPost, pathHello, good, nil, true},
		{"GET hello", http.MethodGet, pathHello, nil, nil, false},
		{"auth without id", http.MethodPost, pathAuth, make([]byte, 32), nil, false},
		{"auth unknown id", http.MethodPost, pathAuth, make([]byte, 32), map[string]string{hdrCid: sid}, false},
		{"auth big body", http.MethodPost, pathAuth, make([]byte, 1000), map[string]string{hdrCid: sid}, false},
		{"up unknown sid", http.MethodPost, pathUp, []byte("x"), map[string]string{hdrSid: sid, hdrSeq: "1"}, false},
		{"up unknown sid, cookie", http.MethodPost, pathUp, []byte("x"), map[string]string{"Cookie": cookieSid}, false},
		{"up without seq", http.MethodPost, pathUp, []byte("x"), map[string]string{hdrSid: sid}, false},
		{"down unknown sid", http.MethodPost, pathDown, nil, map[string]string{hdrSid: sid, hdrAck: "0"}, false},
		{"down unknown sid, cookie", http.MethodPost, pathDown, nil, map[string]string{"Cookie": cookieSid}, false},
		{"close unknown sid", http.MethodPost, pathClose, nil, map[string]string{hdrSid: sid}, false},
		{"bad sid", http.MethodPost, pathDown, nil, map[string]string{hdrSid: "zz"}, false},
	} {
		limited = c.limit
		w := do(c.method, c.path, c.body, c.hdr)
		if w.Code != missing.Code || w.Body.String() != missing.Body.String() || !reflect.DeepEqual(w.Header(), missing.Header()) {
			t.Errorf("%s: %d %v, a missing path: %d %v", c.name, w.Code, w.Header(), missing.Code, missing.Header())
		}
	}
	limited = false
	// A session the server handed out and closed still gets 410 (what clients before
	// 0.9.1 need to reconnect at once); only someone who saw the real id can ask.
	srv.mu.Lock()
	srv.addGone(sid, time.Now())
	srv.mu.Unlock()
	if w := do(http.MethodPost, pathDown, nil, map[string]string{hdrSid: sid, hdrAck: "0"}); w.Code != http.StatusGone {
		t.Fatalf("ended session: %d, want 410", w.Code)
	}
}

// F1-04: with unknown session ids answered by the decoy's 404, the client must
// still notice a lost session (the exit restarted) at once, not after failAfter.
func TestAuditClientSeesLostSession(t *testing.T) {
	key, _ := auth.Generate()
	kr, _ := auth.NewKeyring(key)
	path := "/p"
	var mu sync.Mutex
	cur := http.StripPrefix(path, auditServer(t, kr, path).Handler())
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hh := cur
		mu.Unlock()
		hh.ServeHTTP(w, r)
	})
	o := auditTLS(t, h, path)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, _, err := Dial(ctx, o, key, "v")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	mu.Lock()
	cur = http.StripPrefix(path, auditServer(t, kr, path).Handler()) // a restarted exit: no record of the session
	mu.Unlock()
	t0 := time.Now()
	_, _ = c.Write([]byte("hello")) // an upstream chunk and the next poll both meet the new server
	end := c.(*clientConn).EndInfo(8 * time.Second)
	if end.Reason != carrier.EndClosedByPeer || time.Since(t0) > 6*time.Second {
		t.Fatalf("lost session: %+v after %v", end, time.Since(t0))
	}
}
