// Package desktop is the hstun core for the PTunnel desktop app (Windows;
// Linux for development). It wraps package mobile with an API of strings
// only, so the C exports in desktop/cdll (built into ptunnel-core.dll with
// -buildmode=c-shared) stay thin, and adds what only a PC needs: a local
// HTTP proxy next to the SOCKS5 one (Windows' system proxy setting and
// Chromium treat "socks=" as SOCKS4, which the core does not speak), the
// Windows system proxy setting with crash-safe restore, and the log as a
// buffer the app polls instead of a callback from Go threads.
//
// Every function that can fail returns JSON with an "error" key, or an
// error string ("" = ok) where the result is only success.
package desktop

import (
	"encoding/json"
	"sync"

	"hstun/mobile"
)

// desktopProfile holds the fields only the desktop app adds to a profile.
type desktopProfile struct {
	ProxyListen string `json:"proxy_listen"`
	// HTTPListen is an optional local HTTP proxy (CONNECT and plain requests),
	// carried through the SOCKS5 proxy at proxy_listen (port 0: a random one,
	// see ProxyInfo). It has no authentication of its own: the Windows system
	// proxy cannot give browsers credentials without a login prompt, so it
	// relies on 127.0.0.1 and a port that changes every session.
	HTTPListen string `json:"http_listen"`
	ProxyUser  string `json:"proxy_user"`
	ProxyPass  string `json:"proxy_pass"`
}

var (
	mu    sync.Mutex
	httpP *httpProxy
)

// Start runs the tunnel in proxy mode: SOCKS5 on the profile's proxy_listen,
// and the HTTP proxy on http_listen when it is set. Returns "" or the error.
func Start(profileJSON string) string {
	Stop()
	var dp desktopProfile
	if err := json.Unmarshal([]byte(profileJSON), &dp); err != nil {
		return "profile: " + err.Error()
	}
	if err := mobile.Start(profileJSON, -1, nil); err != nil {
		return err.Error()
	}
	if dp.HTTPListen != "" {
		if dp.ProxyListen == "" {
			mobile.Stop()
			return "profile: http_listen needs proxy_listen"
		}
		h, err := startHTTPProxy(dp.HTTPListen, mobile.ProxyAddr(), dp.ProxyUser, dp.ProxyPass)
		if err != nil {
			mobile.Stop()
			return err.Error()
		}
		mu.Lock()
		httpP = h
		mu.Unlock()
	}
	return ""
}

// ProxyInfo returns where the proxy mode listens, as JSON {"socks":
// "127.0.0.1:port", "http": "127.0.0.1:port"} (the real ports when the profile
// asked for port 0; a key is missing when that proxy does not run).
func ProxyInfo() string {
	out := map[string]string{}
	if a := mobile.ProxyAddr(); a != "" {
		out["socks"] = a
	}
	mu.Lock()
	if httpP != nil {
		out["http"] = httpP.Addr().String()
	}
	mu.Unlock()
	return mustJSON(out)
}

// StartVPN runs the tunnel in VPN mode (Windows, administrator only); see mobile.StartVPN.
func StartVPN(profileJSON, optionsJSON string) string {
	Stop()
	if err := startVPN(profileJSON, optionsJSON); err != nil {
		return err.Error()
	}
	return ""
}

// Stop ends the tunnel and the HTTP proxy.
func Stop() {
	mu.Lock()
	h := httpP
	httpP = nil
	mu.Unlock()
	if h != nil {
		h.Close()
	}
	mobile.Stop()
}

// Running reports whether a tunnel is started.
func Running() bool { return mobile.Running() }

// Reconnect drops the sessions so they dial again (after a network change).
func Reconnect() { mobile.Reconnect() }

// Stats is mobile.Stats.
func Stats() string { return mobile.Stats() }

// Probe is mobile.Probe without a protector (the path test runs outside the VPN only in proxy mode).
func Probe(profileJSON, carrier string) string { return mobile.Probe(profileJSON, carrier, nil) }

// ProbeSummary is mobile.ProbeSummary.
func ProbeSummary(probeJSON string) string { return mobile.ProbeSummary(probeJSON) }

// ExitIP returns {"ip": "..."} or {"error": "..."}.
func ExitIP() string {
	ip, err := mobile.ExitIP()
	if err != nil {
		return errJSON(err)
	}
	return mustJSON(map[string]string{"ip": ip})
}

// Latency is mobile.Latency without a protector: JSON {"ms", "addr", "ok", "tries", "loss"} or {"error"}.
func Latency(profileJSON string) string { return mobile.Latency(profileJSON, nil) }

// SpeedTest is mobile.SpeedTest without a protector: JSON {"ok", "down_mbit", "up_mbit", "ms", "carrier"} or {"error"}.
func SpeedTest(profileJSON string) string { return mobile.SpeedTest(profileJSON, nil) }

// RacePaths is mobile.RacePaths without a protector: JSON {"winner", "racers": [...]} or {"error"}.
func RacePaths(profilesJSON string, staggerMs int) string {
	return mobile.RacePaths(profilesJSON, staggerMs, nil)
}

// SpeedCancel is mobile.SpeedCancel: ends the speed tests that are running.
func SpeedCancel() { mobile.SpeedCancel() }

// ExitInfo returns {"ip", "country", "code"} or {"error": "..."}.
func ExitInfo() string {
	s, err := mobile.ExitInfo()
	if err != nil {
		return errJSON(err)
	}
	return s
}

// ParsePair returns what mobile.ParsePair returns, or {"error": "..."}.
func ParsePair(code string) string {
	s, err := mobile.ParsePair(code)
	if err != nil {
		return errJSON(err)
	}
	return s
}

// ExitInfoFor is mobile.ExitInfoFor without a protector: the exit address and country of one profile without a running
// tunnel, {"ip", "country", "code"} or {"error"}. Blocking, up to about 20 s.
func ExitInfoFor(profileJSON string) string { return mobile.ExitInfoFor(profileJSON, nil) }

// PoolSetVisible is mobile.PoolSetVisible: tells a running pool whether the app is on screen.
func PoolSetVisible(visible bool) { mobile.PoolSetVisible(visible) }

// FetchSub is mobile.FetchSub (through the tunnel when it is up, else direct): the subscription as
// JSON, or {"error": "..."}.
func FetchSub(url string) string {
	s, err := mobile.FetchSub(url)
	if err != nil {
		return errJSON(err)
	}
	return s
}

// ScanEdges is mobile.ScanEdges without a protector.
func ScanEdges(profileJSON, addrs string) string { return mobile.ScanEdges(profileJSON, addrs, nil) }

// Version is the core's version.
func Version() string { return mobile.Version() }

func errJSON(err error) string { return mustJSON(map[string]string{"error": err.Error()}) }

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// CFScan is mobile.CFScan without a protector (mode check, scan or rank; extra = the stored edges, comma list): JSON, or {"error"}.
func CFScan(profileJSON, mode, extra string) string {
	return mobile.CFScan(profileJSON, mode, extra, nil)
}

// ReportSend is mobile.ReportSend: POSTs a diagnostics report (through the tunnel when it is up); {"status": 200} or {"error"}.
func ReportSend(url, body string) string { return mobile.ReportSend(url, body) }

// ASNLookup is mobile.ASNLookup without a protector: {"asn", "org", "cc"} from the subscription's /asn, or {"error"}.
func ASNLookup(url string) string { return mobile.ASNLookup(url, nil) }
