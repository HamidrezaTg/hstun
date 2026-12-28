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
# unzip is not on every runner (windows-latest's Git Bash lost it): fall back to python, 7z or Windows' own tar
extract() {
  if command -v unzip >/dev/null 2>&1; then unzip -q "$1"
  elif command -v python3 >/dev/null 2>&1; then python3 -c 'import sys, zipfile; zipfile.ZipFile(sys.argv[1]).extractall(".")' "$1"
  elif command -v python >/dev/null 2>&1; then python -c 'import sys, zipfile; zipfile.ZipFile(sys.argv[1]).extractall(".")' "$1"
  elif command -v 7z >/dev/null 2>&1; then 7z x -y "$1" >/dev/null
  else tar -xf "$1"
  fi
}
(cd "$tmp" && extract wintun.zip)
mkdir -p "$dir"
cp "$tmp/wintun/bin/amd64/wintun.dll" "$dir/wintun.dll"
cp "$tmp/wintun/LICENSE.txt" "$dir/wintun-LICENSE.txt"
echo "wintun $ver -> $dir"
