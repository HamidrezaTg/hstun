package carrier

import (
	"context"
	"errors"
	"net"
	"sync"
	"time"

	"hstun/internal/netx"
)

// Edges is the list of addresses the client may dial instead of the server
// name (`connect`, for example several Cloudflare edge IPs). Every dial reports
// its result: the handshake time (dial plus TLS) of each address is averaged and
// its connection failures are counted. The client stays on one address and moves
// to the best other one after repeated connection failures; probes of the others
// in the background (Probed) let it move to a clearly faster one too.
type Edges struct {
	mu       sync.Mutex
	list     []*edge
	cur      int
	switches int64
	now      func() time.Time
}

type edge struct {
	addr     string
	ewma     time.Duration // smoothed handshake time; 0 = never succeeded
	failRate float64       // smoothed share of failed dials, 0..1
	consec   int           // failures since the last success
	ok, fail int64
	lastOK   time.Time
	// what the live tunnel moved through this address: bytes received and sent, the seconds in which anything moved
	// (a rate is bytes over those, so idle time does not make a fast address look slow), and when it last moved something
	rx, tx   int64
	activeS  int64
	bucket   int64
	lastMove time.Time
}

// Failover rules. A lossy path fails a few percent of dials, so one bad dial
// is not enough: the current address must fail edgeSwitchAfter times in a row
// with no successful dial for edgeQuiet (the chunk carrier dials several times a
// second, so a working address never goes that long without one).
const (
	edgeSwitchAfter = 3
	edgeQuiet       = 10 * time.Second
	edgeDecay       = 0.1  // weight of one result in failRate and ewma
	edgeBetter      = 0.75 // a probed address must be this much faster to take over a working one
)

// NewEdges returns nil for an empty list (dial the server name).
func NewEdges(addrs []string) *Edges {
	if len(addrs) == 0 {
		return nil
	}
	e := &Edges{now: time.Now}
	for _, a := range addrs {
		e.list = append(e.list, &edge{addr: a})
	}
	return e
}

// Pick is the address to dial now.
func (e *Edges) Pick() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.list[e.cur].addr
}

// Len is the number of addresses.
func (e *Edges) Len() int { return len(e.list) }

// Others lists the addresses other than the current one (for background probes).
func (e *Edges) Others() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []string
	for i, x := range e.list {
		if i != e.cur {
			out = append(out, x.addr)
		}
	}
	return out
}

func (e *Edges) find(addr string) *edge {
	for _, x := range e.list {
		if x.addr == addr {
			return x
		}
	}
	return nil
}

// score: lower is better. Unknown addresses rank behind known working ones and
// ahead of failing ones.
func (e *Edges) score(x *edge) float64 {
	base := float64(x.ewma)
	if x.ewma == 0 {
		base = float64(2 * time.Second)
	}
	return base * (1 + 4*x.failRate)
}

func (e *Edges) best(except int) int {
	b := -1
	for i, x := range e.list {
		if i == except {
			continue
		}
		if b < 0 || e.score(x) < e.score(e.list[b]) {
			b = i
		}
	}
	return b
}

// Report records one dial to addr: d is the dial plus TLS time when err is nil.
func (e *Edges) Report(addr string, d time.Duration, err error) {
	if e == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	x := e.find(addr)
	if x == nil {
		return
	}
	if err == nil {
		x.ok++
		x.consec = 0
		x.lastOK = e.now()
		x.failRate *= 1 - edgeDecay
		// a plain mean over the first samples (probes are rare), then smoothed
		a := max(edgeDecay, 1/float64(x.ok))
		x.ewma = time.Duration(float64(x.ewma)*(1-a) + float64(d)*a)
		return
	}
	x.fail++
	x.consec++
	x.failRate = x.failRate*(1-edgeDecay) + edgeDecay
	if len(e.list) > 1 && x == e.list[e.cur] && x.consec >= edgeSwitchAfter && e.now().Sub(x.lastOK) >= edgeQuiet {
		e.cur = e.best(e.cur)
		e.switches++
	}
}

// Probed records a background probe of an address that is not in use, and
// moves to it when it is clearly faster than the current one and the current one
// is not doing better.
func (e *Edges) Probed(addr string, d time.Duration, err error) {
	if e == nil {
		return
	}
	e.Report(addr, d, err)
	e.mu.Lock()
	defer e.mu.Unlock()
	b := e.best(e.cur)
	if b < 0 {
		return
	}
	cur, cand := e.list[e.cur], e.list[b]
	if cand.ewma > 0 && cand.consec == 0 && (cur.ewma == 0 || e.score(cand) < edgeBetter*e.score(cur)) {
		e.cur = b
		e.switches++
	}
}

// Moved records bytes the tunnel received (rx) and sent (tx) through addr (the address as dialled, "ip:port").
func (e *Edges) Moved(addr string, rx, tx int) {
	if e == nil || rx+tx <= 0 {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	x := e.find(addr)
	if x == nil {
		return
	}
	now := e.now()
	x.rx += int64(rx)
	x.tx += int64(tx)
	if b := now.Unix(); b != x.bucket {
		x.bucket = b
		x.activeS++
	}
	x.lastMove = now
}

// countConn reports the bytes that cross a TCP connection to Edges.Moved.
type countConn struct {
	net.Conn
	e    *Edges
	addr string
}

func (c *countConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	c.e.Moved(c.addr, n, 0)
	return n, err
}

func (c *countConn) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	c.e.Moved(c.addr, 0, n)
	return n, err
}

// EdgeStat is what /stats shows for one address.
type EdgeStat struct {
	Addr     string  `json:"addr"`
	InUse    bool    `json:"in_use"`
	Score    float64 `json:"score_ms"`     // smoothed handshake time weighted by failures, lower is better
	Handshk  float64 `json:"handshake_ms"` // smoothed dial plus TLS time
	FailRate float64 `json:"fail_rate"`
	OK       int64   `json:"ok"`
	Fail     int64   `json:"fail"`
	// the live traffic through the address: bytes received and sent, seconds in which something moved, and the unix time of the last
	BytesRx int64 `json:"bytes_rx"`
	BytesTx int64 `json:"bytes_tx"`
	ActiveS int64 `json:"active_s"`
	LastAt  int64 `json:"last_at"`
}

// Stats lists every address; Switches counts the moves between them.
func (e *Edges) Stats() (list []EdgeStat, switches int64) {
	if e == nil {
		return nil, 0
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for i, x := range e.list {
		list = append(list, EdgeStat{
			Addr: x.addr, InUse: i == e.cur, Score: float64(time.Duration(e.score(x)).Microseconds()) / 1000,
			Handshk: float64(x.ewma.Microseconds()) / 1000, FailRate: x.failRate, OK: x.ok, Fail: x.fail,
			BytesRx: x.rx, BytesTx: x.tx, ActiveS: x.activeS,
		})
		if !x.lastMove.IsZero() {
			list[len(list)-1].LastAt = x.lastMove.Unix()
		}
	}
	return list, e.switches
}

// DialTLS dials the server (or the current `connect` address) and runs the TLS
// handshake. Every carrier dials through it, so the address list sees every
// result. A dial abandoned by its caller (context cancelled, not timed out)
// does not count against the address.
func (o Options) DialTLS(ctx context.Context, network, addr string, d net.Dialer, tlsTimeout time.Duration) (net.Conn, error) {
	return o.dialTLS(ctx, network, addr, d, tlsTimeout, nil, false)
}

// DialTLSWrap is DialTLS with wrap (if not nil) put around the TCP connection
// under TLS, so it sees the bytes as the path does (the chunk carrier counts them
// for its per-connection budget).
func (o Options) DialTLSWrap(ctx context.Context, network, addr string, d net.Dialer, tlsTimeout time.Duration, wrap func(net.Conn) net.Conn) (net.Conn, error) {
	return o.dialTLS(ctx, network, addr, d, tlsTimeout, wrap, false)
}

// DialTLSFetch is DialTLSWrap with the fetch hello (HandshakeFetch): it offers h2
// for the profiles that have one; ALPN tells what the server chose.
func (o Options) DialTLSFetch(ctx context.Context, network, addr string, d net.Dialer, tlsTimeout time.Duration, wrap func(net.Conn) net.Conn) (net.Conn, error) {
	return o.dialTLS(ctx, network, addr, d, tlsTimeout, wrap, true)
}

func (o Options) dialTLS(ctx context.Context, network, addr string, d net.Dialer, tlsTimeout time.Duration, wrap func(net.Conn) net.Conn, fetch bool) (net.Conn, error) {
	c, err := o.dialTLSOnce(ctx, network, addr, d, tlsTimeout, wrap, fetch)
	if err != nil && o.ECH != nil {
		// The keys are out of date: the server sent the current ones with its refusal. Take
		// them and dial once more (a new connection; the refused one is gone).
		if list := retryList(err); len(list) > 0 {
			o.ECH.set(list)
			return o.dialTLSOnce(ctx, network, addr, d, tlsTimeout, wrap, fetch)
		}
	}
	return c, err
}

func (o Options) dialTLSOnce(ctx context.Context, network, addr string, d net.Dialer, tlsTimeout time.Duration, wrap func(net.Conn) net.Conn, fetch bool) (net.Conn, error) {
	target := addr
	if o.Edges != nil {
		target = o.Edges.Pick()
	}
	t0 := time.Now()
	report := func(err error) {
		if err != nil && errors.Is(ctx.Err(), context.Canceled) {
			return
		}
		o.Edges.Report(target, time.Since(t0), err)
	}
	c, err := d.DialContext(ctx, network, target)
	if err != nil {
		report(err)
		return nil, err
	}
	netx.Tune(c)
	if o.Edges != nil {
		c = &countConn{Conn: c, e: o.Edges, addr: target}
	}
	if wrap != nil {
		c = wrap(c)
	}
	if o.SetupHold > 0 && (o.Fragment == "" || o.Fragment == "off") {
		c = netx.SetupCoalesce(c, o.SetupHold, netx.SetupWrites)
	}
	hctx, cancel := context.WithTimeout(ctx, tlsTimeout)
	defer cancel()
	tc, err := o.handshake(hctx, c, fetch && FetchHello(o.Fingerprint))
	if err != nil {
		_ = c.Close()
		if len(retryList(err)) == 0 { // a refusal that brings new ECH keys is not the edge's fault
			report(err)
		}
		return nil, err
	}
	report(nil)
	return tc, nil
}
