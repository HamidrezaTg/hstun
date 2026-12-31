package pair

import (
	"encoding/base64"
	"os/exec"
	"strings"
	"testing"
)

const testSecret = "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff"

// The same text install.sh's make_join produces (printf of the lines, then base64 -w0).
func bashCode(t *testing.T, withSecret bool) string {
	t.Helper()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	script := `text=$(printf 'server=%s\ncarrier=%s\nws_path=%s\nhttp_path=%s\ntls=%s\nspki=%s\n' "ex.example.org:2083" ws /a1/ws /a1/h spki "$SPKI")
kind=join
if [ -n "$SEC" ]; then text=$(printf '%s\nsecret=%s\n' "$text" "$SEC"); kind=pair; fi
printf 'hstun-%s:%s' "$kind" "$(printf '%s\n' "$text" | base64 -w0)"`
	cmd := exec.Command("bash", "-c", script)
	cmd.Env = []string{"SPKI=" + strings.Repeat("ab", 32)}
	if withSecret {
		cmd.Env = append(cmd.Env, "SEC="+testSecret)
	}
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestMatchesTheInstaller(t *testing.T) {
	want := &Code{Server: "ex.example.org:2083", Carrier: "ws", WSPath: "/a1/ws", HTTPPath: "/a1/h", TLS: "spki", SPKI: strings.Repeat("ab", 32), Secret: testSecret}
	for _, withSecret := range []bool{true, false} {
		bc := bashCode(t, withSecret)
		got, err := Parse(bc)
		if err != nil {
			t.Fatalf("parse %q: %v", bc, err)
		}
		w := *want
		if !withSecret {
			w.Secret = ""
		}
		if *got != w {
			t.Fatalf("parsed %+v, want %+v", *got, w)
		}
		if got.String() != bc {
			t.Fatalf("re-encoded differently:\n got %s\nwant %s", got.String(), bc)
		}
		if got.HasSecret() != withSecret {
			t.Fatal("HasSecret")
		}
	}
	if p, _ := Parse(bashCode(t, true)); p.Join() != bashCode(t, false) {
		t.Fatal("Join() differs from the installer's join string")
	}
}

func TestRejectsBadCodes(t *testing.T) {
	good := &Code{Server: "a.example:443", Carrier: "chunk", TLS: "system", Secret: testSecret}
	bad := []string{
		"vless://whatever",
		"hstun-pair:%%%",
		strings.Replace((&Code{Server: "a.example:443"}).String(), PrefixJoin, PrefixPair, 1), // pair code without a secret
		(&Code{Server: "nohost", Carrier: "ws"}).String(),
		(&Code{Server: "a:1", Carrier: "quic"}).String(),
		(&Code{Server: "a:1", TLS: "spki", SPKI: "12"}).String(),
		(&Code{Server: "a:1", Secret: "beef"}).String(),
		(&Code{Server: "a:1", WSPath: "ws"}).String(),
	}
	for _, s := range bad {
		if _, err := Parse(s); err == nil {
			t.Errorf("bad code accepted: %s", s)
		}
	}
	c, err := Parse("  " + good.String() + "\n")
	if err != nil || c.Server != good.Server {
		t.Fatalf("code with whitespace: %v", err)
	}
	if k, err := c.Key(); err != nil || len(k) != 32 {
		t.Fatalf("key: %v", err)
	}
}

func TestUserLine(t *testing.T) {
	c := &Code{Server: "a.example:443", Carrier: "ws", TLS: "system", Secret: testSecret, User: "ff01aabbccddeeff0000000000000000"}
	back, err := Parse(c.String())
	if err != nil || back.User != c.User {
		t.Fatalf("user line: %v %+v", err, back)
	}
	c.User = "ff01"
	if _, err := Parse(c.String()); err == nil {
		t.Fatal("a broken user token was accepted")
	}
}

func TestConnectLine(t *testing.T) {
	c := &Code{Server: "cdn.example:443", Carrier: "chunk", TLS: "system", Secret: testSecret, Connect: "104.16.0.1:443,104.21.43.22:443"}
	back, err := Parse(c.String())
	if err != nil || back.Connect != c.Connect {
		t.Fatalf("connect line: %v %+v", err, back)
	}
	c.Connect = "104.16.0.1"
	if _, err := Parse(c.String()); err == nil {
		t.Fatal("a connect address without a port was accepted")
	}
}

func TestHelloKeyRoundTrip(t *testing.T) {
	hk := strings.Repeat("ab", 32)
	c := &Code{Server: "example.org:443", Carrier: "ws", WSPath: "/w", HTTPPath: "/h", TLS: "system", Secret: strings.Repeat("11", 32), HelloKey: hk}
	got, err := Parse(c.String())
	if err != nil || got.HelloKey != hk {
		t.Fatalf("%v %+v", err, got)
	}
	if j, _ := Parse(c.Join()); j.HelloKey != "" || j.Secret != "" {
		t.Fatal("a join code must carry neither the secret nor the hello key")
	}
	bad := *c
	bad.HelloKey = "zz"
	if _, err := Parse(bad.String()); err == nil {
		t.Fatal("a bad hello_key was accepted")
	}
}

func TestShareLine(t *testing.T) {
	c := &Code{Server: "a.example:443", Carrier: "chunk", TLS: "system", Secret: testSecret, User: "ff01aabbccddeeff0000000000000000"}
	code := c.String()
	line, err := Line(code, "Paris / مرکز")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(line, PrefixLine) || strings.Contains(line, PrefixPair) || strings.ContainsAny(line, " \n") {
		t.Fatalf("bad line %q", line)
	}
	got, err := Parse(line)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "Paris / مرکز" || got.Server != c.Server || got.Secret != c.Secret || got.User != c.User {
		t.Fatalf("%+v", got)
	}
	// Whitespace and a line without a name are fine; the line of a line is itself.
	got, err = Parse("  " + strings.TrimSuffix(line[:strings.IndexByte(line, '#')], "") + "\r\n")
	if err != nil || got.Name != "" || got.Server != c.Server {
		t.Fatalf("no name: %v %+v", err, got)
	}
	if again, err := Line(line, "Paris / مرکز"); err != nil || again != line {
		t.Fatalf("again: %v %q", err, again)
	}
	if _, err := Line(c.Join(), "x"); err == nil {
		t.Fatal("a join code has no share line")
	}
	if _, err := Parse(PrefixLine + "!!!#x"); err == nil {
		t.Fatal("a damaged line was accepted")
	}
	if _, err := Parse(PrefixLine + "#x"); err == nil {
		t.Fatal("an empty line was accepted")
	}
}

// The ech field is optional, survives a round trip and a share line, and a bad value is refused.
func TestECHField(t *testing.T) {
	c := &Code{Server: "cdn.example:443", Carrier: "chunk", TLS: "system", Secret: testSecret, ECH: "cloudflare"}
	back, err := Parse(c.String())
	if err != nil || back.ECH != "cloudflare" {
		t.Fatalf("ech round trip: %v %+v", err, back)
	}
	line := PrefixLine + strings.TrimPrefix(c.String(), PrefixPair) + "#name"
	if l, err := Parse(line); err != nil || l.ECH != "cloudflare" {
		t.Fatalf("ech in a share line: %v %+v", err, l)
	}
	if plain := (&Code{Server: "cdn.example:443", Carrier: "ws", TLS: "system", Secret: testSecret}); strings.Contains(string(mustDecode(t, plain.String())), "ech=") {
		t.Fatal("a code without ECH must not carry an ech line (old apps and the installer match it)")
	}
	c.ECH = "!!not base64!!"
	if _, err := Parse(c.String()); err == nil {
		t.Fatal("a bad ech value was accepted")
	}
}

func mustDecode(t *testing.T, code string) []byte {
	t.Helper()
	i := strings.IndexByte(code, ':')
	b, err := base64.StdEncoding.DecodeString(code[i+1:])
	if err != nil {
		t.Fatal(err)
	}
	return b
}
