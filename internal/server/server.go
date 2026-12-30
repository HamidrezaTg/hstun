// Package server is the listening side of the tunnel. It accepts
// authenticated carrier connections (WebSocket or HTTP) and then acts as the
// configured role on them:
//   - entry (reverse mode, default): opens the user-facing forward and SOCKS5
//     ports and carries each connection over a stream to the dialing client;
//   - exit (direct mode): serves the streams the dialing client opens, to fixed
//     local targets or through the SOCKS exit.
package server

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"hstun/internal/auth"
	"hstun/internal/carrier/httpmode"
	"hstun/internal/carrier/ws"
	"hstun/internal/cfprobe/responder"
	"hstun/internal/config"
	"hstun/internal/decoy"
	"hstun/internal/entry"
	"hstun/internal/exit"
	"hstun/internal/mux"
	"hstun/internal/netx"
	"hstun/internal/proto"
	"hstun/internal/seal"
	"hstun/internal/usage"
)

type Server struct {
	cfg  *config.ServerFile
	log  *slog.Logger
	kr   *auth.Keyring
	acc  *proto.Acceptor // the handshake (both versions, replay cache)
	hub  *entry.Hub
	fail *failLimiter
	cf   ranges
	// proxyHeader is the header that carries the real client IP when the TCP
	// peer is inside cf.
	proxyHeader string
	idle        time.Duration

	entry *entry.Entry // role entry
	exit  *exit.Exit   // role exit
	ctx   context.Context

	mainLn  net.Listener
	adminLn net.Listener

	httpSrv *httpmode.Server
	pre     *preAuth // connections still in TLS or their first request's headers

	certs   *certReloader // nil when serving plain HTTP behind a local proxy
	started time.Time

	drain    time.Duration // how long a stopping server lets streams finish
	draining atomic.Bool

	meter *usage.Meter // bytes per key or user and the data quota of users

	limitMu sync.Mutex
	limits  map[string]*keyLimit // per secret key or user (LimitKey); nil entries mean "no limit configured"

	// counters for /stats
	hsOK, hsFail atomic.Int64
	throttled    atomic.Int64 // streams refused by max_new_streams_per_sec_per_key
	lastThrottle atomic.Int64 // unix nanos of the last throttle log line
	lastBudget   atomic.Int64 // unix nanos of the last buffer-limit log line
}

// keyLimit is the shared budget of one secret key.
type keyLimit struct {
	rx, tx  *netx.Bucket // bytes per second received from / sent to the key's sessions
	streams *netx.Bucket // new streams per second (exit role)
}

func New(cfg *config.ServerFile, logger *slog.Logger) (*Server, error) {
	var keys [][]byte
	for _, p := range cfg.Server.SecretFiles {
		k, err := auth.LoadKeyFile(p)
		if err != nil {
			return nil, err
		}
		keys = append(keys, k)
	}
	kr, err := auth.NewKeyring(keys...)
	if err != nil {
		return nil, err
	}
	if len(cfg.Server.UserMasterFiles) > 0 {
		var masters [][]byte
		for _, p := range cfg.Server.UserMasterFiles {
			k, err := auth.LoadKeyFile(p)
			if err != nil {
				return nil, err
			}
			masters = append(masters, k)
		}
		if kr.Users, err = auth.NewUsers(masters, cfg.Server.UsersRevokedFile); err != nil {
			return nil, err
		}
		kr.Users.OnChange = func(err error, refusing bool) {
			switch {
			case refusing:
				logger.Error("users_revoked_file is missing or unreadable: refusing every user key until it is back (shared secrets still work)", "err", err)
			case err != nil:
				logger.Error("users_revoked_file does not parse: keeping the last good list", "err", err)
			default:
				logger.Info("users_revoked_file is readable again: user keys accepted")
			}
		}
		if p := kr.Users.Problem(); p != nil {
			logger.Error("users_revoked_file is missing or unreadable: refusing every user key until it is back (shared secrets still work)", "err", p)
		}
	}
	meter, merr := usage.New(usage.NewPolicies(cfg.Server.UsersFile), cfg.Server.UsageFile)
	if merr != nil {
		logger.Error("usage_file: starting the byte counters again", "err", merr)
	}
	if cfg.Server.UsersFile != "" {
		if pol := meter.Policies(); pol.Missing() {
			logger.Error("users_file does not exist: quotas and expiry overrides are not enforced until it does", "users_file", cfg.Server.UsersFile)
		}
	}
	if kr.Users != nil {
		kr.Users.Check = meter.Check
		kr.Users.Expiry = meter.ExpiryOverride
	}
	idle, _ := time.ParseDuration(cfg.Server.IdleTimeout)
	drain, _ := time.ParseDuration(cfg.Server.DrainTimeout)
	window, _ := time.ParseDuration(cfg.Server.HelloWindow) // 0 = the default
	s := &Server{
		drain:   drain,
		meter:   meter,
		limits:  map[string]*keyLimit{},
		cfg:     cfg,
		log:     logger,
		started: time.Now(),
		kr:      kr,
		acc:     proto.NewAcceptor(kr, proto.AcceptorConfig{MinProtocol: cfg.Server.MinProtocol, Window: window}),
		hub:     entry.NewHub(cfg.Server.MaxSessionsPerKey, cfg.Server.MaxStreamsPerSession),
		fail:    newFailLimiter(cfg.Server.AuthFailPerMinPerIP),
		idle:    idle,
		ctx:     context.Background(),
	}
	if cfg.Server.Role == config.RoleExit {
		s.exit = exit.New(cfg.Forward, cfg.SocksExit, idle, cfg.Server.MaxStreamsPerSession)
		s.exit.SetProbe(!cfg.Server.DisableProbe)
		s.exit.SetUDPLimits(cfg.Server.MaxUDPAssocsPerKey, cfg.Server.MaxUDPPPSPerKey)
		sec := &cfg.Server
		mb := func(v int) int64 {
			if v <= 0 {
				return int64(v) // 0 default, -1 off
			}
			return int64(v) << 20
		}
		s.exit.SetLimits(exit.Limits{
			MaxStreams: sec.MaxStreams, MaxStreamsPerKey: sec.MaxStreamsPerKey,
			BufferTotal: mb(sec.MaxBufferedMB), BufferPerKey: mb(sec.MaxBufferedMBPerKey),
		})
		s.exit.Budget().OnRefuse = func(key string, total bool) {
			now := time.Now().UnixNano()
			if last := s.lastBudget.Load(); now-last > int64(30*time.Second) && s.lastBudget.CompareAndSwap(last, now) {
				what := "max_buffered_mb_per_key"
				if total {
					what = "max_buffered_mb"
				}
				logger.Warn("buffer limit reached: resetting streams whose target does not read", "limit", what)
			}
		}
	} else {
		s.entry = entry.New(s.hub, logger, idle, cfg.Forward, cfg.Socks, cfg.Server.ForwardMaxConnsPerIP)
	}
	if cfg.Server.WSPath == config.DefaultWSPath || cfg.Server.HTTPPath == config.DefaultHTTPPath {
		logger.Warn("ws_path or http_path is still the default, which is public in the source repository; set your own paths")
	}
	switch cfg.Server.TrustProxy {
	case "cloudflare":
		if s.cf, err = loadRanges(cfg.Server.CFRangesFile); err != nil {
			return nil, err
		}
		s.proxyHeader = "CF-Connecting-IP"
	case "loopback":
		s.cf, s.proxyHeader = loopbackRanges(), "X-Real-IP"
	case "cloudflared":
		s.cf, s.proxyHeader = loopbackRanges(), "CF-Connecting-IP"
	}
	return s, nil
}

// mountCFProbe serves the `hstun cfprobe` responder under http_path + "/cfprobe/".
func (s *Server) mountCFProbe(mux *http.ServeMux) {
	var keys [][]byte
	if p := s.cfg.Server.CFProbeKeyFile; p != "" {
		k, err := auth.LoadKeyFile(p)
		if err != nil {
			s.log.Error("cfprobe_key_file unreadable: cfprobe stays off", "err", err)
			return
		}
		keys = [][]byte{k}
	} else {
		for _, p := range s.cfg.Server.SecretFiles {
			if k, err := auth.LoadKeyFile(p); err == nil {
				keys = append(keys, k)
			}
		}
	}
	prefix := s.cfg.Server.HTTPPath + "/cfprobe"
	mux.Handle(prefix+"/", responder.New(responder.Config{
		Prefix: prefix, Keys: keys, IP: s.clientIPOf, Allow: s.fail.allow, Fail: s.fail.fail,
	}))
	s.log.Info("cfprobe responder enabled", "prefix", "http_path/cfprobe")
}

func (s *Server) hasCarrier(name string) bool {
	for _, c := range s.cfg.Server.Carriers {
		if c == name {
			return true
		}
	}
	return false
}

// Listen binds every listener, so a busy port is reported before serving.
func (s *Server) Listen() error {
	var tc *tls.Config // nil: plain HTTP on loopback behind a local proxy (trust_proxy = "loopback")
	if s.cfg.Server.TLSCert != "" {
		certs, err := newCertReloader(s.cfg.Server.TLSCert, s.cfg.Server.TLSKey, s.log, certCheckEvery)
		if err != nil {
			return err
		}
		s.certs = certs
		tc = &tls.Config{
			GetCertificate: certs.get, // a renewed certificate is picked up without a restart
			MinVersion:     tls.VersionTLS12,
			// h2 for the http carrier and the decoy (net/http serves both); a client that
			// offers only http/1.1 (the ws carrier, older clients) gets http/1.1 as before.
			NextProtos: []string{"h2", "http/1.1"},
		}
	}
	raw, err := net.Listen("tcp", s.cfg.Server.Listen)
	if err != nil {
		return err
	}
	guard, err := newGuardListener(raw, s.cfg.Server.AllowFrom, s.cfg.Server.MaxConnsPerIP, s.cf)
	if err != nil {
		_ = raw.Close()
		return err
	}
	lim := netx.NewLimitListener(netx.TunedListener{Listener: guard}, s.cfg.Server.MaxConns)
	// TLS and the first headers share one 10 s window, one source may have only
	// so many in that state, and a full max_conns closes the oldest slow one.
	s.pre = newPreAuth(maxPreAuthPerSource, s.cf)
	lim.OnFull = s.pre.evictOldest
	pl := preAuthListener{Listener: lim, p: s.pre}
	if tc != nil {
		s.mainLn = tls.NewListener(pl, tc)
	} else {
		s.mainLn = pl
	}

	if s.entry != nil {
		if err := s.entry.Listen(); err != nil {
			_ = s.mainLn.Close()
			return err
		}
	}
	if s.cfg.Server.AdminListen != "" {
		if s.adminLn, err = net.Listen("tcp", s.cfg.Server.AdminListen); err != nil {
			return fmt.Errorf("admin: %w", err)
		}
	}
	return nil
}

// Addr is the tunnel listener address.
func (s *Server) Addr() net.Addr { return s.mainLn.Addr() }

// ForwardAddr returns the address of a named forward listener (entry role).
func (s *Server) ForwardAddr(name string) net.Addr { return s.entry.ForwardAddr(name) }

// SocksAddr returns the SOCKS5 listener address, or nil (entry role).
func (s *Server) SocksAddr() net.Addr { return s.entry.SocksAddr() }

// Serve runs until ctx is cancelled.
func (s *Server) Serve(ctx context.Context) error {
	s.ctx = ctx
	stopMeter := make(chan struct{})
	meterDone := make(chan struct{})
	go func() {
		defer close(meterDone)
		s.meter.Run(stopMeter, time.Minute, func(err error) { s.log.Warn("usage_file: could not save the byte counters", "err", err) })
	}()
	if s.kr.Users != nil {
		go s.sweepUsers(ctx, 5*time.Second)
	}
	mux := http.NewServeMux()
	if s.hasCarrier("ws") {
		mux.Handle(s.cfg.Server.WSPath, ws.Handler(s.onWS))
	}
	if s.hasCarrier("http") {
		s.httpSrv = httpmode.NewServer(s.kr, httpmode.Hooks{
			OnSession: s.onHTTPSession,
			IP:        s.clientIPOf,
			Allow:     s.fail.allow,
			Fail:      s.fail.fail,
			Path:      s.cfg.Server.HTTPPath,
			Proto:     s.acc,
		}, s.log)
		mux.Handle(s.cfg.Server.HTTPPath+"/", http.StripPrefix(s.cfg.Server.HTTPPath, s.httpSrv.Handler()))
	}
	if s.cfg.Server.CFProbe {
		s.mountCFProbe(mux)
	}
	site, err := decoy.New(s.cfg.Server.DecoyDir, "")
	if err != nil {
		return fmt.Errorf("decoy: %w", err)
	}
	mux.Handle("/", site)
	if s.hasCarrier("http") {
		// The subtree pattern HTTPPath+"/" makes ServeMux answer a request for HTTPPath itself with a redirect, which tells a prober
		// the path is live. The exact path goes to the site like any unknown URL.
		mux.Handle(s.cfg.Server.HTTPPath, site)
	}
	srv := &http.Server{
		// every NotFound below (rejected tunnel requests too) answers with the site's own 404 page
		Handler:           site.Wrap(mux),
		ReadHeaderTimeout: 10 * time.Second,
		// ReadTimeout also bounds the TLS handshake (net/http applies it there);
		// without it a silent TCP connection could hold a slot forever. A
		// hijacked websocket gets its deadlines cleared by net/http.
		ReadTimeout:    20 * time.Second,
		WriteTimeout:   20 * time.Second,
		MaxHeaderBytes: 8 << 10,
		IdleTimeout:    120 * time.Second,
		ErrorLog:       log.New(io.Discard, "", 0),
		ConnState:      s.pre.connState,
	}
	var wg sync.WaitGroup
	run := func(f func()) { wg.Add(1); go func() { defer wg.Done(); f() }() }

	run(func() {
		if err := srv.Serve(s.mainLn); err != nil && !errors.Is(err, http.ErrServerClosed) && !s.draining.Load() {
			s.log.Error("tunnel listener stopped", "err", err)
		}
	})
	if s.entry != nil {
		run(func() { s.entry.Serve(ctx) })
	}
	if s.adminLn != nil {
		run(func() {
			h := http.NewServeMux()
			h.HandleFunc("/stats", s.stats)
			h.HandleFunc("/usage", s.usageReport)
			as := &http.Server{Handler: h, ReadHeaderTimeout: 5 * time.Second}
			go func() { <-ctx.Done(); _ = as.Close() }()
			_ = as.Serve(s.adminLn)
		})
	}
	s.log.Info("server ready", "role", s.cfg.Server.Role, "tunnel", s.mainLn.Addr().String(), "carriers", s.cfg.Server.Carriers)
	<-ctx.Done()
	s.shutdown(srv)
	wg.Wait()
	close(stopMeter)
	<-meterDone // the last save, with the counters of the sessions that just closed
	return nil
}

// shutdown stops accepting new sessions and streams, lets the streams in flight
// finish for up to drain_timeout, then closes everything. The forward ports of
// an entry-role server close as soon as ctx is cancelled (entry.Serve).
func (s *Server) shutdown(srv *http.Server) {
	s.draining.Store(true)
	_ = s.mainLn.Close() // no new sessions or visitors; established carrier connections stay up
	if s.exit != nil {
		s.exit.Drain()
	}
	if n := s.active(); n > 0 && s.drain > 0 {
		s.log.Info("draining: waiting for streams to finish", "streams", n, "timeout", s.drain.String())
		if netx.WaitDrained(s.drain, s.active) {
			s.log.Info("drained")
		} else {
			s.log.Warn("drain timeout: closing with streams still open", "streams", s.active())
		}
	}
	_ = srv.Close()
	s.hub.CloseAll()
}

// sweepUsers closes the sessions of users that were revoked or whose key
// expired since they connected; a new handshake is refused for them anyway.
func (s *Server) sweepUsers(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		n := s.hub.CloseWhere(func(se *entry.Session) bool { return se.User != nil && s.kr.Users.Allowed(*se.User) != nil })
		if n > 0 {
			s.log.Info("closed sessions of revoked or expired users", "sessions", n)
		}
	}
}

// active is the number of streams in flight: open on a session, or being served by the exit.
func (s *Server) active() int {
	n := s.hub.ActiveStreams()
	if s.exit != nil && s.exit.Active() > n {
		n = s.exit.Active()
	}
	return n
}

// limitsFor returns the shared budget of a key or user, or nil when no limit
// applies. A user's own speed limit (in its token) replaces max_mbit_per_key.
func (s *Server) limitsFor(res *proto.ServerResult) *keyLimit {
	sec := &s.cfg.Server
	mbit := sec.MaxMbitPerKey
	if res.User != nil && res.User.Mbit > 0 {
		mbit = float64(res.User.Mbit)
	}
	if mbit <= 0 && sec.MaxNewStreamsPerSecPerKey <= 0 {
		return nil
	}
	id := res.LimitKey()
	s.limitMu.Lock()
	defer s.limitMu.Unlock()
	if kl, ok := s.limits[id]; ok {
		return kl
	}
	kl := &keyLimit{}
	if mbit > 0 {
		bps := mbit * 1e6 / 8
		burst := max(bps/4, 64<<10) // a quarter second, at least one big write
		kl.rx, kl.tx = netx.NewBucket(bps, burst), netx.NewBucket(bps, burst)
	}
	if n := sec.MaxNewStreamsPerSecPerKey; n > 0 {
		kl.streams = netx.NewBucket(float64(n), float64(max(2*n, 10)))
	}
	s.limits[id] = kl
	return kl
}

// streamGate is the per-key limit on new streams, or nil.
func (s *Server) streamGate(kl *keyLimit, name string) func() bool {
	if kl == nil || kl.streams == nil {
		return nil
	}
	return func() bool {
		if kl.streams.Allow() {
			return true
		}
		s.throttled.Add(1)
		now := time.Now().UnixNano()
		if last := s.lastThrottle.Load(); now-last > int64(30*time.Second) && s.lastThrottle.CompareAndSwap(last, now) {
			s.log.Warn("stream rate limit reached: refusing new streams", "name", name, "limit_per_sec", s.cfg.Server.MaxNewStreamsPerSecPerKey)
		}
		return false
	}
}

// usageReport is GET /usage on the admin listener: per user (and static key)
// the bytes of the current quota period, the quota, the period, last seen and
// the sessions open now.
func (s *Server) usageReport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"now": time.Now().Unix(), "users": s.meter.Report()})
}

// Usage is the byte counters (tests, tools).
func (s *Server) Usage() *usage.Meter { return s.meter }

func (s *Server) stats(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	out := map[string]any{
		"role":           s.cfg.Server.Role,
		"sessions":       s.hub.Snapshot(),
		"handshake_ok":   s.hsOK.Load(),
		"handshake_fail": s.hsFail.Load(),
		"uptime_seconds": int64(time.Since(s.started).Seconds()),
	}
	if s.pre != nil {
		out["preauth_conns"] = s.pre.count()
		out["preauth_refused"] = s.pre.refused.Load()
		out["preauth_evicted"] = s.pre.evicted.Load()
	}
	if s.certs != nil {
		out["cert_not_after"] = s.certs.expiry().UTC().Format(time.RFC3339)
	}
	if s.entry != nil {
		out["streams_opened"] = s.entry.Streams.Load()
		out["stream_errors"] = s.entry.StreamErr.Load()
		out["udp"] = s.entry.UDPStats()
	}
	if s.exit != nil {
		out["udp"] = s.exit.UDPStats()
		out["streams_active"] = s.exit.Active()
		out["streams_capped"] = s.exit.Capped()
		out["buffered_bytes"] = s.exit.Budget().Used()
		out["streams_buffer_reset"] = s.exit.Budget().Refused()
	}
	_ = json.NewEncoder(w).Encode(out)
}

// clientIPOf returns the real source IP: the proxy header (CF-Connecting-IP, or
// X-Real-IP behind a loopback proxy) only when the TCP peer is inside the
// trusted ranges, otherwise the peer itself.
func (s *Server) clientIPOf(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if s.cf != nil {
		if peer := net.ParseIP(host); peer != nil && s.cf.contains(peer) {
			hdr := s.proxyHeader
			if hdr == "" {
				hdr = "CF-Connecting-IP"
			}
			if real := net.ParseIP(r.Header.Get(hdr)); real != nil {
				return real.String()
			}
		}
	}
	return host
}

func (s *Server) onWS(c net.Conn, r *http.Request) {
	ip := s.clientIPOf(r)
	if !s.fail.allow(ip) {
		_ = c.Close()
		return
	}
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	res, err := s.acc.Handshake(c)
	if err != nil {
		s.hsFail.Add(1)
		if !errors.Is(err, proto.ErrReplay) && !errors.Is(err, proto.ErrKeyBusy) { // from a verified key holder: not a failed guess
			s.fail.fail(ip)
		}
		s.log.Warn("handshake failed", "ip", ip, "carrier", "ws", "reason", err.Error())
		time.Sleep(proto.RejectDelay())
		_ = c.Close()
		return
	}
	_ = c.SetDeadline(time.Time{})
	s.runSession(c, res, ip)
}

func (s *Server) onHTTPSession(c net.Conn, res *proto.ServerResult, ip string) {
	s.runSession(c, res, ip)
}

// runSession owns an authenticated carrier conn until the mux session ends.
func (s *Server) runSession(c net.Conn, res *proto.ServerResult, ip string) {
	carrierName := "ws"
	if res.Carrier == proto.CarrierHTTP {
		carrierName = "http"
	}
	c = usage.Wrap(c, s.meter.Session(res.LimitKey(), carrierName, s.cfg.Server.Listen))
	defer c.Close()
	kl := s.limitsFor(res)
	if kl != nil {
		c = netx.Throttle(c, kl.rx, kl.tx)
	}
	sealed, err := seal.Wrap(c, res.SessionKey, false)
	if err != nil {
		s.log.Error("seal setup failed", "err", err)
		return
	}
	sealed.SetPadding(orDefault(s.cfg.Server.Padding, seal.PadLight))
	var padSeen atomic.Bool
	var udpLevel atomic.Int32 // what the peer (an exit) announced about KindUDP streams
	var rtSeen atomic.Bool    // the peer (an entry) opened this session for realtime associations
	var sessRef atomic.Pointer[entry.Session]
	// Writes pass straight through unless the entry announces a realtime session:
	// then they are coalesced as on the entry's side (mux.CoalesceWindow).
	shaper := mux.NewShaper(sealed) // pads the first records of each stream once the peer agrees
	co := mux.NewCoalescer(shaper, 0)
	padding := orDefault(s.cfg.Server.Padding, seal.PadLight)
	onCaps := func(p string) {
		if proto.HasCap(p, proto.CapPadding) { // the peer announced that it reads padding
			sealed.SetPeerPadding(true)
			padSeen.Store(true)
		}
		shaper.SetActive(mux.VPadOn(p, padding))
		udpLevel.Store(int32(proto.UDPLevel(p)))
		if s.exit != nil && proto.HasCap(p, proto.CapRealtime) {
			co.SetWindow(mux.CoalesceWindow)
			rtSeen.Store(true)
			if sp := sessRef.Load(); sp != nil {
				sp.Realtime.Store(true) // shown in /stats
			}
		}
	}
	var mopts []mux.Option
	if res.Carrier == proto.CarrierHTTP {
		mopts = append(mopts, mux.SlowCarrier())
	}
	if s.exit != nil {
		// the key's share of the bytes buffered for targets that do not read
		bo, done := s.exit.MuxOptions(res.LimitKey())
		defer done()
		mopts = append(mopts, bo...)
	}
	ms, err := mux.Listener(co, 25*time.Second, mopts...)
	if err != nil {
		s.log.Error("mux setup failed", "err", err)
		return
	}
	sess := &entry.Session{Name: res.Name, KeyID: res.KeyID, LimitKey: res.LimitKey(), User: res.User, Carrier: res.Carrier, Proto: res.Version, IP: ip, Since: time.Now(), Mux: ms, Padding: padSeen.Load,
		UDP: func() int { return int(udpLevel.Load()) }}
	sessRef.Store(sess)
	if rtSeen.Load() {
		sess.Realtime.Store(true)
	}
	if err := s.hub.Add(sess); err != nil {
		s.log.Warn("session refused", "ip", ip, "name", res.Name, "err", err)
		_ = ms.Close()
		return
	}
	s.hsOK.Add(1)
	s.log.Info("session up", "name", res.Name, "ip", ip, "proto", res.Version, "role", s.cfg.Server.Role, "sessions", s.hub.Count())
	if s.exit != nil {
		mux.AnnounceCaps(ms, mux.WithVPad(s.exit.Caps(), padding))
	} else {
		mux.AnnounceCaps(ms, mux.WithVPad(proto.CapPadding, padding))
	}
	if s.exit != nil {
		go func() {
			_ = s.exit.ServeSession(s.ctx, ms, exit.Session{Allow: s.streamGate(kl, res.Name), OnCaps: onCaps, Key: res.LimitKey()})
		}()
	} else {
		go mux.Refuse(ms, onCaps)
	}
	<-ms.CloseChan()
	s.hub.Remove(sess)
	s.log.Info("session down", "name", res.Name, "sessions", s.hub.Count())
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

// UDPStats is the per-key UDP view of an exit-role server (nil for an entry).
func (s *Server) UDPStats() []exit.UDPStats {
	if s.exit == nil {
		return nil
	}
	return s.exit.UDPStats()
}

// Throttled is the number of streams refused by max_new_streams_per_sec_per_key.
func (s *Server) Throttled() int64 { return s.throttled.Load() }

// Sessions returns the number of live tunnel sessions.
func (s *Server) Sessions() int { return s.hub.Count() }

// HandshakeFailures counts refused handshakes (tests, stats).
func (s *Server) HandshakeFailures() int64 { return s.hsFail.Load() }

// SessionList describes the live sessions (for tests and tools).
func (s *Server) SessionList() []entry.SessionInfo { return s.hub.Snapshot() }

// OpenForTest opens a forward stream by name (entry role); for loopback tests.
func (s *Server) OpenForTest(name string) (net.Conn, byte, error) { return s.entry.OpenForTest(name) }
