package mobile

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"hstun/internal/client"
)

// defaultEdges are Cloudflare anycast addresses spread over its ranges, tried when the
// app asks for a scan without a list of its own (plus the profile's current ones).
var defaultEdges = []string{
	"104.16.0.1", "104.16.132.229", "104.17.10.10", "104.18.2.2", "104.19.0.1", "104.20.0.1", "104.21.43.22",
	"104.24.0.1", "104.25.0.1", "104.26.0.1", "104.27.0.1", "172.64.80.1", "172.65.0.1", "172.66.0.1",
	"172.67.0.1", "162.159.0.1", "188.114.96.0", "188.114.97.0", "188.114.98.0", "188.114.99.0",
}

// ScanEdges times TLS handshakes from this device to CDN edge addresses with the
// profile's server name and fingerprint, and returns JSON:
// {"results": [{"addr","tries","ok","loss","median_ms","err"}...], "suggest": "a:443,b:443,c:443"}.
// addrs is a comma list of ip, ip:port, CIDR blocks or ranges; empty = the profile's
// edges plus a built-in list. It changes nothing; the app may save "suggest" as the
// profile's connect list. Takes up to about 30 s.
func ScanEdges(profileJSON, addrs string, prot Protector) string {
	cfg, p, err := buildConfig(profileJSON)
	if err != nil {
		return errJSON(err)
	}
	var targets []string
	if strings.TrimSpace(addrs) != "" {
		targets = strings.Split(addrs, ",")
	} else {
		targets = append(targets, cfg.Client.Connect...)
		targets = append(targets, defaultEdges...)
	}
	list, err := client.ExpandTargets(targets, "443")
	if err != nil {
		return errJSON(err)
	}
	control, resolver := dialHooks(p, prot)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	res, err := client.ScanEdgesDial(ctx, cfg, list, 3, 6*time.Second, control, resolver)
	if err != nil && len(res) == 0 {
		return errJSON(err)
	}
	b, _ := json.Marshal(map[string]any{"results": res, "suggest": strings.Join(client.Suggest(res, 3), ",")})
	return string(b)
}

func errJSON(err error) string {
	b, _ := json.Marshal(map[string]string{"error": err.Error()})
	return string(b)
}
