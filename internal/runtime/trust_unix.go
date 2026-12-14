//go:build !windows

package runtime

import (
	"fmt"
	"os"
	"syscall"
)

// trustedPath refuses a path that is not owned by the current user or that
// group or others can write: a cached binary there could be swapped.
func trustedPath(path string) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Getuid() {
		return fmt.Errorf("%s is owned by another user (uid %d)", path, st.Uid)
	}
	if fi.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("%s is writable by group or others (mode %o)", path, fi.Mode().Perm())
	}
	return nil
}
