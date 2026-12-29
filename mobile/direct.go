package mobile

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync/atomic"
	"syscall"
	"time"

	"hstun/internal/geo"
	"hstun/internal/tun"
)

// directRoute turns on the "own country direct" route of VPN mode (profile bypass = a country code the geo package lists, "ir",
// "cn", "ru", ...): TCP to addresses registered to that country and the DNS queries of its names do not enter the tunnel. Their
// sockets are protected, so they leave by the physical network. Any other value (or none) leaves everything to the tunnel.
func directRoute(p *profile, prot Protector, cfg *tun.Config) {
	region := geo.Lookup(p.Bypass)
	if region == nil {
		return
	}
	control, _ := dialHooks(p, prot)
	servers := p.BootstrapDNS
	if p.DirectDNS != "" {
		servers = []string{p.DirectDNS}
	}
	if len(servers) == 0 {
		servers = region.DNS
	}
	cfg.Direct = region.IsIP
	cfg.DirectName = region.IsName
	cfg.DialDirect = func(ctx context.Context, addr string) (net.Conn, error) {
		d := net.Dialer{Timeout: 15 * time.Second, Control: control}
		return d.DialContext(ctx, "tcp", addr)
	}
	var next atomic.Uint32
	cfg.DirectDNS = func(ctx context.Context, q []byte) ([]byte, error) {
		var last error
		for i := range servers { // the next server when one does not answer
			s := servers[(int(next.Load())+i)%len(servers)]
			ans, err := exchangeDNS(ctx, control, s, q)
			if err == nil {
				next.Store(uint32((int(next.Load()) + i) % len(servers)))
				return ans, nil
			}
			last = err
			if ctx.Err() != nil {
				break
			}
		}
		return nil, last
	}
}

// exchangeDNS asks one query of server over UDP, and over TCP when the answer is cut short.
func exchangeDNS(ctx context.Context, control func(string, string, syscall.RawConn) error, server string, q []byte) ([]byte, error) {
	dl, ok := ctx.Deadline()
	if !ok || time.Until(dl) > 4*time.Second {
		dl = time.Now().Add(4 * time.Second)
	}
	d := net.Dialer{Control: control, Deadline: dl}
	c, err := d.DialContext(ctx, "udp", server)
	if err != nil {
		return nil, err
	}
	_ = c.SetDeadline(dl)
	_, err = c.Write(q)
	if err == nil {
		buf := make([]byte, 4096)
		var n int
		if n, err = c.Read(buf); err == nil {
			c.Close()
			if n < 12 || buf[0] != q[0] || buf[1] != q[1] {
				return nil, errors.New("dns: wrong answer")
			}
			if buf[2]&0x02 == 0 { // not truncated
				return buf[:n], nil
			}
			return exchangeDNSTCP(ctx, control, server, q, dl)
		}
	}
	c.Close()
	return nil, err
}

func exchangeDNSTCP(ctx context.Context, control func(string, string, syscall.RawConn) error, server string, q []byte, dl time.Time) ([]byte, error) {
	d := net.Dialer{Control: control, Deadline: dl}
	c, err := d.DialContext(ctx, "tcp", server)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	_ = c.SetDeadline(dl)
	msg := binary.BigEndian.AppendUint16(nil, uint16(len(q)))
	if _, err := c.Write(append(msg, q...)); err != nil {
		return nil, err
	}
	var l [2]byte
	if _, err := io.ReadFull(c, l[:]); err != nil {
		return nil, err
	}
	ans := make([]byte, binary.BigEndian.Uint16(l[:]))
	_, err = io.ReadFull(c, ans)
	return ans, err
}
