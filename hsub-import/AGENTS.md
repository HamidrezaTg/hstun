# hsub: agent notes

Go module `hsub`: the control panel for hstun exits (nodes, inbounds, users, quotas) and the subscription server that serves each user's hstun lines.

- Toolchain: Go >= 1.26.11 via mise (`export PATH="$(mise where go@1.26)/bin:$PATH" GOTOOLCHAIN=local`).
- Test: `scripts/test.sh` (`go vet`, gofmt check, `go test -race ./...`). Run it before committing.
- Dependencies are vendored (`go mod vendor` after changing go.mod). Keep them minimal: only BurntSushi/toml today.
- No secrets in git: `.gitignore` blocks `*.toml` (except `*.example.toml`), `users.json`, `*.cred`, keys. Tests use only
  made-up tokens and hosts (example.org, 127.0.0.1 httptest servers).
- Layout: `cmd/hsub` (CLI), `internal/config`, `internal/users` (users file), `internal/hline` (hstun share lines),
  `internal/subs` (render + title headers), `internal/panel` (agent client and the reconciler: keys, limits, usage, lines), `internal/web` (the web panel: auth, sessions, JSON API, the embedded page in `assets/`), `internal/qr` (QR encoder), `internal/server` (HTTP, decoy, rate limit,
  reload, report + asn endpoints), `internal/reports` (schema, day-file store, summaries), `internal/asn` (iptoasn table), `internal/agent` (the node agent: discovery of hstun exits, `hstun-ctl` driver, HTTPS API, join string), `install.sh` (installed as `hsub-ctl`), `deploy/` (nginx, cloudflared examples).
- Rules that stay: every route except `/<base_path>/<token>` is the decoy 404; tokens are compared in constant time;
  never log tokens, agent tokens, pair codes or share lines (log user and node names); every network read has a deadline and a size cap.
- Reports (docs/reports.md): never log report bodies, tokens or client IPs; `/asn` must not log or store the address.
- Installer: keep `INSTALLER_VERSION` equal to `var version` in `cmd/hsub/main.go`; after editing run
  `mise x shellcheck@0.11.0 -- shellcheck install.sh scripts/*.sh`.
- License AGPL-3.0-or-later. Author name in public files is "Hamidreza".
