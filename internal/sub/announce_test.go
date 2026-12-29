package sub

import (
	"encoding/base64"
	"net/http"
	"strings"
	"testing"
)

func TestAnnounceHeader(t *testing.T) {
	line := hstunLine(t, "a.example.org:443", "", "x")
	b64 := func(s string) string { return "base64:" + base64.StdEncoding.EncodeToString([]byte(s)) }
	cases := []struct{ name, val, url, want, wantURL string }{
		{"none", "", "", "", ""},
		{"plain", " New version 0.12 is out ", "https://example.org/get", "New version 0.12 is out", "https://example.org/get"},
		{"base64 persian", b64("نسخه جدید"), "", "نسخه جدید", ""},
		{"line breaks and controls", "a\r\nb\x00c\u202ed", "", "a  bcd", ""},
		{"bad url dropped", "hello", "javascript:alert(1)", "hello", ""},
		{"url without text dropped", "", "https://example.org/", "", ""},
		{"cut", strings.Repeat("x", MaxAnnounce+50), "", strings.Repeat("x", MaxAnnounce), ""},
		{"bad base64", "base64:!!!", "", "", ""},
	}
	for _, c := range cases {
		h := http.Header{}
		if c.val != "" {
			h.Set("Announce", c.val)
		}
		if c.url != "" {
			h.Set("Announce-Url", c.url)
		}
		r, err := Parse([]byte(line), h)
		if err != nil || r.Announce != c.want || r.AnnounceURL != c.wantURL {
			t.Errorf("%s: %q %q %v", c.name, r.Announce, r.AnnounceURL, err)
		}
	}
}
