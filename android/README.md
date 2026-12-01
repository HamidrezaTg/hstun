# PTunnel (Android and Windows)

The phone and PC client for hstun: Kotlin and Compose Multiplatform around the Go core in `../mobile` (Android: built into
`androidApp/libs/hstun-core.aar` with gomobile; Windows: `../desktop` built into `ptunnel-core.dll`). Plan and status:
`../docs/android-client-plan.md`. The Windows app is described in [Windows](#windows) below.

## Layout

```
android/                      Gradle root (gradle -p android ...)
  shared/                     Kotlin Multiplatform: the screens (home, profiles, import, editor, log, about),
                              the profile model, the store logic, the core interface (Android and JVM targets)
  androidApp/                 the Android app: services, VpnService, tile, Keystore store, gomobile binding,
                              string resources (also used by the desktop app), APK splits and signing
  desktopApp/                 the Windows app: Compose for Desktop, ptunnel-core.dll through JNA, DPAPI store, MSI
  fastlane/metadata/android/  store listings (F-Droid)
```

The shared screens look their strings up by Android resource name (`str("stat_carrier", ...)`): the strings live in
`androidApp/src/main/res/values*/strings.xml`, and the desktop build copies the same files in (desktop-only strings are in
`desktopApp/src/main/resources/strings/desktop/`). `:desktopApp:test` checks that every key used exists in every language, that every
language has exactly the keys of English with the same placeholders per key, and that the product names (PTunnel, hstun, VPN,
Cloudflare, SOCKS5) are kept.

- **Modes:** VPN (all apps, or only / all except chosen apps; "only" with no installed app refuses to connect) and proxy
  (SOCKS5 on 127.0.0.1 for apps that support a proxy). Proxy mode uses a new random port and a new username and password at
  every connect by default (shown on the home screen, with a copy button); a profile can fix the port and turn the password off,
  and then any app on the phone can use the proxy and learn the exit's address.
- **Leaks:** a restart or profile switch brings the new VPN interface up before the old one goes, and a failed start keeps the
  interface up (traffic dropped, and the app says so) until you connect again or disconnect. Turn on "Always-on VPN" and
  "Block connections without VPN" for PTunnel in Android's VPN settings for protection while the app is not running too.
  The Quick Settings tile asks for the unlock on the lock screen.
- **Profiles:** a pair code from the exit (`hstun-ctl user add NAME` prints it and a QR code); import by QR scan, paste, a tapped
  `hstun-pair:` link or "share" from a messenger. Profiles are encrypted with a key in the Android Keystore; backups and
  device-to-device transfer are off; the import and edit screens are kept out of screenshots (FLAG_SECURE); a list that cannot be
  decrypted is set aside, not overwritten.
- **Home:** the profile's server and mode, connect button, status (carrier, sessions, connections, DNS queries, UDP state and
  counters, uptime); a log screen.
- **Path test:** runs the core's probe and says in plain words (English, Persian, Arabic, Turkish, Russian, Chinese) whether the path works, is slow, gets cut or is
  blocked, the speeds, and one suggestion (try the chunk carrier, try another network, check the code); `mobile.ProbeSummary`.
- **Speed test:** on the Servers screen, "Speed test" in a card's menu and "Speed test all" (one server at a time, so the tests do not
  take each other's bandwidth; progress "2 of 5" and Cancel). Each test opens its own session to the exit (no tunnel needed; one that is
  up shares its bandwidth, and the screen says so), downloads and uploads up to 4 MB or 6 s per direction over the exit's probe streams
  and times the steady part, not the handshake (`mobile.SpeedTest`, `ptn_speed_test`; at most 20 s; Cancel stops it through
  `SpeedCancel`). Cards show the download and upload in Mbit/s and "Measured 5 min ago"; the last good result of each profile is kept
  in the settings and survives a restart. The old latency test is the "Ping" (card badge, "Ping all", "Test ping"). "Connect to the
  fastest" picks the highest measured download speed (equal speeds: the lower ping); results older than 30 minutes, and servers without
  one, are measured first (with progress), then it connects as before. Sorting: "Fastest first" (download speed) or "Lowest ping first";
  tap the chosen chip again for the saved order. The exit must be hstun 0.5.0 or later with probes on.
- **Languages:** Settings > Language: System default, English, فارسی, العربية, Türkçe, Русский, 中文 (Simplified), each in its own
  name; Persian and Arabic are laid out right to left. Android 13+ uses the system's per-app language (`LocaleManager`; the same list is
  under Android Settings > Apps > PTunnel > Language through `res/xml/locales_config.xml`, and the app follows a change made there);
  older Android saves the choice and puts the locale into the activity (`AppLocale`), which is recreated; notifications and the tile
  stay in the system language there. The desktop reads the chosen language's `strings.xml` over English (a missing key shows in English)
  and redraws at once. To add a language: a `values-xx/strings.xml` in both resource folders, an entry in `Languages`, `locales_config.xml`,
  `XmlStrings.valuesDir`, the desktop copy list in `desktopApp/build.gradle.kts` and the test lists.
- **Exit IP:** "Show exit location" while connected (or after every connect, if turned on in Settings): one HTTPS request to `ipwho.is` through the tunnel (address and country; falls back to `api.ipify.org`), nothing otherwise.
- **Carrier:** default (the code's), automatic (ws, then http, then chunk), or one fixed; chunk is the one that crosses Cloudflare.
- **Updates:** About has "Check for updates" and an automatic check at most once a day (a setting, on by default). It reads the
  newest `ptunnel-X.Y.Z` release from GitHub (through the tunnel when it is connected, with the tunnel's SOCKS5 and its session
  password; in VPN mode the core serves a second, internal SOCKS5 for the app alone), shows the notes and size. On Android it then
  opens the APK for the device's ABI (or the release page) in the browser, and Android's installer takes it from there: the app
  has no `REQUEST_INSTALL_PACKAGES` permission (since 0.6.2; one risk signal less for Google Play Protect), and Android refuses an
  update signed with another key. On Windows it downloads the MSI and `SHA256SUMS`, checks the SHA-256 and runs `msiexec /i` (the
  app quits). The F-Droid build (`-Pptunnel.fdroid=true`) has no update check.
- **System:** foreground notification with Disconnect, Quick Settings tile, always-on VPN, reconnect on a network change. The tile and
  the home screen take their state from the services actually running, so they are right after Android killed or restarted the app.
- **Automation (Settings):** "connect automatically" (Android: after the phone starts, only if the VPN permission was granted before;
  Windows: when PTunnel starts), "reconnect after a network change" (sessions redialled at once and again after 4, 8, 16, 32, 60 s while
  none is up; the VPN interface stays up, so traffic is dropped, not leaked), a kill switch row that opens Android's VPN settings, and
  a notification with Disconnect and Switch (next profile of the same mode). A first-run introduction is shown once.
- **Battery:** the core is polled every second only while the app is on screen (or for 30 s while connecting); otherwise every 10 s,
  and the notification is redrawn at most every 10 s.
- **UDP (0.3.0, core 0.7.0):** per profile `udp` automatic (DNS as UDP and other UDP when the exit allows it) or off (VPN mode),
  and `quic` block (default: browsers fall back to TCP, usually faster) or allow. The home screen shows "UDP on", "DNS over UDP" or
  "not offered by the server" and the flow and datagram counters; the editor says per carrier whether calls can work (ws best, chunk
  cannot carry calls).
- **Limits:** calls need the exit to have UDP on (`[socks_exit] udp = "on"`) and work best on ws; IPv6 blocked so it cannot leak.
  No servers of its own, no analytics.

## Subscriptions

A subscription is a URL that lists servers, the way v2rayNG and Hiddify use them (a 3x-ui panel's sub URL works too). Format and
parsing: `docs/subscriptions.md` in the hstun repository (`internal/sub`).

- **Add:** Servers > Subscriptions > Add (typed, pasted, a QR scan on Android or a picture of the QR on Windows), or a
  `ptunnel://import/<url-encoded URL>` or `ptunnel://import?url=<url-encoded URL>` link (Android intent filter), which only fills the
  dialog in: the app always asks before adding. The URL is downloaded once first and kept only if that worked.
- **Share lines:** a server in a subscription is a line `hstun://<pair code body>#<url-encoded name>`. Every place that takes a pair
  code takes this line too (paste, QR, `hstun://` links, files); the Share screen copies it next to the pair code.
- **Merge** (`mergeSub` in `shared/.../data/Subscriptions.kt`, unit-tested in `SubsTest`): entries are matched by key. A matched profile
  keeps its id (favourites, speed results, selection), its settings and a name the user changed; its code, server and edge
  addresses follow the subscription (edge addresses the user edited stay). New entries are added at the end, entries that are gone are
  removed. A profile that is connected when its entry disappears stays, marked "stale", and the first refresh after it was disconnected
  removes it. Profiles added by hand and those of other subscriptions are never touched. Deleting a subscription deletes its servers
  (the connected one stays as a normal profile).
- **Xray entries** (vless, vmess, trojan, ss, JSON configs) are stored as profiles of kind `xray` and run on the embedded Xray core
  (see "VLESS, VMess, Trojan, Shadowsocks" below); hysteria2, tuic and options the core cannot run stay greyed out ("not supported")
  and are skipped by the tests, the speed tests and "connect to the fastest".
- **Updates:** when the app starts, then by interval (the provider's `Profile-Update-Interval`, else 12 h; at least 1 h). Android also
  runs one periodic `JobScheduler` job (network connected, persisted over reboots; the platform API instead of WorkManager, which
  is not a dependency of the app) at the shortest interval of the subscriptions with auto update on; Windows checks every 15 minutes
  while the app runs. The fetch goes through the tunnel when it is up, else direct. A failed refresh keeps the servers and shows
  the error; it is retried after 30 minutes at the earliest.
- **Storage:** subscriptions are saved with the profiles, encrypted the same way (Keystore on Android, DPAPI on Windows), because the
  URL can hold a panel token. The screens show only the host, and Android blocks screenshots of the Subscriptions screen unless
  "Allow screenshots" is on.

## Pool mode

Settings > Pool mode (off by default: one server, as before) keeps several servers connected at once, spreads new connections over
them and moves new connections to another at once when one fails. "Servers connected at once" is 1 to 4 (default 2); the others wait
and take over when one fails or is clearly slower. It costs more data and battery than one server. The core side is `mobile/pool.go`
(`mobile/README.md`, "Pool mode"); hstun and VLESS/VMess/Trojan/Shadowsocks servers can be mixed in one pool.

- **Pools** (top of Servers; with pool mode off it offers to turn it on): the servers grouped by where they leave from ("Exit
  46.0.0.1 · Germany", the count and a badge per kind), plus "Any exit", the favourites and each subscription. "Connect pool" saves
  that choice (`poolTarget` in the settings: `any`, `exit:<ip>`, `sub:<id>`, `favs`) and connects; a connect then uses the pool, with
  the selected server (or the first of the group) giving the mode (VPN or proxy), split tunnelling, DNS and proxy port. A group by exit
  address is a "same exit IP" pool: only its servers are used, failover stays inside it, and when all are down the pool says so and
  carries nothing (it never leaves from another address). Any exit, a subscription and the favourites can leave from different addresses.
- **Find exit IPs** looks up the exit address and country of every server (`CoreApi.exitInfoFor`, `mobile.ExitInfoFor`: its own
  short-lived connection, 4 at a time, at most 30 s each) and stores them (`exits` in the settings). A running pool also learns an
  address in its first probe and moves a server whose address changed to the right group.
- **Home** shows a pool card: servers active of the wanted number, the exit address of the pool (or that the servers leave from several
  addresses, or that none is up), and each server with its state (active, connecting, finishing, down), streams and ping. The
  notification says "2 servers active".
- The speed and ping results of the servers rank them: the pool starts with the best (the app passes at most 40, best first).

Code: `shared/.../data/Pool.kt` (targets, groups, the pool JSON, `connectJson` which the Android services and the desktop `Tunnel`
connect with, `ExitFinder`), `shared/.../core/PoolState.kt` (the core's pool figures), `shared/.../ui/PoolUi.kt`; tests `PoolTest`
and `PoolRenderTest` in `desktopApp`.

## VLESS, VMess, Trojan, Shadowsocks

Besides hstun exits, a profile can be a **VLESS, VMess, Trojan or Shadowsocks** server: from a subscription (3x-ui and others), or one link
pasted, scanned (QR) or shared into the Import screen (`vless://`, `vmess://`, `trojan://`, `ss://`, also one 3x-ui JSON entry). The Go core
runs it with the embedded Xray core (`internal/xlink`, `internal/xrun`; see `docs/subscriptions.md` for the link forms and what is not
supported) as the upstream of the VPN mode, the proxy mode and the DNS answers, the same as for an hstun exit.

- **Server list:** a protocol badge (VLESS, VMess, Trojan, SS) and the transport with its security (`ws+tls`, `tcp+reality`, `grpc+tls`) in
  place of the carrier; ping, speed test, favourites, sorting and "connect to the fastest" work for both kinds together. The ping is an HTTPS
  request to `gstatic.com/generate_204` through the server, the speed test uses Cloudflare's speed endpoints (so, unlike an hstun exit's probe
  streams, it needs Cloudflare to be reachable through that server).
- **Settings > Connection > "Iran sites direct"** (default on): Iranian addresses and `.ir` names skip the proxy.
- **Edit:** name, mode, UDP, QUIC and DNS only; the carrier, edge addresses, fingerprint and padding belong to hstun exits. The home screen's
  "test the path" is hstun-only.
- **Size:** the Xray core adds about 27 MB to the native library of each ABI (about 9 MB compressed), measured with a plain `go build` of the core for android/arm64.

## Build

CI (`.github/workflows/ci.yml`, job `android`) builds the library and the APKs on every push to `main` and every pull request and keeps
them as the `ptunnel-apk` artifact (debug APK, and an unsigned release APK). Locally, with the Android SDK, NDK and Gradle 8.11:

```bash
cd ..   # repository root
export ANDROID_NDK_HOME=$ANDROID_HOME/ndk/$(cat android/fdroid/NDK_VERSION)
scripts/build-aar.sh   # gomobile from the vendored x/mobile; the same recipe as the release and F-Droid
gradle -p android :androidApp:assembleDebug
```


## Releases and signing

Tag `ptunnel-X.Y.Z` (or `ptunnel-X.Y.Z-test1` for a pre-release) to publish APKs: `.github/workflows/android-release.yml` builds the
Go library and the app and attaches `PTunnel-X.Y.Z-arm64-v8a.apk`, `-armeabi-v7a`, `-x86_64`, `-universal` (the Android ABI names; releases up to 0.5.1 have `-arm64` and `-armv7`), the Windows `PTunnel-X.Y.Z.msi`
(job `windows`) and `SHA256SUMS`, with build provenance. `X.Y.Z` must equal `versionName` in `androidApp/build.gradle.kts` (the
desktop app takes its version from there too); bump `versionCode` there with every release.

The release key is yours and never leaves the repository secrets. Create it once, keep a backup offline (without it no update can be
installed over an existing PTunnel; a lost key means every user reinstalls), then store it as four secrets:

```bash
keytool -genkeypair -v -keystore ptunnel-release.jks -alias ptunnel -keyalg RSA -keysize 4096 -validity 10000
base64 -w0 ptunnel-release.jks | gh secret set PTUNNEL_KEYSTORE_BASE64 -R HamidrezaTg/hstun
gh secret set PTUNNEL_KEY_ALIAS -R HamidrezaTg/hstun --body ptunnel
gh secret set PTUNNEL_KEYSTORE_PASSWORD -R HamidrezaTg/hstun      # asks for the value
gh secret set PTUNNEL_KEY_PASSWORD -R HamidrezaTg/hstun           # asks for the value
```

Without these secrets the workflow still publishes, but with debug-signed APKs (fine for testing; a signed release later will not install
over them). Store listings (F-Droid reads them) are in `fastlane/metadata/android/` (English and Persian); `FDROID.md` has the F-Droid recipe (`fdroid/org.ptunnel.android.yml`) and the reproducible-build notes,
`FDROID-SUBMIT.md` the steps to send it.

## Windows

PTunnel for Windows 10 and 11 (x64) uses the same screens. Differences from the phone:

- **Proxy mode (no administrator rights; the default to use):** SOCKS5 on `127.0.0.1:<port>` and an HTTP proxy on the next port,
  or, by default, both on random ports at every connect; the SOCKS5 wants the per-session username and password shown in the app
  (the HTTP proxy uses them itself and has none of its own, see `docs/security.md`). Per profile, "Use as the Windows system proxy"
  points the per-user WinINET setting (`HKCU\Software\Microsoft\Windows\CurrentVersion\Internet Settings`: `ProxyEnable`,
  `ProxyServer` = `http=127.0.0.1:H;https=127.0.0.1:H`, plus `socks=127.0.0.1:S` only when the password is off, `ProxyOverride`;
  a PAC `AutoConfigURL` is set aside and WPAD auto-detect, a flag in `Connections\DefaultConnectionSettings`, is turned off
  meanwhile) at them while connected, so Edge, Chrome and other programs that follow the system proxy go through the tunnel.
  The values from before are saved to `%APPDATA%\PTunnel\sysproxy-backup.json` first and put back on Disconnect, when the window
  closes, and at the next start after a crash. The HTTP proxy is there because Windows and Chromium read a `socks=` entry as
  SOCKS4, which the core does not speak; Firefox needs its own proxy setting (or "use system proxy settings"). `<local>` in
  `ProxyOverride` sends single-label names (intranet hosts) direct.
- **VPN mode (needs "Run as administrator"; the least tested part):** a Wintun adapter named PTunnel (`wintun.dll` ships in the
  MSI), address 10.233.0.2/30, routes 0.0.0.0/1 and 128.0.0.0/1 (IPv6 ::/1 and 8000::/1 routed in and refused, so it cannot leak),
  DNS 1.1.1.1 on the adapter, answered through the tunnel. The tunnel's own connections stay on the interface that had the default
  route when it connected (`IP_UNICAST_IF`, the Windows counterpart of Android's `protect`). Disconnect removes the adapter and its
  routes and DNS with it (they are all "active", none persistent, so a crash or a reboot leaves nothing behind). Not handled yet: a
  change of network while connected (disconnect and connect again) and per-app split. DNS on the other interfaces is blocked
  while connected with Windows Filtering Platform filters (UDP/TCP 53 and 853, except the adapter, loopback and PTunnel itself);
  they live in a dynamic session, so they go away when PTunnel stops or crashes, and if they cannot be set the VPN mode does not
  start. The packaged app ignores `PTUNNEL_NATIVE` / `-Dptunnel.native` (development only) and loads its DLLs from its install
  directory.
- **Import:** paste, or open a picture of the QR code or a text file (no camera).
- **Tray:** a system tray icon (status, Connect/Disconnect, Show, Quit); closing the window hides it there. Settings: "start minimised to the tray" and "start with Windows" (per-user Run key).
- **Profiles:** encrypted with DPAPI (`CryptProtectData`, bound to the Windows user) in `%APPDATA%\PTunnel\profiles.dpapi`.
- **Unsigned:** the MSI is not code-signed, so SmartScreen warns ("Windows protected your PC"): choose More info, Run anyway. Check
  the file against `SHA256SUMS` and the build provenance (`gh attestation verify PTunnel-X.Y.Z.msi -R HamidrezaTg/hstun`).

The core is `../desktop` (package `desktop`, the API, plus `desktop/cdll`, the C exports `ptn_*`), built with
`-buildmode=c-shared`; the app calls it through JNA. CI job `windows` (on `windows-latest`) builds the DLL, runs
`scripts/desktop-smoke.py` (loads the DLL, starts the proxy mode against a local exit from `desktop/smokeexit`, fetches through the
SOCKS5 and the HTTP proxy), runs `:desktopApp:test` against the DLL and builds the MSI (artifact `ptunnel-msi`). On Windows, with Go
1.26, MinGW gcc, JDK 17 and Gradle 8.11:

```bash
go build -buildmode=c-shared -o android/desktopApp/native/windows-x64/ptunnel-core.dll ./desktop/cdll
scripts/fetch-wintun.sh android/desktopApp/native/windows-x64
gradle -p android -Pptunnel.desktopOnly=true :desktopApp:packageMsi   # android/desktopApp/build/compose/binaries/main/msi/
```

`-Pptunnel.desktopOnly=true` (or `PTUNNEL_DESKTOP_ONLY=1`) leaves the Android modules out, so no Android SDK is needed. On Linux the
desktop app runs for development (proxy mode only, profiles in `~/.config/PTunnel/profiles.json`, mode 0600, not encrypted):

```bash
go build -buildmode=c-shared -o android/desktopApp/native/linux-x64/libptunnel-core.so ./desktop/cdll
PTUNNEL_NATIVE=$PWD/android/desktopApp/native/linux-x64 gradle -p android -Pptunnel.desktopOnly=true :desktopApp:test :desktopApp:run
```
