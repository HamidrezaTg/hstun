# cfprobe: measuring how a path cuts connections to Cloudflare

`hstun cfprobe` finds out how a network (here: Iranian DPI) blocks or throttles
TLS connections to a Cloudflare-fronted host. Earlier measurements
([advanced-cloudflare.md](advanced-cloudflare.md)) saw a connection survive about
20 KB up and 48 KB down, then everything is silently swallowed, and websocket
sessions closing every 20-30 s, independent of IP and port. cfprobe turns that into
numbers you can repeat, compare by hour, SNI, TLS fingerprint, ALPN and edge IP, and
summarise in plain sentences.

It has two halves:

- the **responder**, an optional handler in the hstun exit (`cfprobe = true`): serves N random bytes, accepts N bytes
  and says how many arrived, echoes, answers websocket upgrades, and keeps a short list of what it saw per request id,
  so an upload that was swallowed can still be measured from the server side;
- the **client**, `hstun cfprobe`, run from a VPS inside Iran against your own Cloudflare-fronted exit.

## Safety

- A strict **byte budget** per run (default 50 MB, both directions, TLS handshakes included). Reads are shortened and writes
  cut at the limit, so the run cannot exceed it. A **time budget** (default 25 min) also applies. When one runs out the
  record says `truncated` and keeps what finished.
- Nothing is ever sent to a third-party host except plain TLS handshakes (`-sni-list`). The domain-fronting test
  (`-front-sni`) sends one 1 KB request to the edge IP of *our* host with the other name only in the TLS SNI.
- Certificate verification is never turned off. A name the edge's certificate does not cover simply fails and is
  recorded as such.
- No secrets in results: the record carries the target host name, never the secret path or the key; error strings are
  scrubbed of both.
- The responder answers only requests with a valid MAC header (`X-Cf-Auth`: timestamp, one-time nonce, HMAC-SHA256 over
  method, target and time, keyed from the hstun secret or a probe key). Everything else, including a wrong key, an old
  timestamp, a replay and an unknown op, gets the site's ordinary 404. Wrong requests count against
  `auth_fail_per_min_per_ip`. Per client IP: 30 requests/s, 8 at once, 256 MiB per minute; 32 at once overall; at most
  16 MiB per request. Keep it off when you are not measuring.

## 1. Enable the responder on a cloudflared exit

On the exit (the host behind `cloudflared`), in the server's `server.toml` add under `[server]`:

```toml
cfprobe = true
# optional: a key of its own, so the tunnel secret never leaves the exit
# cfprobe_key_file = "/etc/hstun-cf/probe.key"
```

Without `cfprobe_key_file` the MAC is checked against the server's `secret_files`. For a separate key:

```bash
sudo hstun keygen -out /etc/hstun-cf/probe.key      # prints only the key id
sudo chmod 600 /etc/hstun-cf/probe.key
sudo chown hstun:hstun /etc/hstun-cf/probe.key       # the user the service runs as
```

Copy that key file to the measuring host (`scp`, mode 0600). Restart the exit and check the log:

```bash
hstun check -config /etc/hstun-cf/server.toml -mode server
sudo systemctl restart hstun-server              # or the instance's unit
journalctl -u hstun-server -n 5 | grep cfprobe   # "cfprobe responder enabled"
```

The responder lives at `<http_path>/cfprobe/` (the `http_path` of server.toml, which is your secret path), on whatever
hostname the tunnel serves, so it needs nothing in cloudflared's ingress or the Cloudflare dashboard. The `http`
carrier does not have to be enabled. Turn it off again with `cfprobe = false` and a restart.

## 2. Run it from an entry host

The simplest way is the entry's own client config (it supplies server, SNI, `http_path`, secret, TLS settings,
fingerprint and the `connect` edge list):

```bash
# one run of everything (about 5 minutes for A, B, D; C adds 2 minutes), result summary on the screen
hstun cfprobe -config /etc/hstun/client.toml -out cfprobe.jsonl -label ir-vps-1

# without a config
hstun cfprobe -server exit.example.com:443 -http-path /your-http-path -key-file ./probe.key \
  -out cfprobe.jsonl -label ir-vps-1
```

Useful flags (all in `hstun cfprobe -h`):

| flag | default | meaning |
|---|---|---|
| `-exp A,B,C,D` | all | A: per-connection byte cut, down and up, HTTP/1.1 and HTTP/2, threshold search plus one-connection cumulative check. B: dependence on SNI/Host, edge IP, TLS fingerprint, ALPN, method/content-type/path shape, write (record) size, TCP segment size, Nagle, pacing, websocket upgrade. C: idle gaps and lifetime. D: new connections per second. |
| `-budget 50MB` | 50MB | byte budget per run |
| `-time-budget 25m` | 25m | time budget per run |
| `-stall 5s` | 5s | silence this long counts as a swallowed connection |
| `-min 4KB -max 2MB -resolution 2KB` | | range and precision of the threshold search |
| `-quick 256KB` | | size of the one-shot transfers in B |
| `-edges 104.16.0.1,104.21.43.22` | the config's `connect` | edge IPs compared in B |
| `-dial IP[:port]` | first `connect`, else DNS | edge used by every other connection |
| `-fingerprints chrome,firefox,go,chrome_nopq` | | profiles compared in B |
| `-own-hosts a.example.com,b.example.com` | | other hostnames you control on the same edge: full tests with that SNI and Host |
| `-sni-list x.example,y.example` | | third-party names: TLS handshake only |
| `-front-sni www.cloudflare.com` | | SNI of the fronting attempt, our Host; `-` turns it off |
| `-d-levels 2,5,10,20,40 -d-secs 20` | | new connections per second and seconds per level in D |
| `-idles 5s,15s,30s,60s,120s -life 120s` | | C: idle gaps, trickle length |
| `-exp A -budget 5MB` | | a quick check of the main numbers |
| `-json` | | print the run record instead of the summary |

Experiments run in random order, and so do the variants inside B and the levels in D (`-seed N` repeats an order).
An idle gap of 120 s may also be the exit's own `IdleTimeout` (120 s); the record says so.

### Repeating over days

```bash
# every 30 minutes for 48 hours, appending one JSON line per run (survives restarts: just run it again)
hstun cfprobe -config /etc/hstun/client.toml -out cfprobe.jsonl -label ir-vps-1 \
  -repeat 30m -duration 48h -quiet
```

or from systemd/cron with an external timer and no `-repeat`:

```bash
# /etc/cron.d/cfprobe: every 30 minutes
*/30 * * * *  root  hstun cfprobe -config /etc/hstun/client.toml -out /var/lib/cfprobe/cfprobe.jsonl -label ir-vps-1 -quiet
```

Fifty megabytes per run and 48 runs a day is about 2.4 GB a day at the limit; lower `-budget` (for example `-exp A,B -budget 8MB`) for a long
series. The by-hour table only needs A and B.

## 3. Read the report

```bash
hstun cfprobe report cfprobe.jsonl                  # text: conclusions first, then the tables
hstun cfprobe report cfprobe.jsonl -json            # the same as JSON
hstun cfprobe report cfprobe.jsonl -tz-offset 0h    # by-hour clock; default is Iran, UTC+3:30
```

The report prints plain sentences first, for example: how many KB one connection moves up and down before it stops (median, middle half and
extremes, and whether the stop is a silent blackhole, a reset or a clean close); which factor (SNI, fingerprint, ALPN, edge, request shape,
record or segment size, pacing, websocket) moved the cut or removed it, or that none did; whether it varies by time of day; which idle gap kills
a connection and after how many seconds a trickling one dies, with and without earlier traffic; at which connection rate new handshakes start to
fail and whether the host is slower afterwards; what Cloudflare answered to the fronting attempt; whether handshakes with other SNI names
complete. Below that come the tables: cut size by hour, SNI, fingerprint, ALPN, edge and the other factors, the time-based tests and the rate levels.
A line that cannot be parsed (a run cut off by a reboot) is skipped and counted.

How to read the numbers:

- *Threshold* is the number of body bytes that still got through on one connection (for an upload as the responder counted them).
  The wire figure in `threshold_wire` counts at the TCP socket, TLS handshake included: compare that one with a DPI rule that counts packets.
- *no cut* means the largest size tried (`-max`) went through on every try.
- Variants in B are compared with the baseline measured in the same runs; a variant counts as a change when its median moves more than 30% or the cut is gone.
- A threshold is only meaningful if the path cuts at a fixed byte count. If the numbers scatter widely the cut is probably random or time-based: see C.

## Result record

One JSON object per line: `schema`, `start` (UTC), `hour_utc`, `target` (host name only), `seed`, `budget_bytes`, `spent_bytes`,
`truncated`, and `results`, each with `exp`, `name` (`threshold`, `cumulative`, `quick`, `handshake`, `front`, `idle`, `lifetime`,
`lifetime_echo`, `rate`), `dir`, the `variant` (factor and values), `cut`, `threshold`, `mode`, `outcome`, metrics, notes and for A the
individual trials with wire byte counts.

## Not covered

- Direct-IP (no SNI) connections and UDP/QUIC are not measured.
- Record size and pacing apply to HTTP/1.1 uploads and to the responder's downloads; in an HTTP/2 connection the framer decides.
- The full-duplex echo of C needs a front that streams request bodies; if none comes back it is reported as `echo_unsupported`.
