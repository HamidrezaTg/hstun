# The web panel

A login page and a small JSON API, served by `hstun panel serve` on its own listener. It is off until you enable it. Everything the CLI does for
nodes, inbounds and users is there too, plus a dashboard, QR codes, the settings of the subscription, an activity log and backups.

## Turn it on

```bash
hstun-ctl panel web enable --listen 100.64.0.2:18481        # an address only you can reach, for example the Tailscale address
hstun-ctl panel web set-password --random                    # prints the admin password once; or without --random to type one
hstun-ctl panel web show                                     # the address to open
```

Where it listens is your decision, as with 3x-ui:

| setup | how |
|---|---|
| Only on this host (default) | leave `listen = "127.0.0.1:18481"` and use an ssh tunnel |
| Over a private network (Tailscale, WireGuard) | `--listen <the private address>:18481`; the traffic is already encrypted |
| Directly on the internet | give it TLS: `--tls-cert FILE --tls-key FILE`; use a long random `base_path` and a long password |
| Behind nginx, Caddy or cloudflared | keep `listen` on loopback, set `trust_proxy = true` (or `"cloudflared"`) in `[panel]`, proxy `/<panel base_path>/` |

The panel warns in its log when the panel listens on a non-loopback address without TLS and without a trusted proxy.

The panel is a separate listener from the subscriptions, so the two can be published differently (subscriptions public, the panel private).

## Config (`[panel]` in panel.toml)

| key | meaning |
|---|---|
| `enabled` | `false` by default |
| `listen` | `host:port`, default `127.0.0.1:18481` |
| `base_path` | a secret path prefix (6-64 characters); every other URL gets the same plain 404. The installer makes a random one. It must differ from the subscription `base_path` |
| `auth_file` | the admin account: user name and a salted PBKDF2-HMAC-SHA256 hash (600000 rounds), mode 0600 |
| `tls_cert`, `tls_key` | serve HTTPS directly |
| `session_hours` | idle time before a login ends, default 12 |
| `trust_proxy` | read the client address from a loopback proxy |

Settings that you change in the panel (public address, default title and interval, announcement, mirrors) are saved in `settings_file`
(`/etc/hstun-panel/settings.json`), not in `panel.toml`, so your comments there stay. A value in `settings.json` wins over `panel.toml`.

## What it shows

- **Dashboard:** nodes up, users, who is online, keys on the exits, used data, and alerts: a node or an inbound down, a user over the quota or
  above 90 %, a user expiring within 7 days, an attachment in error, revocations waiting for a node.
- **Users:** add, edit, delete; one total quota with a bar; expiry, reset period, speed limit; tick the inbounds a user gets (with optional paths);
  the subscription link and its QR code; zero the used data; new link.
- **Nodes:** add with a join string, enable, disable, a new join string, remove.
- **Inbounds:** per node what the agent found (mode, listen address, carriers, UDP, hstun version, health, keys, sessions), the public paths
  (add, remove) and the clients connected now.
- **Settings:** the subscription settings, the admin password, a download of the users file (it holds every link and node token) and a restore.
- **Logs:** the activity log (who did what, never a secret) and the problems found in the phones' diagnostics reports.

English and Persian (right to left), light and dark. The page is plain HTML and JavaScript inside the binary: no build tools, no external files.

## Security

- Login: five attempts a minute per address, a delay after a wrong password, the same answer for a wrong user name and a wrong password.
- Sessions: a random cookie (`HttpOnly`, `SameSite=Strict`, `Secure` over HTTPS) that ends after `session_hours` without use. Every change needs
  the CSRF token that only the logged-in page has. Changing the password ends every other session.
- The page forbids inline scripts and styles (a strict content security policy), cannot be framed, and shows text from the server as text only.
- Everything outside `/<base_path>/` and every API call without a session answers like a missing page.
- The panel holds the agent tokens of your nodes (in the users file, mode 0600). Whoever controls the panel controls the hstun users of every node:
  keep it on a private network where you can.
- The activity log is `data_dir/audit.log` (cut at 2 MB). It never holds passwords, tokens, links or join strings.
