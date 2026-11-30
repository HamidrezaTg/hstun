package entry

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"hstun/internal/dgram"
	"hstun/internal/proto"
	"hstun/internal/socks5"
)

// UDPCounters are the entry's UDP figures (SOCKS5 UDP ASSOCIATE and the device core).
type UDPCounters struct {
	dgram.Counters              // Out: sent into the tunnel, In: replies, Drops: full queues
	Assocs         atomic.Int64 // tunnel associations opened
	Refused        atomic.Int64 // UDP ASSOCIATE requests refused (no exit with udp) or streams the exit refused
	Denied         atomic.Int64 // datagrams dropped here: QUIC blocked, fragments, a port the exit does not carry, a stranger
	Realtime       atomic.Int64 // associations opened as realtime (see realtime.go)
	RealtimeOnRT   atomic.Int64 // of those, the ones that went to a realtime session
	Learned        atomic.Int64 // destinations learned as voice-like (rule 3)
}

// UDPStats is the /stats view of the entry's UDP counters.
func (e *Entry) UDPStats() map[string]int64 {
	u := &e.UDP
	return map[string]int64{
		"associations": u.Assocs.Load(), "refused": u.Refused.Load(), "denied": u.Denied.Load(),
		"datagrams_out": u.Out.Load(), "datagrams_in": u.In.Load(), "drops": u.Drops.Load(),
		"realtime": u.Realtime.Load(), "realtime_on_session": u.RealtimeOnRT.Load(), "realtime_learned": u.Learned.Load(),
		"realtime_sessions": int64(e.Hub.RealtimeCount()),
	}
}

// OpenUDP opens one association through the tunnel to first, with the flags of
// proto.UDPOpenPayload. The first datagram may be sent at once. The entry adds
// proto.UDPFlagRealtime itself when the realtime rule (realtime.go) says so; a
// realtime association goes to the realtime session when one can be had.
func (e *Entry) OpenUDP(ctx context.Context, first proto.UDPDest, flags byte) (*dgram.Assoc, error) {
	need := proto.UDPAll
	if first.Port == 53 {
		need = proto.UDPDNS
	}
	if flags&proto.UDPFlagDNS == 0 && e.rt.Is(first) {
		flags |= proto.UDPFlagRealtime
	}
	p, err := proto.UDPOpenPayload(flags, first)
	if err != nil {
		return nil, err
	}
	rt := flags&proto.UDPFlagRealtime != 0
	st, onRT, err := e.Hub.OpenUDP(ctx, p, need, rt)
	if err != nil {
		e.UDP.Refused.Add(1)
		return nil, err
	}
	e.UDP.Assocs.Add(1)
	if rt {
		e.UDP.Realtime.Add(1)
		if onRT {
			e.UDP.RealtimeOnRT.Add(1)
		}
	}
	return dgram.New(st, dgram.Options{
		ExpectReply: true, Counters: &e.UDP.Counters,
		OnSend: e.rt.watch(first, flags, func() { e.UDP.Learned.Add(1) }),
	}), nil
}

// IsRealtime says whether an association to first would be opened as realtime now.
func (e *Entry) IsRealtime(first proto.UDPDest) bool { return e.rt.Is(first) }

// udpAllowed says whether a datagram to port may go into the tunnel now.
func (e *Entry) udpAllowed(port uint16, quicBlocked bool) bool {
	if port == 443 && quicBlocked {
		return false
	}
	lvl := e.Hub.UDPLevel()
	return lvl == proto.UDPAll || (lvl == proto.UDPDNS && port == 53)
}

// serveUDPAssociate runs one SOCKS5 UDP ASSOCIATE (RFC 1928 section 7): a relay
// socket next to the SOCKS listener takes the client's datagrams and sends them
// through one tunnel association; replies come back with their source address.
// It lasts as long as the TCP control connection. Only the client's own IP and
// the port it named may send to the relay; when it named port 0 the first
// sender is taken, and a datagram from another port of that IP then ends the
// association (someone else is racing for it). Fragmented datagrams
// (FRAG != 0) are dropped.
func (e *Entry) serveUDPAssociate(ctx context.Context, c net.Conn, hint string) {
	defer c.Close()
	if e.Hub.UDPLevel() == proto.UDPNone {
		e.UDP.Refused.Add(1)
		_ = socks5.WriteReply(c, socks5.CmdNotSupported)
		return
	}
	local, _ := netip.ParseAddrPort(c.LocalAddr().String())
	peer, _ := netip.ParseAddrPort(c.RemoteAddr().String())
	relay, err := net.ListenUDP("udp", &net.UDPAddr{IP: local.Addr().AsSlice()})
	if err != nil {
		_ = socks5.WriteReply(c, 1)
		return
	}
	defer relay.Close()
	bind := netip.AddrPortFrom(local.Addr().Unmap(), uint16(relay.LocalAddr().(*net.UDPAddr).Port))
	if err := socks5.WriteReplyAddr(c, socks5.OK, bind); err != nil {
		return
	}
	_ = c.SetDeadline(time.Time{})
	var client atomic.Pointer[netip.AddrPort] // locked to the port the client named, or to the first sender
	named := false
	if h, err := netip.ParseAddrPort(hint); err == nil && h.Port() != 0 {
		ap := netip.AddrPortFrom(peer.Addr().Unmap(), h.Port())
		client.Store(&ap)
		named = true
	}
	quicBlocked := e.socks.QUIC != "allow"

	actx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() { // the association ends with the control connection
		var b [1]byte
		_, _ = c.Read(b[:])
		cancel()
		_ = relay.Close()
	}()

	var mu sync.Mutex
	var as *dgram.Assoc
	defer func() {
		mu.Lock()
		if as != nil {
			as.Close()
		}
		mu.Unlock()
	}()
	back := func(a *dgram.Assoc) {
		buf := make([]byte, 0, 2048)
		for {
			d, err := a.Recv()
			if err != nil {
				if errors.Is(err, dgram.ErrRefused) {
					e.UDP.Refused.Add(1)
				}
				return
			}
			to := client.Load()
			if to == nil {
				continue
			}
			pkt, err := socks5.AppendUDP(buf[:0], d.Addr, d.Data)
			if err != nil {
				continue
			}
			_, _ = relay.WriteToUDPAddrPort(pkt, *to)
		}
	}
	buf := make([]byte, 65535)
	for {
		_ = relay.SetReadDeadline(time.Now().Add(e.idle))
		n, from, err := relay.ReadFromUDPAddrPort(buf)
		if err != nil {
			return // closed, or no datagram for idle_timeout
		}
		from = netip.AddrPortFrom(from.Addr().Unmap(), from.Port())
		if from.Addr() != peer.Addr().Unmap() {
			e.UDP.Denied.Add(1)
			continue
		}
		if cl := client.Load(); cl == nil {
			client.Store(&from)
		} else if *cl != from {
			e.UDP.Denied.Add(1)
			if !named {
				// On loopback every local program has the client's IP. Without a
				// named port the relay took the first sender; a second port means
				// another program raced the client for the relay (audit F3-02), so
				// the association ends instead of serving whichever came first.
				return
			}
			continue
		}
		dst, data, err := socks5.ParseUDP(buf[:n])
		if err != nil || !e.udpAllowed(dst.Port, quicBlocked) {
			e.UDP.Denied.Add(1)
			continue
		}
		d := dgram.Datagram{Addr: dst, Data: append([]byte(nil), data...)}
		mu.Lock()
		if as == nil || isDone(as) {
			octx, ocancel := context.WithTimeout(actx, 10*time.Second)
			a, err := e.OpenUDP(octx, dst, 0)
			ocancel()
			if err != nil {
				mu.Unlock()
				e.UDP.Denied.Add(1)
				continue
			}
			as = a
			go back(a)
		}
		as.Send(d)
		mu.Unlock()
	}
}

func isDone(a *dgram.Assoc) bool {
	select {
	case <-a.Done():
		return true
	default:
		return false
	}
}
