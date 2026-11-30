# Plan: match hstun to real HTTPS as far as it goes

Written 2026-11-14 after the third wire comparison (Chrome against hstun 0.5.0 and NipoVPN). It lists what still tells hstun apart from a browser talking to an
ordinary website, in the order we intend to close it, with an exit criterion per phase. The companion plan for the techniques themselves is
[stealth-plan.md](stealth-plan.md); this one is about **parity with one reference: Chrome on Linux desktop** (it matches the VPS operating system and the
User-Agent we send, and it is the browser we can capture on a laptop).

## Where we are (measured 2026-11-14 on live paths)

Closed: the JA4 cipher hash is identical to Chrome's, GREASE, shuffled extension order, GREASE ECH of the same four sizes, the X25519MLKEM768 key share, a real SNI and a
CA certificate on the ws path, nginx answers for strangers, irregular idle records instead of fixed keepalives.

Open:

| Gap | Why it matters |
|---|---|
| ~~The hello copies Chrome 133 while Chrome is now 157: no ALPS, no `0xCA34`, a signature-algorithm list without Chrome's GREASE value and its three new entries~~ (closed 2026-11-29 for the ws carrier: Phase 1) | JA4_a reads `1515h1` against Chrome's `1517h2`, JA4_c is constant where Chrome's varies |
| ~~ALPN is `http/1.1` only~~ (closed 2026-11-29 for the http and chunk carriers: Phase 2, `http2 = auto`) | a browser fetch offers `h2, http/1.1` |
| The chunk carrier makes 13-31 short TLS connections per second | a browser reuses a few connections |
| The decoy is a tiny page | a real site has assets, `robots.txt`, `favicon.ico` |
| Port and IP of the exit are not a clean 443 website | operational |
| TLS-in-TLS record pattern of carried HTTPS | visible to a size classifier |
| HTTP/2 behaviour of the front is only checked with curl | ~~no reference trace of a browser yet~~ Chrome's client side is captured (2026-11-29); the front's answers are not compared yet |

## Phase 0: ground truth and a repeatable benchmark (about 1 day, no product code)

- `scripts/capture-chrome-hello.sh`: current Chrome (headless, own TLS listener) writes N ClientHellos to a file.
- A hello-diff tool and a golden test: parse Chrome's and hstun's hellos and print a row-by-row diff (extensions, signature algorithms, groups, ECH sizes, ALPN, JA4 a/b/c,
  size histogram). The test fails when hstun drifts from the stored Chrome sample.
- Measure instead of remembering: (a) the ALPN Chrome offers on a WebSocket connection and on a plain fetch to the same host; (b) the size of Chrome's resumed hello;
  (c) Chrome's HTTP/2 SETTINGS, WINDOW_UPDATE and pseudo-header order; (d) what extension `0xCA34` is (read from the capture and the Chromium sources);
  (e) a reference trace of Chrome browsing a small static site and a single-page app (record sizes, inter-arrival times, connection count) for the shape metrics.
- Turn the capture parser into `scripts/wire-compare.py` so every phase can regenerate the comparison table.

Status (2026-11-29): the hello part is done. `scripts/capture-chrome-hello.sh` captures 24 hellos per connection type from the local Chrome
(headless, throwaway profile, a loopback capture server, every other name unresolvable); the samples are in `internal/carrier/profiles/chrome158/`.
`go run ./cmd/hellotool diff REF.hex [OTHER.hex]` prints the structural table (parser and JA4 in `internal/tlshello`; it replaces the planned
`wire-compare.py` for hellos), `go run ./cmd/hellotool hstun -fp chrome` dumps hstun's own hellos. (c) is done too:
`scripts/capture-chrome-h2.sh` records what Chrome sends on HTTP/2 connections to a loopback h2-only server
(`hellotool h2serve`) into `profiles/chrome158/h2.hex`; `go run ./cmd/hellotool h2show FILE` prints it. Not done yet: (e) the
browsing trace.

### Measured: Chrome 158.0.8127.88, Linux x86_64, 2026-11-29

| | fetch | WebSocket | fetch, resumed | WebSocket, resumed |
|---|---|---|---|---|
| JA4 | `t13d1517h2_8daaf6152771_cb7bf5808d99` | `t13d1516h1_8daaf6152771_5b37b36a67c0` | `t13d1518h2_8daaf6152771_e2d80978ab2e` | `t13d1517h1_8daaf6152771_c4a234726a38` |
| ALPN | `h2, http/1.1` | `http/1.1` | `h2, http/1.1` | `http/1.1` |
| ALPS (17613) | `h2` | absent | `h2` | absent |
| pre_shared_key | absent | absent | last, 1 identity, 32-byte binder | same |
| record size (SNI of 7-8 bytes) | 1915-2012 | 1903-2000 | 2067-2163 | 2055-2152 |

JA4_c is computed with the GREASE signature algorithm dropped; kept, it changes with almost every connection (13 values in 24 hellos).

- (a) **ALPN**: a WebSocket on a new connection offers `http/1.1` only and no ALPS; a fetch offers `h2, http/1.1` and ALPS for `h2`. That
  is the only difference between the two types: cipher suites, groups, key shares, signature algorithms, ECH, compress_certificate and all
  other extension payloads are identical.
- (b) **Resumed hello**: about 150 bytes larger with the 105-byte ticket of Go's TLS server (the identity is the server's ticket, so the size
  depends on the server); `pre_shared_key` is last and the second GREASE extension moves to just before it. No `early_data`.
- (d) **`0xCA34` is `trust_anchors`**, TLS Trust Anchor IDs (draft-ietf-tls-trust-anchor-ids). The payload has the draft's shape: a 2-byte
  length (184) and 28 length-prefixed relative OIDs under three enterprise numbers, among them 44947 (ISRG, Let's Encrypt) and 11129
  (Google Trust Services); identical in all 96 hellos and on every connection type. Sure about the meaning (the structure matches the draft
  exactly and it is the codepoint BoringSSL uses for it); the list of anchors will change with Chrome's root store.
- Signature algorithms: a GREASE value first (drawn independently of the other GREASE values), then `0904, 0905, 0906` (ML-DSA-44/65/87),
  then the eight classic ones. Groups `GREASE, 11ec, 001d, 0017, 0018`, key shares `GREASE (1 byte), X25519MLKEM768 (1216), X25519 (32)`.
- GREASE ECH: HKDF-SHA256 / AES-128-GCM, 32-byte encapsulated key, payload 144, 176, 208 or 240 bytes (the four record sizes 32 bytes apart).
  No padding extension (the hello is far over 512 bytes). Extension order is a new permutation on every connection, GREASE first and last.
- Headers (from the same capture): Sec-CH-UA is `"Chromium";v="158", "Not.A/Brand";v="24", "Google Chrome";v="158"` on fetches. The
  WebSocket upgrade carries **no** `Sec-CH-UA*`, `Sec-Fetch-*` or `Accept` header, but `Origin`, `Cache-Control: no-cache`,
  `Pragma: no-cache`, `Accept-Encoding: gzip, deflate, br, zstd` and `Sec-WebSocket-Extensions: permessage-deflate; client_max_window_bits`.
  Status (2026-11-29): the raw request is in `profiles/chrome158/ws-upgrade.txt` (`scripts/capture-chrome-hello.sh -u`), and the ws
  carrier sends exactly that set in Chrome's order for the Chrome profiles (`TestUpgradeMatchesCapturedChrome`); compression offered,
  never negotiated.
- (c) **HTTP/2** (`profiles/chrome158/h2.hex`: 26 connections; a navigation, then fetch POST with a 1000-byte body, fetch GET and
  fetch POST without a body, each as the first request of a new connection, and fetch/XHR requests on one kept connection):
  - Preface: the client preface, then `SETTINGS HEADER_TABLE_SIZE=65536, ENABLE_PUSH=0, INITIAL_WINDOW_SIZE=6291456,
    MAX_HEADER_LIST_SIZE=262144` (ids 1, 2, 4, 6 in that order; no MAX_CONCURRENT_STREAMS, no MAX_FRAME_SIZE, no
    ENABLE_CONNECT_PROTOCOL / NO_RFC7540_PRIORITIES), then `WINDOW_UPDATE` on stream 0 with increment 15663105 (a 15 MB
    connection window). No PRIORITY frames, no PRIORITY_UPDATE. Identical on all 26 connections.
  - HEADERS always carry the RFC 7540 priority flag: exclusive, dependency 0, weight 256 for the navigation (`priority: u=0, i`)
    and 220 for fetch and XHR (`priority: u=1, i`); a subresource opened while another stream is open (the favicon) depends on that
    stream. Streams 1, 3, 5, ... on a connection. A body goes in one DATA frame with END_STREAM after HEADERS; a POST without a
    body has `content-length: 0` and END_STREAM on HEADERS.
  - Pseudo-headers `:method, :authority, :scheme, :path`. Regular header order of a fetch POST: `content-length,
    sec-ch-ua-platform, user-agent, sec-ch-ua, content-type, sec-ch-ua-mobile, accept, origin, sec-fetch-site, sec-fetch-mode,
    sec-fetch-dest, referer, accept-encoding, accept-language, cookie, priority`; a GET leaves out `content-length`,
    `content-type` and `origin`; XHR is the same as fetch. `cache: "no-store"` adds `pragma, cache-control: no-cache` after
    `content-length`. All cookies in one `cookie` field. `accept-encoding: gzip, deflate, br, zstd`, `referer` the page URL.
  - HPACK: every field is indexed when the pair is in a table, otherwise a literal with incremental indexing, except `:path`,
    which is a literal without indexing; Huffman coding when it is shorter. No dynamic table size update.
- Limits of the measurement: headless Chrome with a fresh profile has no field-trial seed, so a desktop Chrome in an experiment group can
  differ; the certificate was accepted by SPKI hash (`--ignore-certificate-errors-spki-list`), which leaves the hello untouched.

## Phase 1: ClientHello parity (1-2 days; highest value, lowest risk)

- Build the profile from a captured real hello instead of the library's Chrome 133 preset: uTLS `Fingerprinter.RawClientHello` turns the capture into a hello spec; unknown
  extensions become generic ones; GREASE and shuffling stay with the library. Store it as data with a refresh script. `chrome` becomes the latest capture, `chrome133` stays as
  the fallback name, the other profiles stay on the library presets until captured.
- Signature algorithms with the GREASE value and `0904-0906`, the `0xCA34` extension if confirmed, ALPS and ALPN exactly as Chrome does for the connection type found in Phase 0.
- Keep the User-Agent and `Sec-CH-UA` strings tied to the same Chrome major version; a test pins the pair.
- Exit criteria: the hello-diff shows no structural difference against the stored sample; JA4_a equals Chrome's for the same connection type; `hstun-ctl test --matrix` is still
  green on every real path (a bigger hello once broke a path).

Status (2026-11-29): built, not yet tried on real paths. `chrome` is now Chrome 158's WebSocket hello, made by the uTLS fingerprinter from
`profiles/chrome158/spec.hex`, with a fresh GREASE signature algorithm, fresh GREASE ECH and a new extension order per connection, the
`trust_anchors` extension as captured, and `pre_shared_key` last once a ticket is cached. JA4 before `t13d1515h1_8daaf6152771_0a20fe35d3a5`
(Chrome 133 preset), after `t13d1516h1_8daaf6152771_5b37b36a67c0`, equal to Chrome's WebSocket hello; the resumed hello equals Chrome's resumed
WebSocket hello. `chrome133` keeps the old hello. User-Agent and Sec-CH-UA say 158 (the brand list is computed by Chrome's own rule; a test pins
the captured value). Golden tests: `TestChromeHelloMatchesCapturedChrome`, `TestChromeResumedHelloMatchesCapturedChrome`,
`TestChromeHelloDiffersFromAFetchOnlyInALPN`, `TestChromeSamplesAreWhatTheProfileClaims`; `TestProfilesHandshakeWithOpenSSL` runs every
profile and fragment mode against `openssl s_server` (what nginx uses).

What still differs, on purpose: the http and chunk carriers are fetches, and Chrome's fetch hello offers `h2` with ALPS (`t13d1517h2`).
hstun sends the WebSocket hello there too, because an `h2` offer lets nginx or Cloudflare choose HTTP/2, which the carriers do not speak.
That is a real Chrome hello, but for a connection that then makes POSTs; closing it needs Phase 2 (an HTTP/2 client). The hello is about 200
bytes larger than before (1.9-2.0 KB, 2.05-2.15 KB resumed): run `hstun-ctl test --matrix` (it now has a `chrome133` row to compare) on every
path before relying on it.

## Phase 2: HTTP layer (3-4 days)

Status (2026-11-29): HTTP/2 built for the http and chunk carriers (`http2 = auto`, the default; `off` returns to the old
behaviour), not yet tried on real paths. The Chrome profiles send Chrome's fetch hello there (built from `fetch-spec.hex`, JA4
`t13d1517h2_8daaf6152771_cb7bf5808d99`, equal to Chrome's fetch hello, resumed one too). If the server picks `h2`, a small
dedicated client (`internal/carrier/h2`, on x/net's framer and HPACK; x/net's Transport cannot set SETTINGS order, pseudo-header
order or HPACK choices) speaks HTTP/2 with everything in (c) above; `TestPrefaceAndHeadersMatchCapturedChrome` compares it with
the sample. If the server picks `http/1.1` (exits up to 0.8.1, which offer only that), the same connection goes to the HTTP/1.1
transport. The exit's TLS listener now offers `h2, http/1.1`; nginx and Cloudflare end HTTP/2 themselves. Chunk uses the same per-connection
byte budget as `chunk_reuse` (one request at a time per connection, HTTP/2 or HTTP/1.1). The ws carrier is
unchanged (Chrome's WebSocket uses http/1.1; no extended CONNECT). Open: the same-origin `Referer` and `accept-encoding` are sent
over HTTP/2 only; the decoy cookie continuity (Phase 3); response-side behaviour (WINDOW_UPDATE timing on large downloads, PING).
Risks to check on the live paths: one TCP connection for the whole http-carrier session instead of several (throughput on a lossy
path), Cloudflare's ALPS (hstun sends Chrome's SETTINGS as its ALPS value if a server negotiates it), and whether the Iran to
Cloudflare cut treats HTTP/2 connections differently.

- If Chrome's WebSocket connections use `http/1.1` (Phase 0 decides), the ws carrier is already right. The http and chunk carriers are plain fetches, which a browser sends over
  HTTP/2: ALPN `h2, http/1.1`, Chrome's SETTINGS and WINDOW_UPDATE, pseudo-header and header order, HPACK behaviour (T16 of the stealth plan). `golang.org/x/net/http2` is not vendored
  and the standard library's bundled HTTP/2 does not expose SETTINGS; the options are vendoring `x/net/http2` and adjusting its framer, or a maintained Chrome-matching client.
  Large; done only if Phase 0 shows that `http/1.1` is a tell on those paths.
- Headers of tunnel requests: same-origin `Referer`, `Sec-Fetch-Site: same-origin`, cookie continuity from the decoy page (Phase 3), `Accept-Encoding` as Chrome sends it.
- Exit side: the nginx front keeps `http2 on` on the public side; the loopback hop stays plain; `server`, `date` and `etag` stay nginx's own.

## Phase 3: browse before tunnelling (2 days)

Before the first tunnel connection, and now and then afterwards, the client fetches the decoy site like a browser: `GET /`, its CSS, script and favicon with a `Referer`, cookies
kept, same SNI (over h2 once Phase 2 exists). Tunnel connections then look like a visitor's later requests, not the first and only thing from that address. Configurable
(`cover = "off|light"`), off for chunk because of its cost; the URL list comes from the decoy directory, never from random strings.

## Phase 4: traffic shape (3 days)

- Vision-style padding of the first records of each tunnelled stream (T12): hides the inner TLS handshake pattern; measured with the TLS-in-TLS metric.
  Status (2026-11-29): built (`vpad1`, `internal/mux/shape.go`), loopback test `TestShaperHidesTLSHandshakeRecordSizes`; the metric on a real path is not run.
- Tune `padding = strong` against the Phase 0 browsing reference (size histogram, inter-arrival), reporting a distance score per setting, not by feel.
- Chunk: a larger per-connection budget wherever the path allows it (adaptive tuning exists, T11), fewer and longer connections; report handshakes per second before and after.
  Status (2026-11-29): `chunk_reuse` built, default on; loopback through a 20/48 KB cut: 44 handshakes/s off, 12 on. Not yet measured from Iran.
- Ceiling: a long-lived bidirectional tunnel never matches browsing statistically. This narrows the gap; REALITY-style direct mode (T17) is a separate experiment.

## Phase 5: server and deployment parity (operational, needs decisions)

- Exit on port 443, with its own domain, on a clean IP that serves a real site: several pages and assets, `robots.txt`, `favicon.ico`, consistent headers; T20 TLS hygiene
  (unknown SNI gets the default decoy, session tickets on, no distinct default server).
  **Status (built, not deployed):** `hstun decoy` generates a per-host site (8-12 pages, dated articles, CSS, SVG, favicon.ico,
  robots.txt, sitemap.xml); the installer writes it for new exits and `hstun-ctl decoy regenerate` refreshes it; the Go server
  serves it with nginx-like headers and its own 404 page for every refused request, and generates one in memory when there is
  no `decoy_dir`. `--clean` (nginx mode) adds the decoy default server with a self-made certificate, session tickets, HSTS and
  port 80; `doctor` checks port, other public listeners, CA certificate and DNS. Steps in [clean-exit.md](clean-exit.md).
  Open: deploy on a fresh VPS, measure JARM for nginx and direct mode.
- Direct mode (hstun's own TLS server answers): documented as weaker, since JARM and header order differ from nginx; nginx stays the recommended mode. Measure JARM for both.

## Phase 6: prove it

Run the arms B2-B6 of [stealth-plan.md](stealth-plan.md) on the real paths (and, if possible, a phone network and another ISP), regenerate the comparison with
`scripts/wire-compare.py`, publish the next edition, and record what worked as well as what changed. Keep the Chrome sample current (Chrome ships about monthly): the capture
script plus the golden test make drift visible.

## Out of scope (stated, not hidden)

The TCP/IP stack fingerprint (it comes from the VPS kernel), DNS side channels such as the HTTPS-record queries a browser sends, device diversity, a real classifier that we cannot
test, and the statistical difference between any tunnel and browsing.
