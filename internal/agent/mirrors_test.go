package agent

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func mirrorAgent(t *testing.T, srvs ...*httptest.Server) (*Agent, *bytes.Buffer) {
	t.Helper()
	var buf bytes.Buffer
	cfg := baseCfg(t)
	a, err := New(cfg, slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})), "t")
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	for _, s := range srvs {
		pool.AddCert(s.Certificate())
	}
	a.httpTune = func(tr *http.Transport) { tr.TLSClientConfig = &tls.Config{RootCAs: pool} }
	return a, &buf
}

func TestSubscriptionMirrors(t *testing.T) {
	l1 := line(t, "a.example.org:443", "ws", "A", "")
	body := l1 + "\n"
	var hits1, hits2, uaBad atomic.Int32
	// mirror 1 answers an HTTP error, mirror 2 is good
	m1 := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits1.Add(1)
		http.Error(w, "no", http.StatusBadGateway)
	}))
	defer m1.Close()
	m2 := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits2.Add(1)
		if r.Header.Get("User-Agent") != "hstun-agent/t" {
			uaBad.Add(1)
		}
		_, _ = w.Write([]byte(body))
	}))
	defer m2.Close()
	secretPath := "/sub/SECRET-TOKEN-main"
	mirrorURLs := m1.URL + "/m/SECRET-TOKEN-1, " + m2.URL + "/m/SECRET-TOKEN-2"
	var mainUp atomic.Bool
	mainUp.Store(true)
	main := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !mainUp.Load() {
			http.Error(w, "down", http.StatusInternalServerError)
			return
		}
		w.Header().Set("PTunnel-Mirrors", mirrorURLs)
		_, _ = w.Write([]byte(body))
	}))
	defer main.Close()

	a, logs := mirrorAgent(t, m1, m2)
	a.mu.Lock()
	a.cfg.Client.Subscription = main.URL + secretPath
	a.mu.Unlock()
	ctx := context.Background()
	if err := a.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if a.subSrc != 0 || len(a.mirrors) != 2 || hits1.Load() != 0 {
		t.Fatalf("main answered: src %d mirrors %d", a.subSrc, len(a.mirrors))
	}
	st, err := os.Stat(filepath.Join(a.dir, mirrorsFile))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("mirrors file: %v %v", st, err)
	}

	mainUp.Store(false) // HTTP 500 from the main URL
	if err := a.Refresh(ctx); err != nil {
		t.Fatalf("mirrors did not help: %v", err)
	}
	if a.subSrc != 2 || hits1.Load() != 1 || hits2.Load() != 1 || uaBad.Load() != 0 {
		t.Fatalf("src %d hits %d/%d ua-bad %d", a.subSrc, hits1.Load(), hits2.Load(), uaBad.Load())
	}
	stats := a.agentStats(nil)["subscription"].(map[string]any)
	if stats["source"] != "mirror 2" || stats["mirrors"] != 2 {
		t.Fatalf("stats %+v", stats)
	}
	// a mirror's answer without its own list keeps the list; the main URL back means "main" again
	if len(a.mirrors) != 2 {
		t.Fatal("the mirrors were dropped by a mirror's answer")
	}
	mainUp.Store(true)
	if err := a.Refresh(ctx); err != nil || a.subSrc != 0 {
		t.Fatalf("back on main: %v %d", err, a.subSrc)
	}

	// a new agent finds the mirrors next to the cache, and uses them when the main address does not answer at all
	main.Close()
	b, logs2 := mirrorAgent(t, m1, m2)
	b.cfg.Client.Subscription = main.URL + secretPath
	b.cfg.Client.StateDir = a.dir
	b.dir = a.dir
	if !b.loadCache() || len(b.mirrors) != 2 {
		t.Fatalf("cache %d mirrors", len(b.mirrors))
	}
	if err := b.Refresh(ctx); err != nil || b.subSrc != 2 {
		t.Fatalf("connect refused on main: %v src %d", err, b.subSrc)
	}
	// the main address answers with no mirrors: the saved ones go
	main2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(body)) }))
	defer main2.Close()
	b.cfg.Client.Subscription = main2.URL
	if err := b.Refresh(ctx); err != nil || len(b.mirrors) != 0 {
		t.Fatalf("%v %d", err, len(b.mirrors))
	}
	if _, err := os.Stat(filepath.Join(a.dir, mirrorsFile)); err == nil {
		t.Fatal("mirrors file kept")
	}

	// no URL (they are secrets) in the logs or the stats
	for _, s := range []string{logs.String(), logs2.String(), fmt.Sprint(a.agentStats(nil)), fmt.Sprint(b.agentStats(nil))} {
		for _, secret := range []string{"SECRET-TOKEN"} {
			if strings.Contains(s, secret) {
				t.Fatalf("a URL leaked (%q): %.300s", secret, s)
			}
		}
	}
}

func TestMirrorsNotTriedForAnAnsweredBadSubscription(t *testing.T) {
	var mirrorHits atomic.Int32
	m := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { mirrorHits.Add(1) }))
	defer m.Close()
	main := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("PTunnel-Mirrors", m.URL+"/x")
		_, _ = w.Write([]byte("vless://u@h:443?type=ws#x\n"))
	}))
	defer main.Close()
	a, _ := mirrorAgent(t, m)
	a.cfg.Client.Subscription = main.URL
	a.mirrors = []string{m.URL + "/x"}
	err := a.Refresh(context.Background())
	if err == nil || !strings.Contains(err.Error(), "can't use") || mirrorHits.Load() != 0 {
		t.Fatalf("foreign answer: %v, mirror hits %d", err, mirrorHits.Load())
	}
}

func TestAllAddressesFail(t *testing.T) {
	m := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "no", 503) }))
	defer m.Close()
	a, _ := mirrorAgent(t, m)
	a.cfg.Client.Subscription = "http://127.0.0.1:1/sub/SECRET-TOKEN"
	a.mirrors = []string{m.URL + "/SECRET-TOKEN-m"}
	err := a.Refresh(context.Background())
	if err == nil || !strings.Contains(err.Error(), "1 mirror(s) failed") || strings.Contains(err.Error(), "SECRET-TOKEN") {
		t.Fatalf("%v", err)
	}
}
