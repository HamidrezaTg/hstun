package diag

import (
	"fmt"

	"golang.org/x/sys/windows"
)

// OS is "windows <major>.<minor>.<build>".
func OS() string {
	v := windows.RtlGetVersion()
	return fmt.Sprintf("windows %d.%d.%d", v.MajorVersion, v.MinorVersion, v.BuildNumber)
}
