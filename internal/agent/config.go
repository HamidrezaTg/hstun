// Package agent is the subscription-driven entry of `hstun client`: it fetches a subscription, groups its hstun lines into servers
// with paths (internal/paths), runs the best path with a client.Client and fails over to the next one, measures pings and speeds,
// verifies Cloudflare edges (internal/edgecheck) and sends the diagnostics report (internal/diag). It is the Go counterpart of the
// PTunnel app's data layer; docs/agent.md describes it.
package agent

import (
	"fmt"
	"strings"

	"hstun/internal/config"
	"hstun/internal/pair"
	"hstun/internal/paths"
)

// defaultConns is what a config that never set conns has (config.DefaultClient); the agent then uses the app's numbers.
const defaultConns = 4

// ConfigFor is the client config that runs path p: base (the local file: tuning, fingerprint, padding, forwards, socks) with the
// exit's side taken from the path's line. connect, when not empty, replaces the line's own edges (the verified list of the network).
func ConfigFor(base *config.ClientFile, p paths.Path, connect []string) (*config.ClientFile, error) {
	c, err := pair.Parse(p.Raw)
	if err != nil {
		return nil, err
	}
	if !c.HasSecret() {
		return nil, fmt.Errorf("path %s: the line has no secret", p.Name)
	}
	key, err := c.Key()
	if err != nil {
		return nil, err
	}
	f := *base
	cl := &f.Client
	cl.Server, cl.SecretFile, cl.Secret = c.Server, "", key
	cl.UserToken, cl.HelloKey = c.User, c.HelloKey
	cl.Subscription = "" // the per-path config is a plain entry config
	cl.Carrier = c.Carrier
	if cl.Carrier == "" {
		cl.Carrier = "ws"
	}
	if c.WSPath != "" {
		cl.WSPath = c.WSPath
	}
	if c.HTTPPath != "" {
		cl.HTTPPath = c.HTTPPath
	}
	cl.TLSVerify, cl.SPKISHA256, cl.CAFile = "system", c.SPKI, ""
	if c.TLS == "spki" {
		cl.TLSVerify = "spki"
	}
	cl.TLSECH = c.ECH
	cl.SNI, cl.AutoOrder = "", nil
	edges := connect
	if len(edges) == 0 {
		edges = p.Connect
	}
	cl.Connect = config.AddrList(append([]string(nil), edges...))
	if cl.Conns == defaultConns {
		cl.Conns = 2
		if cl.Carrier == "chunk" {
			cl.Conns = 1
		}
	}
	if err := f.Validate(); err != nil {
		return nil, fmt.Errorf("path %s: %w", p.Name, err)
	}
	return &f, nil
}

// pathKey is what paths with the same server and carrier share: one edge check serves them all.
func pathKey(p paths.Path) string { return strings.ToLower(p.Server) + "|" + p.Carrier }
