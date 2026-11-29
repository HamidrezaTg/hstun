package carrier

import (
	"context"
	"fmt"
	"io"
	"net"
	"os/exec"
	"strings"
	"testing"
	"time"

	"hstun/internal/testutil"
)

// nginx terminates TLS with OpenSSL, not with Go: every profile, fragmented or
// not, must complete a handshake with openssl s_server (TLS 1.3, and a server
// limited to TLS 1.2) and resume with its ticket. Skipped when openssl is not
// installed.
func TestProfilesHandshakeWithOpenSSL(t *testing.T) {
	bin, err := exec.LookPath("openssl")
	if err != nil {
		t.Skip("no openssl")
	}
	certPath, keyPath := testutil.Cert(t)
	for _, ver := range []string{"-tls1_3", "-tls1_2"} {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		addr := ln.Addr().String()
		ln.Close()
		cmd := exec.Command(bin, "s_server", "-quiet", "-accept", addr, "-cert", certPath, "-key", keyPath, "-alpn", "http/1.1", "-www", ver)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
		for i := 0; i < 100; i++ {
			if c, err := net.Dial("tcp", addr); err == nil {
				c.Close()
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		for _, fp := range FingerprintNames() {
			if fp == FingerprintAndroid && ver == "-tls1_3" {
				continue // the library's OkHttp 11 profile offers TLS 1.2 at most
			}
			for _, frag := range []string{"off", "tcp", "both"} {
				tc, err := ClientTLS("localhost", "ca_file", certPath, "", false)
				if err != nil {
					t.Fatal(err)
				}
				o := Options{TLS: tc, Fingerprint: fp, Fragment: frag}
				for round := 0; round < 2; round++ { // the second round can resume
					page, err := getOverTLS(o, addr)
					if err != nil {
						t.Errorf("openssl %s, %s, fragment %s, round %d: %v", ver, fp, frag, round, err)
						continue
					}
					// s_server -www reports "New, TLSv1.3, ..." or "Reused, TLSv1.3, ...".
					if chromeMajors[fp] > 0 && ver == "-tls1_3" && round == 1 && !strings.Contains(page, "Reused, TLSv1.3") {
						t.Errorf("%s, fragment %s: the second connection did not resume", fp, frag)
					}
				}
			}
		}
	}
}

func getOverTLS(o Options, addr string) (string, error) {
	raw, err := net.Dial("tcp", addr)
	if err != nil {
		return "", err
	}
	defer raw.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := o.Handshake(ctx, raw)
	if err != nil {
		return "", err
	}
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Write([]byte("GET / HTTP/1.0\r\n\r\n")); err != nil {
		return "", err
	}
	page, err := io.ReadAll(c)
	if !strings.HasPrefix(string(page), "HTTP/1.0 200") {
		return "", fmt.Errorf("answer %q (%v)", page, err)
	}
	return string(page), nil
}
