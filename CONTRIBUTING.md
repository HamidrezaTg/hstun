# Contributing

## Layout

```
cmd/hstun            CLI: server | client | keygen | check | version
internal/proto       handshake + stream open header (fuzzed)
internal/auth        key files, HMAC, HKDF
internal/seal        AES-GCM sealed stream (tamper/replay/reflection tests, fuzzed)
internal/netx        keepalive, idle conns, pipe, limit listener
internal/carrier     TLS client config; ws/ and httpmode/ carriers
internal/hsub        the panel and the node agent (was the project hsub): agent, panel, users, server, web, qr, cli...
internal/mux         yamux settings
internal/server      listening side: carriers, guard (per-IP, allow-list), limiter, /stats
internal/client      dialing side: slots, reconnect, optional /stats
internal/entry       forward + SOCKS listeners, hub that opens streams
internal/exit        serves streams: fixed targets, SOCKS exit ACL, stream cap
internal/socks5      CONNECT-only SOCKS5
internal/e2e         loopback integration, wedge, perf and idle tests
```


## Testing

Needs Go >= 1.26.11 (`mise install go@1.26`): older Go has stdlib CVEs that `govulncheck`
reports as reachable, and the scripts refuse to run with it.

```bash
scripts/test.sh            # vet + race tests + short fuzz (about 2 minutes)
scripts/test.sh -short     # skips the slow tests (wedge, throughput, 60 s idle)
scripts/test-install.sh    # installer in a temp dir: exit + entry from the release tarball, echo through the tunnel, --purge (needs scripts/package.sh first)
scripts/test-adopt.sh      # adopt/update/forget/purge on hand-made layouts in a temp dir (needs scripts/package.sh first)
scripts/test-panel-install.sh  # hstun-ctl panel and node-agent: install, web page, update, uninstall, adopt-hsub (needs scripts/package.sh first)
scripts/build.sh           # static build and sha256
```


## Installer and releases

`install.sh` is installed on hosts as `hstun-ctl`. Keep `INSTALLER_VERSION` equal to `var version` in `cmd/hstun/main.go`.
After changing it run `shellcheck -S warning install.sh scripts/*.sh`, then `scripts/package.sh && scripts/test-install.sh && scripts/test-adopt.sh && scripts/test-ctl.sh && scripts/test-panel-install.sh`.
Release: bump the version, `scripts/package.sh`, then `gh release create vX.Y.Z dist/hstun_*.tar.gz dist/SHA256SUMS --repo OWNER/hstun`; the installer downloads and verifies it.
Go dependencies are vendored (`go mod vendor` after changing `go.mod`). yamux is carried in `third_party/yamux` with two small patches (see its `PATCHES.md`) and replaced in `go.mod`; run `go mod vendor` after touching it and its own tests with `cd third_party/yamux && go test -short ./...`; update `THIRD_PARTY_NOTICES.md` and the licenses copied in `scripts/package.sh` when they change.

## Guardrails

hstun tries to be hard to detect and block: a browser-like TLS ClientHello (uTLS), a decoy website, and more as `docs/stealth-plan.md` lists. A new technique needs a test that shows it on the wire (a captured ClientHello, record sizes, timing) and an entry in the benchmark, so it earns its cost. Certificate verification is never turned off and the sealed stream is never bypassed. Contributions are accepted under the project licence (AGPL-3.0-or-later). Code from BackPack or C-Tunnel (both AGPL-3.0) may be reused only with its copyright notices and a line in `THIRD_PARTY_NOTICES.md`; never copy code from a project with an incompatible licence.
Making the server look like an ordinary website (decoy, ALPN, resumption) is in scope. Every new read, write or handshake needs a deadline and a length cap; new listeners are loopback by default.

## CI and releases

`.github/workflows/ci.yml` runs vet, build, the short tests, shellcheck, the installer tests and `govulncheck` on every push and pull request.
Pushing a tag `vX.Y.Z` (matching `var version` in `cmd/hstun/main.go`) runs `.github/workflows/release.yml`: tests, `scripts/package.sh`, a build provenance
attestation for the tarballs (`gh attestation verify hstun_X.Y.Z_linux_amd64.tar.gz --repo OWNER/hstun`), and the GitHub release with `SHA256SUMS`. Dependabot proposes Go module and Action updates weekly.
