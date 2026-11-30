# F3: client side and device apps (hstun v0.9.0, PTunnel)

Auditor scope: `mobile/`, `internal/tun`, `internal/entry`, `internal/client`, `internal/socks5`, `desktop/`, `internal/wintun`,
`android/` (shared, androidApp, desktopApp). Read-only checkout of commit 1db4097.
Tests ran on a scratch copy (Linux, loopback only). No Android SDK and no Windows were
available, so the Kotlin and Windows code was reviewed by reading only. Findings marked "not tested" depend on how the
platform behaves, as described.

Summary: 0 critical, 1 high, 3 medium, 5 low, plus info/hardening notes.

| id | title | severity |
|---|---|---|
| F3-01 | Windows VPN mode does not stop DNS going out through the physical adapter | high (not tested) |
| F3-02 | Local SOCKS5/HTTP proxy without auth: any app or process on the device can use it and learn the exit | medium |
| F3-03 | Android VPN closes the TUN before it sets up the new one (profile switch, restart): traffic leaks in the gap | medium |
| F3-04 | A slow UDP open blocks gVisor's packet processor, so every flow stalls (proof test) | medium |
| F3-05 | Log lines include the secret ws_path / http_path (proof test) | low |
| F3-06 | Windows system proxy leaves WPAD auto-detect on, so a network PAC can take browsers around the tunnel | low (not tested) |
| F3-07 | The desktop app can load its DLLs from a folder named in an environment variable, even when elevated | low |
| F3-08 | Split "only selected apps" with no valid app sends every app through the exit | low |
| F3-09 | The Quick Settings tile can turn the VPN off from the lock screen | low |

---

## F3-01 Windows VPN mode does not stop DNS going out through the physical adapter

- **Severity:** high. In a censorship tool, sending the visited domain names to the ISP or LAN resolver in clear defeats much
  of the point of the VPN mode. The censor's poisoned answers can also win the race and break sites. Not tested on Windows:
  this is how the Windows DNS client is documented and known to behave, and it is why WireGuard for Windows and OpenVPN
  (`block-outside-dns`) add WFP filters.
- **Where:** `internal/wintun/wintun_windows.go:71-83` (`Open`). The only DNS step is `set dnsservers` on the Wintun adapter
  (line 76), plus interface metric 1. Nothing blocks UDP/TCP 53 on the other interfaces, and their DNS servers stay
  configured.
- **Preconditions:** Windows VPN mode, with a physical adapter that has its own DNS server. The usual case is a home router
  (`192.168.x.1`), which is on-link, so its more specific route takes it past `0.0.0.0/1` and `128.0.0.0/1`.
- **Impact:** Windows 8 and later resolve names on several interfaces ("smart multi-homed name resolution"). They query the
  other adapters' servers in parallel, or after a short timeout on the preferred one. Those queries reach the router, and
  from there the ISP resolver, outside the tunnel. The censor's resolver sees the user's domain names. Its poisoned answers
  (for example the `10.10.34.x` block page) can be the first answer, and the app then connects to that address, through the
  tunnel. The DNS name of the exit is also visible, but that is by design.
- **Proof:** a trace. The routes are only `0.0.0.0/1`, `128.0.0.0/1` and `::/1`, `8000::/1`. The on-link LAN routes (/24) win
  for the router's DNS address. No WFP filter or NRPT rule exists anywhere in the code (`grep -ri "wfp\|nrpt\|FwpmFilter"`
  finds nothing).
- **Fix:** while connected, add WFP filters that block outbound port 53 (UDP and TCP) on every interface except the Wintun
  one, as WireGuard's `firewall` package does. Allow the tunnel's own bootstrap resolver sockets by app ID or by the bound
  interface plus the configured bootstrap IPs. Alternatively, add an NRPT rule `.` pointing at `1.1.1.1` and set
  `DisableSmartNameResolution`. Either must also be removed on Stop and after a crash (WFP dynamic sessions do this by
  themselves).

## F3-02 Local SOCKS5/HTTP proxy without auth: any app or process on the device can use it and learn the exit

- **Severity:** medium. It needs another app on the device (or another process or user on the PC), but that is the realistic
  threat in the target countries: apps that probe localhost ports for proxies are a known pattern there. The impact is
  that the exit is exposed and can be blocked for every user of that exit.
- **Where:** `internal/socks5/socks5.go:68-80` (only method 0, "no auth", is accepted). `internal/entry/entry.go:133-173`
  serves any local caller. `desktop/httpproxy.go` has no auth. Android proxy mode uses `127.0.0.1:<proxyPort>`, default
  10808 (`shared/.../data/Profile.kt`, `coreJson`). The desktop app uses that port and the next one for HTTP.
  `config.go:388` only enforces that the proxy binds to loopback.
- **Preconditions:** proxy mode is running (on Android, or on Windows with or without the system proxy). The attacker is any
  installed app with the INTERNET permission (Android), or any local process, including other logged-in users' processes
  (Windows). The VPN mode does not open a listener.
- **Impact:**
  1. Detection: a connect to `127.0.0.1:10808`, then the greeting `05 01 00` and the reply `05 00`, shows that a tunnel
     client is running.
  2. Exit discovery: the attacker can CONNECT through the proxy to its own server, or to `api.ipify.org`, and gets the
     exit's public IP. It can report that IP, and with it every user of that exit gets blocked.
  3. Bypass of the user's intent: apps that the user kept out of the tunnel (Android split tunnelling applies only to
     VPN mode) can still use the tunnel, its quota and the exit's identity.
  4. UDP ASSOCIATE (`internal/entry/udp.go:101-174`): the relay accepts the control connection's IP and then locks to the
     first sender's port (when the client named port 0). On loopback every local app has that IP, so a local app that
     sprays the relay's port range can win the race. It then takes the victim app's association: its datagrams pass, the
     victim's are denied, and the replies go to the attacker.
- **Proof:** a trace. `readCommand` accepts any client that offers method 0, and nothing checks the peer process or user.
  A plain `nc 127.0.0.1 10808` with `printf '\x05\x01\x00'` gets `\x05\x00`.
- **Fix:** generate random per-profile credentials and require RFC 1929 username/password auth on the SOCKS5 listener and
  Proxy-Authorization on the HTTP proxy. Show them in the app for the apps the user sets up. Chromium does not do SOCKS
  auth, so on Windows keep the system-proxy HTTP path and also check the owner of the connecting socket:
  `GetExtendedTcpTable` gives the owning PID, so reject other users' SIDs. Use a random port by default rather than the
  well-known 10808/10809, and lock the UDP relay to the port the control connection names, or to the first datagram that
  carries a per-association token. Document the remaining risk ("any app on this phone can use proxy mode").

## F3-03 Android VPN closes the TUN before it sets up the new one: traffic leaks in the gap

- **Severity:** medium. It is a short leak, but it happens exactly when every app reconnects (all TCP connections were
  just reset). DNS to `1.1.1.1:53` then goes out in clear on the physical network.
- **Where:** `android/androidApp/src/main/java/org/ptunnel/android/vpn/PTunnelVpnService.kt:68-84`. `connect()` first calls
  `stopCore()` (line 70). That runs `Core.stop()`, which waits up to 5 s for the sessions (`mobile/run.go` `Stop`), then
  `tun?.close()` (line 138). Only after that does it run `Builder()...establish()` (line 84).
- **Preconditions:** the service gets `onStartCommand` while it is already running. That happens on a profile switch while
  connected, on Connect pressed again from the tile, on a sticky restart, or on an always-on restart. It also happens when
  the start fails: the catch block (line 94) closes the TUN and the service stays in FAILED, with no VPN.
- **Impact:** between `tun.close()` and `establish()`, Android has no VPN for this app, so all apps use the default network
  directly, unless the user turned on "Block connections without VPN". In the failure case this lasts until the user
  notices.
- **Proof:** a trace of the lines above. Android's `VpnService.Builder.establish()` docs say that calling it again replaces
  the old interface seamlessly. The code gives that up by closing first.
- **Fix:** build and `establish()` the new interface first, start the core on the new fd, and only then stop the old core
  and close the old fd. To keep the TUN up while restarting the core, the core's Stop must leave the fd alone, which it
  already does. On start failure keep a blackhole TUN up (or `stopSelf()` and tell the user loudly). Recommend
  "Always-on VPN" with "Block connections without VPN" in the app and the README.

## F3-04 A slow UDP open blocks the packet processor, so every flow stalls

- **Severity:** medium (availability). This is not a confidentiality issue, but it is easy to trigger: an app that sends
  UDP to many new destinations while the tunnel is slow (the chunk carrier over a CDN, or a congested path) freezes TCP
  for the whole device. A hostile or broken exit that stops ACKing yamux SYNs does the same.
- **Where:** `internal/tun/tun.go:150` registers `udp.NewForwarder(s, t.udp).HandlePacket`. gVisor calls the handler
  inline in the packet processor goroutine
  (`vendor/gvisor.dev/gvisor/pkg/tcpip/transport/udp/forwarder.go`, `HandlePacket`). Unlike the TCP forwarder, it does not
  start a goroutine. `t.udp` then calls `t.cfg.OpenUDP` synchronously with a 10 s timeout (`tun.go:301-303`). That calls
  `Hub.OpenUDP`, which runs `yamux.OpenStream()` and blocks when 64 SYNs are pending (`AcceptBacklog = 64`,
  `internal/mux/mux.go:37`), plus `WriteOpen` with a 10 s write deadline. The fdbased endpoint has GOMAXPROCS processors,
  picked by flow hash. On Windows (`internal/tun/device.go`, channel endpoint, one `inbound` goroutine) there is a single
  path, so one slow open stalls everything. Only the realtime path (`udpRealtime`) was moved off the handler.
- **Preconditions:** the exit carries UDP (`udp = on`), `OpenUDP` is slow, and a local app opens several UDP flows.
- **Proof:** `internal/tun/audit_f3_test.go` (in a scratch copy; the regression tests in the tree replace it) `TestAuditSlowUDPOpenStallsWholeStack`. A fake
  `OpenUDP` takes 4 s, the device sends one datagram on each of 64 new UDP flows, and then a TCP connect follows. The result
  was `TCP connect took 3.900712484s ... CONFIRMED: TCP handshake stalled`. With a single UDP flow, only the flows that hash
  to the same processor stall (1 ms in that run).
- **Fix:** handle new non-DNS UDP flows like `udpRealtime`: create the endpoint at once, return true, open the association
  in a goroutine, and close the endpoint if that fails. Bound the number of pending opens, for example with a semaphore,
  and drop new flows (ICMP unreachable) above it.

## F3-05 Log lines include the secret ws_path / http_path

- **Severity:** low. The path is not the authentication secret, but the code and the docs treat it as a secret: the
  cookies are named from it and the decoy hides the server behind it. The server name plus the path lets a censor confirm
  an hstun exit with one probe. The logs are meant to be copied (the "Copy log" button, `shared/.../ui/Logs.kt:29`) and
  shared for support.
- **Where:** `internal/client/client.go:431` logs `err=errString(err)`. On a dial failure that is a `*url.Error`, which
  carries the full URL, from `coder/websocket` (`ws.go`, `"wss://"+o.Server+o.WSPath`) and from `httpmode.post`
  (`base := "https://" + o.Server + o.HTTPPath`).
- **Preconditions:** any failed dial (common on blocked paths), and the user shares the log.
- **Proof:** `mobile/audit_f3_test.go` (in a scratch copy; the regression tests in the tree replace it) `TestAuditDialErrorsLogSecretPath` printed:
  - `WARN session ended slot=0 carrier=ws reason=dial-failed ... err=failed to WebSocket dial: failed to send handshake request: Get "https://127.0.0.1:45169/WSSECRET0123": ...`
  - `WARN session ended ... carrier=http ... err=hello: Post "https://127.0.0.1:34939/HTTPSECRET0123/o": ...`
- **Fix:** unwrap `*url.Error` and log only `Op` and the inner `Err`, or replace the path with `/…` in `errString`. Also on
  Android set `ClipDescription.EXTRA_IS_SENSITIVE` when copying the log (see hardening).

## F3-06 Windows system proxy leaves WPAD auto-detect on

- **Severity:** low (not tested). WinINET tries auto-detect (WPAD) first, then the AutoConfigURL, then the manual proxy.
  PTunnel removes `AutoConfigURL` while it is on, so it knows a PAC wins over the manual proxy, but it leaves "Automatically
  detect settings" alone. That flag is in the `Connections\DefaultConnectionSettings` blob and is on by default.
- **Where:** `desktop/sysproxy.go:72-86`, `desktop/sysproxy_windows.go` (`write`).
- **Preconditions:** proxy mode with the system proxy, on a network that serves WPAD (DHCP option 252 or a `wpad.<domain>`
  DNS name). A hostile LAN or ISP could do this.
- **Impact:** browsers follow the network's PAC (DIRECT, or the attacker's proxy) instead of PTunnel, without telling the
  user. Also, `<local>` in `ProxyOverride` (`sysproxy.go:55`) sends single-label names direct, which is expected but not
  documented.
- **Fix:** clear the auto-detect bit in `DefaultConnectionSettings` while connected, keeping it in the backup, or document
  the limit. Restore it with the rest.

## F3-07 The desktop app can load its DLLs from a folder named in an environment variable, even when elevated

- **Severity:** low. UAC is not a strict security boundary, but VPN mode tells users to "Run as administrator" the whole
  JVM app.
- **Where:** `android/desktopApp/src/main/kotlin/org/ptunnel/desktop/NativeCore.kt:42-48`. `nativeDir` is the
  `-Dptunnel.native` property, else the `PTUNNEL_NATIVE` environment variable, and only then the packaged
  `compose.application.resources.dir`. `ptunnel-core.dll` is loaded from there, and `wintun.dll` is passed to
  `LoadLibraryEx(..., LOAD_WITH_ALTERED_SEARCH_PATH)` (`internal/wintun/wintun_windows.go:40`).
- **Preconditions:** malware that runs as the same, non-elevated user sets `PTUNNEL_NATIVE` in the user environment
  (`HKCU\Environment`). The user later starts PTunnel elevated for VPN mode.
- **Impact:** the elevated process loads the attacker's DLL, so the malware gains admin.
- **Fix:** in packaged builds, ignore the property and the environment variable (or honour them only when
  `compose.application.resources.dir` is missing), and never when the process is elevated. The rest of the DLL loading is
  sound: the MSI is per-machine (`perUserInstall = false`, Program Files), and the vendored wintun loads with
  `LOAD_LIBRARY_SEARCH_APPLICATION_DIR|SYSTEM32`.

## F3-08 Split "only selected apps" with no valid app sends every app through the exit

- **Severity:** low (privacy towards the exit, against what the user chose).
- **Where:** `PTunnelVpnService.kt:80`. Each `addAllowedApplication` is wrapped in `runCatching`. If the set is empty
  (the UI allows ONLY_SELECTED with 0 apps), or every chosen package has been uninstalled, the Builder has no allowed list,
  and Android then routes **all** apps into the VPN.
- **Impact:** apps the user deliberately kept away from the exit (banking, work apps) go through the exit, which sees all
  their traffic.
- **Fix:** if no allowed application was added, refuse to start (or block) and say why. Log the packages that failed.

## F3-09 The Quick Settings tile can turn the VPN off from the lock screen

- **Severity:** low (needs physical access to the locked phone).
- **Where:** `android/androidApp/src/main/java/org/ptunnel/android/vpn/ToggleTileService.kt:68-91`. `onClick` stops or starts
  the tunnel without `isLocked()` / `unlockAndRun`.
- **Impact:** someone holding the locked phone can disconnect it, so later traffic goes out in clear. They can also connect
  it, revealing tunnel use to a network observer.
- **Fix:** wrap the action in `unlockAndRun { ... }` when `isLocked`.

---

## Hardening (not vulnerabilities)

- **DNS rebinding by the exit:** the exit's DNS answers are passed on unfiltered. A hostile exit, or the resolver it
  reaches, can answer `127.0.0.1` or LAN addresses. On Windows VPN mode, on-link LAN routes go direct, so a web page can
  reach the user's router. On Android, loopback services can be reached. Consider dropping A records in
  loopback/private/link-local ranges from tunnel answers (with a per-profile opt-out).
- **Android profile store:** `Store.load` (`shared/.../data/Store.kt`) turns a decrypt failure into an empty list. The next
  `upsert` then overwrites the blob, so the profiles are lost for good (for example after a Keystore reset). Keep the old
  blob, or refuse to save until the user confirms.
- **Clipboard and screens:** the copied log and pasted codes stay on the clipboard. Set `EXTRA_IS_SENSITIVE` on copies and
  offer to clear the clipboard after import. Set `FLAG_SECURE` on the import and edit screens (the pair code shows in the
  Recents thumbnail).
- **Import from links:** a tapped `hstun-pair:` link fills in the import screen, and Save also selects the new profile
  (`Profiles.kt:127-129`). Always-on and the tile then use it. Show the server, TLS mode and connect list clearly, and do
  not auto-select when a profile already exists.
- **Android 12+ device-to-device transfer** is not disabled by `allowBackup=false`. This is harmless here, because the
  Keystore key does not move, but add `dataExtractionRules` that exclude `shared_prefs/ptunnel.xml` for clarity.
- **Network callback:** `watchNetwork` uses `registerNetworkCallback` (all networks), not
  `registerDefaultNetworkCallback`. With Wi-Fi and mobile both up, it calls `setUnderlyingNetworks` with whichever came
  last and reconnects without need.
- **Windows VPN:** `PhysicalIndex` is read once at start. After a network change, the bound index can be stale (this fails
  closed). `desktop.Probe`/`ScanEdges` run without a protector, so in VPN mode they measure the tunnel itself.
- **Windows `Bind`:** it tries `IP_UNICAST_IF` first on every socket. On a dual-stack AF_INET6 socket (an exit reached
  over IPv6) this may succeed and leave IPv6 traffic unbound. The tunnel would then loop into its own adapter and fail
  closed. Pick the option by the socket's family (`getsockname`). Not tested.
- **TCP forwarder** (max 1024 in flight, 25 s dial): a local app that floods SYNs to unreachable targets can hold all
  slots. Lower the dial timeout, or cap in-flight opens per source.

## Checked and found sound

- **IPv6:** the TUN refuses IPv6 TCP with an RST (`tun.go:207-211`) and drops IPv6 UDP except port 53. Port 53 to any
  address, including IPv6, is answered through the tunnel (`tun.go:263-277`). Android routes `::/0` into the TUN. Windows
  routes `::/1` and `8000::/1` (best effort, see the Bind note).
- **Protect / fail-closed:** if `Protect` returns false, the dial fails (`mobile.go` `dialHooks`). The bootstrap resolvers
  are dialed with the same protected Control. While sessions are down, the TUN stays up and connections are refused
  rather than leaked. `TestAFailingProtectorKeepsTheTunnelDown` exists.
- **Listener binding:** `config.validate` requires a literal loopback address for SOCKS (unless `allow_public`) and for
  admin. The app always passes `127.0.0.1:port`.
- **Pair codes:** `pair.Parse` / `Validate` restrict carrier, TLS (`system` or `spki` only, verification can never be
  turned off), path prefix, secret length, user token and connect `host:port`. The connect list is capped at 32.
  `ScanEdges` rejects CIDR blocks wider than /24 and more than `maxScan` addresses, and a code's connect entry with `/` in
  it fails `ParsePrefix`. `ParsePair` returns no secret. A link or SEND intent only fills in the import screen. Nothing is
  saved or connected without the user.
- **Android components:** VpnService is `exported=false` and needs `BIND_VPN_SERVICE`. ProxyService is not exported. The
  tile needs `BIND_QUICK_SETTINGS_TILE`. MainActivity's exported filters only reach the import screen. There is no
  `allowBypass`. `allowBackup=false`. Profiles are encrypted with AES-256-GCM using a Keystore key that never leaves it,
  with a random IV. There is no `android.util.Log` / logcat output of secrets.
- **Logs:** apart from F3-05, there is no key, pair code or token in the core's log lines or in the Kotlin error messages
  (config/pair error strings do not echo the secret).
- **Hostile exit vs device:** UDP frames are length-capped (u16) and queues are bounded (dgram). DNS-over-TCP reads a u16
  length (at most 64 KB). `ExitIP` reads at most 128 bytes and checks that the answer is an IP. Realtime maps are capped at
  256. The exit sees and can change all traffic, by design. Apart from F3-04 (stalling) and the rebinding note, I found no
  way for it to attack the device itself.
- **C API / JNA:** every `char*` return is `C.CString`, and `NativeCore.take` frees it with `ptn_free` in `finally`. JNA
  copies the String arguments, and Go copies them with `C.GoString`. There are no double frees or leaks on the error paths.
- **Windows changes:** routes are `store=active` and go away with the adapter. A leftover adapter carrying the default
  route is detected (`PhysicalIndex`). netsh arguments come from a fixed adapter name, and names with spaces or quotes are
  refused. A missing elevation is checked and reported. The system-proxy backup is written 0600 in `%APPDATA%\PTunnel`
  before any change, the oldest backup is kept, and it is restored on disconnect and at the next start after a crash. An
  unreadable backup turns the proxy off. DPAPI is user-bound, and the profile file is written atomically.
- **HTTP proxy:** it rejects origin-form requests (so a web page cannot use it as a plain server) and strips
  `Proxy-Authorization` / `Proxy-Connection`. Each request goes through the core's SOCKS5, so the tunnel's rules apply.

## Could not check

- Anything that needs a real device: Android `VpnService` routing and leak behaviour (F3-03 is from code and the docs),
  QR scanning, the tile on the lock screen, Keystore behaviour after OS updates.
- Windows: the DNS client's parallel queries (F3-01), WPAD precedence (F3-06), `IP_UNICAST_IF` on dual-stack sockets,
  Wintun adapter removal after a crash. All were reviewed from code and platform documentation only.
- The gomobile-generated Java glue and the release build (R8 rules), since the AAR is not committed.
