package decoy

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func get(h http.Handler, method, target string, hdr ...string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(method, target, nil)
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	h.ServeHTTP(rec, req)
	return rec
}

// The built-in site (no decoy_dir) is a generated one, and NotFound inside a
// wrapped handler answers with exactly the page the site gives a missing path.
func TestBuiltInSite(t *testing.T) {
	h := Handler("")
	r := get(h, "GET", "/")
	if r.Code != 200 || !strings.Contains(r.Body.String(), "<h1>") || !strings.HasPrefix(r.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("index: %d %q", r.Code, r.Body.String())
	}
	ref := get(h, "GET", "/definitely-missing")
	if ref.Code != 404 || !strings.Contains(ref.Body.String(), "<html") {
		t.Fatalf("404: %d %q", ref.Code, ref.Body.String())
	}
	for _, p := range []string{"/hs/ws", "/anything", "/.git/config", "/a/../../etc/passwd", "/404.html"} {
		r := get(h, "GET", p)
		if r.Code != 404 || r.Body.String() != ref.Body.String() {
			t.Fatalf("%s: %d %q", p, r.Code, r.Body.String())
		}
	}
	if r := get(h, "POST", "/"); r.Code != 404 || r.Body.String() != ref.Body.String() {
		t.Fatalf("POST /: %d", r.Code)
	}
	// a carrier's NotFound under the same Wrap gives the same page
	s, err := New("", "")
	if err != nil {
		t.Fatal(err)
	}
	carrier := s.Wrap(http.HandlerFunc(NotFound))
	if r := get(carrier, "GET", "/hs/ws"); r.Code != 404 || r.Body.String() != string(s.nf) {
		t.Fatalf("carrier NotFound: %d %q", r.Code, r.Body.String())
	}
	if r := get(http.HandlerFunc(NotFound), "GET", "/x"); r.Body.String() != notFoundPage {
		t.Fatal("NotFound without a site must give the plain page")
	}
	for _, r := range []*httptest.ResponseRecorder{get(h, "GET", "/"), get(h, "GET", "/nope")} {
		if r.Header().Get("Server") != "" {
			t.Fatalf("Server header leaked: %q", r.Header().Get("Server"))
		}
	}
	// stable across restarts: a second instance gives the same ETag
	a := get(h, "GET", "/").Header().Get("ETag")
	if b := get(Handler(""), "GET", "/").Header().Get("ETag"); a == "" || a != b {
		t.Fatalf("ETag not stable: %q %q", a, b)
	}
}

func TestStaticDir(t *testing.T) {
	dir := t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.WriteFile(filepath.Join(dir, "index.html"), []byte("<h1>blog</h1>"), 0o644))
	must(os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello"), 0o644))
	must(os.WriteFile(filepath.Join(dir, ".secret"), []byte("x"), 0o644))
	must(os.Mkdir(filepath.Join(dir, "empty"), 0o755))
	must(os.Mkdir(filepath.Join(dir, "blog"), 0o755))
	must(os.WriteFile(filepath.Join(dir, "blog", "index.html"), []byte("<h1>post</h1>"), 0o644))
	h := Handler(dir)
	if r := get(h, "GET", "/"); r.Code != 200 || !strings.Contains(r.Body.String(), "blog") {
		t.Fatalf("/: %d %q", r.Code, r.Body.String())
	}
	if r := get(h, "GET", "/a.txt"); r.Code != 200 || r.Body.String() != "hello" || r.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Fatalf("/a.txt: %d %q %q", r.Code, r.Body.String(), r.Header().Get("Content-Type"))
	}
	if r := get(h, "GET", "/blog/"); r.Code != 200 || !strings.Contains(r.Body.String(), "post") {
		t.Fatalf("/blog/: %d %q", r.Code, r.Body.String())
	}
	if r := get(h, "GET", "/blog?x=1"); r.Code != 301 || r.Header().Get("Location") != "/blog/?x=1" {
		t.Fatalf("/blog: %d %q", r.Code, r.Header().Get("Location"))
	}
	for _, p := range []string{"/empty/", "/empty", "/missing", "/.secret", "/../etc/passwd"} {
		r := get(h, "GET", p)
		if r.Code != 404 || r.Body.String() != notFoundPage {
			t.Fatalf("%s: %d %q (want the standard 404, no listing)", p, r.Code, r.Body.String())
		}
	}
	if r := get(h, "HEAD", "/a.txt"); r.Code != 200 || r.Body.Len() != 0 {
		t.Fatalf("HEAD: %d len %d", r.Code, r.Body.Len())
	}
	// a 404.html in the directory becomes the answer for every missing path
	must(os.WriteFile(filepath.Join(dir, "404.html"), []byte("<html><h1>Lost?</h1></html>"), 0o644))
	for _, p := range []string{"/missing", "/404.html", "/empty/"} {
		if r := get(h, "GET", p); r.Code != 404 || r.Body.String() != "<html><h1>Lost?</h1></html>" {
			t.Fatalf("%s with 404.html: %d %q", p, r.Code, r.Body.String())
		}
	}
}

func TestServingHeaders(t *testing.T) {
	dir := t.TempDir()
	files, err := Generate(Options{Seed: "headers", Kind: "blog", Now: time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteDir(dir, files); err != nil {
		t.Fatal(err)
	}
	h := Handler(dir)
	r := get(h, "GET", "/")
	et, lm := r.Header().Get("ETag"), r.Header().Get("Last-Modified")
	if !regexp.MustCompile(`^"[0-9a-f]+-[0-9a-f]+"$`).MatchString(et) || lm == "" {
		t.Fatalf("ETag %q Last-Modified %q", et, lm)
	}
	if r.Header().Get("Vary") != "Accept-Encoding" || r.Header().Get("Content-Encoding") != "" {
		t.Fatalf("identity response: Vary %q CE %q", r.Header().Get("Vary"), r.Header().Get("Content-Encoding"))
	}
	if c := get(h, "GET", "/", "If-None-Match", et); c.Code != 304 {
		t.Fatalf("If-None-Match: %d", c.Code)
	}
	if c := get(h, "GET", "/", "If-Modified-Since", lm); c.Code != 304 {
		t.Fatalf("If-Modified-Since: %d", c.Code)
	}
	z := get(h, "GET", "/", "Accept-Encoding", "gzip, deflate, br")
	if z.Header().Get("Content-Encoding") != "gzip" || z.Header().Get("ETag") != "W/"+et {
		t.Fatalf("gzip: CE %q ETag %q", z.Header().Get("Content-Encoding"), z.Header().Get("ETag"))
	}
	zr, err := gzip.NewReader(bytes.NewReader(z.Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	plain, _ := io.ReadAll(zr)
	if string(plain) != r.Body.String() {
		t.Fatal("gzip body differs from the file")
	}
	if z2 := get(h, "GET", "/", "Accept-Encoding", "gzip"); !bytes.Equal(z2.Body.Bytes(), z.Body.Bytes()) {
		t.Fatal("gzip output is not the same every time")
	}
	if n := get(h, "GET", "/", "Accept-Encoding", "gzip;q=0"); n.Header().Get("Content-Encoding") != "" {
		t.Fatal("gzip;q=0 must not be gzipped")
	}
	for p, ct := range map[string]string{"/favicon.ico": "image/x-icon", "/favicon.svg": "image/svg+xml", "/robots.txt": "text/plain; charset=utf-8"} {
		if r := get(h, "GET", p); r.Code != 200 || r.Header().Get("Content-Type") != ct {
			t.Fatalf("%s: %d %q", p, r.Code, r.Header().Get("Content-Type"))
		}
	}
	if r := get(h, "GET", "/favicon.ico", "Range", "bytes=0-3"); r.Code != 206 || r.Body.String() != "\x00\x00\x01\x00" {
		t.Fatalf("range: %d %q", r.Code, r.Body.String())
	}
	// the generated 404 page answers missing paths, and NotFound through Wrap too
	page, _ := os.ReadFile(filepath.Join(dir, "404.html"))
	s, _ := New(dir, "")
	for _, hh := range []http.Handler{h, s.Wrap(http.HandlerFunc(NotFound))} {
		if r := get(hh, "POST", "/hs/h/o"); r.Code != 404 || r.Body.String() != string(page) || r.Header().Get("ETag") != "" {
			t.Fatalf("404: %d %q", r.Code, r.Body.String())
		}
	}
}

func TestCheckDir(t *testing.T) {
	if CheckDir(t.TempDir()) != nil {
		t.Fatal("dir should pass")
	}
	f := filepath.Join(t.TempDir(), "f")
	_ = os.WriteFile(f, nil, 0o644)
	if CheckDir(f) == nil || CheckDir(filepath.Join(f, "nope")) == nil {
		t.Fatal("file and missing path must fail")
	}
}

func TestReplaceKeepsPrevious(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "site")
	a, _ := Generate(Options{Seed: "one", Now: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)})
	b, _ := Generate(Options{Seed: "two", Now: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)})
	if res, err := Replace(dir, a, false); err != nil || res.Prev != "" {
		t.Fatalf("first: %+v %v", res, err)
	}
	if !IsGenerated(dir) {
		t.Fatal("a generated site has no marker")
	}
	ia, _ := os.ReadFile(filepath.Join(dir, "index.html"))
	res, err := Replace(dir, b, false)
	if err != nil || res.Prev != dir+".prev" {
		t.Fatalf("second: %+v %v", res, err)
	}
	ib, _ := os.ReadFile(filepath.Join(dir, "index.html"))
	ip, _ := os.ReadFile(filepath.Join(res.Prev, "index.html"))
	if bytes.Equal(ia, ib) || !bytes.Equal(ia, ip) {
		t.Fatal("new site not in place or old one not kept as .prev")
	}
	if _, err := Replace(dir, a, false); err != nil {
		t.Fatal(err)
	}
	ents, _ := os.ReadDir(filepath.Dir(dir))
	if len(ents) != 2 {
		t.Fatalf("left over: %v", ents)
	}
}

// Audit F2-07: a decoy_dir pointed at a real web root must not be moved away,
// and a .prev hstun did not write must never be deleted.
func TestReplaceRefusesForeignDirs(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "html")
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(filepath.Join(dir, "index.html"), []byte("the real site"), 0o644)
	prev := dir + ".prev"
	_ = os.MkdirAll(prev, 0o755)
	_ = os.WriteFile(filepath.Join(prev, "keep.txt"), []byte("not ours"), 0o644)
	files, _ := Generate(Options{Seed: "x", Now: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)})
	if _, err := Replace(dir, files, false); !errors.Is(err, ErrNotGenerated) {
		t.Fatalf("a foreign directory was replaced: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "index.html")); string(b) != "the real site" {
		t.Fatal("the foreign site was touched")
	}
	if ents, _ := os.ReadDir(root); len(ents) != 2 {
		t.Fatalf("a refused replace left files: %v", ents)
	}
	// forced: replaced, the foreign .prev moved aside, not deleted
	res, err := Replace(dir, files, true)
	if err != nil || res.Aside == "" {
		t.Fatalf("forced: %+v %v", res, err)
	}
	if b, _ := os.ReadFile(filepath.Join(res.Aside, "keep.txt")); string(b) != "not ours" {
		t.Fatal("the foreign .prev was not kept")
	}
	if b, _ := os.ReadFile(filepath.Join(prev, "index.html")); string(b) != "the real site" {
		t.Fatal("the replaced site is not in .prev")
	}
	// next time .prev holds the foreign site (no marker): moved aside again, never removed
	res, err = Replace(dir, files, false)
	if err != nil || res.Aside == "" {
		t.Fatalf("third: %+v %v", res, err)
	}
	if b, _ := os.ReadFile(filepath.Join(res.Aside, "index.html")); string(b) != "the real site" {
		t.Fatal("the original site was lost")
	}
}
