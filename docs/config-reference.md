# Configuration reference

The installer writes these files for you (`/etc/hstun[-NAME]/server.toml` and `client.toml`). Edit them and run `systemctl restart hstun[-NAME]-server` (or `-client`), or use `hstun-ctl edit`.

## Manual setup (without the installer)

```bash
scripts/build.sh                                 # static linux/amd64 binary in bin/hstun
hstun keygen -out /etc/hstun/secret              # on the server; copy the same file to the client (0600)
hstun check -config /etc/hstun/server.toml       # validate before running
hstun server -config /etc/hstun/server.toml      # the listening host
hstun client -config /etc/hstun/client.toml      # the dialing host
```

Example configs and systemd units: `deploy/`. The secret is hex in a 0600 file;
hstun refuses to start with looser permissions and never prints it.


## Config summary

Examples: `deploy/server.example.toml` and `deploy/client.example.toml` (reverse),
`deploy/server-exit.example.toml` and `deploy/client-entry.example.toml` (direct).
Rules enforced by `hstun check`: an entry's forwards need `listen` and no `target`,
an exit's need `target` and no `listen`; `[socks]` only on an entry, `[socks_exit]`
only on an exit; SOCKS5 and admin listeners must be loopback (SOCKS only with
`allow_public = true` otherwise).

Server (`deploy/server.example.toml`): `role`, `listen`, `tls_cert`/`tls_key`, `carriers`,
`ws_path`/`http_path` (set your own; anything else is answered by the decoy site), `decoy_dir`, `secret_files` (several
allowed for rotation), `trust_proxy = "cloudflare"` + `cf_ranges_file` (or `"loopback"` behind a local nginx, or `"cloudflared"` behind a local cloudflared, see below)
(`CF-Connecting-IP` is trusted only from those ranges), connection and auth-failure
limits (`max_conns`, `max_conns_per_ip`, `auth_fail_per_min_per_ip`,
`forward_max_conns_per_ip` for the entry forward/SOCKS ports, optional
`allow_from` source CIDRs), `admin_listen` (`/stats`, loopback), `[[forward]]`, `[socks]`
or `[socks_exit]` depending on the role.

Per-key limits and stopping (server; `0` = off):

| key | default | meaning |
|---|---|---|
| `max_mbit_per_key` | off | megabits per second, **each direction**, shared by every session of one secret key. A key that moves more than this is slowed down by ordinary TCP back-pressure; nothing is dropped |
| `max_new_streams_per_sec_per_key` | off | exit role: how many new streams the key may open per second (a burst of twice that, at least 10, is allowed). Over the rate the exit resets the stream, the entry fails that one connection; `/stats` counts `streams_throttled` |
| `drain_timeout` | `10s` | how long a stopping process lets the streams in flight finish. See "Stopping" in [operations](operations.md). `0s` stops at once; also a key of `[client]` |

Traffic shaping (see [security](security.md) and [stealth plan](stealth-plan.md)); the first three apply to the client, `padding` to both ends:

| key | default | meaning |
|---|---|---|
| `padding` | `light` | `off`, `light` (small records get 0-400 random bytes) or `strong` (the first 16 records look like 900-1400 byte ones, small ones get more). Used only when the peer announced that it reads padding, so a 0.4 or older peer sees no change; keepalives also carry a random-size filler |
| `tls_fragment` | `off` | `tcp` (the first TLS record leaves as small TCP segments a few ms apart). Defeats filters that read only the first packet; adds a few ms per connection. `record` (re-framed as several TLS records) and `both` are still accepted in a config file, but the client logs a warning and the installer no longer offers them: **measured 2026-11-14 from an Iran-side host to an nginx exit, `tcp` worked, `record` and `both` broke the tunnel (the session came up, data did not flow)**. Check any mode with `hstun-ctl test --matrix` first |
| `http2` | `auto` | client, http and chunk carriers (Chrome profiles: `chrome`, `chrome133`, `chrome_nopq`): `auto` sends Chrome's fetch ClientHello (ALPN `h2, http/1.1` with ALPS) and speaks HTTP/2 when the server or its front (nginx, Cloudflare) chooses `h2`, with Chrome's SETTINGS, WINDOW_UPDATE, priority and header order; if it chooses `http/1.1` (an exit of 0.8.1 or older, a front without HTTP/2) the session runs over HTTP/1.1 as before, on the same first connection. `off` sends the WebSocket-type hello (`http/1.1` only) and HTTP/1.1. The ws carrier and the other profiles always use `http/1.1`. See "HTTP/2" below. **New after 0.8.1, not yet measured on the Iran to Cloudflare path: if chunk or http stops working after the upgrade, set `http2 = "off"` and report it** |
| `session_age` | `auto` | replace a carrier session on a timer: `auto` is a random 10-40 minutes, `off`, or a duration (varied by +-25 %, at least 1m). The old session takes no new streams, finishes its own (up to 2 minutes), then closes. Needs `conns` of 2 or more; ignored by the chunk carrier |
| `disable_probe` | `false` | exit role: refuse the measuring streams `hstun probe` opens |

The mux keepalive interval is varied by +-40 % (never above 55 s), and the http carrier sends its session id and sequence numbers in cookies named from the secret `http_path`, not in `X-Hs-*` headers (a client or server that predates this still works with a new one).

These are per *key*, so with several entries that each have their own secret (several `secret_files`), one noisy entry cannot starve the others. With per-user keys they are per *user*, and a user's own speed limit (from `hstun-ctl user add --mbit`) replaces `max_mbit_per_key` for that user.

Per-user keys (exit): `user_master_files` (one key file, two while you change the master) switches them on; every user's key is derived from it and a 16-byte token the user sends in place of its name (id, expiry, speed limit; the handshake authenticates it, so a user cannot extend its own key). `users_revoked_file` lists revoked user ids, one per line, `#` comments allowed; the exit re-reads it when it changes and closes the sessions of revoked or expired users within about five seconds. `hstun-ctl user add|list|revoke` manages both. A client using a user key sets `user_token` (32 hex characters, from the pair code's `user=` line) next to its `secret_file`.

Client (`deploy/client.example.toml`): `role`, `server`, optional `connect` (dial an IP
while keeping the hostname for SNI/Host; one `"ip:port"` or a list, see below), `carrier` (`ws`, `http`, `chunk` or `auto`, which fails over ws → http → chunk; `auto_order` sets the list), `conns` (2 is enough; more connections did not measure faster), `dial_stagger`
(spreads the first dials, default `2s`), `user_agent`, `tls_verify`
(`system`, `ca_file` or `spki`; never off), `tls_fingerprint` (the ClientHello: `chrome` by default (Chrome 158's hello, captured; about 2 KB), `chrome133` (the Chrome 133 preset that was the default up to 0.6, about 200 bytes smaller), `chrome_nopq`, `firefox`, `safari`, `ios`, `android` or `go`; see [security](security.md)), `tls_mlkem` (only for `tls_fingerprint = "go"`; default false; it worked to one host and broke the upgrade to another, so test each path before enabling; the `chrome` profile carries the post-quantum share like real Chrome, use `chrome_nopq` if a path cuts the large hello), `drain_timeout`, `[[forward]]`
(`name` -> local `target`), `[socks_exit]` (`deny_private` refuses loopback,
private, CGNAT, link-local and the host's own addresses; port 25 is refused unless it is listed in `allow_ports`).

### `connect`: one edge address or several

```toml
connect = "104.16.0.1:443"                                          # one address (as before)
connect = ["104.16.0.1:443", "104.21.43.22:443", "104.18.0.1:443"]  # several: scored, with failover
```

A comma list in one string works too (`"a:443,b:443"`, what `--connect` writes). With several addresses the client stays on one,
times every dial plus TLS handshake and counts connection failures per address, and moves to the best other one after 3 failed dials in
a row with no good dial for 10 seconds (a lossy path that fails a few percent of dials does not move it). Every 5 minutes it does one
TLS handshake to each address not in use, and moves to one that is clearly faster (score under 3/4 of the current one). The score is
the smoothed handshake time, weighted by the share of failed dials; lower is better. `/stats` shows the address in use (`edge`), its
score (`edge_score_ms`), every address with its counts (`edges`) and how often the client moved (`edge_switches`). At most 32 addresses.
To find good addresses from the entry host, run `hstun-ctl scan-edges` (see [operations](operations.md)).

### HTTP/2 (http and chunk carriers)

With `http2 = "auto"` (the default) every connection of the http and chunk carriers offers `h2`. The Go exit (direct mode)
accepts it on its TLS listener; behind nginx (`trust_proxy = "loopback"`) or Cloudflare the front ends HTTP/2 and the hop to the
exit stays plain HTTP/1.1, so nothing changes on the server. What changes on the wire:

- **http carrier**: one HTTP/2 connection carries all requests of a session (uploads and long-polls as parallel streams), as a
  browser keeps one connection per site; before, it was several HTTP/1.1 connections.
- **chunk carrier**: the path's cut counts bytes per TCP connection, so the byte budget is per connection over all its streams:
  a connection takes another request only while what it has carried plus what its requests in flight may still carry stays under
  `chunk_up_bytes` + 1 KB up and `chunk_down_bytes` + 2 KB down (the tuned sizes, see below); then a new connection is opened.
  Uploads and polls use separate connections, so a cut is seen by the requests of the direction that caused it and the adaptive
  sizes shrink the right direction. Small requests (interactive traffic, idle polls) share connections, so there are fewer TLS
  handshakes; bulk transfers still use about one connection per full chunk. An upload connection whose request has not been
  answered for 0.8 s takes no new request (hedged copies go elsewhere), and a connection idle for 5 s is not reused.

`hstun-ctl test --matrix` runs on the same client code, so `http`/`chunk` rows test HTTP/2 where the path offers it.

### Chunk sizes (chunk carrier)

`chunk_up_bytes` and `chunk_down_bytes` are the ceiling. The client adapts below it, for every session of the process at once, and
applies a change to the chunks a running session has not numbered yet (a numbered chunk keeps its size):

- **Shrink** (x2/3, one direction, floor 2 KB up and 4 KB down) only when the size is to blame: after a session got stuck, its close
  request is the small probe. If that passes, and in the stuck direction full-size requests were cut again and again on established
  connections (no answer in time, or an answer that stopped in the middle) for at least a second, and no full-size request passed in
  between, the size shrinks. At most once per 5 minutes per direction, except for a session dialed at the new size, which may shrink it
  again.
- **No shrink on outages**: dial and TLS failures, resets before an answer, CDN 5xx answers (502, 524, ...) and a probe that fails
  mean the path is down, not too small. The client reconnects at the same sizes.
- **Grow** x1.5 for every 3 minutes a session runs without trouble, up to the configured sizes, without replacing the session.
- **Reset** to the configured sizes after 30 minutes without a stuck event.

`/stats` shows `chunk` (`up`, `down`, `configured_up`, `configured_down`, `shrinks`, `grows`, `resets`); `hstun-ctl status` prints the
sizes next to the configured ones. Every "session ended" log line has a `reason` (`stuck-up`, `stuck-poll`, `closed-by-peer`,
`keepalive`, `rotated`, `carrier-switch`, `stopped`, `dial-failed`, `closed`), for a stuck chunk session the `cause` (`size`,
`connection`, `unclear`) and whether it `shrunk`, the chunk sizes and the edge in use. `/stats` counts the reasons
(`session_ends`) and shows the last one (`last_session_end`).

### UDP (0.7.0)

UDP travels inside the tunnel as datagrams framed in a stream (one stream per UDP association), on every carrier, so it also
crosses Cloudflare. It only goes through the SOCKS exit: an exit without `[socks_exit] enabled = true` carries no UDP, and
neither does one whose peer is older (see "Compatibility" below). Design and limits: [udp plan](udp-plan.md).

| key | where | default | meaning |
|---|---|---|---|
| `udp` | `[socks_exit]` | `dns` | `off` (no UDP), `dns` (UDP to port 53 only: DNS as UDP, one round trip instead of a TCP connection per query) or `on` (any port; with `allow_ports` set only those and 53). The same address policy as TCP applies (`deny_private`), and multicast, broadcast and unspecified destinations are always refused |
| `max_udp_assocs_per_key` | `[server]` | `128` | exit role: UDP associations one key or user may have open at once; over it the stream is refused |
| `max_udp_pps_per_key` | `[server]` | `2000` | exit role: datagrams per second the key may send out (a burst of a quarter of that, at least 64); over it datagrams are dropped and counted (`denied`) |
| `quic` | `[socks]` | `block` | entry: `block` drops SOCKS5 UDP datagrams to port 443, so apps use TCP (usually faster through a TCP tunnel); `allow` carries QUIC |
| `realtime_session` | `[client]` | `on` | direct-mode entry: `on` opens a separate carrier session for realtime associations (calls) while they run, `off` keeps them on the main sessions (see "Realtime associations" below) |

Bandwidth of UDP counts in `max_mbit_per_key` like everything else on the session. A config built in code (tests, the device
core) that leaves these zero gets `udp = "dns"` and no UDP limits; `hstun check` and the loaders fill the defaults above.

The entry offers SOCKS5 `UDP ASSOCIATE` (RFC 1928) on its `[socks]` listener when the exit announced UDP; otherwise the request
gets "command not supported" (as before). The relay socket is bound next to the SOCKS listener and accepts datagrams only from
the IP of the TCP control connection (and the port the client named, or the first one it uses); fragmented datagrams
(`FRAG != 0`) are dropped. The association ends with the control connection or after `idle_timeout` without a datagram.

On the exit an association ends after 10 s without traffic when it carries only DNS, 60 s otherwise, 5 min when the entry
marks it realtime (a call, see below). `/stats` lists per key or user under `udp`: `associations`, `active`,
`refused`, `datagrams_in` (from the entry), `datagrams_out` (replies), `drops` (full queues) and `denied` (policy or packet
rate); on an entry `udp` has the same counters for its side plus `realtime` (associations opened as realtime),
`realtime_on_session` (of those, the ones on the realtime session), `realtime_learned` (destinations learned as voice-like)
and `realtime_sessions` (0 or 1). A realtime session is listed in `sessions` with `"realtime": true`, on the entry and on a
0.8 exit.

#### Realtime associations (calls, 0.8)

The entry marks a UDP association realtime when it opens it, from its first destination (one rule for SOCKS5 UDP ASSOCIATE
and the device core, `internal/entry/realtime.go`):

1. port 53 and 443 never;
2. known call ports: 3478-3481 and 5349-5350 (STUN/TURN: WebRTC, WhatsApp, Teams), 19302-19309 (Google Meet, Duo), 8801-8810
   (Zoom), 596-599 and 1400 (Telegram). A WebRTC call's socket sends its first packet to a STUN or TURN server, so the
   call's association is caught here;
3. a destination learned as voice-like: an association that within its first 5 s sends at least 20 datagrams in one second,
   none over 400 bytes, marks its first destination realtime for 10 minutes (at most 256 remembered). The association that
   taught it is not moved (it would get a new public port at the exit, which breaks a running call); the next one to the
   same peer or relay is realtime from its first packet.

The device core (VPN mode) sees one flow per app socket and destination, so it adds: every flow from an app socket (source
address and port) that had a realtime flow in the last 10 minutes is realtime too (a WebRTC socket talks to the STUN server
first, then to the peer from the same port), and a realtime flow is opened in the background so the packet handler never
waits for the realtime session. `Stats()` in VPN mode counts them as `udp_flows`; `internal/tun` `Stats.UDPRealtime` has
the realtime ones.

A direct-mode entry (`[client] role = "entry"`, the device apps) then dials a **realtime session** the first time a realtime
association opens and sends realtime associations over it, so a download on the main sessions cannot queue voice packets
behind it. Its rules:

- the same carrier as the client uses at that moment, never `chunk` (with only chunk working realtime associations stay on
  the main sessions; the flag still gives them the 5 min idle timeout at the exit);
- the association waits at most 2 s for the session to come up, then goes to a main session; a dial that fails or a session
  the exit refuses keeps realtime on the main sessions for 30 s before the next try;
- TCP_NODELAY (Go sets it on every connection), the normal keepalive and `padding`; writes within 3 ms are coalesced into
  one record (a datagram waits at most 3 ms; padding rides on the merged record and never waits). The entry announces `rt`
  on the capability stream, and a 0.8 exit coalesces its writes on that session the same way;
- it closes after 2 minutes without a realtime association;
- it is one more session for the key at the exit: with the default `max_sessions_per_key = 16` and `conns` up to 15 there is
  room; at the cap the exit refuses it and realtime stays on the main sessions. `session_age` does not apply to it.

A reverse-mode entry (the server) cannot dial, so there realtime associations go to the least loaded session as before.

Device profile (`mobile`, JSON): `"udp": "auto"` (default; DNS as UDP and other UDP flows when the exit carries them, else DNS
over TCP and other UDP refused) or `"off"`; `"quic": "block"` (default; UDP 443 is refused at once so browsers fall back to
TCP) or `"allow"`. `Stats()` adds `udp_level` (0 none, 1 DNS only, 2 all), `udp_assocs`, `udp_out`, `udp_in`, `udp_drops`,
`udp_denied`, and in VPN mode `dns_udp`, `quic_blocked`, `udp_flows`. IPv6 UDP flows stay refused like IPv6 TCP.

Compatibility: the exit announces `udp` or `udp53` on the capability stream; an entry opens UDP streams only to an exit that
announced them, so a new entry with an older exit behaves as before (DNS over TCP, UDP refused) and an older entry never opens
one, whatever the exit's `udp` says. An older exit takes the realtime session as an ordinary session of the key and ignores
`rt` (only the exit's side of the coalescing is missing), and answers the probe's UDP echo with a failure (`hstun probe`
reports "udp: not supported"). `scripts/test-compat.sh` checks both directions.

Forwards are matched by **name**: the server only names a forward, the client maps
it to a fixed local target from its own config. A compromised server cannot make
the client dial arbitrary addresses unless `socks_exit` is enabled.


## Example files (`deploy/`)

| file | for |
|---|---|
| `server-exit.example.toml` + `client-entry.example.toml` | the normal arrangement: exit listens, entry dials |
| `server-behind-nginx.example.toml`, `nginx-front.example.conf`, `hstun-nginx*.{service,path,timer}` | exit behind nginx |
| `server-cloudflared.example.toml` | exit behind a Cloudflare Tunnel |
| `client-chunk.example.toml` | entry with the chunk carrier |
| `server.example.toml` + `client.example.toml` | reverse arrangement (the entry listens, the exit dials) |
| `decoy-example/` | static decoy site |
