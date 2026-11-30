package client

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"
)

func TestRedactErrRemovesTheSecretPath(t *testing.T) {
	inner := &url.Error{Op: "Get", URL: "https://edge.example:443/WSSECRET0123?x=1", Err: context.DeadlineExceeded}
	err := fmt.Errorf("failed to WebSocket dial: failed to send handshake request: %w", inner)
	r := redactErr(err, "/WSSECRET0123", "/HTTPSECRET0123/")
	if strings.Contains(r.Error(), "SECRET") {
		t.Fatalf("secret left: %s", r)
	}
	if !strings.Contains(r.Error(), "https://edge.example:443/…") {
		t.Fatalf("host gone: %s", r)
	}
	if !errors.Is(r, context.DeadlineExceeded) {
		t.Fatal("the original error is not kept for errors.Is")
	}
	// a path that is not in a url.Error (httpmode's own messages)
	r = redactErr(errors.New("hello: 404 from /HTTPSECRET0123/o"), "/WSSECRET0123", "/HTTPSECRET0123/")
	if strings.Contains(r.Error(), "SECRET") {
		t.Fatalf("secret left: %s", r)
	}
	plain := errors.New("dial tcp 1.2.3.4:443: connection refused")
	if redactErr(plain, "/hs/ws") != plain {
		t.Fatal("an error without a path is changed")
	}
	if redactErr(nil) != nil {
		t.Fatal("nil")
	}
}
