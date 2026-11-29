# Plan: carry UDP (DNS, QUIC, calls), also through Cloudflare

Status: written 2026-11-28. **Phases 1 and 2 are built (2026-11-29, branch `feat/udp`, 0.7.0); phase 3 is built (2026-11-29,
branch `feat/udp-realtime`, for 0.8); phases 4-6 are not** (the Android side of phase 4 is worked on separately). It follows the
Android client plan, whose first version is TCP only.

## What is built (phases 1-2)

- Wire (`internal/proto/udp.go`): `KindUDP = 5`; open payload `u8 flags | u8 atyp | addr | u16 port` (first destination;
  flags `dns` = 1, `realtime` = 2); frames `u16 length | u8 atyp | addr | u16 port | payload`, address types as SOCKS5
  (1 IPv4, 3 name, 4 IPv6), the address in every frame. Fuzz test `FuzzUDPFrame`.
- Caps: the capability stream now carries words; an exit announces `pad1 udp` (`udp = "on"`) or `pad1 udp53` (`"dns"`),
  entries still announce `pad1`. Older peers look for `pad1` as a substring, so they are unaffected. The entry's hub opens
  `KindUDP` streams only on sessions whose exit announced the level a destination needs (53 needs `udp53`, others `udp`),
  and sends the first datagram right behind the open header without waiting for the reply byte (one round trip for DNS).
- Queues (`internal/dgram`): 64 datagrams / 64 KB per direction, oldest dropped and counted; a stuck stream blocks only
  its writer goroutine, the reader always drains the stream.
- Exit (`internal/exit/udp.go`): `[socks_exit] udp = off|dns|on` (default `dns`, only with the SOCKS exit enabled); one
  unconnected UDP socket per association (one public source port for every destination, which STUN/ICE need; replies
  only from destinations sent to), names resolved by the exit and cached for a minute, at most 256 destinations; idle
  10 s (dns flag and only port 53 so far) / 60 s / 5 min (realtime); policy = `deny_private` + always no multicast,
  broadcast or unspecified, port 0 refused, `allow_ports` for `on`; per key `max_udp_assocs_per_key` (128) and
  `max_udp_pps_per_key` (2000, datagrams sent out), bytes in `max_mbit_per_key`; per-key counters under `udp` in `/stats`.
- Entry: SOCKS5 UDP ASSOCIATE (`internal/socks5`, `internal/entry/udp.go`), `[socks] quic = block|allow`.
- Device core: `internal/tun` sends DNS as UDP when the exit carries it (else DNS over TCP as before), other UDP flows
  as associations when the exit announced `udp`, refuses UDP 443 unless `quic = "allow"`, refuses IPv6 UDP flows;
  `mobile` profile keys `udp` and `quic`, new counters in `Stats()`.
- Tests: `internal/proto/udp_test.go`, `internal/dgram`, `internal/exit/udp_test.go` (policy, limits, timeouts, strangers),
  `internal/e2e/udp_test.go` (echo and DNS-flagged association on ws, http, chunk; SOCKS5 UDP ASSOCIATE direct and
  reverse; no-UDP exit), `internal/tun` (fake associations), `mobile` (DNS as UDP, fallback to TCP), and UDP cases in
  `scripts/test-compat.sh`.

## What is built (phase 3)

- Realtime rule (`internal/entry/realtime.go`, both the SOCKS5 and the device-core paths): never 53 or 443; known call ports
  (3478-3481, 5349-5350, 19302-19309, 8801-8810, 596-599, 1400); or a destination learned as voice-like (>= 20 datagrams of
  <= 400 bytes in one second within an association's first 5 s, remembered 10 min, at most 256). The association that
  teaches it is not moved (a new exit port would break the call). Deterministic test with a fake clock.
  The device core also makes every flow from an app socket with a recent realtime flow realtime (STUN first, then the peer,
  same source port) and opens realtime flows in the background (`internal/tun` `udpRealtime`, `TestUDPRealtimeFlows`).
- Realtime session (`internal/client/realtime.go`, direct-mode entry): dialed on the first realtime association (it waits at
  most 2 s), the client's current carrier, never chunk; announces `rt`; only realtime associations go to it
  (`entry.Session.Realtime`, `Hub.OpenUDP(..., realtime)`), and they fall back to a main session when it cannot be had (dial
  failure or the exit's `max_sessions_per_key`: 30 s pause before the next try); closes after 2 min without associations;
  `[client] realtime_session = "off"` turns it off. A reverse-mode entry cannot dial and keeps the old behaviour.
- Coalescing (`mux.Coalescer`, 3 ms window) under yamux on the realtime session, on the entry and, after `rt`, on a 0.8 exit:
  a yamux header and its body and datagrams of other calls ready within 3 ms leave as one record. Measured
  (`TestCoalescerVoiceLoad`, 3 flows x 50 pps x 160 bytes on loopback): 2.03 records per datagram without, 0.68 with; median
  added delay 3.1 ms, p99 3.5 ms.
- Probe: `hstun probe -udp 5s` (KindProbe `udpecho`, answered by the exit itself) reports loss, p50/p95, jitter and a calls
  rating (ok / poor / no); `hstun-ctl test --matrix` has a calls column. Older exits: "udp: not supported".
- Installer: `install.sh exit --udp off|dns|on`, `hstun-ctl edit --udp`, `status` shows the level and the UDP counters.
- Counters: `realtime`, `realtime_on_session`, `realtime_learned`, `realtime_sessions` in the entry's `/stats` `udp`;
  sessions show `"realtime": true`.

Not built yet: padding records to a few fixed sizes on the realtime session and the wire-benchmark comparison (stealth,
below); a realtime session for a reverse-mode entry (the server would have to ask the exit to dial one: a wire change); the
device core's own probe (`mobile` `Probe`) does not run the UDP echo yet; the Android UI for `quic` and a calls indicator
(phase 4), real-path tests (phase 5) and a native UDP carrier (phase 6).

## Goal and the main constraint

Carry UDP flows (DNS, QUIC/HTTP3, voice and video calls, games) from the entry to the exit and back, on **every carrier**, so that it also works where the
only open path is a CDN such as Cloudflare.

Cloudflare forwards HTTP/1.1, HTTP/2 and WebSockets to the origin, but not raw UDP and not HTTP/3 datagrams (it ends HTTP/3 at its edge and talks to the
origin over TCP). So **through Cloudflare, UDP has to travel inside the tunnel we already have**: as datagrams framed inside a mux stream, over the ws, http or
chunk carrier. A native UDP carrier (QUIC datagrams, MASQUE CONNECT-UDP) is only possible on direct paths and is a separate, later item.

The cost of UDP inside TCP is head-of-line blocking: one lost TCP segment delays every datagram behind it. DNS and QUIC tolerate that; calls notice it on
lossy paths. The design below keeps that delay as small as it can and never adds queueing on top of it.

## Design

### Protocol (internal/proto, internal/mux)
- New stream kind `KindUDP = 5`. One stream per UDP association (one local source address and port), opened by the entry; the open payload carries the
  first destination and flags (`dns`, `realtime`).
- Inside the stream, datagrams are length-prefixed frames: `u16 length | u8 address type | address | u16 port | payload`. The address travels in every
  frame, so one association can talk to several destinations (STUN, ICE, QUIC migration) as SOCKS5 UDP ASSOCIATE allows.
- The sealed layer (AES-256-GCM) and padding stay as they are; a datagram frame is just bytes on the stream.
- Capabilities: the entry announces `udp` on the existing `KindCaps` stream; an exit that does not answer `udp` gets no UDP streams (the entry drops UDP, or
  turns DNS into DNS over TCP as today). Old and new ends keep working together; the compat test (`scripts/test-compat.sh`) gains UDP cases.
- Back-pressure: a UDP stream never blocks the sender. Each direction has a small bounded queue (for example 64 datagrams or 64 KB); when it is full the
  oldest datagram is dropped and counted. Late voice packets are worse than lost ones.

### Exit (internal/exit, internal/server)
- One UDP socket per association, connected lazily per destination; replies are framed back on the same stream.
- Idle timeouts: 10 s for DNS-only associations, 60 s otherwise, 5 min with the `realtime` flag; closed when the stream closes.
- Policy, same as the SOCKS exit and stricter for strangers: no private, loopback, link-local or multicast destinations; per-key limits on associations,
  packets per second and bandwidth (extends `max_mbit_per_key`, `max_new_streams_per_sec_per_key`); a config switch `udp = "off" | "dns" | "on"`.
- Stats per key: associations, datagrams in/out, drops.

### Entry (internal/entry, internal/socks5, the Android core)
- SOCKS5 `UDP ASSOCIATE` (RFC 1928) in `internal/socks5`, so proxy-mode apps and desktop clients can send UDP.
- The device core (gVisor netstack in the Android plan) hands UDP flows straight to the UDP streams, not through SOCKS.
- DNS: carried as UDP by default once the exit supports it (fast, one round trip); DNS over TCP stays as the fallback for old exits.
- QUIC: a per-profile switch `quic = "block" | "allow"`. `block` answers UDP 443 with ICMP-unreachable-style refusal so browsers fall back to TCP, which is
  usually faster through a TCP tunnel; `allow` carries it.

### Low-latency handling for calls
- A **separate session for realtime UDP** (its own carrier connection), so a download on the main session never queues voice packets. Opened on demand
  when the first `realtime` association starts, closed when idle.
- On that session: `TCP_NODELAY`, small TLS records, no padding delays (padding only fills, never waits), keepalive timing unchanged.
- Carrier choice: ws where it works (one long connection, lowest latency, works through Cloudflare); http adds a little; **chunk is not suitable for calls**
  (a new TLS connection per request): on chunk, UDP is limited to DNS and short flows, and the app says so.
- Calls apps often fall back to TCP/TLS TURN on port 443 when UDP fails; that path already works today, so "calls" has a working floor even before this plan.

### Stealth
- UDP inside the tunnel changes the pattern an observer sees inside TLS: a call is a steady 50 packets per second of 100-200 bytes each way. With padding
  `light` this is a recognisable rhythm; the realtime session should coalesce two or three datagrams per record where latency allows (a few ms) and pad
  records to a few sizes. Measure with the wire benchmark (`docs/https-parity-plan.md`) before and after.

## Phases

1. **Core UDP streams (about 1 week):** `KindUDP`, framing, bounded queues, caps negotiation, exit sockets with timeouts and policy, unit and e2e tests with a
   UDP echo and DNS through a local exit; old/new compat cases.
2. **SOCKS5 UDP ASSOCIATE and DNS over UDP (3-4 days):** `internal/socks5`, config switches (`udp`, `quic`), docs (`docs/config-reference.md`).
3. **Realtime session (about 1 week, built):** separate session for `realtime` associations, coalescing, drop counters in `/stats` and `hstun probe` (UDP echo
   with jitter and loss figures, so `test --matrix` can rate a path for calls).
4. **Android integration (with the Android client):** netstack UDP to the core, the `quic` switch in the UI, a "calls" indicator per carrier.
5. **Real-path tests (needs people in Iran):** DNS, QUIC browsing, a WhatsApp/Telegram/Meet call over ws direct, ws via Cloudflare, http via Cloudflare, chunk;
   record latency added, jitter, loss, and whether the call held for 10 minutes.
6. **Later, direct paths only:** a native UDP carrier (QUIC with datagrams, or MASQUE CONNECT-UDP behind nginx/Caddy) for paths that let UDP through; it
   removes head-of-line blocking but cannot cross Cloudflare to the origin, and UDP from Iran is often throttled, so it is an extra arm, not the default.

## Tests

- Go: framing fuzz test; e2e UDP echo per carrier (`internal/e2e`), drop behaviour under a slow reader, timeouts, policy refusals, compat with an old peer.
- Loss and latency: the existing budget proxy (`internal/testutil`) plus `tc netem` on a test host to compare voice-like traffic (50 pps) at 0, 1 and 3 % loss.
  Built so far: the in-process delay proxy (`testutil.FlakyBudgetProxy` with a delay) in `TestProbeUDPEcho`; `tc netem` needs a
  test host with root and is not done.
- Cloudflare: the ws and http carriers through a cloudflared front, DNS and a QUIC client, before any phone test.

## Limits to state

- Through a TCP tunnel, UDP inherits TCP's delays on loss; calls on bad paths will stutter more than on a native UDP VPN.
- Chunk carries DNS and small flows only.
- QUIC usually performs better blocked (falling back to TCP) than carried; the default is `block`.
