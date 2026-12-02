package desktop

import (
	"os"
	"path/filepath"
	"testing"
)

func TestGatewayFromRoutes(t *testing.T) {
	p := filepath.Join(t.TempDir(), "route")
	table := "Iface\tDestination\tGateway\tFlags\tRefCnt\tUse\tMetric\tMask\tMTU\tWindow\tIRTT\n" +
		"eth0\t0000A8C0\t00000000\t0001\t0\t0\t100\t00FFFFFF\t0\t0\t0\n" +
		"eth0\t00000000\t0101A8C0\t0003\t0\t0\t100\t00000000\t0\t0\t0\n"
	if err := os.WriteFile(p, []byte(table), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := gatewayFromRoutes(p); got != "192.168.1.1" {
		t.Fatalf("gateway %q", got)
	}
	if gatewayFromRoutes(filepath.Join(t.TempDir(), "none")) != "" {
		t.Fatal("a missing file has no gateway")
	}
}
