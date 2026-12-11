//go:build !windows

package runtime

import (
	"os/exec"
	"syscall"
)

func detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

func alive(pid int) bool {
	err := syscall.Kill(pid, 0)
	if err != nil && err != syscall.EPERM {
		return false
	}
	// A zombie still answers kill(0); treat it as dead.
	return !isZombie(pid)
}

// terminate/kill signal the pid, or its whole process group when group is set.
func sig(pid int, group bool, sg syscall.Signal) error {
	if pid <= 1 {
		return syscall.EINVAL
	}
	if group {
		pid = -pid
	}
	return syscall.Kill(pid, sg)
}
func terminate(pid int, group bool) error { return sig(pid, group, syscall.SIGTERM) }
func kill(pid int, group bool) error      { return sig(pid, group, syscall.SIGKILL) }

// groupAlive reports whether any member of the process group remains.
func groupAlive(pid int) bool {
	err := syscall.Kill(-pid, 0)
	return err == nil || err == syscall.EPERM
}
