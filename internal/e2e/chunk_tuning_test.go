package e2e

import (
	"context"
	"testing"
	"time"

	"hstun/internal/carrier"
	"hstun/internal/client"
	"hstun/internal/config"
	"hstun/internal/testutil"
)

// startChunkClient starts a chunk-carrier client (exit role) to serverAddr and
// waits for its session.
func (e *env) startChunkClient(t *testing.T, serverAddr, caPath string) *client.Client {
	t.Helper()
	cfg := &config.ClientFile{
		Client: config.ClientSection{
			Server: serverAddr, Carrier: "chunk", Conns: 1,
			SecretFile: e.secret, Name: "test", WSPath: "/hs/ws", HTTPPath: "/hs/h",
			TLSVerify: "ca_file", CAFile: caPath, Ping: "2s", IdleTimeout: "30s",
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

func sessionIDs(e *env) map[uint64]bool {
	m := map[uint64]bool{}
	for _, s := range e.srv.SessionList() {
		m[s.ID] = true
	}
	return m
}

// Problem 1 of the Cloudflare-path review: six shrinks used to take about 20
// clean session ends to undo. Now a session that runs without trouble grows its
// sizes while it runs (x1.5 every growAfter), and the bigger chunks are used by the
// same session, without replacing it.
func TestChunkSizesRecoverWhileTheSessionRuns(t *testing.T) {
	// No growth while the shrunk size is checked: on a slow machine the 256 KB round trip below takes longer than
	// one growth step, and a grown chunk would look like the shrink was not applied.
	t.Cleanup(carrier.SetTuningTiming(time.Hour, time.Hour, 0, 50*time.Millisecond))
	e := startServer(t, []string{"ws", "http"})
	cdn := testutil.NewCDN(t, e.tunnel)
	c := e.startChunkClient(t, cdn.Addr, cdn.Cert)
	before := sessionIDs(e)
	tu := c.ChunkTuning()
	for i := 0; i < 6; i++ {
		tu.Shrink(carrier.Up, time.Time{})
		tu.Shrink(carrier.Down, time.Time{})
	}
	st := tu.Stats()
	if st.Up >= st.MaxUp/4 || st.Down >= st.MaxDown/4 || st.Shrinks < 10 { // the last ones may stop at the floor
		t.Fatalf("after 6 shrinks: %+v", st)
	}
	// The shrunk sizes apply to the running session's next chunks at once.
	cdn.TakeMax()
	if err := roundTrip(e.fwd, 256<<10); err != nil {
		t.Fatal(err)
	}
	if up, _ := cdn.TakeMax(); up > int64(st.MaxUp/2) {
		t.Fatalf("an upstream body of %d bytes after shrinking to %d", up, st.Up)
	}
	// A healthy run brings them back to the configured sizes in bounded time
	// (6 steps of x1.5 at 300 ms each here).
	t.Cleanup(carrier.SetTuningTiming(300*time.Millisecond, time.Hour, 0, 50*time.Millisecond))
	stop := make(chan struct{})
	go func() {
		for {
			select {
			case <-stop:
				return
			default:
				_ = roundTrip(e.fwd, 64<<10)
			}
		}
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		st = tu.Stats()
		if st.Up == st.MaxUp && st.Down == st.MaxDown {
			break
		}
		if time.Now().After(deadline) {
			close(stop)
			t.Fatalf("sizes did not recover: %+v", st)
		}
		time.Sleep(50 * time.Millisecond)
	}
	close(stop)
	if st.Grows < 6 {
		t.Fatalf("expected at least 6 grows, %+v", st)
	}
	time.Sleep(200 * time.Millisecond)
	cdn.TakeMax()
	if err := roundTrip(e.fwd, 1<<20); err != nil {
		t.Fatal(err)
	}
	up, down := cdn.TakeMax()
	if up <= int64(st.MaxUp/2) || down <= int64(st.MaxDown/2) {
		t.Fatalf("after recovering, the largest bodies were %d up and %d down (configured %d/%d)", up, down, st.MaxUp, st.MaxDown)
	}
	for id := range sessionIDs(e) {
		if !before[id] {
			t.Fatal("the session was replaced; growth must apply to the running session")
		}
	}
}

// After resetAfter without a stuck event, the sizes jump back to the configured ones.
func TestChunkSizesResetAfterAQuietPeriod(t *testing.T) {
	t.Cleanup(carrier.SetTuningTiming(time.Hour, 500*time.Millisecond, 0, 50*time.Millisecond))
	e := startServer(t, []string{"ws", "http"})
	c := e.startChunkClient(t, e.tunnel, e.certPath)
	tu := c.ChunkTuning()
	for i := 0; i < 6; i++ {
		tu.Shrink(carrier.Up, time.Time{})
		tu.Shrink(carrier.Down, time.Time{})
	}
	waitFor(t, 5*time.Second, func() bool { st := tu.Stats(); return st.Up == st.MaxUp && st.Down == st.MaxDown })
	if st := tu.Stats(); st.Resets != 1 || st.Grows != 0 {
		t.Fatalf("want one reset and no grows: %+v", st)
	}
}

// outages runs n outages of `d`, each followed by recovery.
func outages(t *testing.T, e *env, n int, d time.Duration, start, end func()) {
	t.Helper()
	for i := 0; i < n; i++ {
		start()
		// traffic during the outage, so the session has chunks in flight when it breaks
		go func() { _ = roundTrip(e.fwd, 128<<10) }()
		time.Sleep(d)
		end()
		waitFor(t, 30*time.Second, func() bool { return e.srv.Sessions() >= 1 && roundTrip(e.fwd, 32<<10) == nil })
	}
}

func checkNoShrink(t *testing.T, tu *carrier.ChunkTuning) {
	t.Helper()
	if st := tu.Stats(); st.Shrinks != 0 || st.Up != st.MaxUp || st.Down != st.MaxDown {
		t.Fatalf("an outage shrank the chunk sizes: %+v", st)
	}
}

// Problem 2: an outage made of connection-level failures (resets, handshakes that
// never finish) says nothing about the chunk size and must not shrink it.
func TestChunkOutageOfConnectionFailuresDoesNotShrink(t *testing.T) {
	if testing.Short() {
		t.Skip("about 30 s")
	}
	e := startServer(t, []string{"ws", "http"})
	proxy, set := testutil.SwitchProxy(t, e.tunnel)
	c := e.startChunkClient(t, proxy, e.certPath)
	stuck := c.SessionEnds
	mode := testutil.Reset
	outages(t, e, 3, 4*time.Second, func() { set(mode) }, func() {
		set(testutil.Pass)
		if mode == testutil.Reset {
			mode = testutil.Blackhole
		} else {
			mode = testutil.Reset
		}
	})
	checkNoShrink(t, c.ChunkTuning())
	if stuck()["stuck-poll"]+stuck()["stuck-up"] == 0 {
		t.Fatalf("the outages never ended a session, so the test proves nothing: %v", stuck())
	}
}

// Problem 2, CDN errors: a 502 burst (the origin or cloudflared restarting) must not shrink either.
func TestChunkCDN5xxBurstDoesNotShrink(t *testing.T) {
	e := startServer(t, []string{"ws", "http"})
	cdn := testutil.NewCDN(t, e.tunnel)
	c := e.startChunkClient(t, cdn.Addr, cdn.Cert)
	n := 3
	if testing.Short() {
		n = 1
	}
	outages(t, e, n, 3*time.Second, func() { cdn.SetStatus(502) }, func() { cdn.SetStatus(0) })
	checkNoShrink(t, c.ChunkTuning())
	if n := c.SessionEnds()["stuck-poll"] + c.SessionEnds()["stuck-up"]; n == 0 {
		t.Fatalf("the 502 bursts never ended a session, so the test proves nothing: %v", c.SessionEnds())
	}
}

// Problem 4: through a CDN from Iran the persistent carriers come up and are cut
// under the first transfer. auto must move to chunk within seconds (not after
// three soak failures on ws and three more on http) and stay there.
func TestAutoMovesToChunkWhenTheFirstTransferIsCut(t *testing.T) {
	t.Cleanup(client.SetAutoTiming(3, 200*time.Millisecond, 20*time.Second))
	e := startServer(t, []string{"ws", "http"})
	proxy := testutil.CutProxy(t, e.tunnel, 24<<10, 48<<10)
	cfg := &config.ClientFile{
		Client: config.ClientSection{
			Server: proxy, Carrier: "auto", Conns: 1,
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
	if c.Carrier() != "ws" {
		t.Fatalf("starts on %s", c.Carrier())
	}
	start := time.Now()
	go func() { _ = roundTrip(e.fwd, 1<<20) }() // the first transfer: the ws session is cut under it
	waitFor(t, 15*time.Second, func() bool { return c.Carrier() == "chunk" })
	t.Logf("moved to chunk after %v", time.Since(start).Round(time.Millisecond))
	waitFor(t, 15*time.Second, func() bool { return e.srv.Sessions() >= 1 && roundTrip(e.fwd, 256<<10) == nil })
	// The probe loop runs every 200 ms here, and a handshake on ws would pass; the
	// hold after a cut keeps auto on chunk.
	time.Sleep(time.Second)
	if c.Carrier() != "chunk" {
		t.Fatalf("went back to %s right after a cut", c.Carrier())
	}
}
