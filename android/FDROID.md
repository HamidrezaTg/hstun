# F-Droid

F-Droid builds apps from source on its own build server, so its recipe builds the Go core too. The recipe is
[`fdroid/org.ptunnel.android.yml`](fdroid/org.ptunnel.android.yml): copied as `metadata/org.ptunnel.android.yml` into
https://gitlab.com/fdroid/fdroiddata. How to send it: [FDROID-SUBMIT.md](FDROID-SUBMIT.md).

## What the recipe does

- **Source:** tag `ptunnel-X.Y.Z` of https://github.com/HamidrezaTg/hstun, Gradle root `android/` (`subdir: android`).
- **Go:** the build refuses Go older than 1.26.11 (`scripts/build-aar.sh`). F-Droid's build server is Debian 13 (trixie),
  whose `golang-go` is 1.24, too old; trixie-backports has 1.27. The recipe does what fdroiddata's other Go apps do:
  the `go` srclib (fdroiddata `srclibs/go.yml`, the upstream Go repository with `GOTOOLCHAIN=local`) at the tag in
  `android/.go-version` (`srclibs: go@go1.26.11`), built with `make.bash`, bootstrapped by trixie-backports' Go. A Go
  built from source is the same toolchain as the official tarball, so the core comes out identical to the release's.
- **gomobile:** built from the vendored `golang.org/x/mobile` (`go build -mod=vendor`), so its version is the one in
  `go.mod`. `gomobile bind` itself runs with `-mod=mod`: it writes a temporary module and runs `go mod tidy` there, which
  cannot use the vendor directory. The modules come from the Go module proxy and are checked against `go.sum`.
- **NDK:** `android/fdroid/NDK_VERSION` (27.2.12479018, r27c): `ndk: 27.2.12479018`, exported as `ANDROID_NDK_HOME`.
- **The AAR:** `scripts/build-aar.sh` (the same script CI and the release workflow run) writes
  `androidApp/libs/hstun-core.aar`. It runs in `build:`, after F-Droid's source scan, because the scanner rejects an
  `.aar` in the tree (checked: the source tree itself scans clean with fdroidserver 2.4.6).
- **Gradle:** `gradle: [yes]` (assembleRelease), Gradle 8.11.1 from `android/gradle/wrapper/gradle-wrapper.properties`
  (no wrapper jar is committed; F-Droid's `gradlew-fdroid` reads the version from there). `gradleprops:
  ptunnel.androidOnly=true` leaves out the desktop module (Compose for Desktop, JNA); `ptunnel.fdroid=true` turns the in-app
  updater off (next bullet). JDK: the build server's default
  (21); CI and the release workflow use JDK 21 too.
- **No self-updating:** F-Droid forbids apps that update themselves. Since 0.6.3 one APK serves both: when an F-Droid
  client installed the app (`AndroidUpdates.enabled`: the installer is org.fdroid.fdroid, org.fdroid.basic, Droid-ify, Neo Store, ...)
  the update check is off, so F-Droid can publish our own signed APK (reproducible build, `Binaries:`) and the recipe no
  longer passes `ptunnel.fdroid`. `-Pptunnel.fdroid=true` still exists for a build without the check; it sets `BuildConfig.FDROID`: `MainActivity` gives the UI no updater (`Platform.updates = null`, so the About screen only shows the
  version), and the core's internal SOCKS5 for the update check is not started in VPN mode. Neither build has
  `REQUEST_INSTALL_PACKAGES` (since 0.6.2 the GitHub build only opens the release page in the browser). F-Droid updates the
  F-Droid build.
- **Output:** `androidApp/build/outputs/apk/release/androidApp-universal-release-unsigned.apk` (the universal APK of the
  ABI splits; all splits have the same versionCode). Unsigned: without the `PTUNNEL_KEYSTORE` environment variable the
  release build type has no signing config.
- **Updates:** `UpdateCheckMode: Tags ^ptunnel-[0-9.]+$` (pre-release tags like `ptunnel-0.6.0-test1` do not match),
  versionCode read from `android/androidApp/build.gradle.kts`, `AutoUpdateMode: Version`.

The first version F-Droid can build is the first tag that contains `scripts/build-aar.sh` (the `ptunnel-0.5.0` tag
does not). The recipe is set to `ptunnel-0.6.2` (versionCode 10); `ptunnel-0.6.0` was the first byte-reproducible tag (0.5.1's AAR still embedded the
build directory in the Go build info; `scripts/build-aar.sh` now builds from `/tmp/hstun-aar-src`). F-Droid builds pass
`ptunnel.fdroid=true`, which removes the in-app updater and the install permission.
With every release set `versionName`, `versionCode`, `commit`, `CurrentVersion` and `CurrentVersionCode` to the
release tagged, and add its changelog (`fastlane/metadata/android/*/changelogs/<versionCode>.txt`).

When Go, NDK or JDK change, change them together: `android/.go-version` and the `go@goX.Y.Z` srclib,
`android/fdroid/NDK_VERSION` and `ndk:`, the JDK in the workflows. Otherwise F-Droid's build stops matching ours.

## Policy check (anti-features)

None expected. Checked for this branch:

- **Gradle dependencies** (Android build): AndroidX (Compose BOM 2024.12.01: ui, material3, material-icons-core,
  activity-compose, core-ktx, lifecycle-runtime-ktx), JetBrains Compose Multiplatform 1.7.3 (runtime, foundation,
  material3, ui, material-icons-core), Kotlin 2.1.0, kotlinx-coroutines 1.9.0, kotlinx-serialization-json 1.7.3,
  ZXing Android Embedded 4.3.0 (and ZXing core): all Apache-2.0, from Google's Maven and Maven Central. No Google Play
  Services, Firebase, ML Kit, Crashlytics, analytics or ads SDK. `ui-tooling` is debug only. The desktop-only JNA is
  left out by `ptunnel.androidOnly=true`.
- **Go dependencies** (the core): gVisor netstack, uTLS, yamux (patched), coder/websocket, klauspost/compress,
  andybalholm/brotli, BurntSushi/toml, golang.org/x/{crypto,sys,net,text,time,exp,mobile}: MIT, BSD, ISC, MPL-2.0 or
  Apache-2.0 (`../THIRD_PARTY_NOTICES.md`), all vendored in `../vendor`.
- **Manifest** (F-Droid build, `ptunnel.fdroid=true`): INTERNET, ACCESS_NETWORK_STATE, FOREGROUND_SERVICE (+ SYSTEM_EXEMPTED for the VpnService,
  SPECIAL_USE for the proxy service), POST_NOTIFICATIONS, RECEIVE_BOOT_COMPLETED (the optional "connect at boot"); a `<queries>` for launcher apps only (no
  QUERY_ALL_PACKAGES); `allowBackup="false"`; the VpnService supports always-on. No trackers, no ads.
- **Network services:** the app talks only to the exit the user's pair code names (the user's own hstun server,
  AGPL). "Show exit location" sends one HTTPS request through the tunnel to `ipwho.is` (address and country; on failure
  `api.ipify.org`, address only), only when the user taps it or turned "show the exit after connecting" on (off by
  default); the screen says so, and the app works fully without it. That is not `NonFreeNet`
  (the app neither promotes nor depends on the service), so it stays as it is. If a reviewer disagrees, the
  answer is to mark the button as optional in the description, or make the URL a setting; no code change was needed.
- **Cloudflare:** the chunk carrier can cross a Cloudflare-fronted exit when the user's own server is set up that
  way. The app does not depend on Cloudflare; no anti-feature.
- **VPN apps:** accepted by F-Droid; the full description says what the VPN does and that there is no server of
  ours (users bring their own exit).

The GitHub release APKs (not F-Droid's) have the updater: the About screen's "Check for updates" and a once-a-day check read
`api.github.com/repos/HamidrezaTg/hstun/releases`, download the APK for the device's ABI and `SHA256SUMS` from the release,
and install only an APK whose SHA-256 matches and whose signing certificate equals the installed app's.

## Reproducible builds

If F-Droid's build is byte-identical to ours, F-Droid can publish the APK with the maintainer's signature, so users
can switch between the GitHub APK and F-Droid's without reinstalling. What makes it reproducible:

- One recipe for the AAR (`scripts/build-aar.sh`), pinned Go (`android/.go-version`), NDK
  (`android/fdroid/NDK_VERSION`), JDK 21 and Gradle 8.11.1.
- Go: `-trimpath` (gomobile's work directory is random, and without `-trimpath` its path ends up in the
  binary: two builds of the core in different directories differ; with `-trimpath -buildid=` they are identical,
  checked locally for `GOOS=android GOARCH=arm64` with Go 1.26.11), `-buildid=`, `-buildvcs=false`. gomobile
  writes the AAR and `classes.jar` without timestamps and in sorted order.
- APK: `dependenciesInfo` off (no signing-block blob), `-Pptunnel.androidOnly=true` in the release build too.
- CI: `.github/workflows/android-repro.yml` builds the AAR and the unsigned release APKs twice, from two checkouts in
  different directories with separate Go/Gradle caches and a different time zone, umask and locale, and compares the
  SHA-256 of each file; on a difference it prints the zip entries whose CRC or size differ and which `.so` in the AAR
  differs. It runs on `ptunnel-*` tags, on pull requests that touch the app or the core, and by hand.

Once the check is green and a release is out, add this to the recipe (fdroiddata then verifies its build against the
signed release APK and ships that one):

```yaml
Binaries: https://github.com/HamidrezaTg/hstun/releases/download/ptunnel-%v/PTunnel-%v-universal.apk
AllowedAPKSigningKeys: <sha256 of the release certificate>
```

The certificate's SHA-256 (lowercase, no colons):
`keytool -printcert -jarfile PTunnel-X.Y.Z-universal.apk | sed -n 's/.*SHA256: //p' | tr -d ':' | tr 'A-F' 'a-f'`.
The GitHub release must then carry the universal APK signed with the release key (not a debug-signed one).

## Not verified on this machine

- `fdroid build` (it needs the Android SDK and NDK; no SDK is installed here and accepting its licence is the
  maintainer's call). Run it in the fdroidserver build container before sending the merge request
  (FDROID-SUBMIT.md).
- `scripts/build-aar.sh` end to end (needs the NDK); its tools (gomobile and gobind from the vendor directory) build.
- The `android-repro` job: it runs on GitHub. Possible sources of difference it would show, none seen statically:
  R8 output, baseline profiles, resource ordering.
