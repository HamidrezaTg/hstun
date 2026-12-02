// Package cfedge finds clean Cloudflare edge addresses from the device's current network: it draws random addresses from
// Cloudflare's published IPv4 ranges (ips-v4.txt), adds the path's own and earlier good ones, ranks them with the TLS-handshake
// scan of package client (least loss first, then the lowest median time) within a small budget, and keeps the best few as the
// path's connect list. Which addresses work differs from one ISP to the next, so the app stores the result per network.
package cfedge

import (
	"context"
	_ "embed"
	"fmt"
	"math/rand/v2"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"

	"hstun/internal/client"
)

//go:embed ips-v4.txt
var rangesTxt string

var (
	rangesOnce sync.Once
	ranges     []netip.Prefix
)

// Ranges returns Cloudflare's published IPv4 ranges.
func Ranges() []netip.Prefix {
	rangesOnce.Do(func() {
		for _, l := range strings.Split(rangesTxt, "\n") {
			l = strings.TrimSpace(l)
			if l == "" || strings.HasPrefix(l, "#") {
				continue
			}
			if p, err := netip.ParsePrefix(l); err == nil && p.Addr().Is4() {
				ranges = append(ranges, p.Masked())
			}
		}
	})
	return ranges
}

// Contains reports whether ip is inside one of Cloudflare's IPv4 ranges.
func Contains(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.Is4() {
		return false
	}
	for _, p := range Ranges() {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// Draw returns up to n distinct random IPv4 addresses from the ranges, each range chosen in proportion to its size, never the network
// or broadcast address of a /24 (.0 and .255), and none in exclude (plain "ip" strings).
func Draw(r *rand.Rand, n int, exclude map[string]bool) []string {
	rs := Ranges()
	var total uint64
	for _, p := range rs {
		total += uint64(1) << (32 - p.Bits())
	}
	out := make([]string, 0, n)
	seen := map[string]bool{}
	for tries := 0; len(out) < n && tries < n*20 && total > 0; tries++ {
		k := r.Uint64N(total)
		for _, p := range rs {
			size := uint64(1) << (32 - p.Bits())
			if k >= size {
				k -= size
				continue
			}
			b := p.Addr().As4()
			v := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
			v += uint32(k)
			a := netip.AddrFrom4([4]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)})
			if v&0xff != 0 && v&0xff != 0xff && !seen[a.String()] && !exclude[a.String()] {
				seen[a.String()] = true
				out = append(out, a.String())
			}
			break
		}
	}
	return out
}

// Options bound one scan.
type Options struct {
	Random         int           // random addresses to draw (0 = none: only the path's own and stored ones)
	Keep           int           // how many best addresses to return (default 5)
	BudgetBytes    int64         // estimated traffic cap (default 1 MB)
	HandshakeBytes int64         // estimated bytes of one handshake attempt (default 6 KB)
	Timeout        time.Duration // one handshake (default 4 s)
	Rand           *rand.Rand    // nil = a fresh one
}

// refineTop and refineTries: the best answers of the first pass are measured again, so one lucky handshake does not rank first.
const (
	refineTop   = 10
	refineTries = 2
	defaultKeep = 5
)

// Scanner runs the handshakes: ScanFunc(ctx, addrs, tries, timeout) ranks addr:port strings (client.ScanEdgesDial in production).
type Scanner func(ctx context.Context, addrs []string, tries int, timeout time.Duration) ([]client.EdgeResult, error)

// Result is what a scan found.
type Result struct {
	Best     []string            // up to Keep "ip:port", best first
	Results  []client.EdgeResult // the ranked ones that answered (at most 20)
	Attempts int                 // handshakes tried
	Bytes    int64               // estimated traffic
	Drawn    int                 // random addresses that were tried
}

// normalize fills the defaults and returns how many addresses the first pass may try: the budget's attempts minus the refinement's.
func (o *Options) normalize() (maxFirst int) {
	if o.Keep <= 0 {
		o.Keep = defaultKeep
	}
	if o.BudgetBytes <= 0 {
		o.BudgetBytes = 1 << 20
	}
	if o.HandshakeBytes <= 0 {
		o.HandshakeBytes = 6 << 10
	}
	if o.Timeout <= 0 {
		o.Timeout = 4 * time.Second
	}
	if o.Rand == nil {
		o.Rand = rand.New(rand.NewPCG(uint64(time.Now().UnixNano()), 0x9e3779b97f4a7c15))
	}
	attempts := int(o.BudgetBytes / o.HandshakeBytes)
	return max(attempts-refineTop*refineTries, 1)
}

// normAddr gives "ip:port" (port 443 when none); "" for something that is not an address.
func normAddr(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if _, _, err := net.SplitHostPort(s); err == nil {
		return s
	}
	if a, err := netip.ParseAddr(strings.Trim(s, "[]")); err == nil {
		return net.JoinHostPort(a.String(), "443")
	}
	return ""
}

// Run scans the path's own edges and the stored ones (known, tried first and always kept in the pass) plus o.Random drawn
// addresses, within the budget, and returns the best. The first pass is one handshake per address; the best of it get refineTries more.
func Run(ctx context.Context, scan Scanner, own, stored []string, o Options) (Result, error) {
	maxFirst := o.normalize()
	var cands []string
	have := map[string]bool{}
	hosts := map[string]bool{}
	add := func(list []string) {
		for _, s := range list {
			a := normAddr(s)
			if a == "" || have[a] {
				continue
			}
			have[a] = true
			h, _, _ := net.SplitHostPort(a)
			hosts[h] = true
			cands = append(cands, a)
		}
	}
	add(own)
	add(stored)
	var drawn []string
	if o.Random > 0 {
		for _, ip := range Draw(o.Rand, o.Random, hosts) {
			drawn = append(drawn, net.JoinHostPort(ip, "443"))
		}
	}
	if len(cands) > maxFirst {
		cands = cands[:maxFirst] // the known ones that do not fit are the last of a long list
	}
	room := maxFirst - len(cands)
	if len(drawn) > room {
		drawn = drawn[:max(room, 0)]
	}
	cands = append(cands, drawn...)
	var res Result
	res.Drawn = len(drawn)
	if len(cands) == 0 {
		return res, fmt.Errorf("cfedge: no addresses to scan")
	}
	first, err := scan(ctx, cands, 1, o.Timeout)
	res.Attempts += len(cands)
	if err != nil && len(first) == 0 {
		res.Bytes = int64(res.Attempts) * o.HandshakeBytes
		return res, err
	}
	var top []string
	for _, r := range first {
		if r.OK > 0 && len(top) < refineTop {
			top = append(top, r.Addr)
		}
	}
	final := []client.EdgeResult(nil)
	inTop := map[string]bool{}
	if len(top) > 0 && ctx.Err() == nil {
		second, _ := scan(ctx, top, refineTries, o.Timeout)
		res.Attempts += len(top) * refineTries
		final = append(final, second...)
		for _, t := range top {
			inTop[t] = true
		}
	}
	for _, r := range first {
		if r.OK > 0 && !inTop[r.Addr] {
			final = append(final, r)
		}
	}
	res.Bytes = int64(res.Attempts) * o.HandshakeBytes
	// the refined ones were ranked together by the scanner; the rest keep their first-pass order after them
	res.Best = client.Suggest(final, o.Keep)
	for i, r := range final {
		if i >= 20 {
			break
		}
		res.Results = append(res.Results, r)
	}
	return res, ctx.Err()
}

// Check says whether a path goes through Cloudflare: true (reason "edges") when it lists connect edges, or (reason "dns") when the
// server's host name resolves to an address in Cloudflare's published ranges; an IP literal is looked up in the ranges directly.
func Check(ctx context.Context, server string, edges []string, resolver *net.Resolver) (cloudflare bool, reason string) {
	if len(edges) > 0 {
		return true, "edges"
	}
	host, _, err := net.SplitHostPort(server)
	if err != nil {
		host = server
	}
	if a, err := netip.ParseAddr(host); err == nil {
		return Contains(a), ""
	}
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	ips, err := resolver.LookupNetIP(ctx, "ip4", host)
	if err == nil {
		for _, ip := range ips {
			if Contains(ip) {
				return true, "dns"
			}
		}
	}
	return false, ""
}
