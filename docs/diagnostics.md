# PTunnel diagnostics reports

A provider that wants to know which path works on which ISP can ask PTunnel for a small daily report. Nothing is sent unless the
subscription's responses carry the header `PTunnel-Report: 1` (also accepted as a `#PTunnel-Report: 1` line in the body) and the user has
"Settings > General > Send diagnostics" on. It is on by default, except when an F-Droid client installed the Android app (the same
run-time check as the update check); the Windows app has it on.

## Where and when

- `POST <subscription URL without query and trailing slash>/report`, `Content-Type: application/json`, at most 64 KiB, `User-Agent: PTunnel/<version>`.
  Through the tunnel when it is up (like the subscription fetch), else direct. Answer 2xx = accepted; anything else counts as a failure and
  is not retried before the next day.
- Once a day per subscription, and soon after a crash (at most once an hour). Only while the app is open.
- `GET <subscription URL without query and trailing slash>/asn`, once a day per network, always direct (outside the tunnel, on Android with a
  protected socket) so the server sees the device's own connection. Answer `{"asn": n, "org": "", "cc": ""}`. PTunnel asks no third-party
  IP service for this.

## Schema v1

```json
{"v":1, "app":"0.10.0", "os":"android 14", "net":"wifi|cell|other", "android_sdk":34, "battery_restricted":false,
 "since":1700000000, "until":1700086400,
 "paths":[{"key":"16 hex chars", "name":"Helsinki · ws direct", "carrier":"ws|http|chunk",
           "connects":3, "fails":1, "errors":{"timeout":1}, "drops":0, "connected_s":3600,
           "ping_ms":42, "down_mbit":12.5, "up_mbit":3.2, "bytes_down":0, "bytes_up":0,
           "edge":"104.16.1.1", "edges":[{"ip":"104.16.1.1", "verified":"traffic|speed|scan|none", "at":1700000000}]}],
 "networks":[{"net":"wifi|cell|other", "asn":44244, "org":"", "cc":"IR", "mcc_mnc":"", "operator":"",
              "ipv6":true, "private_dns":false, "paths":["path key", "..."]}],
 "crashes":[{"at":1700000000, "type":"java.lang.IllegalStateException", "stack":"<= 8 KiB"}],
 "logs":["<= 200 recent warning and error lines of the tunnel, scrubbed"]}
```

- Only the paths of the subscription the report goes to. `key` is the first 16 hex characters of SHA-256 of `"ptunnel-path\0" + server (lower case) + "|" + carrier`.
- `error` kinds: `dns`, `timeout`, `refused`, `unreachable`, `tls`, `auth`, `reset`, `permission`, `other`.
- `android_sdk` and `battery_restricted` (Android's battery optimization is not ignored for the app) are only sent by the Android app.
- `networks` says which paths were used on which network, so the server can tell which works on which ISP. `asn`/`org`/`cc` are what the
  server answered to `/asn` (0 and empty when it did not), `mcc_mnc` and `operator` are cellular only (from the OS, no permission needed).
- Edges: `verified` is how the first edge of the path's Cloudflare list was verified on this network (live traffic, a speed test, a scan).

## What is never in it

Destination hosts, IP addresses or DNS names (log lines that name a destination are dropped; every other IPv4/IPv6 address and host name
that is not the path's own server or edge becomes `x`, and so do long secret-looking tokens, pair codes and secret paths), the device's own
IP address, Wi-Fi names (a hash is used inside the app as a key and never sent), device ids, location, installed apps, the pair code, keys.
`Settings > General > Last report` shows the last report that was sent, as it was sent. The code is `Diagnostics.kt` (`buildReport`,
`scrubLog`, `scrubStack`) in the shared Kotlin module; tests in `DiagnosticsTest`.

## The agent (Linux and Windows)

`hstun client` with `subscription = "..."` sends the same report, built by `internal/diag` (the Go port of `Diagnostics.kt`, with the app's
test cases), only when the subscription's response carried `PTunnel-Report: 1` and `report` is not `false` in the config. Differences:
`User-Agent: hstun-agent/<version>`, `os` is `linux <kernel release>` or `windows <major.minor.build>`, `net` is `"other"`, `networks[]` has
one entry per network the agent ran on (`mcc_mnc` and `operator` empty, `ipv6` = a global IPv6 address exists, `private_dns` false), `asn`
is `<subscription URL>/asn` fetched directly once a day per network, `crashes` is empty, and `logs` are the agent's own warning and error lines,
scrubbed the same way. The network id (a hash of the default route's interface and gateway) is never sent. The counters live in
`state_dir/paths.json`; `hstun sub show` says when the last report was tried.
