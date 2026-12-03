package agent

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
)

// logRing keeps the last lines the agent logged ("HH:MM:SS LEVEL message key=value ...") for the diagnostics report, which scrubs them.
type ringBuf struct {
	mu    sync.Mutex
	lines []string
}

type logRing struct {
	buf  *ringBuf
	next slog.Handler
}

const ringSize = 500

func newLogRing(next slog.Handler) *logRing { return &logRing{buf: &ringBuf{}, next: next} }

func (r *logRing) Enabled(ctx context.Context, l slog.Level) bool { return r.next.Enabled(ctx, l) }

func (r *logRing) Handle(ctx context.Context, rec slog.Record) error {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s %s", rec.Time.Format("15:04:05"), rec.Level.String(), rec.Message)
	rec.Attrs(func(a slog.Attr) bool {
		fmt.Fprintf(&b, " %s=%v", a.Key, a.Value)
		return true
	})
	r.buf.mu.Lock()
	r.buf.lines = append(r.buf.lines, b.String())
	if len(r.buf.lines) > ringSize {
		r.buf.lines = r.buf.lines[len(r.buf.lines)-ringSize:]
	}
	r.buf.mu.Unlock()
	return r.next.Handle(ctx, rec)
}

func (r *logRing) WithAttrs(a []slog.Attr) slog.Handler {
	return &logRing{buf: r.buf, next: r.next.WithAttrs(a)}
}
func (r *logRing) WithGroup(n string) slog.Handler {
	return &logRing{buf: r.buf, next: r.next.WithGroup(n)}
}

func (r *logRing) snapshot() []string {
	r.buf.mu.Lock()
	defer r.buf.mu.Unlock()
	return append([]string(nil), r.buf.lines...)
}
