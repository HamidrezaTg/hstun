package httpmode

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptrace"
	"sync"
	"sync/atomic"
	"time"

	"hstun/internal/carrier"
	"hstun/internal/carrier/h2"
)

// Connection reuse in chunk mode ("middle mode", chunk_reuse = on).
//
// A path that cuts every connection after a few tens of KB does not care how many
// requests the connection carried, only how many bytes. So instead of one TCP/TLS
// connection per request, each connection carries requests (HTTP/1.1 keep-alive)
// until its byte budget, counted under TLS in each direction as the path counts
// them (handshake included), would be exceeded by the next request, or until it
// is older than its age limit; then it is closed and a fresh one is dialed. A
// browser does the same: a few connections, each carrying many requests.
//
// The budget sits below the measured cut (16 KB up / 40 KB down against
// 20-32 KB / 48-128 KB) and adapts like the chunk sizes: a request cut on a
// reused connection while requests on fresh connections pass is evidence that the
// budget is too big for the path (budgetEvidence); outages are not.
//
// Each pooled connection is its own http.Transport limited to one connection,
// so the pool, not net/http, chooses which connection a request goes on; the
// request writing and response parsing stay net/http's. With http2 = auto the
// pool dials with Chrome's fetch hello, and a connection on which the server
// chose h2 carries its requests over hstun's HTTP/2 client instead (one request
// at a time, like the HTTP/1.1 ones): the budget, its counting under TLS and the
// budget evidence are the same for both protocols.

const (
	// DefaultBudgetUp and DefaultBudgetDown are the per-connection budgets.
	DefaultBudgetUp   = 16 << 10
	DefaultBudgetDown = 40 << 10
	// reuseMaxAge bounds a pooled connection's idle time (its age limit is picked
	// per connection from connPool.ages, 15-20 s by default).
	reuseMaxAge = 20 * time.Second

	// Defaults of the randomised connection pattern (xmux-like): every connection
	// picks its own request count and lifetime, a kept connection waits a short
	// random gap before its next request, and new connections are rate-limited
	// client-wide (carrier.ConnLimiter). Browsers do not open connections at a
	// fixed size and cadence either.
	DefaultConnReqMin, DefaultConnReqMax = 8, 32
	DefaultConnAgeMin, DefaultConnAgeMax = 15 * time.Second, 20 * time.Second
	DefaultReuseGapMax                   = 30 * time.Millisecond

	// Bytes a request costs on the wire beyond its body: request line, headers and
	// cookies (about 0.7-1 KB with the browser headers), TLS record overhead.
	reqOverhead = 1536
	// The same for a response: status line and headers, the 12-byte frame headers,
	// TLS record overhead.
	respOverhead = 1024
)

// The filter on Iranian paths counts the client's data packets per flow and cuts the flow
// at 20-35 (DPI report 2026-12). The byte budget does not see that: small requests spend the
// packets long before they spend 16 KB. A connection therefore also retires after this many
// client writes (the TLS handshake counts three or four), picked per connection so that
// the cut is not a constant.
const (
	reuseWritesMin = 12
	reuseWritesMax = 20
)

type ctxKey struct{}

// pconn is one pooled connection: a transport that holds at most one TCP/TLS
// connection, and the bytes that connection has carried.
type pconn struct {
	tr       *http.Transport
	up, down atomic.Int64 // bytes on the wire since the connection was dialed
	born     atomic.Int64 // unix nanoseconds of the dial
	life     time.Duration
	maxReqs  int          // requests this connection may carry (picked at random)
	reqs     atomic.Int64 // requests sent on it so far
	maxWrite int64        // client writes (one TLS record, at least one packet each) it may make (picked at random)
	writes   atomic.Int64 // writes made on it so far, the handshake included
	scale    float64      // this connection's share of the budget (0.85..1)
	dialed   atomic.Bool
	paid     atomic.Bool     // the new-connection token was taken in acquire (the dial does not wait again)
	before   [2]atomic.Int64 // up and down when the current request started

	// HTTP/2 (http2 = auto): h2c is set when the server chose h2 on this
	// connection; spare is a connection the pool dialed on which it chose
	// http/1.1, handed to tr on its dial.
	h2c   atomic.Pointer[h2.Conn]
	spare atomic.Pointer[net.Conn]
	uses  atomic.Int64
}

// carried is what the connection had carried in direction d before its current request.
func (p *pconn) carried(d carrier.Dir) int {
	if p == nil {
		return 0
	}
	return int(p.before[d].Load())
}

func (p *pconn) age() time.Duration { return time.Since(time.Unix(0, p.born.Load())) }

// remaining returns the bytes left in each direction (budget minus what was
// carried); a connection not dialed yet has the whole budget less a handshake.
func (p *pconn) remaining(bu, bd int) (up, down int) {
	return int(float64(bu)*p.scale) - int(p.up.Load()), int(float64(bd)*p.scale) - int(p.down.Load())
}

type countConn struct {
	net.Conn
	p *pconn
}

func (c countConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	c.p.down.Add(int64(n))
	return n, err
}

func (c countConn) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	c.p.up.Add(int64(n))
	c.p.writes.Add(1)
	return n, err
}

// connPool is the http.RoundTripper of a chunk session with reuse on.
type connPool struct {
	dial   func(ctx context.Context, network, addr string, wrap func(net.Conn) net.Conn) (net.Conn, error)
	budget func() (up, down int)
	h2     bool   // dial offers h2 (the fetch hello): a connection may come back as HTTP/2
	addr   string // host:port for the dials the pool makes itself (HTTP/2)

	mu     sync.Mutex
	idle   []*pconn
	all    map[*pconn]struct{}
	closed bool

	// Warm connections: dialed ahead (TCP and TLS done, no request yet), so a
	// request that needs a fresh connection does not wait for the handshake.
	// Refilled when a fresh connection is taken while payload is moving at a real
	// rate (busy), dropped unused after warmMaxAge, so an idle session dials
	// nothing extra.
	warmN    int
	warm     []*pconn
	warming  int
	warmStop chan struct{}
	stopCtx  context.Context // ends with close(); waits for a connection token stop here
	stopFn   context.CancelFunc
	freshAt  []time.Time // when fresh connections were taken in the last warmRateWindow
	busy     func() bool // payload is moving (set once the session exists)

	dials atomic.Int64 // connections dialed (tests and stats)

	// Randomised pattern (see the Default* constants).
	reqs   carrier.IntRange
	ages   carrier.DurRange
	gapMax time.Duration
	limit  *carrier.ConnLimiter // client-wide new-connection cap; nil = none
}

func newConnPool(dial func(ctx context.Context, network, addr string, wrap func(net.Conn) net.Conn) (net.Conn, error), budget func() (int, int)) *connPool {
	stopCtx, stopFn := context.WithCancel(context.Background())
	return &connPool{dial: dial, budget: budget, all: map[*pconn]struct{}{}, warmStop: make(chan struct{}), stopCtx: stopCtx, stopFn: stopFn,
		reqs:   carrier.IntRange{Min: DefaultConnReqMin, Max: DefaultConnReqMax},
		ages:   carrier.DurRange{Min: DefaultConnAgeMin, Max: DefaultConnAgeMax},
		gapMax: DefaultReuseGapMax}
}

// warmMaxAge: a warm connection not used by then is closed (well below any idle
// timeout of the path, so a warm connection is never a dead one).
const warmMaxAge = 5 * time.Second

// takeWarm returns a warm connection that is still young, or nil; the caller holds mu.
func (p *connPool) takeWarm() *pconn {
	for len(p.warm) > 0 {
		pc := p.warm[0]
		p.warm = p.warm[1:]
		if pc.age() < warmMaxAge && pc.usable() {
			return pc
		}
		go p.retire(pc)
	}
	return nil
}

// warmRateWindow: while payload is moving, the pool keeps as many warm
// connections as fresh ones were taken in this window, less one, up to warmN. An
// idle session gets none, even when the connections of its polls, dialed
// together during a transfer, reach their age limit together.
const warmRateWindow = time.Second

// setBusy tells the pool how to see that the session is moving payload.
func (p *connPool) setBusy(f func() bool) {
	p.mu.Lock()
	p.busy = f
	p.mu.Unlock()
}

// refill records that a fresh connection was taken and dials warm connections
// in the background up to the target.
func (p *connPool) refill() {
	now := time.Now()
	p.mu.Lock()
	busy := p.busy
	p.mu.Unlock()
	moving := busy != nil && busy()
	p.mu.Lock()
	keep := p.freshAt[:0]
	for _, at := range p.freshAt {
		if now.Sub(at) < warmRateWindow {
			keep = append(keep, at)
		}
	}
	p.freshAt = append(keep, now)
	target := 0
	if moving {
		target = min(p.warmN, len(p.freshAt)-1)
	}
	n := target - len(p.warm) - p.warming
	if p.closed || n <= 0 {
		p.mu.Unlock()
		return
	}
	p.warming += n
	p.mu.Unlock()
	for i := 0; i < n; i++ {
		go p.warmOne()
	}
}

func (p *connPool) warmOne() {
	pc := p.newConn()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	go func() {
		select {
		case <-p.warmStop:
			cancel()
		case <-ctx.Done():
		}
	}()
	c, err := p.dialConn(ctx, pc, "tcp", p.addr)
	cancel()
	if err == nil {
		if carrier.ALPN(c) == "h2" {
			h, herr := h2.NewConn(c)
			if herr != nil {
				_ = c.Close()
				err = herr
			} else {
				pc.h2c.Store(h)
			}
		} else {
			pc.spare.Store(&c)
		}
	}
	p.mu.Lock()
	p.warming--
	if err != nil || p.closed {
		p.mu.Unlock()
		p.retire(pc)
		return
	}
	p.warm = append(p.warm, pc)
	p.mu.Unlock()
	time.AfterFunc(warmMaxAge, func() {
		p.mu.Lock()
		for i, w := range p.warm {
			if w == pc {
				p.warm = append(p.warm[:i], p.warm[i+1:]...)
				p.mu.Unlock()
				p.retire(pc)
				return
			}
		}
		p.mu.Unlock()
	})
}

func (p *connPool) newConn() *pconn {
	pc := &pconn{life: p.ages.Pick(), maxReqs: p.reqs.Pick(), scale: 0.85 + 0.15*rand.Float64(),
		maxWrite: reuseWritesMin + rand.Int64N(reuseWritesMax-reuseWritesMin+1)}
	pc.born.Store(time.Now().UnixNano())
	pc.tr = &http.Transport{
		DialTLSContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if c := pc.spare.Swap(nil); c != nil {
				return *c, nil // dialed by the pool, the server chose http/1.1
			}
			c, err := p.dialConn(ctx, pc, network, addr)
			if err == nil && carrier.ALPN(c) == "h2" {
				_ = c.Close()
				return nil, errors.New("httpmode: the server chose h2 on a redial")
			}
			return c, err
		},
		ForceAttemptHTTP2:   false,
		TLSNextProto:        map[string]func(string, *tls.Conn) http.RoundTripper{},
		DisableCompression:  true,
		MaxConnsPerHost:     1,
		MaxIdleConnsPerHost: 1,
		IdleConnTimeout:     reuseMaxAge,
	}
	p.mu.Lock()
	p.all[pc] = struct{}{}
	p.mu.Unlock()
	return pc
}

// dialConn dials a connection for pc. A transport redials when the server closed
// its idle connection: that is a fresh connection with a fresh budget.
func (p *connPool) dialConn(ctx context.Context, pc *pconn, network, addr string) (net.Conn, error) {
	if !pc.paid.Swap(false) {
		if err := p.limit.Wait(ctx); err != nil {
			return nil, err
		}
	}
	pc.up.Store(0)
	pc.down.Store(0)
	pc.born.Store(time.Now().UnixNano())
	p.dials.Add(1)
	pc.dialed.Store(true)
	return p.dial(ctx, network, addr, func(c net.Conn) net.Conn { return countConn{Conn: c, p: pc} })
}

// acquire returns a connection for a request that needs need bytes in direction
// d (and a small request or answer the other way), and the bytes left in d on it
// after the request's own overhead; -1 means a fresh connection (the first
// request on a connection always goes, whatever its size). fresh skips reuse
// (a retry or hedge after a failure on a reused connection).
func (p *connPool) acquire(d carrier.Dir, need int, fresh bool) (*pconn, int) {
	bu, bd := p.budget()
	p.mu.Lock()
	var best *pconn
	bestRem := -1
	keep := p.idle[:0]
	var drop []*pconn
	for _, pc := range p.idle {
		ru, rd := pc.remaining(bu, bd)
		if pc.age() > pc.life || ru < reqOverhead || rd < respOverhead || !pc.usable() {
			drop = append(drop, pc)
			continue
		}
		keep = append(keep, pc)
		if fresh {
			continue
		}
		rem, other, otherNeed := ru-reqOverhead, rd, respOverhead
		if d == carrier.Down {
			rem, other, otherNeed = rd-respOverhead, ru, reqOverhead
		}
		if rem >= need && other >= otherNeed && rem > bestRem {
			best, bestRem = pc, rem
		}
	}
	p.idle = keep
	if best != nil {
		for i, pc := range p.idle {
			if pc == best {
				p.idle = append(p.idle[:i], p.idle[i+1:]...)
				break
			}
		}
	}
	p.mu.Unlock()
	for _, pc := range drop {
		p.retire(pc)
	}
	if best != nil {
		return best, bestRem
	}
	if p.warmN > 0 {
		p.mu.Lock()
		w := p.takeWarm()
		p.mu.Unlock()
		p.refill()
		if w != nil {
			return w, -1
		}
	}
	// A fresh connection costs a token of the client-wide cap. The wait happens
	// here, before the request's own timers start, so a queue behind the cap is
	// not mistaken for a path that does not answer.
	_ = p.limit.Wait(p.stopCtx)
	pc := p.newConn()
	pc.paid.Store(true)
	return pc, -1
}

// release puts a connection whose response was read completely back into the pool.
func (p *connPool) release(pc *pconn) {
	bu, bd := p.budget()
	ru, rd := pc.remaining(bu, bd)
	p.mu.Lock()
	if !p.closed && pc.age() <= pc.life && ru >= reqOverhead && rd >= respOverhead && pc.usable() {
		p.idle = append(p.idle, pc)
		p.mu.Unlock()
		return
	}
	p.mu.Unlock()
	p.retire(pc)
}

// retire closes a connection for good.
func (p *connPool) retire(pc *pconn) {
	p.mu.Lock()
	delete(p.all, pc)
	p.mu.Unlock()
	pc.tr.CloseIdleConnections()
	if h := pc.h2c.Load(); h != nil {
		h.Close()
	}
	if c := pc.spare.Swap(nil); c != nil {
		_ = (*c).Close()
	}
}

// usable is false for a connection that has carried its random request count, or
// for an HTTP/2 connection that is closed or going away.
func (pc *pconn) usable() bool {
	if pc.maxReqs > 0 && pc.reqs.Load() >= int64(pc.maxReqs) {
		return false
	}
	if pc.maxWrite > 0 && pc.writes.Load() >= pc.maxWrite {
		return false
	}
	h := pc.h2c.Load()
	return h == nil || h.Usable()
}

// close retires every connection; requests still running end on their own.
func (p *connPool) close() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	close(p.warmStop)
	p.stopFn()
	idle := append(p.idle, p.warm...)
	p.idle, p.warm = nil, nil
	p.mu.Unlock()
	for _, pc := range idle {
		p.retire(pc)
	}
}

// withConn makes the request go on pc (see RoundTrip).
func withConn(ctx context.Context, pc *pconn) context.Context {
	return context.WithValue(ctx, ctxKey{}, pc)
}

// RoundTrip sends req on the connection its context names (withConn), or on
// one chosen here for small requests (hello, auth, close).
func (p *connPool) RoundTrip(req *http.Request) (*http.Response, error) {
	pc, _ := req.Context().Value(ctxKey{}).(*pconn)
	if pc != nil {
		// What the connection had carried before this request (budget evidence if it is cut).
		pc.before[carrier.Up].Store(pc.up.Load())
		pc.before[carrier.Down].Store(pc.down.Load())
	}
	if pc == nil {
		pc, _ = p.acquire(carrier.Up, int(max(req.ContentLength, 0)), false)
	}
	if pc.reqs.Add(1) > 1 && p.gapMax > 0 {
		// A kept connection idles a moment before its next request, as a page's
		// requests do, instead of at a fixed cadence.
		t := time.NewTimer(time.Duration(rand.Int64N(int64(p.gapMax) + 1)))
		select {
		case <-t.C:
		case <-req.Context().Done():
			t.Stop()
		}
	}
	resp, err := p.roundTrip(pc, req)
	if err != nil {
		p.retire(pc)
		return nil, err
	}
	resp.Body = &poolBody{rc: resp.Body, p: p, pc: pc, keep: !resp.Close}
	return resp, nil
}

// roundTrip sends req on pc: over HTTP/2 if the server chose h2 on it, else
// through pc's HTTP/1.1 transport. With h2 offered, the pool dials a new
// connection itself to learn the protocol before the first request.
func (p *connPool) roundTrip(pc *pconn, req *http.Request) (*http.Response, error) {
	if p.h2 && pc.h2c.Load() == nil && !pc.dialed.Load() {
		c, err := p.dialConn(req.Context(), pc, "tcp", p.addr)
		if err != nil {
			return nil, err
		}
		if carrier.ALPN(c) == "h2" {
			h, err := h2.NewConn(c)
			if err != nil {
				_ = c.Close()
				return nil, err
			}
			pc.h2c.Store(h)
		} else {
			pc.spare.Store(&c)
		}
	}
	if h := pc.h2c.Load(); h != nil {
		if tr := httptrace.ContextClientTrace(req.Context()); tr != nil && tr.GotConn != nil {
			tr.GotConn(httptrace.GotConnInfo{Reused: pc.uses.Add(1) > 1})
		}
		return h.RoundTrip(req)
	}
	return pc.tr.RoundTrip(req)
}

// poolBody returns the connection to the pool when the response was read to the
// end and closed; anything else retires it.
type poolBody struct {
	rc   io.ReadCloser
	p    *connPool
	pc   *pconn
	keep bool
	eof  bool
	done atomic.Bool
}

func (b *poolBody) Read(x []byte) (int, error) {
	n, err := b.rc.Read(x)
	if errors.Is(err, io.EOF) {
		b.eof = true
	} else if err != nil {
		b.keep = false
	}
	return n, err
}

func (b *poolBody) Close() error {
	if !b.eof {
		// A body not read to the end (most answers here are empty or capped):
		// reading the rest would keep the connection; a little is cheap, a lot is
		// what a stalled connection looks like.
		var one [1]byte
		if n, err := io.ReadFull(io.LimitReader(b.rc, 1), one[:]); n == 0 && (errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)) {
			b.eof = true
		}
	}
	err := b.rc.Close()
	if b.done.CompareAndSwap(false, true) {
		if b.eof && b.keep {
			b.p.release(b.pc)
		} else {
			b.p.retire(b.pc)
		}
	}
	return err
}

// budgetEvidence decides when the per-connection budget is too big: requests cut
// on reused connections (connected, then no answer in time or an answer cut in
// the middle), at least two within budgetWindow, while a request on a fresh
// connection in the same direction passed after the first of them, so the path
// is up and only the reused connections fail.
type budgetEvidence struct {
	mu      sync.Mutex
	first   [2]time.Time
	cuts    [2]int
	freshOK [2]bool
	carried [2]int // the least a cut connection had carried before the cut request
}

const budgetWindow = time.Minute

// cut records a cut on a reused connection that had carried `carried` bytes in
// direction d before the request; it reports whether to shrink and the least
// such count seen (a limit for the new budget).
func (b *budgetEvidence) cut(d carrier.Dir, carried int) (bool, int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.cuts[d] == 0 || time.Since(b.first[d]) > budgetWindow {
		b.first[d], b.cuts[d], b.freshOK[d], b.carried[d] = time.Now(), 0, false, carried
	}
	b.cuts[d]++
	b.carried[d] = min(b.carried[d], carried)
	return b.decide(d)
}

// freshPassed records a request on a fresh connection that passed; it reports
// whether to shrink.
func (b *budgetEvidence) freshPassed(d carrier.Dir) (bool, int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.cuts[d] == 0 {
		return false, 0
	}
	b.freshOK[d] = true
	return b.decide(d)
}

func (b *budgetEvidence) decide(d carrier.Dir) (bool, int) {
	if b.cuts[d] >= 2 && b.freshOK[d] && time.Since(b.first[d]) <= budgetWindow {
		b.cuts[d], b.freshOK[d] = 0, false
		return true, b.carried[d]
	}
	return false, 0
}
