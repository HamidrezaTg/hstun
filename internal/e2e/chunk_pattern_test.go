package e2e

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"testing"
	"time"

	"hstun/internal/client"
	"hstun/internal/config"
	"hstun/internal/testutil"
)

// patternRun moves 2 MB each way through a chunk client over loopback with 60 ms
// round-trip latency and a 24/64 KB per-connection cut, with the client section
// changed by mut; it returns the speed and the number of new connections in each
// 100 ms bucket of the run (the connection-rate histogram is built from it).
func patternRun(t *testing.T, mut func(*config.ClientSection)) (float64, []int64) {
	e := startServer(t, []string{"ws", "http"})
	lat, _ := testutil.Forwarder(t, e.tunnel, 30*time.Millisecond)
	proxy, cuts, conns := testutil.CountingBudgetProxy(t, lat, 24<<10, 64<<10)
	cfg := &config.ClientFile{
		Client: config.ClientSection{
			Server: proxy, Carrier: "chunk", Conns: 1, ChunkParallel: 16,
			SecretFile: e.secret, Name: "test", WSPath: "/hs/ws", HTTPPath: "/hs/h",
			TLSVerify: "ca_file", CAFile: e.certPath, Ping: "25s", IdleTimeout: "5m",
		},
		Forward: []config.Forward{{Name: "x1", Target: e.echo}},
	}
	if mut != nil {
		mut(&cfg.Client)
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

	var buckets []int64
	stop := make(chan struct{})
	sampled := make(chan struct{})
	go func() {
		defer close(sampled)
		last := conns.Load()
		tk := time.NewTicker(100 * time.Millisecond)
		defer tk.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tk.C:
				n := conns.Load()
				buckets = append(buckets, n-last)
				last = n
			}
		}
	}()
	mbps := bulk(t, e.fwd, 2<<20)
	close(stop)
	<-sampled
	if n := cuts.Load(); n != 0 {
		t.Fatalf("budget exceeded on %d connections", n)
	}
	return mbps, buckets
}

// perSecond sums 100 ms buckets into whole seconds (a trailing partial second is dropped).
func perSecond(b []int64) []int64 {
	var out []int64
	for i := 0; i+10 <= len(b); i += 10 {
		var s int64
		for _, v := range b[i : i+10] {
			s += v
		}
		out = append(out, s)
	}
	return out
}

func histogram(rates []int64) string {
	h := map[int64]int{}
	for _, r := range rates {
		h[r]++
	}
	keys := make([]int64, 0, len(h))
	for k := range h {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	s := ""
	for _, k := range keys {
		s += fmt.Sprintf(" %d/s:%dx", k, h[k])
	}
	return s
}

func median(v []float64) float64 {
	s := append([]float64(nil), v...)
	sort.Float64s(s)
	return s[len(s)/2]
}

// TestChunkConnPatternCost compares the old fixed pattern (no ranges, no gap, no
// rate cap) with the randomised one (the defaults): the speed must stay within
// about 10 % (25 % as the failing bound: loopback runs are noisy) and the
// connection-rate histogram is logged.
func TestChunkConnPatternCost(t *testing.T) {
	if testing.Short() {
		t.Skip("about 40 s")
	}
	const runs = 5
	var oldS, newS []float64
	var oldMax, newMax int64
	var oldAll, newAll []int64
	for i := 0; i < runs; i++ {
		m, b := patternRun(t, patternOff)
		oldS = append(oldS, m)
		r := perSecond(b)
		oldAll = append(oldAll, r...)
		for _, v := range r {
			oldMax = max(oldMax, v)
		}
		m, b = patternRun(t, nil)
		newS = append(newS, m)
		r = perSecond(b)
		newAll = append(newAll, r...)
		for _, v := range r {
			newMax = max(newMax, v)
		}
	}
	om, nm := median(oldS), median(newS)
	t.Logf("fixed pattern: median %.2f MB/s (%v), new connections per second:%s (max %d)", om, oldS, histogram(oldAll), oldMax)
	t.Logf("randomised   : median %.2f MB/s (%v), new connections per second:%s (max %d)", nm, newS, histogram(newAll), newMax)
	if nm < om*0.75 {
		t.Fatalf("randomised pattern is %.0f %% of the fixed one's speed", nm/om*100)
	}
}

// TestChunkNewConnsCapSweep logs the speed and connection rate for several values
// of chunk_new_conns_per_sec through the same 24/64 KB cut (one run each). A cut
// path needs about one connection per 20 KB, so a cap below the demand is a speed
// limit; this is the table behind the default in docs/config-reference.md.
func TestChunkNewConnsCapSweep(t *testing.T) {
	if testing.Short() {
		t.Skip("about a minute")
	}
	for _, rate := range []int{12, 24, 48, 100, 0} {
		m, b := patternRun(t, func(c *config.ClientSection) { c.ChunkNewConnsPerSec = &rate })
		r := perSecond(b)
		var mx int64
		for _, v := range r {
			mx = max(mx, v)
		}
		t.Logf("chunk_new_conns_per_sec = %3d: %.2f MB/s, max %d new connections/s", rate, m, mx)
	}
}

// A connection the path cuts (budget below the pool's) is still retried on a
// fresh connection with the random pattern and the cap on: the data arrives intact.
func TestChunkPatternRetriesCutConnection(t *testing.T) {
	if testing.Short() {
		t.Skip("takes about 30 s")
	}
	e := startServer(t, []string{"ws", "http"})
	proxy, cuts, _ := testutil.CountingBudgetProxy(t, e.tunnel, 14<<10, 34<<10)
	rate := 40
	cfg := &config.ClientFile{
		Client: config.ClientSection{
			Server: proxy, Carrier: "chunk", Conns: 1, ChunkConnRequests: "2-4", ChunkConnAge: "3s-4s", ChunkNewConnsPerSec: &rate,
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
	// Like the budget-shrink test: the first transfers may fail while the budget
	// settles; then the tunnel must carry data again (retries on fresh connections).
	deadline := time.Now().Add(90 * time.Second)
	for ok := 0; ok < 5; {
		if time.Now().After(deadline) {
			t.Fatalf("the tunnel did not settle under a cut below the budget with the random pattern and the cap on")
		}
		if roundTrip(e.fwd, 64<<10) == nil {
			ok++
		} else {
			ok = 0
		}
	}
	t.Logf("%d connections were cut, data intact", cuts.Load())
}
