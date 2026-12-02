package edgecheck

import (
	"crypto/sha256"
	"encoding/hex"
)

// NetworkID names the network the host is on: "gw:" + a hash of the default route's interface and gateway ("default" when none is
// found). It is never sent anywhere; reports carry only the kind ("other") and the ASN the subscription server answers.
func NetworkID() string {
	iface, gw := defaultRoute()
	return netKey(iface, gw)
}

func netKey(iface, gw string) string {
	if iface == "" && gw == "" {
		return "default"
	}
	h := sha256.Sum256([]byte("hstun-net\x00" + iface + "\x00" + gw))
	return "gw:" + hex.EncodeToString(h[:6])
}
