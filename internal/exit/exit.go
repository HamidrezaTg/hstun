// Package exit is the side of the tunnel that serves the streams the entry
// opens: named forwards go to fixed local targets taken from this host's own
// config, and connect requests go through the SOCKS exit only if it is
// enabled. It works the same whether it dialed the carrier or accepted it.
package exit

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/hashicorp/yamux"

	"hstun/internal/config"
	"hstun/internal/mux"
	"hstun/internal/netx"
	"hstun/internal/proto"
)

type Exit struct {
	se      config.SocksExit
	maxStr  int
	targets map[string]string
	allow   map[int]bool
	idle    time.Duration
	dialer  net.Dialer
	lookup  func(ctx context.Context, host string) ([]net.IP, error)

	noProbe  bool         // refuse KindProbe streams
	active   atomic.Int64 // streams being served
	draining atomic.Bool  // refuse new streams (shutdown in progress)

	// Limits across sessions (SetLimits): concurrent streams per key and in
	// total, and the budget of bytes buffered for targets that do not read.
	maxPerKey, maxTotal int
	keyMu               sync.Mutex
	keyStreams          map[string]int
	capped              atomic.Int64 // streams refused by maxPerKey or maxTotal
	budget              *mux.Budget
	stall               time.Duration // a write to a target that makes no progress for this long ends the stream

	udpMode      int // proto.UDPNone, UDPDNS or UDPAll ([socks_exit] udp)
	udpMaxAssocs int // per key, 0 = no limit
	udpPPS       int // per key, 0 = no limit
	udpIdle      udpTimeouts
	udpMu        sync.Mutex
	udpKeys      map[string]*udpKey
}

// New builds the exit. maxStreams caps concurrent streams per session (0 = no
// cap): a compromised or buggy entry cannot make this host open unbounded
// outbound connections.
func New(forwards []config.Forward, se config.SocksExit, idle time.Duration, maxStreams int) *Exit {
	x := &Exit{
		se: se, idle: idle, maxStr: maxStreams,
		targets: map[string]string{},
		allow:   map[int]bool{},
		dialer:  net.Dialer{Timeout: 8 * time.Second, KeepAlive: netx.KeepAlive},
		udpMode: udpModeOf(se), udpIdle: defaultUDPTimeouts, udpKeys: map[string]*udpKey{},
		keyStreams: map[string]int{},
		maxPerKey:  DefaultMaxStreamsPerKey, maxTotal: capByFDs(DefaultMaxStreams, true),
		budget: mux.NewBudget(DefaultBufferTotal, DefaultBufferPerKey),
		stall:  DefaultWriteStall,
	}
	for _, f := range forwards {
		x.targets[f.Name] = f.Target
	}
	for _, p := range se.AllowPorts {
		x.allow[p] = true
	}
	x.lookup = func(ctx context.Context, h string) ([]net.IP, error) {
		addrs, err := net.DefaultResolver.LookupIPAddr(ctx, h)
		if err != nil {
			return nil, err
		}
		out := make([]net.IP, len(addrs))
		for i, a := range addrs {
			out[i] = a.IP
		}
		return out, nil
	}
	return x
}

// Defaults of the limits across sessions. They are sized for the installer's
// systemd unit (MemoryMax=512M, LimitNOFILE=8192): the total stream cap keeps
// target sockets at half the file descriptors, a key gets a quarter of the
// streams (so two keys cannot take them all), and the bytes buffered for
// targets that do not read stay under a third of the memory. Normal use never
// comes near them: an entry's session carries at most max_streams_per_session
// (256) streams, and buffers only fill when a target stops reading.
const (
	DefaultMaxStreams       = 4096
	DefaultMaxStreamsPerKey = 1024
	DefaultBufferTotal      = 160 << 20
	DefaultBufferPerKey     = 64 << 20
	DefaultWriteStall       = 2 * time.Minute
)

// Limits are the caps across the sessions of an exit (0 = default, <0 = off).
type Limits struct {
	MaxStreams       int           // concurrent streams, all keys
	MaxStreamsPerKey int           // concurrent streams of one key or user, all its sessions
	BufferTotal      int64         // bytes buffered for targets that do not read, all keys
	BufferPerKey     int64         // the same for one key or user
	WriteStall       time.Duration // a target write without progress for this long ends the stream
}

// SetLimits replaces the defaults. Call it before serving.
func (x *Exit) SetLimits(l Limits) {
	pick := func(v, def int) int {
		switch {
		case v < 0:
			return 0
		case v == 0:
			return def
		}
		return v
	}
	pick64 := func(v, def int64) int64 {
		switch {
		case v < 0:
			return 0
		case v == 0:
			return def
		}
		return v
	}
	x.maxTotal = capByFDs(pick(l.MaxStreams, DefaultMaxStreams), l.MaxStreams == 0)
	x.maxPerKey = pick(l.MaxStreamsPerKey, DefaultMaxStreamsPerKey)
	x.budget = mux.NewBudget(pick64(l.BufferTotal, DefaultBufferTotal), pick64(l.BufferPerKey, DefaultBufferPerKey))
	switch {
	case l.WriteStall < 0:
		x.stall = 0
	case l.WriteStall > 0:
		x.stall = l.WriteStall
	}
}

// capByFDs lowers the default total stream cap to half the file descriptor
// limit when that is smaller (a hand-made unit with a low LimitNOFILE); an
// explicit value is kept.
func capByFDs(n int, isDefault bool) int {
	if c := fdStreamCap(); isDefault && c > 0 && c < n {
		return max(c, 64)
	}
	return n
}

// Budget is the buffered-bytes budget (for stats and the refusal log).
func (x *Exit) Budget() *mux.Budget { return x.budget }

// MuxOptions are the session options an exit session of key needs (its share
// of the buffer budget), and the function to call when the session ended.
func (x *Exit) MuxOptions(key string) ([]mux.Option, func()) {
	rb, done := x.budget.Account(key)
	return []mux.Option{mux.WithRecvBudget(rb)}, done
}

// Capped counts the streams refused by the per-key or total stream cap.
func (x *Exit) Capped() int64 { return x.capped.Load() }

// takeStream reserves a stream slot for key across all its sessions.
func (x *Exit) takeStream(key string) bool {
	x.keyMu.Lock()
	defer x.keyMu.Unlock()
	if x.maxTotal > 0 && int(x.active.Load()) >= x.maxTotal {
		return false
	}
	if x.maxPerKey > 0 && x.keyStreams[key] >= x.maxPerKey {
		return false
	}
	x.keyStreams[key]++
	x.active.Add(1)
	return true
}

func (x *Exit) dropStream(key string) {
	x.keyMu.Lock()
	if x.keyStreams[key]--; x.keyStreams[key] <= 0 {
		delete(x.keyStreams, key)
	}
	x.active.Add(-1)
	x.keyMu.Unlock()
}

// Handle serves one stream the entry opened and closes it when done.
func (x *Exit) Handle(ctx context.Context, st net.Conn, onCaps func(string)) {
	x.handle(ctx, st, Session{OnCaps: onCaps})
}

func (x *Exit) handle(ctx context.Context, st net.Conn, sess Session) {
	onCaps := sess.OnCaps
	_ = st.SetReadDeadline(time.Now().Add(5 * time.Second))
	hdr, err := proto.ReadOpen(st)
	if err != nil {
		_ = st.Close()
		return
	}
	_ = st.SetReadDeadline(time.Time{})
	if hdr.Kind == proto.KindCaps {
		mux.HandleCaps(st, hdr, onCaps)
		return
	}
	if hdr.Kind == proto.KindProbe {
		x.serveProbe(st, hdr.Payload)
		return
	}
	if hdr.Kind == proto.KindUDP {
		x.serveUDP(ctx, st, hdr.Payload, sess.Key)
		return
	}
	var target net.Conn
	var code byte
	switch hdr.Kind {
	case proto.KindForward:
		addr, ok := x.targets[hdr.Payload]
		if !ok {
			code = proto.ReplyNotAllowed
			break
		}
		target, code = x.dial(ctx, addr)
	case proto.KindConnect:
		if !x.se.Enabled {
			code = proto.ReplyNotAllowed
			break
		}
		target, code = x.dialExit(ctx, hdr.Payload)
	default:
		code = proto.ReplyFailure
	}
	if target == nil {
		_ = proto.WriteReply(st, code)
		_ = st.Close()
		return
	}
	netx.Tune(target)
	if err := proto.WriteReply(st, proto.ReplyOK); err != nil {
		_ = target.Close()
		_ = st.Close()
		return
	}
	netx.PipeStall(st, target, x.idle, x.stall)
}

func (x *Exit) dial(ctx context.Context, addr string) (net.Conn, byte) {
	conn, err := x.dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, replyFor(err)
	}
	return conn, proto.ReplyOK
}

func replyFor(err error) byte {
	switch {
	case errors.Is(err, syscall.ECONNREFUSED):
		return proto.ReplyRefused
	case errors.Is(err, syscall.ENETUNREACH):
		return proto.ReplyNetUnreach
	case errors.Is(err, syscall.EHOSTUNREACH), netx.IsTimeout(err):
		return proto.ReplyHostUnreach
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return proto.ReplyHostUnreach
	}
	return proto.ReplyFailure
}

// dialExit resolves the host itself, refuses private destinations, and dials
// the resolved IP directly so a second DNS answer cannot redirect it.
func (x *Exit) dialExit(ctx context.Context, hostport string) (net.Conn, byte) {
	host, portStr, err := net.SplitHostPort(hostport)
	if err != nil {
		return nil, proto.ReplyFailure
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return nil, proto.ReplyFailure
	}
	if len(x.allow) > 0 && !x.allow[port] {
		return nil, proto.ReplyNotAllowed
	}
	if len(x.allow) == 0 && port == 25 {
		// mail relay: the classic abuse of an open exit; list 25 in allow_ports to permit it
		return nil, proto.ReplyNotAllowed
	}
	var ips []net.IP
	if ip := net.ParseIP(host); ip != nil {
		ips = []net.IP{ip}
	} else {
		rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if ips, err = x.lookup(rctx, host); err != nil || len(ips) == 0 {
			return nil, proto.ReplyHostUnreach
		}
	}
	var own []net.IP
	if x.se.DenyPrivate {
		own = ownAddrs()
	}
	// The entry gives up after 25 s and the user usually sooner: bound the total
	// time spent trying every address of a dead destination.
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	var last byte = proto.ReplyNotAllowed
	for _, ip := range ips {
		if x.se.DenyPrivate && forbidden(ip, own) {
			continue
		}
		conn, code := x.dial(ctx, net.JoinHostPort(ip.String(), portStr))
		if conn != nil {
			return conn, proto.ReplyOK
		}
		last = code
	}
	return nil, last
}

func ownAddrs() []net.IP {
	var out []net.IP
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if ipn, ok := a.(*net.IPNet); ok {
			out = append(out, ipn.IP)
		}
	}
	return out
}

// forbidden reports whether ip is loopback, private, link-local, multicast,
// unspecified, a carrier-grade NAT address, or one of this host's own
// addresses.
func forbidden(ip net.IP, own []net.IP) bool {
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() || ip.IsUnspecified() || ip.IsInterfaceLocalMulticast() {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		if v4[0] == 100 && v4[1]&0xC0 == 64 { // 100.64.0.0/10 (CGNAT, Tailscale)
			return true
		}
		if v4[0] == 0 || v4[0] >= 240 {
			return true
		}
	}
	// IPv6 forms that embed an IPv4 address must be judged by that address
	// (NAT64 64:ff9b::/96, 6to4 2002::/16), or private IPv4 hides behind them.
	if ip.To4() == nil && len(ip) == net.IPv6len {
		if ip[0] == 0x00 && ip[1] == 0x64 && ip[2] == 0xff && ip[3] == 0x9b && allZero(ip[4:12]) {
			if forbidden(net.IP(ip[12:16]), own) {
				return true
			}
		}
		if ip[0] == 0x20 && ip[1] == 0x02 && forbidden(net.IP(ip[2:6]), own) {
			return true
		}
	}
	if a, ok := netip.AddrFromSlice(ip); ok {
		a = a.Unmap()
		for _, p := range specialPurpose {
			if p.Contains(a) {
				return true
			}
		}
	}
	for _, o := range own {
		if o.Equal(ip) {
			return true
		}
	}
	return false
}

// specialPurpose are IANA special-purpose ranges not covered above that are
// never a public destination (audit F2 hardening): local-use NAT64, the IPv4
// forms that embed an address in ::/96 and ::ffff:0:0:0/96, Teredo (an IPv4
// address hidden inside), benchmarking, documentation, discard, ORCHID,
// site-local, IETF protocol assignments and the 6to4 relay anycast.
var specialPurpose = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range []string{
		"192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24",
		"::/96", "::ffff:0:0:0/96", "64:ff9b:1::/48", "100::/64", "2001::/32", "2001:2::/48", "2001:10::/28",
		"2001:20::/28", "2001:db8::/32", "3fff::/20", "fec0::/10",
	} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

func allZero(b []byte) bool {
	for _, v := range b {
		if v != 0 {
			return false
		}
	}
	return true
}

// SetProbe turns the measuring streams of `hstun probe` on or off (on by default).
func (x *Exit) SetProbe(on bool) { x.noProbe = !on }

// maxProbeBytes caps what one probe stream may move.
const maxProbeBytes = 64 << 20

// serveProbe answers a measuring stream. Only an authenticated entry can open one.
//
//	echo       send back everything received (latency, soak, size escalation)
//	source:N   send N bytes (download speed)
//	sink       read until the end, answer with the byte count (upload speed)
//	udpecho    datagram frames (proto/udp.go), each sent back unchanged (UDP round
//	           trip, jitter and loss inside the tunnel; the exit answers it itself,
//	           whatever its udp setting, and an exit before 0.8 refuses it)
func (x *Exit) serveProbe(st net.Conn, payload string) {
	defer st.Close()
	if x.noProbe {
		_ = proto.WriteReply(st, proto.ReplyNotAllowed)
		return
	}
	_ = st.SetDeadline(time.Now().Add(10 * time.Minute))
	switch {
	case payload == "echo":
		_ = proto.WriteReply(st, proto.ReplyOK)
		_, _ = io.Copy(st, io.LimitReader(st, maxProbeBytes))
	case strings.HasPrefix(payload, "source:"):
		n, err := strconv.ParseInt(strings.TrimPrefix(payload, "source:"), 10, 64)
		if err != nil || n < 1 || n > maxProbeBytes {
			_ = proto.WriteReply(st, proto.ReplyFailure)
			return
		}
		_ = proto.WriteReply(st, proto.ReplyOK)
		buf := make([]byte, 32<<10)
		for i := range buf {
			buf[i] = byte(i*7 + 13)
		}
		for n > 0 {
			k := min(int64(len(buf)), n)
			if _, err := st.Write(buf[:k]); err != nil {
				return
			}
			n -= k
		}
	case payload == proto.ProbeUDPEcho:
		_ = proto.WriteReply(st, proto.ReplyOK)
		r := io.LimitReader(st, maxProbeBytes)
		buf := make([]byte, proto.MaxUDPFrame)
		out := make([]byte, 0, 2048)
		for {
			d, p, err := proto.ReadUDPFrame(r, buf)
			if err != nil {
				return
			}
			fr, err := proto.AppendUDPFrame(out[:0], d, p)
			if err != nil {
				return
			}
			if _, err := st.Write(fr); err != nil {
				return
			}
		}
	case payload == "sink":
		_ = proto.WriteReply(st, proto.ReplyOK)
		got, _ := io.Copy(io.Discard, io.LimitReader(st, maxProbeBytes))
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], uint64(got))
		_, _ = st.Write(b[:])
	default:
		_ = proto.WriteReply(st, proto.ReplyFailure)
	}
}

// Active is the number of streams being served right now.
func (x *Exit) Active() int { return int(x.active.Load()) }

// Drain makes the exit refuse new streams; the ones being served carry on.
func (x *Exit) Drain() { x.draining.Store(true) }

// Serve accepts streams on the session until it ends.
func (x *Exit) Serve(ctx context.Context, ms *yamux.Session) error {
	return x.ServeLimited(ctx, ms, nil, nil)
}

// ServeLimited is Serve with a gate: when allow is not nil, a new stream is
// refused (reset) unless allow returns true. The server uses it for the
// per-key rate of new streams. onCaps hears the peer's capability announcement.
func (x *Exit) ServeLimited(ctx context.Context, ms *yamux.Session, allow func() bool, onCaps func(string)) error {
	return x.ServeSession(ctx, ms, Session{Allow: allow, OnCaps: onCaps})
}

// Session describes the peer of one carrier session.
type Session struct {
	// Allow, when not nil, gates every new stream (the per-key stream rate).
	Allow func() bool
	// OnCaps hears the peer's capability announcement.
	OnCaps func(string)
	// Key is what per-key UDP limits and stats count by (proto.ServerResult.LimitKey).
	Key string
}

// ServeSession accepts streams on the session until it ends.
func (x *Exit) ServeSession(ctx context.Context, ms *yamux.Session, sess Session) error {
	allow := sess.Allow
	var sem chan struct{}
	if x.maxStr > 0 {
		sem = make(chan struct{}, x.maxStr)
	}
	for {
		st, err := ms.AcceptStream()
		if err != nil {
			return err
		}
		if x.draining.Load() || (allow != nil && !allow()) {
			_ = st.Reset()
			continue
		}
		if sem != nil {
			select {
			case sem <- struct{}{}:
			default: // over the cap: refuse instead of queueing
				_ = st.Reset()
				continue
			}
		}
		if !x.takeStream(sess.Key) {
			if sem != nil {
				<-sem
			}
			x.capped.Add(1)
			_ = st.Reset()
			continue
		}
		go func() {
			defer x.dropStream(sess.Key)
			if sem != nil {
				defer func() { <-sem }()
			}
			// Nothing reads the stream after its handler: its buffer goes and its budget is given back.
			defer st.Discard()
			x.handle(ctx, mux.Stream{Stream: st}, sess)
		}()
	}
}
