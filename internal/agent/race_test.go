package agent

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"hstun/internal/client"
	"hstun/internal/paths"
)

type fakeRacers struct {
	mu      sync.Mutex
	started map[string]time.Time
	closed  map[string]bool // the racer returned (its session would be closed)
	delay   map[string]time.Duration
	fail    map[string]bool
	t0      time.Time
}

func newFake(delay map[string]time.Duration, fail ...string) *fakeRacers {
	f := &fakeRacers{started: map[string]time.Time{}, closed: map[string]bool{}, delay: delay, fail: map[string]bool{}, t0: time.Now()}
	for _, id := range fail {
		f.fail[id] = true
	}
	return f
}

func (f *fakeRacers) run(ctx context.Context, p paths.Path) client.RaceResult {
	f.mu.Lock()
	f.started[p.ID] = time.Now()
	d := f.delay[p.ID]
	f.mu.Unlock()
	defer func() { f.mu.Lock(); f.closed[p.ID] = true; f.mu.Unlock() }()
	select {
	case <-time.After(d):
	case <-ctx.Done():
		return client.RaceResult{Err: ctx.Err().Error()}
	}
	if f.fail[p.ID] {
		return client.RaceResult{Err: "handshake: refused"}
	}
	return client.RaceResult{ConnectMs: float64(d.Milliseconds()), SoakMs: 5}
}

func cand(ids ...string) []paths.Path {
	var o []paths.Path
	for _, id := range ids {
		o = append(o, paths.Path{ID: id, Name: "path " + id, Carrier: "ws"})
	}
	return o
}

func raceAgent(t *testing.T, f *fakeRacers, stagger time.Duration) *Agent {
	a := newAgent(t)
	a.racer = f.run
	a.raceStagger = stagger
	return a
}

func TestRaceFirstToPassWins(t *testing.T) {
	f := newFake(map[string]time.Duration{"a": 400 * time.Millisecond, "b": 30 * time.Millisecond, "c": 30 * time.Millisecond})
	a := raceAgent(t, f, 100*time.Millisecond)
	win, ok := a.race(context.Background(), cand("a", "b", "c"), "test")
	if !ok || win.ID != "b" {
		t.Fatalf("winner %q %v", win.ID, ok)
	}
	// a started at once, b after the stagger; c never started (b won within its stagger); every racer that started has returned
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, started := f.started["c"]; started {
		t.Error("c started although b had won")
	}
	if !f.closed["a"] || !f.closed["b"] {
		t.Errorf("racers left running: %+v", f.closed)
	}
	if gap := f.started["b"].Sub(f.started["a"]); gap < 90*time.Millisecond || gap > 250*time.Millisecond {
		t.Errorf("stagger %v", gap)
	}
	info := a.lastRace
	if info.Winner != "path b" || len(info.Racers) != 3 || info.Racers[0].Result != "lost" || info.Racers[1].Result != "won" || info.Racers[2].Result != "not_started" {
		t.Fatalf("%+v", info)
	}
	if info.Racers[1].ConnectMs != 30 || info.Racers[1].SoakMs != 5 || info.Racers[1].StartedMs < 90 {
		t.Fatalf("%+v", info.Racers[1])
	}
	if a.racing {
		t.Error("still racing")
	}
}

func TestRaceFastestFirstDoesNotStartTheOthers(t *testing.T) {
	f := newFake(map[string]time.Duration{"a": 10 * time.Millisecond})
	a := raceAgent(t, f, 200*time.Millisecond)
	win, ok := a.race(context.Background(), cand("a", "b", "c"), "test")
	if !ok || win.ID != "a" || len(f.started) != 1 {
		t.Fatalf("winner %q started %v", win.ID, f.started)
	}
}

func TestRaceNextStartsAtOnceWhenTheEarlierOnesFailed(t *testing.T) {
	f := newFake(map[string]time.Duration{"a": 5 * time.Millisecond, "b": 5 * time.Millisecond, "c": 5 * time.Millisecond}, "a", "b")
	a := raceAgent(t, f, 5*time.Second) // a stagger that would never elapse in this test
	t0 := time.Now()
	win, ok := a.race(context.Background(), cand("a", "b", "c"), "test")
	if !ok || win.ID != "c" || time.Since(t0) > 2*time.Second {
		t.Fatalf("winner %q %v after %v", win.ID, ok, time.Since(t0))
	}
	r := a.lastRace.Racers
	if r[0].Result != "failed" || r[0].Err == "" || r[1].Result != "failed" || r[2].Result != "won" {
		t.Fatalf("%+v", r)
	}
}

func TestRaceNobodyPasses(t *testing.T) {
	f := newFake(map[string]time.Duration{"a": 5 * time.Millisecond, "b": 5 * time.Millisecond}, "a", "b")
	a := raceAgent(t, f, 20*time.Millisecond)
	if win, ok := a.race(context.Background(), cand("a", "b"), "test"); ok {
		t.Fatalf("winner %q", win.ID)
	}
	if a.lastRace.Winner != "" || a.lastRace.Racers[0].Result != "failed" || a.lastRace.Racers[1].Result != "failed" {
		t.Fatalf("%+v", a.lastRace)
	}
}

func TestRaceSingleCandidateIsNotRaced(t *testing.T) {
	f := newFake(nil)
	a := raceAgent(t, f, 0)
	win, ok := a.race(context.Background(), cand("only"), "test")
	if !ok || win.ID != "only" || len(f.started) != 0 || a.lastRace != nil {
		t.Fatalf("a single path (or a pin) must start without a race: %v %v", f.started, a.lastRace)
	}
}

func TestRaceCancelledByTheCaller(t *testing.T) {
	f := newFake(map[string]time.Duration{"a": time.Hour, "b": time.Hour})
	a := raceAgent(t, f, 10*time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(100 * time.Millisecond); cancel() }()
	if _, ok := a.race(ctx, cand("a", "b"), "test"); ok {
		t.Fatal("won after cancel")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.closed["a"] || !f.closed["b"] {
		t.Fatalf("racers left running: %+v", f.closed)
	}
}

func TestRememberAndForget(t *testing.T) {
	a := newAgent(t)
	a.netFn = func() string { return "net-1" }
	a.remember("p1", 120)
	b := loadState(a.dir)
	if got, ok := b.Best.Get("net-1", time.Now().UnixMilli()); !ok || got != "p1" {
		t.Fatalf("saved: %q %v", got, ok)
	}
	if _, ok := b.Best.Get("net-2", time.Now().UnixMilli()); ok {
		t.Fatal("another network")
	}
	a.forget("other") // not the remembered one
	a.forget("p1")
	if _, ok := loadState(a.dir).Best.Get("net-1", time.Now().UnixMilli()); ok {
		t.Fatal("not forgotten")
	}
}

func TestCandidatesUsesTheNetworkMemory(t *testing.T) {
	a := newAgent(t)
	a.netFn = func() string { return "home" }
	g := paths.Group{Key: "g:x", Paths: cand("a", "b", "c", "d")}
	a.group = g
	a.ping = map[string]paths.Ping{"a": {Ms: 10, OK: true}, "b": {Ms: 50, OK: true}, "c": {Ms: 90, OK: true}, "d": {Ms: 95, OK: true}}
	ids := func(ps []paths.Path) (s string) {
		for _, p := range ps {
			s += p.ID
		}
		return
	}
	if got := ids(a.candidates(nil, true)); got != "abc" {
		t.Fatal(got)
	}
	a.remember("d", 100)
	if got := ids(a.candidates(nil, true)); got != "dab" {
		t.Fatal("home remembers d:", got)
	}
	a.netFn = func() string { return "cafe" }
	if got := ids(a.candidates(nil, true)); got != "abc" {
		t.Fatal("another network has no memory:", got)
	}
	a.netFn = func() string { return "home" }
	a.cfg.Client.Path = "path c" // a pin wins over the memory and is not raced
	if got := ids(a.candidates(nil, true)); got != "c" {
		t.Fatal("pin:", got)
	}
	_ = errors.New
}
