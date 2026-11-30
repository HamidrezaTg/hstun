package server

import (
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"hstun/internal/netx"
)

// Pre-auth limits (audit F2-03). A connection is "pre-auth" from accept until
// net/http leaves StateNew: the TLS handshake and the first request's headers
// (or the HTTP/2 preface). Slow TLS or slow headers are not failed handshakes,
// so the fail limiter never sees them; without these limits a few sources could
// hold every slot of max_conns by opening connections and sending nothing.
const (
	// preAuthWindow is how long a connection may take for TLS and the first
	// request's headers together (before: 10 s for TLS, then 10 s more for headers).
	preAuthWindow = 10 * time.Second
	// maxPreAuthPerSource caps the connections one source (an IPv4 address or an
	// IPv6 /64) may have in that state at once; trusted proxies are exempt. A
	// client finishes a handshake in well under a second, so even many users behind
	// one NAT address rarely have more than a few in flight.
	maxPreAuthPerSource = 32
	// preAuthEvictAge: when max_conns is full, the oldest pre-auth connection that
	// is at least this old is closed to make room. Real handshakes are young; the
	// ones that sit there are the slow ones.
	preAuthEvictAge = time.Second
)

type preAuth struct {
	window    atomic.Int64 // time.Duration; tests shorten it
	evictAge  time.Duration
	perSource int // guarded by mu
	exempt    ranges

	mu       sync.Mutex
	pending  map[*preConn]struct{}
	bySource map[string]int

	refused, evicted atomic.Int64
}

func newPreAuth(perSource int, exempt ranges) *preAuth {
	p := &preAuth{evictAge: preAuthEvictAge, perSource: perSource, exempt: exempt,
		pending: map[*preConn]struct{}{}, bySource: map[string]int{}}
	p.window.Store(int64(preAuthWindow))
	return p
}

// wrap registers an accepted connection; nil means it was refused (and closed).
func (p *preAuth) wrap(c net.Conn) net.Conn {
	pc := &preConn{Conn: c, p: p, born: time.Now()}
	ip := peerIP(c)
	if ip != nil && !(p.exempt != nil && p.exempt.contains(ip)) {
		pc.source = netx.IPKey(ip)
	}
	p.mu.Lock()
	if pc.source != "" && p.perSource > 0 && p.bySource[pc.source] >= p.perSource {
		p.mu.Unlock()
		p.refused.Add(1)
		_ = c.Close()
		return nil
	}
	p.pending[pc] = struct{}{}
	if pc.source != "" {
		p.bySource[pc.source]++
	}
	pc.isPending.Store(true)
	p.mu.Unlock()
	_ = pc.SetReadDeadline(time.Time{}) // the window until net/http sets its own
	return pc
}

// leave ends pre-auth; restore puts back the read deadline net/http asked for
// last (the first request's body keeps its own ReadTimeout, not the window).
func (p *preAuth) leave(pc *preConn, restore bool) {
	if restore {
		pc.mu.Lock()
		was := pc.isPending.CompareAndSwap(true, false)
		if was {
			_ = pc.Conn.SetReadDeadline(pc.wanted)
		}
		pc.mu.Unlock()
		if !was {
			return
		}
	} else if !pc.isPending.CompareAndSwap(true, false) {
		return
	}
	p.mu.Lock()
	delete(p.pending, pc)
	if pc.source != "" {
		if p.bySource[pc.source]--; p.bySource[pc.source] <= 0 {
			delete(p.bySource, pc.source)
		}
	}
	p.mu.Unlock()
}

// evictOldest closes the oldest pre-auth connection that is at least evictAge
// old and reports whether it found one. It is the LimitListener's OnFull.
func (p *preAuth) evictOldest() bool {
	cutoff := time.Now().Add(-p.evictAge)
	p.mu.Lock()
	var old *preConn
	for pc := range p.pending {
		if pc.born.Before(cutoff) && (old == nil || pc.born.Before(old.born)) {
			old = pc
		}
	}
	p.mu.Unlock()
	if old == nil {
		return false
	}
	p.evicted.Add(1)
	_ = old.Close()
	return true
}

// count is the number of pre-auth connections now (tests).
func (p *preAuth) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.pending)
}

// connState is the http.Server hook: any state after StateNew ends pre-auth.
func (p *preAuth) connState(c net.Conn, st http.ConnState) {
	if st == http.StateNew {
		return
	}
	for i := 0; i < 4 && c != nil; i++ {
		if pc, ok := c.(*preConn); ok {
			p.leave(pc, true)
			return
		}
		nc, ok := c.(interface{ NetConn() net.Conn })
		if !ok {
			return
		}
		c = nc.NetConn()
	}
}

// preConn is a connection that may still be pre-auth. While it is, no read
// deadline can be set past born+window, so TLS and the first headers share one
// window however net/http sets its timeouts.
type preConn struct {
	net.Conn
	p         *preAuth
	source    string // "" when exempt
	born      time.Time
	isPending atomic.Bool
	once      sync.Once
	mu        sync.Mutex // orders SetReadDeadline and leave
	wanted    time.Time  // the read deadline last asked for
}

func (c *preConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.wanted = t
	if c.isPending.Load() {
		if end := c.born.Add(time.Duration(c.p.window.Load())); t.IsZero() || t.After(end) {
			t = end
		}
	}
	return c.Conn.SetReadDeadline(t)
}

func (c *preConn) SetDeadline(t time.Time) error {
	if err := c.Conn.SetWriteDeadline(t); err != nil {
		return err
	}
	return c.SetReadDeadline(t)
}

func (c *preConn) Close() error {
	c.once.Do(func() { c.p.leave(c, false) })
	return c.Conn.Close()
}

// preAuthListener registers every accepted connection with the tracker.
type preAuthListener struct {
	net.Listener
	p *preAuth
}

func (l preAuthListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if pc := l.p.wrap(c); pc != nil {
			return pc, nil
		}
	}
}
