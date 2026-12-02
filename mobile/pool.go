package mobile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"hstun/internal/proto"
	"hstun/internal/tun"
)

// Pool mode: the profile carries "pool": {...} and the tunnel's upstream is a Pool instead of one server. A pool is built from a
// list of member profiles (each an hstun or Xray profile, run as an upstream of its own). It keeps the best "hot" members
// connected, the others idle (not started, so they cost nothing), sends each new TCP stream or UDP association to the healthy hot
// member with the fewest active streams, and leaves an existing stream where it is. A member that fails its probes or a burst of
// dials is marked down and the best idle member takes its place at once; a clearly better idle member (30 % better score twice in
// a row) replaces the worst hot one, which drains. The pool can be restricted to one exit country: only members whose known exit
// country is that one are used, and when none is up the pool says so instead of leaving from another country.
//
//	"pool": {"hot": 2,                       // 1..4, default 2
//	         "exit_ip": "",                  // "" = any exit; else only members whose exit address is this one
//	         "members": [{"id": "...", "name": "...", "profile": {<an hstun or xray profile>},
//	                      "exit_ip": "", "exit_country": "", "exit_code": "", "exit_at": 0,   // what the app knows (cache)
//	                      "latency_ms": 0, "down_mbit": 0}]}                                  // earlier ping and speed results
//
// The pool-level fields of the profile (dns, mtu, udp, quic, proxy_listen, proxy_user, proxy_pass, bootstrap_dns) apply to the
// whole pool; the members' own proxy fields are ignored (a member never listens on a port).

// poolSpec is the "pool" object of a profile.
type poolSpec struct {
	Hot         int              `json:"hot"`
	ExitCountry string           `json:"exit_country"`
	Members     []poolMemberSpec `json:"members"`
}

type poolMemberSpec struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Profile     json.RawMessage `json:"profile"`
	ExitIP      string          `json:"exit_ip"`
	ExitCountry string          `json:"exit_country"`
	ExitCode    string          `json:"exit_code"`
	ExitAt      int64           `json:"exit_at"` // unix seconds of the lookup, 0 = never
	LatencyMs   float64         `json:"latency_ms"`
	DownMbit    float64         `json:"down_mbit"`
}

// Member states, as the UI sees them.
const (
	mIdle     = "idle"     // not started
	mStarting = "starting" // started, the first probe has not passed
	mHot      = "hot"      // connected and healthy: takes new streams
	mDraining = "draining" // connected, takes no new streams, closes when its streams end
	mDown     = "down"     // failed; retried later
)

// poolTimings are the pool's clocks (the tests shorten them).
type poolTimings struct {
	tick         time.Duration // the housekeeping loop
	probeEvery   time.Duration // health probe of a hot member
	probeRetry   time.Duration // the next probe after a failed one
	probeTimeout time.Duration
	startRetry   time.Duration // between first-probe attempts of a starting member
	startTimeout time.Duration // a member that has not passed its first probe by then is down
	rankVisible  time.Duration // idle re-rank while the app is on screen
	rankHidden   time.Duration
	drainMax     time.Duration
	downBackoff  time.Duration // first retry of a down member; doubles up to downMax
	downMax      time.Duration
	exitTTL      time.Duration // how long an exit lookup is trusted
}

func defaultPoolTimings() poolTimings {
	return poolTimings{
		tick: time.Second, probeEvery: 30 * time.Second, probeRetry: 5 * time.Second, probeTimeout: 8 * time.Second,
		startRetry: time.Second, startTimeout: 25 * time.Second,
		rankVisible: 10 * time.Minute, rankHidden: 30 * time.Minute, drainMax: 2 * time.Minute,
		downBackoff: 30 * time.Second, downMax: 10 * time.Minute, exitTTL: 6 * time.Hour,
	}
}

const (
	poolDefaultHot   = 2
	poolMaxHot       = 4
	poolBurst        = 3    // consecutive dial errors that call for an urgent probe
	poolRankPerRound = 6    // idle members re-ranked per round (oldest first)
	poolUnknownMs    = 800  // latency assumed for a member never measured
	poolBetter       = 0.70 // an idle member must score below this share of the worst hot one
)

type exitInfo struct {
	IP, Country, Code string
	At                time.Time
}

// probeResult is what one health probe learned.
type probeResult struct {
	Ms   float64
	Exit *exitInfo // set when the probe also looked up the exit address
}

// poolHooks are the parts that touch real servers (the tests replace them with fakes).
type poolHooks struct {
	// open starts the member's upstream (no Run yet).
	open func(m *poolMemberSpec) (upstream, error)
	// probe checks that the member carries traffic: one request through it. wantExit asks for the exit address too.
	probe func(ctx context.Context, m *poolMemberSpec, up upstream, wantExit bool) (probeResult, error)
}

type pmember struct {
	spec poolMemberSpec
	kind string // hstun or xray

	// guarded by Pool.mu
	state       string
	reason      string
	up          upstream
	cancel      context.CancelFunc
	done        chan struct{}
	gen         int // bumps at every start, so a late goroutine of an older run is ignored
	latency     float64
	rankMs      float64 // idle ping, 0 = none
	rankedAt    time.Time
	rankFails   int
	probes      int
	probeFails  int
	fails       int // consecutive probe failures
	dialErrs    int // consecutive dial errors
	probing     bool
	nextProbe   time.Time
	downUntil   time.Time
	backoff     time.Duration
	hotSince    time.Time
	drainBy     time.Time
	wantSwap    bool // started to replace the worst hot member
	exit        exitInfo
	exitTried   time.Time
	baseDown    int64
	baseUp      int64
	lastDown    int64
	lastUp      int64
	downloadMbt float64

	active atomic.Int64
	opened atomic.Int64
	failed atomic.Int64
}

// Pool is an upstream made of several upstreams.
type Pool struct {
	hot         int
	exitCountry string // restriction (upper-case ISO code), "" = any
	hooks       poolHooks
	tm          poolTimings
	log         *slog.Logger

	mu      sync.Mutex
	members []*pmember
	ctx     context.Context
	visible bool
	nextRnk time.Time
	ranking bool
	streak  struct {
		id string
		n  int
	}
	wg sync.WaitGroup

	proxy *poolProxy
}

var errPoolDown = errors.New("pool: no server is up")

func newPoolFromProfile(p *profile, prot Protector, log *slog.Logger) (*Pool, error) {
	pl, err := newPool(p.Pool, p, log, poolHooks{}, defaultPoolTimings())
	if err != nil {
		return nil, err
	}
	pl.hooks = realPoolHooks(p, prot, log)
	if p.ProxyListen != "" {
		if err := pl.listenProxy(p); err != nil {
			return nil, err
		}
	}
	return pl, nil
}

func newPool(spec *poolSpec, _ *profile, log *slog.Logger, h poolHooks, tm poolTimings) (*Pool, error) {
	if spec == nil || len(spec.Members) == 0 {
		return nil, errors.New("pool: no members")
	}
	hot := spec.Hot
	if hot == 0 {
		hot = poolDefaultHot
	}
	if hot < 1 || hot > poolMaxHot {
		return nil, fmt.Errorf("pool: hot must be 1..%d, got %d", poolMaxHot, hot)
	}
	cc := strings.ToUpper(strings.TrimSpace(spec.ExitCountry))
	if cc != "" && (len(cc) != 2 || cc[0] < 'A' || cc[0] > 'Z' || cc[1] < 'A' || cc[1] > 'Z') {
		return nil, fmt.Errorf("pool: exit_country %q is not a country code", spec.ExitCountry)
	}
	pl := &Pool{hot: hot, exitCountry: cc, hooks: h, tm: tm, log: log, visible: true}
	seen := map[string]bool{}
	for i, ms := range spec.Members {
		if ms.ID == "" {
			ms.ID = fmt.Sprintf("m%d", i)
		}
		if seen[ms.ID] {
			return nil, fmt.Errorf("pool: duplicate member id %q", ms.ID)
		}
		seen[ms.ID] = true
		m := &pmember{spec: ms, state: mIdle, kind: "hstun"}
		var mp profile
		if err := json.Unmarshal(ms.Profile, &mp); err != nil {
			return nil, fmt.Errorf("pool: member %q: %w", ms.ID, err)
		}
		if mp.isXray() {
			m.kind = "xray"
		}
		ip := net.ParseIP(strings.TrimSpace(ms.ExitIP))
		if code := strings.ToUpper(strings.TrimSpace(ms.ExitCode)); ip != nil || code != "" {
			m.exit = exitInfo{Country: ms.ExitCountry, Code: code}
			if ip != nil {
				m.exit.IP = ip.String()
			}
			if ms.ExitAt > 0 {
				m.exit.At = time.Unix(ms.ExitAt, 0)
			}
		}
		m.downloadMbt = ms.DownMbit
		pl.members = append(pl.members, m)
	}
	return pl, nil
}

// ---- scoring ----

// latencyOf is the member's latency estimate: the probe average while it is connected, else the idle ping, else what the app
// measured before, else a middling default.
func (m *pmember) latencyOf() float64 {
	switch {
	case m.latency > 0:
		return m.latency
	case m.rankMs > 0:
		return m.rankMs
	case m.spec.LatencyMs > 0:
		return m.spec.LatencyMs
	}
	return poolUnknownMs
}

// score is lower for a better member: the latency, a penalty for a slow link (known download speed: 400 ms at 1 Mbit/s, 8 ms
// at 50; unknown: 100 ms), and up to four times the latency for a member whose probes fail.
func (m *pmember) score() float64 {
	lat := m.latencyOf()
	pen := 100.0
	if m.downloadMbt > 0 {
		pen = 400 / max(m.downloadMbt, 0.25)
	}
	failRate := 0.0
	if m.probes > 0 {
		failRate = float64(m.probeFails) / float64(m.probes)
	}
	return lat*(1+3*failRate) + pen
}

// eligible: may this member be used under the pool's exit restriction? A member whose exit country is not known is not.
func (pl *Pool) eligible(m *pmember) bool {
	if pl.exitCountry == "" {
		return true
	}
	return strings.EqualFold(m.exit.Code, pl.exitCountry)
}

// ---- choosing ----

// pick returns the hot member for a new stream: fewest active streams, ties to the lower latency, then the id. Members that
// just had a burst of dial errors come last. skip are members already tried for this stream.
func (pl *Pool) pick(skip map[*pmember]bool, udp bool) *pmember {
	pl.mu.Lock()
	defer pl.mu.Unlock()
	var best *pmember
	better := func(a, b *pmember) bool { // is a better than b?
		if (a.dialErrs >= poolBurst) != (b.dialErrs >= poolBurst) {
			return a.dialErrs < poolBurst
		}
		if x, y := a.active.Load(), b.active.Load(); x != y {
			return x < y
		}
		if x, y := a.latencyOf(), b.latencyOf(); x != y {
			return x < y
		}
		return a.spec.ID < b.spec.ID
	}
	for _, m := range pl.members {
		if m.state != mHot || skip[m] || !pl.eligible(m) {
			continue
		}
		if udp && m.up.UDPLevel() == proto.UDPNone {
			continue
		}
		if best == nil || better(m, best) {
			best = m
		}
	}
	return best
}

func (pl *Pool) noMemberErr() error {
	if pl.exitCountry != "" {
		return fmt.Errorf("pool: no server with exit in %s is up", pl.exitCountry)
	}
	return errPoolDown
}

// ---- upstream ----

// poolConn counts a stream as active until it ends. It passes half-close and reset on to the member's connection.
type poolConn struct {
	net.Conn
	m    *pmember
	once sync.Once
}

func (c *poolConn) release() { c.once.Do(func() { c.m.active.Add(-1) }) }

func (c *poolConn) Close() error { c.release(); return c.Conn.Close() }

func (c *poolConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return c.Close()
}

func (c *poolConn) Reset() error {
	c.release()
	if r, ok := c.Conn.(interface{ Reset() error }); ok {
		return r.Reset()
	}
	return c.Conn.Close()
}

// Dial opens a TCP stream on the best hot member; when that fails it tries the next one, so a dying member costs a new stream
// no more than a failed attempt.
func (pl *Pool) Dial(ctx context.Context, addr string) (net.Conn, error) {
	tried := map[*pmember]bool{}
	var lastErr error
	for {
		m := pl.pick(tried, false)
		if m == nil {
			if lastErr != nil {
				return nil, fmt.Errorf("%w (last error: %v)", pl.noMemberErr(), lastErr)
			}
			return nil, pl.noMemberErr()
		}
		m.active.Add(1)
		c, err := m.up.Dial(ctx, addr)
		if err != nil {
			m.active.Add(-1)
			m.failed.Add(1)
			pl.dialFailed(m)
			if ctx.Err() != nil {
				return nil, err
			}
			tried[m], lastErr = true, err
			continue
		}
		m.opened.Add(1)
		pl.dialOK(m)
		return &poolConn{Conn: c, m: m}, nil
	}
}

func (pl *Pool) dialOK(m *pmember) {
	pl.mu.Lock()
	m.dialErrs = 0
	pl.mu.Unlock()
}

// dialFailed counts a dial error; a burst makes the next probe urgent and one more failure then marks the member down.
func (pl *Pool) dialFailed(m *pmember) {
	pl.mu.Lock()
	defer pl.mu.Unlock()
	m.dialErrs++
	if m.dialErrs == poolBurst && m.state == mHot {
		m.fails = max(m.fails, 1)
		m.nextProbe = time.Time{}
	}
}

type poolAssoc struct {
	tun.Assoc
	m    *pmember
	once sync.Once
}

func (a *poolAssoc) release() { a.once.Do(func() { a.m.active.Add(-1) }) }
func (a *poolAssoc) Close()   { a.release(); a.Assoc.Close() }

func (pl *Pool) OpenUDP(ctx context.Context, first proto.UDPDest, flags byte) (tun.Assoc, error) {
	tried := map[*pmember]bool{}
	var lastErr error
	for {
		m := pl.pick(tried, true)
		if m == nil {
			if lastErr != nil {
				return nil, lastErr
			}
			return nil, pl.noMemberErr()
		}
		m.active.Add(1)
		a, err := m.up.OpenUDP(ctx, first, flags)
		if err != nil {
			m.active.Add(-1)
			if ctx.Err() != nil {
				return nil, err
			}
			tried[m], lastErr = true, err
			continue
		}
		m.opened.Add(1)
		pa := &poolAssoc{Assoc: a, m: m}
		go func() { <-a.Done(); pa.release() }()
		return pa, nil
	}
}

// UDPLevel is the best level among the hot members (OpenUDP only picks one that has UDP).
func (pl *Pool) UDPLevel() int {
	pl.mu.Lock()
	defer pl.mu.Unlock()
	lvl := proto.UDPNone
	for _, m := range pl.members {
		if m.state == mHot && pl.eligible(m) {
			lvl = max(lvl, m.up.UDPLevel())
		}
	}
	return lvl
}

func (pl *Pool) IsRealtime(d proto.UDPDest) bool {
	pl.mu.Lock()
	defer pl.mu.Unlock()
	for _, m := range pl.members {
		if m.state == mHot && pl.eligible(m) && m.up.IsRealtime(d) {
			return true
		}
	}
	return false
}

func (pl *Pool) SocksAddr() net.Addr {
	if pl.proxy == nil {
		return nil
	}
	return pl.proxy.l.Addr()
}

// Reconnect (a network change): every connected member drops what it has, and all of them are probed at once.
func (pl *Pool) Reconnect() {
	pl.mu.Lock()
	var ups []upstream
	for _, m := range pl.members {
		if m.state == mHot || m.state == mDraining {
			ups = append(ups, m.up)
			m.nextProbe = time.Time{}
		}
	}
	pl.mu.Unlock()
	for _, u := range ups {
		u.Reconnect()
	}
}

// SetVisible tells the pool whether the app is on screen (idle members are re-ranked more often then).
func (pl *Pool) SetVisible(v bool) {
	pl.mu.Lock()
	pl.visible = v
	pl.mu.Unlock()
}

// ---- lifecycle ----

// Run blocks until ctx is cancelled and every member has been stopped.
func (pl *Pool) Run(ctx context.Context) {
	pl.mu.Lock()
	pl.ctx = ctx
	pl.nextRnk = time.Now().Add(pl.rankEvery())
	pl.mu.Unlock()
	if pl.proxy != nil {
		pl.wg.Add(1)
		go func() { defer pl.wg.Done(); pl.proxy.serve(ctx, pl) }()
	}
	pl.housekeep() // starts the first hot members right away
	t := time.NewTicker(pl.tm.tick)
	defer t.Stop()
loop:
	for {
		select {
		case <-ctx.Done():
			break loop
		case <-t.C:
			pl.housekeep()
		}
	}
	if pl.proxy != nil {
		pl.proxy.l.Close()
	}
	pl.mu.Lock()
	var stops []func()
	for _, m := range pl.members {
		if m.up != nil {
			stops = append(stops, pl.detachLocked(m))
			m.state = mIdle
		}
	}
	pl.mu.Unlock()
	for _, s := range stops {
		pl.wg.Add(1)
		go func() { defer pl.wg.Done(); s() }() // concurrently: each waits for its member
	}
	pl.wg.Wait()
}

func (pl *Pool) rankEvery() time.Duration {
	if pl.visible {
		return pl.tm.rankVisible
	}
	return pl.tm.rankHidden
}

// housekeep runs every tick: it ends finished drains, retries down members, probes, ranks and keeps the hot count.
func (pl *Pool) housekeep() {
	now := time.Now()
	pl.mu.Lock()
	if pl.ctx == nil || pl.ctx.Err() != nil {
		pl.mu.Unlock()
		return
	}
	var stops []func()
	for _, m := range pl.members {
		switch m.state {
		case mDraining:
			if m.active.Load() == 0 || !now.Before(m.drainBy) {
				stops = append(stops, pl.detachLocked(m))
				m.state = mIdle
			}
		case mDown:
			if !now.Before(m.downUntil) {
				m.state, m.reason = mIdle, ""
			}
		case mHot:
			if !m.probing && !now.Before(m.nextProbe) {
				pl.probeLocked(m)
			}
		}
	}
	pl.balanceLocked()
	if !pl.ranking && !now.Before(pl.nextRnk) {
		pl.ranking = true
		pl.wg.Add(1)
		go func() { defer pl.wg.Done(); pl.rankRound() }()
	}
	pl.mu.Unlock()
	for _, s := range stops {
		s()
	}
}

// balanceLocked starts the best idle members until the hot count is reached.
func (pl *Pool) balanceLocked() {
	n := 0
	for _, m := range pl.members {
		if (m.state == mHot || m.state == mStarting) && pl.eligible(m) {
			n++
		}
	}
	for n < pl.hot {
		m := pl.bestIdleLocked()
		if m == nil {
			return
		}
		pl.startLocked(m)
		n++
	}
}

func (pl *Pool) bestIdleLocked() *pmember {
	var best *pmember
	for _, m := range pl.members {
		if m.state != mIdle || !pl.eligible(m) {
			continue
		}
		if best == nil || m.score() < best.score() || (m.score() == best.score() && m.spec.ID < best.spec.ID) {
			best = m
		}
	}
	return best
}

// startLocked begins starting m in the background: open, then probe until the first probe passes.
func (pl *Pool) startLocked(m *pmember) {
	m.state, m.reason = mStarting, ""
	m.gen++
	gen := m.gen
	m.fails, m.dialErrs, m.latency = 0, 0, 0
	pl.wg.Add(1)
	go func() {
		defer pl.wg.Done()
		pl.startMember(m, gen)
	}()
}

func (pl *Pool) startMember(m *pmember, gen int) {
	up, err := pl.hooks.open(&m.spec)
	if err != nil {
		pl.failStart(m, gen, err)
		return
	}
	mctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); up.Run(mctx) }()
	pl.mu.Lock()
	if m.gen != gen || m.state != mStarting || pl.ctx.Err() != nil {
		pl.mu.Unlock()
		cancel()
		<-done
		return
	}
	m.up, m.cancel, m.done = up, cancel, done
	ctx := pl.ctx
	pl.mu.Unlock()

	deadline := time.Now().Add(pl.tm.startTimeout)
	var res probeResult
	asked := pl.wantExit(m)
	for {
		pctx, pc := context.WithTimeout(ctx, pl.tm.probeTimeout)
		res, err = pl.hooks.probe(pctx, &m.spec, up, asked)
		pc()
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			return
		}
		if !time.Now().Add(pl.tm.startRetry).Before(deadline) {
			pl.failStart(m, gen, fmt.Errorf("first probe: %w", err))
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(pl.tm.startRetry):
		}
	}
	pl.mu.Lock()
	defer pl.mu.Unlock()
	if m.gen != gen || m.state != mStarting {
		return
	}
	pl.applyProbeLocked(m, res, asked)
	if !pl.eligible(m) {
		// it leaves from another address than the pool's: not a member of this pool
		m.state, m.reason = mDown, "wrong exit"
		m.downUntil = time.Now().Add(30 * time.Minute)
		pl.detachAsyncLocked(m)
		return
	}
	m.state, m.hotSince = mHot, time.Now()
	m.nextProbe = time.Now().Add(pl.tm.probeEvery)
	pl.log.Info("pool member hot", "member", m.spec.ID, "ms", m.latency)
	if m.wantSwap {
		m.wantSwap = false
		pl.drainWorstLocked(m)
	}
}

func (pl *Pool) wantExit(m *pmember) bool {
	pl.mu.Lock()
	defer pl.mu.Unlock()
	return pl.wantExitLocked(m)
}

func (pl *Pool) wantExitLocked(m *pmember) bool {
	stale := m.exit.Code == "" || m.exit.At.IsZero() || time.Since(m.exit.At) > pl.tm.exitTTL
	return stale && time.Since(m.exitTried) > time.Hour
}

// applyProbeLocked records a passed probe.
func (pl *Pool) applyProbeLocked(m *pmember, r probeResult, askedExit bool) {
	m.probes++
	if askedExit {
		m.exitTried = time.Now() // a failed lookup is not repeated for an hour
	}
	m.fails = 0
	if m.latency == 0 {
		m.latency = r.Ms
	} else {
		m.latency = 0.7*m.latency + 0.3*r.Ms
	}
	if r.Exit != nil {
		m.exit = *r.Exit
	}
}

// failStart marks a member that did not start down.
func (pl *Pool) failStart(m *pmember, gen int, err error) {
	pl.mu.Lock()
	defer pl.mu.Unlock()
	if m.gen != gen || m.state != mStarting {
		return
	}
	pl.log.Warn("pool member did not start", "member", m.spec.ID, "error", err.Error())
	m.probes++
	m.probeFails++
	pl.markDownLocked(m, err.Error())
	m.wantSwap = false
}

func (pl *Pool) markDownLocked(m *pmember, reason string) {
	now := time.Now()
	if !m.hotSince.IsZero() && now.Sub(m.hotSince) > 10*time.Minute {
		m.backoff = 0
	}
	m.hotSince = time.Time{}
	if m.backoff == 0 {
		m.backoff = pl.tm.downBackoff
	} else {
		m.backoff = min(m.backoff*2, pl.tm.downMax)
	}
	m.state, m.reason = mDown, reason
	m.downUntil = now.Add(m.backoff)
	m.wantSwap = false
	pl.detachAsyncLocked(m)
}

// detachLocked takes the member's running upstream off it and returns the function that stops it (call it without the lock).
func (pl *Pool) detachLocked(m *pmember) func() {
	up, cancel, done := m.up, m.cancel, m.done
	if up != nil {
		st := map[string]any{}
		up.FillStats(st)
		m.baseDown += toInt64(st["bytes_down"])
		m.baseUp += toInt64(st["bytes_up"])
	}
	m.up, m.cancel, m.done = nil, nil, nil
	m.lastDown, m.lastUp = 0, 0
	m.gen++
	return func() {
		if cancel == nil {
			return
		}
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		}
	}
}

func (pl *Pool) detachAsyncLocked(m *pmember) {
	stop := pl.detachLocked(m)
	pl.wg.Add(1)
	go func() { defer pl.wg.Done(); stop() }()
}

// drainWorstLocked makes the worst hot member (other than keep) stop taking new streams.
func (pl *Pool) drainWorstLocked(keep *pmember) {
	var worst *pmember
	for _, m := range pl.members {
		if m == keep || m.state != mHot {
			continue
		}
		if worst == nil || m.score() > worst.score() {
			worst = m
		}
	}
	if worst == nil {
		return
	}
	worst.state = mDraining
	worst.drainBy = time.Now().Add(pl.tm.drainMax)
	pl.log.Info("pool member draining", "member", worst.spec.ID)
}

// ---- probing ----

func (pl *Pool) probeLocked(m *pmember) {
	m.probing = true
	gen, up := m.gen, m.up
	want := pl.wantExitLocked(m)
	pl.wg.Add(1)
	go func() {
		defer pl.wg.Done()
		ctx, cancel := context.WithTimeout(pl.ctx, pl.tm.probeTimeout)
		res, err := pl.hooks.probe(ctx, &m.spec, up, want)
		cancel()
		pl.mu.Lock()
		defer pl.mu.Unlock()
		m.probing = false
		if m.gen != gen || m.state != mHot {
			return
		}
		if err != nil {
			if pl.ctx.Err() != nil {
				return
			}
			m.probes++
			m.probeFails++
			m.fails++
			if m.fails >= 2 {
				pl.log.Warn("pool member down", "member", m.spec.ID, "error", err.Error())
				pl.markDownLocked(m, err.Error())
				pl.balanceLocked() // the best idle member takes its place now
				return
			}
			m.nextProbe = time.Now().Add(pl.tm.probeRetry)
			return
		}
		pl.applyProbeLocked(m, res, want)
		m.dialErrs = 0
		m.nextProbe = time.Now().Add(pl.tm.probeEvery)
		if !pl.eligible(m) { // its exit address changed: it belongs to another group now
			pl.markDownLocked(m, "wrong exit")
			m.downUntil = time.Now().Add(30 * time.Minute)
			pl.balanceLocked()
		}
	}()
}

// ---- idle ranking and promotion ----

// rankRound pings the idle members that were measured longest ago (at most poolRankPerRound, two at a time), then looks
// whether one of them is clearly better than the worst hot member.
func (pl *Pool) rankRound() {
	pl.mu.Lock()
	var cands []*pmember
	for _, m := range pl.members {
		if m.state == mIdle && pl.eligible(m) {
			cands = append(cands, m)
		}
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].rankedAt.Before(cands[j].rankedAt) })
	if len(cands) > poolRankPerRound {
		cands = cands[:poolRankPerRound]
	}
	ctx := pl.ctx
	pl.mu.Unlock()

	var wg sync.WaitGroup
	sem := make(chan struct{}, 2)
	for _, m := range cands {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			ms, err := pl.rankOne(ctx, m)
			pl.mu.Lock()
			defer pl.mu.Unlock()
			m.rankedAt = time.Now()
			if err != nil {
				m.rankFails++
				m.rankMs = 0
				return
			}
			m.rankFails = 0
			m.rankMs = ms
		}()
	}
	wg.Wait()
	pl.mu.Lock()
	pl.ranking = false
	pl.nextRnk = time.Now().Add(pl.rankEvery())
	if ctx.Err() == nil {
		pl.considerPromotionLocked()
	}
	pl.mu.Unlock()
}

// rankOne measures an idle member: it starts it for a moment and times one probe, so the figure compares with the hot
// members' probes.
func (pl *Pool) rankOne(ctx context.Context, m *pmember) (float64, error) {
	up, err := pl.hooks.open(&m.spec)
	if err != nil {
		return 0, err
	}
	rctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); up.Run(rctx) }()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		}
	}()
	var lastErr error
	best := 0.0
	for range 3 { // an hstun client needs a moment to get its session
		pctx, pc := context.WithTimeout(ctx, pl.tm.probeTimeout)
		r, err := pl.hooks.probe(pctx, &m.spec, up, false)
		pc()
		if err == nil {
			best = r.Ms
			lastErr = nil
			break
		}
		lastErr = err
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(pl.tm.startRetry):
		}
	}
	return best, lastErr
}

// considerPromotionLocked: the best idle member that scores below 70 % of the worst hot member's score twice in a row (two
// rounds, the same member) is started as an extra; when it is hot the worst one drains.
func (pl *Pool) considerPromotionLocked() {
	best := pl.bestIdleLocked()
	var worst *pmember
	hotN := 0
	for _, m := range pl.members {
		if m.state == mStarting && m.wantSwap {
			pl.streak.n = 0
			return // a swap is under way
		}
		if m.state == mHot && pl.eligible(m) {
			hotN++
			if worst == nil || m.score() > worst.score() {
				worst = m
			}
		}
	}
	if best == nil || worst == nil || hotN < pl.hot || best.rankMs == 0 || best.score() > worst.score()*poolBetter {
		pl.streak.n = 0
		return
	}
	if pl.streak.id == best.spec.ID {
		pl.streak.n++
	} else {
		pl.streak.id, pl.streak.n = best.spec.ID, 1
	}
	if pl.streak.n < 2 {
		return
	}
	pl.streak.n = 0
	best.wantSwap = true
	pl.log.Info("pool promotes a better member", "member", best.spec.ID, "replaces", worst.spec.ID)
	pl.startLocked(best)
}

// ---- stats ----

// FillStats adds the pool's totals to the Stats map and the whole picture under "pool".
func (pl *Pool) FillStats(out map[string]any) {
	pl.mu.Lock()
	defer pl.mu.Unlock()
	var opened, failed, down, up int64
	hot, starting := 0, 0
	var members []map[string]any
	exits, codes := map[string]bool{}, map[string]bool{}
	for _, m := range pl.members {
		bd, bu := m.baseDown, m.baseUp
		if m.up != nil {
			st := map[string]any{}
			m.up.FillStats(st)
			bd += toInt64(st["bytes_down"])
			bu += toInt64(st["bytes_up"])
		}
		opened += m.opened.Load()
		failed += m.failed.Load()
		down += bd
		up += bu
		switch m.state {
		case mHot:
			hot++
			if m.exit.IP != "" {
				exits[m.exit.IP] = true
			}
			if m.exit.Code != "" {
				codes[m.exit.Code] = true
			}
		case mStarting:
			starting++
		}
		mm := map[string]any{
			"id": m.spec.ID, "name": m.spec.Name, "kind": m.kind, "state": m.state, "active": m.active.Load(),
			"opened": m.opened.Load(), "failed": m.failed.Load(), "bytes_down": bd, "bytes_up": bu,
			"latency_ms": round1(m.latencyOf()), "score": round1(m.score()),
			"exit_ip": m.exit.IP, "exit_country": m.exit.Country, "exit_code": m.exit.Code,
		}
		if !m.exit.At.IsZero() {
			mm["exit_at"] = m.exit.At.Unix()
		}
		if m.reason != "" && (m.state == mDown) {
			mm["reason"] = m.reason
		}
		members = append(members, mm)
	}
	state := "up"
	switch {
	case hot > 0:
	case starting > 0:
		state = "connecting"
	default:
		state = "down"
	}
	var ips []string
	for ip := range exits {
		ips = append(ips, ip)
	}
	sort.Strings(ips)
	var ccs []string
	for c := range codes {
		ccs = append(ccs, c)
	}
	sort.Strings(ccs)
	exitNow := ""
	if len(ips) == 1 {
		exitNow = ips[0]
	}
	countryNow := ""
	if len(ccs) == 1 {
		countryNow = ccs[0]
	}
	var active int64
	for _, m := range pl.members {
		active += m.active.Load()
	}
	out["carrier"] = "pool"
	out["sessions"] = hot
	out["streams"] = opened
	out["stream_errors"] = failed
	out["bytes_down"], out["bytes_up"] = down, up
	lvl := proto.UDPNone
	for _, m := range pl.members {
		if m.state == mHot && pl.eligible(m) {
			lvl = max(lvl, m.up.UDPLevel())
		}
	}
	out["udp_level"] = lvl
	out["pool"] = map[string]any{
		"state": state, "hot_target": pl.hot, "hot": hot, "exit_country": pl.exitCountry, "exit_now": exitNow, "exit_ips": ips,
		"country_now": countryNow, "exit_codes": ccs,
		"active": active, "members": members,
	}
}

func toInt64(v any) int64 {
	switch n := v.(type) {
	case int64:
		return n
	case uint64:
		return int64(n)
	case int:
		return int64(n)
	case float64:
		return int64(n)
	}
	return 0
}

func round1(f float64) float64 { return float64(int(f*10+0.5)) / 10 }

// PoolSetVisible tells a running pool whether the app is on screen (idle members are re-ranked every 10 minutes then, every
// 30 otherwise). It does nothing when no pool runs.
func PoolSetVisible(v bool) {
	mu.Lock()
	in := cur
	mu.Unlock()
	if in == nil {
		return
	}
	if pl, ok := in.up.(*Pool); ok {
		pl.SetVisible(v)
	}
}
