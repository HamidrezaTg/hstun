# The subscription agent (`hstun client` with `subscription`)

An entry-role `hstun client` whose `[client]` section has `subscription = "https://..."` is an **agent**: the Linux and Windows
counterpart of the PTunnel app's data layer. It reads a subscription ([subscriptions.md](subscriptions.md)), groups the lines into
servers with paths, runs the best path, measures the others and moves to the next one when the path in use stops working. Without
`subscription` nothing changes: one server from the config. The logic is shared Go code, written once:

| package | what |
|---|---|
| `internal/paths` | groups (`pair.Code.GroupID()`), ranking, pins, failover, speed policy |
| `internal/edgecheck` | the Cloudflare edge verification sequence, per-network records, network id |
| `internal/diag` | the diagnostics report and its scrubbing |
| `internal/agent` | the supervisor that wires them to `client.Client` (one client per path, one shared set of listeners) |

## Config

```toml
[client]
role         = "entry"
subscription = "https://panel.example/sub/TOKEN"   # the URL is a secret: keep the file 0640
# subscription_interval = "12h"
# group = "Helsinki"        # a subscription with several servers: by name or group id (default: the first)
# path  = "Helsinki · ws direct"   # pin a path: never left, even when dead
# speed_top = 5             # speed-test the 5 lowest-ping paths ...
# speed_bytes = "5MB"       # ... with at most 5 MB each (both directions together); results are reused for 48 h
# edge_check = "24h"        # 24h | 48h | off: verify the Cloudflare edges of a path
# report = true             # diagnostics report, only when the subscription asks (PTunnel-Report: 1)
# state_dir = "/var/lib/hstun"
admin_listen = "127.0.0.1:9110"

[[forward]]
name   = "x1"
listen = "127.0.0.1:20151"
```

`server`, `secret_file`, `user_token` and the exit's paths come from the lines. The rest of `[client]` (fingerprint, padding, `conns`,
chunk tuning, `drain_timeout`) applies to every path; the forwards and `[socks]` stay in the file and are never rebound when the path
changes. `conns` left at the built-in 4 becomes 2 (1 for chunk), the app's numbers; set it to change that.

Installer: `hstun-ctl entry --subscription URL [--name N] [--forward LISTEN=NAME ...] [--socks ADDR]` writes this file (no secret file; the
unit gets `StateDirectory=hstun[-NAME]`).

## What it does

- **Start.** Loads `state_dir/paths.json` and the last good subscription (`subscription.cache`, 0600, it holds the lines' secrets), fetches
  the subscription (retrying while there is nothing saved), pings every path (3 TLS handshakes, median) and starts the best one.
- **Best path** (identical to the app, `paths.Rank`): the lowest ping that passed; pings in the same 10 ms step are ordered by download
  speed, then ping, then the order of the lines. A failed ping ranks after every one that passed. A pin (`path`) wins.
- **Race at connect** (`paths.Candidates`, `agent/race.go`, `client.RaceProbe`): when the agent connects a server (at start, after a
  failover, when the path in use left the subscription) it does not try paths one after another. The best 3 candidates (the ranking above;
  paths whose ping failed are left out while others passed; the path remembered for this network goes first) are started 250 ms apart,
  the next one at once when every earlier one has failed. Each racer does the carrier handshake and one 64-byte echo through the session
  (an exit that refuses probe streams counts as passed: the refusal came back). The first to pass wins, the others are cancelled and their
  sessions closed before the winner is started as the normal client (a second handshake; the racers' sessions never join the listeners'
  hub, so no user traffic reaches them). A pinned path or a one-path server is not raced; when nobody passes (25 s budget) the best candidate
  is started as before and the failover goes on from there. `/stats` (`agent.race`) and `hstun sub show` give the race: winner, total time,
  per racer the start offset, connect and echo times and the result (`won`, `lost`, `failed`, `not_started`); the active path's `why` says
  `raced 3, X won`.
- **Best path per network**: the path that won a race, or stayed connected for a minute, is stored in `paths.json` (`best`, by network id;
  the last 8 networks, forgotten after 30 days) and goes first in the race on that network. A path that makes the failover leave it
  is forgotten for that network. `/stats` shows it as `agent.remembered`.
- **Failover** (`paths.Failover`): when the first connect fails, or after a session was up and none came back within 15 s, the agent
  moves to the best untried path of the group (racing it against the next best untried ones); every path is tried once per outage, it stays quiet when all were tried, and starts over
  after 5 minutes without a session. A pinned path or a one-path server is never left. `/stats` says which path is active and why it switched.
- **Speed policy.** A few seconds after start and then every 6 hours: ping all paths, speed-test the `speed_top` lowest-ping ones that have no
  result younger than 48 h (one test at a time, each capped by `speed_bytes`, half per direction). Results are in `paths.json`.
- **Cloudflare edges** (`edge_check`), per path that goes through Cloudflare (it lists `connect` edges, or its name resolves into Cloudflare's
  ranges) and per network (the host's default-route interface and gateway, hashed; the last 8 networks are kept):
  1. passive proof: the best stored edge that carried at least 5 MB at 1 Mbit/s or more (over the seconds in which it moved anything) in the last
     minutes is verified, no test needed;
  2. else a capped speed test through the best stored edge, then the second one;
  3. else handshake-rank the other stored edges and speed-test the best;
  4. else discovery: handshake-rank the path's own and stored edges plus about 100 random Cloudflare addresses, speed-test the top 5.
  A test **passes** at 1 Mbit/s down and 0.25 Mbit/s up. A check runs when the record is older than the period, and at most once an hour when the
  active edge keeps failing. The verified list is used at the next connect.
- **Subscription refresh** every `subscription_interval` (through the tunnel when it is up, else direct); a subscription with foreign links
  (vless://, ...) or no servers is refused and the old servers stay. A path that disappears is left for the best one.
- **Mirrors**: a response may carry `PTunnel-Mirrors: <url>, <url>` (absolute https URLs, at most 5; see [subscriptions.md](subscriptions.md)).
  The agent keeps them in `subscription.mirrors` (0600, they are secrets) and, when the main URL does not answer (DNS, connect, TLS, timeout,
  HTTP error), tries them in order with the same User-Agent, through the tunnel when it is up, else direct; the first good answer is used and
  `/stats` (`subscription.source`: `main` or `mirror N`) says which one worked. An answer that arrives but is unusable (foreign links, no
  servers) is final: the mirrors would say the same. The main URL's answer sets the list (no header = none); a mirror's answer replaces it
  only when it lists some. The URLs are never logged or shown.
- **Diagnostics report**, once a day, only when the response carried `PTunnel-Report: 1` and `report` is not false: [diagnostics.md](diagnostics.md).

## Looking at it

```
hstun-ctl [--name N] sub show      # server, active path and why, last fetch, reports
hstun-ctl [--name N] sub paths     # every path with ping, speeds and the active one
hstun-ctl [--name N] sub edges     # stored edges and how they were verified (traffic | speed | scan | none)
hstun-ctl [--name N] sub refresh   # fetch the subscription now
hstun-ctl [--name N] sub scan      # run the edge discovery now
```

(`hstun sub -config FILE show|paths|edges|refresh|scan [-json]` is the same without the installer.) They talk to `admin_listen`; `/stats`
has an `agent` object (subscription state, paths, `active`, `events`) next to the client's usual figures, and holds no secret. The two POST
endpoints (`/sub/refresh`, `/edges/scan`) need the header `X-Hstun-Admin`, which a web page cannot send.

## State

`paths.json` (0600): speeds by path, edges by network and path, the best path by network, the diagnostics counters, the last report time. It names paths by their
subscription key (server, carrier, user id), never by secret. `subscription.cache` (0600) holds the share lines and `subscription.mirrors` (0600) the backup URLs. Delete them to start fresh.

Windows: [windows-agent.md](windows-agent.md). Tests: `internal/paths`, `internal/edgecheck`, `internal/diag` (tables that mirror the
Kotlin tests), `internal/agent`, `internal/e2e/agent_test.go` (two exits, one dies), `scripts/test-agent-install.sh`.
