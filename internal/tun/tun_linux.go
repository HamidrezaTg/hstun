package tun

import (
	"fmt"

	"gvisor.dev/gvisor/pkg/tcpip/link/fdbased"
)

// New starts a stack on the TUN file descriptor in cfg.FD.
func New(cfg Config) (*Stack, error) {
	if cfg.MTU == 0 {
		cfg.MTU = 1500
	}
	ep, err := fdbased.New(&fdbased.Options{FDs: []int{cfg.FD}, MTU: cfg.MTU})
	if err != nil {
		return nil, fmt.Errorf("tun: %v", err)
	}
	return NewWithEndpoint(ep, cfg)
}
