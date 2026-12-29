// Package geo answers "is this address or name from country X" for the tunnel's direct route: the app can send traffic to a
// country's own sites (banks, government and local services, which often refuse foreign addresses, or are simply faster
// without the detour) outside the tunnel. The IPv4 ranges are the ones registered to the country in the regional internet
// registries (data/<cc>.txt, made by scripts/gen-geo-ranges.sh); the names are the country's top-level domains plus a short
// list of well-known domestic sites (regions.go, data/<cc>.names).
package geo

import (
	"embed"
	"net/netip"
	"sort"
	"strings"
	"sync"
)

//go:embed data/*
var files embed.FS

// Region is one country's direct list.
type Region struct {
	// Code is the lowercase ISO 3166 code ("ir").
	Code string
	// DNS are the resolvers that answer for the country's names (host:port), in order; used when the profile names none.
	DNS []string

	suffixes []string // names under these are the country's ("ir", "xn--mgba3a4f16a")
	once     sync.Once
	first    []uint32 // start of each range, sorted
	last     []uint32 // end of the same range (inclusive)
	names    []string // well-known domestic sites, as suffixes
}

var (
	byCode   = map[string]*Region{}
	codesAll []string
)

func register(r *Region) {
	byCode[r.Code] = r
	codesAll = append(codesAll, r.Code)
}

// Lookup returns the region for a country code (any case), or nil when the app has no list for it.
func Lookup(code string) *Region { return byCode[strings.ToLower(strings.TrimSpace(code))] }

// Codes are the country codes the app has lists for, in the order the app offers them.
func Codes() []string { return append([]string(nil), codesAll...) }

func (r *Region) load() {
	r.once.Do(func() {
		if b, err := files.ReadFile("data/" + r.Code + ".txt"); err == nil {
			for _, line := range strings.Split(string(b), "\n") {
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
				r.first, r.last = append(r.first, lo), append(r.last, hi)
			}
		}
		// the files are sorted, but a hand edit must not break the search
		idx := make([]int, len(r.first))
		for i := range idx {
			idx[i] = i
		}
		sort.Slice(idx, func(a, b int) bool { return r.first[idx[a]] < r.first[idx[b]] })
		f, l := make([]uint32, len(r.first)), make([]uint32, len(r.first))
		for i, j := range idx {
			f[i], l[i] = r.first[j], r.last[j]
		}
		r.first, r.last = f, l
		if b, err := files.ReadFile("data/" + r.Code + ".names"); err == nil {
			for _, line := range strings.Split(string(b), "\n") {
				line = strings.ToLower(strings.TrimSpace(line))
				if line != "" && line[0] != '#' {
					r.names = append(r.names, line)
				}
			}
		}
	})
}

// Ranges is how many address ranges the list holds.
func (r *Region) Ranges() int { r.load(); return len(r.first) }

// IsIP reports whether ip is in a range registered to the country. IPv6 and private addresses are not.
func (r *Region) IsIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.Is4() {
		return false
	}
	r.load()
	a := ip.As4()
	v := uint32(a[0])<<24 | uint32(a[1])<<16 | uint32(a[2])<<8 | uint32(a[3])
	i := sort.Search(len(r.first), func(i int) bool { return r.first[i] > v }) - 1
	return i >= 0 && v <= r.last[i]
}

// IsName reports whether a DNS name belongs to the country: under one of its top-level domains, or one of its well-known sites.
func (r *Region) IsName(name string) bool {
	name = strings.ToLower(strings.TrimSuffix(name, "."))
	if name == "" {
		return false
	}
	for _, s := range r.suffixes {
		if name == s || strings.HasSuffix(name, "."+s) {
			return true
		}
	}
	r.load()
	for _, s := range r.names {
		if name == s || strings.HasSuffix(name, "."+s) {
			return true
		}
	}
	return false
}

// IsIranIP and IsIranName are the Iranian list (kept for the first version of the direct route).
func IsIranIP(ip netip.Addr) bool { return Lookup("ir").IsIP(ip) }
func IsIranName(name string) bool { return Lookup("ir").IsName(name) }
