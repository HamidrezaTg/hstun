package decoy

import (
	"crypto/sha256"
	"encoding/binary"
	"strings"
	"unicode"
)

// rng is a small deterministic generator (splitmix64) seeded from a hash of
// its labels. It is ours, not math/rand, so a given seed produces the same site
// with every Go release. Separate labels give independent streams: adding a
// post never changes the text of another.
type rng struct{ s uint64 }

func newRNG(parts ...string) *rng {
	h := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return &rng{s: binary.LittleEndian.Uint64(h[:8])}
}

func (r *rng) next() uint64 {
	r.s += 0x9e3779b97f4a7c15
	z := r.s
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

func (r *rng) intn(n int) int {
	if n <= 1 {
		return 0
	}
	return int(r.next() % uint64(n))
}

// between returns a number in [lo, hi].
func (r *rng) between(lo, hi int) int { return lo + r.intn(hi-lo+1) }

func (r *rng) chance(percent int) bool { return r.intn(100) < percent }

func (r *rng) pick(xs []string) string { return xs[r.intn(len(xs))] }

// sample returns k distinct elements of xs in random order (all of them if k >= len).
func (r *rng) sample(xs []string, k int) []string {
	c := append([]string(nil), xs...)
	for i := len(c) - 1; i > 0; i-- {
		j := r.intn(i + 1)
		c[i], c[j] = c[j], c[i]
	}
	if k < len(c) {
		c = c[:k]
	}
	return c
}

// fill replaces every {slot} in tpl with a random entry of vocab[slot]; each
// occurrence is drawn on its own. Unknown slots stay as they are (a test
// checks that no template uses one).
func (r *rng) fill(tpl string, vocab map[string][]string) string {
	var b strings.Builder
	for {
		i := strings.IndexByte(tpl, '{')
		if i < 0 {
			b.WriteString(tpl)
			break
		}
		j := strings.IndexByte(tpl[i:], '}')
		if j < 0 {
			b.WriteString(tpl)
			break
		}
		b.WriteString(tpl[:i])
		key := tpl[i+1 : i+j]
		if xs := vocab[key]; len(xs) > 0 {
			b.WriteString(r.fill(r.pick(xs), vocab))
		} else {
			b.WriteString(tpl[i : i+j+1])
		}
		tpl = tpl[i+j+1:]
	}
	return fixArticles(b.String())
}

// fixArticles turns "a" into "an" before a vowel ("a oversized tool").
func fixArticles(s string) string {
	w := strings.Split(s, " ")
	for i := 0; i+1 < len(w); i++ {
		if (w[i] == "a" || w[i] == "A") && w[i+1] != "" && strings.ContainsRune("aeiouAEIOU", rune(w[i+1][0])) && !strings.HasPrefix(strings.ToLower(w[i+1]), "u") {
			w[i] += "n"
		}
	}
	return strings.Join(w, " ")
}

func capFirst(s string) string {
	for i, c := range s {
		return string(unicode.ToUpper(c)) + s[i+len(string(c)):]
	}
	return s
}

// titleCase capitalises the words of a heading except short joining words.
func titleCase(s string) string {
	small := map[string]bool{"a": true, "an": true, "the": true, "and": true, "or": true, "of": true, "in": true, "on": true, "to": true, "for": true, "with": true, "at": true, "by": true, "from": true}
	w := strings.Fields(s)
	for i, x := range w {
		if i == 0 || !small[x] {
			w[i] = capFirst(x)
		}
	}
	return strings.Join(w, " ")
}

func slugify(s string) string {
	var b strings.Builder
	dash := false
	words := 0
	for _, c := range strings.ToLower(s) {
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' {
			if dash && b.Len() > 0 {
				words++
				if words >= 6 {
					break
				}
				b.WriteByte('-')
			}
			dash = false
			b.WriteRune(c)
		} else {
			dash = true
		}
	}
	return b.String()
}
