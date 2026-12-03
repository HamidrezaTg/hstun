package edgecheck

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// defaultRoute finds the adapter that has an IPv4 default gateway (lowest IPv4 metric) and its gateway address.
func defaultRoute() (iface, gw string) {
	var size uint32 = 15000
	var buf []byte
	for range 3 {
		buf = make([]byte, size)
		err := windows.GetAdaptersAddresses(windows.AF_INET, windows.GAA_FLAG_INCLUDE_GATEWAYS, 0, (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])), &size)
		if err == nil {
			break
		}
		if err != windows.ERROR_BUFFER_OVERFLOW {
			return "", ""
		}
	}
	best := ^uint32(0)
	for a := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])); a != nil; a = a.Next {
		if a.OperStatus != windows.IfOperStatusUp || a.FirstGatewayAddress == nil || a.Ipv4Metric >= best {
			continue
		}
		ip := a.FirstGatewayAddress.Address.IP()
		if ip == nil || ip.To4() == nil {
			continue
		}
		best, iface, gw = a.Ipv4Metric, windows.UTF16PtrToString(a.FriendlyName), ip.String()
	}
	return iface, gw
}
