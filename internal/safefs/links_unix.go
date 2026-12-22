//go:build !windows

package safefs

import (
	"os"
	"syscall"
)

// linkInfo reports the link count and the owner of an open file's info.
func linkInfo(fi os.FileInfo) (nlink uint64, uid uint32, ok bool) {
	st, k := fi.Sys().(*syscall.Stat_t)
	if !k {
		return 0, 0, false
	}
	return uint64(st.Nlink), st.Uid, true
}
