package responder

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	mrand "math/rand/v2"

	"hstun/internal/netx"
)

// Defaults for Config.
const (
	DefaultMaxBytes    = 16 << 20 // per request, each direction
	DefaultReqPerSec   = 30
	DefaultPerIPConc   = 8
	DefaultMaxConc     = 32
	DefaultBytesPerMin = 256 << 20 // per client IP
	maxHold            = 135 * time.Second
	reportKeep         = 512
)

// Config of a Handler.
type Config struct {
	Prefix string   // URL prefix without trailing slash, e.g. "/secret/cfprobe"
	Keys   [][]byte // accepted keys
	// IP returns the client address for rate limits (nil: the TCP peer).
	IP func(*http.Request) string
	// Deny is called for a request that failed the MAC (nil: nothing), Allow
	// before checking it (nil: always); they hook the server's auth-failure limiter.
	Allow func(ip string) bool
	Fail  func(ip string)

	MaxBytes    int64 // 0 = DefaultMaxBytes
	ReqPerSec   int   // per IP, 0 = DefaultReqPerSec
	PerIPConc   int   // 0 = DefaultPerIPConc
	MaxConc     int   // 0 = DefaultMaxConc
	BytesPerMin int64 // per IP, 0 = DefaultBytesPerMin
	Now         func() time.Time
}

// Handler serves Prefix + "/...".
type Handler struct {
	cfg Config
	dks [][]byte

	mu      sync.Mutex
	nonces  map[string]time.Time
	ips     map[string]*ipState
	conc    int
	reports map[string]Report
	order   []string
}

type ipState struct {
	req        *netx.Bucket
	conc       int
	winStart   time.Time
	winBytes   int64
	lastActive time.Time
}

// Report is what the responder saw of one request, kept for a while so the
// client can ask for it when the response itself was swallowed.
type Report struct {
	ID       string  `json:"id"`
	Op       string  `json:"op"`
	Want     int64   `json:"want"`
	Received int64   `json:"received"`
	Sent     int64   `json:"sent"`
	Ms       float64 `json:"ms"`
	End      string  `json:"end"` // complete, idle, error
}

// New builds the handler.
func New(cfg Config) *Handler {
	if cfg.MaxBytes <= 0 {
		cfg.MaxBytes = DefaultMaxBytes
	}
	if cfg.ReqPerSec <= 0 {
		cfg.ReqPerSec = DefaultReqPerSec
	}
	if cfg.PerIPConc <= 0 {
		cfg.PerIPConc = DefaultPerIPConc
	}
	if cfg.MaxConc <= 0 {
		cfg.MaxConc = DefaultMaxConc
	}
	if cfg.BytesPerMin <= 0 {
		cfg.BytesPerMin = DefaultBytesPerMin
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	h := &Handler{cfg: cfg, nonces: map[string]time.Time{}, ips: map[string]*ipState{}, reports: map[string]Report{}}
	for _, k := range cfg.Keys {
		h.dks = append(h.dks, DeriveKey(k))
	}
	return h
}

func (h *Handler) ip(r *http.Request) string {
	if h.cfg.IP != nil {
		return h.cfg.IP(r)
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

func decoy(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) }

// ServeHTTP authenticates and dispatches.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ip := h.ip(r)
	if h.cfg.Allow != nil && !h.cfg.Allow(ip) {
		decoy(w, r)
		return
	}
	now := h.cfg.Now()
	nonce, err := verify(h.dks, r.Header.Get(Header), r.Method, r.URL.RequestURI(), now)
	if err != nil || !strings.HasPrefix(r.URL.Path, h.cfg.Prefix+"/") {
		if h.cfg.Fail != nil {
			h.cfg.Fail(ip)
		}
		decoy(w, r)
		return
	}
	if !h.useNonce(nonce, now) {
		decoy(w, r)
		return
	}
	st, ok := h.enter(ip, now)
	if !ok {
		w.Header().Set("Retry-After", "5")
		http.Error(w, "slow down", http.StatusTooManyRequests)
		return
	}
	defer h.leave(st)
	// the op is the first path segment without an extension: down, down.js and
	// down/x/y.png are the same endpoint, so the client can vary the URL shape
	op, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, h.cfg.Prefix+"/"), "/")
	op, _, _ = strings.Cut(op, ".")
	q := r.URL.Query()
	id := q.Get("id")
	if len(id) > 32 {
		id = id[:32]
	}
	switch op {
	case "ping":
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "proto": r.Proto, "ip": ip, "max_bytes": h.cfg.MaxBytes})
	case "report":
		h.mu.Lock()
		rep, ok := h.reports[id]
		h.mu.Unlock()
		if !ok {
			http.Error(w, "unknown id", http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(rep)
	case "down":
		h.down(w, r, st, id, q)
	case "up":
		h.up(w, r, st, id, q)
	case "echo":
		h.echo(w, r, st, id, q)
	case "ws":
		h.ws(w, r, st, id, q)
	default:
		decoy(w, r)
	}
}

func (h *Handler) useNonce(n string, now time.Time) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.nonces) > 8192 {
		for k, t := range h.nonces {
			if now.Sub(t) > 2*Window {
				delete(h.nonces, k)
			}
		}
		if len(h.nonces) > 8192 {
			return false
		}
	}
	if _, dup := h.nonces[n]; dup {
		return false
	}
	h.nonces[n] = now
	return true
}

func (h *Handler) enter(ip string, now time.Time) (*ipState, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.conc >= h.cfg.MaxConc {
		return nil, false
	}
	if len(h.ips) > 4096 {
		for k, v := range h.ips {
			if v.conc == 0 && now.Sub(v.lastActive) > 5*time.Minute {
				delete(h.ips, k)
			}
		}
	}
	st := h.ips[ip]
	if st == nil {
		st = &ipState{req: netx.NewBucket(float64(h.cfg.ReqPerSec), float64(2*h.cfg.ReqPerSec)), winStart: now}
		h.ips[ip] = st
	}
	st.lastActive = now
	if st.conc >= h.cfg.PerIPConc || !st.req.Allow() {
		return nil, false
	}
	if now.Sub(st.winStart) > time.Minute {
		st.winStart, st.winBytes = now, 0
	}
	if st.winBytes >= h.cfg.BytesPerMin {
		return nil, false
	}
	st.conc++
	h.conc++
	return st, true
}

func (h *Handler) leave(st *ipState) {
	h.mu.Lock()
	st.conc--
	h.conc--
	h.mu.Unlock()
}

func (h *Handler) charge(st *ipState, n int64) {
	h.mu.Lock()
	st.winBytes += n
	h.mu.Unlock()
}

func (h *Handler) store(rep Report) {
	if rep.ID == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.reports[rep.ID]; !ok {
		h.order = append(h.order, rep.ID)
		if len(h.order) > reportKeep {
			delete(h.reports, h.order[0])
			h.order = h.order[1:]
		}
	}
	h.reports[rep.ID] = rep
}

func num(q map[string][]string, k string, def, lo, hi int64) int64 {
	v := def
	if s := q[k]; len(s) > 0 {
		if n, err := strconv.ParseInt(s[0], 10, 64); err == nil {
			v = n
		}
	}
	return max(lo, min(hi, v))
}

var contentTypes = map[string]bool{
	"application/octet-stream": true, "application/json": true, "text/plain": true,
	"image/png": true, "video/mp4": true, "text/html": true, "application/grpc": true,
}

func filler() *mrand.ChaCha8 {
	var seed [32]byte
	_, _ = rand.Read(seed[:])
	return mrand.NewChaCha8(seed)
}

// down writes n random bytes with Content-Length n, in writes of `chunk`
// bytes (one TLS record each when small), at `rate` bytes/s when given.
func (h *Handler) down(w http.ResponseWriter, r *http.Request, st *ipState, id string, q map[string][]string) {
	n := num(q, "n", 1024, 0, h.cfg.MaxBytes)
	chunk := num(q, "chunk", 16384, 64, 65536)
	rate := num(q, "rate", 0, 0, 1<<30)
	h.charge(st, n)
	ct := "application/octet-stream"
	if s := q["ct"]; len(s) > 0 && contentTypes[s[0]] {
		ct = s[0]
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Length", strconv.FormatInt(n, 10))
	w.Header().Set("Cache-Control", "no-store")
	rc := http.NewResponseController(w)
	start := time.Now()
	f := filler()
	buf := make([]byte, chunk)
	var sent int64
	end := "complete"
	for sent < n {
		k := min(int64(len(buf)), n-sent)
		for i := 0; i < int(k); i += 8 {
			var b [8]byte
			binary.LittleEndian.PutUint64(b[:], f.Uint64())
			copy(buf[i:int(k)], b[:])
		}
		_ = rc.SetWriteDeadline(time.Now().Add(30 * time.Second))
		if _, err := w.Write(buf[:k]); err != nil {
			end = "error"
			break
		}
		if chunk < 16384 || rate > 0 {
			_ = rc.Flush()
		}
		sent += k
		if rate > 0 {
			// pace to `rate` bytes/s overall
			if d := time.Duration(float64(sent)/float64(rate)*float64(time.Second)) - time.Since(start); d > 0 {
				select {
				case <-time.After(d):
				case <-r.Context().Done():
				}
			}
		}
		if r.Context().Err() != nil {
			end = "error"
			break
		}
	}
	h.store(Report{ID: id, Op: "down", Want: n, Sent: sent, Ms: ms(start), End: end})
}

func ms(t time.Time) float64 { return float64(time.Since(t).Microseconds()) / 1000 }

// up reads the body (up to n bytes, idle limit `stall` ms) and answers with
// what arrived; the same is kept as a report for `id`.
func (h *Handler) up(w http.ResponseWriter, r *http.Request, st *ipState, id string, q map[string][]string) {
	n := num(q, "n", 0, 0, h.cfg.MaxBytes)
	stall := time.Duration(num(q, "stall", 4000, 300, 15000)) * time.Millisecond
	if r.ContentLength > h.cfg.MaxBytes {
		http.Error(w, "too big", http.StatusRequestEntityTooLarge)
		return
	}
	rc := http.NewResponseController(w)
	start := time.Now()
	buf := make([]byte, 32<<10)
	var got int64
	end := "complete"
	for got < n {
		_ = rc.SetReadDeadline(time.Now().Add(stall))
		k, err := r.Body.Read(buf[:min(int64(len(buf)), n-got)])
		got += int64(k)
		if err != nil {
			if err != io.EOF {
				end = "idle"
				if ne, ok := err.(interface{ Timeout() bool }); !ok || !ne.Timeout() {
					end = "error"
				}
			}
			break
		}
	}
	h.charge(st, got)
	rep := Report{ID: id, Op: "up", Want: n, Received: got, Ms: ms(start), End: end}
	if got < n && end == "complete" {
		rep.End = "short"
	}
	h.store(rep)
	_ = rc.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_ = json.NewEncoder(w).Encode(rep)
}

// echo returns the request body as it arrives (full duplex), until the client
// stops for `stall` ms, the body ends, or the hold / byte caps are reached.
func (h *Handler) echo(w http.ResponseWriter, r *http.Request, st *ipState, id string, q map[string][]string) {
	stall := time.Duration(num(q, "stall", 15000, 300, 30000)) * time.Millisecond
	rc := http.NewResponseController(w)
	_ = rc.EnableFullDuplex()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_ = rc.Flush()
	start := time.Now()
	buf := make([]byte, 4096)
	var got, sent int64
	end := "complete"
	for time.Since(start) < maxHold && got < h.cfg.MaxBytes {
		_ = rc.SetReadDeadline(time.Now().Add(stall))
		k, err := r.Body.Read(buf)
		if k > 0 {
			got += int64(k)
			_ = rc.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if _, werr := w.Write(buf[:k]); werr != nil {
				end = "error"
				break
			}
			sent += int64(k)
			_ = rc.Flush()
		}
		if err != nil {
			if err != io.EOF {
				end = "idle"
			}
			break
		}
	}
	h.charge(st, got+sent)
	h.store(Report{ID: id, Op: "echo", Received: got, Sent: sent, Ms: ms(start), End: end})
}

// ws upgrades to a websocket. Server to client: n bytes in 4 KB binary
// messages, then a text "done". Client to server: every message is counted and
// a text "end" is answered with "recv=<bytes>".
func (h *Handler) ws(w http.ResponseWriter, r *http.Request, st *ipState, id string, q map[string][]string) {
	n := num(q, "n", 0, 0, h.cfg.MaxBytes)
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{CompressionMode: websocket.CompressionDisabled, InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer c.CloseNow()
	c.SetReadLimit(1 << 20)
	ctx, cancel := context.WithTimeout(context.Background(), maxHold)
	defer cancel()
	start := time.Now()
	var got, sent int64
	end := "complete"
	var mu sync.Mutex
	done := make(chan struct{})
	go func() { // reader
		defer close(done)
		for {
			rctx, rc := context.WithTimeout(ctx, 20*time.Second)
			typ, b, err := c.Read(rctx)
			rc()
			if err != nil {
				mu.Lock()
				if end == "complete" && sent < n {
					end = "idle"
				}
				mu.Unlock()
				return
			}
			mu.Lock()
			got += int64(len(b))
			mu.Unlock()
			if typ == websocket.MessageText && string(b) == "end" {
				mu.Lock()
				g := got - 3
				mu.Unlock()
				_ = c.Write(ctx, websocket.MessageText, []byte("recv="+strconv.FormatInt(g, 10)))
				return
			}
		}
	}()
	f := filler()
	buf := make([]byte, 4096)
	for sent < n {
		k := min(int64(len(buf)), n-sent)
		for i := 0; i+8 <= int(k); i += 8 {
			binary.LittleEndian.PutUint64(buf[i:], f.Uint64())
		}
		wctx, wc := context.WithTimeout(ctx, 20*time.Second)
		err := c.Write(wctx, websocket.MessageBinary, buf[:k])
		wc()
		if err != nil {
			mu.Lock()
			end = "error"
			mu.Unlock()
			break
		}
		sent += k
	}
	if n > 0 {
		_ = c.Write(ctx, websocket.MessageText, []byte("done"))
	}
	select {
	case <-done:
	case <-ctx.Done():
	}
	mu.Lock()
	rep := Report{ID: id, Op: "ws", Want: n, Received: max(0, got-3), Sent: sent, Ms: ms(start), End: end}
	mu.Unlock()
	h.charge(st, rep.Received+sent)
	h.store(rep)
	_ = c.Close(websocket.StatusNormalClosure, "")
}
