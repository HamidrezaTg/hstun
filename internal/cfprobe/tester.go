package cfprobe

import (
	"bufio"
	"bytes"
	"context"
	crand "crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"hstun/internal/carrier"
	"hstun/internal/carrier/h2"
	"hstun/internal/cfprobe/responder"
)

// Config is everything a run needs. Zero values get defaults from Normalize.
type Config struct {
	Server string // host:port of the Cloudflare-fronted exit (Host header, default SNI and dial address)
	SNI    string // TLS server name when it differs from the host of Server
	Path   string // the exit's http_path (secret); the responder lives under Path + "/cfprobe"
	Key    []byte // MAC key: the hstun secret or the exit's cfprobe_key_file

	TLSVerify, CAFile, SPKI string // as in the client config; verification is never turned off
	Fingerprint             string // base ClientHello profile (default chrome)
	UserAgent               string
	Edges                   []string // ip[:port] candidates for the edge experiment

	Exps         []string // A B C D
	Budget       int64    // bytes, both directions, whole run (default 50 MB)
	TimeBudget   time.Duration
	Stall        time.Duration // no byte for this long = blackholed
	MinBytes     int64
	MaxBytes     int64
	Resolution   int64 // threshold search stops at this width
	QuickBytes   int64 // size of the one-shot transfers of experiment B
	Fingerprints []string
	OwnHosts     []string // other hostnames we control on the same edge: full tests
	SNIList      []string // third-party names: TLS handshake only, no data
	FrontSNI     string   // domain-fronting attempt: this SNI, our Host
	DLevels      []int    // new connections per second
	DSecs        int
	Idles        []time.Duration
	Life         time.Duration
	Cooldown     time.Duration // pause between experiment D levels (default 10 s)
	TLSTimeout   time.Duration // dial plus TLS handshake limit per connection (default 8 s)
	Seed         int64
	Label        string
	Version      string
	Log          func(format string, args ...any)
}

// Normalize fills defaults and checks the config.
func (c *Config) Normalize() error {
	if c.Server == "" {
		return errors.New("cfprobe: server is required")
	}
	if _, _, err := net.SplitHostPort(c.Server); err != nil {
		c.Server = net.JoinHostPort(c.Server, "443")
	}
	if c.Path == "" || !strings.HasPrefix(c.Path, "/") {
		return errors.New("cfprobe: the exit's http_path (starting with /) is required")
	}
	c.Path = strings.TrimRight(c.Path, "/")
	if len(c.Key) == 0 {
		return errors.New("cfprobe: a key is required")
	}
	if len(c.Exps) == 0 {
		c.Exps = []string{"A", "B", "C", "D"}
	}
	for _, e := range c.Exps {
		if len(e) != 1 || !strings.Contains("ABCD", e) {
			return fmt.Errorf("cfprobe: unknown experiment %q (A, B, C, D)", e)
		}
	}
	if c.Budget <= 0 {
		c.Budget = 50 << 20
	}
	if c.TimeBudget <= 0 {
		c.TimeBudget = 25 * time.Minute
	}
	if c.Stall <= 0 {
		c.Stall = 5 * time.Second
	}
	if c.MinBytes <= 0 {
		c.MinBytes = 4 << 10
	}
	if c.MaxBytes <= 0 {
		c.MaxBytes = 2 << 20
	}
	if c.Resolution <= 0 {
		c.Resolution = 2 << 10
	}
	if c.QuickBytes <= 0 {
		c.QuickBytes = 256 << 10
	}
	if c.Fingerprint == "" {
		c.Fingerprint = carrier.DefaultFingerprint
	}
	if !carrier.ValidFingerprint(c.Fingerprint) {
		return fmt.Errorf("cfprobe: unknown fingerprint %q", c.Fingerprint)
	}
	if len(c.Fingerprints) == 0 {
		c.Fingerprints = []string{"chrome", "firefox", "go", "chrome_nopq"}
	}
	for _, f := range c.Fingerprints {
		if !carrier.ValidFingerprint(f) {
			return fmt.Errorf("cfprobe: unknown fingerprint %q", f)
		}
	}
	if c.FrontSNI == "" {
		c.FrontSNI = "www.cloudflare.com"
	}
	if len(c.DLevels) == 0 {
		c.DLevels = []int{2, 5, 10, 20, 40}
	}
	if c.DSecs <= 0 {
		c.DSecs = 20
	}
	if len(c.Idles) == 0 {
		c.Idles = []time.Duration{5 * time.Second, 15 * time.Second, 30 * time.Second, 60 * time.Second, 120 * time.Second}
	}
	if c.Life <= 0 {
		c.Life = 120 * time.Second
	}
	if c.Cooldown <= 0 {
		c.Cooldown = 10 * time.Second
	}
	if c.TLSTimeout <= 0 {
		c.TLSTimeout = tlsTimeout
	}
	if c.Seed == 0 {
		c.Seed = time.Now().UnixNano()
	}
	if c.Log == nil {
		c.Log = func(string, ...any) {}
	}
	return nil
}

// host is the Host header and default SNI.
func (c *Config) host() string {
	h, p, _ := net.SplitHostPort(c.Server)
	if p == "443" {
		return h
	}
	return c.Server
}

func (c *Config) hostname() string {
	h, _, _ := net.SplitHostPort(c.Server)
	return h
}

// Tester runs the experiments against one target under one budget.
type Tester struct {
	cfg    Config
	budget *Budget
	rng    *rand.Rand
	mu     sync.Mutex // rng
	blob   []byte
	// baseEdge, when set, is dialed by variants that name no edge (tests, or
	// a run pinned to one address).
	baseEdge string
}

// NewTester normalizes cfg and builds the tester.
func NewTester(cfg Config) (*Tester, error) {
	if err := cfg.Normalize(); err != nil {
		return nil, err
	}
	t := &Tester{cfg: cfg, budget: NewBudget(cfg.Budget), rng: rand.New(rand.NewPCG(uint64(cfg.Seed), 0xcf))}
	t.blob = make([]byte, 64<<10)
	_, _ = crand.Read(t.blob)
	return t, nil
}

// Budget is the run's byte budget.
func (t *Tester) Budget() *Budget { return t.budget }

func (t *Tester) shuffle(n int, swap func(i, j int)) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.rng.Shuffle(n, swap)
}

func (t *Tester) prefix() string { return t.cfg.Path + "/cfprobe" }

func newID() string {
	var b [8]byte
	_, _ = crand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// sess is one TLS connection (and its HTTP/2 state when negotiated).
type sess struct {
	t    *Tester
	v    Variant
	w    *wire
	c    net.Conn
	alpn string
	h2   *h2.Conn
	br   *bufio.Reader
	host string
	ua   string
}

func (s *sess) close() {
	if s.h2 != nil {
		s.h2.Close()
	}
	if s.c != nil {
		_ = s.c.Close()
	}
	if s.w != nil {
		_ = s.w.Close()
	}
}

const (
	connectTimeout = 6 * time.Second
	tlsTimeout     = 8 * time.Second
)

func (t *Tester) dial(ctx context.Context, v Variant) (*sess, error) {
	fp := v.Fingerprint
	if fp == "" {
		fp = t.cfg.Fingerprint
	}
	sni := v.SNI
	if sni == "" {
		sni = t.cfg.SNI
	}
	if sni == "" {
		sni = t.cfg.hostname()
	}
	tc, err := carrier.ClientTLS(sni, t.cfg.TLSVerify, t.cfg.CAFile, t.cfg.SPKI, false)
	if err != nil {
		return &sess{}, err
	}
	o := carrier.Options{Server: t.cfg.Server, SNI: sni, TLS: tc, Fingerprint: fp, UserAgent: t.cfg.UserAgent}
	addr := v.Edge
	if addr == "" {
		addr = t.baseEdge
	}
	if addr == "" {
		addr = t.cfg.Server
	} else if _, _, e := net.SplitHostPort(addr); e != nil {
		addr = net.JoinHostPort(strings.Trim(addr, "[]"), "443")
	}
	s := &sess{t: t, v: v, host: v.Host, ua: o.UA()}
	if s.host == "" {
		s.host = t.cfg.host()
	}
	wrap := func(c net.Conn) net.Conn {
		s.w = newWire(c, t.budget, v.Seg, v.Nagle)
		return s.w
	}
	d := net.Dialer{Timeout: connectTimeout}
	var c net.Conn
	if v.ALPN != "http/1.1" && carrier.FetchHello(fp) {
		c, err = o.DialTLSFetch(ctx, "tcp", addr, d, t.cfg.TLSTimeout, wrap)
	} else {
		c, err = o.DialTLSWrap(ctx, "tcp", addr, d, t.cfg.TLSTimeout, wrap)
	}
	if err != nil {
		return s, err
	}
	s.c = c
	s.alpn = carrier.ALPN(c)
	if s.alpn == "h2" {
		if s.h2, err = h2.NewConn(c); err != nil {
			s.close()
			return s, err
		}
	} else {
		s.br = bufio.NewReaderSize(c, 32<<10)
	}
	return s, nil
}

// uri builds the request target for op in the variant's path shape.
func (t *Tester) uri(v Variant, op string, q url.Values) string {
	p := t.prefix() + "/" + op
	switch v.PathShape {
	case "ext":
		p += ".js"
	case "deep":
		p += "/assets/chunk-" + newID()[:8] + ".js"
	}
	return p + "?" + q.Encode()
}

type reqSpec struct {
	Method string
	URI    string
	Body   int64 // bytes of body (random)
	CT     string
	Block  int // write size of the body above TLS (h1)
	Rate   int // bytes/s pacing of the body (h1)
}

func (t *Tester) headers(h http.Header, s *sess, rs reqSpec) {
	h.Set("User-Agent", s.ua)
	h.Set("Accept", "*/*")
	h.Set("Accept-Language", "en-US,en;q=0.9")
	h.Set(responder.Header, responder.Sign(t.cfg.Key, rs.Method, rs.URI, time.Now()))
	if rs.Body > 0 || rs.Method == "POST" || rs.Method == "PUT" {
		ct := rs.CT
		if ct == "" {
			ct = "application/octet-stream"
		}
		h.Set("Content-Type", ct)
	}
}

// send writes the request (with its body) and returns the response once the
// headers are in. Slow or swallowed steps are cut by guard, not here.
func (s *sess) send(ctx context.Context, rs reqSpec) (*http.Response, error) {
	t := s.t
	if s.h2 != nil {
		var body io.Reader
		if rs.Body > 0 {
			body = bytes.NewReader(t.payload(rs.Body))
		}
		req, err := http.NewRequestWithContext(ctx, rs.Method, "https://"+s.host+rs.URI, body)
		if err != nil {
			return nil, err
		}
		t.headers(req.Header, s, rs)
		return s.h2.RoundTrip(req)
	}
	var hb bytes.Buffer
	hdr := http.Header{}
	t.headers(hdr, s, rs)
	fmt.Fprintf(&hb, "%s %s HTTP/1.1\r\nHost: %s\r\n", rs.Method, rs.URI, s.host)
	if rs.Body > 0 || rs.Method == "POST" || rs.Method == "PUT" {
		hdr.Set("Content-Length", strconv.FormatInt(rs.Body, 10))
	}
	_ = hdr.Write(&hb)
	hb.WriteString("\r\n")
	if _, err := s.c.Write(hb.Bytes()); err != nil {
		return nil, err
	}
	block := rs.Block
	if block <= 0 {
		block = 16 << 10
	}
	block = min(block, 32<<10)
	start := time.Now()
	var sent int64
	for sent < rs.Body {
		k := min(int64(block), rs.Body-sent)
		off := int(sent % int64(len(t.blob)-block))
		if _, err := s.c.Write(t.blob[off : off+int(k)]); err != nil {
			return nil, err
		}
		sent += k
		if rs.Rate > 0 {
			if d := time.Duration(float64(sent)/float64(rs.Rate)*float64(time.Second)) - time.Since(start); d > 0 {
				select {
				case <-time.After(d):
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
		}
	}
	return http.ReadResponse(s.br, &http.Request{Method: rs.Method})
}

func (t *Tester) payload(n int64) []byte {
	b := make([]byte, n)
	for i := 0; i < len(b); i += len(t.blob) {
		copy(b[i:], t.blob)
	}
	return b
}

// guard runs f and gives up when the connection has been silent (no byte in
// either direction) for stall, or when ctx ends. On giving up it closes the
// connection, which unblocks f. stalled reports the silent case.
func (s *sess) guard(ctx context.Context, stall time.Duration, f func() error) (err error, stalled bool) {
	done := make(chan error, 1)
	go func() { done <- f() }()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case err := <-done:
			return err, false
		case <-ctx.Done():
			s.close()
			<-done
			return ctx.Err(), false
		case <-tick.C:
			if s.w != nil && s.w.idle() > stall {
				s.close()
				<-done
				return nil, true
			}
		}
	}
}

// drain reads up to want bytes of body, counting them in *got as they arrive.
func drain(body io.Reader, want int64, got *int64Counter) error {
	buf := make([]byte, 32<<10)
	for got.Load() < want {
		n, err := body.Read(buf)
		got.Add(int64(n))
		if err != nil {
			if err == io.EOF && got.Load() < want {
				return io.ErrUnexpectedEOF
			}
			if err == io.EOF {
				return nil
			}
			return err
		}
	}
	return nil
}

// classify names how a connection failed.
func classify(err error) string {
	var ne net.Error
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, ErrBudget):
		return "budget"
	case errors.Is(err, net.ErrClosed), errors.Is(err, syscall.ECONNRESET), errors.Is(err, syscall.EPIPE), strings.Contains(err.Error(), "connection reset"):
		return "reset"
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF), strings.Contains(err.Error(), "EOF"):
		return "closed"
	case strings.Contains(err.Error(), "remote error:"):
		return "tls_alert"
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		return "timeout"
	}
	return "error"
}

var _ = tls.VersionTLS13
