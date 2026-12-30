# The node agent

`hstun node-agent` runs on every host that has hstun exits. It finds the exits (the **inbounds**), and gives the panel a small, fixed set of
operations over HTTPS. Every change is made by calling `hstun-ctl`, so hstun's own safe edits, backups and rollbacks apply. The agent never
returns a user's key except in `lines` (see below), and never an exit's own secret.

## Install on a node

As root on the host that runs the hstun exits:

```bash
bash <(curl -Ls https://raw.githubusercontent.com/HamidrezaTg/hstun/main/install.sh) node-agent install \
  --listen 100.64.0.9:18490 --allow 100.64.0.0/10
```

- `--listen HOST:PORT`: where the panel connects. Use an address that only the panel can reach (a Tailscale or private address), not a public one.
  The agent opens no firewall port itself.
- `--advertise HOST:PORT`: the address written into the join string, when it differs from `--listen` (for example behind NAT).
- `--allow IP|CIDR` (repeatable): only accept requests from these addresses. Without it any address that can reach the port may try the token.

It prints a **join string** (`hsub-node:...`) that holds the token and the certificate pin. It is private: give it only to the panel.
`hstun-ctl node-agent join` prints it again; `hstun-ctl node-agent rotate-token` makes a new token (the panel needs the new join string).

Other commands: `hstun-ctl node-agent status | logs [-f] | update | uninstall [--purge]`. `hstun node-agent inbounds` prints what the agent finds, as JSON,
without serving anything (a good first check).

## What it finds

An inbound is an hstun **exit** instance: `/etc/hstun` is `default`, `/etc/hstun-NAME` is `NAME` (the `--name` of `hstun-ctl`). Entry (client)
instances are skipped. For each inbound: mode, listen address, carriers, UDP level, hstun version, service units and whether they are
active, public paths, number of active users, connected sessions, and whether per-user keys and byte counting are on.

## Security

- HTTPS only (TLS 1.3) with a self-signed certificate made at install. The panel pins the certificate's public key (`spki` in the join string).
- A bearer token (64 hex characters, `/etc/hstun-node-agent/token`, mode 0600), compared in constant time.
- Every request without the right token, from a source that is not allowed, or from an address with 10 failures in the last minute gets the same
  plain `404`, after a short random delay. Nothing identifies the service.
- Fixed operations only; every argument is checked (names, ids, expiry, sizes, addresses) before it reaches `hstun-ctl`. Bodies are limited to
  64 KiB and unknown JSON fields are refused. Changes are done one at a time.
- Runs as root, because `hstun-ctl` edits `/etc/hstun*` and restarts units. Treat the token like a root password for the hstun exits of that host.
- Keys: `POST .../users` runs `hstun-ctl user add`, whose output holds the user's pair code; the agent drops it. The only call that returns
  key material is `GET .../users/NAME/lines` (the share lines).

## HTTP API (version 1)

Send `Authorization: Bearer TOKEN`. Answers are JSON. Errors are `{"error": "..."}`; `400` is a rejected argument, `404` an unknown inbound or
user, `502` a failed `hstun-ctl` call.

| call | does |
|---|---|
| `GET /v1/info` | agent version, host name, clock, uptime |
| `GET /v1/inbounds` | every inbound found (cached for 10 s) |
| `GET /v1/inbounds/{id}/users` | the inbound's per-user keys: id, name, created, expires, mbit, state, bytes of the current quota period, quota, reset, online sessions |
| `POST /v1/inbounds/{id}/users` | `{"name","expires","mbit","quota","reset"}`: `hstun-ctl user add`; an active user of that name only gets its limits updated |
| `PATCH /v1/inbounds/{id}/users/{name}` | `{"quota","reset","expires","reset_usage"}`: `user set` and `user reset-usage` |
| `DELETE /v1/inbounds/{id}/users/{name}` | `user revoke` |
| `GET /v1/inbounds/{id}/users/{name}/lines?path=a,b&label=X` | the user's `hstun://` lines (private) |
| `GET /v1/inbounds/{id}/paths` | public paths |
| `POST /v1/inbounds/{id}/paths` | `{"id","address","carriers","edges","tls","label"}`: `path add` |
| `DELETE /v1/inbounds/{id}/paths/{pid}` / `POST .../paths/reset` | `path remove` / `path reset` |
| `GET /v1/inbounds/{id}/sessions` | clients connected now (from the exit's own `/stats`) |

`expires` is `30d`, `12h`, a date `YYYY-MM-DD` or `never`. `quota` is bytes (0 = none). `reset` is `none`, `daily`, `weekly` or `monthly`.
