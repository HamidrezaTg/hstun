// Package mobile is the hstun core for device apps (Android now, Windows
// later). It is built with gomobile bind, so its API uses only types gomobile
// can pass: strings, ints, bools, errors and small interfaces.
//
// A profile is JSON:
//
//	{"code": "hstun-pair:...",            // from the exit's hstun-ctl (required)
//	 "carrier": "", "fingerprint": "", "padding": "", "fragment": "",
//	 "connect": "", "sni": "", "conns": 0,  // empty or 0 = the code's / default value
//	 "dns": "1.1.1.1:53",                  // resolver for the apps, reached through the tunnel
//	 "bootstrap_dns": ["8.8.8.8:53"],      // resolvers used outside the tunnel to find the exit
//	 "proxy_listen": "127.0.0.1:0",        // optional local SOCKS5 for the proxy mode (port 0: a random one, see ProxyAddr)
//	 "proxy_user": "", "proxy_pass": "",   // when set, the SOCKS5 requires them (RFC 1929)
//	 "mtu": 1500,
//	 "udp": "auto",                        // auto: UDP (and DNS as UDP) when the exit carries it; off: never
//	 "quic": "block"}                      // block: refuse UDP 443 so apps use TCP; allow: carry it
//
// The exit must have [socks_exit] enabled: the device sends every app
// connection to its own destination, not to a fixed forward.
//
// A profile can also be a pool of hstun servers, with a "pool" object in place of "code": see pool.go and the
// README of this package.
package mobile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"syscall"
	"time"

	"hstun/internal/config"
	"hstun/internal/pair"
)

// Version is the hstun version this core was built from.
var version = "dev"

// Version returns the core's version.
func Version() string { return version }

// Protector keeps one socket out of the VPN (Android: VpnService.protect).
// It returns false when that failed; the socket is then not used.
type Protector interface {
	Protect(fd int) bool
}

// Logger receives the core's log lines (level is DEBUG, INFO, WARN or ERROR).
type Logger interface {
	Log(level, msg string)
}

type profile struct {
	Code         string   `json:"code"`
	Carrier      string   `json:"carrier"`
	Fingerprint  string   `json:"fingerprint"`
	ECH          string   `json:"ech"` // "cloudflare" or a base64 ECHConfigList (Encrypted Client Hello)
	Padding      string   `json:"padding"`
	Fragment     string   `json:"fragment"`
	HTTP2        string   `json:"http2"` // auto (default) or off
	Connect      string   `json:"connect"`
	SNI          string   `json:"sni"`
	Conns        int      `json:"conns"`
	DNS          string   `json:"dns"`
	BootstrapDNS []string `json:"bootstrap_dns"`
	ProxyListen  string   `json:"proxy_listen"`
	ProxyUser    string   `json:"proxy_user"`
	ProxyPass    string   `json:"proxy_pass"`
	MTU          int      `json:"mtu"`
	UDP          string   `json:"udp"`
	QUIC         string   `json:"quic"`
	// Bypass is a country code ("ir", "cn", "ru", ...; see internal/geo): connections to that country's addresses, and the DNS queries of its
	// names, go outside the tunnel (VPN mode). Empty or unknown: everything goes through the tunnel.
	// DirectDNS ("ip:53", optional) is the resolver for those queries; empty = the bootstrap resolvers.
	Bypass    string `json:"bypass"`
	DirectDNS string `json:"direct_dns"`
	// MinProtocol (optional, 2 or 3): 3 never falls back to the legacy handshake.
	MinProtocol int `json:"min_protocol"`
	// SpeedBytes (SpeedTest) caps the data of the whole test, both directions together; 0 = 4 MB per direction.
	SpeedBytes int `json:"speed_bytes"`
	// SpeedDir "down" makes the speed test measure the download only (the data cap then goes to it alone); anything else tests both.
	SpeedDir string `json:"speed_dir"`
	// Pool makes the profile a pool of servers (see pool.go): "code" of the outer profile is then ignored.
	Pool *poolSpec `json:"pool"`
	// PingURL (pool members) is the page the pool's health probe fetches through the member; "" = pingPageURL.
	PingURL string `json:"ping_url"`
}

var (
	mu      sync.Mutex
	logSink Logger
	cur     *instance
)

// SetLogger sets where log lines go (nil = nowhere).
func SetLogger(l Logger) {
	mu.Lock()
	logSink = l
	mu.Unlock()
}

func logger() *slog.Logger {
	mu.Lock()
	l := logSink
	mu.Unlock()
	if l == nil {
		return slog.New(slog.DiscardHandler)
	}
	return slog.New(&sinkHandler{sink: l, level: slog.LevelInfo})
}

// ParsePair checks a pair or join code and returns what it says as JSON,
// without the secret: {"server", "carrier", "tls", "has_secret", "connect", "name", "group"}. "group" (16 hex
// characters, "" without a secret) is the same for codes that reach the same exit as the same user.
// It also takes a share line, hstun://<pair body>#<name> (name is its label).
func ParsePair(code string) (string, error) {
	c, err := pair.Parse(code)
	if err != nil {
		return "", err
	}
	b, _ := json.Marshal(map[string]any{"server": c.Server, "carrier": orStr(c.Carrier, "ws"), "tls": orStr(c.TLS, "system"), "has_secret": c.HasSecret(), "connect": c.Connect, "name": c.Name, "group": c.GroupID()})
	return string(b), nil
}

// parseProfile reads a profile's JSON (nothing is checked beyond the syntax).
func parseProfile(profileJSON string) (*profile, error) {
	var p profile
	if err := json.Unmarshal([]byte(profileJSON), &p); err != nil {
		return nil, fmt.Errorf("profile: %w", err)
	}
	return &p, nil
}

// buildConfig turns an hstun profile into a client config (entry role).
func buildConfig(profileJSON string) (*config.ClientFile, *profile, error) {
	p, err := parseProfile(profileJSON)
	if err != nil {
		return nil, nil, err
	}
	f, err := buildClientConfig(p)
	if err != nil {
		return nil, nil, err
	}
	return f, p, nil
}

func buildClientConfig(p *profile) (*config.ClientFile, error) {
	c, err := pair.Parse(p.Code)
	if err != nil {
		return nil, err
	}
	if !c.HasSecret() {
		return nil, errors.New("profile: the code has no secret; ask the exit's operator for a pair code (hstun-pair:)")
	}
	key, err := c.Key()
	if err != nil {
		return nil, err
	}
	f := config.DefaultClient()
	cl := &f.Client
	cl.Role = config.RoleEntry
	cl.Name = "device"
	cl.Server = c.Server
	cl.Secret = key
	cl.UserToken = c.User
	cl.HelloKey = c.HelloKey
	cl.MinProtocol = p.MinProtocol
	cl.Carrier = orStr(p.Carrier, orStr(c.Carrier, "ws"))
	if c.WSPath != "" {
		cl.WSPath = c.WSPath
	}
	if c.HTTPPath != "" {
		cl.HTTPPath = c.HTTPPath
	}
	cl.TLSVerify = orStr(c.TLS, "system")
	cl.SPKISHA256 = c.SPKI
	switch p.ECH { // the profile wins over the code; "off" turns a code's ECH off
	case "":
		cl.TLSECH = c.ECH
	case "off":
		cl.TLSECH = ""
	default:
		cl.TLSECH = p.ECH
	}
	cl.Connect, cl.SNI = config.ParseAddrList(orStr(p.Connect, c.Connect)), p.SNI // the profile wins over the code
	cl.Conns = 2
	if p.Conns > 0 {
		cl.Conns = p.Conns
	}
	if cl.Carrier == "chunk" && p.Conns == 0 {
		cl.Conns = 1
	}
	if p.Fingerprint != "" {
		cl.TLSFingerprint = p.Fingerprint
	}
	if p.Padding != "" {
		cl.Padding = p.Padding
	}
	if p.Fragment != "" {
		cl.TLSFragment = p.Fragment
	}
	cl.HTTP2 = p.HTTP2
	switch p.UDP {
	case "", "auto", "off":
	default:
		return nil, fmt.Errorf("profile: udp must be auto or off, got %q", p.UDP)
	}
	switch p.QUIC {
	case "", "block", "allow":
	default:
		return nil, fmt.Errorf("profile: quic must be block or allow, got %q", p.QUIC)
	}
	if p.ProxyListen != "" {
		f.Socks = config.SocksSection{Enabled: true, Listen: p.ProxyListen, QUIC: p.QUIC, Username: p.ProxyUser, Password: p.ProxyPass}
	}
	if err := f.Validate(); err != nil {
		return nil, err
	}
	return f, nil
}

// dialHooks builds the socket Control (protect) and the resolver that finds
// the exit through the bootstrap resolvers, also protected.
func dialHooks(p *profile, prot Protector) (func(string, string, syscall.RawConn) error, *net.Resolver) {
	if prot == nil {
		return nil, nil
	}
	control := func(_, _ string, rc syscall.RawConn) error {
		ok := false
		if err := rc.Control(func(fd uintptr) { ok = prot.Protect(int(fd)) }); err != nil {
			return err
		}
		if !ok {
			return errors.New("could not keep the tunnel socket out of the VPN")
		}
		return nil
	}
	servers := p.BootstrapDNS
	if len(servers) == 0 {
		servers = []string{"8.8.8.8:53", "1.1.1.1:53", "9.9.9.9:53"}
	}
	var next int
	var nmu sync.Mutex
	res := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		nmu.Lock()
		s := servers[next%len(servers)]
		next++
		nmu.Unlock()
		d := net.Dialer{Timeout: 5 * time.Second, Control: control}
		return d.DialContext(ctx, network, s)
	}}
	return control, res
}

func orStr(v, def string) string {
	if v == "" {
		return def
	}
	return v
}
