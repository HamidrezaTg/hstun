// Package client is the dialing side of the tunnel. It opens a pool of
// authenticated carrier sessions to the server, keeps them alive, and acts as
// the configured role on them:
//   - exit (reverse mode, default): serves the streams the server opens, to
//     fixed local targets or through the SOCKS exit;
//   - entry (direct mode): owns the forward and SOCKS5 listeners and opens a
//     stream per user connection.
package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"hstun/internal/auth"
	"hstun/internal/carrier"
	"hstun/internal/carrier/httpmode"
	"hstun/internal/carrier/ws"
	"hstun/internal/config"
	"hstun/internal/dgram"
	"hstun/internal/entry"
	"hstun/internal/exit"
	"hstun/internal/mux"
	"hstun/internal/netx"
	"hstun/internal/proto"
	"hstun/internal/seal"
)

type Client struct {
	cfg  *config.ClientFile
	log  *slog.Logger
	key  []byte
	opts carrier.Options
	ping time.Duration
	idle time.Duration
	// stagger is the longest random delay before a non-first session's first dial.
	stagger time.Duration
	// drain is how long a stopping client lets the streams in flight finish (SetDrain changes it).
	drain atomic.Int64

	pick *picker
	// tuning is the chunk carrier's sizes (shared by every session).
	tuning *carrier.ChunkTuning

	endMu   sync.Mutex
	ends    map[string]int64 // session end reasons, counted
	lastEnd *sessionEnd

	// fresh counts sessions that are up and not being replaced; an exit-role session that is
	// being replaced still takes streams when this is zero (the replacement is not up yet).
	fresh atomic.Int32

	// rxBytes and txBytes count what the carrier sessions received and sent (sealed, on the wire side of the tunnel).
	rxBytes, txBytes atomic.Int64

	hub    *entry.Hub   // role entry
	entry  *entry.Entry // role entry
	shared bool         // hub and entry belong to a Front: Run does not serve them
	exit   *exit.Exit   // role exit

	clockOff atomic.Int64 // see SetClockOffset

	rt     rtState                // the realtime session (entry role, realtime.go)
	runCtx atomic.Pointer[runCtx] // set while Run runs
}

// Front is the user-facing side of an entry (the forward and SOCKS5 listeners and the hub of sessions). One Front can serve one
// Client after another, so the agent keeps its ports while it moves to another path of a subscription (see Options.Front).
type Front struct {
	hub   *entry.Hub
	entry *entry.Entry
}

// NewFront makes the listeners' side of an entry-role config; call Listen, then Serve it with a context of its own.
func NewFront(cfg *config.ClientFile, logger *slog.Logger) (*Front, error) {
	if cfg.Client.Role != config.RoleEntry {
		return nil, errors.New("client: a front needs the entry role")
	}
	idle, _ := time.ParseDuration(cfg.Client.IdleTimeout)
	hub := entry.NewHub(0, cfg.Client.MaxStreamsPerSession)
	return &Front{hub: hub, entry: entry.New(hub, logger, idle, cfg.Forward, cfg.Socks, cfg.Client.ForwardMaxConnsPerIP)}, nil
}

// Listen binds the listeners. Serve runs them until ctx ends and closes them.
func (f *Front) Listen() error                 { return f.entry.Listen() }
func (f *Front) Serve(ctx context.Context)     { f.entry.Serve(ctx) }
func (f *Front) SocksAddr() net.Addr           { return f.entry.SocksAddr() }
func (f *Front) ForwardAddr(n string) net.Addr { return f.entry.ForwardAddr(n) }

// Sessions is the number of live sessions on the front's hub.
func (f *Front) Sessions() int { return f.hub.Count() }

// Counts are the streams opened and failed through the front, in all.
func (f *Front) Counts() (opened, failed int64) {
	return f.entry.Streams.Load(), f.entry.StreamErr.Load()
}

// Options are the optional parts of NewWith.
type Options struct {
	// Front, when set, is the entry side this client serves instead of making its own: Run neither serves the listeners nor the
	// admin page (the owner of the Front does).
	Front *Front
}

func New(cfg *config.ClientFile, logger *slog.Logger) (*Client, error) {
	return NewWith(cfg, logger, Options{})
}

// NewWith is New with Options.
func NewWith(cfg *config.ClientFile, logger *slog.Logger, opt Options) (*Client, error) {
	var key []byte
	var err error
	if len(cfg.Client.Secret) > 0 {
		if len(cfg.Client.Secret) != auth.KeyLen {
			return nil, fmt.Errorf("client: secret must be %d bytes, got %d", auth.KeyLen, len(cfg.Client.Secret))
		}
		key = append([]byte(nil), cfg.Client.Secret...)
	} else if key, err = auth.LoadKeyFile(cfg.Client.SecretFile); err != nil {
		return nil, err
	}
	host, _, err := net.SplitHostPort(cfg.Client.Server)
	if err != nil {
		return nil, err
	}
	sni := cfg.Client.SNI
	if sni == "" {
		sni = host
	}
	tc, err := carrier.ClientTLS(sni, cfg.Client.TLSVerify, cfg.Client.CAFile, cfg.Client.SPKISHA256, cfg.Client.TLSMLKEM)
	if err != nil {
		return nil, err
	}
	if net.ParseIP(host) != nil && cfg.Client.SNI == "" {
		// Go sends no SNI for an IP literal, and some paths reset TLS without SNI
		// (seen on one real path: curl without SNI was reset, with SNI it worked).
		if cfg.Client.TLSVerify == "spki" {
			logger.Info("server is an IP address, so no TLS SNI is sent (normal with a pinned certificate)", "server", cfg.Client.Server)
		} else {
			logger.Warn("server is an IP address, so no TLS SNI is sent; if connections are reset right after connecting, set sni = \"some.hostname\"", "server", cfg.Client.Server)
		}
	}
	ping, _ := time.ParseDuration(cfg.Client.Ping)
	idle, _ := time.ParseDuration(cfg.Client.IdleTimeout)
	stagger, _ := time.ParseDuration(cfg.Client.DialStagger)
	drain, _ := time.ParseDuration(cfg.Client.DrainTimeout)
	echKeys, _ := carrier.ParseECH(cfg.Client.TLSECH) // the config check has accepted it
	reqRange, _ := config.ParseIntRange(cfg.Client.ChunkConnRequests, 1, 1000)
	ageRange, _ := config.ParseDurRange(cfg.Client.ChunkConnAge, 2*time.Second, 5*time.Minute)
	c := &Client{
		cfg: cfg, log: logger, key: key, ping: ping, idle: idle, stagger: stagger,
		opts: carrier.Options{
			Server: cfg.Client.Server, Edges: carrier.NewEdges(cfg.Client.Connect), SNI: sni,
			WSPath: cfg.Client.WSPath, HTTPPath: cfg.Client.HTTPPath, TLS: tc, UserAgent: cfg.Client.UserAgent,
			Fingerprint: cfg.Client.TLSFingerprint, Fragment: cfg.Client.TLSFragment, HTTP2: cfg.Client.HTTP2,
			ChunkUp:   cfg.Client.ChunkUpBytes,
			ChunkDown: cfg.Client.ChunkDownBytes, ChunkPar: cfg.Client.ChunkParallel,
			ChunkNoReuse: cfg.Client.ChunkReuse == "off", ChunkWarm: cfg.Client.ChunkWarm,
			ChunkConnRequests: reqRange, ChunkConnAge: ageRange, NewConns: cfg.Client.NewConnLimiter(), ChunkReuseGap: cfg.Client.ChunkReuseGap,
			SetupHold: setupHold(cfg.Client.SetupHold), ECH: echKeys,
		},
	}
	c.drain.Store(int64(drain))
	c.tuning = carrier.NewChunkTuning(min(orInt(cfg.Client.ChunkUpBytes, httpmode.DefaultChunkUp), 64<<10), min(orInt(cfg.Client.ChunkDownBytes, httpmode.DefaultChunkDown), 128<<10))
	c.opts.Tuning = c.tuning
	c.ends = map[string]int64{}
	if len(cfg.Client.Connect) > 0 {
		logger.Debug("dialing instead of the server name", "connect", strings.Join(cfg.Client.Connect, ","))
	}
	if f := cfg.Client.TLSFragment; f == "record" || f == "both" {
		logger.Warn("tls_fragment = \""+f+"\" broke a real path (the session came up, then no data moved); use \"tcp\" unless you tested this one", "tls_fragment", f)
	}
	order := []string{cfg.Client.Carrier}
	if cfg.Client.Carrier == "auto" {
		order = defaultAutoOrder
		if len(cfg.Client.AutoOrder) > 0 {
			order = cfg.Client.AutoOrder
		}
	}
	c.pick = newPicker(order, logger)
	if cfg.Client.Role == config.RoleEntry {
		if opt.Front != nil {
			c.hub, c.entry, c.shared = opt.Front.hub, opt.Front.entry, true
		} else {
			c.hub = entry.NewHub(0, cfg.Client.MaxStreamsPerSession)
			c.entry = entry.New(c.hub, logger, idle, cfg.Forward, cfg.Socks, cfg.Client.ForwardMaxConnsPerIP)
		}
		c.hub.SetRealtime(c.ensureRealtime)
	} else {
		c.exit = exit.New(cfg.Forward, cfg.SocksExit, idle, cfg.Client.MaxStreamsPerSession)
		c.exit.SetProbe(!cfg.Client.DisableProbe)
	}
	return c, nil
}

// Dial opens one stream to addr ("host:port") through the tunnel; the exit
// dials the target (its [socks_exit] must be enabled). Entry role only.
func (c *Client) Dial(ctx context.Context, addr string) (net.Conn, error) {
	if c.hub == nil {
		return nil, errors.New("client: Dial needs the entry role")
	}
	st, code, err := c.hub.OpenStream(ctx, proto.OpenHeader{Kind: proto.KindConnect, Payload: addr})
	if err != nil {
		c.entry.StreamErr.Add(1)
		return nil, err
	}
	if st == nil {
		c.entry.StreamErr.Add(1)
		return nil, fmt.Errorf("client: the exit refused %s (reply %d)", addr, code)
	}
	c.entry.Streams.Add(1)
	return st, nil
}

// OpenUDP opens one UDP association through the tunnel (entry role); the exit
// must have announced UDP (see UDPLevel). flags are proto.UDPFlagDNS / UDPFlagRealtime.
func (c *Client) OpenUDP(ctx context.Context, first proto.UDPDest, flags byte) (*dgram.Assoc, error) {
	if c.entry == nil {
		return nil, errors.New("client: OpenUDP needs the entry role")
	}
	return c.entry.OpenUDP(ctx, first, flags)
}

// IsRealtime says whether a UDP association to first would be opened as realtime
// (a call; the entry's rule, see internal/entry/realtime.go). Entry role only.
func (c *Client) IsRealtime(first proto.UDPDest) bool {
	return c.entry != nil && c.entry.IsRealtime(first)
}

// UDPLevel is what the exit announced about UDP: proto.UDPNone (an older exit, or
// udp off), UDPDNS (port 53 only) or UDPAll.
func (c *Client) UDPLevel() int {
	if c.hub == nil {
		return proto.UDPNone
	}
	return c.hub.UDPLevel()
}

// UDPStats are the entry's UDP counters (nil for the exit role).
func (c *Client) UDPStats() map[string]int64 {
	if c.entry == nil {
		return nil
	}
	return c.entry.UDPStats()
}

// helloName is what goes in the hello's name field: the user token for a
// per-user key, else the configured name.
func (c *Client) helloName() string {
	if c.cfg.Client.UserToken != "" {
		if t, err := auth.ParseUserTokenHex(c.cfg.Client.UserToken); err == nil {
			b := t.Bytes()
			return string(b[:])
		}
	}
	return c.cfg.Client.Name
}

// SetDrain changes how long a stopping client lets the streams in flight finish (0 = stop at once; the agent uses it when it
// leaves a path that does not work).
func (c *Client) SetDrain(d time.Duration) { c.drain.Store(int64(d)) }

// Reconnect closes every session so the slots dial again at once, as after a
// network change (Wi-Fi to mobile data) where old connections are dead but
// would take a keepalive timeout to notice.
func (c *Client) Reconnect() {
	if c.hub != nil {
		c.hub.CloseAll()
	}
}

// ChunkTuning is the chunk carrier's current sizes (shared by every session).
func (c *Client) ChunkTuning() *carrier.ChunkTuning { return c.tuning }

// SessionEnds counts the reasons sessions ended (see carrier.End*).
func (c *Client) SessionEnds() map[string]int64 {
	c.endMu.Lock()
	defer c.endMu.Unlock()
	out := make(map[string]int64, len(c.ends))
	for k, v := range c.ends {
		out[k] = v
	}
	return out
}

// Edges is the scored `connect` list (nil when the server name is dialed).
func (c *Client) Edges() *carrier.Edges { return c.opts.Edges }

// sessionEnd is the last session end, for /stats.
type sessionEnd struct {
	Slot    int       `json:"slot"`
	Carrier string    `json:"carrier"`
	At      time.Time `json:"at"`
	Lived   float64   `json:"lived_seconds"`
	carrier.EndInfo
	Err string `json:"err,omitempty"`
}

func (c *Client) noteEnd(e *sessionEnd) {
	c.endMu.Lock()
	c.ends[e.Reason]++
	c.lastEnd = e
	c.endMu.Unlock()
}

// LastEndError is the error text of the last session end ("" when none or it ended cleanly).
func (c *Client) LastEndError() string {
	c.endMu.Lock()
	defer c.endMu.Unlock()
	if c.lastEnd == nil {
		return ""
	}
	return c.lastEnd.Err
}

// Carrier is the carrier in use now (with carrier = "auto" it changes).
func (c *Client) Carrier() string { return currentName(c.pick) }

// ByteCounts returns the bytes the carrier sessions received (rx) and sent (tx) since the client was made, as the
// tunnel carried them (sealed and padded; the traffic of the apps plus the tunnel's own overhead).
func (c *Client) ByteCounts() (rx, tx int64) { return c.rxBytes.Load(), c.txBytes.Load() }

// StreamCounts returns the streams opened and the ones that failed (entry role).
func (c *Client) StreamCounts() (opened, failed int64) {
	if c.entry == nil {
		return 0, 0
	}
	return c.entry.Streams.Load(), c.entry.StreamErr.Load()
}

// SetDialer makes every tunnel socket run control before it connects and
// look the server up with resolver (either may be nil). Call it before Run.
func (c *Client) SetDialer(control func(network, address string, rc syscall.RawConn) error, resolver *net.Resolver) {
	c.opts.Control, c.opts.Resolver = control, resolver
}

// Listen binds the entry-role listeners (forwards, SOCKS5, admin) so a busy
// port is reported before running. It does nothing for the exit role.
func (c *Client) Listen() error {
	if c.entry == nil {
		return nil
	}
	return c.entry.Listen()
}

// ForwardAddr and SocksAddr expose the entry-role listeners (nil for exit).
func (c *Client) ForwardAddr(name string) net.Addr { return c.entry.ForwardAddr(name) }
func (c *Client) SocksAddr() net.Addr              { return c.entry.SocksAddr() }

// Sessions is the number of live carrier sessions (entry role), not counting the
// realtime session (RealtimeSessions).
func (c *Client) Sessions() int {
	if c.hub == nil {
		return 0
	}
	return c.hub.Count() - c.hub.RealtimeCount()
}

// Run starts `conns` independent slots and blocks until ctx is cancelled and
// the client has shut down. Cancelling ctx starts a graceful stop: the user
// ports close, no new session is dialed or stream accepted, the streams in
// flight get drain_timeout to finish, then the sessions are closed.
func (c *Client) Run(ctx context.Context) {
	hard, hardStop := context.WithCancel(context.Background())
	defer hardStop()
	c.runCtx.Store(&runCtx{soft: ctx, hard: hard})
	defer c.runCtx.Store(nil)
	var bg sync.WaitGroup
	defer bg.Wait()
	if c.entry != nil && !c.shared {
		bg.Add(1)
		go func() { defer bg.Done(); c.entry.Serve(ctx) }()
		if a := c.cfg.Client.AdminListen; a != "" {
			bg.Add(1)
			go func() { defer bg.Done(); c.serveAdmin(ctx, a) }()
		}
	}
	if c.pick.auto() {
		bg.Add(1)
		go func() { defer bg.Done(); c.probeLoop(ctx) }()
	}
	if e := c.opts.Edges; e != nil && e.Len() > 1 {
		bg.Add(1)
		go func() { defer bg.Done(); c.edgeLoop(ctx) }()
	}
	bg.Add(1)
	go func() {
		defer bg.Done()
		select {
		case <-ctx.Done():
			c.drainStreams()
			hardStop()
		case <-hard.Done():
		}
	}()
	done := make(chan struct{}, c.cfg.Client.Conns)
	for i := 0; i < c.cfg.Client.Conns; i++ {
		go func(i int) {
			c.slot(ctx, hard, i)
			done <- struct{}{}
		}(i)
	}
	for i := 0; i < c.cfg.Client.Conns; i++ {
		<-done
	}
}

// active is the number of streams in flight.
func (c *Client) active() int {
	if c.exit != nil {
		return c.exit.Active()
	}
	return c.hub.ActiveStreams()
}

// drainStreams refuses new streams and waits (at most drain_timeout) for the
// ones in flight.
func (c *Client) drainStreams() {
	if c.exit != nil {
		c.exit.Drain()
	}
	n := c.active()
	drain := time.Duration(c.drain.Load())
	if n == 0 || drain <= 0 {
		return
	}
	c.log.Info("draining: waiting for streams to finish", "streams", n, "timeout", drain.String())
	if netx.WaitDrained(drain, c.active) {
		c.log.Info("drained")
	} else {
		c.log.Warn("drain timeout: closing with streams still open", "streams", c.active())
	}
}

// slot keeps one carrier session alive, reconnecting with jittered backoff.
//
// ctx ends the loop (a stop was requested); hard ends the running session, which
// is later than ctx so streams in flight can drain.
func (c *Client) slot(ctx, hard context.Context, i int) {
	if d := staggerDelay(c.stagger, i); d > 0 {
		select {
		case <-ctx.Done():
			return
		case <-time.After(d):
		}
	}
	backoff := time.Second
	for ctx.Err() == nil {
		start := time.Now()
		name, _ := c.pick.current()
		res, err := c.session(hard, i, name)
		up := res.up
		if ctx.Err() != nil {
			return
		}
		end := &sessionEnd{Slot: i, Carrier: name, At: time.Now(), Lived: time.Since(start).Seconds(), EndInfo: res.end}
		if err != nil {
			end.Err = err.Error()
		}
		c.noteEnd(end)
		if errors.Is(err, errRotated) { // planned replacement of an old session: dial the next at once
			backoff = time.Second
			select {
			case <-ctx.Done():
				return
			case <-time.After(200 * time.Millisecond):
			}
			continue
		}
		switched := false
		// A persistent carrier (ws, http) whose session came up and died soon after,
		// in the middle of moving data, met a path that cuts long connections (a CDN
		// from Iran): go straight to chunk instead of trying the next one in turn.
		if c.pick.auto() && up && name != "chunk" && res.end.Reason != carrier.EndCarrier && time.Since(start) < autoCutWindow && res.moved >= autoCutBytes {
			switched = c.pick.cut(name)
		}
		// A carrier counts as working only after its session stayed up for autoSoak (the
		// session reports that itself); one that dies sooner counts against it.
		if !switched && c.pick.auto() && (!up || time.Since(start) < autoSoak()) {
			switched = c.pick.report(name, false)
		}
		if switched {
			backoff = time.Second // fresh start on the new carrier
		}
		if time.Since(start) > time.Minute {
			backoff = time.Second // it was healthy for a while
		}
		wait := backoff/2 + time.Duration(rand.Int64N(int64(backoff)))
		args := []any{"slot", i, "carrier", name, "reason", end.Reason}
		if end.Cause != "" {
			args = append(args, "cause", end.Cause, "shrunk", end.Shrunk)
		}
		if name == "chunk" {
			st := c.tuning.Stats()
			args = append(args, "chunk_up", st.Up, "chunk_down", st.Down)
		}
		if e := c.opts.Edges; e != nil {
			args = append(args, "edge", e.Pick())
		}
		args = append(args, "lived", time.Since(start).Round(time.Second).String(), "err", errString(err), "retry_in", wait.Round(time.Millisecond))
		c.log.Warn("session ended", args...)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		if backoff < 30*time.Second {
			backoff *= 2
		}
	}
}

// drainSettle is how long a replaced session is kept before it may be closed for having no streams.
const drainSettle = 3 * time.Second

// errRotated is what session returns when it ended the old session on purpose.
var errRotated = errors.New("session rotated")

// sessionAge is how long the next session on this carrier should live (0 = for ever).
func (c *Client) sessionAge(carrierName string) time.Duration {
	v := c.cfg.Client.SessionAge
	if v == "off" || carrierName == "chunk" || c.cfg.Client.Conns < 2 {
		return 0
	}
	if v == "" || v == "auto" {
		return 10*time.Minute + time.Duration(rand.Int64N(int64(30*time.Minute)))
	}
	d, _ := time.ParseDuration(v)
	return time.Duration(float64(d) * (0.75 + 0.5*rand.Float64()))
}

// staggerDelay is how long slot i waits before its first dial: nothing for
// slot 0 or when staggering is off, otherwise a random time in [max/4, max].
// It only spreads connection set-up; it does not touch traffic timing.
func staggerDelay(max time.Duration, slot int) time.Duration {
	if slot == 0 || max <= 0 {
		return 0
	}
	lo := max / 4
	return lo + time.Duration(rand.Int64N(int64(max-lo)+1))
}

func errString(err error) string {
	if err == nil {
		return "closed"
	}
	return err.Error()
}

// counted is the sealed carrier conn with a byte count (what the session moved).
type counted struct {
	seal.Conn
	n       *atomic.Int64
	timeout *atomic.Bool  // a read timed out: nothing arrived for mux.ReadIdle
	rx, tx  *atomic.Int64 // the client's totals: sealed bytes received and sent over every session
}

func (c counted) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.n.Add(int64(n))
	c.rx.Add(int64(n))
	if err != nil && netx.IsTimeout(err) {
		c.timeout.Store(true)
	}
	return n, err
}

func (c counted) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	c.n.Add(int64(n))
	c.tx.Add(int64(n))
	return n, err
}

// dialCarrier opens one carrier session, runs the handshake and seals the
// stream with the session key. raw is the carrier conn under the seal.
func (c *Client) dialCarrier(ctx context.Context, name string) (seal.Conn, error) {
	s, _, _, err := c.dialCarrierRaw(ctx, name)
	return s, err
}

// dialCarrierRaw also returns the handshake version that was used.
func (c *Client) dialCarrierRaw(ctx context.Context, name string) (seal.Conn, net.Conn, int, error) {
	s, raw, v, err := c.dialCarrierOnce(ctx, name)
	if err != nil {
		// the errors carry the dialed URL, whose path is a secret (see redact.go)
		return nil, nil, 0, redactErr(err, c.opts.WSPath, c.opts.HTTPPath)
	}
	return s, raw, v, nil
}

// dialVersion is one dial with a hello of the given version; skew shifts the hello's
// timestamp and tap, when set, collects the Date header of the exit's answer.
func (c *Client) dialVersion(ctx context.Context, name string, ver int, skew time.Duration, tap *dateTap) (seal.Conn, net.Conn, int, error) {
	dctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var conn net.Conn
	var sk []byte
	var err error
	opts := c.opts
	opts.Chunk = name == "chunk"
	opts.Hello = carrier.HelloOptions{Version: ver, Key: c.helloKey()}
	opts.Hello.Now = func() time.Time { return c.localNow().Add(skew) }
	if tap != nil {
		opts.Hello.OnDate = tap.observe
	}
	if name == "http" || name == "chunk" {
		conn, sk, err = httpmode.Dial(dctx, opts, c.key, c.helloName())
		if err != nil {
			return nil, nil, 0, err
		}
	} else {
		if conn, err = ws.Dial(dctx, opts); err != nil {
			return nil, nil, 0, err
		}
		_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
		res, err := proto.ClientHandshakeConfig(conn, c.key, proto.ClientConfig{Carrier: proto.CarrierWS, Name: c.helloName(), Version: ver, HelloKey: opts.Hello.Key, Now: opts.Hello.Now})
		if err != nil {
			_ = conn.Close()
			return nil, nil, 0, fmt.Errorf("handshake: %w", err)
		}
		_ = conn.SetDeadline(time.Time{})
		sk = res.SessionKey
	}
	sealed, err := seal.Wrap(conn, sk, true)
	if err != nil {
		_ = conn.Close()
		return nil, nil, 0, err
	}
	pad := c.cfg.Client.Padding
	if pad == "" {
		pad = seal.PadLight
	}
	sealed.SetPadding(pad)
	return sealed, conn, ver, nil
}

// sessResult is what one session run reports to its slot.
type sessResult struct {
	up    bool            // the session got established
	moved int64           // bytes it carried (both directions, sealed)
	end   carrier.EndInfo // why it ended
}

// session runs one carrier session on the carrier the picker named.
func (c *Client) session(ctx context.Context, slot int, name string) (res sessResult, err error) {
	_, changed := c.pick.current()
	sealed, raw, hv, err := c.dialCarrierRaw(ctx, name)
	if err != nil {
		res.end.Reason = carrier.EndDialFailed
		return res, err
	}
	var moved atomic.Int64
	var timedOut atomic.Bool
	shaper := mux.NewShaper(sealed) // pads the first records of each stream once the peer agrees
	conn := counted{Conn: shaper, n: &moved, timeout: &timedOut, rx: &c.rxBytes, tx: &c.txBytes}
	var mopts []mux.Option
	if carrierID(name) == proto.CarrierHTTP {
		mopts = append(mopts, mux.SlowCarrier())
	}
	if c.exit != nil {
		// bound what the entry can make this exit buffer for targets that do not read
		bo, done := c.exit.MuxOptions("entry")
		defer done()
		mopts = append(mopts, bo...)
	}
	ms, err := mux.Dialer(conn, c.ping, mopts...)
	if err != nil {
		_ = conn.Close()
		res.end.Reason = carrier.EndDialFailed
		return res, err
	}
	res.up = true
	var why atomic.Pointer[string] // set when this side ends the session on purpose
	endOn := func(r string) { why.CompareAndSwap(nil, &r); _ = ms.Close() }
	// finish fills in why the session ended: on purpose here, or what the carrier saw.
	finish := func() {
		res.moved = moved.Load()
		if r := why.Load(); r != nil {
			res.end.Reason = *r
			return
		}
		if en, ok := raw.(carrier.Ender); ok {
			res.end = en.EndInfo(4 * time.Second)
		}
		if res.end.Reason == "" || res.end.Reason == carrier.EndClosed {
			res.end.Reason = carrier.EndClosed
			if timedOut.Load() {
				res.end.Reason = carrier.EndKeepalive
			}
		}
	}
	role := c.cfg.Client.Role
	args := []any{"slot", slot, "carrier", name, "role", role, "proto", hv}
	if e := c.opts.Edges; e != nil {
		args = append(args, "edge", e.Pick())
	}
	c.log.Info("session up", args...)
	go func() {
		select {
		case <-ctx.Done():
			endOn(carrier.EndStopped)
		case <-changed: // a better (or another) carrier was chosen: end this session so the slot redials on it
			endOn(carrier.EndCarrier)
		case <-ms.CloseChan():
		}
	}()
	if c.pick.auto() {
		go func() { // the carrier counts as working once the session has stayed up
			t := time.NewTimer(autoSoak())
			defer t.Stop()
			select {
			case <-t.C:
				if !ms.IsClosed() {
					c.pick.report(name, true)
				}
			case <-ms.CloseChan():
			}
		}()
	}
	var draining atomic.Bool
	var counted atomic.Bool // this session is included in c.fresh
	c.fresh.Add(1)
	counted.Store(true)
	leave := func() {
		if counted.CompareAndSwap(true, false) {
			c.fresh.Add(-1)
		}
	}
	defer leave()
	var sessRef atomic.Pointer[entry.Session] // the hub entry of an entry-role session
	var udpLevel atomic.Int32                 // what the peer (an exit) announced about KindUDP streams
	onCaps := func(p string) {
		if proto.HasCap(p, proto.CapPadding) { // the peer announced that it reads padding
			conn.SetPeerPadding(true)
		}
		shaper.SetActive(mux.VPadOn(p, c.cfg.Client.Padding))
		udpLevel.Store(int32(proto.UDPLevel(p)))
	}
	if c.exit != nil {
		mux.AnnounceCaps(ms, mux.WithVPad(c.exit.Caps(), c.cfg.Client.Padding))
	} else {
		mux.AnnounceCaps(ms, mux.WithVPad(proto.CapPadding, c.cfg.Client.Padding))
	}
	done := make(chan error, 1)
	go func() {
		if c.exit != nil {
			done <- c.exit.ServeSession(ctx, ms, exit.Session{Allow: func() bool { return !draining.Load() || c.fresh.Load() == 0 }, OnCaps: onCaps, Key: "entry"})
			return
		}
		sess := &entry.Session{
			Name: c.cfg.Client.Name, Carrier: carrierID(name),
			IP: c.cfg.Client.Server, Since: time.Now(), Mux: ms,
			UDP: func() int { return int(udpLevel.Load()) },
		}
		if err := c.hub.Add(sess); err != nil {
			done <- err
			return
		}
		defer c.hub.Remove(sess)
		sessRef.Store(sess)
		// An entry never serves streams; refuse any the server opens.
		mux.Refuse(ms, onCaps)
		done <- errors.New("session closed")
	}()
	var rotate <-chan time.Time
	if age := c.sessionAge(name); age > 0 {
		t := time.NewTimer(age)
		defer t.Stop()
		rotate = t.C
	}
	select {
	case err := <-done:
		_ = conn.Close()
		finish()
		return res, err
	case <-rotate:
	}
	// Planned replacement: stop taking new streams here, let the ones running finish.
	c.log.Info("replacing an old session", "slot", slot, "carrier", name)
	draining.Store(true)
	leave()
	if s := sessRef.Load(); s != nil {
		s.Draining.Store(true) // the hub stops picking it for new streams
	}
	go func() {
		// A stream that was being opened when the flag went up is not counted yet: wait
		// before believing "no streams" (opening takes milliseconds, this is generous).
		select {
		case <-time.After(drainSettle):
		case <-ms.CloseChan():
		}
		grace := time.NewTimer(2 * time.Minute)
		defer grace.Stop()
		for ms.NumStreams() > 0 {
			select {
			case <-grace.C:
				_ = ms.Close()
			case <-ms.CloseChan():
			case <-time.After(500 * time.Millisecond):
				continue
			}
			break
		}
		_ = ms.Close()
		<-done
		_ = conn.Close()
	}()
	res.moved = moved.Load()
	res.end.Reason = carrier.EndRotated
	return res, errRotated
}

// edgeProbeEvery is how often the `connect` addresses not in use are tried
// (one TLS handshake each), so the client can move to a clearly faster one and
// knows where to go when the current one fails. A variable: tests shorten it.
var edgeProbeEvery = 5 * time.Minute

// edgeLoop probes the other `connect` addresses now and then.
func (c *Client) edgeLoop(ctx context.Context) {
	t := time.NewTicker(edgeProbeEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		for _, a := range c.opts.Edges.Others() {
			d, err := c.handshakeTo(ctx, a)
			if ctx.Err() != nil {
				return
			}
			c.opts.Edges.Probed(a, d, err)
		}
	}
}

// handshakeTo dials addr and runs the TLS handshake the carriers use (same
// SNI and fingerprint), then closes. It returns the time both took.
func (c *Client) handshakeTo(ctx context.Context, addr string) (time.Duration, error) {
	d := c.opts.NetDialer(5*time.Second, 0)
	t0 := time.Now()
	raw, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return 0, err
	}
	defer raw.Close()
	hctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	tc, err := c.opts.Handshake(hctx, raw)
	if err != nil {
		return 0, err
	}
	_ = tc.Close()
	return time.Since(t0), nil
}

// probeLoop, while the client sits on a carrier that is not the first choice,
// tries the better ones now and then (a full handshake, then closes) and moves
// back as soon as one works.
func (c *Client) probeLoop(ctx context.Context) {
	t := time.NewTicker(autoProbeEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		for _, name := range c.pick.better() {
			conn, err := c.dialCarrier(ctx, name)
			if err != nil {
				c.log.Debug("probe failed", "carrier", name, "err", err)
				continue
			}
			_ = conn.Close()
			c.pick.promote(name)
			break
		}
	}
}

func carrierID(name string) byte {
	if name == "http" || name == "chunk" {
		return proto.CarrierHTTP
	}
	return proto.CarrierWS
}

func (c *Client) serveAdmin(ctx context.Context, addr string) {
	l, err := net.Listen("tcp", addr)
	if err != nil {
		c.log.Error("admin listen failed", "err", err)
		return
	}
	h := http.NewServeMux()
	h.HandleFunc("/stats", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(c.stats())
	})
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 5 * time.Second}
	go func() { <-ctx.Done(); _ = srv.Close() }()
	_ = srv.Serve(l)
}

// EdgeStats is what the live tunnel moved through each `connect` address (nil when the server name is dialed).
func (c *Client) EdgeStats() []carrier.EdgeStat {
	list, _ := c.opts.Edges.Stats()
	return list
}

// Stats is the /stats document of an entry-role client.
func (c *Client) Stats() map[string]any { return c.stats() }

// stats is the /stats document of an entry-role client.
func (c *Client) stats() map[string]any {
	m := map[string]any{
		"role":           c.cfg.Client.Role,
		"sessions":       c.hub.Snapshot(),
		"streams_opened": c.entry.Streams.Load(),
		"stream_errors":  c.entry.StreamErr.Load(),
		"carrier_mode":   c.cfg.Client.Carrier,
		"carrier":        currentName(c.pick),
		"session_ends":   c.SessionEnds(),
		"udp":            c.entry.UDPStats(),
	}
	c.endMu.Lock()
	if c.lastEnd != nil {
		m["last_session_end"] = *c.lastEnd
	}
	c.endMu.Unlock()
	if c.cfg.Client.Carrier == "chunk" || c.pick.has("chunk") {
		m["chunk"] = c.tuning.Stats()
	}
	if e := c.opts.Edges; e != nil {
		list, sw := e.Stats()
		m["edges"] = list
		m["edge_switches"] = sw
		for _, x := range list {
			if x.InUse {
				m["edge"] = x.Addr
				m["edge_score_ms"] = x.Score
			}
		}
	}
	return m
}

// OpenForTest opens a forward stream by name (entry role); for loopback tests.
func (c *Client) OpenForTest(name string) (net.Conn, byte, error) { return c.entry.OpenForTest(name) }

func currentName(p *picker) string { n, _ := p.current(); return n }

func orInt(v, def int) int {
	if v <= 0 {
		return def
	}
	return v
}

// setupHold parses setup_hold ("" = the 3 ms default, "0s" = off); the config check has seen it.
func setupHold(s string) time.Duration {
	if s == "" {
		return 3 * time.Millisecond
	}
	d, _ := time.ParseDuration(s)
	return d
}
