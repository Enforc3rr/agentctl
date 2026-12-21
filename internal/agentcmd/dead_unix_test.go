//go:build !windows

package agentcmd

import "syscall"

// dead reports that no process has this pid any more.
func dead(pid int) bool { return syscall.Kill(pid, 0) == syscall.ESRCH }
