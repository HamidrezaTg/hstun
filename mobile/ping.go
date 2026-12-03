package mobile

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net/http"
	"time"
)

// The ping page the pool's health probes fetch through a member (a variable so the tests can point it at a local
// server). pingTLS is the TLS config of those requests (nil = system roots); tests set it to trust a local server.
var (
	pingPageURL = "https://www.gstatic.com/generate_204"
	pingTLS     *tls.Config
)

const pingTimeout = 6 * time.Second

// warmPing fetches url once to open the connection through the tunnel (not counted), then times n requests on that
// kept-alive connection: the figure is the round trip through the server to the ping page, without the one-off TCP,
// TLS and transport handshakes of a new connection. It returns the good samples and the last error.
func warmPing(ctx context.Context, hc *http.Client, url string, n int) ([]float64, error) {
	if _, err := pingOnce(ctx, hc, url); err != nil {
		return nil, err
	}
	var ok []float64
	var lastErr error
	for range n {
		if ctx.Err() != nil {
			break
		}
		ms, err := pingOnce(ctx, hc, url)
		if err != nil {
			lastErr = err
			continue
		}
		ok = append(ok, ms)
	}
	return ok, lastErr
}

// ephemeral returns the profile without a local proxy: the short-lived clients of pool members and exit lookups
// need no fixed port or credentials.
func ephemeral(p *profile) *profile {
	q := *p
	q.ProxyListen, q.ProxyUser, q.ProxyPass = "", "", ""
	return &q
}

func pingOnce(ctx context.Context, hc *http.Client, url string) (float64, error) {
	ctx, cancel := context.WithTimeout(ctx, pingTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, err
	}
	t0 := time.Now()
	resp, err := hc.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 500 {
		return 0, fmt.Errorf("the ping page answered HTTP %d", resp.StatusCode)
	}
	return float64(time.Since(t0).Microseconds()) / 1000, nil
}
