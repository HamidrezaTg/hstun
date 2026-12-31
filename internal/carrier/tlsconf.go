// Package carrier holds what is shared by the WebSocket and HTTP carriers:
// the client TLS configuration and the dial options.
package carrier

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"syscall"
	"time"
)

// NetDialer is the dialer every carrier uses: timeout and keepalive as given,
// plus the Control hook and Resolver when the client set them.
func (o Options) NetDialer(timeout, keepAlive time.Duration) net.Dialer {
	return net.Dialer{Timeout: timeout, KeepAlive: keepAlive, Control: o.Control, Resolver: o.Resolver}
}

// Options describe how a client reaches the server.
type Options struct {
	Server string // host:port used in URLs and the Host header
	// Edges, when set, are the ip:port addresses dialed instead of Server (`connect`).
	Edges    *Edges
	SNI      string // TLS server name; defaults to the host of Server
	WSPath   string
	HTTPPath string
	TLS      *tls.Config
	// Fingerprint is the ClientHello profile (see fingerprint.go); empty means DefaultFingerprint.
	Fingerprint string
	// Fragment splits the ClientHello (see fragment.go); empty means off.
	Fragment string
	// NoCookies makes the http carrier send its metadata in the old X-Hs-* headers
	// (a hello without the cookie marker). For tests of old-server behaviour.
	NoCookies bool
	// Tuning adapts the chunk sizes (chunk mode); nil keeps them fixed.
	Tuning *ChunkTuning
	// UserAgent is sent on every request; empty means the one that matches Fingerprint (see UA).
	UserAgent string

	// Chunk selects the short-connection mode of the http carrier: every
	// request uses its own TCP/TLS connection and carries at most ChunkUp
	// bytes upstream and ChunkDown bytes downstream, with ChunkPar uploads and
	// downloads in flight. It exists for paths that cut any connection after a
	// few tens of kilobytes (Iran to Cloudflare customer hostnames, measured
	// 2026-11-13). Zero values mean the package defaults.
	Chunk     bool
	ChunkUp   int
	ChunkDown int
	ChunkPar  int
	// ChunkNoReuse turns chunk_reuse off: every chunk request then gets its own
	// connection. With reuse (the default) a connection carries several requests
	// until its byte budget (Tuning.Budget, counted on the wire in each direction)
	// or its age runs out.
	ChunkNoReuse bool
	// ChunkWarm is how many connections the chunk_reuse pool keeps dialed ahead
	// while traffic moves (chunk_warm; 0 = the default, -1 = none).
	ChunkWarm int
	// ChunkConnRequests and ChunkConnAge are the per-connection random ranges of
	// the chunk_reuse pool (requests a connection carries, its lifetime); a zero
	// range means the default (8-32 requests, 15-20 s).
	ChunkConnRequests IntRange
	ChunkConnAge      DurRange
	// NewConns caps new TCP/TLS connections per second client-wide (chunk_new_conns_per_sec);
	// nil = no cap. ChunkReuseGap is the longest random idle gap before a kept
	// connection carries its next request (0 = the default 30 ms, negative = none).
	NewConns      *ConnLimiter
	ChunkReuseGap time.Duration

	// HTTP2 is the http2 client setting for the http and chunk carriers: "auto"
	// (or empty) offers h2 with Chrome's fetch hello and speaks HTTP/2 when the
	// server chooses it, "off" keeps the WebSocket-type hello and HTTP/1.1. Only the
	// Chrome profiles use HTTP/2 (see FetchHello).
	HTTP2 string

	// Control, when set, runs on every socket the carriers open before it
	// connects. A device client uses it to keep the tunnel's own sockets out of
	// its VPN (Android VpnService.protect).
	Control func(network, address string, c syscall.RawConn) error
	// Resolver, when set, looks up the server name instead of the system
	// resolver (a device whose system DNS goes through the tunnel itself).
	Resolver *net.Resolver

	// Hello says what the handshake's hello contains (see HelloOptions).
	Hello HelloOptions

	// ECH, when set, makes every TLS handshake use Encrypted Client Hello with these keys
	// (tls_ech; see ech.go). nil = no ECH.
	ECH *ECHKeys

	// SetupHold is how long the first writes of a new connection (below TLS) may wait
	// for the ones behind them so that they leave in one packet (setup_hold; 0 = off,
	// netx.SetupCoalesce). Ignored with tls_fragment, which splits the first writes on purpose.
	SetupHold time.Duration
}

// HelloOptions steers the client's handshake from outside the carriers.
type HelloOptions struct {
	// Version is 0 or 3 for a v3 hello, 2 for a legacy v2 hello.
	Version int
	// Key is the per-master hello key of a per-user client (nil: none).
	Key []byte
	// Now is the clock of the hello's timestamp (nil: time.Now).
	Now func() time.Time
	// OnDate hears the Date header of the exit's (or its front's) answer to the hello
	// request or the websocket upgrade, with the local time it arrived at: the client
	// measures a wrong device clock with it.
	OnDate func(server, local time.Time)
}

// ObserveDate passes a response's Date header to OnDate, if both exist.
func (h HelloOptions) ObserveDate(hdr http.Header) {
	if h.OnDate == nil {
		return
	}
	if d, err := http.ParseTime(hdr.Get("Date")); err == nil {
		h.OnDate(d, time.Now())
	}
}

// UseHTTP2 reports whether the http and chunk carriers offer h2.
func (o Options) UseHTTP2() bool { return o.HTTP2 != "off" && FetchHello(o.Fingerprint) }

// ClientTLS builds the client TLS config. Verification is never disabled:
// "system" uses the OS roots, "ca_file" a private CA, "spki" pins the leaf
// public key (the pin check is then the verification).
func ClientTLS(serverName, verify, caFile, spkiHex string, mlkem bool) (*tls.Config, error) {
	cfg := &tls.Config{
		ServerName: serverName,
		MinVersion: tls.VersionTLS12,
		NextProtos: []string{"http/1.1"},
		// Resume sessions like any HTTPS client does: later connections carry a
		// session ticket instead of a full handshake. A resumed session was
		// already verified (or pinned) on its first full handshake.
		ClientSessionCache: tls.NewLRUClientSessionCache(64),
	}
	if !mlkem {
		// Drop the X25519MLKEM768 hybrid: its large ClientHello broke the
		// websocket upgrade on one real path.
		cfg.CurvePreferences = []tls.CurveID{tls.X25519, tls.CurveP256}
	}
	switch verify {
	case "system", "":
	case "ca_file":
		pem, err := os.ReadFile(caFile)
		if err != nil {
			return nil, err
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("%s: no certificates found", caFile)
		}
		cfg.RootCAs = pool
	case "spki":
		pin, err := hex.DecodeString(strings.ToLower(spkiHex))
		if err != nil || len(pin) != sha256.Size {
			return nil, errors.New("spki_sha256 must be 64 hex characters")
		}
		cfg.InsecureSkipVerify = true // replaced by the pin check below
		cfg.VerifyPeerCertificate = func(raw [][]byte, _ [][]*x509.Certificate) error {
			if len(raw) == 0 {
				return errors.New("no server certificate")
			}
			leaf, err := x509.ParseCertificate(raw[0])
			if err != nil {
				return err
			}
			sum := sha256.Sum256(leaf.RawSubjectPublicKeyInfo)
			if !equal(sum[:], pin) {
				return errors.New("server key does not match spki_sha256 pin")
			}
			return nil
		}
	default:
		return nil, fmt.Errorf("unknown tls_verify %q", verify)
	}
	return cfg, nil
}

func equal(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	var v byte
	for i := range a {
		v |= a[i] ^ b[i]
	}
	return v == 0
}

// DefaultUserAgent is what requests carry when `user_agent` is not set. It is
// only a header: the TLS handshake is still Go's own (see README, "Looking like
// ordinary HTTPS"). Chrome has frozen the rest of the string, so only the major
// version changes; bump it at every release to the current stable Chrome major
// (`google-chrome-stable --version`), because a months-old version is a tell.
// Last bumped 2026-11-29 (Chrome 158); keep it equal to ChromeMajor (a test checks).
const DefaultUserAgent = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/158.0.0.0 Safari/537.36"

type uaTransport struct {
	rt http.RoundTripper
	o  Options
}

func (t uaTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("User-Agent", t.o.UA())
	t.o.browserHeaders(r)
	return t.rt.RoundTrip(r)
}

// WithBrowserHeaders gives every request of rt the User-Agent and the other
// headers a browser of the configured fingerprint profile sends with a script's
// requests, so a CDN or proxy that can read them sees an ordinary client. No
// Accept-Encoding is added: the carriers carry binary bodies that must not be
// re-encoded on the way.
func WithBrowserHeaders(rt http.RoundTripper, o Options) http.RoundTripper {
	return uaTransport{rt: rt, o: o}
}

func (o Options) browserHeaders(r *http.Request) {
	fp := o.Fingerprint
	if fp == "" {
		fp = DefaultFingerprint
	}
	h := r.Header
	set := func(k, v string) {
		if h.Get(k) == "" {
			h.Set(k, v)
		}
	}
	if fp == FingerprintGo {
		return // the old behaviour: only the User-Agent
	}
	ws := strings.EqualFold(h.Get("Upgrade"), "websocket")
	set("Accept", "*/*")
	if fp == FingerprintFirefox {
		set("Accept-Language", "en-US,en;q=0.5")
	} else {
		set("Accept-Language", "en-US,en;q=0.9")
	}
	if fp == FingerprintAndroid {
		return
	}
	if !ws {
		// Not on the WebSocket upgrade: a server that checks Origin against the Host it was
		// given (coder/websocket does) rejects a browser-style Origin with a port when a
		// reverse proxy hands it the Host without the port, which is what nginx does.
		set("Origin", "https://"+r.URL.Host)
	}
	if ws {
		set("Sec-Fetch-Dest", "websocket")
		set("Sec-Fetch-Mode", "websocket")
	} else {
		set("Sec-Fetch-Dest", "empty")
		set("Sec-Fetch-Mode", "cors")
	}
	set("Sec-Fetch-Site", "same-origin")
	if m, ok := chromeMajors[fp]; ok {
		set("Sec-Ch-Ua", secCHUA(m))
		set("Sec-Ch-Ua-Mobile", "?0")
		set("Sec-Ch-Ua-Platform", `"Linux"`)
	}
}
