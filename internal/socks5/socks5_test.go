package socks5

import (
	"bytes"
	"net/netip"
	"testing"

	"hstun/internal/proto"
)

type rw struct {
	*bytes.Reader
	out bytes.Buffer
}

func (r *rw) Write(p []byte) (int, error) { return r.out.Write(p) }

func req(b ...byte) *rw { return &rw{Reader: bytes.NewReader(b)} }

func TestConnectDomain(t *testing.T) {
	c := req(append([]byte{5, 1, 0, 5, 1, 0, 3, 11}, append([]byte("example.com"), 0x01, 0xBB)...)...)
	got, err := ReadRequest(c)
	if err != nil || got != "example.com:443" {
		t.Fatalf("got %q %v", got, err)
	}
}

func TestConnectIPv4AndIPv6(t *testing.T) {
	got, err := ReadRequest(req(5, 1, 0, 5, 1, 0, 1, 1, 2, 3, 4, 0, 80))
	if err != nil || got != "1.2.3.4:80" {
		t.Fatalf("v4 got %q %v", got, err)
	}
	v6 := append([]byte{5, 1, 0, 5, 1, 0, 4}, append(make([]byte, 15), 1, 0x1F, 0x90)...)
	got, err = ReadRequest(req(v6...))
	if err != nil || got != "[::1]:8080" {
		t.Fatalf("v6 got %q %v", got, err)
	}
}

func TestRejects(t *testing.T) {
	cases := map[string][]byte{
		"socks4":        {4, 1, 0, 80},
		"no no-auth":    {5, 1, 2},
		"bind command":  {5, 1, 0, 5, 2, 0, 1, 1, 2, 3, 4, 0, 80},
		"udp associate": {5, 1, 0, 5, 3, 0, 1, 1, 2, 3, 4, 0, 80},
		"unknown atyp":  {5, 1, 0, 5, 1, 0, 9},
		"empty domain":  {5, 1, 0, 5, 1, 0, 3, 0, 0, 80},
		"port zero":     {5, 1, 0, 5, 1, 0, 1, 1, 2, 3, 4, 0, 0},
		"truncated":     {5, 1, 0, 5, 1, 0, 3, 11, 'a'},
		"zero methods":  {5, 0},
	}
	for name, b := range cases {
		if _, err := ReadRequest(req(b...)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestUDPAssociateRequest(t *testing.T) {
	cmd, addr, err := ReadCommand(req(5, 1, 0, 5, 3, 0, 1, 0, 0, 0, 0, 0, 0))
	if err != nil || cmd != CmdUDPAssociate || addr != "0.0.0.0:0" {
		t.Fatalf("got %d %q %v", cmd, addr, err)
	}
	if _, _, err := ReadCommand(req(5, 1, 0, 5, 2, 0, 1, 1, 2, 3, 4, 0, 80)); err == nil {
		t.Fatal("BIND accepted")
	}
	var out bytes.Buffer
	if err := WriteReplyAddr(&out, OK, netip.MustParseAddrPort("127.0.0.1:4242")); err != nil || !bytes.Equal(out.Bytes(), []byte{5, 0, 0, 1, 127, 0, 0, 1, 0x10, 0x92}) {
		t.Fatalf("reply %v %v", out.Bytes(), err)
	}
}

func TestUDPHeader(t *testing.T) {
	src := proto.UDPDest{IP: netip.MustParseAddr("8.8.8.8"), Port: 53}
	b, err := AppendUDP(nil, src, []byte("q"))
	if err != nil || !bytes.Equal(b, []byte{0, 0, 0, 1, 8, 8, 8, 8, 0, 53, 'q'}) {
		t.Fatalf("%v %v", b, err)
	}
	d, data, err := ParseUDP(b)
	if err != nil || d != src || string(data) != "q" {
		t.Fatalf("%v %q %v", d, data, err)
	}
	d, data, err = ParseUDP([]byte{0, 0, 0, 3, 3, 'a', '.', 'b', 0x01, 0xBB, 'x', 'y'})
	if err != nil || d.Name != "a.b" || d.Port != 443 || string(data) != "xy" {
		t.Fatalf("name: %v %q %v", d, data, err)
	}
	if _, _, err := ParseUDP([]byte{0, 0, 1, 1, 8, 8, 8, 8, 0, 53}); err != ErrFragment {
		t.Fatalf("FRAG != 0: %v", err)
	}
	for _, bad := range [][]byte{{}, {0, 0, 0}, {1, 0, 0, 1, 8, 8, 8, 8, 0, 53}, {0, 0, 0, 1, 8, 8}, {0, 0, 0, 9, 1}} {
		if _, _, err := ParseUDP(bad); err == nil {
			t.Fatalf("%v parsed", bad)
		}
	}
}

// Audit F3-02: with credentials set, "no authentication" is refused and wrong credentials fail.
func TestUsernamePassword(t *testing.T) {
	a := &Auth{User: "u1", Pass: "secret"}
	connect := []byte{5, 1, 0, 1, 1, 2, 3, 4, 0, 80}
	good := append([]byte{5, 1, 2, 1, 2, 'u', '1', 6, 's', 'e', 'c', 'r', 'e', 't'}, connect...)
	c := req(good...)
	cmd, addr, err := ReadCommandAuth(c, a)
	if err != nil || cmd != CmdConnect || addr != "1.2.3.4:80" {
		t.Fatalf("good: %d %q %v", cmd, addr, err)
	}
	if !bytes.Equal(c.out.Bytes(), []byte{5, 2, 1, 0}) {
		t.Fatalf("good replies % x", c.out.Bytes())
	}
	c = req(append([]byte{5, 1, 0}, connect...)...)
	if _, _, err := ReadCommandAuth(c, a); err != ErrAuth || !bytes.Equal(c.out.Bytes(), []byte{5, 0xFF}) {
		t.Fatalf("no-auth client: %v % x", err, c.out.Bytes())
	}
	for name, b := range map[string][]byte{
		"wrong pass":  {5, 1, 2, 1, 2, 'u', '1', 6, 's', 'e', 'c', 'r', 'e', 'x'},
		"wrong user":  {5, 1, 2, 1, 2, 'u', '2', 6, 's', 'e', 'c', 'r', 'e', 't'},
		"prefix pass": {5, 1, 2, 1, 2, 'u', '1', 3, 's', 'e', 'c'},
		"empty":       {5, 1, 2, 1, 0, 0},
	} {
		c := req(append(b, connect...)...)
		if _, _, err := ReadCommandAuth(c, a); err != ErrAuth || !bytes.HasSuffix(c.out.Bytes(), []byte{1, 1}) {
			t.Errorf("%s: %v % x", name, err, c.out.Bytes())
		}
	}
	// without credentials the server stays no-auth, as before
	if _, _, err := ReadCommandAuth(req(append([]byte{5, 1, 0}, connect...)...), nil); err != nil {
		t.Fatal(err)
	}
}
