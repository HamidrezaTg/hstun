#!/usr/bin/env bash
# Capture what real Chrome sends on an HTTP/2 connection, on loopback: the
# SETTINGS, the connection WINDOW_UPDATE, PRIORITY data and the pseudo-header and
# header order of fetch and XHR requests (POST with a body, GET, empty POST).
#
#   scripts/capture-chrome-h2.sh [-n 8] [-o FILE] [-b /usr/bin/google-chrome-stable]
#
# Chrome runs headless with a throwaway profile against cmd/hellotool h2serve
# (HTTP/2 only); every *.test name resolves to it and every other name fails to
# resolve, so nothing leaves the machine. The default output is
# internal/carrier/profiles/chrome<major>/h2.hex; the golden tests read it there.
set -euo pipefail
cd "$(dirname "$0")/.."
if G="$(mise where go@1.26 2>/dev/null)" && [ -x "$G/bin/go" ]; then
  export PATH="$G/bin:$PATH"
fi
export GOTOOLCHAIN=local

n=8
out=""
browser="${CHROME:-/usr/bin/google-chrome-stable}"
while getopts "n:o:b:" opt; do
  case "$opt" in
    n) n="$OPTARG" ;;
    o) out="$OPTARG" ;;
    b) browser="$OPTARG" ;;
    *) echo "usage: $0 [-n count] [-o file] [-b browser]" >&2; exit 2 ;;
  esac
done
[ -x "$browser" ] || { echo "capture: no browser at $browser" >&2; exit 1; }
version="$("$browser" --version | grep -oE '[0-9]+(\.[0-9]+){3}' | head -1)"
major="${version%%.*}"
[ -n "$major" ] || { echo "capture: cannot read the version of $browser" >&2; exit 1; }
out="${out:-internal/carrier/profiles/chrome$major/h2.hex}"
mkdir -p "$(dirname "$out")"

work="$(mktemp -d "${TMPDIR:-/tmp}/h2-capture.XXXXXX")"
srv_pid=""
br_pid=""
cleanup() {
  [ -n "$br_pid" ] && kill "$br_pid" 2>/dev/null || true
  [ -n "$srv_pid" ] && kill "$srv_pid" 2>/dev/null || true
  wait 2>/dev/null || true
  rm -rf "$work"
}
trap cleanup EXIT

go build -mod=vendor -o "$work/hellotool" ./cmd/hellotool
header="$("$browser" --version | tr -s ' ' | sed 's/ *$//') ($(uname -sm)), captured $(date -u +%Y-%m-%d) by scripts/capture-chrome-h2.sh"
"$work/hellotool" h2serve -n "$n" -out "$out" -header "$header" >"$work/serve.log" 2>"$work/serve.err" &
srv_pid=$!
for _ in $(seq 50); do
  grep -q '^SPKI=' "$work/serve.log" 2>/dev/null && break
  sleep 0.1
done
port="$(sed -n 's/^PORT=//p' "$work/serve.log")"
spki="$(sed -n 's/^SPKI=//p' "$work/serve.log")"
[ -n "$port" ] && [ -n "$spki" ] || { echo "capture: server did not start" >&2; cat "$work/serve.err" >&2; exit 1; }

"$browser" --headless=new --user-data-dir="$work/profile" --no-first-run --no-default-browser-check \
  --disable-background-networking --disable-component-update --disable-sync --disable-default-apps \
  --host-resolver-rules="MAP *.test 127.0.0.1:$port, MAP * ~NOTFOUND" \
  --ignore-certificate-errors-spki-list="$spki" \
  "https://page.test/" >"$work/browser.log" 2>&1 &
br_pid=$!

if ! wait "$srv_pid"; then
  srv_pid=""
  echo "capture: server failed" >&2
  cat "$work/serve.err" >&2
  exit 1
fi
srv_pid=""
grep -v '^PORT=\|^SPKI=' "$work/serve.log"
echo "Chrome $version: sample in $out"
