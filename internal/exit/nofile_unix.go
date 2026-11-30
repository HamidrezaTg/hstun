//go:build unix

package exit

import "syscall"

// fdStreamCap is half the process's file descriptor limit (each stream holds
// one target socket), or 0 when it cannot be read.
func fdStreamCap() int {
	var r syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &r); err != nil || r.Cur == 0 || r.Cur > 1<<30 {
		return 0
	}
	return int(r.Cur / 2)
}
