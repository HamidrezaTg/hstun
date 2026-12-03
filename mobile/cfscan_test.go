//go:build linux

package mobile

import (
	"encoding/json"
	"net"
	"strings"
	"testing"

	"hstun/internal/pair"
)

func cfAnswer(t *testing.T, profile map[string]any, mode, extra string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(CFScan(profileJSON(t, profile), mode, extra, nil)), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestCFScanCheck(t *testing.T) {
	code := func(server, connect string) string {
		return (&pair.Code{Server: server, Carrier: "chunk", TLS: "system", Secret: strings.Repeat("ab", 32), Connect: connect}).String()
	}
	// edges in the code or the profile: Cloudflare-fronted
	if m := cfAnswer(t, map[string]any{"code": code("x.example:443", "104.16.0.1:443")}, "check", ""); m["cloudflare"] != true || m["reason"] != "edges" {
		t.Fatalf("code edges: %v", m)
	}
	if m := cfAnswer(t, map[string]any{"code": code("x.example:443", ""), "connect": "1.2.3.4:443"}, "check", ""); m["cloudflare"] != true {
		t.Fatalf("profile edges: %v", m)
	}
	// a server address inside Cloudflare's ranges, and one outside
	if m := cfAnswer(t, map[string]any{"code": code("104.17.1.1:443", "")}, "check", ""); m["cloudflare"] != true {
		t.Fatalf("cloudflare address: %v", m)
	}
	if m := cfAnswer(t, map[string]any{"code": code("46.0.0.1:443", "")}, "check", ""); m["cloudflare"] != false {
		t.Fatalf("other address: %v", m)
	}
	if m := cfAnswer(t, map[string]any{"code": code("46.0.0.1:443", "")}, "nonsense", ""); m["error"] == nil {
		t.Fatalf("a bad mode must be an error: %v", m)
	}
	if m := cfAnswer(t, map[string]any{"code": "junk"}, "check", ""); m["error"] == nil {
		t.Fatalf("a bad code must be an error: %v", m)
	}
}

// "rank" scans only the profile's own and the stored edges: the live exit's address ranks first, the dead one is dropped.
func TestCFScanRankUsesOwnAndStoredOnly(t *testing.T) {
	c, _ := pair.Parse(exitFor(t))
	host, port, _ := net.SplitHostPort(c.Server)
	good := net.JoinHostPort(host, port)
	c.Server = "edge.test:" + port
	c.Connect = "127.0.0.1:1"
	m := cfAnswer(t, map[string]any{"code": c.String()}, "rank", good)
	best, _ := m["best"].([]any)
	if len(best) != 1 || best[0] != good || m["drawn"] != float64(0) {
		t.Fatalf("rank: %v", m)
	}
}
