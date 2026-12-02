package diag

import (
	"os"
	"strings"
)

// OS is "linux <kernel release>".
func OS() string {
	b, err := os.ReadFile("/proc/sys/kernel/osrelease")
	if err != nil {
		return "linux"
	}
	return "linux " + strings.TrimSpace(string(b))
}
