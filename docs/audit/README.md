# Audit package

This package is for a human security auditor. It assumes no project history.

The findings of the December 2026 AI review are in:

- [../security-review-2026-12.md](../security-review-2026-12.md): summary and fixes;
- [reports/](reports/): the raw reports.

The full security design is in [../security.md](../security.md).

## What hstun is

hstun carries TCP and UDP over ordinary HTTPS, built to get through censoring networks such as Iran's. The software comes in
three parts:

- **Entry:** a client on a server or PC. It exposes local SOCKS5, an HTTP proxy, or fixed port forwards.
- **Exit:** a server outside. It forwards to fixed local targets, or runs a SOCKS exit with an address policy.
- **PTunnel:** the device apps for Android and Windows. Their Go core is the `mobile/` package. On Windows it is `desktop/`,
  loaded as a DLL through JNA.

On the wire:

1. The two ends talk over one of three carriers:
   - `ws`: a WebSocket over HTTP/1.1;
   - `http`: POST requests, using HTTP/2 or HTTP/1.1;
   - `chunk`: the http carrier tuned for CDNs that cut long connections.
2. They run a mutual HMAC handshake over a shared key.
3. Everything after that is sealed with AES-256-GCM.
4. Streams are multiplexed with yamux, and capability words are negotiated inside the seal.
5. The exit's front is a decoy website. TLS is terminated by the exit itself (direct mode), by nginx, or by Cloudflare through
   cloudflared.

## Threat model

**Adversaries:**

1. **A national on-path censor (DPI).** It can see, block, throttle and inject traffic, and actively probe servers.
   - Goals: identify tunnel traffic or servers, and cut them.
   - Our defences: look like a browser (uTLS, Chrome's HTTP/2 and WebSocket shapes, padding); serve a decoy on every
     non-tunnel request; make probe answers indistinguishable from the decoy.
2. **A TLS-terminating middlebox we chose.** This is a CDN (Cloudflare) or a front proxy.
   - It sees the carrier metadata in clear.
   - It must not be able to read or change tunnel data (the seal), or replay requests in a way that does harm.
   - It can always stall or drop traffic.
3. **Unauthenticated internet clients.** They must not be able to exhaust the exit (pre-auth limits), learn that it is a
   tunnel, or reach internal addresses through it.
4. **Authenticated key holders.**
   - Users (per-user keys derived from a master) must not read, impersonate or limit other users.
   - They must not reach the exit's local network or loopback (SSRF policy).
   - They must not take the exit down for everyone (memory and fd budgets).
5. **Local processes on the client device or PC.** They must not use the local proxies without the credentials, take over UDP
   associations, or change which DLL the app loads.
6. **Supply chain.** Release downloads, the Go toolchain, vendored dependencies.

**Out of scope:**

- a compromised exit host (it holds the keys and sees plaintext egress);
- a compromised client OS;
- traffic analysis by a global passive adversary;
- availability against a censor willing to block the whole CDN.

## Where to look

| Area | Code |
|---|---|
| Handshake, keys, user tokens | `internal/auth`, `internal/proto` |
| Seal | `internal/seal` |
| Mux, budgets, capability words | `internal/mux`, `third_party/yamux` (patches listed in `PATCHES.md`, vendored copy in `vendor/`) |
| Carriers | `internal/carrier/ws`, `internal/carrier/httpmode`, `internal/carrier/h2`, `internal/carrier/{tlsconf,fingerprint,edges}.go` |
| Server front, pre-auth limits, decoy | `internal/server`, `internal/decoy`, `internal/netx` |
| Exit policy, SOCKS exit, UDP | `internal/exit` |
| Entry, local SOCKS5 | `internal/entry`, `internal/client`, `internal/socks5` |
| Device core, netstack | `mobile/`, `internal/tun` (gVisor), `desktop/`, `internal/wintun` (Wintun, WFP) |
| Apps | `android/shared`, `android/androidApp`, `android/desktopApp` (Kotlin, Compose Multiplatform) |
| Pair codes | `internal/pair` |
| Installer / manager (runs as root) | `install.sh` (`hstun-ctl`), systemd units it writes, nginx and ufw snippets |
| Release | `.github/workflows/release.yml`, `android-release.yml`, `android-repro.yml` |

## Build and test

Toolchain: Go 1.26 (all modules are vendored, so no network is needed for the Go build), shellcheck 0.11, bash. The apps need
JDK 21, the Android SDK and NDK 27.2.12479018 (see `android/README.md`).

**Go build and tests:**

```sh
go build ./...
GOOS=windows go build ./...
scripts/test.sh -short                                  # vet, race, unit, e2e and fuzz smoke
go test -race ./mobile/ ./internal/tun/ ./desktop/...
```

**Installer, in staging mode (no root, no changes to the host):**

```sh
scripts/package.sh
scripts/test-install.sh
scripts/test-adopt.sh
scripts/test-ctl.sh
```

**Wire compatibility with an older release binary:**

```sh
HSTUN_OLD=/path/to/hstun-0.9.0 scripts/test-compat.sh
```

**Android core (AAR) and app:**

```sh
scripts/build-aar.sh
cd android && ./gradlew :androidApp:assembleRelease
```

The regression tests for each finding are named in the review document. Most are called `TestAudit*`:

```sh
go test -run 'TestAudit' ./...
```

## Known limits

[../security.md](../security.md#known-limits) has the full list. The most relevant ones:

- No forward secrecy: a leaked key plus recorded traffic exposes past sessions.
- The 1-byte key-id oracle on the http hello.
- A CDN or TLS terminator sees the carrier metadata and can stall sessions.
- The Windows WFP filters and the Android TUN switch have not yet been verified on real devices.
- Releases are not signed until the maintainer creates a signing key.

## Suggested focus for a human audit

1. The handshake and seal (`internal/auth`, `internal/seal`). The AI review found them sound; an independent human review
   adds the most here.
2. `internal/wintun/wfp_windows.go`: the WFP bindings are hand-written. Test them on real Windows for leaks (DNS, IPv6,
   WebRTC).
3. The yamux budget patch (`third_party/yamux`) and the exit's stream and budget accounting under adversarial peers.
4. `install.sh`: it runs as root and edits nginx, ufw, systemd and web roots.
5. The Android `VpnService` lifecycle and the Kotlin storage of profiles and keys.
