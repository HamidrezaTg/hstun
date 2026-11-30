//go:build linux

package mobile

import (
	"strings"
	"sync"
	"testing"
	"time"

	"hstun/internal/pair"
)

type capLog struct {
	mu    sync.Mutex
	lines []string
}

func (c *capLog) Log(level, msg string) {
	c.mu.Lock()
	c.lines = append(c.lines, level+" "+msg)
	c.mu.Unlock()
}

// Audit F3-05: a failed carrier dial must not log the URL with the secret path.
func TestDialErrorsDoNotLogTheSecretPath(t *testing.T) {
	for _, carrier := range []string{"ws", "http"} {
		dead := freePort(t)
		c := &pair.Code{Server: dead, Carrier: carrier, WSPath: "/WSSECRET0123", HTTPPath: "/HTTPSECRET0123", TLS: "system",
			Secret: strings.Repeat("ab", 32)}
		lg := &capLog{}
		SetLogger(lg)
		if err := Start(profileJSON(t, map[string]any{"code": c.String(), "proxy_listen": freePort(t)}), -1, nil); err != nil {
			t.Fatal(err)
		}
		time.Sleep(3 * time.Second)
		Stop()
		SetLogger(nil)
		lg.mu.Lock()
		failed := false
		for _, l := range lg.lines {
			if strings.Contains(l, "SECRET0123") {
				t.Errorf("%s: secret path in the log: %s", carrier, l)
			}
			if strings.Contains(l, "dial-failed") {
				failed = true
			}
		}
		lg.mu.Unlock()
		if !failed {
			t.Errorf("%s: no failed dial logged (the test proves nothing): %v", carrier, lg.lines)
		}
	}
}
