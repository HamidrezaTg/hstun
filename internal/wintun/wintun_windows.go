package wintun

import (
	"errors"
	"fmt"
	"net/netip"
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
	metric        = "1"
	ipUnicastIf   = 31 // IP_UNICAST_IF (IPPROTO_IP)
	ipv6UnicastIf = 31 // IPV6_UNICAST_IF (IPPROTO_IPV6)
)

// Adapter is a configured Wintun adapter; Close removes it, and its routes and DNS go with it.
type Adapter struct {
	wgtun.Device
	Name string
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
// come back by themselves) and DNS. All settings are "store=active": a crash
// or a reboot leaves nothing behind once the adapter is gone.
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
	q := `name="` + real + `"`
	steps := [][]string{
		{"interface", "ipv4", "set", "address", q, "static", Addr4, Mask4},
		{"interface", "ipv4", "set", "interface", q, "metric=" + metric},
		{"interface", "ipv4", "add", "route", "0.0.0.0/1", q, Gw4, "metric=" + metric, "store=active"},
		{"interface", "ipv4", "add", "route", "128.0.0.0/1", q, Gw4, "metric=" + metric, "store=active"},
		{"interface", "ipv4", "set", "dnsservers", q, "static", DNS, "register=none", "validate=no"},
	}
	for _, s := range steps {
		if err := netsh(s...); err != nil {
			dev.Close()
			return nil, err
		}
	}
	// IPv6 is best effort: a system without IPv6 has nothing to leak
	for _, s := range [][]string{
		{"interface", "ipv6", "add", "address", q, Addr6, "store=active"},
		{"interface", "ipv6", "add", "route", "::/1", q, "metric=" + metric, "store=active"},
		{"interface", "ipv6", "add", "route", "8000::/1", q, "metric=" + metric, "store=active"},
	} {
		_ = netsh(s...)
	}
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
// now; call it before the adapter's routes exist.
func PhysicalIndex() (uint32, error) {
	var idx uint32
	err := windows.GetBestInterfaceEx(&windows.SockaddrInet4{Addr: [4]byte{1, 1, 1, 1}}, &idx)
	if err != nil {
		return 0, fmt.Errorf("no default route: %w", err)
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
	if windows.SetsockoptInt(h, windows.IPPROTO_IP, ipUnicastIf, be) == nil {
		return true
	}
	return windows.SetsockoptInt(h, windows.IPPROTO_IPV6, ipv6UnicastIf, int(idx)) == nil
}

// IsAdapterAddr says whether a is the adapter's own address (for tests and logs).
func IsAdapterAddr(a netip.Addr) bool { return a == netip.MustParseAddr(Addr4) }
