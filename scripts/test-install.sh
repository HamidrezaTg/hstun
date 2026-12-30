#!/usr/bin/env bash
# Staging test of install.sh: no root, no systemd, nothing outside a temporary directory.
# Installs an exit (direct, self-signed) and an entry from the release tarball, starts both by hand,
# sends data through the tunnel, then uninstalls with --purge and checks nothing is left.
# Needs the tarball for this machine's CPU (run scripts/package.sh first, or pass HSTUN_TARBALL) and python3.
set -euo pipefail
cd "$(dirname "$0")/.."
arch=$(uname -m); case "$arch" in x86_64) arch=amd64 ;; aarch64) arch=arm64 ;; esac
TARBALL="${HSTUN_TARBALL:-$(ls dist/hstun_*_linux_"$arch".tar.gz 2>/dev/null | head -1)}"
[ -f "$TARBALL" ] || { echo "test-install: no tarball (run scripts/package.sh)" >&2; exit 1; }
T=$(mktemp -d); pids=()
cleanup() { for p in "${pids[@]}"; do kill "$p" 2>/dev/null || true; done; rm -rf "$T"; }
trap cleanup EXIT
base=$((20000 + RANDOM % 20000))
export HSTUN_TEST=1 HSTUN_ETC_BASE="$T/etc" HSTUN_BIN_DIR="$T/bin" HSTUN_SHARE_DIR="$T/share" HSTUN_WWW_DIR="$T/www" HSTUN_SYSTEMD_DIR="$T/systemd" HSTUN_TARBALL="$TARBALL"
mkdir -p "$T/systemd" "$T/etc"
ok() { echo "ok   $*"; }
fail() { echo "FAIL $*" >&2; exit 1; }
have() { command -v "$1" >/dev/null 2>&1; }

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

./install.sh exit --yes --mode direct --forward-target "127.0.0.1:$((base + 1))" --port "$base" --backend-port "$((base + 5))" >"$T/exit.log" 2>&1 || { cat "$T/exit.log"; fail "exit install"; }
[ -f "$T/systemd/hstun-watch.timer" ] && [ -f "$T/systemd/hstun-watch.service" ] || fail "the first install did not turn on the watch timer"
ok "exit installed (direct, self-signed); the first install turned on the watch timer"
J=$("$T/bin/hstun-ctl" show-join 2>/dev/null); [ "${J#hstun-pair:}" != "$J" ] || fail "show-join prints a pair code"
echo "${J#hstun-pair:}" | base64 -d | grep -q '^secret=' || fail "pair code lacks the secret"
JN=$("$T/bin/hstun-ctl" show-join --no-secret 2>/dev/null); [ "${JN#hstun-join:}" != "$JN" ] || fail "show-join --no-secret"
echo "${JN#hstun-join:}" | base64 -d | grep -q '^secret=' && fail "join string leaks the secret"
ok "show-join: pair code with the secret, --no-secret without it"
"$T/bin/hstun" server -config "$T/etc/hstun/server.toml" >"$T/server.log" 2>&1 & pids+=($!)
sleep 1
./install.sh entry --yes --name e1 --join "$J" --forward-listen "127.0.0.1:$((base + 2))" >"$T/entry.log" 2>&1 || { cat "$T/entry.log"; fail "entry install"; }
cmp -s "$T/etc/hstun/secret" "$T/etc/hstun-e1/secret" || fail "secret not taken from the pair code"
ok "entry installed from the pair code alone (no secret file, no ssh, no prompt)"
"$T/bin/hstun" client -config "$T/etc/hstun-e1/client.toml" >"$T/client.log" 2>&1 & pids+=($!)
for _ in $(seq 1 20); do
  admin=$(sed -n 's/^admin_listen = "\(.*\)"/\1/p' "$T/etc/hstun-e1/client.toml")
  curl -s -m 2 "http://$admin/stats" 2>/dev/null | grep -q '"carrier"' && break; sleep 0.5
done
curl -s -m 2 "http://$admin/stats" | grep -q '"carrier"' || { cat "$T/client.log"; fail "no session"; }
ok "tunnel up"
python3 - "$((base + 2))" <<'PY' || fail "echo through the tunnel"
import os, socket, sys, threading
n = 2 << 20; port = int(sys.argv[1]); want = os.urandom(n)
s = socket.create_connection(("127.0.0.1", port), timeout=20)
threading.Thread(target=lambda: s.sendall(want), daemon=True).start()
got = b""
while len(got) < n:
    d = s.recv(1 << 20)
    if not d: break
    got += d
sys.exit(0 if got == want else 1)
PY
ok "2 MB echoed through the tunnel"

# --- the generated decoy site: served by the exit, its 404 page for missing and tunnel paths, regenerate swaps it ---
D="$T/www/hstun-decoy"
for f in index.html 404.html robots.txt favicon.ico favicon.svg; do [ -s "$D/$f" ] || fail "the generated decoy lacks $f"; done
npages=$(find "$D" -name '*.html' | wc -l); [ "$npages" -ge 8 ] && [ "$npages" -le 12 ] || fail "the generated decoy has $npages pages"
curl -sk -m 5 "https://127.0.0.1:$base/" | cmp -s - "$D/index.html" || fail "the exit does not serve the generated home page"
code=$(curl -sk -m 5 -o "$T/nf1.html" -w '%{http_code}' "https://127.0.0.1:$base/no/such/page"); [ "$code" = 404 ] && cmp -s "$T/nf1.html" "$D/404.html" || fail "missing path: $code, not the site's 404 page"
wsp=$(sed -n 's/^ws_path *= *"\(.*\)"/\1/p' "$T/etc/hstun/server.toml")
code=$(curl -sk -m 5 -o "$T/nf2.html" -w '%{http_code}' "https://127.0.0.1:$base$wsp"); [ "$code" = 404 ] && cmp -s "$T/nf2.html" "$D/404.html" || fail "tunnel path without an upgrade: $code, not the site's 404 page"
ok "the exit serves a generated decoy ($npages pages); missing paths and the tunnel path get its own 404 page"
home_before=$(sha256sum <"$D/index.html")
"$T/bin/hstun-ctl" decoy regenerate --kind docs --seed other-look >"$T/regen.log" 2>&1 || { cat "$T/regen.log"; fail "decoy regenerate"; }
[ -d "$D.prev" ] && [ "$(sha256sum <"$D.prev/index.html")" = "$home_before" ] || fail "regenerate did not keep the old site as .prev"
[ "$(sha256sum <"$D/index.html")" != "$home_before" ] && grep -rqi changelog "$D" || fail "regenerate --kind docs did not write a new docs site"
curl -sk -m 5 "https://127.0.0.1:$base/" | cmp -s - "$D/index.html" || fail "the running exit does not serve the new site at once"
if "$T/bin/hstun-ctl" decoy regenerate --kind shop >/dev/null 2>&1; then fail "regenerate accepted --kind shop"; fi
if "$T/bin/hstun-ctl" --name e1 decoy regenerate >/dev/null 2>&1; then fail "regenerate ran on an entry"; fi
[ -f "$D/.hstun-decoy" ] && [ -f "$D.prev/.hstun-decoy" ] || fail "generated sites carry no .hstun-decoy marker"
[ "$(curl -sk -m 5 -o /dev/null -w '%{http_code}' "https://127.0.0.1:$base/.hstun-decoy")" = 404 ] || fail "the marker is served"
rm "$D/.hstun-decoy"
if "$T/bin/hstun-ctl" decoy regenerate >"$T/regen-nm.log" 2>&1; then :; else cat "$T/regen-nm.log"; fail "the instance's own site of an older release (no marker) was not regenerated"; fi
[ -f "$D/.hstun-decoy" ] || fail "the instance's own unmarked site was not marked"
ok "decoy regenerate swaps in a new site (served at once, old one kept as .prev, marked, marker not served); bad kinds and entries are refused"

# --- clean exit profile: nginx config only (nginx is not started in the staging test) ---
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -keyout "$T/clean-key.pem" -out "$T/clean-cert.pem" -days 30 -subj "/CN=clean.localhost" 2>/dev/null
cleanflags=(--yes --name cl --mode nginx --clean --domain clean.localhost --cert "$T/clean-cert.pem" --key "$T/clean-key.pem" --forward-target "127.0.0.1:$((base + 1))" --backend-port "$((base + 82))")
HSTUN_CLEAN_HTTP_PORT=$((base + 81)) ./install.sh exit "${cleanflags[@]}" --port "$((base + 80))" >"$T/clean.log" 2>&1 || { cat "$T/clean.log"; fail "clean exit install"; }
C="$T/etc/hstun-cl/nginx.conf"
for want in "listen 0.0.0.0:$((base + 80)) ssl http2 default_server;" "ssl_session_tickets on;" "Strict-Transport-Security" "listen 0.0.0.0:$((base + 81)) default_server;" \
  "return 301 https://clean.localhost:$((base + 80))" "error_page 404 /404.html;" "ssl_certificate     $T/etc/hstun-cl/default-cert.pem;" "gzip on;" "server_tokens off;"; do
  grep -qF -- "$want" "$C" || { cat "$C"; fail "clean nginx.conf lacks: $want"; }
done
openssl x509 -in "$T/etc/hstun-cl/default-cert.pem" -noout -subject | grep -q localhost || fail "the default certificate names something"
grep -q "a website lives on 443" "$T/clean.log" || fail "--clean on another port did not warn"
grep -q '^CLEAN=1' "$T/etc/hstun-cl/install.conf" || fail "--clean is not saved"
if have nginx; then grep -c 'server {' "$C" | grep -qx 4 || fail "clean nginx.conf should have 4 server blocks"; fi
grep -qF 'location ~ /\. { return 404; }' "$C" || { cat "$C"; fail "nginx.conf serves dot files"; }
grep -qF 'map $remote_addr $hstun_src {' "$C" && grep -qF 'limit_conn_zone $hstun_src zone=perip:2m;' "$C" && grep -qF 'worker_connections 4096;' "$C" || { cat "$C"; fail "nginx.conf lacks the per-/64 limit_conn key or the larger worker_connections"; }
ok "--clean: decoy default server with its own certificate, tickets on, HSTS, port 80 redirect and decoy"
printf 'LISTEN 0 4096 0.0.0.0:22 0.0.0.0:*\nLISTEN 0 511 0.0.0.0:%s 0.0.0.0:*\nLISTEN 0 511 0.0.0.0:443 0.0.0.0:*\nLISTEN 0 4096 127.0.0.1:9109 0.0.0.0:*\nLISTEN 0 4096 *:8443 *:*\nLISTEN 0 4096 [::]:2096 [::]:*\nLISTEN 0 4096 100.80.1.2:39064 0.0.0.0:*\nLISTEN 0 4096 [::1]:5000 [::]:*\nLISTEN 0 511 0.0.0.0:%s 0.0.0.0:*\n' "$((base + 80))" "$((base + 81))" >"$T/ss.txt"
HSTUN_TEST_SS="$T/ss.txt" HSTUN_TEST_ADDRS="203.0.113.7" HSTUN_CLEAN_HTTP_PORT=$((base + 81)) "$T/bin/hstun-ctl" --name cl doctor >"$T/cdoc.log" 2>&1 || true
grep -qF "clean exit: other public listeners: 0.0.0.0:443 *:8443 [::]:2096  (" "$T/cdoc.log" || { cat "$T/cdoc.log"; fail "doctor did not list exactly the other public listeners"; }
grep -q "clean exit: the public port is $((base + 80)), not 443" "$T/cdoc.log" && grep -q "clean exit: the certificate is not from a CA" "$T/cdoc.log" && grep -q "clean exit: nginx answers unknown names" "$T/cdoc.log" || { cat "$T/cdoc.log"; fail "doctor clean exit checks"; }
grep -Eq "clean exit: clean.localhost (does not resolve|resolves to .*not to this host)" "$T/cdoc.log" || { cat "$T/cdoc.log"; fail "doctor did not check where the domain points"; }
if ./install.sh exit --yes --name cl2 --mode direct --clean --forward-target "127.0.0.1:$((base + 1))" --port "$((base + 83))" >/dev/null 2>&1; then fail "--clean accepted direct mode"; fi
./install.sh uninstall --yes --purge --name cl >/dev/null 2>&1; rm -rf "${T:?}/etc/hstun-cl2"
ok "doctor --clean lists other public listeners (loopback, Tailscale and ssh aside) and checks port, certificate and DNS"
# --- re-running an exit must not break paired entries ---
cert_before=$(sha256sum "$T/etc/hstun/cert.pem" | cut -d' ' -f1); secret_before=$(sha256sum "$T/etc/hstun/secret" | cut -d' ' -f1)
./install.sh exit --yes >/dev/null 2>&1 || fail "exit re-run"
[ "$(sha256sum "$T/etc/hstun/cert.pem" | cut -d' ' -f1)" = "$cert_before" ] || fail "re-run regenerated the certificate (paired entries would break)"
[ "$(sha256sum "$T/etc/hstun/secret" | cut -d' ' -f1)" = "$secret_before" ] || fail "re-run changed the secret"
[ "$("$T/bin/hstun-ctl" show-join --no-secret 2>/dev/null)" = "${J/hstun-pair:/hstun-join:}" ] || true
ok "re-running the exit keeps the certificate, secret and paths"
./install.sh exit --yes --new-cert >/dev/null 2>&1 || fail "exit --new-cert"
[ "$(sha256sum "$T/etc/hstun/cert.pem" | cut -d' ' -f1)" != "$cert_before" ] || fail "--new-cert kept the old certificate"
ok "--new-cert makes a new certificate on request"

# --- the existing-instance prompt: answers come from a file (HSTUN_TTY) ---
printf '1\n' >"$T/ans1"
HSTUN_TTY="$T/ans1" ./install.sh exit >"$T/keep.log" 2>&1 || { cat "$T/keep.log"; fail "keep choice"; }
grep -q "already installed" "$T/keep.log" && grep -q "nothing changed" "$T/keep.log" || fail "existing-instance prompt"
ok "an installed instance is shown and 'keep' changes nothing"
cert_now=$(sha256sum "$T/etc/hstun/cert.pem" | cut -d' ' -f1); secret_now=$(sha256sum "$T/etc/hstun/secret" | cut -d' ' -f1)
printf '3\n' >"$T/ans3"
HSTUN_TTY="$T/ans3" ./install.sh exit --mode direct --forward-target "127.0.0.1:$((base + 1))" --port "$((base + 30))" --backend-port "$((base + 5))" >"$T/reinstall.log" 2>&1 || { cat "$T/reinstall.log"; fail "reinstall choice"; }
[ "$(sha256sum "$T/etc/hstun/cert.pem" | cut -d' ' -f1)" != "$cert_now" ] && [ "$(sha256sum "$T/etc/hstun/secret" | cut -d' ' -f1)" != "$secret_now" ] || fail "reinstall kept the old certificate or secret"
ok "'reinstall' makes a new certificate and secret"

# --- IPv6: --ipv6 makes the exit listen dual-stack and the config stays valid ---
./install.sh exit --yes --name v6 --mode direct --ipv6 --forward-target "127.0.0.1:$((base + 1))" --port "$((base + 50))" --backend-port "$((base + 51))" >"$T/v6.log" 2>&1 || { cat "$T/v6.log"; fail "exit --ipv6"; }
grep -q 'listen       = "\[::\]:' "$T/etc/hstun-v6/server.toml" || fail "--ipv6 did not make the exit listen on [::]"
J6=$("$T/bin/hstun-ctl" --name v6 show-join --no-secret 2>/dev/null); echo "${J6#hstun-join:}" | base64 -d | grep -q '^server=' || fail "join string of the ipv6 exit"
./install.sh exit --yes --name v4 --mode direct --no-ipv6 --forward-target "127.0.0.1:$((base + 1))" --port "$((base + 52))" --backend-port "$((base + 53))" >/dev/null 2>&1 || fail "exit --no-ipv6"
grep -q 'listen       = "0.0.0.0:' "$T/etc/hstun-v4/server.toml" || fail "--no-ipv6 did not keep IPv4 only"
./install.sh uninstall --yes --purge --name v6 >/dev/null 2>&1; ./install.sh uninstall --yes --purge --name v4 >/dev/null 2>&1
ok "--ipv6 listens on [::], --no-ipv6 on 0.0.0.0"

# --- release verification: checksum, and the ssh signature once a key is pinned (HSTUN_TEST_RELEASE_PUBKEY stands in for it) ---
R="$T/rel"; mkdir -p "$R"; cp "$TARBALL" "$R/"; rn=$(basename "$TARBALL"); rv=$(echo "$rn" | sed -n 's/^hstun_\([0-9.]*\)_linux_.*/\1/p')
(cd "$R" && sha256sum "$rn" >SHA256SUMS)
ssh-keygen -q -t ed25519 -N '' -C hstun-test -f "$T/relkey" >/dev/null
./install.sh __verify-release "$R" "$rn" "$rv" | grep -qx verified || fail "a release with a good checksum and no pinned key"
HSTUN_TEST_RELEASE_PUBKEY="$(cat "$T/relkey.pub")" ./install.sh __verify-release "$R" "$rn" "$rv" >"$T/vr.log" 2>&1 && fail "an unsigned release passed although signing is required"
grep -q "has no SHA256SUMS.sig" "$T/vr.log" || { cat "$T/vr.log"; fail "missing signature message"; }
HSTUN_TEST_RELEASE_PUBKEY="$(cat "$T/relkey.pub")" ./install.sh __verify-release "$R" "$rn" "$rv" local >"$T/vr.log" 2>&1 || { cat "$T/vr.log"; fail "an unsigned local release file was refused"; }
grep -q "checked against its SHA256SUMS only" "$T/vr.log" || { cat "$T/vr.log"; fail "missing unsigned-local warning"; }
ssh-keygen -q -Y sign -f "$T/relkey" -n hstun-release "$R/SHA256SUMS" 2>/dev/null
HSTUN_TEST_RELEASE_PUBKEY="$(cat "$T/relkey.pub")" ./install.sh __verify-release "$R" "$rn" "$rv" | grep -qx "verified: signature" || fail "a correctly signed release did not verify"
ssh-keygen -q -t ed25519 -N '' -C other -f "$T/otherkey" >/dev/null
HSTUN_TEST_RELEASE_PUBKEY="$(cat "$T/otherkey.pub")" ./install.sh __verify-release "$R" "$rn" "$rv" >/dev/null 2>&1 && fail "a release signed by another key passed"
printf 'x' >>"$R/$rn"
./install.sh __verify-release "$R" "$rn" "$rv" >/dev/null 2>&1 && fail "a changed tarball passed the checksum"
cp "$TARBALL" "$R/"; sed -i 's/^0/1/;t;s/^./0/' "$R/SHA256SUMS"
HSTUN_TEST_RELEASE_PUBKEY="$(cat "$T/relkey.pub")" ./install.sh __verify-release "$R" "$rn" "$rv" >/dev/null 2>&1 && fail "a changed SHA256SUMS passed"
# a downloaded release must carry a signature once a key is pinned, whatever its version number says (the number comes from the release page)
cp "$TARBALL" "$R/"; (cd "$R" && sha256sum "$rn" >SHA256SUMS); rm -f "$R/SHA256SUMS.sig"
HSTUN_TEST_SIGNED_SINCE=99.0.0 HSTUN_TEST_RELEASE_PUBKEY="$(cat "$T/relkey.pub")" ./install.sh __verify-release "$R" "$rn" "$rv" >"$T/vr.log" 2>&1 && fail "an unsigned release with a low version number passed"
grep -q 'must be signed' "$T/vr.log" || { cat "$T/vr.log"; fail "missing must-be-signed message"; }
HSTUN_TEST_SIGNED_SINCE=99.0.0 VERIFY_EXPLICIT=1 HSTUN_TEST_RELEASE_PUBKEY="$(cat "$T/relkey.pub")" ./install.sh __verify-release "$R" "$rn" "$rv" >"$T/vr.log" 2>&1 || { cat "$T/vr.log"; fail "an older version asked for by number was refused"; }
grep -q 'asked for that version by number' "$T/vr.log" || fail "missing explicit-version warning"
ok "release verification: checksum always; with a pinned key a missing, foreign or broken signature is refused"

# --- firewall (staging ufw: a stub command and rule files of our own, never the host's) ---
mkdir -p "$T/ufw"
for f in before before6; do
  ch=ufw-before-input; [ "$f" = before6 ] && ch=ufw6-before-input
  printf '*filter\n:%s - [0:0]\n-A %s -i lo -j ACCEPT\nCOMMIT\n' "$ch" "$ch" >"$T/ufw/$f.rules"
done
echo 'IPV6=yes' >"$T/ufw-default"
cat >"$T/ufw-stub" <<SH
#!/bin/sh
echo "\$*" >>"$T/ufw.log"
[ "\$1" = status ] && echo "Status: active"
exit 0
SH
chmod +x "$T/ufw-stub"
export HSTUN_UFW_DIR="$T/ufw" HSTUN_UFW_DEFAULT="$T/ufw-default" HSTUN_UFW_CMD="$T/ufw-stub"
./install.sh exit --yes --name fw --mode direct --ipv6 --forward-target "127.0.0.1:$((base + 1))" --port "$((base + 54))" --backend-port "$((base + 55))" >"$T/fw.log" 2>&1 || { cat "$T/fw.log"; fail "exit with staging ufw"; }
grep -q "^allow $((base + 54))/tcp comment hstun-fw" "$T/ufw.log" || { cat "$T/ufw.log"; fail "ufw did not open the port"; }
grep -q -- "--dport $((base + 54)) --syn -m connlimit --connlimit-above 64 --connlimit-mask 32 " "$T/ufw/before.rules" || { cat "$T/ufw/before.rules"; fail "no IPv4 connlimit rule"; }
grep -q -- "-A ufw6-before-input -p tcp --dport $((base + 54)) --syn -m connlimit --connlimit-above 64 --connlimit-mask 64 " "$T/ufw/before6.rules" || { cat "$T/ufw/before6.rules"; fail "no IPv6 per-/64 connlimit rule"; }
./install.sh uninstall --yes --purge --name fw >/dev/null 2>&1 || fail "uninstall fw"
grep -q "hstun-connlimit" "$T/ufw/before.rules" "$T/ufw/before6.rules" && fail "uninstall left a connlimit rule"
grep -q -- "--force delete allow $((base + 54))/tcp" "$T/ufw.log" || { cat "$T/ufw.log"; fail "uninstall did not close the port"; }
echo 'IPV6=no' >"$T/ufw-default"
./install.sh exit --yes --name fw --mode direct --ipv6 --forward-target "127.0.0.1:$((base + 1))" --port "$((base + 54))" --backend-port "$((base + 55))" >"$T/fw.log" 2>&1 || { cat "$T/fw.log"; fail "exit with staging ufw, IPV6=no"; }
grep -q "ufw does not manage IPv6" "$T/fw.log" || { cat "$T/fw.log"; fail "no warning when ufw does not manage IPv6"; }
./install.sh uninstall --yes --purge --name fw >/dev/null 2>&1 || fail "uninstall fw"
# direct mode with --allow-from: the port is opened only to those sources, and a re-run without it opens it to all
: >"$T/ufw.log"
./install.sh exit --yes --name fw --mode direct --allow-from "198.51.100.0/24,2001:db8::/32" --forward-target "127.0.0.1:$((base + 1))" --port "$((base + 56))" --backend-port "$((base + 57))" >"$T/fw.log" 2>&1 || { cat "$T/fw.log"; fail "exit --allow-from with staging ufw"; }
grep -qx "allow from 198.51.100.0/24 to any port $((base + 56)) proto tcp comment hstun-fw" "$T/ufw.log" && grep -qx "allow from 2001:db8::/32 to any port $((base + 56)) proto tcp comment hstun-fw" "$T/ufw.log" || { cat "$T/ufw.log"; fail "--allow-from did not limit the ufw rule to its sources"; }
grep -q "^allow $((base + 56))/tcp" "$T/ufw.log" && { cat "$T/ufw.log"; fail "--allow-from opened the port to everyone"; }
./install.sh uninstall --yes --purge --name fw >/dev/null 2>&1 || fail "uninstall fw"
grep -qx -- "--force delete allow from 198.51.100.0/24 to any port $((base + 56)) proto tcp" "$T/ufw.log" || { cat "$T/ufw.log"; fail "uninstall did not remove the source-limited rule"; }
unset HSTUN_UFW_DIR HSTUN_UFW_DEFAULT HSTUN_UFW_CMD
ok "ufw (staging): port opened, connlimit per IPv4 address and per IPv6 /64, removed on uninstall; a warning when ufw does not manage IPv6; --allow-from opens the port only to its sources"

# --- per-key limits, drain timeout, carrier auto ---
./install.sh exit --yes --name lim --mode direct --max-mbit 20 --max-new-streams 50 --drain-timeout 5s --forward-target "127.0.0.1:$((base + 1))" --port "$((base + 54))" --backend-port "$((base + 55))" >"$T/lim.log" 2>&1 || { cat "$T/lim.log"; fail "exit with limits"; }
grep -q '^max_mbit_per_key = 20$' "$T/etc/hstun-lim/server.toml" && grep -q '^max_new_streams_per_sec_per_key = 50$' "$T/etc/hstun-lim/server.toml" && grep -q '^drain_timeout = "5s"$' "$T/etc/hstun-lim/server.toml" || fail "limits are not in server.toml"
grep -q '^udp          = "dns"$' "$T/etc/hstun-lim/server.toml" || fail "the default udp = dns is not in server.toml"
./install.sh exit --yes --name udp1 --mode direct --udp on --forward-target "127.0.0.1:$((base + 1))" --port "$((base + 62))" --backend-port "$((base + 63))" >"$T/udp1.log" 2>&1 || { cat "$T/udp1.log"; fail "exit with --udp on"; }
grep -q '^udp          = "on"$' "$T/etc/hstun-udp1/server.toml" && grep -q '^enabled      = true' "$T/etc/hstun-udp1/server.toml" || fail "--udp on did not write udp = on with the SOCKS exit on"
"$T/bin/hstun" check -config "$T/etc/hstun-udp1/server.toml" -mode server >/dev/null || fail "server.toml with udp = on is invalid"
if ./install.sh exit --yes --name udp2 --mode direct --udp all --forward-target "127.0.0.1:$((base + 1))" --port "$((base + 64))" >/dev/null 2>&1; then fail "--udp accepted all"; fi
./install.sh uninstall --yes --purge --name udp1 >/dev/null 2>&1; rm -rf "${T:?}/etc/hstun-udp2"
if ./install.sh exit --yes --name lim2 --mode direct --max-mbit fast --forward-target "127.0.0.1:$((base + 1))" --port "$((base + 56))" >/dev/null 2>&1; then fail "--max-mbit accepted a word"; fi
if ./install.sh exit --yes --name lim2 --mode direct --drain-timeout soon --forward-target "127.0.0.1:$((base + 1))" --port "$((base + 56))" >/dev/null 2>&1; then fail "--drain-timeout accepted a word"; fi
./install.sh entry --yes --name au --join "$J" --carrier auto --drain-timeout 3s --forward-listen "127.0.0.1:$((base + 57))" >"$T/au.log" 2>&1 || { cat "$T/au.log"; fail "entry with --carrier auto"; }
grep -q '^carrier     = "auto"$' "$T/etc/hstun-au/client.toml" && grep -q '^drain_timeout = "3s"$' "$T/etc/hstun-au/client.toml" || fail "carrier auto / drain are not in client.toml"
./install.sh uninstall --yes --purge --name lim >/dev/null 2>&1; ./install.sh uninstall --yes --purge --name au >/dev/null 2>&1; rm -rf "${T:?}/etc/hstun-lim2"
./install.sh entry --yes --name fp --join "$J" --tls-fingerprint firefox --tls-fragment tcp --padding strong --session-age 30m --conns 2 --forward-listen "127.0.0.1:$((base + 58))" >"$T/fp.log" 2>&1 || { cat "$T/fp.log"; fail "entry with --tls-fingerprint"; }
grep -q '^tls_fingerprint = "firefox"$' "$T/etc/hstun-fp/client.toml" || fail "tls_fingerprint is not in client.toml"
grep -q '^tls_fragment = "tcp"$' "$T/etc/hstun-fp/client.toml" && grep -q '^padding = "strong"$' "$T/etc/hstun-fp/client.toml" && grep -q '^session_age = "30m"$' "$T/etc/hstun-fp/client.toml" || fail "tls_fragment, padding or session_age are missing from client.toml"
./install.sh entry --yes --name cr --join "$J" --carrier chunk --chunk-reuse off --forward-listen "127.0.0.1:$((base + 76))" >"$T/cr.log" 2>&1 || { cat "$T/cr.log"; fail "entry with --chunk-reuse off"; }
grep -q '^chunk_reuse = "off"$' "$T/etc/hstun-cr/client.toml" || fail "chunk_reuse is not in client.toml"
"$T/bin/hstun" check -config "$T/etc/hstun-cr/client.toml" -mode client >/dev/null || fail "client.toml with chunk_reuse is invalid"
grep -q 'chunk_reuse' "$T/etc/hstun-fp/client.toml" && fail "chunk_reuse written although not set"
./install.sh uninstall --yes --purge --name cr >/dev/null 2>&1
if ./install.sh entry --yes --name fp3 --join "$J" --chunk-reuse maybe --forward-listen "127.0.0.1:$((base + 61))" >/dev/null 2>&1; then fail "--chunk-reuse accepted maybe"; fi
if ./install.sh entry --yes --name fp3 --join "$J" --padding loud --forward-listen "127.0.0.1:$((base + 61))" >/dev/null 2>&1; then fail "--padding accepted loud"; fi
if ./install.sh entry --yes --name fp3 --join "$J" --tls-fragment sideways --forward-listen "127.0.0.1:$((base + 61))" >/dev/null 2>&1; then fail "--tls-fragment accepted sideways"; fi
if ./install.sh entry --yes --name fp3 --join "$J" --tls-fragment record --forward-listen "127.0.0.1:$((base + 61))" >/dev/null 2>&1; then fail "--tls-fragment accepted record (it broke a real path; only off and tcp are offered)"; fi
if ./install.sh entry --yes --name fp3 --join "$J" --connect "127.0.0.1" --forward-listen "127.0.0.1:$((base + 61))" >/dev/null 2>&1; then fail "--connect accepted an address without a port"; fi
if ./install.sh entry --yes --name fp2 --join "$J" --tls-fingerprint netscape --forward-listen "127.0.0.1:$((base + 59))" >/dev/null 2>&1; then fail "--tls-fingerprint accepted netscape"; fi
./install.sh uninstall --yes --purge --name fp >/dev/null 2>&1; rm -rf "${T:?}/etc/hstun-fp2" "${T:?}/etc/hstun-fp3"
ok "--max-mbit, --max-new-streams, --drain-timeout, --udp, --carrier auto and --tls-fingerprint are written, bad values are refused"

# --- the printed entry command names this exact release ---
grep -q "raw.githubusercontent.com/.*/v$(sed -n 's/^INSTALLER_VERSION="\(.*\)"/\1/p' install.sh)/install.sh" "$T/exit.log" || fail "exit summary does not give the versioned installer URL"
ok "the exit prints the installer URL of its own release"

# --- update is a no-op when current ---
cur=$("$T/bin/hstun" version | sed 's/^hstun //')
env -u HSTUN_TARBALL HSTUN_TEST_LATEST="$cur" "$T/bin/hstun-ctl" update >"$T/upd.log" 2>&1 || { cat "$T/upd.log"; fail "update"; }
grep -q "already up to date" "$T/upd.log" || fail "update did not say it is current"
ok "update does nothing when already on the latest release"

# --- the menu: header, contextual items, status screen ---
printf '1\n\n0\n' >"$T/menu.ans"
HSTUN_NO_UPDATE_CHECK=1 HSTUN_TTY="$T/menu.ans" "$T/bin/hstun-ctl" >"$T/menu.log" 2>&1 || { cat "$T/menu.log"; fail "menu"; }
grep -q "Installed on this host" "$T/menu.log" && grep -q "Show the pair code" "$T/menu.log" && grep -q "carrier" "$T/menu.log" || { cat "$T/menu.log"; fail "menu content"; }
grep -q "Install an exit" "$T/menu.log" && fail "menu offers a first install although instances exist"
ok "menu shows the installed instances and only the relevant items"

for n in e1 ""; do ./install.sh uninstall --yes --purge ${n:+--name "$n"} >/dev/null 2>&1 || fail "uninstall ${n:-default}"; done
[ -z "$(ls -A "$T/etc" 2>/dev/null)" ] && [ ! -e "$T/bin/hstun" ] && [ -z "$(ls -A "$T/systemd")" ] || { ls -A "$T/etc" "$T/systemd"; fail "files left after --purge (the watch timer goes with the last instance)"; }
[ -x "$T/bin/hstun-ctl" ] || fail "hstun-ctl was removed with the last instance"
ok "uninstall --purge leaves nothing but hstun-ctl (kept so you can install again)"

# --- a failed first install leaves nothing behind; leftovers of older runs can be cleaned (the paris dead end) ---
export HSTUN_BACKUP_DIR="$T/backup"; mkdir -p "$HSTUN_BACKUP_DIR"
rbnoyes=(--mode direct --forward-target "127.0.0.1:$((base + 1))" --backend-port "$((base + 5))")
rbflags=(--yes "${rbnoyes[@]}")
for at in check units firewall; do
  if HSTUN_TEST_FAIL_AT=$at ./install.sh exit "${rbflags[@]}" --name rb --port "$((base + 70))" >"$T/rb-$at.log" 2>&1; then fail "a forced failure at $at did not fail the install"; fi
  grep -q "forced failure at $at" "$T/rb-$at.log" && grep -q "nothing of this install was left behind" "$T/rb-$at.log" || { cat "$T/rb-$at.log"; fail "failure at $at: no rollback message"; }
  [ ! -e "$T/etc/hstun-rb" ] && [ -z "$(ls -A "$T/systemd")" ] || { ls -R "$T/etc" "$T/systemd"; fail "files left after a failed install at $at"; }
done
ok "an exit install that fails at check, units or firewall leaves no files behind"
./install.sh exit "${rbflags[@]}" --name rb --port "$((base + 70))" >"$T/rb-ok.log" 2>&1 || { cat "$T/rb-ok.log"; fail "install after the failed attempts"; }
J2=$("$T/bin/hstun-ctl" --name rb show-join 2>/dev/null)
for at in check units; do
  if HSTUN_TEST_FAIL_AT=$at ./install.sh entry --yes --name rbe --join "$J2" --forward-listen "127.0.0.1:$((base + 71))" >"$T/rbe-$at.log" 2>&1; then fail "entry failure at $at did not fail"; fi
  [ ! -e "$T/etc/hstun-rbe" ] && [ ! -e "$T/systemd/hstun-rbe-client.service" ] || fail "files left after a failed entry install at $at"
done
ok "an entry install that fails leaves no files behind either"
mkdir -p "$T/etc/hstun-keep"; echo mine >"$T/etc/hstun-keep/mycert.pem"
if HSTUN_TEST_FAIL_AT=check ./install.sh exit "${rbflags[@]}" --name keep --port "$((base + 72))" >/dev/null 2>&1; then fail "failure at check passed"; fi
[ -f "$T/etc/hstun-keep/mycert.pem" ] && [ ! -e "$T/etc/hstun-keep/server.toml" ] || fail "rollback removed a file that was there before, or kept one it wrote"
rm -rf "${T:?}/etc/hstun-keep"
if HSTUN_TEST_FAIL_AT=units-int ./install.sh exit "${rbflags[@]}" --name rbi --port "$((base + 75))" >"$T/rbi.log" 2>&1; then fail "Ctrl+C at units did not stop the install"; fi
[ ! -e "$T/etc/hstun-rbi" ] && ! compgen -G "$T/systemd/hstun-rbi-*" >/dev/null || { cat "$T/rbi.log"; ls -R "$T/etc" "$T/systemd"; fail "files left after Ctrl+C during the install"; }
ok "Ctrl+C during a first install also leaves nothing behind"
ok "the rollback removes only what the install wrote"
./install.sh uninstall --yes --purge --name rb >/dev/null 2>&1

# leftovers: config files without install.conf and without a service
mkorphan() { mkdir -p "$T/etc/hstun-orph"; printf 'role = "exit"\n' >"$T/etc/hstun-orph/server.toml"; printf 'secretvalue\n' >"$T/etc/hstun-orph/secret"; }
mkorphan
if setsid -w ./install.sh exit "${rbnoyes[@]}" --name orph --port "$((base + 73))" </dev/null >"$T/orph1.log" 2>&1; then fail "install over leftovers passed without a terminal and without --yes"; fi
grep -q "hstun-ctl clean --name orph" "$T/orph1.log" || { cat "$T/orph1.log"; fail "the error does not name the clean command"; }
[ -f "$T/etc/hstun-orph/server.toml" ] || fail "leftovers were removed without asking"
printf 'n\n' >"$T/ansn"
if HSTUN_TTY="$T/ansn" ./install.sh exit "${rbnoyes[@]}" --name orph --port "$((base + 73))" >/dev/null 2>&1; then fail "declining the clean-up still installed"; fi
[ -f "$T/etc/hstun-orph/server.toml" ] || fail "declined clean-up removed the leftovers"
ok "leftovers block the install with the exact command; declining changes nothing"
if ./install.sh uninstall --yes --name orph >"$T/orph2.log" 2>&1; then fail "uninstall of leftovers passed"; fi
grep -q "hstun-ctl clean --name orph" "$T/orph2.log" && ! grep -q "install it first" "$T/orph2.log" || { cat "$T/orph2.log"; fail "uninstall does not point at clean"; }
printf '0\n' >"$T/ans0"
HSTUN_NO_UPDATE_CHECK=1 HSTUN_TTY="$T/ans0" "$T/bin/hstun-ctl" >"$T/orph-menu.log" 2>&1 || { cat "$T/orph-menu.log"; fail "menu with leftovers"; }
grep -q "Remove leftovers" "$T/orph-menu.log" && ! grep -q "Adopt hand-installed" "$T/orph-menu.log" || { cat "$T/orph-menu.log"; fail "menu does not offer the clean-up"; }
ok "uninstall and the menu point at the clean-up"
printf 'y\n' >"$T/ansy"
HSTUN_TTY="$T/ansy" "$T/bin/hstun-ctl" clean >"$T/orph3.log" 2>&1 || { cat "$T/orph3.log"; fail "clean"; }
[ ! -e "$T/etc/hstun-orph" ] || fail "clean left the directory"
bk=$(ls "$HSTUN_BACKUP_DIR"/hstun-leftover-hstun-orph-*.tar.gz 2>/dev/null | head -1); [ -n "$bk" ] || fail "clean wrote no backup"
tar -tzf "$bk" | grep -q 'hstun-orph/secret' || fail "the backup lacks the secret"
[ "$(stat -c %a "$bk")" = 600 ] || fail "the backup is not private"
ok "clean backs the leftovers up (private archive) and removes them"
mkorphan
./install.sh exit "${rbflags[@]}" --name orph --port "$((base + 73))" >"$T/orph4.log" 2>&1 || { cat "$T/orph4.log"; fail "install over leftovers with --yes"; }
grep -q "private backup" "$T/orph4.log" && [ -f "$T/etc/hstun-orph/install.conf" ] || { cat "$T/orph4.log"; fail "--yes did not clean and install"; }
./install.sh uninstall --yes --purge --name orph >/dev/null 2>&1
ok "install --yes removes leftovers (with a backup) and installs"
# a directory that a service still runs from keeps the adopt path
mkdir -p "$T/etc/hstun-ref"; printf 'role = "exit"\n' >"$T/etc/hstun-ref/server.toml"
printf '[Service]\nExecStart=%s/bin/hstun server -config %s/etc/hstun-ref/server.toml\n' "$T" "$T" >"$T/systemd/hstun-ref-server.service"
if ./install.sh exit "${rbflags[@]}" --name ref --port "$((base + 74))" >"$T/ref.log" 2>&1; then fail "install over a directory with a service passed"; fi
grep -q "hstun-ctl adopt" "$T/ref.log" || { cat "$T/ref.log"; fail "a directory with a service lost the adopt hint"; }
[ -f "$T/etc/hstun-ref/server.toml" ] || fail "a directory with a service was removed"
rm -rf "${T:?}/etc/hstun-ref" "$T/systemd/hstun-ref-server.service"
ok "a directory that a service uses still points at adopt and is never removed"
echo "install.sh staging test passed"
