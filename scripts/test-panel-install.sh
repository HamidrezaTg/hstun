#!/usr/bin/env bash
# Staging test of hstun-ctl panel and hstun-ctl node-agent: no root, no systemd, nothing outside a temporary directory.
# Installs the panel and the node agent from the release tarball, drives the panel commands, adopts a panel that was installed as the
# separate hsub project, updates and uninstalls. Needs the tarball for this machine's CPU (scripts/package.sh first, or HSTUN_TARBALL).
set -Eeuo pipefail
cd "$(dirname "$0")/.."
arch=$(uname -m); case "$arch" in x86_64) arch=amd64 ;; aarch64) arch=arm64 ;; esac
TARBALL="${HSTUN_TARBALL:-$(ls dist/hstun_*_linux_"$arch".tar.gz 2>/dev/null | head -1)}"
[ -f "$TARBALL" ] || { echo "test-panel-install: no tarball (run scripts/package.sh)" >&2; exit 1; }
T=$(mktemp -d)
trap 'rm -rf "$T"' EXIT
export HSTUN_TEST=1 HSTUN_ETC_BASE="$T/etc" HSTUN_BIN_DIR="$T/bin" HSTUN_SHARE_DIR="$T/share" HSTUN_WWW_DIR="$T/www" HSTUN_SYSTEMD_DIR="$T/systemd" HSTUN_STATE_BASE="$T/var" HSTUN_TARBALL="$TARBALL"
mkdir -p "$T/systemd" "$T/etc" "$T/var"
fail() { echo "FAIL: $*" >&2; exit 1; }
ok() { echo "ok   $*"; }
ctl() { bash "$PWD/install.sh" "$@"; }
section() { sed -n '/^\[panel\]/,$p' "$T/etc/hstun-panel/panel.toml"; }

echo "1. panel install"
ctl panel install --public-base https://sub.example.org --trust-proxy >"$T/out" 2>&1 || { cat "$T/out"; fail "panel install"; }
[ -x "$T/bin/hstun" ] && [ -x "$T/bin/hstun-ctl" ] || fail "the binary and hstun-ctl must be installed"
P="$T/etc/hstun-panel/panel.toml"
grep -q '^trust_proxy = true' "$P" || fail "trust_proxy"
grep -Eq '^base_path = "[0-9a-f]{16}"' "$P" || fail "random base_path"
grep -q "^users_file = \"$T/etc/hstun-panel/users.json\"" "$P" || fail "users_file"
grep -q "^data_dir = \"$T/var/hstun-panel\"" "$P" || fail "data_dir"
[ "$(stat -c %a "$T/etc/hstun-panel/users.json")" = 600 ] || fail "users.json mode"
U="$T/systemd/hstun-panel.service"
grep -q "ExecStart=$T/bin/hstun panel serve -config $P" "$U" || fail "unit ExecStart"
grep -q '^NoNewPrivileges=true' "$U" && grep -q '^StateDirectory=hstun-panel' "$U" && grep -q "^ReadWritePaths=$T/etc/hstun-panel" "$U" || fail "unit hardening and write access"
grep -q "ExecStart=$T/bin/hstun panel asn-update -config $P" "$T/systemd/hstun-panel-asn.service" || fail "asn unit"
grep -q '^OnCalendar=weekly' "$T/systemd/hstun-panel-asn.timer" || fail "asn timer"
base1=$(sed -n 's/^base_path = "\(.*\)"/\1/p' "$P" | head -1)
ok "panel installed: config with a random base path, hardened unit, ASN timer"

echo "2. commands pass through"
ctl panel user add alice --title Alice >"$T/out"
grep -q "https://sub.example.org/$base1/" "$T/out" || { cat "$T/out"; fail "user add url"; }
ctl panel user list | grep -q alice || fail "user list"
ctl panel node list | grep -q 'no nodes yet' || fail "node list"
ctl panel check | grep -q '1 users and 0 nodes' || fail "check counts"
if ctl panel inbound list >/dev/null 2>&1; then fail "inbound list without nodes"; fi
ctl panel status >/dev/null || fail "status"
ctl panel help | grep -q 'panel adopt-hsub' || fail "help"
ok "user, node, inbound and check reach hstun panel"

echo "3. reinstall keeps config and users"
ctl panel install >/dev/null 2>&1
[ "$(sed -n 's/^base_path = "\(.*\)"/\1/p' "$P" | head -1)" = "$base1" ] || fail "base_path changed on re-install"
ctl panel user list | grep -q alice || fail "user lost"
ok "a second install keeps the base path and the users"

echo "4. web panel: enable, account, disable"
grep -q '^enabled = false' <(section) || fail "the web panel must be off after install"
ctl panel web show | grep -q 'panel:    off' || fail "web show (off)"
if ctl panel web enable --tls-cert /x/c.pem >/dev/null 2>&1; then fail "web enable with a certificate but no key"; fi
ctl panel web enable --listen 127.0.0.1:18999 >"$T/out" 2>&1 || { cat "$T/out"; fail "web enable"; }
grep -q '^enabled = true' <(section) && grep -q '^listen = "127.0.0.1:18999"' <(section) || fail "panel keys not set"
[ "$(grep -c '^\[panel\]' "$P")" = 1 ] || fail "[panel] must exist once"
grep -q 'no admin account yet' "$T/out" || fail "no hint about the account"
ctl panel web set-password --random >"$T/out" || fail "set-password"
grep -q '^password: ' "$T/out" || fail "random password not shown"
[ "$(stat -c %a "$T/etc/hstun-panel/panel-auth.json")" = 600 ] || fail "panel-auth.json mode"
if grep -q "$(sed -n 's/^password: //p' "$T/out")" "$T/etc/hstun-panel/panel-auth.json"; then fail "the password is stored in clear text"; fi
ctl panel web show | grep -q 'account:  set' || fail "web show (account)"
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -days 2 -subj /CN=test -keyout "$T/k.pem" -out "$T/c.pem" >/dev/null 2>&1 || fail "openssl"
ctl panel web enable --tls-cert "$T/c.pem" --tls-key "$T/k.pem" >/dev/null 2>&1 || fail "web enable with tls"
grep -q "^tls_cert = \"$T/c.pem\"" "$P" || fail "tls_cert"
# a certificate that cannot be loaded is refused and the old config is back (a bad path used to stop the whole service at the next restart)
cp -p "$P" "$T/panel.before"
if ctl panel web enable --tls-cert /x/c.pem --tls-key /x/k.pem >"$T/out" 2>&1; then fail "a web enable with a missing certificate"; fi
grep -q 'previous configuration is back' "$T/out" || { cat "$T/out"; fail "no rollback message"; }
cmp -s "$P" "$T/panel.before" || fail "the config was not put back after a refused edit"
ctl panel web disable >/dev/null || fail "web disable"
grep -q '^enabled = false' <(section) || fail "not disabled"
sed -i '/^\[panel\]/,$d' "$P"
ctl panel web enable >/dev/null 2>&1 || fail "web enable on a config without a [panel] table"
grep -q '^\[panel\]' "$P" && grep -Eq '^base_path = "[0-9a-f]{16}"' <(section) || fail "the table was not added"
ctl panel web disable >/dev/null
ok "web enable/disable, a random admin password that is stored hashed, TLS keys, a missing table is added"

echo "5. node agent"
ctl node-agent install >/dev/null 2>&1 && fail "node-agent install without --listen"
ctl node-agent install --listen 127.0.0.1:18490 --advertise 100.64.0.9:18490 --allow 100.64.0.0/10 >"$T/out" 2>&1 || { cat "$T/out"; fail "node-agent install"; }
grep -q '^hsub-node:' "$T/out" || fail "no join string"
A="$T/etc/hstun-node-agent"
for f in agent.toml token key.pem cert.pem; do [ "$(stat -c %a "$A/$f")" = 600 ] || fail "agent $f mode"; done
grep -q '^allow = \["100.64.0.0/10"\]' "$A/agent.toml" || fail "agent allow"
grep -q "ExecStart=$T/bin/hstun node-agent serve -config $A/agent.toml" "$T/systemd/hstun-node-agent.service" || fail "agent unit"
ctl node-agent join | grep -q '^hsub-node:' || fail "join"
if ctl node-agent install --listen 127.0.0.1:18490 >/dev/null 2>&1; then fail "install over an existing agent"; fi
ctl node-agent rotate-token 2>/dev/null | grep -q '^hsub-node:' || fail "rotate-token"
ok "the agent installs with private files, prints the join string, refuses a second install"

echo "6. update restarts the panel and the agent"
ctl panel update >"$T/out" 2>&1 || { cat "$T/out"; fail "panel update"; }
grep -q 'updated:' "$T/out" || fail "no update message"
ctl node-agent update >/dev/null 2>&1 || fail "node-agent update"
ok "panel update and node-agent update"

echo "7. uninstall"
ctl node-agent uninstall --yes >/dev/null
[ ! -e "$T/systemd/hstun-node-agent.service" ] && [ -f "$A/agent.toml" ] || fail "agent uninstall keeps its files"
ctl node-agent uninstall --purge --yes >/dev/null 2>&1 || true
rm -rf "$A"
ctl panel uninstall --yes >/dev/null
[ ! -e "$T/systemd/hstun-panel.service" ] && [ -f "$T/etc/hstun-panel/users.json" ] || fail "panel uninstall keeps data"
ctl panel uninstall --purge --yes >/dev/null 2>&1
[ ! -e "$T/etc/hstun-panel" ] && [ ! -e "$T/var/hstun-panel" ] || fail "purge"
[ ! -e "$T/systemd/hstun-panel-asn.timer" ] || fail "timer unit left behind"
ok "uninstall keeps the data, --purge removes it"

echo "8. adopt a panel installed as the separate hsub project"
OLD_ETC="$T/etc/hsub"; OLD_DATA="$T/var/hsub"
mkdir -p "$OLD_ETC" "$OLD_DATA/reports"
cat >"$OLD_ETC/hsub.toml" <<EOT
listen = "127.0.0.1:18480"
base_path = "0123456789abcdef"
public_base = "https://sub.example.org"
users_file = "$OLD_ETC/users.json"
notify_file = "$OLD_ETC/notify.conf"
data_dir = "$OLD_DATA"
user_agent = "custom/1.0"
[cache]
ttl = "1m"
stale_max = "24h"
timeout = "10s"
max_body = 1048576
[rate]
per_minute = 60
burst = 20
[xui]
enabled = false
EOT
tok=AbCdEfGhIjKlMnOpQrStUvWx
printf '{"users":[{"name":"hamid","token":"%s","enabled":true,"created":"2026-12-03T08:00:00Z","title":"Hamid","upstreams":["https://panel.example.org/sub/x"]}]}\n' "$tok" >"$OLD_ETC/users.json"
chmod 600 "$OLD_ETC/users.json"; echo "report" >"$OLD_DATA/reports/2026-12-29.jsonl"
printf '#!/bin/sh\necho old hsub-ctl\n' >"$T/bin/hsub-ctl"; chmod 755 "$T/bin/hsub-ctl"
printf 'old\n' >"$T/bin/hsub"
printf '[Service]\nExecStart=/usr/local/bin/hsub serve\n' >"$T/systemd/hsub.service"
printf '[Service]\nExecStart=/usr/local/bin/hsub asn-update\n' >"$T/systemd/hsub-asn.service"; printf '[Timer]\n' >"$T/systemd/hsub-asn.timer"
export HSTUN_OLD_HSUB_ETC="$OLD_ETC" HSTUN_OLD_HSUB_DATA="$OLD_DATA"
ctl panel adopt-hsub --dry-run >"$T/out" 2>&1 || { cat "$T/out"; fail "adopt dry run"; }
[ -d "$OLD_ETC" ] && [ ! -e "$T/etc/hstun-panel" ] || fail "a dry run must change nothing"
ctl panel adopt-hsub >"$T/out" 2>&1 || { cat "$T/out"; fail "adopt"; }
P="$T/etc/hstun-panel/panel.toml"
[ ! -e "$OLD_ETC" ] && [ ! -e "$OLD_DATA" ] && [ -f "$P" ] || fail "the directories did not move"
grep -q "^users_file = \"$T/etc/hstun-panel/users.json\"" "$P" && grep -q "^data_dir = \"$T/var/hstun-panel\"" "$P" || fail "the paths inside the config did not follow"
grep -q '^settings_file' "$P" || fail "settings_file was not added"
[ -f "$T/var/hstun-panel/reports/2026-12-29.jsonl" ] || fail "reports did not move"
grep -q "$tok" "$T/etc/hstun-panel/users.json" || fail "the user token must stay (the URL does not change)"
[ "$(cat "$T/etc/hstun-panel/service-user")" = hsub ] || fail "the old service account must stay"
grep -q 'User=hsub' "$T/systemd/hstun-panel.service" || fail "the unit must run as the old account"
[ ! -e "$T/systemd/hsub.service" ] && [ ! -e "$T/systemd/hsub-asn.timer" ] && [ ! -e "$T/bin/hsub" ] || fail "the old units and binary must go"
ls "$T"/etc/hsub.adopt-backup-*.tar.gz >/dev/null || fail "no backup"
ctl panel check | grep -q '1 users' || fail "the new panel does not read the old users file"
grep -q 'ignored (the 3x-ui sync was removed)' <(ctl panel check) || fail "the old config keys are not reported"
"$T/bin/hsub-ctl" user list | grep -q hamid || fail "the old hsub-ctl must forward to hstun-ctl panel"
if ctl panel adopt-hsub >/dev/null 2>&1; then fail "a second adopt"; fi
unset HSTUN_OLD_HSUB_ETC HSTUN_OLD_HSUB_DATA
ok "adopt: files moved, tokens and account kept, old units gone, old hsub-ctl forwards"
echo "9. a symlink in the config directory is never followed, a failed adopt puts everything back, update refreshes the units"
rm -rf "$T/etc/hstun-panel" "$T/var/hstun-panel" "$T/systemd/hstun-panel"*
ctl panel install >/dev/null 2>&1 || fail "reinstall"
P="$T/etc/hstun-panel/panel.toml"
echo "victim" >"$T/victim"; rm -f "$P"; ln -s "$T/victim" "$P"
ctl panel install --force-config >/dev/null 2>&1 || true
[ "$(cat "$T/victim")" = victim ] || fail "a symlink at panel.toml was written through"
rm -f "$P"; ctl panel install --force-config >/dev/null 2>&1 || fail "install --force-config"
grep -q '^base_path' "$P" || fail "the config was not rewritten"
# the unit files are regenerated by an update (a new release may harden them)
sed -i '/^NoNewPrivileges/d' "$T/systemd/hstun-panel.service"
ctl panel update >"$T/out" 2>&1 || { cat "$T/out"; fail "panel update"; }
grep -q '^NoNewPrivileges=true' "$T/systemd/hstun-panel.service" || fail "update did not regenerate the unit"
grep -q 'regenerated' "$T/out" || fail "no message about the regenerated unit"
# a panel installed over an exit instance named panel is refused
rm -rf "$T/etc/hstun-panel"; mkdir -p "$T/etc/hstun-panel"; : >"$T/etc/hstun-panel/install.conf"
if ctl panel install >/dev/null 2>&1; then fail "panel install over an exit instance"; fi
rm -rf "$T/etc/hstun-panel"; ctl panel install >/dev/null 2>&1 || fail "reinstall"; ctl panel uninstall --purge --yes >/dev/null 2>&1 || ctl panel uninstall --purge >/dev/null 2>&1 || true
# adopt with a config the new check refuses: every file is back, the old service is not removed
OLD_ETC="$T/etc/hsub"; OLD_DATA="$T/var/hsub"; rm -rf "$OLD_ETC" "$OLD_DATA" "$T/etc/hstun-panel" "$T/var/hstun-panel"
mkdir -p "$OLD_ETC" "$OLD_DATA"
printf 'listen = "127.0.0.1:18480"\nbase_path = "0123456789abcdef"\nusers_file = "%s/users.json"\ndata_dir = "%s"\n[panel]\nenabled = true\ntls_cert = "/x/missing.pem"\ntls_key = "/x/missing.key"\n' "$OLD_ETC" "$OLD_DATA" >"$OLD_ETC/hsub.toml"
printf '{"users":[]}\n' >"$OLD_ETC/users.json"; chmod 600 "$OLD_ETC/users.json"
printf 'old\n' >"$T/bin/hsub"; printf '[Service]\nExecStart=x\n' >"$T/systemd/hsub.service"
cp "$OLD_ETC/hsub.toml" "$T/hsub.toml.orig"
export HSTUN_OLD_HSUB_ETC="$OLD_ETC" HSTUN_OLD_HSUB_DATA="$OLD_DATA"
if ctl panel adopt-hsub >"$T/out" 2>&1; then cat "$T/out"; fail "an adopt with a config the new panel refuses"; fi
grep -q 'old hsub is back' "$T/out" || { cat "$T/out"; fail "no rollback message"; }
cmp -s "$OLD_ETC/hsub.toml" "$T/hsub.toml.orig" || fail "the old config is not back"
[ -f "$OLD_ETC/users.json" ] && [ -f "$T/systemd/hsub.service" ] && [ -f "$T/bin/hsub" ] || fail "the old files are not back"
[ ! -e "$T/etc/hstun-panel" ] && [ ! -e "$T/systemd/hstun-panel.service" ] || fail "the half-made new setup was left behind"
unset HSTUN_OLD_HSUB_ETC HSTUN_OLD_HSUB_DATA
ok "symlinks are replaced not followed, a failed adopt restores the old setup, update regenerates the units, an exit instance named panel is refused"
echo "panel install tests passed"
