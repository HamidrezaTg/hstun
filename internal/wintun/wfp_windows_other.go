//go:build windows && !(amd64 || arm64)

package wintun

import "errors"

type dnsBlock struct{}

func (*dnsBlock) Close() error { return nil }

var errNoLUID = errors.New("wintun: the adapter has no LUID")

// blockDNSOutside is only built for 64-bit Windows (the WFP structures in wfp_types.go are laid out for it).
func blockDNSOutside(uint64) (*dnsBlock, error) {
	return nil, errors.New("wintun: the DNS leak block needs 64-bit Windows")
}
