# PTunnel (Android)

The Android client for hstun: Kotlin and Jetpack Compose around the Go core in `../mobile` (built into
`app/libs/hstun-core.aar` with gomobile). Plan and status: `../docs/android-client-plan.md`.

- **Modes:** VPN (all apps, or only / all except chosen apps) and proxy (SOCKS5 on 127.0.0.1 for apps that support a proxy).
- **Profiles:** a pair code from the exit (`hstun-ctl user add NAME` prints it and a QR code); import by QR scan, paste, a tapped
  `hstun-pair:` link or "share" from a messenger. Profiles are encrypted with a key in the Android Keystore; backups are off.
- **Status:** carrier, sessions, connections, DNS queries, uptime; "Test the path" runs the core's probe; a log screen.
- **System:** foreground notification with Disconnect, Quick Settings tile, always-on VPN, reconnect on a network change.
- **Limits:** TCP only (no calls or games over the tunnel), IPv6 blocked so it cannot leak. No servers of its own, no analytics.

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
