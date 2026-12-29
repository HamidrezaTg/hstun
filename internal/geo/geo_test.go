package geo

import (
	"net/netip"
	"testing"
)

func TestIsIranIP(t *testing.T) {
	if n := Ranges(); n < 500 {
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
