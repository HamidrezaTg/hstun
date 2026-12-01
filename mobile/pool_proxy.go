package mobile

import (
	"context"
	"net"
	"time"

	"hstun/internal/netx"
	"hstun/internal/socks5"
)

// The pool's local SOCKS5 proxy (proxy mode): CONNECT only, through the pool's Dial; UDP ASSOCIATE is refused (the VPN mode
// carries UDP). It listens where the profile says, with the profile's credentials when it sets them.

type poolProxy struct {
	l    net.Listener
	auth *socks5.Auth
}

func (pl *Pool) listenProxy(p *profile) error {
	l, err := net.Listen("tcp", p.ProxyListen)
	if err != nil {
		return err
	}
	pp := &poolProxy{l: l}
	if p.ProxyUser != "" {
		pp.auth = &socks5.Auth{User: p.ProxyUser, Pass: p.ProxyPass}
	}
	pl.proxy = pp
	return nil
}

func (pp *poolProxy) serve(ctx context.Context, pl *Pool) {
	for {
		c, err := pp.l.Accept()
		if err != nil {
			return
		}
		netx.Tune(c)
		go func() {
			_ = c.SetDeadline(time.Now().Add(10 * time.Second))
			cmd, addr, err := socks5.ReadCommandAuth(c, pp.auth)
			if err != nil {
				_ = c.Close()
				return
			}
			if cmd != socks5.CmdConnect {
				_ = socks5.WriteReply(c, socks5.CmdNotSupported)
				_ = c.Close()
				return
			}
			dctx, cancel := context.WithTimeout(ctx, 25*time.Second)
			st, err := pl.Dial(dctx, addr)
			cancel()
			if err != nil {
				_ = socks5.WriteReply(c, 1)
				_ = c.Close()
				return
			}
			if err := socks5.WriteReply(c, socks5.OK); err != nil {
				_ = st.Close()
				_ = c.Close()
				return
			}
			_ = c.SetDeadline(time.Time{})
			netx.Pipe(c, st, 5*time.Minute)
		}()
	}
}
