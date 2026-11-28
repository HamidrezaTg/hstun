package mobile

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"hstun/internal/client"
)

type instance struct {
	c      *client.Client
	stack  closer
	tunSt  func() map[string]int64
	cancel context.CancelFunc
	done   chan struct{}
	start  time.Time
}

type closer interface{ Close() }

// Start runs the tunnel for a profile. With tunFd >= 0 every TCP connection
// of the TUN device becomes a tunnel stream (VPN mode); with tunFd < 0 only
// the local proxy of the profile runs (proxy mode). A running tunnel is
// stopped first. prot may be nil only in proxy mode on a host without a VPN.
func Start(profileJSON string, tunFd int, prot Protector) error {
	Stop()
	cfg, p, err := buildConfig(profileJSON)
	if err != nil {
		return err
	}
	if tunFd < 0 && p.ProxyListen == "" {
		return errors.New("profile: neither a TUN device nor proxy_listen: nothing to serve")
	}
	log := logger()
	c, err := client.New(cfg, log)
	if err != nil {
		return err
	}
	control, resolver := dialHooks(p, prot)
	c.SetDialer(control, resolver)
	if err := c.Listen(); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	in := &instance{c: c, cancel: cancel, done: make(chan struct{}), start: time.Now()}
	if tunFd >= 0 {
		st, stats, err := startTUN(tunFd, p, c, log)
		if err != nil {
			cancel()
			return err
		}
		in.stack, in.tunSt = st, stats
	}
	go func() { defer close(in.done); c.Run(ctx) }()
	mu.Lock()
	cur = in
	mu.Unlock()
	log.Info("hstun started", "server", cfg.Client.Server, "carrier", cfg.Client.Carrier, "vpn", tunFd >= 0, "proxy", p.ProxyListen)
	return nil
}

// Stop ends the tunnel (it waits up to 5 s for the sessions to close).
func Stop() {
	mu.Lock()
	in := cur
	cur = nil
	mu.Unlock()
	if in == nil {
		return
	}
	if in.stack != nil {
		in.stack.Close()
	}
	in.cancel()
	select {
	case <-in.done:
	case <-time.After(5 * time.Second):
	}
}

// Running reports whether a tunnel is started.
func Running() bool {
	mu.Lock()
	defer mu.Unlock()
	return cur != nil
}

// Reconnect drops every session so they dial again now; call it when the
// device changes network.
func Reconnect() {
	mu.Lock()
	in := cur
	mu.Unlock()
	if in != nil {
		in.c.Reconnect()
	}
}

// Stats returns the state as JSON: running, carrier, sessions, streams,
// stream_errors, uptime_s and, in VPN mode, the TUN counters.
func Stats() string {
	mu.Lock()
	in := cur
	mu.Unlock()
	out := map[string]any{"running": in != nil}
	if in != nil {
		opened, failed := in.c.StreamCounts()
		out["carrier"] = in.c.Carrier()
		out["sessions"] = in.c.Sessions()
		out["streams"] = opened
		out["stream_errors"] = failed
		out["uptime_s"] = int64(time.Since(in.start).Seconds())
		if in.tunSt != nil {
			for k, v := range in.tunSt() {
				out[k] = v
			}
		}
	}
	b, _ := json.Marshal(out)
	return string(b)
}

// Probe measures the path to the exit for a profile (carrier, fingerprint,
// echo sizes, a short soak, speed) and returns the result as JSON. It does
// not need a running tunnel.
func Probe(profileJSON string, carrier string, prot Protector) string {
	cfg, p, err := buildConfig(profileJSON)
	if err != nil {
		b, _ := json.Marshal(map[string]string{"error": err.Error()})
		return string(b)
	}
	if carrier == "" {
		carrier = cfg.Client.Carrier
		if carrier == "auto" {
			carrier = "ws"
		}
	}
	control, resolver := dialHooks(p, prot)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	res := client.Probe(ctx, cfg, logger(), client.ProbeOptions{
		Carrier: carrier, Idle: 3 * time.Second, Soak: 5 * time.Second, BulkDown: 1 << 20, BulkUp: 512 << 10,
		Control: control, Resolver: resolver,
	})
	b, _ := json.Marshal(res)
	return string(b)
}
