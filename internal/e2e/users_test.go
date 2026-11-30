package e2e

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"hstun/internal/auth"
	"hstun/internal/client"
	"hstun/internal/config"
)

// userEnv starts an exit-side server (role entry here, as in the other tests:
// the server owns the forward) with per-user keys switched on.
func userEnv(t *testing.T) (*env, []byte, string) {
	master := filepath.Join(t.TempDir(), "master")
	m, _ := auth.Generate()
	if err := auth.WriteKeyFile(master, m); err != nil {
		t.Fatal(err)
	}
	revoked := filepath.Join(t.TempDir(), "revoked")
	if err := os.WriteFile(revoked, []byte("# revoked user ids\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e := startServerOpt(t, []string{"ws", "http"}, func(c *config.ServerFile) {
		c.Server.UserMasterFiles = []string{master}
		c.Server.UsersRevokedFile = revoked
	})
	return e, m, revoked
}

func (e *env) startUser(t *testing.T, carrierName string, key []byte, tok auth.UserToken) (*client.Client, context.CancelFunc) {
	t.Helper()
	cfg := config.DefaultClient()
	cl := &cfg.Client
	cl.Server, cl.Carrier, cl.Conns, cl.Secret, cl.UserToken = e.tunnel, carrierName, 1, key, tok.Hex()
	cl.Name, cl.WSPath, cl.HTTPPath = "ignored", "/hs/ws", "/hs/h"
	cl.TLSVerify, cl.CAFile, cl.Ping, cl.IdleTimeout = "ca_file", e.certPath, "2s", "30s"
	cfg.Forward = []config.Forward{{Name: "x1", Target: e.echo}}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	c, err := client.New(cfg, e.log)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return c, cancel
}

func TestPerUserKeys(t *testing.T) {
	e, m, revoked := userEnv(t)
	for _, carrierName := range []string{"ws", "http"} {
		tok, _ := auth.NewUserToken(time.Now().Add(time.Hour), 0)
		_, cancel := e.startUser(t, carrierName, auth.UserKey(m, tok), tok)
		waitFor(t, 10*time.Second, func() bool { return e.srv.Sessions() >= 1 })
		if err := roundTrip(e.fwd, 256<<10); err != nil {
			t.Fatalf("%s: traffic with a user key: %v", carrierName, err)
		}
		cancel()
		waitFor(t, 10*time.Second, func() bool { return e.srv.Sessions() == 0 })
	}
	ok0 := e.srv.HandshakeFailures()

	// an expired key, a key from another master and a changed token are refused
	expired, _ := auth.NewUserToken(time.Now().Add(time.Second), 0)
	time.Sleep(1100 * time.Millisecond)
	e.startUser(t, "ws", auth.UserKey(m, expired), expired)
	other, _ := auth.Generate()
	tok2, _ := auth.NewUserToken(time.Time{}, 0)
	e.startUser(t, "ws", auth.UserKey(other, tok2), tok2)
	tampered := tok2
	tampered.Mbit = 1000 // a user raising its own limit
	e.startUser(t, "ws", auth.UserKey(m, tok2), tampered)
	waitFor(t, 10*time.Second, func() bool { return e.srv.HandshakeFailures() >= ok0+3 })
	if e.srv.Sessions() != 0 {
		t.Fatal("a refused user key got a session")
	}

	// revoking a connected user closes its session and keeps it out
	live, _ := auth.NewUserToken(time.Time{}, 0)
	e.startUser(t, "ws", auth.UserKey(m, live), live)
	waitFor(t, 10*time.Second, func() bool { return e.srv.Sessions() == 1 })
	if err := os.WriteFile(revoked, []byte(live.IDHex()+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 12*time.Second, func() bool { return e.srv.Sessions() == 0 })
	time.Sleep(2 * time.Second)
	if e.srv.Sessions() != 0 {
		t.Fatal("a revoked user connected again")
	}
}
