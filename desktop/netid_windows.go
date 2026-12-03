package desktop

import (
	"net/netip"
	"unsafe"

	"golang.org/x/sys/windows"
)

// defaultGateway is the first IPv4 gateway of an adapter that is up and has one, or "".
func defaultGateway() string {
	size := uint32(15000)
	var buf []byte
	for range 3 {
		buf = make([]byte, size)
		err := windows.GetAdaptersAddresses(windows.AF_INET, windows.GAA_FLAG_INCLUDE_GATEWAYS, 0, (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])), &size)
		if err == nil {
			break
		}
		if err != windows.ERROR_BUFFER_OVERFLOW {
			return ""
		}
	}
	for aa := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])); aa != nil; aa = aa.Next {
		if aa.OperStatus != windows.IfOperStatusUp {
			continue
		}
		for g := aa.FirstGatewayAddress; g != nil; g = g.Next {
			if sa := g.Address.Sockaddr; sa != nil && sa.Addr.Family == windows.AF_INET {
				a4 := (*windows.RawSockaddrInet4)(unsafe.Pointer(sa)).Addr
				if ip := netip.AddrFrom4(a4); !ip.IsUnspecified() {
					return ip.String()
				}
			}
		}
	}
	return ""
}
