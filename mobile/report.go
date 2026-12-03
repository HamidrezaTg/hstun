package mobile

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"syscall"

	"hstun/internal/diag"
)

// MaxReport is the largest diagnostics report ReportSend accepts (the app builds one that fits).
const MaxReport = diag.MaxReport

// ReportSend POSTs a diagnostics report (JSON, at most 64 KiB) to url: the subscription's URL plus "/report", which only a
// subscription whose responses carried "PTunnel-Report: 1" gets. When the tunnel is up the request goes through it (like FetchSub), else
// direct. It returns {"status": 200} or {"error"}; the URL, which can hold a token, is never in an error. 15 s at most.
func ReportSend(url, body string) string {
	if len(body) > MaxReport {
		return errJSON(fmt.Errorf("the report is larger than %d bytes", MaxReport))
	}
	mu.Lock()
	in := cur
	mu.Unlock()
	var dial func(context.Context, string) (net.Conn, error)
	if in != nil {
		dial = in.up.Dial
	}
	return doReport(context.Background(), dial, url, body)
}

func doReport(ctx context.Context, dial func(context.Context, string) (net.Conn, error), rawURL, body string) string {
	st, err := diag.Post(ctx, dial, rawURL, body, "PTunnel/"+version)
	if err != nil {
		return errJSON(err)
	}
	b, _ := json.Marshal(map[string]int{"status": st})
	return string(b)
}

// ASNLookup asks the subscription's server (url = the subscription URL plus "/asn", only for one whose responses carried
// "PTunnel-Report: 1") which network this connection comes from: {"asn": n, "org": "", "cc": ""}. It goes DIRECT, outside the tunnel
// (with prot the socket is kept out of the VPN), because the answer is about the device's own network; no third-party service is ever asked.
// Returns that JSON, or {"error"}. 10 s at most.
func ASNLookup(url string, prot Protector) string {
	control, resolver := dialHooks(&profile{}, prot)
	return doASN(context.Background(), control, resolver, url)
}

func doASN(ctx context.Context, control func(string, string, syscall.RawConn) error, resolver *net.Resolver, rawURL string) string {
	a, err := diag.LookupASN(ctx, control, resolver, rawURL, "PTunnel/"+version)
	if err != nil {
		return errJSON(err)
	}
	out, _ := json.Marshal(map[string]any{"asn": a.ASN, "org": a.Org, "cc": a.CC})
	return string(out)
}
