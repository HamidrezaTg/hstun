package cfprobe

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"
)

// Run executes the configured experiments once under the byte and time budgets
// and returns one record. Experiments run in random order; whatever finished
// before a budget ran out is kept and the record says which budget it was.
func Run(ctx context.Context, cfg Config) (*Record, error) {
	t, err := NewTester(cfg)
	if err != nil {
		return nil, err
	}
	cfg = t.cfg
	start := time.Now()
	rec := &Record{
		Schema: SchemaVersion, Start: start.UTC(), HourUTC: start.UTC().Hour(), Version: cfg.Version, Label: cfg.Label,
		Target: cfg.hostname(), Seed: cfg.Seed, BudgetBytes: cfg.Budget, Exps: append([]string(nil), cfg.Exps...),
	}
	tctx, cancel := context.WithTimeout(ctx, cfg.TimeBudget)
	defer cancel()
	// the responder must answer before anything else is worth doing
	if err := t.check(tctx); err != nil {
		return nil, err
	}
	exps := append([]string(nil), cfg.Exps...)
	t.shuffle(len(exps), func(i, j int) { exps[i], exps[j] = exps[j], exps[i] })
	for _, e := range exps {
		if tctx.Err() != nil || t.budget.Remaining() < 32<<10 {
			break
		}
		cfg.Log("experiment %s (spent %d of %d bytes)", e, t.budget.Spent(), cfg.Budget)
		switch e {
		case "A":
			rec.Results = append(rec.Results, t.ExpA(tctx)...)
		case "B":
			rec.Results = append(rec.Results, t.ExpB(tctx)...)
		case "C":
			rec.Results = append(rec.Results, t.ExpC(tctx)...)
		case "D":
			rec.Results = append(rec.Results, t.ExpD(tctx)...)
		}
	}
	switch {
	case ctx.Err() == nil && tctx.Err() != nil:
		rec.Truncated = "time"
	case t.budget.Remaining() < 32<<10:
		rec.Truncated = "budget"
	}
	rec.SpentBytes = t.budget.Spent()
	rec.ElapsedMs = time.Since(start).Milliseconds()
	redact(rec, cfg)
	return rec, nil
}

// check asks the responder for /ping: a wrong key, a disabled responder or a
// wrong path shows up here, as one clear error.
func (t *Tester) check(ctx context.Context) error {
	tr := t.down(ctx, Variant{ALPN: "http/1.1"}, 16)
	switch {
	case tr.OK:
		return nil
	case tr.Outcome == "http_404":
		return fmt.Errorf("the exit answered 404: cfprobe is off there (server config cfprobe = true), or the key or http_path is wrong")
	case tr.Outcome == "dial_error" || tr.Outcome == "tls_error":
		return fmt.Errorf("cannot connect to %s: %s", t.cfg.hostname(), tr.Err)
	}
	return fmt.Errorf("the responder check failed: %s %s", tr.Outcome, tr.Err)
}

// redact removes the secret path and the key from every string of the record.
func redact(r *Record, cfg Config) {
	bad := []string{cfg.Path, hex.EncodeToString(cfg.Key), string(cfg.Key)}
	clean := func(s string) string {
		for _, b := range bad {
			if len(b) > 1 {
				s = strings.ReplaceAll(s, b, "<secret>")
			}
		}
		return s
	}
	for i := range r.Results {
		x := &r.Results[i]
		for j := range x.Notes {
			x.Notes[j] = clean(x.Notes[j])
		}
		for j := range x.Trials {
			x.Trials[j].Err = clean(x.Trials[j].Err)
		}
	}
}

// Append writes one record as a JSON line to path (created 0600).
func Append(path string, r *Record) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	b, err := json.Marshal(r)
	if err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// Repeat runs the experiments every `every` for `total`, appending each record
// to path and calling onRun with it. The first run starts at once; a run that
// overruns its slot delays the next one instead of overlapping. It returns when
// total has passed or ctx ends.
func Repeat(ctx context.Context, cfg Config, every, total time.Duration, path string, onRun func(*Record, error)) {
	begin := time.Now()
	for n := 0; ; n++ {
		c := cfg
		if cfg.Seed == 0 {
			c.Seed = 0 // a new random order each run
		}
		rec, err := Run(ctx, c)
		if err == nil && path != "" {
			err = Append(path, rec)
		}
		if onRun != nil {
			onRun(rec, err)
		}
		next := begin.Add(time.Duration(n+1) * every)
		if every <= 0 || time.Until(next) < -every {
			next = time.Now()
		}
		if every <= 0 || next.Sub(begin) >= total || ctx.Err() != nil {
			return
		}
		select {
		case <-time.After(time.Until(next)):
		case <-ctx.Done():
			return
		}
	}
}
