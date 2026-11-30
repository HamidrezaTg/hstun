# F2 - server-side exposure and operations (hstun v0.9.0, checkout 1db4097)

Auditor scope: `internal/server`, `internal/exit`, `internal/decoy`, `internal/carrier/httpmode/server.go`,
`internal/carrier/ws` (server side), `install.sh` (hstun-ctl), `scripts/`. Read against `docs/security.md`,
`docs/operations.md`, `docs/config-reference.md`, `docs/advanced-cloudflare.md`.

Method: code reading; Go tests written in a scratch copy (files `*/audit_f2_test.go`,
`internal/exit/audit_mem_test.go`), loopback only. The checkout was not modified. install.sh was only read (no staging run
was needed for the findings below).

Summary: 0 critical, 0 high, 2 medium (F2-01, F2-02), 6 low (F2-03 to F2-08), 3 info (F2-09 to F2-11). Hardening ideas listed separately.

---

## F2-01 One authenticated session can make the exit buffer about 512 MiB and get it OOM-killed (all users go down)

- Severity: **medium**. Needs any valid key, but per-user device codes are designed to be handed to many, less trusted
  people ("a leaked user code exposes only that user"), and security.md claims per-key limits "bound what one key can take
  from an exit". The effect is a full outage of the exit for every user, repeatable every few seconds (Restart=always).
- Affected: `internal/mux/mux.go:42` (`MaxStreamWindowSize = 2 << 20`), `internal/exit/exit.go` `ServeSession` (cap is per
  session only), installer defaults `install.sh:952-953` (`max_sessions_per_key = 16`, `max_streams_per_session = 256`),
  unit limits `install.sh:688-689` (`LimitNOFILE=8192`, `MemoryMax=512M`).
- Preconditions: one user code (or the shared entry secret). A destination that accepts and does not read: any forward
  target that is slow, or, through the SOCKS exit that `user add` turns on, a tarpit on a public IP the attacker controls.
- Impact: yamux lets the peer push up to the full 2 MiB window per stream; when the exit's copy to a slow target blocks,
  that window sits in the exit's heap. 256 streams in one session = ~512 MiB = MemoryMax -> the kernel kills hstun, every
  session of every user drops. With 16 sessions per key the ceiling is ~8 GiB per key. Separately, 16 x 256 = 4096 outbound
  sockets per key (+128 UDP sockets) against LimitNOFILE=8192 for the whole service: two keys (or one person with two
  codes) exhaust file descriptors and the exit stops accepting and dialing. `max_new_streams_per_sec_per_key` and
  `max_mbit_per_key` are unset by default, so nothing slows this down.
- Proof: `TestAuditStreamBufferMemory` (scratch `internal/exit/audit_mem_test.go`): one session, 64 forward streams to a
  target that never reads, client writes 64 KiB chunks. Result: heap in use grew by 131.5 MiB, 2.05 MiB per stream
  (the writer side blocks on the window and holds almost nothing). Extrapolated: 256 streams = 525 MiB.
- Fix: bound memory per key, not per session. For example a much smaller `MaxStreamWindowSize` on the exit (256 KiB is
  enough on most paths; or make it a config value), a per-key cap on concurrent streams across sessions
  (`max_streams_per_key`, default for example 512), and a global stream cap derived from LimitNOFILE/MemoryMax. Consider
  installer defaults for `max_new_streams_per_sec_per_key` on exits with users.

## F2-02 Unauthenticated client fills the http carrier's pending-handshake table (IPv6 per-address cap, 256 global)

- Severity: **medium**. No secret needed, one cheap host with an IPv6 /64 (or 32 IPv4 addresses) is enough, and it takes
  down the http and chunk carriers for every user; docs/advanced-cloudflare.md says chunk is the only carrier that works
  through a CDN from Iran, so for those users this is the whole service.
- Affected: `internal/carrier/httpmode/server.go:110-133` (`p.ip == ip` compares the full address; `maxPendingPerIP = 8`,
  `maxPending = 256`, `pendingTTL = 10 s` in `common.go:60-62`), `internal/proto/proto.go:276` (`ServerBegin` only needs a
  known 1-byte key id; it checks no proof).
- Preconditions: reach the http_path (the path is secret, but `/o` under it is fixed; the key id is one byte and can be
  found with at most 256 tries, which the 10/min per-IP fail limit only slows down: failures are counted per /64 by the
  fail limiter while the pending cap is per address). Behind cloudflared the attacker's real IP is used, so the same works
  through Cloudflare.
- Impact: every new http/chunk handshake gets 503 for as long as the attacker sends ~26 hellos per second. Established
  sessions survive; ws is not affected.
- Proof: `TestAuditPendingExhaustionIPv6` (scratch `internal/carrier/httpmode/audit_f2_test.go`): hellos made with a wrong
  key and the real key id, from 38 addresses inside 2001:db8:1:2::/64: 256 accepted (cap per IP 8, global 256); the next
  legitimate hello from 198.51.100.7 gets HTTP 503.
- Fix: count pending entries per `limiterKey(ip)` (/64), as the fail limiter does; make the global table larger or
  per-key; expire unauthenticated entries faster when the table is nearly full (or evict the oldest entry of the source with
  the most entries instead of refusing); count a hello that never reaches `/a` as a soft failure.

## F2-03 Global connection caps can be held by a handful of sources (pre-auth slowloris)

- Severity: **medium/low** (rated **low** for reporting: the caps are documented, but the numbers are small). Unauthenticated
  DoS of new sessions.
- Affected: `internal/server/server.go:183-197` and `guard.go` (direct mode: `max_conns = 512`, 64 per IP or /64), installer
  nginx front `install.sh:790-830` (one worker, `worker_connections 1024`, `limit_conn perip 64` keyed by
  `$binary_remote_addr`, i.e. the full IPv6 address), ufw connlimit only when ufw is active and, for IPv6, only when
  `IPV6=yes` in ufw (`install.sh:636-651`). In loopback/cloudflared mode every peer is exempt from the per-IP guard.
- Preconditions: 8 IPv4 addresses (direct mode: 8 x 64 = 512), 16 for nginx's 1024; with IPv6 on and no ufw v6 connlimit,
  one /64. Slow TLS or slow headers are not counted as auth failures (ReadHeaderTimeout 10 s, ReadTimeout 20 s), so the
  fail limiter never trips; the attacker just reopens.
- Impact: new legitimate connections are refused while existing sessions continue.
- Proof: by trace (no timing test run): `netx.NewLimitListener(..., MaxConns)` closes instead of queueing; guard counts per
  `limiterKey`; `failLimiter.fail` is only called after `ServerHandshake`.
- Fix: count slow pre-handshake connections against the source (or close the oldest pre-auth connection of the busiest
  source when the global cap is reached); per-/64 `limit_conn` in nginx (map `$binary_remote_addr` to a /64 key); lower
  pre-auth timeouts; more nginx workers/connections than hstun's cap.

## F2-04 Revocation fails open when the revoked-users file disappears

- Severity: **low** (requires the file to be removed or renamed, e.g. by a careless edit, a restore that lacks it, or a
  mistaken `rm`; there is no warning).
- Affected: `internal/auth/users.go:153-156`: `os.ErrNotExist` resets the revoked set to empty.
- Impact: every revoked user can connect again, silently.
- Fix: keep the last loaded set (and log an error) when a configured `users_revoked_file` is missing; refuse to start
  without it.

## F2-05 The tunnel endpoints answer probes with non-404 codes and a library's plain-text errors

- Severity: **low**. Needs the secret path, so it confirms rather than discovers; but security.md claims that "the websocket
  path without an upgrade ... malformed session ids and rejected handshakes" all get the site's own 404, so "the status
  code and body never confirm that a path is the tunnel".
- Affected: `internal/carrier/ws/ws.go:95-103` (coder/websocket writes its own error), `httpmode/server.go:78`, `:153`.
- Proof: `TestAuditMalformedUpgradeIsNot404` and `TestAuditProbeAnswersAtHTTPPath` (scratch):
  - `GET ws_path` with `Upgrade: websocket` only -> 426 `text/plain` "WebSocket protocol violation: Connection header ...";
    with `Connection: Upgrade` -> 400 "unsupported WebSocket protocol version"; with version 13 -> 400 "missing Sec-WebSocket-Key".
  - `POST http_path/o` with 1000 bytes -> 413; `POST http_path/a` with 10 bytes -> 410; any other POST -> 404.
  - Behind the installer's nginx the 400/426 pass through (`error_page` covers 404 only; `$http_upgrade` is checked, not
    the rest of the upgrade).
- Fix: validate the upgrade headers before calling `websocket.Accept` and answer `decoy.NotFound` for anything incomplete;
  answer 404 for oversize hellos and unknown pending ids (the client can treat a 404 at `/a` as "gone").

## F2-06 Release downloads are only as trustworthy as the GitHub account; toolchain and source builds are unverified

- Severity: **low** (standard practice, but the installer runs as root on every host and `update --all` replaces every
  instance's binary).
- Affected: `install.sh:205` (SHA256SUMS comes from the same release as the tarball, so it only detects corruption),
  `install.sh:162` (Go toolchain `curl | tar` from go.dev with no checksum, installed persistently under
  `/usr/share/hstun/go-toolchain` and reused as root), `install.sh:169` (source build of `main` by default, unverified),
  `HSTUN_REPO` override.
- Impact: whoever can publish a release (stolen token, compromised account, or a GitHub-side compromise) gets root on
  every host that runs `hstun-ctl update`. Transport is protected by HTTPS only.
- Fix: sign SHA256SUMS (minisign/cosign/ssh-keygen -Y) and pin the public key in install.sh; check the Go tarball against
  go.dev's published SHA256 (pinned in the script for the pinned version); default source builds to a signed tag.

## F2-07 `decoy regenerate` swaps and deletes directories outside a small deny list

- Severity: **low** (operator-controlled config, but an adopted hand-made exit often points `decoy_dir` at an existing web
  root).
- Affected: `install.sh:1081` (denies only `/`, `/etc*`, `/usr*`, `/bin`, `/sbin`, `/root`, `/home`), `internal/decoy/replace.go`
  (moves the directory to `DIR.prev` and first `RemoveAll`s an existing `DIR.prev`).
- Impact: with `decoy_dir = "/var/www/html"` (or `/srv/x`, `/home/u/site`, `/root/x`, `/var/lib/...`) the real content is
  moved away and served no more, and any existing `DIR.prev` is deleted recursively as root.
- Fix: only regenerate into directories hstun created (a marker file written by `hstun decoy`), or require `--force` and
  show what is replaced.

## F2-08 ufw opens the direct-mode port to everyone even when `--allow-from` is given

- Severity: **low** (hstun's own guard still enforces allow_from; this is lost defence in depth, and security.md says
  "Add allow_from (and ufw)").
- Affected: `install.sh:1383` (`fw_allow "$PORT"` without the `from` argument that `fw_allow` supports); connlimit is also
  skipped in that case.
- Fix: call `fw_allow "$PORT" "$c"` for each CIDR in `ALLOW_FROM` (and remove them in `fw_remove`).

## F2-09 (info) Fail-limiter table can be saturated to stop throttling for everyone else

- `internal/server/limiter.go:57-70`: once 10 000 live buckets exist, new sources are not tracked. 10 001 IPv6 /64s (one
  /50) for a minute disable the auth-failure limit. Brute force of the keys stays infeasible, so the impact is only CPU
  spent on handshakes. Fix: track by a coarser prefix (/48) when the table is full, or use a count-min sketch.

## F2-10 (info) Restore and backup trust

- `cmd_restore` (`install.sh:2211`) extracts as root with `--same-owner` even for `--test`, copies unit files from the
  archive into `/etc/systemd/system` and enables them, and the restored `install.conf` is later `eval`ed by `load_conf`.
  Restoring an archive is equivalent to giving it root; GNU tar's default protections (no `..`, delayed absolute symlinks)
  hold. Worth one line in operations.md; `--test` could use `tar -t` only.

## F2-11 (info) Local-host exposure

- In nginx/cloudflared mode the backend is plain HTTP on 127.0.0.1 and trusts `X-Real-IP` / `CF-Connecting-IP` from any
  loopback peer, so a local user can spoof source IPs (logs, fail limiter). `/stats` on loopback has no auth and lists
  session IPs, names and user ids. Fine on a single-user host; note it for shared hosts.

---

## Hardening ideas (not findings)

- `forbidden()` misses some special ranges (checked by `TestAuditForbiddenGaps`): `64:ff9b:1::/48` (local-use NAT64, matters
  only on hosts with a local NAT64), `::/96` IPv4-compatible and `::ffff:0:0/96` IPv4-translated forms, `198.18.0.0/15`,
  `192.0.0.0/24`, `fec0::/10`, `100::/64`, Teredo. None is reachable on a normal Linux host. Also the host's own public IP
  is not "own" on clouds with 1:1 NAT (AWS, GCP, Oracle); that reaches only publicly bound services, unless firewalls treat
  hairpinned traffic as trusted. Using `netip.Addr.IsGlobalUnicast` plus an IANA special-purpose table would be simpler.
- systemd: add `IPAddressDeny=` for private ranges except the forward targets as a second layer for the SOCKS exit; the hstun
  unit could drop `AF_UNIX` if unused.
- Secrets owned by `hstunsvc` (`secret`, `user-master`, `users-revoked`, `cert/key.pem`): `root:hstunsvc 0640` would be
  tighter (writes are blocked anyway by `ProtectSystem=strict` and the root-owned 0750 `$ETC`).
- Decoy (dir mode): files are opened with symlink following; `os.Root`/`openat2(RESOLVE_BENEATH)` would confine it. Files
  up to 1 MiB are gzipped on every request without caching (CPU amplifier if an operator puts large text files there).
  nginx mode serves dot files (no `location ~ /\.` deny), unlike the Go decoy; the generated site has none.
- Pair/join code values (`server`, `ws_path`, `http_path`, `spki`, `user`, `connect`) and `--ws-path`/`--http-path`/`--domain`
  flags are interpolated into TOML/nginx/shell unvalidated. Line-based parsing prevents key injection from a pair code
  (values cannot contain newlines), and flags come from root, but strict regexes (path `^/[A-Za-z0-9/_-]+$`, hex for spki)
  would remove the class.
- installer nginx mode behind a proxied Cloudflare hostname (not a mode the installer offers, but described in
  advanced-cloudflare.md): nginx has no `real_ip` config, so every user shares the edge IPs for `limit_conn`, the fail limiter
  and the pending cap.

## Checked and found sound

- Client IP: proxy headers are believed only from trusted peers (CF ranges file, or loopback with a loopback-only listen
  enforced by config validation); nginx overwrites `X-Real-IP` with `$remote_addr`. `admin_listen` and SOCKS listen are forced
  to loopback by config validation.
- Exit forwards are by name to config targets. SOCKS exit: resolves once and dials the IP (no rebinding TOCTOU), checks every
  resolved address, IPv4-mapped/NAT64(64:ff9b::/96)/6to4 forms, link-local, CGNAT, own interface addresses, port 25 refused
  without allow_ports, ports validated. Probe streams are bounded (64 MiB, 10 min) and authenticated.
- UDP exit: same address policy after resolution, re-resolved after 60 s, multicast/broadcast/unspecified always refused,
  replies only from contacted destinations, 256 destinations per association, per-key association and pps caps, bounded
  queues. Reflection to third parties is not possible (no spoofed sources); flooding third parties is bounded per key and
  documented.
- Per-key limits key users individually (`LimitKey` = user id), sessions of revoked/expired users are swept every 5 s.
- Decoy: `path.Clean` on the decoded path, dot segments and NUL refused, only regular files, no listings, `404.html` not
  servable directly, range/conditional handling by `http.ServeContent`.
- httpmode: bodies capped by Content-Length before reading, read deadlines, request tags checked with constant time compare,
  unknown sessions get 404/410 only after the session id format check, reaper for idle sessions and pending entries.
- Cert reload: keeps serving the previous pair when the new one fails to load; checks at most every 30 s.
- Installer: `install.conf` is written with `%q` and root 0600, so the `eval` in `load_conf` is safe for its own output;
  `$ETC` is root:hstunsvc 0750; temp files and dirs come from `mktemp`; backups are written with umask 077; user names are
  validated; the hstun unit runs as a dedicated uid with `ProtectSystem=strict`, no capabilities except
  `CAP_NET_BIND_SERVICE` for ports < 1024, seccomp `@system-service`, `NoNewPrivileges`, `MemoryDenyWriteExecute`; the watch
  timer reads only root-owned files and never evaluates test output; `user add` on adopted configs edits in place with a
  backup, checks with the instance's binary and restores on failure; `edit` snapshots and restores; rollback after a failed
  first install removes only what the run created.

## Not checked

- No real systemd, nginx, ufw or certbot run (staging mode was not needed for the findings); the nginx/ufw behaviour above
  is from reading the generated config.
- The OOM itself was not triggered under a real `MemoryMax`; the per-stream heap figure is measured, the kill is inferred.
- Slowloris capacity (F2-03) was not timed.
- `scripts/` helpers other than test-install.sh were skimmed only (they are developer tools, not run as root on hosts).
- Client-side apps, `internal/pair` and the entry role's SOCKS5 relay are out of this scope (F2 is the server side).
