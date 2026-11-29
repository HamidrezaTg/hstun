package proto

import (
	"bytes"
	"net/netip"
	"strings"
	"testing"
)

func TestUDPFrameRoundTrip(t *testing.T) {
	dests := []UDPDest{
		{IP: netip.MustParseAddr("1.2.3.4"), Port: 53},
		{IP: netip.MustParseAddr("2001:db8::1"), Port: 443},
		{Name: "example.com", Port: 3478},
		{Name: strings.Repeat("a", 255), Port: 1},
	}
	for _, d := range dests {
		for _, p := range [][]byte{nil, []byte("x"), bytes.Repeat([]byte{7}, 1400)} {
			fr, err := AppendUDPFrame(nil, d, p)
			if err != nil {
				t.Fatal(err)
			}
			buf := make([]byte, MaxUDPFrame)
			got, pl, err := ReadUDPFrame(bytes.NewReader(fr), buf)
			if err != nil || got != d || !bytes.Equal(pl, p) {
				t.Fatalf("%v: got %v %q %v", d, got, pl, err)
			}
		}
		op, err := UDPOpenPayload(UDPFlagDNS, d)
		if err != nil {
			t.Fatal(err)
		}
		f, got, err := ParseUDPOpen(op)
		if err != nil || f != UDPFlagDNS || got != d {
			t.Fatalf("open %v: %v %v %v", d, f, got, err)
		}
		if len(op) > MaxOpenPayload {
			t.Fatalf("open payload %d bytes is over the cap", len(op))
		}
	}
	// a v4-mapped address travels as IPv4
	fr, _ := AppendUDPFrame(nil, UDPDest{IP: netip.MustParseAddr("::ffff:9.9.9.9"), Port: 53}, nil)
	if fr[2] != AtypIPv4 {
		t.Fatalf("v4-mapped went as type %d", fr[2])
	}
}

func TestUDPFrameRefusals(t *testing.T) {
	if _, err := AppendUDPFrame(nil, UDPDest{Name: strings.Repeat("a", 256)}, nil); err == nil {
		t.Fatal("a 256-byte name was framed")
	}
	if _, err := AppendUDPFrame(nil, UDPDest{}, nil); err == nil {
		t.Fatal("an empty address was framed")
	}
	if _, err := AppendUDPFrame(nil, UDPDest{IP: netip.MustParseAddr("1.1.1.1")}, make([]byte, MaxUDPFrame)); err == nil {
		t.Fatal("an oversized datagram was framed")
	}
	for _, body := range [][]byte{{}, {9}, {AtypIPv4, 1, 2, 3}, {AtypName, 0, 0, 53}, {AtypName, 5, 'a'}, {AtypIPv6, 1}} {
		if _, _, err := ParseUDPFrameBody(body); err == nil {
			t.Fatalf("%v parsed", body)
		}
	}
	if _, _, err := ParseUDPOpen("\x01\x01\x01\x02\x03\x04\x00\x35extra"); err == nil {
		t.Fatal("trailing bytes in an open payload were accepted")
	}
	// a length field above the buffer is refused before reading
	if _, _, err := ReadUDPFrame(bytes.NewReader([]byte{0xFF, 0xFF}), make([]byte, 100)); err != ErrTooLong {
		t.Fatalf("got %v", err)
	}
}

func TestParseUDPDest(t *testing.T) {
	for in, want := range map[string]string{"1.1.1.1:53": "1.1.1.1:53", "[2001:db8::1]:443": "[2001:db8::1]:443", "dns.google:53": "dns.google:53"} {
		d, err := ParseUDPDest(in)
		if err != nil || d.String() != want {
			t.Fatalf("%s: %v %v", in, d, err)
		}
	}
	for _, in := range []string{"nope", "1.1.1.1:99999", ":53"} {
		if _, err := ParseUDPDest(in); err == nil {
			t.Fatalf("%s parsed", in)
		}
	}
}

func TestCapsWords(t *testing.T) {
	if UDPLevel("pad1") != UDPNone || UDPLevel("pad1 udp53") != UDPDNS || UDPLevel("pad1 udp") != UDPAll || UDPLevel("udpx") != UDPNone {
		t.Fatal("udp level")
	}
	if !HasCap("pad1 udp", CapPadding) || HasCap("pad10", CapPadding) {
		t.Fatal("HasCap")
	}
}

// FuzzUDPFrame: no input may panic the parser, and whatever parses re-encodes
// to a frame that parses to the same thing.
func FuzzUDPFrame(f *testing.F) {
	f.Add([]byte{0, 7, 1, 1, 2, 3, 4, 0, 53})
	f.Add([]byte{0, 6, 3, 1, 'a', 0, 53, 'x'})
	f.Add([]byte{0, 19, 4, 0x20, 1, 0xd, 0xb8, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1, 1, 187})
	f.Add([]byte{0xFF, 0xFF})
	f.Fuzz(func(t *testing.T, in []byte) {
		buf := make([]byte, MaxUDPFrame)
		d, p, err := ReadUDPFrame(bytes.NewReader(in), buf)
		if err != nil {
			return
		}
		fr, err := AppendUDPFrame(nil, d, p)
		if err != nil {
			t.Fatalf("re-encode %v: %v", d, err)
		}
		d2, p2, err := ReadUDPFrame(bytes.NewReader(fr), make([]byte, MaxUDPFrame))
		if err != nil || d2 != d || !bytes.Equal(p2, p) {
			t.Fatalf("round trip %v -> %v %v", d, d2, err)
		}
		_, _, _ = ParseUDPOpen(string(in))
	})
}
