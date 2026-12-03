# Subscriptions

PTunnel can read a subscription: a URL that lists hstun servers (one line per path, see below). The parser is
`internal/sub` (`sub.Parse`, `sub.Fetch`); the apps get it through `mobile.FetchSub` (Android) and `ptn_fetch_sub` (Windows).
PTunnel is a client for hstun only: other kinds of servers (VLESS, VMess, Trojan, Shadowsocks, Hysteria, JSON Xray configs) are not
supported and a subscription that lists any is refused (see "Foreign entries").

## The hstun:// line

An hstun exit in a subscription is one line:

```
hstun://<pair code body>#<url-encoded name>
```

`<pair code body>` is everything after `hstun-pair:` in an existing pair code (base64 of the `key=value` lines, see
`internal/pair`); the name after `#` is optional and URL-encoded (spaces as `%20`). It carries the secret exactly like a pair code
does, so treat it as private. `pair.Parse` and the apps accept the line wherever they accept a pair code; `pair.Line(code, name)`
makes one. A bare pair code (`hstun-pair:...`) on a line is an entry too.

## Several paths to one server

One server and user can be listed more than once, each line a different **path**: another carrier (ws, http, chunk), another server
address (the exit directly or through a Cloudflare hostname) or other `connect` edge addresses. The apps group the lines by
`pair.Code.GroupID()` (a hash of the secret and the user token, so the same user at the same exit; the group id is in each entry as
`group` and in `ParsePair`'s answer) and show them as one server with N paths. The entry key
(`hstun:<server>|<carrier>|<user token id or ->`, plus `|<connect>` when the line has edge addresses) keeps paths with the same server
and carrier but different edges apart. The hsub server answers a request with `User-Agent: PTunnel/<version>` with hstun lines only.

## What the parser reads

The body can be:

- base64 (standard or URL-safe, padded or not, with line breaks) of newline-separated lines,
- the lines themselves.

Lines understood: `hstun://` share lines and `hstun-pair:` codes (kind `hstun`). Lines that are not URLs, web links (`http://`,
`https://`), malformed hstun lines, duplicates and entries past the cap are skipped and counted in `Skipped`. Caps: 1 MB body, 2000
entries. A body with no usable entry is an error (`ErrNoEntries`), so a broken panel never wipes a profile list.

## Foreign entries

Any other entry (`vless://`, `vmess://`, `trojan://`, `ss://`, `hysteria2://`, `tuic://`, any other `scheme://` line, a JSON Xray
config or a 3x-ui JSON subscription) makes `sub.Parse` return a `*sub.ForeignError` (`errors.Is(err, sub.ErrForeign)`; it carries the
count and the schemes). The `Result` returned with it still holds the hstun entries, but the apps refuse the whole subscription:
`mobile.FetchSub` answers `{"error": "...", "foreign": N}` with no entries, and the app shows "This subscription has links PTunnel
can't use. Ask for the PTunnel (hstun) link." A refresh of an existing subscription that suddenly has foreign links keeps the old
servers and shows that message as the subscription's last error.

Each entry has a `Key` that identifies the server across refreshes (not the name, which users edit; the secret is not part of it, so a
rotated secret updates the profile).

Metadata comes from the HTTP headers, or from `#key: value` lines in the body when a header is missing: `Profile-Title` (also
`base64:...`), `Profile-Update-Interval` (hours), `Subscription-Userinfo` (`upload=; download=; total=; expire=`, expire in unix
seconds), `Support-Url`, `Profile-Web-Page-Url`.

A response with the header `PTunnel-Mirrors: <url1>, <url2>` (`Result.Mirrors`) lists backup addresses of the same subscription: absolute
`https://` URLs with a host and no user info, comma separated (or several header lines), at most 5 of at most 2048 bytes, duplicates and
anything else dropped (a `#PTunnel-Mirrors:` line in the body works like the other metadata). They are secrets like the main URL. The agent
([agent.md](agent.md)) stores them with the cached subscription and tries them in order when the main URL does not answer; hsub sends the
header.

A response with the header `PTunnel-Report: 1` (`Result.Report`, `"report"` in `mobile.FetchSub`) tells the app the server takes diagnostics reports
at `<subscription URL>/report` and answers `/asn`: see [diagnostics.md](diagnostics.md).

`sub.Fetch` is a GET with `User-Agent: PTunnel/<version>` (the hsub server answers it with hstun lines only), 15 s in all,
http and https only (also across redirects), status 200 only. Errors never contain the URL, which can hold a token.

## How PTunnel uses it

See "Subscriptions" in `android/README.md`: entries are matched by key and merged into the profile list (profiles with the same
`group` are shown as one server with several paths), and the list is refreshed at start and by interval, through the tunnel when it is up.

## The agent (`hstun client` with `subscription = "..."`)

The Linux and Windows agent reads the same subscriptions: `subscription = "https://..."` in an entry's `[client]` section, fetched with
`User-Agent: hstun-agent/<version>` (through its own tunnel when it is up, else direct; the `PTunnel-Mirrors` addresses when the main URL fails), parsed with `internal/sub` (foreign links refuse
the whole subscription and the agent keeps the servers it has), grouped by `pair.Code.GroupID()` like the apps do. It runs one server
(the first, or `group = "..."`), picks the best path, fails over and reports like the app: see [agent.md](agent.md).

## Pools

The pool mode (several servers of a subscription connected at once, `mobile/README.md`) is in the core but hidden in this version of the
apps (`Features.POOL` in the shared code is off).
