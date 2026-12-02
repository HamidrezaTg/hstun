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
| `SpeedTest(profileJSON, protector) string` | bandwidth to the profile's exit, no tunnel needed (a running one only shares the link): opens its own session, downloads and uploads over the exit's probe streams, each direction stopping at 4 MB or 6 s (the profile's `speed_bytes`, when set, caps both directions together: half each), timing only the steady part (after the first 32 KB, so no handshake in the figure); JSON `ok`, `down_mbit`, `up_mbit`, `ms` (session setup), `carrier`, or `error`; at most 20 s. With carrier `auto` it tries ws, http, chunk in turn. Needs an exit with probes on (0.5.0 or later) |
| `CFScan(profileJSON, mode, extra, protector) string` | Cloudflare edge addresses of one path, no tunnel needed. `check`: JSON `cloudflare` (the profile or code has connect edges, or the server name resolves into Cloudflare's published ranges, `internal/cfedge/ips-v4.txt` from cloudflare.com/ips-v4). `scan`: ranks the path's own edges + `extra` (comma list of stored good ones) + 100 random addresses from those ranges; `rank`: the same without the random ones. TLS handshakes with the path's SNI and fingerprint (`client.ScanEdgesDial`, 16 at once, least loss then lowest median), within about 1 MB and 30 s (`SpeedCancel` ends it); JSON `best` (up to 5 `ip:443`, best first), `results`, `attempts`, `bytes`, `drawn`, or `error` |
| `SpeedCancel()` | ends the running speed tests (they return `error`); harmless when none runs |
| `ExitInfoFor(profileJSON, protector) string` | where one profile's server comes out, no tunnel needed: starts the profile's connection of its own, asks `ipwho.is` through it (falls back to `api.ipify.org`), retries up to 20 s while an hstun session comes up; JSON `ip`, `country`, `code` or `error`. Safe in parallel (the app runs 4 at a time) |
| `PoolSetVisible(visible bool)` | tells a running pool whether the app is on screen (idle servers are re-ranked every 10 minutes then, every 30 otherwise) |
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

## Pool mode

A profile with a `pool` object makes the tunnel's upstream a `Pool` (`pool.go`) instead of one server; the VPN mode, the local
proxy, DNS and the app's own lookups use it exactly like a single profile.

```json
{"dns": "1.1.1.1:53", "proxy_listen": "127.0.0.1:0", "udp": "auto", "quic": "block",
 "pool": {"hot": 2, "exit_country": "",
          "members": [{"id": "p1", "name": "Frankfurt", "profile": {"code": "hstun-pair:..."},
                       "exit_ip": "46.0.0.1", "exit_country": "Germany", "exit_code": "DE", "exit_at": 1800000000,
                       "latency_ms": 41, "down_mbit": 38.5}]}}
```

- `hot` (1..4, default 2) members are connected at once; the others are not started. Each member is an hstun profile run
  as an upstream of its own (no listener, no fixed port). The pool-level `dns`, `mtu`, `udp`, `quic` and `proxy_*` fields apply to the
  whole pool; the proxy mode is a SOCKS5 CONNECT front (UDP ASSOCIATE is refused there; the VPN mode carries UDP).
- **Scheduling.** A new TCP stream or UDP association goes to the hot, healthy member with the fewest active streams (ties: lower
  latency, then id); an existing stream stays on its member. A dial that fails is tried on the next member at once.
- **Health.** A member gets no traffic until its first probe passes (one HTTP GET to the ping page through it, `ping_url` of the
  member profile or `gstatic.com/generate_204`: a member can be "running" while its server is dead, so only a request tells).
  Hot members are probed every 30 s; two failed probes in a row mark it down (one failed probe is re-checked after 5 s). Three dial
  errors in a row make the next probe urgent, and one more failure marks it down. The best idle member is started in the background
  at once; a down member is retried after 30 s, 60 s, ... up to 10 min.
- **Idle ranking and promotion.** Every 10 min (app on screen) or 30 min the idle members that were measured longest ago (at most 6) are
  started for a moment and timed with the same probe, two at a time. When the best idle member scores below 70 % of the worst hot
  member's score in two rounds in a row, it is started as an extra; when it is healthy the worst hot member drains (no new streams;
  closed when its streams end or after 2 min). Score = latency (probe average while hot, idle probe otherwise, the app's earlier ping
  as a fallback) x (1 + 3 x probe failure rate) + a speed penalty (400 / Mbit/s of download, 100 when unknown).
- **Exit country.** `exit_country` (an ISO code, case-insensitive, e.g. `DE`) restricts the pool to members whose known exit country is
  that one (`exit_code` from the app's cache or the pool's own lookup; a member with no known country is not used); failover stays
  inside it, and when none is up the pool is `down` and `Dial` fails with an error that names the country instead of leaving from
  another one. With `exit_country` empty any member can serve. A member whose first probe has no (or an old) exit record asks
  `ipwho.is` through itself in the same request; the country is reported in the stats so the app moves the profile to the right
  group, and a member that turns out to leave from another country than the restriction is dropped.
- **Stats.** `Stats()` keeps the usual fields (`carrier` is `pool`, `sessions` is the number of hot members, `bytes_*` and `streams`
  are totals that survive a member stopping) and adds `pool`: `state` (up, connecting, down), `hot_target`, `hot`, `exit_country`,
  `exit_now` (the one address every hot member leaves from, else ""), `exit_ips`, `country_now` (the one country code, else ""), `exit_codes`, `active`, and `members` with `id`, `name`, `kind`,
  `state` (hot, starting, draining, down, idle), `active`, `opened`, `failed`, `latency_ms`, `score`, `bytes_down`, `bytes_up`,
  `exit_ip`, `exit_country`, `exit_code`, `exit_at`, and `reason` for a down one.

Tests: `pool_test.go` (fake members: scheduling, first probe, failover, burst, promotion and hysteresis, drain, exit restriction,
all down, recovery), `pool_e2e_test.go` (three real hstun exits, one exit killed mid-session; an exit group
that goes down; exit lookups).
