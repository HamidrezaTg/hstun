#!/usr/bin/env bash
# Staging test of `install.sh adopt`: hand-made layouts like the ones people build before using the installer
# (nginx-fronted exit with reload units; an entry whose unit and binary have custom names), then adopt, update,
# guard, forget and purge. No root, no systemd, nothing outside a temporary directory.
# Needs the tarball for this machine's CPU (run scripts/package.sh first, or pass HSTUN_TARBALL).
set -euo pipefail
cd "$(dirname "$0")/.."
arch=$(uname -m); case "$arch" in x86_64) arch=amd64 ;; aarch64) arch=arm64 ;; esac
TARBALL="${HSTUN_TARBALL:-$(ls dist/hstun_*_linux_"$arch".tar.gz 2>/dev/null | head -1)}"
[ -f "$TARBALL" ] || { echo "test-adopt: no tarball (run scripts/package.sh)" >&2; exit 1; }
T=$(mktemp -d)
trap 'rm -rf "$T"' EXIT
export HSTUN_TEST=1 HSTUN_ETC_BASE="$T/etc" HSTUN_BIN_DIR="$T/bin" HSTUN_SHARE_DIR="$T/share" HSTUN_WWW_DIR="$T/www" HSTUN_SYSTEMD_DIR="$T/systemd" HSTUN_TARBALL="$TARBALL"
mkdir -p "$T/systemd" "$T/etc/hstun" "$T/etc/hstun-cf" "$T/bin" "$T/www/decoy" "$T/old"
ok() { echo "ok   $*"; }
fail() { echo "FAIL $*" >&2; exit 1; }
has() { grep -q -- "$2" "$1" || fail "$1 lacks: $2"; }

tar -xzf "$TARBALL" -C "$T/old"
# the "old" binaries differ from the release by one trailing byte, so replacing them is observable
cp "$T/old/hstun" "$T/bin/hstun"; printf 'x' >>"$T/bin/hstun"
cp "$T/old/hstun" "$T/bin/hstun-chunk"; printf 'y' >>"$T/bin/hstun-chunk"
chmod 0755 "$T/bin/hstun" "$T/bin/hstun-chunk"
"$T/old/hstun" keygen -out "$T/etc/hstun/secret" >/dev/null
"$T/old/hstun" keygen -out "$T/etc/hstun-cf/secret" >/dev/null

cat >"$T/etc/hstun/server.toml" <<EOF
[server]
role         = "exit"
listen       = "127.0.0.1:24083"
trust_proxy  = "loopback"
carriers     = ["ws", "http"]
ws_path      = "/aa11/bb22"
http_path    = "/cc33/dd44"
decoy_dir    = "$T/www/decoy"
secret_files = ["$T/etc/hstun/secret"]
admin_listen = "127.0.0.1:9199"

[[forward]]
name   = "x1"
target = "127.0.0.1:19990"

[socks_exit]
enabled = false   # made by hand: user add must switch it on and keep the rest
allow_ports = [8443]
EOF
cat >"$T/etc/hstun/nginx.conf" <<EOF
events {}
http { server { listen 2083 ssl; server_name hel.example.org; } }
EOF
cat >"$T/etc/hstun-cf/client.toml" <<EOF
[client]
role        = "entry"
server      = "bpd.example.org:443"
connect     = ["104.21.43.22:443", "104.16.0.1:443"]
carrier     = "chunk"
ws_path     = "/aa11/bb22"
http_path   = "/cc33/dd44"
secret_file = "$T/etc/hstun-cf/secret"
name        = "irvps-chunk"
tls_verify  = "system"
admin_listen = "127.0.0.1:9198"

[[forward]]
name   = "x1"
listen = "127.0.0.1:20155"
EOF
cat >"$T/systemd/hstun-server.service" <<EOF
[Service]
User=hstunsvc
ExecStart=$T/bin/hstun server -config $T/etc/hstun/server.toml
EOF
cat >"$T/systemd/hstun-nginx.service" <<EOF
[Service]
ExecStart=/usr/sbin/nginx -c $T/etc/hstun/nginx.conf -g 'daemon off;'
EOF
cat >"$T/systemd/hstun-nginx-reload.service" <<EOF
[Service]
ExecStart=/bin/systemctl reload hstun-nginx.service
EOF
printf '[Path]\nPathChanged=/etc/x\n' >"$T/systemd/hstun-nginx-reload.path"
printf '[Timer]\nOnCalendar=daily\n' >"$T/systemd/hstun-nginx-reload.timer"
cat >"$T/systemd/hstun-chunk.service" <<EOF
[Service]
ExecStart=$T/bin/hstun-chunk client -config $T/etc/hstun-cf/client.toml
EOF
printf '[Service]\nExecStart=/usr/bin/other thing\n' >"$T/systemd/hstun-unrelated.service"

# 1. dry run changes nothing
./install.sh adopt --dry-run >"$T/dry.log" 2>&1 || { cat "$T/dry.log"; fail "dry run"; }
has "$T/dry.log" "would adopt hstun-server.service as instance default: role exit, mode nginx"
has "$T/dry.log" "would adopt hstun-chunk.service as instance cf: role entry"
has "$T/dry.log" "units: hstun-server.service hstun-nginx.service hstun-nginx-reload.service hstun-nginx-reload.path hstun-nginx-reload.timer"
[ ! -e "$T/etc/hstun/install.conf" ] && [ ! -e "$T/bin/hstun-ctl" ] || fail "dry run wrote files"
ok "dry run lists both instances and writes nothing"

# 2. adopt
cp "$T/bin/hstun" "$T/bin.hstun.before"; cp "$T/systemd/hstun-server.service" "$T/unit.before"; cp "$T/etc/hstun/server.toml" "$T/server.before"
./install.sh adopt >"$T/adopt.log" 2>&1 || { cat "$T/adopt.log"; fail "adopt"; }
for f in "$T/etc/hstun/install.conf" "$T/etc/hstun-cf/install.conf" "$T/bin/hstun-ctl"; do [ -e "$f" ] || fail "missing $f"; done
has "$T/etc/hstun/install.conf" "^ADOPTED=1"
has "$T/etc/hstun/install.conf" "^DOMAIN=hel.example.org"
has "$T/etc/hstun/install.conf" "^PORT=2083"
has "$T/etc/hstun/install.conf" "^BACKEND_PORT=24083"
has "$T/etc/hstun-cf/install.conf" "^ADOPT_BIN=$T/bin/hstun-chunk"
has "$T/etc/hstun-cf/install.conf" "^FORWARD_LISTEN=127.0.0.1:20155"
has "$T/etc/hstun-cf/install.conf" '^CONNECT=104.21.43.22:443\\,104.16.0.1:443$' # a connect array becomes the comma list --connect takes
cmp -s "$T/bin/hstun" "$T/bin.hstun.before" && cmp -s "$T/systemd/hstun-server.service" "$T/unit.before" && cmp -s "$T/etc/hstun/server.toml" "$T/server.before" || fail "adopt changed live files"
ok "adopt registered both, live binary, unit and config untouched"
"$T/bin/hstun-ctl" adopt >"$T/again.log" 2>&1; has "$T/again.log" "already managed"
ok "adopt twice is harmless"

# 3. management works on adopted instances
"$T/bin/hstun-ctl" status >"$T/status.log" 2>&1 || fail "status"
has "$T/status.log" "(adopted)"
"$T/bin/hstun-ctl" --name cf status >"$T/status2.log" 2>&1 || fail "status cf"
has "$T/status2.log" "hstun-chunk.service"
J=$("$T/bin/hstun-ctl" show-join --no-secret); [ "${J#hstun-join:}" != "$J" ] || fail "show-join"
echo "${J#hstun-join:}" | base64 -d | grep -q "server=hel.example.org:2083" || fail "join content"
ok "status and show-join work on adopted instances"

# 3b. decoy regenerate on adopted exits: only into an existing decoy_dir, never editing their config
echo "old page" >"$T/www/decoy/index.html"
cp "$T/etc/hstun/server.toml" "$T/server.mid"
# a hand-made site (no .hstun-decoy marker, outside www/hstun-*) is not replaced without --force; a .prev it did not write is never deleted
mkdir -p "$T/www/decoy.prev"; echo "older hand-made" >"$T/www/decoy.prev/keep.html"
if "$T/bin/hstun-ctl" decoy regenerate --kind blog >"$T/regen0.log" 2>&1; then fail "regenerate replaced a hand-made site without --force"; fi
has "$T/regen0.log" "is not a site hstun-ctl generated"
[ "$(cat "$T/www/decoy/index.html")" = "old page" ] || fail "the refused regenerate touched the site"
"$T/bin/hstun-ctl" decoy regenerate --kind blog --force --yes >"$T/regen.log" 2>&1 || { cat "$T/regen.log"; fail "regenerate --force on the adopted exit"; }
[ -s "$T/www/decoy/404.html" ] && [ -f "$T/www/decoy/.hstun-decoy" ] && [ "$(cat "$T/www/decoy.prev/index.html")" = "old page" ] || fail "regenerate did not write the new site (with its marker) or keep the old one as .prev"
ls -d "$T/www/decoy.prev-"* >/dev/null 2>&1 && grep -qx "older hand-made" "$T"/www/decoy.prev-*/keep.html || fail "the hand-made .prev was not moved aside"
cmp -s "$T/etc/hstun/server.toml" "$T/server.mid" || fail "regenerate changed the adopted config"
cp -p "$T/bin/hstun" "$T/bin.real"
printf '#!/bin/sh\n[ "$1" = decoy ] && { echo "usage: hstun keygen ..." >&2; exit 2; }\nexec %s "$@"\n' "$T/bin.real" >"$T/bin/hstun"
"$T/bin/hstun-ctl" decoy regenerate --force --yes >"$T/regen-old.log" 2>&1 || { cat "$T/regen-old.log"; fail "regenerate with a binary that has no generator"; }
has "$T/regen-old.log" "using the one in the release"
grep -q 'exec ' "$T/bin/hstun" || fail "regenerate replaced the binary the units run"
cp -p "$T/bin.real" "$T/bin/hstun"
mv "$T/www/decoy" "$T/www/decoy.away"
if "$T/bin/hstun-ctl" decoy regenerate >"$T/regen2.log" 2>&1; then fail "regenerate created a missing decoy_dir of an adopted exit"; fi
has "$T/regen2.log" "only regenerates into an existing directory"
[ ! -e "$T/www/decoy" ] || fail "regenerate created the directory anyway"
mv "$T/www/decoy.away" "$T/www/decoy"
mkdir -p "$T/etc/hstun-nd"; "$T/old/hstun" keygen -out "$T/etc/hstun-nd/secret" >/dev/null
sed -e '/^decoy_dir/d' -e "s#$T/etc/hstun/secret#$T/etc/hstun-nd/secret#" -e 's/24083/24084/' -e 's/9199/9197/' "$T/etc/hstun/server.toml" >"$T/etc/hstun-nd/server.toml"
printf '[Service]\nExecStart=%s/bin/hstun server -config %s/etc/hstun-nd/server.toml\n' "$T" "$T" >"$T/systemd/hstun-nd-server.service"
./install.sh adopt --unit hstun-nd-server.service >/dev/null 2>&1 || fail "adopt of the exit without decoy_dir"
cp "$T/etc/hstun-nd/server.toml" "$T/nd.before"
if "$T/bin/hstun-ctl" --name nd decoy regenerate >"$T/regen3.log" 2>&1; then fail "regenerate ran on an exit without decoy_dir"; fi
has "$T/regen3.log" "no decoy_dir"
cmp -s "$T/etc/hstun-nd/server.toml" "$T/nd.before" || fail "regenerate edited the config of an exit without decoy_dir"
"$T/bin/hstun-ctl" --name nd forget --yes >/dev/null 2>&1; rm -rf "$T/etc/hstun-nd" "$T/systemd/hstun-nd-server.service"
ok "decoy regenerate on adopted exits: into the existing decoy_dir with .prev; no decoy_dir or a missing one is refused, configs untouched"

# 4. an install must never overwrite an adopted or unmanaged setup
if ./install.sh exit --yes --forward-target 127.0.0.1:1 >"$T/guard.log" 2>&1; then fail "install over adopted succeeded"; fi
has "$T/guard.log" "was adopted"
mkdir -p "$T/etc/hstun-zz"; echo "[server]" >"$T/etc/hstun-zz/server.toml"
printf '[Service]\nExecStart=%s/bin/hstun server -config %s/etc/hstun-zz/server.toml\n' "$T" "$T" >"$T/systemd/hstun-zz-server.service"
if ./install.sh exit --yes --name zz --forward-target 127.0.0.1:1 >"$T/guard2.log" 2>&1; then fail "install over unmanaged succeeded"; fi
has "$T/guard2.log" "not installed by hstun-ctl"
cmp -s "$T/etc/hstun/server.toml" "$T/server.before" || fail "guard did not protect the config"
[ -f "$T/etc/hstun-zz/server.toml" ] || fail "the unmanaged setup was removed"
rm -rf "$T/etc/hstun-zz" "$T/systemd/hstun-zz-server.service"
ok "install refuses adopted and unmanaged setups"

# 5. update: preflight protects, then both binaries are replaced with .prev kept
cp "$T/etc/hstun-cf/client.toml" "$T/client.good"
echo 'bogus_key = 1' >>"$T/etc/hstun-cf/client.toml"
cp "$T/bin/hstun-chunk" "$T/chunk.before"
if "$T/bin/hstun-ctl" update --all >"$T/upd-bad.log" 2>&1; then fail "update accepted a bad config"; fi
cmp -s "$T/bin/hstun-chunk" "$T/chunk.before" && cmp -s "$T/bin/hstun" "$T/bin.hstun.before" || fail "failed preflight still replaced a binary"
ok "update stops before replacing anything when a config is rejected"
cp "$T/client.good" "$T/etc/hstun-cf/client.toml"
"$T/bin/hstun-ctl" update --all --dry-run >"$T/upd-dry.log" 2>&1 || { cat "$T/upd-dry.log"; fail "update --dry-run"; }
cmp -s "$T/bin/hstun-chunk" "$T/chunk.before" && cmp -s "$T/bin/hstun" "$T/bin.hstun.before" || fail "update --dry-run replaced a binary"
has "$T/upd-dry.log" "nothing was installed or restarted"
has "$T/upd-dry.log" "would restart instance cf"
ok "update --dry-run reports the plan and changes nothing"
"$T/bin/hstun-ctl" update --all >"$T/upd.log" 2>&1 || { cat "$T/upd.log"; fail "update"; }
cmp -s "$T/bin/hstun" "$T/old/hstun" && cmp -s "$T/bin/hstun-chunk" "$T/old/hstun" || fail "binaries not replaced"
cmp -s "$T/bin/hstun.prev" "$T/bin.hstun.before" && cmp -s "$T/bin/hstun-chunk.prev" "$T/chunk.before" || fail ".prev copies wrong"
ok "update replaced shared and custom binaries, kept .prev"

# 6. device users on the adopted exit: targeted edits of the hand-made server.toml (never re-rendered), the
# hand-made users.tsv and user-master are used as they are, a broken edit is undone
"$T/bin/hstun" keygen -out "$T/etc/hstun/user-master" >/dev/null; chmod 0600 "$T/etc/hstun/user-master"
hand=$("$T/bin/hstun" userkey -master "$T/etc/hstun/user-master" -expires 30d | sed -n 's/^id=//p')
[ -n "$hand" ] || fail "userkey gave no id"
printf '%s\told-phone\t2026-11-01T10:00:00Z\t2030-01-01T00:00:00Z\t0\n' "$hand" >"$T/etc/hstun/users.tsv"
cp "$T/etc/hstun/server.toml" "$T/server.users.before"; master=$(sha256sum "$T/etc/hstun/user-master" | cut -d' ' -f1)
if HSTUN_TEST_FAIL_AT=user-edit "$T/bin/hstun-ctl" user add new-phone --yes >"$T/ubad.log" 2>&1; then fail "user add passed with an edit the binary rejects"; fi
grep -q "rejected the edited config" "$T/ubad.log" || { cat "$T/ubad.log"; fail "no message for the rejected edit"; }
cmp -s "$T/etc/hstun/server.toml" "$T/server.users.before" && [ ! -e "$T/etc/hstun/users-revoked" ] || fail "the rejected edit was not undone"
if HSTUN_TEST_HEALTH=fail "$T/bin/hstun-ctl" user add new-phone --yes >"$T/ubad2.log" 2>&1; then fail "user add passed with an unhealthy exit"; fi
grep -q "previous .* restored" "$T/ubad2.log" || { cat "$T/ubad2.log"; fail "no message for the undone edit"; }
cmp -s "$T/etc/hstun/server.toml" "$T/server.users.before" || fail "the edit was not undone after a failed health check"
ls "$T/etc/hstun"/server.toml.bak-* >/dev/null 2>&1 || fail "no timestamped backup of server.toml"
ok "user add on an adopted exit: an edit hstun check rejects, or an exit that does not come back, is undone"
"$T/bin/hstun-ctl" user add new-phone --mbit 10 --yes >"$T/uok.log" 2>&1 || { cat "$T/uok.log"; fail "user add on the adopted exit"; }
grep -q 'hstun-pair:' "$T/uok.log" || fail "no pair code"
cfg="$T/etc/hstun/server.toml"
grep -q "^user_master_files = \[\"$T/etc/hstun/user-master\"\]" "$cfg" && grep -q "^users_revoked_file = \"$T/etc/hstun/users-revoked\"" "$cfg" || { cat "$cfg"; fail "user key lines missing"; }
grep -q '^enabled = true' "$cfg" && grep -q '^allow_ports = \[8443\]' "$cfg" && grep -q '^udp = "dns"' "$cfg" && ! grep -q '^enabled = false' "$cfg" || { cat "$cfg"; fail "[socks_exit] not edited as expected"; }
[ "$(grep -c '^\[socks_exit\]' "$cfg")" = 1 ] && grep -q '^ws_path      = "/aa11/bb22"' "$cfg" && grep -q '^trust_proxy  = "loopback"' "$cfg" || fail "the hand-made config was rewritten, not edited"
"$T/bin/hstun" check -config "$cfg" -mode server >/dev/null || fail "edited config is invalid"
[ "$(sha256sum "$T/etc/hstun/user-master" | cut -d' ' -f1)" = "$master" ] || fail "the hand-made user-master was replaced"
grep -q '^USERS=1' "$T/etc/hstun/install.conf" || fail "install.conf does not record USERS=1"
"$T/bin/hstun-ctl" user list >"$T/ul.log" 2>&1 || fail "user list"
grep -Eq "^$hand +old-phone .* active " "$T/ul.log" && grep -Eq '^[0-9a-f]{12} +new-phone .* 10 +active ' "$T/ul.log" || { cat "$T/ul.log"; fail "user list does not show both users"; }
cp "$cfg" "$T/server.users.after"
"$T/bin/hstun-ctl" user add third --yes >/dev/null 2>&1 || fail "a second user add"
cmp -s "$cfg" "$T/server.users.after" || fail "a second user add edited the config again"
"$T/bin/hstun-ctl" user revoke old-phone >"$T/ur.log" 2>&1 || { cat "$T/ur.log"; fail "revoke the hand-made user"; }
grep -q "^$hand " "$T/etc/hstun/users-revoked" && grep -Eq "^$hand +old-phone .* revoked " <("$T/bin/hstun-ctl" user list 2>&1) || fail "revoke of the hand-made user"
ok "user add, list, revoke on an adopted exit: targeted edits, hand-made users.tsv and user-master used as they are"

# 7. forget, then purge
"$T/bin/hstun-ctl" --name cf forget --yes >/dev/null 2>&1 || fail "forget"
[ ! -e "$T/etc/hstun-cf/install.conf" ] && [ -e "$T/etc/hstun-cf/client.toml" ] && [ -e "$T/systemd/hstun-chunk.service" ] || fail "forget removed too much"
ok "forget removes only the registration"
"$T/bin/hstun-ctl" uninstall --purge --yes >/dev/null 2>&1 || fail "uninstall"
for f in "$T/systemd/hstun-server.service" "$T/systemd/hstun-nginx.service" "$T/systemd/hstun-nginx-reload.path" "$T/etc/hstun" "$T/bin/hstun"; do [ ! -e "$f" ] || fail "left $f"; done
[ -d "$T/www/decoy" ] || fail "purge deleted the adopted decoy directory"
[ -e "$T/systemd/hstun-chunk.service" ] || fail "uninstall touched another instance"
ok "purge removed the adopted exit only; the decoy directory and the other instance stay"
echo "test-adopt: all passed"
