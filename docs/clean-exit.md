# A clean exit on port 443

A clean exit is an hstun exit whose public address looks like a small website and nothing else: one domain with a CA
certificate, nginx on 443 (and 80), a real-looking site, and no other public services. It is the best case for staying
unclassified. This page explains why and gives the steps for a fresh VPS.

## Why

A censor rarely needs to read the tunnel. It classifies **addresses**:

- An IP that answers on 443 *and* on a handful of other ports with proxy-like behaviour (Xray/3x-ui inbounds, a panel,
  SOCKS, odd TLS ports) is easy to tag. Once a scanner has seen one proxy on an address, everything else on it is suspect,
  including a perfect hstun front.
- A scanner that connects by IP (no SNI, or a wrong name) sees whatever the server's *default* TLS server is. If that is
  your real certificate, the name of your exit is now in its database; if it is a distinctive error, that is a signature.
- A site that is one page saying "Welcome", identical on every host, is itself a fingerprint.

A fresh IP that only ever served a website on 443, under its own name, with a certificate from a CA, gives a classifier
nothing to work with. The tunnel's own traffic still has its shape (see [security.md](security.md)), but the address does
not give it away.

## What `--clean` sets up

`hstun-ctl exit --mode nginx --port 443 --domain D --clean` (with `--acme` or `--cert/--key`) writes an nginx front that:

- serves `D` on 443 with HTTP/2 on the public side, `server_tokens off`, HSTS (`max-age=31536000`, no `includeSubDomains`), and the
  two secret tunnel paths proxied to hstun on loopback (as in plain nginx mode);
- has a **default server** on 443 for every other name and for clients that send no SNI: the same decoy site with a self-made
  certificate (`CN=localhost`, in `/etc/hstun[-NAME]/default-cert.pem`), so the real name is never shown to a scanner that
  does not already know it;
- turns TLS **session tickets on** (as most web servers have them);
- listens on **port 80**: `D` is redirected to `https://D/`, any other name sees the decoy over plain HTTP;
- serves the decoy with the site's own `404.html` for every missing path and every refused tunnel request, `charset utf-8`
  and gzip for text types (the Go server's built-in decoy behaves the same way);
- with `--acme`, adds certbot pre/post renewal hooks that stop and start this nginx, because certbot `--standalone` needs port 80.

The decoy itself is generated per host (`hstun decoy`, see [install.md](install.md#the-decoy-site)): 8-12 pages with dated
articles, a stylesheet, SVG images, `favicon.ico`, `robots.txt` and `sitemap.xml`; names, text, colours and layout differ
from host to host.

`hstun-ctl doctor` on a clean exit (or `doctor --clean` on any exit) adds a "clean exit" section that warns when:

- the public port is not 443;
- the host has **other public listeners** (it reads `ss -ltn` and lists them; loopback, private, Tailscale/CGNAT addresses,
  ssh on 22 and this exit's own ports are left out);
- the certificate does not verify against the system CAs (self-signed, or the chain is incomplete);
- the domain does not resolve to an address of this host (a CDN in front defeats the point);
- the nginx configuration is not the clean one.

## Step by step on a fresh VPS

1. **Get a new VPS** (ideally a provider and IP range not already used for proxies). Do not install anything else that
   listens publicly: no panel, no Xray inbound on a public port, no second web server. Keep ssh on 22 (normal for a
   server) or bind it to a private network.
2. **Point a domain at it.** An A record (and AAAA only if you will use `--ipv6`) for a name that fits the site, not a
   random string. No Cloudflare proxy (grey cloud): a clean exit is reached directly.
3. **Open 80 and 443** in the provider's firewall (the installer adds the ufw rules itself).
4. **Install the exit** with the tunnel target on loopback (for example a VLESS inbound bound to `127.0.0.1:19990`):

   ```bash
   bash <(curl -Ls https://raw.githubusercontent.com/HamidrezaTg/hstun/main/install.sh) exit --yes \
     --mode nginx --port 443 --domain www.example.org --acme --email you@example.org --clean \
     --forward-target 127.0.0.1:19990
   ```

   Pick the decoy's kind if you like: `--decoy-kind blog|docs|portfolio|smallbiz` (default: picked from the host).
5. **Check it:**

   ```bash
   hstun-ctl doctor
   ss -ltn                                     # only 22, 80, 443 and loopback should be public
   curl -sI https://www.example.org/           # 200, HSTS, no Server version
   curl -skI --resolve x.invalid:443:SERVER_IP https://x.invalid/   # the decoy, with the self-made certificate
   ```

6. **Pair the entry** with the command the installer printed (`hstun-ctl show-join` prints it again).

Over time: the generated site's dates follow a schedule fixed by its seed, so `hstun-ctl decoy regenerate` run every month or
two keeps the old articles word for word and adds the newer ones, as a maintained site would (for example from root's crontab:
`17 4 3 * * /usr/local/bin/hstun-ctl decoy regenerate >/dev/null`). `--seed TEXT` gives a different site; the old one is
always kept as `.prev`.

## Not covered

- The TCP/IP fingerprint of the VPS kernel, and the provider's IP range reputation.
- Traffic volume and timing: a tunnel carrying video for hours looks different from a reader of a small blog. Use the
  exit for what you need, and spread heavy use over several exits.
- An existing host with other public services cannot become clean by adding `--clean`; doctor will list what is in the way.
