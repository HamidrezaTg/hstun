package geo

import (
	"net/netip"
	"testing"
)

func TestIsIranIP(t *testing.T) {
	if n := Lookup("ir").Ranges(); n < 500 {
		t.Fatalf("only %d ranges loaded", n)
	}
	cases := map[string]bool{
		"2.144.0.1":     true,  // 2.144.0.0/14
		"2.147.255.255": true,  // last address of the /14
		"2.148.0.0":     false, // first address after it
		"8.8.8.8":       false,
		"1.1.1.1":       false,
		"2.57.3.5":      true, // 2.57.3.0/24
		"10.0.0.1":      false,
		"::1":           false,
	}
	for s, want := range cases {
		if got := IsIranIP(netip.MustParseAddr(s)); got != want {
			t.Errorf("IsIranIP(%s) = %v, want %v", s, got, want)
		}
	}
	if !IsIranIP(netip.MustParseAddr("::ffff:2.57.3.5")) {
		t.Error("an IPv4-mapped address must follow its IPv4 form")
	}
}

func TestIsIranName(t *testing.T) {
	for s, want := range map[string]bool{
		"bank.ir": true, "www.Digikala.IR.": true, "ir": true, "x.xn--mgba3a4f16a": true,
		"fire.com": false, "ir.example.com": false, "notir": false, "example.com.ir.evil.com": false,
	} {
		if got := IsIranName(s); got != want {
			t.Errorf("IsIranName(%q) = %v, want %v", s, got, want)
		}
	}
}

func TestRegions(t *testing.T) {
	if Lookup("xx") != nil {
		t.Error("an unknown code has no region")
	}
	if Lookup(" CN ") == nil || Lookup("Ru") == nil {
		t.Error("codes are case-insensitive and trimmed")
	}
	for _, c := range Codes() {
		r := Lookup(c)
		if r == nil || r.Ranges() < 50 || len(r.DNS) == 0 {
			t.Errorf("region %q is incomplete", c)
		}
	}
	ip := func(s string) netip.Addr { return netip.MustParseAddr(s) }
	for _, tc := range []struct {
		code, addr string
		want       bool
	}{
		{"cn", "114.114.114.114", true}, // 114DNS
		{"cn", "223.5.5.5", true},       // AliDNS
		{"cn", "8.8.8.8", false},
		{"ru", "77.88.8.8", true}, // Yandex DNS
		{"ru", "114.114.114.114", false},
		{"ir", "114.114.114.114", false},
	} {
		if got := Lookup(tc.code).IsIP(ip(tc.addr)); got != tc.want {
			t.Errorf("%s.IsIP(%s) = %v, want %v", tc.code, tc.addr, got, tc.want)
		}
	}
	for _, tc := range []struct {
		code, name string
		want       bool
	}{
		{"cn", "www.baidu.com", true}, {"cn", "shop.example.cn", true}, {"cn", "www.google.com", false}, {"cn", "notbaidu.com", false},
		{"ru", "mail.yandex.ru", true}, {"ru", "vk.com", true}, {"ru", "example.su", true}, {"ru", "example.com", false},
		{"ir", "www.digikala.com", true}, {"ir", "bank.ir", true},
	} {
		if got := Lookup(tc.code).IsName(tc.name); got != tc.want {
			t.Errorf("%s.IsName(%q) = %v, want %v", tc.code, tc.name, got, tc.want)
		}
	}
}
