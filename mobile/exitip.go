package mobile

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

// exitIPURL answers a GET with the caller's public IP as plain text. It is a
// variable so the tests can point it at a local server.
var exitIPURL = "https://api.ipify.org"

// ExitIP looks up the public IP the internet sees for this tunnel: one HTTPS
// request through the running tunnel (the exit dials the endpoint and resolves
// its name), timeout 10 s. Nothing is sent unless the app calls this, which
// it does only when the user asks.
func ExitIP() (string, error) {
	mu.Lock()
	in := cur
	mu.Unlock()
	if in == nil {
		return "", errors.New("not connected")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return exitIPVia(ctx, func(ctx context.Context, addr string) (net.Conn, error) { return in.up.Dial(ctx, addr) }, exitIPURL)
}

func exitIPVia(ctx context.Context, dial func(context.Context, string) (net.Conn, error), url string) (string, error) {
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
		return "", fmt.Errorf("exit IP lookup: HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 128))
	if err != nil {
		return "", err
	}
	ip := strings.TrimSpace(string(b))
	if net.ParseIP(ip) == nil {
		return "", errors.New("exit IP lookup: the answer is not an IP address")
	}
	return ip, nil
}
