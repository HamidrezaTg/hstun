package agent

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// Config is /etc/hstun-node-agent/agent.toml.
type Config struct {
	Listen    string   `toml:"listen"`     // host:port the panel connects to
	Advertise string   `toml:"advertise"`  // host:port written into the join string (default: listen)
	TokenFile string   `toml:"token_file"` // 0600, one line
	CertFile  string   `toml:"cert_file"`
	KeyFile   string   `toml:"key_file"`
	Allow     []string `toml:"allow"` // optional source addresses or CIDRs the panel connects from; empty = any
	CtlBin    string   `toml:"hstun_ctl"`
	EtcDir    string   `toml:"etc_dir"`
}

// DefaultDir is where `hstun node-agent init` writes its files.
const DefaultDir = "/etc/hstun-node-agent"

// LoadConfig reads and checks the file.
func LoadConfig(path string) (*Config, error) {
	var c Config
	if _, err := toml.DecodeFile(path, &c); err != nil {
		return nil, err
	}
	dir := filepath.Dir(path)
	if c.TokenFile == "" {
		c.TokenFile = filepath.Join(dir, "token")
	}
	if c.CertFile == "" {
		c.CertFile = filepath.Join(dir, "cert.pem")
	}
	if c.KeyFile == "" {
		c.KeyFile = filepath.Join(dir, "key.pem")
	}
	if c.CtlBin == "" {
		c.CtlBin = "hstun-ctl"
	}
	if c.EtcDir == "" {
		c.EtcDir = "/etc"
	}
	if _, _, err := net.SplitHostPort(c.Listen); err != nil {
		return nil, fmt.Errorf("listen %q: %w", c.Listen, err)
	}
	for _, a := range c.Allow {
		if _, err := parseAllow(a); err != nil {
			return nil, fmt.Errorf("allow %q: %w", a, err)
		}
	}
	return &c, nil
}

func parseAllow(s string) (*net.IPNet, error) {
	if strings.Contains(s, "/") {
		_, n, err := net.ParseCIDR(s)
		return n, err
	}
	ip := net.ParseIP(s)
	if ip == nil {
		return nil, errors.New("not an IP address or CIDR")
	}
	bits := 32
	if ip.To4() == nil {
		bits = 128
	}
	return &net.IPNet{IP: ip, Mask: net.CIDRMask(bits, bits)}, nil
}

// Join is what the panel needs to reach an agent.
type Join struct {
	V     int    `json:"v"`
	Addr  string `json:"addr"`  // host:port
	Token string `json:"token"` // bearer token
	SPKI  string `json:"spki"`  // base64 of SHA-256 of the certificate's public key
}

const joinPrefix = "hsub-node:"

// Encode returns the join string.
func (j Join) Encode() string {
	b, _ := json.Marshal(j)
	return joinPrefix + base64.RawURLEncoding.EncodeToString(b)
}

// ParseJoin reads a join string.
func ParseJoin(s string) (Join, error) {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, joinPrefix) {
		return Join{}, errors.New("not a join string (it starts with " + joinPrefix + ")")
	}
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(s, joinPrefix))
	if err != nil {
		return Join{}, errors.New("the join string is damaged")
	}
	var j Join
	if err := json.Unmarshal(b, &j); err != nil || j.V != 1 || j.Token == "" || j.SPKI == "" {
		return Join{}, errors.New("the join string is damaged")
	}
	if _, _, err := net.SplitHostPort(j.Addr); err != nil {
		return Join{}, errors.New("the join string has no valid address")
	}
	return j, nil
}

// SPKIPin is the pin of a certificate: base64 of the SHA-256 of its public key.
func SPKIPin(cert *x509.Certificate) string {
	h := sha256.Sum256(cert.RawSubjectPublicKeyInfo)
	return base64.StdEncoding.EncodeToString(h[:])
}

// NewToken returns a random token.
func NewToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// SelfSigned makes a certificate and key for host (a name or an IP) valid for ten years.
func SelfSigned(host string) (certPEM, keyPEM []byte, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	tpl := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: "hstun-node-agent"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(10, 0, 0),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	if ip := net.ParseIP(host); ip != nil {
		tpl.IPAddresses = []net.IP{ip}
	} else if host != "" {
		tpl.DNSNames = []string{host}
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	kb, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb}), nil
}

// InitOptions are the flags of `hstun node-agent init`.
type InitOptions struct {
	Dir       string
	Listen    string
	Advertise string
	Allow     []string
	Force     bool
}

// Init writes the config, certificate, key and token (all private) and returns the join string. It refuses to overwrite.
func Init(o InitOptions) (string, error) {
	if o.Dir == "" {
		o.Dir = DefaultDir
	}
	host, _, err := net.SplitHostPort(o.Listen)
	if err != nil {
		return "", fmt.Errorf("--listen wants HOST:PORT: %w", err)
	}
	adv := o.Advertise
	if adv == "" {
		adv = o.Listen
	}
	ah, _, err := net.SplitHostPort(adv)
	if err != nil {
		return "", fmt.Errorf("--advertise wants HOST:PORT: %w", err)
	}
	for _, a := range o.Allow {
		if _, err := parseAllow(a); err != nil {
			return "", fmt.Errorf("--allow %q: %w", a, err)
		}
	}
	cfgPath := filepath.Join(o.Dir, "agent.toml")
	if _, err := os.Stat(cfgPath); err == nil && !o.Force {
		return "", fmt.Errorf("%s exists: use `hstun node-agent show-join`, or --force to start over (the panel must then be given the new join string)", cfgPath)
	}
	if err := os.MkdirAll(o.Dir, 0o700); err != nil {
		return "", err
	}
	if err := os.Chmod(o.Dir, 0o700); err != nil {
		return "", err
	}
	certName := ah
	if ip := net.ParseIP(host); ip != nil && ah == "" {
		certName = host
	}
	cert, key, err := SelfSigned(certName)
	if err != nil {
		return "", err
	}
	tok, err := NewToken()
	if err != nil {
		return "", err
	}
	if err := writePrivate(filepath.Join(o.Dir, "cert.pem"), cert); err != nil {
		return "", err
	}
	if err := writePrivate(filepath.Join(o.Dir, "key.pem"), key); err != nil {
		return "", err
	}
	if err := writePrivate(filepath.Join(o.Dir, "token"), []byte(tok+"\n")); err != nil {
		return "", err
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "# hstun node agent. Edit, then: systemctl restart hstun-node-agent\nlisten = %q\n", o.Listen)
	if o.Advertise != "" {
		fmt.Fprintf(&sb, "advertise = %q\n", o.Advertise)
	}
	if len(o.Allow) > 0 {
		q := make([]string, len(o.Allow))
		for i, a := range o.Allow {
			q[i] = fmt.Sprintf("%q", a)
		}
		fmt.Fprintf(&sb, "allow = [%s]\n", strings.Join(q, ", "))
	}
	if err := writePrivate(cfgPath, []byte(sb.String())); err != nil {
		return "", err
	}
	return ShowJoin(cfgPath)
}

func writePrivate(path string, b []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ShowJoin builds the join string from the files `init` wrote. The string holds the token: private.
func ShowJoin(cfgPath string) (string, error) {
	c, err := LoadConfig(cfgPath)
	if err != nil {
		return "", err
	}
	tok, err := ReadToken(c.TokenFile)
	if err != nil {
		return "", err
	}
	cert, err := tls.LoadX509KeyPair(c.CertFile, c.KeyFile)
	if err != nil {
		return "", err
	}
	x, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		return "", err
	}
	adv := c.Advertise
	if adv == "" {
		adv = c.Listen
	}
	return Join{V: 1, Addr: adv, Token: tok, SPKI: SPKIPin(x)}.Encode(), nil
}

// ReadToken reads the token file and refuses one that others can read.
func ReadToken(path string) (string, error) {
	st, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if st.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("%s must be mode 0600", path)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	t := strings.TrimSpace(string(b))
	if len(t) < 32 {
		return "", fmt.Errorf("%s holds no token", path)
	}
	return t, nil
}

// RotateToken writes a new token; the old one stops working when the agent restarts. It returns the new join string.
func RotateToken(cfgPath string) (string, error) {
	c, err := LoadConfig(cfgPath)
	if err != nil {
		return "", err
	}
	tok, err := NewToken()
	if err != nil {
		return "", err
	}
	if err := writePrivate(c.TokenFile, []byte(tok+"\n")); err != nil {
		return "", err
	}
	return ShowJoin(cfgPath)
}
