# Operating hstun

## Commands

| command | what it does |
|---|---|
| `hstun-ctl` | menu: shows what is installed here and only the actions that make sense |
| `hstun-ctl status` | units, versions, carrier, sessions |
| `hstun-ctl test` | end-to-end check: unit, sessions, and a stream through the tunnel to the exit's target |
| `hstun-ctl doctor` | checks of this host (configuration, clock, boot, disk, nginx, certificate, DNS, firewall, reachability of the exit), then `test` |
| `hstun-ctl logs [-f]` | journal of the instance |
| `hstun-ctl restart` | restart the instance's units |
| `hstun-ctl edit` | change settings (interactive or with flags such as `--port`); undone automatically if the tunnel does not come back healthy |
| `hstun-ctl update [--all] [--force]` | download the latest release, check it accepts every instance's config, replace the binary (previous one kept as `hstun.prev`), restart, roll back by itself if the tunnel does not come back; does nothing when already current |
| `hstun-ctl watch [--enable\|--disable\|--status]` | down alerts in the journal: every 5 minutes `test` for every instance, one warning when one stays down, one line when it recovers (see below) |
| `hstun-ctl notify set\|test\|off\|status` | optional Telegram messages from `watch`, see "Telegram alerts" below |
| `hstun-ctl user set\|usage\|reset-usage` | per-user data quota and byte counters, see "Data quota and usage" below |
| `hstun-ctl rollback` | go back to the previous binary (run again to return) |
| `hstun-ctl pin VERSION` / `pin --clear` | make `update` install exactly one release, so every host stays on the same one |
| `hstun-ctl rotate-secret` | new secret without downtime, see below |
| `hstun-ctl show-join [--no-secret]` | the pair code for an entry (contains the secret); `--no-secret` prints the join string without it |
| `hstun-ctl show-secret` | the exit's secret |
| `hstun-ctl path list\|add\|remove\|reset` / `user lines NAME` | the public paths of an exit and one `hstun://` line per path and carrier for a user, see below and [share-paths.md](share-paths.md) |
| `hstun-ctl backup [FILE]` | one private `.tar.gz` with every instance: settings, secrets, certificates, units |
| `hstun-ctl restore FILE [--test]` | check a backup (`--test`), or restore it |
| `hstun-ctl adopt [--dry-run] [--unit U]` / `forget` | bring a hand-installed setup under `hstun-ctl`, or stop managing it |
| `hstun-ctl clean [--name N]` | remove leftovers of an install that stopped half-way (config files, no service, no `install.conf`); a private backup is written first |
| `hstun-ctl uninstall [--purge]` | remove the units and firewall rules; `--purge` also deletes config, secret, decoy and, when no instance is left, the binary |

Re-running the installer for an instance that exists shows what it has and asks: keep it, change settings (certificate, secret and paths stay, so
paired entries keep working), or reinstall from scratch (new certificate and secret: every entry must be paired again).

Several instances can live on one host (`--name NAME` on every command, or pick from the menu).

Restoring a backup is equivalent to giving the archive root: it is unpacked as root, its unit files are installed and enabled,
and its `install.conf` is read by the installer's shell. Restore only archives you made yourself and kept private.

On a host shared with other local users: in nginx and cloudflared mode the backend listens on plain HTTP on 127.0.0.1 and believes
`X-Real-IP` / `CF-Connecting-IP` from any loopback peer, so a local user can spoof source addresses (logs, the failed-handshake
limit), and `/stats` on loopback (no password) lists session addresses, names and user ids. That is fine on a host only you use.

## Measuring the path: `test --matrix` and `hstun probe`

On the entry host (direct mode, where the entry dials the exit):

```bash
hstun-ctl test --matrix            # every carrier (ws, http, chunk) x TLS fingerprint (go, chrome, chrome133, chrome_nopq, firefox)
hstun-ctl test --matrix --quick    # shorter soak, smaller transfers
hstun probe -config /etc/hstun/client.toml -carrier ws -fingerprint chrome -fragment tcp   # one row, human or -json
```

Each row opens its own tunnel session (the running tunnel is not touched) and measures: how long the session takes to come up;
an echo of 1 KB, 4 KB, 16 KB, 64 KB, 256 KB and 1 MB (paths that cut a connection after a few tens of KB show up at the step where they
fail); an idle gap followed by one more echo; a soak of one small echo per second; and the speed of a download and an upload.
The verdict is `ok`, `unstable` (something that should have worked failed or was lost) or `blocked` (no session). The ranking
at the end is by **download** speed, because users download more than they upload. The command also prints what a stranger sees on the
same port (`/` and a random path), which should look like an ordinary website.

Probe streams need an exit of 0.5.0 or later (`disable_probe = true` turns them off); an older exit only gets the handshake and a
forward-stream check. Probe streams move at most 64 MB each and only for an authenticated entry.

The **calls** column comes from a voice-like UDP echo (`hstun probe -udp 5s`, the default; `-udp 0` skips it): 50 datagrams a
second of 160 bytes through the tunnel to the exit, which sends each one back itself. It reports loss (a datagram back after
1 s counts as lost), round trip p50 and p95, and jitter, and rates the path: `ok` (loss <= 1 %, p95 <= 300 ms, jitter
<= 30 ms), `poor` (up to 5 %, 600 ms, 60 ms: calls connect but break up) or `no` (worse, the chunk carrier, or the exit does
not have `udp = "on"`, so calls cannot go through it at all). It measures the tunnel, not the exit's own internet path. An exit
before 0.8 has no echo: the notes say "udp: not supported" and the column shows `no`; an hstun before 0.8 on the entry shows `-`.

The **packet-budget probe** (`hstun probe -budget 60`, off by default) runs first, before any other step: 60 small client writes,
each waited for (so each leaves as a packet of its own), then a 128 KB pull. Some paths from Iran cut a flow after 20-35 client
data packets, which the echo ladder, the soak and the race never reach: the handshake and a 1 KB echo pass and a real session
dies a few seconds later. A path like that fails this step (verdict `unstable`, the line says after how many writes), and the
other steps are skipped, since a cut flow answers nothing more. Use `hstun probe -budget 60 -carrier ... -json` to compare
carriers, exits or fingerprints.

How many packets a session spends: since 0.12.2, yamux writes a frame's header and body in one write (it was two records and two
TCP segments per frame), frames that are already queued leave in the same write, a keepalive's padding rides on the ping's record
(it was a record of its own), and a pooled `chunk_reuse` connection retires after 12-20 client writes as well as after its byte
budget. Since 0.12.3, a new connection's first writes (TLS Finished, the HTTP upgrade, the tunnel hello, the first stream opens) are held for up to 3 ms (`setup_hold`) and leave together, so a session's
setup costs about 5 client packets instead of 12 (measured on the ws path to a rig exit: 12 data packets before the first echo, 5 with the hold). On a path that lets a flow send only
about 13 client packets this is the difference between a session that cannot answer its first echo and one that answers a few. Set `setup_hold = "0s"` to turn it off.
The 3 ms coalescer window of realtime sessions now saves about a third of the records of a voice load instead of two thirds,
because there is less to save.

## Allowing calls on an exit

Calls, games and QUIC need UDP to every port, which goes through the SOCKS exit:

```bash
hstun-ctl edit --udp on        # [socks_exit] udp = "on" (turns the SOCKS exit on if it is off); also: install.sh exit --udp on
hstun-ctl edit --udp dns       # back to the default: UDP only to port 53 (DNS)
hstun-ctl status               # "udp level" and the UDP counters (associations, datagrams, drops, denied)
```

What it costs: the exit's IP now sends UDP to whatever public address a user names (the same `deny_private` policy as TCP;
multicast, broadcast and port 0 stay refused), so abuse reports for UDP floods land on it too; `max_udp_assocs_per_key` (128)
and `max_udp_pps_per_key` (2000) bound one key, and `max_mbit_per_key` counts UDP bytes. A call is about 50 packets a second each
way (100-200 kbit/s for voice, 1-3 Mbit/s for video). Each call from a device app or a direct-mode entry also opens one more
carrier session to the exit while it runs (the realtime session, so downloads do not delay the voice; it closes 2 minutes after
the call), which counts against `max_sessions_per_key` (16). Calls are best on ws, work on http, and do not work on chunk;
inside a TCP tunnel they stutter more on lossy paths than over a native UDP VPN. Check a path with `hstun-ctl test --matrix`
on the entry (the calls column).

## Finding good edge IPs: `scan-edges`

On an entry that dials a CDN, the edge address decides much of the speed, and which ones work changes from week to week.

```bash
hstun-ctl scan-edges                                   # the configured connect addresses plus one from each larger Cloudflare range
hstun-ctl scan-edges 104.16.0.0/28 104.21.43.1-30      # CIDR blocks (up to a /24) and last-octet ranges, at most 256 addresses
hstun-ctl scan-edges 104.16.0.1 --tries 8              # more handshakes per address
hstun edges -config /etc/hstun/client.toml -json 104.16.0.1   # the same without hstun-ctl
```

Each address gets a few TLS handshakes from this host with the instance's server name, fingerprint and certificate check (so an
address that does not serve the name fails). The list is ranked by loss, then median handshake time, and ends with a suggested
`connect = [...]` line. It changes nothing; apply it with `hstun-ctl edit --connect IP:PORT,IP:PORT,IP:PORT`. The running client also
re-tests its other addresses every 5 minutes and fails over by itself (see [config reference](config-reference.md)).

`hstun-ctl status` shows, for a chunk entry, the chunk sizes in use next to the configured ones, the shrink and grow counts, the edge in
use with its score, the last session end and the count of each end reason.

## Stopping and restarting

`systemctl stop|restart`, `hstun-ctl restart`, `update` and `edit` send SIGTERM, which starts a **graceful stop**:

1. The user ports close (entry) or the tunnel port stops accepting (exit), so nothing new starts; the exit also refuses new streams.
2. Streams already running get up to `drain_timeout` (default `10s`) to finish. A request that is in flight completes; a stream that is still open when the time is up is cut and its two ends see a connection reset.
3. A second SIGTERM or Ctrl+C stops at once.

Long-lived connections (a VLESS session that runs for hours) do not finish in 10 s, so a restart costs at most that much extra and then cuts them, exactly as before. Raise it (`--drain-timeout 60s`, or `drain_timeout` in the config) if your traffic is mostly short transfers and you want them never cut; `0s` restores the old stop-at-once behaviour. The systemd unit allows 90 s, so keep it below that.

While draining, `/stats` shows `"draining": true`, and the log says how many streams it is waiting for.

## Limits per key

`--max-mbit N` and `--max-new-streams N` on the exit (installer flags, also `hstun-ctl edit`) cap one secret key's bandwidth and stream rate, see [config reference](config-reference.md). They protect the exit when an entry misbehaves or its secret leaks; they are not traffic shaping for fairness between your own users, who all share the entry's key.

## Device users (the phone and PC apps)

A device app talks to the exit directly and sends each connection to its real destination, so it needs the SOCKS exit and its own key.
One command on the exit does both:

```
hstun-ctl user add ali-phone --expires 90d --mbit 20   # prints the pair code (and a QR code when qrencode is installed)
hstun-ctl user list                                      # id, name, created, expires, limit, active/expired/revoked
hstun-ctl user revoke ali-phone                          # takes effect within seconds, also for connected sessions
hstun-ctl user add ali-phone --connect 104.16.0.1:443,104.21.43.22:443   # exit behind Cloudflare: clean edge IPs go into the code
```

For an exit behind Cloudflare, `--connect` puts edge addresses into the code (a `connect=` line; `ech=cloudflare` there turns on ECH for a Cloudflare exit); the app and `install.sh entry --join`
dial them instead of resolving the name, which from Iran often returns addresses that lose or cut traffic. Find good ones from an entry
in Iran with `hstun-ctl scan-edges`; the app has "Find fast edge IPs" in the profile editor, which tests from the phone itself.

The first `user add` creates `/etc/hstun/user-master` and `users-revoked`, turns on `[socks_exit]` (private addresses and port 25 stay refused) and
restarts the exit once; entries reconnect by themselves. Each code carries only that user's key, never the exit's own secret, and a user cannot
change its expiry or limit. Give each code to one person over a private channel. `--socks-exit` on `install.sh exit` turns the SOCKS exit on
without users. The menu has "Add a device user" and "Users". An entry installed from a user's code (`install.sh entry --join`) works too.

On an **adopted** exit (a hand-made `server.toml`) the same commands work, but the config is never re-rendered. The first `user add`
makes targeted edits only: `user_master_files = ["/etc/hstun/user-master"]` and `users_revoked_file = "/etc/hstun/users-revoked"` are added
to `[server]` when they are missing, and `[socks_exit]` gets `enabled = true` (the section is added when there is none; `deny_private` and
`allow_ports` stay as they are, `udp = "dns"` is added only when there is no `udp` line). It keeps a timestamped copy
(`server.toml.bak-YYYYmmdd-HHMMSS`), runs `hstun check` with the instance's own binary, restarts the hstun unit, checks it is healthy, and
puts the previous config back (and restarts again) if any step fails. A `users.tsv`, `user-master` and `users-revoked` you made by hand
(tab-separated: id, name, created, expires, mbit) are used as they are, so `user list` and `user revoke` work on those entries too; if the
config already names other files, those are used. A new `user-master` is owned by the unit's `User=` and mode 0600.

Keep `users-revoked` in place: since 0.9.1 an exit whose `users_revoked_file` is missing or unreadable refuses **every user key**
(and closes their sessions within seconds) until the file is back, so a lost file cannot let revoked users in again; shared secrets
are not affected. The journal says `users_revoked_file is missing or unreadable` once when it happens and `readable again` when it
is back. A list that does not parse keeps the last good one (logged). To recreate an empty list:
`printf '# revoked user ids\n' >/etc/hstun/users-revoked && chown hstunsvc:hstunsvc /etc/hstun/users-revoked && chmod 0600 /etc/hstun/users-revoked`.

### Every way to reach the exit in one subscription

An exit can be reached by more than one road: its own domain (ws, http), a Cloudflare hostname (chunk), a second port. `hstun-ctl` keeps
the list of those public paths in `install.conf` (`SHARE_PATHS`; empty means "the default derived from this install") and prints, for one
user, one `hstun://` line per path and carrier. The PTunnel app groups the lines of one user and exit into one server with several paths and
picks the best, so one subscription is enough.

```
hstun-ctl path list
hstun-ctl path add cf cf.example.org:443 --carriers chunk --connect 104.16.0.1:443,104.21.43.22:443 --label CF
hstun-ctl user lines ali-phone --label Helsinki            # one line per path and carrier, private
hstun-ctl user lines ali-phone --json --path cf            # machine form for hsub user set-hstun --file -
hstun-ctl user add ali-tablet --lines                      # create a user and print all its lines at once
```

`user lines` reads the user from `users.tsv` and derives the same key `user add` printed (`hstun userkey -id`): nothing new is created and
the output is the same every time. The lines hold the user's key; the command warns on stderr and prints only the lines on stdout. `path add`
backs up `install.conf` and needs no restart. Details, examples and the hand-off to hsub: [share-paths.md](share-paths.md). `hstun pair-info LINE`
decodes a line without printing any secret.

Before you hand codes to people you do not know: the exit's IP then carries their traffic (abuse reports, blocklists, the law where the exit
runs), and the speed limit per user is the only fairness control. Keep the per-user `--mbit` and `--expires` short at first.

## Down alerts: `watch`

`hstun-ctl watch` runs the `test` checks of every managed instance (quietly, one process each with a 60 s limit; no `--matrix`, no bulk
transfer: an entry opens one stream through the tunnel, an exit checks its port and forward target) and keeps a small state file per
instance (`/etc/hstun[-NAME]/watch.state`: failures in a row, since when, last ok). After 3 failures in a row (`--fails N`) it writes **one**
warning to the journal, and one line when the instance passes again:

```
hstun-watch: instance e1 down since 2026-11-29 21:05 UTC: the exit closed the stream at once
hstun-watch: instance e1 recovered after 14m 10s (down since 2026-11-29 21:05 UTC)
```

```bash
journalctl -t hstun-watch          # the alerts
hstun-ctl watch --status           # on or off, and the state of each instance
hstun-ctl watch --disable          # remove the timer (and the state files)
hstun-ctl watch --enable           # install it again
```

The timer (`hstun-watch.timer` + `hstun-watch.service`, every 5 minutes with up to a minute of random delay) is installed by the first
install on a host (not with `--no-watch`) and removed with the last uninstall. `update`, `adopt` and the install of a second instance never
add it, so hosts installed before it existed stay as they are until you run `watch --enable`. `hstun-ctl status` shows a `watch` line
(red `DOWN since ...` while an instance is down, or `off`), and the menu header shows a red line for a down instance and `watch: off` when
the timer is not installed. Nothing leaves the host unless you turn on Telegram alerts (below); otherwise forward the journal yourself.

### Data quota and usage

The exit counts the bytes of every user (and static key) that go through its carrier connections: what it reads from the session
(**up**, the user's upload) and writes to it (**down**), tunnel framing and padding included, TLS and TCP headers not, so the numbers are
a little above the payload and close to what a provider bills. Totals are also kept per carrier (`ws`, `http`) and per listener address;
the exit cannot tell share paths apart (they differ only on the client side, a Cloudflare path and a direct one reach the same
listener). The counters live in memory, are written every minute and at shutdown to `usage_file`
(`/var/lib/hstun[-NAME]/usage.json`, 0600, written atomically, kept in the unit's `StateDirectory`) and read again at start; a crash loses
at most a minute. A state file that does not parse is moved to `usage.json.bad` and counting starts again (logged).

A user can have a **quota** and a **reset period**, stored in `users.tsv` next to the user and read by the exit itself (`users_file`):

```
hstun-ctl user add ali --expires 90d --quota 50GB --reset monthly            # sizes: 50GB 1.5TB 200MiB 12345 (bytes); GB = 10^9, GiB = 2^30
hstun-ctl user add bob --quota 20GiB --reset weekly --anchor 2026-12-07      # weeks start on the anchor's weekday; monthly on its day of the month
hstun-ctl user set ali --quota 100GB --reset monthly --anchor 2026-12-15     # change any of them later; --quota none removes the quota
hstun-ctl user set ali --expires 30d                                         # replace the expiry (see below); never = no expiry
hstun-ctl user list                                                          # used / quota, reset period, last seen
hstun-ctl user usage                                                         # table for every user
hstun-ctl user usage ali --json                                              # one user, for hsub (see below)
hstun-ctl user reset-usage ali                                               # period counters to zero now
```

Periods are in UTC: `daily` from 00:00, `weekly` every 7 days from the anchor date, `monthly` on the anchor's day of the month (the 1st
without an anchor; a short month uses its last day). `user add`/`set` take the anchor from `--anchor`, else today. Without `--reset` the
quota counts until `reset-usage` (and counting for a user starts when counting is on, or at its first connection). When a period ends
the counters of the period restart from zero; the lifetime totals are kept (`lifetime_up/down` in the JSON).

Over quota means the same as an expired key: **new sessions are refused** (the usual decoy behaviour, no hint) and **existing sessions are
closed within about five seconds** by the sweep that also closes revoked users. The user can connect again after the period resets or
after `user reset-usage` (the reset is a mark in `users.tsv`, so it works with the exit stopped too). The exit reads `users.tsv` again
when it changes (at most every two seconds) and no restart is needed, except the first time: `user add --quota`, `user set` and
`user usage --enable` add `users_file`/`usage_file` to `server.toml` (a targeted edit with backup, `hstun check` by the instance's own
binary, restart, health check and automatic undo) and a systemd drop-in with `StateDirectory=` for exits installed before this
feature; new installs have both. Needs an hstun release that knows the keys; `hstun-ctl update` first on an older host. A `users.tsv`
that the exit cannot read (it must be readable by the service user; the commands set that) means **no quotas are enforced**, which is
logged at start.

`user set --expires` changes the expiry that **counts**: the expiry inside a user's key cannot be changed without a new key, so
`users.tsv` gets an override (column 9) that the exit uses instead of the key's own; `user list` shows the effective date, and `user
lines` still derives the same key.

`users.tsv` columns (tab separated, `-` = unset; the first five are unchanged and old files keep working): id, name, created, expires
(of the key), mbit, quota bytes, reset period, anchor date, expiry override (Unix seconds, 0 = never), usage reset mark (Unix seconds).
A quota or expiry-override column that is not a number refuses that user (the log says why) instead of reading as "no quota"; a
`users_file` that exists but cannot be read refuses every user key until it can (after it has been read once, a later read error keeps
the last good list); a `users_file` that does not exist yet is logged at start and enforces nothing until it appears.

The admin listener (loopback, `admin_listen`) has `GET /usage` next to `/stats`:

```
$ curl -s http://127.0.0.1:$ADMIN_PORT/usage        # (pretty-printed here)
{"now":1796250000,"users":[{"id":"0123456789ab","name":"ali","up":1204332,"down":8442332177,"total":8443536509,
  "quota":50000000000,"reset":"monthly","period_start":1795305600,"period_end":1798156800,"expires":0,
  "last_seen":1796249990,"sessions":2,"over_quota":false,"lifetime_up":..,"lifetime_down":..,
  "by_carrier":{"ws":{"up":..,"down":..}},"by_listener":{"0.0.0.0:443":{"up":..,"down":..}}}]}
```

`up`, `down`, `total` are the current period (what counts against the quota). `hstun usage -config server.toml [-user N] [-json|-tsv]`
asks the running server and falls back to the state file; `hstun-ctl user usage NAME --json` wraps it and adds `exit` (the instance
name, or `--label`) and `updated`. It holds no key. To put the numbers into a subscription (`Subscription-Userinfo`), pipe it to hsub:

```
ssh helsinki 'hstun-ctl --name helsinki user usage ali --json' | hsub-ctl user set-usage ali --file -
```

A systemd timer for that push is in hsub's README (hsub never connects to an exit itself).

### Telegram alerts

`hstun-ctl watch` can also tell you on Telegram. The bot token and chat id live in `/etc/hstun/notify.conf` (0600, two lines
`TELEGRAM_TOKEN=` and `TELEGRAM_CHAT_ID=`, host-wide). The token is read from a file or stdin, never from an argument, is never printed,
and reaches `curl` through `--config -` so it is not in `ps`:

```
hstun-ctl notify set --telegram-token-file /root/tg.token --chat-id 123456789    # or --telegram-token-file - < file
hstun-ctl notify test       # sends "hstun <host>: test message"
hstun-ctl notify status     # on/off and the chat; never the token
hstun-ctl notify off        # removes the token file and the dedupe state
```

Messages, each **once per event** (`/etc/hstun/notify.state`, "epoch<TAB>key", kept 60 days; a failed send is retried by the next run):
an instance down (after the same N failures as the journal line, `--fails`), recovered, a user at **80 %** and at **100 %** of its quota
(per period: the next period alerts again, and so does a `reset-usage`), and a user's key **expiring within 3 days** (effective expiry).
`hstun-ctl watch --alerts-only` checks quota and expiry without running the tests. `HSTUN_TELEGRAM_API` replaces
`https://api.telegram.org` (the tests use a fake endpoint). `backup` copies `/etc/hstun`, so a backup then holds the token: it is 0600,
keep it private. Needs `curl`; the Telegram API must be reachable from the host (it is blocked in some countries: then use a proxy
through `HTTPS_PROXY` in the unit's environment, which `curl` honours).

## Rotating the secret

The exit accepts several secrets at once, so nothing has to be interrupted:

1. On the exit: `hstun-ctl rotate-secret`. It adds a second secret next to the first, restarts the service, checks that it is healthy (and undoes everything if it is not), and prints a new pair code.
2. On every entry: `hstun-ctl rotate-secret --join 'hstun-pair:...'`. The entry switches to the new secret, and goes back to the old one if its tunnel does not come up.
3. On the exit, when every entry is done: `hstun-ctl rotate-secret --finish`. Only the new secret is accepted from then on.

Run `hstun-ctl rotate-secret` again at any time during step 2 to print the same pair code. The menu has the same steps under *Rotate the secret*.

## Keeping hosts on one release

`hstun-ctl pin 0.5.0` stores the version; `hstun-ctl update` then installs exactly that release (and the menu stops announcing newer ones). `pin --clear` goes back to following the latest. The exit prints the entry's command with the installer URL of its own release (`.../vX.Y.Z/install.sh`), so both hosts start on the same version.

## Adopting a hand-installed setup

If you set hstun up by hand (your own systemd units and config under `/etc/hstun[-NAME]/`), `adopt` lets `hstun-ctl` manage it without
reinstalling anything:

```bash
bash <(curl ...) adopt --dry-run     # shows what it found, writes nothing
bash <(curl ...) adopt               # registers it
```

It scans `/etc/systemd/system/hstun*.service` for `ExecStart=... hstun[-x] server|client -config FILE`, checks that the binary accepts the
config, reads role, ports, paths and carrier from the config (and the nginx unit, its reload units and the domain for an nginx-fronted
exit), and writes one file, `/etc/hstun[-NAME]/install.conf`. Your units, configs, binaries and firewall rules are not touched. The config
directory must be `/etc/hstun` (default instance) or `/etc/hstun-NAME` with `server.toml` or `client.toml` inside; anything else is
skipped with a message. Unit and binary names may be custom (`hstun-chunk.service`, `/usr/local/bin/hstun-chunk`): they are recorded.
Afterwards `status`, `logs`, `restart`, `show-join`, `update`, `user` (see "Device users") and `uninstall` work as for installed instances.
`update` first runs `hstun check` with the new binary on every config and stops before replacing anything if one is rejected; it replaces
the shared binary and any custom binary of an adopted instance and keeps the old ones as `*.prev`.
`install.sh exit|entry` refuses to run over an adopted or otherwise unmanaged `/etc/hstun[-NAME]` (it would rewrite your files): adopt it
or pick another `--name`. `uninstall` of an adopted instance removes its units (and with `--purge` its config directory and binary), but
leaves ufw rules and certificates, which `hstun-ctl` did not create.


## Offline, from source, and releases

- Offline: copy `hstun_VERSION_linux_ARCH.tar.gz` and run with `HSTUN_TARBALL=/path/to/it`. When `SHA256SUMS` (and
  `SHA256SUMS.sig`) lie next to it, they are checked as for a download.
- From source: `HSTUN_BUILD=1 hstun-ctl update` (or on the first run). It downloads the source, fetches Go if needed and builds with the
  vendored dependencies. The Go toolchain is checked against the sha256 pinned in the installer for its pinned version and against the
  one go.dev publishes (`https://go.dev/dl/?mode=json&include=all`) before it is unpacked. The source itself is **not verified**: a build
  of `main` (the default without `--version`) is whatever was pushed last, and the installer says so.
- Pin a version: `--version 0.3.1` (or `HSTUN_VERSION`). Another repository (a fork): `--repo OWNER/hstun` (or `HSTUN_REPO`).
- Maintainers: `scripts/package.sh` builds `dist/hstun_VERSION_linux_{amd64,arm64}.tar.gz` and `SHA256SUMS`;
  publish with `gh release create vVERSION dist/hstun_*.tar.gz dist/SHA256SUMS --repo OWNER/hstun` (the release workflow does this
  for a pushed tag, with build provenance and the signature below).

### How a download is verified

1. Always: the tarball against `SHA256SUMS` of the same release. That only catches a broken download; whoever can publish a
   release can publish both.
2. When `gh` is installed and logged in on the host: `gh attestation verify` checks the build provenance the release workflow
   attests (`--signer-workflow OWNER/hstun/.github/workflows/release.yml`). A mismatch stops the install or update. If the host
   cannot reach GitHub's attestation API, `HSTUN_NO_ATTESTATION=1` skips this check (logged).
3. Once a signing key is set up (below): `SHA256SUMS.sig` with `ssh-keygen -Y verify` against the public key pinned in
   `install.sh` (`RELEASE_PUBKEY`). A downloaded release without a signature is refused whatever its version number says
   (the number comes from the release page, so it cannot decide that a signature is not needed), so a forged release cannot
   simply leave the signature out. Two exceptions, both your own decision: a local file (`HSTUN_TARBALL`) is checked against its
   `SHA256SUMS` with a warning, and an older version you ask for by number (`--version`) that is older than `RELEASE_SIGNED_SINCE`
   is installed with a warning. `update` also refuses to move to a release older than the installed one (`--force` or
   `--version` overrides).

The installer prints what it checked (`verified: checksum, build provenance, signature`), or a warning when it could check the
checksum only.

### Release signing (maintainer, one time)

The workflow needs the repository secret and fails without it: an unsigned release would be refused by every installer, so it is
not published. It also checks the new signature against the key pinned in `install.sh` before anything is uploaded, and checks
that the tag matches the version in `cmd/hstun/main.go` and `INSTALLER_VERSION`, and that the tagged commit is on `main`.

```bash
ssh-keygen -t ed25519 -N '' -C hstun-release -f hstun-release   # offline, on your own machine
gh secret set HSTUN_RELEASE_SIGNING_KEY -R OWNER/hstun <hstun-release
cat hstun-release.pub                                            # the public half
```

Keep `hstun-release` (the private key) offline, or delete it once the secret is set (a new key means a new pin). Then in
`install.sh` set `RELEASE_PUBKEY="ssh-ed25519 AAAA..."` (the `.pub` line without the comment) and `RELEASE_SIGNED_SINCE` to the
first version that will be signed, and release that version. Installers from before then do not check signatures; hosts pick
up the check with their first `hstun-ctl update` to it. Check a release by hand:
`printf 'hstun-release %s\n' "$(cut -d' ' -f1,2 hstun-release.pub)" >allowed && ssh-keygen -Y verify -f allowed -I hstun-release -n hstun-release -s SHA256SUMS.sig <SHA256SUMS`.


## Versioned installer URL

`.../main/install.sh` always runs the newest script. To pin the script as well, use a tag: `bash <(curl -Ls https://raw.githubusercontent.com/HamidrezaTg/hstun/vX.Y.Z/install.sh)`.
