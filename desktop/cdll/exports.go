//go:build cgo

// Command cdll is the PTunnel desktop core as a C library:
//
//	go build -buildmode=c-shared -o ptunnel-core.dll ./desktop/cdll   (Windows)
//	go build -buildmode=c-shared -o libptunnel-core.so ./desktop/cdll (Linux, for development)
//
// Every function is ptn_*; strings are UTF-8 and NUL-terminated. A returned
// char* belongs to the caller, who gives it back with ptn_free. The app
// (desktopApp, through JNA) calls these from its own threads; the blocking
// ones (probe, scan, exit IP, start) must not run on the UI thread.
package main

/*
#include <stdlib.h>
*/
import "C"

import (
	"unsafe"

	"hstun/desktop"
)

func out(s string) *C.char { return C.CString(s) }

func in(p *C.char) string {
	if p == nil {
		return ""
	}
	return C.GoString(p)
}

func b2i(b bool) C.int {
	if b {
		return 1
	}
	return 0
}

//export ptn_free
func ptn_free(p *C.char) { C.free(unsafe.Pointer(p)) }

//export ptn_version
func ptn_version() *C.char { return out(desktop.Version()) }

// ptn_start: proxy mode. Returns "" or the error.
//
//export ptn_start
func ptn_start(profile *C.char) *C.char { return out(desktop.Start(in(profile))) }

// ptn_start_vpn: Wintun VPN mode (Windows, administrator). Returns "" or the error.
//
//export ptn_start_vpn
func ptn_start_vpn(profile, options *C.char) *C.char {
	return out(desktop.StartVPN(in(profile), in(options)))
}

// ptn_proxy_info: where the proxy mode listens, {"socks": "127.0.0.1:port", "http": "127.0.0.1:port"}.
//
//export ptn_proxy_info
func ptn_proxy_info() *C.char { return out(desktop.ProxyInfo()) }

//export ptn_stop
func ptn_stop() { desktop.Stop() }

//export ptn_running
func ptn_running() C.int { return b2i(desktop.Running()) }

//export ptn_reconnect
func ptn_reconnect() { desktop.Reconnect() }

//export ptn_stats
func ptn_stats() *C.char { return out(desktop.Stats()) }

//export ptn_probe
func ptn_probe(profile, carrier *C.char) *C.char { return out(desktop.Probe(in(profile), in(carrier))) }

//export ptn_probe_summary
func ptn_probe_summary(probe *C.char) *C.char { return out(desktop.ProbeSummary(in(probe))) }

//export ptn_exit_ip
func ptn_exit_ip() *C.char { return out(desktop.ExitIP()) }

//export ptn_latency
func ptn_latency(profile *C.char) *C.char { return out(desktop.Latency(in(profile))) }

// ptn_speed_test: bandwidth to the profile's exit (blocking, up to about 20 s):
// {"ok", "down_mbit", "up_mbit", "ms", "carrier"} or {"error"}. ptn_speed_cancel ends it early.
//
//export ptn_speed_test
func ptn_speed_test(profile *C.char) *C.char { return out(desktop.SpeedTest(in(profile))) }

// ptn_race_paths: races the carrier handshakes of the profiles in a JSON array (blocking, up to about 25 s): {"winner", "racers"} or {"error"}.
//
//export ptn_race_paths
func ptn_race_paths(profiles *C.char, staggerMs C.int) *C.char {
	return out(desktop.RacePaths(in(profiles), int(staggerMs)))
}

//export ptn_speed_cancel
func ptn_speed_cancel() { desktop.SpeedCancel() }

//export ptn_exit_info
func ptn_exit_info() *C.char { return out(desktop.ExitInfo()) }

// ptn_exit_info_for: the exit address and country of one profile without a running tunnel (blocking, up to about 20 s):
// {"ip", "country", "code"} or {"error"}. Several can run in parallel.
//
//export ptn_exit_info_for
func ptn_exit_info_for(profile *C.char) *C.char { return out(desktop.ExitInfoFor(in(profile))) }

// ptn_pool_set_visible: 1 when the app is on screen, 0 when not (a running pool re-ranks its idle servers every 10 or 30 minutes).
//
//export ptn_pool_set_visible
func ptn_pool_set_visible(visible C.int) { desktop.PoolSetVisible(visible != 0) }

//export ptn_parse_pair
func ptn_parse_pair(code *C.char) *C.char { return out(desktop.ParsePair(in(code))) }

// ptn_fetch_sub: downloads a subscription (blocking, up to 15 s; through the tunnel when it is up):
// the JSON of mobile.FetchSub or {"error"}.
//
//export ptn_fetch_sub
func ptn_fetch_sub(url *C.char) *C.char { return out(desktop.FetchSub(in(url))) }

//export ptn_scan_edges
func ptn_scan_edges(profile, addrs *C.char) *C.char {
	return out(desktop.ScanEdges(in(profile), in(addrs)))
}

// ptn_cf_scan: Cloudflare edge addresses of one profile (mode "check", "scan" or "rank"; extra = the stored edges, comma list), see
// mobile.CFScan. Blocking, up to about 30 s.
//
//export ptn_cf_scan
func ptn_cf_scan(profile, mode, extra *C.char) *C.char {
	return out(desktop.CFScan(in(profile), in(mode), in(extra)))
}

// ptn_network_id: names the current network for per-network results ("gw:<hash>" or "default").
//
//export ptn_network_id
func ptn_network_id() *C.char { return out(desktop.NetworkID()) }

// ptn_report_send: POSTs a diagnostics report to url (through the tunnel when it is up), see mobile.ReportSend.
//
//export ptn_report_send
func ptn_report_send(url, body *C.char) *C.char { return out(desktop.ReportSend(in(url), in(body))) }

// ptn_asn_lookup: GET url (a subscription's /asn) directly, see mobile.ASNLookup.
//
//export ptn_asn_lookup
func ptn_asn_lookup(url *C.char) *C.char { return out(desktop.ASNLookup(in(url))) }

//export ptn_log_poll
func ptn_log_poll() *C.char { return out(desktop.LogPoll()) }

//export ptn_sysproxy_set
func ptn_sysproxy_set(httpAddr, socksAddr *C.char) *C.char {
	return out(desktop.SysProxySet(in(httpAddr), in(socksAddr)))
}

//export ptn_sysproxy_restore
func ptn_sysproxy_restore() *C.char { return out(desktop.SysProxyRestore()) }

//export ptn_sysproxy_active
func ptn_sysproxy_active() C.int { return b2i(desktop.SysProxyActive()) }
