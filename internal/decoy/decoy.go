// Package decoy is what an unauthenticated visitor sees. Every request that is
// not a valid tunnel request, on any path and with any method, gets the same
// answer an ordinary small web server would give: a static site from
// `decoy_dir` (or a generated one held in memory) and that site's 404 page. A
// scanner that guesses the tunnel path therefore learns nothing from the
// status code, the body or the headers.
//
// The server wraps its whole handler with Site.Wrap, so NotFound, called by
// the carriers for rejected tunnel requests, answers with exactly the page the
// site gives for any missing path.
package decoy

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const notFoundPage = `<!DOCTYPE html>
<html lang="en">
<head><meta charset="utf-8"><title>404 Not Found</title></head>
<body>
<h1>Not Found</h1>
<p>The requested URL was not found on this server.</p>
</body>
</html>
`

func setHTML(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("X-Content-Type-Options", "nosniff")
}

type ctxKey struct{}

// NotFound writes the 404 page of the site r was routed through (Site.Wrap),
// or a plain HTML 404 when there is none. It is the single answer for unknown
// paths, wrong methods and rejected tunnel requests.
func NotFound(w http.ResponseWriter, r *http.Request) {
	if r != nil {
		if s, ok := r.Context().Value(ctxKey{}).(*Site); ok && s != nil {
			s.NotFound(w, r)
			return
		}
	}
	writeNotFound(w, []byte(notFoundPage))
}

func writeNotFound(w http.ResponseWriter, page []byte) {
	h := w.Header()
	for _, k := range []string{"Content-Length", "Content-Encoding", "ETag", "Last-Modified", "Vary", "Accept-Ranges"} {
		h.Del(k)
	}
	setHTML(w)
	w.WriteHeader(http.StatusNotFound)
	_, _ = w.Write(page)
}

// Error writes an error status with a page in the same style as the plain 404
// page, for the answers the http carrier gives its own client (busy, gone, bad
// request). A plain-text "gone" or "tag" would be a signature of the tool; this
// looks like a small web server's error page. The status code is still the
// signal the client reads.
func Error(w http.ResponseWriter, code int) {
	if code == http.StatusNotFound {
		writeNotFound(w, []byte(notFoundPage))
		return
	}
	text := http.StatusText(code)
	setHTML(w)
	w.WriteHeader(code)
	_, _ = w.Write([]byte("<!DOCTYPE html>\n<html lang=\"en\">\n<head><meta charset=\"utf-8\"><title>" + strings.TrimSpace(fmt.Sprint(code)+" "+text) +
		"</title></head>\n<body>\n<h1>" + text + "</h1>\n<p>The server could not complete the request.</p>\n</body>\n</html>\n"))
}

// Site serves a static website: a directory, or generated files in memory.
type Site struct {
	dir string
	mem map[string]*memFile // by path, "/index.html"
	nf  []byte              // the 404 page of the in-memory site
}

type memFile struct {
	data, gz []byte
	mod      time.Time
}

// New serves dir, or, when dir is empty, a site generated from seed (an empty
// seed means HostSeed). The generated site is dated to the first day of the
// current month, so its files, ETags and Last-Modified times stay the same
// across restarts and its newest article is never older than about a month
// plus the schedule's gap.
func New(dir, seed string) (*Site, error) {
	if dir != "" {
		if err := CheckDir(dir); err != nil {
			return nil, err
		}
		return &Site{dir: dir}, nil
	}
	if seed == "" {
		seed = HostSeed()
	}
	now := time.Now().UTC()
	files, err := Generate(Options{Seed: seed, Now: time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)})
	if err != nil {
		return nil, err
	}
	s := &Site{mem: map[string]*memFile{}}
	for _, f := range files {
		m := &memFile{data: f.Data, mod: f.Mod}
		if compressible(contentType(f.Path)) && len(f.Data) >= gzipMin {
			m.gz = gzipBytes(f.Data)
		}
		s.mem["/"+f.Path] = m
		if f.Path == "404.html" {
			s.nf = f.Data
		}
	}
	return s, nil
}

// Handler serves dir, or a site generated from this host's seed when dir is
// empty. Directory listings are never produced, dot files are hidden, and only
// GET and HEAD are served; everything else is the site's 404.
func Handler(dir string) http.Handler {
	s, err := New(dir, "")
	if err != nil { // dir was checked when the config was loaded; a dir that vanished since serves 404s
		s = &Site{dir: dir}
	}
	return s.Wrap(http.HandlerFunc(s.serve))
}

// Wrap makes NotFound inside h answer with this site's 404 page, and serves nothing itself.
func (s *Site) Wrap(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, s)))
	})
}

func (s *Site) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.serve(w, r) }

// NotFound writes this site's 404 page (its 404.html), or the plain one.
func (s *Site) NotFound(w http.ResponseWriter, _ *http.Request) {
	switch {
	case s.mem != nil && s.nf != nil:
		writeNotFound(w, s.nf)
	case s.dir != "":
		writeNotFound(w, s.dirNotFound())
	default:
		writeNotFound(w, []byte(notFoundPage))
	}
}

func (s *Site) dirNotFound() []byte {
	f, err := os.Open(filepath.Join(s.dir, "404.html"))
	if err != nil {
		return []byte(notFoundPage)
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 256<<10))
	if err != nil || len(b) == 0 {
		return []byte(notFoundPage)
	}
	return b
}

type openFile struct {
	rs    io.ReadSeeker
	size  int64
	mod   time.Time
	gz    []byte // precomputed (in memory) or nil
	close func()
}

// open returns the regular file at name ("/a/b.html"), or false.
func (s *Site) open(name string) (*openFile, bool) {
	if s.mem != nil {
		m, ok := s.mem[name]
		if !ok {
			return nil, false
		}
		return &openFile{rs: bytes.NewReader(m.data), size: int64(len(m.data)), mod: m.mod, gz: m.gz, close: func() {}}, true
	}
	if s.dir == "" {
		return nil, false
	}
	f, err := os.Open(filepath.Join(s.dir, filepath.FromSlash(name)))
	if err != nil {
		return nil, false
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		_ = f.Close()
		return nil, false
	}
	return &openFile{rs: f, size: st.Size(), mod: st.ModTime(), close: func() { _ = f.Close() }}, true
}

func (s *Site) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		s.NotFound(w, r)
		return
	}
	p := path.Clean("/" + r.URL.Path)
	for _, seg := range strings.Split(p, "/") {
		if strings.HasPrefix(seg, ".") || strings.ContainsRune(seg, 0) {
			s.NotFound(w, r)
			return
		}
	}
	if strings.HasSuffix(r.URL.Path, "/") && p != "/" {
		p += "/"
	}
	name := p
	if strings.HasSuffix(name, "/") {
		name += "index.html"
	}
	if name == "/404.html" { // the error page is only ever an error
		s.NotFound(w, r)
		return
	}
	f, ok := s.open(name)
	if !ok {
		if !strings.HasSuffix(p, "/") {
			if g, ok := s.open(p + "/index.html"); ok { // a directory without the slash: redirect, as nginx does
				g.close()
				loc := p + "/"
				if r.URL.RawQuery != "" {
					loc += "?" + r.URL.RawQuery
				}
				w.Header().Set("Location", loc)
				setHTML(w)
				w.WriteHeader(http.StatusMovedPermanently)
				_, _ = w.Write([]byte("<!DOCTYPE html>\n<html lang=\"en\">\n<head><meta charset=\"utf-8\"><title>301 Moved Permanently</title></head>\n<body>\n<h1>Moved Permanently</h1>\n</body>\n</html>\n"))
				return
			}
		}
		s.NotFound(w, r)
		return
	}
	defer f.close()
	serveFile(w, r, name, f)
}

const gzipMin = 256

var gzPool = sync.Pool{New: func() any { w, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed); return w }}

// gzipBytes compresses b the same way every time (no name, no time in the header).
func gzipBytes(b []byte) []byte {
	var buf bytes.Buffer
	zw := gzPool.Get().(*gzip.Writer)
	zw.Reset(&buf)
	_, _ = zw.Write(b)
	_ = zw.Close()
	gzPool.Put(zw)
	return buf.Bytes()
}

func acceptsGzip(r *http.Request) bool {
	for _, part := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		tok, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		if strings.EqualFold(strings.TrimSpace(tok), "gzip") {
			q := strings.ReplaceAll(strings.ToLower(params), " ", "")
			return !(q == "q=0" || q == "q=0.0" || q == "q=0.00" || q == "q=0.000")
		}
	}
	return false
}

// serveFile answers like nginx serving a static file: its Content-Type table,
// an ETag of modification time and size ("5f1e2d3c-1a2b"), Last-Modified,
// conditional requests, ranges and HEAD; text types of 256 bytes or more are
// gzipped for clients that accept it (weak ETag, Vary), as nginx does with
// gzip on.
func serveFile(w http.ResponseWriter, r *http.Request, name string, f *openFile) {
	ct := contentType(name)
	h := w.Header()
	h.Set("Content-Type", ct)
	etag := fmt.Sprintf(`"%x-%x"`, f.mod.Unix(), f.size)
	if compressible(ct) && f.size >= gzipMin {
		h.Set("Vary", "Accept-Encoding")
		if acceptsGzip(r) && r.Header.Get("Range") == "" && f.size <= 1<<20 {
			gz := f.gz
			if gz == nil {
				b, err := io.ReadAll(f.rs)
				if err != nil {
					NotFound(w, r)
					return
				}
				gz = gzipBytes(b)
			}
			h.Set("Content-Encoding", "gzip")
			h.Set("ETag", "W/"+etag)
			http.ServeContent(w, r, "", f.mod, bytes.NewReader(gz))
			return
		}
	}
	h.Set("ETag", etag)
	http.ServeContent(w, r, "", f.mod, f.rs)
}

// contentType follows nginx's mime.types with `charset utf-8` (which adds the
// charset to its default charset_types only).
func contentType(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".html", ".htm":
		return "text/html; charset=utf-8"
	case ".css":
		return "text/css"
	case ".js":
		return "application/javascript; charset=utf-8"
	case ".json":
		return "application/json"
	case ".txt":
		return "text/plain; charset=utf-8"
	case ".xml":
		return "text/xml; charset=utf-8"
	case ".svg", ".svgz":
		return "image/svg+xml"
	case ".ico":
		return "image/x-icon"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".woff":
		return "font/woff"
	case ".woff2":
		return "font/woff2"
	case ".pdf":
		return "application/pdf"
	}
	return "application/octet-stream"
}

func compressible(ct string) bool {
	switch strings.TrimSpace(strings.SplitN(ct, ";", 2)[0]) {
	case "text/html", "text/css", "text/plain", "text/xml", "image/svg+xml", "application/javascript", "application/json":
		return true
	}
	return false
}

// CheckDir reports an error unless dir is a readable directory.
func CheckDir(dir string) error {
	st, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return &fs.PathError{Op: "decoy_dir", Path: dir, Err: fs.ErrInvalid}
	}
	return nil
}
