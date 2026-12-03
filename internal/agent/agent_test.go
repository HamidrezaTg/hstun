package agent

import (
	"context"
	"encoding/hex"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hstun/internal/auth"
	"hstun/internal/config"
	"hstun/internal/pair"
	"hstun/internal/paths"
	"hstun/internal/sub"
)

func line(t *testing.T, server, carrier, name, connect string) string {
	t.Helper()
	k, _ := auth.Generate()
	c := pair.Code{Server: server, Carrier: carrier, Secret: hex.EncodeToString(k), Connect: connect}
	l, err := pair.Line(c.String(), name)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func baseCfg(t *testing.T) *config.ClientFile {
	cfg := config.DefaultClient()
	cfg.Client.Role = config.RoleEntry
	cfg.Client.Subscription = "https://panel.example/sub/tok"
	cfg.Client.StateDir = t.TempDir()
	cfg.Forward = []config.Forward{{Name: "x1", Listen: "127.0.0.1:0"}}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestConfigFor(t *testing.T) {
	base := baseCfg(t)
	e := sub.Entry{Raw: line(t, "hel.example.org:443", "chunk", "Hel chunk", "104.16.0.1:443"), Name: "Hel chunk", Key: "k1"}
	p, err := paths.FromEntry(e)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := ConfigFor(base, p, nil)
	if err != nil {
		t.Fatal(err)
	}
	cl := cfg.Client
	if cl.Server != "hel.example.org:443" || cl.Carrier != "chunk" || cl.Conns != 1 || len(cl.Secret) != 32 || cl.Subscription != "" || cl.TLSVerify != "system" ||
		len(cl.Connect) != 1 || cl.Connect[0] != "104.16.0.1:443" || len(cfg.Forward) != 1 {
		t.Fatalf("%+v", cl)
	}
	cfg, _ = ConfigFor(base, p, []string{"1.1.1.1:443", "2.2.2.2:443"})
	if len(cfg.Client.Connect) != 2 {
		t.Fatal("the verified list replaces the line's own")
	}
	if base.Client.Server != "" || base.Client.Subscription == "" {
		t.Fatal("the base config was changed")
	}
	// a join code has no secret
	if _, err := ConfigFor(base, paths.Path{Raw: "hstun-join:c2VydmVyPXg6NDQzCg=="}, nil); err == nil {
		t.Fatal("a line without a secret must be refused")
	}
}

func newAgent(t *testing.T) *Agent {
	a, err := New(baseCfg(t), slog.New(slog.NewTextHandler(io.Discard, nil)), "t")
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestForeignSubscriptionIsRefusedAndOldServersKept(t *testing.T) {
	a := newAgent(t)
	l1, l2 := line(t, "a.example.org:443", "ws", "A", ""), line(t, "b.example.org:443", "http", "B", "")
	a.fetchHook = func(context.Context) (sub.Result, error) {
		return sub.Parse([]byte(l1+"\n"+l2+"\n"), nil)
	}
	if err := a.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(a.Paths()) != 2 {
		t.Fatal(len(a.Paths()))
	}
	a.fetchHook = func(context.Context) (sub.Result, error) {
		return sub.Parse([]byte(l1+"\nvless://uuid@host:443?type=ws#x\n"), nil)
	}
	err := a.Refresh(context.Background())
	if err == nil || !strings.Contains(err.Error(), "can't use") {
		t.Fatalf("foreign link accepted: %v", err)
	}
	if len(a.Paths()) != 2 {
		t.Fatal("a refused refresh must keep the old servers")
	}
	a.fetchHook = func(context.Context) (sub.Result, error) { return sub.Parse([]byte("# empty\n"), nil) }
	if a.Refresh(context.Background()) == nil || len(a.Paths()) != 2 {
		t.Fatal("an empty answer must keep the old servers")
	}
	// the cache (0600) lets a new agent start without the panel
	st, err := os.Stat(filepath.Join(a.dir, "subscription.cache"))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("cache: %v %v", st, err)
	}
	b, _ := New(a.cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), "t")
	if !b.loadCache() || len(b.Paths()) != 2 {
		t.Fatal("cache not used")
	}
}

func TestGroupSelection(t *testing.T) {
	a := newAgent(t)
	l1, l2 := line(t, "a.example.org:443", "ws", "Alpha", ""), line(t, "b.example.org:443", "ws", "Beta", "") // different secrets: two servers
	a.fetchHook = func(context.Context) (sub.Result, error) { return sub.Parse([]byte(l1+"\n"+l2+"\n"), nil) }
	_ = a.Refresh(context.Background())
	if a.group.Name != "Alpha" {
		t.Fatal(a.group.Name)
	}
	a.cfg.Client.Group = "beta"
	_ = a.Refresh(context.Background())
	if a.group.Name != "Beta" {
		t.Fatal(a.group.Name)
	}
	a.cfg.Client.Group = "nope"
	if err := a.Refresh(context.Background()); err == nil || !strings.Contains(err.Error(), "Alpha") {
		t.Fatal(err)
	}
}

func TestStateFileHoldsNoSecret(t *testing.T) {
	a := newAgent(t)
	l1 := line(t, "a.example.org:443", "ws", "A", "")
	a.fetchHook = func(context.Context) (sub.Result, error) { return sub.Parse([]byte(l1+"\n"), nil) }
	_ = a.Refresh(context.Background())
	b, err := os.ReadFile(filepath.Join(a.dir, "paths.json"))
	if err != nil || strings.Contains(string(b), "hstun://") || strings.Contains(string(b), "secret") {
		t.Fatalf("%s %v", b, err)
	}
	s := loadState(a.dir)
	if s.LastSub == 0 {
		t.Fatal("state not reloaded")
	}
}

func TestParseBytesAndConfigKeys(t *testing.T) {
	for in, want := range map[string]int64{"5MB": 5 << 20, "5MiB": 5 << 20, "512KB": 512 << 10, "1048576": 1 << 20, " 2 mb ": 2 << 20} {
		if got, err := config.ParseBytes(in); err != nil || got != want {
			t.Errorf("%q: %d %v", in, got, err)
		}
	}
	if _, err := config.ParseBytes("lots"); err == nil {
		t.Fatal("bad size")
	}
	cfg := baseCfg(t)
	for _, c := range []struct {
		mut func(*config.ClientSection)
		ok  bool
	}{
		{func(c *config.ClientSection) {}, true},
		{func(c *config.ClientSection) { c.EdgeCheck = "12h" }, false},
		{func(c *config.ClientSection) { c.EdgeCheck = "off" }, true},
		{func(c *config.ClientSection) { c.SpeedBytes = "1KB" }, false},
		{func(c *config.ClientSection) { c.SpeedTop = 50 }, false},
		{func(c *config.ClientSection) { c.SubscriptionInterval = "1m" }, false},
		{func(c *config.ClientSection) { c.Subscription = "ftp://x" }, false},
		{func(c *config.ClientSection) { c.Role = config.RoleExit }, false},
	} {
		x := *cfg
		c.mut(&x.Client)
		err := x.Validate()
		if (err == nil) != c.ok {
			t.Errorf("%v", err)
		}
	}
}
