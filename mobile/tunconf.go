package mobile

import (
	"log/slog"

	"hstun/internal/tun"
)

// tunConfig is the stack's configuration for a profile (every system with a VPN mode).
func tunConfig(p *profile, up upstream, log *slog.Logger, prot Protector) tun.Config {
	dns := orStr(p.DNS, "1.1.1.1:53")
	cfg := tun.Config{MTU: uint32(p.MTU), DialTCP: up.Dial, DNS: tun.DNSOverTCP(up.Dial, dns), DNSServer: dns, AllowQUIC: p.QUIC == "allow", Log: log}
	if p.UDP != "off" {
		cfg.OpenUDP, cfg.UDPLevel = up.OpenUDP, up.UDPLevel
		cfg.IsRealtime = up.IsRealtime // calls: opened in the background, on the realtime session
	}
	directRoute(p, prot, &cfg)
	return cfg
}

// tunStats are the stack's counters as Stats reports them.
func tunStats(st *tun.Stack) func() map[string]int64 {
	return func() map[string]int64 {
		return map[string]int64{
			"tcp_opened": st.Stats.TCPOpened.Load(), "tcp_failed": st.Stats.TCPFailed.Load(), "ipv6_refused": st.Stats.TCPRefusedV6.Load(),
			"dns_queries": st.Stats.DNSQueries.Load(), "dns_failed": st.Stats.DNSFailed.Load(), "udp_dropped": st.Stats.UDPDropped.Load(),
			"tcp_direct": st.Stats.TCPDirect.Load(), "dns_direct": st.Stats.DNSDirect.Load(),
			"dns_udp": st.Stats.DNSOverUDP.Load(), "quic_blocked": st.Stats.QUICBlocked.Load(), "udp_flows": st.Stats.UDPFlows.Load(),
		}
	}
}
