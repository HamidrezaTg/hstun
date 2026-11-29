package mobile

import (
	"encoding/json"
	"testing"
)

func TestProbeSummary(t *testing.T) {
	cases := []struct {
		name, in, state, hint string
	}{
		{"unreadable", `nope`, "error", "check_code"},
		{"bad profile", `{"error":"profile: the code has no secret"}`, "error", "check_code"},
		{"blocked ws", `{"carrier":"ws","connected":false,"error":"connect: reset","verdict":"blocked"}`, "blocked", "try_chunk"},
		{"blocked chunk", `{"carrier":"chunk","connected":false,"verdict":"blocked"}`, "blocked", "try_other_network"},
		{"cut", `{"carrier":"http","connected":true,"exit_probe":true,"steps":[{"bytes":65536,"ok":false}],"verdict":"unstable"}`, "unstable", "try_chunk"},
		{"slow down", `{"carrier":"ws","connected":true,"connect_ms":400,"down_mbit":0.4,"up_mbit":0.5,"verdict":"ok"}`, "slow", "try_other_network"},
		{"slow connect", `{"carrier":"ws","connected":true,"connect_ms":4200,"down_mbit":8,"up_mbit":2,"verdict":"ok"}`, "slow", "try_other_network"},
		{"slow ping", `{"carrier":"ws","connected":true,"connect_ms":800,"soak_p50_ms":2100,"down_mbit":8,"up_mbit":2,"verdict":"ok"}`, "slow", "try_other_network"},
		{"works", `{"carrier":"ws","connected":true,"connect_ms":350,"down_mbit":12.5,"up_mbit":3.1,"verdict":"ok"}`, "works", "none"},
		{"old exit", `{"carrier":"ws","connected":true,"connect_ms":300,"forward_ok":true,"verdict":"ok"}`, "works", "none"},
	}
	for _, c := range cases {
		var s probeSummary
		if err := json.Unmarshal([]byte(ProbeSummary(c.in)), &s); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if s.State != c.state || s.Hint != c.hint {
			t.Errorf("%s: got %s/%s, want %s/%s", c.name, s.State, s.Hint, c.state, c.hint)
		}
	}
	var s probeSummary
	_ = json.Unmarshal([]byte(ProbeSummary(`{"carrier":"ws","connected":true,"connect_ms":350,"down_mbit":12.5,"up_mbit":3.1,"verdict":"ok"}`)), &s)
	if s.Carrier != "ws" || s.ConnectMs != 350 || s.DownMbit != 12.5 || s.UpMbit != 3.1 {
		t.Fatalf("figures not carried over: %+v", s)
	}
}
