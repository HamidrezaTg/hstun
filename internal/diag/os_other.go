//go:build !linux && !windows

package diag

import "runtime"

// OS is the GOOS name.
func OS() string { return runtime.GOOS }
