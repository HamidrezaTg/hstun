package httpmode

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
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
// older exit, a front without HTTP/2), the connection goes to the HTTP/1.1
// transport, which then serves the session as before.
//
// Which connection a request goes on:
//   - http carrier: h2Transport keeps one connection for the session, as a
//     browser keeps one per site.
//   - chunk carrier, chunk_reuse = on (the default): the connection pool of
//     reuse.go, one budget system for both protocols: each pooled connection is
//     HTTP/2 or HTTP/1.1, whichever the server chose, carries one request at a
//     time and is reused while its per-connection byte budget (ChunkTuning.Budget,
//     counted under TLS as the path counts) allows.
//   - chunk carrier, chunk_reuse = off: h2Transport with one request per
//     connection (singleUse), as HTTP/1.1 chunk mode without reuse.
type h2Transport struct {
	o          carrier.Options
	d          net.Dialer
	tlsTimeout time.Duration
	h1         *http.Transport // the fallback; its dials come through dialH1
	singleUse  bool            // one request per connection (chunk mode without reuse)

	h1only atomic.Bool    // the server chose http/1.1
	spare  chan spareConn // a connection that negotiated http/1.1, for the fallback transport

	mu      sync.Mutex
	conns   []*hconn
	dialing chan struct{}
	closed  bool
}

type spareConn struct {
	c  net.Conn
	at time.Time
}

type hconn struct {
	c    *h2.Conn
	uses int
}

const idleClose = 90 * time.Second

var errUseH1 = errors.New("httpmode: the server chose http/1.1")

func newH2Transport(o carrier.Options, d net.Dialer, tlsTimeout time.Duration, h1 *http.Transport, singleUse bool) *h2Transport {
	t := &h2Transport{o: o, d: d, tlsTimeout: tlsTimeout, h1: h1, singleUse: singleUse, spare: make(chan spareConn, 1)}
	h1.DialTLSContext = t.dialH1
	return t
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
	c, err := t.o.DialTLSFetch(ctx, network, addr, t.d, t.tlsTimeout, nil)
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

func (t *h2Transport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.h1only.Load() {
		return t.h1.RoundTrip(req)
	}
	for attempt := 0; ; attempt++ {
		hc, reused, err := t.get(req.Context())
		if errors.Is(err, errUseH1) {
			return t.h1.RoundTrip(req)
		}
		if err != nil {
			return nil, err
		}
		if tr := httptrace.ContextClientTrace(req.Context()); tr != nil && tr.GotConn != nil {
			tr.GotConn(httptrace.GotConnInfo{Reused: reused})
		}
		resp, err := hc.c.RoundTrip(req)
		if err != nil {
			if !errors.Is(err, h2.ErrRetry) || t.singleUse {
				// As HTTP/1.1 drops the connection of a failed request: no new streams on
				// this one (it may be dead or cut); the streams in flight finish.
				hc.c.Shutdown()
			}
			if errors.Is(err, h2.ErrRetry) && attempt < 2 && req.Context().Err() == nil {
				// The stream never started (the connection was going away): another connection.
				if req, err = rewind(req); err == nil {
					continue
				}
			}
			return nil, err
		}
		if t.singleUse {
			hc.c.Shutdown() // closes once this answer is read
		}
		resp.Body = &doneBody{ReadCloser: resp.Body, done: func(ok bool) {
			if !ok {
				hc.c.Shutdown() // the answer broke off or was abandoned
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

// doneBody tells done, once, whether the answer was read to its end.
type doneBody struct {
	io.ReadCloser
	once sync.Once
	done func(ok bool)
}

func (b *doneBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil {
		b.once.Do(func() { b.done(err == io.EOF) })
	}
	return n, err
}

func (b *doneBody) Close() error {
	err := b.ReadCloser.Close()
	b.once.Do(func() { b.done(false) })
	return err
}

// get returns the session's connection, or dials one (always, in singleUse mode).
func (t *h2Transport) get(ctx context.Context) (*hconn, bool, error) {
	for {
		t.mu.Lock()
		if t.closed {
			t.mu.Unlock()
			return nil, false, errors.New("httpmode: transport closed")
		}
		if !t.singleUse {
			if hc := t.pick(); hc != nil {
				hc.uses++
				reused := hc.uses > 1
				t.mu.Unlock()
				return hc, reused, nil
			}
			// one connection, as a browser: wait for a dial in progress
			if w := t.dialing; w != nil {
				t.mu.Unlock()
				select {
				case <-w:
					continue
				case <-ctx.Done():
					return nil, false, ctx.Err()
				}
			}
			t.dialing = make(chan struct{})
		}
		t.mu.Unlock()
		hc, err := t.dial(ctx)
		if !t.singleUse {
			t.mu.Lock()
			close(t.dialing)
			t.dialing = nil
			t.mu.Unlock()
		}
		return hc, false, err
	}
}

// pick returns a usable connection and drops closed or stale ones. Called with mu held.
func (t *h2Transport) pick() *hconn {
	keep := t.conns[:0]
	var found *hconn
	for _, hc := range t.conns {
		select {
		case <-hc.c.Done():
			continue
		default:
		}
		if hc.c.IdleFor() > idleClose || !hc.c.Usable() {
			hc.c.Shutdown()
			continue
		}
		if found == nil && !hc.c.Full() {
			found = hc
		}
		keep = append(keep, hc)
	}
	clear(t.conns[len(keep):])
	t.conns = keep
	return found
}

func (t *h2Transport) dial(ctx context.Context) (*hconn, error) {
	c, err := t.o.DialTLSFetch(ctx, "tcp", serverAddr(t.o.Server), t.d, t.tlsTimeout, nil)
	if err != nil {
		return nil, err
	}
	if carrier.ALPN(c) != "h2" {
		t.h1only.Store(true)
		select {
		case t.spare <- spareConn{c: c, at: time.Now()}:
		default:
			_ = c.Close()
		}
		return nil, errUseH1
	}
	h, err := h2.NewConn(c)
	if err != nil {
		_ = c.Close()
		return nil, fmt.Errorf("h2: %w", err)
	}
	hc := &hconn{c: h, uses: 1}
	if t.singleUse {
		return hc, nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		h.Close()
		return nil, errors.New("httpmode: transport closed")
	}
	t.conns = append(t.conns, hc)
	return hc, nil
}

func serverAddr(s string) string {
	if _, _, err := net.SplitHostPort(s); err != nil {
		return net.JoinHostPort(s, "443")
	}
	return s
}

// CloseIdleConnections closes the idle HTTP/2 connections and lets the busy
// ones finish; the HTTP/1.1 side closes its idle ones.
func (t *h2Transport) CloseIdleConnections() {
	t.mu.Lock()
	for _, hc := range t.conns {
		hc.c.Shutdown()
	}
	t.conns = nil
	t.mu.Unlock()
	select {
	case s := <-t.spare:
		_ = s.c.Close()
	default:
	}
	t.h1.CloseIdleConnections()
}
