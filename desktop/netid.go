package desktop

import (
	"crypto/sha256"
	"encoding/hex"
)

// NetworkID names the network the computer is on, for the app to store per-network results (clean Cloudflare addresses differ
// between ISPs): "gw:<8 hex of a hash of the default gateway's address>", or "default" when it cannot be found. The address itself
// is never returned.
func NetworkID() string {
	gw := defaultGateway()
	if gw == "" {
		return "default"
	}
	h := sha256.Sum256([]byte("ptunnel-net\x00" + gw))
	return "gw:" + hex.EncodeToString(h[:4])
}
