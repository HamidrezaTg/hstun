package mobile

import (
	"context"
	"net"
	"testing"
	"time"

	"hstun/internal/tun"
)

func TestDirectRouteOffByDefault(t *testing.T) {
	var cfg tun.Config
	directRoute(&profile{}, nil, &cfg)
	if cfg.Direct != nil || cfg.DialDirect != nil || cfg.DirectDNS != nil {
		t.Fatal("the direct route is on without bypass = ir")
	}
}

func TestDirectRouteDNSAndIranList(t *testing.T) {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	go func() {
		buf := make([]byte, 512)
		for {
			n, a, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			ans := append([]byte(nil), buf[:n]...)
			ans[2] |= 0x80
			_, _ = pc.WriteTo(append(ans, "ok"...), a)
		}
	}()
	var cfg tun.Config
	// the first resolver is a closed port: the query moves on to the next
	directRoute(&profile{Bypass: "ir", BootstrapDNS: []string{"127.0.0.1:1", pc.LocalAddr().String()}}, nil, &cfg)
	if cfg.Direct == nil || !cfg.DirectName("shop.ir") || cfg.DirectName("shop.com") {
		t.Fatal("the name rule is wrong")
	}
	q := append([]byte{0xab, 0xcd, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0}, 4, 's', 'h', 'o', 'p', 2, 'i', 'r', 0, 0, 1, 0, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ans, err := cfg.DirectDNS(ctx, q)
	if err != nil || len(ans) != len(q)+2 || ans[0] != 0xab {
		t.Fatalf("direct dns: %v %v", ans, err)
	}
}

func TestProfileBypassParses(t *testing.T) {
	p, err := parseProfile(`{"code":"x","bypass":"ir","direct_dns":"1.2.3.4:53"}`)
	if err != nil || p.Bypass != "ir" || p.DirectDNS != "1.2.3.4:53" {
		t.Fatalf("%+v %v", p, err)
	}
}
