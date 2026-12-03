package e2e

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"hstun/internal/agent"
	"hstun/internal/auth"
	"hstun/internal/config"
	"hstun/internal/pair"
)

func spkiOf(t *testing.T, certPath string) string {
	t.Helper()
	b, err := os.ReadFile(certPath)
	if err != nil {
		t.Fatal(err)
	}
	blk, _ := pem.Decode(b)
	c, err := x509.ParseCertificate(blk.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	s := sha256.Sum256(c.RawSubjectPublicKeyInfo)
	return hex.EncodeToString(s[:])
}

// twoExits starts two direct exits that share one secret (so a subscription's lines for them are two paths of one group) and
// returns them with the share lines.
func twoExits(t *testing.T) (a, b *direct, lines []string) {
	t.Helper()
	secret := filepath.Join(t.TempDir(), "secret")
	k, _ := auth.Generate()
	if err := auth.WriteKeyFile(secret, k); err != nil {
		t.Fatal(err)
	}
	share := func(c *config.ServerFile) { c.Server.SecretFiles = []string{secret} }
	a = startDirectServerMut(t, []string{"ws"}, false, 256, share)
	b = startDirectServerMut(t, []string{"ws"}, false, 256, share)
	for i, d := range []*direct{a, b} {
		code := pair.Code{Server: d.tunnel, Carrier: "ws", WSPath: "/hs/ws", HTTPPath: "/hs/h", TLS: "spki", SPKI: spkiOf(t, d.certPath), Secret: hex.EncodeToString(k)}
		line, err := pair.Line(code.String(), fmt.Sprintf("Test · ws %c", 'a'+i))
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, line)
	}
	return a, b, lines
}

func agentConfig(t *testing.T, subURL string) *config.ClientFile {
	t.Helper()
	cfg := config.DefaultClient()
	cl := &cfg.Client
	cl.Role = config.RoleEntry
	cl.Subscription = subURL
	cl.Name = "agent-test"
	cl.Ping, cl.IdleTimeout, cl.DrainTimeout, cl.DialStagger = "2s", "30s", "0s", "0s"
	cl.StateDir = t.TempDir()
	cl.SpeedTop, cl.EdgeCheck = 0, "off"
	off := false
	cl.Report = &off
	cfg.Forward = []config.Forward{{Name: "x1", Listen: "127.0.0.1:0"}}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	return cfg
}

// The agent fetches a subscription with two paths of one group, runs the best one, and moves to the other when its exit dies.
func TestAgentSwitchesWhenThePathDies(t *testing.T) {
	a, b, lines := twoExits(t)
	var hits atomic.Int32
	var ua atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		ua.Store(r.Header.Get("User-Agent"))
		w.Header().Set("PTunnel-Report", "1")
		_, _ = w.Write([]byte(strings.Join(lines, "\n") + "\n"))
	}))
	defer srv.Close()

	ag, err := agent.New(agentConfig(t, srv.URL+"/sub/token"), quiet(), "9.9.9")
	if err != nil {
		t.Fatal(err)
	}
	if err := ag.Listen(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = ag.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })

	if u, _ := ua.Load().(string); u != "hstun-agent/9.9.9" {
		// the first fetch happens inside Run: wait for it below
		_ = u
	}
	waitFor(t, 20*time.Second, func() bool {
		id, _ := ag.Active()
		return id != "" && roundTrip(ag.ForwardAddr("x1").String(), 4096) == nil
	})
	if u, _ := ua.Load().(string); u != "hstun-agent/9.9.9" {
		t.Fatalf("subscription User-Agent %q", u)
	}
	first, firstName := ag.Active()
	victim, other := a, b
	if strings.HasSuffix(firstName, "b") {
		victim, other = b, a
	}
	_ = other
	victim.stop() // the exit of the active path dies
	waitFor(t, 60*time.Second, func() bool {
		id, _ := ag.Active()
		return id != first && roundTrip(ag.ForwardAddr("x1").String(), 4096) == nil
	})
	ev := ag.Events()
	if len(ev) != 1 || ev[0].From != firstName || ev[0].Why == "" {
		t.Fatalf("events %+v", ev)
	}
	st := ag.Stats()["agent"].(map[string]any)
	if act := st["active"].(map[string]any); act["why"] == "" || act["name"] == firstName {
		t.Fatalf("stats %+v", act)
	}
	for _, k := range []string{"Raw", "secret"} {
		if strings.Contains(fmt.Sprint(st), k) {
			t.Fatalf("the stats mention %s", k)
		}
	}
	// the state file keeps no secret
	if b, err := os.ReadFile(filepath.Join(ag.StateDir(), "paths.json")); err == nil && strings.Contains(string(b), "hstun://") {
		t.Fatal("paths.json holds a share line")
	}
}

// A pinned path is never left, even when it is dead.
func TestAgentPinnedPathStays(t *testing.T) {
	a, _, lines := twoExits(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strings.Join(lines, "\n") + "\n"))
	}))
	defer srv.Close()
	cfg := agentConfig(t, srv.URL)
	cfg.Client.Path = "Test · ws a"
	ag, err := agent.New(cfg, quiet(), "9.9.9")
	if err != nil {
		t.Fatal(err)
	}
	if err := ag.Listen(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = ag.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	waitFor(t, 20*time.Second, func() bool {
		_, n := ag.Active()
		return n == "Test · ws a" && roundTrip(ag.ForwardAddr("x1").String(), 4096) == nil
	})
	a.stop()
	time.Sleep(20 * time.Second)
	if _, n := ag.Active(); n != "Test · ws a" || len(ag.Events()) != 0 {
		t.Fatalf("left the pinned path: %q %+v", n, ag.Events())
	}
}
