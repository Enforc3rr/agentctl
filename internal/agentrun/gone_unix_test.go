//go:build !windows

package agentrun

import (
	"fmt"
	"os"
	"runtime"
	"strings"
	"syscall"
)

// gone reports whether pid no longer runs (a zombie counts as gone).
func gone(pid int) bool {
	if b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid)); err == nil {
		i := strings.LastIndex(string(b), ")")
		return i >= 0 && len(b) > i+2 && b[i+2] == 'Z'
	} else if os.IsNotExist(err) && runtime.GOOS == "linux" {
		return true
	}
	return syscall.Kill(pid, 0) != nil
}
