#!/usr/bin/env bash
# Fetches the prebuilt, signed wintun.dll (amd64) for the PTunnel MSI and checks it against a pinned hash.
# Wintun is by WireGuard LLC; its prebuilt DLL may be redistributed unmodified with software that uses it through its
# API (see LICENSE.txt in the zip, copied next to the DLL). Usage: scripts/fetch-wintun.sh DIR
set -euo pipefail
dir=${1:?usage: fetch-wintun.sh DIR}
ver=0.14.1
sum=07c256185d6ee3652e09fa55c0b673e2624b565e02c4b9091c79ca7d2f24ef51
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
curl -fsSL -o "$tmp/wintun.zip" "https://www.wintun.net/builds/wintun-$ver.zip"
echo "$sum  $tmp/wintun.zip" | sha256sum -c -
(cd "$tmp" && unzip -q wintun.zip)
mkdir -p "$dir"
cp "$tmp/wintun/bin/amd64/wintun.dll" "$dir/wintun.dll"
cp "$tmp/wintun/LICENSE.txt" "$dir/wintun-LICENSE.txt"
echo "wintun $ver -> $dir"
