package decoy

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Marker is the file every generated site carries (hidden: dot files are never
// served). Replace only swaps out or deletes directories that have it, so a
// decoy_dir pointed at a real web root is never moved away (audit F2-07).
const Marker = ".hstun-decoy"

const markerText = "written by hstun decoy; hstun-ctl decoy regenerate replaces only directories with this file\n"

// ErrNotGenerated is returned for an existing directory that hstun did not write.
var ErrNotGenerated = errors.New("not a site hstun generated (no " + Marker + " file)")

// IsGenerated reports whether dir carries the marker of a generated site.
func IsGenerated(dir string) bool {
	st, err := os.Lstat(filepath.Join(dir, Marker))
	return err == nil && st.Mode().IsRegular()
}

// MarkGenerated writes the marker into dir (for a site an older hstun generated).
func MarkGenerated(dir string) error {
	return os.WriteFile(filepath.Join(dir, Marker), []byte(markerText), 0o644)
}

// ReplaceResult says where the old content went.
type ReplaceResult struct {
	Prev  string // dir + ".prev" with the site that was in dir, or "" when dir was new
	Aside string // an older dir + ".prev" that hstun did not write, moved here instead of deleted
}

// Replace writes files (and the marker) as the new content of dir. A dir that
// exists is swapped for the new one in a single rename where the kernel allows
// it (otherwise two renames a moment apart), and the old content is kept as
// dir + ".prev". An existing dir without the marker is refused unless force; an
// older .prev is deleted only when it carries the marker, otherwise it is moved
// aside to dir + ".prev-YYYYmmdd-HHMMSS".
func Replace(dir string, files []File, force bool) (ReplaceResult, error) {
	var res ReplaceResult
	dir = filepath.Clean(dir)
	st, err := os.Lstat(dir)
	switch {
	case os.IsNotExist(err):
	case err != nil:
		return res, err
	case !st.IsDir():
		return res, fmt.Errorf("%s is not a directory", dir)
	default:
		if ents, _ := os.ReadDir(dir); len(ents) > 0 && !IsGenerated(dir) && !force {
			return res, fmt.Errorf("%s: %w; refusing to replace it", dir, ErrNotGenerated)
		}
	}
	tmp := fmt.Sprintf("%s.new.%d", dir, os.Getpid())
	if IsGenerated(tmp) {
		_ = os.RemoveAll(tmp) // a leftover of our own interrupted run
	} else if _, err := os.Lstat(tmp); err == nil {
		return res, fmt.Errorf("%s exists and is not ours; remove it first", tmp)
	}
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		return res, err
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		return res, err
	}
	if err := MarkGenerated(tmp); err != nil {
		_ = os.RemoveAll(tmp)
		return res, err
	}
	if err := WriteDir(tmp, files); err != nil {
		_ = os.RemoveAll(tmp)
		return res, err
	}
	if st == nil { // dir did not exist
		return res, os.Rename(tmp, dir)
	}
	prev := dir + ".prev"
	if _, err := os.Lstat(prev); err == nil {
		if IsGenerated(prev) {
			if err := os.RemoveAll(prev); err != nil {
				_ = os.RemoveAll(tmp)
				return res, err
			}
		} else {
			aside := prev + "-" + time.Now().Format("20060102-150405")
			for i := 2; ; i++ {
				if _, err := os.Lstat(aside); os.IsNotExist(err) {
					break
				}
				aside = fmt.Sprintf("%s-%s-%d", prev, time.Now().Format("20060102-150405"), i)
			}
			if err := os.Rename(prev, aside); err != nil {
				_ = os.RemoveAll(tmp)
				return res, err
			}
			res.Aside = aside
		}
	}
	res.Prev = prev
	if exchange(tmp, dir) == nil { // dir now holds the new site, tmp the old one
		return res, os.Rename(tmp, prev)
	}
	if err := os.Rename(dir, prev); err != nil {
		_ = os.RemoveAll(tmp)
		return res, err
	}
	return res, os.Rename(tmp, dir)
}
