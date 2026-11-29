package client

import (
	"strings"
	"testing"
)

func TestExpandTargets(t *testing.T) {
	got, err := ExpandTargets([]string{"104.16.0.1", "104.16.0.1:443", "104.21.43.22:8443", "10.0.0.0/30", "172.67.0.1-3", "2606:4700::1", "[2606:4700::2]:443"}, "443")
	if err != nil {
		t.Fatal(err)
	}
	want := "104.16.0.1:443 104.21.43.22:8443 10.0.0.0:443 10.0.0.1:443 10.0.0.2:443 10.0.0.3:443 172.67.0.1:443 172.67.0.2:443 172.67.0.3:443 [2606:4700::1]:443 [2606:4700::2]:443"
	if strings.Join(got, " ") != want {
		t.Fatalf("got  %s\nwant %s", strings.Join(got, " "), want)
	}
	for _, bad := range []string{"104.16.0.0/16", "nope", "104.16.0.9-3", "104.16.0.1-300"} {
		if _, err := ExpandTargets([]string{bad}, "443"); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
	if _, err := ExpandTargets([]string{"10.0.0.0/24", "10.0.1.0/24"}, "443"); err == nil {
		t.Fatal("no cap on the number of addresses")
	}
}

func TestSuggest(t *testing.T) {
	res := []EdgeResult{{Addr: "a", OK: 4, Loss: 0}, {Addr: "b", OK: 3, Loss: 0.25}, {Addr: "c", OK: 1, Loss: 0.75}, {Addr: "d"}}
	if got := Suggest(res, 3); strings.Join(got, ",") != "a,b" {
		t.Fatalf("%v", got)
	}
}
