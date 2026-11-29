package client

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"hstun/internal/config"
)

// DefaultEdgeCandidates is what `hstun edges` tries when it is given no
// addresses besides the configured ones: one address from each of the larger
// Cloudflare anycast ranges. Which of them work from a given network changes
// from week to week, so this is a starting point, not a list of good ones.
var DefaultEdgeCandidates = []string{
	"104.16.0.1", "104.17.0.1", "104.18.0.1", "104.19.0.1", "104.20.0.1", "104.21.0.1",
	"104.22.0.1", "104.24.0.1", "104.25.0.1", "104.26.0.1", "104.27.0.1",
	"172.64.0.1", "172.65.0.1", "172.66.0.1", "172.67.0.1",
	"162.159.0.1", "188.114.96.1", "188.114.97.1", "188.114.98.1", "188.114.99.1",
}

// maxScan caps how many addresses one scan tries.
const maxScan = 256

// EdgeResult is one scanned address.
type EdgeResult struct {
	Addr   string  `json:"addr"`
	Tries  int     `json:"tries"`
	OK     int     `json:"ok"`
	Loss   float64 `json:"loss"`      // share of failed handshakes, 0..1
	Median float64 `json:"median_ms"` // median dial plus TLS time of the good tries
	Err    string  `json:"err,omitempty"`
}

// ExpandTargets turns addresses ("1.2.3.4", "1.2.3.4:443", "[::1]:443"),
// CIDR blocks ("104.16.0.0/28") and last-octet ranges ("104.16.0.1-20") into
// host:port strings; port is used where none is given. At most maxScan.
func ExpandTargets(in []string, port string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	add := func(hp string) error {
		if !seen[hp] {
			if len(out) >= maxScan {
				return fmt.Errorf("more than %d addresses; scan a smaller range", maxScan)
			}
			seen[hp] = true
			out = append(out, hp)
		}
		return nil
	}
	for _, t := range in {
		t = strings.TrimSpace(t)
		if t == "" {
			continue
		}
		switch {
		case strings.Contains(t, "/"):
			p, err := netip.ParsePrefix(t)
			if err != nil {
				return nil, fmt.Errorf("%q: %v", t, err)
			}
			if p.Addr().Is4() && p.Bits() < 24 || p.Addr().Is6() && p.Bits() < 120 {
				return nil, fmt.Errorf("%q is too large; scan a /24 (IPv4) or /120 (IPv6) at most", t)
			}
			for a := p.Masked().Addr(); p.Contains(a); a = a.Next() {
				if err := add(net.JoinHostPort(a.String(), port)); err != nil {
					return nil, err
				}
			}
		case strings.Count(t, "-") == 1 && !strings.Contains(t, ":"):
			lo, hi, _ := strings.Cut(t, "-")
			a, err := netip.ParseAddr(lo)
			if err != nil || !a.Is4() {
				return nil, fmt.Errorf("%q: a range looks like 104.16.0.1-20", t)
			}
			end, err := strconv.Atoi(hi)
			b := a.As4()
			if err != nil || end < int(b[3]) || end > 255 {
				return nil, fmt.Errorf("%q: a range looks like 104.16.0.1-20", t)
			}
			for i := int(b[3]); i <= end; i++ {
				b[3] = byte(i)
				if err := add(net.JoinHostPort(netip.AddrFrom4(b).String(), port)); err != nil {
					return nil, err
				}
			}
		default:
			if _, _, err := net.SplitHostPort(t); err == nil {
				if err := add(t); err != nil {
					return nil, err
				}
				continue
			}
			if _, err := netip.ParseAddr(strings.Trim(t, "[]")); err != nil {
				return nil, fmt.Errorf("%q is not an address, a CIDR block or a range", t)
			}
			if err := add(net.JoinHostPort(strings.Trim(t, "[]"), port)); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// ScanEdges runs `tries` TLS handshakes (the instance's SNI, fingerprint and
// certificate check) to each address and ranks them: least loss first, then the
// lowest median handshake time. It changes nothing.
func ScanEdges(ctx context.Context, cfg *config.ClientFile, addrs []string, tries int, timeout time.Duration) ([]EdgeResult, error) {
	return ScanEdgesDial(ctx, cfg, addrs, tries, timeout, nil, nil)
}

// ScanEdgesDial is ScanEdges with the socket Control hook and resolver of SetDialer
// (a device keeps the scan's sockets out of its VPN).
func ScanEdgesDial(ctx context.Context, cfg *config.ClientFile, addrs []string, tries int, timeout time.Duration,
	control func(network, address string, rc syscall.RawConn) error, resolver *net.Resolver) ([]EdgeResult, error) {
	c, err := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		return nil, err
	}
	c.SetDialer(control, resolver)
	res := make([]EdgeResult, len(addrs))
	sem := make(chan struct{}, 16)
	var wg sync.WaitGroup
	for i, a := range addrs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			r := EdgeResult{Addr: a, Tries: tries}
			var ms []float64
			for k := 0; k < tries && ctx.Err() == nil; k++ {
				tctx, cancel := context.WithTimeout(ctx, timeout)
				d, err := c.handshakeTo(tctx, a)
				cancel()
				if err != nil {
					r.Err = shortErr(err)
					continue
				}
				ms = append(ms, float64(d.Microseconds())/1000)
				time.Sleep(200 * time.Millisecond)
			}
			r.OK = len(ms)
			r.Loss = 1 - float64(r.OK)/float64(max(tries, 1))
			if len(ms) > 0 {
				slices.Sort(ms)
				r.Median = math.Round(ms[len(ms)/2]*10) / 10
				r.Err = ""
			}
			res[i] = r
		}()
	}
	wg.Wait()
	slices.SortStableFunc(res, func(a, b EdgeResult) int {
		if a.OK == 0 || b.OK == 0 {
			return b.OK - a.OK
		}
		if a.Loss != b.Loss {
			if a.Loss < b.Loss {
				return -1
			}
			return 1
		}
		switch {
		case a.Median < b.Median:
			return -1
		case a.Median > b.Median:
			return 1
		}
		return 0
	})
	return res, ctx.Err()
}

func shortErr(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	default:
		s := err.Error()
		if i := strings.LastIndex(s, ": "); i >= 0 && len(s)-i < 60 {
			s = s[i+2:]
		}
		return s
	}
}

// Suggest returns up to n addresses worth putting in `connect`: the best ones
// without loss, or with the least loss when none is clean (an empty list when
// none answered at all).
func Suggest(res []EdgeResult, n int) []string {
	var out []string
	for _, r := range res {
		if r.OK > 0 && r.Loss <= 0.25 && len(out) < n {
			out = append(out, r.Addr)
		}
	}
	return out
}
