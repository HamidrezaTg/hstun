package carrier

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"

	utls "github.com/refraction-networking/utls"
	"github.com/refraction-networking/utls/dicttls"

	"hstun/internal/carrier/h2"
)

// A TLS fingerprint is how a ClientHello looks on the wire: the cipher suites,
// extensions, curves and their order. Go's crypto/tls has a very recognisable
// one, so by default the client sends the ClientHello of a real browser, built
// by uTLS. The rest of the handshake and the encryption are still Go's.
//
// The default profile, chrome, is built from a ClientHello captured from a real
// Chrome (scripts/capture-chrome-hello.sh; the samples are in profiles/). It is
// the hello Chrome sends for a WebSocket connection: ALPN http/1.1 only and no
// ALPS. The http and chunk carriers send Chrome's fetch hello instead when they
// may speak HTTP/2 (http2 = auto, see FetchHello and HandshakeFetch): ALPN h2,
// http/1.1 and ALPS, from a captured fetch. The other profiles are the library's
// presets with ALPN http/1.1.
const (
	FingerprintGo        = "go"          // crypto/tls as it is (recognisable as Go)
	FingerprintChrome    = "chrome"      // Chrome 158 as captured, WebSocket connection (the default)
	FingerprintChrome133 = "chrome133"   // the library's Chrome 133 preset, the default up to 0.6
	FingerprintChromeN   = "chrome_nopq" // Chrome 120, without post-quantum key shares: a smaller ClientHello
	FingerprintFirefox   = "firefox"     // Firefox 148
	FingerprintSafari    = "safari"      // Safari 26.3
	FingerprintIOS       = "ios"         // Safari on iOS 14
	FingerprintAndroid   = "android"     // OkHttp on Android 11
)

// DefaultFingerprint is what a client uses when tls_fingerprint is not set.
const DefaultFingerprint = FingerprintChrome

// ChromeMajor is the Chrome version the chrome profile was captured from. The
// User-Agent and Sec-CH-UA of that profile, and DefaultUserAgent, carry the same
// major version; a test pins them together.
const ChromeMajor = 158

// chromeHello is the captured ClientHello the chrome profile is built from: the
// first record of profiles/chrome158/ws.hex. The golden test compares hstun's
// hellos against all the samples there.
//
//go:embed profiles/chrome158/spec.hex
var chromeHello string

// chromeFetchHello is Chrome's hello for a fetch (ALPN h2, http/1.1 and ALPS for
// h2): the first record of profiles/chrome158/fetch.hex. The http and chunk
// carriers send it when they may speak HTTP/2 (http2 = auto).
//
//go:embed profiles/chrome158/fetch-spec.hex
var chromeFetchHello string

// FetchHello reports whether a profile has a fetch hello that offers h2, so
// the http and chunk carriers can speak HTTP/2 with it: the Chrome profiles,
// because hstun's HTTP/2 client opens its connections as Chrome does. The other
// profiles keep http/1.1 (an h2 connection with Chrome's SETTINGS behind a
// Firefox hello would be a tell of its own).
func FetchHello(fingerprint string) bool {
	if fingerprint == "" {
		fingerprint = DefaultFingerprint
	}
	_, ok := chromeMajors[fingerprint]
	return ok
}

var presets = map[string]utls.ClientHelloID{
	FingerprintChrome133: utls.HelloChrome_133,
	FingerprintChromeN:   utls.HelloChrome_120,
	FingerprintFirefox:   utls.HelloFirefox_148,
	FingerprintSafari:    utls.HelloSafari_26_3,
	FingerprintIOS:       utls.HelloIOS_14,
	FingerprintAndroid:   utls.HelloAndroid_11_OkHttp,
}

// FingerprintNames lists the accepted tls_fingerprint values.
func FingerprintNames() []string {
	names := []string{FingerprintGo, FingerprintChrome}
	for n := range presets {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// ValidFingerprint reports whether name is a known tls_fingerprint ("" means the default).
func ValidFingerprint(name string) bool {
	if name == "" || name == FingerprintGo || name == FingerprintChrome {
		return true
	}
	_, ok := presets[name]
	return ok
}

// chromeMajors is the Chrome version of each Chrome profile.
var chromeMajors = map[string]int{FingerprintChrome: ChromeMajor, FingerprintChrome133: 133, FingerprintChromeN: 120}

func chromeUA(major int) string {
	return fmt.Sprintf("Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/%d.0.0.0 Safari/537.36", major)
}

// secCHUA is the Sec-CH-UA value Chrome of that major version sends. The GREASE
// brand, its version and the order of the three brands are derived from the
// major version (Chromium's GenerateBrandVersionList); Chrome 158 sends
// "Chromium";v="158", "Not.A/Brand";v="24", "Google Chrome";v="158" (captured).
func secCHUA(major int) string {
	chars := []string{" ", "(", ":", "-", ".", "/", ")", ";", "=", "?", "_"}
	versions := []string{"8", "99", "24"}
	orders := [][3]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}}
	v := strconv.Itoa(major)
	brands := []string{
		`"Not` + chars[major%11] + "A" + chars[(major+1)%11] + `Brand";v="` + versions[major%3] + `"`,
		`"Chromium";v="` + v + `"`,
		`"Google Chrome";v="` + v + `"`,
	}
	out := make([]string, 3)
	for i, at := range orders[major%6] {
		out[at] = brands[i]
	}
	return strings.Join(out, ", ")
}

// userAgents match each profile: a Chrome ClientHello with a Firefox User-Agent is a tell.
var userAgents = map[string]string{
	FingerprintFirefox: "Mozilla/5.0 (X11; Linux x86_64; rv:148.0) Gecko/20100101 Firefox/148.0",
	FingerprintSafari:  "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.3 Safari/605.1.15",
	FingerprintIOS:     "Mozilla/5.0 (iPhone; CPU iPhone OS 14_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/14.0 Mobile/15E148 Safari/604.1",
	FingerprintAndroid: "okhttp/4.9.3",
}

// UserAgentFor is the User-Agent that fits a fingerprint profile.
func UserAgentFor(fingerprint string) string {
	if m, ok := chromeMajors[fingerprint]; ok {
		return chromeUA(m)
	}
	if ua, ok := userAgents[fingerprint]; ok {
		return ua
	}
	return chromeUA(ChromeMajor)
}

// UA is the User-Agent the requests carry: the configured one, or the one that
// matches the fingerprint.
func (o Options) UA() string {
	if o.UserAgent != "" {
		return o.UserAgent
	}
	f := o.Fingerprint
	if f == FingerprintGo {
		return DefaultUserAgent
	}
	if f == "" {
		f = DefaultFingerprint
	}
	return UserAgentFor(f)
}

// Handshake runs the client TLS handshake on raw with the configured
// fingerprint and returns the encrypted connection. The caller closes raw on error.
func (o Options) Handshake(ctx context.Context, raw net.Conn) (net.Conn, error) {
	return o.handshake(ctx, raw, false)
}

// HandshakeFetch is Handshake with the profile's fetch hello, which offers h2
// (see FetchHello); profiles without one send their usual hello.
func (o Options) HandshakeFetch(ctx context.Context, raw net.Conn) (net.Conn, error) {
	return o.handshake(ctx, raw, FetchHello(o.Fingerprint))
}

// ALPN is the protocol a connection from Handshake negotiated ("" if none).
func ALPN(c net.Conn) string {
	switch c := c.(type) {
	case *tls.Conn:
		return c.ConnectionState().NegotiatedProtocol
	case *utls.UConn:
		return c.ConnectionState().NegotiatedProtocol
	}
	return ""
}

func (o Options) handshake(ctx context.Context, raw net.Conn, fetch bool) (net.Conn, error) {
	raw = newFragmentConn(raw, o.Fragment)
	if list := o.ECH.Get(); len(list) > 0 {
		return o.handshakeECH(ctx, raw, fetch, list)
	}
	name := o.Fingerprint
	if name == "" {
		name = DefaultFingerprint
	}
	if name == FingerprintGo {
		c := tls.Client(raw, o.TLS.Clone())
		if err := c.HandshakeContext(ctx); err != nil {
			return nil, err
		}
		return c, nil
	}
	if !ValidFingerprint(name) {
		return nil, fmt.Errorf("unknown tls_fingerprint %q", name)
	}
	uc, err := newUConn(raw, o.TLS, name, fetch)
	if err != nil {
		return nil, err
	}
	if err := uc.HandshakeContext(ctx); err != nil {
		return nil, err
	}
	return uc, nil
}

// handshakeECH runs the TLS handshake with Encrypted Client Hello (see ech.go): the outer
// hello names the provider's public name, the inner one the real server name (o.TLS.ServerName).
// If the server refuses ECH the handshake fails (never a silent fall back to a clear SNI);
// the error carries the server's retry_configs when it sent any.
func (o Options) handshakeECH(ctx context.Context, raw net.Conn, fetch bool, list []byte) (net.Conn, error) {
	cfg := o.TLS.Clone()
	cfg.EncryptedClientHelloConfigList = list
	cfg.MinVersion = tls.VersionTLS13
	cfg.NextProtos = []string{"http/1.1"}
	if fetch {
		cfg.NextProtos = []string{"h2", "http/1.1"}
	}
	c := tls.Client(raw, cfg)
	if err := c.HandshakeContext(ctx); err != nil {
		return nil, err
	}
	if !c.ConnectionState().ECHAccepted {
		_ = c.Close()
		return nil, echError(errors.New("the server did not accept ECH"))
	}
	return c, nil
}

// sessionCaches keeps one TLS session cache per client configuration, so later
// connections resume with a ticket as a browser does.
var sessionCaches sync.Map // *tls.Config -> utls.ClientSessionCache

func sessionCacheFor(c *tls.Config) utls.ClientSessionCache {
	if v, ok := sessionCaches.Load(c); ok {
		return v.(utls.ClientSessionCache)
	}
	v, _ := sessionCaches.LoadOrStore(c, utls.NewLRUClientSessionCache(64))
	return v.(utls.ClientSessionCache)
}

func newUConn(raw net.Conn, base *tls.Config, name string, fetch bool) (*utls.UConn, error) {
	protos := []string{"http/1.1"}
	var alps map[string][]byte
	if fetch {
		// Chrome's ALPS value for h2 is its SETTINGS payload; it is only sent if the
		// server negotiates ALPS.
		protos, alps = []string{"h2", "http/1.1"}, map[string][]byte{"h2": h2.SettingsPayload()}
	}
	cfg := &utls.Config{
		ServerName:            base.ServerName,
		RootCAs:               base.RootCAs,
		InsecureSkipVerify:    base.InsecureSkipVerify, // set only together with the spki pin check below
		VerifyPeerCertificate: base.VerifyPeerCertificate,
		MinVersion:            tls.VersionTLS12,
		// A real ClientHello cannot carry a different ALPN than the profile; this
		// is for the library's own bookkeeping and matches what the profile sends.
		NextProtos:          protos,
		ApplicationSettings: alps,
		ClientSessionCache:  sessionCacheFor(base),
		OmitEmptyPsk:        true, // no ticket yet: leave the pre_shared_key extension out, as a browser does
	}
	spec, err := helloSpec(name, fetch)
	if err != nil {
		return nil, err
	}
	uc := utls.UClient(raw, cfg, utls.HelloCustom)
	if err := uc.ApplyPreset(spec); err != nil {
		return nil, err
	}
	return uc, nil
}

// helloSpec builds a fresh spec for one connection: the extension objects are
// stateful, and the GREASE values and extension order are drawn anew each time.
// With fetch, the hello is the profile's fetch hello: ALPN h2, http/1.1 and
// ALPS for h2, as the browser sends for a fetch (only for FetchHello profiles).
func helloSpec(name string, fetch bool) (*utls.ClientHelloSpec, error) {
	var spec *utls.ClientHelloSpec
	if name == FingerprintChrome {
		src := chromeHello
		if fetch {
			src = chromeFetchHello
		}
		s, err := capturedSpec(src)
		if err != nil {
			return nil, err
		}
		spec = s
	} else {
		id, ok := presets[name]
		if !ok {
			return nil, fmt.Errorf("unknown tls_fingerprint %q", name)
		}
		s, err := utls.UTLSIdToSpec(id) // already shuffled where the browser shuffles
		if err != nil {
			return nil, err
		}
		spec = &s
	}
	exts := spec.Extensions[:0:0]
	for _, e := range spec.Extensions {
		switch x := e.(type) {
		case *utls.ALPNExtension:
			if fetch {
				x.AlpnProtocols = []string{"h2", "http/1.1"}
			} else {
				x.AlpnProtocols = []string{"http/1.1"}
			}
		case *utls.ApplicationSettingsExtension:
			if !fetch {
				continue // ALPS is only offered together with h2
			}
			x.SupportedProtocols = []string{"h2"}
		case *utls.ApplicationSettingsExtensionNew:
			if !fetch {
				continue
			}
			x.SupportedProtocols = []string{"h2"}
		}
		exts = append(exts, e)
	}
	// A browser that has a ticket adds the pre_shared_key extension, always last;
	// the library leaves it out until a ticket is cached. pre_shared_key without
	// psk_key_exchange_modes is illegal (RFC 8446 4.2.9) and OpenSSL, so nginx,
	// aborts the handshake ("missing extension"): the library's Firefox preset
	// has no modes extension, so it does not resume.
	hasPSK, hasModes := false, false
	for _, e := range exts {
		switch e.(type) {
		case utls.PreSharedKeyExtension:
			hasPSK = true
		case *utls.PSKKeyExchangeModesExtension:
			hasModes = true
		}
	}
	if !hasPSK && hasModes {
		exts = append(exts, &utls.UtlsPreSharedKeyExtension{})
	}
	spec.Extensions = exts
	return spec, nil
}

// capturedSpec turns a captured hello (hex of the TLS record) into a spec that
// keeps everything per-connection random as the browser does. The library's
// fingerprinter copies the extensions; what it would freeze is redone here:
//   - server_name: the sample's name is cleared so the configured one is used;
//   - GREASE in signature_algorithms: the library does not GREASE that list, so
//     a fresh value is drawn (Chrome's is independent of its other GREASE values);
//   - GREASE ECH: a new extension with the four payload sizes and the cipher
//     suite Chrome uses, so the config id and encapsulated key are fresh;
//   - the order: shuffled as Chrome does (GREASE first and last stay put).
//
// Extensions the library does not know (0xCA34, trust anchor IDs) are sent as
// captured.
func capturedSpec(hexRecord string) (*utls.ClientHelloSpec, error) {
	line := ""
	for _, l := range strings.Split(hexRecord, "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
			line = l
			break
		}
	}
	raw, err := hex.DecodeString(line)
	if err != nil {
		return nil, fmt.Errorf("captured hello: %w", err)
	}
	f := utls.Fingerprinter{AllowBluntMimicry: true}
	spec, err := f.RawClientHello(raw)
	if err != nil {
		return nil, fmt.Errorf("captured hello: %w", err)
	}
	for i, e := range spec.Extensions {
		switch x := e.(type) {
		case *utls.SNIExtension:
			x.ServerName = ""
		case *utls.SignatureAlgorithmsExtension:
			for j, a := range x.SupportedSignatureAlgorithms {
				if isGREASE(uint16(a)) {
					x.SupportedSignatureAlgorithms[j] = utls.SignatureScheme(randomGREASE())
				}
			}
		case *utls.GREASEEncryptedClientHelloExtension:
			spec.Extensions[i] = &utls.GREASEEncryptedClientHelloExtension{
				CandidateCipherSuites: []utls.HPKESymmetricCipherSuite{{KdfId: dicttls.HKDF_SHA256, AeadId: dicttls.AEAD_AES_128_GCM}},
				CandidatePayloadLens:  []uint16{128, 160, 192, 224}, // 144-240 bytes with the tag, as captured
			}
		}
	}
	spec.Extensions = utls.ShuffleChromeTLSExtensions(spec.Extensions)
	return spec, nil
}

func isGREASE(v uint16) bool { return v&0x0f0f == 0x0a0a && v>>8 == v&0xff }

func randomGREASE() uint16 {
	var b [1]byte
	_, _ = rand.Read(b[:])
	n := uint16(b[0]&0x0f)<<4 | 0x0a
	return n<<8 | n
}
