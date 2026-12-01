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
`hy2`, `tuic` links (kind `xray`; PTunnel runs vless, vmess, trojan and ss on the embedded Xray core, see below; hysteria2 and tuic are kept
greyed out). Anything else is skipped and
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
profiles, Xray entries become profiles of kind `xray` (run by the embedded Xray core when it can, else greyed out), and the list is
refreshed at start and by interval, through the tunnel when it is up.

## VLESS, VMess, Trojan, Shadowsocks entries

An `xray` entry's `Raw` is a share link or one 3x-ui JSON config object. The device core converts it with `internal/xlink`
(`xlink.ToOutbound`: link or JSON entry to the JSON of one Xray outbound tagged `proxy`; the apps ask `mobile.ParseLink` /
`ptn_parse_link` which says what a link is and whether it can run) and runs it with `internal/xrun`.

- **Links** are read the way 3x-ui writes them. vless and trojan: `security` none, tls (`sni`, `fp`, `alpn`, `ech`, `pcs`, `vcn`) or
  reality (`pbk`, `sid`, `spx`, `fp`, `sni`, `pqv`), `flow`, `encryption` (also the post-quantum form), `type` tcp (`headerType=http` with `host`
  and `path`), ws, grpc (`serviceName`, `authority`, `mode`), httpupgrade, xhttp or splithttp (`path`, `host`, `mode`, `extra` as JSON), kcp
  (without a header or seed), and `fm` (finalmask JSON). vmess: the base64 JSON of v2rayN and 3x-ui (`add port id scy net type host path tls
  sni alpn fp ps`). ss: SIP002 (`base64(method:password)@host:port`, also the percent-encoded form of the 2022 ciphers) and the old
  all-base64 form. A trojan link without `security` is TLS.
- **Not supported** (the profile stays greyed out): hysteria2, tuic, wireguard, ss plugins, kcp headers and seeds (Xray 26 moved them to
  finalmask), `h2` and quic transports, a reality link without `pbk`. `allowInsecure` / `insecure` in a link is ignored on purpose: the
  certificate is always checked (Xray 26 removed the option; use `pcs` to pin a self-signed certificate).
- **JSON entries**: the first proxy outbound is taken (tag `proxy`, else the first that is not freedom, blackhole, dns or loopback); the
  panel's other outbounds, its routing and `dialerProxy` / `sockopt` settings are not used.
- **Routing** (`internal/xrun`): private addresses always go direct; with "Iran sites direct" (settings, default on) so do the Iranian
  address ranges (`internal/xrun/iran-cidrs.txt`) and names under `.ir`. Everything else goes through the server. Names that go through the
  server are resolved there, not on the device. In the VPN mode the destinations are IPs (the device's DNS queries go through the server
  first), so the ranges decide; in the proxy mode both rules apply.
- **Ping and speed** (server list): ping starts a core of its own and times three HTTPS requests to `https://www.gstatic.com/generate_204`
  through the server (the median; `ping_url` in the profile overrides the page). The speed test downloads from
  `https://speed.cloudflare.com/__down?bytes=N` and uploads to `/__up` through the server, 6 s each; these are Cloudflare's public speed
  endpoints, there is no server of ours behind them. hstun profiles keep their own probe streams. Both tests count in "connect to the
  fastest" like an hstun profile's.
- **Limits**: the path test (probe) and the edge scan are hstun-only; a link cannot be edited beyond the profile's name, mode, UDP and QUIC
  options and DNS (change the server side and refresh the subscription instead).

## Pools

A subscription can also be used as a pool: with Settings > Pool mode on, "Connect pool" next to a subscription on the Servers screen keeps
several of its servers (hstun and VLESS, VMess, Trojan, Shadowsocks mixed) connected at once and spreads connections over them. Servers
can also be grouped by the exit address they leave from ("Find exit IPs"), so a pool can be limited to one address. See "Pool mode" in
`android/README.md` and `mobile/README.md`.
