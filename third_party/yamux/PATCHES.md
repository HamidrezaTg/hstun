# Local changes to hashicorp/yamux v0.1.2

This directory is hashicorp/yamux v0.1.2 (MPL-2.0, see LICENSE) with four changes to `stream.go`,
`session.go` and `mux.go`, all marked "hstun patch". `go.mod` at the repository root replaces the module with this directory.

1. `Stream.Reset()` sends an RST so the peer sees `ErrConnectionReset` instead of a clean EOF.
   Upstream only sends RST internally after the close timeout.
2. `forceClose()` (session shutdown) marks a stream whose peer had not finished sending as reset,
   so a reader of a stream cut by a dying session gets `ErrConnectionReset`, not a clean EOF.
3. `Config.RecvBudget` (interface `RecvBudget`: Take/Put/Done) bounds the bytes buffered for streams
   that are not read: `readData` asks the budget before buffering a frame, a refused frame is drained
   and its stream reset; `Read` gives bytes back (and drops a drained buffer over 64 KiB); `Reset`, a
   received RST, `forceClose` and the new `Stream.Discard()` give back what the stream still holds.
   Without a budget nothing changes. hstun uses it on exit sessions (`internal/mux/budget.go`).
4. `sendLoop` writes a frame's header and body with one `conn.Write`, and appends the frames already queued
   behind it (up to 16 KiB) to the same write. Upstream writes the header and the body separately, which
   makes two TLS records and two TCP segments for every data frame. The Iranian filter counts client packets
   per flow (see the DPI report), so this halves the packets a busy stream spends. Order is kept; every
   sender still gets its own result.

To update yamux: copy the new release over this directory and re-apply the hunks.

`session_test.go` has one adjusted assertion (`TestOpenStreamTimeout` accepts a reset stream as well as a closed one).
The tests run on their own: `cd third_party/yamux && go test ./...`.
The TLS connection type of the tests builds its certificate in memory (`testcert_test.go`) instead of loading `testdata/*.pem`, so no key file is committed.
