//go:build linux

package mobile

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestExitIPGoesThroughTheTunnel(t *testing.T) {
	if _, err := ExitIP(); err == nil {
		t.Fatal("ExitIP without a tunnel should fail")
	}
	var hits atomic.Int64
	answer := "203.0.113.7\n"
	ipSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		fmt.Fprint(w, answer)
	}))
	defer ipSrv.Close()
	old := exitIPURL
	exitIPURL = ipSrv.URL
	defer func() { exitIPURL = old }()

	code := exitFor(t)
	if err := Start(profileJSON(t, map[string]any{"code": code, "proxy_listen": freePort(t)}), -1, nil); err != nil {
		t.Fatal(err)
	}
	defer Stop()
	waitStats(t, func(m map[string]any) bool { s, _ := m["sessions"].(float64); return s >= 1 })
	ip, err := ExitIP()
	if err != nil || ip != "203.0.113.7" {
		t.Fatalf("ExitIP = %q, %v", ip, err)
	}
	if hits.Load() != 1 {
		t.Fatalf("the endpoint saw %d requests, want 1", hits.Load())
	}
	// the request went through the tunnel: the client counted a stream
	var m map[string]any
	_ = json.Unmarshal([]byte(Stats()), &m)
	if s, _ := m["streams"].(float64); s < 1 {
		t.Fatalf("no tunnel stream counted: %v", m)
	}

	answer = "<html>captive portal</html>"
	if ip, err := ExitIP(); err == nil || !strings.Contains(err.Error(), "not an IP") {
		t.Fatalf("a non-IP answer: %q, %v", ip, err)
	}
}
