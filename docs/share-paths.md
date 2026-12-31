# Share paths: one subscription, every way to reach an exit

An exit can be reachable by several roads at once: its own domain, a Cloudflare-fronted hostname, another port. A user has **one key**
per exit (`hstun-ctl user add`), and each road is a different `hstun://` share line with that key. `hstun-ctl` keeps the list of roads
(the **share paths**) per exit instance and prints, for one user, every line. Put them in the user's subscription (hsub) and the PTunnel
app groups the lines of one user and exit into one server with several paths, then picks the best.

## What a path is

| field | meaning |
|---|---|
| id | `[a-z0-9_-]`, up to 16: how you name it in commands (`direct`, `cf`) |
| address | public `host:port` the app connects to; the host is also the TLS name and the HTTP Host. IPv6 in brackets |
| edges | optional comma list of `ip:port` the app dials instead of resolving the host (Cloudflare edges; `hstun-ctl scan-edges` finds good ones) |
| tls | `system` (certificate checked against the CA store) or `spki` (pinned key of this exit's own certificate; direct exits only) |
| carriers | comma list of `ws`, `http`, `chunk`. `chunk` is the http carrier in chunk mode (many short requests): use it where something cuts long connections, such as a CDN |
| label | short text for the line's name, up to 24 characters |

A line is named `<exit> · <carrier> <label>`, for example `Helsinki · ws direct` or `Jery · chunk CF`. The exit part is `--label TEXT` of
`user lines`, else the instance `--name`, else the host name. There is no separate SNI field: the app uses the host of the address as
SNI, as the pair code has no other place for one.

## Defaults (nothing configured)

- **nginx and direct exits**: one path `direct` = `DOMAIN:PORT` (or `PUBLIC_ADDR:PORT` with `tls spki` for a self-signed certificate),
  carriers = what `server.toml` enables (`ws`, `http`). Chunk is **not** offered by default on a direct path.
- **cloudflared exits**: one path `cf` = the Cloudflare hostname `DOMAIN:443`, `tls system`, carriers `chunk`.

`hstun-ctl path list` shows them (and says they are derived). The first `path add` saves the defaults together with the new path, so
nothing disappears; `path reset` goes back to the defaults. The server must enable what a path names: `ws` needs `ws` in `carriers`,
`http` and `chunk` need `http` (the installer enables both).

## Commands

```
hstun-ctl [--name N] path list
hstun-ctl [--name N] path add ID HOST:PORT [--carriers ws,http,chunk] [--connect IP:PORT,...] [--tls system|spki] [--label TEXT] [--ech cloudflare]
hstun-ctl [--name N] path set ID --ech cloudflare|BASE64|off     # change the ECH setting of a saved path
hstun-ctl [--name N] path remove ID          # the last path cannot be removed
hstun-ctl [--name N] path reset
hstun-ctl [--name N] user lines NAME [--path ID[,ID]] [--carrier ws|http|chunk] [--label TEXT] [--json]
hstun-ctl [--name N] user add NAME [--expires 30d] [--mbit N] --lines
```

`path add` defaults to `--carriers chunk`, validates every field, keeps a timestamped copy of `install.conf` and needs no restart (the
exit's server does not know about paths; they only decide which lines are printed). `user lines` accepts a user name or id, refuses a
revoked or expired user, and never creates a key: it derives the key `user add` printed from `user-master` and the user's id, expiry and
speed limit in `users.tsv` (`hstun userkey -id`; needs an hstun binary of this release or newer). `--connect` on `user add` is for the
single-code form; with `--lines` put the edges on the path instead.

**The output is private**: each line holds the user's key. Stdout carries only the lines (or the JSON), a warning goes to stderr. `--json`
prints `{"private":true,"user":"NAME","exit":"...","lines":[{"name","path","carrier","server","connect","tls","line"}]}`.
Check a line without exposing its secret: `hstun pair-info 'hstun://...'` (server, carrier, paths, tls, connect, name, user id, expiry,
whether a secret and hello key are present).

## Example 1: a direct exit (Helsinki, nginx with its own domain)

```
hstun-ctl --name helsinki path list
# ID      ADDRESS                 TLS     CARRIERS   EDGES  LABEL
# direct  hel.example.org:443     system  ws,http    -      direct
hstun-ctl --name helsinki user add ali --expires 90d --lines --label Helsinki
# hstun://...#Helsinki%20%C2%B7%20ws%20direct
# hstun://...#Helsinki%20%C2%B7%20http%20direct
```

To offer chunk on the direct path as well (a network that cuts long connections even on a normal domain), add a second path to the same
address: `hstun-ctl path add direct-chunk hel.example.org:443 --carriers chunk --label "direct"` (a new id; the line is named
`Helsinki · chunk direct`).

## Example 2: a Cloudflare-fronted exit (Jery)

On the exit, a hostname proxied by Cloudflare points at the exit's nginx or cloudflared. Add it as a path with clean edge addresses:

```
hstun-ctl --name jery path add cf img.example.org:443 --carriers chunk --connect 104.16.0.1:443,104.21.43.22:443 --label CF
hstun-ctl --name jery user lines ali --label Jery
# Jery · ws direct, Jery · http direct, Jery · chunk CF   (three lines, one key)
```

**Hiding the hostname with ECH.** A path through Cloudflare can carry `--ech cloudflare` (or `path set ID --ech cloudflare`): its lines then
carry `ech=cloudflare`, and a client (hstun 0.12.4 or later, PTunnel after the next app release) uses Encrypted Client Hello with Cloudflare's
built-in key, so the network sees `cloudflare-ech.com` instead of your hostname. Apps that do not know the field ignore it and connect as before.
`--ech BASE64` carries a key of its own; `off` removes the setting. Only for paths through Cloudflare: a direct server refuses the hello, and
a client that is asked for ECH never connects without it. `path list` shows an ECH column. Background: `docs/advanced-cloudflare.md#encrypted-client-hello-ech`.

A cloudflared exit already has `cf` (chunk only); `path add` can enable `ws` or `http` on it too if the tunnel passes them
(`path remove cf` then `path add cf HOST:443 --carriers ws,http,chunk ...`).

## Handing the lines to hsub

hsub keeps the user's hstun lines and serves them with the user's other links. On the hsub host:

```
hsub-ctl user set-hstun ali --file lines.txt            # replace the user's hstun lines
hsub-ctl user set-hstun ali --add-file lines.json       # add (a code the user already has is skipped)
ssh exit 'hstun-ctl --name jery user lines ali --label Jery' | hsub-ctl user set-hstun ali --add-file -
```

Both accept the plain lines and the `--json` form. PTunnel (User-Agent `PTunnel/...`, or `?client=ptunnel`) then gets the hstun lines only,
because it refuses subscriptions with other links; other apps keep the merged subscription. Use `--file` for the first exit and
`--add-file` for the others, so the user ends up with the lines of every exit in one subscription.

Not verified here: how the app decides which lines are one "server". The lines of one user and exit carry the same user id, key and hello
key and differ only in server, carrier and name; check the grouping in the app (see docs/subscriptions.md) before relying on it.
