# F1: cryptography, handshake and session protocol (hstun v0.9.0)

Auditor scope: `internal/auth`, `internal/proto`, `internal/seal`, `internal/mux`, `internal/pair`,
`internal/carrier/httpmode`, `internal/carrier/ws`, `internal/carrier/{fingerprint,tlsconf,edges}.go`,
and the server/client glue (`internal/server/server.go`, `internal/client/client.go`) where they call into it.
Checkout: commit 1db4097, read-only, left unmodified.
Proof tests: `internal/carrier/httpmode/audit_f1_test.go` (scratch copy),
run with `go test -mod=vendor -run TestAudit -v ./internal/carrier/httpmode/`. All four pass, which means each
finding reproduces.

Summary: no authentication bypass, no nonce reuse, no key confusion, and no way for one key holder to
impersonate or decrypt another user. The real issues are in the HTTP carrier's unauthenticated transport
layer and its pre-auth limits, plus one design property (no forward secrecy) that the docs do not state.

| id | title | severity |
|----|-------|----------|
| F1-01 | Client keeps any number of downstream chunks a TLS terminator injects (unbounded memory) | medium |
| F1-02 | Pending-handshake per-source cap counts single IPv6 addresses: one /64 locks out the http/chunk carriers | medium |
| F1-03 | No forward secrecy: a recorded inner stream plus a later key leak decrypts past sessions | low |
| F1-04 | Anyone who knows `http_path` can confirm the tunnel in one request (410/400 instead of the 404 page); the 1-byte key id gives a second oracle | low |
| F1-05 | `/d` poll requests have no freshness and the tag leaves out `mx`: a TLS terminator can replay polls and steal or delay chunks | low |

---

## F1-01: Client keeps any number of downstream chunks a TLS terminator injects

- **Severity: medium.** An in-scope attacker (the docs' threat model includes "a TLS-terminating CDN") can
  exhaust the client's memory and crash the process. That ends every tunnel on the device, not just one
  session, and on Android it means an OOM kill. That is worse than the plain DoS a CDN can always do.
- **Where:** `internal/carrier/httpmode/client.go:713-720` (`deliver`): `if seq >= c.recvNext { c.recvBuf[seq] = cp }`
  has no upper window. It is called from `pollOnce`, `client.go:665-673`, which parses the `/d` response body
  (up to `4*downChunk+4096` bytes, 4 frames of 128 KiB each). `/d` responses are not authenticated at the
  carrier layer. Only the seal layer, above, authenticates data, and it only sees contiguous data, so
  far-future chunks never reach it and are never freed.
- **Attacker needs:** to answer or modify the client's `/d` responses after TLS, i.e. the CDN, an nginx
  front, or any terminator. No key is needed.
- **Impact:** every poll adds about 512 KiB that is never freed. The pollers loop as fast as answers come.
- **Proof:** `TestAuditClientRecvBufUnbounded`. A middlebox answers every `/d` with 4 frames at seq `2^40+i`.
  After 3 s on loopback the client held **12,936 chunks = 1,617 MiB**.
- **Fix:** refuse (or drop and count as a session error) frames with `seq >= recvNext + window`, mirroring
  the server's `window = 32` in `acceptUp` (`server.go:440`). Also cap the bytes held in `recvBuf` (for example
  `rxLimit`) and end the session when the cap is exceeded.

## F1-02: Pending-handshake cap per source counts single IPv6 addresses

- **Severity: medium.** One attacker host can block every new http/chunk session (the carriers meant for the
  worst paths, e.g. Iran to a CDN) for as long as it keeps sending.
- **Where:** `internal/carrier/httpmode/server.go:113-131`. `mine` counts `p.ip == ip` with the raw address
  string, and the global cap is `maxPending = 256`. The fail limiter groups IPv6 by /64
  (`internal/server/limiter.go:31-37`, `limiterKey`), but this cap does not. Hellos that succeed (right key id)
  are never counted as failures.
- **Attacker needs:**
  - the `http_path`;
  - the 1-byte key id, found by sweeping at most 256 hellos (one answers 200, see F1-04; failures are limited
    to 10/min per /64, so about 13 min on average from one /64, or less from several);
  - one IPv6 /64, or 32 IPv4 addresses.

  No key is needed. Behind Cloudflare, the IP comes from `CF-Connecting-IP`, which carries the attacker's
  real IPv6, so the result is the same.
- **Impact:** 256 hellos from 256 addresses in one /64 fill the table. Every legitimate hello then gets 503,
  and a refresh every 10 s (`pendingTTL`) keeps it that way. The WS carrier is not affected.
- **Proof:** `TestAuditPendingCapIPv6`. After 256 hellos from `2001:db8:1:2::/64`, a hello from another
  client gets 503.
- **Fix:**
  - Key the per-source count with the same `/64` grouping (`limiterKey`).
  - Consider evicting the oldest pending entry instead of refusing new ones.
  - Consider a per-/48 cap as well.
  - Make the hello cost something: count a hello that never completes `/a` as a failure for the
    fail limiter.

## F1-03: No forward secrecy in the inner protocol

- **Severity: low.** The data stays safe unless a terminator records the traffic and the key leaks later.
  Both are realistic in this threat model: the CDN or an nginx front sees the inner stream, and client
  devices and pair codes get seized.
- **Where:** `internal/auth/auth.go:153-158` and `internal/proto/proto.go:198,307`.
  `SessionKey = HKDF(PSK, salt = nonce_c || nonce_s)`, and both nonces cross the wire in clear inside TLS.
  The seal keys (`seal.go:55`, `Wrap`) derive only from that.
- **Attacker needs:** a recording of the inner stream (the TLS terminator) plus, at any later time, the
  static key, the user key (from a pair code or device), or the master.
- **Impact:** every recorded session made with that key decrypts. `docs/security.md` says "a leaked user code
  exposes only that user". It does not say that it also exposes all of that user's past recorded traffic.
  The outer TLS has ECDHE, so a passive on-path observer without TLS termination is not affected.
- **Proof (trace):** `SessionKey(key, h.NonceC, ns)`. `h.NonceC` is in the hello and `ns` is the challenge
  body, both readable by whoever ends TLS. HKDF with the leaked key reproduces `sk`, then `seal.newAEAD(sk,
  "hstun2-…")`, and the counters start at 0.
- **Fix:** add an ephemeral X25519 share to hello and challenge. Mix the DH secret into `SessionKey`, and keep
  the PSK HMACs covering both shares (the transcript is already covered). At minimum, document the property.

## F1-04: Tunnel confirmation for anyone who knows `http_path`, and a key-id oracle

- **Severity: low.** It needs the secret path, which is the main stealth secret. But it contradicts
  `docs/security.md`, which says rejected handshakes and bad session ids get the site's own 404 "so the status
  code and body never confirm that a path is the tunnel".
- **Where:**
  - `httpmode/server.go:150-153`: `/a` with an unknown handshake id answers `410 Gone`.
  - `server.go:192-195`: `/u`, `/d` and `/c` with a well-formed unknown session id answer 410.
  - `server.go:209-212`: `/u` without a seq answers 400.
  - `decoy.Error` writes a page that is not nginx's own error page.
  - `proto.go:245-259` together with `auth.go:114-136`: a hello with the right 1-byte key id (or, with user
    keys, any token plus its matching id) gets a 200 challenge, anything else gets 404.
- **Attacker needs:** the `http_path` (a default path, a leaked config, or CDN logs).
- **Impact:** an active prober confirms hstun with one POST, without any key. A sweep of at most 256 hellos
  also finds the key id.
- **Proof:** `TestAuditPathOracle` prints `POST /nope -> 404, POST /a -> 410, POST /u (well-formed sid) -> 410,
  POST /d -> 410` and `key-id sweep without the key: 1 of 256 hellos answered with a challenge`.
- **Fix:**
  - Answer unauthenticated requests (unknown cid or sid, missing fields) with the decoy 404. Use the distinct
    codes only once a request carries a valid tag, so stale-session signalling still works: the client can
    treat a 404 on a tagged request as gone.
  - For the hello, answer every well-formed hello with a challenge (a random one when the key id is unknown)
    and fail at `/a`. Then the key id is no longer an oracle and F1-02 loses its precondition.

## F1-05: `/d` polls are replayable and `mx` is not authenticated

- **Severity: low.** It needs a TLS terminator, which can already drop traffic. The harm is a stealthier way
  to stall a session (theft of chunks, longer holds), not a loss of confidentiality or integrity, because the
  seal layer catches tampering.
- **Where:** `httpmode/common.go:67-73` (`reqTag` covers path, sid, seq, ack and the body hash) and
  `server.go:247` (`reqTag(sess.key, pathDown, sid, 0, ack, nil)`):
  - A poll's tag depends only on `ack`, so an identical poll is valid any number of times.
  - `mx` (the `X-Hs-Mx` header, or the third cookie field) is not in the tag. It changes the response size,
    the hold time and `setTxLimit` (`server.go:256-263`).
- **Attacker needs:** to see and send requests after TLS (the CDN or a front).
- **Impact:**
  - A replayed poll receives the next downstream chunks. The real client does not get them until the
    retransmit timeout (1.5 s or 3 s).
  - Rewriting `mx` switches a session into chunk mode (192 KiB tx limit, short holds) or out of it.
  - Responses (`/u` 204, `/d` bodies) are also unauthenticated. A terminator can answer `/u` itself, so the
    client confirms data the server never got and the session stalls.
- **Proof:** `TestAuditDownPollReplay`. One captured `(sid, ack=0)` poll is accepted 4 times, twice with
  `mx` changed from 0 to 4096. None of them gets a 403.
- **Fix:**
  - Put `mx` in the tag.
  - Give polls a per-request counter or nonce, and have the server refuse non-increasing ones (or bind the
    poll to the poller index plus a counter).
  - Optionally add a short server tag on responses (`/u` acks, `/d` frames) so the client can tell a forged
    answer from a real one.

---

## Hardening suggestions (not vulnerabilities)

- **The h2 client does not enforce its receive windows.** `internal/carrier/h2/conn.go:711-724` (`onData`)
  buffers any DATA for an open stream with no check against the advertised 6 MiB stream window or the 15 MiB
  connection window. A terminator that sends faster than the reader consumes grows `s.buf` without limit.
  It is bounded in practice because the carrier reads each body to the end at once. Refuse the stream with
  FLOW_CONTROL_ERROR when the data exceeds the window. Not tested.
- **The hello sends its metadata in clear to the TLS terminator:** the client name (static key) or the user
  token (user id, expiry, speed limit). A CDN can link one user's sessions across IPs and time. Consider
  encrypting the name field under a key derived from the PSK and nonce_c. With user tokens that needs a
  separate lookup design, so at least document it.
- **No server identity in the transcript.** With one key or master on several exits, a terminator can steer a
  client's session to another exit that shares the key. The docs already recommend a key per exit host. For
  user masters shared across exits, consider binding the SNI or exit name into the proof label.
- **The client's hello `Carrier` byte is trusted on WS** (`proto.go:316`, used by `server.go:477` for
  `SlowCarrier`). It only affects the sender's own session. Set it from the transport the server actually
  used, as httpmode already does.
- **A missing revocation file means "nobody revoked"** (`users.go:157-160`), so a revocation list deleted or
  moved by mistake silently un-revokes everyone. A truncate-then-write edit also opens a short window.
  Consider keeping the last list when the file disappears, and documenting atomic replacement (write to a
  temp file, then `mv`).
- **`auth.Mac` concatenates parts without length prefixes.** It is safe today because every input except the
  path in `reqTag` has a fixed length, and the paths are constants of equal length. Add a length prefix
  before adding variable-length fields.

## Checked and found sound

- **Handshake.** The proof is `HMAC(k, "hstun1-c"|hello|ns)` and the accept is `HMAC(k,
  "hstun1-s"|hello|ns|proof)`:
  - the labels are distinct, so reflection fails;
  - fresh 32-byte nonces from both ends, and the hello (carrying nonce_c, key id and name) is covered, so
    replay fails;
  - the accept binds the proof;
  - all comparisons are constant-time (`hmac.Equal`; `tlsconf.equal` for the pin);
  - an http pending entry is deleted before `Finish`, so a proof cannot be tried twice;
  - `Finish` evaluates every candidate key (master rotation).
- **No downgrade.** `parseHello` accepts only Version 2, and the client always seals. There is no unsealed
  path in either direction. The capability words (`pad1`, `vpad1`, `udp`, `rt`) travel on a mux stream inside
  the seal, so a network attacker cannot strip them. Old peers only lose padding.
- **Per-user keys.** `HMAC(master, "hstun-user-v1"|token)`:
  - expiry, id and Mbit are authenticated by the derivation;
  - static and user lookups are separated by the 0xFF marker, which UTF-8 config names cannot produce;
  - `LimitKey` namespaces are disjoint ("k.." vs "u..");
  - revocation goes by id and is checked at the hello and every 5 s;
  - a static-key holder cannot pass as a user, and one user cannot derive another user's key or change
    another user's limits.
- **Seal.**
  - Per-direction keys come from HKDF with distinct labels.
  - The nonce is a 96-bit field holding a strictly incremented 64-bit counter, and every frame, padding
    frames included, takes one.
  - The length prefix (with the padding flag) is the AAD.
  - Frame lengths are checked (`16 < n <= 16 KiB+16`) before reading.
  - Errors are sticky and close the conn.
  - A new handshake runs for every carrier session (WS connection or http session), and `Wrap` is called
    exactly once per session key (`client.go:536`, `server.go:447`). No key or counter is reused.
  - The `WriteShaped` buffer size and the padding-frame lengths are within bounds.
- **Parsers.**
  - `ReadMsg` caps at 256, `ReadOpen` at 270 (nonzero), and the UDP frames read into a caller buffer with
    bounds-checked `DecodeUDPDest`.
  - The httpmode bodies are capped by Content-Length and `MaxBytesReader`, and the client reads are capped.
  - The cookie and header parsing (`ParseUint`, hex) fails closed (a nil tag never equals the real one).
  - The pair code parser validates every field.
  - I found no panics or unbounded allocations on the server side. The client side has F1-01.
- **TLS.**
  - `spki` pins `raw[0]`, the leaf the server presented, which is correct for a self-signed or leaf pin.
  - `InsecureSkipVerify` is only set together with `VerifyPeerCertificate`.
  - The uTLS config copies `ServerName`, `RootCAs`, `InsecureSkipVerify` and `VerifyPeerCertificate`.
  - The captured specs clear the sample SNI, so the SNI equals the verified name.
  - The session cache is per `*tls.Config`, and entries come only from verified full handshakes. Resumption
    therefore cannot skip the pin.
  - Edges dial an IP but keep the SNI and verification name.
  - The WS carrier uses the same `DialTLS`, and permessage-deflate is refused (no CRIME).
- **Mux shaper and coalescer.** They only parse local yamux output. Their state is capped (4096 streams).
- **HTTP upstream.** It dedups by seq, the reorder window is 32, and the tag covers the body hash. Replayed
  `/u` and `/c` requests are harmless.

## Not checked or not possible here

- The yamux internals and the local `third_party/yamux` patch (`Stream.Reset`). I assumed per-stream windows
  work as documented.
- A full review of `internal/carrier/h2/conn.go` (only the DATA and flow-control path) and of `reuse.go`
  beyond the request flow.
- Exit address policy and UDP relay behaviour (they belong to other audit areas).
- Real timing measurements. I only reasoned about the code: the compare paths are constant-time, and the
  hello path differences are a few HMACs.
- Behaviour through a real CDN, the android/mobile clients, and uTLS library internals (e.g. ECH GREASE
  correctness).
