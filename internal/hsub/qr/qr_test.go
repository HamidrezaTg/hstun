package qr

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestSizesGrowWithTheText(t *testing.T) {
	for _, tc := range []struct{ n, size int }{{10, 21}, {14, 21}, {15, 25}, {26, 25}, {27, 29}, {84, 37}, {85, 41}, {106, 41}, {213, 57}} {
		c, err := Encode(strings.Repeat("a", tc.n))
		if err != nil {
			t.Fatalf("%d bytes: %v", tc.n, err)
		}
		if c.Size != tc.size {
			t.Errorf("%d bytes: size %d, want %d", tc.n, c.Size, tc.size)
		}
	}
	if _, err := Encode(strings.Repeat("a", 214)); err == nil {
		t.Error("214 bytes must be refused")
	}
	if _, err := Encode(""); err == nil {
		t.Error("empty text must be refused")
	}
}

// writePBM writes the code as a PBM image with a quiet zone, which zbarimg reads.
func writePBM(t *testing.T, c *Code, path string, scale int) {
	t.Helper()
	const q = 4
	n := (c.Size + 2*q) * scale
	var b strings.Builder
	b.WriteString("P1\n" + itoa(n) + " " + itoa(n) + "\n")
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			mx, my := x/scale-q, y/scale-q
			if mx >= 0 && my >= 0 && mx < c.Size && my < c.Size && c.Modules[my][mx] {
				b.WriteByte('1')
			} else {
				b.WriteByte('0')
			}
			b.WriteByte(' ')
		}
		b.WriteByte('\n')
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
}

// Decoding with an independent reader (zbarimg) proves the codewords, masks, format and version bits are right.
func TestDecodesWithZbar(t *testing.T) {
	if _, err := exec.LookPath("zbarimg"); err != nil {
		t.Skip("zbarimg is not installed")
	}
	dir := t.TempDir()
	texts := []string{
		"a", "hello", "https://sub.example.org/0123456789abcdef/AbCdEfGhIjKlMnOpQrStUv",
		"https://media.example.org/0f1e2d3c4b5a6978/ExampleTokenExampleTokenExample1?format=plain",
		strings.Repeat("0123456789", 12), strings.Repeat("x", 150), strings.Repeat("ab", 106) + "z",
	}
	for i, txt := range texts {
		c, err := Encode(txt)
		if err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(dir, "c.pbm")
		writePBM(t, c, p, 6)
		out, err := exec.Command("zbarimg", "-q", "--raw", p).Output()
		if err != nil {
			t.Fatalf("case %d (%d bytes, size %d): zbarimg: %v", i, len(txt), c.Size, err)
		}
		if got := strings.TrimRight(string(out), "\n"); got != txt {
			t.Fatalf("case %d: decoded %q, want %q", i, got, txt)
		}
	}
}

func TestSVGIsWellFormed(t *testing.T) {
	c, _ := Encode("hi")
	s := c.SVG(4)
	if !strings.HasPrefix(s, "<svg ") || !strings.HasSuffix(s, "</svg>") || !strings.Contains(s, `viewBox="0 0 29 29"`) {
		t.Errorf("%.80s", s)
	}
}
