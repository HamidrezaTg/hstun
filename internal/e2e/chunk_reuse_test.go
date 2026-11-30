package e2e

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"hstun/internal/client"
	"hstun/internal/config"
	"hstun/internal/testutil"
)

// startReuseClient starts a chunk client with chunk_reuse set to reuse ("" = default).
func (e *env) startReuseClient(t *testing.T, server, reuse string) *client.Client {
	t.Helper()
	cfg := &config.ClientFile{
		Client: config.ClientSection{
			Server: server, Carrier: "chunk", Conns: 1, ChunkReuse: reuse,
			SecretFile: e.secret, Name: "test", WSPath: "/hs/ws", HTTPPath: "/hs/h",
			TLSVerify: "ca_file", CAFile: e.certPath, Ping: "2s", IdleTimeout: "30s",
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
	return c
}

// reuseWorkload is the same transfer for both runs: a bulk echo, interactive
// small round trips with pauses between them (what a browser in the tunnel
// does), then an idle stretch. It returns connections per second through the
// proxy while it ran.
func reuseWorkload(t *testing.T, e *env, conns *atomic.Int64) (perSec float64, n int64, took time.Duration) {
	t.Helper()
	before := conns.Load()
	t0 := time.Now()
	if err := roundTrip(e.fwd, 512<<10); err != nil {
		t.Fatalf("512 KB echo: %v", err)
	}
	for i := 0; i < 15; i++ {
		if err := roundTrip(e.fwd, 2<<10); err != nil {
			t.Fatalf("small round trip %d: %v", i, err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	time.Sleep(3 * time.Second)
	took = time.Since(t0)
	n = conns.Load() - before
	return float64(n) / took.Seconds(), n, took
}

// chunk_reuse: the same transfer through a path that cuts every connection after
// 20 KB up / 48 KB down needs far fewer TCP/TLS handshakes per second with reuse
// on, never crosses the cut, and the data arrives intact (roundTrip checks it).
func TestChunkReuseCutsHandshakeRate(t *testing.T) {
	run := func(reuse string) (float64, int64, time.Duration, int64) {
		e := startServer(t, []string{"ws", "http"})
		proxy, cuts, conns := testutil.CountingBudgetProxy(t, e.tunnel, 20<<10, 48<<10)
		e.startReuseClient(t, proxy, reuse)
		if err := roundTrip(e.fwd, 4<<10); err != nil { // warm up: the session and its first polls
			t.Fatalf("reuse=%s: warm-up: %v", reuse, err)
		}
		r, n, took := reuseWorkload(t, e, conns)
		return r, n, took, cuts.Load()
	}
	offRate, offN, offTook, offCuts := run("off")
	onRate, onN, onTook, onCuts := run("on")
	msg := fmt.Sprintf("handshakes: reuse off %d in %.1f s = %.1f/s; reuse on %d in %.1f s = %.1f/s (%.0f%% fewer per second)",
		offN, offTook.Seconds(), offRate, onN, onTook.Seconds(), onRate, 100*(1-onRate/offRate))
	t.Log(msg)
	fmt.Println(msg)
	if onCuts != 0 || offCuts != 0 {
		t.Fatalf("connections crossed the 20/48 KB cut: reuse off %d, on %d", offCuts, onCuts)
	}
	if onRate > offRate*0.6 {
		t.Fatalf("reuse did not lower the handshake rate substantially: %s", msg)
	}
}

// A path that cuts below the per-connection budget (14 KB up / 34 KB down against
// the default 16 / 40): requests cut on reused connections shrink the budget, and
// the tunnel keeps carrying data.
func TestChunkReuseBudgetShrinksOnCutsOfReusedConnections(t *testing.T) {
	if testing.Short() {
		t.Skip("takes about 30 s")
	}
	e := startServer(t, []string{"ws", "http"})
	proxy, cuts, _ := testutil.CountingBudgetProxy(t, e.tunnel, 14<<10, 34<<10)
	c := e.startReuseClient(t, proxy, "")
	deadline := time.Now().Add(90 * time.Second)
	ok := 0
	for ok < 5 {
		if time.Now().After(deadline) {
			t.Fatalf("the tunnel did not settle under a cut below the budget; tuning %+v", c.ChunkTuning().Stats())
		}
		if roundTrip(e.fwd, 64<<10) == nil {
			ok++
		} else {
			ok = 0
		}
	}
	st := c.ChunkTuning().Stats()
	t.Logf("tuning after settling: %+v (connections cut: %d)", st, cuts.Load())
	if st.BudgetShrinks == 0 || (st.BudgetUp >= 16<<10 && st.BudgetDown >= 40<<10) {
		t.Fatalf("the per-connection budget never shrank: %+v", st)
	}
}
