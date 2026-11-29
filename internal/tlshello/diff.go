package tlshello

import (
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Mode says how a metric is compared between two sets of hellos.
type Mode int

const (
	Exact  Mode = iota // the sets of observed values must be equal
	Subset             // every value of the second set must occur in the first (random choice from a fixed menu)
	Info               // shown, never a difference (sizes, ticket lengths, how often the order changed)
)

// Metric is one row of the comparison.
type Metric struct {
	Name string
	Mode Mode
	Of   func(*Hello) string
}

func pos(i, n int) string {
	if i < n/2 {
		return strconv.Itoa(i)
	}
	return strconv.Itoa(i - n)
}

func greasePos(v []uint16) string {
	var s []string
	for i, x := range v {
		if IsGREASE(x) {
			s = append(s, pos(i, len(v)))
		}
	}
	if s == nil {
		return "none"
	}
	return strings.Join(s, ",")
}

func names(v []uint16) string {
	if len(v) == 0 {
		return "-"
	}
	return hex4(v)
}

// skipRaw lists extensions that are reported by their parsed fields, or that
// carry per-connection random data, rather than as raw bytes.
var skipRaw = map[uint16]bool{0: true, 10: true, 13: true, 16: true, 41: true, 43: true, 51: true, 21: true, 0xfe0d: true, 17513: true, 17613: true}

// Metrics is the comparison table. Values that are random per connection by
// design (GREASE values, key material, the extension permutation) are reduced
// to what is structural about them: positions, lengths, and whether they vary.
var Metrics = []Metric{
	{"record/legacy version", Exact, func(h *Hello) string { return fmt.Sprintf("%04x/%04x", h.RecordVersion, h.Version) }},
	{"session id length", Exact, func(h *Hello) string { return strconv.Itoa(h.SessionIDLen) }},
	{"compression", Exact, func(h *Hello) string { return hex.EncodeToString(h.Compression) }},
	{"JA4_a", Exact, (*Hello).JA4a},
	{"JA4_b", Exact, (*Hello).JA4b},
	{"JA4_c (sigalg GREASE dropped)", Exact, func(h *Hello) string { return h.JA4c(false) }},
	{"JA4_c (sigalg GREASE kept)", Info, func(h *Hello) string { return h.JA4c(true) }},
	{"cipher suites (no GREASE)", Exact, func(h *Hello) string { return names(noGREASE(h.Ciphers)) }},
	{"cipher GREASE position", Exact, func(h *Hello) string { return greasePos(h.Ciphers) }},
	{"extension set (sorted, no GREASE)", Exact, func(h *Hello) string {
		es := noGREASE(h.ExtTypes())
		sort.Slice(es, func(i, j int) bool { return es[i] < es[j] })
		return names(es)
	}},
	{"extension GREASE positions", Exact, func(h *Hello) string { return greasePos(h.ExtTypes()) }},
	{"GREASE extension payloads", Exact, func(h *Hello) string {
		var s []string
		for _, e := range h.Exts {
			if IsGREASE(e.Type) {
				s = append(s, fmt.Sprintf("%q", hex.EncodeToString(e.Data)))
			}
		}
		return strings.Join(s, ",")
	}},
	{"last extension", Exact, func(h *Hello) string {
		if len(h.Exts) == 0 {
			return "-"
		}
		t := h.Exts[len(h.Exts)-1].Type
		if IsGREASE(t) {
			return "GREASE"
		}
		return fmt.Sprintf("%04x", t)
	}},
	{"extension order (permutation)", Info, func(h *Hello) string { return hex4(noGREASE(h.ExtTypes())) }},
	{"signature algorithms (no GREASE)", Exact, func(h *Hello) string { return names(noGREASE(h.SigAlgs)) }},
	{"signature algorithm GREASE position", Exact, func(h *Hello) string { return greasePos(h.SigAlgs) }},
	{"supported groups (no GREASE)", Exact, func(h *Hello) string { return names(noGREASE(h.Groups)) }},
	{"group GREASE position", Exact, func(h *Hello) string { return greasePos(h.Groups) }},
	{"key shares (group:length)", Exact, func(h *Hello) string {
		var s []string
		for _, k := range h.KeyShares {
			g := fmt.Sprintf("%04x", k.Group)
			if IsGREASE(k.Group) {
				g = "GREASE"
			}
			s = append(s, fmt.Sprintf("%s:%d", g, k.Len))
		}
		return strings.Join(s, ",")
	}},
	{"supported versions", Exact, func(h *Hello) string {
		return names(noGREASE(h.Versions)) + " grease@" + greasePos(h.Versions)
	}},
	{"ALPN", Exact, func(h *Hello) string {
		if h.ALPN == nil {
			return "-"
		}
		return strings.Join(h.ALPN, ",")
	}},
	{"ALPS", Exact, func(h *Hello) string {
		var s []string
		for t, p := range h.ALPS {
			s = append(s, fmt.Sprintf("%d:%s", t, strings.Join(p, ",")))
		}
		sort.Strings(s)
		if s == nil {
			return "-"
		}
		return strings.Join(s, " ")
	}},
	{"compress_certificate", Exact, func(h *Hello) string { return names(h.CertCompress) }},
	{"psk_key_exchange_modes", Exact, func(h *Hello) string { return hex.EncodeToString(h.PSKModes) }},
	{"ECH (type/kdf/aead/enc length)", Exact, func(h *Hello) string {
		if h.ECH == nil {
			return "-"
		}
		e := h.ECH
		return fmt.Sprintf("%d/%04x/%04x/%d", e.Type, e.KDF, e.AEAD, e.EncLen)
	}},
	{"ECH payload length", Subset, func(h *Hello) string {
		if h.ECH == nil {
			return "-"
		}
		return strconv.Itoa(h.ECH.PayloadLen)
	}},
	{"pre_shared_key", Exact, func(h *Hello) string {
		if !h.PSK {
			return "absent"
		}
		return fmt.Sprintf("%d identity, binder %v", len(h.PSKIdentLen), h.PSKBinderLen)
	}},
	{"PSK identity length", Info, func(h *Hello) string { return fmt.Sprint(h.PSKIdentLen) }},
	{"padding", Exact, func(h *Hello) string {
		if !h.Has(21) {
			return "absent"
		}
		return "present"
	}},
	{"other extension payloads", Exact, func(h *Hello) string {
		var s []string
		for _, e := range h.Exts {
			if !skipRaw[e.Type] && !IsGREASE(e.Type) {
				s = append(s, fmt.Sprintf("%04x=%s", e.Type, hex.EncodeToString(e.Data)))
			}
		}
		sort.Strings(s)
		return strings.Join(s, " ")
	}},
	{"SNI length", Info, func(h *Hello) string { return strconv.Itoa(len(h.SNI)) }},
	{"record size", Info, func(h *Hello) string { return strconv.Itoa(len(h.Raw)) }},
}

// values counts the distinct values of m over hs.
func values(hs []*Hello, m Metric) map[string]int {
	out := map[string]int{}
	for _, h := range hs {
		out[m.Of(h)]++
	}
	return out
}

func show(v map[string]int, n int) string {
	if len(v) == 0 {
		return "(none)"
	}
	if len(v) > 4 {
		return fmt.Sprintf("%d distinct values in %d hellos", len(v), n)
	}
	keys := make([]string, 0, len(v))
	for k := range v {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var s []string
	for _, k := range keys {
		if len(v) == 1 {
			s = append(s, k)
		} else {
			s = append(s, fmt.Sprintf("%s (x%d)", k, v[k]))
		}
	}
	return strings.Join(s, " | ")
}

// Diff compares b against the reference a and returns the names of the metrics
// that differ structurally, with a human-readable line each.
func Diff(a, b []*Hello) []string {
	var out []string
	for _, m := range Metrics {
		if m.Mode == Info {
			continue
		}
		va, vb := values(a, m), values(b, m)
		bad := false
		for k := range vb {
			if va[k] == 0 {
				bad = true
			}
		}
		if m.Mode == Exact {
			for k := range va {
				if vb[k] == 0 {
					bad = true
				}
			}
		}
		if bad {
			out = append(out, fmt.Sprintf("%s:\n    reference: %s\n    compared:  %s", m.Name, show(va, len(a)), show(vb, len(b))))
		}
	}
	return out
}

// Report prints the table for a (and b, when given), one metric per row, with
// "=" for rows where b matches a structurally and "DIFF" where it does not.
func Report(nameA string, a []*Hello, nameB string, b []*Hello) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "# %s: %d hellos", nameA, len(a))
	if b != nil {
		fmt.Fprintf(&sb, "; %s: %d hellos", nameB, len(b))
	}
	sb.WriteString("\n")
	for _, m := range Metrics {
		va := values(a, m)
		if b == nil {
			fmt.Fprintf(&sb, "%-38s %s\n", m.Name, show(va, len(a)))
			continue
		}
		vb := values(b, m)
		mark := "="
		if d := Diff(a, b); m.Mode == Info {
			mark = " "
		} else {
			for _, line := range d {
				if strings.HasPrefix(line, m.Name+":") {
					mark = "DIFF"
				}
			}
		}
		fmt.Fprintf(&sb, "%-4s %-38s\n       %-10s %s\n       %-10s %s\n", mark, m.Name, nameA, show(va, len(a)), nameB, show(vb, len(b)))
	}
	sb.WriteString(histogram(nameA, a))
	if b != nil {
		sb.WriteString(histogram(nameB, b))
	}
	return sb.String()
}

func histogram(name string, hs []*Hello) string {
	c := map[int]int{}
	for _, h := range hs {
		c[len(h.Raw)]++
	}
	ks := make([]int, 0, len(c))
	for k := range c {
		ks = append(ks, k)
	}
	sort.Ints(ks)
	var s []string
	for _, k := range ks {
		s = append(s, fmt.Sprintf("%d:%d", k, c[k]))
	}
	return fmt.Sprintf("size histogram %-10s bytes:count %s\n", name, strings.Join(s, " "))
}
