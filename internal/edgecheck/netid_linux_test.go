package edgecheck

import (
	"bufio"
	"strings"
	"testing"
)

func TestRoutesAndKey(t *testing.T) {
	tbl := "Iface\tDestination\tGateway\tFlags\tRefCnt\tUse\tMetric\tMask\tMTU\tWindow\tIRTT\n" +
		"wlan0\t00000000\t0101A8C0\t0003\t0\t0\t600\t00000000\t0\t0\t0\n" +
		"eth0\t00000000\t0100A8C0\t0003\t0\t0\t100\t00000000\t0\t0\t0\n" +
		"eth0\t0000A8C0\t00000000\t0001\t0\t0\t100\t00FFFFFF\t0\t0\t0\n"
	i, g := parseRoutes(bufio.NewScanner(strings.NewReader(tbl)))
	if i != "eth0" || g != "192.168.0.1" {
		t.Fatal(i, g)
	}
	if netKey("", "") != "default" || netKey("eth0", "1.1.1.1") == netKey("eth0", "1.1.1.2") || !strings.HasPrefix(netKey("a", "b"), "gw:") {
		t.Fatal("key")
	}
}
