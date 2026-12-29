// Package tun turns the packets of a TUN device (Android's VpnService, a
// Linux tun) into tunnel streams: every TCP connection an app opens becomes
// one hstun stream to the same address. DNS queries to port 53 go to the
// configured resolver as UDP through the tunnel when the exit carries UDP
// (one round trip), else over TCP. Other UDP flows become UDP associations
// when the exit carries all UDP, except QUIC (UDP 443), which is refused by
// default so apps fall back to TCP; without exit UDP they are refused.
// IPv6 connections and IPv6 UDP flows are refused so nothing leaks past a
// tunnel that carries IPv4 targets; apps then use IPv4.
//
// The user-space TCP/IP stack is gVisor's netstack (Apache-2.0).
package tun

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv6"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
	"gvisor.dev/gvisor/pkg/waiter"

	"hstun/internal/dgram"
	"hstun/internal/netx"
	"hstun/internal/proto"
)

// Assoc is one UDP association through the tunnel: *dgram.Assoc for an hstun exit, an adapter for other upstreams.
// Send never blocks; Recv waits for the next datagram and returns an error once the association has ended.
type Assoc interface {
	Send(d dgram.Datagram)
	Recv() (dgram.Datagram, error)
	Done() <-chan struct{}
	Idle() time.Duration
	Close()
}

var _ Assoc = (*dgram.Assoc)(nil)

// Config says where the packets come from and where the flows go.
type Config struct {
	FD  int    // TUN file descriptor (IP packets, no ethernet header); Linux and Android, New only
	MTU uint32 // 0 = 1500
	// DialTCP opens the tunnel stream for one app connection ("ip:port").
	DialTCP func(ctx context.Context, addr string) (net.Conn, error)
	// DNS answers one DNS query (wire format) over TCP; nil refuses DNS unless it can go as UDP.
	DNS func(ctx context.Context, query []byte) ([]byte, error)
	// OpenUDP opens one UDP association through the tunnel; nil = no UDP streams.
	OpenUDP func(ctx context.Context, first proto.UDPDest, flags byte) (Assoc, error)
	// UDPLevel is what the exit announced (proto.UDPNone, UDPDNS or UDPAll); nil = none.
	UDPLevel func() int
	// IsRealtime says whether a flow to dst is a call (the entry's realtime rule,
	// client.Client.IsRealtime); nil = none is. A realtime flow is opened in the
	// background (the realtime session may take a moment to come up; the stack never
	// waits for it), and every later flow from the same app socket (source address
	// and port) is realtime too for realtimeSrcFor: a WebRTC socket sends to the STUN
	// server first and then to the peer from the same port. Every UDP association
	// is opened in the background, realtime or not (see udpAsync).
	IsRealtime func(dst proto.UDPDest) bool
	// Direct says an address is to be reached outside the tunnel (the app's "Iranian sites direct" switch); nil = none is.
	// With DialDirect it routes TCP; with DirectName and DirectDNS it also routes the DNS queries of such names, and
	// the addresses their answers carry are direct for a while too (a site on a CDN address is still reached direct).
	Direct     func(ip netip.Addr) bool
	DialDirect func(ctx context.Context, addr string) (net.Conn, error)
	DirectName func(name string) bool
	// DirectDNS answers one DNS query (wire format) outside the tunnel.
	DirectDNS func(ctx context.Context, query []byte) ([]byte, error)
	// DNSServer is the resolver ("ip:port") DNS queries go to when they go as UDP.
	DNSServer string
	// AllowQUIC carries UDP 443 when the exit carries UDP; false (the default)
	// refuses it at once so browsers use TCP.
	AllowQUIC bool
	// UDPIdle closes UDP flows without traffic for this long (0 = 60 s).
	UDPIdle time.Duration
	// Idle closes app connections without traffic for this long (0 = 10 min).
	Idle time.Duration
	Log  *slog.Logger
}

// Stats counts what passed through the stack.
type Stats struct {
	TCPOpened, TCPFailed, TCPRefusedV6, DNSQueries, DNSFailed, UDPDropped atomic.Int64
	// DNSOverUDP counts the queries that went as UDP; QUICBlocked the refused UDP 443 flows;
	// UDPFlows the other UDP flows carried.
	DNSOverUDP, QUICBlocked, UDPFlows atomic.Int64
	// UDPRealtime counts the UDP flows opened as realtime (calls).
	UDPRealtime atomic.Int64
	// TCPDirect counts the connections that went outside the tunnel; DNSDirect the queries answered outside it.
	TCPDirect, DNSDirect atomic.Int64
}

// Stack is a running netstack bound to one TUN device.
type Stack struct {
	s     *stack.Stack
	cfg   Config
	ctx   context.Context
	stop  context.CancelFunc
	wg    sync.WaitGroup
	Stats Stats

	pending chan struct{} // one token per UDP association being opened (maxPendingUDP)

	dirMu  sync.Mutex
	dirIPs map[netip.Addr]time.Time // addresses a direct name resolved to, until

	rtMu  sync.Mutex
	rtSrc map[netip.AddrPort]time.Time // app sockets with a realtime flow, until
}

// realtimeSrcFor is how long an app socket stays realtime after its last realtime flow opened.
const (
	realtimeSrcFor = 10 * time.Minute
	realtimeSrcMax = 256
)

// srcRealtime says whether src had a realtime flow lately, and marks it when mark is set.
func (t *Stack) srcRealtime(src netip.AddrPort, mark bool) bool {
	t.rtMu.Lock()
	defer t.rtMu.Unlock()
	now := time.Now()
	until, ok := t.rtSrc[src]
	ok = ok && now.Before(until)
	if mark {
		if t.rtSrc == nil {
			t.rtSrc = map[netip.AddrPort]time.Time{}
		}
		if len(t.rtSrc) >= realtimeSrcMax {
			for k, u := range t.rtSrc {
				if now.After(u) || len(t.rtSrc) >= realtimeSrcMax {
					delete(t.rtSrc, k)
				}
			}
		}
		t.rtSrc[src] = now.Add(realtimeSrcFor)
	}
	return ok
}

const nicID tcpip.NICID = 1

// NewWithEndpoint starts a stack on any link endpoint (tests use a socket pair,
// Windows a Wintun adapter through package internal/wintun).
func NewWithEndpoint(ep stack.LinkEndpoint, cfg Config) (*Stack, error) {
	if cfg.DialTCP == nil {
		return nil, errors.New("tun: DialTCP is required")
	}
	if cfg.Idle == 0 {
		cfg.Idle = 10 * time.Minute
	}
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	if cfg.UDPIdle == 0 {
		cfg.UDPIdle = 60 * time.Second
	}
	s := stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol, ipv6.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol},
		HandleLocal:        false,
	})
	// the handlers go in before the NIC exists: packets arrive as soon as it does
	ctx, cancel := context.WithCancel(context.Background())
	t := &Stack{s: s, cfg: cfg, ctx: ctx, stop: cancel, pending: make(chan struct{}, maxPendingUDP)}
	s.SetTransportProtocolHandler(tcp.ProtocolNumber, tcp.NewForwarder(s, 0, 1024, t.tcp).HandlePacket)
	s.SetTransportProtocolHandler(udp.ProtocolNumber, udp.NewForwarder(s, t.udp).HandlePacket)
	sack := tcpip.TCPSACKEnabled(true)
	_ = s.SetTransportProtocolOption(tcp.ProtocolNumber, &sack)
	if e := s.CreateNIC(nicID, ep); e != nil {
		cancel()
		s.Close()
		return nil, fmt.Errorf("tun: create nic: %v", e)
	}
	// Accept packets for every address (the stack has none of its own) and
	// answer from the address the app connected to.
	if e := s.SetPromiscuousMode(nicID, true); e != nil {
		cancel()
		s.Close()
		return nil, fmt.Errorf("tun: promiscuous: %v", e)
	}
	if e := s.SetSpoofing(nicID, true); e != nil {
		cancel()
		s.Close()
		return nil, fmt.Errorf("tun: spoofing: %v", e)
	}
	s.SetRouteTable([]tcpip.Route{{Destination: header.IPv4EmptySubnet, NIC: nicID}, {Destination: header.IPv6EmptySubnet, NIC: nicID}})
	return t, nil
}

// Close stops the stack and every connection in it.
func (t *Stack) Close() {
	t.stop()
	t.s.Close()
	t.wg.Wait()
}

func (t *Stack) tcp(r *tcp.ForwarderRequest) {
	id := r.ID()
	if id.LocalAddress.Len() == 16 {
		t.Stats.TCPRefusedV6.Add(1)
		r.Complete(true)
		return
	}
	dst := net.JoinHostPort(id.LocalAddress.String(), strconv.Itoa(int(id.LocalPort)))
	dial := t.cfg.DialTCP
	if t.cfg.DialDirect != nil && t.isDirect(netip.AddrFrom4(id.LocalAddress.As4())) {
		dial = t.cfg.DialDirect
		t.Stats.TCPDirect.Add(1)
	}
	// Open the tunnel stream before accepting the app's connection: a target
	// the exit cannot reach then looks like a refused connection to the app.
	dctx, cancel := context.WithTimeout(t.ctx, 25*time.Second)
	up, err := dial(dctx, dst)
	cancel()
	if err != nil {
		t.Stats.TCPFailed.Add(1)
		t.cfg.Log.Debug("tun: stream failed", "dst", dst, "err", err)
		r.Complete(true)
		return
	}
	var wq waiter.Queue
	ep, e := r.CreateEndpoint(&wq)
	if e != nil {
		_ = up.Close()
		r.Complete(true)
		return
	}
	r.Complete(false)
	ep.SocketOptions().SetKeepAlive(true)
	t.Stats.TCPOpened.Add(1)
	c := gonet.NewTCPConn(&wq, ep)
	t.wg.Add(1)
	go func() {
		defer t.wg.Done()
		stopOnClose := context.AfterFunc(t.ctx, func() { _ = c.Close(); _ = up.Close() })
		defer stopOnClose()
		netx.Pipe(c, up, t.cfg.Idle)
	}()
}

// udpLevel is what the exit carries as UDP now.
func (t *Stack) udpLevel() int {
	if t.cfg.OpenUDP == nil || t.cfg.UDPLevel == nil {
		return proto.UDPNone
	}
	return t.cfg.UDPLevel()
}

// maxPendingUDP caps the UDP flows whose association is still being opened. A
// new flow above it is refused (ICMP port unreachable), so a burst of new flows
// on a slow tunnel cannot pile up goroutines without end.
const maxPendingUDP = 128

// udpAsync takes a flow at once and opens its association in the background:
// gVisor calls the UDP handler inline in its packet processor (on Windows the
// single goroutine that reads the adapter), so waiting here for the tunnel
// would stall every other flow, TCP included. Datagrams the app sends
// meanwhile wait in the endpoint's receive buffer (bounded by the stack); if
// the open fails, the endpoint closes and they are dropped.
func (t *Stack) udpAsync(r *udp.ForwarderRequest, dst proto.UDPDest, flags byte) bool {
	select {
	case t.pending <- struct{}{}:
	default:
		t.Stats.UDPDropped.Add(1)
		return false
	}
	c := t.endpoint(r)
	if c == nil {
		<-t.pending
		return true
	}
	if flags&proto.UDPFlagRealtime != 0 {
		t.Stats.UDPRealtime.Add(1)
	}
	t.wg.Add(1)
	go func() {
		defer t.wg.Done()
		octx, cancel := context.WithTimeout(t.ctx, 10*time.Second)
		as, err := t.cfg.OpenUDP(octx, dst, flags)
		cancel()
		<-t.pending
		if err != nil {
			t.Stats.UDPDropped.Add(1)
			_ = c.Close()
			return
		}
		t.Stats.UDPFlows.Add(1)
		t.serveUDP(c, as, dst)
	}()
	return true
}

// dnsServer is the resolver as a UDP destination, if DNS can go as UDP now.
func (t *Stack) dnsServer() (proto.UDPDest, bool) {
	d, err := proto.ParseUDPDest(t.cfg.DNSServer)
	if err != nil || t.cfg.DNSServer == "" {
		return proto.UDPDest{}, false
	}
	lvl := t.udpLevel()
	return d, lvl == proto.UDPAll || (lvl == proto.UDPDNS && d.Port == 53)
}

func (t *Stack) udp(r *udp.ForwarderRequest) bool {
	id := r.ID()
	if id.LocalPort == 53 {
		if _, ok := t.dnsServer(); !ok && t.cfg.DNS == nil {
			t.Stats.UDPDropped.Add(1)
			return false
		}
		c := t.endpoint(r)
		if c == nil {
			return true
		}
		t.wg.Add(1)
		go func() {
			defer t.wg.Done()
			t.serveDNS(c)
		}()
		return true
	}
	if id.LocalAddress.Len() == 16 {
		t.Stats.UDPDropped.Add(1)
		return false
	}
	if id.LocalPort == 443 && !t.cfg.AllowQUIC {
		t.Stats.QUICBlocked.Add(1)
		return false // the stack answers with ICMP port unreachable: QUIC falls back to TCP at once
	}
	if t.udpLevel() != proto.UDPAll {
		t.Stats.UDPDropped.Add(1)
		return false
	}
	dst := proto.UDPDest{IP: netip.AddrFrom4(id.LocalAddress.As4()), Port: id.LocalPort}
	if id.RemoteAddress.Len() == 4 {
		src := netip.AddrPortFrom(netip.AddrFrom4(id.RemoteAddress.As4()), id.RemotePort)
		if t.srcRealtime(src, false) || (t.cfg.IsRealtime != nil && t.cfg.IsRealtime(dst)) {
			t.srcRealtime(src, true)
			return t.udpAsync(r, dst, proto.UDPFlagRealtime)
		}
	}
	return t.udpAsync(r, dst, 0)
}

func (t *Stack) endpoint(r *udp.ForwarderRequest) *gonet.UDPConn {
	var wq waiter.Queue
	ep, e := r.CreateEndpoint(&wq)
	if e != nil {
		return nil
	}
	return gonet.NewUDPConn(&wq, ep)
}

// serveUDP carries one app UDP flow over one association until either side ends
// or it is quiet for UDPIdle.
func (t *Stack) serveUDP(c *gonet.UDPConn, as Assoc, dst proto.UDPDest) {
	defer c.Close()
	defer as.Close()
	stopOnClose := context.AfterFunc(t.ctx, func() { _ = c.Close(); as.Close() })
	defer stopOnClose()
	go func() {
		for {
			d, err := as.Recv()
			if err != nil {
				_ = c.Close()
				return
			}
			_, _ = c.Write(d.Data)
		}
	}()
	buf := make([]byte, 65535)
	for {
		_ = c.SetReadDeadline(time.Now().Add(t.cfg.UDPIdle))
		n, err := c.Read(buf)
		if err != nil {
			if netx.IsTimeout(err) && as.Idle() < t.cfg.UDPIdle {
				continue // replies are still coming
			}
			return
		}
		as.Send(dgram.Datagram{Addr: dst, Data: append([]byte(nil), buf[:n]...)})
	}
}

// serveDNS answers the queries of one app socket until it is quiet for 15 s.
// They go as UDP to the resolver while the exit carries it (one association for
// the socket, opened at the first query), else over TCP one by one.
func (t *Stack) serveDNS(c *gonet.UDPConn) {
	defer c.Close()
	stopOnClose := context.AfterFunc(t.ctx, func() { _ = c.Close() })
	defer stopOnClose()
	var wmu sync.Mutex
	var inflight sync.WaitGroup
	defer inflight.Wait()
	var as Assoc
	defer func() {
		if as != nil {
			as.Close()
		}
	}()
	answers := func(a Assoc) {
		defer inflight.Done()
		for {
			d, err := a.Recv()
			if err != nil {
				return
			}
			wmu.Lock()
			_, _ = c.Write(d.Data)
			wmu.Unlock()
		}
	}
	buf := make([]byte, 4096)
	for {
		_ = c.SetReadDeadline(time.Now().Add(15 * time.Second))
		n, err := c.Read(buf)
		if err != nil {
			return
		}
		q := append([]byte(nil), buf[:n]...)
		t.Stats.DNSQueries.Add(1)
		if t.cfg.DirectDNS != nil && t.cfg.DirectName != nil && t.cfg.DirectName(queryName(q)) {
			inflight.Add(1)
			go func() {
				defer inflight.Done()
				ctx, cancel := context.WithTimeout(t.ctx, 6*time.Second)
				defer cancel()
				ans, err := t.cfg.DirectDNS(ctx, q)
				if err != nil {
					t.Stats.DNSFailed.Add(1)
					return
				}
				t.Stats.DNSDirect.Add(1)
				t.markDirect(ans)
				wmu.Lock()
				_, _ = c.Write(ans)
				wmu.Unlock()
			}()
			continue
		}
		if srv, ok := t.dnsServer(); ok && len(q) >= 12 {
			if as == nil || isDone(as) {
				octx, cancel := context.WithTimeout(t.ctx, 10*time.Second)
				a, err := t.cfg.OpenUDP(octx, srv, proto.UDPFlagDNS)
				cancel()
				if err == nil {
					as = a
					inflight.Add(1)
					go answers(a)
				}
			}
			if as != nil && !isDone(as) {
				t.Stats.DNSOverUDP.Add(1)
				as.Send(dgram.Datagram{Addr: srv, Data: q})
				continue
			}
		}
		if t.cfg.DNS == nil {
			t.Stats.DNSFailed.Add(1)
			continue
		}
		inflight.Add(1)
		go func() {
			defer inflight.Done()
			ctx, cancel := context.WithTimeout(t.ctx, 10*time.Second)
			defer cancel()
			ans, err := t.cfg.DNS(ctx, q)
			if err != nil {
				t.Stats.DNSFailed.Add(1)
				return
			}
			wmu.Lock()
			_, _ = c.Write(ans)
			wmu.Unlock()
		}()
	}
}

// directTTL is how long the addresses a direct name resolved to stay direct (at most; the answer's own TTL if shorter).
const directTTL, directMax = 10 * time.Minute, 2048

// isDirect says whether TCP to ip goes outside the tunnel.
func (t *Stack) isDirect(ip netip.Addr) bool {
	if t.cfg.Direct != nil && t.cfg.Direct(ip) {
		return true
	}
	t.dirMu.Lock()
	defer t.dirMu.Unlock()
	until, ok := t.dirIPs[ip]
	return ok && time.Now().Before(until)
}

// markDirect remembers the IPv4 addresses a direct name's answer carries.
func (t *Stack) markDirect(ans []byte) {
	ips, ttl := answerIPv4s(ans)
	if len(ips) == 0 {
		return
	}
	d := time.Duration(ttl) * time.Second
	if d <= 0 || d > directTTL {
		d = directTTL
	}
	if d < time.Minute {
		d = time.Minute
	}
	now := time.Now()
	t.dirMu.Lock()
	defer t.dirMu.Unlock()
	if t.dirIPs == nil {
		t.dirIPs = map[netip.Addr]time.Time{}
	}
	if len(t.dirIPs) >= directMax {
		for k, u := range t.dirIPs {
			if now.After(u) {
				delete(t.dirIPs, k)
			}
		}
		if len(t.dirIPs) >= directMax {
			return
		}
	}
	for _, ip := range ips {
		t.dirIPs[ip] = now.Add(d)
	}
}

func isDone(a Assoc) bool {
	select {
	case <-a.Done():
		return true
	default:
		return false
	}
}
