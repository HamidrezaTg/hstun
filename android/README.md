# PTunnel (Android)

The Android client for hstun: Kotlin and Jetpack Compose around the Go core in `../mobile` (built into
`app/libs/hstun-core.aar` with gomobile). Plan and status: `../docs/android-client-plan.md`.

- **Modes:** VPN (all apps, or only / all except chosen apps) and proxy (SOCKS5 on 127.0.0.1 for apps that support a proxy).
- **Profiles:** a pair code from the exit (`hstun-ctl user add NAME` prints it and a QR code); import by QR scan, paste, a tapped
  `hstun-pair:` link or "share" from a messenger. Profiles are encrypted with a key in the Android Keystore; backups are off.
- **Home:** the profile's server and mode, connect button, status (carrier, sessions, connections, DNS queries, UDP state and
  counters, uptime); a log screen.
- **Path test:** runs the core's probe and says in plain words (English, Persian) whether the path works, is slow, gets cut or is
  blocked, the speeds, and one suggestion (try the chunk carrier, try another network, check the code); `mobile.ProbeSummary`.
- **Exit IP:** "Show my exit IP" while connected: one HTTPS request to `api.ipify.org` through the tunnel, only when tapped.
- **Carrier:** default (the code's), automatic (ws, then http, then chunk), or one fixed; chunk is the one that crosses Cloudflare.
- **System:** foreground notification with Disconnect, Quick Settings tile, always-on VPN, reconnect on a network change. The tile and
  the home screen take their state from the services actually running, so they are right after Android killed or restarted the app.
- **Battery:** the core is polled every second only while the app is on screen (or for 30 s while connecting); otherwise every 10 s,
  and the notification is redrawn at most every 10 s.
- **UDP (0.3.0, core 0.7.0):** per profile `udp` automatic (DNS as UDP and other UDP when the exit allows it) or off (VPN mode),
  and `quic` block (default: browsers fall back to TCP, usually faster) or allow. The home screen shows "UDP on", "DNS over UDP" or
  "not offered by the server" and the flow and datagram counters; the editor says per carrier whether calls can work (ws best, chunk
  cannot carry calls).
- **Limits:** calls need the exit to have UDP on (`[socks_exit] udp = "on"`) and work best on ws; IPv6 blocked so it cannot leak.
  No servers of its own, no analytics.

## Build

CI (`.github/workflows/ci.yml`, job `android`) builds the library and the APKs on every push to `main` or `android-app` and keeps
them as the `ptunnel-apk` artifact (debug APK, and an unsigned release APK). Locally, with the Android SDK, NDK and Gradle 8.11:

```bash
cd ..   # repository root
GOFLAGS=-mod=mod go install golang.org/x/mobile/cmd/gomobile golang.org/x/mobile/cmd/gobind
gomobile init
gomobile bind -target=android/arm64,android/arm,android/amd64 -androidapi 24 -javapkg org.hstun -ldflags "-s -w" -o android/app/libs/hstun-core.aar ./mobile
gradle -p android assembleDebug
```

Release signing is not set up yet (the key belongs to the maintainer; see phase 4 of the plan).

## Releases and signing

Tag `ptunnel-X.Y.Z` (or `ptunnel-X.Y.Z-test1` for a pre-release) to publish APKs: `.github/workflows/android-release.yml` builds the
Go library and the app and attaches `PTunnel-X.Y.Z-arm64.apk`, `-armv7`, `-x86_64`, `-universal` and `SHA256SUMS`, with build
provenance. `X.Y.Z` must equal `versionName` in `app/build.gradle.kts`; bump `versionCode` there with every release.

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
over them). Store listings (F-Droid reads them) are in `fastlane/metadata/android/` (English and Persian); `FDROID.md` has the draft recipe.
