package main

import (
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"hstun/internal/auth"
	"hstun/internal/pair"
)

func TestPairInfoHidesSecret(t *testing.T) {
	master := make([]byte, auth.KeyLen)
	master[0] = 7
	tok, err := auth.NewUserToken(time.Now().Add(48*time.Hour), 9)
	if err != nil {
		t.Fatal(err)
	}
	sec := hex.EncodeToString(auth.UserKey(master, tok))
	hk := hex.EncodeToString(auth.UserHelloKey(master))
	c := &pair.Code{Server: "a.example.org:443", Carrier: "chunk", WSPath: "/w", HTTPPath: "/h", TLS: "system",
		Secret: sec, User: tok.Hex(), HelloKey: hk, Connect: "1.2.3.4:443,5.6.7.8:443"}
	line, err := pair.Line(c.String(), "Jery · chunk CF")
	if err != nil {
		t.Fatal(err)
	}
	i, err := infoOf(line)
	if err != nil {
		t.Fatal(err)
	}
	if i.Server != "a.example.org:443" || i.Carrier != "chunk" || i.Name != "Jery · chunk CF" || i.Connect != c.Connect ||
		i.UserID != tok.IDHex() || i.Mbit != 9 || !i.HelloKey || !i.HasSecret || len(i.KeyID) != 2 {
		t.Fatalf("unexpected info: %+v", i)
	}
	out := i.text()
	for _, secret := range []string{sec, hk, tok.Hex()} {
		if strings.Contains(out, secret) {
			t.Fatalf("pair-info printed a secret value:\n%s", out)
		}
	}
	c.ECH = "cloudflare"
	if i, err := infoOf(c.String()); err != nil || i.ECH != "cloudflare" || !strings.Contains(i.text(), "ech=cloudflare\n") {
		t.Fatalf("ech=cloudflare is not shown: %v %+v", err, i)
	}
	c.ECH = "AEX+DQBBQQAgACDzD130aZ1fCYSMTWxKq9r4rV47KYyOyGl5OEvuBxFvQAAEAAEAAQASY2xvdWRmbGFyZS1lY2guY29tAAA="
	if i, err := infoOf(c.String()); err != nil || i.ECH != "custom" {
		t.Fatalf("a custom ech key is shown as %q (%v)", i.ECH, err)
	}
	if _, err := infoOf("hstun-pair:???"); err == nil {
		t.Fatal("a damaged code was accepted")
	}
}

func TestExistingTokenReproducesKey(t *testing.T) {
	master := make([]byte, auth.KeyLen)
	master[3] = 1
	until := time.Now().Add(72 * time.Hour)
	tok, err := auth.NewUserToken(until, 5)
	if err != nil {
		t.Fatal(err)
	}
	exp := time.Unix(int64(tok.Expires), 0).UTC().Format(time.RFC3339)
	again, err := existingToken(tok.IDHex(), exp, 5)
	if err != nil {
		t.Fatal(err)
	}
	if again.Hex() != tok.Hex() || hex.EncodeToString(auth.UserKey(master, again)) != hex.EncodeToString(auth.UserKey(master, tok)) {
		t.Fatal("re-derived token or key differs from the original")
	}
	forever, _ := auth.NewUserToken(time.Time{}, 0)
	if x, err := existingToken(forever.IDHex(), "never", 0); err != nil || x.Hex() != forever.Hex() {
		t.Fatalf("never-expiring token differs: %v", err)
	}
	for _, bad := range [][3]string{{"zz", "never", ""}, {"0011", "never", ""}, {tok.IDHex(), "30d", ""}} {
		if _, err := existingToken(bad[0], bad[1], 0); err == nil {
			t.Fatalf("accepted %v", bad)
		}
	}
}
