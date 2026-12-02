package mobile

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"time"
)

// realPoolHooks are the pool's hooks for real servers. A member runs as an upstream of its own (an hstun client without a
// listener, or an Xray core without a fixed port); its health probe is one HTTP GET through it to the ping page, which is what
// the Xray profiles' ping does and also proves the exit can reach the internet (an Xray core reports "running" even when its
// server is dead, so only a request tells).
func realPoolHooks(outer *profile, prot Protector, log *slog.Logger) poolHooks {
	return poolHooks{
		open: func(ms *poolMemberSpec) (upstream, error) { return openMemberUpstream(outer, ms, prot, log) },
		probe: func(ctx context.Context, ms *poolMemberSpec, up upstream, wantExit bool) (probeResult, error) {
			return probeMember(ctx, memberPingURL(ms), up.Dial, wantExit)
		},
	}
}

// memberProfile parses a member's profile and gives it the pool's bootstrap resolvers when it names none.
func memberProfile(outer *profile, ms *poolMemberSpec) (*profile, error) {
	p, err := parseProfile(string(ms.Profile))
	if err != nil {
		return nil, err
	}
	if len(p.BootstrapDNS) == 0 && outer != nil {
		p.BootstrapDNS = outer.BootstrapDNS
	}
	return ephemeral(p), nil // a member never listens on a port
}

func openMemberUpstream(outer *profile, ms *poolMemberSpec, prot Protector, log *slog.Logger) (upstream, error) {
	p, err := memberProfile(outer, ms)
	if err != nil {
		return nil, err
	}
	return openProfileUpstream(p, prot, log)
}

// openProfileUpstream starts the upstream of one profile (no Run yet).
func openProfileUpstream(p *profile, prot Protector, log *slog.Logger) (upstream, error) {
	if p.isXray() {
		return newXrayUpstream(p, prot, log)
	}
	cfg, err := buildClientConfig(p)
	if err != nil {
		return nil, err
	}
	return newHstunUpstream(cfg, p, prot, log)
}

func memberPingURL(ms *poolMemberSpec) string {
	var p struct {
		PingURL string `json:"ping_url"`
	}
	_ = json.Unmarshal(ms.Profile, &p)
	return orStr(p.PingURL, xrayPingURL)
}

// dialClient is an HTTP client whose connections go through dial.
func dialClient(dial func(context.Context, string) (net.Conn, error)) (*http.Client, func()) {
	tr := &http.Transport{
		DialContext:         func(ctx context.Context, _, addr string) (net.Conn, error) { return dial(ctx, addr) },
		TLSClientConfig:     xrayTLS,
		MaxIdleConnsPerHost: 1,
		ForceAttemptHTTP2:   false,
		TLSHandshakeTimeout: xrayPingTimeout,
	}
	return &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, tr.CloseIdleConnections
}

// probeMember fetches the ping page through dial and times it; with wantExit it first asks the exit-info service (one request
// that does both: it proves the path and tells the exit's address), falling back to the plain ping when that fails.
func probeMember(ctx context.Context, pingURL string, dial func(context.Context, string) (net.Conn, error), wantExit bool) (probeResult, error) {
	if wantExit {
		ectx, cancel := context.WithTimeout(ctx, 6*time.Second)
		t0 := time.Now()
		out, err := exitInfoVia(ectx, dial, exitInfoURL)
		cancel()
		if err == nil {
			var r struct{ IP, Country, Code string }
			if json.Unmarshal([]byte(out), &r) == nil && r.IP != "" {
				return probeResult{Ms: float64(time.Since(t0).Microseconds()) / 1000,
					Exit: &exitInfo{IP: r.IP, Country: r.Country, Code: r.Code, At: time.Now()}}, nil
			}
		}
		if ctx.Err() != nil {
			return probeResult{}, ctx.Err()
		}
	}
	hc, done := dialClient(dial)
	defer done()
	// warmPing: the same figure the server list shows (a request on an open connection), not the handshakes
	ok, err := warmPing(ctx, hc, pingURL, 1)
	if len(ok) == 0 {
		if err == nil {
			err = ctx.Err()
		}
		return probeResult{}, err
	}
	return probeResult{Ms: ok[0]}, nil
}

// ExitInfoFor finds the exit address and country of one profile without a running tunnel: it starts the profile's server
// connection of its own (like Latency does), asks the exit-info service through it and stops it. An hstun client needs a moment
// to get its session, so the request is retried for up to 20 s. It returns JSON {"ip", "country", "code"} or {"error"}. It
// sends no tunnel traffic of the user, so it is safe to run for many profiles in parallel (the app limits how many); an Xray
// profile's core also protects its sockets with prot.
func ExitInfoFor(profileJSON string, prot Protector) string {
	return exitInfoFor(profileJSON, prot, 20*time.Second)
}

func exitInfoFor(profileJSON string, prot Protector, budget time.Duration) string {
	p, err := parseProfile(profileJSON)
	if err != nil {
		return errJSON(err)
	}
	up, err := openProfileUpstream(ephemeral(p), prot, logger())
	if err != nil {
		return errJSON(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); up.Run(ctx) }()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		}
	}()
	var lastErr error
	for ctx.Err() == nil {
		rctx, rc := context.WithTimeout(ctx, 8*time.Second)
		out, err := exitInfoVia(rctx, up.Dial, exitInfoURL)
		if err != nil {
			// fall back to the plain address
			var ip string
			if ip, err = exitIPVia(rctx, up.Dial, exitIPURL); err == nil {
				b, _ := json.Marshal(map[string]string{"ip": ip, "country": "", "code": ""})
				out = string(b)
			}
		}
		rc()
		if err == nil {
			return out
		}
		lastErr = err
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
	}
	if lastErr == nil {
		lastErr = errors.New("no answer")
	}
	return errJSON(lastErr)
}
