package mobile

import (
	"encoding/json"
	"fmt"
	"log/slog"

	"hstun/internal/client"
	"hstun/internal/tun"
	"hstun/internal/wintun"
)

// VPNOptions are the Windows VPN mode's settings (JSON for StartVPN).
type VPNOptions struct {
	// Wintun is the full path of the app's wintun.dll; empty = the system's search path.
	Wintun string `json:"wintun"`
	// Adapter is the adapter's name (default PTunnel).
	Adapter string `json:"adapter"`
}

// winProtector keeps the tunnel's sockets on the physical interface.
type winProtector struct{ idx uint32 }

func (w winProtector) Protect(fd int) bool { return wintun.Bind(uintptr(fd), w.idx) }

// StartVPN runs the tunnel in VPN mode on Windows: a Wintun adapter that
// carries every program's traffic (routes 0.0.0.0/1 and 128.0.0.0/1, DNS
// answered through the tunnel, IPv6 routed in and refused) while the tunnel's
// own connections stay on the interface that had the default route when it
// started (IP_UNICAST_IF). Needs administrator rights. Stop removes the
// adapter, and its routes and DNS with it.
func StartVPN(profileJSON, optionsJSON string) error {
	var o VPNOptions
	if optionsJSON != "" {
		if err := json.Unmarshal([]byte(optionsJSON), &o); err != nil {
			return fmt.Errorf("vpn options: %w", err)
		}
	}
	Stop() // the old adapter's routes must be gone before the physical interface is looked up
	name := orStr(o.Adapter, "PTunnel")
	idx, err := wintun.PhysicalIndex(name)
	if err != nil {
		return err
	}
	if err := wintun.LoadDLL(o.Wintun); err != nil {
		return err
	}
	open := func(p *profile, c *client.Client, log *slog.Logger) (closer, func() map[string]int64, error) {
		mtu := p.MTU
		if mtu == 0 {
			mtu = 1420 // leaves room for the physical path's headers
		}
		a, err := wintun.Open(name, mtu)
		if err != nil {
			return nil, nil, err
		}
		cfg := tunConfig(p, c, log)
		cfg.MTU = uint32(mtu)
		st, err := tun.NewWithDevice(a, cfg)
		if err != nil {
			a.Close()
			return nil, nil, err
		}
		log.Info("wintun adapter up", "name", a.Name, "physical_if", idx)
		return st, tunStats(st.Stack), nil
	}
	return start(profileJSON, open, winProtector{idx: idx})
}
