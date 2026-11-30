package wintun

import (
	"errors"
	"fmt"
	"net"
	"os/exec"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
	wgtun "golang.zx2c4.com/wireguard/tun"
)

// Addresses and routes of the adapter. The tunnel answers DNS sent to DNS
// itself; IPv6 is routed in and refused there, so it cannot leak around it.
const (
	Addr4         = "10.233.0.2"
	Mask4         = "255.255.255.252"
	Gw4           = "10.233.0.1"
	Addr6         = "fd00:233::2/126"
	DNS           = "1.1.1.1"
	DNS6          = "fd00:233::1" // routed into the adapter; the tunnel answers port 53 on any address
	metric        = "1"
	ipUnicastIf   = 31 // IP_UNICAST_IF (IPPROTO_IP)
	ipv6UnicastIf = 31 // IPV6_UNICAST_IF (IPPROTO_IPV6)
)

// Adapter is a configured Wintun adapter; Close removes it, and its routes and DNS go with it.
type Adapter struct {
	wgtun.Device
	Name string
	dns  *dnsBlock
}

// Close lifts the DNS leak block and removes the adapter.
func (a *Adapter) Close() error {
	_ = a.dns.Close()
	return a.Device.Close()
}

// LoadDLL loads wintun.dll from path (the app's own copy) so the wireguard
// package finds it already loaded instead of searching for it.
func LoadDLL(path string) error {
	if path == "" {
		return nil
	}
	h, err := windows.LoadLibraryEx(path, 0, windows.LOAD_WITH_ALTERED_SEARCH_PATH)
	if err != nil {
		return fmt.Errorf("wintun: load %s: %w", path, err)
	}
	_ = h // stays loaded for the life of the process
	return nil
}

// Open creates the adapter and gives it its address, routes (0.0.0.0/1 and
// 128.0.0.0/1, ::/1 and 8000::/1, so the default routes stay as they are and
// come back by themselves), the lowest interface metric and DNS, and blocks
// DNS on every other interface (wfp_windows.go). All settings are
// "store=active" and the filters are in a dynamic WFP session: a crash or a
// reboot leaves nothing behind once the adapter and the process are gone.
func Open(name string, mtu int) (*Adapter, error) {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return nil, errors.New("the VPN mode needs administrator rights: start PTunnel with \"Run as administrator\", or use proxy mode")
	}
	dev, err := wgtun.CreateTUN(name, mtu)
	if err != nil {
		return nil, fmt.Errorf("wintun: create adapter: %w", err)
	}
	real, err := dev.Name()
	if err != nil {
		real = name
	}
	a := &Adapter{Device: dev, Name: real}
	// netsh's own key=value syntax; the adapter name has no spaces, so no quoting is needed (and Go's quoting of an
	// argument with quotes in it is not what netsh expects)
	if strings.ContainsAny(real, " \"") {
		dev.Close()
		return nil, fmt.Errorf("wintun: adapter name %q must not contain spaces or quotes", real)
	}
	steps := [][]string{
		{"interface", "ipv4", "set", "address", "name=" + real, "source=static", "address=" + Addr4, "mask=" + Mask4},
		{"interface", "ipv4", "set", "interface", "interface=" + real, "metric=" + metric},
		{"interface", "ipv4", "add", "route", "prefix=0.0.0.0/1", "interface=" + real, "nexthop=" + Gw4, "metric=" + metric, "store=active"},
		{"interface", "ipv4", "add", "route", "prefix=128.0.0.0/1", "interface=" + real, "nexthop=" + Gw4, "metric=" + metric, "store=active"},
		{"interface", "ipv4", "set", "dnsservers", "name=" + real, "source=static", "address=" + DNS, "register=none", "validate=no"},
	}
	for _, s := range steps {
		if err := netsh(s...); err != nil {
			dev.Close()
			return nil, err
		}
	}
	// IPv6 is best effort: a system without IPv6 has nothing to leak
	for _, s := range [][]string{
		{"interface", "ipv6", "add", "address", "interface=" + real, "address=" + Addr6, "store=active"},
		{"interface", "ipv6", "add", "route", "prefix=::/1", "interface=" + real, "metric=" + metric, "store=active"},
		{"interface", "ipv6", "add", "route", "prefix=8000::/1", "interface=" + real, "metric=" + metric, "store=active"},
		{"interface", "ipv6", "set", "interface", "interface=" + real, "metric=" + metric},
		{"interface", "ipv6", "set", "dnsservers", "name=" + real, "source=static", "address=" + DNS6, "register=none", "validate=no"},
	} {
		_ = netsh(s...)
	}
	// Fail closed: without the block, Windows also asks the physical adapter's
	// resolver, in clear (audit F3-01).
	nt, ok := dev.(*wgtun.NativeTun)
	if !ok {
		dev.Close()
		return nil, errNoLUID
	}
	blk, err := blockDNSOutside(nt.LUID())
	if err != nil {
		dev.Close()
		return nil, fmt.Errorf("could not block DNS outside the tunnel, so the VPN mode stays off (%v); use the proxy mode", err)
	}
	a.dns = blk
	return a, nil
}

func netsh(args ...string) error {
	cmd := exec.Command("netsh", args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("netsh %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// PhysicalIndex returns the index of the interface the default route uses
// now; call it before the adapter's routes exist. adapter is our adapter's
// name: one left over from a crashed run must not count as the way out.
func PhysicalIndex(adapter string) (uint32, error) {
	var idx uint32
	err := windows.GetBestInterfaceEx(&windows.SockaddrInet4{Addr: [4]byte{1, 1, 1, 1}}, &idx)
	if err != nil {
		return 0, fmt.Errorf("no default route: %w", err)
	}
	if ifc, err := net.InterfaceByIndex(int(idx)); err == nil && ifc.Name == adapter {
		return 0, fmt.Errorf("the %s adapter of an earlier run still carries the default route; disconnect it, or restart Windows", adapter)
	}
	return idx, nil
}

// Bind keeps one socket on interface idx (IP_UNICAST_IF, or IPV6_UNICAST_IF
// for an IPv6 socket), so the tunnel's own connections bypass the adapter's
// routes. It is the Windows counterpart of Android's VpnService.protect.
func Bind(fd uintptr, idx uint32) bool {
	h := windows.Handle(fd)
	// IP_UNICAST_IF takes the index in network byte order, IPV6_UNICAST_IF in host order
	be := int(idx>>24 | (idx>>8)&0xff00 | (idx<<8)&0xff0000 | idx<<24)
	v4 := windows.SetsockoptInt(h, windows.IPPROTO_IP, ipUnicastIf, be) == nil
	if !isIPv6Socket(h) {
		return v4
	}
	// An AF_INET6 socket (dual-stack, or an exit reached over IPv6) may accept
	// IP_UNICAST_IF too, but that binds only its IPv4-mapped traffic: it needs
	// IPV6_UNICAST_IF, or its IPv6 traffic would follow the adapter's routes.
	return windows.SetsockoptInt(h, windows.IPPROTO_IPV6, ipv6UnicastIf, int(idx)) == nil
}

// isIPv6Socket says whether h is an AF_INET6 socket: only those have IPV6_V6ONLY.
func isIPv6Socket(h windows.Handle) bool {
	_, err := windows.GetsockoptInt(h, windows.IPPROTO_IPV6, windows.IPV6_V6ONLY)
	return err == nil
}
