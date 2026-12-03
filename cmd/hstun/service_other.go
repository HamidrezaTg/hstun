//go:build !windows

package main

import "context"

// runMain runs the client until SIGINT or SIGTERM (a graceful stop, see stopContext).
func runMain(run func(ctx context.Context)) { run(stopContext()) }
