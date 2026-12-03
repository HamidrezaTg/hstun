package desktop

import (
	"os"
	"strconv"
	"strings"
)

// defaultGateway is the gateway of the default IPv4 route (/proc/net/route), or "".
func defaultGateway() string { return gatewayFromRoutes("/proc/net/route") }

func gatewayFromRoutes(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	for _, l := range strings.Split(string(b), "\n")[1:] {
		f := strings.Fields(l)
		if len(f) < 8 || f[1] != "00000000" || f[7] != "00000000" {
			continue
		}
		v, err := strconv.ParseUint(f[2], 16, 32) // little endian on the machines we run on
		if err != nil || v == 0 {
			continue
		}
		return strconv.Itoa(int(v&0xff)) + "." + strconv.Itoa(int(v>>8&0xff)) + "." + strconv.Itoa(int(v>>16&0xff)) + "." + strconv.Itoa(int(v>>24&0xff))
	}
	return ""
}
