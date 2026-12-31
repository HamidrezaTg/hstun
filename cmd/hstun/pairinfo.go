package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"hstun/internal/auth"
	"hstun/internal/pair"
)

// pairInfo is what `hstun pair-info` shows about a code or share line: everything except the secret,
// the user token and the hello key (their presence and the one-byte key id are shown).
type pairInfo struct {
	Server    string `json:"server"`
	Carrier   string `json:"carrier"`
	WSPath    string `json:"ws_path,omitempty"`
	HTTPPath  string `json:"http_path,omitempty"`
	TLS       string `json:"tls"`
	SPKI      string `json:"spki,omitempty"`
	Connect   string `json:"connect,omitempty"`
	ECH       string `json:"ech,omitempty"` // "cloudflare", or "custom" for a key of the path's own (the key itself is not secret but long)
	Name      string `json:"name,omitempty"`
	HasSecret bool   `json:"has_secret"`
	KeyID     string `json:"key_id,omitempty"` // first byte of sha256(secret), like hstun keygen prints
	UserID    string `json:"user_id,omitempty"`
	Expires   string `json:"expires,omitempty"`
	Mbit      int    `json:"mbit,omitempty"`
	HelloKey  bool   `json:"hello_key"`
}

func infoOf(s string) (*pairInfo, error) {
	c, err := pair.Parse(s)
	if err != nil {
		return nil, err
	}
	i := &pairInfo{Server: c.Server, Carrier: c.Carrier, WSPath: c.WSPath, HTTPPath: c.HTTPPath, TLS: c.TLS, SPKI: c.SPKI,
		Connect: c.Connect, Name: c.Name, HasSecret: c.HasSecret(), HelloKey: c.HelloKey != ""}
	switch c.ECH {
	case "":
	case "cloudflare":
		i.ECH = "cloudflare"
	default:
		i.ECH = "custom"
	}
	if i.TLS == "" {
		i.TLS = "system"
	}
	if c.HasSecret() {
		k, err := c.Key()
		if err != nil {
			return nil, err
		}
		i.KeyID = fmt.Sprintf("%02x", auth.KeyID(k))
	}
	if c.User != "" {
		t, err := auth.ParseUserTokenHex(c.User)
		if err != nil {
			return nil, err
		}
		i.UserID, i.Mbit, i.Expires = t.IDHex(), int(t.Mbit), "never"
		if t.Expires != 0 {
			i.Expires = time.Unix(int64(t.Expires), 0).UTC().Format(time.RFC3339)
		}
	}
	return i, nil
}

func (i *pairInfo) text() string {
	var b strings.Builder
	f := func(k, v string) {
		if v != "" {
			fmt.Fprintf(&b, "%s=%s\n", k, v)
		}
	}
	f("server", i.Server)
	f("carrier", i.Carrier)
	f("ws_path", i.WSPath)
	f("http_path", i.HTTPPath)
	f("tls", i.TLS)
	f("spki", i.SPKI)
	f("connect", i.Connect)
	f("ech", i.ECH)
	f("name", i.Name)
	f("key_id", i.KeyID)
	f("user_id", i.UserID)
	f("expires", i.Expires)
	if i.UserID != "" {
		f("mbit", fmt.Sprint(i.Mbit))
	}
	fmt.Fprintf(&b, "has_secret=%v\nhello_key=%v\n", i.HasSecret, i.HelloKey)
	return b.String()
}

// runPairInfo decodes the codes or share lines given as arguments, or one per line on stdin (-), and
// prints them without any secret. Used by the installer tests and for checking what a line carries.
func runPairInfo(args []string) {
	fs := flag.NewFlagSet("pair-info", flag.ExitOnError)
	asJSON := fs.Bool("json", false, "print one JSON object per code")
	_ = fs.Parse(args)
	in := fs.Args()
	if len(in) == 0 || (len(in) == 1 && in[0] == "-") {
		b, err := io.ReadAll(io.LimitReader(os.Stdin, 1<<20))
		if err != nil {
			fatal(err)
		}
		in = nil
		for _, l := range strings.Split(string(b), "\n") {
			if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
				in = append(in, l)
			}
		}
	}
	if len(in) == 0 {
		fatal(fmt.Errorf("pair-info needs a code or share line (arguments or stdin)"))
	}
	for n, s := range in {
		i, err := infoOf(s)
		if err != nil {
			fatal(fmt.Errorf("code %d: %w", n+1, err))
		}
		if *asJSON {
			b, _ := json.Marshal(i)
			fmt.Println(string(b))
			continue
		}
		if n > 0 {
			fmt.Println()
		}
		fmt.Print(i.text())
	}
}
