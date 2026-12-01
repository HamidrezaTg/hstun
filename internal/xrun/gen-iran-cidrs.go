//go:build ignore

// Command gen-iran-cidrs prints the Iranian (IR) address ranges of a RIPE NCC delegation file as CIDR lines
// (IPv4, then IPv6), sorted, with the header of iran-cidrs.txt:
//
//	curl -fsSO https://ftp.ripe.net/pub/stats/ripencc/delegated-ripencc-extended-latest
//	go run internal/xrun/gen-iran-cidrs.go delegated-ripencc-extended-latest > internal/xrun/iran-cidrs.txt
//
// Only "allocated" and "assigned" records count. An IPv4 record (start address and size) becomes the fewest CIDRs that
// cover it exactly.
package main

import (
	"bufio"
	"fmt"
	"math/bits"
	"net/netip"
	"os"
	"sort"
	"strconv"
	"strings"
)

func main() {
	f, err := os.Open(os.Args[1])
	if err != nil {
		panic(err)
	}
	defer f.Close()
	var serial string
	var v4, v6 []netip.Prefix
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		p := strings.Split(sc.Text(), "|")
		if len(p) >= 7 && p[0] == "2" {
			serial = p[5] // version line: 2|ripencc|serial|records|start|end|utc
			continue
		}
		if len(p) < 7 || p[1] != "IR" || (p[2] != "ipv4" && p[2] != "ipv6") || (p[6] != "allocated" && p[6] != "assigned") {
			continue
		}
		start, err := netip.ParseAddr(p[3])
		if err != nil {
			panic(err)
		}
		n, err := strconv.ParseUint(p[4], 10, 64)
		if err != nil {
			panic(err)
		}
		switch p[2] {
		case "ipv4":
			v4 = append(v4, cover(start, n)...)
		case "ipv6":
			v6 = append(v6, netip.PrefixFrom(start, int(n)))
		}
	}
	if err := sc.Err(); err != nil {
		panic(err)
	}
	less := func(l []netip.Prefix) func(i, j int) bool {
		return func(i, j int) bool { return l[i].Addr().Less(l[j].Addr()) }
	}
	sort.Slice(v4, less(v4))
	sort.Slice(v6, less(v6))
	fmt.Println("# Iranian address ranges (IR) for the \"Iran sites direct\" setting, one CIDR per line (IPv4 and IPv6).")
	fmt.Printf("# Source: RIPE NCC delegated-ripencc-extended-latest (date %s), country IR, allocated and assigned.\n", serial)
	fmt.Println("# Regenerate: see internal/xrun/gen-iran-cidrs.go.")
	for _, l := range [][]netip.Prefix{v4, v6} {
		for _, p := range l {
			fmt.Println(p)
		}
	}
}

// cover returns the CIDRs that cover exactly n IPv4 addresses from start.
func cover(start netip.Addr, n uint64) []netip.Prefix {
	b := start.As4()
	a := uint64(b[0])<<24 | uint64(b[1])<<16 | uint64(b[2])<<8 | uint64(b[3])
	var out []netip.Prefix
	for n > 0 {
		size := uint64(1) << bits.TrailingZeros64(a|1<<32) // the largest block aligned at a
		for size > n {
			size >>= 1
		}
		x := uint32(a)
		out = append(out, netip.PrefixFrom(netip.AddrFrom4([4]byte{byte(x >> 24), byte(x >> 16), byte(x >> 8), byte(x)}), 32-bits.TrailingZeros64(size)))
		a += size
		n -= size
	}
	return out
}
