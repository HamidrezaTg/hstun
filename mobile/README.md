# mobile: the hstun core for device apps

This package is what the Android app (and later the Windows app) links. It runs an hstun **entry** inside the app and turns the
device's traffic into tunnel streams:

```
VPN interface (TUN fd) -> internal/tun (gVisor netstack) -> one tunnel stream per TCP connection -> exit -> the destination
                                    DNS (UDP 53) -> DNS over TCP through the tunnel
local SOCKS5 (proxy mode) ----------------------------------^
```

Every socket the tunnel itself opens goes through `Protector.Protect(fd)` first (Android: `VpnService.protect`), and the exit's name is
looked up through protected "bootstrap" resolvers, so the tunnel never loops into its own VPN.

## API (gomobile types only)

| Call | Does |
|---|---|
| `Start(profileJSON, tunFd, protector) error` | start; `tunFd >= 0` = VPN mode, `tunFd < 0` = proxy mode (needs `proxy_listen`) |
| `Stop()`, `Running() bool` | stop (waits up to 5 s; the TUN descriptor stays open, the app closes it) / state |
| `ProxyAddr() string` | the proxy mode's SOCKS5 address, with the real port when `proxy_listen` asked for port 0; "" when none runs |
| `Reconnect()` | drop all sessions now (call on a network change) |
| `Stats() string` | JSON: running, carrier, sessions, streams, stream_errors, uptime_s, bytes_down, bytes_up (carrier bytes), udp_level (0 none, 1 DNS only, 2 all), udp_assocs, udp_out, udp_in, udp_drops, udp_denied, and in VPN mode tcp_opened, tcp_failed, ipv6_refused, dns_queries, dns_failed, udp_dropped, dns_udp, quic_blocked, udp_flows |
| `Probe(profileJSON, carrier, protector) string` | path test (echo ladder, soak, speed) as JSON, without a running tunnel |
| `ProbeSummary(probeJSON) string` | the probe result for people, as JSON: `state` (works, slow, unstable, blocked, error), one `hint` (none, try_chunk, try_other_network, check_code), the speeds |
| `ExitIP() (string, error)` | the public IP of the exit, by one HTTPS request to `api.ipify.org` through the running tunnel (10 s); only when the user asks |
| `ExitInfo() (string, error)` | `ExitIP` plus the exit's country: JSON `ip`, `country`, `code` (one HTTPS request to `ipwho.is` through the tunnel, falls back to `api.ipify.org` with no country); only when the user asks or turned "show the exit after connecting" on |
| `Latency(profileJSON, protector) string` | how fast the profile's exit answers, no tunnel needed: 3 TLS handshakes (with the carriers' SNI and fingerprint) to the profile's edge list or server name, JSON `ms` (median), `addr`, `ok`, `tries`, `loss`, or `error`; at most 15 s |
| `SpeedTest(profileJSON, protector) string` | bandwidth to the profile's exit, no tunnel needed (a running one only shares the link): opens its own session, downloads and uploads over the exit's probe streams, each direction stopping at 4 MB or 6 s, timing only the steady part (after the first 32 KB, so no handshake in the figure); JSON `ok`, `down_mbit`, `up_mbit`, `ms` (session setup), `carrier`, or `error`; at most 20 s. With carrier `auto` it tries ws, http, chunk in turn. Needs an exit with probes on (0.5.0 or later) |
| `SpeedCancel()` | ends the running speed tests (they return `error`); harmless when none runs |
| `ScanEdges(profileJSON, addrs, protector) string` | ranks CDN edge addresses from the device (TLS handshakes with the profile's name), JSON with `results` and a `suggest` list for `connect` |
| `ParsePair(code) (string, error)` | check a code, JSON without the secret |
| `SetLogger(logger)`, `Version()` | log lines to the app / core version |

The profile JSON is documented at the top of `mobile.go`. Only a pair code (`hstun-pair:`, with the secret) can start a tunnel.
In proxy mode `proxy_user` and `proxy_pass` make the SOCKS5 require them (RFC 1929); the apps make new ones, and use port 0, at
every connect. Log lines never carry the secret path: carrier dial errors show the URL as `https://host/…`.

## What the exit needs

The device sends each connection to its real destination, so the exit must allow that: in its `server.toml`

```toml
[socks_exit]
enabled      = true
deny_private = true   # keep: strangers must not reach the exit's own network
```

`hstun-ctl user add NAME` on the exit turns this on and prints a per-user pair code for the app (see `docs/operations.md`, "Device users").

## Limits

UDP (profile `udp`, default `auto`) goes through only when the exit carries it (`[socks_exit] udp`): with `dns` only DNS goes as
UDP, with `on` other flows too; otherwise DNS falls back to TCP and other UDP is refused. UDP 443 is refused unless `quic = "allow"`,
so browsers use TCP. UDP associations open in the background (at most 128 waiting), so a slow tunnel cannot stall the
packet path for other flows. In proxy mode `udp` is not read: SOCKS5 UDP ASSOCIATE follows the exit. IPv6
connections are refused so they cannot leak around the tunnel; apps use IPv4.

## Build

Tests (Linux, no root: the TUN is a socket pair and a second netstack plays the device):

```bash
go test -race ./mobile/ ./internal/tun/ ./internal/pair/
```

Android library (needs the Android SDK and NDK; CI job `android` builds it on every push):

```bash
GOFLAGS=-mod=mod go install golang.org/x/mobile/cmd/gomobile golang.org/x/mobile/cmd/gobind
gomobile init
gomobile bind -target=android/arm64,android/arm,android/amd64 -androidapi 24 -javapkg org.hstun -o hstun-core.aar ./mobile
```
