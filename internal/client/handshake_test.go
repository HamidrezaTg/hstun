package client

import (
	"errors"
	"strings"
	"testing"

	"hstun/internal/proto"
)

// An exit that has completed a v3 handshake in this process is never taken for a v2 exit: a middlebox that drops or resets the hello
// must not be able to force a handshake without forward secrecy.
func TestNoV2FallbackAfterV3(t *testing.T) {
	cause := errors.New("no answer")
	m := &exitMemo{}
	if err := refuseV2Fallback(m, proto.HelloV2, cause); err != nil {
		t.Fatalf("a never-seen exit may be tried with v2: %v", err)
	}
	m.markV3()
	err := refuseV2Fallback(m, proto.HelloV2, cause)
	if err == nil || !errors.Is(err, cause) || !strings.Contains(err.Error(), "spoke protocol 3") {
		t.Fatalf("fallback after a v3 session: %v", err)
	}
	if err := refuseV2Fallback(&exitMemo{}, proto.HelloV3, cause); err == nil || !strings.Contains(err.Error(), "min_protocol = 3") {
		t.Fatalf("min_protocol 3: %v", err)
	}
}
