package exit

import (
	"context"
	"net"
	"net/netip"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"hstun/internal/config"
	"hstun/internal/dgram"
	"hstun/internal/netx"
	"hstun/internal/proto"
)

// UDP through the SOCKS exit: one KindUDP stream is one association, served by
// one UDP socket on this host. The socket is not connected, so its public source
// port stays the same for every destination (STUN and ICE rely on that); replies
// are only accepted from destinations the association has sent to.

// udpTimeouts are the idle timeouts: DNS-only associations, others, realtime.
type udpTimeouts struct{ dns, normal, realtime time.Duration }

var defaultUDPTimeouts = udpTimeouts{dns: 10 * time.Second, normal: 60 * time.Second, realtime: 5 * time.Minute}

const (
	// maxUDPDests caps the destinations one association may talk to.
	maxUDPDests = 256
	// udpNameTTL is how long a resolved (or refused) destination name is kept.
	udpNameTTL = time.Minute
)

// udpKey is the UDP state of one key or user (the session's LimitKey).
type udpKey struct {
	c       dgram.Counters
	assocs  atomic.Int64 // opened in total
	active  atomic.Int64 // open now
	refused atomic.Int64 // association opens refused (policy or limits)
	denied  atomic.Int64 // datagrams dropped by the policy or the packet rate
	pps     *netx.Bucket // datagrams sent out per second (nil = no limit)
}

func udpModeOf(se config.SocksExit) int {
	if !se.Enabled {
		return proto.UDPNone
	}
	switch se.UDP {
	case config.UDPOff:
		return proto.UDPNone
	case config.UDPOn:
		return proto.UDPAll
	}
	return proto.UDPDNS // "" and "dns"
}

// Caps is what this exit announces on the capability stream.
func (x *Exit) Caps() string {
	switch x.udpMode {
	case proto.UDPAll:
		return proto.CapPadding + " " + proto.CapUDP
	case proto.UDPDNS:
		return proto.CapPadding + " " + proto.CapUDPDNS
	}
	return proto.CapPadding
}

// SetUDPLimits sets the per-key limits: associations open at once and datagrams
// sent out per second (0 = no limit). Call it before serving.
func (x *Exit) SetUDPLimits(maxAssocs, pps int) {
	x.udpMaxAssocs, x.udpPPS = maxAssocs, pps
}

func (x *Exit) udpKeyFor(key string) *udpKey {
	x.udpMu.Lock()
	defer x.udpMu.Unlock()
	k := x.udpKeys[key]
	if k == nil {
		k = &udpKey{}
		if x.udpPPS > 0 {
			k.pps = netx.NewBucket(float64(x.udpPPS), float64(max(x.udpPPS/4, 64)))
		}
		x.udpKeys[key] = k
	}
	return k
}

// UDPStats is the per-key UDP view for /stats.
type UDPStats struct {
	Key          string `json:"key"`
	Assocs       int64  `json:"associations"`
	Active       int64  `json:"active"`
	Refused      int64  `json:"refused"`
	DatagramsIn  int64  `json:"datagrams_in"`  // from the entry, sent out
	DatagramsOut int64  `json:"datagrams_out"` // replies, sent to the entry
	Drops        int64  `json:"drops"`         // full queues
	Denied       int64  `json:"denied"`        // policy or packet rate
}

// UDPStats lists the keys that used UDP.
func (x *Exit) UDPStats() []UDPStats {
	x.udpMu.Lock()
	defer x.udpMu.Unlock()
	out := make([]UDPStats, 0, len(x.udpKeys))
	for id, k := range x.udpKeys {
		out = append(out, UDPStats{id, k.assocs.Load(), k.active.Load(), k.refused.Load(), k.c.In.Load(), k.c.Out.Load(), k.c.Drops.Load(), k.denied.Load()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// udpPortAllowed is the port policy: "dns" carries 53 only; "on" carries any
// port, or with allow_ports set only those (and 53).
func (x *Exit) udpPortAllowed(port uint16) bool {
	if port == 0 {
		return false
	}
	if port == 53 {
		return true
	}
	if x.udpMode != proto.UDPAll {
		return false
	}
	return len(x.allow) == 0 || x.allow[int(port)]
}

// udpIPAllowed is the address policy. Multicast, broadcast and unspecified
// addresses are always refused (one datagram must reach one host); with
// deny_private (the default) also everything the TCP SOCKS exit refuses.
func udpIPAllowed(ip netip.Addr, denyPrivate bool, own []net.IP, bcast map[netip.Addr]bool) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.IsUnspecified() || ip.IsMulticast() || ip == netip.AddrFrom4([4]byte{255, 255, 255, 255}) || bcast[ip] {
		return false
	}
	return !denyPrivate || !forbidden(net.IP(ip.AsSlice()), own)
}

// broadcastAddrs is the directed broadcast address of each IPv4 network of this host.
func broadcastAddrs() map[netip.Addr]bool {
	out := map[netip.Addr]bool{}
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		ipn, ok := a.(*net.IPNet)
		if !ok || ipn.IP.To4() == nil || len(ipn.Mask) != net.IPv4len {
			continue
		}
		v4 := ipn.IP.To4()
		var b [4]byte
		for i := range b {
			b[i] = v4[i] | ^ipn.Mask[i]
		}
		out[netip.AddrFrom4(b)] = true
	}
	return out
}

type udpDest struct {
	ip      netip.Addr // zero: refused
	code    byte
	expires time.Time // names only
}

// udpAssoc is one association being served.
type udpAssoc struct {
	x     *Exit
	key   *udpKey
	as    *dgram.Assoc
	conn  *net.UDPConn
	flags byte
	own   []net.IP
	bcast map[netip.Addr]bool

	mu     sync.Mutex
	dests  map[proto.UDPDest]*udpDest       // as the entry named them
	peers  map[netip.AddrPort]proto.UDPDest // resolved address -> name the entry used
	nonDNS atomic.Bool                      // a destination other than port 53 was used
}

// resolve applies the policy to a destination and caches the answer.
func (u *udpAssoc) resolve(ctx context.Context, d proto.UDPDest) (netip.AddrPort, byte) {
	if !u.x.udpPortAllowed(d.Port) {
		return netip.AddrPort{}, proto.ReplyNotAllowed
	}
	u.mu.Lock()
	c := u.dests[d]
	if c != nil && (d.Name == "" || time.Now().Before(c.expires)) {
		u.mu.Unlock()
		if !c.ip.IsValid() {
			return netip.AddrPort{}, c.code
		}
		return netip.AddrPortFrom(c.ip, d.Port), proto.ReplyOK
	}
	full := c == nil && len(u.dests) >= maxUDPDests
	u.mu.Unlock()
	if full {
		return netip.AddrPort{}, proto.ReplyNotAllowed
	}
	c = &udpDest{code: proto.ReplyNotAllowed, expires: time.Now().Add(udpNameTTL)}
	if d.Name == "" {
		if udpIPAllowed(d.IP, u.x.se.DenyPrivate, u.own, u.bcast) {
			c.ip, c.code = d.IP.Unmap(), proto.ReplyOK
		}
	} else {
		rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		ips, err := u.x.lookup(rctx, d.Name)
		cancel()
		if err != nil || len(ips) == 0 {
			c.code = proto.ReplyHostUnreach
		}
		for _, ip := range ips {
			a, ok := netip.AddrFromSlice(ip)
			if ok && udpIPAllowed(a, u.x.se.DenyPrivate, u.own, u.bcast) {
				c.ip, c.code = a.Unmap(), proto.ReplyOK
				break
			}
		}
	}
	u.mu.Lock()
	if old := u.dests[d]; old != nil && old.ip.IsValid() {
		delete(u.peers, netip.AddrPortFrom(old.ip, d.Port))
	}
	u.dests[d] = c
	if c.ip.IsValid() {
		u.peers[netip.AddrPortFrom(c.ip, d.Port)] = d
	}
	u.mu.Unlock()
	if !c.ip.IsValid() {
		return netip.AddrPort{}, c.code
	}
	return netip.AddrPortFrom(c.ip, d.Port), proto.ReplyOK
}

func (u *udpAssoc) idle() time.Duration {
	t := u.x.udpIdle
	switch {
	case u.flags&proto.UDPFlagRealtime != 0:
		return t.realtime
	case u.flags&proto.UDPFlagDNS != 0 && !u.nonDNS.Load():
		return t.dns
	}
	return t.normal
}

// serveUDP serves one KindUDP stream whose header was read.
func (x *Exit) serveUDP(ctx context.Context, st net.Conn, payload, keyID string) {
	key := x.udpKeyFor(keyID)
	refuse := func(code byte) {
		key.refused.Add(1)
		_ = proto.WriteReply(st, code)
		_ = st.Close()
	}
	if x.udpMode == proto.UDPNone {
		refuse(proto.ReplyNotAllowed)
		return
	}
	flags, first, err := proto.ParseUDPOpen(payload)
	if err != nil {
		refuse(proto.ReplyFailure)
		return
	}
	u := &udpAssoc{
		x: x, key: key, flags: flags, own: ownAddrs(), bcast: broadcastAddrs(),
		dests: map[proto.UDPDest]*udpDest{}, peers: map[netip.AddrPort]proto.UDPDest{},
	}
	if _, code := u.resolve(ctx, first); code != proto.ReplyOK {
		refuse(code)
		return
	}
	if n := key.active.Add(1); x.udpMaxAssocs > 0 && n > int64(x.udpMaxAssocs) {
		key.active.Add(-1)
		refuse(proto.ReplyNotAllowed)
		return
	}
	defer key.active.Add(-1)
	conn, err := net.ListenUDP("udp", nil)
	if err != nil {
		refuse(proto.ReplyFailure)
		return
	}
	defer conn.Close()
	u.conn = conn
	if err := proto.WriteReply(st, proto.ReplyOK); err != nil {
		_ = st.Close()
		return
	}
	key.assocs.Add(1)
	u.as = dgram.New(st, dgram.Options{Counters: &key.c})
	defer u.as.Close()
	go u.replies()
	go u.watchIdle()
	for {
		d, err := u.as.Recv()
		if err != nil {
			return
		}
		if d.Addr.Port != 53 {
			u.nonDNS.Store(true)
		}
		to, code := u.resolve(ctx, d.Addr)
		if code != proto.ReplyOK || (key.pps != nil && !key.pps.Allow()) {
			key.denied.Add(1)
			continue
		}
		_, _ = conn.WriteToUDPAddrPort(d.Data, to)
	}
}

// replies frames what comes back from the destinations onto the stream.
func (u *udpAssoc) replies() {
	buf := make([]byte, 65535)
	for {
		n, from, err := u.conn.ReadFromUDPAddrPort(buf)
		if err != nil {
			u.as.Close()
			return
		}
		from = netip.AddrPortFrom(from.Addr().Unmap(), from.Port())
		u.mu.Lock()
		name, ok := u.peers[from]
		u.mu.Unlock()
		if !ok {
			u.key.denied.Add(1) // not a destination of this association
			continue
		}
		u.as.Send(dgram.Datagram{Addr: name, Data: append([]byte(nil), buf[:n]...)})
	}
}

func (u *udpAssoc) watchIdle() {
	tick := max(min(u.x.udpIdle.dns/4, time.Second), 10*time.Millisecond)
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		select {
		case <-u.as.Done():
			return
		case <-t.C:
			if u.as.Idle() > u.idle() {
				u.as.Close()
				_ = u.conn.Close()
				return
			}
		}
	}
}
