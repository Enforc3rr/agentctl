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

func terminate(pid int) error { return syscall.Kill(-pid, syscall.SIGTERM) }
func kill(pid int) error      { return syscall.Kill(-pid, syscall.SIGKILL) }
