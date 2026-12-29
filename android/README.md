# PTunnel (Android and Windows)

The phone and PC client for hstun: Kotlin and Compose Multiplatform around the Go core in `../mobile` (Android: built into
`androidApp/libs/hstun-core.aar` with gomobile; Windows: `../desktop` built into `ptunnel-core.dll`). Plan and status:
`../docs/android-client-plan.md`. The Windows app is described in [Windows](#windows) below.

## Layout

```
android/                      Gradle root (gradle -p android ...)
  shared/                     Kotlin Multiplatform: the screens (home, servers, add sheet, settings pages, about, editor, log),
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

- **Modes:** the mode is an app-wide setting (Home > Quick settings, or Settings > Connection; the profile editor no longer has it, and the proxy port and password and the split tunnelling moved there too: Settings > Advanced and Connection; the first start of this version takes them from the selected profile, and `Store.syncGlobals` copies them into every profile, which is what the services read). VPN (all apps, or only / all except chosen apps; "only" with no installed app refuses to connect) and proxy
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
- **Home (one screen, no scrolling on 360 x 780 dp):** top bar with "+" (the add sheet); the subscription card (name, usage bar, days left, refresh; tap the name for the list of
  subscriptions and "My servers"; hidden without subscriptions); the connect button with one status line ("Tap to connect", "Connecting…",
  "Connected · 34 ms") and an (i) that opens the technical details (carrier, sessions, connections, DNS queries, UDP counters, the proxy to
  copy, the live speed (down and up, updated every second, with a graph of the last minute), the data moved, "Test the path"); while connected one row with the live speed and the exit ("🇩🇪 Germany", looked up on a tap, or after every
  connect if turned on); the selected server (flag, name, "hstun · ws"; for a server with several paths its name and the path in use); and "Quick settings"
  (the mode; a change reconnects a running tunnel). The pool rows and cards are hidden in this version (`Features.POOL`, see "Pool mode in this version").
- **Connect races the paths (a server with several paths):** the connect button does not try one path and then the next. It takes the best
  three (`PathRace.candidates`: the saved order ranked by ping and speed, the path that worked on this network first, paths whose ping
  failed left out while others passed; a pinned path is alone), and the core's `mobile.RacePaths` starts one carrier handshake plus one
  echo for each, 250 ms apart (the next one at once when every earlier one failed). The first that passes wins and the others are closed
  before the tunnel starts; with no winner the first candidate is started and the path failover takes over as before. A path that stayed
  connected for 60 s is remembered for the network (`NetworkId`), at most 8 networks for 30 days (Settings `bestPaths`: ids only).
- **Backup subscription URLs:** a response's `PTunnel-Mirrors` header (absolute https URLs, at most 5) is kept with the subscription
  (encrypted like its URL). When the main URL does not answer, a refresh tries the mirrors in order; the main URL's answer stays the
  authority for the list.
- **Add (the "+" buttons):** one sheet takes a subscription URL (a confirm step shows its title and server count first), an hstun pair code or
  `hstun://` line, several lines at once, a base64 blob, a QR scan (Android),
  the clipboard, or a file (picture of a QR code or a text file). `parseAddInput` sorts the text; `addServers` adds the servers.
- **Path test:** runs the core's probe and says in plain words (English, Persian, Arabic, Turkish, Russian, Chinese) whether the path works, is slow, gets cut or is
  blocked, the speeds, and one suggestion (try the chunk carrier, try another network, check the code); `mobile.ProbeSummary`.
- **Servers:** an app bar (search, add, sort by ping, speed or name, and a menu: Ping all, Speed test, Test again, Update subscriptions, Connect to the fastest), a tab row of groups (All, My servers, one per subscription with its usage and expiry), and compact rows (flag of the exit country, name, "hstun · ws", ping, last download speed; long press or the row's menu: test, edit, share, favourite, delete). A server with several paths is one row ("Helsinki · 3 paths") that expands to its paths (see "Several paths to one server").
- **Speed test:** "Ping all" pings every server and path (cheap, nothing is downloaded). "Speed test" measures only the N lowest-ping paths that
  answered (Settings > Advanced > "Speed test servers", 1 to 20, default 5; paths never pinged are pinged first), each with at most
  "Data per speed test" (1, 2, 5, 10, 20 or 50 MB, default 5) in both directions together: the app puts `speed_bytes` in the profile JSON and
  the core asks the exit's probe stream for half of it down and sends half up (`mobile.SpeedTest`, `client.SpeedOptions.Bytes`). A path with a speed
  result younger than 48 hours is skipped (it still takes one of the N places); "Test again" in the menu measures them anyway. The row menu's
  "Speed test" tests that row (all paths of a server with several) whatever the age. One test at a time, so the tests do not take each other's
  bandwidth; progress "2 of 5" and Cancel (`SpeedCancel`). Each test opens its own session to the exit (no tunnel needed; one that is up
  shares its bandwidth), times the steady part, not the handshake (`ptn_speed_test`; at most 20 s). Rows show the download in Mbit/s; the last
  good result of each profile is kept in the settings and survives a restart. "Connect to the fastest" runs the same speed test first (pings
  the unpinged paths, tests the lowest-ping ones without a fresh result), then picks the highest measured download speed (equal speeds: the
  lower ping) and connects. Sorting: "Fastest first" (download speed) or "Lowest ping first"; tap the chosen chip again for the saved order.
  The exit must be hstun 0.5.0 or later with probes on.
- **Languages:** Settings > Language: System default, English, فارسی, العربية, Türkçe, Русский, 中文 (Simplified), each in its own
  name; Persian and Arabic are laid out right to left. Android 13+ uses the system's per-app language (`LocaleManager`; the same list is
  under Android Settings > Apps > PTunnel > Language through `res/xml/locales_config.xml`, and the app follows a change made there);
  older Android saves the choice and puts the locale into the activity (`AppLocale`), which is recreated; notifications and the tile
  stay in the system language there. The desktop reads the chosen language's `strings.xml` over English (a missing key shows in English)
  and redraws at once. To add a language: a `values-xx/strings.xml` in both resource folders, an entry in `Languages`, `locales_config.xml`,
  `XmlStrings.valuesDir`, the desktop copy list in `desktopApp/build.gradle.kts` and the test lists.
- **Exit IP:** "Show exit location" while connected (or after every connect, if turned on in Settings): one HTTPS request to `ipwho.is` through the tunnel (address and country; falls back to `api.ipify.org`), nothing otherwise.
- **Carrier:** default (the code's), automatic (ws, then http, then chunk), or one fixed; chunk is the one that crosses Cloudflare.
- **Updates:** Settings > About has "Check for updates" (the answer is "You have the latest version" with no link, or the new version with the notes, "Open release page" and the download) and an automatic check at most once a day (a setting, on by default). It reads the
  newest `ptunnel-X.Y.Z` release from GitHub (through the tunnel when it is connected, with the tunnel's SOCKS5 and its session
  password; in VPN mode the core serves a second, internal SOCKS5 for the app alone), shows the notes and size. On Android it then
  opens the APK for the device's ABI (or the release page) in the browser, and Android's installer takes it from there: the app
  has no `REQUEST_INSTALL_PACKAGES` permission (since 0.6.2; one risk signal less for Google Play Protect), and Android refuses an
  update signed with another key. On Windows it downloads the MSI and `SHA256SUMS`, checks the SHA-256 and runs `msiexec /i` (the
  app quits). The F-Droid build (`-Pptunnel.fdroid=true`) has no update check.
- **System:** foreground notification with Disconnect, Quick Settings tile, always-on VPN, reconnect on a network change. The tile and
  the home screen take their state from the services actually running, so they are right after Android killed or restarted the app.
- **Settings:** General (language, theme, dynamic colour, show exit, screenshots), Connection (mode, connect on start, reconnect, "Block internet when disconnected" (a row that opens Android's VPN settings), split tunnelling), Advanced (speed test servers, data per speed test, local proxy port and password), Logs, About (version, updates, source code, licences, report a problem). Rows have a short title and one short line; the longer explanation is behind their (i) icon.
- **Automation (Settings):** "connect automatically" (Android: after the phone starts, only if the VPN permission was granted before;
  Windows: when PTunnel starts), "reconnect after a network change" (sessions redialled at once and again after 4, 8, 16, 32, 60 s while
  none is up; the VPN interface stays up, so traffic is dropped, not leaked), the "Block internet when disconnected" row that opens Android's VPN settings, and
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

A subscription is a URL that lists hstun servers (one line per path). PTunnel only runs hstun: a subscription with any other kind of link
(vless://, vmess://, trojan://, ss://, JSON configs) is refused with "This subscription has links PTunnel can't use. Ask for the PTunnel
(hstun) link." (a typed `ForeignSubscriptionException`; in the add sheet it is the error under the field, on a refresh it is the
subscription's last error and the old servers stay). Format and parsing: `docs/subscriptions.md` in the hstun repository (`internal/sub`).

- **Add:** the "+" sheet (typed, pasted, a QR scan on Android or a picture of the QR on Windows), or a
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
- **Updates:** when the app starts, then by interval (the provider's `Profile-Update-Interval`, else 12 h; at least 1 h). Android also
  runs one periodic `JobScheduler` job (network connected, persisted over reboots; the platform API instead of WorkManager, which
  is not a dependency of the app) at the shortest interval of the subscriptions with auto update on; Windows checks every 15 minutes
  while the app runs. The fetch goes through the tunnel when it is up, else direct. A failed refresh keeps the servers and shows
  the error; it is retried after 30 minutes at the earliest.
- **Saved profiles of other kinds:** profiles of kind `xray` saved by 0.9.x are dropped when the profile list is loaded (one line in the log).
- **Storage:** subscriptions are saved with the profiles, encrypted the same way (Keystore on Android, DPAPI on Windows), because the
  URL can hold a panel token. The screens show only the host, and Android blocks screenshots of the Subscriptions screen unless
  "Allow screenshots" is on.

## Pool mode

Pool mode (off by default: one server, as before) keeps several servers connected at once, spreads new connections over
them and moves new connections to another at once when one fails. "Servers connected at once" is 1 to 4 (default 2); the others wait
and take over when one fails or is clearly slower. It costs more data and battery than one server. The core side is `mobile/pool.go`
(`mobile/README.md`, "Pool mode"); a pool is made of hstun servers.

- **Pools** are by exit country, not exit address. Pool mode is switched in Quick settings or Settings > Connection; the pool card at the top of
  Servers shows "N / M active · K down" while connected, the "Top N" size, the source (a country, all servers, the favourites or a subscription;
  `poolTarget` in the settings: `any`, `country:<CC>`, `sub:<id>`, `favs`; an old `exit:<ip>` becomes `any`) and "Test again". A country pool uses only
  servers whose exit is in that country (`exit_country` in the core's pool spec): failover stays inside it, and when all are down the pool says so.
  Pool servers that wait are dimmed with a moon on the Servers screen.
- **Find exit countries** (Servers menu) looks up the exit address and country of every server (`CoreApi.exitInfoFor`, `mobile.ExitInfoFor`: its own
  short-lived connection, 4 at a time, at most 30 s each) and stores them (`exits` in the settings). A running pool also learns an
  exit it saw itself.
- The speed and ping results of the servers rank them: the pool starts with the best (the app passes at most 40, best first).

Code: `shared/.../data/Pool.kt` (targets, groups, the pool JSON, `connectJson` which the Android services and the desktop `Tunnel`
connect with, `ExitFinder`), `shared/.../core/PoolState.kt` (the core's pool figures), `shared/.../ui/PoolUi.kt`; tests `PoolTest`
and `PoolRenderTest` in `desktopApp`.

## Iranian sites direct, announcements, ping after refresh, share the app
- **Sites of one country direct** (Settings > Connection, VPN mode, off by default; core profile field `bypass = "<code>"`, the code is
  one of `internal/geo` Codes: ir, cn, ru, by, tr, pk, sa, ae, eg): TCP to an address registered to the chosen country goes out of the
  physical network instead of the tunnel, and so do the DNS queries of the country's names (its top-level domains plus a short list of
  well-known domestic sites, `internal/geo/data/<cc>.names`), answered by the profile's `direct_dns` or bootstrap resolvers, else the
  country's own (`regions.go`: AliDNS for China, Yandex for Russia); the addresses such an answer carries are direct for a few minutes
  too, so a site on a CDN address is still reached from your own line. Banks and local services then see your real address and run at
  full speed. The address lists are `internal/geo/data/<cc>.txt` (the five registries' delegation files, shipped in the app;
  `scripts/gen-geo-ranges.sh` rebuilds them, add a country there and in `regions.go`). Off = everything goes through the tunnel. UDP, IPv6
  and proxy mode are not covered. Choose the country you are in. The 0.12.0 switch becomes "Iran" when the settings are read.
- **Announcement:** a subscription response may carry `Announce: base64:<text>` (or plain text, at most 280 characters) and
  `Announce-Url`; the home screen shows it under the subscription's name and a tap opens the page. hsub sets it with `announce` and
  `announce_url` in its config.
- **Ping and country after refresh** (Settings > Advanced, on by default): when a refresh brings servers without a ping result, they are
  pinged in the background (four at a time; no data, no tunnel) so the list can be sorted by ping at once; then the ones with no known
  exit country are looked up (`ExitFinder`, one short connection through each) so their flag shows without connecting.
- **Share the app** (Android, About): the installed APK goes to the share sheet (Bluetooth, a messenger, nearby share) through a
  FileProvider on `cache/apk`, for when stores and downloads do not work. A phone with another CPU needs the universal APK.

## Several paths to one server

A subscription can list the same server and user several times, each line a **path**: another carrier (ws, http, chunk), another server
address (direct or a Cloudflare hostname) or other edge addresses. The core gives every line a `group` (`pair.Code.GroupID`: a hash of the
secret and the user token), the profile keeps it, and `groupServers` (`shared/.../data/Paths.kt`) groups the profiles with the same group (hand-added
lines and subscription lines of one exit and user are one server).

- **List:** a group with several paths is one row, "Helsinki · 3 paths" (the name is what the paths' names share), with the path a connect would
  use under it and that path's ping and speed; the arrow expands the paths (carrier and host, ping, speed). A group with one path looks like
  any server.
- **Best path:** `rankPaths`: the lowest ping that passed, pings in the same 10 ms step ordered by download speed, then the saved order. Tapping
  the row connects with the pinned path, else the best one (`Store.chooseGroup`).
- **Pin:** tapping a path pins it (`Store.choosePath`, `pinnedPaths` in the settings); the app never switches away from a pinned path. The row's menu
  has "Choose the path automatically" to unpin.
- **Automatic switch** (`PathFailover`, called by `CoreState` on every status change, so it also works with the app in the background; the services
  and the desktop `Tunnel` set `Switcher.fallback` to restart the tunnel): if the first connect fails, or the session drops and does not come back
  within 15 s, the tunnel restarts on the next best path that was not tried yet (`Store.switchPath`, log line "Switched to http path"). Each path is
  tried once per outage; when all were tried it waits for a connect or the user. Unit-tested in `PathsTest`.

## Cloudflare edge check

For a path that goes through Cloudflare (its code has `connect` edges, or `mobile.CFScan(..., "check")` finds the server name resolving into
Cloudflare's published ranges) the app keeps a list of edge addresses that work from the network the device is on, and uses it as the path's
connect list (`Profile.coreJson`). A TLS handshake is not proof, so an edge counts as good only when something real went through it
(`shared/.../data/EdgeScan.kt`, `EdgeScanner.kt`; tests `EdgesTest`):

1. **Live traffic:** the core counts the bytes per connect edge (`edges` in `Stats()`); the stored best edge that carried 5 MB at an average of
   at least 1 Mbit/s over the seconds it was active is verified, no test.
2. **Scheduled check** (Settings > Advanced > "Cloudflare IP scan": Off, 24 h, 48 h; default 24 h; while the app is open) of a path not verified in
   that period: a speed test through the best stored edge (capped by "Data per speed test"; a pass is down and up both above 1 Mbit/s,
   `EdgePass.MIN_MBIT`), then through the second one. If one passes, that is all.
3. **Only if both fail:** handshake-rank the remaining stored edges and speed-test the best; if none passes, discovery (`mobile.CFScan "scan"`:
   handshake scan of the path's own and stored edges plus 100 random addresses from `internal/cfedge/ips-v4.txt`, about 1 MB and 30 s, 16 at once),
   then speed-test the top 5 and keep those that pass (best first). If none passes the old list stays and the failure is recorded.
   "Scan now" in the Servers menu runs step 3 directly; "Ping all" only re-ranks the own and stored edges (no random addresses).
4. The same sequence runs at once, at most once an hour per path, when the active path keeps failing during use.

Results are stored per network (`NetworkId`: Android `wifi:<hash of the SSID, else of the router address>`, `cell:<carrier>`, `eth`; desktop
`gw:<hash of the default gateway>` or `default`), because clean addresses differ between ISPs. The path's edit screen shows the edges, the one in
use, and when and how the list was last verified.

## Diagnostics

Settings > General > "Send diagnostics" (on by default, off by default when an F-Droid client installed the app; (i) says exactly what is sent;
"Last report" shows the last JSON sent). Only for subscriptions whose responses carry `PTunnel-Report: 1`: once a day, and soon after a crash,
a report (schema v1, at most 64 KiB, scrubbed of every destination, address and name) is POSTed to the subscription URL + `/report`, through
the tunnel when it is up; the same server is asked once a day per network for the ISP (`/asn`, outside the tunnel). Format and the list of what
is never sent: `docs/diagnostics.md` in the hstun repository. Code: `Diagnostics.kt` (ledger, tracker, scrubbing, report), `DiagSender.kt`
(schedule and sending), `FileDiag.kt` (crash files and the uncaught-exception handler); tests `DiagnosticsTest`.

## Pool mode in this version

The pool code stays but is hidden: `Features.POOL` (`shared/.../data/Features.kt`) is `false`, which removes the pool rows from Quick settings and
Settings, the pool card on Servers and Home, and makes a connect ignore a saved pool mode. `PoolTest` and `PoolRenderTest` switch it on.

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

## Edit screen, subscription details, share
- **Edit** shows every field of the profile's code (server, carrier, ws_path, http_path, tls, spki, user, secret, hello_key, connect; the keys are
  hidden until "Show keys") and a raw profile view; a change builds a new `hstun-pair:` code (`data/CodeFields.kt`) that the core must still
  parse before it is saved. A subscription's server gets its values back at the next refresh.
- **Subscription details** (Servers > a subscription's menu): rename it (`customTitle`, kept through refreshes) and show, copy or change its
  address (hidden by default; a new address is fetched first and kept only when it works).
- **Share** gives the `hstun://` line only (QR, copy, share as text); the app has read these lines since 0.7.0.
- A failed ping says why under the server's name (timed out, refused, or the core's text).
