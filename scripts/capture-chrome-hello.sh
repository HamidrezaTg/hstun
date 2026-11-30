#!/usr/bin/env bash
# Capture real Chrome ClientHellos on loopback, per connection type: a fetch, a
# WebSocket, and both again resumed with a session ticket.
#
#   scripts/capture-chrome-hello.sh [-n 24] [-o DIR] [-b /usr/bin/google-chrome-stable] [-u]
#
# -u captures the raw WebSocket upgrade request instead (header order kept) into
# DIR/ws-upgrade.txt (cmd/hellotool upgrade); the ws carrier's golden test reads it.
#
# Chrome runs headless with a throwaway profile. Every *.test name resolves to the
# loopback capture server (cmd/hellotool serve) and every other name fails to
# resolve, so nothing leaves the machine. The server's certificate is accepted by
# its SPKI hash, so Chrome sees a valid certificate and caches session tickets as
# it would for a real site. The default output directory is
# internal/carrier/profiles/chrome<major>/; the golden tests read it from there.
set -euo pipefail
cd "$(dirname "$0")/.."
if G="$(mise where go@1.26 2>/dev/null)" && [ -x "$G/bin/go" ]; then
  export PATH="$G/bin:$PATH"
fi
export GOTOOLCHAIN=local

n=24
out=""
browser="${CHROME:-/usr/bin/google-chrome-stable}"
upgrade=""
while getopts "n:o:b:u" opt; do
  case "$opt" in
    n) n="$OPTARG" ;;
    o) out="$OPTARG" ;;
    b) browser="$OPTARG" ;;
    u) upgrade=1 ;;
    *) echo "usage: $0 [-n count] [-o dir] [-b browser] [-u]" >&2; exit 2 ;;
  esac
done
[ -x "$browser" ] || { echo "capture: no browser at $browser" >&2; exit 1; }
version="$("$browser" --version | grep -oE '[0-9]+(\.[0-9]+){3}' | head -1)"
major="${version%%.*}"
[ -n "$major" ] || { echo "capture: cannot read the version of $browser" >&2; exit 1; }
out="${out:-internal/carrier/profiles/chrome$major}"
mkdir -p "$out"

work="$(mktemp -d "${TMPDIR:-/tmp}/hello-capture.XXXXXX")"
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
header="$("$browser" --version | tr -s ' ' | sed 's/ *$//') ($(uname -sm)), captured $(date -u +%Y-%m-%d) by scripts/capture-chrome-hello.sh"
if [ -n "$upgrade" ]; then
  "$work/hellotool" upgrade -out "$out/ws-upgrade.txt" -header "$header" >"$work/serve.log" 2>"$work/serve.err" &
else
  "$work/hellotool" serve -n "$n" -out "$out" -header "$header" >"$work/serve.log" 2>"$work/serve.err" &
fi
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
if [ -n "$upgrade" ]; then
  echo "Chrome $version: upgrade request in $out/ws-upgrade.txt"
  exit 0
fi
# The chrome profile is built from one WebSocket hello (see internal/carrier/fingerprint.go).
{
  echo "# $header"
  echo "# the ClientHello the chrome profile is built from: the first record of ws.hex"
  grep -m1 -v '^#' "$out/ws.hex"
} >"$out/spec.hex"
# The http and chunk carriers' hello with http2 = auto is built from one fetch hello.
{
  echo "# $header"
  echo "# the ClientHello the http and chunk carriers send with http2 = auto: the first record of fetch.hex"
  grep -m1 -v '^#' "$out/fetch.hex"
} >"$out/fetch-spec.hex"
echo "Chrome $version: samples in $out"
