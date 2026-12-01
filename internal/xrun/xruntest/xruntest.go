// Package xruntest starts a local Xray server in the test's process, for tests of code that runs a client
// (package xrun, mobile, desktop).
package xruntest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"testing"

	"github.com/xtls/xray-core/core"
	"github.com/xtls/xray-core/infra/conf/serial"
)

// UUID is the user id of the VLESS and VMess servers.
const UUID = "5783a3e7-e373-51cd-8642-c83782b807c5"

// Server runs an Xray server with the given inbound (listening on 127.0.0.1, a free port is chosen) and a
// freedom outbound, and returns the port. It stops with the test.
func Server(t testing.TB, inbound map[string]any) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	inbound["listen"], inbound["port"], inbound["tag"] = "127.0.0.1", port, "in"
	cfg, _ := json.Marshal(map[string]any{
		"log":      map[string]any{"loglevel": "none", "access": "none", "error": "none"},
		"inbounds": []any{inbound},
		// Xray 26.6+ blocks private destinations behind VLESS/VMess/Trojan/SS servers by default; the tests' targets are on 127.0.0.1
		"outbounds": []any{map[string]any{"tag": "direct", "protocol": "freedom", "settings": map[string]any{
			"finalRules": []any{map[string]any{"action": "allow", "ip": []string{"0.0.0.0/0", "::/0"}}}}}},
	})
	pb, err := serial.LoadJSONConfig(bytes.NewReader(cfg))
	if err != nil {
		t.Fatal(err)
	}
	srv, err := core.New(pb)
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close() })
	return port
}

// VLESS runs a plain VLESS server and returns the share link of it ("vless://...").
func VLESS(t testing.TB) string {
	port := Server(t, map[string]any{"protocol": "vless", "settings": map[string]any{"clients": []any{map[string]any{"id": UUID}}, "decryption": "none"}})
	return fmt.Sprintf("vless://%s@127.0.0.1:%d?type=tcp&encryption=none&security=none#test-vless", UUID, port)
}
