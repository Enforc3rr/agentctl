//go:build !windows

package app

import (
	"os/exec"
	"syscall"
)

// detach puts the child in its own session so closing the terminal does not
// signal it.
func detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
