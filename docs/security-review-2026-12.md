# Security review, December 2026 (hstun 0.9.0 → 0.9.1, PTunnel 0.5.0 → 0.5.1)

## Summary

- Reviewed: hstun 0.9.0 and PTunnel 0.5.0 at commit `1db4097`.
- Reviewers: three independent AI auditors, each with no project history. Each read the code at that commit without changing it,
  and wrote proof tests in a scratch copy.
- Every finding below has a fix in 0.9.1 with a regression test, or a written reason why it is not fixed.
- Full reports: [audit/reports/](audit/reports/).
- Package for a later human audit: [audit/README.md](audit/README.md).

| Area | Report | Critical | High | Medium | Low | Info |
|---|---|---|---|---|---|---|
| F1 crypto, handshake, session protocol | [F1](audit/reports/F1-crypto-protocol.md) | 0 | 0 | 2 | 3 | – |
| F2 server, exit policy, installer, ops | [F2](audit/reports/F2-server-installer-ops.md) | 0 | 0 | 2 | 6 | 3 |
| F3 clients, device core, Android/Windows apps | [F3](audit/reports/F3-clients-apps.md) | 0 | 1 | 3 | 5 | – |

F2-02 is the same problem as F1-02, and F2-05 is the same as F1-04 (wider). Each pair is fixed once.

None of the three auditors found any of these:

- an authentication bypass;
- nonce or key reuse;
- one key holder reading or impersonating another;
- a way to strip the seal or the capability words.

## Findings and fixes

### F1: crypto and protocol

| Id | Severity | Finding | Fix in 0.9.1 | Test |
|---|---|---|---|---|
| F1-01 | medium | The client's downstream reorder buffer was unbounded, so a TLS terminator could make it hold hundreds of MB. | Frames 4096+ chunks ahead, or past 4.5 MiB out of order, are dropped (the server resends them). After 32 refused frames the session ends. | `TestAuditClientRecvBufBounded` |
| F1-02 / F2-02 | medium | The pending-handshake cap counted single IPv6 addresses, so one /64 could fill all 256 slots. | 8 slots per IPv4 address or IPv6 /64, 32 per IPv6 /48. When the table is full, the source holding the most gives up its oldest slot. | `TestAuditPendingCapIPv6` |
| F1-03 | low | No forward secrecy in the inner protocol. | Fixed in 0.10 by protocol v3 (ephemeral X25519 in the session key, [protocol-v3.md](protocol-v3.md)); sessions with v2 peers keep the old property ([security.md](security.md#forward-secrecy)). | – |
| F1-04 / F2-05 | low | The http paths answered 410/400/403/413/429, and the ws path answered with the library's plain-text 426/400, so the endpoints could be told apart from the decoy's 404. | Every invalid request gets the decoy's exact 404 response. Closed session ids still get 410 for 10 minutes, so old clients reconnect at once. | `TestAuditPathAnswersLikeMissing`, `TestAuditMalformedUpgradeIs404`, `TestAuditClientSeesLostSession` |
| F1-05 | low | `/d` polls could be replayed, and `mx` was not covered by the tag. | A new `capReq2`, negotiated on `/a`: each request carries a counter, the tag covers path, sid, seq, ack, `mx` and the counter, and a counter already seen gets 409. | `TestAuditDownPollReplay`, `TestReplayWin`, `TestClientNegotiatesReq2` |
| (note) | – | The HTTP/2 client did not enforce its receive windows. | A stream past its window is reset, and a connection past its window gets a GOAWAY. | `TestReceiveWindowsEnforced` |

### F2: server, exit, installer, ops

| Id | Severity | Finding | Fix in 0.9.1 | Test |
|---|---|---|---|---|
| F2-01 | medium | One key could make the exit buffer about 512 MiB, so the unit was OOM-killed. | Buffered bytes are budgeted per key and in total (`max_buffered_mb_per_key` 64, `max_buffered_mb` 160). Streams are capped per key and in total (`max_streams_per_key` 1024, `max_streams` 4096, at most half of `RLIMIT_NOFILE`). A stalled write to a target ends after 2 min. Adds a yamux patch, `RecvBudget`. | `internal/exit/budget_test.go`, `internal/mux/budget_test.go`, `TestPipeStallEndsStuckWrite` |
| F2-03 | low | Slow TLS or slow headers from a few sources could hold the global connection caps. | TLS and the headers share one 10 s window. At most 32 pre-auth connections per source (IPv4 address or IPv6 /64). A full `max_conns` closes the oldest pre-auth connection. nginx `limit_conn` counts per /64, and ufw gets an IPv6 connlimit rule. | `internal/server/preauth_test.go`, test-install ufw staging |
| F2-04 | low | Revocation failed open when the revoked-users file disappeared. | Fails closed: while the file is missing or unreadable, every user key is refused. `doctor` reports it. | `TestRevocationListFailsClosed` |
| F2-06 | low | The installer trusted unsigned release sums and an unverified Go toolchain. | `gh attestation verify` runs when `gh` is available. Optional `ssh-keygen -Y` signatures of `SHA256SUMS`. The Go toolchain is checked against a pinned and the published sha256. A build of `main` says "UNVERIFIED". | test-install signature block. Signing is live since 0.9.2: the key is pinned in `install.sh` and releases from 0.9.2 on must carry `SHA256SUMS.sig`. |
| F2-07 | low | `decoy regenerate` could move or delete a real web root. | A marker file `.hstun-decoy` is written. Unmarked directories and web roots need `--force`, system directories are always refused, and an unmarked `.prev` is moved aside, not deleted. | `TestReplaceRefusesForeignDirs`, test-adopt 3b |
| F2-08 | low | In direct mode, ufw opened the port to everyone despite `--allow-from`. | ufw gets one `allow from CIDR to any port P` rule per source. | test-install ufw staging |
| F2-09 | info | The fail-limiter table can be saturated. | Not fixed: brute-forcing keys stays infeasible. | – |
| F2-10 | info | Restoring a backup amounts to root. | Documented in [operations.md](operations.md). | – |
| F2-11 | info | Loopback peers on a shared host can spoof `X-Real-IP` and read `/stats`. | Documented. | – |
| (hardening) | – | The SOCKS/UDP exit deny-list missed some special-purpose ranges. | All IANA special-purpose and documentation ranges are now refused. | `TestForbidden` |

### F3: clients and apps

| Id | Severity | Finding | Fix in 0.9.1 / PTunnel 0.5.1 | Test |
|---|---|---|---|---|
| F3-01 | **high** | In Windows VPN mode, DNS leaked through the physical adapter. | Windows Filtering Platform (WFP) filters in a dynamic session, which Windows removes when the app exits or crashes. They block ports 53 and 853 everywhere except Wintun, loopback and PTunnel's own sockets. If the filters cannot be set, VPN mode does not start (fails closed). | `TestWFPLayout` (struct layout). Behaviour on Windows is **not yet tested on a real machine**. |
| F3-02 | medium | The local SOCKS5/HTTP proxies were unauthenticated on fixed ports, and a loopback UDP association could be taken over. | New profiles use a random port and SOCKS5 username/password made per session. A UDP relay whose client named port 0 is ended when a second sender appears. | socks5 unit tests, e2e auth / UDP-hijack tests |
| F3-03 | medium | Android closed the old TUN before the new one was up, leaving a clear-text gap. | The new interface is established first. A failed start keeps it up with nothing behind it (traffic is blocked). | Kotlin, checked by reading only |
| F3-04 | medium | One slow UDP open stalled gVisor's packet processor. | UDP opens run in goroutines, with at most 128 waiting. | `internal/tun/stall_test.go` |
| F3-05 | low | Log lines included the secret ws/http paths. | Dial errors are redacted to `scheme://host/…`. | `internal/client/redact_test.go`, `mobile/redact_test.go` |
| F3-06 | low | The Windows system proxy left WPAD on. | Auto-detect is turned off while connected and restored afterwards. | desktop blob tests |
| F3-07 | low | The DLL folder override was honoured when elevated. | The packaged app ignores the override. | `NativeDirTest` |
| F3-08 | low | Split mode "only selected apps" with no valid app routed everything. | The app refuses to connect. | Kotlin, checked by reading only |
| F3-09 | low | The Quick Settings tile worked on the lock screen. | `unlockAndRun`. | Kotlin, checked by reading only |
| (hardening) | – | – | Clipboard copies are marked sensitive, `FLAG_SECURE` on the import and edit screens, no backup extraction, an undecryptable profile list is kept aside, and the IPv6 bind checks on Windows. | desktop store test |

## Not fixed, with reasons

**Protocol (F1):**

- **Hello key-id oracle.** Someone who knows `http_path` can confirm a key id in at most 256 tries, and the fail limiter slows
  them down. Answering every hello with a challenge would confirm the path in one request instead. The real fix, a hello
  signed with the key, is protocol v3 in 0.10 ([stealth-plan T22](stealth-plan.md), [protocol-v3.md](protocol-v3.md)); it closes the
  oracle for v3 hellos, and for everyone once the exit sets `min_protocol = 3`.
- **`capReq2` downgrade.** A TLS terminator can strip the request for it, which brings back the 0.9.0 behaviour. The worst
  that does is stall a session, which the terminator can already do by dropping traffic.
- **Unauthenticated answers.** The `/u` and `/d` answers are not authenticated at the carrier layer. The seal above catches
  any change to the data, so a terminator can only stall a session.
- **No forward secrecy.** See F1-03 above.

**Server (F2):**

- **Idle keep-alive connections.** They are bounded only by the per-source caps and the 120 s idle timeout.
- **Kernel socket buffers of target sockets.** They are bounded only by the stream caps, `TCP_USER_TIMEOUT` and the write
  stall.

**Clients (F3):**

- **DNS rebinding answers from a hostile exit.** Filtering them needs a design and a per-profile opt-out.
- **Checking the owner of connections to the desktop HTTP proxy.** Not done.
- **Android network callback.** It follows only the default network.
- **DoH (port 443) of programs that bring their own resolver.** It goes through the tunnel like any other traffic.

**Platform code not run here:**

- the Kotlin code (CI compiles it);
- the WFP filters on real Windows;
- the Android TUN switch on a device.

## Compatibility

0.9.1 was tested in both directions against 0.6.0, 0.8.1 and 0.9.0 (`scripts/test-compat.sh`).

- **New limits.** They have defaults chosen so that one user with a browser and several apps, or an entry serving many users
  through one key, is not affected.
- **Old clients and an exit restart.** After the exit restarts it has no record of closed session ids. A 0.6–0.9.0 client on
  the http carrier then gets 404 instead of 410, and reconnects only after its failure timeout (up to 60 s).
