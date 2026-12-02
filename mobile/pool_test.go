package mobile

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"hstun/internal/proto"
	"hstun/internal/tun"
)

// ---- fakes ----

// fakeCtl is the behaviour of one fake server; the tests flip it while the pool runs.
type fakeCtl struct {
	id     string
	dead   atomic.Bool
	ms     atomic.Int64  // probe latency
	gate   chan struct{} // when set, probes wait for it to close
	exit   exitInfo
	udp    int
	opens  atomic.Int64
	probes atomic.Int64
	live   atomic.Int64 // running upstreams
}

type fakeUp struct {
	c      *fakeCtl
	dials  atomic.Int64
	bytes  int64
	closed atomic.Bool
}

func (u *fakeUp) Dial(ctx context.Context, addr string) (net.Conn, error) {
	if u.c.dead.Load() {
		return nil, errors.New("fake: server dead")
	}
	a, b := net.Pipe()
	go func() { _, _ = io.Copy(io.Discard, b) }()
	u.dials.Add(1)
	return a, nil
}
func (u *fakeUp) OpenUDP(context.Context, proto.UDPDest, byte) (tun.Assoc, error) {
	return nil, errors.New("no udp")
}
func (u *fakeUp) UDPLevel() int                 { return u.c.udp }
func (u *fakeUp) IsRealtime(proto.UDPDest) bool { return false }
func (u *fakeUp) SocksAddr() net.Addr           { return nil }
func (u *fakeUp) Reconnect()                    {}
func (u *fakeUp) FillStats(out map[string]any) {
	out["bytes_down"], out["bytes_up"] = u.dials.Load()*10, int64(1)
}
func (u *fakeUp) Run(ctx context.Context) {
	u.c.live.Add(1)
	<-ctx.Done()
	u.c.live.Add(-1)
	u.closed.Store(true)
}

type fakeNet struct {
	mu sync.Mutex
	by map[string]*fakeCtl
}

func (f *fakeNet) ctl(id string) *fakeCtl {
	f.mu.Lock()
	defer f.mu.Unlock()
	if c := f.by[id]; c != nil {
		return c
	}
	c := &fakeCtl{id: id, udp: proto.UDPAll}
	c.ms.Store(50)
	f.by[id] = c
	return c
}

func (f *fakeNet) hooks() poolHooks {
	return poolHooks{
		open: func(m *poolMemberSpec) (upstream, error) {
			c := f.ctl(m.ID)
			c.opens.Add(1)
			return &fakeUp{c: c}, nil
		},
		probe: func(ctx context.Context, m *poolMemberSpec, up upstream, wantExit bool) (probeResult, error) {
			c := up.(*fakeUp).c
			c.probes.Add(1)
			if c.gate != nil {
				select {
				case <-c.gate:
				case <-ctx.Done():
					return probeResult{}, ctx.Err()
				}
			}
			if c.dead.Load() {
				return probeResult{}, errors.New("fake: probe failed")
			}
			r := probeResult{Ms: float64(c.ms.Load())}
			if wantExit && c.exit.IP != "" {
				e := c.exit
				e.At = time.Now()
				r.Exit = &e
			}
			return r, nil
		},
	}
}

func fastTimings() poolTimings {
	return poolTimings{
		tick: 10 * time.Millisecond, probeEvery: 80 * time.Millisecond, probeRetry: 20 * time.Millisecond,
		probeTimeout: time.Second, startRetry: 10 * time.Millisecond, startTimeout: 300 * time.Millisecond,
		rankVisible: time.Hour, rankHidden: time.Hour, drainMax: 400 * time.Millisecond,
		downBackoff: 150 * time.Millisecond, downMax: time.Second, exitTTL: time.Hour,
	}
}

type memberDef struct {
	id   string
	ms   int64
	exit string
	// what the app knows
	knownExit string
	knownCode string
	speed     float64
}

func spec(hot int, country string, defs ...memberDef) *poolSpec {
	s := &poolSpec{Hot: hot, ExitCountry: country}
	for _, d := range defs {
		s.Members = append(s.Members, poolMemberSpec{ID: d.id, Name: "n-" + d.id, Profile: json.RawMessage(`{"code":"x"}`),
			ExitIP: d.knownExit, ExitCode: d.knownCode, DownMbit: d.speed, LatencyMs: float64(d.ms)})
	}
	return s
}

// startPool runs a pool over fake servers until the test ends.
func startPool(t *testing.T, fn *fakeNet, s *poolSpec, tm poolTimings) *Pool {
	t.Helper()
	for _, m := range s.Members {
		if m.LatencyMs > 0 {
			fn.ctl(m.ID).ms.Store(int64(m.LatencyMs))
		}
	}
	pl, err := newPool(s, nil, slog.New(slog.DiscardHandler), fn.hooks(), tm)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); pl.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("pool.Run did not return")
		}
	})
	return pl
}

func newFakeNet() *fakeNet { return &fakeNet{by: map[string]*fakeCtl{}} }

func (pl *Pool) stateOf(id string) string {
	pl.mu.Lock()
	defer pl.mu.Unlock()
	for _, m := range pl.members {
		if m.spec.ID == id {
			return m.state
		}
	}
	return "?"
}

func (pl *Pool) states() map[string]string {
	pl.mu.Lock()
	defer pl.mu.Unlock()
	out := map[string]string{}
	for _, m := range pl.members {
		out[m.spec.ID] = m.state
	}
	return out
}

func waitFor(t *testing.T, what string, f func() bool) {
	t.Helper()
	for i := 0; i < 400; i++ {
		if f() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func countState(pl *Pool, st string) int {
	n := 0
	for _, s := range pl.states() {
		if s == st {
			n++
		}
	}
	return n
}

func dialMany(t *testing.T, pl *Pool, n int) []net.Conn {
	t.Helper()
	var cs []net.Conn
	for i := 0; i < n; i++ {
		c, err := pl.Dial(context.Background(), "example.com:80")
		if err != nil {
			t.Fatalf("dial %d: %v", i, err)
		}
		cs = append(cs, c)
	}
	return cs
}

func activeOf(pl *Pool, id string) int64 {
	pl.mu.Lock()
	defer pl.mu.Unlock()
	for _, m := range pl.members {
		if m.spec.ID == id {
			return m.active.Load()
		}
	}
	return -1
}

// ---- tests ----

func TestPoolKeepsOnlyHotMembersConnected(t *testing.T) {
	fn := newFakeNet()
	pl := startPool(t, fn, spec(2, "", memberDef{id: "a", ms: 40}, memberDef{id: "b", ms: 20}, memberDef{id: "c", ms: 90}, memberDef{id: "d", ms: 300}), fastTimings())
	waitFor(t, "two hot", func() bool { return countState(pl, mHot) == 2 })
	st := pl.states()
	if st["a"] != mHot || st["b"] != mHot || st["c"] != mIdle || st["d"] != mIdle {
		t.Fatalf("the best two (b, a) must be hot: %v", st)
	}
	if fn.ctl("c").opens.Load() != 0 || fn.ctl("d").opens.Load() != 0 {
		t.Fatal("idle members must not be started")
	}
}

func TestPoolSendsNewStreamsToTheFewestActiveThenLowerLatency(t *testing.T) {
	fn := newFakeNet()
	pl := startPool(t, fn, spec(2, "", memberDef{id: "a", ms: 40}, memberDef{id: "b", ms: 20}), fastTimings())
	waitFor(t, "two hot", func() bool { return countState(pl, mHot) == 2 })
	// a tie goes to the lower latency (b), then the counts alternate
	c1 := dialMany(t, pl, 1)
	if activeOf(pl, "b") != 1 || activeOf(pl, "a") != 0 {
		t.Fatalf("tie: want b first, got a=%d b=%d", activeOf(pl, "a"), activeOf(pl, "b"))
	}
	c2 := dialMany(t, pl, 5)
	if activeOf(pl, "a") != 3 || activeOf(pl, "b") != 3 {
		t.Fatalf("spread: a=%d b=%d", activeOf(pl, "a"), activeOf(pl, "b"))
	}
	// closing streams frees the member: the next ones go to it
	for _, c := range c1 {
		c.Close()
	}
	for _, c := range c2[:2] {
		c.Close()
	}
	closedB := activeOf(pl, "b")
	if closedB > 3 {
		t.Fatal("count did not drop")
	}
	low := "a"
	if activeOf(pl, "b") < activeOf(pl, "a") {
		low = "b"
	}
	before := activeOf(pl, low)
	dialMany(t, pl, 1)
	if activeOf(pl, low) != before+1 {
		t.Fatalf("the member with fewer streams (%s) must get the next one", low)
	}
}

func TestPoolGivesNoTrafficBeforeTheFirstProbePasses(t *testing.T) {
	fn := newFakeNet()
	a := fn.ctl("a")
	a.gate = make(chan struct{})
	tm := fastTimings()
	tm.startTimeout = 5 * time.Second
	pl := startPool(t, fn, spec(1, "", memberDef{id: "a", ms: 10}), tm)
	waitFor(t, "member starting", func() bool { return pl.stateOf("a") == mStarting })
	if _, err := pl.Dial(context.Background(), "x:1"); !errors.Is(err, errPoolDown) {
		t.Fatalf("a member whose first probe has not passed must not get traffic, got %v", err)
	}
	var m map[string]any
	st := map[string]any{}
	pl.FillStats(st)
	m, _ = st["pool"].(map[string]any)
	if m["state"] != "connecting" {
		t.Fatalf("state = %v, want connecting", m["state"])
	}
	close(a.gate)
	waitFor(t, "hot", func() bool { return pl.stateOf("a") == mHot })
	if _, err := pl.Dial(context.Background(), "x:1"); err != nil {
		t.Fatal(err)
	}
}

func TestPoolMemberWhoseServerIsDeadNeverGetsTraffic(t *testing.T) {
	// an Xray core "runs" even when its server is dead: only the pool's own probe tells
	fn := newFakeNet()
	fn.ctl("dead").dead.Store(true)
	pl := startPool(t, fn, spec(1, "", memberDef{id: "dead", ms: 1}, memberDef{id: "live", ms: 500}), fastTimings())
	waitFor(t, "live hot", func() bool { return pl.stateOf("live") == mHot })
	if st := pl.stateOf("dead"); st != mDown && st != mIdle && st != mStarting {
		t.Fatalf("dead member state %s", st)
	}
	for i := 0; i < 20; i++ {
		c, err := pl.Dial(context.Background(), "x:1")
		if err != nil {
			t.Fatal(err)
		}
		c.Close()
	}
	if fn.ctl("dead").opens.Load() == 0 {
		t.Fatal("the dead member was never tried; the test proves nothing")
	}
}

func TestPoolFailsOverAtOnceAndReplacesTheDeadMember(t *testing.T) {
	fn := newFakeNet()
	pl := startPool(t, fn, spec(2, "", memberDef{id: "a", ms: 10}, memberDef{id: "b", ms: 20}, memberDef{id: "c", ms: 60}), fastTimings())
	waitFor(t, "a and b hot", func() bool { return pl.stateOf("a") == mHot && pl.stateOf("b") == mHot })
	existing := dialMany(t, pl, 2) // one on each

	fn.ctl("a").dead.Store(true)
	// right away, before any probe notices: streams still open (on b or a), and new dials succeed through b
	for i := 0; i < 10; i++ {
		c, err := pl.Dial(context.Background(), "x:1")
		if err != nil {
			t.Fatalf("new stream %d after a died: %v", i, err)
		}
		defer c.Close()
	}
	if activeOf(pl, "b") < 10 {
		t.Fatalf("b must carry the new streams, has %d", activeOf(pl, "b"))
	}
	waitFor(t, "a down", func() bool { return pl.stateOf("a") == mDown })
	waitFor(t, "c replaced a", func() bool { return pl.stateOf("c") == mHot })
	for _, c := range existing {
		c.Close()
	}
	// a comes back: after the backoff it is idle again, and (being the best) is started when a hot member is missing
	fn.ctl("a").dead.Store(false)
	fn.ctl("b").dead.Store(true)
	waitFor(t, "b down and a back", func() bool { return pl.stateOf("b") == mDown && pl.stateOf("a") == mHot })
}

func TestPoolAllDownReportsDownAndDialFails(t *testing.T) {
	fn := newFakeNet()
	fn.ctl("a").dead.Store(true)
	fn.ctl("b").dead.Store(true)
	pl := startPool(t, fn, spec(2, "", memberDef{id: "a", ms: 10}, memberDef{id: "b", ms: 20}), fastTimings())
	waitFor(t, "both down", func() bool { return countState(pl, mDown) == 2 })
	if _, err := pl.Dial(context.Background(), "x:1"); !errors.Is(err, errPoolDown) {
		t.Fatalf("err = %v", err)
	}
	st := map[string]any{}
	pl.FillStats(st)
	if p := st["pool"].(map[string]any); p["state"] != "down" {
		t.Fatalf("pool state %v", p["state"])
	}
	if pl.UDPLevel() != proto.UDPNone {
		t.Fatal("udp level with nobody up")
	}
	// recovery: the servers come back and the pool follows after the backoff
	fn.ctl("a").dead.Store(false)
	fn.ctl("b").dead.Store(false)
	waitFor(t, "recovered", func() bool { return countState(pl, mHot) == 2 })
	if _, err := pl.Dial(context.Background(), "x:1"); err != nil {
		t.Fatal(err)
	}
}

func TestPoolDialErrorBurstTriggersAnUrgentProbe(t *testing.T) {
	fn := newFakeNet()
	tm := fastTimings()
	tm.probeEvery = time.Hour // only the burst can make a probe
	pl := startPool(t, fn, spec(1, "", memberDef{id: "a", ms: 10}, memberDef{id: "b", ms: 20}), tm)
	waitFor(t, "a hot", func() bool { return pl.stateOf("a") == mHot })
	fn.ctl("a").dead.Store(true)
	for i := 0; i < poolBurst; i++ {
		_, _ = pl.Dial(context.Background(), "x:1") // fails on a, nobody else is hot
	}
	waitFor(t, "a down by burst", func() bool { return pl.stateOf("a") == mDown })
	waitFor(t, "b hot", func() bool { return pl.stateOf("b") == mHot })
}

func TestPoolPromotesABetterIdleMemberOnlyAfterTwoRoundsAndDrains(t *testing.T) {
	fn := newFakeNet()
	tm := fastTimings()
	pl := startPool(t, fn, spec(1, "", memberDef{id: "slow", ms: 100}, memberDef{id: "mid", ms: 400}, memberDef{id: "fast", ms: 400}), tm)
	waitFor(t, "slow hot", func() bool { return pl.stateOf("slow") == mHot })
	held := dialMany(t, pl, 2) // two streams on slow

	// "fast" gets fast (the idle ping sees it); one round is not enough
	fn.ctl("fast").ms.Store(20)
	pl.mu.Lock()
	pl.ranking = true
	pl.mu.Unlock()
	pl.rankRound()
	if pl.stateOf("fast") != mIdle {
		t.Fatal("promoted after one round")
	}
	pl.mu.Lock()
	pl.ranking = true
	pl.mu.Unlock()
	pl.rankRound()
	waitFor(t, "fast started", func() bool { return pl.stateOf("fast") == mHot })
	waitFor(t, "slow draining", func() bool { return pl.stateOf("slow") == mDraining })
	// new streams go to fast; the old ones are untouched
	c, err := pl.Dial(context.Background(), "x:1")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if activeOf(pl, "fast") != 1 || activeOf(pl, "slow") != 2 {
		t.Fatalf("fast=%d slow=%d", activeOf(pl, "fast"), activeOf(pl, "slow"))
	}
	// it closes when its streams end
	for _, h := range held {
		h.Close()
	}
	waitFor(t, "slow idle", func() bool { return pl.stateOf("slow") == mIdle })
	if fn.ctl("slow").live.Load() != 0 {
		t.Fatal("drained member still running")
	}
}

func TestPoolDoesNotPromoteWithoutAClearGain(t *testing.T) {
	fn := newFakeNet()
	pl := startPool(t, fn, spec(1, "", memberDef{id: "a", ms: 100}, memberDef{id: "b", ms: 300}), fastTimings())
	waitFor(t, "a hot", func() bool { return pl.stateOf("a") == mHot })
	fn.ctl("b").ms.Store(80) // only 20 % better than a (and the scores add the same unknown-speed penalty)
	for i := 0; i < 4; i++ {
		pl.mu.Lock()
		pl.ranking = true
		pl.mu.Unlock()
		pl.rankRound()
	}
	if pl.stateOf("b") != mIdle || pl.stateOf("a") != mHot {
		t.Fatalf("states %v", pl.states())
	}
}

func TestPoolDrainEndsAfterTheLimitEvenWithStreams(t *testing.T) {
	fn := newFakeNet()
	pl := startPool(t, fn, spec(1, "", memberDef{id: "slow", ms: 100}, memberDef{id: "fast", ms: 400}), fastTimings())
	waitFor(t, "slow hot", func() bool { return pl.stateOf("slow") == mHot })
	_ = dialMany(t, pl, 1)
	fn.ctl("fast").ms.Store(10)
	for i := 0; i < 2; i++ {
		pl.mu.Lock()
		pl.ranking = true
		pl.mu.Unlock()
		pl.rankRound()
	}
	waitFor(t, "draining", func() bool { return pl.stateOf("slow") == mDraining })
	waitFor(t, "drain limit", func() bool { return pl.stateOf("slow") == mIdle })
}

func TestPoolSpeedCountsInTheScore(t *testing.T) {
	fn := newFakeNet()
	// a is faster to ping but has a slow link; b is slower to ping with a fast link
	pl := startPool(t, fn, spec(1, "", memberDef{id: "a", ms: 100, speed: 0.5}, memberDef{id: "b", ms: 150, speed: 40}), fastTimings())
	waitFor(t, "a member hot", func() bool { return countState(pl, mHot) == 1 })
	if pl.stateOf("b") != mHot {
		t.Fatalf("the faster link must win: %v", pl.states())
	}
}

func TestPoolExitRestriction(t *testing.T) {
	fn := newFakeNet()
	fn.ctl("de1").exit = exitInfo{IP: "46.0.0.1", Country: "Germany", Code: "DE"}
	fn.ctl("de2").exit = exitInfo{IP: "46.0.0.1", Country: "Germany", Code: "DE"}
	fn.ctl("fi").exit = exitInfo{IP: "95.0.0.9", Country: "Finland", Code: "FI"}
	defs := []memberDef{{id: "fi", ms: 5, knownCode: "FI"}, {id: "de1", ms: 30, knownCode: "DE"}, {id: "de2", ms: 60, knownCode: "DE"}}
	pl := startPool(t, fn, spec(2, "de", defs...), fastTimings())
	waitFor(t, "two de hot", func() bool { return pl.stateOf("de1") == mHot && pl.stateOf("de2") == mHot })
	if pl.stateOf("fi") != mIdle || fn.ctl("fi").opens.Load() != 0 {
		t.Fatal("a member with another exit must not be started")
	}
	// failover stays inside the group: with de1 dead, de2 serves, and fi is never used
	fn.ctl("de1").dead.Store(true)
	fn.ctl("de2").dead.Store(false)
	for i := 0; i < 6; i++ {
		c, err := pl.Dial(context.Background(), "x:1")
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
	}
	if activeOf(pl, "fi") != 0 {
		t.Fatal("traffic left through the wrong exit")
	}
	// all of the group down: the pool is down, it does not leave through fi
	fn.ctl("de2").dead.Store(true)
	waitFor(t, "group down", func() bool { return pl.stateOf("de1") == mDown && pl.stateOf("de2") == mDown })
	_, err := pl.Dial(context.Background(), "x:1")
	if err == nil || !errors.Is(err, errPoolDown) && err.Error() == "" {
		t.Fatalf("want a pool-down error, got %v", err)
	}
	if err.Error() == errPoolDown.Error() {
		t.Fatalf("a restricted pool should say which exit: %v", err)
	}
	if fn.ctl("fi").opens.Load() != 0 {
		t.Fatal("fi was started in an exit-restricted pool")
	}
}

func TestPoolMemberWhoseExitChangedLeavesTheGroup(t *testing.T) {
	fn := newFakeNet()
	// the app thinks m1 exits in Germany, but it now exits in Sweden
	fn.ctl("m1").exit = exitInfo{IP: "77.0.0.7", Country: "Sweden", Code: "SE"}
	fn.ctl("m2").exit = exitInfo{IP: "46.0.0.1", Country: "Germany", Code: "DE"}
	defs := []memberDef{{id: "m1", ms: 5, knownCode: "DE"}, {id: "m2", ms: 50, knownCode: "DE"}}
	// no cached lookup time: the first probe looks the exit up
	pl := startPool(t, fn, spec(1, "DE", defs...), fastTimings())
	waitFor(t, "m2 hot", func() bool { return pl.stateOf("m2") == mHot })
	if pl.stateOf("m1") == mHot {
		t.Fatal("m1 left through Sweden and must not serve a DE pool")
	}
	st := map[string]any{}
	pl.FillStats(st)
	for _, mm := range st["pool"].(map[string]any)["members"].([]map[string]any) {
		if mm["id"] == "m1" && mm["exit_ip"] != "77.0.0.7" {
			t.Fatalf("the observed exit must be reported so the app moves it: %v", mm)
		}
	}
	if st["pool"].(map[string]any)["country_now"] != "DE" || st["pool"].(map[string]any)["exit_now"] != "46.0.0.1" {
		t.Fatalf("exit_now: %v", st["pool"])
	}
}

func TestPoolAnyExitUsesAnyMember(t *testing.T) {
	fn := newFakeNet()
	fn.ctl("a").exit = exitInfo{IP: "1.1.1.1"}
	fn.ctl("b").exit = exitInfo{IP: "2.2.2.2"}
	pl := startPool(t, fn, spec(2, "", memberDef{id: "a", ms: 5}, memberDef{id: "b", ms: 6}), fastTimings())
	waitFor(t, "both hot", func() bool { return countState(pl, mHot) == 2 })
	st := map[string]any{}
	pl.FillStats(st)
	p := st["pool"].(map[string]any)
	if p["exit_now"] != "" || len(p["exit_ips"].([]string)) != 2 {
		t.Fatalf("mixed exits: %v", p)
	}
}

func TestPoolStatsAndBytesSurviveStop(t *testing.T) {
	fn := newFakeNet()
	pl := startPool(t, fn, spec(1, "", memberDef{id: "a", ms: 5}, memberDef{id: "b", ms: 900}), fastTimings())
	waitFor(t, "a hot", func() bool { return pl.stateOf("a") == mHot })
	cs := dialMany(t, pl, 3)
	for _, c := range cs {
		c.Close()
	}
	st := map[string]any{}
	pl.FillStats(st)
	if st["carrier"] != "pool" || st["streams"] != int64(3) || st["bytes_down"].(int64) != 30 {
		t.Fatalf("stats %v", st)
	}
	fn.ctl("a").dead.Store(true)
	waitFor(t, "a down", func() bool { return pl.stateOf("a") == mDown })
	st = map[string]any{}
	pl.FillStats(st)
	if st["bytes_down"].(int64) != 30 {
		t.Fatalf("bytes lost when the member stopped: %v", st["bytes_down"])
	}
}

func TestNewPoolValidatesTheSpec(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	mk := func(s *poolSpec) error { _, err := newPool(s, nil, log, poolHooks{}, fastTimings()); return err }
	if mk(nil) == nil || mk(&poolSpec{}) == nil {
		t.Fatal("no members must be refused")
	}
	if mk(spec(5, "", memberDef{id: "a"})) == nil {
		t.Fatal("hot 5 must be refused")
	}
	if mk(spec(1, "not-a-country", memberDef{id: "a"})) == nil || mk(spec(1, "1x", memberDef{id: "a"})) == nil {
		t.Fatal("bad exit_country must be refused")
	}
	if err := mk(spec(1, "de", memberDef{id: "a"})); err != nil {
		t.Fatalf("a lower-case country code is fine: %v", err)
	}
	if mk(spec(1, "", memberDef{id: "a"}, memberDef{id: "a"})) == nil {
		t.Fatal("duplicate ids must be refused")
	}
	if err := mk(spec(0, "", memberDef{id: "a"})); err != nil {
		t.Fatalf("hot 0 means the default: %v", err)
	}
}
