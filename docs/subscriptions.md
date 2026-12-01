# Subscriptions

PTunnel can read a subscription: a URL that lists servers, like the ones v2rayNG, Hiddify and 3x-ui panels serve. The parser is
`internal/sub` (`sub.Parse`, `sub.Fetch`); the apps get it through `mobile.FetchSub` (Android) and `ptn_fetch_sub` (Windows).

## The hstun:// line

An hstun exit in a subscription is one line:

```
hstun://<pair code body>#<url-encoded name>
```

`<pair code body>` is everything after `hstun-pair:` in an existing pair code (base64 of the `key=value` lines, see
`internal/pair`); the name after `#` is optional and URL-encoded (spaces as `%20`). It carries the secret exactly like a pair code
does, so treat it as private. `pair.Parse` and the apps accept the line wherever they accept a pair code; `pair.Line(code, name)`
makes one. A panel that wants to list an exit writes one such line per user.

## What the parser reads

The body can be:

- base64 (standard or URL-safe, padded or not, with line breaks) of newline-separated lines,
- the lines themselves,
- a JSON array of Xray configs (the 3x-ui JSON subscription), or one JSON object.

Lines understood: `hstun://` (kind `hstun`), and `vless`, `vmess` (name from its base64 JSON `ps`), `trojan`, `ss`, `hysteria2` /
`hy2`, `tuic` links (kind `xray`: kept for a later version, PTunnel cannot connect to them yet). Anything else is skipped and
counted in `Skipped`, as are duplicates and entries past the cap. Caps: 1 MB body, 2000 entries. A body with no usable entry is an
error (`ErrNoEntries`), so a broken panel never wipes a profile list.

Each entry has a `Key` that identifies the server across refreshes (not the name, which users edit): for hstun
`hstun:<server>|<carrier>|<user token id or ->` (the secret is not part of it, so a rotated secret updates the profile), for links
`scheme://<uuid or password>@host:port`, for JSON the first proxy outbound's address, port and id or password.

Metadata comes from the HTTP headers, or from `#key: value` lines in the body when a header is missing: `Profile-Title` (also
`base64:...`), `Profile-Update-Interval` (hours), `Subscription-Userinfo` (`upload=; download=; total=; expire=`, expire in unix
seconds), `Support-Url`, `Profile-Web-Page-Url`.

`sub.Fetch` is a GET with `User-Agent: PTunnel/<version>` (3x-ui and others serve the base64 form to unknown agents), 15 s in all,
http and https only (also across redirects), status 200 only. Errors never contain the URL, which can hold a token.

## How PTunnel uses it

See "Subscriptions" in `android/README.md`: entries are matched by key and merged into the profile list, hstun entries become
profiles, Xray entries are stored greyed out, and the list is refreshed at start and by interval, through the tunnel when it is up.
