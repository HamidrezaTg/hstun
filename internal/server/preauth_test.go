package server

import (
	"context"
	"crypto/tls"
	"io"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"hstun/internal/auth"
	"hstun/internal/config"
	"hstun/internal/testutil"
)

// preServer starts an exit-role server with TLS on loopback.
func preServer(t *testing.T, mut func(*config.ServerFile)) *Server {
	t.Helper()
	cert, key := testutil.Cert(t)
	secret := filepath.Join(t.TempDir(), "secret")
	k, _ := auth.Generate()
	if err := auth.WriteKeyFile(secret, k); err != nil {
		t.Fatal(err)
	}
	cfg := &config.ServerFile{Server: config.ServerSection{
		Role: config.RoleExit, Listen: "127.0.0.1:0", TLSCert: cert, TLSKey: key,
		Carriers: []string{"ws"}, WSPath: "/hs/ws", HTTPPath: "/hs/h", SecretFiles: []string{secret},
		MaxConns: 1024, MaxConnsPerIP: 0, MaxSessionsPerKey: 16, MaxStreamsPerSession: 256,
		AuthFailPerMinPerIP: 50, IdleTimeout: "30s",
	}}
	if mut != nil {
		mut(cfg)
	}
	s, err := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Listen(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); _ = s.Serve(ctx) }()
	t.Cleanup(func() { cancel(); wg.Wait() })
	return s
}

func silent(t *testing.T, addr string, n int) []net.Conn {
	t.Helper()
	var out []net.Conn
	for i := 0; i < n; i++ {
		c, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, c)
	}
	t.Cleanup(func() {
		for _, c := range out {
			_ = c.Close()
		}
	})
	return out
}

func closed(c net.Conn, within time.Duration) bool {
	_ = c.SetReadDeadline(time.Now().Add(within))
	_, err := c.Read(make([]byte, 1))
	ne, ok := err.(net.Error)
	return err != nil && !(ok && ne.Timeout())
}

func get(addr string) error {
	tr := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}} //nolint:gosec // test server
	defer tr.CloseIdleConnections()
	cl := &http.Client{Transport: tr, Timeout: 5 * time.Second}
	r, err := cl.Get("https://" + addr + "/")
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, r.Body)
	return r.Body.Close()
}

// Audit F2-03: silent connections (slow TLS) from one source could fill
// max_conns. Now one source has at most maxPreAuthPerSource of them, and a full
// max_conns closes the oldest slow one so a real client still gets in.
func TestPreAuthPerSourceAndEviction(t *testing.T) {
	s := preServer(t, func(c *config.ServerFile) { c.Server.MaxConns = 40 })
	addr := s.Addr().String()
	cs := silent(t, addr, maxPreAuthPerSource+4)
	waitFor(t, func() bool { return s.pre.count() == maxPreAuthPerSource })
	refused := 0
	for _, c := range cs[maxPreAuthPerSource:] {
		if closed(c, 2*time.Second) {
			refused++
		}
	}
	if refused != 4 || s.pre.refused.Load() != 4 {
		t.Fatalf("%d connections over the per-source cap closed (refused counter %d), want 4", refused, s.pre.refused.Load())
	}
	// the cap is per source: lower it so the global cap is what fills, then
	// a real client must still be served once the silent ones are old enough
	s.pre.mu.Lock()
	s.pre.perSource = 0
	s.pre.mu.Unlock()
	silent(t, addr, 40-maxPreAuthPerSource)
	waitFor(t, func() bool { return s.pre.count() == 40 })
	time.Sleep(preAuthEvictAge + 100*time.Millisecond)
	if err := get(addr); err != nil {
		t.Fatalf("a client could not get in with max_conns full of silent connections: %v", err)
	}
	if s.pre.evicted.Load() == 0 {
		t.Fatal("no silent connection was evicted")
	}
}

// TLS and the first request's headers share one window: a client that finishes
// TLS and then trickles its headers is closed at the end of the window, not
// 10 s after the handshake.
func TestPreAuthWindowCoversHeaders(t *testing.T) {
	s := preServer(t, nil)
	s.pre.window.Store(int64(1500 * time.Millisecond))
	c, err := tls.Dial("tcp", s.Addr().String(), &tls.Config{InsecureSkipVerify: true, NextProtos: []string{"http/1.1"}}) //nolint:gosec // test server
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	start := time.Now()
	done := make(chan time.Duration, 1)
	go func() {
		_, _ = io.Copy(io.Discard, c)
		done <- time.Since(start)
	}()
	hdr := "GET / HTTP/1.1\r\nHost: x\r\nX-Slow: "
	for i := 0; i < len(hdr); i++ {
		if _, err := c.Write([]byte{hdr[i]}); err != nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
		if time.Since(start) > 4*time.Second {
			break
		}
	}
	select {
	case d := <-done:
		if d > 3*time.Second {
			t.Fatalf("closed after %v, want about the 1.5 s window", d)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a client trickling its headers was not closed")
	}
	// a normal request still works, and its connection leaves the pre-auth set
	if err := get(s.Addr().String()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return s.pre.count() == 0 })
}

// The per-source key groups IPv6 by /64 (netx.IPKey); trusted proxies are exempt.
func TestPreAuthSourceKeys(t *testing.T) {
	p := newPreAuth(2, testRanges(t))
	mk := func(ip string) net.Conn {
		return fakeConn{remote: &net.TCPAddr{IP: net.ParseIP(ip), Port: 1}}
	}
	if p.wrap(mk("2001:db8:1:2::1")) == nil || p.wrap(mk("2001:db8:1:2:ffff::9")) == nil {
		t.Fatal("first two of a /64 refused")
	}
	if p.wrap(mk("2001:db8:1:2:abcd::1")) != nil {
		t.Fatal("a third address of the same /64 was accepted")
	}
	if p.wrap(mk("2001:db8:1:3::1")) == nil {
		t.Fatal("another /64 was refused")
	}
	for i := 0; i < 5; i++ {
		if p.wrap(mk("173.245.48.9")) == nil {
			t.Fatal("a trusted proxy peer was capped")
		}
	}
}

type fakeConn struct {
	net.Conn
	remote net.Addr
}

func (f fakeConn) RemoteAddr() net.Addr               { return f.remote }
func (f fakeConn) Close() error                       { return nil }
func (f fakeConn) SetReadDeadline(t time.Time) error  { return nil }
func (f fakeConn) SetWriteDeadline(t time.Time) error { return nil }

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("condition not reached")
}
