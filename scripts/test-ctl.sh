#!/usr/bin/env bash
# Staging test of the hstun-ctl commands: test, doctor, edit (with automatic undo), backup/restore, update with
# automatic rollback, rollback. No root, no systemd, nothing outside a temporary directory.
# Needs the tarball for this machine's CPU (run scripts/package.sh first, or pass HSTUN_TARBALL) and python3.
set -euo pipefail
cd "$(dirname "$0")/.."
arch=$(uname -m); case "$arch" in x86_64) arch=amd64 ;; aarch64) arch=arm64 ;; esac
TARBALL="${HSTUN_TARBALL:-$(ls dist/hstun_*_linux_"$arch".tar.gz 2>/dev/null | head -1)}"
[ -f "$TARBALL" ] || { echo "test-ctl: no tarball (run scripts/package.sh)" >&2; exit 1; }
T=$(mktemp -d); pids=()
cleanup() { for p in "${pids[@]}"; do kill "$p" 2>/dev/null || true; done; rm -rf "$T"; }
trap cleanup EXIT
base=$((20000 + RANDOM % 20000))
export HSTUN_TEST=1 HSTUN_ETC_BASE="$T/etc" HSTUN_BIN_DIR="$T/bin" HSTUN_SHARE_DIR="$T/share" HSTUN_WWW_DIR="$T/www" HSTUN_SYSTEMD_DIR="$T/systemd" HSTUN_STATE_BASE="$T/state" HSTUN_TARBALL="$TARBALL" HSTUN_NO_UPDATE_CHECK=1
mkdir -p "$T/systemd" "$T/etc" "$T/state/hstun"
ok() { echo "ok   $*"; }
fail() { echo "FAIL $*" >&2; exit 1; }
sum() { sha256sum "$1" | cut -d' ' -f1; }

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
python3 "$T/echo.py" & echo_pid=$!; pids+=("$echo_pid")

./install.sh exit --yes --no-watch --mode direct --forward-target "127.0.0.1:$((base + 1))" --port "$base" --backend-port "$((base + 5))" >"$T/exit.log" 2>&1 || { cat "$T/exit.log"; fail "exit install"; }
"$T/bin/hstun" server -config "$T/etc/hstun/server.toml" >"$T/server.log" 2>&1 & spid=$!; pids+=("$spid")
sleep 1
J=$("$T/bin/hstun-ctl" show-join 2>/dev/null)
./install.sh entry --yes --name e1 --join "$J" --forward-listen "127.0.0.1:$((base + 2))" >"$T/entry.log" 2>&1 || { cat "$T/entry.log"; fail "entry install"; }
"$T/bin/hstun" client -config "$T/etc/hstun-e1/client.toml" >"$T/client.log" 2>&1 & cpid=$!; pids+=("$cpid")
admin=$(sed -n 's/^admin_listen = "\(.*\)"/\1/p' "$T/etc/hstun-e1/client.toml")
# wait for a real session ("id" appears only in a session entry; "carrier" is always in the stats)
for _ in $(seq 1 60); do curl -s -m 2 "http://$admin/stats" 2>/dev/null | grep -q '"id":' && break; sleep 0.5; done
curl -s -m 2 "http://$admin/stats" 2>/dev/null | grep -q '"id":' || { tail -20 "$T/client.log" "$T/server.log"; fail "the entry got no session"; }
ok "exit and entry running"

# --- watch: --no-watch left it off; enable writes the timer, disable removes it ---
[ ! -e "$T/systemd/hstun-watch.timer" ] && [ ! -e "$T/systemd/hstun-watch.service" ] || fail "--no-watch still installed the watch timer"
grep -q '^watch      off' <("$T/bin/hstun-ctl" status 2>&1) || fail "status does not say watch is off"
"$T/bin/hstun-ctl" watch --enable >"$T/wen.log" 2>&1 || { cat "$T/wen.log"; fail "watch --enable"; }
grep -q "^ExecStart=$T/bin/hstun-ctl watch --quiet$" "$T/systemd/hstun-watch.service" && grep -q '^OnUnitActiveSec=5min$' "$T/systemd/hstun-watch.timer" && grep -q '^RandomizedDelaySec=' "$T/systemd/hstun-watch.timer" || fail "watch unit files"
grep -q "watch is on" <("$T/bin/hstun-ctl" watch --status 2>&1) || fail "watch --status"
"$T/bin/hstun-ctl" watch --disable >/dev/null 2>&1 || fail "watch --disable"
[ ! -e "$T/systemd/hstun-watch.timer" ] || fail "watch --disable left the timer"
"$T/bin/hstun-ctl" watch --enable >/dev/null 2>&1 || fail "watch --enable again"
if "$T/bin/hstun-ctl" watch --fails 0 >/dev/null 2>&1; then fail "watch accepted --fails 0"; fi
ok "watch: --no-watch installs no timer, --enable writes hstun-watch.service/.timer, --disable removes them"

# --- test ---
"$T/bin/hstun-ctl" --name e1 test >"$T/test.log" 2>&1 || { cat "$T/test.log"; fail "test on a working tunnel"; }
grep -q "stream through the tunnel" "$T/test.log" || fail "test did not check a stream"
ok "test passes on a working tunnel"
kill "$echo_pid"; sleep 0.5
if "$T/bin/hstun-ctl" --name e1 test >"$T/test2.log" 2>&1; then cat "$T/test2.log"; fail "test passed although the exit's target is gone"; fi
grep -q "closed the stream" "$T/test2.log" || { cat "$T/test2.log"; fail "test did not explain the closed stream"; }
ok "test fails and explains it when the exit's target is down"
python3 "$T/echo.py" & echo_pid=$!; pids+=("$echo_pid"); sleep 0.5

# --- watch: state per instance, ONE journal line after 3 failures in a row, ONE when it recovers ---
export HSTUN_TEST_WATCH_LOG="$T/watch.log"; : >"$HSTUN_TEST_WATCH_LOG"
"$T/bin/hstun-ctl" watch >"$T/w0.log" 2>&1 || { cat "$T/w0.log"; fail "watch"; }
grep -q '^default: ok$' "$T/w0.log" && grep -q '^e1: ok$' "$T/w0.log" || { cat "$T/w0.log"; fail "watch on a working tunnel"; }
grep -q '^FAILS=0$' "$T/etc/hstun-e1/watch.state" && grep -q '^LAST_OK=[0-9]' "$T/etc/hstun-e1/watch.state" || fail "watch state after a pass"
[ ! -s "$HSTUN_TEST_WATCH_LOG" ] || fail "watch logged something while everything works"
kill "$echo_pid"; sleep 0.5
for i in 1 2; do "$T/bin/hstun-ctl" watch --quiet >/dev/null 2>&1 || fail "watch run $i"; done
[ ! -s "$HSTUN_TEST_WATCH_LOG" ] || { cat "$HSTUN_TEST_WATCH_LOG"; fail "watch warned before 3 failures in a row"; }
grep -q '^FAILS=2$' "$T/etc/hstun-e1/watch.state" && grep -q '^DOWN=0$' "$T/etc/hstun-e1/watch.state" || fail "watch state after 2 failures"
"$T/bin/hstun-ctl" watch --quiet >/dev/null 2>&1 || fail "watch run 3"
grep -Eq '^instance e1 down since [0-9-]+ [0-9:]+ UTC: the exit closed the stream at once' "$HSTUN_TEST_WATCH_LOG" && grep -Eq '^instance default down since .*: forward target .* does not accept connections' "$HSTUN_TEST_WATCH_LOG" || { cat "$HSTUN_TEST_WATCH_LOG"; fail "no down line after 3 failures"; }
"$T/bin/hstun-ctl" watch --quiet >/dev/null 2>&1 || fail "watch run 4"
[ "$(grep -c 'down since' "$HSTUN_TEST_WATCH_LOG")" = 2 ] || { cat "$HSTUN_TEST_WATCH_LOG"; fail "watch warned more than once per instance"; }
grep -q '^watch      DOWN since .*: the exit closed the stream' <("$T/bin/hstun-ctl" --name e1 status 2>&1) || fail "status does not show the down state"
printf '0\n' >"$T/menuw.ans"
HSTUN_TTY="$T/menuw.ans" "$T/bin/hstun-ctl" >"$T/menuw.log" 2>&1 || fail "menu with a down instance"
grep -q 'e1 is down since' "$T/menuw.log" || { cat "$T/menuw.log"; fail "the menu does not show the down line"; }
ok "watch: no line before 3 failures, then one 'down since' line per instance (not repeated), status and menu show it"
python3 "$T/echo.py" & echo_pid=$!; pids+=("$echo_pid"); sleep 0.5
"$T/bin/hstun-ctl" watch --quiet >/dev/null 2>&1 || fail "watch after the target is back"
grep -Eq '^instance e1 recovered after [0-9]+s \(down since ' "$HSTUN_TEST_WATCH_LOG" && grep -q '^instance default recovered after ' "$HSTUN_TEST_WATCH_LOG" || { cat "$HSTUN_TEST_WATCH_LOG"; fail "no recovered line"; }
grep -q '^DOWN=0$' "$T/etc/hstun-e1/watch.state" && grep -q '^watch      ok (last ok ' <("$T/bin/hstun-ctl" --name e1 status 2>&1) || fail "state after recovery"
"$T/bin/hstun-ctl" watch --quiet >/dev/null 2>&1; [ "$(grep -c 'recovered' "$HSTUN_TEST_WATCH_LOG")" = 2 ] || fail "recovered logged twice"
unset HSTUN_TEST_WATCH_LOG
ok "watch: one 'recovered after' line per instance, state back to ok"

# --- Telegram notifications with a fake endpoint: down, recovered, once each; the token is never printed ---
cat >"$T/tg.py" <<PY
import http.server, sys
class H(http.server.BaseHTTPRequestHandler):
    def do_POST(self):
        n = int(self.headers.get("Content-Length", 0)); body = self.rfile.read(n).decode()
        open("$T/tg.log", "a").write(self.path + " " + body + "\n")
        self.send_response(200); self.send_header("Content-Type", "application/json"); self.end_headers()
        self.wfile.write(b'{"ok":true}')
    def log_message(self, *a): pass
http.server.HTTPServer(("127.0.0.1", $((base + 60))), H).serve_forever()
PY
python3 "$T/tg.py" & tgpid=$!; pids+=("$tgpid"); sleep 0.5
export HSTUN_TELEGRAM_API="http://127.0.0.1:$((base + 60))"
TGTOK="123456789:AAFakeTokenFakeTokenFakeToken_ab"
printf '%s\n' "$TGTOK" >"$T/tg.token"
if "$T/bin/hstun-ctl" notify set --telegram-token-file "$T/tg.token" --chat-id abc >/dev/null 2>&1; then fail "notify set accepted a bad chat id"; fi
echo "not a token" >"$T/tg.bad"
if "$T/bin/hstun-ctl" notify set --telegram-token-file "$T/tg.bad" --chat-id 42 >/dev/null 2>&1; then fail "notify set accepted a bad token"; fi
"$T/bin/hstun-ctl" notify set --telegram-token-file "$T/tg.token" --chat-id -1001234 >"$T/nset.log" 2>&1 || { cat "$T/nset.log"; fail "notify set"; }
[ "$(stat -c %a "$T/etc/hstun/notify.conf")" = 600 ] || fail "notify.conf is not 0600"
"$T/bin/hstun-ctl" notify status >"$T/nst.log" 2>&1; grep -q "notifications are on" "$T/nst.log" && grep -q -- "-1001234" "$T/nst.log" || { cat "$T/nst.log"; fail "notify status"; }
if grep -q "$TGTOK" "$T/nset.log" "$T/nst.log"; then fail "the token was printed"; fi
"$T/bin/hstun-ctl" notify test >"$T/ntest.log" 2>&1 || { cat "$T/ntest.log"; fail "notify test"; }
grep -q "^/bot$TGTOK/sendMessage chat_id=-1001234&text=hstun+.*test+message" "$T/tg.log" || { cat "$T/tg.log"; fail "the fake Telegram did not get the test message"; }
if grep -q "$TGTOK" "$T/ntest.log"; then fail "notify test printed the token"; fi
: >"$T/tg.log"
kill "$echo_pid"; sleep 0.5
for i in 1 2 3 4; do "$T/bin/hstun-ctl" watch --quiet >/dev/null 2>&1 || fail "watch run $i (notify)"; done
[ "$(grep -c 'is+DOWN+since' "$T/tg.log")" = 2 ] || { cat "$T/tg.log"; fail "expected one DOWN message per down instance (2), not repeated"; }
python3 "$T/echo.py" & echo_pid=$!; pids+=("$echo_pid"); sleep 0.5
"$T/bin/hstun-ctl" watch --quiet >/dev/null 2>&1 || fail "watch recovery run (notify)"
[ "$(grep -c 'recovered+after' "$T/tg.log")" = 2 ] || { cat "$T/tg.log"; fail "expected one recovered message per instance (2)"; }
"$T/bin/hstun-ctl" watch --quiet >/dev/null 2>&1; "$T/bin/hstun-ctl" watch --quiet >/dev/null 2>&1
[ "$(grep -c 'recovered+after\|is+DOWN' "$T/tg.log")" = 4 ] || { cat "$T/tg.log"; fail "messages were sent twice"; }
ok "notify: set validates and keeps 0600, test and status never print the token, watch sends down and recovered once per event"

# --- test --matrix: every row is measured with hstun probe and gets a verdict ---
HSTUN_MATRIX_CARRIERS="ws" HSTUN_MATRIX_FPS="go chrome" "$T/bin/hstun-ctl" --name e1 test --matrix --quick >"$T/matrix.log" 2>&1 || { cat "$T/matrix.log"; fail "test --matrix"; }
grep -Eq '^ws +go +ok ' "$T/matrix.log" && grep -Eq '^ws +chrome +ok ' "$T/matrix.log" || { cat "$T/matrix.log"; fail "matrix rows"; }
grep -q "Best working row" "$T/matrix.log" && grep -q "A stranger on" "$T/matrix.log" || { cat "$T/matrix.log"; fail "matrix summary"; }
grep -Eq '^carrier +fingerprint +verdict .* calls ' "$T/matrix.log" && grep -Eq '^ws +go +ok .* no .*calls need udp = on' "$T/matrix.log" || { cat "$T/matrix.log"; fail "matrix calls column (the exit has udp = dns: calls no)"; }
ok "test --matrix measures carrier x fingerprint rows, rates calls and names the best one"

# --- a chunk entry with a connect list: the list becomes a TOML array, status shows the sizes in use next to the
# configured ones and the edge in use, scan-edges ranks addresses and changes nothing ---
dead=$((base + 9))
./install.sh entry --yes --name ch --join "$J" --carrier chunk --connect "127.0.0.1:$base,127.0.0.1:$dead" --forward-listen "127.0.0.1:$((base + 3))" >"$T/ch.log" 2>&1 || { cat "$T/ch.log"; fail "chunk entry with a connect list"; }
grep -q "^connect     = \[\"127.0.0.1:$base\", \"127.0.0.1:$dead\"\]$" "$T/etc/hstun-ch/client.toml" || { cat "$T/etc/hstun-ch/client.toml"; fail "the connect list is not a TOML array"; }
"$T/bin/hstun" client -config "$T/etc/hstun-ch/client.toml" >"$T/ch-client.log" 2>&1 & chpid=$!; pids+=("$chpid")
chadmin=$(sed -n 's/^admin_listen = "\(.*\)"/\1/p' "$T/etc/hstun-ch/client.toml")
for _ in $(seq 1 60); do curl -s -m 2 "http://$chadmin/stats" 2>/dev/null | grep -q '"id":' && break; sleep 0.5; done
"$T/bin/hstun-ctl" --name ch status >"$T/chst.log" 2>&1 || { cat "$T/chst.log"; fail "status of the chunk entry"; }
grep -Eq '^chunk +up 12288/12288 +down 32768/32768 bytes' "$T/chst.log" && grep -q "^edge       127.0.0.1:$base " "$T/chst.log" || { cat "$T/chst.log"; tail -15 "$T/ch-client.log"; fail "status does not show the chunk sizes and the edge"; }
cp "$T/etc/hstun-ch/client.toml" "$T/ch.toml.before"
"$T/bin/hstun-ctl" --name ch scan-edges "127.0.0.1:$((base + 8))" --tries 2 >"$T/scan.log" 2>&1 || { cat "$T/scan.log"; fail "scan-edges"; }
grep -q "connect = \[\"127.0.0.1:$base\"\]" "$T/scan.log" && grep -q "(in connect now)" "$T/scan.log" || { cat "$T/scan.log"; fail "scan-edges did not rank the working address first"; }
cmp -s "$T/ch.toml.before" "$T/etc/hstun-ch/client.toml" || fail "scan-edges changed the configuration"
if "$T/bin/hstun-ctl" scan-edges >/dev/null 2>&1; then fail "scan-edges ran on an exit"; fi
kill "$chpid" 2>/dev/null || true
./install.sh uninstall --yes --purge --name ch >/dev/null 2>&1
ok "a chunk entry with a connect list: TOML array, status shows sizes and edge, scan-edges ranks and changes nothing"

# --- doctor ---
"$T/bin/hstun-ctl" doctor >"$T/doc.log" 2>&1 || { cat "$T/doc.log"; fail "doctor on the exit"; }
grep -q "configuration" "$T/doc.log" && grep -q "certificate is valid" "$T/doc.log" || { cat "$T/doc.log"; fail "doctor output"; }
ok "doctor checks configuration and certificate"

# --- backup, restore --test, restore ---
( cd "$T" && "$T/bin/hstun-ctl" backup out.tar.gz >/dev/null 2>&1 ) || fail "backup"
[ "$(stat -c %a "$T/out.tar.gz")" = 600 ] || fail "backup is not private (mode 600)"
"$T/bin/hstun-ctl" restore "$T/out.tar.gz" --test >"$T/rt.log" 2>&1 || { cat "$T/rt.log"; fail "restore --test"; }
grep -q "instance e1" "$T/rt.log" && grep -q "test only" "$T/rt.log" || fail "restore --test output"
cert=$(sum "$T/etc/hstun/cert.pem"); secret=$(sum "$T/etc/hstun/secret")
rm -rf "${T:?}/etc/hstun" "${T:?}/etc/hstun-e1"
"$T/bin/hstun-ctl" restore "$T/out.tar.gz" --yes >"$T/rs.log" 2>&1 || { cat "$T/rs.log"; fail "restore"; }
[ "$(sum "$T/etc/hstun/cert.pem")" = "$cert" ] && [ "$(sum "$T/etc/hstun/secret")" = "$secret" ] && [ -f "$T/etc/hstun-e1/client.toml" ] || fail "restore did not bring the files back"
ok "backup is private, restore --test reports, restore brings everything back"
echo "garbage" >"$T/bad.tar.gz"
if "$T/bin/hstun-ctl" restore "$T/bad.tar.gz" --test >/dev/null 2>&1; then fail "restore accepted a bad file"; fi
ok "restore refuses a file that is not a backup"

# --- edit: applied, and undone when unhealthy ---
newport=$((base + 40))
"$T/bin/hstun-ctl" edit --yes --port "$newport" >"$T/edit.log" 2>&1 || { cat "$T/edit.log"; fail "edit"; }
grep -q "$newport" "$T/etc/hstun/server.toml" || fail "edit did not change the port"
ok "edit applies a new port"
if "$T/bin/hstun-ctl" edit --yes --min-protocol 4 >/dev/null 2>&1; then fail "edit accepted --min-protocol 4"; fi
"$T/bin/hstun-ctl" edit --yes --min-protocol 3 >"$T/edit-mp.log" 2>&1 || { cat "$T/edit-mp.log"; fail "edit --min-protocol 3"; }
grep -q '^min_protocol = 3$' "$T/etc/hstun/server.toml" || fail "edit did not write min_protocol = 3"
"$T/bin/hstun" check -config "$T/etc/hstun/server.toml" -mode server >/dev/null || fail "server.toml with min_protocol is invalid"
"$T/bin/hstun-ctl" edit --yes --min-protocol 2 >/dev/null 2>&1 || fail "edit --min-protocol 2"
ok "edit --min-protocol 3|2 writes it, 4 is refused"
before=$(sum "$T/etc/hstun/server.toml")
if HSTUN_TEST_HEALTH=fail "$T/bin/hstun-ctl" edit --yes --port "$((base + 41))" >"$T/edit2.log" 2>&1; then fail "edit reported success on an unhealthy tunnel"; fi
[ "$(sum "$T/etc/hstun/server.toml")" = "$before" ] || fail "edit did not restore the previous settings"
grep -q "restoring the previous settings" "$T/edit2.log" || fail "edit did not say it restored"
ok "edit restores the previous settings when the tunnel does not come back"

# --- update with automatic rollback, then manual rollback ---
cp "$T/bin/hstun" "$T/bin/hstun.old"; printf 'z' >>"$T/bin/hstun.old"; cp "$T/bin/hstun.old" "$T/bin/hstun"
old=$(sum "$T/bin/hstun")
if HSTUN_TEST_HEALTH=fail "$T/bin/hstun-ctl" update >"$T/upd1.log" 2>&1; then fail "update succeeded on an unhealthy tunnel"; fi
[ "$(sum "$T/bin/hstun")" = "$old" ] || fail "update was not rolled back"
grep -q "going back to the previous one" "$T/upd1.log" || fail "update did not say it rolled back"
ok "update rolls back automatically when the tunnel does not come back"
"$T/bin/hstun-ctl" update >"$T/upd2.log" 2>&1 || { cat "$T/upd2.log"; fail "update"; }
[ "$(sum "$T/bin/hstun")" != "$old" ] && [ "$(sum "$T/bin/hstun.prev")" = "$old" ] || fail "update did not install the new binary and keep .prev"
# a binary that is running right now (a restarted unit) must be replaceable: cp onto it fails with "Text file busy"
"$T/bin/hstun" probe -config "$T/etc/hstun-e1/client.toml" -carrier ws -soak 30s -idle 0 -bulk 0 >/dev/null 2>&1 & busy=$!; pids+=("$busy"); sleep 1.5
kill -0 "$busy" 2>/dev/null || fail "the probe that keeps the binary busy ended early"
"$T/bin/hstun-ctl" rollback --yes >/dev/null 2>&1 || fail "rollback"
[ "$(sum "$T/bin/hstun")" = "$old" ] || fail "rollback did not restore the previous binary"
ok "update keeps the previous binary and rollback restores it"
# --- rotate-secret: exit adds a second secret, the entry follows, the exit finishes ---
sessions() { curl -s -m 2 "http://$admin/stats" 2>/dev/null | grep -o '"id":' | wc -l; }
restart_server() { kill "$spid" 2>/dev/null || true; sleep 0.5; "$T/bin/hstun" server -config "$T/etc/hstun/server.toml" >>"$T/server.log" 2>&1 & spid=$!; pids+=("$spid"); sleep 1; }
restart_client() { kill "$cpid" 2>/dev/null || true; sleep 0.5; "$T/bin/hstun" client -config "$T/etc/hstun-e1/client.toml" >>"$T/client.log" 2>&1 & cpid=$!; pids+=("$cpid"); for _ in $(seq 1 20); do [ "$(sessions)" -ge 1 ] && return 0; sleep 0.5; done; return 1; }
"$T/bin/hstun-ctl" edit --yes --port "$base" >/dev/null 2>&1 || fail "edit back to the original port"
# --- a stopped exit must not look healthy (the session count once counted a stats field that always exists) ---
kill "$spid" 2>/dev/null || true
for _ in $(seq 1 20); do [ "$(sessions)" -eq 0 ] && break; sleep 0.5; done
[ "$(sessions)" -eq 0 ] || fail "the entry still reports sessions with the exit stopped"
if "$T/bin/hstun-ctl" --name e1 test >"$T/nos.log" 2>&1; then cat "$T/nos.log"; fail "test passed with no tunnel session"; fi
grep -q "no tunnel session" "$T/nos.log" || { cat "$T/nos.log"; fail "test did not say there is no session"; }
# the menu must still come up when an instance has no session (it once exited silently right after "Installed on this host:")
printf '0\n' >"$T/menu0.ans"
HSTUN_NO_UPDATE_CHECK=1 HSTUN_TTY="$T/menu0.ans" "$T/bin/hstun-ctl" >"$T/menu0.log" 2>&1 || { cat "$T/menu0.log"; fail "menu with a session-less instance"; }
grep -q "Status" "$T/menu0.log" && grep -q "Install another instance" "$T/menu0.log" || { cat "$T/menu0.log"; fail "the menu stopped after the instance list when an instance had no session"; }
restart_server
restart_client || fail "the entry did not reconnect to the restarted exit"
ok "with the exit stopped the entry shows no session and test fails"
old_secret=$(sum "$T/etc/hstun/secret")
"$T/bin/hstun-ctl" rotate-secret >"$T/rot.log" 2>&1 || { cat "$T/rot.log"; fail "rotate-secret start"; }
grep -q 'secret_files = \[.*secret", ".*secret.new"\]' "$T/etc/hstun/server.toml" || fail "server does not list both secrets"
code=$(grep -o "rotate-secret --join '[^']*'" "$T/rot.log" | head -1 | sed "s/.*--join '//; s/'$//")
[ -n "$code" ] || fail "no pair code printed for the rotation"
restart_server
restart_client || fail "the entry with the OLD secret must still connect while both are accepted"
ok "rotation started: the exit accepts the old and the new secret"
"$T/bin/hstun-ctl" --name e1 rotate-secret --join "$code" >"$T/rot2.log" 2>&1 || { cat "$T/rot2.log"; fail "entry rotate-secret"; }
[ "$(sum "$T/etc/hstun-e1/secret")" != "$old_secret" ] || fail "the entry still has the old secret"
restart_client || fail "the entry with the NEW secret does not connect"
ok "the entry switched to the new secret"
"$T/bin/hstun-ctl" rotate-secret --finish --yes >"$T/rot3.log" 2>&1 || { cat "$T/rot3.log"; fail "rotate-secret --finish"; }
[ "$(sum "$T/etc/hstun/secret")" = "$(sum "$T/etc/hstun-e1/secret")" ] && [ ! -e "$T/etc/hstun/secret.new" ] || fail "finish did not install the new secret"
grep -q 'secret_files = \["[^"]*/secret"\]' "$T/etc/hstun/server.toml" || fail "finish left two secrets in the config"
restart_server; sleep 3
[ "$(sessions)" -ge 1 ] || fail "the entry lost its session after finish"
ok "rotation finished: one secret, tunnel up"
if "$T/bin/hstun-ctl" rotate-secret --finish --yes >/dev/null 2>&1; then fail "finish without a rotation succeeded"; fi
ok "finish without a started rotation is refused"

# --- pin ---
"$T/bin/hstun-ctl" pin 0.3.1 >/dev/null 2>&1 || fail "pin"
[ "$(cat "$T/etc/hstun.pin")" = "0.3.1" ] || fail "pin file"
"$T/bin/hstun-ctl" pin 2>&1 | grep -q "pinned to 0.3.1" || fail "pin does not show the version"
if "$T/bin/hstun-ctl" pin not-a-version >/dev/null 2>&1; then fail "pin accepted a bad version"; fi
"$T/bin/hstun-ctl" pin --clear >/dev/null 2>&1; [ ! -e "$T/etc/hstun.pin" ] || fail "pin --clear"
ok "pin, show and clear work, bad versions are refused"

# --- per-user keys: add, connect with the user's own code, revoke ---
"$T/bin/hstun-ctl" user add phone1 --expires 30d --mbit 50 --yes >"$T/uadd.log" 2>&1 || { cat "$T/uadd.log"; fail "user add"; }
ucode=$(grep -o 'hstun-pair:[A-Za-z0-9+/=]*' "$T/uadd.log" | head -1)
[ -n "$ucode" ] || { cat "$T/uadd.log"; fail "user add printed no pair code"; }
echo "${ucode#hstun-pair:}" | base64 -d | grep -q '^user=ff01' || fail "the user's code has no user token"
[ "$(echo "${ucode#hstun-pair:}" | base64 -d | sed -n 's/^secret=//p')" != "$(cat "$T/etc/hstun/secret")" ] || fail "the user's code carries the exit's own secret"
grep -q '^user_master_files = \[' "$T/etc/hstun/server.toml" && grep -q '^enabled      = true' "$T/etc/hstun/server.toml" || fail "user keys or the SOCKS exit are not on in server.toml"
"$T/bin/hstun" check -config "$T/etc/hstun/server.toml" -mode server >/dev/null || fail "server.toml with users is invalid"
restart_server
./install.sh entry --yes --name ue --join "$ucode" --forward-listen "127.0.0.1:$((base + 40))" >"$T/ue.log" 2>&1 || { cat "$T/ue.log"; fail "entry from a user code"; }
grep -q '^user_token  = "ff01' "$T/etc/hstun-ue/client.toml" || fail "the entry did not keep the user token"
echo "${ucode#hstun-pair:}" | base64 -d | grep -Eq '^hello_key=[0-9a-f]{64}$' || fail "the user's code has no hello_key"
grep -Eq '^hello_key   = "[0-9a-f]{64}"$' "$T/etc/hstun-ue/client.toml" || fail "the entry did not keep the hello key"
"$T/bin/hstun" client -config "$T/etc/hstun-ue/client.toml" >"$T/ue-client.log" 2>&1 & upid=$!; pids+=("$upid")
uadmin=$(sed -n 's/^admin_listen = "\(.*\)"/\1/p' "$T/etc/hstun-ue/client.toml")
usess() { curl -s -m 2 "http://$uadmin/stats" 2>/dev/null | grep -o '"id":' | wc -l; }
for _ in $(seq 1 30); do [ "$(usess)" -ge 1 ] && break; sleep 0.5; done
[ "$(usess)" -ge 1 ] || { tail "$T/ue-client.log" "$T/server.log"; fail "no session with the user key"; }
"$T/bin/hstun-ctl" --name ue test >"$T/uetest.log" 2>&1 || { cat "$T/uetest.log"; fail "test through the user's tunnel"; }
"$T/bin/hstun-ctl" user list >"$T/ulist.log" 2>&1 && grep -Eq '^[0-9a-f]{12} +phone1 .* 50 +active' "$T/ulist.log" || { cat "$T/ulist.log"; fail "user list"; }
if "$T/bin/hstun-ctl" user add phone1 --yes >/dev/null 2>&1; then fail "a second active user with the same name was added"; fi
for _ in $(seq 1 20); do curl -s -m 2 "http://$uadmin/stats" 2>/dev/null | grep -q '"id":' && break; sleep 0.5; done
grep -q 'proto=3' "$T/ue-client.log" || { tail "$T/ue-client.log"; fail "the user's session did not use protocol 3"; }
ok "user add: own key and code (with hello key), the SOCKS exit and user keys switched on, an entry connects with it over protocol 3"
"$T/bin/hstun-ctl" user add phone2 --connect "104.16.0.1:443,104.21.43.22:443" --yes >"$T/uadd2.log" 2>&1 || { cat "$T/uadd2.log"; fail "user add --connect"; }
ucode2=$(grep -o 'hstun-pair:[A-Za-z0-9+/=]*' "$T/uadd2.log" | head -1)
echo "${ucode2#hstun-pair:}" | base64 -d | grep -qx 'connect=104.16.0.1:443,104.21.43.22:443' || fail "user add --connect did not put the edges into the code"
if "$T/bin/hstun-ctl" user add phone3 --connect 104.16.0.1 --yes >/dev/null 2>&1; then fail "user add accepted an edge without a port"; fi
ok "user add --connect puts clean edge addresses into the code"
# a user may be named like a command: the word after `user` is an argument, not a command
"$T/bin/hstun-ctl" user add version --yes >"$T/uadd3.log" 2>&1 || { cat "$T/uadd3.log"; fail "user add version"; }
grep -Eq '^[0-9a-f]{12} +version ' <("$T/bin/hstun-ctl" user list 2>&1) || fail "a user named version is not in the list (the word was read as a command)"
"$T/bin/hstun-ctl" user revoke version >/dev/null 2>&1 || fail "user revoke version"
ok "a user named like a command (version) is added, listed and revoked as a user"
"$T/bin/hstun-ctl" user revoke phone1 >"$T/urev.log" 2>&1 || { cat "$T/urev.log"; fail "user revoke"; }
for _ in $(seq 1 30); do [ "$(usess)" -eq 0 ] && break; sleep 0.5; done
[ "$(usess)" -eq 0 ] || fail "the revoked user still has a session"
grep -Eq 'phone1 .* revoked ' <("$T/bin/hstun-ctl" user list 2>&1) || fail "user list does not show the revocation"
"$T/bin/hstun-ctl" user add phone1 --yes >/dev/null 2>&1 || fail "a revoked name could not be used again"
kill "$upid" 2>/dev/null || true
ok "user revoke closes the user's sessions within seconds and keeps them out"

# --- share paths: path add/list/remove and user lines (every way to reach the exit, one line each) ---
H="$T/bin/hstun"; CTL="$T/bin/hstun-ctl"; DOT=$(printf '\xc2\xb7')
pinfo() { "$H" pair-info "$1"; } # decodes a line without printing any secret
pf() { pinfo "$1" | sed -n "s/^$2=//p"; } # FIELD of a line
"$CTL" path list >"$T/pl0.log" 2>&1 || { cat "$T/pl0.log"; fail "path list"; }
grep -Eq "^direct +[0-9.]+:$base " "$T/pl0.log" && grep -q "ws,http" "$T/pl0.log" && grep -q "defaults derived" "$T/pl0.log" || { cat "$T/pl0.log"; fail "path list does not show the derived default (direct, ws,http)"; }
nusers=$(grep -c . "$T/etc/hstun/users.tsv")
"$CTL" user lines phone2 >"$T/ul0.log" 2>"$T/ul0.err" || { cat "$T/ul0.err"; fail "user lines"; }
[ "$(grep -c '^hstun://' "$T/ul0.log")" = 2 ] || { cat "$T/ul0.log"; fail "default user lines: expected one line per server carrier (ws, http)"; }
grep -q "private" "$T/ul0.err" || fail "user lines does not mark its output private"
[ "$(grep -c . "$T/etc/hstun/users.tsv")" = "$nusers" ] || fail "user lines created a user"
wsline=$(sed -n 1p "$T/ul0.log"); htline=$(sed -n 2p "$T/ul0.log")
[ "$(pf "$wsline" carrier)" = ws ] && [ "$(pf "$htline" carrier)" = http ] || fail "default lines are not ws then http"
[ "$(pf "$wsline" tls)" = spki ] && [ "$(pf "$wsline" server)" = "$(pf "$ucode2" server)" ] && [ "$(pf "$wsline" http_path)" = "$(pf "$ucode2" http_path)" ] || fail "default line differs from the user add code in server, tls or paths"
# the same key as `user add` printed: same user id, same key id (nothing new was created), hello key present
[ "$(pf "$wsline" user_id)" = "$(pf "$ucode2" user_id)" ] && [ "$(pf "$wsline" key_id)" = "$(pf "$ucode2" key_id)" ] && [ "$(pf "$wsline" user_id)" != "" ] || fail "user lines made a new key instead of reusing the user's"
[ "$(pf "$wsline" hello_key)" = true ] && [ "$(pf "$wsline" name)" = "$(hostname -s) $DOT ws direct" ] || { pinfo "$wsline"; fail "line name or hello key"; }
"$CTL" user lines phone2 >"$T/ul0b.log" 2>/dev/null; cmp -s "$T/ul0.log" "$T/ul0b.log" || fail "user lines is not repeatable (it printed other keys the second time)"
# no secret in the lines beyond the key itself: the exit's own secret never appears
if grep -q . "$T/etc/hstun/secret" && "$H" pair-info "$wsline" | grep -q "$(cat "$T/etc/hstun/secret")"; then fail "pair-info printed a secret"; fi
echo "${wsline#hstun://}" | sed 's/#.*//' | base64 -d | grep -qx "secret=$(cat "$T/etc/hstun/secret")" && fail "a line carries the exit's own secret"
ok "user lines: one line per carrier, the user's existing key (same id and key as user add), repeatable, marked private"

"$CTL" path add cf cf.example.org:443 --carriers chunk --connect "104.16.0.1:443,104.21.43.22:443" --label CF >"$T/pa.log" 2>&1 || { cat "$T/pa.log"; fail "path add"; }
ls "$T"/etc/hstun/install.conf.bak-* >/dev/null 2>&1 || fail "path add made no backup of install.conf"
"$CTL" path list >"$T/pl1.log" 2>&1
grep -q '^direct ' "$T/pl1.log" && grep -q '^cf ' "$T/pl1.log" && grep -q "104.16.0.1:443,104.21.43.22:443" "$T/pl1.log" || { cat "$T/pl1.log"; fail "path list after add (the default must be kept next to the new path)"; }
grep -q "defaults derived" "$T/pl1.log" && fail "path list still calls saved paths defaults"
"$CTL" user lines phone2 >"$T/ul1.log" 2>/dev/null
[ "$(grep -c '^hstun://' "$T/ul1.log")" = 3 ] || { cat "$T/ul1.log"; fail "expected 3 lines after path add (ws, http, chunk CF)"; }
cfline=$(grep -F "chunk" <(while read -r l; do echo "$(pf "$l" carrier) $l"; done <"$T/ul1.log") | sed 's/^chunk //')
[ "$(pf "$cfline" server)" = cf.example.org:443 ] && [ "$(pf "$cfline" tls)" = system ] && [ "$(pf "$cfline" connect)" = "104.16.0.1:443,104.21.43.22:443" ] && [ -z "$(pf "$cfline" spki)" ] || { pinfo "$cfline"; fail "the Cloudflare chunk line"; }
[ "$(pf "$cfline" name)" = "$(hostname -s) $DOT chunk CF" ] || { pinfo "$cfline"; fail "chunk CF line name"; }
[ "$(pf "$cfline" user_id)" = "$(pf "$ucode2" user_id)" ] && [ "$(pf "$cfline" key_id)" = "$(pf "$ucode2" key_id)" ] || fail "the CF line has another key"
"$CTL" user lines phone2 --path cf --label Jery >"$T/ul2.log" 2>/dev/null
[ "$(grep -c '^hstun://' "$T/ul2.log")" = 1 ] && [ "$(pf "$(cat "$T/ul2.log")" name)" = "Jery $DOT chunk CF" ] || { cat "$T/ul2.log"; fail "--path and --label"; }
"$CTL" user lines phone2 --carrier ws >"$T/ul3.log" 2>/dev/null
[ "$(grep -c '^hstun://' "$T/ul3.log")" = 1 ] && [ "$(pf "$(cat "$T/ul3.log")" carrier)" = ws ] || fail "--carrier ws"
"$CTL" user lines phone2 --json >"$T/ul4.json" 2>/dev/null
python3 - "$T/ul4.json" <<'PY' || fail "user lines --json is not the expected JSON"
import json, sys
d = json.load(open(sys.argv[1]))
assert d["private"] is True and d["user"] == "phone2" and len(d["lines"]) == 3, d
for l in d["lines"]:
    assert l["line"].startswith("hstun://") and l["carrier"] in ("ws", "http", "chunk") and l["name"] and l["server"], l
assert {l["path"] for l in d["lines"]} == {"direct", "cf"}
PY
if "$CTL" user lines nobody >/dev/null 2>&1; then fail "user lines for an unknown user succeeded"; fi
if "$CTL" user lines phone2 --path nope >/dev/null 2>&1; then fail "user lines with an unknown path printed something"; fi
# user add --lines prints the new user's lines at once (all paths) instead of the single code
"$CTL" user add carol --lines --yes >"$T/ual.log" 2>"$T/ual.err" || { cat "$T/ual.err"; fail "user add --lines"; }
[ "$(grep -c '^hstun://' "$T/ual.log")" = 3 ] && ! grep -q 'hstun-pair:' "$T/ual.log" || { cat "$T/ual.log"; fail "user add --lines output"; }
[ "$(pf "$(sed -n 1p "$T/ual.log")" user_id)" = "$(pf "$(sed -n 3p "$T/ual.log")" user_id)" ] || fail "user add --lines: lines of one user carry different ids"
grep -Eq '^[0-9a-f]{12} +carol ' <("$CTL" user list 2>&1) || fail "user add --lines did not list the user"
"$CTL" user lines carol >"$T/ual2.log" 2>/dev/null; cmp -s "$T/ual.log" "$T/ual2.log" || fail "user lines for a fresh user differs from user add --lines"
if "$CTL" user add dave --lines --connect 104.16.0.1:443 --yes >/dev/null 2>&1; then fail "user add --lines accepted --connect"; fi
# a revoked user gets no lines
"$CTL" user revoke carol >/dev/null 2>&1 && if "$CTL" user lines carol >/dev/null 2>&1; then fail "user lines for a revoked user"; fi
# validation
for bad in "x1 nocolon" "x1 host:99999" "BAD host:443" "x1 host:443 --carriers quic" "x1 host:443 --connect 1.2.3.4" "x1 host:443 --tls spki-ish" "x1 host:443 --label bad;label" "x1 host:443 --carriers ws,nope"; do
  # shellcheck disable=SC2086
  if "$CTL" path add $bad >/dev/null 2>&1; then fail "path add accepted: $bad"; fi
done
if "$CTL" path add cf other.example.org:443 >/dev/null 2>&1; then fail "path add accepted a duplicate id"; fi
"$CTL" path add alt 198.51.100.7:8443 --carriers ws --tls spki --label alt >/dev/null 2>&1 || fail "path add with --tls spki on a direct exit"
"$CTL" user lines phone2 --path alt >"$T/ul5.log" 2>/dev/null
[ "$(pf "$(cat "$T/ul5.log")" server)" = 198.51.100.7:8443 ] && [ "$(pf "$(cat "$T/ul5.log")" tls)" = spki ] && [ -n "$(pf "$(cat "$T/ul5.log")" spki)" ] || fail "spki path line"
"$CTL" path remove alt >/dev/null 2>&1 && "$CTL" path remove cf >/dev/null 2>&1 || fail "path remove"
if "$CTL" path remove direct >/dev/null 2>&1; then fail "path remove removed the last path"; fi
if "$CTL" path remove cf >/dev/null 2>&1; then fail "path remove of a missing id succeeded"; fi
[ "$("$CTL" user lines phone2 2>/dev/null | grep -c '^hstun://')" = 2 ] || fail "lines after removing the paths"
"$CTL" path add cf cf.example.org:443 >/dev/null 2>&1 && "$CTL" path reset >/dev/null 2>&1 && ! grep -q '^cf ' <("$CTL" path list 2>&1) || fail "path reset"
# --- ech on a path: its lines carry ech=..., path set changes it, entries saved before it (six fields) still read ---
"$CTL" path add cfe cfe.example.org:443 --carriers chunk --connect "104.16.0.1:443" --label CFE --ech cloudflare >"$T/pe.log" 2>&1 || { cat "$T/pe.log"; fail "path add --ech cloudflare"; }
grep -Eq '^cfe .* cloudflare$' "$T/pe.log" || { cat "$T/pe.log"; fail "path list does not show the ECH setting of the path"; }
echoline=$("$CTL" user lines phone2 --path cfe 2>/dev/null)
[ "$(pf "$echoline" ech)" = cloudflare ] && [ "$(pf "$echoline" server)" = cfe.example.org:443 ] || { pinfo "$echoline"; fail "the line of an ECH path must carry ech=cloudflare"; }
[ "$(pf "$(sed -n 1p <("$CTL" user lines phone2 --path direct 2>/dev/null))" ech)" = "" ] || fail "a path without ECH got an ech field"
"$CTL" user lines phone2 --json >"$T/ule.json" 2>/dev/null
python3 - "$T/ule.json" <<'PY' || fail "user lines --json does not show the ech of each path"
import json, sys
d = json.load(open(sys.argv[1]))
by = {l["path"]: l["ech"] for l in d["lines"]}
assert by["cfe"] == "cloudflare" and by["direct"] == "", by
PY
"$CTL" path set cfe --ech off >/dev/null 2>&1 || fail "path set --ech off"
[ "$(pf "$("$CTL" user lines phone2 --path cfe 2>/dev/null)" ech)" = "" ] || fail "path set --ech off left ech on the line"
customkey=AEX+DQBBQQAgACDzD130aZ1fCYSMTWxKq9r4rV47KYyOyGl5OEvuBxFvQAAEAAEAAQASY2xvdWRmbGFyZS1lY2guY29tAAA=
"$CTL" path set cfe --ech "$customkey" >/dev/null 2>&1 || fail "path set --ech with a base64 key"
[ "$(pf "$("$CTL" user lines phone2 --path cfe 2>/dev/null)" ech)" = custom ] || fail "a custom ech key is not carried"
"$CTL" path set cfe --ech cloudflare >"$T/ps.log" 2>&1 || { cat "$T/ps.log"; fail "path set --ech cloudflare"; }
grep -qF 'CFE\|cloudflare' "$T/etc/hstun/install.conf" || { grep SHARE_PATHS "$T/etc/hstun/install.conf"; fail "path set --ech cloudflare is not saved in install.conf"; }
for bad in "x9 host:443 --ech not!base64" "x9 host:443 --ech cloud-flare"; do
  # shellcheck disable=SC2086
  if "$CTL" path add $bad >/dev/null 2>&1; then fail "path add accepted: $bad"; fi
done
if "$CTL" path set nope --ech cloudflare >/dev/null 2>&1; then fail "path set of a missing id succeeded"; fi
if "$CTL" path set cfe >/dev/null 2>&1; then fail "path set without --ech succeeded"; fi
"$CTL" path remove cfe >/dev/null 2>&1 && "$CTL" path reset >/dev/null 2>&1 || fail "path remove cfe, path reset"
ok "path ech: lines carry ech, path set changes it (off, custom, cloudflare), bad values refused, listed and in the JSON"
# a server without the ws carrier refuses a ws path
cp "$T/etc/hstun/server.toml" "$T/server.toml.keep"
sed -i 's/^carriers     = \["ws", "http"\]/carriers     = ["http"]/' "$T/etc/hstun/server.toml"
if "$CTL" path add wsonly x.example.org:443 --carriers ws >/dev/null 2>&1; then fail "path add accepted ws on an exit that does not serve it"; fi
[ "$("$CTL" user lines phone2 2>/dev/null | grep -c '^hstun://')" = 1 ] || fail "the default path should offer only http on an http-only exit"
cp "$T/server.toml.keep" "$T/etc/hstun/server.toml"
ok "path add/list/remove/reset: validation, backup of install.conf, defaults kept, edges and spki, lines decoded with hstun pair-info, user add --lines"
# a lost revocation list: doctor says so (the exit refuses user keys meanwhile, internal/auth TestRevocationListFailsClosed)
mv "$T/etc/hstun/users-revoked" "$T/users-revoked.away"
"$T/bin/hstun-ctl" doctor >"$T/doc-rev.log" 2>&1 || true
grep -q "revocation list .* is missing: the exit refuses every user key" "$T/doc-rev.log" || { cat "$T/doc-rev.log"; fail "doctor did not report the missing revocation list"; }
mv "$T/users-revoked.away" "$T/etc/hstun/users-revoked"
"$T/bin/hstun-ctl" doctor >"$T/doc-rev.log" 2>&1 || true
grep -q "revocation list .* is present" "$T/doc-rev.log" || { cat "$T/doc-rev.log"; fail "doctor did not see the revocation list"; }
ok "doctor reports a missing revocation list"

# --- UDP: user add left the default; edit --udp on writes it, status shows it, the probe rates calls ok ---
grep -q '^udp          = "dns"$' "$T/etc/hstun/server.toml" || { grep -n udp "$T/etc/hstun/server.toml"; fail "the exit does not have the default udp = dns after user add"; }
if "$T/bin/hstun-ctl" edit --yes --udp loud >/dev/null 2>&1; then fail "--udp accepted loud"; fi
"$T/bin/hstun-ctl" edit --yes --udp on >"$T/eudp.log" 2>&1 || { cat "$T/eudp.log"; fail "edit --udp on"; }
grep -q '^udp          = "on"$' "$T/etc/hstun/server.toml" && grep -q '^enabled      = true' "$T/etc/hstun/server.toml" || fail "edit --udp on did not write [socks_exit] udp"
grep -q '^UDP=on$' "$T/etc/hstun/install.conf" || fail "the udp level is not kept in install.conf"
restart_server
"$T/bin/hstun-ctl" status >"$T/stu.log" 2>&1 || { cat "$T/stu.log"; fail "status of the exit"; }
grep -q '^udp level  on ' "$T/stu.log" && grep -q '^udp        associations ' "$T/stu.log" || { cat "$T/stu.log"; fail "exit status does not show the udp level and counters"; }
for _ in $(seq 1 20); do [ "$(sessions)" -ge 1 ] && break; sleep 0.5; done
out=$("$T/bin/hstun" probe -config "$T/etc/hstun-e1/client.toml" -carrier ws -soak 0 -idle 0 -bulk 0 -udp 2s -json 2>/dev/null) || true
[ "$(printf '%s' "$out" | jq -r '.udp.calls')" = ok ] || { echo "$out"; fail "probe with udp = on does not rate calls ok"; }
"$T/bin/hstun-ctl" --name e1 status >"$T/ste.log" 2>&1 || { cat "$T/ste.log"; fail "status of the entry"; }
grep -q '^udp        associations .*realtime sessions ' "$T/ste.log" || { cat "$T/ste.log"; fail "entry status does not show the udp counters"; }
ok "--udp off|dns|on: user add keeps dns, edit --udp on writes it, status shows level and counters, probe rates calls ok"

# --- per-user quota: users.tsv columns, user set, usage, reset-usage, list ---
CTL="$T/bin/hstun-ctl"; UDB="$T/etc/hstun/users.tsv"
col() { awk -F'\t' -v n="$2" -v nm="$1" '$2 == nm { v = $n } END { print v }' "$UDB"; }
"$CTL" user add qa --quota 1.5GB --reset monthly --anchor 2026-01-15 --yes >"$T/qadd.log" 2>&1 || { cat "$T/qadd.log"; fail "user add --quota"; }
[ "$(col qa 6)" = 1500000000 ] && [ "$(col qa 7)" = monthly ] && [ "$(col qa 8)" = 2026-01-15 ] || { cat "$UDB"; fail "user add --quota did not write the quota columns"; }
grep -q '^users_file = ' "$T/etc/hstun/server.toml" && grep -q "^usage_file = \"$T/state/hstun/usage.json\"" "$T/etc/hstun/server.toml" || fail "server.toml has no users_file/usage_file"
if "$CTL" user add qb --reset monthly --yes >/dev/null 2>&1; then fail "user add accepted --reset without --quota"; fi
if "$CTL" user add qb --quota 12parsecs --yes >/dev/null 2>&1; then fail "user add accepted a bad quota"; fi
"$CTL" user set qa --quota 50GB --reset weekly >"$T/qset.log" 2>&1 || { cat "$T/qset.log"; fail "user set"; }
[ "$(col qa 6)" = 50000000000 ] && [ "$(col qa 7)" = weekly ] && [ "$(col qa 8)" = 2026-01-15 ] || { cat "$UDB"; fail "user set quota/reset"; }
"$CTL" user set qa --quota 20GiB --reset monthly --anchor 2026-03-31 >/dev/null 2>&1 || fail "user set --anchor"
[ "$(col qa 6)" = 21474836480 ] && [ "$(col qa 8)" = 2026-03-31 ] || fail "user set GiB/anchor"
"$CTL" user set qa --expires 90d >/dev/null 2>&1 || fail "user set --expires"
[ "$(col qa 9)" -gt "$(date +%s)" ] || fail "user set --expires did not write an expiry override"
[ "$(col qa 4)" != "-" ] && [ "$(col qa 6)" = 21474836480 ] || fail "user set damaged other columns"
"$CTL" user set qa --expires never >/dev/null 2>&1 && [ "$(col qa 9)" = 0 ] || fail "user set --expires never"
for bad in "--quota abc" "--reset hourly" "--anchor 2026-13-45" "--expires soon"; do
  # shellcheck disable=SC2086
  if "$CTL" user set qa $bad >/dev/null 2>&1; then fail "user set accepted $bad"; fi
done
if "$CTL" user set qa >/dev/null 2>&1; then fail "user set with nothing to set succeeded"; fi
if "$CTL" user set nobody --quota 1GB >/dev/null 2>&1; then fail "user set of an unknown user succeeded"; fi
# old five-column rows keep working next to new ones (phone2 was added with the old columns plus "-" ones; strip them)
awk -F'\t' -v OFS='\t' '$2 == "phone2" { print $1, $2, $3, $4, $5; next } { print }' "$UDB" >"$T/users.old" && cat "$T/users.old" >"$UDB"
"$CTL" user lines phone2 >/dev/null 2>&1 || fail "user lines on a five-column row"
"$CTL" user set phone2 --quota 5GB >/dev/null 2>&1 && [ "$(col phone2 6)" = 5000000000 ] && [ "$(col phone2 7)" = - ] || fail "user set on a five-column row"
"$CTL" user set phone2 --quota none >/dev/null 2>&1 && [ "$(col phone2 6)" = - ] || fail "user set --quota none"
# fake counters: the exit is stopped so its shutdown save cannot overwrite them
kill "$spid" 2>/dev/null || true; sleep 1
qid=$(awk -F'\t' '$2 == "qa" { print $1 }' "$UDB"); now=$(date +%s)
printf '{"version":1,"saved":%s,"users":{"u%s":{"up":1000,"down":2500000000,"period_up":1000,"period_down":2500000000,"period_start":%s,"last_seen":%s}}}\n' "$now" "$qid" "$now" "$now" >"$T/state/hstun/usage.json"
chmod 0600 "$T/state/hstun/usage.json"
"$CTL" user usage qa --json >"$T/qu.json" 2>"$T/qu.err" || { cat "$T/qu.err"; fail "user usage --json (server stopped: from the file)"; }
python3 - "$T/qu.json" "$qid" <<'PY' || fail "user usage --json is not the expected JSON"
import json, sys
d = json.load(open(sys.argv[1]))
assert d["id"] == sys.argv[2] and d["name"] == "qa", d
assert d["up"] == 1000 and d["down"] == 2500000000 and d["total"] == 2500001000, d
assert d["quota"] == 21474836480 and d["reset"] == "monthly" and d["period_end"] > d["period_start"] > 0, d
assert d.get("expires", 0) == 0 and d["exit"], d
assert d["over_quota"] is False and d["sessions"] == 0 and d["updated"] > 0, d
PY
"$CTL" user usage >"$T/qu.txt" 2>&1 && grep -q " qa " "$T/qu.txt" || { cat "$T/qu.txt"; fail "user usage table"; }
"$CTL" user list >"$T/qlist.log" 2>&1; grep -Eq "^$qid +qa .*2\.50 GB / 21\.47 GB \(11%\) +monthly" "$T/qlist.log" || { cat "$T/qlist.log"; fail "user list does not show used/quota and reset"; }
"$CTL" user reset-usage qa >/dev/null 2>&1 || fail "user reset-usage"
[ "$(col qa 10)" -ge "$now" ] || fail "reset-usage wrote no mark"
"$T/bin/hstun" server -config "$T/etc/hstun/server.toml" >>"$T/server.log" 2>&1 & spid=$!; pids+=("$spid"); sleep 1.5
"$CTL" user usage qa --json >"$T/qu2.json" 2>&1 && python3 - "$T/qu2.json" <<'PY' || { cat "$T/qu2.json"; fail "usage after reset-usage and restart (live /usage)"; }
import json, sys
d = json.load(open(sys.argv[1]))
assert d["total"] == 0 and d["lifetime_down"] == 2500000000, d
PY
if "$CTL" user usage nobody >/dev/null 2>&1; then fail "user usage of an unknown user succeeded"; fi
ok "quota: user add/set --quota --reset --anchor --expires, old rows still work, user usage (file and live) --json, list shows used/quota, reset-usage"

# --- quota alerts: 80% and 100%, a key that expires in 3 days; each once ---
kill "$spid" 2>/dev/null || true; sleep 1
now=$(date +%s)
printf '{"version":1,"saved":%s,"users":{"u%s":{"up":0,"down":18000000000,"period_up":0,"period_down":18000000000,"period_start":%s,"reset_mark":%s,"last_seen":%s}}}\n' "$now" "$qid" "$now" "$(col qa 10)" "$now" >"$T/state/hstun/usage.json"
"$CTL" user set qa --expires 2d >/dev/null 2>&1 || fail "user set --expires 2d"
: >"$T/tg.log"
"$CTL" watch --alerts-only >"$T/wa.log" 2>&1 || { cat "$T/wa.log"; fail "watch --alerts-only"; }
grep -q 'qa+used+83%25+of+its+data+quota' "$T/tg.log" || grep -q 'qa+used+83%25' "$T/tg.log" || { cat "$T/tg.log"; fail "no 80% message"; }
grep -q 'key+of+qa+expires+in' "$T/tg.log" || { cat "$T/tg.log"; fail "no expiry message"; }
n1=$(grep -c . "$T/tg.log")
"$CTL" watch --alerts-only >/dev/null 2>&1
[ "$(grep -c . "$T/tg.log")" = "$n1" ] || { cat "$T/tg.log"; fail "an alert was sent twice"; }
printf '{"version":1,"saved":%s,"users":{"u%s":{"up":0,"down":22000000000,"period_up":0,"period_down":22000000000,"period_start":%s,"reset_mark":%s,"last_seen":%s}}}\n' "$now" "$qid" "$now" "$(col qa 10)" "$now" >"$T/state/hstun/usage.json"
"$CTL" watch --alerts-only >/dev/null 2>&1
grep -q 'qa+used+its+whole+data+quota' "$T/tg.log" || { cat "$T/tg.log"; fail "no 100% message"; }
"$CTL" watch --alerts-only >/dev/null 2>&1
[ "$(grep -c 'whole+data+quota' "$T/tg.log")" = 1 ] || fail "the 100% alert was sent twice"
"$CTL" notify off >/dev/null 2>&1 && [ ! -e "$T/etc/hstun/notify.conf" ] || fail "notify off"
"$T/bin/hstun" server -config "$T/etc/hstun/server.toml" >>"$T/server.log" 2>&1 & spid=$!; pids+=("$spid"); sleep 1
ok "alerts: quota 80% and 100%, key expiring in 3 days, each once; notify off removes the token"

echo "test-ctl: all passed"
