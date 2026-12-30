# The hstun panel (hsub)

This was the separate project **hsub**; it is part of hstun now: one repository, one binary (`hstun panel ...`, `hstun node-agent ...`) and one
installer (`hstun-ctl panel ...`, `hstun-ctl node-agent ...`). The name hsub survives in places: the header comments of old configs, the join string
prefix `hsub-node:` and the release signing namespace.

[English](README.md) · [فارسی](README.fa.md)

A small panel for **hstun** exits, in the spirit of the 3x-ui panel: it knows the hosts that run hstun (nodes) and what they run
(inbounds), you create users and attach inbounds to them, and each user gets one secret subscription URL that PTunnel and the hstun
agent import. It serves hstun only: no Xray, no 3x-ui, no other subscription sources.

```
 node A (node agent) ◀──┐                          ┌──▶ PTunnel / hstun agent
 node B (node agent) ◀──┼── panel + server ───┤    https://sub.example.org/<base_path>/<token>
 users, quotas, expiry ─┘   (keys, usage, lines)   └──▶ one URL per user
```

Pre-release, not independently audited. Design notes: [panel-design.md](panel-design.md).

## What it does

- **Nodes and inbounds.** A small agent on each host that runs hstun exits ([node-agent.md](node-agent.md)) finds them: every
  hstun instance is an *inbound* (mode, listen address, carriers, public paths, users, sessions). You add the host once with its join
  string; new inbounds show up by themselves.
- **Users with attached inbounds.** `hstun-ctl panel user attach alice Jery/cf` makes alice's key on that exit, and her subscription then
  lists the exit's lines. Attach only one node and only that node's lines appear. Detach revokes the key.
- **One quota for the whole user.** The panel adds up the usage over all attached exits. When it passes `--total` the keys are cut on
  every exit (and restored at the next reset: `--reset daily|weekly|monthly`). Expiry, speed limit per key and a note are per user.
- **The subscription.** Base64 `hstun://` lines (also `?format=plain` and `?format=json`), with `Subscription-Userinfo` (used, total,
  expiry), `Profile-Title`, `Profile-Update-Interval`, the announcement, and a decoy 404 for every other URL, method and wrong
  token. Per-IP rate limit.
- **A web panel** (off until you enable it): dashboard, nodes, inbounds, users with quota bars and QR codes, settings, activity log, backups,
  in English and Persian. [panel.md](panel.md)
- **Diagnostics reports** from PTunnel, Telegram alerts for them, and an IP-to-ASN table (below).

## Quick start

On the server that will run the panel, as root:

```bash
bash <(curl -Ls https://raw.githubusercontent.com/HamidrezaTg/hstun/main/install.sh) panel install --public-base https://sub.example.org
```

It creates the `hstunpanel` system user, `/etc/hstun-panel/panel.toml` (random `base_path`) and a hardened systemd unit (`hstun-panel.service`). Then:

1. Put TLS in front. Examples: [deploy/panel/nginx.example.conf](../../deploy/panel/nginx.example.conf) and
   [deploy/panel/cloudflared.example.yml](../../deploy/panel/cloudflared.example.yml). Proxy only `/<base_path>/` to `127.0.0.1:18480`.
   Behind a proxy set `trust_proxy = true` so the rate limit sees the real client address.
2. On every host that runs hstun exits, install the agent (it listens where you say; use an address only the panel can reach) and
   hand the join string to the panel:

   ```bash
   # on the node
   hstun-ctl node-agent install --listen 100.64.0.9:18490 --allow 100.64.0.0/10
   # on the panel host, paste the join string on stdin (it holds the node's token)
   hstun-ctl panel node add Jery --join -
   hstun-ctl panel inbound list
   ```
3. Add a user and attach inbounds:

   ```bash
   hstun-ctl panel user add alice --attach Jery/cf --attach Helsinki/app --total 200GB --reset monthly --expire 2027-12-31
   hstun-ctl panel user show alice --url        # the URL is the user's secret: send it privately
   ```

Prefer a web page? `hstun-ctl panel web enable --listen <private address>:18481`, then `hstun-ctl panel web set-password --random`
([panel.md](panel.md)).

The panel talks to the agents every 30 seconds (`reconcile_interval`) and right after you change the users file. `hstun-ctl panel user show
alice` shows, for each inbound, its state (`ok`, `cut`, `error` with the reason) and the usage.

An existing hstun key (made with `hstun-ctl user add`) is taken over when the user has the same name: attach the inbound and the
panel sets its limits to match.

### Commands

| command | |
|---|---|
| `node add NAME --join STRING\|-` | add a node; the agent is asked first (`--no-check` skips it) |
| `node list` / `show NAME` / `enable` / `disable` / `set-join NAME --join -` / `remove NAME [--force]` | |
| `inbound list [--node NAME]` | what every node runs, asked live |
| `user add NAME [--attach NODE/INBOUND[:path,path]]... [--total 200GB] [--expire 30d\|DATE\|never] [--reset none\|daily\|weekly\|monthly] [--reset-day N] [--mbit N] [--title T] [--note N] [--interval H]` | create |
| `user set NAME [the same flags]` | change what is given |
| `user attach NAME NODE/INBOUND[:paths]...` / `detach NAME NODE/INBOUND...` | give or take inbounds (`:paths` limits the lines to some of the inbound's paths) |
| `user list` | state, inbounds, used / total, expiry (never the keys) |
| `user show NAME [--url]` | details; `--url` prints the secret URL (needs `public_base`) and the URL on each `mirrors` base |
| `user reset-usage NAME` | zero the used data on every exit now |
| `user rotate-token NAME` | new URL, the old one stops working |
| `user disable NAME` / `enable NAME` | a disabled user keeps its keys but every exit refuses them |
| `user remove NAME [--keep-keys]` | delete the user and revoke its keys |
| `user set-hstun NAME ...` | lines added by hand (`--hstun`, `--hstun-pair`, `--file`, `--add-file`); not needed for attached inbounds |

How the exits are kept in line, so you know what to expect:

- A user who is disabled, expired or over the total quota is **cut**: the key stays on the exit but with a limit it has already reached,
  so the exit refuses it within seconds. Enabling, renewing or the next reset lifts the cut without a new key.
- `detach` and `remove` **revoke** the key (the exit closes its sessions). If the node is down, the revocation waits and is retried.
- If a node cannot be reached, nothing is removed or created for it; the user's cached lines keep being served and `user show` says why.
- The speed limit (`--mbit`) applies to keys made after it is set; to change it for an existing key, detach and attach again.
- Expiry is by day: a user with `--expire 2027-12-31` keeps working to the end of that day (UTC).

### Telegram alerts for report flags (optional)

`hstun-ctl panel notify set --telegram-token-file - --chat-id N < token.txt` (the token is read from a file or stdin, never from the command
line; stored in `/etc/hstun-panel/notify.conf`, mode 0600, same format as hstun-ctl's), `notify test`, `notify status`, `notify off`. Then
`hstun-ctl panel report --since 24h --notify` sends the flagged problems of the diagnostics reports (a path failing on a network, crashes,
battery restrictions) once per problem per day (state: `data_dir/notify.state`; numbers are ignored when comparing, so "fails 80%" and
"fails 85%" are one problem). Run it daily from cron or a timer. Details: [notify.md](notify.md).

### Announcement (`announce`, `announce_url`)

`announce = "..."` (one line, at most 280 characters) is sent to every client as the header `Announce: base64:<text>`, and
`announce_url = "https://..."` as `Announce-Url`. PTunnel shows the text on the home screen under the subscription's name (a tap
opens the page); Hiddify reads the same headers. Use it for "new app version", "server moved" or "support: ...". Remove the lines
and restart to take the message down. The text is public to anyone with a valid subscription URL, so keep secrets out of it.

`announce_lang = { fa = "...", ar = "...", zh-cn = "..." }` gives the same message in other languages (lowercase tags, each at
most 280 characters on one line; `announce` stays the default and is required). The client's `Accept-Language` header picks the
text: the first language it lists that the config has (`zh-CN` finds `zh-cn`, then `zh`), else `announce`. PTunnel sends its app
language; other clients send their own or none. The answer then carries `Vary: Accept-Language`.

### Backup subscription URLs (`mirrors`)

`mirrors = ["https://other.example.org", ...]` lists public bases of other hostnames that reach this same hsub (a second
Cloudflare name, another fronted address); `https://` only, at most 5. PTunnel and agent answers then carry
`PTunnel-Mirrors: <mirror1>/<base_path>/<token>, <mirror2>/<base_path>/<token>` so the app can fetch the subscription from another
name when the main one is blocked. The header is sent only to those clients and only when mirrors are configured. It holds the
token, so hsub never logs it. Your reverse proxy or tunnel must route each mirror hostname to hsub. `hstun panel user show NAME --url`
prints the mirror URLs under the main one.

### Diagnostics reports from PTunnel

PTunnel can send a daily diagnostics report (per-path connects and failures, errors, speeds, the CDN edge in use, crashes, scrubbed
logs, and the AS of the user's network) to the server its subscription came from. hsub tells the app by adding the header
`PTunnel-Report: 1` to PTunnel's subscription responses and takes the report on `POST /<base_path>/<token>/report` (the token
identifies the user; anything wrong gets the decoy 404; 64 KiB, gzip allowed; one report per user per 10 minutes).
`GET .../asn` answers `{"asn":...,"org":...,"cc":...}` for the requester from the public-domain iptoasn.com table without storing
the address (`hstun-ctl panel asn-update`, weekly timer; set `trust_proxy = "cloudflared"` behind cloudflared).

Reports are JSON lines under `data_dir` (default `/var/lib/hstun-panel/reports/`, 30 days, 200 MB cap, client addresses only as a salted
hash). Read them with:

```bash
hstun-ctl panel report [--user NAME] [--since 24h|7d] [--json]    # summaries and flagged problems
hstun-ctl panel report show NAME [--last N]                       # raw reports, logs included
```

Schema, limits and what is never collected: [reports.md](reports.md). Turn it off with `reports = false`.

## Formats

- default: base64 of the `hstun://` lines.
- `?format=plain`: the same lines, one per line.
- `?format=json`: `[{"hstun": "hstun://...#name", "remarks": "name"}, ...]`, the form PTunnel also reads.

## Upgrading from hsub 0.2.x (the separate project)

On the host that runs hsub 0.2.x: update hstun to 0.12.0 or later (`hstun-ctl update`; on a host with no exit install it with the one-line
installer's `panel install`, or copy the `hstun` binary), then take the panel over:

```bash
hstun-ctl panel adopt-hsub --dry-run   # shows what it would move
hstun-ctl panel adopt-hsub             # backs everything up first; if anything fails the old hsub is put back and started again
```

It backs up `/etc/hsub` and `/var/lib/hsub` to `/etc/hsub.adopt-backup-*.tar.gz` (the file holds every subscription token: keep it private or
delete it when you are satisfied), moves the config, users and reports to `/etc/hstun-panel` and `/var/lib/hstun-panel`, keeps the service account
and every subscription URL, replaces `hsub.service` with `hstun-panel.service`, and leaves an `hsub-ctl` command that forwards to `hstun-ctl`.
The first write of the users file keeps the old one as `users.json.bak-0.2` and drops what the panel does not use (upstream subscriptions, 3x-ui
ids, stored usage). Lines added by hand stay and are still served. Config keys that belonged to the 3x-ui sync (`[xui]`, `[cache]`, `[static]`,
`user_agent`, `usage_max_age`) are read and ignored; `hstun-ctl panel check` lists them.
Then install the agents, add the nodes and `user attach` each user to the inbounds that user should have: a user whose key already exists on the
exit under the same name keeps it (the panel's expiry and total quota replace the key's own limits).

## Config

See [deploy/panel/panel.example.toml](../../deploy/panel/panel.example.toml): listen address (loopback by default), `base_path`, `public_base`, `mirrors`,
users file, `reconcile_interval` (how often the agents are read, default 30s), `trust_proxy` (`true` or `"cloudflared"`), report storage
(`data_dir`, `reports`, `report_days`, `report_max_mb`, `asn_db`), rate limit, decoy. Unknown keys are an error.

## Security notes

- **The URL is the credential.** Anyone who has `https://.../<base_path>/<token>` gets that user's servers and hstun key. Send it
  over a private channel; rotate with `user rotate-token` when it leaks.
- **Put hsub behind TLS** (nginx, Caddy, cloudflared). hsub itself speaks plain HTTP and listens on loopback; it warns when
  configured otherwise.
- The users file holds subscription tokens, the **agent tokens of the nodes** and the cached hstun lines (each holds a user's key):
  mode 0600, owned by the panel's service account (`hstunpanel`; `hsub` on a host that was taken over from the old project). The panel warns when it is more open. Keep it out of backups that others can read. Whoever holds a node's
  token can manage the hstun users of that host, so reach the agents only over a private network ([node-agent.md](node-agent.md)).
- Tokens are 192 random bits and compared in constant time. They are never logged (logs name the user).
- Diagnostics reports are opt-out (`reports = false`), never contain client addresses or destinations, and expire (see
  [reports.md](reports.md)).
- Every network read has a deadline and a size cap; unknown paths cost a small delay and no request to any node.

Details and reporting: [SECURITY.md](../../SECURITY.md).

## Development

```bash
export PATH="$(mise where go@1.26)/bin:$PATH" GOTOOLCHAIN=local
scripts/test.sh              # vet, gofmt, go test -race
scripts/test-install.sh      # installer in a temporary directory (builds and signs a local release)
```

Dependencies are vendored (only BurntSushi/toml). License: AGPL-3.0-or-later, see [LICENSE](../../LICENSE).
Releases are signed with `ssh-keygen -Y` (namespace `hstun-release`); `install.sh` checks the signature once a public key is
pinned in `RELEASE_PUBKEY`.
