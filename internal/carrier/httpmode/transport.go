package httpmode

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"hstun/internal/carrier"
	"hstun/internal/carrier/h2"
)

// HTTP/2 for the http and chunk carriers (http2 = auto).
//
// Every connection is dialed with Chrome's fetch hello (ALPN h2, http/1.1 with
// ALPS). If the server chooses h2, requests go over hstun's small HTTP/2 client
// (package h2, Chrome's SETTINGS and header order); if it chooses http/1.1 (an
// older exit, a front without HTTP/2), the connection is handed to the plain
// HTTP/1.1 transport, which then serves the session as before.
//
// The http carrier keeps one connection, as a browser does for one site. The
// chunk carrier keeps the per-connection byte budget that the path enforces: a
// path that cuts a TCP connection after some tens of KB counts all streams on
// it, so a connection takes a new request only while what it has carried plus
// what its requests in flight may still carry stays under the budget; then the
// next request opens a new connection, the rule HTTP/1.1 chunk mode follows with
// one request per connection. Uploads and polls use separate connections, so a
// cut of one direction is seen only by the requests of that direction (the
// adaptive sizes shrink the direction that was cut).
type h2Transport struct {
	o          carrier.Options
	d          net.Dialer
	tlsTimeout time.Duration
	h1         *http.Transport // the fallback; its dials come through dialH1
	chunk      bool
	// budget gives the chunk sizes in use (curUp, curDown); nil before the session exists.
	budget atomic.Pointer[func() (up, down int)]
	defUp  int
	defDn  int

	h1only atomic.Bool    // the server chose http/1.1
	spare  chan spareConn // a connection that negotiated http/1.1, for the fallback transport

	mu      sync.Mutex
	pools   [2][]*pconn // [0]: everything, or uploads in chunk mode; [1]: polls in chunk mode
	dialing [2]chan struct{}
	closed  bool
}

type spareConn struct {
	c  net.Conn
	at time.Time
}

type pconn struct {
	c              *h2.Conn
	resUp, resDown int64 // reserved by the requests in flight (chunk mode)
	uses           int
}

const (
	// Allowances on top of the chunk sizes for what is not payload: headers,
	// HTTP/2 framing, control frames. HTTP/1.1 chunk mode spends about as much
	// on its request and response headers.
	budgetUpExtra   = 1024
	budgetDownExtra = 2048
	reqHeaderCost   = 512 // reserved per request for its HEADERS (HPACK keeps later ones smaller)
	respCost        = 512 // reserved per answer that carries no payload
	// chunkSuspect: an upload connection whose oldest request has had no answer for
	// this long takes no new request (the path may be swallowing it; hedged copies of
	// a chunk must go elsewhere).
	chunkSuspect = 800 * time.Millisecond
	// chunkIdleReuse: a chunk-mode connection idle for longer is not reused (a path
	// may drop idle connections silently, and a request on such a one looks like a cut).
	chunkIdleReuse = 5 * time.Second
	idleClose      = 90 * time.Second
)

var errUseH1 = errors.New("httpmode: the server chose http/1.1")

func newH2Transport(o carrier.Options, d net.Dialer, tlsTimeout time.Duration, h1 *http.Transport, chunk bool, up, down int) *h2Transport {
	t := &h2Transport{o: o, d: d, tlsTimeout: tlsTimeout, h1: h1, chunk: chunk, defUp: up, defDn: down, spare: make(chan spareConn, 1)}
	h1.DialTLSContext = t.dialH1
	return t
}

func (t *h2Transport) setBudget(f func() (up, down int)) { t.budget.Store(&f) }

func (t *h2Transport) budgets() (up, down int64) {
	u, d := t.defUp, t.defDn
	if f := t.budget.Load(); f != nil {
		u, d = (*f)()
	}
	return int64(u + budgetUpExtra), int64(d + budgetDownExtra)
}

// dialH1 dials for the HTTP/1.1 transport: the connection the h2 side dialed
// first if the server chose http/1.1 there, else a new one with the same hello.
func (t *h2Transport) dialH1(ctx context.Context, network, addr string) (net.Conn, error) {
	select {
	case s := <-t.spare:
		if time.Since(s.at) < 10*time.Second {
			return s.c, nil
		}
		_ = s.c.Close()
	default:
	}
	c, err := t.o.DialTLSFetch(ctx, network, addr, t.d, t.tlsTimeout)
	if err != nil {
		return nil, err
	}
	if carrier.ALPN(c) == "h2" {
		// The front changed its mind (another CDN edge): use h2 from the next request on.
		_ = c.Close()
		t.h1only.Store(false)
		return nil, errors.New("httpmode: the server now speaks h2")
	}
	return c, nil
}

// need is what a request may carry on its connection, per direction (chunk mode).
func (t *h2Transport) need(req *http.Request, cls int) (up, down int64) {
	if !t.chunk {
		return 0, 0
	}
	up = reqHeaderCost + max(req.ContentLength, 0)
	down = respCost
	if cls == 1 {
		_, bd := t.budgets()
		down = bd - budgetDownExtra + respCost
	}
	return up, down
}

func (t *h2Transport) class(req *http.Request) int {
	if t.chunk && strings.HasSuffix(req.URL.Path, pathDown) {
		return 1
	}
	return 0
}

func (t *h2Transport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.h1only.Load() {
		return t.h1.RoundTrip(req)
	}
	cls := t.class(req)
	up, down := t.need(req, cls)
	for attempt := 0; ; attempt++ {
		pc, reused, err := t.get(req.Context(), cls, up, down)
		if errors.Is(err, errUseH1) {
			return t.h1.RoundTrip(req)
		}
		if err != nil {
			return nil, err
		}
		if tr := httptrace.ContextClientTrace(req.Context()); tr != nil && tr.GotConn != nil {
			tr.GotConn(httptrace.GotConnInfo{Reused: reused})
		}
		resp, err := pc.c.RoundTrip(req)
		if err != nil {
			t.release(pc, up, down)
			if !errors.Is(err, h2.ErrRetry) {
				// As HTTP/1.1 drops the connection of a failed request: no new streams on this
				// one (it may be dead or cut); the streams in flight finish.
				pc.c.Shutdown()
			}
			if errors.Is(err, h2.ErrRetry) && attempt < 2 && req.Context().Err() == nil {
				// The stream never started (the connection was going away): another connection.
				if req, err = rewind(req); err == nil {
					continue
				}
			}
			return nil, err
		}
		resp.Body = &releaseBody{ReadCloser: resp.Body, done: func(ok bool) {
			t.release(pc, up, down)
			if !ok {
				pc.c.Shutdown() // the answer broke off or was abandoned
			}
		}}
		return resp, nil
	}
}

func rewind(req *http.Request) (*http.Request, error) {
	if req.Body == nil || req.Body == http.NoBody {
		return req, nil
	}
	if req.GetBody == nil {
		return nil, errors.New("httpmode: request body cannot be resent")
	}
	b, err := req.GetBody()
	if err != nil {
		return nil, err
	}
	r := req.Clone(req.Context())
	r.Body = b
	return r, nil
}

// releaseBody gives the reservation back when the answer is read or closed;
// done learns whether the answer completed.
type releaseBody struct {
	io.ReadCloser
	once sync.Once
	done func(ok bool)
}

func (b *releaseBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil {
		b.once.Do(func() { b.done(err == io.EOF) })
	}
	return n, err
}

func (b *releaseBody) Close() error {
	err := b.ReadCloser.Close()
	b.once.Do(func() { b.done(false) })
	return err
}

func (t *h2Transport) release(pc *pconn, up, down int64) {
	t.mu.Lock()
	pc.resUp -= up
	pc.resDown -= down
	t.mu.Unlock()
}

// fits reports whether a request with these needs may go on pc. Called with mu held.
func (t *h2Transport) fits(pc *pconn, up, down int64) bool {
	if !t.chunk {
		return true
	}
	bu, bd := t.budgets()
	return pc.c.Wrote()+pc.resUp+up <= bu && pc.c.Read()+pc.resDown+down <= bd
}

// get finds a connection for a request, or dials one.
func (t *h2Transport) get(ctx context.Context, cls int, up, down int64) (*pconn, bool, error) {
	for {
		t.mu.Lock()
		if t.closed {
			t.mu.Unlock()
			return nil, false, errors.New("httpmode: transport closed")
		}
		if pc := t.pick(cls, up, down); pc != nil {
			pc.resUp += up
			pc.resDown += down
			pc.uses++
			reused := pc.uses > 1
			t.mu.Unlock()
			return pc, reused, nil
		}
		// The http carrier waits for a dial in progress (one connection, as a browser);
		// the chunk carrier dials in parallel.
		if w := t.dialing[cls]; w != nil && !t.chunk {
			t.mu.Unlock()
			select {
			case <-w:
				continue
			case <-ctx.Done():
				return nil, false, ctx.Err()
			}
		}
		w := make(chan struct{})
		if !t.chunk {
			t.dialing[cls] = w
		}
		t.mu.Unlock()
		pc, err := t.dial(ctx, cls, up, down)
		if !t.chunk {
			t.mu.Lock()
			t.dialing[cls] = nil
			t.mu.Unlock()
		}
		close(w)
		if err != nil {
			return nil, false, err
		}
		return pc, false, nil
	}
}

// pick returns a usable connection of the class that fits the request, and
// drops connections that are closed, stale or spent. Called with mu held.
func (t *h2Transport) pick(cls int, up, down int64) *pconn {
	keep := t.pools[cls][:0]
	var found *pconn
	for _, pc := range t.pools[cls] {
		select {
		case <-pc.c.Done():
			continue
		default:
		}
		idle := pc.c.IdleFor()
		if (t.chunk && idle > chunkIdleReuse) || idle > idleClose || !pc.c.Usable() {
			pc.c.Shutdown()
			continue
		}
		if found == nil && !pc.c.Full() && t.fits(pc, up, down) && !(t.chunk && cls == 0 && pc.c.Waiting() > chunkSuspect) {
			found = pc
		} else if t.chunk && pc.resUp == 0 && pc.resDown == 0 && !t.fits(pc, up, down) {
			// spent: nothing in flight will give budget back
			pc.c.Shutdown()
			continue
		}
		keep = append(keep, pc)
	}
	clear(t.pools[cls][len(keep):])
	t.pools[cls] = keep
	return found
}

func (t *h2Transport) dial(ctx context.Context, cls int, up, down int64) (*pconn, error) {
	addr := t.o.Server
	if _, _, err := net.SplitHostPort(addr); err != nil {
		addr = net.JoinHostPort(addr, "443")
	}
	c, err := t.o.DialTLSFetch(ctx, "tcp", addr, t.d, t.tlsTimeout)
	if err != nil {
		return nil, err
	}
	if p := carrier.ALPN(c); p != "h2" {
		t.h1only.Store(true)
		select {
		case t.spare <- spareConn{c: c, at: time.Now()}:
		default:
			_ = c.Close()
		}
		return nil, errUseH1
	}
	hc, err := h2.NewConn(c)
	if err != nil {
		_ = c.Close()
		return nil, fmt.Errorf("h2: %w", err)
	}
	pc := &pconn{c: hc, resUp: up, resDown: down, uses: 1}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		hc.Close()
		return nil, errors.New("httpmode: transport closed")
	}
	t.pools[cls] = append(t.pools[cls], pc)
	return pc, nil
}

// CloseIdleConnections closes the idle HTTP/2 connections and lets the busy
// ones finish; the HTTP/1.1 side closes its idle ones.
func (t *h2Transport) CloseIdleConnections() {
	t.mu.Lock()
	for cls := range t.pools {
		for _, pc := range t.pools[cls] {
			pc.c.Shutdown()
		}
		t.pools[cls] = nil
	}
	t.mu.Unlock()
	select {
	case s := <-t.spare:
		_ = s.c.Close()
	default:
	}
	t.h1.CloseIdleConnections()
}

// conns is the number of open HTTP/2 connections (for tests).
func (t *h2Transport) conns() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.pools[0]) + len(t.pools[1])
}
