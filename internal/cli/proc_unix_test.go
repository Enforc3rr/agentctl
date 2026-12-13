//go:build !windows

package cli

import (
	"fmt"
	"os"
	goruntime "runtime"
	"strings"
	"syscall"
)

// procGone: not running (a zombie counts as gone).
func procGone(pid int) bool {
	if b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid)); err == nil {
		i := strings.LastIndex(string(b), ")")
		return i >= 0 && len(b) > i+2 && b[i+2] == 'Z'
	} else if os.IsNotExist(err) && goruntime.GOOS == "linux" {
		return true
	}
	return syscall.Kill(pid, 0) != nil
}

func killPID(pid int) { _ = syscall.Kill(pid, syscall.SIGKILL) }
