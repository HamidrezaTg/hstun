#!/usr/bin/env bash
# Build android/androidApp/libs/hstun-core.aar (the Go core of PTunnel) with gomobile.
# The one recipe for CI, the release workflow and F-Droid (android/fdroid/org.ptunnel.android.yml), so all
# three produce the same bytes from the same commit (reproducible builds, see android/FDROID.md).
#
# Needs: Go >= 1.26.11 (releases use the version in android/.go-version), the Android NDK in ANDROID_NDK_HOME
# (releases use the version in android/fdroid/NDK_VERSION), javac on PATH, network access to the Go module proxy
# (gomobile runs `go mod tidy` on its generated module; go.sum pins every module's hash).
# gomobile and gobind are built from the vendored golang.org/x/mobile, so their version is the one in go.mod.
#
# Environment: HSTUN_CORE_VERSION (default: the version in cmd/hstun/main.go), ANDROID_NDK_HOME.
set -euo pipefail
cd "$(dirname "$0")/.."

MIN_GO=1.26.11
have="$(go env GOVERSION 2>/dev/null | sed 's/^go//')"
if [ -z "$have" ] || [ "$(printf '%s\n%s\n' "$have" "$MIN_GO" | sort -V | head -1)" != "$MIN_GO" ]; then
  echo "build-aar: need Go >= $MIN_GO, found '${have:-none}'" >&2
  exit 1
fi
want_go="$(cat android/.go-version)"
[ "$have" = "$want_go" ] || echo "build-aar: warning: Go $have, releases use $want_go (android/.go-version); the AAR will not be byte-identical to a release" >&2
[ -n "${ANDROID_NDK_HOME:-}" ] && [ -d "$ANDROID_NDK_HOME" ] || { echo "build-aar: set ANDROID_NDK_HOME to the NDK" >&2; exit 1; }

version="${HSTUN_CORE_VERSION:-$(sed -n 's/^var version = "\(.*\)"$/\1/p' cmd/hstun/main.go)}"

# The tools: outside the source tree (F-Droid's scanner must not see binaries there).
tools="$(mktemp -d)"
trap 'rm -rf "$tools"' EXIT
go build -mod=vendor -trimpath -o "$tools/gomobile" golang.org/x/mobile/cmd/gomobile
go build -mod=vendor -trimpath -o "$tools/gobind" golang.org/x/mobile/cmd/gobind
export PATH="$tools:$PATH"
gomobile init

# Reproducibility: -trimpath drops the random gomobile work directory and GOROOT from the binary, -buildid= drops
# the build ID, -buildvcs=false the VCS stamp; gomobile writes the AAR and classes.jar without timestamps and in
# sorted order. -mod=mod because gomobile's generated module cannot use the vendor directory.
export GOFLAGS="-mod=mod -buildvcs=false"
export SOURCE_DATE_EPOCH="${SOURCE_DATE_EPOCH:-0}"
mkdir -p android/androidApp/libs
gomobile bind -target=android/arm64,android/arm,android/amd64 -androidapi 24 -javapkg org.hstun -trimpath \
  -ldflags "-s -w -buildid= -X hstun/mobile.version=${version}" \
  -o android/androidApp/libs/hstun-core.aar ./mobile
rm -f android/androidApp/libs/hstun-core-sources.jar
sha256sum android/androidApp/libs/hstun-core.aar
