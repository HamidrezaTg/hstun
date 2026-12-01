// Package pair reads and writes the codes that tell an entry how to reach an
// exit: "hstun-join:" (everything but the secret) and "hstun-pair:" (with the
// secret). The format is the one install.sh writes: base64 of key=value
// lines, each ending in a newline, in this order: server, carrier, ws_path,
// http_path, tls, spki, then secret for a pair code.
package pair

import (
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"strings"

	"hstun/internal/auth"
)

const (
	PrefixPair = "hstun-pair:"
	PrefixJoin = "hstun-join:"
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
	var raw string
	switch {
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
	c := &Code{}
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
		}
	}
	if strings.HasPrefix(s, PrefixPair) && c.Secret == "" {
		return nil, errors.New("pair: a pair code without a secret")
	}
	return c, c.Validate()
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
	return prefix + base64.StdEncoding.EncodeToString([]byte(b.String()))
}

// Join returns the code without the secret.
func (c *Code) Join() string {
	d := *c
	d.Secret, d.HelloKey = "", ""
	return d.String()
}
