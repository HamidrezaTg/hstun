// Package subs renders a user's hstun lines as a subscription body and builds the title headers.
package subs

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"strings"
)

// Encode renders lines as the base64 body clients expect.
func Encode(lines []string) []byte {
	raw := strings.Join(lines, "\n")
	return []byte(base64.StdEncoding.EncodeToString([]byte(raw)))
}

// Plain renders lines one per line.
func Plain(lines []string) []byte {
	if len(lines) == 0 {
		return nil
	}
	return []byte(strings.Join(lines, "\n") + "\n")
}

// HStunEntry is a PTunnel-specific JSON element; other clients ignore it.
type HStunEntry struct {
	HStun   string `json:"hstun"`
	Remarks string `json:"remarks"`
}

// JSON renders the hstun lines as the JSON array PTunnel can also read: one HStunEntry per line.
func JSON(hstun []HStunLine) ([]byte, error) {
	out := []HStunEntry{}
	for _, h := range hstun {
		out = append(out, HStunEntry{HStun: h.Line, Remarks: h.Name})
	}
	return json.Marshal(out)
}

// HStunLine is a line with its display name.
type HStunLine struct{ Name, Line string }

// FilenameFor builds a safe ASCII attachment name from a title.
func FilenameFor(title string) string {
	var b strings.Builder
	for _, r := range title {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
			b.WriteRune(r)
		case r == ' ':
			b.WriteByte('_')
		}
	}
	s := strings.Trim(b.String(), ".")
	if s == "" {
		s = "sub"
	}
	if len(s) > 64 {
		s = s[:64]
	}
	return s
}

// ContentDisposition is the header value for a title.
func ContentDisposition(title string) string {
	v := `attachment; filename="` + FilenameFor(title) + `"`
	if FilenameFor(title) != title && title != "" {
		v += "; filename*=UTF-8''" + url.PathEscape(title)
	}
	return v
}

// TitleHeader encodes a configured title for Profile-Title: plain when ASCII, else base64:.
func TitleHeader(title string) string {
	for _, r := range title {
		if r > 126 || r < 32 {
			return "base64:" + base64.StdEncoding.EncodeToString([]byte(title))
		}
	}
	return title
}

// TitleText returns the readable title from a Profile-Title header value.
func TitleText(h string) string {
	if v, ok := strings.CutPrefix(h, "base64:"); ok {
		if b, err := base64.StdEncoding.DecodeString(v); err == nil {
			return string(b)
		}
	}
	return h
}
