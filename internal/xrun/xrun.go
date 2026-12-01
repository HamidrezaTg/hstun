// Package xrun runs one Xray outbound (see package xlink) inside the process,
// with the embedded Xray core as a library: no config file, no child process,
// no geo data files.
//
// An Instance has a SOCKS5 inbound on 127.0.0.1 (random port and random
// credentials unless Options says otherwise; TCP and UDP) and a Go API (Dial,
// OpenPacket) that goes through the same routing. Routing: private addresses
// always go direct; with Options.IranDirect so do Iranian addresses (the CIDR
// list in iran-cidrs.txt) and names under .ir; everything else goes to the
// outbound. There is no sniffing and no local resolving of names that go to
// the outbound, so the server resolves them (a name never leaks to a local
// resolver).
//
// DNS: names the core must resolve itself (a direct destination given as a name)
// use the system resolver, or Options.DNS when it is set (needed on Android,
// where Go has no resolv.conf). The outbound's own server name is resolved once
// at Start with Options.Resolver (or the system resolver).
package xrun

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/xtls/xray-core/common/log"
	xnet "github.com/xtls/xray-core/common/net"
	"github.com/xtls/xray-core/core"
	"github.com/xtls/xray-core/features/stats"
	"github.com/xtls/xray-core/infra/conf/serial"
	"github.com/xtls/xray-core/transport/internet"

	// The features the generated config uses. Imported one by one (not main/distro/all) to keep
	// the binary small: no gRPC command services, no wireguard, no tun, no hysteria, no reverse.
	_ "github.com/xtls/xray-core/app/dispatcher"
	_ "github.com/xtls/xray-core/app/dns"
	_ "github.com/xtls/xray-core/app/policy"
	_ "github.com/xtls/xray-core/app/proxyman/inbound"
	_ "github.com/xtls/xray-core/app/proxyman/outbound"
	_ "github.com/xtls/xray-core/app/router"
	_ "github.com/xtls/xray-core/app/stats"
	_ "github.com/xtls/xray-core/proxy/blackhole"
	_ "github.com/xtls/xray-core/proxy/freedom"
	_ "github.com/xtls/xray-core/proxy/shadowsocks"
	_ "github.com/xtls/xray-core/proxy/socks"
	_ "github.com/xtls/xray-core/proxy/trojan"
	_ "github.com/xtls/xray-core/proxy/vless/inbound"
	_ "github.com/xtls/xray-core/proxy/vless/outbound"
	_ "github.com/xtls/xray-core/proxy/vmess/inbound"
	_ "github.com/xtls/xray-core/proxy/vmess/outbound"
	_ "github.com/xtls/xray-core/transport/internet/grpc"
	_ "github.com/xtls/xray-core/transport/internet/headers/http"
	_ "github.com/xtls/xray-core/transport/internet/headers/noop"
	_ "github.com/xtls/xray-core/transport/internet/httpupgrade"
	_ "github.com/xtls/xray-core/transport/internet/kcp"
	_ "github.com/xtls/xray-core/transport/internet/reality"
	_ "github.com/xtls/xray-core/transport/internet/splithttp"
	_ "github.com/xtls/xray-core/transport/internet/tcp"
	_ "github.com/xtls/xray-core/transport/internet/tls"
	_ "github.com/xtls/xray-core/transport/internet/udp"
	_ "github.com/xtls/xray-core/transport/internet/websocket"
)

//go:embed iran-cidrs.txt
var iranCIDRs string

// privateCIDRs go direct unless Options.ProxyPrivate is set.
var privateCIDRs = []string{
	"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12",
	"192.168.0.0/16", "224.0.0.0/4", "255.255.255.255/32", "::1/128", "fc00::/7", "fe80::/10", "ff00::/8",
}

// Options configure Start.
type Options struct {
	// IranDirect sends Iranian addresses (iran-cidrs.txt) and names under .ir direct.
	IranDirect bool
	// SocksListen is the inbound's address; "" = 127.0.0.1 and a random free port. SocksUser and SocksPass
	// are its credentials; "" = random ones (see Instance.SocksAuth).
	SocksListen          string
	SocksUser, SocksPass string
	// SocksNoAuth makes the inbound accept anyone (it listens on loopback only unless SocksListen says
	// otherwise); SocksUser and SocksPass are then ignored.
	SocksNoAuth bool
	// ProxyPrivate sends private and loopback addresses to the outbound too (tests, or a server that reaches
	// a LAN the device is not on).
	ProxyPrivate bool
	// DNS lists resolvers ("1.1.1.1", "8.8.8.8:53") for the names the core resolves itself; empty = system.
	DNS []string
	// Resolver finds the outbound's server when it is given as a name; nil = the system resolver.
	Resolver *net.Resolver
	// Protect keeps a socket out of the VPN (Android); it applies to every Instance of the process.
	Protect func(fd int) bool
	// Logger receives Xray's warnings and errors; nil keeps the current one (default: discard).
	Logger *slog.Logger
}

// Instance is a running core.
type Instance struct {
	core      *core.Instance
	socks     net.Addr
	user      string
	pass      string
	down, up  stats.Counter
	closeOnce sync.Once
}

var (
	newMu     sync.Mutex
	setupOnce sync.Once
	protectFn atomic.Pointer[func(int) bool]
	logPtr    atomic.Pointer[slog.Logger]
)

// maxSeverity is the least important level passed on (tests raise it).
var maxSeverity = log.Severity_Warning

type logHandler struct{}

func (logHandler) Handle(msg log.Message) {
	m, ok := msg.(*log.GeneralMessage)
	if !ok || m.Severity == log.Severity_Unknown || m.Severity > maxSeverity {
		return
	}
	l := logPtr.Load()
	if l == nil {
		return
	}
	text := strings.TrimSpace(fmt.Sprint(m.Content))
	if strings.Contains(text, "is deprecated, not recommended") || strings.Contains(text, "started") && strings.HasPrefix(text, "core:") {
		return // Xray's nagging about VMess, WebSocket and so on, and its start banner
	}
	if m.Severity == log.Severity_Error {
		l.Error("xray", "msg", text)
	} else {
		l.Warn("xray", "msg", text)
	}
}

// setup registers the process-wide hooks once: the socket controllers (Protect) and the log handler.
func setup() {
	setupOnce.Do(func() {
		ctl := func(_, _ string, rc syscall.RawConn) error {
			f := protectFn.Load()
			if f == nil || *f == nil {
				return nil
			}
			ok := false
			if err := rc.Control(func(fd uintptr) { ok = (*f)(int(fd)) }); err != nil {
				return err
			}
			if !ok {
				return errors.New("could not keep the socket out of the VPN")
			}
			return nil
		}
		_ = internet.RegisterDialerController(ctl)
		_ = internet.RegisterListenerController(ctl)
	})
}

// Start runs outbound (the JSON of one Xray outbound, tag "proxy"; see xlink.ToOutbound).
func Start(outbound json.RawMessage, o Options) (*Instance, error) {
	setup()
	if o.Protect != nil {
		p := o.Protect
		protectFn.Store(&p)
	}
	if o.Logger != nil {
		logPtr.Store(o.Logger)
	}

	user, pass := o.SocksUser, o.SocksPass
	var err error
	if o.SocksNoAuth {
		user, pass = "", ""
	} else if user == "" {
		if user, err = randHex(8); err != nil {
			return nil, err
		}
	}
	if pass == "" && !o.SocksNoAuth {
		if pass, err = randHex(16); err != nil {
			return nil, err
		}
	}
	var ob map[string]any
	if err := json.Unmarshal(outbound, &ob); err != nil {
		return nil, fmt.Errorf("xrun: outbound: %w", err)
	}
	if ss, ok := ob["streamSettings"].(map[string]any); ok {
		delete(ss, "sockopt") // socket options of a panel's config (mark, dialerProxy, domain strategy) do not apply here
	}
	if err := pinServer(ob, o.Resolver); err != nil {
		return nil, err
	}
	// The port is chosen first (listen, read, close) because the core's inbound cannot take port 0.
	// A rare collision shows as a start error, so try a few times.
	var lastErr error
	for range 4 {
		host, port, err := freeAddr(o.SocksListen)
		if err != nil {
			return nil, err
		}
		cfg, err := buildConfig(ob, o, host, port, user, pass)
		if err != nil {
			return nil, err
		}
		in, err := startCore(cfg)
		if err != nil {
			lastErr = err
			if o.SocksListen != "" && !strings.HasSuffix(o.SocksListen, ":0") {
				break
			}
			continue
		}
		in.socks = &net.TCPAddr{IP: net.ParseIP(host), Port: port}
		in.user, in.pass = user, pass
		return in, nil
	}
	return nil, lastErr
}

func startCore(cfg []byte) (*Instance, error) {
	pb, err := serial.LoadJSONConfig(bytes.NewReader(cfg))
	if err != nil {
		return nil, fmt.Errorf("xrun: config: %w", err)
	}
	// core.New writes process-wide state (internet.InitSystemDialer): one at a time. That state is read only
	// for outbounds with "sockopt" settings, which Start removes, so running instances are not affected.
	newMu.Lock()
	c, err := core.New(pb)
	// The core's log app (configured to write nowhere) registers itself as the process-wide handler at New;
	// ours goes in after it, still under the lock, so it is the one in place when New returns.
	log.RegisterHandler(logHandler{})
	newMu.Unlock()
	if err != nil {
		return nil, fmt.Errorf("xrun: %w", err)
	}
	if err := c.Start(); err != nil {
		_ = c.Close()
		return nil, fmt.Errorf("xrun: start: %w", err)
	}
	in := &Instance{core: c}
	if m, ok := c.GetFeature(stats.ManagerType()).(stats.Manager); ok && m != nil {
		in.down = m.GetCounter("outbound>>>proxy>>>traffic>>>downlink")
		in.up = m.GetCounter("outbound>>>proxy>>>traffic>>>uplink")
	}
	return in, nil
}

// SocksAddr is where the inbound listens ("127.0.0.1:port").
func (in *Instance) SocksAddr() net.Addr { return in.socks }

// SocksAuth returns the inbound's user name and password.
func (in *Instance) SocksAuth() (user, pass string) { return in.user, in.pass }

// Bytes returns what went through the proxy outbound (not direct traffic): received and sent.
func (in *Instance) Bytes() (down, up int64) {
	if in.down != nil {
		down = in.down.Value()
	}
	if in.up != nil {
		up = in.up.Value()
	}
	return
}

// Close stops the core. It is safe to call twice.
func (in *Instance) Close() error {
	var err error
	in.closeOnce.Do(func() { err = in.core.Close() })
	return err
}

// Dial opens a connection to addr ("host:port", the host an IP or a name) through the routing rules.
// network is tcp, tcp4, tcp6, udp, udp4 or udp6; a UDP conn has one fixed peer.
func (in *Instance) Dial(ctx context.Context, network, addr string) (net.Conn, error) {
	host, ps, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	port, err := strconv.Atoi(ps)
	if err != nil || port < 1 || port > 65535 {
		return nil, fmt.Errorf("xrun: bad port in %q", addr)
	}
	a := xnet.ParseAddress(host)
	switch {
	case strings.HasPrefix(network, "tcp"):
		// core.Dial returns at once (the outbound connects behind the pipe); the context given to it would
		// end the connection when it is cancelled, but callers cancel their dial context after Dial returns.
		return core.Dial(context.WithoutCancel(ctx), in.core, xnet.TCPDestination(a, xnet.Port(port)))
	case strings.HasPrefix(network, "udp"):
		var ip netip.Addr
		if ip, err = netip.ParseAddr(host); err != nil {
			ips, lerr := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			if lerr != nil || len(ips) == 0 {
				return nil, fmt.Errorf("xrun: resolve %s: %v", host, lerr)
			}
			ip = ips[0]
		}
		pc, err := in.OpenPacket(ctx)
		if err != nil {
			return nil, err
		}
		return &udpConn{pc: pc, peer: net.UDPAddrFromAddrPort(netip.AddrPortFrom(ip.Unmap(), uint16(port)))}, nil
	}
	return nil, fmt.Errorf("xrun: unsupported network %q", network)
}

// OpenPacket opens an unconnected UDP socket through the routing rules: WriteTo any address, ReadFrom the
// replies.
func (in *Instance) OpenPacket(ctx context.Context) (net.PacketConn, error) {
	return core.DialUDP(context.WithoutCancel(ctx), in.core) // see Dial
}

type udpConn struct {
	pc   net.PacketConn
	peer *net.UDPAddr
}

func (c *udpConn) Read(b []byte) (int, error) {
	n, _, err := c.pc.ReadFrom(b)
	return n, err
}
func (c *udpConn) Write(b []byte) (int, error)        { return c.pc.WriteTo(b, c.peer) }
func (c *udpConn) Close() error                       { return c.pc.Close() }
func (c *udpConn) LocalAddr() net.Addr                { return c.pc.LocalAddr() }
func (c *udpConn) RemoteAddr() net.Addr               { return c.peer }
func (c *udpConn) SetDeadline(t time.Time) error      { return c.pc.SetDeadline(t) }
func (c *udpConn) SetReadDeadline(t time.Time) error  { return c.pc.SetReadDeadline(t) }
func (c *udpConn) SetWriteDeadline(t time.Time) error { return c.pc.SetWriteDeadline(t) }
