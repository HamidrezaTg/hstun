// Package pair reads and writes the codes that tell an entry how to reach an
// exit: "hstun-join:" (everything but the secret) and "hstun-pair:" (with the
// secret). The format is the one install.sh writes: base64 of key=value
// lines, each ending in a newline, in this order: server, carrier, ws_path,
// http_path, tls, spki, then secret for a pair code.
package pair

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"

	"hstun/internal/auth"
)

const (
	PrefixPair = "hstun-pair:"
	PrefixJoin = "hstun-join:"
	// PrefixLine starts a share line: hstun://<body of a pair code>#<url-encoded name>.
	// It is how a subscription lists one exit; the app accepts it wherever it accepts a pair code.
	PrefixLine = "hstun://"
)

// Code is a decoded pair or join code.
type Code struct {
	Server   string // host:port of the exit
	Carrier  string // ws, http, chunk or auto
	WSPath   string
	HTTPPath string
	TLS      string // system (CA certificate) or spki (pinned key)
	SPKI     string // hex sha256 of the exit's public key, with TLS = spki
	Secret   string // hex key; empty in a join code
	User     string // hex user token (hstun-ctl user add); the secret is then that user's key
	// HelloKey (64 hex characters, optional) is the exit's per-master hello key: with it a per-user
	// client seals its token in the v3 hello (hstun-ctl user add puts it in the code).
	HelloKey string
	// Connect is a comma list of ip:port to dial instead of resolving Server (clean CDN edge
	// addresses, see hstun-ctl scan-edges); empty = resolve the name.
	Connect string
	// ECH (optional) turns on Encrypted Client Hello for this exit: "cloudflare" (the built-in key of
	// cloudflare-ech.com) or a base64 ECHConfigList. Old apps skip the field.
	ECH string
	// Name is the label of a share line (the fragment after #); empty for plain codes.
	Name string
}

// HasSecret reports whether the code carries the secret (a pair code).
func (c *Code) HasSecret() bool { return c.Secret != "" }

// Key returns the secret as bytes.
func (c *Code) Key() ([]byte, error) {
	k, err := hex.DecodeString(c.Secret)
	if err != nil || len(k) != auth.KeyLen {
		return nil, fmt.Errorf("pair: the secret must be %d hex bytes", auth.KeyLen)
	}
	return k, nil
}

// Parse decodes a code. Whitespace around it (a copied line, a QR payload
// with a newline) is ignored; unknown keys are skipped for forward compatibility.
func Parse(s string) (*Code, error) {
	s = strings.TrimSpace(s)
	var raw, name string
	switch {
	case strings.HasPrefix(s, PrefixLine):
		// A share line carries the body of a pair code (with a secret).
		raw = s[len(PrefixLine):]
		if i := strings.IndexByte(raw, '#'); i >= 0 {
			name = unescapeName(raw[i+1:])
			raw = raw[:i]
		}
		s = PrefixPair + raw
	case strings.HasPrefix(s, PrefixPair):
		raw = s[len(PrefixPair):]
	case strings.HasPrefix(s, PrefixJoin):
		raw = s[len(PrefixJoin):]
	default:
		return nil, errors.New("pair: not an hstun code (it must start with hstun-pair: or hstun-join:)")
	}
	b, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(raw), ""))
	if err != nil {
		return nil, errors.New("pair: the code is damaged (not valid base64)")
	}
	c := &Code{Name: name}
	for _, line := range strings.Split(string(b), "\n") {
		k, v, ok := strings.Cut(strings.TrimRight(line, "\r"), "=")
		if !ok {
			continue
		}
		switch k {
		case "server":
			c.Server = v
		case "carrier":
			c.Carrier = v
		case "ws_path":
			c.WSPath = v
		case "http_path":
			c.HTTPPath = v
		case "tls":
			c.TLS = v
		case "spki":
			c.SPKI = v
		case "secret":
			c.Secret = v
		case "user":
			c.User = v
		case "hello_key":
			c.HelloKey = v
		case "connect":
			c.Connect = v
		case "ech":
			c.ECH = v
		}
	}
	if strings.HasPrefix(s, PrefixPair) && c.Secret == "" {
		return nil, errors.New("pair: a pair code without a secret")
	}
	return c, c.Validate()
}

func unescapeName(s string) string {
	if n, err := url.PathUnescape(s); err == nil {
		return strings.TrimSpace(n)
	}
	return strings.TrimSpace(s)
}

// Line returns the share line of a pair code: hstun://<body>#<url-encoded name>.
// Join codes (no secret) have no line form and return an error.
func Line(code, name string) (string, error) {
	c, err := Parse(code)
	if err != nil {
		return "", err
	}
	if !c.HasSecret() {
		return "", errors.New("pair: a share line needs a pair code with a secret")
	}
	body := strings.Join(strings.Fields(strings.TrimSpace(code)), "")
	for _, p := range []string{PrefixPair, PrefixLine} {
		body = strings.TrimPrefix(body, p)
	}
	if i := strings.IndexByte(body, '#'); i >= 0 {
		body = body[:i]
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return PrefixLine + body, nil
	}
	return PrefixLine + body + "#" + url.PathEscape(name), nil
}

// Validate checks every field the way the installer and the client would.
func (c *Code) Validate() error {
	if _, _, err := net.SplitHostPort(c.Server); err != nil || c.Server == "" {
		return fmt.Errorf("pair: server %q is not host:port", c.Server)
	}
	switch c.Carrier {
	case "", "ws", "http", "chunk", "auto":
	default:
		return fmt.Errorf("pair: unknown carrier %q", c.Carrier)
	}
	switch c.TLS {
	case "", "system":
	case "spki":
		if b, err := hex.DecodeString(c.SPKI); err != nil || len(b) != 32 {
			return errors.New("pair: tls = spki needs a 64-character hex spki")
		}
	default:
		return fmt.Errorf("pair: tls must be system or spki, got %q", c.TLS)
	}
	if c.ECH != "" && c.ECH != "cloudflare" {
		b, err := base64.StdEncoding.DecodeString(c.ECH)
		if err != nil {
			b, err = base64.RawStdEncoding.DecodeString(c.ECH)
		}
		if err != nil || len(b) < 8 || len(b) > 4096 {
			return errors.New("pair: ech must be cloudflare or a base64 ECHConfigList")
		}
	}
	for _, p := range []string{c.WSPath, c.HTTPPath} {
		if p != "" && !strings.HasPrefix(p, "/") {
			return fmt.Errorf("pair: path %q must start with /", p)
		}
	}
	if c.Secret != "" {
		if _, err := c.Key(); err != nil {
			return err
		}
	}
	if c.User != "" {
		if _, err := auth.ParseUserTokenHex(c.User); err != nil {
			return fmt.Errorf("pair: user: %w", err)
		}
	}
	if c.HelloKey != "" {
		if _, err := auth.ParseHexKey(c.HelloKey); err != nil {
			return errors.New("pair: hello_key must be 64 hex characters")
		}
	}
	for _, a := range strings.Split(c.Connect, ",") {
		if a = strings.TrimSpace(a); a == "" {
			continue
		}
		if _, _, err := net.SplitHostPort(a); err != nil {
			return fmt.Errorf("pair: connect %q is not ip:port", a)
		}
	}
	return nil
}

// String encodes the code: a pair code when it has a secret, else a join code.
func (c *Code) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "server=%s\ncarrier=%s\nws_path=%s\nhttp_path=%s\ntls=%s\nspki=%s\n", c.Server, c.Carrier, c.WSPath, c.HTTPPath, c.TLS, c.SPKI)
	prefix := PrefixJoin
	if c.Secret != "" {
		fmt.Fprintf(&b, "secret=%s\n", c.Secret)
		prefix = PrefixPair
	}
	if c.User != "" {
		fmt.Fprintf(&b, "user=%s\n", c.User)
	}
	if c.HelloKey != "" {
		fmt.Fprintf(&b, "hello_key=%s\n", c.HelloKey)
	}
	if c.Connect != "" {
		fmt.Fprintf(&b, "connect=%s\n", c.Connect)
	}
	if c.ECH != "" {
		fmt.Fprintf(&b, "ech=%s\n", c.ECH)
	}
	return prefix + base64.StdEncoding.EncodeToString([]byte(b.String()))
}

// GroupID names the exit and user a code belongs to: the same for every line of one user's subscription that
// reaches the same exit (whatever the carrier, server address or connect edges), different for another user or exit.
// It is a hash of the secret and the user token, 16 hex characters, so it can be stored and shown without leaking
// the secret. A join code (no secret) has none: "".
func (c *Code) GroupID() string {
	if c.Secret == "" {
		return ""
	}
	h := sha256.Sum256([]byte("hstun-group\x00" + strings.ToLower(c.Secret) + "\x00" + strings.ToLower(c.User)))
	return hex.EncodeToString(h[:8])
}

// Join returns the code without the secret.
func (c *Code) Join() string {
	d := *c
	d.Secret, d.HelloKey = "", ""
	return d.String()
}
