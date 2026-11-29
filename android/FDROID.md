# F-Droid (draft)

F-Droid builds apps from source on its own servers, so the recipe has to build the Go library too. This is a draft of the metadata file
for a merge request to https://gitlab.com/fdroid/fdroiddata (`metadata/org.ptunnel.android.yml`); submitting it is a step for the
maintainer. Check it with `fdroid build -v -l org.ptunnel.android` in an fdroidserver container before sending.

```yaml
Categories:
  - Connectivity
License: AGPL-3.0-or-later
SourceCode: https://github.com/HamidrezaTg/hstun
IssueTracker: https://github.com/HamidrezaTg/hstun/issues
AutoName: PTunnel

RepoType: git
Repo: https://github.com/HamidrezaTg/hstun.git

Builds:
  - versionName: 0.3.0
    versionCode: 3
    commit: ptunnel-0.3.0
    subdir: android/app
    sudo:
      - apt-get update
      - apt-get install -y -t stable golang-1.26-go
    gradle:
      - yes
    output: build/outputs/apk/release/app-universal-release-unsigned.apk
    prebuild:
      - export PATH=/usr/lib/go-1.26/bin:$PATH
      - cd ../.. && GOFLAGS=-mod=vendor go build -o /tmp/gomobile golang.org/x/mobile/cmd/gomobile
      - cd ../.. && GOFLAGS=-mod=vendor go build -o /tmp/gobind golang.org/x/mobile/cmd/gobind
      - cd ../.. && PATH=/tmp:$PATH gomobile bind -target=android/arm64,android/arm,android/amd64 -androidapi 24 -javapkg org.hstun -ldflags "-s -w" -o android/app/libs/hstun-core.aar ./mobile
    ndk: r27c

AutoUpdateMode: Version ptunnel-%v
UpdateCheckMode: Tags ^ptunnel-[0-9.]+$
CurrentVersion: 0.3.0
CurrentVersionCode: 3
```

Open points before submitting:

- The Debian Go package must be 1.26.11 or later (the build refuses older Go); otherwise fetch Go as a srclib.
- `golang.org/x/mobile` is vendored in this repository, so `-mod=vendor` builds gomobile without network access, which F-Droid requires.
- F-Droid's anti-features: none expected (no trackers, no non-free dependencies; ZXing and AndroidX are Apache-2.0). VPN apps are accepted.
- Reproducible builds would let F-Droid ship the maintainer's signature; that needs a byte-identical build first (dependency metadata in the
  APK is already off).
