package mobile

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"hstun/internal/dgram"
	"hstun/internal/proto"
	"hstun/internal/tun"
	"hstun/internal/xlink"
	"hstun/internal/xrun"
)

// An Xray profile carries a share link (or one 3x-ui JSON entry) in "xray"; see package xlink. The link is
// converted and run by package xrun, an embedded Xray core with a SOCKS5 inbound; this file wires that core
// into the tunnel (upstream), and implements ping and speed for it.

// xrayUpstream is a running Xray core.
type xrayUpstream struct {
	in      *xrun.Instance
	meta    xlink.Meta
	opened  atomic.Int64
	failed  atomic.Int64
	proxyOn bool // the profile asked for a local proxy (proxy_listen)
}

// xrayOptions are the core's options for a profile.
func xrayOptions(p *profile, prot Protector, log *slog.Logger) xrun.Options {
	o := xrun.Options{
		IranDirect: p.iranDirect(), ProxyPrivate: p.ProxyPrivate, Logger: log,
		SocksListen: p.ProxyListen, SocksUser: p.ProxyUser, SocksPass: p.ProxyPass,
		// like the hstun proxy: no credentials unless the profile sets them (loopback only)
		SocksNoAuth: p.ProxyListen != "" && p.ProxyUser == "",
	}
	if prot != nil {
		// Android: keep the core's own sockets out of the VPN, find the server and direct names through the
		// bootstrap resolvers (Go has no resolv.conf there).
		o.Protect = prot.Protect
		_, o.Resolver = dialHooks(p, prot)
		for _, s := range orList(p.BootstrapDNS, []string{"8.8.8.8:53", "1.1.1.1:53", "9.9.9.9:53"}) {
			o.DNS = append(o.DNS, strings.TrimSuffix(s, ":53"))
		}
	}
	return o
}

func orList(v, def []string) []string {
	if len(v) == 0 {
		return def
	}
	return v
}

// startXray converts the profile's link and starts a core for it.
func startXray(p *profile, prot Protector, log *slog.Logger) (*xrun.Instance, xlink.Meta, error) {
	ob, meta, err := xlink.ToOutbound(p.Xray)
	if err != nil {
		return nil, meta, err
	}
	in, err := xrun.Start(ob, xrayOptions(p, prot, log))
	return in, meta, err
}

func newXrayUpstream(p *profile, prot Protector, log *slog.Logger) (*xrayUpstream, error) {
	in, meta, err := startXray(p, prot, log)
	if err != nil {
		return nil, err
	}
	return &xrayUpstream{in: in, meta: meta, proxyOn: p.ProxyListen != ""}, nil
}

func stopUpstream(up upstream) {
	if x, ok := up.(*xrayUpstream); ok {
		_ = x.in.Close()
	}
	if pl, ok := up.(*Pool); ok && pl.proxy != nil {
		_ = pl.proxy.l.Close()
	}
}

func (u *xrayUpstream) Dial(ctx context.Context, addr string) (net.Conn, error) {
	c, err := u.in.Dial(ctx, "tcp", addr)
	if err != nil {
		u.failed.Add(1)
		return nil, err
	}
	u.opened.Add(1)
	return c, nil
}

// UDPLevel: the core carries every UDP datagram the protocol can (all four do).
func (u *xrayUpstream) UDPLevel() int { return proto.UDPAll }

// IsRealtime: there is no second session to keep calls apart on.
func (u *xrayUpstream) IsRealtime(proto.UDPDest) bool { return false }
func (u *xrayUpstream) SocksAddr() net.Addr           { return u.in.SocksAddr() }

// Reconnect: the core redials by itself when a connection breaks, and sockets the VPN made before a network
// change fail on their own, so there is nothing to drop.
func (u *xrayUpstream) Reconnect() {}

func (u *xrayUpstream) FillStats(out map[string]any) {
	out["carrier"] = "xray:" + u.meta.Protocol + "/" + u.meta.Transport
	out["sessions"] = 1
	out["streams"] = u.opened.Load()
	out["stream_errors"] = u.failed.Load()
	out["bytes_down"], out["bytes_up"] = u.in.Bytes()
	out["udp_level"] = proto.UDPAll
}

func (u *xrayUpstream) Run(ctx context.Context) {
	<-ctx.Done()
	_ = u.in.Close()
}

func (u *xrayUpstream) OpenUDP(ctx context.Context, first proto.UDPDest, _ byte) (tun.Assoc, error) {
	pc, err := u.in.OpenPacket(ctx)
	if err != nil {
		return nil, err
	}
	a := &xrayAssoc{pc: pc, in: dgram.NewQueue(0, 0), out: dgram.NewQueue(0, 0), done: make(chan struct{})}
	a.touch()
	go a.reader()
	go a.writer()
	return a, nil
}

// xrayAssoc is one UDP flow over a packet connection of the core.
type xrayAssoc struct {
	pc      net.PacketConn
	in, out *dgram.Queue
	done    chan struct{}
	once    sync.Once
	last    atomic.Int64
}

func (a *xrayAssoc) touch() { a.last.Store(time.Now().UnixNano()) }

func (a *xrayAssoc) Idle() time.Duration { return time.Since(time.Unix(0, a.last.Load())) }

func (a *xrayAssoc) Done() <-chan struct{} { return a.done }

func (a *xrayAssoc) Send(d dgram.Datagram) {
	select {
	case <-a.done:
		return
	default:
	}
	a.touch()
	a.out.Push(d)
}

func (a *xrayAssoc) Recv() (dgram.Datagram, error) {
	d, ok := a.in.Pop(nil)
	if !ok {
		return dgram.Datagram{}, io.EOF
	}
	return d, nil
}

func (a *xrayAssoc) Close() {
	a.once.Do(func() {
		close(a.done)
		a.out.Close()
		a.in.Close()
		_ = a.pc.Close()
	})
}

func (a *xrayAssoc) writer() {
	for {
		d, ok := a.out.Pop(a.done)
		if !ok {
			return
		}
		to := net.UDPAddrFromAddrPort(netip.AddrPortFrom(d.Addr.IP, d.Addr.Port))
		if _, err := a.pc.WriteTo(d.Data, to); err != nil {
			a.Close()
			return
		}
	}
}

func (a *xrayAssoc) reader() {
	buf := make([]byte, 65535)
	for {
		n, from, err := a.pc.ReadFrom(buf)
		if err != nil {
			a.Close()
			return
		}
		a.touch()
		d := dgram.Datagram{Data: append([]byte(nil), buf[:n]...)}
		if ua, ok := from.(*net.UDPAddr); ok {
			if ap := ua.AddrPort(); ap.IsValid() {
				d.Addr = proto.UDPDest{IP: ap.Addr().Unmap(), Port: ap.Port()}
			}
		}
		a.in.Push(d)
	}
}

// ---- ping and speed ----

// The endpoints of the xray profiles' ping and speed tests (variables so the tests can point them at local
// servers). Cloudflare's speed endpoints answer from anywhere, so no server of ours is needed.
var (
	xrayPingURL      = "https://www.gstatic.com/generate_204"
	xraySpeedDownURL = "https://speed.cloudflare.com/__down?bytes=%d"
	xraySpeedUpURL   = "https://speed.cloudflare.com/__up"
	// xrayTLS is the TLS config of the test requests (nil = system roots); tests set it to trust a local server.
	xrayTLS *tls.Config
)

const (
	xrayPingTries   = 3
	xrayPingTimeout = 6 * time.Second
	xrayPingBudget  = 20 * time.Second
	xrayDownBytes   = 25 << 20
	xrayUpBytes     = 10 << 20
)

// xrayClient is an HTTP client whose connections go through the core.
func xrayClient(in *xrun.Instance) (*http.Client, func()) {
	tr := &http.Transport{
		DialContext:         func(ctx context.Context, network, addr string) (net.Conn, error) { return in.Dial(ctx, network, addr) },
		TLSClientConfig:     xrayTLS,
		MaxIdleConnsPerHost: 1,
		ForceAttemptHTTP2:   false,
		TLSHandshakeTimeout: xrayPingTimeout,
	}
	return &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, tr.CloseIdleConnections
}

// warmPing fetches url once to open the connection through the proxy (not counted), then times n requests on that
// kept-alive connection: the figure is the round trip through the server to the ping page, like the "real delay" of
// v2rayNG and Hiddify, without the one-off TCP, TLS and transport handshakes of a new connection. It returns the good
// samples and the last error.
func warmPing(ctx context.Context, hc *http.Client, url string, n int) ([]float64, error) {
	if _, err := pingOnce(ctx, hc, url); err != nil {
		return nil, err
	}
	var ok []float64
	var lastErr error
	for range n {
		if ctx.Err() != nil {
			break
		}
		ms, err := pingOnce(ctx, hc, url)
		if err != nil {
			lastErr = err
			continue
		}
		ok = append(ok, ms)
	}
	return ok, lastErr
}

// xrayLatency is Latency for an xray profile: it starts a core and reports the median of warmPing (requests on one
// kept-alive connection through the proxy, after one that opens it).
func xrayLatency(p *profile, prot Protector) string {
	ctx, cancel := context.WithTimeout(context.Background(), xrayPingBudget)
	defer cancel()
	in, meta, err := startXray(ephemeral(p), prot, logger())
	if err != nil {
		return errJSON(err)
	}
	defer in.Close()
	hc, done := xrayClient(in)
	defer done()
	url := orStr(p.PingURL, xrayPingURL)
	ok, lastErr := warmPing(ctx, hc, url, xrayPingTries)
	addr := net.JoinHostPort(meta.Address, fmt.Sprint(meta.Port))
	out := map[string]any{"addr": addr, "ok": len(ok), "tries": xrayPingTries, "loss": 1 - float64(len(ok))/xrayPingTries}
	if len(ok) == 0 {
		out["ms"] = 0.0
		out["error"] = errText(lastErr, "no answer")
	} else {
		sort.Float64s(ok)
		out["ms"] = ok[len(ok)/2]
	}
	b, _ := json.Marshal(out)
	return string(b)
}

func errText(err error, def string) string {
	if err == nil {
		return def
	}
	return err.Error()
}

// ephemeral returns the profile with a loopback-free SOCKS inbound: the ephemeral cores of ping and speed need
// no fixed port or credentials.
func ephemeral(p *profile) *profile {
	q := *p
	q.ProxyListen, q.ProxyUser, q.ProxyPass = "", "", ""
	return &q
}

func pingOnce(ctx context.Context, hc *http.Client, url string) (float64, error) {
	ctx, cancel := context.WithTimeout(ctx, xrayPingTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, err
	}
	t0 := time.Now()
	resp, err := hc.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 500 {
		return 0, fmt.Errorf("the ping page answered HTTP %d", resp.StatusCode)
	}
	return float64(time.Since(t0).Microseconds()) / 1000, nil
}

// xraySpeed is SpeedTest for an xray profile: a core of its own, a download from and an upload to Cloudflare's
// speed endpoints through the proxy, each at most speedWindow, timing the steady part (after the first chunk).
func xraySpeed(ctx context.Context, p *profile, prot Protector) string {
	in, meta, err := startXray(ephemeral(p), prot, logger())
	if err != nil {
		return errJSON(err)
	}
	defer in.Close()
	hc, done := xrayClient(in)
	defer done()
	down, setup, err := speedDownload(ctx, hc, fmt.Sprintf(xraySpeedDownURL, xrayDownBytes))
	if err != nil {
		return errJSON(fmt.Errorf("download: %w", err))
	}
	up, err := speedUpload(ctx, hc, xraySpeedUpURL)
	if err != nil {
		return errJSON(fmt.Errorf("upload: %w", err))
	}
	b, _ := json.Marshal(map[string]any{"ok": true, "down_mbit": down, "up_mbit": up, "ms": setup, "carrier": "xray:" + meta.Protocol + "/" + meta.Transport})
	return string(b)
}

// speedDownload returns Mbit/s of the steady part and the time to the first byte in ms.
func speedDownload(ctx context.Context, hc *http.Client, url string) (mbit, setupMs float64, err error) {
	ctx, cancel := context.WithTimeout(ctx, speedWindow+8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, 0, err
	}
	t0 := time.Now()
	resp, err := hc.Do(req)
	if err != nil {
		return 0, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, 0, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	buf := make([]byte, 64<<10)
	var first time.Time
	var n, afterFirst int64
	for {
		m, rerr := resp.Body.Read(buf)
		if m > 0 {
			if first.IsZero() {
				first = time.Now()
				setupMs = float64(first.Sub(t0).Microseconds()) / 1000
			} else {
				afterFirst += int64(m)
			}
			n += int64(m)
		}
		if rerr != nil || (!first.IsZero() && time.Since(first) >= speedWindow) {
			break
		}
		if ctx.Err() != nil {
			break
		}
	}
	if first.IsZero() {
		if ctx.Err() != nil {
			return 0, 0, ctx.Err()
		}
		return 0, 0, errors.New("no data")
	}
	el := time.Since(first).Seconds()
	if el <= 0 || afterFirst == 0 {
		return 0, 0, errors.New("too little data to measure")
	}
	return float64(afterFirst) * 8 / 1e6 / el, setupMs, nil
}

// countingReader feeds zeros and records when the first chunk was taken and how much went.
type countingReader struct {
	left  int64
	first time.Time
	n     int64 // bytes taken after the first chunk
	last  time.Time
	win   time.Duration
}

func (r *countingReader) Read(b []byte) (int, error) {
	now := time.Now()
	if r.left <= 0 || (!r.first.IsZero() && now.Sub(r.first) >= r.win) {
		return 0, io.EOF
	}
	n := int(min(int64(len(b)), r.left, 32<<10))
	clear(b[:n])
	r.left -= int64(n)
	if r.first.IsZero() {
		r.first = now
	} else {
		r.n += int64(n)
		r.last = now
	}
	return n, nil
}

// speedUpload POSTs zeros for at most speedWindow; the rate is what the proxy took after the first chunk.
// (The socket's send buffer makes the first moments look faster than the link; the window is long enough
// for the rest to dominate.)
func speedUpload(ctx context.Context, hc *http.Client, url string) (float64, error) {
	ctx, cancel := context.WithTimeout(ctx, speedWindow+8*time.Second)
	defer cancel()
	cr := &countingReader{left: xrayUpBytes, win: speedWindow}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, cr)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := hc.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 400 {
		return 0, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	el := cr.last.Sub(cr.first).Seconds()
	if el <= 0 || cr.n == 0 {
		return 0, errors.New("too little data to measure")
	}
	return float64(cr.n) * 8 / 1e6 / el, nil
}
