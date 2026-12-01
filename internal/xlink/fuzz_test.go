package xlink

import (
	"encoding/json"
	"testing"
)

// FuzzToOutbound: no input panics, and a success is valid JSON tagged "proxy" with an address and port.
func FuzzToOutbound(f *testing.F) {
	for _, tc := range goldens {
		f.Add(tc.link)
	}
	f.Add("ss://")
	f.Add("vmess://e30=")
	f.Add("vless://u@[::1]:1?type=ws&extra={")
	f.Add(`{"outbounds":[null,1,{"protocol":"vless"}]}`)
	f.Fuzz(func(t *testing.T, s string) {
		out, meta, err := ToOutbound(s)
		if err != nil {
			return
		}
		var o map[string]any
		if err := json.Unmarshal(out, &o); err != nil {
			t.Fatalf("invalid JSON %q: %v", out, err)
		}
		if o["tag"] != Tag || meta.Address == "" || meta.Port < 1 || meta.Port > 65535 || meta.Protocol == "" {
			t.Fatalf("bad result %s %+v", out, meta)
		}
	})
}
