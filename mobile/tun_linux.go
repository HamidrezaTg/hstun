package mobile

import (
	"log/slog"

	"hstun/internal/client"
	"hstun/internal/tun"
)

func startTUN(fd int, p *profile, c *client.Client, log *slog.Logger) (closer, func() map[string]int64, error) {
	dns := orStr(p.DNS, "1.1.1.1:53")
	st, err := tun.New(tun.Config{FD: fd, MTU: uint32(p.MTU), DialTCP: c.Dial, DNS: tun.DNSOverTCP(c.Dial, dns), Log: log})
	if err != nil {
		return nil, nil, err
	}
	stats := func() map[string]int64 {
		return map[string]int64{
			"tcp_opened": st.Stats.TCPOpened.Load(), "tcp_failed": st.Stats.TCPFailed.Load(), "ipv6_refused": st.Stats.TCPRefusedV6.Load(),
			"dns_queries": st.Stats.DNSQueries.Load(), "dns_failed": st.Stats.DNSFailed.Load(), "udp_dropped": st.Stats.UDPDropped.Load(),
		}
	}
	return st, stats, nil
}
