package e2e

import (
	"context"
	"strings"
	"testing"
	"time"

	"hstun/internal/auth"
	"hstun/internal/cfprobe"
	"hstun/internal/config"
	"hstun/internal/testutil"
)

func cfprobeCfg(t *testing.T, d *direct, addr string) cfprobe.Config {
	t.Helper()
	k, err := auth.LoadKeyFile(d.secret)
	if err != nil {
		t.Fatal(err)
	}
	return cfprobe.Config{
		Server: "localhost:443", Dial: addr, Path: "/hs/h", Key: k, TLSVerify: "ca_file", CAFile: d.certPath,
		Exps: []string{"A"}, MaxBytes: 128 << 10, Budget: 8 << 20, Stall: 500 * time.Millisecond, Resolution: 2048,
	}
}

// The real server with cfprobe = true: the experiment finds the cut a budget
// proxy imposes (20 KB up, 48 KB down), through the server's own mux, decoy and TLS.
func TestCFProbeThroughServer(t *testing.T) {
	d := startDirectServerMut(t, []string{"http"}, false, 256, func(c *config.ServerFile) { c.Server.CFProbe = true })
	edge, _ := testutil.BudgetProxy(t, d.tunnel, 20<<10, 48<<10)
	cfg := cfprobeCfg(t, d, edge)
	cfg.Exps = []string{"A"}
	cfg.Stall = 400 * time.Millisecond
	tt, err := cfprobe.NewTester(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	down := tt.Search(ctx, cfprobe.Variant{Factor: "base", ALPN: "http/1.1"}, "down")
	up := tt.Search(ctx, cfprobe.Variant{Factor: "base", ALPN: "http/1.1"}, "up")
	// BudgetProxy swallows a whole 16 KB read that crosses the budget, so it may cut up to 16 KB early
	if !down.Cut || down.ThresholdWire > 48<<10 || down.ThresholdWire < 30<<10 {
		t.Errorf("down: %+v", down)
	}
	if !up.Cut || up.ThresholdWire > 20<<10 || up.ThresholdWire < 4<<10 {
		t.Errorf("up: %+v", up)
	}
}

func TestCFProbeOffByDefault(t *testing.T) {
	d := startDirectServer(t, []string{"http"}, false)
	_, err := cfprobe.Run(context.Background(), cfprobeCfg(t, d, d.tunnel))
	if err == nil || !strings.Contains(err.Error(), "cfprobe is off") {
		t.Fatalf("err = %v", err)
	}
}

func TestCFProbeSeparateKeyFile(t *testing.T) {
	dir := t.TempDir()
	kf := dir + "/probe.key"
	pk, _ := auth.Generate()
	if err := auth.WriteKeyFile(kf, pk); err != nil {
		t.Fatal(err)
	}
	d := startDirectServerMut(t, []string{"http"}, false, 256, func(c *config.ServerFile) { c.Server.CFProbe = true; c.Server.CFProbeKeyFile = kf })
	cfg := cfprobeCfg(t, d, d.tunnel)
	if _, err := cfprobe.Run(context.Background(), cfg); err == nil || !strings.Contains(err.Error(), "cfprobe is off") {
		t.Fatalf("the hstun secret must not work when a probe key file is set: %v", err)
	}
	cfg.Key = pk
	cfg.Exps = []string{"A"}
	cfg.MaxBytes = 16 << 10
	if _, err := cfprobe.Run(context.Background(), cfg); err != nil {
		t.Fatalf("probe key: %v", err)
	}
}
