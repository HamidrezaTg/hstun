package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"hstun/internal/carrier"
	"hstun/internal/client"
	"hstun/internal/config"
	"hstun/internal/diag"
	"hstun/internal/edgecheck"
	"hstun/internal/paths"
	"hstun/internal/sub"
)

// Agent runs one server of a subscription with automatic path choice and failover.
type Agent struct {
	cfg     *config.ClientFile
	log     *slog.Logger
	ring    *logRing
	version string
	dir     string
	front   *client.Front

	mu      sync.Mutex
	st      *State
	all     []paths.Path // every path of the subscription
	group   paths.Group  // the server that runs
	meta    subMeta
	subErr  string
	subAt   time.Time
	subSrc  int      // which address answered the last fetch: 0 = the main URL, n = the n-th mirror
	mirrors []string // backup subscription URLs (secrets: never logged, saved in subscription.mirrors)
	ping    map[string]paths.Ping
	cur     *run
	fo      *paths.Failover
	events  []Event
	cf      map[string]bool // path id|server|edges -> goes through Cloudflare
	failed  map[string]time.Time
	lastLv  map[string]int64
	fail    edgecheck.FailureWatch
	failQ   map[string]bool
	asked   bool // the pin was reported unknown

	racing   bool      // a connect race is running (no client yet)
	lastRace *RaceInfo // the last race, for /stats

	speedGate sync.Mutex // one speed test at a time: they would take each other's bandwidth
	track     *diag.Tracker
	netFn     func() string
	started   time.Time

	// test hooks
	fetchHook    func(ctx context.Context) (sub.Result, error)
	raceStagger  time.Duration                                       // 0 = paths.RaceStagger
	racer        func(context.Context, paths.Path) client.RaceResult // tests: replaces racePath
	httpTune     func(*http.Transport)                               // tests: trust the test server's certificate
	monitorEvery time.Duration
}

// Event is one change of the active path, for /stats.
type Event struct {
	At   time.Time `json:"at"`
	From string    `json:"from"`
	To   string    `json:"to"`
	Why  string    `json:"why"`
}

// run is the client of the active path.
type run struct {
	path   paths.Path
	c      *client.Client
	cancel context.CancelFunc
	done   chan struct{}
	start  time.Time
	everUp bool
	why    string
	// monitor only: when the current stretch of being connected began, and whether the path was remembered for the network
	upSince time.Time
	noted   bool
}

// New makes an agent from an entry config with subscription set.
func New(cfg *config.ClientFile, logger *slog.Logger, version string) (*Agent, error) {
	if cfg.Client.Subscription == "" {
		return nil, errors.New("agent: the config has no subscription")
	}
	dir := cfg.Client.StateDir
	if dir == "" {
		dir = DefaultStateDir()
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("agent: state directory: %w", err)
	}
	sub.UserAgent = "hstun-agent/" + version
	ring := newLogRing(logger.Handler())
	lg := slog.New(ring)
	front, err := client.NewFront(cfg, lg)
	if err != nil {
		return nil, err
	}
	return &Agent{
		cfg: cfg, log: lg, ring: ring, version: version, dir: dir, front: front, st: loadState(dir), ping: map[string]paths.Ping{},
		fo: paths.NewFailover(), cf: map[string]bool{}, failed: map[string]time.Time{}, lastLv: map[string]int64{}, failQ: map[string]bool{},
		track: diag.NewTracker(), netFn: edgecheck.NetworkID, started: time.Now(), monitorEvery: time.Second,
	}, nil
}

// Listen binds the forward and SOCKS5 listeners.
func (a *Agent) Listen() error { return a.front.Listen() }

// ForwardAddr and SocksAddr are the bound listeners.
func (a *Agent) ForwardAddr(name string) net.Addr { return a.front.ForwardAddr(name) }
func (a *Agent) SocksAddr() net.Addr              { return a.front.SocksAddr() }

// Paths are the paths of the subscription.
func (a *Agent) Paths() []paths.Path {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]paths.Path(nil), a.all...)
}

// Active is the path in use ("" when none).
func (a *Agent) Active() (id, name string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cur == nil {
		return "", ""
	}
	return a.cur.path.ID, a.cur.path.Name
}

// Events are the switches so far (newest last).
func (a *Agent) Events() []Event {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]Event(nil), a.events...)
}

func (a *Agent) saveLocked() {
	if err := saveState(a.dir, a.st); err != nil {
		a.log.Warn("could not save the state file", "err", err)
	}
}

func (a *Agent) tunnelDial() dialFunc {
	a.mu.Lock()
	r := a.cur
	a.mu.Unlock()
	if r == nil || r.c.Sessions() == 0 {
		return nil
	}
	return r.c.Dial
}

func (a *Agent) speedsCopy() map[string]paths.Speed {
	out := make(map[string]paths.Speed, len(a.st.Speed))
	for k, v := range a.st.Speed {
		out[k] = v
	}
	return out
}

func (a *Agent) pingCopy() map[string]paths.Ping {
	out := make(map[string]paths.Ping, len(a.ping))
	for k, v := range a.ping {
		out[k] = v
	}
	return out
}

// start runs path p with a client of its own on the shared front.
func (a *Agent) start(ctx context.Context, p paths.Path, why string) error {
	net := a.netFn()
	a.mu.Lock()
	stored := a.st.Edges.Stored(net, p.ID)
	a.mu.Unlock()
	cfg, err := ConfigFor(a.cfg, p, stored)
	if err != nil {
		return err
	}
	c, err := client.NewWith(cfg, a.log, client.Options{Front: a.front})
	if err != nil {
		return err
	}
	rctx, cancel := context.WithCancel(ctx)
	r := &run{path: p, c: c, cancel: cancel, done: make(chan struct{}), start: time.Now(), why: why}
	go func() { defer close(r.done); c.Run(rctx) }()
	a.mu.Lock()
	a.cur = r
	a.mu.Unlock()
	a.log.Info("path started", "path", p.Name, "carrier", p.Carrier, "server", p.Server, "why", why)
	return nil
}

// stop ends the active client; quick = leave without draining streams (the path does not work).
func (a *Agent) stop(quick bool) {
	a.mu.Lock()
	r := a.cur
	a.cur = nil
	a.mu.Unlock()
	if r == nil {
		return
	}
	if quick {
		r.c.SetDrain(0)
	}
	r.cancel()
	select {
	case <-r.done:
	case <-time.After(15 * time.Second):
	}
}

// switchTo leaves the active path for one of cands (the first is the failover's choice; the others race it, see race.go).
func (a *Agent) switchTo(ctx context.Context, cands []paths.Path, why string) {
	a.mu.Lock()
	from, fromID := "", ""
	if a.cur != nil {
		from, fromID = a.cur.path.Name, a.cur.path.ID
	}
	a.events = append(a.events, Event{At: time.Now(), From: from, To: cands[0].Name, Why: why})
	if len(a.events) > 20 {
		a.events = a.events[len(a.events)-20:]
	}
	a.mu.Unlock()
	a.log.Warn("switching path", "from", from, "to", cands[0].Name, "why", why)
	if fromID != "" && (strings.HasPrefix(why, "no session") || why == "connect failed") {
		a.forget(fromID) // it did not work on this network
	}
	a.stop(true)
	if err := a.connectTo(ctx, cands, why); err != nil {
		a.log.Error("could not start the path", "path", cands[0].Name, "err", err)
	}
}

// phase maps the client's state onto the app's phases.
func (a *Agent) phase() (paths.Phase, *run) {
	a.mu.Lock()
	r := a.cur
	a.mu.Unlock()
	if r == nil {
		return paths.Stopped, nil
	}
	switch {
	case r.c.Sessions() > 0:
		r.everUp = true
		return paths.Connected, r
	case r.everUp:
		return paths.Connecting, r
	case r.c.SessionEnds()[carrier.EndDialFailed] > 0:
		return paths.Failed, r
	}
	return paths.Starting, r
}

// resetAfter: with no session for this long the failover starts over (a long outage tried every path).
const resetAfter = 5 * time.Minute

// Run blocks until ctx ends. Listen must have been called.
func (a *Agent) Run(ctx context.Context) error {
	fctx, stopFront := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); a.front.Serve(fctx) }()
	adminDone := a.serveAdmin(ctx)
	defer func() { <-adminDone }()
	defer func() { a.stop(false); stopFront(); wg.Wait() }()

	cached := a.loadCache()
	if err := a.Refresh(ctx); err != nil && !cached {
		for d := 5 * time.Second; ; d = min(d*2, time.Minute) {
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(d):
			}
			if a.Refresh(ctx) == nil {
				break
			}
		}
	}
	a.measurePings(ctx)
	cands := a.candidates(nil, true)
	if len(cands) == 0 {
		return errors.New("agent: the subscription has no usable path")
	}
	if err := a.connectTo(ctx, cands, "best path at start"); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return nil
	}
	var bg sync.WaitGroup
	for _, f := range []func(context.Context){a.subLoop, a.measureLoop, a.edgeLoop, a.reportLoop} {
		bg.Add(1)
		go func() { defer bg.Done(); f(ctx) }()
	}
	a.monitor(ctx)
	bg.Wait()
	return nil
}

// monitor watches the tunnel once a second: failover, the diagnostics counters and the failing-edge watch.
func (a *Agent) monitor(ctx context.Context) {
	t := time.NewTicker(a.monitorEvery)
	defer t.Stop()
	var downSince time.Time
	var lastLearn time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		phase, r := a.phase()
		if r == nil {
			continue
		}
		now := time.Now()
		a.feed(phase, r, now)
		if phase == paths.Connected {
			downSince = time.Time{}
			a.noteStable(r, now)
			if now.Sub(lastLearn) >= 10*time.Second {
				lastLearn = now
				a.learnFromTraffic(r)
			}
		} else {
			r.upSince = time.Time{}
			if downSince.IsZero() {
				downSince = now
			}
			if now.Sub(downSince) >= resetAfter {
				a.fo.Reset()
				downSince = now
			}
		}
		a.mu.Lock()
		g, pin := a.group, a.cfg.Client.Path
		ping, speeds := a.pingCopy(), a.speedsCopy()
		a.mu.Unlock()
		if !inGroup(g, r.path.ID) { // a refresh removed the path in use
			if cands := a.candidates(nil, true); len(cands) > 0 {
				a.switchTo(ctx, cands, "the path is not in the subscription any more")
			}
			continue
		}
		if next := a.fo.Decide(phase, r.path.ID, g, pin, ping, speeds, time.Since(a.started).Milliseconds()); next != nil {
			a.switchTo(ctx, a.failoverCands(*next, r.path.ID, g), a.fo.Last)
		}
	}
}

func inGroup(g paths.Group, id string) bool {
	for _, p := range g.Paths {
		if p.ID == id {
			return true
		}
	}
	return false
}

// feed gives the counters and the failure watch the tunnel's state.
func (a *Agent) feed(phase paths.Phase, r *run, now time.Time) {
	key := ""
	a.mu.Lock()
	if a.cfg.Client.ReportOn() && a.meta.Report {
		key = diag.PathKey(r.path.Server, r.path.Carrier)
	}
	a.mu.Unlock()
	rx, tx := r.c.ByteCounts()
	net := a.netFn()
	a.mu.Lock()
	a.track.OnStatus(a.st.Diag, diag.Status{
		Phase: phase, PathID: r.path.ID, Key: key, BytesDown: rx, BytesUp: tx, Err: r.c.LastEndError(), Net: net, Info: diag.NetInfo{Kind: "other", IPv6: hasGlobalIPv6()},
	}, time.Since(a.started), now.UnixMilli())
	a.mu.Unlock()
	if id := a.fail.Update(phase == paths.Failed, phase == paths.Starting || phase == paths.Connecting, r.path.ID, now); id != "" {
		a.mu.Lock()
		a.failQ[id] = true
		a.mu.Unlock()
	}
}

// subLoop refreshes the subscription every subscription_interval.
func (a *Agent) subLoop(ctx context.Context) {
	every, err := time.ParseDuration(a.cfg.Client.SubscriptionInterval)
	if err != nil || every <= 0 {
		every = 12 * time.Hour
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
		_ = a.Refresh(ctx)
	}
}

func hasGlobalIPv6() bool {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return false
	}
	for _, x := range addrs {
		if n, ok := x.(*net.IPNet); ok && n.IP.To4() == nil && n.IP.IsGlobalUnicast() && !n.IP.IsPrivate() {
			return true
		}
	}
	return false
}

// StateDir is where paths.json and the subscription cache live.
func (a *Agent) StateDir() string { return a.dir }

// failoverCands are the paths a failover races: the one it chose first, then the best untried others.
func (a *Agent) failoverCands(next paths.Path, curID string, g paths.Group) []paths.Path {
	skip := a.fo.Tried()
	skip[curID], skip[next.ID] = true, true
	a.mu.Lock()
	ping, speeds := a.pingCopy(), a.speedsCopy()
	a.mu.Unlock()
	out := []paths.Path{next}
	return append(out, paths.Candidates(g, "", ping, speeds, "", skip, paths.RaceMax-1)...)
}

// noteStable remembers the path in use for the current network once it has kept a session for stableAfter (a start that was not
// raced, or a path that took over after a failover, is learned this way). Called by the monitor while the path is connected.
func (a *Agent) noteStable(r *run, now time.Time) {
	if r.noted {
		return
	}
	if r.upSince.IsZero() {
		r.upSince = now
		return
	}
	if now.Sub(r.upSince) >= stableAfter {
		r.noted = true
		a.remember(r.path.ID, 0)
	}
}
