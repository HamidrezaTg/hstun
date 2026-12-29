// Package geo answers "is this address or name Iranian" for the tunnel's direct route: the app can send traffic to
// Iranian sites (banks, government and local services, which often refuse foreign addresses) outside the tunnel.
// The IPv4 ranges are the ones registered to Iran at RIPE NCC (iran_ipv4.txt, made by scripts/gen-iran-ranges.sh).
package geo

import (
	_ "embed"
	"net/netip"
	"sort"
	"strings"
	"sync"
)

//go:embed iran_ipv4.txt
var iranRanges string

var (
	once  sync.Once
	first []uint32 // start of each range, sorted
	last  []uint32 // end of the same range (inclusive)
)

func load() {
	for _, line := range strings.Split(iranRanges, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' {
			continue
		}
		p, err := netip.ParsePrefix(line)
		if err != nil || !p.Addr().Is4() {
			continue
		}
		a := p.Masked().Addr().As4()
		lo := uint32(a[0])<<24 | uint32(a[1])<<16 | uint32(a[2])<<8 | uint32(a[3])
		hi := lo | (^uint32(0) >> uint(p.Bits()))
		first, last = append(first, lo), append(last, hi)
	}
	// the file is sorted, but a hand edit must not break the search
	idx := make([]int, len(first))
	for i := range idx {
		idx[i] = i
	}
	sort.Slice(idx, func(a, b int) bool { return first[idx[a]] < first[idx[b]] })
	f, l := make([]uint32, len(first)), make([]uint32, len(first))
	for i, j := range idx {
		f[i], l[i] = first[j], last[j]
	}
	first, last = f, l
}

// Ranges is how many ranges the list holds.
func Ranges() int { once.Do(load); return len(first) }

// IsIranIP reports whether ip is in a range registered to Iran. IPv6 and private addresses are not.
func IsIranIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.Is4() {
		return false
	}
	once.Do(load)
	a := ip.As4()
	v := uint32(a[0])<<24 | uint32(a[1])<<16 | uint32(a[2])<<8 | uint32(a[3])
	i := sort.Search(len(first), func(i int) bool { return first[i] > v }) - 1
	return i >= 0 && v <= last[i]
}

// IsIranName reports whether a DNS name is under .ir (or the Persian IDN top level "ایران").
func IsIranName(name string) bool {
	name = strings.ToLower(strings.TrimSuffix(name, "."))
	return name == "ir" || strings.HasSuffix(name, ".ir") || name == "xn--mgba3a4f16a" || strings.HasSuffix(name, ".xn--mgba3a4f16a")
}
