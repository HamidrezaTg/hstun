// Command smokeexit runs a throwaway local exit and an HTTP origin for the
// desktop core's smoke test (scripts/desktop-smoke.py; CI job windows). It
// writes the pair code to DIR/code and the origin's address to DIR/origin,
// then serves until it is killed. Never for real use.
package main

import (
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"

	"hstun/desktop/localexit"
)

func main() {
	dir := flag.String("dir", "", "directory for the exit's files, the code and the origin address")
	flag.Parse()
	if *dir == "" {
		fmt.Fprintln(os.Stderr, "smokeexit needs -dir")
		os.Exit(2)
	}
	code, _, err := localexit.Start(*dir, slog.New(slog.NewTextHandler(os.Stderr, nil)))
	if err != nil {
		fmt.Fprintln(os.Stderr, "smokeexit:", err)
		os.Exit(1)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Fprintln(os.Stderr, "smokeexit:", err)
		os.Exit(1)
	}
	write := func(name, v string) {
		if err := os.WriteFile(filepath.Join(*dir, name), []byte(v), 0o600); err != nil {
			fmt.Fprintln(os.Stderr, "smokeexit:", err)
			os.Exit(1)
		}
	}
	write("code", code)
	write("origin", l.Addr().String())
	fmt.Println("ready")
	_ = http.Serve(l, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("hstun-desktop-ok\n"))
	}))
}
