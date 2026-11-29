package decoy

import (
	"fmt"
	"os"
	"path/filepath"
)

// Replace writes files as the new content of dir. A dir that exists is swapped
// for the new one in a single rename where the kernel allows it (otherwise two
// renames a moment apart), and the old content is kept as dir + ".prev"
// (an older .prev is removed). It returns the .prev path, or "" when dir was new.
func Replace(dir string, files []File) (string, error) {
	dir = filepath.Clean(dir)
	tmp := fmt.Sprintf("%s.new.%d", dir, os.Getpid())
	_ = os.RemoveAll(tmp)
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		return "", err
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		return "", err
	}
	if err := WriteDir(tmp, files); err != nil {
		_ = os.RemoveAll(tmp)
		return "", err
	}
	st, err := os.Stat(dir)
	if os.IsNotExist(err) {
		return "", os.Rename(tmp, dir)
	}
	if err != nil {
		_ = os.RemoveAll(tmp)
		return "", err
	}
	if !st.IsDir() {
		_ = os.RemoveAll(tmp)
		return "", fmt.Errorf("%s is not a directory", dir)
	}
	prev := dir + ".prev"
	if err := os.RemoveAll(prev); err != nil {
		_ = os.RemoveAll(tmp)
		return "", err
	}
	if exchange(tmp, dir) == nil { // dir now holds the new site, tmp the old one
		return prev, os.Rename(tmp, prev)
	}
	if err := os.Rename(dir, prev); err != nil {
		_ = os.RemoveAll(tmp)
		return "", err
	}
	return prev, os.Rename(tmp, dir)
}
