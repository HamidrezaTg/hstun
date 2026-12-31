// Package config loads the TOML files. Unknown keys are an error, so a typo
// in a security setting can never be silently ignored.
package config

import (
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"hstun/internal/auth"
	"hstun/internal/carrier"
	"hstun/internal/decoy"
)

// Default carrier paths. They are public in the source repository, so every
// deployment should set its own.
const (
	DefaultWSPath   = "/hs/ws"
	DefaultHTTPPath = "/hs/h"
)

// Roles. The entry owns the user-facing listeners (forwards, SOCKS5) and
// opens streams; the exit serves them (fixed targets, optional SOCKS exit).
// Either role can be on the listening side (server) or the dialing side
// (client): reverse mode is server=entry + client=exit, direct mode is
// client=entry + server=exit.
const (
	RoleEntry = "entry"
	RoleExit  = "exit"
)

type ServerFile struct {
	Server    ServerSection `toml:"server"`
	Forward   []Forward     `toml:"forward"`
	Socks     SocksSection  `toml:"socks"`
	SocksExit SocksExit     `toml:"socks_exit"`
}

type ServerSection struct {
	Role        string   `toml:"role"` // entry (default) or exit
	Listen      string   `toml:"listen"`
	TLSCert     string   `toml:"tls_cert"`
	TLSKey      string   `toml:"tls_key"`
	Carriers    []string `toml:"carriers"`
	WSPath      string   `toml:"ws_path"`
	HTTPPath    string   `toml:"http_path"`
	DecoyDir    string   `toml:"decoy_dir"` // static site shown to everyone who is not the tunnel; empty = built-in page
	SecretFiles []string `toml:"secret_files"`
	// UserMasterFiles turns on per-user keys (hstun-ctl user add): each user's key is
	// derived from one of these masters; two during a master rotation.
	UserMasterFiles []string `toml:"user_master_files"`
	// UsersRevokedFile lists revoked user ids, one per line; the exit re-reads it when it changes.
	UsersRevokedFile string `toml:"users_revoked_file"`
	// UsersFile is users.tsv (hstun-ctl): quotas, reset periods and expiry overrides per user; re-read when it changes.
	UsersFile string `toml:"users_file"`
	// UsageFile is where the exit keeps its byte counters (written every minute and at shutdown, mode 0600).
	UsageFile string `toml:"usage_file"`

	TrustProxy   string `toml:"trust_proxy"`
	CFRangesFile string `toml:"cf_ranges_file"`

	MaxConns             int      `toml:"max_conns"`
	MaxConnsPerIP        int      `toml:"max_conns_per_ip"` // 0 = off; Cloudflare peers are exempt
	AllowFrom            []string `toml:"allow_from"`       // optional source CIDR allow-list
	MaxSessionsPerKey    int      `toml:"max_sessions_per_key"`
	MaxStreamsPerSession int      `toml:"max_streams_per_session"`
	// ForwardMaxConnsPerIP caps concurrent connections per source IP on the
	// entry-role forward and SOCKS ports (0 = off): each one holds a stream.
	ForwardMaxConnsPerIP int    `toml:"forward_max_conns_per_ip"`
	AuthFailPerMinPerIP  int    `toml:"auth_fail_per_min_per_ip"`
	IdleTimeout          string `toml:"idle_timeout"`
	AdminListen          string `toml:"admin_listen"`

	// Per secret key (every session of one key shares the budget); 0 = off.
	MaxMbitPerKey             float64 `toml:"max_mbit_per_key"`                // megabits per second, each direction
	MaxNewStreamsPerSecPerKey int     `toml:"max_new_streams_per_sec_per_key"` // exit role: new streams the key may open per second
	// Exit role, across sessions; 0 = the built-in default (see exit.Default*), -1 = off.
	MaxStreams          int `toml:"max_streams"`             // concurrent streams, every key
	MaxStreamsPerKey    int `toml:"max_streams_per_key"`     // concurrent streams of one key or user, all its sessions
	MaxBufferedMB       int `toml:"max_buffered_mb"`         // MiB held for targets that do not read, every key
	MaxBufferedMBPerKey int `toml:"max_buffered_mb_per_key"` // the same for one key or user
	// DrainTimeout is how long a stopping process lets the streams in flight
	// finish (no new sessions or streams are accepted meanwhile); "0s" = stop at once.
	DrainTimeout string `toml:"drain_timeout"`

	// Padding adds random filler to small records so record sizes do not give the
	// traffic away: off, light (small records, 0-400 bytes; the default) or strong
	// (the first records look like 900-1400 byte ones, small ones get more). Only used
	// with a peer that understands it (0.5.0 and later); older peers see no change.
	Padding string `toml:"padding"`

	// DisableProbe refuses the measuring streams of `hstun probe` (exit role).
	DisableProbe bool `toml:"disable_probe"`

	// CFProbe serves the measuring endpoints of `hstun cfprobe` under
	// http_path + "/cfprobe/" (default off). Requests need a MAC made with the
	// first secret, or with CFProbeKeyFile when set; anything else gets the decoy 404.
	CFProbe        bool   `toml:"cfprobe"`
	CFProbeKeyFile string `toml:"cfprobe_key_file"`

	// MinProtocol is the oldest handshake version the server accepts: 2 (the default, also
	// 0.9.x clients) or 3 (refuse the v2 hello, which has no authentication and no forward
	// secrecy; set it once every client is 0.10 or later). A refused hello gets the same
	// answer as a missing path.
	MinProtocol int `toml:"min_protocol"`
	// HelloWindow is how far a v3 hello's timestamp may be from this server's clock
	// (default 120s, range 10s..1h). A client with a wrong clock corrects itself from the
	// server's Date header; this is the bound for those that cannot.
	HelloWindow string `toml:"hello_window"`

	// UDP through the SOCKS exit ([socks_exit] udp), per key or user; 0 = off.
	MaxUDPAssocsPerKey int `toml:"max_udp_assocs_per_key"` // UDP associations open at once
	MaxUDPPPSPerKey    int `toml:"max_udp_pps_per_key"`    // datagrams per second sent out for the key
}

type Forward struct {
	Name   string `toml:"name"`
	Listen string `toml:"listen"` // entry role only
	Target string `toml:"target"` // exit role only
}

type SocksSection struct {
	Enabled bool   `toml:"enabled"`
	Listen  string `toml:"listen"`
	// Username and Password, when set, make the listener require SOCKS5
	// username/password authentication (RFC 1929); without them any local
	// program can use it.
	Username string `toml:"username"`
	Password string `toml:"password"`
	// A non-loopback listen address is refused unless this is set on purpose
	// (the credentials, if any, cross the network in clear).
	AllowPublic bool `toml:"allow_public"`
	// QUIC: "block" (default) drops UDP ASSOCIATE datagrams to port 443, so apps use
	// TCP, which is usually faster through a TCP tunnel; "allow" carries them.
	QUIC string `toml:"quic"`
}

type ClientFile struct {
	Client    ClientSection `toml:"client"`
	Forward   []Forward     `toml:"forward"`
	Socks     SocksSection  `toml:"socks"`
	SocksExit SocksExit     `toml:"socks_exit"`
}

type ClientSection struct {
	Role   string `toml:"role"` // exit (default) or entry
	Server string `toml:"server"`
	// Connect is dialed instead of resolving the server name: one "ip:port" or a
	// list of them (scored, with failover; see docs/config-reference.md).
	Connect AddrList `toml:"connect"`
	SNI     string   `toml:"sni"`
	Carrier string   `toml:"carrier"` // ws, http, chunk (the http carrier with one connection per request) or auto (fail over ws, http, chunk)
	// AutoOrder is the order tried by carrier = "auto" (default ws, http, chunk).
	AutoOrder []string `toml:"auto_order"`
	Conns     int      `toml:"conns"`
	// chunk carrier only; 0 = default (12288 up, 32768 down, 8 parallel).
	ChunkUpBytes   int `toml:"chunk_up_bytes"`   // largest upstream body per connection, 1024..65536
	ChunkDownBytes int `toml:"chunk_down_bytes"` // largest downstream payload per connection, 4096..131072
	ChunkParallel  int `toml:"chunk_parallel"`   // uploads and downloads in flight each, 1..32
	// ChunkReuse: "on" (default) lets one connection carry several chunk requests
	// up to a per-connection byte budget below the path's cut; "off" is one
	// connection per request.
	ChunkReuse string `toml:"chunk_reuse"`
	// ChunkWarm: connections dialed ahead while traffic moves (chunk_reuse on), so a
	// request that needs a fresh connection does not wait for TCP and TLS; 0 = default (8), -1 = off.
	ChunkWarm int `toml:"chunk_warm"`
	// ChunkConnRequests ("8-32", default) and ChunkConnAge ("15s-20s", default):
	// every pooled connection picks its request count and lifetime from these
	// ranges at random. ChunkNewConnsPerSec caps new TCP/TLS connections per
	// second client-wide (unset = 100 with bursts of 200; 0 = no cap).
	ChunkConnRequests   string `toml:"chunk_conn_requests"`
	ChunkConnAge        string `toml:"chunk_conn_age"`
	ChunkNewConnsPerSec *int   `toml:"chunk_new_conns_per_sec"`
	// SetupHold ("3ms" by default, "0s" = off): how long the first writes of a new
	// connection may wait for the next ones, so that a session's setup uses fewer
	// packets (the filter on some paths counts client packets per flow).
	SetupHold string `toml:"setup_hold"`
	// ChunkReuseGap is the longest random idle gap before a kept connection's
	// next request (0 = 30 ms, negative = none); not a config key, set by tests and benchmarks.
	ChunkReuseGap time.Duration `toml:"-"`
	// DialStagger spreads the first dials of a client's sessions: session 0
	// connects at once, every other session waits a random time between a
	// quarter of this value and the value itself. "0s" dials them all together.
	DialStagger string `toml:"dial_stagger"`
	SecretFile  string `toml:"secret_file"`
	// Secret is the key itself, for clients that keep it in memory (the device
	// app); it is never read from or written to a config file.
	Secret []byte `toml:"-"`
	// UserToken (32 hex characters) is set for a per-user key from hstun-ctl user add;
	// it is sent in place of the name, and the secret is that user's derived key.
	UserToken string `toml:"user_token"`
	Name      string `toml:"name"`
	WSPath    string `toml:"ws_path"`
	HTTPPath  string `toml:"http_path"`
	UserAgent string `toml:"user_agent"` // empty = a common browser string

	TLSVerify  string `toml:"tls_verify"`
	CAFile     string `toml:"ca_file"`
	SPKISHA256 string `toml:"spki_sha256"`
	TLSMLKEM   bool   `toml:"tls_mlkem"` // only for tls_fingerprint = "go"
	// TLSFingerprint is the ClientHello the client sends: chrome (default, Chrome 158 as
	// captured), chrome133 (the library preset, the default up to 0.6), chrome_nopq,
	// firefox, safari, ios, android, or go (crypto/tls as it is).
	TLSFingerprint string `toml:"tls_fingerprint"`
	// TLSFragment splits the first TLS record the client sends: off (default), tcp
	// (small TCP segments a few ms apart), record (several TLS records) or both. It
	// defeats filters that read only the first packet; it adds a few ms per connection.
	TLSFragment string `toml:"tls_fragment"`
	// TLSECH turns on Encrypted Client Hello for every handshake: "" = off, "cloudflare" = the
	// built-in key of Cloudflare's public name cloudflare-ech.com, or a base64 ECHConfigList. The
	// network then sees only the outer name; the key is carried here because the DNS lookup that
	// would fetch it is blocked in Iran. Uses Go's TLS hello (not the Chrome profile) and refuses
	// to connect without ECH.
	TLSECH string `toml:"tls_ech"`
	// HTTP2 (http and chunk carriers, Chrome profiles): "auto" (default) offers h2 in
	// Chrome's fetch hello and speaks HTTP/2 when the server or its front chooses it,
	// HTTP/1.1 otherwise; "off" sends the WebSocket-type hello and HTTP/1.1 only.
	HTTP2 string `toml:"http2"`

	Ping        string `toml:"ping"`
	IdleTimeout string `toml:"idle_timeout"`

	// Entry role only.
	MaxStreamsPerSession int    `toml:"max_streams_per_session"`
	ForwardMaxConnsPerIP int    `toml:"forward_max_conns_per_ip"` // 0 = off
	AdminListen          string `toml:"admin_listen"`

	// DrainTimeout is how long a stopping process lets the streams in flight
	// finish (no new connections or streams meanwhile); "0s" = stop at once.
	DrainTimeout string `toml:"drain_timeout"`

	// Padding: off, light (default) or strong, see the server key of the same name.
	Padding string `toml:"padding"`

	// SessionAge ends a carrier session after a while and replaces it, so no
	// connection lives for days: "auto" (default, a random 10-40 minutes each),
	// "off", or a duration (varied by +-25 %). The old session stops taking new
	// streams, finishes the ones it has (up to 2 minutes) and closes. Needs conns >= 2
	// and does nothing for the chunk carrier, which already uses short connections.
	SessionAge string `toml:"session_age"`

	// RealtimeSession (entry role): "on" (default) opens a separate carrier session
	// for realtime UDP associations (calls) while one runs, so downloads on the main
	// sessions cannot queue voice packets; it is never opened on the chunk carrier and
	// closes after 2 minutes without realtime associations. "off" keeps them on the
	// main sessions. The extra session counts against the exit's max_sessions_per_key.
	RealtimeSession string `toml:"realtime_session"`

	// DisableProbe refuses the measuring streams of `hstun probe` (exit role).
	DisableProbe bool `toml:"disable_probe"`

	// MinProtocol is the oldest handshake this client uses: 2 (the default) tries v3 and
	// falls back to v2 against an exit that does not know it; 3 never falls back (it
	// refuses to talk to an exit that cannot do v3, and a downgrade by a middlebox).
	MinProtocol int `toml:"min_protocol"`
	// MaxProtocol (2 or 3, default 3) caps what the client offers: 2 sends only the legacy
	// v2 hello. For finding out whether a problem comes from the new handshake, and for tests.
	MaxProtocol int `toml:"max_protocol"`
	// HelloKey (64 hex characters) is the per-master hello key of a per-user client
	// (`hstun hello-key`, a `hello_key` line in a pair code): with it the user token is
	// sealed in the hello, without it the token travels in clear inside the authenticated hello.
	HelloKey string `toml:"hello_key"`

	// Subscription (entry role) is a URL that lists the exit's paths (docs/subscriptions.md): the agent fetches it every
	// SubscriptionInterval, groups the hstun lines like the PTunnel app does, runs the best path and fails over to the next one
	// (docs/agent.md). server, secret_file and the other per-exit keys are then not needed; the rest of this section (tuning,
	// fingerprint, padding, conns) applies to every path, the forwards and socks come from this file.
	Subscription         string `toml:"subscription"`
	SubscriptionInterval string `toml:"subscription_interval"` // default 12h
	// Group picks one server of a subscription that lists several (its name or group id); default the first.
	Group string `toml:"group"`
	// Path pins a path of the group by name (or id); the agent never switches away from a pinned path.
	Path string `toml:"path"`
	// SpeedTop paths with the lowest ping are speed-tested, each with at most SpeedBytes of data; results are reused for 48 h.
	SpeedTop   int    `toml:"speed_top"`   // default 5
	SpeedBytes string `toml:"speed_bytes"` // default 5MB
	// EdgeCheck is how often the Cloudflare edges of a path are verified: 24h (default), 48h or off.
	EdgeCheck string `toml:"edge_check"`
	// Report sends the daily diagnostics report when the subscription asks for it (header PTunnel-Report: 1); default true.
	Report *bool `toml:"report"`
	// StateDir keeps paths.json (speeds, edges, counters) and the last good subscription; default /var/lib/hstun
	// (%ProgramData%\hstun on Windows).
	StateDir string `toml:"state_dir"`
}

type SocksExit struct {
	Enabled     bool  `toml:"enabled"`
	DenyPrivate bool  `toml:"deny_private"`
	AllowPorts  []int `toml:"allow_ports"`
	// UDP is what the SOCKS exit carries as UDP (KindUDP streams): "off", "dns"
	// (the default: port 53 only) or "on". It needs enabled = true; empty means "dns".
	UDP string `toml:"udp"`
}

// UDP modes of the SOCKS exit.
const (
	UDPOff = "off"
	UDPDNS = "dns"
	UDPOn  = "on"
)

func decode(path string, v any) error {
	md, err := toml.DecodeFile(path, v)
	if err != nil {
		return err
	}
	if u := md.Undecoded(); len(u) > 0 {
		keys := make([]string, len(u))
		for i, k := range u {
			keys[i] = k.String()
		}
		return fmt.Errorf("%s: unknown keys: %s", path, strings.Join(keys, ", "))
	}
	return nil
}

func LoadServer(path string) (*ServerFile, error) {
	f := &ServerFile{}
	f.Server.Role = RoleEntry
	f.SocksExit.DenyPrivate = true
	f.Server.Carriers = []string{"ws", "http"}
	f.Server.WSPath = DefaultWSPath
	f.Server.HTTPPath = DefaultHTTPPath
	f.Server.MaxConns = 1024
	f.Server.MaxConnsPerIP = 64
	f.Server.MaxSessionsPerKey = 16
	f.Server.MaxStreamsPerSession = 256
	f.Server.ForwardMaxConnsPerIP = 256
	f.Server.AuthFailPerMinPerIP = 10
	f.Server.IdleTimeout = "10m"
	f.Server.DrainTimeout = "10s"
	f.Server.Padding = "light"
	f.Server.MaxUDPAssocsPerKey = 128
	f.Server.MaxUDPPPSPerKey = 2000
	f.SocksExit.UDP = UDPDNS
	if err := decode(path, f); err != nil {
		return nil, err
	}
	return f, f.validate()
}

func (f *ServerFile) validate() error {
	s := &f.Server
	if s.Listen == "" {
		return errors.New("server: listen is required")
	}
	if (s.TLSCert == "") != (s.TLSKey == "") {
		return errors.New("server: tls_cert and tls_key must be set together")
	}
	if s.TLSCert == "" && s.TrustProxy != "loopback" && s.TrustProxy != "cloudflared" {
		return errors.New("server: tls_cert and tls_key are required; they may be left empty only with trust_proxy=loopback or cloudflared, which serve plain HTTP on a loopback address for a local proxy")
	}
	if len(s.SecretFiles) == 0 {
		return errors.New("server: secret_files is required")
	}
	if len(s.Carriers) == 0 {
		return errors.New("server: carriers must not be empty")
	}
	for _, c := range s.Carriers {
		if c != "ws" && c != "http" {
			return fmt.Errorf("server: unknown carrier %q", c)
		}
	}
	if !strings.HasPrefix(s.WSPath, "/") || !strings.HasPrefix(s.HTTPPath, "/") || s.WSPath == s.HTTPPath {
		return errors.New("server: ws_path and http_path must start with / and differ")
	}
	if s.DecoyDir != "" {
		if err := decoy.CheckDir(s.DecoyDir); err != nil {
			return fmt.Errorf("server: decoy_dir: %w", err)
		}
	}
	switch s.TrustProxy {
	case "", "cloudflare":
	case "loopback", "cloudflared":
		// Behind a local web server (nginx: X-Real-IP) or a local cloudflared
		// (CF-Connecting-IP) every peer is 127.0.0.1 and a header carries the real
		// address, so the header must only ever be believed from a loopback peer.
		if !loopbackListen(s.Listen) {
			return fmt.Errorf("server: trust_proxy=%s needs listen on a loopback address such as 127.0.0.1:24083", s.TrustProxy)
		}
		if len(s.AllowFrom) > 0 {
			return fmt.Errorf("server: allow_from cannot be combined with trust_proxy=%s (every peer is the proxy); filter in the proxy or the firewall", s.TrustProxy)
		}
	default:
		return fmt.Errorf("server: trust_proxy %q unsupported", s.TrustProxy)
	}
	if s.TrustProxy == "cloudflare" && s.CFRangesFile == "" {
		return errors.New("server: trust_proxy=cloudflare needs cf_ranges_file")
	}
	if d, err := time.ParseDuration(s.IdleTimeout); err != nil || d < time.Second {
		return fmt.Errorf("server: idle_timeout must be a duration of at least 1s, got %q", s.IdleTimeout)
	}
	// A zero here would not mean "off": a zero-size connection limit refuses every
	// connection and a zero stream cap leaves no session able to open a stream.
	if s.MaxConns < 1 {
		return errors.New("server: max_conns must be >= 1")
	}
	if s.MaxStreamsPerSession < 1 {
		return errors.New("server: max_streams_per_session must be >= 1")
	}
	if s.MaxConnsPerIP < 0 || s.MaxSessionsPerKey < 0 || s.AuthFailPerMinPerIP < 0 || s.ForwardMaxConnsPerIP < 0 {
		return errors.New("server: max_conns_per_ip, max_sessions_per_key, auth_fail_per_min_per_ip and forward_max_conns_per_ip must be >= 0 (0 = off)")
	}
	if s.MaxUDPAssocsPerKey < 0 || s.MaxUDPPPSPerKey < 0 {
		return errors.New("server: max_udp_assocs_per_key and max_udp_pps_per_key must be >= 0 (0 = off)")
	}
	for _, v := range []int{s.MaxStreams, s.MaxStreamsPerKey, s.MaxBufferedMB, s.MaxBufferedMBPerKey} {
		if v < -1 || v > 1<<20 {
			return errors.New("server: max_streams, max_streams_per_key, max_buffered_mb and max_buffered_mb_per_key must be -1 (off), 0 (default) or a positive number")
		}
	}
	if s.MaxMbitPerKey < 0 || s.MaxMbitPerKey > 100000 || s.MaxNewStreamsPerSecPerKey < 0 {
		return errors.New("server: max_mbit_per_key (0..100000) and max_new_streams_per_sec_per_key must be >= 0 (0 = off)")
	}
	if err := checkDrain("server", s.DrainTimeout); err != nil {
		return err
	}
	if err := checkPadding("server", s.Padding); err != nil {
		return err
	}
	if err := checkMinProtocol("server", s.MinProtocol); err != nil {
		return err
	}
	if s.HelloWindow != "" {
		if d, err := time.ParseDuration(s.HelloWindow); err != nil || d < 10*time.Second || d > time.Hour {
			return fmt.Errorf("server: hello_window must be a duration from 10s to 1h, got %q", s.HelloWindow)
		}
	}
	for _, c := range s.AllowFrom {
		if _, _, err := net.ParseCIDR(c); err != nil {
			return fmt.Errorf("server: allow_from %q: %w", c, err)
		}
	}
	if s.AdminListen != "" && !isLoopback(s.AdminListen) {
		return errors.New("server: admin_listen must be a loopback address (the stats page has no authentication)")
	}
	if err := validateRole(s.Role, f.Forward, f.Socks, f.SocksExit); err != nil {
		return fmt.Errorf("server: %w", err)
	}
	return nil
}

// validateRole checks the forwards and SOCKS sections against the role, so a
// setting that would be silently ignored is an error instead.
func validateRole(role string, fws []Forward, socks SocksSection, se SocksExit) error {
	seen := map[string]bool{}
	for _, fw := range fws {
		if fw.Name == "" {
			return errors.New("forward: name is required")
		}
		if seen[fw.Name] {
			return fmt.Errorf("forward: duplicate name %q", fw.Name)
		}
		seen[fw.Name] = true
		switch role {
		case RoleEntry:
			if fw.Listen == "" || fw.Target != "" {
				return fmt.Errorf("forward %s: the entry role needs listen and no target", fw.Name)
			}
			if _, _, err := net.SplitHostPort(fw.Listen); err != nil {
				return fmt.Errorf("forward %s: %w", fw.Name, err)
			}
		case RoleExit:
			if fw.Target == "" || fw.Listen != "" {
				return fmt.Errorf("forward %s: the exit role needs target and no listen", fw.Name)
			}
			if _, _, err := net.SplitHostPort(fw.Target); err != nil {
				return fmt.Errorf("forward %s: %w", fw.Name, err)
			}
		default:
			return fmt.Errorf("role must be %q or %q, got %q", RoleEntry, RoleExit, role)
		}
	}
	if role != RoleEntry && role != RoleExit {
		return fmt.Errorf("role must be %q or %q, got %q", RoleEntry, RoleExit, role)
	}
	if socks.Enabled && role != RoleEntry {
		return errors.New("socks listener only applies to the entry role")
	}
	if socks.Enabled && socks.Listen == "" {
		return errors.New("socks: listen is required when enabled")
	}
	if socks.Enabled && !socks.AllowPublic && !isLoopback(socks.Listen) {
		return errors.New("socks: listen must be a loopback address; set allow_public = true to override")
	}
	if (socks.Username == "") != (socks.Password == "") || len(socks.Username) > 255 || len(socks.Password) > 255 {
		return errors.New("socks: username and password go together, 1 to 255 bytes each")
	}
	if se.Enabled && role != RoleExit {
		return errors.New("socks_exit only applies to the exit role")
	}
	switch se.UDP {
	case "", UDPOff, UDPDNS, UDPOn:
	default:
		return fmt.Errorf("socks_exit: udp must be off, dns or on, got %q", se.UDP)
	}
	switch socks.QUIC {
	case "", "block", "allow":
	default:
		return fmt.Errorf("socks: quic must be block or allow, got %q", socks.QUIC)
	}
	return nil
}

func LoadClient(path string) (*ClientFile, error) {
	f := DefaultClient()
	if err := decode(path, f); err != nil {
		return nil, err
	}
	return f, f.validate()
}

// Validate checks a client config built in code (LoadClient checks files itself).
func (f *ClientFile) Validate() error { return f.validate() }

// DefaultClient is a client config with every default set, as LoadClient
// starts from before it reads the file.
func DefaultClient() *ClientFile {
	f := &ClientFile{}
	f.Client.Role = RoleExit
	f.Client.MaxStreamsPerSession = 256
	f.Client.ForwardMaxConnsPerIP = 256
	f.Client.Carrier = "ws"
	f.Client.Conns = 4
	f.Client.DialStagger = "2s"
	f.Client.Name = "client"
	f.Client.WSPath = DefaultWSPath
	f.Client.HTTPPath = DefaultHTTPPath
	f.Client.TLSVerify = "system"
	f.Client.TLSFingerprint = "chrome"
	f.Client.Ping = "25s"
	f.Client.SetupHold = "3ms"
	f.Client.IdleTimeout = "10m"
	f.Client.DrainTimeout = "10s"
	f.Client.Padding = "light"
	f.Client.SessionAge = "auto"
	f.Client.SubscriptionInterval = "12h"
	f.Client.SpeedTop = 5
	f.Client.SpeedBytes = "5MB"
	f.Client.EdgeCheck = "24h"
	f.SocksExit.DenyPrivate = true
	f.SocksExit.UDP = UDPDNS
	return f
}

func (f *ClientFile) validate() error {
	c := &f.Client
	if c.Subscription != "" {
		if err := c.checkSubscription(); err != nil {
			return err
		}
	} else if c.Server == "" || (c.SecretFile == "" && len(c.Secret) == 0) {
		return errors.New("client: server and secret_file are required")
	}
	if c.Server != "" {
		if _, _, err := net.SplitHostPort(c.Server); err != nil {
			return fmt.Errorf("client: server: %w", err)
		}
	}
	if c.UserToken != "" {
		if _, err := auth.ParseUserTokenHex(c.UserToken); err != nil {
			return fmt.Errorf("client: user_token: %w", err)
		}
	}
	if len(c.Connect) > 32 {
		return errors.New("client: connect lists more than 32 addresses")
	}
	seenAddr := map[string]bool{}
	for _, a := range c.Connect {
		if _, _, err := net.SplitHostPort(a); err != nil {
			return fmt.Errorf("client: connect %q: %w", a, err)
		}
		if seenAddr[a] {
			return fmt.Errorf("client: connect lists %q twice", a)
		}
		seenAddr[a] = true
	}
	if !carrier.ValidFragment(c.TLSFragment) {
		return fmt.Errorf("client: tls_fragment must be off, tcp, record or both, got %q", c.TLSFragment)
	}
	if c.HTTP2 != "" && c.HTTP2 != "auto" && c.HTTP2 != "off" {
		return fmt.Errorf("client: http2 must be auto or off, got %q", c.HTTP2)
	}
	if !carrier.ValidFingerprint(c.TLSFingerprint) {
		return fmt.Errorf("client: tls_fingerprint must be one of %s, got %q", strings.Join(carrier.FingerprintNames(), ", "), c.TLSFingerprint)
	}
	if c.Carrier != "ws" && c.Carrier != "http" && c.Carrier != "chunk" && c.Carrier != "auto" {
		return fmt.Errorf("client: carrier must be ws, http, chunk or auto, got %q", c.Carrier)
	}
	if len(c.AutoOrder) > 0 && c.Carrier != "auto" {
		return errors.New("client: auto_order only applies with carrier = \"auto\"")
	}
	seen := map[string]bool{}
	for _, a := range c.AutoOrder {
		if a != "ws" && a != "http" && a != "chunk" {
			return fmt.Errorf("client: auto_order has unknown carrier %q", a)
		}
		if seen[a] {
			return fmt.Errorf("client: auto_order lists %q twice", a)
		}
		seen[a] = true
	}
	if c.Carrier == "auto" && len(c.AutoOrder) == 1 {
		return errors.New("client: auto_order needs at least two carriers (use a single carrier instead)")
	}
	if c.ChunkUpBytes != 0 && (c.ChunkUpBytes < 1024 || c.ChunkUpBytes > 64<<10) {
		return errors.New("client: chunk_up_bytes must be 0 (default) or 1024..65536")
	}
	if c.ChunkDownBytes != 0 && (c.ChunkDownBytes < 4096 || c.ChunkDownBytes > 128<<10) {
		return errors.New("client: chunk_down_bytes must be 0 (default) or 4096..131072")
	}
	switch c.ChunkReuse {
	case "", "on", "off":
	default:
		return errors.New("client: chunk_reuse must be on or off")
	}
	if c.ChunkWarm < -1 || c.ChunkWarm > 32 {
		return errors.New("client: chunk_warm must be 0 (default), -1 (off) or 1..32")
	}
	if _, err := ParseIntRange(c.ChunkConnRequests, 1, 1000); err != nil {
		return fmt.Errorf("client: chunk_conn_requests: %w", err)
	}
	if _, err := ParseDurRange(c.ChunkConnAge, 2*time.Second, 5*time.Minute); err != nil {
		return fmt.Errorf("client: chunk_conn_age: %w", err)
	}
	if err := carrier.ValidECH(c.TLSECH); err != nil {
		return fmt.Errorf("client: %w", err)
	}
	hold := c.SetupHold
	if hold == "" {
		hold = "3ms"
	}
	if d, err := time.ParseDuration(hold); err != nil || d < 0 || d > 50*time.Millisecond {
		return fmt.Errorf("client: setup_hold must be a duration from 0s to 50ms, got %q", c.SetupHold)
	}
	if n := c.ChunkNewConnsPerSec; n != nil && (*n < 0 || *n > 1000) {
		return errors.New("client: chunk_new_conns_per_sec must be 0 (no cap) or 1..1000")
	}
	if c.ChunkParallel != 0 && (c.ChunkParallel < 1 || c.ChunkParallel > 32) {
		return errors.New("client: chunk_parallel must be 0 (default) or 1..32")
	}
	if c.Conns < 1 || c.Conns > 64 {
		return errors.New("client: conns must be 1..64")
	}
	if c.DialStagger != "" {
		if d, err := time.ParseDuration(c.DialStagger); err != nil || d < 0 || d > 30*time.Second {
			return fmt.Errorf("client: dial_stagger must be a duration between 0s and 30s, got %q", c.DialStagger)
		}
	}
	switch c.TLSVerify {
	case "system":
	case "ca_file":
		if c.CAFile == "" {
			return errors.New("client: tls_verify=ca_file needs ca_file")
		}
	case "spki":
		if len(c.SPKISHA256) != 64 {
			return errors.New("client: tls_verify=spki needs spki_sha256 (64 hex chars)")
		}
	default:
		return fmt.Errorf("client: unknown tls_verify %q", c.TLSVerify)
	}
	ping, err := time.ParseDuration(c.Ping)
	if err != nil {
		return fmt.Errorf("client: bad ping %q: %w", c.Ping, err)
	}
	// The mux declares a session dead after 80 s without any received byte, so
	// pings must be on and comfortably faster than that.
	if ping < time.Second || ping > 60*time.Second {
		return fmt.Errorf("client: ping must be between 1s and 60s, got %q", c.Ping)
	}
	if d, err := time.ParseDuration(c.IdleTimeout); err != nil || d < time.Second {
		return fmt.Errorf("client: idle_timeout must be a duration of at least 1s, got %q", c.IdleTimeout)
	}
	if c.ForwardMaxConnsPerIP < 0 {
		return errors.New("client: forward_max_conns_per_ip must be >= 0 (0 = off)")
	}
	if err := checkDrain("client", c.DrainTimeout); err != nil {
		return err
	}
	if err := checkPadding("client", c.Padding); err != nil {
		return err
	}
	if err := checkMinProtocol("client", c.MinProtocol); err != nil {
		return err
	}
	if err := checkMinProtocol("client", c.MaxProtocol); err != nil {
		return err
	}
	if c.MaxProtocol == 2 && c.MinProtocol == 3 {
		return errors.New("client: max_protocol = 2 contradicts min_protocol = 3")
	}
	if c.HelloKey != "" {
		if b, err := hex.DecodeString(c.HelloKey); err != nil || len(b) != auth.KeyLen {
			return errors.New("client: hello_key must be 64 hex characters")
		}
	}
	if c.RealtimeSession != "" && c.RealtimeSession != "on" && c.RealtimeSession != "off" {
		return fmt.Errorf("client: realtime_session must be on or off, got %q", c.RealtimeSession)
	}
	if c.SessionAge != "" && c.SessionAge != "auto" && c.SessionAge != "off" {
		if d, err := time.ParseDuration(c.SessionAge); err != nil || d < time.Minute {
			return fmt.Errorf("client: session_age must be auto, off or a duration of at least 1m, got %q", c.SessionAge)
		}
	}
	if c.MaxStreamsPerSession < 1 {
		return errors.New("client: max_streams_per_session must be >= 1")
	}
	if c.AdminListen != "" && !isLoopback(c.AdminListen) {
		return errors.New("client: admin_listen must be a loopback address (the stats page has no authentication)")
	}
	if err := validateRole(c.Role, f.Forward, f.Socks, f.SocksExit); err != nil {
		return fmt.Errorf("client: %w", err)
	}
	return nil
}

// checkSubscription validates the agent keys (used when subscription is set).
func (c *ClientSection) checkSubscription() error {
	u, err := url.Parse(c.Subscription)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errors.New("client: subscription must be an http or https URL")
	}
	if c.Role != RoleEntry {
		return errors.New("client: subscription only applies to the entry role")
	}
	if c.SubscriptionInterval != "" {
		if d, err := time.ParseDuration(c.SubscriptionInterval); err != nil || d < 10*time.Minute || d > 7*24*time.Hour {
			return fmt.Errorf("client: subscription_interval must be a duration from 10m to 168h, got %q", c.SubscriptionInterval)
		}
	}
	if c.SpeedTop < 0 || c.SpeedTop > 20 {
		return errors.New("client: speed_top must be 0 (off) or 1..20")
	}
	if c.SpeedBytes != "" {
		if n, err := ParseBytes(c.SpeedBytes); err != nil || n < 64<<10 || n > 100<<20 {
			return fmt.Errorf("client: speed_bytes must be from 64KB to 100MB (for example 5MB), got %q", c.SpeedBytes)
		}
	}
	switch c.EdgeCheck {
	case "", "24h", "48h", "off":
	default:
		return fmt.Errorf("client: edge_check must be 24h, 48h or off, got %q", c.EdgeCheck)
	}
	return nil
}

// ParseBytes reads a size such as "5MB", "5MiB", "512KB" or "1048576" (KB and MB are 1024-based, like the apps' "Data per speed test").
func ParseBytes(s string) (int64, error) {
	t := strings.ToUpper(strings.TrimSpace(s))
	mult := int64(1)
	for _, u := range []struct {
		suf string
		m   int64
	}{{"KIB", 1 << 10}, {"MIB", 1 << 20}, {"GIB", 1 << 30}, {"KB", 1 << 10}, {"MB", 1 << 20}, {"GB", 1 << 30}, {"B", 1}} {
		if strings.HasSuffix(t, u.suf) {
			t, mult = strings.TrimSpace(strings.TrimSuffix(t, u.suf)), u.m
			break
		}
	}
	n, err := strconv.ParseFloat(t, 64)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("bad size %q", s)
	}
	return int64(n * float64(mult)), nil
}

// ReportOn is whether diagnostics reports are on (default: yes).
func (c *ClientSection) ReportOn() bool { return c.Report == nil || *c.Report }

// checkMinProtocol validates min_protocol (0 means the default, 2).
func checkMinProtocol(who string, v int) error {
	if v != 0 && v != 2 && v != 3 {
		return fmt.Errorf("%s: min_protocol must be 2 or 3, got %d", who, v)
	}
	return nil
}

// checkPadding validates the padding key (empty means the default, light).
func checkPadding(who, v string) error {
	switch v {
	case "", "off", "light", "strong":
		return nil
	}
	return fmt.Errorf("%s: padding must be off, light or strong, got %q", who, v)
}

// checkDrain validates drain_timeout: empty or a duration from 0s to 5m.
func checkDrain(who, v string) error {
	if v == "" {
		return nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d < 0 || d > 5*time.Minute {
		return fmt.Errorf("%s: drain_timeout must be a duration from 0s to 5m, got %q", who, v)
	}
	return nil
}

// isLoopback reports whether a host:port names a loopback IP literal.
func isLoopback(hostport string) bool {
	host, _, err := net.SplitHostPort(hostport)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// loopbackListen reports whether addr is host:port with a literal loopback IP.
func loopbackListen(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// AddrList is a TOML value that is either one string or an array of strings
// (`connect = "1.2.3.4:443"` and `connect = ["1.2.3.4:443", "5.6.7.8:443"]`).
// A single string may also hold a comma-separated list. Empty entries are dropped.
type AddrList []string

// ParseAddrList splits a comma-separated list.
func ParseAddrList(s string) AddrList {
	var out AddrList
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// UnmarshalTOML accepts a string or an array of strings.
func (l *AddrList) UnmarshalTOML(v any) error {
	switch x := v.(type) {
	case string:
		*l = ParseAddrList(x)
	case []any:
		var out AddrList
		for _, e := range x {
			s, ok := e.(string)
			if !ok {
				return fmt.Errorf("connect: %v is not a string", e)
			}
			out = append(out, ParseAddrList(s)...)
		}
		*l = out
	default:
		return fmt.Errorf("connect must be a string or an array of strings, got %T", v)
	}
	return nil
}

// ParseIntRange reads "N" or "MIN-MAX" (inclusive, MIN <= MAX, both within lo..hi);
// empty means the zero range (the caller's default).
func ParseIntRange(s string, lo, hi int) (carrier.IntRange, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return carrier.IntRange{}, nil
	}
	a, b, found := strings.Cut(s, "-")
	if !found {
		b = a
	}
	var r carrier.IntRange
	if _, err := fmt.Sscanf(strings.TrimSpace(a)+" "+strings.TrimSpace(b), "%d %d", &r.Min, &r.Max); err != nil {
		return r, fmt.Errorf("want N or MIN-MAX, got %q", s)
	}
	if r.Min < lo || r.Max > hi || r.Min > r.Max {
		return r, fmt.Errorf("%q must be a range inside %d-%d with MIN <= MAX", s, lo, hi)
	}
	return r, nil
}

// ParseDurRange reads "D" or "MIN-MAX" with Go durations ("15s-20s"), MIN <= MAX,
// both within lo..hi; empty means the zero range.
func ParseDurRange(s string, lo, hi time.Duration) (carrier.DurRange, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return carrier.DurRange{}, nil
	}
	a, b, found := strings.Cut(s, "-")
	if !found {
		b = a
	}
	x, err1 := time.ParseDuration(strings.TrimSpace(a))
	y, err2 := time.ParseDuration(strings.TrimSpace(b))
	if err1 != nil || err2 != nil {
		return carrier.DurRange{}, fmt.Errorf("want D or MIN-MAX as durations like 15s-20s, got %q", s)
	}
	if x < lo || y > hi || x > y {
		return carrier.DurRange{}, fmt.Errorf("%q must be a range inside %v-%v with MIN <= MAX", s, lo, hi)
	}
	return carrier.DurRange{Min: x, Max: y}, nil
}

// DefaultNewConnsPerSec and DefaultNewConnsBurst: the client-wide cap on new
// connections when chunk_new_conns_per_sec is unset.
const (
	DefaultNewConnsPerSec = 100
	DefaultNewConnsBurst  = 200
)

// NewConnLimiter builds the client's new-connection limiter from the config
// (burst is twice the rate, at least the default burst for the default rate).
func (c *ClientSection) NewConnLimiter() *carrier.ConnLimiter {
	rate := DefaultNewConnsPerSec
	if c.ChunkNewConnsPerSec != nil {
		rate = *c.ChunkNewConnsPerSec
	}
	return carrier.NewConnLimiter(float64(rate), 2*rate)
}
