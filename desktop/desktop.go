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
	// carried through the SOCKS5 proxy at proxy_listen.
	HTTPListen string `json:"http_listen"`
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
		h, err := startHTTPProxy(dp.HTTPListen, dp.ProxyListen)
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

// ParsePair returns what mobile.ParsePair returns, or {"error": "..."}.
func ParsePair(code string) string {
	s, err := mobile.ParsePair(code)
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
