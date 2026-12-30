//go:build !unix

package users

import (
	"os"
	"sync"
)

// The panel runs on Linux. On other systems (the hstun binary is also built for Windows) only the processes of one program are kept apart.
var inProcess sync.Mutex

func lockFile(*os.File) (func(), error) {
	inProcess.Lock()
	return inProcess.Unlock, nil
}
