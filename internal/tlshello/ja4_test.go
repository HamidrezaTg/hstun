package tlshello

import (
	"net"
	"testing"

	utls "github.com/refraction-networking/utls"
)

// The library's Chrome 133 hello, with its h2 ALPN, has the JA4 that public
// databases list for Chrome of that time; it checks the JA4 code against an
// independent value.
func TestJA4OfLibraryChrome133(t *testing.T) {
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()
	uc := utls.UClient(c1, &utls.Config{ServerName: "example.org"}, utls.HelloChrome_133)
	if err := uc.BuildHandshakeState(); err != nil {
		t.Fatal(err)
	}
	raw := uc.HandshakeState.Hello.Raw
	rec := append([]byte{0x16, 0x03, 0x01, byte(len(raw) >> 8), byte(len(raw))}, raw...)
	h, err := Parse(rec)
	if err != nil {
		t.Fatal(err)
	}
	// Chrome 133 sends no GREASE signature algorithm, so both JA4_c forms agree.
	if got, want := h.JA4(), "t13d1516h2_8daaf6152771_d8a2da3f94cd"; got != want || h.JA4c(true) != h.JA4c(false) {
		t.Fatalf("JA4 %s (sigalg GREASE kept: %s), want %s", got, h.JA4c(true), want)
	}
}

func TestParseRejectsGarbage(t *testing.T) {
	for _, b := range [][]byte{nil, {0x17, 3, 1, 0, 0}, {0x16, 3, 1, 0, 9, 1, 0, 0, 5}} {
		if _, err := Parse(b); err == nil {
			t.Errorf("%x parsed", b)
		}
	}
}

func FuzzParse(f *testing.F) {
	f.Add([]byte{0x16, 3, 1, 0, 4, 1, 0, 0, 0})
	f.Fuzz(func(t *testing.T, b []byte) {
		if h, err := Parse(b); err == nil {
			_ = h.JA4()
			_ = Diff([]*Hello{h}, []*Hello{h})
		}
	})
}
