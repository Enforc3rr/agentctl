//go:build !windows

package app

import (
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// fileOwner is the uid and gid owning path.
func fileOwner(path string) (uid, gid int, ok bool) {
	fi, err := os.Stat(path)
	if err != nil {
		return 0, 0, false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0, false
	}
	return int(st.Uid), int(st.Gid), true
}

// chownTree gives dir and everything under it (links are not followed) to
// uid:gid, skipping the folders named in skip (relative to dir).
func chownTree(dir string, uid, gid int, skip ...string) error {
	return filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		for _, s := range skip {
			if rel == s {
				return filepath.SkipDir
			}
		}
		return os.Lchown(p, uid, gid)
	})
}
