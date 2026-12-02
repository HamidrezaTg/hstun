package mobile

import (
	"context"
	"encoding/json"
	"net"
	"net/netip"
	"strings"
	"time"

	"hstun/internal/cfedge"
	"hstun/internal/client"
)

// cfScanBudget is the whole time one CFScan may take (the byte budget is cfedge's 1 MB).
const cfScanBudget = 30 * time.Second

// CFScan works on Cloudflare edge addresses of one profile (path), without a running tunnel; mode is:
//
//	"check": is the path Cloudflare-fronted? {"cloudflare": bool, "reason": "edges"|"dns"|""}: true when the profile or its code lists
//	         connect edges, or the server's host name resolves to an address in Cloudflare's published ranges.
//	"scan":  candidates = the profile's own edges + extra (a comma list: the stored good ones) + about 100 random addresses from
//	         Cloudflare's IPv4 ranges (internal/cfedge/ips-v4.txt).
//	"rank":  the same without the random ones (own and stored only): the cheap re-rank "Ping all" does.
//
// scan and rank do TLS handshakes with the path's SNI and fingerprint (client.ScanEdgesDial: 16 in parallel, ranked by loss, then
// median time) within about 1 MB and 30 s, and return {"best": ["ip:443", ...] (at most 5, best first), "results": [...],
// "attempts", "bytes", "drawn"} or {"error"}. It changes nothing; the app stores "best" per network as the path's connect list.
func CFScan(profileJSON, mode, extra string, prot Protector) string {
	cfg, p, err := buildConfig(profileJSON)
	if err != nil {
		return errJSON(err)
	}
	control, resolver := dialHooks(p, prot)
	ctx, cancel := context.WithTimeout(context.Background(), cfScanBudget)
	defer cancel()
	defer registerSpeed(cancel)() // SpeedCancel also ends a scan
	switch mode {
	case "check":
		b, _ := json.Marshal(cfCheck(ctx, cfg.Client.Server, cfg.Client.Connect, resolver))
		return string(b)
	case "scan", "rank":
	default:
		return errJSON(&modeError{mode})
	}
	var stored []string
	for _, s := range strings.Split(extra, ",") {
		if s = strings.TrimSpace(s); s != "" {
			stored = append(stored, s)
		}
	}
	scan := func(ctx context.Context, addrs []string, tries int, timeout time.Duration) ([]client.EdgeResult, error) {
		return client.ScanEdgesDial(ctx, cfg, addrs, tries, timeout, control, resolver)
	}
	o := cfedge.Options{}
	if mode == "scan" {
		o.Random = 100
	}
	res, err := cfedge.Run(ctx, scan, cfg.Client.Connect, stored, o)
	if err != nil && len(res.Best) == 0 {
		return errJSON(err)
	}
	b, _ := json.Marshal(map[string]any{"best": res.Best, "results": res.Results, "attempts": res.Attempts, "bytes": res.Bytes, "drawn": res.Drawn})
	return string(b)
}

type modeError struct{ mode string }

func (e *modeError) Error() string { return "CFScan: mode must be check, scan or rank, not " + e.mode }

// cfCheck says whether a path goes through Cloudflare.
func cfCheck(ctx context.Context, server string, edges []string, resolver *net.Resolver) map[string]any {
	if len(edges) > 0 {
		return map[string]any{"cloudflare": true, "reason": "edges"}
	}
	host, _, err := net.SplitHostPort(server)
	if err != nil {
		host = server
	}
	if a, err := netip.ParseAddr(host); err == nil {
		return map[string]any{"cloudflare": cfedge.Contains(a), "reason": ""}
	}
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	ips, err := resolver.LookupNetIP(ctx, "ip4", host)
	if err == nil {
		for _, ip := range ips {
			if cfedge.Contains(ip) {
				return map[string]any{"cloudflare": true, "reason": "dns"}
			}
		}
	}
	return map[string]any{"cloudflare": false, "reason": ""}
}
