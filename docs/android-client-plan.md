# Plan: hstun Android client (Windows later)

Written 2026-11-28. Status: **phase 1 built** (2026-11-28): `mobile/`, `internal/tun`, `internal/pair`, the dial hooks and an
in-memory secret, with tests on Linux; the Android library is built by the CI job `android` (green on 2026-11-28). **Phase 2 built** (2026-11-28): derived per-user keys
(no wire change), revocation and expiry with session sweep, per-user limits, port 25 refused, `hstun userkey`, `hstun-ctl user add|list|revoke`
with QR, `--socks-exit`. The "derived keys" step went in at once instead of one key file per user. **Phase 3, first build**
(2026-11-28, branch `android-app`): the app is called **PTunnel** (package `org.ptunnel.android`), its code lives in `android/` of this
repository (not a separate repo), and CI builds debug and unsigned release APKs (arm64 release 14 MB). Not run on a phone or an
emulator yet. **Since then:** it ran on the maintainer's phone against a test exit on Helsinki (2026-11-28); hstun 0.6.0 released
with all of the above; phase 4 started: release workflow for `ptunnel-*` tags with optional release signing from repository secrets
(the key is the maintainer's), adaptive icon, fastlane/F-Droid metadata and a draft F-Droid recipe (`android/FDROID.md`). PTunnel 0.1.0
released and working in VPN mode on the maintainer's phone. **0.2.0 prepared** (branch `feat/app-polish`, 2026-11-29, not yet compiled by
CI or tried on a phone): exit IP on request (`mobile.ExitIP`), plain-language path test (`mobile.ProbeSummary`), automatic carrier in the
editor, server and mode on the home screen, state taken from the running services (tile and home correct after process death or an
always-on restart), stats polled every second only while the UI is visible. **0.3.0 prepared** (branch `feat/app-udp`, 2026-11-29, not yet compiled by
CI or tried on a phone): UI for the UDP support of core 0.7.0 (profile `udp` auto/off and `quic` block/allow, UDP state and counters on
the home screen, a calls hint per carrier, updated limits note). Phase 5 not started.
## Context
Today hstun is used host-to-host: an entry on a server inside Iran forwards to a VLESS inbound behind the exit, and phones use ordinary v2ray apps
against that entry. The user wants GUI clients so a device can run hstun itself. Decisions (asked 2026-11-28): **Android first**
(Kotlin/Jetpack Compose, Windows decided later), **full VPN plus a proxy mode**, **public users** (Play Store/F-Droid as well as GitHub).
This document is the plan; no code exists yet.

What exists and is reused (this repository):
- `internal/client` is already a library: `client.New(cfg, logger)`, `Listen()`, `Run(ctx)`, `Sessions()`, `SocksAddr()` (`internal/client/client.go`).
- The entry can serve a local SOCKS5 (`[socks]`, `internal/config/config.go:91`) and the exit can act as a SOCKS exit for any target (`[socks_exit]`), so a
  device needs no fixed forwards: TUN -> local SOCKS5 -> tunnel -> exit dials the target.
- uTLS profiles, carriers ws/http/chunk/auto, padding, rotation, `probe` (`internal/client/probe.go`) all come along unchanged.
- Gaps found: no UDP anywhere (TCP-only protocol); the secret is read from a file (`secret_file`); pair codes are parsed only in `install.sh` (bash);
  the exit knows keys only as `secret_files` (fine for tens of users, not for a public app).

## Architecture
```
Android app (Kotlin, Compose)            Go core (gomobile AAR, same repo as hstun)
 VpnService -> TUN fd  ───────────────▶  netstack (gVisor) TUN->TCP, DNS over TCP
 UI, profiles, QR import                 hstun client (entry role, SOCKS in memory)
 protect(fd) callback  ◀───────────────  dialer Control hook for every tunnel socket
                                          └─▶ exit (socks_exit) ─▶ internet
```
One Go core for Android now and Windows later (Wintun + the same core as a DLL); the UI is per platform.

## Phase 1: Go core for devices (hstun repo, ~1 week)
- New package `mobile/` (gomobile-friendly types only): `Start(profileJSON string, tunFd int, p Protector) error`, `Stop()`, `Stats() string` (JSON: carrier,
  sessions, bytes, RTT), `Probe(profileJSON) string`, `ParsePair(code) string`, `SetLogger(cb)`. `Protector.Protect(fd int) bool` wraps `VpnService.protect`.
- `internal/pair`: Go parser/writer for `hstun-pair:`/`hstun-join:` (today only in `install.sh`), shared by app and `hstun-ctl`; golden test against the bash output.
- Config from memory: `ClientSection.Secret` (bytes, never written to disk by the core) next to `secret_file`.
- Dialer hook: every outgoing socket of the client goes through a `net.Dialer.Control` that calls the protector (otherwise the VPN loops into itself);
  used by all carriers (`internal/carrier`, `internal/netx`).
- TUN stack: gVisor netstack via a maintained tun2socks engine (candidates `xjasonlyu/tun2socks` or `sing-tun`; check licence compatibility with AGPL and
  add to `THIRD_PARTY_NOTICES.md`); TCP flows go to the in-process SOCKS5, UDP 53 is answered by DNS-over-TCP through the tunnel (resolver chosen per profile,
  default 1.1.1.1 via the exit), all other UDP is dropped so apps fall back from QUIC to TCP; IPv6 routed into the TUN and refused (no leaks).
- Network changes: `Reconnect()` called by the app on Wi-Fi/mobile switches drops sessions at once instead of waiting for keepalive timeouts.
- Tests: Go unit tests for `mobile/` and `pair`; an e2e test that feeds a fake TUN (netstack loopback) and fetches through a local exit.

## Phase 2: server side for public users (~1 week)
- Per-user keys: `hstun-ctl user add NAME [--expires 30d] [--mbit N]` prints the pair code and a terminal QR (`qrencode`), `user list`, `user revoke NAME`.
  Short term this writes one file per user into `secret_files` (already supported, with per-key limits `max_mbit_per_key`, `max_new_streams_per_sec_per_key`).
- Scaling: derived keys (user key = HMAC(master, user id || expiry), exit checks expiry and a revocation list) so thousands of users need no files and
  no restart; design note first, then implement in `internal/auth`.
- SOCKS-exit policy for strangers: refuse private, loopback and link-local ranges (SSRF into the exit host), block port 25, per-key connection caps; log by key id only.
- Docs: what an operator must know before giving codes to the public (exit IP reputation, abuse, legal), in `docs/operations.md`.

## Phase 3: Android app (new repo `hstun-android`, ~3 weeks)
- Kotlin + Jetpack Compose, minSdk 24, target the current Play API level; AAR from Phase 1 (`gomobile bind`, ABIs arm64-v8a, armeabi-v7a, x86_64).
- Screens: profiles (import by QR camera scan, clipboard, `hstun://` deep link, file), connect button with state, status (carrier, sessions, speed, ping,
  exit IP check), per-app split tunnelling (include/exclude list), settings per profile (carrier, fingerprint, padding, DNS) under "Advanced", logs, "Test path"
  (runs `Probe`).
- Modes: **VPN** (VpnService, foreground service, Quick Settings tile, always-on VPN and boot start) and **proxy** (local SOCKS5/HTTP on 127.0.0.1 for apps that
  support a proxy, no VPN permission).
- Secrets stored with the Android Keystore (EncryptedSharedPreferences); no analytics, no trackers, no built-in servers (bring-your-own exit, like v2rayNG):
  a published app then reveals no exit addresses.
- English and Persian (RTL) from the first build.

## Phase 4: build, signing, distribution (~1 week, partly the user's accounts)
- GitHub Actions: Go core -> AAR -> signed APKs per ABI and a universal APK on tag push, checksums, build provenance (same pattern as `.github/workflows/release.yml`).
  The signing key lives only in repository secrets, created and uploaded by the user.
- F-Droid: reproducible build recipe (no proprietary dependencies; Go toolchain pinned).
- Play Store (user's developer account): VpnService declaration form, privacy policy page, data-safety form, target API rules; GitHub releases stay the primary
  channel because Play is hard to reach from Iran and may reject or remove VPN apps.
- AGPL: the app's source is public in its own repo; licences of AndroidX, gVisor, the TUN engine shown in an in-app licences screen.

## Phase 5: testing on real networks (~1 week, needs people in Iran)
- Emulator test in CI against a local exit (connect, browse, DNS, per-app split, network switch).
- Real phones on Iranian mobile networks (MCI, Irancell) and home Wi-Fi: direct to the exit (ws via nginx), chunk via Cloudflare, each profile of the
  fingerprint matrix. This is the first device-to-exit test from Iran ever; until now traffic always went through a server inside Iran.
- Battery (Doze, idle keepalives), reconnect after Wi-Fi/mobile switch, long-run memory.

## Windows (first build, 2026-11)
Same Go core as a DLL, Wintun TUN (driver bundled, admin needed) plus a no-admin system-proxy mode; UI on Compose Multiplatform so it reuses
the Kotlin screens. Status:
- Done: the Gradle project is now `shared` (screens, profile model, store logic, core interface), `androidApp` (unchanged behaviour) and
  `desktopApp`; the core as `ptunnel-core.dll` (`desktop/`, `desktop/cdll`, C API `ptn_*`, called through JNA); proxy mode with SOCKS5 and
  an HTTP proxy, optional Windows system proxy with crash-safe restore; VPN mode on Wintun (`internal/wintun`, `mobile.StartVPN`;
  routes 0/1 and 128/1, DNS on the adapter, tunnel sockets kept off it with `IP_UNICAST_IF`); DPAPI-encrypted profiles; QR from a picture
  file; MSI from CI (job `windows`, also attached by `android-release.yml`), with a smoke test of the DLL against a local exit.
- Proved by CI only (no Windows here): that the DLL loads and carries traffic on Windows, the MSI. Not tested anywhere yet: the VPN mode
  (Wintun, routes, DNS, `IP_UNICAST_IF`), the system proxy switch in real browsers, the UI on Windows.
- Open: code signing (SmartScreen warns), reconnect on a network change in VPN mode, DNS leaks to the LAN resolver in VPN mode,
  per-app split, an installer option to start with Windows, ARM64.

## Limits stated to users
TCP only: voice/video calls, games and other UDP traffic do not pass (QUIC falls back to TCP; DNS is carried over TCP); IPv6 is blocked to avoid leaks;
a direct device-to-exit path may be cut where a server inside Iran still works (later idea: an hstun relay mode on such a server).

## Verification
Phase 1: `scripts/test.sh` plus the new e2e TUN test; Phase 2: `scripts/test-ctl.sh` cases for user add/list/revoke and SOCKS-exit policy; Phase 3: unit and
instrumented tests in the app repo, manual run on an emulator against a staging exit; Phase 5: a written result table per network and profile, like the
wire comparison reports.
