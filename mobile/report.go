package mobile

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

// MaxReport is the largest diagnostics report ReportSend accepts (the app builds one that fits).
const MaxReport = 64 << 10

// maxASNAnswer bounds what ASNLookup reads.
const maxASNAnswer = 4 << 10

// ReportSend POSTs a diagnostics report (JSON, at most 64 KiB) to url: the subscription's URL plus "/report", which only a
// subscription whose responses carried "PTunnel-Report: 1" gets. When the tunnel is up the request goes through it (like FetchSub), else
// direct. It returns {"status": 200} or {"error"}; the URL, which can hold a token, is never in an error. 15 s at most.
func ReportSend(url, body string) string {
	if len(body) > MaxReport {
		return errJSON(fmt.Errorf("the report is larger than %d bytes", MaxReport))
	}
	mu.Lock()
	in := cur
	mu.Unlock()
	var dial func(context.Context, string) (net.Conn, error)
	if in != nil {
		dial = in.up.Dial
	}
	return doReport(context.Background(), dial, url, body)
}

func doReport(ctx context.Context, dial func(context.Context, string) (net.Conn, error), rawURL, body string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errJSON(errors.New("the address must be an http or https URL"))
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
		return errJSON(errors.New("bad address"))
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "PTunnel/"+version)
	resp, err := (&http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return errJSON(err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode/100 != 2 {
		return errJSON(fmt.Errorf("the server answered HTTP %d", resp.StatusCode))
	}
	b, _ := json.Marshal(map[string]int{"status": resp.StatusCode})
	return string(b)
}

// ASNLookup asks the subscription's server (url = the subscription URL plus "/asn", only for one whose responses carried
// "PTunnel-Report: 1") which network this connection comes from: {"asn": n, "org": "", "cc": ""}. It goes DIRECT, outside the tunnel
// (with prot the socket is kept out of the VPN), because the answer is about the device's own network; no third-party service is ever asked.
// Returns that JSON, or {"error"}. 10 s at most.
func ASNLookup(url string, prot Protector) string {
	control, resolver := dialHooks(&profile{}, prot)
	return doASN(context.Background(), control, resolver, url)
}

func doASN(ctx context.Context, control func(string, string, syscall.RawConn) error, resolver *net.Resolver, rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errJSON(errors.New("the address must be an http or https URL"))
	}
	d := &net.Dialer{Timeout: 5 * time.Second, Control: control, Resolver: resolver}
	tr := &http.Transport{DialContext: d.DialContext, DisableKeepAlives: true, TLSHandshakeTimeout: 5 * time.Second}
	defer tr.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return errJSON(errors.New("bad address"))
	}
	req.Header.Set("User-Agent", "PTunnel/"+version)
	resp, err := (&http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return errJSON(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errJSON(fmt.Errorf("the server answered HTTP %d", resp.StatusCode))
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxASNAnswer))
	if err != nil {
		return errJSON(err)
	}
	var a struct {
		ASN int64  `json:"asn"`
		Org string `json:"org"`
		CC  string `json:"cc"`
	}
	if err := json.Unmarshal(b, &a); err != nil || a.ASN <= 0 {
		return errJSON(errors.New("no ASN in the answer"))
	}
	if len(a.Org) > 120 {
		a.Org = a.Org[:120]
	}
	out, _ := json.Marshal(map[string]any{"asn": a.ASN, "org": a.Org, "cc": strings.ToUpper(strings.TrimSpace(a.CC))})
	return string(out)
}
