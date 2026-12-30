package agent

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net/http"
	"time"
)

// PinnedClient returns an HTTP client that trusts exactly the certificate whose public key hashes to spki (the agent's self-signed one).
func PinnedClient(spki string, timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, Transport: &http.Transport{
		TLSClientConfig: &tls.Config{
			MinVersion:         tls.VersionTLS13,
			InsecureSkipVerify: true, // the chain is replaced by the pin below
			VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
				if len(raw) == 0 {
					return errors.New("no certificate")
				}
				c, err := x509.ParseCertificate(raw[0])
				if err != nil {
					return err
				}
				if SPKIPin(c) != spki {
					return errors.New("the agent's certificate does not match its pin")
				}
				return nil
			},
		},
		MaxIdleConnsPerHost: 2, IdleConnTimeout: 30 * time.Second,
	}}
}
