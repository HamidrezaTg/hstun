package mobile

import (
	"context"
	"log/slog"
	"net"

	"hstun/internal/client"
	"hstun/internal/config"
	"hstun/internal/proto"
	"hstun/internal/tun"
)

// upstream is what a running tunnel sends its streams to: an hstun exit (client.Client) or a pool of them.
// The VPN mode's packet stack, the local SOCKS5 proxy, the DNS answers and the app's lookups (exit IP,
// subscriptions) all go through it.
type upstream interface {
	// Dial opens a TCP connection to addr ("host:port") through the tunnel.
	Dial(ctx context.Context, addr string) (net.Conn, error)
	// OpenUDP, UDPLevel and IsRealtime feed the packet stack (nil/none = no UDP).
	OpenUDP(ctx context.Context, first proto.UDPDest, flags byte) (tun.Assoc, error)
	UDPLevel() int
	IsRealtime(dst proto.UDPDest) bool
	// SocksAddr is the local SOCKS5 proxy, or nil.
	SocksAddr() net.Addr
	// Reconnect drops what is connected so it dials again (a network change).
	Reconnect()
	// FillStats adds the upstream's own figures to the Stats map.
	FillStats(out map[string]any)
	// Run blocks until ctx is cancelled and the upstream has shut down.
	Run(ctx context.Context)
}

// stopUpstream releases what a started upstream holds when it never ran (Run closes the rest itself).
func stopUpstream(up upstream) {
	if pl, ok := up.(*Pool); ok && pl.proxy != nil {
		_ = pl.proxy.l.Close()
	}
}

// hstunUpstream is an hstun exit.
type hstunUpstream struct{ c *client.Client }

func (u hstunUpstream) Dial(ctx context.Context, addr string) (net.Conn, error) {
	return u.c.Dial(ctx, addr)
}
func (u hstunUpstream) OpenUDP(ctx context.Context, first proto.UDPDest, flags byte) (tun.Assoc, error) {
	a, err := u.c.OpenUDP(ctx, first, flags)
	if err != nil {
		return nil, err // not a nil *dgram.Assoc inside a non-nil interface
	}
	return a, nil
}
func (u hstunUpstream) UDPLevel() int                   { return u.c.UDPLevel() }
func (u hstunUpstream) IsRealtime(d proto.UDPDest) bool { return u.c.IsRealtime(d) }
func (u hstunUpstream) SocksAddr() net.Addr             { return u.c.SocksAddr() }
func (u hstunUpstream) Reconnect()                      { u.c.Reconnect() }
func (u hstunUpstream) Run(ctx context.Context)         { u.c.Run(ctx) }
func (u hstunUpstream) FillStats(out map[string]any) {
	c := u.c
	opened, failed := c.StreamCounts()
	out["carrier"] = c.Carrier()
	out["sessions"] = c.Sessions()
	out["streams"] = opened
	out["stream_errors"] = failed
	out["bytes_down"], out["bytes_up"] = c.ByteCounts()
	out["udp_level"] = c.UDPLevel()
	if list, _ := c.Edges().Stats(); len(list) > 0 {
		out["edges"] = list // what the live tunnel moved through each connect address (the app verifies edges with it)
	}
	if s := c.UDPStats(); s != nil {
		out["udp_assocs"], out["udp_out"], out["udp_in"] = s["associations"], s["datagrams_out"], s["datagrams_in"]
		out["udp_drops"], out["udp_denied"] = s["drops"], s["denied"]
	}
}

// newHstunUpstream builds the client for a profile and starts its listeners.
func newHstunUpstream(cfg *config.ClientFile, p *profile, prot Protector, log *slog.Logger) (upstream, error) {
	c, err := client.New(cfg, log)
	if err != nil {
		return nil, err
	}
	control, resolver := dialHooks(p, prot)
	c.SetDialer(control, resolver)
	if err := c.Listen(); err != nil {
		return nil, err
	}
	return hstunUpstream{c: c}, nil
}
