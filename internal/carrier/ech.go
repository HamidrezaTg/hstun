package carrier

import (
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
)

// ECH (Encrypted Client Hello) hides the real server name from the network: the
// hello that crosses the border names only the provider's public name
// (cloudflare-ech.com for Cloudflare) and carries the real name encrypted. The
// SNI blocklist of the Iranian firewall then cannot read, and so cannot list, the
// hostname of a tunnel behind Cloudflare.
//
// The client needs the provider's key (an ECHConfigList). Browsers fetch it from a
// DNS HTTPS record, and that lookup is what the firewall blocks in Iran, so here the
// key is carried in the configuration instead (tls_ech, or the ech= field of a pair
// code). Cloudflare's key is public, the same for every free zone and stable for
// months. If it is out of date the server answers the handshake with a new one
// (retry_configs); dialTLS takes it and redials once.
//
// The ECH handshake uses Go's own TLS client: the vendored uTLS has only GREASE ECH.
// Its hello therefore looks like Go's, not like Chrome's, apart from the ECH
// extension; fingerprint blocking of Go hellos is not reported in Iran (MahsaNet
// 2026-11), and the outer name and the extension are what the network sees.

// CloudflareECH is the ECHConfigList Cloudflare advertises for the public name
// cloudflare-ech.com (HPKE X25519 / HKDF-SHA256 / AES-128-GCM), the same for every
// proxied hostname. Read from the HTTPS record of a proxied name on 2026-12-30.
const CloudflareECH = "AEX+DQBBQQAgACDzD130aZ1fCYSMTWxKq9r4rV47KYyOyGl5OEvuBxFvQAAEAAEAAQASY2xvdWRmbGFyZS1lY2guY29tAAA="

// ECHKeys is the ECHConfigList in use, shared by every dial of a client so that a
// key learned from retry_configs is kept for the next connections.
type ECHKeys struct {
	list atomic.Pointer[[]byte]
}

// ParseECH turns the tls_ech setting into keys: "" is no ECH, "cloudflare" is the
// built-in Cloudflare key, anything else is a base64 ECHConfigList.
func ParseECH(s string) (*ECHKeys, error) {
	s = strings.TrimSpace(s)
	switch s {
	case "":
		return nil, nil
	case "cloudflare":
		s = CloudflareECH
	}
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		if b, err = base64.RawStdEncoding.DecodeString(s); err != nil {
			return nil, errors.New("tls_ech must be \"cloudflare\" or a base64 ECHConfigList")
		}
	}
	if len(b) < 8 || len(b) > 4096 {
		return nil, errors.New("tls_ech: the ECHConfigList has an odd size")
	}
	k := &ECHKeys{}
	k.list.Store(&b)
	return k, nil
}

// ValidECH reports whether s is an acceptable tls_ech setting.
func ValidECH(s string) error {
	_, err := ParseECH(s)
	return err
}

// Get returns the current ECHConfigList (nil for no keys).
func (k *ECHKeys) Get() []byte {
	if k == nil {
		return nil
	}
	if p := k.list.Load(); p != nil {
		return *p
	}
	return nil
}

// set replaces the keys with the ones a server sent as retry_configs.
func (k *ECHKeys) set(list []byte) {
	if k != nil && len(list) > 0 {
		l := append([]byte(nil), list...)
		k.list.Store(&l)
	}
}

// retryList returns the retry_configs of an ECH rejection, or nil.
func retryList(err error) []byte {
	var rej *tls.ECHRejectionError
	if errors.As(err, &rej) {
		return rej.RetryConfigList
	}
	return nil
}

func echError(err error) error { return fmt.Errorf("ech: %w", err) }
