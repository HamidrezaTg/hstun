//go:build linux

// Package tun turns the packets of a TUN device (Android's VpnService, a
// Linux tun) into tunnel streams: every TCP connection an app opens becomes
// one hstun stream to the same address, DNS queries to port 53 are answered
// over TCP through the tunnel, and all other UDP is refused so apps fall back
// from QUIC to TCP. IPv6 connections are refused (reset) so nothing leaks
// past a tunnel that carries IPv4 targets; apps then use IPv4.
//
// The user-space TCP/IP stack is gVisor's netstack (Apache-2.0).
package tun

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/fdbased"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv6"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
	"gvisor.dev/gvisor/pkg/waiter"

	"hstun/internal/netx"
)

// Config says where the packets come from and where the flows go.
type Config struct {
	FD  int    // TUN file descriptor (IP packets, no ethernet header)
	MTU uint32 // 0 = 1500
	// DialTCP opens the tunnel stream for one app connection ("ip:port").
	DialTCP func(ctx context.Context, addr string) (net.Conn, error)
	// DNS answers one DNS query (wire format); nil refuses DNS.
	DNS func(ctx context.Context, query []byte) ([]byte, error)
	// Idle closes app connections without traffic for this long (0 = 10 min).
	Idle time.Duration
	Log  *slog.Logger
}

// Stats counts what passed through the stack.
type Stats struct {
	TCPOpened, TCPFailed, TCPRefusedV6, DNSQueries, DNSFailed, UDPDropped atomic.Int64
}

// Stack is a running netstack bound to one TUN device.
type Stack struct {
	s     *stack.Stack
	cfg   Config
	ctx   context.Context
	stop  context.CancelFunc
	wg    sync.WaitGroup
	Stats Stats
}

const nicID tcpip.NICID = 1

// New starts a stack on the TUN file descriptor in cfg.FD.
func New(cfg Config) (*Stack, error) {
	if cfg.MTU == 0 {
		cfg.MTU = 1500
	}
	ep, err := fdbased.New(&fdbased.Options{FDs: []int{cfg.FD}, MTU: cfg.MTU})
	if err != nil {
		return nil, fmt.Errorf("tun: %v", err)
	}
	return NewWithEndpoint(ep, cfg)
}

// NewWithEndpoint starts a stack on any link endpoint (tests use a socket pair).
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
	s := stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol, ipv6.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol},
		HandleLocal:        false,
	})
	// the handlers go in before the NIC exists: packets arrive as soon as it does
	ctx, cancel := context.WithCancel(context.Background())
	t := &Stack{s: s, cfg: cfg, ctx: ctx, stop: cancel}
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
	// Open the tunnel stream before accepting the app's connection: a target
	// the exit cannot reach then looks like a refused connection to the app.
	dctx, cancel := context.WithTimeout(t.ctx, 25*time.Second)
	up, err := t.cfg.DialTCP(dctx, dst)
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

func (t *Stack) udp(r *udp.ForwarderRequest) bool {
	id := r.ID()
	if id.LocalPort != 53 || t.cfg.DNS == nil {
		t.Stats.UDPDropped.Add(1)
		return false // the stack answers with ICMP port unreachable: QUIC falls back to TCP at once
	}
	var wq waiter.Queue
	ep, e := r.CreateEndpoint(&wq)
	if e != nil {
		return true
	}
	c := gonet.NewUDPConn(&wq, ep)
	t.wg.Add(1)
	go func() {
		defer t.wg.Done()
		t.serveDNS(c)
	}()
	return true
}

// serveDNS answers the queries of one app socket until it is quiet for 15 s.
func (t *Stack) serveDNS(c *gonet.UDPConn) {
	defer c.Close()
	stopOnClose := context.AfterFunc(t.ctx, func() { _ = c.Close() })
	defer stopOnClose()
	var wmu sync.Mutex
	var inflight sync.WaitGroup
	defer inflight.Wait()
	buf := make([]byte, 4096)
	for {
		_ = c.SetReadDeadline(time.Now().Add(15 * time.Second))
		n, err := c.Read(buf)
		if err != nil {
			return
		}
		q := append([]byte(nil), buf[:n]...)
		t.Stats.DNSQueries.Add(1)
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
