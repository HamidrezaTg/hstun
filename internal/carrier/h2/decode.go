package h2

import (
	"compress/gzip"
	"compress/zlib"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"
)

// AcceptEncoding is what Chrome offers. The carriers' answers are
// application/octet-stream, which neither nginx nor Cloudflare compress by
// default, but whatever a front chooses is undone here.
const AcceptEncoding = "gzip, deflate, br, zstd"

// decode replaces the body of a compressed response with the decoded stream.
func decode(r *http.Response) (*http.Response, error) {
	enc := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Encoding")))
	if enc == "" || enc == "identity" {
		return r, nil
	}
	raw := r.Body
	var rd io.Reader
	var closeDec func()
	switch enc {
	case "gzip":
		g, err := gzip.NewReader(raw)
		if err != nil {
			raw.Close()
			return nil, err
		}
		rd = g
	case "deflate":
		// "deflate" is zlib by the RFC; some servers send raw deflate.
		z, err := zlib.NewReader(raw)
		if err != nil {
			raw.Close()
			return nil, err
		}
		rd = z
	case "br":
		rd = brotli.NewReader(raw)
	case "zstd":
		z, err := zstd.NewReader(raw, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(8<<20))
		if err != nil {
			raw.Close()
			return nil, err
		}
		rd, closeDec = z, z.Close
	default:
		raw.Close()
		return nil, fmt.Errorf("h2: unsupported content-encoding %q", enc)
	}
	r.Body = decoded{Reader: rd, raw: raw, done: closeDec}
	r.Header.Del("Content-Encoding")
	r.Header.Del("Content-Length")
	r.ContentLength = -1
	r.Uncompressed = true
	return r, nil
}

type decoded struct {
	io.Reader
	raw  io.Closer
	done func()
}

func (d decoded) Close() error {
	if d.done != nil {
		d.done()
	}
	return d.raw.Close()
}
