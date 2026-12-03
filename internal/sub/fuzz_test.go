package sub

import (
	"errors"
	"net/http"
	"testing"
)

func FuzzParse(f *testing.F) {
	for _, s := range []string{
		"", "vless://u@h:1#n", "vmess://e30=", "ss://YWVzOnBA@h:1", xuiJSON, `{"outbounds":[{}]}`, `[{"outbounds":[{"protocol":"vless","settings":{"vnext":[1]}}]}]`,
		"#profile-title: base64:eA==\nhstun://AAAA#x", "dmxlc3M6Ly91QGg6MQ==", "aGVsbG8=\n\n",
	} {
		f.Add([]byte(s), "upload=1;download=2;total=3;expire=4", "base64:eA==", "12")
	}
	f.Fuzz(func(t *testing.T, body []byte, info, title, interval string) {
		h := http.Header{}
		h.Set("Subscription-Userinfo", info)
		h.Set("Profile-Title", title)
		h.Set("Profile-Update-Interval", interval)
		r, err := Parse(body, h)
		if err == nil && (len(r.Entries) == 0 || r.Foreign != 0) {
			t.Fatal("no error but no entries or foreign ones")
		}
		if (r.Foreign != 0) != errors.Is(err, ErrForeign) {
			t.Fatal("foreign count and error disagree")
		}
		if len(r.Entries) > MaxEntries {
			t.Fatal("cap")
		}
		for _, e := range r.Entries {
			if e.Key == "" || e.Raw == "" || e.Kind != KindHstun {
				t.Fatalf("bad entry %+v", e)
			}
		}
	})
}
