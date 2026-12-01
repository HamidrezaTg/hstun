//go:build ignore

// Command gen-iran-cidrs prints the IR entries of a geoip.dat (v2ray / Xray format) as CIDR lines, sorted:
//
//	go run internal/xrun/gen-iran-cidrs.go /usr/share/v2ray/geoip.dat > list   (then put the header of iran-cidrs.txt back in front)
package main

import (
	"fmt"
	"net/netip"
	"os"
	"sort"

	"github.com/xtls/xray-core/app/router"
	"google.golang.org/protobuf/proto"
)

func main() {
	b, err := os.ReadFile(os.Args[1])
	if err != nil {
		panic(err)
	}
	var l router.GeoIPList
	if err := proto.Unmarshal(b, &l); err != nil {
		panic(err)
	}
	for _, e := range l.Entry {
		if e.CountryCode != "IR" {
			continue
		}
		var out []netip.Prefix
		for _, c := range e.Cidr {
			a, ok := netip.AddrFromSlice(c.Ip)
			if !ok {
				continue
			}
			out = append(out, netip.PrefixFrom(a.Unmap(), int(c.Prefix)))
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Addr().Less(out[j].Addr()) })
		for _, p := range out {
			fmt.Println(p)
		}
	}
}
