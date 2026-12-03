#!/usr/bin/env bash
# Staging test of the agent side of install.sh: `entry --subscription URL [--forward LISTEN=NAME ...]` and `hstun-ctl sub ...`.
# No root, no systemd, nothing outside a temporary directory. Needs the tarball for this machine (scripts/package.sh) and python3.
set -euo pipefail
cd "$(dirname "$0")/.."
arch=$(uname -m); case "$arch" in x86_64) arch=amd64 ;; aarch64) arch=arm64 ;; esac
TARBALL="${HSTUN_TARBALL:-$(ls dist/hstun_*_linux_"$arch".tar.gz 2>/dev/null | head -1)}"
[ -f "$TARBALL" ] || { echo "test-agent-install: no tarball (run scripts/package.sh)" >&2; exit 1; }
T=$(mktemp -d); pids=()
cleanup() { for p in "${pids[@]}"; do kill "$p" 2>/dev/null || true; done; rm -rf "$T"; }
trap cleanup EXIT
base=$((20000 + RANDOM % 20000))
export HSTUN_TEST=1 HSTUN_ETC_BASE="$T/etc" HSTUN_BIN_DIR="$T/bin" HSTUN_SHARE_DIR="$T/share" HSTUN_WWW_DIR="$T/www" HSTUN_SYSTEMD_DIR="$T/systemd" HSTUN_STATE_BASE="$T/var" HSTUN_TARBALL="$TARBALL" HSTUN_NO_UPDATE_CHECK=1
mkdir -p "$T/systemd" "$T/etc" "$T/var" "$T/web"
ok() { echo "ok   $*"; }
fail() { echo "FAIL $*" >&2; exit 1; }

cat >"$T/echo.py" <<PY
import asyncio
async def h(r, w):
    try:
        while True:
            d = await r.read(65536)
            if not d: break
            w.write(d); await w.drain()
    finally: w.close()
async def main():
    s = await asyncio.start_server(h, "127.0.0.1", $((base + 1)))
    async with s: await s.serve_forever()
asyncio.run(main())
PY
python3 "$T/echo.py" & pids+=($!)

./install.sh exit --yes --no-watch --mode direct --forward-target "127.0.0.1:$((base + 1))" --port "$base" --backend-port "$((base + 5))" >"$T/exit.log" 2>&1 || { cat "$T/exit.log"; fail "exit install"; }
"$T/bin/hstun" server -config "$T/etc/hstun/server.toml" >"$T/server.log" 2>&1 & pids+=($!)
sleep 1
J=$("$T/bin/hstun-ctl" show-join 2>/dev/null)
echo "hstun://${J#hstun-pair:}#Exit%20ws" >"$T/web/sub"
(cd "$T/web" && exec python3 -m http.server "$((base + 9))" --bind 127.0.0.1 >/dev/null 2>&1) & pids+=($!)
sleep 1
URL="http://127.0.0.1:$((base + 9))/sub"

# --- refused input ---
for bad in "ftp://x/y" "not a url" 'http://x/"y'; do
  if ./install.sh entry --yes --name bad --subscription "$bad" --forward "127.0.0.1:$((base + 20))=x1" >/dev/null 2>&1; then fail "--subscription accepted '$bad'"; fi
done
if ./install.sh entry --yes --name bad --subscription "$URL" --forward "127.0.0.1:$((base + 20))" >/dev/null 2>&1; then fail "--forward without =NAME accepted"; fi
if ./install.sh entry --yes --name bad --subscription "$URL" --forward "nocolon=x1" >/dev/null 2>&1; then fail "--forward with a listen address without a port accepted"; fi
[ ! -e "$T/etc/hstun-bad" ] || fail "files left after a refused install"
ok "bad --subscription and --forward values are refused and leave nothing behind"

# --- the install ---
./install.sh entry --yes --name a1 --subscription "$URL" --forward "127.0.0.1:$((base + 2))=x1" --forward "127.0.0.1:$((base + 3))=x2" --socks "127.0.0.1:$((base + 4))" >"$T/a1.log" 2>&1 || { cat "$T/a1.log"; fail "entry --subscription install"; }
C="$T/etc/hstun-a1/client.toml"
grep -q "^subscription = \"$URL\"" "$C" || fail "client.toml lacks the subscription"
[ "$(grep -c '^\[\[forward\]\]' "$C")" = 2 ] || fail "client.toml should have two forwards"
grep -q "^listen = \"127.0.0.1:$((base + 3))\"" "$C" || fail "second forward missing"
grep -q '^\[socks\]' "$C" || fail "--socks missing"
grep -q "^state_dir    = \"$T/var/hstun-a1\"" "$C" || fail "state_dir not set"
grep -q '^secret_file\|^server ' "$C" && fail "a subscription entry must not carry a server or secret_file"
[ -d "$T/var/hstun-a1" ] || fail "state directory not created"
grep -q '^StateDirectory=hstun-a1$' "$T/systemd/hstun-a1-client.service" || fail "the unit lacks StateDirectory"
[ ! -e "$T/etc/hstun-a1/secret" ] || fail "an agent entry has no secret file of its own"
grep -q '^SUBSCRIPTION=' "$T/etc/hstun-a1/install.conf" && grep -q '^FORWARD_SPEC=' "$T/etc/hstun-a1/install.conf" || fail "install.conf lacks the subscription or the forwards"
"$T/bin/hstun" check -config "$C" >/dev/null || fail "hstun check refuses the generated config"
ok "entry --subscription writes the agent config (two forwards, socks, state_dir, no secret file) and the unit gets StateDirectory"

# --- run the agent, use it ---
"$T/bin/hstun" client -config "$C" >"$T/agent.log" 2>&1 & apid=$!; pids+=("$apid")
admin=$(sed -n 's/^admin_listen = "\(.*\)"/\1/p' "$C")
for _ in $(seq 1 60); do curl -s -m 2 "http://$admin/stats" 2>/dev/null | grep -q '"id":' && break; sleep 0.5; done
curl -s -m 2 "http://$admin/stats" | grep -q '"id":' || { tail -20 "$T/agent.log"; fail "the agent got no session"; }
python3 - "$((base + 2))" <<'PY' || fail "echo through the agent's forwards"
import os, socket, sys, threading
for port in map(int, sys.argv[1:]):
    n = 1 << 20; want = os.urandom(n)
    s = socket.create_connection(("127.0.0.1", port), timeout=20)
    threading.Thread(target=lambda: s.sendall(want), daemon=True).start()
    got = b""
    while len(got) < n:
        d = s.recv(1 << 20)
        if not d: break
        got += d
    if got != want: sys.exit(1)
PY
ok "the agent fetched the subscription and the forward carries data"

# --- hstun-ctl sub ---
out=$("$T/bin/hstun-ctl" --name a1 sub show 2>&1) || fail "sub show: $out"
echo "$out" | grep -q '^active path' && echo "$out" | grep -q 'Exit ws' || fail "sub show lacks the active path: $out"
out=$("$T/bin/hstun-ctl" --name a1 sub paths 2>&1) || fail "sub paths: $out"
echo "$out" | grep -q 'Exit ws.*\[active\]' || fail "sub paths does not mark the active path: $out"
out=$("$T/bin/hstun-ctl" --name a1 sub edges 2>&1) || fail "sub edges: $out"
echo "$out" | grep -q '^network' || fail "sub edges: $out"
out=$("$T/bin/hstun-ctl" --name a1 sub refresh 2>&1) || fail "sub refresh: $out"
echo "$out" | grep -q '"ok":true' || fail "sub refresh: $out"
if "$T/bin/hstun-ctl" --name a1 sub bogus >/dev/null 2>&1; then fail "sub bogus accepted"; fi
ok "hstun-ctl sub show | paths | edges | refresh work against the running agent"
for x in "$("$T/bin/hstun-ctl" --name a1 status 2>&1)" "$("$T/bin/hstun-ctl" --name a1 sub show 2>&1)" "$(cat "$T/agent.log")" "$(cat "$T/var/hstun-a1/paths.json")"; do
  case "$x" in *"$((base + 9))/sub"*) fail "the subscription URL (a secret) leaked into output, log or state" ;; esac
done
[ -s "$T/var/hstun-a1/subscription.cache" ] && [ "$(stat -c %a "$T/var/hstun-a1/subscription.cache")" = 600 ] || fail "subscription cache missing or not 0600"
ok "the URL is not printed, logged or stored in the state file; the saved subscription is 0600"

# --- sub on an instance without a subscription; uninstall --purge removes the state ---
./install.sh entry --yes --name p1 --join "$J" --forward-listen "127.0.0.1:$((base + 30))" >"$T/p1.log" 2>&1 || { cat "$T/p1.log"; fail "plain entry install"; }
if "$T/bin/hstun-ctl" --name p1 sub show >/dev/null 2>&1; then fail "sub show worked on an entry without a subscription"; fi
"$T/bin/hstun-ctl" --name a1 uninstall --yes --purge >/dev/null 2>&1 || fail "uninstall --purge"
[ ! -e "$T/etc/hstun-a1" ] && [ ! -e "$T/var/hstun-a1" ] && [ ! -e "$T/systemd/hstun-a1-client.service" ] || fail "files left after uninstall --purge"
ok "sub refuses an entry without a subscription; uninstall --purge removes the config, the unit and the agent's state"
echo "all agent install checks passed"
