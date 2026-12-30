package subs

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestEncodePlainJSON(t *testing.T) {
	lines := []string{"hstun://a#x", "hstun://b#y"}
	dec, err := base64.StdEncoding.DecodeString(string(Encode(lines)))
	if err != nil || string(dec) != "hstun://a#x\nhstun://b#y" {
		t.Fatalf("encode: %q %v", dec, err)
	}
	if string(Plain(lines)) != "hstun://a#x\nhstun://b#y\n" || Plain(nil) != nil {
		t.Fatal("plain")
	}
	out, err := JSON([]HStunLine{{"Phone", "hstun://xx#Phone"}})
	if err != nil || string(out) != `[{"hstun":"hstun://xx#Phone","remarks":"Phone"}]` {
		t.Fatalf("%s %v", out, err)
	}
	if o, _ := JSON(nil); string(o) != "[]" {
		t.Fatalf("empty = %s", o)
	}
}

func TestTitles(t *testing.T) {
	if FilenameFor("My Sub/../x") != "My_Sub..x" {
		t.Fatal("filename")
	}
	if strings.ContainsAny(FilenameFor("a/b\"c\r\n"), "/\"\r\n") {
		t.Fatal("unsafe filename")
	}
	h := TitleHeader("سلام")
	if !strings.HasPrefix(h, "base64:") || TitleText(h) != "سلام" {
		t.Fatal(h)
	}
	if TitleHeader("plain") != "plain" || ContentDisposition("") != `attachment; filename="sub"` {
		t.Fatal("plain")
	}
}
