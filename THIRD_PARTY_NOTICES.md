# Third-party software

hstun is released under the GNU Affero General Public License, version 3 or later (see `LICENSE`). All the licenses below (MIT, BSD, ISC, MPL-2.0) allow being combined with an AGPL work. The release binaries are built with the
following libraries, vendored in `vendor/` (yamux with two small patches, see below). Each keeps its own license file next to its source.

| Library | Version | License | License file |
|---|---|---|---|
| github.com/BurntSushi/toml | v1.6.0 | MIT | `vendor/github.com/BurntSushi/toml/COPYING` |
| github.com/coder/websocket | v1.8.15 | ISC | `vendor/github.com/coder/websocket/LICENSE.txt` |
| github.com/hashicorp/yamux | v0.1.2, patched | MPL-2.0 | `vendor/github.com/hashicorp/yamux/LICENSE` |
| github.com/refraction-networking/utls | v1.8.3 (snapshot 2026-03-01) | BSD-3-Clause | `vendor/github.com/refraction-networking/utls/LICENSE` |
| github.com/andybalholm/brotli | v1.2.7 | MIT | `vendor/github.com/andybalholm/brotli/LICENSE` |
| github.com/klauspost/compress | v1.20.2 | BSD-3-Clause (some files Apache-2.0 / MIT, see the file) | `vendor/github.com/klauspost/compress/LICENSE` |
| golang.org/x/crypto, golang.org/x/sys | v0.59.0, v0.50.0 | BSD-3-Clause | `vendor/golang.org/x/crypto/LICENSE`, `vendor/golang.org/x/sys/LICENSE` |
| golang.org/x/net (http2 framer and hpack, for the http and chunk carriers' HTTP/2 client) | v0.63.0 | BSD-3-Clause | `vendor/golang.org/x/net/LICENSE` |
| golang.org/x/text (IDNA tables, used by x/net's HTTP/2 header checks) | v0.44.0 | BSD-3-Clause | `vendor/golang.org/x/text/LICENSE` |

The device core (`mobile/`, `internal/tun`, `internal/wintun`, `desktop/`: built into the Android library with gomobile and
into the Windows `ptunnel-core.dll`; not part of the release binaries above) also uses these. Apache-2.0 can be combined with a GPLv3/AGPLv3 work.

| Library | Version | License | License file |
|---|---|---|---|
| gvisor.dev/gvisor (netstack: the user-space TCP/IP stack behind the VPN mode) | v0.0.0-20260914202337-72a26d4d63f4 | Apache-2.0 | `vendor/gvisor.dev/gvisor/LICENSE` |
| github.com/google/btree (used by gVisor) | v1.1.2 | Apache-2.0 | `vendor/github.com/google/btree/LICENSE` |
| golang.org/x/time, golang.org/x/exp (used by gVisor) | v0.15.0, v0.0.0-20250711185948 | BSD-3-Clause | `vendor/golang.org/x/time/LICENSE`, `vendor/golang.org/x/exp/LICENSE` |
| golang.org/x/mobile (gomobile, the Java/Kotlin bindings) | v0.0.0-20261117202452-47699113848a | BSD-3-Clause | `vendor/golang.org/x/mobile/LICENSE` |
| golang.zx2c4.com/wireguard (only its `tun` package: the Wintun adapter of the Windows VPN mode) | v0.0.0-20250521234502-f333402bd9cb | MIT | `vendor/golang.zx2c4.com/wireguard/LICENSE` |
| golang.zx2c4.com/wintun (Go bindings that load wintun.dll) | v0.0.0-20230126152724-0fa3db229ce2 | MIT | `vendor/golang.zx2c4.com/wintun/LICENSE` |
| golang.org/x/net (used by the wireguard packages on Windows) | v0.63.0 | BSD-3-Clause | `vendor/golang.org/x/net/LICENSE` |

For VLESS, VMess, Trojan and Shadowsocks profiles the device core (`internal/xlink`, `internal/xrun`, built into the Android library and
`ptunnel-core.dll`; not into the release binaries above, whose size did not change) embeds the Xray core as a library. Its direct and notable
dependencies, all vendored with their license files. MPL-2.0 is file-level (see the note below the tables); the GPL-3.0-or-later parts
(sing) may be combined with an AGPL-3.0 work (GPLv3 section 13 and AGPLv3 section 13).

| Library | Version | License | License file |
|---|---|---|---|
| github.com/xtls/xray-core (the proxy core; unmodified) | v1.260327.1-0.20260710210335-64fada32b5b9 (Xray 26.3.27 plus fixes, main of 2026-07-10) | MPL-2.0 | `vendor/github.com/xtls/xray-core/LICENSE` |
| github.com/xtls/reality (REALITY client and server TLS) | v0.0.0-20260322125925-9234c772ba8f | MPL-2.0 | `vendor/github.com/xtls/reality/LICENSE` |
| github.com/sagernet/sing, github.com/sagernet/sing-shadowsocks (Shadowsocks AEAD and 2022 ciphers, UDP helpers) | v0.5.1, v0.2.7 | GPL-3.0-or-later | `vendor/github.com/sagernet/sing/LICENSE`, `vendor/github.com/sagernet/sing-shadowsocks/LICENSE` |
| github.com/apernet/quic-go, github.com/quic-go/qpack (HTTP/3 for the XHTTP transport) | v0.59.1-0.20260217092621-db4786c77a22, v0.6.0 | MIT | `vendor/github.com/apernet/quic-go/LICENSE`, `vendor/github.com/quic-go/qpack/LICENSE.md` |
| google.golang.org/grpc (gRPC transport) | v1.85.0 | Apache-2.0 | `vendor/google.golang.org/grpc/LICENSE` |
| google.golang.org/protobuf, google.golang.org/genproto/googleapis/rpc | v1.36.12, v0.0.0-20260817212433-ac3dfec99bb1 | BSD-3-Clause, Apache-2.0 | `vendor/google.golang.org/protobuf/LICENSE`, `vendor/google.golang.org/genproto/googleapis/rpc/LICENSE` |
| github.com/miekg/dns (the core's DNS client) | v1.1.72 | BSD-3-Clause | `vendor/github.com/miekg/dns/LICENSE` |
| github.com/cloudflare/circl (ML-DSA-65 for REALITY) | v1.6.4 | BSD-3-Clause | `vendor/github.com/cloudflare/circl/LICENSE` |
| lukechampine.com/blake3, github.com/klauspost/cpuid/v2 | v1.4.1, v2.4.0 | MIT | `vendor/lukechampine.com/blake3/LICENSE`, `vendor/github.com/klauspost/cpuid/v2/LICENSE` |
| github.com/gorilla/websocket (WebSocket transport) | v1.5.4-0.20240701034025-d67f41855da4 | BSD-2-Clause | `vendor/github.com/gorilla/websocket/LICENSE` |
| github.com/pires/go-proxyproto, github.com/vishvananda/netlink (and netns), gopkg.in/yaml.v2 | v0.15.0, v1.3.1 (v0.0.5), v2.4.0 | Apache-2.0 | `vendor/github.com/pires/go-proxyproto/LICENSE`, `vendor/github.com/vishvananda/netlink/LICENSE`, `vendor/gopkg.in/yaml.v2/LICENSE` |
| github.com/ghodss/yaml, github.com/pelletier/go-toml (config loaders of the core) | v1.0.1-0.20220118164431-d8423dcdf344, v1.9.5 | MIT | `vendor/github.com/ghodss/yaml/LICENSE`, `vendor/github.com/pelletier/go-toml/LICENSE` |
| github.com/juju/ratelimit | v1.0.2 | LGPL-3.0 with a linking exception for Go programs | `vendor/github.com/juju/ratelimit/LICENSE` |
| go4.org/netipx | v0.0.0-20231129151722-fdeea329fbba | BSD-3-Clause | `vendor/go4.org/netipx/LICENSE` |

The list of Iranian address ranges in `internal/xrun/iran-cidrs.txt` is generated from RIPE NCC's public delegation statistics
(`delegated-ripencc-extended-latest`, country IR, allocated and assigned), with `internal/xrun/gen-iran-cidrs.go`. These are
registry facts, published by RIPE NCC for anyone to use.

The Windows app (`android/desktopApp`, packaged as `PTunnel-X.Y.Z.msi`) adds:

| Component | Version | License | Note |
|---|---|---|---|
| wintun.dll (prebuilt, signed, by WireGuard LLC; fetched by `scripts/fetch-wintun.sh`) | 0.14.1 | Wintun prebuilt-binaries licence | Redistributable unmodified with software that uses it through its API; the licence text ships next to the DLL (`wintun-LICENSE.txt`). Not built from source here. |
| JNA, JNA Platform (`net.java.dev.jna`) | 5.15.0 | LGPL-2.1-or-later or Apache-2.0 (dual) | Used under Apache-2.0. |
| Compose Multiplatform, Kotlin, kotlinx.coroutines, kotlinx.serialization | 1.7.3, 2.1.0, 1.9.0, 1.7.3 | Apache-2.0 | Also used by the Android app (the shared screens). |
| ZXing core | 3.5.3 | Apache-2.0 | QR codes from picture files. |
| A Java runtime (bundled by jpackage) | 17 (Temurin) | GPL-2.0 with the Classpath Exception | |

Xray-core and REALITY are used unmodified (MPL-2.0): their source is the vendored copy in this repository (`vendor/github.com/xtls/`), which satisfies the
source-availability requirement for the binaries that contain them.

MPL-2.0 is file-level: if you change files of `yamux` itself you must publish those changes under the
MPL-2.0. We changed `stream.go` (a `Reset` method and reset-on-shutdown, marked "hstun patch" in the file; described in
`third_party/yamux/PATCHES.md`), and that file stays under the MPL-2.0. It does not affect the license of the rest of hstun.
The source of the patched copy is available in this repository (`third_party/yamux`, also vendored), which satisfies the
source-availability requirement for the binaries.

The Go standard library is BSD-3-Clause (https://go.dev/LICENSE).
