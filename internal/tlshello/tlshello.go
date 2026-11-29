// Package tlshello parses TLS ClientHello records into the fields a DPI box can
// read, computes JA4 (FoxIO) and compares two sets of hellos structurally. It is
// used by the golden tests of the carrier package and by cmd/hellotool, which
// captures a real browser's hellos and prints the comparison table.
package tlshello

import (
	"bufio"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
)

// Extension is one extension as it appears on the wire.
type Extension struct {
	Type uint16
	Data []byte
}

// KeyShare is one entry of the key_share extension.
type KeyShare struct {
	Group uint16
	Len   int
}

// ECH is the outer encrypted_client_hello extension (a GREASE one when the
// client has no ECH config for the server).
type ECH struct {
	Type       uint8
	KDF, AEAD  uint16
	ConfigID   uint8
	EncLen     int
	PayloadLen int
}

// Hello is a parsed ClientHello.
type Hello struct {
	Raw           []byte // the whole TLS record
	RecordVersion uint16
	Version       uint16 // legacy_version
	SessionIDLen  int
	Ciphers       []uint16
	Compression   []byte
	Exts          []Extension

	SNI          string
	ALPN         []string
	ALPS         map[uint16][]string // codepoint -> protocols
	Groups       []uint16
	KeyShares    []KeyShare
	SigAlgs      []uint16
	Versions     []uint16
	PSKModes     []byte
	CertCompress []uint16
	ECH          *ECH
	PSK          bool
	PSKIdentLen  []int
	PSKBinderLen []int
	PaddingLen   int
}

// IsGREASE reports whether v is one of the 16 GREASE values of RFC 8701.
func IsGREASE(v uint16) bool { return v&0x0f0f == 0x0a0a && v>>8 == v&0xff }

// Parse parses one TLS record holding a ClientHello. The hello must fit in that
// record (browsers never split it).
func Parse(rec []byte) (*Hello, error) {
	h := &Hello{Raw: rec, ALPS: map[uint16][]string{}}
	r := reader(rec)
	typ, ok := r.u8()
	if !ok || typ != 0x16 {
		return nil, errors.New("not a handshake record")
	}
	h.RecordVersion, _ = r.u16()
	body, ok := r.vec16()
	if !ok {
		return nil, errors.New("truncated record")
	}
	r = reader(body)
	if t, ok := r.u8(); !ok || t != 1 {
		return nil, errors.New("not a ClientHello")
	}
	msg, ok := r.vec24()
	if !ok {
		return nil, errors.New("truncated ClientHello")
	}
	r = reader(msg)
	h.Version, _ = r.u16()
	if _, ok := r.take(32); !ok {
		return nil, errors.New("truncated random")
	}
	sid, ok := r.vec8()
	if !ok {
		return nil, errors.New("truncated session id")
	}
	h.SessionIDLen = len(sid)
	cs, ok := r.vec16()
	if !ok {
		return nil, errors.New("truncated cipher suites")
	}
	for c := reader(cs); len(c) >= 2; {
		v, _ := c.u16()
		h.Ciphers = append(h.Ciphers, v)
	}
	if h.Compression, ok = r.vec8(); !ok {
		return nil, errors.New("truncated compression methods")
	}
	exts, ok := r.vec16()
	if !ok {
		return h, nil
	}
	for e := reader(exts); len(e) > 0; {
		t, ok1 := e.u16()
		d, ok2 := e.vec16()
		if !ok1 || !ok2 {
			return nil, errors.New("truncated extension")
		}
		h.Exts = append(h.Exts, Extension{t, d})
		h.parseExt(t, d)
	}
	return h, nil
}

func (h *Hello) parseExt(t uint16, d []byte) {
	r := reader(d)
	switch t {
	case 0:
		l, _ := r.vec16()
		lr := reader(l)
		if _, ok := lr.u8(); ok {
			n, _ := lr.vec16()
			h.SNI = string(n)
		}
	case 16:
		l, _ := r.vec16()
		for lr := reader(l); len(lr) > 0; {
			p, ok := lr.vec8()
			if !ok {
				break
			}
			h.ALPN = append(h.ALPN, string(p))
		}
	case 17513, 17613: // application_settings (ALPS), old and new codepoint
		l, _ := r.vec16()
		var ps []string
		for lr := reader(l); len(lr) > 0; {
			p, ok := lr.vec8()
			if !ok {
				break
			}
			ps = append(ps, string(p))
		}
		h.ALPS[t] = ps
	case 10:
		l, _ := r.vec16()
		for lr := reader(l); len(lr) >= 2; {
			v, _ := lr.u16()
			h.Groups = append(h.Groups, v)
		}
	case 51:
		l, _ := r.vec16()
		for lr := reader(l); len(lr) >= 4; {
			g, _ := lr.u16()
			k, _ := lr.vec16()
			h.KeyShares = append(h.KeyShares, KeyShare{g, len(k)})
		}
	case 13:
		l, _ := r.vec16()
		for lr := reader(l); len(lr) >= 2; {
			v, _ := lr.u16()
			h.SigAlgs = append(h.SigAlgs, v)
		}
	case 43:
		l, _ := r.vec8()
		for lr := reader(l); len(lr) >= 2; {
			v, _ := lr.u16()
			h.Versions = append(h.Versions, v)
		}
	case 45:
		h.PSKModes, _ = r.vec8()
	case 27:
		l, _ := r.vec8()
		for lr := reader(l); len(lr) >= 2; {
			v, _ := lr.u16()
			h.CertCompress = append(h.CertCompress, v)
		}
	case 0xfe0d:
		e := &ECH{}
		e.Type, _ = r.u8()
		e.KDF, _ = r.u16()
		e.AEAD, _ = r.u16()
		e.ConfigID, _ = r.u8()
		enc, _ := r.vec16()
		pl, _ := r.vec16()
		e.EncLen, e.PayloadLen = len(enc), len(pl)
		h.ECH = e
	case 41:
		h.PSK = true
		ids, _ := r.vec16()
		for ir := reader(ids); len(ir) > 0; {
			id, ok := ir.vec16()
			if !ok {
				break
			}
			h.PSKIdentLen = append(h.PSKIdentLen, len(id))
			_, _ = ir.take(4) // obfuscated_ticket_age
		}
		bs, _ := r.vec16()
		for br := reader(bs); len(br) > 0; {
			b, ok := br.vec8()
			if !ok {
				break
			}
			h.PSKBinderLen = append(h.PSKBinderLen, len(b))
		}
	case 21:
		h.PaddingLen = len(d)
	}
}

// ExtTypes lists the extension types in wire order.
func (h *Hello) ExtTypes() []uint16 {
	ts := make([]uint16, len(h.Exts))
	for i, e := range h.Exts {
		ts[i] = e.Type
	}
	return ts
}

// Has reports whether the hello carries extension t.
func (h *Hello) Has(t uint16) bool {
	for _, e := range h.Exts {
		if e.Type == t {
			return true
		}
	}
	return false
}

// Ext returns the data of extension t.
func (h *Hello) Ext(t uint16) ([]byte, bool) {
	for _, e := range h.Exts {
		if e.Type == t {
			return e.Data, true
		}
	}
	return nil, false
}

func noGREASE(v []uint16) []uint16 {
	var out []uint16
	for _, x := range v {
		if !IsGREASE(x) {
			out = append(out, x)
		}
	}
	return out
}

func hex4(v []uint16) string {
	s := make([]string, len(v))
	for i, x := range v {
		s[i] = fmt.Sprintf("%04x", x)
	}
	return strings.Join(s, ",")
}

func hash12(s string) string {
	if s == "" {
		return "000000000000"
	}
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])[:12]
}

// JA4a is the readable first part of JA4: protocol, TLS version, SNI, number of
// cipher suites and extensions, first ALPN value.
func (h *Hello) JA4a() string {
	ver := h.Version
	if vs := noGREASE(h.Versions); len(vs) > 0 {
		ver = vs[0]
		for _, v := range vs {
			if v > ver {
				ver = v
			}
		}
	}
	vstr := map[uint16]string{0x0304: "13", 0x0303: "12", 0x0302: "11", 0x0301: "10", 0x0300: "s3"}[ver]
	if vstr == "" {
		vstr = "00"
	}
	sni := "i"
	if h.Has(0) {
		sni = "d"
	}
	nc := len(noGREASE(h.Ciphers))
	ne := len(noGREASE(h.ExtTypes()))
	alpn := "00"
	if len(h.ALPN) > 0 && h.ALPN[0] != "" {
		a := h.ALPN[0]
		alpn = string(a[0]) + string(a[len(a)-1])
	}
	return fmt.Sprintf("t%s%s%02d%02d%s", vstr, sni, min(nc, 99), min(ne, 99), alpn)
}

// JA4b is the hash of the sorted cipher suites without GREASE.
func (h *Hello) JA4b() string {
	cs := noGREASE(h.Ciphers)
	sort.Slice(cs, func(i, j int) bool { return cs[i] < cs[j] })
	return hash12(hex4(cs))
}

// JA4c is the hash of the sorted extensions (without SNI, ALPN and GREASE) and
// the signature algorithms in wire order. keepSigalgGREASE keeps a GREASE value
// in the signature-algorithm list, which makes Chrome's JA4_c vary per
// connection; tools differ here, so both forms are reported.
func (h *Hello) JA4c(keepSigalgGREASE bool) string {
	var es []uint16
	for _, t := range noGREASE(h.ExtTypes()) {
		if t != 0 && t != 16 {
			es = append(es, t)
		}
	}
	sort.Slice(es, func(i, j int) bool { return es[i] < es[j] })
	sa := h.SigAlgs
	if !keepSigalgGREASE {
		sa = noGREASE(sa)
	}
	s := hex4(es)
	if len(sa) > 0 {
		s += "_" + hex4(sa)
	}
	return hash12(s)
}

// JA4 is the full fingerprint (JA4_c with GREASE signature algorithms dropped).
func (h *Hello) JA4() string { return h.JA4a() + "_" + h.JA4b() + "_" + h.JA4c(false) }

// ReadFile reads hellos stored one hex record per line ('#' starts a comment).
func ReadFile(path string) ([]*Hello, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return Read(f)
}

// Read reads hellos stored one hex record per line ('#' starts a comment).
func Read(rd io.Reader) ([]*Hello, error) {
	var out []*Hello
	sc := bufio.NewScanner(rd)
	sc.Buffer(make([]byte, 1<<16), 1<<20)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		b, err := hex.DecodeString(line)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", n, err)
		}
		h, err := Parse(b)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", n, err)
		}
		out = append(out, h)
	}
	return out, sc.Err()
}

// reader is a minimal big-endian cursor.
type reader []byte

func (r *reader) take(n int) ([]byte, bool) {
	if len(*r) < n {
		return nil, false
	}
	b := (*r)[:n]
	*r = (*r)[n:]
	return b, true
}

func (r *reader) u8() (uint8, bool) {
	b, ok := r.take(1)
	if !ok {
		return 0, false
	}
	return b[0], true
}

func (r *reader) u16() (uint16, bool) {
	b, ok := r.take(2)
	if !ok {
		return 0, false
	}
	return binary.BigEndian.Uint16(b), true
}

func (r *reader) vec8() ([]byte, bool) {
	n, ok := r.u8()
	if !ok {
		return nil, false
	}
	return r.take(int(n))
}

func (r *reader) vec16() ([]byte, bool) {
	n, ok := r.u16()
	if !ok {
		return nil, false
	}
	return r.take(int(n))
}

func (r *reader) vec24() ([]byte, bool) {
	b, ok := r.take(3)
	if !ok {
		return nil, false
	}
	return r.take(int(b[0])<<16 | int(b[1])<<8 | int(b[2]))
}
