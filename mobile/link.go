package mobile

import (
	"encoding/json"

	"hstun/internal/xlink"
)

// ParseLink checks a share link (vless://, vmess://, trojan://, ss://) or one 3x-ui JSON entry and returns
// what it says as JSON, without the secret: {"name", "protocol" (vless, vmess, trojan, shadowsocks), "address",
// "port", "transport" (tcp, ws, grpc, httpupgrade, xhttp, kcp), "security" (none, tls, reality)}. It returns an
// error for what the embedded core cannot run (Hysteria, TUIC, WireGuard, plugins, other transports): the app
// keeps such an entry greyed out.
func ParseLink(link string) (string, error) {
	_, m, err := xlink.ToOutbound(link)
	if err != nil {
		return "", err
	}
	b, _ := json.Marshal(m)
	return string(b), nil
}
