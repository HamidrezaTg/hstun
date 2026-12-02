package diag

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"
)

// MaxASNAnswer bounds what LookupASN reads.
const maxASNAnswer = 4 << 10

func httpURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("the address must be an http or https URL")
	}
	return u, nil
}

func noURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

// Post sends a report (JSON, at most MaxReport) to rawURL: through dial when it is not nil (the tunnel), else direct. 15 s at most.
// The URL, which can hold a token, is never in an error. userAgent is "PTunnel/<v>" in the apps and "hstun-agent/<v>" in the agent.
func Post(ctx context.Context, dial func(context.Context, string) (net.Conn, error), rawURL, body, userAgent string) (status int, err error) {
	if len(body) > MaxReport {
		return 0, fmt.Errorf("the report is larger than %d bytes", MaxReport)
	}
	u, err := httpURL(rawURL)
	if err != nil {
		return 0, err
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DisableKeepAlives = true
	if dial != nil {
		tr = &http.Transport{DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) { return dial(ctx, addr) }, DisableKeepAlives: true}
	}
	defer tr.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), strings.NewReader(body))
	if err != nil {
		return 0, errors.New("bad address")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", userAgent)
	resp, err := (&http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
	if err != nil {
		return 0, noURL(err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode/100 != 2 {
		return resp.StatusCode, fmt.Errorf("the server answered HTTP %d", resp.StatusCode)
	}
	return resp.StatusCode, nil
}

// ASN is the answer of a subscription's /asn.
type ASN struct {
	ASN int64  `json:"asn"`
	Org string `json:"org"`
	CC  string `json:"cc"`
}

// LookupASN asks the subscription's server (the subscription URL plus "/asn") which network this connection comes from. It goes
// direct, outside any tunnel (control keeps the socket out of a VPN on devices), because the answer is about the host's own network;
// no third-party service is ever asked. 10 s at most.
func LookupASN(ctx context.Context, control func(string, string, syscall.RawConn) error, resolver *net.Resolver, rawURL, userAgent string) (ASN, error) {
	u, err := httpURL(rawURL)
	if err != nil {
		return ASN{}, err
	}
	d := &net.Dialer{Timeout: 5 * time.Second, Control: control, Resolver: resolver}
	tr := &http.Transport{DialContext: d.DialContext, DisableKeepAlives: true, TLSHandshakeTimeout: 5 * time.Second}
	defer tr.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return ASN{}, errors.New("bad address")
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := (&http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
	if err != nil {
		return ASN{}, noURL(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ASN{}, fmt.Errorf("the server answered HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxASNAnswer))
	if err != nil {
		return ASN{}, err
	}
	var a ASN
	if err := json.Unmarshal(b, &a); err != nil || a.ASN <= 0 {
		return ASN{}, errors.New("no ASN in the answer")
	}
	if len(a.Org) > 120 {
		a.Org = a.Org[:120]
	}
	a.CC = strings.ToUpper(strings.TrimSpace(a.CC))
	return a, nil
}
