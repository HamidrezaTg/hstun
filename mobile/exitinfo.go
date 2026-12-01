package mobile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

// exitInfoURL answers a GET with JSON {"success", "ip", "country", "country_code"} about the caller's address. It is a
// variable so the tests can point it at a local server.
var exitInfoURL = "https://ipwho.is/?fields=success,ip,country,country_code"

// ExitInfo is ExitIP plus the country of the exit's address: one HTTPS request through the running tunnel to
// ipwho.is (10 s), only when the app calls it (the user tapped, or turned "show the exit after connecting" on). It
// returns JSON {"ip", "country", "code"} (code is the ISO 3166 two-letter code, upper case; country and code are ""
// when the lookup gave none). When ipwho.is fails it falls back to the plain ExitIP lookup, so the answer then has an
// ip only. It returns an error when both fail or no tunnel runs.
func ExitInfo() (string, error) {
	mu.Lock()
	in := cur
	mu.Unlock()
	if in == nil {
		return "", errors.New("not connected")
	}
	dial := func(ctx context.Context, addr string) (net.Conn, error) { return in.up.Dial(ctx, addr) }
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if out, err := exitInfoVia(ctx, dial, exitInfoURL); err == nil {
		return out, nil
	}
	ip, err := exitIPVia(ctx, dial, exitIPURL)
	if err != nil {
		return "", err
	}
	b, _ := json.Marshal(map[string]string{"ip": ip, "country": "", "code": ""})
	return string(b), nil
}

func exitInfoVia(ctx context.Context, dial func(context.Context, string) (net.Conn, error), url string) (string, error) {
	tr := &http.Transport{
		DialContext:       func(ctx context.Context, _, addr string) (net.Conn, error) { return dial(ctx, addr) },
		DisableKeepAlives: true,
		ForceAttemptHTTP2: false,
	}
	defer tr.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	resp, err := (&http.Client{Transport: tr}).Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("exit info lookup: HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 2048))
	if err != nil {
		return "", err
	}
	return parseExitInfo(b)
}

// parseExitInfo checks the lookup's answer and keeps only what the app shows; anything odd is dropped, not shown.
func parseExitInfo(b []byte) (string, error) {
	var r struct {
		Success *bool  `json:"success"`
		IP      string `json:"ip"`
		Country string `json:"country"`
		Code    string `json:"country_code"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return "", errors.New("exit info lookup: not JSON")
	}
	if (r.Success != nil && !*r.Success) || net.ParseIP(strings.TrimSpace(r.IP)) == nil {
		return "", errors.New("exit info lookup: no usable answer")
	}
	code := strings.ToUpper(strings.TrimSpace(r.Code))
	if len(code) != 2 || code[0] < 'A' || code[0] > 'Z' || code[1] < 'A' || code[1] > 'Z' {
		code = ""
	}
	country := strings.TrimSpace(r.Country)
	if len(country) > 64 {
		country = country[:64]
	}
	out, _ := json.Marshal(map[string]string{"ip": strings.TrimSpace(r.IP), "country": country, "code": code})
	return string(out), nil
}
