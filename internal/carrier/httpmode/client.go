package httpmode

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptrace"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"hstun/internal/auth"
	"hstun/internal/carrier"
	"hstun/internal/netx"
	"hstun/internal/proto"
)

const (
	upWorkers   = 3
	downPollers = 2
	failAfter   = 60 * time.Second
	// chunkFailAfter: in chunk mode a request that cannot pass for this long is stuck on a
	// chunk the path will not carry; the session ends and the next one asks for less.
	chunkFailAfter = 12 * time.Second
	// chunkStuckFailures: this many failed polls with no data delivered in between (and no
	// quiet half minute) make a chunk-mode session give up.
	chunkStuckFailures = 5

	// Chunk mode defaults. Measured from Iran to a Cloudflare customer name:
	// about 20 KB upstream and 48 KB downstream per connection get through, more
	// is cut. These keep a safe margin below both.
	DefaultChunkUp   = 12 << 10
	DefaultChunkDown = 32 << 10
	DefaultChunkPar  = 8
	DefaultChunkWarm = 8 // chunk_warm: connections dialed ahead while payload moves

	// A healthy chunk request takes 0.2-0.6 s (measured through Cloudflare), while a
	// connection the path swallows never answers. A swallowed chunk holds up every
	// chunk behind it (delivery is in order), so these are kept short.
	chunkAttempt     = 3 * time.Second  // one request must finish within this in chunk mode
	chunkBodyStall   = 4 * time.Second  // a response body must complete this soon after its headers
	chunkConnect     = 3 * time.Second  // dial and TLS handshake
	chunkPollTimeout = 15 * time.Second // a long-poll the server never answers frees its poller after this (server holds are shorter)
	chunkHedge       = time.Second      // an upstream chunk not answered by now is also sent on a second connection
)

type clientConn struct {
	*sconn
	hc     *http.Client
	base   string
	names  metaNames
	cookie bool // metadata travels in cookies (the server answered the hello in that style)
	sid    []byte
	sidHex string
	sk     []byte
	ctx    context.Context
	cancel context.CancelFunc

	upSeq uint64
	req2  bool          // capReq2 granted by the server: counter-bound tags
	reqN  atomic.Uint64 // the counter of the last request (capReq2)

	chunk   bool // short-connection mode
	upSize  int  // largest upstream body (the ceiling in chunk mode, see curUp)
	downMax int  // downstream payload budget asked of the server (chunk mode; the ceiling, see curDown)
	tuning  *carrier.ChunkTuning
	// failAfter is how long a request may keep failing before the session gives up.
	failAfter time.Duration
	born      time.Time
	attempt   time.Duration // timeout of one upstream request

	ev      evidence
	pool    *connPool                       // chunk_reuse: the connections requests go on (nil: one per request)
	bev     budgetEvidence                  // chunk_reuse: cuts on reused connections
	end     atomic.Pointer[carrier.EndInfo] // why the session ended, once known
	endDone chan struct{}                   // closed when end is final
	stuckAt atomic.Int32                    // 0, or 1+Dir of the direction that got stuck

	rmu       sync.Mutex
	recvNext  uint64
	recvBuf   map[uint64][]byte
	recvBytes int // bytes held in recvBuf
	recvBad   int // downstream frames refused (out of the window, or over recvBufMax)
	lastData  time.Time
	// Downstream payload per second (chunk_warm): bytes in the current and the
	// previous one-second slot.
	rateSlot  int64
	rateBytes [2]int
}

// The downstream reorder buffer. /d responses are not authenticated at this layer
// (the seal above only sees contiguous data), so whoever answers them after TLS (a
// CDN, a front) could otherwise make the client keep any number of far-future
// chunks. A server never has more than its send buffer (txLimit) unacknowledged, so
// a real answer stays well inside both limits; a frame outside them is dropped (the
// server resends what it has not seen acknowledged) and counted, and a session that
// keeps getting such frames ends as stuck.
const (
	downWindow     = 4096                    // chunks past the next expected one that may be held
	recvBufMax     = 2*txLimit + 4*downChunk // bytes held out of order
	recvViolations = 32                      // refused frames before the session gives up
)

// Dial runs the handshake over /o and /a and returns an authenticated
// byte-stream conn backed by upload workers and download pollers.
func Dial(ctx context.Context, o carrier.Options, key []byte, name string) (net.Conn, []byte, error) {
	d := o.NetDialer(10*time.Second, netx.KeepAlive)
	nUp, nDown, upSize, downMax, attempt := upWorkers, downPollers, upChunk, 0, 30*time.Second
	fail := failAfter
	tlsTimeout := 10 * time.Second
	if o.Chunk {
		par := orDefault(o.ChunkPar, DefaultChunkPar)
		nUp, nDown = par, par
		upSize = min(orDefault(o.ChunkUp, DefaultChunkUp), upChunk)
		downMax = min(orDefault(o.ChunkDown, DefaultChunkDown), downChunk)
		attempt = chunkAttempt
		fail = chunkFailAfter
		d.Timeout, tlsTimeout = chunkConnect, chunkConnect
	}
	tr := &http.Transport{
		// The TLS handshake is ours so the ClientHello can look like a browser's.
		DialTLSContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return o.DialTLS(ctx, network, addr, d, tlsTimeout)
		},
		DisableKeepAlives:   o.Chunk, // one connection per request
		ForceAttemptHTTP2:   false,
		TLSNextProto:        map[string]func(string, *tls.Conn) http.RoundTripper{},
		DisableCompression:  true,
		MaxIdleConnsPerHost: nUp + nDown + 2,
		MaxConnsPerHost:     nUp + nDown + 2,
		IdleConnTimeout:     90 * time.Second,
	}
	hc := &http.Client{Transport: carrier.WithBrowserHeaders(tr, o)}
	var pool *connPool
	var ht *h2Transport
	switch {
	case o.Chunk && !o.ChunkNoReuse:
		// chunk_reuse: the pool picks the connection of every request (reuse.go); with
		// http2 = auto its connections are HTTP/2 or HTTP/1.1, under one budget.
		budget := func() (int, int) { return DefaultBudgetUp, DefaultBudgetDown }
		if o.Tuning != nil {
			o.Tuning.SetBudget(DefaultBudgetUp, DefaultBudgetDown)
			budget = o.Tuning.Budget
		}
		dial := o.DialTLSWrap
		if o.UseHTTP2() {
			dial = o.DialTLSFetch
		}
		pool = newConnPool(func(ctx context.Context, network, addr string, wrap func(net.Conn) net.Conn) (net.Conn, error) {
			return dial(ctx, network, addr, d, tlsTimeout, wrap)
		}, budget)
		pool.h2, pool.addr = o.UseHTTP2(), serverAddr(o.Server)
		pool.limit = o.NewConns
		if o.ChunkConnRequests.Max > 0 {
			pool.reqs = o.ChunkConnRequests
		}
		if o.ChunkConnAge.Max > 0 {
			pool.ages = o.ChunkConnAge
		}
		if o.ChunkReuseGap != 0 {
			pool.gapMax = max(o.ChunkReuseGap, 0)
		}
		pool.warmN = orDefault(o.ChunkWarm, DefaultChunkWarm)
		if o.ChunkWarm < 0 {
			pool.warmN = 0
		}
		hc = &http.Client{Transport: carrier.WithBrowserHeaders(pool, o)}
	case o.UseHTTP2():
		// Chrome's fetch hello, HTTP/2 if the server chooses it, else HTTP/1.1 on tr
		// (transport.go); one connection per request in chunk mode without reuse.
		ht = newH2Transport(o, d, tlsTimeout, tr, o.Chunk)
		hc = &http.Client{Transport: carrier.WithBrowserHeaders(ht, o)}
	}
	closeIdle := func() {
		tr.CloseIdleConnections()
		if pool != nil {
			pool.close()
		}
		if ht != nil {
			ht.CloseIdleConnections()
		}
	}
	base := "https://" + o.Server + o.HTTPPath

	st, hello, err := proto.NewClientState(key, proto.ClientConfig{Carrier: proto.CarrierHTTP, Name: name, Version: o.Hello.Version, HelloKey: o.Hello.Key, Now: o.Hello.Now})
	if err != nil {
		return nil, nil, err
	}
	names := namesFor(o.HTTPPath)
	helloHdr := http.Header{"Cookie": {names.helloCookie()}}
	if o.NoCookies {
		helloHdr = nil
	}
	cid, chal, err := post(ctx, hc, base+pathHello, hello, helloHdr)
	if err != nil {
		closeIdle()
		var se *StatusError
		if errors.As(err, &se) {
			o.Hello.ObserveDate(se.Header)
			if se.Code == http.StatusNotFound { // the answer to a hello the exit will not take: a 0.9.x exit to a v3 hello, among others
				err = &proto.NoAnswerError{Err: err}
			}
		}
		return nil, nil, fmt.Errorf("hello: %w", err)
	}
	cidVal, useCookie := names.responseID(cid)
	proof, err := st.Challenge(chal)
	if err != nil {
		return nil, nil, err
	}
	// Ask for capReq2 (an exit before 0.9.1 ignores it and answers as before).
	authHdr := http.Header{hdrCid: {cidVal}, hdrN: {strconv.Itoa(capReq2)}}
	if useCookie {
		authHdr = http.Header{"Cookie": {names.id + "=" + cidVal + "; " + names.st + "=0.0.0." + strconv.Itoa(capReq2)}}
	}
	_, resp, err := post(ctx, hc, base+pathAuth, proof, authHdr)
	if err != nil {
		closeIdle()
		return nil, nil, fmt.Errorf("auth: %w", err)
	}
	if len(resp) != 32+16 && len(resp) != 32+16+1+capsTagLen {
		closeIdle()
		return nil, nil, errors.New("bad accept response")
	}
	res, err := st.Accept(resp[:32])
	if err != nil {
		closeIdle()
		return nil, nil, err
	}
	sid := append([]byte(nil), resp[32:48]...)
	req2 := false
	if len(resp) > 48 {
		caps := resp[48]
		if !auth.Equal(resp[49:], capsTag(res.SessionKey, sid, caps)) {
			closeIdle()
			return nil, nil, errors.New("bad accept response (capabilities)")
		}
		req2 = caps&capReq2 != 0
	}

	cctx, cancel := context.WithCancel(context.Background())
	c := &clientConn{
		hc: hc, base: base, names: names, cookie: useCookie, sid: sid, sidHex: hex.EncodeToString(sid), sk: res.SessionKey,
		ctx: cctx, cancel: cancel, recvNext: 1, recvBuf: map[uint64][]byte{}, lastData: time.Now(),
		chunk: o.Chunk, upSize: upSize, downMax: downMax, attempt: attempt, born: time.Now(), failAfter: fail,
		endDone: make(chan struct{}), pool: pool, req2: req2,
	}
	if pool != nil {
		pool.setBusy(c.moving)
	}
	if o.Chunk {
		c.tuning = o.Tuning
	}
	c.sconn = newSconn("hstun-http-client", o.Server, func() {
		cancel()
		go func() {
			// The close request doubles as the small probe after a stuck session: if
			// a tiny request passes now, the path is up and the size was the problem.
			probeOK := c.sendClose()
			c.finish(probeOK)
			closeIdle()
		}()
	})
	if o.Chunk {
		c.sconn.setTxLimit(chunkTxLimit)
		if c.tuning != nil {
			go c.tuneLoop()
		}
	}
	for i := 0; i < nUp; i++ {
		go c.upWorker()
	}
	for i := 0; i < nDown; i++ {
		go c.poller(i)
	}
	return c, res.SessionKey, nil
}

func orDefault(v, def int) int {
	if v <= 0 {
		return def
	}
	return v
}

// post sends a small handshake request and returns the response headers and
// body (capped).
func post(ctx context.Context, hc *http.Client, url string, body []byte, hdr http.Header) (http.Header, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, nil, err
	}
	for k, v := range hdr {
		req.Header[k] = v
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := hc.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1024))
	if err != nil {
		return nil, nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, nil, &StatusError{Code: resp.StatusCode, Header: resp.Header}
	}
	return resp.Header, b, nil
}

// StatusError is a handshake request answered with something other than 200.
type StatusError struct {
	Code   int
	Header http.Header
}

func (e *StatusError) Error() string { return fmt.Sprintf("status %d", e.Code) }

func (c *clientConn) newReq(ctx context.Context, path string, body []byte, seq, ack uint64) (*http.Request, error) {
	mx := 0
	if path == pathDown {
		mx = c.curDown()
	}
	return c.newReqMx(ctx, path, body, seq, ack, mx)
}

// newReqMx is newReq with the downstream budget of a poll given (chunk_reuse
// asks for less when the connection has less left).
func (c *clientConn) newReqMx(ctx context.Context, path string, body []byte, seq, ack uint64, mx int) (*http.Request, error) {
	var rd io.Reader = http.NoBody
	if len(body) > 0 {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+path, rd)
	if err != nil {
		return nil, err
	}
	var ctr uint64
	tag := reqTag(c.sk, path, c.sid, seq, ack, body)
	if c.req2 {
		ctr = c.reqN.Add(1)
		tag = reqTag2(c.sk, path, c.sid, seq, ack, uint64(max(mx, 0)), ctr, body)
	}
	c.names.writeReq(req.Header, c.cookie, c.sidHex, seq, ack, mx, ctr, tag, seq != 0, path == pathDown, path)
	req.Header.Set("Content-Type", "application/octet-stream")
	return req, nil
}

// sendClose tells the server the session is over. It reports whether the path
// answered (any status but a CDN 5xx).
func (c *clientConn) sendClose() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := c.newReq(ctx, pathClose, nil, 0, 0)
	if err != nil {
		return false
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return false
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	resp.Body.Close()
	return resp.StatusCode < 500
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

func jitter(d time.Duration) time.Duration { return d/2 + time.Duration(rand.Int64N(int64(d))) }

func (c *clientConn) upWorker() {
	for {
		data, seq, closed, wake := c.nextChunk(c.curUp(), &c.upSeq)
		if closed {
			return
		}
		if data == nil {
			select {
			case <-wake:
			case <-c.ctx.Done():
				return
			}
			continue
		}
		switch c.sendUp(seq, data) {
		case upOK:
			c.confirm(len(data))
		case upFatal:
			c.endWith(carrier.EndClosedByPeer)
			return
		case upStuck:
			c.stuck(carrier.Up)
			return
		default:
			return
		}
	}
}

// Results of sendUp.
const (
	upOK    = iota + 1
	upFatal // the server refused the session (gone, forbidden, bad request)
	upStuck // the chunk could not pass for failAfter
	upDone  // the session was closed meanwhile
)

// sendUp retries one chunk until the server accepts it. The server dedups by
// sequence number, so a resend after a lost response is harmless.
func (c *clientConn) sendUp(seq uint64, data []byte) int {
	if c.chunk {
		return c.sendUpHedged(seq, data)
	}
	backoff := 200 * time.Millisecond
	give := time.Now().Add(c.failAfter)
	for c.ctx.Err() == nil {
		ctx, cancel := context.WithTimeout(c.ctx, c.attempt)
		req, err := c.newReq(ctx, pathUp, data, seq, 0)
		if err == nil {
			var resp *http.Response
			if resp, err = c.hc.Do(req); err == nil {
				_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
				resp.Body.Close()
				cancel()
				switch resp.StatusCode {
				case http.StatusNoContent:
					return upOK
				case http.StatusTooManyRequests:
					if !sleepCtx(c.ctx, jitter(150*time.Millisecond)) {
						return upDone
					}
					continue
				case http.StatusGone, http.StatusNotFound, http.StatusForbidden, http.StatusBadRequest, http.StatusRequestEntityTooLarge:
					return upFatal
				}
			}
		}
		cancel()
		if time.Now().After(give) {
			return upStuck
		}
		if !sleepCtx(c.ctx, jitter(backoff)) {
			return upDone
		}
		if backoff < 3*time.Second {
			backoff *= 2
		}
	}
	return upDone
}

// sendUpHedged is sendUp for chunk mode. A request the path swallows never
// answers, and the chunks behind it cannot be delivered in order until it does,
// so after chunkHedge the same chunk (same sequence number, deduplicated by the
// server) goes out on a second connection; the first answer wins.
func (c *clientConn) sendUpHedged(seq uint64, data []byte) int {
	const (
		ok = iota + 1
		busy
		fatal
		failed
	)
	results := make(chan int, 16)
	ctx, cancel := context.WithCancel(c.ctx)
	defer cancel() // abandons any attempt still in flight once one has answered
	cur := c.curUp()
	big, full := len(data) > cur/2, len(data) >= full(cur)
	var tries atomic.Int32
	var started atomic.Int64 // when the first attempt got its connection (hedging counts from here)
	attempt := func() {
		var pc *pconn
		if c.pool != nil {
			// Only the first try may go on a reused connection: a hedge or a retry
			// after a failure takes a fresh one. (acquire may wait for a connection
			// token of chunk_new_conns_per_sec, before the attempt's timer starts.)
			pc, _ = c.pool.acquire(carrier.Up, len(data), tries.Add(1) > 1)
		}
		started.CompareAndSwap(0, time.Now().UnixNano())
		actx, acancel := context.WithTimeout(ctx, c.attempt)
		defer acancel()
		if pc != nil {
			actx = withConn(actx, pc)
		}
		req, err := c.newReq(actx, pathUp, data, seq, 0)
		if err != nil {
			results <- failed
			return
		}
		var connected, reused atomic.Bool
		req = tracedReuse(req, &connected, &reused)
		t0 := time.Now()
		resp, err := c.hc.Do(req)
		if err != nil {
			switch {
			case ctx.Err() == nil: // not abandoned because another attempt answered
				c.failed(carrier.Up, classify(err, connected.Load(), actx), big, reused.Load(), pc.carried(carrier.Up))
			case reused.Load() && c.ctx.Err() == nil && time.Since(t0) >= chunkHedge:
				// A reused connection that did not answer while a hedge on a fresh one
				// did: what a per-connection cut looks like.
				c.failed(carrier.Up, failCut, big, true, pc.carried(carrier.Up))
			}
			results <- failed
			return
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		switch resp.StatusCode {
		case http.StatusNoContent:
			c.passed(carrier.Up, full, reused.Load())
			results <- ok
		case http.StatusTooManyRequests:
			results <- busy
		case http.StatusGone, http.StatusNotFound, http.StatusForbidden, http.StatusBadRequest, http.StatusRequestEntityTooLarge:
			results <- fatal
		default:
			if resp.StatusCode >= 500 {
				c.ev.failed(carrier.Up, failConn, big)
			}
			results <- failed
		}
	}
	give := time.Now().Add(c.failAfter)
	outstanding := 1
	go attempt()
	hedge := time.NewTimer(chunkHedge)
	defer hedge.Stop()
	for {
		select {
		case r := <-results:
			outstanding--
			switch r {
			case ok:
				return upOK
			case fatal:
				return upFatal
			}
			if time.Now().After(give) {
				return upStuck // hedged attempts keep overlapping, so outstanding may never reach zero
			}
			if outstanding > 0 {
				continue
			}
			wait := jitter(100 * time.Millisecond)
			if r == busy {
				wait = jitter(150 * time.Millisecond)
			}
			if !sleepCtx(c.ctx, wait) {
				return upDone
			}
			outstanding++
			go attempt()
			hedge.Reset(chunkHedge)
		case <-hedge.C:
			if st := started.Load(); st == 0 || time.Since(time.Unix(0, st)) < chunkHedge {
				// The first attempt still waits for a connection token, or has not had
				// a second yet: a hedge now would only spend more tokens.
				hedge.Reset(chunkHedge / 4)
				continue
			}
			if outstanding < 3 {
				outstanding++
				go attempt()
			}
			hedge.Reset(chunkHedge)
		case <-c.ctx.Done():
			return upDone
		}
	}
}

func (c *clientConn) ackValue() uint64 {
	c.rmu.Lock()
	defer c.rmu.Unlock()
	return c.recvNext - 1
}

// movingBytes is the downstream payload per second above which a session counts
// as moving data for chunk_warm: far above keepalives and small interactive
// traffic, below one full chunk per second.
const movingBytes = 16 << 10

// countRate adds n bytes received at now to the per-second slots; the caller holds rmu.
func (c *clientConn) countRate(now time.Time, n int) {
	slot := now.Unix()
	switch {
	case slot == c.rateSlot:
	case slot == c.rateSlot+1:
		c.rateBytes = [2]int{0, c.rateBytes[0]}
	default:
		c.rateBytes = [2]int{}
	}
	c.rateSlot = slot
	c.rateBytes[0] += n
}

// moving reports whether downstream payload is arriving at a real rate (the warm
// connections of chunk_warm are dialed only then).
func (c *clientConn) moving() bool {
	c.rmu.Lock()
	defer c.rmu.Unlock()
	c.countRate(time.Now(), 0)
	return c.rateBytes[0]+c.rateBytes[1] >= movingBytes
}

func (c *clientConn) active() bool {
	c.rmu.Lock()
	defer c.rmu.Unlock()
	return time.Since(c.lastData) < 5*time.Second
}

// poller keeps a long-poll outstanding. Poller 0 always runs; extra pollers
// run only while data is flowing, so an idle session costs one empty request
// per hold interval.
func (c *clientConn) poller(i int) {
	backoff := 200 * time.Millisecond
	failing := time.Time{}
	nfail, lastFail := 0, time.Time{} // chunk mode: failures that no data delivery has cleared
	fresh := false
	for c.ctx.Err() == nil {
		if i > 0 && !c.active() && !c.hasTx() {
			if !sleepCtx(c.ctx, 200*time.Millisecond) {
				return
			}
			continue
		}
		if c.rxBuffered() >= rxLimit {
			if !sleepCtx(c.ctx, 50*time.Millisecond) {
				return
			}
			continue
		}
		status, reuse, err := c.pollOnce(fresh)
		// chunk_reuse: after any failure the next poll takes a fresh connection, so a
		// chunk too big for the path is found as fast as without reuse.
		fresh = err != nil || (status != http.StatusOK && status != http.StatusNoContent)
		// A poll cut on a kept connection is budget evidence (pollOnce recorded it) and
		// still counts below: the next poll goes on a fresh connection, and one that
		// passes clears the count, so only a chunk that passes nowhere makes the
		// session stuck.
		switch {
		case err == nil && (status == http.StatusOK || status == http.StatusNoContent):
			backoff = 200 * time.Millisecond
			// In chunk mode only data clears the failures: not an empty answer, and not a
			// small one asked for on a kept connection (it fits where a full chunk may not).
			if (status == http.StatusOK && reuse != reuseCapped) || !c.chunk {
				failing, nfail = time.Time{}, 0
			}
		case err == nil && (status == http.StatusGone || status == http.StatusNotFound || status == http.StatusForbidden || status == http.StatusBadRequest):
			// 0.9.1 servers answer an unknown session id with the decoy's 404 (and only
			// an id they closed themselves with 410), so 404 on a tagged request is gone too.
			c.endWith(carrier.EndClosedByPeer)
			return
		case c.ctx.Err() != nil:
			return
		default:
			if failing.IsZero() {
				failing = time.Now()
			}
			if c.chunk {
				// An empty answer (204) does not mean the path is fine: a downstream chunk that
				// is too big for the path is cut again and again, with empty answers in between.
				// Count the failures instead of timing an unbroken run of them.
				if time.Since(lastFail) > 30*time.Second {
					nfail = 0
				}
				nfail++
				lastFail = time.Now()
				if nfail >= chunkStuckFailures {
					c.stuck(carrier.Down)
					return
				}
			}
			if time.Since(failing) > c.failAfter {
				c.stuck(carrier.Down)
				return
			}
			if !sleepCtx(c.ctx, jitter(backoff)) {
				return
			}
			if backoff < 3*time.Second && !c.chunk {
				backoff *= 2
			}
		}
	}
}

// Outcomes of a poll on a kept connection (chunk_reuse).
const (
	reuseFailed = iota + 1 // it failed: evidence about the per-connection budget, not about the session
	reuseCapped            // it passed, asking for less than a full chunk (what the connection had left)
)

// pollOnce runs one poll (on a fresh connection if fresh); reuse is 0 or one of
// the outcomes above.
func (c *clientConn) pollOnce(fresh bool) (status int, reuse int, err error) {
	pollTimeout := hold + 20*time.Second
	if c.chunk {
		pollTimeout = chunkPollTimeout
	}
	var pc *pconn
	var rem int
	if c.pool != nil {
		// Before the poll's timer starts: acquire may wait for a connection token.
		pc, rem = c.pool.acquire(carrier.Down, minDownChunk, fresh)
	}
	ctx, cancel := context.WithTimeout(c.ctx, pollTimeout)
	defer cancel()
	ack := c.ackValue()
	mx := c.curDown()
	if c.pool != nil {
		if rem >= 0 && rem < mx {
			mx = rem
			reuse = reuseCapped
		}
		ctx = withConn(ctx, pc)
	}
	req, err := c.newReqMx(ctx, pathDown, nil, 0, ack, mx)
	if err != nil {
		return 0, 0, err
	}
	var connected, stalled, reused atomic.Bool
	req = tracedReuse(req, &connected, &reused)
	failed := func(kind int) {
		if c.ctx.Err() != nil {
			return
		}
		c.failed(carrier.Down, kind, true, reused.Load(), pc.carried(carrier.Down))
		if reused.Load() {
			reuse = reuseFailed
		}
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		failed(classify(err, connected.Load(), ctx))
		return 0, reuse, err
	}
	defer resp.Body.Close()
	if c.chunk {
		// A connection that stalls mid-response (the path cut it) must not hold a
		// poller for the whole hold interval; the server resends unacked chunks.
		stall := time.AfterFunc(chunkBodyStall, func() { stalled.Store(true); cancel() })
		defer stall.Stop()
	}
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		switch {
		case resp.StatusCode >= 500:
			c.ev.failed(carrier.Down, failConn, true)
		case resp.StatusCode == http.StatusNoContent:
			c.passed(carrier.Down, false, reused.Load())
		}
		return resp.StatusCode, reuse, nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4*downChunk+4096))
	if err != nil {
		// The response started and did not finish (it stalled, or the connection
		// closed in the middle): what a cut by size looks like.
		failed(failCut)
		return 0, reuse, err
	}
	c.passed(carrier.Down, len(body) >= full(c.curDown()), reused.Load())
	for len(body) >= 12 {
		seq := binary.BigEndian.Uint64(body[:8])
		n, ok := frameLen(body)
		if !ok {
			return 0, 0, errors.New("malformed downstream frame")
		}
		c.deliver(seq, body[12:12+n])
		body = body[12+n:]
	}
	return resp.StatusCode, reuse, nil
}

// frameLen is the payload length of the downstream frame at the start of body (a 12-byte header: seq, length), and false when it is
// larger than a chunk or than what is left. It compares as uint64: int(uint32) is negative on a 32-bit phone, where a hostile length
// would slip past the bound and panic the slice.
func frameLen(body []byte) (int, bool) {
	n := uint64(binary.BigEndian.Uint32(body[8:12]))
	if n > downChunk || 12+n > uint64(len(body)) {
		return 0, false
	}
	return int(n), true
}

// failed records a failed request in direction d. On a reused connection
// (chunk_reuse) a cut is evidence about the per-connection budget, never about
// the chunk sizes, and a connection-level failure is a kept-alive connection the
// path or the server closed: neither feeds the session's size evidence.
func (c *clientConn) failed(d carrier.Dir, kind int, big, reused bool, carried int) {
	if !reused {
		c.ev.failed(d, kind, big)
		return
	}
	if kind != failCut {
		return
	}
	if shrink, limit := c.bev.cut(d, carried); shrink {
		c.shrinkBudget(d, limit)
	}
}

// passed records a request in direction d that went through.
func (c *clientConn) passed(d carrier.Dir, full, reused bool) {
	c.ev.passed(d, full)
	if c.pool == nil || reused {
		return
	}
	if shrink, limit := c.bev.freshPassed(d); shrink {
		c.shrinkBudget(d, limit)
	}
}

func (c *clientConn) shrinkBudget(d carrier.Dir, limit int) {
	if c.tuning != nil {
		c.tuning.ShrinkBudget(d, c.born, limit)
	}
}

// deliver reorders downstream chunks and pushes contiguous data to the reader.
func (c *clientConn) deliver(seq uint64, data []byte) {
	bad := false
	c.rmu.Lock()
	switch {
	case seq < c.recvNext: // a resend of something already delivered
	case seq-c.recvNext >= downWindow || (seq != c.recvNext && c.recvBytes+len(data) > recvBufMax):
		c.recvBad++
		bad = c.recvBad >= recvViolations
	default:
		if _, dup := c.recvBuf[seq]; !dup {
			c.recvBuf[seq] = append([]byte(nil), data...)
			c.recvBytes += len(data)
		}
		c.lastData = time.Now()
		c.countRate(c.lastData, len(data))
	}
	var ready [][]byte
	for {
		d, ok := c.recvBuf[c.recvNext]
		if !ok {
			break
		}
		delete(c.recvBuf, c.recvNext)
		c.recvBytes -= len(d)
		c.recvNext++
		ready = append(ready, d)
	}
	// Push while still holding rmu: two pollers delivering at once must not
	// interleave their (individually ordered) batches.
	for _, d := range ready {
		c.pushRx(d)
	}
	c.rmu.Unlock()
	if bad {
		c.stuck(carrier.Down)
	}
}

// curUp and curDown are the sizes for the next upstream chunk and the next
// poll: the tuned ones in chunk mode (read for every chunk, so a change applies to
// the running session), never above the configured ones.
func (c *clientConn) curUp() int {
	if c.tuning == nil {
		return c.upSize
	}
	u, _ := c.tuning.Sizes()
	return min(c.upSize, u)
}

func (c *clientConn) curDown() int {
	if c.tuning == nil {
		return c.downMax
	}
	_, d := c.tuning.Sizes()
	return min(c.downMax, d)
}

// tuneLoop lets the sizes grow while this session runs without trouble.
func (c *clientConn) tuneLoop() {
	t := time.NewTicker(carrier.TuneTick())
	defer t.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-t.C:
			c.tuning.Tick(c.born)
		}
	}
}

// endWith records why the session ends (the first reason wins) and closes it.
func (c *clientConn) endWith(reason string) {
	c.end.CompareAndSwap(nil, &carrier.EndInfo{Reason: reason})
	c.Close()
}

// stuck closes a session whose requests in direction d could not pass for a
// while. A chunk that is already numbered cannot be cut smaller, so when the
// cause was the size, the session ends and the sizes shrink; when it was an
// outage (connection failures, CDN errors), the client reconnects at the same
// sizes. The decision waits for the close request, which is the small probe.
func (c *clientConn) stuck(d carrier.Dir) {
	c.stuckAt.CompareAndSwap(0, int32(d)+1)
	reason := carrier.EndStuckUp
	if d == carrier.Down {
		reason = carrier.EndStuckPoll
	}
	c.endWith(reason)
}

// finish settles the end reason once the close request (the probe) is done.
func (c *clientConn) finish(probeOK bool) {
	defer close(c.endDone)
	info := c.end.Load()
	if info == nil {
		info = &carrier.EndInfo{Reason: carrier.EndClosed}
	}
	out := *info
	s := c.stuckAt.Load()
	if s == 0 && out.Reason == carrier.EndClosedByPeer && c.chunk {
		// The server gave the session up (its send buffer could not drain), which is
		// also how a downstream cut by size ends when small answers keep the polls
		// from counting as stuck.
		for _, d := range []carrier.Dir{carrier.Down, carrier.Up} {
			if c.ev.cause(d, probeOK) == carrier.CauseSize {
				s = int32(d) + 1
				break
			}
		}
	}
	if s != 0 && c.chunk {
		d := carrier.Dir(s - 1)
		out.Cause = c.ev.cause(d, probeOK)
		if c.tuning != nil {
			switch out.Cause {
			case carrier.CauseSize:
				out.Shrunk = c.tuning.Shrink(d, c.born)
			case carrier.CauseUnclear:
				c.tuning.Trouble()
			}
		}
	}
	c.end.Store(&out)
}

// EndInfo says why the session ended; it waits up to wait for the decision
// after a stuck session (the close request is the probe).
func (c *clientConn) EndInfo(wait time.Duration) carrier.EndInfo {
	select {
	case <-c.endDone:
	case <-time.After(wait):
	}
	if p := c.end.Load(); p != nil {
		return *p
	}
	return carrier.EndInfo{Reason: carrier.EndClosed}
}

// Kinds of failed request.
const (
	failConn = iota + 1 // before a connection was up (dial, TLS), a reset or EOF before any answer, or a CDN 5xx
	failCut             // connected, then no answer in time, or an answer cut in the middle: what a cut by size looks like
)

// traced reports, through connected, whether the request got a connection
// (dial and TLS handshake done: DialTLSContext includes the handshake).
func traced(req *http.Request, connected *atomic.Bool) *http.Request {
	return tracedReuse(req, connected, nil)
}

// tracedReuse is traced that also reports, through reused, whether the
// connection had carried a request before.
func tracedReuse(req *http.Request, connected, reused *atomic.Bool) *http.Request {
	tr := &httptrace.ClientTrace{GotConn: func(i httptrace.GotConnInfo) {
		connected.Store(true)
		if reused != nil && i.Reused {
			reused.Store(true)
		}
	}}
	return req.WithContext(httptrace.WithClientTrace(req.Context(), tr))
}

// classify sorts a request that failed before its response headers: only a
// timeout on an established connection can mean a size cut; everything else is
// the connection.
func classify(err error, connected bool, ctx context.Context) int {
	if !connected {
		return failConn
	}
	var ne net.Error
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()) {
		return failCut
	}
	return failConn
}

// evidence collects, per direction, what the session's requests saw since the
// last large request in that direction passed: timeouts on established
// connections (a cut by size looks like that) and connection-level failures.
type evidence struct {
	mu        sync.Mutex
	cuts      [2]int
	conn      [2]int
	bigCuts   [2]int       // cuts of requests that were (or may have been) large
	firstCut  [2]time.Time // first and last of those: one burst at one instant is a blip, not a size
	lastCut   [2]time.Time
	minSpread time.Duration
}

// cutSpread: cuts of large requests must keep happening for this long (the
// retries of a chunk too big for the path fail again and again); connections
// that all break at one moment are a network blip.
const cutSpread = time.Second

func (e *evidence) failed(d carrier.Dir, kind int, big bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if kind != failCut {
		e.conn[d]++
		return
	}
	e.cuts[d]++
	if big {
		now := time.Now()
		if e.bigCuts[d] == 0 {
			e.firstCut[d] = now
		}
		e.bigCuts[d]++
		e.lastCut[d] = now
	}
}

// full is the size from which a request counts as a full-size one.
func full(cur int) int { return cur - cur/16 }

// passed records a request that went through. A full-size one clears the
// evidence for its direction: the size passes.
func (e *evidence) passed(d carrier.Dir, full bool) {
	if !full {
		return
	}
	e.mu.Lock()
	e.cuts[d], e.conn[d], e.bigCuts[d] = 0, 0, 0
	e.mu.Unlock()
}

// cause decides why direction d got stuck. probeOK says whether the small
// close request passed afterwards.
//
//   - The probe failed: the path is down now; an outage.
//   - Connection-level failures were at least as many as cuts: an outage (or a
//     blip that is over), the size says nothing.
//   - Large requests were cut on established connections, again and again over
//     at least cutSpread, no large one passed since, and a small request passes
//     now: the size.
//   - Anything else is unclear: the sizes stay.
func (e *evidence) cause(d carrier.Dir, probeOK bool) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	spread := e.minSpread
	if spread == 0 {
		spread = cutSpread
	}
	switch {
	case !probeOK:
		return carrier.CauseConnection
	case e.conn[d] >= e.cuts[d] && e.conn[d] > 0:
		return carrier.CauseConnection
	case e.bigCuts[d] >= 2 && e.lastCut[d].Sub(e.firstCut[d]) >= spread:
		return carrier.CauseSize
	default:
		return carrier.CauseUnclear
	}
}
