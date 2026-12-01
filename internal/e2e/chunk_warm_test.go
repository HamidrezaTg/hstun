package e2e

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"hstun/internal/client"
	"hstun/internal/config"
	"hstun/internal/testutil"
)

// warmRun moves 1 MB each way through a chunk client with chunk_warm = warm
// over a path with latency and a per-connection budget, then stays idle for
// idle; it returns the speed and the connections dialed during the idle time.
func warmRun(t *testing.T, warm int, idle time.Duration) (float64, int64) {
	e := startServer(t, []string{"ws", "http"})
	lat, _ := testutil.Forwarder(t, e.tunnel, 30*time.Millisecond)
	proxy, cuts, conns := testutil.CountingBudgetProxy(t, lat, 24<<10, 64<<10)
	cfg := &config.ClientFile{
		Client: config.ClientSection{
			Server: proxy, Carrier: "chunk", Conns: 1, ChunkParallel: 16, ChunkWarm: warm,
			SecretFile: e.secret, Name: "test", WSPath: "/hs/ws", HTTPPath: "/hs/h",
			TLSVerify: "ca_file", CAFile: e.certPath, Ping: "25s", IdleTimeout: "5m",
		},
		Forward: []config.Forward{{Name: "x1", Target: e.echo}},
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
	mbps := bulk(t, e.fwd, 1<<20)
	if n := cuts.Load(); n != 0 {
		t.Fatalf("warm %d: budget exceeded on %d connections", warm, n)
	}
	time.Sleep(6 * time.Second) // warm connections left from the transfer expire
	var idleConns atomic.Int64
	idleConns.Store(conns.Load())
	time.Sleep(idle)
	n := conns.Load() - idleConns.Load()
	if err := roundTrip(e.fwd, 64<<10); err != nil {
		t.Fatalf("warm %d: the tunnel does not carry data after the idle time: %v", warm, err)
	}
	return mbps, n
}

// chunk_warm dials ahead only while traffic moves: an idle session dials no more
// than one without warm connections.
func TestChunkWarmCostsNothingWhenIdle(t *testing.T) {
	if testing.Short() {
		t.Skip("about a minute")
	}
	cold, coldIdle := warmRun(t, -1, 25*time.Second)
	hot, hotIdle := warmRun(t, 8, 25*time.Second)
	t.Logf("chunk_warm off: %.2f MB/s, %d connections in 25 s idle; chunk_warm 8: %.2f MB/s, %d connections", cold, coldIdle, hot, hotIdle)
	if hotIdle > coldIdle+2 {
		t.Fatalf("idle session with chunk_warm 8 dialed %d connections in 25 s, without %d", hotIdle, coldIdle)
	}
}
