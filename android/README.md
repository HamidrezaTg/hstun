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
