package client

import (
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
)

// Failover timing. Variables, so tests can shorten them.
var (
	autoFailAfter  = 3                // consecutive failed attempts on the current carrier before moving to the next
	autoProbeEvery = 10 * time.Minute // how often a better carrier than the current one is tried again

	// A ws or http session that dies within autoCutWindow of coming up, after
	// carrying at least autoCutBytes, met a path that cuts long connections (a CDN
	// from Iran cuts each connection after a few tens of KB): auto moves straight to
	// chunk and does not probe the persistent carriers again for autoCutHold, which
	// doubles on every new cut up to autoCutHoldMax. A probe is only a handshake,
	// and a handshake passes on such a path, so without the hold auto would flap.
	autoCutWindow  = 2 * time.Minute
	autoCutBytes   = int64(16 << 10)
	autoCutHold    = time.Hour
	autoCutHoldMax = 8 * time.Hour
)

// autoSoak is how long a session must stay up before the carrier counts as
// working: a carrier that connects and then stalls (a path that lets a few packets
// through, then drops the flow) must not look healthy. Nanoseconds, atomic: tests change it.
var autoSoakNs atomic.Int64

func init() { autoSoakNs.Store(int64(20 * time.Second)) }

func autoSoak() time.Duration { return time.Duration(autoSoakNs.Load()) }

// defaultAutoOrder is the order tried by carrier = "auto": the fast WebSocket
// first, then the long-poll http carrier, then one-connection-per-request chunk.
var defaultAutoOrder = []string{"ws", "http", "chunk"}

// picker holds which carrier the slots use. With one carrier it never changes.
// With "auto" it moves down the list after autoFailAfter consecutive failed
// attempts and moves back up when a probe of a better carrier succeeds.
type picker struct {
	log   *slog.Logger
	order []string

	mu      sync.Mutex
	cur     int
	fails   int
	changed chan struct{} // closed and replaced on every switch, so sessions on the old carrier can end
	hold    time.Duration // the next probe hold after a cut (0 = autoCutHold)
	until   time.Time     // no probes of better carriers before this
}

func newPicker(order []string, log *slog.Logger) *picker {
	return &picker{log: log, order: order, changed: make(chan struct{})}
}

// current is the carrier a new session should use, and a channel that is
// closed when the choice changes.
func (p *picker) current() (string, <-chan struct{}) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.order[p.cur], p.changed
}

func (p *picker) auto() bool { return len(p.order) > 1 }

// has reports whether the carrier is in the order.
func (p *picker) has(carrier string) bool {
	for _, c := range p.order {
		if c == carrier {
			return true
		}
	}
	return false
}

// cut records a session on a persistent carrier that came up and then died
// under its first transfer. It moves straight to chunk (when chunk is in the
// order and not current) and holds off probing the better carriers. It returns
// true when it switched.
func (p *picker) cut(carrier string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if carrier != p.order[p.cur] || len(p.order) < 2 {
		return false
	}
	to := -1
	for i, c := range p.order {
		if c == "chunk" {
			to = i
		}
	}
	if to < 0 || to == p.cur {
		return false
	}
	if p.hold == 0 {
		p.hold = autoCutHold
	}
	p.until = time.Now().Add(p.hold)
	p.log.Warn("the path cuts long connections (a session died under its first transfer); only chunk works on such a path, for example through a CDN from Iran", "carrier", carrier, "probe_again_in", p.hold.String())
	p.hold = min(2*p.hold, autoCutHoldMax)
	p.switchLocked(to, "the session died under its first transfer")
	return true
}
func (p *picker) switchLocked(to int, why string) {
	p.log.Warn("carrier switched", "from", p.order[p.cur], "to", p.order[to], "why", why)
	p.cur, p.fails = to, 0
	close(p.changed)
	p.changed = make(chan struct{})
}

// report records the result of one attempt on a carrier: up is true when a
// session got established. It returns true when this call switched carrier.
func (p *picker) report(carrier string, up bool) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if carrier != p.order[p.cur] || len(p.order) < 2 {
		return false // a late result for a carrier we already left
	}
	if up {
		p.fails = 0
		return false
	}
	p.fails++
	if p.fails < autoFailAfter {
		return false
	}
	p.switchLocked((p.cur+1)%len(p.order), "no session after repeated attempts")
	return true
}

// better lists the carriers ranked above the current one, best first; none
// while a hold after a cut lasts.
func (p *picker) better() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if time.Now().Before(p.until) {
		return nil
	}
	return append([]string(nil), p.order[:p.cur]...)
}

// promote moves to a carrier ranked above the current one, after a probe of it worked.
func (p *picker) promote(carrier string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i := 0; i < p.cur; i++ {
		if p.order[i] == carrier {
			p.switchLocked(i, "a better carrier works again")
			return
		}
	}
}

// SetCutTiming changes the cut detection (window, bytes) and the probe hold
// after a cut, and returns a function that restores them. For tests.
func SetCutTiming(window time.Duration, bytes int64, hold time.Duration) (restore func()) {
	w, b, h, m := autoCutWindow, autoCutBytes, autoCutHold, autoCutHoldMax
	autoCutWindow, autoCutBytes, autoCutHold, autoCutHoldMax = window, bytes, hold, 8*hold
	return func() { autoCutWindow, autoCutBytes, autoCutHold, autoCutHoldMax = w, b, h, m }
}

// SetAutoTiming changes the failover timing and returns a function that
// restores it. It exists for tests in other packages.
func SetAutoTiming(failAfter int, probeEvery, soak time.Duration) (restore func()) {
	oldF, oldP, oldS := autoFailAfter, autoProbeEvery, autoSoak()
	autoFailAfter, autoProbeEvery = failAfter, probeEvery
	autoSoakNs.Store(int64(soak))
	return func() { autoFailAfter, autoProbeEvery = oldF, oldP; autoSoakNs.Store(int64(oldS)) }
}
