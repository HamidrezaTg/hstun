# Security

## Looking like ordinary HTTPS

Goal: to a passive observer and to an active prober, the server is a small HTTPS website, and the
client is a TLS client that behaves like one. The carriers are ordinary HTTPS: a WebSocket over HTTP/1.1,
or POST requests over HTTP/2 (or HTTP/1.1 where the server does not offer h2). The client's ClientHello is a browser's (uTLS). More techniques are planned and
benchmarked in [stealth-plan.md](stealth-plan.md).

What is done (each has a test):

- **Browser ClientHello (uTLS).** `tls_fingerprint` picks the profile: `chrome` (the default: the hello of Chrome 158
  for a WebSocket connection, built from a capture of the real browser, JA4 `t13d1516h1_8daaf6152771_5b37b36a67c0`),
  `chrome133` (the library's Chrome 133 preset, the default up to 0.6), `chrome_nopq` (Chrome 120, a smaller hello),
  `firefox`, `safari`, `ios`, `android`, or `go`. On the ws carrier every browser profile offers `http/1.1` as its only ALPN and
  leaves out ALPS, as a browser's WebSocket connection does; on the http and chunk carriers the Chrome profiles send
  Chrome's fetch hello instead (`h2, http/1.1` with ALPS for `h2`, JA4 `t13d1517h2_8daaf6152771_cb7bf5808d99`, also
  built from a capture) and speak HTTP/2 when the server picks it (`http2 = "off"` goes back to the WebSocket hello); it resumes sessions with a ticket
  (`pre_shared_key` last, as Chrome; the `firefox` preset has no `psk_key_exchange_modes` and so does not resume).
  `chrome` has Chrome's GREASE signature algorithm, the ML-DSA entries, `trust_anchors` (`0xCA34`), GREASE ECH and a new
  extension order on every connection. The User-Agent and Sec-CH-UA follow the profile's Chrome version. Golden tests
  compare hstun's hello (first and resumed) with the stored Chrome samples (`internal/carrier/profiles/`, refreshed with
  `scripts/capture-chrome-hello.sh`) and fail on any structural difference; another test completes every profile's
  handshake with `openssl s_server`, the TLS library nginx uses. The fetch hello has its own golden tests (first and resumed). Verification (CA file or SPKI pin) works the same with every profile. Checked against four real public sites on 2026-11-14:
  `chrome`, `chrome_nopq` and `firefox` completed a request on all of them; `safari` failed once with a signature error
  (a uTLS quirk), and `ios` and `android` were not tried, so prefer chrome or firefox. The profiles are those
  of the pinned uTLS snapshot, so they age: a browser profile that is years old is itself a tell, so update the
  library with the releases.

- **Decoy site.** Every request that is not a valid tunnel request gets what a small web server gives.
  What a prober sees now:
  - `GET /` and the site's other files: a generated website that looks maintained (8-12 pages: home, about, contact or
    the kind's equivalents, dated articles, a stylesheet, SVG images, `favicon.ico`, `robots.txt`, `sitemap.xml` when the
    domain is known). Its kind (blog, docs, portfolio, small business), names, text, colours, fonts, layout and class and
    file names come from a per-host seed, so two exits do not look alike. The installer writes it to `decoy_dir`
    (`hstun decoy`); an exit without `decoy_dir` generates one in memory from the host's name and machine id.
  - Headers as nginx serving static files: nginx's content types (with `charset=utf-8` where nginx adds it), an ETag of
    modification time and size, `Last-Modified` (both stable across restarts), conditional and range requests, `HEAD`,
    gzip for text types of 256 bytes or more (weak ETag, `Vary: Accept-Encoding`), no `Server` header, no listings, dot files hidden.
  - Any missing path, any method other than GET/HEAD, the websocket path without a complete upgrade (a missing or wrong
    `Connection`, `Sec-WebSocket-Version` or `Sec-WebSocket-Key` included), wrong methods on the http carrier endpoints,
    malformed or unknown session and handshake ids, oversize or missing bodies and fields, wrong request tags, a
    rate-limited hello and rejected handshakes: the site's own `404.html`, byte for byte the same with the same headers,
    so the status code and body never confirm that a path is the tunnel (a `decoy_dir` without a `404.html` gives a plain
    HTML 404). Before 0.9.1 several of these got 410, 400, 413, 429, 403 or the websocket library's plain-text 426/400
    (audit F1-04, F2-05; `TestAuditPathAnswersLikeMissing`, `TestAuditMalformedUpgradeIs404`).
  - Two answers still differ, both only for a request that carries something secret: a session id the exit handed out
    and closed in the last 10 minutes gets 410 (clients before 0.9.1 need it to reconnect at once; only whoever saw the real
    id can ask), and a hello with the right 1-byte key id (or a valid user token) gets its challenge. The second is an
    oracle: someone who knows `http_path` can confirm the tunnel, and learn the key id, with at most 256 hellos (each wrong
    one counts against the failed-handshake limit, 10 per minute per IPv4 address or IPv6 /64). Closing it needs a hello
    authenticated with the key, a protocol change (T22 in [stealth-plan.md](stealth-plan.md)). Keep `http_path` secret.
  - Behind the nginx front (nginx mode), nginx itself serves the same files and the same 404 page, including for refused
    tunnel requests (`error_page 404 /404.html`). With `--clean`, a client that does not send the exit's name gets the same
    decoy with a self-made certificate, and port 80 serves it too ([clean-exit.md](clean-exit.md)).
  (`TestServerLooksLikeAWebsite`, `TestGeneratedSiteProbes`, `internal/decoy` tests)
- **ALPN `http/1.1` in the ClientHello**, as a browser sends for a websocket. net/http silently drops
  it for upgrade requests, so the websocket carrier does its own TLS dial. (`TestDialLooksLikeOrdinaryHTTPSClient`)
- **HTTP/2 as Chrome speaks it** on the http and chunk carriers (Chrome profiles, `http2 = "auto"`): hstun's own
  small HTTP/2 client (`internal/carrier/h2`, on x/net's framer and HPACK) opens a connection as Chrome 158 does:
  SETTINGS `HEADER_TABLE_SIZE=65536, ENABLE_PUSH=0, INITIAL_WINDOW_SIZE=6291456, MAX_HEADER_LIST_SIZE=262144` in that
  order, a connection WINDOW_UPDATE of 15663105, HEADERS with the priority flag (exclusive, stream 0, weight 220) and
  `priority: u=1, i`, pseudo-headers `:method :authority :scheme :path`, the regular headers in Chrome's order (with
  `referer` and Chrome's `accept-encoding`), HPACK with `:path` never indexed. A golden test compares all of it with a
  capture of Chrome (`profiles/chrome158/h2.hex`, `scripts/capture-chrome-h2.sh`). Only visible to whoever ends TLS
  (a CDN, nginx); on the wire it shows as the `h2` ALPN and the record sizes of HTTP/2. The exit's own TLS listener
  offers `h2` and `http/1.1`; the decoy and every refused request answer the same over both
  (`TestDecoyIsTheSameOverHTTP2`). Not copied: Chrome's response-side behaviour (how it reads, when it sends
  WINDOW_UPDATE on large downloads), the HTTP/2 PING Chrome sends after idle, and the connection reuse pattern of a page
  load (the chunk carrier still opens connections more often than a browser).
- **TLS session resumption** across the client's connections, like any HTTPS client (same test).
- **A browser-style `User-Agent`** instead of `Go-http-client/1.1` (`user_agent` to change it; the default carries the current Chrome major and is bumped at each release).
- **TLS 1.3 everywhere it is available**, certificate hidden inside the handshake, then only TLS
  application-data records on the wire (checked with packet captures, see the audit report).
- **Warning at startup** while `ws_path`/`http_path` are still the public defaults.

- **Record sizes and timing.** `padding` adds random filler to small records (negotiated, so older peers are unaffected; the
  filler is authenticated and written in the same carrier message as a real record, so on the wire it only changes sizes);
  keepalives come at a varied interval with a random-size filler, not a fixed-size beat every 25 s.
- **First-packet filters.** `tls_fragment` sends the ClientHello as several TCP segments or TLS records (off by default).
- **Connection lifetimes.** `session_age` replaces carrier sessions on a random timer, gracefully, so no connection lives for days.
- **Metadata of the http carrier** travels in cookies named from the secret path, not in `X-Hs-*` headers, and its error
  answers are HTML pages in the decoy's style, not plain-text words. A test checks both.
- **Browser-like headers** on the http requests follow the chosen profile (User-Agent, Accept-Language,
  Sec-CH-UA and Sec-Fetch-* for Chrome profiles). Over HTTP/1.1 (`http2 = "off"`, a server without h2) Go's HTTP client
  sends headers in alphabetical order, which a browser does not; that is only visible after TLS ends (a CDN). Over HTTP/2
  the order is Chrome's (above).
- **The WebSocket upgrade is Chrome's**, for the Chrome profiles: the 13 header lines Chrome 158 sends, in its order, written by hstun
  itself on the TLS connection (`internal/carrier/ws/upgrade.go`, golden test against `profiles/chrome158/ws-upgrade.txt`). It offers
  `permessage-deflate` as Chrome does, but compression is never used: hstun servers decline it, and a server that accepted it makes
  the dial fail (compressing attacker-influenced data next to secrets leaks lengths, CRIME-style; and ciphertext does not compress).
  `Origin` is the host name without the port, which a server that checks Origin against an nginx-forwarded Host accepts.
- **Stream padding** (`vpad1`): the first 8 writes of every tunnelled stream leave as records of drawn sizes, so an inner TLS
  handshake does not show its ClientHello/ServerHello/Finished pattern in the outer record sizes (see config-reference, `padding`).
- **Fewer chunk handshakes** (`chunk_reuse`): a chunk connection carries requests up to a byte budget below the path's cut instead of
  one each, about a quarter of the handshakes per second in the loopback measurement. The same budget applies whether the
  connection is HTTP/2 or HTTP/1.1.
- **Failover by soak.** `carrier = "auto"` counts a carrier as working only after its session stayed up for 20 seconds, so a path
  that lets a few packets through and then drops the flow is left, not kept.

What you should do when deploying: use a real domain with a CA-issued certificate (Let's Encrypt)
instead of a self-signed one, keep the generated site in `decoy_dir` (or your own real content), use your own `ws_path`/`http_path`,
and use a normal HTTPS port (443 or a port that site would plausibly use). The best case is a clean exit: a fresh IP
with nothing but this website on 443 ([clean-exit.md](clean-exit.md)). A self-signed
certificate is visible to anyone who connects and does not hold the pin.

What is **not** done, on purpose or for lack of a way to do it cleanly:

- With `tls_fingerprint = "go"` the ClientHello is Go's own, so a JA3/JA4 fingerprint identifies "a Go program".
  The default is a browser profile instead (see below). Only the ClientHello is a browser's: after it the
  handshake and the sealed stream are hstun's, and the server side is Go's `crypto/tls` (or nginx).
- Shaping is light. Padding covers small records, the start of a session (`strong`) and the first 8 writes of each stream
  (`vpad1`), not bulk transfers; the inner traffic's timing and volume (many parallel streams, request/response rhythm) still show
  through, and a handshake split over more than 8 writes or one that is padded past its 4 KB budget keeps part of its shape. A
  sophisticated classifier could still separate this from web browsing by volume and timing. What would help further is listed in
  [stealth-plan.md](stealth-plan.md) (ECH, pinning).
- The SNI is sent in clear (TLS 1.3 without ECH); choose a hostname you control.


## Security model

Threat model: an attacker who can reach the listener from the internet, or who
sits on the path including a TLS-terminating CDN, without the shared secret.

- **Handshake (protocol v3, 0.10):** the secret never crosses the wire. The client's first message is authenticated: a MAC
  under the key over the whole hello (version, key id, flags, timestamp, nonce, ephemeral X25519 share, the sealed name or
  token). The exit answers with a challenge **only** to a hello whose MAC verifies, so someone without the key cannot
  tell a hstun exit from any web server: every other hello (wrong key with the right key id, unknown key id, replay,
  timestamp outside the window, garbage, a v2 hello when `min_protocol = 3`) gets what a missing path gets (the decoy 404 on
  http; on ws the same random pause and close as for any bad hello). The 1-byte key-id oracle of v2 (audit F1-04) is gone.
  The session key is HKDF over the key **and** an ephemeral X25519 secret, salted with the transcript hash
  ([Forward secrecy](#forward-secrecy)); both sides confirm it with MACs, mutual and reflection-proof. The exact messages,
  labels and KDF inputs are in [protocol-v3.md](protocol-v3.md). Protocol v2 (0.9.x and older, HMAC challenge/response, no
  clock, no forward secrecy) is still accepted by default; `min_protocol = 3` on the exit refuses it.
- **Replay and clocks:** a v3 hello carries the client's time. The exit accepts +-120 s (`hello_window`, 10 s to 1 h) and keeps the
  nonce of every verified hello for twice the window, so a captured hello cannot get a second challenge (nonces are stored only
  for hellos that verified, so a prober cannot fill the cache; the cache is 262144 entries and is lost on restart, so a hello
  recorded just before a restart can get one more challenge in the window, which it cannot complete without the key). A wrong
  device clock is the usual cause of a refused hello. The exit logs `clock_skew: the client's clock (name) is 3h0m0s ahead of
  this exit's` (only for a hello that proved the key, so it is no oracle) and the client corrects itself: it reads the `Date` header
  of the answer it got, shifts its hello timestamps by the difference (more than 20 s) and retries v3, with a log line telling the user
  to fix the clock. Without a `Date` header it falls back to v2 for that dial and warns.
- **Downgrade:** a client tries v3 first and, if the exit answers like a missing path (a 0.9.x exit does), retries once with v2 and
  remembers for the process that this exit is old. Anyone who can answer the hello (a TLS-terminating CDN, a middlebox) can force
  that fallback, so v2 is only as strong as before. `min_protocol = 3` on the client (`hstun-ctl install --min-protocol 3`) never
  falls back; on the exit it refuses v2 hellos. Set both once every peer is 0.10 or later. `hstun-ctl status` and the logs show
  `proto=2|3` for each session.
- **Per-user keys:** a user's key is HMAC-SHA256(master, label | token); the 16-byte token (marker, version, random user id, expiry, speed
  limit) travels in the hello's name field, which the MAC covers, so a changed token derives another key and fails. The exit stores no
  user table; it checks expiry and a revocation list it re-reads on change, and closes sessions of revoked or expired users within about
  five seconds. The list fails closed: while a configured `users_revoked_file` is missing or unreadable every user key is refused
  (at start too), and a list that does not parse keeps the last good one (test `TestRevocationListFailsClosed`). The master
  key never leaves the exit; a leaked user code exposes only that user (revoke it). With v3 it no longer exposes the sessions
  a TLS terminator recorded before ([Forward secrecy](#forward-secrecy)).
  **Hiding the token from a terminator needs one more shared value.** The exit can only find a user's key from the token, so the token
  cannot be encrypted under a key that only the user has. v3 therefore seals it under a per-master *hello key*
  (`HKDF(master)`, the `hello_key=` line `hstun-ctl user add` now puts in a pair code, `hello_key` in the client config). A client
  without it (a code made before 0.10) sends the token in clear inside the authenticated hello, as v2 did: a terminator sees the
  user id, expiry and speed limit and can link that user's sessions. The hello key is the same for every user of a master, so it
  hides tokens from someone who has no code (a CDN) but not from another user who is also on the path; it opens nothing else.
- **Sealed stream (protocol v2):** after the handshake all traffic is wrapped in
  AES-256-GCM frames. Keys are HKDF-derived from the handshake session key, one
  per direction; the nonce is a strict per-direction counter. A middlebox cannot
  read, modify, replay, reorder or reflect frames; truncation only kills the
  session. `TestMiddleboxCannotReadPayload` runs all four mode/carrier pairs
  through a TLS-terminating tap and checks the payload never appears in it.
- **http carrier, below the seal (0.9.1):** the request metadata is tagged with the session key. A 0.9.1 client and exit
  agree on `capReq2` on `/a` (the exit's answer carries the granted capabilities under a MAC); then every request carries a
  counter, the tag covers it together with seq, ack and the `mx` budget, and the exit refuses a counter it has seen (409), so
  a terminator can no longer replay a `/d` poll to take the next downstream chunks or rewrite `mx` (audit F1-05,
  `TestAuditDownPollReplay`). With a peer before 0.9.1, or when a terminator strips the request on `/a`, the session uses the
  old tags (replayable polls, `mx` not covered): a downgrade to the 0.9.0 behaviour, which costs at most a stall. The answers
  (`/u` acks, `/d` frames) are still not authenticated at this layer: the seal above rejects any change to the data, but a
  terminator can answer requests itself and stall the session, which it can always do by dropping them. The client keeps
  at most 4096 chunks or 4.5 MB out of order and ends a session that keeps getting frames outside that (audit F1-01,
  `TestAuditClientRecvBufBounded`); the HTTP/2 client refuses DATA past the windows it advertised (6 MB per stream, 15 MB per
  connection; `TestReceiveWindowsEnforced`).
- **TLS:** verification is never off (`system`, `ca_file`, or an SPKI pin);
  TLS 1.2+. Add `allow_from` (and ufw) so only the expected peers can connect: in direct mode the installer's
  `--allow-from` also opens the port in ufw only to those sources (`ufw allow from CIDR to any port P proto tcp`,
  since 0.9.1; before, ufw opened it to everyone and only hstun's own check refused the rest).
- **Pre-auth resource limits:** per-IP connection cap (Cloudflare peers exempt,
  `CF-Connecting-IP` trusted only from the Cloudflare ranges), global cap that
  closes instead of queueing, 10 s handshake deadline, 256-byte handshake
  messages, 8 KB headers, request-body caps, per-IP failed-handshake limit
  (IPv6 counted per /64, an attacker cannot reset his own counter). Pending http-carrier handshakes (a hello waiting for
  its `/a`): 8 per IPv4 address or IPv6 /64, 32 per IPv6 /48, 256 in all, and a full table drops the oldest entry of the
  source holding the most, so many sources together cannot lock a new one out (audit F1-02, F2-02; `TestAuditPendingCapIPv6`).
  Since 0.9.1 the TLS handshake and the first
  request's headers share one 10 s window (before: 10 s each), one source (IPv4 address or IPv6 /64, trusted proxies
  exempt) may have at most 32 connections in that state, and when `max_conns` is full the oldest of them that is at
  least 1 s old is closed to make room, so slow TLS or slow headers from a few sources no longer hold every slot
  (`/stats`: `preauth_conns`, `preauth_refused`, `preauth_evicted`; test `internal/server/preauth_test.go`). The
  installer's nginx front keys `limit_conn` by IPv6 /64 (an IPv4 address as before) and has 4096 worker connections;
  its ufw rule caps 64 connections per IPv4 address and, when ufw manages IPv6, per IPv6 /64 (`before6.rules`), and
  warns when it does not. Connections that finished a request and sit idle (keep-alive, up to 120 s) are still only
  bounded by the per-source caps.
- **Exit:** forwards are matched by name to fixed local targets; the SOCKS exit is
  off by default, refuses loopback/private/CGNAT/link-local/own addresses
  (including IPv4 hidden in `::ffff:`, NAT64 and 6to4; since 0.9.1 also the other IANA special-purpose ranges: local-use
  NAT64, `::/96`, IPv4-translated, Teredo, benchmarking, documentation, discard, site-local), resolves once and dials
  the IP, and can be limited to `allow_ports`. Streams per session are capped on
  both ends.
- **Exit memory and sockets (0.9.1):** yamux lets the peer push a whole window (up to 2 MiB) per stream, which sits in
  the exit's memory while the target does not read. The bytes held for unread streams are counted per key or user, across
  all its sessions (`max_buffered_mb_per_key`, default 64), and in total (`max_buffered_mb`, default 160): a frame over the
  key's share is dropped and its stream reset (the key only hurts itself); over the total, the stream holding the most,
  whoever it belongs to, is reset. Concurrent streams are capped per key across its sessions (`max_streams_per_key`, default
  1024) and in total (`max_streams`, default 4096, lowered to half the file descriptor limit when that is smaller), so one
  key cannot get the exit killed by the unit's `MemoryMax=512M` or take its `LimitNOFILE=8192`. A write to a target that
  makes no progress for 2 minutes ends the stream (before: the 10 minute idle timeout). Test:
  `internal/exit/budget_test.go` (the auditor's heap-per-stream measurement: 64 streams to a target that never reads grew
  the heap by 131 MiB before, about 72 MiB now with the 64 MiB per-key budget).
- **UDP through the exit (0.7.0):** only through the SOCKS exit and only when the exit announced it (`[socks_exit] udp`,
  default `dns`: port 53 only; `on`: any port allowed by `allow_ports`). The same address policy as TCP (`deny_private`)
  applies to every datagram's destination, after resolving a name, and multicast, broadcast (255.255.255.255 and the
  host's own directed broadcasts) and unspecified addresses are always refused, so one datagram reaches one host. Each
  association has one UDP socket on the exit; replies are accepted only from destinations it sent to, so the socket is
  not an open port for the world. Per key or user: associations open at once (`max_udp_assocs_per_key`, default 128),
  datagrams sent per second (`max_udp_pps_per_key`, default 2000), at most 256 destinations per association, bandwidth
  in `max_mbit_per_key`. Frames are length-prefixed (u16) and parsed with caps (fuzz test `FuzzUDPFrame`); queues are
  bounded (64 datagrams / 64 KB per direction, the oldest is dropped), so a slow reader cannot grow memory or block the mux.
  On the entry, the SOCKS5 UDP relay accepts datagrams only from the control connection's IP and the port the client named;
  a client that named port 0 gets the first sender, and a second sender of that IP ends the association (on loopback every
  local program has the IP). It drops fragments and closes with the control connection.
- **Decoy regenerate (0.9.1):** `hstun-ctl decoy regenerate` and `hstun decoy -replace` only move or delete
  directories hstun generated (marker file `.hstun-decoy`, under `/var/www/hstun-*` for hstun-ctl); others need `--force`
  with a confirm, a `.prev` without the marker is moved aside instead of deleted, system directories are always refused.
  The nginx front no longer serves dot files (`location ~ /\.`), like the Go decoy (test `TestReplaceRefusesForeignDirs`,
  `scripts/test-adopt.sh` 3b).
- **Updates (0.9.1):** downloads are checked against `SHA256SUMS`, against the build provenance with `gh attestation verify`
  when `gh` is available, and against an ssh signature of `SHA256SUMS` once a release key is pinned in `install.sh`
  ([operations](operations.md#how-a-download-is-verified)); the Go toolchain of `HSTUN_BUILD=1` against its pinned and published
  sha256. Source builds are not verified, and a build of `main` says so. Until the signing key exists, a host without `gh`
  trusts whoever can publish a release on the GitHub repository.
- **Local services:** SOCKS5 and `/stats` only bind loopback unless explicitly overridden. `[socks]` `username`/`password`
  make the SOCKS5 require RFC 1929 authentication. Key files must be 0600; keys are never printed or logged, and carrier
  dial errors have the URL's path (the secret `ws_path`/`http_path`) replaced by `/…` before they reach a log.
- **Device apps (PTunnel):**
  - Proxy mode: a random port at every connect (unless the profile fixes one) and SOCKS5 username/password made per session
    (shown in the app); without them any app on the phone, or any program of any user on the PC, can use the tunnel and learn
    the exit's address through it. The desktop's HTTP proxy (for the Windows system proxy, which cannot hand browsers
    credentials) has no authentication: it is on 127.0.0.1 and a per-session port only, so a local program that scans the
    ports can still use it. "Use as the Windows system proxy" also turns WPAD auto-detect off while connected.
  - Android VPN mode: a restart or profile switch establishes the new interface before the old one closes (no clear-text
    gap); a failed start keeps the interface up with nothing behind it, so traffic is dropped, not sent in clear, until the
    user connects again or disconnects. For full protection turn on Android's "Always-on VPN" and "Block connections without
    VPN" for PTunnel (Settings › Network › VPN). "Only the chosen apps" with no installed app refuses to connect. The Quick
    Settings tile needs the phone unlocked.
  - Windows VPN mode: Windows Filtering Platform filters (dynamic session: gone when the app stops or crashes) block DNS
    (UDP/TCP 53, DoT 853) on every interface except the Wintun adapter, loopback and PTunnel's own sockets; if they cannot
    be set, the VPN mode does not start. DNS over HTTPS (443) of programs that bring their own resolver is not blocked,
    it goes through the tunnel like other traffic. The packaged app loads its DLLs only from its install directory.
  - Not done yet: filtering private/loopback answers from the exit's DNS (rebinding by a hostile exit), checking the
    owner (Windows user) of connections to the local HTTP proxy, and the Android network callback following only the
    default network.
- **Not a goal:** hiding that tunnelling happens, or defeating traffic analysis.
  One shared key per peer pair: use a different key (several `secret_files`)
  per exit host so one compromised host does not share a key with the others.
- **Service account:** create it with an explicit, unused uid, for example
  `groupadd -r -g 61999 hstunsvc && useradd -r -u 61999 -g 61999 -M -s /usr/sbin/nologin hstunsvc`
  (and set `User=`/`Group=` in the unit). A plain `useradd -r` hands out uid 999, which
  Docker images (Postgres, among others) also use inside containers, so the tunnel would
  share an identity with them on the host. Check `getent passwd <uid>` and running
  container uids first.
- The systemd units drop all capabilities and sandbox the service; a listener
  on a port below 1024 needs `AmbientCapabilities=CAP_NET_BIND_SERVICE`.


## Forward secrecy

Since 0.10 (protocol v3) the session key does not depend on the key alone. Each side makes an ephemeral X25519 key pair for the
handshake (`crypto/ecdh`), sends the public half inside a MAC-covered message, and the session key is
`HKDF(salt = transcript hash, ikm = X25519 shared secret | key)`. The ephemeral private keys exist only during the handshake: each
side drops its reference as soon as the shared secret is computed (Go cannot overwrite the key object, so "never leave memory" means
they are never written, logged or kept; the shared secret and the HKDF input are zeroed). A key, user code or master that leaks
later therefore does not decrypt sessions that a TLS terminator recorded earlier (`TestForwardSecrecy` records a session, leaks
the key, and tries every derivation that needs no private key: with a v2 handshake it opens the session, with v3 it does not).

- **Not covered:** the name block of a hello (client name, or the token without a hello key) is sealed under a key from the long-term key,
  so a later leak reveals those, and a leak of the key lets an active attacker impersonate from then on. A session between 0.10
  peers still depends on the key for authentication, as any PSK protocol does. Sessions made with a v2 handshake (an old
  peer, or after a fallback) have the old property: a leaked key opens what a terminator recorded.
- **Mitigation for v2 peers:** a key per exit host and per person (`hstun-ctl user add`), short user expiry, revoke a lost device
  (`hstun-ctl user revoke`), rotate keys, and do not put a CDN you do not trust in front of the exit. Rotation does not protect
  traffic already recorded under the old key.
- A passive observer of the outer TLS was never affected (TLS has ECDHE).


## Robustness properties (each has a test)

- Every read, write and handshake has a deadline; no goroutine waits without a timer.
- Every length is capped before allocation (`proto`, `seal`, request bodies, headers).
- TCP keepalive and `TCP_USER_TIMEOUT` on every socket; the mux declares a silent
  session dead after 80 s; pings every 25 s.
- Wedge test: 500 half-dead connections held; a legitimate client keeps p99 < 1 s
  and goroutines return to baseline.
- Idle tunnels stay idle.
- Per-key limits on bandwidth and on the rate of new streams (`max_mbit_per_key`, `max_new_streams_per_sec_per_key`),
  on concurrent streams and on the bytes buffered for targets that do not read (`max_streams_per_key`,
  `max_buffered_mb_per_key`, both on by default) bound what one key can take from an exit, and a stopping process drains
  instead of cutting every stream.


## Known limits

- What each party learns with v3 and a 0.10 client and exit (the table is in [protocol-v3.md](protocol-v3.md#what-each-party-learns)):
  an observer of the outer TLS sees only TLS, as before; a TLS terminator sees the magic `HST1`, the version, carrier id, key id,
  a timestamp and public keys in the hello (not the name, and not the user token if the client has a hello key), then sealed traffic it cannot read or
  later decrypt; a prober without the key gets the decoy answer to everything. The magic and the 1-byte key id are still in clear
  inside TLS. The exit's answer to a verified hello is a 96-byte challenge, which a terminator can tell from a 32-byte v2 one.
- The v3 replay cache is in memory (see Replay and clocks), and an exit that keeps accepting v2 (`min_protocol` 2, the default)
  keeps the v2 key-id oracle for anyone who knows `http_path`.
- A cut transfer is passed on as a cut: if one side resets (RST), vanishes or the tunnel session dies, the other
  side gets a connection reset and not a clean end. This needs a patch to yamux that adds `Stream.Reset`
  (see `third_party/yamux/PATCHES.md`). One case is still not signalled: an idle timeout ends the stream with a normal close.
- Cloudflare peers are exempt from `max_conns_per_ip`; the global `max_conns` still applies.
- The buffer budget counts the exit's own memory. The kernel's socket buffers of target connections (up to `tcp_wmem`'s
  maximum per socket, charged to the unit's memory cgroup) are bounded by the stream caps, `TCP_USER_TIMEOUT` (30 s for
  unacknowledged data) and the 2 minute write stall, not by the budget.
- See "Looking like ordinary HTTPS" for what traffic analysis can still tell.
- UDP inside the tunnel: an observer of the carrier sees only TLS records, as for TCP; the datagrams (and their
  addresses) are inside the sealed stream. What changes is the rhythm: DNS adds small, short request/response bursts, and a
  call would be a steady stream of small records (about 50 per second each way), which padding `light` does not hide.
  Coalescing and record-size buckets for that are phase 3 of [udp-plan.md](udp-plan.md), not built yet. Through a TCP
  tunnel UDP also inherits TCP's head-of-line delay on loss.

