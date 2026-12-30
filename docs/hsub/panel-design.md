# The panel for hstun exits: design (draft, 2026-12-30; written when it was still the separate hsub project)

hsub becomes a small control panel for **hstun** only, in the spirit of the 3x-ui panel: you see the exits (nodes) and the inbounds
they run, you create users, you attach inbounds to a user, and the user gets one subscription URL. Nothing about Xray, 3x-ui or other
subscription sources stays in hsub (version 0.3.0 removes it).

## Words

| word | meaning |
|---|---|
| node | a host that runs hstun exits (for example Jery, Helsinki). It runs one node agent. |
| inbound | one hstun exit instance on a node (`hstun-ctl --name cf`, `--name app`): its mode, carriers, listen address, its public paths and its users. Found by the agent, not typed in. |
| path | one public road to an inbound (`hstun-ctl path list`): address, carriers, edge IPs, tls. One path becomes one or more `hstun://` lines. |
| user | a panel user: name, secret subscription URL, expiry, total data quota, and the list of attached inbounds. |
| attachment | user + inbound (and optionally a subset of its paths). Creates the user's key on that exit. |

## Parts (one repository, one binary)

```
 browser ──▶ panel (hstun panel serve) ──https+token──▶ agent (hstun node-agent) on node A ──▶ hstun-ctl / hstun files
   │              │   └────────────────────────▶ agent on node B
   │              └─ subscription URL  /<base>/<token>   (what phones fetch)
   └─ panel page   /<panel base path>/               (login, Tailscale or public: the operator decides)
```

- `hstun node-agent` runs on every node as root (systemd unit), listens on an address the operator sets (default: loopback; on a Tailscale
  node, the Tailscale address), HTTPS with its own self-signed certificate. The panel pins the certificate (SPKI) and sends a bearer
  token. The agent exposes **fixed operations only** and validates every argument; it runs `hstun-ctl` for changes, so all of hstun's
  safe-edit, backup and rollback logic stays in one place.
- `hstun panel serve` is the panel and the subscription server (as today). It stores nodes, users and attachments in its data directory and
  runs a **reconcile loop** that makes the exits match what the panel says.
- No ssh keys are held by the panel. A node joins with a **join string** printed by the agent installer
  (`hstun-ctl node-agent install` prints `hsub-node://<host:port>#<token>.<spki>`); the operator pastes it into the panel or `hstun-ctl panel node add`.

## Agent operations (HTTP, JSON)

| call | does |
|---|---|
| `GET /v1/info` | agent version, host name, hstun version(s), clock |
| `GET /v1/inbounds` | every instance found (`/etc/hstun*/install.conf`): name, mode, role, listen, carriers, unit state, paths, user count, sessions now, udp level |
| `GET /v1/inbounds/{name}/users` | users of that instance: id, name, created, expires, mbit, quota, reset, state, usage (period and lifetime), last seen |
| `POST /v1/inbounds/{name}/users` | `user add NAME --expires --mbit --quota --reset` (idempotent: an existing name is updated) |
| `PATCH /v1/inbounds/{name}/users/{name}` | `user set` (expiry, quota, reset, mbit); revoke; reset usage |
| `GET /v1/inbounds/{name}/users/{name}/lines` | the user's `hstun://` lines, private, one per path and carrier |
| `POST/DELETE /v1/inbounds/{name}/paths` | `path add` / `path remove` / `path reset` |
| `GET /v1/sessions` | live sessions from each instance's admin `/stats` (who is online now) |

## Panel data model (the users file, `users.json`, 0600, atomic writes, flock)

- `nodes[]`: id, name, agent URL, token, spki pin, last seen, last error.
- `users[]`: name, token (URL secret), enabled, expire (Unix, 0 = never), total quota in bytes (0 = none), reset (`none`, `monthly`, a day of
  month), reset-at, title, note, attachments: `[{node, inbound, paths: [] (empty = all)}]`.
- A cache of discovered inbounds and per-user usage per attachment (refreshed every 30 s, kept on agent errors).

## Behaviour that matters

1. **Attach** creates the key on the exit (`user add` with the user's expiry) and stores the lines; **detach** revokes it. Attach only
   Jery for one user and only that inbound's lines appear in the subscription.
2. **One quota for the whole user.** The panel adds up the usage of all attachments. When the total passes the quota it disables the user
   (revokes the keys within seconds) and re-enables on reset; per-exit quotas stay available as an extra limit. This replaces today's
   "200 GB on each exit".
3. **Expiry and monthly renewal** are set on the exit keys; at the reset time the panel zeroes the counters (`reset-usage`) and re-enables.
4. **Subscription**: PTunnel and the hstun agent get `hstun://` lines only; headers `Subscription-Userinfo` (sum of usage, total, expiry),
   `Profile-Title`, `Profile-Update-Interval`, announcement and language as today. Lines come from the agents and are refreshed on change.
5. **Safety**: a node that is offline never removes users; the panel retries and shows the error. Deleting a user revokes keys on all
   attached exits first. Every change the panel makes is written to an audit log.
6. **Panel access** is configured like 3x-ui: listen address and port, a secret base path, an admin account (password stored as a hash,
   login rate limit, session cookie `HttpOnly` + `SameSite=Strict`, CSRF token), optional TLS certificate files. The public project sets
   no default exposure beyond loopback; the operator chooses Tailscale, a reverse proxy or a tunnel.

## Panel pages

- **Dashboard**: nodes up/down, hstun versions, users online, traffic today and in total, alerts (node down, quota near, key expiring).
- **Nodes**: add by join string, status, agent version, remove; update hint.
- **Inbounds**: grouped by node; mode, carriers, listen, status, paths (add/remove/label), users count, live sessions.
- **Users**: table (name, state, attached inbounds, used / total bar, expiry, online); add, edit, delete, enable/disable, reset traffic,
  attach/detach inbounds with checkboxes, QR and copy of the subscription URL, bulk add.
- **Settings**: panel (address, port, base path, TLS, admin password), subscription (public base URL, announcement per language, update
  interval), Telegram alerts, backup and restore of the users file.
- **Logs**: audit log and the PTunnel diagnostics reports already stored by hsub.
- Plain HTML and small JavaScript embedded in the binary (no build tools), English and Persian, light and dark.

## Removed in 0.3.0

`upstream`, `xui` and `hsub sync`, `--upstream`, `--json-upstream`, the 3x-ui subscription merge, `xui_sub_id`. Kept: announcement, diagnostics
reports and their Telegram alerts, ASN table, rate limit, decoy 404. Existing users (`hamid`, `momo`) are imported on first start: the
panel matches their name on every discovered inbound and attaches them.

## Status (2026-12-30)

Phase 1 (agent) and phase 2 (panel core) are built on branch `panel`: nodes, attachments, reconciler, one total quota, the new subscription, the CLI. The web panel (phase 3, panel.md) is built too. The 0.3.0 release (phase 4) and the migration of the real hosts are open.

## Order of work

1. **Agent** (`hstun node-agent`, `hstun-ctl node-agent` installer): discovery, users, paths, usage, sessions, with tests against a fake `hstun-ctl`.
2. **Panel core**: node registry, attachments, reconcile loop, total quota, expiry and renewal, new subscription builder, migration, `hsub-ctl`
   commands (`node add|list|remove`, `inbound list`, `user add|attach|detach|set|usage`), removal of the old integrations.
3. **Web panel**: login, the pages above, English and Persian.
4. **Release 0.3.0**: installer for panel and agent, signed release, docs (English, Persian), migration of the Jery and Helsinki setup, a
   phone test.

## Open points

- hstun has no JSON output for `user list` or `status`; the agent reads `users.tsv`, `usage.json`, `install.conf` and `server.toml`
  directly (read-only) and calls `hstun-ctl` for every change. If a field is missing a later hstun release can add `--json`.
- Agent TLS pin and token are shown once at install; rotating them is `hstun node-agent rotate`.
