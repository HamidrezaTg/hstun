// Package diag builds the diagnostics report a subscription's server may ask for (schema v1, docs/diagnostics.md) and scrubs every
// line of text that goes into it. It mirrors android/shared/.../data/Diagnostics.kt; the tests carry the app's cases. The report holds
// no destination hosts, IP addresses or names (but the path's own server and edges), no secrets and no device identifiers.
package diag

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Go's regexp has no look-around. The three look-behinds are checked by hand (prevOK, with the search resuming one rune later when the
// character before a match is not allowed, which is what the backtracking engine does), and the look-aheads are written into the
// pattern as a final alternative that is put back (nextNonWord).
var (
	uriRe      = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.\-]*://\S+`)
	hostPortRe = regexp.MustCompile(`((?:[A-Za-z0-9\-]+\.)+[A-Za-z]{2,}|\d{1,3}(?:\.\d{1,3}){3}|\[[0-9A-Fa-f:.]+\]):\d{2,5}\b`)
	ipv4Re     = regexp.MustCompile(`(\d{1,3}(?:\.\d{1,3}){3})(\W|$)`)
	ipv6Re     = regexp.MustCompile(`[0-9A-Fa-f:]{2,}`)
	hostRe     = regexp.MustCompile(`((?:[A-Za-z0-9](?:[A-Za-z0-9\-]{0,61}[A-Za-z0-9])?\.)+[A-Za-z]{2,24})([^\w\-]|$)`)
	secretRe   = regexp.MustCompile(`[A-Za-z0-9+/_=\-]{24,}`)
	pairRe     = regexp.MustCompile(`hstun-(?:pair|join):\S+`)
	pathRe     = regexp.MustCompile(`/[A-Za-z0-9_\-.]{6,}`)
	mailRe     = regexp.MustCompile(`\S+@\S+`)
	timeRe     = regexp.MustCompile(`^\d{2}:\d{2}:\d{2} `)
	srcFileRe  = regexp.MustCompile(`^[A-Za-z0-9_$]+\.(?:kt|java|go|kts)$`)
	javaNameRe = regexp.MustCompile(`^(?:[a-z_][a-z0-9_]*\.)+[A-Z][A-Za-z0-9_$]*(?:\.[A-Za-z_<][A-Za-z0-9_$<>]*)?$`)
)

func isWord(r rune) bool {
	return r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z'
}

// prevOK says whether the character before position i is allowed to precede a match (bad: the set of characters given).
func prevOK(s string, i int, bad func(rune) bool) bool {
	if i == 0 {
		return true
	}
	r, _ := utf8.DecodeLastRuneInString(s[:i])
	return !bad(r)
}

// replaceAll replaces each match of re in s with f(match groups) when the character before the match passes prevOK; a rejected match
// is retried one rune later (as an engine with a look-behind would). Group 0 is the whole match; keep(g) tells how much of the match
// is the replaced part (the rest, a consumed look-ahead character, is copied).
func replaceAll(s string, re *regexp.Regexp, bad func(rune) bool, f func(g []string) string) string {
	var b strings.Builder
	pos := 0
	for pos <= len(s) {
		m := re.FindStringSubmatchIndex(s[pos:])
		if m == nil {
			break
		}
		start := pos + m[0]
		if bad != nil && !prevOK(s, start, bad) {
			_, w := utf8.DecodeRuneInString(s[start:])
			if w == 0 {
				w = 1
			}
			b.WriteString(s[pos : start+w])
			pos = start + w
			continue
		}
		g := make([]string, len(m)/2)
		for i := range g {
			if m[2*i] >= 0 {
				g[i] = s[pos+m[2*i] : pos+m[2*i+1]]
			}
		}
		b.WriteString(s[pos:start])
		b.WriteString(f(g))
		end := pos + m[1]
		if end == pos+m[0] { // an empty match cannot advance
			end++
		}
		pos = end
	}
	if pos < len(s) {
		b.WriteString(s[pos:])
	}
	return b.String()
}

func badBeforeHostPort(r rune) bool { return isWord(r) || r == '.' || r == '-' }
func badBeforeIPv4(r rune) bool     { return isWord(r) || r == '.' }
func badBeforeHost(r rune) bool     { return isWord(r) || r == '@' || r == '.' || r == '-' }
func badBeforePath(r rune) bool     { return isWord(r) || r == '.' || r == ':' }

func hostAllowed(h string, allowed map[string]bool) bool {
	return allowed[strings.ToLower(strings.Trim(h, "[]"))]
}

func lowerSet(in map[string]bool) map[string]bool {
	out := make(map[string]bool, len(in))
	for k := range in {
		out[strings.ToLower(k)] = true
	}
	return out
}

// hostPortNotAllowed is true when text names an address with a port that is not allowed.
func hostPortNotAllowed(text string, allowed map[string]bool, stack bool) bool {
	found := false
	replaceAll(text, hostPortRe, badBeforeHostPort, func(g []string) string {
		if !hostAllowed(g[1], allowed) && !(stack && srcFileRe.MatchString(g[1])) {
			found = true
		}
		return g[0]
	})
	return found
}

// ScrubLog cleans one line of log text: ok is false (drop it) when it names a destination (an address with a port or a URL that is
// not one of allowed, our server and edge names); otherwise every IPv4 and IPv6 address and host name that is not allowed becomes "x",
// and so do long secret-looking tokens, pair codes, secret paths and e-mail-like words. A leading "HH:MM:SS " stays.
func ScrubLog(line string, allowed map[string]bool) (string, bool) {
	low := lowerSet(allowed)
	time := timeRe.FindString(line)
	text := strings.TrimPrefix(line, time)
	if uriRe.MatchString(text) || hostPortNotAllowed(text, low, false) {
		return "", false
	}
	return time + scrubText(text, low, false), true
}

// MaxStack is the longest scrubbed stack.
const MaxStack = 8 * 1024

// ScrubStack cleans a stack trace: lines are never dropped (a line that would be becomes "x"), and Java-style class and method names
// are kept. The result is at most MaxStack bytes.
func ScrubStack(stack string, allowed map[string]bool) string {
	low := lowerSet(allowed)
	lines := strings.Split(stack, "\n")
	for i, l := range lines {
		if uriRe.MatchString(l) || hostPortNotAllowed(l, low, true) {
			l = uriRe.ReplaceAllString(l, "x")
			l = replaceAll(l, hostPortRe, badBeforeHostPort, func(g []string) string {
				// a source position "(Foo.kt:118)" in a stack frame looks like host:port but is not one (the Kotlin version of
				// this port would blank it; the frame's shape is what the docs promise to keep)
				if hostAllowed(g[1], low) || srcFileRe.MatchString(g[1]) {
					return g[0]
				}
				return "x"
			})
		}
		lines[i] = scrubText(l, low, true)
	}
	out := strings.Join(lines, "\n")
	if len(out) > MaxStack {
		out = out[:MaxStack]
		for !utf8.ValidString(out) {
			out = out[:len(out)-1]
		}
	}
	return out
}

func scrubText(text string, allowed map[string]bool, stack bool) string {
	s := pairRe.ReplaceAllString(text, "x")
	s = mailRe.ReplaceAllStringFunc(s, func(m string) string {
		if stack && javaNameRe.MatchString(beforeParen(m)) {
			return m
		}
		return "x"
	})
	s = replaceAll(s, ipv4Re, badBeforeIPv4, func(g []string) string {
		if allowed[strings.ToLower(g[1])] {
			return g[0]
		}
		return "x" + g[2]
	})
	s = ipv6Re.ReplaceAllStringFunc(s, func(t string) string {
		colons := strings.Count(t, ":")
		// "::" or a full eight-group address; a clock time (12:34:56) has neither
		if colons >= 2 && (strings.Contains(t, "::") || colons == 7) {
			if allowed[strings.ToLower(t)] {
				return t
			}
			return "x"
		}
		return t
	})
	s = replaceAll(s, hostRe, badBeforeHost, func(g []string) string {
		t := g[1]
		switch {
		case allowed[strings.ToLower(t)]:
			return t + g[2]
		case stack && (javaNameRe.MatchString(t) || srcFileRe.MatchString(t)):
			return t + g[2]
		}
		return "x" + g[2]
	})
	s = secretRe.ReplaceAllStringFunc(s, func(m string) string {
		if stack && javaNameRe.MatchString(m) {
			return m
		}
		return "x"
	})
	return replaceAll(s, pathRe, badBeforePath, func([]string) string { return "/x" })
}

func beforeParen(s string) string {
	if i := strings.IndexByte(s, '('); i >= 0 {
		return s[:i]
	}
	return s
}

var _ = unicode.IsSpace
